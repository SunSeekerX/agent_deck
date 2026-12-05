package termkit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"agent_deck/internal/core/env"
)

// AgentPreset 描述在项目终端中一键启动的 AI 编程 Agent 预设
type AgentPreset struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ShortLabel  string `json:"shortLabel"`
	BrandIconID string `json:"brandIconId"` // 对应 workbench 的 Agent 品牌图标 ID
	Command     string `json:"command"`     // 启动命令，留空表示纯交互式 Shell
}

// BuiltinAgentPresets 返回默认内置的快捷 Agent 启动预设列表（首位为高频 agy）
func BuiltinAgentPresets() []AgentPreset {
	return []AgentPreset{
		{ID: "agy", Name: "Antigravity (agy)", ShortLabel: "agy", BrandIconID: "antigravity", Command: "agy"},
		{ID: "claude", Name: "Claude Code", ShortLabel: "Claude", BrandIconID: "claude", Command: "claude"},
		{ID: "codex", Name: "Codex CLI", ShortLabel: "Codex", BrandIconID: "codex", Command: "codex"},
		{ID: "gemini", Name: "Gemini CLI", ShortLabel: "Gemini", BrandIconID: "gemini", Command: "gemini"},
		{ID: "opencode", Name: "OpenCode", ShortLabel: "OpenCode", BrandIconID: "opencode", Command: "opencode"},
		{ID: "shell", Name: "纯 Shell 终端", ShortLabel: "Shell", BrandIconID: "", Command: ""},
	}
}

// FindAgentPreset 按 ID 查找 Agent 预设，未匹配时回退纯 Shell
func FindAgentPreset(id string) AgentPreset {
	target := strings.ToLower(strings.TrimSpace(id))
	for _, p := range BuiltinAgentPresets() {
		if strings.EqualFold(p.ID, target) {
			return p
		}
	}
	return AgentPreset{ID: "shell", Name: "纯 Shell 终端", ShortLabel: "Shell"}
}

// ServiceSpec 描述项目下可复用的常驻开发服务（如 Win PowerShell 后端 API / 后台管理 / 前端 Dev）
type ServiceSpec struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Command   string `json:"command"`
	WorkDir   string `json:"workDir,omitempty"`   // 留空使用项目目录，支持相对子目录（如 backend / admin）或绝对路径
	ProfileID string `json:"profileId,omitempty"` // 留空则使用项目默认服务环境（通常为 Win PowerShell）
	AutoStart bool   `json:"autoStart,omitempty"`
}

// ProjectWorkspace 表示垂直侧边栏中的一个项目分组（统一管理该项目下的并发 Agent 对话与常驻开发服务）
type ProjectWorkspace struct {
	ID                      string        `json:"id"`
	Name                    string        `json:"name"`
	WindowsDir              string        `json:"windowsDir,omitempty"`
	WSLDir                  string        `json:"wslDir,omitempty"`
	WSLDistro               string        `json:"wslDistro,omitempty"`
	DefaultAgentProfileID   string        `json:"defaultAgentProfileId,omitempty"`   // 默认优先 WSL Profile
	DefaultServiceProfileID string        `json:"defaultServiceProfileId,omitempty"` // 默认优先 Win PowerShell Profile
	Collapsed               bool          `json:"collapsed,omitempty"`
	Services                []ServiceSpec `json:"services,omitempty"`
}

// ArchivedConversation 保存已完成或关闭的次抛 Agent 对话快照，方便随时按关键词回看或重开
type ArchivedConversation struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	ProjectID   string `json:"projectId,omitempty"`
	ProjectName string `json:"projectName,omitempty"`
	AgentID     string `json:"agentId,omitempty"`
	AgentName   string `json:"agentName,omitempty"`
	ProfileID   string `json:"profileId,omitempty"`
	ProfileName string `json:"profileName,omitempty"`
	WorkDir     string `json:"workDir,omitempty"`
	Command     string `json:"command,omitempty"`
	IsWSL       bool   `json:"isWsl,omitempty"`
	Distro      string `json:"distro,omitempty"`
	CreatedAt   string `json:"createdAt"`
	ArchivedAt  string `json:"archivedAt"`
	ExitCode    int    `json:"exitCode"`
	SummaryLine string `json:"summaryLine,omitempty"`
	Transcript  string `json:"transcript,omitempty"`
}

