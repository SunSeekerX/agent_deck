//go:build windows

package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

const (
	doctorPSShellIDRegPath    = `SOFTWARE\Microsoft\PowerShell\1\ShellIds\Microsoft.PowerShell`
	doctorPSPolicyRegPath     = `SOFTWARE\Policies\Microsoft\Windows\PowerShell`
	doctorPwshPolicyRegPath   = `SOFTWARE\Policies\Microsoft\PowerShellCore`
	doctorPSExecPolicyRegName = `HKCU\SOFTWARE\Microsoft\PowerShell\1\ShellIds\Microsoft.PowerShell\ExecutionPolicy`
	doctorWinMachineEnvPath   = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	doctorWinUserEnvPath      = `Environment`
)

var (
	doctorUser32DLL       = windows.NewLazySystemDLL("user32.dll")
	doctorSendMsgTimeoutW = doctorUser32DLL.NewProc("SendMessageTimeoutW")
	doctorShell32DLL      = windows.NewLazySystemDLL("shell32.dll")
	doctorShellExecuteExW = doctorShell32DLL.NewProc("ShellExecuteExW")
)

type doctorShellExecuteInfoW struct {
	cbSize       uint32
	fMask        uint32
	hwnd         uintptr
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     uintptr
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    uintptr
	dwHotKey     uint32
	hIcon        uintptr
	hProcess     windows.Handle
}

func hideDoctorCmdWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func doctorIsWindowsAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

func inspectDoctorPSExecutionPolicy(_ context.Context) doctorPSPolicyState {
	winMachineGPO := readDoctorGroupPolicyPS(winreg.LOCAL_MACHINE, doctorPSPolicyRegPath)
	winUserGPO := readDoctorGroupPolicyPS(winreg.CURRENT_USER, doctorPSPolicyRegPath)

	src := doctorPSPolicySources{
		MachinePolicy: winMachineGPO,
		UserPolicy:    winUserGPO,
		ProcessPolicy: os.Getenv("PSExecutionPolicyPreference"),
		CurrentUser:   readDoctorRegPS(winreg.CURRENT_USER, doctorPSShellIDRegPath),
		LocalMachine:  readDoctorRegPS(winreg.LOCAL_MACHINE, doctorPSShellIDRegPath),
	}

	if pwshExe, err := exec.LookPath("pwsh.exe"); err == nil && strings.TrimSpace(pwshExe) != "" {
		src.PwshInstalled = true
		src.PwshMachinePolicy = readDoctorPwshGroupPolicy(winreg.LOCAL_MACHINE, winMachineGPO)
		src.PwshUserPolicy = readDoctorPwshGroupPolicy(winreg.CURRENT_USER, winUserGPO)
		if userCfg := doctorPwshUserConfigPath(); userCfg != "" {
			if raw, err := os.ReadFile(userCfg); err == nil {
				src.PwshCurrentUser = parseDoctorPwshConfigPolicy(raw)
			}
		}
		machineCfg := filepath.Join(filepath.Dir(pwshExe), "powershell.config.json")
		if raw, err := os.ReadFile(machineCfg); err == nil {
			src.PwshLocalMachine = parseDoctorPwshConfigPolicy(raw)
		}
	}

	return resolveDoctorPSExecutionPolicy(src)
}

func readDoctorGroupPolicyPS(root winreg.Key, subPath string) string {
	k, err := winreg.OpenKey(root, subPath, winreg.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	if enabled, _, err := k.GetIntegerValue("EnableScripts"); err == nil && enabled == 0 {
		return "Restricted"
	}
	if raw, _, err := k.GetStringValue("ExecutionPolicy"); err == nil {
		if p, ok := normalizeDoctorPSPolicy(raw); ok && p != "Undefined" && p != "Default" {
			return p
		}
	}
	return ""
}

func readDoctorPwshGroupPolicy(root winreg.Key, fallbackWinPS string) string {
	k, err := winreg.OpenKey(root, doctorPwshPolicyRegPath, winreg.QUERY_VALUE)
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
		if p, ok := normalizeDoctorPSPolicy(raw); ok && p != "Undefined" && p != "Default" {
			return p
		}
	}
	return ""
}

