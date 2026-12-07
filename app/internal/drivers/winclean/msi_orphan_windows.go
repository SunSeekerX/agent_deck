//go:build windows

package winclean

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"agent_deck/internal/kit/winelev"
	"agent_deck/internal/kit/winfs"
	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

var (
	msiDLL                   = windows.NewLazySystemDLL("msi.dll")
	kernel32CleanDLL         = windows.NewLazySystemDLL("kernel32.dll")
	procMsiEnumProductsExW   = msiDLL.NewProc("MsiEnumProductsExW")
	procMsiGetProductInfoExW = msiDLL.NewProc("MsiGetProductInfoExW")
	procMsiEnumPatchesExW    = msiDLL.NewProc("MsiEnumPatchesExW")
	procMsiGetPatchInfoExW   = msiDLL.NewProc("MsiGetPatchInfoExW")
	procOpenMutexW           = kernel32CleanDLL.NewProc("OpenMutexW")
	procCreateMutexW         = kernel32CleanDLL.NewProc("CreateMutexW")
	procReleaseMutex         = kernel32CleanDLL.NewProc("ReleaseMutex")
	procGetFileInfoByHdlEx   = kernel32CleanDLL.NewProc("GetFileInformationByHandleEx")
)

const (
	msiInstallContextAll = 7  // MACHINE | USERMANAGED | USERUNMANAGED
	msiPatchStateAll     = 15 // APPLIED | SUPERSEDED | OBSOLETE | REGISTERED
	msiErrNoMoreItems    = 259
	msiErrMoreData       = 234
	msiErrUnknownProp    = 1608
	msiErrUnknownProd    = 1605
	fileIdInfoClass      = 18 // FILE_ID_INFO (128-bit)
	synchronizeAccess    = 0x00100000
	msiMinAgeGrace       = 10 * time.Minute
)

// fileID128 精确映射 Win32 FILE_ID_INFO（卷序列号 + 128 位对象 ID，兼容 NTFS 与 ReFS）。
type fileID128 struct {
	VolumeSerialNumber uint64
	FileID             [16]byte
}

// PackGUID 将标准 Windows GUID ({XXXXXXXX-XXXX-XXXX-XXXX-XXXXXXXXXXXX}) 转为 Windows Installer 32 位压缩键名：
// 前 3 段（8/4/4 字符）整段逆序；后 2 段（4/12 字符）按字节保持顺序、仅交换每字节内高低半字节。
func PackGUID(stdGUID string) (string, bool) {
	s := strings.TrimSpace(stdGUID)
	s = strings.TrimPrefix(s, "{")
	s = strings.TrimSuffix(s, "}")
	parts := strings.Split(s, "-")
	if len(parts) != 5 || len(parts[0]) != 8 || len(parts[1]) != 4 || len(parts[2]) != 4 || len(parts[3]) != 4 || len(parts[4]) != 12 {
		return "", false
	}
	var out strings.Builder
	out.Grow(32)
	revStr := func(in string) {
		for i := len(in) - 1; i >= 0; i-- {
			out.WriteByte(in[i])
		}
	}
	swapPairs := func(in string) {
		for i := 0; i+1 < len(in); i += 2 {
			out.WriteByte(in[i+1])
			out.WriteByte(in[i])
		}
	}
	revStr(parts[0])
	revStr(parts[1])
	revStr(parts[2])
	swapPairs(parts[3])
	swapPairs(parts[4])
	return strings.ToUpper(out.String()), true
}

// UnpackGUID 将 32 位 Windows Installer 压缩键名还原为标准大括号 GUID。
func UnpackGUID(packed string) (string, bool) {
	s := strings.ToUpper(strings.TrimSpace(packed))
	if len(s) != 32 {
		return "", false
	}
	rev := func(in string) string {
		b := make([]byte, len(in))
		for i := range in {
			b[len(in)-1-i] = in[i]
		}
		return string(b)
	}
	swapPairs := func(in string) string {
		b := make([]byte, len(in))
		for i := 0; i+1 < len(in); i += 2 {
			b[i] = in[i+1]
			b[i+1] = in[i]
		}
		return string(b)
	}
	return "{" + rev(s[0:8]) + "-" + rev(s[8:12]) + "-" + rev(s[12:16]) + "-" + swapPairs(s[16:20]) + "-" + swapPairs(s[20:32]) + "}", true
}

