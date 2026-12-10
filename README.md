# Arbor

Arbor is a local code viewer for git worktrees. It shows files and diffs with strong syntax highlighting, keeps review notes that become a prompt for an agent, does light edits, cleans up old worktrees, and shows a code map of each repo.

Arbor is one binary. `arbor` serves the UI on `http://127.0.0.1:7691`. Each operation of the UI is also a CLI command.

Status: early development. There is no release yet.

## Develop

```bash
mise trust && mise install
cd web && npm ci && npm run build && cd ..
go build ./cmd/arbor
scripts/lint.sh
```

Read `CLAUDE.md` for the code rules.

## License

MIT
