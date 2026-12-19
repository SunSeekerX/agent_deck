package ui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// terminalPane 表示分屏树中的一个终端实例（真机为 ConPTY + Ghostty，演示模式为只读仿真缓冲）
type terminalPane struct {
	ID                 string
	Title              string
	Profile            termkit.Profile
	Spec               termkit.LaunchSpec
	Env                envscan.Environment
	WorkDir            string
	Command            string
	Term               *terminal.Terminal
	ViewHandle         ui.Element
	PendingFocus       bool
	Running            bool
	Exited             bool
	ExitCode           int
	ActivityHint       string // 显式标题状态，优先于输出启发式
	ErrorMsg           string
	SearchStatus       terminal.SearchStatus
	searchStatusSig    *ui.Signal[terminal.SearchStatus]
	hoverLinkSig       *ui.Signal[string]
	DemoLines          []string
	LaunchOpts         termkit.LaunchOptions
	ExtraEnv           map[string]string
	CreatedAt          time.Time
	TailPreview        []string
	TailPreviewAt      time.Time
	TailPreviewCount   int
	OutputPreview      *terminalOutputPreview
	ClearConsole       func()
	RootPID            func() int
	Conn               *termkit.ReconnectableConn
	Sniffer            *termkit.TerminalStreamSniffer
	ScrollbarTracker   *termkit.ScrollbarTracker
	HistoryRing        *termkit.CommandHistoryRing
	cmdTracker         *termkit.CmdLineInputTracker
	historyDir         atomic.Pointer[string]
	Progress           termkit.ProgressReport
	LastCmdExit        int
	HasLastCmdExit     bool
	ReadOnly           bool
	Elevated           bool
	LazyPending        bool
	LazyFeed           []byte
	LazyHistory        []string
	IsDebugTap         bool
	DebugTapTarget     string
	DebugTapPaneID     string
	DebugTapPipe       *termkit.DebugTapPipe
	LastCols           int
	LastRows           int
	ResizedAt          time.Time
	BellFlashUntil     time.Time
	shellIntegrationPS bool
	psPromptReady      atomic.Bool
	bracketedMode      atomic.Bool
	kittyPasteMode     atomic.Bool
	pasteModes         termkit.PasteModeTracker
	seedMu             sync.Mutex
	activeSeedPath     string
}

func (p *terminalPane) currentDir() string {
	if p == nil {
		return ""
	}
	if p.Term != nil {
		if d := strings.TrimSpace(p.Term.Dir()); d != "" {
			return d
		}
	}
	if d := strings.TrimSpace(p.Spec.DisplayDir); d != "" {
		return d
	}
	return strings.TrimSpace(p.WorkDir)
}

func (p *terminalPane) displayTitle() string {
	if p == nil {
		return i18n.T("t_terminal_default_title")
	}
	fallback := firstNonEmpty(p.Spec.ProfileName, p.Profile.Name, i18n.T("t_terminal_default_title"))
	if t := strings.TrimSpace(p.Title); t != "" {
		return friendlyTerminalTitle(t, fallback)
	}
	if p.Term != nil {
		if t := strings.TrimSpace(p.Term.Title()); t != "" {
			return friendlyTerminalTitle(t, fallback)
		}
	}
	return fallback
}

// friendlyTerminalTitle 将 Windows Shell 默认输出的长路径 OSC 标题精简为易读名称，同时完整保留应用设置的真实标题
func friendlyTerminalTitle(raw, fallback string) string {
	return termkit.FriendlyTerminalTitle(raw, fallback, i18n.T("t_terminal_admin_prefix"))
}

// terminalSession 表示垂直侧边栏中的一条终端会话（内部支持任意二叉树分屏，支持项目分组、状态雷达与服务抽屉隔离）
type terminalSession struct {
	ID                 string
	CustomTitle        string
	AutoTitle          string
	ProjectID          string
	AgentID            string // agy | claude | codex | gemini | opencode | shell | ""
	IsService          bool
	ServiceID          string
	Profile            termkit.Profile
	Env                envscan.Environment
	Root               *termkit.SplitNode
	Panes              map[string]*terminalPane
	ActivePaneID       string
	SearchOpen         bool
	SearchQuery        string
	SearchInput        *ui.TextInputElement
	searchOpenSig      *ui.Signal[bool]
	searchQuerySig     *ui.Signal[string]
	searchStatusSig    *ui.Signal[terminal.SearchStatus]
	searchTargetPaneID string
	Pinned             bool
	Activity           string // idle | working | attention | exited
	NeedsAttention     bool
	AttentionReason    string
	AttentionKind      string // "" | bell | notify | ready | idle | exit_ok | exit_error
	AttentionAt        time.Time
	LastAlertSoundAt   time.Time
	LastUserInputAt    time.Time
	EverWorked         bool
	WorkCyclePending   bool
	LastOutputAt       time.Time
	HookState          string // "" | working | waiting | done | error | idle
	HookAgentID        string
	HookEventAt        time.Time
	LastTextHash       uint64
	LastTextLen        int
	LastPreviewSeq     uint64
	RadarHasPreviewSeq bool
	RadarRevision      uint64
	RadarPane          *terminalPane
	Archived           bool
	CreatedAt          time.Time
	LastActiveAt       time.Time
	TabColor           string
	Broadcast          bool
	ZoomedPaneID       string
	PaneFocusMRU       []string
	TornOut            bool
}

func (p *terminalPane) hoverLinkSignal() *ui.Signal[string] {
	if p.hoverLinkSig == nil {
		p.hoverLinkSig = ui.NewSignal("")
	}
	return p.hoverLinkSig
}

func (p *terminalPane) searchStatusSignal() *ui.Signal[terminal.SearchStatus] {
	if p.searchStatusSig == nil {
		p.searchStatusSig = ui.NewSignal(p.SearchStatus)
	}
	return p.searchStatusSig
}

func (p *terminalPane) setSearchStatus(st terminal.SearchStatus) {
	if p == nil {
		return
	}
	p.SearchStatus = st
	p.searchStatusSignal().Set(st)
}

func (s *terminalSession) searchOpenSignal() *ui.Signal[bool] {
	if s.searchOpenSig == nil {
		s.searchOpenSig = ui.NewSignal(s.SearchOpen)
	}
	return s.searchOpenSig
}

func (s *terminalSession) searchQuerySignal() *ui.Signal[string] {
	if s.searchQuerySig == nil {
		s.searchQuerySig = ui.NewSignal(s.SearchQuery)
	}
	return s.searchQuerySig
}

func (s *terminalSession) searchStatusSignal() *ui.Signal[terminal.SearchStatus] {
	if s.searchStatusSig == nil {
		var init terminal.SearchStatus
		if ap := s.activePane(); ap != nil {
			init = ap.SearchStatus
		}
		s.searchStatusSig = ui.NewSignal(init)
	}
	return s.searchStatusSig
}

func (m *Module) focusAndSelectSessionSearch(sess *terminalSession) {
	if sess == nil || sess.SearchInput == nil || !sess.SearchInput.Valid() {
		return
	}
	sess.SearchInput.Focus()
	q := sess.searchQuerySignal().Peek()
	sess.SearchInput.SetTextSelection(0, utf8.RuneCountInString(q))
}

func (m *Module) syncSessionSearchToActivePane(sess *terminalSession) {
	if sess == nil || !sess.SearchOpen {
		return
	}
	ap := sess.activePane()
	if sess.searchTargetPaneID != "" && (ap == nil || sess.searchTargetPaneID != ap.ID) {
		if old := sess.Panes[sess.searchTargetPaneID]; old != nil {
			if old.Term != nil {
				old.Term.EndSearch()
			}
			old.setSearchStatus(terminal.SearchStatus{})
		}
	}
	if ap == nil {
		sess.searchTargetPaneID = ""
		sess.searchStatusSignal().Set(terminal.SearchStatus{})
		return
	}
	sess.searchTargetPaneID = ap.ID
	q := sess.searchQuerySignal().Peek()
	sess.SearchQuery = q
	if ap.Term != nil {
		if q != "" {
			ap.Term.Search(q)
			st := ap.Term.SearchStatus()
			ap.setSearchStatus(st)
			sess.searchStatusSignal().Set(st)
		} else {
			ap.Term.EndSearch()
			ap.setSearchStatus(terminal.SearchStatus{})
			sess.searchStatusSignal().Set(terminal.SearchStatus{})
		}
		return
	}
	sess.searchStatusSignal().Set(ap.SearchStatus)
}

func (m *Module) openSessionSearch(sess *terminalSession) {
	if sess == nil {
		return
	}
	sess.SearchOpen = true
	qSig := sess.searchQuerySignal()
	if qSig.Peek() != sess.SearchQuery {
		qSig.Set(sess.SearchQuery)
	}
	sess.searchOpenSignal().Set(true)
	m.syncSessionSearchToActivePane(sess)
	m.focusAndSelectSessionSearch(sess)
}

func (m *Module) closeSessionSearch(sess *terminalSession) {
	if sess == nil {
		return
	}
	sess.SearchOpen = false
	sess.searchOpenSignal().Set(false)
	if sess.searchTargetPaneID != "" {
		if old := sess.Panes[sess.searchTargetPaneID]; old != nil {
			if old.Term != nil {
				old.Term.EndSearch()
			}
			old.setSearchStatus(terminal.SearchStatus{})
		}
	}
	sess.searchTargetPaneID = ""
	if ap := sess.activePane(); ap != nil {
		if ap.Term != nil {
			ap.Term.EndSearch()
		}
		ap.setSearchStatus(terminal.SearchStatus{})
		if ap.ViewHandle.Valid() {
			ap.ViewHandle.Focus()
		}
	}
	sess.searchStatusSignal().Set(terminal.SearchStatus{})
}

func (m *Module) isTerminalCtrlFUnbound() bool {
	if ch, ok := termkit.ParseKeyChord("ctrl+f"); ok {
		return termkit.IsKeyUnbound(m.cfg().Terminal.Keybindings, ch)
	}
	return false
}

func (p *terminalPane) requestFocus() {
	if p == nil {
		return
	}
	if p.ViewHandle.Valid() {
		p.PendingFocus = false
		p.ViewHandle.Focus()
		return
	}
	p.PendingFocus = true
}

func (s *terminalSession) activePane() *terminalPane {
	if s == nil {
		return nil
	}
	if p := s.Panes[s.ActivePaneID]; p != nil {
		return p
	}
	if s.Root != nil {
		for _, id := range s.Root.PaneIDs() {
			if p := s.Panes[id]; p != nil {
				return p
			}
		}
	}
	return nil
}

func (s *terminalSession) displayTitle() string {
	if s == nil {
		return i18n.T("t_terminal_default_title")
	}
	if t := strings.TrimSpace(s.CustomTitle); t != "" {
		return t
	}
	if ap := s.activePane(); ap != nil {
		if t := strings.TrimSpace(ap.Title); t != "" {
			return friendlyTerminalTitle(t, firstNonEmpty(s.AutoTitle, ap.Spec.ProfileName, s.Profile.Name, i18n.T("t_terminal_default_session_title")))
		}
	}
	if t := strings.TrimSpace(s.AutoTitle); t != "" {
		return t
	}
	return firstNonEmpty(s.Profile.Name, i18n.T("t_terminal_default_session_title"))
}

func (s *terminalSession) hasRunningPane() bool {
	if s == nil {
		return false
	}
	for _, p := range s.Panes {
		if p != nil && p.Running && !p.Exited {
			return true
		}
	}
	return false
}

func (s *terminalSession) paneCount() int {
	if s == nil || s.Root == nil {
		return 0
	}
	return s.Root.PaneCount()
}

