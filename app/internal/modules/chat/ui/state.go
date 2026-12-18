package ui

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/git"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	chatarena "agent_deck/internal/modules/chat"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

type arenaModelSource struct {
	ID           string
	Label        string
	SourceKind   string // gateway | direct | demo
	Protocol     appcfg.Protocol
	BaseURL      string
	APIKey       string
	Model        string
	ExtraHeaders map[string]string
}

type arenaColumnUI struct {
	ID           string
	SourceID     string
	Label        string
	SourceKind   string // gateway | direct | demo
	Protocol     appcfg.Protocol
	BaseURL      string
	APIKey       string
	Model        string
	ExtraHeaders map[string]string

	Running      bool
	Status       string // idle | running | done | error | canceled
	Content      string
	TTFTMs       int64
	TotalMs      int64
	InputTokens  int64
	OutputTokens int64
	EstCostUSD   float64
	Error        string
	Winner       bool

	// Cached streaming block split to avoid re-scanning unchanged content on hover/scroll frames
	cachedSplitSrc       string
	cachedSplitCompleted []string
	cachedSplitTail      string
}

type markdownOptionsCacheKey struct {
	dark          bool
	presetID      string
	locale        string
	monoFont      string
	fontScale     float32
	fontWeight    int
	monoWeight    int
	controlRadius float32
}

// SessionAnnotation stores persisted user pin state, note, and tags for a historical session.
type SessionAnnotation = host.SessionAnnotation

// chatUIState holds UI state for ModuleChat (Multi-Model Arena + Cross-Agent Handoff)
// as well as persisted session annotations.
type chatUIState struct {
	SubTab int

	// Multi-Model Arena state
	Columns              []arenaColumnUI
	ColumnsInitialized   bool
	NextColSeq           int
	SystemPrompt         string
	SystemPromptExpanded bool
	PromptDraft          string
	LastPrompt           string
	History              []chatarena.ArenaMessage
	Running              bool
	Cancel               context.CancelFunc
	RunSeq               uint64

	// Cross-Agent Session Handoff & Knowledge Extraction state
	HandoffSessionKey   string
	HandoffDetail       *model.SessionDetail
	HandoffLoading      bool
	HandoffLoadRunner   uistore.LatestRunner
	HandoffPackage      *chatarena.HandoffPackage
	HandoffDraftKind    string // handoff | rule | skill
	HandoffFilename     string
	HandoffBuf          *editor.Buffer
	HandoffEditor       *editor.State
	HandoffRefining     bool
	HandoffRefineRunner uistore.LatestRunner
	HandoffTargetAgent  string // claude | codex | gemini | opencode | agy
	HandoffSaveRuleID   string
	HandoffSaving       bool
	HandoffLaunching    bool
	HandoffSessionQuery string

	// Inline session note/tag editor drafts (actual annotations live in host.SharedAnnotationStore)
	SessNoteEditingKey string
	SessNoteDraft      string
	SessTagsDraft      string

	// Cached model sources invalidated on config/agent/gateway events
	sourcesCacheValid     bool
	sourcesCacheDemo      bool
	sourcesCacheGWRunning bool
	sourcesCacheGWAddr    string
	sourcesCache          []arenaModelSource

	// Cached Markdown renderer options keyed by palette appearance and active locale
	mdOptsKey   markdownOptionsCacheKey
	mdOptsCache *markdown.Options

	// Memoized filtered session list for Handoff sidebar
	handoffSessionsRev          uint64
	filteredSessionsCacheValid  bool
	filteredSessionsCacheRev    uint64
	filteredSessionsCacheLen    int
	filteredSessionsCacheFirstK string
	filteredSessionsCacheLastK  string
	filteredSessionsCacheQuery  string
	filteredSessionsCache       []model.SessionMeta
}

