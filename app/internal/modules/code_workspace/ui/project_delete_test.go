package ui

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	lsp "agent_deck/internal/drivers/lsp"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type stubCrossTerminalOccupancy struct {
	items  []host.OccupiedProjectItem
	closed []string
}

func (s *stubCrossTerminalOccupancy) ListOccupiedByDir(_ string) []host.OccupiedProjectItem {
	return append([]host.OccupiedProjectItem(nil), s.items...)
}

func (s *stubCrossTerminalOccupancy) CloseOccupiedByID(id string) bool {
	for i := range s.items {
		if s.items[i].ID == id {
			s.closed = append(s.closed, id)
			s.items = append(s.items[:i], s.items[i+1:]...)
			return true
		}
	}
	return false
}

func TestProjectDeleteContextMenuAndPreflightOccupancyFlow(t *testing.T) {
	m, stubHost := newTestCodeWSModule(t, false)
	base := t.TempDir()
	projDir := filepath.Join(base, "demo_project")
	keepDir := filepath.Join(base, "keep_project")
	for _, d := range []string{projDir, keepDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dirtyFile := filepath.Join(projDir, "main.go")
	if err := os.WriteFile(dirtyFile, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "wsf_demo", Name: "demo_project", Path: projDir, Source: "manual"},
		{ID: "wsf_keep", Name: "keep_project", Path: keepDir, Source: "manual"},
	}
	m.codeWS.Data.ActiveFolderID = "wsf_demo"

	// 1. 右键根项目文件夹菜单必须同时包含「从工作台移除」和「删除项目文件夹...」
	p := uikit.PaletteFor(true)
	ttMenu := ui.NewTester(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		m.renderCodeWorkspaceSidebar(p)
	}, 360, 720)
	t.Cleanup(ttMenu.Close)
	ttMenu.Frame()
	if err := ttMenu.RightClick("demo_project"); err != nil {
		t.Fatalf("right click root project failed: %v", err)
	}
	menuItems := testerMenuItems(ttMenu)
	for _, want := range []string{
		i18n.T("t_codews_menu_remove_folder"),
		i18n.T("t_codews_menu_delete_project_folder"),
	} {
		if !slices.Contains(menuItems, want) {
			t.Fatalf("root context menu missing %q; got %v", want, menuItems)
		}
	}
	testerCloseMenu(ttMenu)
	ttMenu.Close()

	// 2. 注入内置工作台终端、跨模块常驻服务、未保存标签页（带挂起 autoSaveTimer）与模拟 VS Code 外部占用进程
	pane := &embeddedTermPane{
		ID:      "pane_1",
		Title:   "pwsh",
		WorkDir: projDir,
	}
	wsSess := &embeddedTermSession{
		ID:           "sess_ws_1",
		ProjectID:    "wsf_demo",
		CustomTitle:  "Dev Server",
		Panes:        map[string]*embeddedTermPane{"pane_1": pane},
		ActivePaneID: "pane_1",
	}
	m.term.Sessions = []*embeddedTermSession{wsSess}

	crossStub := &stubCrossTerminalOccupancy{
		items: []host.OccupiedProjectItem{
			{ID: "svc:s1", Title: "Vite Watch", WorkDir: projDir, Kind: "service", Running: true},
		},
	}
	host.ProvideService[host.ProjectTerminalOccupancyPort](stubHost, crossStub)

	// 注入内置 LSP 实例（PID 4321 应当在外部进程列表中自动去重）
	r1, w1, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	r2, w2, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = r1.Close()
		_ = w1.Close()
		_ = r2.Close()
		_ = w2.Close()
	})
	lspConn := lsp.NewRPCConn(r1, w2)
	mockLSP := lsp.NewClientFromConn("gopls", lspConn, projDir)
	m.ensureLSPManager().InjectClientForTest("gopls", projDir, mockLSP)
	t.Cleanup(m.shutdownLSPManager)

	// 打开一个未保存修改的脏标签页并挂一个延迟 autoSave 定时器，验证删项目后绝不会写回复活磁盘文件
	origBuf := editor.NewBuffer("package main\n")
	editBuf := editor.NewBuffer("package main\nfunc dirty() {}\n")
	tab := &codeEditorTab{
		Path:       dirtyFile,
		Name:       "main.go",
		FolderID:   "wsf_demo",
		OrigBuf:    origBuf,
		EditBuf:    editBuf,
		DiskLoaded: true,
	}
	m.codeWS.Tabs = []*codeEditorTab{tab}
	m.codeWS.ActiveTabPath = dirtyFile
	if m.codeWS.autoSaveTimers == nil {
		m.codeWS.autoSaveTimers = map[string]*time.Timer{}
	}
	m.codeWS.autoSaveTimers[canonicalTabPathKey(dirtyFile)] = time.AfterFunc(10*time.Hour, func() {
		_ = os.MkdirAll(projDir, 0o755)
		_ = os.WriteFile(dirtyFile, []byte("resurrected"), 0o600)
	})

	// 模拟外部 VS Code 窗口与 node.exe 文件锁
	extLocks := []filelock.LockerProcess{
		{
			PID:          8801,
			Name:         "Code.exe",
			AppName:      "Visual Studio Code — demo_project",
			AppType:      i18n.T("t_filelock_dir_match_window"),
			WindowHandle: 0x12345,
		},
		{
			PID:     8802,
			Name:    "node.exe",
			AppName: "Node.js",
			AppType: i18n.T("t_filelock_dir_match_handle"),
		},
	}
	var terminatedPIDs []uint32
	m.codeWS.inspectFolderLocksFn = func(_ string) ([]filelock.LockerProcess, error) {
		return append([]filelock.LockerProcess(nil), extLocks...), nil
	}
	m.codeWS.terminateFolderLocksFn = func(lockers []filelock.LockerProcess, _ bool) []filelock.TerminateResult {
		var res []filelock.TerminateResult
		killSet := map[uint32]bool{}
		for _, l := range lockers {
			killSet[l.PID] = true
			terminatedPIDs = append(terminatedPIDs, l.PID)
			res = append(res, filelock.TerminateResult{PID: l.PID, Name: l.Name, Success: true})
		}
		kept := extLocks[:0]
		for _, l := range extLocks {
			if !killSet[l.PID] {
				kept = append(kept, l)
			}
		}
		extLocks = kept
		return res
	}
	m.codeWS.deleteFolderDiskFn = func(_ context.Context, cleanPath string, _ bool, _, _ string, _ bool) error {
		return os.RemoveAll(cleanPath)
	}

	// 3. 打开删除项目预检弹窗并渲染无头 UI（同时验证零未追踪信号读 tt.Untracked() == 0）
	m.OpenDeleteWorkspaceProjectModal("wsf_demo")
	if !m.codeWS.DeleteFolderModal.Open {
		t.Fatal("expected DeleteFolderModal to open")
	}
	if m.codeWS.DeleteFolderModal.UnsavedTabCount != 1 {
		t.Fatalf("expected UnsavedTabCount=1, got %d", m.codeWS.DeleteFolderModal.UnsavedTabCount)
	}
	// 5 items: 1 workspace term + 1 commander service + 1 builtin LSP + 2 external locks (VS Code + Node.js)
	if len(m.codeWS.DeleteFolderModal.Occupancy) != 5 {
		t.Fatalf("expected 5 occupancy items, got %d: %+v", len(m.codeWS.DeleteFolderModal.Occupancy), m.codeWS.DeleteFolderModal.Occupancy)
	}

	ttModal := ui.NewTester(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		m.renderWorkspaceDeleteFolderModal(p)
	}, 900, 720)
	t.Cleanup(ttModal.Close)
	ttModal.Frame()
	if untracked := ttModal.Untracked(); len(untracked) != 0 {
		t.Fatalf("expected 0 untracked reactive reads in delete project modal, got %v", untracked)
	}

	// 4. 验证 A2 保护：未手动关闭内置终端/服务时点击删除，绝不静默强关终端，而是给出提示且项目不删
	m.CommitDeleteFolderModalAsync()
	if m.codeWS.DeleteFolderModal.ErrMsg == "" {
		t.Fatal("expected CommitDeleteFolderModalAsync to block with error when built-in terminals are still open")
	}
	if len(m.term.Sessions) != 1 {
		t.Fatal("built-in workspace terminal must NOT be auto-closed without explicit user release action")
	}
	if _, err := os.Stat(projDir); err != nil {
		t.Fatal("project folder on disk must NOT be deleted while built-in occupancy remains")
	}

	// 5. 测试单行手动关闭 VS Code 窗口占用项，再点「一键结束全部占用」释放其余全部项
	for _, occ := range m.codeWS.DeleteFolderModal.Occupancy {
		if occ.Kind == occKindExternalProc && occ.Locker.PID == 8801 {
			m.CloseSingleProjectOccupancyItem(occ)
			break
		}
	}
	if !slices.Contains(terminatedPIDs, uint32(8801)) {
		t.Fatalf("expected single-row close to terminate VS Code window locker 8801, got %v", terminatedPIDs)
	}
	if len(m.codeWS.DeleteFolderModal.Occupancy) != 4 {
		t.Fatalf("expected 4 remaining occupancy items after closing VS Code, got %d", len(m.codeWS.DeleteFolderModal.Occupancy))
	}

	m.ReleaseAllProjectOccupancyAsync()
	if len(m.codeWS.DeleteFolderModal.Occupancy) != 0 {
		t.Fatalf("expected 0 occupancy items after ReleaseAllProjectOccupancyAsync, got %+v", m.codeWS.DeleteFolderModal.Occupancy)
	}
	if len(m.term.Sessions) != 0 || len(crossStub.closed) != 1 || !mockLSP.IsClosed() || !slices.Contains(terminatedPIDs, uint32(8802)) {
		t.Fatalf("expected all built-in and external locks released: wsTerms=%d crossClosed=%v lspClosed=%v pids=%v",
			len(m.term.Sessions), crossStub.closed, mockLSP.IsClosed(), terminatedPIDs)
	}

	// 6. 占用清零后执行最终删除：验证磁盘文件夹被删除、脏标签与 autoSaveTimer 清理、项目从工作区列表移除
	m.codeWS.DeleteFolderModal.DeleteMode = "permanent"
	m.CommitDeleteFolderModalAsync()
	ttModal.Frame()

	if m.codeWS.DeleteFolderModal.Open {
		t.Fatal("expected DeleteFolderModal to close after successful deletion")
	}
	if _, err := os.Stat(projDir); !os.IsNotExist(err) {
		t.Fatalf("expected project directory %s deleted from disk, stat err=%v", projDir, err)
	}
	if len(m.codeWS.Data.Folders) != 1 || m.codeWS.Data.Folders[0].ID != "wsf_keep" {
		t.Fatalf("expected deleted project removed from workspace folders, remaining=%+v", m.codeWS.Data.Folders)
	}
	if len(m.codeWS.Tabs) != 1 || !tab.Untitled || tab.EditBuf != editBuf || tab.Path == dirtyFile || !tab.modified() || len(m.codeWS.autoSaveTimers) != 0 {
		t.Fatalf("expected live untitled draft and no pending auto-save, tabs=%d timers=%d",
			len(m.codeWS.Tabs), len(m.codeWS.autoSaveTimers))
	}
}

