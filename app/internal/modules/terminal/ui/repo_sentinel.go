package ui

import (
	"fmt"
	"strings"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/secguard"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type terminalRepoGuardModalState struct {
	Open      bool
	Scanning  bool
	ScanSeq   uint64
	Report    secguard.RepoSecurityReport
	OnProceed func(sanitizeEnv bool)
}

func (m *Module) clearRepoLaunchGuardModal() {
	m.repoLaunchGuard.ScanSeq++
	m.repoLaunchGuard.Scanning = false
	m.repoLaunchGuard.Open = false
	m.repoLaunchGuard.Report = secguard.RepoSecurityReport{}
	m.repoLaunchGuard.OnProceed = nil
	m.bumpModal()
}

func (m *Module) isRepoSecurityTrusted(rep secguard.RepoSecurityReport) bool {
	if rep.ConfigHash == "" {
		return true
	}
	key := secguard.CanonicalRepoKey(rep.RootDir)
	if key == "" {
		return false
	}
	trusted := m.cfg().TrustedRepos
	return trusted != nil && trusted[key] == rep.ConfigHash
}

func (m *Module) trustRepoSecurity(rep secguard.RepoSecurityReport) {
	key := secguard.CanonicalRepoKey(rep.RootDir)
	if key == "" || rep.ConfigHash == "" {
		return
	}
	m.updateCfg(func(c *appcfg.Config) {
		if c.TrustedRepos == nil {
			c.TrustedRepos = map[string]string{}
		}
		c.TrustedRepos[key] = rep.ConfigHash
	})
	m.saveConfigAsync()
	m.toast(i18n.T("t_repo_sec_toast_trusted_title"), rep.RootDir, "success")
}

// maybePromptUntrustedRepoBeforeAgentLaunch asynchronously inspects workDir off the UI thread
// before launching an AI Agent task so large repositories never stall the UI event loop.
// Returns true when the guard has taken ownership of proceeding or prompting asynchronously.
func (m *Module) maybePromptUntrustedRepoBeforeAgentLaunch(workDir, agentID string, alreadySanitized bool, proceed func(sanitizeEnv bool)) bool {
	if m.quitting {
		return true
	}
	if m.isDemo() || m.disableDesktop() || alreadySanitized {
		return false
	}
	ag := strings.ToLower(strings.TrimSpace(agentID))
	if ag == "" || ag == "shell" {
		return false
	}
	dir := strings.TrimSpace(workDir)
	if dir == "" {
		return false
	}
	if m.repoLaunchGuard.Scanning {
		return true
	}
	m.repoLaunchGuard.Scanning = true
	m.repoLaunchGuard.ScanSeq++
	seq := m.repoLaunchGuard.ScanSeq
	m.ws.TaskModal.Launching = true

	go func() {
		rep := secguard.ScanRepoSecurity(dir)
		m.updateUI(func() {
			if m.quitting || m.repoLaunchGuard.ScanSeq != seq {
				return
			}
			m.repoLaunchGuard.Scanning = false
			m.ws.TaskModal.Launching = false
			if !rep.HasHighRisks() || m.isRepoSecurityTrusted(rep) {
				m.bumpModal()
				if proceed != nil {
					proceed(false)
				}
				return
			}
			m.repoLaunchGuard.Open = true
			m.repoLaunchGuard.Report = rep
			m.repoLaunchGuard.OnProceed = proceed
			m.bumpModal()
		})
	}()
	return true
}

func (m *Module) renderRepoLaunchGuardModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.repoLaunchGuard.Open
	}, func() {
		ui.Overlay(func() {
			back := ui.Box().Key("term-reposec-launch-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(52), uikit.BackdropMotion)
			back.OnClick(m.modalRev.Action(func() {
				m.clearRepoLaunchGuardModal()
			}))
			ui.Column().Key("term-reposec-launch-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(53), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("term-reposec-launch-panel").Selectable().Style(s.Width(540), s.MaxHeight(460), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_repo_sec_launch_title"))
					uikit.StyleFloatingPanel(panel, p, 12, false)
					panel.Children(func() {
						ui.Row().Unselectable().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Danger), s.NoShrink(true))
							ui.Text(i18n.T("t_repo_sec_launch_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							uikit.RenderIconButton(p, "term-reposec-launch-x", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								m.clearRepoLaunchGuardModal()
							})
						})
						ui.Column().Style(s.Padding(12, 16), s.Gap(8), s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.Text(func() string {
								m.modalRev.Track()
								rep := m.repoLaunchGuard.Report
								return i18n.Tf("t_repo_sec_launch_desc", i18n.Args{
									"dir":   rep.RootDir,
									"count": rep.HighCount,
								})
							}).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
							type repoGuardListKey struct {
								scanSeq   uint64
								rootDir   string
								highCount int
								itemCount int
							}
							ui.ScrollView().Key("term-reposec-launch-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
								ui.DynamicOn(func() repoGuardListKey {
									m.modalRev.Track()
									rep := m.repoLaunchGuard.Report
									return repoGuardListKey{
										scanSeq:   m.repoLaunchGuard.ScanSeq,
										rootDir:   rep.RootDir,
										highCount: rep.HighCount,
										itemCount: len(rep.Items),
									}
								}, func(_ repoGuardListKey) {
									rep := m.repoLaunchGuard.Report
									ui.Column().Style(s.Gap(6)).Children(func() {
										for idx, item := range rep.Items {
											if item.Severity != secguard.SeverityHigh {
												continue
											}
											ui.Row().Key(fmt.Sprintf("term-lguard-it-%d", idx)).Style(s.Width(s.Fill), s.Padding(6, 9), s.Radius(6), s.Gap(6), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger), s.Align(s.Center)).Children(func() {
												ui.Text(item.RelPath).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Danger), s.NoShrink(true)).Direction(ui.LeftToRight)
												ui.Text(item.Detail).Style(s.FontSize(p.FS(11)), s.TextColor(p.Text), s.Grow(1))
											})
										}
									})
								})
							})
						})

						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0)).Children(func() {
							uikit.RenderPrimaryAction(p, "term-reposec-sanitized", uikit.IconShield, i18n.T("t_repo_sec_btn_launch_sanitized"), func() {
								cb := m.repoLaunchGuard.OnProceed
								m.clearRepoLaunchGuardModal()
								if cb != nil {
									cb(true)
								}
							})
							uikit.RenderPillButton(p, "term-reposec-trust", uikit.IconCheck, i18n.T("t_repo_sec_btn_trust_and_launch"), false, func() {
								rep := m.repoLaunchGuard.Report
								cb := m.repoLaunchGuard.OnProceed
								m.trustRepoSecurity(rep)
								m.clearRepoLaunchGuardModal()
								if cb != nil {
									cb(false)
								}
							})
							ui.Spacer()
							uikit.RenderPillButton(p, "term-reposec-cancel", nil, i18n.T("t_common_cancel"), false, func() {
								m.clearRepoLaunchGuardModal()
							})
						})
					})
				})
			})
		})
}
