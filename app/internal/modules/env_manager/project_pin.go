package envmgr

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"agent_deck/internal/kit/i18n"
)

// ProjectVersionFile 描述在项目目录中发现的一条版本绑定配置及其与本机激活版本的匹配状态
type ProjectVersionFile struct {
	FileName       string          `json:"fileName"`
	FilePath       string          `json:"filePath"`
	Kind           string          `json:"kind"` // nvmrc | python_version | global_json | rust_toolchain | java_version | tool_versions | mise_toml | go_mod | package_json
	RuntimeID      string          `json:"runtimeId"`
	RuntimeName    string          `json:"runtimeName"`
	PinnedVersion  string          `json:"pinnedVersion"`
	CurrentVersion string          `json:"currentVersion,omitempty"`
	Matched        bool            `json:"matched"`
	CanSwitchLocal bool            `json:"canSwitchLocal"`
	LocalTarget    *RuntimeVersion `json:"localTarget,omitempty"`
	ReadOnly       bool            `json:"readOnly,omitempty"`
}

// ProjectPinInspection 汇总对指定项目根目录的版本绑定文件检测报告
type ProjectPinInspection struct {
	ProjectDir    string               `json:"projectDir"`
	Files         []ProjectVersionFile `json:"files"`
	MismatchCount int                  `json:"mismatchCount"`
	ScannedAt     time.Time            `json:"scannedAt"`
}

// PinFileWriteSpec 描述一次要生成或更新的项目版本绑定文件规格
type PinFileWriteSpec struct {
	Kind      string `json:"kind"` // nvmrc | python_version | global_json | rust_toolchain | java_version | tool_versions | mise_toml
	RuntimeID string `json:"runtimeId"`
	Version   string `json:"version"`
}

var (
	goModDirectiveRe = regexp.MustCompile(`(?m)^\s*go\s+([0-9]+\.[0-9]+(?:\.[0-9]+)?)\s*$`)
	goModToolchainRe = regexp.MustCompile(`(?m)^\s*toolchain\s+go([0-9]+\.[0-9]+(?:\.[0-9]+)?)\s*$`)
	tomlKeyValRe     = regexp.MustCompile(`^\s*([a-zA-Z0-9_.-]+)\s*=\s*"([^"]*)"`)
)

