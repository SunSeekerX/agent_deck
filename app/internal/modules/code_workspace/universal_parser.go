package codews

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"
	"golang.org/x/mod/modfile"
	"gopkg.in/yaml.v3"
)

const maxUniversalWorkspaceBytes = 4 * 1024 * 1024 // 4 MiB 安全解析上限

var (
	slnProjectLineRe = regexp.MustCompile(`(?i)^\s*Project\("\{([^}]+)\}"\)\s*=\s*"([^"]+)"\s*,\s*"([^"]+)"`)
	slnFolderGUID    = "2150E333-8FDC-42A3-9474-1A3956D46DE8"
)

// IsLikelyWorkspaceFile 判断文件是否为常见工作区配置文件（用于侧栏系统拖放智能分流）
func IsLikelyWorkspaceFile(filePath string) bool {
	clean := strings.TrimSpace(filePath)
	if clean == "" {
		return false
	}
	low := strings.ToLower(clean)
	base := strings.ToLower(filepath.Base(clean))

	if IsAgentDeckWorkspaceFile(low) {
		return true
	}
	for _, ext := range []string{
		".code-workspace",
		".sublime-project",
		".sublime-workspace",
		".sln",
		".slnx",
	} {
		if strings.HasSuffix(low, ext) {
			return true
		}
	}
	switch base {
	case "pnpm-workspace.yaml", "pnpm-workspace.yml", "go.work", "lerna.json", "rush.json", "recentprojects.xml":
		return true
	case "modules.xml":
		return strings.EqualFold(filepath.Base(filepath.Dir(clean)), ".idea")
	case "package.json", "cargo.toml", "pyproject.toml":
		// 仅当清单文件真实声明了工作区节时才按工作区文件处理，普通项目清单仍可直接当源码打开
		raw, err := os.ReadFile(clean)
		if err != nil || len(raw) > maxUniversalWorkspaceBytes {
			return false
		}
		text := string(raw)
		switch base {
		case "package.json":
			return strings.Contains(text, `"workspaces"`)
		case "cargo.toml":
			return strings.Contains(text, "[workspace]")
		case "pyproject.toml":
			return strings.Contains(text, "uv.workspace")
		}
	}
	return false
}

// ParseAnyWorkspaceFile 万能解析本地任意常见工作区文件或目录，返回带存在性检查的标准预览结果
func ParseAnyWorkspaceFile(filePath string) (ParseWorkspaceResult, error) {
	clean := filepath.Clean(strings.TrimSpace(filePath))
	if clean == "" || clean == "." {
		return ParseWorkspaceResult{}, fmt.Errorf("workspace path is empty")
	}
	info, err := os.Stat(clean)
	if err != nil {
		return ParseWorkspaceResult{}, fmt.Errorf("stat workspace path: %w", err)
	}
	if info.IsDir() {
		// 若用户直接拖入或选中 .idea 目录且内含 modules.xml，按 JetBrains 工作区解析
		if strings.EqualFold(filepath.Base(clean), ".idea") {
			modXML := filepath.Join(clean, "modules.xml")
			if st, serr := os.Stat(modXML); serr == nil && !st.IsDir() {
				return ParseAnyWorkspaceFile(modXML)
			}
		}
		item := buildParsedItem(DefaultFolderDisplayName(clean), clean, false, clean, FormatDirectory)
		return ParseWorkspaceResult{
			SourcePath:    clean,
			SuggestedName: DefaultFolderDisplayName(clean),
			Format:        FormatDirectory,
			Items:         []ParsedWorkspaceItem{item},
		}, nil
	}
	if info.Size() > maxUniversalWorkspaceBytes {
		return ParseWorkspaceResult{}, fmt.Errorf("workspace file exceeds 4 MiB limit")
	}
	raw, err := os.ReadFile(clean)
	if err != nil {
		return ParseWorkspaceResult{}, fmt.Errorf("read workspace file: %w", err)
	}
	res, perr := ParseAnyWorkspaceContent(clean, filepath.Dir(clean), string(raw))
	if perr != nil {
		return ParseWorkspaceResult{}, perr
	}
	res.SourcePath = clean
	for i := range res.Items {
		res.Items[i].SourceFile = clean
	}
	return res, nil
}

