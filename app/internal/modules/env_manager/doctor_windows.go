//go:build windows

package envmgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

const (
	psShellIDRegPath    = `SOFTWARE\Microsoft\PowerShell\1\ShellIds\Microsoft.PowerShell`
	psPolicyRegPath     = `SOFTWARE\Policies\Microsoft\Windows\PowerShell`
	pwshPolicyRegPath   = `SOFTWARE\Policies\Microsoft\PowerShellCore`
	psExecPolicyRegName = `HKCU\SOFTWARE\Microsoft\PowerShell\1\ShellIds\Microsoft.PowerShell\ExecutionPolicy`
)

func init() {
	appcfg.RegisterRollbackHandler(PSPolicySnapshotKind, rollbackPSPolicySnapshot, ".pspolicysnap.json")
}

// InspectPowerShellExecutionPolicy 纯 Go 零子进程读取 Windows PowerShell 5.1 与 PowerShell 7 的全部策略来源并按官方优先级裁定
func InspectPowerShellExecutionPolicy(_ context.Context) PSExecutionPolicyState {
	winMachineGPO := readGroupPolicyPSExecutionPolicy(winreg.LOCAL_MACHINE, psPolicyRegPath)
	winUserGPO := readGroupPolicyPSExecutionPolicy(winreg.CURRENT_USER, psPolicyRegPath)

	src := PSExecutionPolicySources{
		MachinePolicy: winMachineGPO,
		UserPolicy:    winUserGPO,
		ProcessPolicy: os.Getenv("PSExecutionPolicyPreference"),
		CurrentUser:   readRegPSExecutionPolicy(winreg.CURRENT_USER, psShellIDRegPath),
		LocalMachine:  readRegPSExecutionPolicy(winreg.LOCAL_MACHINE, psShellIDRegPath),
	}

	if pwshExe, err := exec.LookPath("pwsh.exe"); err == nil && strings.TrimSpace(pwshExe) != "" {
		src.PwshInstalled = true
		src.PwshMachinePolicy = readPwshGroupPolicy(winreg.LOCAL_MACHINE, winMachineGPO)
		src.PwshUserPolicy = readPwshGroupPolicy(winreg.CURRENT_USER, winUserGPO)
		if userCfg := pwshUserConfigPath(); userCfg != "" {
			if raw, err := os.ReadFile(userCfg); err == nil {
				src.PwshCurrentUser = ParsePwshConfigExecutionPolicy(raw)
			}
		}
		machineCfg := filepath.Join(filepath.Dir(pwshExe), "powershell.config.json")
		if raw, err := os.ReadFile(machineCfg); err == nil {
			src.PwshLocalMachine = ParsePwshConfigExecutionPolicy(raw)
		}
	}

	return ResolvePSExecutionPolicy(src)
}

// GetPowerShellExecutionPolicy 纯 Go 零子进程按 Microsoft 官方优先级读取 Windows PowerShell 实际有效执行策略
func GetPowerShellExecutionPolicy(ctx context.Context) string {
	return InspectPowerShellExecutionPolicy(ctx).EffectivePolicy
}

