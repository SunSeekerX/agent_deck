package ui

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	lsp "agent_deck/internal/drivers/lsp"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// lspExtensionsModalState hosts the on-demand LSP Language Server Extensions Manager.
type lspExtensionsModalState struct {
	Open          bool
	Statuses      []lsp.ServerStatus
	InstallingID  string
	InstallGen    uint64
	Canceling     bool
	InstallStage  string
	InstallPct    int
	InstallMsg    string
	installCancel context.CancelFunc
	AddCustomOpen bool
	CustomID      string
	CustomName    string
	CustomCmd     string
	CustomArgs    string
	CustomExts    string
	ErrMsg        string
}

func hashLSPServerStatuses(list []lsp.ServerStatus) uint64 {
	h := fnv.New64a()
	write := func(s string) {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	for _, st := range list {
		write(st.Spec.ID)
		write(st.Spec.DisplayName)
		write(st.Source)
		write(st.ResolvedPath)
		write(st.LastError)
		write(st.PrerequisiteHint)
		if st.Running {
			write("1")
		} else {
			write("0")
		}
		if st.PrerequisiteOK {
			write("1")
		} else {
			write("0")
		}
		for _, r := range st.RunningRoots {
			write(r)
		}
	}
	return h.Sum64()
}

// splitShellArgs splits custom server arguments respecting single/double quotes while preserving
// Windows backslash paths (e.g. `--config "C:\my dir\cfg.json"` keeps backslashes intact, #36).
func splitShellArgs(raw string) []string {
	runes := []rune(raw)
	var args []string
	var cur strings.Builder
	var quote rune
	inTok := false
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		// Only treat backslash as escape when directly escaping a double quote (\" or \\") outside single quotes.
		if r == '\\' && quote != '\'' && i+1 < len(runes) {
			next := runes[i+1]
			if next == '"' {
				cur.WriteRune('"')
				inTok = true
				i++
				continue
			}
			if next == '\\' && i+2 < len(runes) && runes[i+2] == '"' {
				cur.WriteRune('\\')
				inTok = true
				i++
				continue
			}
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
			inTok = true
			continue
		}
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			if inTok {
				args = append(args, cur.String())
				cur.Reset()
				inTok = false
			}
			continue
		}
		cur.WriteRune(r)
		inTok = true
	}
	if inTok {
		args = append(args, cur.String())
	}
	return args
}

// OpenLSPExtensionsModal opens the on-demand LSP Extensions Manager modal.
func (m *Module) OpenLSPExtensionsModal() {
	pw := m.ensureCWSPower()
	em := &pw.LSPExtModal
	em.Open = true
	em.ErrMsg = ""
	em.Statuses = m.ensureLSPManager().SnapshotStatuses()
	m.bumpOverlayVisibility()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.lsp.extensions.open", "workspace", nil)
}

func (m *Module) stopLSPServerAsync(serverID string, onDone func()) {
	mgr := m.ensureLSPManager()
	if !m.shouldRunWorkspaceIOAsync() {
		mgr.StopServer(serverID)
		m.refreshAllTabsActiveLSPBadges()
		if onDone != nil {
			onDone()
		}
		return
	}
	go func() {
		mgr.StopServer(serverID)
		m.updateUI(func() {
			if m.quitting {
				return
			}
			m.refreshAllTabsActiveLSPBadges()
			if m.cwsPower != nil && m.cwsPower.LSPExtModal.Open {
				m.cwsPower.LSPExtModal.Statuses = mgr.SnapshotStatuses()
				m.modalRev.Bump()
			}
			if onDone != nil {
				onDone()
			}
			m.editorRev.Bump()
		})
	}()
}

