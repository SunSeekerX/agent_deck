//go:build windows

package winopt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"

	"agent_deck/internal/kit/winelev"
	"agent_deck/internal/kit/winfs"
)

var (
	optKernel32DLL           = windows.NewLazySystemDLL("kernel32.dll")
	optUser32DLL             = windows.NewLazySystemDLL("user32.dll")
	optIphlpapiDLL           = windows.NewLazySystemDLL("iphlpapi.dll")
	procOptGlobalMemoryStat  = optKernel32DLL.NewProc("GlobalMemoryStatusEx")
	procOptGetLogicalDrives  = optKernel32DLL.NewProc("GetLogicalDrives")
	procOptGetDriveTypeW     = optKernel32DLL.NewProc("GetDriveTypeW")
	procOptGetDiskFreeSpace  = optKernel32DLL.NewProc("GetDiskFreeSpaceExW")
	procOptEnumDisplayDevW   = optUser32DLL.NewProc("EnumDisplayDevicesW")
	procOptEnumDisplaySetW   = optUser32DLL.NewProc("EnumDisplaySettingsW")
	procOptSysParamInfoW     = optUser32DLL.NewProc("SystemParametersInfoW")
	procOptIcmpCreateFile    = optIphlpapiDLL.NewProc("IcmpCreateFile")
	procOptIcmpSendEcho      = optIphlpapiDLL.NewProc("IcmpSendEcho")
	procOptIcmpCloseHandle   = optIphlpapiDLL.NewProc("IcmpCloseHandle")
)

type optMemoryStatusEx struct {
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

type displayDeviceW struct {
	cb           uint32
	deviceName   [32]uint16
	deviceString [128]uint16
	stateFlags   uint32
	deviceID     [128]uint16
	deviceKey    [128]uint16
}

type devModeW struct {
	dmDeviceName         [32]uint16
	dmSpecVersion        uint16
	dmDriverVersion      uint16
	dmSize               uint16
	dmDriverExtra        uint16
	dmFields             uint32
	dmPositionX          int32
	dmPositionY          int32
	dmDisplayOrientation uint32
	dmDisplayFixedOutput uint32
	dmColor              int16
	dmDuplex             int16
	dmYResolution        int16
	dmTTOption           int16
	dmCollate            int16
	dmFormName           [32]uint16
	dmLogPixels          uint16
	dmBitsPerPel         uint32
	dmPelsWidth          uint32
	dmPelsHeight         uint32
	dmDisplayFlags       uint32
	dmDisplayFrequency   uint32
	dmICMMethod          uint32
	dmICMIntent          uint32
	dmMediaType          uint32
	dmDitherType         uint32
	dmReserved1          uint32
	dmReserved2          uint32
	dmPanningWidth       uint32
	dmPanningHeight      uint32
}

type icmpEchoReply struct {
	Address       uint32
	Status        uint32
	RoundTripTime uint32
	DataSize      uint16
	Reserved      uint16
	Data          uintptr
	Options       struct {
		TTL         byte
		Tos         byte
		Flags       byte
		OptionsSize byte
		OptionsData uintptr
	}
}

// RunReadOnlyScan 执行 6 维严格只读全面体检：原生 Win32/注册表/FS/网络并行 + 单次批处理 CIM 采集。
func RunReadOnlyScan(ctx context.Context, opts ScanOptions) (DiagnosticReport, error) {
	start := time.Now()
	rep := DiagnosticReport{
		ScannedAt: start,
		System: SystemSection{
			IsAdmin:     winelev.IsElevated(),
			TrimEnabled: true,
		},
		Network: NetworkSection{
			Bufferbloat: BufferbloatSummary{Grade: "-"},
		},
	}

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		cimSnap  cimBatchSnapshot
		cimErr   error
		browsers []BrowserInstanceReport
	)

	// 1. 纯 Go 原生读取内存、卷、显示器刷新率、鼠标加速、注册表启动项与页面文件
	wg.Add(1)
	go func() {
		defer wg.Done()
		totRAM, freeRAM, usedPct, commitLim, committed := readNativeMemory()
		vols := readNativeVolumes()
		disps := readNativeDisplays()
		mAccel, mSpd, mT1, mT2 := readNativeMouseAccel()
		edgeBoostOff := readEdgeStartupBoostPolicyOff()
		pfAuto, pfPath, pfInit, pfMax, pfAllocGB, orphans, hiber := readNativePagefileAndOrphans(vols)
		stItems := readNativeStartupItems()
		stor := scanNativeStorageCleanables()

		mu.Lock()
		rep.System.TotalRAMGB = totRAM
		rep.System.FreeRAMGB = freeRAM
		rep.System.UsedRAMGB = round2(totRAM - freeRAM)
		rep.System.RAMUsedPct = usedPct
		rep.System.CommitLimitGB = commitLim
		rep.System.CommittedGB = committed
		rep.System.Volumes = vols
		rep.System.Displays = disps
		rep.InputGPU.MouseAccelEnabled = mAccel
		rep.InputGPU.MouseSpeed = mSpd
		rep.InputGPU.MouseThreshold1 = mT1
		rep.InputGPU.MouseThreshold2 = mT2
		rep.Startup.Items = append(rep.Startup.Items, stItems...)
		rep.Storage = stor
		rep.Storage.PagefileAutoManaged = pfAuto
		rep.Storage.PagefileActivePath = pfPath
		rep.Storage.PagefileInitialMB = pfInit
		rep.Storage.PagefileMaxMB = pfMax
		rep.Storage.PagefileAllocatedGB = pfAllocGB
		rep.Storage.OrphanSwapFiles = orphans
		rep.Storage.HibernationEnabled = hiber
		mu.Unlock()

		// 纯 Go 浏览器用户目录只读体检（零子进程）
		localApp := os.Getenv("LOCALAPPDATA")
		brList := scanAllChromiumBrowsers(localApp, edgeBoostOff)
		mu.Lock()
		browsers = brList
		mu.Unlock()
	}()

	// 2. 单次批处理 CIM/WMI/EventLog 只读采集（严格 25 秒上限）
	wg.Add(1)
	go func() {
		defer wg.Done()
		cCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		cimSnap, cimErr = runSingleCIMBatch(cCtx)
	}()

	wg.Wait()

	if cimErr != nil {
		rep.Warnings = append(rep.Warnings, "CIM telemetry partial: "+cimErr.Error())
	} else {
		mergeCIMSnapshot(&rep, cimSnap)
	}

	// 合并纯 Go 浏览器磁盘结果与 CIM 进程内存分类明细
	mergeBrowserStats(&rep, browsers, cimSnap.BrowserProcs)

	// 3. 纯 Go 原生网络探测（ICMP Ping + UDP DNS + 可选 Bufferbloat 下载压测）
	gw := strings.TrimSpace(rep.Network.Gateway)
	primaryDNS := ""
	if len(rep.Network.DNSServers) > 0 {
		primaryDNS = rep.Network.DNSServers[0]
	}
	rep.Platform.PrimaryGateway = gw
	rep.Platform.PrimaryDNS = primaryDNS

	netCtx, netCancel := context.WithTimeout(ctx, 18*time.Second)
	defer netCancel()

	var netWG sync.WaitGroup
	var gwPing, pubPing PingSummary
	var dnsDom, dnsGlob float64

	if gw != "" {
		netWG.Add(1)
		go func() {
			defer netWG.Done()
			gwPing = RunPingSeries(netCtx, nativeICMPPinger, gw, 8, 100*time.Millisecond, 1200*time.Millisecond)
		}()
	}
	netWG.Add(1)
	go func() {
		defer netWG.Done()
		pubPing = RunPingSeries(netCtx, nativeICMPPinger, "223.5.5.5", 10, 100*time.Millisecond, 1200*time.Millisecond)
	}()
	if primaryDNS != "" {
		netWG.Add(1)
		go func() {
			defer netWG.Done()
			dnsDom = BenchmarkDNSServer(netCtx, primaryDNS, []string{"www.baidu.com", "www.qq.com", "www.aliyun.com", "www.bilibili.com"}, 1200*time.Millisecond)
			dnsGlob = BenchmarkDNSServer(netCtx, primaryDNS, []string{"www.github.com", "www.microsoft.com"}, 1200*time.Millisecond)
		}()
	}
	netWG.Wait()

	rep.Network.IdlePingGateway = gwPing
	rep.Network.IdlePingPublic = pubPing
	rep.Network.DNSDomesticAvgMs = dnsDom
	rep.Network.DNSGlobalAvgMs = dnsGlob

	if opts.IncludeBufferbloat && ctx.Err() == nil {
		bbCtx, bbCancel := context.WithTimeout(ctx, 14*time.Second)
		rep.Network.Bufferbloat = RunBufferbloatTest(
			bbCtx,
			nativeICMPPinger,
			nil,
			gw,
			"223.5.5.5",
			pubPing.AvgMs,
			rep.Network.LinkSpeedMbps,
			rep.Network.IsWiFi,
			6*time.Second,
			4,
		)
		bbCancel()
	}

	// 4. 虚拟内存膨胀判定（实占 > 64 GB 且峰值 < 38 GB 且未设合理上限）
	if rep.Storage.PagefileAllocatedGB >= 64 && rep.Storage.PagefilePeakGB < 38 && (rep.Storage.PagefileMaxMB == 0 || rep.Storage.PagefileMaxMB > 65536) {
		rep.Storage.PagefileBloated = true
	}

	// 5. 最终聚合：启动项计数、平台安全护栏、健康评分与建议优化清单
	RecalculateStartupCounts(&rep.Startup)
	DetectPlatformGuardrails(&rep)
	rep.Score = ComputeHealthScore(rep)
	rep.Recommendations = BuildRecommendations(rep)
	rep.ElapsedMs = time.Since(start).Milliseconds()
	return rep, nil
}

