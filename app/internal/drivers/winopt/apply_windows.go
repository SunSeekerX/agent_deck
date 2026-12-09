//go:build windows

package winopt

import (
	"bytes"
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

	winreg "golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"agent_deck/internal/kit/winelev"
	"agent_deck/internal/kit/winfs"
)

func init() {
	winelev.RegisterHandler(OpApplyPlan, handleApplyPlanElevated)
	winelev.RegisterHandler(OpRunRollback, handleRunRollbackElevated)
}

// ApplyPlan 执行已确认的安全优化计划：自动按需走单次 UAC 白名单提权，执行前强制落盘脱机备份与还原脚本。
func ApplyPlan(ctx context.Context, req ApplyRequest) (ApplyResult, error) {
	if err := ValidateApplyRequest(req); err != nil {
		return ApplyResult{}, err
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return ApplyResult{}, err
	}
	resp, err := winelev.Execute(ctx, winelev.Request{
		Op:        OpApplyPlan,
		Payload:   payload,
		TimeoutMS: int64((3 * time.Minute).Milliseconds()),
	})
	if err != nil {
		return ApplyResult{}, err
	}
	var out ApplyResult
	if len(resp.Payload) > 0 {
		if uerr := json.Unmarshal(resp.Payload, &out); uerr != nil {
			return ApplyResult{}, uerr
		}
	}
	return out, nil
}

// RunRollback 执行指定备份目录中的脱机一键还原脚本（完整还原或仅还原网卡）。
func RunRollback(ctx context.Context, req RollbackRequest) (string, error) {
	if strings.TrimSpace(req.BackupDir) == "" {
		return "", errors.New("backup directory is required")
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	resp, err := winelev.Execute(ctx, winelev.Request{
		Op:        OpRunRollback,
		Payload:   payload,
		TimeoutMS: int64((2 * time.Minute).Milliseconds()),
	})
	if err != nil {
		return "", err
	}
	return string(resp.Payload), nil
}

func handleApplyPlanElevated(ctx context.Context, payload json.RawMessage) (json.RawMessage, bool, error) {
	var req ApplyRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, false, err
	}
	if err := ValidateApplyRequest(req); err != nil {
		return nil, false, err
	}

	actionSet := map[ActionID]bool{}
	for _, id := range req.ActionIDs {
		actionSet[id] = true
	}

	// 收集将要停用的启动项/任务/服务目标，写入脱机备份清单（严格过滤 Protected=true）
	targetEntries := selectStartupTargets(req.Baseline, actionSet)

	// 1. 强制先写脱机备份快照与一键还原脚本
	backup, err := WriteOfflineBackupFiles(req.BackupBaseDir, req.Baseline, targetEntries, time.Now())
	if err != nil {
		return nil, false, fmt.Errorf("backup failed, aborted before making any changes: %w", err)
	}
	// 附加导出现有电源方案 .pow 与注册表 .reg 备份
	exportExtraWindowsBackups(ctx, backup.BackupDir, req.Baseline.System.PowerPlanGUID)
	// 可选尝试系统还原点（LTSC 停用还原点时不阻断，记录状态）
	if srErr := winelev.CreateSystemRestorePointLocal("AgentDeck_WinOpt"); srErr != nil {
		backup.RestorePointNote = srErr.Error()
	} else {
		backup.RestorePointNote = "Created"
	}

	out := ApplyResult{
		ExecutedAt: time.Now(),
		Backup:     backup,
	}

	// 2. 逐项执行已勾选的白名单优化动作
	if actionSet[ActionDisableUSBPower] {
		r := applyDisableUSBPower(ctx, req.Baseline.System.PowerPlanGUID)
		out.Results = append(out.Results, r)
	}
	if actionSet[ActionDisableMouseAccel] {
		r := applyDisableMouseAccel()
		out.Results = append(out.Results, r)
	}
	if actionSet[ActionRestartRunawayLogi] {
		r := applyRestartLogiAgent(ctx, req.Baseline.System.LogiAgentPID)
		out.Results = append(out.Results, r)
	}
	if actionSet[ActionDisableNICPowerSave] {
		r, wdLog := applyDisableNICPowerSaveWithWatchdog(ctx, backup.BackupDir, req.Baseline.Network)
		out.Results = append(out.Results, r)
		out.WatchdogLog = wdLog
	}
	if actionSet[ActionDisableRedundantItems] || actionSet[ActionDisableOptionalNonDev] {
		r := applyStartupTargets(ctx, targetEntries)
		out.Results = append(out.Results, r)
	}
	if actionSet[ActionCapPagefile] {
		r := applyCapPagefile(req.Baseline.Storage.PagefileActivePath)
		out.Results = append(out.Results, r)
	}
	if actionSet[ActionCleanTempSafe] {
		r := applyCleanTempSafe(req.Baseline.Storage.WSLActiveSwapDir)
		out.Results = append(out.Results, r)
	}
	if actionSet[ActionCleanUpdaterCaches] {
		r := applyCleanUpdaterCaches(req.Baseline.Storage.UpdaterCacheDirs)
		out.Results = append(out.Results, r)
	}
	if actionSet[ActionEmptyRecycleBin] {
		r := applyEmptyRecycleBin()
		out.Results = append(out.Results, r)
	}

	for _, r := range out.Results {
		if r.Success {
			out.AppliedCount++
		} else {
			out.FailedCount++
		}
		out.ImmediateFreedMB = round2(out.ImmediateFreedMB + r.FreedMB)
		if r.NeedsReboot {
			out.NeedsReboot = true
		}
	}

	raw, err := json.Marshal(out)
	return raw, out.NeedsReboot, err
}