func (m *Module) uninstallLSPServerAsync(serverID string) {
	mgr := m.ensureLSPManager()
	if !m.shouldRunWorkspaceIOAsync() {
		_ = mgr.UninstallServer(serverID)
		m.refreshAllTabsActiveLSPBadges()
		if m.cwsPower != nil {
			m.cwsPower.LSPExtModal.Statuses = mgr.SnapshotStatuses()
		}
		m.modalRev.Bump()
		m.editorRev.Bump()
		return
	}
	go func() {
		err := mgr.UninstallServer(serverID)
		m.updateUI(func() {
			if m.quitting {
				return
			}
			m.refreshAllTabsActiveLSPBadges()
			if m.cwsPower != nil {
				m.cwsPower.LSPExtModal.Statuses = mgr.SnapshotStatuses()
				if err != nil {
					m.cwsPower.LSPExtModal.ErrMsg = err.Error()
				}
			}
			m.modalRev.Bump()
			m.editorRev.Bump()
		})
	}()
}

// applyGlobalLSPDisabled applies the LSP disabled/enabled transition across the manager,
// active tabs (clearing LSP diagnostics and inlay hints when disabled), and status modal.
func (m *Module) applyGlobalLSPDisabled(disable bool) {
	m.codeWS.Data.DisableLSP = disable
	mgr := m.ensureLSPManager()
	mgr.SetDisabled(disable)
	if disable {
		// Clear cached LSP badges, inlay hints, and re-enable static fallback diagnostics immediately.
		for _, tab := range m.codeWS.Tabs {
			if tab != nil {
				m.clearTabLSPState(tab)
			}
		}
		if !m.shouldRunWorkspaceIOAsync() {
			mgr.ShutdownAll()
		} else {
			go func() {
				mgr.ShutdownAll()
				m.updateUI(func() {
					if m.quitting {
						return
					}
					if m.cwsPower != nil && m.cwsPower.LSPExtModal.Open {
						m.cwsPower.LSPExtModal.Statuses = mgr.SnapshotStatuses()
						m.modalRev.Bump()
					}
					m.editorRev.Bump()
				})
			}()
		}
	} else {
		if tab := m.focusedCodeTab(); tab != nil {
			m.syncTabLSPOpen(tab)
		}
	}
	if m.cwsPower != nil && m.cwsPower.LSPExtModal.Open {
		m.cwsPower.LSPExtModal.Statuses = mgr.SnapshotStatuses()
		m.modalRev.Bump()
	}
}

func (m *Module) ToggleGlobalLSPEnabled() {
	dis := !m.codeWS.Data.DisableLSP
	m.applyGlobalLSPDisabled(dis)
	m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.DisableLSP = dis })
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
}

func (m *Module) StartInstallLSPServer(serverID string) {
	pw := m.ensureCWSPower()
	em := &pw.LSPExtModal
	if em.InstallingID != "" {
		return
	}
	mgr := m.ensureLSPManager()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	em.InstallGen++
	gen := em.InstallGen
	em.InstallingID = serverID
	em.Canceling = false
	em.InstallStage = "prepare"
	em.InstallPct = 5
	em.InstallMsg = i18n.T("t_codews_lsp_installing")
	em.ErrMsg = ""
	em.installCancel = cancel
	m.modalRev.Bump()

	go func() {
		resolved, err := mgr.InstallServer(ctx, serverID, func(prog lsp.InstallProgress) {
			m.updateUI(func() {
				if m.quitting || em.InstallGen != gen || em.InstallingID != serverID {
					return
				}
				em.InstallStage = prog.Stage
				em.InstallPct = prog.Percent
				em.InstallMsg = prog.Message
				m.modalRev.Bump()
			})
		})
		// 必须在调用 cancel() 之前采样 ctx.Err()，否则所有正常安装失败都会因 cancel() 变成 context.Canceled（#37）！
		ctxCanceledBeforeCleanup := errors.Is(ctx.Err(), context.Canceled)
		cancel()
		m.updateUI(func() {
			if m.quitting || em.InstallGen != gen {
				return
			}
			wasCanceled := em.Canceling || ctxCanceledBeforeCleanup || errors.Is(err, context.Canceled)
			em.InstallingID = ""
			em.Canceling = false
			em.installCancel = nil
			em.Statuses = mgr.SnapshotStatuses()
			if err != nil {
				if !wasCanceled {
					em.ErrMsg = err.Error()
					m.toast(i18n.T("t_codews_lsp_ext_title"), err.Error(), "error")
				}
			} else {
				m.toast(i18n.T("t_codews_lsp_ext_title"), i18n.Tf("t_codews_lsp_install_done", i18n.Args{"id": serverID}), "success")
				_ = resolved
				if tab := m.focusedCodeTab(); tab != nil {
					m.syncTabLSPOpen(tab)
				}
			}
			m.editorRev.Bump()
			m.modalRev.Bump()
		})
	}()
}

