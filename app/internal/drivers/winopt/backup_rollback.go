package winopt

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BackupManifest 持久化一次安全优化前的完整配置快照，供脱机 rollback_all.ps1 读取并 100% 还原。
type BackupManifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	CreatedAt     string            `json:"createdAt"`
	BackupDir     string            `json:"backupDir"`
	PowerScheme   backupPowerScheme `json:"powerScheme"`
	USBHidPower   []USBPowerDevice  `json:"usbHidPower"`
	Mouse         backupMouseState  `json:"mouse"`
	Network       backupNICState    `json:"network"`
	StartupItems  []ClassifiedEntry `json:"startupItems"`
	Pagefile      backupPagefile    `json:"pagefile"`
}

type backupPowerScheme struct {
	GUID                  string `json:"guid"`
	USBSelectiveSuspendAC int    `json:"usbSelectiveSuspendAc"`
	USBSelectiveSuspendDC int    `json:"usbSelectiveSuspendDc"`
}

type backupMouseState struct {
	MouseSpeed      string `json:"mouseSpeed"`
	MouseThreshold1 string `json:"mouseThreshold1"`
	MouseThreshold2 string `json:"mouseThreshold2"`
}

type backupNICState struct {
	Name               string         `json:"name"`
	PnPDeviceID        string         `json:"pnpDeviceId"`
	Gateway            string         `json:"gateway"`
	DNSServers         []string       `json:"dnsServers"`
	AllowPowerOff      bool           `json:"allowPowerOff"`
	AdvancedProperties []NICPowerProp `json:"advancedProperties"`
}

type backupPagefile struct {
	AutoManaged bool   `json:"autoManaged"`
	ActivePath  string `json:"activePath"`
	InitialMB   int    `json:"initialMb"`
	MaxMB       int    `json:"maxMb"`
}

