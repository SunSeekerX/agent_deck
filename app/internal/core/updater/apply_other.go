//go:build !windows

package updater

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/kit/i18n"
)

// PrepareApplyScript 在非 Windows 环境下生成升级脚本占位，便于跨平台单元测试
func PrepareApplyScript(kind, downloadedPath, currentExePath, stageDir string) (string, error) {
	return PrepareApplyScriptWithArgs(kind, downloadedPath, currentExePath, stageDir, FilterRestartArgs(os.Args[1:]))
}

// PrepareApplyScriptWithArgs 在非 Windows 环境下生成包含透传参数的升级脚本占位
func PrepareApplyScriptWithArgs(kind, downloadedPath, currentExePath, stageDir string, launchArgs []string) (string, error) {
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return "", err
	}
	if kind == "portable_zip" {
		extractDir := filepath.Join(stageDir, "extracted")
		if err := extractZipSecure(downloadedPath, extractDir); err != nil {
			return "", err
		}
		if _, err := findExtractedAppRoot(extractDir); err != nil {
			return "", err
		}
	}
	scriptPath := filepath.Join(stageDir, "apply_update.sh")
	body := fmt.Sprintf("#!/bin/sh\n# kind=%s asset=%s target=%s args=%s\n", kind, downloadedPath, currentExePath, strings.Join(FilterRestartArgs(launchArgs), " "))
	if err := os.WriteFile(scriptPath, []byte(body), 0o700); err != nil {
		return "", err
	}
	return scriptPath, nil
}

// LaunchApplyScript 在非 Windows 环境返回不支持提示
func LaunchApplyScript(scriptPath string) error {
	return i18n.NewError("t_err_updater_windows_script_unsupported", "Automatic Windows update script execution is not supported on this platform: {path}", i18n.Args{"path": scriptPath}, nil)
}

// ValidateResetDataDir 非 Windows 平台校验数据目录安全边界
func ValidateResetDataDir(dataDir string) error {
	_, err := ValidateResetDataPlan(ResetDataPlan{DataDir: dataDir})
	return err
}

// ValidateResetDataPlan 非 Windows 平台校验重置目标路径安全边界
func ValidateResetDataPlan(plan ResetDataPlan) (ResetDataPlan, error) {
	cleaned := filepath.Clean(strings.TrimSpace(plan.DataDir))
	if strings.TrimSpace(plan.DataDir) == "" || cleaned == "" || cleaned == "." || !filepath.IsAbs(cleaned) || filepath.Dir(cleaned) == cleaned {
		return ResetDataPlan{}, i18n.NewError("t_err_updater_reset_unsafe_path", "Refusing to clear unsafe data directory: {path}", i18n.Args{"path": plan.DataDir}, nil)
	}
	cleanedCfg := ""
	if rawCfg := strings.TrimSpace(plan.ConfigFile); rawCfg != "" {
		c := filepath.Clean(rawCfg)
		if !filepath.IsAbs(c) || filepath.Dir(c) == c {
			return ResetDataPlan{}, i18n.NewError("t_err_updater_reset_unsafe_path", "Refusing to clear unsafe data directory: {path}", i18n.Args{"path": rawCfg}, nil)
		}
		cleanedCfg = c
	}
	return ResetDataPlan{DataDir: cleaned, ConfigFile: cleanedCfg}, nil
}

// PrepareResetDataScript 在非 Windows 环境下生成占位重置脚本，便于跨平台编译与单测
func PrepareResetDataScript(dataDir, currentExePath string) (string, error) {
	return PrepareResetDataScriptWithPlan(ResetDataPlan{DataDir: dataDir}, currentExePath, FilterRestartArgs(os.Args[1:]))
}

// PrepareResetDataScriptWithConfig 在非 Windows 环境下生成包含独立配置文件路径的占位重置脚本
func PrepareResetDataScriptWithConfig(dataDir, configFile, currentExePath string) (string, error) {
	return PrepareResetDataScriptWithPlan(ResetDataPlan{DataDir: dataDir, ConfigFile: configFile}, currentExePath, FilterRestartArgs(os.Args[1:]))
}

// PrepareResetDataScriptWithArgs 在非 Windows 环境下生成包含透传参数的占位重置脚本
func PrepareResetDataScriptWithArgs(dataDir, currentExePath string, launchArgs []string) (string, error) {
	return PrepareResetDataScriptWithPlan(ResetDataPlan{DataDir: dataDir}, currentExePath, launchArgs)
}

// PrepareResetDataScriptWithPlan 在非 Windows 环境下生成包含数据目录与配置文件路径的占位重置脚本
func PrepareResetDataScriptWithPlan(plan ResetDataPlan, currentExePath string, launchArgs []string) (string, error) {
	validPlan, err := ValidateResetDataPlan(plan)
	if err != nil {
		return "", err
	}
	stageDir, err := os.MkdirTemp("", "agent_deck_reset_*")
	if err != nil {
		return "", err
	}
	scriptPath := filepath.Join(stageDir, "reset_and_relaunch.sh")
	body := fmt.Sprintf("#!/bin/sh\n# dataDir=%s configFile=%s target=%s args=%s\n", validPlan.DataDir, validPlan.ConfigFile, currentExePath, strings.Join(FilterRestartArgs(launchArgs), " "))
	if err := os.WriteFile(scriptPath, []byte(body), 0o700); err != nil {
		return "", err
	}
	return scriptPath, nil
}
