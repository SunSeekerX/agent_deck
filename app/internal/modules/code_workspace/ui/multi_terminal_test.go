package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
)

func TestMultiTerminalAutoNumberingAndInlineRename(t *testing.T) {
	mod, _ := newTestCodeWSModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()
	projDir := t.TempDir()
	folder := codews.WorkspaceFolder{ID: "wsf-multi", Name: "my_repo", Path: projDir}
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod.codeWS.Data.ActiveFolderID = folder.ID

	s1 := mod.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "", "win", false, "")
	s2 := mod.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "", "win", false, "")
	s3 := mod.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "", "win", false, "")
	if s1 == nil || s2 == nil || s3 == nil {
		t.Fatal("failed to launch 3 terminals in same directory")
	}
	if s1.displayTitle() == s2.displayTitle() || s2.displayTitle() == s3.displayTitle() {
		t.Fatalf("expected unique auto-numbered titles, got %q, %q, %q", s1.displayTitle(), s2.displayTitle(), s3.displayTitle())
	}
	if !strings.HasSuffix(s2.displayTitle(), "#2") || !strings.HasSuffix(s3.displayTitle(), "#3") {
		t.Fatalf("expected #2 and #3 suffixes, got %q and %q", s2.displayTitle(), s3.displayTitle())
	}

	// 关闭 #2 后再新建应优先复用空闲编号 #2
	mod.closeTerminalSession(s2.ID)
	s4 := mod.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "", "win", false, "")
	if s4 == nil || !strings.HasSuffix(s4.displayTitle(), "#2") {
		t.Fatalf("expected reused #2 suffix, got %v", s4)
	}

	// 内联重命名提交并同步更新画布标题
	mod.beginRenameWorkspaceTerm(s4)
	mod.codeWS.RenameTermDraft = "API Dev Server"
	mod.commitRenameWorkspaceTerm(s4)
	if s4.displayTitle() != "API Dev Server" || mod.codeWS.RenamingTermID != "" {
		t.Fatalf("inline rename failed: title=%q renaming=%q", s4.displayTitle(), mod.codeWS.RenamingTermID)
	}
}

func TestCanvasRoleSubdirGroupingAdaptiveGridAndOverflowRender(t *testing.T) {
	mod, h := newTestCodeWSModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()
	projDir := t.TempDir()
	subAPI := filepath.Join(projDir, "api")
	subWeb := filepath.Join(projDir, "web")
	_ = os.MkdirAll(subAPI, 0o755)
	_ = os.MkdirAll(subWeb, 0o755)

	folder := codews.WorkspaceFolder{ID: "wsf-big", Name: "monorepo", Path: projDir}
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod.codeWS.Data.ActiveFolderID = folder.ID
	mod.codeWS.Data.LayoutMode = codews.LayoutCanvas

	// 在同一项目目录下启动 12 个不同角色与子目录终端
	for i := 0; i < 4; i++ {
		mod.launchWorkspaceTerminalCustom(&folder, subAPI, "claude", "", "", "win", false, "")
		mod.launchWorkspaceTerminalCustom(&folder, subWeb, "codex", "", "", "win", false, "")
		mod.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "", "win", false, "")
	}
	if got := len(mod.folderSessionsAll(folder)); got != 12 {
		t.Fatalf("expected 12 folder terminals, got %d", got)
	}

	// 自适应列数校验：<=4 -> 2, 5..9 -> 3, 10+ -> 4
	if c := adaptiveCanvasTileColumns(4); c != 2 {
		t.Fatalf("cols(4) = %d, want 2", c)
	}
	if c := adaptiveCanvasTileColumns(8); c != 3 {
		t.Fatalf("cols(8) = %d, want 3", c)
	}
	if c := adaptiveCanvasTileColumns(12); c != 4 {
		t.Fatalf("cols(12) = %d, want 4", c)
	}

	// 按角色拆堆 -> 至少产生 win:claude, win:codex, win:shell 3 组
	mod.setCanvasZoneStackGroupBy(folder.ID, "role")
	roleGroups := map[string]int{}
	for _, w := range mod.codeWS.Data.Canvas.Windows {
		if w.FolderID == folder.ID && w.Kind == "term" {
			roleGroups[w.StackGroup]++
		}
	}
	if len(roleGroups) != 3 {
		t.Fatalf("expected 3 role stack groups, got %v", roleGroups)
	}

	// 按子目录拆堆 -> dir:api, dir:web, dir:root 3 组
	mod.setCanvasZoneStackGroupBy(folder.ID, "subdir")
	subGroups := map[string]int{}
	for _, w := range mod.codeWS.Data.Canvas.Windows {
		if w.FolderID == folder.ID && w.Kind == "term" {
			subGroups[w.StackGroup]++
		}
	}
	if len(subGroups) != 3 || subGroups["dir:api"] != 4 || subGroups["dir:web"] != 4 || subGroups["dir:root"] != 4 {
		t.Fatalf("unexpected subdir stack groups: %v", subGroups)
	}

	// 验证 Canvas 与 Dock 在 12 个终端下全部 3 种叠放风格均可 0 panic 渲染且无挤压溢出
	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	for _, layout := range []codews.LayoutMode{codews.LayoutCanvas, codews.LayoutDock} {
		mod.codeWS.Data.LayoutMode = layout
		if layout == codews.LayoutDock {
			mod.codeWS.Data.Dock.TopMode = "stack"
			for _, s := range mod.term.Sessions {
				mod.assignDockSessionPlacement(s.ID, "top")
			}
		}
		for _, st := range []codews.StackStyle{codews.StackStyleCascade, codews.StackStyleVertical, codews.StackStyleSpine} {
			mod.codeWS.Data.StackStyle = st
			tt := ui.NewTesterWith(func() {
				c := ui.Current()
				c.SetTheme(theme)
				mod.Render(pal)
				h.Overlays().RenderAll(pal)
			}, 1280, 760, ui.TesterOptions{Dark: true})
			tt.Frame()
		}
	}
}