// ParseAnyWorkspaceContent 根据虚拟文件名/后缀与内容智能识别并解析各类工作区配置或粘贴文本
func ParseAnyWorkspaceContent(virtualName, baseDir, raw string) (ParseWorkspaceResult, error) {
	content := strings.TrimPrefix(raw, "\uFEFF")
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return ParseWorkspaceResult{}, fmt.Errorf("workspace content is empty")
	}

	nameHint := strings.TrimSpace(virtualName)
	lowName := strings.ToLower(nameHint)
	baseName := strings.ToLower(filepath.Base(nameHint))
	suggested := WorkspaceDisplayNameFromPath(nameHint)
	if nameHint == "" || nameHint == "paste" {
		suggested = "imported_workspace"
	}

	// 1. 精确文件名与后缀路由
	switch {
	case IsAgentDeckWorkspaceFile(lowName):
		return parseAgentDeckFormat(nameHint, baseDir, content)
	case strings.HasSuffix(lowName, ".code-workspace"):
		return parseVSCodeUniversal(nameHint, baseDir, content)
	case strings.HasSuffix(lowName, ".sublime-project") || strings.HasSuffix(lowName, ".sublime-workspace"):
		return parseSublimeWorkspace(nameHint, baseDir, content)
	case strings.HasSuffix(lowName, ".sln"):
		return parseVisualStudioSln(nameHint, baseDir, content, suggested)
	case strings.HasSuffix(lowName, ".slnx"):
		return parseVisualStudioSlnx(nameHint, baseDir, content, suggested)
	case baseName == "pnpm-workspace.yaml" || baseName == "pnpm-workspace.yml":
		return parsePnpmWorkspace(nameHint, baseDir, content, suggested)
	case baseName == "go.work":
		return parseGoWork(nameHint, baseDir, content, suggested)
	case baseName == "cargo.toml":
		return parseCargoWorkspace(nameHint, baseDir, content, suggested)
	case baseName == "pyproject.toml":
		return parsePyProjectWorkspace(nameHint, baseDir, content, suggested)
	case baseName == "package.json":
		return parsePackageJSONWorkspace(nameHint, baseDir, content, suggested)
	case baseName == "lerna.json":
		return parseLernaWorkspace(nameHint, baseDir, content, suggested)
	case baseName == "rush.json":
		return parseRushWorkspace(nameHint, baseDir, content, suggested)
	case baseName == "modules.xml" || baseName == "recentprojects.xml" || strings.HasSuffix(lowName, ".xml"):
		if res, ok := tryParseJetBrainsXML(nameHint, baseDir, content, suggested); ok {
			return res, nil
		}
		if res, ok := tryParseSlnxContent(nameHint, baseDir, content, suggested); ok {
			return res, nil
		}
	}

	// 2. 内容特征自动嗅探（支持未知后缀文件与直接粘贴配置片段）
	if strings.HasPrefix(trimmed, "Microsoft Visual Studio Solution File") || slnProjectLineRe.MatchString(content) {
		return parseVisualStudioSln(nameHint, baseDir, content, suggested)
	}
	if strings.HasPrefix(trimmed, "<") {
		if res, ok := tryParseJetBrainsXML(nameHint, baseDir, content, suggested); ok {
			return res, nil
		}
		if res, ok := tryParseSlnxContent(nameHint, baseDir, content, suggested); ok {
			return res, nil
		}
	}
	if looksLikeGoWork(trimmed) {
		return parseGoWork(nameHint, baseDir, content, suggested)
	}

	// JSON / JSONC 嗅探（AgentDeck / VS Code / Sublime / package.json / lerna / rush / Fleet / Generic）
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "/*") {
		cleaned := stripJSONCommentsAndTrailingCommas(content)
		var anyVal any
		if json.Unmarshal([]byte(cleaned), &anyVal) == nil {
			if m, ok := anyVal.(map[string]any); ok {
				if _, hasVer := m["version"]; hasVer {
					if _, hasFolders := m["folders"]; hasFolders {
						if res, err := parseAgentDeckFormat(nameHint, baseDir, content); err == nil && len(res.Items) > 0 {
							return res, nil
						}
					}
				}
				if _, hasFolders := m["folders"]; hasFolders {
					if res, err := parseVSCodeUniversal(nameHint, baseDir, content); err == nil && len(res.Items) > 0 {
						return res, nil
					}
				}
				if _, hasWS := m["workspaces"]; hasWS {
					if res, err := parsePackageJSONWorkspace(nameHint, baseDir, content, suggested); err == nil && len(res.Items) > 0 {
						return res, nil
					}
				}
			}
			if res, ok := parseGenericStructured(anyVal, nameHint, baseDir, suggested, FormatGeneric); ok {
				return res, nil
			}
		}
	}

	// TOML 嗅探（Cargo / pyproject / 通用 TOML）
	if strings.HasSuffix(lowName, ".toml") || strings.Contains(trimmed, "[workspace]") || strings.Contains(trimmed, "[tool.uv.workspace]") {
		if strings.Contains(trimmed, "[workspace]") {
			if res, err := parseCargoWorkspace(nameHint, baseDir, content, suggested); err == nil && len(res.Items) > 0 {
				return res, nil
			}
		}
		if strings.Contains(trimmed, "uv.workspace") {
			if res, err := parsePyProjectWorkspace(nameHint, baseDir, content, suggested); err == nil && len(res.Items) > 0 {
				return res, nil
			}
		}
		var tomlMap map[string]any
		if _, err := toml.Decode(content, &tomlMap); err == nil && len(tomlMap) > 0 {
			if res, ok := parseGenericStructured(tomlMap, nameHint, baseDir, suggested, FormatGeneric); ok {
				return res, nil
			}
		}
	}

	// YAML 嗅探（pnpm-workspace 或通用 YAML）
	if strings.HasSuffix(lowName, ".yaml") || strings.HasSuffix(lowName, ".yml") || strings.Contains(trimmed, "packages:") || strings.Contains(trimmed, "folders:") {
		if strings.Contains(trimmed, "packages:") {
			if res, err := parsePnpmWorkspace(nameHint, baseDir, content, suggested); err == nil && len(res.Items) > 0 {
				return res, nil
			}
		}
		var yamlVal any
		if yaml.Unmarshal([]byte(content), &yamlVal) == nil && yamlVal != nil {
			if res, ok := parseGenericStructured(yamlVal, nameHint, baseDir, suggested, FormatGeneric); ok {
				return res, nil
			}
		}
	}

	// 3. 兜底纯文本路径清单（每行一条路径，支持 "别名 = 路径" 或 "别名 | 路径"）
	res := parseTextPathList(nameHint, baseDir, content, suggested)
	if len(res.Items) > 0 {
		return res, nil
	}
	return ParseWorkspaceResult{}, fmt.Errorf("no recognizable workspace folders found")
}

func parseAgentDeckFormat(sourcePath, baseDir, raw string) (ParseWorkspaceResult, error) {
	doc, folders, err := ParseWorkspaceDocumentContent(sourcePath, baseDir, raw)
	if err != nil {
		return ParseWorkspaceResult{}, err
	}
	items := make([]ParsedWorkspaceItem, 0, len(folders))
	for _, f := range folders {
		items = append(items, buildParsedItem(f.Name, f.Path, f.Pinned, sourcePath, FormatAgentDeck))
	}
	return ParseWorkspaceResult{
		SourcePath:    sourcePath,
		SuggestedName: firstNonEmptyStr(doc.Name, WorkspaceDisplayNameFromPath(sourcePath)),
		Format:        FormatAgentDeck,
		Items:         items,
	}, nil
}

func parseVSCodeUniversal(sourcePath, baseDir, raw string) (ParseWorkspaceResult, error) {
	cleaned := stripJSONCommentsAndTrailingCommas(raw)
	var doc struct {
		Folders []struct {
			Name string `json:"name"`
			Path string `json:"path"`
			URI  string `json:"uri"`
		} `json:"folders"`
	}
	if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
		return ParseWorkspaceResult{}, fmt.Errorf("parse vscode workspace: %w", err)
	}
	items := make([]ParsedWorkspaceItem, 0, len(doc.Folders))
	seen := make(map[string]bool, len(doc.Folders))
	for _, entry := range doc.Folders {
		rawPath := strings.TrimSpace(entry.Path)
		if rawPath == "" && strings.TrimSpace(entry.URI) != "" {
			rawPath = resolveURIPath(entry.URI)
		}
		if rawPath == "" {
			continue
		}
		absPath := resolveWorkspaceFolderPath(baseDir, rawPath)
		key := canonicalPathKey(absPath)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, buildParsedItem(entry.Name, absPath, false, sourcePath, FormatVSCode))
	}
	return ParseWorkspaceResult{
		SourcePath:    sourcePath,
		SuggestedName: WorkspaceDisplayNameFromPath(sourcePath),
		Format:        FormatVSCode,
		Items:         items,
	}, nil
}

func parseSublimeWorkspace(sourcePath, baseDir, raw string) (ParseWorkspaceResult, error) {
	return parseSublimeWorkspaceVisited(sourcePath, baseDir, raw, map[string]bool{}, 0)
}

func parseSublimeWorkspaceVisited(sourcePath, baseDir, raw string, visited map[string]bool, depth int) (ParseWorkspaceResult, error) {
	const maxSublimeProjectDepth = 2
	if srcKey := canonicalPathKey(sourcePath); srcKey != "" {
		visited[srcKey] = true
	}

	cleaned := stripJSONCommentsAndTrailingCommas(raw)
	var doc struct {
		Folders []struct {
			Name string `json:"name"`
			Path string `json:"path"`
		} `json:"folders"`
		Project string `json:"project"`
	}
	if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
		return ParseWorkspaceResult{}, fmt.Errorf("parse sublime workspace: %w", err)
	}
	items := make([]ParsedWorkspaceItem, 0, len(doc.Folders))
	seen := make(map[string]bool, len(doc.Folders))
	for _, entry := range doc.Folders {
		rawPath := strings.TrimSpace(entry.Path)
		if rawPath == "" {
			continue
		}
		absPath := resolveWorkspaceFolderPath(baseDir, rawPath)
		key := canonicalPathKey(absPath)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, buildParsedItem(entry.Name, absPath, false, sourcePath, FormatSublime))
	}
	var warns []string
	// .sublime-workspace 常通过 "project" 字段指向同级 .sublime-project（严格防循环引用与递归深度上限）
	if len(items) == 0 && strings.TrimSpace(doc.Project) != "" && baseDir != "" {
		projPath := resolveWorkspaceFolderPath(baseDir, doc.Project)
		projKey := canonicalPathKey(projPath)
		switch {
		case depth >= maxSublimeProjectDepth:
			warns = append(warns, fmt.Sprintf("sublime project link depth limit reached: %s", filepath.Base(projPath)))
		case projKey != "" && visited[projKey]:
			warns = append(warns, fmt.Sprintf("circular sublime project reference ignored: %s", filepath.Base(projPath)))
		default:
			if info, serr := os.Stat(projPath); serr == nil && !info.IsDir() && info.Size() <= maxUniversalWorkspaceBytes {
				if projRaw, rerr := os.ReadFile(projPath); rerr == nil {
					if sub, perr := parseSublimeWorkspaceVisited(projPath, filepath.Dir(projPath), string(projRaw), visited, depth+1); perr == nil {
						sub.SourcePath = sourcePath
						return sub, nil
					}
				}
			}
		}
	}
	return ParseWorkspaceResult{
		SourcePath:    sourcePath,
		SuggestedName: WorkspaceDisplayNameFromPath(sourcePath),
		Format:        FormatSublime,
		Items:         items,
		Warnings:      warns,
	}, nil
}

