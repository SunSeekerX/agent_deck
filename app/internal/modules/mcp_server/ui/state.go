package ui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/core/updater"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/sysnet"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	mcpserver "agent_deck/internal/modules/mcp_server"
)

const (
	maxIndexedDocFileBytes = 256 * 1024
	snippetsFileName       = "command_snippets.json"
)

type clientJSONCacheKey struct {
	mode      string
	addr      string
	enabled   bool
	dataDir   string
	authToken string
	demo      bool
}

// mcpServerUIState holds runtime state, draft loopback address, and memory indexing status for the local MCP server.
type mcpServerUIState struct {
	srv               *mcpserver.Server
	running           bool
	boundAddr         string
	lastErr           string
	listenAddrDraft   string
	authTokenDraft    string
	addrInited        bool
	indexing          bool
	lastIndexCount    int
	lastIndexAt       time.Time
	lastIndexErr      string
	snippetMode       string // stdio | http
	restoreWasRunning bool
	clientJSONMemo    uistore.Memo[clientJSONCacheKey, string]
}

var (
	cachedExeOnce sync.Once
	cachedExePath string
)

func resolveExecutablePathCached() string {
	cachedExeOnce.Do(func() {
		cachedExePath = "agent_deck.exe"
		if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
			cachedExePath = filepath.Clean(exe)
		}
	})
	return cachedExePath
}

type indexedSnippetPayload struct {
	Version  int                 `json:"version"`
	Snippets []indexedSnippetDoc `json:"snippets"`
}

type indexedSnippetDoc struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content"`
	AgentID string `json:"agentId"`
	Kind    string `json:"kind"`
	Group   string `json:"group"`
}

func (m *Module) ensureState() *mcpServerUIState {
	if m.state == nil {
		m.state = &mcpServerUIState{
			listenAddrDraft: m.cfg().EffectiveMCPServerAddr(),
			authTokenDraft:  strings.TrimSpace(m.cfg().MCPServerAuthToken),
			addrInited:      true,
			snippetMode:     "stdio",
		}
	}
	if !m.state.addrInited {
		m.state.listenAddrDraft = m.cfg().EffectiveMCPServerAddr()
		m.state.authTokenDraft = strings.TrimSpace(m.cfg().MCPServerAuthToken)
		m.state.addrInited = true
	}
	if m.state.snippetMode != "http" {
		m.state.snippetMode = "stdio"
	}
	return m.state
}

func (m *Module) cfg() appcfg.Config {
	if m.host == nil {
		return appcfg.DefaultConfig()
	}
	return m.host.Config()
}

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) updateUI(fn func()) {
	if fn == nil {
		return
	}
	if m.host != nil {
		m.host.UpdateUI(fn)
		return
	}
	fn()
}

func (m *Module) toast(title, desc, kind string) {
	if m.host == nil {
		return
	}
	m.host.Toast(host.ToastSpec{
		Title:       title,
		Description: desc,
		Kind:        kind,
	})
}

func (m *Module) copyToClipboard(label, value string) {
	val := strings.TrimSpace(value)
	if val == "" {
		return
	}
	if m.host != nil {
		m.host.CopyToClipboard(val)
	}
	title := i18n.T("t_common_copied")
	if strings.TrimSpace(label) != "" {
		title = i18n.Tf("t_common_copied_item", i18n.Args{"item": label})
	}
	preview := uikit.TruncateText(val, 68)
	if m.cfg().PrivacyMask {
		preview = i18n.T("t_common_privacy_clipboard_notice")
	}
	m.toast(title, preview, "success")
}

// DisplayClientJSON returns the client config JSON for visual display (redacting secrets and user paths when PrivacyMask is active).
func (m *Module) DisplayClientJSON(mode string) string {
	raw := m.BuildClientJSON(mode)
	if !m.cfg().PrivacyMask {
		return raw
	}
	return privacy.RedactConfigText(privacy.MaskPath(raw))
}

