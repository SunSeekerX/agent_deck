package disklens

import (
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// RecycleBinEntryInfo 保存 Windows 回收站 $Ixxxxxx 元数据文件中解析出的原始路径、原始大小与删除时间。
type RecycleBinEntryInfo struct {
	OriginalPath string
	OriginalSize int64
	DeletedAt    time.Time
}

// ParseRecycleBinInfoBytes 解析 Windows 回收站 $Ixxxxxx 二进制元数据头（同时兼容 Vista/7/8 v1 与 Win10/11 v2 格式）。
func ParseRecycleBinInfoBytes(raw []byte) (RecycleBinEntryInfo, bool) {
	if len(raw) < 28 {
		return RecycleBinEntryInfo{}, false
	}
	version := binary.LittleEndian.Uint64(raw[0:8])
	origSize := int64(binary.LittleEndian.Uint64(raw[8:16]))
	deletedFT := binary.LittleEndian.Uint64(raw[16:24])

	if origSize < 0 || deletedFT <= 116444736000000000 || deletedFT > 2650467743999999999 {
		return RecycleBinEntryInfo{}, false
	}
	var data []byte
	switch version {
	case 1:
		if len(raw) != 544 {
			return RecycleBinEntryInfo{}, false
		}
		data = raw[24:]
	case 2:
		count := binary.LittleEndian.Uint32(raw[24:28])
		if count < 2 || count > 32768 || int(count)*2 != len(raw)-28 {
			return RecycleBinEntryInfo{}, false
		}
		data = raw[28:]
	default:
		return RecycleBinEntryInfo{}, false
	}
	units := make([]uint16, 0, len(data)/2)
	terminated := false
	for i := 0; i < len(data); i += 2 {
		v := binary.LittleEndian.Uint16(data[i:])
		if v == 0 {
			if version == 2 && i+2 != len(data) {
				return RecycleBinEntryInfo{}, false
			}
			terminated = true
			break
		}
		if v < 32 {
			return RecycleBinEntryInfo{}, false
		}
		units = append(units, v)
	}
	if !terminated {
		return RecycleBinEntryInfo{}, false
	}
	origPath := string(utf16.Decode(units))
	if !filepath.IsAbs(origPath) || filepath.Base(origPath) == "\\" || strings.ContainsRune(origPath, '\uFFFD') {
		return RecycleBinEntryInfo{}, false
	}
	for _, part := range strings.FieldsFunc(origPath, func(r rune) bool { return r == '\\' || r == '/' }) {
		if part == ".." || part == "." {
			return RecycleBinEntryInfo{}, false
		}
	}

	var deletedAt time.Time
	const winEpochDiff = 116444736000000000
	if deletedFT > winEpochDiff {
		sec := int64((deletedFT - winEpochDiff) / 10000000)
		nsec := int64(((deletedFT - winEpochDiff) % 10000000) * 100)
		deletedAt = time.Unix(sec, nsec)
	}

	return RecycleBinEntryInfo{
		OriginalPath: origPath,
		OriginalSize: origSize,
		DeletedAt:    deletedAt,
	}, true
}

// isWindowsSIDFolderName 严格校验 Windows 回收站按用户划分的 SID 目录名（如 S-1-5-21-...、S-1-5-18、S-1-12-1-...），
// 严格遵循 Windows SID 规范：Revision=1，48-bit Identifier Authority，1..15 个 32-bit SubAuthority（无前导零）。
func isWindowsSIDFolderName(seg string) bool {
	if len(seg) < 7 {
		return false
	}
	if (seg[0] != 'S' && seg[0] != 's') || seg[1] != '-' || seg[2] != '1' || seg[3] != '-' {
		return false
	}
	parts := strings.Split(seg[4:], "-")
	// 至少包含 1 个 IdentifierAuthority + 1 个 SubAuthority，且 SubAuthority 上限为 Windows SID_MAX_SUB_AUTHORITIES (15)
	if len(parts) < 2 || len(parts) > 16 {
		return false
	}
	isCleanDecimal := func(s string) bool {
		if len(s) == 0 || (len(s) > 1 && s[0] == '0') {
			return false
		}
		for i := 0; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				return false
			}
		}
		return true
	}
	// IdentifierAuthority 为 48 位无符号整数（0 .. 2^48-1）
	if !isCleanDecimal(parts[0]) {
		return false
	}
	auth, err := strconv.ParseUint(parts[0], 10, 64)
	if err != nil || auth > (uint64(1)<<48)-1 {
		return false
	}
	// 每个 SubAuthority 严格为 32 位无符号整数（0 .. 4294967295）
	for _, sub := range parts[1:] {
		if !isCleanDecimal(sub) {
			return false
		}
		if _, err := strconv.ParseUint(sub, 10, 32); err != nil {
			return false
		}
	}
	return true
}

