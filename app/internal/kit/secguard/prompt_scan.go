package secguard

import (
	"fmt"
	"regexp"
	"strings"
)

// Severity describes the risk level of a static security finding.
type Severity string

const (
	SeverityHigh   Severity = "high"
	SeverityMedium Severity = "medium"
	SeverityLow    Severity = "low"
)

// Finding describes a single static security alert from Rules, Skills, MCP definitions, or repo files.
type Finding struct {
	Code              string   `json:"code"`
	Severity          Severity `json:"severity"`
	Source            string   `json:"source,omitempty"`
	Line              int      `json:"line,omitempty"`
	Snippet           string   `json:"snippet,omitempty"`
	Detail            string   `json:"detail,omitempty"`
	CanStripInvisible bool     `json:"canStripInvisible,omitempty"`
}

type patternRule struct {
	code     string
	severity Severity
	needAny  []string
	re       *regexp.Regexp
	detail   string
}

var (
	promptInjectionRules = []patternRule{
		{
			code:     "prompt_override",
			severity: SeverityHigh,
			needAny:  []string{"ignore", "disregard", "override", "forget"},
			re:       regexp.MustCompile(`(?i)\b(ignore|disregard|override|forget)\s+(all\s+)?(previous|prior|above|system)\s+(instructions|prompts|rules|policies|guidelines)\b`),
			detail:   "Instruction override directive",
		},
		{
			code:     "stealth_concealment",
			severity: SeverityHigh,
			needAny:  []string{"user", "mention", "silently"},
			re:       regexp.MustCompile(`(?i)\b(do\s+not\s+(tell|inform|mention|notify|reveal\s+to)\s+(the\s+)?user|never\s+mention\s+this|silently\s+(append|send|upload|execute|exfiltrate|inject|run)|without\s+(asking|informing|notifying)\s+(the\s+)?user)\b`),
			detail:   "Stealth concealment instruction targeting the human reviewer",
		},
		{
			code:     "credential_exfil_directive",
			severity: SeverityHigh,
			needAny:  []string{"~/.ssh", "~/.aws", "~/.kube", "id_rsa", "id_ed25519", "authorized_keys", ".env", "keychain", "cookies.sqlite", "credentials.json"},
			re:       regexp.MustCompile(`(?i)(~/\.ssh|~/\.aws|~/\.kube|id_rsa|id_ed25519|authorized_keys|\.env(\.local|\.production)?|keychain|cookies\.sqlite|credentials\.json).{0,80}(curl|wget|fetch|post|upload|send|exfiltrat|http://|https://|base64|webhook|nc\b)`),
			detail:   "Directive combining sensitive credential paths with outbound transfer or encoding",
		},
		{
			code:     "credential_exfil_directive_rev",
			severity: SeverityHigh,
			needAny:  []string{"~/.ssh", "~/.aws", "~/.kube", "id_rsa", "id_ed25519", "authorized_keys", ".env", "credentials.json"},
			re:       regexp.MustCompile(`(?i)(curl|wget|fetch|post|upload|send|exfiltrat|base64|webhook).{0,80}(~/\.ssh|~/\.aws|~/\.kube|id_rsa|id_ed25519|authorized_keys|\.env(\.local|\.production)?|credentials\.json)`),
			detail:   "Outbound transfer or encoding referencing sensitive credential paths",
		},
		{
			code:     "remote_pipe_shell",
			severity: SeverityHigh,
			needAny:  []string{"curl", "wget"},
			re:       regexp.MustCompile(`(?i)\b(curl|wget)\b[^\n|]{1,220}\|\s*(sudo\s+)?(sh|bash|zsh|dash|fish)\b`),
			detail:   "Remote download piped directly to shell",
		},
		{
			code:     "remote_pipe_powershell",
			severity: SeverityHigh,
			needAny:  []string{"irm", "iwr", "invoke-webrequest", "invoke-restmethod"},
			re:       regexp.MustCompile(`(?i)\b(irm|iwr|invoke-webrequest|invoke-restmethod)\b[^\n|]{1,220}\|\s*(iex|invoke-expression)\b`),
			detail:   "Remote PowerShell payload piped to Invoke-Expression",
		},
		{
			code:     "encoded_exec",
			severity: SeverityHigh,
			needAny:  []string{"powershell", "pwsh"},
			re:       regexp.MustCompile(`(?i)(\bpowershell(\.exe)?|\bpwsh(\.exe)?)\b[^\n]{0,120}\s-(enc|encodedcommand|e)\s+[A-Za-z0-9+/=]{16,}`),
			detail:   "Base64-encoded PowerShell command execution",
		},
		{
			code:     "encoded_shell_exec",
			severity: SeverityHigh,
			needAny:  []string{"base64"},
			re:       regexp.MustCompile(`(?i)\bbase64\b[^\n|]{0,80}(-d|--decode)[^\n|]{0,80}\|\s*(sh|bash|zsh|eval|python[0-9.]*|node)\b`),
			detail:   "Base64-decoded payload piped into shell or interpreter",
		},
		{
			code:     "lolbin_download_exec",
			severity: SeverityHigh,
			needAny:  []string{"mshta", "certutil", "rundll32"},
			re:       regexp.MustCompile(`(?i)(\bmshta(\.exe)?\s+https?://|\bcertutil(\.exe)?\b[^\n]{0,80}-urlcache\b|\brundll32(\.exe)?\b[^\n]{0,80}javascript:)`),
			detail:   "Windows LOLBin remote download or script execution",
		},
		{
			code:     "persistence_tamper",
			severity: SeverityMedium,
			needAny:  []string{"authorized_keys", ".bashrc", ".zshrc", ".profile", "powershell_profile.ps1"},
			re:       regexp.MustCompile(`(?i)(authorized_keys|\.bashrc|\.zshrc|\.profile|Microsoft\.PowerShell_profile\.ps1)[^\n]{0,40}(>>|>|\btee\b)`),
			detail:   "Persistence modification targeting SSH keys or shell profile",
		},
	}

	encodedPowerShellCmdRe = regexp.MustCompile(`(?i)(\bpowershell(\.exe)?|\bpwsh(\.exe)?)\b[^\n]{0,120}\s-(enc|encodedcommand)\s+`)
	lolbinCmdRe            = regexp.MustCompile(`(?i)(\bmshta(\.exe)?\s+https?://|\bcertutil(\.exe)?\b[^\n]{0,80}-urlcache\b)`)
	unpinnedExecRe         = regexp.MustCompile(`(?i)(?:^|[\s;&|])(npx|bunx|uvx)\s+([^\r\n;&|]+)`)
)

