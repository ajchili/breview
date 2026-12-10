# breview

A terminal UI for reviewing pull/merge requests across GitHub, GitLab and Gitea. Work in progress; see [PLAN.md](PLAN.md).

## Accounts

```sh
breview auth add work-gh --kind github
breview auth add corp-gitlab --kind gitlab --host gitlab.corp.example
echo "$TOKEN" | breview auth add home-gitea --kind gitea --host git.home.lan
breview auth list
breview auth remove work-gh
```

Tokens are checked against the forge, then stored in the OS keyring. On machines without a keyring, set `BREVIEW_TOKEN_<NAME>` (e.g. `BREVIEW_TOKEN_WORK_GH`). It takes precedence over the keyring.

## Development

Tools are pinned with [mise](https://mise.jdx.dev):

```sh
mise install
mise exec -- go test ./...
mise exec -- golangci-lint run
mise exec -- go run ./cmd/breview --help
```
