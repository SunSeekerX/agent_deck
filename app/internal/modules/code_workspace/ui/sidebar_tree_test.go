package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSidebarDrvFSNameKeepsOriginalSelection(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	name := "D\uf03a\uf05csrc\uf05cmain.go"
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("package main"), 0600); err != nil {
		t.Fatal(err)
	}
	folder := codews.WorkspaceFolder{ID: "dir", Path: dir, Name: "project"}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	row := sidebarTreeRow{Folder: folder, Entry: codews.DirEntry{Name: name, Path: path}}
	tt := ui.NewTester(func() {
		m.renderVirtualizedFileRow(uikit.PaletteFor(true), row, folder.ID, dir)
	}, 270, 64)
	tt.Frame()
	if err := tt.Click(`D:\src\main.go`); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := m.codeWS.TreeSelectedPath; got != path {
		t.Fatalf("selected %q, expected original file %q", got, path)
	}
}

func TestDockSubProjectScopeSwitchMemoryAndEmptyLaunch(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.Dock.TopMode = "stack"
	m.codeWS.Data.Dock.BottomScopeProject = true
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil
	m.term.Workspaces = nil
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockBottomVisible = map[string]bool{}
	m.codeWS.DockBottomZones = nil
	m.codeWS.DockTopStacks = nil

	// 构造真实容器目录结构：ssx/{agent_deck(.git, app/internal, website), typora, else_browser, fresh_proj}
	ssxDir := t.TempDir()
	agentDeckDir := filepath.Join(ssxDir, "agent_deck")
	agentDeckSrc := filepath.Join(agentDeckDir, "app", "internal")
	agentDeckWeb := filepath.Join(agentDeckDir, "website")
	typoraDir := filepath.Join(ssxDir, "typora")
	elseDir := filepath.Join(ssxDir, "else_browser")
	freshDir := filepath.Join(ssxDir, "fresh_proj")
	for _, d := range []string{
		filepath.Join(agentDeckDir, ".git"),
		agentDeckSrc,
		agentDeckWeb,
		filepath.Join(typoraDir, ".git"),
		elseDir,
		freshDir,
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "f_ssx", Name: "ssx", Path: ssxDir},
	}
	m.codeWS.Data.ActiveFolderID = "f_ssx"
	// 加载目录并自动采集元数据（ssx 无项目标识 -> 自动识别为项目集合目录）
	m.ensureDirLoaded(ssxDir)
	m.ensureDirMetaLoaded(agentDeckDir)
	if !m.isDirProjectContainer(ssxDir) {
		t.Fatal("expected ssx container directory to be auto-detected as project container")
	}
	if m.isDirProjectContainer(agentDeckDir) {
		t.Fatal("expected agent_deck with .git not to be classified as container")
	}

	// 1. 分别在 agent_deck（2个顶部）、typora（1个顶部）、else_browser（1个底部）启动终端
	ad1 := m.LaunchDockTerminalInDir("f_ssx", agentDeckDir, "top", "shell", "win")
	ad2 := m.LaunchDockTerminalInDir("f_ssx", agentDeckDir, "top", "shell", "win")
	typ1 := m.LaunchDockTerminalInDir("f_ssx", typoraDir, "top", "shell", "win")
	eb1 := m.LaunchDockTerminalInDir("f_ssx", elseDir, "bottom", "shell", "win")
	if ad1 == nil || ad2 == nil || typ1 == nil || eb1 == nil {
		t.Fatal("failed to launch sub-project terminals")
	}

	// 2. 切到 agent_deck：顶部只见 ad1 & ad2，并记住手动选中的较早卡片 ad1
	m.setActiveSubDir("f_ssx", agentDeckDir)
	scopeAD := m.activeDockScope()
	if !scopeAD.Active || !scopeAD.IsSubDir || !equalPath(scopeAD.Dir, agentDeckDir) || scopeAD.DisplayName != "agent_deck" {
		t.Fatalf("unexpected agent_deck scope: %+v", scopeAD)
	}
	allTop, visTopAD, _ := m.dockTopScopedView()
	if len(allTop) != 3 || len(visTopAD) != 2 {
		t.Fatalf("agent_deck top view = (%d all, %d vis), want (3, 2)", len(allTop), len(visTopAD))
	}
	m.selectDockTopSession(ad1.ID)

	// 3. 切到 typora：顶部只见 typ1，agent_deck 终端后台保活
	m.setActiveSubDir("f_ssx", typoraDir)
	_, visTopTyp, _ := m.dockTopScopedView()
	if len(visTopTyp) != 1 || visTopTyp[0].ID != typ1.ID {
		t.Fatalf("typora top view = %+v, want [typ1]", visTopTyp)
	}

	// 4. 切回 agent_deck 并钻进深层源码目录 app/internal：
	//    智能感知必须保持在 agent_deck 终端区不切空，且还原记忆的活跃卡片 ad1！
	m.setActiveSubDir("f_ssx", agentDeckSrc)
	scopeDeep := m.activeDockScope()
	if !scopeDeep.IsSubDir || !equalPath(scopeDeep.Dir, agentDeckDir) {
		t.Fatalf("deep source dir should stay scoped to agent_deck, got %+v", scopeDeep)
	}
	st := m.ensureDefaultDockTopStack()
	_, visDeep := m.dockStackScopedSessions(st)
	if len(visDeep) != 2 {
		t.Fatalf("deep source dir top sessions = %d, want 2", len(visDeep))
	}
	if activeID := m.dockTopStackActiveID(st, visDeep, scopeDeep.MemoryKey); activeID != ad1.ID {
		t.Fatalf("expected remembered active top card %q, got %q", ad1.ID, activeID)
	}

	// 5. 切到空白子项目 fresh_proj：顶部和底部均呈现干净空态，随后点新建终端立刻落入 fresh_proj 并可见
	m.setActiveSubDir("f_ssx", freshDir)
	_, visFreshTop, _ := m.dockTopScopedView()
	_, visFreshBtm, _, _, _ := m.dockBottomScopedView()
	if len(visFreshTop) != 0 || len(visFreshBtm) != 0 {
		t.Fatalf("fresh_proj should start clean, got top=%d bottom=%d", len(visFreshTop), len(visFreshBtm))
	}
	freshTop := m.launchDockPresetTerminal("top")
	if freshTop == nil {
		t.Fatal("failed to launch terminal in fresh_proj")
	}
	_, visFreshTop2, _ := m.dockTopScopedView()
	if len(visFreshTop2) != 1 || visFreshTop2[0].ID != freshTop.ID {
		t.Fatalf("fresh_proj after launch = %+v, want [%s]", visFreshTop2, freshTop.ID)
	}

	// 6. 显式右键聚焦 agent_deck/website：独立出 website 空白终端区，取消聚焦后自动回到 agent_deck
	m.FocusSubDirTerminalScope("f_ssx", agentDeckWeb)
	_, visWebTop, _ := m.dockTopScopedView()
	if len(visWebTop) != 0 {
		t.Fatalf("explicitly focused website should show 0 terminals, got %d", len(visWebTop))
	}
	m.ClearSubDirTerminalScope(agentDeckWeb)
	_, visBackAD, _ := m.dockTopScopedView()
	if len(visBackAD) != 2 {
		t.Fatalf("after ClearSubDirTerminalScope, expected 2 agent_deck terminals, got %d", len(visBackAD))
	}

	// 7. 侧栏聚合必须为每个子项目提供准确终端数（agent_deck=2, typora=1, else_browser=1, fresh_proj=1）
	_, _, dirTerms, _ := m.aggregateSidebarDirSessions(m.codeWS.Data.Folders)
	if len(dirTerms[codews.PathKey(agentDeckDir)]) != 2 ||
		len(dirTerms[codews.PathKey(typoraDir)]) != 1 ||
		len(dirTerms[codews.PathKey(elseDir)]) != 1 ||
		len(dirTerms[codews.PathKey(freshDir)]) != 1 {
		t.Fatalf("dirTerms counts unexpected: ad=%d typ=%d eb=%d fresh=%d",
			len(dirTerms[codews.PathKey(agentDeckDir)]),
			len(dirTerms[codews.PathKey(typoraDir)]),
			len(dirTerms[codews.PathKey(elseDir)]),
			len(dirTerms[codews.PathKey(freshDir)]))
	}

	// 8. 手动 ToggleContainerFolder 切换覆盖并确认快照保留
	m.ToggleContainerFolder(ssxDir)
	if m.isDirProjectContainer(ssxDir) {
		t.Fatal("ToggleContainerFolder should disable auto container")
	}
	snap := m.snapshotCodeWorkspaceForSave()
	if val, ok := snap.ContainerFolders[codews.PathKey(ssxDir)]; !ok || val {
		t.Fatalf("snapshot missing explicit ContainerFolders override: %+v", snap.ContainerFolders)
	}
	m.ToggleContainerFolder(ssxDir)
	if !m.isDirProjectContainer(ssxDir) {
		t.Fatal("second ToggleContainerFolder should re-enable container")
	}

	// 9. 无头渲染空态、子项目视图与侧栏虚拟化树零 panic
	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(276), s.Height(s.Fill)).Children(func() {
				m.renderCodeWorkspaceSidebar(p)
			})
			m.renderCodeWorkspaceMainArea(p)
		})
	}, 1360, 820)
	tt.Frame()
	// 工作台侧栏顶部已替换为工作区切换与排序功能区（版本号常驻于底部状态栏与关于页）
	if rect, ok := tt.Find(i18n.T("t_codews_default_ws_name")); !ok || rect.W <= 0 || rect.H <= 0 || rect.Y > 48 {
		t.Fatalf("top-left workspace switcher header not visible: ok=%v rect=%+v", ok, rect)
	}
	m.setActiveSubDir("f_ssx", elseDir)
	tt.Frame()
}

