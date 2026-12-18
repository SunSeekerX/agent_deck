package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/assistant"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type mockAgentRuntimePort struct {
	agents []registry.DiscoveredAgent
}

func (p *mockAgentRuntimePort) Agents() []registry.DiscoveredAgent              { return p.agents }
func (p *mockAgentRuntimePort) AgentVersions() map[string]registry.AgentVersionInfo { return nil }
func (p *mockAgentRuntimePort) ConfigProfiles() []registry.ConfigProfile         { return nil }
func (p *mockAgentRuntimePort) SavedAccounts() []registry.SavedOAuthAccount      { return nil }
func (p *mockAgentRuntimePort) MCPServers() []appcfg.MCPServerConfig             { return nil }
func (p *mockAgentRuntimePort) RuleFiles() []model.RuleFile                      { return nil }
func (p *mockAgentRuntimePort) Skills() []model.SkillEntry                       { return nil }
func (p *mockAgentRuntimePort) RefreshAgents()                                   {}
func (p *mockAgentRuntimePort) RefreshProfiles()                                 {}
func (p *mockAgentRuntimePort) RefreshAccounts()                                 {}
func (p *mockAgentRuntimePort) OpenCustomConfigModal(int)                        {}

func sampleLocalAgents() []registry.DiscoveredAgent {
	return []registry.DiscoveredAgent{
		{
			Key:       "windows:claude",
			Env:       envscan.Environment{Kind: envscan.KindWindows},
			Spec:      registry.AgentSpec{ID: "claude", Name: "Claude Code"},
			Installed: true,
			Visual: registry.VisualConfig{
				BaseURL: "https://nexus.example.com/api/v1",
				APIKey:  "sk-ant-sample-token",
				Model:   "claude-opus-5-5",
			},
			AuthInfo: registry.EndpointAuthInfo{
				Kind:              registry.AuthKindRelay,
				MethodCode:        "auth_token",
				EffectiveEndpoint: "https://nexus.example.com/api/v1",
				KeyPresent:        true,
			},
		},
		{
			Key:       "windows:codex",
			Env:       envscan.Environment{Kind: envscan.KindWindows},
			Spec:      registry.AgentSpec{ID: "codex", Name: "Codex CLI"},
			Installed: true,
			Visual: registry.VisualConfig{
				BaseURL: "http://127.0.0.1:8080/v1",
				APIKey:  "sk-codex-sample",
				Model:   "gpt-5.4",
				WireAPI: "responses",
			},
			AuthInfo: registry.EndpointAuthInfo{
				Kind:              registry.AuthKindRelay,
				MethodCode:        "api_key",
				EffectiveEndpoint: "http://127.0.0.1:8080/v1",
				KeyPresent:        true,
			},
		},
	}
}

