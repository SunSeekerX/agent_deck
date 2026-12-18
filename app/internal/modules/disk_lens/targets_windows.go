//go:build windows

package disklens

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

var (
	kernel32DiskDLL            = windows.NewLazySystemDLL("kernel32.dll")
	procGetLogicalDriveStrings = kernel32DiskDLL.NewProc("GetLogicalDriveStringsW")
	procGetDriveTypeW          = kernel32DiskDLL.NewProc("GetDriveTypeW")
	procGetVolumeInformationW  = kernel32DiskDLL.NewProc("GetVolumeInformationW")
	procGetDiskFreeSpaceExW    = kernel32DiskDLL.NewProc("GetDiskFreeSpaceExW")
	procGetCompressedFileSizeW = kernel32DiskDLL.NewProc("GetCompressedFileSizeW")
)

const (
	driveRemovable = 2
	driveFixed     = 3
	driveRemote    = 4
	driveRAMDisk   = 6
)

// DiscoverTargets 零子进程探测本机所有 Windows 逻辑磁盘与 WSL 发行版（含 docker-desktop-data 与 ext4.vhdx 体积）
func DiscoverTargets(includeWSL bool) []ScanTarget {
	var targets []ScanTarget
	targets = append(targets, discoverWindowsDrives()...)
	if includeWSL {
		targets = append(targets, discoverWSLTargets()...)
	}
	return targets
}