func (m *Module) ensureState() *chatUIState {
	if m.state == nil {
		m.state = &chatUIState{
			SubTab:             SubTabArena,
			HandoffDraftKind:   DraftKindHandoff,
			HandoffTargetAgent: "claude",
		}
	}
	if m.state.HandoffTargetAgent == "" {
		m.state.HandoffTargetAgent = "claude"
	}
	if !m.state.ColumnsInitialized {
		m.initDefaultArenaColumns()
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

func (m *Module) dataDir() string {
	if m.host == nil {
		return ""
	}
	return m.host.DataDir()
}

func (m *Module) snapDir() string {
	if m.host == nil {
		return ""
	}
	return m.host.SnapDir()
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
	if m.privacyMask() {
		preview = i18n.T("t_common_privacy_clipboard_notice")
	}
	m.toast(title, preview, "success")
}

func (m *Module) sessionPort() (host.SessionRuntimePort, bool) {
	return host.UseService[host.SessionRuntimePort](m.host)
}

func (m *Module) gatewayPort() (host.GatewayRuntimePort, bool) {
	return host.UseService[host.GatewayRuntimePort](m.host)
}

func (m *Module) agentPort() (registry.AgentRuntimePort, bool) {
	return host.UseService[registry.AgentRuntimePort](m.host)
}

func (m *Module) isGatewayRunning() bool {
	if gw, ok := m.gatewayPort(); ok && gw != nil {
		return gw.Running()
	}
	return false
}

func (m *Module) chatGatewayBaseURL() string {
	addr := m.cfg().EffectiveGatewayClientAddr()
	if !m.isDemo() {
		if gw, ok := m.gatewayPort(); ok && gw != nil && gw.Running() && strings.TrimSpace(gw.Addr()) != "" {
			raw := strings.TrimSpace(gw.Addr())
			if strings.HasPrefix(raw, "0.0.0.0:") {
				addr = "127.0.0.1:" + strings.TrimPrefix(raw, "0.0.0.0:")
			} else if strings.HasPrefix(raw, "[::]:") {
				addr = "127.0.0.1:" + strings.TrimPrefix(raw, "[::]:")
			} else {
				addr = raw
			}
		}
	}
	if strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://") {
		return strings.TrimRight(addr, "/")
	}
	return "http://" + strings.TrimRight(addr, "/")
}

func (m *Module) chatGatewayAuthToken() string {
	return strings.TrimSpace(m.cfg().Gateway.AuthToken)
}

func (m *Module) invalidateArenaSourcesCache() {
	if m.state != nil {
		m.state.sourcesCacheValid = false
	}
	m.tabRev.Bump()
	m.msgRev.Bump()
	m.handoffRev.Bump()
}

func (m *Module) invalidateHandoffSessionsCache() {
	if m.state != nil {
		m.state.handoffSessionsRev++
		m.state.filteredSessionsCacheValid = false
	}
	m.sidebarRev.Bump()
}

func (m *Module) filteredHandoffSessions(allSessions []model.SessionMeta, query string) []model.SessionMeta {
	st := m.ensureState()
	q := strings.ToLower(strings.TrimSpace(query))
	n := len(allSessions)
	firstK, lastK := "", ""
	if n > 0 {
		firstK = allSessions[0].Key
		lastK = allSessions[n-1].Key
	}
	if st.filteredSessionsCacheValid &&
		st.filteredSessionsCacheRev == st.handoffSessionsRev &&
		st.filteredSessionsCacheLen == n &&
		st.filteredSessionsCacheFirstK == firstK &&
		st.filteredSessionsCacheLastK == lastK &&
		st.filteredSessionsCacheQuery == q {
		return st.filteredSessionsCache
	}
	const maxShown = 60
	capHint := n
	if capHint > maxShown {
		capHint = maxShown
	}
	out := make([]model.SessionMeta, 0, capHint)
	for _, meta := range allSessions {
		if q != "" {
			hay := strings.ToLower(meta.Title + " " + meta.AgentName + " " + meta.ProjectDir + " " + meta.SessionID)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, meta)
		if len(out) >= maxShown {
			break
		}
	}
	st.filteredSessionsCacheValid = true
	st.filteredSessionsCacheRev = st.handoffSessionsRev
	st.filteredSessionsCacheLen = n
	st.filteredSessionsCacheFirstK = firstK
	st.filteredSessionsCacheLastK = lastK
	st.filteredSessionsCacheQuery = q
	st.filteredSessionsCache = out
	return out
}

func (m *Module) gatewayStateKey() (running bool, addr string) {
	if gw, ok := m.gatewayPort(); ok && gw != nil {
		return gw.Running(), strings.TrimSpace(gw.Addr())
	}
	return false, ""
}

func (m *Module) collectArenaModelSources() []arenaModelSource {
	st := m.state
	demo := m.isDemo()
	gwUp, gwAddr := m.gatewayStateKey()
	if st != nil && st.sourcesCacheValid &&
		st.sourcesCacheDemo == demo &&
		st.sourcesCacheGWRunning == gwUp &&
		st.sourcesCacheGWAddr == gwAddr {
		return st.sourcesCache
	}
	out := m.buildArenaModelSources()
	if st != nil {
		st.sourcesCache = out
		st.sourcesCacheDemo = demo
		st.sourcesCacheGWRunning = gwUp
		st.sourcesCacheGWAddr = gwAddr
		st.sourcesCacheValid = true
	}
	return out
}

func (m *Module) buildArenaModelSources() []arenaModelSource {
	if m.isDemo() {
		return []arenaModelSource{
			{
				ID:         "demo:claude",
				Label:      "Claude (Demo)",
				SourceKind: "demo",
				Protocol:   appcfg.ProtocolAnthropicMessages,
				BaseURL:    "demo://anthropic",
				Model:      "claude-sonnet-4-5",
			},
			{
				ID:         "demo:openai",
				Label:      "OpenAI (Demo)",
				SourceKind: "demo",
				Protocol:   appcfg.ProtocolOpenAIChat,
				BaseURL:    "demo://openai",
				Model:      "gpt-5",
			},
			{
				ID:         "demo:gemini",
				Label:      "Gemini (Demo)",
				SourceKind: "demo",
				Protocol:   appcfg.ProtocolGemini,
				BaseURL:    "demo://gemini",
				Model:      "gemini-2.5-pro",
			},
			{
				ID:         "demo:deepseek",
				Label:      "DeepSeek (Demo)",
				SourceKind: "demo",
				Protocol:   appcfg.ProtocolOpenAIChat,
				BaseURL:    "demo://deepseek",
				Model:      "deepseek-r1",
			},
		}
	}

	var out []arenaModelSource
	seen := map[string]bool{}
	add := func(src arenaModelSource) {
		if strings.TrimSpace(src.BaseURL) == "" && strings.TrimSpace(src.Model) == "" {
			return
		}
		key := strings.ToLower(src.SourceKind + "|" + string(src.Protocol) + "|" + src.BaseURL + "|" + src.Model)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, src)
	}

	cfg := m.cfg()
	gwBase := m.chatGatewayBaseURL()
	gwToken := m.chatGatewayAuthToken()
	gwUp := m.isGatewayRunning()

	// 1. Local Gateway configured upstreams (prefer gateway route when running, plus direct routes).
	for i, up := range cfg.Gateway.Upstreams {
		if !up.Enabled {
			continue
		}
		models := make([]string, 0, len(up.Models)+1)
		if mod := strings.TrimSpace(up.DefaultModel); mod != "" {
			models = append(models, mod)
		}
		for _, mod := range up.Models {
			mod = strings.TrimSpace(mod)
			if mod != "" && !strings.EqualFold(mod, up.DefaultModel) {
				models = append(models, mod)
			}
		}
		if len(models) == 0 {
			models = append(models, defaultModelForProtocol(up.Protocol))
		}
		upName := firstNonEmpty(up.Name, up.ID, fmt.Sprintf("Upstream %d", i+1))
		for mi, mod := range models {
			if mi >= 3 {
				break
			}
			if gwUp {
				add(arenaModelSource{
					ID:         fmt.Sprintf("gw:%s:%s", up.ID, mod),
					Label:      "Gateway · " + upName,
					SourceKind: chatarena.SourceGateway,
					Protocol:   appcfg.ProtocolOpenAIChat,
					BaseURL:    gwBase,
					APIKey:     gwToken,
					Model:      mod,
				})
			}
			if strings.TrimSpace(up.BaseURL) != "" {
				add(arenaModelSource{
					ID:           fmt.Sprintf("up:%s:%s", up.ID, mod),
					Label:        upName,
					SourceKind:   chatarena.SourceDirect,
					Protocol:     up.Protocol,
					BaseURL:      strings.TrimSpace(up.BaseURL),
					APIKey:       strings.TrimSpace(up.APIKey),
					Model:        mod,
					ExtraHeaders: up.ExtraHeaders,
				})
			}
		}
	}

	// 2. Discovered Agent endpoints with usable BaseURL / APIKey / Model.
	if agPort, ok := m.agentPort(); ok && agPort != nil {
		for _, ag := range agPort.Agents() {
			if !ag.Installed {
				continue
			}
			base := strings.TrimSpace(ag.Visual.BaseURL)
			mod := strings.TrimSpace(ag.Visual.Model)
			if base == "" && mod == "" {
				continue
			}
			proto := protocolForAgentID(ag.Spec.ID)
			if base == "" {
				if gwUp {
					add(arenaModelSource{
						ID:         "agent-gw:" + ag.Key,
						Label:      "Gateway · " + ag.Spec.Name,
						SourceKind: chatarena.SourceGateway,
						Protocol:   appcfg.ProtocolOpenAIChat,
						BaseURL:    gwBase,
						APIKey:     gwToken,
						Model:      firstNonEmpty(mod, defaultModelForProtocol(proto)),
					})
				}
				continue
			}
			add(arenaModelSource{
				ID:         "agent:" + ag.Key,
				Label:      ag.Spec.Name,
				SourceKind: chatarena.SourceDirect,
				Protocol:   proto,
				BaseURL:    base,
				APIKey:     strings.TrimSpace(ag.Visual.APIKey),
				Model:      firstNonEmpty(mod, defaultModelForProtocol(proto)),
			})
		}
	}

	// 3. Fallback local gateway presets so Arena is always ready to edit & run.
	if len(out) < 2 {
		add(arenaModelSource{
			ID:         "gw:default:claude",
			Label:      "Local Gateway",
			SourceKind: chatarena.SourceGateway,
			Protocol:   appcfg.ProtocolOpenAIChat,
			BaseURL:    gwBase,
			APIKey:     gwToken,
			Model:      "claude-sonnet-4-5",
		})
		add(arenaModelSource{
			ID:         "gw:default:openai",
			Label:      "Local Gateway",
			SourceKind: chatarena.SourceGateway,
			Protocol:   appcfg.ProtocolOpenAIChat,
			BaseURL:    gwBase,
			APIKey:     gwToken,
			Model:      "gpt-5",
		})
		add(arenaModelSource{
			ID:         "gw:default:gemini",
			Label:      "Local Gateway",
			SourceKind: chatarena.SourceGateway,
			Protocol:   appcfg.ProtocolOpenAIChat,
			BaseURL:    gwBase,
			APIKey:     gwToken,
			Model:      "gemini-2.5-pro",
		})
	}
	return out
}

func (m *Module) initDefaultArenaColumns() {
	st := m.state
	if st == nil {
		return
	}
	sources := m.collectArenaModelSources()
	want := 2
	if m.isDemo() || len(sources) >= 3 {
		want = 3
	}
	if want > len(sources) {
		want = len(sources)
	}
	st.Columns = make([]arenaColumnUI, 0, want)
	for i := 0; i < want; i++ {
		st.NextColSeq++
		src := sources[i]
		st.Columns = append(st.Columns, arenaColumnUI{
			ID:           fmt.Sprintf("col-%d", st.NextColSeq),
			SourceID:     src.ID,
			Label:        src.Label,
			SourceKind:   src.SourceKind,
			Protocol:     src.Protocol,
			BaseURL:      src.BaseURL,
			APIKey:       src.APIKey,
			Model:        src.Model,
			ExtraHeaders: src.ExtraHeaders,
			Status:       "idle",
		})
	}
	st.ColumnsInitialized = true
}

