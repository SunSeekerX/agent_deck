//go:build !windows

package termkit

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"agent_deck/internal/core/env"
)

// InvalidateProfileDiscoveryCache 非 Windows 平台无持久化缓存，保持兼容空操作。
func InvalidateProfileDiscoveryCache() {}

// DiscoverProfiles 在非 Windows 平台探测本地默认登录 Shell
func DiscoverProfiles(envs []envscan.Environment) ([]Profile, WTSettingsMeta) {
	return DiscoverProfilesWithOptions(envs, ProfileDiscoveryOptions{
		IncludeWTFragments: true,
		IncludeVS:          true,
		IncludeOpenSSH:     true,
	})
}

// DiscoverProfilesWithOptions 在非 Windows 平台探测本地默认登录 Shell
func DiscoverProfilesWithOptions(_ []envscan.Environment, _ ProfileDiscoveryOptions) ([]Profile, WTSettingsMeta) {
	sh := defaultFallbackShell()
	osFam := "linux"
	if runtime.GOOS == "darwin" {
		osFam = "macos"
	}
	profiles := []Profile{
		{
			ID:        "builtin:default",
			Name:      filepath.Base(sh),
			Source:    "builtin",
			Kind:      "unix",
			Program:   sh,
			OSFamily:  osFam,
			IsDefault: true,
		},
	}
	return profiles, WTSettingsMeta{}
}

func defaultFallbackShell() string {
	if s := strings.TrimSpace(os.Getenv("SHELL")); s != "" {
		return s
	}
	if runtime.GOOS == "darwin" {
		return "/bin/zsh"
	}
	return "/bin/bash"
}

func fallbackDefaultProfile() Profile {
	sh := defaultFallbackShell()
	osFam := "linux"
	if runtime.GOOS == "darwin" {
		osFam = "macos"
	}
	return Profile{
		ID:        "builtin:default",
		Name:      filepath.Base(sh),
		Source:    "builtin",
		Kind:      "unix",
		Program:   sh,
		OSFamily:  osFam,
		IsDefault: true,
	}
}
