package sftpdrv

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
	codexdriver "agent_deck/internal/drivers/agents/codex"
	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/formats"
	"github.com/BurntSushi/toml"
	"github.com/pkg/sftp"
)

// RemoteMCPServer 描述从远端主机配置文件（Claude / Codex / Gemini）发现的 MCP 服务器条目
type RemoteMCPServer struct {
	appcfg.MCPServerConfig
	EnvID       string `json:"envId"`
	EnvLabel    string `json:"envLabel"`
	SourceAgent string `json:"sourceAgent"`
	SourcePath  string `json:"sourcePath"`
}

// RemoteDiscoveryResult 汇总单台在线 SSH 主机发现的远端环境、AI Agent 配置、Rules、MCP 与会话历史
type RemoteDiscoveryResult struct {
	Env        envscan.Environment
	Agents     []registry.DiscoveredAgent
	Rules      []model.RuleFile
	MCPServers []RemoteMCPServer
	Sessions   []model.SessionMeta
}

// RemotePathPrefix 统一标识挂入 AgentDeck 视图中的远端 SSH 文件 URI（格式 ssh://<hostID>/abs/path）
const RemotePathPrefix = "ssh://"

const (
	remoteSessionScanTimeout  = 8 * time.Second
	remoteSessionMaxPerAgent  = 60
	remoteSessionSFTPMaxFiles = 60
	remoteSessionSFTPMaxDepth = 4
	remoteSessionWindowBytes  = 256 * 1024
	remoteSessionBatchLimit   = 2 * remoteSessionMaxPerAgent * (2*remoteSessionWindowBytes + 16*1024)
)

// FormatRemoteURI 拼装远端文件 URI
func FormatRemoteURI(hostID, remotePath string) string {
	clean := path.Clean("/" + strings.TrimPrefix(remotePath, "/"))
	return RemotePathPrefix + hostID + clean
}

