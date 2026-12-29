// Package store keeps parsed results per log unit and re-parses only units
// whose fingerprint changed. The state is persisted so startup is fast.
package store

import (
	"encoding/gob"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/pricing"
	"github.com/jauharibill/tokmon/internal/source"
)

const cacheVersion = 8 // bump whenever a parser changes what it emits

type unit struct {
	Source string
	FP     string
	Res    source.Result
	// Gone marks a unit whose log no longer exists (Claude Code prunes old
	// transcripts, Codex moves archived sessions). Its events are kept so
	// long ranges do not silently lose history.
	Gone bool
}

type diskState struct {
	Version int
	Units   map[string]unit
}

// Store is safe for concurrent use: Refresh and Save are serialized, readers
// never block on parsing.
type Store struct {
	mu      sync.RWMutex
	rmu     sync.Mutex // serializes Refresh and Save
	srcs    []source.Source
	prices  *pricing.Table
	units   map[string]unit
	path    string
	events  []model.UsageEvent // derived, priced, deduped, time-sorted
	limits  []model.LimitStatus
	Errors  []error
	saveErr error
	Workers int

	disabled map[string]bool // source names that are switched off
}

// New creates a store; cachePath "" disables persistence.
func New(srcs []source.Source, prices *pricing.Table, cachePath string) *Store {
	return &Store{srcs: srcs, prices: prices, units: map[string]unit{}, path: cachePath, Workers: 8}
}

// SetDisabled switches sources off by name. Their parsed units stay in the
// cache (re-enabling is instant) but they are not scanned or shown.
func (s *Store) SetDisabled(names []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.disabled = map[string]bool{}
	for _, n := range names {
		s.disabled[n] = true
	}
	s.rebuild()
}

// Disabled reports whether a source is switched off.
func (s *Store) Disabled(name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.disabled[name]
}

// Sources returns the names of every known source.
func (s *Store) Sources() []string {
	var out []string
	for _, src := range s.srcs {
		out = append(out, src.Name())
	}
	return out
}

// DefaultCachePath is ~/Library/Caches/tokmon/state.gob on macOS.
func DefaultCachePath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".cache")
	}
	return filepath.Join(dir, "tokmon", "state.gob")
}

// Load restores persisted units; a missing or stale cache is not an error.
func (s *Store) Load() {
	if s.path == "" {
		return
	}
	f, err := os.Open(s.path)
	if err != nil {
		return
	}
	defer f.Close()
	var st diskState
	if gob.NewDecoder(f).Decode(&st) != nil {
		return
	}
	if st.Units == nil {
		st.Units = map[string]unit{}
	}
	if st.Version != cacheVersion {
		// Live logs are re-parsed by the new parser. Gone units cannot be,
		// so their old results are the only record left: keep them.
		for p, u := range st.Units {
			if !u.Gone {
				delete(st.Units, p)
			}
		}
	}
	s.mu.Lock()
	s.units = st.Units
	s.rebuild()
	s.mu.Unlock()
}

// Save persists the units atomically. Each call writes its own temp file, so
// concurrent saves (other tokmon processes) never interleave.
func (s *Store) Save() error {
	if s.path == "" {
		return nil
	}
	s.rmu.Lock()
	defer s.rmu.Unlock()
	err := s.save()
	s.mu.Lock()
	s.saveErr = err
	s.mu.Unlock()
	return err
}

