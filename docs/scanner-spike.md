# Scanner spike

This document gives the measured results for three libraries. Arbor can use them to scan more languages: gotreesitter (JS, TS, TSX, Python), polyglot-sql (SQL) and gonja v2 (dbt Jinja). The item is OVERSIRE-807. The parent is OVERSIRE-806.

## Result

| Library | Result | Reason in one line |
|---|---|---|
| gotreesitter | Go | 0 files with ERROR nodes. 834 files parse in about 100 ms. Growth is 2.1 MB. |
| polyglot (FFI, purego) | Go, with two conditions | It loads without cgo. 98.5 % of the rendered dbt models analyze. The p95 of `analyze_query` is 57 ms, not 5 ms. |
| gonja v2 | Go, with two conditions | 90.4 % of the models render. 99.8 % of the edges equal `depends_on`. The macro load costs 3 s. |

The two conditions for polyglot:

1. Use `analyze_query` only for facts that need it. Use `polyglot_parse` (AST) for DDL, INSERT and join kinds.
2. Run `analyze_query` in the background, and cache the result by the hash of the rendered SQL. Its cost is about 4 to 8 us for each byte of SQL.

The two conditions for gonja:

1. Cache the macro closure by the hash of each macro file. Loading 1,467 macro files costs 3 s. A model renders in 0.26 ms.
2. Keep the fallback for the 10 % of models that do not render (a regex edge with `conf: name`).

## Machines and versions

| Item | Value |
|---|---|
| Scanner runs | Apple M1 Max, 10 cores, 32 GiB, macOS 15.7.3 |
| Go benchmarks | Apple M4, 10 cores, 16 GiB, macOS 15.8.1 (the machine `mini`, chosen by `oversire verify`) |
| Go | go1.26.5 |
| Rust | 1.88.0 |
| Docker | 25.0.3 (debian:bookworm-slim and alpine:3, arm64 native, amd64 emulated) |
| gotreesitter | v1.0.0-rc.2 |
| purego | v0.11.3 |
| gonja | v2.10.0 |
| polyglot-sql | 0.14.5 (crates.io pin `=0.14.5`, same pin as mcp-query) |
| arbor commit at the start | fd9f739 |
| Private dbt project | Snowflake, 575 models, read only |
| cli commit | 1aa8b55 |

The M1 Max was not quiet. The load average was 10 to 40 because other users share the machine. Treat each time as an upper bound. The tables give the median of at least 3 runs (5 for scans, 7 for the Go benchmarks).

### Pinned repos

`codemap/testdata/bench-repos.txt` holds the pins. `scripts/bench-repos.sh` clones them into `${ARBOR_BENCH_REPOS:-$HOME/Library/Caches/arbor-bench}`.

| Name | Commit | Languages |
|---|---|---|
| express | 43fca52d28a422c8be48fd489cbd4f2d6152bab6 | js |
| excalidraw | 02fbf77ded170d9405ca7c4b94f30c4652d8278a | ts, tsx |
| commerce | f7521d57d29f0eb3d23c1399cf9bb299d61fcd21 | ts, tsx |
| flask | 49943b5a94413a530761350f04e896f76e8d620e | py |
| full-stack-fastapi-template | a79cf1cd4c4b3884b24a9361844726736ae423fb | py, ts, tsx |
| jaffle-shop | 5beb145b00f5465ec759cfcdd9745e858818cf95 | dbt, sql |

## gotreesitter

The probe imports only the grammar packages `grammars/javascript`, `typescript`, `tsx` and `python`. It does not import the `grammars` registry. The registry adds 22 MB.

Parse speed with 8 workers (best of 5 passes). Each file was parsed two times and once in parallel. The tree hash was the same each time.

