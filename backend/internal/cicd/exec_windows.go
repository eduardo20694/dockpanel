//go:build windows

package cicd

import "os/exec"

// killGroup: on Windows the default (kill the process) is used.
func killGroup(cmd *exec.Cmd) {}
