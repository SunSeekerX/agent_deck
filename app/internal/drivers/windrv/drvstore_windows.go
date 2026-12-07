//go:build windows

package windrv

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	loadLibrarySearchSystem32 = 0x00000800

	driverStoreEnumOemOnly = 0x00000002

	driverStoreObjectDriverDatabase = 1
	driverStoreObjectDriverPackage  = 2
	driverStoreObjectSetupClass     = 6

	driverPackageOpenVersionOnly = 0x00000001
	driverPackageForceBootCrit   = 0x00000004
	driverPackageForceNotBoot    = 0x00000008

	devPropTypeBoolean  = 0x00000011
	devPropTypeUint32   = 0x00000007
	devPropTypeUint64   = 0x00000009
	devPropTypeGUID     = 0x0000000D
	devPropTypeFileTime = 0x00000010
	devPropTypeString   = 0x00000012
)

type devPropKey struct {
	FmtID windows.GUID
	PID   uint32
}

var (
	// {8163eb01-142c-4f7a-94e1-a274cc47dbba}
	guidDrvPkgProp = windows.GUID{Data1: 0x8163EB01, Data2: 0x142C, Data3: 0x4F7A, Data4: [8]byte{0x94, 0xE1, 0xA2, 0x74, 0xCC, 0x47, 0xDB, 0xBA}}
	// {6a3433f4-5626-40e8-a9b9-dbd9ecd2884b}
	guidSetupClassProp = windows.GUID{Data1: 0x6A3433F4, Data2: 0x5626, Data3: 0x40E8, Data4: [8]byte{0xA9, 0xB9, 0xDB, 0xD9, 0xEC, 0xD2, 0x88, 0x4B}}

	keyPkgSignerName   = devPropKey{FmtID: guidDrvPkgProp, PID: 7}
	keyPkgSignerScore  = devPropKey{FmtID: guidDrvPkgProp, PID: 8}
	keyPkgProviderName = devPropKey{FmtID: guidDrvPkgProp, PID: 12}
	keyPkgClassGUID    = devPropKey{FmtID: guidDrvPkgProp, PID: 13}
	keyPkgDriverDate   = devPropKey{FmtID: guidDrvPkgProp, PID: 14}
	keyPkgDriverVer    = devPropKey{FmtID: guidDrvPkgProp, PID: 15}
	keyPkgExtensionID  = devPropKey{FmtID: guidDrvPkgProp, PID: 20}
	keyPkgImportDate   = devPropKey{FmtID: guidDrvPkgProp, PID: 26}
	keyClassBootCrit   = devPropKey{FmtID: guidSetupClassProp, PID: 3}
)

// driverPackageInfo 严格匹配 drvstore.dll 696 字节结构布局。
type driverPackageInfo struct {
	Architecture     uint16
	LocaleName       [85]uint16
	PublishedInfName [260]uint16
	Flags            uint32
}

// driverPackageVersionInfo 严格匹配 drvstore.dll 1776 字节结构布局。
type driverPackageVersionInfo struct {
	Size         uint32
	Architecture uint16
	LocaleName   [85]uint16
	ProviderName [260]uint16
	DateLow      uint32
	DateHigh     uint32
	Version      uint64
	ClassGUID    windows.GUID
	ClassName    [260]uint16
	ClassVersion uint32
	CatalogFile  [260]uint16
	Flags        uint32
}

type drvStoreAPI struct {
	handle         windows.Handle
	openW          uintptr
	close          uintptr
	enumW          uintptr
	getObjPropW    uintptr
	pkgOpenW       uintptr
	pkgGetVerInfoW uintptr
	pkgClose       uintptr
	err            error
}

var (
	drvStoreOnce sync.Once
	drvStore     drvStoreAPI
)

