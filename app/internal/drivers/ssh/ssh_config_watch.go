package sshcore

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const maxSSHConfigIncludeDepth = 8

// ExternalSSHConfigHost 描述从本机 ~/.ssh/config（含 Include）只读发现的外部主机
type ExternalSSHConfigHost struct {
	Alias        string `json:"alias"`
	Host         string `json:"host"`
	Port         int    `json:"port"`
	User         string `json:"user"`
	IdentityFile string `json:"identityFile,omitempty"`
	ProxyJump    string `json:"proxyJump,omitempty"`
	ProxyCommand string `json:"proxyCommand,omitempty"`
	ForwardAgent bool   `json:"forwardAgent,omitempty"`
	SourceFile   string `json:"sourceFile,omitempty"`
}

type sshConfigFileSnap struct {
	exists    bool
	mtimeNano int64
	size      int64
}

// SSHConfigWatcher 负责增量监听并递归解析 ~/.ssh/config 及其 Include 文件
type SSHConfigWatcher struct {
	mu           sync.Mutex
	configPath   string
	loaded       bool
	hosts        []ExternalSSHConfigHost
	fileSnaps    map[string]sshConfigFileSnap
	globPatterns map[string][]string
}

// NewSSHConfigWatcher 创建 OpenSSH 配置文件监听器（configPath 为空时默认使用 ~/.ssh/config）
func NewSSHConfigWatcher(configPath string) *SSHConfigWatcher {
	p := strings.TrimSpace(configPath)
	if p == "" {
		p = DefaultSSHConfigPath()
	}
	return &SSHConfigWatcher{
		configPath:   p,
		fileSnaps:    make(map[string]sshConfigFileSnap),
		globPatterns: make(map[string][]string),
	}
}

// ConfigPath 返回当前监听的主配置文件路径
func (w *SSHConfigWatcher) ConfigPath() string {
	if w == nil {
		return ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.configPath
}

// Hosts 返回最近一次解析缓存的外部主机列表副本
func (w *SSHConfigWatcher) Hosts() []ExternalSSHConfigHost {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]ExternalSSHConfigHost(nil), w.hosts...)
}

// RefreshIfChanged 检查主配置及所有参与 Include 的文件 mtime/size 变化，有变化时重载并返回 (hosts, changed, err)
func (w *SSHConfigWatcher) RefreshIfChanged() ([]ExternalSSHConfigHost, bool, error) {
	if w == nil {
		return nil, false, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	if strings.TrimSpace(w.configPath) == "" {
		return nil, false, nil
	}
	if w.loaded && !w.hasChangedLocked() {
		return append([]ExternalSSHConfigHost(nil), w.hosts...), false, nil
	}

	prevLoaded := w.loaded
	prevCount := len(w.hosts)

	rootPath := filepath.Clean(expandTildePath(w.configPath))
	baseDir := filepath.Dir(rootPath)
	snaps := make(map[string]sshConfigFileSnap)
	globs := make(map[string][]string)

	info, err := os.Stat(rootPath)
	if err != nil {
		if os.IsNotExist(err) {
			snaps[rootPath] = sshConfigFileSnap{exists: false}
			w.fileSnaps = snaps
			w.globPatterns = globs
			w.hosts = nil
			w.loaded = true
			changed := prevLoaded && prevCount > 0
			return nil, changed, nil
		}
		return append([]ExternalSSHConfigHost(nil), w.hosts...), false, err
	}
	if info.IsDir() {
		snaps[rootPath] = sshConfigFileSnap{exists: false}
		w.fileSnaps = snaps
		w.globPatterns = globs
		w.hosts = nil
		w.loaded = true
		return nil, prevLoaded && prevCount > 0, nil
	}

	collector := &sshConfigCollector{
		baseDir:     baseDir,
		snaps:       snaps,
		globs:       globs,
		aliasSeen:   make(map[string]bool),
		activeStack: make(map[string]bool),
	}
	if err := collector.parseFile(rootPath, 0, nil); err != nil {
		return append([]ExternalSSHConfigHost(nil), w.hosts...), false, err
	}
	collector.finalize()

	w.fileSnaps = snaps
	w.globPatterns = globs
	w.hosts = collector.hosts
	w.loaded = true
	return append([]ExternalSSHConfigHost(nil), w.hosts...), true, nil
}

func (w *SSHConfigWatcher) hasChangedLocked() bool {
	for path, prev := range w.fileSnaps {
		cur := statSSHConfigSnap(path)
		if cur != prev {
			return true
		}
	}
	for pattern, prevMatches := range w.globPatterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			continue
		}
		sort.Strings(matches)
		if len(matches) != len(prevMatches) {
			return true
		}
		for i := range matches {
			if matches[i] != prevMatches[i] {
				return true
			}
		}
	}
	return false
}

