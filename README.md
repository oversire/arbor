# Arbor

Arbor is a local code viewer for git worktrees. It shows files and diffs with strong syntax highlighting, keeps review notes that become a prompt for an agent, does light edits, cleans up old worktrees, and shows a code map of each repo.

Arbor is one binary. `arbor` serves the UI on `http://127.0.0.1:7691`. Each operation of the UI is also a CLI command.

Status: early development.

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/oversire/arbor/main/install.sh | sh
```

The script downloads the release archive for your system and checks its SHA-256 sum. Then it installs `arbor`. Run `arbor version` to check the install.

| Variable | Default | Meaning |
| --- | --- | --- |
| `ARBOR_VERSION` | latest release | Version to install, for example `0.1.0` or `v0.1.0`. |
| `ARBOR_INSTALL_DIR` | `~/.local/bin` (`/usr/local/bin` for root) | Folder for the `arbor` binary. |
| `ARBOR_BASE_URL` | `https://github.com/oversire/arbor/releases` | Releases URL. Use it for a mirror or a test. |

Example, a fixed version:

```sh
curl -fsSL https://raw.githubusercontent.com/oversire/arbor/main/install.sh | ARBOR_VERSION=0.1.0 sh
```

The script never uses sudo. If the install folder is not in your `PATH`, the script prints the line to add. Run the same command again to update.

If you download an archive in a browser, macOS blocks the binary. Remove the quarantine attribute: `xattr -d com.apple.quarantine arbor`.

Uninstall: `rm ~/.local/bin/arbor`.

Supported: macOS and Linux, amd64 and arm64.

## Commands

Each operation of the API is also a command. `arbor ops --json` lists them. `arbor serve` and `arbor version` are local commands, with no route.

<!-- ops:start -->

| Command | Route | Kind | Summary |
| --- | --- | --- | --- |
| `arbor branch ls` | `GET /v1/branches` | read | List the branches of a repo |
| `arbor clean plan` | `GET /v1/clean/plan` | read | List the worktrees that are safe to remove, as a dry run |
| `arbor config get` | `GET /v1/config` | read | Show the settings of Arbor |
| `arbor config set` | `POST /v1/config/set` | write | Change one setting of Arbor |
| `arbor diff` | `GET /v1/diff` | read | Show the diff of a worktree against its base |
| `arbor events watch` | `GET /v1/events` | read | Stream change events |
| `arbor file ls` | `GET /v1/files` | read | List the files of a worktree |
| `arbor file read` | `GET /v1/file` | read | Read one file of a worktree |
| `arbor file write` | `POST /v1/file/write` | write | Replace the text of a file, if it did not change since you read it |
| `arbor map impact` | `GET /v1/map/impact` | read | Show the symbols, files and sections that the changes touch |
| `arbor map index` | `POST /v1/map/index` | write | Build the code map index of a worktree or a commit |
| `arbor map outline` | `GET /v1/map/outline` | read | Show the call tree of a symbol, a file or a section |
| `arbor map show` | `GET /v1/map` | read | Show the sections of a worktree with the change counts |
| `arbor note add` | `POST /v1/notes/add` | write | Add a review note |
| `arbor note close` | `POST /v1/notes/close` | write | Close the review round and archive its notes |
| `arbor note edit` | `POST /v1/notes/edit` | write | Change the kind or the text of a note |
| `arbor note ls` | `GET /v1/notes` | read | List the review notes of a worktree |
| `arbor note rm` | `POST /v1/notes/rm` | write | Remove a note |
| `arbor ops` | `GET /v1/ops` | read | List all operations |
| `arbor prompt` | `GET /v1/prompt` | read | Make the prompt for an agent from the notes |
| `arbor repo ls` | `GET /v1/repos` | read | List the repos under the root |
| `arbor status` | `GET /v1/status` | read | Show the branch, the counts and the base of a worktree |
| `arbor tree` | `GET /v1/tree` | read | List one folder, with the change marks |
| `arbor worktree ls` | `GET /v1/worktrees` | read | List the worktrees and groups under the root |
| `arbor worktree remove` | `POST /v1/worktrees/remove` | destroy | Remove worktrees with git worktree remove, and delete their merged branches |
<!-- ops:end -->

## Review notes and the prompt

Add a note on a line, a file, a function or the whole change. Each note has a kind: `must`, `should`, `question` or `nit`. Arbor keeps the notes in `<git common dir>/arbor/notes/`. Git does not track this folder. After an edit, Arbor finds the lines of a note again. If it cannot, it marks the note "outdated" and keeps it.

```sh
arbor note add .wt/task/arbor --path internal/x.go --line 46 --end-line 48 --kind should --text "Run VACUUM on a schedule"
arbor note ls .wt/task/arbor
arbor prompt .wt/task/arbor | claude -p
arbor note close .wt/task/arbor    # archive the notes, start the next round
```

`arbor prompt --scope group` joins the notes of all worktrees of the group. `--kind must` keeps only one kind.

The prompt comes from the template `~/.config/arbor/prompt.md` (or `$ARBOR_HOME/prompt.md`). Without the file, Arbor uses a built-in template. Arbor reads the file on each call. The template is a Go `text/template`. These keys are a contract:

| Key | Meaning |
| --- | --- |
| `.Scope`, `.Branch` | `worktree` or `group`, and the branch of the first worktree |
| `.Worktrees` | the worktrees that have notes |
| `.ID`, `.Repo`, `.Path`, `.Label`, `.Branch`, `.Base` | of a worktree |
| `.Files` | the files of a worktree. `.Label` has the `repo/` prefix in the group scope. `.Path` is `""` for the whole change |
| `.Notes` | the notes of a file, sorted by line, then kind |
| `.Kind`, `.Text`, `.Code`, `.Symbol`, `.Line`, `.EndLine`, `.Outdated` | of a note. `.Code` is one line. `.Line` is 0 for a file or a change note |

## Develop

```bash
mise trust && mise install
cd web && npm ci && npm run build && cd ..
go build ./cmd/arbor
scripts/lint.sh
```

Read `CLAUDE.md` for the code rules.

## Release

```bash
goreleaser check
goreleaser release --snapshot --clean
scripts/install_test.sh --dist dist
```

A tag `vX.Y.Z` on `main` makes a release. Push a tag only with the approval of the owner.

The release needs no secrets. The macOS binaries have only the ad-hoc signature of the Go linker. They are not notarized. `curl` sets no quarantine attribute, thus macOS runs a binary from `install.sh` with no Gatekeeper check.

`scripts/install_test.sh` tests `install.sh` against a fake release on a local server.

## License

MIT
