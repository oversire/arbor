#!/usr/bin/env bash
# Compare the codemap benchmarks of two commits. Usage: scripts/bench-compare.sh BASE HEAD
# It runs the benchmarks of BASE and then of HEAD, ten times, in two detached worktrees.
# It fails when the geomean of sec/op is more than 10 % slower and at least one benchmark is slower with p < 0.05.
set -euo pipefail
usage() {
  echo "usage: scripts/bench-compare.sh BASE HEAD" >&2
  exit 2
}
[[ $# -eq 2 ]] || usage
root=$(cd "$(dirname "$0")/.." && pwd)
base=$(git -C "$root" rev-parse --verify --quiet "$1^{commit}") || usage
head=$(git -C "$root" rev-parse --verify --quiet "$2^{commit}") || usage
benchstat=(go run golang.org/x/perf/cmd/benchstat@v0.0.0-20261209194708-331cfee220ce)
work=$(mktemp -d)
cleanup() {
  for tree in base head; do
    git -C "$root" worktree remove --force "$work/$tree" >/dev/null 2>&1 || true
  done
  rm -rf "$work"
}
trap cleanup EXIT
git -C "$root" worktree add --quiet --detach "$work/base" "$base"
git -C "$root" worktree add --quiet --detach "$work/head" "$head"
# The worktrees get the SQL library of this checkout (gitignored), when both have its folder.
for lib in "$root"/codemap/polyglot/lib/*/polyglot.gz; do
  [[ -f $lib ]] || continue
  rel=${lib#"$root"/}
  for tree in base head; do
    if [[ -d $work/$tree/$(dirname "$rel") ]]; then
      cp "$lib" "${lib%.gz}.sha256" "$work/$tree/$(dirname "$rel")/"
    fi
  done
done
if [[ ! -f $work/base/codemap/bench_test.go ]]; then
  echo "no benchmarks at base"
  exit 0
fi
export CGO_ENABLED=0
unset ARBOR_BENCH_REPOS ARBOR_BENCH_LOCAL
for round in $(seq 10); do
  echo "round $round of 10" >&2
  for tree in base head; do
    go -C "$work/$tree/codemap" test -run '^$' -bench . -benchmem -count 1 ./... >>"$work/$tree.txt"
  done
done
cd "$work"
"${benchstat[@]}" base.txt head.txt
# A CSV table starts with the header ",<unit>,CI,<unit>,CI,vs base,P". A row is name,base,CI,head,CI,change,P.
verdict=$("${benchstat[@]}" -format csv base.txt head.txt 2>/dev/null | awk -F, '
  $0 == "" { unit = ""; next }
  $1 == "" && $3 == "CI" { unit = $2; next }
  unit != "sec/op" { next }
  $1 == "geomean" { g = $6; sub(/%$/, "", g); if (g + 0 > 10) geo = 1; next }
  $6 ~ /^\+/ { split($7, p, /[= ]/); if (p[2] + 0 < 0.05) slow = 1 }
  END { print (geo && slow) ? "slower" : "ok" }
')
if [[ $verdict == slower ]]; then
  echo "FAIL: the geomean of sec/op is more than 10 % slower at HEAD." >&2
  exit 1
fi
echo "ok: no geomean of sec/op is more than 10 % slower at HEAD."