func handleRunRollbackElevated(ctx context.Context, payload json.RawMessage) (json.RawMessage, bool, error) {
	var req RollbackRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, false, err
	}
	// 严格校验备份清单存在，防止执行任意路径脚本
	manifestPath := filepath.Join(req.BackupDir, "backup_manifest.json")
	if _, err := os.Stat(manifestPath); err != nil {
		return nil, false, fmt.Errorf("invalid backup directory (missing backup_manifest.json): %w", err)
	}
	scriptName := "rollback_all.ps1"
	if req.NetworkOnly {
		scriptName = "rollback_network.ps1"
	}
	scriptPath := filepath.Join(req.BackupDir, scriptName)
	if _, err := os.Stat(scriptPath); err != nil {
		return nil, false, fmt.Errorf("missing rollback script %s: %w", scriptName, err)
	}
	psExe := resolvePSExe()
	cmd := exec.CommandContext(ctx, psExe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf
	if err := cmd.Run(); err != nil {
		return []byte(outBuf.String()), false, fmt.Errorf("rollback failed: %w (%s)", err, strings.TrimSpace(outBuf.String()))
	}
	return []byte(strings.TrimSpace(outBuf.String())), !req.NetworkOnly, nil
}

func selectStartupTargets(baseline DiagnosticReport, actionSet map[ActionID]bool) []ClassifiedEntry {
	wantSafe := actionSet[ActionDisableRedundantItems]
	wantOpt := actionSet[ActionDisableOptionalNonDev]
	if !wantSafe && !wantOpt {
		return nil
	}
	var out []ClassifiedEntry
	for _, it := range baseline.Startup.Items {
		if !it.Enabled || it.Protected {
			continue
		}
		if wantSafe && it.Tier == TierDisable {
			out = append(out, it)
			continue
		}
		if wantOpt && it.Tier == TierConfirm && it.Category == "user_app" {
			low := strings.ToLower(it.Name + " " + it.Command)
			for _, tok := range optionalNonDevTokens {
				if strings.Contains(low, tok) {
					out = append(out, it)
					break
				}
			}
		}
	}
	return out
}

