//go:build !mygo_noinspector

package devnet

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

var (
	// 仅对明确属于 HTTP 认证方案白名单的 Authorization/Proxy-Authorization 保留方案前缀
	knownAuthSchemes = map[string]bool{
		"bearer":           true,
		"basic":            true,
		"digest":           true,
		"apikey":           true,
		"token":            true,
		"oauth":            true,
		"negotiate":        true,
		"ntlm":             true,
		"hoba":             true,
		"mutual":           true,
		"scram-sha-256":    true,
		"aws4-hmac-sha256": true,
	}

	// Set-Cookie 中允许明文展示的标准非敏感属性名
	setCookieSafeAttrs = map[string]bool{
		"path":        true,
		"domain":      true,
		"expires":     true,
		"max-age":     true,
		"samesite":    true,
		"httponly":    true,
		"secure":      true,
		"partitioned": true,
		"priority":    true,
	}

	// 常见携带重定向或来源 URL（可能含查询参数凭据或用户信息）的 HTTP 头
	urlBearingHeaders = map[string]bool{
		"location":         true,
		"content-location": true,
		"referer":          true,
		"referrer":         true,
		"origin":           true,
		"link":             true,
		"refresh":          true,
		"x-original-url":   true,
		"x-forwarded-uri":  true,
		"x-rewrite-url":    true,
		"x-redirect-url":   true,
		"x-callback-url":   true,
		"x-request-uri":    true,
		"x-request-url":    true,
	}

	// 明确标识凭据类复数 token 字段（如 accessTokens / refresh_tokens）的前缀词集合
	credentialTokenPrefixWords = map[string]bool{
		"access":       true,
		"refresh":      true,
		"auth":         true,
		"session":      true,
		"csrf":         true,
		"xsrf":         true,
		"id":           true,
		"oauth":        true,
		"bearer":       true,
		"api":          true,
		"secret":       true,
		"private":      true,
		"client":       true,
		"app":          true,
		"user":         true,
		"login":        true,
		"reset":        true,
		"verify":       true,
		"verification": true,
		"invite":       true,
		"recovery":     true,
		"backup":       true,
		"device":       true,
		"signing":      true,
		"encryption":   true,
		"master":       true,
		"jwt":          true,
		"push":         true,
	}

	// 内嵌 URL、内联认证方案与键值文本的脱敏正则
	reEmbeddedURL      = regexp.MustCompile(`(?i)\b(?:https?|wss?|socks5h?|ftp)://[^\s"'<>]+`)
	reRawURLUserinfo   = regexp.MustCompile(`(?i)((?:https?|wss?|socks5h?|ftp)://)([^/\s@]+)@`)
	reRefreshURLParam  = regexp.MustCompile(`(?i)(\burl\s*=\s*)([^\s;,]+)`)
	reInlineAuthBearer = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+([A-Za-z0-9._~+/=-]{6,})`)
	reKVFormSensitive  = regexp.MustCompile(`(?i)(^|[?&#\s,;])([A-Za-z0-9_.\-]+)=([^&#\s"',;\]\}]+)`)
)

// IsSensitiveHeader 判断 HTTP 头字段是否携带凭据或会话敏感信息
func IsSensitiveHeader(name string) bool {
	k := strings.ToLower(strings.TrimSpace(name))
	switch k {
	case "authorization", "proxy-authorization", "x-api-key", "api-key", "apikey",
		"cookie", "set-cookie", "x-auth-token", "x-access-token", "x-csrf-token",
		"x-session-token", "x-goog-api-key", "anthropic-api-key", "openai-api-key":
		return true
	}
	return strings.Contains(k, "secret") ||
		strings.Contains(k, "token") ||
		strings.Contains(k, "password") ||
		strings.Contains(k, "credential") ||
		strings.Contains(k, "api-key") ||
		strings.Contains(k, "apikey")
}

// splitFieldWords 将 camelCase / PascalCase / snake_case / kebab-case / dot-case 字段名拆分为小写词序列
func splitFieldWords(name string) []string {
	runes := []rune(strings.TrimSpace(name))
	if len(runes) == 0 {
		return nil
	}
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if len(cur) > 0 && unicode.IsUpper(r) {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return words
}

// isSensitiveFieldName 判断 URL 查询参数或 JSON/Form 字段名是否可能承载敏感凭据（兼容 camelCase/snake_case，排除 LLM 用量计数）
func isSensitiveFieldName(name string) bool {
	words := splitFieldWords(name)
	if len(words) == 0 {
		return false
	}
	snake := strings.Join(words, "_")
	compact := strings.Join(words, "")
	last := words[len(words)-1]

	// 1. 排除 LLM 计费与上下文长度等非敏感 token 计数字段
	switch snake {
	case "tokens", "token_count", "token_type", "token_limit", "token_usage", "token_budget":
		return false
	}
	if len(words) >= 2 {
		prev := words[len(words)-2]
		if prev == "token" && (last == "count" || last == "type" || last == "limit" || last == "usage" || last == "budget") {
			return false
		}
		if last == "tokens" {
			for _, w := range words[:len(words)-1] {
				if credentialTokenPrefixWords[w] {
					return true
				}
			}
			return false
		}
	}

	// 2. 精确与词级敏感匹配（覆盖 accessToken / refreshToken / apiKey / sessionId / password / secret 等）
	switch snake {
	case "key", "keys", "api_key", "apikey", "token", "jwt",
		"secret", "password", "passwd", "pwd", "pass", "passphrase", "passcode",
		"auth", "authorization", "proxy_authorization",
		"cookie", "cookies", "set_cookie", "sid", "session", "session_id", "sessionid",
		"sig", "signature", "credential", "credentials",
		"pin", "otp", "totp", "mfa_code", "verification_code", "recovery_code":
		return true
	}

	for _, w := range words {
		switch w {
		case "secret", "secrets", "password", "passwords", "passwd", "passphrase", "passcode",
			"credential", "credentials", "cookie", "cookies", "apikey", "jwt", "token",
			"authorization", "signature":
			return true
		}
	}

	switch last {
	case "key", "pwd", "pass", "sig":
		return true
	}
	if len(words) >= 2 {
		prev := words[len(words)-2]
		if (prev == "session" && last == "id") ||
			(prev == "set" && last == "cookie") ||
			(last == "keys" && (prev == "api" || prev == "access" || prev == "secret" || prev == "private" || prev == "signing" || prev == "auth" || prev == "client" || prev == "app" || prev == "encryption" || prev == "master")) {
			return true
		}
	}

	// 3. 兼容全小写粘连写法（如 accesstoken / refreshtoken / clientsecret / privatekey / sessionid）
	for _, sub := range []string{
		"apikey", "accesstoken", "refreshtoken", "idtoken", "authtoken", "sessiontoken",
		"csrftoken", "xsrftoken", "clientsecret", "appsecret", "apisecret",
		"privatekey", "secretkey", "signingkey", "sessionid",
		"password", "passwd", "passphrase", "credential", "secret",
	} {
		if strings.Contains(compact, sub) {
			return true
		}
	}
	return false
}

// MaskHeaderValue 对敏感头值与含 URL 凭据的头值（如 Location / Referer）执行安全脱敏
func MaskHeaderValue(name, value string) string {
	v := strings.TrimSpace(value)
	if v == "" {
		return value
	}
	lk := strings.ToLower(strings.TrimSpace(name))
	if IsSensitiveHeader(name) {
		switch lk {
		case "cookie":
			return maskCookieHeader(v)
		case "set-cookie":
			return maskSetCookieHeader(v)
		case "authorization", "proxy-authorization":
			if idx := strings.IndexByte(v, ' '); idx > 0 {
				scheme := v[:idx]
				if knownAuthSchemes[strings.ToLower(scheme)] {
					rest := strings.TrimSpace(v[idx+1:])
					return scheme + " " + maskToken(rest)
				}
			}
			return maskToken(v)
		default:
			return maskToken(v)
		}
	}

	out := value
	if urlBearingHeaders[lk] {
		out = sanitizeURLBearingHeaderValue(lk, out)
	} else if strings.Contains(out, "://") {
		out = redactInlineSecretString(out)
	}
	if strings.Contains(out, " ") {
		out = reInlineAuthBearer.ReplaceAllString(out, "$1 ***")
	}
	return out
}

func sanitizeURLBearingHeaderValue(lowerHeader, value string) string {
	if lowerHeader != "link" && lowerHeader != "refresh" {
		return SanitizeURL(value, false)
	}
	out := value
	if strings.Contains(out, "://") {
		out = redactEmbeddedURLs(out)
	}
	if lowerHeader == "refresh" {
		out = reRefreshURLParam.ReplaceAllStringFunc(out, func(match string) string {
			sub := reRefreshURLParam.FindStringSubmatch(match)
			if len(sub) < 3 {
				return match
			}
			return sub[1] + SanitizeURL(sub[2], false)
		})
		return out
	}
	if lowerHeader == "link" {
		// 处理 RFC 8288 <relative-or-abs-url>; rel="..."
		var b strings.Builder
		rest := out
		for {
			lt := strings.IndexByte(rest, '<')
			if lt < 0 {
				b.WriteString(rest)
				break
			}
			gt := strings.IndexByte(rest[lt+1:], '>')
			if gt < 0 {
				b.WriteString(rest)
				break
			}
			b.WriteString(rest[:lt+1])
			rawTarget := rest[lt+1 : lt+1+gt]
			b.WriteString(SanitizeURL(rawTarget, false))
			b.WriteByte('>')
			rest = rest[lt+1+gt+1:]
		}
		return b.String()
	}
	if !strings.Contains(out, "://") && (strings.Contains(out, "?") || strings.Contains(out, "#")) {
		return SanitizeURL(out, false)
	}
	return out
}

func maskCookieHeader(raw string) string {
	parts := strings.Split(raw, ";")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if eq := strings.IndexByte(p, '='); eq >= 0 {
			k := strings.TrimSpace(p[:eq])
			out = append(out, k+"=***")
		} else {
			out = append(out, "***")
		}
	}
	if len(out) == 0 {
		return "***"
	}
	return strings.Join(out, "; ")
}

func maskSetCookieHeader(raw string) string {
	parts := strings.Split(raw, ";")
	out := make([]string, 0, len(parts))
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if i == 0 {
			if eq := strings.IndexByte(p, '='); eq >= 0 {
				k := strings.TrimSpace(p[:eq])
				out = append(out, k+"=***")
			} else {
				out = append(out, "***")
			}
			continue
		}
		if eq := strings.IndexByte(p, '='); eq >= 0 {
			attr := strings.ToLower(strings.TrimSpace(p[:eq]))
			if setCookieSafeAttrs[attr] {
				out = append(out, p)
			} else {
				out = append(out, strings.TrimSpace(p[:eq])+"=***")
			}
		} else {
			if setCookieSafeAttrs[strings.ToLower(p)] {
				out = append(out, p)
			} else {
				out = append(out, "***")
			}
		}
	}
	if len(out) == 0 {
		return "***"
	}
	return strings.Join(out, "; ")
}

func maskToken(s string) string {
	s = strings.TrimSpace(s)
	n := len(s)
	if n <= 8 || strings.ContainsAny(s, " \t\r\n;=") {
		return "***"
	}
	return s[:4] + "***" + s[n-4:]
}

// SanitizeURL 脱敏 URL 中的全部用户信息（含单段 TOKEN@host 与 user:pass@host）以及敏感查询/片段参数
func SanitizeURL(rawURL string, revealSecrets bool) string {
	if revealSecrets || strings.TrimSpace(rawURL) == "" {
		return rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return sanitizeRawURLFallback(rawURL)
	}
	changed := false
	if u.User != nil {
		if _, hasPass := u.User.Password(); hasPass {
			u.User = url.UserPassword("***", "***")
		} else {
			u.User = url.User("***")
		}
		changed = true
	}
	if u.RawQuery != "" {
		sanitizedQuery, qChanged := sanitizeRawQuery(u.RawQuery)
		if qChanged {
			u.RawQuery = sanitizedQuery
			changed = true
		}
	}
	if u.Fragment != "" && strings.Contains(u.Fragment, "=") {
		sanitizedFrag, fChanged := sanitizeRawQuery(u.Fragment)
		if fChanged {
			u.Fragment = sanitizedFrag
			changed = true
		}
	}
	if !changed {
		return rawURL
	}
	return strings.ReplaceAll(u.String(), "%2A%2A%2A", "***")
}

func sanitizeRawQuery(rawQuery string) (string, bool) {
	parts := strings.Split(rawQuery, "&")
	changed := false
	for i, part := range parts {
		if part == "" {
			continue
		}
		eq := strings.IndexByte(part, '=')
		if eq < 0 {
			continue
		}
		rawKey := part[:eq]
		key, err := url.QueryUnescape(rawKey)
		if err != nil {
			key = rawKey
		}
		if isSensitiveFieldName(key) {
			parts[i] = rawKey + "=***"
			changed = true
		}
	}
	if !changed {
		return rawQuery, false
	}
	return strings.Join(parts, "&"), true
}

func sanitizeRawURLFallback(raw string) string {
	out := reRawURLUserinfo.ReplaceAllString(raw, "${1}***@")
	if hash := strings.IndexByte(out, '#'); hash >= 0 {
		frag, changed := sanitizeRawQuery(out[hash+1:])
		if changed {
			out = out[:hash+1] + frag
		}
	}
	if qIdx := strings.IndexByte(out, '?'); qIdx >= 0 {
		end := len(out)
		if hIdx := strings.IndexByte(out[qIdx+1:], '#'); hIdx >= 0 {
			end = qIdx + 1 + hIdx
		}
		q, changed := sanitizeRawQuery(out[qIdx+1 : end])
		if changed {
			out = out[:qIdx+1] + q + out[end:]
		}
	}
	return out
}

func redactEmbeddedURLs(s string) string {
	if !strings.Contains(s, "://") {
		return s
	}
	return reEmbeddedURL.ReplaceAllStringFunc(s, func(match string) string {
		// 仅剥离正文外围的多余闭括号，保留 IPv6 主机及路径内部成对的括号。
		extraRound := strings.Count(match, ")") - strings.Count(match, "(")
		extraSquare := strings.Count(match, "]") - strings.Count(match, "[")
		extraBrace := strings.Count(match, "}") - strings.Count(match, "{")
		end := len(match)
	trim:
		for end > 0 {
			switch match[end-1] {
			case '.', ',', ';':
			case ')':
				if extraRound <= 0 {
					break trim
				}
				extraRound--
			case ']':
				if extraSquare <= 0 {
					break trim
				}
				extraSquare--
			case '}':
				if extraBrace <= 0 {
					break trim
				}
				extraBrace--
			default:
				break trim
			}
			end--
		}
		return SanitizeURL(match[:end], false) + match[end:]
	})
}

// SanitizeBody 对 JSON、NDJSON、SSE、Form 与纯文本（含截断后残缺 JSON）正文中的敏感凭据与内嵌 URL 执行脱敏
func SanitizeBody(body, contentType string, revealSecrets bool) string {
	if revealSecrets || strings.TrimSpace(body) == "" {
		return body
	}
	if strings.Contains(strings.ToLower(contentType), "text/event-stream") || looksLikeSSE(body) {
		return sanitizeSSE(body)
	}
	return sanitizeBodyPayload(body, contentType)
}

// sanitizeBodyPayload 处理单条正文或已合并的 SSE data，避免把事件数据再次识别为 SSE。
func sanitizeBodyPayload(body, contentType string) string {
	ct := strings.ToLower(contentType)

	// 2. application/x-www-form-urlencoded 表单体
	if strings.Contains(ct, "application/x-www-form-urlencoded") {
		if s, changed := sanitizeRawQuery(body); changed {
			return redactEmbeddedURLs(s)
		}
		return sanitizeFallbackText(body)
	}

	// 3. 单条完整合法 JSON：结构化递归脱敏（严格校验无多余尾随内容）
	trimmed := strings.TrimSpace(body)
	if strings.Contains(ct, "json") || strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if sanitized, ok := sanitizeJSONStructured(trimmed); ok {
			return sanitized
		}
		// 4. NDJSON / JSON Lines（含首行完整 + 末行被截断的混合场景）
		if strings.Contains(body, "\n") {
			if sanitized, ok := sanitizeNDJSON(body); ok {
				return sanitized
			}
		}
	}

	// 5. 兜底扫描（覆盖 64KB 截断在凭据内部、非字符串凭据、内嵌 URL、内联 Bearer、kv 凭据）
	return sanitizeFallbackText(body)
}

