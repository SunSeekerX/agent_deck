package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/cmd_guide"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const paletteHotCommandsCap = 24

// Module 是「命令与教程」全功能垂直业务积木，提供主视图、右侧伴随命令速查抽屉、
// 个人命令模板库与占位符参数填充弹窗，并向外提供 host.CommandGuidePort 服务端口。
type Module struct {
	host                      host.HostContext
	state                     cmdGuideUIState
	unsubDrawer               func()
	unsubAgents               func()
	unsubRemote               func()
	discoverProjectSnippetsFn func(string) []termkit.ProjectSnippet
	viewRefs                  atomic.Int32

	tabRev    uikit.Rev
	bodyRev   uikit.Rev
	drawerRev uikit.Rev
	modalRev  uikit.Rev
}

var (
	_ host.Feature          = (*Module)(nil)
	_ host.OverlayProvider  = (*Module)(nil)
	_ host.LifecycleHook    = (*Module)(nil)
	_ host.RouteReceiver    = (*Module)(nil)
	_ host.CommandProvider  = (*Module)(nil)
	_ host.ShortcutProvider = (*Module)(nil)
	_ host.DemoLoader       = (*Module)(nil)
	_ host.CommandGuidePort = (*Module)(nil)
)

// New 创建独立的命令与教程 UI 积木实例。
func New() *Module {
	return &Module{}
}

// ID 返回模块唯一标识。
func (m *Module) ID() host.ModuleID {
	return host.ModuleCommands
}

// Meta 返回导航轨展示元数据、快捷键提示与官方命令总数徽标。
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleCommands,
		Group:        host.GroupAgents,
		LabelKey:     "t_nav_module_commands",
		DescKey:      "t_nav_module_commands_desc",
		Icon:         uikit.IconBook,
		ShortcutHint: "Ctrl+Shift+G",
		Badge: func() string {
			return fmt.Sprintf("%d", cmdguide.TotalCommandCount())
		},
	}
}

// Init 绑定宿主上下文，注册 CommandGuidePort 并订阅伴随命令抽屉唤起事件。
func (m *Module) Init(h host.HostContext) error {
	if m.unsubDrawer != nil {
		m.unsubDrawer()
		m.unsubDrawer = nil
	}
	if m.unsubAgents != nil {
		m.unsubAgents()
		m.unsubAgents = nil
	}
	if m.unsubRemote != nil {
		m.unsubRemote()
		m.unsubRemote = nil
	}
	m.host = h
	m.state.agentsEventRev++
	m.state.installedAgentsMemo.Invalidate()
	if h != nil {
		host.ProvideService[host.CommandGuidePort](h, m)
		if bus := h.Events(); bus != nil {
			m.unsubDrawer = uistore.Subscribe(bus, func(ev host.OpenCommandGuideDrawerEvent) {
				m.OpenDrawer(ev.AgentID)
				if ev.Tab >= 0 && ev.Tab <= 2 {
					m.state.DrawerTab = ev.Tab
				}
				m.drawerRev.Bump()
			})
			m.unsubAgents = uistore.Subscribe(bus, func(_ host.AgentsRefreshedEvent) {
				m.state.agentsEventRev++
				m.state.installedAgentsMemo.Invalidate()
				m.bodyRev.Bump()
				m.drawerRev.Bump()
			})
			m.unsubRemote = uistore.Subscribe(bus, func(_ host.RemoteHostSyncEvent) {
				m.state.agentsEventRev++
				m.state.installedAgentsMemo.Invalidate()
				m.bodyRev.Bump()
				m.drawerRev.Bump()
			})
		}
	}
	m.initState()
	return nil
}

