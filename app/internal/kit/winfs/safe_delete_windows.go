//go:build windows

package winfs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procGetFinalPathNameByHandleW = kernel32DLL.NewProc("GetFinalPathNameByHandleW")
	procSetFileInformationByHdl   = kernel32DLL.NewProc("SetFileInformationByHandle")
)

const (
	fileDispositionInfoClass   = 4
	fileDispositionInfoExClass = 21

	fileDispDelete                  = 0x00000001
	fileDispPosixSemantics          = 0x00000002
	fileDispIgnoreReadonlyAttribute = 0x00000010

	fileNameNormalized = 0x0
	volumeNameDOS      = 0x0

	ioReparseTagSymlink    = 0xA000000C
	ioReparseTagMountPoint = 0xA0000003
)

type fileDispositionInfo struct {
	DeleteFile byte
}

type fileDispositionInfoEx struct {
	Flags uint32
}

// ProtectedPathChecker 用于在删除前校验逻辑路径与内核解析后的真实路径是否受保护。
type ProtectedPathChecker func(path string) bool

// FinalPathFromHandle 通过已打开句柄获取规范化 DOS 真实路径，防止删除前 TOCTOU 替换攻击。
func FinalPathFromHandle(h windows.Handle) (string, error) {
	buf := make([]uint16, 512)
	for {
		n, _, err := procGetFinalPathNameByHandleW.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			fileNameNormalized|volumeNameDOS,
		)
		if n == 0 {
			return "", err
		}
		if int(n) < len(buf) {
			return NormalizeDOSPath(windows.UTF16ToString(buf[:n])), nil
		}
		buf = make([]uint16, n+1)
	}
}

// isSymlinkOrJunction 检查单个路径节点是否为符号链接或目录联接点（Junction / Mount Point）。
func isSymlinkOrJunction(p string) (bool, error) {
	u16, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return false, err
	}
	attrs, err := windows.GetFileAttributes(u16)
	if err != nil {
		return false, err
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return false, nil
	}
	var fd windows.Win32finddata
	h, err := windows.FindFirstFile(u16, &fd)
	if err != nil {
		// 无法识别 tag 时按保守策略视为链接
		return true, nil
	}
	_ = windows.FindClose(h)
	return fd.Reserved0 == ioReparseTagSymlink || fd.Reserved0 == ioReparseTagMountPoint, nil
}