func TestServiceTransparencyAndUnifiedServiceDrawerFlow(t *testing.T) {
	ui.TakeTurn(t)
	oldLocale := i18n.Active()
	defer i18n.SetActive(oldLocale)
	i18n.SetActive("zh-Hans")

	dir := t.TempDir()
	h := newTestHost(dir)
	host.RegisterService[registry.AgentRuntimePort](h.Services(), &mockAgentRuntimePort{
		agents: sampleLocalAgents(),
	})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	m.RegisterOverlays(h.Overlays())
	m.opened = true
	m.settingsReady = true
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.catalog()
	m.workers.Add(1)
	go m.openService(m.ctx, dir)
	m.startChats()
	defer func() {
		if err := m.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	}()

	p := uikit.SoftLightPalette()
	mount := ui.NewSignal(true)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		c.SetTheme(uikit.BuildUIThemeWithOptions(p, uikit.FontFamilyForLocale(appcfg.FontRounded, "zh-Hans"), p.FS(12)))
		ui.Show(mount.Get, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
				m.Render(p)
			})
			h.Overlays().RenderAll(p)
		})
	}, 1280, 780, ui.TesterOptions{Dark: false})
	defer func() { mount.Set(false); tt.Close() }()

	drain := func() {
		for draining := true; draining; {
			select {
			case f := <-h.updates:
				f()
			default:
				draining = false
			}
		}
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
	}

	drain()

	// 1. Empty state welcome view immediately exposes local agent reuse origin, provider+model, and target host.
	welcomeText := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{
		tr("model_group_local_agent"),
		"Claude Code · claude-opus-5-5",
		"nexus.example.com/api/v1",
	} {
		if !strings.Contains(welcomeText, want) {
			t.Fatalf("welcome screen missing service transparency cue %q; texts:\n%s", want, welcomeText)
		}
	}
	if len(m.localAgentSources) != 2 || len(m.discoveredLocalAgents) != 2 {
		t.Fatalf("expected 2 local agent sources, got active=%d discovered=%d", len(m.localAgentSources), len(m.discoveredLocalAgents))
	}

	// 2. Open the unified "Model & Service Sources" drawer by clicking the welcome service strip.
	if err := tt.Click(tr("service_drawer_title")); err != nil {
		t.Fatalf("click welcome service strip failed: %v (texts=%v)", err, tt.Texts())
	}
	drain()
	if !m.setupDrawerOpen {
		t.Fatalf("expected service drawer to open after clicking welcome service strip")
	}

	drawerText := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{
		tr("service_drawer_title"),
		tr("service_current_title"),
		"https://nexus.example.com/api/v1",
		"Anthropic Claude",
		tr("auth_bearer"),
		tr("service_local_reuse_note"),
		tr("service_reuse_local"),
		"Codex CLI · gpt-5.4",
		"127.0.0.1:8080/v1",
	} {
		if !strings.Contains(drawerText, want) {
			t.Fatalf("service drawer missing %q; texts:\n%s", want, drawerText)
		}
	}

	// 3. Switch to Codex CLI directly inside the unified drawer.
	if err := tt.Click("Codex CLI · gpt-5.4"); err != nil {
		t.Fatalf("click Codex CLI source row failed: %v", err)
	}
	drain()
	if cur := m.source(m.chatDraft.Engine); cur.Provider != "Codex CLI" || cur.ModelName != "gpt-5.4" {
		t.Fatalf("expected active engine switched to Codex CLI · gpt-5.4, got %+v", cur)
	}
	if m.settings.DefaultEngine != m.chatDraft.Engine {
		t.Fatalf("expected DefaultEngine updated to %q, got %q", m.chatDraft.Engine, m.settings.DefaultEngine)
	}

	// 4. Disable local agent auto-reuse -> isolates both local agents and shows empty notice + isolated count.
	m.setLocalAgentReuse(false)
	drain()
	if len(m.localAgentSources) != 0 {
		t.Fatalf("expected 0 active local agent sources when disabled, got %d", len(m.localAgentSources))
	}
	if len(m.discoveredLocalAgents) != 2 {
		t.Fatalf("expected discoveredLocalAgents snapshot retained (2), got %d", len(m.discoveredLocalAgents))
	}
	if m.chatDraft.Engine != "" {
		t.Fatalf("expected empty draft engine when no other sources remain, got %q", m.chatDraft.Engine)
	}
	isolatedHint := i18n.Tf("t_assistant_service_local_disabled_hint", i18n.Args{"count": 2})
	disabledText := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(disabledText, isolatedHint) || !strings.Contains(disabledText, tr("service_empty_notice")) {
		t.Fatalf("expected isolated hint %q and empty notice in drawer; texts:\n%s", isolatedHint, disabledText)
	}

	// 5. Configure a Custom Direct model while local reuse is off -> becomes active & Clear Custom button appears.
	m.setup = inference.Model{
		Upstream: ir.UpstreamSpec{
			Protocol: ir.ProtocolOpenAIChat,
			BaseURL:  "https://custom.example.org/v1",
			APIKey:   "sk-custom-test",
		},
		Name: "custom-model-1",
	}
	m.saveModel()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !m.custom.Valid() {
		drain()
		time.Sleep(10 * time.Millisecond)
	}
	drain()
	if !m.custom.Valid() || len(m.customSources) != 1 {
		t.Fatalf("expected saved custom model active, valid=%v count=%d", m.custom.Valid(), len(m.customSources))
	}
	if cur := m.source(m.chatDraft.Engine); cur.Origin != assistant.SourceOriginCustom || cur.Host() != "custom.example.org/v1" {
		t.Fatalf("expected custom source active, got %+v", cur)
	}

	// Re-open drawer and clear the custom model.
	m.openSetupDrawer()
	drain()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), tr("service_clear_custom")) {
		t.Fatalf("expected Clear Custom Model button when custom model is saved")
	}
	m.clearCustomModel()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && m.custom.Valid() {
		drain()
		time.Sleep(10 * time.Millisecond)
	}
	drain()
	if m.custom.Valid() || len(m.customSources) != 0 {
		t.Fatalf("expected custom model cleared, valid=%v count=%d", m.custom.Valid(), len(m.customSources))
	}
	if _, statErr := os.Stat(filepath.Join(dir, "assistant", "model.dat")); !os.IsNotExist(statErr) {
		t.Fatalf("expected model.dat deleted on disk, err=%v", statErr)
	}

	// 6. Re-enable local agent reuse -> local agents immediately restored.
	m.setLocalAgentReuse(true)
	drain()
	if len(m.localAgentSources) != 2 || m.source(m.chatDraft.Engine).ID == "" {
		t.Fatalf("expected local agent sources restored after re-enabling reuse")
	}

	// 7. Close drawer and verify a completed turn shows provider/model AND compact target host in transcript.
	m.closeSetupDrawer()
	drain()
	conv := assistant.Conversation{
		ID:          "srv-turn-thread",
		Title:       "Service Transparency Thread",
		Updated:     time.Now(),
		ModelLabel:  "Claude Code · claude-opus-5-5",
		ModelTarget: "https://nexus.example.com",
		Turns: []assistant.Turn{{
			Request: assistant.Request{Instruction: "Which service answered?", Engine: m.chatDraft.Engine},
			Reply: assistant.Receipt{
				ID:          "turn-srv-1",
				Started:     time.Now(),
				Finished:    time.Now(),
				Phase:       assistant.Done,
				Result:      "Answered via Claude Code.",
				ModelLabel:  "Claude Code · claude-opus-5-5",
				ModelTarget: "https://nexus.example.com",
			},
		}},
	}
	m.chatData.ByID = map[string]assistant.Conversation{conv.ID: conv}
	m.chatData.Threads = []assistant.Conversation{conv}
	m.threadID = conv.ID
	m.chatRev.Bump()
	drain()

	turnText := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(turnText, "Claude Code · claude-opus-5-5") || !strings.Contains(turnText, "nexus.example.com") {
		t.Fatalf("committed turn missing provider/model or host cue; texts:\n%s", turnText)
	}

	// Strict MyGo reactivity cleanliness check: zero untracked reactive reads!
	if u := tt.Untracked(); len(u) != 0 {
		t.Fatalf("expected 0 untracked reactive reads, got %d: %v", len(u), u)
	}
}

