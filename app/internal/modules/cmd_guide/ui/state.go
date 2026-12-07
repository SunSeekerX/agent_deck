package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	shellcmd "agent_deck/internal/drivers/terminal/command"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/fuzzy"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/cmd_guide"
)

const (
	cmdGuideTabMatrix    = 0
	cmdGuideTabReference = 1
	cmdGuideTabPlaybooks = 2
	cmdGuideTabSnippets  = 3

	projectSnippetsCacheTTL = 5 * time.Second
)

type cachedProjectSnippets struct {
	items     []termkit.ProjectSnippet
	fetchedAt time.Time
}

type installedAgentsMemoKey struct {
	hasPort      bool
	agentsRev    uint64
	activeEnv    string
	catalogCount int
}

type installedAgentsSnapshot struct {
	installed map[string]bool
	ordered   []cmdguide.AgentGuide
}

type matrixFilterKey struct {
	hotOnly bool
	cat     string
	query   string
	locale  string
}

type commandsFilterKey struct {
	agentID string
	hotOnly bool
	kind    string
	cat     string
	query   string
	locale  string
}

type playbooksFilterKey struct {
	query  string
	locale string
}

type snippetsFilterKey struct {
	rev   uint64
	count int
	group string
	query string
}

type snippetGroupsKey struct {
	rev   uint64
	count int
}

type projectSnippetsFilterKey struct {
	rev   uint64
	cwd   string
	query string
}

type cmdGuideUIState struct {
	Initialized bool

	// 主视图状态
	Tab                int
	SelectedAgentID    string
	HotOnly            bool
	KindFilter         string // all | slash | cli | prefix
	CatFilter          string // all | daily | session | model | workflow | permission | ext | diag | headless
	MatrixHotOnly      bool
	MatrixCatFilter    string
	SelectedPlaybookID string
	SnippetGroupFilter string

	// 右侧伴随速查抽屉状态（终端 / 工作台随时唤起 Ctrl+Shift+/）
	DrawerOpen    bool
	DrawerTab     int // 0=当前Agent命令 1=跨Agent对照 2=我的模板
	DrawerAgentID string
	DrawerHotOnly bool
	DrawerSearch  string

	// 项目目录向上发现的 .wt.json / .deck_snippets.json 片段异步按目录缓存
	ProjectSnippetsCWD      string
	ProjectSnippetsAt       time.Time
	ProjectSnippets         []termkit.ProjectSnippet
	projectSnippetsCache    map[string]cachedProjectSnippets
	projectSnippetsInFlight map[string]bool
	projectSnippetsRev      uint64
	projectSnippetsGen      uint64

	// 高频模糊搜索与已安装 Agent 集合渲染期记忆化缓存
	agentsEventRev            uint64
	snippetsRev               uint64
	installedAgentsMemo       uistore.Memo[installedAgentsMemoKey, installedAgentsSnapshot]
	matrixMemo                uistore.Memo[matrixFilterKey, []cmdguide.MatrixRow]
	drawerMatrixMemo          uistore.Memo[matrixFilterKey, []cmdguide.MatrixRow]
	commandsMemo              uistore.Memo[commandsFilterKey, []cmdguide.CommandEntry]
	drawerCommandsMemo        uistore.Memo[commandsFilterKey, []cmdguide.CommandEntry]
	playbooksMemo             uistore.Memo[playbooksFilterKey, []cmdguide.Playbook]
	snippetsMemo              uistore.Memo[snippetsFilterKey, []cmdguide.Snippet]
	drawerSnippetsMemo        uistore.Memo[snippetsFilterKey, []cmdguide.Snippet]
	snippetGroupsMemo         uistore.Memo[snippetGroupsKey, []string]
	projectSnippetsFilterMemo uistore.Memo[projectSnippetsFilterKey, []termkit.ProjectSnippet]

	// 个人常用模板库
	Snippets              []cmdguide.Snippet
	SnippetsLoaded        bool
	SnippetsLoadFailed    bool
	SnippetsErr           string
	SnippetsDirty         bool
	PendingFailedSnippets []cmdguide.Snippet

	// 新建 / 编辑模板弹窗
	SnippetModalOpen    bool
	SnippetEditID       string
	SnippetTitleDraft   string
	SnippetContentDraft string
	SnippetAgentDraft   string
	SnippetKindDraft    string
	SnippetGroupDraft   string
	SnippetPinnedDraft  bool
	SnippetModalErr     string

	// 占位符参数填充弹窗 ({{var}})
	FillModalOpen bool
	FillTitle     string
	FillTemplate  string
	FillAgentID   string
	FillMode      string // paste | run | copy
	FillKind      cmdguide.CommandKind
	FillVars      []string
	FillValues    map[string]string
	FillSnippetID string
	FillTarget    host.ActiveTerminalTarget
	FillContext   host.ActiveTerminalContext
	FillOpener    host.TerminalPort
	FillLaunch    host.TerminalLaunchRequest
	FillError     string
}

func (m *Module) initState() {
	ws := &m.state
	if ws.Initialized {
		return
	}
	ws.Initialized = true
	ws.KindFilter = "all"
	ws.CatFilter = "all"
	ws.MatrixCatFilter = "all"
	ws.SnippetGroupFilter = "all"
	ws.SelectedAgentID = m.defaultCmdGuideAgentID()
	ws.DrawerAgentID = ws.SelectedAgentID
	if pbs := cmdguide.Playbooks(); len(pbs) > 0 {
		ws.SelectedPlaybookID = pbs[0].ID
	}
	m.ensureCmdSnippetsLoaded()
}

func (m *Module) defaultCmdGuideAgentID() string {
	// 优先选择本机已安装的主力 Agent
	installed := m.installedCmdGuideAgentSet()
	for _, id := range cmdguide.CoreAgentIDs {
		if installed[id] {
			return id
		}
	}
	return "codex"
}

func (m *Module) activeEnvCacheKey() string {
	if m.host == nil {
		return ""
	}
	envs := m.host.Environments()
	if len(envs) == 0 {
		return ""
	}
	for _, e := range envs {
		if e.IsPrimary {
			return e.ID
		}
	}
	return envs[0].ID
}