// CheckMSIActivityGate 执行 4 信号安装与挂起重启门禁；命中任一信号立即返回 blocked=true。
func CheckMSIActivityGate() (blocked bool, reason string) {
	if blocked, reason := checkMSIMutex(`Global\_MSIExecute`); blocked {
		return true, reason
	}

	// 信号 2：HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Installer\InProgress 键存在
	if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Installer\InProgress`, winreg.QUERY_VALUE); err == nil {
		_ = k.Close()
		return true, "Windows Installer InProgress registry marker is present"
	}

	// 信号 3：%SystemRoot%\Installer\inprogressinstallinfo.ipi 文件存在
	winDir := os.Getenv("SystemRoot")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	ipi := filepath.Join(winDir, "Installer", "inprogressinstallinfo.ipi")
	if _, err := os.Lstat(ipi); err == nil || errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return true, "inprogressinstallinfo.ipi marker detected in Windows Installer directory"
	}

	// 信号 4：PendingFileRenameOperations 指向 %SystemRoot%\Installer 内路径
	if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager`, winreg.QUERY_VALUE); err == nil {
		vals, _, verr := k.GetStringsValue("PendingFileRenameOperations")
		_ = k.Close()
		if verr == nil {
			needle := strings.ToLower(filepath.Join(winDir, "Installer")) + `\`
			for _, line := range vals {
				low := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(line, `!`), `\??\`))
				if strings.Contains(low, needle) {
					return true, "PendingFileRenameOperations references C:\\Windows\\Installer (reboot first)"
				}
			}
		}
	}
	return false, ""
}

func checkMSIMutex(name string) (bool, string) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// 信号 1：Global\_MSIExecute 互斥锁被活跃 MSI 安装进程持有
	mutName, _ := windows.UTF16PtrFromString(name)
	hMut, _, openErr := procOpenMutexW.Call(synchronizeAccess, 0, uintptr(unsafe.Pointer(mutName)))
	if hMut != 0 {
		// 若能立即 Wait(0) 成功则仅是无人持有的句柄，立即释放；WAIT_TIMEOUT 说明正有安装器持有！
		w, werr := windows.WaitForSingleObject(windows.Handle(hMut), 0)
		if w == windows.WAIT_OBJECT_0 || w == windows.WAIT_ABANDONED {
			r, _, rerr := procReleaseMutex.Call(hMut)
			if r == 0 {
				_ = windows.CloseHandle(windows.Handle(hMut))
				return true, fmt.Sprintf("cannot release Windows Installer mutex: %v", rerr)
			}
			if w == windows.WAIT_ABANDONED {
				_ = windows.CloseHandle(windows.Handle(hMut))
				return true, "Windows Installer mutex was abandoned"
			}
		} else {
			_ = windows.CloseHandle(windows.Handle(hMut))
			if werr != nil {
				return true, fmt.Sprintf("cannot inspect Windows Installer mutex: %v", werr)
			}
			return true, "Windows Installer mutex (Global\\_MSIExecute) is active"
		}
		_ = windows.CloseHandle(windows.Handle(hMut))
	} else if errors.Is(openErr, windows.ERROR_ACCESS_DENIED) {
		return true, "Windows Installer mutex is held by an elevated installation"
	}

	return false, ""
}

// ScanMSIOrphans 严格按 Fail-Closed 算法扫描 C:\Windows\Installer 直接子级孤立 .msi/.msp 文件。
// 遵循：4 信号门禁 -> 先扫磁盘直接子文件（不递归、禁碰 $PatchCache$）-> 128 位 FILE_ID_INFO -> msi.dll + 注册表双源引用核验。
func ScanMSIOrphans(ctx context.Context) MSIOrphanReport {
	rep := MSIOrphanReport{ScannedAt: time.Now()}
	if ctx == nil {
		ctx = context.Background()
	}
	if blocked, reason := CheckMSIActivityGate(); blocked {
		rep.Blocked = true
		rep.BlockReason = reason
		return rep
	}

	winDir := os.Getenv("SystemRoot")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	installerDir := filepath.Join(winDir, "Installer")
	entries, err := os.ReadDir(installerDir)
	if err != nil {
		rep.Blocked = true
		rep.BlockReason = fmt.Sprintf("cannot read %s: %v", installerDir, err)
		return rep
	}

	type diskCand struct {
		path    string
		name    string
		kind    string
		size    int64
		modTime time.Time
		id      fileID128
		hasID   bool
	}
	cutoff := time.Now().Add(-msiMinAgeGrace)
	cands := make([]diskCand, 0, 64)
	for _, ent := range entries {
		if ctx.Err() != nil {
			rep.Blocked = true
			rep.BlockReason = ctx.Err().Error()
			return rep
		}
		// 严格仅扫描直接子文件，绝不递归（永不碰 $PatchCache$）
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".msi" && ext != ".msp" {
			continue
		}
		full := filepath.Join(installerDir, name)
		if repPt, rerr := winfs.IsReparsePoint(full); rerr == nil && repPt {
			continue
		}
		fi, ierr := ent.Info()
		if ierr != nil || fi.ModTime().After(cutoff) {
			continue
		}
		fid, okID := readFileID128(full)
		cands = append(cands, diskCand{
			path:    full,
			name:    name,
			kind:    strings.TrimPrefix(ext, "."),
			size:    fi.Size(),
			modTime: fi.ModTime(),
			id:      fid,
			hasID:   okID,
		})
	}
	if len(cands) == 0 {
		return rep
	}

	// 双源引用集合：既按 128 位 FILE_ID_INFO 比对，也按规范路径小写兜底比对
	refIDs := make(map[fileID128]bool, 512)
	refPaths := make(map[string]bool, 512)
	recordRef := func(rawPath string) {
		p := strings.TrimSpace(rawPath)
		if p == "" {
			return
		}
		refPaths[normalizeLower(p)] = true
		if fid, ok := readFileID128(p); ok {
			refIDs[fid] = true
		}
	}

	// 数据源 A：msi.dll 官方枚举全机 Products + Patches
	if err := collectMSIApiReferences(ctx, recordRef); err != nil {
		// Fail-Closed：任何 MSI API 枚举异常直接阻断报告，绝不冒进误判孤儿
		rep.Blocked = true
		rep.BlockReason = fmt.Sprintf("MSI API verification incomplete (fail-closed): %v", err)
		return rep
	}

	// 数据源 B：64 位注册表 UserData + Classes\Installer 兜底引用
	if err := collectMSIRegistryReferences(recordRef); err != nil {
		rep.Blocked = true
		rep.BlockReason = fmt.Sprintf("MSI registry verification incomplete (fail-closed): %v", err)
		return rep
	}

	// 再次检查 4 信号门禁防止扫描期间有新安装器介入
	if blocked, reason := CheckMSIActivityGate(); blocked {
		rep.Blocked = true
		rep.BlockReason = reason
		return rep
	}

	for _, c := range cands {
		if refPaths[normalizeLower(c.path)] {
			continue
		}
		if c.hasID && refIDs[c.id] {
			continue
		}
		rep.Items = append(rep.Items, MSIOrphanEntry{
			Path:      c.path,
			FileName:  c.name,
			Kind:      c.kind,
			SizeBytes: c.size,
			ModTime:   c.modTime,
			Reason:    "unreferenced by both msi.dll and Windows Installer UserData registry",
		})
		rep.TotalBytes += c.size
	}
	return rep
}

func collectMSIApiReferences(ctx context.Context, record func(string)) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := procMsiEnumProductsExW.Find(); err != nil {
		return err
	}
	allUsersSID, _ := windows.UTF16PtrFromString("S-1-1-0")
	var prodBuf [40]uint16
	var sidBuf [128]uint16

	for idx := uint32(0); ; idx++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var ctxOut uint32
		sidLen := uint32(len(sidBuf))
		r, _, _ := procMsiEnumProductsExW.Call(
			0,
			uintptr(unsafe.Pointer(allUsersSID)),
			msiInstallContextAll,
			uintptr(idx),
			uintptr(unsafe.Pointer(&prodBuf[0])),
			uintptr(unsafe.Pointer(&ctxOut)),
			uintptr(unsafe.Pointer(&sidBuf[0])),
			uintptr(unsafe.Pointer(&sidLen)),
		)
		if r == msiErrNoMoreItems {
			break
		}
		if r != 0 {
			return fmt.Errorf("MsiEnumProductsExW code %d", r)
		}
		prodCode := windows.UTF16ToString(prodBuf[:])
		userSID := windows.UTF16ToString(sidBuf[:sidLen])

		if lp, ok, err := msiGetProductLocalPackage(prodCode, userSID, ctxOut); err != nil {
			return err
		} else if ok {
			record(lp)
		}

		// 枚举该产品关联的所有状态补丁（保守策略：凡被注册在案的补丁均视作受引用，除非明确不可卸载且已取代）
		var patchBuf [40]uint16
		var pSidBuf [128]uint16
		prodU16, _ := windows.UTF16PtrFromString(prodCode)
		var sidArg uintptr
		if userSID != "" {
			if u, uerr := windows.UTF16PtrFromString(userSID); uerr == nil {
				sidArg = uintptr(unsafe.Pointer(u))
			}
		}
		for pIdx := uint32(0); ; pIdx++ {
			var pCtx uint32
			pSidLen := uint32(len(pSidBuf))
			pr, _, _ := procMsiEnumPatchesExW.Call(
				uintptr(unsafe.Pointer(prodU16)),
				sidArg,
				uintptr(ctxOut),
				msiPatchStateAll,
				uintptr(pIdx),
				uintptr(unsafe.Pointer(&patchBuf[0])),
				0,
				uintptr(unsafe.Pointer(&pCtx)),
				uintptr(unsafe.Pointer(&pSidBuf[0])),
				uintptr(unsafe.Pointer(&pSidLen)),
			)
			if pr == msiErrNoMoreItems {
				break
			}
			if pr != 0 {
				return fmt.Errorf("MsiEnumPatchesExW(%s) code %d", prodCode, pr)
			}
			patchCode := windows.UTF16ToString(patchBuf[:])
			lp, ok, perr := msiGetPatchProp(patchCode, prodCode, userSID, pCtx, "LocalPackage")
			if perr != nil {
				return perr
			}
			if ok {
				record(lp)
			}
		}
	}
	return nil
}

func msiGetProductLocalPackage(prodCode, userSID string, installCtx uint32) (string, bool, error) {
	prodU16, _ := windows.UTF16PtrFromString(prodCode)
	propU16, _ := windows.UTF16PtrFromString("LocalPackage")
	var sidArg uintptr
	if userSID != "" {
		if u, err := windows.UTF16PtrFromString(userSID); err == nil {
			sidArg = uintptr(unsafe.Pointer(u))
		}
	}
	buf := make([]uint16, 512)
	sz := uint32(len(buf))
	r, _, _ := procMsiGetProductInfoExW.Call(
		uintptr(unsafe.Pointer(prodU16)),
		sidArg,
		uintptr(installCtx),
		uintptr(unsafe.Pointer(propU16)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&sz)),
	)
	if r == msiErrMoreData && sz < 8192 {
		buf = make([]uint16, sz+2)
		sz = uint32(len(buf))
		r, _, _ = procMsiGetProductInfoExW.Call(
			uintptr(unsafe.Pointer(prodU16)),
			sidArg,
			uintptr(installCtx),
			uintptr(unsafe.Pointer(propU16)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&sz)),
		)
	}
	switch r {
	case 0:
		return windows.UTF16ToString(buf[:sz]), true, nil
	case msiErrUnknownProp, msiErrUnknownProd:
		return "", false, nil
	default:
		return "", false, fmt.Errorf("MsiGetProductInfoExW(%s) code %d", prodCode, r)
	}
}

const msiErrUnknownPatch = 1647

func msiGetPatchProp(patchCode, prodCode, userSID string, installCtx uint32, prop string) (string, bool, error) {
	patchU16, _ := windows.UTF16PtrFromString(patchCode)
	prodU16, _ := windows.UTF16PtrFromString(prodCode)
	propU16, _ := windows.UTF16PtrFromString(prop)
	var sidArg uintptr
	if userSID != "" {
		if u, err := windows.UTF16PtrFromString(userSID); err == nil {
			sidArg = uintptr(unsafe.Pointer(u))
		}
	}
	buf := make([]uint16, 512)
	sz := uint32(len(buf))
	r, _, _ := procMsiGetPatchInfoExW.Call(
		uintptr(unsafe.Pointer(patchU16)),
		uintptr(unsafe.Pointer(prodU16)),
		sidArg,
		uintptr(installCtx),
		uintptr(unsafe.Pointer(propU16)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&sz)),
	)
	if r == msiErrMoreData && sz < 8192 {
		buf = make([]uint16, sz+2)
		sz = uint32(len(buf))
		r, _, _ = procMsiGetPatchInfoExW.Call(
			uintptr(unsafe.Pointer(patchU16)),
			uintptr(unsafe.Pointer(prodU16)),
			sidArg,
			uintptr(installCtx),
			uintptr(unsafe.Pointer(propU16)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&sz)),
		)
	}
	switch r {
	case 0:
		return windows.UTF16ToString(buf[:sz]), true, nil
	case msiErrUnknownProp, msiErrUnknownProd, msiErrUnknownPatch:
		return "", false, nil
	default:
		return "", false, fmt.Errorf("MsiGetPatchInfoExW(%s) code %d", patchCode, r)
	}
}

func isRegNotFound(err error) bool {
	return errors.Is(err, winreg.ErrNotExist) || errors.Is(err, windows.ERROR_FILE_NOT_FOUND)
}

func collectMSIRegistryReferences(record func(string)) error {
	udRoot, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Installer\UserData`, winreg.ENUMERATE_SUB_KEYS|winreg.WOW64_64KEY)
	if err != nil {
		return err
	}
	defer udRoot.Close()

	sids, err := udRoot.ReadSubKeyNames(-1)
	if err != nil {
		return err
	}
	for _, sid := range sids {
		// Products\<PackedGUID>\InstallProperties -> LocalPackage & ManagedLocalPackage（遇非 NotExist 错误立即 Fail-Closed 中止）
		pk, perr := winreg.OpenKey(udRoot, sid+`\Products`, winreg.ENUMERATE_SUB_KEYS|winreg.WOW64_64KEY)
		if perr != nil {
			if !isRegNotFound(perr) {
				return fmt.Errorf("open UserData\\%s\\Products: %w", sid, perr)
			}
		} else {
			subs, serr := pk.ReadSubKeyNames(-1)
			if serr != nil {
				_ = pk.Close()
				return fmt.Errorf("enumerate UserData\\%s\\Products: %w", sid, serr)
			}
			for _, sub := range subs {
				ip, ierr := winreg.OpenKey(pk, sub+`\InstallProperties`, winreg.QUERY_VALUE|winreg.WOW64_64KEY)
				if ierr != nil {
					if !isRegNotFound(ierr) {
						_ = pk.Close()
						return fmt.Errorf("open UserData\\%s\\Products\\%s\\InstallProperties: %w", sid, sub, ierr)
					}
					continue
				}
				for _, valName := range []string{"LocalPackage", "ManagedLocalPackage"} {
					v, _, verr := ip.GetStringValue(valName)
					if verr == nil {
						record(v)
					} else if !isRegNotFound(verr) {
						_ = ip.Close()
						_ = pk.Close()
						return fmt.Errorf("read %s for %s: %w", valName, sub, verr)
					}
				}
				_ = ip.Close()
			}
			_ = pk.Close()
		}

		// Patches\<PackedPatchGUID> -> LocalPackage & ManagedLocalPackage
		patK, perr := winreg.OpenKey(udRoot, sid+`\Patches`, winreg.ENUMERATE_SUB_KEYS|winreg.WOW64_64KEY)
		if perr != nil {
			if !isRegNotFound(perr) {
				return fmt.Errorf("open UserData\\%s\\Patches: %w", sid, perr)
			}
		} else {
			subs, serr := patK.ReadSubKeyNames(-1)
			if serr != nil {
				_ = patK.Close()
				return fmt.Errorf("enumerate UserData\\%s\\Patches: %w", sid, serr)
			}
			for _, sub := range subs {
				sk, ierr := winreg.OpenKey(patK, sub, winreg.QUERY_VALUE|winreg.WOW64_64KEY)
				if ierr != nil {
					if !isRegNotFound(ierr) {
						_ = patK.Close()
						return fmt.Errorf("open UserData\\%s\\Patches\\%s: %w", sid, sub, ierr)
					}
					continue
				}
				for _, valName := range []string{"LocalPackage", "ManagedLocalPackage"} {
					v, _, verr := sk.GetStringValue(valName)
					if verr == nil {
						record(v)
					} else if !isRegNotFound(verr) {
						_ = sk.Close()
						_ = patK.Close()
						return fmt.Errorf("read %s for patch %s: %w", valName, sub, verr)
					}
				}
				_ = sk.Close()
			}
			_ = patK.Close()
		}
	}
	return nil
}