func TestWorkspaceRestartLazyStartAndElevatedPrivacy(t *testing.T) {
	tmp := t.TempDir()
	projDir := filepath.Join(tmp, "proj")
	_ = os.MkdirAll(projDir, 0o755)

	mod1, h1 := newTestCodeWSModule(t, false)
	defer func() { _ = mod1.Shutdown(context.Background()) }()
	h1.dataDir = tmp
	mod1.term.Profiles = []termkit.Profile{{ID: "plain", Kind: "windows", Program: "pwsh.exe", Name: "PS", IsDefault: true}}
	folder := codews.WorkspaceFolder{ID: "wsf-lazy", Name: "proj", Path: projDir}
	mod1.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod1.codeWS.Data.ActiveFolderID = folder.ID

	s1 := mod1.launchWorkspaceTerminalCustom(&folder, projDir, "claude", "", "ActiveAgent", "win", false, "")
	s2 := mod1.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "BgWorker", "win", false, "")
	s3 := mod1.launchWorkspaceTerminalCustom(&folder, projDir, "shell", "", "AdminTerm", "win", false, "")
	s2.activePane().TailPreview = []string{"worker ready"}
	s3.activePane().Elevated = true
	s3.activePane().TailPreview = []string{"TOP_SECRET_ADMIN_OUTPUT"}
	mod1.codeWS.ActiveTermID = s1.ID

	saved := mod1.captureSavedWorkspaceTerminals()
	if len(saved) != 3 {
		t.Fatalf("expected 3 saved terminals, got %d", len(saved))
	}
	for _, rec := range saved {
		if rec.Title == "AdminTerm" && len(rec.RestoredTail) > 0 {
			t.Fatalf("elevated terminal tail must NEVER be persisted, got %v", rec.RestoredTail)
		}
	}

	// 重启恢复到新模块：前台 1 个立即就绪，后台 2 个进入零进程懒启动待机
	mod2, _ := newTestCodeWSModule(t, false)
	defer func() { _ = mod2.Shutdown(context.Background()) }()
	mod2.term.Profiles = mod1.term.Profiles
	mod2.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod2.codeWS.Data.ActiveFolderID = folder.ID
	mod2.codeWS.Data.SavedTerminals = saved
	mod2.restoreSavedWorkspaceTerminals()

	if len(mod2.term.Sessions) != 3 {
		t.Fatalf("expected 3 restored sessions, got %d", len(mod2.term.Sessions))
	}
	if lazy := mod2.lazyStandbySessionCount(""); lazy != 2 {
		t.Fatalf("expected 2 background lazy standby sessions, got %d", lazy)
	}

	// 选择其中一个待机终端应自动原地拉起
	var lazyTarget *embeddedTermSession
	for _, s := range mod2.term.Sessions {
		if s.isLazyStandby() && !s.activePane().Elevated {
			lazyTarget = s
			break
		}
	}
	if lazyTarget == nil {
		t.Fatal("missing non-elevated lazy session")
	}
	mod2.selectTerminalSession(lazyTarget.ID)
	if lazyTarget.isLazyStandby() {
		t.Fatal("selecting lazy session did not materialize it")
	}
	if lazy := mod2.lazyStandbySessionCount(""); lazy != 1 {
		t.Fatalf("expected 1 remaining lazy session, got %d", lazy)
	}

	// 提权窗格只能由用户单独启动。
	woken := mod2.MaterializeAllLazyWorkspaceTerminals("")
	if woken != 0 || mod2.lazyStandbySessionCount("") != 1 {
		t.Fatalf("MaterializeAllLazyWorkspaceTerminals woken=%d remaining=%d", woken, mod2.lazyStandbySessionCount(""))
	}
}

