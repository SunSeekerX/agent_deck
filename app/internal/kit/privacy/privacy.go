package privacy

import (
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
)

// MaskPlaceholder 为隐私保护模式下对敏感密钥、口令与凭据摘要的统一零长度泄露占位符。
const MaskPlaceholder = "••••••••"

var publicEmailDomains = map[string]struct{}{
	"gmail.com":      {},
	"googlemail.com": {},
	"outlook.com":    {},
	"hotmail.com":    {},
	"live.com":       {},
	"msn.com":        {},
	"icloud.com":     {},
	"me.com":         {},
	"mac.com":        {},
	"qq.com":         {},
	"vip.qq.com":     {},
	"foxmail.com":    {},
	"163.com":        {},
	"126.com":        {},
	"yeah.net":       {},
	"yahoo.com":      {},
	"proton.me":      {},
	"protonmail.com": {},
	"yandex.com":     {},
	"yandex.ru":      {},
}

var publicOfficialHosts = map[string]struct{}{
	"localhost":                           {},
	"127.0.0.1":                           {},
	"::1":                                 {},
	"api.anthropic.com":                   {},
	"claude.ai":                           {},
	"console.anthropic.com":               {},
	"api.openai.com":                      {},
	"chatgpt.com":                         {},
	"auth.openai.com":                     {},
	"platform.openai.com":                 {},
	"generativelanguage.googleapis.com":   {},
	"oauth2.googleapis.com":               {},
	"aiplatform.googleapis.com":           {},
	"cloudcode-pa.googleapis.com":         {},
	"api.x.ai":                            {},
	"grok.com":                            {},
	"cli-chat-proxy.grok.com":             {},
	"api2.cursor.sh":                      {},
	"api.cursor.com":                      {},
	"cursor.com":                          {},
	"api.github.com":                      {},
	"github.com":                          {},
	"api.githubcopilot.com":               {},
	"copilot-proxy.githubusercontent.com": {},
	"openrouter.ai":                       {},
	"api.deepseek.com":                    {},
	"dashscope.aliyuncs.com":              {},
	"ark.cn-beijing.volces.com":           {},
	"open.bigmodel.cn":                    {},
	"api.moonshot.cn":                     {},
	"api.minimax.chat":                    {},
	"api.minimaxi.com":                    {},
	"api.siliconflow.cn":                  {},
	"api.groq.com":                        {},
	"api.mistral.ai":                      {},
	"api.together.xyz":                    {},
	"api.fireworks.ai":                    {},
	"api.perplexity.ai":                   {},
	"api.cohere.com":                      {},
}

var knownProviderPrefixes = map[string]struct{}{
	"google":      {},
	"github":      {},
	"aws":         {},
	"social":      {},
	"idc":         {},
	"microsoft":   {},
	"apple":       {},
	"anthropic":   {},
	"openai":      {},
	"chatgpt":     {},
	"xai":         {},
	"grok":        {},
	"cursor":      {},
	"kiro":        {},
	"gemini":      {},
	"antigravity": {},
	"oauth":       {},
	"sso":         {},
	"ssh":         {},
	"sftp":        {},
	"wsl":         {},
}

var twoLevelTLDs = map[string]struct{}{
	"co.uk":  {},
	"org.uk": {},
	"ac.uk":  {},
	"com.cn": {},
	"net.cn": {},
	"org.cn": {},
	"gov.cn": {},
	"edu.cn": {},
	"com.hk": {},
	"com.tw": {},
	"co.jp":  {},
	"ne.jp":  {},
	"or.jp":  {},
	"co.kr":  {},
	"com.au": {},
	"com.br": {},
	"com.sg": {},
}

// MaskAccount 按截图安全规则遮罩邮箱、账号名、组织名、显示名或用户 ID。
// 对个人/企业自定义邮箱域名一并打码（如 ssx@itssx.com -> s***@i***.com），仅保留大众公共邮箱后缀以便辨识渠道。
func MaskAccount(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.Index(s, " · "); idx > 0 {
		prefix := strings.TrimSpace(s[:idx])
		rest := strings.TrimSpace(s[idx+len(" · "):])
		if _, ok := knownProviderPrefixes[strings.ToLower(prefix)]; ok && rest != "" {
			return prefix + " · " + MaskAccount(rest)
		}
	}
	if at := strings.IndexByte(s, '@'); at > 0 && at < len(s)-1 && !strings.ContainsAny(s, " \t/\\") {
		local := maskIdentToken(s[:at])
		domain := strings.TrimSpace(s[at+1:])
		if _, pub := publicEmailDomains[strings.ToLower(domain)]; pub {
			return local + "@" + domain
		}
		return local + "@" + MaskDomain(domain)
	}
	return maskIdentToken(s)
}

func maskIdentToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.Contains(trimmed, "***") || trimmed == MaskPlaceholder {
		return trimmed
	}
	r := []rune(trimmed)
	n := len(r)
	switch {
	case n == 0:
		return ""
	case n == 1:
		return "***"
	case n <= 4:
		return string(r[:1]) + "***"
	case n <= 6:
		return string(r[:1]) + "***" + string(r[n-1:])
	default:
		return string(r[:2]) + "***" + string(r[n-2:])
	}
}

// MaskDomain 对自定义域名（保留顶级后缀如 .com / .com.cn）进行分段遮罩。
func MaskDomain(host string) string {
	h := strings.TrimSpace(strings.Trim(host, "[]"))
	if h == "" {
		return ""
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return MaskIP(addr.String())
	}
	if strings.EqualFold(h, "localhost") {
		return h
	}
	parts := strings.Split(h, ".")
	if len(parts) == 1 {
		return maskDomainLabel(parts[0])
	}
	keepTail := 1
	if len(parts) >= 3 {
		lastTwo := strings.ToLower(parts[len(parts)-2] + "." + parts[len(parts)-1])
		if _, ok := twoLevelTLDs[lastTwo]; ok {
			keepTail = 2
		}
	}
	maskCount := len(parts) - keepTail
	out := make([]string, len(parts))
	for i := 0; i < len(parts); i++ {
		if i < maskCount {
			out[i] = maskDomainLabel(parts[i])
		} else {
			out[i] = parts[i]
		}
	}
	return strings.Join(out, ".")
}

func maskDomainLabel(lbl string) string {
	if strings.Contains(lbl, "***") {
		return lbl
	}
	r := []rune(lbl)
	switch {
	case len(r) == 0:
		return ""
	case len(r) <= 5:
		return string(r[:1]) + "***"
	default:
		return string(r[:2]) + "***"
	}
}

// MaskSecret 对密钥或令牌进行脱敏展示；strict 为 true 时返回固定圆点绝不暴露前后缀与长度。
func MaskSecret(raw string, strict bool) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strict || len(s) <= 8 {
		return MaskPlaceholder
	}
	return s[:4] + "••••" + s[len(s)-4:]
}

// IsLoopbackHost 判断主机名或 IP 是否为本机回环地址。
func IsLoopbackHost(host string) bool {
	h := strings.TrimSpace(strings.Trim(host, "[]"))
	if strings.EqualFold(h, "localhost") {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		u := addr.Unmap()
		return u.IsLoopback() || u.IsUnspecified()
	}
	return false
}

// IsPublicOfficialHost 判断主机是否为公开官方 AI 平台或本机回环地址。
func IsPublicOfficialHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(strings.Trim(host, "[]")))
	if h == "" {
		return false
	}
	if IsLoopbackHost(h) {
		return true
	}
	_, ok := publicOfficialHosts[h]
	return ok
}

// MaskIP 遮罩非回环 IPv4 与 IPv6 地址（保留本机 127.0.0.1 / ::1 以便区分本地服务）。
func MaskIP(raw string) string {
	s := strings.TrimSpace(strings.Trim(raw, "[]"))
	if s == "" {
		return ""
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return s
	}
	u := addr.Unmap()
	if u.IsLoopback() || u.IsUnspecified() {
		return u.String()
	}
	if u.Is4() {
		b := u.As4()
		oct := strings.Split(net.IP(b[:]).String(), ".")
		if len(oct) == 4 {
			return oct[0] + "." + oct[1] + ".*.*"
		}
		return "*.*.*.*"
	}
	parts := strings.Split(u.String(), ":")
	var nonEmpty []string
	for _, p := range parts {
		if p != "" {
			nonEmpty = append(nonEmpty, p)
		}
		if len(nonEmpty) == 2 {
			break
		}
	}
	switch len(nonEmpty) {
	case 0:
		return "*:*:*"
	case 1:
		return nonEmpty[0] + ":*:*"
	default:
		return nonEmpty[0] + ":" + nonEmpty[1] + ":*:*"
	}
}