// --- 原生 Win32 零子进程探针 ---

func nativeICMPPinger(_ context.Context, ipStr string, timeout time.Duration) (float64, bool) {
	ip := net.ParseIP(strings.TrimSpace(ipStr)).To4()
	if ip == nil {
		return 0, false
	}
	h, _, _ := procOptIcmpCreateFile.Call()
	if h == 0 || h == uintptr(windows.InvalidHandle) {
		return 0, false
	}
	defer procOptIcmpCloseHandle.Call(h)

	destAddr := uint32(ip[0]) | uint32(ip[1])<<8 | uint32(ip[2])<<16 | uint32(ip[3])<<24
	sendData := []byte("agentdeck-ping")
	replyBuf := make([]byte, unsafe.Sizeof(icmpEchoReply{})+uintptr(len(sendData))+64)
	timeoutMs := uint32(timeout.Milliseconds())
	if timeoutMs == 0 {
		timeoutMs = 1000
	}
	r, _, _ := procOptIcmpSendEcho.Call(
		h,
		uintptr(destAddr),
		uintptr(unsafe.Pointer(&sendData[0])),
		uintptr(len(sendData)),
		0,
		uintptr(unsafe.Pointer(&replyBuf[0])),
		uintptr(len(replyBuf)),
		uintptr(timeoutMs),
	)
	if r == 0 {
		return 0, false
	}
	rep := (*icmpEchoReply)(unsafe.Pointer(&replyBuf[0]))
	if rep.Status != 0 {
		return 0, false
	}
	return float64(rep.RoundTripTime), true
}

func readNativeMemory() (totalGB, freeGB, usedPct, commitLimitGB, committedGB float64) {
	var ms optMemoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	r, _, _ := procOptGlobalMemoryStat.Call(uintptr(unsafe.Pointer(&ms)))
	if r == 0 || ms.TotalPhys == 0 {
		return
	}
	gb := float64(1024 * 1024 * 1024)
	totalGB = round2(float64(ms.TotalPhys) / gb)
	freeGB = round2(float64(ms.AvailPhys) / gb)
	usedPct = round1(float64(ms.TotalPhys-ms.AvailPhys) / float64(ms.TotalPhys) * 100.0)
	commitLimitGB = round2(float64(ms.TotalPageFile) / gb)
	if ms.TotalPageFile >= ms.AvailPageFile {
		committedGB = round2(float64(ms.TotalPageFile-ms.AvailPageFile) / gb)
	}
	return
}