// InspectProjectPins 扫描项目根目录内所有常见版本绑定文件，并与本机已发现的 RuntimeGroups 逐一比对
func InspectProjectPins(projectDir string, groups []RuntimeGroup) (ProjectPinInspection, error) {
	dir := filepath.Clean(strings.TrimSpace(projectDir))
	if dir == "" || dir == "." {
		return ProjectPinInspection{}, i18n.NewError("t_err_envmgr_project_dir_empty", "Project directory path cannot be empty", nil, nil)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return ProjectPinInspection{}, i18n.NewError("t_err_envmgr_dir_not_found", "Target directory does not exist: {dir}", i18n.Args{"dir": dir}, err)
	}

	groupByID := make(map[string]RuntimeGroup, len(groups))
	for _, g := range groups {
		groupByID[g.ID] = g
	}

	var files []ProjectVersionFile
	addPin := func(fileName, kind, runtimeID, pinned string, readOnly bool) {
		p := strings.TrimSpace(pinned)
		if p == "" {
			return
		}
		item := ProjectVersionFile{
			FileName:      fileName,
			FilePath:      filepath.Join(dir, fileName),
			Kind:          kind,
			RuntimeID:     runtimeID,
			RuntimeName:   runtimeDisplayName(runtimeID),
			PinnedVersion: p,
			ReadOnly:      readOnly,
		}
		if g, ok := groupByID[runtimeID]; ok {
			item.CurrentVersion = g.ActiveVersion
			item.Matched = VersionMatchesPin(g.ActiveVersion, p)
			if !item.Matched {
				if cand := findBestMatchingLocalVersion(g.Versions, p); cand != nil && cand.CanSwitch {
					cp := *cand
					item.LocalTarget = &cp
					item.CanSwitchLocal = true
				}
			}
		}
		files = append(files, item)
	}

	// 1. .nvmrc / .node-version
	for _, fn := range []string{".nvmrc", ".node-version"} {
		if v := readSingleLineVersionFile(filepath.Join(dir, fn)); v != "" {
			addPin(fn, "nvmrc", "node", v, false)
		}
	}
	// 2. .python-version
	if v := readSingleLineVersionFile(filepath.Join(dir, ".python-version")); v != "" {
		addPin(".python-version", "python_version", "python", v, false)
	}
	// 3. .java-version
	if v := readSingleLineVersionFile(filepath.Join(dir, ".java-version")); v != "" {
		addPin(".java-version", "java_version", "java", v, false)
	}
	// 4. global.json (.NET SDK)
	if raw, err := os.ReadFile(filepath.Join(dir, "global.json")); err == nil {
		var gj struct {
			SDK struct {
				Version string `json:"version"`
			} `json:"sdk"`
		}
		if json.Unmarshal(raw, &gj) == nil && strings.TrimSpace(gj.SDK.Version) != "" {
			addPin("global.json", "global_json", "dotnet", gj.SDK.Version, false)
		}
	}
	// 5. rust-toolchain.toml / rust-toolchain
	if raw, err := os.ReadFile(filepath.Join(dir, "rust-toolchain.toml")); err == nil {
		if ch := parseRustToolchainToml(string(raw)); ch != "" {
			addPin("rust-toolchain.toml", "rust_toolchain", "rust", ch, false)
		}
	} else if v := readSingleLineVersionFile(filepath.Join(dir, "rust-toolchain")); v != "" {
		addPin("rust-toolchain", "rust_toolchain", "rust", v, false)
	}
	// 6. .tool-versions (asdf 多语言)
	if raw, err := os.ReadFile(filepath.Join(dir, ".tool-versions")); err == nil {
		for _, pair := range parseToolVersions(string(raw)) {
			addPin(".tool-versions", "tool_versions", pair.runtimeID, pair.version, false)
		}
	}
	// 7. mise.toml / .mise.toml
	for _, fn := range []string{"mise.toml", ".mise.toml"} {
		if raw, err := os.ReadFile(filepath.Join(dir, fn)); err == nil {
			for _, pair := range parseMiseTomlTools(string(raw)) {
				addPin(fn, "mise_toml", pair.runtimeID, pair.version, false)
			}
		}
	}
	// 8. 只读兼容识别：go.mod & package.json (engines.node)
	if raw, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
		text := string(raw)
		if m := goModToolchainRe.FindStringSubmatch(text); len(m) == 2 {
			addPin("go.mod", "go_mod", "go", m[1], true)
		} else if m := goModDirectiveRe.FindStringSubmatch(text); len(m) == 2 {
			addPin("go.mod", "go_mod", "go", m[1], true)
		}
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		var pkg struct {
			Engines struct {
				Node string `json:"node"`
			} `json:"engines"`
		}
		if json.Unmarshal(raw, &pkg) == nil && strings.TrimSpace(pkg.Engines.Node) != "" {
			addPin("package.json", "package_json", "node", pkg.Engines.Node, true)
		}
	}

	mismatch := 0
	for _, f := range files {
		if !f.Matched {
			mismatch++
		}
	}
	return ProjectPinInspection{
		ProjectDir:    dir,
		Files:         files,
		MismatchCount: mismatch,
		ScannedAt:     time.Now(),
	}, nil
}

