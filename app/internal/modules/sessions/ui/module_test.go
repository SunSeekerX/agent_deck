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

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/sessions"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubSessionsHost struct {
	uiMu         sync.Mutex
	cfg          appcfg.Config
	dataDir      string
	activeMod    host.ModuleID
	navTarget    host.ModuleID
	navPayload   any
	query        string
	demo         bool
	dev          bool
	envs         []envscan.Environment
	overlays     *host.OverlayStack
	events       *uistore.EventBus
	services     *host.ServiceStore
	saveCoord    *host.SaveCoordinator
	toasts       []host.ToastSpec
	confirms     []host.ConfirmSpec
	copiedTexts  []string
	termRequests []host.TerminalLaunchRequest
}

func newStubSessionsHost(demo bool) *stubSessionsHost {
	return &stubSessionsHost{
		cfg:       appcfg.DefaultConfig(),
		activeMod: host.ModuleSessions,
		demo:      demo,
		envs: []envscan.Environment{
			{ID: "windows", Kind: envscan.KindWindows, Label: "Windows 11 (24H2)", OSFamily: "windows11", HomeDir: `C:\Users\demo`},
			{ID: "wsl:ubuntu-24.04:demo", Kind: envscan.KindWSL, Distro: "Ubuntu-24.04", Label: "WSL · Ubuntu 24.04", OSFamily: "ubuntu", HomeDir: "/home/demo"},
			{ID: "wsl:debian:demo", Kind: envscan.KindWSL, Distro: "Debian", Label: "WSL · Debian 12", OSFamily: "debian", HomeDir: "/home/demo"},
		},
		overlays:  &host.OverlayStack{},
		events:    uistore.NewEventBus(),
		services:  host.NewServiceStore(),
		saveCoord: host.NewSaveCoordinator(),
	}
}

var _ host.HostContext = (*stubSessionsHost)(nil)

func (h *stubSessionsHost) ActiveModule() host.ModuleID { return h.activeMod }
func (h *stubSessionsHost) Navigate(id host.ModuleID, payload any) {
	h.activeMod = id
	h.navTarget = id
	h.navPayload = payload
}
func (h *stubSessionsHost) SetSidebarMode(_ string)                       {}
func (h *stubSessionsHost) Confirm(spec host.ConfirmSpec)                 { h.confirms = append(h.confirms, spec) }
func (h *stubSessionsHost) OpenFileLock(_ host.FileLockSpec)              {}
func (h *stubSessionsHost) Toast(spec host.ToastSpec)                     { h.toasts = append(h.toasts, spec) }
func (h *stubSessionsHost) Notify(_ host.NotificationSpec)                {}
func (h *stubSessionsHost) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *stubSessionsHost) UpdateUI(fn func()) {
	if fn == nil {
		return
	}
	h.uiMu.Lock()
	defer h.uiMu.Unlock()
	fn()
}
func (h *stubSessionsHost) Config() appcfg.Config { return h.cfg }
func (h *stubSessionsHost) UpdateConfig(fn func(*appcfg.Config)) {
	if fn != nil {
		fn(&h.cfg)
	}
}
func (h *stubSessionsHost) SaveConfigAsync()                  {}
func (h *stubSessionsHost) Layout() appcfg.DataLayout         { return appcfg.DataLayout{Root: h.dataDir} }
func (h *stubSessionsHost) DataDir() string                   { return h.dataDir }
func (h *stubSessionsHost) SnapDir() string                   { return "" }
func (h *stubSessionsHost) ConfigPath() string                { return "" }
func (h *stubSessionsHost) Hub() *storage.Hub                 { return nil }
func (h *stubSessionsHost) Writable() bool                    { return true }
func (h *stubSessionsHost) IsDemo() bool                      { return h.demo }
func (h *stubSessionsHost) IsDev() bool                       { return h.dev }
func (h *stubSessionsHost) DisableDesktop() bool              { return true }
func (h *stubSessionsHost) IsRTL() bool                       { return false }
func (h *stubSessionsHost) IsCJK() bool                       { return false }
func (h *stubSessionsHost) EffectiveLocale() string           { return "en" }
func (h *stubSessionsHost) StartedAt() time.Time              { return time.Now() }
func (h *stubSessionsHost) Query() string                     { return h.query }
func (h *stubSessionsHost) SetQuery(q string)                 { h.query = q }
func (h *stubSessionsHost) Window() *mygo.Window              { return nil }
func (h *stubSessionsHost) Overlays() *host.OverlayStack      { return h.overlays }
func (h *stubSessionsHost) Events() *uistore.EventBus         { return h.events }
func (h *stubSessionsHost) Services() *host.ServiceStore      { return h.services }
func (h *stubSessionsHost) SaveQueues() *host.SaveCoordinator { return h.saveCoord }
func (h *stubSessionsHost) Terminal() host.TerminalPort {
	return host.TerminalPortFunc(func(req host.TerminalLaunchRequest) error {
		h.termRequests = append(h.termRequests, req)
		return nil
	})
}
func (h *stubSessionsHost) Editor() host.EditorPort             { return nil }
func (h *stubSessionsHost) CopyToClipboard(text string)         { h.copiedTexts = append(h.copiedTexts, text) }
func (h *stubSessionsHost) Environments() []envscan.Environment { return h.envs }
func (h *stubSessionsHost) RefreshAll()                         {}
func (h *stubSessionsHost) RecordChange(_ appcfg.ChangeRecord)  {}
func (h *stubSessionsHost) RefreshChangeLogs()                  {}
func (h *stubSessionsHost) ShowAndFocus()                       {}
func (h *stubSessionsHost) RequestQuitForRelaunch()             {}

