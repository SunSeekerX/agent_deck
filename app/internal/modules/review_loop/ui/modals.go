package ui

import (
	"context"
	"fmt"
	"os"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agentrpc"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	reviewloop "agent_deck/internal/modules/review_loop"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type createEnvSelectorKey struct {
	rev       uint64
	devEnvID  string
	devModel  string
	devEffort string
	revEnvID  string
	revModel  string
	revEffort string
	packID    string
	locale    string
}

type hooksModalBodyKey struct {
	rev       uint64
	loading   bool
	busyEnvID string
	errMsg    string
	serial    uint64
	envCount  int
	locale    string
}

type packsListKey struct {
	rev         uint64
	selectedID  string
	creatingNew bool
	locale      string
}

type packsFormKey struct {
	selectedID  string
	creatingNew bool
	formSerial  uint64
	locale      string
}

func modalResponsiveWidth(c *ui.Context, want float32) func() float32 {
	return func() float32 {
		if c != nil {
			if winW := c.Size().Get().Width; winW > 0 && winW-32 < want {
				return max(float32(320), winW-32)
			}
		}
		return want
	}
}

func (m *Module) openCreateTaskModal() {
	eng := m.eng()
	var envs []envscan.Environment
	if eng != nil {
		envs = eng.Environments()
	}

	devEnvID := m.pickPreferredEnvID(envs, agentrpc.HarnessAGY)
	revEnvID := m.pickPreferredEnvID(envs, agentrpc.HarnessCodex)
	devModel, devEffort := defaultModelAndEffort(agentrpc.HarnessAGY)
	revModel, revEffort := defaultModelAndEffort(agentrpc.HarnessCodex)

	m.createModal = createTaskModalState{
		open:            true,
		useWorktree:     true,
		materializeDeps: true,
		devEnvID:        devEnvID,
		devModel:        devModel,
		devEffort:       devEffort,
		reviewEnvID:     revEnvID,
		reviewModel:     revModel,
		reviewEffort:    revEffort,
		contextPackID:   "",
		autoReviewLoop:  false,
		formSerial:      m.createModal.formSerial + 1,
	}
	m.modalRev.Bump()
}

func (m *Module) closeCreateTaskModal() {
	if m.createModal.submitting {
		return
	}
	m.createModal.open = false
	m.createModal.errMsg = ""
	m.modalRev.Bump()
}

func (m *Module) pickPreferredEnvID(envs []envscan.Environment, harness agentrpc.HarnessKind) string {
	for _, env := range envs {
		if env.Available && m.envHasRuntime(harness, env.ID) {
			return env.ID
		}
	}
	for _, env := range envs {
		if env.IsPrimary && env.Available {
			return env.ID
		}
	}
	if len(envs) > 0 {
		return envs[0].ID
	}
	return ""
}

func (m *Module) submitCreateTaskAsync() {
	if m.createModal.submitting {
		return
	}
	eng := m.eng()
	if eng == nil {
		return
	}
	projectRoot := strings.TrimSpace(m.createModal.projectRoot)
	if projectRoot == "" {
		m.createModal.errMsg = i18n.T("t_rl_field_project_ph")
		m.modalRev.Bump()
		return
	}

	matDeps := m.createModal.materializeDeps
	req := reviewloop.CreateTaskRequest{
		Title:           strings.TrimSpace(m.createModal.title),
		ProjectRoot:     projectRoot,
		BaseRef:         strings.TrimSpace(m.createModal.baseRef),
		UseWorktree:     m.createModal.useWorktree,
		MaterializeDeps: &matDeps,
		DevEnvID:        m.createModal.devEnvID,
		DevModel:        strings.TrimSpace(m.createModal.devModel),
		DevEffort:       strings.TrimSpace(m.createModal.devEffort),
		ReviewEnvID:     m.createModal.reviewEnvID,
		ReviewModel:     strings.TrimSpace(m.createModal.reviewModel),
		ReviewEffort:    strings.TrimSpace(m.createModal.reviewEffort),
		ContextPackID:   m.createModal.contextPackID,
		AutoReviewLoop:  m.createModal.autoReviewLoop,
		MaxRounds:       reviewloop.DefaultMaxRounds,
	}
	initialPrompt := strings.TrimSpace(m.createModal.initialPrompt)

	m.createModal.submitting = true
	m.createModal.errMsg = ""
	m.modalRev.Bump()

	go func() {
		task, err := eng.CreateTask(m.ctx, req)
		if err != nil {
			m.updateUI(func() {
				m.createModal.submitting = false
				m.createModal.errMsg = err.Error()
				m.modalRev.Bump()
			})
			return
		}
		m.updateUI(func() {
			m.createModal.submitting = false
			m.createModal.open = false
			m.createModal.errMsg = ""
			m.selectTask(task.ID)
			m.modalRev.Bump()
		})
		if initialPrompt != "" {
			if sendErr := eng.SendToDev(m.ctx, task.ID, initialPrompt, false); sendErr != nil {
				m.updateUI(func() {
					m.toast("rl-init-send-err", i18n.T("t_rl_status_error"), sendErr.Error(), "error")
				})
			}
		}
	}()
}

