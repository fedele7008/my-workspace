#!/bin/sh
# Orchestrates the local Review Board 8.1 stack of the manual rbt sandbox (test/rb).
# Called by the thin rb-* make targets:   sh test/rb/stack.sh net|up|down|clean|smoke
#
# Inputs (environment; make exports them, see the RB_* block of the Makefile):
#   RB_DOCKER            docker command (default docker)
#   RB_LABEL             project label key=value, required
#   RB_IMAGE RB_DB_IMAGE RB_MEMCACHED_IMAGE RB_NGINX_IMAGE
#                        image refs; each one not set is read from images.env. Every ref
#                        must carry an @sha256 digest (an override stays pinned).
#   RB_PORT              host port of the web UI on 127.0.0.1 (default 18088)
#   RB_SMOKE_PORT        host port of the throwaway smoke stack (default 18089)
#   RB_WAIT              seconds to wait for the stack to become healthy (default 240)
#   RB_NET               internal network of the stack (default mw-rb-net)
#   RB_SMOKE_IMAGE       sandbox image the smoke post runs from (smoke only)
# The internal network belongs to this script, never to compose: removing a network that
# only a stopped container is attached to would break that container's next `docker start`.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
verb=${1:-}

case "$verb" in
  net | up) P=rb-up ;;
  down) P=rb-down ;;
  clean) P=rb-clean ;;
  smoke) P=rb-smoke ;;
  *)
    echo "usage: sh test/rb/stack.sh net|up|down|clean|smoke" >&2
    exit 2
    ;;
esac

say() { echo "$P: $*" >&2; }
bad() {
  say "invalid $1: $2"
  exit 2
}

# ---- inputs, validated before any docker command -----------------------------------
RB_DOCKER=${RB_DOCKER:-docker}
RB_LABEL=${RB_LABEL:-}
RB_PORT=${RB_PORT:-18088}
RB_SMOKE_PORT=${RB_SMOKE_PORT:-18089}
RB_WAIT=${RB_WAIT:-240}
RB_NET=${RB_NET:-mw-rb-net}
RB_PROJECT=${RB_PROJECT:-mw-rb}
RB_PUB_NET=${RB_PUB_NET:-mw-rb-pub}

# int NAME VALUE MIN MAX MAXDIGITS
int() {
  case "$2" in '' | *[!0-9]*) bad "$1" "'$2' (an integer $3-$4 is required)" ;; esac
  [ "${#2}" -le "$5" ] && [ "$2" -ge "$3" ] && [ "$2" -le "$4" ] || bad "$1" "'$2' (an integer $3-$4 is required)"
}
int RB_PORT "$RB_PORT" 1024 65535 5
int RB_SMOKE_PORT "$RB_SMOKE_PORT" 1024 65535 5
int RB_WAIT "$RB_WAIT" 1 3600 4

case "$RB_DOCKER" in '' | *[!A-Za-z0-9._/-]*) bad RB_DOCKER "'$RB_DOCKER'" ;; esac
case "$RB_NET" in '' | *[!A-Za-z0-9._-]*) bad RB_NET "'$RB_NET'" ;; esac
case "$RB_LABEL" in
  '') bad RB_LABEL "(empty; make sets it from PROJECT_LABEL)" ;;
  *=*) ;;
  *) bad RB_LABEL "'$RB_LABEL' (key=value is required)" ;;
esac
case "$RB_LABEL" in *[!A-Za-z0-9._=/-]*) bad RB_LABEL "'$RB_LABEL'" ;; esac

# image NAME: take it from the environment, else from images.env, then require a digest.
image() {
  eval "val=\${$1:-}"
  if [ -z "$val" ]; then
    val=$(sed -n "s/^$1=//p" "$here/images.env" | head -n 1)
  fi
  case "$val" in '' | *[!A-Za-z0-9./_:@-]*) bad "$1" "'$val' (only [A-Za-z0-9./_:@-] characters are allowed)" ;; esac
  printf '%s\n' "$val" | grep -Eq '^[A-Za-z0-9./_-]+(:[A-Za-z0-9._-]+)?@sha256:[0-9a-f]{64}$' ||
    bad "$1" "'$val' (a name[:tag]@sha256:<64 hex> reference is required, an override stays digest-pinned)"
  eval "$1=\$val"
}
image RB_IMAGE
image RB_DB_IMAGE
image RB_MEMCACHED_IMAGE
image RB_NGINX_IMAGE

if [ "$verb" = smoke ]; then
  RB_SMOKE_IMAGE=${RB_SMOKE_IMAGE:-}
  case "$RB_SMOKE_IMAGE" in '' | *[!A-Za-z0-9./_:@-]*) bad RB_SMOKE_IMAGE "'$RB_SMOKE_IMAGE'" ;; esac
  [ "$RB_SMOKE_PORT" != "$RB_PORT" ] || bad RB_SMOKE_PORT "'$RB_SMOKE_PORT' (equals RB_PORT; the smoke stack must not share the persistent stack's port)"
  # An isolated project, network and port: a running mw-rb stack and its data are never touched.
  RB_PROJECT=mw-rb-smoke
  RB_NET=mw-rb-smoke-net
  RB_PUB_NET=mw-rb-smoke-pub
  RB_PORT=$RB_SMOKE_PORT
fi

export RB_IMAGE RB_DB_IMAGE RB_MEMCACHED_IMAGE RB_NGINX_IMAGE RB_NET RB_PUB_NET RB_PORT

