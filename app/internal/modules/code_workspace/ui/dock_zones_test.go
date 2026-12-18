package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestDockBottomZonesSplitUnsplitSwitchAndPrune(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockBottomVisible = map[string]bool{}
	m.codeWS.DockBottomZones = nil
	m.codeWS.DockActiveBottomZoneID = ""
	m.codeWS.DockFocusedBottomID = ""

	// 1. 新建两个独立底部终端区
	s1 := m.launchDockPresetTerminal("bottom")
	if s1 == nil {
		t.Fatal("failed to launch first bottom zone")
	}
	s2 := m.launchDockPresetTerminal("bottom")
	if s2 == nil {
		t.Fatal("failed to launch second bottom zone")
	}
	m.ensureDockSynced()
	if len(m.codeWS.DockBottomZones) != 2 {
		t.Fatalf("zones = %d, want 2", len(m.codeWS.DockBottomZones))
	}
	z2 := m.activeDockBottomZone()
	if z2 == nil || len(z2.PaneIDs) != 1 || z2.PaneIDs[0] != s2.ID {
		t.Fatalf("expected active zone to be s2's zone, got %+v", z2)
	}
	// 默认底部一排严格只显示当前区（s2），不会把区 1（s1）混在同一排
	_, visBtm, visZones, actZ, _ := m.dockBottomScopedView()
	if panes := m.dockBottomDisplayPanes(visBtm, visZones, actZ); len(panes) != 1 || panes[0].ID != s2.ID {
		t.Fatalf("default bottom row must display only active zone [s2], got %+v", panes)
	}

	// 2. 在当前区执行拆分（并排分屏）
	s3 := m.splitDockBottomZone(z2.ID)
	if s3 == nil {
		t.Fatal("splitDockBottomZone returned nil")
	}
	m.ensureDockSynced()
	if len(m.codeWS.DockBottomZones) != 2 {
		t.Fatalf("after split, zones = %d, want 2", len(m.codeWS.DockBottomZones))
	}
	if len(z2.PaneIDs) != 2 || z2.PaneIDs[0] != s2.ID || z2.PaneIDs[1] != s3.ID {
		t.Fatalf("split zone panes = %v, want [%s %s]", z2.PaneIDs, s2.ID, s3.ID)
	}
	if m.codeWS.DockFocusedBottomID != s3.ID {
		t.Fatalf("focused bottom id = %q, want %q", m.codeWS.DockFocusedBottomID, s3.ID)
	}
	// 区 2 拆分后，底部一排仅并排显示区 2 的 [s2, s3]，不包含区 1 的 s1
	_, visBtm, visZones, actZ, _ = m.dockBottomScopedView()
	if panes := m.dockBottomDisplayPanes(visBtm, visZones, actZ); len(panes) != 2 || panes[0].ID != s2.ID || panes[1].ID != s3.ID {
		t.Fatalf("split active zone bottom row = %+v, want [s2 s3]", panes)
	}

	// 3. 无头渲染校验：分屏区、全部并排、折叠右侧区列表、最大化底部均零 panic
	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		m.renderWorkspaceDockLayout(p)
	}, 1280, 760)
	tt.Frame()
	m.codeWS.Data.Dock.BottomTileAll = true
	if panes := m.dockBottomDisplayPanes(visBtm, visZones, actZ); len(panes) != 3 {
		t.Fatalf("BottomTileAll=true display panes = %d, want 3", len(panes))
	}
	tt.Frame()
	m.codeWS.Data.Dock.BottomSidebarCollapsed = true
	tt.Frame()
	m.codeWS.Data.Dock.BottomSidebarCollapsed = false
	m.codeWS.Data.Dock.BottomMaximized = true
	tt.Frame()

	// 4. 切换回区 1：即便此前开启过「全部并排」，切区也自动退出全部并排，底部一排仅显示区 1（s1）
	z1 := m.findDockBottomZoneByPane(s1.ID)
	if z1 == nil {
		t.Fatal("missing zone for s1")
	}
	m.selectDockBottomPane(z1.ID, s1.ID)
	if m.codeWS.DockActiveBottomZoneID != z1.ID || m.codeWS.DockFocusedBottomID != s1.ID {
		t.Fatalf("selectDockBottomPane failed: activeZone=%q focused=%q", m.codeWS.DockActiveBottomZoneID, m.codeWS.DockFocusedBottomID)
	}
	if m.codeWS.Data.Dock.BottomTileAll {
		t.Fatal("selecting a bottom zone must exit BottomTileAll so bottom row shows only that zone")
	}
	_, visBtm, visZones, actZ, _ = m.dockBottomScopedView()
	if panes := m.dockBottomDisplayPanes(visBtm, visZones, actZ); len(panes) != 1 || panes[0].ID != s1.ID {
		t.Fatalf("after switching to z1, bottom row must display only [s1], got %+v", panes)
	}

	// 4b. 若开启「全部并排」后再新建区，也应自动退出并仅显示新建区
	m.codeWS.Data.Dock.BottomTileAll = true
	sExtra := m.launchDockPresetTerminal("bottom")
	if sExtra == nil {
		t.Fatal("failed to launch extra bottom zone")
	}
	if m.codeWS.Data.Dock.BottomTileAll {
		t.Fatal("launching a new bottom zone must exit BottomTileAll")
	}
	_, visBtm, visZones, actZ, _ = m.dockBottomScopedView()
	if panes := m.dockBottomDisplayPanes(visBtm, visZones, actZ); len(panes) != 1 || panes[0].ID != sExtra.ID {
		t.Fatalf("after launching new zone, bottom row must display only [sExtra], got %+v", panes)
	}
	m.closeTerminalSession(sExtra.ID)
	m.ensureDockSynced()

	// 5. 将分屏中的 s3 独立为新终端区
	m.unsplitDockBottomPane(s3.ID)
	m.ensureDockSynced()
	if len(m.codeWS.DockBottomZones) != 3 {
		t.Fatalf("after unsplit, zones = %d, want 3", len(m.codeWS.DockBottomZones))
	}
	z3 := m.findDockBottomZoneByPane(s3.ID)
	if z3 == nil || len(z3.PaneIDs) != 1 || m.codeWS.DockActiveBottomZoneID != z3.ID {
		t.Fatalf("unsplit zone unexpected: %+v active=%q", z3, m.codeWS.DockActiveBottomZoneID)
	}

	// 6. 关闭 s3 后自动清理空区并回退活跃区
	m.closeTerminalSession(s3.ID)
	m.ensureDockSynced()
	if len(m.codeWS.DockBottomZones) != 2 {
		t.Fatalf("after closing s3, zones = %d, want 2", len(m.codeWS.DockBottomZones))
	}
	if m.activeDockBottomZone() == nil {
		t.Fatal("expected fallback active zone after closing s3")
	}

	// 7. 最大化底部终端后，再于上方启动终端时自动还原最大化状态
	m.codeWS.Data.Dock.BottomMaximized = true
	if top := m.launchDockPresetTerminal("top"); top == nil {
		t.Fatal("failed to launch top terminal")
	}
	if m.codeWS.Data.Dock.BottomMaximized {
		t.Fatal("expected launching top terminal to exit BottomMaximized")
	}
}

func TestDockSplitDoesNotBounceAtTallWindow(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.Dock.BottomCollapsed = false
	m.codeWS.Data.Dock.BottomMaximized = false
	// 在 2000px 高度窗口下，将底部拖到最小 96px 对应 TopSplitPercent = 95.2%
	m.codeWS.Data.Dock.TopSplitPercent = 95.2

	m.ensureDockSynced()
	if m.codeWS.Data.Dock.TopSplitPercent != 95.2 {
		t.Fatalf("valid 96px bottom at 2000px rebounded in ensureDockSynced: percent=%v", m.codeWS.Data.Dock.TopSplitPercent)
	}

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		m.renderWorkspaceDockLayout(p)
	}, 1280, 2000)
	tt.Frame()
	tt.Frame()
	if m.codeWS.Data.Dock.TopSplitPercent < 94.5 {
		t.Fatalf("valid 96px bottom at 2000px rebounded after rendering: percent=%v", m.codeWS.Data.Dock.TopSplitPercent)
	}
}

func TestDockTopSelectionClearsBottomFocusAndGitReviewExpands(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockBottomZones = nil

	topSess := m.launchDockPresetTerminal("top")
	btmSess := m.launchDockPresetTerminal("bottom")
	if topSess == nil || btmSess == nil {
		t.Fatalf("failed to launch top/bottom sessions")
	}
	if m.codeWS.DockFocusedBottomID != btmSess.ID {
		t.Fatalf("expected bottom focused id %q, got %q", btmSess.ID, m.codeWS.DockFocusedBottomID)
	}
	m.selectDockTopSession(topSess.ID)
	if m.codeWS.DockFocusedBottomID != "" {
		t.Fatalf("selecting top session should clear DockFocusedBottomID, got %q", m.codeWS.DockFocusedBottomID)
	}

	// 验证 Git 变更审阅弹窗默认加大、展开全屏及可调宽分栏零 panic
	if len(m.codeWS.Data.Folders) > 0 {
		m.OpenGitReviewModal(m.codeWS.Data.Folders[0].Path)
		p := uikit.PaletteFor(true)
		tt := ui.NewTester(func() {
			m.renderGitReviewModal(p)
		}, 1920, 1080)
		tt.Frame()
		m.gitUI.Review.Expanded = true
		tt.Frame()
		m.gitUI.Review.Expanded = false
		tt.Frame()
	}
}

func testerMenuItems(tt *ui.Tester) []string {
	if items := tt.Menu(); len(items) > 0 {
		return items
	}
	var out []string
	for _, a := range tt.AccessAll() {
		if (a.Role == ui.RoleMenuItem || a.Role == ui.RoleMenuItemCheckBox || a.Role == ui.RoleMenuItemRadio) && !a.Offscreen && a.Name != "" {
			out = append(out, a.Name)
		}
	}
	return out
}

func testerChooseMenuItem(tt *ui.Tester, label string) error {
	if len(tt.Menu()) > 0 {
		return tt.ChooseMenuItem(label)
	}
	return tt.Click(label)
}

func testerCloseMenu(tt *ui.Tester) {
	if len(tt.Menu()) > 0 {
		tt.CloseMenu()
		return
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
}

func TestWorkspacePopoverMenusAndOSAgentPickersRenderCleanly(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.Dock.TopMode = "stack"
	m.codeWS.Data.Dock.TopDefault = codews.TerminalLaunchPreset{Target: "wsl:Ubuntu", AgentID: "claude"}
	m.codeWS.Data.Dock.BottomDefault = codews.TerminalLaunchPreset{Target: "win", AgentID: "shell"}

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(260), s.Height(s.Fill)).Children(func() {
				m.renderCodeWorkspaceSidebar(p)
			})
			ui.Column().Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
				m.renderCodeWorkspaceMainArea(p)
			})
		})
	}, 1440, 900)
	tt.Frame()

	// 1. 点击「+ 启动 ▾」右侧下拉按钮，验证带 OS/Agent 图标的临时启动与默认预设子菜单可正常展开绘制
	if err := tt.Click(i18n.T("t_codews_dock_launch_menu_aria")); err != nil {
		t.Fatalf("click split launch menu failed: %v", err)
	}
	if items := testerMenuItems(tt); !slices.Contains(items, "Windows") || !slices.Contains(items, i18n.T("t_codews_dock_set_default_menu")) {
		t.Fatalf("split launch menu missing expected items: %v", items)
	}
	testerCloseMenu(tt)

	// 2. 点击统一顶栏「宽屏终端坞 ▾」布局下拉菜单，验证 10 种布局收口在带图标下拉菜单中
	if err := tt.Click(i18n.T("t_codews_layout_dock")); err != nil {
		t.Fatalf("click layout picker failed: %v", err)
	}
	if items := testerMenuItems(tt); !slices.Contains(items, i18n.T("t_codews_layout_canvas")) || !slices.Contains(items, i18n.T("t_codews_layout_split_h")) {
		t.Fatalf("layout picker menu unexpected items: %v", items)
	}
	testerCloseMenu(tt)

	// 3. 右键工作区根目录，验证新增「在顶部终端坞打开 / 在底部终端坞打开」与类 VS Code 分区菜单完整呈现
	if len(m.codeWS.Data.Folders) > 0 {
		folderName := m.codeWS.Data.Folders[0].Name
		if err := tt.RightClick(folderName); err != nil {
			t.Fatalf("right-click root folder %q failed: %v", folderName, err)
		}
		items := testerMenuItems(tt)
		for _, want := range []string{
			i18n.T("t_codews_menu_new_file"),
			i18n.T("t_codews_menu_open_top_dock"),
			i18n.T("t_codews_menu_open_bottom_dock"),
			i18n.T("t_codews_menu_open_vscode"),
			i18n.T("t_codews_btn_git_review"),
			i18n.T("t_codews_menu_copy_abs_path"),
			i18n.T("t_codews_btn_sort"),
			i18n.T("t_codews_menu_remove_folder"),
		} {
			if !slices.Contains(items, want) {
				t.Fatalf("root folder context menu missing %q; got %v", want, items)
			}
		}
		testerCloseMenu(tt)
	}

	// 4. 点击排序下拉，验证单选与图标渲染
	if err := tt.Click(i18n.T("t_codews_btn_sort")); err != nil {
		t.Fatalf("click sort menu failed: %v", err)
	}
	if len(testerMenuItems(tt)) == 0 {
		t.Fatal("sort menu returned empty items")
	}
	testerCloseMenu(tt)

	// 5. 验证 SplitH / Bento / Strip / Stage / Matrix / Canvas 模式零 panic
	for _, mode := range []codews.LayoutMode{codews.LayoutSplitH, codews.LayoutBento, codews.LayoutStrip, codews.LayoutStage, codews.LayoutMatrix, codews.LayoutCanvas} {
		m.codeWS.Data.LayoutMode = mode
		tt2 := ui.NewTester(func() {
			c := ui.Current()
			c.SetMenuPresentation(ui.PopoverMenus)
			m.renderCodeWorkspaceMainArea(p)
		}, 1440, 900)
		tt2.Frame()
	}
}

