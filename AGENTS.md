# AGENTS.md

Instructions for humans and coding agents in this repository.

Prefer types that own behavior. Prefer fewer, denser files. Prefer explicit wiring over package-level state. Do not make `util` packages, one-function files, or interfaces with only one implementation.

Write all prose in ASD-STE100 Simplified Technical English: docs, comments, commit messages, UI text. Use short sentences, active voice and present tense.

## What Arbor is

Arbor is a local code viewer for git worktrees. One Go binary (`arbor`) serves a web UI on `127.0.0.1:7691` and is also the CLI. Arbor:

- finds the repos and the nested worktrees under a start folder,
- shows files and diffs with strong syntax highlighting,
- keeps review notes and turns them into a prompt for an agent,
- does light file edits,
- cleans up old worktrees,
- shows a code map: the areas of a repo, the calls of a function, and the effect of a change.

The `codemap` module is a library of its own. The OverSire daemon imports it and reads the same index files. The design is the proposal artifact: https://claude.ai/artifact/2Qgk5aTBNGDJoVY8j1Sev8

## Repository structure

```text
cmd/arbor/          thin main: entry point, version
hub/                the one public package: run the hub, run a worker, a client
internal/proc/      the wiring of the process, the hub and the worker serve flows
internal/ops/       the operation registry. Each op makes one HTTP route and one CLI command
internal/api/       HTTP server: listener, token, Host check, the routes from ops, the embedded UI
internal/cli/       the command tree, made from ops
internal/home/      the paths of Arbor (~/.config/arbor, ARBOR_HOME)
internal/<domain>/  one service per object family: scan, git, files, review, clean
codemap/            its own Go module (github.com/oversire/arbor/codemap): index, schema, layout, indexers
codemap/polyglot/   the FFI of the polyglot SQL library (purego, no cgo) and its Rust crate (lite/)
web/                the UI: Preact, TypeScript, CodeMirror 6, Vite. web/dist is embedded
scripts/            lint.sh, install_test.sh, polyglot.sh, dbt-check.sh
install.sh          the curl installer (its URL needs the repo root)
```

Dependency direction is one way:

```text
cmd/arbor ──▶ cli ──▶ ops ──▶ <domain services> ──▶ codemap
cmd/arbor ──▶ proc ──▶ api ──▶ ops
hub ──▶ proc, internal/hub, home
proc ──▶ web (embed)
```

- `proc` owns the process wiring. Only `cmd/arbor` and `hub` import it.
- `hub` is the only public package. Keep it small. It exports its own types, never an internal type. Each function has a stub in `run_other.go`.
- The hub of a host program sets no signal handler, no default logger and no exit.
- `ops` is the only place that names an operation. `api` and `cli` are peers. Neither imports the other.
- Domain services never import `ops`, `api` or `cli`.
- `codemap` imports nothing from this repo. It has no dependency on the root module and keeps its dependencies few. The OverSire daemon imports it.
- `home` owns each Arbor path. Do not build `~/.config/arbor` paths in other places.

## The parity rule

Each operation of the API is also a CLI command. This is a hard rule.

- An operation is one `ops.Op`: name, summary, method, path, typed input, typed output, and a `Run` function. The HTTP route and the CLI command both come from it. Do not write a route or a command by hand.
- The CLI runs the op in process. It does not need a running server.
- `arbor <op> --json` prints the same JSON as the API.
- An op that deletes or changes data outside Arbor (for example `worktree remove`) has `Kind: Destroy`. The CLI asks for `--yes`, and the API asks for `"confirm": true`.
- CLI exit codes: 0 done, 1 error, 2 needs a confirm, 3 not found, 4 conflict, 5 findings at or above `--fail-on` (`arbor scan`).
- Global flags (`--root`, `--depth`) come before the command name. After the command name, each flag belongs to the op.
- Route convention: a Read op is `GET /v1/<noun>[/<sub-noun>]`. A Write or Destroy op is `POST /v1/<noun>/<verb>`. The args come from the query string (GET) or from the JSON body (POST). A worktree id has slashes, so it is an arg and not a path part.
- `arbor ops --json` lists all operations. The UI command palette reads the same list.
- `TestOpsParity` fails when a route has no command, or a command has no route.
- The local commands are `serve`, `open`, `version`, `server restart`, `server log` and the hidden `worker`. `server stop` is an op.
- `GET /v1/health` is a fixed route outside the op list, as the UI page route is.
- The UI is a client of the API only. Each UI command that changes data names its op.

## Go rules

### Types, methods, functions

