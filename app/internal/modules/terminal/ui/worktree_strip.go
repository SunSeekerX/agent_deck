package ui

import (
	"path/filepath"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/git"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

// sessionWorktreeBinding 记录单个终端会话绑定的隔离 Git Worktree 元数据。
type sessionWorktreeBinding struct {
	RepoRoot       string
	WorktreePath   string
	WSLUnixPath    string
	WorktreeBranch string
	PortOffset     int
	AssignedPort   int
	IsWSL          bool
	WSLDistro      string
}

func (m *Module) bindSessionWorktree(sessID, repoRoot, wtPath, wslUnixPath, branch string, portOffset, assignedPort int, isWSL bool, distro string) {
	if strings.TrimSpace(sessID) == "" || strings.TrimSpace(wtPath) == "" {
		return
	}
	if m.ws.SessionWorktrees == nil {
		m.ws.SessionWorktrees = map[string]sessionWorktreeBinding{}
	}
	m.ws.SessionWorktrees[sessID] = sessionWorktreeBinding{
		RepoRoot:       repoRoot,
		WorktreePath:   wtPath,
		WSLUnixPath:    wslUnixPath,
		WorktreeBranch: branch,
		PortOffset:     portOffset,
		AssignedPort:   assignedPort,
		IsWSL:          isWSL,
		WSLDistro:      distro,
	}
}

func (m *Module) sessionWorktreeInfo(sess *terminalSession) (sessionWorktreeBinding, bool) {
	if sess == nil || len(m.ws.SessionWorktrees) == 0 {
		return sessionWorktreeBinding{}, false
	}
	b, ok := m.ws.SessionWorktrees[sess.ID]
	if !ok || b.WorktreePath == "" {
		return sessionWorktreeBinding{}, false
	}
	return b, true
}

func sameGitPath(a, b string) bool {
	ca := strings.ToLower(strings.TrimRight(filepath.Clean(strings.ReplaceAll(strings.TrimSpace(a), "/", `\`)), `\`))
	cb := strings.ToLower(strings.TrimRight(filepath.Clean(strings.ReplaceAll(strings.TrimSpace(b), "/", `\`)), `\`))
	return ca != "" && ca == cb
}

func (m *Module) activeTerminalCountForWorktree(wt gitops.WorktreeInfo) int {
	n := 0
	for _, s := range m.ws.Sessions {
		if s == nil || !s.hasRunningPane() {
			continue
		}
		if b, ok := m.sessionWorktreeInfo(s); ok {
			if sameGitPath(b.WorktreePath, wt.Path) || (wt.WSLUnixPath != "" && b.WSLUnixPath == wt.WSLUnixPath) {
				n++
				continue
			}
		}
		if ap := s.activePane(); ap != nil {
			dir := ap.currentDir()
			if dir != "" && (sameGitPath(dir, wt.Path) || (wt.WSLUnixPath != "" && strings.TrimRight(dir, "/") == strings.TrimRight(wt.WSLUnixPath, "/"))) {
				n++
			}
		}
	}
	return n
}

// renderTerminalSessionWorktreeStrip 渲染单条会话绑定的隔离 Worktree 分支、分配端口与 Review/Merge 快捷动作。
func (m *Module) renderTerminalSessionWorktreeStrip(c *ui.Context, p uikit.Palette, sess *terminalSession) {
	wt, ok := m.sessionWorktreeInfo(sess)
	if !ok {
		return
	}
	ui.Row(c.Key("twt-strip-"+sess.ID)).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Row(c).Padding(1, 6).Radius(99).Background(p.PurpleSoft).Border(1, p.Purple.Alpha(0.32)).
			Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, uikit.IconLayers).Size(9.5, 9.5).TextColor(p.Purple).Shrink(0)
			ui.Text(c, wt.WorktreeBranch).FontSize(p.FS(9.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).
				TextColor(p.Purple).Direction(ui.LeftToRight).MaxWidth(110).SingleLine()
			if wt.AssignedPort > 0 {
				ui.Textf(c, ":%d", wt.AssignedPort).FontSize(p.FS(9)).Font(p.Mono()).
					FontFeatures("tnum").TextColor(p.Cyan).Direction(ui.LeftToRight).Shrink(0).SingleLine()
			}
		})
		if m.renderCompactGitActionBtn(c, p, "twt-rev-"+sess.ID, uikit.IconDiff, i18n.T("t_termcmd_wt_btn_review"), p.Accent) {
			m.openWorktreeAction("review", wt)
		}
		if m.renderCompactGitActionBtn(c, p, "twt-mrg-"+sess.ID, uikit.IconSwitch, i18n.T("t_termcmd_wt_btn_merge"), p.Success) {
			m.openWorktreeAction("merge", wt)
		}
	})
}

func (m *Module) openWorktreeAction(action string, wt sessionWorktreeBinding) {
	targetPath := wt.WorktreePath
	if action == "merge" {
		targetPath = firstNonEmpty(wt.RepoRoot, wt.WorktreePath)
	}
	if m.host != nil {
		if _, ok := host.UseService[host.CodeWorkspacePort](m.host); ok {
			m.host.SetSidebarMode("workspace")
			m.host.Navigate(host.ModuleCodeWorkspace, host.WorkspaceRoutePayload{
				GitAction: action,
				Path:      targetPath,
				Branch:    wt.WorktreeBranch,
			})
			return
		}
	}
	_ = m.launchVSCode(registry.VSCodeOpenOptions{
		Path:   targetPath,
		IsWSL:  wt.IsWSL,
		Distro: wt.WSLDistro,
	})
}

func (m *Module) renderCompactGitActionBtn(c *ui.Context, p uikit.Palette, key string, icon *ui.SVG, label string, fg ui.Color) bool {
	btn := ui.ButtonBase(c.Key("cgab-"+key)).Height(20).Padding(0, 6).Radius(5).
		AlignItems(ui.Center).Gap(3).Cursor(ui.CursorPointer).Label(label).Shrink(0)
	if btn.Hovered() {
		btn.Background(fg.Alpha(0.16)).Border(1, fg.Alpha(0.45))
	} else {
		btn.Background(p.SurfaceSub).Border(1, p.Border)
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(9.5, 9.5).TextColor(fg).Shrink(0)
		}
		ui.Text(c, label).FontSize(p.FS(10)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}
