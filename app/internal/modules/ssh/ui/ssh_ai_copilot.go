package ui

import (
	"agent_deck/internal/core/uikit"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/drivers/ssh"
	termemu "agent_deck/internal/drivers/terminal/emu"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
)

const (
	sshLogRedactedToken = "[REDACTED]"
	maxSSHLogFTSBytes   = 256 * 1024
	maxSSHLogRawPreTrim = 2 * 1024 * 1024
	sshLogKVNamespace   = "sshlog"
	maxSSHLogMetaCache  = 2048
	sshAICopilotTimeout = 30 * time.Second
)

var (
	reRedactedPEMBlock = regexp.MustCompile(`(?s)-----BEGIN\s+[A-Z0-9 -]*PRIVATE KEY-----.*?-----END\s+[A-Z0-9 -]*PRIVATE KEY-----`)
	reRedactedPEMTrunc = regexp.MustCompile(`-----BEGIN\s+[A-Z0-9 -]*PRIVATE KEY-----(?:\r?\n(?:Proc-Type:[^\r\n]*|DEK-Info:[^\r\n]*|[A-Za-z0-9+/=]{12,}|\s*))+`)
	reRedactedURLCreds = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]{1,15}://[^/\s:@"'<>]+:)([^@\s"'<>]+)(@)`)
	reRedactedAuthHdr  = regexp.MustCompile(`(?i)(\bauthorization\s*[:=]\s*(?:bearer|basic|token)\s+)([^\s"';,]+)`)
	reRedactedBearer   = regexp.MustCompile(`(?i)\b(bearer\s+)([A-Za-z0-9._~+/=-]{8,})`)
	reRedactedAPIKey   = regexp.MustCompile(`\b(?:sk-(?:proj-|ant-api\d+-|live-|test-)?[A-Za-z0-9_-]{8,}|gh[pousr]_[A-Za-z0-9]{8,}|github_pat_[A-Za-z0-9_]{12,}|AIza[0-9A-Za-z_-]{12,}|(?:AKIA|ASIA)[0-9A-Z]{16}|xox[baprs]-[0-9A-Za-z-]{10,}|glpat-[0-9A-Za-z_-]{10,}|hf_[A-Za-z0-9]{16,}|eyJ[A-Za-z0-9_-]{6,}\.eyJ[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_=-]{6,})`)
	reRedactedMySQLPwd = regexp.MustCompile(`(?i)\b((?:mysql|mysqldump|mariadb)\b[^\r\n;|&]*?\s+-p)('[^']*'|"[^"]*"|[^\s;|&'"]+)`)
	reRedactedSSHPass  = regexp.MustCompile(`(?i)\b(sshpass\b[^\r\n;|&]*?\s+-p\s*)('[^']*'|"[^"]*"|\S+)`)
	reRedactedCurlUser = regexp.MustCompile(`(?i)\b(curl\b[^\r\n;|&]*?\s+(?:-u|--user)\s+['"]?[^:\s'"]+:)([^'\s"|;&]+)`)
	reRedactedCLIFlag  = regexp.MustCompile(`(?i)(\b--?(?:password|passwd|secret|token)\s+)('[^']*'|"[^"]*"|[^\s;|&'"]+)`)
	reRedactedJSONKV   = regexp.MustCompile(`(?i)("[a-z0-9_.-]*(?:password|passwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key)"\s*:\s*)"([^"\r\n]*)"`)
	reRedactedEqKV     = regexp.MustCompile(`(?i)(\b[a-z0-9_.-]*(?:password|passwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key)\b\s*=\s*)(\[REDACTED\]|"[^"\r\n]*"|'[^'\r\n]*'|[^\s,;&|"')\]}]+)`)
	reRedactedColonKV  = regexp.MustCompile(`(?i)((?:^|[\s,{])(?:x-api-key|api[_-]?key|access[_-]?key|client[_-]?secret|auth[_-]?token|password|passwd|secret|token)\s*:\s*)(\[REDACTED\]|"[^"\r\n]*"|'[^'\r\n]*'|[^\s,;&|"')\]}]+)`)
)

// RedactSSHLogSecrets 彻底脱敏 SSH 日志中的私钥、Token、API Key、URL 密码与命令行凭据
func RedactSSHLogSecrets(raw string) string {
	if raw == "" {
		return ""
	}
	s := reRedactedPEMBlock.ReplaceAllString(raw, sshLogRedactedToken)
	s = reRedactedPEMTrunc.ReplaceAllString(s, sshLogRedactedToken)
	s = reRedactedURLCreds.ReplaceAllString(s, "${1}"+sshLogRedactedToken+"${3}")
	s = replaceSubmatchRedacted(reRedactedAuthHdr, s)
	s = replaceSubmatchRedacted(reRedactedBearer, s)
	s = reRedactedAPIKey.ReplaceAllString(s, sshLogRedactedToken)
	s = replaceSubmatchRedacted(reRedactedMySQLPwd, s)
	s = replaceSubmatchRedacted(reRedactedSSHPass, s)
	s = replaceSubmatchRedacted(reRedactedCurlUser, s)
	s = replaceSubmatchRedacted(reRedactedCLIFlag, s)
	s = reRedactedJSONKV.ReplaceAllStringFunc(s, func(m string) string {
		sub := reRedactedJSONKV.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		if strings.TrimSpace(sub[2]) == sshLogRedactedToken {
			return m
		}
		return sub[1] + `"` + sshLogRedactedToken + `"`
	})
	s = replaceSubmatchRedacted(reRedactedEqKV, s)
	s = replaceSubmatchRedacted(reRedactedColonKV, s)
	return s
}

func replaceSubmatchRedacted(re *regexp.Regexp, src string) string {
	return re.ReplaceAllStringFunc(src, func(m string) string {
		sub := re.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		val := strings.Trim(strings.TrimSpace(sub[2]), `"'`)
		if val == "" || val == sshLogRedactedToken {
			return m
		}
		return sub[1] + sshLogRedactedToken
	})
}

type sshLogDocMeta struct {
	Key       string `json:"key"`
	HostID    string `json:"hostId"`
	HostName  string `json:"hostName"`
	Title     string `json:"title"`
	Summary   string `json:"summary"`
	CreatedAt int64  `json:"createdAt"`
}

var (
	sshLogMetaMu    sync.RWMutex
	sshLogMetaCache = make(map[string]sshLogDocMeta, 128)
	sshLogMetaOrder = make([]string, 0, 128)
)

func putSSHLogMetaCache(meta sshLogDocMeta) {
	if meta.Key == "" {
		return
	}
	sshLogMetaMu.Lock()
	defer sshLogMetaMu.Unlock()
	if _, exists := sshLogMetaCache[meta.Key]; !exists {
		sshLogMetaOrder = append(sshLogMetaOrder, meta.Key)
		if len(sshLogMetaOrder) > maxSSHLogMetaCache {
			evict := sshLogMetaOrder[0]
			sshLogMetaOrder = sshLogMetaOrder[1:]
			delete(sshLogMetaCache, evict)
		}
	}
	sshLogMetaCache[meta.Key] = meta
}

func getSSHLogMetaCache(key string) (sshLogDocMeta, bool) {
	sshLogMetaMu.RLock()
	defer sshLogMetaMu.RUnlock()
	m, ok := sshLogMetaCache[key]
	return m, ok
}

func (a *Module) sshSearchEngine() *storage.SearchEngine {
	if a == nil {
		return nil
	}
	if h := a.hub(); h != nil && h.Search != nil {
		return h.Search
	}
	return nil
}

func (a *Module) sshKVStore() *storage.KVStore {
	if a == nil {
		return nil
	}
	if h := a.hub(); h != nil && h.KV != nil {
		return h.KV
	}
	return nil
}