func (m *Module) addArenaColumn() {
	st := m.ensureState()
	if len(st.Columns) >= 4 || st.Running {
		return
	}
	sources := m.collectArenaModelSources()
	used := map[string]bool{}
	for _, col := range st.Columns {
		used[col.SourceID] = true
	}
	var picked arenaModelSource
	found := false
	for _, src := range sources {
		if !used[src.ID] {
			picked = src
			found = true
			break
		}
	}
	if !found && len(sources) > 0 {
		picked = sources[len(st.Columns)%len(sources)]
	}
	st.NextColSeq++
	st.Columns = append(st.Columns, arenaColumnUI{
		ID:           fmt.Sprintf("col-%d", st.NextColSeq),
		SourceID:     picked.ID,
		Label:        firstNonEmpty(picked.Label, "Local Gateway"),
		SourceKind:   firstNonEmpty(picked.SourceKind, chatarena.SourceGateway),
		Protocol:     picked.Protocol,
		BaseURL:      firstNonEmpty(picked.BaseURL, m.chatGatewayBaseURL()),
		APIKey:       picked.APIKey,
		Model:        firstNonEmpty(picked.Model, "gpt-4o"),
		ExtraHeaders: picked.ExtraHeaders,
		Status:       "idle",
	})
	m.msgRev.Bump()
	m.tabRev.Bump()
}

func (m *Module) removeArenaColumn(idx int) {
	st := m.ensureState()
	if st.Running || len(st.Columns) <= 2 || idx < 0 || idx >= len(st.Columns) {
		return
	}
	st.Columns = append(st.Columns[:idx], st.Columns[idx+1:]...)
	m.msgRev.Bump()
	m.tabRev.Bump()
}

func (m *Module) applyArenaSourceToColumn(colIdx int, src arenaModelSource) {
	st := m.ensureState()
	if st.Running || colIdx < 0 || colIdx >= len(st.Columns) {
		return
	}
	col := &st.Columns[colIdx]
	col.SourceID = src.ID
	col.Label = src.Label
	col.SourceKind = src.SourceKind
	col.Protocol = src.Protocol
	col.BaseURL = src.BaseURL
	col.APIKey = src.APIKey
	col.Model = src.Model
	col.ExtraHeaders = src.ExtraHeaders
	m.msgRev.Bump()
}

func (m *Module) markArenaWinner(colID string) {
	st := m.ensureState()
	for i := range st.Columns {
		if st.Columns[i].ID == colID {
			st.Columns[i].Winner = !st.Columns[i].Winner
		} else {
			st.Columns[i].Winner = false
		}
	}
	m.msgRev.Bump()
}

func (m *Module) stopArenaComparison() {
	st := m.ensureState()
	if st.Cancel != nil {
		st.Cancel()
		st.Cancel = nil
	}
	st.Running = false
	for i := range st.Columns {
		if st.Columns[i].Running {
			st.Columns[i].Running = false
			st.Columns[i].Status = "canceled"
		}
	}
	m.composerRev.Bump()
	m.msgRev.Bump()
	m.tabRev.Bump()
}

func (m *Module) clearArenaConversation() {
	st := m.ensureState()
	// 与「停止生成」区分：清空对话必须递增 RunSeq，使所有在途流式 chunk、完成与错误回调均被丢弃。
	st.RunSeq++
	if st.Cancel != nil {
		st.Cancel()
		st.Cancel = nil
	}
	st.Running = false
	st.History = nil
	st.LastPrompt = ""
	st.PromptDraft = ""
	for i := range st.Columns {
		st.Columns[i].Running = false
		st.Columns[i].Status = "idle"
		st.Columns[i].Content = ""
		st.Columns[i].TTFTMs = 0
		st.Columns[i].TotalMs = 0
		st.Columns[i].InputTokens = 0
		st.Columns[i].OutputTokens = 0
		st.Columns[i].EstCostUSD = 0
		st.Columns[i].Error = ""
		st.Columns[i].Winner = false
		st.Columns[i].cachedSplitSrc = ""
		st.Columns[i].cachedSplitCompleted = nil
		st.Columns[i].cachedSplitTail = ""
	}
	m.composerRev.Bump()
	m.msgRev.Bump()
	m.tabRev.Bump()
}

func (m *Module) startArenaComparison() {
	st := m.ensureState()
	prompt := strings.TrimSpace(st.PromptDraft)
	if prompt == "" {
		m.toast(i18n.T("t_chat_arena_empty_prompt_title"), i18n.T("t_chat_arena_empty_prompt_desc"), "warning")
		return
	}
	if len(st.Columns) == 0 {
		m.initDefaultArenaColumns()
	}

	if st.Cancel != nil {
		st.Cancel()
		st.Cancel = nil
	}

	st.RunSeq++
	seq := st.RunSeq
	ctx, cancel := context.WithCancel(context.Background())
	st.Cancel = cancel
	st.Running = true
	st.LastPrompt = prompt
	st.PromptDraft = ""

	msgs := make([]chatarena.ArenaMessage, 0, len(st.History)+2)
	if sys := strings.TrimSpace(st.SystemPrompt); sys != "" {
		msgs = append(msgs, chatarena.ArenaMessage{Role: "system", Content: sys})
	}
	msgs = append(msgs, st.History...)
	msgs = append(msgs, chatarena.ArenaMessage{Role: "user", Content: prompt})
	st.History = append(st.History, chatarena.ArenaMessage{Role: "user", Content: prompt})

	runCols := make([]chatarena.ArenaColumn, 0, len(st.Columns))
	for i := range st.Columns {
		col := &st.Columns[i]
		col.Running = true
		col.Status = "running"
		col.Content = ""
		col.TTFTMs = 0
		col.TotalMs = 0
		col.InputTokens = 0
		col.OutputTokens = 0
		col.EstCostUSD = 0
		col.Error = ""
		col.Winner = false
		col.cachedSplitSrc = ""
		col.cachedSplitCompleted = nil
		col.cachedSplitTail = ""

		runCols = append(runCols, chatarena.ArenaColumn{
			ID:           col.ID,
			Label:        col.Label,
			SourceKind:   col.SourceKind,
			Protocol:     col.Protocol,
			BaseURL:      col.BaseURL,
			APIKey:       col.APIKey,
			Model:        strings.TrimSpace(col.Model),
			ExtraHeaders: col.ExtraHeaders,
		})
	}
	m.composerRev.Bump()
	m.msgRev.Bump()
	m.tabRev.Bump()

	if m.isDemo() {
		go m.runDemoArenaStream(ctx, seq, runCols, prompt)
		return
	}

	runArena := m.runArenaFn
	if runArena == nil {
		runArena = chatarena.RunArenaConcurrent
	}

	go func() {
		coalescer := newArenaStreamCoalescer(runCols)
		flushDirty := func() {
			snaps := coalescer.DrainDirty()
			if len(snaps) == 0 {
				return
			}
			m.updateUI(func() {
				m.applyArenaStreamFlush(seq, snaps)
			})
		}

		stopTicker := make(chan struct{})
		tickerDone := make(chan struct{})
		go func() {
			defer close(tickerDone)
			ticker := time.NewTicker(33 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-stopTicker:
					return
				case <-ctx.Done():
					return
				case <-ticker.C:
					flushDirty()
				}
			}
		}()

		runArena(ctx, runCols, msgs,
			func(colID, chunk string) {
				coalescer.Append(colID, chunk)
			},
			func(resp chatarena.ArenaResponse) {
				buffered := coalescer.MarkDone(resp.ColumnID)
				m.updateUI(func() {
					m.applyArenaColumnResponse(seq, resp, buffered)
				})
			},
		)
		close(stopTicker)
		<-tickerDone
		flushDirty()
		m.updateUI(func() {
			m.applyArenaRunComplete(seq)
		})
	}()
}

func (m *Module) applyArenaStreamFlush(seq uint64, snaps []colStreamSnapshot) {
	cur := m.ensureState()
	if cur.RunSeq != seq {
		uikit.MarkScopedUpdate()
		return
	}
	for _, snap := range snaps {
		for i := range cur.Columns {
			if cur.Columns[i].ID == snap.colID {
				if cur.Columns[i].Running {
					cur.Columns[i].Content = snap.content
				}
				break
			}
		}
	}
	m.msgRev.Bump()
}

