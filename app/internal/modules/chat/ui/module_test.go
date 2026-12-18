package ui

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	chatarena "agent_deck/internal/modules/chat"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// --- Minimal Test Doubles implementing HostContext and Domain Ports ---

type fakeHost struct {
	uiMu           sync.Mutex
	mu             sync.Mutex
	cfg            appcfg.Config
	dataDir        string
	snapDir        string
	cfgPath        string
	demo           bool
	activeModule   host.ModuleID
	navCalls       []host.ModuleID
	toasts         []host.ToastSpec
	clipboard      []string
	changes        []appcfg.ChangeRecord
	refreshCount   int
	envs           []envscan.Environment
	overlays       *host.OverlayStack
	events         *uistore.EventBus
	services       *host.ServiceStore
	saveQueues     *host.SaveCoordinator
	termPort       host.TerminalPort
	editorPort     host.EditorPort
	saveConfigCnt  int
	showFocusCount int
}

func newFakeHost(t *testing.T, demo bool) *fakeHost {
	t.Helper()
	base := t.TempDir()
	return &fakeHost{
		cfg:          appcfg.DefaultConfig(),
		dataDir:      base,
		snapDir:      filepath.Join(base, "snapshots"),
		cfgPath:      filepath.Join(base, "config", "config.toml"),
		demo:         demo,
		activeModule: host.ModuleAgents,
		envs: []envscan.Environment{
			{ID: "windows", Label: "Windows 11", Kind: envscan.KindWindows, HomeDir: filepath.Join(base, "home"), IsPrimary: true},
		},
		overlays:   &host.OverlayStack{},
		events:     uistore.NewEventBus(),
		services:   host.NewServiceStore(),
		saveQueues: host.NewSaveCoordinator(),
	}
}

func (f *fakeHost) ActiveModule() host.ModuleID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.activeModule
}
func (f *fakeHost) Navigate(id host.ModuleID, _ any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.activeModule = id
	f.navCalls = append(f.navCalls, id)
}
func (f *fakeHost) SetSidebarMode(string)          {}
func (f *fakeHost) Confirm(host.ConfirmSpec)       {}
func (f *fakeHost) OpenFileLock(host.FileLockSpec) {}
func (f *fakeHost) Toast(spec host.ToastSpec) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.toasts = append(f.toasts, spec)
}
func (f *fakeHost) Notify(host.NotificationSpec)                        {}
func (f *fakeHost) TrackFeature(string, string, string, map[string]any) {}
func (f *fakeHost) UpdateUI(fn func()) {
	if fn == nil {
		return
	}
	f.uiMu.Lock()
	defer f.uiMu.Unlock()
	fn()
}
func (f *fakeHost) Config() appcfg.Config {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg
}
func (f *fakeHost) UpdateConfig(fn func(*appcfg.Config)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if fn != nil {
		fn(&f.cfg)
	}
}
func (f *fakeHost) SaveConfigAsync() {
	f.mu.Lock()
	f.saveConfigCnt++
	f.mu.Unlock()
}
func (f *fakeHost) Layout() appcfg.DataLayout    { return appcfg.DataLayout{} }
func (f *fakeHost) DataDir() string              { return f.dataDir }
func (f *fakeHost) SnapDir() string              { return f.snapDir }
func (f *fakeHost) ConfigPath() string           { return f.cfgPath }
func (f *fakeHost) Hub() *storage.Hub            { return nil }
func (f *fakeHost) Writable() bool               { return true }
func (f *fakeHost) IsDemo() bool                 { return f.demo }
func (f *fakeHost) IsDev() bool                  { return false }
func (f *fakeHost) DisableDesktop() bool         { return true }
func (f *fakeHost) IsRTL() bool                  { return false }
func (f *fakeHost) IsCJK() bool                  { return false }
func (f *fakeHost) EffectiveLocale() string      { return "en" }
func (f *fakeHost) StartedAt() time.Time         { return time.Now() }
func (f *fakeHost) Query() string                { return "" }
func (f *fakeHost) SetQuery(string)              {}
func (f *fakeHost) Window() *mygo.Window         { return nil }
func (f *fakeHost) Overlays() *host.OverlayStack { return f.overlays }
func (f *fakeHost) Events() *uistore.EventBus    { return f.events }
func (f *fakeHost) Services() *host.ServiceStore { return f.services }
func (f *fakeHost) SaveQueues() *host.SaveCoordinator {
	return f.saveQueues
}
func (f *fakeHost) Terminal() host.TerminalPort { return f.termPort }
func (f *fakeHost) Editor() host.EditorPort     { return f.editorPort }
func (f *fakeHost) CopyToClipboard(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clipboard = append(f.clipboard, text)
}
func (f *fakeHost) Environments() []envscan.Environment { return f.envs }
func (f *fakeHost) RefreshAll() {
	f.mu.Lock()
	f.refreshCount++
	f.mu.Unlock()
}
func (f *fakeHost) RecordChange(rec appcfg.ChangeRecord) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changes = append(f.changes, rec)
}
func (f *fakeHost) RefreshChangeLogs() {}
func (f *fakeHost) ShowAndFocus() {
	f.mu.Lock()
	f.showFocusCount++
	f.mu.Unlock()
}
func (f *fakeHost) RequestQuitForRelaunch() {}

type fakeSessionReader struct {
	details map[string]model.SessionDetail
	metas   []model.SessionMeta
}

func (r *fakeSessionReader) LoadAllSessions() ([]model.SessionMeta, error) {
	return r.metas, nil
}
func (r *fakeSessionReader) Search(model.SearchQuery) ([]model.SearchResult, error) {
	out := make([]model.SearchResult, 0, len(r.metas))
	for _, m := range r.metas {
		out = append(out, model.SearchResult{Meta: m})
	}
	return out, nil
}
func (r *fakeSessionReader) LoadDetail(meta model.SessionMeta) (*model.SessionDetail, error) {
	if d, ok := r.details[meta.Key]; ok {
		cp := d
		return &cp, nil
	}
	return &model.SessionDetail{Meta: meta}, nil
}

type fakeSessionPort struct {
	all     []model.SessionMeta
	current *model.SessionDetail
	reader  model.SessionReader
}