func readDoctorRegPS(root winreg.Key, subPath string) string {
	existed, raw := readDoctorRegPSRaw(root, subPath)
	if !existed {
		return ""
	}
	if p, ok := normalizeDoctorPSPolicy(raw); ok && p != "Undefined" && p != "Default" {
		return p
	}
	return ""
}

func readDoctorRegPSRaw(root winreg.Key, subPath string) (existed bool, raw string) {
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

func doctorPwshUserConfigPath() string {
	documents, err := windows.KnownFolderPath(windows.FOLDERID_Documents, windows.KF_FLAG_DONT_VERIFY)
	if err != nil || strings.TrimSpace(documents) == "" {
		return ""
	}
	return filepath.Join(documents, "PowerShell", "powershell.config.json")
}

func prepareDoctorPwshPolicyConfig(path string) (previous, updated []byte, existed bool, err error) {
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

func fixDoctorPSExecutionPolicyWithBackup(ctx context.Context, snapDir string) (appcfg.RollbackFileEntry, error) {
	state := inspectDoctorPSExecutionPolicy(ctx)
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

	regExisted, regPrev := readDoctorRegPSRaw(winreg.CURRENT_USER, doctorPSShellIDRegPath)
	payload := doctorPSPolicySnapshotPayload{
		Timestamp:    time.Now().UTC(),
		Summary:      "Set CurrentUser PowerShell ExecutionPolicy to RemoteSigned",
		RegKeyPath:   doctorPSExecPolicyRegName,
		RegExisted:   regExisted,
		RegPrevValue: regPrev,
		NewPolicy:    "RemoteSigned",
	}

	var pwshUpdatedBytes []byte
	if state.PwshInstalled && (state.PwshPolicy == "Restricted" || state.PwshPolicy == "AllSigned") {
		cfgPath := doctorPwshUserConfigPath()
		previous, updated, existed, err := prepareDoctorPwshPolicyConfig(cfgPath)
		if err != nil {
			return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_doctor_ps_policy_failed", "Failed to set PowerShell execution policy ({output})", i18n.Args{"output": err.Error()}, err)
		}
		payload.PwshConfigPath, payload.PwshConfigExisted, payload.PwshConfigPrevContent = cfgPath, existed, string(previous)
		pwshUpdatedBytes = updated
	}

	snapPath, err := saveDoctorPSPolicySnapshot(snapDir, payload)
	if err != nil {
		return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_doctor_ps_policy_failed", "Failed to set PowerShell execution policy ({output})", i18n.Args{"output": err.Error()}, err)
	}

	k, _, err := winreg.CreateKey(winreg.CURRENT_USER, doctorPSShellIDRegPath, winreg.SET_VALUE)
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
			return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_doctor_ps_policy_failed", "Failed to set PowerShell execution policy ({output})", i18n.Args{"output": err.Error()}, err)
		}
	}

	return appcfg.RollbackFileEntry{
		TargetPath:    doctorPSExecPolicyRegName,
		SnapshotPath:  snapPath,
		ExistedBefore: true,
		Kind:          doctorPSPolicySnapshotKind,
	}, nil
}

func readDoctorRegEnvAll(root winreg.Key, subPath string) (map[string]string, map[string]uint32) {
	vals := map[string]string{}
	types := map[string]uint32{}
	k, err := winreg.OpenKey(root, subPath, winreg.QUERY_VALUE)
	if err != nil {
		return vals, types
	}
	defer k.Close()
	names, err := k.ReadValueNames(-1)
	if err != nil {
		return vals, types
	}
	for _, n := range names {
		if strings.TrimSpace(n) == "" {
			continue
		}
		v, vt, err := k.GetStringValue(n)
		if err != nil {
			continue
		}
		vals[n] = v
		types[n] = vt
	}
	return vals, types
}

