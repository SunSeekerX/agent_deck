package termkit

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"agent_deck/internal/kit/fuzzy"
)

const (
	// MaxWindowCommandHistory 是单窗口持久化命令历史上限（200 条）。
	MaxWindowCommandHistory = DefaultCommandHistoryLimit
	// MaxDirCommandHistory 是单目录聚合命令历史上限。
	MaxDirCommandHistory = 120
	// MaxTrackedHistoryDirs 是目录级命令历史最多保留的目录数（LRU 淘汰）。
	MaxTrackedHistoryDirs = 128
	// maxNativeHistoryTailBytes 是读取本机原生 Shell 历史文件时的最大尾部读取字节数（512 KiB）。
	maxNativeHistoryTailBytes = 512 * 1024
	// maxNativeHistoryEntries 是从原生历史文件最多解析的命令条数。
	maxNativeHistoryEntries = 800
	// nativeHistoryCacheTTL 是原生 Shell 历史文件只读缓存有效期。
	nativeHistoryCacheTTL = 30 * time.Second
	// staleSeedFileAge 是种子临时文件的兜底清理过期阈值。
	staleSeedFileAge = 10 * time.Minute
)

// HistoryScope 标识历史命令条目的来源层级。
type HistoryScope string

const (
	HistoryScopeAll    HistoryScope = "all"
	HistoryScopeWindow HistoryScope = "window"
	HistoryScopeDir    HistoryScope = "dir"
	HistoryScopeGlobal HistoryScope = "global"
)

// CommandHistoryEntry 描述一条可用于持久化与三层检索的终端命令记录。
type CommandHistoryEntry struct {
	Command     string `json:"command"`
	WorkDir     string `json:"workDir,omitempty"`
	ShellFamily string `json:"shellFamily,omitempty"`
	ExitCode    *int   `json:"exitCode,omitempty"`
	LastUsedAt  int64  `json:"lastUsedAt,omitempty"`
}

// RankedCommandHistoryItem 是三层加权模糊匹配后的单条展示结果。
type RankedCommandHistoryItem struct {
	Entry     CommandHistoryEntry
	Scope     HistoryScope
	Score     int
	Positions []int
}

// CommandHistoryQuery 描述一次终端历史命令模糊检索的输入上下文。
type CommandHistoryQuery struct {
	Query         string
	ScopeFilter   HistoryScope
	WindowMarks   []CommandMark
	DirEntries    []CommandHistoryEntry
	GlobalEntries []CommandHistoryEntry
	Limit         int
}

// CommandHistorySearchResult 汇总三层分组计数与最终排序结果。
type CommandHistorySearchResult struct {
	Items       []RankedCommandHistoryItem
	WindowCount int
	DirCount    int
	GlobalCount int
	TotalCount  int
}

var (
	secretRefRe = regexp.MustCompile(`(?i)^(?:\$(?:env:)?[a-z_][a-z_0-9]*|\$\{(?:env:)?[a-z_][a-z_0-9]*\}|%[a-z_][a-z_0-9]*%)$`)
	// 匹配环境变量或键值赋值中的显式敏感键名（支持单引号、双引号与无引号值，并覆盖独立 TOKEN/SECRET/PASSWORD/API_KEY 等形式）。
	sensitiveAssignRe = regexp.MustCompile(`(?i)(?:^|[\s;&|(,'"])(?:export\s+|set\s+|\$(?:(?:env|global|script|local|private):)?)?[a-z0-9_]*(?:password|passwd|secret|token|api_?key|access_?key|private_?key|secret_?key|client_?secret|credential)\s*=\s*(?:'([^']*)'|"([^"]*)"|([^\s;&|)'"]+))`)
	// 匹配命令行显式凭据参数（如 --password="xxx" / --api-key='xxx' / --token xxx）。
	sensitiveFlagRe = regexp.MustCompile(`(?i)(?:^|\s)-{1,2}(?:password|passwd|secret|secret-key|api-key|apikey|token|access-token|auth-token|refresh-token|client-secret|bearer|private-key)(?:=|\s+)(?:'([^']*)'|"([^"]*)"|([^\s;&|)'"]+))`)
	// 匹配高熵云/AI/代码托管平台 Token 前缀（严格区分大小写以防误伤普通路径词如 asia）。
	sensitivePrefixRe = regexp.MustCompile(`(?:^|[\s="'` + "`" + `,:;({\[])(?:sk-[A-Za-z0-9_-]{12,}|sk_(?:live|test)_[A-Za-z0-9]{10,}|pk_(?:live|test)_[A-Za-z0-9]{10,}|gh[pousr]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{16,}|glpat-[A-Za-z0-9_-]{12,}|xox[bpa]-[A-Za-z0-9-]{12,}|(?:AKIA|ASIA)[A-Z0-9]{12,}|AIza[0-9A-Za-z_-]{20,}|ya29\.[0-9A-Za-z_-]{16,})`)
	// 匹配 Authorization: Bearer / Basic 或裸 Bearer JWT。
	sensitiveAuthRe = regexp.MustCompile(`(?i)(?:authorization\s*:\s*(?:bearer|basic)\s+\S+|bearer\s+eyJ[A-Za-z0-9_.-]{12,})`)
	// 匹配嵌入账号密码的 URL（scheme://user:pass@host）。
	sensitiveURLCredRe = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s/@:]+:[^\s/@]+@[^\s/]+`)
	// 匹配 curl -u / --user user:pass 明文基础认证。
	sensitiveCurlUserRe = regexp.MustCompile(`(?i)(?:^|[\s;&|(])curl\b[^\n]*?\s(?:-u|--user)(?:=|\s+)(?:'([^'\s:]+:[^'\s]+)'|"([^"\s:]+:[^"\s]+)"|([^\s:]+:[^\s]+))`)
)

// IsSensitiveCommand 判断一条命令是否应被隐私守卫过滤（不落盘、不回注、不暴露给全局面板）：
//   - 空串、前导空白（遵循 Shell HISTCONTROL=ignorespace 约定）或超长串直接跳过；
//   - 先经零分配字节/关键词门控再走正则，确保热路径低开销，同时避免误伤普通开发命令。
func IsSensitiveCommand(raw string) bool {
	if raw == "" || len(raw) > maxCapturedCommandBytes {
		return true
	}
	if strings.TrimLeftFunc(raw, unicode.IsSpace) != raw || !utf8.ValidString(raw) || HasUnsafeHistoryControl(raw) {
		return true
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return true
	}

	// 1. 私钥 PEM 块快速拦截
	if strings.Contains(trimmed, "-----BEGIN ") {
		return true
	}

	// 2. 嵌入 URL 凭据（先用字节门控 :// 和 @）
	if strings.Contains(trimmed, "://") && strings.IndexByte(trimmed, '@') >= 0 {
		if sensitiveURLCredRe.MatchString(trimmed) {
			return true
		}
	}

	// 3. 已知云/AI/Git 平台 Token 前缀（字节快速预检：覆盖含 -/_. 的前缀以及纯字母数字的 AKIA/ASIA/AIza）
	if strings.ContainsAny(trimmed, "-_.") ||
		strings.Contains(trimmed, "AKIA") ||
		strings.Contains(trimmed, "ASIA") ||
		strings.Contains(trimmed, "AIza") {
		if sensitivePrefixRe.MatchString(trimmed) {
			return true
		}
	}

	lower := strings.ToLower(trimmed)

	// 4. Authorization / Bearer JWT
	if strings.Contains(lower, "authorization") || strings.Contains(lower, "bearer ") {
		if sensitiveAuthRe.MatchString(trimmed) {
			return true
		}
	}

	// 5. 环境变量或键值敏感赋值（必须含 '=' 且含敏感词根）
	if strings.IndexByte(lower, '=') >= 0 && hasSensitiveKeyword(lower) {
		for _, m := range sensitiveAssignRe.FindAllStringSubmatch(trimmed, -1) {
			if m[1] != "" || isLiteralSecretValue(firstCapturedGroup(m)) {
				return true
			}
		}
	}

	// 6. 命令行显式敏感参数（必须含 "--" 且含敏感词根）
	if strings.Contains(lower, "-") && hasSensitiveKeyword(lower) {
		for _, m := range sensitiveFlagRe.FindAllStringSubmatch(trimmed, -1) {
			if m[1] != "" || isLiteralSecretValue(firstCapturedGroup(m)) {
				return true
			}
		}
	}

	// 7. curl -u / --user user:password
	if strings.Contains(lower, "curl") && strings.IndexByte(trimmed, ':') >= 0 {
		for _, m := range sensitiveCurlUserRe.FindAllStringSubmatch(trimmed, -1) {
			if val := firstCapturedGroup(m); val != "" {
				if _, pass, ok := strings.Cut(val, ":"); ok && (m[1] != "" || isLiteralSecretValue(pass)) {
					return true
				}
			}
		}
	}

	return false
}

func isSafeDisplayIdent(s string) bool {
	if len(s) == 0 || len(s) > 48 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isLetter && !isDigit && c != '_' {
			return false
		}
	}
	return true
}

// CommandAfterPrompt 只剥离可识别的提示符，保留用户输入的前导空白。
func CommandAfterPrompt(line string) (string, bool) {
	if prefix, rest, ok := strings.Cut(line, ">"); ok {
		switch {
		case strings.HasPrefix(prefix, "PS ") || strings.EqualFold(prefix, "PS"):
			return strings.TrimPrefix(rest, " "), true
		case len(prefix) >= 2 && prefix[1] == ':' || strings.HasPrefix(prefix, `\\`):
			return rest, true
		}
	}
	// 取最左侧的提示符，避免把命令里的重定向或注释当作命令起点。
	start, end := len(line), 0
	for _, sep := range []string{"$ ", "# ", "% ", "> ", "❯ ", "➜ ", "λ "} {
		if i := strings.Index(line, sep); i >= 0 && i < start {
			start, end = i, i+len(sep)
		}
	}
	if end == 0 || strings.ContainsAny(line[:start], " \t") {
		return "", false
	}
	return line[end:], true
}

// RedactSensitiveCommandDisplay 对包含凭据或敏感参数的命令做脱敏展示：
// 当整条命令为前导空白隐私命令、单 token 密钥/含账密 URL、私钥 PEM 或首 token 本身疑似凭据时，
// 返回 "***" 绝不回显原始凭据；仅在首 token 明确为普通短命令名或安全环境变量键名时保留前缀。
func RedactSensitiveCommandDisplay(raw string) string {
	if raw == "" {
		return ""
	}
	// 前导空白遵循 Shell HISTCONTROL=ignorespace 约定，直接全量遮蔽。
	if strings.TrimLeftFunc(raw, unicode.IsSpace) != raw {
		if strings.TrimSpace(raw) == "" {
			return ""
		}
		return "***"
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !IsSensitiveCommand(s) {
		return s
	}
	if strings.Contains(s, "-----BEGIN ") {
		return "***"
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return "***"
	}
	head := fields[0]
	if strings.ContainsRune(head, '=') {
		if k, _, ok := strings.Cut(head, "="); ok && isSafeDisplayIdent(k) && !IsSensitiveCommand(k) {
			return k + "=***"
		}
		return "***"
	}
	if len(fields) == 1 {
		return "***"
	}
	if IsSensitiveCommand(head) || strings.Contains(head, "://") || strings.ContainsAny(head, "@:") || len(head) > 32 {
		return "***"
	}
	return head + " ***"
}

func firstCapturedGroup(groups []string) string {
	for i := 1; i < len(groups); i++ {
		if groups[i] != "" {
			return groups[i]
		}
	}
	return ""
}

func hasSensitiveKeyword(lower string) bool {
	return strings.Contains(lower, "pass") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "token") ||
		strings.Contains(lower, "key") ||
		strings.Contains(lower, "bearer") ||
		strings.Contains(lower, "credential")
}

// DetectDangerousCommand 检测常见高危破坏性命令（供主终端与代码工作台共享的高危执行确认守卫）。
func DetectDangerousCommand(cmd string) (ruleID, pattern string, dangerous bool) {
	low := strings.ToLower(strings.Join(strings.Fields(cmd), " "))
	if low == "" {
		return "", "", false
	}
	patterns := []struct {
		id  string
		sub string
	}{
		{"rm-rf", "rm -rf"},
		{"rm-fr", "rm -fr"},
		{"git-reset-hard", "git reset --hard"},
		{"git-clean-fdx", "git clean -fdx"},
		{"sql-drop-table", "drop table"},
		{"sql-drop-schema", "drop schema"},
		{"sql-drop-database", "drop database"},
		{"sql-truncate-table", "truncate table"},
		{"ps-remove-force", "remove-item -recurse -force"},
		{"cmd-del-force", "del /f /s /q"},
		{"cmd-rd-force", "rd /s /q"},
		{"cmd-rmdir-force", "rmdir /s /q"},
		{"disk-mkfs", "mkfs."},
		{"disk-dd", "dd if="},
		{"sys-shutdown", "shutdown "},
		{"sys-reboot", "reboot"},
		{"chmod-777-root", "chmod -r 777 /"},
	}
	for _, p := range patterns {
		if strings.Contains(low, p.sub) {
			return p.id, p.sub, true
		}
	}
	return "", "", false
}

// isLiteralSecretValue 排除空引号与环境变量引用（如 $TOKEN / ${API_KEY} / %SECRET%），仅拦截真实字面凭据。
func isLiteralSecretValue(rawVal string) bool {
	v := strings.Trim(strings.TrimSpace(rawVal), `"'`)
	if v == "" {
		return false
	}
	return !secretRefRe.MatchString(v)
}