func (m *Module) applyArenaColumnResponse(seq uint64, resp chatarena.ArenaResponse, buffered string) {
	cur := m.ensureState()
	if cur.RunSeq != seq {
		uikit.MarkScopedUpdate()
		return
	}
	finalContent := resp.Content
	if finalContent == "" && buffered != "" {
		finalContent = buffered
	}
	for i := range cur.Columns {
		if cur.Columns[i].ID == resp.ColumnID {
			c := &cur.Columns[i]
			wasStopped := !c.Running && c.Status == "canceled"
			c.Running = false
			if !wasStopped {
				c.Content = finalContent
			} else if finalContent != "" && len(finalContent) > len(c.Content) {
				c.Content = finalContent
			}
			c.TTFTMs = resp.TTFTMs
			c.TotalMs = resp.TotalMs
			c.InputTokens = resp.InputTokens
			c.OutputTokens = resp.OutputTokens
			c.EstCostUSD = resp.EstCostUSD
			c.Error = resp.Error
			switch {
			case resp.Canceled || wasStopped:
				c.Status = "canceled"
			case resp.Error != "":
				c.Status = "error"
			default:
				c.Status = "done"
			}
			break
		}
	}
	m.msgRev.Bump()
}

func (m *Module) applyArenaRunComplete(seq uint64) {
	cur := m.ensureState()
	if cur.RunSeq != seq {
		uikit.MarkScopedUpdate()
		return
	}
	cur.Running = false
	if cur.Cancel != nil {
		cur.Cancel()
		cur.Cancel = nil
	}
	m.composerRev.Bump()
	m.msgRev.Bump()
	m.tabRev.Bump()
}

type colStreamSnapshot struct {
	colID   string
	content string
}

type arenaStreamColAccum struct {
	buf   strings.Builder
	dirty bool
	done  bool
}

type arenaStreamCoalescer struct {
	mu       sync.Mutex
	cols     map[string]*arenaStreamColAccum
	order    []string
	anyDirty bool
}

func newArenaStreamCoalescer(cols []chatarena.ArenaColumn) *arenaStreamCoalescer {
	c := &arenaStreamCoalescer{
		cols:  make(map[string]*arenaStreamColAccum, len(cols)),
		order: make([]string, 0, len(cols)),
	}
	for _, col := range cols {
		if _, exists := c.cols[col.ID]; exists {
			continue
		}
		c.cols[col.ID] = &arenaStreamColAccum{}
		c.order = append(c.order, col.ID)
	}
	return c
}

func (c *arenaStreamCoalescer) Append(colID, chunk string) {
	if chunk == "" {
		return
	}
	c.mu.Lock()
	acc := c.cols[colID]
	if acc != nil && !acc.done {
		acc.buf.WriteString(chunk)
		acc.dirty = true
		c.anyDirty = true
	}
	c.mu.Unlock()
}

func (c *arenaStreamCoalescer) DrainDirty() []colStreamSnapshot {
	c.mu.Lock()
	if !c.anyDirty {
		c.mu.Unlock()
		return nil
	}
	var snaps []colStreamSnapshot
	for _, id := range c.order {
		acc := c.cols[id]
		if acc != nil && acc.dirty && !acc.done {
			snaps = append(snaps, colStreamSnapshot{
				colID:   id,
				content: acc.buf.String(),
			})
			acc.dirty = false
		}
	}
	c.anyDirty = false
	c.mu.Unlock()
	return snaps
}

func (c *arenaStreamCoalescer) MarkDone(colID string) string {
	c.mu.Lock()
	var content string
	if acc := c.cols[colID]; acc != nil {
		acc.done = true
		acc.dirty = false
		content = acc.buf.String()
	}
	c.mu.Unlock()
	return content
}

func (m *Module) runDemoArenaStream(ctx context.Context, seq uint64, cols []chatarena.ArenaColumn, prompt string) {
	type demoProfile struct {
		ttftMs int64
		stepMs int64
		inTok  int64
		outTok int64
		chunks []string
	}
	demoText := func(idx int, mod string) demoProfile {
		shortPrompt := uikit.TruncateText(prompt, 72)
		switch idx % 3 {
		case 0:
			return demoProfile{
				ttftMs: 210,
				stepMs: 55,
				inTok:  310,
				outTok: 186,
				chunks: []string{
					"### Architectural Recommendation (" + mod + ")\n\n",
					"For **`" + shortPrompt + "`**, prioritize clear module boundaries and atomic persistence:\n\n",
					"1. **Isolate side effects** behind a single worker goroutine (`SerialSaveQueue`) so UI frames stay lock-free.\n",
					"2. **Stream incrementally** with `bufio.Reader` and attach `context.CancelFunc` to close the response body immediately on stop.\n",
					"3. **Fail safely** with deterministic offline fallbacks whenever the local gateway is stopped.\n\n",
					"```go\nctx, cancel := context.WithCancel(parent)\ndefer cancel()\n```",
				},
			}
		case 1:
			return demoProfile{
				ttftMs: 145,
				stepMs: 42,
				inTok:  310,
				outTok: 152,
				chunks: []string{
					"### Fast Implementation Plan (" + mod + ")\n\n",
					"Handling **`" + shortPrompt + "`** with minimal latency:\n\n",
					"- **Step 1**: Normalize protocol endpoints (`/v1/chat/completions`, `/v1/messages`, Gemini SSE).\n",
					"- **Step 2**: Measure `TTFTMs` on the first non-empty delta token and estimate cost via per-model pricing.\n",
					"- **Step 3**: Expose one-click copy and winner selection for fast side-by-side review.\n\n",
					"> Tip: Route through the local AgentDeck gateway for unified failover and telemetry.",
				},
			}
		default:
			return demoProfile{
				ttftMs: 280,
				stepMs: 62,
				inTok:  310,
				outTok: 204,
				chunks: []string{
					"### Trade-off Analysis (" + mod + ")\n\n",
					"Evaluating **`" + shortPrompt + "`** across speed, cost, and reliability:\n\n",
					"| Dimension | Gateway Route | Direct Upstream |\n",
					"| --- | --- | --- |\n",
					"| Failover | Automatic circuit breaker | Manual switch |\n",
					"| Metrics | Unified DuckDB + DevTools | Client-side only |\n",
					"| Latency | +1-2ms local loopback | Lowest raw RTT |\n\n",
					"**Recommendation**: Use the local gateway by default and direct endpoints for latency benchmarking.",
				},
			}
		}
	}

	doneCh := make(chan struct{}, len(cols))
	for i, col := range cols {
		idx := i
		c := col
		go func() {
			defer func() { doneCh <- struct{}{} }()
			prof := demoText(idx, firstNonEmpty(c.Model, "demo-model"))
			start := time.Now()
			select {
			case <-ctx.Done():
				m.finishDemoArenaCol(seq, c.ID, "", 0, time.Since(start).Milliseconds(), 0, 0, true)
				return
			case <-time.After(time.Duration(prof.ttftMs) * time.Millisecond):
			}
			ttft := time.Since(start).Milliseconds()
			var acc strings.Builder
			for _, ch := range prof.chunks {
				select {
				case <-ctx.Done():
					m.finishDemoArenaCol(seq, c.ID, acc.String(), ttft, time.Since(start).Milliseconds(), prof.inTok, int64(len(acc.String())/4), true)
					return
				case <-time.After(time.Duration(prof.stepMs) * time.Millisecond):
				}
				acc.WriteString(ch)
				snap := acc.String()
				m.updateUI(func() {
					m.applyDemoArenaChunk(seq, c.ID, snap, ttft)
				})
			}
			m.finishDemoArenaCol(seq, c.ID, acc.String(), ttft, time.Since(start).Milliseconds(), prof.inTok, prof.outTok, false)
		}()
	}
	for range cols {
		<-doneCh
	}
	m.updateUI(func() {
		m.applyArenaRunComplete(seq)
	})
}

func (m *Module) applyDemoArenaChunk(seq uint64, colID, snap string, ttft int64) {
	cur := m.ensureState()
	if cur.RunSeq != seq {
		uikit.MarkScopedUpdate()
		return
	}
	for ci := range cur.Columns {
		if cur.Columns[ci].ID == colID {
			if cur.Columns[ci].Running {
				cur.Columns[ci].Content = snap
			}
			if cur.Columns[ci].TTFTMs == 0 {
				cur.Columns[ci].TTFTMs = ttft
			}
			break
		}
	}
	m.msgRev.Bump()
}

