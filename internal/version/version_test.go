package version

import (
	"runtime/debug"
	"testing"
)

func TestResolve(t *testing.T) {
	info := func(v string) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{Main: debug.Module{Version: v}}, true }
	}
	for _, tc := range []struct {
		set, module, want string
	}{
		{"1.3.0", "(devel)", "v1.3.0"},
		{"v1.3.0", "", "v1.3.0"},
		{"", "v1.2.0", "v1.2.0"},
		{"", "(devel)", Dev},
		{"", "v1.2.1-0.20261201000000-abcdef123456", Dev}, // pseudo-version
	} {
		if got := resolve(tc.set, info(tc.module)); got != tc.want {
			t.Errorf("resolve(%q, %q) = %q, want %q", tc.set, tc.module, got, tc.want)
		}
	}
}
