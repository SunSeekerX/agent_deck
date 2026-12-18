package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type customConfigModalState struct {
	Open      bool
	EditIndex int // -1 means adding new entry
	Name      string
	Path      string
	Format    string // json | jsonc | toml | yaml | dotenv
	Notes     string
	ErrMsg    string
}

var customConfigFormatOptions = []string{"json", "jsonc", "toml", "yaml", "dotenv"}

// OpenCustomConfigModal 打开自定义配置文件纳管弹窗（editIndex >= 0 时直接进入对应项编辑态）。
func (m *Module) OpenCustomConfigModal(editIndex int) {
	m.customCfgModal = customConfigModalState{
		Open:      true,
		EditIndex: -1,
		Format:    "json",
	}
	if editIndex >= 0 {
		m.startEditCustomConfig(editIndex)
	}
	m.bumpModal()
}

func detectCustomConfigFormat(path string) string {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path)))
	base := strings.ToLower(filepath.Base(strings.TrimSpace(path)))
	switch {
	case ext == ".jsonc":
		return "jsonc"
	case ext == ".json":
		return "json"
	case ext == ".toml":
		return "toml"
	case ext == ".yaml" || ext == ".yml":
		return "yaml"
	case ext == ".env" || strings.HasPrefix(base, ".env"):
		return "dotenv"
	default:
		return "json"
	}
}

func (m *Module) startEditCustomConfig(idx int) {
	cfgs := m.cfg().CustomConfigs
	if idx < 0 || idx >= len(cfgs) {
		return
	}
	entry := cfgs[idx]
	cm := &m.customCfgModal
	cm.EditIndex = idx
	cm.Name = entry.Name
	cm.Path = entry.Path
	cm.Format = firstNonEmpty(strings.ToLower(strings.TrimSpace(entry.Format)), detectCustomConfigFormat(entry.Path))
	cm.Notes = entry.Notes
	cm.ErrMsg = ""
	m.bumpModal()
}

func (m *Module) resetCustomConfigForm() {
	cm := &m.customCfgModal
	cm.EditIndex = -1
	cm.Name = ""
	cm.Path = ""
	cm.Format = "json"
	cm.Notes = ""
	cm.ErrMsg = ""
	m.bumpModal()
}

func (m *Module) commitCustomConfigEntry() {
	cm := &m.customCfgModal
	name := strings.TrimSpace(cm.Name)
	pathVal := strings.TrimSpace(cm.Path)
	if name == "" || pathVal == "" {
		cm.ErrMsg = i18n.T("t_custom_cfg_err_required")
		m.bumpModal()
		return
	}
	format := strings.ToLower(strings.TrimSpace(cm.Format))
	if format == "" {
		format = detectCustomConfigFormat(pathVal)
	}
	notes := strings.TrimSpace(cm.Notes)

	updated := false
	if m.host != nil {
		m.host.UpdateConfig(func(cfg *appcfg.Config) {
			if cm.EditIndex >= 0 && cm.EditIndex < len(cfg.CustomConfigs) {
				existing := cfg.CustomConfigs[cm.EditIndex]
				existing.Name = name
				existing.Path = pathVal
				existing.Format = format
				existing.Notes = notes
				cfg.CustomConfigs[cm.EditIndex] = existing
				updated = true
				return
			}
			slug := strings.ToLower(strings.ReplaceAll(name, " ", "_"))
			entry := appcfg.CustomConfigEntry{
				ID:     fmt.Sprintf("custom_%d_%s", time.Now().Unix(), slug),
				Name:   name,
				Path:   pathVal,
				Format: format,
				Notes:  notes,
			}
			cfg.CustomConfigs = append(cfg.CustomConfigs, entry)
		})
		m.host.SaveConfigAsync()
	}

	m.RefreshAgentsAsync()
	m.resetCustomConfigForm()
	if updated {
		m.toast(i18n.T("t_custom_cfg_toast_updated"), name, "success")
	} else {
		m.toast(i18n.T("t_custom_cfg_toast_added"), name, "success")
	}
}

