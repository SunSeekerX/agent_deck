package applog

import (
	"fmt"
	"log/slog"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
)

// RedactedToken 标识被脱敏替换的敏感凭据占位符
const RedactedToken = "[REDACTED]"

var (
	rePEMBlock    = regexp.MustCompile(`(?s)-----BEGIN\s+[A-Z0-9 -]*PRIVATE KEY-----.*?-----END\s+[A-Z0-9 -]*PRIVATE KEY-----`)
	rePEMTrunc    = regexp.MustCompile(`-----BEGIN\s+[A-Z0-9 -]*PRIVATE KEY-----(?:\r?\n(?:Proc-Type:[^\r\n]*|DEK-Info:[^\r\n]*|[A-Za-z0-9+/=]{12,}|\s*))+`)
	reURLCreds    = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]{1,15}://[^/\s:@"'<>]+:)([^@\s"'<>]+)(@)`)
	reAuthHeader  = regexp.MustCompile(`(?i)(\b(?:proxy-)?authorization\s*[:=]\s*(?:bearer|basic|token|apikey|digest|oauth)\s+)([^\s"';,\r\n]+)`)
	reInlineAuth  = regexp.MustCompile(`(?i)\b((?:bearer|basic)\s+)([A-Za-z0-9._~+/=-]{8,})`)
	reKnownAPIKey = regexp.MustCompile(`\b(?:sk-(?:proj-|ant-[a-z0-9-]+|live-|test-|or-[a-z0-9-]+)?[A-Za-z0-9_-]{8,}|gsk_[A-Za-z0-9_-]{8,}|xai-[A-Za-z0-9_-]{8,}|gh[pousr]_[A-Za-z0-9]{8,}|github_pat_[A-Za-z0-9_]{12,}|AIza[0-9A-Za-z_-]{12,}|ya29\.[A-Za-z0-9_.-]{10,}|(?:AKIA|ASIA)[0-9A-Z]{16}|xox[baprs]-[0-9A-Za-z-]{10,}|glpat-[A-Za-z0-9_-]{10,}|hf_[A-Za-z0-9]{16,}|eyJ[A-Za-z0-9_-]{6,}\.eyJ[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_=-]{6,})`)
	reJSONSecret  = regexp.MustCompile(`(?i)("[a-z0-9_.-]*(?:password|passwd|passphrase|secret|api[_-]?key|apikey|access[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|id[_-]?token|session[_-]?token|upload[_-]?token|private[_-]?key|client[_-]?secret|authorization|proxy-authorization|cookie|set-cookie|credential|token)"\s*:\s*)"([^"\r\n]*)"`)
	reEqSecret    = regexp.MustCompile(`(?i)(\b[a-z0-9_.-]*(?:password|passwd|passphrase|secret|api[_-]?key|apikey|access[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|id[_-]?token|session[_-]?token|upload[_-]?token|private[_-]?key|client[_-]?secret|credential)\b\s*=\s*)(\[REDACTED\]|"[^"\r\n]*"|'[^'\r\n]*'|[^\s,;&|"')\]}]+)`)
	reColonSecret = regexp.MustCompile(`(?i)((?:^|[\s,{\[])(?:x-api-key|x-goog-api-key|x-auth-token|x-access-token|x-session-token|anthropic-api-key|openai-api-key|api[_-]?key|access[_-]?key|client[_-]?secret|auth[_-]?token|access[_-]?token|refresh[_-]?token|session[_-]?token|id[_-]?token|token|cookie|set-cookie|password|passwd|passphrase|secret|private[_-]?key|credential)\s*:\s*)(\[REDACTED\]|"[^"\r\n]*"|'[^'\r\n]*'|[^\s,;&|"')\]}]+)`)
	reCLISecret   = regexp.MustCompile(`(?i)((?:^|[\s;|&])--?(?:password|passwd|passphrase|secret|api-key|apikey|token)\s+)('[^']*'|"[^"]*"|[^\s;|&'"]+)`)
	reCurlUser    = regexp.MustCompile(`(?i)\b(curl\b[^\r\n;|&]*?\s+(?:-u|--user)\s+['"]?[^:\s'"]+:)([^'\s"|;&]+)`)
)

type redactHints struct {
	hasQuote       bool
	hasColon       bool
	hasEq          bool
	hasDash        bool
	hasUnderscore  bool
	hasDot         bool
	hasAt          bool
	hasSpace       bool
	hasUpperA      bool
	hasUnicodeFold bool
}