func TestModelPopoverShowsDistinctGroupsAndHostsInDarkEnglish(t *testing.T) {
	ui.TakeTurn(t)
	oldLocale := i18n.Active()
	defer i18n.SetActive(oldLocale)
	i18n.SetActive("en")

	dir := t.TempDir()
	h := newTestHost(dir)
	host.RegisterService[registry.AgentRuntimePort](h.Services(), &mockAgentRuntimePort{
		agents: sampleLocalAgents(),
	})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	m.RegisterOverlays(h.Overlays())
	m.opened = true
	m.settingsReady = true
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.custom = inference.Model{
		ID:    "local_setup",
		Label: "Custom Direct",
		Name:  "qwen3-32b",
		Upstream: ir.UpstreamSpec{
			Protocol: ir.ProtocolOpenAIChat,
			BaseURL:  "http://127.0.0.1:11434/v1",
		},
	}
	m.catalog()
	defer func() {
		if err := m.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	}()

	// Custom Direct must take precedence over auto-reused Local Agents when no explicit DefaultEngine is set.
	if cur := m.source(m.chatDraft.Engine); cur.Origin != assistant.SourceOriginCustom {
		t.Fatalf("expected Custom Direct prioritized over Local Agent Reuse, got %+v", cur)
	}

	p := uikit.ObsidianDarkPalette()
	mount := ui.NewSignal(true)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		c.SetTheme(uikit.BuildUIThemeWithOptions(p, uikit.FontFamilyForLocale(appcfg.FontRounded, "en"), p.FS(12)))
		ui.Show(mount.Get, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
				m.Render(p)
			})
			h.Overlays().RenderAll(p)
		})
	}, 1280, 780, ui.TesterOptions{Dark: true})
	defer func() { mount.Set(false); tt.Close() }()

	tt.Advance(200 * time.Millisecond)
	tt.Frame()

	// Open the model selector popover and verify both Custom Direct and Local Agent Reuse groups + host labels.
	if err := tt.Click(tr("model_select")); err != nil {
		t.Fatalf("click model selector failed: %v", err)
	}
	tt.Advance(180 * time.Millisecond)
	tt.Frame()

	menuText := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{
		tr("model_group_custom"),
		"Custom Direct · qwen3-32b (127.0.0.1:11434/v1)",
		tr("model_group_local_agent"),
		"Claude Code · claude-opus-5-5 (nexus.example.com/api/v1)",
		"Codex CLI · gpt-5.4 (127.0.0.1:8080/v1)",
		tr("service_manage"),
	} {
		if !strings.Contains(menuText, want) {
			t.Fatalf("model selector popover missing %q; texts:\n%s", want, menuText)
		}
	}
	if u := tt.Untracked(); len(u) != 0 {
		t.Fatalf("expected 0 untracked reactive reads in dark/en popover, got %d: %v", len(u), u)
	}
}