// ParseRemoteURI 解析 ssh://<hostID>/abs/path，若非远端 URI 返回 ok=false
func ParseRemoteURI(uri string) (hostID, remotePath string, ok bool) {
	if !strings.HasPrefix(uri, RemotePathPrefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(uri, RemotePathPrefix)
	idx := strings.IndexByte(rest, '/')
	if idx <= 0 {
		return "", "", false
	}
	return rest[:idx], rest[idx:], true
}

// DiscoverRemoteHost 复用已连接的 SSH/SFTP 会话探测远端 Linux 主机上的 AI Agent 配置、Rules、MCP 配置与会话历史元数据
func (m *Manager) DiscoverRemoteHost(ctx context.Context, lease *sshcore.Lease, stats *sshcore.RemoteStats) (RemoteDiscoveryResult, error) {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return RemoteDiscoveryResult{}, err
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
			uri := FormatRemoteURI(lease.HostID, rPath)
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
			Path:      FormatRemoteURI(lease.HostID, rPath),
			Exists:    true,
			Content:   raw,
			Size:      info.Size(),
		})
	}

	// 同步发现远端 MCP 服务器配置（~/.claude.json / ~/.codex/config.toml / ~/.gemini/settings.json）
	var mcpServers []RemoteMCPServer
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
		uri := FormatRemoteURI(lease.HostID, rPath)
		switch mc.format {
		case formats.FormatJSON:
			mcpServers = append(mcpServers, parseRemoteMCPJSON(mc.agentID, uri, env, raw)...)
		case formats.FormatTOML:
			mcpServers = append(mcpServers, parseRemoteCodexMCPTOML(uri, env, raw)...)
		}
	}

	// 同步发现远端 AI 对话历史元数据（~/.claude/projects/**/*.jsonl 与 ~/.codex/sessions/**/*.jsonl）
	remoteSessions := discoverRemoteSessions(ctx, lease, cli, env)

	return RemoteDiscoveryResult{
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
func parseRemoteMCPJSON(agentID, sourceURI string, env envscan.Environment, raw string) []RemoteMCPServer {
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

	out := make([]RemoteMCPServer, 0, len(names))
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
		out = append(out, RemoteMCPServer{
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
func parseRemoteCodexMCPTOML(sourceURI string, env envscan.Environment, raw string) []RemoteMCPServer {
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

	out := make([]RemoteMCPServer, 0, len(names))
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
		out = append(out, RemoteMCPServer{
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
	stdout, _, err := runAuxCommandLimited(ctx, lease, remoteSessionsBatchScript(homeDir), remoteSessionBatchLimit, 32*1024)
	text := string(stdout)
	if err != nil || !strings.HasSuffix(strings.TrimSpace(text), "__SESS_DONE__") {
		return "", false
	}
	return text, true
}

func remoteSessionsBatchScript(homeDir string) string {
	claudeRoot := shellPathExpr(path.Join(homeDir, ".claude/projects"))
	codexRoot := shellPathExpr(path.Join(homeDir, ".codex/sessions"))
	return fmt.Sprintf(
		`echo __SESS_OK_V2__; `+
			`scan_root() { `+
			`ag="$1"; root="$2"; [ -d "$root" ] || return 0; `+
			`find "$root" -maxdepth %d -type f -name '*.jsonl' 2>/dev/null | head -n %d | while IFS= read -r f; do `+
			`st=$(stat -c '%%s	%%Y' "$f" 2>/dev/null || stat -f '%%z	%%m' "$f" 2>/dev/null || echo '0	0'); `+
			`printf 'FILE\t%%s\t%%s\t%%s\n' "$ag" "$f" "$st"; `+
			`head -c %d "$f" 2>/dev/null | head -n 30 | while IFS= read -r hl || [ -n "$hl" ]; do [ -n "$hl" ] && printf 'HEAD\t%%s\n' "$hl"; done; `+
			`tail -c %d "$f" 2>/dev/null | tail -n 50 | while IFS= read -r tl || [ -n "$tl" ]; do [ -n "$tl" ] && printf 'TAIL\t%%s\n' "$tl"; done; `+
			`echo END; `+
			`done; }; `+
			`scan_root claude %s; scan_root codex %s; echo __SESS_DONE__`,
		remoteSessionSFTPMaxDepth,
		remoteSessionMaxPerAgent,
		remoteSessionWindowBytes,
		remoteSessionWindowBytes,
		claudeRoot,
		codexRoot,
	)
}

// parseRemoteSessionsBatchOutput 解析远端批处理脚本输出的会话清单（同时兼容 V2 首尾行帧与 V1 单行 TAB 格式），产出带 EnvID="ssh:<hostID>" 的 SessionMeta
func parseRemoteSessionsBatchOutput(raw, hostID, envLabel string) []model.SessionMeta {
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(hostID) == "" {
		return nil
	}
	out := make([]model.SessionMeta, 0, 16)
	seen := make(map[string]bool, 16)
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")

	if strings.Contains(raw, "__SESS_OK_V2__") {
		var (
			inFile     bool
			agentID    string
			remotePath string
			size       int64
			mtimeSec   int64
			headLines  []string
			tailLines  []string
		)
		flush := func() {
			if !inFile || remotePath == "" || seen[remotePath] {
				inFile = false
				return
			}
			seen[remotePath] = true
			out = append(out, buildRemoteSessionMetaFromLines(agentID, hostID, envLabel, remotePath, size, mtimeSec*1000, headLines, tailLines))
			inFile = false
			headLines = nil
			tailLines = nil
		}
		for _, line := range lines {
			if line == "" || line == "__SESS_OK_V2__" || line == "__SESS_OK__" {
				continue
			}
			switch {
			case strings.HasPrefix(line, "FILE\t"):
				flush()
				parts := strings.SplitN(line, "\t", 5)
				if len(parts) < 5 {
					continue
				}
				ag := strings.ToLower(strings.TrimSpace(parts[1]))
				rp := strings.TrimSpace(parts[2])
				if (ag != "claude" && ag != "codex") || rp == "" {
					continue
				}
				inFile = true
				agentID = ag
				remotePath = rp
				size, _ = strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 64)
				mtimeSec, _ = strconv.ParseInt(strings.TrimSpace(parts[4]), 10, 64)
				headLines = nil
				tailLines = nil
			case strings.HasPrefix(line, "HEAD\t"):
				if inFile {
					if ln := strings.TrimSpace(strings.TrimPrefix(line, "HEAD\t")); ln != "" {
						headLines = append(headLines, ln)
					}
				}
			case strings.HasPrefix(line, "TAIL\t"):
				if inFile {
					if ln := strings.TrimSpace(strings.TrimPrefix(line, "TAIL\t")); ln != "" {
						tailLines = append(tailLines, ln)
					}
				}
			case line == "END":
				flush()
			}
		}
		flush()
		sortRemoteSessionMetas(out)
		return out
	}

	for _, line := range lines {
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
			headLines, tailLines := readRemoteHeadTailLinesSFTP(cli, full, info.Size(), remoteSessionWindowBytes)
			meta := buildRemoteSessionMetaFromLines(agentID, hostID, env.Label, full, info.Size(), info.ModTime().UnixMilli(), headLines, tailLines)
			out = append(out, meta)
		}
	}
	for _, r := range roots {
		walk(r.agentID, r.dir, 0)
	}
	sortRemoteSessionMetas(out)
	return out
}

func readRemoteHeadTailLinesSFTP(cli *sftp.Client, remotePath string, fileSize, windowBytes int64) ([]string, []string) {
	f, err := cli.Open(remotePath)
	if err != nil {
		return nil, nil
	}
	defer func() { _ = f.Close() }()
	splitNonEmpty := func(raw []byte, dropFirstPartial bool) []string {
		text := strings.ReplaceAll(string(raw), "\r\n", "\n")
		parts := strings.Split(text, "\n")
		if dropFirstPartial && len(parts) > 1 {
			parts = parts[1:]
		}
		out := make([]string, 0, len(parts))
		for _, ln := range parts {
			if t := strings.TrimSpace(ln); t != "" {
				out = append(out, t)
			}
		}
		return out
	}
	headRaw, err := io.ReadAll(io.LimitReader(f, windowBytes))
	if err != nil || len(headRaw) == 0 {
		return nil, nil
	}
	headLines := splitNonEmpty(headRaw, false)
	if fileSize <= windowBytes {
		return headLines, headLines
	}
	tailStart := max(int64(0), fileSize-windowBytes-1)
	if _, serr := f.Seek(tailStart, io.SeekStart); serr != nil {
		return headLines, nil
	}
	tailRaw, terr := io.ReadAll(io.LimitReader(f, windowBytes+1))
	if terr != nil || len(tailRaw) == 0 {
		return headLines, nil
	}
	return headLines, splitNonEmpty(tailRaw, tailStart > 0)
}

func buildRemoteSessionMeta(agentID, hostID, envLabel, remotePath string, size, mtimeMs int64, firstLine string) model.SessionMeta {
	var lines []string
	if strings.TrimSpace(firstLine) != "" {
		lines = []string{firstLine}
	}
	return buildRemoteSessionMetaFromLines(agentID, hostID, envLabel, remotePath, size, mtimeMs, lines, lines)
}

func buildRemoteSessionMetaFromLines(agentID, hostID, envLabel, remotePath string, size, mtimeMs int64, headLines, tailLines []string) model.SessionMeta {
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

	parsed := parseRemoteSessionLines(agentID, headLines, tailLines)
	if parsed.sessionID != "" {
		sessionID = parsed.sessionID
	}
	projectDir := parsed.projectDir
	if projectDir == "" {
		parent := path.Base(path.Dir(remotePath))
		if parent != "" && parent != "." && parent != "/" && parent != "projects" && parent != "sessions" {
			projectDir = parent
		}
	}
	title := parsed.title
	if title == "" && parsed.firstUser != "" {
		title = truncateRemoteRunes(parsed.firstUser, 72)
	}
	if title == "" {
		if parsed.summary != "" {
			title = truncateRemoteRunes(parsed.summary, 72)
		} else if projectDir != "" {
			title = path.Base(strings.TrimRight(projectDir, "/")) + " · " + truncateRemoteRunes(sessionID, 12)
		} else {
			title = agentName + " · " + truncateRemoteRunes(sessionID, 16)
		}
	}
	summary := parsed.summary
	if summary == "" {
		summary = parsed.firstUser
	}
	if summary == "" {
		summary = title
	}
	createdAt := mtimeMs
	if parsed.createdAt > 0 {
		createdAt = parsed.createdAt
	}
	lastActive := mtimeMs
	if parsed.lastActiveAt > lastActive {
		lastActive = parsed.lastActiveAt
	}
	if lastActive <= 0 {
		lastActive = createdAt
	}

	resumeCmd := buildRemoteResumeCommand(agentID, sessionID)

	return model.SessionMeta{
		Key:             fmt.Sprintf("%s:%s:%s", envID, agentID, sessionID),
		AgentID:         agentID,
		AgentName:       agentName,
		EnvID:           envID,
		EnvLabel:        envLabel,
		SessionID:       sessionID,
		Title:           truncateRemoteRunes(title, 96),
		Summary:         truncateRemoteRunes(summary, 180),
		FirstMessage:    truncateRemoteRunes(parsed.firstUser, 160),
		LastMessage:     truncateRemoteRunes(parsed.lastMsg, 160),
		LastMessageRole: parsed.lastRole,
		EndStatus:       parsed.endStatus,
		ProjectDir:      projectDir,
		Model:           parsed.model,
		CreatedAt:       createdAt,
		LastActiveAt:    lastActive,
		SourcePath:      FormatRemoteURI(hostID, remotePath),
		SourceSize:      size,
		SourceMtime:     mtimeMs,
		ResumeCommand:   resumeCmd,
		Format:          format,
		MetaVersion:     model.CurrentSessionMetaVersion,
	}
}

type remoteSessionParsed struct {
	title        string
	summary      string
	firstUser    string
	lastMsg      string
	lastRole     string
	endStatus    string
	projectDir   string
	model        string
	sessionID    string
	createdAt    int64
	lastActiveAt int64
}

func remoteExtractText(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case []any:
		var parts []string
		for _, item := range x {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			typ, _ := m["type"].(string)
			if typ == "text" || typ == "input_text" || typ == "output_text" || typ == "" {
				if t, ok := m["text"].(string); ok && strings.TrimSpace(t) != "" {
					parts = append(parts, strings.TrimSpace(t))
				}
			}
		}
		return strings.TrimSpace(strings.Join(parts, " "))
	default:
		return ""
	}
}

func isRemoteInjectedUserPrompt(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return true
	}
	lower := strings.ToLower(t)
	for _, pfx := range []string{
		"<environment_context>",
		"<instructions>",
		"<permissions instructions>",
		"<collaboration_mode>",
		"<turn_aborted>",
		"<system-reminder>",
		"<local-command-",
		"<command-name>",
		"<ide_",
		"# agents.md",
		"[request interrupted",
	} {
		if strings.HasPrefix(lower, pfx) {
			return true
		}
	}
	return false
}

func remoteNormalizeStopStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "end_turn", "stop", "stop_sequence", "final_answer", "done":
		return model.SessionStatusCompleted
	case "tool_use", "tool_calls", "function_call":
		return model.SessionStatusToolPending
	case "max_tokens", "length", "max_output_tokens":
		return model.SessionStatusMaxTokens
	case "interrupted", "cancelled", "canceled", "aborted", "user_cancelled":
		return model.SessionStatusInterrupted
	case "error", "failed", "invalid":
		return model.SessionStatusError
	default:
		return model.SessionStatusUnknown
	}
}

