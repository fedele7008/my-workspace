#!/bin/sh
# introspect.sh runs inside the gen-kube-oracle container (alpine:3, no network,
# read-only root, no host mount) next to the pinned kubectl it was packed with.
# It only runs kubectl and prints each output after a marker line
# "@@MW-SECTION <name>@@"; tools/kube-oracle -out parses and validates the
# stream in Go. stdout only, stderr discarded, no parsing here.
set -u
k="${0%/*}/kubectl"
HOME=/tmp
KUBECONFIG=/dev/null
KUBERC=off
KUBECTL_ACTIVE_HELP=0
export HOME KUBECONFIG KUBERC KUBECTL_ACTIVE_HELP

section() {
	printf '@@MW-SECTION %s@@\n' "$1"
}

section version
"$k" version --client -o json 2>/dev/null || exit 1
section options
"$k" options 2>/dev/null || exit 1
section complete-root
"$k" __complete "" 2>/dev/null || exit 1
for g in rollout config auth certificate set top plugin kuberc completion create; do
	section "complete-$g"
	"$k" __complete "$g" "" 2>/dev/null || exit 1
done
section help-apply
"$k" apply --help 2>/dev/null || exit 1
