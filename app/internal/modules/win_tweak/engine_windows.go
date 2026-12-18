//go:build windows

package wintweak

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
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
	kernel32TweakDLL           = windows.NewLazySystemDLL("kernel32.dll")
	user32TweakDLL             = windows.NewLazySystemDLL("user32.dll")
	shell32TweakDLL            = windows.NewLazySystemDLL("shell32.dll")
	powrprofTweakDLL           = windows.NewLazySystemDLL("powrprof.dll")
	dnsapiTweakDLL             = windows.NewLazySystemDLL("dnsapi.dll")
	procGlobalMemoryStatusEx   = kernel32TweakDLL.NewProc("GlobalMemoryStatusEx")
	procGetLogicalDrives       = kernel32TweakDLL.NewProc("GetLogicalDrives")
	procGetDriveTypeW          = kernel32TweakDLL.NewProc("GetDriveTypeW")
	procGetDiskFreeSpaceExW    = kernel32TweakDLL.NewProc("GetDiskFreeSpaceExW")
	procSendMessageTimeoutW    = user32TweakDLL.NewProc("SendMessageTimeoutW")
	procSystemParametersInfoW  = user32TweakDLL.NewProc("SystemParametersInfoW")
	procSHChangeNotify         = shell32TweakDLL.NewProc("SHChangeNotify")
	procShellExecuteExW        = shell32TweakDLL.NewProc("ShellExecuteExW")
	procCallNtPowerInformation = powrprofTweakDLL.NewProc("CallNtPowerInformation")
	procPowerGetActiveScheme   = powrprofTweakDLL.NewProc("PowerGetActiveScheme")
	procPowerReadFriendlyName  = powrprofTweakDLL.NewProc("PowerReadFriendlyName")
	procDnsFlushResolverCache  = dnsapiTweakDLL.NewProc("DnsFlushResolverCache")
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

