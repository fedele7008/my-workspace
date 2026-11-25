#!/bin/sh
# Integration check of `make docker-clean` against the real local Review Board stack and
# against lookalike resources that belong to another project and must survive it. For
# contributors who change docker-clean in the Makefile. Slow (minutes), needs the internet
# on the host when the images are not there yet, and DESTRUCTIVE: it runs `make
# docker-clean`, which removes ALL of this project's Docker data (the sandboxes
# mw-sandbox-*, lane images, the local Review Board with its volumes and networks, the
# pinned Review Board images, the mw-builder builder).
#
#   sh test/rb/check-clean.sh --destructive
#
# Each step prints "check-clean: <step>"; a failure prints "check-clean: FAIL <step>" and
# exits 1. The last line of a green run is "check-clean: OK". Never part of test-docker.
# The lookalikes use fixed names (mwx-cleancheck-*) and the label
# dev.my-workspace.project=not-my-workspace; a trap removes exactly those names again,
# also after a failure.
set -eu

if [ "${1:-}" != "--destructive" ]; then
  cat >&2 <<'EOF_REFUSE'
check-clean: refusing to run without --destructive.
It runs `make docker-clean`, which removes all of this project's Docker data: the sandbox
containers (mw-sandbox-*), lane and sandbox images, the local Review Board (containers,
volumes, networks), the four pinned Review Board images and the mw-builder builder.
Run: sh test/rb/check-clean.sh --destructive
EOF_REFUSE
  exit 2
fi

cd "$(dirname "$0")/../.."

# shellcheck disable=SC1091
. test/rb/images.env

MINE='dev.my-workspace.project=my-workspace'
OTHER='dev.my-workspace.project=not-my-workspace'
BUILDER=${MW_BUILDER:-mw-builder}
LOG=$(mktemp)
OUT=$(mktemp)
STEP=start
MC_PULLED=0

cleanup() {
  # Exactly the lookalike names this script creates; the project-labelled throwaways are
  # docker-clean's to remove (and are removed here only if it never ran).
  docker rm -f mwx-cleancheck-c >/dev/null 2>&1 || true
  docker network rm mwx-cleancheck-net >/dev/null 2>&1 || true
  docker volume rm mwx-cleancheck-vol >/dev/null 2>&1 || true
  docker rm -f mw-cleancheck-c >/dev/null 2>&1 || true
  docker network rm mw-cleancheck-net >/dev/null 2>&1 || true
  docker volume rm mw-cleancheck-vol >/dev/null 2>&1 || true
  rm -f "$LOG" "$OUT"
}
trap cleanup EXIT

step() {
  STEP=$1
  echo "check-clean: $STEP"
}
fail() {
  echo "check-clean: FAIL $STEP: $*" >&2
  [ ! -s "$LOG" ] || tail -n 25 "$LOG" >&2
  exit 1
}

# dref FULL: repository@sha256:... (the :tag dropped), the form docker-clean removes.
dref() {
  _repo=${1%@*}
  case "${_repo##*/}" in *:*) _repo=${_repo%:*} ;; esac
  printf '%s@%s\n' "$_repo" "${1#*@}"
}
have_image() { docker image inspect "$1" >/dev/null 2>&1; }

IMG_RB=$(dref "$RB_IMAGE")
IMG_DB=$(dref "$RB_DB_IMAGE")
IMG_MC=$(dref "$RB_MEMCACHED_IMAGE")
IMG_NGINX=$(dref "$RB_NGINX_IMAGE")

MC_BEFORE=0
if have_image "$IMG_MC"; then MC_BEFORE=1; fi

step "1 make rb-up, the full stack exists"
make rb-up >"$LOG" 2>&1 </dev/null || fail "make rb-up failed"
present=""
for ref in "$IMG_RB" "$IMG_DB" "$IMG_MC" "$IMG_NGINX"; do
  if have_image "$ref"; then present="$present $ref"; else fail "$ref is missing after rb-up"; fi
done
[ -n "$(docker ps -aq --filter 'name=^/?mw-rb-')" ] || fail "no mw-rb-* container after rb-up"
echo "check-clean: present before docker-clean:$present"

step "2 project-labelled throwaways and lookalikes of another project"
if ! have_image "$IMG_MC"; then
  docker pull "$RB_MEMCACHED_IMAGE" >"$LOG" 2>&1 || fail "docker pull $RB_MEMCACHED_IMAGE failed"
  MC_PULLED=1