func encodeSSHLogDocKey(hostID string) string {
	escHost := url.PathEscape(strings.TrimSpace(hostID))
	if escHost == "" {
		escHost = "unknown"
	}
	shortID := strings.ReplaceAll(uuid.NewString(), "-", "")
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}
	return fmt.Sprintf("ssh_log|%s|%d|%s", escHost, time.Now().UnixMilli(), shortID)
}

func decodeSSHLogHostID(docKey string) string {
	parts := strings.Split(docKey, "|")
	if len(parts) < 2 || parts[0] != "ssh_log" {
		return ""
	}
	hostID, err := url.PathUnescape(parts[1])
	if err != nil {
		return parts[1]
	}
	return hostID
}

func truncateTailUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func buildSSHLogSummary(redacted string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 180
	}
	lines := strings.Split(strings.ReplaceAll(redacted, "\r\n", "\n"), "\n")
	var picked []string
	for i := len(lines) - 1; i >= 0 && len(picked) < 3; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		picked = append(picked, line)
	}
	for i, j := 0, len(picked)-1; i < j; i, j = i+1, j-1 {
		picked[i], picked[j] = picked[j], picked[i]
	}
	joined := strings.Join(picked, " | ")
	if joined == "" {
		joined = strings.TrimSpace(redacted)
	}
	return uikit.TruncateText(joined, maxRunes)
}

func archiveSSHLogDoc(eng *storage.SearchEngine, kv *storage.KVStore, hostID, hostName, title, rawContent string) error {
	if eng == nil {
		return nil
	}
	trimmed := strings.TrimSpace(rawContent)
	if trimmed == "" {
		return nil
	}
	if len(trimmed) > maxSSHLogRawPreTrim {
		trimmed = truncateTailUTF8(trimmed, maxSSHLogRawPreTrim)
	}
	redacted := RedactSSHLogSecrets(trimmed)
	if len(redacted) > maxSSHLogFTSBytes {
		redacted = truncateTailUTF8(redacted, maxSSHLogFTSBytes)
	}
	cleanHostID := strings.TrimSpace(hostID)
	cleanHostName := firstNonEmpty(strings.TrimSpace(hostName), cleanHostID, "ssh")
	cleanTitle := RedactSSHLogSecrets(firstNonEmpty(strings.TrimSpace(title), cleanHostName))
	summary := buildSSHLogSummary(redacted, 180)
	docKey := encodeSSHLogDocKey(cleanHostID)

	doc := storage.SearchDoc{
		Key:        docKey,
		DocType:    "ssh_log",
		AgentID:    "ssh",
		EnvID:      "ssh:" + cleanHostID,
		Title:      cleanTitle,
		Summary:    summary,
		ProjectDir: cleanHostName,
		Body:       redacted,
	}
	if err := eng.UpsertDocsBatch([]storage.SearchDoc{doc}); err != nil {
		return err
	}
	meta := sshLogDocMeta{
		Key:       docKey,
		HostID:    cleanHostID,
		HostName:  cleanHostName,
		Title:     cleanTitle,
		Summary:   summary,
		CreatedAt: time.Now().Unix(),
	}
	putSSHLogMetaCache(meta)
	if kv != nil {
		if rawMeta, merr := json.Marshal(meta); merr == nil {
			_ = kv.Put(sshLogKVNamespace, docKey, rawMeta)
		}
	}
	return nil
}

// archiveSSHLogToFTSAsync 后台脱敏截断并归档 SSH 会话日志到统一五层存储 FTS5 + Zvec 混合索引
func (a *Module) archiveSSHLogToFTSAsync(hostID, hostName, title, rawContent string) {
	if a == nil || !a.sshCfg.IndexLogsToFTS || a.isDemo() {
		return
	}
	eng := a.sshSearchEngine()
	if eng == nil || strings.TrimSpace(rawContent) == "" {
		return
	}
	kv := a.sshKVStore()
	go func() {
		_ = archiveSSHLogDoc(eng, kv, hostID, hostName, title, rawContent)
	}()
}

// archiveTabLogIfEnabled 在会话结束、关闭或重连前自动将终端日志脱敏归档到 FTS5（单会话去重防重复索引）
func (a *Module) archiveTabLogIfEnabled(tab *sshTerminalTab) {
	if tab == nil {
		return
	}
	a.archiveTabSessionLog(tab, tab.session, false)
}

func (a *Module) archiveTabSessionLog(tab *sshTerminalTab, sess *termemu.Session, syncArchive bool) {
	if a == nil || tab == nil || sess == nil || tab.logArchived || !a.sshCfg.IndexLogsToFTS || a.isDemo() {
		return
	}
	eng := a.sshSearchEngine()
	if eng == nil {
		return
	}
	transcript := sess.ExportTranscript()
	if strings.TrimSpace(transcript) == "" {
		return
	}
	tab.logArchived = true
	if syncArchive {
		_ = archiveSSHLogDoc(eng, a.sshKVStore(), tab.HostID, tab.HostName, tab.Title, transcript)
		return
	}
	a.archiveSSHLogToFTSAsync(tab.HostID, tab.HostName, tab.Title, transcript)
}

// searchSSHLogsInFTS 通过混合搜索引擎检索脱敏后的 SSH 历史日志并缓存结果供命令面板使用
func (a *Module) searchSSHLogsInFTS(query string) []sshLogSearchHit {
	q := strings.TrimSpace(query)
	if q == "" {
		if a != nil && a.sshWS != nil {
			a.sshWS.logSearchQuery = ""
			a.sshWS.logSearchHits = nil
		}
		return nil
	}
	if a != nil && a.isDemo() {
		hits := demoSSHLogSearchHits(q)
		if a.sshWS != nil {
			a.sshWS.logSearchQuery = q
			a.sshWS.logSearchHits = hits
		}
		return hits
	}
	eng := a.sshSearchEngine()
	if eng == nil {
		if a != nil && a.sshWS != nil {
			a.sshWS.logSearchQuery = q
			a.sshWS.logSearchHits = nil
		}
		return nil
	}
	rawHits, err := eng.Search(storage.HybridQuery{
		Text:    q,
		DocType: "ssh_log",
		Limit:   30,
	})
	if err != nil {
		if a != nil && a.sshWS != nil {
			a.sshWS.logSearchQuery = q
			a.sshWS.logSearchHits = nil
		}
		return nil
	}
	kv := a.sshKVStore()
	hits := make([]sshLogSearchHit, 0, len(rawHits))
	for _, h := range rawHits {
		meta, ok := getSSHLogMetaCache(h.Key)
		if !ok && kv != nil {
			if raw, found, gerr := kv.Get(sshLogKVNamespace, h.Key); gerr == nil && found {
				if json.Unmarshal(raw, &meta) == nil {
					putSSHLogMetaCache(meta)
				}
			}
		}
		hostID := meta.HostID
		if hostID == "" {
			hostID = decodeSSHLogHostID(h.Key)
		}
		hostName := meta.HostName
		if hostName == "" && hostID != "" && a != nil {
			if hp, found := a.findSSHHost(hostID); found {
				hostName = hp.Name
			}
		}
		hostName = firstNonEmpty(hostName, hostID, "ssh")
		title := firstNonEmpty(meta.Title, hostName, h.Key)
		hits = append(hits, sshLogSearchHit{
			Key:       h.Key,
			HostID:    hostID,
			HostName:  hostName,
			Title:     title,
			Summary:   meta.Summary,
			MatchKind: h.MatchKind,
			Score:     h.Score,
		})
	}
	if a != nil && a.sshWS != nil {
		a.sshWS.logSearchQuery = q
		a.sshWS.logSearchHits = hits
	}
	return hits
}

