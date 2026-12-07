package ui

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	disklens "agent_deck/internal/modules/disk_lens"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubDiskHost struct {
	mu          sync.Mutex
	cfg         appcfg.Config
	layout      appcfg.DataLayout
	dataDir     string
	demo        bool
	query       string
	activeMod   host.ModuleID
	overlays    *host.OverlayStack
	events      *uistore.EventBus
	services    *host.ServiceStore
	saveCoord   *host.SaveCoordinator
	toasts      []host.ToastSpec
	lockSpecs   []host.FileLockSpec
	termReqs    []host.TerminalLaunchRequest
	copiedTexts []string
	saveCalls   int
	updateHook  func(func())
}

func newStubDiskHost(dataDir string, demo bool) *stubDiskHost {
	return &stubDiskHost{
		cfg:       appcfg.DefaultConfig(),
		dataDir:   dataDir,
		demo:      demo,
		activeMod: host.ModuleDisk,
		overlays:  &host.OverlayStack{},
		events:    uistore.NewEventBus(),
		services:  host.NewServiceStore(),
		saveCoord: host.NewSaveCoordinator(),
	}
}

func (h *stubDiskHost) ActiveModule() host.ModuleID { return h.activeMod }
func (h *stubDiskHost) Navigate(id host.ModuleID, _ any) {
	h.mu.Lock()
	h.activeMod = id
	h.mu.Unlock()
}
func (h *stubDiskHost) SetSidebarMode(string)    {}
func (h *stubDiskHost) Confirm(host.ConfirmSpec) {}
func (h *stubDiskHost) OpenFileLock(spec host.FileLockSpec) {
	h.mu.Lock()
	h.lockSpecs = append(h.lockSpecs, spec)
	h.mu.Unlock()
}
func (h *stubDiskHost) Toast(spec host.ToastSpec) {
	h.mu.Lock()
	h.toasts = append(h.toasts, spec)
	h.mu.Unlock()
}
func (h *stubDiskHost) Notify(host.NotificationSpec)                  {}
func (h *stubDiskHost) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *stubDiskHost) UpdateUI(fn func()) {
	if h.updateHook != nil {
		h.updateHook(fn)
		return
	}
	fn()
}
func (h *stubDiskHost) Config() appcfg.Config {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg
}
func (h *stubDiskHost) UpdateConfig(fn func(*appcfg.Config)) {
	h.mu.Lock()
	if fn != nil {
		fn(&h.cfg)
	}
	h.mu.Unlock()
}
func (h *stubDiskHost) SaveConfigAsync() {
	h.mu.Lock()
	h.saveCalls++
	h.mu.Unlock()
}
func (h *stubDiskHost) Layout() appcfg.DataLayout         { return h.layout }
func (h *stubDiskHost) DataDir() string                   { return h.dataDir }
func (h *stubDiskHost) SnapDir() string                   { return "" }
func (h *stubDiskHost) ConfigPath() string                { return "" }
func (h *stubDiskHost) Hub() *storage.Hub                 { return nil }
func (h *stubDiskHost) Writable() bool                    { return true }
func (h *stubDiskHost) IsDemo() bool                      { return h.demo }
func (h *stubDiskHost) IsDev() bool                       { return false }
func (h *stubDiskHost) DisableDesktop() bool              { return true }
func (h *stubDiskHost) IsRTL() bool                       { return false }
func (h *stubDiskHost) IsCJK() bool                       { return i18n.IsCJK(i18n.Active()) }
func (h *stubDiskHost) EffectiveLocale() string           { return i18n.Active() }
func (h *stubDiskHost) StartedAt() time.Time              { return time.Now() }
func (h *stubDiskHost) Query() string                     { return h.query }
func (h *stubDiskHost) SetQuery(q string)                 { h.query = q }
func (h *stubDiskHost) Window() *mygo.Window              { return nil }
func (h *stubDiskHost) Overlays() *host.OverlayStack      { return h.overlays }
func (h *stubDiskHost) Events() *uistore.EventBus         { return h.events }
func (h *stubDiskHost) Services() *host.ServiceStore      { return h.services }
func (h *stubDiskHost) SaveQueues() *host.SaveCoordinator { return h.saveCoord }
func (h *stubDiskHost) Terminal() host.TerminalPort {
	return host.TerminalPortFunc(func(req host.TerminalLaunchRequest) error {
		h.mu.Lock()
		h.termReqs = append(h.termReqs, req)
		h.mu.Unlock()
		return nil
	})
}
func (h *stubDiskHost) Editor() host.EditorPort { return nil }
func (h *stubDiskHost) CopyToClipboard(text string) {
	h.mu.Lock()
	h.copiedTexts = append(h.copiedTexts, text)
	h.mu.Unlock()
}
func (h *stubDiskHost) Environments() []envscan.Environment { return nil }
func (h *stubDiskHost) RefreshAll()                         {}
func (h *stubDiskHost) RecordChange(appcfg.ChangeRecord)    {}
func (h *stubDiskHost) RefreshChangeLogs()                  {}
func (h *stubDiskHost) ShowAndFocus()                       {}
func (h *stubDiskHost) RequestQuitForRelaunch()             {}

