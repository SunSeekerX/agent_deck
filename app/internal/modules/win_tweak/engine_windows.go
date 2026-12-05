//go:build windows

package wintweak

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
)

var (
	user32TweakDLL          = windows.NewLazySystemDLL("user32.dll")
	shell32TweakDLL         = windows.NewLazySystemDLL("shell32.dll")
	procSendMessageTimeoutW = user32TweakDLL.NewProc("SendMessageTimeoutW")
	procSHChangeNotify      = shell32TweakDLL.NewProc("SHChangeNotify")
	procShellExecuteExW     = shell32TweakDLL.NewProc("ShellExecuteExW")
)

const (
	hwndBroadcast       = 0xFFFF
	wmSettingChange     = 0x001A
	smtoAbortIfHung     = 0x0002
	shcneAssocChanged   = 0x08000000
	shcnfIDList         = 0x0000
	seeMaskNoCloseProc  = 0x00000040
	swHide              = 0
	swShowNormal        = 1
	errCancelledWindows = 1223
)

type shellExecuteInfoW struct {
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

type windowsBackend struct{}

// NewPlatformBackend 返回 Windows 原生注册表/服务/UAC 调优后端
func NewPlatformBackend() Backend {
	return &windowsBackend{}
}

// IsProcessElevated 判断当前 AgentDeck 进程是否已具备 Windows 管理员权限
func IsProcessElevated() bool {
	tok := windows.GetCurrentProcessToken()
	return tok.IsElevated()
}

func (w *windowsBackend) ProbeSystem(ctx context.Context) (SystemOverview, []AppXApp, []CuratedSoftware, error) {
	start := time.Now()
	sys := SystemOverview{
		Arch:                runtime.GOARCH,
		IsAdmin:             IsProcessElevated(),
		UCPDStatusLabel:     i18n.Lookup("t_wintweak_status_ucpd_not_found", "未检测到 UCPD 驱动（旧版系统）"),
		DefenderStatusLabel: i18n.Lookup("t_wintweak_status_not_detected", "未检测到"),
		ScannedAt:           time.Now(),
	}

	// 1. 纯 Go 零子进程读取 OS 版本、Build 与 CPU 型号
	if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, winreg.QUERY_VALUE); err == nil {
		prod, _, _ := k.GetStringValue("ProductName")
		disp, _, _ := k.GetStringValue("DisplayVersion")
		buildStr, _, _ := k.GetStringValue("CurrentBuildNumber")
		ubr, _, _ := k.GetIntegerValue("UBR")
		_ = k.Close()

		buildNum, _ := strconv.Atoi(strings.TrimSpace(buildStr))
		sys.BuildNumber = buildNum
		sys.IsWin11 = buildNum >= 22000
		if sys.IsWin11 && strings.Contains(prod, "Windows 10") {
			prod = strings.Replace(prod, "Windows 10", "Windows 11", 1)
		}
		sys.OSName = strings.TrimSpace(prod)
		if sys.OSName == "" {
			if sys.IsWin11 {
				sys.OSName = "Windows 11"
			} else {
				sys.OSName = "Windows 10"
			}
		}
		sys.DisplayVersion = strings.TrimSpace(disp)
		if buildNum > 0 {
			sys.FullBuild = fmt.Sprintf("%d.%d", buildNum, ubr)
		}
	}

	if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, winreg.QUERY_VALUE); err == nil {
		if cpu, _, err := k.GetStringValue("ProcessorNameString"); err == nil {
			sys.CPU = strings.TrimSpace(cpu)
		}
		_ = k.Close()
	}

	if p, err := exec.LookPath("pwsh.exe"); err == nil {
		sys.PowerShellPath = p
	} else if p, err := exec.LookPath("powershell.exe"); err == nil {
		sys.PowerShellPath = p
	}

	// 2. 纯 Go 读取 UCPD 驱动与 Windows Defender 服务/篡改防护状态
	w.probeUCPDAndDefenderReg(&sys)

	// 3. 纯 Go 快速扫描本机已安装软件注册表，匹配精选装机软件列表
	swList := CuratedSoftwareCatalog()
	w.probeInstalledSoftwareReg(swList)

	// 4. 单次有界隐藏 PowerShell 采集硬件信息（RAM/GPU/Disk）、UCPD 计划任务、Defender 实时状态、WinGet 与 AppX
	appxList := AppXCatalog()
	w.probeExtendedInfoPS(ctx, &sys, appxList)

	sys.ElapsedMs = time.Since(start).Milliseconds()
	return sys, appxList, swList, nil
}

