//go:build !windows

package termkit

import (
	"errors"
	"strings"
)

// ErrElevationCancelled 表示用户取消了管理员提权授权。
var ErrElevationCancelled = errors.New("elevation cancelled by user")

// ElevatedLaunchSpec 描述受管管理员提权终端窗口参数。
type ElevatedLaunchSpec struct {
	ProfileID string   `json:"profileId,omitempty"`
	Program   string   `json:"program,omitempty"`
	Args      []string `json:"args,omitempty"`
	WorkDir   string   `json:"workDir,omitempty"`
	Title     string   `json:"title,omitempty"`
}

const (
	elevateFlagMode    = "--elevated-terminal"
	elevateFlagProfile = "--profile"
	elevateFlagDir     = "--dir"
	elevateFlagTitle   = "--title"
	elevateFlagProgram = "--program"
	elevateFlagArg     = "--arg"
)

// IsCurrentProcessElevated 在非 Windows 平台返回 false。
func IsCurrentProcessElevated() bool {
	return false
}

// BuildElevatedTerminalArgs 生成安全传参切片，供 --elevated-terminal 模式无损解析。
func BuildElevatedTerminalArgs(spec ElevatedLaunchSpec) []string {
	args := make([]string, 0, 9+len(spec.Args)*2)
	args = append(args, elevateFlagMode)
	if v := sanitizeElevatedFlagValue(spec.ProfileID); v != "" {
		args = append(args, elevateFlagProfile, v)
	}
	if v := sanitizeElevatedFlagValue(spec.WorkDir); v != "" {
		args = append(args, elevateFlagDir, v)
	}
	if v := sanitizeElevatedFlagValue(spec.Title); v != "" {
		args = append(args, elevateFlagTitle, v)
	}
	if v := sanitizeElevatedFlagValue(spec.Program); v != "" {
		args = append(args, elevateFlagProgram, v)
	}
	for _, a := range spec.Args {
		args = append(args, elevateFlagArg, strings.ReplaceAll(a, "\x00", ""))
	}
	return args
}

// ParseElevatedTerminalArgs 解析 --elevated-terminal 命令行参数（兼容完整 os.Args 或 os.Args[1:]）。
func ParseElevatedTerminalArgs(args []string) (ElevatedLaunchSpec, bool) {
	var spec ElevatedLaunchSpec
	isElevatedMode := false

	for i := 0; i < len(args); i++ {
		tok := args[i]
		switch {
		case tok == elevateFlagMode:
			isElevatedMode = true
		case tok == elevateFlagProfile && i+1 < len(args):
			spec.ProfileID = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(tok, elevateFlagProfile+"="):
			spec.ProfileID = strings.TrimSpace(strings.TrimPrefix(tok, elevateFlagProfile+"="))
		case tok == elevateFlagDir && i+1 < len(args):
			spec.WorkDir = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(tok, elevateFlagDir+"="):
			spec.WorkDir = strings.TrimSpace(strings.TrimPrefix(tok, elevateFlagDir+"="))
		case tok == elevateFlagTitle && i+1 < len(args):
			spec.Title = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(tok, elevateFlagTitle+"="):
			spec.Title = strings.TrimSpace(strings.TrimPrefix(tok, elevateFlagTitle+"="))
		case tok == elevateFlagProgram && i+1 < len(args):
			spec.Program = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(tok, elevateFlagProgram+"="):
			spec.Program = strings.TrimSpace(strings.TrimPrefix(tok, elevateFlagProgram+"="))
		case tok == elevateFlagArg && i+1 < len(args):
			spec.Args = append(spec.Args, args[i+1])
			i++
		case strings.HasPrefix(tok, elevateFlagArg+"="):
			spec.Args = append(spec.Args, strings.TrimPrefix(tok, elevateFlagArg+"="))
		case tok == "--":
			if i+1 < len(args) {
				spec.Args = append(spec.Args, args[i+1:]...)
			}
			i = len(args)
		}
	}
	if !isElevatedMode {
		return ElevatedLaunchSpec{}, false
	}
	return spec, true
}

// LaunchElevatedTerminal 在非 Windows 平台返回不支持错误。
func LaunchElevatedTerminal(_ string, _ ElevatedLaunchSpec) error {
	return errors.New("elevated terminal launch is only supported on Windows")
}

func sanitizeElevatedFlagValue(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\x00", ""))
}
