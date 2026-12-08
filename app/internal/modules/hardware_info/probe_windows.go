//go:build windows

package hardwareinfo

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"math/bits"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"agent_deck/internal/drivers/hwids"
	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

var (
	hwKernel32DLL = windows.NewLazySystemDLL("kernel32.dll")
	hwUser32DLL   = windows.NewLazySystemDLL("user32.dll")
	hwCfgMgr32DLL = windows.NewLazySystemDLL("cfgmgr32.dll")

	procHWGetSystemFirmwareTable             = hwKernel32DLL.NewProc("GetSystemFirmwareTable")
	procHWGetLogicalProcessorInformationEx   = hwKernel32DLL.NewProc("GetLogicalProcessorInformationEx")
	procHWGetSystemTimes                     = hwKernel32DLL.NewProc("GetSystemTimes")
	procHWGlobalMemoryStatusEx               = hwKernel32DLL.NewProc("GlobalMemoryStatusEx")
	procHWGetTickCount64                     = hwKernel32DLL.NewProc("GetTickCount64")
	procHWGetFirmwareType                    = hwKernel32DLL.NewProc("GetFirmwareType")
	procHWIsProcessorFeaturePresent          = hwKernel32DLL.NewProc("IsProcessorFeaturePresent")
	procHWGetSystemPowerStatus               = hwKernel32DLL.NewProc("GetSystemPowerStatus")
	procHWGetLogicalDrives                   = hwKernel32DLL.NewProc("GetLogicalDrives")
	procHWGetDriveTypeW                      = hwKernel32DLL.NewProc("GetDriveTypeW")
	procHWGetDiskFreeSpaceExW                = hwKernel32DLL.NewProc("GetDiskFreeSpaceExW")
	procHWGetVolumeInformationW              = hwKernel32DLL.NewProc("GetVolumeInformationW")
	procHWEnumDisplayDevicesW                = hwUser32DLL.NewProc("EnumDisplayDevicesW")
	procHWEnumDisplaySettingsExW             = hwUser32DLL.NewProc("EnumDisplaySettingsExW")
	procHWCMGetDeviceIDListSizeW             = hwCfgMgr32DLL.NewProc("CM_Get_Device_ID_List_SizeW")
	procHWCMGetDeviceIDListW                 = hwCfgMgr32DLL.NewProc("CM_Get_Device_ID_ListW")
)

const (
	rsmbSignature                   = 0x52534D42 // 'RSMB'
	relProcessorCore                = 0
	relCache                        = 2
	ioctlStorageQueryProperty       = 0x002D1400
	ioctlDiskGetDriveGeometryEx     = 0x000700A0
	ioctlVolumeGetVolumeDiskExtents = 0x00560000
	enumCurrentSettings             = 0xFFFFFFFF
	displayDeviceActive             = 0x00000001
	displayDevicePrimary            = 0x00000004
	eddGetDeviceInterfaceName       = 0x00000001
	driveRemovable                  = 2
	driveFixed                      = 3

	pfSSE3Available     = 13
	pfVirtEnabled       = 21
	pfAVXAvailable      = 39
	pfAVX2Available     = 40
	pfAVX512FAvailable  = 41

	nvmlOK            uintptr = 0
	nvmlTempGPU       uintptr = 0
	nvmlClockGraphics uintptr = 0
	nvmlClockMem      uintptr = 2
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

type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

type storagePropertyQuery struct {
	PropertyID uint32
	QueryType  uint32
	Additional [4]byte
}

type displayDeviceW struct {
	CB           uint32
	DeviceName   [32]uint16
	DeviceString [128]uint16
	StateFlags   uint32
	DeviceID     [128]uint16
	DeviceKey    [128]uint16
}

type devModeW struct {
	DeviceName    [32]uint16
	SpecVersion   uint16
	DriverVersion uint16
	Size          uint16
	DriverExtra   uint16
	Fields        uint32
	PositionX     int32
	PositionY     int32
	Orientation   uint32
	FixedOutput   uint32
	Color         int16
	Duplex        int16
	YResolution   int16
	TTOption      int16
	Collate       int16
	FormName      [32]uint16
	LogPixels     uint16
	BitsPerPel    uint32
	PelsWidth     uint32
	PelsHeight    uint32
	DisplayFlags  uint32
	DisplayFreq   uint32
	ICMMethod     uint32
	ICMIntent     uint32
	MediaType     uint32
	DitherType    uint32
	Reserved1     uint32
	Reserved2     uint32
	PanningWidth  uint32
	PanningHeight uint32
}

type nvmlMemory struct {
	Total uint64
	Free  uint64
	Used  uint64
}

type nvmlUtilization struct {
	GPU    uint32
	Memory uint32
}

type nvmlProber struct {
	mu             sync.Mutex
	initOnce       sync.Once
	ready          bool
	driverVersion  string
	cudaVersion    string
	procCount      *windows.LazyProc
	procHandle     *windows.LazyProc
	procName       *windows.LazyProc
	procMemInfo    *windows.LazyProc
	procUtil       *windows.LazyProc
	procTemp       *windows.LazyProc
	procPower      *windows.LazyProc
	procPowerLimit *windows.LazyProc
	procFan        *windows.LazyProc
	procClock      *windows.LazyProc
}

var winHWnvml nvmlProber

func (n *nvmlProber) ensureInit() bool {
	n.initOnce.Do(func() {
		dll := loadNVMLDLL()
		if dll == nil {
			return
		}
		initProc := dll.NewProc("nvmlInit_v2")
		if initProc.Find() != nil {
			initProc = dll.NewProc("nvmlInit")
			if initProc.Find() != nil {
				return
			}
		}
		procCount := dll.NewProc("nvmlDeviceGetCount_v2")
		procHandle := dll.NewProc("nvmlDeviceGetHandleByIndex_v2")
		procMemInfo := dll.NewProc("nvmlDeviceGetMemoryInfo")
		if procCount.Find() != nil || procHandle.Find() != nil || procMemInfo.Find() != nil {
			return
		}
		if ret, _, _ := initProc.Call(); ret != nvmlOK {
			return
		}
		n.procCount = procCount
		n.procHandle = procHandle
		n.procName = dll.NewProc("nvmlDeviceGetName")
		n.procMemInfo = procMemInfo
		n.procUtil = dll.NewProc("nvmlDeviceGetUtilizationRates")
		n.procTemp = dll.NewProc("nvmlDeviceGetTemperature")
		n.procPower = dll.NewProc("nvmlDeviceGetPowerUsage")
		n.procPowerLimit = dll.NewProc("nvmlDeviceGetEnforcedPowerLimit")
		n.procFan = dll.NewProc("nvmlDeviceGetFanSpeed")
		n.procClock = dll.NewProc("nvmlDeviceGetClockInfo")

		if procDrv := dll.NewProc("nvmlSystemGetDriverVersion"); procDrv.Find() == nil {
			var buf [80]byte
			if ret, _, _ := procDrv.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); ret == nvmlOK {
				n.driverVersion = parseCString(buf[:])
			}
		}
		if procCUDA := dll.NewProc("nvmlSystemGetCudaDriverVersion_v2"); procCUDA.Find() == nil {
			var cudaVer int32
			if ret, _, _ := procCUDA.Call(uintptr(unsafe.Pointer(&cudaVer))); ret == nvmlOK && cudaVer > 0 {
				major := cudaVer / 1000
				minor := (cudaVer % 1000) / 10
				n.cudaVersion = fmt.Sprintf("%d.%d", major, minor)
			}
		}
		n.ready = true
	})
	return n.ready
}