func (w *windowsBackend) probeUCPDAndDefenderReg(sys *SystemOverview) {
	// UCPD 驱动服务状态
	if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\UCPD`, winreg.QUERY_VALUE); err == nil {
		st, _, err := k.GetIntegerValue("Start")
		_ = k.Close()
		if err == nil {
			sys.UCPDServiceDisabled = (st == 4)
			if sys.UCPDServiceDisabled {
				sys.UCPDStatusLabel = i18n.Lookup("t_wintweak_status_ucpd_disabled_reg", "已禁用（注册表锁定已解除）")
			} else {
				sys.UCPDStatusLabel = i18n.Lookup("t_wintweak_status_ucpd_enabled_default", "已启用（系统默认保护中）")
			}
		}
	}

	// Windows Defender 服务与篡改防护状态（严格只读）
	if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\WinDefend`, winreg.QUERY_VALUE); err == nil {
		st, _, _ := k.GetIntegerValue("Start")
		_ = k.Close()
		sys.DefenderPresent = true
		sys.DefenderRunning = st != 4
	}
	if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows Defender\Features`, winreg.QUERY_VALUE); err == nil {
		tp, _, err := k.GetIntegerValue("TamperProtection")
		_ = k.Close()
		if err == nil {
			sys.DefenderTamper = (tp == 5 || tp == 1)
		}
	}
	if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows Defender\Real-Time Protection`, winreg.QUERY_VALUE); err == nil {
		dis, _, err := k.GetIntegerValue("DisableRealtimeMonitoring")
		_ = k.Close()
		if err == nil {
			sys.DefenderRealtime = (dis == 0)
		} else {
			sys.DefenderRealtime = sys.DefenderRunning
		}
	} else {
		sys.DefenderRealtime = sys.DefenderRunning
	}

	switch {
	case !sys.DefenderPresent:
		sys.DefenderStatusLabel = i18n.Lookup("t_wintweak_status_defender_not_found", "未检测到 WinDefend 服务")
	case sys.DefenderRealtime && sys.DefenderTamper:
		sys.DefenderStatusLabel = i18n.Lookup("t_wintweak_status_defender_rt_tamper", "运行中 · 实时保护与篡改防护已开启")
	case sys.DefenderRealtime:
		sys.DefenderStatusLabel = i18n.Lookup("t_wintweak_status_defender_rt_only", "运行中 · 实时保护已开启")
	case sys.DefenderRunning:
		sys.DefenderStatusLabel = i18n.Lookup("t_wintweak_status_defender_svc_only", "服务已启用 · 实时保护已关闭")
	default:
		sys.DefenderStatusLabel = i18n.Lookup("t_wintweak_status_defender_disabled", "服务已禁用")
	}
}