func TestProjectDeleteRemoveOnlyAndProtectedPathGuard(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	keepOnDiskDir := filepath.Join(t.TempDir(), "keep_on_disk")
	if err := os.MkdirAll(keepOnDiskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "wsf_only", Name: "keep_on_disk", Path: keepOnDiskDir, Source: "manual"},
	}
	m.codeWS.inspectFolderLocksFn = func(_ string) ([]filelock.LockerProcess, error) { return nil, nil }

	m.OpenDeleteWorkspaceProjectModal("wsf_only")
	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		m.renderWorkspaceDeleteFolderModal(p)
	}, 900, 700)
	t.Cleanup(tt.Close)
	tt.Frame()

	// 点击底部「仅从工作台移除」，验证列表已移除且磁盘文件夹完好保留
	if err := tt.Click(i18n.T("t_codews_delproj_btn_remove_only")); err != nil {
		t.Fatalf("click remove-only button failed: %v", err)
	}
	tt.Frame()
	if len(m.codeWS.Data.Folders) != 0 {
		t.Fatalf("expected folder removed from workspace list, got %+v", m.codeWS.Data.Folders)
	}
	if _, err := os.Stat(keepOnDiskDir); err != nil {
		t.Fatalf("remove-only must preserve folder on disk: %v", err)
	}

	// 受保护路径（用户主目录）绝不允许打开磁盘删除弹窗
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		m.OpenDeleteSubFolderModal(home)
		if m.codeWS.DeleteFolderModal.Open {
			t.Fatalf("protected user home directory %q must never be admitted into disk delete modal", home)
		}
	}
}

