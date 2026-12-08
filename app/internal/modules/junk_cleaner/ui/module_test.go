package ui

import (
	"context"
	"fmt"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/drivers/winclean"
	"agent_deck/internal/kit/uistore"
	junkcleaner "agent_deck/internal/modules/junk_cleaner"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubHost struct {
	demo        bool
	active      host.ModuleID
	query       string
	locale      string
	cfg         appcfg.Config
	dataDir     string
	overlays    *host.OverlayStack
	events      *uistore.EventBus
	services    *host.ServiceStore
	saveCoord   *host.SaveCoordinator
	toasts      []host.ToastSpec
	confirms    []host.ConfirmSpec
	locks       []host.FileLockSpec
	navigations []host.ModuleID
	navPayloads []any
	changes     []appcfg.ChangeRecord
	copied      []string
}

var _ host.HostContext = (*stubHost)(nil)

func newStubHost(t *testing.T, demo bool) *stubHost {
	t.Helper()
	return &stubHost{
		demo:      demo,
		active:    host.ModuleCleaner,
		locale:    "zh-Hans",
		cfg:       appcfg.DefaultConfig(),
		dataDir:   t.TempDir(),
		overlays:  &host.OverlayStack{},
		events:    uistore.NewEventBus(),
		services:  host.NewServiceStore(),
		saveCoord: host.NewSaveCoordinator(),
	}
}

func (h *stubHost) ActiveModule() host.ModuleID { return h.active }
func (h *stubHost) Navigate(id host.ModuleID, payload any) {
	h.active = id
	h.navigations = append(h.navigations, id)
	h.navPayloads = append(h.navPayloads, payload)
}
func (h *stubHost) SetSidebarMode(_ string)                       {}
func (h *stubHost) Confirm(spec host.ConfirmSpec)                 { h.confirms = append(h.confirms, spec) }
func (h *stubHost) OpenFileLock(spec host.FileLockSpec)           { h.locks = append(h.locks, spec) }
func (h *stubHost) Toast(spec host.ToastSpec)                     { h.toasts = append(h.toasts, spec) }
func (h *stubHost) Notify(_ host.NotificationSpec)                {}
func (h *stubHost) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *stubHost) UpdateUI(fn func()) {
	if fn != nil {
		fn()
	}
}
func (h *stubHost) Config() appcfg.Config { return h.cfg }
func (h *stubHost) UpdateConfig(fn func(*appcfg.Config)) {
	if fn != nil {
		fn(&h.cfg)
	}
}
func (h *stubHost) SaveConfigAsync()                     {}
func (h *stubHost) Layout() appcfg.DataLayout            { return appcfg.DataLayout{Root: h.dataDir} }
func (h *stubHost) DataDir() string                      { return h.dataDir }
func (h *stubHost) SnapDir() string                      { return h.dataDir }
func (h *stubHost) ConfigPath() string                   { return "" }
func (h *stubHost) Hub() *storage.Hub                    { return nil }
func (h *stubHost) Writable() bool                       { return true }
func (h *stubHost) IsDemo() bool                         { return h.demo }
func (h *stubHost) IsDev() bool                          { return false }
func (h *stubHost) DisableDesktop() bool                 { return true }
func (h *stubHost) IsRTL() bool                          { return i18n.IsRTL(h.locale) }
func (h *stubHost) IsCJK() bool                          { return i18n.IsCJK(h.locale) }
func (h *stubHost) EffectiveLocale() string              { return h.locale }
func (h *stubHost) StartedAt() time.Time                 { return time.Unix(0, 0) }
func (h *stubHost) Query() string                        { return h.query }
func (h *stubHost) SetQuery(q string)                    { h.query = q }
func (h *stubHost) Window() *mygo.Window                 { return nil }
func (h *stubHost) Overlays() *host.OverlayStack         { return h.overlays }
func (h *stubHost) Events() *uistore.EventBus            { return h.events }
func (h *stubHost) Services() *host.ServiceStore         { return h.services }
func (h *stubHost) SaveQueues() *host.SaveCoordinator    { return h.saveCoord }
func (h *stubHost) Terminal() host.TerminalPort          { return nil }
func (h *stubHost) Editor() host.EditorPort              { return nil }
func (h *stubHost) CopyToClipboard(text string)          { h.copied = append(h.copied, text) }
func (h *stubHost) Environments() []envscan.Environment  { return nil }
func (h *stubHost) RefreshAll()                          {}
func (h *stubHost) RecordChange(rec appcfg.ChangeRecord) { h.changes = append(h.changes, rec) }
func (h *stubHost) RefreshChangeLogs()                   {}
func (h *stubHost) ShowAndFocus()                        {}
func (h *stubHost) RequestQuitForRelaunch()              {}