// CancelInstallLSPServer signals cancellation while keeping InstallingID locked until the goroutine exits cleanly.
func (m *Module) CancelInstallLSPServer() {
	if m.cwsPower == nil {
		return
	}
	em := &m.cwsPower.LSPExtModal
	if em.InstallingID == "" || em.Canceling {
		return
	}
	em.Canceling = true
	em.InstallMsg = i18n.T("t_common_cancel")
	if em.installCancel != nil {
		em.installCancel()
		em.installCancel = nil
	}
	m.modalRev.Bump()
}

func (m *Module) AddCustomLSPServerConfig(id, name, cmd, argsRaw, extsRaw string) error {
	id = strings.TrimSpace(id)
	cmd = strings.TrimSpace(cmd)
	if !lsp.ValidateServerID(id) {
		return fmt.Errorf("%s", i18n.T("t_codews_lsp_custom_id_err"))
	}
	if cmd == "" {
		return fmt.Errorf("%s", i18n.T("t_codews_lsp_custom_cmd_err"))
	}
	var exts []string
	for _, raw := range strings.FieldsFunc(extsRaw, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t == "" {
			continue
		}
		if !strings.HasPrefix(t, ".") {
			t = "." + t
		}
		exts = append(exts, t)
	}
	if len(exts) == 0 {
		return fmt.Errorf("%s", i18n.T("t_codews_lsp_custom_ext_err"))
	}
	var args []string
	if strings.TrimSpace(argsRaw) != "" {
		args = splitShellArgs(argsRaw)
	}
	cfg := codews.CustomLSPServerConfig{
		ID:         id,
		Name:       firstNonEmpty(strings.TrimSpace(name), id),
		Command:    cmd,
		Args:       args,
		Extensions: exts,
		Enabled:    true,
	}
	replaced := false
	for i := range m.codeWS.Data.CustomLSPServers {
		if strings.EqualFold(m.codeWS.Data.CustomLSPServers[i].ID, id) {
			m.codeWS.Data.CustomLSPServers[i] = cfg
			replaced = true
			break
		}
	}
	if !replaced {
		m.codeWS.Data.CustomLSPServers = append(m.codeWS.Data.CustomLSPServers, cfg)
	}
	mgr := m.ensureLSPManager()
	mgr.SetCustomSpecs(toLSPCustomSpecs(m.codeWS.Data.CustomLSPServers))
	// 替换已有自定义 LSP 配置时必须停掉旧进程，避免继续命中旧命令/旧参数进程。
	if replaced {
		m.stopLSPServerAsync(id, nil)
	}
	m.saveCodeWorkspaceAsync()
	if m.cwsPower != nil {
		m.cwsPower.LSPExtModal.Statuses = mgr.SnapshotStatuses()
		m.cwsPower.LSPExtModal.AddCustomOpen = false
		m.cwsPower.LSPExtModal.CustomID = ""
		m.cwsPower.LSPExtModal.CustomName = ""
		m.cwsPower.LSPExtModal.CustomCmd = ""
		m.cwsPower.LSPExtModal.CustomArgs = ""
		m.cwsPower.LSPExtModal.CustomExts = ""
		m.cwsPower.LSPExtModal.ErrMsg = ""
	}
	m.modalRev.Bump()
	m.editorRev.Bump()
	return nil
}

