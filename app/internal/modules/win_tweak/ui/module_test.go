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

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/win_tweak"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubHostContext struct {
	demo          bool
	disableDesk   bool
	active        host.ModuleID
	query         string
	locale        string
	cfg           appcfg.Config
	dataDir       string
	snapDir       string
	cfgPath       string
	overlays      *host.OverlayStack
	events        *uistore.EventBus
	services      *host.ServiceStore
	saveCoord     *host.SaveCoordinator
	envs          []envscan.Environment
	toasts        []host.ToastSpec
	confirms      []host.ConfirmSpec
	navigations   []host.ModuleID
	navPayloads   []any
	changes       []appcfg.ChangeRecord
	copied        []string
	termReqs      []host.TerminalLaunchRequest
	relaunchQuits int
}

var _ host.HostContext = (*stubHostContext)(nil)

func newStubHost(demo bool) *stubHostContext {
	return &stubHostContext{
		demo:        demo,
		disableDesk: true,
		active:      host.ModuleWinTweak,
		locale:      "zh-Hans",
		cfg:         appcfg.DefaultConfig(),
		overlays:    &host.OverlayStack{},
		events:      uistore.NewEventBus(),
		services:    host.NewServiceStore(),
		saveCoord:   host.NewSaveCoordinator(),
		envs: []envscan.Environment{
			{ID: "windows", Kind: envscan.KindWindows, Label: "Windows", HomeDir: `C:\Users\demo`},
		},
	}
}

func (h *stubHostContext) ActiveModule() host.ModuleID { return h.active }
func (h *stubHostContext) Navigate(id host.ModuleID, payload any) {
	h.active = id
	h.navigations = append(h.navigations, id)
	h.navPayloads = append(h.navPayloads, payload)
}
func (h *stubHostContext) SetSidebarMode(_ string) {}
func (h *stubHostContext) Confirm(spec host.ConfirmSpec) {
	h.confirms = append(h.confirms, spec)
}
func (h *stubHostContext) OpenFileLock(_ host.FileLockSpec) {}
func (h *stubHostContext) Toast(spec host.ToastSpec) {
	h.toasts = append(h.toasts, spec)
}
func (h *stubHostContext) Notify(_ host.NotificationSpec)                {}
func (h *stubHostContext) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *stubHostContext) UpdateUI(fn func()) {
	if fn != nil {
		fn()
	}
}
func (h *stubHostContext) Config() appcfg.Config { return h.cfg }
func (h *stubHostContext) UpdateConfig(fn func(*appcfg.Config)) {
	if fn != nil {
		fn(&h.cfg)
	}
}
func (h *stubHostContext) SaveConfigAsync()                  {}
func (h *stubHostContext) Layout() appcfg.DataLayout         { return appcfg.DataLayout{} }
func (h *stubHostContext) DataDir() string                   { return h.dataDir }
func (h *stubHostContext) SnapDir() string                   { return h.snapDir }
func (h *stubHostContext) ConfigPath() string                { return h.cfgPath }
func (h *stubHostContext) Hub() *storage.Hub                 { return nil }
func (h *stubHostContext) Writable() bool                    { return true }
func (h *stubHostContext) IsDemo() bool                      { return h.demo }
func (h *stubHostContext) IsDev() bool                       { return false }
func (h *stubHostContext) DisableDesktop() bool              { return h.disableDesk }
func (h *stubHostContext) IsRTL() bool                       { return i18n.IsRTL(h.locale) }
func (h *stubHostContext) IsCJK() bool                       { return i18n.IsCJK(h.locale) }
func (h *stubHostContext) EffectiveLocale() string           { return h.locale }
func (h *stubHostContext) StartedAt() time.Time              { return time.Unix(0, 0) }
func (h *stubHostContext) Query() string                     { return h.query }
func (h *stubHostContext) SetQuery(q string)                 { h.query = q }
func (h *stubHostContext) Window() *mygo.Window              { return nil }
func (h *stubHostContext) Overlays() *host.OverlayStack      { return h.overlays }
func (h *stubHostContext) Events() *uistore.EventBus         { return h.events }
func (h *stubHostContext) Services() *host.ServiceStore      { return h.services }
func (h *stubHostContext) SaveQueues() *host.SaveCoordinator { return h.saveCoord }
func (h *stubHostContext) Terminal() host.TerminalPort {
	return host.TerminalPortFunc(func(req host.TerminalLaunchRequest) error {
		h.termReqs = append(h.termReqs, req)
		return nil
	})
}
func (h *stubHostContext) Editor() host.EditorPort { return nil }
func (h *stubHostContext) CopyToClipboard(text string) {
	h.copied = append(h.copied, text)
}
func (h *stubHostContext) Environments() []envscan.Environment { return h.envs }
func (h *stubHostContext) RefreshAll()                         {}
func (h *stubHostContext) RecordChange(rec appcfg.ChangeRecord) {
	h.changes = append(h.changes, rec)
}
func (h *stubHostContext) RefreshChangeLogs()      {}
func (h *stubHostContext) ShowAndFocus()           {}
func (h *stubHostContext) RequestQuitForRelaunch() { h.relaunchQuits++ }

