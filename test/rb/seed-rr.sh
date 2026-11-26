#!/bin/sh
# Seeds two published review requests through the Review Board REST API (run as user
# reviewboard inside the reviewboard container, see test/rb/stack.sh):
#   owner dev    "Seeded: say hello politely"   on demo-core, group core
#   owner alice  "Seeded: alice tidies hello"   on demo-core, group core
# Neither is saved under any rbt alias: they are the real unrecorded targets for
# `rbt post -r <id>` (dev's own) and for the permission error (alice's).
#
# Idempotent: an owner who already has a seeded review request is skipped, so a second
# `make rb-up` changes nothing. "Seeded" is decided by a stable marker, extra_data.mw_seed,
# that is set on the review request itself right after it is published (it survives edits of
# the summary, which rbt post --update or the web UI can make; a draft's extra_data is NOT
# copied to the request on publish, so the draft is not the place for it). A summary starting
# with "Seeded:" also counts: it covers a run that died between publishing and setting the
# marker, and stacks seeded before the marker existed. verify-seed.py applies the same rule. A request posted by hand
# never counts. If a run dies between creating a request and publishing it, the unpublished
# request stays (a private draft of the seed user) and the next run seeds a fresh one. A
# failed lookup stops the script; it never falls through to creating duplicates. Basic auth
# is used for the API calls; the credentials are the throwaway seed logins. 127.0.0.1 is in
# ALLOWED_HOSTS. SEED_API, SEED_REPOS and SEED_HOME exist for the tests (test/rb/seed_rr_test.go).
set -eu

repos=${SEED_REPOS:-/repos}
export HOME=${SEED_HOME:-/tmp/seedhome} GIT_AUTHOR_NAME=demo GIT_AUTHOR_EMAIL=demo@example.invalid GIT_COMMITTER_NAME=demo GIT_COMMITTER_EMAIL=demo@example.invalid
mkdir -p "$HOME"
api=${SEED_API:-http://127.0.0.1:8080/api}

die() {
  echo "seed-rr: $*" >&2
  exit 1
}

# jfield FILE KEY...: print a value from a JSON file by a key path (python3 is in the image).
jfield() {
  f=$1
  shift
  python3 -c '
import json, sys
d = json.load(open(sys.argv[1]))
for k in sys.argv[2:]:
    d = d[k]
print(d)
' "$f" "$@"
}

# seeded_count FILE: how many review requests of a listing are seeded ones.
seeded_count() {
  python3 -c '
import json, sys
d = json.load(open(sys.argv[1]))
print(sum(
    1
    for rr in d["review_requests"]
    if (rr.get("extra_data") or {}).get("mw_seed") or rr.get("summary", "").startswith("Seeded:")
))
' "$1"
}

# seed OWNER SUMMARY FILE-LINE
seed() {
  owner=$1
  summary=$2
  line=$3
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT

  curl -fsS -u "$owner:$owner" "$api/review-requests/?from-user=$owner&status=all&max-results=200" >"$tmp/list.json" ||
    die "GET /api/review-requests/?from-user=$owner&status=all failed"
  have=$(seeded_count "$tmp/list.json") || die "cannot read the review requests of $owner (unexpected answer of the API)"
  if [ "$have" -gt 0 ]; then
    echo "seed-rr: $owner already has a seeded review request, skipped"
    return 0
  fi

  git clone -q "$repos/demo-core.git" "$tmp/w" || die "git clone of $repos/demo-core.git failed"
  (
    cd "$tmp/w"
    printf '%s\n' "$line" >>hello.py
    git add hello.py
    git commit -q -m "seeded change for $owner"
    git diff --full-index HEAD~1 HEAD >"$tmp/change.diff"
  ) || die "building the seed diff for $owner failed"

  curl -fsS -u "$owner:$owner" -d repository=demo-core "$api/review-requests/" >"$tmp/rr.json" ||
    die "POST /api/review-requests/ as $owner failed"
  id=$(jfield "$tmp/rr.json" review_request id) || die "no review request id in the POST /api/review-requests/ answer for $owner"

  curl -fsS -u "$owner:$owner" -F "path=@$tmp/change.diff" -F basedir=/ "$api/review-requests/$id/diffs/" >/dev/null ||
    die "POST /api/review-requests/$id/diffs/ as $owner failed"

  curl -fsS -u "$owner:$owner" -X PUT \
    --data-urlencode "summary=$summary" \
    --data-urlencode "description=Seeded by make rb-up for the manual rbt sandbox." \
    -d target_groups=core -d public=1 \
    "$api/review-requests/$id/draft/" >/dev/null ||
    die "PUT /api/review-requests/$id/draft/ as $owner failed"

  curl -fsS -u "$owner:$owner" -X PUT -d extra_data.mw_seed=1 "$api/review-requests/$id/" >/dev/null ||
    die "PUT /api/review-requests/$id/ (the seed marker) as $owner failed"

  echo "seed-rr: $owner review request #$id published"
  rm -rf "$tmp"
  trap - EXIT
}

seed dev 'Seeded: say hello politely' 'def polite():
    return "hello, nice to meet you"'
seed alice 'Seeded: alice tidies hello' 'def tidy():
    return "hello".strip()'
