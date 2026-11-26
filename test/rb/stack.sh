#!/bin/sh
# Orchestrates the local Review Board 8.1 stack of the manual rbt sandbox (test/rb).
# Called by the thin rb-* make targets:   sh test/rb/stack.sh net|up|down|clean|smoke|attach [container...]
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
# up pulls the images missing locally (none when all four are present, so a restart works
# offline), starts, seeds (git repos, users, group, two review requests), adds the second
# hostname rb2.test, verifies the seed through the API and only then prints the summary.
# clean removes the stack, its volumes, its network and the four pulled images (never by force,
# so an image still used by a container is kept and reported); smoke removes only the images
# it pulled itself.
# attach joins the running sandbox containers (default mw-sandbox-latest and mw-sandbox-min) to the
# stack's network; make sandbox-up calls it for an online sandbox. up ends with it, and clean
# disconnects online sandboxes from the network, or keeps the network while an offline sandbox
# (network mode = the stack network) uses it.
# The internal network belongs to this script, never to compose: removing a network that
# only a stopped container is attached to would break that container's next `docker start`.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
verb=${1:-}

case "$verb" in
  net | up) P=rb-up ;;
  attach) P=sandbox ;;
  down) P=rb-down ;;
  clean) P=rb-clean ;;
  smoke) P=rb-smoke ;;
  *)
    echo "usage: sh test/rb/stack.sh net|up|down|clean|smoke|attach [container...]" >&2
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
# The compose project and its public network are fixed, never read from the environment: a
# stray RB_PROJECT in the caller's shell must not point `down -v --remove-orphans` at another
# compose project. (The smoke verb switches to its own fixed names below.)
RB_PROJECT=mw-rb
RB_PUB_NET=mw-rb-pub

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

# left_up: after a failed seeding step the persistent stack stays up for inspection (the
# smoke stack is removed by its own trap).
left_up() {
  [ "$verb" != up ] || say "the stack is left up for inspection; make rb-clean starts over"
}

# seed_step DESCRIPTION CMD...: run silently; on failure show the command's own output, then
# `<verb>: seeding failed: DESCRIPTION`, and leave the stack up for inspection.
seed_step() {
  desc=$1
  shift
  qout=$(mktemp)
  if "$@" >"$qout" 2>&1; then
    rm -f "$qout"
  else
    cat "$qout" >&2
    rm -f "$qout"
    say "seeding failed: $desc"
    left_up
    exit 1
  fi
}

# image_digref REF: the repository@sha256:... form of a pinned ref (the :tag part dropped), so
# an image removal drops only the digest reference and leaves a developer's own tag alone.
image_digref() {
  r=${1%@*}
  case "${r##*/}" in *:*) r=${r%:*} ;; esac
  printf '%s@%s\n' "$r" "${1#*@}"
}

image_refs() {
  seen=
  for ref in "$RB_IMAGE" "$RB_DB_IMAGE" "$RB_MEMCACHED_IMAGE" "$RB_NGINX_IMAGE"; do
    case " $seen " in *" $ref "*) continue ;; esac
    seen="$seen $ref"
    printf '%s\n' "$ref"
  done
}

# remove_image REF: never with -f, so Docker refuses an image any container still uses.
remove_image() {
  dk image inspect "$1" >/dev/null 2>&1 || return 0
  rerr=$(dk image rm "$(image_digref "$1")" 2>&1 >/dev/null) && {
    say "removed image $1"
    return 0
  }
  case "$rerr" in
    *"in use"* | *"being used"* | *"used by"*) say "kept image $1 (in use)" ;;
    *) say "kept image $1 (docker said: $(printf '%s' "$rerr" | head -n 1))" ;;
  esac
}

remove_images() {
  for ref in $(image_refs); do remove_image "$ref"; done
}

# attach_one PREFIX NAME: join a running sandbox to the stack network. Sets ATTACH_RUNNING=1 for
# every running container it looked at. Stopped or missing containers are skipped.
ATTACH_RUNNING=0
attach_one() {
  apfx=$1
  aname=$2
  [ "$(dk container inspect -f '{{.State.Running}}' "$aname" 2>/dev/null)" = true ] || return 0
  ATTACH_RUNNING=1
  amode=$(dk container inspect -f '{{.HostConfig.NetworkMode}}' "$aname")
  case "$amode" in
    none)
      echo "sandbox $aname is offline from an older make (network none); make sandbox-reset SANDBOX_LANE=${aname#mw-sandbox-} SANDBOX_NET=0 puts it on $RB_NET" >&2
      return 0
      ;;
    "$RB_NET") return 0 ;;
  esac
  case " $(dk container inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' "$aname") " in
    *" $RB_NET "*) return 0 ;;
  esac
  dk network connect "$RB_NET" "$aname" || return 1
  echo "$apfx: $aname joined $RB_NET; Review Board answers there at http://reviewboard.test/" >&2
}

