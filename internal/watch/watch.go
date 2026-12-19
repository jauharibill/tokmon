// Package watch reports filesystem activity under a set of directories so a
// UI can react to log writes as they happen instead of waiting for a poll.
package watch

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Target is a directory to watch. Recurse follows existing and newly created
// subdirectories; false watches only Path itself (cheap for directories that
// also hold large unrelated trees, such as a tool's data directory).
type Target struct {
	Path    string
	Recurse bool
}

// Watcher calls onChange once per burst of changes under its roots, after a
// quiet period: sustained writing becomes one call per quiet interval. It
// follows subdirectories created while watching recursive targets. Safe for
// concurrent use.
type Watcher struct {
	fw       *fsnotify.Watcher
	quiet    time.Duration
	onChange func()

	mu        sync.Mutex
	roots     map[Target]bool // roots passed to Watch, so it costs nothing to re-offer them
	dirs      map[string]bool // directories currently watched
	recursive map[string]bool // watched directories whose new subdirectories are followed
	done      chan struct{}
	stopOnce  sync.Once
}

// Start watches dirs recursively and runs a background goroutine that calls
// onChange. Roots that do not exist yet are skipped; call Watch again to pick
// them up later. Stop ends the goroutine.
func Start(dirs []string, quiet time.Duration, onChange func()) (*Watcher, error) {
	targets := make([]Target, len(dirs))
	for i, d := range dirs {
		targets[i] = Target{Path: d, Recurse: true}
	}
	return StartTargets(targets, quiet, onChange)
}

// StartTargets is Start with per-directory recursion control.
func StartTargets(targets []Target, quiet time.Duration, onChange func()) (*Watcher, error) {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	w := &Watcher{
		fw:        fw,
		quiet:     quiet,
		onChange:  onChange,
		roots:     map[Target]bool{},
		dirs:      map[string]bool{},
		recursive: map[string]bool{},
		done:      make(chan struct{}),
	}
	w.WatchTargets(targets)
	go w.loop()
	return w, nil
}

// Watch adds dirs (and their subdirectories) that are not being watched yet.
// It is cheap to call repeatedly with the same list; a root that did not exist
// is retried on the next call instead of being marked as registered.
func (w *Watcher) Watch(dirs []string) {
	targets := make([]Target, len(dirs))
	for i, d := range dirs {
		targets[i] = Target{Path: d, Recurse: true}
	}
	w.WatchTargets(targets)
}

// WatchTargets adds targets that are not being watched yet.
func (w *Watcher) WatchTargets(targets []Target) {
	for _, t := range targets {
		w.mu.Lock()
		fresh := !w.roots[t]
		w.mu.Unlock()
		if !fresh {
			continue
		}
		ok := false
		if t.Recurse {
			ok = w.addTree(t.Path)
		} else {
			ok = w.add(t.Path, false)
		}
		if ok {
			w.mu.Lock()
			w.roots[t] = true
			w.mu.Unlock()
		}
	}
}

// Stop ends the background goroutine and releases the OS watch handles.
func (w *Watcher) Stop() {
	w.stopOnce.Do(func() {
		close(w.done)
		w.fw.Close()
	})
}

// addTree watches root and every directory below it, reporting whether the
// root itself could be watched.
func (w *Watcher) addTree(root string) bool {
	ok := false
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && w.add(p, true) {
			ok = true
		}
		return nil
	})
	return ok
}

func (w *Watcher) add(p string, recursive bool) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dirs[p] {
		if recursive {
			w.recursive[p] = true
		}
		return true
	}
	if err := w.fw.Add(p); err != nil {
		return false // vanished or not readable: the fallback poll still finds its files
	}
	w.dirs[p] = true
	if recursive {
		w.recursive[p] = true
	}
	return true
}

func (w *Watcher) loop() {
	// The first event of a burst arms a timer; when it expires the burst has
	// been quiet long enough and onChange runs once.
	var due <-chan time.Time
	for {
		select {
		case <-w.done:
			return
		case ev, ok := <-w.fw.Events:
			if !ok {
				return
			}
			w.handle(ev)
			if due == nil {
				due = time.After(w.quiet)
			}
		case <-due:
			due = nil
			w.drain()
			w.onChange()
		case <-w.fw.Errors:
			// Transient watch errors need no action: the caller still polls.
		}
	}
}

func (w *Watcher) handle(ev fsnotify.Event) {
	if ev.Op&fsnotify.Create == 0 {
		return
	}
	if st, err := os.Stat(ev.Name); err == nil && st.IsDir() {
		w.mu.Lock()
		recursive := w.recursive[filepath.Dir(ev.Name)]
		w.mu.Unlock()
		if recursive {
			w.addTree(ev.Name) // new subdirectory: follow it from now on
		}
	}
}

// drain consumes events queued while the timer ran, following directories
// created in the meantime.
func (w *Watcher) drain() {
	for {
		select {
		case ev, ok := <-w.fw.Events:
			if !ok {
				return
			}
			w.handle(ev)
		default:
			return
		}
	}
}
