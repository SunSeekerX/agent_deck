//go:build windows

package disklens

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procShellExecuteW = shell32DiskDLL.NewProc("ShellExecuteW")

// ListDirectory 极速列出目标路径的单层子项（Windows 走 FindFirstFileExW LARGE_FETCH，WSL 走 wsl.exe -e find/stat），
// 并可选同步执行微秒级软件归属匹配。
func ListDirectory(ctx context.Context, target ScanTarget, dirPath string, ae *AttributionEngine) ([]BrowseEntry, error) {
	norm := NormalizeBrowsePath(target, dirPath)
	if target.Kind == TargetWSL {
		return listWSLDirectory(ctx, target, norm, ae)
	}
	return listWinDirectory(ctx, target, norm, ae)
}

func listWinDirectory(ctx context.Context, target ScanTarget, dirPath string, ae *AttributionEngine) ([]BrowseEntry, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	clusterSize := queryClusterSize(dirPath)
	if clusterSize <= 0 {
		clusterSize = ntfsDefaultCluster
	}
	volFS := resolveEffectiveFileSystem(target, dirPath)

	pattern := toLongWinPath(dirPath)
	if !strings.HasSuffix(pattern, `\`) {
		pattern += `\`
	}
	pattern += `*`

	patPtr, err := windows.UTF16PtrFromString(pattern)
	if err != nil {
		return nil, err
	}

	var fd win32FindDataW
	h, _, callErr := procFindFirstFileExW.Call(
		uintptr(unsafe.Pointer(patPtr)),
		uintptr(findExInfoBasic),
		uintptr(unsafe.Pointer(&fd)),
		uintptr(findExSearchNameMatch),
		0,
		uintptr(findFirstExLargeFetch),
	)
	handle := windows.Handle(h)
	if handle == windows.InvalidHandle || handle == 0 {
		if callErr == windows.ERROR_FILE_NOT_FOUND || callErr == windows.ERROR_NO_MORE_FILES {
			return nil, nil
		}
		return nil, fmt.Errorf("list %s: %w", dirPath, callErr)
	}
	defer windows.FindClose(handle)

	base := strings.TrimRight(dirPath, `\`)
	out := make([]BrowseEntry, 0, 64)
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		name := windows.UTF16ToString(fd.FileName[:])
		if name != "." && name != ".." && name != "" {
			attrs := fd.FileAttributes
			isDir := attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0
			var flags uint16
			if isDir {
				flags |= FlagDir
			}
			if attrs&fileAttrHidden != 0 {
				flags |= FlagHidden
			}
			if attrs&fileAttrSystem != 0 {
				flags |= FlagSystem
			}
			if attrs&fileAttrCompressed != 0 {
				flags |= FlagCompressed
			}
			if attrs&fileAttrSparse != 0 {
				flags |= FlagSparse
			}
			if attrs&fileAttrReparsePoint != 0 {
				flags |= FlagReparse
			}
			if attrs&fileAttrReadOnly != 0 {
				flags |= FlagReadOnly
			}

			modSec := fd.LastWriteTime.Nanoseconds() / 1e9
			full := base + `\` + name
			var logic, alloc int64
			if !isDir {
				logic = int64(uint64(fd.FileSizeHigh)<<32 | uint64(fd.FileSizeLow))
				if attrs&(fileAttrCompressed|fileAttrSparse) != 0 {
					alloc = GetFileAllocatedSize(full)
				} else if logic > 0 {
					alloc = ((logic + clusterSize - 1) / clusterSize) * clusterSize
				}
			}
			var attr *Attribution
			if ae != nil {
				attr = ae.MatchSinglePathForFS(full, isDir, maxInt64(alloc, logic), volFS)
			}
			out = append(out, BrowseEntry{
				Name:        name,
				FullPath:    full,
				IsDir:       isDir,
				Flags:       flags,
				LogicalSize: logic,
				AllocSize:   alloc,
				ModTime:     modSec,
				Attr:        attr,
			})
		}
		if err := findNextFileNativeW(handle, &fd); err != nil {
			break
		}
	}
	return out, nil
}

func listWSLDirectory(ctx context.Context, target ScanTarget, dirPath string, ae *AttributionEngine) ([]BrowseEntry, error) {
	if strings.TrimSpace(target.Distro) == "" {
		return nil, errors.New("missing WSL distro name")
	}
	// GNU find -printf 以 \0 分隔记录，100% 安全处理含空格、换行或特殊符号的文件名
	cmd := exec.CommandContext(
		ctx,
		"wsl.exe", "-d", target.Distro, "-e",
		"find", dirPath, "-maxdepth", "1", "-mindepth", "1",
		"-printf", `%y\t%s\t%b\t%T@\t%f\0`,
	)
	hideWinConsole(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil && stdout.Len() == 0 {
		// 兼容精简发行版（如 BusyBox find 不支持 -printf）
		return listWSLDirectoryFallback(ctx, target, dirPath, ae)
	}

	raw := stdout.Bytes()
	records := bytes.Split(raw, []byte{0})
	out := make([]BrowseEntry, 0, len(records))
	for _, rec := range records {
		if len(rec) == 0 {
			continue
		}
		parts := bytes.SplitN(rec, []byte{'\t'}, 5)
		if len(parts) < 5 {
			continue
		}
		ftype := string(parts[0])
		sizeBytes, _ := strconv.ParseInt(string(parts[1]), 10, 64)
		blocks512, _ := strconv.ParseInt(string(parts[2]), 10, 64)
		mtimeStr := string(parts[3])
		if dot := strings.IndexByte(mtimeStr, '.'); dot >= 0 {
			mtimeStr = mtimeStr[:dot]
		}
		modSec, _ := strconv.ParseInt(mtimeStr, 10, 64)
		name := string(parts[4])
		if name == "" || name == "." || name == ".." {
			continue
		}

		isDir := ftype == "d"
		var flags uint16
		if isDir {
			flags |= FlagDir
		}
		if ftype == "l" {
			flags |= FlagReparse
		}
		if strings.HasPrefix(name, ".") {
			flags |= FlagHidden
		}
		alloc := blocks512 * 512
		if isDir {
			sizeBytes = 0
			alloc = 0
		} else if alloc <= 0 && sizeBytes > 0 {
			alloc = sizeBytes
		}
		full := path.Join(dirPath, name)
		var attr *Attribution
		if ae != nil {
			attr = ae.MatchSinglePath(full, isDir, maxInt64(alloc, sizeBytes))
		}
		out = append(out, BrowseEntry{
			Name:        name,
			FullPath:    full,
			IsDir:       isDir,
			Flags:       flags,
			LogicalSize: sizeBytes,
			AllocSize:   alloc,
			ModTime:     modSec,
			Attr:        attr,
		})
	}
	return out, nil
}

func listWSLDirectoryFallback(ctx context.Context, target ScanTarget, dirPath string, ae *AttributionEngine) ([]BrowseEntry, error) {
	script := `cd -- "$1" 2>/dev/null || exit 1
for f in * .[!.]* ..?*; do
  [ -e "$f" ] || [ -L "$f" ] || continue
  t="f"
  [ -L "$f" ] && t="l" || { [ -d "$f" ] && t="d"; }
  sz=$(stat -c '%s' -- "$f" 2>/dev/null || echo 0)
  mt=$(stat -c '%Y' -- "$f" 2>/dev/null || echo 0)
  printf '%s\t%s\t%s\t%s\0' "$t" "$sz" "$mt" "$f"
done`
	cmd := exec.CommandContext(ctx, "wsl.exe", "-d", target.Distro, "-e", "sh", "-c", script, "_", dirPath)
	hideWinConsole(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil && stdout.Len() == 0 {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("list WSL %s: %s", dirPath, msg)
	}
	records := bytes.Split(stdout.Bytes(), []byte{0})
	out := make([]BrowseEntry, 0, len(records))
	for _, rec := range records {
		if len(rec) == 0 {
			continue
		}
		parts := bytes.SplitN(rec, []byte{'\t'}, 4)
		if len(parts) < 4 {
			continue
		}
		ftype := string(parts[0])
		sz, _ := strconv.ParseInt(string(parts[1]), 10, 64)
		mt, _ := strconv.ParseInt(string(parts[2]), 10, 64)
		name := string(parts[3])
		if name == "" || name == "." || name == ".." {
			continue
		}
		isDir := ftype == "d"
		var flags uint16
		if isDir {
			flags |= FlagDir
			sz = 0
		}
		if ftype == "l" {
			flags |= FlagReparse
		}
		if strings.HasPrefix(name, ".") {
			flags |= FlagHidden
		}
		full := path.Join(dirPath, name)
		var attr *Attribution
		if ae != nil {
			attr = ae.MatchSinglePath(full, isDir, sz)
		}
		out = append(out, BrowseEntry{
			Name:        name,
			FullPath:    full,
			IsDir:       isDir,
			Flags:       flags,
			LogicalSize: sz,
			AllocSize:   sz,
			ModTime:     mt,
			Attr:        attr,
		})
	}
	return out, nil
}

// OpenItemDefault 使用 Windows 默认关联应用打开目标文件或目录（支持 WSL UNC 映射）
func OpenItemDefault(target ScanTarget, fullPath string) error {
	winPath := fullPath
	if target.Kind == TargetWSL {
		winPath = WSLPathToUNC(target.Distro, fullPath)
		if winPath == "" {
			return ErrWSLWindowsPath
		}
	}
	if strings.TrimSpace(winPath) == "" {
		return errors.New("empty path")
	}
	verbPtr, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(winPath)
	if err != nil {
		return err
	}
	ret, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(filePtr)),
		0,
		0,
		1, // SW_SHOWNORMAL
	)
	if ret <= 32 {
		return fmt.Errorf("ShellExecuteW open failed (%d): %w", ret, callErr)
	}
	return nil
}

// CreateFolder 在指定目录内创建新文件夹（支持 Windows 与 WSL；WSL 保留合法前导/尾随空格与反斜杠）
func CreateFolder(ctx context.Context, target ScanTarget, parentDir, name string) (string, error) {
	isWSL := target.Kind == TargetWSL
	if err := ValidateEntryName(name, isWSL); err != nil {
		return "", err
	}
	parent := NormalizeBrowsePath(target, parentDir)

	if isWSL {
		if strings.TrimSpace(target.Distro) == "" {
			return "", errors.New("missing WSL distro name")
		}
		newPath := joinWSLPath(parent, name)
		cmd := exec.CommandContext(ctx, "wsl.exe", "-d", target.Distro, "-e", "mkdir", "--", newPath)
		hideWinConsole(cmd)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg != "" {
				return "", errors.New(msg)
			}
			return "", err
		}
		return newPath, nil
	}

	cleanName := strings.TrimSpace(name)
	newPath := filepath.Join(parent, cleanName)
	if err := os.Mkdir(newPath, 0o755); err != nil {
		return "", err
	}
	return newPath, nil
}

// RenameItem 重命名单个文件或文件夹（支持 Windows 与 WSL；WSL 使用 mv -n -T 并前置检测已存在目标，绝不意外移入同名目录）
func RenameItem(ctx context.Context, target ScanTarget, fullPath, newName string) (string, error) {
	isWSL := target.Kind == TargetWSL
	if IsProtectedPathForFS(fullPath, isWSL, resolveEffectiveFileSystem(target, fullPath)) {
		return "", ErrProtectedSystemPath
	}
	if err := ValidateEntryName(newName, isWSL); err != nil {
		return "", err
	}

	if isWSL {
		if strings.TrimSpace(target.Distro) == "" {
			return "", errors.New("missing WSL distro name")
		}
		norm := NormalizeBrowsePath(target, fullPath)
		newPath := joinWSLPath(path.Dir(norm), newName)
		if newPath == norm {
			return norm, nil
		}
		// 严格前置检测目标是否已存在（含符号链接/目录），并用 mv -n -T 杜绝同名目录变成“移动到子目录”
		script := `if [ -e "$2" ] || [ -L "$2" ]; then echo "target already exists" >&2; exit 17; fi; mv -n -T -- "$1" "$2"`
		cmd := exec.CommandContext(ctx, "wsl.exe", "-d", target.Distro, "-e", "sh", "-c", script, "_", norm, newPath)
		hideWinConsole(cmd)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg != "" {
				return "", errors.New(msg)
			}
			return "", err
		}
		return newPath, nil
	}

	cleanName := strings.TrimSpace(newName)
	norm := NormalizeBrowsePath(target, fullPath)
	newPath := filepath.Join(filepath.Dir(norm), cleanName)
	if strings.EqualFold(newPath, norm) && newPath == norm {
		return norm, nil
	}
	if err := os.Rename(norm, newPath); err != nil {
		return "", err
	}
	return newPath, nil
}

func joinWSLPath(parent, name string) string {
	if parent == "" || parent == "/" {
		return "/" + name
	}
	return strings.TrimRight(parent, "/") + "/" + name
}