func loadNVMLDLL() *windows.LazyDLL {
	sysDLL := windows.NewLazySystemDLL("nvml.dll")
	if sysDLL.Load() == nil {
		return sysDLL
	}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		cand := filepath.Join(pf, "NVIDIA Corporation", "NVSMI", "nvml.dll")
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			alt := windows.NewLazyDLL(cand)
			if alt.Load() == nil {
				return alt
			}
		}
	}
	return nil
}

func (n *nvmlProber) sampleAll() ([]GPULiveSample, string, string) {
	if !n.ensureInit() {
		return nil, "", ""
	}
	n.mu.Lock()
	defer n.mu.Unlock()

	var count uint32
	if ret, _, _ := n.procCount.Call(uintptr(unsafe.Pointer(&count))); ret != nvmlOK || count == 0 {
		return nil, n.driverVersion, n.cudaVersion
	}
	if count > 16 {
		count = 16
	}
	out := make([]GPULiveSample, 0, count)
	for i := uint32(0); i < count; i++ {
		var dev uintptr
		if ret, _, _ := n.procHandle.Call(uintptr(i), uintptr(unsafe.Pointer(&dev))); ret != nvmlOK || dev == 0 {
			continue
		}
		var mem nvmlMemory
		if ret, _, _ := n.procMemInfo.Call(dev, uintptr(unsafe.Pointer(&mem))); ret != nvmlOK {
			continue
		}
		sample := GPULiveSample{
			Index:          int(i),
			VRAMUsedBytes:  mem.Used,
			VRAMTotalBytes: mem.Total,
			Available:      true,
		}
		if n.procName != nil && n.procName.Find() == nil {
			var nameBuf [96]byte
			if ret, _, _ := n.procName.Call(dev, uintptr(unsafe.Pointer(&nameBuf[0])), uintptr(len(nameBuf))); ret == nvmlOK {
				sample.Name = parseCString(nameBuf[:])
			}
		}
		if n.procUtil != nil && n.procUtil.Find() == nil {
			var util nvmlUtilization
			if ret, _, _ := n.procUtil.Call(dev, uintptr(unsafe.Pointer(&util))); ret == nvmlOK {
				sample.UtilizationPct = int(util.GPU)
			}
		}
		if n.procTemp != nil && n.procTemp.Find() == nil {
			var tempC uint32
			if ret, _, _ := n.procTemp.Call(dev, nvmlTempGPU, uintptr(unsafe.Pointer(&tempC))); ret == nvmlOK {
				sample.TempC = int(tempC)
			}
		}
		if n.procPower != nil && n.procPower.Find() == nil {
			var mw uint32
			if ret, _, _ := n.procPower.Call(dev, uintptr(unsafe.Pointer(&mw))); ret == nvmlOK {
				sample.PowerW = math.Round(float64(mw)/100.0) / 10.0
			}
		}
		if n.procPowerLimit != nil && n.procPowerLimit.Find() == nil {
			var mw uint32
			if ret, _, _ := n.procPowerLimit.Call(dev, uintptr(unsafe.Pointer(&mw))); ret == nvmlOK {
				sample.PowerLimitW = math.Round(float64(mw)/100.0) / 10.0
			}
		}
		if n.procFan != nil && n.procFan.Find() == nil {
			var fan uint32
			if ret, _, _ := n.procFan.Call(dev, uintptr(unsafe.Pointer(&fan))); ret == nvmlOK {
				sample.FanPct = int(fan)
			}
		}
		if n.procClock != nil && n.procClock.Find() == nil {
			var gClk, mClk uint32
			if ret, _, _ := n.procClock.Call(dev, nvmlClockGraphics, uintptr(unsafe.Pointer(&gClk))); ret == nvmlOK {
				sample.GraphicsClockMHz = int(gClk)
			}
			if ret, _, _ := n.procClock.Call(dev, nvmlClockMem, uintptr(unsafe.Pointer(&mClk))); ret == nvmlOK {
				sample.MemoryClockMHz = int(mClk)
			}
		}
		out = append(out, sample)
	}
	return out, n.driverVersion, n.cudaVersion
}

type windowsHardwareProber struct {
	cpuMu       sync.Mutex
	hasPrevCPU  bool
	prevIdle    uint64
	prevKernel  uint64
	prevUser    uint64
	lastCPUPct  float64
}

func newPlatformProber() platformProber {
	return &windowsHardwareProber{}
}

func (p *windowsHardwareProber) Scan(ctx context.Context) (HardwareSnapshot, error) {
	start := time.Now()
	hostName, _ := os.Hostname()
	smbios := probeSMBIOSWindows()
	osInfo := probeOSWindows()
	cpuInfo := probeCPUWindows(smbios)
	memInfo := probeMemoryWindows(smbios)
	gpus := probeGPUsWindows()
	disks, volumes := probeStorageWindows()
	displays := probeDisplaysWindows()
	networks := probeNetworksWindows()
	audio := probeAudioWindows()
	battery := probeBatteryWindows()

	// 采集基线 CPU 占用时间片，保证首次进入实时监控立即可算百分比
	p.sampleCPUPercent()

	elapsed := time.Since(start).Milliseconds()
	if elapsed <= 0 {
		elapsed = 1
	}
	return HardwareSnapshot{
		ScannedAt: time.Now(),
		ElapsedMs: elapsed,
		HostName:  hostName,
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
		OS:        osInfo,
		System:    smbios.Board,
		CPU:       cpuInfo,
		Memory:    memInfo,
		GPUs:      gpus,
		Disks:     disks,
		Volumes:   volumes,
		Displays:  displays,
		Networks:  networks,
		Audio:     audio,
		Battery:   battery,
	}, nil
}

func (p *windowsHardwareProber) SampleLive(_ context.Context) LiveTelemetry {
	cpuPct := p.sampleCPUPercent()
	totalMem, availMem, memPct := probeGlobalMemory()
	var usedMem uint64
	if totalMem > availMem {
		usedMem = totalMem - availMem
	}
	gpus, _, _ := winHWnvml.sampleAll()
	return LiveTelemetry{
		SampledAt:     time.Now(),
		CPUPercent:    cpuPct,
		MemUsedBytes:  usedMem,
		MemTotalBytes: totalMem,
		MemPercent:    memPct,
		UptimeSec:     probeUptimeSeconds(),
		Battery:       probeBatteryWindows(),
		GPUs:          gpus,
	}
}

