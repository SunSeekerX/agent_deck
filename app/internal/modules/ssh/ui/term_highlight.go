package ui

import (
	"regexp"
	"strconv"
	"strings"
	"sync"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/drivers/terminal/emu"
	"github.com/egoist/mygo/ui"
)

type termHighlightClass uint8

const (
	termHLNone termHighlightClass = iota
	termHLError
	termHLWarn
	termHLSuccess
	termHLURL
	termHLIP
)

var (
	termURLRe  = regexp.MustCompile(`https?://[^\s"'<>()\[\]{}]+`)
	termIPv4Re = regexp.MustCompile(`\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)(?::\d{1,5})?\b`)
	termErrRe  = regexp.MustCompile(`(?i)\b(ERROR|FATAL|PANIC|CRITICAL|EXCEPTION|FAIL|FAILED|FAILURE|SEGFAULT|OOM|ERR|500|502|503|504)\b`)
	termWarnRe = regexp.MustCompile(`(?i)\b(WARN|WARNING|DEPRECATED|TIMEOUT|TIMED\s+OUT|RETRY|401|403|404|429)\b`)
	termOkRe   = regexp.MustCompile(`(?i)\b(SUCCESS|SUCCEEDED|PASSED|PASS|READY|CONNECTED|HEALTHY|OK|200)\b`)
)

// buildLineTextWithColMap 将单行单元格拼接为字符串并建立字节偏移到列索引的映射
func buildLineTextWithColMap(cells []termemu.SnapshotCell) (string, []int) {
	var sb strings.Builder
	sb.Grow(len(cells))
	colMap := make([]int, 0, len(cells))
	for col, cell := range cells {
		if cell.Width == 0 {
			continue
		}
		txt := cell.Text
		if txt == "" {
			txt = " "
		}
		for i := 0; i < len(txt); i++ {
			colMap = append(colMap, col)
		}
		sb.WriteString(txt)
	}
	return sb.String(), colMap
}

// computeLineHighlights 对未显式着色的默认文本列应用 MobaXterm 风格日志关键词与 URL/IP 语义着色
func computeLineHighlights(cells []termemu.SnapshotCell) []termHighlightClass {
	n := len(cells)
	if n == 0 {
		return nil
	}
	lineText, colMap := buildLineTextWithColMap(cells)
	if strings.TrimSpace(lineText) == "" {
		return nil
	}
	classes := make([]termHighlightClass, n)
	hasAny := false

	mark := func(re *regexp.Regexp, cls termHighlightClass, override bool) {
		for _, loc := range re.FindAllStringIndex(lineText, -1) {
			for b := loc[0]; b < loc[1] && b < len(colMap); b++ {
				col := colMap[b]
				if col < 0 || col >= n {
					continue
				}
				if !override && classes[col] != termHLNone {
					continue
				}
				// 仅在单元格未自带 ANSI 颜色时着色，绝不破坏 ls / git / vim / htop 原有色彩
				c := cells[col]
				if c.Fg.Default && c.Bg.Default && !c.Reverse {
					classes[col] = cls
					hasAny = true
				}
			}
		}
	}

	// 优先级：URL > Error > Warn > Success > IP
	mark(termURLRe, termHLURL, true)
	mark(termErrRe, termHLError, false)
	mark(termWarnRe, termHLWarn, false)
	mark(termOkRe, termHLSuccess, false)
	mark(termIPv4Re, termHLIP, false)

	if !hasAny {
		return nil
	}
	return classes
}

func resolveHighlightColor(cls termHighlightClass, fallback ui.Color, tp termThemePalette) ui.Color {
	switch cls {
	case termHLError:
		return tp.Ansi16[9] // 高亮红
	case termHLWarn:
		return tp.Ansi16[3] // 琥珀黄
	case termHLSuccess:
		return tp.Ansi16[2] // 翠绿
	case termHLURL:
		return tp.Ansi16[6] // 青色超链接
	case termHLIP:
		return tp.Ansi16[4] // 天蓝 IP
	default:
		return fallback
	}
}

// compiledHighlightRule 描述单条预编译日志高亮规则（正则 + 颜色 + 可选背景 + 粗体）
type compiledHighlightRule struct {
	re    *regexp.Regexp
	fg    ui.Color
	hasFg bool
	bg    ui.Color
	hasBg bool
	bold  bool
	isURL bool
}

