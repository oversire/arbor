#!/usr/bin/env bash
# Build, place and check the polyglot SQL library that codemap/polyglot embeds.
#   scripts/polyglot.sh build GOOS/GOARCH    build the crate and write lib/<goos>_<goarch>/polyglot.gz and .sha256
#   scripts/polyglot.sh place DIR            copy DIR/polyglot-<goos>_<goarch>/* to lib/<goos>_<goarch>/
#   scripts/polyglot.sh check                fail when one of the 4 libraries is missing or has a wrong sha256
#   scripts/polyglot.sh glibc GOOS/GOARCH    print the highest GLIBC symbol version; fail above 2.35
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
crate=$root/codemap/polyglot/lite
libs=$root/codemap/polyglot/lib
platforms=(darwin_amd64 darwin_arm64 linux_amd64 linux_arm64)
glibc_max=2.35
tmp=
trap 'if [[ -n $tmp ]]; then rm -f "$tmp"; fi' EXIT

usage() {
  echo "usage: $0 build GOOS/GOARCH | place DIR | check | glibc GOOS/GOARCH" >&2
  exit 2
}

sha256() {
  if command -v sha256sum >/dev/null; then sha256sum "$1" | awk '{print $1}'
  else shasum -a 256 "$1" | awk '{print $1}'; fi
}

# target GOOS/GOARCH prints the Rust target.
target() {
  case $1 in
    darwin/arm64) echo aarch64-apple-darwin ;;
    darwin/amd64) echo x86_64-apple-darwin ;;
    linux/amd64) echo x86_64-unknown-linux-gnu ;;
    linux/arm64) echo aarch64-unknown-linux-gnu ;;
    *) echo "unsupported platform \"$1\"" >&2; exit 2 ;;
  esac
}

build() {
  local platform=$1 rust_target ext out lib
  rust_target=$(target "$platform")
  case $platform in darwin/*) ext=dylib ;; *) ext=so ;; esac
  out=$libs/${platform/\//_}
  export CARGO_TARGET_DIR=${CARGO_TARGET_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/arbor-cargo}
  # rustup reads rust-toolchain.toml only in the folder of the crate.
  (cd "$crate" && cargo build --release --locked --target "$rust_target")
  lib=$CARGO_TARGET_DIR/$rust_target/release/libpolyglot_lite.$ext
  mkdir -p "$out"
  gzip -9 -n -c "$lib" >"$out/polyglot.gz"
  sha256 "$lib" >"$out/polyglot.sha256"
  echo "wrote $out/polyglot.gz ($(wc -c <"$out/polyglot.gz" | tr -d ' ') bytes)"
}

place() {
  local src=$1 p
  for p in "${platforms[@]}"; do
    if [[ -d $src/polyglot-$p ]]; then
      mkdir -p "$libs/$p"
      cp "$src/polyglot-$p"/* "$libs/$p/"
    fi
  done
}

check() {
  local p dir want got fails=0
  tmp=$(mktemp)
  for p in "${platforms[@]}"; do
    dir=$libs/$p
    if [[ ! -f $dir/polyglot.gz || ! -f $dir/polyglot.sha256 ]]; then
      echo "FAIL $p: polyglot.gz or polyglot.sha256 is missing" >&2
      fails=$((fails + 1))
      continue
    fi
    gzip -dc "$dir/polyglot.gz" >"$tmp"
    want=$(tr -d '[:space:]' <"$dir/polyglot.sha256")
    got=$(sha256 "$tmp")
    if [[ $want != "$got" ]]; then
      echo "FAIL $p: sha256 is $got, want $want" >&2
      fails=$((fails + 1))
    else
      echo "ok $p"
    fi
  done
  [[ $fails -eq 0 ]]
}

glibc() {
  local platform=$1 gz top
  target "$platform" >/dev/null
  [[ $platform == linux/* ]] || { echo "glibc applies only to linux, got \"$platform\"" >&2; exit 2; }
  gz=$libs/${platform/\//_}/polyglot.gz
  [[ -f $gz ]] || { echo "FAIL: $gz is missing" >&2; exit 1; }
  tmp=$(mktemp)
  gzip -dc "$gz" >"$tmp"
  top=$(objdump -T "$tmp" | { grep -o 'GLIBC_[0-9][0-9.]*' || true; } | sed 's/GLIBC_//' | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1)
  echo "highest GLIBC symbol version: ${top:-none}"
  if [[ -n $top && $(printf '%s\n%s\n' "$top" "$glibc_max" | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1) != "$glibc_max" ]]; then
    echo "FAIL: the library needs GLIBC_$top, above $glibc_max" >&2
    exit 1
  fi
}

[[ $# -ge 1 ]] || usage
cmd=$1
shift
case $cmd in
  build) [[ $# -eq 1 ]] || usage; build "$1" ;;
  place) [[ $# -eq 1 ]] || usage; place "$1" ;;
  check) [[ $# -eq 0 ]] || usage; check ;;
  glibc) [[ $# -eq 1 ]] || usage; glibc "$1" ;;
  *) usage ;;
esac