func TestStartRespectsDisabledLocalAgentReuseSetting(t *testing.T) {
	dir := t.TempDir()
	cfg := assistant.DefaultSettings()
	cfg.DisableLocalAgentReuse = true
	if err := assistant.SaveSettings(dir, cfg); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	h := newTestHost(dir)
	h.hub = &storage.Hub{}
	host.RegisterService[registry.AgentRuntimePort](h.Services(), &mockAgentRuntimePort{
		agents: sampleLocalAgents(),
	})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	m.opened = true
	m.start()
	defer func() {
		if err := m.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	}()

	deadline := time.Now().Add(5 * time.Second)
	loaded := false
	for time.Now().Before(deadline) {
		select {
		case fn := <-h.updates:
			fn()
			if m.settings.DisableLocalAgentReuse {
				loaded = true
			}
		case <-time.After(15 * time.Millisecond):
			if loaded {
				goto done
			}
		}
	}
done:
	if !loaded {
		t.Fatalf("timed out waiting for start() to apply saved settings")
	}
	if len(m.localAgentSources) != 0 {
		t.Fatalf("local agents must NOT be active on startup when disable_local_agent_reuse=true, got %d", len(m.localAgentSources))
	}
	if len(m.discoveredLocalAgents) != 2 {
		t.Fatalf("expected 2 discovered local agents tracked for status display, got %d", len(m.discoveredLocalAgents))
	}
	if m.chatDraft.Engine != "" {
		t.Fatalf("expected empty Engine when local reuse is disabled and no other sources exist, got %q", m.chatDraft.Engine)
	}
}

func TestStartupEventsBeforeSettingsLoadNeverExposeDisabledLocalAgents(t *testing.T) {
	dir := t.TempDir()
	cfg := assistant.DefaultSettings()
	cfg.DisableLocalAgentReuse = true
	if err := assistant.SaveSettings(dir, cfg); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	h := newTestHost(dir)
	h.hub = &storage.Hub{}
	host.RegisterService[registry.AgentRuntimePort](h.Services(), &mockAgentRuntimePort{
		agents: sampleLocalAgents(),
	})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	// Fire all startup discovery events BEFORE start() has finished loading settings.json.
	uistore.Publish(h.Events(), host.AgentsRefreshedEvent{})
	uistore.Publish(h.Events(), host.ConfigChangedEvent{})
	uistore.Publish(h.Events(), host.GatewayStateChangedEvent{})

	if len(m.localAgentSources) != 0 || len(m.sources) != 0 {
		t.Fatalf("local agents must fail closed before settings.json loads; local=%d total=%d",
			len(m.localAgentSources), len(m.sources))
	}
	if len(m.discoveredLocalAgents) != 2 {
		t.Fatalf("expected discovered snapshot cached (2), got %d", len(m.discoveredLocalAgents))
	}

	// Non-loopback LAN HTTP agent (e.g. http://192.168.123.62:8080/v1) is rejected by inference.Model.Valid().
	lanAgent := registry.DiscoveredAgent{
		Key:       "windows:lan_codex",
		Env:       envscan.Environment{Kind: envscan.KindWindows},
		Spec:      registry.AgentSpec{ID: "codex", Name: "Codex LAN"},
		Installed: true,
		Visual:    registry.VisualConfig{BaseURL: "http://192.168.123.62:8080/v1", APIKey: "sk-lan", Model: "qwen4", WireAPI: "responses"},
		AuthInfo:  registry.EndpointAuthInfo{Kind: registry.AuthKindRelay, MethodCode: "api_key", EffectiveEndpoint: "http://192.168.123.62:8080/v1", KeyPresent: true},
	}
	if _, ok := registry.AssistantModel(lanAgent); ok {
		t.Fatalf("expected non-loopback plain HTTP LAN endpoint rejected by AssistantModel")
	}
}