// customCellHighlight 描述单个终端单元格命中自定义/场景日志高亮后的渲染覆盖样式
type customCellHighlight struct {
	hasFg bool
	fg    ui.Color
	hasBg bool
	bg    ui.Color
	bold  bool
	isURL bool
}

var (
	// nginx 场景预编译正则
	hlNginxErrRe    = regexp.MustCompile(`(?i)\b(5\d{2}|upstream|timed\s+out|timeout|error|crit|alert|emerg|refused)\b`)
	hlNginxWarnRe   = regexp.MustCompile(`(?i)\b(4\d{2}|warn|warning|limit_req|499)\b`)
	hlNginx3xxRe    = regexp.MustCompile(`\b30[123478]\b`)
	hlNginx2xxRe    = regexp.MustCompile(`\b20[01246]\b`)
	hlNginxMethodRe = regexp.MustCompile(`\b(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)\b`)

	// k8s 场景预编译正则
	hlK8sErrRe  = regexp.MustCompile(`(?i)\b(CrashLoopBackOff|ImagePullBackOff|ErrImagePull|OOMKilled|CreateContainerConfigError|Evicted|Error|Failed|Unhealthy|NotReady|BackOff)\b`)
	hlK8sWarnRe = regexp.MustCompile(`(?i)\b(Pending|Terminating|ContainerCreating|Init:\d+/\d+|Warning|Warn|Unknown|SchedulingDisabled)\b`)
	hlK8sOkRe   = regexp.MustCompile(`(?i)\b(Running|Ready|Completed|Bound|Active|Healthy|Normal|Succeeded)\b`)
	hlK8sResRe  = regexp.MustCompile(`(?i)\b(Pods?|Deployments?|StatefulSets?|DaemonSets?|Services?|Ingress|Namespaces?|ConfigMaps?|Secrets?|Nodes?|PVC|CronJobs?|Jobs?)\b`)

	// dev 场景预编译正则（Go / Java / Python 异常栈与测试输出）
	hlDevErrRe   = regexp.MustCompile(`(?i)\b(panic|fatal|traceback|exception|error|segfault|nil\s+pointer|runtime\s+error|assertionerror|nullpointerexception|typeerror|syntaxerror|fail|failed)\b`)
	hlDevFrameRe = regexp.MustCompile(`(?i)(\bat\s+[^\s()]+|[\w./-]+\.(?:go|java|py|ts|tsx|js|rs|cpp|c):\d+(?::\d+)?)`)
	hlDevWarnRe  = regexp.MustCompile(`(?i)\b(warn|warning|deprecated|todo|fixme|retry|timeout)\b`)
	hlDevPassRe  = regexp.MustCompile(`(?i)\b(PASS|PASSED|OK|SUCCESS|SUCCEEDED|BUILT|COMPILED)\b`)

	// sql 场景预编译正则
	hlSQLErrRe   = regexp.MustCompile(`(?i)\b(DROP|TRUNCATE|ERROR|DEADLOCK|LOCK\s+WAIT|SLOW|TIMEOUT|FAILED|SYNTAX\s+ERROR)\b`)
	hlSQLWriteRe = regexp.MustCompile(`(?i)\b(INSERT|UPDATE|DELETE|ALTER|REPLACE|WARN|WARNING)\b`)
	hlSQLQueryRe = regexp.MustCompile(`(?i)\b(SELECT|EXPLAIN|ANALYZE|FROM|WHERE|JOIN|LEFT|RIGHT|INNER|GROUP\s+BY|ORDER\s+BY|LIMIT|CREATE|INDEX|BEGIN|COMMIT|ROLLBACK)\b`)
	hlSQLOkRe    = regexp.MustCompile(`(?i)\b(OK|COMMITTED|SUCCESS)\b`)

	// network 场景预编译正则
	hlNetDownRe   = regexp.MustCompile(`(?i)\b(DOWN|ERR-DISABLED|ERR_DISABLED|ERROR|FAIL|FAILED|UNREACHABLE|DROPPED|LOSS|TIMEOUT|CRC|FLAP)\b`)
	hlNetUpRe     = regexp.MustCompile(`(?i)\b(UP|ESTABLISHED|FULL|CONNECTED|REACHABLE|OK|ACTIVE)\b`)
	hlNetProtoRe  = regexp.MustCompile(`(?i)\b(BGP|OSPF|ISIS|EIGRP|VLAN|VRF|MPLS|STP|LACP|ARP|ICMP|TCP|UDP|DNS|DHCP|NAT|ACL|MTU|ASN)\b`)
	hlNetMACRe    = regexp.MustCompile(`\b(?:[0-9a-fA-F]{2}[:-]){5}[0-9a-fA-F]{2}\b`)
	hlNetIPCIDRRe = regexp.MustCompile(`\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)(?:(?:/\d{1,2})|(?::\d{1,5}))?\b`)
)