func (m *Module) hub() *storage.Hub {
	if m.host == nil {
		return nil
	}
	return m.host.Hub()
}

// portSessionReader adapts host.SessionRuntimePort to model.SessionReader so MCP tools can
// query live sessions even when the concrete store is registered lazily after startup.
type portSessionReader struct {
	host host.HostContext
}

func (r *portSessionReader) port() host.SessionRuntimePort {
	sp, ok := host.UseService[host.SessionRuntimePort](r.host)
	if !ok {
		return nil
	}
	return sp
}

func (r *portSessionReader) LoadAllSessions() ([]model.SessionMeta, error) {
	sp := r.port()
	if sp == nil {
		return nil, nil
	}
	if reader := sp.Reader(); reader != nil {
		return reader.LoadAllSessions()
	}
	return sp.AllSessions(), nil
}

func (r *portSessionReader) Search(q model.SearchQuery) ([]model.SearchResult, error) {
	sp := r.port()
	if sp == nil {
		return nil, nil
	}
	if reader := sp.Reader(); reader != nil {
		return reader.Search(q)
	}
	all := sp.AllSessions()
	agentFilter := strings.ToLower(strings.TrimSpace(q.AgentID))
	textFilter := strings.ToLower(strings.TrimSpace(q.Text))
	limit := q.Limit
	if limit <= 0 {
		limit = len(all)
	}
	out := make([]model.SearchResult, 0, min(limit, len(all)))
	for _, meta := range all {
		if agentFilter != "" && !strings.EqualFold(strings.TrimSpace(meta.AgentID), agentFilter) {
			continue
		}
		if textFilter != "" {
			hay := strings.ToLower(meta.Title + " " + meta.Summary + " " + meta.ProjectDir + " " + meta.SessionID)
			if !strings.Contains(hay, textFilter) {
				continue
			}
		}
		out = append(out, model.SearchResult{Meta: meta})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (r *portSessionReader) FindSession(key string) (model.SessionMeta, bool) {
	sp := r.port()
	if sp == nil {
		return model.SessionMeta{}, false
	}
	if lp, ok := sp.(host.SessionLookupProvider); ok {
		return lp.FindSession(key)
	}
	return model.SessionMeta{}, false
}

func (r *portSessionReader) LoadDetail(meta model.SessionMeta) (*model.SessionDetail, error) {
	sp := r.port()
	if sp == nil {
		return &model.SessionDetail{Meta: meta}, nil
	}
	if reader := sp.Reader(); reader != nil {
		return reader.LoadDetail(meta)
	}
	if cur := sp.CurrentDetail(); cur != nil && cur.Meta.Key == meta.Key {
		copied := *cur
		return &copied, nil
	}
	return &model.SessionDetail{Meta: meta}, nil
}

func (m *Module) resolveSessionReader() model.SessionReader {
	sp, ok := host.UseService[host.SessionRuntimePort](m.host)
	if !ok || sp == nil {
		return nil
	}
	if reader := sp.Reader(); reader != nil {
		return reader
	}
	// If no core DB is present, fall back to the runtime port snapshot adapter.
	h := m.hub()
	if h == nil || h.Core == nil || h.Core.DB() == nil {
		return &portSessionReader{host: m.host}
	}
	return nil
}

func (m *Module) dataDir() string {
	return m.dataDirForHub(m.hub())
}

func (m *Module) dataDirForHub(hub *storage.Hub) string {
	if hub != nil {
		if root := strings.TrimSpace(hub.Layout.Root); root != "" && root != ":memory:" {
			return root
		}
	}
	if m.host != nil {
		if dir := strings.TrimSpace(m.host.DataDir()); dir != "" && dir != ":memory:" {
			return dir
		}
	}
	return ""
}

func (m *Module) buildLocalMCPServer() *mcpserver.Server {
	return m.buildLocalMCPServerWithHub(nil, strings.TrimSpace(m.cfg().MCPServerAuthToken))
}

func (m *Module) buildLocalMCPServerWithHub(hub *storage.Hub, authToken string) *mcpserver.Server {
	if hub == nil {
		hub = m.hub()
	}
	dataDir := m.dataDirForHub(hub)
	return mcpserver.New(mcpserver.Dependencies{
		Hub:           hub,
		DataDir:       dataDir,
		Sessions:      m.resolveSessionReader(),
		ServerVersion: updater.DisplayVersion(),
		AuthToken:     strings.TrimSpace(authToken),
		NotifyDesktop: func(_ context.Context, in mcpserver.NotifyInput) error {
			m.updateUI(func() {
				if m.host == nil {
					return
				}
				m.host.Notify(host.NotificationSpec{
					Category: "system",
					Title:    in.Title,
					Body:     in.Body,
					Level:    in.Level,
					OnClick: func() {
						m.host.ShowAndFocus()
					},
				})
			})
			return nil
		},
		OpenWorkspaceFile: func(_ context.Context, in mcpserver.OpenFileInput) error {
			p := strings.TrimSpace(in.Path)
			if p == "" {
				return fmt.Errorf("file path cannot be empty")
			}
			spec := formatOpenFileSpec(p, in.Line, in.Col)
			filePath, line, col := ResolveOpenFileSpec(spec)
			if filePath == "" {
				return fmt.Errorf("file path cannot be empty")
			}
			m.updateUI(func() {
				if m.host == nil {
					return
				}
				m.host.SetSidebarMode("workspace")
				if ed := m.host.Editor(); ed != nil {
					_ = ed.OpenFile(host.EditorOpenRequest{
						Path:   filePath,
						Line:   line,
						Column: col,
					})
				} else if cw, ok := host.UseService[host.CodeWorkspacePort](m.host); ok && cw != nil {
					cw.JumpToLocation(filePath, line, col)
				}
				m.host.ShowAndFocus()
			})
			return nil
		},
		ScanPorts:   sysnet.ScanListeningPorts,
		ReviewLoop:  &reviewLoopMCPBridge{host: m.host},
		OnAgentHook: m.publishAgentHookEvent,
	})
}

// Start starts the loopback-only local MCP HTTP server using the configured listen address.
func (m *Module) Start() error {
	return m.startWithHub(nil)
}

func (m *Module) startWithHub(hub *storage.Hub) error {
	return m.startWithHubAndAddr(hub, m.cfg().EffectiveMCPServerAddr(), strings.TrimSpace(m.cfg().MCPServerAuthToken))
}

func (m *Module) startWithHubAndAddr(hub *storage.Hub, addr, authToken string) error {
	st := m.ensureState()
	normAddr, err := mcpserver.ValidateLoopbackAddr(addr)
	if err != nil {
		st.running = false
		st.boundAddr = ""
		st.lastErr = i18n.Tf("t_mcpsrv_err_non_loopback", i18n.Args{"addr": addr})
		m.statusRev.Bump()
		return err
	}
	if m.isDemo() {
		st.running = true
		st.boundAddr = normAddr
		st.lastErr = ""
		m.statusRev.Bump()
		m.snippetRev.Bump()
		return nil
	}
	if st.srv != nil && st.srv.Running() && strings.EqualFold(st.boundAddr, normAddr) {
		st.running = true
		st.lastErr = ""
		m.statusRev.Bump()
		return nil
	}
	_ = m.Stop()

	srv := m.buildLocalMCPServerWithHub(hub, authToken)
	if err := srv.StartHTTP(normAddr); err != nil {
		st.srv = nil
		st.running = false
		st.boundAddr = ""
		st.lastErr = err.Error()
		m.statusRev.Bump()
		return err
	}
	st.srv = srv
	st.running = true
	st.boundAddr = firstNonEmpty(srv.Addr(), normAddr)
	st.lastErr = ""
	m.statusRev.Bump()
	m.snippetRev.Bump()
	return nil
}

func generateHookBearerToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// HookCoordFilePath returns the per-instance loopback hook coordinate file path.
func (m *Module) HookCoordFilePath() string {
	dir := m.dataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "hook_endpoint.json")
}

// EnsureHookReceiver starts the loopback HTTP hook receiver when stopped, ensures a
// cryptographically random Bearer token is configured, and returns the path of
// <dataDir>/hook_endpoint.json written atomically with 0600 permissions.
func (m *Module) EnsureHookReceiver() (string, error) {
	st := m.ensureState()
	tok := strings.TrimSpace(m.cfg().MCPServerAuthToken)
	if tok == "" && m.host == nil {
		tok = strings.TrimSpace(st.authTokenDraft)
	}
	generatedTok := false
	if tok == "" {
		var err error
		tok, err = generateHookBearerToken()
		if err != nil {
			return "", fmt.Errorf("generate hook receiver bearer token: %w", err)
		}
		generatedTok = true
		st.authTokenDraft = tok
		if m.host != nil {
			m.host.UpdateConfig(func(c *appcfg.Config) {
				c.MCPServerAuthToken = tok
			})
			m.host.SaveConfigAsync()
		}
	}

	if m.Running() {
		if generatedTok {
			if st.srv != nil {
				st.srv.SetAuthToken(tok)
			}
			m.statusRev.Bump()
			m.snippetRev.Bump()
		}
		return m.HookCoordFilePath(), nil
	}

	addr := strings.TrimSpace(m.cfg().MCPServerListenAddr)
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	normAddr, err := mcpserver.ValidateLoopbackAddr(addr)
	if err != nil {
		return "", err
	}
	if err := m.startWithHubAndAddr(nil, normAddr, tok); err != nil {
		if normAddr != "127.0.0.1:0" {
			if fallbackErr := m.startWithHubAndAddr(nil, "127.0.0.1:0", tok); fallbackErr == nil {
				return m.HookCoordFilePath(), nil
			}
		}
		return "", err
	}
	return m.HookCoordFilePath(), nil
}

// Stop gracefully shuts down the local MCP HTTP server (idempotent).
func (m *Module) Stop() error {
	return m.stopWithContext(nil)
}

func (m *Module) stopWithContext(ctx context.Context) error {
	if m.state == nil {
		return nil
	}
	st := m.state
	var err error
	if st.srv != nil {
		stopCtx := ctx
		var cancel context.CancelFunc
		if stopCtx == nil {
			stopCtx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
		}
		err = st.srv.Stop(stopCtx)
		if cancel != nil {
			cancel()
		}
		st.srv = nil
	}
	st.running = false
	st.boundAddr = ""
	m.statusRev.Bump()
	m.snippetRev.Bump()
	return err
}

// Running reports whether the built-in local MCP HTTP server is currently running.
func (m *Module) Running() bool {
	if m.state == nil {
		return false
	}
	if !m.isDemo() && m.state.srv != nil {
		return m.state.srv.Running()
	}
	return m.state.running
}

// Addr returns the currently bound loopback address or the configured address when stopped.
func (m *Module) Addr() string {
	st := m.ensureState()
	if strings.TrimSpace(st.boundAddr) != "" {
		return st.boundAddr
	}
	return m.cfg().EffectiveMCPServerAddr()
}

// StartIfEnabled starts the server if MCPServerEnabled is true in host config, or stops it otherwise.
func (m *Module) StartIfEnabled() {
	if !m.cfg().MCPServerEnabled {
		_ = m.Stop()
		return
	}
	_ = m.Start()
}

// SetEnabled toggles the built-in local MCP HTTP server, persists config, and shows toast feedback.
func (m *Module) SetEnabled(enabled bool) {
	st := m.ensureState()
	if !enabled {
		if m.host != nil {
			m.host.UpdateConfig(func(c *appcfg.Config) {
				c.MCPServerEnabled = false
			})
		}
		_ = m.Stop()
		st.lastErr = ""
		m.statusRev.Bump()
		m.snippetRev.Bump()
		if m.host != nil {
			m.host.SaveConfigAsync()
		}
		m.toast(i18n.T("t_mcpsrv_toast_stopped"), "", "info")
		return
	}

	candidate := strings.TrimSpace(st.listenAddrDraft)
	if candidate == "" {
		candidate = appcfg.DefaultMCPServerListenAddr
		st.listenAddrDraft = candidate
	}
	normAddr, err := mcpserver.ValidateLoopbackAddr(candidate)
	if err != nil {
		if m.host != nil {
			m.host.UpdateConfig(func(c *appcfg.Config) {
				c.MCPServerEnabled = false
			})
		}
		st.lastErr = i18n.Tf("t_mcpsrv_err_non_loopback", i18n.Args{"addr": candidate})
		m.statusRev.Bump()
		m.toast(i18n.T("t_mcpsrv_toast_start_failed"), st.lastErr, "error")
		return
	}
	if m.host != nil {
		m.host.UpdateConfig(func(c *appcfg.Config) {
			c.MCPServerEnabled = true
			c.MCPServerListenAddr = normAddr
		})
	}
	st.listenAddrDraft = normAddr
	if err := m.Start(); err != nil || !m.Running() {
		if m.host != nil {
			m.host.UpdateConfig(func(c *appcfg.Config) {
				c.MCPServerEnabled = false
			})
		}
		m.statusRev.Bump()
		m.toast(i18n.T("t_mcpsrv_toast_start_failed"), st.lastErr, "error")
		return
	}
	m.statusRev.Bump()
	m.snippetRev.Bump()
	if m.host != nil {
		m.host.SaveConfigAsync()
	}
	m.toast(i18n.T("t_mcpsrv_toast_started"), st.boundAddr, "success")
}

// ApplyListenAddr validates and persists the drafted loopback listen address, restarting if active.
func (m *Module) ApplyListenAddr() {
	st := m.ensureState()
	candidate := strings.TrimSpace(st.listenAddrDraft)
	if candidate == "" {
		candidate = appcfg.DefaultMCPServerListenAddr
	}
	normAddr, err := mcpserver.ValidateLoopbackAddr(candidate)
	if err != nil {
		st.lastErr = i18n.Tf("t_mcpsrv_err_non_loopback", i18n.Args{"addr": candidate})
		m.statusRev.Bump()
		m.toast(i18n.T("t_mcpsrv_toast_start_failed"), st.lastErr, "error")
		return
	}
	if m.host != nil {
		m.host.UpdateConfig(func(c *appcfg.Config) {
			c.MCPServerListenAddr = normAddr
		})
	}
	st.listenAddrDraft = normAddr
	st.lastErr = ""
	m.statusRev.Bump()
	m.snippetRev.Bump()
	if m.host != nil {
		m.host.SaveConfigAsync()
	}
	if m.cfg().MCPServerEnabled {
		_ = m.Stop()
		if err := m.Start(); err != nil || !m.Running() {
			m.toast(i18n.T("t_mcpsrv_toast_start_failed"), st.lastErr, "error")
			return
		}
		m.toast(i18n.T("t_mcpsrv_toast_started"), st.boundAddr, "success")
		return
	}
	m.toast(i18n.T("t_mcpsrv_toast_addr_saved"), normAddr, "success")
}

// ApplyAuthToken saves the optional local Bearer token and updates the running server in place.
func (m *Module) ApplyAuthToken(tok string) {
	st := m.ensureState()
	clean := strings.TrimSpace(tok)
	st.authTokenDraft = clean
	if m.host != nil {
		m.host.UpdateConfig(func(c *appcfg.Config) {
			c.MCPServerAuthToken = clean
		})
		m.host.SaveConfigAsync()
	}
	if st.srv != nil {
		st.srv.SetAuthToken(clean)
	}
	m.statusRev.Bump()
	m.snippetRev.Bump()
	if clean != "" {
		m.toast(i18n.T("t_mcpsrv_toast_token_saved"), i18n.T("t_mcpsrv_toast_token_enabled_desc"), "success")
	} else {
		m.toast(i18n.T("t_mcpsrv_toast_token_cleared"), "", "info")
	}
}

// GenerateAuthToken creates a cryptographically random 24-byte local Bearer token and activates it.
func (m *Module) GenerateAuthToken() {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return
	}
	tok := "adk_mcp_" + hex.EncodeToString(buf)
	m.ApplyAuthToken(tok)
}