func (m *Module) finishDemoArenaCol(seq uint64, colID, content string, ttftMs, totalMs, inTok, outTok int64, canceled bool) {
	m.updateUI(func() {
		cur := m.ensureState()
		if cur.RunSeq != seq {
			uikit.MarkScopedUpdate()
			return
		}
		for i := range cur.Columns {
			if cur.Columns[i].ID == colID {
				col := &cur.Columns[i]
				wasStopped := !col.Running && col.Status == "canceled"
				col.Running = false
				if !wasStopped {
					col.Content = content
				} else if content != "" && len(content) > len(col.Content) {
					col.Content = content
				}
				col.TTFTMs = ttftMs
				col.TotalMs = totalMs
				col.InputTokens = inTok
				col.OutputTokens = outTok
				col.EstCostUSD = chatarena.EstimateCostUSD(col.Model, inTok, outTok)
				if canceled || wasStopped {
					col.Status = "canceled"
				} else {
					col.Status = "done"
				}
				break
			}
		}
		m.msgRev.Bump()
	})
}

// --- Cross-Agent Session Handoff & Knowledge Extraction ---

func (m *Module) setHandoffEditorText(filename, text string) {
	st := m.ensureState()
	st.HandoffFilename = filename
	if st.HandoffBuf == nil || st.HandoffEditor == nil {
		buf := editor.NewBuffer(text)
		buf.SetLanguage(editor.LanguageForText(firstNonEmpty(filepath.Base(filename), "handoff.md"), text))
		st.HandoffBuf = buf
		st.HandoffEditor = &editor.State{Buffer: buf, SoftWrap: true}
		m.handoffRev.Bump()
		return
	}
	st.HandoffBuf.Reset(text)
	st.HandoffBuf.SetLanguage(editor.LanguageForText(firstNonEmpty(filepath.Base(filename), "handoff.md"), text))
	st.HandoffEditor.Refresh()
	m.handoffRev.Bump()
}

func (m *Module) currentHandoffEditorText() string {
	st := m.ensureState()
	if st.HandoffBuf == nil {
		return ""
	}
	var buf bytes.Buffer
	_, _ = st.HandoffBuf.WriteTo(&buf)
	return buf.String()
}

func (m *Module) openSessionInHandoffState(detail model.SessionDetail, initialKind string) {
	st := m.ensureState()
	st.SubTab = SubTabHandoff
	st.HandoffLoading = false
	m.tabRev.Bump()
	m.applyLoadedHandoffDetail(detail, initialKind)
}

func (m *Module) loadSessionForHandoffWithKind(meta model.SessionMeta, initialKind string) {
	st := m.ensureState()
	st.HandoffSessionKey = meta.Key
	m.sidebarRev.Bump()

	sp, hasSP := m.sessionPort()
	if hasSP && sp != nil {
		if cur := sp.CurrentDetail(); cur != nil && cur.Meta.Key == meta.Key {
			m.applyLoadedHandoffDetail(*cur, initialKind)
			return
		}
	}

	var reader model.SessionReader
	if hasSP && sp != nil {
		reader = sp.Reader()
	}

	if reader == nil {
		m.applyLoadedHandoffDetail(model.SessionDetail{Meta: meta}, initialKind)
		return
	}

	type handoffLoadResult struct {
		detail model.SessionDetail
		err    error
	}
	st.HandoffLoading = true
	m.handoffRev.Bump()
	uistore.RunLatest(&st.HandoffLoadRunner, context.Background(), m.updateUI, func(_ context.Context) handoffLoadResult {
		loaded, err := reader.LoadDetail(meta)
		if err != nil {
			return handoffLoadResult{err: err}
		}
		if loaded == nil {
			return handoffLoadResult{detail: model.SessionDetail{Meta: meta}}
		}
		return handoffLoadResult{detail: *loaded}
	}, func(res handoffLoadResult) {
		cur := m.ensureState()
		cur.HandoffLoading = false
		if res.err != nil {
			m.handoffRev.Bump()
			m.toast(i18n.T("t_common_session_load_failed"), i18n.FormatError(res.err), "error")
			return
		}
		m.applyLoadedHandoffDetail(res.detail, initialKind)
	})
}

func (m *Module) applyLoadedHandoffDetail(detail model.SessionDetail, draftKind string) {
	st := m.ensureState()
	copied := detail
	st.HandoffDetail = &copied
	st.HandoffSessionKey = detail.Meta.Key
	pkg := chatarena.BuildDeterministicHandoff(copied)
	st.HandoffPackage = &pkg

	switch strings.ToLower(strings.TrimSpace(draftKind)) {
	case DraftKindRule:
		st.HandoffDraftKind = DraftKindRule
		fname, content := chatarena.BuildRuleOrSkillDraftFromPackage(pkg, copied.Meta.Summary, DraftKindRule)
		m.setHandoffEditorText(fname, content)
	case DraftKindSkill:
		st.HandoffDraftKind = DraftKindSkill
		fname, content := chatarena.BuildRuleOrSkillDraftFromPackage(pkg, copied.Meta.Summary, DraftKindSkill)
		m.setHandoffEditorText(fname, content)
	default:
		st.HandoffDraftKind = DraftKindHandoff
		m.setHandoffEditorText("handoff.md", pkg.Markdown)
	}
	m.sidebarRev.Bump()
	m.handoffRev.Bump()
}

func (m *Module) generateLocalHandoffNow() {
	st := m.ensureState()
	if st.HandoffDetail == nil {
		m.toast(i18n.T("t_chat_handoff_no_session_title"), i18n.T("t_chat_handoff_no_session_desc"), "warning")
		return
	}
	pkg := chatarena.BuildDeterministicHandoff(*st.HandoffDetail)
	st.HandoffPackage = &pkg
	st.HandoffDraftKind = DraftKindHandoff
	m.setHandoffEditorText("handoff.md", pkg.Markdown)
	m.sidebarRev.Bump()
	m.handoffRev.Bump()
	m.toast(i18n.T("t_chat_handoff_generated_title"), firstNonEmpty(pkg.Title, "handoff.md"), "success")
}

func (m *Module) generateHandoffRuleOrSkillNow(kind string) {
	st := m.ensureState()
	if st.HandoffDetail == nil {
		m.toast(i18n.T("t_chat_handoff_no_session_title"), i18n.T("t_chat_handoff_no_session_desc"), "warning")
		return
	}
	var pkg chatarena.HandoffPackage
	if st.HandoffPackage != nil {
		pkg = *st.HandoffPackage
	} else {
		pkg = chatarena.BuildDeterministicHandoff(*st.HandoffDetail)
		st.HandoffPackage = &pkg
	}
	fname, content := chatarena.BuildRuleOrSkillDraftFromPackage(pkg, st.HandoffDetail.Meta.Summary, kind)
	st.HandoffDraftKind = kind
	m.setHandoffEditorText(fname, content)
	m.sidebarRev.Bump()
	m.handoffRev.Bump()
	m.toast(i18n.T("t_chat_handoff_distilled_title"), fname, "success")
}

