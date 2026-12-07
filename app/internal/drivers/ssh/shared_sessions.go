package sshcore

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/kit/i18n"
	"gopkg.in/yaml.v3"
)

var (
	sharedSensitiveKeySubstrings = []string{
		"TOKEN", "SECRET", "KEY", "PASS", "PWD", "AUTH",
		"CRED", "COOKIE", "JWT", "BEARER", "PRIVATE", "API",
	}
	sharedPEMPrivateKeyRe = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	sharedPEMHeaderOnlyRe = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*$`)
	sharedURLCredRe       = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.\-]*://)([^\s/@:'"]*):([^\s/@'"]+)@`)
	sharedCLISecretFlagRe = regexp.MustCompile("(?i)(^|[\\s(;|&])(--(?:proxy-password|proxy-pass|access-token|private-key|password|passwd|api-key|apikey|secret|bearer|token|pass|auth|pwd)|-(?:password|passwd|pass))(=|\\s+)(?:'[^']*'|\"(?:[^\"\\\\]|\\\\.)*\"|[^\\s;|&`]+)")
	sharedSSHPassFlagRe   = regexp.MustCompile("(?i)(^|[\\s(;|&])(sshpass(?:\\s+-[ve])*\\s+-p)(\\s*)(?:'[^']*'|\"(?:[^\"\\\\]|\\\\.)*\"|[^\\s;|&`]+)")
	sharedUserPassFlagRe  = regexp.MustCompile("(?i)(^|[\\s(;|&])(--(?:proxy-user|user))(=|\\s+)(?:'([^':]*):[^']*'|\"([^\":]*):(?:[^\"\\\\]|\\\\.)*\"|([^\\s;|&`:]+):[^\\s;|&`]+)")
	sharedCurlSegmentRe   = regexp.MustCompile("(?i)(^|[\\s(;|&])(curl\\b[^\\n;|&`]*)")
	sharedShortUFlagRe    = regexp.MustCompile("(^|\\s)(-[uU])(\\s*)(?:'([^']*)'|\"((?:[^\"\\\\]|\\\\.)*)\"|([^\\s;|&`]+))")
	sharedInlineEnvRe     = regexp.MustCompile("(^|[\\s(;|&])([A-Za-z_][A-Za-z0-9_]*)(=)(?:'[^']*'|\"(?:[^\"\\\\]|\\\\.)*\"|[^\\s;|&`]+)")
	sharedAuthSchemeRe    = regexp.MustCompile(`(?i)\b(Bearer|Basic)(\s+)([A-Za-z0-9._~+/=-]{3,})`)
	sharedKnownTokenRe    = regexp.MustCompile(`(^|[\s"'=,:;(\[])(sk-[A-Za-z0-9_\-]{3,}|ghp_[A-Za-z0-9_]{3,}|github_pat_[A-Za-z0-9_]{3,}|glpat-[A-Za-z0-9_\-]{3,}|xox[a-zA-Z0-9_\-]{3,}|AKIA[0-9A-Z]{6,})`)
)

const (
	sharedCatalogFormatID      = "agentdeck-shared-sessions"
	sharedCatalogFormatVersion = 1
)

// SharedSessionCatalog 表示团队共享的只读脱敏会话目录（支持 JSON / YAML 提交至 Git 协同）
type SharedSessionCatalog struct {
	Format      string        `json:"format,omitempty"`
	Version     int           `json:"version,omitempty"`
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	ExportedAt  string        `json:"exportedAt,omitempty"`
	ReadOnly    bool          `json:"readOnly"`
	Folders     []Folder      `json:"folders,omitempty"`
	Hosts       []HostProfile `json:"hosts,omitempty"`
}

// LoadSharedSessionsFile 只读加载团队共享的 JSON/YAML 会话文件并强制剥离一切敏感凭据
func LoadSharedSessionsFile(filePath string) (*SharedSessionCatalog, error) {
	filePath = strings.TrimSpace(filePath)
	if filePath == "" {
		return nil, i18n.NewError("t_err_ssh_shared_path_empty", "Shared session file path cannot be empty", nil, nil)
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return nil, i18n.NewError("t_err_ssh_shared_read_failed", "Failed to read shared session catalog", nil, err)
	}
	base := filepath.Base(filePath)
	fallbackName := strings.TrimSuffix(base, filepath.Ext(base))
	return ParseSharedSessionsBytes(raw, fallbackName)
}

