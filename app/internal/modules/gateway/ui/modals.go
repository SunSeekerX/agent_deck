package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/devnet"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

// ==================== 1. 新增 / 编辑网关上游弹窗 ====================

// upstreamModalState 持有新增或编辑网关上游表单弹窗状态。
type upstreamModalState struct {
	Open             bool
	EditIndex        int // -1 表示新增
	Name             string
	Protocol         appcfg.Protocol
	BaseURL          string
	APIKey           string
	DefaultModel     string
	ModelsText       string
	PriorityText     string
	WeightText       string
	AgentScope       string
	ExtraHeadersText string
	ModelMapText     string
	ErrMsg           string
}

// OpenUpstreamModal 打开新增或编辑网关上游弹窗并完整回填全部扩展字段（含 Weight / AgentScope / ExtraHeaders / ModelMap）。
func (m *Module) OpenUpstreamModal(editIndex int) {
	upstreams := m.cfg().Gateway.Upstreams
	if editIndex >= 0 && editIndex < len(upstreams) {
		up := upstreams[editIndex]
		w := up.Weight
		if w <= 0 {
			w = 1
		}
		m.upstreamModal = upstreamModalState{
			Open:             true,
			EditIndex:        editIndex,
			Name:             up.Name,
			Protocol:         up.Protocol,
			BaseURL:          up.BaseURL,
			APIKey:           up.APIKey,
			DefaultModel:     up.DefaultModel,
			ModelsText:       strings.Join(up.Models, ", "),
			PriorityText:     strconv.Itoa(up.Priority),
			WeightText:       strconv.Itoa(w),
			AgentScope:       up.AgentScope,
			ExtraHeadersText: formatUpstreamKVLines(up.ExtraHeaders),
			ModelMapText:     formatUpstreamKVLines(up.ModelMap),
		}
		m.upstreamModalWasOpen = true
		m.upstreamModalEditIdx = editIndex
		return
	}
	m.upstreamModal = upstreamModalState{
		Open:         true,
		EditIndex:    -1,
		Protocol:     appcfg.ProtocolAnthropicMessages,
		PriorityText: strconv.Itoa(len(upstreams) + 1),
		WeightText:   "1",
	}
	m.upstreamModalWasOpen = true
	m.upstreamModalEditIdx = -1
}

// syncUpstreamModalOnOpen 兼容直接赋值打开弹窗的路径：首次打开时自动回填扩展字段与默认权重。
func (m *Module) syncUpstreamModalOnOpen() {
	if !m.upstreamModal.Open {
		m.upstreamModalWasOpen = false
		m.upstreamModalEditIdx = -2
		return
	}
	if m.upstreamModalWasOpen && m.upstreamModalEditIdx == m.upstreamModal.EditIndex {
		return
	}
	m.upstreamModalWasOpen = true
	m.upstreamModalEditIdx = m.upstreamModal.EditIndex
	idx := m.upstreamModal.EditIndex
	upstreams := m.cfg().Gateway.Upstreams
	if idx >= 0 && idx < len(upstreams) {
		up := upstreams[idx]
		if strings.TrimSpace(m.upstreamModal.WeightText) == "" {
			w := up.Weight
			if w <= 0 {
				w = 1
			}
			m.upstreamModal.WeightText = strconv.Itoa(w)
		}
		if strings.TrimSpace(m.upstreamModal.AgentScope) == "" && strings.TrimSpace(up.AgentScope) != "" {
			m.upstreamModal.AgentScope = up.AgentScope
		}
		if strings.TrimSpace(m.upstreamModal.ExtraHeadersText) == "" && len(up.ExtraHeaders) > 0 {
			m.upstreamModal.ExtraHeadersText = formatUpstreamKVLines(up.ExtraHeaders)
		}
		if strings.TrimSpace(m.upstreamModal.ModelMapText) == "" && len(up.ModelMap) > 0 {
			m.upstreamModal.ModelMapText = formatUpstreamKVLines(up.ModelMap)
		}
	} else if strings.TrimSpace(m.upstreamModal.WeightText) == "" {
		m.upstreamModal.WeightText = "1"
	}
}