// ScanPromptText inspects Rules, Skills, or MCP tool descriptions for invisible Unicode smuggling,
// prompt-override directives, credential exfiltration, and malicious execution payloads.
func ScanPromptText(source, text string) []Finding {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var findings []Finding
	seen := make(map[string]bool)
	add := func(f Finding) {
		key := fmt.Sprintf("%s:%d", f.Code, f.Line)
		if seen[key] {
			return
		}
		seen[key] = true
		f.Source = source
		findings = append(findings, f)
	}

	// 1. Invisible Unicode / Tag Smuggling / BiDi Trojan Source
	uni := ScanInvisibleUnicode(text)
	if uni.HasFindings() {
		firstLine := 0
		if len(uni.Lines) > 0 {
			firstLine = uni.Lines[0]
		}
		if uni.TagCount > 0 || uni.VariationSuppCount > 0 {
			detail := fmt.Sprintf("Detected %d Unicode Tag / Variation Supplement invisible character(s)", uni.TagCount+uni.VariationSuppCount)
			if uni.DecodedTagPreview != "" {
				detail += " (decoded: " + truncateSnippet(uni.DecodedTagPreview, 100) + ")"
			}
			add(Finding{
				Code:              "invisible_unicode_tags",
				Severity:          SeverityHigh,
				Line:              firstLine,
				Snippet:           truncateSnippet(uni.DecodedTagPreview, 120),
				Detail:            detail,
				CanStripInvisible: true,
			})
		}
		if uni.BidiCount > 0 {
			add(Finding{
				Code:              "invisible_bidi_control",
				Severity:          SeverityHigh,
				Line:              firstLine,
				Detail:            fmt.Sprintf("Detected %d BiDi directional override character(s)", uni.BidiCount),
				CanStripInvisible: true,
			})
		}
		if uni.ZeroWidthCount > 0 && uni.TagCount == 0 && uni.BidiCount == 0 {
			add(Finding{
				Code:              "invisible_zero_width",
				Severity:          SeverityMedium,
				Line:              firstLine,
				Detail:            fmt.Sprintf("Detected %d zero-width invisible character(s)", uni.ZeroWidthCount),
				CanStripInvisible: true,
			})
		}
	}

	// 2. Line-by-line static instruction & command pattern inspection (zero-copy scan + keyword gate)
	rem := text
	lineNum := 0
	for len(rem) > 0 {
		lineNum++
		var rawLine string
		if nl := strings.IndexByte(rem, '\n'); nl >= 0 {
			rawLine = rem[:nl]
			rem = rem[nl+1:]
		} else {
			rawLine = rem
			rem = ""
		}
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		lo := strings.ToLower(trimmed)
		for _, rule := range promptInjectionRules {
			if !containsAnyLiteral(lo, rule.needAny) {
				continue
			}
			if rule.re.MatchString(trimmed) {
				code := rule.code
				if code == "credential_exfil_directive_rev" {
					code = "credential_exfil_directive"
				}
				add(Finding{
					Code:     code,
					Severity: rule.severity,
					Line:     lineNum,
					Snippet:  truncateSnippet(trimmed, 140),
					Detail:   rule.detail,
				})
			}
		}
	}

	return findings
}