// TargetForFolder 为用户选择的任意本地文件夹构建 ScanTarget
func TargetForFolder(dirPath string) ScanTarget {
	clean := filepath.Clean(strings.TrimSpace(dirPath))
	fsType := ""
	supportsMFT := false
	var total, free uint64
	if len(clean) >= 2 && clean[1] == ':' {
		root := strings.ToUpper(clean[:2]) + `\`
		_, fsType = queryVolumeInfo(root)
		_, total, free = queryDiskFreeSpace(root)
		supportsMFT = strings.EqualFold(fsType, "NTFS") && getDriveType(root) == driveFixed
	}
	used := int64(0)
	if total > free {
		used = int64(total - free)
	}
	base := filepath.Base(clean)
	if base == "" || base == `\` || base == "." {
		base = clean
	}
	return ScanTarget{
		ID:          "folder:" + WindowsDeletePath(clean),
		Kind:        TargetFolder,
		Label:       base,
		Path:        clean,
		OSFamily:    "windows11",
		FileSystem:  fsType,
		TotalBytes:  int64(total),
		FreeBytes:   int64(free),
		UsedBytes:   used,
		SupportsMFT: supportsMFT,
	}
}

func discoverWindowsDrives() []ScanTarget {
	buf := make([]uint16, 512)
	r, _, _ := procGetLogicalDriveStrings.Call(uintptr(len(buf)-1), uintptr(unsafe.Pointer(&buf[0])))
	if r == 0 || int(r) >= len(buf) {
		return nil
	}

	sysDrive := strings.ToUpper(strings.TrimSpace(os.Getenv("SystemDrive")))
	if sysDrive == "" {
		sysDrive = "C:"
	}

	var out []ScanTarget
	pos := 0
	for pos < int(r) {
		end := pos
		for end < int(r) && buf[end] != 0 {
			end++
		}
		if end == pos {
			break
		}
		root := windows.UTF16ToString(buf[pos:end])
		pos = end + 1
		if root == "" {
			continue
		}
		dtype := getDriveType(root)
		if dtype != driveFixed && dtype != driveRemovable && dtype != driveRemote && dtype != driveRAMDisk {
			continue
		}
		volName, fsType := queryVolumeInfo(root)
		_, total, free := queryDiskFreeSpace(root)
		if total == 0 && dtype != driveFixed {
			continue
		}
		driveLetter := strings.ToUpper(strings.TrimRight(root, `\`))
		label := driveLetter
		if volName != "" {
			label = fmt.Sprintf("%s (%s)", driveLetter, volName)
		}
		used := int64(0)
		if total > free {
			used = int64(total - free)
		}
		out = append(out, ScanTarget{
			ID:            "drive:" + strings.ToLower(driveLetter),
			Kind:          TargetDrive,
			Label:         label,
			Path:          driveLetter + `\`,
			OSFamily:      "windows11",
			FileSystem:    fsType,
			TotalBytes:    int64(total),
			FreeBytes:     int64(free),
			UsedBytes:     used,
			SupportsMFT:   strings.EqualFold(fsType, "NTFS") && (dtype == driveFixed || dtype == driveRemovable),
			IsSystemDrive: strings.EqualFold(driveLetter, sysDrive),
		})
	}
	return out
}

func getDriveType(root string) uint32 {
	ptr, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return 0
	}
	r, _, _ := procGetDriveTypeW.Call(uintptr(unsafe.Pointer(ptr)))
	return uint32(r)
}

func queryVolumeInfo(root string) (volName, fsName string) {
	rootPtr, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return "", ""
	}
	var volBuf [260]uint16
	var fsBuf [64]uint16
	r, _, _ := procGetVolumeInformationW.Call(
		uintptr(unsafe.Pointer(rootPtr)),
		uintptr(unsafe.Pointer(&volBuf[0])),
		uintptr(len(volBuf)),
		0, 0, 0,
		uintptr(unsafe.Pointer(&fsBuf[0])),
		uintptr(len(fsBuf)),
	)
	if r == 0 {
		return "", ""
	}
	return strings.TrimSpace(windows.UTF16ToString(volBuf[:])), strings.TrimSpace(windows.UTF16ToString(fsBuf[:]))
}

func queryDiskFreeSpace(root string) (avail, total, free uint64) {
	rootPtr, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return 0, 0, 0
	}
	r, _, _ := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(rootPtr)),
		uintptr(unsafe.Pointer(&avail)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&free)),
	)
	if r == 0 {
		return 0, 0, 0
	}
	return avail, total, free
}

// discoverWSLTargets 直接读取注册表 Lxss 枚举全部 WSL 发行版及 ext4.vhdx 物理文件大小（不唤醒休眠发行版）
func discoverWSLTargets() []ScanTarget {
	root, err := winreg.OpenKey(winreg.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Lxss`, winreg.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer root.Close()

	subkeys, err := root.ReadSubKeyNames(-1)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []ScanTarget
	for _, sk := range subkeys {
		k, err := winreg.OpenKey(root, sk, winreg.QUERY_VALUE)
		if err != nil {
			continue
		}
		name, _, _ := k.GetStringValue("DistributionName")
		basePath, _, _ := k.GetStringValue("BasePath")
		ver, _, _ := k.GetIntegerValue("Version")
		_ = k.Close()

		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true

		cleanBase := strings.TrimPrefix(strings.TrimSpace(basePath), `\\?\`)
		vhdxPath := ""
		var vhdxSize int64
		if cleanBase != "" {
			cand := filepath.Join(cleanBase, "ext4.vhdx")
			if fi, serr := os.Stat(cand); serr == nil && !fi.IsDir() {
				vhdxPath = cand
				vhdxSize = GetFileAllocatedSize(cand)
				if vhdxSize <= 0 {
					vhdxSize = fi.Size()
				}
			}
		}

		lower := strings.ToLower(name)
		isDocker := strings.HasPrefix(lower, "docker-desktop")
		osFam := "linux"
		switch {
		case strings.Contains(lower, "ubuntu"):
			osFam = "ubuntu"
		case strings.Contains(lower, "debian"):
			osFam = "debian"
		case strings.Contains(lower, "arch"):
			osFam = "arch"
		case strings.Contains(lower, "fedora"):
			osFam = "fedora"
		case strings.Contains(lower, "kali"):
			osFam = "kali"
		case strings.Contains(lower, "alpine") || isDocker:
			osFam = "alpine"
		}
		fsLabel := "ext4"
		if ver == 1 {
			fsLabel = "WSL1"
		}

		out = append(out, ScanTarget{
			ID:              "wsl:" + lower,
			Kind:            TargetWSL,
			Label:           "WSL · " + name,
			Path:            "/",
			Distro:          name,
			OSFamily:        osFam,
			FileSystem:      fsLabel,
			VHDXPath:        vhdxPath,
			VHDXPhysical:    vhdxSize,
			UsedBytes:       vhdxSize,
			IsDockerManaged: isDocker,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDockerManaged != out[j].IsDockerManaged {
			return !out[i].IsDockerManaged
		}
		return out[i].Distro < out[j].Distro
	})
	return out
}

// IsProcessElevated 判断当前进程是否已具备管理员权限
func IsProcessElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// GetFileAllocatedSize 通过 Win32 GetCompressedFileSizeW 查询文件在卷上的真实物理分配字节数（精准支持稀疏与压缩文件）
func GetFileAllocatedSize(fullPath string) int64 {
	allocated, _ := queryFileAllocatedSize(fullPath)
	return allocated
}

func queryFileAllocatedSize(fullPath string) (int64, error) {
	ptr, err := windows.UTF16PtrFromString(toLongWinPath(fullPath))
	if err != nil {
		return 0, err
	}
	var high uint32
	low, _, callErr := procGetCompressedFileSizeW.Call(uintptr(unsafe.Pointer(ptr)), uintptr(unsafe.Pointer(&high)))
	if uint32(low) == 0xFFFFFFFF && callErr != nil && callErr != windows.ERROR_SUCCESS {
		return 0, callErr
	}
	return int64(uint64(high)<<32 | uint64(uint32(low))), nil
}

// RefreshTargetCapacity 快速刷新单个 Windows 盘符或 WSL VHDX 的最新总容量/已用/剩余可用空间
func RefreshTargetCapacity(t ScanTarget) ScanTarget {
	if t.Kind == TargetWSL {
		if t.VHDXPath != "" {
			if alloc, err := queryFileAllocatedSize(t.VHDXPath); err == nil {
				t.VHDXPhysical = alloc
			}
		}
		if t.Distro != "" {
			if tot, used, free, ok := queryWSLRootCapacity(t.Distro); ok && tot > 0 {
				t.TotalBytes = tot
				t.FreeBytes = free
				t.UsedBytes = used
			}
		}
		return t
	}
	if len(t.Path) >= 2 && t.Path[1] == ':' {
		root := strings.ToUpper(t.Path[:2]) + `\`
		_, total, free := queryDiskFreeSpace(root)
		if total > 0 {
			t.TotalBytes = int64(total)
			t.FreeBytes = int64(free)
			if total >= free {
				t.UsedBytes = int64(total - free)
			} else {
				t.UsedBytes = 0
			}
		}
	}
	return t
}