func statSSHConfigSnap(path string) sshConfigFileSnap {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return sshConfigFileSnap{exists: false}
	}
	return sshConfigFileSnap{
		exists:    true,
		mtimeNano: info.ModTime().UnixNano(),
		size:      info.Size(),
	}
}

type sshConfigAliasDecl struct {
	alias      string
	sourceFile string
}

type sshConfigRule struct {
	patterns        []string
	outerConds      [][]string
	hasHostName     bool
	hostName        string
	hasPort         bool
	port            int
	hasUser         bool
	user            string
	hasIdentityFile bool
	identityFile    string
	hasProxyJump    bool
	proxyJump       string
	hasProxyCommand bool
	proxyCommand    string
	hasForwardAgent bool
	forwardAgent    bool
}

func (r *sshConfigRule) hasDirectives() bool {
	return r != nil && (r.hasHostName || r.hasPort || r.hasUser || r.hasIdentityFile || r.hasProxyJump || r.hasProxyCommand || r.hasForwardAgent)
}

type sshConfigCollector struct {
	baseDir     string
	snaps       map[string]sshConfigFileSnap
	globs       map[string][]string
	hosts       []ExternalSSHConfigHost
	aliases     []sshConfigAliasDecl
	aliasSeen   map[string]bool
	rules       []sshConfigRule
	activeStack map[string]bool
}

func cloneSSHConds(conds [][]string) [][]string {
	if len(conds) == 0 {
		return nil
	}
	out := make([][]string, len(conds))
	for i, c := range conds {
		out[i] = append([]string(nil), c...)
	}
	return out
}

func matchAllSSHConds(alias string, conds [][]string) bool {
	for _, patList := range conds {
		if !matchSSHHostPatterns(alias, patList) {
			return false
		}
	}
	return true
}

func matchSSHHostPatterns(alias string, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	matched := false
	for _, pat := range patterns {
		if pat == "" {
			continue
		}
		if strings.HasPrefix(pat, "!") {
			neg := pat[1:]
			if neg != "" && matchSSHGlob(alias, neg) {
				return false
			}
			continue
		}
		if matchSSHGlob(alias, pat) {
			matched = true
		}
	}
	return matched
}

func matchSSHGlob(s, pattern string) bool {
	sr := []rune(s)
	pr := []rune(pattern)
	si, pi := 0, 0
	starIdx, matchIdx := -1, 0
	for si < len(sr) {
		if pi < len(pr) && (pr[pi] == '?' || pr[pi] == sr[si]) {
			si++
			pi++
		} else if pi < len(pr) && pr[pi] == '*' {
			starIdx = pi
			matchIdx = si
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
		} else {
			return false
		}
	}
	for pi < len(pr) && pr[pi] == '*' {
		pi++
	}
	return pi == len(pr)
}