func loadDrvStoreAPI() (*drvStoreAPI, error) {
	drvStoreOnce.Do(func() {
		// 强制从 System32 加载，杜绝提权或当前目录 DLL 劫持
		h, err := windows.LoadLibraryEx("drvstore.dll", 0, loadLibrarySearchSystem32)
		if err != nil {
			drvStore.err = fmt.Errorf("load System32\\drvstore.dll: %w", err)
			return
		}
		resolve := func(name string) (uintptr, error) {
			p, perr := windows.GetProcAddress(h, name)
			if perr != nil {
				return 0, fmt.Errorf("drvstore.dll!%s not found: %w", name, perr)
			}
			return p, nil
		}
		drvStore.handle = h
		var rerr error
		if drvStore.openW, rerr = resolve("DriverStoreOpenW"); rerr != nil {
			drvStore.err = rerr
			return
		}
		if drvStore.close, rerr = resolve("DriverStoreClose"); rerr != nil {
			drvStore.err = rerr
			return
		}
		if drvStore.enumW, rerr = resolve("DriverStoreEnumW"); rerr != nil {
			drvStore.err = rerr
			return
		}
		if drvStore.getObjPropW, rerr = resolve("DriverStoreGetObjectPropertyW"); rerr != nil {
			drvStore.err = rerr
			return
		}
		drvStore.pkgOpenW, _ = resolve("DriverPackageOpenW")
		drvStore.pkgGetVerInfoW, _ = resolve("DriverPackageGetVersionInfoW")
		drvStore.pkgClose, _ = resolve("DriverPackageClose")
	})
	if drvStore.err != nil {
		return nil, drvStore.err
	}
	return &drvStore, nil
}

type enumItem struct {
	storeInfPath  string
	publishedName string
	arch          uint16
}

type enumCollector struct {
	ctx   context.Context
	items []enumItem
}

var (
	enumMu     sync.Mutex
	activeEnum *enumCollector
	enumCBOnce sync.Once
	enumCBPtr  uintptr
)

func getDrvStoreEnumCB() uintptr {
	enumCBOnce.Do(func() {
		enumCBPtr = syscall.NewCallback(func(_ uintptr, infPathPtr *uint16, info *driverPackageInfo, _ uintptr) uintptr {
			if activeEnum == nil {
				return 0
			}
			if activeEnum.ctx != nil && activeEnum.ctx.Err() != nil {
				return 0
			}
			infPath := windows.UTF16PtrToString(infPathPtr)
			var pub string
			var arch uint16
			if info != nil {
				pub = windows.UTF16ToString(info.PublishedInfName[:])
				arch = info.Architecture
			}
			if strings.TrimSpace(pub) != "" && strings.TrimSpace(infPath) != "" {
				activeEnum.items = append(activeEnum.items, enumItem{
					storeInfPath:  infPath,
					publishedName: strings.ToLower(strings.TrimSpace(pub)),
					arch:          arch,
				})
			}
			return 1
		})
	})
	return enumCBPtr
}