// IsPrivateEndpoint 判断 URL / 主机端点是否包含私人/企业自定义域名、非回环 IP、鉴权参数或用户凭据。
func IsPrivateEndpoint(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return true
		}
		if u.User != nil || u.RawQuery != "" {
			return true
		}
		if strings.Contains(strings.ToLower(u.Path), "/projects/") {
			return true
		}
		return !IsPublicOfficialHost(u.Hostname())
	}
	if host, _, err := net.SplitHostPort(s); err == nil && host != "" {
		return !IsPublicOfficialHost(host)
	}
	if addr, err := netip.ParseAddr(strings.Trim(s, "[]")); err == nil {
		return !IsLoopbackHost(addr.String())
	}
	if strings.Contains(s, ".") && !strings.ContainsAny(s, " \t") {
		host := s
		if slash := strings.IndexByte(host, '/'); slash > 0 {
			host = host[:slash]
		}
		return !IsPublicOfficialHost(host)
	}
	return false
}

// MaskEndpoint 在隐私保护模式下遮罩自定义中转 URL、非回环 IP:Port、URL 内嵌凭据、敏感 Query 参数及云项目 ID；
// 官方公开端点（如 https://api.openai.com/v1）与本机回环网关（http://127.0.0.1:18787）保持清晰可读。
func MaskEndpoint(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(s), "ssh://") || strings.HasPrefix(strings.ToLower(s), "sftp://") {
		return maskRemoteURI(s)
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Host == "" {
			return maskFallbackEndpointToken(s)
		}
		var b strings.Builder
		b.WriteString(u.Scheme)
		b.WriteString("://")
		if u.User != nil {
			if uname := u.User.Username(); uname != "" {
				b.WriteString(maskIdentToken(uname))
			} else {
				b.WriteString("***")
			}
			b.WriteByte('@')
		}
		host := u.Hostname()
		port := u.Port()
		maskedHost := host
		if !IsPublicOfficialHost(host) {
			if addr, aerr := netip.ParseAddr(host); aerr == nil {
				maskedHost = MaskIP(addr.String())
				if addr.Unmap().Is6() {
					maskedHost = "[" + maskedHost + "]"
				}
			} else {
				maskedHost = MaskDomain(host)
			}
		} else if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
			maskedHost = "[" + host + "]"
		}
		b.WriteString(maskedHost)
		if port != "" {
			b.WriteByte(':')
			b.WriteString(port)
		}
		if u.Path != "" {
			b.WriteString(maskEndpointPath(u.Path))
		}
		if u.RawQuery != "" {
			b.WriteByte('?')
			b.WriteString(maskQueryParams(u.RawQuery))
		}
		return b.String()
	}

	// user@host:port 或 host:port
	if at := strings.IndexByte(s, '@'); at > 0 && !strings.ContainsAny(s, " \t") {
		return MaskSSHEndpoint(s)
	}
	if host, port, err := net.SplitHostPort(s); err == nil && host != "" {
		if IsPublicOfficialHost(host) {
			return s
		}
		if addr, aerr := netip.ParseAddr(strings.Trim(host, "[]")); aerr == nil {
			mh := MaskIP(addr.String())
			if addr.Unmap().Is6() {
				return "[" + mh + "]:" + port
			}
			return mh + ":" + port
		}
		return MaskDomain(host) + ":" + port
	}
	if addr, err := netip.ParseAddr(strings.Trim(s, "[]")); err == nil {
		return MaskIP(addr.String())
	}
	if strings.Contains(s, ".") && !strings.ContainsAny(s, " \t") {
		slash := strings.IndexByte(s, '/')
		host := s
		rest := ""
		if slash > 0 {
			host = s[:slash]
			rest = maskEndpointPath(s[slash:])
		}
		if IsPublicOfficialHost(host) {
			return host + rest
		}
		return MaskDomain(host) + rest
	}
	return s
}

func maskEndpointPath(p string) string {
	if p == "" || p == "/" {
		return p
	}
	segs := strings.Split(p, "/")
	for i := 0; i < len(segs); i++ {
		seg := segs[i]
		if seg == "" {
			continue
		}
		low := strings.ToLower(seg)
		// GCP Vertex /projects/<project-id>/... 或本地网关 /proxy/ssh:...
		if i > 0 {
			prev := strings.ToLower(segs[i-1])
			if prev == "projects" || prev == "subscriptions" || prev == "tenants" || prev == "resourcegroups" {
				segs[i] = "***"
				continue
			}
			if prev == "proxy" {
				if decoded, err := url.PathUnescape(seg); err == nil && strings.HasPrefix(strings.ToLower(decoded), "ssh:") {
					segs[i] = "ssh:***"
					continue
				}
			}
		}
		// 路径内嵌长随机 Token（如 Webhook / MCP 路径密钥）
		if looksLikeSecretPathSegment(seg) || strings.HasPrefix(low, "sk-") || strings.HasPrefix(low, "ghp_") {
			segs[i] = "***"
		}
	}
	return strings.Join(segs, "/")
}

func looksLikeSecretPathSegment(seg string) bool {
	if len(seg) < 20 {
		return false
	}
	hasDigit := false
	hasAlpha := false
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		switch {
		case c >= '0' && c <= '9':
			hasDigit = true
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
			hasAlpha = true
		case c == '-' || c == '_' || c == '.':
		default:
			return false
		}
	}
	return hasDigit && hasAlpha
}

func maskQueryParams(rawQuery string) string {
	parts := strings.Split(rawQuery, "&")
	for i, part := range parts {
		if part == "" {
			continue
		}
		if eq := strings.IndexByte(part, '='); eq >= 0 {
			k := part[:eq]
			v := part[eq+1:]
			if v != "" {
				parts[i] = k + "=***"
			}
		}
	}
	return strings.Join(parts, "&")
}

func maskFallbackEndpointToken(s string) string {
	if idx := strings.Index(s, "://"); idx > 0 {
		return s[:idx+3] + "***"
	}
	return "***"
}

// MaskSSHEndpoint 遮罩 user@host、user@host:port 或主机地址。
func MaskSSHEndpoint(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	userPart := ""
	hostPort := s
	if at := strings.LastIndexByte(s, '@'); at > 0 {
		userPart = maskIdentToken(s[:at]) + "@"
		hostPort = s[at+1:]
	}
	if host, port, err := net.SplitHostPort(hostPort); err == nil && host != "" {
		if addr, aerr := netip.ParseAddr(strings.Trim(host, "[]")); aerr == nil {
			mh := MaskIP(addr.String())
			if addr.Unmap().Is6() {
				return userPart + "[" + mh + "]:" + port
			}
			return userPart + mh + ":" + port
		}
		return userPart + MaskDomain(host) + ":" + port
	}
	if addr, err := netip.ParseAddr(strings.Trim(hostPort, "[]")); err == nil {
		return userPart + MaskIP(addr.String())
	}
	return userPart + MaskDomain(hostPort)
}

// MaskEnvLabel 遮罩包含 SSH 远端主机/用户或自定义别名的环境展示标签（如 "SSH · root@203.0.113.9" -> "SSH · r***@203.0.*.*"）。
func MaskEnvLabel(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToUpper(s), "SSH · ") {
		rest := strings.TrimSpace(s[len("SSH · "):])
		if rest == "" {
			return s
		}
		return "SSH · " + MaskSSHEndpoint(rest)
	}
	if strings.HasPrefix(strings.ToLower(s), "ssh:") {
		rest := strings.TrimSpace(s[4:])
		if rest == "" {
			return s
		}
		return "ssh:" + MaskSSHEndpoint(rest)
	}
	return MaskFreeText(s)
}

var winPublicUserDirs = map[string]struct{}{
	"public":       {},
	"default":      {},
	"default user": {},
	"all users":    {},
	"***":          {},
}

// MaskPath 遮罩文件路径或远程 URI 中的操作系统用户名与远程主机凭据（支持多行路径、Windows/WSL/Unix/JSON 转义路径）。
func MaskPath(raw string) string {
	if raw == "" {
		return ""
	}
	if strings.ContainsRune(raw, '\n') {
		lines := strings.Split(raw, "\n")
		for i, ln := range lines {
			lines[i] = maskSinglePath(ln)
		}
		return strings.Join(lines, "\n")
	}
	return maskSinglePath(raw)
}

func maskRemoteURI(s string) string {
	idx := strings.Index(s, "://")
	if idx <= 0 {
		return s
	}
	scheme := s[:idx+3]
	rest := s[idx+3:]
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return scheme + MaskSSHEndpoint(rest)
	}
	return scheme + MaskSSHEndpoint(rest[:slash]) + maskUnixHomeSegments(rest[slash:])
}