// RegisterOverlays 向宿主统一浮层栈注册右侧伴随速查抽屉、新建/编辑模板弹窗与占位符参数填充弹窗。
func (m *Module) RegisterOverlays(stack *uistore.OverlayStack[uikit.Palette]) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:    "cmdguide-drawer",
		Kind:  uistore.OverlayDrawer,
		Order: 26,
		IsOpen: func() bool { return m.state.DrawerOpen },
		OnEscape: func() bool {
			if !m.state.DrawerOpen {
				return false
			}
			m.state.DrawerOpen = false
			m.drawerRev.Bump()
			return true
		},
		Render: m.renderCommandGuideDrawer,
	})
	stack.Register(host.OverlaySpec{
		ID:    "cmdguide-snippet-modal",
		Kind:  uistore.OverlayModal,
		Order: 36,
		IsOpen: func() bool { return m.state.SnippetModalOpen },
		OnEscape: func() bool {
			if !m.state.SnippetModalOpen {
				return false
			}
			m.closeSnippetModal()
			return true
		},
		Render: m.renderSnippetEditModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "cmdguide-fill-modal",
		Kind:  uistore.OverlayModal,
		Order: 37,
		IsOpen: func() bool { return m.state.FillModalOpen },
		OnEscape: func() bool {
			if !m.state.FillModalOpen {
				return false
			}
			m.state.FillModalOpen = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderPlaceholderFillModal,
	})
}

// Render 渲染「命令与教程」全功能工作台主视图。
func (m *Module) Render(p uikit.Palette) {
	m.renderCommandsModule(p)
}

// OnEnter 在切入模块时确保状态与个人常用模板已完成初始化。
func (m *Module) OnEnter() {
	m.initState()
	m.state.agentsEventRev++
	m.state.installedAgentsMemo.Invalidate()
}

// OnLeave 在切出模块时保留当前筛选与已选手册上下文。
func (m *Module) OnLeave() {}

// HandleShortcut 注册全局「命令与教程」快捷键（Ctrl+Shift+G），切回控制台并直达命令速查模块。
func (m *Module) HandleShortcut() bool {
	c := ui.Current()
	if c == nil || m.host == nil {
		return false
	}
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyG, uikit.Action(func() {
		m.host.SetSidebarMode("console")
		m.host.Navigate(host.ModuleCommands, nil)
	}))
	return false
}

// BeforeQuit 报告尚未成功落盘的个人模板编辑阻塞项，避免保存失败后静默丢失修改。
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	ws := &m.state
	if !ws.SnippetsDirty || len(ws.PendingFailedSnippets) == 0 {
		return nil
	}
	reasonErr := firstNonEmpty(ws.SnippetsErr, ws.SnippetModalErr)
	exportItems, exportErr := m.currentPendingSnippets()
	return &host.QuitBlocker{
		ModuleID:   host.ModuleCommands,
		HasUnsaved: true,
		Reason:     i18n.Tf("t_cmdguide_quit_unsaved_reason", i18n.Args{"err": reasonErr}),
		RetrySave: func() error {
			return m.retryPendingSnippetsSave()
		},
		Discard: func() {
			m.discardPendingSnippetsSave()
		},
		Export: func() error {
			if exportErr != nil {
				return exportErr
			}
			return m.exportSnippetsSnapshot(exportItems)
		},
	}
}

// Shutdown 释放事件总线订阅闭包，防止退出后残留引用。
func (m *Module) Shutdown(_ context.Context) error {
	m.state.projectSnippetsGen++
	if m.unsubDrawer != nil {
		m.unsubDrawer()
		m.unsubDrawer = nil
	}
	if m.unsubAgents != nil {
		m.unsubAgents()
		m.unsubAgents = nil
	}
	if m.unsubRemote != nil {
		m.unsubRemote()
		m.unsubRemote = nil
	}
	return nil
}

// OnNavigate 处理来自其他模块（如 Agent 卡片、支持的 Agent 列表）的直达路由参数。
func (m *Module) OnNavigate(payload any) {
	m.initState()
	switch v := payload.(type) {
	case string:
		norm := cmdguide.NormalizeAgentID(v)
		if cmdguide.HasGuide(norm) {
			m.state.SelectedAgentID = norm
			m.state.Tab = cmdGuideTabReference
			m.state.DrawerOpen = false
		}
	case int:
		if v >= cmdGuideTabMatrix && v <= cmdGuideTabSnippets {
			m.state.Tab = v
		}
	case host.OpenCommandGuideDrawerEvent:
		m.OpenDrawer(v.AgentID)
		if v.Tab >= 0 && v.Tab <= 2 {
			m.state.DrawerTab = v.Tab
		}
	}
	m.bumpUI()
}