// VersionMatchesPin 判断当前激活版本是否满足项目绑定版本串（支持精确匹配、前缀匹配如 22 -> 22.14.0、channel 如 stable/nightly、以及 >=20 范围约束）
func VersionMatchesPin(current, pin string) bool {
	cur := strings.TrimSpace(current)
	p := strings.TrimSpace(pin)
	if cur == "" || p == "" {
		return false
	}
	lowCur := strings.ToLower(strings.TrimPrefix(cur, "v"))
	lowPin := strings.ToLower(strings.TrimPrefix(p, "v"))
	if lowCur == lowPin || strings.HasPrefix(lowCur, lowPin+".") || strings.Contains(lowCur, "("+lowPin+")") {
		return true
	}
	// 处理 >=20 或 ^22.0.0 风格约束（如 package.json engines.node）
	if strings.HasPrefix(lowPin, ">=") {
		want := strings.TrimSpace(strings.TrimPrefix(lowPin, ">="))
		if cmp, ok := CompareVersion(cur, want); ok {
			return cmp >= 0
		}
	}
	if strings.HasPrefix(lowPin, "^") || strings.HasPrefix(lowPin, "~") {
		want := strings.TrimSpace(lowPin[1:])
		if cv, okC := ParseSemVer(cur); okC {
			if wv, okW := ParseSemVer(want); okW {
				return cv.Major == wv.Major && (cv.Minor > wv.Minor || (cv.Minor == wv.Minor && cv.Patch >= wv.Patch))
			}
		}
	}
	// Java 1.8 vs 8 兼容匹配
	if lowPin == "8" && strings.HasPrefix(lowCur, "1.8") {
		return true
	}
	if lowPin == "1.8" && strings.HasPrefix(lowCur, "8.") {
		return true
	}
	// 主版本号精确前缀匹配（如 21 匹配 21.0.8，3.12 匹配 3.12.10）
	if cv, okC := ParseSemVer(cur); okC {
		parts := strings.Split(lowPin, ".")
		if len(parts) == 1 && fmt.Sprintf("%d", cv.Major) == parts[0] {
			return true
		}
		if len(parts) == 2 && fmt.Sprintf("%d.%d", cv.Major, cv.Minor) == lowPin {
			return true
		}
	}
	return false
}

func findBestMatchingLocalVersion(vers []RuntimeVersion, pin string) *RuntimeVersion {
	for i := range vers {
		if VersionMatchesPin(vers[i].Version, pin) || VersionMatchesPin(vers[i].Label, pin) {
			return &vers[i]
		}
	}
	return nil
}

// GenerateOrUpdatePinFiles 在项目目录中安全生成或更新指定版本绑定文件（已存在文件先在 snapDir 备份再原子替换）
func GenerateOrUpdatePinFiles(projectDir string, specs []PinFileWriteSpec, snapDir string) ([]EnvMutationResult, error) {
	dir := filepath.Clean(strings.TrimSpace(projectDir))
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return nil, i18n.NewError("t_err_envmgr_dir_not_found", "Target directory does not exist: {dir}", i18n.Args{"dir": dir}, err)
	}
	if len(specs) == 0 {
		return nil, nil
	}

	// 将 tool_versions 和 mise_toml 聚合为单次文件写入，避免同一文件写多次
	var toolVerSpecs, miseSpecs, singleSpecs []PinFileWriteSpec
	for _, sp := range specs {
		v := strings.TrimSpace(sp.Version)
		if v == "" {
			continue
		}
		sp.Version = v
		switch sp.Kind {
		case "tool_versions":
			toolVerSpecs = append(toolVerSpecs, sp)
		case "mise_toml":
			miseSpecs = append(miseSpecs, sp)
		default:
			singleSpecs = append(singleSpecs, sp)
		}
	}

	var results []EnvMutationResult

	for _, sp := range singleSpecs {
		var fileName, content string
		switch sp.Kind {
		case "nvmrc":
			fileName = ".nvmrc"
			ver := strings.TrimPrefix(sp.Version, "v")
			content = "v" + ver + "\n"
		case "python_version":
			fileName = ".python-version"
			content = sp.Version + "\n"
		case "java_version":
			fileName = ".java-version"
			content = sp.Version + "\n"
		case "global_json":
			fileName = "global.json"
			content = mergeGlobalJSON(filepath.Join(dir, fileName), sp.Version)
		case "rust_toolchain":
			fileName = "rust-toolchain.toml"
			content = mergeRustToolchainToml(filepath.Join(dir, fileName), sp.Version)
		default:
			continue
		}
		res, werr := atomicWritePinFileWithBackup(filepath.Join(dir, fileName), content, snapDir, fmt.Sprintf("Pin %s -> %s", fileName, sp.Version))
		if werr != nil {
			return results, werr
		}
		results = append(results, res)
	}

	if len(toolVerSpecs) > 0 {
		target := filepath.Join(dir, ".tool-versions")
		content := mergeToolVersionsFile(target, toolVerSpecs)
		res, werr := atomicWritePinFileWithBackup(target, content, snapDir, fmt.Sprintf("Update .tool-versions (%d tools)", len(toolVerSpecs)))
		if werr != nil {
			return results, werr
		}
		results = append(results, res)
	}

	if len(miseSpecs) > 0 {
		target := filepath.Join(dir, "mise.toml")
		content := mergeMiseTomlFile(target, miseSpecs)
		res, werr := atomicWritePinFileWithBackup(target, content, snapDir, fmt.Sprintf("Update mise.toml (%d tools)", len(miseSpecs)))
		if werr != nil {
			return results, werr
		}
		results = append(results, res)
	}

	return results, nil
}