func demoSSHLogSearchHits(query string) []sshLogSearchHit {
	samples := []sshLogSearchHit{
		{
			Key:       "ssh_log|ssh-gpu-01|demo-1",
			HostID:    "ssh-gpu-01",
			HostName:  "prod-gpu-01",
			Title:     "vllm-worker.service · CUDA OOM recovery",
			Summary:   "torch.cuda.OutOfMemoryError: CUDA out of memory; restarted worker with --gpu-memory-utilization 0.85",
			MatchKind: "hybrid",
			Score:     0.96,
		},
		{
			Key:       "ssh_log|ssh-web-01|demo-2",
			HostID:    "ssh-web-01",
			HostName:  "prod-edge-01",
			Title:     "nginx upstream 502 Bad Gateway check",
			Summary:   "connect() failed (111: Connection refused) while connecting to upstream http://127.0.0.1:8080/health",
			MatchKind: "fts",
			Score:     0.89,
		},
		{
			Key:       "ssh_log|ssh-db-01|demo-3",
			HostID:    "ssh-db-01",
			HostName:  "staging-db-01",
			Title:     "PostgreSQL slow query & disk usage audit",
			Summary:   "df -h /var/lib/postgresql 88% used; vacuum analyze completed in 4.2s",
			MatchKind: "fts",
			Score:     0.81,
		},
	}
	lowQ := strings.ToLower(strings.TrimSpace(query))
	out := make([]sshLogSearchHit, 0, len(samples))
	for _, s := range samples {
		hay := strings.ToLower(s.HostName + " " + s.Title + " " + s.Summary)
		if strings.Contains(hay, lowQ) {
			out = append(out, s)
		}
	}
	return out
}

// --- AI 终端运维副驾：端点解析、HTTP 调用、命令提取与离线诊断包 ---

func sshDefaultModelForProtocol(proto string) string {
	if strings.EqualFold(proto, string(appcfg.ProtocolAnthropicMessages)) || strings.EqualFold(proto, "anthropic") {
		return "claude-3-5-sonnet-latest"
	}
	return "gpt-4o-mini"
}

func firstNonEmptySlice(items []string) string {
	for _, item := range items {
		if v := strings.TrimSpace(item); v != "" {
			return v
		}
	}
	return ""
}

func hasExplicitVersionSuffix(base string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(base), "/")
	if trimmed == "" {
		return false
	}
	pathPart := trimmed
	if u, err := url.Parse(trimmed); err == nil && u.Host != "" {
		pathPart = strings.TrimRight(u.Path, "/")
	}
	low := strings.ToLower(pathPart)
	if low == "" {
		return false
	}
	for _, suffix := range []string{
		"/api/paas/v4",
		"/api/v3",
		"/v1beta/openai",
		"/v1beta",
		"/v1alpha",
		"/openai",
		"/v1",
		"/v2",
		"/v3",
		"/v4",
	} {
		if strings.HasSuffix(low, suffix) {
			return true
		}
	}
	return false
}

func normalizeSSHAIChatEndpoint(baseURL, protocol string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return ""
	}
	low := strings.ToLower(base)
	if strings.EqualFold(protocol, string(appcfg.ProtocolAnthropicMessages)) || strings.EqualFold(protocol, "anthropic") {
		if strings.HasSuffix(low, "/messages") {
			return base
		}
		if hasExplicitVersionSuffix(base) {
			return base + "/messages"
		}
		return base + "/v1/messages"
	}
	if strings.HasSuffix(low, "/chat/completions") {
		return base
	}
	if hasExplicitVersionSuffix(base) {
		return base + "/chat/completions"
	}
	return base + "/v1/chat/completions"
}

func formatLocalGatewayBaseURL(listenAddr string) string {
	addr := strings.TrimSpace(listenAddr)
	if addr == "" {
		addr = "127.0.0.1:18787"
	}
	if strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://") {
		return normalizeSSHAIChatEndpoint(addr, string(appcfg.ProtocolOpenAIChat))
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr + "/v1/chat/completions"
	}
	host = strings.TrimSpace(host)
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/v1/chat/completions"
}

// resolveSSHAIEndpoint 优先选用运行中的本地网关，其次回退到已启用上游供应商或已配置方案
func (a *Module) resolveSSHAIEndpoint() (baseURL, apiKey, model, protocol string, ok bool) {
	if a == nil {
		return "", "", "", "", false
	}

	// 1. 优先检测运行中的 AgentDeck 本地代理网关
	if gw, ok := host.UseService[host.GatewayRuntimePort](a.host); ok && gw != nil && gw.Running() {
		addr := firstNonEmpty(strings.TrimSpace(gw.Addr()), strings.TrimSpace(a.hostConfig().Gateway.ListenAddr), "127.0.0.1:18787")
		endpoint := formatLocalGatewayBaseURL(addr)
		gwKey := strings.TrimSpace(a.hostConfig().Gateway.AuthToken)
		chosenModel := a.preferredSSHAIModel(string(appcfg.ProtocolOpenAIChat))
		return endpoint, gwKey, chosenModel, string(appcfg.ProtocolOpenAIChat), true
	}

	// 2. 检查 Gateway.Upstreams 中已启用的 OpenAI Compatible / Anthropic Messages 上游
	upstreams := make([]appcfg.GatewayUpstream, 0, len(a.hostConfig().Gateway.Upstreams))
	for _, u := range a.hostConfig().Gateway.Upstreams {
		if !u.Enabled || strings.TrimSpace(u.BaseURL) == "" {
			continue
		}
		if u.Protocol != "" && u.Protocol != appcfg.ProtocolOpenAIChat && u.Protocol != appcfg.ProtocolAnthropicMessages {
			continue
		}
		upstreams = append(upstreams, u)
	}
	if len(upstreams) > 0 {
		sort.SliceStable(upstreams, func(i, j int) bool {
			pi, pj := upstreams[i].Priority, upstreams[j].Priority
			if pi <= 0 {
				pi = 1000
			}
			if pj <= 0 {
				pj = 1000
			}
			return pi < pj
		})
		u := upstreams[0]
		proto := u.Protocol
		if proto == "" {
			proto = appcfg.ProtocolOpenAIChat
		}
		mdl := firstNonEmpty(strings.TrimSpace(u.DefaultModel), firstNonEmptySlice(u.Models), sshDefaultModelForProtocol(string(proto)))
		endpoint := normalizeSSHAIChatEndpoint(u.BaseURL, string(proto))
		return endpoint, strings.TrimSpace(u.APIKey), mdl, string(proto), true
	}

	// 3. 兜底检查用户已配置的供应商方案（带 BaseURL 与 APIKey）
	for _, prof := range a.hostConfig().Profiles {
		if strings.TrimSpace(prof.BaseURL) == "" || strings.TrimSpace(prof.APIKey) == "" {
			continue
		}
		if prof.Protocol != "" && prof.Protocol != appcfg.ProtocolOpenAIChat && prof.Protocol != appcfg.ProtocolAnthropicMessages {
			continue
		}
		proto := prof.Protocol
		if proto == "" {
			proto = appcfg.ProtocolOpenAIChat
		}
		mdl := firstNonEmpty(strings.TrimSpace(prof.Model), sshDefaultModelForProtocol(string(proto)))
		endpoint := normalizeSSHAIChatEndpoint(prof.BaseURL, string(proto))
		return endpoint, strings.TrimSpace(prof.APIKey), mdl, string(proto), true
	}

	return "", "", "", "", false
}