// terminalWorkspaceState 集中持有内嵌原生终端工作区与多 Agent 指挥塔状态
type terminalWorkspaceState struct {
	Profiles             []termkit.Profile
	WTMeta               termkit.WTSettingsMeta
	CustomSchemes        []termkit.ColorScheme
	CustomSchemesPath    string
	ThemeCatalog         []terminalThemeCatalogItem
	SystemFonts          []termkit.SystemFont
	FontsLoaded          bool
	FontsLoading         bool
	Appearance           terminalAppearanceState
	Sessions             []*terminalSession
	ActiveSessionID      string
	SearchFilter         string
	searchFilterSig      *ui.Signal[string]
	RenamingSessionID    string
	RenameDraft          string
	renameSelectedForID  string
	RenameInput          *ui.TextInputElement
	InFocusMode          bool
	PrevSidebarCollapsed bool
	NextSeq              int
	LibErr               string
	ExternalLauncher     func(opts registry.ExternalWTOptions) error

	// 多 Agent 并发指挥塔：项目分组、常驻服务抽屉、2×2 监工网格与次抛归档
	Workspaces               []termkit.ProjectWorkspace
	WorkspacesPath           string
	Archives                 []termkit.ArchivedConversation
	ArchivesPath             string
	ArchivesExpanded         bool
	archivesRev              uint64
	archivesBlobCacheValid   bool
	archivesBlobCacheRev     uint64
	archivesBlobCacheLen     int
	archivesBlobCacheHead    *termkit.ArchivedConversation
	archivesSearchBlobs      []string
	archivesFilterCacheValid bool
	archivesFilterCacheRev   uint64
	archivesFilterCacheLen   int
	archivesFilterCacheHead  *termkit.ArchivedConversation
	archivesFilterCacheQ     string
	archivesFilterCacheOut   []termkit.ArchivedConversation
	GridMode                 bool
	GridMax                  int
	GridRatioH               float32
	GridRatioV1              float32
	GridRatioV2              float32
	GridSessionIDs           []string
	GridCustomized           bool
	ServiceDrawerOpen        bool
	ServiceSessions          []*terminalSession
	ActiveServiceSessID      string
	TaskModal                terminalTaskModalState
	ProjectModal             terminalProjectModalState
	ServiceModal             terminalServiceModalState
	ArchiveViewModal         terminalArchiveViewModalState
	VSCodeLauncher           func(opts registry.VSCodeOpenOptions) error

	// 常驻服务 AutoStart 幂等护栏（原 p0_view_state.go 收口至本域）
	autoStartedProjects   map[string]bool
	autoStartedServices   map[string]bool
	autoStartBootstrapped bool

	// 会话 <-> Git Worktree 绑定与本地终端能力对齐状态
	SessionWorktrees map[string]sessionWorktreeBinding
	LocalParity      localTermParityState

	// 退出归档快照映射与可注入落盘/测试钩子
	QuitArchives        map[*terminalSession]string
	WorkspacesSaveFn    func(path string, list []termkit.ProjectWorkspace) error
	ArchivesSaveFn      func(path string, list []termkit.ArchivedConversation) error
	RadarUpdateUI       func(func())
	ForceStrictIdleMode bool
	PendingIO           map[string]*terminalIORequest
	ValidateWorkDir     func(string, bool, string) error
	StatPath            func(string) (os.FileInfo, error)

	// 安全围栏、快捷键冲突、MRU 切换、项目片段保存、撤销关闭栈、Quake 下拉窗与撕离独立窗
	PasteConfirm    pasteConfirmModalState
	LinkConfirm     linkConfirmModalState
	KeybindConflict keybindConflictModalState
	MRUSwitcher     mruSwitcherModalState
	SaveSnippet     saveSnippetModalState
	CommandHistory  termtheme.CommandHistoryModalState
	historyInput    terminal.HistoryInput
	historyPane     *terminalPane
	HistoryStore    *termkit.CommandHistoryStore
	ClosedHistory   *termkit.ClosedHistoryStack
	Quake           quakeWindowState
	TearOutWindows  map[string]*tearOutWindowEntry
}

// agentDeckLightTerminalTheme 生成与 AgentDeck 冷雾纸白日间色板无缝融合的护眼终端主题
func agentDeckLightTerminalTheme() *terminal.Theme {
	return termtheme.EyeCareLight()
}

// agentDeckDarkTerminalTheme 生成与 AgentDeck 曜石蓝灰夜间色板无缝融合的护眼终端主题
func agentDeckDarkTerminalTheme() *terminal.Theme {
	return termtheme.EyeCareDark()
}

// initTerminalWorkspace 初始化本机 Windows Terminal / WSL Profiles 与默认终端/VS Code 打开器
func (m *Module) initTerminalWorkspace() {
	if m.ws.ExternalLauncher == nil {
		m.ws.ExternalLauncher = registry.OpenInExternalWT
	}
	if m.ws.VSCodeLauncher == nil {
		m.ws.VSCodeLauncher = registry.OpenInVSCode
	}
	if m.ws.Appearance.ThemeFilter == "" {
		m.ws.Appearance.ThemeFilter = "all"
	}
	m.ws.Appearance.FontOnlyMono = true
	if m.ws.Appearance.DualSlot == "" {
		m.ws.Appearance.DualSlot = "dark"
	}
	m.ws.GridMax = 4
	m.ws.GridRatioH = 50
	m.ws.GridRatioV1 = 50
	m.ws.GridRatioV2 = 50
	if m.ws.autoStartedProjects == nil {
		m.ws.autoStartedProjects = map[string]bool{}
	}
	if m.ws.autoStartedServices == nil {
		m.ws.autoStartedServices = map[string]bool{}
	}
	if m.ws.SessionWorktrees == nil {
		m.ws.SessionWorktrees = map[string]sessionWorktreeBinding{}
	}
	if m.ws.ClosedHistory == nil {
		m.ws.ClosedHistory = termkit.NewClosedHistoryStack()
	}
	if m.ws.TearOutWindows == nil {
		m.ws.TearOutWindows = map[string]*tearOutWindowEntry{}
	}
	m.ensureLocalParity()
	m.refreshTerminalProfiles()
}

// refreshTerminalProfiles 重新发现本机 Windows Terminal settings.json / Fragments / VS / OpenSSH Profiles 与 WSL 发行版
func (m *Module) refreshTerminalProfiles() {
	envs := m.envs()
	if m.isDemo() {
		m.ws.Profiles = buildDemoTerminalProfiles(envs)
		m.ws.WTMeta = termkit.WTSettingsMeta{
			SettingsPath: `C:\Users\demo\AppData\Local\Packages\Microsoft.WindowsTerminal_8wekyb3d8bbwe\LocalState\settings.json`,
			DefaultFont:  "Maple Mono NF CN",
			FontSize:     appcfg.DefaultTerminalFontSize,
		}
		return
	}
	tc := m.cfg().Terminal
	profiles, meta := termkit.DiscoverProfilesWithOptions(envs, termkit.ProfileDiscoveryOptions{
		IncludeWTFragments: tc.WTFragmentsEnabled(),
		IncludeVS:          true,
		IncludeOpenSSH:     tc.OpenSSHProfilesEnabled(),
	})
	m.ws.Profiles = profiles
	m.ws.WTMeta = meta
	m.syncTerminalJumpList()
}

func buildDemoTerminalProfiles(envs []envscan.Environment) []termkit.Profile {
	profiles := []termkit.Profile{
		{
			ID:          "wt:{574e775e-4f2a-5b96-ac1e-a2962a402336}",
			Name:        "PowerShell 7",
			Source:      "wt",
			Kind:        "windows",
			Program:     "pwsh.exe",
			Args:        []string{"-NoLogo"},
			StartingDir: `D:\code\ssx\agent_deck`,
			OSFamily:    "windows11",
			WTName:      "PowerShell 7",
			IsDefault:   true,
		},
		{
			ID:          "wt:{2c4de342-38b7-51cf-b940-2309a097f518}",
			Name:        "Ubuntu 24.04 (WSL)",
			Source:      "wt",
			Kind:        "wsl",
			Program:     "wsl.exe",
			Args:        []string{"-d", "Ubuntu-24.04"},
			StartingDir: "/home/demo/projects",
			Distro:      "Ubuntu-24.04",
			OSFamily:    "ubuntu",
			WTName:      "Ubuntu-24.04",
		},
		{
			ID:          "wt:{0caa0dad-35be-5f56-a8ff-afceeeaa6101}",
			Name:        i18n.T("t_terminal_demo_cmd_name"),
			Source:      "wt",
			Kind:        "windows",
			Program:     "cmd.exe",
			StartingDir: `C:\Users\demo`,
			OSFamily:    "windows11",
			WTName:      i18n.T("t_terminal_demo_cmd_wt_name"),
		},
	}
	for _, env := range envs {
		if env.Kind == envscan.KindWSL && env.Distro != "" && !strings.EqualFold(env.Distro, "Ubuntu-24.04") {
			profiles = append(profiles, termkit.Profile{
				ID:       "wsl:" + strings.ToLower(env.Distro),
				Name:     env.Label,
				Source:   "wsl",
				Kind:     "wsl",
				Program:  "wsl.exe",
				Args:     []string{"-d", env.Distro},
				Distro:   env.Distro,
				OSFamily: firstNonEmpty(env.OSFamily, "linux"),
			})
		}
	}
	return profiles
}

func (m *Module) defaultTerminalProfile() termkit.Profile {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	return termkit.MatchProfileForEnv(m.ws.Profiles, m.cfg().Terminal.DefaultProfileID, envscan.Environment{})
}

func (m *Module) findTerminalProfile(id string) (termkit.Profile, bool) {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	for _, p := range m.ws.Profiles {
		if strings.EqualFold(p.ID, id) {
			return p, true
		}
	}
	return termkit.Profile{}, false
}

func (m *Module) activeTerminalSession() *terminalSession {
	for _, s := range m.ws.Sessions {
		if s.ID == m.ws.ActiveSessionID {
			return s
		}
	}
	if len(m.ws.Sessions) > 0 {
		m.ws.ActiveSessionID = m.ws.Sessions[0].ID
		return m.ws.Sessions[0]
	}
	return nil
}

func (m *Module) activeTerminalCount() int {
	n := 0
	for _, s := range m.ws.Sessions {
		if s.hasRunningPane() {
			n++
		}
	}
	return n
}

func (m *Module) nextTerminalID(prefix string) string {
	m.ws.NextSeq++
	return fmt.Sprintf("%s-%d", prefix, m.ws.NextSeq)
}

// dispatchTerminalLaunch 统一分发终端打开请求：按偏好或强制外部标记决定走内嵌原生终端还是外部 Windows Terminal
func (m *Module) dispatchTerminalLaunch(req host.TerminalLaunchRequest) error {
	if req.ForceExternal || !m.cfg().PreferEmbeddedTerminal() {
		return m.launchExternalTerminal(req)
	}
	_, err := m.OpenEmbeddedTerminal(req)
	return err
}

func isWSLTermProfile(p termkit.Profile) bool {
	if p.Kind == "wsl" {
		return true
	}
	base := strings.ToLower(filepath.Base(strings.TrimSpace(p.Program)))
	return base == "wsl" || base == "wsl.exe"
}

func isPowerShellTermProfile(p termkit.Profile) bool {
	if p.Kind == "pwsh" || p.Kind == "powershell" {
		return true
	}
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(strings.TrimSpace(p.Program))), ".exe")
	return base == "pwsh" || base == "powershell"
}

func needsPowerShellForCommand(command string) bool {
	s := strings.ToLower(strings.TrimSpace(command))
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "irm ") || strings.HasPrefix(s, "iex ") || strings.HasPrefix(s, "iex(") || strings.HasPrefix(s, "& '") {
		return true
	}
	for _, tok := range []string{
		"| iex",
		"|iex",
		"irm http",
		"invoke-restmethod",
		"invoke-expression",
		"set-executionpolicy",
		"$env:",
		".ps1",
	} {
		if strings.Contains(s, tok) {
			return true
		}
	}
	return false
}

func fallbackWindowsPowerShellProfile() termkit.Profile {
	if p, err := exec.LookPath("pwsh.exe"); err == nil && p != "" {
		return termkit.Profile{
			ID:       "fallback-pwsh",
			Name:     "PowerShell 7",
			Source:   "system",
			Kind:     "pwsh",
			Program:  p,
			OSFamily: "windows",
		}
	}
	ps := "powershell.exe"
	if p, err := exec.LookPath("powershell.exe"); err == nil && p != "" {
		ps = p
	}
	return termkit.Profile{
		ID:       "fallback-powershell",
		Name:     "Windows PowerShell",
		Source:   "system",
		Kind:     "powershell",
		Program:  ps,
		OSFamily: "windows",
	}
}

func matchProfileForEnvAndCommand(profiles []termkit.Profile, preferredID string, env envscan.Environment, command string) termkit.Profile {
	if env.Kind == envscan.KindWindows {
		wantPS := needsPowerShellForCommand(command)
		if preferredID != "" {
			for _, p := range profiles {
				if strings.EqualFold(p.ID, preferredID) && !isWSLTermProfile(p) && (!wantPS || isPowerShellTermProfile(p)) {
					return p
				}
			}
		}
		for _, p := range profiles {
			if p.IsDefault && !isWSLTermProfile(p) && (!wantPS || isPowerShellTermProfile(p)) {
				return p
			}
		}
		if wantPS {
			for _, p := range profiles {
				if !isWSLTermProfile(p) && (p.Kind == "pwsh" || strings.TrimSuffix(strings.ToLower(filepath.Base(p.Program)), ".exe") == "pwsh") {
					return p
				}
			}
		}
		for _, p := range profiles {
			if !isWSLTermProfile(p) && isPowerShellTermProfile(p) {
				return p
			}
		}
		if !wantPS {
			for _, p := range profiles {
				if !isWSLTermProfile(p) {
					return p
				}
			}
		}
		return fallbackWindowsPowerShellProfile()
	}
	return termkit.MatchProfileForEnv(profiles, preferredID, env)
}

