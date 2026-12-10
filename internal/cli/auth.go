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

func (a *app) newAuthAddCmd() *cobra.Command {
	var (
		kind   string
		host   string
		apiURL string
	)
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Add an account, or replace the token of an existing one",
		Long: `Add an account and store its personal access token in the OS keyring.

The token is checked against the forge before anything is saved. Running
this for an existing account replaces its token.

The token is read with hidden input from the terminal, or from the first
line of stdin when stdin is not a terminal.

` + tokenScopesHelp,
		Example: `  breview auth add work-gh --kind github
  breview auth add corp-gitlab --kind gitlab --host gitlab.corp.example
  echo "$TOKEN" | breview auth add home-gitea --kind gitea --host git.home.lan`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, path, err := a.load()
			if err != nil {
				return err
			}
			acct, err := accountForAdd(c, args[0], config.Kind(kind), host, apiURL,
				cmd.Flags().Changed("kind") || cmd.Flags().Changed("host") || cmd.Flags().Changed("api-url"))
			if err != nil {
				return err
			}

			token, err := a.deps.ReadToken(fmt.Sprintf("Token for %s (%s): ", acct.Name, acct.Host))
			if err != nil {
				return err
			}
			if token == "" {
				return errors.New("no token provided")
			}

			user, err := forge.Whoami(cmd.Context(), a.deps.HTTPClient, acct, token)
			if err != nil {
				return fmt.Errorf("token check failed: %w", err)
			}
			acct.Username = user

			if err := a.deps.Store.Set(acct.Name, token); err != nil {
				return fmt.Errorf("store token in keyring (on headless systems set %s instead): %w", auth.EnvVar(acct.Name), err)
			}
			if existing, ok := c.Account(acct.Name); ok {
				*existing = acct
			} else {
				c.Accounts = append(c.Accounts, acct)
			}
			if err := config.Save(path, c); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Logged in to %s as %s (account %q).\n", acct.Host, user, acct.Name)
			return nil
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "", "forge kind: github, gitlab or gitea (required for new accounts)")
	cmd.Flags().StringVar(&host, "host", "", "forge hostname (default github.com for github)")
	cmd.Flags().StringVar(&apiURL, "api-url", "", "override the API base URL")
	return cmd
}

// accountForAdd returns the account to authenticate: the existing one when
// re-authenticating, or a new one built from flags.
func accountForAdd(c *config.Config, name string, kind config.Kind, host, apiURL string, flagsSet bool) (config.Account, error) {
	if existing, ok := c.Account(name); ok {
		if flagsSet {
			return config.Account{}, fmt.Errorf("account %q already exists; to change its kind, host or API URL run `breview auth remove %s` first", name, name)
		}
		return *existing, nil
	}
	if kind == "" {
		return config.Account{}, fmt.Errorf("--kind is required for new account %q", name)
	}
	if host == "" && kind == config.GitHub {
		host = "github.com"
	}
	acct := config.Account{Name: name, Kind: kind, Host: host, APIURL: apiURL}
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
				if _, src, err := r.Token(acct.Name); err == nil {
					status = string(src)
				} else if !errors.Is(err, auth.ErrNotFound) {
					status = "keyring error"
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
		Short: "Remove an account and delete its token from the keyring",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			c, path, err := a.load()
			if err != nil {
				return err
			}
			if _, ok := c.Account(name); !ok {
				return fmt.Errorf("no account named %q", name)
			}
			if err := a.deps.Store.Delete(name); err != nil {
				return fmt.Errorf("delete token from keyring: %w", err)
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