// IndexRulesAndSkillsToSearchAsync indexes global Rules, Skills, and personal command snippets
// into the hybrid search engine on a background goroutine.
func (m *Module) IndexRulesAndSkillsToSearchAsync() {
	st := m.ensureState()
	if st.indexing {
		return
	}

	var (
		rulesSnap  []model.RuleFile
		skillsSnap []model.SkillEntry
	)
	if agPort, ok := host.UseService[registry.AgentRuntimePort](m.host); ok && agPort != nil {
		rulesSnap = append([]model.RuleFile(nil), agPort.RuleFiles()...)
		skillsSnap = append([]model.SkillEntry(nil), agPort.Skills()...)
	}

	cfgPath := ""
	dataDir := ""
	if m.host != nil {
		cfgPath = m.host.ConfigPath()
		dataDir = m.host.DataDir()
	}

	if m.isDemo() {
		snippetsSnap := loadPersistedSnippets(cfgPath, dataDir)
		total := len(rulesSnap) + len(skillsSnap) + len(snippetsSnap)
		st.lastIndexCount = total
		st.lastIndexAt = time.Now()
		st.lastIndexErr = ""
		m.indexRev.Bump()
		m.toast(
			i18n.T("t_mcpsrv_toast_index_done"),
			i18n.Tf("t_mcpsrv_toast_index_done_desc", i18n.Args{
				"rules":    len(rulesSnap),
				"skills":   len(skillsSnap),
				"snippets": len(snippetsSnap),
			}),
			"success",
		)
		return
	}

	h := m.hub()
	if h == nil || h.Search == nil {
		m.toast(i18n.T("t_mcpsrv_toast_index_failed"), i18n.T("t_mcpsrv_toast_index_unavailable"), "error")
		return
	}

	searchEng := h.Search
	st.indexing = true
	st.lastIndexErr = ""
	m.indexRev.Bump()

	go func() {
		snippetsSnap := loadPersistedSnippets(cfgPath, dataDir)
		docs := make([]storage.SearchDoc, 0, len(rulesSnap)+len(skillsSnap)+len(snippetsSnap))
		ruleCnt, skillCnt, snippetCnt := 0, 0, 0

		for _, rf := range rulesSnap {
			if !rf.Exists && strings.TrimSpace(rf.Content) == "" {
				continue
			}
			body := rf.Content
			if strings.TrimSpace(body) == "" && strings.TrimSpace(rf.Path) != "" {
				body = readBoundedTextFile(rf.Path, maxIndexedDocFileBytes)
			}
			key := "rule:" + firstNonEmpty(strings.TrimSpace(rf.ID), rf.Path)
			docs = append(docs, storage.SearchDoc{
				Key:        key,
				DocType:    "rule",
				AgentID:    strings.TrimSpace(rf.AgentID),
				EnvID:      strings.TrimSpace(rf.EnvID),
				Title:      firstNonEmpty(strings.TrimSpace(rf.Title), filepath.Base(rf.Path)),
				Summary:    strings.TrimSpace(rf.Path),
				ProjectDir: filepath.Dir(rf.Path),
				Body:       body,
			})
			ruleCnt++
		}

		for _, sk := range skillsSnap {
			body := sk.Content
			if strings.TrimSpace(body) == "" && strings.TrimSpace(sk.SkillMDPath) != "" {
				body = readBoundedTextFile(sk.SkillMDPath, maxIndexedDocFileBytes)
			}
			key := "skill:" + firstNonEmpty(strings.TrimSpace(sk.ID), sk.SkillMDPath, sk.DirPath)
			docs = append(docs, storage.SearchDoc{
				Key:        key,
				DocType:    "skill",
				AgentID:    strings.TrimSpace(sk.AgentID),
				EnvID:      strings.TrimSpace(sk.EnvID),
				Title:      firstNonEmpty(strings.TrimSpace(sk.Name), filepath.Base(sk.DirPath)),
				Summary:    firstNonEmpty(strings.TrimSpace(sk.Description), sk.SkillMDPath),
				ProjectDir: strings.TrimSpace(sk.DirPath),
				Body:       body,
			})
			skillCnt++
		}

		for _, sn := range snippetsSnap {
			content := strings.TrimSpace(sn.Content)
			if content == "" {
				continue
			}
			key := "skill:snippet:" + firstNonEmpty(strings.TrimSpace(sn.ID), uikit.TruncateText(sn.Title, 32))
			summary := strings.TrimSpace(strings.Join([]string{strings.TrimSpace(sn.Group), strings.TrimSpace(sn.Kind)}, " · "))
			summary = strings.Trim(summary, " ·")
			docs = append(docs, storage.SearchDoc{
				Key:     key,
				DocType: "skill",
				AgentID: firstNonEmpty(strings.TrimSpace(sn.AgentID), "common"),
				EnvID:   "local",
				Title:   firstNonEmpty(strings.TrimSpace(sn.Title), uikit.TruncateText(content, 48)),
				Summary: summary,
				Body:    content,
			})
			snippetCnt++
		}

		var err error
		if len(docs) > 0 {
			err = searchEng.UpsertDocsBatch(docs)
		}

		m.updateUI(func() {
			cur := m.ensureState()
			cur.indexing = false
			if err != nil {
				cur.lastIndexErr = err.Error()
				m.indexRev.Bump()
				m.toast(i18n.T("t_mcpsrv_toast_index_failed"), err.Error(), "error")
				return
			}
			cur.lastIndexCount = len(docs)
			cur.lastIndexAt = time.Now()
			cur.lastIndexErr = ""
			m.indexRev.Bump()
			m.toast(
				i18n.T("t_mcpsrv_toast_index_done"),
				i18n.Tf("t_mcpsrv_toast_index_done_desc", i18n.Args{
					"rules":    ruleCnt,
					"skills":   skillCnt,
					"snippets": snippetCnt,
				}),
				"success",
			)
		})
	}()
}

