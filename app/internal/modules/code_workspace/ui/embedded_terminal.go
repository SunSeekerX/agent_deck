package ui

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	gitops "agent_deck/internal/drivers/git"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
)

// embeddedTermPane represents a single native terminal pane embedded inside Code Workspace layouts.
type embeddedTermPane struct {
	ID                  string
	SessionGUID         string
	Title               string
	Profile             termkit.Profile
	Spec                termkit.LaunchSpec
	Env                 envscan.Environment
	WorkDir             string
	ReportedCWD         string
	Command             string
	Term                *terminal.Terminal
	ViewHandle          ui.Element
	HostHandle          ui.Element
	PendingFocus        bool
	Running             bool
	Exited              bool
	ExitCode            int
	ActivityHint        string
	ErrorMsg            string
	SearchStatus        terminal.SearchStatus
	HoverLinkSig        *ui.Signal[string]
	DemoLines           []string
	LaunchOpts          termkit.LaunchOptions
	ExtraEnv            map[string]string
	CreatedAt           time.Time
	TailPreview         []string
	TailPreviewAt       time.Time
	TailPreviewCount    int
	TailPreviewSeq      uint64
	OutputPreview       *terminalOutputPreview
	ReconnectConn       *termkit.ReconnectableConn
	Sniffer             *termkit.TerminalStreamSniffer
	ScrollbarTracker    *termkit.ScrollbarTracker
	CommandHistory      *termkit.CommandHistoryRing
	cmdTracker          *termkit.CmdLineInputTracker
	historyDir          atomic.Pointer[string]
	Progress            termkit.ProgressReport
	LastCmdExitCode     int
	HasLastCmdExit      bool
	ReadOnly            bool
	Elevated            bool
	LazyPending         bool
	LazyLaunch          *codews.WorkspacePaneLaunch
	ManualStartOnly     bool
	MissingProfile      bool
	LazyRestoreTail     []string
	LazyHistory         []string
	LastReadOnlyToastAt time.Time
	LastMissingCmdAt    time.Time
	shellIntegrationPS  bool
	psPromptReady       atomic.Bool
	bracketedPaste      atomic.Bool
	kittyPasteMode      atomic.Bool
	pasteModes          termkit.PasteModeTracker
	ClearConsole        func()
	RootPID             func() int
	cachedTitleRaw      string
	cachedTitleFallback string
	cachedTitleLocale   string
	cachedTitleFriendly string
	seedMu              sync.Mutex
	activeSeedPath      string
}