const (
	hwndBroadcast       = 0xFFFF
	wmSettingChange     = 0x001A
	smtoAbortIfHung     = 0x0002
	spiSetLangToggle    = 0x005B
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

	// 4. 纯 Win32 API + 注册表零子进程采集硬件（RAM/GPU/Disk/S0 待机）、UCPD 计划任务、WinGet 与 AppX，
	// 仅在 AppX 注册表仓库不可访问时才触发单次有界 PowerShell 兜底。
	appxList := AppXCatalog()
	w.probeExtendedInfoNative(ctx, &sys, appxList)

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
	var installed []installedRegSoftware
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
			dp, _, _ := sk.GetStringValue("Publisher")
			dv, _, _ := sk.GetStringValue("DisplayVersion")
			_ = sk.Close()
			if strings.TrimSpace(dn) != "" {
				installed = append(installed, installedRegSoftware{
					Name:      strings.TrimSpace(dn),
					Publisher: strings.TrimSpace(dp),
					Version:   strings.TrimSpace(dv),
				})
			}
		}
	}

	scanRoot(winreg.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`)
	scanRoot(winreg.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`)
	scanRoot(winreg.CURRENT_USER, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`)

	applyInstalledRegSoftwareMatches(list, installed)

	for i := range list {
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
	PowerCfgA   string  `json:"powerCfgA"`
	AppX        []struct {
		Name     string `json:"Name"`
		FullName string `json:"PackageFullName"`
		Version  string `json:"Version"`
	} `json:"appx"`
}

func (w *windowsBackend) probeExtendedInfoNative(ctx context.Context, sys *SystemOverview, appxList []AppXApp) {
	// 1. 物理内存容量：kernel32!GlobalMemoryStatusEx
	if gb := probeMemoryTotalGBNative(); gb > 0 {
		sys.MemoryTotalGB = gb
	}

	// 2. 显卡摘要：直读 Display Class 注册表
	if gpu := probeGPUSummaryReg(); gpu != "" {
		sys.GPU = gpu
	}

	// 3. 本地固定盘容量摘要：Win32 GetLogicalDrives + GetDriveType + GetDiskFreeSpaceEx
	if disks := probeDiskSummaryNative(); disks != "" {
		sys.DiskSummary = disks
	}

	// 4. 现代待机（S0 Low Power Idle）：powrprof!CallNtPowerInformation(SystemPowerCapabilities)
	if s0, ok := probeModernStandbyNative(); ok {
		sys.SupportsModernStandby = s0
	} else if out, err := runHiddenCmd(ctx, 3*time.Second, "powercfg.exe", "/a"); err == nil {
		sys.SupportsModernStandby = ParsePowerCfgModernStandby(out)
	}

	// 5. UCPD 自愈计划任务状态：优先直读 System32\Tasks XML，无权限时回退轻量 schtasks.exe
	if dis, ok := readScheduledTaskDisabledNative(ctx, `Microsoft\Windows\AppxDeploymentClient\UCPD velocity`, `\Microsoft\Windows\AppxDeploymentClient\UCPD velocity`); ok {
		sys.UCPDTaskDisabled = dis
	}
	if sys.UCPDServiceDisabled && sys.UCPDTaskDisabled {
		sys.UCPDStatusLabel = i18n.Lookup("t_wintweak_status_ucpd_disabled_full", "已禁用（服务与自愈任务均已停用）")
	} else if sys.UCPDServiceDisabled {
		sys.UCPDStatusLabel = i18n.Lookup("t_wintweak_status_ucpd_disabled_svc_only", "服务已禁用（建议同时停用自愈任务）")
	}

	// 6. 预装 AppX 清单与 WinGet 版本：直读 AppModel\Repository\Packages 注册表
	appxOK, wingetPkgVer := probeAppXRegistryNative(appxList)
	if _, err := exec.LookPath("winget.exe"); err == nil {
		sys.WinGetAvailable = true
		if wingetPkgVer != "" {
			sys.WinGetVersion = "v" + wingetPkgVer
		}
	}

	// 仅在 AppX 注册表读取失败（或核心硬件均未取到）时，才触发单次 PowerShell 兜底
	if !appxOK {
		w.probeExtendedInfoPSFallback(ctx, sys, appxList)
	}
}

func probeMemoryTotalGBNative() float64 {
	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms)))
	if r == 0 || ms.TotalPhys == 0 {
		return 0
	}
	gb := float64(ms.TotalPhys) / (1024 * 1024 * 1024)
	return math.Round(gb*10) / 10
}

func probeGPUSummaryReg() string {
	const displayClassKey = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`
	k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, displayClassKey, winreg.ENUMERATE_SUB_KEYS)
	if err != nil {
		return ""
	}
	subNames, err := k.ReadSubKeyNames(-1)
	_ = k.Close()
	if err != nil {
		return ""
	}
	sort.Strings(subNames)
	seen := make(map[string]bool, 4)
	gpus := make([]string, 0, 2)
	for _, sub := range subNames {
		if len(sub) != 4 || sub[0] < '0' || sub[0] > '9' {
			continue
		}
		sk, serr := winreg.OpenKey(winreg.LOCAL_MACHINE, displayClassKey+`\`+sub, winreg.QUERY_VALUE)
		if serr != nil {
			continue
		}
		desc, _, _ := sk.GetStringValue("DriverDesc")
		if strings.TrimSpace(desc) == "" {
			desc, _, _ = sk.GetStringValue("HardwareInformation.AdapterString")
		}
		_ = sk.Close()
		desc = strings.TrimSpace(desc)
		if desc == "" {
			continue
		}
		low := strings.ToLower(desc)
		if strings.Contains(low, "microsoft basic") || seen[low] {
			continue
		}
		seen[low] = true
		gpus = append(gpus, desc)
		if len(gpus) >= 2 {
			break
		}
	}
	return strings.Join(gpus, " + ")
}

func probeDiskSummaryNative() string {
	const winDriveFixed = 3
	rMask, _, _ := procGetLogicalDrives.Call()
	mask := uint32(rMask)
	if mask == 0 {
		return ""
	}
	disks := make([]string, 0, 3)
	for i := 0; i < 26 && len(disks) < 3; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		letter := byte('A' + i)
		root := string([]byte{letter, ':', '\\'})
		u16, uerr := windows.UTF16PtrFromString(root)
		if uerr != nil {
			continue
		}
		dt, _, _ := procGetDriveTypeW.Call(uintptr(unsafe.Pointer(u16)))
		if uint32(dt) != winDriveFixed {
			continue
		}
		var avail, total, free uint64
		ok, _, _ := procGetDiskFreeSpaceExW.Call(
			uintptr(unsafe.Pointer(u16)),
			uintptr(unsafe.Pointer(&avail)),
			uintptr(unsafe.Pointer(&total)),
			uintptr(unsafe.Pointer(&free)),
		)
		if ok == 0 || total == 0 {
			continue
		}
		gb := math.Round(float64(total) / (1024 * 1024 * 1024))
		disks = append(disks, fmt.Sprintf("%c: %.0fGB", letter, gb))
	}
	return strings.Join(disks, " + ")
}

// probeModernStandbyNative 通过 powrprof.dll!CallNtPowerInformation(SystemPowerCapabilities) 读取 AoAc (S0 现代待机) 硬件位。
func probeModernStandbyNative() (supported bool, ok bool) {
	if procCallNtPowerInformation.Find() != nil {
		return false, false
	}
	const systemPowerCapabilities = 4
	// SYSTEM_POWER_CAPABILITIES 固定 76 字节，AoAc 字段位于偏移 20
	var caps [76]byte
	status, _, _ := procCallNtPowerInformation.Call(
		systemPowerCapabilities,
		0,
		0,
		uintptr(unsafe.Pointer(&caps[0])),
		uintptr(len(caps)),
	)
	if status != 0 {
		return false, false
	}
	return caps[20] != 0, true
}

func probeAppXRegistryNative(appxList []AppXApp) (ok bool, wingetPkgVer string) {
	const userRepoPath = `SOFTWARE\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages`
	const allUserBase = `SOFTWARE\Microsoft\Windows\CurrentVersion\Appx\AppxAllUserStore`

	seen := make(map[string]bool, 160)
	type pkgInfo struct {
		name     string
		nameLow  string
		fullName string
		fullLow  string
		version  string
	}
	pkgs := make([]pkgInfo, 0, 160)
	collectKey := func(root winreg.Key, keyPath string) bool {
		k, err := winreg.OpenKey(root, keyPath, winreg.ENUMERATE_SUB_KEYS)
		if err != nil {
			return false
		}
		names, rerr := k.ReadSubKeyNames(-1)
		_ = k.Close()
		if rerr != nil {
			return false
		}
		for _, full := range names {
			if seen[full] {
				continue
			}
			seen[full] = true
			name, ver, parsed := parseWinTweakAppxSubkey(full)
			if !parsed {
				continue
			}
			nameLow := strings.ToLower(name)
			if wingetPkgVer == "" && strings.HasPrefix(nameLow, "microsoft.desktopappinstaller") {
				wingetPkgVer = ver
			}
			pkgs = append(pkgs, pkgInfo{
				name:     name,
				nameLow:  nameLow,
				fullName: full,
				fullLow:  strings.ToLower(full),
				version:  ver,
			})
		}
		return true
	}

	gotUser := collectKey(winreg.CURRENT_USER, userRepoPath)
	if tu, err := windows.GetCurrentProcessToken().GetTokenUser(); err == nil && tu != nil && tu.User.Sid != nil {
		if collectKey(winreg.LOCAL_MACHINE, allUserBase+`\`+tu.User.Sid.String()) {
			gotUser = true
		}
	}
	if !gotUser || len(pkgs) == 0 {
		return false, wingetPkgVer
	}

	for i := range appxList {
		pat := strings.ToLower(strings.TrimSpace(appxList[i].PackagePattern))
		if pat == "" {
			continue
		}
		for _, pkg := range pkgs {
			if strings.Contains(pkg.nameLow, pat) || strings.Contains(pkg.fullLow, pat) {
				appxList[i].Installed = true
				appxList[i].PackageFullName = pkg.fullName
				appxList[i].Version = pkg.version
				break
			}
		}
	}
	return true, wingetPkgVer
}

func readScheduledTaskDisabledNative(ctx context.Context, relXMLPath, taskName string) (disabled bool, ok bool) {
	sysRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	xmlPath := filepath.Join(sysRoot, "System32", "Tasks", relXMLPath)
	raw, err := os.ReadFile(xmlPath)
	if err == nil {
		if dis, parsed := parseTaskXMLDisabled(raw); parsed {
			return dis, true
		}
	} else if os.IsNotExist(err) {
		return false, true
	}

	// 仅在普通权限读取 System32\Tasks XML 被拒绝或格式无法解析时，回退轻量原生 schtasks.exe
	out, serr := runHiddenCmd(ctx, 4*time.Second, "schtasks.exe", "/Query", "/TN", taskName, "/FO", "CSV", "/NH")
	if serr != nil {
		return false, false
	}
	lo := strings.ToLower(out)
	return strings.Contains(lo, "disabled") || strings.Contains(out, "已禁用"), true
}

func readActivePowerSchemeUltimateNative() (isUltimate bool, ok bool) {
	if procPowerGetActiveScheme.Find() != nil {
		return false, false
	}
	var activeGUID *windows.GUID
	ret, _, _ := procPowerGetActiveScheme.Call(0, uintptr(unsafe.Pointer(&activeGUID)))
	if ret != 0 || activeGUID == nil {
		return false, false
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(activeGUID))))

	guidStr := formatWinGUIDLower(*activeGUID)
	if isUltimatePowerSchemeName(guidStr, "") {
		return true, true
	}

	// 读取本地化友好名称（powercfg -duplicatescheme 会生成新随机 GUID，但保留友好名称）
	friendly := ""
	if procPowerReadFriendlyName.Find() == nil {
		var buf [512]byte
		bufSize := uint32(len(buf))
		r2, _, _ := procPowerReadFriendlyName.Call(
			0,
			uintptr(unsafe.Pointer(activeGUID)),
			0,
			0,
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&bufSize)),
		)
		if r2 == 0 && bufSize >= 2 {
			u16 := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[0])), bufSize/2)
			friendly = strings.TrimSpace(windows.UTF16ToString(u16))
		}
	}
	if friendly == "" {
		if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Power\User\PowerSchemes\`+guidStr, winreg.QUERY_VALUE); err == nil {
			friendly, _, _ = k.GetStringValue("FriendlyName")
			_ = k.Close()
		}
	}
	return isUltimatePowerSchemeName(guidStr, friendly), true
}

func formatWinGUIDLower(g windows.GUID) string {
	return fmt.Sprintf("%08x-%04x-%04x-%02x%02x-%02x%02x%02x%02x%02x%02x",
		g.Data1, g.Data2, g.Data3,
		g.Data4[0], g.Data4[1],
		g.Data4[2], g.Data4[3], g.Data4[4], g.Data4[5], g.Data4[6], g.Data4[7],
	)
}

func (w *windowsBackend) probeExtendedInfoPSFallback(ctx context.Context, sys *SystemOverview, appxList []AppXApp) {
	script := `
$ErrorActionPreference = 'SilentlyContinue'
$pkgs = @(Get-AppxPackage | Select-Object Name, PackageFullName, Version)
$wg = ''
if (Get-Command winget.exe -ErrorAction SilentlyContinue) {
  $wg = ((& winget.exe --version 2>$null) | Select-Object -First 1)
}
@{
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
	case "HKCR", "HKEY_CLASSES_ROOT":
		return winreg.CLASSES_ROOT, nil
	case "HKU", "HKEY_USERS":
		return winreg.USERS, nil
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
	touchedLangToggle := false
	for _, op := range ops {
		if isKeyboardLayoutToggleOp(op.Root, op.Path) {
			touchedLangToggle = true
		}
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
			case RegRaw:
				werr = setRawRegValue(k, op.Name, op.RawType, op.BinaryValue)
			default:
				werr = k.SetStringValue(op.Name, op.StringValue)
			}
			_ = k.Close()
			if werr != nil {
				return i18n.NewError("t_wintweak_err_reg_write_val", "写入注册表 {root}\\{path}\\{name} 失败", i18n.Args{"root": op.Root, "path": op.Path, "name": op.Name}, werr)
			}
		}
	}
	if touchedLangToggle {
		if err := reloadSystemLanguageToggleHotkeys(); err != nil {
			return err
		}
	}
	return nil
}

