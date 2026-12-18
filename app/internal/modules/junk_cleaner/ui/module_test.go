package ui

import (
	"context"
	"fmt"
	"path/filepath"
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

func TestArtifactCleanPlanAndConfirmConsistency(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	baseHits := []winclean.ArtifactHit{
		{
			ID:           "art_1",
			ProjectName:  "proj_a",
			ProjectRoot:  `D:\code\proj_a`,
			ArtifactName: "node_modules",
			ArtifactPath: `D:\code\proj_a\node_modules`,
			Ecosystem:    "node",
			SizeBytes:    256 * (1 << 20),
			FileCount:    120,
		},
		{
			ID:           "art_2",
			ProjectName:  "proj_b",
			ProjectRoot:  `D:\code\proj_b`,
			ArtifactName: "target",
			ArtifactPath: `D:\code\proj_b\target`,
			Ecosystem:    "rust",
			SizeBytes:    512 * (1 << 20),
			FileCount:    45,
		},
	}

	// 空模式或未知模式必须安全回退为 recycle
	fallbackPlan := buildArtifactCleanPlan(baseHits[:1], "")
	if fallbackPlan.DeleteMode != "recycle" || fallbackPlan.IsPermanent || fallbackPlan.Danger {
		t.Fatalf("empty delete mode must default to recycle safely, got %+v", fallbackPlan)
	}

	for _, tc := range []struct {
		name            string
		initialMode     string
		mutatedMode     string
		wantMode        string
		wantPermanent   bool
		wantDanger      bool
		wantTitleKey    string
		wantMessageKey  string
		wantConfirmKey  string
	}{
		{
			name:           "recycle_locked_when_switched_to_permanent",
			initialMode:    "recycle",
			mutatedMode:    "permanent",
			wantMode:       "recycle",
			wantPermanent:  false,
			wantDanger:     false,
			wantTitleKey:   "t_cleaner_confirm_art_title",
			wantMessageKey: "t_cleaner_confirm_art_msg",
			wantConfirmKey: "t_cleaner_btn_move_recycle_selected",
		},
		{
			name:           "permanent_locked_when_switched_to_recycle",
			initialMode:    "permanent",
			mutatedMode:    "recycle",
			wantMode:       "permanent",
			wantPermanent:  true,
			wantDanger:     true,
			wantTitleKey:   "t_cleaner_confirm_art_perm_title",
			wantMessageKey: "t_cleaner_confirm_art_perm_msg",
			wantConfirmKey: "t_cleaner_btn_delete_permanent_selected",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &queuedCleanerHost{stubHost: newStubHost(t, false), pending: make(chan func(), 16)}
			mod := New()
			if err := mod.Init(h); err != nil {
				t.Fatalf("Init failed: %v", err)
			}
			defer mod.Shutdown(context.Background())

			mod.ws.cfg.DeleteMode = tc.initialMode
			mod.ws.ArtifactHits = append([]winclean.ArtifactHit(nil), baseHits...)
			mod.ws.ArtifactSelection.Set("art_1", true)
			mod.ws.ArtifactSelection.Set("art_2", true)

			plan := buildArtifactCleanPlan(baseHits, tc.initialMode)
			if plan.DeleteMode != tc.wantMode || plan.IsPermanent != tc.wantPermanent || plan.Danger != tc.wantDanger {
				t.Fatalf("unexpected plan mode/flags: %+v", plan)
			}
			if plan.TitleKey != tc.wantTitleKey || plan.MessageKey != tc.wantMessageKey || plan.ConfirmLabelKey != tc.wantConfirmKey {
				t.Fatalf("unexpected plan keys: %+v", plan)
			}

			type execCall struct {
				hits []winclean.ArtifactHit
				mode string
			}
			calledCh := make(chan execCall, 1)
			mod.ws.cleanArtifactsFn = func(_ context.Context, hits []winclean.ArtifactHit, mode string) junkcleaner.CleanResult {
				calledCh <- execCall{
					hits: append([]winclean.ArtifactHit(nil), hits...),
					mode: mode,
				}
				return junkcleaner.CleanResult{
					CleanedItems: len(hits),
					FinishedAt:   time.Now(),
				}
			}

			mod.RequestCleanSelectedArtifacts()
			if len(h.confirms) != 1 {
				t.Fatalf("expected 1 confirm dialog, got %d", len(h.confirms))
			}
			spec := h.confirms[0]
			wantTitle := i18n.T(tc.wantTitleKey)
			wantMsg := i18n.Tf(tc.wantMessageKey, i18n.Args{"count": 2, "size": formatBytesClean(plan.TotalBytes)})
			wantBtn := i18n.T(tc.wantConfirmKey)
			if spec.Title != wantTitle || spec.Message != wantMsg || spec.ConfirmLabel != wantBtn || spec.Danger != tc.wantDanger {
				t.Fatalf("confirm spec mismatch:\ngot:  title=%q msg=%q btn=%q danger=%v\nwant: title=%q msg=%q btn=%q danger=%v",
					spec.Title, spec.Message, spec.ConfirmLabel, spec.Danger,
					wantTitle, wantMsg, wantBtn, tc.wantDanger)
			}
			if tc.wantPermanent {
				recycleMsg := i18n.Tf("t_cleaner_confirm_art_msg", i18n.Args{"count": 2, "size": formatBytesClean(plan.TotalBytes)})
				if spec.Message == recycleMsg {
					t.Fatalf("permanent artifact confirm must never reuse recycle-bin message %q", recycleMsg)
				}
				if spec.ConfirmLabel == i18n.T("t_cleaner_btn_clean_selected_short") {
					t.Fatalf("permanent artifact confirm must use explicit permanent delete button key, got %q", spec.ConfirmLabel)
				}
			}

			// 弹窗打开期间切换模式并篡改列表/选区，确认执行必须仍严格遵守原不可变计划
			mod.ws.cfg.DeleteMode = tc.mutatedMode
			mod.ws.ArtifactHits[0].ArtifactPath = `D:\code\mutated\should_not_use`
			mod.ws.ArtifactSelection.Clear()
			spec.OnConfirm()

			select {
			case got := <-calledCh:
				if got.mode != tc.wantMode {
					t.Fatalf("executed delete mode = %q, want locked %q", got.mode, tc.wantMode)
				}
				if len(got.hits) != 2 || got.hits[0].ArtifactPath != baseHits[0].ArtifactPath || got.hits[1].ArtifactPath != baseHits[1].ArtifactPath {
					t.Fatalf("executed items drifted from snapshotted plan: %+v", got.hits)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for artifact clean execution")
			}

			deadline := time.After(2 * time.Second)
			for mod.ws.Cleaning {
				select {
				case fn := <-h.pending:
					fn()
				case <-deadline:
					t.Fatal("timed out draining cleaner completion callback")
				}
			}
		})
	}
}

func TestRegularCleanPreviewLocksPlanSnapshot(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	for _, tc := range []struct {
		name           string
		initialMode    string
		mutatedMode    string
		wantMode       string
		wantDanger     bool
		wantConfirmKey string
	}{
		{
			name:           "recycle_preview_locked_against_permanent_flip",
			initialMode:    "recycle",
			mutatedMode:    "permanent",
			wantMode:       "recycle",
			wantDanger:     false,
			wantConfirmKey: "t_cleaner_btn_confirm_clean",
		},
		{
			name:           "permanent_preview_locked_against_recycle_flip",
			initialMode:    "permanent",
			mutatedMode:    "recycle",
			wantMode:       "permanent",
			wantDanger:     true,
			wantConfirmKey: "t_cleaner_btn_delete_permanent_selected",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &queuedCleanerHost{stubHost: newStubHost(t, false), pending: make(chan func(), 16)}
			mod := New()
			if err := mod.Init(h); err != nil {
				t.Fatalf("Init failed: %v", err)
			}
			defer mod.Shutdown(context.Background())

			mod.ws.Scanned = true
			mod.ws.cfg.DeleteMode = tc.initialMode
			mod.ws.cfg.ExcludePaths = []string{`D:\keep\important.tmp`}
			mod.ws.Report.Items = []junkcleaner.ScannedItem{
				{
					Rule: junkcleaner.CleanRule{
						ID:           "rule_temp",
						Kind:         junkcleaner.KindDirTree,
						Tier:         winclean.TierSafe,
						TitleLiteral: "Temp Cache",
					},
					SizeBytes: 128 * (1 << 20),
					FileCount: 12,
				},
			}
			mod.ws.CheckedIDs.Set("rule_temp", true)

			type execCapture struct {
				items []junkcleaner.ScannedItem
				opts  junkcleaner.CleanExecOptions
			}
			calledCh := make(chan execCapture, 1)
			mod.ws.executeCleanFn = func(_ context.Context, items []junkcleaner.ScannedItem, opts junkcleaner.CleanExecOptions, _ func(string, int, int)) junkcleaner.CleanResult {
				calledCh <- execCapture{
					items: append([]junkcleaner.ScannedItem(nil), items...),
					opts:  opts,
				}
				return junkcleaner.CleanResult{CleanedItems: len(items), FinishedAt: time.Now()}
			}

			mod.OpenCleanPreview(false)
			if !mod.ws.PreviewModal.Open {
				t.Fatal("expected regular clean preview modal open")
			}
			plan := mod.ws.PreviewModal.Plan
			if plan.DeleteMode != tc.wantMode || plan.Danger != tc.wantDanger || plan.ConfirmLabelKey != tc.wantConfirmKey {
				t.Fatalf("unexpected regular preview plan: %+v", plan)
			}
			if mod.ws.PreviewModal.Preview.DeleteMode != tc.wantMode {
				t.Fatalf("Preview.DeleteMode = %q, want %q", mod.ws.PreviewModal.Preview.DeleteMode, tc.wantMode)
			}

			// 预览弹窗打开期间修改配置，点击确认后仍必须执行打开时锁定的计划
			mod.ws.cfg.DeleteMode = tc.mutatedMode
			mod.ws.cfg.ExcludePaths = nil
			mod.ws.Report.Items = nil
			// 阻止完成后自动触发真实全盘重扫
			mod.ws.Scanning = true

			mod.ConfirmAndRunCleanAsync()
			select {
			case got := <-calledCh:
				if got.opts.DeleteMode != tc.wantMode {
					t.Fatalf("executed regular clean mode = %q, want locked %q", got.opts.DeleteMode, tc.wantMode)
				}
				if len(got.opts.ExcludePaths) != 1 || got.opts.ExcludePaths[0] != `D:\keep\important.tmp` {
					t.Fatalf("executed ExcludePaths drifted: %+v", got.opts.ExcludePaths)
				}
				if len(got.items) != 1 || got.items[0].Rule.ID != "rule_temp" {
					t.Fatalf("executed items drifted: %+v", got.items)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for regular clean execution")
			}

			deadline := time.After(2 * time.Second)
			for mod.ws.Cleaning {
				select {
				case fn := <-h.pending:
					fn()
				case <-deadline:
					t.Fatal("timed out draining regular clean completion callback")
				}
			}
		})
	}
}

func TestMergedCleanerToolbarFollowsActiveTabSelection(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	h := newStubHost(t, false)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	mod.ws.Scanned = true
	mod.ws.Report.Items = []junkcleaner.ScannedItem{
		{
			Rule:      junkcleaner.CleanRule{ID: "r_temp", Kind: junkcleaner.KindDirTree, Tier: winclean.TierSafe, TitleLiteral: "TempDir"},
			SizeBytes: 100 << 20,
			FileCount: 5,
		},
	}
	mod.ws.CheckedIDs.Set("r_temp", true)

	artPath := filepath.Join(t.TempDir(), "node_modules")
	mod.ws.ArtifactsLoaded = true
	mod.ws.ArtifactHits = []winclean.ArtifactHit{
		{ID: "art_1", ArtifactPath: artPath, ArtifactName: "node_modules", Ecosystem: "node", ProjectName: "demo", SizeBytes: 256 << 20},
	}

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
		})
	}, 1280, 760, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)

	// 1. Tab 0 (Regular): shows regular selection (100 MB).
	mod.ws.Tab = cleanerTabRegular
	tt.Frame()
	regSelBtn := i18n.Tf("t_cleaner_btn_clean_selected", i18n.Args{"count": 1, "size": formatBytesClean(100 << 20)})
	if !tt.HasText(regSelBtn) {
		t.Fatalf("expected regular selection button %q on Tab 0, texts=%v", regSelBtn, tt.Texts())
	}

	// 2. Switch to Tab 1 (Dev Artifacts) with 0 artifacts selected -> regular selection button MUST disappear!
	mod.ws.Tab = cleanerTabArtifacts
	mod.tabRev.Bump()
	mod.headerRev.Bump()
	tt.Frame()
	if tt.HasText(regSelBtn) {
		t.Fatalf("Tab 1 leaked Tab 0 regular CheckedIDs button %q", regSelBtn)
	}

	// 3. Select artifact on Tab 1 -> merged top bar shows artifact selection (256 MB) and triggers artifact confirm, NOT regular preview modal.
	mod.ws.ArtifactSelection.Set("art_1", true)
	mod.listRev.Bump()
	tt.Frame()
	artSelBtn := i18n.Tf("t_cleaner_btn_clean_selected", i18n.Args{"count": 1, "size": formatBytesClean(256 << 20)})
	if !tt.HasText(artSelBtn) {
		t.Fatalf("expected artifact selection button %q on Tab 1, texts=%v", artSelBtn, tt.Texts())
	}
	if err := tt.Click(artSelBtn); err != nil {
		t.Fatalf("click artifact clean selected failed: %v", err)
	}
	tt.Frame()
	if mod.ws.PreviewModal.Open {
		t.Fatal("clicking Clean Selected on Artifacts tab wrongly opened Regular Junk preview modal")
	}
	if len(h.confirms) == 0 {
		t.Fatal("expected artifact clean confirmation dialog to be requested")
	}

	// 4. Switch to Tab 2 (Heavy Maintenance) -> neither selection button appears.
	mod.ws.Tab = cleanerTabHeavy
	mod.tabRev.Bump()
	mod.headerRev.Bump()
	tt.Frame()
	if tt.HasText(regSelBtn) || tt.HasText(artSelBtn) {
		t.Fatal("Tab 2 leaked selection button from Tab 0 or Tab 1")
	}
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked reads: %v", untracked)
	}
}