func formatUpstreamKVLines(kv map[string]string) string {
	if len(kv) == 0 {
		return ""
	}
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+"="+kv[k])
	}
	return strings.Join(lines, "\n")
}

func parseUpstreamKVLines(raw string, splitComma bool) map[string]string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	normalized := strings.ReplaceAll(trimmed, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	if !strings.Contains(normalized, "\n") {
		if strings.Contains(normalized, ";") {
			normalized = strings.ReplaceAll(normalized, ";", "\n")
		} else if splitComma && strings.Contains(normalized, ",") {
			normalized = strings.ReplaceAll(normalized, ",", "\n")
		}
	}
	out := map[string]string{}
	for _, line := range strings.Split(normalized, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			k, v, ok = strings.Cut(line, ":")
		}
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cloneStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func (m *Module) renderUpstreamModal(c *ui.Context, p uikit.Palette) {
	m.syncUpstreamModalOnOpen()
	ui.Overlay(c, func() {
		ui.Box(c.Key("up-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(30).Children(func() {
			if !m.upstreamModal.Open {
				return
			}
			back := ui.Box(c.Key("up-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.upstreamModal.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_modals_upstream_title_add")
				if m.upstreamModal.EditIndex >= 0 {
					title = i18n.T("t_modals_upstream_title_edit")
				}
				panel := ui.Column(c.Key("up-panel")).Width(m.modalWidth(c, 540, 48)).MaxHeight(680).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "upm-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							m.upstreamModal.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(9).Children(func() {
							if m.upstreamModal.ErrMsg != "" {
								ui.Text(c, m.upstreamModal.ErrMsg).FontSize(p.FS(12)).TextColor(p.Danger)
							}
							uikit.RenderFieldLabel(c, p, i18n.T("t_modals_upstream_name"), "")
							uikit.RenderStyledInput(c, p, "upm-name", &m.upstreamModal.Name, i18n.T("t_modals_upstream_name_placeholder"), i18n.T("t_modals_upstream_name_aria"), false)

							ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
								ui.Text(c, i18n.T("t_modals_upstream_protocol")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
								for _, proto := range []appcfg.Protocol{
									appcfg.ProtocolAnthropicMessages,
									appcfg.ProtocolOpenAIResponses,
									appcfg.ProtocolOpenAIChat,
									appcfg.ProtocolGemini,
									appcfg.ProtocolGrokResponses,
								} {
									if uikit.RenderToggleChip(c, p, "upp-"+string(proto), protocolLabel(proto), m.upstreamModal.Protocol == proto) {
										m.upstreamModal.Protocol = proto
									}
								}
							})

							uikit.RenderFieldLabel(c, p, i18n.T("t_modals_upstream_base_url"), "")
							ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
								uikit.RenderStyledInput(c, p, "upm-url", &m.upstreamModal.BaseURL, "https://api.openai.com/v1", i18n.T("t_modals_upstream_base_url"), false)
							})
							uikit.RenderFieldLabel(c, p, i18n.T("t_modals_upstream_api_key"), "")
							ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
								uikit.RenderStyledInput(c, p, "upm-key", &m.upstreamModal.APIKey, "sk-...", i18n.T("t_modals_upstream_api_key"), true)
							})
							ui.Row(c).Gap(8).Children(func() {
								ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
									uikit.RenderFieldLabel(c, p, i18n.T("t_modals_upstream_default_model"), "")
									ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
										uikit.RenderStyledInput(c, p, "upm-model", &m.upstreamModal.DefaultModel, "gpt-5.4", i18n.T("t_modals_upstream_default_model"), false)
									})
								})
								ui.Column(c).Width(m.kvLabelWidth(84, 110)).Shrink(0).Gap(4).Children(func() {
									uikit.RenderFieldLabel(c, p, i18n.T("t_modals_upstream_priority"), i18n.T("t_modals_upstream_priority_hint"))
									ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
										uikit.RenderStyledInput(c, p, "upm-prio", &m.upstreamModal.PriorityText, "1", i18n.T("t_modals_upstream_priority"), false)
									})
								})
								ui.Column(c).Width(m.kvLabelWidth(84, 110)).Shrink(0).Gap(4).Children(func() {
									uikit.RenderFieldLabel(c, p, i18n.T("t_modals_upstream_weight"), i18n.T("t_modals_upstream_weight_hint"))
									ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
										uikit.RenderStyledInput(c, p, "upm-weight", &m.upstreamModal.WeightText, "1", i18n.T("t_modals_upstream_weight"), false)
									})
								})
							})
							uikit.RenderFieldLabel(c, p, i18n.T("t_modals_upstream_models"), i18n.T("t_modals_upstream_models_hint"))
							ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
								uikit.RenderStyledInput(c, p, "upm-models", &m.upstreamModal.ModelsText, "gpt-5.4, gpt-5-codex, o4-mini", i18n.T("t_modals_upstream_models_aria"), false)
							})

							uikit.RenderFieldLabel(c, p, i18n.T("t_modals_upstream_agent_scope"), i18n.T("t_modals_upstream_agent_scope_hint"))
							ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
								scopes := []struct{ id, label string }{
									{"", i18n.T("t_modals_upstream_scope_all")},
									{"claude", "Claude"},
									{"codex", "Codex"},
									{"gemini", "Gemini"},
									{"grokbuild", "Grok"},
									{"opencode", "OpenCode"},
								}
								for _, sc := range scopes {
									if uikit.RenderToggleChip(c, p, "upscope-"+sc.id, sc.label, strings.EqualFold(strings.TrimSpace(m.upstreamModal.AgentScope), sc.id)) {
										m.upstreamModal.AgentScope = sc.id
									}
								}
							})
							ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
								uikit.RenderStyledInput(c, p, "upm-scope", &m.upstreamModal.AgentScope, i18n.T("t_modals_upstream_agent_scope_ph"), i18n.T("t_modals_upstream_agent_scope"), false)
							})

							uikit.RenderFieldLabel(c, p, i18n.T("t_modals_upstream_model_map"), i18n.T("t_modals_upstream_model_map_hint"))
							ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
								uikit.RenderStyledInput(c, p, "upm-modelmap", &m.upstreamModal.ModelMapText, "claude-sonnet-4-5=anthropic/claude-sonnet-4.5", i18n.T("t_modals_upstream_model_map"), false)
							})

							uikit.RenderFieldLabel(c, p, i18n.T("t_modals_upstream_extra_headers"), i18n.T("t_modals_upstream_extra_headers_hint"))
							ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
								uikit.RenderStyledInput(c, p, "upm-headers", &m.upstreamModal.ExtraHeadersText, "X-Title=AgentDeck; HTTP-Referer=https://agentdeck.app", i18n.T("t_modals_upstream_extra_headers"), false)
							})
						})
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Wrap().Shrink(0).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "upm-cancel", nil, i18n.T("t_modals_action_cancel"), false) {
							m.upstreamModal.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "upm-save", uikit.IconCheck, i18n.T("t_modals_upstream_save")) {
							m.commitUpstreamModal()
						}
					})
				})
			})
		})
	})
}