func loadDoctorWinEnvSnapshot() doctorWinEnvSnapshot {
	userVals, _ := readDoctorRegEnvAll(winreg.CURRENT_USER, doctorWinUserEnvPath)
	machineVals, _ := readDoctorRegEnvAll(winreg.LOCAL_MACHINE, doctorWinMachineEnvPath)
	return doctorWinEnvSnapshot{
		userVals:    userVals,
		machineVals: machineVals,
		isAdmin:     doctorIsWindowsAdmin(),
		loaded:      true,
	}
}

func scanDoctorWinEnvConflicts(targetID string) []envConflictItem {
	return scanDoctorWinEnvConflictsFromSnapshot(targetID, loadDoctorWinEnvSnapshot())
}

func scanDoctorWinEnvConflictsFromSnapshot(targetID string, snap doctorWinEnvSnapshot) []envConflictItem {
	if !snap.loaded {
		snap = loadDoctorWinEnvSnapshot()
	}
	target := strings.ToLower(strings.TrimSpace(targetID))
	isAdmin := snap.isAdmin

	var out []envConflictItem
	scanMap := func(scope doctorEnvScope, m map[string]string) {
		for name, val := range m {
			upper := strings.ToUpper(strings.TrimSpace(name))
			rule, ok := doctorConflictAllowlist[upper]
			if !ok {
				continue
			}
			if target != "" && target != "all" && !doctorContainsTarget(rule.targets, target) {
				continue
			}
			masked := val
			if doctorIsSensitiveEnvName(name) {
				masked = doctorMaskEnvValue(val)
			}
			out = append(out, envConflictItem{
				Scope:        scope,
				Name:         name,
				MaskedValue:  masked,
				Targets:      append([]string(nil), rule.targets...),
				Reason:       rule.reason,
				IsPreference: rule.isPreference,
				RequiresUAC:  scope == doctorScopeMachine && !isAdmin,
			})
		}
	}
	scanMap(doctorScopeUser, snap.userVals)
	scanMap(doctorScopeMachine, snap.machineVals)
	sortDoctorConflicts(out)
	return out
}

func readDoctorWinEnvVar(name string) string {
	return readDoctorWinEnvVarFromSnapshot(name, loadDoctorWinEnvSnapshot())
}

func readDoctorWinEnvVarFromSnapshot(name string, snap doctorWinEnvSnapshot) string {
	if !snap.loaded {
		snap = loadDoctorWinEnvSnapshot()
	}
	for k, v := range snap.userVals {
		if strings.EqualFold(k, name) {
			return strings.TrimSpace(v)
		}
	}
	for k, v := range snap.machineVals {
		if strings.EqualFold(k, name) {
			return strings.TrimSpace(v)
		}
	}
	return strings.TrimSpace(os.Getenv(name))
}

func locateDoctorGitBash(env envscan.Environment) string {
	candidates := []string{
		`C:\Program Files\Git\bin\bash.exe`,
		`C:\Program Files\Git\usr\bin\bash.exe`,
		`C:\Program Files (x86)\Git\bin\bash.exe`,
		`C:\Git\bin\bash.exe`,
		`D:\Git\bin\bash.exe`,
	}
	if local := strings.TrimSpace(env.LocalAppDataDir); local != "" {
		candidates = append(candidates, filepath.Join(local, "Programs", "Git", "bin", "bash.exe"))
	}
	if gitExe, err := exec.LookPath("git.exe"); err == nil && gitExe != "" {
		gitRoot := filepath.Dir(filepath.Dir(gitExe))
		candidates = append([]string{
			filepath.Join(gitRoot, "bin", "bash.exe"),
			filepath.Join(gitRoot, "usr", "bin", "bash.exe"),
		}, candidates...)
	}
	for _, cand := range candidates {
		if doctorFileExists(cand) {
			return filepath.Clean(cand)
		}
	}
	return ""
}

func detectDoctorMissingUserPathDirs(env envscan.Environment) []doctorMissingPathDir {
	return detectDoctorMissingUserPathDirsFromSnapshot(env, loadDoctorWinEnvSnapshot())
}

