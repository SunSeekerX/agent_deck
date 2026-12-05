package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/model"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/formats"
	"github.com/BurntSushi/toml"
	"github.com/pkg/sftp"
)

// RemoteMCPServer 描述从远端主机配置文件（Claude / Codex / Gemini）发现的 MCP 服务器条目
type sftpRemoteMCPServer struct {
	appcfg.MCPServerConfig
	EnvID       string `json:"envId"`
	EnvLabel    string `json:"envLabel"`
	SourceAgent string `json:"sourceAgent"`
	SourcePath  string `json:"sourcePath"`
}

// RemoteDiscoveryResult 汇总单台在线 SSH 主机发现的远端环境、AI Agent 配置、Rules、MCP 与会话历史
type sftpRemoteDiscoveryResult struct {
	Env        envscan.Environment
	Agents     []registry.DiscoveredAgent
	Rules      []model.RuleFile
	MCPServers []sftpRemoteMCPServer
	Sessions   []model.SessionMeta
}

// RemotePathPrefix 统一标识挂入 AgentDeck 视图中的远端 SSH 文件 URI（格式 ssh://<hostID>/abs/path）
const sftpRemotePathPrefix = "ssh://"

const (
	remoteSessionScanTimeout  = 8 * time.Second
	remoteSessionMaxPerAgent  = 60
	remoteSessionSFTPMaxFiles = 60
	remoteSessionSFTPMaxDepth = 4
)

// FormatRemoteURI 拼装远端文件 URI
func sftpFormatRemoteURI(hostID, remotePath string) string {
	clean := path.Clean("/" + strings.TrimPrefix(remotePath, "/"))
	return sftpRemotePathPrefix + hostID + clean
}