func (m *Module) renderCreateTaskModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.createModal.open
	}, func() {
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("rl-create-task", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					if !m.createModal.submitting {
						m.createModal.open = false
						m.createModal.errMsg = ""
					}
				}),
				Busy: func() bool {
					m.modalRev.Track()
					return m.createModal.submitting
				},
			})

			back := ui.Box().Key("rl-create-back").Style(
				s.Position(s.Absolute),
				s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop),
				s.ZIndex(40),
				uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 40)

			ui.Column().Key("rl-create-wrap").Style(
				s.Position(s.Absolute),
				s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve),
				s.Align(s.Center), s.Justify(s.Center),
				s.ZIndex(41),
				uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				panel := ui.Column().Key("rl-create-panel").Selectable().Style(
					s.Width(modalResponsiveWidth(c, 580)),
					s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 680, 24)),
					s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_rl_modal_new_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)

				panel.Children(func() {
					// Modal header.
					ui.Row().Style(s.Padding(12, 16), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
						ui.Icon(uikit.IconGitBranch).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(i18n.T("t_rl_modal_new_title")).Style(
							s.FontSize(p.FS(14)),
							s.FontWeight(s.Weight(p.FW(700))),
							s.TextColor(p.Text),
							s.Grow(1),
						)
						uikit.RenderIconButton(p, "rl-create-close", uikit.IconClose, i18n.T("t_rl_btn_close"), false, func() {
							m.closeCreateTaskModal()
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider), s.NoShrink(true))

					// Scrollable form body.
					sv := ui.ScrollView().Key("rl-create-scroll").Style(
						s.Width(s.Fill),
						s.Grow(1),
						s.MinHeight(0),
					)
					uikit.AttachResponsiveWheelScroll(sv, nil)
					sv.Children(func() {
						ui.Column().Key(fmt.Sprintf("rl-create-form-%d", m.createModal.formSerial)).Style(
							s.Width(s.Fill),
							s.Padding(14, 16),
							s.Gap(11),
						).Children(func() {
							// Inline error banner.
							ui.Show(func() bool {
								m.modalRev.Track()
								return m.createModal.errMsg != ""
							}, func() {
								ui.Row().Style(
									s.Width(s.Fill),
									s.Padding(7, 10),
									s.Radius(7),
									s.Background(p.DangerSoft),
									s.BorderWidth(1),
									s.BorderColor(p.Danger.Alpha(0.35)),
									s.Align(s.Center),
									s.Gap(6),
								).Children(func() {
									ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Danger), s.NoShrink(true))
									ui.Text(func() string {
										m.modalRev.Track()
										return m.createModal.errMsg
									}).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
								})
							})

							// Title.
							ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
								uikit.RenderFieldLabel(p, i18n.T("t_rl_field_title"), "")
								uikit.RenderStyledInput(
									p,
									"rl-new-title",
									&m.createModal.title,
									i18n.T("t_rl_field_title_ph"),
									i18n.T("t_rl_field_title"),
									false,
								)
							})

							// Project directory.
							ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
								uikit.RenderFieldLabel(p, i18n.T("t_rl_field_project"), "")
								uikit.RenderStyledInput(
									p,
									"rl-new-project",
									&m.createModal.projectRoot,
									i18n.T("t_rl_field_project_ph"),
									i18n.T("t_rl_field_project"),
									false,
								)
							})

							// Worktree isolation switch + optional shared dependency materialization + Base Ref.
							wtSig := uikit.BindBool(&m.createModal.useWorktree, func(_ bool) {
								m.modalRev.Bump()
							})
							uikit.RenderTonedSwitchRow(p, "rl-new-wt", i18n.T("t_rl_field_worktree"), "", i18n.T("t_rl_field_worktree"), wtSig)

							ui.Show(func() bool {
								m.modalRev.Track()
								return m.createModal.useWorktree
							}, func() {
								matSig := uikit.BindBool(&m.createModal.materializeDeps, func(_ bool) {
									m.modalRev.Bump()
								})
								uikit.RenderTonedSwitchRow(p, "rl-new-matdeps", i18n.T("t_rl_field_materialize_deps"), "", i18n.T("t_rl_field_materialize_deps"), matSig)
							})

							ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
								uikit.RenderFieldLabel(p, i18n.T("t_rl_field_base_ref"), "")
								uikit.RenderStyledInput(
									p,
									"rl-new-base",
									&m.createModal.baseRef,
									"main / master / HEAD",
									i18n.T("t_rl_field_base_ref"),
									false,
								)
							})

							// Dev Env & Model (AGY), Review Env & Model (Codex), and Context Pack selectors.
							ui.DynamicOn(func() createEnvSelectorKey {
								m.modalRev.Track()
								m.railRev.Track()
								var rev uint64
								if eng := m.eng(); eng != nil {
									rev = eng.StructRevision()
								}
								return createEnvSelectorKey{
									rev:       rev,
									devEnvID:  m.createModal.devEnvID,
									devModel:  m.createModal.devModel,
									devEffort: m.createModal.devEffort,
									revEnvID:  m.createModal.reviewEnvID,
									revModel:  m.createModal.reviewModel,
									revEffort: m.createModal.reviewEffort,
									packID:    m.createModal.contextPackID,
									locale:    i18n.Active(),
								}
							}, func(k createEnvSelectorKey) {
								eng := m.eng()
								var envs []envscan.Environment
								var packs []reviewloop.ContextPack
								if eng != nil {
									envs = eng.Environments()
									packs = eng.ListContextPacks()
								}

								ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
									// Dev Env selector (AGY).
									m.renderEnvChipSelector(
										p,
										"rl-devenv",
										i18n.T("t_rl_field_dev_env"),
										envs,
										agentrpc.HarnessAGY,
										k.devEnvID,
										func(id string) {
											m.createModal.devEnvID = id
											m.modalRev.Bump()
										},
									)

									// AGY Model & Reasoning Effort selector.
									m.renderModelEffortSelector(
										p,
										"rl-devmodel",
										i18n.T("t_rl_field_dev_model"),
										agentrpc.DefaultModelOptions(agentrpc.HarnessAGY),
										k.devModel,
										k.devEffort,
										func(modelID, effort string) {
											m.createModal.devModel = modelID
											m.createModal.devEffort = effort
											m.modalRev.Bump()
										},
									)

									// Review Env selector (Codex).
									m.renderEnvChipSelector(
										p,
										"rl-reven",
										i18n.T("t_rl_field_review_env"),
										envs,
										agentrpc.HarnessCodex,
										k.revEnvID,
										func(id string) {
											m.createModal.reviewEnvID = id
											m.modalRev.Bump()
										},
									)

									// Codex Model & Reasoning Effort selector.
									m.renderModelEffortSelector(
										p,
										"rl-revmodel",
										i18n.T("t_rl_field_review_model"),
										agentrpc.DefaultModelOptions(agentrpc.HarnessCodex),
										k.revModel,
										k.revEffort,
										func(modelID, effort string) {
											m.createModal.reviewModel = modelID
											m.createModal.reviewEffort = effort
											m.modalRev.Bump()
										},
									)

									// Context Pack selector (defaults to automatic project pattern matching).
									if len(packs) > 0 {
										ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_rl_field_context_pack"), "")
											ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
												uikit.RenderToggleChip(p, "rl-new-pk-auto", i18n.T("t_rl_pack_auto_match"), k.packID == "", func() {
													m.createModal.contextPackID = ""
													m.modalRev.Bump()
												})
												for _, pk := range packs {
													curPack := pk
													uikit.RenderToggleChip(p, "rl-new-pk-"+curPack.ID, curPack.Name, k.packID == curPack.ID, func() {
														m.createModal.contextPackID = curPack.ID
														m.modalRev.Bump()
													})
												}
											})
										})
									}
								})
							})

							// Auto-loop (3x) switch.
							autoSig := uikit.BindBool(&m.createModal.autoReviewLoop, func(_ bool) {
								m.modalRev.Bump()
							})
							uikit.RenderTonedSwitchRow(p, "rl-new-autoloop", i18n.T("t_rl_btn_auto_loop"), "", i18n.T("t_rl_btn_auto_loop"), autoSig)

							// Optional initial prompt.
							ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
								uikit.RenderFieldLabel(p, i18n.T("t_rl_field_initial_prompt"), "")
								renderModalTextArea(
									p,
									"rl-new-prompt",
									&m.createModal.initialPrompt,
									i18n.T("t_rl_field_initial_prompt_ph"),
									i18n.T("t_rl_field_initial_prompt"),
									p.FS(78),
								)
							})
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider), s.NoShrink(true))

					// Modal footer.
					ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Background(p.Card), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						ui.Show(func() bool {
							m.modalRev.Track()
							return m.createModal.submitting
						}, func() {
							uikit.RenderLoadingDots("rl-create-busy", p.Accent, 3.5)
						})
						ui.Spacer()
						uikit.RenderPillButton(p, "rl-new-cancel", nil, i18n.T("t_rl_btn_cancel"), false, func() {
							m.closeCreateTaskModal()
						})
						uikit.RenderPrimaryAction(p, "rl-new-create", uikit.IconPlus, i18n.T("t_rl_btn_create"), func() {
							m.submitCreateTaskAsync()
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderEnvChipSelector(
	p uikit.Palette,
	keyPrefix, label string,
	envs []envscan.Environment,
	harness agentrpc.HarnessKind,
	selectedID string,
	onSelect func(id string),
) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		uikit.RenderFieldLabel(p, label, "")
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
			for _, env := range envs {
				curEnv := env
				active := curEnv.ID == selectedID
				detected := m.envHasRuntime(harness, curEnv.ID)
				dotCol := p.TextMuted.Alpha(0.45)
				if detected {
					dotCol = p.Success
				}
				attrs := []s.Attr{
					s.MinHeight(26),
					s.Padding(3, 9),
					s.Radius(p.ChipRadius),
					s.Align(s.Center),
					s.Gap(5),
					s.Cursor(s.CursorPointer),
					s.BorderWidth(1),
					uikit.ControlMotion,
				}
				if active {
					attrs = append(attrs, s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder))
				} else {
					attrs = append(attrs,
						s.Background(p.SurfaceSub.Alpha(0.75)),
						s.BorderColor(p.Border),
						s.Hover(s.Background(p.CardHover)),
					)
				}
				lbl := displayEnvLabel(curEnv)
				btn := ui.ButtonBase().Key(keyPrefix+"-"+curEnv.ID).Label(lbl).Style(attrs...).Direction(ui.LeftToRight)
				btn.Children(func() {
					ui.Box().Style(uikit.SizeAttr(6, 6), s.Radius(99), s.Background(dotCol), s.NoShrink(true))
					ui.Text(lbl).Style(
						s.FontSize(p.FS(11.5)),
						s.FontWeight(s.Weight(p.FW(500))),
						s.TextColor(p.Text),
						s.SingleLine(true),
					)
				})
				btn.OnClick(uikit.Action(func() {
					onSelect(curEnv.ID)
				}))
			}
		})
		if selectedID != "" && !m.envHasRuntime(harness, selectedID) {
			ui.Text(i18n.T("t_rl_env_not_detected")).Style(
				s.FontSize(p.FS(10.5)),
				s.TextColor(p.Warning),
			)
		}
	})
}