func newDemoDiskTester(t *testing.T, dark bool, w, h int) (*Module, *stubDiskHost, *ui.Tester) {
	t.Helper()
	stHost := newStubDiskHost(t.TempDir(), true)
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init demo failed: %v", err)
	}
	mod.RegisterOverlays(stHost.Overlays())
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	pal := uikit.PaletteFor(dark)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	var uiCtx *ui.Context
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		uiCtx = c
		c.SetTheme(theme)

		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Canvas)).Children(func() {
			mod.Render(pal)
		})
		stHost.Overlays().RenderAll(pal)
	}, float32(w), float32(h), ui.TesterOptions{Dark: dark})
	stHost.updateHook = func(fn func()) {
		if uiCtx != nil {
			uiCtx.Post(fn)
			return
		}
		fn()
	}
	tt.Frame()
	return mod, stHost, tt
}

func bumpAndFrame(tt *ui.Tester) {
	uikit.BumpUI()
	tt.Frame()
}

func TestDiskModuleViewsModalsOverlaysAndDemoFlow(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	mod, stHost, tt := newDemoDiskTester(t, false, 1280, 800)

	// 1. 校验 Feature 元数据、OverlayStack 注册数量与默认视图渲染
	if mod.ID() != host.ModuleDisk {
		t.Fatalf("ID() = %q, want %q", mod.ID(), host.ModuleDisk)
	}
	if stHost.Overlays().Len() != 6 {
		t.Fatalf("expected 6 disk overlays registered, got %d", stHost.Overlays().Len())
	}
	if len(mod.Commands()) < 5 {
		t.Fatalf("expected >= 5 disk commands, got %d", len(mod.Commands()))
	}
	if !tt.HasText(i18n.T("t_disk_title")) || !tt.HasText(i18n.T("t_disk_tab_tree")) {
		t.Fatal("expected disk module header and tree tab rendered")
	}
	if mod.diskWS.ActiveTree == nil || len(mod.diskWS.FlatRows) == 0 {
		t.Fatal("expected populated demo disk tree and flat rows")
	}

	// 2. 选中带归属说明的节点，验证底部操作栏、标注弹窗与 OverlayStack Escape 关闭
	var targetIdx uint32
	for _, r := range mod.diskWS.FlatRows {
		if mod.diskWS.ActiveTree.NodeAttr(r.NodeIdx) != nil {
			targetIdx = r.NodeIdx
			break
		}
	}
	if targetIdx == 0 {
		t.Fatal("expected at least one attributed row in demo tree")
	}
	mod.diskWS.SelectedNode = targetIdx
	bumpAndFrame(tt)
	if !tt.HasText(i18n.T("t_disk_action_tag")) || !tt.HasText(i18n.T("t_disk_action_copy_path")) {
		t.Fatal("expected selected row inspector bar with labeled buttons")
	}

	mod.OpenTagModal(targetIdx)
	bumpAndFrame(tt)
	if !stHost.Overlays().HasBlockingModal() || !tt.HasText(i18n.T("t_disk_tag_modal_title")) {
		t.Fatal("expected tag modal rendered via OverlayStack")
	}
	if !stHost.Overlays().HandleEscape() || mod.diskWS.TagModal.Open {
		t.Fatal("expected OverlayStack.HandleEscape to close tag modal")
	}
	tt.Frame()

	// 3. 验证多选、Shift 区间多选、祖先去重、右键保持选区与批量删除弹窗
	visibleIDs := mod.diskVisibleOrderIDs(mod.diskWS.ActiveTree)
	if len(visibleIDs) < 4 {
		t.Fatalf("expected >= 4 visible rows, got %d", len(visibleIDs))
	}
	mod.selectSingleDiskNode(visibleIDs[0])
	mod.selectDiskRowWithModifiers(visibleIDs[2], ui.Shift, visibleIDs)
	if mod.diskSelectedCount() != 3 {
		t.Fatalf("expected 3 items selected via Shift+Click, got %d", mod.diskSelectedCount())
	}
	mod.ensureDiskNodeSelectedForContextMenu(visibleIDs[1])
	if mod.diskSelectedCount() != 3 {
		t.Fatalf("expected context menu on selected row to preserve 3-item selection, got %d", mod.diskSelectedCount())
	}
	mod.clearDiskSelection()
	var parentDir, directChild uint32
	for _, r := range mod.diskWS.FlatRows {
		nd := mod.diskWS.ActiveTree.Nodes[r.NodeIdx]
		if nd.IsDir() && nd.FirstChild != 0 {
			parentDir = r.NodeIdx
			directChild = nd.FirstChild
			break
		}
	}
	if parentDir != 0 && directChild != 0 {
		mod.toggleDiskNodeSelection(parentDir)
		mod.toggleDiskNodeSelection(directChild)
		sum := mod.diskEffectiveSelection(mod.diskWS.ActiveTree)
		if len(sum.All) != 1 || sum.All[0] != parentDir {
			t.Fatalf("expected ancestor dedup to keep only parent %d, got %v", parentDir, sum.All)
		}
	}

	mod.clearDiskSelection()
	var delCandidates []uint32
	for _, id := range visibleIDs {
		if _, _, err := disklens.CheckDeleteSafety(mod.diskWS.ActiveTree, id); err == nil {
			delCandidates = append(delCandidates, id)
			if len(delCandidates) == 3 {
				break
			}
		}
	}
	if len(delCandidates) >= 2 {
		mod.toggleDiskNodeSelection(delCandidates[0])
		mod.toggleDiskNodeSelection(delCandidates[1])
		if len(mod.diskEffectiveSelection(mod.diskWS.ActiveTree).All) < 2 && len(delCandidates) >= 3 {
			mod.toggleDiskNodeSelection(delCandidates[2])
		}
		if len(mod.diskEffectiveSelection(mod.diskWS.ActiveTree).All) >= 2 {
			bumpAndFrame(tt)
			if !tt.HasText(i18n.T("t_disk_multi_btn_copy_paths")) || !tt.HasText(i18n.T("t_disk_multi_btn_clear")) {
				t.Fatal("expected bottom multi-select batch bar rendered")
			}
			mod.OpenDeleteSelectedModal(false)
			bumpAndFrame(tt)
			if !mod.diskWS.DeleteModal.Open || len(mod.diskWS.DeleteModal.Items) < 2 {
				t.Fatal("expected batch delete modal open with >= 2 items")
			}
			stHost.Overlays().HandleEscape()
			tt.Frame()
		}
	}
	mod.clearDiskSelection()

	// 4. 遍历全部 7 个分析子页签（含重复大文件 / 扩展名聚合 / 空间增长 Diff）
	for _, tab := range []int{1, 2, 3, 4, 5, 6} {
		mod.diskWS.SubTab = tab
		bumpAndFrame(tt)
	}
	if !tt.HasText(i18n.T("t_sysops_disk_growth_badge_new")) {
		t.Fatal("expected growth diff tab rendered with demo growth entries")
	}

	// 5. 主动查锁条与 host.OpenFileLock 联动验证
	mod.TriggerLockInspect(mod.diskWS.ActiveTree, false)
	bumpAndFrame(tt)
	if !mod.analytics.DiskLockPanelOpen || !tt.HasText(i18n.T("t_sysops_disk_lock_btn_inspect")) {
		t.Fatal("expected quick lock bar rendered")
	}
	mod.PickLockTarget(false)
	if len(stHost.lockSpecs) == 0 {
		t.Fatal("expected PickLockTarget to call host.OpenFileLock")
	}

	// 6. 切换 WSL 演示目标，验证 VHDX 压缩弹窗与终端端口调用
	mod.diskWS.SubTab = 0
	for _, tgt := range mod.diskWS.Targets {
		if tgt.Kind == disklens.TargetWSL {
			mod.selectDiskTarget(tgt, true)
			break
		}
	}
	bumpAndFrame(tt)
	if mod.diskWS.ActiveTree == nil || mod.diskWS.ActiveTree.VHDX == nil || mod.diskWS.ActiveTree.VHDX.ReclaimableBytes <= 0 {
		t.Fatal("expected WSL demo tree with VHDX reclaimable bytes")
	}
	mod.openDiskVHDXCompactModal()
	bumpAndFrame(tt)
	if !tt.HasText(i18n.T("t_disk_vhdx_modal_title")) {
		t.Fatal("expected VHDX compact modal visible")
	}
	mod.runDiskVHDXCompactInTerminal()
	bumpAndFrame(tt)
	if len(stHost.termReqs) == 0 || mod.diskWS.VHDXModal.Open {
		t.Fatal("expected VHDX compact to launch via host.Terminal().Open and close modal")
	}

	// 7. 规则库管理弹窗 + 本地化刷新
	mod.OpenRulesModal()
	bumpAndFrame(tt)
	if !tt.HasText(i18n.T("t_disk_rules_modal_title")) {
		t.Fatal("expected rules manager modal visible")
	}
	stHost.Overlays().HandleEscape()
	tt.Frame()

	i18n.SetActive("en")
	mod.RefreshDemoLocalizedData()
	bumpAndFrame(tt)
	if !tt.HasText(i18n.T("t_disk_title")) {
		t.Fatal("expected localized disk title after RefreshDemoLocalizedData")
	}
	i18n.SetActive("zh-Hans")
	mod.RefreshDemoLocalizedData()
	bumpAndFrame(tt)

	// 8. 未分析盘符秒开实时文件管理模式（新建文件夹 + 切回已分析缓存）
	unscanned := mod.diskWS.Targets[1]
	mod.selectDiskSidebarTarget(unscanned)
	bumpAndFrame(tt)
	if !mod.diskWS.BrowseMode || len(mod.diskWS.BrowseEntries) == 0 {
		t.Fatalf("expected unscanned target %s to open live file manager immediately", unscanned.Label)
	}
	if !tt.HasText(i18n.T("t_disk_browse_badge")) || !tt.HasText(i18n.T("t_disk_browse_btn_new_folder")) {
		t.Fatal("expected browse badge and new folder button")
	}
	mod.OpenNewFolderModal()
	mod.diskWS.NewFolderModal.NameDraft = "test_folder_demo"
	mod.confirmDiskNewFolderAsync()
	bumpAndFrame(tt)
	foundNew := false
	for _, e := range mod.diskWS.BrowseEntries {
		if e.Name == "test_folder_demo" {
			foundNew = true
			break
		}
	}
	if !foundNew {
		t.Fatal("expected newly created folder visible in browse entries")
	}
	mod.selectDiskSidebarTarget(mod.diskWS.Targets[0])
	bumpAndFrame(tt)
	if mod.diskWS.BrowseMode || mod.diskWS.ActiveTree == nil {
		t.Fatal("expected analyzed target C:\\ restored instantly from cache")
	}

	// 9. 校验 MyGo 1.0 响应式交互：真实按钮点击、双击展开、快捷键（Cmd+A / Esc / F2 / Enter）及零未追踪读/作用域内写
	if err := tt.Click(i18n.T("t_sysops_disk_tab_exts")); err != nil {
		t.Fatalf("click extensions tab failed: %v", err)
	}
	if mod.diskWS.SubTab != 5 {
		t.Fatalf("expected SubTab=5 after clicking extensions tab, got %d", mod.diskWS.SubTab)
	}
	if err := tt.Click(i18n.T("t_disk_tab_tree")); err != nil {
		t.Fatalf("click tree tab failed: %v", err)
	}
	if mod.diskWS.SubTab != 0 {
		t.Fatalf("expected SubTab=0 after clicking tree tab, got %d", mod.diskWS.SubTab)
	}
	var dirIdx uint32
	var dirName string
	for _, r := range mod.diskWS.FlatRows {
		if mod.diskWS.ActiveTree.Nodes[r.NodeIdx].IsDir() && r.HasChildren {
			dirIdx = r.NodeIdx
			dirName = mod.diskWS.ActiveTree.NodeName(r.NodeIdx)
			break
		}
	}
	if dirIdx != 0 {
		wasExpanded := mod.diskWS.Expanded[dirIdx]
		if err := tt.Click(dirName); err != nil {
			t.Fatalf("first click on tree dir %q failed: %v", dirName, err)
		}
		if !mod.isDiskNodeSelected(dirIdx) {
			t.Fatalf("expected tree dir %q selected after click", dirName)
		}
		if err := tt.Click(dirName); err != nil {
			t.Fatalf("second click (double-click) on tree dir %q failed: %v", dirName, err)
		}
		if mod.diskWS.Expanded[dirIdx] == wasExpanded {
			t.Fatalf("expected double-click on tree dir %q to toggle expanded state", dirName)
		}
	}
	tt.KeyPress(ui.Cmd, ui.KeyA)
	if mod.diskSelectedCount() == 0 {
		t.Fatal("expected Cmd+A shortcut to select all visible disk rows")
	}
	tt.KeyPress(0, ui.KeyEscape)
	if mod.diskSelectedCount() != 0 {
		t.Fatalf("expected Escape shortcut to clear disk selection, got %d", mod.diskSelectedCount())
	}
	// 单选非系统保护项后按 F2 打开重命名弹窗，按 Esc 关闭
	for _, r := range mod.diskWS.FlatRows {
		if _, _, err := disklens.CheckDeleteSafety(mod.diskWS.ActiveTree, r.NodeIdx); err == nil {
			mod.selectSingleDiskNode(r.NodeIdx)
			bumpAndFrame(tt)
			tt.KeyPress(0, ui.KeyF2)
			if !mod.diskWS.RenameModal.Open {
				t.Fatal("expected F2 shortcut to open rename modal")
			}
			stHost.Overlays().HandleEscape()
			tt.Frame()
			if mod.diskWS.RenameModal.Open {
				t.Fatal("expected Escape to close rename modal")
			}
			break
		}
	}
	// 点击侧栏未分析盘符切至实时浏览模式
	if err := tt.Click(unscanned.Label); err != nil {
		t.Fatalf("click sidebar target %q failed: %v", unscanned.Label, err)
	}
	if !mod.diskWS.BrowseMode || mod.diskWS.SelectedTargetID != unscanned.ID {
		t.Fatalf("expected clicking sidebar %q to switch into browse mode", unscanned.Label)
	}
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("unexpected untracked signal reads in disk_lens UI: %v", untracked)
	}
	if owned := tt.OwnedWrites(); len(owned) > 0 {
		t.Fatalf("unexpected writes in owned scope in disk_lens UI: %v", owned)
	}
	if static := tt.StaticEffects(); len(static) > 0 {
		t.Fatalf("unexpected static effects in disk_lens UI: %v", static)
	}
}

