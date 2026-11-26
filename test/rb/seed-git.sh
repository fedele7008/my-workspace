#!/bin/sh
# Seeds two bare demo repositories into /repos (run as user reviewboard inside the
# reviewboard container, see test/rb/stack.sh). Idempotent and repairable: a repository that
# has its last branch (with-rc) is complete and skipped; anything else under that name is
# the leftover of a run that died half way and is rebuilt. Each repository is built under a
# temporary name and moved into place as the very last step, so /repos never holds a
# half-built repository from this script. SEED_REPOS and SEED_HOME exist for the tests
# (test/rb/seed_git_test.go); inside the container they keep their defaults.
#
# Default branch is master, not main: RBTools 0.6 assumes origin/master when a branch has no
# upstream. The with-rc branch commits a .reviewboardrc so the rc scenario reads naturally.
set -eu
repos=${SEED_REPOS:-/repos}
export HOME=${SEED_HOME:-/tmp/seedhome} GIT_AUTHOR_NAME=demo GIT_AUTHOR_EMAIL=demo@example.invalid GIT_COMMITTER_NAME=demo GIT_COMMITTER_EMAIL=demo@example.invalid
mkdir -p "$HOME"
w=
trap '[ -z "$w" ] || rm -rf "$w"' EXIT
for r in demo-core demo-tools; do
  final=$repos/$r.git
  tmp=$repos/.$r.git.new
  if git -C "$final" rev-parse --verify -q refs/heads/with-rc >/dev/null 2>&1; then continue; fi
  rm -rf "$final" "$tmp"
  git init -q --bare -b master "$tmp"
  w=$(mktemp -d)
  git clone -q "$tmp" "$w"
  cd "$w"
  git checkout -q -b master
  printf '# %s\n' "$r" > README.md
  printf 'def hello():\n    return "hello from %s"\n' "$r" > hello.py
  git add . && git commit -q -m "initial commit" && git push -q origin master
  git checkout -q -b with-rc
  printf 'REVIEWBOARD_URL = "http://reviewboard.test/"\nREPOSITORY = "%s"\nTRACKING_BRANCH = "origin/with-rc"\n' "$r" > .reviewboardrc
  git add . && git commit -q -m "add .reviewboardrc" && git push -q origin with-rc
  cd /
  rm -rf "$w"
  w=
  mv "$tmp" "$final"
done
