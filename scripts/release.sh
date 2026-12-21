#!/usr/bin/env bash
# Release Arbor vX.Y.Z: build the UI, commit web/dist on a detached HEAD, tag it and push only the tag.
# main never holds the built files. A module download of the tag has the UI.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
detached=0

err() {
  echo "$*" >&2
  exit 1
}

back() {
  if [[ $detached == 1 ]]; then
    git -C "$root" checkout --quiet main 2>/dev/null || true
  fi
}
trap back EXIT

version=${1:-}
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || err "Give a version like v0.3.0."
git -C "$root" rev-parse --is-inside-work-tree >/dev/null 2>&1 || err "Run this script inside the Arbor git repository."
if [[ -n $(git -C "$root" status --porcelain) ]]; then
  err "The tree is dirty. Commit or remove the changes first."
fi
branch=$(git -C "$root" symbolic-ref --quiet --short HEAD || true)
[[ $branch == main ]] || err "Check out main first. The current branch is ${branch:-detached HEAD}."
if git -C "$root" rev-parse --quiet --verify "refs/tags/$version" >/dev/null; then
  err "The tag $version exists."
fi

(cd "$root/web" && npm ci && npm run build)

git -C "$root" checkout --quiet --detach HEAD
detached=1
git -C "$root" add -f web/dist
git -C "$root" commit --quiet -m "Release $version"
git -C "$root" tag "$version"
git -C "$root" push origin "refs/tags/$version"
git -C "$root" checkout --quiet main
detached=0
