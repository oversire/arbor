# Arbor

Arbor is a local code viewer for git worktrees. It shows files and diffs with strong syntax highlighting, keeps review notes that become a prompt for an agent, does light edits, cleans up old worktrees, and shows a code map of each repo.

Arbor is one binary. `arbor` opens the current folder in the hub on `http://127.0.0.1:7691`. The hub serves the UI, and on the tailnet for your own devices. Each operation of the UI is also a CLI command.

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

Linux needs glibc 2.35 or later. Alpine and other musl systems are not supported. The installer stops on them.

## Commands

Each operation of the API is also a command. `arbor ops --json` lists them. `arbor serve`, `arbor open`, `arbor version`, `arbor server restart` and `arbor server log` are local commands, with no route. `arbor worker` is a hidden local command that the hub starts for each workspace. `arbor server stop` and the workspace commands are ops.

`arbor` with no command is `arbor open .`. `arbor PATH[:LINE]` is `arbor open PATH[:LINE]` when the first word is not a command name. Command names win: `arbor scan` runs the `scan` op, and `arbor open scan` opens a folder named `scan`. `arbor open --help` lists the flags of `open`.

<!-- ops:start -->
| Command | Route | Kind | Summary |
| --- | --- | --- | --- |
| `arbor branch ls` | `GET /v1/branches` | read | List the branches of a repo |
| `arbor changes` | `GET /v1/changes` | read | Show the changes of all worktrees in a folder |
| `arbor clean plan` | `GET /v1/clean/plan` | read | List the worktrees that are safe to remove, as a dry run |
| `arbor commit show` | `GET /v1/commit` | read | Show one commit: the header and the changed files |
| `arbor config get` | `GET /v1/config` | read | Show the settings of Arbor |
| `arbor config ls` | `GET /v1/config/ls` | read | List the settings of Arbor with the defaults |
| `arbor config set` | `POST /v1/config/set` | write | Change one setting of Arbor |
| `arbor diff` | `GET /v1/diff` | read | Show the diff of a worktree against its base |
| `arbor events watch` | `GET /v1/events` | read | Stream change events |
| `arbor file ls` | `GET /v1/files` | read | List the files of a worktree |
| `arbor file read` | `GET /v1/file` | read | Read one file of a worktree or the root folder |
| `arbor file write` | `POST /v1/file/write` | write | Replace the text of a file, if it did not change since you read it |
| `arbor map impact` | `GET /v1/map/impact` | read | Show the symbols, files and sections that the changes touch |
| `arbor map index` | `POST /v1/map/index` | write | Build the code map index of a worktree or a commit |
| `arbor map marks` | `GET /v1/map/marks` | read | Show the marks of costly code: I/O, loops, waits, concurrency and CPU |
| `arbor map outline` | `GET /v1/map/outline` | read | Show the call tree of a symbol, a file, a section or the entry points, with the cost of each call |
| `arbor map show` | `GET /v1/map` | read | Show the sections of a worktree with the change counts |
| `arbor note add` | `POST /v1/notes/add` | write | Add a review note |
| `arbor note close` | `POST /v1/notes/close` | write | Close the review round and archive its notes |
| `arbor note edit` | `POST /v1/notes/edit` | write | Change the kind or the text of a note |
| `arbor note ls` | `GET /v1/notes` | read | List the review notes of a worktree |
| `arbor note rm` | `POST /v1/notes/rm` | write | Remove a note |
| `arbor ops` | `GET /v1/ops` | read | List all operations |
| `arbor prompt` | `GET /v1/prompt` | read | Make the prompt for an agent from the notes |
| `arbor repo ls` | `GET /v1/repos` | read | List the repos under the root |
| `arbor resolve` | `GET /v1/resolve` | read | Tell the workspace, worktree, file and line of an address or a path |
| `arbor scan` | `GET /v1/scan` | read | Scan a worktree for risky cost: database, disk, network and CPU |
| `arbor scan accept` | `POST /v1/scan/accept` | write | Accept scan findings until their code changes |
| `arbor scan reopen` | `POST /v1/scan/reopen` | write | Show accepted scan findings again |
| `arbor server status` | `GET /v1/server` | read | Show the hub, its listeners and the worker of each workspace |
| `arbor server stop` | `POST /v1/server/stop` | write | Stop the hub and its workers |
| `arbor status` | `GET /v1/status` | read | Show the branch, the counts and the base of a worktree |
| `arbor tree` | `GET /v1/tree` | read | List one folder, with the change marks |
| `arbor workspace add` | `POST /v1/workspaces/add` | write | Add a folder as a workspace of the hub |
| `arbor workspace ls` | `GET /v1/workspaces` | read | List the workspaces and the state of their workers |
| `arbor workspace rm` | `POST /v1/workspaces/remove` | write | Remove a workspace from the list. No file changes |
| `arbor worktree ls` | `GET /v1/worktrees` | read | List the worktrees and groups under the root |
| `arbor worktree remove` | `POST /v1/worktrees/remove` | destroy | Remove worktrees with git worktree remove, and delete their merged branches |
<!-- ops:end -->