// --- Context Packs Modal ---

func (m *Module) openContextPacksModal() {
	m.packsModal.open = true
	m.packsModal.errMsg = ""
	eng := m.eng()
	var packs []reviewloop.ContextPack
	if eng != nil {
		packs = eng.ListContextPacks()
	}
	if len(packs) > 0 {
		m.loadPackIntoModal(packs[0])
	} else {
		m.startNewContextPack()
	}
	m.modalRev.Bump()
}

func (m *Module) closeContextPacksModal() {
	m.packsModal.open = false
	m.packsModal.errMsg = ""
	m.modalRev.Bump()
}

func (m *Module) loadPackIntoModal(pack reviewloop.ContextPack) {
	m.packsModal.selectedID = pack.ID
	m.packsModal.creatingNew = false
	m.packsModal.name = pack.Name
	m.packsModal.projectPattern = pack.ProjectPattern
	m.packsModal.goalPrefix = pack.GoalPrefix
	m.packsModal.referencePaths = pack.ReferencePaths
	m.packsModal.reviewRules = pack.ReviewRules
	m.packsModal.defaultDevEnvID = pack.DefaultDevEnvID
	m.packsModal.defaultReviewEnvID = pack.DefaultReviewEnvID
	m.packsModal.enabled = pack.Enabled
	m.packsModal.errMsg = ""
	m.packsModal.formSerial++
}