func (p *windowsHardwareProber) sampleCPUPercent() float64 {
	var idleFT, kernelFT, userFT windows.Filetime
	r, _, _ := procHWGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&idleFT)),
		uintptr(unsafe.Pointer(&kernelFT)),
		uintptr(unsafe.Pointer(&userFT)),
	)
	if r == 0 {
		return p.lastCPUPct
	}
	idle := filetimeToUint64(idleFT)
	kernel := filetimeToUint64(kernelFT)
	user := filetimeToUint64(userFT)

	p.cpuMu.Lock()
	defer p.cpuMu.Unlock()
	if !p.hasPrevCPU {
		p.prevIdle, p.prevKernel, p.prevUser = idle, kernel, user
		p.hasPrevCPU = true
		return 0
	}
	dIdle := idle - p.prevIdle
	dKernel := kernel - p.prevKernel
	dUser := user - p.prevUser
	p.prevIdle, p.prevKernel, p.prevUser = idle, kernel, user

	total := dKernel + dUser
	if total == 0 {
		return p.lastCPUPct
	}
	var busy uint64
	if total > dIdle {
		busy = total - dIdle
	}
	pct := math.Round(float64(busy)/float64(total)*1000.0) / 10.0
	if pct < 0 {
		pct = 0
	} else if pct > 100 {
		pct = 100
	}
	p.lastCPUPct = pct
	return pct
}

func filetimeToUint64(ft windows.Filetime) uint64 {
	return uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
}

func probeUptimeSeconds() uint64 {
	if procHWGetTickCount64.Find() == nil {
		ms, _, _ := procHWGetTickCount64.Call()
		return uint64(ms) / 1000
	}
	return 0
}

func probeSMBIOSWindows() SMBIOSInfo {
	if procHWGetSystemFirmwareTable.Find() != nil {
		return SMBIOSInfo{}
	}
	size, _, _ := procHWGetSystemFirmwareTable.Call(rsmbSignature, 0, 0, 0)
	if size == 0 || size > 4*1024*1024 {
		return SMBIOSInfo{}
	}
	buf := make([]byte, size)
	n, _, _ := procHWGetSystemFirmwareTable.Call(
		rsmbSignature, 0,
		uintptr(unsafe.Pointer(&buf[0])),
		size,
	)
	if n == 0 {
		return SMBIOSInfo{}
	}
	return ParseSMBIOSRaw(buf[:n])
}