func (m *Module) commitUpstreamModal() {
	name := strings.TrimSpace(m.upstreamModal.Name)
	baseURL := strings.TrimSpace(m.upstreamModal.BaseURL)
	if name == "" || baseURL == "" {
		m.upstreamModal.ErrMsg = i18n.T("t_modals_upstream_err_required")
		return
	}
	curUpstreams := m.cfg().Gateway.Upstreams
	prio, err := strconv.Atoi(strings.TrimSpace(m.upstreamModal.PriorityText))
	if err != nil || prio <= 0 {
		prio = len(curUpstreams) + 1
	}
	weight, werr := strconv.Atoi(strings.TrimSpace(m.upstreamModal.WeightText))
	if werr != nil || weight <= 0 {
		weight = 1
	}
	var models []string
	for _, part := range strings.Split(m.upstreamModal.ModelsText, ",") {
		if item := strings.TrimSpace(part); item != "" {
			models = append(models, item)
		}
	}
	agentScope := strings.TrimSpace(m.upstreamModal.AgentScope)
	extraHeaders := parseUpstreamKVLines(m.upstreamModal.ExtraHeadersText, false)
	modelMap := parseUpstreamKVLines(m.upstreamModal.ModelMapText, true)

	up := appcfg.GatewayUpstream{
		ID:           fmt.Sprintf("up_%d_%s", prio, strings.ToLower(strings.ReplaceAll(name, " ", "_"))),
		Name:         name,
		Protocol:     m.upstreamModal.Protocol,
		BaseURL:      baseURL,
		APIKey:       strings.TrimSpace(m.upstreamModal.APIKey),
		DefaultModel: strings.TrimSpace(m.upstreamModal.DefaultModel),
		Models:       models,
		ModelMap:     modelMap,
		Priority:     prio,
		Weight:       weight,
		Enabled:      true,
		AgentScope:   agentScope,
		ExtraHeaders: extraHeaders,
	}

	editIdx := m.upstreamModal.EditIndex
	hydrated := m.upstreamModalWasOpen && m.upstreamModalEditIdx == editIdx
	m.updateConfig(func(cfg *appcfg.Config) {
		if editIdx >= 0 && editIdx < len(cfg.Gateway.Upstreams) {
			orig := cfg.Gateway.Upstreams[editIdx]
			up.ID = orig.ID
			up.Enabled = orig.Enabled
			// 若调用方绕过弹窗渲染直接编辑并提交（未经过 syncUpstreamModalOnOpen 回填），自动无损保留原扩展字段
			if !hydrated {
				if strings.TrimSpace(m.upstreamModal.WeightText) == "" && orig.Weight > 0 {
					up.Weight = orig.Weight
				}
				if strings.TrimSpace(m.upstreamModal.AgentScope) == "" && orig.AgentScope != "" {
					up.AgentScope = orig.AgentScope
				}
				if strings.TrimSpace(m.upstreamModal.ExtraHeadersText) == "" && len(orig.ExtraHeaders) > 0 {
					up.ExtraHeaders = cloneStringMap(orig.ExtraHeaders)
				}
				if strings.TrimSpace(m.upstreamModal.ModelMapText) == "" && len(orig.ModelMap) > 0 {
					up.ModelMap = cloneStringMap(orig.ModelMap)
				}
			}
			cfg.Gateway.Upstreams[editIdx] = up
		} else {
			cfg.Gateway.Upstreams = append(cfg.Gateway.Upstreams, up)
		}
	})

	m.upstreamModal.Open = false
	m.upstreamModalWasOpen = false
	m.upstreamModalEditIdx = -2
	m.Reload()
	m.saveConfigAsync()
	m.toast(i18n.T("t_modals_upstream_toast_saved"), up.Name, "success")
}