func (m *Module) cachedInstalledAgentsSnapshot() installedAgentsSnapshot {
	agPort, ok := host.UseService[registry.AgentRuntimePort](m.host)
	hasPort := ok && agPort != nil
	key := installedAgentsMemoKey{
		hasPort:      hasPort,
		agentsRev:    m.state.agentsEventRev,
		activeEnv:    m.activeEnvCacheKey(),
		catalogCount: registry.CatalogCount(),
	}
	return m.state.installedAgentsMemo.Get(key, func() installedAgentsSnapshot {
		installed := make(map[string]bool)
		if hasPort {
			for _, ag := range agPort.Agents() {
				if !ag.Installed {
					continue
				}
				norm := cmdguide.NormalizeAgentID(ag.Spec.ID)
				if cmdguide.HasGuide(norm) {
					installed[norm] = true
				}
			}
		}
		all := cmdguide.Catalog()
		head := make([]cmdguide.AgentGuide, 0, len(all))
		tail := make([]cmdguide.AgentGuide, 0, len(all))
		for _, g := range all {
			if installed[g.ID] {
				head = append(head, g)
			} else {
				tail = append(tail, g)
			}
		}
		return installedAgentsSnapshot{
			installed: installed,
			ordered:   append(head, tail...),
		}
	})
}

func (m *Module) installedCmdGuideAgentSet() map[string]bool {
	return m.cachedInstalledAgentsSnapshot().installed
}

// orderedCmdGuideAgents 返回将已安装主力 Agent 置顶后的手册顺序（供对照矩阵与切换条使用）。
func (m *Module) orderedCmdGuideAgents() []cmdguide.AgentGuide {
	return m.cachedInstalledAgentsSnapshot().ordered
}

func (m *Module) cachedFilterMatrix(drawer, hotOnly bool, cat string, query string) []cmdguide.MatrixRow {
	key := matrixFilterKey{
		hotOnly: hotOnly,
		cat:     cat,
		query:   query,
		locale:  i18n.Active(),
	}
	compute := func() []cmdguide.MatrixRow {
		var catFilter cmdguide.CommandCategory
		if cat != "" && cat != "all" {
			catFilter = cmdguide.CommandCategory(cat)
		}
		return cmdguide.FilterMatrix(cmdguide.Matrix(), hotOnly, catFilter, query, i18n.T)
	}
	if drawer {
		return m.state.drawerMatrixMemo.Get(key, compute)
	}
	return m.state.matrixMemo.Get(key, compute)
}

func (m *Module) cachedFilterCommands(drawer bool, guide cmdguide.AgentGuide, hotOnly bool, kind, cat, query string) []cmdguide.CommandEntry {
	key := commandsFilterKey{
		agentID: guide.ID,
		hotOnly: hotOnly,
		kind:    kind,
		cat:     cat,
		query:   query,
		locale:  i18n.Active(),
	}
	compute := func() []cmdguide.CommandEntry {
		var kindF cmdguide.CommandKind
		if kind != "" && kind != "all" {
			kindF = cmdguide.CommandKind(kind)
		}
		var catF cmdguide.CommandCategory
		if cat != "" && cat != "all" {
			catF = cmdguide.CommandCategory(cat)
		}
		return cmdguide.FilterCommands(guide.Commands, hotOnly, kindF, catF, query, i18n.T)
	}
	if drawer {
		return m.state.drawerCommandsMemo.Get(key, compute)
	}
	return m.state.commandsMemo.Get(key, compute)
}

func (m *Module) cachedFilterPlaybooks(query string) []cmdguide.Playbook {
	key := playbooksFilterKey{
		query:  query,
		locale: i18n.Active(),
	}
	return m.state.playbooksMemo.Get(key, func() []cmdguide.Playbook {
		return cmdguide.FilterPlaybooks(cmdguide.Playbooks(), query, i18n.T)
	})
}

func (m *Module) cachedFilterSnippets(drawer bool, group, query string) []cmdguide.Snippet {
	ws := &m.state
	key := snippetsFilterKey{
		rev:   ws.snippetsRev,
		count: len(ws.Snippets),
		group: group,
		query: query,
	}
	compute := func() []cmdguide.Snippet {
		return cmdguide.FilterSnippets(ws.Snippets, group, query)
	}
	if drawer {
		return ws.drawerSnippetsMemo.Get(key, compute)
	}
	return ws.snippetsMemo.Get(key, compute)
}

func (m *Module) cachedSnippetGroups() []string {
	ws := &m.state
	key := snippetGroupsKey{
		rev:   ws.snippetsRev,
		count: len(ws.Snippets),
	}
	return ws.snippetGroupsMemo.Get(key, func() []string {
		groupSeen := map[string]bool{}
		var groups []string
		for _, s := range ws.Snippets {
			g := firstNonEmpty(s.Group, "custom")
			if !groupSeen[g] {
				groupSeen[g] = true
				groups = append(groups, g)
			}
		}
		return groups
	})
}

func (m *Module) cachedFilterProjectSnippets(cwd string, discovered []termkit.ProjectSnippet, query string) []termkit.ProjectSnippet {
	key := projectSnippetsFilterKey{
		rev:   m.state.projectSnippetsRev,
		cwd:   cwd,
		query: query,
	}
	return m.state.projectSnippetsFilterMemo.Get(key, func() []termkit.ProjectSnippet {
		return filterProjectSnippets(discovered, query)
	})
}

func (m *Module) cmdSnippetsPath() string {
	if m.host == nil {
		return cmdguide.SnippetsFilePath("", "")
	}
	return cmdguide.SnippetsFilePath(m.host.ConfigPath(), m.host.DataDir())
}

func (m *Module) ensureCmdSnippetsLoaded() {
	ws := &m.state
	if ws.SnippetsLoaded {
		return
	}
	ws.SnippetsLoaded = true
	if m.isDemo() {
		ws.SnippetsLoadFailed = false
		ws.SnippetsErr = ""
		ws.Snippets = cmdguide.DefaultSnippets()
		ws.snippetsRev++
		return
	}
	items, err := cmdguide.LoadSnippets(m.cmdSnippetsPath())
	if err != nil {
		// 读取或解析失败时绝不用默认模板覆盖磁盘原文件，进入保护态并展示恢复提示。
		ws.SnippetsLoadFailed = true
		ws.SnippetsErr = err.Error()
		ws.Snippets = nil
		ws.snippetsRev++
		return
	}
	ws.SnippetsLoadFailed = false
	ws.SnippetsErr = ""
	ws.Snippets = items
	ws.snippetsRev++
}