- If several functions have the same first argument of type `T` or `*T`, make them methods of `T`.
- Put related state on a struct. Inject the dependencies in `NewT(...)`.
- Fields are unexported by default.
- All receivers of a type are pointers, or all are values.
- Package-level functions are OK for `NewT` and `MustT` constructors, pure conversions, and work across two or more types.
- Do not extract a one-off function unless it is used again or it names a real concept.

### Files

- One file for each type or topic, not one file for each function.
- Do not make `helpers.go`, `utils.go`, `misc.go`, or files with the name of one function.
- HTTP: the server and `Listen` are in `server.go`. The routes come from `ops`. Middleware is in `middleware.go`.
- Tests: `foo_test.go` next to `foo.go`.
- If a new file has less than about 80 lines and is not a test, generated output or a new type, put the code in the file of its topic.

### Interfaces

- Accept interfaces, return concrete structs.
- Keep interfaces small. The consumer defines them.
- Do not add an interface only for a mock. Add a seam only when a test or a second implementation needs it.

### Wiring and state

- `proc` owns the process wiring. `cmd/arbor` is a thin entry point.
- No package-level mutable state. Allowed: sentinel errors, `regexp.MustCompile`, `//go:embed` contents, `version`. Each other global needs `//nolint:gochecknoglobals // <reason>`.
- No `init()`.
- Config is a struct. Load it at the start and inject it. The exception is `config.json` (`home.ConfigCache`): it loads again when its file changes, so `arbor config set` applies to a running server.

### Context, errors, concurrency

- `context.Context` is the first argument of each function that does I/O or waits.
- Do not keep a request context on a struct.
- Wrap errors: `fmt.Errorf("read %s: %w", path, err)`.
- Use sentinel errors and `errors.Is` / `errors.As`. Do not compare error strings.
- Do not panic in library code.
- Do not ignore an error with `_ =` unless the reason is on that line.
- Each goroutine has a stop condition (cancel, `WaitGroup` or `errgroup`).

### Git

- Run the `git` binary through one runner type with an injected `exec`. Tests use a real temporary repo, not a mock of git output.
- Read-only git commands use `--no-optional-locks`.
- Arbor never runs `git push`, `git reset --hard` or `git clean`.

### Logging

- Each service sets `log` in `New` with `slog.Default().With("source", "<service>")`.
- No `log.Printf`, no package-level logger, no `fmt.Println` for operations.
- Libraries return errors. Log at the edge (handler, CLI action).

### API

- `internal/api` is thin: decode, call the op, write JSON.
- The loopback listener binds to `127.0.0.1`. A request with a `Host` header that is not the listen address gets 403.
- Each listener that is not loopback has a real access check: a tailnet listener checks the Host and the peer (same Tailscale user, no tags). A `--host` listener needs the token one time. See "Serve" in `README.md`.
- Each request that changes data needs the token header (`X-Arbor-Token`). The server makes the token at the start and gives it to the UI in the page.
- Each error is `{"error":{"code","message"}}`. The codes are `not_found` (404), `conflict` (409), `validation` (400), `confirm_required` (428), `forbidden` (403) and `internal` (500). A `confirm_required` error also has `result`: the dry-run plan of the op.
- A file write takes the revision that the client read (`If-Match`). A stale revision gives 409 `conflict`.
- Keys are snake_case. Times are RFC3339 UTC.

## The codemap module

- It is its own Go module in `codemap/`, with its own tags (`codemap/vX.Y.Z`).
- The index file is `<git common dir>/codemap/<commit>.json`. A file lock protects each write. An index of a commit never changes after it is written.
- The JSON Schema is in `codemap/schema/`. Each schema has `"x-codemap-schema": N`. A new optional field keeps N. A removed field, a renamed field, a new required field or a changed type increases N.
- `codemap/testdata/fixtures/` has the fixtures. Go, TypeScript and Swift (in OverSire) decode the same fixtures.
- The treemap layout fixture has the input and the expected rectangles. The TypeScript layout and the Swift layout must give the same rectangles.
- Each language is a `Frontend`. The Go front end (`GoIndexer`) is in the core package. The other front ends are sub-packages of `codemap`, so the core links no parser library.
- Each front end is one file or one sub-package. The cost rules of JS, TS and Python are data in `codemap/script/catalog/`. A change of a catalog increases its `version`.
- `codemap/polyglot`, `codemap/sqlfront`, `codemap/dbt` and `codemap/script` (JS, TS and Python, with gotreesitter) are sub-packages. Only `proc` wires them. The core gets the analyzer through `QueryAnalyzer`.
- A front end that reads files that git ignores (for example `dbt_packages/`) uses `Outside`.
- The builder gives each file to the first front end that claims it. The order of the list in `proc` is the claim order.
- A front end returns a `Part` (symbols, calls, errors, entries, tables). It does not write files.
- The golden cases of a front end are in `codemap/testdata/golden/<lang>/<case>/`: the input in `src/`, the expected index in `want.json`. Run `go -C codemap test -run . -update .` to write them again, then check the diff.

