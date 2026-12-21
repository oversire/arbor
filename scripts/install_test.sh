#!/usr/bin/env bash
# Test install.sh against a fake release on a local HTTP server. It needs no network.
#   scripts/install_test.sh              the fake release
#   scripts/install_test.sh --dist DIR   the real archives of "goreleaser release --snapshot"
# All files go to a temp dir. The test never touches the real HOME or ~/.local/bin.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
install_sh=$root/install.sh
work=$(mktemp -d)
server_pids=()
cleanup() {
  for pid in ${server_pids[@]+"${server_pids[@]}"}; do
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  done
  chmod -R u+rwx "$work" 2>/dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT

dist=
if [[ ${1:-} == --dist ]]; then
  dist=${2:?--dist needs a folder}
  dist=$(cd "$dist" && pwd)
elif [[ $# -gt 0 ]]; then
  echo "usage: $0 [--dist DIR]" >&2
  exit 2
fi
unset ARBOR_VERSION ARBOR_INSTALL_DIR ARBOR_BASE_URL

sh_bin=$(command -v sh)
shells=("$sh_bin")
if dash_bin=$(command -v dash); then shells+=("$dash_bin"); fi

host_os=$(uname -s | tr '[:upper:]' '[:lower:]')
case $(uname -m) in
  x86_64 | amd64) host_cpu=amd64 ;;
  *) host_cpu=arm64 ;;
esac
if [[ $host_os == darwin && $host_cpu == amd64 && $(sysctl -n sysctl.proc_translated 2>/dev/null || true) == 1 ]]; then
  host_cpu=arm64
fi

sha256() {
  if command -v sha256sum >/dev/null; then sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null; then shasum -a 256 "$1" | awk '{print $1}'
  else openssl dgst -sha256 "$1" | awk '{print $NF}'; fi
}

# make_release ROOT VERSION [bad]: one fake release with the goreleaser file names.
make_release() {
  local dir=$1/releases/download/v$2 asset=arbor_$2_${host_os}_${host_cpu}.tar.gz stage hash
  stage=$(mktemp -d "$work/stage.XXXXXX")
  mkdir -p "$dir"
  printf '#!/bin/sh\necho %s\n' "$2" >"$stage/arbor"
  chmod 755 "$stage/arbor"
  echo "MIT" >"$stage/LICENSE"
  tar -czf "$dir/$asset" -C "$stage" arbor LICENSE
  hash=$(sha256 "$dir/$asset")
  if [[ ${3:-} == bad ]]; then hash=$(printf '0%.0s' {1..64}); fi
  printf '%s  %s\n' "$hash" "$asset" >"$dir/checksums.txt"
}

# make_hub_release ROOT VERSION: a fake release whose binary reports a running hub and records server restart.
make_hub_release() {
  local dir=$1/releases/download/v$2 asset=arbor_$2_${host_os}_${host_cpu}.tar.gz stage hash
  stage=$(mktemp -d "$work/stage.XXXXXX")
  mkdir -p "$dir"
  cat >"$stage/arbor" <<EOF
#!/bin/sh
if [ "\$1" = version ]; then echo $2; exit 0; fi
if [ "\$1" = server ] && [ "\$2" = status ] && [ "\$3" = --json ]; then echo '{"running": true}'; exit 0; fi
if [ "\$1" = server ] && [ "\$2" = restart ]; then
  if [ -n "\${ARBOR_TEST_RECORD:-}" ]; then echo "server restart" >>"\$ARBOR_TEST_RECORD"; fi
  exit 0
fi
echo $2
EOF
  chmod 755 "$stage/arbor"
  echo "MIT" >"$stage/LICENSE"
  tar -czf "$dir/$asset" -C "$stage" arbor LICENSE
  hash=$(sha256 "$dir/$asset")
  printf '%s  %s\n' "$hash" "$asset" >"$dir/checksums.txt"
}

# make_owner_release ROOT VERSION: a fake release whose binary reports a hub of another owner and records server restart.
make_owner_release() {
  local dir=$1/releases/download/v$2 asset=arbor_$2_${host_os}_${host_cpu}.tar.gz stage hash
  stage=$(mktemp -d "$work/stage.XXXXXX")
  mkdir -p "$dir"
  cat >"$stage/arbor" <<EOF
#!/bin/sh
if [ "\$1" = version ]; then echo $2; exit 0; fi
if [ "\$1" = server ] && [ "\$2" = status ] && [ "\$3" = --json ]; then echo '{"running": true, "owner": "oversire"}'; exit 0; fi
if [ "\$1" = server ] && [ "\$2" = restart ]; then
  if [ -n "\${ARBOR_TEST_RECORD:-}" ]; then echo "server restart" >>"\$ARBOR_TEST_RECORD"; fi
  exit 0
fi
echo $2
EOF
  chmod 755 "$stage/arbor"
  echo "MIT" >"$stage/LICENSE"
  tar -czf "$dir/$asset" -C "$stage" arbor LICENSE
  hash=$(sha256 "$dir/$asset")
  printf '%s  %s\n' "$hash" "$asset" >"$dir/checksums.txt"
}

cat >"$work/server.py" <<'EOF'
import http.server, sys

root, port_file, latest = sys.argv[1], sys.argv[2], sys.argv[3]

class Handler(http.server.SimpleHTTPRequestHandler):
    def __init__(self, *a, **k):
        super().__init__(*a, directory=root, **k)

    def log_message(self, *a):
        pass

    def route(self, head):
        if self.path == "/releases/latest":
            self.send_response(302)
            self.send_header("Location", latest)
            self.send_header("Content-Length", "0")
            self.end_headers()
        elif self.path.startswith("/releases/tag/") or self.path == "/releases":
            self.send_response(200)
            self.send_header("Content-Length", "0")
            self.end_headers()
        elif head:
            super().do_HEAD()
        else:
            super().do_GET()

    def do_GET(self):
        self.route(False)

    def do_HEAD(self):
        self.route(True)

srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
open(port_file, "w").write(str(srv.server_address[1]))
srv.serve_forever()
EOF

# start_server ROOT LATEST_PATH sets $url to the releases URL.
start_server() {
  local port_file
  port_file=$(mktemp "$work/port.XXXXXX")
  rm -f "$port_file"
  python3 -I "$work/server.py" "$1" "$port_file" "$2" 2>"$port_file.log" &
  server_pids+=("$!")
  # The first start of python3 on a new CI machine can take many seconds.
  for _ in $(seq 300); do
    [[ -s $port_file ]] && break
    sleep 0.1
  done
  [[ -s $port_file ]] || { echo "FAIL server: no port after 30 s" >&2; cat "$port_file.log" >&2; exit 1; }
  url=http://127.0.0.1:$(cat "$port_file")/releases
}

fails=0
ok() { echo "ok $1"; }
bad() { echo "FAIL $1: $2"; fails=$((fails + 1)); }

n=0
home=
bin=
# new_case makes a fresh fake HOME and install dir.
new_case() {
  n=$((n + 1))
  home=$work/case-$n
  bin=$home/bin
  mkdir -p "$home"
}

out=
code=0
# inst SHELL [VAR=value...] [-- ARG...] runs install.sh and sets $out and $code.
inst() {
  local shell_bin=$1 envs=() args=()
  shift
  while [[ $# -gt 0 && $1 != -- ]]; do envs+=("$1"); shift; done
  [[ ${1:-} == -- ]] && shift
  args=("$@")
  out=$(env HOME="$home" PATH="$PATH" SHELL=/bin/zsh ARBOR_BASE_URL="$url" ARBOR_INSTALL_DIR="$bin" \
    ${envs[@]+"${envs[@]}"} "$shell_bin" "$install_sh" ${args[@]+"${args[@]}"} 2>&1) && code=0 || code=$?
}

# expect NAME CODE [TEXT]: check the exit code and, when given, a text in the output.
expect() {
  if [[ $code -ne $2 ]]; then bad "$1" "exit $code, want $2: $out"; return 1; fi
  if [[ -n ${3:-} && $out != *"$3"* ]]; then bad "$1" "output has no \"$3\": $out"; return 1; fi
}

# version_is NAME WANT checks what the installed binary prints.
version_is() {
  local got
  got=$("$bin/arbor" version 2>&1 || true)
  if [[ $got != "$2" ]]; then bad "$1" "installed version \"$got\", want \"$2\""; return 1; fi
}

run_fake() {
  local sh_bin=$1 tag
  tag="[$(basename "$sh_bin")]"

  new_case; inst "$sh_bin"
  expect "latest$tag" 0 && version_is "latest$tag" 0.0.2 && ok "latest$tag"

  new_case; inst "$sh_bin" ARBOR_VERSION=0.0.1
  if expect "pinned$tag" 0 && version_is "pinned$tag" 0.0.1; then
    inst "$sh_bin" ARBOR_VERSION=v0.0.1
    expect "pinned$tag" 0 && version_is "pinned$tag" 0.0.1 && ok "pinned$tag"
  fi

  new_case; inst "$sh_bin" ARBOR_VERSION=0.0.1
  inst "$sh_bin"
  if expect "upgrade$tag" 0 && version_is "upgrade$tag" 0.0.2; then
    if compgen -G "$bin/.arbor.tmp.*" >/dev/null; then bad "upgrade$tag" "temp file stays"; else ok "upgrade$tag"; fi
  fi

  new_case; inst "$sh_bin" ARBOR_VERSION=0.0.1
  inst "$sh_bin" ARBOR_VERSION=0.0.3
  if expect "bad-checksum$tag" 1 "checksum mismatch" && version_is "bad-checksum$tag" 0.0.1; then ok "bad-checksum$tag"; fi

  new_case
  local record="$work/restart-record$tag"
  inst "$sh_bin" ARBOR_VERSION=0.0.4 ARBOR_TEST_RECORD="$record"
  if expect "restart-hub$tag" 0 && version_is "restart-hub$tag" 0.0.4; then
    if [[ $(grep -c "server restart" "$record" 2>/dev/null || true) -eq 1 ]]; then
      ok "restart-hub$tag"
    else
      bad "restart-hub$tag" "restart calls: $(cat "$record" 2>/dev/null || true)"
    fi
  fi

  new_case; inst "$sh_bin" ARBOR_VERSION=9.9.9
  expect "missing-asset$tag" 1 "download failed" && ok "missing-asset$tag"

  new_case; inst "$sh_bin" ARBOR_VERSION=latest
  expect "bad-version$tag" 1 "is not a version" && ok "bad-version$tag"

  new_case
  local saved=$url
  url=$none_url; inst "$sh_bin"; url=$saved
  expect "no-release$tag" 1 "cannot find the latest release" && ok "no-release$tag"

  new_case; mkdir -p "$home/fake"
  # shellcheck disable=SC2016 # the fake script expands $1 and $@ when it runs
  printf '#!/bin/sh\nif [ "$1" = -s ]; then echo FreeBSD; else exec "%s" "$@"; fi\n' "$(command -v uname)" >"$home/fake/uname"
  chmod 755 "$home/fake/uname"
  inst "$sh_bin" PATH="$home/fake:$PATH"
  expect "unsupported-os$tag" 1 "unsupported OS" && ok "unsupported-os$tag"

  new_case; mkdir -p "$home/fake"
  # shellcheck disable=SC2016 # the fake script expands $1 and $@ when it runs
  printf '#!/bin/sh\nif [ "$1" = -m ]; then echo i686; else exec "%s" "$@"; fi\n' "$(command -v uname)" >"$home/fake/uname"
  chmod 755 "$home/fake/uname"
  inst "$sh_bin" PATH="$home/fake:$PATH"
  expect "unsupported-cpu$tag" 1 "unsupported CPU" && ok "unsupported-cpu$tag"

  new_case; mkdir -p "$home/fake"
  # shellcheck disable=SC2016 # the fake script expands $1 and $@ when it runs
  printf '#!/bin/sh\nif [ "$1" = -s ]; then echo Linux; else exec "%s" "$@"; fi\n' "$(command -v uname)" >"$home/fake/uname"
  printf '#!/bin/sh\necho "musl libc (x86_64)" >&2\nexit 1\n' >"$home/fake/ldd"
  chmod 755 "$home/fake/uname" "$home/fake/ldd"
  inst "$sh_bin" PATH="$home/fake:$PATH"
  if expect "musl$tag" 1 "arbor needs glibc"; then
    if [[ -e $bin/arbor ]]; then bad "musl$tag" "arbor was installed"; else ok "musl$tag"; fi
  fi

  new_case; mkdir -p "$home/fake"
  printf '#!/bin/sh\necho "ldd (GNU libc) 2.36"\n' >"$home/fake/ldd"
  chmod 755 "$home/fake/ldd"
  inst "$sh_bin" PATH="$home/fake:$PATH"
  expect "glibc-ldd$tag" 0 && version_is "glibc-ldd$tag" 0.0.2 && ok "glibc-ldd$tag"

  if [[ $(id -u) -eq 0 ]]; then
    echo "skip not-writable$tag: runs as root"
  else
    new_case; mkdir -p "$bin"; chmod 555 "$bin"
    inst "$sh_bin"
    expect "not-writable$tag" 1 "cannot write to" && ok "not-writable$tag"
    chmod 755 "$bin"
  fi

  new_case; inst "$sh_bin"
  local hint="is not in your PATH"
  if [[ $out != *"$hint"* ]]; then
    bad "path-hint$tag" "no hint when the dir is not in PATH: $out"
  else
    inst "$sh_bin" PATH="$bin:$PATH"
    if [[ $out == *"$hint"* ]]; then bad "path-hint$tag" "hint shows when the dir is in PATH: $out"; else ok "path-hint$tag"; fi
  fi

  new_case; inst "$sh_bin" -- --foo
  expect "args$tag" 1 "takes no arguments" && ok "args$tag"

  new_case; inst "$sh_bin" ARBOR_INSTALL_DIR=
  if expect "default-dir$tag" 0; then
    if [[ -x $home/.local/bin/arbor ]]; then ok "default-dir$tag"; else bad "default-dir$tag" "no binary in \$HOME/.local/bin"; fi
  fi

  new_case
  local owner_record="$work/owner-record$tag"
  inst "$sh_bin" ARBOR_VERSION=0.0.5 ARBOR_TEST_RECORD="$owner_record"
  if expect "owner-other$tag" 0 "The hub belongs to oversire. Arbor does not restart it."; then
    if [[ -e $owner_record ]] && grep -q "server restart" "$owner_record"; then
      bad "owner-other$tag" "the install called server restart"
    else
      ok "owner-other$tag"
    fi
  fi

  run_wget "$sh_bin" "$tag"
}

# run_wget: a PATH with wget and the needed tools, but no curl.
run_wget() {
  local sh_bin=$1 tag=$2 tool path
  if ! command -v wget >/dev/null; then echo "skip wget$tag: wget is missing"; return; fi
  new_case; mkdir -p "$home/tools"
  for tool in uname tar gzip mktemp chmod mkdir mv cp rm awk grep tr id wget sysctl sha256sum shasum openssl; do
    if path=$(command -v "$tool"); then ln -s "$path" "$home/tools/$tool"; fi
  done
  inst "$sh_bin" PATH="$home/tools"
  expect "wget$tag" 0 && version_is "wget$tag" 0.0.2 && ok "wget$tag"
}

run_dist() {
  local sh_bin=$1 tag asset version
  tag="[$(basename "$sh_bin")]"
  asset=
  for f in "$dist"/arbor_*_"${host_os}"_"${host_cpu}".tar.gz; do
    [[ -f $f ]] && asset=$(basename "$f")
  done
  [[ -n $asset ]] || { bad "dist$tag" "no archive for ${host_os}/${host_cpu} in $dist"; return; }
  version=${asset#arbor_}
  version=${version%_"${host_os}"_"${host_cpu}".tar.gz}

  new_case; inst "$sh_bin"
  expect "latest-free$tag" 0 && version_is "latest-free$tag" "$version" && ok "latest-free$tag"

  new_case; inst "$sh_bin" ARBOR_VERSION="$version"
  expect "real-binary$tag" 0 && version_is "real-binary$tag" "$version" && ok "real-binary$tag"
}

if [[ -n $dist ]]; then
  version_dir=
  for f in "$dist"/arbor_*.tar.gz; do
    v=$(basename "$f"); v=${v#arbor_}; v=${v%%_*}
    version_dir=$work/dist-root/releases/download/v$v
    mkdir -p "$version_dir"
    cp "$f" "$version_dir/"
    latest_tag=v$v
  done
  [[ -n $version_dir ]] || { echo "FAIL dist: no arbor_*.tar.gz in $dist" >&2; exit 1; }
  cp "$dist/checksums.txt" "$version_dir/"
  start_server "$work/dist-root" "/releases/tag/$latest_tag"
  for s in "${shells[@]}"; do run_dist "$s"; done
else
  make_release "$work/root" 0.0.1
  make_release "$work/root" 0.0.2
  make_release "$work/root" 0.0.3 bad
  make_hub_release "$work/root" 0.0.4
  make_owner_release "$work/root" 0.0.5
  mkdir -p "$work/none"
  start_server "$work/none" "/releases"
  none_url=$url
  start_server "$work/root" "/releases/tag/v0.0.2"
  for s in "${shells[@]}"; do run_fake "$s"; done
fi

if [[ $fails -gt 0 ]]; then
  echo "$fails case(s) failed" >&2
  exit 1
fi
echo "all cases passed"