func scanRedactHints(s string) redactHints {
	var h redactHints
	maybeUnicodeFold := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			h.hasQuote = true
		case ':':
			h.hasColon = true
		case '=':
			h.hasEq = true
		case '-':
			h.hasDash = true
		case '_':
			h.hasUnderscore = true
		case '.':
			h.hasDot = true
		case '@':
			h.hasAt = true
		case ' ', '\t', '\n', '\r', '\f', '\v':
			h.hasSpace = true
		case 'A':
			h.hasUpperA = true
		case 0xC5, 0xE2:
			// U+017F (ſ -> s/S) 与 U+212A (K -> k/K) 是 Go RE2 (?i) 下仅有的折叠到 ASCII 字母的非 ASCII 码点
			maybeUnicodeFold = true
		}
	}
	if maybeUnicodeFold {
		h.hasUnicodeFold = strings.Contains(s, "\u017f") || strings.Contains(s, "\u212a")
	}
	return h
}

// containsFoldASCII 零分配判断 s 是否包含全小写 ASCII 关键字 lowerNeedle（忽略 ASCII 大小写）。
func containsFoldASCII(s, lowerNeedle string) bool {
	m := len(lowerNeedle)
	if m == 0 {
		return true
	}
	n := len(s)
	if m > n {
		return false
	}
	first := lowerNeedle[0]
	firstUpper := first
	if first >= 'a' && first <= 'z' {
		firstUpper = first - ('a' - 'A')
	}
	limit := n - m
	for i := 0; i <= limit; i++ {
		c := s[i]
		if c != first && c != firstUpper {
			continue
		}
		matched := true
		for j := 1; j < m; j++ {
			b := s[i+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != lowerNeedle[j] {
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

func hasKnownAPIKeyCandidate(s string, h redactHints) bool {
	if len(s) < 11 {
		return false
	}
	if h.hasDash {
		if strings.Contains(s, "sk-") || strings.Contains(s, "xai-") || strings.Contains(s, "glpat-") || strings.Contains(s, "xox") {
			return true
		}
	}
	if h.hasUnderscore {
		if strings.Contains(s, "gsk_") || strings.Contains(s, "hf_") || strings.Contains(s, "github_pat_") {
			return true
		}
		if strings.Contains(s, "gh") &&
			(strings.Contains(s, "ghp_") || strings.Contains(s, "gho_") || strings.Contains(s, "ghu_") || strings.Contains(s, "ghs_") || strings.Contains(s, "ghr_")) {
			return true
		}
	}
	if h.hasDot {
		if strings.Contains(s, "eyJ") || strings.Contains(s, "ya29.") {
			return true
		}
	}
	if h.hasUpperA {
		if strings.Contains(s, "AIza") || strings.Contains(s, "AKIA") || strings.Contains(s, "ASIA") {
			return true
		}
	}
	return false
}

func hasCLISecretKeyword(s string) bool {
	return containsFoldASCII(s, "pass") ||
		containsFoldASCII(s, "secret") ||
		containsFoldASCII(s, "key") ||
		containsFoldASCII(s, "token")
}

func hasEqSecretKeyword(s string) bool {
	return hasCLISecretKeyword(s) || containsFoldASCII(s, "cred")
}

func hasColonSecretKeyword(s string) bool {
	return hasEqSecretKeyword(s) || containsFoldASCII(s, "cookie")
}

func hasJSONSecretKeyword(s string) bool {
	return hasColonSecretKeyword(s) || containsFoldASCII(s, "auth")
}

// RedactString 彻底脱敏日志消息、堆栈或配置文本中的私钥、API Key、Bearer/JWT、URL 密码与敏感键值
func RedactString(raw string) string {
	if raw == "" {
		return ""
	}
	h := scanRedactHints(raw)
	s := raw
	if h.hasDash && strings.Contains(s, "PRIVATE KEY-----") {
		s = rePEMBlock.ReplaceAllString(s, RedactedToken)
		s = rePEMTrunc.ReplaceAllString(s, RedactedToken)
	}
	if h.hasColon && h.hasAt && strings.Contains(s, "://") {
		s = reURLCreds.ReplaceAllString(s, "${1}"+RedactedToken+"${3}")
	}
	if (h.hasColon || h.hasEq) && (h.hasUnicodeFold || containsFoldASCII(s, "authorization")) {
		s = replaceGroup2(reAuthHeader, s)
	}
	if len(s) >= 14 && h.hasSpace && (h.hasUnicodeFold || containsFoldASCII(s, "bearer") || containsFoldASCII(s, "basic")) {
		s = replaceGroup2(reInlineAuth, s)
	}
	if hasKnownAPIKeyCandidate(s, h) {
		s = reKnownAPIKey.ReplaceAllString(s, RedactedToken)
	}
	if h.hasQuote && h.hasColon && (h.hasUnicodeFold || hasJSONSecretKeyword(s)) {
		s = replaceJSONSecret(s)
	}
	if h.hasEq && (h.hasUnicodeFold || hasEqSecretKeyword(s)) {
		s = replaceGroup2(reEqSecret, s)
	}
	if h.hasColon && (h.hasUnicodeFold || hasColonSecretKeyword(s)) {
		s = replaceGroup2(reColonSecret, s)
	}
	if h.hasDash && h.hasSpace && (h.hasUnicodeFold || hasCLISecretKeyword(s)) {
		s = replaceGroup2(reCLISecret, s)
	}
	if h.hasDash && h.hasColon && h.hasSpace && (h.hasUnicodeFold || containsFoldASCII(s, "curl")) {
		s = replaceGroup2(reCurlUser, s)
	}
	return s
}

func replaceJSONSecret(src string) string {
	idxs := reJSONSecret.FindAllStringSubmatchIndex(src, -1)
	if len(idxs) == 0 {
		return src
	}
	var b strings.Builder
	last := 0
	modified := false
	for _, loc := range idxs {
		if len(loc) < 6 || loc[2] < 0 || loc[4] < 0 {
			continue
		}
		g2 := strings.TrimSpace(src[loc[4]:loc[5]])
		if g2 == "" || g2 == RedactedToken {
			continue
		}
		g1 := src[loc[2]:loc[3]]
		keyPart := g1
		if colon := strings.IndexByte(g1, ':'); colon >= 0 {
			keyPart = g1[:colon]
		}
		keyName := strings.Trim(keyPart, " \t\"")
		if !IsSensitiveKey(keyName) {
			continue
		}
		if !modified {
			b.Grow(len(src))
			modified = true
		}
		b.WriteString(src[last:loc[0]])
		b.WriteString(g1)
		b.WriteByte('"')
		b.WriteString(RedactedToken)
		b.WriteByte('"')
		last = loc[1]
	}
	if !modified {
		return src
	}
	b.WriteString(src[last:])
	return b.String()
}

func replaceGroup2(re *regexp.Regexp, src string) string {
	idxs := re.FindAllStringSubmatchIndex(src, -1)
	if len(idxs) == 0 {
		return src
	}
	var b strings.Builder
	last := 0
	modified := false
	for _, loc := range idxs {
		if len(loc) < 6 || loc[2] < 0 || loc[4] < 0 {
			continue
		}
		g2 := src[loc[4]:loc[5]]
		val := strings.Trim(strings.TrimSpace(g2), `"'`)
		if val == "" || val == RedactedToken {
			continue
		}
		if !modified {
			b.Grow(len(src))
			modified = true
		}
		b.WriteString(src[last:loc[0]])
		b.WriteString(src[loc[2]:loc[3]])
		if strings.HasPrefix(g2, `"`) && strings.HasSuffix(g2, `"`) {
			b.WriteByte('"')
			b.WriteString(RedactedToken)
			b.WriteByte('"')
		} else if strings.HasPrefix(g2, `'`) && strings.HasSuffix(g2, `'`) {
			b.WriteByte('\'')
			b.WriteString(RedactedToken)
			b.WriteByte('\'')
		} else {
			b.WriteString(RedactedToken)
		}
		last = loc[1]
	}
	if !modified {
		return src
	}
	b.WriteString(src[last:])
	return b.String()
}

// IsSensitiveKey 判断结构化日志属性键名是否代表凭据或密钥，同时放行 Token 计数字段（如 input_tokens）
func IsSensitiveKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	if k == "" {
		return false
	}
	// 放行模型 Token 用量统计指标，避免误伤排障数据
	if k == "tokens" || strings.HasSuffix(k, "_tokens") || strings.HasSuffix(k, "tokens") ||
		strings.Contains(k, "token_count") || strings.Contains(k, "token_usage") ||
		k == "max_tokens" || k == "context_tokens" {
		if !strings.Contains(k, "access") && !strings.Contains(k, "refresh") &&
			!strings.Contains(k, "auth") && !strings.Contains(k, "session") &&
			!strings.Contains(k, "secret") {
			return false
		}
	}
	switch k {
	case "authorization", "proxy_authorization", "proxy-authorization",
		"api_key", "apikey", "api-key", "x-api-key", "x_api_key",
		"x-goog-api-key", "anthropic-api-key", "openai-api-key",
		"cookie", "set-cookie", "set_cookie",
		"token", "auth_token", "access_token", "refresh_token", "id_token", "upload_token", "session_token",
		"password", "passwd", "passphrase", "secret", "client_secret", "private_key", "credential", "credentials":
		return true
	}
	for _, needle := range []string{
		"password", "passwd", "passphrase", "secret", "api_key", "apikey", "api-key",
		"private_key", "private-key", "authorization", "cookie", "credential", "bearer",
	} {
		if strings.Contains(k, needle) {
			return true
		}
	}
	if strings.Contains(k, "token") {
		return true
	}
	return false
}

// RedactAttr 对单条 slog 属性进行递归键名感知与值文本脱敏（覆盖嵌套 map / struct / slice / pointer / LogValuer）
func RedactAttr(a slog.Attr) slog.Attr {
	a.Value = a.Value.Resolve()
	if a.Key != "" && IsSensitiveKey(a.Key) {
		if a.Value.Kind() == slog.KindString && strings.TrimSpace(a.Value.String()) == "" {
			return a
		}
		return slog.String(a.Key, RedactedToken)
	}
	switch a.Value.Kind() {
	case slog.KindString:
		return slog.String(a.Key, RedactString(a.Value.String()))
	case slog.KindGroup:
		attrs := a.Value.Group()
		out := make([]any, 0, len(attrs))
		for _, sub := range attrs {
			out = append(out, RedactAttr(sub))
		}
		return slog.Group(a.Key, out...)
	case slog.KindAny:
		v := a.Value.Any()
		if v == nil {
			return a
		}
		return slog.String(a.Key, RedactValue(v))
	default:
		return a
	}
}

// RedactValue 对任意嵌套 Go 值（map / struct / slice / pointer / error / Stringer）执行递归敏感键脱敏并格式化为安全文本
func RedactValue(v any) string {
	if v == nil {
		return ""
	}
	return redactReflectValue(reflect.ValueOf(v), 0, map[uintptr]bool{})
}

const (
	maxRedactDepth      = 8
	maxRedactCollection = 64
)

func redactReflectValue(rv reflect.Value, depth int, seen map[uintptr]bool) string {
	if !rv.IsValid() {
		return "<nil>"
	}
	if depth > maxRedactDepth {
		return "[...]"
	}

	// 解包接口与指针，带环引用保护
	for rv.Kind() == reflect.Interface || rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return "<nil>"
		}
		if rv.Kind() == reflect.Pointer {
			ptr := rv.Pointer()
			if ptr != 0 {
				if seen[ptr] {
					return "[cycle]"
				}
				seen[ptr] = true
				defer delete(seen, ptr)
			}
			if rv.CanInterface() {
				if out, ok := redactWellKnownInterface(rv.Interface(), depth, seen); ok {
					return out
				}
			}
		}
		rv = rv.Elem()
	}

	if rv.CanInterface() {
		if out, ok := redactWellKnownInterface(rv.Interface(), depth, seen); ok {
			return out
		}
	}

	switch rv.Kind() {
	case reflect.String:
		return RedactString(rv.String())
	case reflect.Bool:
		if rv.Bool() {
			return "true"
		}
		return "false"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return fmt.Sprintf("%d", rv.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return fmt.Sprintf("%d", rv.Uint())
	case reflect.Float32, reflect.Float64:
		return fmt.Sprintf("%g", rv.Float())
	case reflect.Slice:
		if rv.IsNil() {
			return "[]"
		}
		if rv.Type().Elem().Kind() == reflect.Uint8 && rv.CanInterface() {
			if b, ok := rv.Interface().([]byte); ok {
				return RedactString(string(b))
			}
		}
		if ptr := rv.Pointer(); ptr != 0 {
			if seen[ptr] {
				return "[cycle]"
			}
			seen[ptr] = true
			defer delete(seen, ptr)
		}
		return redactSequence(rv, depth, seen)
	case reflect.Array:
		return redactSequence(rv, depth, seen)
	case reflect.Map:
		if rv.IsNil() {
			return "map[]"
		}
		if ptr := rv.Pointer(); ptr != 0 {
			if seen[ptr] {
				return "map[cycle]"
			}
			seen[ptr] = true
			defer delete(seen, ptr)
		}
		type kvPair struct {
			keyStr string
			valStr string
		}
		mapKeys := rv.MapKeys()
		pairs := make([]kvPair, 0, len(mapKeys))
		for _, mk := range mapKeys {
			ks := redactReflectValue(mk, depth+1, seen)
			mv := rv.MapIndex(mk)
			var vs string
			if IsSensitiveKey(ks) {
				if isEmptyStringValue(mv) {
					vs = ""
				} else {
					vs = RedactedToken
				}
			} else {
				vs = redactReflectValue(mv, depth+1, seen)
			}
			pairs = append(pairs, kvPair{keyStr: ks, valStr: vs})
		}
		sort.Slice(pairs, func(i, j int) bool { return pairs[i].keyStr < pairs[j].keyStr })
		var b strings.Builder
		b.WriteString("map[")
		for i, p := range pairs {
			if i >= maxRedactCollection {
				b.WriteString(" ...")
				break
			}
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(p.keyStr)
			b.WriteByte(':')
			b.WriteString(p.valStr)
		}
		b.WriteByte(']')
		return b.String()
	case reflect.Struct:
		rt := rv.Type()
		var b strings.Builder
		b.WriteByte('{')
		for i := 0; i < rt.NumField(); i++ {
			sf := rt.Field(i)
			fv := rv.Field(i)
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(sf.Name)
			b.WriteByte(':')
			if isSensitiveStructField(sf) {
				if isEmptyStringValue(fv) {
					b.WriteString("")
				} else {
					b.WriteString(RedactedToken)
				}
				continue
			}
			b.WriteString(redactReflectValue(fv, depth+1, seen))
		}
		b.WriteByte('}')
		return b.String()
	default:
		if rv.CanInterface() {
			return RedactString(fmt.Sprint(rv.Interface()))
		}
		return "<" + rv.Kind().String() + ">"
	}
}

func redactWellKnownInterface(v any, depth int, seen map[uintptr]bool) (string, bool) {
	if lv, ok := v.(slog.LogValuer); ok {
		val := lv.LogValue().Resolve()
		if val.Kind() == slog.KindGroup {
			attrs := val.Group()
			parts := make([]string, 0, len(attrs))
			for _, sub := range attrs {
				ra := RedactAttr(sub)
				parts = append(parts, ra.Key+":"+ra.Value.String())
			}
			return "{" + strings.Join(parts, " ") + "}", true
		}
		if val.Kind() == slog.KindString {
			return RedactString(val.String()), true
		}
		return redactReflectValue(reflect.ValueOf(val.Any()), depth+1, seen), true
	}
	if err, ok := v.(error); ok {
		return RedactString(err.Error()), true
	}
	if t, ok := v.(time.Time); ok {
		return t.UTC().Format(time.RFC3339), true
	}
	if d, ok := v.(time.Duration); ok {
		return d.String(), true
	}
	if s, ok := v.(fmt.Stringer); ok {
		rv := reflect.ValueOf(v)
		for rv.Kind() == reflect.Pointer && !rv.IsNil() {
			rv = rv.Elem()
		}
		if rv.Kind() != reflect.Map && rv.Kind() != reflect.Slice {
			return RedactString(s.String()), true
		}
	}
	return "", false
}

func redactSequence(rv reflect.Value, depth int, seen map[uintptr]bool) string {
	n := rv.Len()
	limit := min(n, maxRedactCollection)
	var b strings.Builder
	b.WriteByte('[')
	for i := 0; i < limit; i++ {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(redactReflectValue(rv.Index(i), depth+1, seen))
	}
	if n > limit {
		b.WriteString(" ...")
	}
	b.WriteByte(']')
	return b.String()
}

func isSensitiveStructField(sf reflect.StructField) bool {
	if IsSensitiveKey(sf.Name) {
		return true
	}
	for _, tagKey := range []string{"json", "toml", "yaml"} {
		if tag := sf.Tag.Get(tagKey); tag != "" && tag != "-" {
			name := strings.Split(tag, ",")[0]
			if IsSensitiveKey(name) {
				return true
			}
		}
	}
	return false
}

func isEmptyStringValue(rv reflect.Value) bool {
	for rv.Kind() == reflect.Interface || rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return false
		}
		rv = rv.Elem()
	}
	return rv.Kind() == reflect.String && strings.TrimSpace(rv.String()) == ""
}