func TestWinTweakModuleContractAndHeadlessRender(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	h := newStubHost(true)
	mod := New()

	if mod.ID() != host.ModuleWinTweak {
		t.Fatalf("ID() = %q, want %q", mod.ID(), host.ModuleWinTweak)
	}
	meta := mod.Meta()
	if meta.ID != host.ModuleWinTweak || meta.Group != host.GroupTools || meta.Icon == nil {
		t.Fatalf("unexpected Meta: %+v", meta)
	}
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.OnEnter()
	if mod.BeforeQuit(false) != nil {
		t.Fatalf("expected nil QuitBlocker")
	}

	cmds := mod.Commands()
	if len(cmds) < 5 {
		t.Fatalf("expected at least 5 quick commands, got %d", len(cmds))
	}

	// Render all 8 sub-tabs in Light and Dark mode without panic
	for _, dark := range []bool{false, true} {
		pal := uikit.PaletteFor(dark)
		tt := ui.NewTester(func() {

			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Canvas)).Children(func() {
				mod.Render(pal)
			})
		}, 1280, 800)
		tt.SetLocale("zh-Hans")

		for tab := winTweakTabOverview; tab <= winTweakTabStartup; tab++ {
			mod.wtWS.Tab = tab
			uikit.BumpUI()
			tt.Frame()
		}
	}

	// Verify global search + expanded card inspect
	pal := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {

		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Canvas)).Children(func() {
			mod.Render(pal)
		})
	}, 1280, 800)
	tt.SetLocale("zh-Hans")
	mod.wtWS.Tab = winTweakTabOverview
	h.SetQuery("UCPD")
	mod.wtWS.Expanded["disable_ucpd"] = true
	uikit.BumpUI()
	tt.Frame()
	if !tt.HasText("UCPD") {
		t.Fatalf("expected UCPD search result in headless render")
	}
	h.SetQuery("")

	// Verify Demo single tweak apply -> change log + snapshot + rollback
	spec, ok := wintweak.FindSpec("disable_bing_web_search")
	if !ok {
		t.Fatal("missing disable_bing_web_search spec")
	}
	beforeSnaps := len(mod.wtWS.Snapshots)
	beforeChanges := len(h.changes)
	mod.RequestApplyWinTweakSingle(spec, "enabled")
	if len(mod.wtWS.Snapshots) != beforeSnaps+1 {
		t.Fatalf("expected snapshot added, got %d -> %d", beforeSnaps, len(mod.wtWS.Snapshots))
	}
	if len(h.changes) != beforeChanges+1 {
		t.Fatalf("expected change record pushed to host, got %d -> %d", beforeChanges, len(h.changes))
	}

	// Verify rollback confirm & execution
	mod.RequestRollbackWinTweakSnapshot(mod.wtWS.Snapshots[0])
	if len(h.confirms) == 0 || h.confirms[len(h.confirms)-1].OnConfirm == nil {
		t.Fatalf("expected rollback confirmation dialog")
	}
	h.confirms[len(h.confirms)-1].OnConfirm()

	// Verify Defender demo custom candidate + apply + rollback
	mod.OnNavigate("defender")
	if mod.wtWS.Tab != winTweakTabDefender {
		t.Fatalf("OnNavigate(defender) tab = %d, want %d", mod.wtWS.Tab, winTweakTabDefender)
	}
	mod.sysOps.DefenderCustomDraft = `D:\dev\custom_repo`
	mod.AddCustomDefenderCandidate()
	mod.RequestApplyCheckedDefenderExclusions()
	if len(h.confirms) == 0 {
		t.Fatalf("expected defender apply confirm")
	}
	h.confirms[len(h.confirms)-1].OnConfirm()
	if mod.sysOps.DefenderLastSnapPath == "" {
		t.Fatalf("expected defender demo snapshot path set")
	}
	mod.RequestRollbackDefenderExclusions()
	h.confirms[len(h.confirms)-1].OnConfirm()

	// Verify Startup demo toggle + undo
	mod.OnNavigate("startup")
	if mod.wtWS.Tab != winTweakTabStartup || len(mod.sysOps.StartupItems) == 0 {
		t.Fatalf("expected startup demo items loaded")
	}
	firstItem := mod.sysOps.StartupItems[0]
	mod.RequestToggleStartupItem(firstItem, !firstItem.Enabled)
	h.confirms[len(h.confirms)-1].OnConfirm()
	if mod.sysOps.StartupItems[0].Enabled == firstItem.Enabled {
		t.Fatalf("expected startup item enabled state flipped")
	}
	mod.UndoLastStartupToggleAsync()
	if mod.sysOps.StartupItems[0].Enabled != firstItem.Enabled {
		t.Fatalf("expected startup item restored after undo")
	}

	// Verify System Maintenance dedicated Extra Traditional IME Cleanup card (clean + isolation from batch recommended + incremental rollback)
	mod.wtWS.Tab = winTweakTabTools
	uikit.BumpUI()
	tt.Frame()
	tt.Advance(20 * time.Millisecond)
	tt.Frame()
	if !mod.sysOps.IMELoaded || !mod.sysOps.IMEState.HasExtraTraditional {
		t.Fatalf("expected demo IME cleanup card loaded with extra Traditional IME detected, got %+v", mod.sysOps.IMEState)
	}
	if !tt.HasText("zh-Hant-TW") {
		t.Fatalf("expected zh-Hant-TW visible on maintenance IME cleanup card")
	}
	mod.sysOps.IMEBusy = true
	if b := mod.BeforeQuit(false); b == nil || !b.WaitOnly {
		t.Fatal("in-progress input settings change must finish before quitting")
	}
	mod.sysOps.IMEBusy = false
	beforeConfirm := len(h.confirms)
	mod.sysOps.IMELoading = true
	mod.RequestCleanExtraTraditionalIME()
	mod.sysOps.IMELoading = false
	if len(h.confirms) != beforeConfirm {
		t.Fatal("refresh allowed confirmation of stale settings")
	}
	mod.RequestCleanExtraTraditionalIME()
	if len(h.confirms) == 0 {
		t.Fatalf("expected IME cleanup confirm dialog")
	}
	h.confirms[len(h.confirms)-1].OnConfirm()
	tt.Frame()
	if mod.sysOps.IMEState.HasExtraTraditional || mod.sysOps.IMELastSnapPath == "" {
		t.Fatalf("expected demo IME state cleaned with rollback snapshot, got state=%+v snap=%q", mod.sysOps.IMEState, mod.sysOps.IMELastSnapPath)
	}
	mod.RequestRollbackExtraTraditionalIME()
	h.confirms[len(h.confirms)-1].OnConfirm()
	tt.Frame()
	if !mod.sysOps.IMEState.HasExtraTraditional || mod.sysOps.IMELastSnapPath != "" {
		t.Fatalf("expected demo IME state restored after incremental rollback, got state=%+v snap=%q", mod.sysOps.IMEState, mod.sysOps.IMELastSnapPath)
	}

	// Verify SelectAll + BatchApplySelectedRecommended never includes Traditional IME removal (P2-5)
	mod.wtWS.Tab = winTweakTabOverview
	mod.wtWS.SelectedTweaks.Clear()
	for _, sp := range wintweak.Catalog() {
		mod.wtWS.SelectedTweaks.Toggle(sp.ID)
	}
	if mod.wtWS.SelectedTweaks.Has("remove_extra_cht_ime") {
		t.Fatalf("P2-5 regression: full catalog selection must never contain remove_extra_cht_ime")
	}
	mod.RequestApplySelectedWinTweaks(true)
	if len(h.confirms) > 0 && h.confirms[len(h.confirms)-1].OnConfirm != nil {
		h.confirms[len(h.confirms)-1].OnConfirm()
	}
	if !mod.sysOps.IMEState.HasExtraTraditional {
		t.Fatalf("P2-5 regression: batch apply recommended must not touch IMEState")
	}

	// Verify English and Arabic RTL hot switch render
	i18n.SetActive("en")
	h.locale = "en"
	mod.RefreshDemoLocalizedData()
	tt.SetLocale("en")
	tt.SetDirection(ui.LeftToRight)
	mod.wtWS.Tab = winTweakTabOverview
	uikit.BumpUI()
	tt.Frame()

	i18n.SetActive("ar")
	h.locale = "ar"
	tt.SetLocale("ar")
	tt.SetDirection(ui.RightToLeft)
	mod.wtWS.Tab = winTweakTabDefender
	uikit.BumpUI()
	tt.Frame()

	mod.OnLeave()
	if err := mod.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown err: %v", err)
	}
}

func TestWinTweakUIImportBoundaryAndNoHardcodedCJK(t *testing.T) {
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
			p, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(p, "agent_deck/internal/workbench") || strings.HasPrefix(p, "agent_deck/internal/shell") {
				t.Errorf("%s imports forbidden package %q", name, p)
			}
			if strings.HasPrefix(p, "agent_deck/internal/modules/") && p != "agent_deck/internal/modules/win_tweak" {
				t.Errorf("%s imports sibling module %q", name, p)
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