func TestSessionsFeaturePortAndEvents(t *testing.T) {
	h := newStubSessionsHost(true)
	var refreshedEvents []host.SessionsRefreshedEvent
	unsub := uistore.Subscribe(h.Events(), func(ev host.SessionsRefreshedEvent) {
		refreshedEvents = append(refreshedEvents, ev)
	})
	defer unsub()

	m := New()
	if m.ID() != host.ModuleSessions {
		t.Fatalf("ID() = %q, want %q", m.ID(), host.ModuleSessions)
	}
	meta := m.Meta()
	if meta.ID != host.ModuleSessions || meta.Group != host.GroupAgents || meta.Icon == nil || meta.ShortcutKey != ui.Key2 {
		t.Fatalf("unexpected Meta: %+v", meta)
	}
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	if len(refreshedEvents) == 0 || refreshedEvents[0].Count != 5 {
		t.Fatalf("expected SessionsRefreshedEvent(count=5), got %+v", refreshedEvents)
	}
	if got := meta.Badge(); got != "5" {
		t.Fatalf("Badge() = %q, want 5", got)
	}

	port, ok := host.UseService[host.SessionRuntimePort](h)
	if !ok || port == nil {
		t.Fatal("expected SessionRuntimePort registered on HostContext")
	}
	if len(port.AllSessions()) != 5 {
		t.Fatalf("AllSessions() len = %d, want 5", len(port.AllSessions()))
	}
	if port.CurrentDetail() == nil || port.CurrentDetail().Meta.Key != "windows:claude:demo-s1" {
		t.Fatalf("unexpected initial CurrentDetail: %+v", port.CurrentDetail())
	}

	// Reader contract
	reader := port.Reader()
	loaded, err := reader.LoadAllSessions()
	if err != nil || len(loaded) != 5 {
		t.Fatalf("Reader.LoadAllSessions() = (%d, %v)", len(loaded), err)
	}
	sr, err := reader.Search(model.SearchQuery{AgentID: "codex", EnvPrefix: "wsl:"})
	if err != nil || len(sr) != 1 || sr[0].Meta.Key != "wsl:debian:demo:codex:demo-s5" {
		t.Fatalf("Reader.Search mismatch: (%+v, %v)", sr, err)
	}
	det, err := reader.LoadDetail(loaded[1])
	if err != nil || det == nil || det.Meta.Key != loaded[1].Key {
		t.Fatalf("Reader.LoadDetail mismatch: (%+v, %v)", det, err)
	}

	// OpenSession + Handoff navigation
	port.OpenSession("windows:codex:demo-s2")
	if port.CurrentDetail() == nil || port.CurrentDetail().Meta.Key != "windows:codex:demo-s2" {
		t.Fatalf("OpenSession did not select demo-s2: %+v", port.CurrentDetail())
	}
	m.HandoffToChat(m.sessionDetail)
	if h.navTarget != host.ModuleChat {
		t.Fatalf("expected Navigate to ModuleChat, got %q", h.navTarget)
	}
	if handed, ok := h.navPayload.(*model.SessionDetail); !ok || handed == nil || handed.Meta.Key != "windows:codex:demo-s2" {
		t.Fatalf("unexpected handoff payload: %#v", h.navPayload)
	}

	// Commands & RouteReceiver
	if cmds := m.Commands(); len(cmds) < 3 {
		t.Fatalf("expected >=3 commands, got %d", len(cmds))
	}
	m.OnNavigate(RoutePayload{EnvFilter: "wsl", AgentFilter: "claude"})
	if got := len(m.FilteredSessions()); got != 1 {
		t.Fatalf("after RoutePayload filter, FilteredSessions len = %d, want 1", got)
	}

	m.RefreshDemoLocalizedData()
	m.OnEnter()
	m.OnLeave()
	if blk := m.BeforeQuit(false); blk != nil {
		t.Fatalf("expected nil QuitBlocker, got %+v", blk)
	}
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}