func (m *Module) launchExternalTerminal(req host.TerminalLaunchRequest) error {
	if m.isDemo() {
		m.toast(
			i18n.T("t_terminal_toast_demo_ext_wt_title"),
			i18n.Tf("t_terminal_toast_demo_ext_wt_desc", i18n.Args{"target": firstNonEmpty(req.Command, req.WorkDir, req.Title)}),
			"info",
		)
		return nil
	}
	cfg := m.cfg()
	sanitizeEnv := req.SanitizeEnv || cfg.Terminal.DefaultSanitizedEnv
	if req.ExactProfile {
		p, err := termkit.SelectCommandProfile(m.ws.Profiles, req.ProfileID, "", req.Env)
		if err != nil {
			return err
		}
		spec := termkit.BuildLaunchSpecWithOptions(p, req.WorkDir, req.Command, req.Env, termkit.LaunchOptions{
			StrictWorkDir:   req.StrictWorkDir,
			SanitizeEnv:     sanitizeEnv,
			SanitizeAgentID: req.AgentID,
			ShellScrub:      sanitizeEnv,
		})
		launcher := m.ws.ExternalLauncher
		if launcher == nil {
			launcher = registry.OpenInExternalWT
		}
		return launcher(registry.ExternalWTOptions{
			Title:       req.Title,
			WorkDir:     req.WorkDir,
			Env:         req.Env,
			WTProfile:   spec.WTProfile,
			ReuseWindow: cfg.Terminal.ReuseWTWindow,
			LaunchArgs:  spec.Command,
			LaunchDir:   spec.Dir,
			ProcessEnv:  spec.Env,
		})
	}
	isWSL := req.Env.Kind == envscan.KindWSL || envscan.IsWSLPath(req.WorkDir)
	if len(req.ExtraEnv) > 0 {
		req.Command = prependSafeEnvToCommand(req.Command, req.ExtraEnv, !isWSL)
	}
	pref := strings.ToLower(strings.TrimSpace(cfg.TerminalProfile))
	if req.Env.Kind == envscan.KindWindows && (needsPowerShellForCommand(req.Command) || len(req.ExtraEnv) > 0 || sanitizeEnv) && (pref == "cmd" || pref == "gitbash" || pref == "bash") {
		pref = "pwsh"
	}
	willUseWT := req.ForceExternal || pref == "" || pref == "auto" || pref == "embedded" || pref == "wt"
	var processEnv []string
	if sanitizeEnv {
		processEnv, _ = termkit.SanitizeLaunchEnv(os.Environ(), req.AgentID)
		shellFam := "pwsh"
		switch {
		case isWSL:
			shellFam = "bash"
		case !willUseWT && (pref == "gitbash" || pref == "bash"):
			shellFam = "bash"
		case !willUseWT && pref == "cmd":
			shellFam = "cmd"
		}
		scrubPrefix := termkit.ShellSanitizeEnvPrefix(shellFam, req.AgentID)
		if strings.TrimSpace(req.Command) != "" {
			req.Command = scrubPrefix + req.Command
		} else {
			req.Command = strings.TrimRight(strings.TrimSpace(scrubPrefix), "&; \n")
		}
	}
	if willUseWT {
		launcher := m.ws.ExternalLauncher
		if launcher == nil {
			launcher = registry.OpenInExternalWT
		}
		wtProfile := strings.TrimSpace(req.WTProfile)
		if wtProfile == "" && req.Env.Kind == envscan.KindWindows {
			if len(m.ws.Profiles) == 0 {
				m.refreshTerminalProfiles()
			}
			matched := matchProfileForEnvAndCommand(m.ws.Profiles, cfg.Terminal.DefaultProfileID, req.Env, req.Command)
			if !isWSLTermProfile(matched) && matched.Source == "wt" && matched.Name != "" {
				wtProfile = matched.Name
			}
		}
		return launcher(registry.ExternalWTOptions{
			Title:       req.Title,
			WorkDir:     req.WorkDir,
			Command:     req.Command,
			WTProfile:   wtProfile,
			ReuseWindow: cfg.Terminal.ReuseWTWindow,
			IsWSL:       isWSL,
			Distro:      req.Env.Distro,
			Env:         req.Env,
			ProcessEnv:  processEnv,
		})
	}
	return registry.OpenTerminalWithEnv(req.WorkDir, req.Command, pref, req.Env, processEnv)
}

// OpenEmbeddedTerminal 在 AgentDeck 垂直侧边栏中新建一条内嵌原生终端会话并切换聚焦
func (m *Module) OpenEmbeddedTerminal(req host.TerminalLaunchRequest) (*terminalSession, error) {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}

	var prof termkit.Profile
	if req.ExactProfile {
		var err error
		prof, err = termkit.SelectCommandProfile(m.ws.Profiles, req.ProfileID, "", req.Env)
		if err != nil {
			return nil, err
		}
	}
	if !req.ExactProfile && req.ProfileID != "" {
		if found, ok := m.findTerminalProfile(req.ProfileID); ok {
			envMatches := true
			if req.Env.Kind == envscan.KindWindows && (isWSLTermProfile(found) || (needsPowerShellForCommand(req.Command) && !isPowerShellTermProfile(found))) {
				envMatches = false
			}
			if req.Env.Kind == envscan.KindWSL && (!isWSLTermProfile(found) || (req.Env.Distro != "" && !strings.EqualFold(found.Distro, req.Env.Distro))) {
				envMatches = false
			}
			if envMatches {
				prof = found
			}
		}
	}
	if prof.ID == "" {
		prof = matchProfileForEnvAndCommand(m.ws.Profiles, m.cfg().Terminal.DefaultProfileID, req.Env, req.Command)
	}

	sessID := m.nextTerminalID("ts")
	sanitizeEnv := req.SanitizeEnv || m.cfg().Terminal.DefaultSanitizedEnv
	pane, err := m.createTerminalPaneWithOptsAndEnv(sessID, prof, req.WorkDir, req.Command, req.Env, req.Title, termkit.LaunchOptions{
		StrictWorkDir:   req.StrictWorkDir,
		SanitizeEnv:     sanitizeEnv,
		SanitizeAgentID: req.AgentID,
	}, req.ExtraEnv, "")
	if err != nil {
		return nil, err
	}

	now := time.Now()
	autoTitle := strings.TrimSpace(req.Title)
	if autoTitle == "" {
		autoTitle = prof.Name
	}
	projID := strings.TrimSpace(req.ProjectID)
	if projID == "" {
		projID = m.matchProjectIDByDir(req.WorkDir)
	}
	agentID := strings.TrimSpace(req.AgentID)
	if agentID == "" {
		agentID = inferAgentIDFromLaunch(req.Command, req.Title)
	}
	sess := &terminalSession{
		ID:           sessID,
		AutoTitle:    autoTitle,
		ProjectID:    projID,
		AgentID:      agentID,
		Profile:      prof,
		Env:          req.Env,
		Root:         termkit.NewLeaf(pane.ID),
		Panes:        map[string]*terminalPane{pane.ID: pane},
		ActivePaneID: pane.ID,
		Activity:     "idle",
		LastOutputAt: now,
		CreatedAt:    now,
		LastActiveAt: now,
	}

	insertAt := 0
	for insertAt < len(m.ws.Sessions) && m.ws.Sessions[insertAt].Pinned {
		insertAt++
	}
	m.ws.Sessions = append(m.ws.Sessions, nil)
	copy(m.ws.Sessions[insertAt+1:], m.ws.Sessions[insertAt:])
	m.ws.Sessions[insertAt] = sess
	m.ws.ActiveSessionID = sess.ID
	if m.ws.GridMode {
		m.ensureSessionInGrid(sess.ID)
	}

	if !req.StayInCurrentView && m.host != nil && m.host.ActiveModule() != host.ModuleTerminal {
		m.host.Navigate(host.ModuleTerminal, nil)
	}
	pane.requestFocus()
	m.syncTickHints()
	return sess, nil
}

func prependSafeEnvToCommand(cmd string, extraEnv map[string]string, isPowerShell bool) string {
	if len(extraEnv) == 0 {
		return cmd
	}
	keys := make([]string, 0, len(extraEnv))
	for k := range extraEnv {
		if tk := strings.TrimSpace(k); tk != "" && !strings.ContainsAny(tk, "=\x00\r\n '\"") {
			keys = append(keys, tk)
		}
	}
	if len(keys) == 0 {
		return cmd
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys)+1)
	for _, k := range keys {
		val := strings.NewReplacer("\x00", "", "\r", "", "\n", "").Replace(extraEnv[k])
		if isPowerShell {
			parts = append(parts, fmt.Sprintf("$env:%s=%s", k, registry.QuotePowerShellLiteral(val)))
		} else {
			parts = append(parts, fmt.Sprintf("export %s='%s'", k, strings.ReplaceAll(val, "'", `'\''`)))
		}
	}
	if trimmed := strings.TrimSpace(cmd); trimmed != "" {
		parts = append(parts, trimmed)
	}
	return strings.Join(parts, "; ")
}

func mergeTerminalExtraEnv(baseEnv []string, extra map[string]string, forWSL bool) []string {
	cleanExtra := make(map[string]string, len(extra))
	var wslKeys []string
	for k, v := range extra {
		key := strings.TrimSpace(k)
		if key == "" || strings.ContainsAny(key, "=\x00\r\n") {
			continue
		}
		val := strings.NewReplacer("\x00", "", "\r", "", "\n", "").Replace(v)
		cleanExtra[key] = val
		if forWSL {
			wslKeys = append(wslKeys, key+"/u")
		}
	}
	if len(cleanExtra) == 0 {
		return baseEnv
	}
	sort.Strings(wslKeys)

	base := baseEnv
	if len(base) == 0 {
		base = os.Environ()
	}
	out := make([]string, 0, len(base)+len(cleanExtra)+1)
	seen := make(map[string]bool, len(cleanExtra))
	existingWSL := ""
	for _, kv := range base {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			out = append(out, kv)
			continue
		}
		if forWSL && strings.EqualFold(k, "WSLENV") {
			existingWSL = v
			continue
		}
		replaced := false
		for ek, ev := range cleanExtra {
			if strings.EqualFold(k, ek) {
				out = append(out, ek+"="+ev)
				seen[strings.ToLower(ek)] = true
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, kv)
		}
	}
	extraKeys := make([]string, 0, len(cleanExtra))
	for ek := range cleanExtra {
		if !seen[strings.ToLower(ek)] {
			extraKeys = append(extraKeys, ek)
		}
	}
	sort.Strings(extraKeys)
	for _, ek := range extraKeys {
		out = append(out, ek+"="+cleanExtra[ek])
	}
	if forWSL && len(wslKeys) > 0 {
		joined := strings.Join(wslKeys, ":")
		if strings.TrimSpace(existingWSL) != "" {
			joined = strings.TrimRight(existingWSL, ":") + ":" + joined
		}
		out = append(out, "WSLENV="+joined)
	}
	return out
}

func (m *Module) createTerminalPane(sessID string, prof termkit.Profile, workDir, command string, env envscan.Environment, initialTitle string) (*terminalPane, error) {
	return m.createTerminalPaneWithOpts(sessID, prof, workDir, command, env, initialTitle, termkit.LaunchOptions{}, "")
}

func (m *Module) createTerminalPaneWithOpts(sessID string, prof termkit.Profile, workDir, command string, env envscan.Environment, initialTitle string, launchOpts termkit.LaunchOptions, reusePaneID string) (*terminalPane, error) {
	return m.createTerminalPaneWithOptsAndEnv(sessID, prof, workDir, command, env, initialTitle, launchOpts, nil, reusePaneID)
}

func (m *Module) resolveTerminalClipboardRead() terminal.ClipboardAccess {
	switch m.cfg().Terminal.NormalizedClipboardReadMode() {
	case "allow":
		return terminal.ClipboardAllow
	case "deny":
		return terminal.ClipboardDeny
	default:
		return terminal.ClipboardAsk
	}
}

