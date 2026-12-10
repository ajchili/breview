package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/ajchili/breview/internal/inbox"
)

func (a *app) newCacheCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cache",
		Short: "Manage cached data (inbox, git clones)",
	}
	var reposOnly bool
	clean := &cobra.Command{
		Use:   "clean",
		Short: "Delete cached data; drafts and viewed marks are kept",
		Long: "Deletes $XDG_CACHE_HOME/breview: the cached inbox and the git clones used for large diffs.\n" +
			"Draft comments and viewed marks live in $XDG_DATA_HOME/breview and are never touched.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := inbox.DefaultCachePath()
			if err != nil {
				return err
			}
			dir := filepath.Dir(p)
			target := dir
			if reposOnly {
				target = filepath.Join(dir, "repos")
			}
			size, err := dirSize(target)
			if errors.Is(err, fs.ErrNotExist) {
				fmt.Fprintln(cmd.OutOrStdout(), "Nothing to clean.")
				return nil
			}
			if err != nil {
				return err
			}
			if err := os.RemoveAll(target); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed %s (%s).\n", target, humanBytes(size))
			return nil
		},
	}
	clean.Flags().BoolVar(&reposOnly, "repos", false, "only delete the git clones")
	cmd.AddCommand(clean)
	return cmd
}

func dirSize(dir string) (int64, error) {
	if _, err := os.Stat(dir); err != nil {
		return 0, err
	}
	var n int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n, err
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
