package auth

import (
	"errors"
	"testing"
)

type memStore map[string]string

func (m memStore) Get(a string) (string, error) {
	t, ok := m[a]
	if !ok {
		return "", ErrNotFound
	}
	return t, nil
}
func (m memStore) Set(a, t string) error { m[a] = t; return nil }
func (m memStore) Delete(a string) error { delete(m, a); return nil }

func TestEnvVar(t *testing.T) {
	tests := map[string]string{
		"work-gh":    "BREVIEW_TOKEN_WORK_GH",
		"home_gitea": "BREVIEW_TOKEN_HOME_GITEA",
		"Corp2":      "BREVIEW_TOKEN_CORP2",
	}
	for in, want := range tests {
		if got := EnvVar(in); got != want {
			t.Errorf("EnvVar(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResolverPrefersEnv(t *testing.T) {
	r := Resolver{
		Store:  memStore{"work-gh": "from-keyring"},
		Getenv: func(k string) string { return map[string]string{"BREVIEW_TOKEN_WORK_GH": " from-env\n"}[k] },
	}
	tok, src, err := r.Token("work-gh")
	if err != nil || tok != "from-env" || src != SourceEnv {
		t.Fatalf("got %q %q %v", tok, src, err)
	}
}

func TestResolverFallsBackToKeyring(t *testing.T) {
	r := Resolver{Store: memStore{"a": "kt"}, Getenv: func(string) string { return "" }}
	tok, src, err := r.Token("a")
	if err != nil || tok != "kt" || src != SourceKeyring {
		t.Fatalf("got %q %q %v", tok, src, err)
	}
}

func TestResolverMissing(t *testing.T) {
	r := Resolver{Store: memStore{}, Getenv: func(string) string { return "" }}
	_, src, err := r.Token("a")
	if !errors.Is(err, ErrNotFound) || src != SourceNone {
		t.Fatalf("got %q %v", src, err)
	}
}