// ParseRemoteURI 解析 ssh://<hostID>/abs/path，若非远端 URI 返回 ok=false
func sftpParseRemoteURI(uri string) (hostID, remotePath string, ok bool) {
	if !strings.HasPrefix(uri, sftpRemotePathPrefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(uri, sftpRemotePathPrefix)
	idx := strings.IndexByte(rest, '/')
	if idx <= 0 {
		return "", "", false
	}
	return rest[:idx], rest[idx:], true
}

// DiscoverRemoteHost 复用已连接的 SSH/SFTP 会话探测远端 Linux 主机上的 AI Agent 配置、Rules、MCP 配置与会话历史元数据
func (m *sftpManager) DiscoverRemoteHost(ctx context.Context, lease *sshcore.Lease, stats *sshcore.RemoteStats) (sftpRemoteDiscoveryResult, error) {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return sftpRemoteDiscoveryResult{}, err
	}
	if stats != nil && strings.TrimSpace(stats.HomeDir) != "" {
		home = strings.TrimSpace(stats.HomeDir)
	}
	if home == "" {
		home = "/root"
	}

	osFamily := lease.Profile.OSFamily
	osVersion := ""
	osPretty := ""
	if stats != nil {
		if stats.OSFamily != "" {
			osFamily = stats.OSFamily
		}
		osVersion = stats.OSVersion
		osPretty = stats.OSPretty
	}
	if osFamily == "" {
		osFamily = "linux"
	}

	env := envscan.Environment{
		ID:           "ssh:" + lease.HostID,
		Kind:         envscan.KindSSH,
		Label:        "SSH · " + lease.Profile.Name,
		OSFamily:     osFamily,
		OSVersion:    osVersion,
		OSPrettyName: osPretty,
		HomeDir:      home,
		XDGConfigDir: path.Join(home, ".config"),
		XDGDataDir:   path.Join(home, ".local", "share"),
		SSHHost:      lease.Profile.Host,
		Available:    true,
	}

	specs := registry.Catalog()
	ruleCandidates := []struct {
		agentID   string
		agentName string
		rel       string
	}{
		{"claude", "Claude Code", ".claude/CLAUDE.md"},
		{"codex", "Codex CLI", ".codex/AGENTS.md"},
		{"gemini", "Gemini CLI", ".gemini/GEMINI.md"},
		{"opencode", "OpenCode", ".config/opencode/AGENTS.md"},
	}
	mcpCandidates := []struct {
		agentID string
		format  formats.Format
		rel     string
	}{
		{"claude", formats.FormatJSON, ".claude.json"},
		{"codex", formats.FormatTOML, ".codex/config.toml"},
		{"gemini", formats.FormatJSON, ".gemini/settings.json"},
	}

	// 快速批量探测：用单次 SSH exec 校验所有候选配置文件是否存在（将 ~80 次串行 SFTP Stat 压缩为 1 次 RTT）
	var candidatePaths []string
	for _, spec := range specs {
		for _, cf := range spec.ConfigFiles {
			rel := strings.ReplaceAll(cf.RelPath, `\`, "/")
			switch cf.BaseDir {
			case "home":
				candidatePaths = append(candidatePaths, path.Join(home, rel))
			case "xdg_config":
				candidatePaths = append(candidatePaths, path.Join(env.XDGConfigDir, rel))
			case "xdg_data":
				candidatePaths = append(candidatePaths, path.Join(env.XDGDataDir, rel))
			}
		}
	}
	for _, rc := range ruleCandidates {
		candidatePaths = append(candidatePaths, path.Join(home, rc.rel))
	}
	for _, mc := range mcpCandidates {
		candidatePaths = append(candidatePaths, path.Join(home, mc.rel))
	}
	existingSet, fastProbeOK := probeExistingRemotePaths(ctx, lease, candidatePaths)

	// 缓存本轮已读取的远端文本，避免同一文件（如 ~/.codex/config.toml / ~/.gemini/settings.json）重复 SFTP 读取
	readCache := make(map[string]string, 8)
	readRemoteCached := func(rPath string, maxBytes int64) (string, bool) {
		if v, ok := readCache[rPath]; ok {
			return v, true
		}
		raw, _, rerr := m.ReadTextFile(ctx, lease, rPath, maxBytes)
		if rerr != nil {
			return "", false
		}
		readCache[rPath] = raw
		return raw, true
	}

	var discovered []registry.DiscoveredAgent
	for _, spec := range specs {
		var files []registry.DiscoveredFile
		anyExists := false
		primaryURI := ""
		primaryContent := ""
		primaryFormat := formats.FormatText

		for _, cf := range spec.ConfigFiles {
			rel := strings.ReplaceAll(cf.RelPath, `\`, "/")
			var rPath string
			switch cf.BaseDir {
			case "home":
				rPath = path.Join(home, rel)
			case "xdg_config":
				rPath = path.Join(env.XDGConfigDir, rel)
			case "xdg_data":
				rPath = path.Join(env.XDGDataDir, rel)
			default:
				continue
			}
			uri := sftpFormatRemoteURI(lease.HostID, rPath)
			df := registry.DiscoveredFile{
				Spec:    cf,
				AbsPath: uri,
				Format:  cf.Format,
			}
			shouldStat := !fastProbeOK || existingSet[rPath]
			if shouldStat {
				if info, serr := cli.Stat(rPath); serr == nil && !info.IsDir() {
					df.Exists = true
					df.Size = info.Size()
					df.ModTime = info.ModTime()
					anyExists = true
					if cf.Primary && primaryContent == "" && info.Size() <= 256*1024 {
						if raw, ok := readRemoteCached(rPath, 256*1024); ok {
							primaryContent = raw
							primaryFormat = cf.Format
						}
					}
				}
			}
			if cf.Primary && primaryURI == "" {
				primaryURI = uri
			}
			files = append(files, df)
		}
		if !anyExists {
			continue
		}
		if primaryURI == "" && len(files) > 0 {
			primaryURI = files[0].AbsPath
		}
		ag := registry.DiscoveredAgent{
			Key:               env.ID + ":" + spec.ID,
			Spec:              spec,
			Env:               env,
			Installed:         true,
			Files:             files,
			PrimaryConfigPath: primaryURI,
			Visual:            extractRemoteVisualSummary(spec.ID, primaryFormat, primaryContent),
		}
		discovered = append(discovered, ag)
	}

	// 同步发现远端主流全局 Rules 文件
	var rules []model.RuleFile
	for _, rc := range ruleCandidates {
		rPath := path.Join(home, rc.rel)
		if fastProbeOK && !existingSet[rPath] {
			continue
		}
		info, serr := cli.Stat(rPath)
		if serr != nil || info.IsDir() || info.Size() > 512*1024 {
			continue
		}
		raw, ok := readRemoteCached(rPath, 512*1024)
		if !ok {
			continue
		}
		rules = append(rules, model.RuleFile{
			ID:        env.ID + ":" + rc.agentID + ":" + path.Base(rPath),
			AgentID:   rc.agentID,
			AgentName: rc.agentName,
			EnvID:     env.ID,
			EnvLabel:  env.Label,
			Title:     rc.agentName + " · " + path.Base(rPath),
			Path:      sftpFormatRemoteURI(lease.HostID, rPath),
			Exists:    true,
			Content:   raw,
			Size:      info.Size(),
		})
	}

	// 同步发现远端 MCP 服务器配置（~/.claude.json / ~/.codex/config.toml / ~/.gemini/settings.json）
	var mcpServers []sftpRemoteMCPServer
	for _, mc := range mcpCandidates {
		rPath := path.Join(home, mc.rel)
		if fastProbeOK && !existingSet[rPath] {
			continue
		}
		info, serr := cli.Stat(rPath)
		if serr != nil || info.IsDir() || info.Size() > 512*1024 {
			continue
		}
		raw, ok := readRemoteCached(rPath, 512*1024)
		if !ok || strings.TrimSpace(raw) == "" {
			continue
		}
		uri := sftpFormatRemoteURI(lease.HostID, rPath)
		switch mc.format {
		case formats.FormatJSON:
			mcpServers = append(mcpServers, parseRemoteMCPJSON(mc.agentID, uri, env, raw)...)
		case formats.FormatTOML:
			mcpServers = append(mcpServers, parseRemoteCodexMCPTOML(uri, env, raw)...)
		}
	}

	// 同步发现远端 AI 对话历史元数据（~/.claude/projects/**/*.jsonl 与 ~/.codex/sessions/**/*.jsonl）
	remoteSessions := discoverRemoteSessions(ctx, lease, cli, env)

	return sftpRemoteDiscoveryResult{
		Env:        env,
		Agents:     discovered,
		Rules:      rules,
		MCPServers: mcpServers,
		Sessions:   remoteSessions,
	}, nil
}

// probeExistingRemotePaths 通过单条 POSIX shell 命令批量探测候选文件存在性，大幅减少 SFTP RTT 风暴
func probeExistingRemotePaths(ctx context.Context, lease *sshcore.Lease, paths []string) (map[string]bool, bool) {
	if lease == nil || lease.IsClosed() || len(paths) == 0 {
		return nil, false
	}
	sess, err := lease.NewAuxiliarySession(ctx)
	if err != nil {
		return nil, false
	}
	defer func() { _ = sess.Close() }()

	var sb strings.Builder
	sb.WriteString("sh -c 'echo __OK__")
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		if p == "" || seen[p] || strings.ContainsAny(p, "'\r\n") {
			continue
		}
		seen[p] = true
		sb.WriteString("; [ -f \"")
		sb.WriteString(strings.ReplaceAll(p, `"`, `\"`))
		sb.WriteString("\" ] && printf \"%s\\n\" \"")
		sb.WriteString(strings.ReplaceAll(p, `"`, `\"`))
		sb.WriteString("\"")
	}
	sb.WriteString("'")

	out, err := sess.CombinedOutput(sb.String())
	if err != nil && !strings.Contains(string(out), "__OK__") {
		return nil, false
	}
	found := make(map[string]bool, 8)
	hasMarker := false
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "__OK__" {
			hasMarker = true
			continue
		}
		if line != "" && seen[line] {
			found[line] = true
		}
	}
	return found, hasMarker
}

// parseRemoteMCPJSON 解析 ~/.claude.json 或 ~/.gemini/settings.json 中的 mcpServers 节点
func parseRemoteMCPJSON(agentID, sourceURI string, env envscan.Environment, raw string) []sftpRemoteMCPServer {
	clean := formats.StripJSONCComments(raw)
	var doc map[string]any
	if err := json.Unmarshal([]byte(clean), &doc); err != nil {
		return nil
	}
	serversObj, ok := doc["mcpServers"].(map[string]any)
	if !ok || len(serversObj) == 0 {
		return nil
	}
	names := make([]string, 0, len(serversObj))
	for name := range serversObj {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]sftpRemoteMCPServer, 0, len(names))
	for _, name := range names {
		entry, ok := serversObj[name].(map[string]any)
		if !ok {
			continue
		}
		srv := appcfg.MCPServerConfig{
			ID:            fmt.Sprintf("%s:%s:%s", env.ID, agentID, name),
			Name:          name,
			EnabledAgents: map[string]bool{agentID: true},
		}
		if v, ok := entry["command"].(string); ok {
			srv.Command = strings.TrimSpace(v)
		}
		if rawArgs, ok := entry["args"].([]any); ok {
			for _, a := range rawArgs {
				if s, ok := a.(string); ok {
					srv.Args = append(srv.Args, s)
				}
			}
		}
		for _, urlKey := range []string{"url", "httpUrl", "serverUrl"} {
			if u, ok := entry[urlKey].(string); ok && strings.TrimSpace(u) != "" {
				srv.URL = strings.TrimSpace(u)
				break
			}
		}
		if tp, ok := entry["type"].(string); ok && strings.TrimSpace(tp) != "" {
			srv.Transport = strings.ToLower(strings.TrimSpace(tp))
		} else if tp, ok := entry["transport"].(string); ok && strings.TrimSpace(tp) != "" {
			srv.Transport = strings.ToLower(strings.TrimSpace(tp))
		}
		if srv.Transport == "" {
			if srv.URL != "" {
				srv.Transport = "http"
			} else {
				srv.Transport = "stdio"
			}
		}
		if envMap, ok := entry["env"].(map[string]any); ok && len(envMap) > 0 {
			srv.Env = make(map[string]string, len(envMap))
			for k, v := range envMap {
				if s, ok := v.(string); ok {
					srv.Env[k] = s
				}
			}
		}
		if hdrMap, ok := entry["headers"].(map[string]any); ok && len(hdrMap) > 0 {
			srv.Headers = make(map[string]string, len(hdrMap))
			for k, v := range hdrMap {
				if s, ok := v.(string); ok {
					srv.Headers[k] = s
				}
			}
		}
		if disabled, ok := entry["disabled"].(bool); ok {
			srv.Disabled = disabled
		}
		if srv.Command == "" && srv.URL == "" {
			continue
		}
		out = append(out, sftpRemoteMCPServer{
			MCPServerConfig: srv,
			EnvID:           env.ID,
			EnvLabel:        env.Label,
			SourceAgent:     agentID,
			SourcePath:      sourceURI,
		})
	}
	return out
}