func readNativeVolumes() []VolumeInfo {
	mask, _, _ := procOptGetLogicalDrives.Call()
	var vols []VolumeInfo
	gb := float64(1024 * 1024 * 1024)
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		letter := string(rune('A' + i))
		root := letter + `:\`
		rootPtr, _ := windows.UTF16PtrFromString(root)
		dt, _, _ := procOptGetDriveTypeW.Call(uintptr(unsafe.Pointer(rootPtr)))
		if dt != 3 { // DRIVE_FIXED
			continue
		}
		var freeAvail, totalBytes, totalFree uint64
		ok, _, _ := procOptGetDiskFreeSpace.Call(
			uintptr(unsafe.Pointer(rootPtr)),
			uintptr(unsafe.Pointer(&freeAvail)),
			uintptr(unsafe.Pointer(&totalBytes)),
			uintptr(unsafe.Pointer(&totalFree)),
		)
		if ok == 0 || totalBytes == 0 {
			continue
		}
		szGB := round2(float64(totalBytes) / gb)
		frGB := round2(float64(freeAvail) / gb)
		usedPct := round1(float64(totalBytes-freeAvail) / float64(totalBytes) * 100.0)
		vols = append(vols, VolumeInfo{
			DriveLetter: letter,
			FileSystem:  "NTFS",
			SizeGB:      szGB,
			FreeGB:      frGB,
			UsedPct:     usedPct,
			NearFull:    usedPct >= 90.0,
		})
	}
	return vols
}

func readNativeDisplays() []DisplayModeInfo {
	var out []DisplayModeInfo
	for id := uint32(0); id < 16; id++ {
		var dd displayDeviceW
		dd.cb = uint32(unsafe.Sizeof(dd))
		r, _, _ := procOptEnumDisplayDevW.Call(0, uintptr(id), uintptr(unsafe.Pointer(&dd)), 0)
		if r == 0 {
			break
		}
		if dd.stateFlags&0x1 == 0 { // DISPLAY_DEVICE_ATTACHED_TO_DESKTOP
			continue
		}
		devName := windows.UTF16ToString(dd.deviceName[:])
		devPtr, _ := windows.UTF16PtrFromString(devName)
		monName := windows.UTF16ToString(dd.deviceString[:])
		var md displayDeviceW
		md.cb = uint32(unsafe.Sizeof(md))
		if mr, _, _ := procOptEnumDisplayDevW.Call(uintptr(unsafe.Pointer(devPtr)), 0, uintptr(unsafe.Pointer(&md)), 0); mr != 0 {
			if s := strings.TrimSpace(windows.UTF16ToString(md.deviceString[:])); s != "" {
				monName = s
			}
		}
		var cur devModeW
		cur.dmSize = uint16(unsafe.Sizeof(cur))
		const enumCurrentSettings = ^uint32(0) // -1
		if cr, _, _ := procOptEnumDisplaySetW.Call(uintptr(unsafe.Pointer(devPtr)), uintptr(enumCurrentSettings), uintptr(unsafe.Pointer(&cur))); cr == 0 {
			continue
		}
		maxHz := int(cur.dmDisplayFrequency)
		for mIdx := uint32(0); mIdx < 2048; mIdx++ {
			var mode devModeW
			mode.dmSize = uint16(unsafe.Sizeof(mode))
			if mr, _, _ := procOptEnumDisplaySetW.Call(uintptr(unsafe.Pointer(devPtr)), uintptr(mIdx), uintptr(unsafe.Pointer(&mode))); mr == 0 {
				break
			}
			if mode.dmPelsWidth == cur.dmPelsWidth && mode.dmPelsHeight == cur.dmPelsHeight && mode.dmBitsPerPel == cur.dmBitsPerPel {
				if int(mode.dmDisplayFrequency) > maxHz {
					maxHz = int(mode.dmDisplayFrequency)
				}
			}
		}
		curHz := int(cur.dmDisplayFrequency)
		out = append(out, DisplayModeInfo{
			DeviceName:  devName,
			MonitorName: monName,
			Width:       int(cur.dmPelsWidth),
			Height:      int(cur.dmPelsHeight),
			CurrentHz:   curHz,
			MaxHz:       maxHz,
			BelowMaxHz:  maxHz > curHz+5,
			IsPrimary:   dd.stateFlags&0x4 != 0,
		})
	}
	return out
}

func readNativeMouseAccel() (enabled bool, speed, t1, t2 string) {
	var params [3]int32
	if r, _, _ := procOptSysParamInfoW.Call(0x0003, 0, uintptr(unsafe.Pointer(&params[0])), 0); r != 0 {
		t1 = strconv.Itoa(int(params[0]))
		t2 = strconv.Itoa(int(params[1]))
		speed = strconv.Itoa(int(params[2]))
		enabled = params[2] != 0
		return
	}
	if k, err := winreg.OpenKey(winreg.CURRENT_USER, `Control Panel\Mouse`, winreg.QUERY_VALUE); err == nil {
		defer k.Close()
		speed, _, _ = k.GetStringValue("MouseSpeed")
		t1, _, _ = k.GetStringValue("MouseThreshold1")
		t2, _, _ = k.GetStringValue("MouseThreshold2")
		enabled = strings.TrimSpace(speed) != "0"
	}
	return
}

func readEdgeStartupBoostPolicyOff() bool {
	if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SOFTWARE\Policies\Microsoft\Edge`, winreg.QUERY_VALUE); err == nil {
		defer k.Close()
		if v, _, err := k.GetIntegerValue("StartupBoostEnabled"); err == nil && v == 0 {
			return true
		}
	}
	return false
}

