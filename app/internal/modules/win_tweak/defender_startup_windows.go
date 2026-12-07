//go:build windows

package wintweak

import (
	"context"
	"errors"
	"fmt"
	"strings"

	winreg "golang.org/x/sys/windows/registry"
)

const (
	defenderExclusionsRegPath       = `SOFTWARE\Microsoft\Windows Defender\Exclusions\Paths`
	defenderPolicyExclusionsRegPath = `SOFTWARE\Policies\Microsoft\Windows Defender\Exclusions\Paths`

	dsRegHKCURunSubPath         = `Software\Microsoft\Windows\CurrentVersion\Run`
	dsRegHKCUDisabledRunSubPath = `Software\Microsoft\Windows\CurrentVersion\AgentDeck_DisabledRun`
	dsRegHKLMRunSubPath         = `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`
	dsRegHKLMDisabledRunSubPath = `SOFTWARE\Microsoft\Windows\CurrentVersion\AgentDeck_DisabledRun`
)

func dsReadRegValueNames(root winreg.Key, keyPath string) ([]string, error) {
	k, err := winreg.OpenKey(root, keyPath, winreg.QUERY_VALUE)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	names, err := k.ReadValueNames(-1)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if trimmed := strings.TrimSpace(n); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out, nil
}

func dsListDefenderExclusionsPlatform(_ context.Context) DefenderExclusionState {
	primaryPaths, primaryErr := dsReadRegValueNames(winreg.LOCAL_MACHINE, defenderExclusionsRegPath)
	policyPaths, policyErr := dsReadRegValueNames(winreg.LOCAL_MACHINE, defenderPolicyExclusionsRegPath)
	return mergeDefenderExclusionReads(primaryPaths, primaryErr, policyPaths, policyErr)
}

func dsListStartupRegistryItemsPlatform(ctx context.Context) []StartupItem {
	sources := []struct {
		rootKey winreg.Key
		subPath string
		baseKey string
		scope   StartupScope
		enabled bool
	}{
		{winreg.CURRENT_USER, dsRegHKCURunSubPath, dsRegHKCURun, StartupScopeUser, true},
		{winreg.CURRENT_USER, dsRegHKCUDisabledRunSubPath, dsRegHKCURun, StartupScopeUser, false},
		{winreg.LOCAL_MACHINE, dsRegHKLMRunSubPath, dsRegHKLMRun, StartupScopeMachine, true},
		{winreg.LOCAL_MACHINE, dsRegHKLMDisabledRunSubPath, dsRegHKLMRun, StartupScopeMachine, false},
	}

	var items []StartupItem
	for _, src := range sources {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		k, err := winreg.OpenKey(src.rootKey, src.subPath, winreg.QUERY_VALUE)
		if err != nil {
			continue
		}
		names, rerr := k.ReadValueNames(-1)
		if rerr != nil {
			_ = k.Close()
			continue
		}
		for _, name := range names {
			trimmedName := strings.TrimSpace(name)
			if trimmedName == "" || trimmedName == "(Default)" || trimmedName == "(默认)" {
				continue
			}
			val, valType, verr := k.GetStringValue(name)
			if verr != nil || (valType != winreg.SZ && valType != winreg.EXPAND_SZ) {
				continue
			}
			items = append(items, StartupItem{
				ID:          fmt.Sprintf("reg:%s:%s", src.scope, strings.ToLower(trimmedName)),
				Name:        trimmedName,
				Command:     strings.TrimSpace(val),
				Location:    src.baseKey,
				Scope:       src.scope,
				Source:      StartupSourceRegistryRun,
				Enabled:     src.enabled,
				RegistryKey: src.baseKey,
			})
		}
		_ = k.Close()
	}
	return items
}

func dsToggleStartupRegistryDirectPlatform(item StartupItem, enabled bool) (bool, error) {
	// 非管理员下的 HKLM 必须走单次 UAC 提权 PowerShell 路径，不在此处拦截
	if item.Scope == StartupScopeMachine && !IsProcessElevated() {
		return false, nil
	}
	name := strings.TrimSpace(item.Name)
	if name == "" || strings.ContainsAny(name, "\r\n\x00") {
		return true, fmt.Errorf("invalid startup registry value name")
	}
	if strings.ContainsAny(item.Command, "\r\n\x00") {
		return true, fmt.Errorf("invalid startup command")
	}

	rootKey := winreg.CURRENT_USER
	activePath := dsRegHKCURunSubPath
	disabledPath := dsRegHKCUDisabledRunSubPath
	if item.Scope == StartupScopeMachine {
		rootKey = winreg.LOCAL_MACHINE
		activePath = dsRegHKLMRunSubPath
		disabledPath = dsRegHKLMDisabledRunSubPath
	}

	srcPath, dstPath := activePath, disabledPath
	if enabled {
		srcPath, dstPath = disabledPath, activePath
	}
	return true, dsMoveStartupRegValue(rootKey, srcPath, dstPath, name, item.Command)
}

func dsMoveStartupRegValue(rootKey winreg.Key, srcPath, dstPath, valueName, fallbackCommand string) error {
	val := fallbackCommand
	valType := uint32(winreg.SZ)

	if sk, err := winreg.OpenKey(rootKey, srcPath, winreg.QUERY_VALUE); err == nil {
		if existing, vt, verr := sk.GetStringValue(valueName); verr == nil {
			val = existing
			if vt == winreg.EXPAND_SZ {
				valType = winreg.EXPAND_SZ
			}
		}
		_ = sk.Close()
	}

	if val != "" {
		dk, _, err := winreg.CreateKey(rootKey, dstPath, winreg.SET_VALUE)
		if err != nil {
			return err
		}
		var werr error
		if valType == winreg.EXPAND_SZ {
			werr = dk.SetExpandStringValue(valueName, val)
		} else {
			werr = dk.SetStringValue(valueName, val)
		}
		_ = dk.Close()
		if werr != nil {
			return werr
		}
	}

	if sk, err := winreg.OpenKey(rootKey, srcPath, winreg.SET_VALUE); err == nil {
		derr := sk.DeleteValue(valueName)
		_ = sk.Close()
		if derr != nil && !errors.Is(derr, winreg.ErrNotExist) {
			return derr
		}
	} else if !errors.Is(err, winreg.ErrNotExist) {
		return err
	}
	return nil
}