func TestJunkCleanerModuleContractAndHeadlessRender(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	h := newStubHost(t, true)
	mod := New()

	if mod.ID() != host.ModuleCleaner {
		t.Fatalf("ID() = %q, want %q", mod.ID(), host.ModuleCleaner)
	}
	meta := mod.Meta()
	if meta.ID != host.ModuleCleaner || meta.Group != host.GroupTools || meta.Icon == nil || meta.LabelKey == "" {
		t.Fatalf("unexpected Meta: %+v", meta)
	}
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.RegisterOverlays(h.Overlays())
	mod.OnEnter()
	if mod.BeforeQuit(false) != nil {
		t.Fatalf("expected nil QuitBlocker when idle")
	}
	if cmds := mod.Commands(); len(cmds) < 3 {
		t.Fatalf("expected >= 3 commands, got %d", len(cmds))
	}

	// Render all 4 tabs + Preview/Result modals across Light, Dark, and Arabic RTL
	for _, tc := range []struct {
		locale string
		dark   bool
		dir    ui.Direction
	}{
		{"zh-Hans", false, ui.LeftToRight},
		{"en", true, ui.LeftToRight},
		{"ar", false, ui.RightToLeft},
	} {
		h.locale = tc.locale
		i18n.SetActive(tc.locale)
		pal := uikit.PaletteFor(tc.dark)
		tt := ui.NewTester(func() {

			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Canvas)).Children(func() {
				mod.Render(pal)
				h.Overlays().RenderAll(pal)
			})
		}, 1280, 800)
		tt.SetLocale(tc.locale)
		tt.SetDirection(tc.dir)

		for tab := cleanerTabRegular; tab <= cleanerTabHistory; tab++ {
			mod.ws.Tab = tab
			uikit.BumpUI()
			tt.Frame()
		}

		// Expand explanation card + open preview modal
		if len(mod.ws.Report.Items) > 0 {
			mod.ws.ExpandedIDs[mod.ws.Report.Items[0].Rule.ID] = true
			mod.ws.Tab = cleanerTabRegular
			uikit.BumpUI()
			tt.Frame()
		}
		mod.OpenCleanPreview(false)
		uikit.BumpUI()
		tt.Frame()
		mod.ws.PreviewModal.Open = false
	}

	// Verify Demo end-to-end clean flow
	mod.OpenCleanPreview(true)
	if !mod.ws.PreviewModal.Open {
		t.Fatalf("expected preview modal open for demo safe clean")
	}
	mod.ConfirmAndRunCleanAsync()
	if !mod.ws.ResultModal.Open || mod.ws.ResultModal.Result.FreedBytes <= 0 {
		t.Fatalf("expected demo clean result modal with freed bytes, got %+v", mod.ws.ResultModal)
	}

	// Verify OnNavigate routes
	mod.OnNavigate("artifacts")
	if mod.ws.Tab != cleanerTabArtifacts {
		t.Fatalf("OnNavigate(artifacts) tab = %d, want %d", mod.ws.Tab, cleanerTabArtifacts)
	}
	mod.OnNavigate("heavy")
	if mod.ws.Tab != cleanerTabHeavy {
		t.Fatalf("OnNavigate(heavy) tab = %d, want %d", mod.ws.Tab, cleanerTabHeavy)
	}

	if err := mod.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}