func TestDockTopAndBottomProjectPathIsolationAndDirLaunch(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.Normalize()
	if !m.codeWS.Data.Dock.BottomScopeProject {
		t.Fatal("expected BottomScopeProject to default to true after Normalize")
	}
	m.codeWS.Data.LayoutMode = codews.LayoutBento
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockBottomVisible = map[string]bool{}
	m.codeWS.DockBottomZones = nil
	m.codeWS.DockTopStacks = nil

	dirA := t.TempDir()
	dirB := t.TempDir()
	dirC := t.TempDir()
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "fa", Name: "alpha", Path: dirA},
		{ID: "fb", Name: "beta", Path: dirB},
		{ID: "fc", Name: "gamma", Path: dirC},
	}
	m.codeWS.Data.ActiveFolderID = "fa"

	// 1. 右键式按目录显式在顶部终端坞打开 2 个（alpha），在底部打开 1 个（alpha）
	topA1 := m.LaunchDockTerminalInDir("fa", dirA, "top", "shell", "win")
	topA2 := m.LaunchDockTerminalInDir("fa", dirA, "top", "shell", "win")
	btmA1 := m.LaunchDockTerminalInDir("fa", dirA, "bottom", "shell", "win")
	if topA1 == nil || topA2 == nil || btmA1 == nil {
		t.Fatal("failed to launch alpha top/bottom terminals")
	}
	if m.codeWS.Data.LayoutMode != codews.LayoutDock || m.codeWS.Data.Dock.TopMode != "stack" {
		t.Fatalf("expected LaunchDockTerminalInDir to switch into LayoutDock stack mode, got layout=%s topMode=%s", m.codeWS.Data.LayoutMode, m.codeWS.Data.Dock.TopMode)
	}
	// 在 alpha 中切到 topA1 并记录每目录活跃卡片
	m.selectDockTopSession(topA1.ID)

	// 2. 在另一路径 beta 打开顶部 + 底部终端，自动切入 beta 独立工作区视图
	topB1 := m.LaunchDockTerminalInDir("fb", dirB, "top", "shell", "win")
	btmB1 := m.LaunchDockTerminalInDir("fb", dirB, "bottom", "shell", "win")
	if topB1 == nil || btmB1 == nil {
		t.Fatal("failed to launch beta top/bottom terminals")
	}
	if m.codeWS.Data.ActiveFolderID != "fb" {
		t.Fatalf("active folder = %q, want fb", m.codeWS.Data.ActiveFolderID)
	}

	st := m.ensureDefaultDockTopStack()
	allTopB, visTopB, afB := m.dockTopScopedView()
	if len(allTopB) != 3 || len(visTopB) != 1 || visTopB[0].ID != topB1.ID || afB == nil || afB.ID != "fb" {
		t.Fatalf("beta top scoped view mismatch: all=%d vis=%d", len(allTopB), len(visTopB))
	}
	_, visBtmB, _, _, _ := m.dockBottomScopedView()
	if len(visBtmB) != 1 || visBtmB[0].ID != btmB1.ID {
		t.Fatalf("beta bottom scoped view mismatch: vis=%d", len(visBtmB))
	}

	// 3. 切回 alpha：顶部仅显示 alpha 的 2 个终端，且自动记住上次活跃卡片 topA1；底部仅显示 btmA1
	m.codeWS.Data.ActiveFolderID = "fa"
	_, visStackA := m.dockStackScopedSessions(st)
	if len(visStackA) != 2 {
		t.Fatalf("alpha scoped top stack = %d, want 2", len(visStackA))
	}
	if got := m.dockTopStackActiveID(st, visStackA, "fa"); got != topA1.ID {
		t.Fatalf("alpha remembered active top card = %q, want %q", got, topA1.ID)
	}
	_, visBtmA, _, _, _ := m.dockBottomScopedView()
	if len(visBtmA) != 1 || visBtmA[0].ID != btmA1.ID {
		t.Fatalf("alpha bottom scoped view mismatch: vis=%d", len(visBtmA))
	}

	// 4. 切到空目录 gamma：顶部与底部均呈现干净空工作区态（零串台，渲染零 panic）
	m.codeWS.Data.ActiveFolderID = "fc"
	allTopC, visTopC, _ := m.dockTopScopedView()
	if len(allTopC) != 3 || len(visTopC) != 0 {
		t.Fatalf("gamma top scoped view mismatch: all=%d vis=%d", len(allTopC), len(visTopC))
	}
	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		m.renderCodeWorkspaceMainArea(p)
	}, 1440, 900)
	tt.Frame()

	// 5. 切回「全部项目」：同时看到 alpha + beta 的 3 个顶部与 2 个底部终端
	m.codeWS.Data.Dock.BottomScopeProject = false
	_, visTopAll, _ := m.dockTopScopedView()
	_, visBtmAll, _, _, _ := m.dockBottomScopedView()
	if len(visTopAll) != 3 || len(visBtmAll) != 2 {
		t.Fatalf("all-projects view mismatch: top=%d bottom=%d, want 3/2", len(visTopAll), len(visBtmAll))
	}
}

func TestDockWorkspaceIsolationKeepAliveAndBottomProjectScope(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockBottomVisible = map[string]bool{}
	m.codeWS.DockBottomZones = nil
	m.codeWS.DockTopStacks = nil
	m.codeWS.DockWorkspaceStates = map[string]*dockWorkspaceRuntime{}
	m.codeWS.DockActiveWSKey = ""

	dirA1 := t.TempDir()
	dirA2 := t.TempDir()
	dirA3 := t.TempDir()
	dirB1 := t.TempDir()

	wsAPath := dirA1 + "/ws_a.deck_ws.json"
	wsBPath := dirB1 + "/ws_b.deck_ws.json"
	foldersA := []codews.WorkspaceFolder{
		{ID: "fa1", Name: "alpha", Path: dirA1},
		{ID: "fa2", Name: "beta", Path: dirA2},
		{ID: "fa3", Name: "gamma", Path: dirA3},
	}
	foldersB := []codews.WorkspaceFolder{
		{ID: "fb1", Name: "omega", Path: dirB1},
	}

	// 1. 切入工作区 A，在项目 alpha 与 beta 下各启底部终端，并启 1 个顶部终端
	m.applyLoadedWorkspaceToState(wsAPath, codews.WorkspaceDocument{Name: "Workspace A"}, foldersA, nil)
	m.codeWS.Data.ActiveFolderID = "fa1"
	topA := m.launchDockPresetTerminal("top")
	btmA1 := m.launchDockPresetTerminal("bottom")
	m.codeWS.Data.ActiveFolderID = "fa2"
	btmA2 := m.launchDockPresetTerminal("bottom")
	if topA == nil || btmA1 == nil || btmA2 == nil {
		t.Fatal("failed to launch terminals in workspace A")
	}
	m.ensureDockSynced()
	if got := len(m.dockBottomSessions()); got != 2 {
		t.Fatalf("ws A bottom sessions = %d, want 2", got)
	}
	if got := len(m.dockTopSessions()); got != 1 {
		t.Fatalf("ws A top sessions = %d, want 1", got)
	}

	// 2. 在工作区 A 内测试底部「本工作区 / 当前项目」筛选切换
	m.codeWS.Data.Dock.BottomScopeProject = false
	allWS, vis, _, _, _ := m.dockBottomScopedView()
	if len(allWS) != 2 || len(vis) != 2 {
		t.Fatalf("workspace scope view = (%d, %d), want (2, 2)", len(allWS), len(vis))
	}

	m.codeWS.Data.Dock.BottomScopeProject = true
	m.codeWS.Data.ActiveFolderID = "fa1"
	_, vis1, zones1, az1, _ := m.dockBottomScopedView()
	if len(vis1) != 1 || vis1[0].ID != btmA1.ID || len(zones1) != 1 || az1 == nil || az1.ActivePaneID != btmA1.ID {
		t.Fatalf("project alpha scope mismatch: vis=%d zones=%d active=%+v", len(vis1), len(zones1), az1)
	}

	m.codeWS.Data.ActiveFolderID = "fa2"
	_, vis2, zones2, az2, _ := m.dockBottomScopedView()
	if len(vis2) != 1 || vis2[0].ID != btmA2.ID || len(zones2) != 1 || az2 == nil || az2.ActivePaneID != btmA2.ID {
		t.Fatalf("project beta scope mismatch: vis=%d zones=%d active=%+v", len(vis2), len(zones2), az2)
	}

	// 切换到没有底部终端的 gamma 项目，校验空态与渲染零 panic
	m.codeWS.Data.ActiveFolderID = "fa3"
	allWS3, vis3, zones3, _, _ := m.dockBottomScopedView()
	if len(allWS3) != 2 || len(vis3) != 0 || len(zones3) != 0 {
		t.Fatalf("project gamma scope mismatch: all=%d vis=%d zones=%d", len(allWS3), len(vis3), len(zones3))
	}
	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		m.renderWorkspaceDockLayout(p)
	}, 1280, 760)
	tt.Frame()
	m.codeWS.Data.Dock.BottomScopeProject = false

	// 3. 切换到工作区 B：工作区 A 终端不串入工作区 B，且仍在 m.term.Sessions 中后台保活；BottomTileAll 同步归零
	m.codeWS.Data.Dock.BottomTileAll = true
	m.applyLoadedWorkspaceToState(wsBPath, codews.WorkspaceDocument{Name: "Workspace B"}, foldersB, nil)
	if m.codeWS.Data.Dock.BottomTileAll {
		t.Fatal("switching workspace must reset BottomTileAll")
	}
	if got := len(m.dockBottomSessions()); got != 0 {
		t.Fatalf("ws B initial bottom sessions = %d, want 0 (must not leak ws A)", got)
	}
	if got := len(m.activeWorkspaceSessions()); got != 0 {
		t.Fatalf("ws B activeWorkspaceSessions = %d, want 0", got)
	}
	if got := len(m.workspaceMatrixSessions()); got != 0 {
		t.Fatalf("ws B matrix sessions = %d, want 0 (must not leak ws A)", got)
	}
	if got := len(m.dockTopSessions()); got != 0 {
		t.Fatalf("ws B initial top sessions = %d, want 0 (must not leak ws A)", got)
	}
	if got := len(m.term.Sessions); got != 3 {
		t.Fatalf("background sessions should remain alive: total = %d, want 3", got)
	}

	// 在工作区 B 启 1 个底部终端
	btmB1 := m.launchDockPresetTerminal("bottom")
	if btmB1 == nil {
		t.Fatal("failed to launch bottom terminal in ws B")
	}
	m.ensureDockSynced()
	if got := len(m.dockBottomSessions()); got != 1 || m.dockBottomSessions()[0].ID != btmB1.ID {
		t.Fatalf("ws B bottom sessions unexpected: %+v", m.dockBottomSessions())
	}

	// 4. 切回工作区 A：工作区 A 原有 1 顶 + 2 底终端无损恢复，工作区 B 终端保活不串入
	m.applyLoadedWorkspaceToState(wsAPath, codews.WorkspaceDocument{Name: "Workspace A"}, foldersA, nil)
	if got := len(m.dockBottomSessions()); got != 2 {
		t.Fatalf("restored ws A bottom sessions = %d, want 2", got)
	}
	if got := len(m.dockTopSessions()); got != 1 || m.dockTopSessions()[0].ID != topA.ID {
		t.Fatalf("restored ws A top sessions unexpected: %d", len(m.dockTopSessions()))
	}
	if got := len(m.term.Sessions); got != 4 {
		t.Fatalf("total live sessions across A+B = %d, want 4", got)
	}

	// 5. 另存工作区（key 迁移）不丢失当前工作区已打开终端
	newWSAPath := dirA1 + "/ws_a_renamed.deck_ws.json"
	oldKey := m.activeWorkspaceScopeKey()
	m.codeWS.Data.ActiveWorkspaceFile = newWSAPath
	m.migrateActiveWorkspaceKey(oldKey, workspaceScopeKeyForPath(newWSAPath))
	m.ensureDockSynced()
	if got := len(m.dockBottomSessions()); got != 2 {
		t.Fatalf("after migrateActiveWorkspaceKey, bottom sessions = %d, want 2", got)
	}
	if got := len(m.dockTopSessions()); got != 1 {
		t.Fatalf("after migrateActiveWorkspaceKey, top sessions = %d, want 1", got)
	}
}

