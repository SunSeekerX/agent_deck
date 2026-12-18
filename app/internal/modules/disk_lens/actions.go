package disklens

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// ErrProtectedSystemPath 表示试图删除受系统硬锁保护的操作系统核心目录或卷根
var ErrProtectedSystemPath = errors.New("protected system path cannot be deleted")

// ErrTargetIdentityMismatch 表示目标路径在确认删除与实际执行之间已被重命名或替换为其他文件/目录
var ErrTargetIdentityMismatch = errors.New("target file or directory changed after confirmation; deletion aborted to prevent data loss")

var ErrWSLWindowsPath = errors.New("this Linux filename cannot be represented safely by Windows Shell; use the built-in file operations")

// DeleteTargetIdentity 绑定用户确认删除时刻的磁盘对象身份，防止排队或延迟删除期间目标被替换导致误删新文件。
type DeleteTargetIdentity struct {
	Valid          bool
	Missing        bool // 采集时目标已不存在；若执行时原路径出现新文件则必须拒删
	CaptureErr     bool // 采集身份失败（如权限/WSL异常）；严格模式下拒绝回退到无身份校验删除
	IsWSL          bool
	VolumeSerial   uint32
	FileIndex      uint64
	CreationTimeNS int64
	WSLDevice      uint64
	WSLInode       uint64
	WSLBirthSec    int64
	WSLBirthNS     uint32
	WSLKind        uint16
	IsDir          bool
	IsReparse      bool
}

// DeleteProgress 描述单次或批量删除过程中的实时进度快照。
type DeleteProgress struct {
	ItemsTotal    int // 待删顶层目标总数
	ItemsRecycled int
	ItemsDone     int    // 已完成顶层目标数
	FilesDeleted  uint64 // 已删除文件总数
	DirsDeleted   uint64 // 已删除目录总数
	BytesFreed    int64  // 实际释放的物理磁盘字节总数（硬链接仍有存活副本或移入回收站时计 0）
	CurrentPath   string // 当前正在处理的路径
	Permanent     bool   // 是否永久删除
	ElapsedMs     int64  // 已耗时（毫秒）
}

// DeleteItemResult 描述批量删除中单个顶层目标的精确执行结果与部分变更统计。
type DeleteItemResult struct {
	Err          error
	Started      bool   // 该顶层项是否已实际开始执行删除
	Removed      bool   // 该顶层项是否已从磁盘完全移除
	DeletedFiles uint64 // 该顶层项下已删除的文件数
	DeletedDirs  uint64 // 该顶层项下已删除的目录数
	FreedBytes   int64  // 该顶层项实际释放的物理字节数
}

// DeleteOptions 控制删除并发度、实时进度回调与目标身份防替换校验。
type DeleteOptions struct {
	Workers            int
	OnProgress         func(DeleteProgress)
	ExpectedIdentities []*DeleteTargetIdentity
	RequireIdentity    bool // 为 true 时，身份缺失、未采集成功或为 Missing 但路径已出现新文件一律返回 ErrTargetIdentityMismatch，绝不降级盲删
}

// CheckDeleteSafety 在执行任何删除前进行硬防呆校验，杜绝系统盘根、NTFS 内核元数据、Windows/System32 或 WSL /usr /etc 误删
func CheckDeleteSafety(tree *ScanTree, idx uint32) (fullPath string, safety SafetyLevel, err error) {
	if tree == nil || idx == 0 || int(idx) >= len(tree.Nodes) {
		return "", SafetySystem, ErrProtectedSystemPath
	}
	fullPath = tree.FullPath(idx)
	if tree.Nodes[idx].Flags&FlagMetadata != 0 {
		return fullPath, SafetySystem, ErrProtectedSystemPath
	}
	attr := tree.NodeAttr(idx)
	if err := CheckDeletePathSafety(tree.Target, fullPath, attr); err != nil {
		return fullPath, SafetySystem, err
	}
	if attr != nil {
		safety = attr.Safety
	}
	return fullPath, safety, nil
}

// CheckDeletePathSafety 对任意给定路径（供文件浏览模式与已分析树共用）执行系统硬保护校验（支持卷文件系统感知）
func CheckDeletePathSafety(target ScanTarget, fullPath string, attr *Attribution) error {
	if IsProtectedPathForFS(fullPath, target.Kind == TargetWSL, target.FileSystem) {
		return ErrProtectedSystemPath
	}
	if attr != nil && attr.Safety == SafetySystem {
		return ErrProtectedSystemPath
	}
	return nil
}