| Repo | Grammar | Files | Bytes | Files/s | MB/s | p50 | p95 | ERROR files |
|---|---|---|---|---|---|---|---|---|
| express | javascript | 142 | 564 KB | 23,690 | 94 | 143 us | 1.1 ms | 0 |
| excalidraw | javascript | 32 | 163 KB | 12,058 | 61 | 118 us | 1.9 ms | 0 |
| excalidraw | typescript | 456 | 5.8 MB | 12,963 | 166 | 281 us | 2.4 ms | 0 |
| excalidraw | tsx | 346 | 3.8 MB | 8,763 | 96 | 274 us | 3.3 ms | 0 |
| commerce | typescript | 20 | 31 KB | 19,621 | 31 | 41 us | 317 us | 0 |
| commerce | tsx | 45 | 76 KB | 59,867 | 102 | 92 us | 386 us | 0 |
| flask | python | 83 | 591 KB | 12,517 | 89 | 192 us | 1.5 ms | 0 |
| fastapi template | typescript | 39 | 133 KB | 25,066 | 85 | 202 us | 821 us | 0 |
| fastapi template | tsx | 70 | 185 KB | 36,632 | 97 | 163 us | 530 us | 0 |
| fastapi template | python | 43 | 91 KB | 27,740 | 59 | 117 us | 418 us | 0 |
| generated ts (2,000 files) | typescript | 2,000 | 1.8 MB | 76,031 | 70 | 82 us | 192 us | 0 |
| generated tsx (2,000 files) | tsx | 2,000 | 2.0 MB | 74,069 | 74 | 96 us | 187 us | 0 |
| generated js (2,000 files) | javascript | 2,000 | 1.6 MB | 87,822 | 71 | 78 us | 296 us | 0 |
| generated py (2,200 files) | python | 2,200 | 1.3 MB | 140,308 | 82 | 60 us | 100 us | 0 |

Other facts:

- Grammar load time is 7 to 22 ms for each grammar, one time for each process.
- Each parse makes about 10 allocations (about 2 to 27 KB) in steady state.
- The first scan of a process is up to 2 times slower than later scans (cold pools).

Scan time (`scanspike scan`, 8 workers, median of 5 runs):

| Target | Files | Full scan | Branch scan (20 files) |
|---|---|---|---|
| excalidraw (ts, tsx, js) | 834 | 78 ms | 18 ms |
| flask (py) | 83 | 7 ms | 7 ms |
| generated ts | 2,000 | 40 ms | |
| generated py | 2,200 | 31 ms | |
| arbor (Go + web) | 89 Go + 106 ts | 78 ms (7 ms for ts) | 3 ms |

Go criteria:

| Criterion | Limit | Measured | Pass |
|---|---|---|---|
| Files with ERROR nodes | less than 2 % | 0 % on 6 real repos and on the generated trees | yes |
| 1,000 files with 8 workers | less than 600 ms | 834 real files in 78 ms; 2,000 generated files in 40 ms | yes |
| Same tree two times | equal | equal, and equal in parallel | yes |
| Growth for 4 grammars | less than 30 MB | 2.1 MB (darwin), 2.2 MB (linux amd64) | yes |

Result: **Go**. The fallback (a small lexer) is not needed.

## polyglot

### Source of the library

| Build | darwin arm64 | linux arm64 | linux amd64 | gzip (darwin) |
|---|---|---|---|---|
| Upstream 0.14.5 release | 122 MB | 119 MB | 119 MB | 39 MB |
| Slim crate, opt-level `z` (all 8 dialects) | 5.6 MB | 6.4 MB | 9.3 MB | 3.2 MB |
| Slim crate, opt-level 3 | 17 MB | not built | not built | 5.5 MB |

The slim crate is `codemap/internal/spike/polyglot-lite/`. It pins `polyglot-sql =0.14.5` with `default-features = false`, the features `semantic`, `generate` and `stacker`, and 8 dialects. It exports the four symbols with the `polyglot_result_t` layout of upstream.

The output of the slim crate equals the output of the upstream library. `scanspike explain -raw` gave a byte-equal result for all 22 example queries, for opt-level `z` and 3.

Build time: about 12 min for each linux target in Docker (`rust:1.88`), and about 19 min for opt-level 3 on a busy machine. The slim build works at the first try. The one-hour fallback was not needed.

Speed on the 520 rendered models of the private project (3 runs, median, busy machine):

| Library | analyze p50 | analyze p95 | analyze for one pass | parse p50 / p95 | parse + decode p95 | Process RSS |
|---|---|---|---|---|---|---|
| Upstream | 1.5 ms | 57 ms | 5.6 s | 0.17 / 1.4 ms | 3.5 ms | 22 MB |
| Slim `z` | 2.0 ms | 69 ms | 6.9 s | 0.30 / 2.9 ms | 5.2 ms | 15 MB |
| Slim O3 | 1.7 ms | 62 ms | 6.5 s | 0.17 / 1.6 ms | 4.3 ms | 17 MB |

The three results are within the noise of a busy machine. Opt-level `z` is about 75 % slower on parse (p50 0.30 ms against 0.17 ms). Opt-level 3 matches the upstream library.

**Recommendation.** Ship the slim crate at opt-level 3 with 8 dialects. It is 17 MB (5.5 MB as gzip), against 39 MB as gzip for the upstream release. Opt-level `z` (3.2 MB as gzip) is a valid choice if the size matters more than the parse time. The release job must build the crate for 4 targets (darwin arm64 and amd64, linux arm64 and amd64). Pin the crate in `Cargo.lock`. The upstream release stays as the reference for tests.

