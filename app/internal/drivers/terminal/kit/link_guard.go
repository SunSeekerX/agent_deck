package termkit

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	"golang.org/x/net/idna"
)

// LinkRiskLevel 表示终端超链接或路径的安全风险等级。
type LinkRiskLevel int

const (
	LinkSafe LinkRiskLevel = iota
	LinkNeedsConfirm
	LinkBlocked
)

// String 返回便于日志与调试的可读风险等级名称。
func (r LinkRiskLevel) String() string {
	switch r {
	case LinkSafe:
		return "safe"
	case LinkNeedsConfirm:
		return "needs_confirm"
	case LinkBlocked:
		return "blocked"
	default:
		return "unknown"
	}
}

// LinkValidation 描述对终端超链接或本地路径完成安全校验后的结构化结果。
type LinkValidation struct {
	Raw         string
	Normalized  string
	Scheme      string
	IsLocalPath bool
	Risk        LinkRiskLevel
	ReasonCode  string // "remote_unc" | "relative_file_uri" | "executable_ext" | "untrusted_scheme" | "control_char" | ""
	IDNWarning  string
}

const (
	defaultExecutablePathExt = ".COM;.EXE;.BAT;.CMD;.VBS;.VBE;.JS;.JSE;.WSF;.WSH;.MSC;.PS1;.MSI"
	hoverLinkPreviewMaxRunes = 256
)

var defaultSafeLinkSchemes = []string{"http", "https", "mailto"}

// DetectIDNHomograph 使用 golang.org/x/net/idna 检测国际化域名（IDN）同形字风险：
// 当 idna.Lookup.ToASCII(host) 与原主机名不同（忽略纯 ASCII 大小写差异）时，
// 返回 Punycode 并排警示串 "xn--... (原始域名)"；纯 ASCII 或 IP 主机返回空串。
func DetectIDNHomograph(host string) string {
	h := strings.TrimSpace(host)
	if h == "" {
		return ""
	}
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		return ""
	}
	if splitHost, _, err := net.SplitHostPort(h); err == nil && splitHost != "" {
		h = splitHost
	}
	if net.ParseIP(h) != nil {
		return ""
	}

	ascii, err := idna.Lookup.ToASCII(h)
	if err == nil {
		if !strings.EqualFold(ascii, h) {
			return fmt.Sprintf("%s (%s)", ascii, h)
		}
		return ""
	}

	// 若包含非 ASCII 字符但 UTS #46 Lookup 校验报错，依然给出 Punycode / IDN 风险提示防止静默放行
	if containsNonASCII(h) {
		if ascii != "" && !strings.EqualFold(ascii, h) {
			return fmt.Sprintf("%s (%s)", ascii, h)
		}
		if puny, perr := idna.Punycode.ToASCII(h); perr == nil && puny != "" && !strings.EqualFold(puny, h) {
			return fmt.Sprintf("%s (%s)", puny, h)
		}
		return fmt.Sprintf("invalid-idn (%s)", h)
	}
	return ""
}

// ValidateTerminalLink 复刻 Windows Terminal 超链接安全围栏（TerminalPage.cpp:3258-3462）：
//  1. 拦截含 NUL 或 C0/DEL/C1 控制字符的链接（LinkBlocked / control_char）；
//  2. 拦截非 \\wsl$ / \\wsl.localhost 的远程 UNC 路径与远程 file:// 主机（LinkBlocked / remote_unc）；
//  3. 解码并校验 file:// URI，拒绝相对路径与目录穿越（LinkBlocked / relative_file_uri）；
//  4. 本地路径剥离末尾空格/点/斜杠（防 ShellExecuteW 后缀绕过）后比对 PATHEXT，命中可执行后缀需确认（LinkNeedsConfirm / executable_ext）；
//  5. http/https 域名执行 IDN 同形字 Punycode 检测；其余 scheme 对照白名单，未命中标为 LinkNeedsConfirm / untrusted_scheme。
func ValidateTerminalLink(raw string, safeSchemes []string, pathExtEnv string) LinkValidation {
	v := LinkValidation{Raw: raw}
	if hasLinkControlChar(raw) {
		v.Risk = LinkBlocked
		v.ReasonCode = "control_char"
		return v
	}

	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		v.Risk = LinkBlocked
		return v
	}
	v.Normalized = trimmed

	// 1. UNC 路径（\\host\share 或 //host/share）
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, `//`) {
		host := extractUNCHost(trimmed)
		if !isAllowedWSLUNCHost(host) {
			v.Risk = LinkBlocked
			v.ReasonCode = "remote_unc"
			return v
		}
		v.IsLocalPath = true
		return checkLocalExecutableRisk(v, trimmed, pathExtEnv)
	}

	// 2. Windows 盘符路径（C:\... 或 C:/...）必须在 URI scheme 解析前识别，避免盘符被误解析为 1 字符 scheme
	if isWindowsDrivePath(trimmed) {
		v.IsLocalPath = true
		return checkLocalExecutableRisk(v, trimmed, pathExtEnv)
	}

	// 3. POSIX 绝对路径（/...，// 已在上方按 UNC 处理）
	if strings.HasPrefix(trimmed, "/") {
		v.IsLocalPath = true
		return checkLocalExecutableRisk(v, trimmed, pathExtEnv)
	}

	// 4. URI scheme 解析
	if scheme, ok := extractURIScheme(trimmed); ok {
		// 单字符前缀（如 C:foo.exe）视为 Windows 驱动器相对路径而非 URI scheme
		if len(scheme) == 1 {
			v.IsLocalPath = true
			return checkLocalExecutableRisk(v, trimmed, pathExtEnv)
		}
		v.Scheme = scheme

		if scheme == "file" {
			return validateFileURILink(v, trimmed, pathExtEnv)
		}

		if scheme == "http" || scheme == "https" {
			u, err := url.Parse(trimmed)
			if err != nil || strings.TrimSpace(u.Hostname()) == "" {
				v.Risk = LinkBlocked
				return v
			}
			v.IDNWarning = DetectIDNHomograph(u.Hostname())
			if isSafeLinkScheme(scheme, safeSchemes) {
				v.Risk = LinkSafe
				return v
			}
			v.Risk = LinkNeedsConfirm
			v.ReasonCode = "untrusted_scheme"
			return v
		}

		if isSafeLinkScheme(scheme, safeSchemes) {
			v.Risk = LinkSafe
			return v
		}
		v.Risk = LinkNeedsConfirm
		v.ReasonCode = "untrusted_scheme"
		return v
	}

	// 5. 其余视为本地相对路径
	v.IsLocalPath = true
	return checkLocalExecutableRisk(v, trimmed, pathExtEnv)
}

