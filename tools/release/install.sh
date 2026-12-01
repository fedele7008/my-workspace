#!/bin/sh
# my-workspace bootstrap installer.
#
# Usage:
#   curl -fsSL <release>/install.sh | sh -s -- [my-workspace install flags]
#   wget -qO- <release>/install.sh | sh -s -- --addons repo,rbt,kube
#
# It downloads the my-workspace core for this CPU and checksums.txt, checks
# the core's sha256 and only then runs `my-workspace install` with your flags.
# Everything else (add-ons, the shell hook, questions) is done by the core.
#
# Environment:
#   TMPDIR             where the download is kept while it is checked and run
#                      (default /tmp). Set it when /tmp is mounted noexec.
#   MW_INSTALL_SOURCE  where to download from: an https URL or an absolute
#                      folder path holding the release files. It may contain
#                      {version}. The core is told the same source. Plain
#                      http is refused, except for localhost, 127.x.y.z and
#                      ::1 (tests).
#   MW_VERSION         the release to install (letters, digits, . + -);
#                      default: the latest release.
#
# The whole script is made of functions and the last line is the only
# command, so a download cut short runs nothing.

set -eu

# stamped_sources sets the built-in sources. The release tool replaces the
# two tokens; a copy that was not stamped stops with a hint.
stamped_sources() {
  default_source='__MW_DEFAULT_SOURCE__'
  latest_source='__MW_LATEST_SOURCE__'
}

say() {
  printf 'install.sh: %s\n' "$*" >&2
}

die() {
  say "$@"
  exit 1
}

# is_loopback_host succeeds when $1, the host[:port] part of an http URL, is
# localhost, ::1 or a 127.x.y.z address (four plain decimal numbers). Only
# these may use plain http; it matches loopbackHost in installsh.go.
is_loopback_host() {
  host=${1##*@}
  case "$host" in
    '[::1]' | '[::1]:'*) return 0 ;;
    '['*) return 1 ;;
  esac
  host=${host%%:*}
  case "$host" in
    localhost) return 0 ;;
    127.*) ;;
    *) return 1 ;;
  esac
  case "$host" in
    *[!0123456789.]*) return 1 ;;
  esac
  old_ifs=$IFS
  IFS=.
  # shellcheck disable=SC2086
  set -- $host
  IFS=$old_ifs
  if [ "$#" -ne 4 ]; then
    return 1
  fi
  for part in "$@"; do
    case "$part" in
      '' | 0?*) return 1 ;;
    esac
    if [ "${#part}" -gt 3 ] || [ "$part" -gt 255 ]; then
      return 1
    fi
  done
  return 0
}