func looksLikeSSE(body string) bool {
	return strings.Contains(body, "\ndata:") || strings.Contains(body, "\rdata:") ||
		strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(body, "\ufeff")), "data:")
}

func sanitizeJSONStructured(trimmed string) (string, bool) {
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return "", false
	}
	// 严格要求后续解码返回 io.EOF；任何额外对象或语法错误都说明存在尾随内容（如截断 NDJSON）
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return "", false
	}
	sanitized, changed := redactJSONValue(val)
	if !changed {
		return trimmed, true
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(sanitized); err != nil {
		return "", false
	}
	return strings.TrimRight(buf.String(), "\n"), true
}

func sanitizeNDJSON(body string) (string, bool) {
	lines := strings.Split(body, "\n")
	firstNonEmpty := -1
	nonEmptyCount := 0
	for i, line := range lines {
		lt := strings.TrimSpace(line)
		if lt == "" {
			continue
		}
		if firstNonEmpty < 0 {
			firstNonEmpty = i
		}
		nonEmptyCount++
	}
	if firstNonEmpty < 0 || nonEmptyCount < 2 {
		return "", false
	}
	firstLine := strings.TrimSpace(lines[firstNonEmpty])
	// 仅当首行本身是完整 JSON 对象或数组时按 NDJSON 逐行处理，避免误拆多行格式化 JSON
	if !strings.HasPrefix(firstLine, "{") && !strings.HasPrefix(firstLine, "[") {
		return "", false
	}
	if _, ok := sanitizeJSONStructured(firstLine); !ok {
		return "", false
	}

	out := make([]string, len(lines))
	for i, line := range lines {
		cr := ""
		work := line
		if strings.HasSuffix(work, "\r") {
			cr = "\r"
			work = strings.TrimSuffix(work, "\r")
		}
		lt := strings.TrimSpace(work)
		if lt == "" {
			out[i] = line
			continue
		}
		if s, ok := sanitizeJSONStructured(lt); ok {
			out[i] = s + cr
		} else {
			out[i] = sanitizeFallbackText(work) + cr
		}
	}
	return strings.Join(out, "\n"), true
}

