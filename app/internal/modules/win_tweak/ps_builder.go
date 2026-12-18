package wintweak

import (
	"encoding/base64"
	"fmt"
	"strings"

	"agent_deck/internal/kit/i18n"
)

// psQuote 将任意字符串安全包裹为 PowerShell 单引号字面量，彻底杜绝变量展开与命令注入
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func psRegDrivePath(root, path string) string {
	r := strings.ToUpper(strings.TrimSpace(root))
	p := strings.Trim(strings.TrimSpace(path), `\`)
	switch r {
	case "HKCU", "HKEY_CURRENT_USER":
		return `Registry::HKEY_CURRENT_USER\` + p
	case "HKLM", "HKEY_LOCAL_MACHINE":
		return `Registry::HKEY_LOCAL_MACHINE\` + p
	case "HKCR", "HKEY_CLASSES_ROOT":
		return `Registry::HKEY_CLASSES_ROOT\` + p
	case "HKU", "HKEY_USERS":
		return `Registry::HKEY_USERS\` + p
	default:
		return `Registry::` + r + `\` + p
	}
}

// BuildElevatedScript 生成透明、安全、单次执行的提权 PowerShell 批处理脚本（供 UAC 提权执行与审计预览）
func BuildElevatedScript(regOps []RegOp, restoreSnaps []RegSnapshotValue, specials []SpecialApplyItem, sys SystemOverview, resultJSONPath string) string {
	var b strings.Builder
	b.WriteString("$ErrorActionPreference = 'Stop'\n")
	for _, op := range regOps {
		if op.Kind == RegRaw {
			b.WriteString("Add-Type -TypeDefinition @'\nusing System; using System.Runtime.InteropServices;\npublic static class AgentDeckRegistryBytes { [DllImport(\"advapi32.dll\", EntryPoint=\"RegSetValueExW\", CharSet=CharSet.Unicode)] public static extern int Set(Microsoft.Win32.SafeHandles.SafeRegistryHandle key, string name, int reserved, uint type, byte[] data, int length); }\n'@\n")
			break
		}
	}
	b.WriteString("[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)\n")
	b.WriteString("$errors = @()\n")
	b.WriteString("try {\n")

	touchedLangToggle := false
	for _, rs := range restoreSnaps {
		if isKeyboardLayoutToggleOp(rs.Root, rs.Path) {
			touchedLangToggle = true
		}
		writePSRestoreSnap(&b, rs)
	}
	for _, op := range regOps {
		if isKeyboardLayoutToggleOp(op.Root, op.Path) {
			touchedLangToggle = true
		}
		writePSRegOp(&b, op)
	}
	if touchedLangToggle {
		b.WriteString("  if (-not ('AgentDeckLangToggle' -as [type])) {\n")
		b.WriteString("    Add-Type -TypeDefinition 'using System; using System.ComponentModel; using System.Runtime.InteropServices; public static class AgentDeckLangToggle { [DllImport(\"user32.dll\", SetLastError=true)] public static extern bool SystemParametersInfo(uint uiAction, uint uiParam, IntPtr pvParam, uint fWinIni); }'\n")
		b.WriteString("  }\n")
		b.WriteString("  if (-not [AgentDeckLangToggle]::SystemParametersInfo(0x005B, 0, [IntPtr]::Zero, 0)) {\n")
		b.WriteString("    throw ('SystemParametersInfo(SPI_SETLANGTOGGLE) failed: ' + (New-Object System.ComponentModel.Win32Exception([System.Runtime.InteropServices.Marshal]::GetLastWin32Error())).Message)\n")
		b.WriteString("  }\n")
	}
	for _, sp := range specials {
		writePSSpecialOp(&b, sp, sys)
	}

	b.WriteString("} catch {\n")
	b.WriteString("  $errors += $_.Exception.Message\n")
	b.WriteString("}\n")
	if strings.TrimSpace(resultJSONPath) != "" {
		b.WriteString("$res = @{ ok = ($errors.Count -eq 0); error = ($errors -join '; ') } | ConvertTo-Json -Compress\n")
		b.WriteString(fmt.Sprintf("Set-Content -LiteralPath %s -Value $res -Encoding UTF8\n", psQuote(resultJSONPath)))
	}
	return b.String()
}

func writePSRegOp(b *strings.Builder, op RegOp) {
	psPath := psRegDrivePath(op.Root, op.Path)
	valName := op.Name
	if valName == "" {
		valName = "(Default)"
	}

	switch op.Kind {
	case RegRaw:
		hive := "LocalMachine"
		switch strings.ToUpper(op.Root) {
		case "HKCU", "HKEY_CURRENT_USER":
			hive = "CurrentUser"
		case "HKCR", "HKEY_CLASSES_ROOT":
			hive = "ClassesRoot"
		case "HKU", "HKEY_USERS":
			hive = "Users"
		}
		b.WriteString(fmt.Sprintf("  $rawData = [Convert]::FromBase64String(%s)\n  $rawBase = [Microsoft.Win32.RegistryKey]::OpenBaseKey([Microsoft.Win32.RegistryHive]::%s, [Microsoft.Win32.RegistryView]::Default)\n", psQuote(base64.StdEncoding.EncodeToString(op.BinaryValue)), hive))
		b.WriteString(fmt.Sprintf("  try { $rawKey = $rawBase.CreateSubKey(%s); try { $rawResult = [AgentDeckRegistryBytes]::Set($rawKey.Handle, %s, 0, %d, $rawData, $rawData.Length); if ($rawResult -ne 0) { throw ('Registry restore failed: ' + $rawResult) } } finally { if ($null -ne $rawKey) { $rawKey.Close() } } } finally { $rawBase.Close() }\n", psQuote(op.Path), psQuote(op.Name), op.RawType))
	case RegDeleteKey:
		b.WriteString(fmt.Sprintf("  if (Test-Path -LiteralPath %s) { Remove-Item -LiteralPath %s -Recurse -Force }\n", psQuote(psPath), psQuote(psPath)))
	case RegDeleteValue:
		b.WriteString(fmt.Sprintf("  if (Test-Path -LiteralPath %s) { Remove-ItemProperty -LiteralPath %s -Name %s -Force -ErrorAction SilentlyContinue }\n", psQuote(psPath), psQuote(psPath), psQuote(valName)))
	case RegCreateKey:
		b.WriteString(fmt.Sprintf("  New-Item -Path %s -Force | Out-Null\n", psQuote(psPath)))
	case RegDWORD:
		b.WriteString(fmt.Sprintf("  if (-not (Test-Path -LiteralPath %s)) { New-Item -Path %s -Force | Out-Null }\n", psQuote(psPath), psQuote(psPath)))
		b.WriteString(fmt.Sprintf("  New-ItemProperty -LiteralPath %s -Name %s -PropertyType DWord -Value %d -Force | Out-Null\n", psQuote(psPath), psQuote(valName), op.DWORDValue))
	case RegExpandSZ:
		b.WriteString(fmt.Sprintf("  if (-not (Test-Path -LiteralPath %s)) { New-Item -Path %s -Force | Out-Null }\n", psQuote(psPath), psQuote(psPath)))
		b.WriteString(fmt.Sprintf("  New-ItemProperty -LiteralPath %s -Name %s -PropertyType ExpandString -Value %s -Force | Out-Null\n", psQuote(psPath), psQuote(valName), psQuote(op.StringValue)))
	case RegBinary:
		parts := make([]string, len(op.BinaryValue))
		for i, by := range op.BinaryValue {
			parts[i] = fmt.Sprintf("0x%02X", by)
		}
		arr := "@(" + strings.Join(parts, ",") + ")"
		b.WriteString(fmt.Sprintf("  if (-not (Test-Path -LiteralPath %s)) { New-Item -Path %s -Force | Out-Null }\n", psQuote(psPath), psQuote(psPath)))
		b.WriteString(fmt.Sprintf("  New-ItemProperty -LiteralPath %s -Name %s -PropertyType Binary -Value ([byte[]]%s) -Force | Out-Null\n", psQuote(psPath), psQuote(valName), arr))
	default:
		b.WriteString(fmt.Sprintf("  if (-not (Test-Path -LiteralPath %s)) { New-Item -Path %s -Force | Out-Null }\n", psQuote(psPath), psQuote(psPath)))
		if op.Name == "" {
			b.WriteString(fmt.Sprintf("  Set-Item -LiteralPath %s -Value %s -Force | Out-Null\n", psQuote(psPath), psQuote(op.StringValue)))
		} else {
			b.WriteString(fmt.Sprintf("  New-ItemProperty -LiteralPath %s -Name %s -PropertyType String -Value %s -Force | Out-Null\n", psQuote(psPath), psQuote(valName), psQuote(op.StringValue)))
		}
	}
}

func writePSRestoreSnap(b *strings.Builder, rs RegSnapshotValue) {
	if !rs.ValExisted {
		writePSRegOp(b, RegOp{Root: rs.Root, Path: rs.Path, Name: rs.Name, Kind: RegDeleteValue})
		return
	}
	writePSRegOp(b, RegOp{
		Root:        rs.Root,
		Path:        rs.Path,
		Name:        rs.Name,
		Kind:        rs.Kind,
		DWORDValue:  rs.DWORDValue,
		StringValue: rs.StringValue,
		BinaryValue: rs.BinaryValue,
	})
}

func writePSSpecialOp(b *strings.Builder, sp SpecialApplyItem, sys SystemOverview) {
	switch sp.SpecialID {
	case "ucpd":
		if sp.Value == "disabled" {
			b.WriteString("  schtasks.exe /Change /Disable /TN '\\Microsoft\\Windows\\AppxDeploymentClient\\UCPD velocity' 2>&1 | Out-Null\n")
			writePSRegOp(b, RegOp{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Services\UCPD`, Name: "Start", Kind: RegDWORD, DWORDValue: 4})
		} else {
			writePSRegOp(b, RegOp{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Services\UCPD`, Name: "Start", Kind: RegDWORD, DWORDValue: 1})
			b.WriteString("  schtasks.exe /Change /Enable /TN '\\Microsoft\\Windows\\AppxDeploymentClient\\UCPD velocity' 2>&1 | Out-Null\n")
		}
	case "hibernate":
		if sp.Value == "disabled" {
			b.WriteString("  & powercfg.exe /h off\n")
			b.WriteString(fmt.Sprintf("  if ($LASTEXITCODE -ne 0) { throw %s }\n", psQuote(i18n.Lookup("t_wintweak_ps_err_hibernate_off", "关闭系统休眠失败"))))
		} else {
			b.WriteString("  & powercfg.exe /h on\n")
			b.WriteString(fmt.Sprintf("  if ($LASTEXITCODE -ne 0) { throw %s }\n", psQuote(i18n.Lookup("t_wintweak_ps_err_hibernate_on", "启用系统休眠失败（设备固件可能不支持休眠）"))))
		}
	case "reserved_storage":
		if sp.Value == "disabled" {
			b.WriteString("  & DISM.exe /English /Online /Set-ReservedStorageState /State:Disabled | Out-Null\n")
			b.WriteString(fmt.Sprintf("  if ($LASTEXITCODE -ne 0) { throw %s }\n", psQuote(i18n.Lookup("t_wintweak_ps_err_reserved_storage_off", "禁用系统保留存储失败"))))
		} else {
			b.WriteString("  & DISM.exe /English /Online /Set-ReservedStorageState /State:Enabled | Out-Null\n")
			b.WriteString(fmt.Sprintf("  if ($LASTEXITCODE -ne 0) { throw %s }\n", psQuote(i18n.Lookup("t_wintweak_ps_err_reserved_storage_on", "启用系统保留存储失败（可能磁盘空间不足）"))))
		}
	case "bbr2":
		prov := "cubic"
		if sp.Value == "bbr2" {
			prov = "bbr2"
		}
		for _, tpl := range []string{"Internet", "InternetCustom", "Datacenter", "DatacenterCustom", "Compat"} {
			b.WriteString(fmt.Sprintf("  & netsh.exe int tcp set supplemental template=%s congestionprovider=%s | Out-Null\n", tpl, prov))
		}
	case "win_sudo":
		val := uint32(0)
		switch sp.Value {
		case "new_window":
			val = 1
		case "inline":
			val = 3
		}
		writePSRegOp(b, RegOp{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\Sudo`, Name: "Enabled", Kind: RegDWORD, DWORDValue: val})
	case "win_update_pause":
		p := `SOFTWARE\Microsoft\WindowsUpdate\UX\Settings`
		if sp.Value == "enabled" {
			writePSRegOp(b, RegOp{Root: "HKLM", Path: p, Name: "FlightSettingsMaxPauseDays", Kind: RegDWORD, DWORDValue: 7000})
			writePSRegOp(b, RegOp{Root: "HKLM", Path: p, Name: "PauseUpdatesStartTime", Kind: RegSZ, StringValue: "2024-01-01T00:00:00Z"})
			writePSRegOp(b, RegOp{Root: "HKLM", Path: p, Name: "PauseUpdatesExpiryTime", Kind: RegSZ, StringValue: "2042-07-07T09:59:52Z"})
			writePSRegOp(b, RegOp{Root: "HKLM", Path: p, Name: "PauseFeatureUpdatesStartTime", Kind: RegSZ, StringValue: "2024-01-01T00:00:00Z"})
			writePSRegOp(b, RegOp{Root: "HKLM", Path: p, Name: "PauseFeatureUpdatesEndTime", Kind: RegSZ, StringValue: "2042-07-07T09:59:52Z"})
			writePSRegOp(b, RegOp{Root: "HKLM", Path: p, Name: "PauseQualityUpdatesStartTime", Kind: RegSZ, StringValue: "2024-01-01T00:00:00Z"})
			writePSRegOp(b, RegOp{Root: "HKLM", Path: p, Name: "PauseQualityUpdatesEndTime", Kind: RegSZ, StringValue: "2042-07-07T09:59:52Z"})
		} else {
			for _, name := range []string{
				"FlightSettingsMaxPauseDays", "PauseUpdatesStartTime", "PauseUpdatesExpiryTime",
				"PauseFeatureUpdatesStartTime", "PauseFeatureUpdatesEndTime",
				"PauseQualityUpdatesStartTime", "PauseQualityUpdatesEndTime",
			} {
				writePSRegOp(b, RegOp{Root: "HKLM", Path: p, Name: name, Kind: RegDeleteValue})
			}
		}
	case "win_target_release":
		p := `SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate`
		if sp.Value == "enabled" {
			ver := strings.TrimSpace(sys.DisplayVersion)
			if ver == "" {
				ver = "24H2"
			}
			prod := "Windows 11"
			if !sys.IsWin11 && sys.BuildNumber > 0 && sys.BuildNumber < 22000 {
				prod = "Windows 10"
			}
			writePSRegOp(b, RegOp{Root: "HKLM", Path: p, Name: "ProductVersion", Kind: RegSZ, StringValue: prod})
			writePSRegOp(b, RegOp{Root: "HKLM", Path: p, Name: "TargetReleaseVersion", Kind: RegDWORD, DWORDValue: 1})
			writePSRegOp(b, RegOp{Root: "HKLM", Path: p, Name: "TargetReleaseVersionInfo", Kind: RegSZ, StringValue: ver})
		} else {
			for _, name := range []string{"ProductVersion", "TargetReleaseVersion", "TargetReleaseVersionInfo"} {
				writePSRegOp(b, RegOp{Root: "HKLM", Path: p, Name: name, Kind: RegDeleteValue})
			}
		}
	case "service_pcasvc":
		writePSServiceToggle(b, "PcaSvc", "auto", sp.Value == "enabled")
	case "service_dps":
		writePSServiceToggle(b, "DPS", "auto", sp.Value == "enabled")
	case "service_sysmain":
		writePSServiceToggle(b, "SysMain", "auto", sp.Value == "enabled")
	case "service_wsearch":
		writePSServiceToggle(b, "WSearch", "delayed-auto", sp.Value == "enabled")
	case "service_diagtrack":
		writePSServiceToggle(b, "DiagTrack", "auto", sp.Value == "enabled")
	case "service_wsaifabric":
		if sp.Value == "manual" {
			b.WriteString("  & sc.exe config WSAIFabricSvc start= demand 2>&1 | Out-Null\n")
			writePSRegOp(b, RegOp{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Services\WSAIFabricSvc`, Name: "Start", Kind: RegDWORD, DWORDValue: 3})
		} else {
			b.WriteString("  & sc.exe config WSAIFabricSvc start= auto 2>&1 | Out-Null\n")
			writePSRegOp(b, RegOp{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Services\WSAIFabricSvc`, Name: "Start", Kind: RegDWORD, DWORDValue: 2})
		}
	case "opt_sandbox":
		if sp.Value == "enabled" {
			b.WriteString("  Enable-WindowsOptionalFeature -Online -FeatureName 'Containers-DisposableClientVM' -All -NoRestart | Out-Null\n")
		} else {
			b.WriteString("  Disable-WindowsOptionalFeature -Online -FeatureName 'Containers-DisposableClientVM' -NoRestart | Out-Null\n")
		}
	case "opt_wsl":
		switch sp.Value {
		case "enabled":
			b.WriteString("  Enable-WindowsOptionalFeature -Online -FeatureName 'VirtualMachinePlatform' -All -NoRestart | Out-Null\n")
			b.WriteString("  Enable-WindowsOptionalFeature -Online -FeatureName 'Microsoft-Windows-Subsystem-Linux' -All -NoRestart | Out-Null\n")
		case "wsl1_only":
			b.WriteString("  Enable-WindowsOptionalFeature -Online -FeatureName 'Microsoft-Windows-Subsystem-Linux' -All -NoRestart | Out-Null\n")
			b.WriteString("  Disable-WindowsOptionalFeature -Online -FeatureName 'VirtualMachinePlatform' -NoRestart | Out-Null\n")
		case "vmp_only":
			b.WriteString("  Disable-WindowsOptionalFeature -Online -FeatureName 'Microsoft-Windows-Subsystem-Linux' -NoRestart | Out-Null\n")
			b.WriteString("  Enable-WindowsOptionalFeature -Online -FeatureName 'VirtualMachinePlatform' -All -NoRestart | Out-Null\n")
		default:
			b.WriteString("  Disable-WindowsOptionalFeature -Online -FeatureName 'Microsoft-Windows-Subsystem-Linux' -NoRestart | Out-Null\n")
			b.WriteString("  Disable-WindowsOptionalFeature -Online -FeatureName 'VirtualMachinePlatform' -NoRestart | Out-Null\n")
		}
	case "create_restore_point":
		desc := strings.TrimSpace(sp.Value)
		if desc == "" {
			desc = "AgentDeck System Tweak Restore Point"
		}
		b.WriteString("  $rpKey = 'HKLM:\\SOFTWARE\\Microsoft\\Windows NT\\CurrentVersion\\SystemRestore'\n")
		b.WriteString("  $srEnabled = (Get-ItemProperty -Path $rpKey -Name 'RPSessionInterval' -ErrorAction SilentlyContinue).RPSessionInterval\n")
		b.WriteString("  if (-not $srEnabled -or $srEnabled -eq 0) { Enable-ComputerRestore -Drive $env:SystemDrive }\n")
		b.WriteString(fmt.Sprintf("  Checkpoint-Computer -Description %s -RestorePointType 'MODIFY_SETTINGS' -ErrorAction Stop\n", psQuote(desc)))
	case "telemetry_tasks":
		tasks := []string{
			`\Microsoft\Windows\Application Experience\Microsoft Compatibility Appraiser`,
			`\Microsoft\Windows\Application Experience\Microsoft Compatibility Appraiser Exp`,
			`\Microsoft\Windows\Application Experience\ProgramDataUpdater`,
			`\Microsoft\Windows\Application Experience\StartupAppTask`,
			`\Microsoft\Windows\Customer Experience Improvement Program\Consolidator`,
			`\Microsoft\Windows\Customer Experience Improvement Program\UsbCeip`,
			`\Microsoft\Windows\DiskDiagnostic\Microsoft-Windows-DiskDiagnosticDataCollector`,
			`\Microsoft\Windows\Autochk\Proxy`,
			`\Microsoft\Windows\Windows Error Reporting\QueueReporting`,
		}
		flag := "/Enable"
		if sp.Value == "enabled" {
			flag = "/Disable"
		}
		for _, tn := range tasks {
			b.WriteString(fmt.Sprintf("  schtasks.exe /Change %s /TN %s 2>&1 | Out-Null\n", flag, psQuote(tn)))
		}
	case "ultimate_power":
		if sp.Value == "ultimate" {
			b.WriteString("  $out = (& powercfg.exe -duplicatescheme e9a42b02-d5df-448d-aa00-03f14749eb61 2>&1 | Out-String)\n")
			b.WriteString("  $guid = ''\n")
			b.WriteString("  if ($out -match '([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})') { $guid = $Matches[1] }\n")
			b.WriteString("  if (-not $guid) { $list = (& powercfg.exe /list | Out-String); if ($list -match '([0-9a-fA-F-]{36})\\s+\\([^)]*(Ultimate|卓越)') { $guid = $Matches[1] } }\n")
			b.WriteString("  if ($guid) { & powercfg.exe /setactive $guid | Out-Null } else { throw '未能创建或定位卓越性能电源计划' }\n")
		} else {
			b.WriteString("  & powercfg.exe /setactive 381b4222-f694-41f0-9685-ff5bb260df2e | Out-Null\n")
		}
	case "reload_lang_toggle":
		b.WriteString("  if (-not ('AgentDeckLangToggle' -as [type])) {\n")
		b.WriteString("    Add-Type -TypeDefinition 'using System; using System.Runtime.InteropServices; public static class AgentDeckLangToggle { [DllImport(\"user32.dll\", SetLastError = true)] public static extern bool SystemParametersInfo(uint uiAction, uint uiParam, IntPtr pvParam, uint fWinIni); }'\n")
		b.WriteString("  }\n")
		b.WriteString("  if (-not [AgentDeckLangToggle]::SystemParametersInfo(0x005B, 0, [IntPtr]::Zero, 0)) {\n")
		b.WriteString("    throw (New-Object System.ComponentModel.Win32Exception([System.Runtime.InteropServices.Marshal]::GetLastWin32Error()))\n")
		b.WriteString("  }\n")
	}
}

func writePSServiceToggle(b *strings.Builder, svcName, enableMode string, enable bool) {
	if enable {
		b.WriteString(fmt.Sprintf("  & sc.exe config %s start= %s | Out-Null\n", svcName, enableMode))
		b.WriteString(fmt.Sprintf("  & sc.exe start %s 2>&1 | Out-Null\n", svcName))
	} else {
		b.WriteString(fmt.Sprintf("  & sc.exe stop %s 2>&1 | Out-Null\n", svcName))
		b.WriteString(fmt.Sprintf("  & sc.exe config %s start= disabled | Out-Null\n", svcName))
	}
}
