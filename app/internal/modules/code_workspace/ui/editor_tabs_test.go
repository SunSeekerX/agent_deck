package ui

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestComputeTabDisambigHintsAndProjectGrouping(t *testing.T) {
	folders := []codews.WorkspaceFolder{
		{ID: "f-core", Name: "core_pilot", Path: `D:\code\ssx\core_pilot`},
		{ID: "f-llysc", Name: "llysc", Path: `D:\code\ssx\llysc`},
	}
	tabs := []*codeEditorTab{
		{Path: `D:\code\ssx\core_pilot\.gitignore`, Name: ".gitignore", FolderID: "f-core"},
		{Path: `D:\code\ssx\core_pilot\website\Jenkinsfile`, Name: "Jenkinsfile", FolderID: "f-core"},
		{Path: `D:\code\ssx\core_pilot\.editorconfig`, Name: ".editorconfig", FolderID: "f-core"},
		{Path: `D:\code\ssx\llysc\.gitignore`, Name: ".gitignore", FolderID: "f-llysc"},
		{Path: `D:\code\ssx\llysc\server_admin_ui\.gitignore`, Name: ".gitignore", FolderID: "f-llysc"},
		{Path: `D:\code\ssx\llysc\server_admin_ui\Jenkinsfile`, Name: "Jenkinsfile", FolderID: "f-llysc"},
	}

	hints := computeTabDisambigHints(tabs)
	if hints[`D:\code\ssx\core_pilot\.editorconfig`] != "" {
		t.Fatalf("unique filename should not have disambig hint, got %q", hints[`D:\code\ssx\core_pilot\.editorconfig`])
	}
	if hints[`D:\code\ssx\core_pilot\.gitignore`] != "core_pilot" {
		t.Fatalf("core_pilot/.gitignore hint = %q, want core_pilot", hints[`D:\code\ssx\core_pilot\.gitignore`])
	}
	if hints[`D:\code\ssx\llysc\.gitignore`] != "llysc" {
		t.Fatalf("llysc/.gitignore hint = %q, want llysc", hints[`D:\code\ssx\llysc\.gitignore`])
	}
	if hints[`D:\code\ssx\llysc\server_admin_ui\.gitignore`] != "server_admin_ui" {
		t.Fatalf("llysc/server_admin_ui/.gitignore hint = %q, want server_admin_ui", hints[`D:\code\ssx\llysc\server_admin_ui\.gitignore`])
	}
	if hints[`D:\code\ssx\core_pilot\website\Jenkinsfile`] != "website" {
		t.Fatalf("core_pilot/website/Jenkinsfile hint = %q, want website", hints[`D:\code\ssx\core_pilot\website\Jenkinsfile`])
	}
	if hints[`D:\code\ssx\llysc\server_admin_ui\Jenkinsfile`] != "server_admin_ui" {
		t.Fatalf("llysc/server_admin_ui/Jenkinsfile hint = %q, want server_admin_ui", hints[`D:\code\ssx\llysc\server_admin_ui\Jenkinsfile`])
	}

	// 跨盘符同名目录与超过 4 层的深层同构目录必须严格消歧，绝不产生重复标签。
	driveAndDeep := []*codeEditorTab{
		{Path: `C:\repo\.gitignore`, Name: ".gitignore"},
		{Path: `D:\repo\.gitignore`, Name: ".gitignore"},
		{Path: `/alpha/l1/l2/l3/l4/l5/app.go`, Name: "app.go"},
		{Path: `/beta/l1/l2/l3/l4/l5/app.go`, Name: "app.go"},
	}
	dh := computeTabDisambigHints(driveAndDeep)
	if dh[`C:\repo\.gitignore`] == dh[`D:\repo\.gitignore`] || dh[`C:\repo\.gitignore`] != "C:/repo" || dh[`D:\repo\.gitignore`] != "D:/repo" {
		t.Fatalf("drive-letter disambig failed: C=%q D=%q", dh[`C:\repo\.gitignore`], dh[`D:\repo\.gitignore`])
	}
	if dh[`/alpha/l1/l2/l3/l4/l5/app.go`] == dh[`/beta/l1/l2/l3/l4/l5/app.go`] {
		t.Fatalf("deep isomorphic disambig produced identical hints: %q", dh[`/alpha/l1/l2/l3/l4/l5/app.go`])
	}

	groups := groupEditorTabsByProject(tabs, folders)
	if len(groups) != 2 {
		t.Fatalf("expected 2 project groups, got %d", len(groups))
	}
	if groups[0].Title != "core_pilot" || len(groups[0].Tabs) != 3 {
		t.Fatalf("unexpected first group: %+v", groups[0])
	}
	if groups[1].Title != "llysc" || len(groups[1].Tabs) != 3 {
		t.Fatalf("unexpected second group: %+v", groups[1])
	}
	if got := tabGroupRelDir(groups[0].Tabs[0], groups[0]); got != "" {
		t.Fatalf("root file relDir = %q, want empty", got)
	}
	if got := tabGroupRelDir(groups[0].Tabs[1], groups[0]); got != "website" {
		t.Fatalf("website/Jenkinsfile relDir = %q, want website", got)
	}
	if got := tabGroupRelDir(groups[1].Tabs[2], groups[1]); got != "server_admin_ui" {
		t.Fatalf("server_admin_ui/Jenkinsfile relDir = %q, want server_admin_ui", got)
	}
}