func atomicWritePinFileWithBackup(targetPath, content, snapDir, summary string) (EnvMutationResult, error) {
	backupPath := ""
	if oldBytes, err := os.ReadFile(targetPath); err == nil {
		if string(oldBytes) == content {
			return EnvMutationResult{
				Summary:    summary,
				TargetPath: targetPath,
				Changed:    false,
			}, nil
		}
		if strings.TrimSpace(snapDir) != "" {
			if err := os.MkdirAll(snapDir, 0o755); err == nil {
				base := sanitizeDirToken(filepath.Base(targetPath))
				bk := filepath.Join(snapDir, fmt.Sprintf("pin_%s_%s.bak", base, time.Now().UTC().Format("20060102_150405")))
				if werr := os.WriteFile(bk, oldBytes, 0o600); werr == nil {
					backupPath = bk
				}
			}
		}
	}

	tmp := targetPath + ".agentdeck.tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return EnvMutationResult{}, err
	}
	if err := os.Rename(tmp, targetPath); err != nil {
		_ = os.Remove(tmp)
		return EnvMutationResult{}, err
	}
	return EnvMutationResult{
		Summary:    summary,
		TargetPath: targetPath,
		BackupPath: backupPath,
		Changed:    true,
	}, nil
}

func readSingleLineVersionFile(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		t := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		return t
	}
	return ""
}

func parseRustToolchainToml(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if strings.HasPrefix(t, "#") {
			continue
		}
		if m := tomlKeyValRe.FindStringSubmatch(t); len(m) == 3 && strings.EqualFold(m[1], "channel") {
			return strings.TrimSpace(m[2])
		}
	}
	return ""
}

type parsedToolPair struct {
	runtimeID string
	version   string
}

func normalizeToolNameToRuntimeID(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "nodejs", "node":
		return "node"
	case "python", "python3":
		return "python"
	case "java", "jdk":
		return "java"
	case "golang", "go":
		return "go"
	case "rust", "rustc":
		return "rust"
	case "php":
		return "php"
	case "dotnet", "dotnet-core":
		return "dotnet"
	case "bun":
		return "bun"
	default:
		return strings.ToLower(strings.TrimSpace(name))
	}
}

func runtimeIDToAsdfName(runtimeID string) string {
	switch runtimeID {
	case "node":
		return "nodejs"
	case "go":
		return "golang"
	default:
		return runtimeID
	}
}

func parseToolVersions(raw string) []parsedToolPair {
	var out []parsedToolPair
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if idx := strings.IndexByte(t, '#'); idx >= 0 {
			t = strings.TrimSpace(t[:idx])
		}
		fields := strings.Fields(t)
		if len(fields) >= 2 {
			out = append(out, parsedToolPair{
				runtimeID: normalizeToolNameToRuntimeID(fields[0]),
				version:   fields[1],
			})
		}
	}
	return out
}

func parseMiseTomlTools(raw string) []parsedToolPair {
	var out []parsedToolPair
	inTools := false
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			inTools = strings.EqualFold(t, "[tools]")
			continue
		}
		if !inTools {
			continue
		}
		if m := tomlKeyValRe.FindStringSubmatch(t); len(m) == 3 {
			out = append(out, parsedToolPair{
				runtimeID: normalizeToolNameToRuntimeID(m[1]),
				version:   strings.TrimSpace(m[2]),
			})
		}
	}
	return out
}

func mergeGlobalJSON(path, sdkVer string) string {
	root := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &root)
	}
	sdkMap, ok := root["sdk"].(map[string]any)
	if !ok {
		sdkMap = map[string]any{}
	}
	sdkMap["version"] = sdkVer
	if _, hasRoll := sdkMap["rollForward"]; !hasRoll {
		sdkMap["rollForward"] = "latestMinor"
	}
	root["sdk"] = sdkMap
	b, _ := json.MarshalIndent(root, "", "  ")
	return string(b) + "\n"
}

