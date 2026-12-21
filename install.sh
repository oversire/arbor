#!/bin/sh
# Install Arbor from a GitHub release.
#   ARBOR_VERSION      version to install, for example 0.1.0 (default: latest)
#   ARBOR_INSTALL_DIR  target folder (default: ~/.local/bin, or /usr/local/bin for root)
#   ARBOR_BASE_URL     releases URL (default: https://github.com/oversire/arbor/releases)
# The whole script is in main(), so a partial download runs nothing.
set -eu

tmp=
staged=

err() {
	printf 'arbor-install: error: %s\n' "$*" >&2
	exit 1
}

say() {
	printf 'arbor-install: %s\n' "$*"
}

cleanup() {
	if [ -n "$tmp" ]; then rm -rf "$tmp"; fi
	if [ -n "$staged" ]; then rm -f "$staged"; fi
}

have() {
	command -v "$1" >/dev/null 2>&1
}

# fetch URL FILE
fetch() {
	if have curl; then
		curl -fsSL -o "$2" "$1" || err "download failed: $1"
	else
		wget -q -O "$2" "$1" || err "download failed: $1"
	fi
}

# latest_tag BASE prints the tag that BASE/latest redirects to.
latest_tag() {
	if have curl; then
		url=$(curl -fsSL -o /dev/null -w '%{url_effective}' "$1/latest" 2>/dev/null || true)
	else
		url=$(wget --max-redirect=0 -S -O /dev/null "$1/latest" 2>&1 | awk 'tolower($1) == "location:" { print $2; exit }' | tr -d '\r' || true)
	fi
	case "$url" in
	*/tag/*) printf '%s\n' "${url##*/tag/}" ;;
	*) return 1 ;;
	esac
}

# sha256_of FILE prints the SHA-256 of FILE.
sha256_of() {
	if have sha256sum; then
		sha256sum "$1" | awk '{ print $1 }'
	elif have shasum; then
		shasum -a 256 "$1" | awk '{ print $1 }'
	else
		openssl dgst -sha256 "$1" | awk '{ print $NF }'
	fi
}

# is_musl tells whether the C library is musl. arbor needs glibc.
is_musl() {
	if have ldd && ldd --version 2>&1 | grep -q musl; then
		return 0
	fi
	for loader in /lib64/ld-linux-x86-64.so.2 /lib/ld-linux-aarch64.so.1 /lib/ld-linux-x86-64.so.2; do
		if [ -e "$loader" ]; then return 1; fi
	done
	for loader in /lib/ld-musl-*.so.1; do
		if [ -e "$loader" ]; then return 0; fi
	done
	return 1
}