func (m *Module) startNewContextPack() {
	m.packsModal.selectedID = ""
	m.packsModal.creatingNew = true
	m.packsModal.name = ""
	m.packsModal.projectPattern = "*"
	m.packsModal.goalPrefix = ""
	m.packsModal.referencePaths = ""
	m.packsModal.reviewRules = ""
	m.packsModal.defaultDevEnvID = ""
	m.packsModal.defaultReviewEnvID = ""
	m.packsModal.enabled = true
	m.packsModal.errMsg = ""
	m.packsModal.formSerial++
	m.modalRev.Bump()
}

func (m *Module) saveContextPack() {
	eng := m.eng()
	if eng == nil {
		return
	}
	pack := reviewloop.ContextPack{
		ID:                 m.packsModal.selectedID,
		Name:               strings.TrimSpace(m.packsModal.name),
		ProjectPattern:     strings.TrimSpace(m.packsModal.projectPattern),
		GoalPrefix:         strings.TrimSpace(m.packsModal.goalPrefix),
		ReferencePaths:     strings.TrimSpace(m.packsModal.referencePaths),
		ReviewRules:        strings.TrimSpace(m.packsModal.reviewRules),
		DefaultDevEnvID:    m.packsModal.defaultDevEnvID,
		DefaultReviewEnvID: m.packsModal.defaultReviewEnvID,
		Enabled:            true,
	}
	if err := eng.SaveContextPack(pack); err != nil {
		m.packsModal.errMsg = err.Error()
		m.modalRev.Bump()
		return
	}
	m.packsModal.errMsg = ""
	m.packsModal.creatingNew = false
	if packs := eng.ListContextPacks(); len(packs) > 0 {
		for _, p := range packs {
			if p.Name == pack.Name && (pack.ID == "" || p.ID == pack.ID) {
				m.loadPackIntoModal(p)
				break
			}
		}
	}
	m.modalRev.Bump()
}

func (m *Module) deleteSelectedContextPack() {
	eng := m.eng()
	if eng == nil || m.packsModal.selectedID == "" || m.packsModal.selectedID == reviewloop.DefaultContextPackID {
		return
	}
	if err := eng.DeleteContextPack(m.packsModal.selectedID); err != nil {
		m.packsModal.errMsg = err.Error()
		m.modalRev.Bump()
		return
	}
	if packs := eng.ListContextPacks(); len(packs) > 0 {
		m.loadPackIntoModal(packs[0])
	} else {
		m.startNewContextPack()
	}
	m.modalRev.Bump()
}