func TestEditorVerticalTabRailAndOpenTabsDropdown(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	mod, _ := newTestCodeWSModule(t, true)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "f-core", Name: "core_pilot", Path: `D:\code\ssx\core_pilot`},
		{ID: "f-llysc", Name: "llysc", Path: `D:\code\ssx\llysc`},
	}
	mkTab := func(path, name, rel, fid, content string) *codeEditorTab {
		orig := editor.NewBuffer(content)
		edit := editor.NewBuffer(content)
		return &codeEditorTab{
			Path:        path,
			Name:        name,
			RelPath:     rel,
			FolderID:    fid,
			OrigBuf:     orig,
			EditBuf:     edit,
			State:       &editor.State{Buffer: edit, DiffBase: orig, SoftWrap: true},
			DiskContent: content,
			DiskLoaded:  true,
			Size:        int64(len(content)),
		}
	}
	t1 := mkTab(`D:\code\ssx\core_pilot\.gitignore`, ".gitignore", "core_pilot/.gitignore", "f-core", "node_modules/\n")
	t2 := mkTab(`D:\code\ssx\core_pilot\website\Jenkinsfile`, "Jenkinsfile", "core_pilot/website/Jenkinsfile", "f-core", "pipeline {}\n")
	t3 := mkTab(`D:\code\ssx\llysc\.gitignore`, ".gitignore", "llysc/.gitignore", "f-llysc", "dist/\n")
	t4 := mkTab(`D:\code\ssx\llysc\server_admin_ui\Jenkinsfile`, "Jenkinsfile", "llysc/server_admin_ui/Jenkinsfile", "f-llysc", "pipeline {}\n")
	mod.codeWS.Tabs = []*codeEditorTab{t1, t2, t3, t4}
	mod.codeWS.ActiveTabPath = t1.Path
	mod.codeWS.Data.LayoutMode = codews.LayoutCodeOnly

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.renderCodeWorkspaceEditorPane(pal)
		})
	}, 1100, 680, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()

	// 1. Horizontal mode shows duplicate disambig hints, Open (4) dropdown, and Vertical switch button.
	if !tt.HasText("core_pilot") || !tt.HasText("llysc") || !tt.HasText("website") || !tt.HasText("server_admin_ui") {
		t.Fatal("expected horizontal tab bar to show duplicate-name parent disambiguation hints")
	}
	openLbl := i18n.Tf("t_codews_tabs_open_count", i18n.Args{"count": 4})
	if err := tt.Click(openLbl); err != nil {
		t.Fatalf("Click Open(4) dropdown button failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText("core_pilot (2)") || !tt.HasText("llysc (2)") {
		t.Fatal("expected Open(4) dropdown menu to group tabs by project folder")
	}
	if !tt.HasText(i18n.T("t_codews_tabs_quick_close")) || !tt.HasText(i18n.T("t_codews_tabs_switch_vertical")) {
		t.Fatal("expected Open(4) dropdown menu to include quick close and vertical switch actions")
	}
	// Click "Switch to Left Vertical Tabs" right from the dropdown menu.
	if err := tt.Click(i18n.T("t_codews_tabs_switch_vertical")); err != nil {
		t.Fatalf("Click switch to vertical from dropdown failed: %v", err)
	}
	tt.Frame()

	if mod.effectiveEditorTabMode() != codews.EditorTabVertical {
		t.Fatalf("expected EditorTabVertical mode after menu toggle, got %q", mod.effectiveEditorTabMode())
	}
	if !tt.HasText(i18n.T("t_codews_tabs_horizontal_btn")) {
		t.Fatal("expected vertical tab rail header to show horizontal switch button")
	}
	if !tt.HasText("core_pilot") || !tt.HasText("llysc") || !tt.HasText("website") || !tt.HasText("server_admin_ui") {
		t.Fatal("expected vertical tab rail to render project group headers and relative subdirs")
	}

	// Switch active tab in vertical rail and ensure editor tracks it.
	if err := tt.Click("server_admin_ui"); err != nil {
		t.Fatalf("click project file in vertical rail: %v", err)
	}
	tt.Frame()
	if mod.activeCodeTab() != t4 || !t4.EditorHandle.Valid() {
		t.Fatal("expected the clicked file to become active and mount its editor")
	}

	// Switch back to Horizontal via vertical rail header button.
	if err := tt.Click(i18n.T("t_codews_tabs_horizontal_btn")); err != nil {
		t.Fatalf("Click horizontal switch button failed: %v", err)
	}
	tt.Frame()
	if mod.effectiveEditorTabMode() != codews.EditorTabHorizontal {
		t.Fatalf("expected EditorTabHorizontal mode after toggle back, got %q", mod.effectiveEditorTabMode())
	}

	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked signal reads in editor tabs: %v", untracked)
	}
}