func snippetsFilePath(cfgPath, dataDir string) string {
	if strings.TrimSpace(cfgPath) != "" {
		return filepath.Join(filepath.Dir(cfgPath), snippetsFileName)
	}
	if strings.TrimSpace(dataDir) != "" {
		return filepath.Join(dataDir, "config", snippetsFileName)
	}
	return ""
}

func loadPersistedSnippets(cfgPath, dataDir string) []indexedSnippetDoc {
	p := snippetsFilePath(cfgPath, dataDir)
	if p == "" {
		return nil
	}
	raw, err := os.ReadFile(p)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var payload indexedSnippetPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	return payload.Snippets
}

func readBoundedTextFile(path string, maxBytes int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return ""
	}
	return string(raw)
}

// ResolveOpenFileSpec parses path, path:line, or path:line:col and cleans the path for editor navigation.
func ResolveOpenFileSpec(raw string) (path string, line int, col int) {
	filePath, line, col := parseOpenFileSpec(raw)
	if filePath == "" {
		return "", 0, 0
	}
	if !filepath.IsAbs(filePath) && !strings.HasPrefix(filePath, `\\`) {
		if abs, err := filepath.Abs(filePath); err == nil && strings.TrimSpace(abs) != "" {
			filePath = abs
		}
	}
	return filepath.Clean(filePath), line, col
}