func TestManualSchedulePreviewAndSaveNeverSilentlySwitchService(t *testing.T) {
	ui.TakeTurn(t)
	oldLocale := i18n.Active()
	defer i18n.SetActive(oldLocale)
	i18n.SetActive("zh-Hans")

	dir := t.TempDir()
	h := newTestHost(dir)
	host.RegisterService[registry.AgentRuntimePort](h.Services(), &mockAgentRuntimePort{
		agents: sampleLocalAgents(),
	})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	m.RegisterOverlays(h.Overlays())
	m.opened = true
	m.settingsReady = true
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.custom = inference.Model{
		ID:    "local_setup",
		Label: tr("model_group_custom"),
		Name:  "custom-b",
		Upstream: ir.UpstreamSpec{
			Protocol: ir.ProtocolOpenAIChat,
			BaseURL:  "https://custom-b.example.com/v1",
			APIKey:   "sk-b",
		},
	}
	m.catalog()
	m.workers.Add(1)
	go m.openService(m.ctx, dir)
	defer func() {
		if err := m.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	}()

	// Wait until Service is ready.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && m.svc() == nil {
		select {
		case fn := <-h.updates:
			fn()
		case <-time.After(10 * time.Millisecond):
		}
	}
	if m.svc() == nil {
		t.Fatal("service did not start")
	}

	// Open historical thread bound to local agent A, then disable local agent reuse.
	localAID := m.localAgentSources[0].ID
	conv := assistant.Conversation{
		ID:      "hist-a",
		Title:   "History on Local A",
		Updated: time.Now(),
		Turns: []assistant.Turn{{
			Request: assistant.Request{Chat: true, Engine: localAID, Instruction: "hello"},
			Reply:   assistant.Receipt{ID: "turn-a", Phase: assistant.Done, Result: "hi", ModelLabel: m.localAgentSources[0].Label},
		}},
	}
	m.chatData.ByID = map[string]assistant.Conversation{conv.ID: conv}
	m.chatData.Threads = []assistant.Conversation{conv}
	m.selectChat(conv.ID)
	m.setLocalAgentReuse(false)

	// Open manual schedule editor from this thread -> must NOT silently substitute custom B!
	m.openScheduleDrawerManual()
	if m.schedManualEngine != localAID {
		t.Fatalf("schedManualEngine = %q, want preserved %q", m.schedManualEngine, localAID)
	}

	p := uikit.SoftLightPalette()
	mount := ui.NewSignal(true)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		c.SetTheme(uikit.BuildUIThemeWithOptions(p, uikit.FontFamilyForLocale(appcfg.FontRounded, "zh-Hans"), p.FS(12)))
		ui.Show(mount.Get, func() {
			m.Render(p)
			h.Overlays().RenderAll(p)
		})
	}, 1280, 780, ui.TesterOptions{Dark: false})
	defer func() { mount.Set(false); tt.Close() }()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()

	editorText := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(editorText, tr("error_source")) {
		t.Fatalf("manual schedule editor should explicitly warn %q for unavailable engine; texts:\n%s", tr("error_source"), editorText)
	}

	// Attempting to save must fail with ErrSource toast and create 0 tasks (never bind custom-b).
	h.lastToast = host.ToastSpec{}
	m.schedManualInstr = "Daily check"
	m.saveScheduleEditor()
	if h.lastToast.Description != tr("error_source") {
		t.Fatalf("expected ErrSource toast when saving manual schedule on unavailable engine, got %+v", h.lastToast)
	}
	if len(m.svc().Snapshot().Tasks) != 0 {
		t.Fatalf("manual schedule must not silently bind another service, got %d tasks", len(m.svc().Snapshot().Tasks))
	}
}