func TestVerticalTabRailUpdatesOnFolderRenameAndVirtualizes500Tabs(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	mod, _ := newTestCodeWSModule(t, true)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "f-alpha", Name: "alpha_old", Path: `D:\code\alpha`},
		{ID: "f-beta", Name: "beta_proj", Path: `D:\code\beta`},
	}
	tabs := make([]*codeEditorTab, 0, 500)
	for i := 0; i < 500; i++ {
		fid := "f-alpha"
		dir := `D:\code\alpha`
		if i%2 == 1 {
			fid = "f-beta"
			dir = `D:\code\beta`
		}
		name := fmt.Sprintf("file_%03d.go", i)
		p := fmt.Sprintf(`%s\%s`, dir, name)
		orig := editor.NewBuffer("package p\n")
		edit := editor.NewBuffer("package p\n")
		tabs = append(tabs, &codeEditorTab{
			Path:        p,
			Name:        name,
			RelPath:     name,
			FolderID:    fid,
			OrigBuf:     orig,
			EditBuf:     edit,
			State:       &editor.State{Buffer: edit, DiffBase: orig, SoftWrap: true},
			DiskContent: "package p\n",
			DiskLoaded:  true,
		})
	}
	mod.codeWS.Tabs = tabs
	mod.codeWS.ActiveTabPath = tabs[0].Path
	mod.codeWS.Data.EditorTabMode = codews.EditorTabVertical

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		ui.Current().SetTheme(theme)
		ui.Box().Style(s.Width(240), s.Height(560)).Children(func() {
			mod.renderEditorVerticalTabRail(pal)
		})
	}, 240, 560, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()

	// 1. 虚拟化核验：500 个打开文件仅挂载视口可见行 + overscan，绝不一次性创建数千节点。
	initialMade := tt.Stats().Made
	if initialMade > 600 {
		t.Fatalf("expected virtualized vertical tab rail for 500 tabs (<600 nodes made), got %d", initialMade)
	}
	if !tt.HasText("alpha_old") {
		t.Fatal("expected initial project group name alpha_old visible in vertical rail")
	}

	// 2. 切换可见激活标签：0 节点重建（deltaMade == 0）。
	beforeSwitchMade := tt.Stats().Made
	mod.codeWS.ActiveTabPath = tabs[2].Path
	mod.bumpEditorTabChange()
	tt.Frame()
	if delta := tt.Stats().Made - beforeSwitchMade; delta != 0 {
		t.Fatalf("expected 0 nodes recreated when switching active tab in 500-tab vertical rail, got deltaMade=%d", delta)
	}

	// 3. 通过真实项目重命名确认入口修改名称，垂直标签分组标题必须立即同步更新。
	mod.OpenRenameWorkspaceFolderModal("f-alpha")
	mod.codeWS.RenameModal.Alias = "alpha_renamed"
	mod.CommitRenameWorkspaceFolderModal()
	tt.Frame()
	if !tt.HasText("alpha_renamed") {
		t.Fatalf("expected renamed folder group header alpha_renamed in vertical rail, texts=%v", tt.Texts())
	}
	if tt.HasText("alpha_old") {
		t.Fatal("old project group header alpha_old must not remain after rename")
	}
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked signal reads in virtualized vertical tab rail: %v", untracked)
	}
}