# attach_all PREFIX [NAME...]: nothing happens while the stack network does not exist.
attach_all() {
  apfx=$1
  shift
  dk network inspect "$RB_NET" >/dev/null 2>&1 || return 0
  if ! net_is_ours; then
    echo "$apfx: not joining sandboxes to $RB_NET (it is not this project's internal network)" >&2
    return 0
  fi
  [ "$#" -gt 0 ] || set -- mw-sandbox-latest mw-sandbox-min
  for aname in "$@"; do attach_one "$apfx" "$aname" || return 1; done
}

# release_net: before the network is removed, disconnect the online sandboxes (their network
# mode is not the stack network) and keep the network while an offline sandbox (mode = the stack
# network, running or stopped) uses it: removing it would break that container's next start.
KEEP_NET=0
release_net() {
  dk network inspect "$RB_NET" >/dev/null 2>&1 || return 0
  net_is_ours || return 0
  for rname in $(dk ps -a --filter "label=$RB_LABEL" --format '{{.Names}}'); do
    rmode=$(dk container inspect -f '{{.HostConfig.NetworkMode}}' "$rname" 2>/dev/null) || continue
    if [ "$rmode" = "$RB_NET" ]; then
      say "kept $RB_NET: $rname (offline sandbox) uses it; make sandbox-clean SANDBOX_LANE=${rname#mw-sandbox-} removes the sandbox, make docker-clean removes everything"
      KEEP_NET=1
      continue
    fi
    case " $(dk container inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' "$rname" 2>/dev/null) " in
      *" $RB_NET "*)
        dk network disconnect "$RB_NET" "$rname" >/dev/null 2>&1 || say "could not disconnect $rname from $RB_NET"
        ;;
    esac
  done
}

# project_is_ours: every container of the compose project carries the project label. Fails safe:
# when the containers cannot be listed, the project is not treated as ours.
project_is_ours() {
  pall=$(dk ps -aq --filter "label=com.docker.compose.project=$RB_PROJECT") || return 1
  pours=$(dk ps -aq --filter "label=com.docker.compose.project=$RB_PROJECT" --filter "label=$RB_LABEL") || return 1
  [ "$(printf '%s\n' "$pall" | sort)" = "$(printf '%s\n' "$pours" | sort)" ]
}

# remove_stack: returns 1 without removing anything when the compose project holds a container
# that is not this project's (defence in depth behind the fixed project name).
remove_stack() {
  if ! project_is_ours; then
    say "refusing to remove compose project $RB_PROJECT: it holds a container without the label $RB_LABEL (or its containers cannot be listed)"
    return 1
  fi
  compose down -v --remove-orphans >/dev/null 2>&1 || true
  release_net
  if [ "$KEEP_NET" != 1 ] && dk network inspect "$RB_NET" >/dev/null 2>&1; then
    if net_is_ours; then
      dk network rm "$RB_NET" >/dev/null 2>&1 || say "kept network $RB_NET (still in use by a container)"
    else
      say "kept network $RB_NET (it is not this project's internal network)"
    fi
  fi
}

# bring_up: start (or restart) the stack and wait for it. Any failure names the cause and the
# variable to change, takes the containers down (data kept) and exits 1: nothing is left half-up and silent.
bring_up() {
  uout=$(mktemp)
  if compose up -d --wait --wait-timeout "$RB_WAIT" >"$uout" 2>&1; then
    rm -f "$uout"
    return 0
  fi
  if grep -Eqi 'port is already allocated|address already in use' "$uout"; then
    say "127.0.0.1:$RB_PORT is already in use; pick another port, for example make rb-up RB_PORT=18090"
  else
    say "Review Board did not become ready within $RB_WAIT s"
    compose ps >&2 || true
    compose logs --tail 40 reviewboard >&2 || true
  fi
  rm -f "$uout"
  # `down` without -v: the containers go, the volumes (the data) and the network stay. A plain
  # `stop` would keep an nginx container whose start failed on a taken port, and Docker then
  # starts it later without publishing the port (observed with Docker 29).
  compose down >/dev/null 2>&1 || true
  [ "$verb" != up ] || say "stopped the stack (data kept); make rb-up tries again, make rb-clean starts over"
  exit 1
}

# curl_host HOST: the web UI's API answers under the Host name through the published port.
curl_host() {
  curl -fsS -o /dev/null --max-time 10 -H "Host: $1" "http://127.0.0.1:$RB_PORT/api/"
}

