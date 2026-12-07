package termkit

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// HighlightIntensity 控制终端输出语义高亮强度（纯渲染层装饰，不改变网格或复制内容）
type HighlightIntensity string

const (
	HighlightOff      HighlightIntensity = "off"
	HighlightStandard HighlightIntensity = "standard"
	HighlightRich     HighlightIntensity = "rich"
)

// HighlightRole 表示渲染层语义着色角色（映射到当前主题色板）
type HighlightRole string

const (
	RoleError     HighlightRole = "error"
	RoleWarning   HighlightRole = "warning"
	RoleSuccess   HighlightRole = "success"
	RoleAddress   HighlightRole = "address"
	RoleInterface HighlightRole = "interface"
	RoleURL       HighlightRole = "url"
	RoleMuted     HighlightRole = "muted"
)

// HighlightSpan 描述单行内一个非重叠语义高亮字节区间 [Start, End)
type HighlightSpan struct {
	Start int
	End   int
	Role  HighlightRole
}

// HighlightRule 描述单条预编译语义高亮规则
type HighlightRule struct {
	Role     HighlightRole
	RichOnly bool
	Re       *regexp.Regexp
}

// HighlightRuleParseError 记录自定义规则文件中某行的语法问题（单行跳过不阻断其余合法规则）
type HighlightRuleParseError struct {
	Line int
	Msg  string
}

const (
	maxCustomHighlightRules      = 256
	maxCustomHighlightPatternLen = 512
	maxCustomHighlightLineLen    = 4096
)

// HighlightEngine 承载预编译规则集并提供低分配行级匹配
type HighlightEngine struct {
	Profile string
	Rules   []HighlightRule
}

// BuiltinHighlightProfiles 返回所有内置语义规则集名称
func BuiltinHighlightProfiles() []string {
	return []string{"generic", "network", "syslog", "containers", "build"}
}

// NewHighlightEngine 按内置场景构建预编译高亮引擎，并可选追加用户自定义规则
func NewHighlightEngine(profile string, custom []HighlightRule) *HighlightEngine {
	prof := strings.ToLower(strings.TrimSpace(profile))
	if prof == "" {
		prof = "generic"
	}
	base := builtinHighlightRules(prof)
	rules := make([]HighlightRule, 0, len(base)+len(custom))
	rules = append(rules, base...)
	rules = append(rules, custom...)
	return &HighlightEngine{
		Profile: prof,
		Rules:   rules,
	}
}