func (c *sshConfigCollector) parseFile(filePath string, depth int, outerConds [][]string) error {
	if depth > maxSSHConfigIncludeDepth {
		return nil
	}
	cleanPath := filepath.Clean(filePath)
	stackKey := cleanPath
	if resolved, err := filepath.EvalSymlinks(cleanPath); err == nil && resolved != "" {
		stackKey = filepath.Clean(resolved)
	}
	if c.activeStack[stackKey] {
		return nil
	}

	snap := statSSHConfigSnap(cleanPath)
	c.snaps[cleanPath] = snap
	if !snap.exists {
		return nil
	}

	raw, err := os.ReadFile(cleanPath)
	if err != nil {
		if depth == 0 {
			return err
		}
		return nil
	}

	c.activeStack[stackKey] = true
	defer delete(c.activeStack, stackKey)

	content, _ := DecodeImportBytes(raw)
	curPatterns := []string{"*"}
	inActiveHost := false
	inUnsupportedMatch := false
	cur := &sshConfigRule{
		patterns:   append([]string(nil), curPatterns...),
		outerConds: cloneSSHConds(outerConds),
	}
	flushCurrent := func() {
		if cur != nil && cur.hasDirectives() {
			c.rules = append(c.rules, *cur)
		}
		cur = nil
	}

	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if idx := strings.Index(line, " #"); idx > 0 {
			line = strings.TrimSpace(line[:idx])
		}
		k, v, ok := splitSSHConfigKV(line)
		if !ok {
			continue
		}
		switch strings.ToLower(k) {
		case "include":
			if inUnsupportedMatch {
				continue
			}
			flushCurrent()
			nextConds := cloneSSHConds(outerConds)
			if inActiveHost && len(curPatterns) > 0 {
				nextConds = append(nextConds, append([]string(nil), curPatterns...))
			}
			for _, tok := range splitShellTokens(v) {
				c.processIncludeToken(tok, depth+1, nextConds)
			}
			// Include 不终止当前 Host 块：保留原 patterns 以便后续指令继续生效
			if len(curPatterns) > 0 {
				cur = &sshConfigRule{
					patterns:   append([]string(nil), curPatterns...),
					outerConds: cloneSSHConds(outerConds),
				}
			}
		case "match":
			flushCurrent()
			if strings.EqualFold(strings.TrimSpace(v), "all") {
				inUnsupportedMatch = false
				inActiveHost = true
				curPatterns = []string{"*"}
				cur = &sshConfigRule{
					patterns:   append([]string(nil), curPatterns...),
					outerConds: cloneSSHConds(outerConds),
				}
			} else {
				inUnsupportedMatch = true
				inActiveHost = false
				curPatterns = nil
			}
		case "host":
			flushCurrent()
			inUnsupportedMatch = false
			patterns := splitShellTokens(v)
			if len(patterns) == 0 {
				inActiveHost = false
				curPatterns = nil
				continue
			}
			inActiveHost = true
			curPatterns = patterns
			cur = &sshConfigRule{
				patterns:   append([]string(nil), patterns...),
				outerConds: cloneSSHConds(outerConds),
			}
			for _, a := range patterns {
				if strings.TrimSpace(a) == "" || strings.ContainsAny(a, "*?!") {
					continue
				}
				if !matchAllSSHConds(a, outerConds) {
					continue
				}
				key := strings.ToLower(a)
				if !c.aliasSeen[key] {
					c.aliasSeen[key] = true
					c.aliases = append(c.aliases, sshConfigAliasDecl{
						alias:      a,
						sourceFile: cleanPath,
					})
				}
			}
		case "hostname":
			if cur != nil && !cur.hasHostName {
				if val := strings.Trim(v, `"'`); val != "" {
					cur.hostName = val
					cur.hasHostName = true
				}
			}
		case "port":
			if cur != nil && !cur.hasPort {
				if p, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && p > 0 && p <= 65535 {
					cur.port = p
					cur.hasPort = true
				}
			}
		case "user":
			if cur != nil && !cur.hasUser {
				if val := strings.Trim(v, `"'`); val != "" {
					cur.user = val
					cur.hasUser = true
				}
			}
		case "identityfile":
			if cur != nil && !cur.hasIdentityFile {
				if val := strings.Trim(v, `"'`); val != "" {
					cur.identityFile = val
					cur.hasIdentityFile = true
				}
			}
		case "proxyjump":
			if cur != nil && !cur.hasProxyJump {
				val := strings.Trim(v, `"'`)
				cur.hasProxyJump = true
				if !strings.EqualFold(val, "none") {
					cur.proxyJump = val
				}
			}
		case "proxycommand":
			if cur != nil && !cur.hasProxyCommand {
				val := strings.TrimSpace(v)
				cur.hasProxyCommand = true
				if !strings.EqualFold(val, "none") {
					cur.proxyCommand = val
				}
			}
		case "forwardagent":
			if cur != nil && !cur.hasForwardAgent {
				low := strings.ToLower(strings.Trim(v, `"'`))
				cur.forwardAgent = low == "yes" || low == "true" || low == "1"
				cur.hasForwardAgent = true
			}
		}
	}
	flushCurrent()
	return nil
}

