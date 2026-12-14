# breview

A terminal UI for reviewing pull/merge requests across GitHub, GitLab and Gitea. Work in progress; see [PLAN.md](PLAN.md).

## Accounts

```sh
# GitHub: reuse your gh CLI login (nothing is stored by breview)
breview auth add work-gh --gh
breview auth add other-gh --gh --gh-user my-other-login   # several gh accounts

# GitLab: reuse your glab CLI login (token or `glab auth login --web`)
breview auth add work-gitlab --glab
breview auth add corp-gitlab --glab --host gitlab.corp.example

# Any forge: a personal access token, stored in the OS keyring
breview auth add home-gitea --kind gitea --host git.home.lan
echo "$TOKEN" | breview auth add corp-gitlab --kind gitlab --host gitlab.corp.example

# Any forge: a command that prints the token
breview auth add home-gitea --kind gitea --host git.home.lan --token-command "pass show gitea"

breview auth list
breview auth remove work-gh
```

Every token is checked against the forge before the account is saved. With `--glab`, breview asks glab for the token each session and again before an OAuth login expires (glab renews it), so nothing goes stale. `BREVIEW_TOKEN_<NAME>` (e.g. `BREVIEW_TOKEN_WORK_GH`) overrides an account's configured source, which is handy for CI or machines without a keyring.

## Asking an agent

Press `a` on a pull/merge request (in its details or its diff) to ask a coding agent about it. Type a question, or just press enter for a summary of the change. breview checks the change out with git and opens the agent in your terminal with the context already loaded: the title, description, branches, how to see the diff, and the line or selection your cursor is on in the diff view. When you quit the agent you're back where you were. `A` picks up the last conversation about that change again.

The checkout is a git worktree under `~/.cache/breview/worktrees` that's reused and moved to the latest commit each time, so the agent can read the whole codebase and run commands. It's told not to edit files, commit or push unless you ask. This needs `git` on your PATH.

breview uses [Claude Code](https://claude.com/claude-code) (`claude`) if it's installed, otherwise [OpenCode](https://opencode.ai) (`opencode`). To pick one, or add flags:

```yaml
agent:
  command: opencode --model anthropic/claude-sonnet-4-5
```

Any other agent CLI works too: the prompt is added as its last argument, or wherever an argument contains `{prompt}`, e.g. `command: [aider, "--message={prompt}"]`. (`A` only works with Claude Code and OpenCode.)

## Updates

breview keeps itself up to date. Once a day, when you open the inbox, it checks GitHub for a newer release; if there is one it downloads the build for your platform, verifies it against the release's `checksums.txt` and replaces the binary. The inbox shows a notice, and the new version runs the next time you start breview.

```sh
breview update           # update now
breview update --check   # only say whether a newer release exists
breview --version
```

To be told about new releases without installing them, or to turn the check off, add to `~/.config/breview/config.yaml`:

```yaml
updates: notify   # auto (default), notify or off
```

Updating needs write access to the directory breview is installed in. Builds that aren't a tagged release (e.g. `go build`) never update themselves; `breview update --force` replaces one with the latest release.

## Colors

breview uses full color when the terminal advertises it through `COLORTERM`, and falls back to the 256-color palette otherwise, where diff backgrounds are a much louder green and red. Some terminals support full color without saying so (macOS Terminal on macOS 26+, for example). For those, add this to your shell profile:

```sh
export COLORTERM=truecolor
```

The theme follows your terminal's background by default. To pin it, or to pick another code highlighting style (any [Chroma style](https://xyproto.github.io/splash/docs/), e.g. `dracula`, `monokai`, `nord`), add to `~/.config/breview/config.yaml`:

```yaml
ui:
  theme: dark      # auto (default), dark or light
  syntax: dracula  # default: GitHub's light/dark colors
```

## Large diffs

When a forge's API won't return a file's diff because it's too large, breview fetches the change with git and diffs it locally. This needs `git` on your PATH. Clones are cached under `~/.cache/breview/repos` (or `$XDG_CACHE_HOME`); they're blobless, so only the files a diff touches are downloaded. Run `breview cache clean` (or `breview cache clean --repos` for just the clones) to reclaim space; drafts and viewed marks are kept.

Press `E` on a file to see all of it rather than the few lines around each change; `E` again goes back. This also uses the cached clone, and once the clone has the change's latest commit no network fetch is needed.

## Development

Tools are pinned with [mise](https://mise.jdx.dev):

```sh
mise install
mise exec -- go test ./...
mise exec -- golangci-lint run
mise exec -- go run ./cmd/breview --help
```
