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
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	gitops "agent_deck/internal/drivers/git"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// embeddedTermPane represents a single native terminal pane embedded inside Code Workspace layouts.
type embeddedTermPane struct {
	ID               string
	Title            string
	Profile          termkit.Profile
	Spec             termkit.LaunchSpec
	Env              envscan.Environment
	WorkDir          string
	Command          string
	Term             *terminal.Terminal
	ViewHandle       ui.Handle
	Running          bool
	Exited           bool
	ExitCode         int
	ActivityHint     string
	ErrorMsg         string
	SearchStatus     terminal.SearchStatus
	DemoLines        []string
	LaunchOpts       termkit.LaunchOptions
	ExtraEnv         map[string]string
	CreatedAt        time.Time
	TailPreview      []string
	TailPreviewAt    time.Time
	TailPreviewCount int
	OutputPreview    *terminalOutputPreview
	ClearConsole     func()
}

func (p *embeddedTermPane) currentDir() string {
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

func (p *embeddedTermPane) displayTitle() string {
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
	t := strings.TrimSpace(raw)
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
	return raw
}

// embeddedTermSession represents a workspace-owned terminal session with an arbitrary split tree.
type embeddedTermSession struct {
	ID               string
	CustomTitle      string
	AutoTitle        string
	ProjectID        string
	AgentID          string
	IsService        bool
	Profile          termkit.Profile
	Env              envscan.Environment
	Root             *termkit.SplitNode
	Panes            map[string]*embeddedTermPane
	ActivePaneID     string
	Pinned           bool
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
			return friendlyTerminalTitle(t, firstNonEmpty(s.AutoTitle, ap.Spec.ProfileName, s.Profile.Name, i18n.T("t_terminal_default_session_title")))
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
	Profiles         []termkit.Profile
	WTMeta           termkit.WTSettingsMeta
	CustomSchemes    []termkit.ColorScheme
	Sessions         []*embeddedTermSession
	ActiveSessionID  string
	Workspaces       []termkit.ProjectWorkspace
	WorkspacesPath   string
	NextSeq          int
	LibErr           string
	ExternalLauncher func(opts registry.ExternalWTOptions) error
	VSCodeLauncher   func(opts registry.VSCodeOpenOptions) error
	StatPath         func(string) (os.FileInfo, error)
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
		if p := m.terminalWorkspacesFilePath(); p != "" {
			m.term.WorkspacesPath = p
			if list, err := termkit.LoadWorkspaces(p); err == nil {
				m.term.Workspaces = list
			}
		}
		if p := m.customSchemesFilePath(); p != "" {
			if schemes, err := termkit.LoadCustomSchemes(p); err == nil {
				m.term.CustomSchemes = schemes
			}
		}
		m.syncTerminalNextSeqFromPersisted()
	}
}

func (m *Module) terminalWorkspacesFilePath() string {
	if p := strings.TrimSpace(m.cfgPath()); p != "" {
		return filepath.Join(filepath.Dir(p), "terminal_workspaces.json")
	}
	if d := strings.TrimSpace(m.dataDir()); d != "" {
		return filepath.Join(d, "config", "terminal_workspaces.json")
	}
	return ""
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
			FontSize:     13.5,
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
		if s.ID == m.term.ActiveSessionID {
			return s
		}
	}
	if len(m.term.Sessions) > 0 {
		m.term.ActiveSessionID = m.term.Sessions[0].ID
		return m.term.Sessions[0]
	}
	return nil
}

