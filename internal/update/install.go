package update

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/jauharibill/tokmon/internal/version"
)

// Method is how this tokmon was installed, and so how it is updated.
type Method int

const (
	Unknown Method = iota
	Homebrew
	GoInstall
	Binary
	Apt
)

func (m Method) String() string {
	switch m {
	case Homebrew:
		return "Homebrew"
	case GoInstall:
		return "go install"
	case Binary:
		return "release binary"
	case Apt:
		return "apt"
	}
	return "unknown"
}

// Plan says how an update would be installed.
type Plan struct {
	Method Method
	Exe    string // the running executable, symlinks resolved
	Tool   string // brew or go binary, when needed
	Reason string // why Method is Unknown
}

// Command describes the install for display.
func (p Plan) Command(tag string) string {
	switch p.Method {
	case Homebrew:
		return "brew upgrade " + TapFormula
	case GoInstall:
		return "go install " + Module + "@" + tag
	case Binary:
		return "download " + AssetName(tag) + ", verify SHA-256, replace " + p.Exe
	case Apt:
		return "sudo apt update && sudo apt install --only-upgrade tokmon"
	}
	return ""
}

// Detect inspects the running executable.
func Detect() Plan {
	exe, err := os.Executable()
	if err != nil {
		return Plan{Reason: "cannot find the running executable: " + err.Error()}
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	cleanupOld(exe)
	mod := ""
	if bi, ok := debug.ReadBuildInfo(); ok {
		mod = bi.Main.Version
	}
	return detect(exe, version.Version, mod, exec.LookPath)
}

func detect(exe, ldVersion, modVersion string, lookPath func(string) (string, error)) Plan {
	p := Plan{Exe: exe}
	// <prefix>/Cellar/tokmon/<version>/bin/tokmon
	if i := strings.Index(exe, "/Cellar/tokmon/"); i >= 0 {
		brew := filepath.Join(exe[:i], "bin", "brew")
		if _, err := os.Stat(brew); err != nil {
			if b, err := lookPath("brew"); err == nil {
				brew = b
			} else {
				p.Reason = "installed with Homebrew, but brew was not found"
				return p
			}
		}
		p.Method, p.Tool = Homebrew, brew
		return p
	}
	// apt keeps its receipts here; replacing the binary behind dpkg's back
	// would leave the package database describing a file it no longer owns.
	if isAptInstall(exe) {
		p.Method = Apt
		return p
	}
	if ldVersion != "" {
		p.Method = Binary
		if err := writableDir(filepath.Dir(exe)); err != nil {
			p.Method, p.Reason = Unknown, "release binary in a folder tokmon cannot write ("+filepath.Dir(exe)+"); download the new release by hand"
		}
		return p
	}
	if semver.IsValid(modVersion) && !strings.Contains(modVersion, "+dirty") {
		goBin, err := lookPath("go")
		if err != nil {
			p.Reason = "installed with go install, but go is not on PATH"
			return p
		}
		p.Method, p.Tool = GoInstall, goBin
		return p
	}
	p.Reason = "development build; update the source and rebuild"
	return p
}

// dpkgList is the receipt apt writes for the tokmon package; tests point it
// elsewhere.
var dpkgList = "/var/lib/dpkg/info/tokmon.list"

func isAptInstall(exe string) bool {
	if !strings.HasPrefix(exe, "/usr/bin/") && !strings.HasPrefix(exe, "/usr/sbin/") {
		return false
	}
	_, err := os.Stat(dpkgList)
	return err == nil
}

func writableDir(dir string) error {
	f, err := os.CreateTemp(dir, ".tokmon-write-test-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// Result is the outcome of Install.
type Result struct {
	Version string // version reported by the new binary
	Exe     string // path of the new binary, for a restart
	Output  string // tail of the tool's output
}

// Install installs release tag using plan, then runs the new binary to
// confirm its version.
func Install(ctx context.Context, plan Plan, st State, tag string) (Result, error) {
	var res Result
	var out []byte
	var err error
	switch plan.Method {
	case Homebrew:
		// brew upgrade only sees a new formula after the tap is updated.
		env := append(os.Environ(), "HOMEBREW_NO_ENV_HINTS=1", "HOMEBREW_NO_AUTO_UPDATE=1")
		if out, err = run(ctx, env, plan.Tool, "update", "--quiet"); err != nil {
			return res, fmt.Errorf("brew update: %w\n%s", err, tail(out))
		}
		var o2 []byte
		o2, err = run(ctx, env, plan.Tool, "upgrade", TapFormula)
		out = append(out, o2...)
		if err != nil {
			return res, fmt.Errorf("brew upgrade: %w\n%s", err, tail(out))
		}
		// the new keg has a new path; the stable link is <prefix>/bin/tokmon
		res.Exe = filepath.Join(filepath.Dir(plan.Tool), "tokmon")
	case GoInstall:
		env := append(os.Environ(), "GOBIN="+filepath.Dir(plan.Exe), "GOTOOLCHAIN=auto")
		if out, err = run(ctx, env, plan.Tool, "install", Module+"@"+tag); err != nil {
			return res, fmt.Errorf("go install: %w\n%s", err, tail(out))
		}
		res.Exe = plan.Exe
	case Binary:
		if err = replaceBinary(ctx, plan.Exe, st, tag); err != nil {
			return res, err
		}
		res.Exe = plan.Exe
	case Apt:
		return res, errors.New("tokmon is installed by apt: run \"sudo apt update && sudo apt install --only-upgrade tokmon\"")
	default:
		return res, errors.New(plan.Reason)
	}
	res.Output = tail(out)
	v, err := binaryVersion(ctx, res.Exe)
	if err != nil {
		return res, fmt.Errorf("installed, but the new binary did not run: %w", err)
	}
	res.Version = v
	if semver.Compare(v, tag) < 0 {
		if plan.Method == Homebrew {
			return res, fmt.Errorf("Homebrew still has %s; the tap formula for %s is not published yet, try again later", v, tag)
		}
		return res, fmt.Errorf("installed binary reports %s, expected %s", v, tag)
	}
	return res, nil
}

func run(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	cmd.Stdin = nil
	return cmd.CombinedOutput()
}

func binaryVersion(ctx context.Context, exe string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "version").Output()
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(out)) // "tokmon v0.4.1"
	if len(f) < 2 {
		return "", fmt.Errorf("unexpected output %q", strings.TrimSpace(string(out)))
	}
	return f[1], nil
}

func tail(b []byte) string {
	s := strings.TrimSpace(string(b))
	lines := strings.Split(s, "\n")
	if len(lines) > 6 {
		lines = lines[len(lines)-6:]
	}
	return strings.Join(lines, "\n")
}

// replaceBinary downloads the release archive for this platform, checks it
// against checksums.txt, and atomically replaces exe.
func replaceBinary(ctx context.Context, exe string, st State, tag string) error {
	name := AssetName(tag)
	base := "https://github.com/" + Repo + "/releases/download/" + tag + "/"
	archURL, sumURL := base+name, base+"checksums.txt"
	if u := st.Assets[name]; u != "" {
		archURL = u
	}
	if u := st.Assets["checksums.txt"]; u != "" {
		sumURL = u
	}
	sums, err := download(ctx, sumURL, 1<<20)
	if err != nil {
		return fmt.Errorf("checksums: %w", err)
	}
	want := ""
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) == 2 && f[1] == name {
			want = f[0]
		}
	}
	if want == "" {
		return fmt.Errorf("no release archive for this platform (%s)", name)
	}
	arch, err := download(ctx, archURL, 200<<20)
	if err != nil {
		return fmt.Errorf("download %s: %w", name, err)
	}
	if got := sha256.Sum256(arch); hex.EncodeToString(got[:]) != want {
		return fmt.Errorf("checksum mismatch for %s: refusing to install", name)
	}
	bin, err := extractTokmon(arch)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".tokmon-new-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(bin); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}
	return replaceExe(tmp.Name(), exe)
}

func download(ctx context.Context, url string, limit int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "tokmon-update")
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

func extractTokmon(arch []byte) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(arch))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil, errors.New("archive has no tokmon binary")
		}
		if err != nil {
			return nil, err
		}
		// The Windows archive carries tokmon.exe; the binary is the same.
		if h.Typeflag == tar.TypeReg && strings.TrimSuffix(filepath.Base(h.Name), ".exe") == "tokmon" {
			return io.ReadAll(io.LimitReader(tr, 200<<20))
		}
	}
}