// EnumDriverStorePackages 零子进程通过 drvstore.dll 枚举全部第三方 oem*.inf 驱动包，
// 并执行 ClassGuid 双读布局自检防止未文档化结构漂移。
func EnumDriverStorePackages(ctx context.Context) (pkgs []DriverPackage, layoutVerified bool, layoutErr string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	api, err := loadDrvStoreAPI()
	if err != nil {
		return nil, false, err.Error(), err
	}

	hStore, _, callErr := syscall.SyscallN(api.openW, 0, 0, 0, 0)
	if hStore == 0 {
		return nil, false, fmt.Sprintf("DriverStoreOpenW failed: %v", callErr), fmt.Errorf("DriverStoreOpenW failed: %w", callErr)
	}
	defer syscall.SyscallN(api.close, hStore)

	enumMu.Lock()
	collector := &enumCollector{ctx: ctx, items: make([]enumItem, 0, 128)}
	activeEnum = collector
	r, _, enumErr := syscall.SyscallN(api.enumW, hStore, driverStoreEnumOemOnly, getDrvStoreEnumCB(), 0)
	items := collector.items
	activeEnum = nil
	enumMu.Unlock()

	if r == 0 && len(items) == 0 && enumErr != 0 {
		return nil, false, enumErr.Error(), fmt.Errorf("DriverStoreEnumW failed: %w", enumErr)
	}

	pkgs = make([]DriverPackage, 0, len(items))
	classBootCache := map[string]bool{}
	layoutVerified = false
	verifiedCount := 0
	mismatchErr := ""

	for _, it := range items {
		if ctx.Err() != nil {
			return pkgs, false, ctx.Err().Error(), ctx.Err()
		}
		storeFolder := filepath.Dir(it.storeInfPath)
		origInf := filepath.Base(it.storeInfPath)
		pkg := DriverPackage{
			PublishedName: it.publishedName,
			OriginalName:  origInf,
			StoreInfPath:  it.storeInfPath,
			StoreFolder:   storeFolder,
			SizeExact:     true,
		}

		// 1. 通过 DriverStoreGetObjectPropertyW 读取核心元数据
		if s, ok := getStorePropString(api, hStore, driverStoreObjectDriverPackage, it.storeInfPath, &keyPkgProviderName); ok {
			pkg.Provider = s
		}
		if s, ok := getStorePropString(api, hStore, driverStoreObjectDriverPackage, it.storeInfPath, &keyPkgSignerName); ok {
			pkg.SignerName = s
		}
		if sc, ok := getStorePropUint32(api, hStore, driverStoreObjectDriverPackage, it.storeInfPath, &keyPkgSignerScore); ok {
			pkg.SignerScore = sc
		}
		if v64, ok := getStorePropUint64(api, hStore, driverStoreObjectDriverPackage, it.storeInfPath, &keyPkgDriverVer); ok {
			pkg.Version = VersionFromUint64(v64)
		}
		if ft, ok := getStorePropFileTime(api, hStore, driverStoreObjectDriverPackage, it.storeInfPath, &keyPkgDriverDate); ok {
			pkg.Date = ft
		}
		if ft, ok := getStorePropFileTime(api, hStore, driverStoreObjectDriverPackage, it.storeInfPath, &keyPkgImportDate); ok {
			pkg.ImportDate = ft
		}
		if g, ok := getStorePropGUID(api, hStore, driverStoreObjectDriverPackage, it.storeInfPath, &keyPkgExtensionID); ok && !isZeroGUID(g) {
			pkg.ExtensionID = g.String()
		}

		var propClassGUID windows.GUID
		hasPropGUID := false
		if g, ok := getStorePropGUID(api, hStore, driverStoreObjectDriverPackage, it.storeInfPath, &keyPkgClassGUID); ok && !isZeroGUID(g) {
			propClassGUID = g
			hasPropGUID = true
			pkg.ClassGUID = g.String()
		}

		// 2. 通过 DriverPackageGetVersionInfoW 读取 ClassName、BootCritical 强制标志并做 ClassGuid 布局双读熔断自检
		forceBoot := 0 // 0=未指定, 1=强制BootCritical, -1=强制非BootCritical
		if api.pkgOpenW != 0 && api.pkgGetVerInfoW != 0 && api.pkgClose != 0 {
			if infU16, uerr := windows.UTF16PtrFromString(it.storeInfPath); uerr == nil {
				hPkg, _, _ := syscall.SyscallN(api.pkgOpenW, uintptr(unsafe.Pointer(infU16)), uintptr(it.arch), 0, driverPackageOpenVersionOnly, 0)
				if hPkg != 0 {
					var vinfo driverPackageVersionInfo
					vinfo.Size = uint32(unsafe.Sizeof(vinfo))
					okVer, _, _ := syscall.SyscallN(api.pkgGetVerInfoW, hPkg, uintptr(unsafe.Pointer(&vinfo)))
					syscall.SyscallN(api.pkgClose, hPkg)
					if okVer != 0 {
						if pkg.Provider == "" {
							pkg.Provider = strings.TrimSpace(windows.UTF16ToString(vinfo.ProviderName[:]))
						}
						if cn := strings.TrimSpace(windows.UTF16ToString(vinfo.ClassName[:])); cn != "" {
							pkg.Class = cn
						}
						if pkg.Version.IsZero() && vinfo.Version != 0 {
							pkg.Version = VersionFromUint64(vinfo.Version)
						}
						if pkg.Date.IsZero() && (vinfo.DateLow != 0 || vinfo.DateHigh != 0) {
							pkg.Date = filetimeToTime(vinfo.DateLow, vinfo.DateHigh)
						}
						if !isZeroGUID(vinfo.ClassGUID) {
							if pkg.ClassGUID == "" {
								pkg.ClassGUID = vinfo.ClassGUID.String()
							}
							if hasPropGUID {
								if propClassGUID != vinfo.ClassGUID {
									if mismatchErr == "" {
										mismatchErr = fmt.Sprintf("drvstore struct layout mismatch: prop ClassGUID %s != VersionInfo ClassGUID %s",
											propClassGUID.String(), vinfo.ClassGUID.String())
									}
								} else {
									verifiedCount++
								}
							}
						}
						if vinfo.Flags&driverPackageForceBootCrit != 0 {
							forceBoot = 1
						} else if vinfo.Flags&driverPackageForceNotBoot != 0 {
							forceBoot = -1
						}
					}
				}
			}
		}

		// 3. BootCritical 两阶段判定：包级强制标志优先，其次查 SetupClass 属性
		switch forceBoot {
		case 1:
			pkg.BootCritical = true
		case -1:
			pkg.BootCritical = false
		default:
			if pkg.ClassGUID != "" {
				keyGUID := strings.ToLower(pkg.ClassGUID)
				if bc, cached := classBootCache[keyGUID]; cached {
					pkg.BootCritical = bc
				} else {
					bcVal, _ := getStorePropBool(api, hStore, driverStoreObjectSetupClass, pkg.ClassGUID, &keyClassBootCrit)
					classBootCache[keyGUID] = bcVal
					pkg.BootCritical = bcVal
				}
			}
		}

		if pkg.Class == "" {
			pkg.Class = "Other"
		}
		pkg.SignerLabel = SignerScoreToLabel(pkg.SignerScore, pkg.SignerName)
		pkg.SizeBytes, pkg.SizeExact = calcFolderSizeTolerant(storeFolder)
		pkgs = append(pkgs, pkg)
	}

	switch {
	case mismatchErr != "":
		layoutVerified = false
		layoutErr = mismatchErr
	case len(pkgs) == 0:
		layoutVerified = true
	case verifiedCount > 0:
		layoutVerified = true
	default:
		layoutVerified = false
		layoutErr = "drvstore ABI layout verification could not confirm ClassGUID double-read on any package"
	}

	return pkgs, layoutVerified, layoutErr, nil
}

