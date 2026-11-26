#!/bin/sh
# Browser-style login check of the running local Review Board stack (test/rb). It is
# non-destructive: it reads the login page and the dashboard and opens one session for the
# throwaway user dev. Nothing is created or removed.
#
#   sh test/rb/check-login.sh            (RB_PORT selects the port, default 18088)
#
# Why it exists: it sends the Origin and Referer headers a browser sends. The API checks and
# rbt never send them, and that is how a 403 "CSRF verification failed" on every browser
# login went unnoticed behind nginx. A failure prints "check-login: FAIL <what>" and exits 1;
# the last line of a green run is "check-login: OK".
set -eu

PORT=${RB_PORT:-18088}
case "$PORT" in
  '' | *[!0-9]*)
    echo "check-login: RB_PORT must be a number, got '$PORT'" >&2
    exit 2
    ;;
esac
BASE=http://127.0.0.1:$PORT

JAR=$(mktemp)
BODY=$(mktemp)
trap 'rm -f "$JAR" "$BODY"' EXIT

fail() {
  echo "check-login: FAIL $*" >&2
  exit 1
}

code=$(curl -sS --max-time 10 -c "$JAR" -b "$JAR" -o "$BODY" -w '%{http_code}' "$BASE/account/login/") ||
  fail "cannot reach $BASE (is the stack up? make rb-up)"
[ "$code" = 200 ] || fail "the login page answered $code, expected 200 (is the stack up? make rb-up)"

token=$(sed -n 's/.*name="csrfmiddlewaretoken" value="\([^"]*\)".*/\1/p' "$BODY" | head -n 1)
[ -n "$token" ] || fail "no csrfmiddlewaretoken on the login page"

code=$(curl -sS --max-time 10 -c "$JAR" -b "$JAR" -o "$BODY" -w '%{http_code}' \
  -H "Origin: $BASE" -H "Referer: $BASE/account/login/" \
  --data-urlencode "csrfmiddlewaretoken=$token" \
  --data-urlencode "username=dev" \
  --data-urlencode "password=dev" \
  --data-urlencode "next=" \
  "$BASE/account/login/") ||
  fail "cannot reach $BASE (is the stack up? make rb-up)"

case "$code" in
  302) ;;
  403)
    if grep -q 'CSRF' "$BODY"; then
      fail "the login POST answered 403 CSRF verification failed: nginx does not pass the browser's host:port to Review Board; test/rb/nginx_templates/default.conf.template must forward the Host header as \$http_host, and after a change run make rb-down && make rb-up (the data stays)"
    fi
    fail "the login POST answered 403"
    ;;
  200) fail "the login form came back (wrong password for dev, or the seed is missing; make rb-up re-seeds)" ;;
  *) fail "the login POST answered $code, expected 302" ;;
esac

code=$(curl -sS --max-time 10 -c "$JAR" -b "$JAR" -o /dev/null -w '%{http_code}' "$BASE/dashboard/") ||
  fail "cannot reach $BASE (is the stack up? make rb-up)"
[ "$code" = 200 ] || fail "the session from the login does not open the dashboard (answered $code)"

echo "check-login: OK"