func (c *sshConfigCollector) processIncludeToken(token string, nextDepth int, outerConds [][]string) {
	if nextDepth > maxSSHConfigIncludeDepth {
		return
	}
	p := strings.TrimSpace(token)
	if p == "" {
		return
	}
	p = expandTildePath(p)
	if !filepath.IsAbs(p) {
		p = filepath.Join(c.baseDir, p)
	}
	p = filepath.Clean(p)

	if strings.ContainsAny(p, "*?[") {
		matches, err := filepath.Glob(p)
		if err != nil {
			c.globs[p] = nil
			return
		}
		sort.Strings(matches)
		c.globs[p] = append([]string(nil), matches...)
		for _, m := range matches {
			_ = c.parseFile(m, nextDepth, outerConds)
		}
		return
	}
	_ = c.parseFile(p, nextDepth, outerConds)
}

func (c *sshConfigCollector) finalize() {
	c.hosts = make([]ExternalSSHConfigHost, 0, len(c.aliases))
	for _, decl := range c.aliases {
		entry := ExternalSSHConfigHost{
			Alias:      decl.alias,
			SourceFile: decl.sourceFile,
		}
		var (
			hasHostName     bool
			hasPort         bool
			hasUser         bool
			hasIdentityFile bool
			hasProxyJump    bool
			hasProxyCommand bool
			hasForwardAgent bool
		)
		for _, rule := range c.rules {
			if !matchAllSSHConds(decl.alias, rule.outerConds) || !matchSSHHostPatterns(decl.alias, rule.patterns) {
				continue
			}
			if !hasHostName && rule.hasHostName {
				entry.Host = rule.hostName
				hasHostName = true
			}
			if !hasPort && rule.hasPort {
				entry.Port = rule.port
				hasPort = true
			}
			if !hasUser && rule.hasUser {
				entry.User = rule.user
				hasUser = true
			}
			if !hasIdentityFile && rule.hasIdentityFile {
				entry.IdentityFile = rule.identityFile
				hasIdentityFile = true
			}
			if !hasProxyJump && rule.hasProxyJump {
				entry.ProxyJump = rule.proxyJump
				hasProxyJump = true
			}
			if !hasProxyCommand && rule.hasProxyCommand {
				entry.ProxyCommand = rule.proxyCommand
				hasProxyCommand = true
			}
			if !hasForwardAgent && rule.hasForwardAgent {
				entry.ForwardAgent = rule.forwardAgent
				hasForwardAgent = true
			}
		}
		if strings.TrimSpace(entry.Host) == "" {
			entry.Host = entry.Alias
		}
		if entry.Port <= 0 || entry.Port > 65535 {
			entry.Port = 22
		}
		c.hosts = append(c.hosts, entry)
	}
}