func parseVisualStudioSln(sourcePath, baseDir, raw, suggested string) (ParseWorkspaceResult, error) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	items := make([]ParsedWorkspaceItem, 0, 16)
	seen := make(map[string]bool, 16)
	for _, line := range lines {
		m := slnProjectLineRe.FindStringSubmatch(line)
		if len(m) < 4 {
			continue
		}
		typeGUID := strings.ToUpper(strings.TrimSpace(m[1]))
		if typeGUID == slnFolderGUID {
			continue
		}
		projName := strings.TrimSpace(m[2])
		projRel := strings.TrimSpace(m[3])
		if projRel == "" || strings.HasPrefix(strings.ToLower(projRel), "http://") || strings.HasPrefix(strings.ToLower(projRel), "https://") {
			continue
		}
		absTarget := resolveWorkspaceFolderPath(baseDir, projRel)
		absDir := projectFileToDir(absTarget)
		key := canonicalPathKey(absDir)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, buildParsedItem(projName, absDir, false, sourcePath, FormatVisualStudio))
	}
	return ParseWorkspaceResult{
		SourcePath:    sourcePath,
		SuggestedName: suggested,
		Format:        FormatVisualStudio,
		Items:         items,
	}, nil
}

func parseVisualStudioSlnx(sourcePath, baseDir, raw, suggested string) (ParseWorkspaceResult, error) {
	if res, ok := tryParseSlnxContent(sourcePath, baseDir, raw, suggested); ok {
		return res, nil
	}
	return ParseWorkspaceResult{}, fmt.Errorf("parse slnx solution: no projects found")
}

func tryParseSlnxContent(sourcePath, baseDir, raw, suggested string) (ParseWorkspaceResult, bool) {
	type slnxProject struct {
		Path string `xml:"Path,attr"`
	}
	type slnxFolder struct {
		Projects []slnxProject `xml:"Project"`
		Folders  []slnxFolder  `xml:"Folder"`
	}
	type slnxDoc struct {
		XMLName  xml.Name      `xml:"Solution"`
		Projects []slnxProject `xml:"Project"`
		Folders  []slnxFolder  `xml:"Folder"`
	}
	var doc slnxDoc
	if err := xml.Unmarshal([]byte(raw), &doc); err != nil {
		return ParseWorkspaceResult{}, false
	}
	var rawPaths []string
	var walkFolder func(f slnxFolder)
	walkFolder = func(f slnxFolder) {
		for _, p := range f.Projects {
			if strings.TrimSpace(p.Path) != "" {
				rawPaths = append(rawPaths, p.Path)
			}
		}
		for _, sub := range f.Folders {
			walkFolder(sub)
		}
	}
	for _, p := range doc.Projects {
		if strings.TrimSpace(p.Path) != "" {
			rawPaths = append(rawPaths, p.Path)
		}
	}
	for _, f := range doc.Folders {
		walkFolder(f)
	}
	if len(rawPaths) == 0 {
		return ParseWorkspaceResult{}, false
	}
	items := make([]ParsedWorkspaceItem, 0, len(rawPaths))
	seen := make(map[string]bool, len(rawPaths))
	for _, rp := range rawPaths {
		absTarget := resolveWorkspaceFolderPath(baseDir, rp)
		absDir := projectFileToDir(absTarget)
		key := canonicalPathKey(absDir)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, buildParsedItem("", absDir, false, sourcePath, FormatVisualStudio))
	}
	return ParseWorkspaceResult{
		SourcePath:    sourcePath,
		SuggestedName: suggested,
		Format:        FormatVisualStudio,
		Items:         items,
	}, true
}

