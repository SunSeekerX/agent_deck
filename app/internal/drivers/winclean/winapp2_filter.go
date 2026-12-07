package winclean

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// winapp2DenyKeywords 严苛敏感词黑名单（参考 kleaner 55+ 关键词防线），命中任一即整条丢弃。
var winapp2DenyKeywords = []string{
	"cookie", "history", "login", "password", "credential", "session", "bookmark",
	"autofill", "local storage", "indexeddb", "service worker", "network", "sync",
	"extension", "preferences", "wallet", "token", "licen", "backup", "onedrive",
	"dropbox", "drivefs", "offline", "installer", "package", "setup", "uninstall",
	"mods", "vault", "secret", "account", "identity", "cert", "saved", "profile",
	"setting", "config", "database", "registry", "defender", "antivirus", "avast",
	"kaspersky", "bitdefender", "norton", "malwarebytes", "steam", "epic", "discord",
	"chrome", "edge", "firefox", "brave", "opera", "vivaldi", "browser",
	"chat", "message", "wechat", "tencent", "telegram", "slack",
}

var winapp2SafeExts = map[string]bool{
	".log":   true,
	".tmp":   true,
	".temp":  true,
	".dmp":   true,
	".mdmp":  true,
	".etl":   true,
	".crash": true,
}

var winapp2AllowedRoots = []struct {
	prefix     string
	needsAdmin bool
}{
	{"%localappdata%\\", false},
	{"%appdata%\\", false},
	{"%locallowappdata%\\", false},
	{"%userprofile%\\appdata\\local\\", false},
	{"%userprofile%\\appdata\\roaming\\", false},
	{"%userprofile%\\appdata\\locallow\\", false},
	{"%programdata%\\", true},
	{"%commonappdata%\\", true},
}

var winapp2BlockedFirstSeg = map[string]bool{
	"microsoft": true,
	"packages":  true,
	"programs":  true,
	"temp":      true,
	"windows":   true,
}

// ParseSafeWinapp2File 读取并严格净化外部用户导入的 Winapp2.ini：
// 1) 丢弃全部含 RegKey / Warning / Default=False / ExcludeKey 的条目；
// 2) 仅放行 AppData/LocalLow/ProgramData 深度 >= 2 且首段非系统目录/通配符的纯文件缓存路径；
// 3) 仅放行末级为 cache/crash/dump/thumb/shader/temp/tmp/log 或全为安全临时扩展名的目标；
// 4) 标题或路径命中 55+ 敏感词黑名单一律拒收。
func ParseSafeWinapp2File(iniPath string) ([]Winapp2Rule, Winapp2ImportStats, error) {
	f, err := os.Open(iniPath)
	if err != nil {
		return nil, Winapp2ImportStats{}, err
	}
	defer f.Close()

	var stats Winapp2ImportStats
	var rules []Winapp2Rule

	type rawEntry struct {
		name         string
		section      string
		hasReg       bool
		hasWarning   bool
		defaultFalse bool
		hasExclude   bool
		fileKeys     []string
	}
	var cur *rawEntry

	flush := func() {
		if cur == nil {
			return
		}
		stats.TotalParsed++
		defer func() { cur = nil }()

		if cur.hasReg {
			stats.RejectedReg++
			return
		}
		if cur.hasWarning || cur.defaultFalse || cur.hasExclude || len(cur.fileKeys) == 0 {
			stats.RejectedRisk++
			return
		}
		lowTitle := strings.ToLower(cur.name)
		for _, deny := range winapp2DenyKeywords {
			if strings.Contains(lowTitle, deny) {
				stats.RejectedRisk++
				return
			}
		}

		var targets []Winapp2FileTarget
		needsAdmin := false
		for _, fk := range cur.fileKeys {
			t, admin, ok := parseSafeWinapp2FileKey(fk)
			if !ok {
				stats.RejectedPath++
				return
			}
			if admin {
				needsAdmin = true
			}
			targets = append(targets, t)
		}
		if len(targets) == 0 {
			stats.RejectedPath++
			return
		}
		sum := sha256.Sum256([]byte(strings.ToLower(cur.name)))
		sec := strings.TrimSpace(cur.section)
		if sec == "" {
			sec = "Community"
		}
		rules = append(rules, Winapp2Rule{
			ID:         "winapp2_" + hex.EncodeToString(sum[:6]),
			Name:       strings.TrimSpace(strings.TrimSuffix(cur.name, "*")),
			Section:    sec,
			NeedsAdmin: needsAdmin,
			Targets:    targets,
		})
		stats.Accepted++
	}

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			flush()
			cur = &rawEntry{name: strings.TrimSpace(line[1 : len(line)-1])}
			continue
		}
		if cur == nil {
			continue
		}
		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v := strings.TrimSpace(kv[1])
		switch {
		case strings.HasPrefix(k, "regkey"):
			cur.hasReg = true
		case k == "warning":
			cur.hasWarning = true
		case k == "default" && strings.EqualFold(v, "false"):
			cur.defaultFalse = true
		case strings.HasPrefix(k, "excludekey"):
			cur.hasExclude = true
		case k == "section":
			cur.section = v
		case strings.HasPrefix(k, "filekey"):
			cur.fileKeys = append(cur.fileKeys, v)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, stats, err
	}
	flush()
	return rules, stats, nil
}

