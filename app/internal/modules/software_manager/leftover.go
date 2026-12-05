package softwaremgr

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
)

// 通用系统目录与高危通用文件夹名，严禁作为卸载残留目录命中或清理。
var protectedFolderTokens = map[string]bool{
	"windows": true, "system32": true, "syswow64": true, "winsxs": true,
	"program files": true, "program files (x86)": true, "programdata": true,
	"common files": true, "common": true, "users": true, "public": true, "default": true,
	"appdata": true, "local": true, "roaming": true, "locallow": true,
	"temp": true, "tmp": true, "cache": true, "caches": true, "logs": true, "log": true,
	"packages": true, "programs": true, "desktop": true, "documents": true, "downloads": true,
	"pictures": true, "videos": true, "music": true, "bin": true, "lib": true, "data": true,
	"app": true, "apps": true, "bin64": true, "shared": true, "runtime": true, "runtimes": true,
	"microsoft": true, "windowsapps": true, "systemapps": true, "drivers": true,
	"agent_deck": true, "agentdeck": true, "agent_deck_dev": true,
}

// 通用大厂商或生态根名称，不能仅凭厂商名直接清理顶层目录或顶层注册表键。
var genericVendorTokens = map[string]bool{
	"microsoft": true, "microsoft corporation": true, "windows": true,
	"google": true, "google llc": true, "google inc": true,
	"apple": true, "apple inc": true,
	"adobe": true, "adobe inc": true, "adobe systems": true,
	"intel": true, "intel corporation": true,
	"nvidia": true, "nvidia corporation": true,
	"amd": true, "advanced micro devices": true,
	"realtek": true, "oracle": true, "jetbrains": true,
	"mozilla": true, "valve": true, "tencent": true, "bytedance": true, "alibaba": true,
	"python": true, "nodejs": true, "node": true, "git": true, "gnu": true, "apache": true,
	"unknown": true, "default": true, "inc": true, "llc": true, "corp": true, "ltd": true,
}

