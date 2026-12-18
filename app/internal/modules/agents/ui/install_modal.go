package ui

import (
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type agentInstallModalState struct {
	Open             bool
	Spec             registry.AgentSpec
	SelectedEnvID    string
	SelectedMethodID string
}

func (m *Module) localInstallEnvironments() []envscan.Environment {
	envs := m.environments()
	out := make([]envscan.Environment, 0, len(envs))
	for _, env := range envs {
		if env.Kind == envscan.KindSSH {
			continue
		}
		out = append(out, env)
	}
	if len(out) == 0 {
		out = append(out, envscan.Environment{
			ID:        "windows",
			Kind:      envscan.KindWindows,
			Label:     "Windows",
			IsPrimary: true,
			Available: true,
		})
	}
	return out
}

func platformForInstallEnv(env envscan.Environment) string {
	if env.Kind == envscan.KindWindows || env.Kind == "" {
		return "windows"
	}
	return "unix"
}

func installMethodsForPlatform(spec registry.AgentSpec, platform string) []registry.InstallMethod {
	if spec.Install == nil || len(spec.Install.Methods) == 0 {
		return nil
	}
	plat := strings.ToLower(strings.TrimSpace(platform))
	if plat == "" {
		plat = "windows"
	}
	var out []registry.InstallMethod
	for _, im := range spec.Install.Methods {
		mp := strings.ToLower(strings.TrimSpace(im.Platform))
		if mp != "" && mp != "all" && mp != plat {
			continue
		}
		out = append(out, im)
	}
	if len(out) == 0 {
		out = append(out, spec.Install.Methods...)
	}
	return out
}

// OpenAgentInstallModal 打开指定 Agent 的官方安装 / 重装引导弹窗。
func (m *Module) OpenAgentInstallModal(spec registry.AgentSpec, preferredEnvID string) {
	envs := m.localInstallEnvironments()
	chosenEnv := envs[0]
	if strings.TrimSpace(preferredEnvID) != "" {
		for _, env := range envs {
			if env.ID == preferredEnvID {
				chosenEnv = env
				break
			}
		}
	} else {
		for _, env := range envs {
			if env.IsPrimary {
				chosenEnv = env
				break
			}
		}
	}

	plat := platformForInstallEnv(chosenEnv)
	methods := installMethodsForPlatform(spec, plat)
	selMethodID := ""
	if rec, ok := registry.RecommendedInstallMethod(spec, plat); ok {
		selMethodID = rec.ID
	} else if len(methods) > 0 {
		selMethodID = methods[0].ID
	}

	m.installModal = agentInstallModalState{
		Open:             true,
		Spec:             spec,
		SelectedEnvID:    chosenEnv.ID,
		SelectedMethodID: selMethodID,
	}
	m.bumpUninstall()
}

func (m *Module) closeInstallModal() {
	m.installModal.Open = false
	m.bumpUninstall()
}

func (m *Module) selectedInstallEnvAndMethod() (envscan.Environment, []envscan.Environment, []registry.InstallMethod, *registry.InstallMethod) {
	envs := m.localInstallEnvironments()
	env := envs[0]
	for _, e := range envs {
		if e.ID == m.installModal.SelectedEnvID {
			env = e
			break
		}
	}
	plat := platformForInstallEnv(env)
	methods := installMethodsForPlatform(m.installModal.Spec, plat)
	var sel *registry.InstallMethod
	for i := range methods {
		if methods[i].ID == m.installModal.SelectedMethodID {
			cp := methods[i]
			sel = &cp
			break
		}
	}
	if sel == nil && len(methods) > 0 {
		cp := methods[0]
		sel = &cp
	}
	return env, envs, methods, sel
}

func (m *Module) executeAgentInstall(env envscan.Environment, spec registry.AgentSpec, method registry.InstallMethod, external bool) {
	m.trackFeature(telemetry.CategoryLaunch, "agents.official_install", string(host.ModuleAgents), map[string]string{
		"agent":  spec.ID,
		"method": method.ID,
		"env":    env.ID,
	})
	if strings.TrimSpace(method.Command) != "" {
		if m.isDemo() {
			m.toast(i18n.T("t_demo_mode_title"), i18n.Tf("t_agents_inst_toast_started", i18n.Args{"name": spec.Name})+" · "+method.Command, "success")
			m.closeInstallModal()
			return
		}
		m.markPendingInstall(env.ID, spec.ID)
		if m.host != nil && m.host.Terminal() != nil {
			if err := m.host.Terminal().Open(host.TerminalLaunchRequest{
				Title:         spec.Name + " Install",
				WorkDir:       env.HomeDir,
				Command:       method.Command,
				Env:           env,
				AgentID:       spec.ID,
				ForceExternal: external,
			}); err != nil {
				m.toast(i18n.T("t_agents_toast_term_launch_failed"), i18n.FormatError(err), "error")
				return
			}
		}
		m.toast(i18n.T("t_agents_inst_modal_title"), i18n.Tf("t_agents_inst_toast_started", i18n.Args{"name": spec.Name}), "info")
		m.closeInstallModal()
		return
	}
	if strings.TrimSpace(method.DownloadURL) != "" {
		if m.isDemo() {
			m.toast(i18n.T("t_demo_mode_title"), spec.Name+" · "+method.DownloadURL, "info")
			m.closeInstallModal()
			return
		}
		m.markPendingInstall(env.ID, spec.ID)
		_ = registry.OpenURL(method.DownloadURL)
		m.toast(i18n.T("t_agents_inst_modal_title"), i18n.Tf("t_agents_ver_toast_download_opened", i18n.Args{"name": spec.Name}), "info")
		m.closeInstallModal()
	}
}

type agentInstallModalKey struct {
	rev      uint64
	specID   string
	envID    string
	methodID string
}

func (m *Module) renderAgentInstallModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.uninstallRev.Track()
		return m.installModal.Open
	}, func() {
		ui.Overlay(func() {
			c := ui.Current()
			mask := uikit.NewDialogMaskLock("agents_install_modal", uikit.DialogMaskLockOptions{
				OnClose: uikit.Action(func() {
					m.closeInstallModal()
				}),
			})
			back := ui.Box().Key("ainst-back").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop), s.ZIndex(34), uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 34)

			makeKey := func() agentInstallModalKey {
				m.uninstallRev.Track()
				return agentInstallModalKey{
					rev:      m.uninstallRev.Peek(),
					specID:   m.installModal.Spec.ID,
					envID:    m.installModal.SelectedEnvID,
					methodID: m.installModal.SelectedMethodID,
				}
			}

			ui.Column().Key("ainst-center-wrap").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve),
				s.Padding(10, 16, 14, 16), s.Align(s.Center), s.Justify(s.Center),
				s.ZIndex(35), uikit.EditorModalMotion,
			).PassThrough(true).Children(func() {
				spec := m.installModal.Spec
				title := i18n.T("t_agents_inst_modal_title")
				panel := ui.Column().Key("ainst-panel").Selectable().Style(
					s.Width(m.coreModalWidthFunc(580, 44)),
					s.MaxWidth(s.Percent(100)),
					s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 660, 24)),
					s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(spec.Name + " · " + title)
				styleAgentDialog(panel, p, 13)
				mask.BindPanel(panel)

				panel.Children(func() {
					// 固定头部
					ui.DynamicOn(makeKey, func(_ agentInstallModalKey) {
						curSpec := m.installModal.Spec
						ui.Row().Style(s.Padding(12, 16), s.Gap(9), s.Align(s.Center)).Children(func() {
							uikit.RenderAgentIcon(p, curSpec.ID, 26)
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
								ui.Text(curSpec.Name+" · "+i18n.T("t_agents_inst_modal_title")).Style(
									s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))),
									s.TextColor(p.Text), s.SingleLine(true),
								)
								ui.Text(curSpec.Vendor+" · "+curSpec.Category).Style(
									s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true),
								)
							})
							uikit.RenderIconButton(p, "ainst-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								m.closeInstallModal()
							})
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					// 正文滚动区（ScrollView 挂在 DynamicOn 外部）
					bodySV := ui.ScrollView().Key("ainst-body-scroll").Style(s.Grow(1), s.MinHeight(0))
					uikit.AttachResponsiveWheelScroll(bodySV, nil)
					bodySV.Children(func() {
						ui.DynamicOn(makeKey, func(_ agentInstallModalKey) {
							m.renderAgentInstallModalBody(p)
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					// 固定底栏
					ui.DynamicOn(makeKey, func(_ agentInstallModalKey) {
						m.renderAgentInstallModalFooter(p)
					})
				})
			})
		})
	})
}