func (m *Module) reloadCmdSnippets() {
	ws := &m.state
	ws.SnippetsLoaded = false
	m.ensureCmdSnippetsLoaded()
	if !ws.SnippetsLoadFailed {
		ws.SnippetsDirty = false
		ws.PendingFailedSnippets = nil
	}
	m.tabRev.Bump()
	m.bodyRev.Bump()
	m.drawerRev.Bump()
}

func (m *Module) canMutateSnippets() (bool, string) {
	if !m.isDemo() && !m.writable() {
		return false, i18n.T("t_cmdguide_err_readonly")
	}
	if m.state.SnippetsLoadFailed {
		return false, i18n.Tf("t_cmdguide_err_load_protected", i18n.Args{"err": m.state.SnippetsErr})
	}
	return true, ""
}

func (m *Module) persistCmdSnippets(next []cmdguide.Snippet) ([]cmdguide.Snippet, error) {
	ws := &m.state
	normalized := cmdguide.NormalizeSnippets(next)
	if m.isDemo() {
		ws.SnippetsErr = ""
		ws.SnippetsDirty = false
		ws.PendingFailedSnippets = nil
		return normalized, nil
	}
	if !m.writable() {
		return nil, fmt.Errorf("%s", i18n.T("t_cmdguide_err_readonly"))
	}
	if ws.SnippetsLoadFailed {
		return nil, fmt.Errorf("%s", i18n.Tf("t_cmdguide_err_load_protected", i18n.Args{"err": ws.SnippetsErr}))
	}
	if err := cmdguide.SaveSnippets(m.cmdSnippetsPath(), normalized); err != nil {
		ws.SnippetsErr = err.Error()
		return nil, err
	}
	ws.SnippetsErr = ""
	ws.SnippetsDirty = false
	ws.PendingFailedSnippets = nil
	return normalized, nil
}

// OpenCommandGuideForAgent 从 Agent 卡片或支持的 Agent 页一键直达对应 Agent 的官方命令手册。
func (m *Module) OpenCommandGuideForAgent(agentID string) {
	m.initState()
	norm := cmdguide.NormalizeAgentID(agentID)
	if cmdguide.HasGuide(norm) {
		m.state.SelectedAgentID = norm
	}
	m.state.Tab = cmdGuideTabReference
	m.state.DrawerOpen = false
	if m.host != nil {
		m.host.Navigate(host.ModuleCommands, nil)
	}
	m.tabRev.Bump()
	m.bodyRev.Bump()
	m.drawerRev.Bump()
	m.trackFeature(string(telemetry.CategoryNav), "cmdguide.open_for_agent", norm, nil)
}

// ToggleCommandGuideDrawer 切换终端伴随命令速查抽屉，并自动感知当前活跃终端运行的 Agent。
func (m *Module) ToggleCommandGuideDrawer() {
	m.initState()
	if m.state.DrawerOpen {
		m.state.DrawerOpen = false
		m.drawerRev.Bump()
		return
	}
	m.OpenCommandGuideDrawer("")
}

// OpenCommandGuideDrawer 打开命令速查右侧抽屉；agentID 留空时自动探测当前活跃终端对应的 Agent。
func (m *Module) OpenCommandGuideDrawer(agentID string) {
	m.initState()
	detected := cmdguide.NormalizeAgentID(agentID)
	if detected == "" || !cmdguide.HasGuide(detected) {
		detected = m.detectActiveTerminalAgentID()
	}
	if cmdguide.HasGuide(detected) {
		m.state.DrawerAgentID = detected
	} else if !cmdguide.HasGuide(m.state.DrawerAgentID) {
		m.state.DrawerAgentID = m.defaultCmdGuideAgentID()
	}
	m.state.DrawerOpen = true
	if cwd := m.activeTerminalCWD(); cwd != "" {
		m.requestProjectSnippetsRefresh(cwd, true)
	}
	m.drawerRev.Bump()
	m.trackFeature(string(telemetry.CategoryNav), "cmdguide.drawer_open", m.state.DrawerAgentID, nil)
}

// resolveActiveTerminalTarget 按当前所在视图（代码工作台 vs 控制台终端指挥塔）精准定位终端宿主，
// 避免在代码工作台模式下误读取或误粘贴到后台终端指挥塔会话。
func (m *Module) resolveActiveTerminalTarget() (target host.ActiveTerminalTarget, inWorkspace bool) {
	if cw, ok := host.UseService[host.CodeWorkspacePort](m.host); ok && cw != nil && cw.IsWorkspaceMode() {
		if t, ok := cw.(host.ActiveTerminalTarget); ok {
			return t, true
		}
		return nil, true
	}
	if tc, ok := host.UseService[host.TerminalControlPort](m.host); ok && tc != nil {
		if t, ok := tc.(host.ActiveTerminalTarget); ok {
			return t, false
		}
	}
	return nil, false
}

// resolveActiveTerminalContext 返回当前可见终端（或当前工作台激活项目）的上下文快照。
func (m *Module) resolveActiveTerminalContext() host.ActiveTerminalContext {
	target, inWorkspace := m.resolveActiveTerminalTarget()
	if target != nil {
		return target.ActiveTerminalContext()
	}
	if inWorkspace {
		return host.ActiveTerminalContext{}
	}
	if termPort, ok := host.UseService[host.TerminalControlPort](m.host); ok && termPort != nil {
		if id := cmdguide.NormalizeAgentID(termPort.ActiveAgentID()); id != "" {
			return host.ActiveTerminalContext{
				AgentID:   id,
				Title:     cmdGuideAgentDisplayName(id),
				HasActive: true,
			}
		}
	}
	return host.ActiveTerminalContext{}
}

// detectActiveTerminalAgentID 感知当前可见终端所属 Agent（区分代码工作台与终端指挥塔）。
func (m *Module) detectActiveTerminalAgentID() string {
	ctx := m.resolveActiveTerminalContext()
	if !ctx.HasActive {
		return ""
	}
	norm := cmdguide.NormalizeAgentID(ctx.AgentID)
	if cmdguide.HasGuide(norm) {
		return norm
	}
	return ""
}