// WindowsToWSLPath 将 Windows 路径转换为 WSL 内路径：
//   - D:\code\ssx\agent_deck -> /mnt/d/code/ssx/agent_deck
//   - \\wsl.localhost\Ubuntu-24.04\home\ssx -> /home/ssx
func WindowsToWSLPath(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if strings.HasPrefix(s, "/") {
		return s, true
	}
	if _, unixPath, ok := envscan.ToWSLUnixPath(s); ok {
		return unixPath, true
	}
	norm := strings.ReplaceAll(s, "/", `\`)
	if len(norm) >= 2 && norm[1] == ':' && ((norm[0] >= 'A' && norm[0] <= 'Z') || (norm[0] >= 'a' && norm[0] <= 'z')) {
		drive := strings.ToLower(norm[:1])
		rest := strings.TrimPrefix(norm[2:], `\`)
		rest = strings.ReplaceAll(rest, `\`, "/")
		if rest == "" {
			return "/mnt/" + drive, true
		}
		return "/mnt/" + drive + "/" + rest, true
	}
	return "", false
}

// WSLToWindowsPath 将 /mnt/<drive>/... 形式的 WSL 挂载路径还原为标准 Windows 路径（如 D:\code\...）
func WSLToWindowsPath(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "/mnt/") || len(s) < 6 {
		return "", false
	}
	drive := s[5]
	if !((drive >= 'a' && drive <= 'z') || (drive >= 'A' && drive <= 'Z')) {
		return "", false
	}
	if len(s) == 6 {
		return strings.ToUpper(string(drive)) + `:\`, true
	}
	if s[6] != '/' {
		return "", false
	}
	rest := strings.ReplaceAll(s[7:], "/", `\`)
	return strings.ToUpper(string(drive)) + `:\` + rest, true
}

// ResolveProjectDir 按目标 Profile（WSL 或 Windows）与可选子目录（如服务的 WorkDir）计算最终启动目录
func ResolveProjectDir(proj ProjectWorkspace, prof Profile, subDir string) (workDir string, isWSL bool, distro string) {
	sub := strings.TrimSpace(subDir)
	isWSL = prof.Kind == "wsl" || isWSLProgram(prof.Program)
	distro = firstNonEmpty(prof.Distro, proj.WSLDistro)

	if isWSL {
		if sub != "" {
			if strings.HasPrefix(sub, "/") {
				return sub, true, distro
			}
			if conv, ok := WindowsToWSLPath(sub); ok {
				return conv, true, distro
			}
		}
		base := strings.TrimSpace(proj.WSLDir)
		if base == "" && strings.TrimSpace(proj.WindowsDir) != "" {
			if conv, ok := WindowsToWSLPath(proj.WindowsDir); ok {
				base = conv
			}
		}
		if base == "" {
			return "~", true, distro
		}
		if sub != "" {
			cleanSub := strings.Trim(strings.ReplaceAll(sub, `\`, "/"), "/")
			return strings.TrimRight(base, "/") + "/" + cleanSub, true, distro
		}
		return base, true, distro
	}

	// Windows 侧路径解析
	if sub != "" {
		if isWindowsAbsPath(sub) {
			return filepath.Clean(sub), false, ""
		}
		if winFromMnt, ok := WSLToWindowsPath(sub); ok {
			return filepath.Clean(winFromMnt), false, ""
		}
	}
	base := strings.TrimSpace(proj.WindowsDir)
	if base == "" && strings.TrimSpace(proj.WSLDir) != "" {
		if winFromMnt, ok := WSLToWindowsPath(proj.WSLDir); ok {
			base = winFromMnt
		}
	}
	if base == "" {
		return "", false, ""
	}
	if sub != "" {
		return filepath.Join(base, sub), false, ""
	}
	return filepath.Clean(base), false, ""
}

func isWindowsAbsPath(p string) bool {
	s := strings.TrimSpace(p)
	if len(s) >= 2 && s[1] == ':' && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) {
		return true
	}
	return strings.HasPrefix(s, `\\`)
}

// ParseBatchSubtasks 将多行拆解需求文本解析为干净的子任务标题列表（自动剥离编号、Markdown 列表与复选框前缀）
func ParseBatchSubtasks(raw string) []string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		// 剥离常见编号如 "1." / "1)" / "1、" / "- " / "* " / "[ ]" / "- [x]"
		s = stripListPrefix(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func stripListPrefix(s string) string {
	s = strings.TrimSpace(s)
	// 先剥离 "- " / "* " / "• "
	for _, p := range []string{"- ", "* ", "+ ", "• ", "· "} {
		if strings.HasPrefix(s, p) {
			s = strings.TrimSpace(s[len(p):])
			break
		}
	}
	// 剥离 Markdown 复选框 "[ ] " / "[x] "
	if len(s) >= 3 && s[0] == '[' && s[2] == ']' {
		s = strings.TrimSpace(s[3:])
	}
	// 剥离数字编号 "1. " / "1) " / "1、"
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i > 0 && i < len(s) {
		rest := s[i:]
		for _, sep := range []string{".", ")", "、", ":", "："} {
			if strings.HasPrefix(rest, sep) {
				s = strings.TrimSpace(strings.TrimPrefix(rest, sep))
				break
			}
		}
	}
	return s
}

// DetectTitleActivityKind 根据终端实时 OSC 标题精确识别工作态与提醒类别：
//   - state:  "working" | "attention" | ""
//   - kind:   "working" | "action_required" (需审批/确认/输入) | "ready" (完成/就绪) | ""
//   - reason: 简短中文说明（供无 i18n 上下文调用方回退）
//
// 英文关键词严格按 ASCII 词边界匹配，避免 "项目 | already"、"项目 | abandoned"、"✓ already" 等被误判；
// 中文关键词单独按子串匹配并精确区分「待确认/等待输入」(action_required) 与「就绪/已完成」(ready)。
func DetectTitleActivityKind(title string) (state string, kind string, reason string) {
	t := strings.TrimSpace(title)
	if t == "" {
		return "", "", ""
	}
	for _, r := range t {
		// Braille spinner 字符区间 U+2800..U+28FF（agy / Claude / Codex / Ora 广泛使用）
		if r >= 0x2800 && r <= 0x28FF {
			return "working", "working", "正在执行"
		}
	}
	lower := strings.ToLower(t)
	for _, tok := range []string{"working", "thinking", "running", "generating", "streaming", "building", "compiling"} {
		if containsASCIIWord(lower, tok) {
			return "working", "working", "正在执行"
		}
	}
	for _, tok := range []string{"执行中", "思考中"} {
		if strings.Contains(t, tok) {
			return "working", "working", "正在执行"
		}
	}
	for _, tok := range []string{"waiting", "approval", "confirm", "input required", "needs input", "permission"} {
		if containsASCIIWord(lower, tok) {
			return "attention", "action_required", "待确认 · 等待输入"
		}
	}
	for _, tok := range []string{"待确认", "等待输入"} {
		if strings.Contains(t, tok) {
			return "attention", "action_required", "待确认 · 等待输入"
		}
	}
	for _, tok := range []string{"ready", "done", "finished", "completed"} {
		if containsASCIIWord(lower, tok) {
			return "attention", "ready", "已就绪 · 待查看"
		}
	}
	for _, tok := range []string{"就绪", "已完成"} {
		if strings.Contains(t, tok) {
			return "attention", "ready", "已就绪 · 待查看"
		}
	}
	return "", "", ""
}

// DetectActivityFromTitle 根据终端实时 OSC 标题识别 Agent 工作态（如 agy 的 "⠸ agent_deck | Working" / "xb | Ready"）
// 返回 state ("working" | "attention" | "") 与中文原因说明
func DetectActivityFromTitle(title string) (state string, reason string) {
	st, _, rs := DetectTitleActivityKind(title)
	return st, rs
}

func containsASCIIWord(lower, tok string) bool {
	if tok == "" {
		return false
	}
	offset := 0
	for offset < len(lower) {
		idx := strings.Index(lower[offset:], tok)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(tok)
		leftOK := start == 0 || !isASCIIWordByte(lower[start-1])
		rightOK := end == len(lower) || !isASCIIWordByte(lower[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
	return false
}

func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// CleanTerminalTranscript 提取终端文本末尾可读内容与单行摘要，用于轻量归档存储
func CleanTerminalTranscript(raw string, maxLines, maxBytes int) (transcript string, summary string) {
	if maxLines <= 0 {
		maxLines = 220
	}
	if maxBytes <= 0 {
		maxBytes = 16 * 1024
	}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	rawLines := strings.Split(normalized, "\n")

	cleaned := make([]string, 0, len(rawLines))
	for _, ln := range rawLines {
		trimmedRight := strings.TrimRightFunc(ln, unicode.IsSpace)
		cleaned = append(cleaned, trimmedRight)
	}
	// 去除尾部纯空行
	for len(cleaned) > 0 && strings.TrimSpace(cleaned[len(cleaned)-1]) == "" {
		cleaned = cleaned[:len(cleaned)-1]
	}
	if len(cleaned) > maxLines {
		cleaned = cleaned[len(cleaned)-maxLines:]
	}
	// 提取最后一条有意义的非空摘要行
	for i := len(cleaned) - 1; i >= 0; i-- {
		s := strings.TrimSpace(cleaned[i])
		if s == "" || s == "[Process exited]" {
			continue
		}
		summary = s
		if runes := []rune(summary); len(runes) > 96 {
			summary = string(runes[:95]) + "…"
		}
		break
	}
	joined := strings.Join(cleaned, "\n")
	if len(joined) > maxBytes {
		joined = joined[len(joined)-maxBytes:]
		if nl := strings.IndexByte(joined, '\n'); nl >= 0 && nl+1 < len(joined) {
			joined = joined[nl+1:]
		}
	}
	return joined, summary
}

// ParsePathLineCol 解析带行号/列号的终端路径（如 D:\a\b.go:42:10、src/app.ts(12,3)、app.go#L12C3）
func ParsePathLineCol(raw string) (path string, line, col int) {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, `"'[]<>`)
	for strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") && len(s) > 2 {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	if s == "" {
		return "", 0, 0
	}
	// 处理 file.go#L12 或 file.go#L12C3
	if hash := strings.LastIndexByte(s, '#'); hash > 1 && hash+1 < len(s) {
		frag := strings.ToUpper(s[hash+1:])
		if strings.HasPrefix(frag, "L") {
			rest := frag[1:]
			lPart, cPart, hasC := strings.Cut(rest, "C")
			if lv, err := strconv.Atoi(lPart); err == nil && lv > 0 {
				cv := 0
				if hasC {
					cv, _ = strconv.Atoi(cPart)
				}
				return s[:hash], lv, cv
			}
		}
	}
	// 处理 app.ts(12,3) 或 app.ts(12)
	if strings.HasSuffix(s, ")") {
		if lp := strings.LastIndexByte(s, '('); lp > 1 {
			inside := s[lp+1 : len(s)-1]
			lPart, cPart, hasC := strings.Cut(inside, ",")
			if lv, err := strconv.Atoi(strings.TrimSpace(lPart)); err == nil && lv > 0 {
				cv := 0
				if hasC {
					cv, _ = strconv.Atoi(strings.TrimSpace(cPart))
				}
				return s[:lp], lv, cv
			}
		}
	}
	// 处理 path:line:col 或 path:line（保护 Windows 盘符 C:\）
	var nums []int
	cur := s
	for range 2 {
		idx := strings.LastIndexByte(cur, ':')
		if idx <= 1 {
			break
		}
		tail := cur[idx+1:]
		v, err := strconv.Atoi(tail)
		if err != nil || v <= 0 {
			break
		}
		nums = append(nums, v)
		cur = cur[:idx]
	}
	if len(nums) == 2 {
		return cur, nums[1], nums[0]
	}
	if len(nums) == 1 {
		return cur, nums[0], 0
	}
	return cur, 0, 0
}