func (p *embeddedTermPane) requestFocus() {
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

func (p *embeddedTermPane) hoverLinkSignal() *ui.Signal[string] {
	if p.HoverLinkSig == nil {
		p.HoverLinkSig = ui.NewSignal("")
	}
	return p.HoverLinkSig
}

func (p *embeddedTermPane) currentDir() string {
	if p == nil {
		return ""
	}
	if d := strings.TrimSpace(p.ReportedCWD); d != "" {
		return d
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

func (p *embeddedTermPane) cachedFriendlyTitle(raw, fallback string) string {
	loc := i18n.Active()
	if p != nil && raw == p.cachedTitleRaw && fallback == p.cachedTitleFallback && loc == p.cachedTitleLocale && p.cachedTitleFriendly != "" {
		return p.cachedTitleFriendly
	}
	out := friendlyTerminalTitle(raw, fallback)
	if p != nil {
		p.cachedTitleRaw = raw
		p.cachedTitleFallback = fallback
		p.cachedTitleLocale = loc
		p.cachedTitleFriendly = out
	}
	return out
}

func (p *embeddedTermPane) displayTitle() string {
	if p == nil {
		return i18n.T("t_terminal_default_title")
	}
	fallback := firstNonEmpty(p.Spec.ProfileName, p.Profile.Name, i18n.T("t_terminal_default_title"))
	if t := strings.TrimSpace(p.Title); t != "" {
		return p.cachedFriendlyTitle(t, fallback)
	}
	if p.Term != nil {
		if t := strings.TrimSpace(p.Term.Title()); t != "" {
			return p.cachedFriendlyTitle(t, fallback)
		}
	}
	return fallback
}

// osElevatedTitlePrefixes covers localized Windows elevated terminal window title prefixes
// without embedding hardcoded CJK string literals.
var osElevatedTitlePrefixes = []string{
	string([]rune{0x7ba1, 0x7406, 0x5458, ':'}),
	string([]rune{0x7ba1, 0x7406, 0x5458, 0xff1a}),
	string([]rune{0x7cfb, 0x7d71, 0x7ba1, 0x7406, 0x54e1, ':'}),
	string([]rune{0x7cfb, 0x7d71, 0x7ba1, 0x7406, 0x54e1, 0xff1a}),
	"administrator:",
	"administrateur:",
	"administrador:",
	"amministratore:",
	"администратор:",
	string([]rune{0x7ba1, 0x7406, 0x8005, ':'}),
	string([]rune{0x7ba1, 0x7406, 0x8005, 0xff1a}),
	"관리자:",
	"관리자：",
	"yönetici:",
	"quản trị viên:",
	"المسؤول:",
}

func friendlyTerminalTitle(raw, fallback string) string {
	t := termkit.SanitizeTerminalTitle(raw)
	if t == "" {
		return fallback
	}
	adminPrefix := ""
	lower := strings.ToLower(t)
	for _, pref := range osElevatedTitlePrefixes {
		if strings.HasPrefix(t, pref) {
			adminPrefix = i18n.T("t_terminal_admin_prefix")
			t = strings.TrimSpace(strings.TrimPrefix(t, pref))
			break
		}
		if strings.HasPrefix(lower, pref) {
			adminPrefix = i18n.T("t_terminal_admin_prefix")
			t = strings.TrimSpace(t[len(pref):])
			break
		}
	}

	tl := strings.ToLower(t)
	if strings.HasSuffix(tl, ".exe") && (strings.Contains(tl, `\`) || strings.Contains(tl, "/")) {
		base := strings.ToLower(filepath.Base(t))
		switch base {
		case "powershell.exe", "pwsh.exe", "cmd.exe", "bash.exe", "wsl.exe":
			return adminPrefix + fallback
		}
	}
	if adminPrefix != "" {
		return adminPrefix + t
	}
	return t
}

// embeddedTermSession represents a workspace-owned terminal session with an arbitrary split tree.
type embeddedTermSession struct {
	ID               string
	CustomTitle      string
	AutoTitle        string
	WorkspaceKey     string
	OriginFolderID   string
	OriginFolderPath string
	ProjectID        string
	AgentID          string
	IsService        bool
	Profile          termkit.Profile
	Env              envscan.Environment
	Root             *termkit.SplitNode
	Panes            map[string]*embeddedTermPane
	ActivePaneID     string
	SearchOpen       *ui.Signal[bool]
	SearchQuery      *ui.Signal[string]
	SearchStatus     *ui.Signal[terminal.SearchStatus]
	SearchInput      *ui.TextInputElement
	Pinned           bool
	ManualStartOnly  bool
	Activity         string // idle | working | attention | exited
	NeedsAttention   bool
	AttentionReason  string
	AttentionKind    string // "" | bell | notify | ready | idle | exit_ok | exit_error
	AttentionAt      time.Time
	LastAlertSoundAt time.Time
	LastUserInputAt  time.Time
	EverWorked       bool
	WorkCyclePending bool
	LastOutputAt     time.Time
	RadarRevision    uint64
	RadarPane        *embeddedTermPane
	LastTextHash     uint64
	LastTextLen      int
	CreatedAt        time.Time
	LastActiveAt     time.Time

	cachedOwnerFolderID string
	cachedOwnerDir      string
	cachedOwnerProj     string
	cachedOwnerDistro   string
	cachedFoldersFP     uint64
}

func (s *embeddedTermSession) ensureSearchSignals() {
	if s == nil {
		return
	}
	if s.SearchOpen == nil {
		s.SearchOpen = ui.NewSignal(false)
	}
	if s.SearchQuery == nil {
		s.SearchQuery = ui.NewSignal("")
	}
	if s.SearchStatus == nil {
		s.SearchStatus = ui.NewSignal(terminal.SearchStatus{})
	}
}

func (s *embeddedTermSession) isSearchOpen() bool {
	return s != nil && s.SearchOpen != nil && s.SearchOpen.Peek()
}

func (s *embeddedTermSession) setActivePaneID(nextPaneID string) {
	if s == nil || nextPaneID == "" {
		return
	}
	oldID := s.ActivePaneID
	if oldID == nextPaneID {
		return
	}
	var oldPane *embeddedTermPane
	if oldID != "" {
		oldPane = s.Panes[oldID]
	}
	s.ActivePaneID = nextPaneID
	if s.isSearchOpen() {
		s.ensureSearchSignals()
		if oldPane != nil && oldPane.Term != nil {
			oldPane.Term.EndSearch()
		}
		q := s.SearchQuery.Peek()
		newPane := s.Panes[nextPaneID]
		if newPane != nil && newPane.Term != nil && q != "" {
			newPane.Term.Search(q)
			s.SearchStatus.Set(newPane.Term.SearchStatus())
		} else if newPane != nil {
			s.SearchStatus.Set(newPane.SearchStatus)
		} else {
			s.SearchStatus.Set(terminal.SearchStatus{})
		}
	}
}

func (s *embeddedTermSession) activePane() *embeddedTermPane {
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

func (s *embeddedTermSession) displayTitle() string {
	if s == nil {
		return i18n.T("t_terminal_default_title")
	}
	if t := strings.TrimSpace(s.CustomTitle); t != "" {
		return t
	}
	if ap := s.activePane(); ap != nil {
		if t := strings.TrimSpace(ap.Title); t != "" {
			return ap.cachedFriendlyTitle(t, firstNonEmpty(s.AutoTitle, ap.Spec.ProfileName, s.Profile.Name, i18n.T("t_terminal_default_session_title")))
		}
	}
	if t := strings.TrimSpace(s.AutoTitle); t != "" {
		return t
	}
	return firstNonEmpty(s.Profile.Name, i18n.T("t_terminal_default_session_title"))
}

func (s *embeddedTermSession) hasRunningPane() bool {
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

func (s *embeddedTermSession) paneCount() int {
	if s == nil || s.Root == nil {
		return 0
	}
	return s.Root.PaneCount()
}

// embeddedTermState holds lightweight workspace-owned terminal sessions and project metadata.
type embeddedTermState struct {
	Profiles            []termkit.Profile
	WTMeta              termkit.WTSettingsMeta
	CustomSchemes       []termkit.ColorScheme
	CustomSchemesRev    uint64
	ThemeCache          termtheme.Cache
	ScrollbarThemeCache termtheme.ScopedTerminalThemeCache
	LastThemeFP         string
	LastFontFP          string
	LastCursorFP        string
	LastInterFP         string
	LastScrollMult      float32
	PasteConfirm        terminalPasteConfirmState
	LinkConfirm         terminalLinkConfirmState
	CommandHistoryModal termtheme.CommandHistoryModalState
	historyInput        terminal.HistoryInput
	historyPane         *embeddedTermPane
	HistoryStore        *termkit.CommandHistoryStore
	Sessions            []*embeddedTermSession
	ActiveSessionID     string
	TearOutWindows      map[string]*wsTearOutEntry
	Workspaces          []termkit.ProjectWorkspace
	NextSeq             int
	LibErr              string
	ExternalLauncher    func(opts registry.ExternalWTOptions) error
	VSCodeLauncher      func(opts registry.VSCodeOpenOptions) error
	ExplorerLauncher    func(path string) error
	StatPath            func(string) (os.FileInfo, error)
}

func (m *Module) initEmbeddedTerminalState() {
	if m.term.ExternalLauncher == nil {
		m.term.ExternalLauncher = registry.OpenInExternalWT
	}
	if m.term.VSCodeLauncher == nil {
		m.term.VSCodeLauncher = registry.OpenInVSCode
	}
	m.refreshTerminalProfiles()
	if !m.isDemo() {
		// 工作台的文件夹-项目索引完全基于 m.codeWS.Data.Folders 在内存中派生，不再读写原生终端的 terminal_workspaces.json。
		if p := m.customSchemesFilePath(); p != "" {
			if schemes, err := termkit.LoadCustomSchemes(p); err == nil {
				m.term.CustomSchemes = schemes
			}
		}
		m.syncTerminalNextSeqFromPersisted()
	}
	m.captureTerminalAppearanceFingerprints()
}

func (m *Module) reloadCustomTerminalSchemes() {
	if m.isDemo() {
		return
	}
	if p := m.customSchemesFilePath(); p != "" {
		if schemes, err := termkit.LoadCustomSchemes(p); err == nil {
			m.term.CustomSchemes = schemes
			m.term.CustomSchemesRev++
			m.term.ThemeCache.Invalidate()
		}
	}
}

func (m *Module) customSchemesFilePath() string {
	if p := strings.TrimSpace(m.cfgPath()); p != "" {
		return filepath.Join(filepath.Dir(p), "terminal_themes.json")
	}
	if d := strings.TrimSpace(m.dataDir()); d != "" {
		return filepath.Join(d, "config", "terminal_themes.json")
	}
	return ""
}

func (m *Module) refreshTerminalProfiles() {
	envs := m.environments()
	if m.isDemo() {
		m.term.Profiles = buildDemoTerminalProfiles(envs)
		m.term.WTMeta = termkit.WTSettingsMeta{
			SettingsPath: `C:\Users\demo\AppData\Local\Packages\Microsoft.WindowsTerminal_8wekyb3d8bbwe\LocalState\settings.json`,
			DefaultFont:  "Maple Mono NF CN",
			FontSize:     appcfg.DefaultTerminalFontSize,
		}
		return
	}
	profiles, meta := termkit.DiscoverProfiles(envs)
	m.term.Profiles = profiles
	m.term.WTMeta = meta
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

func (m *Module) seedDemoEmbeddedTerminals() {
	if len(m.term.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	m.closeAllEmbeddedTerminals()

	var winProf, wslProf termkit.Profile
	for _, pr := range m.term.Profiles {
		if pr.Kind == "wsl" && wslProf.ID == "" {
			wslProf = pr
		}
		if pr.Kind != "wsl" && winProf.ID == "" {
			winProf = pr
		}
	}
	var winEnv, wslEnv envscan.Environment
	for _, e := range m.environments() {
		if e.Kind == envscan.KindWindows && winEnv.ID == "" {
			winEnv = e
		}
		if e.Kind == envscan.KindWSL && wslEnv.ID == "" {
			wslEnv = e
		}
	}
	if winEnv.ID == "" {
		winEnv = envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows"}
	}
	if wslEnv.ID == "" {
		wslEnv = envscan.Environment{ID: "wsl:ubuntu-24.04", Kind: envscan.KindWSL, Distro: "Ubuntu-24.04", Label: "Ubuntu-24.04"}
	}

	m.term.Workspaces = []termkit.ProjectWorkspace{
		{
			ID:                      "proj-agent-deck",
			Name:                    "agent_deck",
			WindowsDir:              `D:\code\ssx\agent_deck`,
			WSLDir:                  "/mnt/d/code/ssx/agent_deck",
			WSLDistro:               "Ubuntu-24.04",
			DefaultAgentProfileID:   wslProf.ID,
			DefaultServiceProfileID: winProf.ID,
		},
		{
			ID:                      "proj-xb",
			Name:                    "xb",
			WindowsDir:              `D:\code\ssx\xb`,
			WSLDir:                  "/mnt/d/code/ssx/xb",
			WSLDistro:               "Ubuntu-24.04",
			DefaultAgentProfileID:   wslProf.ID,
			DefaultServiceProfileID: winProf.ID,
		},
	}

	if s1, err := m.openEmbeddedTerminal(host.TerminalLaunchRequest{
		Title:             "Claude Code · agent_deck",
		WorkDir:           `D:\code\ssx\agent_deck`,
		Command:           "claude --resume 7f8e9a12-4c3b-4d21-9012-abcdef012345",
		Env:               winEnv,
		ProjectID:         "proj-agent-deck",
		AgentID:           "claude",
		StayInCurrentView: true,
	}); err == nil && s1 != nil {
		s1.Activity = "working"
		if ap := s1.activePane(); ap != nil {
			ap.DemoLines = []string{
				"AgentDeck Native Terminal · Claude Code (WSL / Win)",
				i18n.T("t_termcmd_demo_s1_workdir"),
				"$ claude --resume 7f8e9a12-4c3b-4d21-9012-abcdef012345",
				"⠸ Analyzing internal/modules/code_workspace/ui/module.go:128:4 ...",
				"  • Checked split layout invariants (0 duplicate terminal.View)",
				"  • Running unit verification suite...",
			}
		}
	}

	if s2, err := m.openEmbeddedTerminal(host.TerminalLaunchRequest{
		Title:             i18n.T("t_termcmd_demo_s2_title"),
		WorkDir:           "/mnt/d/code/ssx/agent_deck",
		Command:           "agy",
		Env:               wslEnv,
		ProfileID:         wslProf.ID,
		ProjectID:         "proj-agent-deck",
		AgentID:           "agy",
		StayInCurrentView: true,
	}); err == nil && s2 != nil {
		s2.CustomTitle = i18n.T("t_termcmd_demo_s2_title")
		s2.Activity = "working"
		if ap := s2.activePane(); ap != nil {
			ap.Title = "⠸ agent_deck | Working"
			ap.DemoLines = []string{
				"Antigravity CLI (agy) · WSL Ubuntu-24.04",
				i18n.T("t_termcmd_demo_s2_workdir"),
				"$ agy",
				i18n.T("t_termcmd_demo_s2_line1"),
				i18n.T("t_termcmd_demo_s2_line2"),
				i18n.T("t_termcmd_demo_s2_line3"),
			}
		}
		if wtDemo, _, err := gitops.ComputeWorktreePath(`D:\code\ssx\agent_deck`, "feat/stream_export"); err == nil {
			m.bindSessionWorktree(s2.ID, `D:\code\ssx\agent_deck`, wtDemo, "/mnt/d/code/ssx/agent_deck_worktrees/feat_stream_export", "feat/stream_export", 10, 5183, true, "Ubuntu-24.04")
		}
	}

	if s3, err := m.openEmbeddedTerminal(host.TerminalLaunchRequest{
		Title:             i18n.T("t_termcmd_demo_s3_title"),
		WorkDir:           "/mnt/d/code/ssx/xb",
		Command:           "agy",
		Env:               wslEnv,
		ProfileID:         wslProf.ID,
		ProjectID:         "proj-xb",
		AgentID:           "agy",
		StayInCurrentView: true,
	}); err == nil && s3 != nil {
		s3.CustomTitle = i18n.T("t_termcmd_demo_s3_title")
		s3.Activity = "attention"
		s3.NeedsAttention = true
		s3.AttentionKind = "ready"
		s3.EverWorked = true
		s3.AttentionReason = i18n.T("t_termcmd_radar_ready_reason")
		if ap := s3.activePane(); ap != nil {
			ap.Title = "xb | Ready"
			ap.DemoLines = []string{
				"Antigravity CLI (agy) · WSL Ubuntu-24.04",
				i18n.T("t_termcmd_demo_s3_workdir"),
				"$ agy",
				i18n.T("t_termcmd_demo_s3_line1"),
				i18n.T("t_termcmd_demo_s3_line2"),
				i18n.T("t_termcmd_demo_s3_line3"),
			}
		}
	}

	for _, s := range m.term.Sessions {
		if s.displayTitle() == "Claude Code · agent_deck" {
			m.term.ActiveSessionID = s.ID
			m.codeWS.ActiveTermID = s.ID
			break
		}
	}
}

func (m *Module) defaultTerminalProfile() termkit.Profile {
	if len(m.term.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	return termkit.MatchProfileForEnv(m.term.Profiles, m.cfg().Terminal.DefaultProfileID, envscan.Environment{})
}

func (m *Module) findTerminalProfile(id string) (termkit.Profile, bool) {
	if len(m.term.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	for _, p := range m.term.Profiles {
		if strings.EqualFold(p.ID, id) {
			return p, true
		}
	}
	return termkit.Profile{}, false
}

func (m *Module) findEnvForProfile(prof termkit.Profile, fallbackDistro string) envscan.Environment {
	envs := m.environments()
	if prof.Kind == "wsl" {
		distro := firstNonEmpty(prof.Distro, fallbackDistro)
		for _, e := range envs {
			if e.Kind == envscan.KindWSL && (distro == "" || strings.EqualFold(e.Distro, distro)) {
				return e
			}
		}
		return envscan.Environment{
			ID:     "wsl:" + strings.ToLower(firstNonEmpty(distro, "default")),
			Kind:   envscan.KindWSL,
			Distro: distro,
			Label:  firstNonEmpty(distro, "WSL"),
		}
	}
	for _, e := range envs {
		if e.Kind == envscan.KindWindows {
			return e
		}
	}
	return envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows"}
}

func (m *Module) activeTerminalSession() *embeddedTermSession {
	for _, s := range m.term.Sessions {
		if s != nil && s.ID == m.term.ActiveSessionID && m.sessionBelongsToActiveWorkspace(s) {
			return s
		}
	}
	for _, s := range m.term.Sessions {
		if s != nil && m.sessionBelongsToActiveWorkspace(s) {
			m.term.ActiveSessionID = s.ID
			return s
		}
	}
	return nil
}

func (m *Module) findTerminalSession(sessID string) *embeddedTermSession {
	for _, s := range m.term.Sessions {
		if s != nil && s.ID == sessID {
			return s
		}
	}
	if entry := m.term.TearOutWindows[sessID]; entry != nil && entry.Session != nil {
		return entry.Session
	}
	return nil
}

func (m *Module) nextTerminalID(prefix string) string {
	m.term.NextSeq++
	return fmt.Sprintf("%s-%d", prefix, m.term.NextSeq)
}

func (m *Module) syncTerminalNextSeqFromPersisted() {
	maxSeq := m.term.NextSeq
	bump := func(id string) {
		if n := extractTrailingSeq(id); n > maxSeq {
			maxSeq = n
		}
	}
	for _, w := range m.term.Workspaces {
		bump(w.ID)
		for _, svc := range w.Services {
			bump(svc.ID)
		}
	}
	m.term.NextSeq = maxSeq
}

func extractTrailingSeq(id string) int {
	s := strings.TrimSpace(id)
	idx := strings.LastIndexByte(s, '-')
	if idx < 0 || idx+1 >= len(s) {
		return 0
	}
	n, err := strconv.Atoi(s[idx+1:])
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func (m *Module) nextUniqueProjectID(name string) string {
	m.syncTerminalNextSeqFromPersisted()
	for {
		m.term.NextSeq++
		cand := termkit.FormatNewProjectID(name, m.term.NextSeq)
		dup := false
		for _, w := range m.term.Workspaces {
			if w.ID == cand {
				dup = true
				break
			}
		}
		if !dup {
			return cand
		}
	}
}

func (m *Module) defaultAgentProfileForProject(proj termkit.ProjectWorkspace) termkit.Profile {
	if len(m.term.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	if proj.DefaultAgentProfileID != "" {
		if p, ok := m.findTerminalProfile(proj.DefaultAgentProfileID); ok {
			return p
		}
	}
	if proj.WSLDistro != "" {
		for _, p := range m.term.Profiles {
			if p.Kind == "wsl" && strings.EqualFold(p.Distro, proj.WSLDistro) {
				return p
			}
		}
	}
	for _, p := range m.term.Profiles {
		if p.Kind == "wsl" {
			return p
		}
	}
	return m.defaultTerminalProfile()
}

func (m *Module) defaultServiceProfileForProject(proj termkit.ProjectWorkspace) termkit.Profile {
	if len(m.term.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	if proj.DefaultServiceProfileID != "" {
		if p, ok := m.findTerminalProfile(proj.DefaultServiceProfileID); ok {
			return p
		}
	}
	for _, p := range m.term.Profiles {
		if p.Kind != "wsl" && strings.Contains(strings.ToLower(p.Program), "pwsh") {
			return p
		}
	}
	for _, p := range m.term.Profiles {
		if p.Kind != "wsl" && strings.Contains(strings.ToLower(p.Program), "powershell") {
			return p
		}
	}
	for _, p := range m.term.Profiles {
		if p.Kind != "wsl" {
			return p
		}
	}
	return m.defaultTerminalProfile()
}

func (m *Module) findProjectWorkspace(projID string) (*termkit.ProjectWorkspace, int) {
	for i := range m.term.Workspaces {
		if m.term.Workspaces[i].ID == projID {
			return &m.term.Workspaces[i], i
		}
	}
	return nil, -1
}

func (m *Module) matchProjectIDByDir(dir string) string {
	d := strings.TrimSpace(dir)
	if d == "" {
		return ""
	}
	dDistro, dUNCUnix, isUNC := envscan.ToWSLUnixPath(d)
	dIsUnix := !isUNC && strings.HasPrefix(d, "/")
	dUnixClean := ""
	dUnixCaseInsensitive := false
	dWinSlashLow := ""
	if isUNC {
		dUnixClean = cleanUnixPathExact(dUNCUnix)
		dUnixCaseInsensitive = isWindowsMountUnixPath(dUnixClean)
	} else if dIsUnix {
		dUnixClean = cleanUnixPathExact(d)
		dUnixCaseInsensitive = isWindowsMountUnixPath(dUnixClean)
	} else {
		dWinSlashLow = cleanWinSlashLower(d)
		if wslConv, ok := termkit.WindowsToWSLPath(d); ok {
			dUnixClean = cleanUnixPathExact(wslConv)
			dUnixCaseInsensitive = true
		}
	}

	bestID := ""
	bestLen := -1
	for _, w := range m.term.Workspaces {
		if wd := strings.TrimSpace(w.WindowsDir); wd != "" {
			if wDistro, wUNCUnix, wIsUNC := envscan.ToWSLUnixPath(wd); wIsUNC {
				if isUNC && strings.EqualFold(dDistro, wDistro) {
					wClean := cleanUnixPathExact(wUNCUnix)
					if unixPathWithinExact(dUnixClean, wClean, dUnixCaseInsensitive || isWindowsMountUnixPath(wClean)) && len(wClean) > bestLen {
						bestID = w.ID
						bestLen = len(wClean)
					}
				}
			} else if dWinSlashLow != "" {
				wLow := cleanWinSlashLower(wd)
				if winPathWithinLower(dWinSlashLow, wLow) && len(wLow) > bestLen {
					bestID = w.ID
					bestLen = len(wLow)
				}
			}
		}
		if dUnixClean != "" {
			if ld := strings.TrimSpace(w.WSLDir); ld != "" {
				wDistro := strings.TrimSpace(w.WSLDistro)
				if wDistro == "" && strings.TrimSpace(w.WindowsDir) != "" {
					if wdDistro, _, ok := envscan.ToWSLUnixPath(w.WindowsDir); ok {
						wDistro = wdDistro
					}
				}
				if dDistro != "" && wDistro != "" && !strings.EqualFold(dDistro, wDistro) {
					continue
				}
				lClean := cleanUnixPathExact(ld)
				if unixPathWithinExact(dUnixClean, lClean, dUnixCaseInsensitive || isWindowsMountUnixPath(lClean)) && len(lClean) > bestLen {
					bestID = w.ID
					bestLen = len(lClean)
				}
			}
		}
	}
	return bestID
}

func inferAgentIDFromLaunch(command, title string) string {
	hay := strings.ToLower(strings.TrimSpace(command + " " + title))
	switch {
	case strings.Contains(hay, "agy") || strings.Contains(hay, "antigravity"):
		return "agy"
	case strings.Contains(hay, "claude"):
		return "claude"
	case strings.Contains(hay, "codex"):
		return "codex"
	case strings.Contains(hay, "gemini"):
		return "gemini"
	case strings.Contains(hay, "opencode"):
		return "opencode"
	default:
		return ""
	}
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

// launchExternalTerminal delegates external terminal launch to the host terminal service when available,
// falling back to drivers/agents directly.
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
	if m.host != nil && m.host.Terminal() != nil {
		req.ForceExternal = true
		req.SanitizeEnv = sanitizeEnv
		return m.host.Terminal().Open(req)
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
		launcher := m.term.ExternalLauncher
		if launcher == nil {
			launcher = registry.OpenInExternalWT
		}
		wtProfile := strings.TrimSpace(req.WTProfile)
		if wtProfile == "" && req.Env.Kind == envscan.KindWindows {
			if len(m.term.Profiles) == 0 {
				m.refreshTerminalProfiles()
			}
			matched := matchProfileForEnvAndCommand(m.term.Profiles, cfg.Terminal.DefaultProfileID, req.Env, req.Command)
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

// openEmbeddedTerminal spawns a lightweight workspace-owned embedded terminal session using mygo/plugins/terminal + termkit.
func (m *Module) openEmbeddedTerminal(req host.TerminalLaunchRequest) (*embeddedTermSession, error) {
	return m.openEmbeddedTerminalWithSeed(req, nil)
}

func (m *Module) openEmbeddedTerminalWithSeed(req host.TerminalLaunchRequest, seedCommands []string) (*embeddedTermSession, error) {
	if len(m.term.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}

	var prof termkit.Profile
	if req.ExactProfile {
		var err error
		prof, err = termkit.SelectCommandProfile(m.term.Profiles, req.ProfileID, "", req.Env)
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
		prof = matchProfileForEnvAndCommand(m.term.Profiles, m.cfg().Terminal.DefaultProfileID, req.Env, req.Command)
	}

	sessID := m.nextTerminalID("ts")
	sanitizeEnv := req.SanitizeEnv || m.cfg().Terminal.DefaultSanitizedEnv
	pane, err := m.createTerminalPaneWithSeed(sessID, prof, req.WorkDir, req.Command, req.Env, req.Title, termkit.LaunchOptions{
		StrictWorkDir:   req.StrictWorkDir,
		SanitizeEnv:     sanitizeEnv,
		SanitizeAgentID: req.AgentID,
	}, req.ExtraEnv, "", seedCommands)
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
	sess := &embeddedTermSession{
		ID:           sessID,
		AutoTitle:    autoTitle,
		WorkspaceKey: m.activeWorkspaceScopeKey(),
		ProjectID:    projID,
		AgentID:      agentID,
		Profile:      prof,
		Env:          req.Env,
		Root:         termkit.NewLeaf(pane.ID),
		Panes:        map[string]*embeddedTermPane{pane.ID: pane},
		ActivePaneID: pane.ID,
		SearchOpen:   ui.NewSignal(false),
		SearchQuery:  ui.NewSignal(""),
		SearchStatus: ui.NewSignal(terminal.SearchStatus{}),
		Activity:     "idle",
		LastOutputAt: now,
		CreatedAt:    now,
		LastActiveAt: now,
	}

	insertAt := 0
	for insertAt < len(m.term.Sessions) && m.term.Sessions[insertAt].Pinned {
		insertAt++
	}
	m.term.Sessions = append(m.term.Sessions, nil)
	copy(m.term.Sessions[insertAt+1:], m.term.Sessions[insertAt:])
	m.term.Sessions[insertAt] = sess
	m.term.ActiveSessionID = sess.ID
	m.invalidateSessionByIDCache()
	m.invalidateDockSync()
	m.syncTickNeedFlags()
	pane.requestFocus()
	return sess, nil
}

func (m *Module) createTerminalPaneWithOptsAndEnv(
	sessID string,
	prof termkit.Profile,
	workDir, command string,
	env envscan.Environment,
	initialTitle string,
	launchOpts termkit.LaunchOptions,
	extraEnv map[string]string,
	reusePaneID string,
) (*embeddedTermPane, error) {
	return m.createTerminalPaneWithSeed(sessID, prof, workDir, command, env, initialTitle, launchOpts, extraEnv, reusePaneID, nil)
}

func (m *Module) createTerminalPaneWithSeed(
	sessID string,
	prof termkit.Profile,
	workDir, command string,
	env envscan.Environment,
	initialTitle string,
	launchOpts termkit.LaunchOptions,
	extraEnv map[string]string,
	reusePaneID string,
	seedCommands []string,
) (*embeddedTermPane, error) {
	cfg := m.cfg()
	spec := termkit.BuildLaunchSpecWithOptions(prof, workDir, command, env, launchOpts)

	var siExtraEnv map[string]string
	launchCmd := append([]string(nil), spec.Command...)
	shellIntegrationPS := false
	siInjected := false
	shellFamily := ""
	if len(launchCmd) > 0 {
		shellFamily = termkit.ShellFamily(prof.Program, spec.IsWSL)
		initTempDir := ""
		if d := strings.TrimSpace(m.dataDir()); d != "" {
			initTempDir = filepath.Join(d, "tmp", "shell_init")
		}
		plan := termkit.PrepareShellIntegration(
			shellFamily,
			spec.IsWSL,
			launchCmd[0],
			launchCmd[1:],
			initTempDir,
			cfg.Terminal.ShellIntegrationEnabled(),
		)
		siInjected = plan.Injected
		if strings.TrimSpace(plan.Program) != "" {
			launchCmd = append([]string{plan.Program}, plan.Args...)
		}
		siExtraEnv = plan.ExtraEnv
		if !spec.IsWSL && (shellFamily == "pwsh" || shellFamily == "powershell") && len(plan.TempFiles) > 0 {
			shellIntegrationPS = true
		}
	}

	var mergedExtra map[string]string
	if len(siExtraEnv) > 0 || len(extraEnv) > 0 {
		mergedExtra = make(map[string]string, len(siExtraEnv)+len(extraEnv))
		for k, v := range siExtraEnv {
			mergedExtra[k] = v
		}
		for k, v := range extraEnv {
			if !strings.EqualFold(strings.TrimSpace(k), "AGENT_DECK_HIST_SEED") {
				mergedExtra[k] = v
			}
		}
	}

	sessionGUID := uuid.NewString()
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
	elevated := m.isPaneElevated(prof.Elevate)
	m.refreshHistoryPolicy()
	histRing := termkit.NewCommandHistoryRing(termkit.DefaultCommandHistoryLimit)
	histRing.BindPersistence(&m.historyAllowed)
	if !m.historyAllowed.Load() {
		seedCommands = nil
	}
	if !elevated && len(seedCommands) > 0 {
		histRing.SeedCommands(seedCommands)
	}
	var cmdTracker *termkit.CmdLineInputTracker
	if !elevated && !spec.IsWSL && shellFamily == "cmd" {
		cmdTracker = &termkit.CmdLineInputTracker{}
	}
	pane := &embeddedTermPane{
		ID:                 paneID,
		SessionGUID:        sessionGUID,
		Title:              strings.TrimSpace(initialTitle),
		Profile:            prof,
		Spec:               spec,
		Env:                env,
		WorkDir:            workDir,
		Command:            command,
		Running:            true,
		Elevated:           elevated,
		LaunchOpts:         launchOpts,
		ExtraEnv:           envCopy,
		CommandHistory:     histRing,
		cmdTracker:         cmdTracker,
		ScrollbarTracker:   termkit.NewScrollbarTracker(),
		CreatedAt:          time.Now(),
		shellIntegrationPS: shellIntegrationPS,
	}
	initialDir := firstNonEmpty(spec.DisplayDir, workDir)
	pane.historyDir.Store(&initialDir)

	if m.isDemo() || m.disableDesktop() {
		pane.DemoLines = buildDemoTerminalLines(prof, spec, command)
		return pane, nil
	}

	baseSpecEnv := append([]string(nil), spec.Env...)
	envBuilder := func() []string {
		spawnExtra := make(map[string]string, len(mergedExtra)+2)
		for k, v := range mergedExtra {
			spawnExtra[k] = v
		}
		// 仅对真正加载了会话级 Shell Integration 的交互式终端生成单次历史种子，并记录路径待退出回收。
		if siInjected {
			if seedPath, seedExtra := m.prepareHistorySeedEnvForEmbeddedPane(pane, shellFamily, spec.IsWSL, histRing); len(seedExtra) > 0 {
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
		built := buildEmbeddedPTYEnv(baseSpecEnv, sessionGUID, prof.ID, spawnExtra, m.historyReloadEnv.Load())
		if launchOpts.SanitizeEnv {
			built, _ = termkit.SanitizeLaunchEnv(built, launchOpts.SanitizeAgentID)
		}
		return built
	}
	spec.Env = buildEmbeddedPTYEnv(baseSpecEnv, sessionGUID, prof.ID, mergedExtra, cfg.Terminal.ReloadEnvEnabled())
	if launchOpts.SanitizeEnv {
		spec.Env, _ = termkit.SanitizeLaunchEnv(spec.Env, launchOpts.SanitizeAgentID)
	}
	pane.Spec = spec

	lightTh, darkTh := m.resolveTerminalThemes()
	opts := terminal.Options{
		Command:          launchCmd,
		Dir:              spec.Dir,
		Env:              spec.Env,
		ShellIntegration: cfg.Terminal.ShellIntegrationEnabled(),
		Font:             m.resolveTerminalFont(),
		Theme:            lightTh,
		DarkTheme:        darkTh,
		Cursor:           m.resolveTerminalCursorStyle(),
		NoBlink:          cfg.Terminal.CursorNoBlink,
		Scrollback:       termkit.ResolveScrollbackBytes(cfg.Terminal.ScrollbackMB, m.totalEmbeddedPaneCount()+1),
		ScrollMultiplier: m.resolveTerminalScrollMultiplier(),
		Padding:          m.resolveTerminalPadding(),
		PaddingColor:     terminal.PaddingExtend,
		MinimumContrast:  m.resolveTerminalContrast(),
		CopyOnSelect:     m.resolveTerminalCopyOnSelect(),
		RightClick:       m.resolveTerminalRightClick(),
		ClipboardRead:    m.resolveTerminalClipboardRead(),
		NoClipboardWrite: !cfg.Terminal.ClipboardWriteEnabled(),
		OnTitle: func(title string) {
			t := strings.TrimSpace(title)
			if t == "" {
				return
			}
			m.updateUI(func() {
				if !m.isCurrentTerminalPane(sessID, pane) {
					m.bumpFromAsync()
					return
				}
				pane.Title = t
				m.onTerminalPaneTitle(sessID, t)
				m.bumpFromAsync(&m.termRev)
			})
		},
		OnBell: func() {
			m.updateUI(func() {
				if !m.isCurrentTerminalPane(sessID, pane) {
					m.bumpFromAsync()
					return
				}
				m.onTerminalPaneBell(sessID, i18n.T("t_termcmd_radar_bell_reason"))
				m.bumpFromAsync(&m.termRev)
			})
		},
		OnNotify: func(title, body string) {
			m.updateUI(func() {
				if !m.isCurrentTerminalPane(sessID, pane) {
					m.bumpFromAsync()
					return
				}
				m.onTerminalPaneNotify(sessID, title, body)
				m.bumpFromAsync(&m.termRev)
			})
		},
		OnExit: func(code int) {
			m.updateUI(func() {
				if !m.isCurrentTerminalPane(sessID, pane) {
					m.bumpFromAsync()
					return
				}
				pane.Running = false
				pane.Exited = true
				pane.ExitCode = code
				pane.Progress = termkit.ProgressReport{}
				pane.CommandHistory.MarkProcessExited(code)
				m.syncWorkspaceTaskbarProgress()
				m.onTerminalPaneExit(sessID, code)
				m.syncTickNeedFlags()
				m.bumpFromAsync(&m.termRev, &m.dockRev, &m.canvasRev, &m.sidebarRev)
				if m.window() != nil || m.uiUpdateHook != nil {
					uikit.BumpChrome()
				}
			})
		},
		OnCopy: func(_ string, by terminal.CopySource) {
			if by == terminal.CopyUser {
				m.toast(i18n.T("t_terminal_toast_copied_selection"), "", "info")
			}
		},
		OnPaste: func(d transfer.Data) bool {
			return m.handleEmbeddedTerminalOnPaste(sessID, pane, d)
		},
		OnDrop: func(files []string) bool {
			if len(files) == 0 || pane.Term == nil {
				return false
			}
			if pane.ReadOnly {
				m.notifyReadOnlyBlocked(pane)
				return true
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
		OnSearch: func(s terminal.SearchStatus) {
			pane.SearchStatus = s
			if sess := m.findTerminalSession(sessID); sess != nil {
				sess.ensureSearchSignals()
				if sess.ActivePaneID == pane.ID || sess.activePane() == pane {
					sess.SearchStatus.Set(s)
				}
			}
		},
		OnHoverLink: func(link string, _ bool, _ ui.Rect) {
			pane.hoverLinkSignal().Set(link)
		},
		OnZoom: func(z terminal.Zoom) bool {
			if m.isWorkspaceMode() && m.codeWS.Data.LayoutMode == codews.LayoutCanvas {
				if z.Reset {
					m.setCanvasZoomAroundCenter(1.0)
					return true
				}
				if z.Steps != 0 {
					factor := float32(math.Pow(1.12, float64(z.Steps)))
					m.zoomCanvasByFactor(factor)
					return true
				}
			}
			return false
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

	attachTerminalOutputPreview(&opts, pane, embeddedPTYAttachConfig{
		SessionGUID: sessionGUID,
		ProfileID:   prof.ID,
		ExtraEnv:    mergedExtra,
		EnvBuilder:  envBuilder,
		ReloadEnv:   cfg.Terminal.ReloadEnvEnabled(),
		IsWSL:       spec.IsWSL,
		ResolveDir: func() string {
			if d := pane.historyDir.Load(); d != nil {
				return *d
			}
			return ""
		},
		OnInputWrite: func(b []byte, rootPID int) {
			if pane.cmdTracker == nil || pane.Elevated || len(b) == 0 {
				return
			}
			if termkit.ProcessHasActiveChild(rootPID) {
				pane.cmdTracker.Reset()
				return
			}
			for _, cmd := range pane.cmdTracker.Feed(b) {
				if mark, ok := pane.CommandHistory.RecordExplicitCommand(cmd, nil); ok {
					m.recordEmbeddedCommandToStore(pane, mark)
				}
			}
		},
		FormatExitBanner: func(code int) string {
			return formatEmbeddedExitBanner(m.cfg().Terminal.NormalizedCloseOnExit(), code)
		},
		OnProcessExit: func(code int) {
			m.updateUI(func() {
				sess := m.findTerminalSession(sessID)
				if sess == nil || sess.Panes[pane.ID] != pane {
					m.bumpFromAsync()
					return
				}
				pane.Running = false
				pane.Exited = true
				pane.ExitCode = code
				pane.Progress = termkit.ProgressReport{}
				pane.CommandHistory.MarkProcessExited(code)
				m.syncWorkspaceTaskbarProgress()
				m.onTerminalPaneExit(sessID, code)
				if shouldAutoCloseOnExit(m.cfg().Terminal.NormalizedCloseOnExit(), code, pane.ErrorMsg != "") {
					m.closeNativeTerminalPane(sessID, pane.ID)
					m.syncCardTabGroups()
					m.invalidateDockSync()
					m.ensureDockSynced()
				}
				m.syncTickNeedFlags()
				m.bumpFromAsync(&m.termRev, &m.dockRev, &m.canvasRev, &m.sidebarRev)
				if m.window() != nil || m.uiUpdateHook != nil {
					uikit.BumpChrome()
				}
			})
		},
		OnReadOnlyBlocked: func() {
			m.updateUI(func() {
				if !m.isCurrentTerminalPane(sessID, pane) {
					m.bumpFromAsync()
					return
				}
				m.notifyReadOnlyBlocked(pane)
				m.bumpFromAsync()
			})
		},
		CommandHistory: pane.CommandHistory,
		StreamCallbacks: termkit.StreamCallbacks{
			OnNotify: func(title, body string) {
				m.updateUI(func() {
					if !m.isCurrentTerminalPane(sessID, pane) {
						m.bumpFromAsync()
						return
					}
					m.onTerminalPaneNotify(sessID, title, body)
					m.bumpFromAsync(&m.termRev)
				})
			},
			OnProgress: func(rep termkit.ProgressReport) {
				m.updateUI(func() {
					if !m.isCurrentTerminalPane(sessID, pane) {
						m.bumpFromAsync()
						return
					}
					pane.Progress = rep
					m.syncWorkspaceTaskbarProgress()
					m.bumpFromAsync(&m.termRev)
				})
			},
			OnProgramStatus: func(rep termkit.ProgramStatusReport) {
				m.updateUI(func() {
					if !m.isCurrentTerminalPane(sessID, pane) {
						m.bumpFromAsync()
						return
					}
					m.onTerminalPaneProgramStatus(sessID, pane, rep)
					m.bumpFromAsync(&m.termRev)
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
				m.updateUI(func() {
					if !m.isCurrentTerminalPane(sessID, pane) {
						m.bumpFromAsync()
						return
					}
					if hasCode {
						pane.LastCmdExitCode = exitCode
						pane.HasLastCmdExit = true
					}
					m.bumpFromAsync(&m.termRev)
				})
			},
			OnCommandRecorded: func(mark termkit.CommandMark) {
				m.recordEmbeddedCommandToStore(pane, mark)
			},
			OnCWD: func(path string) {
				cleaned := strings.TrimSpace(path)
				if cleaned == "" {
					return
				}
				pane.historyDir.Store(&cleaned)
				m.updateUI(func() {
					if !m.isCurrentTerminalPane(sessID, pane) {
						m.bumpFromAsync()
						return
					}
					pane.ReportedCWD = cleaned
					m.bumpFromAsync(&m.termRev)
				})
			},
			OnMissingCommand: func(cmd string) {
				m.updateUI(func() {
					if !m.isCurrentTerminalPane(sessID, pane) {
						m.bumpFromAsync()
						return
					}
					m.onTerminalMissingCommand(pane, cmd)
					m.bumpFromAsync(&m.termRev)
				})
			},
		},
	})

	term, err := terminal.New(opts)
	if err != nil {
		if opts.Conn != nil {
			_ = opts.Conn.Close()
		}
		m.term.LibErr = err.Error()
		pane.Running = false
		pane.Exited = true
		pane.ExitCode = -1
		pane.ErrorMsg = err.Error()
		return pane, i18n.NewError("t_terminal_err_launch_embedded", "Failed to launch embedded native terminal", nil, err)
	}
	m.term.LibErr = ""
	pane.Term = term
	if opts.ResizeByConn && pane.ReconnectConn != nil {
		pane.ReconnectConn.SetFrontendResizer(term)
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

func (m *Module) handleEmbeddedTerminalClipboardPaste(sessID string, pane *embeddedTermPane, raw string) bool {
	if pane == nil {
		return false
	}
	if pane.ReadOnly {
		m.notifyReadOnlyBlocked(pane)
		return true
	}
	return m.handleEmbeddedTerminalPasteText(sessID, pane, raw)
}

func (m *Module) isCurrentTerminalPane(sessID string, pane *embeddedTermPane) bool {
	sess := m.findTerminalSession(sessID)
	return sess != nil && pane != nil && sess.Panes[pane.ID] == pane && pane.Running && !pane.Exited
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

func (m *Module) closeNativeTerminalPane(sessID, paneID string) {
	sess := m.findTerminalSession(sessID)
	if sess == nil {
		return
	}
	if _, exists := sess.Panes[paneID]; exists && (sess.paneCount() <= 1 || len(sess.Panes) <= 1) {
		m.closeTerminalSession(sessID)
		return
	}
	if pane := sess.Panes[paneID]; pane != nil {
		pane.cleanupActiveSeedFile()
		if pane.Term != nil {
			_ = pane.Term.Close()
			pane.Term = nil
		}
		delete(sess.Panes, paneID)
	}
	nextRoot, _ := termkit.RemovePane(sess.Root, paneID)
	sess.Root = nextRoot
	if sess.Root == nil || sess.Root.PaneCount() == 0 {
		m.closeTerminalSession(sessID)
		return
	}
	if sess.ActivePaneID == paneID {
		ids := sess.Root.PaneIDs()
		if len(ids) > 0 {
			sess.setActivePaneID(ids[0])
			if p := sess.Panes[sess.ActivePaneID]; p != nil {
				p.requestFocus()
			}
		}
	}
	if entry := m.term.TearOutWindows[sessID]; entry != nil {
		m.termRev.Bump()
	}
	m.syncWorkspaceTaskbarProgress()
}

func (m *Module) closeTerminalSession(sessID string) {
	idx := -1
	for i, s := range m.term.Sessions {
		if s != nil && s.ID == sessID {
			idx = i
			break
		}
	}
	if idx < 0 {
		if entry := m.term.TearOutWindows[sessID]; entry != nil {
			delete(m.term.TearOutWindows, sessID)
			if entry.Session != nil {
				for _, p := range entry.Session.Panes {
					if p != nil {
						p.cleanupActiveSeedFile()
						if p.Term != nil {
							_ = p.Term.Close()
							p.Term = nil
						}
					}
				}
			}
			if entry.Window != nil && !entry.Window.IsDestroyed() {
				entry.Closing = true
				entry.Window.Destroy()
			}
			m.syncWorkspaceTaskbarProgress()
			m.syncTickNeedFlags()
			m.termRev.Bump()
			m.dockRev.Bump()
		}
		return
	}
	sess := m.term.Sessions[idx]
	for _, p := range sess.Panes {
		if p != nil {
			p.cleanupActiveSeedFile()
		}
		if p != nil && p.Term != nil {
			_ = p.Term.Close()
			p.Term = nil
		}
	}
	m.term.Sessions = append(m.term.Sessions[:idx], m.term.Sessions[idx+1:]...)
	if m.codeWS.ActiveTermID == sessID {
		m.codeWS.ActiveTermID = ""
	}
	if m.term.ActiveSessionID == sessID {
		if len(m.term.Sessions) == 0 {
			m.term.ActiveSessionID = ""
		} else {
			if idx >= len(m.term.Sessions) {
				idx = len(m.term.Sessions) - 1
			}
			m.term.ActiveSessionID = m.term.Sessions[idx].ID
			if ap := m.term.Sessions[idx].activePane(); ap != nil {
				ap.requestFocus()
			}
		}
	}
	m.invalidateSessionByIDCache()
	m.invalidateDockSync()
	m.syncWorkspaceTaskbarProgress()
	m.syncTickNeedFlags()
}

func (m *Module) restartTerminalPane(sessID, paneID string) error {
	sess := m.findTerminalSession(sessID)
	if sess == nil {
		return i18n.NewError("t_terminal_err_session_not_found", "Terminal session not found", nil, nil)
	}
	old := sess.Panes[paneID]
	if old == nil {
		return i18n.NewError("t_terminal_err_pane_not_found", "Terminal pane not found", nil, nil)
	}
	if old.ReconnectConn != nil && !old.ReconnectConn.IsClosed() && old.Term != nil {
		if err := old.ReconnectConn.Restart(); err != nil {
			return err
		}
		old.Running = true
		old.Exited = false
		old.ExitCode = 0
		old.ErrorMsg = ""
		old.ActivityHint = ""
		old.Progress = termkit.ProgressReport{}
		old.CreatedAt = time.Now()
		sess.ActivePaneID = old.ID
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
		sess.RadarRevision++
		sess.RadarPane = nil
		sess.LastTextHash, sess.LastTextLen = 0, 0
		sess.LastActiveAt = time.Now()
		m.syncWorkspaceTaskbarProgress()
		m.syncTickNeedFlags()
		old.ViewHandle.Focus()
		return nil
	}

	dir := old.currentDir()
	old.Running = false
	old.Exited = true
	sess.Activity = "exited"
	if old.Term != nil {
		_ = old.Term.Close()
		old.Term = nil
	}
	var seedHistory []string
	if !old.Elevated && old.CommandHistory != nil {
		seedHistory = old.CommandHistory.ExportSafeCommands(termkit.MaxWindowCommandHistory)
	}
	fresh, err := m.createTerminalPaneWithSeed(sess.ID, old.Profile, dir, old.Command, old.Env, old.Title, old.LaunchOpts, old.ExtraEnv, old.ID, seedHistory)
	if err != nil {
		return err
	}
	sess.Panes[old.ID] = fresh
	sess.ActivePaneID = old.ID
	fresh.ActivityHint = ""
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
	sess.RadarRevision++
	sess.RadarPane = nil
	sess.LastTextHash, sess.LastTextLen = 0, 0
	sess.LastActiveAt = time.Now()
	m.syncWorkspaceTaskbarProgress()
	m.syncTickNeedFlags()
	fresh.requestFocus()
	return nil
}

func (m *Module) openPaneInExternalWT(sess *embeddedTermSession, pane *embeddedTermPane, splitMode string) error {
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
	if splitMode == "" && m.host != nil && m.host.Terminal() != nil {
		return m.host.Terminal().Open(host.TerminalLaunchRequest{
			Title:         title,
			WorkDir:       pane.currentDir(),
			WTProfile:     pane.Spec.WTProfile,
			Env:           pane.Env,
			ForceExternal: true,
		})
	}
	launcher := m.term.ExternalLauncher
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

func (m *Module) selectTerminalSession(sessID string) {
	sess := m.findTerminalSession(sessID)
	if sess == nil {
		return
	}
	if sess.isLazyStandby() {
		m.materializeLazySession(sess)
	}
	m.term.ActiveSessionID = sess.ID
	sess.LastActiveAt = time.Now()
	m.markSessionSeen(sess)
	if ap := sess.activePane(); ap != nil {
		ap.requestFocus()
	}
}

const (
	embeddedTermAlertCooldown    = 5 * time.Second
	embeddedTermTypingBellWindow = 1200 * time.Millisecond
)

func (m *Module) markSessionSeen(sess *embeddedTermSession) {
	if sess == nil {
		return
	}
	if !sess.NeedsAttention && sess.AttentionReason == "" && sess.AttentionKind == "" && sess.Activity != "attention" {
		return
	}
	sess.NeedsAttention = false
	sess.AttentionReason = ""
	sess.AttentionKind = ""
	sess.AttentionAt = time.Time{}
	sess.WorkCyclePending = false
	sess.RadarRevision++
	if sess.Activity == "attention" {
		if sess.hasRunningPane() {
			sess.Activity = "idle"
		} else {
			sess.Activity = "exited"
		}
	}
}

func hasExplicitTerminalAlert(s *embeddedTermSession) bool {
	return hasVisibleTerminalAlert(s, false)
}

func hasVisibleTerminalAlert(s *embeddedTermSession, idleFallback bool) bool {
	if s == nil || !s.NeedsAttention {
		return false
	}
	if s.AttentionKind == "idle" {
		return idleFallback
	}
	return true
}

func (m *Module) hasVisibleTerminalAlert(s *embeddedTermSession) bool {
	return hasVisibleTerminalAlert(s, m.cfg().Terminal.IdleAttentionFallback)
}

func (m *Module) isMainWindowInteractable() bool {
	if !m.disableDesktop() && m.host != nil {
		if win := m.host.Window(); win != nil {
			if win.IsMinimized() || !win.IsVisible() {
				return false
			}
			return win.IsFocused()
		}
	}
	return true
}

func (m *Module) isSessionDirectlyFocused(sessID string) bool {
	if m.focusContext == nil || !m.isMainWindowInteractable() || !m.isWorkspaceMode() {
		return false
	}
	sess := m.findTerminalSession(sessID)
	if sess == nil {
		return false
	}
	for _, pane := range sess.Panes {
		if pane != nil && pane.ViewHandle.Focused() {
			return true
		}
	}
	return false
}

func (m *Module) emitTerminalGentleReminder(sess *embeddedTermSession, kind, rawTitle, rawBody string, focusedNow bool) {
	if sess == nil || sess.IsService {
		return
	}
	cfg := m.cfg()
	if !cfg.Terminal.BellNotifyEnabled() {
		return
	}

	now := time.Now()
	if !sess.LastAlertSoundAt.IsZero() && now.Sub(sess.LastAlertSoundAt) < embeddedTermAlertCooldown {
		return
	}
	sess.LastAlertSoundAt = now

	winActive := m.isMainWindowInteractable()
	soundOn := cfg.Terminal.NotifySoundEnabled()

	if soundOn && !m.isDemo() && !m.disableDesktop() {
		termkit.PlayBellSound(cfg.Terminal.BellSounds)
	}

	if focusedNow && winActive {
		return
	}

	sessID := sess.ID
	sessName := sess.displayTitle()
	toastTitle := i18n.Tf("t_term_alert_toast_title", i18n.Args{"name": sessName})
	toastDesc := strings.TrimSpace(rawBody)
	if t := strings.TrimSpace(rawTitle); t != "" {
		if toastDesc != "" && !strings.EqualFold(t, toastDesc) {
			toastDesc = t + " · " + toastDesc
		} else {
			toastDesc = t
		}
	}
	if toastDesc == "" {
		switch kind {
		case "bell":
			toastDesc = i18n.T("t_term_alert_desc_bell")
		case "notify":
			toastDesc = i18n.T("t_term_alert_desc_notify")
		case "action_required":
			toastDesc = firstNonEmpty(sess.AttentionReason, i18n.T("t_termcmd_radar_waiting_reason"))
		case "ready":
			toastDesc = i18n.T("t_term_alert_desc_ready")
		case "exit_error":
			toastDesc = firstNonEmpty(sess.AttentionReason, i18n.T("t_term_alert_desc_exit"))
		default:
			toastDesc = firstNonEmpty(sess.AttentionReason, i18n.T("t_term_alert_desc_done"))
		}
	}

	notifLevel := "info"
	if kind == "exit_error" {
		notifLevel = "warning"
	}
	m.notify(host.NotificationSpec{
		ID:          "term-alert-" + string(m.ID()) + "-" + sessID,
		Category:    "terminal",
		Title:       toastTitle,
		Body:        toastDesc,
		Level:       notifLevel,
		ToastKind:   "bell",
		ActionLabel: i18n.T("t_term_alert_action_view"),
		Timeout:     4200 * time.Millisecond,
		Silent:      true,
		FlashFrame:  true,
		OnClick: func() {
			m.FocusTerminalSession(sessID)
		},
	})
}

func (m *Module) onTerminalPaneTitle(sessID, title string) {
	sess := m.findTerminalSession(sessID)
	if sess == nil || sess.IsService {
		return
	}
	sess.RadarRevision++
	state, kind, _ := termkit.DetectTitleActivityKind(title)
	if ap := sess.activePane(); ap != nil {
		ap.ActivityHint = state
	}
	if state == "" {
		return
	}
	now := time.Now()
	switch state {
	case "working":
		sess.Activity = "working"
		sess.EverWorked = true
		sess.WorkCyclePending = true
		sess.NeedsAttention = false
		sess.AttentionReason = ""
		sess.AttentionKind = ""
		sess.LastOutputAt = now
	case "attention":
		prev := sess.Activity
		if kind == "ready" {
			if prev != "working" && !sess.WorkCyclePending {
				sess.Activity = "idle"
				return
			}
			sess.WorkCyclePending = false
		}
		focusedNow := m.isSessionDirectlyFocused(sess.ID)
		reason := i18n.T("t_termcmd_radar_ready_reason")
		if kind == "action_required" {
			reason = i18n.T("t_termcmd_radar_waiting_reason")
		}
		if !focusedNow {
			sess.Activity = "attention"
			sess.NeedsAttention = true
			sess.AttentionKind = kind
			sess.AttentionReason = reason
			sess.AttentionAt = now
			m.emitTerminalGentleReminder(sess, kind, "", reason, false)
		} else {
			sess.Activity = "idle"
			if prev == "working" || kind == "action_required" {
				m.emitTerminalGentleReminder(sess, kind, "", reason, true)
			}
		}
	}
}

func (m *Module) onTerminalPaneBell(sessID, reason string) {
	sess := m.findTerminalSession(sessID)
	if sess == nil || sess.IsService {
		return
	}
	focusedNow := m.isSessionDirectlyFocused(sess.ID)
	now := time.Now()
	if focusedNow && !sess.LastUserInputAt.IsZero() && now.Sub(sess.LastUserInputAt) < embeddedTermTypingBellWindow {
		return
	}
	sess.RadarRevision++
	sess.WorkCyclePending = false
	msg := firstNonEmpty(reason, i18n.T("t_termcmd_radar_bell_reason"))
	if !focusedNow {
		sess.Activity = "attention"
		sess.NeedsAttention = true
		sess.AttentionKind = "bell"
		sess.AttentionReason = msg
		sess.AttentionAt = now
	} else if sess.Activity == "working" {
		sess.Activity = "idle"
	}
	m.emitTerminalGentleReminder(sess, "bell", "", msg, focusedNow)
}

func (m *Module) onTerminalPaneNotify(sessID, title, body string) {
	sess := m.findTerminalSession(sessID)
	if sess == nil || sess.IsService {
		return
	}
	sess.RadarRevision++
	sess.WorkCyclePending = false
	t := strings.TrimSpace(title)
	b := strings.TrimSpace(body)
	reason := firstNonEmpty(t, b, i18n.T("t_termcmd_radar_notify_reason"))
	if t != "" && b != "" && !strings.EqualFold(t, b) {
		reason = t + " · " + b
	}
	focusedNow := m.isSessionDirectlyFocused(sess.ID)
	if !focusedNow {
		sess.Activity = "attention"
		sess.NeedsAttention = true
		sess.AttentionKind = "notify"
		sess.AttentionReason = reason
		sess.AttentionAt = time.Now()
	} else if sess.Activity == "working" {
		sess.Activity = "idle"
	}
	m.emitTerminalGentleReminder(sess, "notify", t, b, focusedNow)
}

func (m *Module) onTerminalPaneProgramStatus(sessID string, pane *embeddedTermPane, rep termkit.ProgramStatusReport) {
	sess := m.findTerminalSession(sessID)
	if sess == nil || sess.IsService {
		return
	}
	if pane == nil {
		pane = sess.activePane()
	}
	sess.RadarRevision++
	now := time.Now()
	switch rep.State {
	case termkit.ProgramStatusWorking:
		if pane != nil {
			pane.ActivityHint = "working"
			if rep.HasProgress {
				pane.Progress = termkit.ProgressReport{State: termkit.ProgressNormal, Percent: rep.Progress}
				m.syncWorkspaceTaskbarProgress()
			}
		}
		sess.Activity = "working"
		sess.EverWorked = true
		sess.WorkCyclePending = true
		sess.NeedsAttention = false
		sess.AttentionReason = ""
		sess.AttentionKind = ""
		sess.LastOutputAt = now

	case termkit.ProgramStatusWaiting:
		if pane != nil {
			pane.ActivityHint = "attention"
		}
		sess.WorkCyclePending = false
		focusedNow := m.isSessionDirectlyFocused(sess.ID)
		reason := firstNonEmpty(rep.Summary(), i18n.T("t_termcmd_radar_waiting_reason"))
		if !focusedNow {
			sess.Activity = "attention"
			sess.NeedsAttention = true
			sess.AttentionKind = "action_required"
			sess.AttentionReason = reason
			sess.AttentionAt = now
			m.emitTerminalGentleReminder(sess, "action_required", rep.Title, rep.Message, false)
		} else {
			sess.Activity = "idle"
			m.emitTerminalGentleReminder(sess, "action_required", rep.Title, rep.Message, true)
		}

	case termkit.ProgramStatusDone:
		if pane != nil {
			pane.ActivityHint = "attention"
			if pane.Progress.State != termkit.ProgressCleared {
				pane.Progress = termkit.ProgressReport{}
				m.syncWorkspaceTaskbarProgress()
			}
		}
		prev := sess.Activity
		if prev != "working" && !sess.WorkCyclePending {
			sess.Activity = "idle"
			return
		}
		sess.WorkCyclePending = false
		focusedNow := m.isSessionDirectlyFocused(sess.ID)
		reason := firstNonEmpty(rep.Summary(), i18n.T("t_termcmd_radar_ready_reason"))
		if !focusedNow {
			sess.Activity = "attention"
			sess.NeedsAttention = true
			sess.AttentionKind = "ready"
			sess.AttentionReason = reason
			sess.AttentionAt = now
			m.emitTerminalGentleReminder(sess, "ready", rep.Title, rep.Message, false)
		} else {
			sess.Activity = "idle"
			if prev == "working" {
				m.emitTerminalGentleReminder(sess, "ready", rep.Title, rep.Message, true)
			}
		}

	case termkit.ProgramStatusError:
		if pane != nil {
			pane.ActivityHint = "attention"
			if pane.Progress.State != termkit.ProgressCleared {
				pane.Progress = termkit.ProgressReport{State: termkit.ProgressError, Percent: max(pane.Progress.Percent, 10)}
				m.syncWorkspaceTaskbarProgress()
			}
		}
		sess.WorkCyclePending = false
		focusedNow := m.isSessionDirectlyFocused(sess.ID)
		reason := firstNonEmpty(rep.Summary(), i18n.T("t_term_alert_desc_exit"))
		if !focusedNow {
			sess.Activity = "attention"
			sess.NeedsAttention = true
			sess.AttentionKind = "exit_error"
			sess.AttentionReason = reason
			sess.AttentionAt = now
			m.emitTerminalGentleReminder(sess, "exit_error", rep.Title, rep.Message, false)
		} else {
			sess.Activity = "idle"
			m.emitTerminalGentleReminder(sess, "exit_error", rep.Title, rep.Message, true)
		}

	case termkit.ProgramStatusIdle, termkit.ProgramStatusClear:
		if pane != nil {
			pane.ActivityHint = ""
			if rep.State == termkit.ProgramStatusClear && pane.Progress.State != termkit.ProgressCleared {
				pane.Progress = termkit.ProgressReport{}
				m.syncWorkspaceTaskbarProgress()
			}
		}
		if !hasExplicitTerminalAlert(sess) && sess.Activity == "working" {
			sess.Activity = "idle"
		}
	}
}

func (m *Module) onTerminalPaneExit(sessID string, code int) {
	sess := m.findTerminalSession(sessID)
	if sess == nil || sess.IsService {
		return
	}
	sess.RadarRevision++
	if !sess.hasRunningPane() {
		prevWorked := sess.EverWorked || sess.Activity == "working"
		sess.Activity = "exited"
		sess.WorkCyclePending = false
		focusedNow := m.isSessionDirectlyFocused(sess.ID)
		if code != 0 {
			sess.NeedsAttention = true
			sess.AttentionKind = "exit_error"
			sess.AttentionReason = i18n.Tf("t_terminal_pane_exited_with_code", i18n.Args{"code": code})
			sess.AttentionAt = time.Now()
			m.emitTerminalGentleReminder(sess, "exit_error", "", sess.AttentionReason, focusedNow)
			return
		}
		if !focusedNow && prevWorked {
			sess.NeedsAttention = true
			sess.AttentionKind = "exit_ok"
			sess.AttentionReason = i18n.T("t_termcmd_radar_exited_ok")
			sess.AttentionAt = time.Now()
			m.emitTerminalGentleReminder(sess, "exit_ok", "", sess.AttentionReason, false)
		}
	}
}

func (m *Module) handleTerminalPaneKey(sessID, paneID string, mods ui.Modifiers, key ui.Key) bool {
	sess := m.findTerminalSession(sessID)
	if sess == nil {
		return false
	}
	pane := sess.Panes[paneID]
	if pane == nil {
		pane = sess.activePane()
	}

	if pane != nil && (pane.Exited || (pane.ReconnectConn != nil && pane.ReconnectConn.IsExited())) {
		if mods == 0 && key == ui.KeyEnter {
			if err := m.restartTerminalPane(sessID, pane.ID); err != nil {
				m.toast(i18n.T("t_terminal_toast_restart_failed_short"), i18n.FormatError(err), "error")
			}
			return true
		}
		if mods == ui.Ctrl && key == ui.KeyD {
			m.closeNativeTerminalPane(sessID, pane.ID)
			m.syncCardTabGroups()
			m.ensureDockSynced()
			return true
		}
	}

	// 自定义键位优先于内置默认快捷键；若显式配置为 KeyActionUnbound，则直接放行透传给终端而不触发内置默认动作。
	if kb, ok := termtheme.MatchCustomKeybinding(mods, key, m.cfg().Terminal.Keybindings); ok {
		if strings.EqualFold(strings.TrimSpace(kb.Action), termkit.KeyActionUnbound) {
			return false
		}
		if m.executeCustomEmbeddedKeybinding(kb, sess, pane, paneID) {
			return true
		}
	}

	if (mods == ui.Ctrl || mods == ui.Cmd) && key == ui.KeyF {
		m.openEmbeddedTerminalSearch(sess)
		return true
	}
	if mods == (ui.Ctrl|ui.Shift) && key == ui.KeyH {
		m.OpenEmbeddedCommandHistoryModal(sess, pane)
		return true
	}
	if mods == 0 && key == ui.KeyEscape && sess.isSearchOpen() {
		m.closeEmbeddedTerminalSearch(sess)
		return true
	}

	if mods == (ui.Alt|ui.Shift) && key == ui.KeyEqual {
		m.splitEmbeddedOrDockPane(sess, pane, termkit.SplitHorizontal)
		return true
	}
	if mods == (ui.Alt|ui.Shift) && key == ui.KeyMinus {
		m.splitEmbeddedOrDockPane(sess, pane, termkit.SplitVertical)
		return true
	}
	if mods == (ui.Ctrl|ui.Shift) && key == ui.KeyW {
		m.closeNativeTerminalPane(sessID, paneID)
		m.syncCardTabGroups()
		m.ensureDockSynced()
		return true
	}
	if mods == (ui.Ctrl|ui.Shift) && key == ui.KeyT {
		m.launchNewTerminalForSession(sess)
		return true
	}
	if mods == (ui.Ctrl|ui.Shift) && key == ui.KeyK && pane != nil {
		pane.clearTerminalScreen()
		return true
	}
	if mods == ui.Ctrl && (key == ui.KeyUp || key == ui.KeyDown) && pane != nil && pane.Term != nil {
		if m.jumpEmbeddedPaneCommandBlock(pane, key == ui.KeyUp) {
			return true
		}
	}
	if mods == (ui.Ctrl|ui.Shift) && key == ui.KeyA && pane != nil {
		m.copyEmbeddedPaneAllText(pane)
		return true
	}
	if mods == ui.Alt && sess.paneCount() > 1 && (key == ui.KeyLeft || key == ui.KeyRight) {
		delta := 1
		if key == ui.KeyLeft {
			delta = -1
		}
		nextID := sess.Root.AdjacentPane(paneID, delta)
		if nextID != "" && nextID != paneID {
			sess.setActivePaneID(nextID)
			if np := sess.Panes[nextID]; np != nil {
				np.ViewHandle.Focus()
			}
			m.termRev.Bump()
			return true
		}
	}
	sess.LastUserInputAt = time.Now()
	m.markSessionSeen(sess)
	return false
}

func (m *Module) executeCustomEmbeddedKeybinding(
	kb appcfg.TerminalKeybinding,
	sess *embeddedTermSession,
	pane *embeddedTermPane,
	paneID string,
) bool {
	switch strings.ToLower(strings.TrimSpace(kb.Action)) {
	case termkit.KeyActionUnbound:
		return false
	case termkit.KeyActionInsertNewline:
		if pane == nil || pane.Term == nil {
			return false
		}
		if pane.ReadOnly {
			m.notifyReadOnlyBlocked(pane)
			return true
		}
		rootPID := 0
		if pane.RootPID != nil {
			rootPID = pane.RootPID()
		}
		pane.Term.Send(termkit.ResolveInsertNewlineBytes(pane.Spec, rootPID))
		sess.LastUserInputAt = time.Now()
		m.markSessionSeen(sess)
		return true
	case termkit.KeyActionSendInput:
		if pane == nil || pane.Term == nil {
			return false
		}
		if pane.ReadOnly {
			m.notifyReadOnlyBlocked(pane)
			return true
		}
		data := termkit.DecodeSendInput(kb.Input)
		if len(data) == 0 {
			return false
		}
		pane.Term.Send(data)
		sess.LastUserInputAt = time.Now()
		m.markSessionSeen(sess)
		return true
	case termkit.KeyActionSplitH, termkit.KeyActionSplitLeft, termkit.KeyActionSplitRight:
		m.splitEmbeddedOrDockPane(sess, pane, termkit.SplitHorizontal)
		return true
	case termkit.KeyActionSplitV, termkit.KeyActionSplitUp, termkit.KeyActionSplitDown:
		m.splitEmbeddedOrDockPane(sess, pane, termkit.SplitVertical)
		return true
	case termkit.KeyActionClosePane:
		m.closeNativeTerminalPane(sess.ID, paneID)
		m.syncCardTabGroups()
		m.ensureDockSynced()
		return true
	case termkit.KeyActionCloseOtherPanes:
		m.closeOtherEmbeddedPanes(sess, paneID)
		return true
	case termkit.KeyActionNewTab:
		m.launchNewTerminalForSession(sess)
		return true
	case termkit.KeyActionSearch:
		m.openEmbeddedTerminalSearch(sess)
		return true
	case termkit.KeyActionSearchCommandHistory:
		m.OpenEmbeddedCommandHistoryModal(sess, pane)
		return true
	case termkit.KeyActionClearScreen:
		if pane == nil {
			return false
		}
		pane.clearTerminalScreen()
		return true
	case termkit.KeyActionClearScrollback:
		if pane == nil {
			return false
		}
		pane.clearTerminalScrollback()
		return true
	case termkit.KeyActionCopyAll:
		if pane == nil {
			return false
		}
		m.copyEmbeddedPaneAllText(pane)
		return true
	case termkit.KeyActionCopyLastOutput:
		if pane == nil {
			return false
		}
		m.copyEmbeddedPaneLastOutput(pane)
		return true
	case termkit.KeyActionToggleReadOnly:
		if pane == nil {
			return false
		}
		m.toggleEmbeddedPaneReadOnly(pane)
		return true
	case termkit.KeyActionRestartConnection:
		if pane == nil {
			return false
		}
		if err := m.restartTerminalPane(sess.ID, pane.ID); err != nil {
			m.toast(i18n.T("t_terminal_toast_restart_failed_short"), i18n.FormatError(err), "error")
		}
		return true
	case termkit.KeyActionOpenCWD:
		if pane == nil {
			return false
		}
		m.openEmbeddedPaneCWD(pane)
		return true
	case termkit.KeyActionExportBuffer:
		if pane == nil {
			return false
		}
		m.exportEmbeddedPaneBuffer(pane)
		return true
	case termkit.KeyActionSwapPaneNext:
		return m.swapEmbeddedPaneNext(sess, paneID)
	case termkit.KeyActionToggleSplitOrientation:
		return m.flipEmbeddedSplitOrientation(sess, paneID)
	case termkit.KeyActionFocusLeft, termkit.KeyActionFocusRight, termkit.KeyActionFocusUp, termkit.KeyActionFocusDown:
		if sess.Root == nil || sess.paneCount() <= 1 {
			return false
		}
		dir := termkit.FocusRight
		switch strings.ToLower(strings.TrimSpace(kb.Action)) {
		case termkit.KeyActionFocusLeft:
			dir = termkit.FocusLeft
		case termkit.KeyActionFocusUp:
			dir = termkit.FocusUp
		case termkit.KeyActionFocusDown:
			dir = termkit.FocusDown
		}
		if nextID := sess.Root.MoveFocusGeometric(paneID, dir); nextID != "" && nextID != paneID {
			sess.setActivePaneID(nextID)
			if np := sess.Panes[nextID]; np != nil {
				np.ViewHandle.Focus()
			}
			m.termRev.Bump()
			return true
		}
		return false
	case termkit.KeyActionFocusPrev:
		if sess.Root == nil || sess.paneCount() <= 1 {
			return false
		}
		if nextID := sess.Root.AdjacentPane(paneID, -1); nextID != "" && nextID != paneID {
			sess.setActivePaneID(nextID)
			if np := sess.Panes[nextID]; np != nil {
				np.ViewHandle.Focus()
			}
			m.termRev.Bump()
			return true
		}
		return false
	case termkit.KeyActionResizeLeft, termkit.KeyActionResizeRight, termkit.KeyActionResizeUp, termkit.KeyActionResizeDown:
		if sess.Root == nil || sess.paneCount() <= 1 {
			return false
		}
		dir := termkit.FocusRight
		switch strings.ToLower(strings.TrimSpace(kb.Action)) {
		case termkit.KeyActionResizeLeft:
			dir = termkit.FocusLeft
		case termkit.KeyActionResizeUp:
			dir = termkit.FocusUp
		case termkit.KeyActionResizeDown:
			dir = termkit.FocusDown
		}
		return sess.Root.ResizePane(paneID, dir, 5)
	case termkit.KeyActionToggleShader:
		m.cycleTerminalShaderPreset()
		return true
	case termkit.KeyActionToggleServiceDrawer:
		if m.codeWS.Data.LayoutMode == codews.LayoutDock {
			m.codeWS.Data.Dock.BottomCollapsed = !m.codeWS.Data.Dock.BottomCollapsed
			if m.codeWS.Data.Dock.BottomCollapsed {
				m.codeWS.Data.Dock.BottomMaximized = false
			}
			m.saveCodeWorkspaceAsync()
			return true
		}
	}
	return false
}

func (m *Module) splitEmbeddedOrDockPane(sess *embeddedTermSession, pane *embeddedTermPane, axis termkit.SplitAxis) {
	m.splitEmbeddedOrDockPaneWithTarget(sess, pane, axis, "", "")
}

func (m *Module) splitEmbeddedOrDockPaneWithTarget(sess *embeddedTermSession, pane *embeddedTermPane, axis termkit.SplitAxis, target, agentID string) {
	if sess == nil {
		return
	}
	if m.codeWS.Data.LayoutMode == codews.LayoutDock && axis == termkit.SplitHorizontal {
		hostID := m.findCardHostForSession(sess.ID)
		if hostID == "" {
			hostID = sess.ID
		}
		if m.codeWS.DockPlacement[hostID] == "bottom" {
			if z := m.findDockBottomZoneByPane(hostID); z != nil {
				m.splitDockBottomZoneWith(z.ID, target, agentID)
				return
			}
		}
	}
	if err := m.splitEmbeddedTerminalPaneWithTarget(sess, pane, axis, target, agentID); err != nil {
		titleKey := "t_terminal_toast_split_h_failed"
		if axis == termkit.SplitVertical {
			titleKey = "t_terminal_toast_split_v_failed"
		}
		m.toast(i18n.T(titleKey), i18n.FormatError(err), "error")
	}
}

func (m *Module) splitEmbeddedTerminalPane(sess *embeddedTermSession, cur *embeddedTermPane, axis termkit.SplitAxis) error {
	return m.splitEmbeddedTerminalPaneWithTarget(sess, cur, axis, "", "")
}

func (m *Module) splitEmbeddedTerminalPaneWithTarget(sess *embeddedTermSession, cur *embeddedTermPane, axis termkit.SplitAxis, target, agentID string) error {
	if sess == nil {
		return i18n.NewError("t_terminal_err_session_not_found", "Terminal session not found", nil, nil)
	}
	if cur == nil {
		cur = sess.activePane()
	}
	if cur == nil {
		return i18n.NewError("t_terminal_err_no_pane_to_split", "No active terminal pane to split", nil, nil)
	}

	srcProf := cur.Profile
	srcEnv := cur.Env
	prof := cur.Profile
	env := cur.Env
	workDir := cur.currentDir()
	command := ""
	initialTitle := ""
	launchOpts := cur.LaunchOpts

	if strings.TrimSpace(target) != "" {
		resolvedProf, isWSL, resolvedEnv, err := m.workspaceResolveTerminalTarget(target)
		if err != nil {
			return err
		}
		prof = resolvedProf
		env = resolvedEnv
		if workDir != "" {
			if isWSL {
				if _, unixPath, ok := envscan.ToWSLUnixPath(workDir); ok {
					workDir = unixPath
				} else if wslDir, ok := termkit.WindowsToWSLPath(workDir); ok {
					workDir = wslDir
				}
			} else {
				winEnv := env
				if winEnv.Distro == "" {
					srcDistro := firstNonEmpty(srcProf.Distro, srcEnv.Distro, sess.Profile.Distro, sess.Env.Distro)
					if srcDistro == "" && srcEnv.HomeDir != "" {
						srcDistro, _, _ = envscan.ToWSLUnixPath(srcEnv.HomeDir)
					}
					if srcDistro == "" {
						if af := m.activeCodeFolder(); af != nil {
							srcDistro, _, _ = envscan.ToWSLUnixPath(af.Path)
						}
					}
					winEnv.Distro = srcDistro
				}
				workDir = resolveSafeWindowsWorkDir(workDir, winEnv)
			}
		}
		if !isWSL && m.confirmCompatibleWindowsShell(prof, workDir, func(profileID string) {
			if err := m.splitEmbeddedTerminalPaneWithTarget(sess, cur, axis, "profile:"+profileID, agentID); err != nil {
				titleKey := "t_terminal_toast_split_h_failed"
				if axis == termkit.SplitVertical {
					titleKey = "t_terminal_toast_split_v_failed"
				}
				m.toast(i18n.T(titleKey), i18n.FormatError(err), "error")
			}
		}) {
			return nil
		}
	}
	if aid := strings.TrimSpace(agentID); aid != "" && aid != "shell" {
		preset := termkit.FindAgentPreset(aid)
		if preset.Command != "" {
			command = preset.Command
		}
		if preset.ShortLabel != "" {
			initialTitle = preset.ShortLabel
		}
		launchOpts.SanitizeAgentID = aid
	}

	newPane, err := m.createTerminalPaneWithOptsAndEnv(sess.ID, prof, workDir, command, env, initialTitle, launchOpts, cur.ExtraEnv, "")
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
	sess.setActivePaneID(newPane.ID)
	sess.LastActiveAt = time.Now()
	newPane.requestFocus()
	m.termRev.Bump()
	return nil
}

func (m *Module) launchNewTerminalForSession(sess *embeddedTermSession) {
	if sess == nil {
		return
	}
	if m.codeWS.Data.LayoutMode == codews.LayoutDock {
		hostID := m.findCardHostForSession(sess.ID)
		if hostID == "" {
			hostID = sess.ID
		}
		if m.codeWS.DockPlacement[hostID] == "bottom" {
			m.launchDockPresetTerminal("bottom")
			return
		}
		slot := "top"
		if m.codeWS.DockFocusedStackID != "" {
			slot = "top:" + m.codeWS.DockFocusedStackID
		}
		m.launchDockPresetTerminal(slot)
		return
	}
	target := "win"
	if isSessionWSL(sess) {
		if d := strings.TrimSpace(firstNonEmpty(sess.Profile.Distro, sess.Env.Distro)); d != "" {
			target = "wsl:" + d
		} else {
			target = "wsl"
		}
	}
	_ = m.launchWorkspaceTerminalWithSlot("shell", "", "", target, false, "")
}

func (m *Module) hasFocusedEmbeddedTerminal() bool {
	for _, s := range m.term.Sessions {
		if s == nil {
			continue
		}
		if s.SearchInput != nil && s.SearchInput.Focused() {
			return true
		}
		for _, p := range s.Panes {
			if p != nil && (p.ViewHandle.Focused() || p.ViewHandle.FocusWithin()) {
				return true
			}
		}
	}
	return false
}

func (m *Module) closeAllEmbeddedTerminals() {
	for _, s := range m.term.Sessions {
		if s == nil {
			continue
		}
		for _, p := range s.Panes {
			if p != nil && p.Term != nil {
				_ = p.Term.Close()
				p.Term = nil
			}
		}
	}
	m.term.Sessions = nil
	m.term.ActiveSessionID = ""
	m.invalidateSessionByIDCache()
	m.invalidateDockSync()
	m.syncWorkspaceTaskbarProgress()
	m.syncTickNeedFlags()
}

// --- Terminal theme & appearance resolution ---

func (m *Module) resolveTerminalThemes() (light, dark *terminal.Theme) {
	return m.term.ThemeCache.Resolve(m.cfg(), m.term.CustomSchemes, m.term.CustomSchemesRev)
}

func (m *Module) activeTerminalBackground(appDark bool) style.Color {
	lightTh, darkTh := m.resolveTerminalThemes()
	return termtheme.Active(lightTh, darkTh, appDark).Background
}

func (m *Module) captureTerminalAppearanceFingerprints() {
	cfg := m.cfg()
	m.term.LastThemeFP = cfg.Terminal.ThemeFingerprint(cfg.EffectiveThemeBrightness())
	m.term.LastFontFP = cfg.Terminal.FontFingerprint()
	m.term.LastCursorFP = cfg.Terminal.CursorFingerprint()
	m.term.LastInterFP = cfg.Terminal.InteractionFingerprint()
	m.term.LastScrollMult = cfg.Terminal.EffectiveScrollMultiplier()
}

func (m *Module) syncTerminalAppearanceOnConfigChange(reason string) {
	cfg := m.cfg()
	themeFP := cfg.Terminal.ThemeFingerprint(cfg.EffectiveThemeBrightness())
	fontFP := cfg.Terminal.FontFingerprint()
	cursorFP := cfg.Terminal.CursorFingerprint()
	interFP := cfg.Terminal.InteractionFingerprint()
	scrollMult := cfg.Terminal.EffectiveScrollMultiplier()

	themeChanged := reason == "terminal_themes" || themeFP != m.term.LastThemeFP
	fontChanged := fontFP != m.term.LastFontFP
	cursorChanged := cursorFP != m.term.LastCursorFP
	interChanged := interFP != m.term.LastInterFP
	scrollChanged := scrollMult != m.term.LastScrollMult
	if !themeChanged && !fontChanged && !cursorChanged && !interChanged && !scrollChanged {
		return
	}
	if reason == "terminal_themes" {
		m.reloadCustomTerminalSchemes()
	}
	var lightTh, darkTh *terminal.Theme
	if themeChanged {
		lightTh, darkTh = m.resolveTerminalThemes()
		m.term.LastThemeFP = themeFP
	}
	var font terminal.Font
	if fontChanged {
		font = m.resolveTerminalFont()
		m.term.LastFontFP = fontFP
	}
	var cursorSeq []byte
	if cursorChanged {
		cursorSeq = m.resolveTerminalCursorDECSCUSR()
		m.term.LastCursorFP = cursorFP
	}
	var mc float32
	var cos terminal.CopyOnSelect
	if interChanged {
		mc = m.resolveTerminalContrast()
		cos = m.resolveTerminalCopyOnSelect()
		m.term.LastInterFP = interFP
	}
	var sm terminal.ScrollMultiplier
	if scrollChanged {
		sm = m.resolveTerminalScrollMultiplier()
		m.term.LastScrollMult = scrollMult
	}
	for _, s := range m.term.Sessions {
		if s == nil {
			continue
		}
		for _, p := range s.Panes {
			if p == nil || p.Term == nil {
				continue
			}
			if themeChanged {
				p.Term.SetTheme(lightTh, darkTh)
			}
			if fontChanged {
				p.Term.SetFont(font)
			}
			if interChanged {
				p.Term.SetMinimumContrast(mc)
				p.Term.SetCopyOnSelect(cos)
			}
			if scrollChanged {
				p.Term.SetScrollMultiplier(sm)
			}
			if cursorChanged && len(cursorSeq) > 0 {
				p.Term.Feed(cursorSeq)
			}
		}
	}
}

func (m *Module) resolveTerminalCursorDECSCUSR() []byte {
	noBlink := m.cfg().Terminal.CursorNoBlink
	var code byte
	switch m.resolveTerminalCursorStyle() {
	case terminal.CursorBlock:
		if noBlink {
			code = '2'
		} else {
			code = '1'
		}
	case terminal.CursorUnderline:
		if noBlink {
			code = '4'
		} else {
			code = '3'
		}
	default:
		if noBlink {
			code = '6'
		} else {
			code = '5'
		}
	}
	return []byte{'\x1b', '[', code, ' ', 'q'}
}

func (m *Module) resolveTerminalFont() terminal.Font {
	cfg := m.cfg()
	primary := strings.TrimSpace(cfg.Terminal.FontFamily)
	if primary == "" {
		primary = "Maple Mono NF CN"
	}
	fallback := strings.TrimSpace(cfg.Terminal.FallbackFonts)
	if fallback == "" {
		fallback = "Cascadia Code, Consolas, Microsoft YaHei UI, monospace"
	}
	sz := cfg.Terminal.FontSize
	if sz < 10 || sz > 24 {
		sz = appcfg.DefaultTerminalFontSize
	}
	weight := cfg.Terminal.FontWeight
	if weight < 100 || weight > 900 {
		weight = 400
	}
	lh := cfg.Terminal.LineHeight
	if lh < 0.95 || lh > 1.80 {
		lh = 1.15
	}
	cw := cfg.Terminal.CellWidth
	if cw < 0.90 || cw > 1.30 {
		cw = 1.00
	}
	var features []string
	if cfg.Terminal.DisableLigatures {
		features = append(features, "-calt", "-liga")
	}
	if extra := strings.TrimSpace(cfg.Terminal.FontFeatures); extra != "" {
		for _, tok := range strings.FieldsFunc(extra, func(r rune) bool {
			return r == ',' || r == ' ' || r == ';'
		}) {
			if t := strings.TrimSpace(tok); t != "" {
				features = append(features, t)
			}
		}
	}
	return terminal.Font{
		Family:     termkit.ComposeFontStack(primary, fallback),
		Size:       sz,
		Weight:     weight,
		LineHeight: lh,
		CellWidth:  cw,
		Features:   features,
	}
}

func (m *Module) resolveTerminalCursorStyle() terminal.CursorStyle {
	switch strings.ToLower(strings.TrimSpace(m.cfg().Terminal.CursorStyle)) {
	case "block":
		return terminal.CursorBlock
	case "underline":
		return terminal.CursorUnderline
	default:
		return terminal.CursorBar
	}
}

func (m *Module) resolveTerminalPadding() terminal.Padding {
	switch strings.ToLower(strings.TrimSpace(m.cfg().Terminal.PaddingPreset)) {
	case "compact":
		return terminal.Padding{X: 6, Y: 4}
	case "spacious":
		return terminal.Padding{X: 16, Y: 12}
	default:
		return terminal.Padding{X: 10, Y: 8}
	}
}

func (m *Module) resolveTerminalRightClick() terminal.RightClickAction {
	switch strings.ToLower(strings.TrimSpace(m.cfg().Terminal.RightClickAction)) {
	case "copy_or_paste":
		return terminal.RightClickCopyOrPaste
	case "paste":
		return terminal.RightClickPaste
	default:
		return terminal.RightClickContextMenu
	}
}

func (m *Module) resolveTerminalCopyOnSelect() terminal.CopyOnSelect {
	if m.cfg().Terminal.CopyOnSelect {
		return terminal.CopyOnSelectClipboard
	}
	return terminal.CopyOnSelectNone
}

func (m *Module) resolveTerminalContrast() float32 {
	mc := m.cfg().Terminal.MinimumContrast
	if mc < 1.0 || mc > 21.0 {
		return 3.5
	}
	return mc
}

func (m *Module) resolveTerminalScrollMultiplier() terminal.ScrollMultiplier {
	mult := m.cfg().Terminal.EffectiveScrollMultiplier()
	return terminal.ScrollMultiplier{
		Precision: mult,
		Discrete:  3 * mult,
	}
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

func (m *Module) applyTerminalAppearanceToAll() {
	lightTh, darkTh := m.resolveTerminalThemes()
	font := m.resolveTerminalFont()
	mc := m.resolveTerminalContrast()
	cos := m.resolveTerminalCopyOnSelect()
	sm := m.resolveTerminalScrollMultiplier()
	for _, s := range m.term.Sessions {
		if s == nil {
			continue
		}
		for _, p := range s.Panes {
			if p != nil && p.Term != nil {
				p.Term.SetTheme(lightTh, darkTh)
				p.Term.SetFont(font)
				p.Term.SetMinimumContrast(mc)
				p.Term.SetCopyOnSelect(cos)
				p.Term.SetScrollMultiplier(sm)
			}
		}
	}
}

// --- Embedded Terminal Split-Tree & Pane Rendering ---

func splitTreeTopologyKey(sess *embeddedTermSession, node *termkit.SplitNode) string {
	if node == nil {
		return ""
	}
	var b strings.Builder
	writeSplitTreeTopology(&b, sess, node)
	return b.String()
}

func writeSplitTreeTopology(b *strings.Builder, sess *embeddedTermSession, node *termkit.SplitNode) {
	if node == nil {
		return
	}
	if node.IsLeaf() {
		b.WriteString("L:")
		b.WriteString(node.PaneID)
		if sess != nil {
			if pane := sess.Panes[node.PaneID]; pane != nil {
				fmt.Fprintf(b, "@%p:%p:%t", pane, pane.Term, pane.LazyPending)
			} else {
				b.WriteString("@nil")
			}
		}
		return
	}
	if node.Axis == termkit.SplitHorizontal {
		b.WriteString("H(")
	} else {
		b.WriteString("V(")
	}
	writeSplitTreeTopology(b, sess, node.First)
	b.WriteByte(',')
	writeSplitTreeTopology(b, sess, node.Second)
	b.WriteByte(')')
}

func (m *Module) renderTerminalSplitNode(p uikit.Palette, sess *embeddedTermSession, node *termkit.SplitNode) {
	if sess == nil || node == nil {
		return
	}
	sess.ensureSearchSignals()

	hostBox := ui.Box().Key("tsplit-host-"+sess.ID).Style(
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.MinWidth(0),
		style.MinHeight(0),
	)
	hostBox.Children(func() {
		if node == sess.Root {
			ui.DynamicOn(func() string {
				m.termRev.Track()
				return splitTreeTopologyKey(sess, sess.Root)
			}, func(_ string) {
				m.renderTerminalSplitSubtree(p, sess, sess.Root)
			})

			firstWatch := true
			ui.Watch(sess.SearchQuery.Get, func(q, _ string) {
				if firstWatch {
					firstWatch = false
					return
				}
				m.applyEmbeddedTerminalSearchQuery(sess, q)
			})

			ui.Show(sess.SearchOpen.Get, func() {
				m.renderEmbeddedTerminalFloatingFind(p, sess)
			})
			return
		}
		m.renderTerminalSplitSubtree(p, sess, node)
	})
}

func (m *Module) renderTerminalSplitSubtree(p uikit.Palette, sess *embeddedTermSession, node *termkit.SplitNode) {
	if node == nil {
		return
	}
	if node.IsLeaf() {
		pane := sess.Panes[node.PaneID]
		if pane == nil {
			return
		}
		m.renderTerminalPaneView(p, sess, pane, sess.paneCount() > 1)
		return
	}
	if node.Ratio < 15 || node.Ratio > 85 {
		node.Ratio = 50
	}
	key := fmt.Sprintf("tsplit-%s-%p", sess.ID, node)
	firstFn := func() { m.renderTerminalSplitSubtree(p, sess, node.First) }
	secondFn := func() { m.renderTerminalSplitSubtree(p, sess, node.Second) }

	if node.Axis == termkit.SplitHorizontal {
		ui.SplitPercent(uikit.BindFloat32(&node.Ratio), firstFn, secondFn).
			Limits(ui.SplitLimits{FirstMin: 180, SecondMin: 180}).
			Reset(50).Key(key).Style(style.Width(style.Fill), style.Height(style.Fill))
	} else {
		ui.SplitVerticalPercent(uikit.BindFloat32(&node.Ratio), firstFn, secondFn).
			Limits(ui.SplitLimits{FirstMin: 110, SecondMin: 110}).
			Reset(50).Key(key).Style(style.Width(style.Fill), style.Height(style.Fill))
	}
}

func (m *Module) renderTerminalPaneView(p uikit.Palette, sess *embeddedTermSession, pane *embeddedTermPane, multiPane bool) {
	boxStyles := []style.Attr{
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.Background(func() style.Color {
			m.termRev.Track()
			return m.activeTerminalBackground(p.Dark)
		}),
		style.Overflow(style.Clip),
	}
	if multiPane {
		boxStyles = append(boxStyles,
			style.BorderWidth(1),
			style.BorderColor(func() style.Color {
				m.termRev.Track()
				if sess.ActivePaneID == pane.ID {
					return p.AccentBorder
				}
				return p.Divider
			}),
		)
	}

	box := ui.Column().Key("tpane-" + pane.ID).Style(boxStyles...)
	box.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress {
			if sess.ActivePaneID != pane.ID {
				sess.setActivePaneID(pane.ID)
				m.termRev.Bump()
			}
			if pane.Term != nil {
				pane.ViewHandle.Focus()
			}
		}
	})

	box.Children(func() {
		ui.DynamicOn(func() embeddedPaneToolbarKey {
			m.termRev.Track()
			return m.computeEmbeddedPaneToolbarKey(sess, pane, multiPane)
		}, func(pk embeddedPaneToolbarKey) {
			m.renderEmbeddedPaneToolbar(p, sess, pane, multiPane, pk.isActive)

			if pk.exited {
				ui.Row().Unselectable().Style(style.Height(30), style.NoShrink(true), style.Padding(0, 10), style.Gap(8), style.Background(p.WarningSoft), style.BorderColor(p.Warning.Alpha(0.3)), style.Align(style.Center), style.BorderWidth(0, 0, 1, 0)).Children(func() {
					msg := i18n.Tf("t_terminal_pane_exited_with_code", i18n.Args{"code": pk.exitCode})
					if pk.errMsg != "" {
						msg = i18n.Tf("t_terminal_pane_start_failed", i18n.Args{"err": pk.errMsg})
					}

					ui.Text(msg).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(p.Warning), style.Grow(1), style.SingleLine(true))
					uikit.RenderPillButton(p, "prestart-"+pane.ID, uikit.IconRefresh, i18n.T("t_term_btn_restart_keep"), false, func() {
						if err := m.restartTerminalPane(sess.ID, pane.ID); err != nil {
							m.toast(i18n.T("t_terminal_toast_restart_failed_short"), i18n.FormatError(err), "error")
						}
						m.bumpTerminalLayout()
					})

					uikit.RenderPillButton(p, "pclose-exit-"+pane.ID, uikit.IconClose, i18n.T("t_terminal_action_close"), false, func() {
						m.closeNativeTerminalPane(sess.ID, pane.ID)
						m.syncCardTabGroups()
						m.invalidateDockSync()
						m.ensureDockSynced()
						m.bumpTerminalLayout()
					})

					m.syncTickNeedFlags()
				})
			}
		})

		termHost := ui.Box().Key("thost-"+pane.ID).Style(
			style.Grow(1),
			style.MinHeight(0),
			style.Width(style.Fill),
			style.Overflow(style.Clip),
			style.Opacity(func() float32 {
				m.termRev.Track()
				_ = m.dockRev.Get()
				if m.shouldDimEmbeddedPane(sess, pane, multiPane) {
					return 0.82
				}
				return 1.0
			}),
		)
		pane.HostHandle = termHost

		termHost.Children(func() {
			type termHostKey struct {
				term   *terminal.Terminal
				lazy   bool
				shader string
			}
			ui.DynamicOn(func() termHostKey {
				m.termRev.Track()
				return termHostKey{
					term:   pane.Term,
					lazy:   pane.LazyPending,
					shader: m.cfg().Terminal.NormalizedShaderPreset(),
				}
			}, func(k termHostKey) {
				if fx := uikit.TerminalShaderEffect(k.shader); fx != nil {
					termHost.Effect(fx)
				}
				if k.term != nil {
					lightTh, darkTh := m.resolveTerminalThemes()
					termFg := termtheme.Active(lightTh, darkTh, p.Dark).Foreground
					termtheme.RenderTerminalViewWithMount(
						"tview-"+pane.ID, k.term, &pane.ViewHandle,
						m.cfg().Terminal, termFg, p.Dark,
						pane.ScrollbarTracker, &m.term.ScrollbarThemeCache, nil,
						func(tv ui.Element) {
							if pane.PendingFocus {
								pane.PendingFocus = false
								tv.AutoFocus()
							}
							firstFocus := true
							ui.Watch(tv.Focused, func(focused, _ bool) {
								if firstFocus {
									firstFocus = false
									return
								}
								if !focused {
									return
								}
								changed := m.term.ActiveSessionID != sess.ID || m.codeWS.ActiveTermID != sess.ID || sess.ActivePaneID != pane.ID || sess.NeedsAttention
								m.term.ActiveSessionID = sess.ID
								m.codeWS.ActiveTermID = sess.ID
								sess.setActivePaneID(pane.ID)
								m.markSessionSeen(sess)
								if m.codeWS.Data.LayoutMode == codews.LayoutDock {
									hostID := m.findCardHostForSession(sess.ID)
									if hostID == "" {
										hostID = sess.ID
									}
									if m.codeWS.DockPlacement[hostID] == "bottom" {
										if m.codeWS.DockFocusedBottomID != hostID {
											changed = true
										}
										m.codeWS.DockFocusedBottomID = hostID
										if oz := m.findDockBottomZoneByPane(hostID); oz != nil {
											if m.codeWS.DockActiveBottomZoneID != oz.ID || oz.ActivePaneID != hostID {
												changed = true
											}
											m.codeWS.DockActiveBottomZoneID = oz.ID
											oz.ActivePaneID = hostID
										}
									} else if m.codeWS.DockPlacement[hostID] == "top" {
										if m.codeWS.DockFocusedBottomID != "" {
											changed = true
										}
										m.codeWS.DockFocusedBottomID = ""
									}
								}
								if changed {
									m.bumpTerminalFocusChange()
								}
							})
						},
					)

					hoverSig := pane.hoverLinkSignal()
					ui.Show(func() bool { return hoverSig.Get() != "" }, func() {
						rawLink := hoverSig.Peek()
						if display, idnWarn := termkit.FormatHoverLinkPreview(rawLink); display != "" {
							m.renderHoveredLinkOverlay(p, pane.ID, display, idnWarn)
						}
					})
					return
				}

				if k.lazy {
					m.renderLazyStandbyPanePlaceholder(p, sess, pane)
					return
				}
				m.renderDemoTerminalCanvas(p, pane)
			})
		})
	})
}

func (m *Module) copyEmbeddedPaneAllText(pane *embeddedTermPane) {
	if pane == nil {
		return
	}
	raw := ""
	if pane.Term != nil {
		raw = pane.Term.Text()
	} else if len(pane.DemoLines) > 0 {
		raw = strings.Join(pane.DemoLines, "\n")
	}
	cleaned := termkit.TrimTerminalCopyText(raw)
	if cleaned == "" {
		m.toast(i18n.T("t_terminal_copy_all_short"), i18n.T("t_terminal_copy_all_empty"), "info")
		return
	}
	m.copyToClipboard(cleaned)
	lines := strings.Count(cleaned, "\n") + 1
	m.toast(
		i18n.T("t_common_copied"),
		i18n.Tf("t_terminal_copy_all_toast", i18n.Args{"lines": lines}),
		"success",
	)
}

func (m *Module) copyEmbeddedSessionAllText(sess *embeddedTermSession) {
	if sess == nil {
		return
	}
	m.copyEmbeddedPaneAllText(sess.activePane())
}

func (m *Module) renderDemoTerminalCanvas(p uikit.Palette, pane *embeddedTermPane) {
	lightTh, darkTh := m.resolveTerminalThemes()
	th := lightTh
	if p.Dark {
		th = darkTh
	}
	fontSize := m.cfg().Terminal.FontSize
	if fontSize < 10 || fontSize > 24 {
		fontSize = appcfg.DefaultTerminalFontSize
	}

	ui.Column().Selectable().Direction(ui.LeftToRight).Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Padding(14, 16), style.Gap(6), style.Background(th.Background)).Children(func() {

		for i, line := range pane.DemoLines {
			fg := th.Foreground
			if i == 0 {
				fg = p.Accent
			} else if strings.HasPrefix(line, "$ ") || strings.HasPrefix(line, "PS ") {
				fg = p.Success
			} else if strings.Contains(line, "[Ready]") {
				fg = p.Warning
			}

			ui.Text(line).Style(style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontSize(fontSize), style.TextColor(fg)).Direction(ui.LeftToRight)
		}

		if pane.ErrorMsg != "" {

			ui.Text(i18n.Tf("t_terminal_demo_error_line", i18n.Args{"err": pane.ErrorMsg})).Style(style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontSize(p.FS(12)), style.TextColor(p.Danger)).Direction(ui.LeftToRight)
		}
	})
}

func renderMiniPaneBtn(p uikit.Palette, key string, icon *ui.SVG, tip string, onClick func()) ui.Element {
	btn := ui.ButtonBase().Key("mpb-"+key).Style(
		uikit.SizeAttr(20, 20), style.Radius(5),
		style.Hover(style.Background(p.SurfaceSub)),
		style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer),
	).Label(tip)
	btn.Children(func() {

		ui.Icon(icon).Style(uikit.SizeAttr(11, 11), style.TextColor(p.TextMuted))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
	return btn
}

func renderCompactPaneActionBtn(p uikit.Palette, key string, icon *ui.SVG, label string, onClick func()) ui.Element {
	btn := ui.ButtonBase().Key("cpab-"+key).Style(
		style.Height(20), style.Padding(0, 6), style.Radius(5),
		style.Background(p.Canvas.Alpha(0.7)), style.BorderWidth(1), style.BorderColor(p.Border.Alpha(0.8)),
		style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.BorderStrong)),
		style.Align(style.Center), style.Gap(3), style.Cursor(style.CursorPointer), style.NoShrink(true),
	).Label(label)
	btn.Children(func() {

		if icon != nil {

			ui.Icon(icon).Style(uikit.SizeAttr(10, 10), style.TextColor(p.TextSecondary), style.NoShrink(true))
		}

		ui.Text(label).Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
	return btn
}

func shortenTerminalDir(pane *embeddedTermPane) string {
	if pane == nil {
		return ""
	}
	dir := strings.TrimSpace(pane.currentDir())
	if dir == "" || dir == "~" {
		return dir
	}
	trimmed := strings.TrimRight(dir, `/\`)
	if trimmed == "" {
		return dir
	}
	if idx := strings.LastIndexAny(trimmed, `/\`); idx >= 0 && idx+1 < len(trimmed) {
		return trimmed[idx+1:]
	}
	return filepath.Base(trimmed)
}