// FormatHoverLinkPreview 为终端底部悬浮链接预览条清理控制字符、安全截断超长文本，并附带 IDN Punycode 警示。
func FormatHoverLinkPreview(raw string) (display string, idnWarning string) {
	cleaned := stripAllLinkControlChars(raw)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return "", ""
	}

	lower := strings.ToLower(cleaned)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		if u, err := url.Parse(cleaned); err == nil && strings.TrimSpace(u.Hostname()) != "" {
			idnWarning = DetectIDNHomograph(u.Hostname())
		}
	}

	display = truncateRunesSingleLine(cleaned, hoverLinkPreviewMaxRunes)
	return display, idnWarning
}

func validateFileURILink(v LinkValidation, trimmed string, pathExtEnv string) LinkValidation {
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, "file://") {
		v.Risk = LinkBlocked
		v.ReasonCode = "relative_file_uri"
		return v
	}

	rest := strings.ReplaceAll(trimmed[len("file://"):], `\`, "/")
	// 剥离 query 与 fragment，避免干扰路径与后缀检查
	if q := strings.IndexAny(rest, "?#"); q >= 0 {
		rest = rest[:q]
	}

	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		if rest != "" && !strings.EqualFold(rest, "localhost") && !isAllowedWSLUNCHost(rest) {
			v.Risk = LinkBlocked
			v.ReasonCode = "remote_unc"
			return v
		}
		v.Risk = LinkBlocked
		v.ReasonCode = "relative_file_uri"
		return v
	}

	rawHost := rest[:slash]
	rawPath := rest[slash:]

	host, err := url.PathUnescape(rawHost)
	if err != nil {
		v.Risk = LinkBlocked
		v.ReasonCode = "relative_file_uri"
		return v
	}
	decodedPath, err := url.PathUnescape(rawPath)
	if err != nil {
		v.Risk = LinkBlocked
		v.ReasonCode = "relative_file_uri"
		return v
	}
	if hasLinkControlChar(host) || hasLinkControlChar(decodedPath) {
		v.Risk = LinkBlocked
		v.ReasonCode = "control_char"
		return v
	}

	// 允许空主机与 localhost（本机），以及 wsl$ / wsl.localhost（本机 WSL）
	if host != "" && !strings.EqualFold(host, "localhost") {
		if !isAllowedWSLUNCHost(host) {
			v.Risk = LinkBlocked
			v.ReasonCode = "remote_unc"
			return v
		}
		if decodedPath == "" || decodedPath == "/" || hasRelativePathSegment(decodedPath) {
			v.Risk = LinkBlocked
			v.ReasonCode = "relative_file_uri"
			return v
		}
		localUNC := `\\` + host + strings.ReplaceAll(decodedPath, "/", `\`)
		v.IsLocalPath = true
		v.Normalized = localUNC
		return checkLocalExecutableRisk(v, localUNC, pathExtEnv)
	}

	if decodedPath == "" || decodedPath == "/" || !strings.HasPrefix(decodedPath, "/") || hasRelativePathSegment(decodedPath) {
		v.Risk = LinkBlocked
		v.ReasonCode = "relative_file_uri"
		return v
	}

	// 处理 /C:/path -> C:\path，同时拦截 /C:relative 形式的驱动器相对路径
	localPath := decodedPath
	if len(decodedPath) >= 3 && decodedPath[0] == '/' && isLinkASCIIAlpha(decodedPath[1]) && decodedPath[2] == ':' {
		winPart := decodedPath[1:]
		if len(winPart) == 2 || (winPart[2] != '/' && winPart[2] != '\\') {
			v.Risk = LinkBlocked
			v.ReasonCode = "relative_file_uri"
			return v
		}
		localPath = strings.ReplaceAll(winPart, "/", `\`)
	}

	v.IsLocalPath = true
	v.Normalized = localPath
	return checkLocalExecutableRisk(v, localPath, pathExtEnv)
}

func checkLocalExecutableRisk(v LinkValidation, path string, pathExtEnv string) LinkValidation {
	if isExecutablePath(path, resolveExecutableExtSet(pathExtEnv)) {
		v.Risk = LinkNeedsConfirm
		v.ReasonCode = "executable_ext"
		return v
	}
	v.Risk = LinkSafe
	return v
}

func resolveExecutableExtSet(pathExtEnv string) map[string]bool {
	set := make(map[string]bool, 16)
	addList := func(spec string) {
		for _, part := range strings.Split(spec, ";") {
			ext := strings.ToUpper(strings.TrimSpace(part))
			if ext == "" {
				continue
			}
			if !strings.HasPrefix(ext, ".") {
				ext = "." + ext
			}
			set[ext] = true
		}
	}

	if strings.TrimSpace(pathExtEnv) != "" {
		addList(pathExtEnv)
		return set
	}
	// 默认同时吸收当前系统 PATHEXT 与安全基线（确保 Windows 默认 PATHEXT 缺失 .PS1/.MSI 时仍受保护）
	addList(defaultExecutablePathExt)
	if envExt := strings.TrimSpace(os.Getenv("PATHEXT")); envExt != "" {
		addList(envExt)
	}
	return set
}

// isExecutablePath 先剥离末尾空格、制表符、点与斜杠（封堵 ShellExecuteW 后缀绕过），
// 同时剥离 NTFS Alternate Data Stream 冒号后缀，再比对可执行后缀集合。
func isExecutablePath(path string, extSet map[string]bool) bool {
	cleaned := strings.TrimRight(path, " \t./\\")
	if cleaned == "" {
		return false
	}
	lastSep := strings.LastIndexAny(cleaned, `/\`)
	base := cleaned[lastSep+1:]
	if colon := strings.IndexByte(base, ':'); colon >= 0 {
		base = strings.TrimRight(base[:colon], " \t.")
	}
	dot := strings.LastIndexByte(base, '.')
	if dot < 0 {
		return false
	}
	ext := strings.ToUpper(base[dot:])
	return extSet[ext]
}

func extractUNCHost(s string) string {
	norm := strings.ReplaceAll(s, `\`, "/")
	rest := strings.TrimPrefix(norm, "//")
	if rest == "" {
		return ""
	}
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		return rest[:slash]
	}
	return rest
}

func isAllowedWSLUNCHost(host string) bool {
	return strings.EqualFold(host, "wsl$") || strings.EqualFold(host, "wsl.localhost")
}

func isWindowsDrivePath(s string) bool {
	if len(s) < 2 || !isLinkASCIIAlpha(s[0]) || s[1] != ':' {
		return false
	}
	return len(s) == 2 || s[2] == '\\' || s[2] == '/'
}

func extractURIScheme(s string) (string, bool) {
	colon := strings.IndexByte(s, ':')
	if colon <= 0 {
		return "", false
	}
	if !isLinkASCIIAlpha(s[0]) {
		return "", false
	}
	for i := 1; i < colon; i++ {
		b := s[i]
		ok := isLinkASCIIAlpha(b) || (b >= '0' && b <= '9') || b == '+' || b == '-' || b == '.'
		if !ok {
			return "", false
		}
	}
	return strings.ToLower(s[:colon]), true
}

func isSafeLinkScheme(scheme string, safeSchemes []string) bool {
	list := safeSchemes
	if len(list) == 0 {
		list = defaultSafeLinkSchemes
	}
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), scheme) {
			return true
		}
	}
	return false
}

func hasRelativePathSegment(p string) bool {
	norm := strings.ReplaceAll(p, `\`, "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func hasLinkControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return true
		}
	}
	return false
}

func stripAllLinkControlChars(s string) string {
	if !hasLinkControlChar(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= 0x20 && !(r >= 0x7f && r <= 0x9f) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func truncateRunesSingleLine(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return s
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i] + "…"
		}
		count++
	}
	return s
}

func containsNonASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

func isLinkASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}