func detectDoctorMissingUserPathDirsFromSnapshot(env envscan.Environment, snap doctorWinEnvSnapshot) []doctorMissingPathDir {
	if !snap.loaded {
		snap = loadDoctorWinEnvSnapshot()
	}
	var rawPath string
	for k, v := range snap.machineVals {
		if strings.EqualFold(k, "Path") {
			rawPath += ";" + v
		}
	}
	for k, v := range snap.userVals {
		if strings.EqualFold(k, "Path") {
			rawPath += ";" + v
		}
	}
	inPathSet := map[string]bool{}
	for _, seg := range strings.Split(rawPath, ";") {
		norm := strings.ToLower(strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(os.ExpandEnv(seg)), "/", `\`), `\`))
		if norm != "" {
			inPathSet[norm] = true
		}
	}
	var out []doctorMissingPathDir
	checkDir := func(id, dir string) {
		clean := strings.TrimSpace(dir)
		if clean == "" {
			return
		}
		info, err := os.Stat(clean)
		if err != nil || !info.IsDir() {
			return
		}
		norm := strings.ToLower(strings.TrimRight(strings.ReplaceAll(clean, "/", `\`), `\`))
		if !inPathSet[norm] {
			out = append(out, doctorMissingPathDir{id: id, dir: filepath.Clean(clean)})
		}
	}
	if env.AppDataDir != "" {
		checkDir("win_npm", filepath.Join(env.AppDataDir, "npm"))
	}
	if env.HomeDir != "" {
		checkDir("win_local_bin", filepath.Join(env.HomeDir, ".local", "bin"))
	}
	return out
}

func doctorBroadcastEnvChange() {
	const (
		hwndBroadcast   = 0xFFFF
		wmSettingChange = 0x001A
		smtoAbortIfHung = 0x0002
	)
	envPtr, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	var res uintptr
	_, _, _ = doctorSendMsgTimeoutW.Call(
		uintptr(hwndBroadcast),
		uintptr(wmSettingChange),
		0,
		uintptr(unsafe.Pointer(envPtr)),
		uintptr(smtoAbortIfHung),
		1200,
		uintptr(unsafe.Pointer(&res)),
	)
}

func readDoctorSingleRegEnv(scope doctorEnvScope, name string) (existed bool, val string, valType uint32) {
	root := winreg.CURRENT_USER
	subPath := doctorWinUserEnvPath
	if scope == doctorScopeMachine {
		root = winreg.LOCAL_MACHINE
		subPath = doctorWinMachineEnvPath
	}
	k, err := winreg.OpenKey(root, subPath, winreg.QUERY_VALUE)
	if err != nil {
		return false, "", winreg.SZ
	}
	defer k.Close()
	v, vt, err := k.GetStringValue(name)
	if err != nil {
		return false, "", winreg.SZ
	}
	return true, v, vt
}

func doctorRegTypeName(t uint32) string {
	if t == winreg.EXPAND_SZ {
		return "REG_EXPAND_SZ"
	}
	return "REG_SZ"
}

type doctorEnvVarChange struct {
	Scope   doctorEnvScope `json:"scope"`
	Name    string         `json:"name"`
	Delete  bool           `json:"delete,omitempty"`
	Value   string         `json:"value,omitempty"`
	RegType string         `json:"regType,omitempty"`
}

func applyDoctorEnvBatchWithBackup(changes []doctorEnvVarChange, summary, snapDir string) (doctorEnvMutationResult, error) {
	if len(changes) == 0 {
		return doctorEnvMutationResult{Summary: summary, Changed: false}, nil
	}
	needMachine := false
	hasUser := false
	beforeEntries := make([]doctorEnvSnapshotEntry, 0, len(changes))
	effective := make([]doctorEnvVarChange, 0, len(changes))

	for _, ch := range changes {
		name := strings.TrimSpace(ch.Name)
		if name == "" || strings.ContainsAny(name, "=\x00") {
			return doctorEnvMutationResult{}, i18n.NewError("t_err_envmgr_var_name_invalid", "Invalid environment variable name: {name}", i18n.Args{"name": ch.Name}, nil)
		}
		if ch.Scope != doctorScopeUser && ch.Scope != doctorScopeMachine {
			ch.Scope = doctorScopeUser
		}
		existed, oldVal, oldType := readDoctorSingleRegEnv(ch.Scope, name)
		regType := ch.RegType
		if regType == "" {
			if existed && oldType == winreg.EXPAND_SZ {
				regType = "REG_EXPAND_SZ"
			} else if strings.Contains(ch.Value, "%") || strings.EqualFold(name, "Path") {
				regType = "REG_EXPAND_SZ"
			} else {
				regType = "REG_SZ"
			}
		}
		ch.Name = name
		ch.RegType = regType
		if ch.Delete && !existed {
			continue
		}
		if !ch.Delete && existed && oldVal == ch.Value && doctorRegTypeName(oldType) == regType {
			continue
		}
		beforeEntries = append(beforeEntries, doctorEnvSnapshotEntry{
			Scope:   ch.Scope,
			Name:    name,
			Existed: existed,
			Value:   oldVal,
			RegType: doctorRegTypeName(oldType),
		})
		effective = append(effective, ch)
		if ch.Scope == doctorScopeMachine {
			needMachine = true
		} else {
			hasUser = true
		}
	}
	if len(effective) == 0 {
		return doctorEnvMutationResult{Summary: summary, Changed: false}, nil
	}

	scopeLabel := "user"
	targetPath := `HKCU\Environment`
	if needMachine && hasUser {
		scopeLabel = "mixed"
		targetPath = `HKCU+HKLM\Environment`
	} else if needMachine {
		scopeLabel = "machine"
		targetPath = `HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	}
	if len(effective) == 1 {
		targetPath += `\` + effective[0].Name
	}

	snapPath, err := saveDoctorEnvSnapshot(snapDir, doctorEnvSnapshotPayload{
		Timestamp: time.Now().UTC(),
		Summary:   summary,
		Scope:     scopeLabel,
		Entries:   beforeEntries,
	})
	if err != nil {
		return doctorEnvMutationResult{}, i18n.NewError("t_err_envmgr_snapshot_failed", "Failed to save environment backup snapshot", nil, err)
	}

	var userChanges, machineChanges []doctorEnvVarChange
	for _, ch := range effective {
		if ch.Scope == doctorScopeMachine {
			machineChanges = append(machineChanges, ch)
		} else {
			userChanges = append(userChanges, ch)
		}
	}

	if len(machineChanges) > 0 {
		if doctorIsWindowsAdmin() {
			if err := applyDoctorRegEnvDirect(winreg.LOCAL_MACHINE, doctorWinMachineEnvPath, machineChanges); err != nil {
				return doctorEnvMutationResult{BackupPath: snapPath}, err
			}
		} else {
			if err := applyDoctorRegEnvElevated(machineChanges); err != nil {
				return doctorEnvMutationResult{BackupPath: snapPath}, err
			}
		}
	}
	if len(userChanges) > 0 {
		if err := applyDoctorRegEnvDirect(winreg.CURRENT_USER, doctorWinUserEnvPath, userChanges); err != nil {
			return doctorEnvMutationResult{BackupPath: snapPath}, err
		}
	}

	doctorBroadcastEnvChange()
	for _, ch := range effective {
		if ch.Delete {
			_ = os.Unsetenv(ch.Name)
		} else if !strings.EqualFold(ch.Name, "Path") {
			_ = os.Setenv(ch.Name, ch.Value)
		}
	}

	return doctorEnvMutationResult{
		Summary:    summary,
		TargetPath: targetPath,
		BackupPath: snapPath,
		Changed:    true,
	}, nil
}

func applyDoctorRegEnvDirect(root winreg.Key, subPath string, changes []doctorEnvVarChange) error {
	k, _, err := winreg.CreateKey(root, subPath, winreg.QUERY_VALUE|winreg.SET_VALUE)
	if err != nil {
		return i18n.NewError("t_err_envmgr_open_env_reg", "Failed to open Windows environment registry key", nil, err)
	}
	defer k.Close()

	for _, ch := range changes {
		if ch.Delete {
			if derr := k.DeleteValue(ch.Name); derr != nil && derr != winreg.ErrNotExist {
				return i18n.NewError("t_err_envmgr_write_env_var", "Failed to update environment variable {name}", i18n.Args{"name": ch.Name}, derr)
			}
			continue
		}
		var werr error
		if strings.EqualFold(ch.RegType, "REG_EXPAND_SZ") {
			werr = k.SetExpandStringValue(ch.Name, ch.Value)
		} else {
			werr = k.SetStringValue(ch.Name, ch.Value)
		}
		if werr != nil {
			return i18n.NewError("t_err_envmgr_write_env_var", "Failed to update environment variable {name}", i18n.Args{"name": ch.Name}, werr)
		}
	}
	return nil
}

func applyDoctorRegEnvElevated(changes []doctorEnvVarChange) error {
	tmpDir, err := appcfg.MkdirTemp("agent_deck_qs_uac_*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	payloadPath := filepath.Join(tmpDir, "changes.json")
	resultPath := filepath.Join(tmpDir, "result.json")
	scriptPath := filepath.Join(tmpDir, "apply_env.ps1")

	data, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	if err := os.WriteFile(payloadPath, data, 0o600); err != nil {
		return err
	}

	psScript := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$payloadFile = '%s'
$resultFile = '%s'
try {
  $raw = Get-Content -LiteralPath $payloadFile -Raw -Encoding UTF8
  $items = ConvertFrom-Json -InputObject $raw
  if ($items -isnot [System.Array]) { $items = @($items) }
  $rk = [Microsoft.Win32.Registry]::LocalMachine.OpenSubKey('SYSTEM\CurrentControlSet\Control\Session Manager\Environment', $true)
  if (-not $rk) { throw 'Cannot open HKLM Environment registry key' }
  try {
    foreach ($it in $items) {
      $name = [string]$it.name
      if ($it.delete) {
        $rk.DeleteValue($name, $false)
      } else {
        $kind = [Microsoft.Win32.RegistryValueKind]::String
        if ($it.regType -eq 'REG_EXPAND_SZ') {
          $kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
        }
        $rk.SetValue($name, [string]$it.value, $kind)
      }
    }
  } finally {
    $rk.Close()
  }
  @{ ok = $true; error = '' } | ConvertTo-Json -Compress | Set-Content -LiteralPath $resultFile -Encoding UTF8
} catch {
  @{ ok = $false; error = $_.Exception.Message } | ConvertTo-Json -Compress | Set-Content -LiteralPath $resultFile -Encoding UTF8
  exit 1
}
`, strings.ReplaceAll(payloadPath, `'`, `''`), strings.ReplaceAll(resultPath, `'`, `''`))

	bomScript := append([]byte{0xEF, 0xBB, 0xBF}, []byte(psScript)...)
	if err := os.WriteFile(scriptPath, bomScript, 0o600); err != nil {
		return err
	}

	if err := appcfg.RecordTemporaryFiles(payloadPath, scriptPath); err != nil {
		return err
	}

	params := fmt.Sprintf(`-NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%s"`, scriptPath)
	if err := runDoctorElevatedHidden("powershell.exe", params, 45*time.Second); err != nil {
		return err
	}

	resBytes, err := os.ReadFile(resultPath)
	if err != nil {
		return i18n.NewError("t_err_envmgr_uac_no_result", "Elevated environment update did not return a result", nil, err)
	}
	resBytes = []byte(strings.TrimPrefix(string(resBytes), "\xef\xbb\xbf"))
	var res struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(resBytes, &res); err != nil {
		return err
	}
	if !res.OK {
		return i18n.NewError("t_err_envmgr_uac_apply_failed", "Elevated system environment update failed: {err}", i18n.Args{"err": res.Error}, nil)
	}
	return nil
}

func runDoctorElevatedHidden(exe, params string, timeout time.Duration) error {
	const (
		seeMaskNoCloseProc  = 0x00000040
		swHide              = 0
		errCancelledWindows = 1223
	)
	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	paramsPtr, err := windows.UTF16PtrFromString(params)
	if err != nil {
		return err
	}
	sei := doctorShellExecuteInfoW{
		fMask:        seeMaskNoCloseProc,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		nShow:        swHide,
	}
	sei.cbSize = uint32(unsafe.Sizeof(sei))
	r, _, callErr := doctorShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if r == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno == errCancelledWindows {
			return i18n.NewError("t_err_envmgr_uac_cancelled", "Administrator UAC prompt was cancelled; no system changes were made", nil, nil)
		}
		return i18n.NewError("t_err_envmgr_uac_failed", "Failed to request administrator UAC elevation: {err}", i18n.Args{"err": callErr}, nil)
	}
	if sei.hProcess != 0 {
		defer windows.CloseHandle(sei.hProcess)
		ms := uint32(timeout.Milliseconds())
		if ms == 0 {
			ms = 45000
		}
		ev, werr := windows.WaitForSingleObject(sei.hProcess, ms)
		if werr != nil {
			return werr
		}
		if ev == uint32(windows.WAIT_TIMEOUT) {
			_ = windows.TerminateProcess(sei.hProcess, 1)
			return i18n.NewError("t_err_envmgr_uac_timeout", "Elevated operation timed out", nil, nil)
		}
	}
	return nil
}