// parseHexColor 解析 #RGB / #RRGGBB / #RRGGBBAA 十六进制色值为 ui.Color
func parseHexColor(hex string) (ui.Color, bool) {
	s := strings.TrimSpace(hex)
	s = strings.TrimPrefix(s, "#")
	switch len(s) {
	case 3:
		r, err1 := strconv.ParseUint(s[0:1], 16, 8)
		g, err2 := strconv.ParseUint(s[1:2], 16, 8)
		b, err3 := strconv.ParseUint(s[2:3], 16, 8)
		if err1 != nil || err2 != nil || err3 != nil {
			return ui.Color{}, false
		}
		return ui.RGB(uint8(r*17), uint8(g*17), uint8(b*17)), true
	case 6:
		v, err := strconv.ParseUint(s, 16, 32)
		if err != nil {
			return ui.Color{}, false
		}
		return ui.RGB(uint8(v>>16), uint8(v>>8), uint8(v)), true
	case 8:
		v, err := strconv.ParseUint(s, 16, 32)
		if err != nil {
			return ui.Color{}, false
		}
		a := float32(uint8(v)) / 255.0
		return ui.RGBA(uint8(v>>24), uint8(v>>16), uint8(v>>8), a), true
	default:
		return ui.Color{}, false
	}
}

func normalizeHighlightProfile(profile string) string {
	switch strings.ToLower(strings.TrimSpace(profile)) {
	case "nginx", "k8s", "dev", "sql", "network":
		return strings.ToLower(strings.TrimSpace(profile))
	default:
		return "general"
	}
}

// builtinHighlightRulesForProfile 返回 6 套内置场景的预编译日志高亮规则集
func builtinHighlightRulesForProfile(profile string, tp termThemePalette) []compiledHighlightRule {
	switch normalizeHighlightProfile(profile) {
	case "nginx":
		return []compiledHighlightRule{
			{re: termURLRe, fg: tp.Ansi16[6], hasFg: true, isURL: true},
			{re: hlNginxErrRe, fg: tp.Ansi16[9], hasFg: true, bold: true},
			{re: hlNginxWarnRe, fg: tp.Ansi16[3], hasFg: true, bold: true},
			{re: hlNginx3xxRe, fg: tp.Ansi16[6], hasFg: true},
			{re: hlNginx2xxRe, fg: tp.Ansi16[2], hasFg: true},
			{re: hlNginxMethodRe, fg: tp.Ansi16[5], hasFg: true, bold: true},
			{re: termIPv4Re, fg: tp.Ansi16[4], hasFg: true},
		}
	case "k8s":
		return []compiledHighlightRule{
			{re: termURLRe, fg: tp.Ansi16[6], hasFg: true, isURL: true},
			{re: hlK8sErrRe, fg: tp.Ansi16[9], hasFg: true, bold: true},
			{re: hlK8sWarnRe, fg: tp.Ansi16[3], hasFg: true, bold: true},
			{re: hlK8sOkRe, fg: tp.Ansi16[2], hasFg: true},
			{re: hlK8sResRe, fg: tp.Ansi16[5], hasFg: true, bold: true},
			{re: termIPv4Re, fg: tp.Ansi16[4], hasFg: true},
		}
	case "dev":
		return []compiledHighlightRule{
			{re: termURLRe, fg: tp.Ansi16[6], hasFg: true, isURL: true},
			{re: hlDevErrRe, fg: tp.Ansi16[9], hasFg: true, bold: true},
			{re: hlDevFrameRe, fg: tp.Ansi16[6], hasFg: true},
			{re: hlDevWarnRe, fg: tp.Ansi16[3], hasFg: true, bold: true},
			{re: hlDevPassRe, fg: tp.Ansi16[2], hasFg: true, bold: true},
			{re: termIPv4Re, fg: tp.Ansi16[4], hasFg: true},
		}
	case "sql":
		return []compiledHighlightRule{
			{re: hlSQLErrRe, fg: tp.Ansi16[9], hasFg: true, bold: true},
			{re: hlSQLWriteRe, fg: tp.Ansi16[3], hasFg: true, bold: true},
			{re: hlSQLQueryRe, fg: tp.Ansi16[4], hasFg: true, bold: true},
			{re: hlSQLOkRe, fg: tp.Ansi16[2], hasFg: true},
			{re: termURLRe, fg: tp.Ansi16[6], hasFg: true, isURL: true},
		}
	case "network":
		return []compiledHighlightRule{
			{re: termURLRe, fg: tp.Ansi16[6], hasFg: true, isURL: true},
			{re: hlNetDownRe, fg: tp.Ansi16[9], hasFg: true, bold: true},
			{re: hlNetUpRe, fg: tp.Ansi16[2], hasFg: true, bold: true},
			{re: hlNetProtoRe, fg: tp.Ansi16[5], hasFg: true, bold: true},
			{re: hlNetMACRe, fg: tp.Ansi16[3], hasFg: true},
			{re: hlNetIPCIDRRe, fg: tp.Ansi16[4], hasFg: true},
		}
	default:
		return []compiledHighlightRule{
			{re: termURLRe, fg: tp.Ansi16[6], hasFg: true, isURL: true},
			{re: termErrRe, fg: tp.Ansi16[9], hasFg: true, bold: true},
			{re: termWarnRe, fg: tp.Ansi16[3], hasFg: true, bold: true},
			{re: termOkRe, fg: tp.Ansi16[2], hasFg: true},
			{re: termIPv4Re, fg: tp.Ansi16[4], hasFg: true},
		}
	}
}