func redactJSONValue(v any) (any, bool) {
	switch cur := v.(type) {
	case map[string]any:
		changed := false
		for k, child := range cur {
			if isSensitiveFieldName(k) {
				next, c := redactSensitiveValue(child)
				if c {
					cur[k] = next
					changed = true
				}
				continue
			}
			next, c := redactJSONValue(child)
			if c {
				cur[k] = next
				changed = true
			}
		}
		return cur, changed
	case []any:
		changed := false
		for i, elem := range cur {
			next, c := redactJSONValue(elem)
			if c {
				cur[i] = next
				changed = true
			}
		}
		return cur, changed
	case string:
		if next := redactInlineSecretString(cur); next != cur {
			return next, true
		}
		return cur, false
	default:
		return v, false
	}
}

// redactSensitiveValue 遮盖敏感键下的任意非空值类型（字符串、数字、布尔、数组元素、嵌套对象值）
func redactSensitiveValue(v any) (any, bool) {
	switch cur := v.(type) {
	case nil:
		return nil, false
	case string:
		if strings.TrimSpace(cur) == "" {
			return cur, false
		}
		return "***", true
	case []any:
		if len(cur) == 0 {
			return cur, false
		}
		changed := false
		for i, elem := range cur {
			next, c := redactSensitiveValue(elem)
			if c {
				cur[i] = next
				changed = true
			}
		}
		return cur, changed
	case map[string]any:
		if len(cur) == 0 {
			return cur, false
		}
		changed := false
		for k, elem := range cur {
			next, c := redactSensitiveValue(elem)
			if c {
				cur[k] = next
				changed = true
			}
		}
		return cur, changed
	default:
		// json.Number / float64 / bool 等非字符串敏感凭据统一遮盖为 "***"
		return "***", true
	}
}

