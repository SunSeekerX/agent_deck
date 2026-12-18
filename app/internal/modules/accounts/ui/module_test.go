package ui

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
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
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubAccountsHost struct {
	cfg           appcfg.Config
	dataDir       string
	snapDir       string
	activeMod     host.ModuleID
	query         string
	demo          bool
	envs          []envscan.Environment
	overlays      *host.OverlayStack
	events        *uistore.EventBus
	services      *host.ServiceStore
	saveCoord     *host.SaveCoordinator
	toasts        []host.ToastSpec
	confirms      []host.ConfirmSpec
	changes       []appcfg.ChangeRecord
	copiedTexts   []string
	saveCfgCalled int
	refreshCalled int
	updateHook    func(func())
}

func newStubAccountsHost(demo bool) *stubAccountsHost {
	return &stubAccountsHost{
		cfg:       appcfg.DefaultConfig(),
		activeMod: host.ModuleAccounts,
		demo:      demo,
		envs: []envscan.Environment{
			{ID: "windows", Kind: envscan.KindWindows, Label: "Windows 11 (24H2)", OSFamily: "windows11", HomeDir: `C:\Users\demo`},
			{ID: "wsl:ubuntu-24.04:demo", Kind: envscan.KindWSL, Distro: "Ubuntu-24.04", Label: "WSL · Ubuntu 24.04", OSFamily: "ubuntu", HomeDir: "/home/demo"},
		},
		overlays:  &host.OverlayStack{},
		events:    uistore.NewEventBus(),
		services:  host.NewServiceStore(),
		saveCoord: host.NewSaveCoordinator(),
	}
}

var _ host.HostContext = (*stubAccountsHost)(nil)

func (h *stubAccountsHost) ActiveModule() host.ModuleID      { return h.activeMod }
func (h *stubAccountsHost) Navigate(id host.ModuleID, _ any) { h.activeMod = id }
func (h *stubAccountsHost) SetSidebarMode(_ string)          {}
func (h *stubAccountsHost) Confirm(spec host.ConfirmSpec)    { h.confirms = append(h.confirms, spec) }
func (h *stubAccountsHost) OpenFileLock(_ host.FileLockSpec) {
}
func (h *stubAccountsHost) Toast(spec host.ToastSpec) { h.toasts = append(h.toasts, spec) }
func (h *stubAccountsHost) Notify(_ host.NotificationSpec) {
}
func (h *stubAccountsHost) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *stubAccountsHost) UpdateUI(fn func()) {
	if fn == nil {
		return
	}
	if h.updateHook != nil {
		h.updateHook(fn)
		return
	}
	fn()
}
func (h *stubAccountsHost) Config() appcfg.Config { return h.cfg }
func (h *stubAccountsHost) UpdateConfig(fn func(*appcfg.Config)) {
	if fn != nil {
		fn(&h.cfg)
	}
}
func (h *stubAccountsHost) SaveConfigAsync()                    { h.saveCfgCalled++ }
func (h *stubAccountsHost) Layout() appcfg.DataLayout           { return appcfg.DataLayout{Root: h.dataDir} }
func (h *stubAccountsHost) DataDir() string                     { return h.dataDir }
func (h *stubAccountsHost) SnapDir() string                     { return h.snapDir }
func (h *stubAccountsHost) ConfigPath() string                  { return "" }
func (h *stubAccountsHost) Hub() *storage.Hub                   { return nil }
func (h *stubAccountsHost) Writable() bool                      { return true }
func (h *stubAccountsHost) IsDemo() bool                        { return h.demo }
func (h *stubAccountsHost) IsDev() bool                         { return false }
func (h *stubAccountsHost) DisableDesktop() bool                { return true }
func (h *stubAccountsHost) IsRTL() bool                         { return false }
func (h *stubAccountsHost) IsCJK() bool                         { return false }
func (h *stubAccountsHost) EffectiveLocale() string             { return "en" }
func (h *stubAccountsHost) StartedAt() time.Time                { return time.Now() }
func (h *stubAccountsHost) Query() string                       { return h.query }
func (h *stubAccountsHost) SetQuery(q string)                   { h.query = q }
func (h *stubAccountsHost) Window() *mygo.Window                { return nil }
func (h *stubAccountsHost) Overlays() *host.OverlayStack        { return h.overlays }
func (h *stubAccountsHost) Events() *uistore.EventBus           { return h.events }
func (h *stubAccountsHost) Services() *host.ServiceStore        { return h.services }
func (h *stubAccountsHost) SaveQueues() *host.SaveCoordinator   { return h.saveCoord }
func (h *stubAccountsHost) Terminal() host.TerminalPort         { return nil }
func (h *stubAccountsHost) Editor() host.EditorPort             { return nil }
func (h *stubAccountsHost) CopyToClipboard(text string)         { h.copiedTexts = append(h.copiedTexts, text) }
func (h *stubAccountsHost) Environments() []envscan.Environment { return h.envs }
func (h *stubAccountsHost) RefreshAll()                         { h.refreshCalled++ }
func (h *stubAccountsHost) RecordChange(rec appcfg.ChangeRecord) {
	h.changes = append(h.changes, rec)
}
func (h *stubAccountsHost) RefreshChangeLogs()      {}
func (h *stubAccountsHost) ShowAndFocus()           {}
func (h *stubAccountsHost) RequestQuitForRelaunch() {}

