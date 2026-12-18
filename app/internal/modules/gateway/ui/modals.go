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
	"agent_deck/internal/kit/privacy"
	s "github.com/egoist/mygo/style"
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
		m.upstreamModalOpenSeq++
		m.modalRev.Bump()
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
	m.upstreamModalOpenSeq++
	m.modalRev.Bump()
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

type upstreamModalKey struct {
	open    bool
	editIdx int
	seq     uint64
	locale  string
}

type upstreamModalOptsKey struct {
	errMsg   string
	protocol appcfg.Protocol
	scope    string
	locale   string
}

func (m *Module) renderUpstreamModal(p uikit.Palette) {
	ui.DynamicOn(func() upstreamModalKey {
		m.modalRev.Track()
		if !m.upstreamModal.Open {
			return upstreamModalKey{}
		}
		return upstreamModalKey{
			open:    true,
			editIdx: m.upstreamModal.EditIndex,
			seq:     m.upstreamModalOpenSeq,
			locale:  i18n.Active(),
		}
	}, func(mk upstreamModalKey) {
		if !mk.open {
			return
		}
		m.syncUpstreamModalOnOpen()
		closeModal := func() {
			m.upstreamModal.Open = false
			m.upstreamModalWasOpen = false
			m.upstreamModalEditIdx = -2
			m.modalRev.Bump()
		}
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("gateway_upstream_modal", uikit.DialogMaskLockOptions{
				OnClose: closeModal,
			})
			back := ui.Box().Key("up-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(30)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 30)
			ui.Column().Key("up-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(31), uikit.ModalMotion).PassThrough(true).Children(func() {
				title := i18n.T("t_modals_upstream_title_add")
				if mk.editIdx >= 0 {
					title = i18n.T("t_modals_upstream_title_edit")
				}

				panel := ui.Column().Key("up-panel").Selectable().Style(s.Width(func() float32 { return m.modalWidth(540, 48) }), s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 680, 16)), s.Overflow(s.Clip)).
					Modal().Role(ui.RoleDialog).Label(title)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
					panel.Children(func() {
						ui.Row().Style(s.Padding(12, 16), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
							uikit.RenderIconButton(p, "upm-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, closeModal)
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						// ScrollView 与所有表单输入框永久挂载在细粒度 DynamicOn 外部
						ui.ScrollView().Key("gw-upm-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.Column().Style(s.Padding(14, 16), s.Gap(9)).Children(func() {
								ui.Show(func() bool {
									m.modalRev.Track()
									return m.upstreamModal.ErrMsg != ""
								}, func() {
									ui.Text(func() string {
										m.modalRev.Track()
										return m.upstreamModal.ErrMsg
									}).Style(s.FontSize(p.FS(12)), s.TextColor(p.Danger))
								})

								uikit.RenderFieldLabel(p, i18n.T("t_modals_upstream_name"), "")
								uikit.RenderStyledInputDynamicPassword(p, "upm-name", &m.upstreamModal.Name, i18n.T("t_modals_upstream_name_placeholder"), i18n.T("t_modals_upstream_name_aria"), func() bool {
									m.modalRev.Track()
									return m.privacyMask() && privacy.MaskFreeText(m.upstreamModal.Name) != m.upstreamModal.Name
								})

								ui.DynamicOn(func() upstreamModalOptsKey {
									m.modalRev.Track()
									return upstreamModalOptsKey{protocol: m.upstreamModal.Protocol, locale: i18n.Active()}
								}, func(ok upstreamModalOptsKey) {
									ui.Row().Style(s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {
										ui.Text(i18n.T("t_modals_upstream_protocol")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
										for _, proto := range []appcfg.Protocol{
											appcfg.ProtocolAnthropicMessages,
											appcfg.ProtocolOpenAIResponses,
											appcfg.ProtocolOpenAIChat,
											appcfg.ProtocolGemini,
											appcfg.ProtocolGrokResponses,
										} {
											pr := proto
											uikit.RenderToggleChip(p, "upp-"+string(pr), protocolLabel(pr), ok.protocol == pr, func() {
												m.upstreamModal.Protocol = pr
												m.modalRev.Bump()
											})
										}
									})
								})

								uikit.RenderFieldLabel(p, i18n.T("t_modals_upstream_base_url"), "")
								ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
									uikit.RenderStyledInputDynamicPassword(p, "upm-url", &m.upstreamModal.BaseURL, "https://api.openai.com/v1", i18n.T("t_modals_upstream_base_url"), func() bool {
										m.modalRev.Track()
										return m.privacyMask() && privacy.IsPrivateEndpoint(m.upstreamModal.BaseURL)
									})
								})
								uikit.RenderFieldLabel(p, i18n.T("t_modals_upstream_api_key"), "")
								ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
									uikit.RenderStyledInput(p, "upm-key", &m.upstreamModal.APIKey, "sk-...", i18n.T("t_modals_upstream_api_key"), true)
								})
								ui.Row().Style(s.Gap(8)).Children(func() {
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_modals_upstream_default_model"), "")
										ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
											uikit.RenderStyledInput(p, "upm-model", &m.upstreamModal.DefaultModel, "gpt-5.4", i18n.T("t_modals_upstream_default_model"), false)
										})
									})
									ui.Column().Style(s.Width(m.kvLabelWidth(84, 110)), s.NoShrink(true), s.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_modals_upstream_priority"), i18n.T("t_modals_upstream_priority_hint"))
										ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
											uikit.RenderStyledInput(p, "upm-prio", &m.upstreamModal.PriorityText, "1", i18n.T("t_modals_upstream_priority"), false)
										})
									})
									ui.Column().Style(s.Width(m.kvLabelWidth(84, 110)), s.NoShrink(true), s.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_modals_upstream_weight"), i18n.T("t_modals_upstream_weight_hint"))
										ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
											uikit.RenderStyledInput(p, "upm-weight", &m.upstreamModal.WeightText, "1", i18n.T("t_modals_upstream_weight"), false)
										})
									})
								})
								uikit.RenderFieldLabel(p, i18n.T("t_modals_upstream_models"), i18n.T("t_modals_upstream_models_hint"))
								ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
									uikit.RenderStyledInput(p, "upm-models", &m.upstreamModal.ModelsText, "gpt-5.4, gpt-5-codex, o4-mini", i18n.T("t_modals_upstream_models_aria"), false)
								})

								uikit.RenderFieldLabel(p, i18n.T("t_modals_upstream_agent_scope"), i18n.T("t_modals_upstream_agent_scope_hint"))
								scopeSig := uikit.BindString(&m.upstreamModal.AgentScope)
								ui.DynamicOn(func() upstreamModalOptsKey {
									m.modalRev.Track()
									return upstreamModalOptsKey{scope: strings.TrimSpace(scopeSig.Get()), locale: i18n.Active()}
								}, func(ok upstreamModalOptsKey) {
									ui.Row().Style(s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {
										scopes := []struct{ id, label string }{
											{"", i18n.T("t_modals_upstream_scope_all")},
											{"claude", "Claude"},
											{"codex", "Codex"},
											{"gemini", "Gemini"},
											{"grokbuild", "Grok"},
											{"opencode", "OpenCode"},
										}
										for _, sc := range scopes {
											scID := sc.id
											uikit.RenderToggleChip(p, "upscope-"+scID, sc.label, strings.EqualFold(ok.scope, scID), func() {
												m.upstreamModal.AgentScope = scID
												scopeSig.Set(scID)
												m.modalRev.Bump()
											})
										}
									})
								})
								ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
									box := ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 9), s.Radius(p.ControlRadius), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center))
									box.Children(func() {
										ui.TextInputBase(scopeSig).
											Placeholder(i18n.T("t_modals_upstream_agent_scope_ph")).Key("upm-scope").
											Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
											Label(i18n.T("t_modals_upstream_agent_scope"))
									})
								})

								uikit.RenderFieldLabel(p, i18n.T("t_modals_upstream_model_map"), i18n.T("t_modals_upstream_model_map_hint"))
								ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
									uikit.RenderStyledInput(p, "upm-modelmap", &m.upstreamModal.ModelMapText, "claude-sonnet-4-5=anthropic/claude-sonnet-4.5", i18n.T("t_modals_upstream_model_map"), false)
								})

								uikit.RenderFieldLabel(p, i18n.T("t_modals_upstream_extra_headers"), i18n.T("t_modals_upstream_extra_headers_hint"))
								ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
									uikit.RenderStyledInputDynamicPassword(p, "upm-headers", &m.upstreamModal.ExtraHeadersText, "X-Title=AgentDeck; HTTP-Referer=https://agentdeck.app", i18n.T("t_modals_upstream_extra_headers"), func() bool {
										m.modalRev.Track()
										return m.privacyMask() && strings.TrimSpace(m.upstreamModal.ExtraHeadersText) != ""
									})
								})
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Wrap(true), s.NoShrink(true)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "upm-cancel", nil, i18n.T("t_modals_action_cancel"), false, closeModal)
							uikit.RenderPrimaryAction(p, "upm-save", uikit.IconCheck, i18n.T("t_modals_upstream_save"), func() {
								m.commitUpstreamModal()
							})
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
		m.modalRev.Bump()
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
	m.modalRev.Bump()
	m.listRev.Bump()
	m.toast(i18n.T("t_modals_upstream_toast_saved"), m.maskFreeText(up.Name), "success")
}

