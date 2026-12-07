package ui

import (
	"path/filepath"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/git"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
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
func (m *Module) renderTerminalSessionWorktreeStrip(p uikit.Palette, sess *terminalSession) {
	wt, ok := m.sessionWorktreeInfo(sess)
	if !ok {
		return
	}
	ui.Row().Key("twt-strip-"+sess.ID).Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {

		ui.Row().Style(style.Padding(1, 6), style.Radius(99), style.Background(p.PurpleSoft), style.BorderWidth(1), style.BorderColor(p.Purple.Alpha(0.32)), style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {

			ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(9.5, 9.5), style.TextColor(p.Purple), style.NoShrink(true))

			ui.Text(wt.WorktreeBranch).Style(style.FontSize(p.FS(9.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(600))), style.TextColor(p.Purple), style.MaxWidth(110), style.SingleLine(true)).Direction(ui.LeftToRight)

			if wt.AssignedPort > 0 {

				ui.Textf(":%d", wt.AssignedPort).Style(style.FontSize(p.FS(9)), style.Font(p.Mono()), style.FontFeatures("tnum"), style.TextColor(p.Cyan), style.NoShrink(true), style.SingleLine(true)).Direction(ui.LeftToRight)
			}
		})
		m.renderCompactGitActionBtn(p, "twt-rev-"+sess.ID, uikit.IconDiff, i18n.T("t_termcmd_wt_btn_review"), p.Accent, func() {
			m.openWorktreeAction("review", wt)
		})
		m.renderCompactGitActionBtn(p, "twt-mrg-"+sess.ID, uikit.IconSwitch, i18n.T("t_termcmd_wt_btn_merge"), p.Success, func() {
			m.openWorktreeAction("merge", wt)
		})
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

func (m *Module) renderCompactGitActionBtn(p uikit.Palette, key string, icon *ui.SVG, label string, fg style.Color, onClick ...func()) ui.Element {
	btn := ui.ButtonBase().Key("cgab-"+key).Style(
		style.Height(20), style.Padding(0, 6), style.Radius(5), style.Align(style.Center),
		style.Gap(3), style.Cursor(style.CursorPointer), style.NoShrink(true),
		style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border),
		style.Hover(style.Background(fg.Alpha(0.16)), style.BorderColor(fg.Alpha(0.45))),
	).Label(label)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(uikit.SizeAttr(9.5, 9.5), style.TextColor(fg), style.NoShrink(true))
		}
		ui.Text(label).Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(fg), style.SingleLine(true))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(uikit.Action(onClick[0]))
	}
	return btn
}