type stubRuntimeAgents struct {
	agents        []registry.DiscoveredAgent
	savedAccounts []registry.SavedOAuthAccount
	refreshed     int
}

func (s *stubRuntimeAgents) Agents() []registry.DiscoveredAgent                  { return s.agents }
func (s *stubRuntimeAgents) AgentVersions() map[string]registry.AgentVersionInfo { return nil }
func (s *stubRuntimeAgents) ConfigProfiles() []registry.ConfigProfile            { return nil }
func (s *stubRuntimeAgents) SavedAccounts() []registry.SavedOAuthAccount         { return s.savedAccounts }
func (s *stubRuntimeAgents) MCPServers() []appcfg.MCPServerConfig                { return nil }
func (s *stubRuntimeAgents) RuleFiles() []model.RuleFile                         { return nil }
func (s *stubRuntimeAgents) Skills() []model.SkillEntry                          { return nil }
func (s *stubRuntimeAgents) RefreshAgents()                                      { s.refreshed++ }
func (s *stubRuntimeAgents) RefreshProfiles()                                    {}
func (s *stubRuntimeAgents) RefreshAccounts()                                    { s.refreshed++ }
func (s *stubRuntimeAgents) OpenCustomConfigModal(_ int)                         {}

func sampleAccountsFixture(envs []envscan.Environment) *stubRuntimeAgents {
	now := time.Now().UTC()
	return &stubRuntimeAgents{
		agents: []registry.DiscoveredAgent{
			{
				Key:       "windows:claude",
				Installed: true,
				Env:       envs[0],
				Spec:      registry.AgentSpec{ID: "claude", Name: "Claude Code"},
				OAuth: &registry.OAuthAccount{
					Provider:    "Anthropic",
					Account:     "alice@example.com",
					DisplayName: "Alice Dev",
					Plan:        "Max 20x",
					Active:      true,
					CanSwitch:   true,
					Fingerprint: "fp-claude-alice",
					ExpiresAt:   now.Add(6 * time.Hour),
					SourcePath:  `C:\Users\demo\.claude\.credentials.json`,
				},
			},
			{
				Key:       "windows:codex",
				Installed: true,
				Env:       envs[0],
				Spec:      registry.AgentSpec{ID: "codex", Name: "Codex CLI"},
				OAuth: &registry.OAuthAccount{
					Provider:    "OpenAI",
					Account:     "unsaved-bob@example.com",
					Plan:        "Pro",
					Active:      true,
					CanSwitch:   true,
					Fingerprint: "fp-codex-bob",
					SourcePath:  `C:\Users\demo\.codex\auth.json`,
				},
			},
			{
				Key:       "wsl:ubuntu-24.04:demo:gemini",
				Installed: true,
				Env:       envs[1],
				Spec:      registry.AgentSpec{ID: "gemini", Name: "Gemini CLI"},
				OAuth: &registry.OAuthAccount{
					Provider:    "Google",
					Account:     "carol@example.com",
					Active:      true,
					Expired:     true,
					CanSwitch:   false,
					Fingerprint: "fp-gemini-carol",
					ExpiresAt:   now.Add(-2 * time.Hour),
				},
			},
		},
		savedAccounts: []registry.SavedOAuthAccount{
			{
				ID:          "acc-1",
				AgentID:     "claude",
				AgentName:   "Claude Code",
				EnvID:       envs[0].ID,
				EnvLabel:    envs[0].Label,
				Provider:    "Anthropic",
				Account:     "alice@example.com",
				Plan:        "Max 20x",
				Note:        "Primary Work",
				Fingerprint: "fp-claude-alice",
				ExpiresAt:   now.Add(6 * time.Hour),
				LastUsedAt:  now.Add(-15 * time.Minute),
			},
			{
				ID:          "acc-2",
				AgentID:     "codex",
				AgentName:   "Codex CLI",
				EnvID:       envs[0].ID,
				EnvLabel:    envs[0].Label,
				Provider:    "OpenAI",
				Account:     "backup-team@example.com",
				Plan:        "Team",
				Note:        "Backup Pool",
				Fingerprint: "fp-codex-backup",
				ExpiresAt:   now.Add(-1 * time.Hour),
			},
		},
	}
}