func (s *Store) save() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(s.path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after a successful rename
	s.mu.RLock()
	err = gob.NewEncoder(f).Encode(diskState{Version: cacheVersion, Units: s.units})
	s.mu.RUnlock()
	if err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

type job struct {
	src  source.Source
	path string
	fp   string
}

// Refresh re-parses changed units. Units whose log disappeared are kept and
// marked Gone. It returns true when anything changed.
func (s *Store) Refresh() bool {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	var jobs []job
	seen := map[string]bool{}
	var errs []error
	s.mu.RLock()
	for _, src := range s.srcs {
		if s.disabled[src.Name()] {
			continue
		}
		paths, err := src.Units()
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", src.Name(), err))
		}
		for _, p := range paths {
			seen[p] = true
			fp, err := src.Fingerprint(p)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s %s: %w", src.Name(), p, err))
				continue
			}
			if u, ok := s.units[p]; ok && u.FP == fp && u.Source == src.Name() && !u.Gone {
				continue
			}
			jobs = append(jobs, job{src, p, fp})
		}
	}
	gone := 0
	for p, u := range s.units {
		if !seen[p] && !u.Gone && !s.disabled[u.Source] {
			gone++
		}
	}
	s.mu.RUnlock()
	if len(jobs) == 0 && gone == 0 {
		s.mu.Lock()
		s.Errors = errs
		s.mu.Unlock()
		return false
	}

	type done struct {
		job
		res source.Result
		err error
	}
	in := make(chan job)
	out := make(chan done)
	var wg sync.WaitGroup
	for i := 0; i < max(1, s.Workers); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range in {
				r, err := j.src.Parse(j.path)
				out <- done{j, r, err}
			}
		}()
	}
	go func() {
		for _, j := range jobs {
			in <- j
		}
		close(in)
		wg.Wait()
		close(out)
	}()
	results := make([]done, 0, len(jobs))
	for d := range out {
		results = append(results, d)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for p, u := range s.units {
		if !seen[p] && !u.Gone && !s.disabled[u.Source] {
			u.Gone = true
			s.units[p] = u
		}
	}
	for _, d := range results {
		if d.err != nil {
			errs = append(errs, fmt.Errorf("%s %s: %w", d.src.Name(), d.path, d.err))
			continue
		}
		s.units[d.path] = unit{Source: d.src.Name(), FP: d.fp, Res: d.res}
	}
	s.Errors = errs
	s.rebuild()
	return true
}

// rebuild derives the deduped, priced event list. Caller holds mu.
func (s *Store) rebuild() {
	byID := map[string]model.UsageEvent{}
	var limits []model.LimitStatus
	// Fixed order so ties in the dedupe below always pick the same copy;
	// live units first so their session/project win over gone ones.
	paths := make([]string, 0, len(s.units))
	for p := range s.units {
		paths = append(paths, p)
	}
	sort.Slice(paths, func(i, j int) bool {
		a, b := s.units[paths[i]], s.units[paths[j]]
		if a.Gone != b.Gone {
			return !a.Gone
		}
		return paths[i] < paths[j]
	})
	for _, p := range paths {
		u := s.units[p]
		if s.disabled[u.Source] {
			continue
		}
		for _, e := range u.Res.Events {
			// Streaming writes the same response several times with growing
			// output; keep the most complete copy.
			if old, ok := byID[e.ID]; ok && old.Out >= e.Out {
				continue
			}
			byID[e.ID] = e
		}
		limits = append(limits, u.Res.Limits...)
	}
	evs := make([]model.UsageEvent, 0, len(byID))
	for _, e := range byID {
		s.prices.Apply(&e)
		if e.ReportedCost > 0 {
			e.CostUSD, e.Priced = e.ReportedCost, true
		}
		evs = append(evs, e)
	}
	sort.Slice(evs, func(i, j int) bool {
		if evs[i].Time.Equal(evs[j].Time) {
			return evs[i].ID < evs[j].ID
		}
		return evs[i].Time.Before(evs[j].Time)
	})
	s.events = evs
	s.limits = latestLimits(limits)
}

// latestLimits keeps the most recent observation per provider+window.
func latestLimits(all []model.LimitStatus) []model.LimitStatus {
	best := map[string]model.LimitStatus{}
	for _, l := range all {
		k := l.Provider + "/" + l.Window
		if b, ok := best[k]; !ok || l.Updated.After(b.Updated) {
			best[k] = l
		}
	}
	out := make([]model.LimitStatus, 0, len(best))
	for _, l := range best {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].ResetsAt.Before(out[j].ResetsAt)
	})
	return out
}

// SetPrices swaps the price table and re-prices every event.
func (s *Store) SetPrices(t *pricing.Table) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prices = t
	s.rebuild()
}

// Events returns the shared, read-only event slice.
func (s *Store) Events() []model.UsageEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.events
}

// Limits returns the latest limit windows recorded in logs.
func (s *Store) Limits() []model.LimitStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.limits
}

// Errs returns errors from the last refresh and the last save.
func (s *Store) Errs() []error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.saveErr == nil {
		return s.Errors
	}
	out := append([]error(nil), s.Errors...)
	return append(out, fmt.Errorf("cache save: %w", s.saveErr))
}

// GoneUnits counts cached units whose log file no longer exists.
func (s *Store) GoneUnits() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, u := range s.units {
		if u.Gone {
			n++
		}
	}
	return n
}
