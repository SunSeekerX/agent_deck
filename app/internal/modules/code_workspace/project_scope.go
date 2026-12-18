package codews

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

var exactProjectMarkerNames = map[string]bool{
	".git":               true,
	"package.json":       true,
	"go.mod":             true,
	"go.work":            true,
	"cargo.toml":         true,
	"pyproject.toml":     true,
	"setup.py":           true,
	"setup.cfg":          true,
	"requirements.txt":   true,
	"pom.xml":            true,
	"build.gradle":       true,
	"build.gradle.kts":   true,
	"settings.gradle":    true,
	"settings.gradle.kts": true,
	"composer.json":      true,
	"gemfile":            true,
	"cmakelists.txt":     true,
	"makefile":           true,
	"meson.build":        true,
	"pubspec.yaml":       true,
	"package.swift":      true,
	"mix.exs":            true,
	"flake.nix":          true,
	"deno.json":          true,
	"deno.jsonc":         true,
	"bun.lock":           true,
	"bun.lockb":          true,
	"pnpm-workspace.yaml": true,
	"lerna.json":         true,
	"rush.json":          true,
	".project":           true,
}

// IsProjectMarkerName 判断单层目录中的条目名是否为常见单项目根标识（如 .git / package.json / go.mod 等）。
func IsProjectMarkerName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "" {
		return false
	}
	if exactProjectMarkerNames[low] {
		return true
	}
	for _, ext := range []string{".sln", ".slnx", ".csproj", ".fsproj", ".vbproj", ".xcodeproj", ".xcworkspace"} {
		if strings.HasSuffix(low, ext) && len(low) > len(ext) {
			return true
		}
	}
	return false
}