func tryParseJetBrainsXML(sourcePath, baseDir, raw, suggested string) (ParseWorkspaceResult, bool) {
	dec := xml.NewDecoder(strings.NewReader(raw))
	projectRoot := baseDir
	if strings.EqualFold(filepath.Base(baseDir), ".idea") {
		projectRoot = filepath.Dir(baseDir)
	}
	homeDir, _ := os.UserHomeDir()

	isJetBrains := strings.Contains(raw, "ProjectModuleManager") ||
		strings.Contains(raw, "RecentProjectsManager") ||
		strings.Contains(raw, "$PROJECT_DIR$") ||
		strings.Contains(raw, "$USER_HOME$")
	if !isJetBrains {
		return ParseWorkspaceResult{}, false
	}

	var candidates []string
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "module":
			for _, attr := range se.Attr {
				if attr.Name.Local == "filepath" || attr.Name.Local == "fileurl" {
					v := strings.TrimSpace(attr.Value)
					if v != "" {
						candidates = append(candidates, v)
						break
					}
				}
			}
		case "entry":
			for _, attr := range se.Attr {
				if attr.Name.Local == "key" {
					v := strings.TrimSpace(attr.Value)
					if strings.Contains(v, "/") || strings.Contains(v, `\`) || strings.Contains(v, "$USER_HOME$") {
						candidates = append(candidates, v)
					}
				}
			}
		case "option":
			isPathOpt := false
			val := ""
			for _, attr := range se.Attr {
				if attr.Name.Local == "value" {
					val = strings.TrimSpace(attr.Value)
				}
				if attr.Name.Local == "name" && (attr.Value == "recentPaths" || attr.Value == "openPaths") {
					isPathOpt = true
				}
			}
			if !isPathOpt && val != "" && (strings.HasPrefix(val, "$USER_HOME$") || isWindowsDriveAbs(val) || strings.HasPrefix(val, "/")) {
				candidates = append(candidates, val)
			}
		}
	}

	items := make([]ParsedWorkspaceItem, 0, len(candidates))
	seen := make(map[string]bool, len(candidates))
	for _, rawCand := range candidates {
		s := strings.TrimSpace(rawCand)
		s = strings.TrimPrefix(s, "file://")
		if projectRoot != "" {
			s = strings.ReplaceAll(s, "$PROJECT_DIR$", toPortableSlash(projectRoot))
		}
		if homeDir != "" {
			s = strings.ReplaceAll(s, "$USER_HOME$", toPortableSlash(homeDir))
		}
		absPath := resolveWorkspaceFolderPath(projectRoot, s)
		if strings.HasSuffix(strings.ToLower(absPath), ".iml") {
			dir := filepath.Dir(absPath)
			if strings.EqualFold(filepath.Base(dir), ".idea") {
				dir = filepath.Dir(dir)
			}
			absPath = dir
		}
		key := canonicalPathKey(absPath)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, buildParsedItem("", absPath, false, sourcePath, FormatJetBrains))
	}
	if len(items) == 0 {
		return ParseWorkspaceResult{}, false
	}
	name := suggested
	if strings.EqualFold(filepath.Base(sourcePath), "modules.xml") && projectRoot != "" {
		name = DefaultFolderDisplayName(projectRoot)
	}
	return ParseWorkspaceResult{
		SourcePath:    sourcePath,
		SuggestedName: name,
		Format:        FormatJetBrains,
		Items:         items,
	}, true
}

func parsePnpmWorkspace(sourcePath, baseDir, raw, suggested string) (ParseWorkspaceResult, error) {
	var doc struct {
		Packages []string `yaml:"packages"`
	}
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		return ParseWorkspaceResult{}, fmt.Errorf("parse pnpm-workspace.yaml: %w", err)
	}
	dirs, warns := expandWorkspacePatterns(baseDir, doc.Packages, nil, "package.json")
	items := make([]ParsedWorkspaceItem, 0, len(dirs)+1)
	seen := make(map[string]bool, len(dirs)+1)

	// pnpm 根包始终包含，成员排除规则不作用于根包。
	if baseDir != "" && hasManifestFile(baseDir, "package.json") {
		rootAlias := readPackageJSONName(filepath.Join(baseDir, "package.json"))
		rootNorm := normalizeDisplayPath(baseDir)
		if k := canonicalPathKey(rootNorm); k != "" {
			seen[k] = true
			items = append(items, buildParsedItem(rootAlias, rootNorm, false, sourcePath, FormatPnpm))
		}
	}
	for _, d := range dirs {
		if k := canonicalPathKey(d); k == "" || seen[k] {
			continue
		} else {
			seen[k] = true
		}
		items = append(items, buildParsedItem("", d, false, sourcePath, FormatPnpm))
	}
	name := suggested
	if baseDir != "" && (strings.EqualFold(suggested, "pnpm-workspace") || suggested == "imported_workspace") {
		name = DefaultFolderDisplayName(baseDir)
	}
	return ParseWorkspaceResult{
		SourcePath:    sourcePath,
		SuggestedName: name,
		Format:        FormatPnpm,
		Items:         items,
		Warnings:      warns,
	}, nil
}

func parsePackageJSONWorkspace(sourcePath, baseDir, raw, suggested string) (ParseWorkspaceResult, error) {
	cleaned := stripJSONCommentsAndTrailingCommas(raw)
	var doc struct {
		Name       string          `json:"name"`
		Workspaces json.RawMessage `json:"workspaces"`
	}
	if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
		return ParseWorkspaceResult{}, fmt.Errorf("parse package.json: %w", err)
	}
	var patterns []string
	if len(doc.Workspaces) > 0 {
		if json.Unmarshal(doc.Workspaces, &patterns) != nil {
			var obj struct {
				Packages []string `json:"packages"`
			}
			if json.Unmarshal(doc.Workspaces, &obj) == nil {
				patterns = obj.Packages
			}
		}
	}
	if len(patterns) == 0 {
		return ParseWorkspaceResult{}, fmt.Errorf("package.json has no workspaces field")
	}
	dirs, warns := expandWorkspacePatterns(baseDir, patterns, nil, "package.json")
	items := make([]ParsedWorkspaceItem, 0, len(dirs))
	for _, d := range dirs {
		items = append(items, buildParsedItem("", d, false, sourcePath, FormatNodeWorkspaces))
	}
	name := firstNonEmptyStr(strings.TrimSpace(doc.Name), DefaultFolderDisplayName(baseDir), suggested)
	return ParseWorkspaceResult{
		SourcePath:    sourcePath,
		SuggestedName: name,
		Format:        FormatNodeWorkspaces,
		Items:         items,
		Warnings:      warns,
	}, nil
}

func parseLernaWorkspace(sourcePath, baseDir, raw, suggested string) (ParseWorkspaceResult, error) {
	cleaned := stripJSONCommentsAndTrailingCommas(raw)
	var doc struct {
		Packages []string `json:"packages"`
	}
	if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
		return ParseWorkspaceResult{}, fmt.Errorf("parse lerna.json: %w", err)
	}
	if len(doc.Packages) == 0 {
		doc.Packages = []string{"packages/*"}
	}
	dirs, warns := expandWorkspacePatterns(baseDir, doc.Packages, nil, "package.json")
	items := make([]ParsedWorkspaceItem, 0, len(dirs))
	for _, d := range dirs {
		items = append(items, buildParsedItem("", d, false, sourcePath, FormatNodeWorkspaces))
	}
	name := firstNonEmptyStr(DefaultFolderDisplayName(baseDir), suggested)
	return ParseWorkspaceResult{
		SourcePath:    sourcePath,
		SuggestedName: name,
		Format:        FormatNodeWorkspaces,
		Items:         items,
		Warnings:      warns,
	}, nil
}

func parseRushWorkspace(sourcePath, baseDir, raw, suggested string) (ParseWorkspaceResult, error) {
	cleaned := stripJSONCommentsAndTrailingCommas(raw)
	var doc struct {
		Projects []struct {
			PackageName   string `json:"packageName"`
			ProjectFolder string `json:"projectFolder"`
		} `json:"projects"`
	}
	if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
		return ParseWorkspaceResult{}, fmt.Errorf("parse rush.json: %w", err)
	}
	items := make([]ParsedWorkspaceItem, 0, len(doc.Projects))
	seen := make(map[string]bool, len(doc.Projects))
	for _, pr := range doc.Projects {
		pf := strings.TrimSpace(pr.ProjectFolder)
		if pf == "" {
			continue
		}
		absPath := resolveWorkspaceFolderPath(baseDir, pf)
		key := canonicalPathKey(absPath)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, buildParsedItem(pr.PackageName, absPath, false, sourcePath, FormatNodeWorkspaces))
	}
	name := firstNonEmptyStr(DefaultFolderDisplayName(baseDir), suggested)
	return ParseWorkspaceResult{
		SourcePath:    sourcePath,
		SuggestedName: name,
		Format:        FormatNodeWorkspaces,
		Items:         items,
	}, nil
}

func looksLikeGoWork(trimmed string) bool {
	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	hasGoOrUse := false
	for _, line := range lines {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "use ") || l == "use (" || strings.HasPrefix(l, "use(") {
			hasGoOrUse = true
			break
		}
	}
	return hasGoOrUse && (strings.Contains(trimmed, "\ngo ") || strings.HasPrefix(trimmed, "go ") || strings.Contains(trimmed, "use ("))
}

func parseGoWork(sourcePath, baseDir, raw, suggested string) (ParseWorkspaceResult, error) {
	// 采用官方 golang.org/x/mod/modfile.ParseWork 解析，完整支持带括号/空格的引号路径、注释与多块 use
	wf, err := modfile.ParseWork(firstNonEmptyStr(sourcePath, "go.work"), []byte(raw), nil)
	if err != nil {
		return ParseWorkspaceResult{}, fmt.Errorf("parse go.work: %w", err)
	}
	items := make([]ParsedWorkspaceItem, 0, len(wf.Use))
	seen := make(map[string]bool, len(wf.Use))
	for _, u := range wf.Use {
		rd := strings.TrimSpace(u.Path)
		if rd == "" {
			continue
		}
		absPath := resolveWorkspaceFolderPath(baseDir, rd)
		key := canonicalPathKey(absPath)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, buildParsedItem("", absPath, false, sourcePath, FormatGoWork))
	}
	name := suggested
	if baseDir != "" && (strings.EqualFold(suggested, "go.work") || suggested == "imported_workspace") {
		name = DefaultFolderDisplayName(baseDir)
	}
	return ParseWorkspaceResult{
		SourcePath:    sourcePath,
		SuggestedName: name,
		Format:        FormatGoWork,
		Items:         items,
	}, nil
}

func parseCargoWorkspace(sourcePath, baseDir, raw, suggested string) (ParseWorkspaceResult, error) {
	var doc struct {
		Package struct {
			Name string `toml:"name"`
		} `toml:"package"`
		Workspace struct {
			Members []string `toml:"members"`
			Exclude []string `toml:"exclude"`
		} `toml:"workspace"`
	}
	md, err := toml.Decode(raw, &doc)
	if err != nil {
		return ParseWorkspaceResult{}, fmt.Errorf("parse Cargo.toml: %w", err)
	}
	if !md.IsDefined("workspace") {
		return ParseWorkspaceResult{}, fmt.Errorf("Cargo.toml has no [workspace] table")
	}
	dirs, warns := expandWorkspacePatterns(baseDir, doc.Workspace.Members, doc.Workspace.Exclude, "Cargo.toml")
	items := make([]ParsedWorkspaceItem, 0, len(dirs)+1)
	seen := make(map[string]bool, len(dirs)+1)

	// 按官方 Cargo 规范：同时声明 [workspace] 与 [package] 时，根包隐式作为工作区成员
	if md.IsDefined("package") && baseDir != "" && !isExcludedByPatterns(baseDir, baseDir, doc.Workspace.Exclude) {
		rootNorm := normalizeDisplayPath(baseDir)
		if k := canonicalPathKey(rootNorm); k != "" {
			seen[k] = true
			items = append(items, buildParsedItem(strings.TrimSpace(doc.Package.Name), rootNorm, false, sourcePath, FormatCargo))
		}
	}
	for _, d := range dirs {
		if k := canonicalPathKey(d); k == "" || seen[k] {
			continue
		} else {
			seen[k] = true
		}
		items = append(items, buildParsedItem("", d, false, sourcePath, FormatCargo))
	}
	name := firstNonEmptyStr(strings.TrimSpace(doc.Package.Name), DefaultFolderDisplayName(baseDir), suggested)
	return ParseWorkspaceResult{
		SourcePath:    sourcePath,
		SuggestedName: name,
		Format:        FormatCargo,
		Items:         items,
		Warnings:      warns,
	}, nil
}

func parsePyProjectWorkspace(sourcePath, baseDir, raw, suggested string) (ParseWorkspaceResult, error) {
	var doc struct {
		Project struct {
			Name string `toml:"name"`
		} `toml:"project"`
		Tool struct {
			UV struct {
				Workspace struct {
					Members []string `toml:"members"`
					Exclude []string `toml:"exclude"`
				} `toml:"workspace"`
			} `toml:"uv"`
		} `toml:"tool"`
	}
	md, err := toml.Decode(raw, &doc)
	if err != nil {
		return ParseWorkspaceResult{}, fmt.Errorf("parse pyproject.toml: %w", err)
	}
	if !md.IsDefined("tool", "uv", "workspace") {
		return ParseWorkspaceResult{}, fmt.Errorf("pyproject.toml has no [tool.uv.workspace] table")
	}
	dirs, warns := expandWorkspacePatterns(baseDir, doc.Tool.UV.Workspace.Members, doc.Tool.UV.Workspace.Exclude, "pyproject.toml")
	items := make([]ParsedWorkspaceItem, 0, len(dirs)+1)
	seen := make(map[string]bool, len(dirs)+1)

	// 按官方 uv 规范：声明 [project] 与 [tool.uv.workspace] 时，根项目隐式包含于工作区
	if md.IsDefined("project") && baseDir != "" && !isExcludedByPatterns(baseDir, baseDir, doc.Tool.UV.Workspace.Exclude) {
		rootNorm := normalizeDisplayPath(baseDir)
		if k := canonicalPathKey(rootNorm); k != "" {
			seen[k] = true
			items = append(items, buildParsedItem(strings.TrimSpace(doc.Project.Name), rootNorm, false, sourcePath, FormatPyProject))
		}
	}
	for _, d := range dirs {
		if k := canonicalPathKey(d); k == "" || seen[k] {
			continue
		} else {
			seen[k] = true
		}
		items = append(items, buildParsedItem("", d, false, sourcePath, FormatPyProject))
	}
	name := firstNonEmptyStr(strings.TrimSpace(doc.Project.Name), DefaultFolderDisplayName(baseDir), suggested)
	return ParseWorkspaceResult{
		SourcePath:    sourcePath,
		SuggestedName: name,
		Format:        FormatPyProject,
		Items:         items,
		Warnings:      warns,
	}, nil
}

func parseGenericStructured(val any, sourcePath, baseDir, suggested string, format WorkspaceFormat) (ParseWorkspaceResult, bool) {
	type rawEntry struct {
		name   string
		path   string
		pinned bool
	}
	var collected []rawEntry
	wsName := ""

	var extractSlice func(list []any)
	extractSlice = func(list []any) {
		for _, elem := range list {
			switch v := elem.(type) {
			case string:
				if s := strings.TrimSpace(v); s != "" {
					collected = append(collected, rawEntry{path: s})
				}
			case map[string]any:
				p := firstStringField(v, "path", "dir", "directory", "folder", "root", "projectFolder", "project_folder", "location", "cwd")
				if p == "" {
					if u := firstStringField(v, "uri", "url"); u != "" {
						p = resolveURIPath(u)
					}
				}
				if p == "" {
					continue
				}
				nm := firstStringField(v, "name", "alias", "title", "label", "packageName", "package_name")
				pin, _ := v["pinned"].(bool)
				collected = append(collected, rawEntry{name: nm, path: p, pinned: pin})
			}
		}
	}

	switch root := val.(type) {
	case []any:
		extractSlice(root)
	case map[string]any:
		wsName = firstStringField(root, "name", "title", "workspace", "workspaceName", "workspace_name")
		candidateKeys := []string{"folders", "projects", "workspaces", "paths", "roots", "directories", "dirs", "repos", "members", "packages"}
		for _, k := range candidateKeys {
			rawField, ok := root[k]
			if !ok {
				continue
			}
			switch fv := rawField.(type) {
			case []any:
				extractSlice(fv)
			case map[string]any:
				for _, subKey := range []string{"packages", "members", "folders", "paths"} {
					if subList, ok := fv[subKey].([]any); ok {
						extractSlice(subList)
					}
				}
			}
		}
	}

	if len(collected) == 0 {
		return ParseWorkspaceResult{}, false
	}

	items := make([]ParsedWorkspaceItem, 0, len(collected))
	seen := make(map[string]bool, len(collected))
	for _, entry := range collected {
		rawPath := strings.TrimSpace(entry.path)
		if rawPath == "" {
			continue
		}
		if strings.ContainsAny(rawPath, "*?[") && baseDir != "" {
			dirs, _ := expandWorkspacePatterns(baseDir, []string{rawPath}, nil, "")
			for _, d := range dirs {
				key := canonicalPathKey(d)
				if key == "" || seen[key] {
					continue
				}
				seen[key] = true
				items = append(items, buildParsedItem("", d, entry.pinned, sourcePath, format))
			}
			continue
		}
		absPath := resolveWorkspaceFolderPath(baseDir, rawPath)
		key := canonicalPathKey(absPath)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, buildParsedItem(entry.name, absPath, entry.pinned, sourcePath, format))
	}
	if len(items) == 0 {
		return ParseWorkspaceResult{}, false
	}
	return ParseWorkspaceResult{
		SourcePath:    sourcePath,
		SuggestedName: firstNonEmptyStr(wsName, suggested),
		Format:        format,
		Items:         items,
	}, true
}

func parseTextPathList(sourcePath, baseDir, raw, suggested string) ParseWorkspaceResult {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	items := make([]ParsedWorkspaceItem, 0, len(lines))
	seen := make(map[string]bool, len(lines))

	for _, line := range lines {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "//") || strings.HasPrefix(s, ";") {
			continue
		}
		// 去掉常见列表前缀（如 "- ", "* "）
		if strings.HasPrefix(s, "- ") || strings.HasPrefix(s, "* ") {
			s = strings.TrimSpace(s[2:])
		}
		alias := ""
		pathPart := s
		for _, sep := range []string{"=", "|", "\t"} {
			if idx := strings.Index(s, sep); idx > 0 {
				left := strings.TrimSpace(s[:idx])
				right := strings.TrimSpace(s[idx+len(sep):])
				if left != "" && right != "" && !strings.ContainsAny(left, `/\`) && looksLikeTextListPath(baseDir, right) {
					alias = strings.Trim(left, `"'`)
					pathPart = right
					break
				}
			}
		}
		pathPart = strings.Trim(strings.TrimSpace(pathPart), `"'`)
		if pathPart == "" || !looksLikeTextListPath(baseDir, pathPart) {
			continue
		}
		if strings.HasPrefix(strings.ToLower(pathPart), "file://") || strings.HasPrefix(strings.ToLower(pathPart), "vscode-remote://") {
			pathPart = resolveURIPath(pathPart)
		}
		absPath := resolveWorkspaceFolderPath(baseDir, pathPart)
		key := canonicalPathKey(absPath)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, buildParsedItem(alias, absPath, false, sourcePath, FormatTextList))
	}
	return ParseWorkspaceResult{
		SourcePath:    sourcePath,
		SuggestedName: suggested,
		Format:        FormatTextList,
		Items:         items,
	}
}