// ==================== 2. OAuth 多账号池检视与管理弹窗 ====================

type oauthPoolModalState struct {
	Open        bool
	AgentFilter string // "" or "all" or specific agentID
}

// OpenOAuthPoolModal 打开显式 OAuth 账号池检视弹窗，展示各 Agent 可用池凭据并支持快速启停与冷却重置。
func (m *Module) OpenOAuthPoolModal() {
	m.ensureGatewayOAuthPoolWired()
	m.syncGatewayOAuthPoolProvider()
	m.oauthPoolModal = oauthPoolModalState{
		Open:        true,
		AgentFilter: "all",
	}
}

func (m *Module) renderOAuthPoolModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("gw-pool-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(31).Children(func() {
			if !m.oauthPoolModal.Open {
				return
			}
			back := ui.Box(c.Key("gw-pool-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.oauthPoolModal.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_gateway_pro_oauth_pool_title")
				panel := ui.Column(c.Key("gw-pool-panel")).Width(m.modalWidth(c, 580, 48)).MaxHeight(640).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					cfg := m.cfg()
					poolEnabled := cfg.Gateway.OAuthPoolEnabled
					enabledSet := make(map[string]bool, len(cfg.Gateway.OAuthPoolAgents))
					for _, id := range cfg.Gateway.OAuthPoolAgents {
						enabledSet[strings.ToLower(strings.TrimSpace(id))] = true
					}
					saved := m.savedAccounts()

					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Gap(8).Shrink(0).Children(func() {
						ui.Icon(c, uikit.IconShield).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if poolEnabled {
							uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_gateway_pro_oauth_pool_on"))
						} else {
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_gateway_pro_oauth_pool_off"))
						}
						if uikit.RenderIconButton(c, p, "gw-pool-close", uikit.IconClose, i18n.T("t_common_close"), false) {
							m.oauthPoolModal.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							ui.Text(c, i18n.T("t_gateway_pro_oauth_pool_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)

							// 主开关与冷却重置行
							ui.Row(c).FillWidth().Padding(8, 12).Gap(8).Radius(8).
								Background(p.SurfaceSub).AlignItems(ui.Center).Wrap().Children(func() {
								ui.Text(c, i18n.T("t_gateway_pro_oauth_pool_switch_a11y")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1)
								swVal := poolEnabled
								if ui.Switch(c.Key("gw-pool-modal-master"), &swVal).
									Label(i18n.T("t_gateway_pro_oauth_pool_switch_a11y")).Changed() {
									m.updateConfig(func(cf *appcfg.Config) {
										cf.Gateway.OAuthPoolEnabled = swVal
									})
									m.syncGatewayOAuthPoolProvider()
									m.Reload()
									m.saveConfigAsync()
								}
								if uikit.RenderPillButton(c, p, "gw-pool-modal-rst", uikit.IconRefresh, i18n.T("t_gateway_pro_btn_reset_pool_cooldown"), false) {
									if m.gw != nil {
										m.gw.ResetOAuthPoolCooldowns()
									}
									m.toast(i18n.T("t_gateway_pro_pool_cooldown_reset"), "", "success")
								}
							})

							// 勾选参与轮转的 Agent 芯片行
							ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
								ui.Text(c, i18n.T("t_gateway_pro_oauth_pool_agents_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
								for _, ag := range oauthPoolSupportedAgents {
									agID := ag.ID
									active := enabledSet[agID]
									if uikit.RenderToggleChip(c, p, "gw-pool-m-ag-"+agID, ag.Label, active) {
										m.toggleOAuthPoolAgent(agID)
									}
								}
							})

							// 凭据池预览（按筛选展示可提取凭据）
							ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
								if uikit.RenderToggleChip(c, p, "gw-pool-f-all", i18n.T("t_accounts_filter_all_agents"), m.oauthPoolModal.AgentFilter == "" || m.oauthPoolModal.AgentFilter == "all") {
									m.oauthPoolModal.AgentFilter = "all"
								}
								for _, ag := range oauthPoolSupportedAgents {
									agID := ag.ID
									if uikit.RenderToggleChip(c, p, "gw-pool-f-"+agID, ag.Label, m.oauthPoolModal.AgentFilter == agID) {
										m.oauthPoolModal.AgentFilter = agID
									}
								}
							})

							shown := 0
							now := time.Now().UTC()
							for _, ag := range oauthPoolSupportedAgents {
								if m.oauthPoolModal.AgentFilter != "" && m.oauthPoolModal.AgentFilter != "all" && m.oauthPoolModal.AgentFilter != ag.ID {
									continue
								}
								creds := extractOAuthPoolCredsFromAccounts(saved, ag.ID)
								for _, cr := range creds {
									shown++
									expired := false
									for _, sa := range saved {
										if sa.ID == cr.AccountID && !sa.ExpiresAt.IsZero() && now.After(sa.ExpiresAt) {
											expired = true
											break
										}
									}
									ui.Row(c.Key("gw-pool-cr-"+cr.AccountID)).FillWidth().Padding(8, 10).Gap(8).Radius(7).
										Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Wrap().Children(func() {
										uikit.RenderAgentIcon(c, p, ag.ID, 22)
										ui.Column(c).Grow(1).MinWidth(160).Gap(2).Children(func() {
											ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
												ui.Text(c, cr.Label).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
												uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, protocolLabel(cr.Protocol))
												if expired {
													uikit.RenderTinyTag(c, p, p.DangerSoft, p.Danger, i18n.T("t_accounts_status_expired"))
												} else {
													uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_accounts_status_active"))
												}
											})
											ui.Text(c, cr.BaseURL+" · "+uikit.MaskSecret(cr.Token)).
												FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).
												TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
										})
									})
								}
							}
							if shown == 0 {
								ui.Box(c).FillWidth().Padding(14, 12).Radius(8).Background(p.SurfaceSub).Children(func() {
									ui.Text(c, i18n.T("t_accounts_live_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
								})
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Shrink(0).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "gw-pool-done", nil, i18n.T("t_common_close"), false) {
							m.oauthPoolModal.Open = false
						}
					})
				})
			})
		})
	})
}