func (a *Module) preferredSSHAIModel(fallbackProto string) string {
	for _, u := range a.hostConfig().Gateway.Upstreams {
		if !u.Enabled {
			continue
		}
		if m := firstNonEmpty(strings.TrimSpace(u.DefaultModel), firstNonEmptySlice(u.Models)); m != "" {
			return m
		}
	}
	for _, p := range a.hostConfig().Profiles {
		if m := strings.TrimSpace(p.Model); m != "" {
			return m
		}
	}
	return sshDefaultModelForProtocol(fallbackProto)
}

// callSSHAICompletion 通过纯 Go net/http 调用 OpenAI Chat Completions 或 Anthropic Messages 接口
func callSSHAICompletion(ctx context.Context, baseURL, apiKey, model, protocol, systemPrompt, userPrompt string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, sshAICopilotTimeout)
	defer cancel()

	endpoint := normalizeSSHAIChatEndpoint(baseURL, protocol)
	if endpoint == "" {
		return "", errors.New("AI endpoint URL is empty")
	}

	isAnthropic := strings.EqualFold(protocol, string(appcfg.ProtocolAnthropicMessages)) ||
		strings.EqualFold(protocol, "anthropic") ||
		strings.HasSuffix(strings.ToLower(strings.TrimRight(endpoint, "/")), "/messages")

	var bodyBytes []byte
	var err error
	if isAnthropic {
		payload := map[string]any{
			"model":       firstNonEmpty(strings.TrimSpace(model), sshDefaultModelForProtocol(string(appcfg.ProtocolAnthropicMessages))),
			"max_tokens":  1024,
			"temperature": 0.2,
			"messages": []map[string]string{
				{"role": "user", "content": userPrompt},
			},
		}
		if strings.TrimSpace(systemPrompt) != "" {
			payload["system"] = systemPrompt
		}
		bodyBytes, err = json.Marshal(payload)
	} else {
		msgs := make([]map[string]string, 0, 2)
		if strings.TrimSpace(systemPrompt) != "" {
			msgs = append(msgs, map[string]string{"role": "system", "content": systemPrompt})
		}
		msgs = append(msgs, map[string]string{"role": "user", "content": userPrompt})
		payload := map[string]any{
			"model":       firstNonEmpty(strings.TrimSpace(model), sshDefaultModelForProtocol(string(appcfg.ProtocolOpenAIChat))),
			"messages":    msgs,
			"temperature": 0.2,
			"max_tokens":  1024,
			"stream":      false,
		}
		bodyBytes, err = json.Marshal(payload)
	}
	if err != nil {
		return "", fmt.Errorf("encode AI request failed: %w", err)
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", fmt.Errorf("build AI request failed: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if isAnthropic {
		req.Header.Set("anthropic-version", "2023-06-01")
		if key := strings.TrimSpace(apiKey); key != "" {
			req.Header.Set("x-api-key", key)
		}
	} else {
		if key := strings.TrimSpace(apiKey); key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}

	client := &http.Client{Timeout: sshAICopilotTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("AI request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", fmt.Errorf("read AI response failed: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := extractAIErrorDetail(respBody)
		return "", fmt.Errorf("AI endpoint returned HTTP %d: %s", resp.StatusCode, detail)
	}

	text := parseAICompletionText(respBody, isAnthropic)
	if text == "" {
		return "", errors.New("AI endpoint returned empty content")
	}
	return text, nil
}

func extractAIErrorDetail(body []byte) string {
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		if msg := strings.TrimSpace(parsed.Error.Message); msg != "" {
			return uikit.TruncateText(msg, 200)
		}
		if msg := strings.TrimSpace(parsed.Message); msg != "" {
			return uikit.TruncateText(msg, 200)
		}
	}
	raw := strings.TrimSpace(string(body))
	if raw == "" {
		return "empty error response"
	}
	return uikit.TruncateText(raw, 200)
}

func parseAICompletionText(body []byte, preferAnthropic bool) string {
	parseAnthropic := func() string {
		var resp struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(body, &resp) != nil || len(resp.Content) == 0 {
			return ""
		}
		var sb strings.Builder
		for _, part := range resp.Content {
			if part.Type == "" || part.Type == "text" {
				if sb.Len() > 0 && part.Text != "" {
					sb.WriteByte('\n')
				}
				sb.WriteString(part.Text)
			}
		}
		return strings.TrimSpace(sb.String())
	}

	parseOpenAI := func() string {
		var resp struct {
			Choices []struct {
				Message struct {
					Content json.RawMessage `json:"content"`
				} `json:"message"`
				Text string `json:"text"`
			} `json:"choices"`
			OutputText string `json:"output_text"`
		}
		if json.Unmarshal(body, &resp) != nil {
			return ""
		}
		if len(resp.Choices) > 0 {
			raw := bytes.TrimSpace(resp.Choices[0].Message.Content)
			if len(raw) > 0 {
				var str string
				if json.Unmarshal(raw, &str) == nil && strings.TrimSpace(str) != "" {
					return strings.TrimSpace(str)
				}
				var parts []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				}
				if json.Unmarshal(raw, &parts) == nil {
					var sb strings.Builder
					for _, p := range parts {
						if p.Text != "" {
							if sb.Len() > 0 {
								sb.WriteByte('\n')
							}
							sb.WriteString(p.Text)
						}
					}
					if s := strings.TrimSpace(sb.String()); s != "" {
						return s
					}
				}
			}
			if s := strings.TrimSpace(resp.Choices[0].Text); s != "" {
				return s
			}
		}
		return strings.TrimSpace(resp.OutputText)
	}

	if preferAnthropic {
		if s := parseAnthropic(); s != "" {
			return s
		}
		return parseOpenAI()
	}
	if s := parseOpenAI(); s != "" {
		return s
	}
	return parseAnthropic()
}

var reInlineCodeCmd = regexp.MustCompile("`([^`\r\n]+)`")

// ExtractCommandFromAIResponse 从 AI 回复的代码块或纯文本中可靠提取单条清晰 Shell 命令
func ExtractCommandFromAIResponse(resp string) string {
	normalized := strings.ReplaceAll(resp, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	if strings.TrimSpace(normalized) == "" {
		return ""
	}

	type codeBlock struct {
		lang    string
		content string
	}
	var blocks []codeBlock
	lines := strings.Split(normalized, "\n")
	inFence := false
	fenceLang := ""
	var fenceLines []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if !inFence {
				inFence = true
				langTok := strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
				if fields := strings.Fields(langTok); len(fields) > 0 {
					fenceLang = strings.ToLower(fields[0])
				} else {
					fenceLang = ""
				}
				fenceLines = fenceLines[:0]
			} else {
				blocks = append(blocks, codeBlock{
					lang:    fenceLang,
					content: strings.Join(fenceLines, "\n"),
				})
				inFence = false
				fenceLang = ""
				fenceLines = fenceLines[:0]
			}
			continue
		}
		if inFence {
			fenceLines = append(fenceLines, line)
		}
	}

	isShellLang := func(lang string) bool {
		switch lang {
		case "", "bash", "sh", "shell", "zsh", "console", "fish", "powershell", "pwsh", "cmd":
			return true
		default:
			return false
		}
	}

	// 优先从 Shell 类 fenced code block 提取首条有效命令
	for _, b := range blocks {
		if !isShellLang(b.lang) {
			continue
		}
		if cmd := extractFirstCommandFromLines(strings.Split(b.content, "\n")); cmd != "" {
			return cmd
		}
	}
	// 次优检查任意 fenced code block
	for _, b := range blocks {
		if cmd := extractFirstCommandFromLines(strings.Split(b.content, "\n")); cmd != "" {
			return cmd
		}
	}

	// 无 fenced code block 时，优先识别说明句中的行内反引号命令，否则提取首条非注释命令
	nonEmpty := make([]string, 0, len(lines))
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "//") {
			continue
		}
		nonEmpty = append(nonEmpty, t)
	}
	if len(nonEmpty) == 0 {
		return ""
	}
	first := nonEmpty[0]
	if m := reInlineCodeCmd.FindStringSubmatch(first); len(m) >= 2 {
		outside := strings.TrimSpace(reInlineCodeCmd.ReplaceAllString(first, ""))
		if outside != "" {
			return sanitizeSingleLineShellCommand(stripShellPromptPrefix(m[1]))
		}
	}
	return extractFirstCommandFromLines(lines)
}