// ParseCustomHighlightRules 解析 "role  regex" 声明式规则文本（支持 # 注释与空行）
func ParseCustomHighlightRules(raw string) ([]HighlightRule, []HighlightRuleParseError) {
	var (
		rules []HighlightRule
		errs  []HighlightRuleParseError
	)
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for idx, line := range lines {
		lineNo := idx + 1
		if len(line) > maxCustomHighlightLineLen {
			errs = append(errs, HighlightRuleParseError{Line: lineNo, Msg: "line exceeds 4096 bytes"})
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if len(rules) >= maxCustomHighlightRules {
			errs = append(errs, HighlightRuleParseError{Line: lineNo, Msg: "exceeds max 256 custom rules"})
			break
		}
		sp := strings.IndexAny(trimmed, " \t")
		if sp <= 0 {
			errs = append(errs, HighlightRuleParseError{Line: lineNo, Msg: "expected '<role> <regex>'"})
			continue
		}
		roleRaw := strings.ToLower(strings.TrimSpace(trimmed[:sp]))
		pat := strings.TrimSpace(trimmed[sp+1:])
		role, ok := parseHighlightRole(roleRaw)
		if !ok {
			errs = append(errs, HighlightRuleParseError{Line: lineNo, Msg: fmt.Sprintf("unknown role %q", roleRaw)})
			continue
		}
		if pat == "" || len(pat) > maxCustomHighlightPatternLen {
			errs = append(errs, HighlightRuleParseError{Line: lineNo, Msg: "pattern empty or exceeds 512 bytes"})
			continue
		}
		re, cerr := regexp.Compile(pat)
		if cerr != nil {
			errs = append(errs, HighlightRuleParseError{Line: lineNo, Msg: cerr.Error()})
			continue
		}
		rules = append(rules, HighlightRule{Role: role, Re: re})
	}
	return rules, errs
}

func parseHighlightRole(s string) (HighlightRole, bool) {
	switch HighlightRole(s) {
	case RoleError, RoleWarning, RoleSuccess, RoleAddress, RoleInterface, RoleURL, RoleMuted:
		return HighlightRole(s), true
	default:
		return "", false
	}
}

// HighlightLine 对单行输出执行非重叠语义匹配；调用方可传入复用切片 dst 以降低热路径分配
func (e *HighlightEngine) HighlightLine(line string, intensity HighlightIntensity, dst []HighlightSpan) []HighlightSpan {
	dst = dst[:0]
	if e == nil || intensity == HighlightOff || strings.TrimSpace(line) == "" {
		return dst
	}
	// 防止极长单行日志拖慢帧率，仅扫描前 4096 字节
	scan := line
	if len(scan) > maxCustomHighlightLineLen {
		scan = scan[:maxCustomHighlightLineLen]
	}

	for _, rule := range e.Rules {
		if rule.Re == nil {
			continue
		}
		if rule.RichOnly && intensity != HighlightRich {
			continue
		}
		locs := rule.Re.FindAllStringIndex(scan, 16)
		for _, loc := range locs {
			if loc[1] <= loc[0] {
				continue
			}
			if overlapsAnySpan(dst, loc[0], loc[1]) {
				continue
			}
			dst = append(dst, HighlightSpan{Start: loc[0], End: loc[1], Role: rule.Role})
		}
	}
	if len(dst) > 1 {
		sort.Slice(dst, func(i, j int) bool {
			return dst[i].Start < dst[j].Start
		})
	}
	return dst
}

func overlapsAnySpan(spans []HighlightSpan, start, end int) bool {
	for _, s := range spans {
		if start < s.End && end > s.Start {
			return true
		}
	}
	return false
}

var (
	reZeroErrors    = regexp.MustCompile(`(?i)\b0\s+(input\s+|output\s+)?(errors?|failures?|warnings?|drops?|crc|collisions?)\b`)
	reStdTimestamp  = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?\b`)
	reStdError      = regexp.MustCompile(`(?i)\b(ERROR|FATAL|PANIC|CRITICAL|CRIT|FAILED|FAIL|EXCEPTION|EMERG|ERR|DENIED|REFUSED|TIMEOUT|OOMKilled|CrashLoopBackOff)\b`)
	reStdWarning    = regexp.MustCompile(`(?i)\b(WARN|WARNING|DEPRECATED|RETRY|RETRYING|THROTTLED|DEGRADED|UNSTABLE)\b`)
	reStdLinkDown   = regexp.MustCompile(`(?i)\b(down|administratively down|notconnect|err-disabled|offline|disconnected)\b`)
	reStdLinkUp     = regexp.MustCompile(`(?i)\b(up/up|connected|online|established|FULL)\b`)
	reRichSuccess   = regexp.MustCompile(`(?i)\b(OK|PASS|PASSED|SUCCESS|SUCCEEDED|READY|ACTIVE|RUNNING|HEALTHY|200|201|204)\b`)
	reRichURL       = regexp.MustCompile(`https?://[^\s"'<>()]+`)
	reRichIPv4      = regexp.MustCompile(`\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)(?:/\d{1,2})?\b`)
	reRichMAC       = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{2}[:-]){5}[0-9a-f]{2}\b|\b(?:[0-9a-f]{4}\.){2}[0-9a-f]{4}\b`)
	reNetFacility   = regexp.MustCompile(`%[A-Z0-9_]+-[0-7]-[A-Z0-9_]+`)
	reNetInterface  = regexp.MustCompile(`\b(?:GigabitEthernet|TenGigabitEthernet|FastEthernet|Ethernet|Eth|Loopback|Vlan|Port-channel|ge-|xe-|et-|ens|eth|wlan|tun|wg|docker|br-)[A-Za-z0-9/._:-]+\b`)
	reBuildPass     = regexp.MustCompile(`(?i)\b(PASS|ok\s+\S+|Compiled successfully|Built in)\b`)
	reContainerStat = regexp.MustCompile(`\b(ImagePullBackOff|ErrImagePull|Pending|Terminating|Evicted)\b`)
)

func builtinHighlightRules(profile string) []HighlightRule {
	// 注意优先级：Muted 规则（如 "0 input errors"）排在 Error 之前，避免零错误计数误报红
	rules := []HighlightRule{
		{Role: RoleMuted, Re: reZeroErrors},
		{Role: RoleMuted, Re: reStdTimestamp},
	}
	switch profile {
	case "network":
		rules = append(rules,
			HighlightRule{Role: RoleWarning, Re: reNetFacility},
			HighlightRule{Role: RoleError, Re: reStdLinkDown},
			HighlightRule{Role: RoleSuccess, Re: reStdLinkUp},
			HighlightRule{Role: RoleInterface, RichOnly: true, Re: reNetInterface},
		)
	case "containers":
		rules = append(rules,
			HighlightRule{Role: RoleWarning, Re: reContainerStat},
		)
	case "build":
		rules = append(rules,
			HighlightRule{Role: RoleSuccess, Re: reBuildPass},
		)
	}
	rules = append(rules,
		HighlightRule{Role: RoleError, Re: reStdError},
		HighlightRule{Role: RoleWarning, Re: reStdWarning},
		HighlightRule{Role: RoleURL, RichOnly: true, Re: reRichURL},
		HighlightRule{Role: RoleAddress, RichOnly: true, Re: reRichIPv4},
		HighlightRule{Role: RoleAddress, RichOnly: true, Re: reRichMAC},
		HighlightRule{Role: RoleInterface, RichOnly: true, Re: reNetInterface},
		HighlightRule{Role: RoleSuccess, RichOnly: true, Re: reRichSuccess},
	)
	return rules
}
