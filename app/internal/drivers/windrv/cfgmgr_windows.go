//go:build windows

package windrv

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"agent_deck/internal/drivers/hwids"
	"golang.org/x/sys/windows"
)

var (
	cfgmgr32DLL                    = windows.NewLazySystemDLL("cfgmgr32.dll")
	procCMGetDeviceIDListSizeW     = cfgmgr32DLL.NewProc("CM_Get_Device_ID_List_SizeW")
	procCMGetDeviceIDListW         = cfgmgr32DLL.NewProc("CM_Get_Device_ID_ListW")
	procCMLocateDevNodeW           = cfgmgr32DLL.NewProc("CM_Locate_DevNodeW")
	procCMGetDevNodeStatus         = cfgmgr32DLL.NewProc("CM_Get_DevNode_Status")
	procCMGetDevNodePropertyW      = cfgmgr32DLL.NewProc("CM_Get_DevNode_PropertyW")
	procCMReenumerateDevNode       = cfgmgr32DLL.NewProc("CM_Reenumerate_DevNode")
)

const (
	crSuccess               = 0x00000000
	crBufferSmall           = 0x0000001A
	crNoSuchDevNode         = 0x0000000D
	cmLocateDevNodeNormal   = 0x00000000
	cmLocateDevNodePhantom  = 0x00000001
	cmReenumerateSync       = 0x00000001
	devPropTypeStringList   = 0x00002012
)

var (
	// DEVPKEY_Device_* {a45c254e-df1c-4efd-8020-67d146a850e0}
	guidDevPKeyDevice = windows.GUID{Data1: 0xA45C254E, Data2: 0xDF1C, Data3: 0x4EFD, Data4: [8]byte{0x80, 0x20, 0x67, 0xD1, 0x46, 0xA8, 0x50, 0xE0}}
	// DEVPKEY_Device_Driver* {a8b865dd-2e3d-4094-ad97-e593a70c75d6}
	guidDevPKeyDriver = windows.GUID{Data1: 0xA8B865DD, Data2: 0x2E3D, Data3: 0x4094, Data4: [8]byte{0xAD, 0x97, 0xE5, 0x93, 0xA7, 0x0C, 0x75, 0xD6}}

	keyDevDesc          = devPropKey{FmtID: guidDevPKeyDevice, PID: 2}
	keyDevHardwareIDs   = devPropKey{FmtID: guidDevPKeyDevice, PID: 3}
	keyDevCompatibleIDs = devPropKey{FmtID: guidDevPKeyDevice, PID: 4}
	keyDevClass         = devPropKey{FmtID: guidDevPKeyDevice, PID: 9}
	keyDevClassGUID     = devPropKey{FmtID: guidDevPKeyDevice, PID: 10}
	keyDevManufacturer  = devPropKey{FmtID: guidDevPKeyDevice, PID: 13}
	keyDevFriendlyName  = devPropKey{FmtID: guidDevPKeyDevice, PID: 14}

	keyDevDriverDate         = devPropKey{FmtID: guidDevPKeyDriver, PID: 2}
	keyDevDriverVersion      = devPropKey{FmtID: guidDevPKeyDriver, PID: 3}
	keyDevDriverProvider     = devPropKey{FmtID: guidDevPKeyDriver, PID: 9}
	keyDevDriverInfPath      = devPropKey{FmtID: guidDevPKeyDriver, PID: 5}
	keyDevDriverExtendedInfs = devPropKey{FmtID: guidDevPKeyDriver, PID: 20} // 现代 DCH 扩展驱动关键属性！
)