## Serve

Each `ARBOR_HOME` (`~/.config/arbor` by default) has one hub. The hub listens on port `7691` by default. Change the port with `arbor config set port PORT`.

`arbor` and `arbor open` start the hub in the background when no hub runs. They add the folder as a workspace, open the address in the browser and return at once. The hub keeps running. Progress lines go to stderr. The address goes to stdout. `arbor open --print PATH` prints only the address. `arbor open --json PATH` prints the target JSON, as `arbor resolve --json` does.

`arbor open` gives flags for more views:

| Flag | Shows |
| --- | --- |
| `--at REV` | the file at a commit, branch or tag, read only |
| `--commit SHA` | the change of the file in a commit, or the whole commit with no PATH |
| `--diff` | the changes of the file against its base |
| `--compare BASE...HEAD` | the diff between two refs |
| `--old` | the line on the old side of a diff |
| `--print` | print the address and do not open the browser |
| `--json` | print the target JSON and do not open the browser |

`PATH` can end in `:LINE` or `:LINE-END`. Use only one of `--at`, `--commit`, `--diff` and `--compare`.

`arbor serve` runs the hub in the foreground. Stop it with Ctrl-C. `arbor serve --detach` starts the hub in the background and returns when the hub answers. A hub holds the lock while it runs. A second `arbor serve` gives exit 4.

`arbor server status` shows the hub, its listeners, the lock and the worker of each workspace. `arbor server stop` stops the hub and its workers with exit 0. `arbor server restart` stops the hub and starts the hub of this binary. The workspaces stay. `arbor server log` prints `server.log`. `--follow` waits for new lines.

The hub adds a folder as a workspace on each `arbor` and `arbor open`. A folder inside a workspace changes nothing. A parent folder takes in the workspaces below it. The hub starts one worker for each workspace at the first request to it. The worker stops after `worker_idle` (default `30m`, `0`: never). A crashed worker starts again at the next request. After 3 starts in one minute, the hub gives a crash loop error.

The hub files live in the Arbor folder (`~/.config/arbor` or `$ARBOR_HOME`):

| File | Content |
| --- | --- |
| `server.lock` | The lock that the running hub holds. The only proof that a hub runs. |
| `server.json` | The pid, port, version, URLs, owner and token of the running hub. Mode 0600. |
| `server.log` | The log of a hub that runs in the background. It rotates at 10 MB. |
| `server.log.1` | The previous log file, when `server.log` passes 10 MB. |
| `workspaces.json` | The workspace roots, their counts and their last use. |
| `workspaces.json.lock` | The file lock of `workspaces.json`. |
| `run/` | The sockets of the workers, one for each workspace. |

`arbor serve` prints each URL:

```text
Arbor serves on http://127.0.0.1:7691
Arbor serves on http://mbp.example.ts.net:7691
```

`serve` reads the tailnet each minute. Thus Tailscale can start after Arbor. `serve` prints a line when a tailnet listener opens or closes.

### Addresses

The address of a page is the path of the file or folder on disk. `/~` is the home folder of the hub. `/-/` ends the worktree path and names a git view. `#L` names a line and `#O` names the old side of a diff. A path that ends in `:LINE` or `:LINE-END` redirects to `#L`. An old `/?wt=` link redirects to the path address. `arbor resolve ADDRESS` shows the workspace, worktree, view, revision, file and lines of an address or a path. `arbor resolve --json` shows the full target.