func looksLikePathToken(s string) bool {
	t := strings.Trim(strings.TrimSpace(s), `"'`)
	if t == "" {
		return false
	}
	low := strings.ToLower(t)
	if strings.HasPrefix(low, "file://") || strings.HasPrefix(low, "vscode-remote://") {
		return true
	}
	if isWindowsDriveAbs(t) || isUNCPath(t) || strings.HasPrefix(t, "/") || strings.HasPrefix(t, "./") || strings.HasPrefix(t, "../") || strings.HasPrefix(t, `.\`) || strings.HasPrefix(t, `..\`) || strings.HasPrefix(t, "~/") || strings.HasPrefix(t, `~\`) {
		return true
	}
	return strings.Contains(t, "/") || strings.Contains(t, `\`)
}

// looksLikeTextListPath 允许纯文本清单同时包含带分隔符路径与普通单段相对目录名（如 agent_deck、llysc）
func looksLikeTextListPath(baseDir, s string) bool {
	t := strings.Trim(strings.TrimSpace(s), `"'`)
	if t == "" {
		return false
	}
	if looksLikePathToken(t) {
		return true
	}
	if strings.Contains(t, "://") || strings.ContainsAny(t, `{}[]<>|*?";,:`+"\t") {
		return false
	}
	if baseDir != "" {
		if _, err := os.Stat(filepath.Join(baseDir, t)); err == nil {
			return true
		}
	}
	runes := []rune(t)
	if len(runes) > 128 {
		return false
	}
	spaces := 0
	hasAlphaNum := false
	for _, r := range runes {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			hasAlphaNum = true
		}
		if unicode.IsSpace(r) {
			spaces++
			if spaces > 1 {
				return false
			}
		}
	}
	return hasAlphaNum
}