// EnumPackageFiles 列出 DriverStore 中指定驱动包文件夹内的相对文件列表（供详情抽屉展示）。
func EnumPackageFiles(storeFolder string) ([]string, error) {
	if strings.TrimSpace(storeFolder) == "" {
		return nil, nil
	}
	var files []string
	err := filepath.WalkDir(storeFolder, func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if rel, rerr := filepath.Rel(storeFolder, p); rerr == nil {
			files = append(files, filepath.ToSlash(rel))
		}
		if len(files) >= 500 {
			return filepath.SkipAll
		}
		return nil
	})
	return files, err
}

func calcFolderSizeTolerant(root string) (int64, bool) {
	var total int64
	exact := true
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			exact = false
			return nil
		}
		if d.IsDir() {
			return nil
		}
		fi, ierr := d.Info()
		if ierr != nil {
			exact = false
			return nil
		}
		total += fi.Size()
		return nil
	})
	return total, exact
}

func getStorePropRaw(api *drvStoreAPI, hStore uintptr, objType uint32, objName string, key *devPropKey) (uint32, []byte, bool) {
	namePtr, err := windows.UTF16PtrFromString(objName)
	if err != nil {
		return 0, nil, false
	}
	var propType uint32
	var reqSize uint32
	buf := make([]byte, 512)
	r, _, _ := syscall.SyscallN(
		api.getObjPropW,
		hStore,
		uintptr(objType),
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(key)),
		uintptr(unsafe.Pointer(&propType)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(unsafe.Pointer(&reqSize)),
		0,
	)
	if r != 0 {
		if int(reqSize) <= len(buf) {
			return propType, buf[:reqSize], true
		}
		return propType, buf, true
	}
	if reqSize == 0 || reqSize > 1<<20 {
		return 0, nil, false
	}
	buf = make([]byte, reqSize)
	r2, _, _ := syscall.SyscallN(
		api.getObjPropW,
		hStore,
		uintptr(objType),
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(key)),
		uintptr(unsafe.Pointer(&propType)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(unsafe.Pointer(&reqSize)),
		0,
	)
	if r2 == 0 {
		return 0, nil, false
	}
	if int(reqSize) <= len(buf) {
		return propType, buf[:reqSize], true
	}
	return propType, buf, true
}

