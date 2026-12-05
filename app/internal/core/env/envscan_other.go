//go:build !windows

package envscan

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"agent_deck/internal/kit/i18n"
)

func discoverOS(_ bool) []Environment {
	home, _ := os.UserHomeDir()
	xdgConfig := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if xdgConfig == "" && home != "" {
		xdgConfig = filepath.Join(home, ".config")
	}
	xdgData := strings.TrimSpace(os.Getenv("XDG_DATA_HOME"))
	if xdgData == "" && home != "" {
		xdgData = filepath.Join(home, ".local", "share")
	}
	kind := KindLinux
	label := i18n.Lookup("t_envmgr_linux_local", "Linux Local")
	osFamily := "linux"
	osVer := ""
	pretty := "Linux"
	appData := xdgConfig
	if runtime.GOOS == "darwin" {
		kind = KindDarwin
		label = i18n.Lookup("t_envmgr_macos_local", "macOS Local")
		osFamily = "macos"
		pretty = "macOS"
		if home != "" {
			appData = filepath.Join(home, "Library", "Application Support")
		}
	} else if raw, err := os.ReadFile("/etc/os-release"); err == nil {
		rel := ParseOSRelease(string(raw))
		osFamily, osVer = ResolveOSInfo(KindLinux, "", "", "", rel)
		if rel.PrettyName != "" {
			pretty = rel.PrettyName
			label = rel.PrettyName
		}
	}
	return []Environment{
		{
			ID:           string(kind),
			Kind:         kind,
			Label:        label,
			OSFamily:     osFamily,
			OSVersion:    osVer,
			OSPrettyName: pretty,
			HomeDir:      home,
			AppDataDir:   appData,
			XDGConfigDir: xdgConfig,
			XDGDataDir:   xdgData,
			IsPrimary:    true,
			Available:    home != "",
		},
	}
}
