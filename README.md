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

## Development

Tools are pinned with [mise](https://mise.jdx.dev):

```sh
mise install
mise exec -- go test ./...
mise exec -- golangci-lint run
mise exec -- go run ./cmd/breview --help
```