| Address | Shows |
| --- | --- |
| `/` | the workspace list |
| `/~/Projects/ws/arbor/cmd/arbor/local.go#L272` | the file in the working tree, at line 272 |
| `/~/Projects/ws/arbor/-/blob/feature/x/cmd/arbor/local.go#L272-L290` | the file at the branch `feature/x`, read only |
| `/~/Projects/ws/arbor/-/commit/a1b2c3d/cmd/arbor/local.go#O268` | the file change in a commit, line 268 on the old side |
| `/~/Projects/ws/arbor/-/diff/cmd/arbor/local.go` | all changes of the file against the base |
| `/~/Projects/ws/arbor/-/diff/cmd/arbor/local.go?base=checkout` | the same, against the branch of the main checkout |
| `/~/Projects/ws/arbor/-/compare/main...feature/x/web` | the changes between two refs, below `web` |
| `/~/Projects/ws/-/changes?part=.wt/oversire-12&base=checkout` | the changes of all worktrees of a folder |
| `/~/Projects/ws/arbor/README.md:12` | redirect to `.../README.md#L12` |

The page address of a folder with changes uses `/-/changes`: `/<folder>/-/changes?part=.wt/oversire-12&part=.wt/oversire-13&base=checkout` shows the changes of the worktrees in those part folders. `part=` names one folder below the address folder. Give `part=` again for more parts. `base=checkout` uses the branch of the main checkout of each repo, as OverSire does. On a diff address, `/-/diff/<file>?base=checkout` compares the file against the same base.

`--host` sets the listeners:

| `--host` | Listeners | Access |
| --- | --- | --- |
| (none) | loopback, and the tailnet when Tailscale is up and `serve_tailnet` is true | loopback: Host check. Tailnet: Host check and same user |
| `127.0.0.1`, `localhost`, `::1` | loopback only | Host check |
| `tailnet` | loopback and the tailnet. `serve` stops with an error when there is no tailnet address | as the default |
| other, for example `0.0.0.0` or a LAN address | that address only | token |

The access rules:

- Host check: the `Host` header must be a name of the listener, with the port. On the tailnet, the names are the tailnet addresses of this machine, the MagicDNS name (`mbp.example.ts.net`) and its first label (`mbp`). This stops DNS rebinding.
- Same user: Arbor runs `tailscale whois` for the peer address. Only the devices of the same Tailscale user, with no tags, get access. Shared nodes, tagged nodes and other users get 403. Arbor keeps each answer for 5 minutes.
- Token: open the link with `?token=` that `serve` prints. Arbor sets a cookie and removes the token from the URL. Without the token, the server gives 401. A request from loopback to a loopback name needs no token.
- Each request that changes data needs the `X-Arbor-Token` header. The UI reads the token from the page.

Arbor finds the Tailscale CLI on the `PATH`, or in `/Applications/Tailscale.app` on macOS.

On macOS, the first listener that is not loopback can show the firewall prompt "Do you want the application arbor to accept incoming network connections?". Click Allow, else other devices cannot connect.

To stop the automatic tailnet listener:

```sh
arbor config set serve_tailnet false
arbor config ls
```

A running `serve` applies the change at its next tailnet read. `--host tailnet` ignores `serve_tailnet`.

### Move from 0.2

An Arbor 0.2 server has no `server.json` and holds no lock. On the hub port, the new CLI asks `GET /v1/health` and `GET /v1/ops`. A 0.2 server gives a message with its root and its port, with exit 4. Stop it with Ctrl-C in its terminal, then run `arbor` again. Arbor never stops it.

Old `/?wt=...&f=...&kind=...#L...` links still open. The hub redirects them to the path address. `install.sh` runs `arbor server restart` after an install when a hub runs.

## Embed the hub

The Go package `github.com/oversire/arbor/hub` runs the shared Arbor hub in another Go program.

- `hub.Run(ctx, hub.Options{...})` runs the hub until `ctx` ends. Set `Worker` to the argv of a worker of the host program, for example `[]string{os.Executable(), "arbor", "worker"}`. The hub adds the worker flags `--root`, `--socket` and `--depth`. The host program runs `hub.RunWorker` in its hidden worker command.
- `Owner` names the host program in `server.json`. `arbor server stop` and `arbor server restart` refuse a hub of another owner.
- `hub.NewClient` finds a running hub, adds workspaces and resolves addresses. `hub.HasUI` and `hub.ModuleVersion` tell about the embedded build.
- On a system other than macOS and Linux, the package compiles and each function gives `hub.ErrUnsupported`.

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