func TestFolderTemplatesFuzzyFilterSidebarBadgeAndBatchCleanup(t *testing.T) {
	mod, h := newTestCodeWSModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()
	projDir := t.TempDir()
	subAPI := filepath.Join(projDir, "api")
	_ = os.MkdirAll(subAPI, 0o755)
	folder := codews.WorkspaceFolder{ID: "wsf-tpl", Name: "app_root", Path: projDir}
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod.codeWS.Data.ActiveFolderID = folder.ID

	s1 := mod.launchWorkspaceTerminalCustom(&folder, projDir, "claude", "", "Frontend Agent", "win", false, "")
	s2 := mod.launchWorkspaceTerminalCustom(&folder, subAPI, "shell", "", "API Server", "win", false, "")
	s2.activePane().Running = false
	s2.activePane().Exited = true

	// 保存目录多终端编排模板
	tpl, ok := mod.SaveFolderTermTemplate(folder, "Fullstack Dev")
	if !ok || len(tpl.Items) != 2 {
		t.Fatalf("SaveFolderTermTemplate failed: ok=%v items=%d", ok, len(tpl.Items))
	}

	// 模糊检索过滤
	hits := mod.filterSessionsByQuery(mod.folderSessionsAll(folder), "api")
	if len(hits) != 1 || hits[0].ID != s2.ID {
		t.Fatalf("fuzzy filter 'api' expected s2, got %d hits", len(hits))
	}

	// 清理已退出终端仅关闭 s2，保留运行中的 s1
	if closed := mod.CloseExitedWorkspaceTerminals(folder.ID); closed != 1 {
		t.Fatalf("CloseExitedWorkspaceTerminals closed=%d, want 1", closed)
	}
	if len(mod.folderSessionsAll(folder)) != 1 || mod.folderSessionsAll(folder)[0].ID != s1.ID {
		t.Fatalf("expected only running s1 remaining")
	}

	// 一键按目录模板复现 2 个终端
	if launched := mod.LaunchFolderTermTemplate(folder, tpl.ID); launched != 2 {
		t.Fatalf("LaunchFolderTermTemplate launched=%d, want 2", launched)
	}
	if len(mod.folderSessionsAll(folder)) != 3 {
		t.Fatalf("expected 3 total sessions after template launch, got %d", len(mod.folderSessionsAll(folder)))
	}

	// 侧栏目录行展开终端子列表无 panic 渲染校验
	mod.ensureExpandedFolderTermsMap()[folder.ID] = true
	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		mod.RenderSidebar(pal)
		h.Overlays().RenderAll(pal)
	}, 320, 760, ui.TesterOptions{Dark: true})
	tt.Frame()
	if !tt.HasText(i18n.Tf("t_codews_mt_dir_terms_header", i18n.Args{"count": 3})) {
		t.Fatal("expected expanded sidebar folder terminal sublist header to render")
	}

	// 删除模板
	if !mod.DeleteFolderTermTemplate(tpl.ID) || len(mod.FolderTemplatesForPath(folder.Path)) != 0 {
		t.Fatal("DeleteFolderTermTemplate did not remove template")
	}
}

func TestOccludedStackTailPreviewStripsRawVTEscapesAndTUINoise(t *testing.T) {
	sess := &embeddedTermSession{
		ID:           "ts-vt",
		ActivePaneID: "tp-vt",
		Panes: map[string]*embeddedTermPane{
			"tp-vt": {
				ID:    "tp-vt",
				Title: "\x1b[32m[WSL] Claude\x1b[0m\r\n",
				DemoLines: []string{
					"38;2;148;163;184m\x1b[?2026h\x1b]133;A\x07\x1b]7;file://HOST/mnt/d/code\x07go test ./... PASS",
					"\x1b[90m────────────────────\x1b[0m",
					"⠋",
				},
			},
		},
	}
	if got := sess.displayTitle(); got != "[WSL] Claude" {
		t.Fatalf("displayTitle leaked escapes: %q", got)
	}
	lines := terminalTailPreviewLines(sess, 1)
	if len(lines) != 1 || lines[0] != "go test ./... PASS" {
		t.Fatalf("terminalTailPreviewLines returned garbled preview: %#v", lines)
	}
}