func (p *fakeSessionPort) AllSessions() []model.SessionMeta    { return p.all }
func (p *fakeSessionPort) CurrentDetail() *model.SessionDetail { return p.current }
func (p *fakeSessionPort) Reader() model.SessionReader         { return p.reader }
func (p *fakeSessionPort) ReloadSessions()                     {}
func (p *fakeSessionPort) OpenSession(string)                  {}

type fakeGatewayPort struct {
	running bool
	addr    string
}

func (p *fakeGatewayPort) Running() bool                     { return p.running }
func (p *fakeGatewayPort) Addr() string                      { return p.addr }
func (p *fakeGatewayPort) Start() error                      { p.running = true; return nil }
func (p *fakeGatewayPort) Stop() error                       { p.running = false; return nil }
func (p *fakeGatewayPort) Reload()                           {}
func (p *fakeGatewayPort) RecentLogs() []model.GatewayLogRow { return nil }
func (p *fakeGatewayPort) Stats() model.GatewayStatsSummary  { return model.GatewayStatsSummary{} }
func (p *fakeGatewayPort) HourlyBuckets(int) ([]storage.HourlyBucket, error) {
	return nil, nil
}

type fakeAgentPort struct {
	agents    []registry.DiscoveredAgent
	ruleFiles []model.RuleFile
	skills    []model.SkillEntry
}

func (p *fakeAgentPort) Agents() []registry.DiscoveredAgent                  { return p.agents }
func (p *fakeAgentPort) AgentVersions() map[string]registry.AgentVersionInfo { return nil }
func (p *fakeAgentPort) ConfigProfiles() []registry.ConfigProfile            { return nil }
func (p *fakeAgentPort) SavedAccounts() []registry.SavedOAuthAccount         { return nil }
func (p *fakeAgentPort) MCPServers() []appcfg.MCPServerConfig                { return nil }
func (p *fakeAgentPort) RuleFiles() []model.RuleFile                         { return p.ruleFiles }
func (p *fakeAgentPort) Skills() []model.SkillEntry                          { return p.skills }
func (p *fakeAgentPort) RefreshAgents()                                      {}
func (p *fakeAgentPort) RefreshProfiles()                                    {}
func (p *fakeAgentPort) RefreshAccounts()                                    {}
func (p *fakeAgentPort) OpenCustomConfigModal(int)                           {}

type fakeRulesRuntimePort struct {
	ruleFiles  []model.RuleFile
	skills     []model.SkillEntry
	mcpServers []appcfg.MCPServerConfig
	reloads    int
}

func (p *fakeRulesRuntimePort) RuleFiles() []model.RuleFile          { return p.ruleFiles }
func (p *fakeRulesRuntimePort) Skills() []model.SkillEntry           { return p.skills }
func (p *fakeRulesRuntimePort) MCPServers() []appcfg.MCPServerConfig { return p.mcpServers }
func (p *fakeRulesRuntimePort) ReloadAssets()                        { p.reloads++ }

func sampleSessionDetail(key, title string) model.SessionDetail {
	return model.SessionDetail{
		Meta: model.SessionMeta{
			Key:          key,
			AgentID:      "claude",
			AgentName:    "Claude Code",
			EnvID:        "windows",
			EnvLabel:     "Windows 11",
			SessionID:    "sess-" + key,
			Title:        title,
			Summary:      "Refactor module boundaries cleanly",
			ProjectDir:   `D:\workspace\sample`,
			Model:        "claude-sonnet-4-5",
			LastActiveAt: time.Now().UnixMilli(),
		},
		Messages: []model.SessionMessage{
			{
				Role:      "user",
				PlainText: "Please refactor internal/modules/chat/ui with strict boundaries.",
			},
			{
				Role:      "assistant",
				PlainText: "- Decided to isolate UI state in internal/modules/chat/ui/state.go\n- [ ] Verify unit tests pass",
			},
		},
	}
}

func TestChatFeatureContractAndLifecycle(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("en")

	h := newFakeHost(t, true)
	m := New()
	if m.ID() != host.ModuleChat {
		t.Fatalf("ID() = %q, want %q", m.ID(), host.ModuleChat)
	}
	meta := m.Meta()
	if meta.ID != host.ModuleChat || meta.Group != host.GroupAgents || meta.Hidden || meta.Icon == nil {
		t.Fatalf("unexpected Meta(): %+v", meta)
	}
	if err := m.Init(h); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	if _, ok := h.SaveQueues().Get("session_annotations"); !ok {
		t.Fatalf("expected shared 'session_annotations' save participant registered in SaveQueues")
	}
	if _, dup := h.SaveQueues().Get("chat_session_annotations"); dup {
		t.Fatalf("unexpected legacy 'chat_session_annotations' duplicate participant registered")
	}

	cmds := m.Commands()
	if len(cmds) < 2 {
		t.Fatalf("expected at least 2 commands, got %d", len(cmds))
	}
	cmds[1].Execute()
	if m.state.SubTab != SubTabHandoff || h.ActiveModule() != host.ModuleChat {
		t.Fatalf("open_handoff command did not switch subtab/module: tab=%d active=%q", m.state.SubTab, h.ActiveModule())
	}
	cmds[0].Execute()
	if m.state.SubTab != SubTabArena {
		t.Fatalf("open_arena command did not switch to arena tab")
	}

	// Verify Shutdown cancels in-flight arena streams cleanly.
	canceled := false
	ctx, cancel := context.WithCancel(context.Background())
	m.state.Running = true
	m.state.Cancel = func() {
		canceled = true
		cancel()
	}
	m.state.Columns[0].Running = true
	m.state.Columns[0].Status = "running"

	m.OnEnter()
	m.OnLeave()
	if blocker := m.BeforeQuit(false); blocker != nil {
		t.Fatalf("unexpected BeforeQuit blocker: %+v", blocker)
	}
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() error: %v", err)
	}
	if !canceled || ctx.Err() == nil || m.state.Running || m.state.Columns[0].Status != "canceled" {
		t.Fatalf("expected Shutdown to cancel in-flight arena stream, got canceled=%v running=%v status=%q",
			canceled, m.state.Running, m.state.Columns[0].Status)
	}
}