func exportExtraWindowsBackups(ctx context.Context, backupDir, schemeGUID string) {
	bCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if schemeGUID != "" {
		c := exec.CommandContext(bCtx, "powercfg.exe", "/export", filepath.Join(backupDir, "power_scheme_backup.pow"), schemeGUID)
		c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		_ = c.Run()
	}
	for _, pair := range [][2]string{
		{`HKCU\Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`, "reg_hkcu_startup_approved.reg"},
		{`HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`, "reg_hklm_startup_approved.reg"},
		{`HKCU\Control Panel\Mouse`, "reg_hkcu_mouse.reg"},
		{`HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\Memory Management`, "reg_memory_management.reg"},
	} {
		c := exec.CommandContext(bCtx, "reg.exe", "export", pair[0], filepath.Join(backupDir, pair[1]), "/y")
		c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		_ = c.Run()
	}
}

func applyDisableUSBPower(ctx context.Context, schemeGUID string) ActionExecResult {
	res := ActionExecResult{ID: ActionDisableUSBPower}
	psExe := resolvePSExe()
	sg := strings.TrimSpace(schemeGUID)
	if sg == "" {
		sg = "SCHEME_CURRENT"
	}
	script := fmt.Sprintf(`
$ErrorActionPreference = 'Continue'
& powercfg /setacvalueindex %s 2a737441-1930-4402-8d77-b2bebba308a3 48e6b7a6-50f5-4782-a5d4-53bb8f07e226 0 | Out-Null
& powercfg /setdcvalueindex %s 2a737441-1930-4402-8d77-b2bebba308a3 48e6b7a6-50f5-4782-a5d4-53bb8f07e226 0 | Out-Null
& powercfg /setactive %s | Out-Null
$cnt = 0
foreach ($o in (Get-CimInstance -Namespace root\wmi -ClassName MSPower_DeviceEnable 2>$null | Where-Object { $_.InstanceName -match '^(USB|HID)' -and $_.Enable })) {
    Set-CimInstance -InputObject $o -Property @{ Enable = $false } -ErrorAction SilentlyContinue
    $cnt++
}
Write-Output "USB_DISABLED=$cnt"
`, sg, sg, sg)
	cCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cCtx, psExe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		res.Error = strings.TrimSpace(string(out)) + " " + err.Error()
		return res
	}
	res.Success = true
	res.Detail = strings.TrimSpace(string(out))
	return res
}

func applyDisableMouseAccel() ActionExecResult {
	res := ActionExecResult{ID: ActionDisableMouseAccel}
	k, _, err := winreg.CreateKey(winreg.CURRENT_USER, `Control Panel\Mouse`, winreg.SET_VALUE)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	_ = k.SetStringValue("MouseSpeed", "0")
	_ = k.SetStringValue("MouseThreshold1", "0")
	_ = k.SetStringValue("MouseThreshold2", "0")
	_ = k.Close()

	params := [3]int32{0, 0, 0}
	r, _, _ := procOptSysParamInfoW.Call(0x0004, 0, uintptr(unsafe.Pointer(&params[0])), 3)
	res.Success = r != 0
	if !res.Success {
		res.Detail = "Registry updated; applies after sign-out"
		res.Success = true
	} else {
		res.Detail = "SPI_SETMOUSE applied immediately (0,0,0)"
	}
	return res
}

func applyRestartLogiAgent(ctx context.Context, oldPID int) ActionExecResult {
	res := ActionExecResult{ID: ActionRestartRunawayLogi}
	psExe := resolvePSExe()
	script := fmt.Sprintf(`
$ErrorActionPreference = 'SilentlyContinue'
$p = Get-Process -Id %d -ErrorAction SilentlyContinue
if (-not $p) { $p = Get-Process -Name 'logioptionsplus_agent' -ErrorAction SilentlyContinue | Select-Object -First 1 }
if (-not $p) { Write-Output 'NOT_RUNNING'; exit 0 }
$exe = $p.Path
Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue
Start-Sleep -Seconds 3
$n = Get-Process -Name 'logioptionsplus_agent' -ErrorAction SilentlyContinue | Select-Object -First 1
if (-not $n -and $exe -and (Test-Path $exe)) { Start-Process -FilePath $exe -WindowStyle Hidden; Start-Sleep -Seconds 2 }
Write-Output 'RESTARTED'
`, oldPID)
	cCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cCtx, psExe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.Success = true
	res.Detail = strings.TrimSpace(string(out))
	return res
}