func TestSidebarScopedExpandedDirsPreventDuplicateRootJumpAndRecentStay(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil

	// 还原真实场景：llysc 既是排在上方的独立根文件夹，又是排在下方的父目录 ssx 的子目录
	ssxDir := t.TempDir()
	llyscDir := filepath.Join(ssxDir, "llysc")
	for i := 0; i < 12; i++ {
		if err := os.MkdirAll(filepath.Join(llyscDir, fmt.Sprintf("pkg_%02d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	otherDir := filepath.Join(ssxDir, "agent_deck")
	if err := os.MkdirAll(filepath.Join(otherDir, "app"), 0o755); err != nil {
		t.Fatal(err)
	}

	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "f_llysc", Name: "llysc", Path: llyscDir, LastOpenedAt: "2026-12-01T00:00:00Z"},
		{ID: "f_ssx", Name: "ssx", Path: ssxDir, LastOpenedAt: "2026-12-02T00:00:00Z"},
	}
	m.codeWS.Data.ActiveFolderID = "f_ssx"
	m.ensureDirLoaded(ssxDir)
	m.ensureDirLoaded(llyscDir)
	m.ensureDirLoaded(otherDir)

	// 1. 仅展开 f_ssx，再展开 f_ssx 下的子目录 llysc
	m.setWorkspaceDirExpanded("f_ssx", ssxDir, ssxDir, true)
	m.setWorkspaceDirExpanded("f_ssx", ssxDir, llyscDir, true)

	// 上方独立根 f_llysc 绝不能因为展开 f_ssx 下的同名子目录而被连带撑开！
	if m.isWorkspaceDirExpanded("f_llysc", llyscDir, llyscDir) {
		t.Fatal("expanding child llysc under f_ssx leaked expansion to independent root f_llysc above it")
	}
	rows, _ := m.ensureSidebarTreeRows(m.sortedCodeFolders(), nil, nil)
	if len(rows) < 4 || rows[0].Key != "r:f_llysc" || rows[1].Key != "r:f_ssx" {
		t.Fatalf("f_ssx shifted from index 1 because f_llysc expanded unexpectedly: first rows = %+v", rows[:min(4, len(rows))])
	}

	// 2. 验证 Sticky Scroll 祖先链计算：当视口滚到 f_ssx -> llysc -> pkg_05 时，吸顶返回 [ssx, llysc]
	deepIdx := -1
	for i, r := range rows {
		if r.Kind == sidebarRowDir && r.Entry.Name == "pkg_05" {
			deepIdx = i
			break
		}
	}
	if deepIdx <= 0 {
		t.Fatalf("failed to find deep row pkg_05 in flat rows (len=%d)", len(rows))
	}
	chain := computeSidebarStickyChain(rows, deepIdx, 4)
	if len(chain) != 2 || chain[0].Name != "ssx" || chain[1].Name != "llysc" {
		t.Fatalf("sticky chain = %+v, want [ssx, llysc]", chain)
	}

	// 3. 验证 FolderSortRecent 模式下点击下方根文件夹更新 LastOpenedAt 后，当前会话顺序不瞬间飞顶
	m.SetWorkspaceFolderSortMode(codews.FolderSortRecent)
	beforeOrder := m.sortedCodeFolders()
	if len(beforeOrder) != 2 || beforeOrder[0].ID != "f_ssx" || beforeOrder[1].ID != "f_llysc" {
		t.Fatalf("initial recent order unexpected: %+v", beforeOrder)
	}
	m.codeWS.Data.Folders[0].LastOpenedAt = "2026-12-07T03:00:00Z"
	afterClickOrder := m.sortedCodeFolders()
	if afterClickOrder[0].ID != "f_ssx" || afterClickOrder[1].ID != "f_llysc" {
		t.Fatalf("FolderSortRecent jumped clicked folder to top mid-session: %+v", afterClickOrder)
	}
	// 重新切换排序模式后才会按最新时间重排
	m.SetWorkspaceFolderSortMode(codews.FolderSortRecent)
	refreshedOrder := m.sortedCodeFolders()
	if refreshedOrder[0].ID != "f_llysc" {
		t.Fatalf("expected explicit sort refresh to put f_llysc first, got %+v", refreshedOrder)
	}

	// 4. 验证 CollapseAllWorkspaceDirs 一键折叠清空
	m.CollapseAllWorkspaceDirs()
	if len(m.codeWS.Data.ExpandedDirs) != 0 {
		t.Fatalf("CollapseAllWorkspaceDirs left %d expanded entries", len(m.codeWS.Data.ExpandedDirs))
	}
}

func TestSidebarVirtualTreeClickExpandKeepsClickedRowYStableAndMatchesWSLPaths(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.Dock.TopMode = "stack"
	m.codeWS.Data.Dock.BottomScopeProject = true
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil

	// 1. 构造 35 个根文件夹：第 5 位为独立根 dup_child，第 12 位为父目录 parent_box（内含同名 dup_child 及 15 个子目录）
	parentDir := t.TempDir()
	dupChildDir := filepath.Join(parentDir, "dup_child")
	for i := 0; i < 15; i++ {
		if err := os.MkdirAll(filepath.Join(dupChildDir, fmt.Sprintf("sub_%02d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(parentDir, fmt.Sprintf("proj_%02d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	folders := make([]codews.WorkspaceFolder, 0, 35)
	for i := 0; i < 35; i++ {
		switch i {
		case 4:
			folders = append(folders, codews.WorkspaceFolder{ID: "f_dup", Name: "dup_child_root", Path: dupChildDir})
		case 11:
			folders = append(folders, codews.WorkspaceFolder{ID: "f_parent", Name: "parent_box", Path: parentDir})
		default:
			folders = append(folders, codews.WorkspaceFolder{ID: fmt.Sprintf("f_%02d", i), Name: fmt.Sprintf("filler_%02d", i), Path: t.TempDir()})
		}
	}
	m.codeWS.Data.Folders = folders
	m.codeWS.Data.ActiveFolderID = "f_parent"
	m.ensureDirLoaded(parentDir)
	m.ensureDirLoaded(dupChildDir)

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(276), s.Height(s.Fill)).Children(func() {
			m.renderCodeWorkspaceSidebar(p)
		})
	}, 276, 620)
	tt.Frame()

	beforeRect, ok := tt.Find("parent_box")
	if !ok {
		t.Fatal("parent_box not found in initial virtualized sidebar frame")
	}
	if err := tt.Click("parent_box"); err != nil {
		t.Fatalf("click parent_box failed: %v", err)
	}
	tt.Frame()
	afterRect, ok := tt.Find("parent_box")
	if !ok {
		t.Fatal("parent_box disappeared after expanding")
	}
	if dy := afterRect.Y - beforeRect.Y; dy < -0.5 || dy > 0.5 {
		t.Fatalf("parent_box Y shifted on expand: before=%.2f after=%.2f (dy=%.2f)", beforeRect.Y, afterRect.Y, dy)
	}

	// 再点击 parent_box 下的子目录 dup_child 展开：上方第 5 位独立根 dup_child_root 绝不展开，被点击行 Y 纹丝不动
	childBefore, ok := tt.Find("dup_child")
	if !ok {
		t.Fatal("dup_child subdir not visible under parent_box")
	}
	if err := tt.Click("dup_child"); err != nil {
		t.Fatalf("click dup_child subdir failed: %v", err)
	}
	tt.Frame()
	childAfter, ok := tt.Find("dup_child")
	if !ok {
		t.Fatal("dup_child subdir disappeared after expanding")
	}
	if dy := childAfter.Y - childBefore.Y; dy < -0.5 || dy > 0.5 {
		t.Fatalf("dup_child subdir Y shifted on expand: before=%.2f after=%.2f (dy=%.2f)", childBefore.Y, childAfter.Y, dy)
	}
	if m.isWorkspaceDirExpanded("f_dup", dupChildDir, dupChildDir) {
		t.Fatal("expanding child dup_child leaked expansion into independent root dup_child_root above it")
	}

	// 2. 验证 Windows 容器路径（D:\code\ssx\agent_deck）与 WSL 挂载路径（/mnt/d/code/ssx/agent_deck）精确配对隔离
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "f_win_ssx", Name: "ssx", Path: `D:\code\ssx`},
	}
	m.codeWS.Data.ContainerFolders = map[string]bool{
		codews.PathKey(`D:\code\ssx`): true,
	}
	m.codeWS.Data.ActiveFolderID = "f_win_ssx"
	sAgent := &embeddedTermSession{
		ID:           "ts-wsl-ad",
		WorkspaceKey: m.activeWorkspaceScopeKey(),
		ProjectID:    "f_win_ssx",
		Profile:      termkit.Profile{Kind: "wsl", Distro: "Ubuntu-24.04"},
		ActivePaneID: "p1",
		Panes: map[string]*embeddedTermPane{
			"p1": {ID: "p1", WorkDir: "/mnt/d/code/ssx/agent_deck", ReportedCWD: "/mnt/d/code/ssx/agent_deck", Running: true},
		},
	}
	sTypora := &embeddedTermSession{
		ID:           "ts-wsl-typ",
		WorkspaceKey: m.activeWorkspaceScopeKey(),
		ProjectID:    "f_win_ssx",
		Profile:      termkit.Profile{Kind: "wsl", Distro: "Ubuntu-24.04"},
		ActivePaneID: "p1",
		Panes: map[string]*embeddedTermPane{
			"p1": {ID: "p1", WorkDir: "/mnt/d/code/ssx/typora", ReportedCWD: "/mnt/d/code/ssx/typora", Running: true},
		},
	}
	m.term.Sessions = []*embeddedTermSession{sAgent, sTypora}
	m.codeWS.DockPlacement = map[string]string{sAgent.ID: "top", sTypora.ID: "top"}
	m.codeWS.DockTopStacks = []*dockTopStack{{ID: "s1", Order: []string{sAgent.ID, sTypora.ID}, ActiveID: sTypora.ID}}

	m.setActiveSubDir("f_win_ssx", `D:\code\ssx\agent_deck`)
	_, visAD, _ := m.dockTopScopedView()
	if len(visAD) != 1 || visAD[0].ID != sAgent.ID {
		t.Fatalf("Windows->WSL subdir scope for agent_deck = %+v, want [ts-wsl-ad]", visAD)
	}
	m.setActiveSubDir("f_win_ssx", `D:\code\ssx\typora`)
	_, visTyp, _ := m.dockTopScopedView()
	if len(visTyp) != 1 || visTyp[0].ID != sTypora.ID {
		t.Fatalf("Windows->WSL subdir scope for typora = %+v, want [ts-wsl-typ]", visTyp)
	}
	m.setActiveSubDir("f_win_ssx", `D:\code\ssx\empty_new_proj`)
	_, visEmpty, _ := m.dockTopScopedView()
	if len(visEmpty) != 0 {
		t.Fatalf("Windows->WSL subdir scope for empty_new_proj = %d, want 0", len(visEmpty))
	}
	_, _, dirTerms, _ := m.aggregateSidebarDirSessions(m.codeWS.Data.Folders)
	if len(dirTerms[codews.PathKey(`D:\code\ssx\agent_deck`)]) != 1 || len(dirTerms[codews.PathKey(`D:\code\ssx\typora`)]) != 1 {
		t.Fatalf("sidebar WSL->Win dirTerms mapping failed: ad=%d typ=%d",
			len(dirTerms[codews.PathKey(`D:\code\ssx\agent_deck`)]),
			len(dirTerms[codews.PathKey(`D:\code\ssx\typora`)]))
	}
}

func TestDockCloseTopTerminalsScopeWorkspaceAndCardSubTabs(t *testing.T) {
	m, h := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.Dock.TopMode = "stack"
	m.codeWS.Data.Dock.BottomScopeProject = true
	m.codeWS.DockDemoSeeded = true
	m.term.Sessions = nil
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockTopStacks = nil
	m.codeWS.DockBottomZones = nil
	m.codeWS.DockWorkspaceStates = map[string]*dockWorkspaceRuntime{}
	m.codeWS.DockActiveWSKey = ""

	ssxDir := t.TempDir()
	adDir := filepath.Join(ssxDir, "agent_deck")
	typDir := filepath.Join(ssxDir, "typora")
	wsBDir := t.TempDir()
	for _, d := range []string{adDir, typDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	wsAPath := filepath.Join(ssxDir, "ws_a.deck_ws.json")
	wsBPath := filepath.Join(wsBDir, "ws_b.deck_ws.json")

	// 先在后台工作区 B 启动 1 个顶部终端（绝不能被工作区 A 的一键关闭误伤！）
	m.applyLoadedWorkspaceToState(wsBPath, codews.WorkspaceDocument{Name: "WS B"}, []codews.WorkspaceFolder{
		{ID: "fb", Name: "bg_proj", Path: wsBDir},
	}, nil)
	bgTop := m.LaunchDockTerminalInDir("fb", wsBDir, "top", "shell", "win")
	if bgTop == nil {
		t.Fatal("failed to launch background workspace top terminal")
	}

	// 切到工作区 A（含容器 ssx）
	m.applyLoadedWorkspaceToState(wsAPath, codews.WorkspaceDocument{Name: "WS A"}, []codews.WorkspaceFolder{
		{ID: "f_ssx", Name: "ssx", Path: ssxDir},
	}, nil)
	m.ensureDirLoaded(ssxDir)

	adTop1 := m.LaunchDockTerminalInDir("f_ssx", adDir, "top", "shell", "win")
	adSubTab := m.launchCardSubTab(adTop1, "win", "shell", "", "AD SubTab")
	adExited := m.LaunchDockTerminalInDir("f_ssx", adDir, "top", "shell", "win")
	typTop := m.LaunchDockTerminalInDir("f_ssx", typDir, "top", "shell", "win")
	if adTop1 == nil || adSubTab == nil || adExited == nil || typTop == nil {
		t.Fatal("failed to launch workspace A top terminals")
	}
	if ap := adExited.activePane(); ap != nil {
		ap.Running = false
		ap.Exited = true
	}

	// 1. 验证卡片头部的「+ 标签」按钮渲染可见、点击可真实新建同层子标签并自由切换
	m.setActiveSubDir("f_ssx", adDir)
	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		m.renderCodeWorkspaceMainArea(p)
	}, 1400, 860)
	tt.Frame()
	if rect, ok := tt.Find(i18n.T("t_codews_dock_card_add_subtab")); !ok || rect.W <= 0 || rect.H <= 0 {
		t.Fatalf("card header add-subtab button not visible: ok=%v rect=%+v", ok, rect)
	}
	// 同时验证顶部图层条的「关闭顶部」按钮可见
	if rect, ok := tt.Find(i18n.T("t_codews_dock_close_top_btn")); !ok || rect.W <= 0 || rect.H <= 0 {
		t.Fatalf("top dock layer bar close-top button not visible: ok=%v rect=%+v", ok, rect)
	}
	// 切到单标签的 typora 顶部卡片，真实点击「+ 标签」新建第 2 个同层 Tab 并验证切换回原 Tab
	m.setActiveSubDir("f_ssx", typDir)
	tt.Frame()
	if err := tt.Click(i18n.T("t_codews_dock_card_add_subtab")); err != nil {
		t.Fatalf("click card header add-subtab button failed: %v", err)
	}
	tt.Frame()
	typTabs, _, typActive := m.cardTabSessions(typTop)
	if len(typTabs) != 2 || typActive == nil || typActive.ID == typTop.ID {
		t.Fatalf("clicking + Tab should create & activate 2nd tab on typTop, got count=%d active=%v", len(typTabs), typActive)
	}
	m.selectCardTab(typTop.ID, typTop.ID)
	if _, _, backActive := m.cardTabSessions(typTop); backActive == nil || backActive.ID != typTop.ID {
		t.Fatalf("failed to switch back to 1st tab on typTop: got %v", backActive)
	}
	// 还原焦点到 agent_deck 继续测试批量关闭
	m.setActiveSubDir("f_ssx", adDir)
	tt.Frame()

	// 2. 清理工作区 A 已退出顶部终端：只关闭 adExited，保留其余运行中终端和工作区 B
	if closed := m.CloseExitedDockTopTerminals(true); closed != 1 {
		t.Fatalf("CloseExitedDockTopTerminals closed = %d, want 1", closed)
	}
	if m.workspaceFindSessionByID(adExited.ID) != nil {
		t.Fatal("exited top terminal was not closed")
	}
	if m.workspaceFindSessionByID(bgTop.ID) == nil || m.workspaceFindSessionByID(typTop.ID) == nil {
		t.Fatal("CloseExitedDockTopTerminals mistakenly closed running terminals")
	}

	// 3. 关闭当前目录（agent_deck）顶部终端：弹出安全确认，确认后关闭 adTop1+adSubTab，保留 typTop 与后台工作区 B
	h.confirms = nil
	m.setActiveSubDir("f_ssx", adDir)
	m.RequestCloseDockTop(false)
	if len(h.confirms) != 1 {
		t.Fatalf("expected 1 confirm for closing running scope top terminals, got %d", len(h.confirms))
	}
	h.confirms[0].OnConfirm()
	if m.workspaceFindSessionByID(adTop1.ID) != nil || m.workspaceFindSessionByID(adSubTab.ID) != nil {
		t.Fatal("scope close failed to close agent_deck host and subtab")
	}
	if m.workspaceFindSessionByID(typTop.ID) == nil {
		t.Fatal("scope close mistakenly closed sibling sub-project typora terminal")
	}
	if m.workspaceFindSessionByID(bgTop.ID) == nil {
		t.Fatal("scope close mistakenly closed background workspace B terminal")
	}

	// 4. 关闭本工作区全部顶部终端：即使当前切在空的 agent_deck 目录，也能一键清空工作区 A 剩余的 typTop，绝不伤工作区 B！
	h.confirms = nil
	m.RequestCloseDockTop(true)
	if len(h.confirms) != 1 {
		t.Fatalf("expected 1 confirm for closing workspace top terminals, got %d", len(h.confirms))
	}
	h.confirms[0].OnConfirm()
	if len(m.dockTopSessions()) != 0 {
		t.Fatalf("workspace A top sessions = %d, want 0", len(m.dockTopSessions()))
	}
	if m.workspaceFindSessionByID(bgTop.ID) == nil {
		t.Fatal("workspace A close-all-top mistakenly closed background workspace B terminal")
	}
	// 确认菜单渲染检查：切回工作区 B 时 bgTop 依然健在
	m.applyLoadedWorkspaceToState(wsBPath, codews.WorkspaceDocument{Name: "WS B"}, []codews.WorkspaceFolder{
		{ID: "fb", Name: "bg_proj", Path: wsBDir},
	}, nil)
	if got := m.dockTopSessions(); len(got) != 1 || got[0].ID != bgTop.ID {
		t.Fatalf("background workspace B top sessions = %+v, want [bgTop]", got)
	}
}