// HasUnsafeHistoryControl rejects key sequences, editor controls and non-text bytes.
func HasUnsafeHistoryControl(s string) bool {
	for _, ch := range s {
		if ch != '\n' && ch != '\r' && ch != '\t' && unicode.IsControl(ch) {
			return true
		}
	}
	return false
}

// SanitizeWindowCommands 对窗口命令列表执行隐私过滤、按最新出现去重并保留从旧到新顺序（上限 limit）。
func SanitizeWindowCommands(cmds []string, limit int) []string {
	if len(cmds) == 0 {
		return nil
	}
	if limit <= 0 {
		limit = MaxWindowCommandHistory
	}
	// 反向扫描以“最后一次执行胜出”去重，然后反转回旧 -> 新顺序。
	seen := make(map[string]struct{}, min(len(cmds), limit))
	rev := make([]string, 0, min(len(cmds), limit))
	for i := len(cmds) - 1; i >= 0; i-- {
		raw := cmds[i]
		if raw == "" || raw[0] == ' ' || raw[0] == '\t' {
			continue
		}
		clean := normalizeExplicitCommand(raw)
		if clean == "" || IsSensitiveCommand(clean) {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		rev = append(rev, clean)
		if len(rev) >= limit {
			break
		}
	}
	if len(rev) == 0 {
		return nil
	}
	for l, r := 0, len(rev)-1; l < r; l, r = l+1, r-1 {
		rev[l], rev[r] = rev[r], rev[l]
	}
	return rev
}

// WriteShellHistorySeedFile 为恢复的交互式终端生成一次性 0600 历史种子文件与配套环境变量：
//   - PowerShell 5.1/7：每行一条 Base64-UTF8，免疫系统代码页差异并完整保真多行命令与中文；
//   - WSL Bash/Zsh 与 Git Bash：UTF-8 单行纯文本（自动跳过含原始换行符的多行命令，防止 history -r 裂行）；
//   - WSL 自动附加 WSLENV=AGENT_DECK_HIST_SEED/p 由 wsl.exe 原生转换路径；
//   - CMD 无法原生注入 doskey 历史，直接返回空不创建临时文件。
func WriteShellHistorySeedFile(tempDir, shellFamily string, isWSL bool, paneID string, cmds []string) (string, map[string]string, error) {
	cleaned := SanitizeWindowCommands(cmds, MaxWindowCommandHistory)
	if len(cleaned) == 0 {
		return "", nil, nil
	}

	fam := strings.ToLower(strings.TrimSpace(shellFamily))
	isPowerShell := !isWSL && (fam == "pwsh" || fam == "powershell")
	isPOSIX := isWSL || fam == "bash" || fam == "zsh"
	if !isPowerShell && !isPOSIX {
		return "", nil, nil
	}

	var buf bytes.Buffer
	written := 0
	for _, cmd := range cleaned {
		if isPowerShell {
			buf.WriteString(base64.StdEncoding.EncodeToString([]byte(cmd)))
			buf.WriteByte('\n')
			written++
			continue
		}
		// POSIX history -r / fc -R 在通用脚本中按行读取，跳过包含内部换行的命令避免产生残缺半行。
		if strings.ContainsAny(cmd, "\r\n") {
			continue
		}
		buf.WriteString(cmd)
		buf.WriteByte('\n')
		written++
	}
	if written == 0 {
		return "", nil, nil
	}

	dir := strings.TrimSpace(tempDir)
	if dir == "" {
		dir = os.TempDir()
	}
	seedDir := filepath.Join(dir, "hist_seeds")
	if err := os.MkdirAll(seedDir, 0o700); err != nil {
		return "", nil, err
	}
	if info, err := os.Lstat(seedDir); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", nil, fmt.Errorf("invalid history seed directory %q", seedDir)
	}
	if err := RestrictPathToCurrentUser(seedDir); err != nil {
		return "", nil, err
	}
	pruneStaleHistorySeedFiles(seedDir, time.Now())

	safeID := sanitizeHistoryFileSlug(paneID)
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", nil, err
	}
	fileName := fmt.Sprintf("hist_seed_%s_%x.txt", safeID, nonce)
	target := filepath.Join(seedDir, fileName)
	if err := writeBytesAtomicMode(target, buf.Bytes(), 0o600); err != nil {
		return "", nil, err
	}
	if err := RestrictPathToCurrentUser(target); err != nil {
		_ = os.Remove(target)
		return "", nil, err
	}

	extra := map[string]string{
		"AGENT_DECK_HIST_SEED": target,
	}
	if isWSL {
		extra["WSLENV"] = "AGENT_DECK_HIST_SEED/p"
	} else if fam == "bash" {
		// Git Bash (MSYS2) 下正斜杠路径最稳妥。
		extra["AGENT_DECK_HIST_SEED"] = filepath.ToSlash(target)
	}
	return target, extra, nil
}