func splitWorkspacePatterns(includePatterns, excludePatterns []string) (pos, neg []string) {
	for _, raw := range includePatterns {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "!") {
			neg = append(neg, strings.TrimSpace(p[1:]))
		} else {
			pos = append(pos, p)
		}
	}
	for _, raw := range excludePatterns {
		if p := strings.TrimSpace(raw); p != "" {
			neg = append(neg, p)
		}
	}
	return pos, neg
}

func hasManifestFile(dirPath, manifestFile string) bool {
	if manifestFile == "" || dirPath == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(dirPath, manifestFile))
	return err == nil && !info.IsDir()
}

func readPackageJSONName(pkgPath string) string {
	raw, err := os.ReadFile(pkgPath)
	if err != nil {
		return ""
	}
	var pkg struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &pkg) == nil {
		return strings.TrimSpace(pkg.Name)
	}
	return ""
}

type compiledGlobPattern struct {
	raw                string
	clean              string
	segments           []string
	hasGlobMeta        []bool
	literalPrefix      string
	trailingDoubleStar bool
}

func compileWorkspaceGlobPattern(rawPat, cleanPat string) compiledGlobPattern {
	cp := compiledGlobPattern{
		raw:   rawPat,
		clean: cleanPat,
	}
	trimmed := strings.Trim(cleanPat, "/")
	if trimmed == "" {
		cp.segments = []string{""}
		cp.hasGlobMeta = []bool{false}
		return cp
	}
	rawSegs := strings.Split(trimmed, "/")
	segs := make([]string, 0, len(rawSegs))
	hasMeta := make([]bool, 0, len(rawSegs))
	prefixParts := make([]string, 0, len(rawSegs))
	collectingPrefix := !strings.HasPrefix(cleanPat, "/")

	for _, seg := range rawSegs {
		if seg == "**" {
			collectingPrefix = false
			if len(segs) > 0 && segs[len(segs)-1] == "**" {
				continue
			}
			segs = append(segs, "**")
			hasMeta = append(hasMeta, false)
			continue
		}
		meta := strings.ContainsAny(seg, "*?[")
		if collectingPrefix {
			if meta || seg == "" || seg == "." || seg == ".." {
				collectingPrefix = false
			} else {
				prefixParts = append(prefixParts, seg)
			}
		}
		segs = append(segs, strings.ToLower(seg))
		hasMeta = append(hasMeta, meta)
	}
	cp.segments = segs
	cp.hasGlobMeta = hasMeta
	cp.literalPrefix = strings.Join(prefixParts, "/")
	cp.trailingDoubleStar = len(segs) > 0 && segs[len(segs)-1] == "**"
	return cp
}

func compileWorkspaceGlobPatterns(patterns []string) []compiledGlobPattern {
	if len(patterns) == 0 {
		return nil
	}
	out := make([]compiledGlobPattern, 0, len(patterns))
	for _, p := range patterns {
		clean := normalizeWorkspacePattern(p)
		if clean == "" {
			continue
		}
		out = append(out, compileWorkspaceGlobPattern(p, clean))
	}
	return out
}

func (cp compiledGlobPattern) matchLowerSegments(tgtLower []string) bool {
	return matchSegmentsLower(cp.segments, tgtLower, cp.hasGlobMeta)
}