func TestSessionsFiltersAnnotationsAndBodyIndexControls(t *testing.T) {
	tmp := t.TempDir()
	h := newStubSessionsHost(false)
	h.dataDir = tmp

	st, err := sessions.OpenStore(":memory:")
	if err != nil {
		t.Fatalf("OpenStore(:memory:) failed: %v", err)
	}

	// Create a tiny real JSONL Claude session file so body indexing processes a real item.
	srcPath := filepath.Join(tmp, "sample_sess.jsonl")
	rawJSONL := `{"type":"user","uuid":"u1","timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":"Hello body indexer"}}` + "\n" +
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-01T10:00:05Z","message":{"role":"assistant","content":[{"type":"text","text":"Indexed response content"}]}}` + "\n"
	if err := os.WriteFile(srcPath, []byte(rawJSONL), 0o644); err != nil {
		t.Fatalf("write jsonl: %v", err)
	}
	fi, _ := os.Stat(srcPath)

	meta := sessions.SessionMeta{
		Key:          "windows:claude:idx-1",
		AgentID:      "claude",
		AgentName:    "Claude Code",
		EnvID:        "windows",
		EnvLabel:     "Windows 11",
		SessionID:    "idx-1",
		Title:        "Body Index Sample",
		ProjectDir:   tmp,
		LastActiveAt: time.Now().UnixMilli(),
		SourcePath:   srcPath,
		SourceSize:   fi.Size(),
		SourceMtime:  fi.ModTime().UnixMilli(),
		Format:       "jsonl",
	}
	if err := st.UpsertSessions([]sessions.SessionMeta{meta}); err != nil {
		t.Fatalf("UpsertSessions failed: %v", err)
	}

	m := New()
	m.bodyIndexItemDelay = 1 * time.Millisecond
	m.bodyIndexBatchPause = 1 * time.Millisecond
	m.SetStore(st)
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	if stats := m.BodyIndexStats(); stats.Total != 1 || stats.Pending != 1 {
		t.Fatalf("initial BodyIndexStats = %+v, want Total=1 Pending=1", stats)
	}

	// Pin + note persistence
	m.TogglePinSession(meta.Key)
	if !m.isSessionPinned(meta.Key) || m.pinnedSessionCount() != 1 {
		t.Fatal("expected session pinned")
	}
	m.openSessionNoteEditor(meta.Key)
	m.noteDraft = "Important investigation"
	m.tagsDraft = "perf, indexing, perf"
	m.commitSessionNoteEditor(meta.Key)
	ann := m.sessionAnnotationFor(meta.Key)
	if ann.Note != "Important investigation" || len(ann.Tags) != 2 {
		t.Fatalf("unexpected saved annotation: %+v", ann)
	}

	// Full body indexing pass + completion
	m.StartFullBodyIndexingAsync()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if !m.IsBodyIndexingRunning() && m.BodyIndexStats().Pending == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if stats := m.BodyIndexStats(); stats.Indexed != 1 || stats.Pending != 0 {
		t.Fatalf("after full body index, stats = %+v, want Indexed=1 Pending=0", stats)
	}

	// PauseBodyIndexing on idle is safe no-op
	m.PauseBodyIndexing()

	// Shutdown flushes annotation file & closes store cleanly
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if m.Store() != nil {
		t.Fatal("expected store cleared after Shutdown")
	}
	if _, err := os.Stat(filepath.Join(tmp, "config", "session_annotations.json")); err != nil {
		t.Fatalf("expected persisted session_annotations.json: %v", err)
	}
}