func (m *Module) fillPreviewForModal() string {
	ws := &m.state
	return cmdguide.FillPlaceholders(ws.FillTemplate, ws.FillValues)
}

// TriggerCommandAction 统一处理命令的「填入终端 / 新终端运行 / 复制」动作；若含 {{var}} 占位符则先弹窗引导填写。
func (m *Module) TriggerCommandAction(mode, title, rawCmd, agentID, snippetID string) {
	kind := cmdguide.InferCommandKind(rawCmd)
	if snippetID != "" {
		for _, sn := range m.state.Snippets {
			if sn.ID == snippetID && sn.Kind != "" {
				kind = sn.Kind
				break
			}
		}
	}
	m.TriggerCommandActionWithKind(mode, title, rawCmd, agentID, snippetID, kind)
}

// TriggerCommandActionWithKind 带显式命令形态触发命令动作，以便占位符填充精确区分 Shell 与 Agent 提示词。
func (m *Module) TriggerCommandActionWithKind(mode, title, rawCmd, agentID, snippetID string, kind cmdguide.CommandKind) {
	m.initState()
	cmd := strings.TrimSpace(rawCmd)
	if cmd == "" {
		return
	}
	if kind == "" {
		kind = cmdguide.InferCommandKind(cmd)
	}
	if vars := cmdguide.ExtractPlaceholders(cmd); len(vars) > 0 && mode != "copy" {
		vals := make(map[string]string, len(vars))
		for _, v := range vars {
			vals[v] = ""
		}
		m.state.FillModalOpen = true
		m.state.FillTitle = firstNonEmpty(title, cmd)
		m.state.FillTemplate = cmd
		m.state.FillAgentID = agentID
		m.state.FillMode = mode
		m.state.FillKind = kind
		m.state.FillVars = vars
		m.state.FillValues = vals
		m.state.FillSnippetID = snippetID
		m.state.FillError = ""
		m.state.FillTarget, _ = m.resolveActiveTerminalTarget()
		m.state.FillContext = m.resolveActiveTerminalContext()
		m.state.FillOpener = nil
		if mode == "run" || (!m.state.FillContext.HasActive && (kind == cmdguide.KindCLI || kind == cmdguide.KindShell)) {
			opener, req, ctx, err := m.prepareCommandLaunch(title, cmd, agentID)
			if err != nil {
				m.state.FillError = i18n.FormatError(err)
			} else {
				m.state.FillOpener, m.state.FillLaunch, m.state.FillContext = opener, req, ctx
			}
		}
		m.modalRev.Bump()
		return
	}
	m.executeResolvedCommandAction(mode, title, cmd, agentID, snippetID)
}

func (m *Module) executeResolvedCommandAction(mode, title, cmd, agentID, snippetID string) {
	if snippetID != "" {
		m.bumpSnippetUsage(snippetID)
	}
	switch mode {
	case "copy":
		m.copyToClipboard(cmd)
		m.toast(i18n.T("t_cmdguide_toast_copied"), uikit.TruncateText(cmd, 80), "info")
	case "paste":
		m.pasteCommandIntoActiveTerminal(cmd)
	case "run":
		m.runCommandInNewTerminal(title, cmd, agentID)
	}
}

func (m *Module) executeFilledCommand(mode string) {
	defer func() {
		m.modalRev.Bump()
		m.drawerRev.Bump()
		m.bodyRev.Bump()
	}()
	ws := &m.state
	ws.FillError = ""
	command := m.fillPreviewForModal()
	if ws.FillMode == "run" || ws.FillKind == cmdguide.KindCLI || ws.FillKind == cmdguide.KindShell {
		family := ws.FillContext.ShellFamily
		if ws.FillContext.IsWSL {
			family = "bash"
		}
		executable, err := os.Executable()
		if err != nil {
			ws.FillError = i18n.FormatError(err)
			return
		}
		if family != "bash" && family != "zsh" && family != "sh" && !m.isDemo() && !m.disableDesktop() {
			cwd, _ := os.Getwd()
			executable, err = shellcmd.RunnerExecutable(executable, cwd, m.host != nil && m.host.IsDev())
			if err != nil {
				ws.FillError = i18n.FormatError(err)
				return
			}
		}
		dir := filepath.Join(filepath.Dir(m.cmdSnippetsPath()), "command_inputs")
		command, err = shellcmd.Prepare(shellcmd.Input{Template: ws.FillTemplate, Values: ws.FillValues, Shell: shellcmd.Shell{Family: family, Program: ws.FillContext.ShellProgram}}, executable, dir)
		if err != nil {
			ws.FillError = i18n.FormatError(err)
			return
		}
	}
	if mode == "run" {
		if ws.FillOpener == nil {
			ws.FillError = i18n.T("t_cmdguide_toast_no_term_title")
			return
		}
		req := ws.FillLaunch
		req.Command = command
		if err := ws.FillOpener.Open(req); err != nil {
			ws.FillError = i18n.FormatError(err)
			return
		}
		ws.DrawerOpen = false
	} else if mode == "paste" && ws.FillContext.HasActive {
		if ws.FillTarget == nil || !sameCommandTarget(ws.FillContext, ws.FillTarget.ActiveTerminalContext()) {
			ws.FillError = i18n.T("t_cmdguide_target_changed")
			return
		}
		m.pasteCommandIntoActiveTerminal(command)
	} else {
		m.copyToClipboard(command)
		m.toast(i18n.T("t_cmdguide_toast_copied"), uikit.TruncateText(m.fillPreviewForModal(), 80), "info")
	}
	ws.FillModalOpen = false
	if ws.FillSnippetID != "" {
		m.bumpSnippetUsage(ws.FillSnippetID)
	}
}

func sameCommandTarget(a, b host.ActiveTerminalContext) bool {
	return b.HasActive && a.SessionID == b.SessionID && a.PaneID == b.PaneID && a.ProfileID == b.ProfileID
}