func readFileID128(path string) (fileID128, bool) {
	u16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fileID128{}, false
	}
	h, err := windows.CreateFile(
		u16,
		windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return fileID128{}, false
	}
	defer windows.CloseHandle(h)

	var out fileID128
	r, _, _ := procGetFileInfoByHdlEx.Call(
		uintptr(h),
		fileIdInfoClass,
		uintptr(unsafe.Pointer(&out)),
		unsafe.Sizeof(out),
	)
	return out, r != 0
}

// ScanMSIOrphansElevated 在普通权限下通过单次 UAC 提权执行全用户只读 MSI 孤儿扫描（避免 MsiEnumProductsExW code 5）。
func ScanMSIOrphansElevated(ctx context.Context) MSIOrphanReport {
	if winelev.IsElevated() {
		return ScanMSIOrphans(ctx)
	}
	resp, err := winelev.Execute(ctx, winelev.Request{
		Op:        OpScanMSIOrphans,
		TimeoutMS: 90_000,
	})
	if err != nil {
		return MSIOrphanReport{Blocked: true, BlockReason: err.Error(), ScannedAt: time.Now()}
	}
	var rep MSIOrphanReport
	if len(resp.Payload) > 0 {
		if uerr := json.Unmarshal(resp.Payload, &rep); uerr != nil {
			return MSIOrphanReport{Blocked: true, BlockReason: uerr.Error(), ScannedAt: time.Now()}
		}
	}
	return rep
}