func formatOpenFileSpec(path string, line, col int) string {
	p := strings.TrimSpace(path)
	if p == "" {
		return ""
	}
	if line > 0 {
		if col > 0 {
			return fmt.Sprintf("%s:%d:%d", p, line, col)
		}
		return fmt.Sprintf("%s:%d", p, line)
	}
	return p
}

// parseOpenFileSpec parses path, path:line, and path:line:col (supporting Windows drive letters and UNC paths).
func parseOpenFileSpec(raw string) (path string, line int, col int) {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	if s == "" {
		return "", 0, 0
	}

	splitTrailingPositiveInt := func(in string) (prefix string, num int, ok bool) {
		idx := strings.LastIndexByte(in, ':')
		if idx <= 1 || idx == len(in)-1 {
			return in, 0, false
		}
		tail := in[idx+1:]
		if strings.ContainsAny(tail, `/\ `) {
			return in, 0, false
		}
		n, err := strconv.Atoi(tail)
		if err != nil || n <= 0 {
			return in, 0, false
		}
		return in[:idx], n, true
	}

	if p1, n1, ok1 := splitTrailingPositiveInt(s); ok1 {
		if p2, n2, ok2 := splitTrailingPositiveInt(p1); ok2 {
			return strings.TrimSpace(p2), n2, n1
		}
		return strings.TrimSpace(p1), n1, 1
	}
	return s, 0, 0
}