func TestAccountsFeatureAndOverlayRegistration(t *testing.T) {
	h := newStubAccountsHost(true)
	fx := sampleAccountsFixture(h.envs)
	host.ProvideService[registry.AgentRuntimePort](h, fx)

	m := New()
	if m.ID() != host.ModuleAccounts {
		t.Fatalf("ID() = %q, want %q", m.ID(), host.ModuleAccounts)
	}
	meta := m.Meta()
	if meta.ID != host.ModuleAccounts || meta.Group != host.GroupAgents || meta.Icon == nil || meta.ShortcutKey != ui.Key8 {
		t.Fatalf("unexpected Meta: %+v", meta)
	}
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	if got := meta.Badge(); got != "2" {
		t.Fatalf("Badge() = %q, want 2", got)
	}

	m.RegisterOverlays(h.Overlays())
	if h.Overlays().Len() != 4 {
		t.Fatalf("expected 4 overlays registered, got %d", h.Overlays().Len())
	}

	// 1. 账号备注弹窗
	m.OpenAccountNoteModal(fx.savedAccounts[0])
	if !h.Overlays().HasBlockingModal() || h.Overlays().TopOpenID() != "accounts_note_modal" {
		t.Fatalf("expected accounts_note_modal top, got %q", h.Overlays().TopOpenID())
	}
	if !h.Overlays().HandleEscape() || h.Overlays().HasBlockingModal() {
		t.Fatal("expected Escape to close accounts_note_modal")
	}

	// 2. 切号防丢弹窗（检测未收藏的 Codex 活跃账号）
	m.OpenAccountSwitchGuardModal(fx.savedAccounts[1])
	if m.switchGuard.UnsavedCurrent == nil || !m.switchGuard.SaveCurrentFirst {
		t.Fatalf("expected switch guard to detect unsaved active codex account: %+v", m.switchGuard)
	}
	if h.Overlays().TopOpenID() != "accounts_switch_guard_modal" {
		t.Fatalf("expected accounts_switch_guard_modal top, got %q", h.Overlays().TopOpenID())
	}
	if !h.Overlays().HandleEscape() || h.Overlays().HasBlockingModal() {
		t.Fatal("expected Escape to close accounts_switch_guard_modal")
	}

	// 3. 加密导出/导入弹窗
	m.OpenVaultCryptoModal(0)
	if h.Overlays().TopOpenID() != "accounts_vault_crypto_modal" {
		t.Fatalf("expected accounts_vault_crypto_modal top, got %q", h.Overlays().TopOpenID())
	}
	if !h.Overlays().HandleEscape() || h.Overlays().HasBlockingModal() {
		t.Fatal("expected Escape to close accounts_vault_crypto_modal")
	}

	// 4. 跨环境同步选择弹窗
	m.OpenAccountEnvSyncModal(fx.savedAccounts[0], h.envs[1])
	if h.Overlays().TopOpenID() != "accounts_env_sync_modal" {
		t.Fatalf("expected accounts_env_sync_modal top, got %q", h.Overlays().TopOpenID())
	}
	if m.envSync.Mode != 0 {
		t.Fatalf("expected default Mode == 0 (copy to vault only), got %d", m.envSync.Mode)
	}
	if !h.Overlays().HandleEscape() || h.Overlays().HasBlockingModal() {
		t.Fatal("expected Escape to close accounts_env_sync_modal")
	}

	if cmds := m.Commands(); len(cmds) < 4 {
		t.Fatalf("expected >=4 command palette actions, got %d", len(cmds))
	}
	m.OnEnter()
	m.OnLeave()
	if blk := m.BeforeQuit(false); blk != nil {
		t.Fatalf("expected nil QuitBlocker, got %+v", blk)
	}
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}