func handleScanMSIOrphansElevated(ctx context.Context, _ json.RawMessage) (json.RawMessage, bool, error) {
	rep := ScanMSIOrphans(ctx)
	out, err := json.Marshal(rep)
	return out, false, err
}

// QuarantineMSIOrphansElevated 将经二次复检确认的孤立 MSI/MSP 文件移入 <DataDir>/quarantine/msi/ 隔离区（绝不直接永久删除）。
func QuarantineMSIOrphansElevated(ctx context.Context, paths []string, quarantineDir string) ([]MSIQuarantineItem, error) {
	raw, err := json.Marshal(quarantineMSIPayload{Paths: paths, QuarantineDir: quarantineDir})
	if err != nil {
		return nil, err
	}
	resp, err := winelev.Execute(ctx, winelev.Request{
		Op:        OpQuarantineMSI,
		Payload:   raw,
		TimeoutMS: 120_000,
	})
	var items []MSIQuarantineItem
	if len(resp.Payload) > 0 {
		_ = json.Unmarshal(resp.Payload, &items)
	}
	return items, err
}

// RestoreMSIQuarantineElevated 将隔离区中的 MSI/MSP 文件一键还原回 C:\Windows\Installer（严禁覆盖已存在安装包）。
func RestoreMSIQuarantineElevated(ctx context.Context, quarantineDir string, item MSIQuarantineItem) error {
	raw, err := json.Marshal(restoreMSIPayload{QuarantineDir: quarantineDir, Item: item})
	if err != nil {
		return err
	}
	_, err = winelev.Execute(ctx, winelev.Request{
		Op:        OpRestoreMSIQuarantine,
		Payload:   raw,
		TimeoutMS: 60_000,
	})
	return err
}