// EnumPnPDevices 零子进程通过 cfgmgr32.dll 枚举全部在线及幽灵 PnP 设备，包含主 INF 与 DCH ExtendedInfs。
func EnumPnPDevices(ctx context.Context) ([]DeviceInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ids, err := getAllDeviceInstanceIDs()
	if err != nil {
		return nil, err
	}
	devices := make([]DeviceInfo, 0, len(ids))
	for _, id := range ids {
		if ctx.Err() != nil {
			return devices, ctx.Err()
		}
		u16, uerr := windows.UTF16PtrFromString(id)
		if uerr != nil {
			continue
		}
		var devInst uint32
		cr, _, _ := procCMLocateDevNodeW.Call(
			uintptr(unsafe.Pointer(&devInst)),
			uintptr(unsafe.Pointer(u16)),
			cmLocateDevNodePhantom,
		)
		if cr != crSuccess {
			continue
		}

		var statusFlags, problemCode uint32
		stCR, _, _ := procCMGetDevNodeStatus.Call(
			uintptr(unsafe.Pointer(&statusFlags)),
			uintptr(unsafe.Pointer(&problemCode)),
			uintptr(devInst),
			0,
		)
		present := (stCR == crSuccess)
		if !present {
			problemCode = 0
		}

		dev := DeviceInfo{
			InstanceID:    id,
			FriendlyName:  cmPropString(devInst, &keyDevFriendlyName),
			Description:   cmPropString(devInst, &keyDevDesc),
			Class:         cmPropString(devInst, &keyDevClass),
			Manufacturer:  cmPropString(devInst, &keyDevManufacturer),
			Provider:      cmPropString(devInst, &keyDevDriverProvider),
			DriverInf:     strings.ToLower(strings.TrimSpace(cmPropString(devInst, &keyDevDriverInfPath))),
			ExtendedInfs:  normalizeInfList(cmPropStringList(devInst, &keyDevDriverExtendedInfs)),
			DriverVersion: cmPropString(devInst, &keyDevDriverVersion),
			DriverDate:    cmPropFileTime(devInst, &keyDevDriverDate),
			HardwareIDs:   cmPropStringList(devInst, &keyDevHardwareIDs),
			CompatibleIDs: cmPropStringList(devInst, &keyDevCompatibleIDs),
			Present:       present,
			StatusFlags:   statusFlags,
			ProblemCode:   problemCode,
		}
		if g, ok := cmPropGUID(devInst, &keyDevClassGUID); ok && !isZeroGUID(g) {
			dev.ClassGUID = g.String()
		}
		dev.Category, dev.Virtual = CategorizeDeviceClass(dev.Class, dev.InstanceID)

		if m, ok := hwids.LookupFirstHardwareID(dev.HardwareIDs); ok {
			mCopy := m
			dev.HWMatch = &mCopy
			if dev.Manufacturer == "" && m.VendorName != "" {
				dev.Manufacturer = m.VendorName
			}
		}
		if strings.Contains(strings.ToLower(dev.Provider+" "+dev.Manufacturer), "nvidia") && dev.Category == "gpu" {
			if dv, ok := ParseDriverVersion(dev.DriverVersion); ok {
				dev.FriendlyVer = dv.NvidiaFriendlyVersion()
			}
		}
		devices = append(devices, dev)
	}
	return devices, nil
}

// ScanSnapshot 执行完整只读硬件与 DriverStore 全景盘点、设备关联、签名标注与严格偏序旧包分类。
func ScanSnapshot(ctx context.Context, protectedKeys map[string]bool) (Snapshot, error) {
	start := time.Now()
	snap := Snapshot{
		LayoutVerified: false,
		ScannedAt:      time.Now(),
	}

	devices, devErr := EnumPnPDevices(ctx)
	if devErr != nil {
		snap.Warnings = append(snap.Warnings, devErr.Error())
	}
	pkgs, layoutOK, layoutErr, pkgErr := EnumDriverStorePackages(ctx)
	if pkgErr != nil {
		snap.Warnings = append(snap.Warnings, pkgErr.Error())
	}
	// 仅当设备绑定关系枚举完整、DriverStore 枚举无错且 ABI 双读自检全部通过时，才允许删除操作（Fail-Closed）
	snap.LayoutVerified = layoutOK && devErr == nil && pkgErr == nil
	switch {
	case devErr != nil:
		snap.LayoutError = fmt.Sprintf("PnP device enumeration incomplete (read-only safe mode): %v", devErr)
	case pkgErr != nil:
		snap.LayoutError = fmt.Sprintf("DriverStore enumeration incomplete (read-only safe mode): %v", pkgErr)
	default:
		snap.LayoutError = layoutErr
	}

	// 建立 oemNN.inf -> 设备列表关联（同时收录主 DriverInf 与全部 DCH DriverExtendedInfs！）
	infDevices := make(map[string][]DeviceRef, len(pkgs))
	pkgByPub := make(map[string]*DriverPackage, len(pkgs))
	for i := range pkgs {
		pkgByPub[strings.ToLower(strings.TrimSpace(pkgs[i].PublishedName))] = &pkgs[i]
	}

	for i := range devices {
		d := &devices[i]
		if !d.Present {
			snap.GhostDeviceCount++
		} else if d.ProblemCode != 0 {
			snap.ProblemDeviceCount++
		}
		if d.DriverInf != "" {
			key := strings.ToLower(filepath.Base(d.DriverInf))
			if pkg, ok := pkgByPub[key]; ok {
				d.SignerLabel = pkg.SignerLabel
				d.SignerName = pkg.SignerName
			}
			infDevices[key] = append(infDevices[key], DeviceRef{
				InstanceID:  d.InstanceID,
				Name:        d.DisplayName(),
				Present:     d.Present,
				ProblemCode: d.ProblemCode,
			})
		}
		for _, extInf := range d.ExtendedInfs {
			key := strings.ToLower(filepath.Base(extInf))
			if key == "" {
				continue
			}
			infDevices[key] = append(infDevices[key], DeviceRef{
				InstanceID:  d.InstanceID,
				Name:        d.DisplayName(),
				Present:     d.Present,
				ProblemCode: d.ProblemCode,
				IsExtension: true,
			})
		}
	}

	for i := range pkgs {
		key := strings.ToLower(strings.TrimSpace(pkgs[i].PublishedName))
		if refs := infDevices[key]; len(refs) > 0 {
			pkgs[i].Devices = refs
		}
	}

	ClassifyPackages(pkgs, protectedKeys)

	for _, p := range pkgs {
		snap.TotalPackagesBytes += p.SizeBytes
		if p.Status == StatusOldSuperseded || p.Status == StatusOldDuplicate {
			snap.OldPackagesCount++
			snap.OldPackagesBytes += p.SizeBytes
		}
		if strings.EqualFold(p.SignerLabel, "Unsigned") {
			snap.UnsignedPackageCount++
		}
	}

	sort.Slice(pkgs, func(i, j int) bool {
		if pkgs[i].SizeBytes != pkgs[j].SizeBytes {
			return pkgs[i].SizeBytes > pkgs[j].SizeBytes
		}
		return pkgs[i].PublishedName < pkgs[j].PublishedName
	})
	sort.Slice(devices, func(i, j int) bool {
		if (devices[i].ProblemCode != 0) != (devices[j].ProblemCode != 0) {
			return devices[i].ProblemCode != 0
		}
		if devices[i].Virtual != devices[j].Virtual {
			return !devices[i].Virtual
		}
		if devices[i].Present != devices[j].Present {
			return devices[i].Present
		}
		return strings.ToLower(devices[i].DisplayName()) < strings.ToLower(devices[j].DisplayName())
	})

	snap.Devices = devices
	snap.Packages = pkgs
	snap.ElapsedMs = time.Since(start).Milliseconds()
	return snap, nil
}