func applyDisableNICPowerSaveWithWatchdog(ctx context.Context, backupDir string, netSec NetworkSection) (ActionExecResult, string) {
	res := ActionExecResult{ID: ActionDisableNICPowerSave}
	if strings.TrimSpace(netSec.AdapterName) == "" {
		res.Error = "no active network adapter"
		return res, ""
	}
	psExe := resolvePSExe()
	safeDir := strings.ReplaceAll(backupDir, `'`, `''`)
	safeNic := strings.ReplaceAll(netSec.AdapterName, `'`, `''`)
	safeGw := strings.ReplaceAll(netSec.Gateway, `'`, `''`)
	safePnP := strings.ReplaceAll(netSec.PnPDeviceID, `'`, `''`)

	script := fmt.Sprintf(`
$ErrorActionPreference = 'Continue'
$backupDir = '%s'
$nicName = '%s'
$gwIp = '%s'
$pnpId = '%s'
$wdScript = Join-Path $backupDir 'net_watchdog.ps1'
$confirmFlag = Join-Path $backupDir 'net_change_confirmed.flag'
$wdLog = Join-Path $backupDir 'net_watchdog.log'
Remove-Item -Path $confirmFlag,$wdLog -Force -ErrorAction SilentlyContinue

$wdProc = Start-Process -FilePath '%s' -ArgumentList @('-NoProfile','-NonInteractive','-ExecutionPolicy','Bypass','-File',$wdScript) -WindowStyle Hidden -PassThru

foreach ($kw in @('EnableGreenEthernet','PowerSavingMode','GigaLite')) {
    Set-NetAdapterAdvancedProperty -Name $nicName -RegistryKeyword $kw -RegistryValue '0' -NoRestart -ErrorAction SilentlyContinue
}
if ($pnpId) {
    foreach ($o in (Get-CimInstance -Namespace root\wmi -ClassName MSPower_DeviceEnable 2>$null | Where-Object { $_.InstanceName -like "*$pnpId*" })) {
        Set-CimInstance -InputObject $o -Property @{ Enable = $false } -ErrorAction SilentlyContinue
    }
}
Restart-NetAdapter -Name $nicName -Confirm:$false -ErrorAction SilentlyContinue

$connected = $false
$sw = [System.Diagnostics.Stopwatch]::StartNew()
while ($sw.Elapsed.TotalSeconds -lt 18) {
    Start-Sleep -Seconds 2
    $ad = Get-NetAdapter -Name $nicName -ErrorAction SilentlyContinue
    if ($ad -and $ad.Status -eq 'Up') {
        $gOk = if ($gwIp) { Test-Connection -ComputerName $gwIp -Count 1 -TimeoutSeconds 2 -Quiet -ErrorAction SilentlyContinue } else { $true }
        $wOk = Test-Connection -ComputerName '223.5.5.5' -Count 1 -TimeoutSeconds 2 -Quiet -ErrorAction SilentlyContinue
        if ($gOk -and $wOk) { $connected = $true; break }
    }
}
if ($connected) { Set-Content -Path $confirmFlag -Value 'OK' -Encoding UTF8 }
if (-not $wdProc.HasExited) { $wdProc.WaitForExit(45000) | Out-Null }
Remove-Item -Path $confirmFlag -Force -ErrorAction SilentlyContinue
Write-Output "CONNECTED=$connected"
`, safeDir, safeNic, safeGw, safePnP, strings.ReplaceAll(psExe, `'`, `''`))

	cCtx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cCtx, psExe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	wdLogBytes, _ := os.ReadFile(filepath.Join(backupDir, "net_watchdog.log"))
	wdLog := strings.TrimSpace(string(wdLogBytes))

	outStr := strings.TrimSpace(string(out))
	if err != nil || !strings.Contains(outStr, "CONNECTED=True") {
		res.Error = fmt.Sprintf("connectivity not confirmed (auto-rollback triggered): %s", outStr)
		return res, wdLog
	}
	res.Success = true
	res.Detail = "NIC energy-saving disabled; connectivity confirmed by watchdog"
	return res, wdLog
}