func (m *Module) terminalShellTempDir() string {
	if m.host != nil {
		if td := strings.TrimSpace(m.host.Layout().TempDir); td != "" {
			return td
		}
	}
	return appcfg.TempDir()
}

func (m *Module) createTerminalPaneWithOptsAndEnv(sessID string, prof termkit.Profile, workDir, command string, env envscan.Environment, initialTitle string, launchOpts termkit.LaunchOptions, extraEnv map[string]string, reusePaneID string) (*terminalPane, error) {
	return m.createTerminalPaneInternal(sessID, prof, workDir, command, env, initialTitle, launchOpts, extraEnv, reusePaneID, nil, nil)
}

func hasEnvKeyCI(envMap map[string]string, key string) bool {
	for k, v := range envMap {
		if strings.EqualFold(strings.TrimSpace(k), key) && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

func resolveHookTargetEnv(spec termkit.LaunchSpec, env envscan.Environment) envscan.Environment {
	targetEnv := env
	if spec.IsWSL {
		targetEnv.Kind = envscan.KindWSL
		if strings.TrimSpace(targetEnv.Distro) == "" {
			targetEnv.Distro = strings.TrimSpace(spec.Distro)
		}
		return targetEnv
	}
	if targetEnv.Kind == "" && runtime.GOOS == "windows" {
		targetEnv.Kind = envscan.KindWindows
	}
	return targetEnv
}

func (m *Module) resolveTranslatedHookCoordFile(spec termkit.LaunchSpec, env envscan.Environment) string {
	if m == nil || m.host == nil {
		return ""
	}
	hr, ok := host.LookupService[host.HookReceiverPort](m.host.Services())
	if !ok || hr == nil {
		return ""
	}
	coordPath := strings.TrimSpace(hr.HookCoordFilePath())
	if coordPath == "" {
		return ""
	}
	targetEnv := resolveHookTargetEnv(spec, env)
	if translated, err := envscan.TranslatePathForEnv(coordPath, targetEnv); err == nil && strings.TrimSpace(translated) != "" {
		return translated
	}
	if spec.IsWSL || targetEnv.Kind == envscan.KindWSL {
		return ""
	}
	return coordPath
}

func (m *Module) buildTerminalHookEnv(sessID, workDir string, spec termkit.LaunchSpec, env envscan.Environment, existing map[string]string) map[string]string {
	out := make(map[string]string, 3)
	if !hasEnvKeyCI(existing, "AGENT_DECK_SESSION_ID") {
		if sid := strings.TrimSpace(sessID); sid != "" {
			out["AGENT_DECK_SESSION_ID"] = sid
		}
	}
	if !hasEnvKeyCI(existing, "AGENT_DECK_WORK_DIR") {
		targetEnv := resolveHookTargetEnv(spec, env)
		effectiveWorkDir := strings.TrimSpace(spec.Dir)
		if effectiveWorkDir == "" {
			if d := strings.TrimSpace(spec.DisplayDir); d != "" && d != "~" {
				effectiveWorkDir = d
			}
		}
		if effectiveWorkDir == "" {
			effectiveWorkDir = strings.TrimSpace(workDir)
		}
		if effectiveWorkDir != "" && (spec.IsWSL || targetEnv.Kind == envscan.KindWSL) {
			if translated, err := envscan.TranslatePathForEnv(effectiveWorkDir, targetEnv); err == nil && strings.TrimSpace(translated) != "" {
				effectiveWorkDir = translated
			}
		}
		if effectiveWorkDir != "" {
			out["AGENT_DECK_WORK_DIR"] = effectiveWorkDir
		}
	}
	if !hasEnvKeyCI(existing, "AGENT_DECK_HOOK_COORD_FILE") {
		if coordPath := m.resolveTranslatedHookCoordFile(spec, env); coordPath != "" {
			out["AGENT_DECK_HOOK_COORD_FILE"] = coordPath
		}
	}
	return out
}

func (m *Module) createTerminalPaneInternal(sessID string, prof termkit.Profile, workDir, command string, env envscan.Environment, initialTitle string, launchOpts termkit.LaunchOptions, extraEnv map[string]string, reusePaneID string, initialFeed []byte, seedCommands []string) (*terminalPane, error) {
	spec := termkit.BuildLaunchSpecWithOptions(prof, workDir, command, env, launchOpts)
	paneID := strings.TrimSpace(reusePaneID)
	if paneID == "" {
		paneID = m.nextTerminalID("tp")
	}
	var envCopy map[string]string
	if len(extraEnv) > 0 {
		envCopy = make(map[string]string, len(extraEnv))
		for k, v := range extraEnv {
			envCopy[k] = v
		}
	}
	cfg := m.cfg()
	tc := cfg.Terminal

	// 零污染会话级 OSC 133 Shell Integration 自动注入（仅交互式 Shell 生效）
	launchCmd := append([]string(nil), spec.Command...)
	mergedExtra := make(map[string]string, len(extraEnv)+5)
	for k, v := range extraEnv {
		if !strings.EqualFold(strings.TrimSpace(k), "AGENT_DECK_HIST_SEED") {
			mergedExtra[k] = v
		}
	}
	hookExtra := m.buildTerminalHookEnv(sessID, workDir, spec, env, mergedExtra)
	for k, v := range hookExtra {
		mergedExtra[k] = v
	}
	shellIntegrationPS := false
	siInjected := false
	shellFamily := ""
	if len(launchCmd) > 0 {
		shellFamily = termkit.ShellFamily(launchCmd[0], spec.IsWSL)
		siPlan := termkit.PrepareShellIntegration(shellFamily, spec.IsWSL, launchCmd[0], launchCmd[1:], m.terminalShellTempDir(), tc.ShellIntegrationEnabled())
		siInjected = siPlan.Injected
		if strings.TrimSpace(siPlan.Program) != "" {
			launchCmd = append([]string{siPlan.Program}, siPlan.Args...)
		}
		for k, v := range siPlan.ExtraEnv {
			mergedExtra[k] = v
		}
		if !spec.IsWSL && (shellFamily == "pwsh" || shellFamily == "powershell") && len(siPlan.TempFiles) > 0 {
			shellIntegrationPS = true
		}
	}

	m.refreshHistoryPolicy()
	histRing := termkit.NewCommandHistoryRing(termkit.DefaultCommandHistoryLimit)
	histRing.BindPersistence(&m.historyAllowed)
	if !m.historyAllowed.Load() {
		seedCommands = nil
	}
	elevated := m.isPaneElevated(prof.Elevate)
	if !elevated && len(seedCommands) > 0 {
		histRing.SeedCommands(seedCommands)
	}
	var cmdTracker *termkit.CmdLineInputTracker
	if !elevated && !spec.IsWSL && shellFamily == "cmd" {
		cmdTracker = &termkit.CmdLineInputTracker{}
	}
	pane := &terminalPane{
		ID:                 paneID,
		Title:              strings.TrimSpace(initialTitle),
		Profile:            prof,
		Spec:               spec,
		Env:                env,
		WorkDir:            workDir,
		Command:            command,
		Running:            true,
		LaunchOpts:         launchOpts,
		ExtraEnv:           envCopy,
		CreatedAt:          time.Now(),
		HistoryRing:        histRing,
		cmdTracker:         cmdTracker,
		Elevated:           elevated,
		shellIntegrationPS: shellIntegrationPS,
	}
	initialDir := firstNonEmpty(spec.DisplayDir, workDir)
	pane.historyDir.Store(&initialDir)

	buildEnv := func(withHistorySeed bool) []string {
		var base []string
		if m.historyReloadEnv.Load() {
			base = termkit.RegenerateWindowsEnvironment()
		}
		if len(base) == 0 {
			base = os.Environ()
		}
		spawnExtra := make(map[string]string, len(mergedExtra)+3)
		for k, v := range mergedExtra {
			spawnExtra[k] = v
		}
		if !hasEnvKeyCI(spawnExtra, "AGENT_DECK_HOOK_COORD_FILE") {
			if coordPath := m.resolveTranslatedHookCoordFile(spec, env); coordPath != "" {
				spawnExtra["AGENT_DECK_HOOK_COORD_FILE"] = coordPath
			}
		}
		// 仅在真正启动且启用了会话级 Shell Integration 的交互式终端时单次生成种子，
		// 杜绝构造 Options 时重复生成或向非交互进程泄露种子文件路径。
		if withHistorySeed && siInjected {
			if seedPath, seedExtra := m.prepareHistorySeedEnvForPane(pane, shellFamily, spec.IsWSL, histRing); len(seedExtra) > 0 {
				pane.setActiveSeedPath(seedPath)
				for k, v := range seedExtra {
					if strings.EqualFold(k, "WSLENV") && spawnExtra["WSLENV"] != "" {
						spawnExtra["WSLENV"] = spawnExtra["WSLENV"] + ":" + v
					} else {
						spawnExtra[k] = v
					}
				}
			}
		}
		merged := termkit.InjectTerminalSessionEnv(base, paneID, prof.ID, spawnExtra)
		if launchOpts.SanitizeEnv {
			merged, _ = termkit.SanitizeLaunchEnv(merged, launchOpts.SanitizeAgentID)
		}
		return merged
	}
	baseEnvBuilder := func() []string { return buildEnv(false) }
	spawnEnvBuilder := func() []string { return buildEnv(true) }
	if len(extraEnv) > 0 || len(hookExtra) > 0 {
		specExtra := make(map[string]string, len(extraEnv)+len(hookExtra))
		for k, v := range extraEnv {
			specExtra[k] = v
		}
		for k, v := range hookExtra {
			specExtra[k] = v
		}
		spec.Env = mergeTerminalExtraEnv(spec.Env, specExtra, spec.IsWSL)
		pane.Spec = spec
	}

	if m.isDemo() || m.disableDesktop() {
		pane.DemoLines = buildDemoTerminalLines(prof, spec, command)
		return pane, nil
	}

	sniffer := termkit.NewTerminalStreamSniffer(termkit.StreamCallbacks{
		OnNotify: func(title, body string) {
			m.updateUI(func() {
				if !m.isCurrentTerminalPane(sessID, pane) {
					return
				}
				m.onTerminalPaneNotify(sessID, title, body)
				m.bumpSessionsAndChrome()
			})
		},
		OnProgress: func(rep termkit.ProgressReport) {
			m.updateUI(func() {
				if !m.isCurrentTerminalPaneAllowExited(sessID, pane) {
					return
				}
				pane.Progress = rep
				m.syncTaskbarProgress()
				m.bumpSidebar()
				m.bumpMain()
			})
		},
		OnProgramStatus: func(rep termkit.ProgramStatusReport) {
			m.updateUI(func() {
				if !m.isCurrentTerminalPane(sessID, pane) {
					return
				}
				m.onTerminalPaneProgramStatus(sessID, pane, rep)
				m.bumpSidebar()
				m.bumpMain()
			})
		},
		OnPromptStart: func() {
			pane.psPromptReady.Store(false)
		},
		OnCommandStart: func() {
			if pane.shellIntegrationPS {
				pane.psPromptReady.Store(true)
			}
		},
		OnCommandExec: func() {
			pane.psPromptReady.Store(false)
		},
		OnCommandEnd: func(exitCode int, hasCode bool) {
			pane.psPromptReady.Store(false)
			if !hasCode {
				return
			}
			m.updateUI(func() {
				if !m.isCurrentTerminalPaneAllowExited(sessID, pane) {
					return
				}
				pane.LastCmdExit = exitCode
				pane.HasLastCmdExit = true
				m.bumpSidebar()
				m.bumpMain()
			})
		},
		OnCommandRecorded: func(mark termkit.CommandMark) {
			m.recordTerminalCommandToStore(pane, mark)
		},
		OnCWD: func(path string) {
			clean := strings.TrimSpace(path)
			if clean == "" {
				return
			}
			pane.historyDir.Store(&clean)
			m.updateUI(func() {
				if !m.isCurrentTerminalPaneAllowExited(sessID, pane) {
					return
				}
				pane.WorkDir = clean
				m.bumpSidebar()
				m.bumpMain()
				m.bumpQuake()
				m.bumpTearout()
			})
		},
		OnMissingCommand: func(cmd string) {
			missing := strings.TrimSpace(cmd)
			if missing == "" {
				return
			}
			m.updateUI(func() {
				if !m.isCurrentTerminalPaneAllowExited(sessID, pane) {
					return
				}
				m.toastSpec(host.ToastSpec{
					ID:          "term-missing-cmd-" + strings.ToLower(missing),
					Title:       i18n.Tf("t_term_act_quickfix_hint", i18n.Args{"cmd": missing}),
					Description: missing,
					Kind:        "warning",
					Timeout:     6000 * time.Millisecond,
					Action:      i18n.T("t_nav_module_env"),
					OnAction: func() {
						if envPort, ok := host.UseService[host.EnvDoctorPort](m.host); ok && envPort != nil {
							envPort.OpenVersionsForRuntime(missing)
							return
						}
						if m.host != nil {
							m.host.Navigate(host.ModuleEnv, nil)
						}
					},
				})
			})
		},
	})
	sniffer.SetCommandHistory(histRing)
	pane.ScrollbarTracker = termkit.NewScrollbarTracker()
	sniffer.SetScrollbarTracker(pane.ScrollbarTracker)
	pane.Sniffer = sniffer

	lightTh, darkTh := m.resolveTerminalThemes()
	opts := terminal.Options{
		Command:          launchCmd,
		Dir:              spec.Dir,
		Env:              baseEnvBuilder(),
		Font:             m.resolveTerminalFont(),
		Theme:            lightTh,
		DarkTheme:        darkTh,
		Cursor:           m.resolveTerminalCursorStyle(),
		NoBlink:          tc.CursorNoBlink,
		Scrollback:       termkit.ResolveScrollbackBytes(tc.ScrollbackMB, m.totalTerminalPaneCount()+1),
		Padding:          m.resolveTerminalPadding(),
		PaddingColor:     terminal.PaddingExtend,
		MinimumContrast:  m.resolveTerminalContrast(),
		CopyOnSelect:     m.resolveTerminalCopyOnSelect(),
		RightClick:       m.resolveTerminalRightClick(),
		ClipboardRead:    m.resolveTerminalClipboardRead(),
		NoClipboardWrite: tc.DisableClipboardWrite,
		ShellIntegration: tc.ShellIntegrationEnabled(),
		ScrollMultiplier: termtheme.ResolveScrollMultiplier(tc),
		Transparent:      m.shouldUseTransparentTerminal(),
		OnZoom: func(z terminal.Zoom) bool {
			m.updateUI(func() {
				m.updateCfg(func(ac *appcfg.Config) {
					if z.Reset {
						ac.Terminal.FontSize = appcfg.DefaultTerminalFontSize
						return
					}
					next := ac.Terminal.FontSize + float32(z.Steps)*0.5
					if next < 10 {
						next = 10
					} else if next > 24 {
						next = 24
					}
					ac.Terminal.FontSize = next
				})
				m.ApplyTerminalFontToAll()
				m.saveTerminalConfigAndNotify("terminal_appearance")
			})
			return true
		},
		OnTitle: func(title string) {
			t := strings.TrimSpace(title)
			if t == "" {
				return
			}
			m.updateUI(func() {
				if !m.isCurrentTerminalPane(sessID, pane) {
					return
				}
				pane.Title = t
				m.onTerminalPaneTitle(sessID, t)
				m.bumpSidebar()
				m.bumpMain()
				m.bumpQuake()
				m.bumpTearout()
			})
		},
		OnBell: func() {
			m.updateUI(func() {
				if !m.isCurrentTerminalPane(sessID, pane) {
					return
				}
				if m.cfg().Terminal.BellVisualFlash {
					until := time.Now().Add(220 * time.Millisecond)
					pane.BellFlashUntil = until
					m.recordVisualBellFlash(until)
				}
				m.onTerminalPaneBell(sessID, i18n.T("t_termcmd_radar_bell_reason"))
				m.bumpSessionsAndChrome()
			})
		},
		OnNotify: func(title, body string) {
			m.updateUI(func() {
				if !m.isCurrentTerminalPane(sessID, pane) {
					return
				}
				m.onTerminalPaneNotify(sessID, title, body)
				m.bumpSessionsAndChrome()
			})
		},
		OnExit: func(code int) {
			m.updateUI(func() {
				if !m.isCurrentTerminalPaneAllowExited(sessID, pane) {
					return
				}
				m.handlePaneProcessExit(sessID, pane, code)
				m.bumpSessionsAndChrome()
				m.bumpCmd()
			})
		},
		OnCopy: func(_ string, by terminal.CopySource) {
			if by == terminal.CopyUser {
				m.toast(i18n.T("t_terminal_toast_copied_selection"), "", "info")
			}
		},
		OnPaste: func(d transfer.Data) bool {
			return m.handleTerminalOnPaste(sessID, pane, d)
		},
		OnDrop: func(files []string) bool {
			if len(files) == 0 || pane.Term == nil {
				return false
			}
			if m.warnCMDPathPaste(files, pane.Spec) {
				return true
			}
			if formatted := termkit.FormatPathsForLaunchSpec(files, pane.Spec); formatted != "" {
				pane.Term.Paste(formatted)
				return true
			}
			return false
		},
		OnSearch: func(st terminal.SearchStatus) {
			pane.setSearchStatus(st)
			if s, _ := m.findSessionByIDAny(sessID); s != nil && s.ActivePaneID == pane.ID {
				s.searchStatusSignal().Set(st)
			}
		},
		OnHoverLink: func(link string, _ bool, _ ui.Rect) {
			pane.hoverLinkSignal().Set(link)
		},
		OpenLink: func(link string) bool {
			return m.handleTerminalLinkOpen(pane, link)
		},
		OnScroll: func(rows int) bool {
			pane.ScrollbarTracker.ObserveWheelScroll(rows)
			return false
		},
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			termtheme.ObserveTerminalKeyForScrollbar(pane.ScrollbarTracker, pane.Term, mods, key)
			return m.handleTerminalPaneKey(sessID, pane.ID, mods, key)
		},
	}

	closeMode := tc.NormalizedCloseOnExit()
	attachTerminalManagedConn(&opts, pane, managedConnConfig{
		Command:          launchCmd,
		Dir:              spec.Dir,
		EnvBuilder:       spawnEnvBuilder,
		DisableKeepAlive: closeMode == "always",
		Sniffer:          sniffer,
		OnProcessExit: func(code int) {
			m.updateUI(func() {
				if !m.isCurrentTerminalPaneAllowExited(sessID, pane) {
					return
				}
				m.handlePaneProcessExit(sessID, pane, code)
				m.bumpSessionsAndChrome()
				m.bumpCmd()
			})
		},
		FormatExitBanner: func(code int) string {
			if code == 0 {
				return "\r\n\x1b[32m" + i18n.Tf("t_term_exit_banner_ok", i18n.Args{"code": code}) + "\x1b[m\r\n"
			}
			return "\r\n\x1b[31m" + i18n.Tf("t_term_exit_banner_err", i18n.Args{"code": code}) + "\x1b[m\r\n"
		},
		OnReadOnlyBlocked: func() {
			m.updateUI(func() {
				now := time.Now()
				if now.Sub(m.readOnlyToastAt) < 1500*time.Millisecond {
					return
				}
				m.readOnlyToastAt = now
				m.toast(i18n.T("t_term_badge_readonly"), i18n.T("t_term_act_readonly_blocked"), "warning")
			})
		},
		BroadcastTargets: func() []*termkit.ReconnectableConn {
			return m.broadcastConnsForSession(sessID, pane.ID)
		},
		PreviewWriteCounter: &m.previewWriteSeq,
		OnInputWrite: func(b []byte, rootPID int) {
			if pane.cmdTracker == nil || pane.Elevated || len(b) == 0 {
				return
			}
			if termkit.ProcessHasActiveChild(rootPID) {
				pane.cmdTracker.Reset()
				return
			}
			for _, cmd := range pane.cmdTracker.Feed(b) {
				if mark, ok := pane.HistoryRing.RecordExplicitCommand(cmd, nil); ok {
					m.recordTerminalCommandToStore(pane, mark)
				}
			}
		},
	})

	term, err := terminal.New(opts)
	if err != nil {
		if opts.Conn != nil {
			_ = opts.Conn.Close()
		}
		m.ws.LibErr = err.Error()
		pane.Running = false
		pane.Exited = true
		pane.ExitCode = -1
		pane.ErrorMsg = err.Error()
		return pane, i18n.NewError("t_terminal_err_launch_embedded", "Failed to launch embedded native terminal", nil, err)
	}
	m.ws.LibErr = ""
	pane.Term = term
	if opts.ResizeByConn && pane.Conn != nil {
		pane.Conn.SetFrontendResizer(term)
	}
	if len(initialFeed) > 0 {
		pane.ScrollbarTracker.FeedBytes(initialFeed)
		term.Feed(initialFeed)
	}
	return pane, nil
}

func (m *Module) warnCMDPathPaste(files []string, spec termkit.LaunchSpec) bool {
	if !termkit.NeedsCMDPathPasteWarning(files, spec) {
		return false
	}
	if m.host != nil {
		raw := strings.Join(files, "\r\n")
		m.host.Toast(host.ToastSpec{
			Title: i18n.T("t_terminal_cmd_path_title"), Description: i18n.T("t_terminal_cmd_path_desc"),
			Kind: "warning", Action: i18n.T("t_terminal_copy_original_paths"),
			OnAction: func() { m.host.CopyToClipboard(raw) },
		})
	}
	return true
}

func (m *Module) handleTerminalOnPaste(sessID string, pane *terminalPane, d transfer.Data) bool {
	if pane == nil {
		return false
	}
	files, _ := d.Files()
	txt, txtErr := d.Read(transfer.Text)
	kittyMode := pane.kittyPasteMode.Load()
	// 仅在非 Kitty 5522 模式下将文件列表转为目标 Shell 转义路径文本；
	// Kitty 5522 模式下保留原始多格式 transfer.Data（含 text/uri-list 与 text/plain）直通给终端应用。
	if !kittyMode && len(files) > 0 && pane.Term != nil && (txtErr != nil || len(txt) == 0 || termkit.ClipboardTextMatchesFiles(string(txt), files)) {
		if m.warnCMDPathPaste(files, pane.Spec) {
			return true
		}
		if formatted := termkit.FormatPathsForLaunchSpec(files, pane.Spec); formatted != "" {
			pane.Term.Paste(formatted)
			return true
		}
	}
	if txtErr == nil && len(txt) > 0 {
		return m.handleTerminalPanePaste(sessID, pane, txt, d)
	}
	if !kittyMode && pane.Term != nil {
		if pngBytes, err := d.Read(transfer.PNG); err == nil && termkit.IsValidPNG(pngBytes) {
			return m.pasteTerminalClipboardImageTemp(pane, pngBytes)
		}
		if !m.disableDesktop() {
			if payload, ok := termkit.ReadNativeClipboardImage(); ok {
				if pngBytes, okPNG := termkit.ClipboardImagePayloadToPNG(payload); okPNG {
					return m.pasteTerminalClipboardImageTemp(pane, pngBytes)
				}
			}
		}
	}
	return false
}

func (m *Module) handleTerminalPanePaste(sessID string, pane *terminalPane, rawBytes []byte, clipboard ...transfer.Data) bool {
	if pane == nil || len(rawBytes) == 0 {
		return false
	}
	tc := m.cfg().Terminal
	policy := termkit.PastePolicy{
		TrimPaste:      tc.TrimPasteEnabled(),
		MultiLineWarn:  tc.NormalizedMultiLinePasteWarn(),
		LargePasteWarn: tc.LargePasteWarnEnabled(),
	}
	raw := string(rawBytes)
	kittyMode := pane.kittyPasteMode.Load()
	bracketed := pane.bracketedMode.Load() || kittyMode
	dec := termkit.EvaluatePasteSafety(raw, bracketed, policy)
	if dec.HasUnsafeControl {
		m.toast(i18n.T("t_term_paste_confirm_title"), i18n.T("t_term_paste_stripped_notice"), "info")
	}
	if dec.NeedsConfirm {
		m.openPasteConfirmModal(sessID, pane.ID, dec)
		if kittyMode && !dec.HasUnsafeControl && len(clipboard) > 0 {
			snapshot, err := clipboard[0].Materialize(clipboard[0].Formats())
			if err != nil {
				m.closePasteConfirmModal()
				m.toast(i18n.T("t_term_paste_confirm_title"), err.Error(), "error")
				return true
			}
			m.ws.PasteConfirm.ClipboardData = snapshot
		}
		return true
	}
	if dec.Text == "" {
		return true
	}
	if kittyMode {
		if dec.HasUnsafeControl && pane.Term != nil {
			pane.Term.Paste(dec.Text)
			return true
		}
		return false
	}
	wire := termkit.NormalizePasteForTerminalInput(dec.Text)
	if wire == "" {
		return true
	}
	if wire != raw && pane.Term != nil {
		pane.Term.Paste(wire)
		return true
	}
	return false
}

func (m *Module) terminalClipboardTempBaseDir() string {
	if m.host != nil {
		if d := strings.TrimSpace(m.host.DataDir()); d != "" {
			return filepath.Join(d, "tmp")
		}
	}
	return ""
}

func (m *Module) pasteTerminalClipboardImageTemp(pane *terminalPane, pngBytes []byte) bool {
	if pane == nil || pane.Term == nil || !termkit.IsValidPNG(pngBytes) {
		return false
	}
	if pane.ReadOnly {
		return true
	}
	payload := append([]byte(nil), pngBytes...)
	baseDir := m.terminalClipboardTempBaseDir()
	finish := func(savedPath string, err error) {
		if err != nil {
			m.toast(i18n.T("t_term_toast_paste_image_failed"), err.Error(), "error")
			return
		}
		if pane.Term == nil || pane.Exited || pane.ReadOnly {
			return
		}
		if m.warnCMDPathPaste([]string{savedPath}, pane.Spec) {
			return
		}
		if formatted := termkit.FormatPathsForLaunchSpec([]string{savedPath}, pane.Spec); formatted != "" {
			pane.Term.Paste(formatted)
			m.toast(i18n.T("t_term_toast_pasted_image_path"), filepath.Base(savedPath), "info")
		}
	}
	if m.disableDesktop() {
		savedPath, err := termkit.SaveClipboardImageToTemp(baseDir, payload, time.Now())
		finish(savedPath, err)
		return true
	}
	go func() {
		savedPath, err := termkit.SaveClipboardImageToTemp(baseDir, payload, time.Now())
		m.updateUI(func() { finish(savedPath, err) })
	}()
	return true
}

func (m *Module) pasteTerminalClipboardImageChoosePath(pane *terminalPane) {
	if pane == nil || pane.ReadOnly {
		return
	}
	var data transfer.Data
	if c := ui.Current(); c != nil {
		data = c.Clipboard().Data(transfer.PNG)
	} else if !m.disableDesktop() {
		data, _ = mygo.Clipboard.Read(transfer.PNG)
	}
	pngBytes, _ := data.Read(transfer.PNG)
	if !termkit.IsValidPNG(pngBytes) && !m.disableDesktop() {
		if payload, ok := termkit.ReadNativeClipboardImage(); ok {
			if converted, okPNG := termkit.ClipboardImagePayloadToPNG(payload); okPNG {
				pngBytes = converted
			}
		}
	}
	if !termkit.IsValidPNG(pngBytes) {
		m.toast(i18n.T("t_term_toast_clipboard_no_image"), "", "info")
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), termkit.DefaultClipboardImageFilename(time.Now()), "info")
		return
	}
	if m.disableDesktop() {
		return
	}
	defaultDir := termkit.ResolveDialogDefaultDirForTerminal(pane.currentDir(), pane.Spec.IsWSL, pane.Spec.Distro)
	defaultName := termkit.DefaultClipboardImageFilename(time.Now())
	defaultPath := defaultName
	if defaultDir != "" {
		defaultPath = filepath.Join(defaultDir, defaultName)
	}
	payload := append([]byte(nil), pngBytes...)
	var win *mygo.Window
	if m.host != nil {
		win = m.host.Window()
	}
	title := i18n.T("t_term_dialog_save_clipboard_image")
	go func() {
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:            win,
			Title:             title,
			DefaultPath:       defaultPath,
			Filters:           []mygo.FileFilter{{Name: "PNG", Extensions: []string{"png"}}},
			CreateDirectories: true,
		})
		if err != nil || strings.TrimSpace(dst) == "" {
			return
		}
		cleanDst := filepath.Clean(strings.TrimSpace(dst))
		if filepath.Ext(cleanDst) == "" {
			cleanDst += ".png"
		}
		saveErr := termkit.SaveClipboardImageAtomic(cleanDst, payload)
		m.updateUI(func() {
			if saveErr != nil {
				m.toast(i18n.T("t_term_toast_paste_image_failed"), saveErr.Error(), "error")
				return
			}
			if pane.ReadOnly {
				return
			}
			if !m.warnCMDPathPaste([]string{cleanDst}, pane.Spec) {
				if formatted := termkit.FormatPathsForLaunchSpec([]string{cleanDst}, pane.Spec); formatted != "" && pane.Term != nil {
					pane.Term.Paste(formatted)
					pane.requestFocus()
				}
			}
			m.toast(i18n.T("t_term_toast_pasted_image_path"), filepath.Base(cleanDst), "success")
		})
	}()
}