func mergeRustToolchainToml(path, channel string) string {
	// 从 "1.100.0 (stable)" 或 "stable-x86_64-pc-windows-msvc" 归一化精简 channel
	ch := strings.TrimSpace(channel)
	if strings.Contains(ch, "(") {
		if idx := strings.IndexByte(ch, '('); idx >= 0 {
			if end := strings.IndexByte(ch[idx:], ')'); end > 1 {
				ch = strings.TrimSpace(ch[idx+1 : idx+end])
			}
		}
	}
	if raw, err := os.ReadFile(path); err == nil {
		lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
		replaced := false
		for i, l := range lines {
			if m := tomlKeyValRe.FindStringSubmatch(l); len(m) == 3 && strings.EqualFold(m[1], "channel") {
				lines[i] = fmt.Sprintf(`channel = "%s"`, ch)
				replaced = true
				break
			}
		}
		if replaced {
			return strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
		}
	}
	return fmt.Sprintf("[toolchain]\nchannel = \"%s\"\n", ch)
}

func mergeToolVersionsFile(path string, specs []PinFileWriteSpec) string {
	want := map[string]string{}
	order := []string{}
	for _, sp := range specs {
		k := runtimeIDToAsdfName(sp.RuntimeID)
		v := strings.TrimPrefix(sp.Version, "v")
		if _, dup := want[k]; !dup {
			order = append(order, k)
		}
		want[k] = v
	}

	written := map[string]bool{}
	var out []string
	if raw, err := os.ReadFile(path); err == nil {
		for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
			t := strings.TrimSpace(line)
			if t == "" || strings.HasPrefix(t, "#") {
				out = append(out, line)
				continue
			}
			fields := strings.Fields(t)
			if len(fields) >= 2 {
				norm := runtimeIDToAsdfName(normalizeToolNameToRuntimeID(fields[0]))
				if newVer, ok := want[norm]; ok {
					out = append(out, fmt.Sprintf("%s %s", fields[0], newVer))
					written[norm] = true
					continue
				}
			}
			out = append(out, line)
		}
	}
	for _, k := range order {
		if !written[k] {
			out = append(out, fmt.Sprintf("%s %s", k, want[k]))
		}
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n"
}

func mergeMiseTomlFile(path string, specs []PinFileWriteSpec) string {
	want := map[string]string{}
	order := []string{}
	for _, sp := range specs {
		k := sp.RuntimeID
		v := strings.TrimPrefix(sp.Version, "v")
		if _, dup := want[k]; !dup {
			order = append(order, k)
		}
		want[k] = v
	}

	written := map[string]bool{}
	var out []string
	hasToolsSection := false
	if raw, err := os.ReadFile(path); err == nil {
		lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
		inTools := false
		for _, line := range lines {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
				if inTools {
					for _, k := range order {
						if !written[k] {
							out = append(out, fmt.Sprintf(`%s = "%s"`, k, want[k]))
							written[k] = true
						}
					}
				}
				inTools = strings.EqualFold(t, "[tools]")
				if inTools {
					hasToolsSection = true
				}
				out = append(out, line)
				continue
			}
			if inTools {
				if m := tomlKeyValRe.FindStringSubmatch(t); len(m) == 3 {
					rt := normalizeToolNameToRuntimeID(m[1])
					if newVer, ok := want[rt]; ok {
						out = append(out, fmt.Sprintf(`%s = "%s"`, m[1], newVer))
						written[rt] = true
						continue
					}
				}
			}
			out = append(out, line)
		}
		if inTools {
			for _, k := range order {
				if !written[k] {
					out = append(out, fmt.Sprintf(`%s = "%s"`, k, want[k]))
					written[k] = true
				}
			}
		}
	}
	if !hasToolsSection {
		if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
			out = append(out, "")
		}
		out = append(out, "[tools]")
		for _, k := range order {
			if !written[k] {
				out = append(out, fmt.Sprintf(`%s = "%s"`, k, want[k]))
			}
		}
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n"
}

func runtimeDisplayName(runtimeID string) string {
	switch runtimeID {
	case "node":
		return "Node.js"
	case "python":
		return "Python"
	case "java":
		return "Java (JDK)"
	case "go":
		return "Go"
	case "rust":
		return "Rust"
	case "php":
		return "PHP"
	case "dotnet":
		return ".NET SDK"
	case "bun":
		return "Bun"
	default:
		return runtimeID
	}
}