// ==================== 3. 上游模型连通性测试弹窗 ====================

type modelTestModalState struct {
	Open       bool
	UpstreamID string
	Protocol   appcfg.Protocol
	BaseURL    string
	APIKey     string
	Busy       bool
	Seq        uint64
	StatusCode int
	LatencyMs  int64
	Models     []string
	DiagMsg    string
	DiagOK     bool
}

// OpenModelTestModal 打开上游连通性与模型探测测试弹窗；upstreamID 非空时自动加载对应上游配置。
func (m *Module) OpenModelTestModal(upstreamID string) {
	st := modelTestModalState{
		Open:     true,
		Protocol: appcfg.ProtocolOpenAIResponses,
	}
	upstreams := m.cfg().Gateway.Upstreams
	var picked *appcfg.GatewayUpstream
	for i := range upstreams {
		if upstreamID != "" && upstreams[i].ID == upstreamID {
			picked = &upstreams[i]
			break
		}
	}
	if picked == nil && len(upstreams) > 0 {
		picked = &upstreams[0]
	}
	if picked != nil {
		st.UpstreamID = picked.ID
		st.Protocol = picked.Protocol
		st.BaseURL = picked.BaseURL
		st.APIKey = picked.APIKey
	}
	m.modelTestModal = st
}

func (m *Module) runModelTestAsync() {
	baseURL := strings.TrimSpace(m.modelTestModal.BaseURL)
	if baseURL == "" {
		m.modelTestModal.DiagOK = false
		m.modelTestModal.DiagMsg = i18n.T("t_modals_upstream_err_required")
		return
	}
	if m.isDemo() {
		m.modelTestModal.Busy = false
		m.modelTestModal.StatusCode = 200
		m.modelTestModal.LatencyMs = 128
		m.modelTestModal.DiagOK = true
		m.modelTestModal.DiagMsg = i18n.Tf("t_quickstart_probe_diag_ok", i18n.Args{"status": 200, "ms": 128})
		m.modelTestModal.Models = []string{"claude-sonnet-4-5-20250929", "gpt-5.4", "gemini-2.5-pro", "grok-4.7"}
		return
	}

	m.modelTestModal.Seq++
	seq := m.modelTestModal.Seq
	m.modelTestModal.Busy = true
	m.modelTestModal.DiagMsg = ""
	m.modelTestModal.Models = nil

	proto := m.modelTestModal.Protocol
	apiKey := strings.TrimSpace(m.modelTestModal.APIKey)
	client := m.probeHTTPClient
	if client == nil {
		client = &http.Client{
			Timeout:   15 * time.Second,
			Transport: devnet.WrapTransport(devnet.SourceNetCheck, http.DefaultTransport),
		}
	}

	run := func() {
		status, latMs, models, errMsg := probeUpstreamModels(context.Background(), client, proto, baseURL, apiKey)
		m.updateUI(func() {
			if m.modelTestModal.Seq != seq {
				return
			}
			m.modelTestModal.Busy = false
			m.modelTestModal.StatusCode = status
			m.modelTestModal.LatencyMs = latMs
			m.modelTestModal.Models = models
			if errMsg != "" {
				m.modelTestModal.DiagOK = false
				m.modelTestModal.DiagMsg = errMsg
				return
			}
			m.modelTestModal.DiagOK = status >= 200 && status < 300
			m.modelTestModal.DiagMsg = diagnoseProbeHTTPStatus(status, latMs)
		})
	}
	if m.disableDesktop() {
		run()
	} else {
		go run()
	}
}