type highlightRuleCacheStore struct {
	mu      sync.Mutex
	entries map[string][]compiledHighlightRule
}

var highlightRuleCache = &highlightRuleCacheStore{
	entries: map[string][]compiledHighlightRule{},
}

// invalidateHighlightRuleCache 清空自定义高亮正则缓存（编辑或增删规则后调用）
func invalidateHighlightRuleCache() {
	highlightRuleCache.mu.Lock()
	clear(highlightRuleCache.entries)
	highlightRuleCache.mu.Unlock()
}

// highlightRulesSignature 为当前高亮场景与自定义规则集生成稳定签名，供行缓存与正则缓存判定失效
func highlightRulesSignature(profile string, custom []sshcore.HighlightRule) string {
	norm := normalizeHighlightProfile(profile)
	if len(custom) == 0 {
		return norm
	}
	var sb strings.Builder
	sb.WriteString(norm)
	for _, r := range custom {
		if !r.Enabled {
			continue
		}
		sb.WriteByte('|')
		sb.WriteString(r.ID)
		sb.WriteByte(':')
		sb.WriteString(r.ProfileName)
		sb.WriteByte(':')
		sb.WriteString(r.Pattern)
		sb.WriteByte(':')
		sb.WriteString(r.ColorHex)
		sb.WriteByte(':')
		sb.WriteString(r.BgHex)
		sb.WriteByte(':')
		if r.Bold {
			sb.WriteByte('1')
		} else {
			sb.WriteByte('0')
		}
	}
	return sb.String()
}

func (c *highlightRuleCacheStore) compiledCustomRules(profile string, custom []sshcore.HighlightRule) []compiledHighlightRule {
	if len(custom) == 0 {
		return nil
	}
	norm := normalizeHighlightProfile(profile)
	key := highlightRulesSignature(norm, custom)

	c.mu.Lock()
	if cached, ok := c.entries[key]; ok {
		c.mu.Unlock()
		return cached
	}
	c.mu.Unlock()

	compiled := make([]compiledHighlightRule, 0, len(custom))
	for _, r := range custom {
		if !r.Enabled {
			continue
		}
		rp := strings.ToLower(strings.TrimSpace(r.ProfileName))
		if rp != "" && rp != "custom" && rp != "all" && rp != norm {
			continue
		}
		pat := strings.TrimSpace(r.Pattern)
		if pat == "" {
			continue
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			continue
		}
		rule := compiledHighlightRule{
			re:   re,
			bold: r.Bold,
		}
		if fg, ok := parseHexColor(r.ColorHex); ok {
			rule.fg = fg
			rule.hasFg = true
		}
		if strings.TrimSpace(r.BgHex) != "" {
			if bg, ok := parseHexColor(r.BgHex); ok {
				rule.bg = bg
				rule.hasBg = true
			}
		}
		if !rule.hasFg && !rule.hasBg && !rule.bold {
			continue
		}
		compiled = append(compiled, rule)
	}

	c.mu.Lock()
	if len(c.entries) >= 64 {
		clear(c.entries)
	}
	c.entries[key] = compiled
	c.mu.Unlock()
	return compiled
}