// ReadDir(-1) avoids sorting twice. The tree applies its own natural ordering.
func readWorkspaceDirectory(dir string) ([]os.DirEntry, error) {
	f, err := openWorkspaceDirectory(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

// ListDirEntriesWithMeta 在单次读取中返回排序后的子项与目录项目特征元数据。
func ListDirEntriesWithMeta(dirPath string, showHidden bool) ([]DirEntry, DirMeta, error) {
	clean := filepath.Clean(strings.TrimSpace(dirPath))
	if clean == "" || clean == "." {
		return nil, DirMeta{}, fmt.Errorf("directory path is empty")
	}
	rawEntries, err := readWorkspaceDirectory(clean)
	if err != nil {
		return nil, DirMeta{}, err
	}
	var meta DirMeta
	out := make([]DirEntry, 0, len(rawEntries))
	for _, de := range rawEntries {
		name := de.Name()
		if strings.EqualFold(name, ".git") {
			meta.HasGit = true
			meta.HasProjectMarker = true
		} else if !meta.HasProjectMarker && IsProjectMarkerName(name) {
			meta.HasProjectMarker = true
		}
		hidden := strings.HasPrefix(name, ".")
		if !showHidden && name == ".git" {
			continue
		}
		var size, modTimeNS int64
		if !de.IsDir() {
			if info, ierr := de.Info(); ierr == nil {
				size = info.Size()
				modTimeNS = info.ModTime().UnixNano()
			}
		}
		out = append(out, DirEntry{
			Name:      name,
			Path:      filepath.Join(clean, name),
			IsDir:     de.IsDir(),
			Size:      size,
			ModTimeNS: modTimeNS,
			Ext:       strings.ToLower(filepath.Ext(name)),
			Hidden:    hidden,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return NaturalLess(out[i].Name, out[j].Name)
	})
	return out, meta, nil
}

// DetectDirMeta 轻量探测单层目录的项目特征（仅读取一次，不调用 Stat/Info，不递归）。
func DetectDirMeta(dirPath string) (DirMeta, error) {
	clean := filepath.Clean(strings.TrimSpace(dirPath))
	if clean == "" || clean == "." {
		return DirMeta{}, fmt.Errorf("directory path is empty")
	}
	rawEntries, err := readWorkspaceDirectory(clean)
	if err != nil {
		return DirMeta{}, err
	}
	var meta DirMeta
	for _, de := range rawEntries {
		name := de.Name()
		if strings.EqualFold(name, ".git") {
			meta.HasGit = true
			meta.HasProjectMarker = true
			break
		}
		if !meta.HasProjectMarker && IsProjectMarkerName(name) {
			meta.HasProjectMarker = true
		}
	}
	return meta, nil
}

// DirChainBetween 返回从 rootDir 严格向下走到 targetDir 的逐级子目录路径（不含 rootDir、包含 targetDir）。
// 若 targetDir 等于或不在 rootDir 子树内，则返回 nil。
func DirChainBetween(rootDir, targetDir string) []string {
	rootTrim := strings.TrimSpace(rootDir)
	targetTrim := strings.TrimSpace(targetDir)
	if rootTrim == "" || targetTrim == "" {
		return nil
	}
	rootKey := PathKey(rootTrim)
	targetKey := PathKey(targetTrim)
	if rootKey == "" || targetKey == "" || rootKey == targetKey {
		return nil
	}
	prefix := strings.TrimRight(rootKey, "/") + "/"
	if !strings.HasPrefix(targetKey, prefix) {
		return nil
	}
	relKey := strings.Trim(targetKey[len(prefix):], "/")
	if relKey == "" {
		return nil
	}

	// 从 targetTrim 的真实原始分段提取逐级名称，保留 Windows 原始大小写与 WSL Linux 精确大小写
	rootSlash := toPortableSlash(normalizeDisplayPath(rootTrim))
	targetSlash := toPortableSlash(normalizeDisplayPath(targetTrim))
	rootSegs := splitNonEmptySlash(strings.TrimRight(rootSlash, "/"))
	targetSegs := splitNonEmptySlash(strings.TrimRight(targetSlash, "/"))
	if len(targetSegs) <= len(rootSegs) {
		return nil
	}
	relSegs := targetSegs[len(rootSegs):]
	isUnixOnly := strings.HasPrefix(rootTrim, "/") && !strings.HasPrefix(rootTrim, "//")
	useBackslash := !isUnixOnly && (strings.ContainsRune(rootTrim, '\\') || isWindowsDriveAbs(rootTrim))
	base := strings.TrimRight(rootTrim, `/\`)
	if base == "" && isUnixOnly {
		base = "/"
	}

	chain := make([]string, 0, len(relSegs))
	acc := base
	for _, seg := range relSegs {
		if isUnixOnly {
			acc = path.Join(acc, seg)
		} else if useBackslash {
			acc = acc + `\` + seg
		} else {
			acc = acc + "/" + seg
		}
		chain = append(chain, acc)
	}
	return chain
}

func splitNonEmptySlash(s string) []string {
	raw := strings.Split(s, "/")
	out := make([]string, 0, len(raw))
	for _, seg := range raw {
		if seg != "" {
			out = append(out, seg)
		}
	}
	return out
}

// SmartScopeCallbacks 为智能终端作用域解析提供无 I/O 的内存查询回调。
type SmartScopeCallbacks struct {
	IsContainer        func(dir string) bool // 是否为项目集合/容器目录（如 D:\code\ssx）
	IsOwnProjectSubdir func(dir string) bool // 是否为嵌套的独立子项目（如含 .git 的子仓库）
	HasDedicatedTerm   func(dir string) bool // 该子目录自身是否已有专属终端
	IsExplicitScope    func(dir string) bool // 用户是否显式右键聚焦过该子目录
}

// ResolveSmartTerminalScopeDir 按智能项目感知规则计算终端坞实际应隔离的目录作用域：
//  1. 位于项目集合目录（如 D:\code\ssx）下的一级子目录（如 agent_deck、typora）自动按子项目隔离；
//  2. 支持多层嵌套项目集合目录（如 D:\code -> D:\code\ssx -> agent_deck）；
//  3. 进入具体项目后点击其内部普通源码子目录（如 app/internal）默认稳稳停留在所属项目根，不切空终端；
//  4. 若某深层子目录已被用户显式聚焦、拥有直接专属终端或本身为独立嵌套子仓库，则精确切入该子目录。
func ResolveSmartTerminalScopeDir(rootPath, selectedSubDir string, cb SmartScopeCallbacks) (scopeDir string, isSub bool) {
	rootClean := strings.TrimSpace(rootPath)
	if rootClean == "" {
		return "", false
	}
	chain := DirChainBetween(rootClean, selectedSubDir)
	if len(chain) == 0 {
		return rootClean, false
	}

	isExplicit := func(d string) bool { return cb.IsExplicitScope != nil && cb.IsExplicitScope(d) }
	hasDedicated := func(d string) bool { return cb.HasDedicatedTerm != nil && cb.HasDedicatedTerm(d) }
	isContainer := func(d string) bool { return cb.IsContainer != nil && cb.IsContainer(d) }
	isOwnProj := func(d string) bool { return cb.IsOwnProjectSubdir != nil && cb.IsOwnProjectSubdir(d) }

	target := chain[len(chain)-1]
	// 显式聚焦或该子目录本身已有专属终端时，直接精确切入该子目录
	if isExplicit(target) || hasDedicated(target) {
		return target, true
	}

	// 若根文件夹是项目集合目录（如 D:\code\ssx），沿链路穿透嵌套集合目录定位所属子项目根
	if isContainer(rootClean) {
		projIdx := 0
		for projIdx < len(chain)-1 && isContainer(chain[projIdx]) {
			projIdx++
		}
		// 若选中的是更深层的子目录（位于所属子项目内部），优先检查内部是否有更具体的显式/独立子项目
		for i := len(chain) - 1; i > projIdx; i-- {
			cand := chain[i]
			if isExplicit(cand) || hasDedicated(cand) || isOwnProj(cand) {
				return cand, true
			}
		}
		return chain[projIdx], true
	}

	// 根文件夹本身就是单个具体项目：仅当目标或其祖先子目录被显式聚焦、有专属终端或为独立子仓库时才切出子作用域
	for i := len(chain) - 1; i >= 0; i-- {
		cand := chain[i]
		if isExplicit(cand) || hasDedicated(cand) || isOwnProj(cand) {
			return cand, true
		}
	}
	return rootClean, false
}
