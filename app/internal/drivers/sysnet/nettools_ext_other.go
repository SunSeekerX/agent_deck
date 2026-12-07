//go:build !windows

package sysnet

import "os/exec"

func hideNetToolWindow(_ *exec.Cmd) {}