// ParseSharedSessionsBytes 解析 JSON 或 YAML 字节流为只读脱敏的 SharedSessionCatalog
func ParseSharedSessionsBytes(data []byte, fallbackName string) (*SharedSessionCatalog, error) {
	decoded, _ := DecodeImportBytes(data)
	trimmed := strings.TrimSpace(decoded)
	if trimmed == "" {
		return nil, i18n.NewError("t_err_ssh_shared_empty", "Shared session catalog is empty", nil, nil)
	}

	var cat SharedSessionCatalog
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal([]byte(trimmed), &cat); err != nil {
			return nil, i18n.NewError("t_err_ssh_shared_parse_failed", "Failed to parse shared session JSON", nil, err)
		}
	} else {
		var rawYAML any
		if err := yaml.Unmarshal([]byte(trimmed), &rawYAML); err != nil {
			return nil, i18n.NewError("t_err_ssh_shared_parse_failed", "Failed to parse shared session YAML", nil, err)
		}
		norm := normalizeYAMLValue(rawYAML)
		jsonBytes, err := json.Marshal(norm)
		if err != nil {
			return nil, i18n.NewError("t_err_ssh_shared_parse_failed", "Failed to normalize shared session YAML", nil, err)
		}
		if err := json.Unmarshal(jsonBytes, &cat); err != nil {
			return nil, i18n.NewError("t_err_ssh_shared_parse_failed", "Failed to decode shared session catalog", nil, err)
		}
	}

	sanitizeSharedCatalog(&cat, fallbackName)
	return &cat, nil
}