// computeLineCustomHighlights 按当前场景预设与用户自定义规则对未带 ANSI 颜色的单元格进行日志语义高亮
func computeLineCustomHighlights(cells []termemu.SnapshotCell, profile string, custom []sshcore.HighlightRule, tp termThemePalette) []customCellHighlight {
	n := len(cells)
	if n == 0 {
		return nil
	}
	lineText, colMap := buildLineTextWithColMap(cells)
	if strings.TrimSpace(lineText) == "" {
		return nil
	}

	customCompiled := highlightRuleCache.compiledCustomRules(profile, custom)
	builtinCompiled := builtinHighlightRulesForProfile(profile, tp)
	if len(customCompiled) == 0 && len(builtinCompiled) == 0 {
		return nil
	}

	out := make([]customCellHighlight, n)
	hasAny := false

	applyRule := func(rule compiledHighlightRule) {
		if rule.re == nil {
			return
		}
		for _, loc := range rule.re.FindAllStringIndex(lineText, -1) {
			if loc[1] <= loc[0] {
				continue
			}
			for b := loc[0]; b < loc[1] && b < len(colMap); b++ {
				col := colMap[b]
				if col < 0 || col >= n {
					continue
				}
				// 仅在单元格未自带 ANSI 颜色时着色，绝不破坏 ls / git / vim / htop 原有色彩
				c := cells[col]
				if !(c.Fg.Default && c.Bg.Default && !c.Reverse) {
					continue
				}
				cur := &out[col]
				if rule.isURL {
					cur.isURL = true
				}
				if !cur.hasFg && !cur.hasBg && !cur.bold {
					if rule.hasFg {
						cur.fg = rule.fg
						cur.hasFg = true
					}
					if rule.hasBg {
						cur.bg = rule.bg
						cur.hasBg = true
					}
					if rule.bold {
						cur.bold = true
					}
					hasAny = true
				} else if rule.isURL {
					hasAny = true
				}
			}
		}
	}

	// 用户自定义规则优先于内置场景规则
	for _, rule := range customCompiled {
		applyRule(rule)
	}
	for _, rule := range builtinCompiled {
		applyRule(rule)
	}

	if !hasAny {
		return nil
	}
	return out
}

// detectURLAtPosition 从终端某行某列提取 OSC 8 超链接或明文 http(s):// URL（供 Ctrl+Click 直开）
func detectURLAtPosition(snap termemu.FrameSnapshot, pos termCellPos) string {
	rowIdx := pos.line - (snap.ScrollbackLen - snap.ScrollOffset)
	if rowIdx < 0 || rowIdx >= len(snap.Lines) {
		return ""
	}
	cells := snap.Lines[rowIdx].Cells
	if pos.col < 0 || pos.col >= len(cells) {
		return ""
	}
	if u := strings.TrimSpace(cells[pos.col].LinkURL); strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		return u
	}
	lineText, colMap := buildLineTextWithColMap(cells)
	for _, loc := range termURLRe.FindAllStringIndex(lineText, -1) {
		if loc[0] >= len(colMap) {
			continue
		}
		startCol := colMap[loc[0]]
		endIdx := loc[1] - 1
		if endIdx >= len(colMap) {
			endIdx = len(colMap) - 1
		}
		endCol := colMap[endIdx]
		if pos.col >= startCol && pos.col <= endCol {
			raw := lineText[loc[0]:loc[1]]
			return strings.TrimRight(raw, ".,;:!?\"'")
		}
	}
	return ""
}

var sensitiveCmdRe = regexp.MustCompile(`(?i)(\bsshpass\s+-p\b|\bmysql\b[^;\n]*\s-p\S|--password(=|\s+)\S|\b[a-z0-9_]*(password|passwd|passphrase|secret|token|api_?key|access_?key|private_?key|auth_?token)\s*=\s*\S|\bcurl\b[^;\n]*\s(-u|--user)\s+\S+:\S+)`)

