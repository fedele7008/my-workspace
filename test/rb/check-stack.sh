#!/bin/sh
# Integration check of the persistent local Review Board stack (test/rb), for contributors
# who change test/rb. It drives the make targets through the whole lifecycle: rb-up twice,
# rb-down, rb-up again, a browser login, refused overrides, a taken port, a readiness timeout,
# rb-smoke, and finally rb-clean. It is slow (minutes) and DESTRUCTIVE: it ends with rb-clean, which deletes
# the stack's volumes (every review request in them) and the four pulled images.
#
#   sh test/rb/check-stack.sh --destructive
#
# Each step prints "check-stack: <step>"; a failure prints "check-stack: FAIL <step>" and exits 1.
# The last line of a green run is "check-stack: OK". Never part of test-docker.
set -eu

if [ "${1:-}" != "--destructive" ]; then
  cat >&2 <<'EOF_REFUSE'
check-stack: refusing to run without --destructive.
It ends with `make rb-clean`, which removes the mw-rb stack's volumes (all review requests
in them) and the four pulled Review Board images. Run: sh test/rb/check-stack.sh --destructive
EOF_REFUSE
  exit 2
fi

cd "$(dirname "$0")/../.."
. test/rb/images.env

PORT=${RB_PORT:-18088}
export RB_PORT=$PORT
PROJECT=com.docker.compose.project=mw-rb
LABEL=dev.my-workspace.project=my-workspace
LOG=$(mktemp)
STEP=start

cleanup() {
  rm -f "$LOG"
  docker rm -f mw-rb-portcheck >/dev/null 2>&1 || true
}
trap cleanup EXIT

step() {
  STEP=$1
  echo "check-stack: $STEP"
}
fail() {
  echo "check-stack: FAIL $STEP: $*" >&2
  [ ! -s "$LOG" ] || tail -n 25 "$LOG" >&2
  exit 1
}

running() { docker ps -q --filter "label=$PROJECT" | sort; }
anycontainer() { docker ps -aq --filter "label=$PROJECT"; }

count() {
  curl -fsS -u admin:admin -H 'Host: reviewboard.test' \
    "http://127.0.0.1:$PORT/api/review-requests/?status=all&counts-only=1" |
    sed -n 's/.*"count": *\([0-9][0-9]*\).*/\1/p'
}

# refused ARGS...: make rb-up with bad overrides must fail and name the variable (last arg's name).
refused() {
  var=$1
  shift
  if make rb-up "$@" >"$LOG" 2>&1; then fail "make rb-up $* succeeded"; fi
  grep -q "$var" "$LOG" || fail "make rb-up $* did not name $var"
}

step "1 rb-up"
make rb-up >"$LOG" 2>&1 || fail "make rb-up failed"
grep -qx 'rb-up: seed verified' "$LOG" || fail "no 'rb-up: seed verified' line"
DEV_ID=$(sed -n 's/.*seeded requests:.*#\([0-9][0-9]*\) by dev.*/\1/p' "$LOG" | head -n 1)
ALICE_ID=$(sed -n 's/.*#\([0-9][0-9]*\) by alice.*/\1/p' "$LOG" | head -n 1)
[ -n "$DEV_ID" ] && [ -n "$ALICE_ID" ] || fail "no seeded request numbers in the summary"
C1=$(count)
[ -n "$C1" ] && [ "$C1" -ge 2 ] || fail "request count '$C1' (at least 2 seeded requests expected)"

step "2 rb-up again changes nothing"
make rb-up >"$LOG" 2>&1 || fail "second make rb-up failed"
[ "$(count)" = "$C1" ] || fail "request count changed from $C1 to $(count)"

step "3 rb-down keeps volumes and network"
make rb-down >"$LOG" 2>&1 || fail "make rb-down failed"
[ -z "$(running)" ] || fail "containers still running after rb-down"
for v in mw-rb_db_data mw-rb_sitedir mw-rb_repos; do
  docker volume inspect "$v" >/dev/null 2>&1 || fail "volume $v is gone"