func redactInlineSecretString(s string) string {
	// 完整 URL 字符串直接解析，避免将合法路径中的引号等字符误当作正文分隔符。
	trimmed := strings.TrimSpace(s)
	if !strings.ContainsAny(trimmed, " \t\r\n") {
		if u, err := url.Parse(trimmed); err == nil && (u.Host != "" || strings.HasPrefix(trimmed, "/")) {
			return SanitizeURL(s, false)
		}
	}
	out := redactEmbeddedURLs(s)
	out = reInlineAuthBearer.ReplaceAllString(out, "$1 ***")
	return out
}

func sanitizeFallbackText(text string) string {
	out := redactJSONLikeText(text)
	out = redactEmbeddedURLs(out)
	out = reInlineAuthBearer.ReplaceAllString(out, "$1 ***")
	out = reKVFormSensitive.ReplaceAllStringFunc(out, func(match string) string {
		sub := reKVFormSensitive.FindStringSubmatch(match)
		if len(sub) < 4 {
			return match
		}
		if !isSensitiveFieldName(sub[2]) {
			return match
		}
		if strings.HasPrefix(sub[3], "***") && strings.Trim(sub[3][3:], ".,;)]}>") == "" {
			return match
		}
		return sub[1] + sub[2] + "=***"
	})
	return out
}