func (m *Module) pasteCommandIntoActiveTerminal(cmd string) {
	cleanCmd := strings.TrimRight(cmd, "\r\n")
	if cleanCmd == "" {
		return
	}
	if !m.hasPasteableActiveTerminal() {
		// 无活跃终端时降级为复制到剪贴板并给出清晰引导
		m.copyToClipboard(cleanCmd)
		m.toast(
			i18n.T("t_cmdguide_toast_no_term_title"),
			i18n.Tf("t_cmdguide_toast_no_term_desc", i18n.Args{"cmd": uikit.TruncateText(cleanCmd, 60)}),
			"info",
		)
		return
	}
	if strings.ContainsAny(cleanCmd, "\r\n") {
		// CMD 或关闭括号粘贴的 Shell 会把内部换行编码成回车并立即执行前几行：绝不静默直贴。
		if m.host != nil {
			target, _ := m.resolveActiveTerminalTarget()
			ctx := m.resolveActiveTerminalContext()
			m.host.Confirm(host.ConfirmSpec{
				Title:        i18n.T("t_cmdguide_confirm_multiline_title"),
				Message:      i18n.T("t_cmdguide_confirm_multiline_msg"),
				Details:      uikit.TruncateText(cleanCmd, 240),
				ConfirmLabel: i18n.T("t_cmdguide_confirm_multiline_ok"),
				Danger:       true,
				OnConfirm: func() {
					if target != nil && !sameCommandTarget(ctx, target.ActiveTerminalContext()) {
						m.toast(i18n.T("t_cmdguide_toast_run_failed"), i18n.T("t_cmdguide_target_changed"), "error")
						return
					}
					m.performPasteToActiveTerminal(cleanCmd)
				},
			})
			return
		}
		m.copyToClipboard(cleanCmd)
		return
	}
	m.performPasteToActiveTerminal(cleanCmd)
}

func (m *Module) hasPasteableActiveTerminal() bool {
	target, inWorkspace := m.resolveActiveTerminalTarget()
	if inWorkspace {
		return target != nil && target.ActiveTerminalContext().HasActive
	}
	if target != nil {
		return target.ActiveTerminalContext().HasActive
	}
	if m.host != nil {
		if dp, ok := host.LookupService[host.TerminalCommandDispatchPort](m.host.Services()); ok && dp != nil {
			return true
		}
	}
	if termPort, ok := host.UseService[host.TerminalControlPort](m.host); ok && termPort != nil {
		return true
	}
	return m.host != nil && m.host.Events() != nil && uistore.HasSubscribers[host.TerminalPasteRequestEvent](m.host.Events())
}

func (m *Module) performPasteToActiveTerminal(cmd string) {
	target, inWorkspace := m.resolveActiveTerminalTarget()
	if target != nil {
		ctx := target.ActiveTerminalContext()
		if ctx.HasActive {
			if err := target.PasteToActiveTerminal(cmd); err == nil {
				m.state.DrawerOpen = false
				m.drawerRev.Bump()
				targetName := firstNonEmpty(ctx.Title, cmdGuideAgentDisplayName(ctx.AgentID), i18n.T("t_nav_module_terminal"))
				m.toast(
					i18n.T("t_cmdguide_toast_pasted_title"),
					i18n.Tf("t_cmdguide_toast_pasted_desc", i18n.Args{"target": targetName, "cmd": uikit.TruncateText(cmd, 60)}),
					"success",
				)
				m.trackFeature(string(telemetry.CategoryClick), "cmdguide.paste_terminal", ctx.AgentID, nil)
				return
			}
		}
	} else if !inWorkspace {
		if m.host != nil {
			if dp, ok := host.LookupService[host.TerminalCommandDispatchPort](m.host.Services()); ok && dp != nil {
				if dp.PasteIntoActiveTerminal(cmd) {
					m.state.DrawerOpen = false
					m.drawerRev.Bump()
					m.toast(
						i18n.T("t_cmdguide_toast_pasted_title"),
						i18n.Tf("t_cmdguide_toast_pasted_desc", i18n.Args{"target": i18n.T("t_nav_module_terminal"), "cmd": uikit.TruncateText(cmd, 60)}),
						"success",
					)
					m.trackFeature(string(telemetry.CategoryClick), "cmdguide.paste_terminal", "", nil)
					return
				}
			}
		}
		if termPort, ok := host.UseService[host.TerminalControlPort](m.host); ok && termPort != nil {
			if err := termPort.PasteToActive(cmd); err == nil {
				m.state.DrawerOpen = false
				m.drawerRev.Bump()
				activeID := cmdguide.NormalizeAgentID(termPort.ActiveAgentID())
				targetName := cmdGuideAgentDisplayName(activeID)
				if activeID == "" {
					targetName = i18n.T("t_nav_module_terminal")
				}
				m.toast(
					i18n.T("t_cmdguide_toast_pasted_title"),
					i18n.Tf("t_cmdguide_toast_pasted_desc", i18n.Args{"target": targetName, "cmd": uikit.TruncateText(cmd, 60)}),
					"success",
				)
				m.trackFeature(string(telemetry.CategoryClick), "cmdguide.paste_terminal", activeID, nil)
				return
			}
		} else if m.host != nil && m.host.Events() != nil && uistore.HasSubscribers[host.TerminalPasteRequestEvent](m.host.Events()) {
			uistore.Publish(m.host.Events(), host.TerminalPasteRequestEvent{Text: cmd})
			m.state.DrawerOpen = false
			m.drawerRev.Bump()
			m.toast(
				i18n.T("t_cmdguide_toast_pasted_title"),
				i18n.Tf("t_cmdguide_toast_pasted_desc", i18n.Args{"target": i18n.T("t_nav_module_terminal"), "cmd": uikit.TruncateText(cmd, 60)}),
				"success",
			)
			m.trackFeature(string(telemetry.CategoryClick), "cmdguide.paste_terminal", "", nil)
			return
		}
	}

	// 无活跃终端或目标未就绪时降级为复制到剪贴板并给出清晰引导
	m.copyToClipboard(cmd)
	m.toast(
		i18n.T("t_cmdguide_toast_no_term_title"),
		i18n.Tf("t_cmdguide_toast_no_term_desc", i18n.Args{"cmd": uikit.TruncateText(cmd, 60)}),
		"info",
	)
}

