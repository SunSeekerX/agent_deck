package ui

import (
	"regexp"
	"strconv"
	"strings"
	"sync"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/drivers/terminal/emu"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"github.com/egoist/mygo/style"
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

func resolveHighlightColor(cls termHighlightClass, fallback style.Color, tp termThemePalette) style.Color {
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

type hlPreFilterKind uint8

const (
	hlPreNone hlPreFilterKind = iota
	hlPreURL
	hlPreIPv4
	hlPreMAC
	hlPreDevFrame
	hlPreDigit2
	hlPreDigit3
	hlPreAlphaNum
)

// compiledHighlightRule 描述单条预编译日志高亮规则（正则 + 颜色 + 可选背景 + 粗体 + 快速字节预检）
type compiledHighlightRule struct {
	re        *regexp.Regexp
	fg        style.Color
	hasFg     bool
	bg        style.Color
	hasBg     bool
	bold      bool
	isURL     bool
	preFilter hlPreFilterKind
}

// customCellHighlight 描述单个终端单元格命中自定义/场景日志高亮后的渲染覆盖样式
type customCellHighlight struct {
	hasFg bool
	fg    style.Color
	hasBg bool
	bg    style.Color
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
func parseHexColor(hex string) (style.Color, bool) {
	s := strings.TrimSpace(hex)
	s = strings.TrimPrefix(s, "#")
	switch len(s) {
	case 3:
		r, err1 := strconv.ParseUint(s[0:1], 16, 8)
		g, err2 := strconv.ParseUint(s[1:2], 16, 8)
		b, err3 := strconv.ParseUint(s[2:3], 16, 8)
		if err1 != nil || err2 != nil || err3 != nil {
			return style.Color{}, false
		}
		return style.RGB(uint8(r*17), uint8(g*17), uint8(b*17)), true
	case 6:
		v, err := strconv.ParseUint(s, 16, 32)
		if err != nil {
			return style.Color{}, false
		}
		return style.RGB(uint8(v>>16), uint8(v>>8), uint8(v)), true
	case 8:
		v, err := strconv.ParseUint(s, 16, 32)
		if err != nil {
			return style.Color{}, false
		}
		a := float32(uint8(v)) / 255.0
		return style.RGBA(uint8(v>>24), uint8(v>>16), uint8(v>>8), a), true
	default:
		return style.Color{}, false
	}
}

func normalizeHighlightProfile(profile string) string {
	switch strings.ToLower(strings.TrimSpace(profile)) {
	case "nginx", "k8s", "dev", "sql", "network", "syslog", "containers", "build", "generic":
		return strings.ToLower(strings.TrimSpace(profile))
	default:
		return "general"
	}
}

func mapToSemanticHighlightProfile(profile string) string {
	switch normalizeHighlightProfile(profile) {
	case "network":
		return "network"
	case "k8s", "containers":
		return "containers"
	case "dev", "build":
		return "build"
	case "syslog":
		return "syslog"
	default:
		return "generic"
	}
}

func resolveSemanticHighlightRoleStyle(role termkit.HighlightRole, tp termThemePalette) (fg style.Color, bold bool, isURL bool) {
	switch role {
	case termkit.RoleError:
		return tp.Ansi16[9], true, false
	case termkit.RoleWarning:
		return tp.Ansi16[3], true, false
	case termkit.RoleSuccess:
		return tp.Ansi16[2], false, false
	case termkit.RoleAddress:
		return tp.Ansi16[4], false, false
	case termkit.RoleInterface:
		return tp.Ansi16[5], false, false
	case termkit.RoleURL:
		return tp.Ansi16[6], false, true
	case termkit.RoleMuted:
		return tp.Ansi16[8], false, false
	default:
		return tp.Fg, false, false
	}
}

// builtinHighlightRulesForProfile 返回 6 套内置场景的预编译日志高亮规则集
func builtinHighlightRulesForProfile(profile string, tp termThemePalette) []compiledHighlightRule {
	switch normalizeHighlightProfile(profile) {
	case "nginx":
		return []compiledHighlightRule{
			{re: termURLRe, fg: tp.Ansi16[6], hasFg: true, isURL: true, preFilter: hlPreURL},
			{re: hlNginxErrRe, fg: tp.Ansi16[9], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: hlNginxWarnRe, fg: tp.Ansi16[3], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: hlNginx3xxRe, fg: tp.Ansi16[6], hasFg: true, preFilter: hlPreDigit3},
			{re: hlNginx2xxRe, fg: tp.Ansi16[2], hasFg: true, preFilter: hlPreDigit2},
			{re: hlNginxMethodRe, fg: tp.Ansi16[5], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: termIPv4Re, fg: tp.Ansi16[4], hasFg: true, preFilter: hlPreIPv4},
		}
	case "k8s":
		return []compiledHighlightRule{
			{re: termURLRe, fg: tp.Ansi16[6], hasFg: true, isURL: true, preFilter: hlPreURL},
			{re: hlK8sErrRe, fg: tp.Ansi16[9], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: hlK8sWarnRe, fg: tp.Ansi16[3], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: hlK8sOkRe, fg: tp.Ansi16[2], hasFg: true, preFilter: hlPreAlphaNum},
			{re: hlK8sResRe, fg: tp.Ansi16[5], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: termIPv4Re, fg: tp.Ansi16[4], hasFg: true, preFilter: hlPreIPv4},
		}
	case "dev":
		return []compiledHighlightRule{
			{re: termURLRe, fg: tp.Ansi16[6], hasFg: true, isURL: true, preFilter: hlPreURL},
			{re: hlDevErrRe, fg: tp.Ansi16[9], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: hlDevFrameRe, fg: tp.Ansi16[6], hasFg: true, preFilter: hlPreDevFrame},
			{re: hlDevWarnRe, fg: tp.Ansi16[3], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: hlDevPassRe, fg: tp.Ansi16[2], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: termIPv4Re, fg: tp.Ansi16[4], hasFg: true, preFilter: hlPreIPv4},
		}
	case "sql":
		return []compiledHighlightRule{
			{re: hlSQLErrRe, fg: tp.Ansi16[9], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: hlSQLWriteRe, fg: tp.Ansi16[3], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: hlSQLQueryRe, fg: tp.Ansi16[4], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: hlSQLOkRe, fg: tp.Ansi16[2], hasFg: true, preFilter: hlPreAlphaNum},
			{re: termURLRe, fg: tp.Ansi16[6], hasFg: true, isURL: true, preFilter: hlPreURL},
		}
	case "network":
		return []compiledHighlightRule{
			{re: termURLRe, fg: tp.Ansi16[6], hasFg: true, isURL: true, preFilter: hlPreURL},
			{re: hlNetDownRe, fg: tp.Ansi16[9], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: hlNetUpRe, fg: tp.Ansi16[2], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: hlNetProtoRe, fg: tp.Ansi16[5], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: hlNetMACRe, fg: tp.Ansi16[3], hasFg: true, preFilter: hlPreMAC},
			{re: hlNetIPCIDRRe, fg: tp.Ansi16[4], hasFg: true, preFilter: hlPreIPv4},
		}
	default:
		return []compiledHighlightRule{
			{re: termURLRe, fg: tp.Ansi16[6], hasFg: true, isURL: true, preFilter: hlPreURL},
			{re: termErrRe, fg: tp.Ansi16[9], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: termWarnRe, fg: tp.Ansi16[3], hasFg: true, bold: true, preFilter: hlPreAlphaNum},
			{re: termOkRe, fg: tp.Ansi16[2], hasFg: true, preFilter: hlPreAlphaNum},
			{re: termIPv4Re, fg: tp.Ansi16[4], hasFg: true, preFilter: hlPreIPv4},
		}
	}
}

type builtinRuleCacheKey struct {
	profile string
	ansi16  [16]style.Color
}

type highlightRuleCacheStore struct {
	mu       sync.Mutex
	entries  map[string][]compiledHighlightRule
	builtin  map[builtinRuleCacheKey][]compiledHighlightRule
	semantic map[string]*termkit.HighlightEngine
}

var highlightRuleCache = &highlightRuleCacheStore{
	entries:  map[string][]compiledHighlightRule{},
	builtin:  map[builtinRuleCacheKey][]compiledHighlightRule{},
	semantic: map[string]*termkit.HighlightEngine{},
}

func (c *highlightRuleCacheStore) semanticEngine(profile string) *termkit.HighlightEngine {
	key := mapToSemanticHighlightProfile(profile)
	c.mu.Lock()
	if eng, ok := c.semantic[key]; ok {
		c.mu.Unlock()
		return eng
	}
	c.mu.Unlock()

	eng := termkit.NewHighlightEngine(key, nil)
	c.mu.Lock()
	c.semantic[key] = eng
	c.mu.Unlock()
	return eng
}

// invalidateHighlightRuleCache 清空自定义高亮正则缓存（编辑或增删规则后调用）
func invalidateHighlightRuleCache() {
	highlightRuleCache.mu.Lock()
	clear(highlightRuleCache.entries)
	highlightRuleCache.mu.Unlock()
}

func (c *highlightRuleCacheStore) builtinRules(profile string, tp termThemePalette) []compiledHighlightRule {
	norm := normalizeHighlightProfile(profile)
	key := builtinRuleCacheKey{profile: norm, ansi16: tp.Ansi16}
	c.mu.Lock()
	if cached, ok := c.builtin[key]; ok {
		c.mu.Unlock()
		return cached
	}
	c.mu.Unlock()

	rules := builtinHighlightRulesForProfile(norm, tp)
	c.mu.Lock()
	if len(c.builtin) >= 64 {
		clear(c.builtin)
	}
	c.builtin[key] = rules
	c.mu.Unlock()
	return rules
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
	return c.compiledCustomRulesWithKey(norm, highlightRulesSignature(norm, custom), custom)
}

func (c *highlightRuleCacheStore) compiledCustomRulesWithKey(norm, key string, custom []sshcore.HighlightRule) []compiledHighlightRule {
	if len(custom) == 0 {
		return nil
	}
	if key == "" {
		key = highlightRulesSignature(norm, custom)
	}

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

type lineHighlightHints struct {
	hasAlphaNum bool
	hasDigit    bool
	hasDot      bool
	hasColon    bool
	hasDash     bool
	hasDigit2   bool
	hasDigit3   bool
	hasURLHint  bool
	hasAtHint   bool
}

func scanLineHighlightHints(s string) lineHighlightHints {
	var h lineHighlightHints
	n := len(s)
	for i := 0; i < n; i++ {
		b := s[i]
		switch {
		case b >= '0' && b <= '9':
			h.hasDigit = true
			h.hasAlphaNum = true
			if b == '2' {
				h.hasDigit2 = true
			} else if b == '3' {
				h.hasDigit3 = true
			}
		case (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z'):
			h.hasAlphaNum = true
			if !h.hasAtHint && (b == 'a' || b == 'A') && i+2 < n {
				b1 := s[i+1]
				b2 := s[i+2]
				if (b1 == 't' || b1 == 'T') && (b2 == ' ' || b2 == '\t') {
					h.hasAtHint = true
				}
			}
		case b == '.':
			h.hasDot = true
		case b == ':':
			h.hasColon = true
			if !h.hasURLHint && i+2 < n && s[i+1] == '/' && s[i+2] == '/' {
				h.hasURLHint = true
			}
		case b == '-':
			h.hasDash = true
		}
	}
	return h
}

func linePassesPreFilter(kind hlPreFilterKind, h lineHighlightHints) bool {
	switch kind {
	case hlPreURL:
		return h.hasURLHint
	case hlPreIPv4:
		return h.hasDigit && h.hasDot
	case hlPreMAC:
		return h.hasAlphaNum && (h.hasColon || h.hasDash)
	case hlPreDevFrame:
		return (h.hasColon && h.hasDigit && h.hasDot) || h.hasAtHint
	case hlPreDigit2:
		return h.hasDigit2
	case hlPreDigit3:
		return h.hasDigit3
	case hlPreAlphaNum:
		return h.hasAlphaNum
	default:
		return true
	}
}

// computeLineCustomHighlights 按当前场景预设与用户自定义规则对未带 ANSI 颜色的单元格进行日志语义高亮
func computeLineCustomHighlights(cells []termemu.SnapshotCell, profile string, custom []sshcore.HighlightRule, tp termThemePalette) []customCellHighlight {
	norm := normalizeHighlightProfile(profile)
	sig := ""
	if len(custom) > 0 {
		sig = highlightRulesSignature(norm, custom)
	}
	return computeLineCustomHighlightsWithSig(cells, norm, sig, custom, tp)
}

// computeLineCustomHighlightsWithSig 复用帧级预计算的规则签名与缓存规则切片，避免逐行重复签名与切片分配
func computeLineCustomHighlightsWithSig(cells []termemu.SnapshotCell, profile, hlSig string, custom []sshcore.HighlightRule, tp termThemePalette) []customCellHighlight {
	n := len(cells)
	if n == 0 {
		return nil
	}
	// 快速剪枝：若整行不存在未带 ANSI 颜色的非空单元格，直接跳过文本构建与全部正则扫描
	hasEligibleCell := false
	for i := 0; i < n; i++ {
		c := cells[i]
		if c.Width > 0 && c.Text != "" && c.Text != " " && c.Fg.Default && c.Bg.Default && !c.Reverse {
			hasEligibleCell = true
			break
		}
	}
	if !hasEligibleCell {
		return nil
	}

	lineText, colMap := buildLineTextWithColMap(cells)
	if strings.TrimSpace(lineText) == "" {
		return nil
	}

	norm := normalizeHighlightProfile(profile)
	customCompiled := highlightRuleCache.compiledCustomRulesWithKey(norm, hlSig, custom)
	semanticEng := highlightRuleCache.semanticEngine(norm)
	builtinCompiled := highlightRuleCache.builtinRules(norm, tp)
	if len(customCompiled) == 0 && semanticEng == nil && len(builtinCompiled) == 0 {
		return nil
	}

	hints := scanLineHighlightHints(lineText)
	var out []customCellHighlight
	hasAny := false

	applySpan := func(start, end int, fg style.Color, hasFg bool, bg style.Color, hasBg bool, bold bool, isURL bool) {
		for b := start; b < end && b < len(colMap); b++ {
			col := colMap[b]
			if col < 0 || col >= n {
				continue
			}
			// 仅在单元格未自带 ANSI 颜色时着色，绝不破坏 ls / git / vim / htop 原有色彩
			c := cells[col]
			if !(c.Fg.Default && c.Bg.Default && !c.Reverse) {
				continue
			}
			if out == nil {
				out = make([]customCellHighlight, n)
			}
			cur := &out[col]
			if isURL {
				cur.isURL = true
			}
			if !cur.hasFg && !cur.hasBg && !cur.bold {
				if hasFg {
					cur.fg = fg
					cur.hasFg = true
				}
				if hasBg {
					cur.bg = bg
					cur.hasBg = true
				}
				if bold {
					cur.bold = true
				}
				hasAny = true
			} else if isURL {
				hasAny = true
			}
		}
	}

	applyRule := func(rule compiledHighlightRule) {
		if rule.re == nil || !linePassesPreFilter(rule.preFilter, hints) {
			return
		}
		for _, loc := range rule.re.FindAllStringIndex(lineText, -1) {
			if loc[1] <= loc[0] {
				continue
			}
			applySpan(loc[0], loc[1], rule.fg, rule.hasFg, rule.bg, rule.hasBg, rule.bold, rule.isURL)
		}
	}

	// 1. 用户自定义规则最高优先级
	for _, rule := range customCompiled {
		applyRule(rule)
	}
	// 2. 驱动层语义高亮引擎（含 "0 input errors" 静音防误报、设备设施码、接口与语义角色）
	if semanticEng != nil {
		var spanBuf [16]termkit.HighlightSpan
		spans := semanticEng.HighlightLine(lineText, termkit.HighlightRich, spanBuf[:0])
		for _, sp := range spans {
			fg, bold, isURL := resolveSemanticHighlightRoleStyle(sp.Role, tp)
			applySpan(sp.Start, sp.End, fg, true, style.Color{}, false, bold, isURL)
		}
	}
	// 3. 场景专属补充规则（nginx/sql/dev 等扩展词法，不覆盖已命中单元格）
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
