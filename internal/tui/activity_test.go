package tui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jauharibill/tokmon/internal/app"
)

// A burst of log writes reported by the watcher triggers an immediate
// refresh instead of waiting for the fallback tick; activity arriving during
// a refresh queues exactly one follow-up, then the loop goes quiet.
func TestActivityRefreshesNow(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".claude", "projects", "p"), 0o755); err != nil {
		t.Fatal(err)
	}
	a := app.New(app.Options{NoCache: true})
	m := newModel(a)
	defer func() {
		if m.watcher != nil {
			m.watcher.Stop()
		}
	}()
	if m.watcher == nil {
		t.Fatal("watcher not started although a source root exists")
	}
	m.loading = false // past the initial scan

	// Idle: the signal starts a refresh and re-arms the listener.
	m.activity <- struct{}{}
	m2, cmd := m.Update(activityMsg{})
	got := m2.(Model)
	if !got.loading || cmd == nil || got.pending {
		t.Fatal("activity while idle did not start a refresh")
	}

	// Mid-refresh: it only queues.
	m3, cmd := got.Update(activityMsg{})
	if g := m3.(Model); !g.pending || cmd != nil {
		t.Fatal("activity during a refresh did not queue a follow-up")
	}

	// Data lands: the queued activity starts one follow-up refresh.
	m4, cmd := m3.Update(refreshedMsg{})
	if g := m4.(Model); !g.loading || cmd == nil || g.pending {
		t.Fatal("follow-up refresh did not start")
	}

	// And then stops: no endless refresh loop without new activity.
	m5, cmd := m4.Update(refreshedMsg{})
	if g := m5.(Model); g.loading || g.pending || cmd != nil {
		t.Fatal("refresh loop did not settle")
	}
}
