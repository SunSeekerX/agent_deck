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
	"unicode/utf8"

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

// trimLeadingOrphanVTFragment 清理滚动环形缓冲区在任意字节截断时遗留在最开头的残缺 CSI/OSC 片段
// （例如丢失了前导 ESC 的 "38;2;148;163;184m"、"?2026h"、"133;D;0\x07"、"7;file://host/path\x07"）。
func trimLeadingOrphanVTFragment(s string) string {
	for len(s) > 0 {
		// 1. 若首行内出现孤立 BEL (\x07) 且位于首个 ESC 之前，说明前导是截断的 OSC 尾部
		nl := strings.IndexByte(s, '\n')
		firstLine := s
		if nl >= 0 {
			firstLine = s[:nl]
		}
		escIdx := strings.IndexByte(firstLine, 0x1b)
		belIdx := strings.IndexByte(firstLine, 0x07)
		if belIdx >= 0 && (escIdx < 0 || belIdx < escIdx) {
			s = s[belIdx+1:]
			continue
		}
		// 2. 缺失 ESC 的 CSI: "[..."（例如 "[38;2;...m"、"[?2004h"）
		if s[0] == '[' && len(s) >= 2 && (s[1] == '?' || s[1] == '>' || s[1] == '<' || (s[1] >= '0' && s[1] <= '9')) {
			i := 1
			for i < len(s) && s[i] >= 0x30 && s[i] <= 0x3f {
				i++
			}
			for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
				i++
			}
			if i < len(s) && s[i] >= 0x40 && s[i] <= 0x7e {
				s = s[i+1:]
				continue
			}
		}
		// 3. 缺失 "ESC [" 的残缺 DEC 私有模式或 SGR 参数（例如 "?2026h"、"38;2;148;163;184m"、"1;32m"）
		if s[0] == '?' && len(s) >= 3 && s[1] >= '0' && s[1] <= '9' {
			i := 1
			for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == ';') {
				i++
			}
			if i < len(s) && (s[i] == 'h' || s[i] == 'l') {
				s = s[i+1:]
				continue
			}
		}
		if s[0] >= '0' && s[0] <= '9' {
			i := 0
			hasSemi := false
			for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == ';' || s[i] == ':') {
				if s[i] == ';' || s[i] == ':' {
					hasSemi = true
				}
				i++
			}
			if hasSemi && i < len(s) && (s[i] == 'm' || s[i] == 'H' || s[i] == 'f' || s[i] == 'r' || s[i] == 'K' || s[i] == 'J' || s[i] == 'c' || s[i] == 't') {
				s = s[i+1:]
				continue
			}
		}
		break
	}
	return s
}