func (m *Module) refineHandoffWithAIAsync() {
	st := m.ensureState()
	if st.HandoffDetail == nil && st.HandoffPackage == nil {
		m.toast(i18n.T("t_chat_handoff_no_session_title"), i18n.T("t_chat_handoff_no_session_desc"), "warning")
		return
	}
	var pkg chatarena.HandoffPackage
	if st.HandoffPackage != nil {
		pkg = *st.HandoffPackage
	} else if st.HandoffDetail != nil {
		pkg = chatarena.BuildDeterministicHandoff(*st.HandoffDetail)
		st.HandoffPackage = &pkg
	}
	if curMD := strings.TrimSpace(m.currentHandoffEditorText()); curMD != "" {
		pkg.Markdown = curMD
	}

	if m.isDemo() {
		st.HandoffRefining = true
		m.sidebarRev.Bump()
		m.handoffRev.Bump()
		uistore.RunLatest(&st.HandoffRefineRunner, context.Background(), m.updateUI, func(ctx context.Context) string {
			select {
			case <-ctx.Done():
				return ""
			case <-time.After(420 * time.Millisecond):
			}
			return "# AI-Refined Handoff: " + pkg.Title + "\n\n" +
				"## Executive Brief\n\n" +
				pkg.GoalSummary + "\n\n" +
				"## High-Priority Next Actions\n\n" +
				"- [ ] Verify all touched files and run targeted unit tests before continuing.\n" +
				"- [ ] Preserve backward compatibility and existing safety invariants.\n\n" +
				"---\n\n" + pkg.Markdown
		}, func(refined string) {
			cur := m.ensureState()
			cur.HandoffRefining = false
			m.sidebarRev.Bump()
			if strings.TrimSpace(refined) == "" {
				m.handoffRev.Bump()
				return
			}
			cur.HandoffDraftKind = DraftKindHandoff
			m.setHandoffEditorText("handoff_refined.md", refined)
			m.toast(i18n.T("t_chat_handoff_refine_done_title"), i18n.T("t_chat_handoff_refine_done_demo"), "success")
		})
		return
	}

	if !m.isGatewayRunning() {
		m.toast(i18n.T("t_chat_handoff_gw_offline_title"), i18n.T("t_chat_handoff_gw_offline_desc"), "warning")
		return
	}

	type handoffRefineResult struct {
		refined string
		err     error
	}
	gwBase := m.chatGatewayBaseURL()
	gwToken := m.chatGatewayAuthToken()
	mod := firstNonEmpty(pkg.Model, m.defaultGatewayRefineModel())
	st.HandoffRefining = true
	m.sidebarRev.Bump()
	m.handoffRev.Bump()

	uistore.RunLatest(&st.HandoffRefineRunner, context.Background(), m.updateUI, func(ctx context.Context) handoffRefineResult {
		rctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		refined, err := chatarena.RefineHandoffWithGateway(rctx, gwBase, gwToken, mod, pkg)
		return handoffRefineResult{refined: refined, err: err}
	}, func(res handoffRefineResult) {
		cur := m.ensureState()
		cur.HandoffRefining = false
		m.sidebarRev.Bump()
		if res.err != nil {
			m.handoffRev.Bump()
			m.toast(i18n.T("t_chat_handoff_refine_failed"), res.err.Error(), "error")
			return
		}
		cur.HandoffDraftKind = DraftKindHandoff
		m.setHandoffEditorText("handoff_refined.md", res.refined)
		m.toast(i18n.T("t_chat_handoff_refine_done_title"), mod, "success")
	})
}

func (m *Module) defaultGatewayRefineModel() string {
	for _, up := range m.cfg().Gateway.Upstreams {
		if up.Enabled {
			if mod := strings.TrimSpace(up.DefaultModel); mod != "" {
				return mod
			}
			if len(up.Models) > 0 && strings.TrimSpace(up.Models[0]) != "" {
				return strings.TrimSpace(up.Models[0])
			}
		}
	}
	return "gpt-4o-mini"
}

func (m *Module) environments() []envscan.Environment {
	if m.host == nil {
		return nil
	}
	return m.host.Environments()
}

func (m *Module) primaryTargetEnv() envscan.Environment {
	envs := m.environments()
	for _, env := range envs {
		if env.IsPrimary {
			return env
		}
	}
	if len(envs) > 0 {
		return envs[0]
	}
	return envscan.Environment{ID: "windows", Kind: envscan.KindWindows}
}

func (m *Module) envForSessionMeta(meta model.SessionMeta) envscan.Environment {
	for _, env := range m.environments() {
		if env.ID == meta.EnvID {
			return env
		}
	}
	if isWSLEnvID(meta.EnvID) {
		return envscan.Environment{ID: meta.EnvID, Label: meta.EnvLabel, Kind: envscan.KindWSL}
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(meta.EnvID)), "ssh:") {
		return envscan.Environment{ID: meta.EnvID, Label: meta.EnvLabel, Kind: envscan.KindSSH}
	}
	return envscan.Environment{ID: meta.EnvID, Label: meta.EnvLabel, Kind: envscan.KindWindows}
}

func (m *Module) launchHandoffInAgentTerminal(agentID string) {
	st := m.ensureState()
	content := strings.TrimSpace(m.currentHandoffEditorText())
	if content == "" {
		m.toast(i18n.T("t_chat_handoff_empty_content_title"), i18n.T("t_chat_handoff_empty_content_desc"), "warning")
		return
	}
	agentID = firstNonEmpty(strings.TrimSpace(agentID), st.HandoffTargetAgent, "claude")
	st.HandoffTargetAgent = agentID

	var (
		workDir   string
		targetEnv envscan.Environment
		title     = "Handoff"
	)
	if st.HandoffDetail != nil {
		workDir = strings.TrimSpace(st.HandoffDetail.Meta.ProjectDir)
		targetEnv = m.envForSessionMeta(st.HandoffDetail.Meta)
		title = firstNonEmpty(st.HandoffDetail.Meta.Title, title)
	} else {
		targetEnv = m.primaryTargetEnv()
	}

	isPowerShell := targetEnv.Kind == envscan.KindWindows

	if m.isDemo() {
		prompt := "Continue from cross-agent handoff: " + uikit.TruncateText(title, 80)
		cmd := gitops.BuildAgentPromptCommandForShell(agentID, prompt, isPowerShell)
		if m.host != nil && m.host.Terminal() != nil {
			_ = m.host.Terminal().Open(host.TerminalLaunchRequest{
				Title:   shortAgentName(agentID) + " · " + uikit.TruncateText(title, 28),
				WorkDir: workDir,
				Command: cmd,
				Env:     targetEnv,
				AgentID: agentID,
			})
		}
		m.toast(i18n.T("t_chat_handoff_launched_title"), cmd, "success")
		return
	}

	if st.HandoffLaunching {
		return
	}
	st.HandoffLaunching = true
	m.handoffRev.Bump()
	dataDir := m.dataDir()
	go func() {
		handoffPath, werr := writeTempHandoffFile(workDir, dataDir, content)
		var prompt string
		if werr == nil && handoffPath != "" {
			prompt = fmt.Sprintf("Read the session handoff brief at %s and continue the task.", handoffPath)
		} else {
			prompt = "Continue the task from this handoff summary: " + uikit.TruncateText(strings.Join(strings.Fields(content), " "), 360)
		}
		cmd := gitops.BuildAgentPromptCommandForShell(agentID, prompt, isPowerShell)

		m.updateUI(func() {
			cur := m.ensureState()
			cur.HandoffLaunching = false
			m.handoffRev.Bump()
			if cmd == "" {
				m.toast(i18n.T("t_chat_handoff_launch_failed"), agentID, "error")
				return
			}
			var err error
			if m.host != nil && m.host.Terminal() != nil {
				err = m.host.Terminal().Open(host.TerminalLaunchRequest{
					Title:   shortAgentName(agentID) + " · " + uikit.TruncateText(title, 28),
					WorkDir: workDir,
					Command: cmd,
					Env:     targetEnv,
					AgentID: agentID,
				})
			} else {
				err = fmt.Errorf("terminal service is unavailable")
			}
			if err != nil {
				m.toast(i18n.T("t_chat_handoff_launch_failed"), i18n.FormatError(err), "error")
				return
			}
			m.toast(i18n.T("t_chat_handoff_launched_title"), firstNonEmpty(handoffPath, cmd), "success")
		})
	}()
}

func writeTempHandoffFile(workDir, dataDir, content string) (string, error) {
	ts := time.Now().Format("20060102_150405")
	name := "handoff_" + ts + ".md"
	var dir string
	if strings.TrimSpace(workDir) != "" {
		if st, err := os.Stat(workDir); err == nil && st.IsDir() {
			dir = filepath.Join(workDir, ".agent_tmp", "handoffs")
		}
	}
	if dir == "" {
		if strings.TrimSpace(dataDir) != "" {
			dir = filepath.Join(dataDir, "handoffs")
		} else {
			dir = appcfg.TempSubDir("agent_deck_handoffs")
		}
	}
	fullPath := filepath.Join(dir, name)
	if err := appcfg.AtomicWriteFile(fullPath, []byte(content+"\n"), 0o644); err != nil {
		return "", err
	}
	return fullPath, nil
}