### Loading

Arbor builds with `CGO_ENABLED=0`. The library loads through purego.

| Platform | Result |
|---|---|
| darwin arm64 | Loads. `polyglot_version` gives 0.14.5. Load time is 0.1 to 1.6 ms in the warm state. |
| linux arm64, debian:bookworm-slim | Loads, upstream and slim. |
| linux amd64, debian:bookworm-slim (emulated) | Loads, upstream. |
| alpine (musl) | Does not run. The Go binary is dynamic and wants glibc (`no such file or directory`). |

The first load after a download took 1.2 s. The cause is a cold file cache for the 122 MB file. The slim file does not have this cost. A whole `scanspike explain` process takes 10 ms in the warm state.

Risk: a purego binary on linux is no longer static. A musl image (alpine) needs a glibc layer or a build with musl.

### Facts of `analyze_query`

The corpus is 520 rendered dbt models of the private project (Snowflake dialect), plus 155 SQL strings of the cli repo (SQLite dialect).

| Source | Statements | Parse ok | Analyze ok | analyze p50 | analyze p95 |
|---|---|---|---|---|---|
| Private project, rendered | 520 | 512 (98.5 %) | 512 (98.5 %) | 1.5 ms | 57 ms |
| cli (Go SQL strings) | 155 | 135 (87 %) | 66 of 72 queries | 85 us | 196 us |

The unparsed cli strings are not SQL (fragments, placeholders such as `IN (?`). The 8 parse errors in the private project are syntax that polyglot does not accept (for example `:` semi-structured paths and some call forms). The probe lists them in its output. The analyze cost is about 4 to 8 us for each byte. The slowest model is 48 KB and takes 360 ms. The decoded AST of a model is 38 KB on average.

Mapping from the facts that arbor needs to the result of polyglot. All examples come from `scanspike explain`.

| Fact | Source | Example |
|---|---|---|
| Table read | `relations` (kind `table`) | `SELECT o.id FROM orders o JOIN customers c ON c.id = o.customer_id` gives `orders(table)`, `customers(table)` |
| CTE name | `relations` (kind `cte`) | `WITH x AS (SELECT id FROM t) SELECT x.id FROM x` gives `x(cte)` only. The base table `t` appears in `uses`, as `t.ID`. |
| Join with its columns | `uses` `join{...}[cols]` | `join{c.id = o.customer_id}[customers.id orders.customer_id]` |
| Join kind (inner, left, cross) | AST (`polyglot_parse`), not `analyze_query` | `CROSS JOIN` gives `kind=Cross`; `LEFT JOIN` gives `kind=Left` |
| Cross join with no condition | AST | `FROM a, b` has no join node. Count a comma join as a cross join in the scanner. |
| Filter on a column | `uses` `filter{expr}[cols]` | `filter{email = 'x'}[users.email]` |
| Function on a filtered column | `filter{...}` text | `filter{LOWER(email) = 'x' AND created_at > NOW() - INTERVAL '1 day'}[users.email users.created_at]` |
| Cast on a filtered column | `filter{...}` text | `filter{CAST(id AS TEXT) = '5' AND name LIKE '%x'}[users.id users.name]` |
| `SELECT *` | `stars` | `SELECT u.*, o.id` gives `{"index":0,"table":"u"}`; `SELECT *` gives `table: null` |
| Group, having, order, distinct | `uses` | `group{dept}[emp.dept]`, `having{COUNT(*) > 2}[]`, `order{name}[users.name]`, `distinct{name}[users.name]` |
| Window | `uses` | `window_partition{b}[t.b]`, `window_order{c}[t.c]` |
| Qualify (Snowflake) | `uses` | `qualify{ROW_NUMBER() OVER (...) = 1}[t.ID t.TS]` |
| Union | `setops` | `UNION ALL` gives `{"all":true,"branches":[...]}` |
| No filter (full scan) | `uses` is empty or has no `filter` | `SELECT id, name FROM big_table` gives `uses: null` |
| DDL and INSERT | not supported | `CREATE TABLE`, `CREATE INDEX`, `INSERT` give the error `analyze_query requires a SELECT or set operation query`. Use the AST. |

Notes:

- The name of the Postgres dialect is `postgresql`.
- On Snowflake, unquoted columns come back in upper case (`t.ID`). Compare names without case.
- `analyze_query` takes the options as JSON `{"dialect": "..."}`.

Go criteria:

| Criterion | Limit | Measured | Pass |
|---|---|---|---|
| Loads on darwin arm64 and linux amd64 with `CGO_ENABLED=0` | yes | yes (linux amd64 emulated, glibc only) | yes |
| Rendered dbt SQL that analyzes | 95 % or more | 98.5 % (512 of 520) | yes |
| p95 of the call | less than 5 ms | analyze 57 ms; parse + decode 3.5 ms | **no** for analyze, yes for parse |

Result: **Go, with conditions**. The speed limit fails for `analyze_query` on large models. The p50 is 1.5 ms. The slowest models (24 to 79 KB) take 200 to 370 ms. Run `analyze_query` for each model in the background and cache the result by the hash of the SQL. Use `polyglot_parse` for the join kind and the DDL. Fallback if the conditions do not hold: the verb and table text (`sqlFact`).

One more check is open. The spike did not measure parallel `analyze_query` calls. A separate run with 8 workers must show that the cost goes down in a linear way.

## gonja v2

The probe renders each model with the stubs `ref`, `source`, `config`, `var`, `env_var` (default only, no environment), `is_incremental`, `this`, `target`, `return` and a `dbt` namespace. It uses `execute = false`. It never connects to a database.

How the render works:

- It puts the closure of the called macros in front of the model text. gonja does not see the sibling macros of an import.
- It prefixes the package macros with `<package>__`. This avoids name clashes (for example `elementary` and `dbt_utils`).
- It rewrites `adapter.dispatch('x', 'pkg')(` to `default__x(`, `pkg.x(` to `pkg__x(`, `config.get(` to a function, and `dbt.x(` to `dbtcore('x', ...)`.
- A model that needs a database (`run_query`, `adapter`, `statement`) is a static or render-time "needs DB" result.

Results on the private project (575 models):

| Item | Without packages | With packages |
|---|---|---|
| Models that render | 459 (79.8 %) | 520 (90.4 %) |
| Macro files that load | 77 of 78 | 1,370 of 1,467 |
| Static "needs DB" | 50 | 50 |
| "Needs DB" found at render | 30 | 34 |
| Render p50 / p95 per model | 0.21 / 1.9 ms | 0.26 / 2.2 ms |
| Macro load (one time) | not split out (whole probe 0.6 s) | 3.1 s |
| Edges equal to `depends_on` (manifest) | 455 of 456 | 516 of 517 (99.8 %) |
| `ref` edges / `source` edges found | 1,001 / 269 | 1,221 / 288 |

The 55 models that do not render, by cause:

| Cause | Models |
|---|---|
| Needs a database (`run_query`, `adapter`, `statement`) | 34 |
| Macro called with the wrong count of arguments (keyword arguments of gonja) | 9 |
| Invalid call of a function inside `set` (gonja syntax) | 5 |
| A macro value that is not callable after the rewrite (a macro of the private project) | 4 |
| Other (struct index, `undefined` config) | 3 |

The one edge difference is a model that gets its refs from a `run_query` loop, so the render finds none.

gonja gaps that the probe worked around: a trailing comma in a call, `{% materialization %}`, `{% test %}`, block `set`, slices, macro keyword arguments, and attributes of a function. 97 of 1,467 macro files do not parse (`not_null_proportion`, `surrogate_key`, `unpivot`, and some `elementary` macros).

Go criteria:

| Criterion | Limit | Measured | Pass |
|---|---|---|---|
| Models that render, with packages | 90 % or more | 90.4 % | yes (barely) |
| Edges equal to `depends_on` | 98 % or more | 99.8 % | yes |
| Time for each model | less than 2 ms | p50 0.26 ms, p95 2.2 ms | yes at p50; p95 is above the limit |

Result: **Go, with conditions**. The margin on the render share is 0.4 points. Do not build on a higher number. Cache the macro closure. Keep the regex fallback for the models that do not render.

## Binary size

Growth of a `CGO_ENABLED=0` binary over an empty main (2.7 MB):

| Part | darwin arm64 | linux amd64 |
|---|---|---|
| gotreesitter, 4 grammars | +2.1 MB | +2.2 MB |
| gotreesitter registry (all 206 grammars) | +22.3 MB | +22.3 MB |
| purego | +0.2 MB | +0.2 MB |
| gonja v2 | +4.4 MB | +4.7 MB |
| All three (4 grammars) | +6.9 MB | +7.2 MB |

The installed `arbor` is about 15 MB. The new parts make it about 22 MB. The polyglot library is a separate file (3 to 17 MB for the slim crate).

## Scan times and targets

Targets from the plan: a cold full scan of 1,000 files in less than 1 s, and a branch scan of about 20 changed files in less than 150 ms.