func TestDiskRegressionCacheSelectionAndTargetLocks(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	// 1. 删除扫描根目录使对应缓存失效
	mod, stHost, tt := newDemoDiskTester(t, false, 1280, 800)
	tgt := disklens.ScanTarget{ID: "folder:data", Kind: disklens.TargetFolder, Path: `D:\data`}
	tr := disklens.NewScanTree(tgt, disklens.EngineWalk, 16)
	tr.AddChild(0, "saved", 0, 0, 123, 123)
	tr.Finalize()
	mod.diskWS.AnalyzedTrees[tgt.ID] = tr
	mod.syncAnalyzedCacheAfterDeleteLocked(disklens.ScanTarget{Kind: disklens.TargetDrive, Path: `D:\`}, []string{`D:\data`})
	if cache := mod.diskWS.AnalyzedTrees[tgt.ID]; cache != nil && cache.Nodes[0].AllocSize > 0 {
		t.Errorf("deleted scan root retains live cached children: root=%s alloc=%d", cache.RootPrefix, cache.Nodes[0].AllocSize)
	}

	// 2. 重命名嵌套缓存根保持分析结果不丢失，删除后回退父目录浏览
	nestedTgt := disklens.ScanTarget{ID: `folder:d:\data\nested`, Kind: disklens.TargetFolder, Path: `D:\data\nested`}
	nestedTr := disklens.NewScanTree(nestedTgt, disklens.EngineWalk, 16)
	nestedTr.AddChild(0, "saved", 0, 0, 99, 99)
	nestedTr.Finalize()
	mod.diskWS.AnalyzedTrees[nestedTgt.ID] = nestedTr
	mod.diskWS.Targets = append(mod.diskWS.Targets, nestedTgt)
	mod.diskWS.ActiveTree = nestedTr
	mod.diskWS.SelectedTargetID = nestedTgt.ID
	mod.syncAnalyzedCacheAfterRenameLocked(disklens.ScanTarget{Kind: disklens.TargetDrive, Path: `D:\`}, `D:\data`, "renamed")
	if nestedTr.FullPath(1) != `D:\renamed\nested\saved` || nestedTr.Nodes[0].AllocSize != 99 || mod.diskWS.AnalyzedTrees[nestedTr.Target.ID] != nestedTr || mod.diskWS.SelectedTargetID != nestedTr.Target.ID {
		t.Fatalf("rename lost cached result: target=%+v path=%s", nestedTr.Target, nestedTr.FullPath(1))
	}
	mod.syncAnalyzedCacheAfterDeleteLocked(disklens.ScanTarget{Kind: disklens.TargetDrive, Path: `D:\`}, []string{`D:\renamed`})
	if mod.diskWS.AnalyzedTrees[nestedTr.Target.ID] != nil || !mod.diskWS.BrowseMode || mod.diskWS.BrowsePath != `D:\` {
		t.Fatalf("deleted cached root did not return to parent: mode=%v path=%s", mod.diskWS.BrowseMode, mod.diskWS.BrowsePath)
	}

	// 3. 原生重命名弹窗严格锁定源树，不污染当前切换后的 ActiveTree
	ta := disklens.ScanTarget{ID: "a", Kind: disklens.TargetDrive, Path: `A:\`}
	tb := disklens.ScanTarget{ID: "b", Kind: disklens.TargetDrive, Path: `B:\`}
	a := disklens.NewScanTree(ta, disklens.EngineWalk, 16)
	ai := a.AddChild(0, "source", 0, 0, 1, 1)
	a.Finalize()
	b := disklens.NewScanTree(tb, disklens.EngineWalk, 16)
	bi := b.AddChild(0, "unrelated", 0, 0, 1, 1)
	b.Finalize()
	mod.diskWS.AnalyzedTrees = map[string]*disklens.ScanTree{"a": a, "b": b}
	mod.diskWS.ActiveTree = b
	mod.OpenRenameModal(ta, a.FullPath(ai), a.NodeName(ai), false, ai)
	mod.diskWS.RenameModal.NameDraft = "renamed"
	mod.confirmDiskRenameAsync()
	if b.NodeName(bi) != "unrelated" {
		t.Errorf("rename callback mutated wrong tree: %s", b.FullPath(bi))
	}

	// 4. 删除弹窗打开期间切换 ActiveTree，严禁误删新树
	wslA := disklens.ScanTarget{ID: "wsl:ubuntu-a", Kind: disklens.TargetWSL, Distro: "Ubuntu-A", Label: "WSL · Ubuntu-A", Path: "/"}
	wslB := disklens.ScanTarget{ID: "wsl:ubuntu-b", Kind: disklens.TargetWSL, Distro: "Ubuntu-B", Label: "WSL · Ubuntu-B", Path: "/"}
	treeA := disklens.NewScanTree(wslA, disklens.EngineWSLHelper, 8)
	homeA := treeA.AddChild(0, "home", disklens.FlagDir, 100, 0, 0)
	userA := treeA.AddChild(homeA, "u", disklens.FlagDir, 100, 0, 0)
	projA := treeA.AddChild(userA, "proj", disklens.FlagDir, 100, 0, 0)
	treeA.AddChild(projA, "data.bin", 0, 100, 50<<20, 50<<20)
	treeA.Finalize()
	treeB := disklens.NewScanTree(wslB, disklens.EngineWSLHelper, 8)
	homeB := treeB.AddChild(0, "home", disklens.FlagDir, 100, 0, 0)
	userB := treeB.AddChild(homeB, "u", disklens.FlagDir, 100, 0, 0)
	projB := treeB.AddChild(userB, "proj", disklens.FlagDir, 100, 0, 0)
	treeB.AddChild(projB, "data.bin", 0, 100, 80<<20, 80<<20)
	treeB.Finalize()
	mod.diskWS.AnalyzedTrees[wslA.ID] = treeA
	mod.diskWS.AnalyzedTrees[wslB.ID] = treeB
	mod.diskWS.ActiveTree = treeA
	mod.diskWS.BrowseMode = false
	mod.OpenDeleteModal(projA, true)
	mod.diskWS.ActiveTree = treeB
	mod.confirmDiskDeleteAsync()
	if !treeA.Nodes[projA].IsDeleted() || treeB.Nodes[projB].IsDeleted() {
		t.Fatal("delete modal failed to lock onto original source tree")
	}

	// 5. 容量刷新同步更新 VHDX 摘要
	vhdxTgt := disklens.ScanTarget{ID: "wsl:fixture", Kind: disklens.TargetWSL, Distro: "fixture", Path: "/", TotalBytes: 1000, UsedBytes: 200, FreeBytes: 700, VHDXPhysical: 300, VHDXPath: `D:\fixture.vhdx`}
	vhdxTr := disklens.NewScanTree(vhdxTgt, disklens.EngineWSLHelper, 16)
	vhdxTr.VHDX = &disklens.VHDXSummary{}
	vhdxTr.Finalize()
	mod.diskWS.AnalyzedTrees[vhdxTgt.ID] = vhdxTr
	vhdxTgt.UsedBytes, vhdxTgt.FreeBytes = 100, 800
	mod.syncDiskTargetCapacityLocked(vhdxTgt)
	if vhdxTr.VHDX.LogicalUsedBytes != 100 || vhdxTr.VHDX.ReclaimableBytes != 200 || vhdxTr.VHDX.WSLFreeBytes != 800 {
		t.Fatalf("stale VHDX after capacity refresh: %+v", vhdxTr.VHDX)
	}

	// 6. 目录异步加载开始立即清空旧 BrowseEntries；StopScan 递增 ScanSeq
	stHost.demo = false
	mod.diskWS.BrowseMode = true
	mod.diskWS.BrowseEntries = []disklens.BrowseEntry{{Name: "stale.txt", FullPath: `Z:\stale.txt`}}
	mod.openDiskBrowseDir(disklens.ScanTarget{ID: "drive:z:", Kind: disklens.TargetDrive, Path: `Z:\`}, `Z:\__agentdeck_nonexistent_dir__`)
	if !mod.diskWS.BrowseLoading || len(mod.diskWS.BrowseEntries) != 0 {
		t.Fatalf("expected BrowseLoading=true and stale BrowseEntries cleared, loading=%v len=%d", mod.diskWS.BrowseLoading, len(mod.diskWS.BrowseEntries))
	}
	mod.diskWS.BrowseSeq++
	mod.diskWS.BrowseLoading = false
	stHost.demo = true

	seqBefore := mod.diskWS.ScanSeq
	mod.StopScan()
	if mod.diskWS.ScanSeq != seqBefore+1 {
		t.Fatalf("expected ScanSeq incremented from %d to %d, got %d", seqBefore, seqBefore+1, mod.diskWS.ScanSeq)
	}

	// 7. 跨目录多选检测缓存与删除失效
	crossMod := New()
	crossTr := disklens.NewScanTree(disklens.ScanTarget{Kind: disklens.TargetDrive, Path: `C:\`}, disklens.EngineWalk, 16)
	p := crossTr.AddChild(0, "p", disklens.FlagDir, 0, 0, 0)
	q := crossTr.AddChild(0, "q", disklens.FlagDir, 0, 0, 0)
	x := crossTr.AddChild(p, "x", 0, 0, 1, 1)
	y := crossTr.AddChild(p, "y", 0, 0, 1, 1)
	z := crossTr.AddChild(q, "z", 0, 0, 1, 1)
	crossTr.Finalize()
	crossMod.diskWS.ActiveTree = crossTr
	crossMod.selectSingleDiskNode(x)
	crossMod.toggleDiskNodeSelection(y)
	if crossMod.isDiskTreeSelectionCrossDir(crossTr, x) {
		t.Fatal("siblings detected as cross directory")
	}
	crossMod.toggleDiskNodeSelection(y)
	crossMod.toggleDiskNodeSelection(z)
	if !crossMod.isDiskTreeSelectionCrossDir(crossTr, x) {
		t.Fatal("stale same-directory cache")
	}
	crossTr.MarkDeleted(z)
	if crossMod.isDiskTreeSelectionCrossDir(crossTr, x) {
		t.Fatal("deleted node retained in cross-directory cache")
	}

	// 8. 选区摘要零分配缓存校验 + 根刷新不复用旧节点 ID + 2500 项全选不截断
	cacheMod := New()
	cacheTr := disklens.NewScanTree(disklens.ScanTarget{Kind: disklens.TargetFolder, Path: `D:\fixture`}, disklens.EngineWalk, 16)
	nx := cacheTr.AddChild(0, "x", 0, 0, 10, 10)
	ny := cacheTr.AddChild(0, "y", 0, 0, 20, 20)
	cacheTr.Finalize()
	cacheMod.diskWS.ActiveTree = cacheTr
	cacheMod.selectSingleDiskNode(nx)
	cacheMod.toggleDiskNodeSelection(ny)
	sum := cacheMod.diskEffectiveSelection(cacheTr)
	if sum.TotalBytes != 30 || len(sum.All) != 2 || sum.All[0] != ny {
		t.Fatalf("unexpected initial selection: %+v", sum)
	}
	if allocs := testing.AllocsPerRun(100, func() { cacheMod.diskEffectiveSelection(cacheTr) }); allocs != 0 {
		t.Fatalf("unchanged selection allocated per frame: %f", allocs)
	}
	cacheMod.toggleDiskSort(disklens.SortByName)
	if sum = cacheMod.diskEffectiveSelection(cacheTr); sum.All[0] != nx {
		t.Fatalf("selection order did not follow visible rows: %+v", sum)
	}
	cacheTr.MarkDeleted(ny)
	if sum = cacheMod.diskEffectiveSelection(cacheTr); len(sum.All) != 1 || sum.TotalBytes != 10 {
		t.Fatalf("deleted selection retained stale bytes: %+v", sum)
	}

	rrMod := New()
	rrTarget := disklens.ScanTarget{Kind: disklens.TargetFolder, Path: `D:\fixture`}
	rrTr := disklens.NewScanTree(rrTarget, disklens.EngineWalk, 16)
	selDir := rrTr.AddChild(0, "selected", disklens.FlagDir, 0, 0, 0)
	rrTr.Finalize()
	rrMod.diskWS.ActiveTree = rrTr
	rrMod.diskWS.DrillRoot = selDir
	rrMod.selectSingleDiskNode(selDir)
	fresh := disklens.NewScanTree(rrTarget, disklens.EngineWalk, 16)
	fresh.AddChild(0, "unrelated", disklens.FlagDir, 0, 0, 0)
	newSel := fresh.AddChild(0, "selected", disklens.FlagDir, 0, 0, 0)
	fresh.Finalize()
	rrMod.replaceDiskSubtreeLocked(rrTr, 0, fresh)
	if rrMod.diskSelectedCount() != 0 || rrMod.diskWS.DrillRoot != newSel {
		t.Fatalf("root refresh reused old node IDs: selected=%d drill=%d", rrMod.diskSelectedCount(), rrMod.diskWS.DrillRoot)
	}

	many := make([]uint32, 2500)
	for i := range many {
		many[i] = uint32(i + 1)
	}
	rrMod.toggleDiskSelectAllVisible(many)
	if len(rrMod.diskWS.SelectedSet) != 2500 || !rrMod.isAllVisibleDiskSelected(many) {
		t.Fatalf("expected all 2500 rows selected without cap, got %d", len(rrMod.diskWS.SelectedSet))
	}
	rrMod.toggleDiskSelectAllVisible(many)
	if len(rrMod.diskWS.SelectedSet) != 0 {
		t.Fatalf("expected second toggle to clear all 2500 selections, got %d", len(rrMod.diskWS.SelectedSet))
	}
	_ = tt
}

func TestDiskLensUILayerBoundaryAndNoHardcodedCJK(t *testing.T) {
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
			if strings.HasPrefix(pathVal, "agent_deck/internal/modules/") &&
				pathVal != "agent_deck/internal/modules/disk_lens" {
				t.Errorf("%s imports sibling module package %q", name, pathVal)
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

func TestDiskLensAsyncSearchLatestWinsAndCancel(t *testing.T) {
	stHost := newStubDiskHost(t.TempDir(), true)
	appliedCh := make(chan func(), 16)
	stHost.updateHook = func(fn func()) {
		appliedCh <- fn
	}

	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}

	// Rapidly change query twice -> latest-wins should deliver only the final "kb5048667" search
	stHost.SetQuery("docker")
	mod.ensureDiskFlatRows()
	stHost.SetQuery("kb5048667")
	mod.ensureDiskFlatRows()

	deadline := time.After(3 * time.Second)
	for mod.diskWS.FlatSearching {
		select {
		case fn := <-appliedCh:
			fn()
		case <-deadline:
			t.Fatal("timed out waiting for async latest-wins flat search")
		}
	}
	if len(mod.diskWS.FlatRows) != 1 {
		t.Fatalf("expected async search for 'kb5048667' to produce 1 match, got %d", len(mod.diskWS.FlatRows))
	}
	for _, r := range mod.diskWS.FlatRows {
		name := strings.ToLower(mod.diskWS.ActiveTree.FullPath(r.NodeIdx))
		if !strings.Contains(name, "kb5048667") {
			t.Fatalf("unexpected non-kb5048667 row %q in latest-wins result", name)
		}
	}

	// Clearing query reverts to synchronous unfiltered tree flatten immediately
	stHost.SetQuery("")
	rows := mod.ensureDiskFlatRows()
	if mod.diskWS.FlatSearching || len(rows) == 0 {
		t.Fatalf("expected immediate synchronous unfiltered rows after clearing query, searching=%v len=%d", mod.diskWS.FlatSearching, len(rows))
	}

	if err := mod.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

func TestDiskLensModalEnterExitGPUAnimation(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	mod, stHost, tt := newDemoDiskTester(t, false, 1280, 800)
	tt.Advance(2 * time.Second)
	if tt.Animating() {
		t.Fatal("expected idle state with Animating() == false before opening modal")
	}

	// Open Rules modal -> direct ui.Overlay children (backdrop + wrap) must start GPU Enter animation.
	mod.OpenRulesModal()
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected Animating() == true when opening disk rules modal (Enter animation)")
	}
	tt.Advance(2 * time.Second)
	if tt.Animating() {
		t.Fatal("expected Enter animation to settle after 2s")
	}

	// Close Rules modal -> leaveLayer must start GPU Exit animation on direct ui.Overlay children.
	if !stHost.Overlays().HandleEscape() || mod.diskWS.RulesModal.Open {
		t.Fatal("expected Escape to close disk rules modal")
	}
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected Animating() == true when closing disk rules modal (Exit animation)")
	}
	tt.Advance(2 * time.Second)
	if tt.Animating() {
		t.Fatal("expected Exit animation to settle after 2s")
	}
	if tt.HasText(i18n.T("t_disk_rules_modal_title")) {
		t.Fatal("expected rules modal fully removed after Exit animation settles")
	}
}
