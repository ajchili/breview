// Package version reports which breview build is running.
package version

import (
	"runtime/debug"
	"strings"
)

// Version is set by release builds:
//
//	-ldflags "-X github.com/ajchili/breview/internal/version.Version=1.2.3"
var Version = ""

// Dev is reported for builds that aren't a tagged release.
const Dev = "dev"

// String returns the running version as "v1.2.3", or Dev.
func String() string {
	return resolve(Version, debug.ReadBuildInfo)
}

func resolve(set string, info func() (*debug.BuildInfo, bool)) string {
	if set != "" {
		return "v" + strings.TrimPrefix(set, "v")
	}
	// `go install github.com/ajchili/breview/cmd/breview@v1.2.3` records
	// the module version; local builds record "(devel)".
	if bi, ok := info(); ok && strings.HasPrefix(bi.Main.Version, "v") && !strings.Contains(bi.Main.Version, "-0.") {
		return bi.Main.Version
	}
	return Dev
}
