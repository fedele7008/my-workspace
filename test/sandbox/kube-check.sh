#!/bin/sh
# kube-check.sh: the machine check every lane of the manual sandbox runs for the
# local Kubernetes clusters. Run it inside a FRESH sandbox container, as dev:
#   sh ~/my-workspace/test/sandbox/kube-check.sh [--install]
# --install builds and installs my-workspace and the kube add-on first, the way
# test/sandbox/README.md does; without it, they must be installed already (the
# min lane installs them through the embedded installer).
# It prints one "kube-check: ok ..." line per passing check, stops at the first
# failure with "kube-check: FAIL <check>: <detail>" (exit 1) and ends with
# "kube-check: OK". Usage errors and a sandbox that is not fresh exit 2.
set -eu

INSTALL=0
case ${1:-} in
"") ;;
--install) INSTALL=1 ;;
*)
	echo "usage: kube-check.sh [--install]" >&2
	exit 2
	;;
esac
[ $# -le 1 ] || {
	echo "usage: kube-check.sh [--install]" >&2
	exit 2
}

KS=$HOME/kube-sandbox
KC=/usr/local/bin/kubectl
CFG=${XDG_CONFIG_HOME:-$HOME/.config}/my-workspace

# Shared by this script and the bash snippet of check 5.
HELPERS='
ok() { printf "kube-check: ok %s\n" "$*"; }
fail() {
	printf "kube-check: FAIL %s: %s\n" "$1" "$2" >&2
	if [ -n "${3:-}" ] && [ -f "$3" ]; then tail -n 15 "$3" >&2; fi
	exit 1
}
one() { printf "%s" "$*" | tr "\n" " " | cut -c1-160; }
'
eval "$HELPERS"

if [ "$(id -u)" -eq 0 ] || [ -e "$KS" ] || [ -e "$CFG/kube.yaml" ]; then
	echo "kube-check: needs a fresh sandbox (make sandbox-reset)" >&2
	exit 2
fi

T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT

# ---- 1. install and turn the add-on on ----------------------------------------------

if [ "$INSTALL" -eq 1 ]; then
	(
		cd "$HOME/my-workspace"
		CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/...
		mkdir -p "$HOME/.local/bin" "$HOME/.local/lib/my-workspace/addons"
		install -m 0755 bin/my-workspace "$HOME/.local/bin/"
		install -m 0755 bin/my-workspace-repo "$HOME/.local/lib/my-workspace/addons/"
		install -m 0755 bin/my-workspace-kube "$HOME/.local/lib/my-workspace/addons/"
	) >"$T/install.log" 2>&1 || {
		tail -n 15 "$T/install.log" >&2
		fail install "build or install failed"
	}
	ok "built and installed my-workspace and the kube add-on"
fi
command -v my-workspace >/dev/null 2>&1 || fail install "my-workspace is not installed (use --install)"
[ -e "$CFG/config.yaml" ] || my-workspace config init >/dev/null </dev/null ||
	fail "config init" "my-workspace config init failed"
my-workspace addons enable kube --yes --allow-shadow kubectl >"$T/enable.log" 2>&1 </dev/null || {
	tail -n 15 "$T/enable.log" >&2
	fail "addons enable kube" "exit $?"
}
ok "kube add-on is enabled"

# ---- helpers for the cluster checks -----------------------------------------------------