// redactJSONLikeText 线性扫描任意截断或非完整 JSON 文本，覆盖未闭合字符串、数字、数组与对象形式的敏感字段值
func redactJSONLikeText(text string) string {
	if !strings.Contains(text, `"`) {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	n := len(text)
	i := 0
	for i < n {
		if text[i] != '"' {
			b.WriteByte(text[i])
			i++
			continue
		}
		strEnd, closed := scanJSONStringEnd(text, i)
		if !closed {
			b.WriteString(text[i:])
			break
		}
		keyLit := text[i:strEnd]
		afterKey := skipJSONSpaces(text, strEnd)
		if afterKey >= n || text[afterKey] != ':' {
			// 非键名字符串，整体拷贝跳过，避免误将字符串内部内容当作键名
			b.WriteString(keyLit)
			i = strEnd
			continue
		}

		// 解析 JSON 键名判断是否敏感
		keyName := keyLit[1 : len(keyLit)-1]
		if unq, err := strconv.Unquote(keyLit); err == nil {
			keyName = unq
		}
		valStart := skipJSONSpaces(text, afterKey+1)
		b.WriteString(text[i:valStart])
		if !isSensitiveFieldName(keyName) || valStart >= n {
			i = valStart
			continue
		}

		// 敏感键：按值类型安全扫描至值结尾或文本末尾（截断处同样完全遮盖）
		ch := text[valStart]
		switch ch {
		case '"':
			vEnd, vClosed := scanJSONStringEnd(text, valStart)
			if vClosed && vEnd == valStart+2 {
				b.WriteString(`""`)
			} else {
				b.WriteString(`"***"`)
			}
			i = vEnd
		case '[', '{':
			vEnd, empty := scanJSONContainerEnd(text, valStart)
			if empty {
				b.WriteString(text[valStart:vEnd])
			} else {
				b.WriteString(`"***"`)
			}
			i = vEnd
		default:
			vEnd := scanJSONPrimitiveEnd(text, valStart)
			rawVal := text[valStart:vEnd]
			if rawVal == "null" {
				b.WriteString("null")
			} else if rawVal != "" {
				b.WriteString(`"***"`)
			}
			i = vEnd
		}
	}
	return b.String()
}

func scanJSONStringEnd(s string, start int) (end int, closed bool) {
	n := len(s)
	i := start + 1
	for i < n {
		c := s[i]
		if c == '\\' {
			i += 2
			continue
		}
		if c == '"' {
			return i + 1, true
		}
		i++
	}
	return n, false
}

func scanJSONContainerEnd(s string, start int) (end int, empty bool) {
	n := len(s)
	openCh := s[start]
	closeCh := byte(']')
	if openCh == '{' {
		closeCh = '}'
	}
	depth := 0
	i := start
	for i < n {
		c := s[i]
		if c == '"' {
			next, closed := scanJSONStringEnd(s, i)
			if !closed {
				return n, false
			}
			i = next
			continue
		}
		if c == openCh {
			depth++
		} else if c == closeCh {
			depth--
			if depth == 0 {
				inner := strings.TrimSpace(s[start+1 : i])
				return i + 1, inner == ""
			}
		}
		i++
	}
	return n, false
}

func scanJSONPrimitiveEnd(s string, start int) int {
	n := len(s)
	i := start
	for i < n {
		switch s[i] {
		case ',', '}', ']', ' ', '\t', '\r', '\n':
			return i
		}
		i++
	}
	return n
}

func skipJSONSpaces(s string, i int) int {
	n := len(s)
	for i < n {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return n
}

// PrettyBody 对 JSON 文本自动缩进格式化；对二进制或测速元数据返回友好说明
func PrettyBody(body, contentType string) string {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return ""
	}
	ct := strings.ToLower(contentType)
	looksJSON := strings.Contains(ct, "json") || strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")
	if looksJSON {
		var out bytes.Buffer
		if err := json.Indent(&out, []byte(trimmed), "", "  "); err == nil {
			return out.String()
		}
	}
	return body
}

// FormatCurl 将捕获的 HTTP 请求导出为可直接复现的 curl 命令（默认脱敏 URL、头与正文中的凭据）
func FormatCurl(e Entry, revealSecrets bool) string {
	var b strings.Builder
	b.WriteString("curl")
	if e.Method != "" && e.Method != http.MethodGet {
		b.WriteString(" -X ")
		b.WriteString(e.Method)
	}
	b.WriteString(" ")
	b.WriteString(shellQuote(SanitizeURL(e.URL, revealSecrets)))

	keys := sortedHeaderKeys(e.ReqHeaders)
	for _, k := range keys {
		lk := strings.ToLower(k)
		if lk == "content-length" || lk == "host" {
			continue
		}
		for _, v := range e.ReqHeaders[k] {
			val := v
			if !revealSecrets {
				val = MaskHeaderValue(k, val)
			}
			b.WriteString(" \\\n  -H ")
			b.WriteString(shellQuote(k + ": " + val))
		}
	}
	if e.ReqBody != "" && !e.ReqBinary {
		reqBody := SanitizeBody(e.ReqBody, e.ReqContentType, revealSecrets)
		b.WriteString(" \\\n  --data-raw ")
		b.WriteString(shellQuote(reqBody))
	}
	return b.String()
}

// FormatForAI 生成结构化 Markdown 诊断包，便于直接粘贴给 AI 排查接口与代理问题（默认全量脱敏）
func FormatForAI(e Entry, revealSecrets bool) string {
	var b strings.Builder
	status := "进行中"
	if e.Error != "" {
		if e.StatusCode > 0 {
			status = fmt.Sprintf("%d (传输中断: %s)", e.StatusCode, e.Error)
		} else {
			status = "失败: " + e.Error
		}
	} else if e.StatusCode > 0 {
		status = fmt.Sprintf("%d %s", e.StatusCode, strings.TrimSpace(strings.TrimPrefix(e.StatusText, fmt.Sprintf("%d", e.StatusCode))))
	}

	safeURL := SanitizeURL(e.URL, revealSecrets)
	fmt.Fprintf(&b, "### AgentDeck Dev Network 请求诊断 (#%d)\n\n", e.ID)
	fmt.Fprintf(&b, "- **请求**: `%s %s`\n", e.Method, safeURL)
	fmt.Fprintf(&b, "- **来源**: `%s` | **状态**: `%s`", e.Source, status)
	if e.Protocol != "" {
		fmt.Fprintf(&b, " | **协议**: `%s`", e.Protocol)
	}
	if e.TLSVersion != "" {
		fmt.Fprintf(&b, " | **TLS**: `%s`", e.TLSVersion)
	}
	if e.RemoteAddr != "" {
		fmt.Fprintf(&b, " | **远端**: `%s`", e.RemoteAddr)
	}
	if proxyDesc := FormatProxyRoute(e.ProxyPolicy, e.ProxyURL, revealSecrets); proxyDesc != "" {
		fmt.Fprintf(&b, " | **代理**: `%s`", proxyDesc)
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "- **耗时**: 总计 `%.1f ms`（DNS `%.1f ms` · TCP `%.1f ms` · TLS `%.1f ms` · TTFB `%.1f ms` · 传输 `%.1f ms` · 复用连接 `%v`）\n",
		e.Timing.TotalMs, e.Timing.DNSMs, e.Timing.TCPMs, e.Timing.TLSMs, e.Timing.TTFBMs, e.Timing.DownloadMs, e.Timing.ReusedConn)
	fmt.Fprintf(&b, "- **流量**: 请求 `%s` · 响应 `%s`", FormatBytes(e.ReqBytes), FormatBytes(e.RespBytes))
	if e.MetadataOnly {
		b.WriteString("（大包测速仅采集元数据）")
	}
	b.WriteString("\n")

	if len(e.ReqHeaders) > 0 {
		b.WriteString("\n#### Request Headers\n```http\n")
		writeHeaders(&b, e.ReqHeaders, revealSecrets)
		b.WriteString("```\n")
	}
	if e.ReqBody != "" {
		b.WriteString("\n#### Request Payload")
		if e.ReqTruncated {
			b.WriteString("（已截断至前 64KB）")
		}
		b.WriteString("\n```")
		if isJSONHint(e.ReqBody, e.ReqContentType) {
			b.WriteString("json")
		}
		b.WriteString("\n")
		safeReqBody := SanitizeBody(e.ReqBody, e.ReqContentType, revealSecrets)
		b.WriteString(PrettyBody(safeReqBody, e.ReqContentType))
		b.WriteString("\n```\n")
	}
	if len(e.RespHeaders) > 0 {
		b.WriteString("\n#### Response Headers\n```http\n")
		writeHeaders(&b, e.RespHeaders, revealSecrets)
		b.WriteString("```\n")
	}
	if e.RespBody != "" {
		b.WriteString("\n#### Response Body")
		if e.RespTruncated {
			b.WriteString("（已截断至前 64KB）")
		}
		b.WriteString("\n```")
		if isJSONHint(e.RespBody, e.RespContentType) {
			b.WriteString("json")
		}
		b.WriteString("\n")
		safeRespBody := SanitizeBody(e.RespBody, e.RespContentType, revealSecrets)
		b.WriteString(PrettyBody(safeRespBody, e.RespContentType))
		b.WriteString("\n```\n")
	} else if e.RespBinary {
		b.WriteString("\n#### Response Body\n- 二进制响应内容，已省略正文预览。\n")
	}
	return b.String()
}

// FormatProxyRoute 返回用于界面与诊断包展示的代理路径摘要（自动脱敏代理凭据）
func FormatProxyRoute(policy, proxyURL string, revealSecrets bool) string {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case ProxyPolicyDirect:
		return "直连 (direct)"
	case ProxyPolicyCustom:
		if strings.TrimSpace(proxyURL) != "" {
			return SanitizeURL(proxyURL, revealSecrets)
		}
		return "自定义代理"
	case ProxyPolicyEnv:
		return "环境代理 (env)"
	default:
		if strings.TrimSpace(proxyURL) != "" {
			return SanitizeURL(proxyURL, revealSecrets)
		}
		return ""
	}
}

