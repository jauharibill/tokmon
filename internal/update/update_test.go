package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		cur, latest string
		want        bool
	}{
		{"v0.4.0", "v0.4.1", true},
		{"v0.4.1", "v0.4.1", false},
		{"v0.5.0", "v0.4.1", false},
		{"v0.4.1-0.20261212010101-abcdef123456", "v0.4.1", true}, // pseudo-version after v0.4.0
		{"dev", "v9.0.0", false},
		{"v0.4.0", "", false},
	}
	for _, c := range cases {
		if got := Newer(c.cur, c.latest); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.cur, c.latest, got)
		}
	}
}

func fakeHome(t *testing.T) {
	t.Helper()
	d := t.TempDir()
	t.Setenv("HOME", d)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(d, ".cache"))
}

func TestCheckCachesAndUsesETag(t *testing.T) {
	fakeHome(t)
	var calls, conditional atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/repos/"+Repo+"/releases/latest" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("If-None-Match") == `"e1"` {
			conditional.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"e1"`)
		fmt.Fprint(w, `{"tag_name":"v0.9.0","html_url":"https://example/rel","published_at":"2026-12-12T00:00:00Z",
			"assets":[{"name":"checksums.txt","browser_download_url":"https://example/sums"}]}`)
	}))
	defer srv.Close()
	apiBase = srv.URL
	defer func() { apiBase = "https://api.github.com" }()

	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	st, err := Check(context.Background(), false, now)
	if err != nil || st.Latest != "v0.9.0" || st.Assets["checksums.txt"] == "" || !st.Newer("v0.4.0") {
		t.Fatalf("first check: %+v %v", st, err)
	}
	// within CheckEvery: served from cache, no request
	if _, err := Check(context.Background(), false, now.Add(time.Hour)); err != nil || calls.Load() != 1 {
		t.Fatalf("cached check made a request: calls=%d err=%v", calls.Load(), err)
	}
	// due again: conditional request, 304 keeps the result
	st, err = Check(context.Background(), false, now.Add(CheckEvery+time.Minute))
	if err != nil || conditional.Load() != 1 || st.Latest != "v0.9.0" {
		t.Fatalf("conditional: %+v %v conditional=%d", st, err, conditional.Load())
	}
	if Load().Latest != "v0.9.0" {
		t.Fatal("state not saved")
	}
}

func TestCheckErrorKeepsLastResult(t *testing.T) {
	fakeHome(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	apiBase = srv.URL
	defer func() { apiBase = "https://api.github.com" }()
	now := time.Now()
	_ = save(State{Latest: "v0.4.0", NextCheck: now.Add(-time.Minute)})
	st, err := Check(context.Background(), false, now)
	if err == nil || st.Latest != "v0.4.0" || st.LastError == "" || !st.NextCheck.Equal(now.Add(retryAfterError)) {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestDetect(t *testing.T) {
	dir := t.TempDir()
	noLook := func(string) (string, error) { return "", errors.New("not found") }
	look := func(n string) (string, error) { return "/usr/bin/" + n, nil }

	// Homebrew: brew next to the Cellar
	prefix := filepath.Join(dir, "brew")
	os.MkdirAll(filepath.Join(prefix, "bin"), 0o755)
	os.WriteFile(filepath.Join(prefix, "bin", "brew"), nil, 0o755)
	p := detect(filepath.Join(prefix, "Cellar", "tokmon", "0.4.0", "bin", "tokmon"), "v0.4.0", "", noLook)
	if p.Method != Homebrew || p.Tool != filepath.Join(prefix, "bin", "brew") {
		t.Fatalf("homebrew: %+v", p)
	}
	if p := detect(filepath.Join(dir, "tokmon"), "v0.4.0", "", noLook); p.Method != Binary {
		t.Fatalf("binary: %+v", p)
	}
	if p := detect("/nonexistent-dir/tokmon", "v0.4.0", "", noLook); p.Method != Unknown || p.Reason == "" {
		t.Fatalf("unwritable binary: %+v", p)
	}
	if p := detect("/x/go/bin/tokmon", "", "v0.4.0", look); p.Method != GoInstall || p.Tool != "/usr/bin/go" {
		t.Fatalf("go install: %+v", p)
	}
	if p := detect("/x/go/bin/tokmon", "", "v0.4.0", noLook); p.Method != Unknown {
		t.Fatalf("go missing: %+v", p)
	}
	for _, mv := range []string{"(devel)", "v0.0.0-20261212-abc+dirty", ""} {
		if p := detect("/x/bin/tokmon", "", mv, look); p.Method != Unknown {
			t.Fatalf("dev %q: %+v", mv, p)
		}
	}
}

func TestDetectApt(t *testing.T) {
	dir := t.TempDir()
	receipt := filepath.Join(dir, "tokmon.list")
	old := dpkgList
	dpkgList = receipt
	t.Cleanup(func() { dpkgList = old })
	look := func(name string) (string, error) { return "/usr/bin/" + name, nil }

	// No receipt yet: a binary in /usr/bin is still just a binary.
	if p := detect("/usr/bin/tokmon", "v0.9.0", "", look); p.Method == Apt {
		t.Fatalf("apt without dpkg receipt: %+v", p)
	}
	if err := os.WriteFile(receipt, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	p := detect("/usr/bin/tokmon", "v0.9.0", "", look)
	if p.Method != Apt {
		t.Fatalf("apt install: %+v", p)
	}
	if cmd := p.Command("v0.10.0"); !strings.Contains(cmd, "apt install --only-upgrade tokmon") {
		t.Fatalf("command = %q", cmd)
	}
	// A go install into ~/go/bin is not dpkg's, receipt or not.
	if p := detect(filepath.Join(dir, "tokmon"), "", "v0.9.0", look); p.Method != GoInstall {
		t.Fatalf("go install under an apt receipt: %+v", p)
	}
}

// TestInstallBinary serves a fake release whose "tokmon" is a shell script
// that prints a version, and checks download, checksum, replace and verify.
func TestInstallBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script binary")
	}
	tag := "v0.9.0"
	script := []byte("#!/bin/sh\necho tokmon " + tag + "\n")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	dirName := "tokmon_0.9.0_" + runtime.GOOS + "_" + runtime.GOARCH
	tw.WriteHeader(&tar.Header{Name: dirName + "/README.md", Mode: 0o644, Size: 2, Typeflag: tar.TypeReg})
	tw.Write([]byte("hi"))
	tw.WriteHeader(&tar.Header{Name: dirName + "/tokmon", Mode: 0o755, Size: int64(len(script)), Typeflag: tar.TypeReg})
	tw.Write(script)
	tw.Close()
	gz.Close()
	arch := buf.Bytes()
	sum := sha256.Sum256(arch)
	sums := hex.EncodeToString(sum[:]) + "  " + AssetName(tag) + "\n"

	bad := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sums":
			if bad {
				fmt.Fprint(w, "0000  "+AssetName(tag)+"\n")
				return
			}
			fmt.Fprint(w, sums)
		case "/arch":
			w.Write(arch)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	st := State{Latest: tag, Assets: map[string]string{AssetName(tag): srv.URL + "/arch", "checksums.txt": srv.URL + "/sums"}}

	exe := filepath.Join(t.TempDir(), "tokmon")
	os.WriteFile(exe, []byte("#!/bin/sh\necho tokmon v0.4.0\n"), 0o755)
	plan := Plan{Method: Binary, Exe: exe}

	bad = true
	if _, err := Install(context.Background(), plan, st, tag); err == nil {
		t.Fatal("checksum mismatch was installed")
	}
	if v, _ := binaryVersion(context.Background(), exe); v != "v0.4.0" {
		t.Fatalf("old binary changed after a failed install: %s", v)
	}
	bad = false
	res, err := Install(context.Background(), plan, st, tag)
	if err != nil || res.Version != tag || res.Exe != exe {
		t.Fatalf("install: %+v %v", res, err)
	}
	if fi, _ := os.Stat(exe); fi.Mode().Perm()&0o100 == 0 {
		t.Fatal("new binary is not executable")
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(exe), ".tokmon-new-*"))
	if len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

func TestInstallUnknownExplains(t *testing.T) {
	_, err := Install(context.Background(), Plan{Reason: "development build"}, State{}, "v1.0.0")
	if err == nil || err.Error() != "development build" {
		t.Fatal(err)
	}
}