func (m *Module) renderContextPacksModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.packsModal.open
	}, func() {
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("rl-context-packs", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					m.packsModal.open = false
					m.packsModal.errMsg = ""
				}),
			})

			back := ui.Box().Key("rl-packs-back").Style(
				s.Position(s.Absolute),
				s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop),
				s.ZIndex(42),
				uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 42)

			ui.Column().Key("rl-packs-wrap").Style(
				s.Position(s.Absolute),
				s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve),
				s.Align(s.Center), s.Justify(s.Center),
				s.ZIndex(43),
				uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				panel := ui.Column().Key("rl-packs-panel").Selectable().Style(
					s.Width(modalResponsiveWidth(c, 740)),
					s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 640, 24)),
					s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_rl_modal_packs_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)

				panel.Children(func() {
					// Header.
					ui.Row().Style(s.Padding(12, 16), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
						ui.Icon(uikit.IconPackage).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(i18n.T("t_rl_modal_packs_title")).Style(
							s.FontSize(p.FS(14)),
							s.FontWeight(s.Weight(p.FW(700))),
							s.TextColor(p.Text),
							s.Grow(1),
						)
						uikit.RenderIconButton(p, "rl-packs-close", uikit.IconClose, i18n.T("t_rl_btn_close"), false, func() {
							m.closeContextPacksModal()
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider), s.NoShrink(true))

					// Two-column body: Left list of packs | Right pack editor form.
					ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
						// Left pack list column.
						ui.Column().Style(
							s.Width(p.FS(210)),
							s.Height(s.Fill),
							s.NoShrink(true),
							s.Background(p.SurfaceSub.Alpha(0.55)),
							s.BorderColor(p.Divider),
							s.BorderWidth(0, 1, 0, 0),
							s.Padding(10),
							s.Gap(8),
						).Children(func() {
							newBtn := uikit.RenderPrimaryAction(p, "rl-packs-new", uikit.IconPlus, i18n.T("t_rl_btn_new_pack"), func() {
								m.startNewContextPack()
							})
							newBtn.Style(s.Width(s.Fill), s.Justify(s.Center))

							sv := ui.ScrollView().Key("rl-packs-list-scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
							uikit.AttachResponsiveWheelScroll(sv, nil)
							sv.Children(func() {
								ui.DynamicOn(func() packsListKey {
									m.modalRev.Track()
									var rev uint64
									if eng := m.eng(); eng != nil {
										rev = eng.StructRevision()
									}
									return packsListKey{
										rev:         rev,
										selectedID:  m.packsModal.selectedID,
										creatingNew: m.packsModal.creatingNew,
										locale:      i18n.Active(),
									}
								}, func(k packsListKey) {
									eng := m.eng()
									if eng == nil {
										return
									}
									packs := eng.ListContextPacks()
									ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
										for _, pk := range packs {
											curPack := pk
											active := !k.creatingNew && curPack.ID == k.selectedID
											attrs := []s.Attr{
												s.Width(s.Fill),
												s.Padding(7, 9),
												s.Radius(p.ControlRadius),
												s.Align(s.Center),
												s.Cursor(s.CursorPointer),
												s.BorderWidth(1),
												uikit.ControlMotion,
											}
											if active {
												attrs = append(attrs, s.Background(p.Card), s.BorderColor(p.AccentBorder))
											} else {
												attrs = append(attrs,
													s.Background(s.Transparent),
													s.BorderColor(s.Transparent),
													s.Hover(s.Background(p.CardHover.Alpha(0.75))),
												)
											}
											btn := ui.ButtonBase().Key("rl-pk-item-"+curPack.ID).Label(curPack.Name).Style(attrs...)
											btn.Children(func() {
												ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
													ui.Text(curPack.Name).Style(
														s.FontSize(p.FS(11.5)),
														s.FontWeight(s.Weight(p.FW(600))),
														s.TextColor(p.Text),
														s.SingleLine(true),
													)
													if pat := strings.TrimSpace(curPack.ProjectPattern); pat != "" {
														ui.Text(pat).Style(
															s.FontSize(p.FS(10)),
															s.Font(p.Mono()),
															s.FontWeight(s.Weight(p.MonoWeight())),
															s.TextColor(p.TextMuted),
															s.SingleLine(true),
														).Direction(ui.LeftToRight)
													}
												})
											})
											btn.OnClick(uikit.Action(func() {
												m.loadPackIntoModal(curPack)
												m.modalRev.Bump()
											}))
										}
									})
								})
							})
						})

						// Right editor form.
						formSV := ui.ScrollView().Key("rl-packs-form-scroll").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill))
						uikit.AttachResponsiveWheelScroll(formSV, nil)
						formSV.Children(func() {
							ui.DynamicOn(func() packsFormKey {
								m.modalRev.Track()
								return packsFormKey{
									selectedID:  m.packsModal.selectedID,
									creatingNew: m.packsModal.creatingNew,
									formSerial:  m.packsModal.formSerial,
									locale:      i18n.Active(),
								}
							}, func(k packsFormKey) {
								ui.Column().Key(fmt.Sprintf("rl-pk-form-%d", k.formSerial)).Style(
									s.Width(s.Fill),
									s.Padding(14, 16),
									s.Gap(10),
								).Children(func() {
									ui.Show(func() bool {
										m.modalRev.Track()
										return m.packsModal.errMsg != ""
									}, func() {
										ui.Row().Style(
											s.Width(s.Fill),
											s.Padding(6, 10),
											s.Radius(7),
											s.Background(p.DangerSoft),
											s.Align(s.Center),
											s.Gap(6),
										).Children(func() {
											ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Danger), s.NoShrink(true))
											ui.Text(func() string {
												m.modalRev.Track()
												return m.packsModal.errMsg
											}).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
										})
									})

									ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_rl_field_pack_name"), "")
										uikit.RenderStyledInput(
											p,
											fmt.Sprintf("rl-pk-name-%d", k.formSerial),
											&m.packsModal.name,
											i18n.T("t_rl_field_pack_name"),
											i18n.T("t_rl_field_pack_name"),
											false,
										)
									})

									ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_rl_field_pack_pattern"), "")
										uikit.RenderStyledInput(
											p,
											fmt.Sprintf("rl-pk-pat-%d", k.formSerial),
											&m.packsModal.projectPattern,
											"*",
											i18n.T("t_rl_field_pack_pattern"),
											false,
										)
									})

									ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_rl_field_pack_goal"), "")
										renderModalTextArea(
											p,
											fmt.Sprintf("rl-pk-goal-%d", k.formSerial),
											&m.packsModal.goalPrefix,
											i18n.T("t_rl_field_pack_goal"),
											i18n.T("t_rl_field_pack_goal"),
											p.FS(86),
										)
									})

									ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_rl_field_pack_refs"), "")
										renderModalTextArea(
											p,
											fmt.Sprintf("rl-pk-refs-%d", k.formSerial),
											&m.packsModal.referencePaths,
											i18n.T("t_rl_field_pack_refs"),
											i18n.T("t_rl_field_pack_refs"),
											p.FS(64),
										)
									})

									ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_rl_field_pack_rules"), "")
										renderModalTextArea(
											p,
											fmt.Sprintf("rl-pk-rules-%d", k.formSerial),
											&m.packsModal.reviewRules,
											i18n.T("t_rl_field_pack_rules"),
											i18n.T("t_rl_field_pack_rules"),
											p.FS(86),
										)
									})
								})
							})
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider), s.NoShrink(true))

					// Footer.
					ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Background(p.Card), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						ui.Show(func() bool {
							m.modalRev.Track()
							return !m.packsModal.creatingNew &&
								m.packsModal.selectedID != "" &&
								m.packsModal.selectedID != reviewloop.DefaultContextPackID
						}, func() {
							uikit.RenderDangerAction(p, "rl-pk-del", uikit.IconTrash, i18n.T("t_rl_btn_delete_task"), func() {
								m.deleteSelectedContextPack()
							})
						})
						ui.Spacer()
						uikit.RenderPillButton(p, "rl-pk-close-btn", nil, i18n.T("t_rl_btn_close"), false, func() {
							m.closeContextPacksModal()
						})
						uikit.RenderPrimaryAction(p, "rl-pk-save-btn", uikit.IconSave, i18n.T("t_rl_btn_save"), func() {
							m.saveContextPack()
						})
					})
				})
			})
		})
	})
}