// ==================== 2. OAuth 多账号池检视与管理弹窗 ====================

type oauthPoolModalState struct {
	Open        bool
	AgentFilter string // "" or "all" or specific agentID
}

type oauthPoolModalKey struct {
	rev         uint64
	poolEnabled bool
	agentCnt    int
	filter      string
	cacheRev    uint64
	locale      string
	privacyMask bool
}

// OpenOAuthPoolModal 打开显式 OAuth 账号池检视弹窗，展示各 Agent 可用池凭据并支持快速启停与冷却重置。
func (m *Module) OpenOAuthPoolModal() {
	m.ensureGatewayOAuthPoolWired()
	m.syncGatewayOAuthPoolProvider()
	m.oauthPoolModal = oauthPoolModalState{
		Open:        true,
		AgentFilter: "all",
	}
	m.modalRev.Bump()
}

func (m *Module) renderOAuthPoolModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.oauthPoolModal.Open
	}, func() {
		poolKey := func() oauthPoolModalKey {
			m.modalRev.Track()
			m.listRev.Track()
			cfg := m.cfg()
			return oauthPoolModalKey{
				rev:         m.modalRev.Peek(),
				poolEnabled: cfg.Gateway.OAuthPoolEnabled,
				agentCnt:    len(cfg.Gateway.OAuthPoolAgents),
				filter:      m.oauthPoolModal.AgentFilter,
				cacheRev:    m.oauthPoolCacheRev.Load(),
				locale:      i18n.Active(),
				privacyMask: m.privacyMask(),
			}
		}
		closePool := func() {
			m.oauthPoolModal.Open = false
			m.modalRev.Bump()
		}

		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("gateway_oauth_pool_modal", uikit.DialogMaskLockOptions{
				OnClose: closePool,
			})
			back := ui.Box().Key("gw-pool-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(31)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 31)
			ui.Column().Key("gw-pool-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(32), uikit.ModalMotion).PassThrough(true).Children(func() {
				title := i18n.T("t_gateway_pro_oauth_pool_title")

				panel := ui.Column().Key("gw-pool-panel").Selectable().Style(s.Width(func() float32 { return m.modalWidth(580, 48) }), s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 640, 16)), s.Overflow(s.Clip)).
					Modal().Role(ui.RoleDialog).Label(title)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
					panel.Children(func() {
						ui.Row().Style(s.Padding(12, 16), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
							ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
							ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
							ui.DynamicOn(poolKey, func(pk oauthPoolModalKey) {
								if pk.poolEnabled {
									uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_gateway_pro_oauth_pool_on"))
								} else {
									uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_gateway_pro_oauth_pool_off"))
								}
								uikit.RenderPrivacyToggleButton(p, "gw-pool-privacy", pk.privacyMask, true, func() {
									m.togglePrivacyMask()
								})
							})
							uikit.RenderIconButton(p, "gw-pool-close", uikit.IconClose, i18n.T("t_common_close"), false, closePool)
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

						// ScrollView 永久挂载在 DynamicOn 外部
						ui.ScrollView().Key("gw-pool-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
								ui.DynamicOn(poolKey, func(pk oauthPoolModalKey) {
									cfg := m.cfg()
									poolEnabled := cfg.Gateway.OAuthPoolEnabled
									enabledSet := make(map[string]bool, len(cfg.Gateway.OAuthPoolAgents))
									for _, id := range cfg.Gateway.OAuthPoolAgents {
										enabledSet[strings.ToLower(strings.TrimSpace(id))] = true
									}
									cachedPool := m.oauthPoolCache.Load()
									if cachedPool == nil {
										cachedPool = m.refreshOAuthPoolCache()
									}

									ui.Text(i18n.T("t_gateway_pro_oauth_pool_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))

									ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Radius(8), s.Background(p.SurfaceSub), s.Align(s.Center), s.Wrap(true)).Children(func() {
										ui.Text(i18n.T("t_gateway_pro_oauth_pool_switch_a11y")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1))
										swVal := poolEnabled
										swSig := uikit.BindBool(&swVal, func(v bool) {
											m.updateConfig(func(cf *appcfg.Config) {
												cf.Gateway.OAuthPoolEnabled = v
											})
											m.syncGatewayOAuthPoolProvider()
											m.Reload()
											m.saveConfigAsync()
											m.modalRev.Bump()
											m.listRev.Bump()
										})
										ui.Switch(swSig, "").Key("gw-pool-modal-master").
											Label(i18n.T("t_gateway_pro_oauth_pool_switch_a11y"))
										uikit.RenderPillButton(p, "gw-pool-modal-rst", uikit.IconRefresh, i18n.T("t_gateway_pro_btn_reset_pool_cooldown"), false, func() {
											if m.gw != nil {
												m.gw.ResetOAuthPoolCooldowns()
											}
											m.toast(i18n.T("t_gateway_pro_pool_cooldown_reset"), "", "success")
										})
									})

									ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
										ui.Text(i18n.T("t_gateway_pro_oauth_pool_agents_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))
										for _, ag := range oauthPoolSupportedAgents {
											agID := ag.ID
											active := enabledSet[agID]
											uikit.RenderToggleChip(p, "gw-pool-m-ag-"+agID, ag.Label, active, func() {
												m.toggleOAuthPoolAgent(agID)
											})
										}
									})

									ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
										uikit.RenderToggleChip(p, "gw-pool-f-all", i18n.T("t_accounts_filter_all_agents"), pk.filter == "" || pk.filter == "all", func() {
											m.oauthPoolModal.AgentFilter = "all"
											m.modalRev.Bump()
										})
										for _, ag := range oauthPoolSupportedAgents {
											agID := ag.ID
											uikit.RenderToggleChip(p, "gw-pool-f-"+agID, ag.Label, pk.filter == agID, func() {
												m.oauthPoolModal.AgentFilter = agID
												m.modalRev.Bump()
											})
										}
									})

									shown := 0
									now := time.Now().UTC()
									renderPoolEntry := func(agentID string, entry cachedOAuthCred, expired bool) {
										cr := entry.cred
										shown++
										ui.Row().Key("gw-pool-cr-"+cr.AccountID).Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Radius(7), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.Wrap(true)).Children(func() {
											uikit.RenderAgentIcon(p, agentID, 22)
											ui.Column().Style(s.Grow(1), s.MinWidth(160), s.Gap(2)).Children(func() {
												ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
													ui.Text(m.maskPoolLabel(cr.Label)).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
													uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, protocolLabel(cr.Protocol))
													if expired {
														uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_accounts_status_expired"))
													} else {
														uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_accounts_status_active"))
													}
												})
												ui.Text(m.maskEndpoint(cr.BaseURL)+" · "+privacy.MaskSecret(cr.Token, m.privacyMask())).
													Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
											})
										})
									}
									for _, ag := range oauthPoolSupportedAgents {
										if pk.filter != "" && pk.filter != "all" && pk.filter != ag.ID {
											continue
										}
										var entries []cachedOAuthCred
										if cachedPool != nil {
											entries = (*cachedPool)[ag.ID]
										}
										for _, entry := range entries {
											if entry.expiresAt.IsZero() || !now.After(entry.expiresAt) {
												renderPoolEntry(ag.ID, entry, false)
											}
										}
										for _, entry := range entries {
											if !entry.expiresAt.IsZero() && now.After(entry.expiresAt) {
												renderPoolEntry(ag.ID, entry, true)
											}
										}
									}
									if shown == 0 {
										ui.Box().Style(s.Width(s.Fill), s.Padding(14, 12), s.Radius(8), s.Background(p.SurfaceSub)).Children(func() {
											ui.Text(i18n.T("t_accounts_live_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
										})
									}
								})
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.NoShrink(true)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "gw-pool-done", nil, i18n.T("t_common_close"), false, closePool)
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
	m.modelTestSyncSeq++
	m.modalRev.Bump()
}