func isSafeSSHJumpHop(hop string) bool {
	if hop == "" || strings.HasPrefix(hop, "-") {
		return false
	}
	for _, r := range hop {
		if r < 0x20 || r == 0x7f {
			return false
		}
		switch r {
		case ' ', '\t', ';', '|', '&', '$', '`', '(', ')', '<', '>', '"', '\'', '\\', '%', '*', '?', '{', '}', '!', '~':
			return false
		}
	}
	return true
}

func splitJumpHopTargetPort(hop string) (target string, port string) {
	// 解析 [user@]host[:port] 或 [user@][ipv6]:port，保留 user@ 前缀供 ssh -p <port> -W %h:%p 使用
	userPrefix := ""
	hostPart := hop
	if at := strings.IndexByte(hop, '@'); at >= 0 {
		userPrefix = hop[:at+1]
		hostPart = hop[at+1:]
	}
	if strings.HasPrefix(hostPart, "[") {
		if closeIdx := strings.IndexByte(hostPart, ']'); closeIdx > 1 {
			h := hostPart[1:closeIdx]
			rest := hostPart[closeIdx+1:]
			if strings.HasPrefix(rest, ":") {
				if p, err := strconv.Atoi(rest[1:]); err == nil && p > 0 && p <= 65535 {
					return userPrefix + h, strconv.Itoa(p)
				}
			}
			return userPrefix + h, ""
		}
	}
	if strings.Count(hostPart, ":") == 1 {
		if idx := strings.LastIndexByte(hostPart, ':'); idx > 0 {
			if p, err := strconv.Atoi(hostPart[idx+1:]); err == nil && p > 0 && p <= 65535 {
				return userPrefix + hostPart[:idx], strconv.Itoa(p)
			}
		}
	}
	return hop, ""
}

func buildSSHProxyJumpCommand(proxyJump string) string {
	pj := strings.TrimSpace(proxyJump)
	if pj == "" || strings.EqualFold(pj, "none") {
		return ""
	}
	rawHops := strings.Split(pj, ",")
	hops := make([]string, 0, len(rawHops))
	for _, h := range rawHops {
		h = strings.TrimSpace(h)
		if !isSafeSSHJumpHop(h) {
			return ""
		}
		hops = append(hops, h)
	}
	if len(hops) == 0 {
		return ""
	}
	lastTarget, lastPort := splitJumpHopTargetPort(hops[len(hops)-1])
	portFlag := ""
	if lastPort != "" {
		portFlag = "-p " + lastPort + " "
	}
	if len(hops) == 1 {
		return "ssh " + portFlag + "-W %h:%p " + lastTarget
	}
	return "ssh -J " + strings.Join(hops[:len(hops)-1], ",") + " " + portFlag + "-W %h:%p " + lastTarget
}

// ResolveProxyJump 解析 ssh -J / ProxyJump 规格：单跳命中已知主机时优先绑定托管 JumpHostID，
// 否则构造经过注入校验的 OpenSSH ProxyCommand（支持 user@host:port 与多跳逗号链）。
func ResolveProxyJump(jumpSpec string, knownHosts []HostProfile) (jumpHostID string, proxyType ProxyType, proxyCmd string) {
	pj := strings.TrimSpace(jumpSpec)
	if pj == "" || strings.EqualFold(pj, "none") {
		return "", ProxyNone, ""
	}
	if !strings.Contains(pj, ",") {
		targetNoPort, portStr := splitJumpHopTargetPort(pj)
		jumpUser := ""
		jumpHost := targetNoPort
		if at := strings.IndexByte(targetNoPort, '@'); at >= 0 {
			jumpUser = strings.TrimSpace(targetNoPort[:at])
			jumpHost = strings.TrimSpace(targetNoPort[at+1:])
		}
		jumpPort := 0
		if portStr != "" {
			jumpPort, _ = strconv.Atoi(portStr)
		}
		for _, kh := range knownHosts {
			id := strings.TrimSpace(kh.ID)
			if id == "" {
				continue
			}
			nameMatch := strings.EqualFold(strings.TrimSpace(kh.Name), pj)
			hostMatch := strings.EqualFold(strings.TrimSpace(kh.Host), jumpHost) &&
				(jumpPort == 0 || kh.EffectivePort() == jumpPort) &&
				(jumpUser == "" || strings.EqualFold(strings.TrimSpace(kh.User), jumpUser))
			if nameMatch || hostMatch {
				return id, ProxyNone, ""
			}
		}
	}
	if built := buildSSHProxyJumpCommand(pj); built != "" {
		return "", ProxyCommand, built
	}
	return "", ProxyNone, ""
}