func renderModalTextArea(p uikit.Palette, key string, val *string, placeholder, a11yLabel string, height float32) {
	box := ui.Box().Style(
		s.Width(s.Fill),
		s.Height(height),
		s.Padding(6, 9),
		s.Overflow(s.Clip),
	)
	uikit.StyleInputBox(box, p, false)
	box.Children(func() {
		ui.TextAreaBase(uikit.BindString(val)).
			Placeholder(placeholder).
			Key(key).
			Label(a11yLabel).
			Style(s.Width(s.Fill), s.Height(s.Fill), s.FontSize(p.FS(12)), s.TextColor(p.Text))
	})
}

func (m *Module) renderModelEffortSelector(
	p uikit.Palette,
	keyPrefix, label string,
	options []agentrpc.ModelOption,
	selectedModel, selectedEffort string,
	onChange func(modelID, effort string),
) {
	if len(options) == 0 {
		return
	}
	var activeOpt *agentrpc.ModelOption
	for i := range options {
		if strings.EqualFold(options[i].ID, selectedModel) {
			activeOpt = &options[i]
			break
		}
	}
	if activeOpt == nil {
		activeOpt = &options[0]
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		uikit.RenderFieldLabel(p, label, "")
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
			for _, opt := range options {
				curOpt := opt
				active := strings.EqualFold(curOpt.ID, activeOpt.ID)
				lbl := firstNonEmptyStr(curOpt.Name, curOpt.ID)
				uikit.RenderToggleChip(p, keyPrefix+"-m-"+curOpt.ID, lbl, active, func() {
					nextEff := selectedEffort
					if !containsEffort(curOpt.Efforts, nextEff) {
						nextEff = defaultEffortForChoices(curOpt.Efforts)
					}
					onChange(curOpt.ID, nextEff)
				})
			}
		})
		if len(activeOpt.Efforts) > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {
				for _, eff := range activeOpt.Efforts {
					curEff := eff
					active := strings.EqualFold(curEff, selectedEffort)
					uikit.RenderToggleChip(p, keyPrefix+"-e-"+curEff, curEff, active, func() {
						onChange(activeOpt.ID, curEff)
					})
				}
			})
		}
	})
}

func defaultModelAndEffort(harness agentrpc.HarnessKind) (string, string) {
	opts := agentrpc.DefaultModelOptions(harness)
	if len(opts) == 0 {
		return "", ""
	}
	return opts[0].ID, defaultEffortForChoices(opts[0].Efforts)
}

func defaultEffortForChoices(efforts []string) string {
	if len(efforts) == 0 {
		return ""
	}
	for _, pref := range []string{"high", "medium"} {
		for _, e := range efforts {
			if strings.EqualFold(e, pref) {
				return e
			}
		}
	}
	return efforts[0]
}

func containsEffort(efforts []string, want string) bool {
	for _, e := range efforts {
		if strings.EqualFold(e, want) {
			return true
		}
	}
	return false
}

// --- Terminal Hooks & Worktree Trust Modal ---

func (m *Module) openHooksModal() {
	m.hooksModal.open = true
	m.hooksModal.errMsg = ""
	m.modalRev.Bump()
	m.refreshHookStatusesAsync()
}

func (m *Module) closeHooksModal() {
	if m.hooksModal.busyEnvID != "" {
		return
	}
	m.hooksModal.open = false
	m.hooksModal.errMsg = ""
	m.modalRev.Bump()
}

func (m *Module) refreshHookStatusesAsync() {
	eng := m.eng()
	if eng == nil {
		return
	}
	envs := eng.Environments()
	m.hooksModal.loading = true
	m.modalRev.Bump()

	uistore.RunLatest(
		&m.hooksRunner,
		m.ctx,
		m.updateUI,
		func(_ context.Context) []agentrpc.HookInstallStatus {
			return agentrpc.InspectHookStatus(envs)
		},
		func(statuses []agentrpc.HookInstallStatus) {
			m.hooksModal.loading = false
			m.hooksModal.statuses = statuses
			m.hooksModal.serial++
			m.modalRev.Bump()
		},
	)
}