func (m *Module) runModelTestAsync() {
	baseURL := strings.TrimSpace(m.modelTestModal.BaseURL)
	if baseURL == "" {
		m.modelTestModal.DiagOK = false
		m.modelTestModal.DiagMsg = i18n.T("t_modals_upstream_err_required")
		m.modalRev.Bump()
		return
	}
	if m.isDemo() {
		m.modelTestModal.Busy = false
		m.modelTestModal.StatusCode = 200
		m.modelTestModal.LatencyMs = 128
		m.modelTestModal.DiagOK = true
		m.modelTestModal.DiagMsg = i18n.Tf("t_quickstart_probe_diag_ok", i18n.Args{"status": 200, "ms": 128})
		m.modelTestModal.Models = []string{"claude-sonnet-4-5-20250929", "gpt-5.4", "gemini-2.5-pro", "grok-4.7"}
		m.modalRev.Bump()
		return
	}

	m.modelTestModal.Seq++
	seq := m.modelTestModal.Seq
	m.modelTestModal.Busy = true
	m.modelTestModal.DiagMsg = ""
	m.modelTestModal.Models = nil
	m.modalRev.Bump()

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
		return 0, 0, nil, i18n.Tf("t_quickstart_probe_diag_network", i18n.Args{"msg": privacy.MaskFreeText(err.Error())})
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
		return 0, latMs, nil, i18n.Tf("t_quickstart_probe_diag_network", i18n.Args{"msg": privacy.MaskFreeText(err.Error())})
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

type modelTestOptsKey struct {
	upstreamID  string
	protocol    appcfg.Protocol
	upstreamCnt int
	locale      string
	privacyMask bool
}

type modelTestResKey struct {
	rev         uint64
	busy        bool
	status      int
	diagOK      bool
	diagMsg     string
	modelCnt    int
	locale      string
	privacyMask bool
}

func (m *Module) renderModelTestModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.modelTestModal.Open
	}, func() {
		closeTest := func() {
			m.modelTestModal.Open = false
			m.modalRev.Bump()
		}
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("gateway_model_test_modal", uikit.DialogMaskLockOptions{
				OnClose: closeTest,
				Busy: func() bool {
					m.modalRev.Track()
					return m.modelTestModal.Busy
				},
			})
			back := ui.Box().Key("gw-mtest-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(32)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 32)
			ui.Column().Key("gw-mtest-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(33), uikit.ModalMotion).PassThrough(true).Children(func() {
				title := i18n.T("t_quickstart_btn_fetch_models")

				panel := ui.Column().Key("gw-mtest-panel").Selectable().Style(s.Width(func() float32 { return m.modalWidth(560, 48) }), s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 640, 16)), s.Overflow(s.Clip)).
					Modal().Role(ui.RoleDialog).Label(title)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
					panel.Children(func() {
						ui.Row().Style(s.Padding(12, 16), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
							ui.Icon(uikit.IconBolt).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Cyan), s.NoShrink(true))
							ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
							uikit.RenderIconButton(p, "gw-mtest-close", uikit.IconClose, i18n.T("t_common_close"), false, closeTest)
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

						// ScrollView 永久挂载在 DynamicOn 外部
						ui.ScrollView().Key("gw-mtest-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
								ui.DynamicOn(func() modelTestOptsKey {
									m.modalRev.Track()
									m.listRev.Track()
									return modelTestOptsKey{
										upstreamID:  m.modelTestModal.UpstreamID,
										protocol:    m.modelTestModal.Protocol,
										upstreamCnt: len(m.cfg().Gateway.Upstreams),
										locale:      i18n.Active(),
										privacyMask: m.privacyMask(),
									}
								}, func(ok modelTestOptsKey) {
									upstreams := m.cfg().Gateway.Upstreams
									if len(upstreams) > 0 {
										ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
											for _, u := range upstreams {
												uCopy := u
												uikit.RenderToggleChip(p, "gw-mtest-up-"+uCopy.ID, m.maskFreeText(firstNonEmpty(uCopy.Name, uCopy.ID)), ok.upstreamID == uCopy.ID, func() {
													m.modelTestModal.UpstreamID = uCopy.ID
													m.modelTestModal.Protocol = uCopy.Protocol
													m.modelTestModal.BaseURL = uCopy.BaseURL
													m.modelTestModal.APIKey = uCopy.APIKey
													m.modelTestModal.DiagMsg = ""
													m.modelTestModal.Models = nil
													m.modelTestSyncSeq++
													m.modalRev.Bump()
												})
											}
										})
									}

									ui.Row().Style(s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {
										ui.Text(i18n.T("t_modals_upstream_protocol")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
										for _, proto := range []appcfg.Protocol{
											appcfg.ProtocolAnthropicMessages,
											appcfg.ProtocolOpenAIResponses,
											appcfg.ProtocolOpenAIChat,
											appcfg.ProtocolGemini,
											appcfg.ProtocolGrokResponses,
										} {
											pr := proto
											uikit.RenderToggleChip(p, "gw-mtest-pr-"+string(pr), protocolLabel(pr), ok.protocol == pr, func() {
												m.modelTestModal.Protocol = pr
												m.modalRev.Bump()
											})
										}
									})
								})

								// URL/Key 输入框仅在切换预设上游时重同步，点击协议或运行探测绝不失焦
								ui.DynamicOn(func() uint64 {
									m.modalRev.Track()
									return m.modelTestSyncSeq
								}, func(_ uint64) {
									uikit.RenderFieldLabel(p, i18n.T("t_modals_upstream_base_url"), "")
									ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
										uikit.RenderStyledInputDynamicPassword(p, "gw-mtest-url", &m.modelTestModal.BaseURL, "https://api.openai.com/v1", i18n.T("t_modals_upstream_base_url"), func() bool {
											m.modalRev.Track()
											return m.privacyMask() && privacy.IsPrivateEndpoint(m.modelTestModal.BaseURL)
										})
									})

									uikit.RenderFieldLabel(p, i18n.T("t_modals_upstream_api_key"), "")
									ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
										uikit.RenderStyledInput(p, "gw-mtest-key", &m.modelTestModal.APIKey, "sk-...", i18n.T("t_modals_upstream_api_key"), true)
									})
								})

								ui.DynamicOn(func() modelTestResKey {
									m.modalRev.Track()
									return modelTestResKey{
										rev:      m.modalRev.Peek(),
										busy:     m.modelTestModal.Busy,
										status:   m.modelTestModal.StatusCode,
										diagOK:   m.modelTestModal.DiagOK,
										diagMsg:     m.modelTestModal.DiagMsg,
										modelCnt:    len(m.modelTestModal.Models),
										locale:      i18n.Active(),
										privacyMask: m.privacyMask(),
									}
								}, func(rk modelTestResKey) {
									if rk.diagMsg != "" {
										bg, fg := p.DangerSoft, p.Danger
										if rk.diagOK {
											bg, fg = p.SuccessSoft, p.Success
										}
										ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Radius(7), s.Background(bg), s.Align(s.Center)).Children(func() {
											if rk.status > 0 {
												uikit.RenderBadge(p, fg, p.AccentText, fmt.Sprintf("HTTP %d", rk.status))
											}
											ui.Text(m.maskFreeText(rk.diagMsg)).Style(s.FontSize(p.FS(11.5)), s.TextColor(fg), s.Grow(1))
										})
									}

									if len(m.modelTestModal.Models) > 0 {
										uikit.RenderFieldLabel(p, i18n.T("t_modals_upstream_models"), fmt.Sprintf("%d", len(m.modelTestModal.Models)))
										ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
											limit := len(m.modelTestModal.Models)
											if limit > 30 {
												limit = 30
											}
											for _, mdl := range m.modelTestModal.Models[:limit] {
												mCopy := mdl
												uikit.RenderPillButton(p, "gw-mtest-mdl-"+mCopy, uikit.IconCopy, mCopy, false, func() {
													m.copyToClipboard(i18n.T("t_gateway_logs_detail_model"), mCopy)
												})
											}
										})
									}
								})
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Wrap(true), s.NoShrink(true)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "gw-mtest-cancel", nil, i18n.T("t_common_close"), false, closeTest)
							ui.Show(func() bool {
								m.modalRev.Track()
								return !m.modelTestModal.Busy
							}, func() {
								uikit.RenderPrimaryAction(p, "gw-mtest-run", uikit.IconBolt, i18n.T("t_quickstart_btn_fetch_models"), func() {
									m.runModelTestAsync()
								})
							})
						})
					})
				})
		})
	})
}