// IsProtectedFilePath 判断给定路径是否属于系统或用户核心受保护路径（严禁删除）。
func IsProtectedFilePath(raw string) bool {
	norm := NormalizeCleanWinPath(raw)
	if norm == "" || len(norm) <= 3 {
		return true
	}
	if strings.HasPrefix(norm, `\\`) {
		return true
	}
	// 保护盘符根一级核心系统目录
	if len(norm) >= 3 && norm[1] == ':' && norm[2] == '\\' {
		rest := norm[3:]
		segs := strings.Split(rest, `\`)
		if len(segs) == 0 || segs[0] == "" {
			return true
		}
		first := segs[0]
		if first == "windows" || first == "$recycle.bin" || first == "system volume information" || first == "recovery" || first == "boot" || first == "efi" {
			return true
		}
		// 仅位于容器根本身（如 C:\Program Files、C:\Users\name、C:\Users\name\AppData\Local）严禁删除
		if len(segs) == 1 && protectedFolderTokens[first] {
			return true
		}
		if first == "users" {
			// C:\Users\<user> 或 C:\Users\<user>\AppData / AppData\Local / AppData\Roaming / Desktop / Documents / Downloads
			if len(segs) <= 2 {
				return true
			}
			if len(segs) == 3 && protectedFolderTokens[segs[2]] {
				return true
			}
			if len(segs) == 4 && segs[2] == "appdata" && protectedFolderTokens[segs[3]] {
				return true
			}
			if len(segs) == 5 && segs[2] == "appdata" && segs[3] == "local" && protectedFolderTokens[segs[4]] {
				return true
			}
		}
		if (first == "program files" || first == "program files (x86)") && len(segs) == 2 && protectedFolderTokens[segs[1]] {
			return true
		}
		if first == "programdata" && len(segs) == 2 && protectedFolderTokens[segs[1]] {
			return true
		}
	}
	base := strings.ToLower(filepath.Base(norm))
	if base == "agent_deck" || base == "agentdeck" || base == "agent_deck_dev" {
		return true
	}
	return false
}

// IsProtectedRegistryPath 校验注册表路径是否允许作为残留删除目标（严格白名单）。
func IsProtectedRegistryPath(root, subPath string) bool {
	r := strings.ToUpper(strings.TrimSpace(root))
	if r != "HKCU" && r != "HKLM" {
		return true
	}
	p := strings.Trim(strings.ReplaceAll(strings.TrimSpace(subPath), "/", `\`), `\`)
	low := strings.ToLower(p)
	if low == "" {
		return true
	}
	// 允许两类白名单子树：Uninstall 的具体子键，或 Software 下的具体软件子键
	allowedParents := []string{
		`software\microsoft\windows\currentversion\uninstall\`,
		`software\wow6432node\microsoft\windows\currentversion\uninstall\`,
		`software\`,
	}
	matchedPrefix := ""
	for _, pref := range allowedParents {
		if strings.HasPrefix(low, pref) {
			matchedPrefix = pref
			break
		}
	}
	if matchedPrefix == "" {
		return true
	}
	tail := strings.Trim(low[len(matchedPrefix):], `\`)
	if tail == "" {
		return true
	}
	// 如果是 Software\<first> 直接一级键，必须确保不是系统/大厂商通用根
	if matchedPrefix == `software\` {
		segs := strings.Split(tail, `\`)
		if len(segs) == 1 {
			if segs[0] == "microsoft" || segs[0] == "classes" || segs[0] == "policies" || segs[0] == "clients" ||
				segs[0] == "registeredapplications" || segs[0] == "wow6432node" || genericVendorTokens[segs[0]] || protectedFolderTokens[segs[0]] {
				return true
			}
		}
		if len(segs) >= 2 && segs[0] == "wow6432node" {
			if len(segs) == 2 && (genericVendorTokens[segs[1]] || protectedFolderTokens[segs[1]] || segs[1] == "microsoft" || segs[1] == "classes" || segs[1] == "policies") {
				return true
			}
		}
		if strings.HasPrefix(tail, `microsoft\windows`) || strings.HasPrefix(tail, `wow6432node\microsoft\windows`) {
			// Uninstall 子键已由前两个白名单覆盖，此处严禁删除其他 Microsoft\Windows 系统键
			return true
		}
	}
	return false
}

// AppNameTokens 提取某款软件用于残留匹配的安全名称特征集（按精确度分层，避免短词误伤）。
type AppNameTokens struct {
	ExactNames   map[string]bool // 完整名与去版本短名（小写）
	CompactNames map[string]bool // 紧凑字母数字名（>=5 字符）
	VendorNames  map[string]bool // 非通用厂商名（小写）
	InstallBase  string          // InstallLocation 末段目录名（若非通用）
	FamilyName   string          // AppX PackageFamilyName（小写）
}

// ExtractAppTokens 从软件条目构建高置信与中置信匹配令牌集。
func ExtractAppTokens(target SoftwareEntry) AppNameTokens {
	tok := AppNameTokens{
		ExactNames:   make(map[string]bool, 6),
		CompactNames: make(map[string]bool, 6),
		VendorNames:  make(map[string]bool, 3),
		FamilyName:   strings.ToLower(strings.TrimSpace(target.PackageFamilyName)),
	}

	addName := func(raw string) {
		n := strings.ToLower(strings.TrimSpace(raw))
		if len(n) < 3 || protectedFolderTokens[n] || genericVendorTokens[n] {
			return
		}
		tok.ExactNames[n] = true
		if comp := compactAlnum(n); len(comp) >= 5 && !protectedFolderTokens[comp] && !genericVendorTokens[comp] {
			tok.CompactNames[comp] = true
		}
	}

	addName(target.DisplayName)
	addName(stripVersionSuffix(target.DisplayName))

	// 括号前主名（如 "Visual Studio Code (User)" -> "Visual Studio Code"）
	if idx := strings.IndexByte(target.DisplayName, '('); idx > 2 {
		addName(target.DisplayName[:idx])
	}

	if target.InstallLocation != "" && !IsProtectedFilePath(target.InstallLocation) {
		base := strings.ToLower(strings.TrimSpace(filepath.Base(NormalizeCleanWinPath(target.InstallLocation))))
		if len(base) >= 3 && !protectedFolderTokens[base] && !genericVendorTokens[base] {
			tok.InstallBase = base
			addName(base)
		}
	}

	pub := strings.ToLower(strings.TrimSpace(target.Publisher))
	if len(pub) >= 3 && !genericVendorTokens[pub] && !protectedFolderTokens[pub] {
		tok.VendorNames[pub] = true
		// 去掉常见公司后缀（Inc. / LLC / Ltd. / Corp.）
		cleanPub := cleanVendorSuffix(pub)
		if len(cleanPub) >= 3 && !genericVendorTokens[cleanPub] && !protectedFolderTokens[cleanPub] {
			tok.VendorNames[cleanPub] = true
		}
	}
	return tok
}

func cleanVendorSuffix(pub string) string {
	s := strings.TrimSpace(strings.TrimRight(pub, "., "))
	for _, suf := range []string{" corporation", " corp", " incorporated", " inc", " llc", " ltd", " limited", " gmbh", " s.a.", " co."} {
		if strings.HasSuffix(s, suf) {
			s = strings.TrimSpace(strings.TrimRight(s[:len(s)-len(suf)], "., "))
		}
	}
	return s
}

// BuildRemainingConflictIndex 构建仍已安装的其它软件占用路径与名称索引，防止残留扫描误伤同类/同厂商共存软件。
type RemainingConflictIndex struct {
	InstallDirs map[string]bool
	ExactNames  map[string]bool
	FamilyNames map[string]bool
}

// NewRemainingConflictIndex 为仍存留软件列表建立快速防误伤冲突索引。
func NewRemainingConflictIndex(targetID string, remaining []SoftwareEntry) *RemainingConflictIndex {
	idx := &RemainingConflictIndex{
		InstallDirs: make(map[string]bool, len(remaining)),
		ExactNames:  make(map[string]bool, len(remaining)*2),
		FamilyNames: make(map[string]bool, 64),
	}
	for _, e := range remaining {
		if e.ID == targetID {
			continue
		}
		if loc := NormalizeCleanWinPath(e.InstallLocation); loc != "" {
			idx.InstallDirs[loc] = true
		}
		if n := strings.ToLower(strings.TrimSpace(e.DisplayName)); n != "" {
			idx.ExactNames[n] = true
			if s := stripVersionSuffix(n); s != "" {
				idx.ExactNames[s] = true
			}
		}
		if fam := strings.ToLower(strings.TrimSpace(e.PackageFamilyName)); fam != "" {
			idx.FamilyNames[fam] = true
		}
	}
	return idx
}

// IsTargetActiveInRemaining 判断目标软件是否仍作为正常已安装软件（非孤儿项）存在于当前列表中。
func IsTargetActiveInRemaining(target SoftwareEntry, remaining []SoftwareEntry) bool {
	targetLoc := NormalizeCleanWinPath(target.InstallLocation)
	targetReg := strings.ToLower(strings.TrimSpace(target.FullRegistryPath()))
	targetPkg := strings.ToLower(strings.TrimSpace(target.PackageFullName))
	for _, e := range remaining {
		if e.IsOrphaned {
			continue
		}
		if target.ID != "" && e.ID == target.ID {
			return true
		}
		if targetPkg != "" && strings.EqualFold(strings.TrimSpace(e.PackageFullName), targetPkg) {
			return true
		}
		if targetReg != "" && strings.EqualFold(strings.TrimSpace(e.FullRegistryPath()), targetReg) {
			return true
		}
		if targetLoc != "" && NormalizeCleanWinPath(e.InstallLocation) == targetLoc && strings.EqualFold(strings.TrimSpace(e.DisplayName), strings.TrimSpace(target.DisplayName)) {
			return true
		}
	}
	return false
}

// ConflictsWithPath 判断候选磁盘目录是否正被其它已安装软件使用（严格双向包含校验：相等、包含已装目录、或位于已装目录内部）。
func (idx *RemainingConflictIndex) ConflictsWithPath(path string) bool {
	if idx == nil {
		return false
	}
	norm := NormalizeCleanWinPath(path)
	if norm == "" {
		return false
	}
	if idx.InstallDirs[norm] {
		return true
	}
	prefix := norm + `\`
	for dir := range idx.InstallDirs {
		// 1. 候选目录是已装软件目录的祖先（禁止删除父目录）
		if strings.HasPrefix(dir, prefix) {
			return true
		}
		// 2. 候选目录位于已装软件目录内部（禁止误删共存套件的子目录）
		if strings.HasPrefix(norm, dir+`\`) {
			return true
		}
	}
	base := strings.ToLower(filepath.Base(norm))
	if idx.ExactNames[base] || idx.FamilyNames[base] {
		return true
	}
	return false
}

// MatchFolderConfidence 评估给定子目录名与目标软件的匹配置信度（参考 BCUninstaller ConfidenceGenerator）。
func MatchFolderConfidence(folderName string, tok AppNameTokens) (LeftoverConfidence, string, bool) {
	low := strings.ToLower(strings.TrimSpace(folderName))
	if len(low) < 3 || protectedFolderTokens[low] || genericVendorTokens[low] {
		return "", "", false
	}
	if tok.FamilyName != "" && low == tok.FamilyName {
		return ConfidenceHigh, "appx_package", true
	}
	if tok.ExactNames[low] {
		return ConfidenceHigh, "appdata_exact", true
	}
	if tok.InstallBase != "" && low == tok.InstallBase {
		return ConfidenceHigh, "appdata_exact", true
	}
	comp := compactAlnum(low)
	if len(comp) >= 5 && tok.CompactNames[comp] {
		return ConfidenceMedium, "appdata_compact", true
	}
	return "", "", false
}

// FinalizeLeftoverScan 对残留条目去重、按置信度与体积排序、重新生成全局唯一确定性 ID，并汇总统计。
func FinalizeLeftoverScan(res LeftoverScanResult) LeftoverScanResult {
	seen := make(map[string]bool, len(res.Items))
	dedup := make([]LeftoverItem, 0, len(res.Items))
	for _, it := range res.Items {
		key := string(it.Kind) + "|" + strings.ToLower(strings.TrimSpace(it.Path)) + "|" + strings.ToLower(it.RegistryRoot+`\`+it.RegistryPath)
		if seen[key] {
			continue
		}
		seen[key] = true
		sum := sha256.Sum256([]byte(key))
		it.ID = string(it.Kind) + "-" + hex.EncodeToString(sum[:8])
		if res.TargetStillInstalled {
			it.Protected = true
			it.Selected = false
		}
		if it.Protected {
			it.Selected = false
		}
		dedup = append(dedup, it)
	}
	// 排序：High > Medium > Low，同级按体积降序再按路径升序
	rank := func(c LeftoverConfidence) int {
		switch c {
		case ConfidenceHigh:
			return 0
		case ConfidenceMedium:
			return 1
		default:
			return 2
		}
	}
	for i := 1; i < len(dedup); i++ {
		cur := dedup[i]
		j := i - 1
		for j >= 0 && (rank(dedup[j].Confidence) > rank(cur.Confidence) ||
			(rank(dedup[j].Confidence) == rank(cur.Confidence) && dedup[j].SizeBytes < cur.SizeBytes)) {
			dedup[j+1] = dedup[j]
			j--
		}
		dedup[j+1] = cur
	}

	res.Items = dedup
	res.TotalBytes = 0
	res.HighCount = 0
	res.MediumCount = 0
	res.LowCount = 0
	for _, it := range res.Items {
		res.TotalBytes += maxInt64(0, it.SizeBytes)
		switch it.Confidence {
		case ConfidenceHigh:
			res.HighCount++
		case ConfidenceMedium:
			res.MediumCount++
		default:
			res.LowCount++
		}
	}
	return res
}