// parseRemoteCodexMCPTOML 解析 ~/.codex/config.toml 中的 [mcp_servers.<name>] 节点
func parseRemoteCodexMCPTOML(sourceURI string, env envscan.Environment, raw string) []sftpRemoteMCPServer {
	var doc map[string]any
	if _, err := toml.Decode(raw, &doc); err != nil {
		return nil
	}
	serversObj, ok := doc["mcp_servers"].(map[string]any)
	if !ok || len(serversObj) == 0 {
		return nil
	}
	names := make([]string, 0, len(serversObj))
	for name := range serversObj {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]sftpRemoteMCPServer, 0, len(names))
	for _, name := range names {
		entry, ok := serversObj[name].(map[string]any)
		if !ok {
			continue
		}
		srv := appcfg.MCPServerConfig{
			ID:            fmt.Sprintf("%s:codex:%s", env.ID, name),
			Name:          name,
			EnabledAgents: map[string]bool{"codex": true},
		}
		if v, ok := entry["command"].(string); ok {
			srv.Command = strings.TrimSpace(v)
		}
		if rawArgs, ok := entry["args"].([]any); ok {
			for _, a := range rawArgs {
				if s, ok := a.(string); ok {
					srv.Args = append(srv.Args, s)
				}
			}
		}
		if u, ok := entry["url"].(string); ok {
			srv.URL = strings.TrimSpace(u)
		}
		if srv.URL != "" {
			srv.Transport = "http"
		} else {
			srv.Transport = "stdio"
		}
		if envMap, ok := entry["env"].(map[string]any); ok && len(envMap) > 0 {
			srv.Env = make(map[string]string, len(envMap))
			for k, v := range envMap {
				if s, ok := v.(string); ok {
					srv.Env[k] = s
				}
			}
		}
		if hdrMap, ok := entry["http_headers"].(map[string]any); ok && len(hdrMap) > 0 {
			srv.Headers = make(map[string]string, len(hdrMap))
			for k, v := range hdrMap {
				if s, ok := v.(string); ok {
					srv.Headers[k] = s
				}
			}
		}
		if enabled, ok := entry["enabled"].(bool); ok {
			srv.Disabled = !enabled
		}
		if srv.Command == "" && srv.URL == "" {
			continue
		}
		out = append(out, sftpRemoteMCPServer{
			MCPServerConfig: srv,
			EnvID:           env.ID,
			EnvLabel:        env.Label,
			SourceAgent:     "codex",
			SourcePath:      sourceURI,
		})
	}
	return out
}