func handleQuarantineMSIElevated(ctx context.Context, raw json.RawMessage) (json.RawMessage, bool, error) {
	var p quarantineMSIPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, false, err
	}
	if blocked, reason := CheckMSIActivityGate(); blocked {
		return nil, false, errors.New(reason)
	}
	// 执行前全量二次复核孤立清单，确保零 TOCTOU 误移
	recheck := ScanMSIOrphans(ctx)
	if recheck.Blocked {
		return nil, false, errors.New(recheck.BlockReason)
	}
	verified := make(map[string]MSIOrphanEntry, len(recheck.Items))
	for _, it := range recheck.Items {
		verified[normalizeLower(it.Path)] = it
	}
	if err := os.MkdirAll(p.QuarantineDir, 0o755); err != nil {
		return nil, false, err
	}

	var moved []MSIQuarantineItem
	var firstErr error
	for _, reqPath := range p.Paths {
		it, ok := verified[normalizeLower(reqPath)]
		if !ok {
			continue
		}
		rec, qerr := quarantineSingleMSIFile(it, p.QuarantineDir)
		if qerr != nil {
			if firstErr == nil {
				firstErr = qerr
			}
			continue
		}
		moved = append(moved, rec)
	}
	out, _ := json.Marshal(moved)
	if len(moved) == 0 && firstErr != nil {
		return out, false, firstErr
	}
	return out, false, nil
}

