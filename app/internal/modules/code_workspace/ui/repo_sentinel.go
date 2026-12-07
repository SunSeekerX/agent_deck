package ui

import (
	"fmt"
	"os"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/secguard"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const repoSentinelRefreshTTL = 5 * time.Second

var repoSentinelNow = time.Now

type repoSentinelUIState struct {
	Reports       map[string]secguard.RepoSecurityReport
	ScannedAt     map[string]time.Time
	Scanning      map[string]bool
	Dismissed     map[string]string // repoKey -> configHash dismissed for current session
	LastActiveKey string
	LastActiveDir string

	InspectOpen   bool
	InspectReport secguard.RepoSecurityReport

	LaunchConfirmOpen     bool
	LaunchConfirmReport   secguard.RepoSecurityReport
	LaunchCheckPending    bool
	LaunchCheckSeq        uint64
	PendingLaunchReq      host.TerminalLaunchRequest
	PendingLaunchIsWSL    bool
	PendingLaunchSlot     string
	PendingWorkspaceKey   string
	PendingWorkspaceEpoch uint64
}

func (m *Module) ensureRepoSentinelState() *repoSentinelUIState {
	if m.repoSec.Reports == nil {
		m.repoSec.Reports = map[string]secguard.RepoSecurityReport{}
	}
	if m.repoSec.ScannedAt == nil {
		m.repoSec.ScannedAt = map[string]time.Time{}
	}
	if m.repoSec.Scanning == nil {
		m.repoSec.Scanning = map[string]bool{}
	}
	if m.repoSec.Dismissed == nil {
		m.repoSec.Dismissed = map[string]string{}
	}
	return &m.repoSec
}

func (m *Module) ensureRepoSecurityScanned(rootDir string) (secguard.RepoSecurityReport, bool) {
	return m.ensureRepoSecurityScannedAt(rootDir, repoSentinelNow())
}

func (m *Module) ensureRepoSecurityScannedAt(rootDir string, now time.Time) (secguard.RepoSecurityReport, bool) {
	if m.isDemo() {
		return secguard.RepoSecurityReport{}, false
	}
	clean := strings.TrimSpace(rootDir)
	if clean == "" {
		return secguard.RepoSecurityReport{}, false
	}
	key := secguard.CanonicalRepoKey(clean)
	if key == "" {
		return secguard.RepoSecurityReport{}, false
	}
	m.repoSecMu.Lock()
	st := m.ensureRepoSentinelState()
	switched := st.LastActiveKey != "" && st.LastActiveKey != key
	st.LastActiveKey = key
	st.LastActiveDir = clean

	rep, hasCached := st.Reports[key]
	lastScan, hasScanTime := st.ScannedAt[key]
	stale := !hasCached || !hasScanTime || switched || now.Sub(lastScan) >= repoSentinelRefreshTTL

	shouldStart := stale && !st.Scanning[key]
	if shouldStart {
		st.Scanning[key] = true
	}
	m.repoSecMu.Unlock()

	if shouldStart {
		target := clean
		scanStamp := now
		go func() {
			nextRep := secguard.ScanRepoSecurity(target)
			m.updateUI(func() {
				m.repoSecMu.Lock()
				cur := m.ensureRepoSentinelState()
				delete(cur.Scanning, key)
				cur.ScannedAt[key] = scanStamp
				cur.Reports[key] = nextRep
				inspectOpen := cur.InspectOpen
				if inspectOpen && secguard.CanonicalRepoKey(cur.InspectReport.RootDir) == key {
					cur.InspectReport = nextRep
				}
				m.repoSecMu.Unlock()
				if inspectOpen {
					m.bumpFromAsync(&m.sidebarRev, &m.dockRev, &m.modalRev)
				} else {
					m.bumpFromAsync(&m.sidebarRev, &m.dockRev)
				}
			})
		}()
	}
	return rep, hasCached
}

func (m *Module) activeRepoSentinelDirLocked() (key, dir string) {
	key = m.repoSec.LastActiveKey
	if key == "" {
		return "", ""
	}
	dir = strings.TrimSpace(m.repoSec.LastActiveDir)
	if dir == "" {
		if rep, ok := m.repoSec.Reports[key]; ok {
			dir = strings.TrimSpace(rep.RootDir)
		}
	}
	return key, dir
}

// needsRepoSentinelRefresh reports whether the currently active workspace repository's security cache
// has reached its TTL so NeedsUITick wakes OnTick even when the UI is idle (no open tabs or terminals).
func (m *Module) needsRepoSentinelRefresh(now time.Time) bool {
	if m.demoModeAtomic.Load() {
		return false
	}
	m.repoSecMu.RLock()
	defer m.repoSecMu.RUnlock()
	key, dir := m.activeRepoSentinelDirLocked()
	if key == "" || dir == "" {
		return false
	}
	if m.repoSec.Scanning[key] {
		return false
	}
	lastScan, ok := m.repoSec.ScannedAt[key]
	if !ok || lastScan.IsZero() {
		return true
	}
	return now.Sub(lastScan) >= repoSentinelRefreshTTL
}

// pollRepoSentinelRefresh is invoked from OnTick when the active repository sentinel cache expires
// while the UI is idle, triggering a non-blocking background rescan.
func (m *Module) pollRepoSentinelRefresh(now time.Time) {
	if m.isDemo() || !m.needsRepoSentinelRefresh(now) {
		return
	}
	m.repoSecMu.RLock()
	_, dir := m.activeRepoSentinelDirLocked()
	m.repoSecMu.RUnlock()
	if dir != "" {
		_, _ = m.ensureRepoSecurityScannedAt(dir, now)
	}
}

func (m *Module) invalidateRepoSentinelCache() {
	m.repoSecMu.Lock()
	st := m.ensureRepoSentinelState()
	st.ScannedAt = map[string]time.Time{}
	st.LastActiveKey = ""
	st.LastActiveDir = ""
	// Cancel any in-flight pre-launch scan or confirmation modal bound to the previous workspace
	// so switching workspaces never attaches an earlier workspace's terminal into the new workspace.
	st.LaunchCheckSeq++
	st.LaunchCheckPending = false
	wasOpen := st.LaunchConfirmOpen
	st.LaunchConfirmOpen = false
	m.repoSecMu.Unlock()
	if wasOpen {
		m.bumpOverlayVisibility(&m.sidebarRev, &m.dockRev)
	}
}

func (m *Module) rescanRepoSecurityAsync(rootDir string) {
	key := secguard.CanonicalRepoKey(rootDir)
	if key == "" {
		return
	}
	m.repoSecMu.Lock()
	st := m.ensureRepoSentinelState()
	delete(st.ScannedAt, key)
	m.repoSecMu.Unlock()
	_, _ = m.ensureRepoSecurityScanned(rootDir)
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
	m.updateConfig(func(c *appcfg.Config) {
		if c.TrustedRepos == nil {
			c.TrustedRepos = map[string]string{}
		}
		c.TrustedRepos[key] = rep.ConfigHash
	})
	m.saveAppConfigAsync()
	m.sidebarRev.Bump()
	m.dockRev.Bump()
	m.modalRev.Bump()
	m.toast(i18n.T("t_repo_sec_toast_trusted_title"), rep.RootDir, "success")
}

func (m *Module) stripInvisibleFilesInRepo(rep secguard.RepoSecurityReport) {
	if len(rep.InvisibleFiles) == 0 {
		return
	}
	snapDir := ""
	if m.host != nil {
		snapDir = m.host.Layout().SnapshotsDir
	}
	maxSnaps := m.cfg().EffectiveMaxSnapshots()
	totalRemoved := 0
	for _, abs := range rep.InvisibleFiles {
		raw, err := os.ReadFile(abs)
		if err != nil {
			m.toast(i18n.T("t_sec_strip_invisible_fail_title"), err.Error(), "error")
			return
		}
		cleaned, removed := secguard.StripInvisibleUnicode(string(raw))
		if removed == 0 {
			continue
		}
		if snapDir != "" {
			if _, sErr := appcfg.CreateSnapshot(snapDir, "secguard", abs, maxSnaps); sErr != nil {
				m.toast(i18n.T("t_sec_strip_invisible_fail_title"), sErr.Error(), "error")
				return
			}
		}
		if err := appcfg.AtomicWriteFile(abs, []byte(cleaned), 0o644); err != nil {
			m.toast(i18n.T("t_sec_strip_invisible_fail_title"), err.Error(), "error")
			return
		}
		totalRemoved += removed
	}
	m.toast(
		i18n.T("t_sec_strip_invisible_done_title"),
		i18n.Tf("t_sec_strip_invisible_done_desc", i18n.Args{"count": totalRemoved}),
		"success",
	)
	m.rescanRepoSecurityAsync(rep.RootDir)
}

func (m *Module) fixRepoMissingGitignores(rep secguard.RepoSecurityReport) {
	if len(rep.MissingGitignores) == 0 {
		return
	}
	added, err := secguard.AppendGitignorePatterns(rep.RootDir, rep.MissingGitignores)
	if err != nil {
		m.toast(i18n.T("t_repo_sec_toast_gitignore_fail"), err.Error(), "error")
		return
	}
	m.toast(
		i18n.T("t_repo_sec_toast_gitignore_ok"),
		i18n.Tf("t_repo_sec_toast_gitignore_desc", i18n.Args{"count": len(added)}),
		"success",
	)
	m.rescanRepoSecurityAsync(rep.RootDir)
}

// maybeGuardWorkspaceAgentLaunch asynchronously inspects dir off the UI thread before launching
// an AI Agent so large repositories never freeze the main UI frame.
// Returns true when the guard has taken ownership of launching req (either auto-launching once the
// background scan passes, or opening the confirmation modal if untrusted high risks are found).
func (m *Module) maybeGuardWorkspaceAgentLaunch(dir string, req host.TerminalLaunchRequest, isWSL bool, dockSlot string) bool {
	if m.quitting {
		return true
	}
	if m.isDemo() || m.disableDesktop() || req.SanitizeEnv {
		return false
	}
	ag := strings.ToLower(strings.TrimSpace(req.AgentID))
	if ag == "" || ag == "shell" {
		return false
	}
	scanDir := strings.TrimSpace(dir)
	if scanDir == "" {
		return false
	}
	originWorkspaceKey := m.activeWorkspaceScopeKey()
	originWorkspaceEpoch := m.codeWS.WorkspaceEpoch

	m.repoSecMu.Lock()
	st := m.ensureRepoSentinelState()
	if st.LaunchCheckPending {
		m.repoSecMu.Unlock()
		return true
	}
	st.LaunchCheckPending = true
	st.LaunchCheckSeq++
	seq := st.LaunchCheckSeq
	m.repoSecMu.Unlock()

	go func() {
		rep := secguard.ScanRepoSecurity(scanDir)
		scanTime := repoSentinelNow()
		m.updateUI(func() {
			m.repoSecMu.Lock()
			cur := m.ensureRepoSentinelState()
			if m.quitting || cur.LaunchCheckSeq != seq {
				m.repoSecMu.Unlock()
				return
			}
			cur.LaunchCheckPending = false
			if key := secguard.CanonicalRepoKey(scanDir); key != "" {
				cur.Reports[key] = rep
				cur.ScannedAt[key] = scanTime
			}
			workspaceChanged := m.codeWS.WorkspaceEpoch != originWorkspaceEpoch ||
				m.activeWorkspaceScopeKey() != originWorkspaceKey
			if workspaceChanged {
				m.repoSecMu.Unlock()
				return
			}
			if key := secguard.CanonicalRepoKey(scanDir); key != "" {
				cur.LastActiveKey = key
				cur.LastActiveDir = scanDir
			}
			m.repoSecMu.Unlock()

			if !rep.HasHighRisks() || m.isRepoSecurityTrusted(rep) {
				m.launchWorkspaceTerminalNow(req, isWSL, dockSlot)
				return
			}
			cur.LaunchConfirmOpen = true
			cur.LaunchConfirmReport = rep
			cur.PendingLaunchReq = req
			cur.PendingLaunchIsWSL = isWSL
			cur.PendingLaunchSlot = dockSlot
			cur.PendingWorkspaceKey = originWorkspaceKey
			cur.PendingWorkspaceEpoch = originWorkspaceEpoch
			if m.window() != nil || m.uiUpdateHook != nil {
				m.bumpOverlayVisibility()
			}
		})
	}()
	return true
}

func (m *Module) launchWorkspaceTerminalNow(req host.TerminalLaunchRequest, isWSL bool, dockSlot string) {
	if m.quitting {
		return
	}
	if req.ForceExternal {
		if err := m.launchExternalTerminal(req); err != nil {
			m.toast(i18n.T("t_agents_toast_wt_launch_failed"), i18n.FormatError(err), "error")
		}
		return
	}
	sess, err := m.openEmbeddedTerminal(req)
	if err != nil {
		m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.FormatError(err), "error")
		return
	}
	m.finishWorkspaceTerminalLaunch(sess, isWSL, dockSlot)
}

