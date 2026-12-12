// Package update checks GitHub for a newer tokmon release and reinstalls
// tokmon the same way it was installed (Homebrew, go install, or a release
// binary).
//
// The check is one unauthenticated GET to the GitHub releases API. It sends
// no usage data. Its result is cached in the user cache dir and shared by
// every tokmon process, so the network is used at most once per CheckEvery.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

const (
	Repo       = "jauharibill/tokmon"
	Module     = "github.com/jauharibill/tokmon/cmd/tokmon"
	TapFormula = "jauharibill/tap/tokmon"

	// CheckEvery is the minimum time between two network checks.
	CheckEvery = 24 * time.Hour
	// retryAfterError is how long a failed check waits before trying again.
	retryAfterError = time.Hour
)

var (
	apiBase    = "https://api.github.com"
	httpClient = &http.Client{Timeout: 20 * time.Second}
)

// State is the cached result of the last check.
type State struct {
	CheckedAt time.Time         `json:"checked_at"`
	NextCheck time.Time         `json:"next_check"`
	Latest    string            `json:"latest,omitempty"` // tag, e.g. v0.4.1
	URL       string            `json:"url,omitempty"`    // release page
	Published time.Time         `json:"published,omitempty"`
	Assets    map[string]string `json:"assets,omitempty"` // file name -> download URL
	ETag      string            `json:"etag,omitempty"`
	LastError string            `json:"last_error,omitempty"`
}

// Due reports whether a network check is due at now.
func (s State) Due(now time.Time) bool { return s.NextCheck.IsZero() || !now.Before(s.NextCheck) }

// Newer reports whether the cached latest release is newer than current.
func (s State) Newer(current string) bool { return Newer(current, s.Latest) }

// Newer reports whether latest is a newer semantic version than current.
// A development build ("dev") is never reported as outdated.
func Newer(current, latest string) bool {
	if !semver.IsValid(current) || !semver.IsValid(latest) {
		return false
	}
	return semver.Compare(latest, current) > 0
}

func statePath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "tokmon", "update.json")
}

// Load returns the cached state without touching the network.
func Load() State {
	var s State
	if b, err := os.ReadFile(statePath()); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func save(s State) error {
	p := statePath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Check returns the latest release. It uses the cache unless force is set or
// the cache is older than CheckEvery. Errors are recorded in the state and
// the previous result is kept.
func Check(ctx context.Context, force bool, now time.Time) (State, error) {
	s := Load()
	if !force && !s.Due(now) {
		return s, nil
	}
	rel, etag, notModified, err := fetchLatest(ctx, s.ETag)
	s.CheckedAt = now
	if err != nil {
		s.LastError = err.Error()
		s.NextCheck = now.Add(retryAfterError)
		_ = save(s)
		return s, err
	}
	s.LastError = ""
	s.NextCheck = now.Add(CheckEvery)
	if !notModified {
		s.Latest, s.URL, s.Published, s.Assets, s.ETag = rel.Tag, rel.URL, rel.Published, rel.Assets, etag
	}
	return s, save(s)
}

type release struct {
	Tag       string
	URL       string
	Published time.Time
	Assets    map[string]string
}

func fetchLatest(ctx context.Context, etag string) (release, string, bool, error) {
	var rel release
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/repos/"+Repo+"/releases/latest", nil)
	if err != nil {
		return rel, "", false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "tokmon-update-check")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return rel, "", false, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotModified:
		return rel, etag, true, nil
	case resp.StatusCode == http.StatusNotFound:
		return rel, "", false, errors.New("no published release found")
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
		return rel, "", false, fmt.Errorf("GitHub rate limit (HTTP %d), will retry later", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return rel, "", false, fmt.Errorf("GitHub API: HTTP %d", resp.StatusCode)
	}
	var body struct {
		TagName     string    `json:"tag_name"`
		HTMLURL     string    `json:"html_url"`
		PublishedAt time.Time `json:"published_at"`
		Draft       bool      `json:"draft"`
		Prerelease  bool      `json:"prerelease"`
		Assets      []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&body); err != nil {
		return rel, "", false, fmt.Errorf("GitHub API: %w", err)
	}
	if !semver.IsValid(body.TagName) {
		return rel, "", false, fmt.Errorf("latest release tag %q is not a version", body.TagName)
	}
	rel = release{Tag: body.TagName, URL: body.HTMLURL, Published: body.PublishedAt, Assets: map[string]string{}}
	for _, a := range body.Assets {
		rel.Assets[a.Name] = a.URL
	}
	return rel, resp.Header.Get("ETag"), false, nil
}

// AssetName is the release archive for this platform, e.g.
// tokmon_0.4.1_darwin_arm64.tar.gz.
func AssetName(tag string) string {
	return fmt.Sprintf("tokmon_%s_%s_%s.tar.gz", strings.TrimPrefix(tag, "v"), runtime.GOOS, runtime.GOARCH)
}