// --- 原子持久化读写 ---

func LoadWorkspaces(path string) ([]ProjectWorkspace, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var list []ProjectWorkspace
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func SaveWorkspacesAtomic(path string, list []ProjectWorkspace) error {
	return writeJSONAtomic(path, list)
}

func LoadArchives(path string) ([]ArchivedConversation, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var list []ArchivedConversation
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func SaveArchivesAtomic(path string, list []ArchivedConversation) error {
	// 最多保留最近 200 条次抛归档，防止文件无限增长
	if len(list) > 200 {
		list = list[:200]
	}
	return writeJSONAtomic(path, list)
}

// 两类低频 JSON 保存共用进程内写锁，避免 Windows 上并发替换同一目标。
var jsonWriteMu sync.Mutex

func writeJSONAtomic(path string, v any) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	jsonWriteMu.Lock()
	defer jsonWriteMu.Unlock()

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// WSLUnixToUNCPath 将发行版与 Linux 绝对路径拼装为 Windows 可访问的 \\wsl.localhost\<distro>\... UNC 路径
func WSLUnixToUNCPath(distro, unixPath string) string {
	d := strings.TrimSpace(distro)
	u := strings.TrimSpace(unixPath)
	if d == "" || !strings.HasPrefix(u, "/") {
		return ""
	}
	rel := strings.TrimPrefix(u, "/")
	if rel == "" {
		return `\\wsl.localhost\` + d
	}
	return `\\wsl.localhost\` + d + `\` + strings.ReplaceAll(rel, "/", `\`)
}

// ValidateServiceWorkDir 严格校验常驻开发服务的工作目录必须真实存在且为目录，防止目录拼错或删除后静默退回父目录或主目录执行命令
func ValidateServiceWorkDir(workDir string, isWSL bool, distro string) error {
	return validateServiceWorkDir(workDir, isWSL, distro, os.Stat)
}

func validateServiceWorkDir(workDir string, isWSL bool, distro string, stat func(string) (os.FileInfo, error)) error {
	dir := strings.TrimSpace(workDir)
	if dir == "" || dir == "~" {
		return fmt.Errorf("服务工作目录未配置或无效")
	}
	if isWSL {
		// /mnt 下也可能是自定义挂载或符号链接，只能在目标发行版内校验。
		if strings.HasPrefix(dir, "/") {
			if strings.TrimSpace(distro) == "" {
				return fmt.Errorf("WSL 服务缺少发行版信息，无法校验目录: %s", dir)
			}
			unc := WSLUnixToUNCPath(distro, dir)
			info, err := stat(unc)
			if err != nil {
				return fmt.Errorf("WSL 服务工作目录不存在: %s", dir)
			}
			if !info.IsDir() {
				return fmt.Errorf("WSL 服务工作路径不是目录: %s", dir)
			}
			return nil
		}
		return fmt.Errorf("WSL 服务工作目录格式无效: %s", dir)
	}

	clean := filepath.Clean(dir)
	info, err := stat(clean)
	if err != nil {
		return fmt.Errorf("服务工作目录不存在: %s", clean)
	}
	if !info.IsDir() {
		return fmt.Errorf("服务工作路径不是目录: %s", clean)
	}
	return nil
}

// NewArchiveTimestamp 返回当前 UTC RFC3339 时间戳
func NewArchiveTimestamp() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// FormatNewProjectID 生成可读且唯一的项目工作区 ID
func FormatNewProjectID(name string, seq int) string {
	var b strings.Builder
	b.WriteString("proj-")
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if b.Len() > 5 && b.String()[b.Len()-1] != '-' {
			b.WriteByte('-')
		}
	}
	return fmt.Sprintf("%s-%d", strings.TrimRight(b.String(), "-"), seq)
}
