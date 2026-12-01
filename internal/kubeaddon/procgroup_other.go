//go:build !unix

package kubeaddon

import "os/exec"

// ownGroup leaves cmd as it is: without process groups only kubectl itself
// is killed when its context ends.
func ownGroup(*exec.Cmd) {}

// killGroup does nothing without process groups.
func killGroup(*exec.Cmd) {}