func (m *Module) handlePaneProcessExit(sessID string, pane *terminalPane, code int) {
	if pane == nil || pane.Exited {
		return
	}
	pane.Running = false
	pane.Exited = true
	pane.ExitCode = code
	pane.Progress = termkit.ProgressReport{}
	m.syncTaskbarProgress()

	sess, isService := m.findSessionByIDAny(sessID)
	closeMode := m.cfg().Terminal.NormalizedCloseOnExit()
	if !isService && sess != nil && !pane.IsDebugTap {
		switch closeMode {
		case "always":
			m.CloseNativeTerminalPane(sessID, pane.ID)
			return
		case "graceful", "automatic":
			if code == 0 {
				m.CloseNativeTerminalPane(sessID, pane.ID)
				return
			}
		}
	}
	m.onTerminalPaneExit(sessID, code)
	m.syncTickHints()
}

func (m *Module) broadcastConnsForSession(sessID, excludePaneID string) []*termkit.ReconnectableConn {
	m.broadcastMu.RLock()
	defer m.broadcastMu.RUnlock()
	sess, _ := m.findSessionByIDAny(sessID)
	if sess == nil || !sess.Broadcast {
		return nil
	}
	out := make([]*termkit.ReconnectableConn, 0, len(sess.Panes))
	for id, p := range sess.Panes {
		if id == excludePaneID || p == nil || p.IsDebugTap || p.Conn == nil || p.ReadOnly || p.Exited {
			continue
		}
		out = append(out, p.Conn)
	}
	return out
}

