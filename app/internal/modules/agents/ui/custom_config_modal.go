package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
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
}

func (m *Module) resetCustomConfigForm() {
	cm := &m.customCfgModal
	cm.EditIndex = -1
	cm.Name = ""
	cm.Path = ""
	cm.Format = "json"
	cm.Notes = ""
	cm.ErrMsg = ""
}

func (m *Module) commitCustomConfigEntry() {
	cm := &m.customCfgModal
	name := strings.TrimSpace(cm.Name)
	pathVal := strings.TrimSpace(cm.Path)
	if name == "" || pathVal == "" {
		cm.ErrMsg = i18n.T("t_custom_cfg_err_required")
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
	m.toast(i18n.T("t_custom_cfg_toast_deleted"), removed.Name, "info")
}

func (m *Module) renderCustomConfigModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("custom-cfg-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			if !m.customCfgModal.Open {
				return
			}
			cm := &m.customCfgModal
			back := ui.Box(c.Key("ccfg-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				cm.Open = false
			}

			customConfigs := m.cfg().CustomConfigs
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("ccfg-panel")).Selectable().Width(m.coreModalWidth(c, 580, 48)).MaxHeight(680).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_custom_cfg_modal_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
						ui.Icon(c, uikit.IconSliders).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_custom_cfg_modal_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "ccfg-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							cm.Open = false
						}
					})

					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(12).Children(func() {
							ui.Column(c).FillWidth().Padding(11, 13).Gap(8).Radius(9).
								Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
								formTitle := i18n.T("t_custom_cfg_form_add")
								submitLbl := i18n.T("t_custom_cfg_btn_add")
								submitIco := uikit.IconPlus
								if cm.EditIndex >= 0 {
									formTitle = i18n.T("t_custom_cfg_form_edit")
									submitLbl = i18n.T("t_custom_cfg_btn_update")
									submitIco = uikit.IconCheck
								}
								ui.Text(c, formTitle).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
								if cm.ErrMsg != "" {
									ui.Text(c, cm.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
								}

								uikit.RenderFieldLabel(c, p, i18n.T("t_custom_cfg_field_name"), "")
								uikit.RenderStyledInput(c, p, "ccfg-name", &cm.Name, i18n.T("t_custom_cfg_name_ph"), i18n.T("t_custom_cfg_field_name"), false)

								uikit.RenderFieldLabel(c, p, i18n.T("t_custom_cfg_field_path"), "")
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Column(c).Grow(1).MinWidth(0).Direction(ui.LeftToRight).Children(func() {
										uikit.RenderStyledInput(c, p, "ccfg-path", &cm.Path, i18n.T("t_custom_cfg_path_ph"), i18n.T("t_custom_cfg_field_path"), false)
									})
									if uikit.RenderPillButton(c, p, "ccfg-browse", uikit.IconFolder, i18n.T("t_custom_cfg_btn_browse"), false) && !m.isDemo() && !m.disableDesktop() {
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
												})
											}
										}()
									}
								})

								ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
									ui.Text(c, i18n.T("t_custom_cfg_field_format")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
									for _, fmtOpt := range customConfigFormatOptions {
										if uikit.RenderToggleChip(c, p, "ccfg-fmt-"+fmtOpt, strings.ToUpper(fmtOpt), strings.EqualFold(cm.Format, fmtOpt)) {
											cm.Format = fmtOpt
										}
									}
								})

								uikit.RenderFieldLabel(c, p, i18n.T("t_custom_cfg_field_notes"), "")
								uikit.RenderStyledInput(c, p, "ccfg-notes", &cm.Notes, i18n.T("t_custom_cfg_notes_ph"), i18n.T("t_custom_cfg_field_notes"), false)

								ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
									if uikit.RenderPrimaryAction(c, p, "ccfg-submit", submitIco, submitLbl) {
										m.commitCustomConfigEntry()
									}
									if cm.EditIndex >= 0 {
										if uikit.RenderPillButton(c, p, "ccfg-cancel-edit", uikit.IconClose, i18n.T("t_modals_action_cancel"), false) {
											m.resetCustomConfigForm()
										}
									}
								})
							})

							ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Text(c, i18n.T("t_custom_cfg_list_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
								uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, fmt.Sprintf("%d", len(customConfigs)))
							})
							if len(customConfigs) == 0 {
								ui.Text(c, i18n.T("t_custom_cfg_list_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
							} else {
								ui.Column(c).Gap(6).Children(func() {
									deleteIdx := -1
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
										ui.Row(c.Key(fmt.Sprintf("ccfg-row-%d-%s", iCopy, itCopy.ID))).FillWidth().Padding(8, 10).Gap(8).Radius(8).
											AlignItems(ui.Center).Background(rowBg).Border(1, rowBorder).Children(func() {
											ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
												ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
													ui.Text(c, itCopy.Name).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
													uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, strings.ToUpper(firstNonEmpty(itCopy.Format, "json")))
												})
												ui.Text(c, itCopy.Path).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
												if itCopy.Notes != "" {
													ui.Text(c, itCopy.Notes).FontSize(p.FS(10.5)).TextColor(p.TextSecondary).SingleLine()
												}
											})
											if uikit.RenderPillButton(c, p, fmt.Sprintf("ccfg-ed-%d", iCopy), uikit.IconEdit, i18n.T("t_custom_cfg_btn_edit"), editing) {
												m.startEditCustomConfig(iCopy)
											}
											if uikit.RenderPillButton(c, p, fmt.Sprintf("ccfg-del-%d", iCopy), uikit.IconTrash, i18n.T("t_custom_cfg_btn_delete"), false) {
												deleteIdx = iCopy
											}
										})
									}
									if deleteIdx >= 0 {
										m.deleteCustomConfigEntry(deleteIdx)
									}
								})
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Shrink(0).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "ccfg-done", uikit.IconCheck, i18n.T("t_modals_action_close"), false) {
							cm.Open = false
						}
					})
				})
			})
		})
	})
}
