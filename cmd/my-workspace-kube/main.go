// Command my-workspace-kube is the kube add-on: the kubectl production guard and
// cluster switching. The logic lives in internal/kubeaddon; this is the
// entrypoint.
package main

import (
	"os"

	"my-workspace/internal/kubeaddon"
	"my-workspace/pkg/addonsdk"
)

var version = "dev"

func main() {
	os.Exit(addonsdk.MainFull(kubeaddon.Manifest(version), kubeaddon.Handlers()))
}