func maskSinglePath(s string) string {
	if s == "" {
		return ""
	}
	low := strings.ToLower(strings.TrimSpace(s))
	if strings.HasPrefix(low, "ssh://") || strings.HasPrefix(low, "sftp://") {
		return maskRemoteURI(strings.TrimSpace(s))
	}

	out := s
	// 1. JSON 双反斜杠 Windows 路径 C:\\Users\\<user>\\... 或 \\\\wsl.localhost\\<distro>\\home\\<user>\\...
	if strings.Contains(out, `\\`) {
		out = maskDelimitedUserSegment(out, `\\Users\\`, `\\`, true)
		out = maskDelimitedUserSegment(out, `\\home\\`, `\\`, false)
	}
	// 2. 标准 Windows / WSL UNC 反斜杠路径 C:\Users\<user>\... 或 \\wsl.localhost\<distro>\home\<user>\...
	if strings.ContainsRune(out, '\\') {
		out = maskDelimitedUserSegment(out, `\Users\`, `\`, true)
		out = maskDelimitedUserSegment(out, `\home\`, `\`, false)
	}
	// 3. 正斜杠路径 C:/Users/<user>/..., /Users/<user>/..., /home/<user>/...
	if strings.ContainsRune(out, '/') {
		out = maskUnixHomeSegments(out)
	}
	return out
}

func maskUnixHomeSegments(s string) string {
	out := maskDelimitedUserSegment(s, "/Users/", "/", true)
	out = maskDelimitedUserSegment(out, "/home/", "/", false)
	return out
}

func maskDelimitedUserSegment(s, marker, sep string, skipWinPublic bool) string {
	lowS := strings.ToLower(s)
	lowMarker := strings.ToLower(marker)
	idx := strings.Index(lowS, lowMarker)
	if idx < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	pos := 0
	for idx >= 0 {
		segStart := pos + idx + len(marker)
		b.WriteString(s[pos:segStart])
		rem := s[segStart:]
		end := strings.Index(rem, sep)
		var user string
		if end < 0 {
			// 兼容行尾引号或空白截断
			end = strings.IndexAny(rem, "\"' \t\r\n,;)")
		}
		if end < 0 {
			user = rem
			pos = len(s)
		} else {
			user = rem[:end]
			pos = segStart + end
		}
		lowUser := strings.ToLower(strings.TrimSpace(user))
		if user == "" || (skipWinPublic && isPublicUserDir(lowUser)) || lowUser == "***" {
			b.WriteString(user)
		} else {
			b.WriteString("***")
		}
		if pos >= len(s) {
			break
		}
		idx = strings.Index(strings.ToLower(s[pos:]), lowMarker)
	}
	if pos < len(s) {
		b.WriteString(s[pos:])
	}
	return b.String()
}

func isPublicUserDir(low string) bool {
	_, ok := winPublicUserDirs[low]
	return ok
}

// IsSensitiveKeyName 判断配置键名或环境变量名是否承载密钥/令牌/口令。
func IsSensitiveKeyName(key string) bool {
	u := normalizeConfigKeyName(key)
	if u == "" {
		return false
	}
	switch u {
	case "SSH_AUTH_SOCK", "PATHEXT", "PROCESSOR_IDENTIFIER", "INPUT_TOKENS", "OUTPUT_TOKENS",
		"MAX_TOKENS", "MAX_OUTPUT_TOKENS", "CACHE_READ_TOKENS", "CACHE_WRITE_TOKENS", "REASONING_TOKENS",
		"TOKEN_TYPE":
		return false
	}
	for _, kw := range []string{
		"API_KEY", "APIKEY", "API-KEY",
		"AUTH_TOKEN", "AUTHTOKEN", "AUTH-TOKEN",
		"OAUTH_TOKEN", "OAUTHTOKEN", "OAUTH-TOKEN",
		"ACCESS_TOKEN", "ACCESSTOKEN", "REFRESH_TOKEN", "REFRESHTOKEN", "ID_TOKEN", "IDTOKEN",
		"BEARER", "SECRET", "PASSWORD", "PASSWD", "CREDENTIAL", "PRIVATE_KEY", "PRIVATEKEY",
		"COOKIE", "ACCESS_KEY", "SESSION_TOKEN", "SESSION_KEY", "SIGNING_KEY", "ENCRYPTION_KEY",
		"CLIENT_SECRET", "WEBHOOK_SECRET", "TOTP_SECRET",
		"AUTHORIZATION", "X-API-KEY", "MCP_SERVER_AUTH_TOKEN", "UPLOAD_TOKEN",
	} {
		if strings.Contains(u, kw) {
			return true
		}
	}
	if strings.HasSuffix(u, "_TOKEN") || strings.HasSuffix(u, "_KEY") || strings.HasSuffix(u, "_PWD") || strings.HasSuffix(u, "_AUTH") {
		if strings.HasSuffix(u, "PUBLIC_KEY") || strings.HasSuffix(u, "SORT_KEY") || strings.HasSuffix(u, "HOT_KEY") || strings.HasSuffix(u, "SHORTCUT_KEY") {
			return false
		}
		return true
	}
	return u == "TOKEN" || u == "KEY" || u == "AUTH" || u == "ACCESS" || u == "REFRESH"
}

// IsIdentityKeyName 判断配置键名是否承载账号邮箱、组织名或个人身份标识。
func IsIdentityKeyName(key string) bool {
	u := strings.ToLower(normalizeConfigKeyName(key))
	if u == "" {
		return false
	}
	switch u {
	case "email", "emailaddress", "email_address", "user_email", "id_token_email",
		"account", "accountid", "account_id", "accountuuid", "account_uuid",
		"organizationuuid", "organization_uuid", "organizationname", "organization_name",
		"organization_id", "organizationid", "org_name", "org_id", "orgid",
		"tenant_id", "tenantid", "team_id", "teamid",
		"userid", "user_id", "username", "user_name", "user", "login",
		"github_user", "github_login", "copilot_user",
		"first_name", "firstname", "last_name", "lastname",
		"profilearn", "profile_arn", "displayname", "display_name", "smtp_account":
		return true
	}
	return strings.HasSuffix(u, "_email") ||
		strings.HasSuffix(u, "_account") ||
		strings.HasSuffix(u, "emailaddress") ||
		strings.HasSuffix(u, "_login") ||
		strings.HasSuffix(u, "_user") ||
		strings.HasSuffix(u, "_username")
}

// IsEndpointKeyName 判断配置键名或环境变量名是否承载自定义端点/代理 URL。
func IsEndpointKeyName(key string) bool {
	u := strings.ToLower(normalizeConfigKeyName(key))
	if u == "" {
		return false
	}
	for _, kw := range []string{"base_url", "baseurl", "api_base", "endpoint", "proxy", "webhook", "webdav", "feed_url", "oidc_issuer"} {
		if strings.Contains(u, kw) {
			return true
		}
	}
	return u == "url" || u == "host" || u == "issuer" || strings.HasSuffix(u, "_url") || strings.HasSuffix(u, "_uri")
}

func normalizeConfigKeyName(key string) string {
	k := strings.TrimSpace(key)
	k = strings.Trim(k, `"'`)
	// 对 TOML 嵌套键（如 mcp_servers."my-srv".api_key）提取最末段键名
	if idx := lastUnquotedDot(k); idx >= 0 && idx+1 < len(k) {
		k = strings.TrimSpace(k[idx+1:])
		k = strings.Trim(k, `"'`)
	}
	return strings.ToUpper(k)
}

func lastUnquotedDot(s string) int {
	inSingle := false
	inDouble := false
	last := -1
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if inDouble {
				i++
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '.':
			if !inSingle && !inDouble {
				last = i
			}
		}
	}
	return last
}

var (
	redactOnce         sync.Once
	reURLInText        *regexp.Regexp
	reEmailInText      *regexp.Regexp
	reKnownSecretTok   *regexp.Regexp
	reBearerTok        *regexp.Regexp
	reIPv4InText       *regexp.Regexp
	reJSONKV           *regexp.Regexp
	reInlineKVInText   *regexp.Regexp
	rePSEnvCall        *regexp.Regexp
	reSetxCmd          *regexp.Regexp
	reHeaderInText     *regexp.Regexp
	reDomainInFreeText *regexp.Regexp
)

func initRedactRegexes() {
	redactOnce.Do(func() {
		reURLInText = regexp.MustCompile(`(?i)\b(?:https?|socks5h?|wss?|ssh|sftp)://[^\s"'<>` + "`" + `\)]+`)
		reEmailInText = regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`)
		reKnownSecretTok = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_\-]{10,}|AIza[0-9A-Za-z_\-]{16,}|gh[pousr]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{20,}|xox[baprs]-[A-Za-z0-9\-]{10,}|adk_[A-Za-z0-9_\-]{10,}|eyJ[A-Za-z0-9_\-]{12,}\.[A-Za-z0-9_\-]{12,}\.[A-Za-z0-9_\-]{8,})\b`)
		reBearerTok = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+([A-Za-z0-9._~+/=\-]{8,})`)
		reIPv4InText = regexp.MustCompile(`\b(?:25[0-5]|2[0-4]\d|1?\d?\d)(?:\.(?:25[0-5]|2[0-4]\d|1?\d?\d)){3}\b`)
		reJSONKV = regexp.MustCompile(`("([^"\\]+)"\s*:\s*)"((?:[^"\\]|\\.)*)"`)
		reInlineKVInText = regexp.MustCompile(`(?i)(\$env:|\b)([A-Za-z][A-Za-z0-9_.\-]{1,63})(\s*=\s*)('(?:''|[^'\r\n])*'|"(?:\\.|[^"\r\n])*"|[^\s"'` + "`" + `,;\)\]\}]+)`)
		rePSEnvCall = regexp.MustCompile(`(?i)(SetEnvironmentVariable\s*\(\s*["']([^"']+)["']\s*,\s*)(["'])((?:''|\\.|[^"'\r\n])*)(["'])`)
		reSetxCmd = regexp.MustCompile(`(?i)(\bsetx\s+)([A-Za-z_][A-Za-z0-9_]*)(\s+)("(?:\\.|[^"\r\n])*"|'(?:''|[^'\r\n])*'|[^\s\r\n]+)`)
		reHeaderInText = regexp.MustCompile(`(?i)\b(Authorization|X-Api-Key|Api-Key|X-Auth-Token|Cookie|Proxy-Authorization)(\s*:\s*)(?:(Bearer|Basic)\s+)?([A-Za-z0-9._~+/=\-]{8,})`)
		reDomainInFreeText = regexp.MustCompile(`\b(?:[A-Za-z0-9](?:[A-Za-z0-9\-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z]{2,12}(?::\d{1,5})?\b`)
	})
}

func containsASCIICaseInsensitive(haystack, needleLower string) bool {
	nLen := len(needleLower)
	if nLen == 0 || len(haystack) < nLen {
		return false
	}
	first := needleLower[0]
	firstUpper := first
	if first >= 'a' && first <= 'z' {
		firstUpper = first - ('a' - 'A')
	}
	limit := len(haystack) - nLen
	for i := 0; i <= limit; i++ {
		c := haystack[i]
		if c != first && c != firstUpper {
			continue
		}
		matched := true
		for j := 1; j < nLen; j++ {
			hc := haystack[i+j]
			if hc >= 'A' && hc <= 'Z' {
				hc += 'a' - 'A'
			}
			if hc != needleLower[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

// MaskIPsInText 遮罩任意自由文本中的非回环 IPv4（及 URL 内嵌 IP）。
func MaskIPsInText(raw string) string {
	if raw == "" || (!strings.ContainsRune(raw, '.') && !strings.ContainsRune(raw, ':')) {
		return raw
	}
	initRedactRegexes()
	out := raw
	if strings.Contains(out, "://") {
		out = reURLInText.ReplaceAllStringFunc(out, MaskEndpoint)
	}
	if strings.ContainsRune(out, '.') {
		out = reIPv4InText.ReplaceAllStringFunc(out, func(m string) string {
			if addr, err := netip.ParseAddr(m); err == nil {
				return MaskIP(addr.String())
			}
			return m
		})
	}
	return out
}

// MaskFreeText 遮罩备注、方案名、错误提示或日志摘要中的密钥、URL、邮箱、IP、用户名路径、环境变量赋值与自定义域名。
// 对不含任何敏感特征的普通文案（如“主力配置”“官方默认”）走零正则 O(N) 快路径直接原样返回，
// 同时确保纯字母数字的 Bearer/Basic/AIza 凭据与常见头/赋值写法绝不被快路径误跳过。
func MaskFreeText(raw string) string {
	if raw == "" {
		return ""
	}
	hasDot := false
	hasAt := false
	hasSlash := false
	hasBackslash := false
	hasDash := false
	hasUnder := false
	hasColon := false
	hasEqual := false
	hasSpace := false
	hasA := false
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '.':
			hasDot = true
		case '@':
			hasAt = true
		case '/':
			hasSlash = true
		case '\\':
			hasBackslash = true
		case '-':
			hasDash = true
		case '_':
			hasUnder = true
		case ':':
			hasColon = true
		case '=':
			hasEqual = true
		case ' ', '\t', '\n', '\r':
			hasSpace = true
		case 'A':
			hasA = true
		}
	}
	hasAIza := hasA && strings.Contains(raw, "AIza")
	hasAuthScheme := hasSpace && (containsASCIICaseInsensitive(raw, "bearer") || containsASCIICaseInsensitive(raw, "basic"))
	hasSetx := hasSpace && containsASCIICaseInsensitive(raw, "setx ")
	if !hasDot && !hasAt && !hasSlash && !hasBackslash && !hasDash && !hasUnder && !hasColon && !hasEqual && !hasAIza && !hasAuthScheme && !hasSetx {
		return raw
	}

	initRedactRegexes()
	out := raw
	if hasSlash || hasBackslash {
		out = MaskPath(out)
	}
	if hasColon && strings.Contains(out, "://") {
		out = reURLInText.ReplaceAllStringFunc(out, MaskEndpoint)
	}
	if hasEqual {
		out = redactInlineKVAssignments(out)
	}
	if hasSetx {
		out = redactSetxAssignments(out)
	}
	if hasColon && containsASCIICaseInsensitive(out, "setenvironmentvariable") {
		out = redactPSEnvCalls(out)
	}
	if hasColon {
		out = reHeaderInText.ReplaceAllStringFunc(out, func(m string) string {
			sub := reHeaderInText.FindStringSubmatch(m)
			if len(sub) != 5 {
				return m
			}
			if sub[3] != "" {
				return sub[1] + sub[2] + sub[3] + " " + MaskPlaceholder
			}
			return sub[1] + sub[2] + MaskPlaceholder
		})
	}
	if hasDash || hasUnder || hasDot || hasAIza {
		out = reKnownSecretTok.ReplaceAllString(out, MaskPlaceholder)
	}
	if hasAuthScheme || (hasSpace && (containsASCIICaseInsensitive(out, "bearer") || containsASCIICaseInsensitive(out, "basic"))) {
		out = reBearerTok.ReplaceAllString(out, "$1 "+MaskPlaceholder)
	}
	if hasAt {
		out = reEmailInText.ReplaceAllStringFunc(out, MaskAccount)
	}
	if hasDot {
		out = reIPv4InText.ReplaceAllStringFunc(out, func(m string) string {
			if addr, err := netip.ParseAddr(m); err == nil {
				return MaskIP(addr.String())
			}
			return m
		})
		// 遮罩独立出现或嵌入括号/短语中的自定义私有域名（如 "relay.itssx.com" / "Private (relay.itssx.com)"）
		out = maskStandaloneDomainsInLabel(out)
	}
	return out
}

func redactInlineKVAssignments(s string) string {
	return reInlineKVInText.ReplaceAllStringFunc(s, func(m string) string {
		sub := reInlineKVInText.FindStringSubmatch(m)
		if len(sub) != 5 {
			return m
		}
		prefix, key, eq, rawVal := sub[1], sub[2], sub[3], sub[4]
		if strings.HasPrefix(rawVal, "[") || strings.HasPrefix(rawVal, "{") {
			return m
		}
		if !IsSensitiveKeyName(key) && !IsIdentityKeyName(key) && !IsEndpointKeyName(key) {
			return m
		}
		q := ""
		inner := rawVal
		if len(rawVal) >= 2 && ((rawVal[0] == '\'' && rawVal[len(rawVal)-1] == '\'') || (rawVal[0] == '"' && rawVal[len(rawVal)-1] == '"')) {
			q = rawVal[:1]
			inner = rawVal[1 : len(rawVal)-1]
		}
		if strings.TrimSpace(inner) == "" || strings.TrimSpace(inner) == MaskPlaceholder {
			return m
		}
		switch {
		case IsSensitiveKeyName(key):
			return prefix + key + eq + q + MaskPlaceholder + q
		case IsIdentityKeyName(key):
			return prefix + key + eq + q + MaskAccount(inner) + q
		case IsEndpointKeyName(key):
			return prefix + key + eq + q + MaskEndpoint(inner) + q
		default:
			return m
		}
	})
}

func redactPSEnvCalls(s string) string {
	return rePSEnvCall.ReplaceAllStringFunc(s, func(m string) string {
		sub := rePSEnvCall.FindStringSubmatch(m)
		if len(sub) != 6 {
			return m
		}
		prefix, key, q1, val, q2 := sub[1], sub[2], sub[3], sub[4], sub[5]
		if strings.TrimSpace(val) == "" {
			return m
		}
		switch {
		case IsSensitiveKeyName(key):
			return prefix + q1 + MaskPlaceholder + q2
		case IsIdentityKeyName(key):
			return prefix + q1 + MaskAccount(val) + q2
		case IsEndpointKeyName(key):
			return prefix + q1 + MaskEndpoint(val) + q2
		default:
			return m
		}
	})
}

func redactSetxAssignments(s string) string {
	return reSetxCmd.ReplaceAllStringFunc(s, func(m string) string {
		sub := reSetxCmd.FindStringSubmatch(m)
		if len(sub) != 5 {
			return m
		}
		prefix, key, sp, rawVal := sub[1], sub[2], sub[3], sub[4]
		if !IsSensitiveKeyName(key) && !IsIdentityKeyName(key) && !IsEndpointKeyName(key) {
			return m
		}
		q := ""
		inner := rawVal
		if len(rawVal) >= 2 && ((rawVal[0] == '"' && rawVal[len(rawVal)-1] == '"') || (rawVal[0] == '\'' && rawVal[len(rawVal)-1] == '\'')) {
			q = rawVal[:1]
			inner = rawVal[1 : len(rawVal)-1]
		}
		if strings.TrimSpace(inner) == "" {
			return m
		}
		switch {
		case IsSensitiveKeyName(key):
			return prefix + key + sp + q + MaskPlaceholder + q
		case IsIdentityKeyName(key):
			return prefix + key + sp + q + MaskAccount(inner) + q
		case IsEndpointKeyName(key):
			return prefix + key + sp + q + MaskEndpoint(inner) + q
		default:
			return m
		}
	})
}

var commonPrivateDomainTLDs = map[string]struct{}{
	"com": {}, "net": {}, "org": {}, "io": {}, "dev": {}, "ai": {}, "app": {}, "cn": {}, "co": {},
	"me": {}, "xyz": {}, "cloud": {}, "top": {}, "cc": {}, "tv": {}, "gg": {}, "sh": {}, "uk": {},
	"jp": {}, "kr": {}, "de": {}, "fr": {}, "au": {}, "ca": {}, "sg": {}, "hk": {}, "tw": {},
	"ru": {}, "in": {}, "br": {}, "eu": {}, "us": {}, "nl": {}, "se": {}, "no": {}, "fi": {},
	"ch": {}, "at": {}, "pl": {}, "it": {}, "es": {}, "pt": {}, "be": {}, "cz": {}, "nz": {},
	"internal": {}, "local": {}, "corp": {}, "lan": {}, "home": {}, "arpa": {}, "intranet": {},
	"site": {}, "online": {}, "tech": {}, "pro": {}, "vip": {}, "icu": {}, "fun": {}, "run": {},
	"work": {}, "club": {}, "info": {}, "biz": {}, "edu": {}, "gov": {}, "mil": {}, "store": {},
	"shop": {}, "live": {}, "one": {}, "link": {}, "space": {}, "zone": {}, "host": {}, "services": {},
	"systems": {}, "network": {}, "digital": {}, "solutions": {}, "agency": {}, "studio": {}, "team": {},
	"group": {}, "world": {}, "today": {}, "plus": {}, "chat": {}, "bot": {}, "codes": {}, "page": {},
	"to": {}, "ly": {}, "im": {},
}

func maskStandaloneDomainsInLabel(s string) string {
	// 1. 先处理整段或 " · " 分隔的纯域名/host:port 标签
	parts := strings.Split(s, " · ")
	changed := false
	for i, part := range parts {
		tr := strings.TrimSpace(part)
		if looksLikeDomainOrHostPort(tr) && !IsPublicOfficialHost(stripPortIfAny(tr)) {
			parts[i] = MaskEndpoint(tr)
			changed = true
		}
	}
	out := s
	if changed {
		out = strings.Join(parts, " · ")
	}
	// 2. 再处理内嵌于括号、标点或短语中的私有域名（避开已处理的 URL、邮箱与文件路径）
	if !strings.ContainsRune(out, '.') {
		return out
	}
	idxs := reDomainInFreeText.FindAllStringIndex(out, -1)
	if len(idxs) == 0 {
		return out
	}
	var b strings.Builder
	pos := 0
	replaced := false
	for _, span := range idxs {
		st, ed := span[0], span[1]
		if st > 0 {
			prev := out[st-1]
			// 紧跟 @ / \ 或 *（已打码）时不重复改写，避免破坏邮箱、路径或已脱敏域名
			if prev == '@' || prev == '/' || prev == '\\' || prev == '*' {
				continue
			}
		}
		if ed < len(out) {
			next := out[ed]
			if next == '@' || next == '/' || next == '\\' {
				continue
			}
		}
		cand := out[st:ed]
		if strings.Contains(cand, "***") {
			continue
		}
		if !looksLikeEmbeddedDomain(cand) || IsPublicOfficialHost(stripPortIfAny(cand)) {
			continue
		}
		if !replaced {
			b.Grow(len(out))
			replaced = true
		}
		b.WriteString(out[pos:st])
		b.WriteString(MaskEndpoint(cand))
		pos = ed
	}
	if !replaced {
		return out
	}
	b.WriteString(out[pos:])
	return b.String()
}

func looksLikeEmbeddedDomain(s string) bool {
	if !looksLikeDomainOrHostPort(s) {
		return false
	}
	host := stripPortIfAny(s)
	segs := strings.Split(host, ".")
	if len(segs) < 2 {
		return false
	}
	tld := strings.ToLower(segs[len(segs)-1])
	_, knownTLD := commonPrivateDomainTLDs[tld]
	return knownTLD
}

func stripPortIfAny(s string) string {
	if h, _, err := net.SplitHostPort(s); err == nil && h != "" {
		return h
	}
	return s
}

func looksLikeDomainOrHostPort(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t/\\@") || !strings.ContainsRune(s, '.') {
		return false
	}
	host := stripPortIfAny(s)
	// 排除版本号如 v2.1.163 或 1.20.5 或常见源码/配置文件名
	low := strings.ToLower(host)
	for _, ext := range []string{
		".json", ".jsonc", ".toml", ".yaml", ".yml", ".env", ".md", ".txt", ".db", ".sqlite", ".sqlite3",
		".exe", ".cmd", ".ps1", ".sh", ".bat", ".zip", ".tar", ".gz", ".7z", ".log", ".bak", ".tmp",
		".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".py", ".rs", ".rb", ".java", ".kt", ".cs",
		".c", ".h", ".cpp", ".hpp", ".css", ".scss", ".html", ".htm", ".xml", ".svg", ".png", ".jpg", ".jpeg", ".webp",
		".dll", ".so", ".dylib", ".cfg", ".ini", ".conf", ".lock", ".sum", ".mod", ".sql", ".csv", ".tsv", ".pdf",
		".msi", ".dmg", ".pkg", ".deb", ".rpm", ".pid", ".sock", ".pem", ".key", ".crt", ".pub", ".diff", ".patch",
	} {
		if strings.HasSuffix(low, ext) {
			return false
		}
	}
	segs := strings.Split(host, ".")
	if len(segs) < 2 {
		return false
	}
	tld := segs[len(segs)-1]
	if len(tld) < 2 || len(tld) > 12 {
		return false
	}
	for i := 0; i < len(tld); i++ {
		c := tld[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	for _, seg := range segs {
		if seg == "" {
			return false
		}
		for i := 0; i < len(seg); i++ {
			c := seg[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '*') {
				return false
			}
		}
	}
	return true
}

type keyValueKind uint8

const (
	kvKindOther keyValueKind = iota
	kvKindSecret
	kvKindIdentity
	kvKindEndpoint
)

func classifyConfigKey(key string) keyValueKind {
	switch {
	case IsSensitiveKeyName(key):
		return kvKindSecret
	case IsIdentityKeyName(key):
		return kvKindIdentity
	case IsEndpointKeyName(key):
		return kvKindEndpoint
	default:
		return kvKindOther
	}
}

func maskValueByKind(kind keyValueKind, val string, preserveEmpty bool) string {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		if preserveEmpty {
			return val
		}
		return ""
	}
	if trimmed == MaskPlaceholder {
		return val
	}
	switch kind {
	case kvKindSecret:
		return MaskPlaceholder
	case kvKindIdentity:
		return MaskAccount(trimmed)
	case kvKindEndpoint:
		return MaskEndpoint(trimmed)
	default:
		return MaskFreeText(val)
	}
}

// RedactConfigText 对原始配置文件（JSON/JSONC/TOML/YAML/.env/PowerShell）、Diff 文本或命令行片段执行结构感知隐私打码，
// 保留完整语法高亮结构、缩进、行号与非敏感配置（如 model / permissions / wire_api），仅替换密钥、账号、自定义端点与系统用户名路径。
func RedactConfigText(raw string) string {
	if raw == "" {
		return ""
	}
	initRedactRegexes()

	out := raw
	if begin := strings.Index(out, "-----BEGIN "); begin >= 0 && strings.Contains(out, "PRIVATE KEY-----") {
		out = redactPEMBlocks(out)
	}

	// 1. JSON / JSONC 键值对精准脱敏
	out = reJSONKV.ReplaceAllStringFunc(out, func(m string) string {
		sub := reJSONKV.FindStringSubmatch(m)
		if len(sub) != 4 {
			return m
		}
		prefix, key, val := sub[1], sub[2], sub[3]
		if strings.TrimSpace(val) == "" {
			return m
		}
		switch classifyConfigKey(key) {
		case kvKindSecret:
			return prefix + `"` + MaskPlaceholder + `"`
		case kvKindIdentity:
			return prefix + `"` + escapeJSONString(MaskAccount(val)) + `"`
		case kvKindEndpoint:
			return prefix + `"` + escapeJSONString(MaskEndpoint(val)) + `"`
		default:
			return prefix + `"` + escapeJSONString(MaskFreeText(val)) + `"`
		}
	})

	// 2. JSON / TOML 字符串数组中拆分的命令行参数与对应密钥（如 ["--api-key", "secret"]、["-H", "Authorization: Bearer ..."]）
	if strings.ContainsRune(out, '[') {
		out = redactStructuredStringArrays(out)
	}

	// 3. 逐行结构感知脱敏：支持统一 Diff (+/- 前缀)、PowerShell $env:VAR = '...'、TOML 引号键/内联表/多行字符串、YAML/.env、引号内 # 号
	out = redactConfigLines(out)

	// 4. 命令行参数（如 --api-key xxx / -H "X-API-Key: xxx" / setx / SetEnvironmentVariable）与残余自由文本扫尾
	out = redactCLIArgSecrets(out)
	out = MaskFreeText(out)
	return out
}

// RedactDiffPair 对旧/新两份原始配置文本生成脱敏后的 Diff 文本对。
// 当某一行仅修改了密钥/令牌/私有端点等被脱敏值（导致新旧两版脱敏后完全一致）时，
// 在脱敏占位符旁追加语言无关的 (-) / (+) 变化标记，防止 Diff 视图误报“无变更”，同时绝不暴露任何明文字符。
func RedactDiffPair(oldRaw, newRaw string) (redOld, redNew string, maskedOnlyChange bool) {
	redOld = RedactConfigText(oldRaw)
	if oldRaw == newRaw {
		return redOld, redOld, false
	}
	redNew = RedactConfigText(newRaw)
	maskedOnlyChange = redOld == redNew
	if redOld == oldRaw || redNew == newRaw {
		return redOld, redNew, maskedOnlyChange
	}
	oldLines, newLines := strings.Split(oldRaw, "\n"), strings.Split(newRaw, "\n")
	left, right := strings.Split(redOld, "\n"), strings.Split(redNew, "\n")
	if len(oldLines) != len(left) || len(newLines) != len(right) {
		// PEM 等跨行块可能压缩行数，不用原文偏移定位字段。
		if maskedOnlyChange {
			return redOld + " (-)", redNew + " (+)", true
		}
		return redOld, redNew, maskedOnlyChange
	}

	// 同一脱敏行可能出现多次。先消去原文完全相同的行，再按脱敏文本配对剩余行。
	// 插入、删除和其他可见改动不会导致后面的密钥错位。
	start := 0
	for start < len(left) && start < len(right) && oldLines[start] == newLines[start] {
		start++
	}
	a, b := len(left), len(right)
	for a > start && b > start && oldLines[a-1] == newLines[b-1] {
		a--
		b--
	}
	unchanged := make(map[string]int)
	for i := start; i < a; i++ {
		if oldLines[i] != left[i] {
			unchanged[oldLines[i]]++
		}
	}
	type candidates struct {
		indices []int
		matched int
	}
	rows := make(map[string]*candidates)
	for j := start; j < b; j++ {
		if newLines[j] == right[j] {
			continue
		}
		if unchanged[newLines[j]] > 0 {
			unchanged[newLines[j]]--
			continue
		}
		group := rows[right[j]]
		if group == nil {
			group = &candidates{}
			rows[right[j]] = group
		}
		group.indices = append(group.indices, j)
	}
	changed := false
	for i := start; i < a; i++ {
		group := rows[left[i]]
		if group == nil || group.matched == len(group.indices) || unchanged[oldLines[i]] == 0 {
			continue
		}
		unchanged[oldLines[i]]--
		j := group.indices[group.matched]
		group.matched++
		left[i], right[j] = markChangedValues(oldLines[i], newLines[j], left[i])
		changed = true
	}
	if !changed {
		if maskedOnlyChange {
			// 只发生了相同掩码行的顺序变更。
			left[start] = markDiffLine(left[start], "(-)")
			right[start] = markDiffLine(right[start], "(+)")
		} else {
			return redOld, redNew, maskedOnlyChange
		}
	}
	return strings.Join(left, "\n"), strings.Join(right, "\n"), maskedOnlyChange
}

func markDiffLine(line, mark string) string {
	core := strings.TrimSuffix(line, "\r")
	return core + " " + mark + line[len(core):]
}

type quotedValue struct{ start, end int }

func quotedValues(line string) []quotedValue {
	var values []quotedValue
	for i := 0; i < len(line); i++ {
		if line[i] != '"' && line[i] != '\'' {
			continue
		}
		end := findClosingQuote(line[i:], line[i], false)
		if end < 1 {
			return nil
		}
		values = append(values, quotedValue{i + 1, i + end})
		i += end
	}
	return values
}

// 只在能对应到变更值的引号内标注。其他格式只标整行，不能把标记放到第一个密钥上。
func markChangedValues(before, after, display string) (string, string) {
	a, b, masked := quotedValues(before), quotedValues(after), quotedValues(display)
	var oldLine, newLine strings.Builder
	pos := 0
	if len(a) == len(b) && len(a) == len(masked) {
		for i, m := range masked {
			token := display[m.start:m.end]
			if !strings.Contains(token, MaskPlaceholder) && !strings.Contains(token, "***") {
				continue
			}
			if before[a[i].start:a[i].end] == after[b[i].start:b[i].end] {
				continue
			}
			oldLine.WriteString(display[pos:m.end])
			newLine.WriteString(display[pos:m.end])
			oldLine.WriteString(" (-)")
			newLine.WriteString(" (+)")
			pos = m.end
		}
	}
	if pos == 0 {
		return markDiffLine(display, "(-)"), markDiffLine(display, "(+)")
	}
	oldLine.WriteString(display[pos:])
	newLine.WriteString(display[pos:])
	return oldLine.String(), newLine.String()
}

func redactConfigLines(s string) string {
	lines := strings.Split(s, "\n")
	var (
		inMulti    bool
		multiDelim string // `"""` or `'''`
		multiKind  keyValueKind
	)
	for i, rawLine := range lines {
		hasCR := strings.HasSuffix(rawLine, "\r")
		line := strings.TrimSuffix(rawLine, "\r")

		// 保留 Diff 头部与区块标识（仅做路径/自由文本脱敏）
		if strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "@@ ") {
			line = MaskFreeText(line)
			if hasCR {
				line += "\r"
			}
			lines[i] = line
			continue
		}

		diffPrefix, body := splitDiffLinePrefix(line)

		// 正在 TOML 多行字符串块内部
		if inMulti {
			if closeIdx := strings.Index(body, multiDelim); closeIdx >= 0 {
				before := body[:closeIdx]
				after := body[closeIdx+len(multiDelim):]
				if strings.TrimSpace(before) != "" {
					before = maskMultilineSegment(multiKind, before)
				}
				if strings.TrimSpace(after) != "" {
					after = MaskFreeText(after)
				}
				line = diffPrefix + before + multiDelim + after
				inMulti = false
				multiDelim = ""
				multiKind = kvKindOther
			} else {
				if strings.TrimSpace(body) != "" {
					body = maskMultilineSegment(multiKind, body)
				}
				line = diffPrefix + body
			}
			if hasCR {
				line += "\r"
			}
			lines[i] = line
			continue
		}

		// 若该行已由 JSON KV 处理（形如 `"key": "..."` 结尾带 `,` 或空白），不破坏 JSON 语法，但检查非引号内联表或其余行
		redactedBody, openedDelim, openedKind := redactSingleConfigLine(body)
		if openedDelim != "" {
			inMulti = true
			multiDelim = openedDelim
			multiKind = openedKind
		}
		line = diffPrefix + redactedBody
		if hasCR {
			line += "\r"
		}
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}

func splitDiffLinePrefix(line string) (string, string) {
	if len(line) == 0 {
		return "", line
	}
	switch line[0] {
	case '+':
		return "+", line[1:]
	case '-':
		// 区分 YAML 列表项（如 "- api_key: foo"）与 Diff 删除行：保留 "- " 或 "-" 前缀均不影响后续键值解析
		return "-", line[1:]
	default:
		return "", line
	}
}

func maskMultilineSegment(kind keyValueKind, seg string) string {
	// 保留前导缩进，仅遮蔽有效内容，保持行号与视觉对齐
	leadLen := 0
	for leadLen < len(seg) && (seg[leadLen] == ' ' || seg[leadLen] == '\t') {
		leadLen++
	}
	lead := seg[:leadLen]
	rest := seg[leadLen:]
	if rest == "" {
		return seg
	}
	switch kind {
	case kvKindSecret:
		return lead + MaskPlaceholder
	case kvKindIdentity:
		return lead + MaskAccount(rest)
	case kvKindEndpoint:
		return lead + MaskEndpoint(rest)
	default:
		return lead + MaskFreeText(rest)
	}
}

func redactSingleConfigLine(body string) (out string, openMultiDelim string, openMultiKind keyValueKind) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
		return body, "", kvKindOther
	}
	// PowerShell [Environment]::SetEnvironmentVariable / setx 行优先处理
	if containsASCIICaseInsensitive(body, "setenvironmentvariable") {
		body = redactPSEnvCalls(body)
	}
	if containsASCIICaseInsensitive(body, "setx ") {
		body = redactSetxAssignments(body)
	}

	// 解析前导缩进与可选前缀（export / set / $env:）
	idx := 0
	for idx < len(body) && (body[idx] == ' ' || body[idx] == '\t') {
		idx++
	}
	// 跳过可选 export / set / $env: 前缀
	rest := body[idx:]
	prefixEnd := idx
	if len(rest) >= 7 && strings.EqualFold(rest[:7], "export ") {
		prefixEnd += 7
	} else if len(rest) >= 4 && strings.EqualFold(rest[:4], "set ") {
		prefixEnd += 4
	}
	for prefixEnd < len(body) && (body[prefixEnd] == ' ' || body[prefixEnd] == '\t') {
		prefixEnd++
	}
	isPSEnv := false
	if len(body)-prefixEnd >= 5 && strings.EqualFold(body[prefixEnd:prefixEnd+5], "$env:") {
		prefixEnd += 5
		isPSEnv = true
	}

	// 解析键名（支持普通键、TOML 带引号键及嵌套点分键如 mcp_servers."srv".api_key）
	keyRaw, keyEnd, sepChar, sepEnd, ok := parseConfigLineKey(body, prefixEnd)
	if !ok {
		// 即使整行不是简单 KV，也检查行内 TOML 内联表 `{ k = "v" }`
		if strings.ContainsRune(body, '{') && strings.ContainsRune(body, '=') {
			return redactInlineTablesInLine(body), "", kvKindOther
		}
		return body, "", kvKindOther
	}
	// PowerShell 只认 `=`；JSON 行（带引号键 + `:` + 引号值）已由步骤 1 精准处理，避免对 JSON 字符串重复改写破坏转义
	if isPSEnv && sepChar != '=' {
		return body, "", kvKindOther
	}
	valStart := sepEnd
	for valStart < len(body) && (body[valStart] == ' ' || body[valStart] == '\t') {
		valStart++
	}
	if valStart >= len(body) {
		return body, "", kvKindOther
	}

	// JSON KV 行检查：若键以双引号包裹且分隔符为 ':' 且值以 '"' 开头，步骤 1 已脱敏，直接返回原行
	if sepChar == ':' && keyEnd > prefixEnd && body[prefixEnd] == '"' && body[keyEnd-1] == '"' && body[valStart] == '"' {
		return body, "", kvKindOther
	}

	prefix := body[:valStart]
	valPart := body[valStart:]
	kind := classifyConfigKey(keyRaw)

	// 情况 A：TOML 内联表 `{ key = "val", ... }`
	if strings.HasPrefix(valPart, "{") {
		return prefix + redactInlineTablesInLine(valPart), "", kvKindOther
	}
	// 情况 B：数组 `[ ... ]`（步骤 2 已处理引号数组，仅在数组内含内联表时处理）
	if strings.HasPrefix(valPart, "[") {
		if strings.ContainsRune(valPart, '{') && strings.ContainsRune(valPart, '=') {
			return prefix + redactInlineTablesInLine(valPart), "", kvKindOther
		}
		return body, "", kvKindOther
	}

	// 情况 C：TOML 三引号多行字符串 `"""` 或 `'''`
	if strings.HasPrefix(valPart, `"""`) || strings.HasPrefix(valPart, `'''`) {
		delim := valPart[:3]
		afterOpen := valPart[3:]
		if closeIdx := strings.Index(afterOpen, delim); closeIdx >= 0 {
			inner := afterOpen[:closeIdx]
			tail := afterOpen[closeIdx+3:]
			masked := maskValueByKind(kind, inner, true)
			if strings.TrimSpace(tail) != "" {
				tail = MaskFreeText(tail)
			}
			return prefix + delim + masked + delim + tail, "", kvKindOther
		}
		// 跨行多行字符串：首行残余内容立即打码并开启多行状态
		if strings.TrimSpace(afterOpen) != "" {
			afterOpen = maskValueByKind(kind, afterOpen, true)
		}
		return prefix + delim + afterOpen, delim, kind
	}

	// 情况 D：双引号或单引号包裹值（完整保留引号内部包含的 # 号，不提前截断！）
	if valPart[0] == '"' || valPart[0] == '\'' {
		quote := valPart[0]
		endIdx := findClosingQuote(valPart, quote, isPSEnv)
		if endIdx > 0 {
			inner := valPart[1:endIdx]
			tail := valPart[endIdx+1:]
			masked := maskValueByKind(kind, inner, true)
			if quote == '"' {
				masked = escapeJSONString(masked)
			}
			if strings.TrimSpace(tail) != "" {
				tail = MaskFreeText(tail)
			}
			return prefix + string(quote) + masked + string(quote) + tail, "", kvKindOther
		}
		// 未闭合引号兜底：整段打码
		inner := valPart[1:]
		masked := maskValueByKind(kind, inner, true)
		return prefix + string(quote) + masked, "", kvKindOther
	}

	// 情况 E：无引号标量值（仅将空白后的 # 视为行尾注释，允许值本身包含 # 号）
	valText, commentTail := splitUnquotedInlineComment(valPart)
	valTrim := strings.TrimRight(valText, " \t")
	wsBetween := valText[len(valTrim):]
	if valTrim == "" {
		return body, "", kvKindOther
	}
	masked := maskValueByKind(kind, valTrim, true)
	if commentTail != "" {
		commentTail = MaskFreeText(commentTail)
	}
	return prefix + masked + wsBetween + commentTail, "", kvKindOther
}

func parseConfigLineKey(line string, start int) (key string, keyEnd int, sep byte, sepEnd int, ok bool) {
	i := start
	n := len(line)
	if i >= n {
		return "", 0, 0, 0, false
	}
	// 允许裸键、引号键、嵌套点分键（如 "api_key", 'x-api-key', a."b".api_key）
	for i < n {
		c := line[i]
		if c == '"' || c == '\'' {
			q := c
			i++
			for i < n {
				if line[i] == '\\' && q == '"' && i+1 < n {
					i += 2
					continue
				}
				if line[i] == q {
					i++
					break
				}
				i++
			}
			continue
		}
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.' {
			i++
			continue
		}
		break
	}
	if i == start {
		return "", 0, 0, 0, false
	}
	keyEnd = i
	key = line[start:keyEnd]
	for i < n && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i >= n || (line[i] != '=' && line[i] != ':') {
		return "", 0, 0, 0, false
	}
	// 排除 `://` 协议分隔符被误认成 YAML `http: //`
	if line[i] == ':' && i+2 < n && line[i+1] == '/' && line[i+2] == '/' {
		return "", 0, 0, 0, false
	}
	return key, keyEnd, line[i], i + 1, true
}