func TestChatHandoffLoadingAndRouteReceiver(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("en")

	h := newFakeHost(t, false)
	detailA := sampleSessionDetail("k-alpha", "Alpha Refactor")
	detailB := sampleSessionDetail("k-beta", "Beta Fix")
	reader := &fakeSessionReader{
		metas: []model.SessionMeta{detailA.Meta, detailB.Meta},
		details: map[string]model.SessionDetail{
			detailA.Meta.Key: detailA,
			detailB.Meta.Key: detailB,
		},
	}
	host.ProvideService[host.SessionRuntimePort](h, &fakeSessionPort{
		all:     reader.metas,
		current: &detailA,
		reader:  reader,
	})
	host.ProvideService[host.GatewayRuntimePort](h, &fakeGatewayPort{running: true, addr: "127.0.0.1:18789"})

	rulePath := filepath.Join(h.DataDir(), "CLAUDE.md")
	if err := os.WriteFile(rulePath, []byte("# Existing Rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	host.ProvideService[registry.AgentRuntimePort](h, &fakeAgentPort{
		ruleFiles: []model.RuleFile{
			{
				ID:        "rule-claude",
				AgentID:   "claude",
				AgentName: "Claude",
				EnvID:     "windows",
				EnvLabel:  "Windows 11",
				Title:     "CLAUDE.md",
				Path:      rulePath,
				Exists:    true,
				Content:   "# Existing Rules\n",
			},
		},
	})

	var launched []host.TerminalLaunchRequest
	var launchMu sync.Mutex
	h.termPort = host.TerminalPortFunc(func(req host.TerminalLaunchRequest) error {
		launchMu.Lock()
		launched = append(launched, req)
		launchMu.Unlock()
		return nil
	})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}

	// 1. OpenSessionInHandoff with rule draft kind
	m.OpenSessionInHandoff(detailA, DraftKindRule)
	if m.state.SubTab != SubTabHandoff || m.state.HandoffDraftKind != DraftKindRule {
		t.Fatalf("OpenSessionInHandoff state mismatch: tab=%d kind=%q", m.state.SubTab, m.state.HandoffDraftKind)
	}
	if h.ActiveModule() != host.ModuleChat {
		t.Fatalf("expected ActiveModule == ModuleChat, got %q", h.ActiveModule())
	}
	if !strings.Contains(m.currentHandoffEditorText(), "Alpha Refactor") {
		t.Fatalf("expected rule draft to mention session title, got %q", m.currentHandoffEditorText())
	}

	// 2. LoadSessionForHandoff async via SessionReader for detailB
	h.UpdateUI(func() {
		m.LoadSessionForHandoff(detailB.Meta)
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ready := false
		h.UpdateUI(func() {
			ready = !m.state.HandoffLoading && m.state.HandoffDetail != nil && m.state.HandoffDetail.Meta.Key == detailB.Meta.Key
		})
		if ready {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if m.state.HandoffDetail == nil || m.state.HandoffDetail.Meta.Key != detailB.Meta.Key {
		t.Fatalf("LoadSessionForHandoff did not load detailB asynchronously: %+v", m.state.HandoffDetail)
	}
	if !strings.Contains(m.currentHandoffEditorText(), "Beta Fix") {
		t.Fatalf("expected handoff markdown to include Beta Fix")
	}

	// 3. RouteReceiver supports map payload, typed payload, and string shortcuts
	m.OnNavigate(map[string]any{"detail": detailA, "kind": DraftKindSkill})
	if m.state.HandoffDraftKind != DraftKindSkill || !strings.HasSuffix(m.state.HandoffFilename, "/SKILL.md") {
		t.Fatalf("OnNavigate map payload mismatch: kind=%q filename=%q", m.state.HandoffDraftKind, m.state.HandoffFilename)
	}
	m.OnNavigate("arena")
	if m.state.SubTab != SubTabArena {
		t.Fatalf("OnNavigate('arena') failed")
	}
	m.OnNavigate(HandoffRoutePayload{Detail: &detailB, InitialKind: DraftKindHandoff})
	if m.state.SubTab != SubTabHandoff || m.state.HandoffSessionKey != detailB.Meta.Key {
		t.Fatalf("OnNavigate(HandoffRoutePayload) failed")
	}

	// 4. Launch handoff in agent terminal via HostContext.Terminal()
	m.launchHandoffInAgentTerminal("codex")
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		launchMu.Lock()
		n := len(launched)
		launchMu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	launchMu.Lock()
	gotLaunched := len(launched)
	launchMu.Unlock()
	if gotLaunched != 1 {
		t.Fatalf("expected 1 terminal launch request, got %d", gotLaunched)
	}

	// 5. Save distilled rule to disk atomically with snapshot and changelog
	h.UpdateUI(func() {
		m.generateHandoffRuleOrSkillNow(DraftKindRule)
		m.saveHandoffDraftToRulesOrSkillsAsync()
	})
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		saving := true
		h.UpdateUI(func() {
			saving = m.state.HandoffSaving
		})
		if !saving {
			raw, _ := os.ReadFile(rulePath)
			if strings.Contains(string(raw), "Rules Distilled:") {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	savedRule, err := os.ReadFile(rulePath)
	if err != nil || !strings.Contains(string(savedRule), "Rules Distilled:") || !strings.Contains(string(savedRule), "# Existing Rules") {
		t.Fatalf("expected appended rule content on disk, err=%v content=%q", err, string(savedRule))
	}
}

func TestChatSessionAnnotationsPersistenceAndCoordinatorFlush(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("en")

	h := newFakeHost(t, false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}

	m.TogglePinSession("sess-42")
	if !m.IsSessionPinned("sess-42") || m.PinnedSessionCount() != 1 {
		t.Fatalf("expected sess-42 pinned")
	}

	m.OpenSessionNoteEditor("sess-42")
	m.state.SessNoteDraft = "Key architecture milestone"
	m.state.SessTagsDraft = "refactor; gateway, Refactor | ui"
	m.CommitSessionNoteEditor("sess-42")

	// Flush via host SaveCoordinator (proves SerialSaveQueue registration works end-to-end).
	if err := h.SaveQueues().FlushAll(); err != nil {
		t.Fatalf("SaveQueues().FlushAll() failed: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(h.DataDir(), "config", "session_annotations.json"))
	if err != nil {
		t.Fatalf("expected session_annotations.json persisted: %v", err)
	}
	var persisted map[string]SessionAnnotation
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatalf("unmarshal persisted annotations: %v", err)
	}
	got := persisted["sess-42"]
	if !got.Pinned || got.Note != "Key architecture milestone" || len(got.Tags) != 3 {
		t.Fatalf("persisted annotation mismatch: %+v", got)
	}

	// Reload into a fresh Module instance sharing the same data directory.
	h2 := newFakeHost(t, false)
	h2.dataDir = h.DataDir()
	m2 := New()
	if err := m2.Init(h2); err != nil {
		t.Fatalf("Init m2: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if m2.IsSessionPinned("sess-42") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !m2.IsSessionPinned("sess-42") || m2.SessionAnnotationFor("sess-42").Note != "Key architecture milestone" {
		t.Fatalf("reloaded annotation mismatch: %+v", m2.SessionAnnotationFor("sess-42"))
	}
}

func TestChatSharedAnnotationStoreNoOverwrite(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("en")

	h := newFakeHost(t, false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	// Simulate sessions/ui pinning session A on the same HostContext via host.SharedAnnotationStore.
	shared := host.SharedAnnotationStore(h)
	shared.TogglePin("sess-A")
	shared.SetNote("sess-A", "pinned from sessions module", []string{"sessions"})

	// Now chat/ui pins session B and saves a note on the same HostContext.
	m.TogglePinSession("sess-B")
	m.OpenSessionNoteEditor("sess-B")
	m.state.SessNoteDraft = "pinned from chat module"
	m.state.SessTagsDraft = "chat, handoff"
	m.CommitSessionNoteEditor("sess-B")

	if !m.IsSessionPinned("sess-A") || !m.IsSessionPinned("sess-B") {
		t.Fatalf("expected both sess-A and sess-B pinned on shared store")
	}
	if m.PinnedSessionCount() != 2 {
		t.Fatalf("PinnedSessionCount() = %d, want 2", m.PinnedSessionCount())
	}

	if err := h.SaveQueues().FlushAll(); err != nil {
		t.Fatalf("SaveQueues().FlushAll() failed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(h.DataDir(), "config", "session_annotations.json"))
	if err != nil {
		t.Fatalf("read persisted session_annotations.json: %v", err)
	}
	var persisted map[string]SessionAnnotation
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatalf("unmarshal session_annotations.json: %v", err)
	}
	if !persisted["sess-A"].Pinned || persisted["sess-A"].Note != "pinned from sessions module" {
		t.Fatalf("sess-A missing or overwritten in session_annotations.json: %+v", persisted)
	}
	if !persisted["sess-B"].Pinned || persisted["sess-B"].Note != "pinned from chat module" {
		t.Fatalf("sess-B missing or overwritten in session_annotations.json: %+v", persisted)
	}
	if len(h.SaveQueues().Names()) != 1 || h.SaveQueues().Names()[0] != "session_annotations" {
		t.Fatalf("expected single 'session_annotations' participant, got %v", h.SaveQueues().Names())
	}
}

func TestChatDistillResolvesRulesRuntimePortAndSavesToDiscoveredRuleFile(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("en")

	h := newFakeHost(t, false)
	rulesPortPath := filepath.Join(h.DataDir(), "rules_port_CLAUDE.md")
	agentPortPath := filepath.Join(h.DataDir(), "agent_port_CLAUDE.md")
	if err := os.WriteFile(rulesPortPath, []byte("# Rules Port Base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agentPortPath, []byte("# Agent Port Fallback\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rp := &fakeRulesRuntimePort{
		ruleFiles: []model.RuleFile{
			{
				ID:        "rules-port-claude",
				AgentID:   "claude",
				AgentName: "Claude",
				EnvID:     "windows",
				EnvLabel:  "Windows 11",
				Title:     "CLAUDE.md",
				Path:      rulesPortPath,
				Exists:    true,
				Content:   "# Rules Port Base\n",
			},
		},
	}
	host.ProvideService[host.RulesRuntimePort](h, rp)
	host.ProvideService[registry.AgentRuntimePort](h, &fakeAgentPort{
		ruleFiles: []model.RuleFile{
			{
				ID:        "agent-port-claude",
				AgentID:   "claude",
				AgentName: "Claude",
				EnvID:     "windows",
				EnvLabel:  "Windows 11",
				Title:     "CLAUDE.md",
				Path:      agentPortPath,
				Exists:    true,
				Content:   "# Agent Port Fallback\n",
			},
		},
	})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	// 1. RulesRuntimePort takes precedence over AgentRuntimePort.
	gotFiles := m.ruleFiles()
	if len(gotFiles) != 1 || gotFiles[0].ID != "rules-port-claude" || gotFiles[0].Path != rulesPortPath {
		t.Fatalf("expected ruleFiles() to resolve RulesRuntimePort, got %+v", gotFiles)
	}

	detail := sampleSessionDetail("k-rules-port", "Distill Via RulesRuntimePort")
	h.UpdateUI(func() {
		m.OpenSessionInHandoff(detail, DraftKindRule)
		m.saveHandoffDraftToRulesOrSkillsAsync()
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		saving := true
		h.UpdateUI(func() {
			saving = m.state.HandoffSaving
		})
		if !saving {
			raw, _ := os.ReadFile(rulesPortPath)
			if strings.Contains(string(raw), "Rules Distilled:") {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	saved, err := os.ReadFile(rulesPortPath)
	if err != nil || !strings.Contains(string(saved), "# Rules Port Base") || !strings.Contains(string(saved), "Rules Distilled:") {
		t.Fatalf("expected distilled rule saved to RulesRuntimePort target, err=%v content=%q", err, string(saved))
	}
	untouched, err := os.ReadFile(agentPortPath)
	if err != nil || strings.Contains(string(untouched), "Rules Distilled:") {
		t.Fatalf("expected AgentRuntimePort fallback file untouched when RulesRuntimePort present, content=%q", string(untouched))
	}

	// 2. When RulesRuntimePort returns empty, fall back to AgentRuntimePort.RuleFiles().
	rp.ruleFiles = nil
	fallbackFiles := m.ruleFiles()
	if len(fallbackFiles) != 1 || fallbackFiles[0].ID != "agent-port-claude" || fallbackFiles[0].Path != agentPortPath {
		t.Fatalf("expected fallback to AgentRuntimePort.RuleFiles(), got %+v", fallbackFiles)
	}
}

func TestChatHeadlessRenderArenaAndHandoff(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("en")

	h := newFakeHost(t, true)
	detail := sampleSessionDetail("sess-render", "Headless Render Session")
	host.ProvideService[host.SessionRuntimePort](h, &fakeSessionPort{
		all:     []model.SessionMeta{detail.Meta},
		current: &detail,
	})
	host.ProvideService[registry.AgentRuntimePort](h, &fakeAgentPort{
		ruleFiles: []model.RuleFile{
			{ID: "rf-1", AgentID: "claude", EnvLabel: "Win 11", Title: "CLAUDE.md"},
		},
	})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}

	palettes := []uikit.Palette{
		uikit.SoftLightPalette(),
		uikit.ObsidianDarkPalette(),
	}

	for _, pal := range palettes {
		p := pal
		tester := ui.NewTester(func() {
			m.Render(p)
		}, 1360, 860)

		// 1. Arena idle + expanded system prompt + populated column responses (done, winner, error)
		m.state.SubTab = SubTabArena
		m.state.SystemPromptExpanded = true
		m.state.LastPrompt = "Compare streaming architectures"
		if len(m.state.Columns) >= 2 {
			m.state.Columns[0].Status = "done"
			m.state.Columns[0].Content = "### Response A\n\n- Works cleanly."
			m.state.Columns[0].TTFTMs = 180
			m.state.Columns[0].TotalMs = 950
			m.state.Columns[0].InputTokens = 200
			m.state.Columns[0].OutputTokens = 120
			m.state.Columns[0].EstCostUSD = 0.0024
			m.state.Columns[0].Winner = true

			m.state.Columns[1].Status = "error"
			m.state.Columns[1].Error = "upstream 502 bad gateway"
		}
		tester.Frame()

		// 2. Handoff tab empty state
		m.state.SubTab = SubTabHandoff
		m.state.HandoffEditor = nil
		tester.Frame()

		// 3. Handoff tab loaded with session + rule + skill drafts
		m.openSessionInHandoffState(detail, DraftKindHandoff)
		tester.Frame()
		m.generateHandoffRuleOrSkillNow(DraftKindRule)
		tester.Frame()
		m.generateHandoffRuleOrSkillNow(DraftKindSkill)
		tester.Frame()
	}
}

func TestChatLayerBoundaryAndNoHardcodedCJK(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	fset := token.NewFileSet()
	allowedPrefixes := []string{
		"agent_deck/internal/kit/",
		"agent_deck/internal/core/",
		"agent_deck/internal/drivers/",
		"agent_deck/internal/modules/chat",
		"github.com/egoist/mygo",
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		for _, imp := range file.Imports {
			pathVal, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(pathVal, "agent_deck/") {
				ok := false
				for _, pref := range allowedPrefixes {
					if pathVal == pref || strings.HasPrefix(pathVal, pref+"/") || (strings.HasSuffix(pref, "/") && strings.HasPrefix(pathVal, pref)) {
						ok = true
						break
					}
				}
				if !ok {
					t.Errorf("%s imports forbidden internal package %q", name, pathVal)
				}
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, uerr := strconv.Unquote(lit.Value)
			if uerr != nil {
				return true
			}
			for _, r := range val {
				if unicode.Is(unicode.Han, r) {
					t.Errorf("%s:%d hardcoded CJK literal %q", name, fset.Position(lit.Pos()).Line, val)
					break
				}
			}
			return true
		})
	}
}

type stubChatDispatchPort struct {
	pasted  []string
	ran     []string
	pasteOK bool
	runOK   bool
}

func (s *stubChatDispatchPort) DispatchTerminalCommandLine(string) error           { return nil }
func (s *stubChatDispatchPort) ValidateTerminalCommandLine(string) (string, error) { return "", nil }
func (s *stubChatDispatchPort) ToggleQuakeTerminal()                               {}
func (s *stubChatDispatchPort) PasteIntoActiveTerminal(text string) bool {
	s.pasted = append(s.pasted, text)
	return s.pasteOK
}
func (s *stubChatDispatchPort) RunInNewTerminal(command string) bool {
	s.ran = append(s.ran, command)
	return s.runOK
}
func (s *stubChatDispatchPort) ActiveTerminalCWD() string { return "" }

func TestChatMarkdownCodeTerminalActions(t *testing.T) {
	h := newFakeHost(t, true)
	var fallbackOpened []host.TerminalLaunchRequest
	h.termPort = host.TerminalPortFunc(func(req host.TerminalLaunchRequest) error {
		fallbackOpened = append(fallbackOpened, req)
		return nil
	})
	var pasteEvents []string
	uistore.Subscribe(h.Events(), func(ev host.TerminalPasteRequestEvent) {
		pasteEvents = append(pasteEvents, ev.Text)
	})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("init: %v", err)
	}

	if opts := m.markdownOptions(uikit.PaletteFor(true)); opts == nil || opts.CodeBlock == nil {
		t.Fatal("expected markdownOptions with custom CodeBlock renderer")
	}

	// Without dispatch port registered: paste publishes event without trailing newline; run opens TerminalPort.
	m.pasteMarkdownCodeToTerminal("git status\r\n")
	if len(pasteEvents) != 1 || pasteEvents[0] != "git status" {
		t.Fatalf("expected TerminalPasteRequestEvent fallback without newline, got %#v", pasteEvents)
	}
	m.runMarkdownCodeInTerminal("echo hi\n")
	if len(fallbackOpened) != 1 || fallbackOpened[0].Command != "echo hi" {
		t.Fatalf("expected TerminalPort fallback command 'echo hi', got %+v", fallbackOpened)
	}

	// With dispatch port registered: both paste and run go through dispatch port first.
	dp := &stubChatDispatchPort{pasteOK: true, runOK: true}
	host.ProvideService[host.TerminalCommandDispatchPort](h, dp)
	m.pasteMarkdownCodeToTerminal("go version\n")
	m.runMarkdownCodeInTerminal("go env\r\n")
	if len(dp.pasted) != 1 || dp.pasted[0] != "go version" {
		t.Fatalf("expected dispatch paste 'go version', got %#v", dp.pasted)
	}
	if len(dp.ran) != 1 || dp.ran[0] != "go env" {
		t.Fatalf("expected dispatch run 'go env', got %#v", dp.ran)
	}
}

func TestSplitCompletedMarkdownBlocks(t *testing.T) {
	if comp, tail := splitCompletedMarkdownBlocks(""); len(comp) != 0 || tail != "" {
		t.Fatalf("empty input: got comp=%v tail=%q", comp, tail)
	}

	if comp, tail := splitCompletedMarkdownBlocks("Hello streaming world"); len(comp) != 0 || tail != "Hello streaming world" {
		t.Fatalf("single block: got comp=%v tail=%q", comp, tail)
	}

	// Open backtick fence with blank line inside must NEVER be split mid-fence.
	openFence := "Intro paragraph\n\n```go\nfunc foo() {\n\n\treturn\n}"
	comp, tail := splitCompletedMarkdownBlocks(openFence)
	if len(comp) != 1 || comp[0] != "Intro paragraph" {
		t.Fatalf("open fence completed mismatch: %#v", comp)
	}
	if tail != "```go\nfunc foo() {\n\n\treturn\n}" {
		t.Fatalf("open fence tail mismatch: %q", tail)
	}

	// Closed tilde fence containing backticks and blank lines completes cleanly at blank line after close.
	closedTilde := "~~~~md\n```inner```\n\n~~~~\n\nTrailing tail"
	comp, tail = splitCompletedMarkdownBlocks(closedTilde)
	if len(comp) != 1 || comp[0] != "~~~~md\n```inner```\n\n~~~~" || tail != "Trailing tail" {
		t.Fatalf("closed tilde fence mismatch: comp=%#v tail=%q", comp, tail)
	}

	// Inline triple backtick code span on a single line must not open a fence.
	inlineTriple := "```inline```\n\nSecond paragraph"
	comp, tail = splitCompletedMarkdownBlocks(inlineTriple)
	if len(comp) != 1 || comp[0] != "```inline```" || tail != "Second paragraph" {
		t.Fatalf("inline triple backtick mismatch: comp=%#v tail=%q", comp, tail)
	}

	// Trailing blank line completes block with empty tail.
	comp, tail = splitCompletedMarkdownBlocks("First\r\n\r\n")
	if len(comp) != 1 || comp[0] != "First" || tail != "" {
		t.Fatalf("trailing CRLF blank mismatch: comp=%#v tail=%q", comp, tail)
	}
}

func TestArenaStreamCoalescerBatchingAndDone(t *testing.T) {
	c := newArenaStreamCoalescer([]chatarena.ArenaColumn{
		{ID: "col-1"},
		{ID: "col-2"},
	})
	if snaps := c.DrainDirty(); len(snaps) != 0 {
		t.Fatalf("expected empty drain initially, got %+v", snaps)
	}

	c.Append("col-1", "Hello ")
	c.Append("col-1", "world")
	c.Append("col-2", "Alpha")
	snaps := c.DrainDirty()
	if len(snaps) != 2 || snaps[0].colID != "col-1" || snaps[0].content != "Hello world" || snaps[1].content != "Alpha" {
		t.Fatalf("unexpected first drain: %+v", snaps)
	}
	if snaps2 := c.DrainDirty(); len(snaps2) != 0 {
		t.Fatalf("expected second drain empty when no new chunks arrived, got %+v", snaps2)
	}

	c.Append("col-1", "!")
	doneContent := c.MarkDone("col-1")
	if doneContent != "Hello world!" {
		t.Fatalf("MarkDone content = %q, want 'Hello world!'", doneContent)
	}
	c.Append("col-1", "ignored-after-done")
	if snaps3 := c.DrainDirty(); len(snaps3) != 0 {
		t.Fatalf("expected no dirty snapshot after MarkDone, got %+v", snaps3)
	}
}

func TestChatCachesMarkdownOptionsSourcesAndSessions(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("en")

	h := newFakeHost(t, false)
	gw := &fakeGatewayPort{running: false, addr: "127.0.0.1:18789"}
	host.ProvideService[host.GatewayRuntimePort](h, gw)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	// 1. markdownOptions caches by palette/locale.
	darkPal := uikit.ObsidianDarkPalette()
	lightPal := uikit.SoftLightPalette()
	opt1 := m.markdownOptions(darkPal)
	opt2 := m.markdownOptions(darkPal)
	if opt1 != opt2 {
		t.Fatal("expected cached *markdown.Options pointer on identical palette and locale")
	}
	opt3 := m.markdownOptions(lightPal)
	if opt3 == opt1 {
		t.Fatal("expected new *markdown.Options when palette dark mode changes")
	}
	i18n.SetActive("zh-CN")
	opt4 := m.markdownOptions(lightPal)
	if opt4 == opt3 {
		t.Fatal("expected new *markdown.Options when locale changes")
	}
	i18n.SetActive("en")

	// 2. collectArenaModelSources caches and invalidates on ConfigChangedEvent / GatewayStateChangedEvent.
	s1 := m.collectArenaModelSources()
	s2 := m.collectArenaModelSources()
	if len(s1) == 0 || &s1[0] != &s2[0] {
		t.Fatal("expected collectArenaModelSources to return cached slice between events")
	}
	h.UpdateConfig(func(cfg *appcfg.Config) {
		cfg.Gateway.Upstreams = append(cfg.Gateway.Upstreams, appcfg.GatewayUpstream{
			ID:           "up-1",
			Name:         "Custom Relay",
			Enabled:      true,
			Protocol:     appcfg.ProtocolOpenAIChat,
			BaseURL:      "https://relay.example.com/v1",
			DefaultModel: "gpt-5",
		})
	})
	uistore.Publish(h.Events(), host.ConfigChangedEvent{Reason: "test"})
	s3 := m.collectArenaModelSources()
	foundCustom := false
	for _, src := range s3 {
		if src.Label == "Custom Relay" {
			foundCustom = true
			break
		}
	}
	if !foundCustom {
		t.Fatalf("expected ConfigChangedEvent to invalidate sources cache, got %+v", s3)
	}

	// 3. filteredHandoffSessions memoizes by session list + query and invalidates on query / SessionsRefreshedEvent.
	dA := sampleSessionDetail("k-1", "Alpha Session")
	dB := sampleSessionDetail("k-2", "Beta Session")
	list := []model.SessionMeta{dA.Meta, dB.Meta}
	f1 := m.filteredHandoffSessions(list, "alpha")
	f2 := m.filteredHandoffSessions(list, "  ALPHA ")
	if len(f1) != 1 || f1[0].Key != "k-1" || &f1[0] != &f2[0] {
		t.Fatalf("expected memoized filteredHandoffSessions hit, got f1=%+v f2=%+v", f1, f2)
	}
	f3 := m.filteredHandoffSessions(list, "beta")
	if len(f3) != 1 || f3[0].Key != "k-2" {
		t.Fatalf("expected query change to recompute filtered sessions, got %+v", f3)
	}

	// 4. Streaming headless render with open fenced code block + transition to completed canonical view.
	m.state.SubTab = SubTabArena
	m.state.Columns[0].Running = true
	m.state.Columns[0].Status = "running"
	m.state.Columns[0].Content = "Heading\n\n```go\nfunc main() {\n\n}"
	tt := ui.NewTester(func() {
		m.Render(darkPal)
	}, 1280, 760)
	tt.Frame()
	m.state.Columns[0].Running = false
	m.state.Columns[0].Status = "done"
	m.state.Columns[0].Content = "Heading\n\n```go\nfunc main() {\n\n}\n```"
	tt.Frame()
}

func TestChatReactivityFineGrainedBudget(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("en")

	h := newFakeHost(t, true)
	detail := sampleSessionDetail("sess-budget", "Budget Check Session")
	host.ProvideService[host.SessionRuntimePort](h, &fakeSessionPort{
		all:     []model.SessionMeta{detail.Meta},
		current: &detail,
	})
	host.ProvideService[registry.AgentRuntimePort](h, &fakeAgentPort{
		ruleFiles: []model.RuleFile{
			{ID: "rf-budget", AgentID: "claude", EnvLabel: "Win 11", Title: "CLAUDE.md"},
		},
	})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	pal := uikit.ObsidianDarkPalette()
	m.state.SubTab = SubTabArena
	m.state.SystemPromptExpanded = true
	m.state.LastPrompt = "Verify retained-mode budget"
	if len(m.state.Columns) >= 2 {
		m.state.Columns[0].Running = true
		m.state.Columns[0].Status = "running"
		m.state.Columns[0].Content = "Streaming text"
		m.state.Columns[0].TTFTMs = 120
		m.state.Columns[0].TotalMs = 450
		m.state.Columns[0].InputTokens = 100
		m.state.Columns[0].OutputTokens = 40
		m.state.Columns[0].EstCostUSD = 0.0012
	}

	tt := ui.NewTester(func() {
		m.Render(pal)
	}, 1360, 860)
	tt.Frame()

	// 1. Unrelated global BumpUI must NOT rebuild any nodes in Arena tab.
	before := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	if delta := tt.Stats().Made - before.Made; delta != 0 {
		t.Fatalf("Arena tab unrelated BumpUI rebuilt %d nodes, want 0", delta)
	}

	// 2. Live metric value updates via msgRev must update text bindings with zero node creation.
	beforeMetrics := tt.Stats()
	m.state.Columns[0].TTFTMs = 135
	m.state.Columns[0].TotalMs = 620
	m.state.Columns[0].OutputTokens = 88
	m.state.Columns[0].EstCostUSD = 0.0025
	m.msgRev.Bump()
	tt.Frame()
	if delta := tt.Stats().Made - beforeMetrics.Made; delta != 0 {
		t.Fatalf("Arena live metrics bump rebuilt %d nodes, want 0", delta)
	}

	// 3. Switch to Handoff tab with loaded session; unrelated global BumpUI must NOT rebuild any nodes.
	m.openSessionInHandoffState(detail, DraftKindHandoff)
	tt.Frame()

	beforeHandoff := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	if delta := tt.Stats().Made - beforeHandoff.Made; delta != 0 {
		t.Fatalf("Handoff tab unrelated BumpUI rebuilt %d nodes, want 0", delta)
	}

	// 4. Reactive filename update via handoffRev must not rebuild nodes.
	beforeFilename := tt.Stats()
	m.state.HandoffFilename = "handoff_v2.md"
	m.handoffRev.Bump()
	tt.Frame()
	if delta := tt.Stats().Made - beforeFilename.Made; delta != 0 {
		t.Fatalf("Handoff filename update rebuilt %d nodes, want 0", delta)
	}
}

type queuedChatHost struct {
	*fakeHost
	pending chan func()
}

func (q *queuedChatHost) UpdateUI(fn func()) {
	if fn != nil {
		q.pending <- fn
	}
}

func drainChatHostUI(t *testing.T, q *queuedChatHost, cond func() bool) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for !cond() {
		select {
		case fn := <-q.pending:
			fn()
		case <-deadline:
			t.Fatal("timed out waiting for queued chat UI callback")
		}
	}
}

func drainAllPendingChatUI(q *queuedChatHost) {
	for {
		select {
		case fn := <-q.pending:
			fn()
		default:
			return
		}
	}
}

func TestArenaClearDropsInFlightStreamAndCompletionCallbacks(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("en")

	h := &queuedChatHost{fakeHost: newFakeHost(t, false), pending: make(chan func(), 64)}
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	startedCh := make(chan struct{})
	canceledCh := make(chan struct{})
	runnerDoneCh := make(chan struct{})

	m.runArenaFn = func(
		ctx context.Context,
		cols []chatarena.ArenaColumn,
		_ []chatarena.ArenaMessage,
		onDelta func(colID, chunk string),
		onDone func(resp chatarena.ArenaResponse),
	) []chatarena.ArenaResponse {
		defer close(runnerDoneCh)
		onDelta(cols[0].ID, "partial response before clear")
		onDelta(cols[1].ID, "second column partial")
		close(startedCh)

		<-ctx.Done()
		close(canceledCh)

		// 模拟取消后仍有迟到 chunk、带部分正文的完成回调与错误回调陆续抵达
		onDelta(cols[0].ID, " + late chunk after clear")
		onDone(chatarena.ArenaResponse{
			ColumnID: cols[0].ID,
			Content:  "partial response before clear + late chunk after clear",
			Canceled: true,
			Error:    context.Canceled.Error(),
			Done:     true,
		})
		onDone(chatarena.ArenaResponse{
			ColumnID: cols[1].ID,
			Content:  "second column partial",
			Error:    "upstream stream aborted",
			Done:     true,
		})
		return nil
	}

	m.state.PromptDraft = "Compare architectures"
	m.startArenaComparison()
	oldSeq := m.state.RunSeq
	if oldSeq == 0 || !m.state.Running {
		t.Fatalf("expected active arena run, seq=%d running=%v", oldSeq, m.state.Running)
	}

	<-startedCh
	// 先放行一次常规流式刷帧，确认已有部分内容进入对话区
	drainChatHostUI(t, h, func() bool {
		return m.state.Columns[0].Content != ""
	})

	// 生成进行中点击「清空对话」
	m.clearArenaConversation()
	if m.state.RunSeq <= oldSeq {
		t.Fatalf("clearArenaConversation must increment RunSeq: old=%d cur=%d", oldSeq, m.state.RunSeq)
	}
	if m.state.Running || len(m.state.History) != 0 || m.state.LastPrompt != "" || m.state.PromptDraft != "" {
		t.Fatalf("clearArenaConversation left stale conversation state: running=%v history=%d lastPrompt=%q", m.state.Running, len(m.state.History), m.state.LastPrompt)
	}

	select {
	case <-canceledCh:
	case <-time.After(2 * time.Second):
		t.Fatal("clearArenaConversation did not cancel in-flight context")
	}
	select {
	case <-runnerDoneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight runner did not exit after clear")
	}

	// 额外直接注入旧 seq 的流式/完成/演示回调，然后排空全部 UI 队列
	m.applyArenaStreamFlush(oldSeq, []colStreamSnapshot{{colID: m.state.Columns[0].ID, content: "stale flush"}})
	m.applyDemoArenaChunk(oldSeq, m.state.Columns[0].ID, "stale demo chunk", 12)
	m.finishDemoArenaCol(oldSeq, m.state.Columns[0].ID, "stale demo finish", 12, 34, 10, 5, true)
	time.Sleep(40 * time.Millisecond)
	drainAllPendingChatUI(h)

	if m.state.Running || len(m.state.History) != 0 || m.state.LastPrompt != "" {
		t.Fatalf("stale callbacks polluted cleared arena header/history: running=%v history=%d lastPrompt=%q", m.state.Running, len(m.state.History), m.state.LastPrompt)
	}
	for i, col := range m.state.Columns {
		if col.Running || col.Status != "idle" || col.Content != "" || col.Error != "" {
			t.Fatalf("stale callback wrote back to cleared column[%d]: status=%q content=%q err=%q running=%v", i, col.Status, col.Content, col.Error, col.Running)
		}
	}
}

func TestArenaStopPreservesGeneratedContent(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("en")

	h := &queuedChatHost{fakeHost: newFakeHost(t, false), pending: make(chan func(), 64)}
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	startedCh := make(chan struct{})
	runnerDoneCh := make(chan struct{})

	m.runArenaFn = func(
		ctx context.Context,
		cols []chatarena.ArenaColumn,
		_ []chatarena.ArenaMessage,
		onDelta func(colID, chunk string),
		onDone func(resp chatarena.ArenaResponse),
	) []chatarena.ArenaResponse {
		defer close(runnerDoneCh)
		onDelta(cols[0].ID, "kept text col0")
		onDelta(cols[1].ID, "kept text col1")
		close(startedCh)
		<-ctx.Done()

		// 模拟第 0 列取消回调返回空 Content（绝不可清空已有正文），第 1 列返回完整截断正文
		onDone(chatarena.ArenaResponse{
			ColumnID: cols[0].ID,
			Content:  "",
			Canceled: true,
			Error:    context.Canceled.Error(),
			Done:     true,
		})
		onDone(chatarena.ArenaResponse{
			ColumnID: cols[1].ID,
			Content:  "kept text col1 + final token",
			Canceled: true,
			Error:    context.Canceled.Error(),
			Done:     true,
		})
		return nil
	}

	m.state.PromptDraft = "Draft response then stop"
	m.startArenaComparison()
	seqBeforeStop := m.state.RunSeq
	<-startedCh
	drainChatHostUI(t, h, func() bool {
		return m.state.Columns[0].Content == "kept text col0" && m.state.Columns[1].Content == "kept text col1"
	})

	// 点击「停止生成」：取消上下文并保留已生成正文
	m.stopArenaComparison()
	if m.state.RunSeq != seqBeforeStop {
		t.Fatalf("stopArenaComparison should not discard same-run completion metrics: before=%d after=%d", seqBeforeStop, m.state.RunSeq)
	}
	if m.state.Running {
		t.Fatal("expected Running=false immediately after stopArenaComparison")
	}
	if m.state.Columns[0].Content != "kept text col0" || m.state.Columns[0].Status != "canceled" {
		t.Fatalf("stop did not preserve col0 generated text: content=%q status=%q", m.state.Columns[0].Content, m.state.Columns[0].Status)
	}

	select {
	case <-runnerDoneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("runner did not stop after stopArenaComparison")
	}
	time.Sleep(40 * time.Millisecond)
	drainAllPendingChatUI(h)

	if m.state.Columns[0].Content != "kept text col0" || m.state.Columns[0].Status != "canceled" {
		t.Fatalf("col0 content lost after cancel completion: content=%q status=%q", m.state.Columns[0].Content, m.state.Columns[0].Status)
	}
	if m.state.Columns[1].Content != "kept text col1 + final token" || m.state.Columns[1].Status != "canceled" {
		t.Fatalf("col1 content mismatch after cancel completion: content=%q status=%q", m.state.Columns[1].Content, m.state.Columns[1].Status)
	}
	if m.state.LastPrompt != "Draft response then stop" || len(m.state.History) == 0 {
		t.Fatalf("stop should preserve conversation prompt/history, got prompt=%q history=%d", m.state.LastPrompt, len(m.state.History))
	}
}