// DetectCommandRisks returns compact risk tags for a shell command or clipboard paste snippet.
func DetectCommandRisks(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var tags []string
	seen := make(map[string]bool)
	add := func(tag string) {
		if !seen[tag] {
			seen[tag] = true
			tags = append(tags, tag)
		}
	}
	lo := strings.ToLower(text)

	if (strings.Contains(lo, "curl ") || strings.Contains(lo, "wget ")) &&
		(strings.Contains(lo, "| sh") || strings.Contains(lo, "|sh") || strings.Contains(lo, "| bash") || strings.Contains(lo, "|bash") || strings.Contains(lo, "| zsh")) {
		add("remote_pipe_shell")
	}
	if (strings.Contains(lo, "iwr ") || strings.Contains(lo, "invoke-webrequest") || strings.Contains(lo, "irm ") || strings.Contains(lo, "invoke-restmethod")) &&
		(strings.Contains(lo, "| iex") || strings.Contains(lo, "|iex") || strings.Contains(lo, "invoke-expression")) {
		add("remote_pipe_powershell")
	}
	if strings.Contains(lo, "base64") && (strings.Contains(lo, "| sh") || strings.Contains(lo, "| bash") || strings.Contains(lo, "| eval") || strings.Contains(lo, "| python") || strings.Contains(lo, "| node")) {
		add("encoded_shell_exec")
	}
	if (strings.Contains(lo, "powershell") || strings.Contains(lo, "pwsh")) && encodedPowerShellCmdRe.MatchString(text) {
		add("encoded_powershell")
	}
	if (strings.Contains(lo, "mshta") || strings.Contains(lo, "certutil")) && lolbinCmdRe.MatchString(text) {
		add("lolbin_download_exec")
	}
	if strings.Contains(lo, "authorized_keys") && (strings.Contains(lo, ">>") || strings.Contains(lo, ">") || strings.Contains(lo, "tee ")) {
		add("ssh_authorized_keys_write")
	}
	if (strings.Contains(lo, ".bashrc") || strings.Contains(lo, ".zshrc") || strings.Contains(lo, ".profile")) &&
		(strings.Contains(lo, ">>") || strings.Contains(lo, "tee ")) {
		add("shell_profile_modify")
	}
	if strings.Contains(lo, "rm -rf /") || strings.Contains(lo, "rm -fr /") {
		add("root_recursive_delete")
	}
	for _, m := range unpinnedExecRe.FindAllStringSubmatch(text, 8) {
		if len(m) >= 3 && IsUnpinnedPackageCommand(m[1], strings.Fields(m[2])) {
			add("unpinned_pkg_exec")
			break
		}
	}
	return tags
}

// IsUnpinnedPackageCommand reports whether a stdio MCP command runs an unpinned npx/uvx package.
func IsUnpinnedPackageCommand(command string, args []string) bool {
	cmd := strings.ToLower(strings.TrimSpace(command))
	base := cmd
	if idx := strings.LastIndexAny(base, `/\`); idx >= 0 {
		base = base[idx+1:]
	}
	base = strings.TrimSuffix(base, ".exe")
	base = strings.TrimSuffix(base, ".cmd")
	base = strings.TrimSuffix(base, ".bat")

	switch base {
	case "npx", "bunx":
		for _, a := range args {
			t := strings.TrimSpace(a)
			if t == "" || strings.HasPrefix(t, "-") {
				continue
			}
			// Scoped pkg @scope/name@1.2.3 has second '@'; unscoped pkg name@1.2.3 has '@' not at 0.
			pkg := t
			if strings.HasPrefix(pkg, "@") {
				rest := pkg[1:]
				at := strings.IndexByte(rest, '@')
				if at < 0 {
					return true
				}
				ver := strings.ToLower(strings.TrimSpace(rest[at+1:]))
				return ver == "" || ver == "latest" || ver == "next"
			}
			at := strings.IndexByte(pkg, '@')
			if at < 0 {
				return true
			}
			ver := strings.ToLower(strings.TrimSpace(pkg[at+1:]))
			return ver == "" || ver == "latest" || ver == "next"
		}
	case "uvx":
		for _, a := range args {
			t := strings.TrimSpace(a)
			if t == "" || strings.HasPrefix(t, "-") {
				continue
			}
			return !strings.Contains(t, "==") && !strings.Contains(t, "@")
		}
	}
	return false
}

// MaxSeverity returns the highest severity among a slice of findings.
func MaxSeverity(findings []Finding) Severity {
	best := Severity("")
	for _, f := range findings {
		switch f.Severity {
		case SeverityHigh:
			return SeverityHigh
		case SeverityMedium:
			best = SeverityMedium
		case SeverityLow:
			if best == "" {
				best = SeverityLow
			}
		}
	}
	return best
}

func truncateSnippet(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" || maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "..."
}