func reloadSystemLanguageToggleHotkeys() error {
	r, _, callErr := procSystemParametersInfoW.Call(spiSetLangToggle, 0, 0, 0)
	if r == 0 {
		return i18n.NewError("t_wintweak_err_reload_lang_toggle", "刷新系统输入法切换热键失败: {err}", i18n.Args{"err": callErr}, callErr)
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
			RawType:     rs.RawType,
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
	case "service_diagtrack":
		return w.readServiceEnabled("DiagTrack"), true, nil
	case "service_wsaifabric":
		v, err := w.ReadRegValue("HKLM", `SYSTEM\CurrentControlSet\Services\WSAIFabricSvc`, "Start")
		if err != nil || !v.KeyExisted {
			return "auto", false, nil
		}
		if v.ValExisted && (v.DWORDValue == 3 || v.DWORDValue == 4) {
			return "manual", true, nil
		}
		return "auto", true, nil
	case "opt_sandbox":
		if sys.BuildNumber > 0 && sys.BuildNumber < 22483 {
			return "disabled", false, nil
		}
		return w.readOptionalFeatureEnabled(ctx, "Containers-DisposableClientVM"), true, nil
	case "opt_wsl":
		if sys.BuildNumber > 0 && sys.BuildNumber < 22000 {
			return "disabled", false, nil
		}
		value, err := w.readWSLCombinedFeatureState(ctx)
		return value, true, err
	case "telemetry_tasks":
		if disabled, ok := readScheduledTaskDisabledNative(ctx, `Microsoft\Windows\Application Experience\Microsoft Compatibility Appraiser`, `\Microsoft\Windows\Application Experience\Microsoft Compatibility Appraiser`); ok && disabled {
			return "enabled", true, nil
		}
		return "disabled", true, nil
	case "ultimate_power":
		if isUlt, ok := readActivePowerSchemeUltimateNative(); ok {
			if isUlt {
				return "ultimate", true, nil
			}
			return "balanced", true, nil
		}
		out, err := runHiddenCmd(ctx, 3*time.Second, "powercfg.exe", "/getactivescheme")
		if err != nil {
			return "balanced", true, nil
		}
		if isUltimatePowerSchemeName("", out) {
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

func (w *windowsBackend) readWSLCombinedFeatureState(ctx context.Context) (string, error) {
	const wsl = "Microsoft-Windows-Subsystem-Linux"
	const vmp = "VirtualMachinePlatform"
	states, err := queryOptionalFeatureStates(ctx, wsl, vmp)
	if err != nil {
		return "", err
	}
	wslOn, err := optionalFeatureEnabled(states, wsl)
	if err != nil {
		return "", err
	}
	vmpOn, err := optionalFeatureEnabled(states, vmp)
	if err != nil {
		return "", err
	}
	return CombineWSLFeatureStates(wslOn, vmpOn), nil
}

func (w *windowsBackend) readOptionalFeatureEnabled(ctx context.Context, featureName string) string {
	// 纯文件与注册表零子进程探测（杜绝未安装时冷启 PowerShell WMI 耗费 1.2s）
	if featureName == "Microsoft-Windows-Subsystem-Linux" {
		if v, err := w.ReadRegValue("HKLM", `SYSTEM\CurrentControlSet\Services\LxssManager`, "Start"); err == nil && v.KeyExisted && (!v.ValExisted || v.DWORDValue != 4) {
			return "enabled"
		}
		if v, err := w.ReadRegValue("HKLM", `SYSTEM\CurrentControlSet\Services\WSLService`, "Start"); err == nil && v.KeyExisted && (!v.ValExisted || v.DWORDValue != 4) {
			return "enabled"
		}
		return "disabled"
	}
	if featureName == "Containers-DisposableClientVM" {
		sysRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
		if sysRoot == "" {
			sysRoot = `C:\Windows`
		}
		if _, err := os.Stat(filepath.Join(sysRoot, "System32", "WindowsSandbox.exe")); err == nil {
			return "enabled"
		}
		return "disabled"
	}
	cmd := fmt.Sprintf("(Get-CimInstance -ClassName Win32_OptionalFeature -Filter \"Name='%s'\" -ErrorAction SilentlyContinue).InstallState", featureName)
	out, err := runHiddenCmd(ctx, 4*time.Second, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", cmd)
	if err == nil && strings.TrimSpace(out) == "1" {
		return "enabled"
	}
	return "disabled"
}

func (w *windowsBackend) CreateRestorePoint(ctx context.Context, description string) error {
	desc := strings.TrimSpace(description)
	if desc == "" {
		desc = "AgentDeck System Tweak Restore Point"
	}
	return w.runBatchScript(ctx, nil, nil, []SpecialApplyItem{{SpecialID: "create_restore_point", Value: desc}}, SystemOverview{}, !IsProcessElevated())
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
	if procDnsFlushResolverCache.Find() == nil {
		if r, _, _ := procDnsFlushResolverCache.Call(); r != 0 {
			return nil
		}
	}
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
