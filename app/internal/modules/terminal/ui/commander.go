package ui

import (
	"context"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/git"
	"agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/charmbracelet/x/ansi"
	"github.com/egoist/mygo"
)

// terminalTaskModalState 持有「新建 Agent 任务 / 一键批量拆需求」模态弹窗状态
type terminalTaskModalState struct {
	Open               bool
	BatchMode          bool
	ProjectID          string
	AgentID            string
	ProfileID          string
	Title              string
	TaskPrompt         string
	BatchText          string
	AutoGrid           bool
	UseWorktree        bool
	WorktreeCopyEnv    bool
	WorktreePortOffset bool
	SanitizeEnv        bool
	Launching          bool
	ErrMsg             string
}

// terminalProjectModalState 持有「新增 / 编辑项目分组」模态弹窗状态
type terminalProjectModalState struct {
	Open                    bool
	EditID                  string
	Name                    string
	WindowsDir              string
	WSLDir                  string
	WSLDistro               string
	DefaultAgentProfileID   string
	DefaultServiceProfileID string
	ErrMsg                  string
}

// terminalServiceModalState 持有「新增 / 编辑项目常驻开发服务」模态弹窗状态
type terminalServiceModalState struct {
	Open      bool
	ProjectID string
	EditID    string
	Name      string
	Command   string
	WorkDir   string
	ProfileID string
	AutoStart bool
	ErrMsg    string
}

// terminalArchiveViewModalState 持有「次抛对话归档详情回看」模态弹窗状态
type terminalArchiveViewModalState struct {
	Open bool
	Item termkit.ArchivedConversation
}

// seedDemoTerminalCommander 在演示模式填充完整的多项目并发 Agent、常驻服务状态灯与次抛归档场景
func (m *Module) seedDemoTerminalCommander() {
	wslProf := m.defaultAgentProfileForProject(termkit.ProjectWorkspace{})
	winProf := m.defaultServiceProfileForProject(termkit.ProjectWorkspace{})

	m.ws.Workspaces = []termkit.ProjectWorkspace{
		{
			ID:                      "proj-agent-deck",
			Name:                    "agent_deck",
			WindowsDir:              `D:\code\ssx\agent_deck`,
			WSLDir:                  "/mnt/d/code/ssx/agent_deck",
			WSLDistro:               "Ubuntu-24.04",
			DefaultAgentProfileID:   wslProf.ID,
			DefaultServiceProfileID: winProf.ID,
			Services: []termkit.ServiceSpec{
				{ID: "svc-backend", Name: i18n.T("t_termcmd_demo_svc_backend"), Command: "go run ./app --dev", WorkDir: "", ProfileID: winProf.ID},
				{ID: "svc-admin", Name: i18n.T("t_termcmd_demo_svc_admin"), Command: "pnpm dev --port 5173", WorkDir: "admin", ProfileID: winProf.ID},
			},
		},
		{
			ID:                      "proj-xb",
			Name:                    "xb-platform",
			WindowsDir:              `D:\code\ssx\xb`,
			WSLDir:                  "/mnt/d/code/ssx/xb",
			WSLDistro:               "Ubuntu-24.04",
			DefaultAgentProfileID:   wslProf.ID,
			DefaultServiceProfileID: winProf.ID,
			Services: []termkit.ServiceSpec{
				{ID: "svc-xb-web", Name: i18n.T("t_termcmd_demo_svc_web"), Command: "pnpm dev", WorkDir: "web", ProfileID: winProf.ID},
			},
		},
	}

	var winEnv, wslEnv envscan.Environment
	for _, e := range m.envs() {
		if e.Kind == envscan.KindWindows && winEnv.ID == "" {
			winEnv = e
		}
		if e.Kind == envscan.KindWSL && wslEnv.ID == "" {
			wslEnv = e
		}
	}

	if s1, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{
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
				"⠸ Analyzing terminal/ui/commander.go:128:4 ...",
				"  • Checked split layout invariants (0 duplicate terminal.View)",
				"  • Running unit verification suite...",
			}
		}
	}

	if s2, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{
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

	if s3, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{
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

	if svcSess, err := m.StartProjectService("proj-agent-deck", "svc-backend", false); err == nil && svcSess != nil {
		if ap := svcSess.activePane(); ap != nil {
			ap.DemoLines = []string{
				i18n.T("t_termcmd_demo_svc_backend_header"),
				`PS D:\code\ssx\agent_deck> go run ./app --dev`,
				"[12:04:11] INFO  HTTP API listening on http://127.0.0.1:8080",
				"[12:04:14] INFO  Hot-reload watcher ready (watching ./internal/...)",
			}
		}
	}

	m.ws.Archives = []termkit.ArchivedConversation{
		{
			ID:          "arc-demo-1",
			Title:       i18n.T("t_termcmd_demo_arc1_title"),
			ProjectID:   "proj-agent-deck",
			ProjectName: "agent_deck",
			AgentID:     "agy",
			AgentName:   "Antigravity (agy)",
			ProfileID:   wslProf.ID,
			ProfileName: wslProf.Name,
			WorkDir:     "/mnt/d/code/ssx/agent_deck",
			Command:     "agy",
			IsWSL:       true,
			Distro:      "Ubuntu-24.04",
			CreatedAt:   time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339),
			ArchivedAt:  time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339),
			ExitCode:    0,
			SummaryLine: i18n.T("t_termcmd_demo_arc1_summary"),
			Transcript:  i18n.T("t_termcmd_demo_arc1_transcript"),
		},
		{
			ID:          "arc-demo-2",
			Title:       i18n.T("t_termcmd_demo_arc2_title"),
			ProjectID:   "proj-agent-deck",
			ProjectName: "agent_deck",
			AgentID:     "codex",
			AgentName:   "Codex CLI",
			ProfileID:   wslProf.ID,
			ProfileName: wslProf.Name,
			WorkDir:     "/mnt/d/code/ssx/agent_deck",
			Command:     "codex",
			IsWSL:       true,
			Distro:      "Ubuntu-24.04",
			CreatedAt:   time.Now().Add(-6 * time.Hour).UTC().Format(time.RFC3339),
			ArchivedAt:  time.Now().Add(-5 * time.Hour).UTC().Format(time.RFC3339),
			ExitCode:    0,
			SummaryLine: "PASS ok agent_deck/internal/drivers/terminal/kit (8 formats verified)",
			Transcript:  i18n.T("t_termcmd_demo_arc2_transcript"),
		},
	}

	m.bumpArchivesRev()
	for _, s := range m.ws.Sessions {
		if s.displayTitle() == "Claude Code · agent_deck" {
			m.ws.ActiveSessionID = s.ID
			break
		}
	}
	m.syncTickHints()
}

func (m *Module) refreshDemoTerminalCommanderLocalized() {
	if !m.isDemo() {
		return
	}
	m.refreshTerminalProfiles()
	for i := range m.ws.Workspaces {
		for j := range m.ws.Workspaces[i].Services {
			switch m.ws.Workspaces[i].Services[j].ID {
			case "svc-backend":
				m.ws.Workspaces[i].Services[j].Name = i18n.T("t_termcmd_demo_svc_backend")
			case "svc-admin":
				m.ws.Workspaces[i].Services[j].Name = i18n.T("t_termcmd_demo_svc_admin")
			case "svc-xb-web":
				m.ws.Workspaces[i].Services[j].Name = i18n.T("t_termcmd_demo_svc_web")
			}
		}
	}
	for i := range m.ws.Archives {
		switch m.ws.Archives[i].ID {
		case "arc-demo-1":
			m.ws.Archives[i].Title = i18n.T("t_termcmd_demo_arc1_title")
			m.ws.Archives[i].SummaryLine = i18n.T("t_termcmd_demo_arc1_summary")
			m.ws.Archives[i].Transcript = i18n.T("t_termcmd_demo_arc1_transcript")
		case "arc-demo-2":
			m.ws.Archives[i].Title = i18n.T("t_termcmd_demo_arc2_title")
			m.ws.Archives[i].Transcript = i18n.T("t_termcmd_demo_arc2_transcript")
		}
	}
	m.bumpArchivesRev()
}

// --- Profile 与项目路径辅助 ---

func (m *Module) defaultAgentProfileForProject(proj termkit.ProjectWorkspace) termkit.Profile {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	if proj.DefaultAgentProfileID != "" {
		if p, ok := m.findTerminalProfile(proj.DefaultAgentProfileID); ok {
			return p
		}
	}
	if proj.WSLDistro != "" {
		for _, p := range m.ws.Profiles {
			if p.Kind == "wsl" && strings.EqualFold(p.Distro, proj.WSLDistro) {
				return p
			}
		}
	}
	for _, p := range m.ws.Profiles {
		if p.Kind == "wsl" {
			return p
		}
	}
	return m.defaultTerminalProfile()
}

func (m *Module) defaultServiceProfileForProject(proj termkit.ProjectWorkspace) termkit.Profile {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	if proj.DefaultServiceProfileID != "" {
		if p, ok := m.findTerminalProfile(proj.DefaultServiceProfileID); ok {
			return p
		}
	}
	for _, p := range m.ws.Profiles {
		if p.Kind != "wsl" && strings.Contains(strings.ToLower(p.Program), "pwsh") {
			return p
		}
	}
	for _, p := range m.ws.Profiles {
		if p.Kind != "wsl" && strings.Contains(strings.ToLower(p.Program), "powershell") {
			return p
		}
	}
	for _, p := range m.ws.Profiles {
		if p.Kind != "wsl" {
			return p
		}
	}
	return m.defaultTerminalProfile()
}

