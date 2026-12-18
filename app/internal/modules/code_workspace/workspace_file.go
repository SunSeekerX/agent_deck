package codews

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"agent_deck/internal/core/config"
)

const (
	// WorkspaceFileExt 是 AgentDeck 自有工作区配置文件的标准后缀
	WorkspaceFileExt = ".deck_ws.json"
	// WorkspaceSchemaVersion 标识当前自有工作区配置文件格式版本
	WorkspaceSchemaVersion = 1
)

// WorkspaceFolderEntry 表示写入 .deck_ws.json 的单条文件夹记录（简洁、可读、可手改）
type WorkspaceFolderEntry struct {
	Path   string `json:"path"`
	Name   string `json:"name,omitempty"`
	Pinned bool   `json:"pinned,omitempty"`
}

// WorkspaceDocument 表示 AgentDeck 专属简洁工作区文件格式（只管文件夹清单，不掺杂 UI 布局态）
type WorkspaceDocument struct {
	Version int                    `json:"version"`
	Name    string                 `json:"name,omitempty"`
	Folders []WorkspaceFolderEntry `json:"folders"`
}

// rawWorkspaceDocument 用于宽松读取（同时支持对象条目与纯路径字符串简写）
type rawWorkspaceDocument struct {
	Version int               `json:"version"`
	Name    string            `json:"name"`
	Folders []json.RawMessage `json:"folders"`
}

// IsAgentDeckWorkspaceFile 判断文件路径是否为 AgentDeck 原生工作区格式
func IsAgentDeckWorkspaceFile(p string) bool {
	low := strings.ToLower(strings.TrimSpace(p))
	return strings.HasSuffix(low, WorkspaceFileExt) || strings.HasSuffix(low, ".deckws") || strings.HasSuffix(low, ".adws")
}

// WorkspaceDisplayNameFromPath 从工作区文件路径推导出易读的工作区名称
func WorkspaceDisplayNameFromPath(p string) string {
	base := filepath.Base(strings.TrimSpace(p))
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "workspace"
	}
	low := strings.ToLower(base)
	for _, suf := range []string{WorkspaceFileExt, ".code-workspace", ".sublime-project", ".sublime-workspace", ".deckws", ".adws", ".slnx", ".sln", ".yaml", ".yml", ".toml", ".json", ".xml", ".txt", ".list"} {
		if strings.HasSuffix(low, suf) && len(base) > len(suf) {
			return base[:len(base)-len(suf)]
		}
	}
	return base
}

// SanitizeWorkspaceFileName 将工作区显示名规范化为仅含安全字符和下划线的文件名（带 .deck_ws.json 后缀）
func SanitizeWorkspaceFileName(name string) string {
	trimmed := strings.TrimSpace(name)
	trimmed = strings.TrimSuffix(trimmed, WorkspaceFileExt)
	trimmed = strings.TrimSuffix(trimmed, ".json")
	var b strings.Builder
	lastUnderscore := false
	for _, r := range trimmed {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(unicode.ToLower(r))
			lastUnderscore = false
		case r == '_' || r == '-' || unicode.IsSpace(r) || r == '.':
			if b.Len() > 0 && !lastUnderscore {
				b.WriteByte('_')
				lastUnderscore = true
			}
		}
	}
	stem := strings.Trim(b.String(), "_")
	if stem == "" {
		stem = "workspace"
	}
	if len([]rune(stem)) > 48 {
		stem = string([]rune(stem)[:48])
		stem = strings.TrimRight(stem, "_")
	}
	if stem == "" {
		stem = "workspace"
	}
	return stem + WorkspaceFileExt
}

// UniqueManagedWorkspacePath 在托管工作区目录下生成不与既有文件冲突的目标路径
func UniqueManagedWorkspacePath(workspacesDir, name string) string {
	fileName := SanitizeWorkspaceFileName(name)
	stem := strings.TrimSuffix(fileName, WorkspaceFileExt)
	candidate := filepath.Join(workspacesDir, fileName)
	if _, err := os.Stat(candidate); os.IsNotExist(err) {
		return candidate
	}
	for i := 2; i < 1000; i++ {
		next := filepath.Join(workspacesDir, fmt.Sprintf("%s_%d%s", stem, i, WorkspaceFileExt))
		if _, err := os.Stat(next); os.IsNotExist(err) {
			return next
		}
	}
	return candidate
}