// enableLoadDriverPrivilege 为当前进程令牌启用 SeLoadDriverPrivilege（CM_Reenumerate_DevNode 官方要求）。
func enableLoadDriverPrivilege() error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()

	var luid windows.LUID
	namePtr, err := windows.UTF16PtrFromString("SeLoadDriverPrivilege")
	if err != nil {
		return err
	}
	if err := windows.LookupPrivilegeValue(nil, namePtr, &luid); err != nil {
		return err
	}
	tp := windows.Tokenprivileges{
		PrivilegeCount: 1,
		Privileges: [1]windows.LUIDAndAttributes{
			{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED},
		},
	}
	if err := windows.AdjustTokenPrivileges(token, false, &tp, uint32(unsafe.Sizeof(tp)), nil, nil); err != nil {
		return err
	}
	return nil
}

// ReenumerateHardware 触发 Windows 即插即用总线重新扫描硬件改动（等价于设备管理器「扫描检测硬件改动」）。
func ReenumerateHardware() error {
	_ = enableLoadDriverPrivilege()
	var rootInst uint32
	cr, _, _ := procCMLocateDevNodeW.Call(uintptr(unsafe.Pointer(&rootInst)), 0, cmLocateDevNodeNormal)
	if cr != crSuccess {
		return fmt.Errorf("CM_Locate_DevNodeW root failed: 0x%X", cr)
	}
	cr2, _, _ := procCMReenumerateDevNode.Call(uintptr(rootInst), cmReenumerateSync)
	if cr2 != crSuccess {
		return fmt.Errorf("CM_Reenumerate_DevNode failed: 0x%X (requires administrator / SeLoadDriverPrivilege)", cr2)
	}
	return nil
}

// OpenNativeDeviceProperties 打开 Windows 原生设备管理器属性弹窗（含系统原生驱动程序/回滚页签）。
func OpenNativeDeviceProperties(instanceID string) error {
	id := strings.TrimSpace(instanceID)
	if id == "" {
		return fmt.Errorf("empty device instance ID")
	}
	sysDir, err := windows.GetSystemDirectory()
	if err != nil {
		sysDir = `C:\Windows\System32`
	}
	rundll := filepath.Join(sysDir, "rundll32.exe")
	cmd := exec.Command(rundll, "devmgr.dll,DeviceProperties_RunDLL", "/MachineName", "", "/DeviceID", id)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}

