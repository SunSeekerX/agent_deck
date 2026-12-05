//go:build !windows

package termemu

import (
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
)

// LocalShellOptions 描述本地终端启动参数
type LocalShellOptions struct {
	WorkDir string
	Command string
	Profile string
	Env     envscan.Environment
	Cols    int
	Rows    int
}

// OpenLocalStream 非 Windows 平台占位实现
func OpenLocalStream(_ LocalShellOptions) (Stream, error) {
	return nil, i18n.NewError("t_err_term_conpty_unsupported", "ConPTY local terminal is not supported on this platform", nil, nil)
}
