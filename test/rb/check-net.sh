#!/bin/sh
# Integration check of the sandbox networking against the local Review Board (test/rb), for
# contributors who change the Makefile's sandbox section or test/rb/stack.sh. It drives the
# make targets on real containers: the offline sandbox on mw-rb-net (no internet), the online
# sandbox on both networks, rb-down, a late rb-up and rb-clean. Slow (minutes), needs the
# internet on the host, and DESTRUCTIVE: it recreates mw-sandbox-<lane> (everything inside the
# container's home is lost) and ends with rb-clean, which deletes the stack's volumes and
# the four pulled Review Board images.
#
#   sh test/rb/check-net.sh --destructive [latest|min]      (default: latest)
#
# Each step prints "check-net: <step>"; a failure prints "check-net: FAIL <step>" and exits 1.
# The last line of a green run is "check-net: OK". Never part of test-docker.
set -eu

if [ "${1:-}" != "--destructive" ]; then
  cat >&2 <<'EOF_REFUSE'
check-net: refusing to run without --destructive.
It recreates the container mw-sandbox-<lane> (its home is discarded) and ends with
`make rb-clean`, which removes the mw-rb stack's volumes and the pulled Review Board images.
Run: sh test/rb/check-net.sh --destructive [latest|min]
EOF_REFUSE
  exit 2
fi

LANE=${2:-latest}
case "$LANE" in
  latest | min) ;;
  *)
    echo "check-net: unknown lane '$LANE' (known: latest min)" >&2
    exit 2
    ;;
esac

cd "$(dirname "$0")/../.."

SB=mw-sandbox-$LANE
NET=mw-rb-net
PROJECT=com.docker.compose.project=mw-rb
LOG=$(mktemp)
STEP=start

cleanup() { rm -f "$LOG"; }
trap cleanup EXIT

step() {
  STEP=$1
  echo "check-net: $STEP"
}
fail() {
  echo "check-net: FAIL $STEP: $*" >&2
  [ ! -s "$LOG" ] || tail -n 25 "$LOG" >&2
  exit 1
}

# mk ARGS...: run make with its output in $LOG and no terminal (so no shell opens).
mk() { make "$@" >"$LOG" 2>&1 </dev/null; }