func (m *Module) findSessionByIDAny(sessID string) (*terminalSession, bool) {
	if sessID == "" {
		return nil, false
	}
	if s := m.findTerminalSession(sessID); s != nil {
		return s, false
	}
	if s := m.findServiceSessionByID(sessID); s != nil {
		return s, true
	}
	if m.ws.Quake.Session != nil && m.ws.Quake.Session.ID == sessID {
		return m.ws.Quake.Session, false
	}
	if entry := m.ws.TearOutWindows[sessID]; entry != nil && entry.Session != nil {
		return entry.Session, false
	}
	return nil, false
}

func (m *Module) findPaneAcrossAllSessions(sessID, paneID string) *terminalPane {
	if sess, _ := m.findSessionByIDAny(sessID); sess != nil {
		if p := sess.Panes[paneID]; p != nil {
			return p
		}
	}
	for _, s := range m.allManagedTerminalSessions() {
		if s == nil {
			continue
		}
		if p := s.Panes[paneID]; p != nil {
			return p
		}
	}
	return nil
}

// isCurrentTerminalPane 仅在 UI 线程检查，拒绝已移除、重启或退出实例的迟到回调。
func (m *Module) isCurrentTerminalPane(sessID string, pane *terminalPane) bool {
	sess, _ := m.findSessionByIDAny(sessID)
	return sess != nil && pane != nil && sess.Panes[pane.ID] == pane && pane.Running && !pane.Exited
}

func (m *Module) isCurrentTerminalPaneAllowExited(sessID string, pane *terminalPane) bool {
	sess, _ := m.findSessionByIDAny(sessID)
	return sess != nil && pane != nil && sess.Panes[pane.ID] == pane
}

func buildDemoTerminalLines(prof termkit.Profile, spec termkit.LaunchSpec, command string) []string {
	lines := []string{
		fmt.Sprintf("AgentDeck Native Terminal · %s (%s)", prof.Name, strings.Join(spec.Command, " ")),
		i18n.Tf("t_terminal_demo_workdir", i18n.Args{"dir": firstNonEmpty(spec.DisplayDir, "~")}),
	}
	if strings.TrimSpace(command) != "" {
		lines = append(lines, "$ "+command)
		lines = append(lines, i18n.T("t_terminal_demo_ready_hint"))
	} else if spec.IsWSL {
		lines = append(lines, "demo@ubuntu:"+firstNonEmpty(spec.DisplayDir, "~")+"$ ")
	} else {
		lines = append(lines, "PS "+firstNonEmpty(spec.DisplayDir, `D:\code\ssx\agent_deck`)+"> ")
	}
	return lines
}