// quarantineSingleMSIFile 原子移入隔离区并落盘 .meta.json；若元数据写入失败，立即将文件无损移回原位置防止失去还原入口。
func quarantineSingleMSIFile(it MSIOrphanEntry, quarantineDir string) (MSIQuarantineItem, error) {
	dst := filepath.Join(quarantineDir, fmt.Sprintf("%d_%s", time.Now().UnixNano(), filepath.Base(it.FileName)))
	if err := moveFileNoOverwrite(it.Path, dst); err != nil {
		return MSIQuarantineItem{}, err
	}
	rec := MSIQuarantineItem{
		ID:             filepath.Base(dst),
		OriginalPath:   it.Path,
		QuarantinePath: dst,
		FileName:       filepath.Base(it.FileName),
		SizeBytes:      it.SizeBytes,
		QuarantinedAt:  time.Now(),
	}
	metaBytes, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		_ = moveFileNoOverwrite(dst, it.Path)
		return MSIQuarantineItem{}, err
	}
	metaPath := dst + ".meta.json"
	if err := writeFileAtomic(metaPath, metaBytes); err != nil {
		_ = moveFileNoOverwrite(dst, it.Path)
		return MSIQuarantineItem{}, fmt.Errorf("write quarantine metadata failed (rolled back move): %w", err)
	}
	return rec, nil
}

