// Package source reads usage logs written by local AI tools.
package source

import (
	"bufio"
	"errors"
	"io"
	"os"

	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/watch"
)

// Result is what one log unit (a file, or a database) yields.
type Result struct {
	Events []model.UsageEvent
	Limits []model.LimitStatus
}

// Source enumerates log units and parses each one in full.
// Units are re-parsed only when their fingerprint (size+mtime) changes.
type Source interface {
	Name() string
	// Units returns the paths to watch. Each path must exist.
	Units() ([]string, error)
	// Fingerprint identifies the current state of a unit; "" means unknown.
	Fingerprint(path string) (string, error)
	Parse(path string) (Result, error)
}

// Watchable is implemented by sources whose activity can be spotted by
// watching the filesystem instead of re-scanning on a timer.
type Watchable interface {
	// WatchDirs returns directories whose changes indicate new log units or
	// new lines in existing ones. Directories that do not exist yet are
	// allowed (the tool may not be installed or may have run nowhere yet).
	WatchDirs() []watch.Target
}

// All returns every built-in source rooted at home.
func All(home string) []Source {
	return []Source{
		NewClaude(home),
		NewCodex(home),
		NewOpencode(home),
		NewPi(home),
		NewOmp(home),
		NewCopilot(home),
		NewHermes(home),
		NewKilo(home),
		NewCline(home),
		NewQwen(home),
		NewDeepseek(home),
	}
}

// eachLine calls fn for every complete or trailing line. Lines may be
// several MB (Claude tool results), so no fixed buffer limit.
func eachLine(path string, fn func([]byte)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return eachLineReader(f, fn)
}

func eachLineReader(r io.Reader, fn func([]byte)) error {
	br := bufio.NewReaderSize(r, 1<<20)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			fn(line)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func statFingerprint(paths ...string) (string, error) {
	fp := ""
	for i, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			if i > 0 && errors.Is(err, os.ErrNotExist) {
				continue // optional companion file (e.g. -wal)
			}
			return "", err
		}
		fp += st.ModTime().UTC().Format("20060102T150405.000000000") + ":" + itoa(st.Size()) + ";"
	}
	return fp, nil
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