func (m *Module) activeTerminalCWD() string {
	if m.host != nil {
		if dp, ok := host.LookupService[host.TerminalCommandDispatchPort](m.host.Services()); ok && dp != nil {
			if cwd := strings.TrimSpace(dp.ActiveTerminalCWD()); cwd != "" {
				return cwd
			}
		}
	}
	if ctx := m.resolveActiveTerminalContext(); ctx.HasActive {
		if cwd := strings.TrimSpace(ctx.WorkDir); cwd != "" {
			return cwd
		}
	}
	return ""
}

func (m *Module) requestProjectSnippetsRefresh(cwd string, force bool) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return
	}
	ws := &m.state
	if ws.projectSnippetsCache == nil {
		ws.projectSnippetsCache = make(map[string]cachedProjectSnippets)
	}
	if ws.projectSnippetsInFlight == nil {
		ws.projectSnippetsInFlight = make(map[string]bool)
	}
	if !force {
		if cached, ok := ws.projectSnippetsCache[cwd]; ok && time.Since(cached.fetchedAt) < projectSnippetsCacheTTL {
			return
		}
	}
	if ws.projectSnippetsInFlight[cwd] {
		return
	}
	ws.projectSnippetsInFlight[cwd] = true
	gen := ws.projectSnippetsGen
	discoverFn := m.discoverProjectSnippetsFn
	if discoverFn == nil {
		discoverFn = termkit.DiscoverProjectSnippets
	}

	run := func(async bool) {
		items := discoverFn(cwd)
		fetchedAt := time.Now()
		m.updateUI(func() {
			if m.state.projectSnippetsGen != gen {
				return
			}
			delete(m.state.projectSnippetsInFlight, cwd)
			if m.state.projectSnippetsCache == nil {
				m.state.projectSnippetsCache = make(map[string]cachedProjectSnippets)
			}
			m.state.projectSnippetsCache[cwd] = cachedProjectSnippets{
				items:     items,
				fetchedAt: fetchedAt,
			}
			m.state.projectSnippetsRev++
			if m.activeTerminalCWD() == cwd || m.state.ProjectSnippetsCWD == cwd {
				m.state.ProjectSnippetsCWD = cwd
				m.state.ProjectSnippetsAt = fetchedAt
				m.state.ProjectSnippets = items
			}
			if async {
				m.drawerRev.Bump()
			}
		})
	}
	if m.host == nil || m.disableDesktop() {
		run(false)
	} else {
		go run(true)
	}
}

func (m *Module) discoverActiveProjectSnippets() (string, []termkit.ProjectSnippet) {
	cwd := m.activeTerminalCWD()
	if cwd == "" {
		m.state.ProjectSnippetsCWD = ""
		m.state.ProjectSnippets = nil
		return "", nil
	}
	ws := &m.state
	if cached, ok := ws.projectSnippetsCache[cwd]; ok {
		ws.ProjectSnippetsCWD = cwd
		ws.ProjectSnippetsAt = cached.fetchedAt
		ws.ProjectSnippets = cached.items
		if time.Since(cached.fetchedAt) < projectSnippetsCacheTTL {
			return cwd, cached.items
		}
		m.requestProjectSnippetsRefresh(cwd, false)
		return cwd, ws.projectSnippetsCache[cwd].items
	}
	ws.ProjectSnippetsCWD = cwd
	m.requestProjectSnippetsRefresh(cwd, false)
	if cached, ok := ws.projectSnippetsCache[cwd]; ok {
		return cwd, cached.items
	}
	return cwd, nil
}

func filterProjectSnippets(items []termkit.ProjectSnippet, query string) []termkit.ProjectSnippet {
	q := strings.TrimSpace(query)
	if q == "" || len(items) == 0 {
		return items
	}
	type scored struct {
		item  termkit.ProjectSnippet
		score int
	}
	hits := make([]scored, 0, len(items))
	for _, it := range items {
		matched := false
		best := 0
		consider := func(text string, bonus int) {
			if strings.TrimSpace(text) == "" {
				return
			}
			if res, ok := fuzzy.Match(q, text); ok {
				sc := res.Score + bonus
				if !matched || sc > best {
					best = sc
					matched = true
				}
			}
		}
		consider(it.Input, 20)
		consider(it.Name, 15)
		consider(it.Description, 5)
		consider(it.Name+" "+it.Input+" "+it.Description, -4)
		if matched {
			hits = append(hits, scored{item: it, score: best})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		return hits[i].score > hits[j].score
	})
	out := make([]termkit.ProjectSnippet, len(hits))
	for i, h := range hits {
		out[i] = h.item
	}
	return out
}

func (m *Module) pasteProjectSnippetIntoTerminal(sn termkit.ProjectSnippet) {
	clean := strings.TrimRight(sn.Input, "\r\n")
	if strings.TrimSpace(clean) == "" {
		return
	}
	if len(cmdguide.ExtractPlaceholders(clean)) > 0 {
		m.TriggerCommandActionWithKind("paste", sn.Name, clean, "", "", cmdguide.KindShell)
		return
	}
	m.pasteCommandIntoActiveTerminal(clean)
}

func (m *Module) resolveFallbackEnvForAgent(agentID string) envscan.Environment {
	if agPort, ok := host.UseService[registry.AgentRuntimePort](m.host); ok && agPort != nil {
		normTarget := cmdguide.NormalizeAgentID(agentID)
		if normTarget != "" {
			for _, ag := range agPort.Agents() {
				if ag.Installed && cmdguide.NormalizeAgentID(ag.Spec.ID) == normTarget {
					return ag.Env
				}
			}
		}
	}
	if m.host != nil {
		if envs := m.host.Environments(); len(envs) > 0 {
			return envs[0]
		}
	}
	return envscan.Environment{}
}

func (m *Module) runCommandInNewTerminal(title, cmd, agentID string) {
	opener, req, _, err := m.prepareCommandLaunch(title, cmd, agentID)
	if err == nil {
		err = opener.Open(req)
	}
	if err != nil {
		m.toast(i18n.T("t_cmdguide_toast_run_failed"), i18n.FormatError(err), "error")
		return
	}
	m.state.DrawerOpen = false
	m.drawerRev.Bump()
	m.trackFeature(string(telemetry.CategoryLaunch), "cmdguide.run_terminal", agentID, nil)
}

