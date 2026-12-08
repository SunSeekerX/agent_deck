package ui

import (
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
	mod.codeWS.ActiveTabPath = t4.Path
	mod.bumpEditorTabChange()
	tt.Frame()
	if !tt.HasText("llysc/server_admin_ui/Jenkinsfile") {
		t.Fatal("expected active file toolbar to reflect tab selected in vertical rail")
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
