#!/usr/bin/env bash
# Check the dbt front end on a dbt project of this machine. It prints counts only: no name and no path.
#   scripts/dbt-check.sh DIR
set -euo pipefail

if [[ $# -ne 1 ]]; then
  echo "usage: $0 DIR" >&2
  exit 2
fi
root=$(cd "$(dirname "$0")/.." && pwd)
dir=$(cd "$1" && pwd)
ARBOR_DBT_CHECK=$dir CGO_ENABLED=0 go -C "$root/codemap" test ./dbt -run '^TestDbtCheckLocal$' -v -count 1
