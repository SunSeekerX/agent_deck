package main

import (
	"testing"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/kit/i18n"
	agentsui "agent_deck/internal/modules/agents/ui"
	assistantui "agent_deck/internal/modules/assistant/ui"
	codewsui "agent_deck/internal/modules/code_workspace/ui"
	"agent_deck/internal/shell"
	"github.com/egoist/mygo/ui"
)

func TestWorkspaceViewSwitcher(t *testing.T) {
	for _, lang := range i18n.SupportedTags() {
		t.Run(lang, func(t *testing.T) {
			prev := i18n.Active()
			defer i18n.SetActive(prev)
			m := codewsui.New()
			a := shell.New(shell.Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: lang}, agentsui.New(), m, assistantui.New())
			defer a.Shutdown()
			a.SetSidebarMode("workspace")
			a.Navigate(host.ModuleCodeWorkspace, host.WorkspaceRoutePayload{Layout: "dock"})
			tt := ui.NewTester(a.View, 1080, 680)
			defer tt.Close()
			tt.Frame()
			tt.Advance(300 * time.Millisecond)
			labels := []string{i18n.T("t_codews_mode_console"), i18n.T("t_codews_mode_workbench"), i18n.T("t_assistant_chat")}
			check := func(want int) {
				t.Helper()
				isChat := a.ActiveModule() == host.ModuleAssistant && a.Config().SidebarMode == "console"
				isWS := a.Config().SidebarMode == "workspace"
				isConsole := a.Config().SidebarMode == "console" && a.ActiveModule() != host.ModuleAssistant
				if (want == 0 && !isConsole) || (want == 1 && !isWS) || (want == 2 && !isChat) {
					t.Fatalf("view %d: mode=%s active=%s", want, a.Config().SidebarMode, a.ActiveModule())
				}
				for i, label := range labels {
					v, ok := tt.AccessByRole(ui.RoleRadio, label)
					if !ok || v.Offscreen || v.Bounds.W < 20 || v.Checked != (i == want) || v.Bounds.Y > 46 {
						t.Fatalf("view %d, segment %q: found=%v checked=%v bounds=%v", want, label, ok, v.Checked, v.Bounds)
					}
				}
				if r, ok := tt.Find(i18n.T("t_nav_action_settings")); !ok || r.X < 0 || r.X+r.W > 1081 {
					t.Fatalf("settings clipped in view %d: %+v", want, r)
				}
			}
			check(1)
			for _, view := range []int{2, 0, 2, 1, 0, 1} {
				r, _ := tt.AccessByRole(ui.RoleRadio, labels[view])
				tt.ClickAt(r.Bounds.Center())
				tt.Advance(300 * time.Millisecond)
				check(view)
			}
			a.Navigate(host.ModuleCodeWorkspace, host.WorkspaceRoutePayload{Layout: "term_only"})
			tt.Frame()
			if !m.IsTerminalOnlyLayout() {
				t.Fatal("workbench term_only layout did not activate")
			}
			check(1)
			tt.Key(ui.Alt, ui.Key6)
			tt.Frame()
			check(1)
			m.SetSidebarWidth(440)
			tt.SetTitleBar(ui.TitleBar{Right: 138, Height: 32})
			a.ToggleSidebar()
			tt.Frame()
			a.ToggleSidebar()
			tt.Frame()
			tt.Advance(300 * time.Millisecond)
			for _, label := range labels {
				v, ok := tt.AccessByRole(ui.RoleRadio, label)
				if !ok || v.Bounds.W < 20 || v.Bounds.X < 0 || v.Bounds.X+v.Bounds.W > 942 {
					t.Fatalf("segment %q overlaps window controls: %v", label, v.Bounds)
				}
			}
			if !a.IsRTL() {
				more, ok := tt.Find(i18n.T("t_codews_toolbar_more"))
				if !ok || more.Y > 46 || more.X+more.W > 942 {
					t.Fatalf("compact top bar overflow: %v", more)
				}
				tt.ClickAt(more.Center())
				tt.Frame()
				if !tt.HasExactText(i18n.T("t_shell_awake_title")) || !tt.HasExactText(i18n.T("t_nav_action_settings")) {
					t.Fatal("narrow top bar lost actions")
				}
			}
			if len(tt.Untracked()) != 0 {
				t.Fatalf("untracked view switch: %v", tt.Untracked())
			}
		})
	}
}
