# Arbor

Arbor is a local code viewer for git worktrees. It shows files and diffs with strong syntax highlighting, keeps review notes that become a prompt for an agent, does light edits, cleans up old worktrees, and shows a code map of each repo.

Arbor is one binary. `arbor` serves the UI on `http://127.0.0.1:7691`. Each operation of the UI is also a CLI command.

Status: early development. There is no release yet.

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

Uninstall: `rm ~/.local/bin/arbor`.

Supported: macOS and Linux, amd64 and arm64.

## Commands

Each operation of the API is also a command. `arbor ops --json` lists them. `arbor serve` and `arbor version` are local commands, with no route.

<!-- ops:start -->

| Command | Route | Kind | Summary |
| --- | --- | --- | --- |
| `arbor branch ls` | `GET /v1/branches` | read | List the branches of a repo |
| `arbor diff` | `GET /v1/diff` | read | Show the diff of a worktree against its base |
| `arbor events watch` | `GET /v1/events` | read | Stream change events |
| `arbor file ls` | `GET /v1/files` | read | List the files of a worktree |
| `arbor file read` | `GET /v1/file` | read | Read one file of a worktree |
| `arbor map impact` | `GET /v1/map/impact` | read | Show the symbols, files and sections that the changes touch |
| `arbor map index` | `POST /v1/map/index` | write | Build the code map index of a worktree or a commit |
| `arbor map outline` | `GET /v1/map/outline` | read | Show the call tree of a symbol, a file or a section |
| `arbor map show` | `GET /v1/map` | read | Show the sections of a worktree with the change counts |
| `arbor ops` | `GET /v1/ops` | read | List all operations |
| `arbor repo ls` | `GET /v1/repos` | read | List the repos under the root |
| `arbor status` | `GET /v1/status` | read | Show the branch, the counts and the base of a worktree |
| `arbor tree` | `GET /v1/tree` | read | List one folder, with the change marks |
| `arbor worktree ls` | `GET /v1/worktrees` | read | List the worktrees and groups under the root |
<!-- ops:end -->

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

The release signs and notarizes the macOS binaries. It needs these repository secrets: `MACOS_SIGN_P12`, `MACOS_SIGN_PASSWORD`, `MACOS_NOTARY_ISSUER_ID`, `MACOS_NOTARY_KEY_ID` and `MACOS_NOTARY_KEY`. The release stops when one is empty.

`scripts/install_test.sh` tests `install.sh` against a fake release on a local server.

## License

MIT