// StripVTSequences 单遍 O(n) 剥离原始 PTY 字节流中的全部 ANSI/CSI/OSC/DCS/ESC 控制序列、
// 环形缓冲截断残片、独立 \r 进度覆盖与 \b 退格，输出纯净可读纯文本。
func StripVTSequences(raw string) string {
	if raw == "" {
		return ""
	}
	s := trimLeadingOrphanVTFragment(raw)
	n := len(s)

	var lines []string
	var cur []rune
	crPending := false // 遇到独立 \r 后等待下一可读字符覆盖当前行（空覆盖则保留原行）

	flushLine := func() {
		lines = append(lines, string(cur))
		cur = cur[:0]
		crPending = false
	}
	appendRune := func(r rune) {
		if crPending {
			cur = cur[:0]
			crPending = false
		}
		cur = append(cur, r)
	}

	i := 0
	for i < n {
		b := s[i]
		// 7-bit ESC 序列
		if b == 0x1b {
			if i+1 >= n {
				break // 尾部截断的孤立 ESC
			}
			next := s[i+1]
			switch next {
			case '[': // CSI: ESC [ params intermediates final
				j := i + 2
				for j < n && s[j] >= 0x30 && s[j] <= 0x3f {
					j++
				}
				for j < n && s[j] >= 0x20 && s[j] <= 0x2f {
					j++
				}
				if j >= n {
					i = n
					continue
				}
				final := s[j]
				i = j + 1
				switch final {
				case 'H', 'f', 'E', 'F', 'A', 'B', 'J':
					if len(cur) > 0 {
						flushLine()
					}
				case 'C':
					if len(cur) > 0 && cur[len(cur)-1] != ' ' {
						appendRune(' ')
					}
				}
				continue
			case ']': // OSC: ESC ] ... (BEL | ST)
				j := i + 2
				for j < n {
					if s[j] == 0x07 {
						j++
						break
					}
					if s[j] == 0x1b && j+1 < n && s[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
				continue
			case 'P', 'X', '^', '_': // DCS / SOS / PM / APC: ... ST
				j := i + 2
				for j < n {
					if s[j] == 0x07 {
						j++
						break
					}
					if s[j] == 0x1b && j+1 < n && s[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
				continue
			default:
				// 2/3-byte ESC (如 ESC ( B, ESC =, ESC >, ESC M, ESC 7, ESC 8)
				j := i + 1
				for j < n && s[j] >= 0x20 && s[j] <= 0x2f {
					j++
				}
				if j < n {
					j++
				}
				i = j
				continue
			}
		}

		// 8-bit C1 控制字符 (UTF-8 编码 0xC2 0x80..0x9F)
		if b == 0xc2 && i+1 < n && s[i+1] >= 0x80 && s[i+1] <= 0x9f {
			c1 := s[i+1]
			i += 2
			switch c1 {
			case 0x9b: // C1 CSI
				for i < n && s[i] >= 0x30 && s[i] <= 0x3f {
					i++
				}
				for i < n && s[i] >= 0x20 && s[i] <= 0x2f {
					i++
				}
				if i < n {
					i++
				}
			case 0x9d, 0x90, 0x98, 0x9e, 0x9f: // C1 OSC/DCS/SOS/PM/APC
				for i < n {
					if s[i] == 0x07 {
						i++
						break
					}
					if s[i] == 0x1b && i+1 < n && s[i+1] == '\\' {
						i += 2
						break
					}
					if s[i] == 0xc2 && i+1 < n && s[i+1] == 0x9c {
						i += 2
						break
					}
					i++
				}
			}
			continue
		}

		switch b {
		case '\r':
			if i+1 < n && s[i+1] == '\n' {
				flushLine()
				i += 2
			} else {
				crPending = true
				i++
			}
			continue
		case '\n':
			flushLine()
			i++
			continue
		case '\b':
			if !crPending && len(cur) > 0 {
				cur = cur[:len(cur)-1]
			}
			i++
			continue
		case '\t':
			appendRune(' ')
			i++
			continue
		}
		if b < 0x20 || b == 0x7f {
			i++
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		i += sz
		if r == utf8.RuneError && sz == 1 {
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		appendRune(r)
	}
	if len(cur) > 0 {
		lines = append(lines, string(cur))
	}
	return strings.Join(lines, "\n")
}

// SanitizeTerminalTitle 清理来自 Shell / TUI 的 OSC 窗口标题，移除任何残留 VT 序列、控制字符与异常换行。
func SanitizeTerminalTitle(raw string) string {
	cleaned := StripVTSequences(raw)
	var b strings.Builder
	b.Grow(len(cleaned))
	prevSpace := false
	for _, r := range cleaned {
		if r == '\n' || r == '\r' || r == '\t' || unicode.IsSpace(r) {
			if !prevSpace && b.Len() > 0 {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		if unicode.IsControl(r) || r == utf8.RuneError || isPrivateUseRune(r) {
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return strings.TrimSpace(b.String())
}

// osElevatedTitlePrefixes 覆盖主流多语言 Windows 系统提权终端窗口标题前缀。
var osElevatedTitlePrefixes = []string{
	string([]rune{0x7ba1, 0x7406, 0x5458, ':'}),
	string([]rune{0x7ba1, 0x7406, 0x5458, 0xff1a}),
	string([]rune{0x7cfb, 0x7d71, 0x7ba1, 0x7406, 0x54e1, ':'}),
	string([]rune{0x7cfb, 0x7d71, 0x7ba1, 0x7406, 0x54e1, 0xff1a}),
	"administrator:",
	"administrateur:",
	"administrador:",
	"amministratore:",
	"\u0430\u0434\u043c\u0438\u043d\u0438\u0441\u0442\u0440\u0430\u0442\u043e\u0440:",
	string([]rune{0x7ba1, 0x7406, 0x8005, ':'}),
	string([]rune{0x7ba1, 0x7406, 0x8005, 0xff1a}),
	"\uad00\ub9ac\uc790:",
	"\uad00\ub9ac\uc790\uff1a",
	"y\u00f6netici:",
	"qu\u1ea3n tr\u1ecb vi\u00ean:",
	"\u0627\u0644\u0645\u0633\u0624\u0648\u0644:",
}

// localizedAdminTitlePrefixes 覆盖全部内置语言（t_terminal_admin_prefix）的本地化提权标题前缀（去除尾部空格），
// 确保跨重启或切换界面语言时也能彻底识别并避免重复叠加。
var localizedAdminTitlePrefixes = []string{
	string([]rune{0x7ba1, 0x7406, 0x5458, ' ', 0x00b7}),
	string([]rune{0x7cfb, 0x7d71, 0x7ba1, 0x7406, 0x54e1, ' ', 0x00b7}),
	"Admin \u00b7",
	string([]rune{0x7ba1, 0x7406, 0x8005, ' ', 0x00b7}),
	"\uad00\ub9ac\uc790 \u00b7",
	"\u0410\u0434\u043c\u0438\u043d \u00b7",
	"Y\u00f6netici \u00b7",
	"Qu\u1ea3n tr\u1ecb \u00b7",
	"\u0645\u0633\u0624\u0648\u0644 \u00b7",
}

func trimPrefixFold(s, pref string) (string, bool) {
	if pref == "" {
		return s, false
	}
	if strings.HasPrefix(s, pref) {
		return s[len(pref):], true
	}
	if len(s) >= len(pref) && strings.EqualFold(s[:len(pref)], pref) {
		return s[len(pref):], true
	}
	return s, false
}

// StripElevatedTitlePrefixes 反复剥离标题开头全部 Windows 系统提权前缀（如“管理员:”）
// 及应用本地化提权前缀（如“管理员 · ”），返回净化后的标题及是否曾带有提权标记。
func StripElevatedTitlePrefixes(raw string, extraLocalizedPrefixes ...string) (string, bool) {
	t := SanitizeTerminalTitle(raw)
	if t == "" {
		return "", false
	}
	elevated := false
	for t != "" {
		matched := false
		for _, pref := range osElevatedTitlePrefixes {
			if rest, ok := trimPrefixFold(t, pref); ok {
				t = strings.TrimSpace(rest)
				elevated = true
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		for _, pref := range extraLocalizedPrefixes {
			if lp := strings.TrimSpace(pref); lp != "" {
				if rest, ok := trimPrefixFold(t, lp); ok {
					t = strings.TrimSpace(rest)
					elevated = true
					matched = true
					break
				}
			}
		}
		if matched {
			continue
		}
		for _, pref := range localizedAdminTitlePrefixes {
			if rest, ok := trimPrefixFold(t, pref); ok {
				t = strings.TrimSpace(rest)
				elevated = true
				matched = true
				break
			}
		}
		if !matched {
			break
		}
	}
	return t, elevated
}

// FriendlyTerminalTitle 将 Windows Shell 默认输出的长路径 OSC 标题精简为易读名称，
// 同时完整保留应用设置的真实标题，并确保提权前缀严格幂等（最多前置一次）。
func FriendlyTerminalTitle(raw, fallback, adminPrefix string) string {
	t, elevated := StripElevatedTitlePrefixes(raw, adminPrefix)
	cleanFallback, fallbackElevated := StripElevatedTitlePrefixes(fallback, adminPrefix)
	if t == "" {
		if cleanFallback == "" {
			return ""
		}
		if (elevated || fallbackElevated) && adminPrefix != "" {
			return adminPrefix + cleanFallback
		}
		return cleanFallback
	}

	tl := strings.ToLower(t)
	if strings.HasSuffix(tl, ".exe") && (strings.Contains(tl, `\`) || strings.Contains(tl, "/")) {
		base := strings.ToLower(filepath.Base(t))
		switch base {
		case "powershell.exe", "pwsh.exe", "cmd.exe", "bash.exe", "wsl.exe":
			if elevated && adminPrefix != "" {
				return adminPrefix + cleanFallback
			}
			return cleanFallback
		}
	}
	if elevated && adminPrefix != "" {
		return adminPrefix + t
	}
	return t
}

func isPrivateUseRune(r rune) bool {
	return (r >= 0xE000 && r <= 0xF8FF) || (r >= 0xF0000 && r <= 0xFFFFD) || (r >= 0x100000 && r <= 0x10FFFD)
}

func isDecorativePreviewRune(r rune) bool {
	// Box drawing (U+2500..257F), Block elements (U+2580..259F), Braille spinners (U+2800..28FF)
	return (r >= 0x2500 && r <= 0x259F) || (r >= 0x2800 && r <= 0x28FF)
}

// FormatPreviewLine 将单行终端输出提炼为适合叠放标题栏展示的干净摘要：
// 移除 NerdFont PUA 私有区符号、压缩多余空格，并过滤仅含边框/旋转动画/符号的 TUI 噪音行。
func FormatPreviewLine(line string) string {
	var b strings.Builder
	b.Grow(len(line))
	prevSpace := false
	meaningful := 0
	for _, r := range line {
		if isPrivateUseRune(r) || isDecorativePreviewRune(r) || unicode.IsControl(r) || r == utf8.RuneError {
			if !prevSpace && b.Len() > 0 {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		if unicode.IsSpace(r) {
			if !prevSpace && b.Len() > 0 {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			meaningful++
		}
		b.WriteRune(r)
		prevSpace = false
	}
	if meaningful == 0 {
		return ""
	}
	return strings.TrimSpace(b.String())
}

// CleanTerminalTranscript 提取终端文本末尾可读内容与单行摘要，自动剥离全部 ANSI/VT 控制序列与噪音。
func CleanTerminalTranscript(raw string, maxLines, maxBytes int) (transcript string, summary string) {
	if maxLines <= 0 {
		maxLines = 220
	}
	if maxBytes <= 0 {
		maxBytes = 16 * 1024
	}
	stripped := StripVTSequences(raw)
	rawLines := strings.Split(stripped, "\n")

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
	// 提取最后一条有意义的非空摘要行（跳过纯边框/旋转字符噪音行）
	for i := len(cleaned) - 1; i >= 0; i-- {
		s := strings.TrimSpace(cleaned[i])
		if s == "" || s == "[Process exited]" {
			continue
		}
		if FormatPreviewLine(s) == "" {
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
