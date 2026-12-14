// Package config loads, validates and saves breview's YAML configuration.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"gopkg.in/yaml.v3"
)

// Kind identifies a forge type.
type Kind string

// Supported forge kinds.
const (
	GitHub Kind = "github"
	GitLab Kind = "gitlab"
	Gitea  Kind = "gitea"
)

// Valid reports whether k is a supported forge kind.
func (k Kind) Valid() bool {
	switch k {
	case GitHub, GitLab, Gitea:
		return true
	}
	return false
}

// DefaultCollapse is used when review.collapse is not set in the config.
// Matching files start collapsed in the diff view but are always reviewable.
var DefaultCollapse = []string{
	// Markdown
	"**/*.md",
	"**/*.mdx",
	// Tests
	"**/*_test.go",
	"**/*.test.*",
	"**/*.spec.*",
	"**/test_*.py",
	"**/*_test.py",
	"**/__tests__/**",
	"**/tests/**",
	"**/testdata/**",
	// Lockfiles
	"**/go.sum",
	"**/package-lock.json",
	"**/yarn.lock",
	"**/pnpm-lock.yaml",
	"**/bun.lock",
	"**/bun.lockb",
	"**/Cargo.lock",
	"**/poetry.lock",
	"**/uv.lock",
	"**/Pipfile.lock",
	"**/Gemfile.lock",
	"**/composer.lock",
	"**/*.lock",
}

// Config is the root of config.yaml.
type Config struct {
	Accounts []Account `yaml:"accounts"`
	Review   Review    `yaml:"review,omitempty"`
	UI       UI        `yaml:"ui,omitempty"`
	// Updates is "auto" (default: install new releases in the
	// background), "notify" (only say one is out) or "off".
	Updates string `yaml:"updates,omitempty"`
	// Agent is the coding agent the review views can ask about a change.
	Agent Agent                  `yaml:"agent,omitempty"`
	Repos map[string]RepoOptions `yaml:"repos,omitempty"`
}

// Account is one login on one forge host.
type Account struct {
	Name string `yaml:"name"`
	Kind Kind   `yaml:"kind"`
	Host string `yaml:"host"`
	// APIURL overrides the API base URL derived from Kind and Host.
	APIURL string `yaml:"api_url,omitempty"`
	// Username is cached by `breview auth add` after verifying the token.
	Username string `yaml:"username,omitempty"`
	// Auth selects the token source. Empty means the OS keyring; "gh" runs
	// `gh auth token --hostname <host>` (GitHub accounts only); "glab" uses
	// the glab CLI's login (GitLab accounts only).
	Auth string `yaml:"auth,omitempty"`
	// GHUser picks one of several gh accounts on the same host (auth: gh).
	GHUser string `yaml:"gh_user,omitempty"`
	// TokenCommand is a shell command whose first output line is the token,
	// e.g. "glab config get token --host gitlab.com" or "op read op://…".
	TokenCommand string `yaml:"token_command,omitempty"`
}

// Account.Auth values that delegate to a forge's CLI.
const (
	AuthGH   = "gh"
	AuthGlab = "glab"
)

// UI holds display settings.
type UI struct {
	// Theme is "auto" (default: follow the terminal background), "dark"
	// or "light".
	Theme string `yaml:"theme,omitempty"`
	// Syntax names a Chroma style for code highlighting (e.g. "dracula",
	// "monokai"); empty uses GitHub's light or dark style.
	Syntax string `yaml:"syntax,omitempty"`
}

// Agent configures the coding agent CLI.
type Agent struct {
	// Command is the program and its arguments, e.g. [claude] or
	// [opencode, --model, anthropic/claude-sonnet-4-5]. A plain string is
	// split on spaces. Empty picks claude, then opencode, from PATH.
	Command Args `yaml:"command,omitempty"`
	// Ask is the non-interactive command for inline answers, for agents
	// other than claude and opencode (which breview already knows how to
	// run headless). "{prompt}" is replaced with the prompt, or it is
	// appended; the answer is read from stdout.
	Ask Args `yaml:"ask,omitempty"`
}

// Args is a command line, written in YAML as a list or a string.
type Args []string

// UnmarshalYAML accepts a list or a space-separated string.
func (a *Args) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*a = strings.Fields(n.Value)
		return nil
	}
	var list []string
	if err := n.Decode(&list); err != nil {
		return err
	}
	*a = list
	return nil
}

// Themes.
const (
	ThemeAuto  = "auto"
	ThemeDark  = "dark"
	ThemeLight = "light"
)

// ValidateUI checks UI settings; styleExists reports known syntax styles.
func ValidateUI(u UI, styleExists func(string) bool) error {
	switch u.Theme {
	case "", ThemeAuto, ThemeDark, ThemeLight:
	default:
		return fmt.Errorf("ui.theme %q: use auto, dark or light", u.Theme)
	}
	if u.Syntax != "" && !styleExists(u.Syntax) {
		return fmt.Errorf("ui.syntax %q is not a known style (see https://xyproto.github.io/splash/docs/)", u.Syntax)
	}
	return nil
}

// Review holds global review preferences.
type Review struct {
	// Collapse is a list of gitignore-style globs. nil means DefaultCollapse;
	// an explicit empty list collapses nothing.
	Collapse []string `yaml:"collapse,omitempty"`
}