done
docker network inspect mw-rb-net >/dev/null 2>&1 || fail "network mw-rb-net is gone"

step "4 rb-up keeps the data"
make rb-up >"$LOG" 2>&1 || fail "make rb-up after rb-down failed"
[ "$(count)" = "$C1" ] || fail "request count is $(count), expected $C1"
curl -fsS -o /dev/null -u admin:admin -H 'Host: reviewboard.test' \
  "http://127.0.0.1:$PORT/api/review-requests/$DEV_ID/" || fail "seeded request #$DEV_ID of dev does not answer"

step "5 a browser login works"
sh test/rb/check-login.sh >"$LOG" 2>&1 || fail "the browser-style login failed"

step "6 refused overrides leave the stack alone"
before=$(running)
[ -n "$before" ] || fail "the stack is not running"
refused RB_PORT RB_PORT=80
refused RB_WAIT RB_WAIT=abc
refused RB_IMAGE RB_IMAGE=beanbag/reviewboard:8.1
[ "$(running)" = "$before" ] || fail "a refused override changed the running containers"

step "7 a taken port fails loudly"
make rb-down >"$LOG" 2>&1 || fail "make rb-down failed"
docker run -d --name mw-rb-portcheck --label "$LABEL" -p "127.0.0.1:$PORT:80" "$RB_NGINX_IMAGE" >"$LOG" 2>&1 ||
  fail "cannot start the port-holding container (is 127.0.0.1:$PORT free?)"
if make rb-up >"$LOG" 2>&1; then fail "make rb-up succeeded with the port taken"; fi
grep -q 'RB_PORT' "$LOG" || fail "the failure did not name RB_PORT"
[ -z "$(running)" ] || fail "a container of project mw-rb is still running"
docker rm -f mw-rb-portcheck >/dev/null 2>&1

step "8 a readiness timeout fails loudly"
if make rb-up RB_WAIT=1 >"$LOG" 2>&1; then fail "make rb-up RB_WAIT=1 succeeded"; fi
grep -q 'did not become ready within 1 s' "$LOG" || fail "no 'did not become ready within 1 s' line"
[ -z "$(running)" ] || fail "a container of project mw-rb is still running after the timeout"
make rb-up >"$LOG" 2>&1 || fail "make rb-up after the timeout failed"
[ "$(count)" = "$C1" ] || fail "request count is $(count), expected $C1"

step "9 rb-smoke keeps the images"
make rb-down >"$LOG" 2>&1 || fail "make rb-down failed"
make rb-smoke >"$LOG" 2>&1 || fail "make rb-smoke failed"
grep -q '^rb-smoke: OK' "$LOG" || fail "no 'rb-smoke: OK' line"
for ref in "$RB_IMAGE" "$RB_DB_IMAGE" "$RB_MEMCACHED_IMAGE" "$RB_NGINX_IMAGE"; do
  docker image inspect "$ref" >/dev/null 2>&1 || fail "rb-smoke removed the image $ref it did not pull"
done

step "10 rb-clean removes everything"
make rb-clean >"$LOG" 2>&1 || fail "make rb-clean failed"
[ -z "$(anycontainer)" ] || fail "containers of project mw-rb remain"
[ -z "$(docker volume ls -q --filter "label=$PROJECT")" ] || fail "volumes of project mw-rb remain"
if docker network inspect mw-rb-net >/dev/null 2>&1; then fail "network mw-rb-net remains"; fi
for ref in "$RB_IMAGE" "$RB_DB_IMAGE" "$RB_MEMCACHED_IMAGE" "$RB_NGINX_IMAGE"; do
  if docker image inspect "$ref" >/dev/null 2>&1; then fail "image $ref remains"; fi
done

echo "check-stack: OK"