func probeOSWindows() OSInfo {
	info := OSInfo{
		ProductName:    "Windows",
		Arch:           runtime.GOARCH,
		UptimeSec:      probeUptimeSeconds(),
		BootMode:       "Unknown",
		SecureBoot:     "unknown",
		Virtualization: isProcFeaturePresent(pfVirtEnabled),
		IsAdmin:        windows.GetCurrentProcessToken().IsElevated(),
	}
	if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, winreg.QUERY_VALUE); err == nil {
		prod, _, _ := k.GetStringValue("ProductName")
		disp, _, _ := k.GetStringValue("DisplayVersion")
		buildStr, _, _ := k.GetStringValue("CurrentBuildNumber")
		ubr, _, _ := k.GetIntegerValue("UBR")
		_ = k.Close()

		buildNum, _ := strconv.Atoi(strings.TrimSpace(buildStr))
		if buildNum >= 22000 && strings.Contains(prod, "Windows 10") {
			prod = strings.Replace(prod, "Windows 10", "Windows 11", 1)
		}
		if p := strings.TrimSpace(prod); p != "" {
			info.ProductName = p
		}
		info.DisplayVersion = strings.TrimSpace(disp)
		if buildNum > 0 {
			info.Build = fmt.Sprintf("%d.%d", buildNum, ubr)
		}
	}
	if procHWGetFirmwareType.Find() == nil {
		var fwType uint32
		if r, _, _ := procHWGetFirmwareType.Call(uintptr(unsafe.Pointer(&fwType))); r != 0 {
			switch fwType {
			case 1:
				info.BootMode = "Legacy BIOS"
			case 2:
				info.BootMode = "UEFI"
			}
		}
	}
	if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\SecureBoot\State`, winreg.QUERY_VALUE); err == nil {
		if val, _, gerr := k.GetIntegerValue("UEFISecureBootEnabled"); gerr == nil {
			if val == 1 {
				info.SecureBoot = "enabled"
			} else {
				info.SecureBoot = "disabled"
			}
		}
		_ = k.Close()
	} else if info.BootMode == "Legacy BIOS" {
		info.SecureBoot = "unsupported"
	}
	return info
}

func isProcFeaturePresent(feat uint32) bool {
	if procHWIsProcessorFeaturePresent.Find() != nil {
		return false
	}
	r, _, _ := procHWIsProcessorFeaturePresent.Call(uintptr(feat))
	return r != 0
}

func probeCPUWindows(smbios SMBIOSInfo) CPUInfo {
	info := CPUInfo{
		Name:         smbios.CPUName,
		Vendor:       smbios.CPUVendor,
		Socket:       smbios.CPUSocket,
		Architecture: runtime.GOARCH,
		LogicalCores: runtime.NumCPU(),
		MaxClockMHz:  smbios.CPUMaxMHz,
		BaseClockMHz: smbios.CPUCurMHz,
	}
	if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, winreg.QUERY_VALUE); err == nil {
		if name, _, gerr := k.GetStringValue("ProcessorNameString"); gerr == nil && strings.TrimSpace(name) != "" {
			info.Name = strings.Join(strings.Fields(name), " ")
		}
		if vend, _, gerr := k.GetStringValue("VendorIdentifier"); gerr == nil && strings.TrimSpace(vend) != "" {
			info.Vendor = strings.TrimSpace(vend)
		}
		if mhz, _, gerr := k.GetIntegerValue("~MHz"); gerr == nil && mhz > 0 {
			info.BaseClockMHz = int(mhz)
		}
		_ = k.Close()
	}

	phys, logi, perf, eff := probeCPUTopologyWindows()
	if phys > 0 {
		info.PhysicalCores = phys
	} else if smbios.CPUCores > 0 {
		info.PhysicalCores = smbios.CPUCores
	} else {
		info.PhysicalCores = info.LogicalCores
	}
	if logi > 0 {
		info.LogicalCores = logi
	}
	info.PerfCores = perf
	info.EffCores = eff

	l1, l2, l3 := probeCPUCachesWindows()
	info.L1CacheKB = l1
	info.L2CacheKB = l2
	info.L3CacheKB = l3

	var feats []string
	if isProcFeaturePresent(pfAVX512FAvailable) {
		feats = append(feats, "AVX-512")
	}
	if isProcFeaturePresent(pfAVX2Available) {
		feats = append(feats, "AVX2")
	} else if isProcFeaturePresent(pfAVXAvailable) {
		feats = append(feats, "AVX")
	}
	if isProcFeaturePresent(pfSSE3Available) {
		feats = append(feats, "SSE3+")
	}
	if isProcFeaturePresent(pfVirtEnabled) {
		feats = append(feats, "VT-x / AMD-V")
	}
	info.Features = feats
	return info
}

func probeCPUTopologyWindows() (phys, logi, perf, eff int) {
	if procHWGetLogicalProcessorInformationEx.Find() != nil {
		return 0, 0, 0, 0
	}
	var needed uint32
	_, _, _ = procHWGetLogicalProcessorInformationEx.Call(relProcessorCore, 0, uintptr(unsafe.Pointer(&needed)))
	if needed == 0 || needed > 2*1024*1024 {
		return 0, 0, 0, 0
	}
	buf := make([]byte, needed)
	r, _, _ := procHWGetLogicalProcessorInformationEx.Call(relProcessorCore, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&needed)))
	if r == 0 {
		return 0, 0, 0, 0
	}

	classCounts := map[byte]int{}
	off := 0
	for off+32 <= int(needed) {
		rel := binary.LittleEndian.Uint32(buf[off : off+4])
		sz := int(binary.LittleEndian.Uint32(buf[off+4 : off+8]))
		if sz < 32 || off+sz > int(needed) {
			break
		}
		if rel == relProcessorCore {
			phys++
			effClass := buf[off+9]
			classCounts[effClass]++
			groupCount := int(binary.LittleEndian.Uint16(buf[off+30 : off+32]))
			gOff := off + 32
			for g := 0; g < groupCount && gOff+16 <= off+sz; g++ {
				mask := binary.LittleEndian.Uint64(buf[gOff : gOff+8])
				logi += bits.OnesCount64(mask)
				gOff += 16
			}
		}
		off += sz
	}
	if len(classCounts) >= 2 {
		var maxClass byte
		for cls := range classCounts {
			if cls > maxClass {
				maxClass = cls
			}
		}
		perf = classCounts[maxClass]
		for cls, cnt := range classCounts {
			if cls != maxClass {
				eff += cnt
			}
		}
	}
	return phys, logi, perf, eff
}

func probeCPUCachesWindows() (l1KB, l2KB, l3KB int) {
	if procHWGetLogicalProcessorInformationEx.Find() != nil {
		return 0, 0, 0
	}
	var needed uint32
	_, _, _ = procHWGetLogicalProcessorInformationEx.Call(relCache, 0, uintptr(unsafe.Pointer(&needed)))
	if needed == 0 || needed > 2*1024*1024 {
		return 0, 0, 0
	}
	buf := make([]byte, needed)
	r, _, _ := procHWGetLogicalProcessorInformationEx.Call(relCache, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&needed)))
	if r == 0 {
		return 0, 0, 0
	}
	off := 0
	for off+20 <= int(needed) {
		rel := binary.LittleEndian.Uint32(buf[off : off+4])
		sz := int(binary.LittleEndian.Uint32(buf[off+4 : off+8]))
		if sz < 20 || off+sz > int(needed) {
			break
		}
		if rel == relCache {
			level := buf[off+8]
			cacheBytes := binary.LittleEndian.Uint32(buf[off+12 : off+16])
			kb := int(cacheBytes / 1024)
			switch level {
			case 1:
				l1KB += kb
			case 2:
				l2KB += kb
			case 3:
				l3KB += kb
			}
		}
		off += sz
	}
	return l1KB, l2KB, l3KB
}

func probeGlobalMemory() (total, avail uint64, pct float64) {
	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	if r, _, _ := procHWGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms))); r != 0 {
		total = ms.TotalPhys
		avail = ms.AvailPhys
		if total > 0 {
			used := total - avail
			pct = math.Round(float64(used)/float64(total)*1000.0) / 10.0
		}
	}
	return total, avail, pct
}

func probeMemoryWindows(smbios SMBIOSInfo) MemoryInfo {
	total, avail, pct := probeGlobalMemory()
	var used uint64
	if total > avail {
		used = total - avail
	}
	memType := ""
	maxSpd := 0
	for _, m := range smbios.Modules {
		if memType == "" && m.Type != "" {
			memType = m.Type
		}
		effective := m.ConfiguredMTs
		if effective <= 0 {
			effective = m.SpeedMTs
		}
		if effective > maxSpd {
			maxSpd = effective
		}
	}
	return MemoryInfo{
		TotalBytes:     total,
		AvailBytes:     avail,
		UsedBytes:      used,
		UsagePercent:   pct,
		TotalSlots:     smbios.TotalSlots,
		PopulatedSlots: len(smbios.Modules),
		MemoryType:     memType,
		MaxSpeedMTs:    maxSpd,
		Modules:        smbios.Modules,
	}
}

func probePresentClassSubkeys(classGUID string) []string {
	if procHWCMGetDeviceIDListSizeW.Find() != nil || procHWCMGetDeviceIDListW.Find() != nil {
		return nil
	}
	const (
		cmFilterPresent = 0x00000100
		cmFilterClass   = 0x00000200
	)
	filterPtr, err := windows.UTF16PtrFromString(classGUID)
	if err != nil {
		return nil
	}
	var chars uint32
	flags := uintptr(cmFilterClass | cmFilterPresent)
	if r, _, _ := procHWCMGetDeviceIDListSizeW.Call(uintptr(unsafe.Pointer(&chars)), uintptr(unsafe.Pointer(filterPtr)), flags); r != 0 || chars <= 1 || chars > 1<<20 {
		return nil
	}
	buf := make([]uint16, chars)
	if r, _, _ := procHWCMGetDeviceIDListW.Call(uintptr(unsafe.Pointer(filterPtr)), uintptr(unsafe.Pointer(&buf[0])), uintptr(chars), flags); r != 0 {
		return nil
	}
	prefix := strings.ToLower(classGUID) + `\`
	seen := map[string]bool{}
	var subkeys []string
	start := 0
	for i := 0; i < len(buf); i++ {
		if buf[i] != 0 {
			continue
		}
		if i == start {
			break
		}
		instID := syscall.UTF16ToString(buf[start:i])
		start = i + 1
		if instID == "" {
			continue
		}
		k, oerr := winreg.OpenKey(winreg.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Enum\`+instID, winreg.QUERY_VALUE)
		if oerr != nil {
			continue
		}
		drv, _, _ := k.GetStringValue("Driver")
		_ = k.Close()
		drvLow := strings.ToLower(strings.TrimSpace(drv))
		if strings.HasPrefix(drvLow, prefix) {
			sub := strings.TrimSpace(drv[len(prefix):])
			if len(sub) == 4 && !seen[sub] {
				seen[sub] = true
				subkeys = append(subkeys, sub)
			}
		}
	}
	sort.Strings(subkeys)
	return subkeys
}

func probeGPUsWindows() []GPUInfo {
	const displayClassGUID = `{4d36e968-e325-11ce-bfc1-08002be10318}`
	const displayClassKey = `SYSTEM\CurrentControlSet\Control\Class\` + displayClassGUID
	var physical []GPUInfo
	var virtual []GPUInfo
	seenKey := map[string]bool{}

	subNames := probePresentClassSubkeys(displayClassGUID)
	if len(subNames) == 0 {
		if root, err := winreg.OpenKey(winreg.LOCAL_MACHINE, displayClassKey, winreg.ENUMERATE_SUB_KEYS); err == nil {
			subNames, _ = root.ReadSubKeyNames(-1)
			_ = root.Close()
			sort.Strings(subNames)
		}
	}
	for _, sub := range subNames {
		if len(sub) != 4 || sub[0] < '0' || sub[0] > '9' {
			continue
		}
		sk, err := winreg.OpenKey(winreg.LOCAL_MACHINE, displayClassKey+`\`+sub, winreg.QUERY_VALUE)
		if err != nil {
			continue
		}
		desc, _, _ := sk.GetStringValue("DriverDesc")
		prov, _, _ := sk.GetStringValue("ProviderName")
		drvVer, _, _ := sk.GetStringValue("DriverVersion")
		drvDate, _, _ := sk.GetStringValue("DriverDate")
		matchID, _, _ := sk.GetStringValue("MatchingDeviceId")
		vram := readRegMemorySize(sk)
		_ = sk.Close()

		desc = strings.TrimSpace(desc)
		if desc == "" {
			continue
		}
		dedup := strings.ToLower(desc + "|" + matchID)
		if seenKey[dedup] {
			continue
		}
		seenKey[dedup] = true

		g := GPUInfo{
			Name:          desc,
			Vendor:        strings.TrimSpace(prov),
			VRAMBytes:     vram,
			DriverVersion: strings.TrimSpace(drvVer),
			DriverDate:    strings.TrimSpace(drvDate),
			HardwareID:    strings.TrimSpace(matchID),
		}
		if matchID != "" {
			if m, ok := hwids.LookupHardwareID(matchID); ok {
				g.VendorID = m.VendorID
				g.DeviceID = m.DeviceID
				if m.VendorName != "" {
					g.Vendor = m.VendorName
				}
				if m.SubVendorName != "" {
					g.SubVendor = m.SubVendorName
				}
			}
		}
		classifyGPU(&g)
		if isVirtualDisplayAdapter(g.Name, g.Vendor, g.HardwareID) {
			virtual = append(virtual, g)
		} else {
			physical = append(physical, g)
		}
	}

	gpus := physical
	if len(gpus) == 0 {
		gpus = virtual
	}

	// 用 nvml.dll 实时数据补强 NVIDIA 显卡的精确 64 位显存、驱动/CUDA 版本、负载、温度、功耗与频率
	nvSamples, nvDrv, nvCUDA := winHWnvml.sampleAll()
	usedNV := make([]bool, len(nvSamples))
	for i := range gpus {
		if !gpus[i].IsNVIDIA {
			continue
		}
		bestIdx := -1
		for j, s := range nvSamples {
			if usedNV[j] {
				continue
			}
			if strings.EqualFold(gpus[i].Name, s.Name) || (s.Name != "" && strings.Contains(strings.ToLower(gpus[i].Name), strings.ToLower(s.Name))) {
				bestIdx = j
				break
			}
		}
		if bestIdx < 0 {
			for j := range nvSamples {
				if !usedNV[j] {
					bestIdx = j
					break
				}
			}
		}
		if bestIdx >= 0 {
			usedNV[bestIdx] = true
			applyNVMLSampleToGPU(&gpus[i], nvSamples[bestIdx], nvDrv, nvCUDA)
		}
	}
	for j, s := range nvSamples {
		if usedNV[j] {
			continue
		}
		g := GPUInfo{
			Name:     firstNonEmpty(s.Name, "NVIDIA GPU"),
			Vendor:   "NVIDIA Corporation",
			VendorID: "10DE",
			Discrete: true,
			IsNVIDIA: true,
		}
		applyNVMLSampleToGPU(&g, s, nvDrv, nvCUDA)
		gpus = append(gpus, g)
	}

	// 独显排前面，按显存降序
	sort.SliceStable(gpus, func(i, j int) bool {
		if gpus[i].Discrete != gpus[j].Discrete {
			return gpus[i].Discrete
		}
		return gpus[i].VRAMBytes > gpus[j].VRAMBytes
	})
	for i := range gpus {
		gpus[i].Index = i
	}
	return gpus
}

func applyNVMLSampleToGPU(g *GPUInfo, s GPULiveSample, nvDrv, nvCUDA string) {
	if s.VRAMTotalBytes > g.VRAMBytes {
		g.VRAMBytes = s.VRAMTotalBytes
	}
	if nvDrv != "" {
		g.DriverVersion = nvDrv
	}
	if nvCUDA != "" {
		g.CUDAVersion = nvCUDA
	}
	g.HasNVMLIndex = true
	g.NVMLIndex = s.Index
	g.TelemetryAvailable = s.Available
	g.UtilizationPct = s.UtilizationPct
	g.VRAMUsedBytes = s.VRAMUsedBytes
	g.TempC = s.TempC
	g.PowerW = s.PowerW
	g.PowerLimitW = s.PowerLimitW
	g.FanPct = s.FanPct
	g.GraphicsClockMHz = s.GraphicsClockMHz
	g.MemoryClockMHz = s.MemoryClockMHz
}

func readRegMemorySize(k winreg.Key) uint64 {
	if qw, _, err := k.GetIntegerValue("HardwareInformation.qwMemorySize"); err == nil && qw > 0 {
		return qw
	}
	if raw, _, err := k.GetBinaryValue("HardwareInformation.qwMemorySize"); err == nil && len(raw) >= 8 {
		return binary.LittleEndian.Uint64(raw[:8])
	}
	if dw, _, err := k.GetIntegerValue("HardwareInformation.MemorySize"); err == nil && dw > 0 {
		return dw
	}
	if raw, _, err := k.GetBinaryValue("HardwareInformation.MemorySize"); err == nil {
		if len(raw) >= 8 {
			return binary.LittleEndian.Uint64(raw[:8])
		}
		if len(raw) >= 4 {
			return uint64(binary.LittleEndian.Uint32(raw[:4]))
		}
	}
	return 0
}

func classifyGPU(g *GPUInfo) {
	lowName := strings.ToLower(g.Name)
	lowVend := strings.ToLower(g.Vendor)
	if strings.EqualFold(g.VendorID, "10DE") || strings.Contains(lowName, "nvidia") || strings.Contains(lowVend, "nvidia") {
		g.IsNVIDIA = true
		g.Discrete = true
		if g.Vendor == "" {
			g.Vendor = "NVIDIA Corporation"
		}
		return
	}
	if strings.EqualFold(g.VendorID, "1002") || strings.Contains(lowName, "radeon") || strings.Contains(lowVend, "amd") {
		if g.Vendor == "" {
			g.Vendor = "AMD"
		}
		if strings.Contains(lowName, "rx ") || strings.Contains(lowName, "pro ") || strings.Contains(lowName, "instinct") || g.VRAMBytes >= 3*giB {
			g.Discrete = true
		}
		return
	}
	if strings.EqualFold(g.VendorID, "8086") || strings.Contains(lowName, "intel") || strings.Contains(lowVend, "intel") {
		if g.Vendor == "" {
			g.Vendor = "Intel Corporation"
		}
		if strings.Contains(lowName, "arc") && g.VRAMBytes >= 3*giB {
			g.Discrete = true
		}
	}
}

func isVirtualDisplayAdapter(name, vendor, hwid string) bool {
	s := strings.ToLower(name + " " + vendor + " " + hwid)
	for _, kw := range []string{
		"microsoft basic display",
		"microsoft remote display",
		"orayidd",
		"parsec virtual",
		"virtual desktop monitor",
		"virtual display",
		"idd sample",
		"iddcx",
		"sunshine",
		"spacedesk",
		"citrix indirect",
		"todesk",
		"gameviewer",
		"rustdesk",
		"sunlogin",
		"anydesk",
		"luminon",
		"root\\idd",
	} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

func probeStorageWindows() ([]DiskInfo, []VolumeInfo) {
	volumes := probeVolumesWindows()
	diskVolumes := map[int][]VolumeInfo{}
	for _, v := range volumes {
		if idx, ok := queryVolumeDiskNumber(v.Drive); ok {
			diskVolumes[idx] = append(diskVolumes[idx], v)
		}
	}

	var disks []DiskInfo
	for idx := 0; idx < 16; idx++ {
		d, ok := probePhysicalDrive(idx)
		if !ok {
			continue
		}
		d.Volumes = diskVolumes[idx]
		if d.SizeBytes == 0 && len(d.Volumes) > 0 {
			for _, v := range d.Volumes {
				d.SizeBytes += v.TotalBytes
			}
		}
		disks = append(disks, d)
	}
	return disks, volumes
}

func probeVolumesWindows() []VolumeInfo {
	mask, _, _ := procHWGetLogicalDrives.Call()
	if mask == 0 {
		return nil
	}
	var out []VolumeInfo
	for i := 0; i < 26; i++ {
		if (mask & (1 << uint(i))) == 0 {
			continue
		}
		root := fmt.Sprintf(`%c:\`, 'A'+i)
		rootPtr, err := windows.UTF16PtrFromString(root)
		if err != nil {
			continue
		}
		dt, _, _ := procHWGetDriveTypeW.Call(uintptr(unsafe.Pointer(rootPtr)))
		if dt != driveFixed && dt != driveRemovable {
			continue
		}
		var freeAvail, totalBytes, totalFree uint64
		r, _, _ := procHWGetDiskFreeSpaceExW.Call(
			uintptr(unsafe.Pointer(rootPtr)),
			uintptr(unsafe.Pointer(&freeAvail)),
			uintptr(unsafe.Pointer(&totalBytes)),
			uintptr(unsafe.Pointer(&totalFree)),
		)
		if r == 0 || totalBytes == 0 {
			continue
		}
		var volNameBuf [256]uint16
		var fsNameBuf [64]uint16
		_, _, _ = procHWGetVolumeInformationW.Call(
			uintptr(unsafe.Pointer(rootPtr)),
			uintptr(unsafe.Pointer(&volNameBuf[0])), uintptr(len(volNameBuf)),
			0, 0, 0,
			uintptr(unsafe.Pointer(&fsNameBuf[0])), uintptr(len(fsNameBuf)),
		)
		var used uint64
		if totalBytes > totalFree {
			used = totalBytes - totalFree
		}
		out = append(out, VolumeInfo{
			Drive:      root,
			Label:      strings.TrimSpace(syscall.UTF16ToString(volNameBuf[:])),
			FileSystem: strings.TrimSpace(syscall.UTF16ToString(fsNameBuf[:])),
			TotalBytes: totalBytes,
			UsedBytes:  used,
			FreeBytes:  totalFree,
			Removable:  dt == driveRemovable,
		})
	}
	return out
}

func queryVolumeDiskNumber(driveRoot string) (int, bool) {
	letter := strings.TrimSuffix(strings.TrimSpace(driveRoot), `\`)
	if len(letter) < 2 {
		return 0, false
	}
	devPath := `\\.\` + letter
	ptr, err := windows.UTF16PtrFromString(devPath)
	if err != nil {
		return 0, false
	}
	h, err := windows.CreateFile(ptr, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil || h == windows.InvalidHandle {
		return 0, false
	}
	defer windows.CloseHandle(h)

	var buf [64]byte
	var returned uint32
	if err := windows.DeviceIoControl(h, ioctlVolumeGetVolumeDiskExtents, nil, 0, &buf[0], uint32(len(buf)), &returned, nil); err != nil {
		return 0, false
	}
	// VOLUME_DISK_EXTENTS: NumberOfDiskExtents (uint32 @0), padding (4B @4), DiskExtent.DiskNumber (uint32 @8)
	if returned < 12 || binary.LittleEndian.Uint32(buf[0:4]) == 0 {
		return 0, false
	}
	return int(binary.LittleEndian.Uint32(buf[8:12])), true
}

func probePhysicalDrive(idx int) (DiskInfo, bool) {
	devPath := fmt.Sprintf(`\\.\PhysicalDrive%d`, idx)
	ptr, err := windows.UTF16PtrFromString(devPath)
	if err != nil {
		return DiskInfo{}, false
	}
	h, err := windows.CreateFile(ptr, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil || h == windows.InvalidHandle {
		return DiskInfo{}, false
	}
	defer windows.CloseHandle(h)

	query := storagePropertyQuery{PropertyID: 0, QueryType: 0} // StorageDeviceProperty
	var outBuf [1024]byte
	var returned uint32
	if err := windows.DeviceIoControl(
		h,
		ioctlStorageQueryProperty,
		(*byte)(unsafe.Pointer(&query)),
		uint32(unsafe.Sizeof(query)),
		&outBuf[0],
		uint32(len(outBuf)),
		&returned,
		nil,
	); err != nil || returned < 32 {
		return DiskInfo{}, false
	}

	raw := outBuf[:returned]
	vendorOff := int(binary.LittleEndian.Uint32(raw[12:16]))
	productOff := int(binary.LittleEndian.Uint32(raw[16:20]))
	revOff := int(binary.LittleEndian.Uint32(raw[20:24]))
	serialOff := int(binary.LittleEndian.Uint32(raw[24:28]))
	busCode := raw[28]

	vendor := strings.TrimSpace(readCStringAt(raw, vendorOff))
	product := strings.TrimSpace(readCStringAt(raw, productOff))
	rev := strings.TrimSpace(readCStringAt(raw, revOff))
	serial := strings.TrimSpace(readCStringAt(raw, serialOff))
	model := strings.TrimSpace(product)
	if vendor != "" && model != "" && !strings.HasPrefix(strings.ToLower(model), strings.ToLower(vendor)) {
		model = vendor + " " + model
	} else if model == "" {
		model = vendor
	}
	if model == "" {
		model = fmt.Sprintf("Disk %d", idx)
	}

	busType := storageBusTypeName(busCode)
	mediaType := "SSD"
	if busType == "NVMe" {
		mediaType = "NVMe SSD"
	} else {
		seekQ := storagePropertyQuery{PropertyID: 7, QueryType: 0} // StorageDeviceSeekPenaltyProperty
		var seekBuf [16]byte
		var seekRet uint32
		if serr := windows.DeviceIoControl(
			h,
			ioctlStorageQueryProperty,
			(*byte)(unsafe.Pointer(&seekQ)),
			uint32(unsafe.Sizeof(seekQ)),
			&seekBuf[0],
			uint32(len(seekBuf)),
			&seekRet,
			nil,
		); serr == nil && seekRet >= 9 {
			if seekBuf[8] != 0 {
				mediaType = "HDD"
			} else {
				mediaType = "SSD"
			}
		} else if busType == "USB" {
			mediaType = "USB"
		}
	}

	var sizeBytes uint64
	var geomBuf [64]byte
	var geomRet uint32
	if gerr := windows.DeviceIoControl(h, ioctlDiskGetDriveGeometryEx, nil, 0, &geomBuf[0], uint32(len(geomBuf)), &geomRet, nil); gerr == nil && geomRet >= 32 {
		sizeBytes = binary.LittleEndian.Uint64(geomBuf[24:32])
	}

	return DiskInfo{
		Index:     idx,
		Model:     model,
		Vendor:    vendor,
		Serial:    serial,
		Firmware:  rev,
		BusType:   busType,
		MediaType: mediaType,
		SizeBytes: sizeBytes,
	}, true
}

func storageBusTypeName(code byte) string {
	switch code {
	case 1:
		return "SCSI"
	case 3:
		return "ATA"
	case 7:
		return "USB"
	case 8:
		return "RAID"
	case 10:
		return "SAS"
	case 11:
		return "SATA"
	case 14, 15:
		return "Virtual"
	case 17:
		return "NVMe"
	case 18:
		return "SCM"
	default:
		return "Storage"
	}
}

func probeDisplaysWindows() []DisplayInfo {
	if procHWEnumDisplayDevicesW.Find() != nil || procHWEnumDisplaySettingsExW.Find() != nil {
		return nil
	}
	var out []DisplayInfo
	seen := map[string]bool{}

	for aIdx := uint32(0); aIdx < 16; aIdx++ {
		var adapter displayDeviceW
		adapter.CB = uint32(unsafe.Sizeof(adapter))
		r, _, _ := procHWEnumDisplayDevicesW.Call(0, uintptr(aIdx), uintptr(unsafe.Pointer(&adapter)), 0)
		if r == 0 {
			break
		}
		if (adapter.StateFlags & displayDeviceActive) == 0 {
			continue
		}
		devName := syscall.UTF16ToString(adapter.DeviceName[:])
		if devName == "" || seen[devName] {
			continue
		}
		seen[devName] = true

		var dm devModeW
		dm.Size = uint16(unsafe.Sizeof(dm))
		dr, _, _ := procHWEnumDisplaySettingsExW.Call(
			uintptr(unsafe.Pointer(&adapter.DeviceName[0])),
			enumCurrentSettings,
			uintptr(unsafe.Pointer(&dm)),
			0,
		)
		if dr == 0 || dm.PelsWidth == 0 || dm.PelsHeight == 0 {
			continue
		}

		disp := DisplayInfo{
			DeviceName: devName,
			Width:      int(dm.PelsWidth),
			Height:     int(dm.PelsHeight),
			RefreshHz:  int(dm.DisplayFreq),
			Primary:    (adapter.StateFlags & displayDevicePrimary) != 0,
		}

		// 查找挂载在该输出口上的活跃显示器并读取 EDID
		for mIdx := uint32(0); mIdx < 4; mIdx++ {
			var mon displayDeviceW
			mon.CB = uint32(unsafe.Sizeof(mon))
			mr, _, _ := procHWEnumDisplayDevicesW.Call(
				uintptr(unsafe.Pointer(&adapter.DeviceName[0])),
				uintptr(mIdx),
				uintptr(unsafe.Pointer(&mon)),
				eddGetDeviceInterfaceName,
			)
			if mr == 0 {
				break
			}
			if (mon.StateFlags & displayDeviceActive) == 0 {
				continue
			}
			if edid, ok := readMonitorEDIDFromInterfaceID(syscall.UTF16ToString(mon.DeviceID[:])); ok && edid.Valid {
				disp.PNPCode = edid.PNPCode
				disp.Manufacturer = edid.Manufacturer
				disp.Model = edid.Model
				disp.DiagonalInch = edid.DiagonalInch
				disp.ManufactureYear = edid.ManufactureYear
				break
			}
			if s := strings.TrimSpace(syscall.UTF16ToString(mon.DeviceString[:])); s != "" && disp.Model == "" {
				disp.Model = s
			}
		}
		out = append(out, disp)
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Primary != out[j].Primary {
			return out[i].Primary
		}
		return out[i].DeviceName < out[j].DeviceName
	})
	return out
}

func readMonitorEDIDFromInterfaceID(ifaceID string) (EDIDInfo, bool) {
	// 示例格式: \\?\DISPLAY#GSM5B8F#5&2c7e1a4a&0&UID4352#{e6f07b5f-ee97-4a90-b076-33f57bf4eaa7}
	trimmed := strings.TrimPrefix(strings.TrimSpace(ifaceID), `\\?\`)
	parts := strings.Split(trimmed, "#")
	if len(parts) < 3 {
		return EDIDInfo{}, false
	}
	regPath := `SYSTEM\CurrentControlSet\Enum\` + parts[0] + `\` + parts[1] + `\` + parts[2] + `\Device Parameters`
	k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, regPath, winreg.QUERY_VALUE)
	if err != nil {
		return EDIDInfo{}, false
	}
	raw, _, rerr := k.GetBinaryValue("EDID")
	_ = k.Close()
	if rerr != nil || len(raw) < 128 {
		return EDIDInfo{}, false
	}
	info := ParseEDID(raw)
	return info, info.Valid
}

func probeNetworksWindows() []NetworkAdapterInfo {
	var size uint32 = 32 * 1024
	var buf []byte
	for attempt := 0; attempt < 3; attempt++ {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(
			windows.AF_UNSPEC,
			windows.GAA_FLAG_INCLUDE_PREFIX,
			0,
			(*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])),
			&size,
		)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return nil
		}
	}
	if len(buf) == 0 {
		return nil
	}

	var out []NetworkAdapterInfo
	for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
		if aa.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK {
			continue
		}
		name := strings.TrimSpace(windows.UTF16PtrToString(aa.FriendlyName))
		desc := strings.TrimSpace(windows.UTF16PtrToString(aa.Description))
		if name == "" && desc == "" {
			continue
		}

		mac := ""
		if aa.PhysicalAddressLength > 0 && int(aa.PhysicalAddressLength) <= len(aa.PhysicalAddress) {
			mac = strings.ToUpper(net.HardwareAddr(aa.PhysicalAddress[:aa.PhysicalAddressLength]).String())
		}

		adType := "other"
		switch aa.IfType {
		case windows.IF_TYPE_ETHERNET_CSMACD:
			adType = "ethernet"
		case windows.IF_TYPE_IEEE80211:
			adType = "wifi"
		case windows.IF_TYPE_TUNNEL:
			adType = "virtual"
		}
		physical := (adType == "ethernet" || adType == "wifi") && !isVirtualNIC(name, desc)
		if !physical && adType != "virtual" {
			adType = "virtual"
		}

		status := "down"
		if aa.OperStatus == windows.IfOperStatusUp {
			status = "up"
		}
		var speedMbps uint64
		if aa.TransmitLinkSpeed > 0 && aa.TransmitLinkSpeed < ^uint64(0) {
			speedMbps = aa.TransmitLinkSpeed / 1_000_000
		}

		var ipv4, ipv6 []string
		for ua := aa.FirstUnicastAddress; ua != nil; ua = ua.Next {
			if ua.Address.Sockaddr == nil {
				continue
			}
			sa, err := ua.Address.Sockaddr.Sockaddr()
			if err != nil {
				continue
			}
			switch addr := sa.(type) {
			case *syscall.SockaddrInet4:
				ip := net.IP(addr.Addr[:]).String()
				if !strings.HasPrefix(ip, "169.254.") {
					ipv4 = append(ipv4, ip)
				}
			case *syscall.SockaddrInet6:
				ip := net.IP(addr.Addr[:])
				if !ip.IsLinkLocalUnicast() {
					ipv6 = append(ipv6, ip.String())
				}
			}
		}

		out = append(out, NetworkAdapterInfo{
			Name:        name,
			Description: desc,
			Type:        adType,
			Status:      status,
			MAC:         mac,
			SpeedMbps:   speedMbps,
			IPv4:        ipv4,
			IPv6:        ipv6,
			Physical:    physical,
		})
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Physical != out[j].Physical {
			return out[i].Physical
		}
		if out[i].Status != out[j].Status {
			return out[i].Status == "up"
		}
		return out[i].SpeedMbps > out[j].SpeedMbps
	})
	return out
}

func isVirtualNIC(name, desc string) bool {
	s := strings.ToLower(name + " " + desc)
	for _, kw := range []string{
		"hyper-v", "vethernet", "vmware", "virtualbox", "wsl", "tailscale",
		"wireguard", "wintun", "tap-windows", "openvpn", "zerotier", "clash",
		"mihomo", "sing-box", "loopback", "bluetooth", "npcap", "virtual",
	} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

func probeAudioWindows() []AudioDeviceInfo {
	const mediaClassGUID = `{4d36e96c-e325-11ce-bfc1-08002be10318}`
	const mediaClassKey = `SYSTEM\CurrentControlSet\Control\Class\` + mediaClassGUID
	var out []AudioDeviceInfo
	seen := map[string]bool{}
	subNames := probePresentClassSubkeys(mediaClassGUID)
	if len(subNames) == 0 {
		root, err := winreg.OpenKey(winreg.LOCAL_MACHINE, mediaClassKey, winreg.ENUMERATE_SUB_KEYS)
		if err != nil {
			return nil
		}
		subNames, _ = root.ReadSubKeyNames(-1)
		_ = root.Close()
		sort.Strings(subNames)
	}

	for _, sub := range subNames {
		if len(sub) != 4 || sub[0] < '0' || sub[0] > '9' {
			continue
		}
		sk, err := winreg.OpenKey(winreg.LOCAL_MACHINE, mediaClassKey+`\`+sub, winreg.QUERY_VALUE)
		if err != nil {
			continue
		}
		desc, _, _ := sk.GetStringValue("DriverDesc")
		prov, _, _ := sk.GetStringValue("ProviderName")
		ver, _, _ := sk.GetStringValue("DriverVersion")
		_ = sk.Close()
		desc = strings.TrimSpace(desc)
		if desc == "" {
			continue
		}
		low := strings.ToLower(desc)
		if strings.Contains(low, "streaming") || strings.Contains(low, "virtual audio") || strings.Contains(low, "webcam") || strings.Contains(low, "camera") {
			continue
		}
		if seen[low] {
			continue
		}
		seen[low] = true
		out = append(out, AudioDeviceInfo{
			Name:          desc,
			Vendor:        strings.TrimSpace(prov),
			DriverVersion: strings.TrimSpace(ver),
		})
	}
	return out
}

func probeBatteryWindows() BatteryInfo {
	var st systemPowerStatus
	if procHWGetSystemPowerStatus.Find() != nil {
		return BatteryInfo{ACOnline: true}
	}
	r, _, _ := procHWGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&st)))
	if r == 0 {
		return BatteryInfo{ACOnline: true}
	}
	present := (st.BatteryFlag & 128) == 0 && st.BatteryFlag != 255
	pct := 0
	if st.BatteryLifePercent <= 100 {
		pct = int(st.BatteryLifePercent)
	}
	rem := 0
	if st.BatteryLifeTime != 0xFFFFFFFF && st.BatteryLifeTime < 86400*7 {
		rem = int(st.BatteryLifeTime)
	}
	return BatteryInfo{
		Present:      present,
		ACOnline:     st.ACLineStatus == 1,
		Percent:      pct,
		Charging:     (st.BatteryFlag & 8) != 0,
		RemainingSec: rem,
	}
}

func parseCString(raw []byte) string {
	for i, b := range raw {
		if b == 0 {
			return strings.TrimSpace(string(raw[:i]))
		}
	}
	return strings.TrimSpace(string(raw))
}

func readCStringAt(buf []byte, off int) string {
	if off <= 0 || off >= len(buf) {
		return ""
	}
	return parseCString(buf[off:])
}