func (m *Module) installHooksForEnvAsync(env envscan.Environment) {
	if m.hooksModal.busyEnvID != "" {
		return
	}
	eng := m.eng()
	var envs []envscan.Environment
	if eng != nil {
		envs = eng.Environments()
	}
	var hookReceiver host.HookReceiverPort
	if m.h != nil {
		if hr, ok := host.LookupService[host.HookReceiverPort](m.h.Services()); ok && hr != nil {
			hookReceiver = hr
		}
	}

	m.hooksModal.busyEnvID = env.ID
	m.hooksModal.errMsg = ""
	m.modalRev.Bump()

	go func() {
		var err error
		if hookReceiver != nil {
			_, err = hookReceiver.EnsureHookReceiver()
		}
		var exePath string
		if err == nil {
			exePath, err = os.Executable()
		}
		if err == nil {
			err = agentrpc.InstallHooks(env, exePath)
		}
		statuses := agentrpc.InspectHookStatus(envs)
		m.updateUI(func() {
			m.hooksModal.busyEnvID = ""
			m.hooksModal.statuses = statuses
			m.hooksModal.serial++
			if err != nil {
				m.hooksModal.errMsg = err.Error()
				m.toast("rl-hooks-inst-err", i18n.T("t_rl_btn_install_hooks"), err.Error(), "error")
			} else {
				m.hooksModal.errMsg = ""
				m.toast(
					"rl-hooks-inst-ok",
					i18n.T("t_rl_btn_hooks_settings"),
					i18n.Tf("t_rl_toast_hooks_installed", i18n.Args{"env": displayEnvLabel(env)}),
					"success",
				)
			}
			m.modalRev.Bump()
		})
	}()
}

func (m *Module) uninstallHooksForEnvAsync(env envscan.Environment) {
	if m.hooksModal.busyEnvID != "" {
		return
	}
	eng := m.eng()
	var envs []envscan.Environment
	if eng != nil {
		envs = eng.Environments()
	}

	m.hooksModal.busyEnvID = env.ID
	m.hooksModal.errMsg = ""
	m.modalRev.Bump()

	go func() {
		err := agentrpc.UninstallHooks(env)
		statuses := agentrpc.InspectHookStatus(envs)
		m.updateUI(func() {
			m.hooksModal.busyEnvID = ""
			m.hooksModal.statuses = statuses
			m.hooksModal.serial++
			if err != nil {
				m.hooksModal.errMsg = err.Error()
				m.toast("rl-hooks-uninst-err", i18n.T("t_rl_btn_uninstall_hooks"), err.Error(), "error")
			} else {
				m.hooksModal.errMsg = ""
				m.toast(
					"rl-hooks-uninst-ok",
					i18n.T("t_rl_btn_hooks_settings"),
					i18n.Tf("t_rl_toast_hooks_removed", i18n.Args{"env": displayEnvLabel(env)}),
					"info",
				)
			}
			m.modalRev.Bump()
		})
	}()
}