func (m *Module) ruleFiles() []model.RuleFile {
	if rp, ok := host.UseService[host.RulesRuntimePort](m.host); ok && rp != nil {
		if files := rp.RuleFiles(); len(files) > 0 {
			return files
		}
	}
	if agPort, ok := m.agentPort(); ok && agPort != nil {
		return agPort.RuleFiles()
	}
	return nil
}

func (m *Module) resolveTargetRuleFileForHandoff() (model.RuleFile, bool) {
	st := m.ensureState()
	files := m.ruleFiles()
	if st.HandoffSaveRuleID != "" {
		for _, rf := range files {
			if rf.ID == st.HandoffSaveRuleID {
				return rf, true
			}
		}
	}
	wantAgent := normalizeHandoffAgentID(st.HandoffTargetAgent)
	for _, rf := range files {
		if strings.EqualFold(rf.AgentID, wantAgent) {
			return rf, true
		}
	}
	if len(files) > 0 {
		return files[0], true
	}
	return model.RuleFile{}, false
}

func (m *Module) saveHandoffDraftToRulesOrSkillsAsync() {
	st := m.ensureState()
	if st.HandoffSaving {
		return
	}
	content := strings.TrimSpace(m.currentHandoffEditorText())
	if content == "" {
		m.toast(i18n.T("t_chat_handoff_empty_content_title"), i18n.T("t_chat_handoff_empty_content_desc"), "warning")
		return
	}
	if st.HandoffDraftKind == DraftKindSkill {
		m.saveHandoffAsSkillAsync(content)
		return
	}
	m.saveHandoffAsRuleAsync(content)
}

func (m *Module) saveHandoffAsSkillAsync(content string) {
	st := m.ensureState()
	agentID := normalizeHandoffAgentID(firstNonEmpty(st.HandoffTargetAgent, "claude"))
	targetEnv := m.primaryTargetEnv()
	if st.HandoffDetail != nil {
		targetEnv = m.envForSessionMeta(st.HandoffDetail.Meta)
	}

	slug := extractSkillSlugFromFilename(st.HandoffFilename)
	if slug == "" {
		slug = "session_skill"
	}

	if m.isDemo() {
		m.toast(i18n.T("t_chat_handoff_saved_skill_title"), slug+"/SKILL.md", "success")
		return
	}

	rootDir := skillRootDirForAgent(agentID, targetEnv)
	if strings.TrimSpace(rootDir) == "" {
		m.toast(i18n.T("t_chat_handoff_save_failed"), i18n.T("t_chat_handoff_no_skill_dir"), "error")
		return
	}
	targetPath := filepath.Join(rootDir, slug, "SKILL.md")
	st.HandoffSaving = true
	m.handoffRev.Bump()
	snapDir := m.snapDir()
	dataDir := m.dataDir()
	maxSnaps := m.cfg().EffectiveMaxSnapshots()

	go func() {
		beforeRaw, _ := os.ReadFile(targetPath)
		snapMeta, _ := appcfg.CreateSnapshot(snapDir, agentID, targetPath, maxSnaps)
		werr := appcfg.AtomicWriteFile(targetPath, []byte(content+"\n"), 0o644)
		var savedRec *appcfg.ChangeRecord
		if werr == nil {
			diffText, add, del := appcfg.BuildCompactDiff(string(beforeRaw), content+"\n", 60)
			rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:     "skill",
				Action:       i18n.T("t_chat_handoff_changelog_skill"),
				ActionCode:   "handoff_skill_save",
				AgentID:      agentID,
				AgentName:    shortAgentName(agentID),
				EnvID:        targetEnv.ID,
				EnvLabel:     firstNonEmpty(targetEnv.Label, targetEnv.ID),
				TargetPath:   targetPath,
				SnapshotPath: snapMeta.SnapPath,
				Summary:      slug + "/SKILL.md",
				AddedLines:   add,
				RemovedLines: del,
				DiffPreview:  diffText,
				CanRollback:  snapMeta.SnapPath != "",
			})
			savedRec = &rec
		}
		m.updateUI(func() {
			cur := m.ensureState()
			cur.HandoffSaving = false
			m.handoffRev.Bump()
			if werr != nil {
				m.toast(i18n.T("t_chat_handoff_save_failed"), i18n.FormatError(werr), "error")
				return
			}
			if savedRec != nil && m.host != nil {
				m.host.RecordChange(*savedRec)
			}
			m.toast(i18n.T("t_chat_handoff_saved_skill_title"), targetPath, "success")
			if m.host != nil {
				m.host.RefreshAll()
			}
		})
	}()
}

func (m *Module) saveHandoffAsRuleAsync(content string) {
	st := m.ensureState()
	rf, ok := m.resolveTargetRuleFileForHandoff()
	if !ok {
		m.toast(i18n.T("t_chat_handoff_save_failed"), i18n.T("t_chat_handoff_no_rule_target"), "warning")
		return
	}

	if m.isDemo() {
		m.toast(i18n.T("t_chat_handoff_saved_rule_title"), rf.Title, "success")
		return
	}

	st.HandoffSaving = true
	m.handoffRev.Bump()
	snapDir := m.snapDir()
	dataDir := m.dataDir()
	maxSnaps := m.cfg().EffectiveMaxSnapshots()

	go func() {
		beforeRaw, rerr := os.ReadFile(rf.Path)
		beforeText := rf.Content
		if rerr == nil {
			beforeText = string(beforeRaw)
		}
		nextText := content + "\n"
		if trimmed := strings.TrimSpace(beforeText); trimmed != "" {
			nextText = trimmed + "\n\n" + content + "\n"
		}
		snapMeta, err := saveRuleFileWithSnapshot(rf.AgentID, rf.Path, nextText, snapDir, maxSnaps)
		var savedRec *appcfg.ChangeRecord
		if err == nil {
			diffText, add, del := appcfg.BuildCompactDiff(beforeText, nextText, 60)
			snapPath := firstNonEmpty(snapMeta.SnapPath, appcfg.LatestSnapshotPath(snapDir, rf.AgentID, rf.Path))
			rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:     "rule",
				Action:       i18n.T("t_chat_handoff_changelog_rule"),
				ActionCode:   "handoff_rule_append",
				AgentID:      rf.AgentID,
				AgentName:    rf.AgentName,
				EnvID:        rf.EnvID,
				EnvLabel:     rf.EnvLabel,
				TargetPath:   rf.Path,
				SnapshotPath: snapPath,
				Summary:      rf.Title,
				AddedLines:   add,
				RemovedLines: del,
				DiffPreview:  diffText,
				CanRollback:  snapPath != "",
			})
			savedRec = &rec
		}
		m.updateUI(func() {
			cur := m.ensureState()
			cur.HandoffSaving = false
			m.handoffRev.Bump()
			if err != nil {
				m.toast(i18n.T("t_chat_handoff_save_failed"), i18n.FormatError(err), "error")
				return
			}
			if savedRec != nil && m.host != nil {
				m.host.RecordChange(*savedRec)
			}
			m.toast(i18n.T("t_chat_handoff_saved_rule_title"), rf.Title, "success")
			if m.host != nil {
				m.host.RefreshAll()
			}
		})
	}()
}

func saveRuleFileWithSnapshot(agentID, path, content, snapDir string, maxSnaps int) (appcfg.SnapshotMeta, error) {
	targetPath := strings.TrimSpace(path)
	if targetPath == "" {
		return appcfg.SnapshotMeta{}, i18n.NewError("t_err_sync_rule_path_empty", "Rule file path cannot be empty", nil, nil)
	}
	targetPath = filepath.Clean(targetPath)
	normAgent := normalizeHandoffAgentID(agentID)
	if normAgent == "" {
		normAgent = "rules"
	}
	snapMeta, err := appcfg.CreateSnapshot(snapDir, normAgent, targetPath, maxSnaps)
	if err != nil {
		return appcfg.SnapshotMeta{}, i18n.NewError("t_err_sync_rule_snapshot_failed", "Failed to create rule file snapshot", nil, err)
	}
	if err := appcfg.AtomicWriteFile(targetPath, []byte(content), 0o644); err != nil {
		return snapMeta, i18n.NewError("t_err_sync_rule_write_failed", "Failed to atomically write rule file", nil, err)
	}
	return snapMeta, nil
}

