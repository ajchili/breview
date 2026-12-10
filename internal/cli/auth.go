package cli

import (
	"errors"
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/ajchili/breview/internal/auth"
	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/forge"
)

func (a *app) newAuthCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Manage forge accounts and tokens",
	}
	cmd.AddCommand(a.newAuthAddCmd(), a.newAuthListCmd(), a.newAuthRemoveCmd())
	return cmd
}

const tokenScopesHelp = `Token permissions breview needs:
  GitHub  classic: repo   fine-grained: Pull requests (read/write), Contents (read),
          Checks (read), Commit statuses (read)
  GitLab  api
  Gitea   repository (read/write), issue (read/write), user (read)`

type addFlags struct {
	kind         config.Kind
	host         string
	apiURL       string
	gh           bool
	glab         bool
	ghUser       string
	tokenCommand string
}

func (a *app) newAuthAddCmd() *cobra.Command {
	var f addFlags
	var kind string
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Add an account, or re-check an existing one",
		Long: `Add an account. The token is checked against the forge before anything is
saved. Running this for an existing account re-checks it (and, for keyring
accounts, replaces the stored token).

Token sources:
  (default)        prompt for a personal access token and store it in the OS
                   keyring; read from stdin when stdin is not a terminal
  --gh             use the gh CLI's login (` + "`gh auth token`" + `); nothing is stored
  --glab           use the glab CLI's login (token or ` + "`glab auth login --web`" + `);
                   nothing is stored, and expiring OAuth tokens are renewed by glab
  --token-command  run a command that prints the token, e.g. pass or op

BREVIEW_TOKEN_<NAME> in the environment always overrides the configured source.

` + tokenScopesHelp,
		Example: `  breview auth add work-gh --gh
  breview auth add other-gh --gh --gh-user my-other-login
  breview auth add work-gitlab --glab
  breview auth add corp-gitlab --glab --host gitlab.corp.example
  breview auth add home-gitea --kind gitea --host git.home.lan`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, path, err := a.load()
			if err != nil {
				return err
			}
			f.kind = config.Kind(kind)
			flagsSet := false
			for _, n := range []string{"kind", "host", "api-url", "gh", "glab", "gh-user", "token-command"} {
				flagsSet = flagsSet || cmd.Flags().Changed(n)
			}
			acct, err := accountForAdd(c, args[0], f, flagsSet)
			if err != nil {
				return err
			}

			source := auth.SourceOf(acct)
			var token string
			if source == auth.SourceKeyring {
				token, err = a.deps.ReadToken(fmt.Sprintf("Token for %s (%s): ", acct.Name, acct.Host))
				if err != nil {
					return err
				}
				if token == "" {
					return errors.New("no token provided")
				}
			} else {
				// Check the configured source itself, ignoring any env override.
				r := a.resolver()
				r.Getenv = func(string) string { return "" }
				if token, _, err = r.Token(acct); err != nil {
					return err
				}
			}

			user, err := forge.Whoami(cmd.Context(), a.deps.HTTPClient, acct, token)
			if err != nil {
				return fmt.Errorf("token check failed: %w", err)
			}
			acct.Username = user

			if source == auth.SourceKeyring {
				if err := a.deps.Store.Set(acct.Name, token); err != nil {
					return fmt.Errorf("store token in keyring (without a keyring, use --gh, --token-command, or set %s): %w", auth.EnvVar(acct.Name), err)
				}
			}
			if existing, ok := c.Account(acct.Name); ok {
				*existing = acct
			} else {
				c.Accounts = append(c.Accounts, acct)
			}
			if err := config.Save(path, c); err != nil {
				return err
			}
			via := ""
			switch source {
			case auth.SourceGH:
				via = " via gh"
			case auth.SourceGlab:
				via = " via glab"
			case auth.SourceCommand:
				via = " via token_command"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Logged in to %s as %s%s (account %q).\n", acct.Host, user, via, acct.Name)
			return nil
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "", "forge kind: github, gitlab or gitea (required for new accounts; implied by --gh and --glab)")
	cmd.Flags().StringVar(&f.host, "host", "", "forge hostname (default github.com for github, gitlab.com for gitlab)")
	cmd.Flags().StringVar(&f.apiURL, "api-url", "", "override the API base URL")
	cmd.Flags().BoolVar(&f.gh, "gh", false, "get the token from the gh CLI instead of storing one")
	cmd.Flags().BoolVar(&f.glab, "glab", false, "get the token from the glab CLI instead of storing one")
	cmd.Flags().StringVar(&f.ghUser, "gh-user", "", "with --gh, which gh account to use when several are logged in")
	cmd.Flags().StringVar(&f.tokenCommand, "token-command", "", "shell command that prints the token")
	cmd.MarkFlagsMutuallyExclusive("gh", "glab", "token-command")
	return cmd
}