func TestProjectDeleteRealDiskLockBlocksPermanentPartialWipeout(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	m, _ := newTestCodeWSModule(t, false)
	base := t.TempDir()
	projDir := filepath.Join(base, "real_locked_project")
	srcDir := filepath.Join(projDir, "src")
	dbDir := filepath.Join(projDir, "storage")
	for _, d := range []string{srcDir, dbDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	srcFile := filepath.Join(srcDir, "core.go")
	gitConfig := filepath.Join(projDir, ".gitconfig_local")
	dbFile := filepath.Join(dbDir, "state.db")
	for f, body := range map[string]string{
		srcFile:   "package core\nfunc Run() {}\n",
		gitConfig: "[core]\nrepositoryformatversion = 0\n",
		dbFile:    "sqlite-bytes",
	} {
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "wsf_real", Name: "real_locked_project", Path: projDir, Source: "manual"},
	}

	// 不注入任何 deleteFolderDiskFn 桩函数，走真实 Windows 永久删除执行链（#4）
	// 模拟探测瞬时未检出占用，但提交删除时深层 dbFile 实际被无 FILE_SHARE_DELETE 句柄锁定
	m.codeWS.inspectFolderLocksFn = func(_ string) ([]filelock.LockerProcess, error) {
		return nil, nil
	}

	lockedFH, err := os.OpenFile(dbFile, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lockedFH.Close() }()

	m.OpenDeleteWorkspaceProjectModal("wsf_real")
	m.codeWS.DeleteFolderModal.DeleteMode = "permanent"
	m.CommitDeleteFolderModalAsync()

	if !m.codeWS.DeleteFolderModal.Open || m.codeWS.DeleteFolderModal.ErrMsg == "" {
		t.Fatalf("expected permanent delete to fail and stay open with error when dbFile is locked, open=%v err=%q",
			m.codeWS.DeleteFolderModal.Open, m.codeWS.DeleteFolderModal.ErrMsg)
	}
	// 核心防半毁断言：未锁定的源码与配置文件必须 100% 保留在磁盘上！
	for _, f := range []string{srcFile, gitConfig, dbFile} {
		if _, serr := os.Stat(f); serr != nil {
			t.Fatalf("unlocked project file %s was wiped out during failed delete! err=%v", f, serr)
		}
	}

	// 释放文件锁后再次提交真实永久删除：整个项目目录干净移除
	_ = lockedFH.Close()
	m.CommitDeleteFolderModalAsync()
	if m.codeWS.DeleteFolderModal.Open {
		t.Fatalf("expected modal closed after unlocked permanent delete, err=%q", m.codeWS.DeleteFolderModal.ErrMsg)
	}
	if _, serr := os.Stat(projDir); !os.IsNotExist(serr) {
		t.Fatalf("expected projDir removed from disk, stat err=%v", serr)
	}
}

