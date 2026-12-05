//go:build windows

package disklens

import (
	"os"
	"path/filepath"
	"strings"

	winreg "golang.org/x/sys/windows/registry"
)

// LocalApp 表示从本机 Windows 卸载注册表或 AppX 目录自动发现的已安装软件
type LocalApp struct {
	KeyName         string
	DisplayName     string
	Publisher       string
	InstallLocation string
	DisplayIcon     string
	ExePath         string
}

// LocalAppIndex 为已安装软件的轻量索引（零子进程 <30ms 构建），用于目录归属关联、图标提取与疑似卸载残留判断
type LocalAppIndex struct {
	Apps          []LocalApp
	ByInstallDir  map[string]int // lower clean path -> Apps index
	ByNameLower   map[string]int // lower name / folder token -> Apps index
	ByCompactName map[string]int // compact alnum DisplayName -> Apps index（O(1) 替代 O(N) 循环）
	SearchCorpus  []string       // lowercased DisplayName + Publisher + KeyName + ExeBase
	Populated     bool
}

// BuildLocalAppIndex 读取 HKLM/HKCU Uninstall 注册表与常用软件目录，构建本机已装软件索引
func BuildLocalAppIndex() *LocalAppIndex {
	idx := &LocalAppIndex{
		ByInstallDir:  make(map[string]int, 256),
		ByNameLower:   make(map[string]int, 512),
		ByCompactName: make(map[string]int, 512),
		Populated:     true,
	}

	roots := []struct {
		root winreg.Key
		path string
	}{
		{winreg.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
		{winreg.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`},
		{winreg.CURRENT_USER, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
	}

	seen := make(map[string]bool, 512)
	for _, r := range roots {
		k, err := winreg.OpenKey(r.root, r.path, winreg.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		names, err := k.ReadSubKeyNames(-1)
		if err != nil {
			_ = k.Close()
			continue
		}
		for _, sub := range names {
			sk, serr := winreg.OpenKey(k, sub, winreg.QUERY_VALUE)
			if serr != nil {
				continue
			}
			disp, _, _ := sk.GetStringValue("DisplayName")
			pub, _, _ := sk.GetStringValue("Publisher")
			loc, _, _ := sk.GetStringValue("InstallLocation")
			ico, _, _ := sk.GetStringValue("DisplayIcon")
			_ = sk.Close()

			disp = strings.TrimSpace(disp)
			if disp == "" {
				continue
			}
			dedupKey := strings.ToLower(disp + "|" + strings.TrimSpace(loc))
			if seen[dedupKey] {
				continue
			}
			seen[dedupKey] = true

			cleanLoc := normalizeWinDirPath(loc)
			cleanIco, exeFromIco := parseDisplayIconSpec(ico)
			if cleanLoc == "" && exeFromIco != "" {
				cleanLoc = normalizeWinDirPath(filepath.Dir(exeFromIco))
			}

			app := LocalApp{
				KeyName:         sub,
				DisplayName:     disp,
				Publisher:       strings.TrimSpace(pub),
				InstallLocation: cleanLoc,
				DisplayIcon:     cleanIco,
				ExePath:         exeFromIco,
			}
			appIdx := len(idx.Apps)
			idx.Apps = append(idx.Apps, app)

			if cleanLoc != "" && !isGenericSystemInstallDir(cleanLoc) {
				if _, ok := idx.ByInstallDir[cleanLoc]; !ok {
					idx.ByInstallDir[cleanLoc] = appIdx
				}
				base := strings.ToLower(filepath.Base(cleanLoc))
				if len(base) >= 3 && !isGenericFolderToken(base) {
					if _, ok := idx.ByNameLower[base]; !ok {
						idx.ByNameLower[base] = appIdx
					}
				}
			}

			dnLower := strings.ToLower(disp)
			if _, ok := idx.ByNameLower[dnLower]; !ok {
				idx.ByNameLower[dnLower] = appIdx
			}
			// 同时索引去掉版本号后的短名（例如 "Google Chrome 128" -> "google chrome"）
			shortName := stripTrailingVersion(dnLower)
			if len(shortName) >= 3 {
				if _, ok := idx.ByNameLower[shortName]; !ok {
					idx.ByNameLower[shortName] = appIdx
				}
			}
			if comp := compactAlnum(dnLower); len(comp) >= 4 {
				if _, ok := idx.ByCompactName[comp]; !ok {
					idx.ByCompactName[comp] = appIdx
				}
			}

			corpus := dnLower + " " + strings.ToLower(pub) + " " + strings.ToLower(sub)
			if exeFromIco != "" {
				corpus += " " + strings.ToLower(filepath.Base(exeFromIco))
			}
			idx.SearchCorpus = append(idx.SearchCorpus, corpus)
		}
		_ = k.Close()
	}

	// 补充扫描 %LOCALAPPDATA%\Packages（UWP/MSIX 包）与 %LOCALAPPDATA%\Programs 防止绿色/Store 应用被误判卸载
	if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localApp != "" {
		if entries, err := os.ReadDir(filepath.Join(localApp, "Packages")); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					idx.SearchCorpus = append(idx.SearchCorpus, strings.ToLower(e.Name()))
				}
			}
		}
		if entries, err := os.ReadDir(filepath.Join(localApp, "Programs")); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					idx.SearchCorpus = append(idx.SearchCorpus, strings.ToLower(e.Name()))
				}
			}
		}
	}

	return idx
}

// MatchFolder 根据完整路径或 AppData/ProgramFiles 下的文件夹名查找对应的本机已安装软件
func (idx *LocalAppIndex) MatchFolder(fullPath, folderName string) (LocalApp, bool) {
	if idx == nil || len(idx.Apps) == 0 {
		return LocalApp{}, false
	}
	norm := normalizeWinDirPath(fullPath)
	if i, ok := idx.ByInstallDir[norm]; ok {
		return idx.Apps[i], true
	}
	// 仅在 AppData / ProgramData / Program Files 一级子目录下按文件夹名启发式关联已装软件，避免工程子目录误命中
	if !isAppContainerChild(norm) {
		return LocalApp{}, false
	}
	low := strings.ToLower(strings.TrimSpace(folderName))
	if len(low) < 3 || isGenericFolderToken(low) {
		return LocalApp{}, false
	}
	if i, ok := idx.ByNameLower[low]; ok {
		return idx.Apps[i], true
	}
	// 去掉空格或连字符走 O(1) 预索引哈希表精确匹配（消除 O(518) 循环）
	compact := compactAlnum(low)
	if len(compact) >= 4 {
		if i, ok := idx.ByCompactName[compact]; ok {
			return idx.Apps[i], true
		}
	}
	return LocalApp{}, false
}

// MatchInstallDirFast 仅查预索引安装目录表（O(1) 零拼接）
func (idx *LocalAppIndex) MatchInstallDirFast(normLowerPath string) (LocalApp, bool) {
	if idx == nil || len(idx.ByInstallDir) == 0 {
		return LocalApp{}, false
	}
	if i, ok := idx.ByInstallDir[normLowerPath]; ok {
		return idx.Apps[i], true
	}
	return LocalApp{}, false
}

// MatchContainerChildFast 针对已知 AppData/ProgramData/Program Files 直接子目录执行 O(1) 归属关联
func (idx *LocalAppIndex) MatchContainerChildFast(folderNameLower string) (LocalApp, bool) {
	if idx == nil || len(idx.Apps) == 0 || len(folderNameLower) < 3 || isGenericFolderToken(folderNameLower) {
		return LocalApp{}, false
	}
	if i, ok := idx.ByNameLower[folderNameLower]; ok {
		return idx.Apps[i], true
	}
	if comp := compactAlnum(folderNameLower); len(comp) >= 4 {
		if i, ok := idx.ByCompactName[comp]; ok {
			return idx.Apps[i], true
		}
	}
	return LocalApp{}, false
}

// IsAppInstalled 检查指定规则声明的检测关键词或可执行文件名是否仍存在于本机
func (idx *LocalAppIndex) IsAppInstalled(detectKeys, detectExes []string) (installed bool, iconPath string) {
	if idx == nil || !idx.Populated {
		return true, "" // 未构建索引时不误报残留
	}
	if len(detectKeys) == 0 && len(detectExes) == 0 {
		return true, ""
	}
	for _, k := range detectKeys {
		kl := strings.ToLower(strings.TrimSpace(k))
		if kl == "" {
			continue
		}
		for i, c := range idx.SearchCorpus {
			if strings.Contains(c, kl) {
				if i < len(idx.Apps) {
					return true, firstNonEmptyStr(idx.Apps[i].DisplayIcon, idx.Apps[i].ExePath)
				}
				return true, ""
			}
		}
	}
	for _, exe := range detectExes {
		el := strings.ToLower(strings.TrimSpace(exe))
		if el == "" {
			continue
		}
		for i, c := range idx.SearchCorpus {
			if strings.Contains(c, el) {
				if i < len(idx.Apps) {
					return true, firstNonEmptyStr(idx.Apps[i].DisplayIcon, idx.Apps[i].ExePath)
				}
				return true, ""
			}
		}
	}
	return false, ""
}

func normalizeWinDirPath(p string) string {
	p = strings.Trim(strings.TrimSpace(p), `"`)
	if p == "" {
		return ""
	}
	return strings.ToLower(strings.TrimRight(filepath.Clean(p), `\`))
}

func parseDisplayIconSpec(raw string) (iconSpec, exePath string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	// 去除外层双引号，保留 ",index" 供 ExtractIconExW 使用
	s = strings.Trim(s, `"`)
	pathPart := s
	if comma := strings.LastIndexByte(s, ','); comma > 0 {
		pathPart = strings.Trim(strings.TrimSpace(s[:comma]), `"`)
	}
	if _, err := os.Stat(pathPart); err != nil {
		return "", ""
	}
	lower := strings.ToLower(pathPart)
	if strings.HasSuffix(lower, ".exe") {
		return s, pathPart
	}
	if strings.HasSuffix(lower, ".ico") || strings.HasSuffix(lower, ".dll") {
		return s, ""
	}
	return "", ""
}

func isGenericSystemInstallDir(norm string) bool {
	if len(norm) <= 3 {
		return true
	}
	switch {
	case strings.HasSuffix(norm, `\program files`),
		strings.HasSuffix(norm, `\program files (x86)`),
		strings.HasSuffix(norm, `\windows`),
		strings.HasSuffix(norm, `\windows\system32`),
		strings.HasSuffix(norm, `\appdata\local`),
		strings.HasSuffix(norm, `\appdata\roaming`),
		strings.HasSuffix(norm, `\programdata`):
		return true
	}
	return false
}

func isAppContainerChild(norm string) bool {
	parent := strings.ToLower(filepath.Dir(norm))
	return strings.HasSuffix(parent, `\appdata\local`) ||
		strings.HasSuffix(parent, `\appdata\roaming`) ||
		strings.HasSuffix(parent, `\appdata\locallow`) ||
		strings.HasSuffix(parent, `\programdata`) ||
		strings.HasSuffix(parent, `\program files`) ||
		strings.HasSuffix(parent, `\program files (x86)`) ||
		strings.HasSuffix(parent, `\appdata\local\programs`)
}

func isGenericFolderToken(s string) bool {
	switch s {
	case "temp", "tmp", "cache", "caches", "logs", "log", "data", "local", "roaming",
		"common", "common files", "microsoft", "windows", "system", "packages", "programs",
		"bin", "lib", "app", "apps", "default", "public", "users", "downloads", "documents":
		return true
	}
	return false
}

func stripTrailingVersion(s string) string {
	parts := strings.Fields(s)
	for len(parts) > 1 {
		last := parts[len(parts)-1]
		if len(last) > 0 && ((last[0] >= '0' && last[0] <= '9') || strings.HasPrefix(last, "v") && len(last) > 1 && last[1] >= '0' && last[1] <= '9' || last == "(x64)" || last == "(x86)" || last == "64-bit" || last == "32-bit") {
			parts = parts[:len(parts)-1]
			continue
		}
		break
	}
	return strings.Join(parts, " ")
}

func compactAlnum(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