func getStorePropString(api *drvStoreAPI, hStore uintptr, objType uint32, objName string, key *devPropKey) (string, bool) {
	pt, raw, ok := getStorePropRaw(api, hStore, objType, objName, key)
	if !ok || pt != devPropTypeString || len(raw) < 2 {
		return "", false
	}
	u16 := unsafe.Slice((*uint16)(unsafe.Pointer(&raw[0])), len(raw)/2)
	return strings.TrimSpace(windows.UTF16ToString(u16)), true
}

func getStorePropUint32(api *drvStoreAPI, hStore uintptr, objType uint32, objName string, key *devPropKey) (uint32, bool) {
	pt, raw, ok := getStorePropRaw(api, hStore, objType, objName, key)
	if !ok || pt != devPropTypeUint32 || len(raw) < 4 {
		return 0, false
	}
	return *(*uint32)(unsafe.Pointer(&raw[0])), true
}

func getStorePropUint64(api *drvStoreAPI, hStore uintptr, objType uint32, objName string, key *devPropKey) (uint64, bool) {
	pt, raw, ok := getStorePropRaw(api, hStore, objType, objName, key)
	if !ok || pt != devPropTypeUint64 || len(raw) < 8 {
		return 0, false
	}
	return *(*uint64)(unsafe.Pointer(&raw[0])), true
}

func getStorePropBool(api *drvStoreAPI, hStore uintptr, objType uint32, objName string, key *devPropKey) (bool, bool) {
	pt, raw, ok := getStorePropRaw(api, hStore, objType, objName, key)
	if !ok || pt != devPropTypeBoolean || len(raw) < 1 {
		return false, false
	}
	return raw[0] != 0, true
}

func getStorePropGUID(api *drvStoreAPI, hStore uintptr, objType uint32, objName string, key *devPropKey) (windows.GUID, bool) {
	pt, raw, ok := getStorePropRaw(api, hStore, objType, objName, key)
	if !ok || pt != devPropTypeGUID || len(raw) < int(unsafe.Sizeof(windows.GUID{})) {
		return windows.GUID{}, false
	}
	return *(*windows.GUID)(unsafe.Pointer(&raw[0])), true
}

func getStorePropFileTime(api *drvStoreAPI, hStore uintptr, objType uint32, objName string, key *devPropKey) (time.Time, bool) {
	pt, raw, ok := getStorePropRaw(api, hStore, objType, objName, key)
	if !ok || pt != devPropTypeFileTime || len(raw) < 8 {
		return time.Time{}, false
	}
	low := *(*uint32)(unsafe.Pointer(&raw[0]))
	high := *(*uint32)(unsafe.Pointer(&raw[4]))
	if low == 0 && high == 0 {
		return time.Time{}, false
	}
	return filetimeToTime(low, high), true
}

func filetimeToTime(low, high uint32) time.Time {
	ft := windows.Filetime{LowDateTime: low, HighDateTime: high}
	ns := ft.Nanoseconds()
	if ns <= 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}

func isZeroGUID(g windows.GUID) bool {
	return g == (windows.GUID{})
}