func (m *Module) findEnvForProfile(prof termkit.Profile, fallbackDistro string) envscan.Environment {
	envs := m.envs()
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

func (m *Module) findProjectWorkspace(projID string) (*termkit.ProjectWorkspace, int) {
	for i := range m.ws.Workspaces {
		if m.ws.Workspaces[i].ID == projID {
			return &m.ws.Workspaces[i], i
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
	for _, w := range m.ws.Workspaces {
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

func (m *Module) activeTerminalProjectID() string {
	if s := m.activeTerminalSession(); s != nil && s.ProjectID != "" {
		return s.ProjectID
	}
	if len(m.ws.Workspaces) > 0 {
		return m.ws.Workspaces[0].ID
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

// --- 项目分组与常驻服务 CRUD ---

// OpenProjectModal 打开新建或编辑项目分组弹窗
func (m *Module) OpenProjectModal(editID string) {
	if editID != "" {
		if proj, _ := m.findProjectWorkspace(editID); proj != nil {
			m.ws.ProjectModal = terminalProjectModalState{
				Open:                    true,
				EditID:                  proj.ID,
				Name:                    proj.Name,
				WindowsDir:              proj.WindowsDir,
				WSLDir:                  proj.WSLDir,
				WSLDistro:               proj.WSLDistro,
				DefaultAgentProfileID:   proj.DefaultAgentProfileID,
				DefaultServiceProfileID: proj.DefaultServiceProfileID,
			}
			return
		}
	}
	agentProf := m.defaultAgentProfileForProject(termkit.ProjectWorkspace{})
	svcProf := m.defaultServiceProfileForProject(termkit.ProjectWorkspace{})
	m.ws.ProjectModal = terminalProjectModalState{
		Open:                    true,
		WSLDistro:               agentProf.Distro,
		DefaultAgentProfileID:   agentProf.ID,
		DefaultServiceProfileID: svcProf.ID,
	}
}

// BrowseProjectDirAsync 调起 Windows 系统文件夹选择器回填项目 Windows 目录并自动推导 WSL 路径
func (m *Module) BrowseProjectDirAsync() {
	if m.isDemo() || m.disableDesktop() {
		return
	}
	var parent *mygo.Window
	if m.host != nil {
		parent = m.host.Window()
	}
	defDir := strings.TrimSpace(m.ws.ProjectModal.WindowsDir)
	title := i18n.T("t_termcmd_dialog_pick_proj_dir")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      parent,
			Title:       title,
			DefaultPath: defDir,
			Directory:   true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		chosen := strings.TrimSpace(paths[0])
		m.updateUI(func() {
			if !m.ws.ProjectModal.Open {
				return
			}
			m.ws.ProjectModal.WindowsDir = chosen
			if strings.TrimSpace(m.ws.ProjectModal.Name) == "" {
				m.ws.ProjectModal.Name = filepath.Base(chosen)
			}
			if wslPath, ok := termkit.WindowsToWSLPath(chosen); ok {
				m.ws.ProjectModal.WSLDir = wslPath
			}
		})
	}()
}

// SaveProjectFromModal 校验并保存项目分组
func (m *Module) SaveProjectFromModal() error {
	pm := &m.ws.ProjectModal
	name := strings.TrimSpace(pm.Name)
	winDir := strings.TrimSpace(pm.WindowsDir)
	wslDir := strings.TrimSpace(pm.WSLDir)
	if name == "" {
		if winDir != "" {
			name = filepath.Base(winDir)
		} else if wslDir != "" {
			name = filepath.Base(strings.ReplaceAll(wslDir, "/", `\`))
		}
	}
	if name == "" {
		pm.ErrMsg = i18n.T("t_termcmd_err_proj_name_required")
		return fmt.Errorf("%s", pm.ErrMsg)
	}
	if winDir == "" && wslDir == "" {
		pm.ErrMsg = i18n.T("t_termcmd_err_proj_dir_required")
		return fmt.Errorf("%s", pm.ErrMsg)
	}
	if wslDir == "" && winDir != "" {
		if conv, ok := termkit.WindowsToWSLPath(winDir); ok {
			wslDir = conv
		}
	}
	distro := strings.TrimSpace(pm.WSLDistro)
	if distro == "" && pm.DefaultAgentProfileID != "" {
		if prof, ok := m.findTerminalProfile(pm.DefaultAgentProfileID); ok && prof.Distro != "" {
			distro = prof.Distro
		}
	}

	if pm.EditID != "" {
		if proj, _ := m.findProjectWorkspace(pm.EditID); proj != nil {
			proj.Name = name
			proj.WindowsDir = winDir
			proj.WSLDir = wslDir
			proj.WSLDistro = distro
			proj.DefaultAgentProfileID = pm.DefaultAgentProfileID
			proj.DefaultServiceProfileID = pm.DefaultServiceProfileID
		}
	} else {
		proj := termkit.ProjectWorkspace{
			ID:                      m.nextUniqueProjectID(name),
			Name:                    name,
			WindowsDir:              winDir,
			WSLDir:                  wslDir,
			WSLDistro:               distro,
			DefaultAgentProfileID:   pm.DefaultAgentProfileID,
			DefaultServiceProfileID: pm.DefaultServiceProfileID,
		}
		m.ws.Workspaces = append(m.ws.Workspaces, proj)
	}
	pm.Open = false
	pm.ErrMsg = ""
	m.updateCfg(func(ac *appcfg.Config) {
		ac.Terminal.ShowSidebar = true
		ac.Terminal.SidebarCollapsed = false
		ac.Terminal.SidebarPrefSet = true
		ac.Terminal.SidebarShowGroups = true
	})
	m.saveConfigAsync()
	m.saveTerminalWorkspacesAsync()
	m.toast(i18n.T("t_termcmd_toast_proj_saved"), name, "success")
	return nil
}

// DeleteProjectWorkspace 删除项目分组并停止该项目关联的常驻服务（保留未关闭的 Agent 会话移入未分组）
func (m *Module) DeleteProjectWorkspace(projID string) {
	proj, idx := m.findProjectWorkspace(projID)
	if proj == nil || idx < 0 {
		return
	}
	name := proj.Name
	m.StopAllProjectServices(projID)
	for _, s := range m.ws.Sessions {
		if s.ProjectID == projID {
			s.ProjectID = ""
		}
	}
	m.ws.Workspaces = append(m.ws.Workspaces[:idx], m.ws.Workspaces[idx+1:]...)
	m.saveTerminalWorkspacesAsync()
	m.toast(i18n.T("t_termcmd_toast_proj_deleted"), name, "info")
}

func (m *Module) ToggleProjectCollapsed(projID string) {
	if proj, _ := m.findProjectWorkspace(projID); proj != nil {
		proj.Collapsed = !proj.Collapsed
		m.saveTerminalWorkspacesAsync()
		if !proj.Collapsed {
			m.triggerAutoStartServicesForProject(projID)
		}
	}
}

// triggerAutoStartServicesOnce 首次就绪后在非演示桌面环境下按需拉起所有勾选 AutoStart 的常驻开发服务（幂等，仅触发一次）
func (m *Module) triggerAutoStartServicesOnce() {
	if m.isDemo() || m.disableDesktop() || m.quitting {
		return
	}
	if m.ws.autoStartBootstrapped {
		return
	}
	m.ws.autoStartBootstrapped = true
	for _, w := range m.ws.Workspaces {
		for _, svc := range w.Services {
			if svc.AutoStart {
				m.triggerAutoStartServicesForProject(w.ID)
				break
			}
		}
	}
}

// triggerAutoStartServicesForProject 按需拉起指定项目下勾选 AutoStart 的常驻开发服务（非演示模式，单服务幂等防重）
func (m *Module) triggerAutoStartServicesForProject(projectID string) {
	if m.isDemo() || m.disableDesktop() || m.quitting || strings.TrimSpace(projectID) == "" {
		return
	}
	proj, _ := m.findProjectWorkspace(projectID)
	if proj == nil {
		return
	}
	if m.ws.autoStartedProjects == nil {
		m.ws.autoStartedProjects = map[string]bool{}
	}
	if m.ws.autoStartedServices == nil {
		m.ws.autoStartedServices = map[string]bool{}
	}
	m.ws.autoStartedProjects[projectID] = true
	for _, svc := range proj.Services {
		if !svc.AutoStart {
			continue
		}
		key := proj.ID + "::" + svc.ID
		if m.ws.autoStartedServices[key] {
			continue
		}
		m.ws.autoStartedServices[key] = true
		if existing := m.findServiceSession(proj.ID, svc.ID); existing != nil && existing.hasRunningPane() {
			continue
		}
		m.StartProjectServiceAsync(proj.ID, svc.ID, false)
	}
}

// OpenServiceModal 打开新增或编辑项目常驻服务弹窗
func (m *Module) OpenServiceModal(projectID, editSvcID string) {
	proj, _ := m.findProjectWorkspace(projectID)
	if proj == nil && len(m.ws.Workspaces) > 0 {
		proj = &m.ws.Workspaces[0]
		projectID = proj.ID
	}
	if proj == nil {
		m.toast(i18n.T("t_termcmd_toast_need_proj_title"), i18n.T("t_termcmd_toast_need_proj_desc"), "warning")
		m.OpenProjectModal("")
		return
	}
	if editSvcID != "" {
		for _, svc := range proj.Services {
			if svc.ID == editSvcID {
				m.ws.ServiceModal = terminalServiceModalState{
					Open:      true,
					ProjectID: projectID,
					EditID:    svc.ID,
					Name:      svc.Name,
					Command:   svc.Command,
					WorkDir:   svc.WorkDir,
					ProfileID: firstNonEmpty(svc.ProfileID, proj.DefaultServiceProfileID),
					AutoStart: svc.AutoStart,
				}
				return
			}
		}
	}
	defProf := m.defaultServiceProfileForProject(*proj)
	m.ws.ServiceModal = terminalServiceModalState{
		Open:      true,
		ProjectID: projectID,
		ProfileID: defProf.ID,
	}
}

func (m *Module) SaveServiceFromModal() error {
	sm := &m.ws.ServiceModal
	proj, _ := m.findProjectWorkspace(sm.ProjectID)
	if proj == nil {
		sm.ErrMsg = i18n.T("t_termcmd_err_proj_not_found")
		return fmt.Errorf("%s", sm.ErrMsg)
	}
	name := strings.TrimSpace(sm.Name)
	cmd := strings.TrimSpace(sm.Command)
	if name == "" {
		sm.ErrMsg = i18n.T("t_termcmd_err_svc_name_required")
		return fmt.Errorf("%s", sm.ErrMsg)
	}
	if cmd == "" {
		sm.ErrMsg = i18n.T("t_termcmd_err_svc_cmd_required")
		return fmt.Errorf("%s", sm.ErrMsg)
	}
	if sm.EditID != "" {
		for i := range proj.Services {
			if proj.Services[i].ID == sm.EditID {
				proj.Services[i].Name = name
				proj.Services[i].Command = cmd
				proj.Services[i].WorkDir = strings.TrimSpace(sm.WorkDir)
				proj.Services[i].ProfileID = sm.ProfileID
				proj.Services[i].AutoStart = sm.AutoStart
				break
			}
		}
	} else {
		proj.Services = append(proj.Services, termkit.ServiceSpec{
			ID:        m.nextUniqueServiceID(),
			Name:      name,
			Command:   cmd,
			WorkDir:   strings.TrimSpace(sm.WorkDir),
			ProfileID: sm.ProfileID,
			AutoStart: sm.AutoStart,
		})
	}
	sm.Open = false
	sm.ErrMsg = ""
	m.saveTerminalWorkspacesAsync()
	m.toast(i18n.T("t_termcmd_toast_svc_saved"), proj.Name+" · "+name, "success")
	return nil
}

func (m *Module) DeleteProjectService(projectID, serviceID string) {
	proj, _ := m.findProjectWorkspace(projectID)
	if proj == nil {
		return
	}
	m.StopProjectService(projectID, serviceID)
	kept := make([]termkit.ServiceSpec, 0, len(proj.Services))
	for _, svc := range proj.Services {
		if svc.ID != serviceID {
			kept = append(kept, svc)
		}
	}
	proj.Services = kept
	m.saveTerminalWorkspacesAsync()
}

// --- 快速新建单个 / 一键批量拆需求启动并发 Agent 任务 ---

// OpenNewTaskModal 打开 3 秒速启单个 Agent 任务或一键批量拆需求弹窗
func (m *Module) OpenNewTaskModal(projectID string, batchMode bool) {
	if projectID == "" {
		projectID = m.activeTerminalProjectID()
	}
	cfg := m.cfg()
	agentID := firstNonEmpty(cfg.Terminal.DefaultAgentPreset, "agy")
	var prof termkit.Profile
	if proj, _ := m.findProjectWorkspace(projectID); proj != nil {
		prof = m.defaultAgentProfileForProject(*proj)
	} else {
		prof = m.defaultAgentProfileForProject(termkit.ProjectWorkspace{})
	}
	m.ws.TaskModal = terminalTaskModalState{
		Open:               true,
		BatchMode:          batchMode,
		ProjectID:          projectID,
		AgentID:            agentID,
		ProfileID:          prof.ID,
		AutoGrid:           batchMode,
		WorktreeCopyEnv:    cfg.WorktreeCopyEnv,
		WorktreePortOffset: batchMode || cfg.WorktreePortOffset,
		SanitizeEnv:        cfg.Terminal.DefaultSanitizedEnv,
	}
}

func (m *Module) resolveRepoDirForTask(proj termkit.ProjectWorkspace, hasProj bool, prof termkit.Profile) string {
	if hasProj {
		if wd := strings.TrimSpace(proj.WindowsDir); wd != "" {
			return wd
		}
		if ld := strings.TrimSpace(proj.WSLDir); ld != "" {
			if winPath, ok := termkit.WSLToWindowsPath(ld); ok {
				return winPath
			}
			distro := firstNonEmpty(proj.WSLDistro, prof.Distro)
			if distro != "" && strings.HasPrefix(ld, "/") {
				return termkit.WSLUnixToUNCPath(distro, ld)
			}
			return ld
		}
	}
	return strings.TrimSpace(prof.StartingDir)
}

func worktreeWorkDirForProfile(res gitops.CreateWorktreeResult, prof termkit.Profile) string {
	if isWSLTermProfile(prof) {
		if strings.TrimSpace(res.WSLUnixPath) != "" {
			return res.WSLUnixPath
		}
		if conv, ok := termkit.WindowsToWSLPath(res.WorktreePath); ok {
			return conv
		}
	}
	return res.WorktreePath
}

func (m *Module) launchAgentTaskDetailed(projectID, agentID, profileID, title, prompt, workDirOverride string, extraEnv map[string]string, sanitizeEnv bool) (*terminalSession, error) {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	preset := termkit.FindAgentPreset(agentID)

	var proj termkit.ProjectWorkspace
	hasProj := false
	if p, _ := m.findProjectWorkspace(projectID); p != nil {
		proj = *p
		hasProj = true
	}

	var prof termkit.Profile
	if profileID != "" {
		if found, ok := m.findTerminalProfile(profileID); ok {
			prof = found
		}
	}
	if prof.ID == "" {
		prof = m.defaultAgentProfileForProject(proj)
	}

	var workDir string
	var distro string
	if strings.TrimSpace(workDirOverride) != "" {
		workDir = strings.TrimSpace(workDirOverride)
		distro = firstNonEmpty(prof.Distro, proj.WSLDistro)
	} else if hasProj {
		workDir, _, distro = termkit.ResolveProjectDir(proj, prof, "")
	} else {
		workDir = prof.StartingDir
		distro = prof.Distro
	}
	env := m.findEnvForProfile(prof, distro)

	displayTitle := strings.TrimSpace(title)
	if displayTitle == "" {
		if hasProj {
			displayTitle = preset.ShortLabel + " · " + proj.Name
		} else {
			displayTitle = preset.Name
		}
	} else if preset.ID != "shell" && !strings.Contains(strings.ToLower(displayTitle), strings.ToLower(preset.ShortLabel)) {
		displayTitle = preset.ShortLabel + " · " + displayTitle
	}

	launchCmd := preset.Command
	if strings.TrimSpace(prompt) != "" && preset.ID != "shell" {
		launchCmd = gitops.BuildAgentPromptCommandForShell(preset.ID, prompt, !isWSLTermProfile(prof) && isPowerShellTermProfile(prof))
	}

	sess, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{
		Title:       displayTitle,
		WorkDir:     workDir,
		Command:     launchCmd,
		Env:         env,
		ExtraEnv:    extraEnv,
		ProfileID:   prof.ID,
		ProjectID:   proj.ID,
		AgentID:     preset.ID,
		SanitizeEnv: sanitizeEnv,
	})
	if err != nil {
		return nil, err
	}
	sess.CustomTitle = displayTitle
	m.updateCfg(func(cfg *appcfg.Config) {
		cfg.Terminal.DefaultAgentPreset = preset.ID
	})
	m.saveConfigAsync()
	return sess, nil
}

// LaunchAgentTask 在指定项目目录下快速启动一条次抛 Agent 对话（自动选 WSL/Win 目录与启动命令）
func (m *Module) LaunchAgentTask(projectID, agentID, profileID, title string) (*terminalSession, error) {
	return m.launchAgentTaskDetailed(projectID, agentID, profileID, title, "", "", nil, m.ws.TaskModal.SanitizeEnv)
}

// LaunchBatchAgentTasks 一键把拆分好的多条子需求并发启动为多个独立 Agent 会话
func (m *Module) LaunchBatchAgentTasks(projectID, agentID, profileID string, titles []string, autoGrid bool) ([]*terminalSession, error) {
	return m.launchBatchAgentTasksWithSanitize(projectID, agentID, profileID, titles, autoGrid, m.ws.TaskModal.SanitizeEnv)
}

func (m *Module) launchBatchAgentTasksWithSanitize(projectID, agentID, profileID string, titles []string, autoGrid, sanitizeEnv bool) ([]*terminalSession, error) {
	cleaned := make([]string, 0, len(titles))
	for _, t := range titles {
		if s := strings.TrimSpace(t); s != "" {
			cleaned = append(cleaned, s)
		}
	}
	if len(cleaned) == 0 {
		return nil, fmt.Errorf("%s", i18n.T("t_termcmd_err_batch_min_one"))
	}

	launched := make([]*terminalSession, 0, len(cleaned))
	for _, title := range cleaned {
		sess, err := m.launchAgentTaskDetailed(projectID, agentID, profileID, title, title, "", nil, sanitizeEnv)
		if err != nil {
			if len(launched) == 0 {
				return nil, err
			}
			m.toast(i18n.T("t_termcmd_toast_batch_partial_fail"), title+": "+err.Error(), "warning")
			continue
		}
		launched = append(launched, sess)
	}

	if autoGrid && len(launched) > 1 {
		m.ws.GridMode = true
		ids := make([]string, 0, 4)
		for i := 0; i < len(launched) && i < 4; i++ {
			ids = append(ids, launched[i].ID)
		}
		m.ws.GridSessionIDs = ids
		m.ws.GridCustomized = true
	}
	m.toast(
		i18n.T("t_termcmd_toast_batch_started_title"),
		i18n.Tf("t_termcmd_toast_batch_started_desc", i18n.Args{"count": len(launched)}),
		"success",
	)
	return launched, nil
}

type worktreeTaskPrepared struct {
	title      string
	prompt     string
	portOffset int
	result     gitops.CreateWorktreeResult
	err        error
}

func (m *Module) launchSingleTaskWithWorktreeAsync(projectID, agentID, profileID, title, prompt string, copyEnv, portOffset, sanitizeEnv bool) error {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	var proj termkit.ProjectWorkspace
	hasProj := false
	if p, _ := m.findProjectWorkspace(projectID); p != nil {
		proj = *p
		hasProj = true
	}
	var prof termkit.Profile
	if profileID != "" {
		if found, ok := m.findTerminalProfile(profileID); ok {
			prof = found
		}
	}
	if prof.ID == "" {
		prof = m.defaultAgentProfileForProject(proj)
	}
	repoDir := m.resolveRepoDirForTask(proj, hasProj, prof)
	if repoDir == "" {
		return fmt.Errorf("%s", i18n.T("t_termcmd_wt_err_no_project_dir"))
	}

	branchSeed := firstNonEmpty(strings.TrimSpace(title), strings.TrimSpace(prompt), "agent_task")
	branch := gitops.BranchNameFromTask(branchSeed, 1)
	offset := 0
	if portOffset {
		offset = 10
	}

	if m.isDemo() {
		wtHost, wtUnix, err := gitops.ComputeWorktreePath(repoDir, branch)
		if err != nil {
			return err
		}
		res := gitops.CreateWorktreeResult{
			RepoRoot:     repoDir,
			WorktreePath: wtHost,
			WSLUnixPath:  wtUnix,
			Branch:       branch,
		}
		if offset > 0 {
			res.AssignedPort = 3000 + offset
			res.ExtraEnv = map[string]string{"PORT": strconv.Itoa(res.AssignedPort)}
		}
		wd := worktreeWorkDirForProfile(res, prof)
		sess, lerr := m.launchAgentTaskDetailed(projectID, agentID, profileID, title, prompt, wd, res.ExtraEnv, sanitizeEnv)
		if lerr != nil {
			return lerr
		}
		m.bindSessionWorktree(sess.ID, res.RepoRoot, res.WorktreePath, res.WSLUnixPath, res.Branch, offset, res.AssignedPort, isWSLTermProfile(prof), firstNonEmpty(prof.Distro, proj.WSLDistro))
		m.ws.TaskModal.Open = false
		m.ws.TaskModal.Title = ""
		m.ws.TaskModal.TaskPrompt = ""
		m.toast(i18n.T("t_termcmd_wt_toast_single_done"), res.Branch, "success")
		return nil
	}

	m.ws.TaskModal.Launching = true
	m.ws.TaskModal.ErrMsg = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.LongCommandTimeout)
		defer cancel()
		res, err := gitops.CreateWorktree(ctx, gitops.CreateWorktreeOptions{
			RepoDir:    repoDir,
			Branch:     branch,
			CopyEnv:    copyEnv,
			PortOffset: offset,
		})
		m.updateUI(func() {
			m.ws.TaskModal.Launching = false
			if err != nil {
				m.ws.TaskModal.ErrMsg = err.Error()
				m.toast(i18n.T("t_termcmd_wt_toast_failed"), err.Error(), "error")
				return
			}
			wd := worktreeWorkDirForProfile(res, prof)
			sess, lerr := m.launchAgentTaskDetailed(projectID, agentID, profileID, title, prompt, wd, res.ExtraEnv, sanitizeEnv)
			if lerr != nil {
				m.ws.TaskModal.ErrMsg = i18n.FormatError(lerr)
				m.toast(i18n.T("t_termcmd_wt_toast_failed"), i18n.FormatError(lerr), "error")
				return
			}
			m.bindSessionWorktree(sess.ID, res.RepoRoot, res.WorktreePath, res.WSLUnixPath, res.Branch, offset, res.AssignedPort, isWSLTermProfile(prof), firstNonEmpty(prof.Distro, proj.WSLDistro))
			m.ws.TaskModal.Open = false
			m.ws.TaskModal.Title = ""
			m.ws.TaskModal.TaskPrompt = ""
			m.toast(i18n.T("t_termcmd_wt_toast_single_done"), res.Branch+" · "+res.WorktreePath, "success")
		})
	}()
	return nil
}

// LaunchBatchAgentTasksWithWorktreeAsync 为批量拆解的多条子需求在后台依次创建隔离 Worktree 并启动独立 Agent 终端。
func (m *Module) LaunchBatchAgentTasksWithWorktreeAsync(projectID, agentID, profileID string, titles []string, autoGrid, copyEnv, portOffset bool) error {
	return m.launchBatchAgentTasksWithWorktreeAsync(projectID, agentID, profileID, titles, autoGrid, copyEnv, portOffset, m.ws.TaskModal.SanitizeEnv)
}

func (m *Module) launchBatchAgentTasksWithWorktreeAsync(projectID, agentID, profileID string, titles []string, autoGrid, copyEnv, portOffset, sanitizeEnv bool) error {
	cleaned := make([]string, 0, len(titles))
	for _, t := range titles {
		if s := strings.TrimSpace(t); s != "" {
			cleaned = append(cleaned, s)
		}
	}
	if len(cleaned) == 0 {
		return fmt.Errorf("%s", i18n.T("t_termcmd_err_batch_min_one"))
	}
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	var proj termkit.ProjectWorkspace
	hasProj := false
	if p, _ := m.findProjectWorkspace(projectID); p != nil {
		proj = *p
		hasProj = true
	}
	var prof termkit.Profile
	if profileID != "" {
		if found, ok := m.findTerminalProfile(profileID); ok {
			prof = found
		}
	}
	if prof.ID == "" {
		prof = m.defaultAgentProfileForProject(proj)
	}
	repoDir := m.resolveRepoDirForTask(proj, hasProj, prof)
	if repoDir == "" {
		return fmt.Errorf("%s", i18n.T("t_termcmd_wt_err_no_project_dir"))
	}

	if m.isDemo() {
		launched := make([]*terminalSession, 0, len(cleaned))
		for i, title := range cleaned {
			branch := gitops.BranchNameFromTask(title, i+1)
			offset := 0
			if portOffset {
				offset = (i + 1) * 10
			}
			wtHost, wtUnix, err := gitops.ComputeWorktreePath(repoDir, branch)
			if err != nil {
				continue
			}
			res := gitops.CreateWorktreeResult{
				RepoRoot:     repoDir,
				WorktreePath: wtHost,
				WSLUnixPath:  wtUnix,
				Branch:       branch,
			}
			if offset > 0 {
				res.AssignedPort = 3000 + offset
				res.ExtraEnv = map[string]string{"PORT": strconv.Itoa(res.AssignedPort)}
			}
			wd := worktreeWorkDirForProfile(res, prof)
			sess, lerr := m.launchAgentTaskDetailed(projectID, agentID, profileID, title, title, wd, res.ExtraEnv, sanitizeEnv)
			if lerr != nil {
				continue
			}
			m.bindSessionWorktree(sess.ID, res.RepoRoot, res.WorktreePath, res.WSLUnixPath, res.Branch, offset, res.AssignedPort, isWSLTermProfile(prof), firstNonEmpty(prof.Distro, proj.WSLDistro))
			launched = append(launched, sess)
		}
		if autoGrid && len(launched) > 1 {
			m.ws.GridMode = true
			ids := make([]string, 0, 4)
			for i := 0; i < len(launched) && i < 4; i++ {
				ids = append(ids, launched[i].ID)
			}
			m.ws.GridSessionIDs = ids
			m.ws.GridCustomized = true
		}
		m.ws.TaskModal.Open = false
		m.ws.TaskModal.BatchText = ""
		m.toast(i18n.T("t_termcmd_wt_toast_batch_done"), i18n.Tf("t_termcmd_wt_toast_batch_desc", i18n.Args{"count": len(launched)}), "success")
		return nil
	}

	m.ws.TaskModal.Launching = true
	m.ws.TaskModal.ErrMsg = ""
	go func() {
		prepared := make([]worktreeTaskPrepared, 0, len(cleaned))
		for i, title := range cleaned {
			branch := gitops.BranchNameFromTask(title, i+1)
			offset := 0
			if portOffset {
				offset = (i + 1) * 10
			}
			ctx, cancel := context.WithTimeout(context.Background(), gitops.LongCommandTimeout)
			res, err := gitops.CreateWorktree(ctx, gitops.CreateWorktreeOptions{
				RepoDir:    repoDir,
				Branch:     branch,
				CopyEnv:    copyEnv,
				PortOffset: offset,
			})
			cancel()
			prepared = append(prepared, worktreeTaskPrepared{
				title:      title,
				prompt:     title,
				portOffset: offset,
				result:     res,
				err:        err,
			})
		}

		m.updateUI(func() {
			m.ws.TaskModal.Launching = false
			launched := make([]*terminalSession, 0, len(prepared))
			var firstErr error
			for _, item := range prepared {
				if item.err != nil {
					if firstErr == nil {
						firstErr = item.err
					}
					m.toast(i18n.T("t_termcmd_toast_batch_partial_fail"), item.title+": "+item.err.Error(), "warning")
					continue
				}
				wd := worktreeWorkDirForProfile(item.result, prof)
				sess, lerr := m.launchAgentTaskDetailed(projectID, agentID, profileID, item.title, item.prompt, wd, item.result.ExtraEnv, sanitizeEnv)
				if lerr != nil {
					if firstErr == nil {
						firstErr = lerr
					}
					m.toast(i18n.T("t_termcmd_toast_batch_partial_fail"), item.title+": "+i18n.FormatError(lerr), "warning")
					continue
				}
				m.bindSessionWorktree(sess.ID, item.result.RepoRoot, item.result.WorktreePath, item.result.WSLUnixPath, item.result.Branch, item.portOffset, item.result.AssignedPort, isWSLTermProfile(prof), firstNonEmpty(prof.Distro, proj.WSLDistro))
				launched = append(launched, sess)
			}

			if len(launched) == 0 {
				if firstErr != nil {
					m.ws.TaskModal.ErrMsg = i18n.FormatError(firstErr)
					m.toast(i18n.T("t_termcmd_wt_toast_failed"), i18n.FormatError(firstErr), "error")
				}
				return
			}
			if autoGrid && len(launched) > 1 {
				m.ws.GridMode = true
				ids := make([]string, 0, 4)
				for i := 0; i < len(launched) && i < 4; i++ {
					ids = append(ids, launched[i].ID)
				}
				m.ws.GridSessionIDs = ids
				m.ws.GridCustomized = true
			}
			m.ws.TaskModal.Open = false
			m.ws.TaskModal.BatchText = ""
			m.toast(
				i18n.T("t_termcmd_wt_toast_batch_done"),
				i18n.Tf("t_termcmd_wt_toast_batch_desc", i18n.Args{"count": len(launched)}),
				"success",
			)
		})
	}()
	return nil
}

// SubmitTaskModal 提交新建任务或批量拆需求弹窗。
func (m *Module) SubmitTaskModal() error {
	tm := &m.ws.TaskModal
	if tm.Launching {
		return nil
	}
	tm.ErrMsg = ""
	return m.executeTaskModalSubmit(tm.SanitizeEnv)
}

func (m *Module) executeTaskModalSubmit(sanitizeEnv bool) error {
	tm := &m.ws.TaskModal
	if tm.Launching {
		return nil
	}
	tm.ErrMsg = ""
	if tm.BatchMode {
		titles := termkit.ParseBatchSubtasks(tm.BatchText)
		if len(titles) == 0 {
			tm.ErrMsg = i18n.T("t_termcmd_err_batch_empty")
			return fmt.Errorf("%s", tm.ErrMsg)
		}
		if tm.UseWorktree {
			if err := m.launchBatchAgentTasksWithWorktreeAsync(tm.ProjectID, tm.AgentID, tm.ProfileID, titles, tm.AutoGrid, tm.WorktreeCopyEnv, tm.WorktreePortOffset, sanitizeEnv); err != nil {
				tm.ErrMsg = i18n.FormatError(err)
				return err
			}
			return nil
		}
		if _, err := m.launchBatchAgentTasksWithSanitize(tm.ProjectID, tm.AgentID, tm.ProfileID, titles, tm.AutoGrid, sanitizeEnv); err != nil {
			tm.ErrMsg = i18n.FormatError(err)
			return err
		}
		tm.Open = false
		tm.BatchText = ""
		return nil
	}
	if tm.UseWorktree {
		if err := m.launchSingleTaskWithWorktreeAsync(tm.ProjectID, tm.AgentID, tm.ProfileID, tm.Title, tm.TaskPrompt, tm.WorktreeCopyEnv, tm.WorktreePortOffset, sanitizeEnv); err != nil {
			tm.ErrMsg = i18n.FormatError(err)
			return err
		}
		return nil
	}
	if _, err := m.launchAgentTaskDetailed(tm.ProjectID, tm.AgentID, tm.ProfileID, tm.Title, tm.TaskPrompt, "", nil, sanitizeEnv); err != nil {
		tm.ErrMsg = i18n.FormatError(err)
		return err
	}
	tm.Open = false
	tm.Title = ""
	tm.TaskPrompt = ""
	return nil
}

// --- 常驻开发服务生命周期与底部服务抽屉 ---

func (m *Module) findServiceSession(projectID, serviceID string) *terminalSession {
	for _, s := range m.ws.ServiceSessions {
		if s.ProjectID == projectID && s.ServiceID == serviceID {
			return s
		}
	}
	return nil
}

func (m *Module) findServiceSessionByID(sessID string) *terminalSession {
	for _, s := range m.ws.ServiceSessions {
		if s.ID == sessID {
			return s
		}
	}
	return nil
}

func (m *Module) activeServiceSession() *terminalSession {
	for _, s := range m.ws.ServiceSessions {
		if s.ID == m.ws.ActiveServiceSessID {
			return s
		}
	}
	if len(m.ws.ServiceSessions) > 0 {
		m.ws.ActiveServiceSessID = m.ws.ServiceSessions[0].ID
		return m.ws.ServiceSessions[0]
	}
	return nil
}

func (m *Module) runningServiceCount() int {
	n := 0
	for _, s := range m.ws.ServiceSessions {
		if s.hasRunningPane() {
			n++
		}
	}
	return n
}

func (m *Module) totalConfiguredServiceCount() int {
	n := 0
	for _, w := range m.ws.Workspaces {
		n += len(w.Services)
	}
	return n
}

func (m *Module) projectServiceStats(proj termkit.ProjectWorkspace) (running, total int) {
	total = len(proj.Services)
	for _, svc := range proj.Services {
		if s := m.findServiceSession(proj.ID, svc.ID); s != nil && s.hasRunningPane() {
			running++
		}
	}
	return running, total
}

// StartProjectService 启动项目下的常驻开发服务（在底部 Win PowerShell 抽屉中运行，不打断顶部 Agent 对话）
func (m *Module) StartProjectService(projectID, serviceID string, openDrawer bool) (*terminalSession, error) {
	return m.startProjectService(projectID, serviceID, openDrawer, false)
}

func (m *Module) startProjectService(projectID, serviceID string, openDrawer, validated bool) (*terminalSession, error) {
	proj, _ := m.findProjectWorkspace(projectID)
	if proj == nil {
		return nil, fmt.Errorf("%s", i18n.T("t_termcmd_err_proj_not_found"))
	}
	var spec *termkit.ServiceSpec
	for i := range proj.Services {
		if proj.Services[i].ID == serviceID {
			spec = &proj.Services[i]
			break
		}
	}
	if spec == nil {
		return nil, fmt.Errorf("%s", i18n.T("t_termcmd_err_svc_not_found"))
	}

	if existing := m.findServiceSession(projectID, serviceID); existing != nil {
		if existing.hasRunningPane() {
			m.ws.ActiveServiceSessID = existing.ID
			if openDrawer {
				m.ws.ServiceDrawerOpen = true
			}
			return existing, nil
		}
		m.CloseServiceSession(existing.ID)
	}

	var prof termkit.Profile
	if spec.ProfileID != "" {
		if found, ok := m.findTerminalProfile(spec.ProfileID); ok {
			prof = found
		}
	}
	if prof.ID == "" {
		prof = m.defaultServiceProfileForProject(*proj)
	}
	workDir, isWSL, distro := termkit.ResolveProjectDir(*proj, prof, spec.WorkDir)
	if !m.isDemo() && !validated {
		if err := m.terminalDirValidator()(workDir, isWSL, distro); err != nil {
			return nil, err
		}
	}
	env := m.findEnvForProfile(prof, distro)

	sessID := m.nextTerminalID("svc")
	title := proj.Name + " · " + spec.Name
	pane, err := m.createTerminalPaneWithOpts(
		sessID, prof, workDir, spec.Command, env, title,
		termkit.LaunchOptions{ExitOnComplete: true, StrictWorkDir: true},
		"",
	)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	sess := &terminalSession{
		ID:           sessID,
		CustomTitle:  spec.Name,
		AutoTitle:    title,
		ProjectID:    proj.ID,
		ServiceID:    spec.ID,
		IsService:    true,
		Profile:      prof,
		Env:          env,
		Root:         termkit.NewLeaf(pane.ID),
		Panes:        map[string]*terminalPane{pane.ID: pane},
		ActivePaneID: pane.ID,
		Activity:     "working",
		LastOutputAt: now,
		CreatedAt:    now,
		LastActiveAt: now,
	}
	m.ws.ServiceSessions = append(m.ws.ServiceSessions, sess)
	m.ws.ActiveServiceSessID = sess.ID
	if openDrawer {
		m.ws.ServiceDrawerOpen = true
	}
	return sess, nil
}

// StopProjectService 停止指定常驻开发服务并回收其 ConPTY 进程
func (m *Module) StopProjectService(projectID, serviceID string) {
	m.cancelTerminalIO("service:" + projectID + ":" + serviceID)
	if s := m.findServiceSession(projectID, serviceID); s != nil {
		m.CloseServiceSession(s.ID)
	}
}

// RestartProjectService 一键重启指定常驻开发服务并聚焦到底部服务抽屉
func (m *Module) RestartProjectService(projectID, serviceID string) error {
	m.StopProjectService(projectID, serviceID)
	_, err := m.StartProjectService(projectID, serviceID, true)
	return err
}

func (m *Module) StartAllProjectServices(projectID string) {
	proj, _ := m.findProjectWorkspace(projectID)
	if proj == nil {
		return
	}
	for _, svc := range proj.Services {
		m.StartProjectServiceAsync(projectID, svc.ID, false)
	}
}

func (m *Module) StopAllProjectServices(projectID string) {
	proj, _ := m.findProjectWorkspace(projectID)
	if proj == nil {
		return
	}
	for _, svc := range proj.Services {
		m.StopProjectService(proj.ID, svc.ID)
	}
}

// FocusServiceInDrawer 点击侧边栏服务行：若未运行则启动，随后在底部抽屉展开日志（不打断上方 Agent）
func (m *Module) FocusServiceInDrawer(projectID, serviceID string) {
	if s := m.findServiceSession(projectID, serviceID); s != nil && s.hasRunningPane() {
		m.ws.ActiveServiceSessID = s.ID
		m.ws.ServiceDrawerOpen = true
		return
	}
	m.StartProjectServiceAsync(projectID, serviceID, false)
}

// CloseServiceSession 关闭单个底部服务终端会话并释放其 ConPTY
func (m *Module) CloseServiceSession(sessID string) {
	idx := -1
	for i, s := range m.ws.ServiceSessions {
		if s.ID == sessID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	sess := m.ws.ServiceSessions[idx]
	m.cancelTerminalIO("service:" + sess.ProjectID + ":" + sess.ServiceID)
	for _, p := range sess.Panes {
		if p != nil && p.Term != nil {
			_ = p.Term.Close()
			p.Term = nil
		}
	}
	m.ws.ServiceSessions = append(m.ws.ServiceSessions[:idx], m.ws.ServiceSessions[idx+1:]...)
	if m.ws.ActiveServiceSessID == sessID {
		if len(m.ws.ServiceSessions) == 0 {
			m.ws.ActiveServiceSessID = ""
		} else {
			if idx >= len(m.ws.ServiceSessions) {
				idx = len(m.ws.ServiceSessions) - 1
			}
			m.ws.ActiveServiceSessID = m.ws.ServiceSessions[idx].ID
		}
	}
}

// ToggleServiceDrawer 展开或收起底部常驻服务抽屉（快捷键 Ctrl+`）
func (m *Module) ToggleServiceDrawer() {
	m.ws.ServiceDrawerOpen = !m.ws.ServiceDrawerOpen
	if m.ws.ServiceDrawerOpen && m.ws.ActiveServiceSessID == "" && len(m.ws.ServiceSessions) > 0 {
		m.ws.ActiveServiceSessID = m.ws.ServiceSessions[0].ID
	}
}

// --- 状态雷达（Working / 等你处理 Ready / Bell / OSC 通知 / 输出静默探测） ---

func (m *Module) onTerminalPaneTitle(sessID, title string) {
	sess := m.findTerminalSession(sessID)
	if sess == nil || sess.IsService {
		return
	}
	sess.RadarRevision++
	state, kind := detectTerminalTitleActivity(title)
	if ap := sess.activePane(); ap != nil {
		ap.ActivityHint = state
	}
	if state == "" {
		return
	}
	now := time.Now()
	if state == "working" {
		sess.Activity = "working"
		sess.EverWorked = true
		sess.WorkCyclePending = true
		sess.NeedsAttention = false
		sess.AttentionReason = ""
		sess.AttentionKind = ""
		sess.LastOutputAt = now
		m.syncTickHints()
		return
	}
	if state == "attention" {
		prev := sess.Activity
		if kind == "ready" {
			if prev != "working" && !sess.WorkCyclePending {
				sess.Activity = "idle"
				m.syncTickHints()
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
		m.syncTickHints()
	}
}

func (m *Module) onTerminalPaneBell(sessID, reason string) {
	sess := m.findTerminalSession(sessID)
	if sess == nil || sess.IsService {
		return
	}
	focusedNow := m.isSessionDirectlyFocused(sess.ID)
	if focusedNow && !sess.LastUserInputAt.IsZero() && time.Since(sess.LastUserInputAt) < terminalTypingBellIgnoreWindow {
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
		sess.AttentionAt = time.Now()
	} else if sess.Activity == "working" {
		sess.Activity = "idle"
	}
	m.emitTerminalGentleReminder(sess, "bell", "", msg, focusedNow)
	m.syncTickHints()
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
	m.syncTickHints()
}

const agentTurnSettlementGrace = 3 * time.Second

func (m *Module) agentTurnSettlementDelay() time.Duration {
	if m != nil && m.settlementGraceOverride > 0 {
		return m.settlementGraceOverride
	}
	return agentTurnSettlementGrace
}

func (m *Module) scheduleAgentTurnSettlement(sessID string) {
	if m == nil || strings.TrimSpace(sessID) == "" || m.quittingFlag.Load() {
		return
	}
	m.settlementMu.Lock()
	if m.settlementTimers == nil {
		m.settlementTimers = make(map[string]*time.Timer)
	}
	if m.settlementTokens == nil {
		m.settlementTokens = make(map[string]uint64)
	}
	if _, exists := m.settlementTimers[sessID]; exists {
		m.settlementMu.Unlock()
		return
	}
	tok := m.settlementTokens[sessID] + 1
	m.settlementTokens[sessID] = tok
	delay := m.agentTurnSettlementDelay()
	m.settlementTimers[sessID] = time.AfterFunc(delay, func() {
		if m.quittingFlag.Load() {
			return
		}
		m.updateUI(func() {
			m.settleAgentTurnIfCurrent(sessID, tok)
		})
	})
	m.settlementMu.Unlock()
}

func (m *Module) settleAgentTurnIfCurrent(sessID string, tok uint64) {
	if m == nil || m.quitting || m.quittingFlag.Load() {
		return
	}
	m.settlementMu.Lock()
	if m.settlementTokens[sessID] != tok {
		m.settlementMu.Unlock()
		return
	}
	delete(m.settlementTimers, sessID)
	m.settlementMu.Unlock()

	sess, isSvc := m.findSessionByIDAny(sessID)
	if sess == nil || isSvc || sess.IsService || sess.Activity == "exited" {
		return
	}
	if sess.HookState != "working" {
		return
	}
	sess.HookState = "idle"
	sess.WorkCyclePending = false
	sess.RadarRevision++
	if ap := sess.activePane(); ap != nil && ap.ActivityHint == "working" {
		ap.ActivityHint = ""
	}
	if !hasExplicitTerminalAlert(sess) && sess.Activity == "working" {
		sess.Activity = "idle"
	}
	m.syncTickHints()
	m.bumpSidebar()
	m.bumpMain()
}

func (m *Module) cancelAgentTurnSettlement(sessID string) {
	if m == nil || strings.TrimSpace(sessID) == "" {
		return
	}
	m.settlementMu.Lock()
	if m.settlementTokens == nil {
		m.settlementTokens = make(map[string]uint64)
	}
	m.settlementTokens[sessID]++
	if t := m.settlementTimers[sessID]; t != nil {
		t.Stop()
		delete(m.settlementTimers, sessID)
	}
	m.settlementMu.Unlock()
}

func (m *Module) cancelAllAgentTurnSettlements() {
	if m == nil {
		return
	}
	m.settlementMu.Lock()
	for id, t := range m.settlementTimers {
		if t != nil {
			t.Stop()
		}
		if m.settlementTokens != nil {
			m.settlementTokens[id]++
		}
		delete(m.settlementTimers, id)
	}
	m.settlementMu.Unlock()
}

func (m *Module) publishTerminalProgramStatusEvent(sess *terminalSession, pane *terminalPane, rep termkit.ProgramStatusReport, at time.Time) {
	if m == nil || m.host == nil || sess == nil {
		return
	}
	bus := m.host.Events()
	if bus == nil {
		return
	}
	state := strings.ToLower(strings.TrimSpace(string(rep.State)))
	if rep.State == termkit.ProgramStatusClear || state == "" {
		state = "idle"
	}
	workDir := ""
	if pane != nil {
		workDir, _ = m.effectiveTerminalPaneLiveDir(sess, pane)
	}
	agentID := firstNonEmpty(
		normalizeTerminalAgentID(rep.App),
		normalizeTerminalAgentID(sess.AgentID),
		strings.TrimSpace(sess.AgentID),
		strings.TrimSpace(rep.App),
	)
	uistore.Publish(bus, host.TerminalProgramStatusEvent{
		SessionID: sess.ID,
		AgentID:   agentID,
		WorkDir:   workDir,
		State:     state,
		Kind:      strings.TrimSpace(rep.Kind),
		Title:     strings.TrimSpace(rep.Title),
		Message:   strings.TrimSpace(rep.Message),
		At:        at,
	})
}

func (m *Module) sessionMatchesWorkDirKey(s *terminalSession, targetKey string) bool {
	if s == nil || targetKey == "" {
		return false
	}
	for _, pid := range orderedTerminalPaneIDs(s) {
		p := s.Panes[pid]
		if p == nil {
			continue
		}
		liveDir, distro := m.effectiveTerminalPaneLiveDir(s, p)
		if liveDir == "" {
			continue
		}
		ck := normalizeOccupancyDirKey(liveDir, distro)
		if ck == targetKey || isOccupancyKeyWithinTarget(targetKey, ck) {
			return true
		}
	}
	return false
}

func (m *Module) matchSessionForAgentHook(ev host.AgentProgramHookEvent) *terminalSession {
	if sid := strings.TrimSpace(ev.SessionID); sid != "" {
		if sess, isSvc := m.findSessionByIDAny(sid); sess != nil && !isSvc && !sess.IsService {
			return sess
		}
	}
	targetKey := normalizeOccupancyDirKey(ev.WorkDir, "")
	if targetKey == "" {
		return nil
	}
	if active := m.activeTerminalSession(); active != nil && !active.IsService && m.sessionMatchesWorkDirKey(active, targetKey) {
		return active
	}
	return nil
}

func (m *Module) onAgentProgramHook(ev host.AgentProgramHookEvent) {
	if m == nil || m.quitting || m.quittingFlag.Load() {
		return
	}
	sess := m.matchSessionForAgentHook(ev)
	if sess == nil || sess.IsService || sess.Activity == "exited" {
		return
	}
	state := strings.ToLower(strings.TrimSpace(ev.State))
	if state == "" {
		return
	}
	m.cancelAgentTurnSettlement(sess.ID)
	now := ev.ReceivedAt
	if now.IsZero() {
		now = time.Now()
	}
	pane := sess.activePane()
	sess.HookState = state
	sess.HookAgentID = firstNonEmpty(strings.TrimSpace(ev.AgentID), sess.HookAgentID)
	sess.HookEventAt = now
	sess.RadarRevision++

	switch state {
	case "working":
		if pane != nil {
			pane.ActivityHint = "working"
		}
		sess.Activity = "working"
		sess.EverWorked = true
		sess.WorkCyclePending = true
		sess.NeedsAttention = false
		sess.AttentionReason = ""
		sess.AttentionKind = ""
		sess.LastOutputAt = now

	case "waiting":
		if pane != nil {
			pane.ActivityHint = "attention"
		}
		sess.WorkCyclePending = false
		focusedNow := m.isSessionDirectlyFocused(sess.ID)
		reason := firstNonEmpty(strings.TrimSpace(ev.Message), strings.TrimSpace(ev.ToolName), i18n.T("t_termcmd_radar_waiting_reason"))
		if !focusedNow {
			sess.Activity = "attention"
			sess.NeedsAttention = true
			sess.AttentionKind = "action_required"
			sess.AttentionReason = reason
			sess.AttentionAt = now
			m.emitTerminalGentleReminder(sess, "action_required", ev.ToolName, ev.Message, false)
		} else {
			sess.Activity = "idle"
			m.emitTerminalGentleReminder(sess, "action_required", ev.ToolName, ev.Message, true)
		}

	case "done":
		if pane != nil {
			pane.ActivityHint = "attention"
			if pane.Progress.State != termkit.ProgressCleared {
				pane.Progress = termkit.ProgressReport{}
				m.syncTaskbarProgress()
			}
		}
		prev := sess.Activity
		if prev != "working" && !sess.WorkCyclePending {
			sess.Activity = "idle"
		} else {
			sess.WorkCyclePending = false
			focusedNow := m.isSessionDirectlyFocused(sess.ID)
			reason := firstNonEmpty(strings.TrimSpace(ev.Message), i18n.T("t_termcmd_radar_ready_reason"))
			if !focusedNow {
				sess.Activity = "attention"
				sess.NeedsAttention = true
				sess.AttentionKind = "ready"
				sess.AttentionReason = reason
				sess.AttentionAt = now
				m.emitTerminalGentleReminder(sess, "ready", "", ev.Message, false)
			} else {
				sess.Activity = "idle"
				if prev == "working" {
					m.emitTerminalGentleReminder(sess, "ready", "", ev.Message, true)
				}
			}
		}

	case "error":
		if pane != nil {
			pane.ActivityHint = "attention"
			if pane.Progress.State != termkit.ProgressCleared {
				pane.Progress = termkit.ProgressReport{State: termkit.ProgressError, Percent: max(pane.Progress.Percent, 10)}
				m.syncTaskbarProgress()
			}
		}
		sess.WorkCyclePending = false
		focusedNow := m.isSessionDirectlyFocused(sess.ID)
		reason := firstNonEmpty(strings.TrimSpace(ev.Message), i18n.T("t_term_alert_desc_exit"))
		if !focusedNow {
			sess.Activity = "attention"
			sess.NeedsAttention = true
			sess.AttentionKind = "exit_error"
			sess.AttentionReason = reason
			sess.AttentionAt = now
			m.emitTerminalGentleReminder(sess, "exit_error", "", ev.Message, false)
		} else {
			sess.Activity = "idle"
			m.emitTerminalGentleReminder(sess, "exit_error", "", ev.Message, true)
		}

	case "idle":
		if pane != nil {
			pane.ActivityHint = ""
		}
		if !hasExplicitTerminalAlert(sess) && sess.Activity == "working" {
			sess.Activity = "idle"
		}
	}

	m.syncTickHints()
	m.bumpSidebar()
	m.bumpMain()
}

func (m *Module) onTerminalPaneProgramStatus(sessID string, pane *terminalPane, rep termkit.ProgramStatusReport) {
	sess := m.findTerminalSession(sessID)
	if sess == nil || sess.IsService {
		return
	}
	if pane == nil {
		pane = sess.activePane()
	}
	sess.RadarRevision++
	now := time.Now()
	defer m.publishTerminalProgramStatusEvent(sess, pane, rep, now)

	switch rep.State {
	case termkit.ProgramStatusWorking:
		m.cancelAgentTurnSettlement(sess.ID)
		if pane != nil {
			pane.ActivityHint = "working"
			if rep.HasProgress {
				pane.Progress = termkit.ProgressReport{State: termkit.ProgressNormal, Percent: rep.Progress}
				m.syncTaskbarProgress()
			}
		}
		sess.Activity = "working"
		sess.EverWorked = true
		sess.WorkCyclePending = true
		sess.NeedsAttention = false
		sess.AttentionReason = ""
		sess.AttentionKind = ""
		sess.LastOutputAt = now
		m.syncTickHints()

	case termkit.ProgramStatusWaiting:
		// OSC 7501 waiting (e.g. AGY approval/question) always elevates to attention even when Hook still says working.
		m.cancelAgentTurnSettlement(sess.ID)
		sess.HookState = "waiting"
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
		m.syncTickHints()

	case termkit.ProgramStatusDone:
		if pane != nil && pane.Progress.State != termkit.ProgressCleared {
			pane.Progress = termkit.ProgressReport{}
			m.syncTaskbarProgress()
		}
		if sess.HookState == "working" && sess.Activity == "working" {
			m.scheduleAgentTurnSettlement(sess.ID)
			m.syncTickHints()
			return
		}
		m.cancelAgentTurnSettlement(sess.ID)
		if pane != nil {
			pane.ActivityHint = "attention"
		}
		prev := sess.Activity
		if prev != "working" && !sess.WorkCyclePending {
			sess.Activity = "idle"
			m.syncTickHints()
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
		m.syncTickHints()

	case termkit.ProgramStatusError:
		m.cancelAgentTurnSettlement(sess.ID)
		sess.HookState = "error"
		if pane != nil {
			pane.ActivityHint = "attention"
			if pane.Progress.State != termkit.ProgressCleared {
				pane.Progress = termkit.ProgressReport{State: termkit.ProgressError, Percent: max(pane.Progress.Percent, 10)}
				m.syncTaskbarProgress()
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
		m.syncTickHints()

	case termkit.ProgramStatusIdle, termkit.ProgramStatusClear:
		if pane != nil && rep.State == termkit.ProgramStatusClear && pane.Progress.State != termkit.ProgressCleared {
			pane.Progress = termkit.ProgressReport{}
			m.syncTaskbarProgress()
		}
		if sess.HookState == "working" && sess.Activity == "working" {
			m.scheduleAgentTurnSettlement(sess.ID)
			m.syncTickHints()
			return
		}
		m.cancelAgentTurnSettlement(sess.ID)
		if pane != nil {
			pane.ActivityHint = ""
		}
		if !hasExplicitTerminalAlert(sess) && sess.Activity == "working" {
			sess.Activity = "idle"
		}
		m.syncTickHints()
	}
}

func (m *Module) onTerminalPaneExit(sessID string, code int) {
	if svc := m.findServiceSessionByID(sessID); svc != nil {
		svc.RadarRevision++
		svc.Activity = "exited"
		if code != 0 {
			m.toast(i18n.T("t_termcmd_toast_svc_exited"), fmt.Sprintf("%s (exit %d)", svc.displayTitle(), code), "warning")
		}
		return
	}
	sess := m.findTerminalSession(sessID)
	if sess == nil {
		return
	}
	m.cancelAgentTurnSettlement(sess.ID)
	sess.HookState = ""
	prevWorked := sess.EverWorked || sess.Activity == "working"
	sess.Activity = "exited"
	sess.WorkCyclePending = false
	sess.RadarRevision++
	focusedNow := m.isSessionDirectlyFocused(sess.ID)
	if code != 0 {
		sess.NeedsAttention = true
		sess.AttentionKind = "exit_error"
		sess.AttentionReason = i18n.Tf("t_termcmd_radar_exited_error", i18n.Args{"code": code})
		sess.AttentionAt = time.Now()
		m.emitTerminalGentleReminder(sess, "exit_error", "", sess.AttentionReason, focusedNow)
		m.syncTickHints()
		return
	}
	if !focusedNow && prevWorked {
		sess.NeedsAttention = true
		sess.AttentionKind = "exit_ok"
		sess.AttentionReason = i18n.T("t_termcmd_radar_exited_ok")
		sess.AttentionAt = time.Now()
		m.emitTerminalGentleReminder(sess, "exit_ok", "", sess.AttentionReason, false)
	}
	m.syncTickHints()
}

func (m *Module) isSessionDirectlyFocused(sessID string) bool {
	if !m.isMainWindowInteractable() || strings.TrimSpace(sessID) == "" {
		return false
	}
	return m.isSessionVisibleInActiveView(sessID)
}

// MarkSessionSeen 清除单条会话的「等你处理」提醒标记
func (m *Module) MarkSessionSeen(sess *terminalSession) {
	if sess == nil {
		return
	}
	if !sess.NeedsAttention && sess.AttentionReason == "" && sess.AttentionKind == "" && sess.Activity != "attention" {
		return
	}
	sess.RadarRevision++
	sess.NeedsAttention = false
	sess.AttentionReason = ""
	sess.AttentionKind = ""
	sess.WorkCyclePending = false
	if sess.Activity == "attention" {
		sess.Activity = "idle"
	}
	m.syncTickHints()
}

// AttentionTerminalCount 返回当前等待用户处理的并发 Agent 会话数（默认仅统计明确未读提醒；开启静默兼容模式时包含 idle）
func (m *Module) AttentionTerminalCount() int {
	n := 0
	for _, s := range m.ws.Sessions {
		if m.hasVisibleTerminalAlert(s) {
			n++
		}
	}
	return n
}

// JumpToNextAttentionTerminal 跳转到下一条「等你处理」的 Agent 会话（快捷键 Alt+N）
func (m *Module) JumpToNextAttentionTerminal() bool {
	if len(m.ws.Sessions) == 0 {
		return false
	}
	curID := m.ws.ActiveSessionID
	curIdx := -1
	for i, s := range m.ws.Sessions {
		if s.ID == curID {
			curIdx = i
			break
		}
	}
	for offset := 1; offset <= len(m.ws.Sessions); offset++ {
		idx := (curIdx + offset) % len(m.ws.Sessions)
		s := m.ws.Sessions[idx]
		if m.hasVisibleTerminalAlert(s) {
			return m.FocusTerminalSessionSmart(s.ID)
		}
	}
	return false
}

type radarTarget struct {
	sess       *terminalSession
	pane       *terminalPane
	revision   uint64
	sessID     string
	term       *terminal.Terminal
	preview    *terminalOutputPreview
	previewSeq uint64
	unchanged  bool
	lastHash   uint64
	lastLen    int
	textFn     func() string
}

type radarSample struct {
	sess       *terminalSession
	pane       *terminalPane
	term       *terminal.Terminal
	preview    *terminalOutputPreview
	previewSeq uint64
	hasPreview bool
	revision   uint64
	sessID     string
	hash       uint64
	length     int
}

func (m *Module) dispatchTerminalRadarUI(fn func()) {
	if m.ws.RadarUpdateUI != nil {
		m.ws.RadarUpdateUI(fn)
		return
	}
	m.updateUI(fn)
}

func (m *Module) collectTerminalRadarTargetsLocked() []radarTarget {
	var snap []radarTarget
	for _, s := range m.ws.Sessions {
		ap := s.activePane()
		if ap == nil || !ap.Running || ap.Exited {
			continue
		}
		if ap.OutputPreview != nil {
			curSeq := ap.OutputPreview.Seq()
			if s.RadarPane == ap && s.RadarHasPreviewSeq && curSeq == s.LastPreviewSeq {
				if s.Activity != "working" {
					// Output sequence unchanged and not waiting for 4s silence transition: skip completely (0 B/op, 0 C-FFI).
					continue
				}
				snap = append(snap, radarTarget{
					sessID:     s.ID,
					sess:       s,
					pane:       ap,
					revision:   s.RadarRevision,
					term:       ap.Term,
					preview:    ap.OutputPreview,
					previewSeq: curSeq,
					unchanged:  true,
					lastHash:   s.LastTextHash,
					lastLen:    s.LastTextLen,
				})
				continue
			}
			snap = append(snap, radarTarget{
				sessID:   s.ID,
				sess:     s,
				pane:     ap,
				revision: s.RadarRevision,
				term:     ap.Term,
				preview:  ap.OutputPreview,
			})
		} else if ap.Term != nil {
			term := ap.Term
			snap = append(snap, radarTarget{sessID: s.ID, sess: s, pane: ap, revision: s.RadarRevision, term: term, textFn: term.Text})
		} else if m.ws.RadarUpdateUI != nil && len(ap.DemoLines) > 0 {
			lines := append([]string(nil), ap.DemoLines...)
			snap = append(snap, radarTarget{
				sess: s, pane: ap, revision: s.RadarRevision,
				sessID: s.ID,
				textFn: func() string { return strings.Join(lines, "\n") },
			})
		}
	}
	return snap
}

func (m *Module) sampleTerminalRadarTargets(targets []radarTarget) []radarSample {
	if len(targets) == 0 {
		return nil
	}
	samples := make([]radarSample, 0, len(targets))
	strictIdle := m.ws.ForceStrictIdleMode
	for _, t := range targets {
		if t.unchanged {
			samples = append(samples, radarSample{
				sess:       t.sess,
				pane:       t.pane,
				term:       t.term,
				preview:    t.preview,
				previewSeq: t.previewSeq,
				hasPreview: t.preview != nil,
				revision:   t.revision,
				sessID:     t.sessID,
				hash:       t.lastHash,
				length:     t.lastLen,
			})
			continue
		}
		if t.preview != nil {
			txt, seq := t.preview.Snapshot()
			h, normLen := fnv64aNormalizedTail(ansi.Strip(txt), 2048)
			samples = append(samples, radarSample{
				sess:       t.sess,
				pane:       t.pane,
				term:       t.term,
				preview:    t.preview,
				previewSeq: seq,
				hasPreview: true,
				revision:   t.revision,
				sessID:     t.sessID,
				hash:       h,
				length:     normLen,
			})
			continue
		}
		if t.textFn == nil {
			continue
		}
		txt := t.textFn()
		var h uint64
		var normLen int
		if t.term != nil || strictIdle {
			h, normLen = fnv64aNormalizedTail(txt, 2048)
		} else {
			h = fnv64aTail(txt, 2048)
			normLen = len(txt)
		}
		samples = append(samples, radarSample{
			sess: t.sess, pane: t.pane, term: t.term, revision: t.revision,
			sessID: t.sessID,
			hash:   h,
			length: normLen,
		})
	}
	return samples
}

// pollTerminalRadar 用于后台协程或测试自定义 RadarUpdateUI 调度器执行一次完整终端注意力雷达采样。
func (m *Module) pollTerminalRadar() {
	if m.isDemo() || (m.disableDesktop() && m.ws.RadarUpdateUI == nil) {
		return
	}
	ch := make(chan []radarTarget, 1)
	m.dispatchTerminalRadarUI(func() {
		ch <- m.collectTerminalRadarTargetsLocked()
	})

	var targets []radarTarget
	select {
	case targets = <-ch:
	case <-m.stopCh:
		return
	case <-time.After(1500 * time.Millisecond):
		return
	}
	if len(targets) == 0 {
		return
	}

	samples := m.sampleTerminalRadarTargets(targets)
	if len(samples) == 0 {
		return
	}

	now := time.Now()
	done := make(chan struct{}, 1)
	m.dispatchTerminalRadarUI(func() {
		m.applyTerminalRadarSamples(samples, now)
		done <- struct{}{}
	})
	select {
	case <-done:
	case <-m.stopCh:
	case <-time.After(1500 * time.Millisecond):
	}
}

func (m *Module) applyTerminalRadarSamples(samples []radarSample, now time.Time) {
	idleFallback := m.cfg().Terminal.IdleAttentionFallback
	for _, sm := range samples {
		sess := m.findTerminalSession(sm.sessID)
		if sess == nil || sess != sm.sess || sess.RadarRevision != sm.revision || sess.Activity == "exited" {
			continue
		}
		ap := sess.activePane()
		if ap == nil || ap != sm.pane || ap.Term != sm.term || ap.OutputPreview != sm.preview || !ap.Running || ap.Exited {
			continue
		}
		sess.RadarRevision++
		if sess.RadarPane != ap {
			sess.RadarPane = ap
			sess.LastTextHash = 0
			sess.LastTextLen = 0
			sess.LastPreviewSeq = 0
			sess.RadarHasPreviewSeq = false
		}
		if sm.hasPreview {
			sess.LastPreviewSeq = sm.previewSeq
			sess.RadarHasPreviewSeq = true
		}
		if sess.LastTextHash == 0 && sess.LastTextLen == 0 {
			sess.LastTextHash = sm.hash
			sess.LastTextLen = sm.length
			continue
		}
		if sm.hash != sess.LastTextHash || sm.length != sess.LastTextLen {
			sess.LastTextHash = sm.hash
			sess.LastTextLen = sm.length
			sess.LastOutputAt = now
			// 保护尚未查看的明确提醒（BEL / OSC 通知 / 明确完成或待确认 / 退出），
			// 防止通知之后的最终答案、提示符或重绘把未读提醒抹掉。
			if hasExplicitTerminalAlert(sess) {
				continue
			}
			if ap.ActivityHint == "attention" {
				continue
			}
			strictIdle := ap.Term != nil || m.ws.ForceStrictIdleMode
			if strictIdle && !sess.CreatedAt.IsZero() && now.Sub(sess.CreatedAt) < terminalStartupGraceWindow && ap.ActivityHint != "working" {
				continue
			}
			sess.Activity = "working"
			sess.EverWorked = true
			sess.WorkCyclePending = true
			sess.NeedsAttention = false
			sess.AttentionReason = ""
			sess.AttentionKind = ""
			continue
		}
		if sess.Activity == "working" && now.Sub(sess.LastOutputAt) >= 4*time.Second {
			if ap.ActivityHint != "" {
				continue
			}
			if st, _ := detectTerminalTitleActivity(ap.Title); st == "working" {
				continue
			}
			strictIdle := ap.Term != nil || m.ws.ForceStrictIdleMode
			if strictIdle && !idleFallback {
				sess.Activity = "idle"
				continue
			}
			if m.isSessionDirectlyFocused(sess.ID) {
				sess.Activity = "idle"
			} else {
				sess.Activity = "attention"
				sess.NeedsAttention = true
				sess.AttentionKind = "idle"
				sess.AttentionReason = i18n.T("t_termcmd_radar_idle_reason")
				sess.AttentionAt = now
			}
		}
	}
	m.syncTickHints()
}

func fnv64aTail(s string, maxTail int) uint64 {
	if len(s) > maxTail {
		s = s[len(s)-maxTail:]
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}

// --- 2×2 监工网格管理 ---

func (m *Module) ToggleTerminalGridMode() {
	m.ws.GridMode = !m.ws.GridMode
	if m.ws.GridMode {
		if !m.ws.GridCustomized || len(m.validExplicitGridSessions()) == 0 {
			m.ws.GridCustomized = false
			m.syncGridSessions()
		}
	}
}

func (m *Module) IsSessionInGrid(sessID string) bool {
	for _, id := range m.ws.GridSessionIDs {
		if id == sessID {
			return true
		}
	}
	return false
}

func (m *Module) ToggleSessionInGrid(sessID string) {
	if m.IsSessionInGrid(sessID) {
		m.removeSessionFromGrid(sessID)
		return
	}
	m.ensureSessionInGrid(sessID)
	m.ws.GridMode = true
}

func (m *Module) ensureSessionInGrid(sessID string) {
	if sessID == "" || m.IsSessionInGrid(sessID) {
		return
	}
	limit := m.ws.GridMax
	if limit <= 0 || limit > 4 {
		limit = 4
	}
	m.ws.GridSessionIDs = append(m.ws.GridSessionIDs, sessID)
	if len(m.ws.GridSessionIDs) > limit {
		m.ws.GridSessionIDs = m.ws.GridSessionIDs[len(m.ws.GridSessionIDs)-limit:]
	}
	m.ws.GridCustomized = true
}

func (m *Module) removeSessionFromGrid(sessID string) {
	if !m.ws.GridCustomized && len(m.ws.GridSessionIDs) == 0 {
		m.syncGridSessions()
	}
	kept := make([]string, 0, len(m.ws.GridSessionIDs))
	for _, id := range m.ws.GridSessionIDs {
		if id != sessID {
			kept = append(kept, id)
		}
	}
	m.ws.GridSessionIDs = kept
	m.ws.GridCustomized = true
}

func (m *Module) onSessionClosedFromGrid(sessID string) {
	kept := make([]string, 0, len(m.ws.GridSessionIDs))
	for _, id := range m.ws.GridSessionIDs {
		if id != sessID {
			kept = append(kept, id)
		}
	}
	m.ws.GridSessionIDs = kept
	if len(m.validExplicitGridSessions()) == 0 {
		m.ws.GridCustomized = false
	}
}

func (m *Module) validExplicitGridSessions() []*terminalSession {
	limit := m.ws.GridMax
	if limit <= 0 || limit > 4 {
		limit = 4
	}
	seen := make(map[string]bool, limit)
	out := make([]*terminalSession, 0, limit)
	for _, id := range m.ws.GridSessionIDs {
		s := m.findTerminalSession(id)
		if s == nil || seen[s.ID] || len(out) >= limit {
			continue
		}
		seen[s.ID] = true
		out = append(out, s)
	}
	return out
}

func (m *Module) syncGridSessions() {
	resolved := m.resolvedGridSessions()
	ids := make([]string, 0, len(resolved))
	for _, s := range resolved {
		ids = append(ids, s.ID)
	}
	m.ws.GridSessionIDs = ids
	if len(ids) > 0 {
		m.ws.GridCustomized = true
	}
}

func (m *Module) resolvedGridSessions() []*terminalSession {
	if m.ws.GridCustomized {
		return m.validExplicitGridSessions()
	}
	limit := m.ws.GridMax
	if limit <= 0 || limit > 4 {
		limit = 4
	}
	seen := make(map[string]bool, limit)
	out := make([]*terminalSession, 0, limit)
	add := func(s *terminalSession) {
		if s == nil || seen[s.ID] || len(out) >= limit {
			return
		}
		seen[s.ID] = true
		out = append(out, s)
	}
	for _, id := range m.ws.GridSessionIDs {
		add(m.findTerminalSession(id))
	}
	for _, s := range m.ws.Sessions {
		if s.NeedsAttention {
			add(s)
		}
	}
	add(m.activeTerminalSession())
	for _, s := range m.ws.Sessions {
		add(s)
	}
	return out
}

// FocusSessionFromGrid 从 2×2 监工网格放大聚焦到单个会话全屏操作
func (m *Module) FocusSessionFromGrid(sessID string) {
	m.ws.GridMode = false
	m.SelectTerminalSession(sessID)
}

// --- 次抛对话归档与回看重开 ---

func (m *Module) buildArchiveRecordFromSession(sess *terminalSession) termkit.ArchivedConversation {
	ap := sess.activePane()
	rawText := ""
	workDir := ""
	cmd := ""
	isWSL := sess.Profile.Kind == "wsl"
	distro := sess.Profile.Distro
	exitCode := 0
	if ap != nil {
		if ap.Term != nil {
			rawText = ap.Term.Text()
		} else if len(ap.DemoLines) > 0 {
			rawText = strings.Join(ap.DemoLines, "\n")
		}
		workDir = ap.currentDir()
		cmd = ap.Command
		isWSL = ap.Spec.IsWSL
		distro = firstNonEmpty(ap.Spec.Distro, distro)
		exitCode = ap.ExitCode
	}
	transcript, summary := termkit.CleanTerminalTranscript(rawText, 220, 16*1024)
	projName := ""
	if proj, _ := m.findProjectWorkspace(sess.ProjectID); proj != nil {
		projName = proj.Name
	}
	preset := termkit.FindAgentPreset(sess.AgentID)
	agentName := ""
	if sess.AgentID != "" {
		agentName = preset.Name
	}

	archiveID := ""
	if m.ws.QuitArchives != nil {
		archiveID = m.ws.QuitArchives[sess]
	}
	if archiveID == "" {
		archiveID = m.nextUniqueArchiveID()
	}
	return termkit.ArchivedConversation{
		ID:          archiveID,
		Title:       sess.displayTitle(),
		ProjectID:   sess.ProjectID,
		ProjectName: projName,
		AgentID:     sess.AgentID,
		AgentName:   agentName,
		ProfileID:   sess.Profile.ID,
		ProfileName: sess.Profile.Name,
		WorkDir:     workDir,
		Command:     cmd,
		IsWSL:       isWSL,
		Distro:      distro,
		CreatedAt:   sess.CreatedAt.UTC().Format(time.RFC3339),
		ArchivedAt:  termkit.NewArchiveTimestamp(),
		ExitCode:    exitCode,
		SummaryLine: summary,
		Transcript:  transcript,
	}
}

func (m *Module) prependArchiveRecord(rec termkit.ArchivedConversation) {
	kept := m.ws.Archives[:0]
	for _, old := range m.ws.Archives {
		if old.ID != rec.ID {
			kept = append(kept, old)
		}
	}
	m.ws.Archives = kept
	m.ws.Archives = append([]termkit.ArchivedConversation{rec}, m.ws.Archives...)
	if len(m.ws.Archives) > 200 {
		m.ws.Archives = m.ws.Archives[:200]
	}
	m.bumpArchivesRev()
	m.saveTerminalArchivesAsync()
}

// ArchiveTerminalSession 显式将一条完成的次抛 Agent 会话归档（保存文本快照）并关闭 ConPTY
func (m *Module) ArchiveTerminalSession(sessID string) {
	sess := m.findTerminalSession(sessID)
	if sess == nil {
		return
	}
	rec := m.buildArchiveRecordFromSession(sess)
	sess.Archived = true
	m.prependArchiveRecord(rec)
	m.CloseTerminalSession(sessID)
	m.toast(i18n.T("t_termcmd_toast_archive_saved"), rec.Title, "success")
}

// autoArchiveBeforeClose 在用户直接关闭次抛 Agent 会话前自动保留近期对话快照（纯空 Shell 不刷屏）
func (m *Module) autoArchiveBeforeClose(sess *terminalSession) {
	if sess == nil || sess.IsService || sess.Archived {
		return
	}
	rec := m.buildArchiveRecordFromSession(sess)
	if sess.AgentID == "" && strings.TrimSpace(rec.Transcript) == "" {
		return
	}
	sess.Archived = true
	m.prependArchiveRecord(rec)
}

func (m *Module) OpenArchiveViewer(item termkit.ArchivedConversation) {
	m.ws.ArchiveViewModal = terminalArchiveViewModalState{
		Open: true,
		Item: item,
	}
}

func (m *Module) DeleteArchivedConversation(arcID string) {
	m.cancelTerminalIO("archive:" + arcID)
	kept := make([]termkit.ArchivedConversation, 0, len(m.ws.Archives))
	for _, it := range m.ws.Archives {
		if it.ID != arcID {
			kept = append(kept, it)
		}
	}
	m.ws.Archives = kept
	m.bumpArchivesRev()
	if m.ws.ArchiveViewModal.Open && m.ws.ArchiveViewModal.Item.ID == arcID {
		m.ws.ArchiveViewModal.Open = false
	}
	m.saveTerminalArchivesAsync()
}

func (m *Module) ClearArchivedConversations() {
	for key := range m.ws.PendingIO {
		if strings.HasPrefix(key, "archive:") {
			m.cancelTerminalIO(key)
		}
	}
	m.ws.Archives = nil
	m.bumpArchivesRev()
	m.ws.ArchiveViewModal.Open = false
	m.saveTerminalArchivesAsync()
	m.toast(i18n.T("t_termcmd_toast_archive_cleared"), "", "info")
}

func (m *Module) archivedTerminalRequest(arc termkit.ArchivedConversation) host.TerminalLaunchRequest {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}

	var existingProj *termkit.ProjectWorkspace
	projID := ""
	if arc.ProjectID != "" {
		if p, _ := m.findProjectWorkspace(arc.ProjectID); p != nil {
			existingProj = p
			projID = p.ID
		}
	}

	workDir := strings.TrimSpace(arc.WorkDir)
	isWSL := arc.IsWSL || strings.HasPrefix(workDir, "/") || envscan.IsWSLPath(workDir)
	distro := strings.TrimSpace(arc.Distro)

	if workDir == "" && existingProj != nil {
		var prof termkit.Profile
		if arc.ProfileID != "" {
			if found, ok := m.findTerminalProfile(arc.ProfileID); ok {
				prof = found
			}
		}
		if prof.ID == "" {
			prof = m.defaultAgentProfileForProject(*existingProj)
		}
		workDir, isWSL, distro = termkit.ResolveProjectDir(*existingProj, prof, "")
	}

	cmd := strings.TrimSpace(arc.Command)
	if cmd == "" && arc.AgentID != "" && arc.AgentID != "shell" {
		cmd = termkit.FindAgentPreset(arc.AgentID).Command
	}

	envs := m.envs()
	var env envscan.Environment
	if isWSL {
		if distro == "" && existingProj != nil {
			distro = existingProj.WSLDistro
		}
		env = envscan.Environment{
			ID:     "wsl:" + strings.ToLower(firstNonEmpty(distro, "default")),
			Kind:   envscan.KindWSL,
			Distro: distro,
			Label:  firstNonEmpty(distro, "WSL"),
		}
		for _, e := range envs {
			if e.Kind == envscan.KindWSL && (distro == "" || strings.EqualFold(e.Distro, distro)) {
				env = e
				break
			}
		}
	} else {
		for _, e := range envs {
			if e.Kind == envscan.KindWindows {
				env = e
				break
			}
		}
		if env.ID == "" {
			env = envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows"}
		}
	}

	return host.TerminalLaunchRequest{
		Title:         arc.Title,
		WorkDir:       workDir,
		Command:       cmd,
		Env:           env,
		ProfileID:     arc.ProfileID,
		ProjectID:     projID,
		AgentID:       arc.AgentID,
		StrictWorkDir: true,
	}
}

func (m *Module) ReopenArchivedConversation(arc termkit.ArchivedConversation) error {
	req := m.archivedTerminalRequest(arc)
	if !m.isDemo() {
		if err := m.terminalDirValidator()(req.WorkDir, req.Env.Kind == envscan.KindWSL, req.Env.Distro); err != nil {
			return err
		}
	}
	return m.openArchivedTerminal(req)
}

func (m *Module) openArchivedTerminal(req host.TerminalLaunchRequest) error {
	if proj, _ := m.findProjectWorkspace(req.ProjectID); proj == nil {
		req.ProjectID = ""
	}
	sess, err := m.OpenEmbeddedTerminal(req)
	if err == nil {
		if sess != nil && strings.TrimSpace(req.Title) != "" {
			sess.CustomTitle = strings.TrimSpace(req.Title)
		}
		m.ws.ArchiveViewModal.Open = false
	}
	return err
}

func (m *Module) ReopenArchivedConversationAsync(arc termkit.ArchivedConversation) {
	req := m.archivedTerminalRequest(arc)
	validate := m.terminalDirValidator()
	demo := m.isDemo()
	m.runTerminalIO("archive:"+arc.ID, "t_termcmd_toast_reopen_failed", func() error {
		if demo {
			return nil
		}
		return validate(req.WorkDir, req.Env.Kind == envscan.KindWSL, req.Env.Distro)
	}, func() error { return m.openArchivedTerminal(req) })
}

// --- VS Code 深度联动 ---

func (m *Module) launchVSCode(opts registry.VSCodeOpenOptions) error {
	if m.isDemo() {
		m.toast(i18n.T("t_termcmd_toast_demo_vscode"), firstNonEmpty(opts.Path, "~"), "info")
		return nil
	}
	fn := m.ws.VSCodeLauncher
	if fn == nil {
		fn = registry.OpenInVSCode
	}
	if m.disableDesktop() {
		return fn(opts)
	}
	m.runTerminalIO("vscode:"+opts.Distro+":"+opts.Path, "t_termcmd_toast_vscode_open_failed", func() error { return fn(opts) }, nil)
	return nil
}

// OpenProjectInVSCode 一键在 VS Code 中打开项目根目录
func (m *Module) OpenProjectInVSCode(proj termkit.ProjectWorkspace) error {
	target := strings.TrimSpace(proj.WindowsDir)
	isWSL := false
	distro := strings.TrimSpace(proj.WSLDistro)
	if target == "" || envscan.IsWSLPath(target) {
		if strings.TrimSpace(proj.WSLDir) != "" {
			target = strings.TrimSpace(proj.WSLDir)
		}
		isWSL = strings.HasPrefix(target, "/") || envscan.IsWSLPath(target)
		if isWSL && distro == "" {
			distro = m.defaultAgentProfileForProject(proj).Distro
		}
	}
	if target == "" {
		return fmt.Errorf("%s", i18n.T("t_termcmd_err_proj_dir_missing"))
	}
	if err := m.launchVSCode(registry.VSCodeOpenOptions{
		Path:   target,
		IsWSL:  isWSL,
		Distro: distro,
	}); err != nil {
		m.toast(i18n.T("t_termcmd_toast_vscode_open_failed"), err.Error(), "error")
		return err
	}
	if !m.isDemo() {
		m.toast(i18n.T("t_termcmd_toast_vscode_opened_proj"), proj.Name, "success")
	}
	return nil
}

// OpenActiveTerminalInVSCode 在 VS Code 中打开当前活跃终端所在目录或所属项目
func (m *Module) OpenActiveTerminalInVSCode() error {
	sess := m.activeTerminalSession()
	if sess == nil {
		return fmt.Errorf("%s", i18n.T("t_termcmd_err_no_active_terminal"))
	}
	ap := sess.activePane()
	proj, _ := m.findProjectWorkspace(sess.ProjectID)
	if ap != nil && ap.Spec.IsWSL {
		dir := ap.currentDir()
		distro := ap.Spec.Distro
		if proj != nil {
			if dir == "" {
				dir = strings.TrimSpace(proj.WSLDir)
			}
			distro = firstNonEmpty(distro, proj.WSLDistro)
		}
		if dir != "" {
			if err := m.launchVSCode(registry.VSCodeOpenOptions{
				Path:   dir,
				IsWSL:  true,
				Distro: distro,
			}); err != nil {
				m.toast(i18n.T("t_termcmd_toast_vscode_open_failed"), err.Error(), "error")
				return err
			}
			if !m.isDemo() {
				m.toast(i18n.T("t_termcmd_toast_vscode_opened_dir"), dir, "success")
			}
			return nil
		}
	}
	if proj != nil {
		return m.OpenProjectInVSCode(*proj)
	}
	if ap == nil {
		return fmt.Errorf("%s", i18n.T("t_termcmd_err_active_pane_unavail"))
	}
	dir := ap.currentDir()
	if dir == "" {
		return fmt.Errorf("%s", i18n.T("t_termcmd_err_active_dir_missing"))
	}
	if err := m.launchVSCode(registry.VSCodeOpenOptions{
		Path:   dir,
		IsWSL:  ap.Spec.IsWSL,
		Distro: ap.Spec.Distro,
	}); err != nil {
		m.toast(i18n.T("t_termcmd_toast_vscode_open_failed"), err.Error(), "error")
		return err
	}
	if !m.isDemo() {
		m.toast(i18n.T("t_termcmd_toast_vscode_opened_dir"), dir, "success")
	}
	return nil
}

func (m *Module) hasTerminalCommanderModalOpen() bool {
	return m.ws.TaskModal.Open ||
		m.ws.ProjectModal.Open ||
		m.ws.ServiceModal.Open ||
		m.ws.ArchiveViewModal.Open
}

func (m *Module) closeTopTerminalCommanderModal() bool {
	switch {
	case m.ws.ArchiveViewModal.Open:
		m.ws.ArchiveViewModal.Open = false
		return true
	case m.ws.ServiceModal.Open:
		m.ws.ServiceModal.Open = false
		return true
	case m.ws.ProjectModal.Open:
		m.ws.ProjectModal.Open = false
		return true
	case m.ws.TaskModal.Open:
		if !m.ws.TaskModal.Launching {
			m.ws.TaskModal.Open = false
		}
		return true
	default:
		return false
	}
}

func normalizeOccupancyDirKey(rawPath, fallbackDistro string) string {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return ""
	}
	if distro, unixPath, ok := envscan.ToWSLUnixPath(trimmed); ok {
		if winPath, wok := termkit.WSLToWindowsPath(unixPath); wok {
			return strings.TrimRight(strings.ToLower(strings.ReplaceAll(filepath.Clean(winPath), `\`, "/")), "/")
		}
		uClean := strings.TrimRight(unixPath, "/")
		if uClean == "" {
			uClean = "/"
		}
		return "//wsl.localhost/" + strings.ToLower(strings.TrimSpace(distro)) + uClean
	}
	if strings.HasPrefix(trimmed, "/") && !strings.HasPrefix(trimmed, "//") {
		if winPath, wok := termkit.WSLToWindowsPath(trimmed); wok {
			return strings.TrimRight(strings.ToLower(strings.ReplaceAll(filepath.Clean(winPath), `\`, "/")), "/")
		}
		uClean := strings.TrimRight(trimmed, "/")
		if uClean == "" {
			uClean = "/"
		}
		if d := strings.ToLower(strings.TrimSpace(fallbackDistro)); d != "" {
			return "//wsl.localhost/" + d + uClean
		}
		return uClean
	}
	return strings.TrimRight(strings.ToLower(strings.ReplaceAll(filepath.Clean(trimmed), `\`, "/")), "/")
}

func isOccupancyKeyWithinTarget(candKey, targetKey string) bool {
	if candKey == "" || targetKey == "" {
		return false
	}
	if candKey == targetKey {
		return true
	}
	return strings.HasPrefix(candKey, targetKey+"/")
}

type occupiedPaneHit struct {
	paneID string
	pane   *terminalPane
	dir    string
}

func orderedTerminalPaneIDs(s *terminalSession) []string {
	if s == nil || len(s.Panes) == 0 {
		return nil
	}
	var ids []string
	seen := make(map[string]bool, len(s.Panes))
	if s.Root != nil {
		for _, id := range s.Root.PaneIDs() {
			if s.Panes[id] != nil && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	if len(ids) < len(s.Panes) {
		extra := make([]string, 0, len(s.Panes)-len(ids))
		for id, p := range s.Panes {
			if p != nil && !seen[id] {
				extra = append(extra, id)
			}
		}
		sort.Strings(extra)
		ids = append(ids, extra...)
	}
	return ids
}

// effectiveTerminalPaneLiveDir 严格以窗格实时当前目录（Sniffer OSC 7 historyDir / Term.Dir / WorkDir）为唯一真源；
// 若终端已通过 cd 切换到其他项目，绝不回退匹配冻结在启动时的 Spec.DisplayDir / Spec.Dir 或 ProjectID（#14）。
func (m *Module) effectiveTerminalPaneLiveDir(s *terminalSession, p *terminalPane) (dir string, distro string) {
	if p == nil {
		return "", ""
	}
	distro = strings.TrimSpace(p.Spec.Distro)
	if distro == "" && s != nil {
		distro = strings.TrimSpace(s.Env.Distro)
	}
	if hd := p.historyDir.Load(); hd != nil {
		if live := strings.TrimSpace(*hd); live != "" {
			return live, distro
		}
	}
	if p.Term != nil {
		if live := strings.TrimSpace(p.Term.Dir()); live != "" {
			return live, distro
		}
	}
	if wd := strings.TrimSpace(p.WorkDir); wd != "" {
		return wd, distro
	}
	for _, initDir := range []string{p.Spec.DisplayDir, p.Spec.Dir} {
		if d := strings.TrimSpace(initDir); d != "" {
			return d, distro
		}
	}
	if s != nil && s.ProjectID != "" {
		if proj, _ := m.findProjectWorkspace(s.ProjectID); proj != nil {
			if d := strings.TrimSpace(proj.WindowsDir); d != "" {
				return d, proj.WSLDistro
			}
			if d := strings.TrimSpace(proj.WSLDir); d != "" {
				return d, proj.WSLDistro
			}
		}
	}
	return "", distro
}

func occupiedPaneIdentity(hits []occupiedPaneHit) (string, []uint32) {
	var sig strings.Builder
	var pids []uint32
	for _, h := range hits {
		pid := 0
		if h.pane.RootPID != nil && !h.pane.Exited {
			pid = h.pane.RootPID()
		}
		if pid > 0 {
			pids = append(pids, uint32(pid))
		}
		fmt.Fprintf(&sig, "%s/%d/%p;", h.paneID, pid, h.pane)
	}
	return sig.String(), pids
}

func (m *Module) collectSessionOccupiedPanes(s *terminalSession, targetKey string) (hits []occupiedPaneHit, totalPanes int) {
	if s == nil || targetKey == "" {
		return nil, 0
	}
	paneIDs := orderedTerminalPaneIDs(s)
	totalPanes = len(paneIDs)
	for _, pid := range paneIDs {
		p := s.Panes[pid]
		if p == nil {
			continue
		}
		effDir, distro := m.effectiveTerminalPaneLiveDir(s, p)
		if effDir == "" {
			continue
		}
		if ck := normalizeOccupancyDirKey(effDir, distro); isOccupancyKeyWithinTarget(ck, targetKey) {
			hits = append(hits, occupiedPaneHit{
				paneID: pid,
				pane:   p,
				dir:    effDir,
			})
		}
	}
	return hits, totalPanes
}

// ListOccupiedByDir 查询终端指挥塔（含主会话、撕离独立浮窗、Quake 下拉终端与常驻开发服务）中实时工作目录位于 dirPath 下的会话或分屏窗格。
func (m *Module) ListOccupiedByDir(dirPath string) []host.OccupiedProjectItem {
	targetKey := normalizeOccupancyDirKey(dirPath, "")
	if targetKey == "" {
		return nil
	}
	var out []host.OccupiedProjectItem
	seenSess := make(map[string]bool)

	appendTermSession := func(s *terminalSession) {
		if s == nil || seenSess[s.ID] {
			return
		}
		seenSess[s.ID] = true
		hits, totalPanes := m.collectSessionOccupiedPanes(s, targetKey)
		if len(hits) == 0 {
			return
		}
		// 若全会话所有窗格均位于目标目录，按整会话列出；若仅部分分屏位于目标目录，按窗格粒度列出以免误杀其他目录分屏。
		if len(hits) >= totalPanes {
			sig, pids := occupiedPaneIdentity(hits)
			out = append(out, host.OccupiedProjectItem{PaneSignature: sig, RootPIDs: pids,
				ID:      "term:" + s.ID,
				Title:   s.displayTitle(),
				WorkDir: hits[0].dir,
				Kind:    "terminal",
				Running: s.hasRunningPane(),
			})
			return
		}
		sessTitle := s.displayTitle()
		for _, h := range hits {
			paneTitle := h.pane.displayTitle()
			title := sessTitle
			if paneTitle != "" && !strings.EqualFold(paneTitle, sessTitle) {
				title = sessTitle + " · " + paneTitle
			}
			sig, pids := occupiedPaneIdentity([]occupiedPaneHit{h})
			out = append(out, host.OccupiedProjectItem{PaneSignature: sig, RootPIDs: pids,
				ID:      "pane:" + s.ID + ":" + h.paneID,
				Title:   title,
				WorkDir: h.dir,
				Kind:    "terminal",
				Running: h.pane.Running && !h.pane.Exited,
			})
		}
	}

	for _, s := range m.ws.Sessions {
		appendTermSession(s)
	}
	if m.ws.Quake.Session != nil {
		appendTermSession(m.ws.Quake.Session)
	}
	if len(m.ws.TearOutWindows) > 0 {
		tearIDs := make([]string, 0, len(m.ws.TearOutWindows))
		for id := range m.ws.TearOutWindows {
			tearIDs = append(tearIDs, id)
		}
		sort.Strings(tearIDs)
		for _, id := range tearIDs {
			if entry := m.ws.TearOutWindows[id]; entry != nil && entry.Session != nil {
				appendTermSession(entry.Session)
			}
		}
	}

	for _, s := range m.ws.ServiceSessions {
		if s == nil {
			continue
		}
		hits, _ := m.collectSessionOccupiedPanes(s, targetKey)
		if len(hits) > 0 {
			sig, pids := occupiedPaneIdentity(hits)
			out = append(out, host.OccupiedProjectItem{PaneSignature: sig, RootPIDs: pids,
				ID:      "svc:" + s.ID,
				Title:   s.displayTitle(),
				WorkDir: hits[0].dir,
				Kind:    "service",
				Running: s.hasRunningPane(),
			})
		}
	}
	return out
}

// CloseOccupiedByID 按 ListOccupiedByDir 返回的条目标识关闭对应分屏窗格、终端会话（含 Quake 与独立浮窗）或常驻服务。
func (m *Module) CloseOccupiedByID(id string) bool {
	switch {
	case strings.HasPrefix(id, "pane:"):
		rest := strings.TrimPrefix(id, "pane:")
		sessID, paneID, ok := strings.Cut(rest, ":")
		if !ok || sessID == "" || paneID == "" {
			return false
		}
		sess, _ := m.findSessionByIDAny(sessID)
		if sess == nil || sess.Panes[paneID] == nil {
			return false
		}
		isQuake := m.ws.Quake.Session == sess
		m.CloseNativeTerminalPane(sessID, paneID)
		if isQuake {
			m.bumpQuake()
		}
		m.bumpSessionsAndChrome()
		return true

	case strings.HasPrefix(id, "term:"):
		sessID := strings.TrimPrefix(id, "term:")
		if m.ws.Quake.Session != nil && m.ws.Quake.Session.ID == sessID {
			m.closeQuakeWindow()
			m.bumpQuake()
			m.bumpSessionsAndChrome()
			return true
		}
		if m.ws.TearOutWindows[sessID] != nil {
			m.CloseTerminalSession(sessID)
			m.bumpSessionsAndChrome()
			return true
		}
		for _, s := range m.ws.Sessions {
			if s != nil && s.ID == sessID {
				m.CloseTerminalSession(sessID)
				m.bumpSessionsAndChrome()
				return true
			}
		}

	case strings.HasPrefix(id, "svc:"):
		sessID := strings.TrimPrefix(id, "svc:")
		for _, s := range m.ws.ServiceSessions {
			if s != nil && s.ID == sessID {
				m.CloseServiceSession(sessID)
				m.bumpSessionsAndChrome()
				return true
			}
		}
	}
	return false
}