func TestWorkspaceTearOutWindowFollowsGlobalFontSizeChange(t *testing.T) {
	mod, h := newTestCodeWSModule(t, true)
	h.cfg.FontSize = 14
	sess := &embeddedTermSession{ID: "ws-to-font", CustomTitle: "Demo"}
	entry := &wsTearOutEntry{Session: sess}

	var curCtx *ui.Context
	tt := ui.NewTesterWith(func() {
		curCtx = ui.Current()
		mod.renderWorkspaceTearOutWindow(entry)
	}, 800, 500, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()

	if got := curCtx.Theme().FontSize; math.Abs(float64(got-12)) > 0.05 {
		t.Fatalf("initial workspace tearout Theme.FontSize = %.2f, want 12.00", got)
	}

	h.cfg.FontSize = 20
	uikit.BumpUI()
	tt.Frame()
	wantFS := float32(12) * (float32(20) / float32(14))
	if got := curCtx.Theme().FontSize; math.Abs(float64(got-wantFS)) > 0.05 {
		t.Fatalf("after global FontSize 14->20, workspace tearout Theme.FontSize = %.2f, want %.2f", got, wantFS)
	}
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked signal reads in workspace tearout window: %v", untracked)
	}
}

func TestVerticalTabRailDistinguishesWSLCasedFileNames(t *testing.T) {
	pLower := `\\wsl.localhost\Ubuntu\home\dev\proj\foo.go`
	pUpper := `\\wsl.localhost\Ubuntu\home\dev\proj\Foo.go`
	if canonicalTabPathKey(pLower) == canonicalTabPathKey(pUpper) {
		t.Fatalf("WSL cased paths collided: %q vs %q", canonicalTabPathKey(pLower), canonicalTabPathKey(pUpper))
	}

	mod, _ := newTestCodeWSModule(t, true)
	mod.codeWS.Data.EditorTabMode = codews.EditorTabVertical
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "f-wsl", Name: "wsl_proj", Path: `\\wsl.localhost\Ubuntu\home\dev\proj`},
	}
	mod.codeWS.Tabs = []*codeEditorTab{
		{Path: pLower, Name: "foo.go", FolderID: "f-wsl"},
		{Path: pUpper, Name: "Foo.go", FolderID: "f-wsl"},
	}
	mod.codeWS.ActiveTabPath = pLower

	p := uikit.PaletteFor(true)
	tt := ui.NewTesterWith(func() {
		mod.renderEditorVerticalTabRail(p)
	}, 260, 320, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()
	shotLower := append([]byte(nil), tt.Image().Pix...)

	// 切换激活标签到大小写不同的 Foo.go：截图必须发生变化（两行不能同时处于激活态）
	mod.codeWS.ActiveTabPath = pUpper
	mod.bumpEditorTabChange()
	tt.Frame()
	shotUpper := append([]byte(nil), tt.Image().Pix...)

	if bytes.Equal(shotLower, shotUpper) {
		t.Fatal("vertical tab rail rendering did not change when switching between WSL foo.go and Foo.go")
	}
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked signal reads in WSL cased vertical tab rail: %v", untracked)
	}
}