// FormatBytes 将字节数格式化为紧凑可读字符串
func FormatBytes(n int64) string {
	if n < 0 {
		return "0 B"
	}
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024.0)
	default:
		return fmt.Sprintf("%.2f MB", float64(n)/(1024.0*1024.0))
	}
}

func writeHeaders(b *strings.Builder, h http.Header, revealSecrets bool) {
	for _, k := range sortedHeaderKeys(h) {
		for _, v := range h[k] {
			val := v
			if !revealSecrets {
				val = MaskHeaderValue(k, val)
			}
			fmt.Fprintf(b, "%s: %s\n", k, val)
		}
	}
}

func sortedHeaderKeys(h http.Header) []string {
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func isJSONHint(body, contentType string) bool {
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "json") {
		return true
	}
	t := strings.TrimSpace(body)
	return strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")
}

// FormatDetailTab 格式化网络调试停靠面板的单个详情页签（0=Headers, 1=Payload, 2=Response, 3=Timing）
func FormatDetailTab(e Entry, tab int, reveal bool, emptyText string) string {
	switch tab {
	case 0:
		var b strings.Builder
		for _, g := range []struct {
			t string
			h http.Header
		}{{"Response Headers", e.RespHeaders}, {"Request Headers", e.ReqHeaders}} {
			fmt.Fprintf(&b, "%s (%d)\n", g.t, len(g.h))
			for _, k := range sortedHeaderKeys(g.h) {
				for _, v := range g.h[k] {
					val := v
					if !reveal {
						val = MaskHeaderValue(k, v)
					}
					fmt.Fprintf(&b, "%s: %s\n", k, val)
				}
			}
		}
		return strings.TrimSpace(b.String())
	case 1, 2:
		body, ct := e.RespBody, e.RespContentType
		if tab == 1 {
			body, ct = e.ReqBody, e.ReqContentType
		}
		out := strings.TrimSpace(PrettyBody(SanitizeBody(body, ct, reveal), ct))
		if out == "" {
			return emptyText
		}
		return out
	default:
		t := e.Timing
		return fmt.Sprintf("DNS %.1fms · TCP %.1fms · TLS %.1fms · TTFB %.1fms · Total %.1fms", t.DNSMs, t.TCPMs, t.TLSMs, t.TTFBMs, t.TotalMs)
	}
}