# start_stack: pull, start, seed, verify. Sets SEED_DEV and SEED_ALICE (the seeded request ids).
start_stack() {
  ensure_net
  # Pull only what is missing locally: `compose pull` contacts the registry even for an image
  # that is already here, which would break an offline rb-down / rb-up restart.
  need_pull=0
  for ref in $(image_refs); do
    dk image inspect "$ref" >/dev/null 2>&1 || need_pull=1
  done
  if [ "$need_pull" = 1 ]; then
    compose pull --quiet || {
      say "cannot pull the Review Board images, Docker Hub is needed once (the first rb-up)"
      exit 1
    }
  fi
  bring_up
  # The repos volume is created root-owned; the repos must be made by the reviewboard user
  # (uid 1001), or git's ownership check refuses them when Review Board and the daemon read them.
  seed_step "chown of /repos" compose exec -T -u root reviewboard chown reviewboard:reviewboard /repos
  seed_step "seeding the git repositories" compose exec -T -u reviewboard reviewboard sh /mw-seed/seed-git.sh
  seed_step "seeding users, group and repositories" compose exec -T -u reviewboard reviewboard rb-site manage /site shell -- -c "exec(open('/mw-seed/seed.py').read())"

  # The second hostname (rb2.test) is added once; Review Board reads ALLOWED_HOSTS at start only.
  # The file is root-owned (the entrypoint writes it); nothing but rb2.test is added.
  hout=$(mktemp)
  if ! compose exec -T -u root reviewboard sh -c \
    'grep -q rb2.test /site/conf/settings_local.py || { printf "\nALLOWED_HOSTS += [\"rb2.test\"]\n" >>/site/conf/settings_local.py && echo appended; }' >"$hout" 2>&1; then
    cat "$hout" >&2
    rm -f "$hout"
    say "seeding failed: adding rb2.test to ALLOWED_HOSTS"
    exit 1
  fi
  if grep -qx appended "$hout"; then
    rm -f "$hout"
    seed_step "restarting Review Board for rb2.test" compose restart reviewboard
    bring_up
  else
    rm -f "$hout"
  fi

  seed_step "seeding the review requests" compose exec -T -u reviewboard reviewboard sh /mw-seed/seed-rr.sh
  vout=$(mktemp)
  if ! compose exec -T -u reviewboard reviewboard python3 /mw-seed/verify-seed.py >"$vout" 2>&1; then
    cat "$vout" >&2
    rm -f "$vout"
    say "seeding failed: the seed check"
    left_up
    exit 1
  fi
  SEED_DEV=$(sed -n 's/^seed ok: dev=\([0-9][0-9]*\) alice=\([0-9][0-9]*\)$/\1/p' "$vout" | head -n 1)
  SEED_ALICE=$(sed -n 's/^seed ok: dev=\([0-9][0-9]*\) alice=\([0-9][0-9]*\)$/\2/p' "$vout" | head -n 1)
  if [ -z "$SEED_DEV" ] || [ -z "$SEED_ALICE" ]; then
    cat "$vout" >&2
    rm -f "$vout"
    say "seeding failed: the seed check printed no 'seed ok' line"
    exit 1
  fi
  rm -f "$vout"

  # Both hostnames through the published port (a restart can need a moment to serve again).
  for host in reviewboard.test rb2.test; do
    n=0
    until curl_host "$host" 2>/dev/null; do
      n=$((n + 1))
      if [ "$n" -ge 30 ]; then
        say "seeding failed: http://127.0.0.1:$RB_PORT/api/ does not answer under the Host name $host"
        left_up
        exit 1
      fi
      sleep 1
    done
  done
}

# ---- verbs --------------------------------------------------------------------------
case "$verb" in
  net)
    ensure_net
    ;;
  attach)
    shift
    attach_all sandbox "$@"
    ;;
  up)
    start_stack
    echo "rb-up: seed verified"
    cat <<EOF_SUMMARY
  web UI on this Mac:   http://127.0.0.1:$RB_PORT/
  inside the sandbox:   http://reviewboard.test/   (second name: http://rb2.test/)
  demo repositories:    git://git.test/demo-core.git   git://git.test/demo-tools.git
  throwaway logins:     admin/admin (site admin)   dev/dev   alice/alice
  review group:         core
  seeded requests:      #$SEED_DEV by dev, #$SEED_ALICE by alice (not saved under any alias)
  The logins are throwaway and reachable only on 127.0.0.1 and the private network $RB_NET.
EOF_SUMMARY
    ATTACH_RUNNING=0
    attach_all rb-up mw-sandbox-latest mw-sandbox-min
    [ "$ATTACH_RUNNING" = 1 ] || say "start a sandbox with make sandbox; it joins $RB_NET by itself"
    ;;
  down)
    compose down
    ;;
  clean)
    remove_stack || exit 1
    remove_images
    ;;
  smoke)
    sout=
    serr=
    # Only the images this run pulled itself are removed afterwards: a developer's
    # already-pulled stack images stay.
    pre_present=
    for ref in $(image_refs); do
      if dk image inspect "$ref" >/dev/null 2>&1; then pre_present="$pre_present $ref"; fi
    done
    smoke_cleanup() {
      rm -f "$sout" "$serr"
      remove_stack || return 0
      for ref in $(image_refs); do
        case " $pre_present " in *" $ref "*) ;; *) remove_image "$ref" ;; esac
      done
    }
    trap smoke_cleanup EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    start_stack
    sout=$(mktemp)
    serr=$(mktemp)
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