func TestGroupEditorTabsByProjectMixedWSLAliasesPicksDeepestChild(t *testing.T) {
	// 场景：外部文件通过 \\wsl.localhost 打开（FolderID 为空），
	// 工作区同时挂载 \\wsl.localhost 父项目与 \\wsl$ 子项目（前缀更短但路径更深）。
	parent := codews.WorkspaceFolder{
		ID:   "f-parent",
		Name: "parent_mono",
		Path: `\\wsl.localhost\Ubuntu\home\dev\monorepo`,
	}
	child := codews.WorkspaceFolder{
		ID:   "f-child",
		Name: "child_sub",
		Path: `\\wsl$\Ubuntu\home\dev\monorepo\sub`,
	}
	tab := &codeEditorTab{
		Path: `\\wsl.localhost\Ubuntu\home\dev\monorepo\sub\pkg\main.go`,
		Name: "main.go",
	}

	groups := groupEditorTabsByProject([]*codeEditorTab{tab}, []codews.WorkspaceFolder{parent, child})
	if len(groups) != 1 || groups[0].Title != "child_sub" {
		t.Fatalf("expected tab under deepest child_sub despite shorter \\\\wsl$ alias, got %+v", groups)
	}
	if gotRel := tabGroupRelDir(tab, groups[0]); gotRel != "pkg" {
		t.Fatalf("expected relative dir 'pkg' across mixed WSL aliases, got %q", gotRel)
	}

	// 反向别名顺序（父项目 \\wsl$，子项目 \\wsl.localhost，文件 \\wsl$）同样须命中子项目
	parentRev := codews.WorkspaceFolder{
		ID:   "f-parent-rev",
		Name: "parent_mono",
		Path: `\\wsl$\Ubuntu\home\dev\monorepo`,
	}
	childRev := codews.WorkspaceFolder{
		ID:   "f-child-rev",
		Name: "child_sub",
		Path: `\\wsl.localhost\Ubuntu\home\dev\monorepo\sub`,
	}
	tabRev := &codeEditorTab{
		Path: `\\wsl$\Ubuntu\home\dev\monorepo\sub\pkg\main.go`,
		Name: "main.go",
	}
	groupsRev := groupEditorTabsByProject([]*codeEditorTab{tabRev}, []codews.WorkspaceFolder{parentRev, childRev})
	if len(groupsRev) != 1 || groupsRev[0].Title != "child_sub" {
		t.Fatalf("expected tab under deepest child_sub in reverse alias order, got %+v", groupsRev)
	}
	if gotRel := tabGroupRelDir(tabRev, groupsRev[0]); gotRel != "pkg" {
		t.Fatalf("expected relative dir 'pkg' in reverse alias order, got %q", gotRel)
	}
}

