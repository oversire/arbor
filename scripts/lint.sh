#!/usr/bin/env bash
# Lint each Go module and the web UI. Pass --new to lint only the code that is new against main.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
args=()
if [[ ${1:-} == --new ]]; then
  args=(--new-from-merge-base=main)
fi
# The spike module is throwaway measurement code. Do not lint it.
while IFS= read -r mod; do
  dir=$(dirname "$mod")
  echo "golangci-lint: ${dir#"$root"/}"
  (cd "$dir" && golangci-lint run ${args[@]+"${args[@]}"} ./...)
done < <(find "$root" -name go.mod -not -path '*/node_modules/*' -not -path '*/testdata/*' -not -path '*/internal/spike/*' | sort)
echo "web: biome and tsc"
(cd "$root/web" && npm run -s lint)