func buildUpstreamModelsEndpoint(proto appcfg.Protocol, baseURL, apiKey string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if proto == appcfg.ProtocolGemini {
		target := trimmed
		if !strings.HasSuffix(target, "/v1beta") && !strings.HasSuffix(target, "/v1") {
			target += "/v1beta"
		}
		target += "/models"
		if apiKey != "" {
			sep := "?"
			if strings.Contains(target, "?") {
				sep = "&"
			}
			target += sep + "key=" + url.QueryEscape(apiKey)
		}
		return target
	}
	if strings.HasSuffix(trimmed, "/v1") || strings.HasSuffix(trimmed, "/v1beta") {
		return trimmed + "/models"
	}
	return trimmed + "/v1/models"
}

func probeUpstreamModels(ctx context.Context, client *http.Client, proto appcfg.Protocol, baseURL, apiKey string) (int, int64, []string, string) {
	endpoint := buildUpstreamModelsEndpoint(proto, baseURL, apiKey)
	reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, 0, nil, i18n.Tf("t_quickstart_probe_diag_network", i18n.Args{"msg": err.Error()})
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		switch proto {
		case appcfg.ProtocolAnthropicMessages:
			req.Header.Set("x-api-key", apiKey)
			req.Header.Set("anthropic-version", "2023-06-01")
		case appcfg.ProtocolGemini:
			// Gemini 使用 URL query key 参数
		default:
			req.Header.Set("Authorization", "Bearer "+apiKey)
		}
	}
	started := time.Now()
	resp, err := client.Do(req)
	latMs := time.Since(started).Milliseconds()
	if err != nil {
		return 0, latMs, nil, i18n.Tf("t_quickstart_probe_diag_network", i18n.Args{"msg": err.Error()})
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, latMs, nil, ""
	}
	models := parseUpstreamModelsJSON(body)
	return resp.StatusCode, latMs, models, ""
}