func TestJunkCleanerCancelAndBeforeQuitGuard(t *testing.T) {
	m := New()
	m.ws.PreviewModal.Open = true
	ctx := m.beginClean()
	if m.ws.PreviewModal.Open {
		t.Fatal("confirmation modal must close before background clean starts")
	}
	m.CancelActiveClean()
	if ctx.Err() != context.Canceled || !m.ws.Cleaning || !m.ws.Cancelling {
		t.Fatal("cancel must signal context while preserving busy state until work finishes")
	}
	m.OpenCleanPreview(true)
	if m.ws.PreviewModal.Open {
		t.Fatal("new cleaning must wait for cancellation cleanup")
	}
	blocker := m.BeforeQuit(false)
	if blocker == nil || !blocker.WaitOnly || blocker.Discard != nil || blocker.RetrySave() == nil {
		t.Fatal("cancelled task still finishing must block exit")
	}
	m.finishClean()
	if m.ws.Cleaning || m.ws.Cancelling || m.BeforeQuit(false) != nil {
		t.Fatal("completed task must release busy state")
	}
	m.ws.HeavyBusy = true
	blocker = m.BeforeQuit(false)
	if blocker == nil || !blocker.WaitOnly || blocker.Discard != nil {
		t.Fatal("system maintenance must stay running on exit request")
	}
}

func TestCleanerInitPreservesDriverProtectionSource(t *testing.T) {
	h := newStubHost(t, false)
	_ = appcfg.EncodeSection(&h.cfg, "driver_manager", struct {
		ProtectedKeys []string `json:"protectedKeys"`
	}{[]string{"oem1.inf|test.inf|1.0.0.0"}})
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	if m.ws.engine.ProtectedDriverKeysFn == nil || !m.ws.engine.ProtectedDriverKeysFn()["oem1.inf|test.inf|1.0.0.0"] {
		t.Fatal("driver protection provider lost during Init")
	}
}

func TestJunkCleanerRegularRightListScrolls(t *testing.T) {
	i18n.SetActive("zh-Hans")
	h := newStubHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	items := make([]junkcleaner.ScannedItem, 0, 16)
	for i := 0; i < 16; i++ {
		items = append(items, junkcleaner.ScannedItem{
			Rule: junkcleaner.CleanRule{
				ID:        fmt.Sprintf("rule_%02d", i),
				Category:  winclean.CatSystem,
				Tier:      winclean.TierSafe,
				TitleKey:  "t_cleaner_rule_user_temp",
				WhatKey:   "t_cleaner_exp_user_temp_what",
				WhyKey:    "t_cleaner_exp_user_temp_why",
				EffectKey: "t_cleaner_exp_no_side_effect",
			},
			SizeBytes: int64(64+i) * (1 << 20),
			FileCount: 100 + i,
		})
	}
	mod.ws.Scanned = true
	mod.ws.Tab = cleanerTabRegular
	mod.ws.Report.Items = items
	mod.ws.Report.SafeTotalBytes = 1024 * (1 << 20)

	pal := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Canvas)).Children(func() {
			mod.Render(pal)
		})
	}, 1100, 680)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	st := mod.ws.regularScroll
	if st == nil || st.MaxY() <= 100 {
		var got float32
		if st != nil {
			got = st.MaxY()
		}
		t.Fatalf("expected right scanned list to be scrollable (MaxY > 100), got st=%v maxY=%.1f", st, got)
	}
	tt.Scroll(ui.Point{X: 700, Y: 420}, 0, 260)
	tt.Frame()
	if st.Y() <= 0 {
		t.Fatalf("expected wheel scroll on right scanned list to move Y > 0, got Y=%.1f (MaxY=%.1f)", st.Y(), st.MaxY())
	}
}