func (w *windowsBackend) probeInstalledSoftwareReg(list []CuratedSoftware) {
	type installedEntry struct {
		name    string
		version string
	}
	var installed []installedEntry
	scanRoot := func(root winreg.Key, subPath string) {
		k, err := winreg.OpenKey(root, subPath, winreg.ENUMERATE_SUB_KEYS)
		if err != nil {
			return
		}
		defer k.Close()
		names, err := k.ReadSubKeyNames(-1)
		if err != nil {
			return
		}
		for _, sub := range names {
			sk, err := winreg.OpenKey(k, sub, winreg.QUERY_VALUE)
			if err != nil {
				continue
			}
			dn, _, _ := sk.GetStringValue("DisplayName")
			dv, _, _ := sk.GetStringValue("DisplayVersion")
			_ = sk.Close()
			if strings.TrimSpace(dn) != "" {
				installed = append(installed, installedEntry{name: strings.ToLower(dn), version: strings.TrimSpace(dv)})
			}
		}
	}

	scanRoot(winreg.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`)
	scanRoot(winreg.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`)
	scanRoot(winreg.CURRENT_USER, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`)

	for i := range list {
		for _, hint := range list[i].RegHints {
			h := strings.ToLower(strings.TrimSpace(hint))
			if h == "" {
				continue
			}
			for _, ent := range installed {
				if strings.Contains(ent.name, h) {
					list[i].Installed = true
					if list[i].Version == "" {
						list[i].Version = ent.version
					}
					break
				}
			}
			if list[i].Installed {
				break
			}
		}
		// Windows Terminal 与 Git 兜底 LookPath 检测
		if !list[i].Installed && list[i].ID == "wt" {
			if _, err := exec.LookPath("wt.exe"); err == nil {
				list[i].Installed = true
			}
		}
		if !list[i].Installed && list[i].ID == "git" {
			if _, err := exec.LookPath("git.exe"); err == nil {
				list[i].Installed = true
			}
		}
	}
}

type psProbePayload struct {
	MemGB       float64 `json:"memGb"`
	GPU         string  `json:"gpu"`
	DiskSummary string  `json:"diskSummary"`
	UCPDTaskDis bool    `json:"ucpdTaskDisabled"`
	WinGetVer   string  `json:"wingetVer"`
	AppX        []struct {
		Name     string `json:"Name"`
		FullName string `json:"PackageFullName"`
		Version  string `json:"Version"`
	} `json:"appx"`
}

func (w *windowsBackend) probeExtendedInfoPS(ctx context.Context, sys *SystemOverview, appxList []AppXApp) {
	script := `
$ErrorActionPreference = 'SilentlyContinue'
$mem = [Math]::Round(((Get-CimInstance Win32_ComputerSystem).TotalPhysicalMemory / 1GB), 1)
$gpus = @(Get-CimInstance Win32_VideoController | Select-Object -ExpandProperty Name | Where-Object { $_ -and $_ -notmatch 'Microsoft Basic' })
$gpu = ($gpus | Select-Object -First 2) -join ' + '
$disks = @(Get-CimInstance Win32_DiskDrive | ForEach-Object { "$([Math]::Round($_.Size/1GB,0))GB" })
$diskSum = ($disks | Select-Object -First 3) -join ' + '
$ucpdDis = $false
$t = Get-ScheduledTask -TaskPath '\Microsoft\Windows\AppxDeploymentClient\' -TaskName 'UCPD velocity'
if ($t -and $t.State -eq 'Disabled') { $ucpdDis = $true }
$wg = ''
if (Get-Command winget.exe -ErrorAction SilentlyContinue) {
  $wg = ((& winget.exe --version 2>$null) | Select-Object -First 1)
}
$pkgs = @(Get-AppxPackage | Select-Object Name, PackageFullName, Version)
@{
  memGb = $mem
  gpu = $gpu
  diskSummary = $diskSum
  ucpdTaskDisabled = $ucpdDis
  wingetVer = [string]$wg
  appx = $pkgs
} | ConvertTo-Json -Depth 4 -Compress
`
	out, err := runHiddenCmd(ctx, 8*time.Second, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	if err != nil || strings.TrimSpace(out) == "" {
		return
	}
	idx := strings.IndexByte(out, '{')
	if idx < 0 {
		return
	}
	var payload psProbePayload
	if json.Unmarshal([]byte(out[idx:]), &payload) != nil {
		return
	}
	if payload.MemGB > 0 {
		sys.MemoryTotalGB = payload.MemGB
	}
	if strings.TrimSpace(payload.GPU) != "" {
		sys.GPU = strings.TrimSpace(payload.GPU)
	}
	if strings.TrimSpace(payload.DiskSummary) != "" {
		sys.DiskSummary = strings.TrimSpace(payload.DiskSummary)
	}
	sys.UCPDTaskDisabled = payload.UCPDTaskDis
	if sys.UCPDServiceDisabled && sys.UCPDTaskDisabled {
		sys.UCPDStatusLabel = i18n.Lookup("t_wintweak_status_ucpd_disabled_full", "已禁用（服务与自愈任务均已停用）")
	} else if sys.UCPDServiceDisabled {
		sys.UCPDStatusLabel = i18n.Lookup("t_wintweak_status_ucpd_disabled_svc_only", "服务已禁用（建议同时停用自愈任务）")
	}
	if wg := strings.TrimSpace(payload.WinGetVer); wg != "" {
		sys.WinGetAvailable = true
		sys.WinGetVersion = wg
	}

	for i := range appxList {
		pat := strings.ToLower(strings.TrimSpace(appxList[i].PackagePattern))
		if pat == "" {
			continue
		}
		for _, pkg := range payload.AppX {
			if strings.Contains(strings.ToLower(pkg.Name), pat) || strings.Contains(strings.ToLower(pkg.FullName), pat) {
				appxList[i].Installed = true
				appxList[i].PackageFullName = pkg.FullName
				appxList[i].Version = pkg.Version
				break
			}
		}
	}
}

func openRootKey(root string) (winreg.Key, error) {
	switch strings.ToUpper(strings.TrimSpace(root)) {
	case "HKCU", "HKEY_CURRENT_USER":
		return winreg.CURRENT_USER, nil
	case "HKLM", "HKEY_LOCAL_MACHINE":
		return winreg.LOCAL_MACHINE, nil
	default:
		return 0, i18n.NewError("t_wintweak_err_unsupported_reg_root", "不支持的注册表根键: {root}", i18n.Args{"root": root}, nil)
	}
}

func (w *windowsBackend) ReadRegValue(root, path, name string) (RegSnapshotValue, error) {
	rk, err := openRootKey(root)
	if err != nil {
		return RegSnapshotValue{}, err
	}
	snap := RegSnapshotValue{
		Root: strings.ToUpper(strings.TrimSpace(root)),
		Path: path,
		Name: name,
	}
	k, err := winreg.OpenKey(rk, path, winreg.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, winreg.ErrNotExist) {
			return snap, nil
		}
		return snap, err
	}
	defer k.Close()
	snap.KeyExisted = true

	_, valType, err := k.GetValue(name, nil)
	if err != nil {
		if errors.Is(err, winreg.ErrNotExist) {
			return snap, nil
		}
		return snap, err
	}
	snap.ValExisted = true
	switch valType {
	case winreg.DWORD:
		iv, _, err := k.GetIntegerValue(name)
		if err != nil {
			return snap, err
		}
		snap.Kind = RegDWORD
		snap.DWORDValue = uint32(iv)
	case winreg.EXPAND_SZ:
		sv, _, err := k.GetStringValue(name)
		if err != nil {
			return snap, err
		}
		snap.Kind = RegExpandSZ
		snap.StringValue = sv
	case winreg.BINARY:
		buf, _, err := k.GetBinaryValue(name)
		if err != nil {
			return snap, err
		}
		snap.Kind = RegBinary
		snap.BinaryValue = buf
	default:
		sv, _, err := k.GetStringValue(name)
		if err != nil {
			return snap, err
		}
		snap.Kind = RegSZ
		snap.StringValue = sv
	}
	return snap, nil
}

func (w *windowsBackend) RegKeyExists(root, path string) (bool, error) {
	rk, err := openRootKey(root)
	if err != nil {
		return false, err
	}
	k, err := winreg.OpenKey(rk, path, winreg.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, winreg.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	_ = k.Close()
	return true, nil
}

func (w *windowsBackend) ApplyRegOps(ops []RegOp) error {
	for _, op := range ops {
		rk, err := openRootKey(op.Root)
		if err != nil {
			return err
		}
		switch op.Kind {
		case RegDeleteKey:
			if err := deleteKeyRecursive(rk, op.Path); err != nil && !errors.Is(err, winreg.ErrNotExist) {
				return i18n.NewError("t_wintweak_err_reg_delete_key", "删除注册表键 {root}\\{path} 失败", i18n.Args{"root": op.Root, "path": op.Path}, err)
			}
		case RegDeleteValue:
			k, err := winreg.OpenKey(rk, op.Path, winreg.SET_VALUE)
			if err != nil {
				if errors.Is(err, winreg.ErrNotExist) {
					continue
				}
				return i18n.NewError("t_wintweak_err_reg_open_key", "打开注册表键 {root}\\{path} 失败", i18n.Args{"root": op.Root, "path": op.Path}, err)
			}
			derr := k.DeleteValue(op.Name)
			_ = k.Close()
			if derr != nil && !errors.Is(derr, winreg.ErrNotExist) {
				return i18n.NewError("t_wintweak_err_reg_delete_val", "删除注册表值 {root}\\{path}\\{name} 失败", i18n.Args{"root": op.Root, "path": op.Path, "name": op.Name}, derr)
			}
		case RegCreateKey:
			k, _, err := winreg.CreateKey(rk, op.Path, winreg.SET_VALUE)
			if err != nil {
				return i18n.NewError("t_wintweak_err_reg_create_key", "创建注册表键 {root}\\{path} 失败", i18n.Args{"root": op.Root, "path": op.Path}, err)
			}
			_ = k.Close()
		default:
			k, _, err := winreg.CreateKey(rk, op.Path, winreg.SET_VALUE)
			if err != nil {
				return i18n.NewError("t_wintweak_err_reg_open_create_key", "打开/创建注册表键 {root}\\{path} 失败", i18n.Args{"root": op.Root, "path": op.Path}, err)
			}
			var werr error
			switch op.Kind {
			case RegDWORD:
				werr = k.SetDWordValue(op.Name, op.DWORDValue)
			case RegExpandSZ:
				werr = k.SetExpandStringValue(op.Name, op.StringValue)
			case RegBinary:
				werr = k.SetBinaryValue(op.Name, op.BinaryValue)
			default:
				werr = k.SetStringValue(op.Name, op.StringValue)
			}
			_ = k.Close()
			if werr != nil {
				return i18n.NewError("t_wintweak_err_reg_write_val", "写入注册表 {root}\\{path}\\{name} 失败", i18n.Args{"root": op.Root, "path": op.Path, "name": op.Name}, werr)
			}
		}
	}
	return nil
}

func deleteKeyRecursive(root winreg.Key, path string) error {
	k, err := winreg.OpenKey(root, path, winreg.ENUMERATE_SUB_KEYS|winreg.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, winreg.ErrNotExist) {
			return nil
		}
		return err
	}
	subNames, err := k.ReadSubKeyNames(-1)
	_ = k.Close()
	if err == nil {
		for _, sub := range subNames {
			if derr := deleteKeyRecursive(root, path+`\`+sub); derr != nil {
				return derr
			}
		}
	}
	return winreg.DeleteKey(root, path)
}

func (w *windowsBackend) RestoreRegSnapshots(snaps []RegSnapshotValue) error {
	ops := make([]RegOp, 0, len(snaps))
	for _, rs := range snaps {
		if !rs.ValExisted {
			ops = append(ops, RegOp{Root: rs.Root, Path: rs.Path, Name: rs.Name, Kind: RegDeleteValue})
			continue
		}
		ops = append(ops, RegOp{
			Root:        rs.Root,
			Path:        rs.Path,
			Name:        rs.Name,
			Kind:        rs.Kind,
			DWORDValue:  rs.DWORDValue,
			StringValue: rs.StringValue,
			BinaryValue: rs.BinaryValue,
		})
	}
	return w.ApplyRegOps(ops)
}

func (w *windowsBackend) ReadSpecial(ctx context.Context, specialID string, sys SystemOverview) (string, bool, error) {
	switch specialID {
	case "ucpd":
		v, err := w.ReadRegValue("HKLM", `SYSTEM\CurrentControlSet\Services\UCPD`, "Start")
		if err != nil || !v.KeyExisted {
			return "enabled", false, nil
		}
		if v.ValExisted && v.DWORDValue == 4 {
			return "disabled", true, nil
		}
		return "enabled", true, nil
	case "win_update_pause":
		v, err := w.ReadRegValue("HKLM", `SOFTWARE\Microsoft\WindowsUpdate\UX\Settings`, "PauseUpdatesExpiryTime")
		if err != nil || !v.ValExisted {
			return "disabled", true, nil
		}
		if t, perr := time.Parse(time.RFC3339, strings.TrimSpace(v.StringValue)); perr == nil && t.After(time.Now()) {
			return "enabled", true, nil
		}
		return "disabled", true, nil
	case "win_target_release":
		v, err := w.ReadRegValue("HKLM", `SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate`, "TargetReleaseVersion")
		if err == nil && v.ValExisted && v.DWORDValue == 1 {
			return "enabled", true, nil
		}
		return "disabled", true, nil
	case "win_sudo":
		supported := sys.BuildNumber >= 26100
		v, err := w.ReadRegValue("HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\Sudo`, "Enabled")
		if err != nil || !v.ValExisted {
			return "disabled", supported, nil
		}
		switch v.DWORDValue {
		case 1:
			return "new_window", true, nil
		case 2, 3:
			return "inline", true, nil
		default:
			return "disabled", supported, nil
		}
	case "hibernate":
		v, err := w.ReadRegValue("HKLM", `SYSTEM\CurrentControlSet\Control\Power`, "HibernateEnabled")
		if err == nil && v.ValExisted {
			if v.DWORDValue != 0 {
				return "enabled", true, nil
			}
			return "disabled", true, nil
		}
		if _, err := os.Stat(`C:\hiberfil.sys`); err == nil {
			return "enabled", true, nil
		}
		return "disabled", true, nil
	case "reserved_storage":
		v, err := w.ReadRegValue("HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\ReserveManager`, "ShippedWithReserves")
		if err == nil && v.ValExisted {
			if v.DWORDValue != 0 {
				return "enabled", true, nil
			}
			return "disabled", true, nil
		}
		return "enabled", true, nil
	case "bbr2":
		out, err := runHiddenCmd(ctx, 3*time.Second, "netsh.exe", "int", "tcp", "show", "supplemental")
		if err != nil {
			return "cubic", sys.BuildNumber >= 22621, nil
		}
		if strings.Contains(strings.ToLower(out), "bbr2") {
			return "bbr2", true, nil
		}
		return "cubic", sys.BuildNumber >= 22621, nil
	case "service_pcasvc":
		return w.readServiceEnabled("PcaSvc"), true, nil
	case "service_dps":
		return w.readServiceEnabled("DPS"), true, nil
	case "service_sysmain":
		return w.readServiceEnabled("SysMain"), true, nil
	case "service_wsearch":
		return w.readServiceEnabled("WSearch"), true, nil
	case "telemetry_tasks":
		out, err := runHiddenCmd(ctx, 4*time.Second, "schtasks.exe", "/Query", "/TN", `\Microsoft\Windows\Application Experience\Microsoft Compatibility Appraiser`, "/FO", "CSV", "/NH")
		if err != nil {
			return "disabled", true, nil
		}
		lo := strings.ToLower(out)
		if strings.Contains(lo, "disabled") || strings.Contains(out, "已禁用") {
			return "enabled", true, nil
		}
		return "disabled", true, nil
	case "ultimate_power":
		out, err := runHiddenCmd(ctx, 3*time.Second, "powercfg.exe", "/getactivescheme")
		if err != nil {
			return "balanced", true, nil
		}
		lo := strings.ToLower(out)
		if strings.Contains(lo, "ultimate") || strings.Contains(out, "卓越") || strings.Contains(lo, "e9a42b02-d5df-448d-aa00-03f14749eb61") {
			return "ultimate", true, nil
		}
		return "balanced", true, nil
	default:
		return "", false, i18n.NewError("t_wintweak_err_unknown_special", "未知系统调优项: {id}", i18n.Args{"id": specialID}, nil)
	}
}