func TestNewChatPriorityDefaultReviewerRestoreAndStaleReviewerCleanup(t *testing.T) {
	dir := t.TempDir()
	h := newTestHost(dir)
	h.hub = &storage.Hub{}
	host.RegisterService[registry.AgentRuntimePort](h.Services(), &mockAgentRuntimePort{
		agents: sampleLocalAgents(),
	})

	// Precompute source IDs for Claude (local agent A), Codex (local agent C), and Custom B.
	customModel := inference.Model{
		ID:    "local_setup",
		Label: tr("model_group_custom"),
		Name:  "custom-b",
		Upstream: ir.UpstreamSpec{
			Protocol: ir.ProtocolOpenAIChat,
			BaseURL:  "https://custom-b.example.com/v1",
			APIKey:   "sk-b",
		},
	}
	customSrc, _ := assistant.ModelSource(customModel)
	claudeModel, _ := registry.AssistantModel(sampleLocalAgents()[0])
	claudeSrc, _ := assistant.ModelSource(claudeModel)
	codexModel, _ := registry.AssistantModel(sampleLocalAgents()[1])
	codexSrc, _ := assistant.ModelSource(codexModel)

	if err := assistant.SaveModel(dir, customModel); err != nil {
		t.Fatalf("SaveModel: %v", err)
	}
	cfg := assistant.DefaultSettings()
	cfg.DefaultEngine = customSrc.ID
	cfg.DefaultReviewer = codexSrc.ID
	if err := assistant.SaveSettings(dir, cfg); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	m.opened = true
	m.start()
	defer func() {
		if err := m.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !m.settingsReady {
		select {
		case fn := <-h.updates:
			fn()
		case <-time.After(10 * time.Millisecond):
		}
	}
	// #5: DefaultReviewer restored cleanly after start() loads settings then builds catalog.
	if m.chatDraft.Engine != customSrc.ID || m.chatDraft.Reviewer != codexSrc.ID {
		t.Fatalf("after start(): engine=%q reviewer=%q, want (%q, %q)",
			m.chatDraft.Engine, m.chatDraft.Reviewer, customSrc.ID, codexSrc.ID)
	}

	// #4: Open historical conversation on Claude A, then click New Chat -> must select DefaultEngine (Custom B), NOT A!
	convA := assistant.Conversation{
		ID:      "conv-a",
		Title:   "Thread on Claude A",
		Updated: time.Now(),
		Turns: []assistant.Turn{{
			Request: assistant.Request{Chat: true, Engine: claudeSrc.ID, Reviewer: codexSrc.ID, Instruction: "old"},
			Reply:   assistant.Receipt{ID: "t-a", Phase: assistant.Done, Result: "ok"},
		}},
	}
	convCustomWithStaleRev := assistant.Conversation{
		ID:      "conv-custom-stale-rev",
		Title:   "Custom with Local Reviewer",
		Updated: time.Now(),
		Turns: []assistant.Turn{{
			Request: assistant.Request{Chat: true, Engine: customSrc.ID, Reviewer: codexSrc.ID, Instruction: "old"},
			Reply:   assistant.Receipt{ID: "t-c", Phase: assistant.Done, Result: "ok"},
		}},
	}
	m.chatData.ByID = map[string]assistant.Conversation{
		convA.ID:                  convA,
		convCustomWithStaleRev.ID: convCustomWithStaleRev,
	}
	m.chatData.Threads = []assistant.Conversation{convA, convCustomWithStaleRev}

	m.selectChat(convA.ID)
	if m.chatDraft.Engine != claudeSrc.ID {
		t.Fatalf("opening convA should preserve engine A, got %q", m.chatDraft.Engine)
	}
	m.newChat()
	if m.chatDraft.Engine != customSrc.ID {
		t.Fatalf("newChat must honor DefaultEngine Custom B (%q), got %q", customSrc.ID, m.chatDraft.Engine)
	}

	// #4b: When local agent is discovered first on a blank chat and a higher-priority custom model arrives later,
	// non-explicit empty draft automatically upgrades to the higher-priority custom model.
	m2 := New()
	h2 := newTestHost(t.TempDir())
	host.RegisterService[registry.AgentRuntimePort](h2.Services(), &mockAgentRuntimePort{agents: sampleLocalAgents()})
	if err := m2.Init(h2); err != nil {
		t.Fatalf("m2.Init: %v", err)
	}
	m2.settingsReady = true
	m2.catalog()
	if cur := m2.source(m2.chatDraft.Engine); cur.Origin != assistant.SourceOriginLocalAgent {
		t.Fatalf("expected initial local agent selected, got %+v", cur)
	}
	m2.custom = customModel
	m2.catalog()
	if cur := m2.source(m2.chatDraft.Engine); cur.Origin != assistant.SourceOriginCustom {
		t.Fatalf("expected blank draft to auto-upgrade to higher-priority Custom Direct, got %+v", cur)
	}

	// #6: Disable local agent reuse (codex reviewer becomes unavailable), then switch to thread whose history had codex reviewer -> stale reviewer must be stripped so primary Custom B can still send!
	m.setLocalAgentReuse(false)
	m.selectChat(convCustomWithStaleRev.ID)
	if m.chatDraft.Reviewer != "" {
		t.Fatalf("expected revoked historical reviewer cleared on selectChat, got %q", m.chatDraft.Reviewer)
	}
	req, _, err := m.prepareHarnessRequest(assistant.Request{
		Instruction: "follow up with primary custom model",
		Engine:      m.chatDraft.Engine,
		Reviewer:    codexSrc.ID, // even if passed explicitly stale, must strip instead of blocking primary
	})
	if err != nil {
		t.Fatalf("prepareHarnessRequest blocked primary model due to revoked reviewer: %v", err)
	}
	if req.Reviewer != "" {
		t.Fatalf("expected revoked reviewer stripped from prepared request, got %q", req.Reviewer)
	}
}

func TestSaveCustomModelPreservesKeyOnProtocolChangeOnly(t *testing.T) {
	dir := t.TempDir()
	h := newTestHost(dir)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	m.opened = true
	m.settingsReady = true
	m.ctx, m.cancel = context.WithCancel(context.Background())
	defer func() { _ = m.Shutdown(context.Background()) }()

	drainUntil := func(done func() bool) {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) && !done() {
			select {
			case fn := <-h.updates:
				fn()
			case <-time.After(10 * time.Millisecond):
			}
		}
		if !done() {
			t.Fatal("timed out waiting for saveModel completion")
		}
	}

	// 1. Initial save with API key.
	m.openSetupDrawer()
	m.setup = inference.Model{
		Name: "gpt-5.4",
		Upstream: ir.UpstreamSpec{
			Protocol: ir.ProtocolOpenAIChat,
			BaseURL:  "https://relay.example.com/v1",
			APIKey:   "sk-preserve-on-proto-change",
		},
	}
	m.saveModel()
	drainUntil(func() bool { return !m.saving && m.custom.Valid() })

	// 2. Open drawer, keep same BaseURL, change Protocol Chat -> Responses, leave APIKey empty -> MUST keep secret!
	m.openSetupDrawer()
	m.setup.Upstream.Protocol = ir.ProtocolOpenAIResponses
	m.saveModel()
	drainUntil(func() bool { return !m.saving && m.custom.Upstream.Protocol == ir.ProtocolOpenAIResponses })
	if m.custom.Upstream.APIKey != "sk-preserve-on-proto-change" {
		t.Fatalf("changing protocol on same BaseURL wiped API key: got %q", m.custom.Upstream.APIKey)
	}

	// 3. Open drawer, change BaseURL to a different upstream, leave APIKey empty -> MUST NOT reuse old secret!
	m.openSetupDrawer()
	m.setup.Upstream.BaseURL = "https://different-upstream.example.com/v1"
	m.saveModel()
	drainUntil(func() bool { return !m.saving && m.custom.Upstream.BaseURL == "https://different-upstream.example.com/v1" })
	if m.custom.Upstream.APIKey != "" {
		t.Fatalf("switching BaseURL leaked previous API key: got %q", m.custom.Upstream.APIKey)
	}
}