fi
docker volume create --label "$MINE" mw-cleancheck-vol >"$LOG" 2>&1 || fail "cannot create mw-cleancheck-vol"
docker network create --label "$MINE" mw-cleancheck-net >"$LOG" 2>&1 || fail "cannot create mw-cleancheck-net"
docker create --name mw-cleancheck-c --label "$MINE" --network mw-cleancheck-net "$IMG_MC" >"$LOG" 2>&1 ||
  fail "cannot create mw-cleancheck-c"
docker volume create --label "$OTHER" mwx-cleancheck-vol >"$LOG" 2>&1 || fail "cannot create mwx-cleancheck-vol"
docker network create --label "$OTHER" mwx-cleancheck-net >"$LOG" 2>&1 || fail "cannot create mwx-cleancheck-net"
docker create --name mwx-cleancheck-c --label "$OTHER" --network mwx-cleancheck-net "$IMG_MC" >"$LOG" 2>&1 ||
  fail "cannot create mwx-cleancheck-c"

step "3 make docker-clean"
if ! make docker-clean >"$OUT" 2>&1 </dev/null; then
  cp "$OUT" "$LOG"
  fail "make docker-clean exited non-zero"
fi
cat "$OUT"

step "4 everything of this project is gone"
[ -z "$(docker ps -aq --filter "label=$MINE")" ] || fail "a project-labelled container remains"
[ -z "$(docker volume ls -q --filter "label=$MINE")" ] || fail "a project-labelled volume remains"
[ -z "$(docker network ls -q --filter "label=$MINE")" ] || fail "a project-labelled network remains"
[ -z "$(docker ps -aq --filter 'name=^/?mw-rb-')" ] || fail "a mw-rb-* container remains"
[ -z "$(docker ps -aq --filter 'name=^/?mw-sandbox-')" ] || fail "a mw-sandbox-* container remains"
for ref in "$IMG_RB" "$IMG_DB" "$IMG_NGINX"; do
  if have_image "$ref"; then
    # Allowed only when docker-clean said so and a container outside the project uses it.
    grep -qxF "docker-clean: image $ref kept (in use)" "$OUT" || fail "$ref remains and was not reported as kept"
    [ -n "$(docker ps -aq --filter "ancestor=$ref")" ] || fail "$ref remains with no container using it"
    echo "check-clean: $ref kept, used by another container"
  fi
done
if docker buildx inspect "$BUILDER" >/dev/null 2>&1; then fail "builder $BUILDER remains"; fi

step "5 another project's lookalikes and the in-use image survive"
docker container inspect mwx-cleancheck-c >/dev/null 2>&1 || fail "lookalike container mwx-cleancheck-c is gone"
docker volume inspect mwx-cleancheck-vol >/dev/null 2>&1 || fail "lookalike volume mwx-cleancheck-vol is gone"
docker network inspect mwx-cleancheck-net >/dev/null 2>&1 || fail "lookalike network mwx-cleancheck-net is gone"
have_image "$IMG_MC" || fail "$IMG_MC was removed while a container used it"
grep -qxF "docker-clean: image $IMG_MC kept (in use)" "$OUT" || fail "no 'kept (in use)' line for $IMG_MC"

step "6 the last line counts what went"
tail -n 1 "$OUT" | grep -Eq '^docker-clean: removed [0-9]+ containers, [0-9]+ images, [0-9]+ volumes, [0-9]+ networks$' ||
  fail "last line is not the count line: $(tail -n 1 "$OUT")"

step "7 remove the lookalikes"
docker rm -f mwx-cleancheck-c >"$LOG" 2>&1 || fail "cannot remove mwx-cleancheck-c"
docker network rm mwx-cleancheck-net >"$LOG" 2>&1 || fail "cannot remove mwx-cleancheck-net"
docker volume rm mwx-cleancheck-vol >"$LOG" 2>&1 || fail "cannot remove mwx-cleancheck-vol"
if [ "$MC_BEFORE" = 0 ] || [ "$MC_PULLED" = 1 ]; then
  docker image rm "$IMG_MC" >"$LOG" 2>&1 || fail "cannot remove $IMG_MC"
fi

echo "check-clean: OK"