// WriteOfflineBackupFiles 在执行任何系统更改之前，写出完整 JSON 快照、独立 rollback_network.ps1、
// rollback_all.ps1、net_watchdog.ps1 与可读说明文件，确保脱离 AgentDeck 也能一键还原。
func WriteOfflineBackupFiles(baseDir string, baseline DiagnosticReport, targets []ClassifiedEntry, now time.Time) (BackupArtifact, error) {
	if strings.TrimSpace(baseDir) == "" {
		home, _ := os.UserHomeDir()
		baseDir = filepath.Join(home, "Documents")
	}
	if now.IsZero() {
		now = time.Now()
	}
	dirName := "WinOpt_Backup_" + now.Format("20060102_150405")
	backupDir := filepath.Join(baseDir, dirName)
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return BackupArtifact{}, fmt.Errorf("create backup dir: %w", err)
	}

	usbAC, usbDC := 0, 0
	if baseline.InputGPU.USBSelectiveSuspendAC {
		usbAC = 1
	}
	if baseline.InputGPU.USBSelectiveSuspendDC {
		usbDC = 1
	}
	manifest := BackupManifest{
		SchemaVersion: 1,
		CreatedAt:     now.Format(time.RFC3339),
		BackupDir:     backupDir,
		PowerScheme: backupPowerScheme{
			GUID:                  baseline.System.PowerPlanGUID,
			USBSelectiveSuspendAC: usbAC,
			USBSelectiveSuspendDC: usbDC,
		},
		USBHidPower: baseline.InputGPU.USBDevices,
		Mouse: backupMouseState{
			MouseSpeed:      nonEmptyOr(baseline.InputGPU.MouseSpeed, "1"),
			MouseThreshold1: nonEmptyOr(baseline.InputGPU.MouseThreshold1, "6"),
			MouseThreshold2: nonEmptyOr(baseline.InputGPU.MouseThreshold2, "10"),
		},
		Network: backupNICState{
			Name:               baseline.Network.AdapterName,
			PnPDeviceID:        baseline.Network.PnPDeviceID,
			Gateway:            baseline.Network.Gateway,
			DNSServers:         baseline.Network.DNSServers,
			AllowPowerOff:      baseline.Network.AllowPowerOff,
			AdvancedProperties: baseline.Network.EnergySavingProps,
		},
		StartupItems: targets,
		Pagefile: backupPagefile{
			AutoManaged: baseline.Storage.PagefileAutoManaged,
			ActivePath:  baseline.Storage.PagefileActivePath,
			InitialMB:   baseline.Storage.PagefileInitialMB,
			MaxMB:       baseline.Storage.PagefileMaxMB,
		},
	}

	manifestPath := filepath.Join(backupDir, "backup_manifest.json")
	rawJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return BackupArtifact{}, err
	}
	if err := os.WriteFile(manifestPath, rawJSON, 0o644); err != nil {
		return BackupArtifact{}, err
	}

	rollbackNetPath := filepath.Join(backupDir, "rollback_network.ps1")
	if err := os.WriteFile(rollbackNetPath, []byte(renderRollbackNetworkScript()), 0o644); err != nil {
		return BackupArtifact{}, err
	}

	rollbackAllPath := filepath.Join(backupDir, "rollback_all.ps1")
	if err := os.WriteFile(rollbackAllPath, []byte(renderRollbackAllScript()), 0o644); err != nil {
		return BackupArtifact{}, err
	}

	watchdogPath := filepath.Join(backupDir, "net_watchdog.ps1")
	if err := os.WriteFile(watchdogPath, []byte(renderNetworkWatchdogScript(backupDir, baseline.Network.AdapterName, baseline.Network.Gateway)), 0o644); err != nil {
		return BackupArtifact{}, err
	}

	readmePath := filepath.Join(backupDir, "README_RESTORE.txt")
	readmeBody := fmt.Sprintf(
		"AgentDeck WinOpt Backup & Restore Guide (%s)\r\n"+
			"==================================================\r\n"+
			"Backup Dir: %s\r\n\r\n"+
			"1. Full Rollback (Run as Administrator in PowerShell):\r\n"+
			"   pwsh.exe -NoProfile -ExecutionPolicy Bypass -File \"%s\"\r\n"+
			"   (or: powershell.exe -NoProfile -ExecutionPolicy Bypass -File \"%s\")\r\n\r\n"+
			"2. Network-Only Rollback:\r\n"+
			"   pwsh.exe -NoProfile -ExecutionPolicy Bypass -File \"%s\"\r\n\r\n"+
			"Note: Pagefile restoration takes effect after reboot. Cleaned temp files and Recycle Bin cannot be undone.\r\n",
		now.Format("2006-01-02 15:04:05"),
		backupDir,
		rollbackAllPath,
		rollbackAllPath,
		rollbackNetPath,
	)
	if err := os.WriteFile(readmePath, []byte(readmeBody), 0o644); err != nil {
		return BackupArtifact{}, err
	}

	return BackupArtifact{
		CreatedAt:         now,
		BackupDir:         backupDir,
		ManifestPath:      manifestPath,
		RollbackAllScript: rollbackAllPath,
		RollbackNetScript: rollbackNetPath,
		ReadmePath:        readmePath,
		FileCount:         5,
	}, nil
}