// discoverRemoteSessions 优先通过单次有界超时 SSH 批处理扫描远端会话历史元数据；不可执行 shell 时回退受限 SFTP 遍历
func discoverRemoteSessions(ctx context.Context, lease *sshcore.Lease, cli *sftp.Client, env envscan.Environment) []model.SessionMeta {
	scanCtx, cancel := context.WithTimeout(ctx, remoteSessionScanTimeout)
	defer cancel()

	if batchOut, ok := runRemoteSessionsBatchCmd(scanCtx, lease, env.HomeDir); ok {
		return parseRemoteSessionsBatchOutput(batchOut, lease.HostID, env.Label)
	}
	return discoverRemoteSessionsViaSFTP(scanCtx, cli, lease.HostID, env)
}

func runRemoteSessionsBatchCmd(ctx context.Context, lease *sshcore.Lease, homeDir string) (string, bool) {
	if lease == nil || lease.IsClosed() {
		return "", false
	}
	claudeRoot := shellPathExpr(path.Join(homeDir, ".claude/projects"))
	codexRoot := shellPathExpr(path.Join(homeDir, ".codex/sessions"))
	// 单次 SSH exec 批量扫描 Claude 与 Codex JSONL：兼容 GNU/BSD stat，并截取首行摘要
	script := fmt.Sprintf(
		`echo __SESS_OK__; `+
			`scan_root() { `+
			`ag="$1"; root="$2"; [ -d "$root" ] || return 0; `+
			`find "$root" -maxdepth %d -type f -name '*.jsonl' 2>/dev/null | head -n %d | while IFS= read -r f; do `+
			`st=$(stat -c '%%s	%%Y' "$f" 2>/dev/null || stat -f '%%z	%%m' "$f" 2>/dev/null || echo '0	0'); `+
			`ln=$(head -n 1 "$f" 2>/dev/null | tr '\r\n\t' '   ' | cut -c 1-512); `+
			`printf '%%s\t%%s\t%%s\t%%s\n' "$ag" "$f" "$st" "$ln"; `+
			`done; }; `+
			`scan_root claude %s; scan_root codex %s`,
		remoteSessionSFTPMaxDepth,
		remoteSessionMaxPerAgent,
		claudeRoot,
		codexRoot,
	)
	stdout, _, err := runAuxCommandLimited(ctx, lease, script, 2*1024*1024, 32*1024)
	text := string(stdout)
	if err != nil && !strings.Contains(text, "__SESS_OK__") {
		return "", false
	}
	if !strings.Contains(text, "__SESS_OK__") {
		return "", false
	}
	return text, true
}