func readNativePagefileAndOrphans(vols []VolumeInfo) (autoManaged bool, activePath string, initMB, maxMB int, allocGB float64, orphans []OrphanSwapFile, hiber bool) {
	if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Memory Management`, winreg.QUERY_VALUE); err == nil {
		defer k.Close()
		if vals, _, err := k.GetStringsValue("PagingFiles"); err == nil && len(vals) > 0 {
			raw := strings.TrimSpace(vals[0])
			if strings.HasPrefix(raw, "?:\\") {
				autoManaged = true
				activePath = `C:\pagefile.sys`
			} else {
				parts := strings.Fields(raw)
				if len(parts) >= 1 {
					activePath = parts[0]
				}
				if len(parts) >= 3 {
					initMB, _ = strconv.Atoi(parts[1])
					maxMB, _ = strconv.Atoi(parts[2])
				}
			}
		}
	}
	if activePath != "" {
		if fi, err := os.Stat(activePath); err == nil {
			allocGB = round2(float64(fi.Size()) / float64(1024*1024*1024))
		}
	}
	if fi, err := os.Stat(`C:\hiberfil.sys`); err == nil && fi.Size() > 0 {
		hiber = true
	}
	cutoff := time.Now().AddDate(0, -1, 0)
	for _, v := range vols {
		for _, fn := range []string{"pagefile.sys", "swapfile.sys"} {
			fp := v.DriveLetter + `:\` + fn
			if strings.EqualFold(fp, activePath) || strings.EqualFold(fp, `C:\swapfile.sys`) {
				continue
			}
			fi, err := os.Stat(fp)
			if err == nil && fi.Size() >= 256*1024*1024 && fi.ModTime().Before(cutoff) {
				orphans = append(orphans, OrphanSwapFile{
					Path:      fp,
					SizeGB:    round2(float64(fi.Size()) / float64(1024*1024*1024)),
					LastWrite: fi.ModTime().Format("2006-01-02"),
				})
			}
		}
	}
	return
}

func readStartupApprovedMap(root winreg.Key, subPath string) map[string]bool {
	out := map[string]bool{}
	k, err := winreg.OpenKey(root, subPath, winreg.QUERY_VALUE)
	if err != nil {
		return out
	}
	defer k.Close()
	names, err := k.ReadValueNames(-1)
	if err != nil {
		return out
	}
	for _, n := range names {
		raw, _, err := k.GetBinaryValue(n)
		if err == nil && len(raw) >= 1 {
			out[n] = (raw[0] % 2) == 0
		}
	}
	return out
}

func readNativeStartupItems() []ClassifiedEntry {
	var items []ClassifiedEntry
	sources := []struct {
		root        winreg.Key
		scope       string
		runPath     string
		approvedKey string
	}{
		{winreg.CURRENT_USER, "HKCU", `Software\Microsoft\Windows\CurrentVersion\Run`, `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`},
		{winreg.LOCAL_MACHINE, "HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`, `SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`},
		{winreg.LOCAL_MACHINE, "HKLM32", `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Run`, `SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run32`},
	}
	for _, src := range sources {
		approved := readStartupApprovedMap(src.root, src.approvedKey)
		k, err := winreg.OpenKey(src.root, src.runPath, winreg.QUERY_VALUE)
		if err != nil {
			continue
		}
		names, _ := k.ReadValueNames(-1)
		for _, n := range names {
			cmd, _, _ := k.GetStringValue(n)
			en := true
			if v, ok := approved[n]; ok {
				en = v
			}
			tier, cat, prot, reason := ClassifyStartupEntry("startup_run", n, cmd, src.scope)
			items = append(items, ClassifiedEntry{
				ID:         fmt.Sprintf("run:%s:%s", src.scope, n),
				Kind:       "startup_run",
				Name:       n,
				Scope:      src.scope,
				Command:    cmd,
				Enabled:    en,
				Tier:       tier,
				Category:   cat,
				Protected:  prot,
				ReasonKey:  reason,
				RegKeyPath: src.approvedKey,
			})
		}
		_ = k.Close()
	}

	// UWP Packaged Startup Tasks
	uwpBase := `Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\SystemAppData`
	if rootK, err := winreg.OpenKey(winreg.CURRENT_USER, uwpBase, winreg.ENUMERATE_SUB_KEYS); err == nil {
		pkgs, _ := rootK.ReadSubKeyNames(-1)
		_ = rootK.Close()
		for _, pkg := range pkgs {
			pkgPath := uwpBase + `\` + pkg
			pk, err := winreg.OpenKey(winreg.CURRENT_USER, pkgPath, winreg.ENUMERATE_SUB_KEYS)
			if err != nil {
				continue
			}
			subs, _ := pk.ReadSubKeyNames(-1)
			_ = pk.Close()
			for _, sub := range subs {
				subPath := pkgPath + `\` + sub
				sk, err := winreg.OpenKey(winreg.CURRENT_USER, subPath, winreg.QUERY_VALUE)
				if err != nil {
					continue
				}
				stVal, _, serr := sk.GetIntegerValue("State")
				_ = sk.Close()
				if serr != nil {
					continue
				}
				en := stVal == 2
				tier, cat, prot, reason := ClassifyStartupEntry("startup_uwp", pkg, sub, "UWP")
				items = append(items, ClassifiedEntry{
					ID:         fmt.Sprintf("uwp:%s:%s", pkg, sub),
					Kind:       "startup_uwp",
					Name:       pkg,
					Scope:      "UWP",
					Command:    sub,
					Enabled:    en,
					Tier:       tier,
					Category:   cat,
					Protected:  prot,
					ReasonKey:  reason,
					RegKeyPath: subPath,
				})
			}
		}
	}
	return items
}

func scanNativeStorageCleanables() StorageSection {
	var sec StorageSection
	tempDir := os.TempDir()
	sec.UserTempTotalMB = dirSizeMBBounded(tempDir, 25000)

	// 精准识别 WSL2 活跃 swap.vhdx 目录（严禁误删！）
	if entries, err := os.ReadDir(tempDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			swapFile := filepath.Join(tempDir, e.Name(), "swap.vhdx")
			if fi, serr := os.Stat(swapFile); serr == nil && fi.Size() > 0 {
				sec.WSLActiveSwapDir = e.Name()
				sec.WSLActiveSwapMB += round2(float64(fi.Size()) / (1024.0 * 1024.0))
			}
		}
	}
	sec.UserTempCleanableMB = round2(sec.UserTempTotalMB - sec.WSLActiveSwapMB)
	if sec.UserTempCleanableMB < 0 {
		sec.UserTempCleanableMB = 0
	}
	sec.WindowsTempMB = dirSizeMBBounded(`C:\Windows\Temp`, 10000)

	localApp := os.Getenv("LOCALAPPDATA")
	if localApp != "" {
		sec.CrashDumpsMB = dirSizeMBBounded(filepath.Join(localApp, "CrashDumps"), 2000)
		// 扫描 AppData\Local\*-updater 电子安装器缓存
		if entries, err := os.ReadDir(localApp); err == nil {
			for _, e := range entries {
				if !e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), "-updater") {
					continue
				}
				full := filepath.Join(localApp, e.Name())
				sz := dirSizeMBBounded(full, 500)
				if sz >= 20 {
					sec.UpdaterCachesMB += sz
					sec.UpdaterCacheDirs = append(sec.UpdaterCacheDirs, DirSizeEntry{
						Name:   e.Name(),
						Path:   full,
						SizeMB: sz,
					})
				}
			}
			sort.Slice(sec.UpdaterCacheDirs, func(i, j int) bool {
				return sec.UpdaterCacheDirs[i].SizeMB > sec.UpdaterCacheDirs[j].SizeMB
			})
			sec.UpdaterCachesMB = round2(sec.UpdaterCachesMB)
		}
	}

	if rb, err := winfs.QueryRecycleBin(""); err == nil {
		sec.RecycleBinMB = round2(float64(rb.Bytes) / (1024.0 * 1024.0))
		sec.RecycleBinItems = int(rb.Items)
	}
	return sec
}

func scanAllChromiumBrowsers(localApp string, edgeBoostOff bool) []BrowserInstanceReport {
	if localApp == "" {
		return nil
	}
	targets := []struct {
		name      string
		dir       string
		boostOff  bool
	}{
		{"Edge", filepath.Join(localApp, "Microsoft", "Edge", "User Data"), edgeBoostOff},
		{"Edge Beta", filepath.Join(localApp, "Microsoft", "Edge Beta", "User Data"), edgeBoostOff},
		{"Chrome", filepath.Join(localApp, "Google", "Chrome", "User Data"), false},
		{"Chrome Dev", filepath.Join(localApp, "Google", "Chrome Dev", "User Data"), false},
	}
	var out []BrowserInstanceReport
	for _, t := range targets {
		if _, err := os.Stat(t.dir); err != nil {
			continue
		}
		out = append(out, ScanChromiumUserData(t.name, t.dir, t.boostOff))
	}
	return out
}

// --- 单次批处理 CIM / WMI / EventLog 采集 ---

type cimBatchSnapshot struct {
	OSCaption        string              `json:"osCaption"`
	OSBuild          string              `json:"osBuild"`
	UptimeHours      float64             `json:"uptimeHours"`
	Manufacturer     string              `json:"manufacturer"`
	Model            string              `json:"model"`
	BaseBoard        string              `json:"baseBoard"`
	BIOSVersion      string              `json:"biosVersion"`
	ChassisTypes     []int               `json:"chassisTypes"`
	HasBattery       bool                `json:"hasBattery"`
	BatteryWearPct   float64             `json:"batteryWearPct"`
	CPUName          string              `json:"cpuName"`
	CPUCores         int                 `json:"cpuCores"`
	CPULogical       int                 `json:"cpuLogical"`
	RAMSpeedMHz      int                 `json:"ramSpeedMhz"`
	RAMSticksCount   int                 `json:"ramSticksCount"`
	GPUName          string              `json:"gpuName"`
	GPUDriverVersion string              `json:"gpuDriverVersion"`
	VirtualDispCount int                 `json:"virtualDispCount"`
	GPUTempC         int                 `json:"gpuTempC"`
	GPUVRAMUsedMB    int                 `json:"gpuVramUsedMb"`
	GPUVRAMTotalMB   int                 `json:"gpuVramTotalMb"`
	GPUPState        string              `json:"gpuPState"`
	FlightSigning    bool                `json:"flightSigning"`
	TestSigning      bool                `json:"testSigning"`
	SecureBoot       bool                `json:"secureBoot"`
	PowerPlanName    string              `json:"powerPlanName"`
	PowerPlanGUID    string              `json:"powerPlanGuid"`
	USBSuspendAC     bool                `json:"usbSuspendAc"`
	USBSuspendDC     bool                `json:"usbSuspendDc"`
	USBDevices       []USBPowerDevice    `json:"usbDevices"`
	PhysicalDisks    []PhysicalDiskInfo  `json:"physicalDisks"`
	PagefileCurrent  float64             `json:"pagefileCurrentGb"`
	PagefilePeak     float64             `json:"pagefilePeakGb"`
	TotalProcs       int                 `json:"totalProcs"`
	TopRAM           []ProcessFamilyStat `json:"topRam"`
	TopCPU           []ProcessFamilyStat `json:"topCpu"`
	LogiPID          int                 `json:"logiPid"`
	LogiCPUSec       float64             `json:"logiCpuSec"`
	LogiMemMB        float64             `json:"logiMemMb"`
	NetAdapterName   string              `json:"netAdapterName"`
	NetAdapterDesc   string              `json:"netAdapterDesc"`
	NetPnPDeviceID   string              `json:"netPnpDeviceId"`
	NetIsWiFi        bool                `json:"netIsWifi"`
	NetLinkSpeedText string              `json:"netLinkSpeedText"`
	NetLinkMbps      int                 `json:"netLinkMbps"`
	NetGateway       string              `json:"netGateway"`
	NetDNS           []string            `json:"netDns"`
	NetAllowPowerOff bool                `json:"netAllowPowerOff"`
	NetEnergyProps   []NICPowerProp      `json:"netEnergyProps"`
	WiFiSSID         string              `json:"wifiSsid"`
	WiFiSignalPct    int                 `json:"wifiSignalPct"`
	WiFiRadio        string              `json:"wifiRadio"`
	TransparentProxy bool                `json:"transparentProxy"`
	IdleTxKBps       float64             `json:"idleTxKbps"`
	IdleRxKBps       float64             `json:"idleRxKbps"`
	BandwidthApps    []string            `json:"bandwidthApps"`
	BrowserProcs     []cimBrowserProcRow `json:"browserProcs"`
	GameDVREnabled   bool                `json:"gameDvrEnabled"`
	HookProcs        []string            `json:"hookProcs"`
	VirtualAudio     []string            `json:"virtualAudio"`
	GPUErrorCnt      int                 `json:"gpuErrorCnt"`
	KP41Cnt          int                 `json:"kp41Cnt"`
	LiveKernelFiles  []string            `json:"liveKernelFiles"`
	ErrorSummaries   []GPUErrorSummary   `json:"errorSummaries"`
	SchedTasks       []cimTaskRow        `json:"schedTasks"`
	AutoServices     []cimServiceRow     `json:"autoServices"`
}

type cimBrowserProcRow struct {
	Family string  `json:"family"` // Edge | Chrome
	Cat    string  `json:"cat"`    // Tab | Ext | GPU | Main
	Count  int     `json:"count"`
	WSMB   float64 `json:"wsMb"`
	PrivMB float64 `json:"privMb"`
}

type cimTaskRow struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Actions string `json:"actions"`
}

type cimServiceRow struct {
	Name    string `json:"name"`
	Display string `json:"display"`
	State   string `json:"state"`
	Path    string `json:"path"`
}

func runSingleCIMBatch(ctx context.Context) (cimBatchSnapshot, error) {
	psExe := resolvePSExe()
	script := `
$ErrorActionPreference = 'SilentlyContinue'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$o = [ordered]@{}

$os = Get-CimInstance Win32_OperatingSystem
$cs = Get-CimInstance Win32_ComputerSystem
$bb = Get-CimInstance Win32_BaseBoard
$bios = Get-CimInstance Win32_BIOS
$enc = Get-CimInstance Win32_SystemEnclosure
$bats = @(Get-CimInstance Win32_Battery)
$o.osCaption = $os.Caption; $o.osBuild = $os.BuildNumber
$o.uptimeHours = if ($os.LastBootUpTime) { [math]::Round(((Get-Date) - $os.LastBootUpTime).TotalHours, 1) } else { 0 }
$o.manufacturer = $cs.Manufacturer; $o.model = $cs.Model
$o.baseBoard = "$($bb.Manufacturer) $($bb.Product)".Trim()
$o.biosVersion = $bios.SMBIOSBIOSVersion
$o.chassisTypes = @($enc.ChassisTypes | ForEach-Object { [int]$_ })
$o.hasBattery = ($bats.Count -gt 0)

$cpu = Get-CimInstance Win32_Processor | Select-Object -First 1
$o.cpuName = if ($cpu.Name) { $cpu.Name.Trim() } else { '' }
$o.cpuCores = [int]$cpu.NumberOfCores; $o.cpuLogical = [int]$cpu.NumberOfLogicalProcessors

$sticks = @(Get-CimInstance Win32_PhysicalMemory)
$o.ramSticksCount = $sticks.Count
$o.ramSpeedMhz = if ($sticks.Count -gt 0) { [int]($sticks[0].ConfiguredClockSpeed) } else { 0 }

$gpus = @(Get-CimInstance Win32_VideoController)
$virtCnt = 0
$realGpu = $null
foreach ($g in $gpus) {
    if ($g.PNPDeviceID -like 'ROOT\DISPLAY\*' -or $g.Name -match 'Virtual|OrayIdd|GameViewer|Parsec') { $virtCnt++ }
    elseif (-not $realGpu -or $g.Name -match 'NVIDIA|AMD|Radeon|Arc') { $realGpu = $g }
}
$o.virtualDispCount = $virtCnt
$o.gpuName = if ($realGpu) { $realGpu.Name } else { '' }
$o.gpuDriverVersion = if ($realGpu) { $realGpu.DriverVersion } else { '' }

if (Test-Path 'C:\Windows\System32\nvidia-smi.exe') {
    $q = (& 'C:\Windows\System32\nvidia-smi.exe' --query-gpu=temperature.gpu,memory.used,memory.total,pstate --format=csv,noheader,nounits 2>$null | Select-Object -First 1)
    if ($q) {
        $p = $q.Split(',')
        if ($p.Count -ge 4) {
            $o.gpuTempC = [int]($p[0].Trim())
            $o.gpuVramUsedMb = [int]($p[1].Trim())
            $o.gpuVramTotalMb = [int]($p[2].Trim())
            $o.gpuPState = $p[3].Trim()
        }
    }
}

$bcd = (bcdedit /enum '{current}' 2>$null | Out-String)
$o.flightSigning = ($bcd -match 'flightsigning\s+Yes')
$o.testSigning = ($bcd -match 'testsigning\s+Yes')
$o.secureBoot = $(try { [bool](Confirm-SecureBootUEFI) } catch { $false })

$ppLine = (powercfg /getactivescheme 2>$null | Out-String)
$o.powerPlanGuid = ([regex]::Match($ppLine, '([0-9a-fA-F-]{36})')).Groups[1].Value
$o.powerPlanName = ([regex]::Match($ppLine, '\(([^)]+)\)')).Groups[1].Value
$usbQ = (powercfg /query SCHEME_CURRENT 2a737441-1930-4402-8d77-b2bebba308a3 48e6b7a6-50f5-4782-a5d4-53bb8f07e226 2>$null | Out-String)
$uM = [regex]::Matches($usbQ, '0x[0-9a-fA-F]+')
$o.usbSuspendAc = ($uM.Count -ge 1 -and [Convert]::ToInt32($uM[0].Value, 16) -eq 1)
$o.usbSuspendDc = ($uM.Count -ge 2 -and [Convert]::ToInt32($uM[1].Value, 16) -eq 1)

$pnpMap = @{}
Get-CimInstance Win32_PnPEntity | Where-Object { $_.PNPDeviceID -match '^(USB|HID)' } | ForEach-Object { $pnpMap[$_.PNPDeviceID.ToUpper()] = $_.Name }
$o.usbDevices = @(Get-CimInstance -Namespace root\wmi -ClassName MSPower_DeviceEnable 2>$null | Where-Object { $_.InstanceName -match '^(USB|HID)' } | ForEach-Object {
    $k = ($_.InstanceName -replace '_\d+$','').ToUpper()
    [ordered]@{ instanceName = $_.InstanceName; deviceName = $(if ($pnpMap.ContainsKey($k)) { $pnpMap[$k] } else { $k }); allowPowerOff = [bool]$_.Enable }
})

$o.physicalDisks = @(Get-PhysicalDisk | ForEach-Object {
    $rel = $_ | Get-StorageReliabilityCounter 2>$null
    [ordered]@{
        model = $_.FriendlyName; mediaType = "$($_.MediaType)"; busType = "$($_.BusType)"
        healthStatus = "$($_.HealthStatus)"; sizeGb = [math]::Round($_.Size/1GB, 1)
        temperatureC = if ($rel) { [int]$rel.Temperature } else { 0 }
        temperatureMaxC = if ($rel) { [int]$rel.TemperatureMax } else { 0 }
        wearPct = if ($rel) { [int]$rel.Wear } else { 0 }
        maxReadLatencyMs = if ($rel) { [int]$rel.ReadLatencyMax } else { 0 }
        maxWriteLatencyMs = if ($rel) { [int]$rel.WriteLatencyMax } else { 0 }
        maxFlushLatencyMs = if ($rel) { [int]$rel.FlushLatencyMax } else { 0 }
    }
})

$pfu = Get-CimInstance Win32_PageFileUsage | Select-Object -First 1
if ($pfu) {
    $o.pagefileCurrentGb = [math]::Round($pfu.CurrentUsage / 1024.0, 2)
    $o.pagefilePeakGb = [math]::Round($pfu.PeakUsage / 1024.0, 2)
}

$procs = @(Get-Process)
$o.totalProcs = $procs.Count
$grouped = @($procs | Group-Object ProcessName | ForEach-Object {
    $totCpu = [math]::Round((($_.Group | ForEach-Object { try { $_.CPU } catch { 0 } } | Measure-Object -Sum).Sum), 1)
    [PSCustomObject]@{
        name = $_.Name; count = $_.Count
        workingSetMb = [math]::Round((($_.Group | Measure-Object WorkingSet64 -Sum).Sum)/1MB, 1)
        privateMb = [math]::Round((($_.Group | Measure-Object PrivateMemorySize64 -Sum).Sum)/1MB, 1)
        totalCpuSec = $totCpu
        anomalousCpu = ($_.Name -eq 'logioptionsplus_agent' -and $totCpu -ge 3600)
    }
})
$o.topRam = @($grouped | Sort-Object privateMb -Descending | Select-Object -First 10)
$o.topCpu = @($grouped | Sort-Object totalCpuSec -Descending | Select-Object -First 8)
$logi = $procs | Where-Object { $_.ProcessName -eq 'logioptionsplus_agent' } | Select-Object -First 1
if ($logi) {
    $o.logiPid = $logi.Id
    $o.logiCpuSec = $(try { [math]::Round($logi.CPU, 1) } catch { 0 })
    $o.logiMemMb = [math]::Round($logi.PrivateMemorySize64 / 1MB, 1)
}

# Active network adapter & transparent proxy detection
$defRt = Get-NetRoute -DestinationPrefix '0.0.0.0/0' 2>$null | Sort-Object RouteMetric, InterfaceMetric | Select-Object -First 1
if ($defRt) {
    $ad = Get-NetAdapter -InterfaceIndex $defRt.InterfaceIndex 2>$null
    $ipCfg = Get-NetIPConfiguration -InterfaceIndex $defRt.InterfaceIndex 2>$null
    if ($ad) {
        $o.netAdapterName = $ad.Name; $o.netAdapterDesc = $ad.InterfaceDescription; $o.netPnpDeviceId = $ad.PnPDeviceID
        $o.netIsWifi = ($ad.MediaType -match '802\.11' -or $ad.InterfaceDescription -match 'Wi-Fi|Wireless')
        $o.netLinkSpeedText = $ad.LinkSpeed
        $o.netLinkMbps = [int]([math]::Round($ad.LinkSpeedValue / 1000000.0))
        $o.netGateway = $defRt.NextHop
        $o.netDns = @($ipCfg.DNSServer.ServerAddresses | Where-Object { $_ -match '^\d+\.\d+\.\d+\.\d+$' })
        $o.netAllowPowerOff = $(try { ((Get-NetAdapterPowerManagement -Name $ad.Name).AllowComputerToTurnOffDevice -eq 'Enabled') } catch { $false })
        $o.netEnergyProps = @(Get-NetAdapterAdvancedProperty -Name $ad.Name 2>$null | Where-Object { $_.RegistryKeyword -in @('EnableGreenEthernet','PowerSavingMode','GigaLite','*EEE','AdvancedEEE') } | ForEach-Object {
            [ordered]@{ keyword = $_.RegistryKeyword; displayName = $_.DisplayName; currentValue = "$(@($_.RegistryValue)[0])"; displayValue = $_.DisplayValue }
        })
    }
}
if ($o.netIsWifi) {
    $wl = (netsh wlan show interfaces 2>$null | Out-String)
    if ($wl -match 'SSID\s*:\s*(.+)') { $o.wifiSsid = $Matches[1].Trim() }
    if ($wl -match 'Signal\s*:\s*(\d+)%') { $o.wifiSignalPct = [int]$Matches[1] }
    if ($wl -match 'Radio type\s*:\s*(.+)') { $o.wifiRadio = $Matches[1].Trim() }
}
$fakeIpConns = @(Get-NetTCPConnection -State Established 2>$null | Where-Object { $_.RemoteAddress -like '198.18.*' })
$o.transparentProxy = ($fakeIpConns.Count -gt 0)
$o.bandwidthApps = @($procs | Where-Object { $_.ProcessName -match 'AudioShare|RustDesk|GameViewer|QQMusic|aDrive|BaiduNetdisk|OneDrive|Steam|Thunder|qBittorrent' } | Select-Object -ExpandProperty ProcessName -Unique)

# Browser processes by --type=
$brMap = @{}
foreach ($bp in (Get-CimInstance Win32_Process -Filter "Name='chrome.exe' OR Name='msedge.exe'" 2>$null)) {
    $fam = if ($bp.Name -eq 'msedge.exe') { 'Edge' } else { 'Chrome' }
    $cmd = if ($bp.CommandLine) { $bp.CommandLine } else { '' }
    $cat = 'Main'
    if ($cmd -match '--type=gpu-process') { $cat = 'GPU' }
    elseif ($cmd -match '--type=renderer' -and $cmd -match '--extension-process') { $cat = 'Ext' }
    elseif ($cmd -match '--type=renderer') { $cat = 'Tab' }
    $k = "$fam|$cat"
    if (-not $brMap.ContainsKey($k)) { $brMap[$k] = [ordered]@{ family = $fam; cat = $cat; count = 0; wsMb = 0.0; privMb = 0.0 } }
    $brMap[$k].count++
    $brMap[$k].wsMb = [math]::Round($brMap[$k].wsMb + ($bp.WorkingSetSize / 1MB), 1)
    $brMap[$k].privMb = [math]::Round($brMap[$k].privMb + ($bp.PrivatePageCount / 1MB), 1)
}
$o.browserProcs = @($brMap.Values)

$gdvr = (Get-ItemProperty 'HKCU:\System\GameConfigStore' -Name GameDVR_Enabled 2>$null).GameDVR_Enabled
$o.gameDvrEnabled = ($gdvr -eq 1)
$o.hookProcs = @($procs | Where-Object { $_.ProcessName -match 'logioptionsplus_agent|lghub|GroupyCtrl|Ditto|RustDesk|GameViewer|AudioShare|RTSS|Overwolf|AutoHotkey|PowerToys|Quicker|Snipaste' } | Select-Object -ExpandProperty ProcessName -Unique)
$o.virtualAudio = @(Get-CimInstance Win32_SoundDevice | Where-Object { $_.Name -match 'Steam|Virtual|VB-Audio|WO Mic|虚拟|Voicemeeter|Nahimic' } | Select-Object -ExpandProperty Name -Unique)

$since30d = (Get-Date).AddDays(-30)
$evts = @(Get-WinEvent -FilterHashtable @{ LogName='System'; ProviderName=@('Display','nvlddmkm','amdkmdag','dxgkrnl','Microsoft-Windows-WHEA-Logger','Microsoft-Windows-Kernel-Power'); Level=@(1,2,3); StartTime=$since30d } -MaxEvents 60 2>$null)
$o.gpuErrorCnt = @($evts | Where-Object { $_.ProviderName -in @('Display','nvlddmkm','amdkmdag','dxgkrnl') }).Count
$o.kp41Cnt = @($evts | Where-Object { $_.ProviderName -eq 'Microsoft-Windows-Kernel-Power' -and $_.Id -eq 41 }).Count
$o.errorSummaries = @($evts | Group-Object { "$($_.ProviderName)|$($_.Id)" } | ForEach-Object {
    $pts = $_.Name.Split('|')
    [ordered]@{ provider = $pts[0]; eventId = [int]$pts[1]; count = $_.Count; latestAt = ($_.Group | Sort-Object TimeCreated -Descending | Select-Object -First 1).TimeCreated.ToString('yyyy-MM-dd HH:mm') }
} | Sort-Object count -Descending | Select-Object -First 8)
if (Test-Path 'C:\Windows\LiveKernelReports') {
    $o.liveKernelFiles = @(Get-ChildItem 'C:\Windows\LiveKernelReports' -Recurse -File 2>$null | Sort-Object LastWriteTime -Descending | Select-Object -First 8 | ForEach-Object { $_.Name })
}

$o.schedTasks = @(Get-ScheduledTask 2>$null | Where-Object { $_.State -ne 'Disabled' -and ($_.TaskPath -notlike '\Microsoft\Windows\*' -or $_.TaskName -match 'Edge|OneDrive|Office|Google|Chrome|360|Update|Telemetry') } | ForEach-Object {
    $acts = @($_.Actions | ForEach-Object { if ($_.Execute) { "$($_.Execute) $($_.Arguments)".Trim() } else { '' } }) -join '; '
    [ordered]@{ path = $_.TaskPath; name = $_.TaskName; actions = $acts }
})

$o.autoServices = @(Get-CimInstance Win32_Service | Where-Object {
    $_.StartMode -eq 'Auto' -and
    $_.PathName -notmatch '(?i)^"?C:\\Windows\\system32\\svchost\.exe' -and
    $_.PathName -notmatch '(?i)^"?C:\\Windows\\system32\\(lsass|services|wininit|spoolsv|WUDFHost|SearchIndexer|SecurityHealthService|SgrmBroker|MsMpEng|NisSrv)' -and
    $_.PathName -notmatch '(?i)Windows Defender'
} | ForEach-Object {
    [ordered]@{ name = $_.Name; display = $_.DisplayName; state = $_.State; path = $_.PathName }
})

$o | ConvertTo-Json -Depth 6 -Compress
`
	cmd := exec.CommandContext(ctx, psExe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return cimBatchSnapshot{}, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	raw := bytes.TrimSpace(stdout.Bytes())
	// Strip UTF-8 BOM if present
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	var snap cimBatchSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return cimBatchSnapshot{}, fmt.Errorf("parse cim batch json: %w", err)
	}
	return snap, nil
}

func resolvePSExe() string {
	pwsh := `C:\Program Files\PowerShell\7\pwsh.exe`
	if _, err := os.Stat(pwsh); err == nil {
		return pwsh
	}
	return `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
}

func mergeCIMSnapshot(rep *DiagnosticReport, s cimBatchSnapshot) {
	rep.System.OSCaption = s.OSCaption
	rep.System.OSBuild = s.OSBuild
	rep.System.UptimeHours = s.UptimeHours
	rep.System.PowerPlanName = s.PowerPlanName
	rep.System.PowerPlanGUID = s.PowerPlanGUID
	rep.System.RAMSpeedMHz = s.RAMSpeedMHz
	rep.System.RAMSticksCount = s.RAMSticksCount
	rep.System.GPUTempC = s.GPUTempC
	rep.System.GPUVRAMUsedMB = s.GPUVRAMUsedMB
	rep.System.GPUVRAMTotalMB = s.GPUVRAMTotalMB
	rep.System.GPUPState = s.GPUPState
	rep.System.PhysicalDisks = s.PhysicalDisks
	rep.System.TotalProcessCnt = s.TotalProcs
	rep.System.TopRAMProcesses = s.TopRAM
	rep.System.TopCPUProcesses = s.TopCPU
	rep.System.LogiAgentPID = s.LogiPID
	rep.System.LogiAgentCPUSec = s.LogiCPUSec
	rep.System.LogiAgentMemMB = s.LogiMemMB

	rep.Platform.Manufacturer = s.Manufacturer
	rep.Platform.Model = s.Model
	rep.Platform.BaseBoard = s.BaseBoard
	rep.Platform.BIOSVersion = s.BIOSVersion
	rep.Platform.HasBattery = s.HasBattery
	rep.Platform.BatteryWearPct = s.BatteryWearPct
	rep.Platform.CPUName = s.CPUName
	rep.Platform.CPUCores = s.CPUCores
	rep.Platform.CPULogical = s.CPULogical
	rep.Platform.GPUName = s.GPUName
	rep.Platform.GPUDriverVersion = s.GPUDriverVersion
	rep.Platform.VirtualDisplayCount = s.VirtualDispCount
	rep.Platform.FlightSigningEnabled = s.FlightSigning
	rep.Platform.TestSigningEnabled = s.TestSigning
	rep.Platform.SecureBootEnabled = s.SecureBoot
	rep.Platform.TransparentProxyDetected = s.TransparentProxy

	// 判断台式机 vs 笔记本
	isLaptopChassis := false
	for _, ct := range s.ChassisTypes {
		if ct == 8 || ct == 9 || ct == 10 || ct == 14 || ct == 30 || ct == 31 || ct == 32 {
			isLaptopChassis = true
			break
		}
	}
	if s.HasBattery || isLaptopChassis {
		rep.Platform.FormFactor = FormLaptop
	} else if len(s.ChassisTypes) > 0 || s.BaseBoard != "" {
		rep.Platform.FormFactor = FormDesktop
	} else {
		rep.Platform.FormFactor = FormUnknown
	}

	rep.Network.AdapterName = s.NetAdapterName
	rep.Network.AdapterDesc = s.NetAdapterDesc
	rep.Network.PnPDeviceID = s.NetPnPDeviceID
	rep.Network.IsWiFi = s.NetIsWiFi
	rep.Network.LinkSpeedText = s.NetLinkSpeedText
	rep.Network.LinkSpeedMbps = s.NetLinkMbps
	if rep.Network.LinkSpeedMbps == 0 {
		rep.Network.LinkSpeedMbps = parseLinkSpeedMbps(s.NetLinkSpeedText)
	}
	rep.Network.Gateway = s.NetGateway
	rep.Network.DNSServers = s.NetDNS
	rep.Network.AllowPowerOff = s.NetAllowPowerOff
	rep.Network.EnergySavingProps = s.NetEnergyProps
	enCnt := 0
	for _, p := range s.NetEnergyProps {
		if p.CurrentValue == "1" {
			enCnt++
		}
	}
	rep.Network.EnergyEnabledCount = enCnt
	rep.Network.WiFiSSID = s.WiFiSSID
	rep.Network.WiFiSignalPct = s.WiFiSignalPct
	rep.Network.WiFiRadioType = s.WiFiRadio
	rep.Network.BandwidthHintApps = s.BandwidthApps

	rep.InputGPU.USBSelectiveSuspendAC = s.USBSuspendAC
	rep.InputGPU.USBSelectiveSuspendDC = s.USBSuspendDC
	rep.InputGPU.USBDevices = s.USBDevices
	rep.InputGPU.USBPowerOffTotal = len(s.USBDevices)
	uOn := 0
	for _, d := range s.USBDevices {
		if d.AllowPowerOff {
			uOn++
		}
	}
	rep.InputGPU.USBPowerOffEnabledCount = uOn
	rep.InputGPU.GameDVREnabled = s.GameDVREnabled
	rep.InputGPU.HookAndOverlayProcesses = s.HookProcs
	rep.InputGPU.VirtualAudioDevices = s.VirtualAudio
	rep.InputGPU.GPUErrorCount30d = s.GPUErrorCnt
	rep.InputGPU.KernelPower41Count30d = s.KP41Cnt
	rep.InputGPU.LiveKernelReports = s.LiveKernelFiles
	rep.InputGPU.ErrorSummaries = s.ErrorSummaries

	rep.Storage.PagefileCurrentGB = s.PagefileCurrent
	rep.Storage.PagefilePeakGB = s.PagefilePeak

	for _, t := range s.SchedTasks {
		tier, cat, prot, reason := ClassifyStartupEntry("sched_task", t.Name, t.Actions, t.Path)
		rep.Startup.Items = append(rep.Startup.Items, ClassifiedEntry{
			ID:        fmt.Sprintf("task:%s%s", t.Path, t.Name),
			Kind:      "sched_task",
			Name:      t.Name,
			Scope:     t.Path,
			Command:   t.Actions,
			Enabled:   true,
			Tier:      tier,
			Category:  cat,
			Protected: prot,
			ReasonKey: reason,
			TaskPath:  t.Path,
		})
	}
	for _, sv := range s.AutoServices {
		tier, cat, prot, reason := ClassifyStartupEntry("service", sv.Name+" "+sv.Display, sv.Path, "Service")
		rep.Startup.Items = append(rep.Startup.Items, ClassifiedEntry{
			ID:        fmt.Sprintf("svc:%s", sv.Name),
			Kind:      "service",
			Name:      sv.Name,
			Scope:     "Service",
			Command:   sv.Path,
			Enabled:   true,
			Running:   strings.EqualFold(sv.State, "Running"),
			Tier:      tier,
			Category:  cat,
			Protected: prot,
			ReasonKey: reason,
		})
	}
}

func mergeBrowserStats(rep *DiagnosticReport, diskList []BrowserInstanceReport, procRows []cimBrowserProcRow) {
	byFam := map[string]*BrowserInstanceReport{}
	// 合并同家族通道（Edge + Edge Beta -> Edge，Chrome + Chrome Dev -> Chrome）
	for _, b := range diskList {
		fam := "Chrome"
		if strings.Contains(strings.ToLower(b.Name), "edge") {
			fam = "Edge"
		}
		dst, ok := byFam[fam]
		if !ok {
			cp := b
			cp.Name = fam
			byFam[fam] = &cp
		} else {
			dst.UserDataTotalMB = round2(dst.UserDataTotalMB + b.UserDataTotalMB)
			dst.CleanableCacheMB = round2(dst.CleanableCacheMB + b.CleanableCacheMB)
			dst.CrashpadMB = round2(dst.CrashpadMB + b.CrashpadMB)
			dst.ExtensionsInstalled += b.ExtensionsInstalled
			dst.ExtensionsEnabled += b.ExtensionsEnabled
			dst.AllURLsExtCount += b.AllURLsExtCount
			dst.EnabledWalletCount += b.EnabledWalletCount
			dst.DuplicateEnabledNames = append(dst.DuplicateEnabledNames, b.DuplicateEnabledNames...)
			dst.BandwidthSharingExts = append(dst.BandwidthSharingExts, b.BandwidthSharingExts...)
			dst.OverlappingAdBlockers = append(dst.OverlappingAdBlockers, b.OverlappingAdBlockers...)
		}
	}
	for _, pr := range procRows {
		dst, ok := byFam[pr.Family]
		if !ok {
			dst = &BrowserInstanceReport{Name: pr.Family}
			byFam[pr.Family] = dst
		}
		dst.ProcessCount += pr.Count
		dst.TotalWorkingSetMB = round2(dst.TotalWorkingSetMB + pr.WSMB)
		dst.TotalPrivateMB = round2(dst.TotalPrivateMB + pr.PrivMB)
		switch pr.Cat {
		case "Tab":
			dst.TabCount += pr.Count
			dst.TabPrivateMB = round2(dst.TabPrivateMB + pr.PrivMB)
		case "Ext":
			dst.ExtensionProcCount += pr.Count
			dst.ExtensionPrivateMB = round2(dst.ExtensionPrivateMB + pr.PrivMB)
		case "GPU":
			dst.GPUPrivateMB = round2(dst.GPUPrivateMB + pr.PrivMB)
		}
	}

	var list []BrowserInstanceReport
	for _, name := range []string{"Edge", "Chrome"} {
		if b, ok := byFam[name]; ok {
			list = append(list, *b)
			rep.Browser.TotalPrivateMB = round2(rep.Browser.TotalPrivateMB + b.TotalPrivateMB)
			rep.Browser.TotalWorkingSetMB = round2(rep.Browser.TotalWorkingSetMB + b.TotalWorkingSetMB)
			rep.Browser.TotalCacheMB = round2(rep.Browser.TotalCacheMB + b.CleanableCacheMB)
			rep.Browser.TotalCrashpadMB = round2(rep.Browser.TotalCrashpadMB + b.CrashpadMB)
		}
	}
	rep.Browser.Browsers = list
	rep.Storage.BrowserCrashpadMB = rep.Browser.TotalCrashpadMB
}

var linkSpeedRe = regexp.MustCompile(`(?i)([\d.]+)\s*(gbps|mbps)`)

func parseLinkSpeedMbps(raw string) int {
	m := linkSpeedRe.FindStringSubmatch(raw)
	if len(m) != 3 {
		return 0
	}
	val, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	if strings.EqualFold(m[2], "gbps") {
		return int(val * 1000)
	}
	return int(val)
}