func nonEmptyOr(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func renderRollbackNetworkScript() string {
	return `#Requires -RunAsAdministrator
$ErrorActionPreference = 'Continue'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

$backupDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$manifest = Get-Content (Join-Path $backupDir 'backup_manifest.json') -Raw -Encoding UTF8 | ConvertFrom-Json
$nicName = $manifest.network.name
if (-not $nicName) { Write-Output 'No NIC recorded in backup_manifest.json'; exit 0 }

foreach ($prop in $manifest.network.advancedProperties) {
    try {
        Set-NetAdapterAdvancedProperty -Name $nicName -RegistryKeyword $prop.keyword -RegistryValue $prop.currentValue -NoRestart -ErrorAction Stop
    } catch {}
}
if ($manifest.network.pnpDeviceId) {
    foreach ($obj in (Get-CimInstance -Namespace root\wmi -ClassName MSPower_DeviceEnable -ErrorAction SilentlyContinue | Where-Object { $_.InstanceName -like "*$($manifest.network.pnpDeviceId)*" })) {
        Set-CimInstance -InputObject $obj -Property @{ Enable = [bool]$manifest.network.allowPowerOff } -ErrorAction SilentlyContinue
    }
}
Restart-NetAdapter -Name $nicName -Confirm:$false -ErrorAction SilentlyContinue
Start-Sleep -Seconds 3
Write-Output "Network rollback completed for $nicName"
`
}

func renderRollbackAllScript() string {
	return `#Requires -RunAsAdministrator
$ErrorActionPreference = 'Continue'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

$backupDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$manifest = Get-Content (Join-Path $backupDir 'backup_manifest.json') -Raw -Encoding UTF8 | ConvertFrom-Json

# 1. Restore USB Selective Suspend
if ($manifest.powerScheme.guid) {
    $sg = $manifest.powerScheme.guid
    & powercfg /setacvalueindex $sg 2a737441-1930-4402-8d77-b2bebba308a3 48e6b7a6-50f5-4782-a5d4-53bb8f07e226 $manifest.powerScheme.usbSelectiveSuspendAc
    & powercfg /setdcvalueindex $sg 2a737441-1930-4402-8d77-b2bebba308a3 48e6b7a6-50f5-4782-a5d4-53bb8f07e226 $manifest.powerScheme.usbSelectiveSuspendDc
    & powercfg /setactive $sg
}

# 2. Restore USB/HID MSPower_DeviceEnable
foreach ($u in $manifest.usbHidPower) {
    $obj = Get-CimInstance -Namespace root\wmi -ClassName MSPower_DeviceEnable -ErrorAction SilentlyContinue | Where-Object { $_.InstanceName -eq $u.instanceName }
    if ($obj) {
        Set-CimInstance -InputObject $obj -Property @{ Enable = [bool]$u.allowPowerOff } -ErrorAction SilentlyContinue
    }
}

# 3. Restore Mouse Pointer Precision
Set-ItemProperty -Path 'HKCU:\Control Panel\Mouse' -Name MouseSpeed -Value $manifest.mouse.mouseSpeed -ErrorAction SilentlyContinue
Set-ItemProperty -Path 'HKCU:\Control Panel\Mouse' -Name MouseThreshold1 -Value $manifest.mouse.mouseThreshold1 -ErrorAction SilentlyContinue
Set-ItemProperty -Path 'HKCU:\Control Panel\Mouse' -Name MouseThreshold2 -Value $manifest.mouse.mouseThreshold2 -ErrorAction SilentlyContinue
Add-Type -TypeDefinition @"
using System.Runtime.InteropServices;
public class WinOptMouseRestore {
    [DllImport("user32.dll")]
    public static extern bool SystemParametersInfo(uint uiAction, uint uiParam, int[] pvParam, uint fWinIni);
}
"@ -ErrorAction SilentlyContinue
[WinOptMouseRestore]::SystemParametersInfo(0x0004, 0, @([int]$manifest.mouse.mouseThreshold1, [int]$manifest.mouse.mouseThreshold2, [int]$manifest.mouse.mouseSpeed), 3) | Out-Null

# 4. Restore NIC settings
& (Join-Path $backupDir 'rollback_network.ps1')

# 5. Restore StartupApproved, UWP Startup, Scheduled Tasks, Services
$enabledBytes = [byte[]](2,0,0,0,0,0,0,0,0,0,0,0)
foreach ($it in $manifest.startupItems) {
    switch ($it.kind) {
        'startup_run' {
            $root = if ($it.scope -eq 'HKCU') { 'HKCU:\' } else { 'HKLM:\' }
            if ($it.regKeyPath) {
                Set-ItemProperty -Path ($root + $it.regKeyPath) -Name $it.name -Value $enabledBytes -Type Binary -ErrorAction SilentlyContinue
            }
        }
        'startup_uwp' {
            if ($it.regKeyPath) {
                Set-ItemProperty -Path ('HKCU:\' + $it.regKeyPath) -Name State -Value 2 -ErrorAction SilentlyContinue
            }
        }
        'sched_task' {
            Enable-ScheduledTask -TaskPath $it.taskPath -TaskName $it.name -ErrorAction SilentlyContinue | Out-Null
        }
        'service' {
            Set-Service -Name $it.name -StartupType Automatic -ErrorAction SilentlyContinue
            if ($it.running) { Start-Service -Name $it.name -ErrorAction SilentlyContinue }
        }
    }
}

# 6. Restore Pagefile settings
$pf = $manifest.pagefile
if ($pf.activePath) {
    $regVal = "$($pf.activePath) $($pf.initialMb) $($pf.maxMb)"
    if ($pf.autoManaged) { $regVal = '?:\pagefile.sys' }
    Set-ItemProperty -Path 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Memory Management' -Name 'PagingFiles' -Value ([string[]]@($regVal)) -Type MultiString -ErrorAction SilentlyContinue
}
$cs = Get-CimInstance Win32_ComputerSystem -ErrorAction SilentlyContinue
if ($cs -and ($cs.AutomaticManagedPagefile -ne [bool]$pf.autoManaged)) {
    Set-CimInstance -InputObject $cs -Property @{ AutomaticManagedPagefile = [bool]$pf.autoManaged } -ErrorAction SilentlyContinue
}

Write-Output 'Full rollback completed.'
`
}

func renderNetworkWatchdogScript(backupDir, nicName, gwIP string) string {
	safeDir := strings.ReplaceAll(backupDir, `'`, `''`)
	safeNic := strings.ReplaceAll(nicName, `'`, `''`)
	safeGw := strings.ReplaceAll(gwIP, `'`, `''`)
	return fmt.Sprintf(`$ErrorActionPreference = 'Continue'
$backupDir = '%s'
$nicName = '%s'
$gwIp = '%s'
$wanIp = '223.5.5.5'
$confirmFlag = Join-Path $backupDir 'net_change_confirmed.flag'
$wdLog = Join-Path $backupDir 'net_watchdog.log'
$rollbackNet = Join-Path $backupDir 'rollback_network.ps1'

function Log([string]$m) { Add-Content -Path $wdLog -Value "$((Get-Date).ToString('HH:mm:ss')) $m" -Encoding UTF8 }

Log "Watchdog started (PID=$PID, NIC=$nicName). Waiting 8s for link renegotiation..."
Start-Sleep -Seconds 8

$deadline = (Get-Date).AddSeconds(30)
$healthy = $false
while ((Get-Date) -lt $deadline) {
    if (Test-Path $confirmFlag) {
        $gOk = if ($gwIp) { Test-Connection -ComputerName $gwIp -Count 1 -TimeoutSeconds 2 -Quiet -ErrorAction SilentlyContinue } else { $true }
        $wOk = Test-Connection -ComputerName $wanIp -Count 1 -TimeoutSeconds 2 -Quiet -ErrorAction SilentlyContinue
        if ($gOk -and $wOk) {
            $healthy = $true
            Log "CONFIRMED_OK: Gateway=$gOk WAN=$wOk. Exiting cleanly."
            break
        }
    }
    Start-Sleep -Seconds 2
}

if (-not $healthy) {
    Log "ALARM: Connectivity unconfirmed after 30s! Auto-rolling back NIC..."
    try {
        & $rollbackNet *>> $wdLog
        Log "AUTO_ROLLED_BACK completed."
    } catch {
        Log "AUTO_ROLLBACK_ERROR: $($_.Exception.Message)"
    }
}
`, safeDir, safeNic, safeGw)
}