func (m *Module) deleteCustomConfigEntry(idx int) {
	cfgs := m.cfg().CustomConfigs
	if idx < 0 || idx >= len(cfgs) {
		return
	}
	removed := cfgs[idx]
	if m.host != nil {
		m.host.UpdateConfig(func(cfg *appcfg.Config) {
			if idx >= 0 && idx < len(cfg.CustomConfigs) {
				cfg.CustomConfigs = append(cfg.CustomConfigs[:idx], cfg.CustomConfigs[idx+1:]...)
			}
		})
		m.host.SaveConfigAsync()
	}
	cm := &m.customCfgModal
	if cm.EditIndex == idx {
		m.resetCustomConfigForm()
	} else if cm.EditIndex > idx {
		cm.EditIndex--
	}
	m.RefreshAgentsAsync()
	m.bumpModal()
	m.toast(i18n.T("t_custom_cfg_toast_deleted"), removed.Name, "info")
}

type customCfgBodyKey struct {
	modalRev    uint64
	editIndex   int
	format      string
	errMsg      string
	count       int
	privacyMask bool
}

func (m *Module) renderCustomConfigModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.customCfgModal.Open
	}, func() {
		ui.Overlay(func() {
			cm := &m.customCfgModal
			c := ui.Current()
			mask := uikit.NewDialogMaskLock("agents_custom_cfg_modal", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					cm.Open = false
				}),
			})

			back := ui.Box().Key("ccfg-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(36), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 36)

			ui.Column().Key("ccfg-center-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Padding(10, 16, 14, 16), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(37), uikit.EditorModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("ccfg-panel").Selectable().Style(s.Width(m.coreModalWidthFunc(580, 48)), s.MaxWidth(s.Percent(100)), s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 680, 24)), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_custom_cfg_modal_title"))
				styleAgentDialog(panel, p, 13)
				mask.BindPanel(panel)

					panel.Children(func() {
						// 顶部标题栏静态一次挂载
						ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Icon(uikit.IconSliders).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
							ui.Text(i18n.T("t_custom_cfg_modal_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
							uikit.RenderIconButton(p, "ccfg-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								cm.Open = false
								m.bumpModal()
							})
						})

						// ScrollView 挂载在 DynamicOn 外部永不回顶
						ui.ScrollView().Key("ccfg-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.DynamicOn(func() customCfgBodyKey {
								m.modalRev.Track()
								return customCfgBodyKey{
									modalRev:  m.modalRev.Peek(),
									editIndex: cm.EditIndex,
									format:      cm.Format,
									errMsg:      cm.ErrMsg,
									count:       len(m.cfg().CustomConfigs),
									privacyMask: m.privacyMask(),
								}
							}, func(_ customCfgBodyKey) {
								customConfigs := m.cfg().CustomConfigs
								ui.Column().Style(s.Padding(14, 16), s.Gap(12)).Children(func() {
									ui.Column().Style(s.Width(s.Fill), s.Padding(11, 13), s.Gap(8), s.Radius(9), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
										formTitle := i18n.T("t_custom_cfg_form_add")
										submitLbl := i18n.T("t_custom_cfg_btn_add")
										submitIco := uikit.IconPlus
										if cm.EditIndex >= 0 {
											formTitle = i18n.T("t_custom_cfg_form_edit")
											submitLbl = i18n.T("t_custom_cfg_btn_update")
											submitIco = uikit.IconCheck
										}

										ui.Text(formTitle).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

										if cm.ErrMsg != "" {
											ui.Text(cm.ErrMsg).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
										}

										uikit.RenderFieldLabel(p, i18n.T("t_custom_cfg_field_name"), "")
										uikit.RenderStyledInput(p, "ccfg-name", &cm.Name, i18n.T("t_custom_cfg_name_ph"), i18n.T("t_custom_cfg_field_name"), false)

										uikit.RenderFieldLabel(p, i18n.T("t_custom_cfg_field_path"), "")
										ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
											ui.Column().Style(s.Grow(1), s.MinWidth(0)).Direction(ui.LeftToRight).Children(func() {
												uikit.RenderStyledInputDynamicPassword(p, "ccfg-path", &cm.Path, i18n.T("t_custom_cfg_path_ph"), i18n.T("t_custom_cfg_field_path"), func() bool {
													m.modalRev.Track()
													return m.privacyMask() && privacy.MaskPath(cm.Path) != cm.Path
												})
											})
											uikit.RenderPillButton(p, "ccfg-browse", uikit.IconFolder, i18n.T("t_custom_cfg_btn_browse"), false, func() {
												if m.isDemo() || m.disableDesktop() {
													uikit.MarkScopedUpdate()
													return
												}
												pickTitle := i18n.T("t_custom_cfg_dialog_pick_title")
												var parent *mygo.Window
												if m.host != nil {
													parent = m.host.Window()
												}
												go func() {
													paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
														Parent: parent,
														Title:  pickTitle,
													})
													if err == nil && len(paths) > 0 {
														picked := paths[0]
														m.updateUI(func() {
															m.customCfgModal.Path = picked
															m.customCfgModal.Format = detectCustomConfigFormat(picked)
															if strings.TrimSpace(m.customCfgModal.Name) == "" {
																m.customCfgModal.Name = filepath.Base(picked)
															}
															m.bumpModal()
														})
													}
												}()
												uikit.MarkScopedUpdate()
											})
										})

										ui.Row().Style(s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {
											ui.Text(i18n.T("t_custom_cfg_field_format")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
											for _, fmtOpt := range customConfigFormatOptions {
												opt := fmtOpt
												uikit.RenderToggleChip(p, "ccfg-fmt-"+opt, strings.ToUpper(opt), strings.EqualFold(cm.Format, opt), func() {
													cm.Format = opt
													m.bumpModal()
												})
											}
										})

										uikit.RenderFieldLabel(p, i18n.T("t_custom_cfg_field_notes"), "")
										uikit.RenderStyledInput(p, "ccfg-notes", &cm.Notes, i18n.T("t_custom_cfg_notes_ph"), i18n.T("t_custom_cfg_field_notes"), false)

										ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
											uikit.RenderPrimaryAction(p, "ccfg-submit", submitIco, submitLbl, func() {
												m.commitCustomConfigEntry()
											})

											if cm.EditIndex >= 0 {
												uikit.RenderPillButton(p, "ccfg-cancel-edit", uikit.IconClose, i18n.T("t_modals_action_cancel"), false, func() {
													m.resetCustomConfigForm()
												})
											}
										})
									})

									ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
										ui.Text(i18n.T("t_custom_cfg_list_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
										uikit.RenderBadge(p, p.AccentSoft, p.Accent, fmt.Sprintf("%d", len(customConfigs)))
									})

									if len(customConfigs) == 0 {
										ui.Text(i18n.T("t_custom_cfg_list_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
									} else {
										ui.Column().Style(s.Gap(6)).Children(func() {
											for idx, item := range customConfigs {
												iCopy := idx
												itCopy := item
												editing := cm.EditIndex == iCopy
												rowBg := p.Card
												rowBorder := p.Border
												if editing {
													rowBg = p.AccentSoft
													rowBorder = p.AccentBorder
												}

												ui.Row().Key(fmt.Sprintf("ccfg-row-%d-%s", iCopy, itCopy.ID)).Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Radius(8), s.Align(s.Center), s.Background(rowBg), s.BorderWidth(1), s.BorderColor(rowBorder)).Children(func() {
													ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
														ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
															ui.Text(itCopy.Name).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
															uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, strings.ToUpper(firstNonEmpty(itCopy.Format, "json")))
														})

														ui.Text(m.maskPath(itCopy.Path)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
														if itCopy.Notes != "" {
															ui.Text(m.maskFreeText(itCopy.Notes)).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary), s.SingleLine(true))
														}
													})
													uikit.RenderPillButton(p, fmt.Sprintf("ccfg-ed-%d", iCopy), uikit.IconEdit, i18n.T("t_custom_cfg_btn_edit"), editing, func() {
														m.startEditCustomConfig(iCopy)
													})

													uikit.RenderPillButton(p, fmt.Sprintf("ccfg-del-%d", iCopy), uikit.IconTrash, i18n.T("t_custom_cfg_btn_delete"), false, func() {
														m.deleteCustomConfigEntry(iCopy)
													})
												})
											}
										})
									}
								})
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.NoShrink(true)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "ccfg-done", uikit.IconCheck, i18n.T("t_modals_action_close"), false, func() {
								cm.Open = false
								m.bumpModal()
							})
						})
					})
			})
		})
	})
}