func getAllDeviceInstanceIDs() ([]string, error) {
	for attempt := 0; attempt < 4; attempt++ {
		var needed uint32
		cr, _, _ := procCMGetDeviceIDListSizeW.Call(uintptr(unsafe.Pointer(&needed)), 0, 0)
		if cr != crSuccess {
			return nil, fmt.Errorf("CM_Get_Device_ID_List_SizeW failed: 0x%X", cr)
		}
		if needed == 0 {
			return nil, nil
		}
		buf := make([]uint16, needed+2)
		cr2, _, _ := procCMGetDeviceIDListW.Call(0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0)
		if cr2 == crBufferSmall {
			continue
		}
		if cr2 != crSuccess {
			return nil, fmt.Errorf("CM_Get_Device_ID_ListW failed: 0x%X", cr2)
		}
		return splitMultiSZ(buf), nil
	}
	return nil, fmt.Errorf("CM_Get_Device_ID_ListW buffer resize exhausted")
}

func splitMultiSZ(buf []uint16) []string {
	var out []string
	start := 0
	for i := 0; i < len(buf); i++ {
		if buf[i] == 0 {
			if i == start {
				break
			}
			if s := strings.TrimSpace(windows.UTF16ToString(buf[start:i])); s != "" {
				out = append(out, s)
			}
			start = i + 1
		}
	}
	return out
}

func cmPropRaw(devInst uint32, key *devPropKey) (uint32, []byte, bool) {
	var propType uint32
	var reqSize uint32
	buf := make([]byte, 512)
	reqSize = uint32(len(buf))
	cr, _, _ := procCMGetDevNodePropertyW.Call(
		uintptr(devInst),
		uintptr(unsafe.Pointer(key)),
		uintptr(unsafe.Pointer(&propType)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&reqSize)),
		0,
	)
	if cr == crSuccess {
		if int(reqSize) <= len(buf) {
			return propType, buf[:reqSize], true
		}
		return propType, buf, true
	}
	if cr != crBufferSmall || reqSize == 0 || reqSize > 1<<20 {
		return 0, nil, false
	}
	buf = make([]byte, reqSize)
	cr2, _, _ := procCMGetDevNodePropertyW.Call(
		uintptr(devInst),
		uintptr(unsafe.Pointer(key)),
		uintptr(unsafe.Pointer(&propType)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&reqSize)),
		0,
	)
	if cr2 != crSuccess {
		return 0, nil, false
	}
	if int(reqSize) <= len(buf) {
		return propType, buf[:reqSize], true
	}
	return propType, buf, true
}

func cmPropString(devInst uint32, key *devPropKey) string {
	pt, raw, ok := cmPropRaw(devInst, key)
	if !ok || pt != devPropTypeString || len(raw) < 2 {
		return ""
	}
	u16 := unsafe.Slice((*uint16)(unsafe.Pointer(&raw[0])), len(raw)/2)
	return strings.TrimSpace(windows.UTF16ToString(u16))
}

func cmPropStringList(devInst uint32, key *devPropKey) []string {
	pt, raw, ok := cmPropRaw(devInst, key)
	if !ok || len(raw) < 2 {
		return nil
	}
	u16 := unsafe.Slice((*uint16)(unsafe.Pointer(&raw[0])), len(raw)/2)
	if pt == devPropTypeString {
		if s := strings.TrimSpace(windows.UTF16ToString(u16)); s != "" {
			return []string{s}
		}
		return nil
	}
	if pt != devPropTypeStringList {
		return nil
	}
	return splitMultiSZ(u16)
}

func cmPropGUID(devInst uint32, key *devPropKey) (windows.GUID, bool) {
	pt, raw, ok := cmPropRaw(devInst, key)
	if !ok || pt != devPropTypeGUID || len(raw) < int(unsafe.Sizeof(windows.GUID{})) {
		return windows.GUID{}, false
	}
	return *(*windows.GUID)(unsafe.Pointer(&raw[0])), true
}

func cmPropFileTime(devInst uint32, key *devPropKey) time.Time {
	pt, raw, ok := cmPropRaw(devInst, key)
	if !ok || pt != devPropTypeFileTime || len(raw) < 8 {
		return time.Time{}
	}
	low := *(*uint32)(unsafe.Pointer(&raw[0]))
	high := *(*uint32)(unsafe.Pointer(&raw[4]))
	if low == 0 && high == 0 {
		return time.Time{}
	}
	return filetimeToTime(low, high)
}

func normalizeInfList(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(items))
	for _, it := range items {
		// ExtendedInfs 可能形如 "oem12.inf:SectionName,..."，仅取冒号前的 INF 名称
		if idx := strings.IndexByte(it, ':'); idx > 0 {
			it = it[:idx]
		}
		clean := strings.ToLower(strings.TrimSpace(filepath.Base(it)))
		if clean != "" && !seen[clean] {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	return out
}
