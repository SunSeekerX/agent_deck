//go:build !windows

package registry

import (
	"fmt"
	"os/exec"
	"strings"
)

// FindVSCodeCLI 探测非 Windows 平台的 code 命令
func FindVSCodeCLI() string {
	if p, err := exec.LookPath("code"); err == nil {
		return p
	}
	return ""
}

// OpenInVSCode 在非 Windows 平台调用 VS Code 打开目录或跳转到指定行号
func OpenInVSCode(opts VSCodeOpenOptions) error {
	target := strings.TrimSpace(opts.Path)
	if target == "" {
		return fmt.Errorf("目标路径不能为空")
	}
	codeBin := FindVSCodeCLI()
	if codeBin == "" {
		return fmt.Errorf("未检测到 VS Code (code)")
	}
	var args []string
	if opts.Line > 0 {
		args = []string{"-g", FormatVSCodeGotoArg(target, opts.Line, opts.Col)}
	} else {
		args = []string{target}
	}
	cmd := exec.Command(codeBin, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 VS Code 失败: %w", err)
	}
	return nil
}
