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

const cacheVersion = 4 // bump whenever a parser changes what it emits

type unit struct {
	Source string
	FP     string
	Res    source.Result
}

type diskState struct {
	Version int
	Units   map[string]unit
}

// Store is safe for one writer (Refresh) and concurrent readers.
type Store struct {
	mu      sync.RWMutex
	srcs    []source.Source
	prices  *pricing.Table
	units   map[string]unit
	path    string
	events  []model.UsageEvent // derived, priced, deduped, time-sorted
	limits  []model.LimitStatus
	Errors  []error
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
		dir = filepath.Join(os.Getenv("HOME"), ".cache")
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
	if gob.NewDecoder(f).Decode(&st) != nil || st.Version != cacheVersion {
		return
	}
	s.mu.Lock()
	s.units = st.Units
	s.rebuild()
	s.mu.Unlock()
}

// Save persists the units atomically.
func (s *Store) Save() error {
	if s.path == "" {
		return nil
	}
	s.mu.RLock()
	st := diskState{Version: cacheVersion, Units: s.units}
	defer s.mu.RUnlock()
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := gob.NewEncoder(f).Encode(st); err != nil {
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

// Refresh re-parses changed units and drops deleted ones.
// It returns true when anything changed.
func (s *Store) Refresh() bool {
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
				continue
			}
			if u, ok := s.units[p]; ok && u.FP == fp && u.Source == src.Name() {
				continue
			}
			jobs = append(jobs, job{src, p, fp})
		}
	}
	removed := 0
	for p, u := range s.units {
		if !seen[p] && !s.disabled[u.Source] {
			removed++
		}
	}
	s.mu.RUnlock()
	if len(jobs) == 0 && removed == 0 {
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
		if !seen[p] && !s.disabled[u.Source] {
			delete(s.units, p)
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
	for _, u := range s.units {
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

// Errs returns errors from the last refresh.
func (s *Store) Errs() []error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Errors
}