// RepoOptions overrides review settings for one repo, keyed by
// "<host>/<owner>/<repo>".
type RepoOptions struct {
	Collapse []string `yaml:"collapse"`
}

// CollapsePatterns returns the effective collapse patterns for a repo key
// ("<host>/<owner>/<repo>"). Per-repo settings win over global ones.
func (c *Config) CollapsePatterns(repo string) []string {
	if r, ok := c.Repos[repo]; ok && r.Collapse != nil {
		return r.Collapse
	}
	if c.Review.Collapse != nil {
		return c.Review.Collapse
	}
	return DefaultCollapse
}

// Account returns the account with the given name.
func (c *Config) Account(name string) (*Account, bool) {
	for i := range c.Accounts {
		if c.Accounts[i].Name == name {
			return &c.Accounts[i], true
		}
	}
	return nil, false
}

// RemoveAccount deletes the named account. It reports whether it existed.
func (c *Config) RemoveAccount(name string) bool {
	for i := range c.Accounts {
		if c.Accounts[i].Name == name {
			c.Accounts = append(c.Accounts[:i], c.Accounts[i+1:]...)
			return true
		}
	}
	return false
}

var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// ValidateAccount checks a single account's fields.
func ValidateAccount(a Account) error {
	if !namePattern.MatchString(a.Name) {
		return fmt.Errorf("account name %q must start with a letter or digit and contain only letters, digits, '-' or '_'", a.Name)
	}
	if !a.Kind.Valid() {
		return fmt.Errorf("account %q: kind %q must be one of github, gitlab, gitea", a.Name, a.Kind)
	}
	if a.Host == "" {
		return fmt.Errorf("account %q: host is required", a.Name)
	}
	if strings.Contains(a.Host, "/") {
		return fmt.Errorf("account %q: host %q must be a bare hostname (use api_url for a custom API path)", a.Name, a.Host)
	}
	if a.APIURL != "" {
		u, err := url.Parse(a.APIURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("account %q: api_url %q must be an absolute http(s) URL", a.Name, a.APIURL)
		}
	}
	switch a.Auth {
	case "":
		if a.GHUser != "" {
			return fmt.Errorf("account %q: gh_user only applies with auth: gh", a.Name)
		}
	case AuthGH:
		if a.Kind != GitHub {
			return fmt.Errorf("account %q: auth: gh only works for github accounts (use token_command for %s)", a.Name, a.Kind)
		}
		if a.TokenCommand != "" {
			return fmt.Errorf("account %q: set either auth: gh or token_command, not both", a.Name)
		}
	case AuthGlab:
		if a.Kind != GitLab {
			return fmt.Errorf("account %q: auth: glab only works for gitlab accounts", a.Name)
		}
		if a.TokenCommand != "" || a.GHUser != "" {
			return fmt.Errorf("account %q: auth: glab can't be combined with token_command or gh_user", a.Name)
		}
	default:
		return fmt.Errorf("account %q: auth %q is not supported (leave it empty for the keyring, or use \"gh\" or \"glab\")", a.Name, a.Auth)
	}
	return nil
}

// Validate checks the whole config.
func (c *Config) Validate() error {
	seen := map[string]bool{}
	for _, a := range c.Accounts {
		if err := ValidateAccount(a); err != nil {
			return err
		}
		if seen[a.Name] {
			return fmt.Errorf("duplicate account name %q", a.Name)
		}
		seen[a.Name] = true
	}
	switch c.Updates {
	case "", "auto", "notify", "off":
	default:
		return fmt.Errorf("updates %q: use auto, notify or off", c.Updates)
	}
	return nil
}

// UpdateMode returns the updates setting, defaulting to "auto".
func (c *Config) UpdateMode() string {
	if c.Updates == "" {
		return "auto"
	}
	return c.Updates
}

// APIBaseURL returns the REST API base URL for the account, without a
// trailing slash.
func (a Account) APIBaseURL() string {
	if a.APIURL != "" {
		return strings.TrimRight(a.APIURL, "/")
	}
	switch a.Kind {
	case GitHub:
		if a.Host == "github.com" {
			return "https://api.github.com"
		}
		return "https://" + a.Host + "/api/v3" // GitHub Enterprise Server
	case GitLab:
		return "https://" + a.Host + "/api/v4"
	case Gitea:
		return "https://" + a.Host + "/api/v1"
	}
	return ""
}

// DefaultPath returns $XDG_CONFIG_HOME/breview/config.yaml, falling back to
// ~/.config/breview/config.yaml on every platform.
func DefaultPath() (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("locate home directory: %w", err)
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "breview", "config.yaml"), nil
}

// Load reads and validates the config at path. A missing file yields an
// empty config, so first-time users can run `breview auth add` directly.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &Config{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config %s: %w", path, err)
	}
	return &c, nil
}

// Save validates c and writes it to path atomically with 0600 permissions.
// Comments in an existing file are not preserved.
func Save(path string, c *Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	data, err := yaml.Marshal(c)
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.yaml")
	if err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write config: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("write config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	return nil
}

// Collapsed reports whether path matches any of the gitignore-style collapse
// patterns. Invalid patterns never match.
func Collapsed(patterns []string, path string) bool {
	for _, p := range patterns {
		if ok, err := doublestar.Match(p, path); err == nil && ok {
			return true
		}
	}
	return false
}