# ---- helpers ------------------------------------------------------------------------
dk() { "$RB_DOCKER" "$@"; }
compose() { dk compose -p "$RB_PROJECT" -f "$here/compose.yaml" "$@"; }

label_key=${RB_LABEL%%=*}
label_val=${RB_LABEL#*=}

# is_ours: the network exists, is internal and carries the project label.
net_is_ours() {
  [ "$(dk network inspect -f '{{.Internal}}' "$RB_NET" 2>/dev/null)" = true ] &&
    [ "$(dk network inspect -f "{{index .Labels \"$label_key\"}}" "$RB_NET" 2>/dev/null)" = "$label_val" ]
}

ensure_net() {
  if ! dk network inspect "$RB_NET" >/dev/null 2>&1; then
    # A parallel create may win the race; the inspect after it tolerates that.
    dk network create --internal --label "$RB_LABEL" "$RB_NET" >/dev/null 2>&1 ||
      dk network inspect "$RB_NET" >/dev/null 2>&1 ||
      {
        say "cannot create the internal network $RB_NET"
        exit 1
      }
  fi
  if ! net_is_ours; then
    say "$RB_NET exists but is not this project's internal network; remove it or pick another RB_NET"
    exit 1
  fi
}

# quiet DESCRIPTION CMD...: run silently, show the output only when the command fails.
quiet() {
  desc=$1
  shift
  qout=$(mktemp)
  if "$@" >"$qout" 2>&1; then
    rm -f "$qout"
  else
    cat "$qout" >&2
    rm -f "$qout"
    say "$desc failed"
    exit 1
  fi
}

remove_stack() {
  compose down -v --remove-orphans >/dev/null 2>&1 || true
  if dk network inspect "$RB_NET" >/dev/null 2>&1; then
    if net_is_ours; then
      dk network rm "$RB_NET" >/dev/null 2>&1 || say "kept network $RB_NET (still in use by a container)"
    else
      say "kept network $RB_NET (it is not this project's internal network)"
    fi
  fi
}

start_stack() {
  ensure_net
  compose pull --quiet || {
    say "cannot pull the Review Board images, Docker Hub is needed once"
    exit 1
  }
  compose up -d --wait --wait-timeout "$RB_WAIT" || {
    say "the stack did not come up within ${RB_WAIT}s (a 'port is already allocated' error means: change RB_PORT; a slow first pull: raise RB_WAIT)"
    exit 1
  }
  # The repos volume is created root-owned; the repos must be made by the reviewboard user
  # (uid 1001), or git's ownership check refuses them when Review Board and the daemon read them.
  quiet "chown of /repos" compose exec -T -u root reviewboard chown reviewboard:reviewboard /repos
  quiet "seeding the git repositories" compose exec -T -u reviewboard reviewboard sh /mw-seed/seed-git.sh
  quiet "seeding users, group and repositories" compose exec -T -u reviewboard reviewboard rb-site manage /site shell -- -c "exec(open('/mw-seed/seed.py').read())"
}

# ---- verbs --------------------------------------------------------------------------
case "$verb" in
  net)
    ensure_net
    ;;
  up)
    start_stack
    say "Review Board is up at http://127.0.0.1:$RB_PORT/ (inside the sandbox: http://reviewboard.test/)"
    ;;
  down)
    compose down
    ;;
  clean)
    remove_stack
    ;;
  smoke)
    trap remove_stack EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    start_stack
    sout=$(mktemp)
    serr=$(mktemp)
    trap 'rm -f "$sout" "$serr"; remove_stack' EXIT
    # The fixed client script: clone over the git daemon, commit a change, post as dev. The
    # credentials are passed so no prompt appears (Python 2 getpass has no terminal here).
    if ! dk run --rm --label "$RB_LABEL" --network "$RB_NET" --cap-drop ALL --security-opt no-new-privileges \
      --tmpfs /home/dev:exec,uid=1000,gid=1000 "$RB_SMOKE_IMAGE" sh -c '
        set -eu
        cd /tmp
        git clone -q git://git.test/demo-core.git smoke
        cd smoke
        printf "def smoke():\n    return 1\n" >> hello.py
        git -c user.name=dev -c user.email=dev@example.invalid commit -qam smoke
        rbt post --server http://reviewboard.test --username dev --password dev
      ' >"$sout" 2>"$serr"; then
      cat "$sout" "$serr" >&2
      say "FAIL the rbt post exited with an error"
      exit 1
    fi
    # The two regexes of internal/rbtaddon/capture.go (postedRE and urlRE), applied mechanically.
    clean=$(tr -d '\r' <"$sout")
    n=$(printf '%s\n' "$clean" | sed -n 's/^Review request #\([0-9][0-9]*\) posted\.$/\1/p' | head -n 1)
    if [ -z "$n" ]; then
      cat "$sout" "$serr" >&2
      say "FAIL no 'Review request #N posted.' line in the rbt output"
      exit 1
    fi
    if ! printf '%s\n' "$clean" | grep -Fxq "http://reviewboard.test/r/$n/"; then
      cat "$sout" "$serr" >&2
      say "FAIL no 'http://reviewboard.test/r/$n/' line in the rbt output"
      exit 1
    fi
    echo "rb-smoke: OK review request #$n http://reviewboard.test/r/$n/"
    ;;
esac
