// Command breview is a terminal UI for reviewing pull/merge requests across
// GitHub, GitLab and Gitea.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/ajchili/breview/internal/cli"
)

func main() {
	os.Exit(run())
}

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := cli.NewRootCmd(cli.DefaultDeps()).ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	return 0
}