main() {
	if [ "$#" -gt 0 ]; then
		err "this script takes no arguments. Use ARBOR_VERSION, ARBOR_INSTALL_DIR and ARBOR_BASE_URL."
	fi

	for tool in uname tar mktemp chmod mkdir mv cp rm awk grep tr id; do
		have "$tool" || err "$tool is required."
	done
	if ! have curl && ! have wget; then
		err "curl or wget is required."
	fi
	if ! have sha256sum && ! have shasum && ! have openssl; then
		err "sha256sum, shasum or openssl is required."
	fi

	os=$(uname -s)
	case "$os" in
	Darwin) os=darwin ;;
	Linux) os=linux ;;
	*) err "unsupported OS \"$os\". Arbor supports macOS and Linux." ;;
	esac

	cpu=$(uname -m)
	case "$cpu" in
	x86_64 | amd64) cpu=amd64 ;;
	arm64 | aarch64) cpu=arm64 ;;
	*) err "unsupported CPU \"$cpu\". Arbor supports amd64 and arm64." ;;
	esac
	if [ "$os" = darwin ] && [ "$cpu" = amd64 ] && have sysctl; then
		if [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || true)" = 1 ]; then
			cpu=arm64
		fi
	fi

	if [ "$os" = linux ] && is_musl; then
		err "arbor needs glibc. Alpine and other musl systems are not supported."
	fi

	base=${ARBOR_BASE_URL:-https://github.com/oversire/arbor/releases}
	base=${base%/}
	if [ -n "${ARBOR_BASE_URL:-}" ]; then
		say "using ARBOR_BASE_URL=$base"
		case "$base" in
		https://*) ;;
		*) say "warning: ARBOR_BASE_URL does not use https." ;;
		esac
	fi

	version_re='^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'
	if [ -n "${ARBOR_VERSION:-}" ]; then
		if ! printf '%s\n' "$ARBOR_VERSION" | grep -Eq "$version_re"; then
			err "ARBOR_VERSION \"$ARBOR_VERSION\" is not a version like 0.1.0 or v0.1.0."
		fi
		version=${ARBOR_VERSION#v}
	else
		tag=$(latest_tag "$base") || err "cannot find the latest release at $base. Set ARBOR_VERSION."
		printf '%s\n' "$tag" | grep -Eq "$version_re" || err "cannot find the latest release at $base. Set ARBOR_VERSION."
		version=${tag#v}
	fi
	tag=v$version

	dir=${ARBOR_INSTALL_DIR:-}
	if [ -z "$dir" ]; then
		if [ "$(id -u)" = 0 ]; then
			dir=/usr/local/bin
		elif [ -n "${HOME:-}" ]; then
			dir=$HOME/.local/bin
		else
			err "HOME is not set. Set ARBOR_INSTALL_DIR."
		fi
	fi
	mkdir -p "$dir" 2>/dev/null || true
	if [ ! -d "$dir" ] || [ ! -w "$dir" ]; then
		err "cannot write to $dir. Set ARBOR_INSTALL_DIR to a folder that you can write."
	fi
	say "installing arbor $version ($os/$cpu) to $dir"

	tmp=$(mktemp -d)
	trap cleanup EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM

	asset=arbor_${version}_${os}_${cpu}.tar.gz
	fetch "$base/download/$tag/$asset" "$tmp/$asset"
	fetch "$base/download/$tag/checksums.txt" "$tmp/checksums.txt"

	want=$(awk -v n="$asset" '$2 == n { print $1; exit }' "$tmp/checksums.txt")
	if [ -z "$want" ]; then
		err "checksums.txt has no entry for $asset."
	fi
	got=$(sha256_of "$tmp/$asset")
	if [ "$want" != "$got" ]; then
		err "checksum mismatch for $asset. Expected $want, got $got. Nothing was installed."
	fi

	mkdir "$tmp/extract"
	tar -xzf "$tmp/$asset" -C "$tmp/extract" || err "cannot extract $asset."
	if [ ! -f "$tmp/extract/arbor" ] || [ -L "$tmp/extract/arbor" ]; then
		err "$asset does not contain the arbor binary."
	fi
	chmod 755 "$tmp/extract/arbor"
	out=$("$tmp/extract/arbor" version 2>/dev/null) || err "the downloaded binary does not run on this machine."

	staged=$dir/.arbor.tmp.$$
	cp "$tmp/extract/arbor" "$staged"
	chmod 755 "$staged"
	mv -f "$staged" "$dir/arbor"
	staged=
	say "installed arbor $out to $dir/arbor"

	status=$("$dir/arbor" server status --json 2>/dev/null || true)
	case "$status" in
	*'"running": true'*)
		owner=$(printf '%s\n' "$status" | sed -n 's/.*"owner"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
		if [ -n "$owner" ] && [ "$owner" != arbor ]; then
			say "The hub belongs to $owner. Arbor does not restart it."
		elif ! "$dir/arbor" server restart >/dev/null 2>&1; then
			say "the hub still runs the old version. Run $dir/arbor server restart."
		fi
		;;
	esac

	case ":${PATH:-}:" in
	*":$dir:"*) ;;
	*)
		shell=${SHELL:-}
		shell=${shell##*/}
		# shellcheck disable=SC2088 # show a literal ~ to the user
		case "$shell" in
		zsh) rc='~/.zshrc' ;;
		bash) if [ "$os" = darwin ]; then rc='~/.bash_profile'; else rc='~/.bashrc'; fi ;;
		*) rc="your shell profile" ;;
		esac
		if [ "$shell" = fish ]; then
			say "$dir is not in your PATH. Run this command:"
			printf '  fish_add_path %s\n' "$dir"
		else
			say "$dir is not in your PATH. Add this line to $rc:"
			# shellcheck disable=SC2016 # print a literal $PATH
			printf '  export PATH="%s:%s"\n' "$dir" '$PATH'
		fi
		;;
	esac

	found=$(command -v arbor 2>/dev/null || true)
	if [ -n "$found" ] && [ "$found" != "$dir/arbor" ]; then
		say "note: $found comes first in your PATH."
	fi
}

main "$@"
