package ui

import (
	"context"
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
	if rrMod.diskSelectedCount() != 1 || rrMod.diskWS.SelectedNode != newSel || rrMod.diskWS.DrillRoot != newSel || rrMod.diskWS.SelectedSet[selDir] {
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

func TestDiskDuplicatesCacheInvalidatesAcrossRescanSameTargetAndRevision(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	root := t.TempDir()
	target := disklens.ScanTarget{ID: "folder:rescan_same", Kind: disklens.TargetFolder, Path: root, Label: "RescanDir"}

	// Tree 1: node 1 = dup_a.bin, node 2 = dup_b.bin, node 3 = precious.db (Revision == 1)
	tree1 := disklens.NewScanTree(target, disklens.EngineWalk, 16)
	idxDupA1 := tree1.AddChild(0, "dup_a.bin", 0, 1700000100, 2<<20, 2<<20)
	idxDupB1 := tree1.AddChild(0, "dup_b.bin", 0, 1700000100, 2<<20, 2<<20)
	_ = tree1.AddChild(0, "precious.db", 0, 1700000200, 5<<20, 5<<20)
	tree1.Finalize()

	// Tree 2: 相同 Target.ID 与相同局部 Revision(1)，但节点顺序重排：node 1 = precious.db, node 2 = dup_b.bin, node 3 = dup_a.bin
	tree2 := disklens.NewScanTree(target, disklens.EngineWalk, 16)
	idxPrecious2 := tree2.AddChild(0, "precious.db", 0, 1700000200, 5<<20, 5<<20)
	idxDupB2 := tree2.AddChild(0, "dup_b.bin", 0, 1700000100, 2<<20, 2<<20)
	idxDupA2 := tree2.AddChild(0, "dup_a.bin", 0, 1700000100, 2<<20, 2<<20)
	tree2.Finalize()

	if tree1.Target.ID != tree2.Target.ID || tree1.Revision != tree2.Revision {
		t.Fatalf("fixture must share Target.ID and Revision: (%q,%d) vs (%q,%d)", tree1.Target.ID, tree1.Revision, tree2.Target.ID, tree2.Revision)
	}
	if idxDupA1 != idxPrecious2 {
		t.Fatalf("fixture must collide index 1 between old dup_a.bin (%d) and new precious.db (%d)", idxDupA1, idxPrecious2)
	}

	uiCh := make(chan func(), 32)
	h := newStubDiskHost(t.TempDir(), false)
	h.updateHook = func(fn func()) { uiCh <- fn }
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer mod.Shutdown(context.Background())

	drainUntil := func(cond func() bool) {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for !cond() {
			select {
			case fn := <-uiCh:
				fn()
			case <-deadline:
				t.Fatal("timed out waiting for disk analytics UI callback")
			}
		}
	}

	scanCalls := 0
	mod.analytics.findDuplicatesFn = func(_ context.Context, tr *disklens.ScanTree, _ int64, _ int) ([]disklens.DuplicateGroup, error) {
		scanCalls++
		if tr == tree1 {
			return []disklens.DuplicateGroup{{
				Hash:        "aaaa1111bbbb2222",
				SizeBytes:   2 << 20,
				WastedBytes: 2 << 20,
				Files: []disklens.DuplicateFile{
					{NodeIdx: idxDupA1, Path: tr.FullPath(idxDupA1), Name: "dup_a.bin", SizeBytes: 2 << 20, AllocSize: 2 << 20, ModTime: 1700000100},
					{NodeIdx: idxDupB1, Path: tr.FullPath(idxDupB1), Name: "dup_b.bin", SizeBytes: 2 << 20, AllocSize: 2 << 20, ModTime: 1700000100},
				},
			}}, nil
		}
		return []disklens.DuplicateGroup{{
			Hash:        "aaaa1111bbbb2222",
			SizeBytes:   2 << 20,
			WastedBytes: 2 << 20,
			Files: []disklens.DuplicateFile{
				{NodeIdx: idxDupA2, Path: tr.FullPath(idxDupA2), Name: "dup_a.bin", SizeBytes: 2 << 20, AllocSize: 2 << 20, ModTime: 1700000100},
				{NodeIdx: idxDupB2, Path: tr.FullPath(idxDupB2), Name: "dup_b.bin", SizeBytes: 2 << 20, AllocSize: 2 << 20, ModTime: 1700000100},
			},
		}}, nil
	}

	// 1. 首次在 tree1 上查重成功并可安全定位/打开删除弹窗
	mod.setActiveDiskTreeLocked(tree1)
	gen1 := mod.diskWS.ScanGen
	mod.ensureDiskDuplicatesLoaded(tree1)
	drainUntil(func() bool { return mod.analytics.DiskDupScanned && !mod.analytics.DiskDupScanning })
	if scanCalls != 1 || len(mod.analytics.DiskDupGroups) != 1 {
		t.Fatalf("expected 1 duplicate scan group on tree1, calls=%d groups=%d", scanCalls, len(mod.analytics.DiskDupGroups))
	}
	oldDupEntry := mod.analytics.DiskDupGroups[0].Files[0]
	if oldDupEntry.NodeIdx != idxDupA1 {
		t.Fatalf("expected oldDupEntry idx=%d, got %d", idxDupA1, oldDupEntry.NodeIdx)
	}
	if !mod.LocateDuplicateFile(tree1, tree1.ScanGen, gen1, oldDupEntry) || mod.diskWS.SelectedNode != idxDupA1 {
		t.Fatalf("expected valid locate on tree1, selected=%d", mod.diskWS.SelectedNode)
	}
	if !mod.OpenDuplicateDeleteModal(tree1, tree1.ScanGen, gen1, oldDupEntry, false) || !mod.diskWS.DeleteModal.Open || mod.diskWS.DeleteModal.Items[0].Path != tree1.FullPath(idxDupA1) {
		t.Fatalf("expected valid delete modal for dup_a.bin on tree1, got %+v", mod.diskWS.DeleteModal)
	}
	mod.diskWS.DeleteModal.Open = false
	mod.clearDiskSelection()

	// 2. 重扫同一目录得到相同 Target.ID、相同 Revision 但不同节点顺序的 tree2：旧查重缓存立即失效
	mod.setActiveDiskTreeLocked(tree2)
	if mod.diskWS.ScanGen <= gen1 {
		t.Fatalf("expected workspace ScanGen to increment on tree replacement: before=%d after=%d", gen1, mod.diskWS.ScanGen)
	}
	if mod.analytics.DiskDupScanned || len(mod.analytics.DiskDupGroups) != 0 {
		t.Fatalf("expected old duplicate cache invalidated immediately on rescan, scanned=%v groups=%d", mod.analytics.DiskDupScanned, len(mod.analytics.DiskDupGroups))
	}

	// 3. 持有旧树/旧代次的旧查重条目尝试定位、查锁或打开回收弹窗时必须被安全拒绝，绝不命中新树的 precious.db
	if mod.LocateDuplicateFile(tree1, tree1.ScanGen, gen1, oldDupEntry) {
		t.Fatal("stale duplicate reference from tree1 must not locate node in tree2")
	}
	if mod.diskWS.SelectedNode != 0 {
		t.Fatalf("stale locate mutated SelectedNode to %d (%s)", mod.diskWS.SelectedNode, tree2.FullPath(mod.diskWS.SelectedNode))
	}
	if mod.InspectDuplicateFileLock(tree1, tree1.ScanGen, gen1, oldDupEntry) || len(h.lockSpecs) != 0 {
		t.Fatal("stale duplicate reference must not open file lock inspection")
	}
	if mod.OpenDuplicateDeleteModal(tree1, tree1.ScanGen, gen1, oldDupEntry, false) || mod.diskWS.DeleteModal.Open {
		t.Fatalf("stale duplicate reference must not open delete modal for precious.db: %+v", mod.diskWS.DeleteModal)
	}

	// 4. 即使直接篡改 ActiveTree 绕过 setActiveDiskTreeLocked，换树仍因 ScanGen + 指针身份自动失效，且路径复核拦截错位下标
	mod.ensureDiskDuplicatesLoaded(tree2)
	drainUntil(func() bool { return mod.analytics.DiskDupScanned && !mod.analytics.DiskDupScanning })
	if scanCalls != 2 {
		t.Fatalf("expected second duplicate scan for tree2, got %d", scanCalls)
	}
	// 用新树/新代次但传入旧下标条目（NodeIdx=1，在 tree2 上是 precious.db 而非 dup_a.bin），路径复核必须拒绝
	if mod.OpenDuplicateDeleteModal(tree2, tree2.ScanGen, mod.diskWS.ScanGen, oldDupEntry, false) || mod.diskWS.DeleteModal.Open {
		t.Fatal("mismatched path at same index must be rejected even with current scanGen")
	}

	// 5. 直接换入第 3 棵同 ID/同 Revision 树（不经过 setActiveDiskTreeLocked）时，duplicateCacheMatchesTree 自动判失效并触发重扫
	tree3 := disklens.NewScanTree(target, disklens.EngineWalk, 16)
	tree3.AddChild(0, "precious.db", 0, 1700000200, 5<<20, 5<<20)
	tree3.AddChild(0, "dup_b.bin", 0, 1700000100, 2<<20, 2<<20)
	tree3.AddChild(0, "dup_a.bin", 0, 1700000100, 2<<20, 2<<20)
	tree3.Finalize()
	mod.diskWS.ActiveTree = tree3
	if mod.duplicateCacheMatchesTree(tree3) {
		t.Fatal("duplicate cache must not match a newly constructed ScanTree with same Target.ID and Revision")
	}
	mod.ensureDiskDuplicatesLoaded(tree3)
	drainUntil(func() bool { return mod.analytics.DiskDupScanned && !mod.analytics.DiskDupScanning })
	if scanCalls != 3 {
		t.Fatalf("expected rescan triggered for tree3, got scanCalls=%d", scanCalls)
	}

	// 6. 验证异步查重在途期间换树，迟到的旧查重回调被安全丢弃
	releaseSlow := make(chan struct{})
	startedSlow := make(chan struct{})
	mod.analytics.findDuplicatesFn = func(_ context.Context, tr *disklens.ScanTree, _ int64, _ int) ([]disklens.DuplicateGroup, error) {
		close(startedSlow)
		<-releaseSlow
		return []disklens.DuplicateGroup{{
			Hash:  "stale-in-flight",
			Files: []disklens.DuplicateFile{{NodeIdx: idxDupA2, Path: tr.FullPath(idxDupA2)}},
		}}, nil
	}
	mod.RunDuplicateScanAsync(tree3)
	<-startedSlow
	mod.setActiveDiskTreeLocked(tree1)
	close(releaseSlow)
	// 给后台 goroutine 一点时间把过期回调投递到 uiCh（或被 LatestRunner 取消），然后排空 uiCh
	time.Sleep(30 * time.Millisecond)
	for {
		select {
		case fn := <-uiCh:
			fn()
		default:
			goto doneDrain
		}
	}
doneDrain:
	if len(mod.analytics.DiskDupGroups) != 0 {
		t.Fatalf("stale in-flight duplicate callback overwrote new active tree state: %+v", mod.analytics.DiskDupGroups)
	}
}

func waitDeleteVerification(t *testing.T, mod *Module, uiCh <-chan func()) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for !mod.diskWS.DeleteModal.IdentitiesReady {
		if !mod.diskWS.DeleteModal.Open {
			t.Fatal("verification lost the confirmation dialog")
		}
		select {
		case f := <-uiCh:
			f()
		case <-deadline:
			t.Fatal("verification did not finish")
		}
	}
}

func TestDiskBackgroundDeleteNonBlockingBannerAndModalBusyState(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	root := t.TempDir()
	delDir := filepath.Join(root, "to_delete")
	if err := os.MkdirAll(delDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		if err := os.WriteFile(filepath.Join(delDir, "f_"+strconv.Itoa(i)+".txt"), []byte("payload-data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	stHost := newStubDiskHost(t.TempDir(), false)
	uiCh := make(chan func(), 128)
	stHost.updateHook = func(fn func()) { uiCh <- fn }

	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.RegisterOverlays(stHost.Overlays())
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	target := disklens.TargetForFolder(root)
	tree := disklens.NewScanTree(target, disklens.EngineWalk, 64)
	dirIdx := tree.AddChild(0, "to_delete", disklens.FlagDir, time.Now().Unix(), 0, 0)
	for i := 0; i < 40; i++ {
		tree.AddChild(dirIdx, "f_"+strconv.Itoa(i)+".txt", 0, time.Now().Unix(), 12, 4096)
	}
	tree.Finalize()
	mod.diskWS.TargetsLoaded = true
	mod.diskWS.Targets = []disklens.ScanTarget{target}
	mod.diskWS.SelectedTargetID = target.ID
	mod.diskWS.AnalyzedTrees[target.ID] = tree
	mod.setActiveDiskTreeLocked(tree)
	mod.diskWS.BrowseMode = false
	mod.diskWS.FlatDirty = true

	pal := uikit.PaletteFor(false)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Canvas)).Children(func() {
			mod.Render(pal)
		})
		stHost.Overlays().RenderAll(pal)
	}, 1280, 800, ui.TesterOptions{Dark: false})
	tt.Frame()

	// 1. 打开永久删除弹窗 -> 点击确认后弹窗必须立刻关闭并进入非阻塞后台删除，顶栏出现进度条且模块亮 Loading
	mod.OpenDeleteModal(dirIdx, true)
	mod.modalRev.Bump()
	tt.Frame()
	if !tt.HasText(i18n.T("t_disk_del_verifying")) || tt.HasExactText(i18n.T("t_disk_del_confirm_perm")) {
		t.Fatal("must wait for verification")
	}
	mod.confirmDiskDeleteAsync()
	if !mod.diskWS.DeleteModal.Open || mod.diskWS.DeleteJob.Active {
		t.Fatal("early click started a deletion")
	}
	waitDeleteVerification(t, mod, uiCh)
	mod.modalRev.Bump()
	tt.Frame()
	if !mod.diskWS.DeleteModal.Open || !tt.HasText(i18n.T("t_disk_del_title_perm")) {
		t.Fatal("expected permanent delete dialog open")
	}

	mod.confirmDiskDeleteAsync()
	if mod.diskWS.DeleteModal.Open {
		t.Fatal("expected delete modal closed immediately after confirm (non-blocking background delete)")
	}
	if !mod.diskWS.DeleteJob.Active || !mod.Meta().Loading() {
		t.Fatal("expected DeleteJob.Active and module Meta().Loading() == true immediately after confirm")
	}
	tt.Frame()
	if !tt.HasText(i18n.T("t_disk_del_btn_cancel")) {
		t.Fatal("expected top background delete progress banner with cancel button rendered")
	}
	if len(tt.Untracked()) != 0 {
		t.Fatalf("expected zero untracked reads while rendering delete progress banner, got %v", tt.Untracked())
	}

	// 排空后台删除回调直至完成
	deadline := time.After(5 * time.Second)
	for mod.diskWS.DeleteJob.Active {
		select {
		case fn := <-uiCh:
			fn()
		case <-deadline:
			t.Fatal("timed out waiting for background delete job completion")
		}
	}
	tt.Frame()
	if _, err := os.Lstat(delDir); !os.IsNotExist(err) {
		t.Fatalf("expected deleted directory removed from disk, stat err = %v", err)
	}
	if !tree.Nodes[dirIdx].IsDeleted() {
		t.Fatal("expected source tree node marked deleted after background delete completes")
	}
	if mod.Meta().Loading() {
		t.Fatal("expected module Meta().Loading() == false after delete completes")
	}
	if tt.HasText(i18n.T("t_disk_del_btn_cancel")) {
		t.Fatal("expected top delete banner dismissed after completion")
	}

	// 2. 验证新建文件夹与重命名弹窗在 Busy 态时渲染明确的 Loading 提示（绝不无响应）
	mod.diskWS.NewFolderModal = diskNewFolderModalState{
		Open:      true,
		Target:    target,
		ParentDir: root,
		NameDraft: "demo_new",
		Busy:      true,
	}
	mod.modalRev.Bump()
	tt.Frame()
	if !tt.HasText(i18n.T("t_disk_modal_creating")) {
		t.Fatal("expected new folder modal to render busy creating indicator")
	}
	mod.diskWS.NewFolderModal.Open = false

	mod.diskWS.RenameModal = diskRenameModalState{
		Open:       true,
		Target:     target,
		TargetPath: filepath.Join(root, "a.txt"),
		OldName:    "a.txt",
		NameDraft:  "b.txt",
		Busy:       true,
	}
	mod.modalRev.Bump()
	tt.Frame()
	if !tt.HasText(i18n.T("t_disk_modal_renaming")) {
		t.Fatal("expected rename modal to render busy renaming indicator")
	}
	if len(tt.Untracked()) != 0 {
		t.Fatalf("expected zero untracked reads on busy modals, got %v", tt.Untracked())
	}
	mod.diskWS.RenameModal.Open = false
	mod.modalRev.Bump()
	tt.Frame()

	// 3. 验证删除排队去重与 CancelDiskDelete 立即切换取消态并清空排队
	mod.diskWS.DeleteJob = diskDeleteJobState{
		Active:     true,
		JobSeq:     99,
		Target:     target,
		Permanent:  true,
		Items:      []diskDeleteItem{{Path: filepath.Join(root, "active.bin"), Name: "active.bin"}},
		TotalBytes: 4096,
	}
	mod.diskWS.DeletePathLock = map[string]bool{
		diskDeletePathLockKey(target, filepath.Join(root, "active.bin")): true,
	}
	queuedPath := filepath.Join(root, "queued.bin")
	mod.diskWS.DeleteModal = diskDeleteModalState{
		IdentitiesReady: true,
		Open:            true,
		Target:          target,
		SourceTree:      tree,
		Permanent:       true,
		Items: []diskDeleteItem{
			{Path: filepath.Join(root, "active.bin"), Name: "active.bin"},
			{Path: queuedPath, Name: "queued.bin"},
		},
		TotalBytes: 2048,
	}
	mod.confirmDiskDeleteAsync()
	if len(mod.diskWS.DeleteQueue) != 1 || len(mod.diskWS.DeleteQueue[0].Items) != 1 || mod.diskWS.DeleteQueue[0].Items[0].Path != queuedPath {
		t.Fatalf("expected duplicate active path filtered and unique path enqueued, got %+v", mod.diskWS.DeleteQueue)
	}
	mod.headerRev.Bump()
	tt.Frame()
	if !tt.HasText(i18n.Tf("t_disk_del_bg_queued", i18n.Args{"count": 1})) {
		t.Fatal("expected queued batch badge rendered in top delete banner")
	}

	cancelCalled := false
	mod.diskWS.DeleteJob.Cancel = func() { cancelCalled = true }
	mod.CancelDiskDelete()
	if !cancelCalled || !mod.diskWS.DeleteJob.Cancelling || len(mod.diskWS.DeleteQueue) != 0 {
		t.Fatalf("CancelDiskDelete did not cancel active job and clear queue: called=%v cancelling=%v q=%d",
			cancelCalled, mod.diskWS.DeleteJob.Cancelling, len(mod.diskWS.DeleteQueue))
	}
	tt.Frame()
	if !tt.HasText(i18n.T("t_disk_del_bg_cancelling")) {
		t.Fatal("expected cancelling title rendered after CancelDiskDelete")
	}
	mod.diskWS.DeleteJob = diskDeleteJobState{}
	mod.diskWS.DeletePathLock = nil
	mod.headerRev.Bump()
	tt.Frame()
}