// DefaultFolderDisplayName 返回目录路径对应的默认显示名
func DefaultFolderDisplayName(absPath string) string {
	if hid, rp, ok := ParseRemoteSSHURI(absPath); ok {
		base := RemoteSSHBaseName(BuildRemoteSSHURI(hid, rp))
		if base == "" || base == "/" {
			return hid + ":/"
		}
		return hid + ":" + base
	}
	clean := normalizeDisplayPath(absPath)
	if clean == "" {
		return ""
	}
	base := filepath.Base(clean)
	if base == "" || base == "." || base == string(filepath.Separator) || base == "/" {
		return clean
	}
	return base
}

// LoadWorkspaceFile 读取并解析 AgentDeck 专属工作区文件（支持 JSONC 注释、尾随逗号与字符串路径简写）
func LoadWorkspaceFile(wsFilePath string) (WorkspaceDocument, []WorkspaceFolder, error) {
	cleanWS := filepath.Clean(strings.TrimSpace(wsFilePath))
	if cleanWS == "" || cleanWS == "." {
		return WorkspaceDocument{}, nil, fmt.Errorf("workspace file path is empty")
	}
	raw, err := os.ReadFile(cleanWS)
	if err != nil {
		return WorkspaceDocument{}, nil, fmt.Errorf("read workspace file: %w", err)
	}
	return ParseWorkspaceDocumentContent(cleanWS, filepath.Dir(cleanWS), string(raw))
}

// ParseWorkspaceDocumentContent 从文本内容解析 AgentDeck 工作区文档
func ParseWorkspaceDocumentContent(wsFilePath, baseDir, raw string) (WorkspaceDocument, []WorkspaceFolder, error) {
	cleaned := stripJSONCommentsAndTrailingCommas(strings.TrimPrefix(raw, "\uFEFF"))
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(cleaned), &fields); err != nil {
		return WorkspaceDocument{}, nil, fmt.Errorf("parse deck workspace file: %w", err)
	}
	if fields == nil || !strings.HasPrefix(strings.TrimSpace(string(fields["folders"])), "[") {
		return WorkspaceDocument{}, nil, fmt.Errorf("deck workspace requires a folders array")
	}
	var rawDoc rawWorkspaceDocument
	if err := json.Unmarshal([]byte(cleaned), &rawDoc); err != nil {
		return WorkspaceDocument{}, nil, fmt.Errorf("parse deck workspace file: %w", err)
	}

	docName := strings.TrimSpace(rawDoc.Name)
	if docName == "" && strings.TrimSpace(wsFilePath) != "" {
		docName = WorkspaceDisplayNameFromPath(wsFilePath)
	}
	ver := rawDoc.Version
	if ver <= 0 {
		ver = WorkspaceSchemaVersion
	}
	if ver != WorkspaceSchemaVersion {
		return WorkspaceDocument{}, nil, fmt.Errorf("unsupported deck workspace version: %d", ver)
	}

	doc := WorkspaceDocument{
		Version: ver,
		Name:    docName,
		Folders: make([]WorkspaceFolderEntry, 0, len(rawDoc.Folders)),
	}
	folders := make([]WorkspaceFolder, 0, len(rawDoc.Folders))
	seen := make(map[string]bool, len(rawDoc.Folders))

	for index, rawItem := range rawDoc.Folders {
		var entryPath, entryName string
		var entryPinned bool

		if strings.TrimSpace(string(rawItem)) == "null" {
			return WorkspaceDocument{}, nil, fmt.Errorf("folders[%d] must be a path string or folder object", index)
		}
		var strPath string
		if err := json.Unmarshal(rawItem, &strPath); err == nil {
			if IsRemoteSSHURI(strPath) {
				entryPath = strPath
			} else {
				entryPath = strings.TrimSpace(strPath)
			}
		} else {
			var obj struct {
				Path   string `json:"path"`
				URI    string `json:"uri"`
				Name   string `json:"name"`
				Pinned bool   `json:"pinned"`
			}
			if uerr := json.Unmarshal(rawItem, &obj); uerr != nil {
				return WorkspaceDocument{}, nil, fmt.Errorf("invalid folders[%d]: %w", index, uerr)
			}
			if IsRemoteSSHURI(obj.Path) {
				entryPath = obj.Path
			} else {
				entryPath = strings.TrimSpace(obj.Path)
			}
			if entryPath == "" && strings.TrimSpace(obj.URI) != "" {
				entryPath = resolveURIPath(obj.URI)
			}
			entryName = strings.TrimSpace(obj.Name)
			entryPinned = obj.Pinned
		}
		if entryPath == "" {
			return WorkspaceDocument{}, nil, fmt.Errorf("folders[%d] requires a non-empty path or uri", index)
		}
		var absPath string
		var sshHostID, sshRemotePath string
		isRemoteSSH := false
		if hid, rp, ok := ParseRemoteSSHURI(entryPath); ok {
			isRemoteSSH = true
			sshHostID = hid
			sshRemotePath = rp
			absPath = BuildRemoteSSHURI(hid, rp)
		} else {
			absPath = resolveWorkspaceFolderPath(baseDir, entryPath)
		}
		normKey := canonicalPathKey(absPath)
		if normKey == "" || seen[normKey] {
			continue
		}
		seen[normKey] = true

		displayName := entryName
		if displayName == "" {
			displayName = DefaultFolderDisplayName(absPath)
		}
		doc.Folders = append(doc.Folders, WorkspaceFolderEntry{
			Path:   entryPath,
			Name:   entryName,
			Pinned: entryPinned,
		})
		wf := WorkspaceFolder{
			ID:            FolderIDForPath(absPath),
			Name:          displayName,
			Path:          absPath,
			Source:        "deck_workspace",
			WorkspaceFile: wsFilePath,
			Pinned:        entryPinned,
		}
		if isRemoteSSH {
			wf.Source = "ssh"
			wf.HostID = sshHostID
			wf.RemotePath = sshRemotePath
		}
		folders = append(folders, wf)
	}
	return doc, folders, nil
}