## Code map marks

The code map marks costly Go, JavaScript, TypeScript, Python, SQL and dbt code. The marks show where data goes in and out, and where the code repeats, waits or uses much CPU. Test code gets no marks. There are 14 kinds:

| Kind | Meaning |
| --- | --- |
| SQL | Reads or writes a database. The resource is the table and the package folder. |
| FILE | Reads or writes files. |
| IN | Takes requests: an HTTP server or a listener. |
| OUT | Sends requests: an HTTP client or a dial. |
| EXE | Runs a process. |
| LOOP | Calls I/O in a loop: directly, or through a function at most 3 calls below. A Jinja `for` in a dbt model is also a LOOP. |
| WAIT | Waits: sleep, timer, ticker. |
| CONC | Uses goroutines, channels or locks. |
| CPU | Uses much CPU: regexp, reflect, sort, hash. |
| JOIN | A join. The flag cross marks a join with no condition. |
| SCAN | A read of a whole table: no filter, or a function on the filter column. |
| STAR | `SELECT *`. |
| SORT | ORDER BY, DISTINCT, UNION, window. |
| MAT | The materialization of a dbt model: table, view, incremental or ephemeral. |

The presets are Cost (SQL, FILE, IN, OUT, EXE, LOOP, WAIT), I/O only (SQL, FILE, IN, OUT, EXE), All and None. Cost is the default. Each mark compares the worktree with its base: `+` is new, `~` is changed and `−` is removed.

```sh
arbor map marks .wt/task/arbor                       # the root: the kinds, the cells and the resources
arbor map marks .wt/task/arbor --section internal    # one section
arbor map marks .wt/task/arbor --file codemap/store.go --json
```

### Languages

| Lang | Files | Parser | Cost rules |
| --- | --- | --- | --- |
| go | `.go` | `go/parser` | Go code |
| js | `.js`, `.jsx`, `.mjs`, `.cjs`, `.ts`, `.tsx`, `.mts`, `.cts` | gotreesitter | catalog `js.json` |
| py | `.py` | gotreesitter | catalog `py.json` |
| sql | `.sql` | polyglot | Go code |
| dbt | the models and macros of a dbt project | polyglot | Go code |
| html | `.html`, `.htm` | `golang.org/x/net/html` (tokenizer) | inline scripts: catalog `js.json`; resources: Go code |

The JS, TS and Python rules are data in `codemap/script/catalog/*.json`. A rule names a module, a callee and a kind. TypeScript paths of `tsconfig.json` and `jsconfig.json` resolve imports. The JS front end skips `.d.ts` files, minified files, `node_modules/` and files larger than 1 MiB.

The Python front end follows relative imports, and absolute imports from each folder above the file and from its `src/` folder. `self.m()` and `cls.m()` give an edge when the class declares `m`. FastAPI and Flask route decorators give HTTP entries, and `if __name__ == "__main__":` gives a main entry. It skips `site-packages/`, `__pycache__/`, `node_modules/`, `vendor/` and hidden folders.

A page is an entry. An external script, style sheet, image, frame or form target is an `out` fact with the host. A local `<script src>` is a call to the top-level code of the file. The JS front end indexes each inline script, and the symbols of the script belong to the page. Template tags (`{{ }}`, `{% %}`, `<% %>`) are ignored. The HTML front end skips `node_modules/`, `vendor/`, hidden folders and files larger than 1 MiB.

## SQL

The code map reads SQL from two places:

- `.sql` files outside a dbt project,
- the rendered SQL of each dbt model (see dbt),
- SQL text in Go code: `Exec`, `Query`, `QueryRow`, `Prepare` and their `Context` forms.

The dialect of Go SQL comes from the driver imports of the package, then from the `require` lines of `go.mod`. Else it is generic.

The query marks (JOIN, SCAN, STAR, SORT) need the polyglot library. With no library, `CREATE TABLE`, `CREATE INDEX` and the verb and table of each statement still show. After you add the library, run `arbor map index --force` to build the index again.

## dbt

A dbt project is a folder with a `dbt_project.yml`. The code map reads it without dbt:

- Each model, source, exposure, macro and seed is a symbol. `ref`, `source` and macro calls are edges. An exposure is an entry point. Models, sources and seeds are tables.
- The facts of a model are `mat` (the materialization, the MAT mark), `incr` (an `is_incremental()` block) and the Jinja `for` (a LOOP mark). The rendered SQL of the model also gets the SQL facts (JOIN, SCAN, STAR, SORT).
- Arbor renders each model with stubs for the dbt functions. `env_var` gives only its default: Arbor never reads the environment. A model that needs a database (`run_query`, `statement`, `adapter`) does not render. Its edges then come from a text search and have `conf: name`.
- The dialect comes from `metadata.adapter_type` of `target/manifest.json`, then from the `type` of the target in `profiles.yml` (`DBT_PROFILES_DIR`, the project folder, then `~/.dbt`), else it is generic. Arbor reads only the `type` and `target` keys of `profiles.yml`.
- The package macros come from `dbt_packages/` of the worktree. Run `dbt deps` first. With no packages, a call of a package macro gets a stub.
- Arbor never runs dbt, never uses the SQL in `target/`, and needs no manifest.
- A change of `profiles.yml` or of `target/manifest.json` does not make a stored index stale. Run `arbor map index --force`.
- Check a project by hand with `scripts/dbt-check.sh DIR`. It prints counts only.

## Cache

Arbor keeps a cache folder:

- `~/Library/Caches/arbor` on macOS,
- `$XDG_CACHE_HOME/arbor` or `~/.cache/arbor` on Linux,
- `$ARBOR_HOME/cache` when `ARBOR_HOME` is set.

It holds `lib/` (the SQL library), `sql/` and `dbt/`. The cap is 200 MB for `sql/` and `dbt/`. The least recently used files go first. You can delete the folder at any time.

## Scan for cost

`arbor scan` finds risky cost in a worktree: database, disk, network and CPU. It uses the code map marks and a set of rules. Each finding has a risk, the place in the code, the entries that reach it (HTTP routes and `main`) and a question for the reviewer. Arbor does not know table sizes or traffic. Thus a finding is a question, not a verdict.

The scan has two modes:

- Baseline (no `--base`): all the findings of the worktree. The state of each finding (`new`, `changed`, `same`) compares with the default base of the repo.
- Diff (`--base REF`): only the new and the changed findings, the findings of the diff rules, and the gains (costs that the change removes).

```sh
arbor scan .wt/task/arbor                                   # baseline, text
arbor scan .wt/task/arbor --base main --format json         # diff, JSON
arbor scan .wt/task/arbor --base main --format md           # a pull request comment
arbor scan .wt/task/arbor --kinds sql --kinds out --limit 10
arbor scan .wt/task/arbor --base main --fail-on high        # exit 5 when a high finding is open
```

The arguments:

| Argument | Meaning |
| --- | --- |
| `--base REF` | the base ref. With a base, the scan is in diff mode |
| `--format` | `text` (default), `json` (the same as `--json`) or `md` |
| `--fail-on` | `high`, `medium` or `low`. A finding at this risk or above gives exit 5 and `"failed": true` |
| `--kinds` | keep only the findings of these mark kinds |
| `--limit N` | show at most N findings. The summary counts all findings |
| `--accepted` | also show the accepted findings |

The rules:

| Rule | Risk | Mode | Check |
| --- | --- | --- | --- |
| `sql-in-loop` | high | both | How many times can this loop run? Can one query read or change all the rows? |
| `out-in-loop` | high | both | How many calls can this loop make? Can one batch call do the work? |
| `file-in-loop` | high | both | How many files can this loop read or write? Can one read or write do the work? |
| `exe-in-loop` | high | both | How many processes can this loop start? Can one process do the work? |
| `go-in-loop-no-limit` | high | both | How many goroutines can this loop start? What limits them? |
| `incremental-filter-removed` | high | diff | Does each run now read the full source? Is this on purpose? |
| `cross-join` | high | both | How many rows does each side have? Is the cross join on purpose? |
| `net-in-request` | medium | both | Can this run after the response, or with a timeout? |
| `sql-changed` | medium | diff | Is there an index for the new filter or join? How many rows can come back? |
| `client-no-timeout` | medium | both | What stops this call when the server does not answer? |
| `mat-changed` | medium | diff | Who reads this model, and how often does it build now? |
| `new-join` | medium | diff | Is there an index on the join columns? Can the join make more rows? |
| `new-scan` | medium | diff | How large is this table? Can a filter use an index? |
| `sort-in-shared-view` | medium | both | Each reader runs this sort again. Can this model be a table, or can the sort move to the readers? |
| `cpu-in-loop` | low | both | How many times can this loop run? Can the work move out of the loop? |
| `jinja-loop` | low | both | How many SQL blocks can this loop make? |
| `star-in-shared-model` | low | both | Do the readers need all the columns? |
| `cost-removed` | gain | diff | (none: the change removes a high or medium cost) |