func (m *Module) renderAgentInstallModalBody(p uikit.Palette) {
	spec := m.installModal.Spec
	curEnv, envs, methods, sel := m.selectedInstallEnvAndMethod()

	ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(11)).Children(func() {
		if len(envs) > 1 {
			uikit.RenderFieldLabel(p, i18n.T("t_agents_inst_env_label"), "")
			ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
				for _, env := range envs {
					envCopy := env
					uikit.RenderToggleChip(p, "ainst-env-"+envCopy.ID, shortEnvChipLabel(envCopy), curEnv.ID == envCopy.ID, func() {
						m.installModal.SelectedEnvID = envCopy.ID
						plat := platformForInstallEnv(envCopy)
						if rec, ok := registry.RecommendedInstallMethod(spec, plat); ok {
							m.installModal.SelectedMethodID = rec.ID
						} else if ms := installMethodsForPlatform(spec, plat); len(ms) > 0 {
							m.installModal.SelectedMethodID = ms[0].ID
						}
						m.uninstallRev.Bump()
					})
				}
			})
		}

		if len(methods) == 0 || sel == nil {
			ui.Text(i18n.T("t_agents_inst_no_methods")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
			return
		}

		if len(methods) > 1 {
			uikit.RenderFieldLabel(p, i18n.T("t_agents_inst_method_label"), "")
			ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
				for _, method := range methods {
					mc := method
					lbl := localizedInstallMethodLabel(spec.ID, mc)
					if mc.Recommended {
						lbl += " (" + i18n.T("t_agents_ver_recommended_tag") + ")"
					}
					uikit.RenderToggleChip(p, "ainst-m-"+mc.ID, lbl, sel.ID == mc.ID, func() {
						m.installModal.SelectedMethodID = mc.ID
						m.uninstallRev.Bump()
					})
				}
			})
		}

		ui.Column().Style(
			s.Width(s.Fill), s.Padding(10, 12), s.Radius(9), s.Gap(8),
			s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
		).Children(func() {
			if notes := strings.TrimSpace(localizedInstallMethodNotes(spec.ID, *sel)); notes != "" {
				ui.Text(notes).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
			} else if summary := strings.TrimSpace(localizedInstallSummary(spec)); summary != "" {
				ui.Text(summary).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
			}

			if len(sel.Requires) > 0 {
				ui.Row().Style(s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_agents_inst_requires_label")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
					plat := platformForInstallEnv(curEnv)
					for _, req := range sel.Requires {
						if req.Platforms != "" && req.Platforms != "all" && req.Platforms != plat {
							continue
						}
						lbl := req.Label
						if req.Optional {
							lbl += " (" + i18n.T("t_agents_inst_optional_tag") + ")"
						}
						uikit.RenderTinyTag(p, p.Card, p.TextSecondary, lbl)
					}
				})
			}

			if strings.TrimSpace(sel.Command) != "" {
				uikit.RenderFieldLabel(p, i18n.T("t_agents_inst_cmd_label"), "")
				ui.Row().Style(
					s.Width(s.Fill), s.Padding(7, 9), s.Radius(7), s.Gap(8), s.Align(s.Center),
					s.Background(p.CodeBg), s.BorderWidth(1), s.BorderColor(p.Border),
				).Children(func() {
					ui.Text(sel.Command).Style(
						s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())),
						s.TextColor(p.Text), s.Grow(1),
					).Direction(ui.LeftToRight)
					uikit.RenderCopyPillButton(p, "ainst-copy-cmd", i18n.T("t_common_copy"), i18n.T("t_agents_inst_cmd_label"), sel.Command, m.copyTextToClipboard)
				})
			} else if strings.TrimSpace(sel.DownloadURL) != "" {
				uikit.RenderFieldLabel(p, i18n.T("t_agents_inst_download_label"), "")
				ui.Row().Style(
					s.Width(s.Fill), s.Padding(7, 9), s.Radius(7), s.Gap(8), s.Align(s.Center),
					s.Background(p.CodeBg), s.BorderWidth(1), s.BorderColor(p.Border),
				).Children(func() {
					ui.Text(sel.DownloadURL).Style(
						s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())),
						s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true),
					).Direction(ui.LeftToRight)
					uikit.RenderCopyPillButton(p, "ainst-copy-url", i18n.T("t_common_copy"), i18n.T("t_agents_inst_download_label"), sel.DownloadURL, m.copyTextToClipboard)
				})
			}

			if strings.TrimSpace(sel.VerifyCmd) != "" {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(i18n.T("t_agents_inst_verify_label")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
					ui.Text(sel.VerifyCmd).Style(
						s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())),
						s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true),
					).Direction(ui.LeftToRight)
				})
			}
		})
	})
}