// LoadDemoData 在演示模式下加载预置演示模板。
func (m *Module) LoadDemoData() {
	m.state.SnippetsLoaded = false
	m.state.SnippetsLoadFailed = false
	m.state.SnippetsErr = ""
	m.state.SnippetsDirty = false
	m.state.PendingFailedSnippets = nil
	m.ensureCmdSnippetsLoaded()
	m.bumpUI()
}

// RefreshDemoLocalizedData 响应语言热切换（命令目录与教程均在渲染期实时查表，无需重构建）。
func (m *Module) RefreshDemoLocalizedData() {}

// Commands 向全局命令面板贡献「切换速查抽屉」、个人常用模板以及高频官方 CLI 命令。
func (m *Module) Commands() []host.CommandAction {
	m.initState()
	items := make([]host.CommandAction, 0, 1+len(m.state.Snippets)+paletteHotCommandsCap)

	items = append(items, host.CommandAction{
		ID:       "cmdguide.toggle_drawer",
		Category: "action",
		Title:    i18n.T("t_palette_act_cmdguide"),
		Subtitle: i18n.T("t_palette_act_cmdguide_desc"),
		Badge:    i18n.T("t_palette_cat_action"),
		Keywords: "command guide drawer cheat sheet slash cli snippet shortcut",
		Icon:     uikit.IconBook,
		Priority: 85,
		Execute: func() {
			m.ToggleDrawer()
		},
	})

	for _, sn := range m.state.Snippets {
		snCopy := sn
		if strings.TrimSpace(snCopy.Content) == "" {
			continue
		}
		items = append(items, host.CommandAction{
			ID:         "snip:" + snCopy.ID,
			Category:   "action",
			Title:      firstNonEmpty(snCopy.Title, uikit.TruncateText(snCopy.Content, 42)),
			Subtitle:   uikit.TruncateText(snCopy.Content, 72),
			Badge:      i18n.T("t_palette_badge_snippet"),
			Keywords:   snCopy.Content + " " + snCopy.AgentID + " " + snCopy.Group + " snippet template command",
			Icon:       uikit.IconTerminal,
			AgentBrand: snCopy.AgentID,
			Priority:   72,
			Execute: func() {
				m.TriggerCommandActionWithKind("paste", snCopy.Title, snCopy.Content, snCopy.AgentID, snCopy.ID, snCopy.Kind)
			},
		})
	}

	type hotCmd struct {
		guide cmdguide.AgentGuide
		cmd   cmdguide.CommandEntry
	}
	var hotList []hotCmd
	for _, g := range cmdguide.Catalog() {
		for _, cmd := range g.Commands {
			if cmd.Hot {
				hotList = append(hotList, hotCmd{guide: g, cmd: cmd})
			}
		}
	}
	sort.SliceStable(hotList, func(i, j int) bool {
		return hotList[i].cmd.Rank > hotList[j].cmd.Rank
	})
	if len(hotList) > paletteHotCommandsCap {
		hotList = hotList[:paletteHotCommandsCap]
	}
	for _, hc := range hotList {
		gCopy := hc.guide
		cmdCopy := hc.cmd
		desc := i18n.T(cmdCopy.DescKey)
		items = append(items, host.CommandAction{
			ID:         "hotcmd:" + gCopy.ID + ":" + cmdCopy.ID,
			Category:   "action",
			Title:      gCopy.ShortName + " · " + cmdCopy.Command,
			Subtitle:   desc,
			Badge:      i18n.T("t_palette_badge_command"),
			Keywords:   gCopy.ID + " " + gCopy.Name + " " + cmdCopy.Command + " " + strings.Join(cmdCopy.Keywords, " ") + " cli slash",
			Icon:       uikit.IconTerminal,
			AgentBrand: gCopy.BrandIconID,
			Priority:   60,
			Execute: func() {
				actionCmd := cmdCopy.Command
				if cmdCopy.Example != "" && strings.Contains(cmdCopy.Example, "{{") {
					actionCmd = cmdCopy.Example
				}
				m.TriggerCommandActionWithKind("paste", cmdCopy.Command, actionCmd, gCopy.ID, "", cmdCopy.Kind)
			},
		})
	}

	return items
}