## Web rules

The stack is Preact with `@preact/signals`, TypeScript (strict), CodeMirror 6, Vite and Biome. Do not add a UI framework, a CSS framework or a state library. Ask the user before you add a runtime dependency.

- `src/workbench/`: the shell (title bar, activity bar, side bar, editor area, panels, status bar), the resizable splits, the command palette.
- `src/state/`: one store of signals. The URL keeps the state that a link must open again. Each view reads the store. Derived values are `computed`.
- `src/views/`: side bar and panel views (explorer, changes, search, clean up, code map with the Calls, Map and Risks tabs, notes). Each view implements `View`.
- `src/editors/`: each way to open a file implements `EditorKind` (code, diff, clean-up plan, the Calls tab, the Scan tab, the flow map). CodeMirror is only in `src/editors/`.
- `src/codemap/`: the codemap types, the decoders and the treemap layout port. No component and no fetch.
- `src/commands/`: each `Command` has an id, a title, keys, and the `op` that it calls when it changes data.
- `src/api/`: the only code that calls `fetch`. Its types come from the op list.
- Each panel size and each split is resizable by mouse and by keyboard. The sizes stay in local storage.
- Color is never the only signal. Use the Okabe-Ito palette plus shape and text. Each control works with the keyboard.
- One component for each file. Named exports only.
- `cli/web` of OverSire has copies of the color tokens in `workbench.css`, of `workbench/roving.ts` and of `workbench/layout.ts`. When you fix one of them, look at the other copy.

## Tests

- Table-driven Go tests next to the code.
- Use `t.Parallel()` when the test has no shared mutable state.
- A test never touches the real home or the real repos of the user. Use `t.TempDir()` and set `ARBOR_HOME`.
- A test that starts a worker uses a short temp folder (`os.MkdirTemp("", "arb")`) for `ARBOR_HOME`. A `t.TempDir()` path is too long for a Unix socket on macOS.
- Web: Vitest for the state, the commands and the layout. Keep DOM tests few.
- Run only the impacted tests: the tests of the code that you change, of the direct callers of a changed exported name, and of the readers of a changed shared file (a contract, a schema, a fixture). They must cover each changed behavior. Do not run all tests. CI runs them.
- The polyglot tests skip when the library is missing. Set `ARBOR_REQUIRE_POLYGLOT=1` to make them fail. CI sets it on Linux.
- `scripts/dbt-check.sh DIR` is a check by hand of a real dbt project. Do not write the name, the models or the macros of a private dbt project in the repo.
- The bench gate (`.github/workflows/bench.yml`) runs `scripts/bench-compare.sh` on each pull request that changes `codemap/`. It fails when the geomean of `sec/op` is more than 10 % slower and at least one benchmark is slower with p < 0.05. The label `bench-skip` stops the gate for a pull request.

## Lint and format

New code must pass:

```bash
scripts/lint.sh          # each Go module (golangci-lint) and web/ (biome, tsc)
scripts/lint.sh --new    # on a branch: only the code that is new against main
```

- See `.golangci.yaml` and `web/biome.json`.
- Format Go with `gofmt` and `goimports`. Format the web code with `npm run fmt` in `web/`.
- Do not add `//nolint` or `biome-ignore` without a reason on the same line.
- `go.mod` pins Go with its `toolchain` line. `mise.toml` sets `GOTOOLCHAIN` to the same version and pins Node. Run `mise trust` one time in each new clone or worktree.

## Build

```bash
go work init . ./codemap                     # one time for each clone and worktree
cd web && npm ci && npm run build && cd ..   # makes web/dist
go build ./cmd/arbor
```

A Go build without `web/dist` gives a binary with an empty UI. A module download has the UI only at a release tag. Release with `scripts/release.sh VERSION`. A change of `codemap` gets its own tag `codemap/vX.Y.Z` first. Then update the require in the root `go.mod`.

SQL analysis needs the polyglot library: `scripts/polyglot.sh build $(go env GOOS)/$(go env GOARCH)`. A build without it compiles and uses the fallback. Always build and test with `CGO_ENABLED=0`.

## What not to do

- Do not add a route or a command that is not an op.
- Do not write to the store or a repo from the UI by a path that is not an op.
- Do not import the root module from `codemap`.
- Do not add a package-level helper for logic that is used one time and belongs on a type.
- Do not add `handlers/`, `models/` or `services/` folders that only sort file types.
- Do not add a global client, a global logger or a global config.