func parseRemoteSessionLines(agentID string, headLines, tailLines []string) remoteSessionParsed {
	var out remoteSessionParsed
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
	asBool := func(v any) bool {
		b, _ := v.(bool)
		return b
	}

	// 1. 头部扫描：提取元数据与真实用户首句（绝不把 session_meta.instructions 等系统元数据当成第一句话）
	for _, rawLine := range headLines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(trimmed), &obj) != nil {
			continue
		}
		if out.sessionID == "" {
			out.sessionID = pickStr(obj, "sessionId", "session_id", "id")
		}
		if out.projectDir == "" {
			out.projectDir = pickStr(obj, "cwd", "projectDir", "project_dir")
		}
		if out.model == "" {
			out.model = pickStr(obj, "model")
		}
		if out.title == "" {
			out.title = pickStr(obj, "customTitle", "title", "summary")
		}
		if ts := parseTS(pickStr(obj, "timestamp", "created_at", "createdAt")); ts > 0 {
			if out.createdAt == 0 || ts < out.createdAt {
				out.createdAt = ts
			}
			if ts > out.lastActiveAt {
				out.lastActiveAt = ts
			}
		}

		recType := pickStr(obj, "type")
		if recType == "session_meta" {
			if payload, ok := obj["payload"].(map[string]any); ok {
				if out.sessionID == "" {
					out.sessionID = pickStr(payload, "id", "session_id")
				}
				if out.projectDir == "" {
					out.projectDir = pickStr(payload, "cwd", "workdir")
				}
				if out.model == "" {
					out.model = pickStr(payload, "model")
				}
				if ts := parseTS(pickStr(payload, "timestamp")); ts > 0 && out.createdAt == 0 {
					out.createdAt = ts
				}
			}
			continue
		}

		if agentID == "codex" {
			if payload, ok := obj["payload"].(map[string]any); ok {
				if out.sessionID == "" {
					out.sessionID = pickStr(payload, "id", "session_id")
				}
				if out.projectDir == "" {
					out.projectDir = pickStr(payload, "cwd", "workdir")
				}
				if out.model == "" {
					out.model = pickStr(payload, "model")
				}
				pType := pickStr(payload, "type")
				if out.firstUser == "" {
					if recType == "event_msg" && pType == "user_message" {
						if txt := codexdriver.SessionPromptText(pickStr(payload, "message")); txt != "" {
							out.firstUser = txt
						}
					} else if recType == "response_item" && pType == "message" && pickStr(payload, "role") == "user" {
						if txt := codexdriver.SessionPromptText(remoteExtractText(payload["content"])); txt != "" {
							out.firstUser = txt
						}
					}
				}
			}
		} else {
			if asBool(obj["isSidechain"]) || asBool(obj["isMeta"]) || asBool(obj["isCompactSummary"]) {
				continue
			}
			if msgObj, ok := obj["message"].(map[string]any); ok {
				if out.model == "" {
					if m := pickStr(msgObj, "model"); m != "" && m != "<synthetic>" {
						out.model = m
					}
				}
				role := pickStr(msgObj, "role")
				if role == "" {
					role = recType
				}
				if role == "user" && out.firstUser == "" {
					if txt := remoteExtractText(msgObj["content"]); !isRemoteInjectedUserPrompt(txt) {
						out.firstUser = txt
					}
				}
			}
		}
	}

	// 2. 尾部逆序扫描：提取最新活跃时间、最后一句、角色与结束状态
	decidedEnd := false
	titleFound, pathFound := false, false
	for i := len(tailLines) - 1; i >= 0; i-- {
		trimmed := strings.TrimSpace(tailLines[i])
		if trimmed == "" {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(trimmed), &obj) != nil {
			continue
		}
		if ts := parseTS(pickStr(obj, "timestamp", "created_at", "createdAt")); ts > out.lastActiveAt {
			out.lastActiveAt = ts
		}
		recType := pickStr(obj, "type")
		if recType == "custom-title" {
			if ct := pickStr(obj, "customTitle"); ct != "" && !titleFound {
				out.title = ct
				titleFound = true
			}
			continue
		}
		if recType == "relocated" {
			if cwd := pickStr(obj, "relocatedCwd"); cwd != "" && !pathFound {
				out.projectDir = cwd
				pathFound = true
			}
			continue
		}

		if agentID == "codex" {
			payload, ok := obj["payload"].(map[string]any)
			if !ok {
				continue
			}
			if recType == "turn_context" && out.model == "" {
				out.model = pickStr(payload, "model")
				continue
			}
			pType := pickStr(payload, "type")
			switch recType {
			case "event_msg":
				switch pType {
				case "turn_aborted":
					reason := pickStr(payload, "reason")
					if reason == "" {
						reason = "interrupted"
					}
					if !decidedEnd {
						out.endStatus = model.SessionStatusInterrupted
						decidedEnd = true
					}
					if out.lastMsg == "" {
						out.lastMsg = "Turn aborted: " + reason
						out.lastRole = "system"
					}
				case "task_complete":
					if !decidedEnd {
						out.endStatus = model.SessionStatusCompleted
						decidedEnd = true
					}
					if out.lastMsg == "" {
						if txt := pickStr(payload, "last_agent_message"); txt != "" {
							out.lastMsg = txt
							out.lastRole = "assistant"
						}
					}
				case "agent_message":
					if txt := pickStr(payload, "message"); txt != "" {
						if !decidedEnd {
							out.endStatus = model.SessionStatusCompleted
							decidedEnd = true
						}
						if out.lastMsg == "" {
							out.lastMsg = txt
							out.lastRole = "assistant"
						}
					}
				case "user_message":
					if txt := codexdriver.SessionPromptText(pickStr(payload, "message")); txt != "" {
						if !decidedEnd {
							out.endStatus = model.SessionStatusWaitingReply
							decidedEnd = true
						}
						if out.lastMsg == "" {
							out.lastMsg = txt
							out.lastRole = "user"
						}
					}
				}
			case "response_item":
				switch pType {
				case "message":
					role := pickStr(payload, "role")
					txt := remoteExtractText(payload["content"])
					if txt == "" {
						continue
					}
					if role == "user" {
						if strings.HasPrefix(txt, "<turn_aborted>") {
							if !decidedEnd {
								out.endStatus = model.SessionStatusInterrupted
								decidedEnd = true
							}
							continue
						}
						txt = codexdriver.SessionPromptText(txt)
						if txt == "" {
							continue
						}
						if !decidedEnd {
							out.endStatus = model.SessionStatusWaitingReply
							decidedEnd = true
						}
						if out.lastMsg == "" {
							out.lastMsg = txt
							out.lastRole = "user"
						}
					} else if role == "assistant" {
						if !decidedEnd {
							if st := remoteNormalizeStopStatus(pickStr(payload, "phase")); st != model.SessionStatusUnknown {
								out.endStatus = st
							} else {
								out.endStatus = model.SessionStatusCompleted
							}
							decidedEnd = true
						}
						if out.lastMsg == "" {
							out.lastMsg = txt
							out.lastRole = "assistant"
						}
					}
				case "function_call", "custom_tool_call", "local_shell_call":
					if !decidedEnd {
						out.endStatus = model.SessionStatusToolPending
						decidedEnd = true
					}
					if out.lastMsg == "" {
						name := pickStr(payload, "name")
						if name == "" {
							name = pType
						}
						out.lastMsg = "[" + name + "]"
						out.lastRole = "tool"
					}
				case "function_call_output", "custom_tool_call_output":
					txt := remoteExtractText(payload["output"])
					isErr := strings.HasPrefix(txt, "apply_patch verification failed") ||
						strings.HasPrefix(txt, "patch rejected") ||
						(strings.Contains(txt, "Process exited with code ") && !strings.Contains(txt, "Process exited with code 0"))
					if !decidedEnd {
						if isErr {
							out.endStatus = model.SessionStatusError
						} else {
							out.endStatus = model.SessionStatusToolPending
						}
						decidedEnd = true
					}
					if out.lastMsg == "" && txt != "" {
						out.lastMsg = txt
						out.lastRole = "tool"
					}
				}
			}
		} else {
			if recType == "system" && !asBool(obj["isSidechain"]) && pickStr(obj, "subtype") == "stop_hook_summary" {
				if errs, ok := obj["hookErrors"].([]any); ok && len(errs) > 0 {
					var parts []string
					for _, e := range errs {
						if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
							parts = append(parts, strings.TrimSpace(s))
						}
					}
					if len(parts) > 0 {
						if !decidedEnd {
							out.endStatus = model.SessionStatusError
							decidedEnd = true
						}
						if out.lastMsg == "" {
							out.lastMsg = strings.Join(parts, " ")
							out.lastRole = "system"
						}
					}
				}
				continue
			}
			if asBool(obj["isSidechain"]) || asBool(obj["isMeta"]) || asBool(obj["isCompactSummary"]) {
				continue
			}
			msgObj, ok := obj["message"].(map[string]any)
			if !ok {
				continue
			}
			if out.model == "" {
				if m := pickStr(msgObj, "model"); m != "" && m != "<synthetic>" {
					out.model = m
				}
			}
			role := pickStr(msgObj, "role")
			if role == "" {
				role = recType
			}
			if role == "assistant" {
				txt := remoteExtractText(msgObj["content"])
				toolLabel := ""
				if blocks, ok := msgObj["content"].([]any); ok {
					for j := len(blocks) - 1; j >= 0; j-- {
						if bm, ok := blocks[j].(map[string]any); ok && pickStr(bm, "type") == "tool_use" {
							if n := pickStr(bm, "name"); n != "" {
								toolLabel = "[" + n + "]"
								break
							}
						}
					}
				}
				if !decidedEnd {
					if st := remoteNormalizeStopStatus(pickStr(msgObj, "stop_reason")); st != model.SessionStatusUnknown {
						out.endStatus = st
						decidedEnd = true
					} else if txt != "" {
						out.endStatus = model.SessionStatusCompleted
						decidedEnd = true
					} else if toolLabel != "" {
						out.endStatus = model.SessionStatusToolPending
						decidedEnd = true
					}
				}
				if out.lastMsg == "" {
					if txt != "" {
						out.lastMsg = txt
						out.lastRole = "assistant"
					} else if toolLabel != "" {
						out.lastMsg = toolLabel
						out.lastRole = "tool"
					}
				}
			} else if role == "user" {
				txt := remoteExtractText(msgObj["content"])
				toolUseRes, _ := obj["toolUseResult"].(map[string]any)
				interrupted := (toolUseRes != nil && asBool(toolUseRes["interrupted"])) || strings.HasPrefix(txt, "[Request interrupted by user")
				hasToolRes := false
				toolErr := false
				toolOut := ""
				if blocks, ok := msgObj["content"].([]any); ok {
					for j := len(blocks) - 1; j >= 0; j-- {
						if bm, ok := blocks[j].(map[string]any); ok && pickStr(bm, "type") == "tool_result" {
							hasToolRes = true
							if asBool(bm["is_error"]) {
								toolErr = true
							}
							if toolOut == "" {
								toolOut = remoteExtractText(bm["content"])
							}
						}
					}
				}
				if interrupted {
					if !decidedEnd {
						out.endStatus = model.SessionStatusInterrupted
						decidedEnd = true
					}
					if out.lastMsg == "" {
						out.lastMsg = txt
						if out.lastMsg == "" {
							out.lastMsg = "[Request interrupted by user]"
						}
						out.lastRole = "system"
					}
				} else if txt != "" && !isRemoteInjectedUserPrompt(txt) {
					if !decidedEnd {
						out.endStatus = model.SessionStatusWaitingReply
						decidedEnd = true
					}
					if out.lastMsg == "" {
						out.lastMsg = txt
						out.lastRole = "user"
					}
				} else if hasToolRes {
					if !decidedEnd {
						if toolErr {
							out.endStatus = model.SessionStatusError
						} else {
							out.endStatus = model.SessionStatusToolPending
						}
						decidedEnd = true
					}
					if out.lastMsg == "" && toolOut != "" {
						out.lastMsg = toolOut
						out.lastRole = "tool"
					}
				}
			}
		}
	}

	if out.summary == "" {
		out.summary = out.lastMsg
		if out.summary == "" {
			out.summary = out.firstUser
		}
	}
	return out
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