// --- host.CommandGuidePort 跨模块窄端口实现 ---

// OpenDrawer 打开右侧伴随命令速查抽屉；agentID 留空时自动感知当前活跃终端运行的 Agent。
func (m *Module) OpenDrawer(agentID string) {
	m.OpenCommandGuideDrawer(agentID)
}

// ToggleDrawer 切换右侧伴随命令速查抽屉开关状态。
func (m *Module) ToggleDrawer() {
	m.ToggleCommandGuideDrawer()
}

// IsDrawerOpen 返回右侧伴随命令速查抽屉当前是否展开。
func (m *Module) IsDrawerOpen() bool {
	return m.state.DrawerOpen
}

// OpenAgentGuide 一键跳转至「命令与教程」模块并定位到指定 Agent 的官方命令大全。
func (m *Module) OpenAgentGuide(agentID string) {
	m.OpenCommandGuideForAgent(agentID)
}

// --- 宿主上下文轻量封装 ---

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) writable() bool {
	if m.isDemo() {
		return true
	}
	if m.host == nil {
		return false
	}
	return m.host.Writable()
}

func (m *Module) exportPendingSnippets() error {
	items, err := m.currentPendingSnippets()
	if err != nil {
		return err
	}
	if len(items) == 0 {
		items = append([]cmdguide.Snippet(nil), m.state.Snippets...)
	}
	return m.exportSnippetsSnapshot(items)
}

func (m *Module) exportSnippetsSnapshot(items []cmdguide.Snippet) error {
	defaultDir := ""
	if m.host != nil {
		if p := strings.TrimSpace(m.host.ConfigPath()); p != "" {
			defaultDir = filepath.Dir(p)
		} else {
			defaultDir = strings.TrimSpace(m.host.DataDir())
		}
	}
	if m.disableDesktop() || m.isDemo() {
		if defaultDir == "" {
			return fmt.Errorf("export directory unavailable")
		}
		dst := filepath.Join(defaultDir, fmt.Sprintf("command_snippets_export_%d.json", time.Now().Unix()))
		return cmdguide.SaveSnippets(dst, items)
	}
	var parent *mygo.Window
	if m.host != nil {
		parent = m.host.Window()
	}
	dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent:            parent,
		Title:             i18n.T("t_config_exit_export"),
		DefaultPath:       filepath.Join(defaultDir, "command_snippets_export.json"),
		Filters:           []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
		CreateDirectories: true,
	})
	if err != nil {
		return err
	}
	if strings.TrimSpace(dst) == "" {
		return fmt.Errorf("export cancelled")
	}
	return cmdguide.SaveSnippets(dst, items)
}

func (m *Module) disableDesktop() bool {
	return m.host != nil && m.host.DisableDesktop()
}

func (m *Module) trackMountedView() {
	m.viewRefs.Add(1)
	ui.OnCleanup(func() {
		m.viewRefs.Add(-1)
	})
}

func (m *Module) bumpUI() {
	m.tabRev.Bump()
	m.bodyRev.Bump()
	m.drawerRev.Bump()
	m.modalRev.Bump()
}

func (m *Module) updateUI(fn func()) {
	if fn == nil {
		return
	}
	if m.host != nil {
		m.host.UpdateUI(fn)
		return
	}
	fn()
}

func (m *Module) toast(title, desc, kind string) {
	if m.host != nil {
		m.host.Toast(host.ToastSpec{
			Title:       title,
			Description: desc,
			Kind:        kind,
		})
	}
}

func (m *Module) trackFeature(cat, action, target string, props map[string]any) {
	if m.host != nil {
		m.host.TrackFeature(cat, action, target, props)
	}
}

func (m *Module) copyToClipboard(text string) {
	if m.host != nil {
		m.host.CopyToClipboard(text)
		return
	}
	if !m.disableDesktop() {
		mygo.Clipboard.WriteText(text)
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
