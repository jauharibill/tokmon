// Package version reports which tokmon build is running.
package version

import "runtime/debug"

// Version is set by release builds:
//
//	go build -ldflags "-X github.com/jauharibill/tokmon/internal/version.Version=v0.4.0"
//
// When it is empty, the module version from `go install ...@vX.Y.Z` is used, and a
// local build reports "dev".
var Version string

// String returns the version, for example "v0.4.0" or "dev".
func String() string {
	if Version != "" {
		return Version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}
