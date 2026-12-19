package watch

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// waitHits waits for n coalesced callbacks, failing the test if they do not
// arrive in time.
func waitHits(t *testing.T, hits chan struct{}, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		select {
		case <-hits:
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of %d callbacks arrived", i, n)
		}
	}
}

func TestBurstAndNewSubdir(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	hits := make(chan struct{}, 16)
	w, err := Start([]string{root}, 30*time.Millisecond, func() { hits <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	// A burst of writes in an existing subdirectory reports once.
	for i := 0; i < 5; i++ {
		if err := os.WriteFile(filepath.Join(root, "a", "x.jsonl"), []byte{byte(i)}, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	waitHits(t, hits, 1)

	// A subdirectory created after Start is followed: writing inside it works.
	sub := filepath.Join(root, "b", "c")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	// Give the create events a moment, then write inside the new tree.
	time.Sleep(100 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(sub, "y.jsonl"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitHits(t, hits, 1)

	// A file written directly under the root reports too.
	if err := os.WriteFile(filepath.Join(root, "z.jsonl"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitHits(t, hits, 1)
}

func TestMissingRootPickedUpByWatch(t *testing.T) {
	root := t.TempDir()
	ghost := filepath.Join(root, "later")
	hits := make(chan struct{}, 16)
	w, err := Start([]string{ghost}, 30*time.Millisecond, func() { hits <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	if err := os.Mkdir(ghost, 0o755); err != nil {
		t.Fatal(err)
	}
	w.Watch([]string{ghost}) // re-offering the root, as the fallback tick does
	if err := os.WriteFile(filepath.Join(ghost, "f.jsonl"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitHits(t, hits, 1)

	// Re-Watch with the same list adds no spurious callbacks.
	w.Watch([]string{ghost})
	select {
	case <-hits:
		t.Fatal("re-watch triggered a callback")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestTargetShallowDoesNotFollowSubdirs(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "heavy"), 0o755); err != nil {
		t.Fatal(err)
	}
	hits := make(chan struct{}, 16)
	w, err := StartTargets([]Target{{Path: root}}, 30*time.Millisecond, func() { hits <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	// Direct writes to the watched directory still report.
	if err := os.WriteFile(filepath.Join(root, "state.db"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitHits(t, hits, 1)

	// A subdirectory created under a shallow target is not added to the watch.
	sub := filepath.Join(root, "heavy", "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	w.mu.Lock()
	_, watched := w.dirs[sub]
	w.mu.Unlock()
	if watched {
		t.Fatalf("shallow target watched new subdirectory %s", sub)
	}
}