# pick_source sets src: MW_INSTALL_SOURCE, else the versioned default when
# MW_VERSION is set, else the latest release. {version} is then replaced
# with a checked MW_VERSION.
pick_source() {
  stamped_sources
  if [ -n "${MW_INSTALL_SOURCE:-}" ]; then
    src=$MW_INSTALL_SOURCE
  else
    if [ -n "${MW_VERSION:-}" ]; then
      src=$default_source
    else
      src=$latest_source
    fi
    case "$src" in
      '' | __*)
        die "this copy of install.sh has no default source: set MW_INSTALL_SOURCE"
        ;;
    esac
  fi
  version=${MW_VERSION:-}
  if [ -n "$version" ]; then
    case "$version" in
      *[!0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz.+-]*)
        die "MW_VERSION may hold only letters, digits, '.', '+' and '-'"
        ;;
    esac
    if [ "${#version}" -gt 64 ]; then
      die "MW_VERSION is longer than 64 characters"
    fi
  fi
  case "$src" in
    *'{version}'*)
      if [ -z "$version" ]; then
        die "the source contains {version}: set MW_VERSION too"
      fi
      src=$(printf '%s\n' "$src" | sed "s/{version}/$version/g")
      ;;
  esac
  case "$src" in
    https://*) ;;
    http://*)
      rest=${src#http://}
      if ! is_loopback_host "${rest%%/*}"; then
        die "plain http is refused: use https (http only for localhost)"
      fi
      ;;
    /*) ;;
    *) die "the source must be an https URL or an absolute folder path" ;;
  esac
}

# pick_arch sets arch from uname; only linux amd64 and arm64 are released.
pick_arch() {
  os=$(uname -s)
  if [ "$os" != Linux ]; then
    die "my-workspace is for Linux only (this is $os)"
  fi
  cpu=$(uname -m)
  case "$cpu" in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) die "unsupported CPU: $cpu (amd64 and arm64 only)" ;;
  esac
}

# fetch copies source file $1 to $2: curl or wget for a URL, cp for a folder.
# For an https URL curl follows redirects to https only and needs TLS 1.2,
# so a redirect cannot lead back to plain http, where the checksum and the
# core would share one unprotected channel. GNU wget gets --https-only; busybox
# wget has no such option and cannot be pinned.
fetch() {
  case "$1" in
    /*)
      cp "$1" "$2" || die "cannot copy $1"
      return 0
      ;;
  esac
  secure=0
  case "$1" in
    https://*) secure=1 ;;
  esac
  if command -v curl >/dev/null 2>&1; then
    if [ "$secure" = 1 ]; then
      curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 \
        --connect-timeout 15 --retry 2 -o "$2" "$1" ||
        die "download failed: $1"
    else
      curl -fsSL --connect-timeout 15 --retry 2 -o "$2" "$1" ||
        die "download failed: $1"
    fi
  elif command -v wget >/dev/null 2>&1; then
    https_only=
    if [ "$secure" = 1 ]; then
      case "$(wget --help 2>&1)" in
        *--https-only*) https_only=--https-only ;;
      esac
    fi
    wget -q $https_only -O "$2" "$1" || die "download failed: $1"
  else
    die "need curl or wget to download"
  fi
}

# sha256 prints the lowercase hex sha256 of file $1.
sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{ print $1 }'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{ print $1 }'
  else
    die "need sha256sum or shasum to check the download"
  fi
}

cleanup() {
  if [ -n "${tmp:-}" ]; then
    rm -rf "$tmp"
  fi
}

main() {
  saved_umask=$(umask)
  umask 077
  tmp=
  pick_arch
  pick_source
  bin=my-workspace_linux_$arch

  tmp=$(mktemp -d "${TMPDIR:-/tmp}/mw-install.XXXXXX") ||
    die "cannot create a temporary folder in ${TMPDIR:-/tmp}"
  trap cleanup EXIT
  trap 'cleanup; exit 1' INT TERM HUP

  say "downloading $bin from $src"
  fetch "$src/checksums.txt" "$tmp/checksums.txt"
  fetch "$src/$bin" "$tmp/$bin"

  want=$(awk -v n="$bin" '$2 == n { print $1; exit }' "$tmp/checksums.txt")
  case "$want" in
    '' | *[!0123456789abcdef]*)
      die "$bin is not listed in checksums.txt (wrong source?)"
      ;;
  esac
  if [ "${#want}" -ne 64 ]; then
    die "$bin is not listed in checksums.txt (wrong source?)"
  fi
  got=$(sha256 "$tmp/$bin")
  if [ "$got" != "$want" ]; then
    die "checksum mismatch for $bin: nothing was installed"
  fi
  chmod 0755 "$tmp/$bin"

  # The core asks its questions on /dev/tty, so stdin is closed: under
  # curl | sh stdin is this script. The user's own umask is restored so the
  # installed folders and files get their normal modes.
  status=0
  (
    umask "$saved_umask"
    MW_INSTALL_SOURCE=$src
    export MW_INSTALL_SOURCE
    exec "$tmp/$bin" install "$@" </dev/null
  ) || status=$?
  # 126 and 127 are what a shell says when it cannot start the program. On
  # hardened machines the temp folder is often mounted noexec.
  if [ "$status" -eq 126 ] || [ "$status" -eq 127 ]; then
    say "could not run $bin from $tmp (exit $status)"
    say "if that folder is mounted noexec, set TMPDIR to one that allows programs"
  fi
  exit "$status"
}

main "$@"
