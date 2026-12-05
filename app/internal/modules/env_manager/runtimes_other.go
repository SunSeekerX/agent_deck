//go:build !windows

package envmgr

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
)

// ManagedRuntimesRoot 返回当前运行模式下的托管运行时目录（便携/开发/自定义收口至 <DataRoot>/runtimes）
func ManagedRuntimesRoot() string {
	return appcfg.ManagedRuntimesDir()
}

// DiscoverRuntimeGroups 在非 Windows 平台探测主要语言运行时（用于跨平台开发与测试）
func DiscoverRuntimeGroups(ctx context.Context, _ envscan.Environment, _ WinEnvState, _ []string) []RuntimeGroup {
	specs := []struct {
		id, name, cmd, arg, verify, docs string
	}{
		{"node", "Node.js", "node", "--version", "node -v", "https://nodejs.org/en/download"},
		{"java", "Java (JDK)", "java", "-version", "java -version", "https://adoptium.net"},
		{"python", "Python", "python3", "--version", "python3 --version", "https://www.python.org/downloads/"},
		{"go", "Go", "go", "version", "go version", "https://go.dev/dl/"},
		{"rust", "Rust (rustup)", "rustc", "--version", "rustc --version", "https://rustup.rs"},
	}
	var out []RuntimeGroup
	for _, sp := range specs {
		g := RuntimeGroup{
			ID:             sp.id,
			Name:           sp.name,
			Category:       "language",
			SupportsRemote: true,
			VerifyCmd:      sp.verify,
			DocsURL:        sp.docs,
		}
		if p, err := exec.LookPath(sp.cmd); err == nil {
			ver := ""
			if raw, rerr := runCmd(ctx, 2*time.Second, p, sp.arg); rerr == nil || strings.TrimSpace(raw) != "" {
				ver = ExtractVersion(raw)
			}
			g.ActiveVersion = ver
			g.ActivePath = p
			g.Versions = append(g.Versions, RuntimeVersion{
				ID:         sp.id + ":system",
				RuntimeID:  sp.id,
				Version:    ver,
				Label:      sp.name + " " + ver,
				Source:     "system",
				RootDir:    filepath.Dir(filepath.Dir(p)),
				BinDir:     filepath.Dir(p),
				Executable: p,
				Active:     true,
				InPath:     true,
			})
		}
		out = append(out, g)
	}
	return out
}

// SwitchRuntimeVersion 在非 Windows 平台返回不支持错误
func SwitchRuntimeVersion(_ context.Context, _ RuntimeVersion, _ string) (EnvMutationResult, error) {
	return EnvMutationResult{}, i18n.NewError("t_err_envmgr_switch_windows_only", "Direct runtime switching is currently supported on Windows", nil, nil)
}

// UninstallRuntimeVersion 在非 Windows 平台返回不支持错误
func UninstallRuntimeVersion(_ context.Context, _ RuntimeVersion) error {
	return i18n.NewError("t_err_envmgr_uninstall_unsupported", "Uninstall is currently supported for managed versions on Windows", nil, nil)
}