func TestDockPasteTargetMatchesVisibleSession(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.Dock.TopMode = "stack"
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockBottomVisible = map[string]bool{}
	m.codeWS.DockBottomZones = nil
	m.codeWS.DockTopStacks = nil

	dirA := t.TempDir()
	dirB := t.TempDir()
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "fa", Name: "alpha", Path: dirA},
		{ID: "fb", Name: "beta", Path: dirB},
	}
	m.codeWS.Data.ActiveFolderID = "fa"
	m.codeWS.Data.ShowAllTerminals = false

	topA1 := m.LaunchDockTerminalInDir("fa", dirA, "top", "shell", "win")
	topA2 := m.LaunchDockTerminalInDir("fa", dirA, "top", "shell", "win")
	topB1 := m.LaunchDockTerminalInDir("fb", dirB, "top", "shell", "win")
	if topA1 == nil || topA2 == nil || topB1 == nil {
		t.Fatal("failed to launch sessions")
	}

	// Case 1A: 「全部项目」模式（BottomScopeProject=false）下，即便 ShowAllTerminals=false，
	// 选中其他项目（beta）的可见终端后，workspaceActiveTerminalSession 必须精确命中 beta 的终端。
	m.codeWS.Data.ActiveFolderID = "fa"
	m.codeWS.Data.Dock.BottomScopeProject = false
	m.selectDockTopSession(topB1.ID)
	if got := m.workspaceActiveTerminalSession(); got == nil || got.ID != topB1.ID {
		t.Fatalf("all-projects mode paste target = %v, want %s (beta)", got, topB1.ID)
	}

	// Case 1B: 「当前项目」模式（BottomScopeProject=true）下，在 alpha 选中较早创建的 topA1，
	// 切到 beta 选中 topB1，再切回 alpha 后，画面与输入目标都必须恢复为 topA1（不能回退到最新的 topA2）。
	m.codeWS.Data.Dock.BottomScopeProject = true
	m.codeWS.Data.ActiveFolderID = "fa"
	m.selectDockTopSession(topA1.ID)

	m.codeWS.Data.ActiveFolderID = "fb"
	m.syncDockActiveTargetForCurrentFolder()
	if got := m.workspaceActiveTerminalSession(); got == nil || got.ID != topB1.ID {
		t.Fatalf("beta active target = %v, want %s", got, topB1.ID)
	}

	m.codeWS.Data.ActiveFolderID = "fa"
	m.syncDockActiveTargetForCurrentFolder()
	if got := m.workspaceActiveTerminalSession(); got == nil || got.ID != topA1.ID {
		t.Fatalf("returning to alpha must restore remembered card %s as paste target, got %v (newest was %s)", topA1.ID, got, topA2.ID)
	}
}

func TestDockNestedParentChildFoldersStrictIsolation(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.Dock.BottomScopeProject = true
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil
	m.term.Workspaces = nil
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockBottomVisible = map[string]bool{}
	m.codeWS.DockBottomZones = nil
	m.codeWS.DockTopStacks = nil

	parentDir := t.TempDir()
	childDir := filepath.Join(parentDir, "child")
	if err := os.MkdirAll(childDir, 0o755); err != nil {
		t.Fatalf("mkdir child: %v", err)
	}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "f_parent", Name: "rootA", Path: parentDir},
		{ID: "f_child", Name: "childA", Path: childDir},
	}
	m.syncWorkspaceFoldersToTerminalProjects()

	parentProjID := m.matchWorkspaceFolderProjectID(parentDir)
	childProjID := m.matchWorkspaceFolderProjectID(childDir)
	if parentProjID == "" || childProjID == "" || parentProjID == childProjID {
		t.Fatalf("parent/child folders must have distinct synced ProjectWorkspace IDs, got parent=%q child=%q", parentProjID, childProjID)
	}

	parentTerm := m.LaunchDockTerminalInDir("f_parent", parentDir, "top", "shell", "win")
	childTerm := m.LaunchDockTerminalInDir("f_child", childDir, "top", "shell", "win")
	if parentTerm == nil || childTerm == nil {
		t.Fatal("failed to launch parent/child terminals")
	}

	// 父项目只能看到 parentTerm，绝不能混入 childTerm
	m.codeWS.Data.ActiveFolderID = "f_parent"
	_, visParent, _ := m.dockTopScopedView()
	if len(visParent) != 1 || visParent[0].ID != parentTerm.ID {
		t.Fatalf("parent folder leaked child terminal: vis=%+v", visParent)
	}
	if got := m.folderSessionsAll(m.codeWS.Data.Folders[0]); len(got) != 1 || got[0].ID != parentTerm.ID {
		t.Fatalf("folderSessionsAll(parent) = %d, want only parentTerm", len(got))
	}

	// 子项目只能看到 childTerm
	m.codeWS.Data.ActiveFolderID = "f_child"
	_, visChild, _ := m.dockTopScopedView()
	if len(visChild) != 1 || visChild[0].ID != childTerm.ID {
		t.Fatalf("child folder scope mismatch: vis=%+v", visChild)
	}

	// 批量清理父项目已退出终端时，绝不能误删子项目已退出终端
	if ap := parentTerm.activePane(); ap != nil {
		ap.Running = false
		ap.Exited = true
	}
	if ap := childTerm.activePane(); ap != nil {
		ap.Running = false
		ap.Exited = true
	}
	if closed := m.CloseExitedWorkspaceTerminals("f_parent"); closed != 1 {
		t.Fatalf("CloseExitedWorkspaceTerminals(parent) closed %d, want 1", closed)
	}
	if m.workspaceFindSessionByID(childTerm.ID) == nil {
		t.Fatal("CloseExitedWorkspaceTerminals(parent) mistakenly closed child folder terminal")
	}
}

func TestDeferredRestoreSkipsClosedWorkspaceSession(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil

	dir := t.TempDir()
	f := codews.WorkspaceFolder{ID: "fa", Name: "alpha", Path: dir}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{f}
	m.codeWS.Data.ActiveFolderID = f.ID

	rec := codews.PersistedWorkspaceTerm{
		FolderID:   f.ID,
		FolderPath: dir,
		WorkDir:    dir,
		Title:      "LazyTerm",
		AgentID:    "shell",
		Target:     "win",
		DockZone:   "top:0",
		WasActive:  true,
	}
	lazySess := m.createLazyWorkspaceSession(&f, dir, rec, "top")
	if lazySess == nil || !lazySess.isLazyStandby() {
		t.Fatal("expected lazy standby session")
	}
	// 在延迟定时回调执行前，用户已手动关闭该会话
	m.closeTerminalSession(lazySess.ID)
	if len(m.term.Sessions) != 0 {
		t.Fatalf("expected 0 sessions after close, got %d", len(m.term.Sessions))
	}
	// 模拟延迟恢复回调触发：必须安全跳过，不能把已删除会话复活成 Running
	if ok := m.materializeDeferredActiveSession(lazySess); ok {
		t.Fatal("materializeDeferredActiveSession resurrected a closed session")
	}
	if ap := lazySess.activePane(); ap != nil && ap.Running {
		t.Fatal("closed lazy session unexpectedly became Running")
	}
}

func TestMergedTopBarKeepsLayoutAndMoreClickableAtMinWindow(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.Dock.TopMode = "stack"
	m.codeWS.Data.Dock.BottomScopeProject = true

	rootDir := t.TempDir()
	deepSub := filepath.Join(rootDir, "packages", "components", "terminal")
	if err := os.MkdirAll(deepSub, 0o755); err != nil {
		t.Fatalf("mkdir deep subdir: %v", err)
	}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "f_deep", Name: "doc_yoouu_cn", Path: rootDir},
	}
	m.codeWS.Data.ActiveFolderID = "f_deep"
	m.codeWS.Data.ActiveSubDir = deepSub

	p := uikit.PaletteFor(true)
	origLang := i18n.Active()
	t.Cleanup(func() {
		i18n.SetActive(origLang)
	})
	for _, loc := range i18n.SupportedLocales {
		lang := loc.Tag
		i18n.SetActive(lang)
		for _, sidebarW := range []float32{262, 440} {
			for _, btmCollapsed := range []bool{false, true} {
				// 故意保持 Data.SidebarWidth 为默认 262 且清空上一帧测宽缓存，模拟首帧窗口即拉宽侧栏的极限情况
				m.codeWS.Data.SidebarWidth = 262
				m.codeWS.TopBarW = 0
				m.codeWS.TopBarWinW = 0
				m.codeWS.Data.Dock.BottomCollapsed = btmCollapsed
				tt := ui.NewTester(func() {
					c := ui.Current()
					c.SetMenuPresentation(ui.PopoverMenus)
					ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {

						ui.Column().Style(s.Width(sidebarW), s.Height(s.Fill)).Children(func() {
							m.renderCodeWorkspaceSidebar(p)
						})
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
							m.renderCodeWorkspaceMainArea(p)
						})
					})
				}, 1080, 680)
				tt.Frame()

				// 验证全部 16 种语言在首帧 1080×680、262/440 侧栏、底坞展开/折叠下，布局下拉与更多菜单均完整位于视口内且可直接点击展开
				layoutLbl := i18n.T("t_codews_layout_dock")
				if rect, ok := tt.Find(layoutLbl); !ok || rect.W <= 0 || rect.H <= 0 || rect.X+rect.W > 1080.5 {
					t.Fatalf("lang=%s sidebar=%.0f bottomCollapsed=%v: layout button overflowed on frame 1: ok=%v rect=%+v", lang, sidebarW, btmCollapsed, ok, rect)
				}
				moreLbl := i18n.T("t_codews_toolbar_more")
				if rect, ok := tt.Find(moreLbl); !ok || rect.W <= 0 || rect.H <= 0 || rect.X+rect.W > 1080.5 {
					t.Fatalf("lang=%s sidebar=%.0f bottomCollapsed=%v: more button overflowed on frame 1: ok=%v rect=%+v", lang, sidebarW, btmCollapsed, ok, rect)
				}

				if err := tt.Click(layoutLbl); err != nil {
					t.Fatalf("lang=%s sidebar=%.0f bottomCollapsed=%v: layout button not clickable at 1080x680: %v", lang, sidebarW, btmCollapsed, err)
				}
				if len(testerMenuItems(tt)) == 0 {
					t.Fatalf("lang=%s sidebar=%.0f bottomCollapsed=%v: layout menu did not open", lang, sidebarW, btmCollapsed)
				}
				testerCloseMenu(tt)

				if err := tt.Click(moreLbl); err != nil {
					t.Fatalf("lang=%s sidebar=%.0f bottomCollapsed=%v: more button not clickable at 1080x680: %v", lang, sidebarW, btmCollapsed, err)
				}
				if items := testerMenuItems(tt); !slices.Contains(items, i18n.T("t_codews_btn_worktrees")) {
					t.Fatalf("lang=%s sidebar=%.0f bottomCollapsed=%v: more menu missing Worktrees: %v", lang, sidebarW, btmCollapsed, items)
				}
				testerCloseMenu(tt)
			}
		}
	}
}

func TestBottomCardSubTabUsesBottomDefaultPreset(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockBottomZones = nil
	m.codeWS.DockTopStacks = nil

	// 故意将顶部预设与底部预设配置成完全不同的 Agent，验证底部子标签严格使用 BottomDefault
	m.codeWS.Data.Dock.TopDefault = codews.TerminalLaunchPreset{Target: "win", AgentID: "codex"}
	m.codeWS.Data.Dock.BottomDefault = codews.TerminalLaunchPreset{Target: "win", AgentID: "shell"}

	btmHost := m.launchDockPresetTerminal("bottom")
	if btmHost == nil {
		t.Fatal("failed to launch bottom host session")
	}
	sub := m.launchCardSubTab(btmHost, "", "", "", "")
	if sub == nil {
		t.Fatal("launchCardSubTab returned nil")
	}
	if sub.AgentID != "shell" {
		t.Fatalf("bottom card sub-tab launched agent %q, want BottomDefault \"shell\" (not TopDefault \"codex\")", sub.AgentID)
	}
}

