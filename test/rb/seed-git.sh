#!/bin/sh
# Seeds two bare demo repositories into /repos (run as user reviewboard inside the
# reviewboard container, see test/rb/stack.sh). Idempotent: a repository that exists is skipped.
#
# Default branch is master, not main: RBTools 0.6 assumes origin/master when a branch has no
# upstream. The with-rc branch commits a .reviewboardrc so the rc scenario reads naturally.
set -eu
export HOME=/tmp/seedhome GIT_AUTHOR_NAME=demo GIT_AUTHOR_EMAIL=demo@example.invalid GIT_COMMITTER_NAME=demo GIT_COMMITTER_EMAIL=demo@example.invalid
mkdir -p "$HOME"
for r in demo-core demo-tools; do
  [ -d /repos/$r.git ] && continue
  git init -q --bare -b master /repos/$r.git
  w=$(mktemp -d); git clone -q /repos/$r.git "$w" 2>/dev/null; cd "$w"
  git checkout -q -b master
  printf '# %s\n' "$r" > README.md
  printf 'def hello():\n    return "hello from %s"\n' "$r" > hello.py
  git add . && git commit -q -m "initial commit" && git push -q origin master
  git checkout -q -b with-rc
  printf 'REVIEWBOARD_URL = "http://reviewboard.test/"\nREPOSITORY = "%s"\nTRACKING_BRANCH = "origin/with-rc"\n' "$r" > .reviewboardrc
  git add . && git commit -q -m "add .reviewboardrc" && git push -q origin with-rc
  cd /; rm -rf "$w"
done
