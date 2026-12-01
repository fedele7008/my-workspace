#!/bin/sh
# test/release/check-dist.sh: check one collected release directory.
#
#     sh test/release/check-dist.sh [--require-stamped] <dir> <version>
#
# The directory must hold exactly these files and nothing else:
#   my-workspace_linux_amd64, my-workspace_linux_arm64              (the cores)
#   my-workspace-repo_<version>_linux_{amd64,arm64}                 (add-ons)
#   my-workspace-rbt_<version>_linux_{amd64,arm64}
#   checksums.txt, manifest.json, install.sh
# Checks: every checksums.txt line matches its file and every binary is listed;
# every binary starts with the ELF magic and has the CPU its name says (e_machine:
# x86-64 for _amd64, aarch64 for _arm64); install.sh has no __MW_ token left and
# parses with sh -n; manifest.json carries "version": "<version>" at its top level.
# With --require-stamped (the release workflow) install.sh must also hold a
# non-empty default_source and latest_source: a snapshot copy with empty sources
# would stop at the user's first curl | sh.
#
# Prints one "check-dist: <problem>" line per problem and exits 1; a clean
# directory gets a single OK line and exit 0. Usage errors exit 2.
#
# POSIX sh and portable tool flags only: this runs on the macOS host (make
# release-snapshot) and in CI on Linux.

set -u

require_stamped=0
if [ "${1:-}" = --require-stamped ]; then
	require_stamped=1
	shift
fi
if [ "$#" -ne 2 ]; then
	echo "usage: sh test/release/check-dist.sh [--require-stamped] <dir> <version>" >&2
	exit 2
fi
dir=$1
version=$2
case "$version" in
	'' | *[!0-9A-Za-z.+-]*)
		echo "check-dist: version '$version': use letters, digits, '.', '+' or '-'" >&2
		exit 2 ;;
esac
if [ ! -d "$dir" ]; then
	echo "check-dist: $dir is not a directory" >&2
	exit 2
fi

LC_ALL=C
export LC_ALL

problems=0
problem() {
	echo "check-dist: $*"
	problems=$((problems + 1))
}

binaries="my-workspace_linux_amd64 my-workspace_linux_arm64"
for arch in amd64 arm64; do
	for addon in repo rbt kube; do
		binaries="$binaries my-workspace-${addon}_${version}_linux_${arch}"
	done
done
required="$binaries checksums.txt manifest.json install.sh"

# is_in word list...: true when word is one of the list.
is_in() {
	w=$1
	shift
	for x in "$@"; do
		[ "$x" = "$w" ] && return 0
	done
	return 1
}

# sha256 file: print the lowercase hex sha256 of file.
if command -v sha256sum >/dev/null 2>&1; then
	sha256() { sha256sum "$1" | awk '{ print $1 }'; }
else
	sha256() { shasum -a 256 "$1" | awk '{ print $1 }'; }
fi

# 1. exactly the required set
for name in $required; do
	[ -f "$dir/$name" ] || problem "missing $name"
done
for path in "$dir"/* "$dir"/.[!.]* "$dir"/..?*; do
	[ -e "$path" ] || [ -h "$path" ] || continue
	name=${path##*/}
	# shellcheck disable=SC2086 # word splitting of the name list is intended
	if ! is_in "$name" $required; then
		problem "extra file $name"
	elif [ -h "$path" ] || [ ! -f "$path" ]; then
		problem "$name is not a regular file"
	fi
done

# 2. checksums.txt, line by line
listed=""
if [ -f "$dir/checksums.txt" ]; then
	while IFS= read -r line || [ -n "$line" ]; do
		[ -n "$line" ] || continue
		sum=${line%%  *}
		name=${line#*  }
		case "$sum" in
			*[!0-9a-f]* | '')
				problem "checksums.txt: malformed line"
				continue ;;
		esac
		if [ "${#sum}" -ne 64 ] || [ "$name" = "$line" ]; then
			problem "checksums.txt: malformed line"
			continue
		fi
		# shellcheck disable=SC2086
		if ! is_in "$name" $required || [ "$name" = checksums.txt ]; then
			problem "checksums.txt lists unknown file $name"
			continue
		fi
		listed="$listed $name"
		[ -f "$dir/$name" ] || continue # already reported as missing
		got=$(sha256 "$dir/$name")
		[ "$got" = "$sum" ] || problem "checksum mismatch for $name"
	done < "$dir/checksums.txt"
fi
for name in $binaries; do
	# shellcheck disable=SC2086
	is_in "$name" $listed || problem "checksums.txt does not list $name"
done

# 3. ELF magic and CPU of every binary: e_machine (two bytes at offset 18) is
# 3e 00 for x86-64 and b7 00 for aarch64, so an arm64 build cannot pass as amd64.
for name in $binaries; do
	[ -f "$dir/$name" ] || continue
	magic=$(od -An -c -N 4 "$dir/$name" | tr -d ' \t\n')
	if [ "$magic" != '177ELF' ]; then
		problem "$name is not an ELF binary"
		continue
	fi
	machine=$(od -An -tx1 -j 18 -N 2 "$dir/$name" | tr -d ' \t\n')
	case "$name" in
		*_linux_amd64) want_machine=3e00; want_cpu=amd64 ;;
		*_linux_arm64) want_machine=b700; want_cpu=arm64 ;;
		*) continue ;;
	esac
	[ "$machine" = "$want_machine" ] || problem "$name is not a $want_cpu binary (ELF e_machine $machine)"
done

# 4. install.sh stamped and parseable
if [ -f "$dir/install.sh" ]; then
	tokens=$(grep -c '__MW_' "$dir/install.sh")
	[ "$tokens" = 0 ] || problem "install.sh still holds $tokens __MW_ token line(s)"
	sh -n "$dir/install.sh" 2>/dev/null || problem "install.sh does not parse (sh -n)"
	if [ "$require_stamped" = 1 ]; then
		for key in default_source latest_source; do
			grep -Eq "^[[:space:]]*$key='[^']+'\$" "$dir/install.sh" \
				|| problem "install.sh has no built-in $key (empty or missing)"
		done
	fi
fi

# 5. manifest.json names the version: the top-level line only (two-space
# indent), not an add-on's version line.
if [ -f "$dir/manifest.json" ]; then
	grep -Fx -e "  \"version\": \"$version\"" -e "  \"version\": \"$version\"," "$dir/manifest.json" >/dev/null \
		|| problem "manifest.json does not carry \"version\": \"$version\" at its top level"
fi

if [ "$problems" -gt 0 ]; then
	exit 1
fi
echo "check-dist: OK"