func TestCanvasCardsContextMenuExposesAddSubTab(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutCanvas
	m.codeWS.Data.Canvas.Initialized = true
	m.codeWS.Data.Canvas.Zoom = 1.0
	m.codeWS.Data.Canvas.CamX = 0
	m.codeWS.Data.Canvas.CamY = 0
	m.codeWS.Data.Canvas.Zones = nil
	m.codeWS.Data.Canvas.Windows = nil
	m.term.Sessions = nil

	dir := t.TempDir()
	f := codews.WorkspaceFolder{ID: "fc", Name: "canvas_proj", Path: dir}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{f}
	m.codeWS.Data.ActiveFolderID = f.ID

	// 1. 画布叠放卡片
	s1 := m.launchWorkspaceTerminalCustom(&f, dir, "shell", "", "StackedCard", "win", false, "")
	if s1 == nil {
		t.Fatal("failed to launch stacked canvas card")
	}
	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		m.renderWorkspaceCanvasLayout(p)
	}, 1440, 900)
	tt.Frame()

	if err := tt.RightClick("StackedCard"); err != nil {
		t.Fatalf("right-click stacked canvas card header failed: %v", err)
	}
	if items := testerMenuItems(tt); !slices.Contains(items, i18n.T("t_codews_dock_card_add_subtab")) {
		t.Fatalf("stacked canvas card context menu missing %q: %v", i18n.T("t_codews_dock_card_add_subtab"), items)
	}
	testerCloseMenu(tt)

	// 2. 脱离叠放成为画布自由卡片
	for i := range m.codeWS.Data.Canvas.Windows {
		if m.codeWS.Data.Canvas.Windows[i].SessionID == s1.ID {
			m.codeWS.Data.Canvas.Windows[i].StackGroup = ""
			m.codeWS.Data.Canvas.Windows[i].X = 60
			m.codeWS.Data.Canvas.Windows[i].Y = 80
		}
	}
	uikit.BumpUI()
	tt.Frame()
	if err := tt.RightClick("StackedCard"); err != nil {
		t.Fatalf("right-click free canvas card header failed: %v", err)
	}
	if items := testerMenuItems(tt); !slices.Contains(items, i18n.T("t_codews_dock_card_add_subtab")) {
		t.Fatalf("free canvas card context menu missing %q: %v", i18n.T("t_codews_dock_card_add_subtab"), items)
	}
	tt.CloseMenu()
}

func TestDockCloseForegroundCardPasteTargetFollowsVisibleTop(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.Dock.TopMode = "stack"
	m.codeWS.Data.Dock.BottomCollapsed = true
	m.codeWS.Data.Dock.BottomScopeProject = true
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockBottomZones = nil
	m.codeWS.DockTopStacks = nil

	dir := t.TempDir()
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "fa", Name: "alpha", Path: dir}}
	m.codeWS.Data.ActiveFolderID = "fa"

	t1 := m.LaunchDockTerminalInDir("fa", dir, "top", "shell", "win")
	t2 := m.LaunchDockTerminalInDir("fa", dir, "top", "shell", "win")
	t3 := m.LaunchDockTerminalInDir("fa", dir, "top", "shell", "win")
	if t1 == nil || t2 == nil || t3 == nil {
		t.Fatal("failed to launch T1/T2/T3")
	}

	// 选中最早的 T1 后关闭它：顶部叠放自动回退显示最新前台卡片 T3，输入/粘贴目标必须同步为 T3（绝不能退回隐藏的 T2）
	m.selectDockTopSession(t1.ID)
	m.closeTerminalSession(t1.ID)
	m.ensureDockSynced()

	st := m.ensureDefaultDockTopStack()
	_, stList := m.dockStackScopedSessions(st)
	frontID := m.dockTopStackActiveID(st, stList, "fa")
	if frontID != t3.ID {
		t.Fatalf("rendered front card = %q, want %q", frontID, t3.ID)
	}
	if got := m.workspaceActiveTerminalSession(); got == nil || got.ID != t3.ID {
		t.Fatalf("after closing front T1, paste target = %v, want visible front %s (not hidden %s)", got, t3.ID, t2.ID)
	}

	// 当顶部处于源码模式且底部已折叠时，画面无任何可见终端，无论是否开启项目隔离都必须返回 nil
	m.codeWS.Data.Dock.TopMode = "code"
	m.codeWS.Data.Dock.BottomCollapsed = true
	for _, scopeProj := range []bool{true, false} {
		m.codeWS.Data.Dock.BottomScopeProject = scopeProj
		if got := m.workspaceActiveTerminalSession(); got != nil {
			t.Fatalf("both terminal areas hidden (scopeProj=%v): expected nil paste target, got %s", scopeProj, got.ID)
		}
	}
}

func TestDockCardSubTabInChildFolderDoesNotLeakOrCrossClose(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.Dock.BottomScopeProject = true
	m.codeWS.Data.Dock.BottomCollapsed = false
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil
	m.term.Workspaces = nil
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockBottomZones = nil
	m.codeWS.DockTopStacks = nil
	m.codeWS.CardTabGroups = map[string]*termCardTabGroup{}

	parentDir := t.TempDir()
	childDir := filepath.Join(parentDir, "child")
	if err := os.MkdirAll(childDir, 0o755); err != nil {
		t.Fatalf("mkdir child: %v", err)
	}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "a", Name: "parent", Path: parentDir},
		{ID: "b", Name: "child", Path: childDir},
	}
	m.syncWorkspaceFoldersToTerminalProjects()

	// 在父项目 A 底部启动卡片并新增子标签，随后子标签进入 A\child 目录
	m.codeWS.Data.ActiveFolderID = "a"
	hostA := m.LaunchDockTerminalInDir("a", parentDir, "bottom", "shell", "win")
	if hostA == nil {
		t.Fatal("failed to launch parent bottom card")
	}
	subTab := m.launchCardSubTab(hostA, "win", "shell", "", "")
	if subTab == nil {
		t.Fatal("failed to launch sub-tab")
	}
	subTab.ProjectID = ""
	if ap := subTab.activePane(); ap != nil {
		ap.ReportedCWD = childDir
		ap.WorkDir = childDir
		ap.Spec.DisplayDir = childDir
	}
	if ap := hostA.activePane(); ap != nil {
		ap.Running = false
		ap.Exited = true
	}
	if ap := subTab.activePane(); ap != nil {
		ap.Running = false
		ap.Exited = true
	}

	// 整张卡片必须仅归属于父项目 A，绝不能出现在子项目 B
	m.codeWS.Data.ActiveFolderID = "a"
	_, visA, _, _, _ := m.dockBottomScopedView()
	if len(visA) != 1 || visA[0].ID != hostA.ID {
		t.Fatalf("parent folder bottom list = %+v, want [hostA]", visA)
	}
	m.codeWS.Data.ActiveFolderID = "b"
	_, visB, _, _, _ := m.dockBottomScopedView()
	if len(visB) != 0 {
		t.Fatalf("child folder leaked parent card via sub-tab: visB=%+v", visB)
	}
	folderTerms, _ := m.aggregateSidebarFolderSessions(m.codeWS.Data.Folders)
	if len(folderTerms["b"]) != 0 {
		t.Fatalf("sidebar leaked parent card sub-tab into child folder: %+v", folderTerms["b"])
	}

	// 在子项目 B 执行“关闭底部终端”，父项目 A 的宿主与子标签必须毫发无损
	m.requestCloseDockBottom()
	if m.workspaceFindSessionByID(hostA.ID) == nil || m.workspaceFindSessionByID(subTab.ID) == nil {
		t.Fatal("closing child folder bottom terminals mistakenly removed parent-owned card sessions")
	}
}

func TestDockWSLDistroIdentityAndLinuxCaseSensitivity(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.Dock.BottomScopeProject = true
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil
	m.term.Workspaces = nil

	// 1. 跨发行版同名路径严格隔离：Ubuntu 与 Debian 均存在 /home/ssx/repo
	ubuntuUNC := `\\wsl.localhost\Ubuntu\home\ssx\repo`
	debianUNC := `\\wsl.localhost\Debian\home\ssx\repo`
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "ubuntu", Name: "ubuntu_repo", Path: ubuntuUNC},
		{ID: "debian", Name: "debian_repo", Path: debianUNC},
	}
	m.term.Workspaces = []termkit.ProjectWorkspace{
		{ID: "proj_ubuntu", Name: "ubuntu_repo", WindowsDir: ubuntuUNC, WSLDir: "/home/ssx/repo", WSLDistro: "Ubuntu"},
		{ID: "proj_debian", Name: "debian_repo", WindowsDir: debianUNC, WSLDir: "/home/ssx/repo", WSLDistro: "Debian"},
	}

	if got := m.matchWorkspaceFolderProjectID(ubuntuUNC); got != "proj_ubuntu" {
		t.Fatalf("matchWorkspaceFolderProjectID(ubuntu) = %q, want proj_ubuntu", got)
	}
	if got := m.matchWorkspaceFolderProjectID(debianUNC); got != "proj_debian" {
		t.Fatalf("matchWorkspaceFolderProjectID(debian) = %q, want proj_debian", got)
	}

	debianSessByProj := &embeddedTermSession{
		ID:           "ts-deb-proj",
		ProjectID:    "proj_debian",
		ActivePaneID: "p1",
		Panes: map[string]*embeddedTermPane{
			"p1": {
				ID:          "p1",
				WorkDir:     "/home/ssx/repo",
				ReportedCWD: "/home/ssx/repo",
				Spec:        termkit.LaunchSpec{DisplayDir: "/home/ssx/repo", IsWSL: true},
			},
		},
	}
	if owner := m.ownerFolderIDForSession(debianSessByProj); owner != "debian" {
		t.Fatalf("Debian session with proj_debian assigned to %q, want debian", owner)
	}

	debianSessByDistro := &embeddedTermSession{
		ID:           "ts-deb-distro",
		Profile:      termkit.Profile{Kind: "wsl", Distro: "Debian"},
		ActivePaneID: "p1",
		Panes: map[string]*embeddedTermPane{
			"p1": {
				ID:          "p1",
				WorkDir:     "/home/ssx/repo/sub",
				ReportedCWD: "/home/ssx/repo/sub",
				Spec:        termkit.LaunchSpec{DisplayDir: "/home/ssx/repo/sub", IsWSL: true, Distro: "Debian"},
			},
		},
	}
	if owner := m.ownerFolderIDForSession(debianSessByDistro); owner != "debian" {
		t.Fatalf("Debian session by distro assigned to %q, want debian", owner)
	}

	// 2. 同发行版下原生 Linux 路径严格区分大小写：/home/ssx/Repo 与 /home/ssx/repo 不合并
	upperUNC := `\\wsl.localhost\Ubuntu\home\ssx\Repo`
	lowerUNC := `\\wsl.localhost\Ubuntu\home\ssx\repo`
	m.term.Workspaces = nil
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "upper", Name: "Repo", Path: upperUNC},
		{ID: "lower", Name: "repo", Path: lowerUNC},
	}
	m.syncWorkspaceFoldersToTerminalProjects()

	upperProj := m.matchWorkspaceFolderProjectID(upperUNC)
	lowerProj := m.matchWorkspaceFolderProjectID(lowerUNC)
	if upperProj == "" || lowerProj == "" || upperProj == lowerProj {
		t.Fatalf("case-different WSL paths must get distinct ProjectWorkspace IDs, got upper=%q lower=%q", upperProj, lowerProj)
	}

	lowerSess := &embeddedTermSession{
		ID:           "ts-lower",
		Profile:      termkit.Profile{Kind: "wsl", Distro: "Ubuntu"},
		ActivePaneID: "p1",
		Panes: map[string]*embeddedTermPane{
			"p1": {
				ID:          "p1",
				WorkDir:     "/home/ssx/repo",
				ReportedCWD: "/home/ssx/repo",
				Spec:        termkit.LaunchSpec{DisplayDir: "/home/ssx/repo", IsWSL: true, Distro: "Ubuntu"},
			},
		},
	}
	if owner := m.ownerFolderIDForSession(lowerSess); owner != "lower" {
		t.Fatalf("lowercase /home/ssx/repo session assigned to %q, want lower (not upper)", owner)
	}
}