// SaveWorkspaceFileAtomic 将当前文件夹列表以简洁规范的 .deck_ws.json 格式原子写入磁盘（智能相对/绝对路径）。
// 安全护栏：仅允许写入 AgentDeck 自有工作区后缀，绝不覆写外部 IDE/工具原始工作区文件。
func SaveWorkspaceFileAtomic(wsFilePath, name string, folders []WorkspaceFolder) error {
	cleanWS := filepath.Clean(strings.TrimSpace(wsFilePath))
	if cleanWS == "" || cleanWS == "." {
		return fmt.Errorf("workspace file path is empty")
	}
	if !IsAgentDeckWorkspaceFile(cleanWS) {
		return fmt.Errorf("refusing to write non-AgentDeck workspace file %q; expected %s", filepath.Base(cleanWS), WorkspaceFileExt)
	}
	baseDir := filepath.Dir(cleanWS)
	wsName := strings.TrimSpace(name)
	if wsName == "" {
		wsName = WorkspaceDisplayNameFromPath(cleanWS)
	}

	doc := WorkspaceDocument{
		Version: WorkspaceSchemaVersion,
		Name:    wsName,
		Folders: make([]WorkspaceFolderEntry, 0, len(folders)),
	}
	seen := make(map[string]bool, len(folders))
	for _, f := range folders {
		absPath := normalizeDisplayPath(f.Path)
		key := canonicalPathKey(absPath)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true

		storedPath := FormatWorkspaceFolderPath(baseDir, absPath)
		entry := WorkspaceFolderEntry{
			Path:   storedPath,
			Pinned: f.Pinned,
		}
		trimmedName := strings.TrimSpace(f.Name)
		if trimmedName != "" && trimmedName != DefaultFolderDisplayName(absPath) {
			entry.Name = trimmedName
		}
		doc.Folders = append(doc.Folders, entry)
	}

	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal workspace document: %w", err)
	}
	raw = append(raw, '\n')
	return appcfg.AtomicWriteFile(cleanWS, raw, 0o600)
}