pidsnap() { cat "$KS"/state/run/*.pid 2>/dev/null | tr '\n' ' '; }
expect_pods() { # CLUSTER COUNT
	_nodes=$("$KC" --kubeconfig "$KS/$1.yaml" get nodes --no-headers 2>&1) ||
		fail "get nodes $1" "$(one "$_nodes")"
	_ready=$(printf '%s\n' "$_nodes" | awk '$2=="Ready"' | wc -l | tr -d ' ')
	[ "$_ready" -eq 2 ] || fail "nodes $1" "$_ready Ready nodes, want 2: $(one "$_nodes")"
	_pods=$("$KC" --kubeconfig "$KS/$1.yaml" get pods -A --no-headers 2>&1) ||
		fail "get pods $1" "$(one "$_pods")"
	_run=$(printf '%s\n' "$_pods" | awk '$4=="Running"' | wc -l | tr -d ' ')
	_all=$(printf '%s\n' "$_pods" | grep -c . || true)
	[ "$_run" -eq "$2" ] && [ "$_all" -eq "$2" ] ||
		fail "pods $1" "$_run Running of $_all pods, want $2: $(one "$_pods")" "$KS/logs/$1-controller-manager.log"
}
no_leftovers() { # LABEL
	_left=$(pgrep -u "$(id -u)" -f '^/usr/local/lib/mw-sandbox-kube/' 2>/dev/null || true)
	[ -z "$_left" ] || fail "$1" "processes are still running: $(one "$_left")"
	_ports=$(ss -ltn 2>/dev/null | awk '{print $4}' | grep -E ':(2379|2380|6441|6442|6443)$' || true)
	[ -z "$_ports" ] || fail "$1" "still listening: $(one "$_ports")"
}

# ---- 2. up, and up again --------------------------------------------------------------------

mw-sandbox-kube up >"$T/up1.log" 2>&1 || {
	tail -n 15 "$T/up1.log" >&2
	fail "up" "mw-sandbox-kube up failed"
}
ok "mw-sandbox-kube up"
_before=$(pidsnap)
mw-sandbox-kube up >"$T/up2.log" 2>&1 || {
	tail -n 15 "$T/up2.log" >&2
	fail "up again" "the second mw-sandbox-kube up failed"
}
[ "$(pidsnap)" = "$_before" ] || fail "up again" "the second up changed the pid files"
ok "second up started nothing new"

# ---- 3. the three clusters ----------------------------------------------------------------------

for _n in dev staging prod; do
	_o=$("$KC" --kubeconfig "$KS/$_n.yaml" get nodes,deploy,pods -A 2>&1) ||
		fail "get all $_n" "$(one "$_o")"
done
expect_pods dev 3
ok "dev: 2 nodes Ready, 3 pods Running"
expect_pods staging 3
ok "staging: 2 nodes Ready, 3 pods Running"
expect_pods prod 7
ok "prod: 2 nodes Ready, 7 pods Running"
_all=$("$KC" --kubeconfig "$KS/all.yaml" --context prod get pods -A --no-headers 2>&1) ||
	fail "all.yaml" "$(one "$_all")"
[ "$(printf '%s\n' "$_all" | grep -c . || true)" -eq 7 ] || fail "all.yaml" "--context prod lists $(one "$_all")"
ok "all.yaml --context prod lists prod's 7 pods"

# ---- 4. ~/.kube/config ----------------------------------------------------------------------------

[ -f "$HOME/.kube/config" ] && [ ! -L "$HOME/.kube/config" ] ||
	fail "kube config copy" "~/.kube/config is not a regular file"
cmp -s "$HOME/.kube/config" "$KS/dev.yaml" || fail "kube config copy" "~/.kube/config differs from dev.yaml"
ok "~/.kube/config is a copy of dev.yaml"

# ---- 5. the kube add-on, with no terminal ---------------------------------------------------------------

BASH_SNIPPET='
export KS="$HOME/kube-sandbox"
eval "$(my-workspace init bash)"
kube add dev "$KS/dev.yaml" >/dev/null 2>&1 || fail "kube add dev" "failed"
kube add staging "$KS/staging.yaml" --copy >/dev/null 2>&1 || fail "kube add staging" "failed"
kube add prod "$KS/prod.yaml" >/dev/null 2>&1 || fail "kube add prod" "failed"
ok "kube add dev, staging (--copy) and prod"
kube prod off dev --yes >/dev/null 2>&1 || fail "kube prod off dev" "failed"
kube prod on prod >/dev/null 2>&1 || fail "kube prod on prod" "failed"
ok "kube prod off dev, kube prod on prod"
kc prod >/dev/null 2>&1 || fail "kc prod" "failed"
_p=$(NO_COLOR=1 mw_kube_prompt)
[ "$_p" = "[k8s:PROD prod]" ] || fail "prompt prod" "got [$_p]"
_o=$(kubectl get pods -A 2>&1 </dev/null) || fail "guarded read" "kubectl get pods -A: $(one "$_o")"
ok "kc prod: prompt [k8s:PROD prod], and kubectl get pods -A runs"
_pod=$(kubectl-ordinary get pods -n shop -o name | head -n 1)
_pod=${_pod#pod/}
[ -n "$_pod" ] || fail "prod pod" "no pod in the shop namespace"
_err=$(kubectl delete pod -n shop "$_pod" 2>&1 >/dev/null </dev/null) && _rc=0 || _rc=$?
[ "$_rc" -eq 1 ] || fail "delete refused" "exit $_rc, want 1: $(one "$_err")"
case $_err in
*"kubectl: blocked: no terminal to confirm on"*) ;;
*) fail "delete refused" "stderr was: $(one "$_err")" ;;
esac
kubectl-ordinary get pod -n shop "$_pod" >/dev/null 2>&1 || fail "delete refused" "the pod $_pod is gone"
ok "prod: delete without a terminal blocked, pod kept"
kc dev >/dev/null 2>&1 || fail "kc dev" "failed"
_p=$(NO_COLOR=1 mw_kube_prompt)
[ "$_p" = "[k8s:dev]" ] || fail "prompt dev" "got [$_p]"
_dp=$(kubectl get pods -n shop -o name | head -n 1)
_dp=${_dp#pod/}
[ -n "$_dp" ] || fail "dev pod" "no pod in the shop namespace"
kubectl delete pod -n shop "$_dp" >/dev/null 2>&1 </dev/null || fail "dev delete" "the delete on dev failed"
_i=0
while :; do
	_list=$(kubectl get pods -A --no-headers 2>&1)
	_run=$(printf "%s\n" "$_list" | awk "\$4==\"Running\"" | wc -l | tr -d " ")
	if [ "$_run" -eq 3 ] && ! printf "%s\n" "$_list" | grep -q " $_dp "; then break; fi
	_i=$((_i + 1))
	[ "$_i" -le 30 ] || fail "dev delete" "after 30 s: $(one "$_list")"
	sleep 1
done
ok "dev: delete runs at once and the deployment brings a replacement"
kc dev --global >/dev/null 2>&1 || fail "kc dev --global" "failed"
[ -L "$HOME/.kube/config" ] && [ "$(readlink "$HOME/.kube/config")" = "$KS/dev.yaml" ] ||
	fail "kc dev --global" "~/.kube/config is not a link to dev.yaml"
_b=$(ls "$HOME/.kube/" | grep -c "^config.mw-backup-" || true)
[ "$_b" -eq 1 ] || fail "kc dev --global" "$_b backup files, want 1"
ok "kc dev --global: link to dev.yaml, one backup kept"
'
setsid -w bash -c "$HELPERS
$BASH_SNIPPET" </dev/null || exit 1

# ---- 6. the prompt in zsh and fish ------------------------------------------------------------------------

_z=$(zsh -c 'eval "$(my-workspace init zsh)"; kc prod >/dev/null 2>&1; NO_COLOR=1 mw_kube_prompt' 2>&1 </dev/null) ||
	fail "prompt zsh" "$(one "$_z")"
[ "$_z" = "[k8s:PROD prod]" ] || fail "prompt zsh" "got [$(one "$_z")]"
ok "zsh: prompt [k8s:PROD prod]"
_f=$(fish -c 'my-workspace init fish | source; kc prod >/dev/null 2>&1; NO_COLOR=1 mw_kube_prompt' 2>&1 </dev/null) ||
	fail "prompt fish" "$(one "$_f")"
[ "$_f" = "[k8s:PROD prod]" ] || fail "prompt fish" "got [$(one "$_f")]"
ok "fish: prompt [k8s:PROD prod]"

# ---- 7. down ----------------------------------------------------------------------------------------------------

mw-sandbox-kube down >"$T/down1.log" 2>&1 || {
	tail -n 15 "$T/down1.log" >&2
	fail "down" "mw-sandbox-kube down failed"
}
no_leftovers "down"
ok "down left no process and no listener"

# ---- 8. up again: the objects and the certificates are kept ------------------------------------------------------

mw-sandbox-kube up >"$T/up3.log" 2>&1 || {
	tail -n 15 "$T/up3.log" >&2
	fail "up after down" "mw-sandbox-kube up failed"
}
_d=$("$KC" --kubeconfig "$KS/prod.yaml" get deploy -A --no-headers 2>&1 | awk '{print $2}' | sort | tr '\n' ' ')
[ "$_d" = "api billing web " ] || fail "up after down" "prod deployments: $(one "$_d")"
_c=$("$KC" --kubeconfig "$CFG/kube/staging.yaml" get nodes --no-headers 2>&1) ||
	fail "up after down" "the --copy kubeconfig no longer works: $(one "$_c")"
ok "up after down: prod objects and --copy kubeconfig kept"

# ---- 9. down again --------------------------------------------------------------------------------------------------

mw-sandbox-kube down >"$T/down2.log" 2>&1 || {
	tail -n 15 "$T/down2.log" >&2
	fail "final down" "mw-sandbox-kube down failed"
}
no_leftovers "final down"
ok "final down left no process and no listener"
echo "kube-check: OK"