func TestCanvasCardRenameMenuRendersInlineInputAndCommits(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutCanvas
	m.codeWS.Data.Canvas.Initialized = true
	m.codeWS.Data.Canvas.Zoom = 1.0
	m.codeWS.Data.Canvas.CamX = 0
	m.codeWS.Data.Canvas.CamY = 0
	m.codeWS.Data.Canvas.Zones = nil
	m.codeWS.Data.Canvas.Windows = nil
	m.term.Sessions = nil

	dir := t.TempDir()
	f := codews.WorkspaceFolder{ID: "fc", Name: "canvas_rename", Path: dir}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{f}
	m.codeWS.Data.ActiveFolderID = f.ID

	s1 := m.launchWorkspaceTerminalCustom(&f, dir, "shell", "", "OldStackCard", "win", false, "")
	if s1 == nil {
		t.Fatal("failed to launch canvas card")
	}

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		m.renderWorkspaceCanvasLayout(p)
	}, 1440, 900)

	// 1. 单卡叠放卡片：右键 -> 重命名 -> 必须渲染可见输入框并支持提交
	tt.Frame()
	if err := tt.RightClick("OldStackCard"); err != nil {
		t.Fatalf("right-click single stacked canvas card failed: %v", err)
	}
	if err := testerChooseMenuItem(tt, i18n.T("t_codews_mt_rename_term")); err != nil {
		t.Fatalf("choose rename on stacked canvas card failed: %v", err)
	}
	tt.Frame()
	if m.codeWS.RenamingTermID != s1.ID {
		t.Fatalf("RenamingTermID = %q, want %q", m.codeWS.RenamingTermID, s1.ID)
	}
	if rect, ok := tt.Find(i18n.T("t_codews_mt_rename_term")); !ok || rect.W <= 0 || rect.H <= 0 {
		t.Fatalf("stacked canvas card rename input not visible after choosing Rename: ok=%v rect=%+v", ok, rect)
	}
	m.codeWS.RenameTermDraft = "RenamedStackCard"
	m.commitRenameWorkspaceTerm(s1)
	if s1.displayTitle() != "RenamedStackCard" {
		t.Fatalf("stacked card title = %q, want RenamedStackCard", s1.displayTitle())
	}

	// 2. 画布自由卡片：右键 -> 重命名 -> 必须渲染可见输入框并支持提交
	for i := range m.codeWS.Data.Canvas.Windows {
		if m.codeWS.Data.Canvas.Windows[i].SessionID == s1.ID {
			m.codeWS.Data.Canvas.Windows[i].StackGroup = ""
			m.codeWS.Data.Canvas.Windows[i].X = 80
			m.codeWS.Data.Canvas.Windows[i].Y = 80
		}
	}
	uikit.BumpUI()
	tt.Frame()
	if err := tt.RightClick("RenamedStackCard"); err != nil {
		t.Fatalf("right-click free canvas card failed: %v", err)
	}
	if err := testerChooseMenuItem(tt, i18n.T("t_codews_mt_rename_term")); err != nil {
		t.Fatalf("choose rename on free canvas card failed: %v", err)
	}
	tt.Frame()
	if rect, ok := tt.Find(i18n.T("t_codews_mt_rename_term")); !ok || rect.W <= 0 || rect.H <= 0 {
		t.Fatalf("free canvas card rename input not visible after choosing Rename: ok=%v rect=%+v", ok, rect)
	}
	m.codeWS.RenameTermDraft = "RenamedFreeCard"
	m.commitRenameWorkspaceTerm(s1)
	if s1.displayTitle() != "RenamedFreeCard" {
		t.Fatalf("free card title = %q, want RenamedFreeCard", s1.displayTitle())
	}
}

func BenchmarkSidebarFolderSessionAggregation52x20(b *testing.B) {
	m := New()
	m.codeWS.Data.Folders = make([]codews.WorkspaceFolder, 0, 52)
	m.term.Workspaces = make([]termkit.ProjectWorkspace, 0, 52)
	for i := 0; i < 40; i++ {
		p := fmt.Sprintf(`D:\work\projects\proj_%02d`, i)
		m.codeWS.Data.Folders = append(m.codeWS.Data.Folders, codews.WorkspaceFolder{
			ID:   fmt.Sprintf("f_%02d", i),
			Name: fmt.Sprintf("proj_%02d", i),
			Path: p,
		})
		m.term.Workspaces = append(m.term.Workspaces, termkit.ProjectWorkspace{
			ID:         fmt.Sprintf("ws_%02d", i),
			Name:       fmt.Sprintf("proj_%02d", i),
			WindowsDir: p,
		})
	}
	for i := 0; i < 12; i++ {
		distro := "Ubuntu"
		if i%2 == 1 {
			distro = "Debian"
		}
		unc := fmt.Sprintf(`\\wsl.localhost\%s\home\ssx\repo_%02d`, distro, i)
		m.codeWS.Data.Folders = append(m.codeWS.Data.Folders, codews.WorkspaceFolder{
			ID:   fmt.Sprintf("fw_%02d", i),
			Name: fmt.Sprintf("repo_%02d", i),
			Path: unc,
		})
		m.term.Workspaces = append(m.term.Workspaces, termkit.ProjectWorkspace{
			ID:         fmt.Sprintf("wsw_%02d", i),
			Name:       fmt.Sprintf("repo_%02d", i),
			WindowsDir: unc,
			WSLDir:     fmt.Sprintf("/home/ssx/repo_%02d", i),
			WSLDistro:  distro,
		})
	}

	m.term.Sessions = make([]*embeddedTermSession, 0, 20)
	for i := 0; i < 14; i++ {
		dir := fmt.Sprintf(`D:\work\projects\proj_%02d\src\pkg`, i*2)
		m.term.Sessions = append(m.term.Sessions, &embeddedTermSession{
			ID:           fmt.Sprintf("ts_%02d", i),
			ProjectID:    fmt.Sprintf("ws_%02d", i*2),
			ActivePaneID: "p1",
			Panes: map[string]*embeddedTermPane{
				"p1": {
					ID:          "p1",
					WorkDir:     dir,
					ReportedCWD: dir,
					Running:     true,
					Spec:        termkit.LaunchSpec{DisplayDir: dir},
				},
			},
		})
	}
	for i := 0; i < 6; i++ {
		distro := "Ubuntu"
		if i%2 == 1 {
			distro = "Debian"
		}
		dir := fmt.Sprintf("/home/ssx/repo_%02d/internal", i)
		m.term.Sessions = append(m.term.Sessions, &embeddedTermSession{
			ID:           fmt.Sprintf("ts_w_%02d", i),
			ProjectID:    fmt.Sprintf("wsw_%02d", i),
			Profile:      termkit.Profile{Kind: "wsl", Distro: distro},
			ActivePaneID: "p1",
			Panes: map[string]*embeddedTermPane{
				"p1": {
					ID:          "p1",
					WorkDir:     dir,
					ReportedCWD: dir,
					Running:     true,
					Spec:        termkit.LaunchSpec{DisplayDir: dir, IsWSL: true, Distro: distro},
				},
			},
		})
	}

	folders := m.sortedCodeFolders()
	// 预热一次，模拟稳态每帧渲染（与 UI 60/120fps 热路径一致）
	_, _ = m.aggregateSidebarFolderSessions(folders)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = m.aggregateSidebarFolderSessions(folders)
	}
}

func TestDockBottomMergeUnsplitAllEightPaneAndTearOut(t *testing.T) {
	prev := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prev) })

	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.DockDemoSeeded = true
	m.codeWS.Data.Dock.BottomCollapsed = false
	m.codeWS.Data.Dock.BottomSidebarCollapsed = false
	m.term.Sessions = nil
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockBottomVisible = map[string]bool{}
	m.codeWS.DockBottomZones = nil
	m.codeWS.DockActiveBottomZoneID = ""
	m.codeWS.DockFocusedBottomID = ""

	// 1. 新建 2 个独立底部终端区，测试合并组合 -> 2 栏分屏
	s1 := m.launchDockPresetTerminal("bottom")
	s2 := m.launchDockPresetTerminal("bottom")
	if s1 == nil || s2 == nil {
		t.Fatal("launch bottom sessions failed")
	}
	z1 := m.findDockBottomZoneByPane(s1.ID)
	z2 := m.findDockBottomZoneByPane(s2.ID)
	if z1 == nil || z2 == nil || z1.ID == z2.ID {
		t.Fatalf("expected 2 separate bottom zones, got z1=%v z2=%v", z1, z2)
	}
	if !m.mergeDockBottomPaneIntoZone(s2.ID, z1.ID) {
		t.Fatal("mergeDockBottomPaneIntoZone failed")
	}
	if len(m.codeWS.DockBottomZones) != 1 || len(m.codeWS.DockBottomZones[0].PaneIDs) != 2 {
		t.Fatalf("expected merged zone with 2 panes, got zones=%d panes=%v", len(m.codeWS.DockBottomZones), m.codeWS.DockBottomZones[0].PaneIDs)
	}

	// 2. 验证 2 栏分组下，继续分屏按钮仍可见并可连续分屏至 8 栏上限
	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pDark.Canvas)).Children(func() {
			m.renderDockBottomArea(pDark)
		})
	}, 1280, 420)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	if _, ok := tt.Find(i18n.T("t_codews_dock_split_pane")); !ok {
		t.Fatal("expected split button still visible in 2-pane split group")
	}
	for i := 2; i < dockBottomMaxSplitLen; i++ {
		if sp := m.splitDockBottomZone(z1.ID); sp == nil {
			t.Fatalf("splitDockBottomZone at pane %d returned nil", i+1)
		}
	}
	if got := len(m.findDockBottomZone(z1.ID).PaneIDs); got != dockBottomMaxSplitLen || dockBottomMaxSplitLen != 8 {
		t.Fatalf("expected zone to reach 8 panes, got %d (max=%d)", got, dockBottomMaxSplitLen)
	}

	// 3. 弹出悬浮窗 -> 从主窗移除并进入 TearOutWindows（默认置顶） -> 渲染浮窗 -> 切换置顶 -> 吸回原分屏区
	if err := m.TearOutWorkspaceSession(s2.ID, true, false); err != nil {
		t.Fatalf("TearOutWorkspaceSession failed: %v", err)
	}
	if m.findDockBottomZoneByPane(s2.ID) != nil {
		t.Fatal("torn-out session must not remain in main DockBottomZones")
	}
	entry := m.term.TearOutWindows[s2.ID]
	if entry == nil || !entry.Pinned {
		t.Fatalf("expected tear-out entry pinned=true, got %+v", entry)
	}
	ttFloat := ui.NewTester(func() {
		m.renderWorkspaceTearOutWindow(entry)
	}, 900, 520)
	ttFloat.Frame()
	m.ToggleWorkspaceTearOutPinned(s2.ID)
	if entry.Pinned {
		t.Fatal("expected ToggleWorkspaceTearOutPinned to unpin")
	}
	m.ReattachWorkspaceSession(s2.ID)
	if len(m.term.TearOutWindows) != 0 {
		t.Fatalf("expected TearOutWindows empty after reattach, got %d", len(m.term.TearOutWindows))
	}
	if rz := m.findDockBottomZoneByPane(s2.ID); rz == nil || rz.ID != z1.ID {
		t.Fatalf("expected reattached session back in original zone %s, got %+v", z1.ID, rz)
	}

	// 4. 全部拆分为独立终端区
	m.unsplitAllDockBottomZone(z1.ID)
	if len(m.codeWS.DockBottomZones) != 8 {
		t.Fatalf("expected 8 separate zones after unsplitAllDockBottomZone, got %d", len(m.codeWS.DockBottomZones))
	}
}