nets() { docker container inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' "$SB"; }
rb_ok() { docker exec "$SB" curl -fsS -m 20 -o /dev/null http://reviewboard.test/api/; }
net_ok() { docker exec "$SB" curl -fsS -m 20 -o /dev/null https://example.com; }
net_closed() { ! docker exec "$SB" curl -fsS -m 10 -o /dev/null https://example.com >/dev/null 2>&1; }

step "1 rb-up publishes only the web UI on 127.0.0.1"
mk rb-up || fail "make rb-up failed"
grep -qx 'rb-up: seed verified' "$LOG" || fail "no 'rb-up: seed verified' line"
nginx_id=$(docker ps -q --filter "label=$PROJECT" --filter label=com.docker.compose.service=nginx)
[ -n "$nginx_id" ] || fail "no nginx container in project mw-rb"
ports=$(docker port "$nginx_id")
[ -n "$ports" ] || fail "nginx publishes no port"
printf '%s\n' "$ports" | grep -qv -- '-> 127.0.0.1:' && fail "nginx publishes beyond 127.0.0.1: $ports"
for svc in db memcached reviewboard git; do
  sid=$(docker ps -q --filter "label=$PROJECT" --filter "label=com.docker.compose.service=$svc")
  [ -n "$sid" ] || fail "no $svc container in project mw-rb"
  [ -z "$(docker port "$sid")" ] || fail "$svc publishes a port: $(docker port "$sid")"
done

step "2 offline sandbox on $NET: Review Board yes, internet no, offline Go build yes"
mk sandbox-reset SANDBOX_LANE="$LANE" SANDBOX_NET=0 || fail "make sandbox-reset SANDBOX_NET=0 failed"
[ "$(docker container inspect -f '{{.HostConfig.NetworkMode}}' "$SB")" = "$NET" ] || fail "network mode of $SB is not $NET"
rb_ok || fail "$SB cannot fetch http://reviewboard.test/api/"
refs=$(docker exec "$SB" git ls-remote git://git.test/demo-core.git) || fail "git ls-remote git://git.test/demo-core.git failed"
printf '%s\n' "$refs" | grep -q 'refs/heads/master$' || fail "master missing from git://git.test/demo-core.git"
printf '%s\n' "$refs" | grep -q 'refs/heads/with-rc$' || fail "with-rc missing from git://git.test/demo-core.git"
docker exec "$SB" rbt --version >"$LOG" 2>&1 || fail "rbt --version failed"
net_closed || fail "the offline sandbox reached https://example.com"
docker exec "$SB" sh -c 'cd ~/my-workspace && go build -o /dev/null ./cmd/my-workspace' >"$LOG" 2>&1 || fail "go build failed offline"

step "3 hardening stays: cap-drop ALL, no-new-privileges, user dev"
[ "$(docker container inspect -f '{{json .HostConfig.CapDrop}}' "$SB")" = '["ALL"]' ] || fail "CapDrop is not [\"ALL\"]"
docker container inspect -f '{{json .HostConfig.SecurityOpt}}' "$SB" | grep -q 'no-new-privileges' || fail "SecurityOpt lacks no-new-privileges"
[ "$(docker container inspect -f '{{.Config.User}}' "$SB")" = dev ] || fail "Config.User is not dev"

step "4 the offline sandbox restarts after rb-down"
docker stop "$SB" >"$LOG" 2>&1 || fail "docker stop $SB failed"
mk rb-down || fail "make rb-down failed"
docker network inspect "$NET" >/dev/null 2>&1 || fail "rb-down removed $NET"
mk sandbox-up SANDBOX_LANE="$LANE" SANDBOX_NET=0 || fail "make sandbox-up SANDBOX_NET=0 failed after rb-down"
[ "$(docker container inspect -f '{{.State.Running}}' "$SB")" = true ] || fail "$SB is not running after sandbox-up"

step "5 rb-clean keeps $NET while the offline sandbox uses it"
mk rb-up || fail "make rb-up failed"
mk rb-clean || fail "make rb-clean failed"
grep -q "rb-clean: kept $NET" "$LOG" || fail "no 'rb-clean: kept $NET' line"
grep -q "$SB" "$LOG" || fail "rb-clean did not name $SB"
docker network inspect "$NET" >/dev/null 2>&1 || fail "$NET is gone"

step "6 online sandbox joins both networks"
mk rb-up || fail "make rb-up failed"
mk sandbox-reset SANDBOX_LANE="$LANE" SANDBOX_NET=1 || fail "make sandbox-reset SANDBOX_NET=1 failed"
case " $(nets) " in *" bridge "*) ;; *) fail "$SB is not on its bridge: $(nets)" ;; esac
case " $(nets) " in *" $NET "*) ;; *) fail "$SB is not on $NET: $(nets)" ;; esac
rb_ok || fail "$SB cannot fetch http://reviewboard.test/api/"
net_ok || fail "$SB cannot fetch https://example.com"

step "7 rb-up attaches a running sandbox late"
docker network disconnect "$NET" "$SB" >"$LOG" 2>&1 || fail "docker network disconnect failed"
mk rb-up || fail "make rb-up failed"
grep -q 'joined mw-rb-net' "$LOG" || fail "no 'joined mw-rb-net' line"
rb_ok || fail "$SB cannot fetch http://reviewboard.test/api/ after the late attach"

step "8 rb-clean disconnects the online sandbox and removes $NET"
mk rb-clean || fail "make rb-clean failed"
case " $(nets) " in *" $NET "*) fail "$SB is still connected to $NET" ;; esac
if docker network inspect "$NET" >/dev/null 2>&1; then fail "$NET remains"; fi
net_ok || fail "$SB lost the internet after rb-clean"

echo "check-net: OK"