A loop rule also finds I/O in a function at most 3 calls below the loop. When one place matches more rules, the finding has the first rule and lists the others in `also`. The risk goes one step down when the fact is a match by name only (`conf: name` or `guess`), or when an index answers the check.

Accept a finding when its cost is not a problem. The accept holds until the code of the finding changes. Then the finding opens again. Arbor keeps the accepted list in `<git common dir>/arbor/scan/accepted.json`. Git does not track this file. All worktrees of the repo share it.

```sh
arbor scan accept .wt/task/arbor 'out-in-loop:events#Notify:ba2f0ad2' --note "The list has at most 10 rows"
arbor scan reopen .wt/task/arbor 'out-in-loop:events#Notify:ba2f0ad2'
```

`scan accept` and `scan reopen` publish the event `findings.changed` for the worktree. A gain needs no accept.

`arbor scan accept` and `arbor scan reopen` are commands. Thus a worktree with the name `accept` or `reopen` needs a path: `arbor scan ./accept`.

The web UI shows the same findings. A linked worktree scans against the base of its repo (diff mode). The main checkout scans in baseline mode. The Calls tab has a RISK column: the worst finding of the call itself, with a shape and a word (`▲ High`, `◆ Medium`, `● Low`, `○ Gain`). The narrow panel shows a pill with the shape and a letter (`▲H`). The inspector shows a risk box for each finding of the selected call, with Accept or Reopen. The Risks tab of the panel lists the findings by risk. The Scan tab (palette: "Scan this worktree for cost risks") shows the full report, the cost against the baseline and the rules. Its button `Copy for a PR` copies the Markdown report. In the Scan tab, accept the selected findings with a note, add all findings as review notes, or reopen an accepted finding with "Show accepted".

The steps for a review agent:

1. Run `arbor scan WORKTREE --base main --format json`.
2. Read the high and the medium findings.
3. Answer the `check` question of each finding from the code.
4. Add a note for a real problem (`arbor note add`), or accept the finding with the reason (`arbor scan accept WORKTREE ID --note ...`).

## Develop

```bash
mise trust && mise install
cd web && npm ci && npm run build && cd ..
scripts/polyglot.sh build $(go env GOOS)/$(go env GOARCH)   # the SQL library (Rust, from mise install)
CGO_ENABLED=0 go build ./cmd/arbor
scripts/lint.sh
scripts/bench-compare.sh main HEAD   # compare the codemap benchmarks of two commits
```

Without `scripts/polyglot.sh build`, a local build has no SQL library, and the SQL analysis uses the fallback.

Read `AGENTS.md` for the code rules.

## Release

```bash
goreleaser check
goreleaser release --snapshot --clean
scripts/install_test.sh --dist dist
```

A tag `vX.Y.Z` on `main` makes a release. Push a tag only with the approval of the owner.

The release job first builds the SQL library for the 4 platforms (`scripts/polyglot.sh`). Then goreleaser embeds them. A local `goreleaser release --snapshot` needs the 4 libraries in `codemap/polyglot/lib/`, or the binaries have no SQL library.

The release needs no secrets. The macOS binaries have only the ad-hoc signature of the Go linker. They are not notarized. `curl` sets no quarantine attribute, thus macOS runs a binary from `install.sh` with no Gatekeeper check.

`scripts/install_test.sh` tests `install.sh` against a fake release on a local server.

## License

MIT

Third-party code: gotreesitter and its JavaScript, TypeScript and Python grammars (MIT), in the binary, and polyglot-sql (MIT), in the SQL library. See `NOTICE`.