func TestAuthChangeRefreshCorruptToggleSyncAndLongMenuHostPreservation(t *testing.T) {
	ui.TakeTurn(t)
	oldLocale := i18n.Active()
	defer i18n.SetActive(oldLocale)
	i18n.SetActive("zh-Hans")

	// #13: Long model names on the same host with different paths keep distinct menu suffixes.
	srcAlpha := assistant.Source{
		ID:     "alpha",
		Label:  "VeryLongEnterpriseRelayProvider · claude-opus-5-5-extended-thinking-20261215",
		Target: "https://nexus.example.com/api/gateway/routes/provider_alpha",
	}
	srcBeta := assistant.Source{
		ID:     "beta",
		Label:  "VeryLongEnterpriseRelayProvider · claude-opus-5-5-extended-thinking-20261215",
		Target: "https://nexus.example.com/api/gateway/routes/provider_beta",
	}
	lblAlpha := sourceMenuLabel(srcAlpha)
	lblBeta := sourceMenuLabel(srcBeta)
	if lblAlpha == lblBeta || !strings.Contains(lblAlpha, "provider_alpha") || !strings.Contains(lblBeta, "provider_beta") {
		t.Fatalf("long menu labels lost distinct endpoint suffixes: alpha=%q beta=%q", lblAlpha, lblBeta)
	}

	// #10 & #12: AuthHint update refreshes drawer + corrupt settings keeps settings segmented switch synced to OFF.
	dir := t.TempDir()
	h := newTestHost(dir)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	m.RegisterOverlays(h.Overlays())
	m.opened = true
	m.settingsReady = true
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.custom = inference.Model{
		ID:    "local_setup",
		Label: tr("model_group_custom"),
		Name:  "relay-model",
		Upstream: ir.UpstreamSpec{
			Protocol: ir.ProtocolOpenAIChat,
			BaseURL:  "https://relay.example.com/v1",
			APIKey:   "sk-initial",
		},
	}
	m.catalog()
	m.openSetupDrawer()
	defer func() { _ = m.Shutdown(context.Background()) }()

	p := uikit.SoftLightPalette()
	mount := ui.NewSignal(true)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		c.SetTheme(uikit.BuildUIThemeWithOptions(p, uikit.FontFamilyForLocale(appcfg.FontRounded, "zh-Hans"), p.FS(12)))
		ui.Show(mount.Get, func() {
			m.Render(p)
			h.Overlays().RenderAll(p)
		})
	}, 1280, 780, ui.TesterOptions{Dark: false})
	defer func() { mount.Set(false); tt.Close() }()

	tt.Advance(180 * time.Millisecond)
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), tr("auth_api_key")) {
		t.Fatalf("expected initial API Key auth label in service drawer")
	}

	// Change auth to empty key on remote HTTPS (same model & URL) -> drawer must immediately refresh to "No Key Configured".
	m.custom.Upstream.APIKey = ""
	m.catalog()
	tt.Advance(180 * time.Millisecond)
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), tr("auth_none")) {
		t.Fatalf("expected drawer to refresh auth hint to %q after key removal; texts:\n%s", tr("auth_none"), strings.Join(tt.Texts(), "\n"))
	}

	// #12: Corrupt settings -> open Settings drawer and verify bindSettingsSegmented immediately resyncs back to OFF when clicked ON.
	m.settingsCorrupt = true
	m.settings = assistant.FailSafeSettings()
	m.openSettingsDrawer()
	tt.Advance(180 * time.Millisecond)
	tt.Frame()
	sig := m.bindSettingsSegmented(func() int {
		if m.localAgentReuseAllowed() {
			return 1
		}
		return 0
	}, func(idx int) {
		m.setLocalAgentReuse(idx == 1)
	})
	sig.Set(1)
	tt.Frame()
	if got := sig.Peek(); got != 0 {
		t.Fatalf("corrupt settings segmented toggle drifted to %d instead of resyncing back to 0", got)
	}
	if m.localAgentReuseAllowed() {
		t.Fatalf("local agent reuse must stay disabled when settingsCorrupt=true")
	}
	if u := tt.Untracked(); len(u) != 0 {
		t.Fatalf("expected 0 untracked reactive reads, got %d: %v", len(u), u)
	}
}