func TestAccountsFilterPrivacyMaskAndNoteCommit(t *testing.T) {
	h := newStubAccountsHost(true)
	fx := sampleAccountsFixture(h.envs)
	host.ProvideService[registry.AgentRuntimePort](h, fx)

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// 1. 隐私打码开关与脱敏效果（默认开启隐私打码，点击可切明文并持久化）
	if !m.PrivacyMask() {
		t.Fatal("expected PrivacyMask true by default")
	}
	masked := m.FormatAccountDisplay("alice@example.com")
	if masked == "alice@example.com" || (!strings.Contains(masked, "*") && !strings.Contains(masked, "•")) {
		t.Fatalf("expected masked account string by default, got %q", masked)
	}
	m.TogglePrivacyMask()
	if m.PrivacyMask() || h.Config().PrivacyMask || h.saveCfgCalled == 0 {
		t.Fatalf("expected PrivacyMask toggled off and persisted")
	}
	if got := m.FormatAccountDisplay("alice@example.com"); got != "alice@example.com" {
		t.Fatalf("unmasked FormatAccountDisplay = %q", got)
	}
	m.TogglePrivacyMask()
	if !m.PrivacyMask() || !h.Config().PrivacyMask {
		t.Fatalf("expected PrivacyMask toggled back on and persisted")
	}

	// 2. 系统环境、Agent 与搜索词正交筛选
	if got := len(m.FilteredOAuthAgents()); got != 3 {
		t.Fatalf("all live agents = %d, want 3", got)
	}
	m.SetFilters("wsl", "all")
	if got := m.FilteredOAuthAgents(); len(got) != 1 || got[0].Spec.ID != "gemini" {
		t.Fatalf("wsl filtered live agents mismatch: %+v", got)
	}
	if got := m.FilteredSavedAccounts(); len(got) != 0 {
		t.Fatalf("wsl filtered saved accounts = %d, want 0", len(got))
	}

	m.SetFilters("windows", "claude")
	if got := m.FilteredOAuthAgents(); len(got) != 1 || got[0].Spec.ID != "claude" {
		t.Fatalf("windows+claude live agents mismatch: %+v", got)
	}
	if got := m.FilteredSavedAccounts(); len(got) != 1 || got[0].ID != "acc-1" {
		t.Fatalf("windows+claude saved accounts mismatch: %+v", got)
	}

	m.SetFilters("all", "all")
	h.SetQuery("backup-team")
	if got := m.FilteredSavedAccounts(); len(got) != 1 || got[0].ID != "acc-2" {
		t.Fatalf("query filtered saved accounts mismatch: %+v", got)
	}
	h.SetQuery("")

	// 3. 备注编辑提交
	m.OpenAccountNoteModal(fx.savedAccounts[0])
	m.noteModal.Note = "Updated Primary Note"
	m.commitAccountNoteModal()
	if m.noteModal.Open {
		t.Fatal("expected note modal closed after commit")
	}
	foundUpdated := false
	for _, acc := range m.savedAccounts() {
		if acc.ID == "acc-1" && acc.Note == "Updated Primary Note" {
			foundUpdated = true
		}
	}
	if !foundUpdated {
		t.Fatal("expected updated account note reflected in demo state")
	}
}

func TestHeadlessRenderAccountsAndModals(t *testing.T) {
	h := newStubAccountsHost(true)
	fx := sampleAccountsFixture(h.envs)
	host.ProvideService[registry.AgentRuntimePort](h, fx)

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	for _, dark := range []bool{false, true} {
		p := uikit.PaletteFor(dark)
		tt := ui.NewTester(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				m.Render(p)
			})
			h.Overlays().RenderAll(p)
		}, 1200, 760)
		tt.Frame()
	}

	// 打开全部 4 个弹窗并验证无头渲染零 panic
	m.OpenAccountNoteModal(fx.savedAccounts[0])
	m.OpenAccountSwitchGuardModal(fx.savedAccounts[1])
	m.OpenVaultCryptoModal(1)
	m.OpenAccountEnvSyncModal(fx.savedAccounts[0], h.envs[1])
	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1200, 760)
	tt.Frame()

	// 空态渲染验证
	hEmpty := newStubAccountsHost(true)
	mEmpty := New()
	_ = mEmpty.Init(hEmpty)
	ttEmpty := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			mEmpty.Render(p)
		})
	}, 1200, 760)
	ttEmpty.Frame()
}