func extractFirstCommandFromLines(lines []string) string {
	var parts []string
	continuing := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			if continuing {
				break
			}
			continue
		}
		if !continuing && (strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//")) {
			continue
		}
		if !continuing {
			line = stripShellPromptPrefix(line)
		}
		if line == "" {
			continue
		}
		if strings.HasSuffix(line, `\`) && !strings.HasSuffix(line, `\\`) {
			seg := strings.TrimSpace(strings.TrimSuffix(line, `\`))
			if seg != "" {
				parts = append(parts, seg)
			}
			continuing = true
			continue
		}
		parts = append(parts, line)
		break
	}
	if len(parts) == 0 {
		return ""
	}
	return sanitizeSingleLineShellCommand(strings.Join(parts, " "))
}

func stripShellPromptPrefix(line string) string {
	s := strings.TrimSpace(line)
	if strings.HasPrefix(s, "$ ") {
		return strings.TrimSpace(strings.TrimPrefix(s, "$ "))
	}
	if strings.HasPrefix(s, "> ") {
		return strings.TrimSpace(strings.TrimPrefix(s, "> "))
	}
	return s
}

var (
	reTermOSC   = regexp.MustCompile("\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)")
	reTermC1OSC = regexp.MustCompile("\u009d[^\x07\x1b\u009c]*(?:\x07|\x1b\\\\|\u009c)")
	reTermDCS   = regexp.MustCompile("\x1b[PX^_][^\x1b]*\x1b\\\\")
	reTermC1DCS = regexp.MustCompile("[\u0090\u0098\u009e\u009f][^\x1b\u009c]*(?:\x1b\\\\|\u009c)")
	reTermCSI   = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]")
	reTermC1CSI = regexp.MustCompile("\u009b[0-?]*[ -/]*[@-~]")
	reTermEsc2  = regexp.MustCompile("\x1b[@-Z\\\\\\]^_]")
)

func sanitizeSingleLineShellCommand(cmd string) string {
	s := reTermOSC.ReplaceAllString(cmd, "")
	s = reTermC1OSC.ReplaceAllString(s, "")
	s = reTermDCS.ReplaceAllString(s, "")
	s = reTermC1DCS.ReplaceAllString(s, "")
	s = reTermCSI.ReplaceAllString(s, "")
	s = reTermC1CSI.ReplaceAllString(s, "")
	s = reTermEsc2.ReplaceAllString(s, "")

	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")

	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == '\u2028' || r == '\u2029' {
			continue
		}
		sb.WriteRune(r)
	}
	return strings.TrimSpace(sb.String())
}

// BuildAIDiagnosticBundle 构造结构化脱敏 Markdown 诊断包，离线状态下可一键复制给任意外部 AI
func BuildAIDiagnosticBundle(hostName, osFamily, cwd, snippet string) string {
	host := firstNonEmpty(strings.TrimSpace(hostName), "unknown")
	osName := firstNonEmpty(strings.TrimSpace(osFamily), "unknown")
	dir := firstNonEmpty(strings.TrimSpace(cwd), "unknown")
	redacted := strings.TrimSpace(RedactSSHLogSecrets(snippet))
	if redacted == "" {
		redacted = "(no terminal output captured)"
	}
	fence := "```"
	if strings.Contains(redacted, "```") {
		fence = "````"
	}
	var sb strings.Builder
	sb.WriteString("## SSH Terminal Diagnostic Context\n\n")
	sb.WriteString("- **Host**: `")
	sb.WriteString(host)
	sb.WriteString("`\n- **OS**: `")
	sb.WriteString(osName)
	sb.WriteString("`\n- **CWD**: `")
	sb.WriteString(dir)
	sb.WriteString("`\n- **Captured At**: `")
	sb.WriteString(time.Now().UTC().Format(time.RFC3339))
	sb.WriteString("`\n\n### Recent Terminal Output (Redacted)\n\n")
	sb.WriteString(fence)
	sb.WriteString("text\n")
	sb.WriteString(redacted)
	sb.WriteString("\n")
	sb.WriteString(fence)
	sb.WriteString("\n\n### Requested Analysis\n\n")
	sb.WriteString("1. Identify the root cause of the error or issue shown above.\n")
	sb.WriteString("2. Provide safe read-only verification commands first.\n")
	sb.WriteString("3. Provide a single clear shell command in a bash code block and warn about any destructive side effects.\n")
	return sb.String()
}

// --- AI 终端运维副驾弹窗交互与高危安全填入 ---

func (a *Module) collectSSHAITabContext(tab *sshTerminalTab, maxLines int) (hostID, hostName, osFamily, cwd, snippet string) {
	if tab == nil && a != nil {
		tab = a.focusedTerminalTab()
	}
	if tab == nil {
		return "", "", "", "", ""
	}
	hostID = strings.TrimSpace(tab.HostID)
	hostName = firstNonEmpty(strings.TrimSpace(tab.HostName), strings.TrimSpace(tab.Title), hostID)
	cwd = strings.TrimSpace(tab.CWD)
	if tab.Profile != nil {
		osFamily = strings.TrimSpace(tab.Profile.OSFamily)
		if hostName == "" {
			hostName = strings.TrimSpace(tab.Profile.Name)
		}
	}
	if hostID != "" && a != nil {
		if hp, ok := a.findSSHHost(hostID); ok {
			if hostName == "" {
				hostName = hp.Name
			}
			if osFamily == "" {
				osFamily = strings.TrimSpace(hp.OSFamily)
			}
		}
	}
	if tab.session != nil {
		if cwd == "" {
			cwd = strings.TrimSpace(tab.session.CWD())
		}
		if maxLines > 0 {
			snippet = strings.TrimSpace(tab.session.TailPlainText(maxLines))
		}
	}
	if osFamily == "" {
		osFamily = "linux"
	}
	return hostID, hostName, osFamily, cwd, RedactSSHLogSecrets(snippet)
}

func (a *Module) closeSSHAICopilotModal() {
	if a == nil || a.sshWS == nil {
		return
	}
	m := &a.sshWS.aiCopilotModal
	if m.Cancel != nil {
		m.Cancel()
		m.Cancel = nil
	}
	m.Loading = false
	m.Open = false
}