| Scan | Measured | Machine | Meets the target |
|---|---|---|---|
| Go, generated 200 files (`BenchmarkBuildFull`) | 8.0 ms (25,000 files/s) | M4 | yes |
| Go, generated 1,000 files | 41 ms (24,300 files/s) | M4 | yes |
| Go, overlay of 20 changed files on 1,000 (`BenchmarkOverlay`) | 8.7 ms | M4 | yes |
| Go, `Store.Worktree` with 20 changed files (`BenchmarkStoreWorktree`) | 176 ms | M4 | no, it is the baseline |
| Go, cli repo (593 real files) | 620 ms (about 950 files/s) | M1 Max | yes, but real files are 25 times slower than the generated ones |
| TS, TSX, JS, Python, 834 real files | 78 ms | M1 Max | yes |
| TS, TSX, JS, Python, branch of 20 files | 18 ms | M1 Max | yes |
| SQL, 2,000 generated files (parse only) | 134 ms | M1 Max | yes |
| dbt, 575 models, one pass, cold | about 8.5 s (macro load 3.1 s, render 0.3 s, analyze 5.6 s) | M1 Max | **no** |
| dbt, 575 models, parse and decode in place of analyze | about 3.9 s | M1 Max | no |
| dbt, branch of 20 models | 3.1 s (macro load) | M1 Max | **no** |

The `scanspike scan` time for dbt (17 s) includes 3 measured rounds of the SQL step. It is not one pass. The one-pass value above is the sum of the parts.

The `go` phase of a branch scan in `scanspike` runs a full build of the folder. Use `BenchmarkOverlay` for the Go branch cost.

Confirmed and new targets:

| Target | Plan | Result |
|---|---|---|
| Cold full scan, 1,000 files (Go, JS, TS, TSX, Python, plain SQL) | less than 1 s | Confirmed. |
| Branch scan, 20 changed files (same languages) | less than 150 ms | Confirmed. |
| dbt cold full scan | none | New: less than 5 s with parse and decode, less than 10 s with `analyze_query` in the background. |
| dbt branch scan, 20 models | less than 150 ms | New: less than 500 ms with a warm macro cache. Without the cache, the target cannot hold. |

## Surprises and risks

- The generated Python corpus had a bug in its import lines (`%!d(BADINDEX)`). 91 % of the files had ERROR nodes. The fix is in the commit "Fix the import lines of the JS, TS and Python corpus". The result of the real repos was never wrong.
- The first version of the probe counted only statements that start with `select`. Models that start with a comment were skipped. It showed 84 % in place of 98.5 %. The probe now skips leading comments.
- The upstream library is 122 MB. Do not ship it. The slim crate gives the same output at 5 to 14 % of the size.
- A purego binary on linux needs glibc. It does not run on alpine.
- `analyze_query` cost grows with the size of the SQL. A few large models take most of the time (the 5 slowest take 1.4 s of 5.6 s).
- The macro load (3 s) is the main cost of dbt. It depends only on the macro files. Cache it by file hash.
- Tables from `analyze_query` list a CTE as a relation. The base tables of a CTE show only in `uses`. The scanner must join the two.
- gonja is a young engine. A dbt update can break the rewrites. Keep the render share as a test on a pinned project (jaffle-shop in CI, the private project by hand).
- The times come from a busy machine. Run the same commands on a quiet machine before you set a hard limit in CI.

## How to run it again

```bash
scripts/bench-repos.sh                                   # clone the pinned repos
go -C codemap test -run '^$' -bench . -benchtime 3x -count 7 .
ARBOR_BENCH_REPOS=$HOME/Library/Caches/arbor-bench go -C codemap test -run '^$' -bench BuildFull .

cd codemap/internal/spike                                # throwaway module, own go.mod
CGO_ENABLED=0 go build -o scanspike ./cmd/scanspike
./scanspike ts <dir>...                                  # gotreesitter
./scanspike sql -lib <polyglot lib> <go dir>...          # SQL strings of Go code
./scanspike explain -lib <polyglot lib>                  # the facts of analyze_query
./scanspike dbt -lib <polyglot lib> -manifest <manifest.json> <project>
./scanspike scan -lib <polyglot lib> <dir>...            # full and branch scan
./scanspike corpus -lang ts -files 2000 <dir>            # generated corpus
```

The slim crate builds with `cargo build --release` in `codemap/internal/spike/polyglot-lite`. Set `CARGO_TARGET_DIR` to a cache folder. Set `CARGO_PROFILE_RELEASE_OPT_LEVEL=3` for opt-level 3.
