package report

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Render returns the overview in a format: json, text or png.
func Render(ov Overview, format string) ([]byte, error) {
	switch format {
	case "json":
		b, err := json.MarshalIndent(ov, "", "  ")
		return append(b, '\n'), err
	case "text", "txt", "md":
		return []byte(Text(ov)), nil
	case "png":
		return PNG(ov)
	}
	return nil, fmt.Errorf("unknown format %q (use json, text or png)", format)
}

// ExportDir is where images are written when no path is given.
func ExportDir() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".cache")
	}
	return filepath.Join(dir, "tokmon", "exports")
}

// SaveImage writes a PNG under ExportDir and returns its absolute path.
// Older exports beyond the newest 20 are removed.
func SaveImage(png []byte, name string, now time.Time) (string, error) {
	dir := ExportDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(dir, fmt.Sprintf("%s-%s.png", name, now.Format("20060102-150405")))
	if err := os.WriteFile(p, png, 0o600); err != nil {
		return "", err
	}
	if old, _ := filepath.Glob(filepath.Join(dir, "*.png")); len(old) > 20 {
		for _, f := range old[:len(old)-20] { // names sort by time within a prefix
			_ = os.Remove(f)
		}
	}
	return p, nil
}