func TestDockBottomSplitWithEnvAndHorizontalCardTabZeroRebuild(t *testing.T) {
	prev := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prev) })

	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockBottomVisible = map[string]bool{}
	m.codeWS.DockBottomZones = nil
	m.codeWS.CardTabGroups = map[string]*termCardTabGroup{}
	m.term.Profiles = []termkit.Profile{
		{ID: "win-pwsh", Name: "PowerShell 7", Kind: "windows", Program: "pwsh.exe", OSFamily: "windows11", IsDefault: true},
		{ID: "win-gitbash", Name: "Git Bash", Kind: "windows", Program: "bash.exe", OSFamily: "windows11"},
		{ID: "wsl-ubuntu", Name: "Ubuntu-22.04", Kind: "wsl", Distro: "Ubuntu-22.04", Program: "wsl.exe", OSFamily: "ubuntu"},
	}

	// 1. 底部终端区支持一键默认分屏 + 按指定 Shell / WSL / Agent 分屏到同一分屏组
	s1 := m.launchDockPresetTerminal("bottom")
	if s1 == nil {
		t.Fatal("failed to launch initial bottom pane")
	}
	z1 := m.findDockBottomZoneByPane(s1.ID)
	if z1 == nil {
		t.Fatal("expected initial bottom zone")
	}
	sWSL := m.splitDockBottomZoneWith(z1.ID, "wsl:Ubuntu-22.04", "shell")
	if sWSL == nil || !isSessionWSL(sWSL) {
		t.Fatalf("expected WSL split session, got %+v", sWSL)
	}
	sGitBash := m.splitDockBottomZoneWith(z1.ID, "profile:win-gitbash", "shell")
	if sGitBash == nil || sGitBash.Profile.ID != "win-gitbash" {
		t.Fatalf("expected Git Bash split session, got %+v", sGitBash)
	}
	sAgent := m.splitDockBottomZoneWith(z1.ID, "wsl:Ubuntu-22.04", "claude")
	if sAgent == nil || !isSessionWSL(sAgent) || sAgent.activePane() == nil || sAgent.activePane().Command != "claude" {
		t.Fatalf("expected WSL Claude split session, got %+v", sAgent)
	}
	if got := len(m.findDockBottomZone(z1.ID).PaneIDs); got != 4 {
		t.Fatalf("expected all 4 multi-env split sessions in same zone, got %d", got)
	}

	// 2. 卡内跨环境分屏（Windows -> WSL）自动转换工作目录与 Env
	if ap := s1.activePane(); ap != nil {
		ap.WorkDir = `D:\code\ssx\agent_deck`
	}
	if err := m.splitEmbeddedTerminalPaneWithTarget(s1, s1.activePane(), termkit.SplitVertical, "wsl:Ubuntu-22.04", ""); err != nil {
		t.Fatalf("splitEmbeddedTerminalPaneWithTarget failed: %v", err)
	}
	newPane := s1.activePane()
	if newPane == nil || newPane.Env.Kind != envscan.KindWSL || newPane.WorkDir != "/mnt/d/code/ssx/agent_deck" {
		t.Fatalf("expected cross-env split pane in WSL /mnt/d/code/ssx/agent_deck, got env=%+v dir=%q", newPane.Env, newPane.WorkDir)
	}

	// 3. 验证横向卡片子标签切换：0 个标签按钮节点销毁重建、不轰炸 sidebarRev、且正确设置 PendingFocus
	sub2 := m.launchCardSubTab(s1, "win", "shell", "", "")
	sub3 := m.launchCardSubTab(s1, "wsl:Ubuntu-22.04", "shell", "", "")
	if sub2 == nil || sub3 == nil {
		t.Fatal("failed to create horizontal sub-tabs")
	}
	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Align(s.Center), s.Background(pDark.Card)).Children(func() {
			m.renderCardHeaderTabArea(pDark, "test-hdr", s1, nil)
		})
	}, 900, 40)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	beforeStats := tt.Stats()
	beforeSidebar := m.sidebarRev.Peek()
	if ap := sub2.activePane(); ap != nil {
		ap.PendingFocus = false
	}
	m.selectCardTab(s1.ID, sub2.ID)
	tt.Frame()

	if m.sidebarRev.Peek() != beforeSidebar {
		t.Fatalf("selectCardTab must not bump sidebarRev: before=%d after=%d", beforeSidebar, m.sidebarRev.Peek())
	}
	if ap := sub2.activePane(); ap == nil || !ap.PendingFocus {
		t.Fatalf("selectCardTab must set PendingFocus=true when target pane is unmounted")
	}
	if delta := tt.Stats().Made - beforeStats.Made; delta != 0 {
		t.Fatalf("expected 0 tab widgets rebuilt when switching horizontal card tabs, got Made delta=%d", delta)
	}
}

func TestWorkspaceFloatingTerminalPersistenceLookupDragAndAutoFocus(t *testing.T) {
	prev := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prev) })

	m, h := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockBottomVisible = map[string]bool{}
	m.codeWS.DockBottomZones = nil
	m.codeWS.CardTabGroups = map[string]*termCardTabGroup{}

	s1 := m.launchDockPresetTerminal("bottom")
	s2 := m.launchDockPresetTerminal("bottom")
	if s1 == nil || s2 == nil {
		t.Fatal("failed to launch bottom sessions")
	}
	s1.CustomTitle = "Floating-Single"
	if ap := s1.activePane(); ap != nil {
		ap.Elevated = false
		ap.DemoLines = []string{"line-alpha", "line-beta"}
	}

	// 验证切回底部终端区自动设置 PendingFocus
	if ap := s2.activePane(); ap != nil {
		ap.PendingFocus = false
	}
	z2 := m.findDockBottomZoneByPane(s2.ID)
	m.selectDockBottomPane(z2.ID, s2.ID)
	if ap := s2.activePane(); ap == nil || !ap.PendingFocus {
		t.Fatal("expected selectDockBottomPane to set PendingFocus=true for unmounted pane")
	}

	// #6 (单标签): 拖拽底部终端标题栏文字 (titleBtn) 到主窗外即可自动弹出悬浮窗
	z1 := m.findDockBottomZoneByPane(s1.ID)
	m.selectDockBottomPane(z1.ID, s1.ID)
	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pDark.Canvas)).Children(func() {
			m.renderDockBottomArea(pDark)
		})
	}, 1100, 420)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	titleRect, ok := tt.Find("Floating-Single")
	if !ok {
		t.Fatal("expected bottom single title rendered")
	}
	tt.Press(titleRect.Center(), 0)
	tt.MoveTo(ui.Point{X: -48, Y: -48})
	tt.Release(ui.Point{X: -48, Y: -48})
	tt.Frame()
	if m.term.TearOutWindows[s1.ID] == nil {
		t.Fatalf("expected dragging bottom terminal title outside window to create floating window for %s", s1.ID)
	}

	// #1: 悬浮状态退出保存时（含仅剩悬浮会话、主列表为空的场景），必须保留重启恢复记录与输出预览
	prevDemo := h.demo
	h.demo = false
	saved := m.captureSavedWorkspaceTerminals()
	h.demo = prevDemo
	var foundSaved *codews.PersistedWorkspaceTerm
	for i := range saved {
		if saved[i].SessionID == s1.ID {
			foundSaved = &saved[i]
			break
		}
	}
	if foundSaved == nil {
		t.Fatalf("expected floating session %s in captureSavedWorkspaceTerminals, got %+v", s1.ID, saved)
	}
	if foundSaved.CustomTitle != "Floating-Single" || foundSaved.DockZone != "bottom" || len(foundSaved.RestoredTail) == 0 {
		t.Fatalf("unexpected persisted floating record: %+v", foundSaved)
	}

	// #2: 悬浮后 findTerminalSession 必须仍能查到该会话（支持退出/标题/通知回调、重启与关闭）
	if got := m.findTerminalSession(s1.ID); got != s1 {
		t.Fatalf("expected findTerminalSession(%s) to return floating session, got %v", s1.ID, got)
	}
	// 验证回调可正常写入悬浮会话状态且吸回后不丢失
	if ap := m.findTerminalSession(s1.ID).activePane(); ap != nil {
		ap.Running = false
		ap.Exited = true
		ap.ExitCode = 7
	}
	m.ReattachWorkspaceSession(s1.ID)
	if ap := s1.activePane(); ap == nil || !ap.Exited || ap.ExitCode != 7 {
		t.Fatalf("expected floating session state preserved across reattach, got %+v", ap)
	}

	// #6 (多标签): 拖拽横向子标签到主窗外也能直接弹出该子标签为独立悬浮窗
	sub := m.launchCardSubTab(s1, "win", "shell", "", "")
	if sub == nil {
		t.Fatal("failed to launch card sub-tab")
	}
	sub.CustomTitle = "Drag-Sub-Tab"
	m.dockRev.Bump()
	m.termRev.Bump()
	tt.Frame()
	subRect, ok := tt.Find("Drag-Sub-Tab")
	if !ok {
		t.Fatal("expected horizontal sub-tab Drag-Sub-Tab rendered")
	}
	tt.Press(subRect.Center(), 0)
	tt.MoveTo(ui.Point{X: -48, Y: -48})
	tt.Release(ui.Point{X: -48, Y: -48})
	tt.Frame()
	if m.term.TearOutWindows[sub.ID] == nil {
		t.Fatalf("expected dragging horizontal sub-tab outside window to create floating window for %s", sub.ID)
	}

	// #2 (关闭悬浮会话): closeTerminalSession 应干净销毁悬浮窗并移出 TearOutWindows
	m.closeTerminalSession(sub.ID)
	if m.term.TearOutWindows[sub.ID] != nil {
		t.Fatalf("expected closeTerminalSession to remove floating session %s from TearOutWindows", sub.ID)
	}
}

func TestDockBottomHoverPopoverMenuSurvivesPointerLeave(t *testing.T) {
	prev := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prev) })

	m, _ := newTestCodeWSModule(t, true)
	defer func() { _ = m.Shutdown(context.Background()) }()
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.DockDemoSeeded = true
	m.codeWS.Data.Dock.BottomSidebarCollapsed = false
	m.term.Sessions = nil
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockBottomVisible = map[string]bool{}
	m.codeWS.DockBottomZones = nil
	m.codeWS.DockActiveBottomZoneID = ""
	m.codeWS.DockFocusedBottomID = ""

	tmp := t.TempDir()
	dirAlpha := filepath.Join(tmp, "alpha_zone")
	dirBeta := filepath.Join(tmp, "beta_zone")
	_ = os.MkdirAll(dirAlpha, 0o755)
	_ = os.MkdirAll(dirBeta, 0o755)

	s1 := m.launchDockPresetTerminal("bottom")
	s2 := m.launchDockPresetTerminal("bottom")
	if s1 == nil || s2 == nil {
		t.Fatal("launch bottom sessions failed")
	}
	s1.CustomTitle = "Zone-Alpha"
	s2.CustomTitle = "Zone-Beta"
	if ap := s1.activePane(); ap != nil {
		ap.WorkDir = dirAlpha
	}
	if ap := s2.activePane(); ap != nil {
		ap.WorkDir = dirBeta
	}
	z1 := m.findDockBottomZoneByPane(s1.ID)
	z2 := m.findDockBottomZoneByPane(s2.ID)
	if z1 == nil || z2 == nil || z1.ID == z2.ID {
		t.Fatalf("expected 2 separate bottom zones, got z1=%v z2=%v", z1, z2)
	}
	// 激活 z2，使 z1 处于非激活状态（其行操作按钮仅在悬停时挂载）
	m.selectDockBottomPane(z2.ID, s2.ID)
	alphaLabel := m.dockBottomZoneSummaryLabel(z1)
	betaLabel := m.dockBottomZoneSummaryLabel(z2)

	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Current().SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pDark.Canvas)).Children(func() {
			m.renderDockBottomArea(pDark)
		})
	}, 1280, 440)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked reads before hover, got %v", got)
	}

	// 1. 悬停非激活单栏行 alphaLabel -> 显现「并入分屏组」按钮 -> 点击展开 PopoverMenu
	rowRect, ok := tt.Find(alphaLabel)
	if !ok {
		t.Fatalf("expected inactive %q row rendered in right list", alphaLabel)
	}
	tt.MoveTo(rowRect.Center())
	tt.Frame()

	mergeLbl := i18n.T("t_codews_dock_merge_into_menu")
	mgRect, ok := tt.Find(mergeLbl)
	if !ok {
		t.Fatalf("expected hover merge button %q mounted on inactive row", mergeLbl)
	}
	tt.Press(mgRect.Center(), 0)
	tt.Release(mgRect.Center())
	tt.Frame()

	// 2. 将指针移出 alphaLabel 行到远离原行的空白处（触发 row.OnHover(false)），菜单必须保持展开不得消失
	tt.MoveTo(ui.Point{X: 20, Y: 20})
	tt.Frame()
	var menuItemRect ui.Rect
	for _, a := range tt.AccessAll() {
		if a.Role == ui.RoleMenuItem && !a.Offscreen && a.Name == betaLabel {
			menuItemRect = a.Bounds
			break
		}
	}
	if menuItemRect.W == 0 {
		t.Fatalf("expected popover merge menu item %q to stay open after pointer left row; menuItems=%v", betaLabel, testerMenuItems(tt))
	}

	// 3. 移动指针到菜单项并点击，验证成功将 s1 并入 z2 分屏组
	tt.MoveTo(menuItemRect.Center())
	tt.Frame()
	tt.Press(menuItemRect.Center(), 0)
	tt.Release(menuItemRect.Center())
	tt.Frame()

	if len(m.codeWS.DockBottomZones) != 1 || len(m.codeWS.DockBottomZones[0].PaneIDs) != 2 {
		t.Fatalf("expected Zone-Alpha merged into Zone-Beta split group, got zones=%d panes=%v", len(m.codeWS.DockBottomZones), m.codeWS.DockBottomZones[0].PaneIDs)
	}

	// 4. 在 2 栏分屏组中，s1 已聚焦、s2 为非聚焦子行；悬停非聚焦子行 s2 -> 点击分屏下拉 ▾ -> 移走鼠标菜单仍保持展开
	splitAria := i18n.T("t_codews_dock_split_env_aria")
	var childRowRect ui.Rect
	for _, a := range tt.AccessAll() {
		if !a.Offscreen && a.Name == betaLabel && a.Bounds.X > 900 {
			childRowRect = a.Bounds
		}
	}
	if childRowRect.W == 0 {
		t.Fatalf("expected %q child row rendered in right zone list", betaLabel)
	}
	tt.MoveTo(childRowRect.Center())
	tt.Frame()

	var childSplitRect ui.Rect
	for _, a := range tt.AccessAll() {
		if !a.Offscreen && a.Name == splitAria && a.Bounds.X > 900 && a.Bounds.Y >= childRowRect.Y-14 && a.Bounds.Y <= childRowRect.Y+childRowRect.H+14 {
			childSplitRect = a.Bounds
			break
		}
	}
	if childSplitRect.W == 0 {
		t.Fatalf("expected hover split dropdown button on unfocused child row, childRow=%+v", childRowRect)
	}
	tt.Press(childSplitRect.Center(), 0)
	tt.Release(childSplitRect.Center())
	tt.Frame()

	// 移走鼠标触发 childRow.OnHover(false)，验证弹出菜单项依然存活
	tt.MoveTo(ui.Point{X: 20, Y: 20})
	tt.Frame()
	if items := testerMenuItems(tt); !slices.Contains(items, i18n.T("t_codews_dock_set_default_menu")) {
		t.Fatalf("expected split dropdown popover menu on unfocused child row to stay open after pointer left row; menuItems=%v", items)
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked reads after popover hover test, got %v", got)
	}
}