// IsProtectedPath 判断给定路径是否属于绝对禁止直接删除的系统关键根路径（未知文件系统时保守保护 NTFS 元文件）
func IsProtectedPath(rawPath string, isWSL bool) bool {
	return IsProtectedPathForFS(rawPath, isWSL, "")
}

// IsProtectedPathForFS 结合卷文件系统类型判断路径是否受系统硬保护；自动规范化 \\?\、\\.\、\??\ 等 Windows 扩展路径前缀。
func IsProtectedPathForFS(rawPath string, isWSL bool, fileSystem string) bool {
	if isWSL {
		if rawPath == "" {
			return true
		}
		// Linux/WSL 合法文件名可包含反斜杠与尾随空格，不可做 TrimSpace 或将 \ 替换为 /
		clean := path.Clean(rawPath)
		if clean == "/" || clean == "." {
			return true
		}
		protectedWSL := []string{
			"/bin", "/sbin", "/usr", "/lib", "/lib64", "/lib32",
			"/etc", "/boot", "/dev", "/proc", "/sys", "/run",
			"/var", "/home", "/root", "/mnt", "/opt",
		}
		for _, prot := range protectedWSL {
			if clean == prot {
				return true
			}
		}
		// 禁止直接删除 /home/<user> 整个用户主目录
		if strings.HasPrefix(clean, "/home/") && strings.Count(strings.Trim(clean, "/"), "/") == 1 {
			return true
		}
		return false
	}

	clean := normalizeWinPathForProtection(rawPath)
	if clean == "" {
		return true
	}
	// 提取卷相对路径（支持普通盘符 C:\、卷 GUID \\?\Volume{GUID}\、设备路径 HarddiskVolumeN 及管理共享 \\host\C$ / \\host\ADMIN$）
	rel, isRoot := extractWinVolumeRelativePath(clean)
	if isRoot {
		return true
	}
	protectedWin := []string{
		"",
		`\windows`,
		`\windows\system32`,
		`\windows\syswow64`,
		`\windows\winsxs`,
		`\windows\installer`,
		`\windows\boot`,
		`\program files`,
		`\program files (x86)`,
		`\programdata`,
		`\users`,
		`\system volume information`,
		`\recovery`,
		`\boot`,
		`\efi`,
	}
	for _, prot := range protectedWin {
		if rel == prot {
			return true
		}
	}

	fsTrim := strings.TrimSpace(fileSystem)
	isNTFSOrUnknown := fsTrim == "" || strings.EqualFold(fsTrim, "NTFS")
	segs := splitCleanSegments(rel, '\\')
	if isNTFSOrUnknown && len(segs) >= 1 {
		switch segs[0] {
		case "$extend":
			// 禁止删除 NTFS $Extend 元数据目录及其全部子项（如 $UsnJrnl / $RmMetadata / $TxfLog）
			return true
		case "$mft", "$mftmirr", "$logfile", "$volume", "$attrdef", "$bitmap", "$boot", "$badclus", "$secure", "$upcase":
			if len(segs) == 1 {
				return true
			}
		}
	}

	// 禁止直接删除 C:\Users\<name> 或 C:\Users\<name>\AppData 整棵根目录
	if len(segs) == 2 && segs[0] == "users" {
		return true
	}
	if len(segs) == 3 && segs[0] == "users" && segs[2] == "appdata" {
		return true
	}
	if len(segs) == 4 && segs[0] == "users" && segs[2] == "appdata" &&
		(segs[3] == "local" || segs[3] == "roaming" || segs[3] == "locallow") {
		return true
	}
	return false
}

