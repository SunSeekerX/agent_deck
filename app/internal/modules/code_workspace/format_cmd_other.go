//go:build !windows

package codews

import "os/exec"

func hideFormatCmdWindow(_ *exec.Cmd) {}
