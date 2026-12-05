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
func (f *fakeHost) Notify(host.NotificationSpec)              {}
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
func (f *fakeHost) Layout() appcfg.DataLayout     { return appcfg.DataLayout{} }
func (f *fakeHost) DataDir() string               { return f.dataDir }
func (f *fakeHost) SnapDir() string               { return f.snapDir }
func (f *fakeHost) ConfigPath() string            { return f.cfgPath }
func (f *fakeHost) Hub() *storage.Hub             { return nil }
func (f *fakeHost) Writable() bool                { return true }
func (f *fakeHost) IsDemo() bool                  { return f.demo }
func (f *fakeHost) IsDev() bool                   { return false }
func (f *fakeHost) DisableDesktop() bool          { return true }
func (f *fakeHost) IsRTL() bool                   { return false }
func (f *fakeHost) IsCJK() bool                   { return false }
func (f *fakeHost) EffectiveLocale() string       { return "en" }
func (f *fakeHost) StartedAt() time.Time          { return time.Now() }
func (f *fakeHost) Query() string                 { return "" }
func (f *fakeHost) SetQuery(string)               {}
func (f *fakeHost) Window() *mygo.Window          { return nil }
func (f *fakeHost) Overlays() *host.OverlayStack  { return f.overlays }
func (f *fakeHost) Events() *uistore.EventBus     { return f.events }
func (f *fakeHost) Services() *host.ServiceStore  { return f.services }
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

func (p *fakeGatewayPort) Running() bool                        { return p.running }
func (p *fakeGatewayPort) Addr() string                         { return p.addr }
func (p *fakeGatewayPort) Start() error                         { p.running = true; return nil }
func (p *fakeGatewayPort) Stop() error                          { p.running = false; return nil }
func (p *fakeGatewayPort) Reload()                              {}
func (p *fakeGatewayPort) RecentLogs() []model.GatewayLogRow    { return nil }
func (p *fakeGatewayPort) Stats() model.GatewayStatsSummary     { return model.GatewayStatsSummary{} }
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
	cmds[1].Execute(nil)
	if m.state.SubTab != SubTabHandoff || h.ActiveModule() != host.ModuleChat {
		t.Fatalf("open_handoff command did not switch subtab/module: tab=%d active=%q", m.state.SubTab, h.ActiveModule())
	}
	cmds[0].Execute(nil)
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
		tester := ui.NewTester(func(c *ui.Context) {
			m.Render(c, p)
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