func findClosingQuote(s string, quote byte, psSingleEscape bool) int {
	for i := 1; i < len(s); i++ {
		c := s[i]
		if quote == '"' && c == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if quote == '\'' && psSingleEscape && c == '\'' && i+1 < len(s) && s[i+1] == '\'' {
			// PowerShell 单引号内 '' 表示字面单引号
			i++
			continue
		}
		if c == quote {
			return i
		}
	}
	return -1
}

func splitUnquotedInlineComment(val string) (valuePart, commentPart string) {
	for i := 0; i < len(val); i++ {
		if val[i] == '#' && (i == 0 || val[i-1] == ' ' || val[i-1] == '\t') {
			return val[:i], val[i:]
		}
	}
	return val, ""
}

// redactInlineTablesInLine 递归脱敏 TOML 内联表 `{ k = "v", "x-api-key" = 'abc#123' }`。
func redactInlineTablesInLine(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	n := len(s)
	for i < n {
		if s[i] != '{' {
			// 跳过引号字符串避免误把字符串里的 `{` 当内联表
			if s[i] == '"' || s[i] == '\'' {
				end := findClosingQuote(s[i:], s[i], false)
				if end > 0 {
					b.WriteString(s[i : i+end+1])
					i += end + 1
					continue
				}
			}
			b.WriteByte(s[i])
			i++
			continue
		}
		closeIdx := findMatchingBrace(s, i)
		if closeIdx < 0 {
			b.WriteString(s[i:])
			break
		}
		b.WriteByte('{')
		b.WriteString(redactInlineTableEntries(s[i+1 : closeIdx]))
		b.WriteByte('}')
		i = closeIdx + 1
	}
	return b.String()
}