func TestDockBottomSplitZonesPersistAndRestoreAcrossRestart(t *testing.T) {
	tmp := t.TempDir()
	projDir := filepath.Join(tmp, "proj_dock_persist")
	_ = os.MkdirAll(projDir, 0o755)
	folder := codews.WorkspaceFolder{ID: "wsf-dock-persist", Name: "proj_dock_persist", Path: projDir}

	mod1, h1 := newTestCodeWSModule(t, false)
	defer func() { _ = mod1.Shutdown(context.Background()) }()
	h1.dataDir = tmp
	mod1.codeWS.Data.LayoutMode = codews.LayoutDock
	mod1.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod1.codeWS.Data.ActiveFolderID = folder.ID
	mod1.term.Sessions = nil
	mod1.codeWS.DockPlacement = map[string]string{}
	mod1.codeWS.DockBottomVisible = map[string]bool{}
	mod1.codeWS.DockBottomZones = nil

	// 创建 3 个底部终端，并将 s3 合并到 s1 所在分屏区，形成：
	// zone 0: [LeftPane, RightPane] (同一行并排分屏组)
	// zone 1: [SoloPane]
	s1 := mod1.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "LeftPane", "win", false, "bottom")
	s2 := mod1.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "SoloPane", "win", false, "bottom")
	s3 := mod1.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "RightPane", "win", false, "bottom")
	if s1 == nil || s2 == nil || s3 == nil {
		t.Fatal("failed to launch test bottom terminals")
	}
	s1.CustomTitle = "LeftPane"
	s2.CustomTitle = "SoloPane"
	s3.CustomTitle = "RightPane"
	z1 := mod1.findDockBottomZoneByPane(s1.ID)
	if z1 == nil || !mod1.mergeDockBottomPaneIntoZone(s3.ID, z1.ID) {
		t.Fatal("failed to merge s3 into z1")
	}
	// 聚焦第一个分屏组的 LeftPane，验证重启后活跃区与聚焦窗格同样保真
	mod1.selectDockBottomPane(z1.ID, s1.ID)

	saved := mod1.captureSavedWorkspaceTerminals()
	if len(saved) != 3 {
		t.Fatalf("expected 3 saved terminals, got %d", len(saved))
	}
	if saved[0].CustomTitle != "LeftPane" || saved[0].DockZone != "bottom:0" || !saved[0].WasActive {
		t.Fatalf("unexpected saved[0]: %+v", saved[0])
	}
	if saved[1].CustomTitle != "RightPane" || saved[1].DockZone != "bottom:0" {
		t.Fatalf("unexpected saved[1]: %+v", saved[1])
	}
	if saved[2].CustomTitle != "SoloPane" || saved[2].DockZone != "bottom:1" {
		t.Fatalf("unexpected saved[2]: %+v", saved[2])
	}

	// 重启恢复到全新模块：验证两个分屏区结构、同区窗格顺序与活跃分屏区完全还原
	mod2, h2 := newTestCodeWSModule(t, false)
	defer func() { _ = mod2.Shutdown(context.Background()) }()
	h2.dataDir = tmp
	mod2.codeWS.Data.LayoutMode = codews.LayoutDock
	mod2.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod2.codeWS.Data.ActiveFolderID = folder.ID
	mod2.codeWS.Data.SavedTerminals = saved
	mod2.restoreSavedWorkspaceTerminals()
	mod2.ensureDockSynced()

	if len(mod2.codeWS.DockBottomZones) != 2 {
		t.Fatalf("expected 2 restored bottom zones, got %d", len(mod2.codeWS.DockBottomZones))
	}
	rz0 := mod2.codeWS.DockBottomZones[0]
	rz1 := mod2.codeWS.DockBottomZones[1]
	if len(rz0.PaneIDs) != 2 || len(rz1.PaneIDs) != 1 {
		t.Fatalf("expected restored zone sizes [2, 1], got [%d, %d]", len(rz0.PaneIDs), len(rz1.PaneIDs))
	}
	p0 := mod2.workspaceFindSessionByID(rz0.PaneIDs[0])
	p1 := mod2.workspaceFindSessionByID(rz0.PaneIDs[1])
	p2 := mod2.workspaceFindSessionByID(rz1.PaneIDs[0])
	if p0 == nil || p1 == nil || p2 == nil {
		t.Fatalf("missing restored sessions: %v %v %v", p0, p1, p2)
	}
	if p0.displayTitle() != "LeftPane" || p1.displayTitle() != "RightPane" || p2.displayTitle() != "SoloPane" {
		t.Fatalf("unexpected restored pane titles: [%q, %q] / [%q]", p0.displayTitle(), p1.displayTitle(), p2.displayTitle())
	}
	if mod2.codeWS.DockActiveBottomZoneID != rz0.ID || mod2.codeWS.DockFocusedBottomID != p0.ID {
		t.Fatalf("expected active bottom zone %s pane %s, got zone=%s pane=%s", rz0.ID, p0.ID, mod2.codeWS.DockActiveBottomZoneID, mod2.codeWS.DockFocusedBottomID)
	}

	// 场景预设保存与恢复同样保留底部同一分屏区组合
	preset := mod1.SaveCurrentWorkspaceScenePreset("split-bottom-scene")
	mod3, h3 := newTestCodeWSModule(t, false)
	defer func() { _ = mod3.Shutdown(context.Background()) }()
	h3.dataDir = tmp
	mod3.codeWS.Data.LayoutMode = codews.LayoutDock
	mod3.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod3.codeWS.Data.ActiveFolderID = folder.ID
	mod3.codeWS.Data.ScenePresets = []codews.ScenePreset{preset}
	if !mod3.RestoreWorkspaceScenePreset(preset.ID) {
		t.Fatal("RestoreWorkspaceScenePreset returned false")
	}
	mod3.ensureDockSynced()
	if len(mod3.codeWS.DockBottomZones) != 2 || len(mod3.codeWS.DockBottomZones[0].PaneIDs) != 2 || len(mod3.codeWS.DockBottomZones[1].PaneIDs) != 1 {
		t.Fatalf("expected ScenePreset restore to preserve [2, 1] bottom zones, got %d zones", len(mod3.codeWS.DockBottomZones))
	}

	// 兼容旧版纯 "bottom" 记录：仍拆分为独立区不误合并
	mod4, h4 := newTestCodeWSModule(t, false)
	defer func() { _ = mod4.Shutdown(context.Background()) }()
	h4.dataDir = tmp
	mod4.codeWS.Data.LayoutMode = codews.LayoutDock
	mod4.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod4.codeWS.Data.ActiveFolderID = folder.ID
	mod4.codeWS.Data.SavedTerminals = []codews.PersistedWorkspaceTerm{
		{FolderID: folder.ID, FolderPath: projDir, WorkDir: projDir, Title: "LegacyA", Target: "win", DockZone: "bottom", WasActive: true},
		{FolderID: folder.ID, FolderPath: projDir, WorkDir: projDir, Title: "LegacyB", Target: "win", DockZone: "bottom"},
	}
	mod4.restoreSavedWorkspaceTerminals()
	mod4.ensureDockSynced()
	if len(mod4.codeWS.DockBottomZones) != 2 {
		t.Fatalf("expected legacy plain bottom records to restore into 2 separate zones, got %d", len(mod4.codeWS.DockBottomZones))
	}
}

func TestDockBottomSplitZonesSurviveCanvasModeRestart(t *testing.T) {
	tmp := t.TempDir()
	projDir := filepath.Join(tmp, "proj_canvas_restart")
	_ = os.MkdirAll(projDir, 0o755)
	folder := codews.WorkspaceFolder{ID: "wsf-canvas-restart", Name: "proj_canvas_restart", Path: projDir}

	mod1, h1 := newTestCodeWSModule(t, false)
	defer func() { _ = mod1.Shutdown(context.Background()) }()
	h1.dataDir = tmp
	mod1.codeWS.Data.LayoutMode = codews.LayoutDock
	mod1.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod1.codeWS.Data.ActiveFolderID = folder.ID
	mod1.term.Sessions = nil
	mod1.codeWS.DockPlacement = map[string]string{}
	mod1.codeWS.DockBottomVisible = map[string]bool{}
	mod1.codeWS.DockBottomZones = nil

	sA := mod1.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "Pane-A", "win", false, "bottom")
	sB := mod1.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "Pane-B", "win", false, "bottom")
	if sA == nil || sB == nil {
		t.Fatal("failed to launch sessions")
	}
	sA.CustomTitle = "Pane-A"
	sB.CustomTitle = "Pane-B"
	zA := mod1.findDockBottomZoneByPane(sA.ID)
	if zA == nil || !mod1.mergeDockBottomPaneIntoZone(sB.ID, zA.ID) {
		t.Fatal("failed to merge Pane-B into Pane-A")
	}

	// 切到画布模式后退出保存
	mod1.codeWS.Data.LayoutMode = codews.LayoutCanvas
	saved := mod1.captureSavedWorkspaceTerminals()
	if len(saved) != 2 || saved[0].CustomTitle != "Pane-A" || saved[1].CustomTitle != "Pane-B" || saved[0].DockZone != "bottom:0" || saved[1].DockZone != "bottom:0" {
		t.Fatalf("unexpected canvas-mode saved terminals: %+v", saved)
	}

	// 在画布模式下重启恢复，随后切回底坞，必须完整还原同一分屏组与 [Pane-A, Pane-B] 左右顺序
	mod2, h2 := newTestCodeWSModule(t, false)
	defer func() { _ = mod2.Shutdown(context.Background()) }()
	h2.dataDir = tmp
	mod2.codeWS.Data.LayoutMode = codews.LayoutCanvas
	mod2.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod2.codeWS.Data.ActiveFolderID = folder.ID
	mod2.codeWS.Data.SavedTerminals = saved
	mod2.restoreSavedWorkspaceTerminals()

	mod2.codeWS.Data.LayoutMode = codews.LayoutDock
	mod2.invalidateDockSync()
	mod2.ensureDockSynced()
	if len(mod2.codeWS.DockBottomZones) != 1 || len(mod2.codeWS.DockBottomZones[0].PaneIDs) != 2 {
		t.Fatalf("expected 1 bottom split zone with 2 panes after canvas restart, got %d zones", len(mod2.codeWS.DockBottomZones))
	}
	p0 := mod2.workspaceFindSessionByID(mod2.codeWS.DockBottomZones[0].PaneIDs[0])
	p1 := mod2.workspaceFindSessionByID(mod2.codeWS.DockBottomZones[0].PaneIDs[1])
	if p0 == nil || p1 == nil || p0.displayTitle() != "Pane-A" || p1.displayTitle() != "Pane-B" {
		t.Fatalf("unexpected restored pane order after canvas restart: %v, %v", p0, p1)
	}
}