type stubRemoteDiscoveryProvider struct {
	mu   sync.RWMutex
	snap registry.RemoteDiscoverySnapshot
}

func (p *stubRemoteDiscoveryProvider) RemoteSnapshot() registry.RemoteDiscoverySnapshot {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return registry.RemoteDiscoverySnapshot{
		Envs:     append([]envscan.Environment(nil), p.snap.Envs...),
		Sessions: append([]model.SessionMeta(nil), p.snap.Sessions...),
	}
}

func (p *stubRemoteDiscoveryProvider) SetSnapshot(snap registry.RemoteDiscoverySnapshot) {
	p.mu.Lock()
	p.snap = snap
	p.mu.Unlock()
}

func TestSessionsSharedAnnotationStoreNoOverwrite(t *testing.T) {
	tmp := t.TempDir()
	h := newStubSessionsHost(false)
	h.dataDir = tmp

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	// Verify single shared save participant registered and no duplicate sessions-only participant.
	if _, ok := h.SaveQueues().Get("session_annotations"); !ok {
		t.Fatal("expected shared 'session_annotations' save participant registered")
	}
	if _, dup := h.SaveQueues().Get("sessions_annotations"); dup {
		t.Fatal("unexpected legacy 'sessions_annotations' duplicate participant registered")
	}

	// Pin session A through sessions/ui, and pin session B through the shared HostContext store (as chat/ui does).
	m.TogglePinSession("sess-A")
	peerStore := host.SharedAnnotationStore(h)
	peerStore.TogglePin("sess-B")
	peerStore.SetNote("sess-B", "peer note from chat", []string{"handoff", "shared"})

	if !m.isSessionPinned("sess-A") || !m.isSessionPinned("sess-B") {
		t.Fatalf("expected both sess-A and sess-B pinned via shared store")
	}
	if m.pinnedSessionCount() != 2 {
		t.Fatalf("pinnedSessionCount() = %d, want 2", m.pinnedSessionCount())
	}
	if got := m.sessionAnnotationFor("sess-B"); got.Note != "peer note from chat" || len(got.Tags) != 2 {
		t.Fatalf("unexpected sess-B annotation seen from sessions/ui: %+v", got)
	}

	if err := m.FlushAnnotations(); err != nil {
		t.Fatalf("FlushAnnotations failed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(tmp, "config", "session_annotations.json"))
	if err != nil {
		t.Fatalf("read persisted session_annotations.json: %v", err)
	}
	var persisted map[string]SessionAnnotation
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatalf("unmarshal session_annotations.json: %v", err)
	}
	if !persisted["sess-A"].Pinned {
		t.Fatalf("expected sess-A persisted pinned, got %+v", persisted)
	}
	if !persisted["sess-B"].Pinned || persisted["sess-B"].Note != "peer note from chat" {
		t.Fatalf("expected sess-B persisted intact alongside sess-A, got %+v", persisted)
	}
}

func TestSessionsRefreshRequestedEventAndRemoteHostSync(t *testing.T) {
	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	projDir := filepath.Join(homeDir, ".claude", "projects", "demo-proj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir claude projects: %v", err)
	}
	localFile := filepath.Join(projDir, "local-sess-1.jsonl")
	rawJSONL := `{"type":"user","uuid":"u1","sessionId":"local-sess-1","cwd":"D:/workspace/demo","timestamp":"2026-12-04T10:00:00Z","message":{"role":"user","content":"Fix startup session discovery"}}` + "\n" +
		`{"type":"assistant","uuid":"a1","sessionId":"local-sess-1","timestamp":"2026-12-04T10:00:05Z","message":{"role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"Subscribed to RefreshRequestedEvent."}]}}` + "\n"
	if err := os.WriteFile(localFile, []byte(rawJSONL), 0o644); err != nil {
		t.Fatalf("write local session file: %v", err)
	}

	localEnv := envscan.Environment{
		ID:        "windows",
		Kind:      envscan.KindWindows,
		Label:     "Windows 11",
		HomeDir:   homeDir,
		Available: true,
	}
	sshEnv1 := envscan.Environment{
		ID:      "ssh:prod-1",
		Kind:    envscan.KindSSH,
		Label:   "SSH prod-1",
		SSHHost: "prod-1",
	}
	sshEnv2 := envscan.Environment{
		ID:      "ssh:prod-2",
		Kind:    envscan.KindSSH,
		Label:   "SSH prod-2",
		SSHHost: "prod-2",
	}

	nowMs := time.Now().UnixMilli()
	remoteS1 := model.SessionMeta{
		Key:          "ssh:prod-1:claude:remote-1",
		AgentID:      "claude",
		AgentName:    "Claude Code",
		EnvID:        sshEnv1.ID,
		EnvLabel:     sshEnv1.Label,
		SessionID:    "remote-1",
		Title:        "Remote Initial Title",
		LastActiveAt: nowMs - 1000,
	}

	h := newStubSessionsHost(false)
	h.dataDir = tmp
	h.envs = []envscan.Environment{localEnv}

	provider := &stubRemoteDiscoveryProvider{}
	provider.SetSnapshot(registry.RemoteDiscoverySnapshot{
		Envs:     []envscan.Environment{sshEnv1},
		Sessions: []model.SessionMeta{remoteS1},
	})
	host.ProvideService[registry.RemoteDiscoveryProvider](h, provider)

	st, err := sessions.OpenStore(":memory:")
	if err != nil {
		t.Fatalf("OpenStore(:memory:) failed: %v", err)
	}

	refreshedCh := make(chan host.SessionsRefreshedEvent, 16)
	unsub := uistore.Subscribe(h.Events(), func(ev host.SessionsRefreshedEvent) {
		refreshedCh <- ev
	})
	defer unsub()

	m := New()
	m.SetStore(st)
	var initErr error
	h.UpdateUI(func() {
		initErr = m.Init(h)
	})
	if initErr != nil {
		t.Fatalf("Init failed: %v", initErr)
	}

	// 1. Trigger RefreshRequestedEvent and verify real local discovery + RemoteDiscoveryProvider merge.
	uistore.Publish(h.Events(), host.RefreshRequestedEvent{
		At:           time.Now(),
		Environments: []envscan.Environment{localEnv},
		Initial:      true,
	})

	select {
	case ev := <-refreshedCh:
		if ev.Count != 2 {
			t.Fatalf("RefreshRequestedEvent produced count=%d, want 2 (1 local + 1 remote)", ev.Count)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for SessionsRefreshedEvent after RefreshRequestedEvent")
	}

	var all []model.SessionMeta
	h.UpdateUI(func() {
		all = m.AllSessions()
	})
	if len(all) != 2 {
		t.Fatalf("AllSessions() len = %d, want 2; got %+v", len(all), all)
	}
	foundLocal, foundRemote := false, false
	for _, s := range all {
		if s.SessionID == "local-sess-1" && s.EnvID == "windows" {
			foundLocal = true
		}
		if s.Key == remoteS1.Key && s.EnvID == sshEnv1.ID {
			foundRemote = true
		}
	}
	if !foundLocal || !foundRemote {
		t.Fatalf("expected both local and remote sessions, foundLocal=%v foundRemote=%v all=%+v", foundLocal, foundRemote, all)
	}
	if stored, serr := st.LoadAllSessions(); serr != nil || len(stored) != 1 || stored[0].SessionID != "local-sess-1" {
		t.Fatalf("expected local session synced into store, got (%+v, %v)", stored, serr)
	}

	// 2. Publish RemoteHostSyncEvent replacing ssh:prod-1 entries (deduped by Key, updating title + adding remote-2).
	remoteS1Updated := remoteS1
	remoteS1Updated.Title = "Remote Updated Title"
	remoteS2 := model.SessionMeta{
		Key:          "ssh:prod-1:codex:remote-2",
		AgentID:      "codex",
		AgentName:    "Codex CLI",
		EnvID:        sshEnv1.ID,
		EnvLabel:     sshEnv1.Label,
		SessionID:    "remote-2",
		Title:        "Remote Second Session",
		LastActiveAt: nowMs,
	}
	uistore.Publish(h.Events(), host.RemoteHostSyncEvent{
		Env:      sshEnv1,
		Sessions: []model.SessionMeta{remoteS1Updated, remoteS2},
	})
	select {
	case ev := <-refreshedCh:
		if ev.Count != 3 {
			t.Fatalf("RemoteHostSyncEvent produced count=%d, want 3", ev.Count)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SessionsRefreshedEvent after RemoteHostSyncEvent")
	}

	// Verify SSH filter sees both updated sessions and title updated cleanly.
	var sshFiltered []sessions.SessionMeta
	h.UpdateUI(func() {
		m.SetFilters("ssh", "all", "")
		sshFiltered = m.FilteredSessions()
	})
	if len(sshFiltered) != 2 {
		t.Fatalf("SSH filtered len = %d, want 2", len(sshFiltered))
	}
	titleByKey := map[string]string{}
	for _, s := range sshFiltered {
		titleByKey[s.Key] = s.Title
	}
	if titleByKey[remoteS1.Key] != "Remote Updated Title" || titleByKey[remoteS2.Key] != "Remote Second Session" {
		t.Fatalf("unexpected SSH sessions after RemoteHostSyncEvent: %+v", titleByKey)
	}

	// 3. Second remote host sync keeps ssh:prod-1 intact and adds ssh:prod-2.
	remoteS3 := model.SessionMeta{
		Key:          "ssh:prod-2:gemini:remote-3",
		AgentID:      "gemini",
		AgentName:    "Gemini CLI",
		EnvID:        sshEnv2.ID,
		EnvLabel:     sshEnv2.Label,
		SessionID:    "remote-3",
		Title:        "Second Host Session",
		LastActiveAt: nowMs + 500,
	}
	uistore.Publish(h.Events(), host.RemoteHostSyncEvent{
		Env:      sshEnv2,
		Sessions: []model.SessionMeta{remoteS3},
	})
	select {
	case ev := <-refreshedCh:
		if ev.Count != 4 {
			t.Fatalf("second RemoteHostSyncEvent count=%d, want 4", ev.Count)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for second RemoteHostSyncEvent")
	}

	// 4. Replacing ssh:prod-1 with only remote-2 removes remote-1 while keeping local + ssh:prod-2.
	uistore.Publish(h.Events(), host.RemoteHostSyncEvent{
		Env:      sshEnv1,
		Sessions: []model.SessionMeta{remoteS2},
	})
	select {
	case ev := <-refreshedCh:
		if ev.Count != 3 {
			t.Fatalf("replacement RemoteHostSyncEvent count=%d, want 3", ev.Count)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for replacement RemoteHostSyncEvent")
	}

	// 5. Shutdown cleanly unsubscribes all event listeners.
	var shutErr error
	h.UpdateUI(func() {
		shutErr = m.Shutdown(context.Background())
	})
	if shutErr != nil {
		t.Fatalf("Shutdown failed: %v", shutErr)
	}
	uistore.Publish(h.Events(), host.RemoteHostSyncEvent{
		Env:      sshEnv1,
		Sessions: []model.SessionMeta{remoteS1},
	})
	uistore.Publish(h.Events(), host.RefreshRequestedEvent{
		At:           time.Now(),
		Environments: []envscan.Environment{localEnv},
	})
	select {
	case ev := <-refreshedCh:
		t.Fatalf("expected no SessionsRefreshedEvent after Shutdown, got %+v", ev)
	case <-time.After(120 * time.Millisecond):
	}
}

func TestHeadlessRenderSessionsLightDarkAndStates(t *testing.T) {
	h := newStubSessionsHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// Expand thinking/tool blocks, outline, and open inline note editor
	m.outlineExpanded = true
	m.expandedBlocks["windows:claude:demo-s1-1-0"] = true
	m.expandedBlocks["windows:claude:demo-s1-1-1"] = true
	m.TogglePinSession("windows:claude:demo-s1")
	m.openSessionNoteEditor("windows:claude:demo-s1")
	m.detailSearch = "gateway"

	for _, dark := range []bool{false, true} {
		p := uikit.PaletteFor(dark)
		tt := ui.NewTester(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				m.Render(p)
			})
		}, 1280, 800)
		tt.Frame()
	}

	// Also render non-demo body-index progress bar and empty state
	hEmpty := newStubSessionsHost(false)
	mEmpty := New()
	_ = mEmpty.Init(hEmpty)
	mEmpty.bodyIndexStats = sessions.BodyIndexProgress{Total: 12, Indexed: 4, Pending: 8, Sampled: 1}
	p := uikit.PaletteFor(false)
	ttEmpty := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			mEmpty.Render(p)
		})
	}, 1280, 800)
	ttEmpty.Frame()
	_ = mEmpty.Shutdown(context.Background())
}