func writeFileAtomic(dst string, data []byte) error {
	tmp := dst + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func handleRestoreMSIElevated(_ context.Context, raw json.RawMessage) (json.RawMessage, bool, error) {
	var p restoreMSIPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, false, err
	}
	winDir := os.Getenv("SystemRoot")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	instDir := filepath.Join(winDir, "Installer")
	if err := restoreMSIQuarantineWithin(p.QuarantineDir, instDir, p.Item); err != nil {
		return nil, false, err
	}
	return nil, false, nil
}

// restoreMSIQuarantineWithin 校验隔离文件严格位于 quarantineDir 内、目标严格位于 allowedInstDir 内且不存在同名文件，再执行无覆盖还原。
func restoreMSIQuarantineWithin(quarantineDir, allowedInstDir string, item MSIQuarantineItem) error {
	if !winfs.IsPathWithinRoot(allowedInstDir, item.OriginalPath) {
		return winfs.ErrPathOutsideRoot
	}
	if hasLink, err := winfs.HasLinkAncestor(item.OriginalPath); err != nil || hasLink {
		return winfs.ErrReparsePointRejected
	}
	srcPath := filepath.Clean(strings.TrimSpace(item.QuarantinePath))
	metaPath := srcPath + ".meta.json"
	if strings.TrimSpace(quarantineDir) != "" {
		var verr error
		srcPath, metaPath, verr = resolveQuarantineFilePath(quarantineDir, item)
		if verr != nil {
			return verr
		}
	}
	if err := moveFileNoOverwrite(srcPath, item.OriginalPath); err != nil {
		return err
	}
	_ = os.Remove(metaPath)
	return nil
}

// resolveQuarantineFilePath 严格校验 item.QuarantinePath 必须是 quarantineDir 下的直接非链接文件，绝不信任篡改的外部路径。
func resolveQuarantineFilePath(quarantineDir string, item MSIQuarantineItem) (filePath, metaPath string, err error) {
	qRoot := winfs.NormalizeDOSPath(quarantineDir)
	cand := winfs.NormalizeDOSPath(item.QuarantinePath)
	if qRoot == "" || cand == "" {
		return "", "", winfs.ErrPathOutsideRoot
	}
	base := filepath.Base(cand)
	if base == "" || base == "." || base == ".." || strings.HasSuffix(strings.ToLower(base), ".meta.json") {
		return "", "", winfs.ErrPathOutsideRoot
	}
	expected := filepath.Join(qRoot, base)
	if !strings.EqualFold(cand, expected) || !winfs.IsPathWithinRoot(qRoot, cand) {
		return "", "", winfs.ErrPathOutsideRoot
	}
	if hasLink, lerr := winfs.HasLinkAncestor(expected); lerr != nil || hasLink {
		return "", "", winfs.ErrReparsePointRejected
	}
	if rep, rerr := winfs.IsReparsePoint(expected); rerr == nil && rep {
		return "", "", winfs.ErrReparsePointRejected
	}
	return expected, expected + ".meta.json", nil
}

