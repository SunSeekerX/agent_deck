//go:build !windows

package lsp

import "os/exec"

func prepareHiddenCmd(_ *exec.Cmd) {}

type processGuard struct{}

func attachProcessGuard(_ *exec.Cmd) *processGuard { return nil }
func (g *processGuard) Close()                     {}