// ExportVSCodeWorkspaceAtomic 将文件夹清单导出为标准 VS Code .code-workspace 文件
func ExportVSCodeWorkspaceAtomic(wsFilePath string, folders []WorkspaceFolder) error {
	cleanWS := filepath.Clean(strings.TrimSpace(wsFilePath))
	if cleanWS == "" || cleanWS == "." {
		return fmt.Errorf("export workspace path is empty")
	}
	type vsFolder struct {
		Name string `json:"name,omitempty"`
		Path string `json:"path"`
	}
	type vsDoc struct {
		Folders  []vsFolder     `json:"folders"`
		Settings map[string]any `json:"settings"`
	}
	baseDir := filepath.Dir(cleanWS)
	doc := vsDoc{
		Folders:  make([]vsFolder, 0, len(folders)),
		Settings: map[string]any{},
	}
	seen := make(map[string]bool, len(folders))
	for _, f := range folders {
		absPath := normalizeDisplayPath(f.Path)
		key := canonicalPathKey(absPath)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		entry := vsFolder{
			Path: FormatWorkspaceFolderPath(baseDir, absPath),
		}
		if nm := strings.TrimSpace(f.Name); nm != "" {
			entry.Name = nm
		}
		doc.Folders = append(doc.Folders, entry)
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal vscode workspace: %w", err)
	}
	raw = append(raw, '\n')
	return appcfg.AtomicWriteFile(cleanWS, raw, 0o600)
}

// FormatWorkspaceFolderPath 智能选择相对路径或规范绝对路径：
// 与工作区文件同盘且位于同级或子目录内时保存简洁相对路径，跨盘、父级以外或系统目录保存规范绝对路径。
func FormatWorkspaceFolderPath(baseDir, targetPath string) string {
	if hid, rp, ok := ParseRemoteSSHURI(targetPath); ok {
		return BuildRemoteSSHURI(hid, rp)
	}
	cleanTarget := normalizeDisplayPath(targetPath)
	cleanBase := normalizeDisplayPath(baseDir)
	if cleanTarget == "" {
		return ""
	}
	if cleanBase == "" || cleanBase == "." {
		return toPortableSlash(cleanTarget)
	}
	if isUNCPath(cleanTarget) || isUNCPath(cleanBase) {
		return toPortableSlash(cleanTarget)
	}

	targetDrive, targetHasDrive := windowsDriveLetter(cleanTarget)
	baseDrive, baseHasDrive := windowsDriveLetter(cleanBase)
	if targetHasDrive || baseHasDrive {
		if !targetHasDrive || !baseHasDrive || targetDrive != baseDrive {
			return toPortableSlash(cleanTarget)
		}
		rel, ok := relativeSubpathWindows(cleanBase, cleanTarget)
		if ok {
			return rel
		}
		return toPortableSlash(cleanTarget)
	}

	// POSIX / WSL 绝对路径
	if strings.HasPrefix(cleanTarget, "/") && strings.HasPrefix(cleanBase, "/") {
		rel, err := filepath.Rel(cleanBase, cleanTarget)
		if err == nil {
			relSlash := filepath.ToSlash(rel)
			if relSlash == "." || (!strings.HasPrefix(relSlash, "..") && !strings.HasPrefix(relSlash, "/")) {
				return relSlash
			}
		}
	}
	return toPortableSlash(cleanTarget)
}

func relativeSubpathWindows(baseDir, targetPath string) (string, bool) {
	bSlash := strings.TrimRight(toPortableSlash(baseDir), "/")
	tSlash := strings.TrimRight(toPortableSlash(targetPath), "/")
	if strings.EqualFold(bSlash, tSlash) {
		return ".", true
	}
	prefix := bSlash + "/"
	if len(tSlash) > len(prefix) && strings.EqualFold(tSlash[:len(prefix)], prefix) {
		rel := strings.TrimLeft(tSlash[len(prefix):], "/")
		if rel != "" && !strings.HasPrefix(rel, "..") {
			return rel, true
		}
	}
	return "", false
}