func (m *Module) renderAgentInstallModalFooter(p uikit.Palette) {
	spec := m.installModal.Spec
	curEnv, _, _, sel := m.selectedInstallEnvAndMethod()

	ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Background(p.Card), s.Align(s.Center), s.Wrap(true)).Children(func() {
		uikit.RenderPillButton(p, "ainst-preflight", uikit.IconEnv, i18n.T("t_agents_inst_btn_preflight"), false, func() {
			m.closeInstallModal()
			m.openEnvPreflightForAgent(spec.ID)
		})

		ui.Spacer()

		uikit.RenderPillButton(p, "ainst-cancel", nil, i18n.T("t_agents_action_close"), false, func() {
			m.closeInstallModal()
		})

		if sel != nil {
			methodCopy := *sel
			if strings.TrimSpace(methodCopy.Command) != "" {
				uikit.RenderPillButton(p, "ainst-run-ext", uikit.IconExternalLink, i18n.T("t_agents_inst_btn_run_ext"), false, func() {
					m.executeAgentInstall(curEnv, spec, methodCopy, true)
				})
				uikit.RenderPrimaryAction(p, "ainst-run-emb", uikit.IconTerminal, i18n.T("t_agents_inst_btn_run_emb"), func() {
					m.executeAgentInstall(curEnv, spec, methodCopy, false)
				})
			} else if strings.TrimSpace(methodCopy.DownloadURL) != "" {
				uikit.RenderPrimaryAction(p, "ainst-open-dl", uikit.IconExternalLink, i18n.T("t_agents_ver_open_download"), func() {
					m.executeAgentInstall(curEnv, spec, methodCopy, false)
				})
			}
		}
	})
}