func TestProjectDeleteMonotonicGenExternalBlockAndUnsavedMutationGuard(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	base := t.TempDir()
	projA := filepath.Join(base, "proj_a")
	projB := filepath.Join(base, "proj_b")
	projC := filepath.Join(base, "proj_c")
	for _, d := range []string{projA, projB, projC} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fileC := filepath.Join(projC, "app.go")
	if err := os.WriteFile(fileC, []byte("package app\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "f_a", Name: "proj_a", Path: projA, Source: "manual"},
		{ID: "f_b", Name: "proj_b", Path: projB, Source: "manual"},
		{ID: "f_c", Name: "proj_c", Path: projC, Source: "manual"},
	}
	m.codeWS.inspectFolderLocksFn = func(_ string) ([]filelock.LockerProcess, error) { return nil, nil }
	m.codeWS.deleteFolderDiskFn = func(_ context.Context, cleanPath string, _ bool, _, _ string, _ bool) error {
		return os.RemoveAll(cleanPath)
	}

	// 1. 打开 proj_a (Gen=1) -> 关闭 -> 打开并成功删除 proj_b -> 打开 proj_c：验证 Gen 单调递增绝不回退为 1（#8）
	m.OpenDeleteWorkspaceProjectModal("f_a")
	genA := m.codeWS.DeleteFolderModal.Gen
	m.codeWS.DeleteFolderModal.Open = false

	m.OpenDeleteWorkspaceProjectModal("f_b")
	m.codeWS.DeleteFolderModal.DeleteMode = "permanent"
	m.CommitDeleteFolderModalAsync()
	if m.codeWS.DeleteFolderModal.Open {
		t.Fatal("expected proj_b deleted")
	}

	// 为 proj_c 打开干净标签页，然后打开弹窗
	tabC := &codeEditorTab{
		Path:       fileC,
		Name:       "app.go",
		FolderID:   "f_c",
		OrigBuf:    editor.NewBuffer("package app\n"),
		EditBuf:    editor.NewBuffer("package app\n"),
		DiskLoaded: true,
	}
	m.codeWS.Tabs = []*codeEditorTab{tabC}

	m.OpenDeleteWorkspaceProjectModal("f_c")
	genC := m.codeWS.DeleteFolderModal.Gen
	if genC <= genA || genC == 1 {
		t.Fatalf("expected monotonic Gen after successful delete, genA=%d genC=%d", genA, genC)
	}

	// 2. 存在未解除外部锁（含需在 IDE 手动关闭的 ManualCloseOnly 条目）时硬拦截提交（#4）
	m.codeWS.DeleteFolderModal.Occupancy = []projectOccupancyItem{{
		Key:         "ext::9999:0",
		Kind:        occKindExternalProc,
		Title:       "Visual Studio Code",
		CanClose:    false,
		IsManualIDE: true,
		Locker:      filelock.LockerProcess{PID: 9999, Name: "Code.exe", ManualCloseOnly: true},
	}}
	m.codeWS.DeleteFolderModal.DeleteMode = "permanent"
	m.CommitDeleteFolderModalAsync()
	if m.codeWS.DeleteFolderModal.ErrMsg == "" || !m.codeWS.DeleteFolderModal.Open {
		t.Fatal("expected external occupancy to block CommitDeleteFolderModalAsync")
	}
	m.codeWS.DeleteFolderModal.Occupancy = nil

	// 3. 预检完成后用户在编辑器（如独立编辑浮窗）产生了新的未保存修改：提交必须先拦截并刷新未保存警告，绝不静默丢弃（#9）
	tabC.EditBuf.Set("package app\nfunc unsavedAfterPreflight() {}\n")
	m.CommitDeleteFolderModalAsync()
	if !m.codeWS.DeleteFolderModal.Open || m.codeWS.DeleteFolderModal.UnsavedTabCount != 1 {
		t.Fatalf("expected new unsaved edit after preflight to block first commit and refresh warning, open=%v unsaved=%d",
			m.codeWS.DeleteFolderModal.Open, m.codeWS.DeleteFolderModal.UnsavedTabCount)
	}
	if _, serr := os.Stat(projC); serr != nil {
		t.Fatalf("projC must not be deleted before user sees updated unsaved warning: %v", serr)
	}

	// 用户看到刷新后的未保存警告并二次确认点击删除：正常放行完成删除
	m.CommitDeleteFolderModalAsync()
	if m.codeWS.DeleteFolderModal.Open {
		t.Fatalf("expected second commit after acknowledging unsaved warning to succeed, err=%q", m.codeWS.DeleteFolderModal.ErrMsg)
	}
}

func TestProjectDeleteSplitPaneTearOutAndSingleLSPStop(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	base := t.TempDir()
	projA := filepath.Join(base, "proj_a")
	projB := filepath.Join(base, "proj_b")
	for _, d := range []string{projA, projB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "f_a", Name: "proj_a", Path: projA, Source: "manual"},
		{ID: "f_b", Name: "proj_b", Path: projB, Source: "manual"},
	}
	m.codeWS.inspectFolderLocksFn = func(_ string) ([]filelock.LockerProcess, error) { return nil, nil }

	// 1. 分屏会话：paneA 在 projA（非活动窗格），paneB 已切到 projB（活动窗格） -> 必须检出 paneA 且关闭时保留 paneB（#13、#14）
	paneA := &embeddedTermPane{ID: "pa", Title: "watch-a", ReportedCWD: projA, WorkDir: projA, Running: true}
	paneB := &embeddedTermPane{ID: "pb", Title: "work-b", ReportedCWD: projB, WorkDir: projB, Spec: termkit.LaunchSpec{Dir: projA, DisplayDir: projA}, Running: true}
	splitRoot := &termkit.SplitNode{
		Axis:   termkit.SplitVertical,
		Ratio:  50,
		First:  termkit.NewLeaf("pa"),
		Second: termkit.NewLeaf("pb"),
	}
	splitSess := &embeddedTermSession{
		ID:           "ws_split",
		ProjectID:    "f_a",
		CustomTitle:  "Split Term",
		Root:         splitRoot,
		Panes:        map[string]*embeddedTermPane{"pa": paneA, "pb": paneB},
		ActivePaneID: "pb",
	}
	m.term.Sessions = []*embeddedTermSession{splitSess}

	// 2. 撕离独立浮窗终端（位于 m.term.TearOutWindows #12）
	tearPane := &embeddedTermPane{ID: "pt", Title: "tear", WorkDir: projA, Running: true}
	tearSess := &embeddedTermSession{
		ID:           "ws_tear",
		ProjectID:    "f_a",
		CustomTitle:  "Tear Term",
		Root:         termkit.NewLeaf("pt"),
		Panes:        map[string]*embeddedTermPane{"pt": tearPane},
		ActivePaneID: "pt",
	}
	m.term.TearOutWindows = map[string]*wsTearOutEntry{
		"ws_tear": {Session: tearSess},
	}

	// 3. 同一项目下两个不同的 LSP 实例（gopls 与 vtsls）：单行点击停止 gopls 不得误停 vtsls（#15）
	r1, w1, _ := os.Pipe()
	r2, w2, _ := os.Pipe()
	r3, w3, _ := os.Pipe()
	r4, w4, _ := os.Pipe()
	t.Cleanup(func() {
		for _, f := range []*os.File{r1, w1, r2, w2, r3, w3, r4, w4} {
			if f != nil {
				_ = f.Close()
			}
		}
	})
	lspGo := lsp.NewClientFromConn("gopls", lsp.NewRPCConn(r1, w2), projA)
	lspTS := lsp.NewClientFromConn("vtsls", lsp.NewRPCConn(r3, w4), projA)
	mgr := m.ensureLSPManager()
	mgr.InjectClientForTest("gopls", projA, lspGo)
	mgr.InjectClientForTest("vtsls", projA, lspTS)
	t.Cleanup(m.shutdownLSPManager)

	m.OpenDeleteWorkspaceProjectModal("f_a")
	// 预期 4 项：分屏 paneA + 撕离终端 ws_tear + gopls + vtsls
	if len(m.codeWS.DeleteFolderModal.Occupancy) != 4 {
		t.Fatalf("expected 4 occupancy items, got %d: %+v", len(m.codeWS.DeleteFolderModal.Occupancy), m.codeWS.DeleteFolderModal.Occupancy)
	}

	// 单行停止 gopls：vtsls 必须仍然存活！
	for _, it := range m.codeWS.DeleteFolderModal.Occupancy {
		if it.Kind == occKindBuiltinLSP && it.LSPServer == "gopls" {
			m.CloseSingleProjectOccupancyItem(it)
			break
		}
	}
	if !lspGo.IsClosed() || lspTS.IsClosed() {
		t.Fatalf("single-row LSP stop should close only gopls (closed=%v) and preserve vtsls (closed=%v)", lspGo.IsClosed(), lspTS.IsClosed())
	}

	// 一键释放剩余占用：验证撕离终端关闭、vtsls 关闭、分屏会话仅剥离 pa 而保留 pb
	m.ReleaseAllProjectOccupancyAsync()
	if len(m.codeWS.DeleteFolderModal.Occupancy) != 0 {
		t.Fatalf("expected 0 remaining occupancy items, got %+v", m.codeWS.DeleteFolderModal.Occupancy)
	}
	if len(m.term.TearOutWindows) != 0 {
		t.Fatal("expected workspace TearOutWindow terminal to be closed")
	}
	if !lspTS.IsClosed() {
		t.Fatal("expected vtsls closed after release all")
	}
	if splitSess.Panes["pa"] != nil || splitSess.Panes["pb"] == nil {
		t.Fatalf("expected only occupied pane 'pa' closed while sibling pane 'pb' in projB survives, panes=%+v", splitSess.Panes)
	}
}