func (m *Module) executePendingWorkspaceAgentLaunch(sanitize, trustRepo bool) {
	st := m.ensureRepoSentinelState()
	if !st.LaunchConfirmOpen {
		return
	}
	rep := st.LaunchConfirmReport
	req := st.PendingLaunchReq
	isWSL := st.PendingLaunchIsWSL
	dockSlot := st.PendingLaunchSlot
	originWorkspaceKey := st.PendingWorkspaceKey
	originWorkspaceEpoch := st.PendingWorkspaceEpoch
	st.LaunchConfirmOpen = false
	m.bumpOverlayVisibility()
	if m.quitting {
		return
	}
	if originWorkspaceKey != "" && (m.codeWS.WorkspaceEpoch != originWorkspaceEpoch || m.activeWorkspaceScopeKey() != originWorkspaceKey) {
		return
	}
	if trustRepo {
		m.trustRepoSecurity(rep)
	}
	if sanitize {
		req.SanitizeEnv = true
	}
	m.launchWorkspaceTerminalNow(req, isWSL, dockSlot)
}

func (m *Module) renderRepoSecurityBanner(p uikit.Palette, rootDir string) {
	rep, ok := m.ensureRepoSecurityScanned(rootDir)
	if !ok || !rep.HasRisks() {
		return
	}
	// Hide banner when all high-risk items are trusted and no unignored AI artifacts remain.
	trusted := m.isRepoSecurityTrusted(rep)
	if trusted && len(rep.MissingGitignores) == 0 && len(rep.InvisibleFiles) == 0 {
		return
	}
	key := secguard.CanonicalRepoKey(rep.RootDir)
	if m.repoSec.Dismissed[key] == rep.ConfigHash && len(rep.MissingGitignores) == 0 && len(rep.InvisibleFiles) == 0 {
		return
	}

	bg := p.WarningSoft
	fg := p.Warning
	border := p.Warning
	if rep.HasHighRisks() && !trusted {
		bg = p.DangerSoft
		fg = p.Danger
		border = p.Danger
	}

	ui.Row().Key("cws-repo-sec-banner").Style(s.Width(s.Fill), s.Padding(6, 12), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.Background(bg), s.BorderColor(border), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {

		ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(fg), s.NoShrink(true))

		ui.Text(i18n.Tf("t_repo_sec_banner_summary", i18n.Args{
			"total": len(rep.Items),
			"high":  rep.HighCount,
		})).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.Grow(1), s.SingleLine(true))

		uikit.RenderPillButton(p, "cws-reposec-inspect", uikit.IconShield, i18n.T("t_repo_sec_btn_inspect"), false, func() {
			st := m.ensureRepoSentinelState()
			st.InspectReport = rep
			st.InspectOpen = true
			m.bumpOverlayVisibility()
		})

		if len(rep.InvisibleFiles) > 0 {
			uikit.RenderPillButton(p, "cws-reposec-strip", uikit.IconSparkle, i18n.T("t_sec_btn_strip_invisible"), false, func() {
				m.stripInvisibleFilesInRepo(rep)
			})

		}
		if len(rep.MissingGitignores) > 0 {
			uikit.RenderPillButton(p, "cws-reposec-gitignore", uikit.IconCheck, i18n.T("t_repo_sec_btn_fix_gitignore"), false, func() {
				m.fixRepoMissingGitignores(rep)
			})

		}
		if rep.HasHighRisks() && !trusted {
			uikit.RenderPillButton(p, "cws-reposec-trust", uikit.IconCheck, i18n.T("t_repo_sec_btn_trust"), false, func() {
				m.trustRepoSecurity(rep)
			})

		}
		uikit.RenderIconButton(p, "cws-reposec-dismiss", uikit.IconClose, i18n.T("t_common_close"), false, func() {
			m.ensureRepoSentinelState().Dismissed[key] = rep.ConfigHash
			m.sidebarRev.Bump()
			m.dockRev.Bump()
		})

	})
}

func (m *Module) renderRepoSecurityInspectModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.repoSec.InspectOpen
	}, func() {
		ui.Overlay(func() {
			st := m.ensureRepoSentinelState()

			back := ui.Box().Key("cws-reposec-inspect-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(48), uikit.BackdropMotion)
			back.OnClick(uikit.Action(func() {
				st.InspectOpen = false
				m.bumpOverlayVisibility()
			}))
			ui.Column().Key("cws-reposec-inspect-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(49), uikit.ModalMotion).PassThrough(true).Children(func() {

				panel := ui.Column().Key("cws-reposec-inspect-panel").Selectable().Style(s.Width(m.coreModalWidth(620, 48)), s.MaxHeight(520), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_repo_sec_modal_title"))
				uikit.StyleFloatingPanel(panel, p, 12, false)
				panel.Children(func() {

					ui.Row().Unselectable().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {

						ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Danger), s.NoShrink(true))

						ui.Text(i18n.T("t_repo_sec_modal_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
						uikit.RenderIconButton(p, "cws-reposec-inspect-x", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							st.InspectOpen = false
							m.bumpOverlayVisibility()
						})

					})

					ui.Text(func() string {
						m.modalRev.Track()
						return st.InspectReport.RootDir
					}).Style(s.Padding(8, 16, 0, 16), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)

					// ScrollView mounted outside DynamicOn so background rescans never reset scrollY.
					ui.ScrollView().Key("cws-reposec-inspect-scr").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
						ui.Column().Style(s.Padding(10, 16), s.Gap(8)).Children(func() {
							type repoSecInspectItemsKey struct {
								rootDir    string
								configHash string
								itemCount  int
								highCount  int
								locale     string
							}
							ui.DynamicOn(func() repoSecInspectItemsKey {
								m.modalRev.Track()
								rep := st.InspectReport
								return repoSecInspectItemsKey{
									rootDir:    rep.RootDir,
									configHash: rep.ConfigHash,
									itemCount:  len(rep.Items),
									highCount:  rep.HighCount,
									locale:     i18n.Active(),
								}
							}, func(_ repoSecInspectItemsKey) {
								rep := st.InspectReport
								for idx, item := range rep.Items {
									it := item
									bg := p.WarningSoft
									fg := p.Warning
									if it.Severity == secguard.SeverityHigh {
										bg = p.DangerSoft
										fg = p.Danger
									}

									ui.Column().Key(fmt.Sprintf("cws-rsec-it-%d", idx)).Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Gap(4), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
											uikit.RenderTinyTag(p, bg, fg, strings.ToUpper(string(it.Severity)))

											ui.Text(it.RelPath).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
											if it.AbsPath != "" {
												uikit.RenderPillButton(p, fmt.Sprintf("cws-rsec-open-%d", idx), uikit.IconFile, i18n.T("t_repo_sec_btn_open_file"), false, func() {
													st.InspectOpen = false
													m.bumpOverlayVisibility()
													m.JumpToLocation(it.AbsPath, it.Line, 1)
												})

											}
										})

										ui.Text(it.Detail).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
									})
								}
							})
						})
					})

					type repoSecInspectFooterKey struct {
						rootDir    string
						configHash string
						invCount   int
						giCount    int
						canTrust   bool
						locale     string
					}
					ui.DynamicOn(func() repoSecInspectFooterKey {
						m.modalRev.Track()
						rep := st.InspectReport
						return repoSecInspectFooterKey{
							rootDir:    rep.RootDir,
							configHash: rep.ConfigHash,
							invCount:   len(rep.InvisibleFiles),
							giCount:    len(rep.MissingGitignores),
							canTrust:   rep.HasHighRisks() && !m.isRepoSecurityTrusted(rep),
							locale:     i18n.Active(),
						}
					}, func(fk repoSecInspectFooterKey) {
						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0)).Children(func() {
							if fk.invCount > 0 {
								uikit.RenderPillButton(p, "cws-reposec-m-strip", uikit.IconSparkle, i18n.T("t_sec_btn_strip_invisible"), false, func() {
									m.stripInvisibleFilesInRepo(st.InspectReport)
								})

							}
							if fk.giCount > 0 {
								uikit.RenderPillButton(p, "cws-reposec-m-gi", uikit.IconCheck, i18n.T("t_repo_sec_btn_fix_gitignore"), false, func() {
									m.fixRepoMissingGitignores(st.InspectReport)
								})

							}
							ui.Spacer()
							if fk.canTrust {
								uikit.RenderPrimaryAction(p, "cws-reposec-m-trust", uikit.IconCheck, i18n.T("t_repo_sec_btn_trust"), func() {
									m.trustRepoSecurity(st.InspectReport)
									st.InspectOpen = false
									m.bumpOverlayVisibility()
								})

							}
							uikit.RenderPillButton(p, "cws-reposec-m-close", nil, i18n.T("t_common_close"), false, func() {
								st.InspectOpen = false
								m.bumpOverlayVisibility()
							})

						})
					})
				})
			})
		})
	})
}

func (m *Module) renderRepoLaunchConfirmModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.repoSec.LaunchConfirmOpen
	}, func() {
		ui.Overlay(func() {
			st := m.ensureRepoSentinelState()

			back := ui.Box().Key("cws-reposec-launch-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(49), uikit.BackdropMotion)
			back.OnClick(uikit.Action(func() {
				st.LaunchConfirmOpen = false
				m.bumpOverlayVisibility()
			}))
			ui.Column().Key("cws-reposec-launch-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(50), uikit.ModalMotion).PassThrough(true).Children(func() {

				panel := ui.Column().Key("cws-reposec-launch-panel").Selectable().Style(s.Width(m.coreModalWidth(560, 48)), s.MaxHeight(460), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_repo_sec_launch_title"))
				uikit.StyleFloatingPanel(panel, p, 12, false)
				panel.Children(func() {

					ui.Row().Unselectable().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {

						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Danger), s.NoShrink(true))

						ui.Text(i18n.T("t_repo_sec_launch_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
						uikit.RenderIconButton(p, "cws-reposec-launch-x", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							st.LaunchConfirmOpen = false
							m.bumpOverlayVisibility()
						})

					})
					ui.Column().Style(s.Padding(12, 16), s.Gap(8), s.Grow(1), s.MinHeight(0)).Children(func() {

						ui.Text(func() string {
							m.modalRev.Track()
							rep := st.LaunchConfirmReport
							return i18n.Tf("t_repo_sec_launch_desc", i18n.Args{
								"dir":   rep.RootDir,
								"count": rep.HighCount,
							})
						}).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
						ui.ScrollView().Key("cws-reposec-launch-scr").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.Column().Style(s.Gap(6)).Children(func() {
								type repoLaunchItemsKey struct {
									rootDir    string
									configHash string
									itemCount  int
									highCount  int
								}
								ui.DynamicOn(func() repoLaunchItemsKey {
									m.modalRev.Track()
									rep := st.LaunchConfirmReport
									return repoLaunchItemsKey{
										rootDir:    rep.RootDir,
										configHash: rep.ConfigHash,
										itemCount:  len(rep.Items),
										highCount:  rep.HighCount,
									}
								}, func(_ repoLaunchItemsKey) {
									for idx, item := range st.LaunchConfirmReport.Items {
										if item.Severity != secguard.SeverityHigh {
											continue
										}

										ui.Row().Key(fmt.Sprintf("cws-lguard-it-%d", idx)).Style(s.Width(s.Fill), s.Padding(6, 9), s.Radius(6), s.Gap(6), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger), s.Align(s.Center)).Children(func() {

											ui.Text(item.RelPath).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Danger), s.NoShrink(true)).Direction(ui.LeftToRight)

											ui.Text(item.Detail).Style(s.FontSize(p.FS(11)), s.TextColor(p.Text), s.Grow(1))
										})
									}
								})
							})
						})
					})

					ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0)).Children(func() {
						uikit.RenderPrimaryAction(p, "cws-reposec-launch-sanitized", uikit.IconShield, i18n.T("t_repo_sec_btn_launch_sanitized"), func() {
							m.executePendingWorkspaceAgentLaunch(true, false)
						})

						uikit.RenderPillButton(p, "cws-reposec-launch-trust", uikit.IconCheck, i18n.T("t_repo_sec_btn_trust_and_launch"), false, func() {
							m.executePendingWorkspaceAgentLaunch(false, true)
						})

						ui.Spacer()
						uikit.RenderPillButton(p, "cws-reposec-launch-cancel", nil, i18n.T("t_common_cancel"), false, func() {
							st.LaunchConfirmOpen = false
							m.bumpOverlayVisibility()
						})

					})
				})
			})
		})
	})
}