// BuildClientJSON generates the copyable MCP client configuration snippet for "stdio" or "http" mode.
func (m *Module) BuildClientJSON(mode string) string {
	st := m.ensureState()
	cfg := m.cfg()
	addr := cfg.EffectiveMCPServerAddr()
	if strings.TrimSpace(st.boundAddr) != "" {
		addr = st.boundAddr
	}
	dataDir := ""
	if m.host != nil {
		dataDir = strings.TrimSpace(m.host.DataDir())
	}
	tok := strings.TrimSpace(cfg.MCPServerAuthToken)
	demo := m.isDemo()
	key := clientJSONCacheKey{
		mode:      mode,
		addr:      addr,
		enabled:   cfg.MCPServerEnabled,
		dataDir:   dataDir,
		authToken: tok,
		demo:      demo,
	}
	return st.clientJSONMemo.Get(key, func() string {
		if mode == "http" {
			entry := map[string]any{
				"url": "http://" + addr + "/mcp",
			}
			if tok != "" {
				entry["headers"] = map[string]string{
					"Authorization": "Bearer " + tok,
				}
			}
			doc := map[string]any{
				"mcpServers": map[string]any{
					"agent_deck": entry,
				},
			}
			raw, _ := json.MarshalIndent(doc, "", "  ")
			return string(raw)
		}

		exePath := "agent_deck.exe"
		if !demo {
			exePath = resolveExecutablePathCached()
		}
		doc := map[string]any{
			"mcpServers": map[string]any{
				"agent_deck": map[string]any{
					"command": exePath,
					"args":    []string{"mcp-serve"},
				},
			},
		}
		raw, _ := json.MarshalIndent(doc, "", "  ")
		return string(raw)
	})
}

func mcpServerToolDescKey(toolName string) string {
	switch toolName {
	case "search_agent_memory":
		return "t_mcpsrv_tool_search_memory_desc"
	case "list_recent_sessions":
		return "t_mcpsrv_tool_list_sessions_desc"
	case "get_session_summary":
		return "t_mcpsrv_tool_session_summary_desc"
	case "notify_desktop":
		return "t_mcpsrv_tool_notify_desktop_desc"
	case "open_workspace_file":
		return "t_mcpsrv_tool_open_file_desc"
	case "list_listening_ports":
		return "t_mcpsrv_tool_list_ports_desc"
	default:
		return ""
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