// openSSHAIDiagnoseModal 打开 AI 终端报错诊断弹窗，自动抓取选区或尾部 45 行输出
func (a *Module) openSSHAIDiagnoseModal(tab *sshTerminalTab, selectedText string) {
	if a == nil || a.sshWS == nil {
		return
	}
	a.touchSSHVaultActivity()
	if a.sshWS.aiCopilotModal.Cancel != nil {
		a.sshWS.aiCopilotModal.Cancel()
		a.sshWS.aiCopilotModal.Cancel = nil
	}
	hostID, hostName, osFamily, cwd, tailSnippet := a.collectSSHAITabContext(tab, 45)
	snippet := strings.TrimSpace(RedactSSHLogSecrets(selectedText))
	if snippet == "" {
		snippet = tailSnippet
	}
	a.sshWS.aiCopilotModal = sshAICopilotModalState{
		Open:           true,
		Mode:           "diagnose",
		HostID:         hostID,
		HostName:       hostName,
		OSFamily:       osFamily,
		CWD:            cwd,
		ContextSnippet: snippet,
	}
	if a.isDemo() {
		a.submitSSHAICopilotPrompt()
		return
	}
	if _, _, _, _, ok := a.resolveSSHAIEndpoint(); ok {
		a.submitSSHAICopilotPrompt()
		return
	}
	// 无可用模型端点时优雅退化至离线诊断包模式
	m := &a.sshWS.aiCopilotModal
	m.ErrMsg = i18n.T("t_ssh_ai_offline_notice")
	m.AnswerMarkdown = BuildAIDiagnosticBundle(m.HostName, m.OSFamily, m.CWD, m.ContextSnippet)
}

// openSSHAICommandGenModal 打开 AI 自然语言生成运维命令弹窗
func (a *Module) openSSHAICommandGenModal(tab *sshTerminalTab, initialPrompt string) {
	if a == nil || a.sshWS == nil {
		return
	}
	a.touchSSHVaultActivity()
	if a.sshWS.aiCopilotModal.Cancel != nil {
		a.sshWS.aiCopilotModal.Cancel()
		a.sshWS.aiCopilotModal.Cancel = nil
	}
	hostID, hostName, osFamily, cwd, tailSnippet := a.collectSSHAITabContext(tab, 15)
	a.sshWS.aiCopilotModal = sshAICopilotModalState{
		Open:           true,
		Mode:           "generate",
		HostID:         hostID,
		HostName:       hostName,
		OSFamily:       osFamily,
		CWD:            cwd,
		ContextSnippet: tailSnippet,
		PromptInput:    strings.TrimSpace(initialPrompt),
	}
	if strings.TrimSpace(initialPrompt) != "" {
		a.submitSSHAICopilotPrompt()
	}
}

// submitSSHAICopilotPrompt 发起诊断或命令生成请求，并对生成命令强制执行高危护栏检测
func (a *Module) submitSSHAICopilotPrompt() {
	if a == nil || a.sshWS == nil {
		return
	}
	a.touchSSHVaultActivity()
	m := &a.sshWS.aiCopilotModal
	if m.Mode != "generate" {
		m.Mode = "diagnose"
	}
	if m.Cancel != nil {
		m.Cancel()
		m.Cancel = nil
	}
	m.ErrMsg = ""

	promptText := strings.TrimSpace(m.PromptInput)
	if m.Mode == "generate" && promptText == "" {
		m.ErrMsg = i18n.T("t_ssh_ai_err_empty_prompt")
		return
	}

	if a.isDemo() {
		ans := buildDemoSSHAICopilotAnswer(m.Mode, m.HostName, promptText, m.ContextSnippet)
		cmd := ExtractCommandFromAIResponse(ans)
		var dangerMatch sshcore.DangerRuleMatch
		var isDangerous bool
		if cmd != "" {
			dangerMatch, isDangerous = sshcore.DetectDangerousCommand(cmd)
		}
		m.Loading = false
		m.UsedModel = "demo-copilot"
		m.AnswerMarkdown = ans
		m.GeneratedCommand = cmd
		m.DangerMatch = dangerMatch
		m.IsDangerous = isDangerous
		return
	}

	baseURL, apiKey, model, protocol, ok := a.resolveSSHAIEndpoint()
	if !ok {
		m.Loading = false
		m.UsedModel = ""
		m.ErrMsg = i18n.T("t_ssh_ai_offline_notice")
		m.AnswerMarkdown = BuildAIDiagnosticBundle(m.HostName, m.OSFamily, m.CWD, m.ContextSnippet)
		return
	}

	sysPrompt, usrPrompt := buildSSHAICopilotPrompts(m.Mode, m.HostName, m.OSFamily, m.CWD, m.ContextSnippet, promptText)
	ctx, cancel := context.WithCancel(context.Background())
	m.Loading = true
	m.Cancel = cancel
	m.UsedModel = model
	m.ErrMsg = ""
	m.GeneratedCommand = ""
	m.DangerMatch = sshcore.DangerRuleMatch{}
	m.IsDangerous = false

	go func() {
		answer, err := callSSHAICompletion(ctx, baseURL, apiKey, model, protocol, sysPrompt, usrPrompt)
		var cmd string
		var dangerMatch sshcore.DangerRuleMatch
		var isDangerous bool
		if err == nil {
			cmd = ExtractCommandFromAIResponse(answer)
			if cmd != "" {
				dangerMatch, isDangerous = sshcore.DetectDangerousCommand(cmd)
			}
		}
		a.updateUI(func() {
			if ctx.Err() != nil {
				return
			}
			defer cancel()
			if a.sshWS == nil || !a.sshWS.aiCopilotModal.Open {
				return
			}
			cur := &a.sshWS.aiCopilotModal
			cur.Loading = false
			cur.Cancel = nil
			if err != nil {
				cur.ErrMsg = err.Error()
				return
			}
			cur.AnswerMarkdown = answer
			cur.GeneratedCommand = cmd
			cur.DangerMatch = dangerMatch
			cur.IsDangerous = isDangerous
			cur.UsedModel = model
			cur.ErrMsg = ""
		})
	}()
}

func buildSSHAICopilotPrompts(mode, hostName, osFamily, cwd, snippet, userInput string) (string, string) {
	locale := firstNonEmpty(strings.TrimSpace(i18n.Active()), "en")
	host := firstNonEmpty(strings.TrimSpace(hostName), "unknown")
	osName := firstNonEmpty(strings.TrimSpace(osFamily), "linux")
	dir := firstNonEmpty(strings.TrimSpace(cwd), "~")
	safeSnippet := truncateTailUTF8(strings.TrimSpace(RedactSSHLogSecrets(snippet)), 12*1024)

	if mode == "generate" {
		sysPrompt := "You are an expert Linux/SSH SRE terminal copilot. Respond concisely in locale " + locale +
			". Output one clear, single-line executable shell command inside a ```bash code block, followed by a brief explanation and any risk warning."
		var ub strings.Builder
		ub.WriteString("Target Host: " + host + "\n")
		ub.WriteString("OS: " + osName + "\n")
		ub.WriteString("CWD: " + dir + "\n")
		if safeSnippet != "" {
			ub.WriteString("Recent Terminal Context:\n```text\n" + safeSnippet + "\n```\n")
		}
		ub.WriteString("Task: " + userInput)
		return sysPrompt, ub.String()
	}

	sysPrompt := "You are an expert Linux/SSH SRE diagnostic copilot. Respond concisely in locale " + locale +
		". Identify the root cause of the terminal error, list safe checks, and include one recommended single-line shell command in a ```bash code block."
	var ub strings.Builder
	ub.WriteString("Target Host: " + host + "\n")
	ub.WriteString("OS: " + osName + "\n")
	ub.WriteString("CWD: " + dir + "\n")
	if safeSnippet != "" {
		ub.WriteString("Captured Terminal Output:\n```text\n" + safeSnippet + "\n```\n")
	}
	if userInput != "" {
		ub.WriteString("Additional Question: " + userInput + "\n")
	}
	ub.WriteString("Please diagnose the issue and suggest the next safe command.")
	return sysPrompt, ub.String()
}

