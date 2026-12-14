package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/ajchili/breview/internal/update"
	"github.com/ajchili/breview/internal/version"
)

func (a *app) updater() update.Client {
	return update.Client{HTTP: a.deps.HTTPClient, APIURL: a.deps.UpdateAPIURL}
}

func (a *app) newUpdateCmd() *cobra.Command {
	var check, force bool
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Update breview to the latest release",
		Long: "Downloads the latest release from GitHub for this platform, checks it against the\n" +
			"release's checksums and replaces this binary with it.\n\n" +
			"The inbox also does this by itself once a day; set `updates: notify` (only tell\n" +
			"you) or `updates: off` in config.yaml to change that.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			current := a.version()
			u := a.updater()
			rel, err := u.Latest(cmd.Context())
			if err != nil {
				return err
			}
			newer := update.Newer(current, rel.Version)
			switch {
			case current == version.Dev && !force:
				fmt.Fprintf(out, "This is a development build; the latest release is %s.\nRun `breview update --force` to replace it with that release.\n", rel.Version)
				return nil
			case !newer && !force:
				fmt.Fprintf(out, "breview %s is up to date.\n", current)
				return nil
			case check:
				fmt.Fprintf(out, "breview %s is available (you have %s): %s\n", rel.Version, current, rel.URL)
				return nil
			}
			exe := a.deps.Executable
			if exe == "" {
				if exe, err = update.Executable(); err != nil {
					return fmt.Errorf("find the breview binary: %w", err)
				}
			}
			fmt.Fprintf(out, "Updating breview %s → %s…\n", current, rel.Version)
			update.CleanupOld(exe)
			if err := u.Install(cmd.Context(), rel, exe); err != nil {
				return err
			}
			fmt.Fprintf(out, "Updated %s to %s.\n", exe, rel.Version)
			return nil
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "only report whether a newer release exists")
	cmd.Flags().BoolVar(&force, "force", false, "install the latest release even if it isn't newer (or this is a dev build)")
	return cmd
}

func (a *app) version() string {
	if a.deps.Version != "" {
		return a.deps.Version
	}
	return version.String()
}

// backgroundUpdate runs the inbox's daily update check; see
// update.Client.Background.
func (a *app) backgroundUpdate(ctx context.Context, mode string) string {
	statePath, err := update.DefaultStatePath()
	if err != nil {
		return ""
	}
	exe := a.deps.Executable
	if exe == "" {
		if exe, err = update.Executable(); err != nil {
			return ""
		}
	}
	return a.updater().Background(ctx, mode, a.version(), exe, statePath, time.Now())
}