func TestSessionsUIBoundaryAndNoHardcodedCJK(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		for _, imp := range file.Imports {
			pathVal, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(pathVal, "agent_deck/internal/workbench") ||
				strings.HasPrefix(pathVal, "agent_deck/internal/shell") {
				t.Errorf("%s imports forbidden package %q", name, pathVal)
			}
			if strings.HasPrefix(pathVal, "agent_deck/internal/modules/") && pathVal != "agent_deck/internal/modules/sessions" {
				t.Errorf("%s imports sibling module %q", name, pathVal)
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

type stubSessionsDispatchPort struct {
	pasted  []string
	ran     []string
	pasteOK bool
	runOK   bool
}

func (s *stubSessionsDispatchPort) DispatchTerminalCommandLine(string) error { return nil }
func (s *stubSessionsDispatchPort) ValidateTerminalCommandLine(string) (string, error) {
	return "", nil
}
func (s *stubSessionsDispatchPort) ToggleQuakeTerminal() {}
func (s *stubSessionsDispatchPort) PasteIntoActiveTerminal(text string) bool {
	s.pasted = append(s.pasted, text)
	return s.pasteOK
}
func (s *stubSessionsDispatchPort) RunInNewTerminal(command string) bool {
	s.ran = append(s.ran, command)
	return s.runOK
}
func (s *stubSessionsDispatchPort) ActiveTerminalCWD() string { return "" }

func TestSessionsMarkdownCodeTerminalActions(t *testing.T) {
	h := newStubSessionsHost(true)
	var pasteEvents []string
	uistore.Subscribe(h.Events(), func(ev host.TerminalPasteRequestEvent) {
		pasteEvents = append(pasteEvents, ev.Text)
	})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("init: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	if opts := m.markdownOptions(uikit.PaletteFor(true)); opts == nil || opts.CodeBlock == nil {
		t.Fatal("expected markdownOptions with custom CodeBlock renderer")
	}

	m.pasteMarkdownCodeToTerminal("ls -la\n")
	if len(pasteEvents) != 1 || pasteEvents[0] != "ls -la" {
		t.Fatalf("expected fallback paste event 'ls -la', got %#v", pasteEvents)
	}
	m.runMarkdownCodeInTerminal("pwd\r\n")
	if len(h.termRequests) != 1 || h.termRequests[0].Command != "pwd" {
		t.Fatalf("expected fallback TerminalPort command 'pwd', got %+v", h.termRequests)
	}

	dp := &stubSessionsDispatchPort{pasteOK: true, runOK: true}
	host.ProvideService[host.TerminalCommandDispatchPort](h, dp)
	m.pasteMarkdownCodeToTerminal("git diff\r\n")
	m.runMarkdownCodeInTerminal("git log -1\n")
	if len(dp.pasted) != 1 || dp.pasted[0] != "git diff" {
		t.Fatalf("expected dispatch paste 'git diff', got %#v", dp.pasted)
	}
	if len(dp.ran) != 1 || dp.ran[0] != "git log -1" {
		t.Fatalf("expected dispatch run 'git log -1', got %#v", dp.ran)
	}
}