func TestProjectDeleteWorkspaceFileRelocationAndNestedRootCleanup(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	base := t.TempDir()
	monoRoot := filepath.Join(base, "monorepo")
	nestedApp := filepath.Join(monoRoot, "packages", "app")
	keepSibling := filepath.Join(base, "keep_repo")
	for _, d := range []string{nestedApp, keepSibling} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 将活动 .deck_ws.json 工作区配置文件放置在待删的 monoRoot 内部（#18），并同时挂载父目录与嵌套子目录为根项目（#19）
	insideWSFile := filepath.Join(monoRoot, "team.deck_ws.json")
	if err := os.WriteFile(insideWSFile, []byte(`{"name":"team","folders":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m.codeWS.Data.ActiveWorkspaceFile = insideWSFile
	m.codeWS.Data.ActiveWorkspaceName = "team"
	m.codeWS.Data.RecentWorkspaces = []string{insideWSFile}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "f_mono", Name: "monorepo", Path: monoRoot, Source: "manual"},
		{ID: "f_nested", Name: "app", Path: nestedApp, Source: "manual"},
		{ID: "f_keep", Name: "keep_repo", Path: keepSibling, Source: "manual"},
	}
	m.codeWS.inspectFolderLocksFn = func(_ string) ([]filelock.LockerProcess, error) { return nil, nil }
	m.codeWS.deleteFolderDiskFn = func(_ context.Context, cleanPath string, _ bool, _, _ string, _ bool) error {
		return os.RemoveAll(cleanPath)
	}

	m.OpenDeleteWorkspaceProjectModal("f_mono")
	m.codeWS.DeleteFolderModal.DeleteMode = "permanent"
	m.CommitDeleteFolderModalAsync()

	if q := m.codeWS.WSFileQueue; q != nil {
		_ = q.FlushAll("")
	}

	// 1. 已删父项目目录绝不能被 .deck_ws.json 保存队列重新 MkdirAll 复活（#18）
	if _, serr := os.Stat(monoRoot); !os.IsNotExist(serr) {
		t.Fatalf("deleted directory %s was resurrected by workspace file sync! stat err=%v", monoRoot, serr)
	}
	if strings.HasPrefix(strings.ToLower(m.codeWS.Data.ActiveWorkspaceFile), strings.ToLower(monoRoot)) {
		t.Fatalf("expected ActiveWorkspaceFile relocated outside deleted monoRoot, got %q", m.codeWS.Data.ActiveWorkspaceFile)
	}

	// 2. 位于被删父目录内的嵌套根项目 f_nested 必须一并清理，仅保留 f_keep（#19）
	if len(m.codeWS.Data.Folders) != 1 || m.codeWS.Data.Folders[0].ID != "f_keep" {
		t.Fatalf("expected both parent and nested root folders removed, got %+v", m.codeWS.Data.Folders)
	}
}

func TestProjectDeleteSubprojectCommandReadOnlyMultiSelectSSHPrivacyAndWSLParser(t *testing.T) {
	m, stubHost := newTestCodeWSModule(t, false)
	base := t.TempDir()
	containerDir := filepath.Join(base, "all_projects")
	subA := filepath.Join(containerDir, "sub_alpha")
	subB := filepath.Join(containerDir, "sub_beta")
	for _, d := range []string{subA, subB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "go.mod"), []byte("module sub\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "f_container", Name: "all_projects", Path: containerDir, Source: "manual"},
	}
	m.codeWS.Data.ActiveFolderID = "f_container"
	m.codeWS.Data.ContainerFolders = map[string]bool{codews.PathKey(containerDir): true}
	m.codeWS.Data.ActiveSubDir = subA
	m.codeWS.TreeSelectedPath = subA
	m.codeWS.inspectFolderLocksFn = func(_ string) ([]filelock.LockerProcess, error) { return nil, nil }

	// 1. 集合目录下聚焦子项目 sub_alpha 时，全局命令 codews.delete_active_project 必须指向 sub_alpha 而非整个父集合（#20）
	var delCmd *host.CommandAction
	for _, cmd := range m.Commands() {
		if cmd.ID == "codews.delete_active_project" {
			c := cmd
			delCmd = &c
			break
		}
	}
	if delCmd == nil {
		t.Fatal("missing codews.delete_active_project command")
	}
	delCmd.Execute()
	if !m.codeWS.DeleteFolderModal.Open || !equalPath(m.codeWS.DeleteFolderModal.TargetPath, subA) || m.codeWS.DeleteFolderModal.FolderID != "" {
		t.Fatalf("expected global delete command to target focused subproject %q (FolderID=''), got path=%q fid=%q",
			subA, m.codeWS.DeleteFolderModal.TargetPath, m.codeWS.DeleteFolderModal.FolderID)
	}
	m.codeWS.DeleteFolderModal.Open = false

	// 2. 只读模式下子目录删除必须被拦截（#21）
	stubHost.writable = false
	m.OpenDeleteSubFolderModal(subA)
	if m.codeWS.DeleteFolderModal.Open {
		t.Fatal("read-only mode must block OpenDeleteSubFolderModal")
	}
	stubHost.writable = true

	// 3. SSH 远程子目录必须在 filepath.Clean 破坏 ssh:// 前缀之前被精准识别拦截（#26）
	m.ConfirmDeleteTreeEntry("ssh://prod-box/srv/app/subdir", true)
	if m.codeWS.DeleteFolderModal.Open {
		t.Fatal("SSH URI directory must never enter local disk delete preflight modal")
	}

	// 4. 多选多个子项目文件夹删除时必须升级进入预检弹窗而非绕过预检（#22）
	m.codeWS.DirCache = map[string][]codews.DirEntry{
		containerDir: {
			{Name: "sub_alpha", Path: subA, IsDir: true},
			{Name: "sub_beta", Path: subB, IsDir: true},
		},
	}
	m.setWorkspaceDirExpanded("f_container", containerDir, containerDir, true)
	m.codeWS.TreeRevision++
	selKeys := map[string]bool{}
	for _, row := range m.currentSidebarTreeRows() {
		rp, rdir := sidebarTreeRowTarget(row)
		if rdir && (equalPath(rp, subA) || equalPath(rp, subB)) {
			selKeys[row.Key] = true
		}
	}
	m.codeWS.treeSelection = sidebarTreeSelection{keys: selKeys}
	m.confirmDeleteTreeSelection()
	if !m.codeWS.DeleteFolderModal.Open || len(m.codeWS.DeleteFolderModal.Targets) != 2 {
		t.Fatalf("expected multi-folder selection to open preflight modal with 2 targets, open=%v targets=%+v",
			m.codeWS.DeleteFolderModal.Open, m.codeWS.DeleteFolderModal.Targets)
	}
	m.codeWS.DeleteFolderModal.Open = false

	// 5. WSL /proc/<pid>/stat 解析器防恶意 comm 换行/制表符/右括号注入核验（#7）
	maliciousStat := "4242 (evil\n9999\tfake) name) S 1 4242 4242 0 -1 4194304 10 0 0 0 1 2 0 0 20 0 1 0 987654321 1024 10 18446744073709551615"
	var stream []byte
	stream = append(stream, []byte("M\x004242\x00handle\x00"+maliciousStat+"\x00I\x001\x00\x00\x00")...)
	wslLocks, wslIncomp := parseWSLProcLockStream("Ubuntu", stream)
	if !wslIncomp || len(wslLocks) != 1 {
		t.Fatalf("expected 1 parsed WSL locker and incomplete=true, got len=%d incomp=%v locks=%+v", len(wslLocks), wslIncomp, wslLocks)
	}
	if wslLocks[0].PID != 4242 || wslLocks[0].StartTime != 987654321 || strings.ContainsAny(wslLocks[0].Name, "\n\t") {
		t.Fatalf("unexpected parsed WSL locker (comm injection not sanitized or starttime wrong): %+v", wslLocks[0])
	}

	// 6. 隐私模式下删除错误消息不得泄露用户真实主目录敏感路径（#30）
	stubHost.cfg.PrivacyMask = true
	homeDir, _ := os.UserHomeDir()
	if homeDir != "" {
		fakeSecretPath := filepath.Join(homeDir, "secret_project", "db.sqlite")
		m.codeWS.deleteFolderDiskFn = func(_ context.Context, _ string, _ bool, _, _ string, _ bool) error {
			return &os.PathError{Op: "remove", Path: fakeSecretPath, Err: os.ErrPermission}
		}
		m.OpenDeleteSubFolderModal(subA)
		m.codeWS.DeleteFolderModal.DeleteMode = "permanent"
		m.CommitDeleteFolderModalAsync()
		if strings.Contains(strings.ToLower(m.codeWS.DeleteFolderModal.ErrMsg), strings.ToLower(homeDir)) {
			t.Fatalf("privacy mode leaked user home path %q in modal ErrMsg %q", homeDir, m.codeWS.DeleteFolderModal.ErrMsg)
		}
	}
}

func TestProjectDeleteMixedModesAndConfirmation(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	root := t.TempDir()
	var items []treeSelectionItem
	for _, name := range []string{"local_a", "local_b", "local_c", "permanent"} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		items = append(items, treeSelectionItem{path: dir, dir: true})
	}
	m.codeWS.inspectFolderLocksFn = func(string) ([]filelock.LockerProcess, error) { return nil, nil }
	calls := map[string]bool{}
	m.codeWS.deleteFolderDiskFn = func(_ context.Context, p string, _ bool, _, _ string, permanent bool) error {
		calls[filepath.Base(p)] = permanent
		return nil
	}
	m.OpenDeleteTreeSelectionModal(items)
	dm := &m.codeWS.DeleteFolderModal
	if dm.Blocked || len(dm.Targets) != 4 {
		t.Fatalf("preflight %s", dm.ErrMsg)
	}
	for i := range dm.Targets {
		dm.Targets[i].Recycle = recycleStatusSupported
	}
	dm.Targets[3].Recycle = recycleStatusDisabledByPolicy
	dm.CanRecycle = true
	dm.DeleteMode = "recycle"
	dm.RecycleDenyKey = "t_codews_delproj_perm_only_policy"
	tt := ui.NewTester(func() { m.renderWorkspaceDeleteFolderModal(uikit.PaletteFor(true)) }, 1080, 680)
	t.Cleanup(tt.Close)
	tt.Frame()
	if err := tt.Click(i18n.T("t_codews_delproj_review_permanent")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !dm.ConfirmPermanent || len(calls) != 0 {
		t.Fatalf("missing review step %v", calls)
	}
	if _, found := tt.Find(m.maskPath(items[3].path)); !found {
		t.Fatal("permanent target not visible")
	}
	if _, found := tt.Find(m.maskPath(items[0].path)); found {
		t.Fatal("recyclable item on permanent confirmation list")
	}
	if n := len(tt.Untracked()); n != 0 {
		t.Fatalf("untracked reads %v", tt.Untracked())
	}
	m.CommitDeleteFolderModalAsync()
	if len(calls) != 4 || !calls["permanent"] || calls["local_a"] || calls["local_b"] || calls["local_c"] {
		t.Fatalf("wrong delete modes %v", calls)
	}
}

func TestProjectDeleteBindsIdentityAcrossRechecks(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	root := t.TempDir()
	dir := filepath.Join(root, "project")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	m.codeWS.inspectFolderLocksFn = func(string) ([]filelock.LockerProcess, error) { return nil, nil }
	m.OpenDeleteSubFolderModal(dir)
	dm := &m.codeWS.DeleteFolderModal
	original := dm.Targets[0].Identity
	if !original.Valid {
		t.Fatalf("identity missing %s", dm.ErrMsg)
	}
	if err := os.Rename(dir, dir+"_old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	m.RefreshDeleteFolderOccupancyAsync()
	m.CommitDeleteFolderModalAsync()
	if !dm.Blocked || dm.ErrMsg == "" || !original.Matches(dm.Targets[0].Identity) {
		t.Fatalf("replacement accepted %+v", dm)
	}
	if _, e := os.Stat(dir); e != nil {
		t.Fatal(e)
	}
	dm.Open = false
	m.OpenDeleteSubFolderModal(filepath.Join(root, "absent"))
	if !dm.Blocked {
		t.Fatal("missing identity did not block submission")
	}
}

func TestProjectDeleteLiveDraftAndWorkspaceMigration(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	root := t.TempDir()
	dir := filepath.Join(root, "private")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "team.deck_ws.json")
	if err := os.WriteFile(old, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(m.codeWorkspacesDir(), 0700); err != nil {
		t.Fatal(err)
	}
	def := filepath.Join(m.codeWorkspacesDir(), "default.deck_ws.json")
	if err := os.WriteFile(def, []byte("leave default alone"), 0600); err != nil {
		t.Fatal(err)
	}
	m.codeWS.Data.ActiveWorkspaceFile = old
	m.codeWS.Data.ActiveWorkspaceName = "team"
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "root", Path: root, Name: "parent"}}
	m.codeWS.Data.ActiveFolderID = "root"
	s := &embeddedTermSession{ID: "other", WorkspaceKey: m.activeWorkspaceScopeKey()}
	m.term.Sessions = []*embeddedTermSession{s}
	file := filepath.Join(dir, "note.md")
	tab := &codeEditorTab{Path: file, Name: "note.md", OrigBuf: editor.NewBuffer("old"), EditBuf: editor.NewBuffer("old"), DiskContent: "old", DiskLoaded: true}
	m.codeWS.Tabs = []*codeEditorTab{tab}
	m.codeWS.ActiveTabPath = file
	m.codeWS.inspectFolderLocksFn = func(string) ([]filelock.LockerProcess, error) { return nil, nil }
	m.codeWS.deleteFolderDiskFn = func(_ context.Context, p string, _ bool, _, _ string, _ bool) error {
		if !m.isPathUnderActiveDeletion(file) {
			t.Fatal("editor writes not blocked")
		}
		tab.EditBuf.Set("edited during deletion")
		return os.RemoveAll(p)
	}
	m.OpenDeleteSubFolderModal(dir)
	m.CommitDeleteFolderModalAsync()
	if dm := m.codeWS.DeleteFolderModal; dm.Open {
		t.Fatalf("commit failed %v", dm.ErrMsg)
	}
	if !tab.Untitled || !tab.modified() || tab.Path == file || tab.Path != m.codeWS.ActiveTabPath {
		t.Fatalf("draft lost %v", tab.Path)
	}
	snap := m.snapshotSourceDrafts()
	if len(snap) != 1 || !snap[0].Untitled || snap[0].Content != "edited during deletion" {
		t.Fatalf("draft did not persist: %v", snap)
	}
	m.codeWS.Tabs = nil
	m.restoreSourceDrafts(snap)
	if len(m.codeWS.Tabs) != 1 || !m.codeWS.Tabs[0].Untitled || m.codeWS.Tabs[0].EditBuf.String() != snap[0].Content {
		t.Fatal("restored draft unavailable")
	}
	if err := m.FlushWorkspaceSaves(); err != nil {
		t.Fatal(err)
	}
	if stringVal, e := os.ReadFile(def); e != nil || string(stringVal) != "leave default alone" {
		t.Fatal("default workspace overwritten")
	}
	if s.WorkspaceKey != m.activeWorkspaceScopeKey() || s.WorkspaceKey == workspaceScopeKeyForPath(old) {
		t.Fatal("terminal left assigned to deleted workspace")
	}
	if _, fs, e := codews.LoadWorkspaceFile(m.codeWS.Data.ActiveWorkspaceFile); e != nil || len(fs) != 1 || !equalPath(fs[0].Path, root) {
		t.Fatalf("workspace missing %v %v", fs, e)
	}
	if _, e := os.Stat(dir); !os.IsNotExist(e) {
		t.Fatalf("resurrected directory %v", e)
	}
}

func TestProjectDeleteMovedPaneDoesNotClose(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	ap := &embeddedTermPane{ID: "a", WorkDir: dir, Running: true}
	bp := &embeddedTermPane{ID: "b", WorkDir: dir, Running: true}
	s := &embeddedTermSession{ID: "session", ActivePaneID: "a", Panes: map[string]*embeddedTermPane{"a": ap, "b": bp}, Root: &termkit.SplitNode{Axis: termkit.SplitVertical, First: termkit.NewLeaf("a"), Second: termkit.NewLeaf("b")}}
	m.term.Sessions = []*embeddedTermSession{s}
	m.codeWS.inspectFolderLocksFn = func(string) ([]filelock.LockerProcess, error) { return nil, nil }
	m.OpenDeleteSubFolderModal(dir)
	stale := m.codeWS.DeleteFolderModal.Occupancy[0]
	bp.ReportedCWD = t.TempDir()
	m.CloseSingleProjectOccupancyItem(stale)
	if len(m.term.Sessions) != 1 || len(s.Panes) != 2 {
		t.Fatal("stale approval closed a moved pane")
	}
	m.ReleaseAllProjectOccupancyAsync()
	if len(s.Panes) != 1 || s.Panes["b"] != bp {
		t.Fatal("non-targeted pane lost")
	}
}

func TestProjectDeleteQueuedWritesAndTransientFailures(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	target := t.TempDir()
	file := filepath.Join(target, "file.txt")
	if err := os.WriteFile(file, []byte("orig"), 0600); err != nil {
		t.Fatal(err)
	}
	tab := &codeEditorTab{Path: file, Name: "file.txt", DiskLoaded: true, DiskContent: "orig", OrigBuf: editor.NewBuffer("orig"), EditBuf: editor.NewBuffer("changed")}
	m.codeWS.Tabs = []*codeEditorTab{tab}
	m.codeWS.Data.AutoSaveMode = "afterDelay"
	queue := editorTestUI(t, m)
	m.codeWS.inspectFolderLocksFn = func(string) ([]filelock.LockerProcess, error) { return nil, nil }
	m.OpenDeleteSubFolderModal(target)
	dm := &m.codeWS.DeleteFolderModal
	editorDrainUntil(t, queue, func() bool { return !dm.Inspecting })
	if dm.Blocked {
		t.Fatal(dm.ErrMsg)
	}
	m.scheduleAutoSaveAfterDelay(tab)
	release := m.beginEditorWrite()
	m.codeWS.deleteFolderDiskFn = func(context.Context, string, bool, string, string, bool) error { return os.ErrPermission }
	m.CommitDeleteFolderModalAsync()
	if !dm.Deleting || !m.isPathUnderActiveDeletion(file) || len(m.codeWS.autoSaveTimers) != 0 {
		release()
		t.Fatal("missing save block")
	}
	another := m.beginEditorWrite()
	release()
	editorDrainUntil(t, queue, func() bool { return !dm.Deleting && !dm.Inspecting })
	another()
	if !dm.Open || dm.ErrMsg == "" || m.isPathUnderActiveDeletion(file) || len(m.codeWS.autoSaveTimers) != 1 || tab.Untitled || !tab.modified() {
		t.Fatal("failed deletion did not resume saves or lost draft")
	}
	if m.codeWS.Operation != nil {
		t.Fatal("workspace is still blocked")
	}
	m.cancelAutoSaveTimer(file)
}

func TestProjectDeleteRemainderRecheckAndConfirmation(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	dir := filepath.Join(t.TempDir(), ".agentdeck_del_test")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	m.codeWS.inspectFolderLocksFn = func(string) ([]filelock.LockerProcess, error) { return nil, nil }
	m.OpenDeleteSubFolderModal(dir)
	dm := &m.codeWS.DeleteFolderModal
	dm.Targets[0].IsRemainder = true
	dm.ErrMsg = i18n.T("t_codews_delproj_remaining")
	m.RefreshDeleteFolderOccupancyAsync()
	tt := ui.NewTester(func() { m.renderWorkspaceDeleteFolderModal(uikit.PaletteFor(false)) }, 1080, 680)
	t.Cleanup(tt.Close)
	tt.Frame()
	for _, k := range []string{"t_codews_menu_reveal_dir", "t_codews_delproj_btn_recheck", "t_codews_delproj_review_permanent"} {
		if _, ok := tt.Find(i18n.T(k)); !ok {
			t.Fatalf("action missing: %s", k)
		}
	}
	if err := tt.Click(i18n.T("t_codews_delproj_btn_recheck")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !dm.Targets[0].IsRemainder || dm.CanRecycle || dm.Blocked {
		t.Fatalf("recheck changed disposition %+v", dm)
	}
	m.CommitDeleteFolderModalAsync()
	if _, err := os.Stat(dir); err != nil || !dm.ConfirmPermanent {
		t.Fatalf("no second confirmation %v", err)
	}
	m.CommitDeleteFolderModalAsync()
	if dm.Open {
		t.Fatal(dm.ErrMsg)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("failed to clean up remainder")
	}
}
