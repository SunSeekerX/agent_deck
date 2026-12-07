//go:build windows

package registry

import (
	"os"
	"path/filepath"
	"testing"

	envscan "agent_deck/internal/core/env"
)

func TestRefreshAgentDesktopVersionsBatchLazyRegistrySnapshot(t *testing.T) {
	t.Parallel()
	electronDir := t.TempDir()
	pkgDir := filepath.Join(electronDir, "resources", "app")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "package.json"), []byte(`{"version":"2.4.1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	electronExe := filepath.Join(electronDir, "Cursor.exe")

	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows}
	agents := []DiscoveredAgent{
		// 1. 未安装 -> 跳过
		{Key: "win:uninstalled", Env: winEnv, Installed: false, HasDesktopApp: true, Spec: AgentSpec{ID: "zed", Category: "IDE"}, AppExePath: `C:\Missing\Zed.exe`},
		// 2. IDE 插件 -> 跳过
		{Key: "win:cline", Env: winEnv, Installed: true, HasDesktopApp: true, InstallKind: InstallKindExtension, Spec: AgentSpec{ID: "cline", Category: "Extension"}, AppExePath: `C:\VSCode\Code.exe`},
		// 3. Electron package.json 命中 -> 不应触发注册表扫描
		{Key: "win:cursor", Env: winEnv, Installed: true, HasDesktopApp: true, Spec: AgentSpec{ID: "cursor", Category: "IDE"}, AppExePath: electronExe},
	}

	snapBuilds := 0
	refreshAgentDesktopVersionsBatchWith(agents, func() *installedDesktopSnapshot {
		snapBuilds++
		return &installedDesktopSnapshot{verByExeName: map[string]string{}}
	})
	if snapBuilds != 0 {
		t.Fatalf("expected 0 registry snapshots when Electron package.json satisfies all eligible apps, got %d", snapBuilds)
	}
	if agents[2].AppVersion != "2.4.1" {
		t.Fatalf("expected Electron package.json version 2.4.1, got %q", agents[2].AppVersion)
	}

	// 增加两个无法从 package.json 解析版本的桌面应用：整个批次最多只构建一次共享注册表快照
	agents = append(agents,
		DiscoveredAgent{Key: "win:zed", Env: winEnv, Installed: true, HasDesktopApp: true, Spec: AgentSpec{ID: "zed", Category: "IDE"}, AppExePath: `C:\Zed\Zed.exe`},
		DiscoveredAgent{Key: "win:goose", Env: winEnv, Installed: true, HasDesktopApp: true, Spec: AgentSpec{ID: "goose", Category: "Desktop"}, AppExePath: `C:\Goose\Goose.exe`},
	)
	refreshAgentDesktopVersionsBatchWith(agents, func() *installedDesktopSnapshot {
		snapBuilds++
		return &installedDesktopSnapshot{
			verByExeName: map[string]string{
				"zed.exe":   "0.190.0",
				"goose.exe": "1.3.0",
			},
		}
	})
	if snapBuilds != 1 {
		t.Fatalf("expected at most 1 lazy shared registry snapshot across batch, got %d", snapBuilds)
	}
	if agents[3].AppVersion != "0.190.0" || agents[4].AppVersion != "1.3.0" {
		t.Fatalf("expected registry fallback versions populated, got zed=%q goose=%q", agents[3].AppVersion, agents[4].AppVersion)
	}
}
