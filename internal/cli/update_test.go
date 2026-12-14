package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runUpdate(t *testing.T, current string, args ...string) (string, string, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/ajchili/breview/releases/latest" {
			t.Errorf("unexpected request %s", r.URL.Path) // nothing may be downloaded
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"tag_name":"v1.4.0","html_url":"https://example/rel","assets":[]}`)
	}))
	defer srv.Close()
	exe := filepath.Join(t.TempDir(), "breview")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	cmd := NewRootCmd(Deps{
		HTTPClient:   srv.Client(),
		Stdin:        strings.NewReader(""),
		Stdout:       &out,
		Stderr:       &errb,
		Version:      current,
		UpdateAPIURL: srv.URL,
		Executable:   exe,
	})
	cmd.SetArgs(append([]string{"--config", filepath.Join(t.TempDir(), "c.yaml")}, args...))
	err := cmd.Execute()
	if b, _ := os.ReadFile(exe); string(b) != "old" && err == nil && strings.Contains(strings.Join(args, " "), "--check") {
		t.Error("--check replaced the binary")
	}
	return out.String(), errb.String(), err
}

func TestUpdateCommand(t *testing.T) {
	for _, tc := range []struct {
		current string
		args    []string
		want    string
	}{
		{"v1.4.0", []string{"update"}, "breview v1.4.0 is up to date"},
		{"v1.3.0", []string{"update", "--check"}, "breview v1.4.0 is available (you have v1.3.0)"},
		{"dev", []string{"update"}, "development build; the latest release is v1.4.0"},
		{"v1.3.0", []string{"--version"}, "v1.3.0"},
	} {
		out, _, err := runUpdate(t, tc.current, tc.args...)
		if err != nil || !strings.Contains(out, tc.want) {
			t.Errorf("%s %v: out=%q err=%v", tc.current, tc.args, out, err)
		}
	}
	// A newer release without a build for this platform fails cleanly.
	if _, _, err := runUpdate(t, "v1.3.0", "update"); err == nil || !strings.Contains(err.Error(), "no build for this platform") {
		t.Errorf("err = %v", err)
	}
}