func windowsDriveLetter(p string) (byte, bool) {
	if !isWindowsDriveAbs(p) {
		return 0, false
	}
	c := p[0]
	if c >= 'a' && c <= 'z' {
		c = c - 'a' + 'A'
	}
	return c, true
}

func isUNCPath(p string) bool {
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//")
}

func toPortableSlash(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	if strings.HasPrefix(s, "//") {
		rest := strings.TrimLeft(s[2:], "/")
		return "//" + rest
	}
	return s
}

func normalizeDisplayPath(p string) string {
	if hid, rp, ok := ParseRemoteSSHURI(p); ok {
		return BuildRemoteSSHURI(hid, rp)
	}
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if isUNCPath(trimmed) {
		rest := strings.TrimLeft(strings.ReplaceAll(trimmed, `\`, "/"), "/")
		parts := strings.Split(rest, "/")
		cleaned := make([]string, 0, len(parts))
		for _, part := range parts {
			if part == "" || part == "." {
				continue
			}
			cleaned = append(cleaned, part)
		}
		if len(cleaned) == 0 {
			return ""
		}
		if isWindowsRuntime() {
			return `\\` + strings.Join(cleaned, `\`)
		}
		return "//" + strings.Join(cleaned, "/")
	}
	if isWindowsDriveAbs(trimmed) {
		slash := strings.ReplaceAll(trimmed, `\`, "/")
		drive := strings.ToUpper(slash[:2])
		rest := filepath.Clean(slash[2:])
		restSlash := strings.ReplaceAll(rest, `\`, "/")
		if !strings.HasPrefix(restSlash, "/") {
			restSlash = "/" + restSlash
		}
		if isWindowsRuntime() {
			return drive + strings.ReplaceAll(restSlash, "/", `\`)
		}
		return drive + restSlash
	}
	return filepath.Clean(trimmed)
}

func isWindowsRuntime() bool {
	return os.PathSeparator == '\\'
}

// ListManagedWorkspaces 扫描应用 workspaces/ 目录下全部托管工作区文件并按修改时间/名称排序返回摘要
func ListManagedWorkspaces(workspacesDir string) ([]WorkspaceSummary, error) {
	dir := strings.TrimSpace(workspacesDir)
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]WorkspaceSummary, 0, len(entries))
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		if !IsAgentDeckWorkspaceFile(de.Name()) {
			continue
		}
		fullPath := filepath.Join(dir, de.Name())
		sum := BuildWorkspaceSummary(fullPath, dir)
		out = append(out, sum)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].ModTime.Equal(out[j].ModTime) {
			return out[i].ModTime.After(out[j].ModTime)
		}
		return NaturalLess(out[i].Name, out[j].Name)
	})
	return out, nil
}

// BuildWorkspaceSummary 读取单个工作区文件的摘要信息（名称、文件夹数、是否托管目录、存在性）
func BuildWorkspaceSummary(wsFilePath, managedDir string) WorkspaceSummary {
	clean := filepath.Clean(strings.TrimSpace(wsFilePath))
	sum := WorkspaceSummary{
		Path: clean,
		Name: WorkspaceDisplayNameFromPath(clean),
	}
	if managedDir != "" {
		normManaged := canonicalPathKey(managedDir)
		normParent := canonicalPathKey(filepath.Dir(clean))
		if normManaged != "" && normManaged == normParent {
			sum.Managed = true
		}
	}
	info, err := os.Stat(clean)
	if err != nil || info.IsDir() {
		return sum
	}
	sum.Exists = true
	sum.ModTime = info.ModTime().UTC()
	if IsAgentDeckWorkspaceFile(clean) {
		if doc, folders, lerr := LoadWorkspaceFile(clean); lerr == nil {
			if strings.TrimSpace(doc.Name) != "" {
				sum.Name = doc.Name
			}
			sum.FolderCount = len(folders)
		}
	} else if parsed, perr := ParseAnyWorkspaceFile(clean); perr == nil {
		if strings.TrimSpace(parsed.SuggestedName) != "" {
			sum.Name = parsed.SuggestedName
		}
		sum.FolderCount = len(parsed.Items)
	}
	return sum
}