func (m *Module) findTerminalSession(sessID string) *embeddedTermSession {
	for _, s := range m.term.Sessions {
		if s != nil && s.ID == sessID {
			return s
		}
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

func (m *Module) saveTerminalWorkspacesAsync() {
	if !m.writable() || m.isDemo() {
		return
	}
	path := m.term.WorkspacesPath
	if path == "" {
		path = m.terminalWorkspacesFilePath()
		m.term.WorkspacesPath = path
	}
	if path == "" {
		return
	}
	copied := make([]termkit.ProjectWorkspace, len(m.term.Workspaces))
	for i, w := range m.term.Workspaces {
		wc := w
		wc.Services = append([]termkit.ServiceSpec(nil), w.Services...)
		copied[i] = wc
	}
	go func() {
		_ = termkit.SaveWorkspacesAtomic(path, copied)
	}()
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
	dLow := strings.ToLower(strings.TrimRight(strings.ReplaceAll(d, "/", `\`), `\`))
	dUnix := strings.ToLower(strings.TrimRight(strings.ReplaceAll(d, `\`, "/"), "/"))
	if wslConv, ok := termkit.WindowsToWSLPath(d); ok {
		dUnix = strings.ToLower(strings.TrimRight(wslConv, "/"))
	}
	for _, w := range m.term.Workspaces {
		if wd := strings.TrimSpace(w.WindowsDir); wd != "" {
			wLow := strings.ToLower(strings.TrimRight(strings.ReplaceAll(wd, "/", `\`), `\`))
			if dLow == wLow || strings.HasPrefix(dLow, wLow+`\`) {
				return w.ID
			}
		}
		if ld := strings.TrimSpace(w.WSLDir); ld != "" {
			lLow := strings.ToLower(strings.TrimRight(ld, "/"))
			if dUnix == lLow || strings.HasPrefix(dUnix, lLow+"/") {
				return w.ID
			}
		}
	}
	return ""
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
	if m.host != nil && m.host.Terminal() != nil {
		req.ForceExternal = true
		return m.host.Terminal().Open(req)
	}
	isWSL := req.Env.Kind == envscan.KindWSL || envscan.IsWSLPath(req.WorkDir)
	if len(req.ExtraEnv) > 0 {
		req.Command = prependSafeEnvToCommand(req.Command, req.ExtraEnv, !isWSL)
	}
	cfg := m.cfg()
	pref := strings.ToLower(strings.TrimSpace(cfg.TerminalProfile))
	if req.Env.Kind == envscan.KindWindows && (needsPowerShellForCommand(req.Command) || len(req.ExtraEnv) > 0) && (pref == "cmd" || pref == "gitbash" || pref == "bash") {
		pref = "pwsh"
	}
	if req.ForceExternal || pref == "" || pref == "auto" || pref == "embedded" || pref == "wt" {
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
		})
	}
	return registry.OpenTerminal(req.WorkDir, req.Command, pref, req.Env)
}

// openEmbeddedTerminal spawns a lightweight workspace-owned embedded terminal session using mygo/plugins/terminal + termkit.
func (m *Module) openEmbeddedTerminal(req host.TerminalLaunchRequest) (*embeddedTermSession, error) {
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
	pane, err := m.createTerminalPaneWithOptsAndEnv(sessID, prof, req.WorkDir, req.Command, req.Env, req.Title, termkit.LaunchOptions{StrictWorkDir: req.StrictWorkDir}, req.ExtraEnv, "")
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
		ProjectID:    projID,
		AgentID:      agentID,
		Profile:      prof,
		Env:          req.Env,
		Root:         termkit.NewLeaf(pane.ID),
		Panes:        map[string]*embeddedTermPane{pane.ID: pane},
		ActivePaneID: pane.ID,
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
	pane.ViewHandle.Focus()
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
	spec := termkit.BuildLaunchSpecWithOptions(prof, workDir, command, env, launchOpts)
	if len(extraEnv) > 0 {
		spec.Env = mergeTerminalExtraEnv(spec.Env, extraEnv, spec.IsWSL)
	}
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
	pane := &embeddedTermPane{
		ID:         paneID,
		Title:      strings.TrimSpace(initialTitle),
		Profile:    prof,
		Spec:       spec,
		Env:        env,
		WorkDir:    workDir,
		Command:    command,
		Running:    true,
		LaunchOpts: launchOpts,
		ExtraEnv:   envCopy,
		CreatedAt:  time.Now(),
	}

	if m.isDemo() || m.disableDesktop() {
		pane.DemoLines = buildDemoTerminalLines(prof, spec, command)
		return pane, nil
	}

	cfg := m.cfg()
	lightTh, darkTh := m.resolveTerminalThemes()
	opts := terminal.Options{
		Command:         spec.Command,
		Dir:             spec.Dir,
		Env:             spec.Env,
		Font:            m.resolveTerminalFont(),
		Theme:           lightTh,
		DarkTheme:       darkTh,
		Cursor:          m.resolveTerminalCursorStyle(),
		NoBlink:         cfg.Terminal.CursorNoBlink,
		Padding:         m.resolveTerminalPadding(),
		PaddingColor:    terminal.PaddingExtend,
		MinimumContrast: m.resolveTerminalContrast(),
		CopyOnSelect:    m.resolveTerminalCopyOnSelect(),
		RightClick:      m.resolveTerminalRightClick(),
		ClipboardRead:   terminal.ClipboardAsk,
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
			})
		},
		OnBell: func() {
			m.updateUI(func() {
				if !m.isCurrentTerminalPane(sessID, pane) {
					return
				}
				m.onTerminalPaneBell(sessID, i18n.T("t_termcmd_radar_bell_reason"))
			})
		},
		OnNotify: func(title, body string) {
			m.updateUI(func() {
				if !m.isCurrentTerminalPane(sessID, pane) {
					return
				}
				m.onTerminalPaneNotify(sessID, title, body)
			})
		},
		OnExit: func(code int) {
			m.updateUI(func() {
				if !m.isCurrentTerminalPane(sessID, pane) {
					return
				}
				pane.Running = false
				pane.Exited = true
				pane.ExitCode = code
				m.onTerminalPaneExit(sessID, code)
			})
		},
		OnCopy: func(_ string, by terminal.CopySource) {
			if by == terminal.CopyUser {
				m.toast(i18n.T("t_terminal_toast_copied_selection"), "", "info")
			}
		},
		OnSearch: func(s terminal.SearchStatus) {
			pane.SearchStatus = s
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
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			return m.handleTerminalPaneKey(sessID, pane.ID, mods, key)
		},
	}

	attachTerminalOutputPreview(&opts, pane)
	attachTerminalNotifySniffer(&opts, func(title, body string) {
		m.updateUI(func() {
			if !m.isCurrentTerminalPane(sessID, pane) {
				return
			}
			m.onTerminalPaneNotify(sessID, title, body)
		})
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
	return pane, nil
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
			sess.ActivePaneID = ids[0]
			if p := sess.Panes[sess.ActivePaneID]; p != nil {
				p.ViewHandle.Focus()
			}
		}
	}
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
		return
	}
	sess := m.term.Sessions[idx]
	for _, p := range sess.Panes {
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
				ap.ViewHandle.Focus()
			}
		}
	}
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
	dir := old.currentDir()
	old.Running = false
	old.Exited = true
	sess.Activity = "exited"
	if old.Term != nil {
		_ = old.Term.Close()
		old.Term = nil
	}
	fresh, err := m.createTerminalPaneWithOptsAndEnv(sess.ID, old.Profile, dir, old.Command, old.Env, old.Title, old.LaunchOpts, old.ExtraEnv, old.ID)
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
	fresh.ViewHandle.Focus()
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
	m.term.ActiveSessionID = sess.ID
	sess.LastActiveAt = time.Now()
	m.markSessionSeen(sess)
	if ap := sess.activePane(); ap != nil {
		ap.ViewHandle.Focus()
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
		if pane != nil && pane.ViewHandle.Focused(m.focusContext) {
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
		termkit.PlayGentleChime()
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
	if mods == (ui.Ctrl|ui.Shift) && key == ui.KeyW {
		m.closeNativeTerminalPane(sessID, paneID)
		return true
	}
	if mods == ui.Alt && sess.paneCount() > 1 && (key == ui.KeyLeft || key == ui.KeyRight) {
		delta := 1
		if key == ui.KeyLeft {
			delta = -1
		}
		nextID := sess.Root.AdjacentPane(paneID, delta)
		if nextID != "" && nextID != paneID {
			sess.ActivePaneID = nextID
			if np := sess.Panes[nextID]; np != nil {
				np.ViewHandle.Focus()
			}
			return true
		}
	}
	sess.LastUserInputAt = time.Now()
	m.markSessionSeen(sess)
	return false
}

func (m *Module) handleTerminalLinkOpen(pane *embeddedTermPane, raw string) bool {
	link := strings.TrimSpace(raw)
	if link == "" {
		return false
	}
	if strings.HasPrefix(link, "http://") || strings.HasPrefix(link, "https://") {
		return false
	}
	pathPart, line, col := termkit.ParsePathLineCol(link)
	if pathPart == "" || strings.HasPrefix(pathPart, "-") || strings.ContainsAny(pathPart, "\x00\r\n") {
		return false
	}

	isWSL := pane != nil && pane.Spec.IsWSL
	distro := ""
	base := ""
	if pane != nil {
		distro = pane.Spec.Distro
		base = strings.TrimSpace(pane.currentDir())
	}

	resolved := pathPart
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
	statFn := m.term.StatPath
	if statFn == nil {
		statFn = os.Stat
	}
	go func() {
		if _, err := statFn(checkPath); err != nil {
			return
		}
		m.updateUI(func() {
			m.JumpToLocation(checkPath, line, col)
		})
	}()
	return true
}

func (m *Module) hasFocusedEmbeddedTerminal(c *ui.Context) bool {
	if c == nil {
		return false
	}
	for _, s := range m.term.Sessions {
		if s == nil {
			continue
		}
		for _, p := range s.Panes {
			if p != nil && p.ViewHandle.Focused(c) {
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
}

// --- Terminal theme & appearance resolution ---

func agentDeckLightTerminalTheme() *terminal.Theme {
	return &terminal.Theme{
		Foreground:         ui.Hex("#1B2230"),
		Background:         ui.Hex("#F5F7FA"),
		Cursor:             ui.Hex("#2563EB"),
		CursorText:         ui.Hex("#F8FAFC"),
		Selection:          ui.RGBA(37, 99, 235, 0.20),
		Search:             ui.Hex("#FDE68A"),
		SearchText:         ui.Hex("#1B2230"),
		SearchSelected:     ui.Hex("#F59E0B"),
		SearchSelectedText: ui.Hex("#FFFFFF"),
		Palette: [16]ui.Color{
			ui.Hex("#1E293B"), ui.Hex("#C81E1E"), ui.Hex("#0E8A5D"), ui.Hex("#A16207"),
			ui.Hex("#2563EB"), ui.Hex("#7C3AED"), ui.Hex("#0284C7"), ui.Hex("#475569"),
			ui.Hex("#64748B"), ui.Hex("#DC2626"), ui.Hex("#059669"), ui.Hex("#B45309"),
			ui.Hex("#1D4ED8"), ui.Hex("#6D28D9"), ui.Hex("#0369A1"), ui.Hex("#0F172A"),
		},
	}
}

func agentDeckDarkTerminalTheme() *terminal.Theme {
	return &terminal.Theme{
		Foreground:         ui.Hex("#E6EDF7"),
		Background:         ui.Hex("#0E121A"),
		Cursor:             ui.Hex("#38BDF8"),
		CursorText:         ui.Hex("#0E121A"),
		Selection:          ui.RGBA(56, 189, 248, 0.26),
		Search:             ui.Hex("#713F12"),
		SearchText:         ui.Hex("#FEF3C7"),
		SearchSelected:     ui.Hex("#F59E0B"),
		SearchSelectedText: ui.Hex("#0E121A"),
		Palette: [16]ui.Color{
			ui.Hex("#1E293B"), ui.Hex("#F87171"), ui.Hex("#34D399"), ui.Hex("#FBBF24"),
			ui.Hex("#60A5FA"), ui.Hex("#C084FC"), ui.Hex("#38BDF8"), ui.Hex("#CBD5E1"),
			ui.Hex("#64748B"), ui.Hex("#FCA5A5"), ui.Hex("#6EE7B7"), ui.Hex("#FDE68A"),
			ui.Hex("#93C5FD"), ui.Hex("#D8B4FE"), ui.Hex("#7DD3FC"), ui.Hex("#F8FAFC"),
		},
	}
}

func colorFromHexOr(hex string, fallback ui.Color) ui.Color {
	if r, g, b, ok := termkit.ParseHexRGB(hex); ok {
		return ui.RGB(r, g, b)
	}
	return fallback
}

func isDarkUIColor(c ui.Color) bool {
	return 299*int(c.R)+587*int(c.G)+114*int(c.B) < 128000
}

func colorSchemeToTerminalTheme(s termkit.ColorScheme) *terminal.Theme {
	base := agentDeckDarkTerminalTheme()
	if !s.IsDark {
		base = agentDeckLightTerminalTheme()
	}
	th := *base
	th.Background = colorFromHexOr(s.Background, base.Background)
	th.Foreground = colorFromHexOr(s.Foreground, base.Foreground)
	if s.Cursor != "" {
		th.Cursor = colorFromHexOr(s.Cursor, base.Cursor)
	}
	if s.CursorText != "" {
		th.CursorText = colorFromHexOr(s.CursorText, base.CursorText)
	}
	if s.Selection != "" {
		c := colorFromHexOr(s.Selection, base.Selection)
		th.Selection = ui.RGBA(c.R, c.G, c.B, 0.32)
	}
	if s.SelectionText != "" {
		th.SelectionText = colorFromHexOr(s.SelectionText, base.SelectionText)
	}
	for i := range 16 {
		if s.Palette[i] != "" {
			th.Palette[i] = colorFromHexOr(s.Palette[i], base.Palette[i])
		}
	}
	return &th
}

func (m *Module) resolveSingleTerminalTheme(id string, fallbackDark bool) *terminal.Theme {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || strings.EqualFold(trimmed, "auto") {
		if fallbackDark {
			return agentDeckDarkTerminalTheme()
		}
		return agentDeckLightTerminalTheme()
	}
	if strings.EqualFold(trimmed, "auto:light") {
		return agentDeckLightTerminalTheme()
	}
	if strings.EqualFold(trimmed, "auto:dark") {
		return agentDeckDarkTerminalTheme()
	}
	for _, sc := range m.term.CustomSchemes {
		if strings.EqualFold(sc.ID, trimmed) || strings.EqualFold(sc.Name, trimmed) {
			return colorSchemeToTerminalTheme(sc)
		}
	}
	if gt, err := terminal.GhosttyTheme(trimmed); err == nil && gt != nil {
		return gt
	}
	if fallbackDark {
		return agentDeckDarkTerminalTheme()
	}
	return agentDeckLightTerminalTheme()
}

func applyBrightnessToTerminalTheme(src *terminal.Theme, brightness int) *terminal.Theme {
	if src == nil {
		return nil
	}
	brightness = appcfg.ClampThemeBrightness(brightness)
	if brightness == appcfg.DefaultThemeBrightness {
		return src
	}
	th := *src
	delta := float32(brightness-100) / 100.0
	white := ui.RGB(255, 255, 255)
	deepBlack := ui.RGB(3, 4, 7)
	shift := func(c, target ui.Color, t float32) ui.Color {
		if c.A == 0 || t <= 0 {
			return c
		}
		if t > 0.92 {
			t = 0.92
		}
		a := c.A
		out := c.Mix(target, t)
		out.A = a
		return out
	}

	if isDarkUIColor(th.Background) {
		if delta < 0 {
			mag := -delta
			th.Background = shift(th.Background, deepBlack, mag*1.90)
			th.Foreground = shift(th.Foreground, th.Background, mag*0.26)
			th.Cursor = shift(th.Cursor, deepBlack, mag*0.30)
			th.CursorText = shift(th.CursorText, deepBlack, mag*0.40)
			for i := range 16 {
				th.Palette[i] = shift(th.Palette[i], deepBlack, mag*0.34)
			}
		} else {
			mag := delta
			liftTarget := ui.RGB(190, 200, 215).Mix(th.Foreground, 0.32)
			th.Background = shift(th.Background, liftTarget, mag*0.50)
			th.Foreground = shift(th.Foreground, white, mag*0.35)
			th.Cursor = shift(th.Cursor, white, mag*0.28)
			for i := range 16 {
				th.Palette[i] = shift(th.Palette[i], white, mag*0.25)
			}
		}
	} else {
		if delta < 0 {
			mag := -delta
			dimTarget := ui.RGB(22, 26, 36).Mix(th.Foreground, 0.22)
			th.Background = shift(th.Background, dimTarget, mag*0.85)
			th.Foreground = shift(th.Foreground, deepBlack, mag*0.20)
			th.Cursor = shift(th.Cursor, deepBlack, mag*0.22)
			for i := range 16 {
				th.Palette[i] = shift(th.Palette[i], deepBlack, mag*0.22)
			}
		} else {
			mag := delta
			th.Background = shift(th.Background, white, mag*1.95)
		}
	}
	return &th
}

func (m *Module) resolveTerminalThemes() (light, dark *terminal.Theme) {
	cfg := m.cfg()
	brightness := cfg.EffectiveThemeBrightness()
	mode := strings.ToLower(strings.TrimSpace(cfg.Terminal.ThemeMode))
	switch mode {
	case "dual":
		light = m.resolveSingleTerminalTheme(cfg.Terminal.LightThemePreset, false)
		dark = m.resolveSingleTerminalTheme(cfg.Terminal.DarkThemePreset, true)
	case "single":
		id := strings.TrimSpace(cfg.Terminal.ThemePreset)
		if id == "" || strings.EqualFold(id, "auto") {
			light, dark = agentDeckLightTerminalTheme(), agentDeckDarkTerminalTheme()
		} else {
			th := m.resolveSingleTerminalTheme(id, true)
			light, dark = th, th
		}
	default:
		id := strings.TrimSpace(cfg.Terminal.ThemePreset)
		if id != "" && !strings.EqualFold(id, "auto") {
			th := m.resolveSingleTerminalTheme(id, true)
			light, dark = th, th
		} else {
			light, dark = agentDeckLightTerminalTheme(), agentDeckDarkTerminalTheme()
		}
	}
	return applyBrightnessToTerminalTheme(light, brightness), applyBrightnessToTerminalTheme(dark, brightness)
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
		sz = 13.5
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

func (m *Module) applyTerminalAppearanceToAll() {
	lightTh, darkTh := m.resolveTerminalThemes()
	font := m.resolveTerminalFont()
	mc := m.resolveTerminalContrast()
	cos := m.resolveTerminalCopyOnSelect()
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
			}
		}
	}
}

// --- Embedded Terminal Split-Tree & Pane Rendering ---

func (m *Module) renderTerminalSplitNode(c *ui.Context, p uikit.Palette, sess *embeddedTermSession, node *termkit.SplitNode) {
	if node == nil {
		return
	}
	if node.IsLeaf() {
		pane := sess.Panes[node.PaneID]
		if pane == nil {
			return
		}
		m.renderTerminalPaneView(c, p, sess, pane, sess.paneCount() > 1)
		return
	}
	if node.Ratio < 15 || node.Ratio > 85 {
		node.Ratio = 50
	}
	key := fmt.Sprintf("tsplit-%s-%p", sess.ID, node)
	firstFn := func() { m.renderTerminalSplitNode(c, p, sess, node.First) }
	secondFn := func() { m.renderTerminalSplitNode(c, p, sess, node.Second) }

	if node.Axis == termkit.SplitHorizontal {
		ui.SplitPercent(c.Key(key), &node.Ratio, firstFn, secondFn).
			SplitLimits(ui.SplitLimits{FirstMin: 180, SecondMin: 180}).
			SplitReset(50).Fill()
	} else {
		ui.SplitVerticalPercent(c.Key(key), &node.Ratio, firstFn, secondFn).
			SplitLimits(ui.SplitLimits{FirstMin: 110, SecondMin: 110}).
			SplitReset(50).Fill()
	}
}

func (m *Module) renderTerminalPaneView(c *ui.Context, p uikit.Palette, sess *embeddedTermSession, pane *embeddedTermPane, multiPane bool) {
	isActive := sess.ActivePaneID == pane.ID
	borderCol := ui.Transparent
	if multiPane {
		if isActive {
			borderCol = p.AccentBorder
		} else {
			borderCol = p.Divider
		}
	}

	box := ui.Column(c.Key("tpane-" + pane.ID)).Fill().Clip()
	if multiPane {
		box.Border(1, borderCol)
	}
	if box.Pressed() && !isActive {
		sess.ActivePaneID = pane.ID
	}

	box.Children(func() {
		if multiPane {
			hdrBg := p.SurfaceSub
			if isActive {
				hdrBg = p.CardSelected
			}
			ui.Row(c).Unselectable().Height(26).Shrink(0).Padding(0, 8).Gap(6).
				Background(hdrBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
				dotCol := p.TextMuted
				if pane.Running && !pane.Exited {
					dotCol = p.Success
				}
				if isActive {
					dotCol = p.Accent
				}
				ui.Box(c).Size(6, 6).Radius(99).Background(dotCol).Shrink(0)
				ui.Text(c, pane.displayTitle()).FontSize(11).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
				if dir := shortenTerminalDir(pane); dir != "" {
					ui.Text(c, "·").FontSize(10.5).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, dir).FontSize(10.5).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).Grow(1).SingleLine()
				} else {
					ui.Spacer(c)
				}
				if renderMiniPaneBtn(c, p, "pwt-"+pane.ID, uikit.IconExternalLink, i18n.T("t_terminal_pane_open_ext_wt_tip")) {
					_ = m.openPaneInExternalWT(sess, pane, "")
				}
				if renderMiniPaneBtn(c, p, "pcls-"+pane.ID, uikit.IconClose, i18n.T("t_terminal_pane_close_tip")) {
					m.closeNativeTerminalPane(sess.ID, pane.ID)
				}
			})
		}

		if pane.Exited {
			ui.Row(c).Unselectable().Height(30).Shrink(0).Padding(0, 10).Gap(8).
				Background(p.WarningSoft).BorderWidth(0, 0, 1, 0).BorderColor(p.Warning.Alpha(0.3)).AlignItems(ui.Center).Children(func() {
				msg := i18n.Tf("t_terminal_pane_exited_with_code", i18n.Args{"code": pane.ExitCode})
				if pane.ErrorMsg != "" {
					msg = i18n.Tf("t_terminal_pane_start_failed", i18n.Args{"err": pane.ErrorMsg})
				}
				ui.Text(c, msg).FontSize(11.5).FontWeight(p.FW(500)).TextColor(p.Warning).Grow(1).SingleLine()
				if uikit.RenderPillButton(c, p, "prestart-"+pane.ID, uikit.IconRefresh, i18n.T("t_terminal_action_restart"), false) {
					if err := m.restartTerminalPane(sess.ID, pane.ID); err != nil {
						m.toast(i18n.T("t_terminal_toast_restart_failed_short"), i18n.FormatError(err), "error")
					}
				}
				if uikit.RenderPillButton(c, p, "pclose-exit-"+pane.ID, uikit.IconClose, i18n.T("t_terminal_action_close"), false) {
					m.closeNativeTerminalPane(sess.ID, pane.ID)
				}
			})
		}

		if pane.Term != nil {
			tv := terminal.View(c.Key("tview-"+pane.ID), pane.Term).Bind(&pane.ViewHandle).Direction(ui.LeftToRight).Grow(1).MinHeight(0).FillWidth()
			if tv.Focused() {
				m.term.ActiveSessionID = sess.ID
				m.codeWS.ActiveTermID = sess.ID
				sess.ActivePaneID = pane.ID
				m.markSessionSeen(sess)
			}
			return
		}

		m.renderDemoTerminalCanvas(c, p, pane)
	})
}

func (m *Module) renderDemoTerminalCanvas(c *ui.Context, p uikit.Palette, pane *embeddedTermPane) {
	lightTh, darkTh := m.resolveTerminalThemes()
	th := lightTh
	if p.Dark {
		th = darkTh
	}
	fontSize := m.cfg().Terminal.FontSize
	if fontSize < 10 || fontSize > 24 {
		fontSize = 13.5
	}
	ui.Column(c).Selectable().Direction(ui.LeftToRight).Grow(1).MinHeight(0).FillWidth().Padding(14, 16).Gap(6).
		Background(th.Background).Children(func() {
		for i, line := range pane.DemoLines {
			fg := th.Foreground
			if i == 0 {
				fg = p.Accent
			} else if strings.HasPrefix(line, "$ ") || strings.HasPrefix(line, "PS ") {
				fg = p.Success
			} else if strings.Contains(line, "[Ready]") {
				fg = p.Warning
			}
			ui.Text(c, line).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).FontSize(fontSize).TextColor(fg)
		}
		if pane.ErrorMsg != "" {
			ui.Text(c, i18n.Tf("t_terminal_demo_error_line", i18n.Args{"err": pane.ErrorMsg})).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).FontSize(12).TextColor(p.Danger)
		}
	})
}

func renderMiniPaneBtn(c *ui.Context, p uikit.Palette, key string, icon *ui.SVG, tip string) bool {
	btn := ui.ButtonBase(c.Key("mpb-"+key)).Size(20, 20).Radius(5).Center().
		Cursor(ui.CursorPointer).Label(tip)
	if btn.Hovered() {
		btn.Background(p.SurfaceSub)
	}
	btn.Children(func() {
		ui.Icon(c, icon).Size(11, 11).TextColor(p.TextMuted)
	})
	return btn.Clicked()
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