// ExportSharedSessionsJSON 将文件夹与主机列表脱敏导出为可供团队提交 Git 的共享 JSON
func ExportSharedSessionsJSON(folders []Folder, hosts []HostProfile, catalogName string) ([]byte, error) {
	name := strings.TrimSpace(catalogName)
	if name == "" {
		name = "Team Shared Sessions"
	}

	cleanFolders := make([]Folder, 0, len(folders))
	for _, f := range folders {
		cf := f
		cf.DefaultProxyPass = ""
		cf.DefaultProxyCommand = sanitizeSharedSecretText(cf.DefaultProxyCommand)
		if cf.DefaultProxyType == "" {
			cf.DefaultProxyType = ProxyNone
		}
		cleanFolders = append(cleanFolders, cf)
	}

	cleanHosts := make([]HostProfile, 0, len(hosts))
	for _, h := range hosts {
		ch := h
		ch.Password = ""
		ch.KeyContent = ""
		ch.Passphrase = ""
		ch.TOTPSecret = ""
		ch.ProxyPass = ""
		ch.EnvVars = sanitizeSharedEnvVars(ch.EnvVars)
		ch.ProxyCommand = sanitizeSharedSecretText(ch.ProxyCommand)
		ch.StartupCmd = sanitizeSharedSecretText(ch.StartupCmd)
		ch.Notes = sanitizeSharedSecretText(ch.Notes)
		ch.LastUsedAt = 0
		ch.Protocol = ch.EffectiveProtocol()
		ch.Port = ch.EffectivePort()
		if ch.ProxyType == "" {
			ch.ProxyType = ProxyNone
		}
		ch.ProtocolCfg = cloneProtocolConfig(ch.ProtocolCfg)
		if ch.Tags != nil {
			ch.Tags = append([]string(nil), ch.Tags...)
		}
		cleanHosts = append(cleanHosts, ch)
	}

	cat := SharedSessionCatalog{
		Format:     sharedCatalogFormatID,
		Version:    sharedCatalogFormatVersion,
		Name:       name,
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		ReadOnly:   true,
		Folders:    cleanFolders,
		Hosts:      cleanHosts,
	}
	raw, err := json.MarshalIndent(cat, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func sanitizeSharedCatalog(cat *SharedSessionCatalog, fallbackName string) {
	cat.Name = strings.TrimSpace(cat.Name)
	if cat.Name == "" {
		cat.Name = firstNonEmptyStr(fallbackName, "Shared Sessions")
	}
	cat.ReadOnly = true

	for i := range cat.Folders {
		f := &cat.Folders[i]
		f.ID = strings.TrimSpace(f.ID)
		if f.ID == "" {
			f.ID = "shared-fld-" + strconv.Itoa(i+1)
		}
		f.ParentID = strings.TrimSpace(f.ParentID)
		f.Name = strings.TrimSpace(f.Name)
		f.DefaultProxyPass = ""
		f.DefaultProxyCommand = sanitizeSharedSecretText(f.DefaultProxyCommand)
		if f.DefaultProxyType == "" {
			f.DefaultProxyType = ProxyNone
		}
	}

	for i := range cat.Hosts {
		h := &cat.Hosts[i]
		h.ID = strings.TrimSpace(h.ID)
		if h.ID == "" {
			h.ID = "shared-host-" + strconv.Itoa(i+1)
		}
		h.FolderID = strings.TrimSpace(h.FolderID)
		h.Host = strings.TrimSpace(h.Host)
		h.Name = firstNonEmptyStr(h.Name, h.Host)
		h.User = strings.TrimSpace(h.User)
		h.Protocol = h.EffectiveProtocol()
		h.Port = h.EffectivePort()
		if h.ProxyType == "" {
			h.ProxyType = ProxyNone
		}
		// 强制清空一切敏感凭据字段并脱敏自由文本/环境变量，杜绝团队共享目录误含密
		h.Password = ""
		h.KeyContent = ""
		h.Passphrase = ""
		h.TOTPSecret = ""
		h.ProxyPass = ""
		h.EnvVars = sanitizeSharedEnvVars(h.EnvVars)
		h.ProxyCommand = sanitizeSharedSecretText(h.ProxyCommand)
		h.StartupCmd = sanitizeSharedSecretText(h.StartupCmd)
		h.Notes = sanitizeSharedSecretText(h.Notes)
	}
}

func isSensitiveEnvKey(key string) bool {
	up := strings.ToUpper(strings.TrimSpace(key))
	if up == "" {
		return false
	}
	for _, sub := range sharedSensitiveKeySubstrings {
		if strings.Contains(up, sub) {
			return true
		}
	}
	return false
}

func containsSensitiveEnvValue(val string) bool {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return false
	}
	if strings.Contains(trimmed, "-----BEGIN ") && strings.Contains(trimmed, "PRIVATE KEY-----") {
		return true
	}
	if sharedURLCredRe.MatchString(trimmed) || sharedAuthSchemeRe.MatchString(trimmed) || sharedKnownTokenRe.MatchString(trimmed) {
		return true
	}
	low := strings.ToLower(trimmed)
	if strings.HasPrefix(low, "bearer ") || strings.HasPrefix(low, "basic ") {
		return true
	}
	for _, pref := range []string{"sk-", "ghp_", "github_pat_", "glpat-", "xox", "AKIA"} {
		if strings.HasPrefix(trimmed, pref) {
			return true
		}
	}
	return false
}

func sanitizeSharedEnvVars(env string) string {
	if strings.TrimSpace(env) == "" {
		return ""
	}
	scrubbed := sharedPEMPrivateKeyRe.ReplaceAllString(env, "[REDACTED_PRIVATE_KEY]")
	scrubbed = sharedPEMHeaderOnlyRe.ReplaceAllString(scrubbed, "[REDACTED_PRIVATE_KEY]")

	lines := strings.Split(scrubbed, "\n")
	for i, rawLine := range lines {
		line := strings.TrimSuffix(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			lines[i] = ""
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			lines[i] = sanitizeSharedSecretText(line)
			continue
		}
		leadLen := len(line) - len(strings.TrimLeft(line, " \t"))
		lead := line[:leadLen]
		rest := line[leadLen:]
		exportPrefix := ""
		if len(rest) >= 7 && strings.EqualFold(rest[:6], "export") && (rest[6] == ' ' || rest[6] == '\t') {
			afterExp := strings.TrimLeft(rest[6:], " \t")
			exportPrefix = rest[:len(rest)-len(afterExp)]
			rest = afterExp
		}
		if eq := strings.IndexByte(rest, '='); eq > 0 {
			key := strings.TrimSpace(rest[:eq])
			rawVal := rest[eq+1:]
			unquoted := strings.Trim(strings.TrimSpace(rawVal), `"'`)
			if isSensitiveEnvKey(key) || containsSensitiveEnvValue(unquoted) {
				lines[i] = lead + exportPrefix + key + "=[REDACTED]"
			} else {
				lines[i] = lead + exportPrefix + key + "=" + sanitizeSharedSecretText(rawVal)
			}
			continue
		}
		lines[i] = sanitizeSharedSecretText(line)
	}
	return strings.Join(lines, "\n")
}

func sanitizeSharedSecretText(s string) string {
	if s == "" {
		return ""
	}
	out := sharedPEMPrivateKeyRe.ReplaceAllString(s, "[REDACTED_PRIVATE_KEY]")
	out = sharedPEMHeaderOnlyRe.ReplaceAllString(out, "[REDACTED_PRIVATE_KEY]")
	out = sharedURLCredRe.ReplaceAllString(out, "${1}${2}:[REDACTED]@")
	out = sharedCLISecretFlagRe.ReplaceAllString(out, "${1}${2}${3}[REDACTED]")
	out = sharedSSHPassFlagRe.ReplaceAllString(out, "${1}${2}${3}[REDACTED]")
	out = scrubUserColonPassFlags(out)
	out = scrubCurlShortUserFlags(out)
	out = scrubInlineSecretEnvAssignments(out)
	out = sharedAuthSchemeRe.ReplaceAllString(out, "${1}${2}[REDACTED]")
	out = sharedKnownTokenRe.ReplaceAllString(out, "${1}[REDACTED]")
	return out
}

func scrubUserColonPassFlags(s string) string {
	idxs := sharedUserPassFlagRe.FindAllStringSubmatchIndex(s, -1)
	if len(idxs) == 0 {
		return s
	}
	var sb strings.Builder
	last := 0
	for _, m := range idxs {
		sb.WriteString(s[last:m[0]])
		prefix := s[m[2]:m[3]]
		flag := s[m[4]:m[5]]
		sep := s[m[6]:m[7]]
		user := ""
		switch {
		case m[8] >= 0:
			user = s[m[8]:m[9]]
		case m[10] >= 0:
			user = s[m[10]:m[11]]
		case m[12] >= 0:
			user = s[m[12]:m[13]]
		}
		sb.WriteString(prefix)
		sb.WriteString(flag)
		sb.WriteString(sep)
		sb.WriteString(user)
		sb.WriteString(":[REDACTED]")
		last = m[1]
	}
	sb.WriteString(s[last:])
	return sb.String()
}

func scrubCurlShortUserFlags(s string) string {
	segIdxs := sharedCurlSegmentRe.FindAllStringSubmatchIndex(s, -1)
	if len(segIdxs) == 0 {
		return s
	}
	var sb strings.Builder
	last := 0
	for _, seg := range segIdxs {
		sb.WriteString(s[last:seg[4]])
		curlCmd := s[seg[4]:seg[5]]
		flagIdxs := sharedShortUFlagRe.FindAllStringSubmatchIndex(curlCmd, -1)
		if len(flagIdxs) == 0 {
			sb.WriteString(curlCmd)
		} else {
			fLast := 0
			for _, m := range flagIdxs {
				sb.WriteString(curlCmd[fLast:m[0]])
				sb.WriteString(curlCmd[m[2]:m[3]])
				sb.WriteString(curlCmd[m[4]:m[5]])
				sb.WriteString(curlCmd[m[6]:m[7]])
				val := ""
				switch {
				case m[8] >= 0:
					val = curlCmd[m[8]:m[9]]
				case m[10] >= 0:
					val = curlCmd[m[10]:m[11]]
				case m[12] >= 0:
					val = curlCmd[m[12]:m[13]]
				}
				if colon := strings.IndexByte(val, ':'); colon >= 0 {
					sb.WriteString(val[:colon])
					sb.WriteString(":[REDACTED]")
				} else {
					sb.WriteString("[REDACTED]")
				}
				fLast = m[1]
			}
			sb.WriteString(curlCmd[fLast:])
		}
		last = seg[5]
	}
	sb.WriteString(s[last:])
	return sb.String()
}

func scrubInlineSecretEnvAssignments(s string) string {
	idxs := sharedInlineEnvRe.FindAllStringSubmatchIndex(s, -1)
	if len(idxs) == 0 {
		return s
	}
	var sb strings.Builder
	last := 0
	for _, m := range idxs {
		key := s[m[4]:m[5]]
		if !isSensitiveEnvKey(key) {
			continue
		}
		sb.WriteString(s[last:m[0]])
		sb.WriteString(s[m[2]:m[3]])
		sb.WriteString(key)
		sb.WriteString("=[REDACTED]")
		last = m[1]
	}
	sb.WriteString(s[last:])
	return sb.String()
}

func normalizeYAMLValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeYAMLValue(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[fmt.Sprint(k)] = normalizeYAMLValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = normalizeYAMLValue(item)
		}
		return out
	default:
		return v
	}
}
