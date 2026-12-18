package ui

import (
	"slices"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func agentsTestMenuItems(tt *ui.Tester) []string {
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

func agentsTestChooseMenuItem(tt *ui.Tester, label string) error {
	if len(tt.Menu()) > 0 {
		return tt.ChooseMenuItem(label)
	}
	return tt.Click(label)
}

func agentsTestCloseMenu(tt *ui.Tester) {
	if len(tt.Menu()) > 0 {
		tt.CloseMenu()
		return
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
}

func TestAgentsViewModeSwitcherAndProfileMenu(t *testing.T) {
	h := newStubAgentsHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())
	m.LoadDemoData()

	if m.cfg().NormalizedViewMode() != appcfg.ViewGrid {
		t.Fatalf("expected default view mode grid, got %q", m.cfg().NormalizedViewMode())
	}

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1400, 900)
	tt.Frame()

	// 找到第一个具有方案的 Agent
	var targetIdx = -1
	for i, ag := range m.agents {
		if ag.Installed && len(m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)) >= 2 && ag.ActiveProfile != "" {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		t.Fatalf("expected demo agent with >=2 config profiles and active profile")
	}
	ag := m.agents[targetIdx]
	profs := m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)

	// 1. 卡片模式下点击「方案操作」下拉菜单，校验全部方案与本地模型模板克隆入口存在
	cardMenuAria := ag.Spec.Name + " · " + i18n.T("t_agents_table_col_profile") + ": " + i18n.T("t_profiles_menu_btn")
	if err := tt.Click(cardMenuAria); err != nil {
		t.Fatalf("click card profile menu button %q failed: %v", cardMenuAria, err)
	}
	tt.Frame()
	cardMenuItems := agentsTestMenuItems(tt)
	if !slices.Contains(cardMenuItems, i18n.T("t_profiles_menu_clone_local")) {
		t.Fatalf("card profile menu missing local template clone item: %v", cardMenuItems)
	}
	if !slices.Contains(cardMenuItems, i18n.T("t_profiles_menu_manage_items")) {
		t.Fatalf("card profile menu missing manage submenu item: %v", cardMenuItems)
	}
	if !slices.Contains(cardMenuItems, i18n.T("t_profiles_action_add_upstream")) {
		t.Fatalf("card profile menu missing add upstream item: %v", cardMenuItems)
	}
	agentsTestCloseMenu(tt)

	// 2. 点击工具栏「表格」切换至表格视图，校验配置持久化与表头渲染
	if err := tt.Click(i18n.T("t_agents_view_mode_table")); err != nil {
		t.Fatalf("click table view toggle failed: %v", err)
	}
	tt.Frame()
	if m.cfg().NormalizedViewMode() != appcfg.ViewList {
		t.Fatalf("expected view mode list after clicking table toggle, got %q", m.cfg().NormalizedViewMode())
	}

	// 点击表格行内方案选择菜单并切换至另一个方案
	otherProf := profs[0]
	for _, pr := range profs {
		if pr.ID != ag.ActiveProfileID {
			otherProf = pr
			break
		}
	}

	activeBtnLabel := ag.Spec.Name + " · " + i18n.T("t_agents_table_col_profile") + ": " + uikit.TruncateText(ag.ActiveProfile, 18)
	if err := tt.Click(activeBtnLabel); err != nil {
		t.Fatalf("click table profile menu button %q failed: %v", activeBtnLabel, err)
	}
	tt.Frame()
	tableMenuItems := agentsTestMenuItems(tt)
	otherLabel := profileMenuItemLabel(otherProf, m.privacyMask())
	if !slices.Contains(tableMenuItems, otherLabel) {
		t.Fatalf("table profile menu missing target profile %q; got %v", otherLabel, tableMenuItems)
	}
	if err := agentsTestChooseMenuItem(tt, otherLabel); err != nil {
		t.Fatalf("choose profile %q from table menu failed: %v", otherLabel, err)
	}
	tt.Frame()
	if m.agents[targetIdx].ActiveProfileID != otherProf.ID {
		t.Fatalf("expected active profile switched to %q, got %q", otherProf.ID, m.agents[targetIdx].ActiveProfileID)
	}

	// 3. 再次打开该行方案菜单并点击「从本地模型模板克隆...」，验证直达本地模板库且预选当前 Agent
	newActiveLabel := ag.Spec.Name + " · " + i18n.T("t_agents_table_col_profile") + ": " + uikit.TruncateText(otherProf.Name, 18)
	if err := tt.Click(newActiveLabel); err != nil {
		t.Fatalf("reopen table profile menu %q failed: %v", newActiveLabel, err)
	}
	tt.Frame()
	if err := agentsTestChooseMenuItem(tt, i18n.T("t_profiles_menu_clone_local")); err != nil {
		t.Fatalf("click clone from local templates failed: %v", err)
	}
	tt.Frame()
	if !m.localTplModal.Open || !strings.EqualFold(m.localTplModal.AgentKey, ag.Key) {
		t.Fatalf("expected local templates modal open for %q, got open=%v key=%q", ag.Key, m.localTplModal.Open, m.localTplModal.AgentKey)
	}
	m.localTplModal.Open = false
	m.bumpModal()
	tt.Frame()

	// 4. 点击工具栏「卡片」切回卡片视图，并验证命令面板切换视图命令
	if err := tt.Click(i18n.T("t_agents_topbar_view_grid_short")); err != nil {
		t.Fatalf("click cards view toggle failed: %v", err)
	}
	tt.Frame()
	if m.cfg().NormalizedViewMode() != appcfg.ViewGrid {
		t.Fatalf("expected view mode grid after clicking cards toggle, got %q", m.cfg().NormalizedViewMode())
	}

	var toggleCmdFound bool
	for _, cmd := range m.Commands() {
		if cmd.ID == "agents.toggle_view_mode" {
			toggleCmdFound = true
			cmd.Execute()
			break
		}
	}
	if !toggleCmdFound {
		t.Fatalf("expected agents.toggle_view_mode command registered")
	}
	if m.cfg().NormalizedViewMode() != appcfg.ViewList {
		t.Fatalf("expected toggle command to switch grid -> list, got %q", m.cfg().NormalizedViewMode())
	}
}

