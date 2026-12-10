# breview — Base Plan

A terminal UI for reviewing pull/merge requests across **GitHub**, **GitLab**, and **Gitea**, written in Go.

## Decisions so far

| Area | Decision |
|---|---|
| Purpose | A UI for human review. No automated or AI analysis. |
| Interface | TUI only, shipped as a single Go binary that talks directly to forge APIs. No server. |
| Language | Go |
| Forges | GitHub, GitLab, Gitea. Multiple accounts and custom hosts (self-hosted, GHES). |
| Auth | Per account: the gh CLI's login (`auth: gh`), the glab CLI's login (`auth: glab`, through glab's git credential helper, which also renews OAuth tokens; asked again before a token expires), a `token_command`, or a personal access token in the OS keyring (default). `BREVIEW_TOKEN_<NAME>` overrides all of them. |
| Inbox | "Review requested" across all configured accounts. |
| Refresh | Fetch on launch, manual refresh by keypress, disk cache for instant startup. |
| PR detail | Description, status, CI state, reviewers, diff, commenting. |
| Reviewing | GitHub-style: stage draft comments, then submit them all at once with a verdict (Comment / Approve / Request changes). |
| Gitea version | Current release only (self-hosted instance). No support for older versions. |
| Diff source | Hybrid: forge API by default, local git clone for large PRs or when one already exists. |

## Tech stack

- **TUI:** Bubble Tea (app framework), Bubbles (lists, viewports, text areas), Lip Gloss (styling), Glamour (rendering PR descriptions as markdown)
- **Syntax highlighting:** Chroma
- **Forge SDKs:**
  - `github.com/google/go-github` (REST), plus raw GraphQL calls through its client for viewed files and thread resolution
  - `gitlab.com/gitlab-org/api/client-go`
  - `code.gitea.io/sdk/gitea`
- **Keyring:** `github.com/zalando/go-keyring` (macOS Keychain, Windows Credential Manager, Linux Secret Service)
- **CLI and config:** `cobra` for subcommands, YAML config at `$XDG_CONFIG_HOME/breview/config.yaml`
- **Toolchain:** pinned in `mise.toml` (Go, golangci-lint, goreleaser), used locally and in CI via `jdx/mise-action`
- **Cache:** JSON files under `$XDG_CACHE_HOME/breview/` to start. Move to SQLite (`modernc.org/sqlite`, pure Go) only if needed.

## Architecture

```
cmd/breview/            main entry point
internal/
  cli/                  cobra commands (root/TUI launch, auth add/list/remove)
  config/               load and validate config.yaml, account definitions
  auth/                 keyring get/set, env-var fallback for headless systems
  forge/                provider interface + normalized domain types
    github/
    gitlab/
    gitea/
  diff/                 unified diff parser → normalized hunks/lines
  localdiff/            cached bare clones, PR ref fetching, git diff
  inbox/                concurrent cross-account fetch, merge, on-disk cache
  browser/              open URLs in the default browser
  drafts/               local pending-review store (draft comments per PR)
  tui/
    app.go              root model, routing between views
    inbox/              cross-account "review requested" list
    detail/             description, status, reviewers, CI
    diffview/           file tree + diff viewport + inline threads
    composer/           comment input (inline text area or $EDITOR)
```

### The forge abstraction (core of the project)

```go
type Provider interface {
    Account() AccountRef
    ListReviewRequested(ctx context.Context) ([]ChangeSummary, error)
    GetChange(ctx context.Context, ref ChangeRef) (*Change, error)        // desc, state, reviewers, diff refs
    GetChecks(ctx context.Context, ref ChangeRef) ([]Check, error)         // normalized CI status
    GetDiff(ctx context.Context, ref ChangeRef) ([]FileDiff, error)        // API-sourced diff
    ListThreads(ctx context.Context, ref ChangeRef) ([]Thread, error)      // general + inline
    SubmitReview(ctx context.Context, ref ChangeRef, r ReviewSubmission) error // drafts + verdict, one shot
    CloneURL(ref ChangeRef) string
    HeadRefSpec(ref ChangeRef) string                                      // for local fetch
}
```

The TUI uses only the normalized types (`ChangeSummary`, `Change`, `Check`, `FileDiff`, `Thread`, `Comment`). Each forge's quirks stay inside its package.

### Forge differences to normalize

| Concern | GitHub | GitLab | Gitea |
|---|---|---|---|
| Review-requested query | Search API: `is:pr is:open review-requested:@me` | `GET /merge_requests?reviewer_username=<me>&state=opened&scope=all` | `GET /repos/issues/search?type=pulls&state=open&review_requested=true` (check the minimum Gitea version) |
| CI status | Check runs + commit statuses (merge both) | MR head pipeline + jobs | Commit statuses (combined) |
| Inline comment position | `path` + `line` + `side` + `commit_id` | `position` {base/start/head SHA, old/new path, old/new line} | `path` + `new_position` / `old_position` |
| Batched review submit | `POST .../pulls/{n}/reviews` with `body`, `comments[]`, `event` = `COMMENT` / `APPROVE` / `REQUEST_CHANGES` | Draft notes API (`POST .../draft_notes`, then `bulk_publish`), then the verdict as a separate call (see below) | `POST .../pulls/{n}/reviews` with `body`, `comments[]`, `event` = `COMMENT` / `APPROVED` / `REQUEST_CHANGES` |
| Thread replies in a batch | Not allowed in the create-review payload. Post them via the replies endpoint right after the review | Draft notes take `in_reply_to_discussion_id`, so they go out in the same publish | `POST .../pulls/{n}/comments/{id}/replies` with `{body}`, added in v1.27.0. Reply is threaded under the parent's review. Post replies right after the review, as on GitHub |
| Verdict | Part of the review | Request changes: `bulk_publish` with `reviewer_state=requested_changes`. Comment: `reviewer_state=reviewed`. Approve: `bulk_publish` then `POST .../approve`, because `reviewer_state` does not record a formal approval | Part of the review |
| Threads | Review comments (`in_reply_to`) + issue comments | Discussions (native threads) | Review comments + issue comments |
| PR head ref for fetch | `refs/pull/N/head` | `refs/merge-requests/N/head` | `refs/pull/N/head` |

Normalized inline position: `{Path, Side (Old/New), Line, HeadSHA, BaseSHA, StartSHA}`. Each provider maps this to its own format.

### Hybrid diff strategy

1. Fetch the diff from the API by default. It's fast and needs no clone.
2. Switch to the local clone if any of these hold: a local clone of the repo already exists, the API response is truncated (GitHub caps diffs at roughly 300 files or 3000 lines), or the user presses a key to load full context.
3. Clones go in `$XDG_CACHE_HOME/breview/repos/<host>/<owner>/<repo>.git` as bare repos. Fetch with the head refspec plus the base branch, then run `git diff base...head`.
4. Both sources produce the same `[]FileDiff`, so the diff view doesn't care which one was used.

### Review experience

**Diff layout:** unified by default. `s` switches to side-by-side. Both layouts come from the same parsed `[]FileDiff`.

**Keybindings (vim-style):**

| Key | Action |
|---|---|
| `j` / `k` | Move down / up a line |
| `]f` / `[f` | Next / previous file |
| `]h` / `[h` | Next / previous hunk |
| `n` / `N` | Next / previous search match while a search is active, otherwise next / previous comment thread |
| `]c` / `[c` | Next / previous comment thread (always) |
| `/` | Search file paths, diff lines and comments (smart-case; `esc` clears) |
| `v` | Start a line-range selection (visual mode) |
| `c` | Draft a comment on the current line or selection |
| `C` | Draft a suggested change on the current line or selection |
| `r` | Reply to the thread under the cursor |
| `x` | Resolve / unresolve the thread under the cursor |
| `m` | Mark the current file viewed / unviewed |
| `s` | Switch unified / side-by-side |
| `S` | Open the submit-review dialog |
| `o` | Open in browser |
| `?` | Help overlay |

**Comments (all in the first version):**
- **Multi-line ranges:** select with `v`, then comment. GitHub uses `start_line`/`line`, and GitLab uses `position[line_range]`. Gitea anchors to one line only, so the comment goes on the last line of the range with a "Lines X–Y" note added to the body.
- **Suggested changes:** `C` fills the composer with a ```` ```suggestion ```` block containing the selected lines. Each forge gets its own syntax: GitLab uses `suggestion:-N+M` for multi-line suggestions, while GitHub and Gitea infer the range from the comment.
- **Resolve threads:** applied immediately, not staged, because resolving is a state change rather than review content. GitHub needs GraphQL (`resolveReviewThread`), GitLab uses `PUT .../discussions/:id` with `resolved`, and Gitea (1.26+) uses `POST /repos/{owner}/{repo}/pulls/comments/{id}/resolve` and `/unresolve`.
- **Markdown preview:** `ctrl+p` in the composer switches between editing and a Glamour-rendered preview.

**Collapsed files (tests, Markdown and lockfiles by default):**
- Files matching collapse patterns are minimized by default. They're never removed: they always stay in the file tree and the diff, and can be expanded at any time.
- **File tree:** collapsed files are listed in a "Collapsed (N)" group at the bottom, each with its +/- line counts.
- **Diff view:** a collapsed file shows as one header line (`▸ foo_test.go  +42 −3  [collapsed]`). `enter` or `za` expands or collapses that file. `zA` shows or hides all collapsed files for the current PR.
- **Navigation:** `]f`/`[f` skip collapsed files. Expanding a file puts it back in the normal navigation order. `gc` jumps straight to the collapsed group.
- **Never hide discussion:** a collapsed file that has existing threads or your own drafts gets a `💬 N` badge, and `n`/`N` still stop at those threads, expanding the file automatically.
- **Progress:** the count covers non-collapsed files only, plus a hint, e.g. "7/9 viewed · 3 collapsed". You can still mark collapsed files viewed.
- **Config:** patterns are gitignore-style globs, set globally with optional per-repo overrides:

```yaml
review:
  collapse:
    - "**/*.md"
    - "**/*.mdx"
    - "**/*_test.go"
    - "**/*.test.*"
    - "**/*.spec.*"
    - "**/test_*.py"
    - "**/*_test.py"
    - "**/__tests__/**"
    - "**/tests/**"
    - "**/testdata/**"
    # lockfiles
    - "**/go.sum"
    - "**/package-lock.json"
    - "**/yarn.lock"
    - "**/pnpm-lock.yaml"
    - "**/bun.lock"
    - "**/bun.lockb"
    - "**/Cargo.lock"
    - "**/poetry.lock"
    - "**/uv.lock"
    - "**/Pipfile.lock"
    - "**/Gemfile.lock"
    - "**/composer.lock"
    - "**/*.lock"
repos:
  "git.home.lan/team/docs-site":
    collapse: []          # review everything in this repo
```

Other generated files (vendored code, protobuf output) can use the same mechanism by adding patterns. No separate feature needed.

**Marking files viewed:** `m` toggles a file. Viewed files are dimmed and collapsed in the file tree, and a progress count shows "7/12 viewed". On GitHub this syncs through GraphQL (`markFileAsViewed` / `unmarkFileAsViewed`). It's also stored locally for every forge (`$XDG_DATA_HOME/breview/viewed`); on GitHub, GitHub's state wins when the diff opens. If a viewed file changes in a new push, its viewed mark is cleared.

### Draft reviews (stage, then submit)

Drafts are kept **locally** and are not created as pending reviews on the server. This works the same way on all three forges, survives crashes and restarts, and nothing goes out until you submit.

- **Store:** `$XDG_DATA_HOME/breview/drafts/<account>/<owner>/<repo>/<number>.json`. It goes in the data dir, not the cache dir, because drafts are user work and must never be wiped with the cache.
- **Draft shape:** `{ID, Kind (inline | reply | general), Position, ThreadID, Body, CreatedAt}`. The pending review also records the `HeadSHA` the drafts were written against.
- **In the TUI:** draft comments appear in the diff with a "pending" badge and can be edited or deleted. A status bar shows "N pending comments".
- **Submit flow:** press `S` to open the submit dialog. It has a summary body (text area or `$EDITOR`) and a choice of **Comment / Approve / Request changes**. On confirm, `SubmitReview` runs and the local drafts are cleared only once it succeeds.
- **Stale drafts:** if the PR's head SHA has moved since the drafts were written, warn before submitting. Inline positions may have shifted. The choices are: submit anyway against the old commit (GitHub/GitLab accept an older commit SHA), review the changes, or cancel.
- **Partial failure** (for example, GitHub review posted but a thread reply failed): keep the drafts that failed, mark them, and let the user retry.
- **Rules:** you can't approve or request changes on your own PR. Hide those options when you're the author.

### Auth and config

```yaml
# ~/.config/breview/config.yaml
accounts:
  - name: work-gh
    kind: github
    host: github.com
  - name: personal-gh
    kind: github
    host: github.com
  - name: corp-gitlab
    kind: gitlab
    host: gitlab.corp.example
  - name: home-gitea
    kind: gitea
    host: git.home.lan
    api_url: https://git.home.lan/api/v1   # optional override
```

- `breview auth add <name>` prompts for the token, checks it with a "who am I" call, stores it in the keyring under the key `breview:<name>`, and caches the username.
- Headless Linux with no Secret Service: fall back to the env var `BREVIEW_TOKEN_<NAME>` and print a clear warning.

## Milestones

**M0 — Scaffolding** ✅
- Go module, cobra commands, config loading, keyring auth, `auth add/list/remove`
- CI: lint (`golangci-lint`), tests, release builds (`goreleaser`)
- Token check uses a small `net/http` call to each forge's `/user` endpoint (`internal/forge/whoami.go`). The forge SDKs come in with M1's `Provider` implementations.

**M1 — Inbox** ✅
- `ListReviewRequested` for all three providers
- Fetch from all accounts concurrently, with an error shown per account (one broken account doesn't break the inbox)
- Inbox view: grouped or sortable by account/repo/age, refresh key, cache-first startup
- Notes:
  - Gitea's inbox query calls the REST API directly, because the Go SDK (v0.25) has no `review_requested` filter.
  - If an account fails to refresh, its previously cached items stay visible with the error shown.
  - Each account is capped at 300 items.
  - Until M2, `enter` opens the PR in the browser.

**M2 — Detail view** ✅
- Description (Glamour), state, author, reviewers and their review state, labels
- Normalized CI checks with pass/fail/pending indicators
- `o` opens the PR/MR in the browser as an escape hatch
- Notes:
  - **Reviewer state:** GitHub and Gitea share one rule. An open review request means pending; otherwise the latest approve, request-changes or dismissal counts; a comment counts only if there's nothing more decisive.
  - **GitLab:** combines the reviewers endpoint with the approvals list. Approvals decide "approved", and people who approved without being assigned as reviewers are included.
  - **Checks:** GitHub merges check runs with commit statuses. GitLab lists the jobs of the MR's head pipeline, with jobs that are allowed to fail marked as such. Gitea uses the combined commit status, which includes Gitea Actions.
  - **Colors:** the terminal background is detected so descriptions render legibly on light and dark themes.
  - **No cache yet:** details are fetched each time a PR is opened.

**M3 — Diff view** (in progress)
- [x] Unified diff parser (full `git diff` and per-file hunks), file tree, scrollable diff
- [x] Syntax highlighting (Chroma, GitHub light/dark colors) with tinted add/remove backgrounds
- [x] Unified layout · [x] side-by-side toggle (`s`; needs a 100-column diff pane, `t` hides the tree to make room; the choice carries over to the next diff)
- [x] Vim-style navigation for files and hunks (`]f`/`[f`, `]h`/`[h`, `gg`/`G`) · [x] threads (`n`/`N`, `]c`/`[c`) · [x] search (`/`, then `n`/`N`; expands collapsed files with matches)
- [x] API diffs for all three forges (GitHub file list, GitLab MR diffs, Gitea `.diff`) · [x] local git fallback for files the API omits or a failed API diff · [x] truncated file lists (GitHub stops at 3000; missing files are added via git) · [x] `E` shows the whole file via git and toggles back · [x] a cached clone already at the change's head commit skips the fetch (the API stays the default source: it's faster than a first clone)
- [x] Existing inline threads shown at their lines (resolved threads folded, outdated ones under the file header, `enter` expands/folds)
- [x] Marking files viewed (GitHub sync, local storage elsewhere; viewed files collapse and the cursor opens on the first file left to review)
- [x] Collapsed files: pattern matching, collapsed group in the tree, `enter`/`za`, `zA`, `gc` · [x] `💬 N` badges, and `n`/`N` open collapsed files that have threads
- Notes:
  - Open the diff with `d` or `enter` on the detail page.
  - Files the forge won't return a diff for (too large) are fetched with git into a blobless bare clone under `~/.cache/breview/repos/<account>/<repo>.git`, diffed against the merge base, and swapped in place. The token goes to git as an HTTP header through `GIT_CONFIG_*` environment variables, never the command line or the clone's config. Prompts and credential helpers are disabled.
  - `breview cache clean` deletes the cache (`--repos` for just the clones). Drafts and viewed marks live in the data dir and are never touched.
  - In side-by-side, a removed run is paired row by row with the added lines after it. M4 commenting there needs a side picker (`h`/`l`) for rows that have both.
  - Gitea threads are built by grouping review comments that share a path, side and line. Gitea's API has no explicit thread ID.

**M4 — Draft reviews and submit**
- [x] Local draft store and the pending-comment display in the diff view (`✎ pending` under the line, `✎ N` file badges, "N pending" in the header)
- [x] Draft inline comments (old or new side) with `c`, replies with `r`, `e` edit, `D` delete · [x] general summary (in the submit dialog) · drafts whose thread or file isn't shown are listed at the top of the diff
- [x] Line-range selection (`v`, within one hunk), multi-line comments, suggested changes (`C`; GitLab ranges become `suggestion:-N+0`)
- [x] Composer: inline text area, `ctrl+e` to open `$VISUAL`/`$EDITOR`, `ctrl+p` for markdown preview
- [x] Resolving / unresolving threads with `x` (applied immediately; GitHub GraphQL, GitLab discussions, Gitea 1.26+ `pulls/comments/{id}/resolve`)
- [x] Submit dialog (`S`) with a Comment / Approve / Request changes verdict; Approve and Request changes hidden on your own change; `esc` keeps the summary as a draft
- [x] `SubmitReview` for GitHub and Gitea (one call, then replies), and for GitLab (draft notes, then bulk publish with `reviewer_state`, then approve; created draft notes are rolled back if one fails)
- [x] Stale-head warning (confirm to submit against the drafting commit) and retry after partial failure (failed drafts kept and marked)

- Verified against real servers: GitHub review flow (drafting, submitting) on 2026-12-10. Still to check for real: GitLab (draft notes, `reviewer_state`, approve) and Gitea (replies, resolve).

**M5 — Polish**
- [x] Keybinding help overlay (`?` in the diff view; the footer lists only common keys) · [x] configurable theme (`ui.theme: auto|dark|light`, `ui.syntax: <Chroma style>`, validated at startup)
- [x] Handling rate limits, backoff, and token expiry (`internal/httpx` under every forge client: rate limits waited out up to 60s for any method, longer ones reported with the reset time; 502/503/504 and network errors retried with backoff for reads only; a 401 names the account and how to fix its token)

## Testing strategy

- Unit-test each provider against recorded HTTP fixtures (`httptest` servers with JSON captured from the real APIs).
- Integration tests against a real **Gitea** in Docker (cheap to run in CI). GitLab and GitHub run against sandbox repos behind a build tag.
- Test the TUI with `teatest` (Bubble Tea's golden-file test harness).

## Open questions for later

1. **Confirm against real instances during M4:** GitLab `bulk_publish` + `reviewer_state` (the docs page gives no version), Gitea's create-review field names and event values, Gitea's resolve-thread endpoint, and GitLab's multi-line suggestion syntax.
2. **More inbox sections later:** authored by me, assigned/mentioned, repo watch lists.
3. **Later progress features:** "changes since my last review".