func TestDeleteQueueIdentityProtectionAndCancellingDrainAndShutdown(t *testing.T) {
	root := t.TempDir()
	// 1. 排队期间目标 B 被重命名并原位创建新文件 -> 必须保护新文件不被误删 (#1)
	dirA := filepath.Join(root, "dir_a")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 60; i++ {
		if err := os.WriteFile(filepath.Join(dirA, "a_"+strconv.Itoa(i)+".txt"), []byte("aaaa"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fileB := filepath.Join(root, "file_b.txt")
	if err := os.WriteFile(fileB, []byte("old-b"), 0o644); err != nil {
		t.Fatal(err)
	}

	stHost := newStubDiskHost(t.TempDir(), false)
	uiCh := make(chan func(), 256)
	stHost.updateHook = func(fn func()) { uiCh <- fn }

	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	target := disklens.TargetForFolder(root)
	tree := disklens.NewScanTree(target, disklens.EngineWalk, 128)
	idxA := tree.AddChild(0, "dir_a", disklens.FlagDir, time.Now().Unix(), 0, 0)
	for i := 0; i < 60; i++ {
		tree.AddChild(idxA, "a_"+strconv.Itoa(i)+".txt", 0, time.Now().Unix(), 4, 4096)
	}
	idxB := tree.AddChild(0, "file_b.txt", 0, time.Now().Unix(), 5, 4096)
	tree.Finalize()
	mod.diskWS.AnalyzedTrees[target.ID] = tree
	mod.setActiveDiskTreeLocked(tree)

	// Verify both before dispatch to hold A's completion in the UI queue.
	mod.OpenDeleteModal(idxB, true)
	waitDeleteVerification(t, mod, uiCh)
	readyB := mod.diskWS.DeleteModal
	mod.OpenDeleteModal(idxA, true)
	waitDeleteVerification(t, mod, uiCh)
	mod.confirmDiskDeleteAsync()
	mod.diskWS.DeleteModal = readyB
	mod.confirmDiskDeleteAsync()
	if len(mod.diskWS.DeleteQueue) != 1 {
		t.Fatalf("expected fileB queued behind dirA, got len=%d", len(mod.diskWS.DeleteQueue))
	}

	// 排队期间把 B 改名并在原路径写入新文件
	movedB := filepath.Join(root, "file_b_renamed.txt")
	if err := os.Rename(fileB, movedB); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("brand-new-unconfirmed"), 0o644); err != nil {
		t.Fatal(err)
	}

	drainUI := func(cond func() bool) {
		t.Helper()
		deadline := time.After(8 * time.Second)
		for cond() {
			select {
			case fn := <-uiCh:
				fn()
			case <-deadline:
				t.Fatal("timed out draining UI callbacks")
			}
		}
	}
	drainUI(func() bool { return mod.diskWS.DeleteJob.Active || len(mod.diskWS.DeleteQueue) > 0 })

	gotNew, err := os.ReadFile(fileB)
	if err != nil || string(gotNew) != "brand-new-unconfirmed" {
		t.Fatalf("new file at queued path B was deleted or corrupted: err=%v content=%q", err, string(gotNew))
	}
	if _, err := os.Stat(movedB); err != nil {
		t.Fatalf("renamed original B missing: %v", err)
	}

	// 2. 正在 Cancelling 期间提交新任务 C -> 旧任务结束后必须自动拉起 C，不得滞留隐藏队列 (#4)
	dirC1 := filepath.Join(root, "dir_c1")
	if err := os.MkdirAll(dirC1, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 80; i++ {
		if err := os.WriteFile(filepath.Join(dirC1, "x_"+strconv.Itoa(i)+".txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fileC2 := filepath.Join(root, "file_c2.txt")
	if err := os.WriteFile(fileC2, []byte("delete-me-after-cancel"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree2 := disklens.NewScanTree(target, disklens.EngineWalk, 128)
	idxC1 := tree2.AddChild(0, "dir_c1", disklens.FlagDir, time.Now().Unix(), 0, 0)
	idxC2 := tree2.AddChild(0, "file_c2.txt", 0, time.Now().Unix(), 22, 4096)
	tree2.Finalize()
	mod.diskWS.AnalyzedTrees[target.ID] = tree2
	mod.setActiveDiskTreeLocked(tree2)

	mod.OpenDeleteModal(idxC2, true)
	waitDeleteVerification(t, mod, uiCh)
	readyC2 := mod.diskWS.DeleteModal
	mod.OpenDeleteModal(idxC1, true)
	waitDeleteVerification(t, mod, uiCh)
	mod.confirmDiskDeleteAsync()
	mod.CancelDiskDelete()
	mod.diskWS.DeleteModal = readyC2
	mod.confirmDiskDeleteAsync()

	drainUI(func() bool { return mod.diskWS.DeleteJob.Active || len(mod.diskWS.DeleteQueue) > 0 })
	if len(mod.diskWS.DeleteQueue) != 0 || len(mod.diskWS.DeletePathLock) != 0 {
		t.Fatalf("hidden stranded queue after cancel: queue=%d locks=%d", len(mod.diskWS.DeleteQueue), len(mod.diskWS.DeletePathLock))
	}
	if _, err := os.Lstat(fileC2); !os.IsNotExist(err) {
		t.Fatalf("expected fileC2 submitted during Cancelling to be executed and deleted, stat err=%v", err)
	}

	// 3. Shutdown(ctx) 必须等待在途删除协程真正退出 (#7)
	dirS := filepath.Join(root, "dir_shutdown")
	if err := os.MkdirAll(dirS, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 120; i++ {
		if err := os.WriteFile(filepath.Join(dirS, "s_"+strconv.Itoa(i)+".txt"), []byte("s"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tree3 := disklens.NewScanTree(target, disklens.EngineWalk, 16)
	idxS := tree3.AddChild(0, "dir_shutdown", disklens.FlagDir, time.Now().Unix(), 0, 0)
	tree3.Finalize()
	mod.diskWS.AnalyzedTrees[target.ID] = tree3
	mod.setActiveDiskTreeLocked(tree3)

	mod.OpenDeleteModal(idxS, true)
	waitDeleteVerification(t, mod, uiCh)
	mod.confirmDiskDeleteAsync()
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()
	if err := mod.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown returned error: %v", err)
	}
	if mod.diskWS.DeleteJob.Active {
		t.Fatal("expected DeleteJob.Active == false after Shutdown completes")
	}
}

func TestDeleteBannerCancelButtonSurvivesProgressTickAndLongPathModalClickable(t *testing.T) {
	stHost := newStubDiskHost(t.TempDir(), true)
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	mod.RegisterOverlays(stHost.Overlays())
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	pal := uikit.PaletteFor(false)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Canvas)).Children(func() {
			mod.Render(pal)
		})
		stHost.Overlays().RenderAll(pal)
	}, 1080, 680, ui.TesterOptions{Dark: false})
	tt.Frame()

	// 1. 进度条持续刷新期间按住并松开「取消删除」按钮，取消回调必须 100% 触发 (#5)
	cancelFired := false
	mod.diskWS.DeleteJob = diskDeleteJobState{
		Active:        true,
		JobSeq:        7,
		Permanent:     true,
		Cancel:        func() { cancelFired = true },
		Items:         []diskDeleteItem{{Path: `D:\huge_dir`, Name: "huge_dir"}},
		TotalBytes:    10 << 30,
		TotalFilesEst: 100000,
		Progress: disklens.DeleteProgress{
			ItemsTotal:   1,
			FilesDeleted: 120,
			DirsDeleted:  3,
			BytesFreed:   10 << 20,
			CurrentPath:  `D:\huge_dir\a\b.dat`,
			Permanent:    true,
		},
	}
	mod.headerRev.Bump()
	tt.Frame()

	cancelRect, ok := tt.Find(i18n.T("t_disk_del_btn_cancel"))
	if !ok {
		t.Fatal("cancel button not found in delete banner")
	}
	pt := cancelRect.Center()
	tt.Press(pt, 0)

	// 在按下与松开之间模拟 6 次 65ms 进度刷新（文件数、字节数、当前路径与排队数均发生变化）
	for step := 1; step <= 6; step++ {
		mod.diskWS.DeleteJob.Progress.FilesDeleted += uint64(step * 450)
		mod.diskWS.DeleteJob.Progress.DirsDeleted += uint64(step * 5)
		mod.diskWS.DeleteJob.Progress.BytesFreed += int64(step) * (128 << 20)
		mod.diskWS.DeleteJob.Progress.CurrentPath = `D:\huge_dir\sub_` + strconv.Itoa(step) + `\deep_file_name.bin`
		mod.headerRev.Bump()
		tt.Frame()
	}

	tt.Release(pt)
	tt.Frame()
	if !cancelFired || !mod.diskWS.DeleteJob.Cancelling {
		t.Fatalf("cancel click was swallowed during progress ticks: cancelFired=%v cancelling=%v", cancelFired, mod.diskWS.DeleteJob.Cancelling)
	}
	if len(tt.Untracked()) != 0 {
		t.Fatalf("unexpected untracked reads during cancel banner ticks: %v", tt.Untracked())
	}
	mod.diskWS.DeleteJob = diskDeleteJobState{}
	mod.headerRev.Bump()
	tt.Frame()

	// 2. 2100 字符超长路径在 1080x680 窗口中确认按钮必须位于视口内且可点击确认 (#15)
	var longParts []string
	longParts = append(longParts, `D:\long_root`)
	for len(strings.Join(longParts, `\`)) < 2100 {
		longParts = append(longParts, "segment_very_long_folder_name_0123456789abcdef")
	}
	longPath := strings.Join(longParts, `\`) + `\target_file.bin`
	mod.diskWS.DeleteModal = diskDeleteModalState{
		IdentitiesReady: true,
		Open:            true,
		Target:          mod.diskWS.ActiveTree.Target,
		SourceTree:      mod.diskWS.ActiveTree,
		Permanent:       true,
		Items: []diskDeleteItem{{
			Path:      longPath,
			Name:      "target_file.bin",
			SizeBytes: 8 << 20,
			FileCount: 1,
		}},
		TotalBytes: 8 << 20,
		TotalFiles: 1,
	}
	mod.modalRev.Bump()
	tt.Frame()

	confirmRect, ok := tt.Find(i18n.T("t_disk_del_confirm_perm"))
	if !ok {
		t.Fatal("confirm button not found in long-path delete modal")
	}
	if confirmRect.Y < 0 || confirmRect.Y+confirmRect.H > 680 {
		t.Fatalf("confirm button pushed out of 1080x680 viewport: rect=%+v", confirmRect)
	}
	tt.ClickAt(confirmRect.Center())
	tt.Frame()
	if mod.diskWS.DeleteModal.Open {
		t.Fatal("clicking confirm button in long-path modal failed to close modal")
	}
	if len(tt.Untracked()) != 0 {
		t.Fatalf("unexpected untracked reads in long-path modal: %v", tt.Untracked())
	}
}

func TestDeleteCompletionPreservesSelectionSyncsBrowseRollsBackDrillRootAndRecycleUX(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "dir_a")
	dirB := filepath.Join(root, "dir_b")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirA, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileB := filepath.Join(dirB, "b.txt")
	if err := os.WriteFile(fileB, []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}

	stHost := newStubDiskHost(t.TempDir(), false)
	uiCh := make(chan func(), 256)
	stHost.updateHook = func(fn func()) { uiCh <- fn }
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	target := disklens.TargetForFolder(root)
	tree := disklens.NewScanTree(target, disklens.EngineWalk, 32)
	idxA := tree.AddChild(0, "dir_a", disklens.FlagDir, time.Now().Unix(), 0, 0)
	tree.AddChild(idxA, "a.txt", 0, time.Now().Unix(), 1, 4096)
	idxB := tree.AddChild(0, "dir_b", disklens.FlagDir, time.Now().Unix(), 0, 0)
	tree.AddChild(idxB, "b.txt", 0, time.Now().Unix(), 1, 4096)
	tree.Finalize()
	mod.diskWS.AnalyzedTrees[target.ID] = tree
	mod.setActiveDiskTreeLocked(tree)
	mod.diskWS.BrowseMode = false

	// 提交删除 dir_a；删除期间钻入 dir_a 并选中 dir_b，同时切换到浏览模式查看根目录 (#11, #12)
	mod.OpenDeleteModal(idxA, true)
	waitDeleteVerification(t, mod, uiCh)
	mod.confirmDiskDeleteAsync()
	mod.diskWS.DrillRoot = idxA
	mod.selectSingleDiskNode(idxB)
	mod.diskWS.BrowseMode = true
	mod.diskWS.BrowseTarget = target
	mod.diskWS.BrowsePath = root
	mod.diskWS.BrowseEntries = []disklens.BrowseEntry{
		{Name: "dir_a", FullPath: dirA, IsDir: true},
		{Name: "dir_b", FullPath: dirB, IsDir: true},
	}
	mod.selectSingleDiskBrowseEntry(dirB)

	deadline := time.After(5 * time.Second)
	for mod.diskWS.DeleteJob.Active {
		select {
		case fn := <-uiCh:
			fn()
		case <-deadline:
			t.Fatal("timed out waiting for delete completion")
		}
	}

	// #11: 用户后来选中的 dir_b 在树与浏览模式下都必须保留
	if !mod.isDiskNodeSelected(idxB) {
		t.Fatal("tree selection of dir_b was wrongly wiped by background delete completion")
	}
	if !mod.isDiskBrowseSelected(dirB) {
		t.Fatal("browse selection of dir_b was wrongly wiped by background delete completion")
	}
	// #12: DrillRoot 指向已删目录 dir_a 后必须自动回退到存活父目录 0
	if mod.diskWS.DrillRoot != 0 {
		t.Fatalf("expected DrillRoot rolled back to 0, got %d", mod.diskWS.DrillRoot)
	}
	// #12: 切到浏览模式后，已删 dir_a 必须立刻从浏览条目中移除
	for _, e := range mod.diskWS.BrowseEntries {
		if strings.EqualFold(e.FullPath, dirA) {
			t.Fatal("deleted dir_a still present in switched BrowseEntries")
		}
	}

	// #13: 演示模式移入回收站文案不得声称已释放磁盘空间
	demoHost := newStubDiskHost(t.TempDir(), true)
	demoMod := New()
	if err := demoMod.Init(demoHost); err != nil {
		t.Fatal(err)
	}
	var deletableDemoNode uint32
	for i := uint32(1); int(i) < len(demoMod.diskWS.ActiveTree.Nodes); i++ {
		if _, _, err := disklens.CheckDeleteSafety(demoMod.diskWS.ActiveTree, i); err == nil {
			deletableDemoNode = i
			break
		}
	}
	if deletableDemoNode == 0 {
		t.Fatal("expected at least one deletable node in demo tree")
	}
	demoMod.OpenDeleteModal(deletableDemoNode, false)
	demoMod.confirmDiskDeleteAsync()
	if len(demoHost.toasts) == 0 || demoHost.toasts[len(demoHost.toasts)-1].Description != i18n.T("t_disk_recycle_success") {
		t.Fatalf("expected recycle success toast without freed-bytes claim, got %+v", demoHost.toasts)
	}

	// #21: 打开回收站 $R 项删除弹窗时，自动将同目录配对 $I 项显式纳入确认列表
	recTarget := disklens.ScanTarget{ID: "drive:d:", Kind: disklens.TargetDrive, Label: `D:\`, Path: `D:\`, FileSystem: "NTFS"}
	recTree := disklens.NewScanTree(recTarget, disklens.EngineWalk, 16)
	recDir := recTree.AddChild(0, "$RECYCLE.BIN", disklens.FlagDir, 100, 0, 0)
	sidDir := recTree.AddChild(recDir, "S-1-5-21-1000-2000-3000-1001", disklens.FlagDir, 100, 0, 0)
	rIdx := recTree.AddChild(sidDir, "$RABC123.zip", 0, 100, 8192, 8192)
	iIdx := recTree.AddChild(sidDir, "$IABC123.zip", 0, 100, 544, 544)
	recTree.Finalize()
	demoMod.openDiskDeleteFromTree(recTree, []uint32{rIdx}, true)
	if len(demoMod.diskWS.DeleteModal.Items) != 2 {
		t.Fatalf("expected paired $R + $I items in delete confirmation modal, got %+v", demoMod.diskWS.DeleteModal.Items)
	}
	foundPairedI := false
	for _, it := range demoMod.diskWS.DeleteModal.Items {
		if it.NodeIdx == iIdx {
			foundPairedI = true
		}
	}
	if !foundPairedI {
		t.Fatalf("expected paired $I node %d in modal items, got %+v", iIdx, demoMod.diskWS.DeleteModal.Items)
	}

	// #22: recycleMetaCache 在刷新/失效时清空，且失败缓存过期后可重新触发查询
	recPath := `D:\$RECYCLE.BIN\S-1-5-21-1001\$RABC123.zip`
	key := strings.ToLower(filepath.Clean(recPath))
	mod.diskWS.recycleMetaCache[key] = recycleMetaCacheEntry{
		info: &disklens.RecycleBinEntryInfo{OriginalPath: `D:\old\file.zip`},
	}
	if hint := mod.resolveRecycleBinHint(recTarget, recPath); !strings.Contains(hint, `D:\old\file.zip`) {
		t.Fatalf("expected cached hint, got %q", hint)
	}
	mod.invalidateRecycleMetaCacheLocked()
	if len(mod.diskWS.recycleMetaCache) != 0 {
		t.Fatal("expected recycleMetaCache cleared after invalidation")
	}
	// 模拟已过期的负缓存 -> 应被驱逐并重新发起异步查询
	mod.diskWS.recycleMetaCache[key] = recycleMetaCacheEntry{
		failedAt: time.Now().Add(-recycleMetaFailTTL - time.Second),
	}
	_ = mod.resolveRecycleBinHint(recTarget, recPath)
	if _, stillNegative := mod.diskWS.recycleMetaCache[key]; stillNegative {
		t.Fatal("expired negative recycleMetaCache entry should be evicted for retry")
	}
}

func TestUIDeleteCompletionConcurrentWithExtAnalyticsRaceFree(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "race_batch")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := disklens.TargetForFolder(root)
	tree := disklens.NewScanTree(target, disklens.EngineWalk, 256)
	dirIdx := tree.AddChild(0, "race_batch", disklens.FlagDir, time.Now().Unix(), 0, 0)
	var fileNodes []uint32
	for i := 0; i < 200; i++ {
		name := "doc_" + strconv.Itoa(i) + ".log"
		if err := os.WriteFile(filepath.Join(workDir, name), []byte("payload"), 0o644); err != nil {
			t.Fatal(err)
		}
		fileNodes = append(fileNodes, tree.AddChild(dirIdx, name, 0, time.Now().Unix(), 7, 4096))
	}
	tree.Finalize()

	stHost := newStubDiskHost(t.TempDir(), false)
	uiCh := make(chan func(), 512)
	stHost.updateHook = func(fn func()) { uiCh <- fn }

	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })
	mod.diskWS.AnalyzedTrees[target.ID] = tree
	mod.setActiveDiskTreeLocked(tree)

	// 同时触发 UI 后台扩展名统计（DiskExtRunner）与后台真实文件删除（完成后 UI 线程写 MarkDeletedBatch）
	mod.ensureDiskExtComputed(tree)
	mod.OpenDeleteBatchModal(fileNodes, true)
	waitDeleteVerification(t, mod, uiCh)
	mod.confirmDiskDeleteAsync()
	// 再次强制并发触发后台扩展名统计，直接复现原审稿人构造的写 Flags + 读 AggregateByExtension 竞态场景
	mod.analytics.DiskExtComputing = false
	mod.analytics.DiskExtItems = nil
	mod.analytics.DiskExtTree = nil
	mod.ensureDiskExtComputed(tree)

	deadline := time.After(8 * time.Second)
	for mod.diskWS.DeleteJob.Active {
		select {
		case fn := <-uiCh:
			fn()
		case <-deadline:
			t.Fatal("timed out waiting for concurrent delete + analytics")
		}
	}
	// 排空残余回调
	for {
		select {
		case fn := <-uiCh:
			fn()
		default:
			goto drained
		}
	}
drained:
	if tree.Nodes[0].FileCount != 0 {
		t.Fatalf("expected all 200 files deleted from tree, remaining=%d", tree.Nodes[0].FileCount)
	}
}