// accountForAdd returns the account to authenticate: the existing one when
// re-checking, or a new one built from flags.
func accountForAdd(c *config.Config, name string, f addFlags, flagsSet bool) (config.Account, error) {
	if existing, ok := c.Account(name); ok {
		if flagsSet {
			return config.Account{}, fmt.Errorf("account %q already exists; to change its settings run `breview auth remove %s` first", name, name)
		}
		return *existing, nil
	}
	if f.ghUser != "" && !f.gh {
		return config.Account{}, errors.New("--gh-user requires --gh")
	}
	if f.kind == "" && f.gh {
		f.kind = config.GitHub
	}
	if f.kind == "" && f.glab {
		f.kind = config.GitLab
	}
	if f.kind == "" {
		return config.Account{}, fmt.Errorf("--kind is required for new account %q", name)
	}
	if f.host == "" && f.kind == config.GitHub {
		f.host = "github.com"
	}
	if f.host == "" && f.kind == config.GitLab && f.glab {
		f.host = "gitlab.com"
	}
	acct := config.Account{Name: name, Kind: f.kind, Host: f.host, APIURL: f.apiURL, TokenCommand: f.tokenCommand, GHUser: f.ghUser}
	switch {
	case f.gh:
		acct.Auth = config.AuthGH
	case f.glab:
		acct.Auth = config.AuthGlab
	}
	if err := config.ValidateAccount(acct); err != nil {
		return config.Account{}, err
	}
	return acct, nil
}

func (a *app) newAuthListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List configured accounts and where their tokens come from",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, _, err := a.load()
			if err != nil {
				return err
			}
			if len(c.Accounts) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No accounts configured.")
				return nil
			}
			r := a.resolver()
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "NAME\tKIND\tHOST\tUSER\tTOKEN")
			for _, acct := range c.Accounts {
				status := "missing"
				switch _, src, err := r.Token(acct); {
				case err == nil:
					status = string(src)
				case errors.Is(err, auth.ErrNotFound):
				case auth.SourceOf(acct) == auth.SourceKeyring:
					status = "keyring error"
				default:
					status = string(auth.SourceOf(acct)) + " error"
				}
				user := acct.Username
				if user == "" {
					user = "-"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", acct.Name, acct.Kind, acct.Host, user, status)
			}
			return w.Flush()
		},
	}
}

func (a *app) newAuthRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove an account (and its keyring token, if it has one)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			c, path, err := a.load()
			if err != nil {
				return err
			}
			acct, ok := c.Account(name)
			if !ok {
				return fmt.Errorf("no account named %q", name)
			}
			if auth.SourceOf(*acct) == auth.SourceKeyring {
				if err := a.deps.Store.Delete(name); err != nil {
					return fmt.Errorf("delete token from keyring: %w", err)
				}
			}
			c.RemoveAccount(name)
			if err := config.Save(path, c); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed account %q.\n", name)
			if a.deps.Getenv != nil && a.deps.Getenv(auth.EnvVar(name)) != "" {
				fmt.Fprintf(cmd.ErrOrStderr(), "Note: %s is still set in your environment.\n", auth.EnvVar(name))
			}
			return nil
		},
	}
}