func (m *Module) prepareCommandLaunch(title, cmd, agentID string) (host.TerminalPort, host.TerminalLaunchRequest, host.ActiveTerminalContext, error) {
	target, inWorkspace := m.resolveActiveTerminalTarget()
	var opener host.TerminalPort
	if inWorkspace && target != nil {
		opener = target
	} else if termPort, ok := host.UseService[host.TerminalControlPort](m.host); ok && termPort != nil {
		opener = termPort
	} else if m.host != nil {
		opener = m.host.Terminal()
	}
	if opener == nil {
		return nil, host.TerminalLaunchRequest{}, host.ActiveTerminalContext{}, fmt.Errorf("%s", i18n.T("t_cmdguide_toast_no_term_title"))
	}

	activeCtx := m.resolveActiveTerminalContext()
	workDir := strings.TrimSpace(activeCtx.WorkDir)
	profileID := strings.TrimSpace(activeCtx.ProfileID)
	targetEnv := activeCtx.Env
	if targetEnv.ID == "" && activeCtx.IsWSL {
		if m.host != nil {
			for _, e := range m.host.Environments() {
				if e.Kind == envscan.KindWSL && (activeCtx.Distro == "" || strings.EqualFold(e.Distro, activeCtx.Distro)) {
					targetEnv = e
					break
				}
			}
		}
		if targetEnv.ID == "" {
			targetEnv = envscan.Environment{
				ID:     "wsl:" + strings.ToLower(firstNonEmpty(activeCtx.Distro, "default")),
				Kind:   envscan.KindWSL,
				Distro: activeCtx.Distro,
				Label:  firstNonEmpty(activeCtx.Distro, "WSL"),
			}
		}
	}
	// 若当前无活跃终端且无激活项目环境，再回退到已安装该 Agent 的环境与默认环境。
	if targetEnv.ID == "" {
		targetEnv = m.resolveFallbackEnvForAgent(agentID)
	}

	req := host.TerminalLaunchRequest{
		Title:     firstNonEmpty(title, uikit.TruncateText(cmd, 32)),
		WorkDir:   workDir,
		Command:   cmd,
		Env:       targetEnv,
		ProfileID: profileID,
		AgentID:   agentID,
	}
	if planner, ok := opener.(host.CommandLaunchPlanner); ok {
		resolved, ctx, err := planner.PrepareCommandLaunch(req)
		return opener, resolved, ctx, err
	}
	return opener, req, activeCtx, nil
}

func (m *Module) bumpSnippetUsage(id string) {
	if ok, _ := m.canMutateSnippets(); !ok {
		return
	}
	next := append([]cmdguide.Snippet(nil), m.state.Snippets...)
	changed := false
	for i := range next {
		if next[i].ID == id {
			next[i].UsageCount++
			next[i].UpdatedAt = cmdguide.FormatSnippetTimestamp(time.Now())
			changed = true
			break
		}
	}
	if !changed {
		return
	}
	if saved, err := m.persistCmdSnippets(next); err == nil {
		m.state.Snippets = saved
		m.state.snippetsRev++
	}
}

// OpenSnippetModal 打开新建或编辑个人命令模板弹窗。
func (m *Module) OpenSnippetModal(editID, prefillTitle, prefillContent, prefillAgent string, prefillKind cmdguide.CommandKind) {
	m.initState()
	ws := &m.state
	ws.SnippetModalErr = ""
	ws.SnippetEditID = editID
	if editID != "" {
		for _, s := range ws.Snippets {
			if s.ID == editID {
				ws.SnippetTitleDraft = s.Title
				ws.SnippetContentDraft = s.Content
				ws.SnippetAgentDraft = s.AgentID
				ws.SnippetKindDraft = string(s.Kind)
				ws.SnippetGroupDraft = firstNonEmpty(s.Group, "custom")
				ws.SnippetPinnedDraft = s.Pinned
				ws.SnippetModalOpen = true
				m.modalRev.Bump()
				return
			}
		}
	}
	ws.SnippetTitleDraft = strings.TrimSpace(prefillTitle)
	ws.SnippetContentDraft = strings.TrimSpace(prefillContent)
	ws.SnippetAgentDraft = cmdguide.NormalizeAgentID(prefillAgent)
	if prefillKind != "" {
		ws.SnippetKindDraft = string(prefillKind)
	} else {
		ws.SnippetKindDraft = string(cmdguide.KindSlash)
	}
	ws.SnippetGroupDraft = "custom"
	ws.SnippetPinnedDraft = false
	ws.SnippetModalOpen = true
	m.modalRev.Bump()
}

func (m *Module) closeSnippetModal() {
	ws := &m.state
	ws.SnippetModalOpen = false
	ws.SnippetModalErr = ""
	ws.SnippetsDirty = false
	ws.PendingFailedSnippets = nil
	m.modalRev.Bump()
}

func (m *Module) retryPendingSnippetsSave() error {
	ws := &m.state
	if len(ws.PendingFailedSnippets) == 0 {
		ws.SnippetsDirty = false
		return nil
	}
	next, err := m.currentPendingSnippets()
	if err != nil {
		return err
	}
	saved, err := m.persistCmdSnippets(next)
	if err != nil {
		return err
	}
	ws.Snippets = saved
	ws.snippetsRev++
	ws.SnippetModalOpen = false
	ws.SnippetModalErr = ""
	m.bumpUI()
	return nil
}

func (m *Module) discardPendingSnippetsSave() {
	m.closeSnippetModal()
}

func (m *Module) saveSnippetFromModal() {
	defer m.bumpUI()
	ws := &m.state
	if ok, reason := m.canMutateSnippets(); !ok {
		ws.SnippetModalErr = reason
		m.toast(i18n.T("t_cmdguide_toast_save_failed"), reason, "warning")
		return
	}
	next, err := m.snippetDraftSnapshot()
	if err != nil {
		ws.SnippetModalErr = err.Error()
		return
	}
	saved, err := m.persistCmdSnippets(next)
	if err != nil {
		ws.SnippetsDirty = true
		ws.PendingFailedSnippets = cmdguide.NormalizeSnippets(next)
		ws.SnippetModalErr = i18n.Tf("t_cmdguide_err_save_failed_detail", i18n.Args{"err": err.Error()})
		m.toast(i18n.T("t_cmdguide_toast_save_failed"), err.Error(), "error")
		return
	}
	ws.Snippets = saved
	ws.snippetsRev++
	ws.SnippetModalOpen = false
	ws.SnippetModalErr = ""
	m.toast(i18n.T("t_cmdguide_toast_snippet_saved"), strings.TrimSpace(ws.SnippetTitleDraft), "success")
}

