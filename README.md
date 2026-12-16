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

## Inbox

The inbox has two lists; `tab` switches between them.

- **Review requested**: changes waiting for your review. The mark before each title is your own review: `○` none yet, `✓` approved, `✗` changes requested, `●` commented, with `↻` when new commits arrived after it. Changes you've approved are hidden (unless new commits arrived since); `a` shows or hides them.
- **Mine**: your own open changes, including ones a coding agent opened as you or assigned to you, so you can review its work before it merges. Open one like any other change to read the diff, leave comments or ask an agent about it. Here the mark sums up the other reviewers: `✗` if anyone requested changes, else `✓` if anyone approved, `●` if anyone commented, `○` if nobody has reviewed yet.


Put a cursor on a line in the diff (or select a few with `v`), press `a` and type a question: why is this here, what calls it, is this safe? A coding agent answers in the background, in a checkout of the change, and its answer appears right under that line, so you keep reviewing instead of waiting or switching windows. Press enter without a question to have it explain the line. Press `a` on an answer to follow up: your question and the reply appear below it, like a chat. `a` in a pull/merge request's details asks about the whole change, and the details list every answer under "Agent answers". `D` on an answer in the diff dismisses the whole conversation.

`A` opens the agent itself in your terminal, continuing that conversation, for when you want to dig in; quit it to come back to the review.

breview uses [Claude Code](https://claude.com/claude-code) (`claude`) if it's installed, otherwise [OpenCode](https://opencode.ai) (`opencode`). When answering inline, Claude Code may only read files and run `git diff`, `git log`, `git show` and `git blame`; both agents are told not to change anything. To pick an agent, or add flags:

```yaml
agent:
  command: opencode --model anthropic/claude-sonnet-4-5
```

Other agent CLIs work in the terminal (`A`) as they are: the prompt is added as the last argument, or wherever an argument contains `{prompt}`. For inline answers, also give the command that answers once and prints to stdout:

```yaml
agent:
  command: aider
  ask: [aider, --yes, "--message={prompt}"]
```

The checkout is a git worktree under `~/.cache/breview/worktrees`, reused and moved to the latest commit each time, so this needs `git` on your PATH. Answers are kept per change under `~/.local/share/breview/answers`.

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