// ConvertExternalSSHConfigToProfile 将 ~/.ssh/config 只读发现条目一键转为受管 HostProfile 模板
func ConvertExternalSSHConfigToProfile(e ExternalSSHConfigHost, folderID string) HostProfile {
	name := firstNonEmptyStr(e.Alias, e.Host)
	host := firstNonEmptyStr(e.Host, e.Alias)
	port := e.Port
	if port <= 0 || port > 65535 {
		port = 22
	}
	keyPath := strings.TrimSpace(e.IdentityFile)
	authType := AuthAgent
	if keyPath != "" {
		authType = AuthKey
	}
	proxyType := ProxyNone
	proxyCmd := strings.TrimSpace(e.ProxyCommand)
	if proxyCmd != "" && !strings.EqualFold(proxyCmd, "none") {
		proxyType = ProxyCommand
	} else {
		proxyCmd = ""
		if pj := strings.TrimSpace(e.ProxyJump); pj != "" && !strings.EqualFold(pj, "none") {
			if built := buildSSHProxyJumpCommand(pj); built != "" {
				proxyType = ProxyCommand
				proxyCmd = built
			}
		}
	}
	var noteParts []string
	if pj := strings.TrimSpace(e.ProxyJump); pj != "" && !strings.EqualFold(pj, "none") {
		noteParts = append(noteParts, "ProxyJump: "+pj)
	}
	if sf := strings.TrimSpace(e.SourceFile); sf != "" {
		noteParts = append(noteParts, "Source: "+sf)
	}
	return HostProfile{
		FolderID:              strings.TrimSpace(folderID),
		Name:                  name,
		Protocol:              ProtocolSSH,
		Host:                  host,
		Port:                  port,
		User:                  strings.TrimSpace(e.User),
		AuthType:              authType,
		KeyPath:               keyPath,
		ProxyType:             proxyType,
		ProxyCommand:          proxyCmd,
		ForwardAgent:          e.ForwardAgent,
		FollowSFTP:            true,
		InheritFolderDefaults: true,
		Tags:                  []string{"ssh-config"},
		Notes:                 strings.Join(noteParts, " | "),
	}
}

// ConvertExternalSSHConfigToProfileWithHosts 将 ~/.ssh/config 发现条目转为受管 HostProfile，
// 无显式 ProxyCommand 且单跳 ProxyJump 命中已知托管主机时直接绑定 JumpHostID，否则保留可执行 ProxyCommand
func ConvertExternalSSHConfigToProfileWithHosts(e ExternalSSHConfigHost, folderID string, knownHosts []HostProfile) HostProfile {
	prof := ConvertExternalSSHConfigToProfile(e, folderID)
	rawProxyCmd := strings.TrimSpace(e.ProxyCommand)
	if rawProxyCmd != "" && !strings.EqualFold(rawProxyCmd, "none") {
		return prof
	}
	pj := strings.TrimSpace(e.ProxyJump)
	if pj == "" || strings.EqualFold(pj, "none") {
		return prof
	}
	jumpID, pType, pCmd := ResolveProxyJump(pj, knownHosts)
	if jumpID != "" {
		prof.JumpHostID = jumpID
		prof.ProxyType = ProxyNone
		prof.ProxyCommand = ""
		return prof
	}
	if pType == ProxyCommand && pCmd != "" {
		prof.ProxyType = pType
		prof.ProxyCommand = pCmd
	}
	return prof
}