func splitLowerSlashSegments(slashPath string) []string {
	trimmed := strings.Trim(slashPath, "/")
	if trimmed == "" {
		return []string{""}
	}
	return strings.Split(strings.ToLower(trimmed), "/")
}

func matchCompiledExcludes(compiledNeg []compiledGlobPattern, tgtLower []string) (excluded bool, pruneSubtree bool) {
	for i := range compiledNeg {
		if compiledNeg[i].matchLowerSegments(tgtLower) {
			excluded = true
			if compiledNeg[i].trailingDoubleStar {
				return true, true
			}
		}
	}
	return excluded, false
}

// expandWorkspacePatterns 展开 pnpm / npm / Cargo / uv 的 glob 模式并过滤排除规则（深层 ** 匹配 + 清单文件识别 + 截断告警）
func expandWorkspacePatterns(baseDir string, includePatterns, excludePatterns []string, manifestFile string) ([]string, []string) {
	pos, neg := splitWorkspacePatterns(includePatterns, excludePatterns)
	compiledNeg := compileWorkspaceGlobPatterns(neg)

	var dirs []string
	var warns []string
	seen := map[string]bool{}

	addDir := func(p string) {
		norm := normalizeDisplayPath(p)
		key := canonicalPathKey(norm)
		if key == "" || seen[key] {
			return
		}
		if isExcludedByCompiledPatterns(baseDir, norm, compiledNeg) {
			return
		}
		seen[key] = true
		dirs = append(dirs, norm)
	}

	var deepPatterns []compiledGlobPattern
	for _, pat := range pos {
		cleanPat := normalizeWorkspacePattern(pat)
		if cleanPat == "" || cleanPat == "." {
			if baseDir != "" {
				addDir(baseDir)
			}
			continue
		}
		if !strings.ContainsAny(cleanPat, "*?[") {
			addDir(resolveWorkspaceFolderPath(baseDir, cleanPat))
			continue
		}
		if strings.TrimSpace(baseDir) == "" {
			warns = append(warns, fmt.Sprintf("skipped glob without base directory: %s", pat))
			continue
		}
		if !strings.Contains(cleanPat, "**") {
			matched := matchSingleLevelGlobDirs(baseDir, cleanPat, compiledNeg, manifestFile)
			if len(matched) == 0 {
				warns = append(warns, fmt.Sprintf("pattern matched no folders: %s", pat))
				continue
			}
			for _, m := range matched {
				addDir(m)
			}
			continue
		}
		deepPatterns = append(deepPatterns, compileWorkspaceGlobPattern(pat, cleanPat))
	}

	if len(deepPatterns) > 0 {
		matchedPerPat, deepWarns := matchWorkspaceDoubleStarPatterns(baseDir, deepPatterns, compiledNeg, manifestFile)
		if len(deepWarns) > 0 {
			warns = append(warns, deepWarns...)
		}
		for i, cp := range deepPatterns {
			matched := matchedPerPat[i]
			if len(matched) == 0 {
				warns = append(warns, fmt.Sprintf("pattern matched no folders: %s", cp.raw))
				continue
			}
			for _, m := range matched {
				addDir(m)
			}
		}
	}

	sort.Slice(dirs, func(i, j int) bool { return NaturalLess(dirs[i], dirs[j]) })
	return dirs, warns
}

func matchSingleLevelGlobDirs(baseDir, slashPattern string, compiledNeg []compiledGlobPattern, manifestFile string) []string {
	matches, err := filepath.Glob(filepath.Join(baseDir, filepath.FromSlash(slashPattern)))
	if err != nil {
		return nil
	}
	rawDirs := make([]string, 0, len(matches))
	for _, m := range matches {
		if info, serr := os.Stat(m); serr == nil && info.IsDir() {
			if !isExcludedByCompiledPatterns(baseDir, m, compiledNeg) {
				rawDirs = append(rawDirs, m)
			}
		}
	}
	if manifestFile != "" && len(rawDirs) > 0 {
		var withManifest []string
		for _, d := range rawDirs {
			if hasManifestFile(d, manifestFile) {
				withManifest = append(withManifest, d)
			}
		}
		if len(withManifest) > 0 {
			return withManifest
		}
	}
	return rawDirs
}

func matchWorkspaceGlobDirs(baseDir, slashPattern string, negPatterns []string, manifestFile string) ([]string, []string) {
	compiledNeg := compileWorkspaceGlobPatterns(negPatterns)
	// 简单单层 glob（如 packages/*）直接使用 filepath.Glob 极速匹配
	if !strings.Contains(slashPattern, "**") {
		return matchSingleLevelGlobDirs(baseDir, slashPattern, compiledNeg, manifestFile), nil
	}
	cp := compileWorkspaceGlobPattern(slashPattern, slashPattern)
	matchedPerPat, warns := matchWorkspaceDoubleStarPatterns(baseDir, []compiledGlobPattern{cp}, compiledNeg, manifestFile)
	if len(matchedPerPat) == 0 {
		return nil, warns
	}
	return matchedPerPat[0], warns
}

func filterDoubleStarMatchedDirs(matched []string, parentsWithChildren map[string]bool, manifestFile string) []string {
	if len(matched) == 0 {
		return nil
	}
	// 对于 pnpm/npm/Cargo/uv 的 ** 通配符：优先只返回真实包含清单文件的项目目录，避免把中间容器目录误当成项目
	if manifestFile != "" {
		var withManifest []string
		for _, d := range matched {
			if hasManifestFile(d, manifestFile) {
				withManifest = append(withManifest, d)
			}
		}
		if len(withManifest) > 0 {
			return withManifest
		}
		// 若整个匹配集均不含清单文件（例如纯空目录结构），仅保留叶子目录过滤中间容器目录
		var leaves []string
		for _, dir := range matched {
			if !parentsWithChildren[canonicalPathKey(dir)] {
				leaves = append(leaves, dir)
			}
		}
		return leaves
	}
	return matched
}

