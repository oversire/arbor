#!/usr/bin/env bash
# Clone the pinned repos of codemap/testdata/bench-repos.txt for the benchmarks.
# The target is $ARBOR_BENCH_REPOS, else ~/Library/Caches/arbor-bench. It writes nothing in arbor.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
dest=${ARBOR_BENCH_REPOS:-$HOME/Library/Caches/arbor-bench}
mkdir -p "$dest"
while read -r name url sha _; do
  case $name in '' | '#'*) continue ;; esac
  dir=$dest/$name
  if [[ ! -d $dir/.git ]]; then
    git clone --quiet --filter=blob:none --no-checkout "$url" "$dir"
  fi
  if [[ $(git -C "$dir" rev-parse HEAD 2>/dev/null || true) != "$sha" ]]; then
    git -C "$dir" fetch --quiet origin "$sha" 2>/dev/null || true
  fi
  git -C "$dir" checkout --quiet --detach "$sha"
  echo "$name $sha"
done <"$root/codemap/testdata/bench-repos.txt"