// extractTerminalPromptAndCommand 从当前终端实时快照的光标行（含自动折行）提取提示符前缀与回显的活跃命令行。
// 用于：1) 防护栏绕过（同步 Ctrl+L / 方向键翻历史 / 光标移动编辑 / Tab 补全后的真实远端命令行）；
// 2) 防密码明文落盘（远端关闭 PTY ECHO 时屏幕不回显输入内容，activeCmd 为空，绝不会把密码写入历史）。
func extractTerminalPromptAndCommand(snap termemu.FrameSnapshot) (promptPrefix, activeCmd string, hasShellPrompt bool) {
	if snap.AltScreen || len(snap.Lines) == 0 {
		return "", "", false
	}
	rowIdx := snap.CursorY
	if snap.ScrollOffset > 0 {
		rowIdx = snap.CursorY + snap.ScrollOffset
	}
	if rowIdx < 0 || rowIdx >= len(snap.Lines) {
		return "", "", false
	}

	rowToText := func(idx int) string {
		txt, _ := buildLineTextWithColMap(snap.Lines[idx].Cells)
		return strings.TrimRight(txt, " \t")
	}

	// 若长命令跨多行折行，向上回溯最多 3 行拼接完整逻辑行
	startRow := rowIdx
	for r := rowIdx - 1; r >= 0 && r >= rowIdx-3; r-- {
		prevTxt := rowToText(r)
		if prevTxt == "" {
			break
		}
		if _, _, ok := splitShellPromptPrefix(rowToText(startRow)); ok {
			break
		}
		if len([]rune(prevTxt)) >= max(1, snap.Cols-2) {
			startRow = r
		} else {
			break
		}
	}

	var full strings.Builder
	for r := startRow; r <= rowIdx; r++ {
		if r == rowIdx {
			cells := snap.Lines[r].Cells
			end := len(cells)
			for end > 0 && strings.TrimSpace(cells[end-1].Text) == "" {
				end--
			}
			end = max(end, min(snap.CursorX, len(cells)))
			text, _ := buildLineTextWithColMap(cells[:end])
			full.WriteString(text)
		} else {
			txt, _ := buildLineTextWithColMap(snap.Lines[r].Cells)
			full.WriteString(strings.TrimRight(txt, " "))
		}
	}

	line := full.String()
	if strings.TrimSpace(line) == "" {
		return "", "", false
	}
	prefix, cmd, ok := splitShellPromptPrefix(line)
	if !ok {
		return line, "", false
	}
	return prefix, cmd, true
}

func splitShellPromptPrefix(line string) (prefix, cmd string, ok bool) {
	markers := []string{"$ ", "# ", "% ", "❯ ", "➜ ", "λ ", "> "}
	bestIdx := -1
	bestLen := 0
	for _, m := range markers {
		idx := strings.Index(line, m)
		if idx >= 0 && (bestIdx < 0 || idx < bestIdx) {
			bestIdx = idx
			bestLen = len(m)
		}
	}
	// 也支持刚出现提示符、末尾无空格或带尾部空格被裁剪的空输入态（如 "deploy@host:~$"）
	if bestIdx < 0 {
		trimmed := strings.TrimRight(line, " \t")
		for _, tail := range []string{"$", "#", "%", "❯", "➜", "λ", ">"} {
			if strings.HasSuffix(trimmed, tail) {
				return trimmed, "", true
			}
		}
		return "", "", false
	}
	return line[:bestIdx+bestLen], line[bestIdx+bestLen:], true
}

func isSensitiveTerminalPrompt(promptLine string) bool {
	return sshcore.IsSensitiveTerminalPrompt(promptLine)
}

func isMaskedSecretEcho(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return false
	}
	for _, r := range trimmed {
		if r != '*' && r != '•' && r != '●' {
			return false
		}
	}
	return true
}

// isSensitiveCommandText 检测命令行本身是否包含明文密码/Token 参数或前导空格（HISTCONTROL=ignorespace 约定）
func isSensitiveCommandText(rawCmd string) bool {
	if rawCmd == "" {
		return true
	}
	if strings.HasPrefix(rawCmd, " ") || strings.HasPrefix(rawCmd, "\t") {
		return true
	}
	return sensitiveCmdRe.MatchString(rawCmd)
}