func TestDockBottomAllTearOutsKeepSplitGroupAndOrderOnRestart(t *testing.T) {
	tmp := t.TempDir()
	projDir := filepath.Join(tmp, "proj_all_tearout")
	_ = os.MkdirAll(projDir, 0o755)
	folder := codews.WorkspaceFolder{ID: "wsf-all-tearout", Name: "proj_all_tearout", Path: projDir}

	mod1, h1 := newTestCodeWSModule(t, false)
	defer func() { _ = mod1.Shutdown(context.Background()) }()
	h1.dataDir = tmp
	mod1.codeWS.Data.LayoutMode = codews.LayoutDock
	mod1.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod1.codeWS.Data.ActiveFolderID = folder.ID
	mod1.term.Sessions = nil
	mod1.codeWS.DockPlacement = map[string]string{}
	mod1.codeWS.DockBottomVisible = map[string]bool{}
	mod1.codeWS.DockBottomZones = nil

	sA := mod1.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "Float-A", "win", false, "bottom")
	sB := mod1.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "Float-B", "win", false, "bottom")
	sC := mod1.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "Float-Solo", "win", false, "bottom")
	if sA == nil || sB == nil || sC == nil {
		t.Fatal("failed to launch sessions")
	}
	sA.CustomTitle = "Float-A"
	sB.CustomTitle = "Float-B"
	sC.CustomTitle = "Float-Solo"
	zA := mod1.findDockBottomZoneByPane(sA.ID)
	if zA == nil || !mod1.mergeDockBottomPaneIntoZone(sB.ID, zA.ID) {
		t.Fatal("failed to merge Float-B into Float-A")
	}

	// 故意先弹出右侧 Float-B 再弹出左侧 Float-A（彻底清空原分屏区），再弹出独立区 Float-Solo
	if err := mod1.TearOutWorkspaceSession(sB.ID, true, false); err != nil {
		t.Fatalf("tear out Float-B failed: %v", err)
	}
	if err := mod1.TearOutWorkspaceSession(sA.ID, true, false); err != nil {
		t.Fatalf("tear out Float-A failed: %v", err)
	}
	if err := mod1.TearOutWorkspaceSession(sC.ID, true, false); err != nil {
		t.Fatalf("tear out Float-Solo failed: %v", err)
	}
	if len(mod1.codeWS.DockBottomZones) != 0 {
		t.Fatalf("expected all bottom zones removed after tearing out all panes, got %d", len(mod1.codeWS.DockBottomZones))
	}

	saved := mod1.captureSavedWorkspaceTerminals()
	if len(saved) != 3 {
		t.Fatalf("expected 3 saved floating terminals, got %d", len(saved))
	}
	byTitle := map[string]codews.PersistedWorkspaceTerm{}
	for _, rec := range saved {
		byTitle[rec.CustomTitle] = rec
	}
	if byTitle["Float-A"].DockZone == "" || byTitle["Float-A"].DockZone == "bottom" || byTitle["Float-A"].DockZone != byTitle["Float-B"].DockZone {
		t.Fatalf("expected Float-A and Float-B to share grouped bottom:<idx>, got A=%q B=%q", byTitle["Float-A"].DockZone, byTitle["Float-B"].DockZone)
	}
	if byTitle["Float-Solo"].DockZone != "bottom" {
		t.Fatalf("expected single-pane removed tearout to keep plain bottom, got %q", byTitle["Float-Solo"].DockZone)
	}

	mod2, h2 := newTestCodeWSModule(t, false)
	defer func() { _ = mod2.Shutdown(context.Background()) }()
	h2.dataDir = tmp
	mod2.codeWS.Data.LayoutMode = codews.LayoutDock
	mod2.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod2.codeWS.Data.ActiveFolderID = folder.ID
	mod2.codeWS.Data.SavedTerminals = saved
	mod2.restoreSavedWorkspaceTerminals()
	mod2.ensureDockSynced()

	if len(mod2.codeWS.DockBottomZones) != 2 {
		t.Fatalf("expected 2 bottom zones after restoring all-tearout snapshot, got %d", len(mod2.codeWS.DockBottomZones))
	}
	var splitZone *dockBottomZone
	for _, z := range mod2.codeWS.DockBottomZones {
		if len(z.PaneIDs) == 2 {
			splitZone = z
		}
	}
	if splitZone == nil {
		t.Fatalf("expected a 2-pane split zone restored from all-tearout snapshot, got zones=%+v", mod2.codeWS.DockBottomZones)
	}
	p0 := mod2.workspaceFindSessionByID(splitZone.PaneIDs[0])
	p1 := mod2.workspaceFindSessionByID(splitZone.PaneIDs[1])
	if p0 == nil || p1 == nil || p0.displayTitle() != "Float-A" || p1.displayTitle() != "Float-B" {
		t.Fatalf("expected restored all-tearout pane order [Float-A, Float-B], got [%v, %v]", p0, p1)
	}
}

func TestFolderTermTemplatePreservesBottomSplitGroupAndPaneOrder(t *testing.T) {
	tmp := t.TempDir()
	projDir := filepath.Join(tmp, "proj_tpl_order")
	_ = os.MkdirAll(projDir, 0o755)
	folder := codews.WorkspaceFolder{ID: "wsf-tpl-order", Name: "proj_tpl_order", Path: projDir}

	mod1, h1 := newTestCodeWSModule(t, false)
	defer func() { _ = mod1.Shutdown(context.Background()) }()
	h1.dataDir = tmp
	mod1.codeWS.Data.LayoutMode = codews.LayoutDock
	mod1.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod1.codeWS.Data.ActiveFolderID = folder.ID
	mod1.term.Sessions = nil
	mod1.codeWS.DockPlacement = map[string]string{}
	mod1.codeWS.DockBottomVisible = map[string]bool{}
	mod1.codeWS.DockBottomZones = nil

	sA := mod1.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "Tpl-A", "win", false, "bottom")
	sB := mod1.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "Tpl-B", "win", false, "bottom")
	if sA == nil || sB == nil {
		t.Fatal("failed to launch sessions")
	}
	sA.CustomTitle = "Tpl-A"
	sB.CustomTitle = "Tpl-B"
	zA := mod1.findDockBottomZoneByPane(sA.ID)
	if zA == nil || !mod1.mergeDockBottomPaneIntoZone(sB.ID, zA.ID) {
		t.Fatal("failed to merge Tpl-B into Tpl-A")
	}

	tpl, ok := mod1.SaveFolderTermTemplate(folder, "split-order-tpl")
	if !ok || len(tpl.Items) != 2 {
		t.Fatalf("SaveFolderTermTemplate failed: ok=%v items=%+v", ok, tpl.Items)
	}
	if tpl.Items[0].Title != "Tpl-A" || tpl.Items[1].Title != "Tpl-B" || tpl.Items[0].DockZone != "bottom:0" || tpl.Items[1].DockZone != "bottom:0" {
		t.Fatalf("unexpected saved template items order/zone: %+v", tpl.Items)
	}

	mod2, h2 := newTestCodeWSModule(t, false)
	defer func() { _ = mod2.Shutdown(context.Background()) }()
	h2.dataDir = tmp
	mod2.codeWS.Data.LayoutMode = codews.LayoutDock
	mod2.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod2.codeWS.Data.ActiveFolderID = folder.ID
	mod2.codeWS.Data.FolderTemplates = []codews.FolderTermTemplate{tpl}
	mod2.term.Sessions = nil
	mod2.codeWS.DockPlacement = map[string]string{}
	mod2.codeWS.DockBottomVisible = map[string]bool{}
	mod2.codeWS.DockBottomZones = nil

	if launched := mod2.LaunchFolderTermTemplate(folder, tpl.ID); launched != 2 {
		t.Fatalf("expected 2 terminals launched from template, got %d", launched)
	}
	mod2.ensureDockSynced()
	if len(mod2.codeWS.DockBottomZones) != 1 || len(mod2.codeWS.DockBottomZones[0].PaneIDs) != 2 {
		t.Fatalf("expected 1 split bottom zone with 2 panes from folder template, got %d zones", len(mod2.codeWS.DockBottomZones))
	}
	p0 := mod2.workspaceFindSessionByID(mod2.codeWS.DockBottomZones[0].PaneIDs[0])
	p1 := mod2.workspaceFindSessionByID(mod2.codeWS.DockBottomZones[0].PaneIDs[1])
	if p0 == nil || p1 == nil || p0.displayTitle() != "Tpl-A" || p1.displayTitle() != "Tpl-B" {
		t.Fatalf("expected template-launched pane order [Tpl-A, Tpl-B], got [%v, %v]", p0, p1)
	}
}

func TestDockBottomTearOutsPreservePaneOrderAcrossRestart(t *testing.T) {
	for _, tc := range []struct {
		name     string
		panes    []string
		tearOuts []string
		edit     string
		want     [][]string
	}{
		{name: "left", panes: []string{"A", "B"}, tearOuts: []string{"A"}, want: [][]string{{"A", "B"}}},
		{name: "middle", panes: []string{"A", "B", "C"}, tearOuts: []string{"B"}, want: [][]string{{"A", "B", "C"}}},
		{name: "right", panes: []string{"A", "B", "C"}, tearOuts: []string{"C"}, want: [][]string{{"A", "B", "C"}}},
		{name: "several", panes: []string{"A", "B", "C", "D"}, tearOuts: []string{"C", "A"}, want: [][]string{{"A", "B", "C", "D"}}},
		{name: "trailing", panes: []string{"A", "B", "C", "D"}, tearOuts: []string{"B", "C", "D"}, want: [][]string{{"A", "B", "C", "D"}}},
		{name: "all", panes: []string{"A", "B", "C", "D"}, tearOuts: []string{"D", "B", "A", "C"}, want: [][]string{{"A", "B", "C", "D"}}},
		{name: "new_pane", panes: []string{"A", "B", "C"}, tearOuts: []string{"B"}, edit: "add", want: [][]string{{"A", "B", "C", "D"}}},
		{name: "new_tearouts", panes: []string{"A", "B"}, tearOuts: []string{"B"}, edit: "grow", want: [][]string{{"A", "B", "C", "D"}}},
		{name: "closed_neighbor", panes: []string{"A", "B", "C"}, tearOuts: []string{"B"}, edit: "close", want: [][]string{{"B", "C"}}},
		{name: "moved_neighbor", panes: []string{"A", "B", "C"}, tearOuts: []string{"B"}, edit: "move", want: [][]string{{"B", "C"}, {"A"}}},
		{name: "reordered_neighbors", panes: []string{"A", "B", "C"}, tearOuts: []string{"B"}, edit: "reorder", want: [][]string{{"B", "C", "A"}}},
		{name: "reordered_then_tearout", panes: []string{"A", "B", "C"}, tearOuts: []string{"B"}, edit: "reorder_tearout", want: [][]string{{"B", "C", "A"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			folder := codews.WorkspaceFolder{ID: "split_order", Name: "project", Path: t.TempDir()}
			newModule := func() *Module {
				m, _ := newTestCodeWSModule(t, false)
				m.codeWS.Data.LayoutMode = codews.LayoutDock
				m.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
				m.codeWS.Data.ActiveFolderID = folder.ID
				return m
			}
			m := newModule()
			sessions := map[string]*embeddedTermSession{}
			zoneID := ""
			launch := func(title string) {
				sess := m.launchWorkspaceTerminalCustom(&folder, folder.Path, "shell", "", title, "win", false, "bottom")
				if sess == nil {
					t.Fatalf("failed to launch %s", title)
				}
				sess.CustomTitle = title
				sessions[title] = sess
				if zoneID == "" {
					zoneID = m.findDockBottomZoneByPane(sess.ID).ID
				} else if !m.mergeDockBottomPaneIntoZone(sess.ID, zoneID) {
					t.Fatalf("failed to merge %s into split zone", title)
				}
			}
			for _, title := range tc.panes {
				launch(title)
			}
			for _, title := range tc.tearOuts {
				if err := m.TearOutWorkspaceSession(sessions[title].ID, false, false); err != nil {
					t.Fatalf("tear out %s: %v", title, err)
				}
			}
			switch tc.edit {
			case "add":
				launch("D")
			case "grow":
				for _, title := range []string{"C", "D"} {
					launch(title)
					if err := m.TearOutWorkspaceSession(sessions[title].ID, false, false); err != nil {
						t.Fatal(err)
					}
				}
			case "close":
				m.closeTerminalSession(sessions["A"].ID)
			case "move", "reorder", "reorder_tearout":
				m.unsplitDockBottomPane(sessions["A"].ID)
				if tc.edit != "move" && !m.mergeDockBottomPaneIntoZone(sessions["A"].ID, zoneID) {
					t.Fatal("failed to reorder live panes")
				}
				if tc.edit == "reorder_tearout" {
					if err := m.TearOutWorkspaceSession(sessions["C"].ID, false, false); err != nil {
						t.Fatal(err)
					}
				}
			}
			m.ensureDockSynced()
			liveOrder := map[string][]string{}
			for _, z := range m.codeWS.DockBottomZones {
				liveOrder[z.ID] = append([]string(nil), z.PaneIDs...)
			}
			saved := m.captureSavedWorkspaceTerminals()
			for _, z := range m.codeWS.DockBottomZones {
				if !slices.Equal(z.PaneIDs, liveOrder[z.ID]) {
					t.Fatalf("snapshot changed live pane order: %v -> %v", liveOrder[z.ID], z.PaneIDs)
				}
			}
			wantCount := 0
			for _, group := range tc.want {
				wantCount += len(group)
			}
			if len(saved) != wantCount {
				t.Fatalf("saved %d sessions, want %d", len(saved), wantCount)
			}
			for round := 0; round < 2; round++ {
				restored := newModule()
				restored.codeWS.Data.SavedTerminals = saved
				restored.restoreSavedWorkspaceTerminals()
				restored.ensureDockSynced()
				if len(restored.codeWS.DockBottomZones) != len(tc.want) {
					t.Fatalf("restore %d: got %d zones, want %d", round, len(restored.codeWS.DockBottomZones), len(tc.want))
				}
				for i, z := range restored.codeWS.DockBottomZones {
					var titles []string
					for _, sid := range z.PaneIDs {
						sess := restored.workspaceFindSessionByID(sid)
						if sess == nil {
							t.Fatalf("missing restored session %s", sid)
						}
						titles = append(titles, sess.displayTitle())
					}
					if !slices.Equal(titles, tc.want[i]) {
						t.Fatalf("restore %d zone %d: got %v, want %v", round, i, titles, tc.want[i])
					}
				}
				saved = restored.captureSavedWorkspaceTerminals()
			}
		})
	}
}