func (w *windowsBackend) readServiceEnabled(svcName string) string {
	v, err := w.ReadRegValue("HKLM", `SYSTEM\CurrentControlSet\Services\`+svcName, "Start")
	if err != nil || !v.ValExisted {
		return "enabled"
	}
	if v.DWORDValue == 4 {
		return "disabled"
	}
	return "enabled"
}

func (w *windowsBackend) ApplySpecial(ctx context.Context, specialID, value string, sys SystemOverview) error {
	// 复用统一的 PowerShell 单条安全执行逻辑（当前进程已为管理员时静默运行，零黑框）
	return w.runBatchScript(ctx, nil, nil, []SpecialApplyItem{{SpecialID: specialID, Value: value}}, sys, false)
}

func (w *windowsBackend) ApplyElevatedBatch(ctx context.Context, regOps []RegOp, restoreSnaps []RegSnapshotValue, specials []SpecialApplyItem, sys SystemOverview) error {
	return w.runBatchScript(ctx, regOps, restoreSnaps, specials, sys, !IsProcessElevated())
}

func (w *windowsBackend) runBatchScript(ctx context.Context, regOps []RegOp, restoreSnaps []RegSnapshotValue, specials []SpecialApplyItem, sys SystemOverview, elevate bool) error {
	stamp := fmt.Sprintf("agentdeck_tweak_%d", time.Now().UnixNano())
	tmpDir := appcfg.TempDir()
	scriptPath := filepath.Join(tmpDir, stamp+".ps1")
	resultPath := filepath.Join(tmpDir, stamp+".result.json")
	defer os.Remove(scriptPath)
	defer os.Remove(resultPath)

	script := BuildElevatedScript(regOps, restoreSnaps, specials, sys, resultPath)
	// 写入 UTF-8 BOM 以确保 Windows PowerShell 5.1 正确解析多语言错误文案
	bom := append([]byte{0xEF, 0xBB, 0xBF}, []byte(script)...)
	if err := os.WriteFile(scriptPath, bom, 0o600); err != nil {
		return i18n.NewError("t_wintweak_err_write_temp_script", "写入临时执行脚本失败", nil, err)
	}

	if err := appcfg.RecordTemporaryFiles(scriptPath); err != nil {
		return err
	}

	if elevate {
		params := fmt.Sprintf("-NoProfile -NonInteractive -WindowStyle Hidden -ExecutionPolicy Bypass -File %q", scriptPath)
		if err := shellExecuteRunAsWait("powershell.exe", params, 120*time.Second); err != nil {
			return err
		}
	} else {
		_, err := runHiddenCmd(ctx, 60*time.Second, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath)
		if err != nil {
			// 继续读取 result.json 以提取更友好的本地化原因
			if raw, rerr := os.ReadFile(resultPath); rerr == nil {
				var res struct {
					OK    bool   `json:"ok"`
					Error string `json:"error"`
				}
				if json.Unmarshal(trimUTF8BOM(raw), &res) == nil && res.Error != "" {
					return errors.New(res.Error)
				}
			}
			return i18n.NewError("t_wintweak_err_exec_tweak_cmd", "执行系统调优命令失败", nil, err)
		}
	}

	raw, err := os.ReadFile(resultPath)
	if err != nil {
		return i18n.NewError("t_wintweak_err_read_elevated_result", "未读取到提权执行结果（操作可能被中断或安全软件拦截）", nil, nil)
	}
	var res struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(trimUTF8BOM(raw), &res); err != nil {
		return i18n.NewError("t_wintweak_err_parse_exec_result", "解析执行结果失败", nil, err)
	}
	if !res.OK {
		if res.Error == "" {
			return i18n.NewError("t_wintweak_err_unknown_exec", "未知系统执行错误", nil, nil)
		}
		return errors.New(res.Error)
	}
	return nil
}

func trimUTF8BOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		return b[3:]
	}
	return b
}

func shellExecuteRunAsWait(file, params string, timeout time.Duration) error {
	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return err
	}
	paramsPtr, err := windows.UTF16PtrFromString(params)
	if err != nil {
		return err
	}

	sei := shellExecuteInfoW{
		fMask:        seeMaskNoCloseProc,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		nShow:        swHide,
	}
	sei.cbSize = uint32(unsafe.Sizeof(sei))

	r, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if r == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno == errCancelledWindows {
			return i18n.NewError("t_wintweak_err_uac_cancelled", "已取消管理员 UAC 授权，系统级设置未做任何修改", nil, nil)
		}
		return i18n.NewError("t_wintweak_err_uac_trigger", "触发 Windows UAC 管理员授权失败: {err}", i18n.Args{"err": callErr}, nil)
	}
	if sei.hProcess != 0 {
		defer windows.CloseHandle(sei.hProcess)
		ms := uint32(timeout.Milliseconds())
		if ms == 0 {
			ms = 120000
		}
		event, werr := windows.WaitForSingleObject(sei.hProcess, ms)
		if werr != nil {
			return i18n.NewError("t_wintweak_err_wait_elevated", "等待提权任务完成失败", nil, werr)
		}
		if event == uint32(windows.WAIT_TIMEOUT) {
			_ = windows.TerminateProcess(sei.hProcess, 1)
			return i18n.NewError("t_wintweak_err_elevated_timeout", "提权执行超时，已安全终止子进程", nil, nil)
		}
	}
	return nil
}

func (w *windowsBackend) NotifyShellChanged() {
	if ptr, err := windows.UTF16PtrFromString("Environment"); err == nil {
		var result uintptr
		_, _, _ = procSendMessageTimeoutW.Call(
			hwndBroadcast, wmSettingChange, 0,
			uintptr(unsafe.Pointer(ptr)), smtoAbortIfHung, 1500, uintptr(unsafe.Pointer(&result)),
		)
	}
	if ptr, err := windows.UTF16PtrFromString("ShellState"); err == nil {
		var result uintptr
		_, _, _ = procSendMessageTimeoutW.Call(
			hwndBroadcast, wmSettingChange, 0,
			uintptr(unsafe.Pointer(ptr)), smtoAbortIfHung, 1500, uintptr(unsafe.Pointer(&result)),
		)
	}
	_, _, _ = procSHChangeNotify.Call(shcneAssocChanged, shcnfIDList, 0, 0)
}

func (w *windowsBackend) RestartExplorer(ctx context.Context) error {
	_, _ = runHiddenCmd(ctx, 5*time.Second, "taskkill.exe", "/F", "/IM", "explorer.exe")
	time.Sleep(350 * time.Millisecond)
	cmd := exec.Command("explorer.exe")
	return cmd.Start()
}

func (w *windowsBackend) FlushDNSCache(ctx context.Context) error {
	_, err := runHiddenCmd(ctx, 6*time.Second, "ipconfig.exe", "/flushdns")
	return err
}

func (w *windowsBackend) RefreshIconCache(ctx context.Context) error {
	// 通过官方 ie4uinit 刷新图标缓存并广播壳层变更
	_, _ = runHiddenCmd(ctx, 6*time.Second, "ie4uinit.exe", "-show")
	w.NotifyShellChanged()
	return nil
}

func (w *windowsBackend) LaunchQuickTool(tool QuickTool) error {
	if strings.Contains(tool.Command, ":") && !strings.Contains(tool.Command, `\`) {
		cmd := exec.Command("cmd.exe", "/C", "start", "", tool.Command)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		return cmd.Start()
	}
	if tool.NeedsAdmin && !IsProcessElevated() {
		params := strings.Join(tool.Args, " ")
		verbPtr, _ := windows.UTF16PtrFromString("runas")
		filePtr, _ := windows.UTF16PtrFromString(tool.Command)
		paramsPtr, _ := windows.UTF16PtrFromString(params)
		sei := shellExecuteInfoW{
			lpVerb:       verbPtr,
			lpFile:       filePtr,
			lpParameters: paramsPtr,
			nShow:        swShowNormal,
		}
		sei.cbSize = uint32(unsafe.Sizeof(sei))
		r, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
		if r == 0 {
			if errno, ok := callErr.(syscall.Errno); ok && errno == errCancelledWindows {
				return i18n.NewError("t_wintweak_err_uac_cancelled_short", "已取消 UAC 授权", nil, nil)
			}
			return i18n.NewError("t_wintweak_err_launch_tool", "启动工具失败: {err}", i18n.Args{"err": callErr}, nil)
		}
		return nil
	}
	cmd := exec.Command(tool.Command, tool.Args...)
	return cmd.Start()
}

func (w *windowsBackend) OpenHostsFile() error {
	hostsPath := filepath.Join(os.Getenv("SystemRoot"), "System32", "drivers", "etc", "hosts")
	if hostsPath == "" {
		hostsPath = `C:\Windows\System32\drivers\etc\hosts`
	}
	if IsProcessElevated() {
		return exec.Command("notepad.exe", hostsPath).Start()
	}
	verbPtr, _ := windows.UTF16PtrFromString("runas")
	filePtr, _ := windows.UTF16PtrFromString("notepad.exe")
	paramsPtr, _ := windows.UTF16PtrFromString(`"` + hostsPath + `"`)
	sei := shellExecuteInfoW{
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		nShow:        swShowNormal,
	}
	sei.cbSize = uint32(unsafe.Sizeof(sei))
	r, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if r == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno == errCancelledWindows {
			return i18n.NewError("t_wintweak_err_hosts_uac_cancelled", "已取消管理员编辑 HOSTS 授权", nil, nil)
		}
		return i18n.NewError("t_wintweak_err_hosts_open", "打开 HOSTS 失败: {err}", i18n.Args{"err": callErr}, nil)
	}
	return nil
}

func (w *windowsBackend) RelaunchAsAdmin() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	params := buildRelaunchAdminParams(os.Args[1:])
	verbPtr, _ := windows.UTF16PtrFromString("runas")
	filePtr, _ := windows.UTF16PtrFromString(exe)
	paramsPtr, _ := windows.UTF16PtrFromString(params)
	sei := shellExecuteInfoW{
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		nShow:        swShowNormal,
	}
	sei.cbSize = uint32(unsafe.Sizeof(sei))
	r, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if r == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno == errCancelledWindows {
			return i18n.NewError("t_wintweak_err_relaunch_uac_cancelled", "已取消管理员权限重启", nil, nil)
		}
		return i18n.NewError("t_wintweak_err_relaunch_admin", "请求以管理员重启失败: {err}", i18n.Args{"err": callErr}, nil)
	}
	return nil
}

// buildRelaunchAdminParams 透传当前启动参数（保留 --portable/--data-dir/--config 等隔离上下文），
// 过滤已有的 --relaunch-wait 并追加单次 --relaunch-wait 以等待旧普通权限实例释放单实例锁。
func buildRelaunchAdminParams(args []string) string {
	out := make([]string, 0, len(args)+1)
	for _, a := range args {
		low := strings.ToLower(strings.TrimSpace(a))
		if low == "--relaunch-wait" || low == "-relaunch-wait" ||
			strings.HasPrefix(low, "--relaunch-wait=") || strings.HasPrefix(low, "-relaunch-wait=") {
			continue
		}
		out = append(out, quoteWinCommandLineArg(a))
	}
	out = append(out, "--relaunch-wait")
	return strings.Join(out, " ")
}

// quoteWinCommandLineArg 按 Windows CommandLineToArgvW 规范安全转义单个参数中的空格、引号与末尾反斜杠。
func quoteWinCommandLineArg(arg string) string {
	if arg != "" && !strings.ContainsAny(arg, " \t\n\r\"") {
		return arg
	}
	var b strings.Builder
	b.WriteByte('"')
	bs := 0
	for i := 0; i < len(arg); i++ {
		switch arg[i] {
		case '\\':
			bs++
		case '"':
			for j := 0; j < bs*2; j++ {
				b.WriteByte('\\')
			}
			b.WriteString(`\"`)
			bs = 0
		default:
			for j := 0; j < bs; j++ {
				b.WriteByte('\\')
			}
			b.WriteByte(arg[i])
			bs = 0
		}
	}
	for j := 0; j < bs*2; j++ {
		b.WriteByte('\\')
	}
	b.WriteByte('"')
	return b.String()
}

func runHiddenCmd(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	return string(out), err
}