type stubSnapshotSetterAgents struct {
	*stubRuntimeAgents
	setSavedCalled int
}

func (s *stubSnapshotSetterAgents) SetSavedAccounts(list []registry.SavedOAuthAccount) {
	s.setSavedCalled++
	s.savedAccounts = append([]registry.SavedOAuthAccount(nil), list...)
}

func TestAccountsFrameIndexParityAndSnapshotPushNoDoubleReload(t *testing.T) {
	h := newStubAccountsHost(false)
	fx := sampleAccountsFixture(h.envs)
	portWithSetter := &stubSnapshotSetterAgents{stubRuntimeAgents: fx}
	host.ProvideService[registry.AgentRuntimePort](h, portWithSetter)

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	// 1. Verify single-pass accountsFrameIndex matches reference helpers exactly.
	idx := m.buildAccountsFrameIndex()
	if idx.activeOAuthCnt != m.activeOAuthCount() {
		t.Fatalf("activeOAuthCnt mismatch: got %d want %d", idx.activeOAuthCnt, m.activeOAuthCount())
	}
	for _, f := range []string{"all", "windows", "wsl", "wsl:ubuntu-24.04:demo", "ssh"} {
		if got, want := idx.envCount(f), m.oauthAccountCountInEnv(f); got != want {
			t.Fatalf("envCount(%q) = %d, want %d", f, got, want)
		}
	}
	for _, ag := range fx.agents {
		if got, want := idx.isAgentSaved(ag), m.isAgentOAuthSaved(ag); got != want {
			t.Fatalf("isAgentSaved(%s) = %v, want %v", ag.Key, got, want)
		}
	}
	for _, acc := range fx.savedAccounts {
		if got, want := idx.isSavedActive(acc), m.isSavedAccountCurrentlyActive(acc); got != want {
			t.Fatalf("isSavedActive(%s) = %v, want %v", acc.ID, got, want)
		}
	}

	// 2. applyFreshSavedAccounts pushes directly via SetSavedAccounts without calling RefreshAccounts() again.
	evCount := 0
	unsub := uistore.Subscribe(h.Events(), func(_ host.AgentsRefreshedEvent) {
		evCount++
	})
	defer unsub()

	updated := append([]registry.SavedOAuthAccount(nil), fx.savedAccounts...)
	updated[0].Note = "Synced Directly"
	m.applyFreshSavedAccounts(updated, nil)
	if portWithSetter.setSavedCalled != 1 {
		t.Fatalf("expected SetSavedAccounts called once, got %d", portWithSetter.setSavedCalled)
	}
	if portWithSetter.refreshed != 0 {
		t.Fatalf("expected RefreshAccounts NOT called when SetSavedAccounts succeeded, got %d", portWithSetter.refreshed)
	}
	if evCount != 1 {
		t.Fatalf("expected AgentsRefreshedEvent published once, got %d", evCount)
	}
	if m.hasAccountOverride {
		t.Fatal("expected local accountOverride cleared after pushing directly to port")
	}
	if got := m.savedAccounts(); len(got) != len(updated) || got[0].Note != "Synced Directly" {
		t.Fatalf("unexpected savedAccounts after push: %+v", got)
	}

	// 3. Fallback port without SetSavedAccounts still invokes RefreshAccounts().
	h2 := newStubAccountsHost(false)
	fx2 := sampleAccountsFixture(h2.envs)
	host.ProvideService[registry.AgentRuntimePort](h2, fx2)
	m2 := New()
	if err := m2.Init(h2); err != nil {
		t.Fatalf("Init m2 failed: %v", err)
	}
	m2.applyFreshSavedAccounts(updated, nil)
	if fx2.refreshed != 1 || !m2.hasAccountOverride {
		t.Fatalf("expected fallback RefreshAccounts + override on plain port, refreshed=%d override=%v", fx2.refreshed, m2.hasAccountOverride)
	}
}

func TestAccountsUIBoundaryAndNoHardcodedCJK(t *testing.T) {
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
				strings.HasPrefix(pathVal, "agent_deck/internal/shell") ||
				strings.HasPrefix(pathVal, "agent_deck/internal/modules/") {
				t.Errorf("%s imports forbidden package %q", name, pathVal)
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