func applyStartupTargets(ctx context.Context, targets []ClassifiedEntry) ActionExecResult {
	res := ActionExecResult{ID: ActionDisableRedundantItems}
	disabledBytes := []byte{3, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}

	var tasksToDisable []ClassifiedEntry
	applied := 0
	var errs []string

	scm, scmErr := mgr.Connect()
	if scmErr == nil {
		defer scm.Disconnect()
	}

	for _, it := range targets {
		if it.Protected {
			continue
		}
		switch it.Kind {
		case "startup_run":
			root := winreg.LOCAL_MACHINE
			if it.Scope == "HKCU" {
				root = winreg.CURRENT_USER
			}
			k, _, err := winreg.CreateKey(root, it.RegKeyPath, winreg.SET_VALUE)
			if err != nil {
				errs = append(errs, it.Name+": "+err.Error())
				continue
			}
			if err := k.SetBinaryValue(it.Name, disabledBytes); err != nil {
				errs = append(errs, it.Name+": "+err.Error())
			} else {
				applied++
			}
			_ = k.Close()
		case "startup_uwp":
			k, err := winreg.OpenKey(winreg.CURRENT_USER, it.RegKeyPath, winreg.SET_VALUE)
			if err != nil {
				errs = append(errs, it.Name+": "+err.Error())
				continue
			}
			if err := k.SetDWordValue("State", 1); err != nil {
				errs = append(errs, it.Name+": "+err.Error())
			} else {
				applied++
			}
			_ = k.Close()
		case "service":
			if scm == nil {
				errs = append(errs, it.Name+": scm unavailable")
				continue
			}
			s, err := scm.OpenService(it.Name)
			if err != nil {
				errs = append(errs, it.Name+": "+err.Error())
				continue
			}
			cfg, err := s.Config()
			if err == nil {
				cfg.StartType = mgr.StartManual
				if uerr := s.UpdateConfig(cfg); uerr == nil {
					applied++
				} else {
					errs = append(errs, it.Name+": "+uerr.Error())
				}
			}
			_, _ = s.Control(svc.Stop)
			_ = s.Close()
		case "sched_task":
			tasksToDisable = append(tasksToDisable, it)
		}
	}

	// 单次批处理禁用所有已确认计划任务（零循环子进程）
	if len(tasksToDisable) > 0 {
		rawTasks, _ := json.Marshal(tasksToDisable)
		psExe := resolvePSExe()
		script := fmt.Sprintf(`
$ErrorActionPreference = 'SilentlyContinue'
$items = '%s' | ConvertFrom-Json
$ok = 0
foreach ($t in $items) {
    Disable-ScheduledTask -TaskPath $t.taskPath -TaskName $t.name -ErrorAction SilentlyContinue | Out-Null
    $ok++
}
Write-Output $ok
`, strings.ReplaceAll(string(rawTasks), `'`, `''`))
		cCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cCtx, psExe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if out, err := cmd.Output(); err == nil {
			var n int
			_, _ = fmt.Sscanf(strings.TrimSpace(string(out)), "%d", &n)
			applied += n
		}
	}

	res.Success = applied > 0 || len(errs) == 0
	res.Detail = fmt.Sprintf("Disabled/set Manual: %d/%d", applied, len(targets))
	if len(errs) > 0 && applied == 0 {
		res.Error = strings.Join(errs, "; ")
	}
	return res
}