// adaptSplitWorkDirForProfile 在跨环境分屏（如 Windows ⇄ WSL）时自动转换当前工作目录，保持在同一项目目录打开。
func adaptSplitWorkDirForProfile(workDir string, prof termkit.Profile, targetEnv envscan.Environment, srcDistro string) string {
	d := strings.TrimSpace(workDir)
	if d == "" {
		return ""
	}
	targetIsWSL := isWSLTermProfile(prof) || targetEnv.Kind == envscan.KindWSL
	if targetIsWSL {
		if _, unixPath, ok := envscan.ToWSLUnixPath(d); ok {
			return unixPath
		}
		if strings.HasPrefix(d, "/") {
			return d
		}
		if wslDir, ok := termkit.WindowsToWSLPath(d); ok {
			return wslDir
		}
		return d
	}
	if _, unixPath, ok := envscan.ToWSLUnixPath(d); ok {
		if win, ok := termkit.WSLToWindowsPath(unixPath); ok {
			return win
		}
		return d
	}
	if strings.HasPrefix(d, "/") {
		if win, ok := termkit.WSLToWindowsPath(d); ok {
			return win
		}
		distro := strings.TrimSpace(srcDistro)
		if distro != "" && !strings.ContainsAny(distro, `/\`) {
			return `\\wsl.localhost\` + distro + strings.ReplaceAll(d, "/", `\`)
		}
	}
	return d
}

// SplitActiveTerminalPane 按左右或上下方向拆分当前会话中的活跃窗格
func (m *Module) SplitActiveTerminalPane(axis termkit.SplitAxis, profileID string) error {
	sess := m.activeTerminalSession()
	if sess == nil {
		_, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{ProfileID: profileID})
		return err
	}
	cur := sess.activePane()
	if cur == nil {
		return i18n.NewError("t_terminal_err_no_pane_to_split", "No active terminal pane to split", nil, nil)
	}

	prof := cur.Profile
	if profileID != "" {
		if found, ok := m.findTerminalProfile(profileID); ok {
			prof = found
		}
	}
	env := cur.Env
	if prof.ID != cur.Profile.ID {
		env = m.findEnvForProfile(prof, prof.Distro)
	}
	targetDir := adaptSplitWorkDirForProfile(cur.currentDir(), prof, env, firstNonEmpty(cur.Profile.Distro, cur.Env.Distro))

	newPane, err := m.createTerminalPane(sess.ID, prof, targetDir, "", env, "")
	if err != nil {
		return err
	}
	if !sess.Root.SplitPane(cur.ID, newPane.ID, axis) {
		if newPane.Term != nil {
			_ = newPane.Term.Close()
		}
		return i18n.NewError("t_terminal_err_split_layout_failed", "Failed to split terminal layout", nil, nil)
	}
	sess.Panes[newPane.ID] = newPane
	sess.ActivePaneID = newPane.ID
	sess.LastActiveAt = time.Now()
	m.syncSessionSearchToActivePane(sess)
	newPane.requestFocus()
	m.syncTickHints()
	return nil
}

// CloseNativeTerminalPane 关闭指定原生终端窗格；若为会话最后一个窗格则先完整归档再关闭会话
func (m *Module) CloseNativeTerminalPane(sessID, paneID string) {
	sess, isService := m.findSessionByIDAny(sessID)
	if sess == nil {
		return
	}
	if isService {
		m.CloseServiceSession(sessID)
		return
	}
	if m.ws.Quake.Session == sess && (sess.paneCount() <= 1 || len(sess.Panes) <= 1) {
		m.closeQuakeWindow()
		return
	}
	if _, exists := sess.Panes[paneID]; exists && (sess.paneCount() <= 1 || len(sess.Panes) <= 1) {
		m.CloseTerminalSession(sessID)
		return
	}
	parentAxis := findParentSplitAxis(sess.Root, paneID)
	if pane := sess.Panes[paneID]; pane != nil {
		if !pane.IsDebugTap {
			m.pushClosedPane(sess, pane, parentAxis)
		}
		m.detachDebugTapForPane(sess, pane)
		pane.cleanupActiveSeedFile()
		if pane.Term != nil {
			_ = pane.Term.Close()
			pane.Term = nil
		}
		if pane.DebugTapPipe != nil {
			_ = pane.DebugTapPipe.Close()
			pane.DebugTapPipe = nil
		}
		delete(sess.Panes, paneID)
	}
	if sess.ZoomedPaneID == paneID {
		sess.ZoomedPaneID = ""
	}
	nextRoot, _ := termkit.RemovePane(sess.Root, paneID)
	sess.Root = nextRoot
	if sess.Root == nil || sess.Root.PaneCount() == 0 {
		m.CloseTerminalSession(sessID)
		return
	}
	if sess.ActivePaneID == paneID {
		ids := sess.Root.PaneIDs()
		if len(ids) > 0 {
			sess.ActivePaneID = ids[0]
			m.syncSessionSearchToActivePane(sess)
			if p := sess.Panes[sess.ActivePaneID]; p != nil {
				p.requestFocus()
			}
		}
	}
	m.syncTaskbarProgress()
	m.syncTickHints()
}

// CloseTerminalSession 关闭整条垂直终端会话并回收所有子窗格 ConPTY 进程
func (m *Module) CloseTerminalSession(sessID string) {
	m.cancelAgentTurnSettlement(sessID)
	if entry := m.ws.TearOutWindows[sessID]; entry != nil {
		delete(m.ws.TearOutWindows, sessID)
		if entry.Window != nil && !entry.Window.IsDestroyed() {
			entry.Closing = true
			entry.Window.Destroy()
		}
		if entry.Session != nil {
			m.pushClosedSession(entry.Session)
			m.stopLocalTermRecording(entry.Session)
			m.autoArchiveBeforeClose(entry.Session)
			for _, p := range entry.Session.Panes {
				if p != nil {
					p.cleanupActiveSeedFile()
					if p.Term != nil {
						_ = p.Term.Close()
						p.Term = nil
					}
					if p.DebugTapPipe != nil {
						_ = p.DebugTapPipe.Close()
						p.DebugTapPipe = nil
					}
				}
			}
		}
		m.syncTaskbarProgress()
		m.syncTickHints()
		return
	}

	idx := -1
	for i, s := range m.ws.Sessions {
		if s.ID == sessID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	sess := m.ws.Sessions[idx]
	m.pushClosedSession(sess)
	m.stopLocalTermRecording(sess)
	m.stopLocalOutputWatch(sess.ID)
	m.autoArchiveBeforeClose(sess)
	for _, p := range sess.Panes {
		if p != nil {
			p.cleanupActiveSeedFile()
			if p.Term != nil {
				_ = p.Term.Close()
				p.Term = nil
			}
			if p.DebugTapPipe != nil {
				_ = p.DebugTapPipe.Close()
				p.DebugTapPipe = nil
			}
		}
	}
	delete(m.ws.SessionWorktrees, sessID)
	m.ws.Sessions = append(m.ws.Sessions[:idx], m.ws.Sessions[idx+1:]...)
	m.onSessionClosedFromGrid(sessID)
	if m.ws.RenamingSessionID == sessID {
		m.ws.RenamingSessionID = ""
		m.ws.RenameDraft = ""
		m.ws.renameSelectedForID = ""
	}
	if m.ws.ActiveSessionID == sessID {
		if len(m.ws.Sessions) == 0 {
			m.ws.ActiveSessionID = ""
		} else {
			if idx >= len(m.ws.Sessions) {
				idx = len(m.ws.Sessions) - 1
			}
			m.ws.ActiveSessionID = m.ws.Sessions[idx].ID
			if ap := m.ws.Sessions[idx].activePane(); ap != nil {
				ap.requestFocus()
			}
		}
	}
	m.syncTaskbarProgress()
	m.syncTickHints()
}

// RestartTerminalPaneInPlace 经 ReconnectableConn.Restart() 原地热换底层 ConPTY，完整保留当前全部滚屏历史输出
func (m *Module) RestartTerminalPaneInPlace(sessID, paneID string) error {
	sess, _ := m.findSessionByIDAny(sessID)
	if sess == nil {
		return i18n.NewError("t_terminal_err_session_not_found", "Terminal session not found", nil, nil)
	}
	pane := sess.Panes[paneID]
	if pane == nil {
		return i18n.NewError("t_terminal_err_pane_not_found", "Terminal pane not found", nil, nil)
	}
	if pane.Conn == nil || pane.IsDebugTap {
		return m.RestartTerminalPane(sessID, paneID)
	}
	if err := pane.Conn.Restart(); err != nil {
		return err
	}
	pane.Running = true
	pane.Exited = false
	pane.ExitCode = 0
	pane.ErrorMsg = ""
	pane.ActivityHint = ""
	pane.Progress = termkit.ProgressReport{}
	sess.RadarRevision++
	sess.RadarHasPreviewSeq = false
	sess.Activity = "idle"
	sess.NeedsAttention = false
	sess.AttentionReason = ""
	sess.AttentionKind = ""
	sess.LastOutputAt = time.Now()
	sess.LastActiveAt = time.Now()
	m.syncTaskbarProgress()
	pane.ViewHandle.Focus()
	m.syncTickHints()
	return nil
}

// RestartTerminalPane 在原窗格原地重启已退出或运行中的终端进程
func (m *Module) RestartTerminalPane(sessID, paneID string) error {
	sess, _ := m.findSessionByIDAny(sessID)
	if sess == nil {
		return i18n.NewError("t_terminal_err_session_not_found", "Terminal session not found", nil, nil)
	}
	old := sess.Panes[paneID]
	if old == nil {
		return i18n.NewError("t_terminal_err_pane_not_found", "Terminal pane not found", nil, nil)
	}
	dir := old.currentDir()
	old.Running = false
	old.Exited = true
	sess.RadarRevision++
	sess.Activity = "exited"
	m.detachDebugTapForPane(sess, old)
	if old.Term != nil {
		_ = old.Term.Close()
		old.Term = nil
	}
	var seedHistory []string
	if !old.Elevated && old.HistoryRing != nil {
		seedHistory = old.HistoryRing.ExportSafeCommands(termkit.MaxWindowCommandHistory)
	}
	fresh, err := m.createTerminalPaneInternal(sess.ID, old.Profile, dir, old.Command, old.Env, old.Title, old.LaunchOpts, old.ExtraEnv, old.ID, nil, seedHistory)
	if err != nil {
		return err
	}
	sess.Panes[old.ID] = fresh
	sess.ActivePaneID = old.ID
	m.syncSessionSearchToActivePane(sess)
	fresh.ActivityHint = ""
	sess.RadarPane = nil
	sess.LastTextHash = 0
	sess.LastTextLen = 0
	sess.LastPreviewSeq = 0
	sess.RadarHasPreviewSeq = false
	sess.LastOutputAt = time.Now()
	sess.Activity = "idle"
	sess.NeedsAttention = false
	sess.AttentionReason = ""
	sess.AttentionKind = ""
	sess.AttentionAt = time.Time{}
	sess.LastAlertSoundAt = time.Time{}
	sess.LastUserInputAt = time.Time{}
	sess.EverWorked = false
	sess.WorkCyclePending = false
	sess.LastActiveAt = time.Now()
	m.syncTaskbarProgress()
	fresh.requestFocus()
	m.syncTickHints()
	return nil
}

// OpenPaneInExternalWT 将当前内嵌终端窗格一键弹出到外部 Windows Terminal（保留实时工作目录、Profile 与 WSL 发行版）
func (m *Module) OpenPaneInExternalWT(sess *terminalSession, pane *terminalPane, splitMode string) error {
	if pane == nil && sess != nil {
		pane = sess.activePane()
	}
	if pane == nil {
		return m.launchExternalTerminal(host.TerminalLaunchRequest{ForceExternal: true})
	}
	title := pane.displayTitle()
	if sess != nil && strings.TrimSpace(sess.CustomTitle) != "" {
		title = sess.CustomTitle
	}
	if m.isDemo() {
		m.toast(i18n.T("t_terminal_toast_demo_pop_wt_title"), fmt.Sprintf("%s · %s", title, firstNonEmpty(pane.currentDir(), "~")), "success")
		return nil
	}
	launcher := m.ws.ExternalLauncher
	if launcher == nil {
		launcher = registry.OpenInExternalWT
	}
	return launcher(registry.ExternalWTOptions{
		Title:       title,
		WorkDir:     pane.currentDir(),
		WTProfile:   pane.Spec.WTProfile,
		ReuseWindow: m.cfg().Terminal.ReuseWTWindow,
		SplitMode:   splitMode,
		IsWSL:       pane.Spec.IsWSL,
		Distro:      pane.Spec.Distro,
		Env:         pane.Env,
	})
}

func (m *Module) findTerminalSession(sessID string) *terminalSession {
	for _, s := range m.ws.Sessions {
		if s.ID == sessID {
			return s
		}
	}
	return nil
}

// SelectTerminalSession 切换到指定垂直侧边栏会话并聚焦其活跃窗格（同时清除该会话的「等你处理」红点）
func (m *Module) SelectTerminalSession(sessID string) {
	sess := m.findTerminalSession(sessID)
	if sess == nil {
		return
	}
	m.materializeLazyTerminalSession(sess)
	m.ws.ActiveSessionID = sess.ID
	sess.LastActiveAt = time.Now()
	m.MarkSessionSeen(sess)
	if m.ws.GridMode {
		m.ensureSessionInGrid(sess.ID)
	}
	if ap := sess.activePane(); ap != nil {
		ap.requestFocus()
	}
}

// TogglePinTerminalSession 置顶或取消置顶某条垂直侧边栏会话
func (m *Module) TogglePinTerminalSession(sessID string) {
	sess := m.findTerminalSession(sessID)
	if sess == nil {
		return
	}
	sess.Pinned = !sess.Pinned
	pinned := make([]*terminalSession, 0, len(m.ws.Sessions))
	normal := make([]*terminalSession, 0, len(m.ws.Sessions))
	for _, s := range m.ws.Sessions {
		if s.Pinned {
			pinned = append(pinned, s)
		} else {
			normal = append(normal, s)
		}
	}
	m.ws.Sessions = append(pinned, normal...)
}

// ToggleTerminalFocusMode 一键进入/退出专注模式（自动收起或恢复主导航栏，最大化终端视野）
func (m *Module) ToggleTerminalFocusMode() {
	if !m.ws.InFocusMode {
		m.ws.PrevSidebarCollapsed = m.cfg().SidebarCollapsed
		m.ws.InFocusMode = true
		m.updateCfg(func(cfg *appcfg.Config) {
			cfg.SidebarCollapsed = true
			cfg.Terminal.FocusMode = true
		})
	} else {
		prev := m.ws.PrevSidebarCollapsed
		m.ws.InFocusMode = false
		m.updateCfg(func(cfg *appcfg.Config) {
			cfg.SidebarCollapsed = prev
			cfg.Terminal.FocusMode = false
		})
	}
	m.saveConfigAsync()
}

// allManagedTerminalSessions 返回全部活跃的 Agent 终端、底部服务终端、Quake 下拉终端与撕离独立窗会话（供外观同步与退出清理统一遍历）
func (m *Module) allManagedTerminalSessions() []*terminalSession {
	out := make([]*terminalSession, 0, len(m.ws.Sessions)+len(m.ws.ServiceSessions)+len(m.ws.TearOutWindows)+1)
	out = append(out, m.ws.Sessions...)
	out = append(out, m.ws.ServiceSessions...)
	if m.ws.Quake.Session != nil {
		out = append(out, m.ws.Quake.Session)
	}
	for _, entry := range m.ws.TearOutWindows {
		if entry != nil && entry.Session != nil {
			out = append(out, entry.Session)
		}
	}
	return out
}

// ApplyTerminalThemeToAll 将当前主题预设实时应用到全部已打开的内嵌终端与服务窗格
func (m *Module) ApplyTerminalThemeToAll() {
	cfg := m.cfg()
	m.lastThemeFP = cfg.Terminal.ThemeFingerprint(cfg.EffectiveThemeBrightness())
	lightTh, darkTh := m.resolveTerminalThemes()
	for _, s := range m.allManagedTerminalSessions() {
		for _, p := range s.Panes {
			if p != nil && p.Term != nil {
				p.Term.SetTheme(lightTh, darkTh)
			}
		}
	}
	m.syncAppearancePreviewTerminal()
}

// ApplyTerminalFontToAll 将当前字体与字号实时应用到全部已打开的内嵌终端与服务窗格
func (m *Module) ApplyTerminalFontToAll() {
	m.lastFontFP = m.cfg().Terminal.FontFingerprint()
	font := m.resolveTerminalFont()
	for _, s := range m.allManagedTerminalSessions() {
		for _, p := range s.Panes {
			if p != nil && p.Term != nil {
				p.Term.SetFont(font)
			}
		}
	}
	m.syncAppearancePreviewTerminal()
}

func (m *Module) handleTerminalPaneKey(sessID, paneID string, mods ui.Modifiers, key ui.Key) bool {
	targetSess, isService := m.findSessionByIDAny(sessID)
	var sess *terminalSession
	if !isService {
		sess = targetSess
	}
	var targetPane *terminalPane
	if targetSess != nil {
		targetPane = targetSess.Panes[paneID]
		if targetPane == nil {
			targetPane = targetSess.activePane()
		}
	}

	// 已退出保活窗格：Enter 原地热重连保留全部输出，Ctrl+D 关闭窗格
	if targetPane != nil && targetPane.Exited && targetPane.Conn != nil && !targetPane.IsDebugTap {
		if mods == 0 && key == ui.KeyEnter {
			if err := m.RestartTerminalPaneInPlace(sessID, targetPane.ID); err != nil {
				m.toast(i18n.T("t_terminal_toast_restart_failed"), i18n.FormatError(err), "error")
			}
			m.bumpSessionsAndChrome()
			return true
		}
		if mods == ui.Ctrl && key == ui.KeyD {
			m.CloseNativeTerminalPane(sessID, targetPane.ID)
			m.bumpSessionsAndChrome()
			return true
		}
	}

	bindings := m.cfg().Terminal.Keybindings
	if chordStr, ok := termtheme.FormatUIKeyChord(mods, key); ok {
		if ch, ok2 := termkit.ParseKeyChord(chordStr); ok2 && termkit.IsKeyUnbound(bindings, ch) {
			return false
		}
	}
	if kb, ok := termtheme.MatchCustomKeybinding(mods, key, bindings); ok {
		if strings.EqualFold(strings.TrimSpace(kb.Action), termkit.KeyActionUnbound) {
			return false
		}
		if m.executeCustomTerminalKeybinding(kb, sess, targetSess, targetPane, paneID, isService) {
			act := strings.TrimSpace(kb.Action)
			if !strings.EqualFold(act, termkit.KeyActionSearch) && !strings.EqualFold(act, termkit.KeyActionSearchCommandHistory) {
				m.bumpSessionsAndChrome()
				m.bumpCmd()
			}
			return true
		}
	}

	if mods == ui.Alt && key == ui.KeyN {
		if m.JumpToNextAttentionTerminal() {
			m.bumpSessionsAndChrome()
			return true
		}
	}
	if mods == ui.Alt && key == ui.KeyG {
		m.ToggleTerminalGridMode()
		m.bumpSidebar()
		m.bumpMain()
		return true
	}
	if mods == ui.Ctrl && key == ui.KeyBackquote {
		m.ToggleServiceDrawer()
		m.bumpServicesAndChrome()
		return true
	}
	if mods == (ui.Ctrl|ui.Shift) && key == ui.KeyB {
		m.OpenNewTaskModal(m.activeTerminalProjectID(), true)
		m.bumpModal()
		return true
	}

	if sess == nil {
		return false
	}
	if mods == ui.Ctrl && key == ui.KeyTab {
		m.openMRUSwitcher(1)
		m.bumpModal()
		return true
	}
	if mods == (ui.Ctrl|ui.Shift) && key == ui.KeyTab {
		m.openMRUSwitcher(-1)
		m.bumpModal()
		return true
	}
	if mods == ui.Ctrl && key == ui.KeyF {
		m.openSessionSearch(sess)
		return true
	}
	if mods == (ui.Ctrl|ui.Shift) && key == ui.KeyH {
		m.OpenCommandHistoryModal(sess, targetPane)
		return true
	}
	if mods == 0 && key == ui.KeyEscape && sess.SearchOpen {
		m.closeSessionSearch(sess)
		return true
	}
	if mods == (ui.Alt|ui.Shift) && key == ui.KeyEqual {
		if err := m.SplitActiveTerminalPane(termkit.SplitHorizontal, ""); err != nil {
			m.toast(i18n.T("t_terminal_toast_split_h_failed"), i18n.FormatError(err), "error")
		}
		m.bumpSessionsAndChrome()
		return true
	}
	if mods == (ui.Alt|ui.Shift) && key == ui.KeyMinus {
		if err := m.SplitActiveTerminalPane(termkit.SplitVertical, ""); err != nil {
			m.toast(i18n.T("t_terminal_toast_split_v_failed"), i18n.FormatError(err), "error")
		}
		m.bumpSessionsAndChrome()
		return true
	}
	if mods == (ui.Ctrl|ui.Shift) && key == ui.KeyW {
		m.CloseNativeTerminalPane(sessID, paneID)
		m.bumpSessionsAndChrome()
		return true
	}
	if mods == (ui.Ctrl|ui.Shift) && key == ui.KeyT {
		if !m.RestoreLastClosedTerminal() {
			if _, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{ProjectID: sess.ProjectID}); err != nil {
				m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.FormatError(err), "error")
			}
		}
		m.bumpSessionsAndChrome()
		return true
	}
	if mods == ui.Ctrl && (key == ui.KeyUp || key == ui.KeyDown) && targetPane != nil && targetPane.Term != nil {
		dir := 1
		if key == ui.KeyUp {
			dir = -1
		}
		if targetPane.Term.JumpPrompt(dir) {
			return true
		}
	}
	if mods == ui.Alt && sess.paneCount() > 1 {
		switch key {
		case ui.KeyLeft:
			if m.MoveFocusInSession(sess, termkit.FocusLeft) {
				m.bumpMain()
				m.bumpQuake()
				m.bumpTearout()
				return true
			}
		case ui.KeyRight:
			if m.MoveFocusInSession(sess, termkit.FocusRight) {
				m.bumpMain()
				m.bumpQuake()
				m.bumpTearout()
				return true
			}
		case ui.KeyUp:
			if m.MoveFocusInSession(sess, termkit.FocusUp) {
				m.bumpMain()
				m.bumpQuake()
				m.bumpTearout()
				return true
			}
		case ui.KeyDown:
			if m.MoveFocusInSession(sess, termkit.FocusDown) {
				m.bumpMain()
				m.bumpQuake()
				m.bumpTearout()
				return true
			}
		}
	}
	sess.LastUserInputAt = time.Now()
	m.MarkSessionSeen(sess)
	return false
}

func (m *Module) handleTerminalLinkOpen(pane *terminalPane, raw string) bool {
	link := strings.TrimSpace(raw)
	if link == "" {
		return false
	}
	validateTarget := raw
	isSourceLineJump := false
	if !strings.Contains(link, "://") && !strings.HasPrefix(strings.ToLower(link), "mailto:") && !strings.ContainsAny(raw, "\x00\x1b\r\n") {
		if pathPart, line, _ := termkit.ParsePathLineCol(link); pathPart != "" && line > 0 {
			validateTarget = pathPart
			isSourceLineJump = true
		}
	}
	val := termkit.ValidateTerminalLink(validateTarget, m.cfg().Terminal.EffectiveSafeURISchemes(), "")
	if isSourceLineJump {
		val.Raw = raw
		val.Normalized = link
	}
	switch val.Risk {
	case termkit.LinkBlocked:
		target := firstNonEmpty(val.Normalized, link)
		if val.ReasonCode == "remote_unc" {
			m.toast(i18n.T("t_term_link_confirm_title"), i18n.Tf("t_term_link_blocked_unc", i18n.Args{"target": target}), "warning")
		} else {
			m.toast(i18n.T("t_term_link_confirm_title"), i18n.T("t_term_link_blocked_unsafe"), "warning")
		}
		return true
	case termkit.LinkNeedsConfirm:
		m.openLinkConfirmModal(pane, val)
		return true
	default:
		if !val.IsLocalPath {
			if val.IDNWarning != "" {
				m.openLinkConfirmModal(pane, val)
				return true
			}
			return false
		}
		return m.openLocalTerminalLink(pane, firstNonEmpty(val.Normalized, link))
	}
}

func (m *Module) openValidatedTerminalLink(pane *terminalPane, val termkit.LinkValidation) {
	target := firstNonEmpty(val.Normalized, val.Raw)
	if strings.TrimSpace(target) == "" {
		return
	}
	if val.IsLocalPath {
		if !m.openLocalTerminalLink(pane, target) && !m.disableDesktop() {
			_ = mygo.Shell.OpenPath(target)
		}
		return
	}
	if !m.disableDesktop() {
		_ = mygo.Shell.OpenExternal(target)
	}
}

func (m *Module) openLocalTerminalLink(pane *terminalPane, link string) bool {
	pathPart, line, col := termkit.ParsePathLineCol(link)
	if pathPart == "" || strings.HasPrefix(pathPart, "-") || strings.ContainsAny(pathPart, "\x00\r\n") {
		return false
	}

	isWSL := pane != nil && pane.Spec.IsWSL
	distro := ""
	if pane != nil {
		distro = pane.Spec.Distro
	}

	resolved := pathPart
	base := ""
	if pane != nil {
		base = strings.TrimSpace(pane.currentDir())
	}

	if strings.HasPrefix(resolved, "/") {
		isWSL = true
	} else if !filepath.IsAbs(resolved) && !strings.HasPrefix(resolved, `\\`) {
		if strings.HasPrefix(base, "/") {
			isWSL = true
			cleanRel := strings.TrimPrefix(strings.ReplaceAll(resolved, `\`, "/"), "./")
			resolved = strings.TrimRight(base, "/") + "/" + cleanRel
		} else if base != "" {
			resolved = filepath.Join(base, resolved)
		}
	}

	if strings.ContainsAny(resolved, "\x00\r\n") || strings.HasPrefix(resolved, "-") {
		return false
	}

	checkPath := resolved
	if isWSL && strings.HasPrefix(resolved, "/") {
		checkPath = termkit.WSLUnixToUNCPath(distro, resolved)
		if checkPath == "" {
			return true
		}
	}
	stat := m.terminalPathStat()
	workspace := m.isWorkspaceMode()
	disableJump := m.cfg().Terminal.DisableVSCodePathJump
	opts := registry.VSCodeOpenOptions{Path: resolved, Line: line, Col: col, IsWSL: isWSL, Distro: distro}
	m.runTerminalIO("link:"+checkPath, "t_termcmd_toast_vscode_open_failed", func() error {
		_, err := stat(checkPath)
		return err
	}, func() error {
		if workspace {
			if cwPort, ok := host.UseService[host.CodeWorkspacePort](m.host); ok && cwPort != nil {
				cwPort.JumpToLocation(checkPath, line, col)
				return nil
			}
			if m.host != nil && m.host.Editor() != nil {
				return m.host.Editor().OpenFile(host.EditorOpenRequest{
					Path:   checkPath,
					Line:   line,
					Column: col,
				})
			}
		}
		if !disableJump {
			return m.launchVSCode(opts)
		}
		m.runTerminalIO("explorer:"+checkPath, "t_termcmd_toast_vscode_open_failed", func() error { return registry.OpenInExplorer(checkPath) }, nil)
		return nil
	})
	return true
}

// closeAllTerminals 在应用退出时先自动归档所有尚未归档的次抛 Agent 对话，再优雅关闭全部内嵌 Agent、底部服务、Quake、撕离窗与预览终端 ConPTY
func (m *Module) closeAllTerminals() {
	m.cancelAllAgentTurnSettlements()
	m.stopAllLocalTermRecordings()
	m.closeAppearancePreviewTerminal()
	m.closeQuakeWindow()
	m.closeAllTearOutWindows()
	for _, s := range m.ws.Sessions {
		m.autoArchiveBeforeClose(s)
	}
	for _, s := range m.allManagedTerminalSessions() {
		for _, p := range s.Panes {
			if p != nil {
				if p.Term != nil {
					_ = p.Term.Close()
					p.Term = nil
				}
				if p.DebugTapPipe != nil {
					_ = p.DebugTapPipe.Close()
					p.DebugTapPipe = nil
				}
			}
		}
	}
	m.ws.Sessions = nil
	m.ws.ActiveSessionID = ""
	m.ws.ServiceSessions = nil
	m.ws.ActiveServiceSessID = ""
	m.ws.GridSessionIDs = nil
	m.ws.GridCustomized = false
	clear(m.ws.SessionWorktrees)
	m.syncTaskbarProgress()
	m.syncTickHints()
}