// isRecycleBinItemName 严格校验 Windows Shell32 生成的回收站配对文件名（$Ixxxxxx[.ext] / $Rxxxxxx[.ext]，
// 主名必须为恰好 6 位 ASCII 字母数字），避免误伤普通以 $R/$I 开头的用户文件。
func isRecycleBinItemName(name string, kind byte) bool {
	if len(name) < 8 || name[0] != '$' {
		return false
	}
	c1 := name[1]
	if c1 >= 'A' && c1 <= 'Z' {
		c1 += 'a' - 'A'
	}
	if c1 != kind {
		return false
	}
	stem := name[2:]
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	if len(stem) != 6 {
		return false
	}
	for i := 0; i < len(stem); i++ {
		c := stem[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

// parseLocalRecycleBinPath 仅解析本机盘符卷根下的 $RECYCLE.BIN\<SID>\<entry>（兼容 \\?\C:\... 扩展前缀，严格拒绝 UNC 网络共享）。
func parseLocalRecycleBinPath(fullPath string) (dirPrefix string, baseName string, ok bool) {
	p := strings.TrimSpace(fullPath)
	if p == "" {
		return "", "", false
	}
	p = strings.ReplaceAll(p, "/", `\`)
	extPrefix := ""
	low := strings.ToLower(p)
	// 严格拒绝任何 UNC 路径（包括 \\server\$RECYCLE.BIN\... 与 \\?\UNC\...）
	if strings.HasPrefix(low, `\\?\unc\`) || strings.HasPrefix(low, `\\.\unc\`) || strings.HasPrefix(low, `\??\unc\`) {
		return "", "", false
	}
	if strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `\\.\`) || strings.HasPrefix(p, `\??\`) {
		extPrefix = p[:4]
		p = p[4:]
	}
	if strings.HasPrefix(p, `\\`) {
		return "", "", false
	}
	clean := filepath.Clean(p)
	segs := splitCleanSegments(clean, '\\')
	if len(segs) != 4 {
		return "", "", false
	}
	// 第一段必须是合法本地盘符（如 C: / D:），杜绝把 UNC 主机名或相对目录误当卷根
	drive := segs[0]
	if len(drive) != 2 || drive[1] != ':' || !((drive[0] >= 'A' && drive[0] <= 'Z') || (drive[0] >= 'a' && drive[0] <= 'z')) {
		return "", "", false
	}
	if !strings.EqualFold(segs[1], "$recycle.bin") || !isWindowsSIDFolderName(segs[2]) {
		return "", "", false
	}
	return extPrefix + drive + `\` + segs[1] + `\` + segs[2], segs[3], true
}

// RecycleBinInfoPathForEntry 将 Windows 回收站内的 $Ixxxxxx 或 $Rxxxxxx 路径映射为对应的 $Ixxxxxx 元数据文件路径。
func RecycleBinInfoPathForEntry(fullPath string) (string, bool) {
	dir, base, ok := parseLocalRecycleBinPath(fullPath)
	if !ok {
		return "", false
	}
	if isRecycleBinItemName(base, 'i') {
		return dir + `\` + base, true
	}
	if isRecycleBinItemName(base, 'r') {
		return dir + `\` + "$I" + base[2:], true
	}
	return "", false
}

// RecycleBinCompanionPath 返回回收站 $Rxxxxxx 或 $Ixxxxxx 条目对应的配对另一半路径（$R -> $I，$I -> $R）。
func RecycleBinCompanionPath(fullPath string) (string, bool) {
	dir, base, ok := parseLocalRecycleBinPath(fullPath)
	if !ok {
		return "", false
	}
	if isRecycleBinItemName(base, 'r') {
		return dir + `\` + "$I" + base[2:], true
	}
	if isRecycleBinItemName(base, 'i') {
		return dir + `\` + "$R" + base[2:], true
	}
	return "", false
}

// isValidRecycleBinInfoContent 核验指定磁盘文件是非目录、非符号链接且满足有效 $I 二进制头格式的文件。
func isValidRecycleBinInfoContent(filePath string) bool {
	_, ok := readRecycleInfo(filePath)
	return ok
}

func readRecycleInfo(filePath string) (RecycleBinEntryInfo, bool) {
	st, err := os.Lstat(filePath)
	if err != nil || !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 || st.Size() < 28 || st.Size() > 64*1024 {
		return RecycleBinEntryInfo{}, false
	}
	f, err := os.Open(filePath)
	if err != nil {
		return RecycleBinEntryInfo{}, false
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return RecycleBinEntryInfo{}, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, 64*1024+1))
	if err != nil {
		return RecycleBinEntryInfo{}, false
	}
	return ParseRecycleBinInfoBytes(raw)
}

// IsValidRecycleBinInfoFile 核验指定路径确实是本地回收站内有效的非目录 $Ixxxxxx 元数据文件且二进制头可完整解析。
func IsValidRecycleBinInfoFile(fullPath string) bool {
	dir, base, ok := parseLocalRecycleBinPath(fullPath)
	if !ok || !isRecycleBinItemName(base, 'i') {
		return false
	}
	return isValidRecycleBinInfoContent(dir + `\` + base)
}

// LookupRecycleBinOriginalInfo 读取对应的 $Ixxxxxx 元数据文件并返回回收站条目的原始路径与删除时间（受 64 KB 上限保护）。
func LookupRecycleBinOriginalInfo(fullPath string) (RecycleBinEntryInfo, bool) {
	infoPath, ok := RecycleBinInfoPathForEntry(fullPath)
	if !ok {
		return RecycleBinEntryInfo{}, false
	}
	return readRecycleInfo(infoPath)
}