// normalizeWinPathForProtection 剥离 \\?\、\\.\、\??\ 等 Windows 扩展路径前缀并规范化为小写反斜杠路径。
func normalizeWinPathForProtection(rawPath string) string {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return ""
	}
	p = strings.ReplaceAll(p, "/", `\`)
	for {
		low := strings.ToLower(p)
		switch {
		case strings.HasPrefix(low, `\\?\unc\`):
			p = `\\` + p[8:]
		case strings.HasPrefix(low, `\\.\unc\`):
			p = `\\` + p[8:]
		case strings.HasPrefix(low, `\??\unc\`):
			p = `\\` + p[8:]
		case strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `\\.\`) || strings.HasPrefix(p, `\??\`):
			p = p[4:]
		default:
			goto donePrefix
		}
	}
donePrefix:
	if p == "" {
		return ""
	}
	return strings.ToLower(strings.TrimRight(filepath.Clean(p), `\`))
}

// extractWinVolumeRelativePath 从规范化小写 Windows 路径中剥离卷根/卷 GUID/管理共享前缀，
// 返回以 '\' 开头的卷相对路径；若路径本身就是卷根或管理共享根，返回 isRoot=true。
func extractWinVolumeRelativePath(clean string) (rel string, isRoot bool) {
	if clean == "" {
		return "", true
	}
	// 1. 盘符路径：c: 或 c:\...
	if len(clean) >= 2 && clean[0] >= 'a' && clean[0] <= 'z' && clean[1] == ':' {
		if len(clean) == 2 {
			return "", true
		}
		return clean[2:], false
	}
	// 2. 卷 GUID 路径：volume{xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx}[\...]
	if strings.HasPrefix(clean, "volume{") {
		if end := strings.IndexByte(clean, '}'); end > 7 {
			rest := clean[end+1:]
			if rest == "" {
				return "", true
			}
			return rest, false
		}
		return "", true
	}
	// 3. 原生设备卷路径：harddiskvolumeN[\...] 或 device\harddiskvolumeN[\...]
	trimmedDev := strings.TrimPrefix(clean, `device\`)
	if strings.HasPrefix(trimmedDev, "harddiskvolume") {
		if slash := strings.IndexByte(trimmedDev, '\\'); slash < 0 {
			return "", true
		} else {
			return trimmedDev[slash:], false
		}
	}
	// 4. UNC 管理共享：\\<host>\c$[\...] 或 \\<host>\admin$[\...]
	if strings.HasPrefix(clean, `\\`) {
		parts := strings.Split(clean[2:], `\`)
		if len(parts) < 2 || parts[0] == "" {
			return "", true
		}
		share := parts[1]
		if share == "admin$" {
			if len(parts) == 2 {
				return `\windows`, false
			}
			return `\windows\` + strings.Join(parts[2:], `\`), false
		}
		if len(share) == 2 && share[0] >= 'a' && share[0] <= 'z' && share[1] == '$' {
			if len(parts) == 2 {
				return "", true
			}
			return `\` + strings.Join(parts[2:], `\`), false
		}
		// 普通网络共享目录（非管理共享）按共享下路径保留
		if len(parts) == 2 {
			return clean, false
		}
		return clean, false
	}
	return clean, false
}

// WSLPathToUNC 将 WSL Linux 路径转换为 Windows 资源管理器可直接定位的 \\wsl.localhost\<distro>\... 路径
func WSLPathToUNC(distro, linuxPath string) string {
	d := strings.TrimSpace(distro)
	if d == "" {
		return ""
	}
	clean := path.Clean(linuxPath)
	for _, segment := range strings.Split(clean, "/") {
		if strings.ContainsAny(segment, `\:*?"<>|`) || strings.HasSuffix(segment, " ") || strings.HasSuffix(segment, ".") {
			return ""
		}
		for _, r := range segment {
			if r < 32 {
				return ""
			}
		}
	}
	rel := strings.TrimPrefix(clean, "/")
	if rel == "" {
		return `\\wsl.localhost\` + d
	}
	return `\\wsl.localhost\` + d + `\` + strings.ReplaceAll(rel, "/", `\`)
}

// FormatBytes 将字节数格式化为紧凑等宽人类可读字符串（B / KB / MB / GB / TB）
func FormatBytes(b int64) string {
	if b <= 0 {
		return "0 B"
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
		tb = 1024 * gb
	)
	switch {
	case b >= tb:
		return fmt.Sprintf("%.2f TB", float64(b)/float64(tb))
	case b >= gb:
		return fmt.Sprintf("%.2f GB", float64(b)/float64(gb))
	case b >= mb:
		return fmt.Sprintf("%.1f MB", float64(b)/float64(mb))
	case b >= kb:
		return fmt.Sprintf("%.1f KB", float64(b)/float64(kb))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

// FormatCount 格式化百万级文件计数为易读形式（如 12.4K / 1.2M）
func FormatCount(n uint64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}