func (m *Module) RemoveCustomLSPServerConfig(id string) {
	kept := m.codeWS.Data.CustomLSPServers[:0]
	for _, it := range m.codeWS.Data.CustomLSPServers {
		if !strings.EqualFold(it.ID, id) {
			kept = append(kept, it)
		}
	}
	m.codeWS.Data.CustomLSPServers = kept
	mgr := m.ensureLSPManager()
	mgr.SetCustomSpecs(toLSPCustomSpecs(kept))
	m.stopLSPServerAsync(id, nil)
	m.saveCodeWorkspaceAsync()
	if m.cwsPower != nil {
		m.cwsPower.LSPExtModal.Statuses = mgr.SnapshotStatuses()
	}
	m.modalRev.Bump()
	m.editorRev.Bump()
}

func (m *Module) renderLSPExtensionsModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.cwsPower != nil && m.cwsPower.LSPExtModal.Open
	}, func() {
		ui.Overlay(func() {
			em := &m.cwsPower.LSPExtModal
			c := ui.Current()
			mask := uikit.NewDialogMaskLock("cws-lspe", uikit.DialogMaskLockOptions{
				OnClose: uikit.Action(func() {
					em.Open = false
					m.bumpOverlayVisibility()
				}),
			})
			back := ui.Box().Key("cws-lspe-back").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
				style.Background(p.Backdrop), style.ZIndex(45), uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 45)

			winSz := c.Size().Peek()
			modalW := float32(780)
			modalH := float32(600)
			if winSz.Width > 0 {
				modalW = min(max(float32(560), winSz.Width*0.72), float32(940))
			}
			if winSz.Height > 0 {
				safeTop := uikit.OverlaySafeTop(c)
				modalH = min(max(float32(400), (winSz.Height-safeTop-uikit.DialogMaskHintReserve-24)*0.80), float32(740))
			}

			ui.Box().Key("cws-lspe-wrap").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve),
				style.Padding(10, 14), style.Align(style.Center), style.Justify(style.Center),
				style.ZIndex(46), uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				panel := ui.Column().Key("cws-lspe-panel").Selectable().Style(
					style.Width(modalW), style.MaxWidth(style.Percent(100)),
					style.Height(modalH), style.MaxHeight(style.Percent(100)),
					style.Overflow(style.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_lsp_ext_title"))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 12, false)

				panel.Children(func() {
					ui.DynamicOn(func() struct {
						lspOff     bool
						inlayOff   bool
						instID     string
						canceling  bool
						instPct    int
						addOpen    bool
						count      int
						statusHash uint64
						errMsg     string
						locale     string
					} {
						m.modalRev.Track()
						return struct {
							lspOff     bool
							inlayOff   bool
							instID     string
							canceling  bool
							instPct    int
							addOpen    bool
							count      int
							statusHash uint64
							errMsg     string
							locale     string
						}{
							lspOff:     m.codeWS.Data.DisableLSP,
							inlayOff:   m.codeWS.Data.DisableInlayHints,
							instID:     em.InstallingID,
							canceling:  em.Canceling,
							instPct:    em.InstallPct,
							addOpen:    em.AddCustomOpen,
							count:      len(em.Statuses),
							statusHash: hashLSPServerStatuses(em.Statuses),
							errMsg:     em.ErrMsg,
							locale:     i18n.Active(),
						}
					}, func(ek struct {
						lspOff     bool
						inlayOff   bool
						instID     string
						canceling  bool
						instPct    int
						addOpen    bool
						count      int
						statusHash uint64
						errMsg     string
						locale     string
					}) {
						// Header
						ui.Row().Unselectable().Style(
							style.MinHeight(46), style.NoShrink(true), style.Padding(6, 14), style.Gap(8),
							style.Align(style.Center), style.Background(p.Card),
							style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0),
						).Children(func() {
							ui.Icon(uikit.IconCode).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))
							ui.Text(i18n.T("t_codews_lsp_ext_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.NoShrink(true))
							ui.Spacer()
							uikit.RenderToggleChip(p, "cws-lspe-en", i18n.T("t_codews_lsp_enable_toggle"), !ek.lspOff, func() {
								m.ToggleGlobalLSPEnabled()
							})
							uikit.RenderToggleChip(p, "cws-lspe-inlay", i18n.T("t_codews_lsp_inlay_hints"), !ek.inlayOff, func() {
								m.ToggleInlayHints()
								m.modalRev.Bump()
							})
							uikit.RenderPillButton(p, "cws-lspe-add", uikit.IconPlus, i18n.T("t_codews_lsp_add_custom"), ek.addOpen, func() {
								em.AddCustomOpen = !em.AddCustomOpen
								em.ErrMsg = ""
								m.modalRev.Bump()
							})
							uikit.RenderPillButton(p, "cws-lspe-refresh", uikit.IconRefresh, i18n.T("t_common_refresh"), false, func() {
								em.Statuses = m.ensureLSPManager().SnapshotStatuses()
								m.modalRev.Bump()
							})
							uikit.RenderIconButton(p, "cws-lspe-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								em.Open = false
								m.bumpOverlayVisibility()
							})
						})

						// Subtle zero-bloat hint strip
						ui.Row().Unselectable().Style(
							style.Padding(6, 14), style.Gap(8), style.Align(style.Center), style.NoShrink(true),
							style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0),
						).Children(func() {
							ui.Text(i18n.T("t_codews_lsp_ondemand_hint")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted), style.Grow(1))
						})

						if ek.errMsg != "" {
							ui.Row().Style(style.Padding(6, 14), style.Background(p.DangerSoft), style.NoShrink(true)).Children(func() {
								ui.Text(ek.errMsg).Style(style.FontSize(p.FS(11)), style.TextColor(p.Danger), style.Grow(1))
							})
						}

						ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
							ui.Column().Style(style.Padding(10, 14), style.Gap(8)).Children(func() {
								// Optional Add Custom Server inline form
								if ek.addOpen {
									ui.Column().Key("cws-lspe-custom-form").Style(
										style.Padding(12), style.Radius(8), style.Gap(8),
										style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.AccentBorder),
									).Children(func() {
										ui.Text(i18n.T("t_codews_lsp_add_custom")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
										ui.Row().Style(style.Gap(8)).Children(func() {
											ui.Column().Style(style.Grow(1), style.Gap(3)).Children(func() {
												uikit.RenderFieldLabel(p, "ID", "")
												uikit.RenderStyledInput(p, "cws-lspc-id", &em.CustomID, "zls", "ID", false)
											})
											ui.Column().Style(style.Grow(1), style.Gap(3)).Children(func() {
												uikit.RenderFieldLabel(p, i18n.T("t_common_name"), "")
												uikit.RenderStyledInput(p, "cws-lspc-name", &em.CustomName, "Zig (zls)", i18n.T("t_common_name"), false)
											})
										})
										ui.Row().Style(style.Gap(8)).Children(func() {
											ui.Column().Style(style.Grow(2), style.Gap(3)).Children(func() {
												uikit.RenderFieldLabel(p, i18n.T("t_codews_lsp_custom_cmd"), "")
												uikit.RenderStyledInput(p, "cws-lspc-cmd", &em.CustomCmd, "zls", i18n.T("t_codews_lsp_custom_cmd"), false)
											})
											ui.Column().Style(style.Grow(1), style.Gap(3)).Children(func() {
												uikit.RenderFieldLabel(p, i18n.T("t_codews_lsp_custom_args"), "")
												uikit.RenderStyledInput(p, "cws-lspc-args", &em.CustomArgs, "--stdio", i18n.T("t_codews_lsp_custom_args"), false)
											})
											ui.Column().Style(style.Grow(1), style.Gap(3)).Children(func() {
												uikit.RenderFieldLabel(p, i18n.T("t_codews_lsp_custom_exts"), "")
												uikit.RenderStyledInput(p, "cws-lspc-exts", &em.CustomExts, ".zig", i18n.T("t_codews_lsp_custom_exts"), false)
											})
										})
										ui.Row().Unselectable().Style(style.Gap(8), style.Justify(style.End)).Children(func() {
											uikit.RenderPillButton(p, "cws-lspc-cancel", nil, i18n.T("t_common_cancel"), false, func() {
												em.AddCustomOpen = false
												m.modalRev.Bump()
											})
											uikit.RenderPrimaryAction(p, "cws-lspc-save", uikit.IconCheck, i18n.T("t_common_save"), func() {
												if err := m.AddCustomLSPServerConfig(em.CustomID, em.CustomName, em.CustomCmd, em.CustomArgs, em.CustomExts); err != nil {
													em.ErrMsg = err.Error()
													m.modalRev.Bump()
												}
											})
										})
									})
								}

								// Server cards
								for _, st := range em.Statuses {
									stCopy := st
									isInstalling := ek.instID == stCopy.Spec.ID
									card := ui.Column().Key("cws-lspe-card-"+stCopy.Spec.ID).Style(
										style.Width(style.Fill), style.Padding(10, 12), style.Radius(8), style.Gap(6),
										style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Divider),
									)
									card.Children(func() {
										ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
											ui.Text(stCopy.Spec.DisplayName).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.NoShrink(true))
											if stCopy.Running {
												uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_codews_lsp_status_running"))
											} else if stCopy.Source == lsp.SourceInstalled {
												uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_codews_lsp_status_installed"))
											} else if stCopy.Source == lsp.SourceSystemPath || stCopy.Source == lsp.SourceCustom {
												uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, i18n.T("t_codews_lsp_status_system"))
											} else {
												uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_codews_lsp_status_missing"))
											}
											ui.Text(strings.Join(stCopy.Spec.Extensions, " ")).Style(
												style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted),
												style.Grow(1), style.MinWidth(0), style.SingleLine(true),
											).Direction(ui.LeftToRight)

											// Action buttons (all with explicit text labels)
											if isInstalling {
												btn := uikit.RenderPillButton(p, "cws-lspe-cancel-"+stCopy.Spec.ID, uikit.IconClose, i18n.T("t_common_cancel"), false, func() {
													m.CancelInstallLSPServer()
												})
												if ek.canceling {
													btn.Disabled(true)
												}
											} else {
												if stCopy.Running {
													uikit.RenderPillButton(p, "cws-lspe-stop-"+stCopy.Spec.ID, uikit.IconStop, i18n.T("t_codews_lsp_btn_stop"), false, func() {
														m.stopLSPServerAsync(stCopy.Spec.ID, nil)
													})
												}
												if stCopy.Spec.IsCustom {
													uikit.RenderPillButton(p, "cws-lspe-rm-"+stCopy.Spec.ID, uikit.IconTrash, i18n.T("t_common_delete"), false, func() {
														m.RemoveCustomLSPServerConfig(stCopy.Spec.ID)
													})
												} else if stCopy.Source == lsp.SourceInstalled {
													uikit.RenderPillButton(p, "cws-lspe-uninst-"+stCopy.Spec.ID, uikit.IconTrash, i18n.T("t_codews_lsp_btn_uninstall"), false, func() {
														m.uninstallLSPServerAsync(stCopy.Spec.ID)
													})
												} else if stCopy.Source == lsp.SourceMissing {
													btn := uikit.RenderPrimaryAction(p, "cws-lspe-inst-"+stCopy.Spec.ID, uikit.IconDownload, i18n.T("t_codews_lsp_btn_install"), func() {
														m.StartInstallLSPServer(stCopy.Spec.ID)
													})
													if !stCopy.PrerequisiteOK || ek.instID != "" {
														btn.Disabled(true)
													}
												}
											}
										})

										if stCopy.ResolvedPath != "" {
											ui.Text(stCopy.ResolvedPath).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
										} else if !stCopy.PrerequisiteOK && stCopy.PrerequisiteHint != "" {
											ui.Text(i18n.Tf("t_codews_lsp_prereq_missing", i18n.Args{"tool": stCopy.PrerequisiteHint})).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Warning))
										}
										if stCopy.LastError != "" {
											ui.Text(stCopy.LastError).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Danger))
										}
										if isInstalling {
											ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
												ui.Text(fmt.Sprintf("%s (%d%%)", em.InstallMsg, ek.instPct)).Style(style.FontSize(p.FS(11)), style.TextColor(p.Accent), style.Grow(1), style.SingleLine(true))
											})
										}
									})
								}
							})
						})
					})
				})
			})
		})
	})
}