func parseSafeWinapp2FileKey(raw string) (Winapp2FileTarget, bool, bool) {
	parts := strings.Split(raw, "|")
	if len(parts) < 2 {
		return Winapp2FileTarget{}, false, false
	}
	rawDir := strings.TrimSpace(parts[0])
	lowDir := strings.ToLower(strings.ReplaceAll(rawDir, "/", `\`))

	var relAfterRoot string
	needsAdmin := false
	matchedRoot := false
	for _, r := range winapp2AllowedRoots {
		if strings.HasPrefix(lowDir, r.prefix) {
			relAfterRoot = lowDir[len(r.prefix):]
			needsAdmin = r.needsAdmin
			matchedRoot = true
			break
		}
	}
	if !matchedRoot {
		return Winapp2FileTarget{}, false, false
	}
	relAfterRoot = strings.Trim(relAfterRoot, `\`)
	segs := strings.Split(relAfterRoot, `\`)
	if len(segs) < 2 {
		return Winapp2FileTarget{}, false, false
	}
	if strings.ContainsAny(segs[0], "*?") || winapp2BlockedFirstSeg[segs[0]] {
		return Winapp2FileTarget{}, false, false
	}
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return Winapp2FileTarget{}, false, false
		}
		for _, deny := range winapp2DenyKeywords {
			if strings.Contains(seg, deny) {
				return Winapp2FileTarget{}, false, false
			}
		}
	}

	var patterns []string
	recurse := false
	removeSelf := false
	for idx := 1; idx < len(parts); idx++ {
		tok := strings.TrimSpace(parts[idx])
		switch strings.ToUpper(tok) {
		case "RECURSE":
			recurse = true
		case "REMOVESELF":
			recurse = true
			removeSelf = true
		default:
			if idx == 1 {
				for _, pat := range strings.Split(tok, ";") {
					if p := strings.TrimSpace(pat); p != "" {
						patterns = append(patterns, p)
					}
				}
			}
		}
	}
	if len(patterns) == 0 {
		patterns = []string{"*.*"}
	}

	// 正向可丢弃性校验：末级目录须命中明确缓存/日志/临时词，或全部掩码为安全日志/临时扩展名
	leaf := segs[len(segs)-1]
	leafSafe := strings.Contains(leaf, "cache") || strings.Contains(leaf, "crash") ||
		strings.Contains(leaf, "dump") || strings.Contains(leaf, "thumb") ||
		strings.Contains(leaf, "shader") ||
		leaf == "temp" || leaf == "tmp" || leaf == "temporary" || leaf == "log" || leaf == "logs"

	if !leafSafe {
		allSafeExt := true
		for _, pat := range patterns {
			ext := strings.ToLower(filepath.Ext(pat))
			if !winapp2SafeExts[ext] {
				allSafeExt = false
				break
			}
		}
		if !allSafeExt {
			return Winapp2FileTarget{}, false, false
		}
	}

	expanded := ExpandCleanEnvPath(rawDir)
	if expanded == "" || IsProtectedCleanPath(expanded) {
		return Winapp2FileTarget{}, false, false
	}
	return Winapp2FileTarget{
		Dir:        expanded,
		Patterns:   patterns,
		Recurse:    recurse,
		RemoveSelf: removeSelf,
	}, needsAdmin, true
}

// ExpandCleanEnvPath 安全展开 Windows 清理路径中的常见环境变量（修正 %SystemDrive% 补尾斜杠与 %LocalLowAppData%）。
func ExpandCleanEnvPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	home, _ := os.UserHomeDir()
	sysDrive := os.Getenv("SystemDrive")
	if sysDrive == "" {
		sysDrive = "C:"
	}
	if !strings.HasSuffix(sysDrive, `\`) {
		sysDrive += `\`
	}
	repl := map[string]string{
		"%localappdata%":    os.Getenv("LOCALAPPDATA"),
		"%appdata%":         os.Getenv("APPDATA"),
		"%locallowappdata%": filepath.Join(home, "AppData", "LocalLow"),
		"%userprofile%":     home,
		"%programdata%":     os.Getenv("ProgramData"),
		"%commonappdata%":   os.Getenv("ProgramData"),
		"%temp%":            os.TempDir(),
		"%tmp%":             os.TempDir(),
		"%windir%":          os.Getenv("SystemRoot"),
		"%systemroot%":      os.Getenv("SystemRoot"),
		"%systemdrive%":     strings.TrimSuffix(sysDrive, `\`),
	}
	low := strings.ToLower(s)
	for k, v := range repl {
		if v == "" {
			continue
		}
		for {
			idx := strings.Index(low, k)
			if idx < 0 {
				break
			}
			s = s[:idx] + v + s[idx+len(k):]
			low = strings.ToLower(s)
		}
	}
	// 若仍有未展开的 %VAR%，拒绝返回防止落入相对路径
	if strings.Contains(s, "%") {
		return ""
	}
	return filepath.Clean(s)
}