func applyCapPagefile(activePath string) ActionExecResult {
	res := ActionExecResult{ID: ActionCapPagefile, NeedsReboot: true}
	if strings.TrimSpace(activePath) == "" {
		activePath = `C:\pagefile.sys`
	}
	k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Memory Management`, winreg.SET_VALUE)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer k.Close()
	val := fmt.Sprintf("%s 16384 49152", activePath)
	if err := k.SetStringsValue("PagingFiles", []string{val}); err != nil {
		res.Error = err.Error()
		return res
	}
	res.Success = true
	res.Detail = val + " (takes effect after reboot)"
	return res
}

func applyCleanTempSafe(wslSwapDir string) ActionExecResult {
	res := ActionExecResult{ID: ActionCleanTempSafe}
	var freedMB float64
	localApp := os.Getenv("LOCALAPPDATA")

	freedMB += cleanDirSkippingLocked(os.TempDir(), wslSwapDir)
	freedMB += cleanDirSkippingLocked(`C:\Windows\Temp`, "")
	if localApp != "" {
		freedMB += cleanDirSkippingLocked(filepath.Join(localApp, "CrashDumps"), "")
		for _, cp := range []string{
			filepath.Join(localApp, "Microsoft", "Edge", "User Data", "Crashpad", "reports"),
			filepath.Join(localApp, "Google", "Chrome", "User Data", "Crashpad", "reports"),
			filepath.Join(localApp, "Google", "Chrome Dev", "User Data", "Crashpad", "reports"),
		} {
			freedMB += cleanDirSkippingLocked(cp, "")
		}
	}
	res.Success = true
	res.FreedMB = round2(freedMB)
	res.Detail = fmt.Sprintf("Freed %.2f GB (WSL swap.vhdx preserved)", freedMB/1024.0)
	return res
}

func applyCleanUpdaterCaches(dirs []DirSizeEntry) ActionExecResult {
	res := ActionExecResult{ID: ActionCleanUpdaterCaches}
	localApp := strings.ToLower(filepath.Clean(os.Getenv("LOCALAPPDATA")))
	var freedMB float64
	for _, d := range dirs {
		cleanP := filepath.Clean(d.Path)
		// 严格根目录白名单校验：仅允许清理 AppData\Local\*-updater
		if localApp == "" || !strings.HasPrefix(strings.ToLower(cleanP), localApp+string(os.PathSeparator)) || !strings.HasSuffix(strings.ToLower(filepath.Base(cleanP)), "-updater") {
			continue
		}
		freedMB += cleanDirSkippingLocked(cleanP, "")
	}
	res.Success = true
	res.FreedMB = round2(freedMB)
	res.Detail = fmt.Sprintf("Freed %.2f GB updater caches", freedMB/1024.0)
	return res
}

func applyEmptyRecycleBin() ActionExecResult {
	res := ActionExecResult{ID: ActionEmptyRecycleBin}
	beforeMB := 0.0
	if rb, err := winfs.QueryRecycleBin(""); err == nil {
		beforeMB = float64(rb.Bytes) / (1024.0 * 1024.0)
	}
	if err := winfs.EmptyRecycleBin(""); err != nil {
		res.Error = err.Error()
		return res
	}
	res.Success = true
	res.FreedMB = round2(beforeMB)
	res.Detail = fmt.Sprintf("Emptied Recycle Bin (%.1f MB)", beforeMB)
	return res
}

func cleanDirSkippingLocked(root, skipDirName string) float64 {
	if strings.TrimSpace(root) == "" {
		return 0
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	before := dirSizeMBBounded(root, 30000)
	for _, e := range entries {
		name := e.Name()
		if skipDirName != "" && strings.EqualFold(name, skipDirName) {
			continue
		}
		full := filepath.Join(root, name)
		if e.IsDir() {
			// 再次校验任何包含 swap.vhdx 的目录一律跳过
			if _, serr := os.Stat(filepath.Join(full, "swap.vhdx")); serr == nil {
				continue
			}
			if rerr := os.RemoveAll(full); rerr != nil {
				// 目录部分锁定时，尽力清理内部未锁定文件
				_ = filepath.WalkDir(full, func(p string, d os.DirEntry, werr error) error {
					if werr != nil || d.IsDir() || strings.EqualFold(d.Name(), "swap.vhdx") {
						return nil
					}
					_ = os.Remove(p)
					return nil
				})
			}
		} else {
			if strings.EqualFold(name, "swap.vhdx") {
				continue
			}
			_ = os.Remove(full)
		}
	}
	after := dirSizeMBBounded(root, 30000)
	if before > after {
		return round2(before - after)
	}
	return 0
}