func findMatchingBrace(s string, openIdx int) int {
	depth := 0
	inSingle := false
	inDouble := false
	for i := openIdx; i < len(s); i++ {
		c := s[i]
		if inDouble {
			if c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func redactInlineTableEntries(inner string) string {
	var out strings.Builder
	out.Grow(len(inner))
	start := 0
	depthBrace := 0
	depthBracket := 0
	inSingle := false
	inDouble := false
	flush := func(seg string) {
		redacted, _, _ := redactSingleConfigLine(seg)
		out.WriteString(redacted)
	}
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if inDouble {
			if c == '\\' && i+1 < len(inner) {
				i++
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '{':
			depthBrace++
		case '}':
			if depthBrace > 0 {
				depthBrace--
			}
		case '[':
			depthBracket++
		case ']':
			if depthBracket > 0 {
				depthBracket--
			}
		case ',':
			if depthBrace == 0 && depthBracket == 0 {
				flush(inner[start:i])
				out.WriteByte(',')
				start = i + 1
			}
		}
	}
	flush(inner[start:])
	return out.String()
}

// 只在紧邻数组的赋值键上判断敏感性，避免把 TOML 表头当作密钥。
func arrayKey(s string, open int) string {
	i := open - 1
	for i >= 0 && isSpace(s[i]) {
		i--
	}
	if i < 1 || s[i] != '=' && s[i] != ':' {
		return ""
	}
	i--
	for i >= 0 && isSpace(s[i]) {
		i--
	}
	if i < 0 {
		return ""
	}
	end := i + 1
	if q := s[i]; q == '"' || q == '\'' {
		if j := strings.LastIndexByte(s[:i], q); j >= 0 {
			return s[j+1 : i]
		}
		return ""
	}
	for i >= 0 && !isSpace(s[i]) && !strings.ContainsRune(",{[", rune(s[i])) {
		i--
	}
	return s[i+1 : end]
}

func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// 逐个词元处理数组。参数与值可以跨行，嵌套数组继承上级敏感字段的保护。
func redactStructuredStringArrays(s string) string {
	type arrayState struct {
		sensitive bool
		flag      string
	}
	var stack []arrayState
	var out strings.Builder
	pos := 0
	replace := func(start, end int, value string) {
		if value != s[start:end] {
			out.WriteString(s[pos:start])
			out.WriteString(value)
			pos = end
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '[':
			secret := IsSensitiveKeyName(arrayKey(s, i))
			if n := len(stack); n > 0 {
				parent := &stack[n-1]
				secret = secret || parent.sensitive || isCLISecretFlag(parent.flag)
				parent.flag = ""
			}
			stack = append(stack, arrayState{sensitive: secret})
		case ']':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case '"', '\'':
			width := findClosingQuote(s[i:], c, false)
			if width < 0 {
				if len(stack) != 0 && (stack[len(stack)-1].sensitive || isCLISecretFlag(stack[len(stack)-1].flag)) {
					replace(i+1, len(s), MaskPlaceholder)
					i = len(s)
				}
				continue
			}
			start := i + 1
			i += width
			if len(stack) == 0 {
				continue
			}
			a := &stack[len(stack)-1]
			val := s[start:i]
			flag := a.flag
			a.flag = ""
			switch {
			case a.sensitive || isCLISecretFlag(flag):
				if val != "" {
					replace(start, i, MaskPlaceholder)
				}
			case flag == "-h" || flag == "--header":
				if masked, ok := redactHeaderPairString(val); ok {
					replace(start, i, masked)
				}
			case flag == "-e" || flag == "--env" || flag == "--env-var":
				if key, value, ok := strings.Cut(val, "="); ok {
					if kind := classifyConfigKey(key); kind != kvKindOther {
						replace(start, i, key+"="+maskValueByKind(kind, value, true))
					}
				}
			default:
				if masked, ok := redactCLIArgToken(val); ok {
					replace(start, i, masked)
				} else if strings.HasPrefix(val, "-") {
					a.flag = strings.ToLower(strings.TrimSpace(val))
				}
			}
		case '#', '/':
			if c == '#' || i+1 < len(s) && s[i+1] == '/' {
				if end := strings.IndexByte(s[i:], '\n'); end >= 0 {
					i += end
				} else {
					i = len(s)
				}
			}
		case ',', '{', '}', ':':
		default:
			if len(stack) == 0 || !stack[len(stack)-1].sensitive || isSpace(c) {
				continue
			}
			start := i
			for i+1 < len(s) && !isSpace(s[i+1]) && !strings.ContainsRune(",{}[]:'\"", rune(s[i+1])) {
				i++
			}
			replace(start, i+1, MaskPlaceholder)
		}
	}
	if pos == 0 {
		return s
	}
	out.WriteString(s[pos:])
	return out.String()
}

func isCLISecretFlag(low string) bool {
	for _, fl := range cliSecretFlags {
		if low == fl {
			return true
		}
	}
	return false
}

func redactCLIArgToken(tok string) (string, bool) {
	low := strings.ToLower(tok)
	for _, fl := range cliSecretFlags {
		if strings.HasPrefix(low, fl+"=") && len(tok) > len(fl)+1 {
			if tok[len(fl)+1:] == MaskPlaceholder {
				return "", false
			}
			return tok[:len(fl)+1] + MaskPlaceholder, true
		}
	}
	if maskedHdr, ok := redactHeaderPairString(tok); ok {
		return maskedHdr, true
	}
	return "", false
}

func redactHeaderPairString(raw string) (string, bool) {
	colon := strings.IndexByte(raw, ':')
	if colon <= 0 {
		return "", false
	}
	hName := strings.TrimSpace(raw[:colon])
	hVal := strings.TrimSpace(raw[colon+1:])
	if hVal == "" || hVal == MaskPlaceholder || !IsSensitiveKeyName(hName) {
		return "", false
	}
	lowVal := strings.ToLower(hVal)
	if strings.HasPrefix(lowVal, "bearer ") {
		return raw[:colon+1] + " Bearer " + MaskPlaceholder, true
	}
	if strings.HasPrefix(lowVal, "basic ") {
		return raw[:colon+1] + " Basic " + MaskPlaceholder, true
	}
	return raw[:colon+1] + " " + MaskPlaceholder, true
}

func escapeJSONString(s string) string {
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

func redactPEMBlocks(s string) string {
	const beginTag = "PRIVATE KEY-----"
	var b strings.Builder
	pos := 0
	for {
		idx := strings.Index(s[pos:], "-----BEGIN ")
		if idx < 0 {
			b.WriteString(s[pos:])
			break
		}
		start := pos + idx
		endHdr := strings.Index(s[start:], beginTag)
		if endHdr < 0 {
			b.WriteString(s[pos:])
			break
		}
		bodyStart := start + endHdr + len(beginTag)
		endFoot := strings.Index(s[bodyStart:], "-----END ")
		if endFoot < 0 {
			b.WriteString(s[pos:bodyStart])
			b.WriteString("\n" + MaskPlaceholder + "\n")
			break
		}
		b.WriteString(s[pos:bodyStart])
		b.WriteString("\n" + MaskPlaceholder + "\n")
		pos = bodyStart + endFoot
	}
	return b.String()
}

var cliSecretFlags = []string{
	"--api-key", "--apikey", "--auth-token", "--token", "--secret", "--password", "--passwd",
	"--access-token", "--refresh-token", "--oauth-token", "--key",
}

// commandArgEnd 按原始偏移定位参数，保留引号、转义和参数间隔。
func commandArgEnd(s string, start int) int {
	var quote byte
	for i := start; i < len(s); i++ {
		c := s[i]
		if c == '\\' && quote != '\'' && i+1 < len(s) {
			i++
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
		} else if c == '"' || c == '\'' {
			quote = c
		} else if isSpace(c) || c == ';' || c == '|' {
			return i
		}
	}
	return len(s)
}

func redactCLIArgSecrets(s string) string {
	if !strings.Contains(s, "--") {
		return s
	}
	var out strings.Builder
	pos := 0
	for i := 0; i < len(s); {
		if isSpace(s[i]) || s[i] == ';' || s[i] == '|' {
			i++
			continue
		}
		end := commandArgEnd(s, i)
		arg := s[i:end]
		i = end
		name, value, inline := strings.Cut(arg, "=")
		if !isCLISecretFlag(strings.ToLower(strings.Trim(name, "'\""))) {
			continue
		}
		start := end - len(value)
		if !inline {
			for start < len(s) && isSpace(s[start]) {
				start++
			}
			end = commandArgEnd(s, start)
			i = end
		}
		if start >= end {
			continue
		}
		if q := s[start]; (q == '"' || q == '\'') && end-start >= 2 && s[end-1] == q {
			start++
			end--
		}
		if start == end || s[start:end] == MaskPlaceholder {
			continue
		}
		out.WriteString(s[pos:start])
		out.WriteString(MaskPlaceholder)
		pos = end
	}
	if pos == 0 {
		return s
	}
	out.WriteString(s[pos:])
	return out.String()
}