// parseRemoteSessionsBatchOutput 解析远端批处理脚本输出的 TAB 分隔会话清单，产出带 EnvID="ssh:<hostID>" 的 SessionMeta
func parseRemoteSessionsBatchOutput(raw, hostID, envLabel string) []model.SessionMeta {
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(hostID) == "" {
		return nil
	}
	out := make([]model.SessionMeta, 0, 16)
	seen := make(map[string]bool, 16)
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "__SESS_OK__" {
			continue
		}
		parts := strings.SplitN(line, "\t", 5)
		if len(parts) < 4 {
			continue
		}
		agentID := strings.ToLower(strings.TrimSpace(parts[0]))
		remotePath := strings.TrimSpace(parts[1])
		if (agentID != "claude" && agentID != "codex") || remotePath == "" || seen[remotePath] {
			continue
		}
		seen[remotePath] = true

		size, _ := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
		mtimeSec, _ := strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 64)
		firstLine := ""
		if len(parts) >= 5 {
			firstLine = strings.TrimSpace(parts[4])
		}
		meta := buildRemoteSessionMeta(agentID, hostID, envLabel, remotePath, size, mtimeSec*1000, firstLine)
		out = append(out, meta)
	}
	sortRemoteSessionMetas(out)
	return out
}

func discoverRemoteSessionsViaSFTP(ctx context.Context, cli *sftp.Client, hostID string, env envscan.Environment) []model.SessionMeta {
	if cli == nil {
		return nil
	}
	roots := []struct {
		agentID string
		dir     string
	}{
		{"claude", path.Join(env.HomeDir, ".claude/projects")},
		{"codex", path.Join(env.HomeDir, ".codex/sessions")},
	}
	var out []model.SessionMeta
	var walk func(agentID, dir string, depth int)
	walk = func(agentID, dir string, depth int) {
		if ctx.Err() != nil || depth > remoteSessionSFTPMaxDepth || len(out) >= remoteSessionSFTPMaxFiles {
			return
		}
		infos, err := cli.ReadDir(dir)
		if err != nil {
			return
		}
		for _, info := range infos {
			if ctx.Err() != nil || len(out) >= remoteSessionSFTPMaxFiles {
				return
			}
			name := info.Name()
			if name == "." || name == ".." {
				continue
			}
			full := path.Join(dir, name)
			if info.IsDir() {
				walk(agentID, full, depth+1)
				continue
			}
			if !strings.HasSuffix(strings.ToLower(name), ".jsonl") {
				continue
			}
			firstLine := readRemoteFirstLineSFTP(cli, full, 2048)
			meta := buildRemoteSessionMeta(agentID, hostID, env.Label, full, info.Size(), info.ModTime().UnixMilli(), firstLine)
			out = append(out, meta)
		}
	}
	for _, r := range roots {
		walk(r.agentID, r.dir, 0)
	}
	sortRemoteSessionMetas(out)
	return out
}

