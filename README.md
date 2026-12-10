# breview

A terminal UI for reviewing pull/merge requests across GitHub, GitLab and Gitea. Work in progress; see [PLAN.md](PLAN.md).

## Accounts

```sh
# GitHub: reuse your gh CLI login (nothing is stored by breview)
breview auth add work-gh --gh
breview auth add other-gh --gh --gh-user my-other-login   # several gh accounts

# Any forge: a personal access token, stored in the OS keyring
breview auth add home-gitea --kind gitea --host git.home.lan
echo "$TOKEN" | breview auth add corp-gitlab --kind gitlab --host gitlab.corp.example

# Any forge: a command that prints the token
breview auth add corp-gitlab --kind gitlab --host gitlab.corp.example \
  --token-command "glab config get token --host gitlab.corp.example"

breview auth list
breview auth remove work-gh
```

Every token is checked against the forge before the account is saved. `BREVIEW_TOKEN_<NAME>` (e.g. `BREVIEW_TOKEN_WORK_GH`) overrides an account's configured source, which is handy for CI or machines without a keyring.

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