// ListMSIQuarantineItems 列出隔离区中所有合法且真实位于 quarantineDir 内的可还原/可清空孤立 MSI/MSP 记录。
func ListMSIQuarantineItems(quarantineDir string) []MSIQuarantineItem {
	entries, err := os.ReadDir(quarantineDir)
	if err != nil {
		return nil
	}
	var out []MSIQuarantineItem
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".meta.json") {
			continue
		}
		metaFull := filepath.Join(quarantineDir, ent.Name())
		raw, rerr := os.ReadFile(metaFull)
		if rerr != nil {
			continue
		}
		var item MSIQuarantineItem
		if json.Unmarshal(raw, &item) != nil || item.QuarantinePath == "" {
			continue
		}
		expectedFile, expectedMeta, verr := resolveQuarantineFilePath(quarantineDir, item)
		if verr != nil || !strings.EqualFold(filepath.Clean(expectedMeta), filepath.Clean(metaFull)) {
			continue
		}
		if fi, serr := os.Lstat(expectedFile); serr == nil && !fi.IsDir() {
			item.QuarantinePath = expectedFile
			out = append(out, item)
		}
	}
	return out
}

// PurgeMSIQuarantineItems 仅在 quarantineDir 边界内安全永久删除隔离区文件；
// 仅当目标安装包本身删除成功（或已不存在）后才移除 .meta.json，防止元数据先失导致失去恢复入口。
func PurgeMSIQuarantineItems(quarantineDir string, items []MSIQuarantineItem) (deleted int, freedBytes int64, errs []string) {
	for _, it := range items {
		filePath, metaPath, verr := resolveQuarantineFilePath(quarantineDir, it)
		if verr != nil {
			errs = append(errs, fmt.Sprintf("rejected %s: %v", it.FileName, verr))
			continue
		}
		derr := winfs.DeleteHandleSafe(quarantineDir, filePath, false)
		if derr != nil && !os.IsNotExist(derr) && !errors.Is(derr, windows.ERROR_FILE_NOT_FOUND) {
			errs = append(errs, fmt.Sprintf("delete %s: %v", it.FileName, derr))
			continue
		}
		if merr := winfs.DeleteHandleSafe(quarantineDir, metaPath, false); merr != nil && !os.IsNotExist(merr) && !errors.Is(merr, windows.ERROR_FILE_NOT_FOUND) {
			errs = append(errs, fmt.Sprintf("delete metadata %s: %v", filepath.Base(metaPath), merr))
		}
		deleted++
		freedBytes += it.SizeBytes
	}
	return deleted, freedBytes, errs
}

// moveFileNoOverwrite 以绝对禁止覆盖已存在目标的方式移动文件（同卷用无 REPLACE 标志的 MoveFileExW，跨卷用 O_CREATE|O_EXCL）。
func moveFileNoOverwrite(src, dst string) error {
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("destination already exists, refusing to overwrite: %w (%s)", os.ErrExist, dst)
	} else if !os.IsNotExist(err) {
		return err
	}

	srcU16, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	dstU16, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	// flags = 0：严格不传 MOVEFILE_REPLACE_EXISTING，目标已存在时由内核原子拒绝
	if err := windows.MoveFileEx(srcU16, dstU16, 0); err == nil {
		return nil
	} else if errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_FILE_EXISTS) {
		return fmt.Errorf("destination already exists, refusing to overwrite: %w (%s)", os.ErrExist, dst)
	} else if !errors.Is(err, windows.ERROR_NOT_SAME_DEVICE) {
		return err
	}

	in, err := os.Open(src)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		_ = in.Close()
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = in.Close()
		_ = os.Remove(dst)
		return err
	}
	_ = in.Close()
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return os.Remove(src)
}