// PruneHistorySeedFiles 主动清理临时目录中残留或过期的历史种子文件（供启动/退出收尾调用）。
func PruneHistorySeedFiles(tempDir string) {
	dir := strings.TrimSpace(tempDir)
	if dir == "" {
		dir = os.TempDir()
	}
	pruneStaleHistorySeedFiles(filepath.Join(dir, "hist_seeds"), time.Now())
}

func pruneStaleHistorySeedFiles(seedDir string, now time.Time) {
	entries, err := os.ReadDir(seedDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "hist_seed_") || (!strings.HasSuffix(name, ".txt") && !strings.HasSuffix(name, ".txt.zsh")) {
			continue
		}
		info, ierr := entry.Info()
		if ierr == nil && now.Sub(info.ModTime()) > staleSeedFileAge {
			_ = os.Remove(filepath.Join(seedDir, name))
		}
	}
}

func sanitizeHistoryFileSlug(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "pane"
	}
	var b strings.Builder
	b.Grow(min(len(s), 32))
	for i := 0; i < len(s) && b.Len() < 32; i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "pane"
	}
	return b.String()
}

func writeBytesAtomicMode(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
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
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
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

// NormalizeHistoryDirKey 将 Windows 盘符路径、WSL /mnt/<drive> 路径与 WSL UNC 路径规范化为统一的目录索引键：
//   - Windows 盘符路径与 /mnt/<drive>/... 跨环境共享同一项目目录键（如 d:/code/foo）；
//   - WSL 原生 Linux 路径保留发行版命名空间（wsl:<distro>:/home/...），防止不同发行版同路径串扰；
//   - 自动剥离 PowerShell 可能携带的外层单/双引号。
func NormalizeHistoryDirKey(raw string) string {
	return NormalizeHistoryDirKeyWithEnv(raw, false, "")
}

// NormalizeHistoryDirKeyWithEnv 在已知是否 WSL 及其发行版名称的上下文中规范化目录键。
func NormalizeHistoryDirKeyWithEnv(raw string, isWSL bool, distro string) string {
	s := strings.Trim(strings.TrimSpace(raw), `"'`)
	if s == "" {
		return ""
	}
	// 已经带 wsl:<distro>: 命名空间的既有落盘键直接归一化返回
	if strings.HasPrefix(strings.ToLower(s), "wsl:") {
		rest := s[4:]
		if idx := strings.IndexByte(rest, ':'); idx > 0 {
			d := strings.ToLower(strings.TrimSpace(rest[:idx]))
			p := strings.ReplaceAll(strings.TrimSpace(rest[idx+1:]), `\`, "/")
			for strings.HasSuffix(p, "/") && len(p) > 1 {
				p = strings.TrimSuffix(p, "/")
			}
			if d != "" && p != "" {
				return "wsl:" + d + ":" + p
			}
		}
	}

	slash := strings.ReplaceAll(s, `\`, "/")
	for strings.HasSuffix(slash, "/") && len(slash) > 1 {
		// 保留盘符根（如 C:/）
		if len(slash) == 3 && isASCIIAlphaByte(slash[0]) && slash[1] == ':' {
			break
		}
		slash = strings.TrimSuffix(slash, "/")
	}

	// 1. WSL /mnt/<drive>/... -> <drive>:/...
	if len(slash) >= 6 && strings.HasPrefix(strings.ToLower(slash), "/mnt/") && isASCIIAlphaByte(slash[5]) {
		if len(slash) == 6 {
			return strings.ToLower(string(slash[5])) + ":/"
		}
		if slash[6] == '/' {
			return strings.ToLower(string(slash[5])) + ":" + strings.ToLower(slash[6:])
		}
	}

	// 2. Git Bash /c/... -> c:/...（仅非 WSL 环境转换，避免把 WSL 根目录误判为盘符）
	if !isWSL && len(slash) >= 2 && slash[0] == '/' && isASCIIAlphaByte(slash[1]) && (len(slash) == 2 || slash[2] == '/') {
		if len(slash) == 2 {
			return strings.ToLower(string(slash[1])) + ":/"
		}
		return strings.ToLower(string(slash[1])) + ":" + strings.ToLower(slash[2:])
	}

	// 3. Windows 盘符路径 D:/code/... -> d:/code/...
	if len(slash) >= 2 && isASCIIAlphaByte(slash[0]) && slash[1] == ':' {
		if len(slash) == 2 {
			return strings.ToLower(slash) + "/"
		}
		return strings.ToLower(slash)
	}

	// 4. WSL UNC //wsl.localhost/<distro>/... 或 //wsl$/<distro>/...
	low := strings.ToLower(slash)
	for _, pfx := range []string{"//wsl.localhost/", "//wsl$/"} {
		if strings.HasPrefix(low, pfx) {
			rest := slash[len(pfx):]
			if idx := strings.IndexByte(rest, '/'); idx > 0 {
				uncDistro := strings.ToLower(strings.TrimSpace(rest[:idx]))
				unixPath := rest[idx:]
				for strings.HasSuffix(unixPath, "/") && len(unixPath) > 1 {
					unixPath = strings.TrimSuffix(unixPath, "/")
				}
				if strings.HasPrefix(strings.ToLower(unixPath), "/mnt/") {
					return NormalizeHistoryDirKeyWithEnv(unixPath, true, uncDistro)
				}
				if uncDistro != "" {
					return "wsl:" + uncDistro + ":" + unixPath
				}
				return unixPath
			}
		}
	}

	// 5. WSL 内部原生 Linux 路径按发行版隔离
	if isWSL && strings.HasPrefix(slash, "/") {
		if d := strings.ToLower(strings.TrimSpace(distro)); d != "" {
			return "wsl:" + d + ":" + slash
		}
	}

	return slash
}

type persistedCommandHistoryDoc struct {
	Version int                              `json:"version"`
	SavedAt time.Time                        `json:"savedAt"`
	ByDir   map[string][]CommandHistoryEntry `json:"byDir,omitempty"`
}

// CommandHistoryStore 持久化维护按目录聚合的终端命令历史（供「同目录历史」与跨窗口历史回溯）。
// 使用独立 saveMu + 单调代际号 gen/savedGen 保证异步保存与退出同步保存严格串行、零旧快照回覆盖。
type CommandHistoryStore struct {
	path     string
	mu       sync.RWMutex
	saveMu   sync.Mutex
	byDir    map[string][]CommandHistoryEntry
	gen      uint64
	savedGen uint64
	loadErr  error // protected by saveMu
}

// NewCommandHistoryStore 创建指向 stateDir/terminal_command_history.json 的命令历史存储并加载既有数据。
func NewCommandHistoryStore(stateDir string) *CommandHistoryStore {
	return NewCommandHistoryStoreWithFilename(stateDir, "terminal_command_history.json")
}

// NewCommandHistoryStoreWithFilename 创建指向 stateDir/<filename> 的独立命令历史存储并加载既有数据（避免跨模块写冲突）。
func NewCommandHistoryStoreWithFilename(stateDir, filename string) *CommandHistoryStore {
	dir := strings.TrimSpace(stateDir)
	name := strings.TrimSpace(filename)
	if name == "" {
		name = "terminal_command_history.json"
	}
	st := &CommandHistoryStore{
		byDir: make(map[string][]CommandHistoryEntry),
	}
	if dir != "" {
		st.path = filepath.Join(dir, name)
		st.loadErr = st.loadLocked()
	}
	return st
}

// Path 返回持久化文件路径。
func (s *CommandHistoryStore) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// Load 从磁盘读取历史索引；文件不存在时视为空索引不报错。
func (s *CommandHistoryStore) Load() error {
	if s == nil || s.path == "" {
		return nil
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	s.loadErr = s.loadLocked()
	return s.loadErr
}

func (s *CommandHistoryStore) loadLocked() error {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var doc persistedCommandHistoryDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	if doc.Version != 1 || doc.ByDir == nil {
		return fmt.Errorf("invalid command history document %q", s.path)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byDir == nil {
		s.byDir = make(map[string][]CommandHistoryEntry)
	}
	for k, list := range doc.ByDir {
		normKey := NormalizeHistoryDirKey(k)
		if normKey == "" || len(list) == 0 {
			continue
		}
		filtered := append([]CommandHistoryEntry(nil), s.byDir[normKey]...)
		seen := make(map[string]bool, len(filtered))
		for _, cur := range filtered {
			seen[cur.Command] = true
		}
		for _, item := range list {
			if !seen[item.Command] && !IsSensitiveCommand(item.Command) {
				seen[item.Command] = true
				filtered = append(filtered, item)
			}
		}
		if len(filtered) > MaxDirCommandHistory {
			filtered = filtered[:MaxDirCommandHistory]
		}
		if len(filtered) > 0 {
			s.byDir[normKey] = filtered
		}
	}
	return nil
}

// Record 将一条已执行的安全命令记录到对应目录历史中（最新置前并去重），提权或敏感命令自动跳过。
func (s *CommandHistoryStore) Record(workDir, shellFamily string, mark CommandMark, elevated bool) bool {
	return s.RecordWithEnv(workDir, shellFamily, false, "", mark, elevated)
}

// RecordWithEnv 在携带 WSL 发行版上下文的情况下记录目录命令历史（确保不同 WSL 发行版同路径互不串扰）。
func (s *CommandHistoryStore) RecordWithEnv(workDir, shellFamily string, isWSL bool, distro string, mark CommandMark, elevated bool) bool {
	if s == nil || elevated || mark.memoryOnly {
		return false
	}
	cmd := normalizeExplicitCommand(mark.Command)
	if cmd == "" || IsSensitiveCommand(cmd) {
		return false
	}
	dirKey := NormalizeHistoryDirKeyWithEnv(workDir, isWSL, distro)
	if dirKey == "" {
		dirKey = "__default__"
	}
	ts := mark.FinishedAt.UnixMilli()
	if ts <= 0 {
		ts = mark.StartedAt.UnixMilli()
	}
	if ts <= 0 {
		ts = time.Now().UnixMilli()
	}
	entry := CommandHistoryEntry{
		Command:     cmd,
		WorkDir:     strings.Trim(strings.TrimSpace(workDir), `"'`),
		ShellFamily: strings.ToLower(strings.TrimSpace(shellFamily)),
		LastUsedAt:  ts,
	}
	if mark.ExitCode != nil {
		c := *mark.ExitCode
		entry.ExitCode = &c
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byDir == nil {
		s.byDir = make(map[string][]CommandHistoryEntry)
	}
	prev := s.byDir[dirKey]
	next := make([]CommandHistoryEntry, 0, min(len(prev)+1, MaxDirCommandHistory))
	next = append(next, entry)
	for _, old := range prev {
		if old.Command == cmd {
			continue
		}
		next = append(next, old)
		if len(next) >= MaxDirCommandHistory {
			break
		}
	}
	s.byDir[dirKey] = next
	s.trimDirsLocked()
	s.gen++
	return true
}

func (s *CommandHistoryStore) trimDirsLocked() {
	if len(s.byDir) <= MaxTrackedHistoryDirs {
		return
	}
	type dirStamp struct {
		key string
		ts  int64
	}
	stamps := make([]dirStamp, 0, len(s.byDir))
	for k, list := range s.byDir {
		var latest int64
		if len(list) > 0 {
			latest = list[0].LastUsedAt
		}
		stamps = append(stamps, dirStamp{key: k, ts: latest})
	}
	sort.Slice(stamps, func(i, j int) bool {
		return stamps[i].ts > stamps[j].ts
	})
	for i := MaxTrackedHistoryDirs; i < len(stamps); i++ {
		delete(s.byDir, stamps[i].key)
	}
}

// Dirty 返回内存索引是否存在尚未落盘的变更。
func (s *CommandHistoryStore) Dirty() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.gen > s.savedGen
}

// SaveIfDirty 串行化原子落盘（供周期异步保存与退出同步刷盘共用）：
// 若后台写盘正在进行，同步调用会排队等待并落盘最新代际，绝不会提前返回或被旧快照回覆盖。
func (s *CommandHistoryStore) SaveIfDirty() error {
	if s == nil || s.path == "" {
		return nil
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()

	if s.loadErr != nil {
		s.loadErr = s.loadLocked()
		if s.loadErr != nil {
			return fmt.Errorf("load command history before saving: %w", s.loadErr)
		}
	}
	s.mu.RLock()
	if s.gen <= s.savedGen {
		s.mu.RUnlock()
		return nil
	}
	snapGen := s.gen
	snapshot := make(map[string][]CommandHistoryEntry, len(s.byDir))
	for k, list := range s.byDir {
		cp := make([]CommandHistoryEntry, len(list))
		for i, item := range list {
			if item.ExitCode != nil {
				c := *item.ExitCode
				item.ExitCode = &c
			}
			cp[i] = item
		}
		snapshot[k] = cp
	}
	s.mu.RUnlock()

	doc := persistedCommandHistoryDoc{
		Version: 1,
		SavedAt: time.Now().UTC(),
		ByDir:   snapshot,
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := writeBytesAtomic(s.path, raw); err != nil {
		return err
	}
	s.mu.Lock()
	if snapGen > s.savedGen {
		s.savedGen = snapGen
	}
	s.mu.Unlock()
	return nil
}

// DirEntries 返回与 workDir 同目录的历史命令副本（按最新优先）。
func (s *CommandHistoryStore) DirEntries(workDir string) []CommandHistoryEntry {
	return s.DirEntriesWithEnv(workDir, false, "")
}

// DirEntriesWithEnv 在携带 WSL 发行版上下文的情况下返回同目录历史命令副本。
func (s *CommandHistoryStore) DirEntriesWithEnv(workDir string, isWSL bool, distro string) []CommandHistoryEntry {
	if s == nil {
		return nil
	}
	dirKey := NormalizeHistoryDirKeyWithEnv(workDir, isWSL, distro)
	if dirKey == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.byDir[dirKey]
	if len(list) == 0 {
		return nil
	}
	out := make([]CommandHistoryEntry, len(list))
	copy(out, list)
	return out
}

// GlobalEntries 汇总全部目录中的历史命令（按最近使用时间降序并去重）。
func (s *CommandHistoryStore) GlobalEntries(limit int) []CommandHistoryEntry {
	if s == nil {
		return nil
	}
	if limit <= 0 {
		limit = maxNativeHistoryEntries
	}
	s.mu.RLock()
	all := make([]CommandHistoryEntry, 0, len(s.byDir)*8)
	for _, list := range s.byDir {
		all = append(all, list...)
	}
	s.mu.RUnlock()
	if len(all) == 0 {
		return nil
	}
	sort.SliceStable(all, func(i, j int) bool {
		return all[i].LastUsedAt > all[j].LastUsedAt
	})
	seen := make(map[string]struct{}, min(len(all), limit))
	out := make([]CommandHistoryEntry, 0, min(len(all), limit))
	for _, item := range all {
		if _, dup := seen[item.Command]; dup {
			continue
		}
		seen[item.Command] = struct{}{}
		out = append(out, item)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// Clear 清空内存与磁盘上的目录命令历史索引。
func (s *CommandHistoryStore) Clear() error {
	if s == nil {
		return nil
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	s.mu.Lock()
	s.byDir = make(map[string][]CommandHistoryEntry)
	s.loadErr = nil
	s.savedGen = s.gen
	path := s.path
	s.mu.Unlock()
	if path != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// NativeShellHistoryOptions 描述异步只读扫描本机原生 Shell 历史文件所需的目标环境信息。
type NativeShellHistoryOptions struct {
	ShellFamily string
	IsWSL       bool
	WSLDistro   string
	WSLHomeDir  string // 如 \\wsl.localhost\Ubuntu-24.04\home\ssx
	AppDataDir  string // 可选覆盖 %APPDATA%（单测用）
	UserHomeDir string // 可选覆盖 %USERPROFILE% / $HOME（单测用）
}

type wslShellCacheItem struct {
	family    string
	fetchedAt time.Time
}

var wslShellDetectCache struct {
	mu    sync.Mutex
	items map[string]wslShellCacheItem
}

// DetectWSLShellFamily 零子进程探测目标 WSL 发行版当前用户的默认登录 Shell（zsh / bash），
// 优先读取 \\wsl.localhost\<distro>\etc\passwd 按家目录精确匹配，失败时按历史文件存在性与修改时间回退。
func DetectWSLShellFamily(distro, wslHome string) string {
	home := strings.TrimSpace(wslHome)
	d := strings.TrimSpace(distro)
	cacheKey := strings.ToLower(d) + "|" + strings.ToLower(home)
	if cacheKey == "|" {
		return "bash"
	}
	now := time.Now()
	wslShellDetectCache.mu.Lock()
	if cached, ok := wslShellDetectCache.items[cacheKey]; ok && now.Sub(cached.fetchedAt) < 60*time.Second {
		fam := cached.family
		wslShellDetectCache.mu.Unlock()
		return fam
	}
	wslShellDetectCache.mu.Unlock()

	detected := detectWSLShellFamilyUncached(d, home)
	wslShellDetectCache.mu.Lock()
	if wslShellDetectCache.items == nil {
		wslShellDetectCache.items = make(map[string]wslShellCacheItem)
	}
	if len(wslShellDetectCache.items) > 32 {
		wslShellDetectCache.items = make(map[string]wslShellCacheItem)
	}
	wslShellDetectCache.items[cacheKey] = wslShellCacheItem{family: detected, fetchedAt: now}
	wslShellDetectCache.mu.Unlock()
	return detected
}

func detectWSLShellFamilyUncached(distro, wslHome string) string {
	// 1. 尝试从 \\wsl.localhost\<distro>\etc\passwd（或基于 wslHome 推断出的根路径）解析登录 Shell
	var passwdPath string
	var unixHome string
	slashHome := strings.ReplaceAll(wslHome, `\`, "/")
	lowHome := strings.ToLower(slashHome)
	for _, pfx := range []string{"//wsl.localhost/", "//wsl$/"} {
		if strings.HasPrefix(lowHome, pfx) {
			rest := slashHome[len(pfx):]
			if idx := strings.IndexByte(rest, '/'); idx > 0 {
				if distro == "" {
					distro = rest[:idx]
				}
				unixHome = strings.TrimRight(rest[idx:], "/")
				passwdPath = filepath.Join(filepath.FromSlash(slashHome[:len(pfx)+idx]), "etc", "passwd")
			}
			break
		}
	}
	if passwdPath == "" && distro != "" {
		passwdPath = filepath.Join(`\\wsl.localhost`, distro, "etc", "passwd")
	}
	if passwdPath != "" && unixHome != "" {
		if raw, err := os.ReadFile(passwdPath); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				parts := strings.Split(strings.TrimSpace(line), ":")
				if len(parts) < 7 {
					continue
				}
				if strings.TrimRight(parts[5], "/") == unixHome {
					base := strings.ToLower(filepath.Base(strings.TrimSpace(parts[6])))
					if base == "zsh" {
						return "zsh"
					}
					if base == "bash" {
						return "bash"
					}
				}
			}
		}
	}
	// 2. 回退：比较家目录 .zsh_history 与 .bash_history 存在性与修改时间
	if wslHome != "" {
		zshInfo, zErr := os.Stat(filepath.Join(wslHome, ".zsh_history"))
		bashInfo, bErr := os.Stat(filepath.Join(wslHome, ".bash_history"))
		if zErr == nil && !zshInfo.IsDir() {
			if bErr != nil || zshInfo.ModTime().After(bashInfo.ModTime()) {
				return "zsh"
			}
		}
	}
	return "bash"
}

type nativeHistoryCacheItem struct {
	modTime   time.Time
	size      int64
	fetchedAt time.Time
	entries   []CommandHistoryEntry
}

var nativeHistoryCache struct {
	mu    sync.Mutex
	items map[string]nativeHistoryCacheItem
}

// ReadNativeShellHistory 在后台协程安全地只读采样对应 Shell 的原生全局历史文件（有界尾读 512 KiB + 30s 缓存），
// 严禁在 UI Render 线程调用。
func ReadNativeShellHistory(opts NativeShellHistoryOptions) []CommandHistoryEntry {
	type histTarget struct {
		path   string
		format string // psreadline | bash | zsh
		family string
	}
	var targets []histTarget
	fam := strings.ToLower(strings.TrimSpace(opts.ShellFamily))

	if opts.IsWSL {
		home := strings.TrimSpace(opts.WSLHomeDir)
		if home != "" {
			if fam == "" || fam == "wsl" || fam == "bash" {
				// WSL Profile 往往以 wsl.exe 为程序，ShellFamily 默认落入 bash；按发行版真实登录 Shell 自动纠正。
				if detected := DetectWSLShellFamily(opts.WSLDistro, home); detected == "zsh" && fam != "zsh" {
					fam = "zsh"
				}
			}
			if fam == "zsh" {
				targets = append(targets,
					histTarget{path: filepath.Join(home, ".zsh_history"), format: "zsh", family: "zsh"},
					histTarget{path: filepath.Join(home, ".bash_history"), format: "bash", family: "bash"},
				)
			} else {
				targets = append(targets,
					histTarget{path: filepath.Join(home, ".bash_history"), format: "bash", family: "bash"},
					histTarget{path: filepath.Join(home, ".zsh_history"), format: "zsh", family: "zsh"},
				)
			}
		}
	} else {
		appData := strings.TrimSpace(opts.AppDataDir)
		if appData == "" {
			appData = strings.TrimSpace(os.Getenv("APPDATA"))
		}
		userHome := strings.TrimSpace(opts.UserHomeDir)
		if userHome == "" {
			if h, err := os.UserHomeDir(); err == nil {
				userHome = h
			}
		}
		psPath := ""
		if appData != "" {
			psPath = filepath.Join(appData, "Microsoft", "Windows", "PowerShell", "PSReadLine", "ConsoleHost_history.txt")
		}
		bashPath := ""
		if userHome != "" {
			bashPath = filepath.Join(userHome, ".bash_history")
		}
		switch fam {
		case "bash", "zsh":
			if bashPath != "" {
				targets = append(targets, histTarget{path: bashPath, format: "bash", family: "bash"})
			}
			if psPath != "" {
				targets = append(targets, histTarget{path: psPath, format: "psreadline", family: "pwsh"})
			}
		default:
			if psPath != "" {
				targets = append(targets, histTarget{path: psPath, format: "psreadline", family: "pwsh"})
			}
			if bashPath != "" {
				targets = append(targets, histTarget{path: bashPath, format: "bash", family: "bash"})
			}
		}
	}

	seen := make(map[string]struct{}, 128)
	out := make([]CommandHistoryEntry, 0, 128)
	for _, tgt := range targets {
		entries := readNativeHistoryFileCached(tgt.path, tgt.format, tgt.family)
		for _, e := range entries {
			if _, dup := seen[e.Command]; dup {
				continue
			}
			seen[e.Command] = struct{}{}
			out = append(out, e)
			if len(out) >= maxNativeHistoryEntries {
				return out
			}
		}
	}
	return out
}

func readNativeHistoryFileCached(path, format, family string) []CommandHistoryEntry {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return nil
	}
	now := time.Now()
	cacheKey := format + "|" + path

	nativeHistoryCache.mu.Lock()
	if cached, ok := nativeHistoryCache.items[cacheKey]; ok &&
		cached.size == info.Size() &&
		cached.modTime.Equal(info.ModTime()) &&
		now.Sub(cached.fetchedAt) < nativeHistoryCacheTTL {
		res := append([]CommandHistoryEntry(nil), cached.entries...)
		nativeHistoryCache.mu.Unlock()
		return res
	}
	nativeHistoryCache.mu.Unlock()

	raw, err := readFileTailBounded(path, maxNativeHistoryTailBytes)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var parsed []CommandHistoryEntry
	switch format {
	case "psreadline":
		parsed = parsePSReadLineHistory(raw, family)
	case "zsh":
		parsed = parseZshHistory(raw, family)
	default:
		parsed = parseBashHistory(raw, family)
	}

	nativeHistoryCache.mu.Lock()
	if nativeHistoryCache.items == nil {
		nativeHistoryCache.items = make(map[string]nativeHistoryCacheItem)
	}
	if len(nativeHistoryCache.items) > 32 {
		nativeHistoryCache.items = make(map[string]nativeHistoryCacheItem)
	}
	nativeHistoryCache.items[cacheKey] = nativeHistoryCacheItem{
		modTime:   info.ModTime(),
		size:      info.Size(),
		fetchedAt: now,
		entries:   append([]CommandHistoryEntry(nil), parsed...),
	}
	nativeHistoryCache.mu.Unlock()
	return parsed
}

func readFileTailBounded(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	truncated := false
	if size > maxBytes {
		if _, err := f.Seek(size-maxBytes, io.SeekStart); err != nil {
			return nil, err
		}
		truncated = true
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return nil, err
	}
	if truncated {
		// 丢弃截断产生的首行残片
		nl := bytes.IndexByte(raw, '\n')
		if nl < 0 {
			return nil, nil
		}
		raw = raw[nl+1:]
	}
	return raw, nil
}

// parsePSReadLineHistory 解析 PSReadLine ConsoleHost_history.txt（含尾反引号 ` 多行续行），返回最新优先且去重的列表。
func parsePSReadLineHistory(raw []byte, family string) []CommandHistoryEntry {
	raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	var commands []string
	var cur strings.Builder
	for _, line := range lines {
		if cur.Len() > 0 {
			cur.WriteByte('\n')
		}
		if strings.HasSuffix(line, "`") {
			cur.WriteString(strings.TrimSuffix(line, "`"))
			continue
		}
		cur.WriteString(line)
		cmd := cur.String()
		cur.Reset()
		if cmd != "" {
			commands = append(commands, cmd)
		}
	}
	if cur.Len() > 0 {
		commands = append(commands, cur.String())
	}
	return reverseDedupeNativeCommands(commands, nil, family)
}

// parseBashHistory 解析 ~/.bash_history（支持 HISTTIMEFORMAT #<unix> 时间戳与 lithist 多行命令归并），返回最新优先且去重的列表。
func parseBashHistory(raw []byte, family string) []CommandHistoryEntry {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	// 检测是否包含 HISTTIMEFORMAT 时间戳标记；若包含，则相邻时间戳之间的多行属于同一条 lithist 命令。
	hasTimestamps := false
	for _, line := range lines {
		if _, ok := parseBashHistTimestamp(line); ok {
			hasTimestamps = true
			break
		}
	}
	commands := make([]string, 0, len(lines))
	timestamps := make([]int64, 0, len(lines))
	if hasTimestamps {
		var cur strings.Builder
		var curTS int64
		flush := func() {
			if cur.Len() > 0 {
				commands = append(commands, cur.String())
				timestamps = append(timestamps, curTS)
				cur.Reset()
			}
			curTS = 0
		}
		for _, line := range lines {
			if ts, ok := parseBashHistTimestamp(line); ok {
				flush()
				curTS = ts
				continue
			}
			if curTS == 0 {
				if line != "" {
					commands = append(commands, line)
					timestamps = append(timestamps, 0)
				}
				continue
			}
			if cur.Len() == 0 && line == "" {
				continue
			}
			if cur.Len() > 0 {
				cur.WriteByte('\n')
			}
			cur.WriteString(line)
		}
		flush()
		return reverseDedupeNativeCommands(commands, timestamps, family)
	}

	for _, line := range lines {
		if line == "" {
			continue
		}
		commands = append(commands, line)
		timestamps = append(timestamps, 0)
	}
	return reverseDedupeNativeCommands(commands, timestamps, family)
}

func parseBashHistTimestamp(line string) (int64, bool) {
	if len(line) < 11 || line[0] != '#' {
		return 0, false
	}
	s := strings.TrimSpace(line[1:])
	if len(s) < 10 || len(s) > 13 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	ts, err := strconv.ParseInt(s, 10, 64)
	if err != nil || ts < 1_000_000_000 {
		return 0, false
	}
	return ts * 1000, true
}

// parseZshHistory 解析 ~/.zsh_history（支持 EXTENDED_HISTORY `: <ts>:<dur>;<cmd>`、反斜杠续行与 Zsh Metafy 编码）。
func parseZshHistory(raw []byte, family string) []CommandHistoryEntry {
	unmeta := unmetaZshBytes(raw)
	lines := strings.Split(strings.ReplaceAll(string(unmeta), "\r\n", "\n"), "\n")
	var commands []string
	var timestamps []int64
	var cur strings.Builder
	var curTS int64
	inMulti := false

	flush := func() {
		if cur.Len() == 0 {
			inMulti = false
			curTS = 0
			return
		}
		commands = append(commands, cur.String())
		timestamps = append(timestamps, curTS)
		cur.Reset()
		curTS = 0
		inMulti = false
	}

	for _, line := range lines {
		if !inMulti {
			if strings.HasPrefix(line, ": ") {
				if semi := strings.IndexByte(line, ';'); semi > 2 {
					meta := line[2:semi]
					if colon := strings.IndexByte(meta, ':'); colon > 0 {
						if ts, err := strconv.ParseInt(strings.TrimSpace(meta[:colon]), 10, 64); err == nil && ts > 0 {
							curTS = ts * 1000
						}
					}
					line = line[semi+1:]
				}
			}
		} else {
			cur.WriteByte('\n')
		}
		if strings.HasSuffix(line, `\`) && !strings.HasSuffix(line, `\\`) {
			cur.WriteString(line[:len(line)-1])
			inMulti = true
			continue
		}
		cur.WriteString(line)
		flush()
	}
	flush()
	return reverseDedupeNativeCommands(commands, timestamps, family)
}

func unmetaZshBytes(raw []byte) []byte {
	if bytes.IndexByte(raw, 0x83) < 0 {
		return raw
	}
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == 0x83 && i+1 < len(raw) {
			out = append(out, raw[i+1]^0x20)
			i++
			continue
		}
		out = append(out, raw[i])
	}
	return out
}

func reverseDedupeNativeCommands(commands []string, timestamps []int64, family string) []CommandHistoryEntry {
	seen := make(map[string]struct{}, min(len(commands), maxNativeHistoryEntries))
	out := make([]CommandHistoryEntry, 0, min(len(commands), maxNativeHistoryEntries))
	for i := len(commands) - 1; i >= 0; i-- {
		raw := commands[i]
		if raw == "" || raw[0] == ' ' || raw[0] == '\t' {
			continue
		}
		clean := normalizeExplicitCommand(raw)
		if clean == "" || IsSensitiveCommand(clean) {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		var ts int64
		if i < len(timestamps) {
			ts = timestamps[i]
		}
		out = append(out, CommandHistoryEntry{
			Command:     clean,
			ShellFamily: family,
			LastUsedAt:  ts,
		})
		if len(out) >= maxNativeHistoryEntries {
			break
		}
	}
	return out
}

// RankTerminalCommandHistory 按「本窗口历史 -> 同目录历史 -> 全局历史」三层严格优先级执行去重与模糊检索。
func RankTerminalCommandHistory(req CommandHistoryQuery) CommandHistorySearchResult {
	limit := req.Limit
	if limit <= 0 {
		limit = 200
	}
	filter := req.ScopeFilter
	if filter == "" {
		filter = HistoryScopeAll
	}

	type scopedCandidate struct {
		entry CommandHistoryEntry
		scope HistoryScope
		tier  int // 0=window, 1=dir, 2=global
	}

	seen := make(map[string]struct{}, len(req.WindowMarks)+len(req.DirEntries)+len(req.GlobalEntries))
	candidates := make([]scopedCandidate, 0, len(req.WindowMarks)+len(req.DirEntries)+len(req.GlobalEntries))
	var res CommandHistorySearchResult

	// 1. 本窗口历史（从新到旧，最高优先级）
	for i := len(req.WindowMarks) - 1; i >= 0; i-- {
		m := req.WindowMarks[i]
		cmd := normalizeExplicitCommand(m.Command)
		if cmd == "" || IsSensitiveCommand(cmd) {
			continue
		}
		if _, dup := seen[cmd]; dup {
			continue
		}
		seen[cmd] = struct{}{}
		ts := m.FinishedAt.UnixMilli()
		if ts <= 0 {
			ts = m.StartedAt.UnixMilli()
		}
		e := CommandHistoryEntry{
			Command:    cmd,
			LastUsedAt: ts,
		}
		if m.ExitCode != nil {
			c := *m.ExitCode
			e.ExitCode = &c
		}
		res.WindowCount++
		if filter == HistoryScopeAll || filter == HistoryScopeWindow {
			candidates = append(candidates, scopedCandidate{entry: e, scope: HistoryScopeWindow, tier: 0})
		}
	}

	// 2. 同目录历史（去重后第二优先级）
	for _, d := range req.DirEntries {
		cmd := normalizeExplicitCommand(d.Command)
		if cmd == "" || IsSensitiveCommand(cmd) {
			continue
		}
		if _, dup := seen[cmd]; dup {
			continue
		}
		seen[cmd] = struct{}{}
		d.Command = cmd
		res.DirCount++
		if filter == HistoryScopeAll || filter == HistoryScopeDir {
			candidates = append(candidates, scopedCandidate{entry: d, scope: HistoryScopeDir, tier: 1})
		}
	}

	// 3. 全局历史（去重后第三优先级）
	for _, g := range req.GlobalEntries {
		cmd := normalizeExplicitCommand(g.Command)
		if cmd == "" || IsSensitiveCommand(cmd) {
			continue
		}
		if _, dup := seen[cmd]; dup {
			continue
		}
		seen[cmd] = struct{}{}
		g.Command = cmd
		res.GlobalCount++
		if filter == HistoryScopeAll || filter == HistoryScopeGlobal {
			candidates = append(candidates, scopedCandidate{entry: g, scope: HistoryScopeGlobal, tier: 2})
		}
	}

	res.TotalCount = res.WindowCount + res.DirCount + res.GlobalCount
	query := strings.TrimSpace(req.Query)
	if query == "" {
		if len(candidates) > limit {
			candidates = candidates[:limit]
		}
		res.Items = make([]RankedCommandHistoryItem, len(candidates))
		for i, c := range candidates {
			res.Items[i] = RankedCommandHistoryItem{
				Entry: c.entry,
				Scope: c.scope,
			}
		}
		return res
	}

	ranked := fuzzy.Rank(query, candidates, func(c scopedCandidate) string {
		return c.entry.Command
	})
	// 严格保持三层优先级：本窗口命中始终排在同目录之前、同目录始终排在全局之前；层内按模糊匹配分与原始近序排列。
	sort.SliceStable(ranked, func(i, j int) bool {
		ti, tj := ranked[i].Item.tier, ranked[j].Item.tier
		if ti != tj {
			return ti < tj
		}
		return ranked[i].Score > ranked[j].Score
	})
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	res.Items = make([]RankedCommandHistoryItem, len(ranked))
	for i, r := range ranked {
		tierBonus := 0
		switch r.Item.tier {
		case 0:
			tierBonus = 100000
		case 1:
			tierBonus = 50000
		}
		res.Items[i] = RankedCommandHistoryItem{
			Entry:     r.Item.entry,
			Scope:     r.Item.scope,
			Score:     r.Score + tierBonus,
			Positions: r.Positions,
		}
	}
	return res
}

// CmdLineInputTracker 是专为无 OSC 133 的 cmd.exe 空闲提示符设计的安全输入行追踪器：
//   - 维护光标位置（支持左右移动、Home/End、中间插入、Backspace/Delete 与 UTF-8 多字节输入）；
//   - 当遇到 ↑/↓/Tab/F7 等由 CMD 内置 doskey 接管整行的按键时标记失步，避免拼出残缺错误命令；
//   - 配合 NoteOutput 检查最新终端输出尾行是否为标准 CMD 提示符（如 D:\proj>），精准拦截 set /p 等批处理交互回答。
type CmdLineInputTracker struct {
	mu       sync.Mutex
	line     []rune
	cursor   int
	utf8Buf  []byte
	csiBuf   []byte
	escState uint8
	desynced bool

	// 输出侧轻量提示符状态（由 PTY 输出流喂入 NoteOutput 更新）
	awaitingAnswer bool
	promptSeq      uint64
	outEscState    uint8
	outCurLine     []byte
	promptVerified bool
}

const (
	cmdEscNone uint8 = iota
	cmdEscStart
	cmdEscCSI
	cmdEscSS3
	cmdEscOSC
	cmdEscOSCEsc
)

// NoteOutput 从 cmd.exe 的 PTY 输出字节流中提取去 ANSI 后的最新尾行，判断当前是否处于标准 CMD 提示符。
func (t *CmdLineInputTracker) NoteOutput(raw []byte) {
	if t == nil || len(raw) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	wasVerified := t.promptVerified

	for i := 0; i < len(raw); i++ {
		b := raw[i]
		switch t.outEscState {
		case cmdEscStart:
			switch b {
			case '[':
				t.outEscState = cmdEscCSI
			case ']':
				t.outEscState = cmdEscOSC
			case 'O':
				t.outEscState = cmdEscSS3
			default:
				t.outEscState = cmdEscNone
			}
			continue
		case cmdEscCSI:
			if b >= 0x40 && b <= 0x7e {
				t.outEscState = cmdEscNone
			} else if b == 0x1b {
				t.outEscState = cmdEscStart
			}
			continue
		case cmdEscSS3:
			t.outEscState = cmdEscNone
			continue
		case cmdEscOSC:
			if b == 0x07 {
				t.outEscState = cmdEscNone
			} else if b == 0x1b {
				t.outEscState = cmdEscOSCEsc
			}
			continue
		case cmdEscOSCEsc:
			t.outEscState = cmdEscNone
			continue
		}

		switch b {
		case 0x1b:
			t.outEscState = cmdEscStart
		case '\n':
			t.outCurLine = t.outCurLine[:0]
			t.promptVerified = false
		case '\r':
			t.outCurLine = t.outCurLine[:0]
		case 0x08:
			if len(t.outCurLine) > 0 {
				t.outCurLine = t.outCurLine[:len(t.outCurLine)-1]
			}
		default:
			if b < 0x20 {
				continue
			}
			if len(t.outCurLine) < 512 {
				t.outCurLine = append(t.outCurLine, b)
			}
		}
	}
	// 当用户输入尚未开始编辑当前行时，根据最新输出尾行判定是否处于标准 CMD 命令提示符。
	if len(t.line) == 0 && !t.desynced {
		t.promptVerified = !t.awaitingAnswer && LooksLikeCMDPrompt(string(t.outCurLine))
		if t.promptVerified && !wasVerified {
			t.promptSeq++
		}
	}
}

// LooksLikeCMDPrompt 判断去转义后的单行文本是否符合 Windows cmd.exe 标准路径提示符（如 C:\Users\foo> 或 \\host\share>），
// 用来排除 set /p 问询（如 "Enter token:"）或批处理交互提示。
func LooksLikeCMDPrompt(rawLine string) bool {
	s := strings.TrimSpace(rawLine)
	if len(s) < 3 || !strings.HasSuffix(s, ">") || strings.ContainsAny(s[:len(s)-1], "<>") {
		return false
	}
	// 标准盘符提示符：X:\...> 或 X:>（允许前面带括号前缀如 (venv) C:\proj>）
	trimmed := s
	for strings.HasPrefix(trimmed, "(") {
		if end := strings.IndexByte(trimmed, ')'); end > 0 && end+1 < len(trimmed) {
			trimmed = strings.TrimSpace(trimmed[end+1:])
		} else {
			break
		}
	}
	if len(trimmed) >= 3 && isASCIIAlphaByte(trimmed[0]) && trimmed[1] == ':' && (trimmed[2] == '\\' || trimmed[2] == '/' || trimmed[2] == '>') {
		return true
	}
	// UNC 路径提示符：\\server\share...>
	if strings.HasPrefix(trimmed, `\\`) && strings.HasSuffix(trimmed, ">") {
		return true
	}
	return false
}

// PromptID is nonzero only while the last verified CMD prompt is still empty.
func (t *CmdLineInputTracker) PromptID() uint64 {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.promptVerified && !t.awaitingAnswer && !t.desynced && len(t.line) == 0 && len(t.utf8Buf) == 0 && t.escState == cmdEscNone && t.outEscState == cmdEscNone {
		return t.promptSeq
	}
	return 0
}

var cmdPromptRead = regexp.MustCompile(`(?i)(?:^|[&|(\s@])set\s*/p(?:\s|"|$)`)

// Feed 处理发往 cmd.exe 的原始用户输入字节，返回本次回车提交的干净命令列表。
func (t *CmdLineInputTracker) Feed(data []byte) []string {
	if t == nil || len(data) == 0 {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	if len(data) == 1 && data[0] == 0x1b && t.escState == cmdEscNone {
		t.clearLineLocked()
		return nil
	}
	var emitted []string
	for i := 0; i < len(data); i++ {
		b := data[i]
		switch t.escState {
		case cmdEscStart:
			switch b {
			case '[':
				t.escState = cmdEscCSI
				t.csiBuf = t.csiBuf[:0]
			case 'O':
				t.escState = cmdEscSS3
			case ']':
				t.escState = cmdEscOSC
			default:
				t.escState = cmdEscNone
			}
			continue
		case cmdEscCSI:
			if b >= 0x40 && b <= 0x7e {
				t.applyCSILocked(string(t.csiBuf), b)
				t.csiBuf = t.csiBuf[:0]
				t.escState = cmdEscNone
			} else if b == 0x1b {
				t.csiBuf = t.csiBuf[:0]
				t.escState = cmdEscStart
			} else if b < 0x20 {
				t.csiBuf = t.csiBuf[:0]
				t.escState = cmdEscNone
			} else if len(t.csiBuf) < 32 {
				t.csiBuf = append(t.csiBuf, b)
			}
			continue
		case cmdEscSS3:
			t.applySS3Locked(b)
			t.escState = cmdEscNone
			continue
		case cmdEscOSC:
			if b == 0x07 {
				t.escState = cmdEscNone
			} else if b == 0x1b {
				t.escState = cmdEscOSCEsc
			}
			continue
		case cmdEscOSCEsc:
			t.escState = cmdEscNone
			continue
		}

		switch b {
		case 0x1b: // ESC
			t.flushUTF8Locked()
			t.escState = cmdEscStart
		case 0x03, 0x15: // Ctrl+C / Ctrl+U 清空当前行
			t.clearLineLocked()
		case '\t': // Tab 自动补全会改写整行，标记失步防止记录错误内容
			t.flushUTF8Locked()
			t.desynced = true
		case 0x08, 0x7f: // Backspace
			t.flushUTF8Locked()
			if !t.desynced && t.cursor > 0 && t.cursor <= len(t.line) {
				copy(t.line[t.cursor-1:], t.line[t.cursor:])
				t.line = t.line[:len(t.line)-1]
				t.cursor--
			}
		case '\r', '\n':
			t.flushUTF8Locked()
			canCapture := !t.desynced && t.promptVerified && !t.awaitingAnswer
			if b == '\r' || len(t.line) > 0 {
				t.awaitingAnswer = cmdPromptRead.MatchString(string(t.line))
			}
			if canCapture && len(t.line) > 0 {
				raw := string(t.line)
				if raw != "" && raw[0] != ' ' && raw[0] != '\t' {
					clean := normalizeExplicitCommand(raw)
					if clean != "" && !IsSensitiveCommand(clean) {
						emitted = append(emitted, clean)
					}
				}
			}
			t.clearLineLocked()
			t.promptVerified = false
			t.outCurLine = t.outCurLine[:0]
		default:
			if b < 0x20 {
				continue
			}
			if t.desynced {
				continue
			}
			if b < utf8.RuneSelf {
				t.flushUTF8Locked()
				t.insertRuneLocked(rune(b))
			} else {
				t.utf8Buf = append(t.utf8Buf, b)
				if utf8.FullRune(t.utf8Buf) {
					r, sz := utf8.DecodeRune(t.utf8Buf)
					if sz > 0 && r != utf8.RuneError {
						t.insertRuneLocked(r)
					}
					t.utf8Buf = t.utf8Buf[:0]
				} else if len(t.utf8Buf) >= 4 {
					t.utf8Buf = t.utf8Buf[:0]
				}
			}
		}
	}
	return emitted
}

func (t *CmdLineInputTracker) applyCSILocked(params string, final byte) {
	if strings.ContainsAny(params, ";:") {
		t.desynced = true
		return
	}
	switch final {
	case 'D': // Left
		n := parseCSICount(params)
		t.cursor -= n
		if t.cursor < 0 {
			t.cursor = 0
		}
	case 'C': // Right
		n := parseCSICount(params)
		t.cursor += n
		if t.cursor > len(t.line) {
			t.cursor = len(t.line)
		}
	case 'H': // Home
		t.cursor = 0
	case 'F': // End
		t.cursor = len(t.line)
	case 'A', 'B': // Up / Down 调出 CMD doskey 历史，本地无法知晓完整行
		t.desynced = true
	case '~':
		switch params {
		case "1", "7": // Home
			t.cursor = 0
		case "4", "8": // End
			t.cursor = len(t.line)
		case "3": // Delete
			if !t.desynced && t.cursor >= 0 && t.cursor < len(t.line) {
				copy(t.line[t.cursor:], t.line[t.cursor+1:])
				t.line = t.line[:len(t.line)-1]
			}
		case "200", "201": // Bracketed paste markers (ignore without desync)
		default:
			// F7 等功能键
			t.desynced = true
		}
	default:
		t.desynced = true
	}
}

func (t *CmdLineInputTracker) applySS3Locked(final byte) {
	switch final {
	case 'H':
		t.cursor = 0
	case 'F':
		t.cursor = len(t.line)
	case 'D':
		if t.cursor > 0 {
			t.cursor--
		}
	case 'C':
		if t.cursor < len(t.line) {
			t.cursor++
		}
	case 'A', 'B':
		t.desynced = true
	}
}

func parseCSICount(params string) int {
	if params == "" {
		return 1
	}
	if semi := strings.IndexByte(params, ';'); semi >= 0 {
		params = params[:semi]
	}
	if n, err := strconv.Atoi(params); err == nil && n > 0 && n < 4096 {
		return n
	}
	return 1
}

func (t *CmdLineInputTracker) insertRuneLocked(r rune) {
	if len(t.line) >= maxCapturedCommandBytes {
		t.desynced = true
		return
	}
	if t.cursor < 0 {
		t.cursor = 0
	}
	if t.cursor > len(t.line) {
		t.cursor = len(t.line)
	}
	if t.cursor == len(t.line) {
		t.line = append(t.line, r)
	} else {
		t.line = append(t.line, 0)
		copy(t.line[t.cursor+1:], t.line[t.cursor:])
		t.line[t.cursor] = r
	}
	t.cursor++
}

func (t *CmdLineInputTracker) flushUTF8Locked() {
	t.utf8Buf = t.utf8Buf[:0]
}

func (t *CmdLineInputTracker) clearLineLocked() {
	t.line = t.line[:0]
	t.cursor = 0
	t.utf8Buf = t.utf8Buf[:0]
	t.desynced = false
}

// Reset 清空尚未提交的输入行缓冲（如切入子进程交互时调用）。
func (t *CmdLineInputTracker) Reset() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.clearLineLocked()
	t.csiBuf = t.csiBuf[:0]
	t.escState = cmdEscNone
	t.outEscState = cmdEscNone
	t.outCurLine = t.outCurLine[:0]
	t.awaitingAnswer = false
	t.promptVerified = false
	t.mu.Unlock()
}