func TestRelativeDirWithinRootPathForms(t *testing.T) {
	cases := []struct {
		name, dir, root, want string
		ok                    bool
	}{
		{"drive_case", `D:\project\pkg`, `d:\PROJECT`, "pkg", true},
		{"same_directory", `D:\project`, `d:\PROJECT`, "", true},
		{"drive_root", `D:\pkg`, `D:\`, "pkg", true},
		{"other_drive", `C:\project\pkg`, `D:\project`, "", false},
		{"sibling", `D:\project2`, `D:\project`, "", false},
		{"parent", `D:\`, `D:\project`, "", false},
		{"dot_prefix", `D:\project\..cache`, `D:\project`, "..cache", true},
		{"leading_space", `D:\project\ docs`, `D:\project`, " docs", true},
		{"unc", `\\server\share\project\pkg`, `\\SERVER\SHARE\project`, "pkg", true},
		{"unc_mixed_slashes", `//server/share/project/pkg`, `\\SERVER\SHARE\project`, "pkg", true},
		{"unc_mixed_slashes_reverse", `\\server\share\project\pkg`, `//SERVER/SHARE/project`, "pkg", true},
		{"unc_root", `//server/share/pkg`, `\\server\share`, "pkg", true},
		{"unc_same", `//server/share/project`, `\\server\share\project`, "", true},
		{"unc_other_share", `//server/other/pkg`, `\\server\share`, "", false},
		{"unix", "/home/ssx/pkg", "/home/ssx", "pkg", true},
		{"unix_root", "/home/ssx/pkg", "/", "home/ssx/pkg", true},
		{"unix_case", "/home/SSX/pkg", "/home/ssx", "", false},
		{"unix_trailing_space", "/repo/dir ", "/repo", "dir ", true},
		{"unix_leading_space", "/repo/ dir", "/repo", " dir", true},
		{"unix_space_in_root", "/repo /pkg", "/repo ", "pkg", true},
		{"wsl_alias", `\\wsl$\Ubuntu\home\ssx\pkg`, `\\wsl.localhost\ubuntu\home\ssx`, "pkg", true},
		{"wsl_root", `//wsl.localhost/Ubuntu/home/ssx/pkg`, `\\wsl$\Ubuntu`, "home/ssx/pkg", true},
		{"wsl_other_distro", `\\wsl$\Debian\home\ssx\pkg`, `\\wsl.localhost\Ubuntu\home\ssx`, "", false},
		{"wsl_case", `\\wsl$\Ubuntu\home\SSX\pkg`, `\\wsl.localhost\Ubuntu\home\ssx`, "", false},
		{"wsl_trailing_space", `\\wsl$\Ubuntu\repo\dir `, `\\wsl.localhost\Ubuntu\repo`, "dir ", true},
		{"wsl_space_in_root", `\\wsl$\Ubuntu\repo \pkg`, `\\wsl.localhost\Ubuntu\repo `, "pkg", true},
		{"mixed_unix_windows", "/repo/pkg", `D:\repo`, "", false},
		{"mixed_wsl_unix", `\\wsl$\Ubuntu\repo`, "/repo", "", false},
		{"empty_dir", "", `D:\repo`, "", false},
		{"empty_root", `D:\repo`, "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := relativeDirWithinRoot(tc.dir, tc.root)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("relativeDirWithinRoot(%q, %q) = (%q, %v), want (%q, %v)", tc.dir, tc.root, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestTabGroupNetworkRelativeDirectoryAfterAddingRoot(t *testing.T) {
	mod, _ := newTestCodeWSModule(t, true)
	for len(mod.codeWS.Data.Folders) != 0 {
		mod.RemoveWorkspaceFolder(mod.codeWS.Data.Folders[0].ID)
	}
	mod.closeAllCodeTabsForce()
	mod.openWorkspaceFile(`\\test_server\share\project\pkg\config.json`)
	if len(mod.codeWS.Tabs) != 1 || mod.codeWS.Tabs[0].FolderID != "" {
		t.Fatal("expected an external file without a workspace folder")
	}
	if n := mod.AddWorkspaceFoldersBatch([]string{`\\test_server\share\project`}); n != 1 {
		t.Fatalf("expected one project root, got %d", n)
	}
	groups := groupEditorTabsByProject(mod.codeWS.Tabs, mod.codeWS.Data.Folders)
	if len(groups) != 1 || !equalPath(groups[0].RootPath, `\\test_server\share\project`) {
		t.Fatalf("network file did not match its project: %+v", groups)
	}
	if got := tabGroupRelDir(mod.codeWS.Tabs[0], groups[0]); got != "pkg" {
		t.Fatalf("network project relative directory = %q, want pkg", got)
	}
}

func TestTabGroupRelativeDirectoriesPreserveLeadingSpaces(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{" docs", "docs"} {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mod, _ := newTestCodeWSModule(t, true)
	for len(mod.codeWS.Data.Folders) != 0 {
		mod.RemoveWorkspaceFolder(mod.codeWS.Data.Folders[0].ID)
	}
	mod.closeAllCodeTabsForce()
	if n := mod.AddWorkspaceFoldersBatch([]string{root}); n != 1 {
		t.Fatalf("expected one project root, got %d", n)
	}
	mod.openWorkspaceFile(filepath.Join(root, " docs", "config.json"))
	mod.openWorkspaceFile(filepath.Join(root, "docs", "config.json"))
	groups := groupEditorTabsByProject(mod.codeWS.Tabs, mod.codeWS.Data.Folders)
	if len(groups) != 1 || len(groups[0].Tabs) != 2 {
		t.Fatalf("expected two files in one project: %+v", groups)
	}
	leading, plain := tabGroupRelDir(groups[0].Tabs[0], groups[0]), tabGroupRelDir(groups[0].Tabs[1], groups[0])
	if leading != " docs" || plain != "docs" {
		t.Fatalf("distinct directory names were altered: leading=%q plain=%q", leading, plain)
	}
}