func buildDemoSSHAICopilotAnswer(mode, hostName, promptText, snippet string) string {
	host := firstNonEmpty(strings.TrimSpace(hostName), "prod-gpu-01")
	lowPrompt := strings.ToLower(promptText)
	if mode == "generate" {
		if strings.Contains(lowPrompt, "rm") || strings.Contains(lowPrompt, "wipe") || strings.Contains(lowPrompt, "delete all") {
			return "Warning: this operation is destructive and requires manual confirmation before insertion.\n\n```bash\nrm -rf /\n```"
		}
		return "Suggested read-only command for `" + host + "`:\n\n```bash\nfind /var/log -type f -size +100M -mtime +7 -ls\n```\n\nLists large log files safely without deleting them."
	}
	if strings.Contains(strings.ToLower(snippet), "oom") || strings.Contains(strings.ToLower(snippet), "cuda") {
		return "### Root Cause Summary\n\nGPU/memory exhaustion detected on `" + host + "`.\n\n### Recommended Safe Check\n\n```bash\nnvidia-smi --query-compute-apps=pid,process_name,used_memory --format=csv && dmesg -T | grep -i oom | tail -n 20\n```"
	}
	return "### Diagnostic Summary\n\nChecked recent terminal output on `" + host + "`. Verify listening sockets and recent service logs first:\n\n```bash\njournalctl -p err -n 40 --no-pager && ss -tlnp\n```"
}

// insertAIGeneratedCommandToTerminal 安全将 AI 生成命令填入当前活跃终端光标处，严格绝不附带回车
func (a *Module) insertAIGeneratedCommandToTerminal() {
	if a == nil || a.sshWS == nil {
		return
	}
	a.touchSSHVaultActivity()
	m := &a.sshWS.aiCopilotModal
	cmd := sanitizeSingleLineShellCommand(m.GeneratedCommand)
	if cmd == "" {
		return
	}
	// 防御性二次高危规则校验
	match, dangerous := sshcore.DetectDangerousCommand(cmd)
	m.DangerMatch = match
	m.IsDangerous = dangerous

	tab := a.focusedTerminalTab()
	if (tab == nil || tab.session == nil || tab.UserClosed || tab.session.IsExited()) && m.HostID != "" {
		for _, candidate := range a.sshWS.tabs {
			if candidate != nil && candidate.HostID == m.HostID && candidate.session != nil && !candidate.UserClosed && !candidate.session.IsExited() {
				tab = candidate
				break
			}
		}
	}
	if tab == nil || tab.session == nil || tab.UserClosed || tab.session.IsExited() {
		a.pushToast(i18n.T("t_ssh_toast_no_active_terminal"), i18n.T("t_ssh_toast_no_active_terminal_desc"), "warning")
		return
	}

	// 命中高危命令时先弹出高危二次确认弹窗（确认后也仅以 Paste 方式填入且绝不附带回车）
	if dangerous {
		a.closeSSHAICopilotModal()
		a.openDangerGuardModal(cmd, match, tab, false, false, false)
		dg := &a.sshWS.dangerModal
		dg.Paste = true
		dg.AutoEnter = false
		dg.Payload = cmd
		return
	}

	a.closeSSHAICopilotModal()
	trackSSHInputText(tab, cmd)
	tab.session.Paste(cmd)
	a.focusTerminalWidget(tab)
	a.pushToast(i18n.T("t_ssh_ai_toast_inserted"), i18n.T("t_ssh_ai_toast_inserted_desc"), "success")
}

// --- AI 终端运维副驾模态弹窗视图 ---

type aiMarkdownBlock struct {
	isCode bool
	lang   string
	text   string
}

func splitAIMarkdownBlocks(md string) []aiMarkdownBlock {
	normalized := strings.ReplaceAll(md, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	lines := strings.Split(normalized, "\n")
	var out []aiMarkdownBlock
	var buf []string
	inCode := false
	codeLang := ""

	flush := func(isCode bool, lang string) {
		joined := strings.TrimSpace(strings.Join(buf, "\n"))
		if joined != "" {
			out = append(out, aiMarkdownBlock{isCode: isCode, lang: lang, text: joined})
		}
		buf = buf[:0]
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if !inCode {
				flush(false, "")
				inCode = true
				codeLang = strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
			} else {
				flush(true, codeLang)
				inCode = false
				codeLang = ""
			}
			continue
		}
		buf = append(buf, line)
	}
	flush(inCode, codeLang)
	return out
}

