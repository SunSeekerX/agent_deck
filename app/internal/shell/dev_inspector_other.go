//go:build !windows || mygo_noinspector

package shell

import "strings"

func shouldAutoOpenDevInspector(opts Options, envDisable string) bool {
	return opts.DevMode && !opts.DisableDesktop && strings.TrimSpace(envDisable) != "1"
}

func (a *App) openDevInspectorOnce() {}