func matchWorkspaceDoubleStarPatterns(baseDir string, patterns []compiledGlobPattern, compiledNeg []compiledGlobPattern, manifestFile string) ([][]string, []string) {
	// 含 ** 的深层 glob 遍历：按静态字面目录前缀收窄并合并共享遍历根，排除子树直接 SkipDir 剪枝
	const maxDepth = 16
	const maxVisitedDirs = 12000

	type indexedPattern struct {
		idx int
		cp  compiledGlobPattern
	}
	type walkGroup struct {
		prefix   string
		patterns []indexedPattern
	}

	sorted := make([]indexedPattern, len(patterns))
	for i, cp := range patterns {
		sorted[i] = indexedPattern{idx: i, cp: cp}
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		return len(sorted[i].cp.literalPrefix) < len(sorted[j].cp.literalPrefix)
	})

	var groups []walkGroup
	for _, item := range sorted {
		merged := false
		for gi := range groups {
			gp := groups[gi].prefix
			if gp == "" || gp == item.cp.literalPrefix || strings.HasPrefix(item.cp.literalPrefix, gp+"/") {
				groups[gi].patterns = append(groups[gi].patterns, item)
				merged = true
				break
			}
		}
		if !merged {
			groups = append(groups, walkGroup{
				prefix:   item.cp.literalPrefix,
				patterns: []indexedPattern{item},
			})
		}
	}

	rootClean := filepath.Clean(baseDir)
	results := make([][]string, len(patterns))
	var warns []string

	for _, g := range groups {
		walkRoot := rootClean
		if g.prefix != "" {
			walkRoot = filepath.Join(rootClean, filepath.FromSlash(g.prefix))
			info, err := os.Stat(walkRoot)
			if err != nil || !info.IsDir() {
				continue
			}
		}

		groupMatches := make([][]string, len(g.patterns))
		parentsWithChildren := make(map[string]bool)
		visited := 0
		depthTruncated := false
		countTruncated := false

		_ = filepath.WalkDir(walkRoot, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			if p == rootClean {
				return nil
			}
			parentsWithChildren[canonicalPathKey(filepath.Dir(p))] = true
			if searchSkipDirs[strings.ToLower(d.Name())] {
				return filepath.SkipDir
			}
			visited++
			if visited > maxVisitedDirs {
				countTruncated = true
				return fs.SkipAll
			}
			rel, rerr := filepath.Rel(rootClean, p)
			if rerr != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			depth := strings.Count(relSlash, "/") + 1
			tgtLower := splitLowerSlashSegments(relSlash)

			excluded, pruneSubtree := matchCompiledExcludes(compiledNeg, tgtLower)
			if pruneSubtree {
				return filepath.SkipDir
			}
			if !excluded {
				for pi := range g.patterns {
					if g.patterns[pi].cp.matchLowerSegments(tgtLower) {
						groupMatches[pi] = append(groupMatches[pi], p)
					}
				}
			}
			if depth >= maxDepth {
				depthTruncated = true
				return filepath.SkipDir
			}
			return nil
		})

		for pi, item := range g.patterns {
			if depthTruncated {
				warns = append(warns, fmt.Sprintf("glob %q reached max depth (%d); deeper folders may be omitted", item.cp.clean, maxDepth))
			}
			if countTruncated {
				warns = append(warns, fmt.Sprintf("glob %q reached scan limit (%d dirs); results may be truncated", item.cp.clean, maxVisitedDirs))
			}
			results[item.idx] = filterDoubleStarMatchedDirs(groupMatches[pi], parentsWithChildren, manifestFile)
		}
	}

	return results, warns
}

func isExcludedByCompiledPatterns(baseDir, absDir string, compiledNeg []compiledGlobPattern) bool {
	if len(compiledNeg) == 0 || baseDir == "" {
		return false
	}
	rel, err := filepath.Rel(baseDir, absDir)
	if err != nil {
		return false
	}
	tgtLower := splitLowerSlashSegments(filepath.ToSlash(rel))
	excluded, _ := matchCompiledExcludes(compiledNeg, tgtLower)
	return excluded
}

func isExcludedByPatterns(baseDir, absDir string, negPatterns []string) bool {
	if len(negPatterns) == 0 || baseDir == "" {
		return false
	}
	return isExcludedByCompiledPatterns(baseDir, absDir, compileWorkspaceGlobPatterns(negPatterns))
}

func normalizeWorkspacePattern(pattern string) string {
	clean := strings.ReplaceAll(strings.TrimSpace(pattern), `\`, "/")
	if clean == "" {
		return ""
	}
	return path.Clean(clean)
}

func globMatchDoubleStar(pattern, target string) bool {
	cp := compileWorkspaceGlobPattern(pattern, pattern)
	return cp.matchLowerSegments(splitLowerSlashSegments(target))
}

func matchSegments(pat, tgt []string) bool {
	pi, ti := 0, 0
	starPi := -1
	starTi := 0
	for ti < len(tgt) {
		if pi < len(pat) && pat[pi] == "**" {
			starPi = pi
			starTi = ti
			pi++
			continue
		}
		if pi < len(pat) {
			pLow := strings.ToLower(pat[pi])
			tLow := strings.ToLower(tgt[ti])
			if matchSingleSegmentLower(pLow, tLow, strings.ContainsAny(pLow, "*?[")) {
				pi++
				ti++
				continue
			}
		}
		if starPi != -1 {
			starTi++
			ti = starTi
			pi = starPi + 1
			continue
		}
		return false
	}
	for pi < len(pat) && pat[pi] == "**" {
		pi++
	}
	return pi == len(pat)
}

func matchSegmentsLower(pat, tgt []string, hasMeta []bool) bool {
	pi, ti := 0, 0
	starPi := -1
	starTi := 0
	for ti < len(tgt) {
		if pi < len(pat) && pat[pi] == "**" {
			starPi = pi
			starTi = ti
			pi++
			continue
		}
		if pi < len(pat) && matchSingleSegmentLower(pat[pi], tgt[ti], hasMeta != nil && hasMeta[pi]) {
			pi++
			ti++
			continue
		}
		if starPi != -1 {
			starTi++
			ti = starTi
			pi = starPi + 1
			continue
		}
		return false
	}
	for pi < len(pat) && pat[pi] == "**" {
		pi++
	}
	return pi == len(pat)
}

func matchSingleSegmentLower(patSeg, tgtSeg string, hasMeta bool) bool {
	if !hasMeta {
		return patSeg == tgtSeg
	}
	ok, err := path.Match(patSeg, tgtSeg)
	return err == nil && ok
}

func projectFileToDir(absPath string) string {
	ext := strings.ToLower(filepath.Ext(absPath))
	switch ext {
	case ".csproj", ".vbproj", ".fsproj", ".vcxproj", ".sqlproj", ".shproj", ".esproj", ".njsproj", ".pyproj", ".dcproj", ".wapproj", ".iml":
		return filepath.Dir(absPath)
	}
	if info, err := os.Stat(absPath); err == nil && !info.IsDir() {
		return filepath.Dir(absPath)
	}
	return absPath
}

func resolveURIPath(rawURI string) string {
	s := strings.TrimSpace(rawURI)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return s
	}
	switch strings.ToLower(u.Scheme) {
	case "file":
		// url.Parse 已对 u.Path 执行一次 percent-decoding，严禁再次 PathUnescape 避免 %2520 双重解码
		p := u.Path
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			return normalizeDisplayPath("//" + u.Host + p)
		}
		// Windows file:///D:/code 或 file:///c%3A/Users
		if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		return normalizeDisplayPath(p)
	case "vscode-remote":
		// vscode-remote://wsl+Ubuntu-24.04/home/ssx/proj（u.Host / u.Path 均已由 url.Parse 单次解码）
		host := u.Host
		p := u.Path
		if strings.HasPrefix(strings.ToLower(host), "wsl+") {
			distro := strings.TrimSpace(host[4:])
			if distro != "" {
				if isWindowsRuntime() {
					return normalizeDisplayPath(`\\wsl.localhost\` + distro + strings.ReplaceAll(p, "/", `\`))
				}
				return normalizeDisplayPath("//wsl.localhost/" + distro + p)
			}
		}
		return normalizeDisplayPath(p)
	default:
		return s
	}
}

func buildParsedItem(alias, absPath string, pinned bool, sourceFile string, format WorkspaceFormat) ParsedWorkspaceItem {
	normPath := normalizeDisplayPath(absPath)
	name := strings.TrimSpace(alias)
	if name == "" {
		name = DefaultFolderDisplayName(normPath)
	}
	exists := false
	isDir := false
	if info, err := os.Stat(normPath); err == nil {
		exists = true
		isDir = info.IsDir()
	}
	return ParsedWorkspaceItem{
		ID:           FolderIDForPath(normPath),
		Name:         name,
		OrigName:     name,
		Path:         normPath,
		Pinned:       pinned,
		Exists:       exists,
		IsDir:        isDir,
		Selected:     exists && isDir,
		SourceFile:   sourceFile,
		SourceFormat: format,
	}
}

func firstStringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