// HasLinkAncestor 检查 path 自身或任意父目录路径段是否包含符号链接或 Junction 联接点，
// 防止通过父级目录链接绕过保护路径边界。
func HasLinkAncestor(path string) (bool, error) {
	clean := NormalizeDOSPath(path)
	if clean == "" {
		return false, nil
	}
	vol := filepath.VolumeName(clean)
	cur := clean
	for {
		if cur == "" || cur == "." || strings.EqualFold(cur, vol) || strings.EqualFold(cur, vol+`\`) {
			break
		}
		isLink, err := isSymlinkOrJunction(cur)
		if err != nil {
			if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
				parent := filepath.Dir(cur)
				if parent == cur {
					break
				}
				cur = parent
				continue
			}
			return true, err
		}
		if isLink {
			return true, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return false, nil
}

// ResolveFinalPath 打开只读属性句柄并解析内核真实 DOS 路径，同时校验无符号链接/Junction 祖先。
func ResolveFinalPath(path string) (string, error) {
	clean := NormalizeDOSPath(path)
	if clean == "" {
		return "", ErrPathOutsideRoot
	}
	u16, err := windows.UTF16PtrFromString(clean)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(
		u16,
		windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	return FinalPathFromHandle(h)
}

// ValidatePathForMutation 校验目标路径在 allowedRoot 内、路径及所有父级不含符号链接/Junction，
// 且逻辑路径与内核解析真实路径均不命中 isProtected 保护规则。
func ValidatePathForMutation(allowedRoot, targetPath string, isProtected ProtectedPathChecker) (string, error) {
	cleanRoot := NormalizeDOSPath(allowedRoot)
	cleanTarget := NormalizeDOSPath(targetPath)
	if !IsPathWithinRoot(cleanRoot, cleanTarget) {
		return "", ErrPathOutsideRoot
	}
	if isProtected != nil && isProtected(cleanTarget) {
		return "", ErrProtectedPath
	}
	if hasLink, err := HasLinkAncestor(cleanTarget); err != nil || hasLink {
		return "", ErrReparsePointRejected
	}
	if rep, rerr := IsReparsePoint(cleanTarget); rerr == nil && rep {
		return "", ErrReparsePointRejected
	}
	finalTarget, err := ResolveFinalPath(cleanTarget)
	if err != nil {
		return "", err
	}
	finalRoot, rerr := ResolveFinalPath(cleanRoot)
	if rerr != nil {
		finalRoot = cleanRoot
	}
	if !IsPathWithinRoot(finalRoot, finalTarget) {
		return "", ErrPathOutsideRoot
	}
	if isProtected != nil && isProtected(finalTarget) {
		return "", ErrProtectedPath
	}
	return finalTarget, nil
}

// DeleteHandleSafe 对单个文件或空目录执行句柄级零 TOCTOU 原子删除（无自定义保护回调的快捷入口）。
func DeleteHandleSafe(allowedRoot, targetPath string, expectDir bool) error {
	return DeleteHandleSafeWithGuard(allowedRoot, targetPath, expectDir, nil)
}

// DeleteHandleSafeWithGuard 对单个文件或空目录执行句柄级零 TOCTOU 原子删除：
// 1) 拒绝 targetPath 及其任意父级目录上的符号链接/Junction；
// 2) FILE_FLAG_OPEN_REPARSE_POINT 打开句柄并校验属性非重解析点且类型与 expectDir 一致；
// 3) 获取内核真实路径 finalPath，验证其严格位于无链接的 allowedRoot 内；
// 4) 对逻辑路径与内核真实路径双重应用 isProtected 保护校验；
// 5) 调用 FileDispositionInfoEx (POSIX_SEMANTICS | IGNORE_READONLY_ATTRIBUTE) 原子删除，旧版 Win10 平滑回退。
func DeleteHandleSafeWithGuard(allowedRoot, targetPath string, expectDir bool, isProtected ProtectedPathChecker) error {
	cleanRoot := NormalizeDOSPath(allowedRoot)
	cleanTarget := NormalizeDOSPath(targetPath)
	if !IsPathWithinRoot(cleanRoot, cleanTarget) {
		return ErrPathOutsideRoot
	}
	if isProtected != nil && isProtected(cleanTarget) {
		return ErrProtectedPath
	}
	// 拒绝任何父级目录链接或目标自身链接（阻断通过父级 Junction 绕过保护路径）
	if hasLink, lerr := HasLinkAncestor(cleanTarget); lerr != nil || hasLink {
		return ErrReparsePointRejected
	}

	u16, err := windows.UTF16PtrFromString(cleanTarget)
	if err != nil {
		return err
	}
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if expectDir {
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	h, err := windows.CreateFile(
		u16,
		windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		flags,
		0,
	)
	if err != nil {
		// 若仅缺 WRITE_ATTRIBUTES 权限（如只读系统临时项），降级到 DELETE|FILE_READ_ATTRIBUTES 重试
		h, err = windows.CreateFile(
			u16,
			windows.DELETE|windows.FILE_READ_ATTRIBUTES,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			nil,
			windows.OPEN_EXISTING,
			flags,
			0,
		)
		if err != nil {
			return err
		}
	}
	defer windows.CloseHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return ErrReparsePointRejected
	}
	isDir := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	if isDir != expectDir {
		return fmt.Errorf("unexpected file type at %s (isDir=%v, expectDir=%v)", cleanTarget, isDir, expectDir)
	}

	finalPath, err := FinalPathFromHandle(h)
	if err != nil {
		return err
	}
	finalRoot, rerr := ResolveFinalPath(cleanRoot)
	if rerr != nil {
		return ErrPathOutsideRoot
	}
	// 仅校验被修改对象；允许根目录作为边界，不代表删除根目录本体。
	if !IsPathWithinRoot(finalRoot, finalPath) {
		return ErrPathOutsideRoot
	}
	if isProtected != nil && isProtected(finalPath) {
		return ErrProtectedPath
	}

	ex := fileDispositionInfoEx{
		Flags: fileDispDelete | fileDispPosixSemantics | fileDispIgnoreReadonlyAttribute,
	}
	r, _, callErr := procSetFileInformationByHdl.Call(
		uintptr(h),
		fileDispositionInfoExClass,
		uintptr(unsafe.Pointer(&ex)),
		unsafe.Sizeof(ex),
	)
	if r != 0 {
		return nil
	}

	// Win10 1809 以下不支持 FileDispositionInfoEx 时清只读位并降级 FileDispositionInfo
	if info.FileAttributes&windows.FILE_ATTRIBUTE_READONLY != 0 {
		_ = windows.SetFileAttributes(u16, info.FileAttributes&^windows.FILE_ATTRIBUTE_READONLY)
	}
	legacy := fileDispositionInfo{DeleteFile: 1}
	r2, _, callErr2 := procSetFileInformationByHdl.Call(
		uintptr(h),
		fileDispositionInfoClass,
		uintptr(unsafe.Pointer(&legacy)),
		unsafe.Sizeof(legacy),
	)
	if r2 != 0 {
		return nil
	}
	if callErr2 != nil && !errors.Is(callErr2, windows.ERROR_SUCCESS) {
		return callErr2
	}
	return callErr
}

// DeleteTreeWithinRoot 在 allowedRoot 边界内安全递归永久清理目标路径。
func DeleteTreeWithinRoot(
	ctx context.Context,
	allowedRoot string,
	targetPath string,
	olderThan time.Duration,
	keepRoot bool,
	isProtected ProtectedPathChecker,
) DeleteStats {
	return DeleteTreeFiltered(ctx, DeleteTreeOptions{
		AllowedRoot: allowedRoot,
		TargetPath:  targetPath,
		Recurse:     true,
		OlderThan:   olderThan,
		KeepRoot:    keepRoot,
		DeleteMode:  "permanent",
		IsProtected: isProtected,
	})
}

// DeleteTreeFiltered 在 allowedRoot 边界内按模式、递归策略、年龄宽限、排除路径、删除方式（recycle/permanent）
// 与保护校验执行安全清理；绝不跟随任何自身或父级符号链接/Junction。
func DeleteTreeFiltered(ctx context.Context, opts DeleteTreeOptions) DeleteStats {
	var stats DeleteStats
	if ctx == nil {
		ctx = context.Background()
	}
	cleanRoot := NormalizeDOSPath(opts.AllowedRoot)
	cleanTarget := NormalizeDOSPath(opts.TargetPath)
	if !IsPathWithinRoot(cleanRoot, cleanTarget) {
		stats.Errors = append(stats.Errors, ErrPathOutsideRoot.Error())
		return stats
	}
	// 先校验目标及其任意父级目录无符号链接/Junction，防止父级链接穿透保护区
	if hasLink, lerr := HasLinkAncestor(cleanTarget); lerr != nil || hasLink {
		// 若其解析目标落在保护目录内，同时记录受保护拦截
		if resolved, rerr := filepath.EvalSymlinks(cleanTarget); rerr == nil && opts.IsProtected != nil && opts.IsProtected(NormalizeDOSPath(resolved)) {
			stats.SkippedProtected++
		}
		stats.SkippedReparse++
		return stats
	}
	if resolved, rerr := ResolveFinalPath(cleanTarget); rerr == nil {
		if opts.IsProtected != nil && opts.IsProtected(resolved) && !opts.KeepRoot {
			stats.SkippedProtected++
			return stats
		}
	}
	if opts.IsProtected != nil && opts.IsProtected(cleanTarget) && !opts.KeepRoot {
		stats.SkippedProtected++
		return stats
	}

	useRecycle := strings.EqualFold(strings.TrimSpace(opts.DeleteMode), "recycle")
	cutoff := time.Time{}
	if opts.OlderThan > 0 {
		cutoff = time.Now().Add(-opts.OlderThan)
	}

	isExcludedPath := func(p string) bool {
		for _, ex := range opts.ExcludePaths {
			ex = strings.TrimSpace(ex)
			if ex == "" {
				continue
			}
			if IsPathWithinRoot(ex, p) {
				return true
			}
		}
		return false
	}

	matchesPattern := func(name string) bool { return MatchFilePatterns(name, opts.Patterns) }

	removeOneFile := func(filePath string, sz int64) bool {
		if useRecycle {
			if _, verr := ValidatePathForMutation(cleanRoot, filePath, opts.IsProtected); verr != nil {
				if errors.Is(verr, ErrProtectedPath) {
					stats.SkippedProtected++
				} else if errors.Is(verr, ErrReparsePointRejected) {
					stats.SkippedReparse++
				} else {
					stats.Errors = append(stats.Errors, verr.Error())
				}
				return false
			}
			if !CanDeleteFileProbe(filePath) {
				stats.SkippedLocked++
				if len(stats.LockedPaths) < 50 {
					stats.LockedPaths = append(stats.LockedPaths, filePath)
				}
				return false
			}
			if rerr := MoveToRecycleBin(filePath); rerr != nil {
				if isSharingOrAccessErr(rerr) {
					stats.SkippedLocked++
					if len(stats.LockedPaths) < 50 {
						stats.LockedPaths = append(stats.LockedPaths, filePath)
					}
				} else {
					stats.Errors = append(stats.Errors, fmt.Sprintf("recycle %s: %v", filePath, rerr))
				}
				return false
			}
			stats.DeletedFiles++
			stats.RecycledBytes += sz
			return true
		}

		if derr := DeleteHandleSafeWithGuard(cleanRoot, filePath, false, opts.IsProtected); derr != nil {
			switch {
			case errors.Is(derr, ErrProtectedPath):
				stats.SkippedProtected++
			case errors.Is(derr, ErrReparsePointRejected):
				stats.SkippedReparse++
			case isSharingOrAccessErr(derr):
				stats.SkippedLocked++
				if len(stats.LockedPaths) < 50 {
					stats.LockedPaths = append(stats.LockedPaths, filePath)
				}
			default:
				stats.Errors = append(stats.Errors, fmt.Sprintf("rm %s: %v", filePath, derr))
			}
			return false
		}
		stats.DeletedFiles++
		stats.FreedBytes += sz
		return true
	}

	var walk func(dir string, isRoot bool) bool
	walk = func(dir string, isRoot bool) bool {
		if ctx.Err() != nil {
			return false
		}
		if rep, rerr := IsReparsePoint(dir); rerr == nil && rep {
			stats.SkippedReparse++
			return false
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			stats.Errors = append(stats.Errors, fmt.Sprintf("read %s: %v", dir, err))
			return false
		}
		allRemoved := true
		for _, ent := range entries {
			if ctx.Err() != nil {
				return false
			}
			child := filepath.Join(dir, ent.Name())
			if isExcludedPath(child) {
				allRemoved = false
				continue
			}
			if opts.IsProtected != nil && opts.IsProtected(child) {
				stats.SkippedProtected++
				allRemoved = false
				continue
			}
			if rep, rerr := IsReparsePoint(child); rerr == nil && rep {
				stats.SkippedReparse++
				allRemoved = false
				continue
			}
			if ent.IsDir() {
				if !opts.Recurse {
					allRemoved = false
					continue
				}
				childEmpty := walk(child, false)
				if !childEmpty {
					allRemoved = false
					continue
				}
				// 仅当无文件名过滤模式时才回收清空后的子目录
				if len(opts.Patterns) > 0 {
					allRemoved = false
					continue
				}
				if !cutoff.IsZero() {
					if fi, ierr := ent.Info(); ierr == nil && fi.ModTime().After(cutoff) {
						stats.SkippedRecent++
						allRemoved = false
						continue
					}
				}
				if derr := DeleteHandleSafeWithGuard(cleanRoot, child, true, opts.IsProtected); derr != nil {
					if isSharingOrAccessErr(derr) {
						stats.SkippedLocked++
						if len(stats.LockedPaths) < 50 {
							stats.LockedPaths = append(stats.LockedPaths, child)
						}
					} else if errors.Is(derr, ErrProtectedPath) {
						stats.SkippedProtected++
					} else if errors.Is(derr, ErrReparsePointRejected) {
						stats.SkippedReparse++
					} else {
						stats.Errors = append(stats.Errors, fmt.Sprintf("rmdir %s: %v", child, derr))
					}
					allRemoved = false
				} else {
					stats.DeletedDirs++
				}
				continue
			}

			if !matchesPattern(ent.Name()) {
				allRemoved = false
				continue
			}
			fi, ierr := ent.Info()
			var sz int64
			if ierr == nil {
				sz = fi.Size()
				if !cutoff.IsZero() && fi.ModTime().After(cutoff) {
					stats.SkippedRecent++
					allRemoved = false
					continue
				}
			}
			if !removeOneFile(child, sz) {
				allRemoved = false
			}
		}
		return allRemoved
	}

	fi, err := os.Lstat(cleanTarget)
	if err != nil {
		if !os.IsNotExist(err) {
			stats.Errors = append(stats.Errors, err.Error())
		}
		return stats
	}
	if rep, rerr := IsReparsePoint(cleanTarget); rerr == nil && rep {
		stats.SkippedReparse++
		return stats
	}
	if !fi.IsDir() {
		if isExcludedPath(cleanTarget) || !matchesPattern(filepath.Base(cleanTarget)) {
			return stats
		}
		if !cutoff.IsZero() && fi.ModTime().After(cutoff) {
			stats.SkippedRecent++
			return stats
		}
		removeOneFile(cleanTarget, fi.Size())
		return stats
	}

	allEmpty := walk(cleanTarget, true)
	if !opts.KeepRoot && allEmpty && len(opts.Patterns) == 0 && !strings.EqualFold(cleanTarget, cleanRoot) {
		if derr := DeleteHandleSafeWithGuard(cleanRoot, cleanTarget, true, opts.IsProtected); derr == nil {
			stats.DeletedDirs++
		}
	}
	return stats
}

func isSharingOrAccessErr(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, os.ErrPermission)
}