func TestAgentsTableNoClippingAtMinWindowWidths(t *testing.T) {
	// Issue 10: 验证最小窗口宽度下（模块单独占 1080px 及 1080px 窗口带 224px 侧栏 = 856px），表格操作列零裁切且更多菜单可用
	for _, tc := range []struct {
		name             string
		canvasW          int
		sidebarCollapsed bool
	}{
		{name: "module_1080_sidebar_collapsed", canvasW: 1080, sidebarCollapsed: true},
		{name: "module_1080_sidebar_open", canvasW: 1080, sidebarCollapsed: false},
		{name: "module_856_with_sidebar_budget", canvasW: 856, sidebarCollapsed: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newStubAgentsHost(true)
			h.UpdateConfig(func(cfg *appcfg.Config) {
				cfg.ViewMode = string(appcfg.ViewList)
				cfg.SidebarCollapsed = tc.sidebarCollapsed
			})
			m := New()
			if err := m.Init(h); err != nil {
				t.Fatalf("Init failed: %v", err)
			}
			m.RegisterOverlays(h.Overlays())
			m.LoadDemoData()

			p := uikit.PaletteFor(false)
			tt := ui.NewTester(func() {
				c := ui.Current()
				c.SetMenuPresentation(ui.PopoverMenus)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					m.Render(p)
				})
				h.Overlays().RenderAll(p)
			}, float32(tc.canvasW), 680)
			tt.Frame()

			// 严格校验未贴近右边界裁切：最右「更多」按钮应完整保留 >= 44px 宽度且右侧距视口仍有内边距余量
			maxRight := float32(tc.canvasW) - 18
			moreSuffix := " · " + i18n.T("t_agents_table_col_actions") + ": " + i18n.T("t_agents_table_more_actions")
			checkedMore := 0
			firstMoreName := ""
			for _, a := range tt.AccessAll() {
				if a.Offscreen || a.Name == "" || a.Bounds.W <= 0 || a.Bounds.H <= 0 {
					continue
				}
				if strings.HasSuffix(a.Name, moreSuffix) {
					if a.Bounds.W < 44 || a.Bounds.X+a.Bounds.W > maxRight {
						t.Fatalf("case %s: more button %q clipped or truncated (bounds=%+v, maxRight=%.1f)", tc.name, a.Name, a.Bounds, maxRight)
					}
					checkedMore++
					if firstMoreName == "" {
						firstMoreName = a.Name
					}
				}
			}
			if checkedMore == 0 {
				t.Fatalf("case %s: expected at least one visible table more-actions button", tc.name)
			}

			// 验证点击表格行「更多」操作菜单可正常弹出二级操作（如源码/目录）
			if err := tt.Click(firstMoreName); err != nil {
				t.Fatalf("case %s: click table more-actions button %q failed: %v", tc.name, firstMoreName, err)
			}
			tt.Frame()
			items := agentsTestMenuItems(tt)
			if len(items) == 0 {
				t.Fatalf("case %s: table more-actions menu did not open", tc.name)
			}
			agentsTestCloseMenu(tt)
		})
	}
}