func parseUpstreamModelsJSON(raw []byte) []string {
	var doc struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			Name string `json:"name"`
			ID   string `json:"id"`
		} `json:"models"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		id = strings.TrimSpace(strings.TrimPrefix(id, "models/"))
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, item := range doc.Data {
		add(item.ID)
	}
	for _, item := range doc.Models {
		add(firstNonEmpty(item.ID, item.Name))
	}
	sort.Strings(out)
	return out
}

func diagnoseProbeHTTPStatus(status int, latMs int64) string {
	switch {
	case status >= 200 && status < 300:
		return i18n.Tf("t_quickstart_probe_diag_ok", i18n.Args{"status": status, "ms": latMs})
	case status == 401 || status == 403:
		return i18n.T("t_quickstart_probe_diag_auth")
	case status == 402:
		return i18n.T("t_quickstart_probe_diag_quota")
	case status == 404:
		return i18n.T("t_quickstart_probe_diag_not_found")
	case status == 429:
		return i18n.T("t_quickstart_probe_diag_rate_limit")
	default:
		return i18n.Tf("t_quickstart_probe_diag_server", i18n.Args{"status": status})
	}
}

func (m *Module) renderModelTestModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("gw-mtest-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(32).Children(func() {
			if !m.modelTestModal.Open {
				return
			}
			back := ui.Box(c.Key("gw-mtest-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.modelTestModal.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_quickstart_btn_fetch_models")
				panel := ui.Column(c.Key("gw-mtest-panel")).Width(m.modalWidth(c, 560, 48)).MaxHeight(640).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Gap(8).Shrink(0).Children(func() {
						ui.Icon(c, uikit.IconBolt).Size(15, 15).TextColor(p.Cyan).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "gw-mtest-close", uikit.IconClose, i18n.T("t_common_close"), false) {
							m.modelTestModal.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							upstreams := m.cfg().Gateway.Upstreams
							if len(upstreams) > 0 {
								ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
									for _, u := range upstreams {
										uCopy := u
										if uikit.RenderToggleChip(c, p, "gw-mtest-up-"+uCopy.ID, firstNonEmpty(uCopy.Name, uCopy.ID), m.modelTestModal.UpstreamID == uCopy.ID) {
											m.modelTestModal.UpstreamID = uCopy.ID
											m.modelTestModal.Protocol = uCopy.Protocol
											m.modelTestModal.BaseURL = uCopy.BaseURL
											m.modelTestModal.APIKey = uCopy.APIKey
											m.modelTestModal.DiagMsg = ""
											m.modelTestModal.Models = nil
										}
									}
								})
							}

							ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
								ui.Text(c, i18n.T("t_modals_upstream_protocol")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
								for _, proto := range []appcfg.Protocol{
									appcfg.ProtocolAnthropicMessages,
									appcfg.ProtocolOpenAIResponses,
									appcfg.ProtocolOpenAIChat,
									appcfg.ProtocolGemini,
									appcfg.ProtocolGrokResponses,
								} {
									if uikit.RenderToggleChip(c, p, "gw-mtest-pr-"+string(proto), protocolLabel(proto), m.modelTestModal.Protocol == proto) {
										m.modelTestModal.Protocol = proto
									}
								}
							})

							uikit.RenderFieldLabel(c, p, i18n.T("t_modals_upstream_base_url"), "")
							ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
								uikit.RenderStyledInput(c, p, "gw-mtest-url", &m.modelTestModal.BaseURL, "https://api.openai.com/v1", i18n.T("t_modals_upstream_base_url"), false)
							})

							uikit.RenderFieldLabel(c, p, i18n.T("t_modals_upstream_api_key"), "")
							ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
								uikit.RenderStyledInput(c, p, "gw-mtest-key", &m.modelTestModal.APIKey, "sk-...", i18n.T("t_modals_upstream_api_key"), true)
							})

							if m.modelTestModal.DiagMsg != "" {
								bg, fg := p.DangerSoft, p.Danger
								if m.modelTestModal.DiagOK {
									bg, fg = p.SuccessSoft, p.Success
								}
								ui.Row(c).FillWidth().Padding(8, 10).Gap(8).Radius(7).Background(bg).AlignItems(ui.Center).Children(func() {
									if m.modelTestModal.StatusCode > 0 {
										uikit.RenderBadge(c, p, fg, p.AccentText, fmt.Sprintf("HTTP %d", m.modelTestModal.StatusCode))
									}
									ui.Text(c, m.modelTestModal.DiagMsg).FontSize(p.FS(11.5)).TextColor(fg).Grow(1)
								})
							}

							if len(m.modelTestModal.Models) > 0 {
								uikit.RenderFieldLabel(c, p, i18n.T("t_modals_upstream_models"), fmt.Sprintf("%d", len(m.modelTestModal.Models)))
								ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
									limit := len(m.modelTestModal.Models)
									if limit > 30 {
										limit = 30
									}
									for _, mdl := range m.modelTestModal.Models[:limit] {
										mCopy := mdl
										if uikit.RenderPillButton(c, p, "gw-mtest-mdl-"+mCopy, uikit.IconCopy, mCopy, false) {
											m.copyToClipboard(i18n.T("t_gateway_logs_detail_model"), mCopy)
										}
									}
								})
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Wrap().Shrink(0).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "gw-mtest-cancel", nil, i18n.T("t_common_close"), false) {
							m.modelTestModal.Open = false
						}
						if !m.modelTestModal.Busy {
							if uikit.RenderPrimaryAction(c, p, "gw-mtest-run", uikit.IconBolt, i18n.T("t_quickstart_btn_fetch_models")) {
								m.runModelTestAsync()
							}
						}
					})
				})
			})
		})
	})
}