func readRemoteFirstLineSFTP(cli *sftp.Client, remotePath string, maxBytes int64) string {
	f, err := cli.Open(remotePath)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil || len(raw) == 0 {
		return ""
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	for _, ln := range strings.Split(text, "\n") {
		t := strings.TrimSpace(ln)
		if t != "" {
			return t
		}
	}
	return ""
}

func buildRemoteSessionMeta(agentID, hostID, envLabel, remotePath string, size, mtimeMs int64, firstLine string) model.SessionMeta {
	envID := "ssh:" + hostID
	agentName := "Claude Code"
	format := "claude-jsonl"
	if agentID == "codex" {
		agentName = "Codex CLI"
		format = "codex-jsonl"
	}

	baseName := path.Base(remotePath)
	sessionID := strings.TrimSuffix(baseName, path.Ext(baseName))
	if sessionID == "" {
		sessionID = baseName
	}

	title, summary, projectDir, modelName, parsedID, parsedTS := parseRemoteSessionFirstLine(agentID, firstLine)
	if parsedID != "" {
		sessionID = parsedID
	}
	if projectDir == "" {
		parent := path.Base(path.Dir(remotePath))
		if parent != "" && parent != "." && parent != "/" && parent != "projects" && parent != "sessions" {
			projectDir = parent
		}
	}
	if title == "" {
		if summary != "" {
			title = truncateRemoteRunes(summary, 72)
		} else if projectDir != "" {
			title = path.Base(strings.TrimRight(projectDir, "/")) + " · " + truncateRemoteRunes(sessionID, 12)
		} else {
			title = agentName + " · " + truncateRemoteRunes(sessionID, 16)
		}
	}
	if summary == "" {
		summary = title
	}
	createdAt := mtimeMs
	if parsedTS > 0 {
		createdAt = parsedTS
	}
	lastActive := mtimeMs
	if lastActive <= 0 {
		lastActive = createdAt
	}

	resumeCmd := buildRemoteResumeCommand(agentID, sessionID)

	return model.SessionMeta{
		Key:           fmt.Sprintf("%s:%s:%s", envID, agentID, sessionID),
		AgentID:       agentID,
		AgentName:     agentName,
		EnvID:         envID,
		EnvLabel:      envLabel,
		SessionID:     sessionID,
		Title:         truncateRemoteRunes(title, 96),
		Summary:       truncateRemoteRunes(summary, 180),
		ProjectDir:    projectDir,
		Model:         modelName,
		CreatedAt:     createdAt,
		LastActiveAt:  lastActive,
		SourcePath:    sftpFormatRemoteURI(hostID, remotePath),
		SourceSize:    size,
		SourceMtime:   mtimeMs,
		ResumeCommand: resumeCmd,
		Format:        format,
	}
}

func parseRemoteSessionFirstLine(agentID, line string) (title, summary, projectDir, model, sessionID string, tsMs int64) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		// 非 JSON 文本或首行被截断时仍保留轻量可读摘要
		summary = truncateRemoteRunes(trimmed, 160)
		return
	}

	pickStr := func(m map[string]any, keys ...string) string {
		for _, k := range keys {
			if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	parseTS := func(raw string) int64 {
		if raw == "" {
			return 0
		}
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return t.UnixMilli()
		}
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			return t.UnixMilli()
		}
		return 0
	}

	sessionID = pickStr(obj, "sessionId", "session_id", "id")
	projectDir = pickStr(obj, "cwd", "projectDir", "project_dir")
	model = pickStr(obj, "model")
	title = pickStr(obj, "title", "summary")
	tsMs = parseTS(pickStr(obj, "timestamp", "created_at", "createdAt"))

	// Claude Code JSONL: message.content（字符串或 content block 数组）
	if msgObj, ok := obj["message"].(map[string]any); ok {
		if model == "" {
			model = pickStr(msgObj, "model")
		}
		if s, ok := msgObj["content"].(string); ok && strings.TrimSpace(s) != "" {
			summary = strings.TrimSpace(s)
		} else if blocks, ok := msgObj["content"].([]any); ok {
			for _, b := range blocks {
				if bm, ok := b.(map[string]any); ok {
					if txt := pickStr(bm, "text"); txt != "" {
						summary = txt
						break
					}
				}
			}
		}
	}

	// Codex CLI JSONL: payload.id / payload.cwd / payload.model / payload.instructions / payload.content
	if payload, ok := obj["payload"].(map[string]any); ok {
		if sessionID == "" {
			sessionID = pickStr(payload, "id", "session_id")
		}
		if projectDir == "" {
			projectDir = pickStr(payload, "cwd", "workdir")
		}
		if model == "" {
			model = pickStr(payload, "model")
		}
		if tsMs == 0 {
			tsMs = parseTS(pickStr(payload, "timestamp"))
		}
		if summary == "" {
			summary = pickStr(payload, "summary", "title", "text", "instructions")
		}
	}

	if summary == "" {
		summary = pickStr(obj, "summary", "text", "prompt", "content")
	}
	if title == "" && summary != "" {
		title = truncateRemoteRunes(summary, 72)
	}
	_ = agentID
	return
}