// renderSSHAICopilotModal 渲染 AI 终端运维副驾模态弹窗（报错诊断 / 生成命令 / 高危警示 / 安全填入）
func (a *Module) renderSSHAICopilotModal(c *ui.Context, p uikit.Palette) {
	if a == nil || a.sshWS == nil {
		return
	}
	m := &a.sshWS.aiCopilotModal
	panelW := a.sshModalWidth(c, 640, 684)
	title := i18n.T("t_ssh_ai_modal_title")

	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-ai-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshai-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				a.closeSSHAICopilotModal()
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("sshai-panel")).Width(panelW).MaxHeight(640).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					// 顶部标题与模型/离线徽标
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconSparkle).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if strings.TrimSpace(m.UsedModel) != "" {
							ui.Box(c).Padding(2, 8).Radius(99).Background(p.AccentSoft).Direction(ui.LeftToRight).Shrink(0).Children(func() {
								ui.Text(c, m.UsedModel).FontSize(p.FS(10.5)).FontWeight(p.MonoFW(600)).Font(p.Mono()).TextColor(p.Accent).SingleLine()
							})
						} else if !m.Loading {
							uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_ssh_ai_offline_badge"))
						}
						if uikit.RenderIconButton(c, p, "sshai-close-x", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							a.closeSSHAICopilotModal()
						}
					})

					// 顶部模式切页 + 当前主机 / OS / CWD 徽标
					ui.Row(c).Padding(0, 16, 10, 16).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
						if uikit.RenderToggleChip(c, p, "sshai-mode-diag", i18n.T("t_ssh_ai_mode_diagnose"), m.Mode != "generate") {
							m.Mode = "diagnose"
							m.ErrMsg = ""
						}
						if uikit.RenderToggleChip(c, p, "sshai-mode-gen", i18n.T("t_ssh_ai_mode_generate"), m.Mode == "generate") {
							m.Mode = "generate"
							m.ErrMsg = ""
						}
						ui.Spacer(c)
						if strings.TrimSpace(m.HostName) != "" {
							ui.Box(c).Padding(2, 7).Radius(6).Background(p.SurfaceSub).Border(1, p.Border).Direction(ui.LeftToRight).Shrink(0).Children(func() {
								ui.Text(c, m.HostName).FontSize(p.FS(10.5)).FontWeight(p.MonoFW(600)).Font(p.Mono()).TextColor(p.Text).SingleLine()
							})
						}
						if strings.TrimSpace(m.OSFamily) != "" {
							ui.Box(c).Padding(2, 7).Radius(6).Background(p.SurfaceSub).Border(1, p.Border).Direction(ui.LeftToRight).Shrink(0).Children(func() {
								ui.Text(c, m.OSFamily).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).SingleLine()
							})
						}
						if strings.TrimSpace(m.CWD) != "" {
							ui.Box(c).Padding(2, 7).Radius(6).Background(p.SurfaceSub).Border(1, p.Border).Direction(ui.LeftToRight).Shrink(0).Children(func() {
								ui.Text(c, uikit.TruncateText(m.CWD, 34)).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).SingleLine()
							})
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					// 中间滚动内容区：错误提示 / 上下文摘要 / 需求输入 / AI 回答 / 命令预览卡片
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).FillWidth().Padding(14, 16).Gap(10).Children(func() {
							if m.ErrMsg != "" {
								bannerBg, bannerFg := p.DangerSoft, p.Danger
								if m.ErrMsg == i18n.T("t_ssh_ai_offline_notice") {
									bannerBg, bannerFg = p.WarningSoft, p.Warning
								}
								ui.Row(c).FillWidth().Padding(8, 10).Gap(6).Radius(8).Background(bannerBg).AlignItems(ui.Center).Children(func() {
									ui.Icon(c, uikit.IconAlert).Size(13, 13).TextColor(bannerFg).Shrink(0)
									ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(bannerFg).Grow(1)
								})
							}

							if strings.TrimSpace(m.ContextSnippet) != "" {
								lineCnt := strings.Count(m.ContextSnippet, "\n") + 1
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_ai_context_label"), i18n.Tf("t_ssh_ai_context_lines", i18n.Args{"count": lineCnt}))
								ui.Scroll(c).FillWidth().MaxHeight(104).Radius(8).Background(p.CodeBg).Border(1, p.Border).Children(func() {
									ui.Box(c).FillWidth().Padding(8, 10).Direction(ui.LeftToRight).Selectable().Children(func() {
										ui.Text(c, m.ContextSnippet).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary)
									})
								})
							}

							// 需求输入框
							promptLabel := i18n.T("t_ssh_ai_prompt_diagnose_label")
							promptPlaceholder := i18n.T("t_ssh_ai_prompt_diagnose_placeholder")
							if m.Mode == "generate" {
								promptLabel = i18n.T("t_ssh_ai_prompt_generate_label")
								promptPlaceholder = i18n.T("t_ssh_ai_prompt_generate_placeholder")
							}
							uikit.RenderFieldLabel(c, p, promptLabel, "")
							inpBox := ui.Row(c).FillWidth().MinHeight(34).Padding(4, 10).AlignItems(ui.Center)
							uikit.StyleInputBox(inpBox, p, false)
							inpBox.Children(func() {
								inp := ui.TextInputBase(c.Key("sshai-prompt-inp"), &m.PromptInput).Grow(1).MinWidth(0).
									FontSize(p.FS(12.5)).TextColor(p.Text).Placeholder(promptPlaceholder).Label(promptLabel)
								if inp.Shortcut(0, ui.KeyEnter) && !m.Loading {
									a.submitSSHAICopilotPrompt()
								}
								if inp.Shortcut(0, ui.KeyEscape) {
									a.closeSSHAICopilotModal()
								}
							})

							if m.Loading {
								ui.Row(c).FillWidth().Padding(10, 12).Gap(8).Radius(8).Background(p.AccentSoft).AlignItems(ui.Center).Children(func() {
									ui.Icon(c, uikit.IconSparkle).Size(14, 14).TextColor(p.Accent).Shrink(0)
									ui.Text(c, i18n.T("t_ssh_ai_loading")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Accent).Grow(1)
									if uikit.RenderPillButton(c, p, "sshai-stop", uikit.IconStop, i18n.T("t_ssh_action_cancel"), false) {
										if m.Cancel != nil {
											m.Cancel()
											m.Cancel = nil
										}
										m.Loading = false
									}
								})
							}

							// AI 回答展示区
							if strings.TrimSpace(m.AnswerMarkdown) != "" {
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_ai_answer_label"), "")
								ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Radius(9).Background(p.Card).Border(1, p.Border).Selectable().Children(func() {
									blocks := splitAIMarkdownBlocks(m.AnswerMarkdown)
									for idx, blk := range blocks {
										blkCopy := blk
										if blkCopy.isCode {
											ui.Box(c.Key(fmt.Sprintf("sshai-blk-%d", idx))).FillWidth().Padding(8, 10).Radius(7).
												Background(p.CodeBg).Border(1, p.Border).Direction(ui.LeftToRight).Children(func() {
												ui.Text(c, blkCopy.text).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text)
											})
										} else {
											ui.Text(c, blkCopy.text).FontSize(p.FS(12)).TextColor(p.Text)
										}
									}
								})
							}

							// 生成命令预览卡片（强制高危检测与不自动回车提示）
							if strings.TrimSpace(m.GeneratedCommand) != "" {
								cardBorder := p.AccentBorder
								cmdFg := p.Accent
								if m.IsDangerous {
									cardBorder = p.Danger
									cmdFg = p.Danger
								}
								ui.Column(c.Key("sshai-cmd-card")).FillWidth().Padding(10, 12).Gap(8).Radius(9).
									Background(p.Card).Border(1.5, cardBorder).Children(func() {
									ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
										ui.Icon(c, uikit.IconTerminal).Size(13.5, 13.5).TextColor(cmdFg).Shrink(0)
										ui.Text(c, i18n.T("t_ssh_ai_cmd_preview_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
										uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.T("t_ssh_ai_preview_no_enter_badge"))
										if a.renderSSHTinyBtn(c, p, "sshai-cp-cmd", uikit.IconCopy, i18n.T("t_ssh_ai_copy_cmd_btn"), false) {
											a.copyTextToClipboard(i18n.T("t_ssh_ai_cmd_preview_title"), sanitizeSingleLineShellCommand(m.GeneratedCommand))
										}
									})
									if m.IsDangerous {
										ui.Column(c).FillWidth().Padding(8, 10).Gap(4).Radius(7).Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.45)).Children(func() {
											ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
												ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Danger).Shrink(0)
												ui.Text(c, i18n.T("t_ssh_ai_danger_warning")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Danger).Grow(1)
											})
											rulePattern := firstNonEmpty(m.DangerMatch.Pattern, m.DangerMatch.RuleID)
											if rulePattern != "" {
												ui.Text(c, i18n.Tf("t_ssh_danger_modal_rule", i18n.Args{"pattern": rulePattern})).
													FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Danger)
											}
										})
									}
									ui.Box(c).FillWidth().Padding(9, 11).Radius(7).Background(p.CodeBg).Border(1, p.Border).Direction(ui.LeftToRight).Selectable().Children(func() {
										ui.Text(c, m.GeneratedCommand).FontSize(p.FS(12)).FontWeight(p.MonoFW(700)).Font(p.Mono()).TextColor(cmdFg)
									})
								})
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					// 底部操作按钮区（所有操作按钮均带清晰简短文字标签）
					ui.Row(c).Padding(10, 16).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
						if uikit.RenderPillButton(c, p, "sshai-copy-bundle", uikit.IconCopy, i18n.T("t_ssh_ai_copy_bundle_btn"), false) {
							bundle := BuildAIDiagnosticBundle(m.HostName, m.OSFamily, m.CWD, m.ContextSnippet)
							a.copyTextToClipboard(i18n.T("t_ssh_ai_copy_bundle_label"), bundle)
						}
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshai-close-btn", nil, i18n.T("t_ssh_action_close"), false) {
							a.closeSSHAICopilotModal()
						}
						if strings.TrimSpace(m.GeneratedCommand) != "" {
							if m.IsDangerous {
								if uikit.RenderDangerAction(c, p, "sshai-insert-danger", uikit.IconTerminal, i18n.T("t_ssh_ai_insert_btn")) {
									a.insertAIGeneratedCommandToTerminal()
								}
							} else {
								if uikit.RenderPillButton(c, p, "sshai-insert-safe", uikit.IconTerminal, i18n.T("t_ssh_ai_insert_btn"), true) {
									a.insertAIGeneratedCommandToTerminal()
								}
							}
						}
						runLabel := i18n.T("t_ssh_ai_run_diagnose_btn")
						if m.Mode == "generate" {
							runLabel = i18n.T("t_ssh_ai_run_generate_btn")
						}
						if m.Loading {
							runLabel = i18n.T("t_ssh_ai_loading_btn")
						}
						if uikit.RenderPrimaryAction(c, p, "sshai-submit", uikit.IconSparkle, runLabel) && !m.Loading {
							a.submitSSHAICopilotPrompt()
						}
					})
				})
			})
		})
	})
}