func cleanDoctorAgentEnvConflicts(items []envConflictItem, snapDir string) (doctorEnvMutationResult, error) {
	if len(items) == 0 {
		return doctorEnvMutationResult{Changed: false}, nil
	}
	changes := make([]doctorEnvVarChange, 0, len(items))
	names := make([]string, 0, len(items))
	for _, it := range items {
		changes = append(changes, doctorEnvVarChange{
			Scope:  it.Scope,
			Name:   it.Name,
			Delete: true,
		})
		names = append(names, it.Name)
	}
	summary := "Quickstart clean conflicting env: " + strings.Join(names, ", ")
	return applyDoctorEnvBatchWithBackup(changes, summary, snapDir)
}

func setDoctorUserEnvVarWithBackup(name, value, snapDir string) (doctorEnvMutationResult, error) {
	summary := fmt.Sprintf("Set user env %s", strings.TrimSpace(name))
	return applyDoctorEnvBatchWithBackup([]doctorEnvVarChange{{
		Scope:   doctorScopeUser,
		Name:    name,
		Value:   value,
		RegType: "REG_SZ",
	}}, summary, snapDir)
}

func appendDoctorUserPathWithBackup(dir, snapDir string) (doctorPathUpdateResult, error) {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" {
		return doctorPathUpdateResult{}, errors.New("empty path directory")
	}
	_, oldPath, _ := readDoctorSingleRegEnv(doctorScopeUser, "Path")
	normTarget := strings.ToLower(strings.TrimRight(strings.ReplaceAll(clean, "/", `\`), `\`))
	var entries []string
	for _, seg := range strings.Split(oldPath, ";") {
		s := strings.TrimSpace(seg)
		if s == "" {
			continue
		}
		if strings.ToLower(strings.TrimRight(strings.ReplaceAll(s, "/", `\`), `\`)) == normTarget {
			return doctorPathUpdateResult{Dir: clean, Changed: false}, nil
		}
		entries = append(entries, s)
	}
	entries = append(entries, clean)
	res, err := applyDoctorEnvBatchWithBackup([]doctorEnvVarChange{{
		Scope:   doctorScopeUser,
		Name:    "Path",
		Value:   strings.Join(entries, ";"),
		RegType: "REG_EXPAND_SZ",
	}}, "Append User PATH: "+clean, snapDir)
	if err != nil {
		return doctorPathUpdateResult{Dir: clean}, err
	}
	return doctorPathUpdateResult{Dir: clean, BackupPath: res.BackupPath, Changed: res.Changed}, nil
}