func buildRemoteResumeCommand(agentID, sessionID string) string {
	id := strings.TrimSpace(sessionID)
	if id == "" || strings.ContainsAny(id, " \t\r\n'\";|&$`") {
		return ""
	}
	switch agentID {
	case "claude":
		return "claude --resume " + shellSingleQuote(id)
	case "codex":
		return "codex resume " + shellSingleQuote(id)
	default:
		return ""
	}
}

func sortRemoteSessionMetas(items []model.SessionMeta) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].LastActiveAt != items[j].LastActiveAt {
			return items[i].LastActiveAt > items[j].LastActiveAt
		}
		return items[i].Key < items[j].Key
	})
}

func truncateRemoteRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	if maxRunes <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "..."
}

func extractRemoteVisualSummary(agentID string, format formats.Format, raw string) registry.VisualConfig {
	var v registry.VisualConfig
	if strings.TrimSpace(raw) == "" {
		return v
	}
	switch format {
	case formats.FormatJSON, formats.FormatJSONC:
		var obj map[string]any
		clean := formats.StripJSONCComments(raw)
		if err := json.Unmarshal([]byte(clean), &obj); err == nil {
			if s, ok := obj["model"].(string); ok {
				v.Model = s
			}
			if envObj, ok := obj["env"].(map[string]any); ok {
				if u, ok := envObj["ANTHROPIC_BASE_URL"].(string); ok && u != "" {
					v.BaseURL = u
				}
				if k, ok := envObj["ANTHROPIC_AUTH_TOKEN"].(string); ok && k != "" {
					v.APIKey = k
				} else if k, ok := envObj["ANTHROPIC_API_KEY"].(string); ok && k != "" {
					v.APIKey = k
				}
			}
			if u, ok := obj["baseURL"].(string); ok && v.BaseURL == "" {
				v.BaseURL = u
			}
		}
	case formats.FormatTOML, formats.FormatEnv:
		for _, line := range strings.Split(raw, "\n") {
			t := strings.TrimSpace(line)
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			k, val, ok := strings.Cut(t, "=")
			if !ok {
				continue
			}
			k = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(k, "export ")))
			val = strings.Trim(strings.TrimSpace(val), `"'`)
			switch k {
			case "model", "gemini_model", "default_model":
				if v.Model == "" {
					v.Model = val
				}
			case "base_url", "google_gemini_base_url", "openai_base_url", "anthropic_base_url":
				if v.BaseURL == "" {
					v.BaseURL = val
				}
			case "api_key", "gemini_api_key", "openai_api_key", "anthropic_api_key":
				if v.APIKey == "" {
					v.APIKey = val
				}
			}
		}
	}
	_ = agentID
	return v
}