func BenchmarkVirtualizedSidebarTreeRows52x40(b *testing.B) {
	m := New()
	m.codeWS.Data.Folders = make([]codews.WorkspaceFolder, 0, 52)
	for i := 0; i < 52; i++ {
		p := fmt.Sprintf(`D:\code\proj_%02d`, i)
		m.codeWS.Data.Folders = append(m.codeWS.Data.Folders, codews.WorkspaceFolder{
			ID:   fmt.Sprintf("f_%02d", i),
			Name: fmt.Sprintf("proj_%02d", i),
			Path: p,
		})
		if i < 5 {
			m.codeWS.Data.ExpandedDirs[p] = true
			entries := make([]codews.DirEntry, 0, 40)
			for j := 0; j < 40; j++ {
				entries = append(entries, codews.DirEntry{
					Name:  fmt.Sprintf("sub_%02d", j),
					Path:  filepath.Join(p, fmt.Sprintf("sub_%02d", j)),
					IsDir: j < 20,
				})
			}
			m.codeWS.DirCache[p] = entries
		}
	}
	m.term.Sessions = []*embeddedTermSession{
		{
			ID:           "ts-1",
			ProjectID:    "f_00",
			ActivePaneID: "p1",
			Panes: map[string]*embeddedTermPane{
				"p1": {ID: "p1", WorkDir: `D:\code\proj_00\sub_01`, Running: true, Spec: termkit.LaunchSpec{DisplayDir: `D:\code\proj_00\sub_01`}},
			},
		},
	}

	folders := m.sortedCodeFolders()
	folderTerms, _, dirTerms, _ := m.aggregateSidebarDirSessions(folders)
	// 预热缓存，模拟 60/120fps 稳态滚屏每帧命中
	_, _ = m.ensureSidebarTreeRows(folders, folderTerms, dirTerms)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = m.ensureSidebarTreeRows(folders, folderTerms, dirTerms)
	}
}

func TestEnsureDirMetaLoadedCachesMissingDirWithoutUpdateUILoop(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	updates := make(chan func(), 16)
	m.uiUpdateHook = func(fn func()) { updates <- fn }

	missing := filepath.Join(t.TempDir(), "does_not_exist_folder")
	if m.isDirProjectContainer(missing) {
		t.Fatal("missing dir must not be treated as container")
	}

	// Drain the single async failure callback.
	select {
	case fn := <-updates:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial ensureDirMetaLoaded callback")
	}

	// Subsequent render checks MUST hit negative DirMetaFailed cache and trigger 0 new UpdateUI calls.
	for range 20 {
		if m.isDirProjectContainer(missing) {
			t.Fatal("missing dir must continue returning false after negative cache")
		}
	}
	select {
	case <-updates:
		t.Fatal("missing dir re-triggered ensureDirMetaLoaded UpdateUI loop!")
	case <-time.After(150 * time.Millisecond):
	}
}