func (m *Module) renderHooksModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.hooksModal.open
	}, func() {
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("rl-hooks-modal", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					if m.hooksModal.busyEnvID == "" {
						m.hooksModal.open = false
						m.hooksModal.errMsg = ""
					}
				}),
				Busy: func() bool {
					m.modalRev.Track()
					return m.hooksModal.busyEnvID != ""
				},
			})

			back := ui.Box().Key("rl-hooks-back").Style(
				s.Position(s.Absolute),
				s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop),
				s.ZIndex(44),
				uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 44)

			ui.Column().Key("rl-hooks-wrap").Style(
				s.Position(s.Absolute),
				s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve),
				s.Align(s.Center), s.Justify(s.Center),
				s.ZIndex(45),
				uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				panel := ui.Column().Key("rl-hooks-panel").Selectable().Style(
					s.Width(modalResponsiveWidth(c, 640)),
					s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 580, 24)),
					s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_rl_hooks_modal_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)

				panel.Children(func() {
					// Header.
					ui.Row().Style(s.Padding(12, 16), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
						ui.Icon(uikit.IconLink).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(i18n.T("t_rl_hooks_modal_title")).Style(
							s.FontSize(p.FS(14)),
							s.FontWeight(s.Weight(p.FW(700))),
							s.TextColor(p.Text),
							s.Grow(1),
						)
						uikit.RenderIconButton(p, "rl-hooks-close", uikit.IconClose, i18n.T("t_rl_btn_close"), false, func() {
							m.closeHooksModal()
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider), s.NoShrink(true))

					// Compact hint strip.
					ui.Row().Style(
						s.Width(s.Fill),
						s.Padding(8, 16),
						s.Background(p.SurfaceSub.Alpha(0.55)),
						s.BorderColor(p.Divider),
						s.BorderWidth(0, 0, 1, 0),
						s.Align(s.Center),
						s.Gap(8),
						s.NoShrink(true),
					).Children(func() {
						ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(i18n.T("t_rl_hooks_modal_hint")).Style(
							s.FontSize(p.FS(11.5)),
							s.TextColor(p.TextSecondary),
							s.Grow(1),
						)
					})

					// Scrollable environments list.
					sv := ui.ScrollView().Key("rl-hooks-scroll").Style(
						s.Width(s.Fill),
						s.Grow(1),
						s.MinHeight(0),
					)
					uikit.AttachResponsiveWheelScroll(sv, nil)
					sv.Children(func() {
						ui.DynamicOn(func() hooksModalBodyKey {
							m.modalRev.Track()
							m.railRev.Track()
							var (
								rev    uint64
								envCnt int
							)
							if eng := m.eng(); eng != nil {
								rev = eng.StructRevision()
								envCnt = len(eng.Environments())
							}
							return hooksModalBodyKey{
								rev:       rev,
								loading:   m.hooksModal.loading,
								busyEnvID: m.hooksModal.busyEnvID,
								errMsg:    m.hooksModal.errMsg,
								serial:    m.hooksModal.serial,
								envCount:  envCnt,
								locale:    i18n.Active(),
							}
						}, func(k hooksModalBodyKey) {
							eng := m.eng()
							var envs []envscan.Environment
							if eng != nil {
								envs = eng.Environments()
							}
							statusByEnv := make(map[string]agentrpc.HookInstallStatus, len(m.hooksModal.statuses))
							for _, st := range m.hooksModal.statuses {
								statusByEnv[strings.ToLower(st.EnvID)] = st
							}

							ui.Column().Style(s.Width(s.Fill), s.Padding(12, 16), s.Gap(9)).Children(func() {
								if k.errMsg != "" {
									ui.Row().Style(
										s.Width(s.Fill),
										s.Padding(7, 10),
										s.Radius(7),
										s.Background(p.DangerSoft),
										s.BorderWidth(1),
										s.BorderColor(p.Danger.Alpha(0.35)),
										s.Align(s.Center),
										s.Gap(6),
									).Children(func() {
										ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Danger), s.NoShrink(true))
										ui.Text(k.errMsg).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
									})
								}

								if len(envs) == 0 {
									ui.Text(i18n.Tf("t_rl_env_summary", i18n.Args{"count": 0})).Style(
										s.FontSize(p.FS(12)),
										s.TextColor(p.TextMuted),
									)
									return
								}

								for _, env := range envs {
									curEnv := env
									st := statusByEnv[strings.ToLower(curEnv.ID)]
									anyInstalled := st.AGYInstalled || st.CodexInstalled
									bothInstalled := st.AGYInstalled && st.CodexInstalled
									isBusy := k.busyEnvID == curEnv.ID

									card := ui.Column().Key("rl-hook-env-"+curEnv.ID).Style(
										s.Width(s.Fill),
										s.Padding(10, 12),
										s.Gap(7),
									)
									uikit.StyleCard(card, p, false, false)
									card.Children(func() {
										ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
											ui.Icon(uikit.IconEnv).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
											ui.Text(displayEnvLabel(curEnv)).Style(
												s.FontSize(p.FS(12.5)),
												s.FontWeight(s.Weight(p.FW(600))),
												s.TextColor(p.Text),
											)
											renderHookStatusPill(p, "AGY", st.AGYInstalled)
											renderHookStatusPill(p, "Codex", st.CodexInstalled)
											ui.Spacer()
											if isBusy {
												uikit.RenderLoadingDots("rl-hook-busy-"+curEnv.ID, p.Accent, 3.5)
											} else {
												if bothInstalled {
													uikit.RenderPillButton(p, "rl-hook-reinst-"+curEnv.ID, uikit.IconCheck, i18n.T("t_rl_btn_install_hooks"), true, func() {
														m.installHooksForEnvAsync(curEnv)
													})
												} else {
													uikit.RenderPrimaryAction(p, "rl-hook-inst-"+curEnv.ID, uikit.IconCheck, i18n.T("t_rl_btn_install_hooks"), func() {
														m.installHooksForEnvAsync(curEnv)
													})
												}
												if anyInstalled {
													uikit.RenderDangerAction(p, "rl-hook-uninst-"+curEnv.ID, uikit.IconTrash, i18n.T("t_rl_btn_uninstall_hooks"), func() {
														m.uninstallHooksForEnvAsync(curEnv)
													})
												}
											}
										})

										if st.AGYPath != "" || st.CodexPath != "" {
											ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
												if st.AGYPath != "" {
													ui.Text("AGY: " + st.AGYPath).Style(
														s.FontSize(p.FS(10)),
														s.Font(p.Mono()),
														s.FontWeight(s.Weight(p.MonoWeight())),
														s.TextColor(p.TextMuted),
														s.SingleLine(true),
													).Direction(ui.LeftToRight)
												}
												if st.CodexPath != "" {
													ui.Text("Codex: " + st.CodexPath).Style(
														s.FontSize(p.FS(10)),
														s.Font(p.Mono()),
														s.FontWeight(s.Weight(p.MonoWeight())),
														s.TextColor(p.TextMuted),
														s.SingleLine(true),
													).Direction(ui.LeftToRight)
												}
											})
										}
									})
								}
							})
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider), s.NoShrink(true))

					// Footer.
					ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Background(p.Card), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						ui.Show(func() bool {
							m.modalRev.Track()
							return m.hooksModal.loading || m.hooksModal.busyEnvID != ""
						}, func() {
							uikit.RenderLoadingDots("rl-hooks-loading", p.Accent, 3.5)
						})
						ui.Spacer()
						uikit.RenderPillButton(p, "rl-hooks-close-btn", nil, i18n.T("t_rl_btn_close"), false, func() {
							m.closeHooksModal()
						})
					})
				})
			})
		})
	})
}

func renderHookStatusPill(p uikit.Palette, name string, installed bool) {
	if installed {
		uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, name+" · "+i18n.T("t_rl_hooks_status_on"))
		return
	}
	uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, name+" · "+i18n.T("t_rl_hooks_status_off"))
}