func readGroupPolicyPSExecutionPolicy(root winreg.Key, subPath string) string {
	k, err := winreg.OpenKey(root, subPath, winreg.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	if enabled, _, err := k.GetIntegerValue("EnableScripts"); err == nil && enabled == 0 {
		return "Restricted"
	}
	if raw, _, err := k.GetStringValue("ExecutionPolicy"); err == nil {
		if p, ok := NormalizePSExecutionPolicy(raw); ok && p != "Undefined" && p != "Default" {
			return p
		}
	}
	return ""
}

func readPwshGroupPolicy(root winreg.Key, fallbackWinPS string) string {
	k, err := winreg.OpenKey(root, pwshPolicyRegPath, winreg.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	if useWin, _, err := k.GetIntegerValue("UseWindowsPowerShellPolicySetting"); err == nil && useWin != 0 {
		return fallbackWinPS
	}
	if enabled, _, err := k.GetIntegerValue("EnableScripts"); err == nil && enabled == 0 {
		return "Restricted"
	}
	if raw, _, err := k.GetStringValue("ExecutionPolicy"); err == nil {
		if p, ok := NormalizePSExecutionPolicy(raw); ok && p != "Undefined" && p != "Default" {
			return p
		}
	}
	return ""
}

func readRegPSExecutionPolicy(root winreg.Key, subPath string) string {
	existed, raw := readRegPSExecutionPolicyRaw(root, subPath)
	if !existed {
		return ""
	}
	if p, ok := NormalizePSExecutionPolicy(raw); ok && p != "Undefined" && p != "Default" {
		return p
	}
	return ""
}

func readRegPSExecutionPolicyRaw(root winreg.Key, subPath string) (existed bool, raw string) {
	k, err := winreg.OpenKey(root, subPath, winreg.QUERY_VALUE)
	if err != nil {
		return false, ""
	}
	defer k.Close()
	val, _, err := k.GetStringValue("ExecutionPolicy")
	if err != nil {
		return false, ""
	}
	return true, val
}

func pwshUserConfigPath() string {
	documents, err := windows.KnownFolderPath(windows.FOLDERID_Documents, windows.KF_FLAG_DONT_VERIFY)
	if err != nil || strings.TrimSpace(documents) == "" {
		return ""
	}
	return filepath.Join(documents, "PowerShell", "powershell.config.json")
}

func preparePwshPolicyConfig(path string) (previous, updated []byte, existed bool, err error) {
	if path == "" {
		return nil, nil, false, errors.New("PowerShell user configuration path is unavailable")
	}
	previous, err = os.ReadFile(path)
	existed = err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, false, err
	}
	obj := map[string]any{}
	if existed {
		text := strings.TrimSpace(strings.TrimPrefix(string(previous), "\xef\xbb\xbf"))
		if err := json.Unmarshal([]byte(text), &obj); err != nil {
			return nil, nil, true, err
		}
		if obj == nil {
			return nil, nil, true, errors.New("powershell.config.json must contain an object")
		}
	}
	key := "Microsoft.PowerShell:ExecutionPolicy"
	for k := range obj {
		if strings.EqualFold(k, key) {
			key = k
			break
		}
	}
	obj[key] = "RemoteSigned"
	updated, err = json.MarshalIndent(obj, "", "  ")
	if err == nil {
		updated = append(updated, '\n')
	}
	return previous, updated, existed, err
}

// FixPowerShellExecutionPolicy 纯 Go 将当前用户态 PowerShell 执行策略设为 RemoteSigned（自动写前快照留档）
func FixPowerShellExecutionPolicy(ctx context.Context) error {
	_, err := FixPowerShellExecutionPolicyWithBackup(ctx, "")
	return err
}

// FixPowerShellExecutionPolicyWithBackup 在写入 HKCU ExecutionPolicy（及必要时的 pwsh 用户配置）前强制拍下可回滚快照
func FixPowerShellExecutionPolicyWithBackup(ctx context.Context, snapDir string) (appcfg.RollbackFileEntry, error) {
	state := InspectPowerShellExecutionPolicy(ctx)
	if state.BlocksScripts && state.LockedByGPO {
		return appcfg.RollbackFileEntry{}, i18n.NewError(
			"t_doctor_ps_policy_gpo_locked",
			"PowerShell execution policy ({policy}) is enforced by Group Policy ({scope}) and cannot be overridden in user scope",
			i18n.Args{"policy": state.EffectivePolicy, "scope": state.EffectiveScope},
			nil,
		)
	}
	if state.BlocksScripts && state.LockedByProcess {
		return appcfg.RollbackFileEntry{}, i18n.NewError(
			"t_doctor_ps_policy_process_locked",
			"PowerShell execution policy ({policy}) is overridden by PSExecutionPolicyPreference in the current process",
			i18n.Args{"policy": state.EffectivePolicy},
			nil,
		)
	}

	regExisted, regPrev := readRegPSExecutionPolicyRaw(winreg.CURRENT_USER, psShellIDRegPath)
	payload := PSPolicySnapshotPayload{
		Timestamp:    time.Now().UTC(),
		Summary:      "Set CurrentUser PowerShell ExecutionPolicy to RemoteSigned",
		RegKeyPath:   psExecPolicyRegName,
		RegExisted:   regExisted,
		RegPrevValue: regPrev,
		NewPolicy:    "RemoteSigned",
	}

	// pwsh 不读取 Windows PowerShell 注册表；缺少用户配置时也必须新建覆盖策略。
	var pwshUpdatedBytes []byte
	if state.PwshInstalled && (state.PwshPolicy == "Restricted" || state.PwshPolicy == "AllSigned") {
		cfgPath := pwshUserConfigPath()
		previous, updated, existed, err := preparePwshPolicyConfig(cfgPath)
		if err != nil {
			return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_doctor_ps_policy_failed", "Failed to set PowerShell execution policy ({output})", i18n.Args{"output": err.Error()}, err)
		}
		payload.PwshConfigPath, payload.PwshConfigExisted, payload.PwshConfigPrevContent = cfgPath, existed, string(previous)
		pwshUpdatedBytes = updated
	}

	snapPath, err := SavePSPolicySnapshot(snapDir, payload)
	if err != nil {
		return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_doctor_ps_policy_failed", "Failed to set PowerShell execution policy ({output})", i18n.Args{"output": err.Error()}, err)
	}

	k, _, err := winreg.CreateKey(winreg.CURRENT_USER, psShellIDRegPath, winreg.SET_VALUE)
	if err != nil {
		return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_doctor_ps_policy_failed", "Failed to set PowerShell execution policy ({output})", i18n.Args{"output": err.Error()}, err)
	}
	werr := k.SetStringValue("ExecutionPolicy", "RemoteSigned")
	_ = k.Close()
	if werr != nil {
		return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_doctor_ps_policy_failed", "Failed to set PowerShell execution policy ({output})", i18n.Args{"output": werr.Error()}, werr)
	}

	if payload.PwshConfigPath != "" && len(pwshUpdatedBytes) > 0 {
		if err := appcfg.AtomicWriteFile(payload.PwshConfigPath, pwshUpdatedBytes, 0o600); err != nil {
			// 回滚刚刚写入的注册表键，保持一致性
			if rollbackErr := applyRegPSPolicyExact(regExisted, regPrev); rollbackErr != nil {
				err = errors.Join(err, fmt.Errorf("registry rollback failed; snapshot %s: %w", snapPath, rollbackErr))
				return appcfg.RollbackFileEntry{TargetPath: psExecPolicyRegName, SnapshotPath: snapPath, ExistedBefore: true, Kind: PSPolicySnapshotKind}, err
			}
			return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_doctor_ps_policy_failed", "Failed to set PowerShell execution policy ({output})", i18n.Args{"output": err.Error()}, err)
		}
	}

	return appcfg.RollbackFileEntry{
		TargetPath:    psExecPolicyRegName,
		SnapshotPath:  snapPath,
		ExistedBefore: true,
		Kind:          PSPolicySnapshotKind,
	}, nil
}

// RestorePSPolicySnapshot 按快照精确恢复 HKCU PowerShell ExecutionPolicy（含原不存在时的删除）与 pwsh 配置
func RestorePSPolicySnapshot(snapshotPath, snapDir string) (appcfg.RollbackFileEntry, error) {
	raw, err := os.ReadFile(snapshotPath)
	if err != nil {
		return appcfg.RollbackFileEntry{}, err
	}
	var pl PSPolicySnapshotPayload
	if err := json.Unmarshal(raw, &pl); err != nil {
		return appcfg.RollbackFileEntry{}, err
	}

	curExisted, curVal := readRegPSExecutionPolicyRaw(winreg.CURRENT_USER, psShellIDRegPath)
	prePayload := PSPolicySnapshotPayload{
		Timestamp:    time.Now().UTC(),
		Summary:      "Pre-rollback PowerShell ExecutionPolicy",
		RegKeyPath:   psExecPolicyRegName,
		RegExisted:   curExisted,
		RegPrevValue: curVal,
		NewPolicy:    pl.RegPrevValue,
	}
	if pl.PwshConfigPath != "" {
		prePayload.PwshConfigPath = pl.PwshConfigPath
		if b, rerr := os.ReadFile(pl.PwshConfigPath); rerr == nil {
			prePayload.PwshConfigExisted = true
			prePayload.PwshConfigPrevContent = string(b)
		}
	}
	preSnapPath, err := SavePSPolicySnapshot(snapDir, prePayload)
	if err != nil {
		return appcfg.RollbackFileEntry{}, err
	}

	if err := applyRegPSPolicyExact(pl.RegExisted, pl.RegPrevValue); err != nil {
		return appcfg.RollbackFileEntry{}, err
	}
	if pl.PwshConfigPath != "" {
		if pl.PwshConfigExisted {
			if err := appcfg.AtomicWriteFile(pl.PwshConfigPath, []byte(pl.PwshConfigPrevContent), 0o600); err != nil {
				return appcfg.RollbackFileEntry{}, err
			}
		} else {
			if err := os.Remove(pl.PwshConfigPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return appcfg.RollbackFileEntry{}, err
			}
		}
	}

	return appcfg.RollbackFileEntry{
		TargetPath:    psExecPolicyRegName,
		SnapshotPath:  preSnapPath,
		ExistedBefore: true,
		Kind:          PSPolicySnapshotKind,
	}, nil
}

func applyRegPSPolicyExact(existed bool, val string) error {
	if !existed {
		k, err := winreg.OpenKey(winreg.CURRENT_USER, psShellIDRegPath, winreg.SET_VALUE)
		if err != nil {
			if errors.Is(err, winreg.ErrNotExist) {
				return nil
			}
			return err
		}
		defer k.Close()
		if err := k.DeleteValue("ExecutionPolicy"); err != nil && !errors.Is(err, winreg.ErrNotExist) {
			return err
		}
		return nil
	}
	k, _, err := winreg.CreateKey(winreg.CURRENT_USER, psShellIDRegPath, winreg.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue("ExecutionPolicy", val)
}

func rollbackPSPolicySnapshot(snapDir, _ string, entry appcfg.RollbackFileEntry, _ int) (appcfg.RollbackFileEntry, error) {
	return RestorePSPolicySnapshot(entry.SnapshotPath, snapDir)
}

// LocateGitBash 在 Windows 常见目录中精准查找 Git for Windows 的 bash.exe（跳过 System32/WSL）
func LocateGitBash(env envscan.Environment) string {
	if p, _ := findGitBashPath(env); p != "" {
		return p
	}
	extra := []string{
		`C:\Git\bin\bash.exe`,
		`D:\Git\bin\bash.exe`,
	}
	if local := strings.TrimSpace(env.LocalAppDataDir); local != "" {
		extra = append(extra, filepath.Join(local, "Programs", "Git", "bin", "bash.exe"))
	}
	for _, cand := range extra {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return filepath.Clean(cand)
		}
	}
	return ""
}