func (m *Module) currentPendingSnippets() ([]cmdguide.Snippet, error) {
	if m.state.SnippetsDirty && m.state.SnippetModalOpen {
		return m.snippetDraftSnapshot()
	}
	return append([]cmdguide.Snippet(nil), m.state.PendingFailedSnippets...), nil
}

func (m *Module) snippetDraftSnapshot() ([]cmdguide.Snippet, error) {
	ws := &m.state
	title := strings.TrimSpace(ws.SnippetTitleDraft)
	content := strings.TrimSpace(ws.SnippetContentDraft)
	if title == "" {
		return nil, fmt.Errorf("%s", i18n.T("t_cmdguide_err_snippet_title_empty"))
	}
	if content == "" {
		return nil, fmt.Errorf("%s", i18n.T("t_cmdguide_err_snippet_content_empty"))
	}
	now := cmdguide.FormatSnippetTimestamp(time.Now())
	agID := cmdguide.NormalizeAgentID(ws.SnippetAgentDraft)
	if agID != "" && !cmdguide.HasGuide(agID) {
		agID = ""
	}
	kind := cmdguide.CommandKind(ws.SnippetKindDraft)
	if kind == "" {
		kind = cmdguide.KindSlash
	}
	group := strings.TrimSpace(ws.SnippetGroupDraft)
	if group == "" {
		group = "custom"
	}

	next := append([]cmdguide.Snippet(nil), ws.Snippets...)
	if ws.SnippetEditID != "" {
		for i := range next {
			if next[i].ID == ws.SnippetEditID {
				next[i].Title = title
				next[i].Content = content
				next[i].AgentID = agID
				next[i].Kind = kind
				next[i].Group = group
				next[i].Pinned = ws.SnippetPinnedDraft
				next[i].UpdatedAt = now
				break
			}
		}
	} else {
		next = append([]cmdguide.Snippet{{
			ID:        fmt.Sprintf("snip_%d", time.Now().UnixNano()),
			Title:     title,
			Content:   content,
			AgentID:   agID,
			Kind:      kind,
			Group:     group,
			Pinned:    ws.SnippetPinnedDraft,
			CreatedAt: now,
			UpdatedAt: now,
		}}, next...)
	}

	return cmdguide.NormalizeSnippets(next), nil
}

func (m *Module) toggleSnippetPin(id string) {
	if ok, reason := m.canMutateSnippets(); !ok {
		m.toast(i18n.T("t_cmdguide_toast_save_failed"), reason, "warning")
		return
	}
	next := append([]cmdguide.Snippet(nil), m.state.Snippets...)
	found := false
	for i := range next {
		if next[i].ID == id {
			next[i].Pinned = !next[i].Pinned
			next[i].UpdatedAt = cmdguide.FormatSnippetTimestamp(time.Now())
			found = true
			break
		}
	}
	if !found {
		return
	}
	saved, err := m.persistCmdSnippets(next)
	if err != nil {
		m.toast(i18n.T("t_cmdguide_toast_save_failed"), err.Error(), "error")
		return
	}
	m.state.Snippets = saved
	m.state.snippetsRev++
	m.tabRev.Bump()
	m.bodyRev.Bump()
	m.drawerRev.Bump()
}

func (m *Module) deleteSnippet(id string) {
	if ok, reason := m.canMutateSnippets(); !ok {
		m.toast(i18n.T("t_cmdguide_toast_save_failed"), reason, "warning")
		return
	}
	next := make([]cmdguide.Snippet, 0, len(m.state.Snippets))
	for _, s := range m.state.Snippets {
		if s.ID != id {
			next = append(next, s)
		}
	}
	saved, err := m.persistCmdSnippets(next)
	if err != nil {
		m.toast(i18n.T("t_cmdguide_toast_save_failed"), err.Error(), "error")
		return
	}
	m.state.Snippets = saved
	m.state.snippetsRev++
	m.tabRev.Bump()
	m.bodyRev.Bump()
	m.drawerRev.Bump()
	m.toast(i18n.T("t_cmdguide_toast_snippet_deleted"), "", "info")
}

func cmdGuideCategoryLabel(cat cmdguide.CommandCategory) string {
	switch cat {
	case cmdguide.CatDaily:
		return i18n.T("t_cmdguide_cat_daily")
	case cmdguide.CatSession:
		return i18n.T("t_cmdguide_cat_session")
	case cmdguide.CatModel:
		return i18n.T("t_cmdguide_cat_model")
	case cmdguide.CatWorkflow:
		return i18n.T("t_cmdguide_cat_workflow")
	case cmdguide.CatPermission:
		return i18n.T("t_cmdguide_cat_permission")
	case cmdguide.CatExt:
		return i18n.T("t_cmdguide_cat_ext")
	case cmdguide.CatDiag:
		return i18n.T("t_cmdguide_cat_diag")
	case cmdguide.CatHeadless:
		return i18n.T("t_cmdguide_cat_headless")
	default:
		return i18n.T("t_common_all")
	}
}

func cmdGuideKindLabel(kind cmdguide.CommandKind) string {
	switch kind {
	case cmdguide.KindSlash:
		return i18n.T("t_cmdguide_kind_slash")
	case cmdguide.KindCLI:
		return i18n.T("t_cmdguide_kind_cli")
	case cmdguide.KindPrefix:
		return i18n.T("t_cmdguide_kind_prefix")
	case cmdguide.KindPrompt:
		return i18n.T("t_cmdguide_kind_prompt")
	case cmdguide.KindShell:
		return i18n.T("t_cmdguide_kind_shell")
	default:
		return i18n.T("t_common_all")
	}
}

func cmdGuideAgentDisplayName(agentID string) string {
	if g, ok := cmdguide.FindGuide(agentID); ok {
		return g.Name
	}
	if agentID == "" {
		return i18n.T("t_cmdguide_agent_universal")
	}
	return agentID
}