// --- Session Annotations Persistence (Shared Host Store) ---

func (m *Module) annotStore() *host.SessionAnnotationStore {
	if m.host != nil {
		return host.SharedAnnotationStore(m.host)
	}
	if m.annotFallback == nil {
		m.annotFallback = host.NewSessionAnnotationStore(nil)
	}
	return m.annotFallback
}

// FlushAnnotations immediately flushes any debounced session annotations to disk.
func (m *Module) FlushAnnotations() error {
	return m.annotStore().Flush()
}

// EnsureSessionAnnotationsLoaded loads persisted session annotations asynchronously once.
func (m *Module) EnsureSessionAnnotationsLoaded() {
	m.annotStore().EnsureLoaded()
}

// SessionAnnotationFor returns the stored annotation for a session key.
func (m *Module) SessionAnnotationFor(key string) SessionAnnotation {
	return m.annotStore().Get(key)
}

// IsSessionPinned reports whether a session key is pinned.
func (m *Module) IsSessionPinned(key string) bool {
	return m.annotStore().IsPinned(key)
}

// PinnedSessionCount returns how many sessions currently have the pinned flag set.
func (m *Module) PinnedSessionCount() int {
	return m.annotStore().PinnedCount()
}

// TogglePinSession flips the pinned state for a session key and queues persistence.
func (m *Module) TogglePinSession(key string) {
	if strings.TrimSpace(key) == "" {
		return
	}
	pinned := m.annotStore().TogglePin(key)
	if pinned {
		m.toast(i18n.T("t_sessions_toast_pinned"), "", "success")
	} else {
		m.toast(i18n.T("t_sessions_toast_unpinned"), "", "info")
	}
}

// OpenSessionNoteEditor toggles the inline note/tag editor draft for a session key.
func (m *Module) OpenSessionNoteEditor(key string) {
	st := m.ensureState()
	if st.SessNoteEditingKey == key {
		st.SessNoteEditingKey = ""
		return
	}
	ann := m.SessionAnnotationFor(key)
	st.SessNoteEditingKey = key
	st.SessNoteDraft = ann.Note
	st.SessTagsDraft = strings.Join(ann.Tags, ", ")
}

// CommitSessionNoteEditor saves the active note/tags draft for a session key.
func (m *Module) CommitSessionNoteEditor(key string) {
	st := m.ensureState()
	m.annotStore().SetNote(key, st.SessNoteDraft, parseSessionTags(st.SessTagsDraft))
	st.SessNoteEditingKey = ""
	m.toast(i18n.T("t_sessions_toast_note_saved"), "", "success")
}

// --- Pure Formatting & Normalization Helpers ---

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func protocolForAgentID(agentID string) appcfg.Protocol {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "claude":
		return appcfg.ProtocolAnthropicMessages
	case "gemini", "antigravity":
		return appcfg.ProtocolGemini
	default:
		return appcfg.ProtocolOpenAIChat
	}
}

func defaultModelForProtocol(proto appcfg.Protocol) string {
	switch proto {
	case appcfg.ProtocolAnthropicMessages:
		return "claude-sonnet-4-5"
	case appcfg.ProtocolGemini:
		return "gemini-2.5-pro"
	case appcfg.ProtocolGrokResponses:
		return "grok-3"
	default:
		return "gpt-4o"
	}
}

func protocolLabel(proto appcfg.Protocol) string {
	switch proto {
	case appcfg.ProtocolAnthropicMessages:
		return "Claude Messages"
	case appcfg.ProtocolOpenAIResponses:
		return "OpenAI Responses"
	case appcfg.ProtocolOpenAIChat:
		return "OpenAI Chat"
	case appcfg.ProtocolGemini:
		return "Google Gemini"
	case appcfg.ProtocolGrokResponses:
		return "Grok Responses"
	default:
		return string(proto)
	}
}

func normalizeHandoffAgentID(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "agy":
		return "antigravity"
	case "grok":
		return "grokbuild"
	default:
		return strings.ToLower(strings.TrimSpace(id))
	}
}

func shortAgentName(id string) string {
	switch id {
	case "claude":
		return "Claude"
	case "claude_desktop":
		return "Claude Desk"
	case "codex":
		return "Codex"
	case "gemini":
		return "Gemini"
	case "grokbuild":
		return "Grok"
	case "opencode":
		return "OpenCode"
	case "cursor":
		return "Cursor"
	case "kiro":
		return "Kiro"
	case "antigravity":
		return "Antigravity"
	case "copilot":
		return "Copilot"
	case "vscode_copilot":
		return "VS Code"
	case "cline":
		return "Cline"
	case "roo":
		return "Roo Code"
	case "kilocode":
		return "Kilo Code"
	case "windsurf":
		return "Windsurf"
	case "zed":
		return "Zed"
	case "hermes":
		return "Hermes"
	case "omp":
		return "OMP"
	case "kimi":
		return "Kimi"
	case "openclaw":
		return "OpenClaw"
	case "goose":
		return "Goose"
	case "continue":
		return "Continue"
	case "workbuddy":
		return "WorkBuddy"
	case "codebuddy":
		return "CodeBuddy"
	case "zcode":
		return "ZCode"
	case "agents", "shared":
		return "SSOT"
	default:
		return id
	}
}

func skillRootDirForAgent(agentID string, env envscan.Environment) string {
	switch normalizeHandoffAgentID(agentID) {
	case "claude":
		return env.JoinHome(".claude", "skills")
	case "codex":
		return env.JoinHome(".codex", "skills")
	case "gemini":
		return env.JoinHome(".gemini", "skills")
	case "antigravity":
		return env.JoinHome(".gemini", "antigravity", "skills")
	case "kiro":
		return env.JoinHome(".kiro", "skills")
	case "grokbuild":
		return env.JoinHome(".grok", "skills")
	case "cursor":
		return env.JoinHome(".cursor", "skills-cursor")
	default:
		return env.JoinHome(".agents", "skills")
	}
}

func extractSkillSlugFromFilename(filename string) string {
	norm := strings.Trim(strings.ReplaceAll(strings.TrimSpace(filename), `\`, "/"), "/")
	parts := strings.Split(norm, "/")
	candidate := norm
	if len(parts) >= 2 {
		candidate = parts[len(parts)-2]
	} else if len(parts) == 1 {
		candidate = strings.TrimSuffix(parts[0], filepath.Ext(parts[0]))
	}
	var b strings.Builder
	prevUnder := false
	for _, r := range strings.ToLower(candidate) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevUnder = false
		} else if b.Len() > 0 && !prevUnder {
			b.WriteByte('_')
			prevUnder = true
		}
	}
	return strings.Trim(b.String(), "_")
}

func parseSessionTags(raw string) []string {
	repl := strings.NewReplacer(";", ",", "|", ",", "\n", ",")
	parts := strings.Split(repl.Replace(raw), ",")
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" {
			continue
		}
		key := strings.ToLower(t)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, uikit.TruncateText(t, 24))
		if len(out) >= 8 {
			break
		}
	}
	return out
}

func isWSLEnvID(envID string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(envID)), "wsl")
}

func shortSessionEnvBadge(envID, envLabel string) (label string, isWSL bool) {
	if isWSLEnvID(envID) {
		lbl := strings.TrimSpace(envLabel)
		lbl = strings.TrimSuffix(lbl, " (demo)")
		if lbl == "" {
			parts := strings.Split(envID, ":")
			if len(parts) >= 2 && parts[1] != "" {
				lbl = "WSL · " + parts[1]
			} else {
				lbl = "WSL"
			}
		}
		return lbl, true
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(envID)), "ssh:") {
		return firstNonEmpty(envLabel, "SSH"), true
	}
	lowerLbl := strings.ToLower(envLabel)
	if strings.Contains(lowerLbl, "11") {
		return "Win 11", false
	}
	if strings.Contains(lowerLbl, "10") {
		return "Win 10", false
	}
	return "Win", false
}
