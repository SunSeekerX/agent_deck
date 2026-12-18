package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/devnet"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	ollamaDefaultBaseURL       = "http://127.0.0.1:11434/v1"
	lmStudioDefaultBaseURL     = "http://127.0.0.1:1234/v1"
	codexCatalogProbeClientVer = registry.CodexCatalogVersion
	endpointAutoFetchDebounce  = 400 * time.Millisecond
)

type fetchedModelItem struct {
	ID          string
	DisplayName string
	Mode        string
	registry.CodexWindow
}

func isCodexAgentID(agentID string) bool {
	return strings.EqualFold(agentID, "codex") || strings.EqualFold(agentID, "codex_desktop")
}

func findFetchedModelWindow(st *endpointToolState, modelID string) registry.CodexWindow {
	if st.FetchResult != nil {
		for _, item := range st.FetchResult.Models {
			if strings.EqualFold(item.ID, strings.TrimSpace(modelID)) {
				return item.CodexWindow
			}
		}
	}
	return registry.CodexWindow{}
}

func formatFetchedModelChipLabel(item fetchedModelItem) string {
	label := item.ID
	if def := registry.FormatCodexTokensShort(item.DefaultUsableWindow()); def != "" {
		label += " · " + def
		if maxLabel := registry.FormatCodexTokensShort(item.MaxUsableWindow()); item.MaxContextWindow > item.ContextWindow && maxLabel != def {
			label += "→" + maxLabel
		}
	}
	return label
}

type endpointFetchResult struct {
	Models               []fetchedModelItem
	LatencyMs            int
	UsedURL              string
	BaseURL              string
	IsCodexNativeCatalog bool
	CodexCatalogURL      string
}

type endpointProbeResult struct {
	OK         bool
	StatusCode int
	LatencyMs  int
	Detail     string
	UsedURL    string
}

// endpointToolState 持有编辑抽屉与新建方案弹窗内联复用的供应商选取、拉模型与探活状态。
type endpointToolState struct {
	ContextKey             string
	PickerOpen             bool
	PickerQuery            string
	FetchingModels         bool
	FetchSeq               uint64
	FetchResult            *endpointFetchResult
	FetchErr               string
	ModelQuery             string
	Probing                bool
	ProbeSeq               uint64
	ProbeResult            *endpointProbeResult
	UseOnlineCatalog       bool
	CatalogPending         bool
	DefaultCredential      bool
	CredBaseURL            string // 当前 APIKey 所属的上游端点，用于严防跨上游凭据泄露
	ReplaceMismatchedModel bool   // 新增上游或切换端点后首次拉模成功时，允许替换不兼容旧模型
	autoTimer              *time.Timer
	autoSeq                uint64
	lastAutoKey            string
	lastFetchedBaseURL     string
}

type endpointToolTarget struct {
	Scope                  string
	ContextKey             string
	Protocol               appcfg.Protocol
	BaseURL                *string
	APIKey                 *string
	Model                  *string
	FastModel              *string
	Name                   *string
	WireAPI                *string
	OnURLChanged           func()
	ClientVersion          string
	ProtocolForWire        func(string) appcfg.Protocol
	OnCrossUpstreamCleared func()
}

func (m *Module) bumpEndpointTools(st *endpointToolState) {
	if st == &m.editorTools {
		m.bumpEditor()
		return
	}
	m.bumpModal()
}

// renderEndpointToolbar 渲染「供应商预设选取 + Ollama/LM Studio 一键填充 + 实时拉模型 + 连通探活」工具条。
func (m *Module) renderEndpointToolbar(p uikit.Palette, st *endpointToolState, target endpointToolTarget) {
	if st == nil || target.BaseURL == nil || target.APIKey == nil || target.Model == nil {
		return
	}
	if st.ContextKey != target.ContextKey {
		credURL := ""
		if strings.TrimSpace(*target.APIKey) != "" {
			credURL = strings.TrimSpace(*target.BaseURL)
		}
		m.resetEndpointTools(st, target.ContextKey, *target.BaseURL, credURL, false)
	}

	keyPrefix := "sep-" + target.Scope + "-"

	box := ui.Column().Key(keyPrefix+"wrap").Style(style.Width(style.Fill), style.Padding(9, 11), style.Gap(8), style.Radius(9), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border))

	box.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
			uikit.RenderPillButton(p, keyPrefix+"relay-btn", uikit.IconGlobe, i18n.T("t_shared_ep_btn_relay_dir"), st.PickerOpen, func() {
				st.PickerOpen = !st.PickerOpen
				m.bumpEndpointTools(st)
			})

			ollamaActive := strings.HasPrefix(strings.ToLower(strings.TrimSpace(*target.BaseURL)), "http://127.0.0.1:11434") ||
				strings.HasPrefix(strings.ToLower(strings.TrimSpace(*target.BaseURL)), "http://localhost:11434")
			uikit.RenderPillButton(p, keyPrefix+"ollama-btn", uikit.IconEnv, i18n.T("t_shared_ep_btn_ollama"), ollamaActive, func() {
				prevURL := *target.BaseURL
				*target.BaseURL = ollamaDefaultBaseURL
				if registry.IsDifferentUpstreamEndpoint(prevURL, ollamaDefaultBaseURL) {
					*target.APIKey = ""
					st.CredBaseURL = ""
					st.ReplaceMismatchedModel = true
					if target.OnCrossUpstreamCleared != nil {
						target.OnCrossUpstreamCleared()
					}
				}
				if target.Name != nil && strings.TrimSpace(*target.Name) == "" {
					*target.Name = "Ollama"
				}
				if target.OnURLChanged != nil {
					target.OnURLChanged()
				}
				m.clearEndpointToolsResults(st)
				m.fetchModelsAsync(st, target, *target.BaseURL, "")
				m.bumpEndpointTools(st)
			})

			lmsActive := strings.HasPrefix(strings.ToLower(strings.TrimSpace(*target.BaseURL)), "http://127.0.0.1:1234") ||
				strings.HasPrefix(strings.ToLower(strings.TrimSpace(*target.BaseURL)), "http://localhost:1234")
			uikit.RenderPillButton(p, keyPrefix+"lms-btn", uikit.IconEnv, i18n.T("t_shared_ep_btn_lmstudio"), lmsActive, func() {
				prevURL := *target.BaseURL
				*target.BaseURL = lmStudioDefaultBaseURL
				if registry.IsDifferentUpstreamEndpoint(prevURL, lmStudioDefaultBaseURL) {
					*target.APIKey = ""
					st.CredBaseURL = ""
					st.ReplaceMismatchedModel = true
					if target.OnCrossUpstreamCleared != nil {
						target.OnCrossUpstreamCleared()
					}
				}
				if target.Name != nil && strings.TrimSpace(*target.Name) == "" {
					*target.Name = "LM Studio"
				}
				if target.OnURLChanged != nil {
					target.OnURLChanged()
				}
				m.clearEndpointToolsResults(st)
				m.fetchModelsAsync(st, target, *target.BaseURL, "")
				m.bumpEndpointTools(st)
			})

			fetchLbl := i18n.T("t_shared_ep_btn_fetch_models")
			if st.FetchingModels {
				fetchLbl = i18n.T("t_shared_ep_btn_fetching")
			}
			uikit.RenderPillButton(p, keyPrefix+"fetch-btn", uikit.IconSparkle, fetchLbl, st.FetchingModels, func() {
				if !st.FetchingModels {
					m.cancelEndpointAutoFetch(st)
					m.fetchModelsAsync(st, target, *target.BaseURL, *target.APIKey)
					m.bumpEndpointTools(st)
				} else {
					uikit.MarkScopedUpdate()
				}
			})

			if st.FetchResult != nil && st.FetchResult.IsCodexNativeCatalog && target.Protocol == appcfg.ProtocolOpenAIResponses {
				uikit.RenderPillButton(p, keyPrefix+"online-catalog", uikit.IconGlobe, i18n.T("t_shared_ep_use_online_catalog"), st.UseOnlineCatalog, func() {
					st.UseOnlineCatalog = true
					st.CatalogPending = true
					m.bumpEndpointTools(st)
				})
			}
			probeLbl := i18n.T("t_shared_ep_btn_probe")
			if st.Probing {
				probeLbl = i18n.T("t_shared_ep_btn_probing")
			}
			uikit.RenderPillButton(p, keyPrefix+"probe-btn", uikit.IconBolt, probeLbl, st.Probing, func() {
				if !st.Probing {
					m.probeEndpointAsync(st, target.Protocol, *target.BaseURL, *target.APIKey, target.ClientVersion)
					m.bumpEndpointTools(st)
				} else {
					uikit.MarkScopedUpdate()
				}
			})

		})

		// 内置供应商/中转预设快速选取器（复用 L2 registry.PresetsForProtocol，并可直达完整中转目录页）
		if st.PickerOpen {
			pqSig := uikit.BindString(&st.PickerQuery)
			presets := registry.PresetsForProtocol(target.Protocol)
			if len(presets) == 0 {
				presets = registry.BuiltInPresets()
			}

			ui.Column().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(6), style.Radius(8), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.AccentBorder)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Text(i18n.T("t_shared_ep_relay_picker_title")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.NoShrink(true))

					ui.Row().Style(style.Grow(1), style.Height(26), style.Padding(0, 8), style.Gap(5), style.Radius(6), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
						ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(11.5, 11.5), style.TextColor(p.TextMuted), style.NoShrink(true))
						ui.TextInputBase(pqSig).
							Placeholder(i18n.T("t_shared_ep_relay_search_ph")).
							Key(keyPrefix+"relay-q").
							Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11)), style.TextColor(p.Text)).
							Label(i18n.T("t_shared_ep_relay_search_ph"))
					})
					uikit.RenderPillButton(p, keyPrefix+"relay-qs", uikit.IconSparkle, i18n.T("t_nav_module_quickstart"), false, func() {
						st.PickerOpen = false
						m.bumpEndpointTools(st)
						if m.host != nil {
							m.host.Navigate(host.ModuleQuickstart, nil)
						}
					})

					uikit.RenderIconButton(p, keyPrefix+"relay-cls", uikit.IconClose, i18n.T("t_common_close"), false, func() {
						st.PickerOpen = false
						m.bumpEndpointTools(st)
					})
				})

				ui.DynamicOn(pqSig.Get, func(rawQuery string) {
					pq := strings.ToLower(strings.TrimSpace(rawQuery))
					matched := make([]registry.ProviderPreset, 0, len(presets))
					for _, pre := range presets {
						if pre.ID == "agentdeck_gateway" {
							continue
						}
						ep := pickPresetEndpoint(pre, target.Protocol)
						if ep == "" {
							continue
						}
						if pq != "" {
							hay := strings.ToLower(pre.Name + " " + pre.Vendor + " " + ep + " " + strings.Join(pre.Tags, " "))
							if !strings.Contains(hay, pq) {
								continue
							}
						}
						matched = append(matched, pre)
					}

					if len(matched) == 0 {
						ui.Text(i18n.T("t_shared_ep_relay_empty")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
					} else {
						limit := min(len(matched), 20)
						ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(156)).Children(func() {
							ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
								for _, pre := range matched[:limit] {
									preCopy := pre
									ep := pickPresetEndpoint(preCopy, target.Protocol)
									active := strings.EqualFold(strings.TrimRight(*target.BaseURL, "/"), strings.TrimRight(ep, "/"))
									rowAttrs := []style.Attr{
										style.Width(style.Fill), style.Padding(6, 8), style.Radius(6),
										style.Align(style.Center), style.Gap(8), style.Cursor(style.CursorPointer),
										style.BorderWidth(1),
									}
									if active {
										rowAttrs = append(rowAttrs, style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder))
									} else {
										rowAttrs = append(rowAttrs,
											style.Background(p.Card), style.BorderColor(p.Divider),
											style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.Border)),
										)
									}
									rowBtn := ui.ButtonBase().Key(keyPrefix + "rel-" + preCopy.ID).Style(rowAttrs...).Label(preCopy.Name)
									rowBtn.Children(func() {
										ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
											ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
												ui.Text(agentsPresetLabel(preCopy)).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true))
												if preCopy.Vendor != "" && !strings.EqualFold(preCopy.Vendor, preCopy.Name) {
													uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, preCopy.Vendor)
												}
											})

											ui.Text(m.maskEndpoint(ep)).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
										})
										uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_shared_ep_relay_pick_tag"))
									})
									rowBtn.OnClick(uikit.Action(func() {
										prevURL := *target.BaseURL
										*target.BaseURL = ep
										if registry.IsDifferentUpstreamEndpoint(prevURL, ep) {
											// 跨上游切换预设必须清空旧密钥，严禁把旧供应商凭据发给新供应商（DEC.md 凭据隔离）
											*target.APIKey = ""
											st.CredBaseURL = ""
											st.ReplaceMismatchedModel = true
											if target.OnCrossUpstreamCleared != nil {
												target.OnCrossUpstreamCleared()
											}
										}
										if target.Name != nil {
											*target.Name = agentsPresetLabel(preCopy)
										}
										if dm := pickPresetModel(preCopy, target.Protocol); dm != "" {
											*target.Model = dm
										}
										if target.FastModel != nil {
											if fm := strings.TrimSpace(preCopy.FastModels[target.Protocol]); fm != "" {
												*target.FastModel = fm
											}
										}
										if target.WireAPI != nil && preCopy.WireAPI != "" {
											*target.WireAPI = preCopy.WireAPI
										}
										if target.OnURLChanged != nil {
											target.OnURLChanged()
										}
										st.PickerOpen = false
										m.clearEndpointToolsResults(st)
										st.ProbeResult = nil
										if target.WireAPI != nil && target.ProtocolForWire != nil {
											target.Protocol = target.ProtocolForWire(*target.WireAPI)
										}
										m.scheduleAutoFetchModels(st, target, 0)
										m.bumpEndpointTools(st)
										m.toast(i18n.T("t_shared_ep_relay_applied"), agentsPresetLabel(preCopy), "success")
									}))
								}
							})
						})
					}
				})
			})
		}

		// 探活结果横幅

		if st.ProbeResult != nil {
			pr := st.ProbeResult
			bg, fg, brd := p.DangerSoft, p.Danger, p.Danger.Alpha(0.35)
			icon := uikit.IconAlert
			summary := i18n.Tf("t_shared_ep_probe_fail", i18n.Args{
				"code":   pr.StatusCode,
				"ms":     pr.LatencyMs,
				"detail": uikit.TruncateText(m.maskFreeText(pr.Detail), 120),
			})
			if pr.OK {
				bg, fg, brd = p.SuccessSoft, p.Success, p.Success.Alpha(0.35)
				icon = uikit.IconCheck
				summary = i18n.Tf("t_shared_ep_probe_ok", i18n.Args{
					"code": pr.StatusCode,
					"ms":   pr.LatencyMs,
				})
			}

			ui.Row().Style(style.Width(style.Fill), style.Padding(6, 9), style.Gap(6), style.Radius(7), style.Background(bg), style.BorderWidth(1), style.BorderColor(brd), style.Align(style.Center)).Children(func() {

				ui.Icon(icon).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(fg), style.NoShrink(true))

				ui.Text(summary).Selectable().Style(style.FontSize(p.FS(11)), style.TextColor(fg), style.Grow(1))
			})
		}

		if st.FetchErr != "" {

			ui.Row().Style(style.Width(style.Fill), style.Padding(6, 9), style.Gap(6), style.Radius(7), style.Background(p.DangerSoft), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(0.35)), style.Align(style.Center)).Children(func() {

				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Danger), style.NoShrink(true))

				ui.Text(m.maskFreeText(st.FetchErr)).Selectable().Style(style.FontSize(p.FS(11)), style.TextColor(p.Danger), style.Grow(1))
			})
		}

		if st.FetchResult != nil && len(st.FetchResult.Models) > 0 {
			models := st.FetchResult.Models
			mqSig := uikit.BindString(&st.ModelQuery)

			ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
					uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_shared_ep_models_found", i18n.Args{
						"count": len(models),
						"ms":    st.FetchResult.LatencyMs,
					}))

					ui.Spacer()
					if len(models) > 10 {
						ui.Row().Style(style.Width(150), style.Height(24), style.Padding(0, 7), style.Gap(4), style.Radius(6), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
							ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(11, 11), style.TextColor(p.TextMuted), style.NoShrink(true))
							ui.TextInputBase(mqSig).
								Placeholder(i18n.T("t_shared_ep_model_filter_ph")).
								Key(keyPrefix+"mq").
								Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(10.5)), style.TextColor(p.Text)).
								Label(i18n.T("t_shared_ep_model_filter_ph"))
						})
					}
				})
				ui.DynamicOn(mqSig.Get, func(rawQuery string) {
					mq := strings.ToLower(strings.TrimSpace(rawQuery))
					visible := make([]fetchedModelItem, 0, len(models))
					for _, item := range models {
						if mq == "" || strings.Contains(strings.ToLower(item.ID+" "+item.DisplayName), mq) {
							visible = append(visible, item)
						}
					}
					limit := min(len(visible), 32)
					ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Wrap(true)).Direction(ui.LeftToRight).Children(func() {
						for _, item := range visible[:limit] {
							mID := item.ID
							selected := strings.EqualFold(strings.TrimSpace(*target.Model), mID)
							uikit.RenderToggleChip(p, keyPrefix+"mod-"+mID, formatFetchedModelChipLabel(item), selected, func() {
								*target.Model = mID
								m.bumpEndpointTools(st)
							})
						}
					})
				})
			})
		}
	})
}

func pickPresetEndpoint(pre registry.ProviderPreset, proto appcfg.Protocol) string {
	if ep := strings.TrimSpace(pre.BaseURLs[proto]); ep != "" {
		return ep
	}
	for _, pr := range []appcfg.Protocol{
		appcfg.ProtocolOpenAIChat,
		appcfg.ProtocolAnthropicMessages,
		appcfg.ProtocolOpenAIResponses,
		appcfg.ProtocolGemini,
		appcfg.ProtocolGrokResponses,
	} {
		if ep := strings.TrimSpace(pre.BaseURLs[pr]); ep != "" {
			return ep
		}
	}
	return ""
}

func pickPresetModel(pre registry.ProviderPreset, proto appcfg.Protocol) string {
	if dm := strings.TrimSpace(pre.DefaultModels[proto]); dm != "" {
		return dm
	}
	for _, pr := range []appcfg.Protocol{
		appcfg.ProtocolAnthropicMessages,
		appcfg.ProtocolOpenAIResponses,
		appcfg.ProtocolOpenAIChat,
		appcfg.ProtocolGemini,
		appcfg.ProtocolGrokResponses,
	} {
		if dm := strings.TrimSpace(pre.DefaultModels[pr]); dm != "" {
			return dm
		}
	}
	return ""
}

func (m *Module) nextEndpointSeq() uint64 {
	m.endpointOpSeq++
	return m.endpointOpSeq
}

func (m *Module) resetEndpointTools(st *endpointToolState, contextKey, baseURL, credBaseURL string, replaceMismatched bool) {
	if st == nil {
		return
	}
	if st.autoTimer != nil {
		st.autoTimer.Stop()
		st.autoTimer = nil
	}
	seq := m.nextEndpointSeq()
	*st = endpointToolState{
		ContextKey:             contextKey,
		FetchSeq:               seq,
		ProbeSeq:               seq,
		autoSeq:                seq,
		CredBaseURL:            strings.TrimSpace(credBaseURL),
		lastFetchedBaseURL:     strings.TrimSpace(baseURL),
		ReplaceMismatchedModel: replaceMismatched,
	}
}

// A saved key with an implicit official URL belongs to the client default.
func (m *Module) endpointURLChanged(st *endpointToolState, target endpointToolTarget) {
	if *target.APIKey != "" {
		if st.CredBaseURL == "" && !st.DefaultCredential {
			st.CredBaseURL = strings.TrimSpace(*target.BaseURL)
		} else if registry.IsDifferentUpstreamEndpoint(st.CredBaseURL, *target.BaseURL) {
			*target.APIKey = ""
			st.CredBaseURL = ""
			st.ReplaceMismatchedModel = true
			if target.OnCrossUpstreamCleared != nil {
				target.OnCrossUpstreamCleared()
			}
		}
	}
	m.scheduleAutoFetchModels(st, target, endpointAutoFetchDebounce)
}

func (m *Module) clearEndpointToolsResults(st *endpointToolState) {
	if st == nil {
		return
	}
	if st.autoTimer != nil {
		st.autoTimer.Stop()
		st.autoTimer = nil
	}
	st.autoSeq = m.nextEndpointSeq()
	st.FetchSeq = m.nextEndpointSeq()
	st.ProbeSeq = m.nextEndpointSeq()
	st.Probing = false
	st.ProbeResult = nil
	st.UseOnlineCatalog = false
	st.CatalogPending = false
	st.FetchingModels = false
	st.FetchResult = nil
	st.FetchErr = ""
	st.lastAutoKey = ""
}

func effectiveEndpointToolProtocol(ag registry.DiscoveredAgent, wireAPI string) appcfg.Protocol {
	if len(registry.WireAPIOptionsForAgent(ag.Spec.ID)) == 0 {
		return ag.Spec.Protocol
	}
	switch strings.ToLower(strings.TrimSpace(wireAPI)) {
	case "messages", "anthropic", "anthropic_messages", "claude_messages":
		return appcfg.ProtocolAnthropicMessages
	case "chat", "chat_completions", "openai_chat", "openai_chat_completions":
		return appcfg.ProtocolOpenAIChat
	case "gemini", "gemini_generate":
		return appcfg.ProtocolGemini
	case "responses", "openai_responses":
		if ag.Spec.Protocol == appcfg.ProtocolGrokResponses {
			return appcfg.ProtocolGrokResponses
		}
		return appcfg.ProtocolOpenAIResponses
	case "grok_responses":
		return appcfg.ProtocolGrokResponses
	default:
		return ag.Spec.Protocol
	}
}

func isLocalLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func isLocalLoopbackURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return isLocalLoopbackHost(u.Hostname())
}

// effectiveEndpointFetchAPIKey 实施跨上游凭据隔离：若当前 APIKey 归属于另一上游主机，禁止将其发送至新上游。
func effectiveEndpointFetchAPIKey(st *endpointToolState, baseURL, apiKey string) (key string, blockedCrossUpstream bool) {
	key = strings.TrimSpace(apiKey)
	if key == "" || st == nil {
		return key, false
	}
	credBase := strings.TrimSpace(st.CredBaseURL)
	if (st.DefaultCredential && credBase == "" && baseURL != "") || (credBase != "" && registry.IsDifferentUpstreamEndpoint(credBase, baseURL)) {
		if isLocalLoopbackURL(baseURL) {
			return "", false
		}
		return "", true
	}
	return key, false
}

func isAutoFetchableEndpoint(baseURL, apiKey string) bool {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	hostname := strings.TrimSpace(u.Hostname())
	if hostname == "" {
		return false
	}
	if isLocalLoopbackHost(hostname) {
		return true
	}
	if !strings.Contains(hostname, ".") && net.ParseIP(hostname) == nil {
		return false
	}
	return strings.TrimSpace(apiKey) != ""
}

func endpointAutoFetchKey(proto appcfg.Protocol, baseURL, apiKey string) string {
	normURL := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	sum := sha256.Sum256([]byte(strings.TrimSpace(apiKey)))
	return string(proto) + "|" + normURL + "|" + hex.EncodeToString(sum[:8])
}

func (m *Module) cancelEndpointAutoFetch(st *endpointToolState) {
	if st == nil {
		return
	}
	if st.autoTimer != nil {
		st.autoTimer.Stop()
		st.autoTimer = nil
	}
	st.autoSeq = m.nextEndpointSeq()
	st.FetchSeq = m.nextEndpointSeq()
	st.ProbeSeq = m.nextEndpointSeq()
	st.Probing = false
	st.FetchingModels = false
}

func (m *Module) scheduleAutoFetchModels(st *endpointToolState, target endpointToolTarget, delay time.Duration) {
	if st == nil || target.BaseURL == nil || target.APIKey == nil || target.Model == nil {
		return
	}
	urlStr := strings.TrimSpace(*target.BaseURL)
	safeKey, crossBlocked := effectiveEndpointFetchAPIKey(st, urlStr, *target.APIKey)
	if crossBlocked || !isAutoFetchableEndpoint(urlStr, safeKey) {
		m.clearEndpointToolsResults(st)
		return
	}
	dedupKey := endpointAutoFetchKey(target.Protocol, urlStr, safeKey)
	if st.lastAutoKey == dedupKey && (st.FetchingModels || (st.FetchResult != nil && len(st.FetchResult.Models) > 0)) {
		return
	}
	// 地址/密钥/协议变更时立即失效在途旧请求并清空旧结果，避免防抖窗口内旧结果串写
	m.clearEndpointToolsResults(st)
	seq := m.nextEndpointSeq()
	st.autoSeq = seq
	st.lastAutoKey = dedupKey
	if delay <= 0 {
		m.fetchModelsAsync(st, target, urlStr, safeKey)
		return
	}
	expectedCtx := target.ContextKey
	st.autoTimer = time.AfterFunc(delay, func() {
		m.updateUI(func() {
			if st.autoSeq != seq || st.ContextKey != expectedCtx {
				return
			}
			st.autoTimer = nil
			if st == &m.editorTools && !m.editorDrawer.Open {
				return
			}
			if st == &m.profileTools && !m.profileModal.Open {
				return
			}
			curURL := strings.TrimSpace(*target.BaseURL)
			curKey, blocked := effectiveEndpointFetchAPIKey(st, curURL, *target.APIKey)
			if blocked || !isAutoFetchableEndpoint(curURL, curKey) {
				m.clearEndpointToolsResults(st)
				m.bumpEndpointTools(st)
				return
			}
			st.lastAutoKey = endpointAutoFetchKey(target.Protocol, curURL, curKey)
			m.fetchModelsAsync(st, target, curURL, curKey)
		})
	})
}

func fetchedModelsContain(models []fetchedModelItem, targetID string) bool {
	want := strings.TrimSpace(targetID)
	if want == "" {
		return false
	}
	for _, item := range models {
		if strings.EqualFold(item.ID, want) {
			return true
		}
	}
	return false
}

func isUtilityNonChatModel(item fetchedModelItem) bool {
	mode := strings.ToLower(strings.TrimSpace(item.Mode))
	if mode != "" && mode != "chat" && mode != "responses" && mode != "completion" && mode != "completions" {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(item.ID))
	for _, kw := range []string{
		"gpt-image", "image-gen", "imagen", "flux", "sdxl", "stable-diffusion",
		"recraft", "ideogram", "midjourney", "dall-e", "imagine-image", "imagine-video",
		"audio-preview", "gpt-4o-audio", "gpt-audio", "speech", "asr", "stt", "tts",
		"whisper", "transcribe", "realtime", "sora", "veo", "kling", "video",
		"embedding", "embed-", "rerank", "moderation", "babbage", "davinci",
		"computer-use", "codex-auto-review",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func pickRecommendedFetchedModel(models []fetchedModelItem) string {
	for _, item := range models {
		if !isUtilityNonChatModel(item) {
			return item.ID
		}
	}
	return ""
}

func applyFetchedModelsSelection(st *endpointToolState, target endpointToolTarget, fetchedURL string, models []fetchedModelItem) {
	if target.Model == nil || len(models) == 0 {
		st.lastFetchedBaseURL = fetchedURL
		st.ReplaceMismatchedModel = false
		return
	}
	cur := strings.TrimSpace(*target.Model)
	prevNorm := strings.TrimRight(strings.TrimSpace(st.lastFetchedBaseURL), "/")
	nextNorm := strings.TrimRight(strings.TrimSpace(fetchedURL), "/")
	endpointChanged := prevNorm != "" && !registry.SameModelEndpoint(prevNorm, nextNorm)
	if cur == "" || ((endpointChanged || st.ReplaceMismatchedModel) && !fetchedModelsContain(models, cur)) {
		if best := pickRecommendedFetchedModel(models); best != "" {
			*target.Model = best
		}
	}
	st.lastFetchedBaseURL = fetchedURL
	st.ReplaceMismatchedModel = false
}

func (m *Module) fetchModelsAsync(st *endpointToolState, target endpointToolTarget, baseURL, apiKey string) {
	urlStr := strings.TrimSpace(baseURL)
	if urlStr == "" {
		st.FetchErr = i18n.T("t_shared_ep_err_missing_url")
		return
	}
	safeKey, crossBlocked := effectiveEndpointFetchAPIKey(st, urlStr, apiKey)
	if crossBlocked {
		// 严禁把旧上游密钥发往新上游；清掉旧结果并保持静默等待用户输入新密钥
		m.clearEndpointToolsResults(st)
		return
	}
	proto := target.Protocol
	seq := m.nextEndpointSeq()
	st.FetchSeq = seq
	st.FetchingModels = true
	st.FetchErr = ""
	st.FetchResult = nil
	st.lastAutoKey = endpointAutoFetchKey(proto, urlStr, safeKey)
	expectedCtx := target.ContextKey

	if m.isDemo() && m.fetchModelsFn == nil {
		low := strings.ToLower(urlStr)
		var demoModels []fetchedModelItem
		if strings.Contains(low, "11434") || strings.Contains(low, "1234") {
			demoModels = []fetchedModelItem{
				{ID: "qwen2.5-coder:32b"},
				{ID: "deepseek-r1:14b"},
				{ID: "llama3.3:70b"},
			}
		} else {
			switch proto {
			case appcfg.ProtocolAnthropicMessages:
				demoModels = []fetchedModelItem{{ID: "claude-sonnet-4-5"}, {ID: "claude-opus-4-1"}, {ID: "claude-haiku-4-5"}}
			case appcfg.ProtocolGemini:
				demoModels = []fetchedModelItem{{ID: "gemini-2.5-pro"}, {ID: "gemini-2.5-flash"}}
			default:
				demoModels = []fetchedModelItem{{ID: "gpt-5.4"}, {ID: "o4-mini"}, {ID: "deepseek-chat"}}
			}
		}
		st.FetchingModels = false
		st.FetchResult = &endpointFetchResult{Models: demoModels, LatencyMs: 42, UsedURL: urlStr, BaseURL: urlStr}
		applyFetchedModelsSelection(st, target, urlStr, demoModels)
		m.bumpEndpointTools(st)
		return
	}

	startedModel := *target.Model
	fetcher := m.fetchModelsFn
	if fetcher == nil {
		fetcher = func(ctx context.Context, p appcfg.Protocol, u, k string) (endpointFetchResult, error) {
			return fetchModelsForVersion(ctx, p, u, k, target.ClientVersion)
		}
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		res, err := fetcher(ctx, proto, urlStr, safeKey)
		m.updateUI(func() {
			if st.FetchSeq != seq || st.ContextKey != expectedCtx || strings.TrimSpace(*target.BaseURL) != urlStr {
				return
			}
			st.FetchingModels = false
			if err != nil {
				st.FetchErr = err.Error()
				m.bumpEndpointTools(st)
				return
			}
			if len(res.Models) == 0 {
				st.FetchErr = i18n.T("t_shared_ep_err_no_models")
				m.bumpEndpointTools(st)
				return
			}
			cp := res
			if cp.BaseURL == "" {
				cp.BaseURL = urlStr
			}
			st.FetchResult = &cp
			st.CatalogPending = proto == appcfg.ProtocolOpenAIResponses
			if *target.Model == startedModel {
				applyFetchedModelsSelection(st, target, urlStr, cp.Models)
			} else {
				st.lastFetchedBaseURL = urlStr
				st.ReplaceMismatchedModel = false
			}
			m.bumpEndpointTools(st)
		})
	}()
}

func (m *Module) probeEndpointAsync(st *endpointToolState, proto appcfg.Protocol, baseURL, apiKey, version string) {
	urlStr := strings.TrimSpace(baseURL)
	if urlStr == "" {
		st.ProbeResult = &endpointProbeResult{
			OK:     false,
			Detail: i18n.T("t_shared_ep_err_missing_url"),
		}
		m.bumpEndpointTools(st)
		return
	}
	safeKey, crossBlocked := effectiveEndpointFetchAPIKey(st, urlStr, apiKey)
	if crossBlocked {
		m.clearEndpointToolsResults(st)
		return
	}
	seq := m.nextEndpointSeq()
	st.ProbeSeq = seq
	st.Probing = true
	st.ProbeResult = nil
	expectedCtx := st.ContextKey

	if m.isDemo() {
		st.Probing = false
		st.ProbeResult = &endpointProbeResult{
			OK:         true,
			StatusCode: 200,
			LatencyMs:  88,
			UsedURL:    urlStr,
		}
		m.bumpEndpointTools(st)
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		res := probeEndpointHTTP(ctx, proto, urlStr, safeKey, version)
		m.updateUI(func() {
			if st.ProbeSeq != seq || st.ContextKey != expectedCtx {
				return
			}
			st.Probing = false
			cp := res
			st.ProbeResult = &cp
			m.bumpEndpointTools(st)
		})
	}()
}

func buildModelsCandidateURLs(baseURL string, proto appcfg.Protocol) ([]string, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, errors.New("invalid base URL")
	}
	cleanPath := strings.TrimRight(u.Path, "/")
	seen := map[string]bool{}
	var out []string
	add := func(p, q string) {
		cl := *u
		cl.Path = p
		cl.RawPath = ""
		if u.RawPath != "" && strings.HasPrefix(p, cleanPath) {
			cl.RawPath = strings.TrimRight(u.RawPath, "/") + strings.TrimPrefix(p, cleanPath)
		}
		if q != "" {
			cl.RawQuery = strings.TrimPrefix(cl.RawQuery+"&"+q, "&")
		}
		s := cl.String()
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if proto == appcfg.ProtocolGemini {
		add(cleanPath+"/v1beta/models", "")
		add("/v1beta/models", "")
	}
	if proto == appcfg.ProtocolOpenAIResponses {
		// 对齐 Codex CLI 真实探测请求（?client_version=），确保兼容目录（如 llysc）返回 Codex 协议过滤后的 models[] 清单；
		// 若上游不支持该参数，仍自动回退标准 /models 与 /v1/models。
		cvQuery := "client_version=" + codexCatalogProbeClientVer
		if strings.HasSuffix(strings.ToLower(cleanPath), "/models") {
			add(cleanPath, cvQuery)
			add(cleanPath, "")
		} else if strings.HasSuffix(cleanPath, "/v1") || strings.HasSuffix(cleanPath, "/v1beta/openai") {
			add(cleanPath+"/models", cvQuery)
			add(cleanPath+"/models", "")
		} else if cleanPath != "" {
			add(cleanPath+"/models", cvQuery)
			add(cleanPath+"/v1/models", cvQuery)
			add(cleanPath+"/models", "")
			add(cleanPath+"/v1/models", "")
		} else {
			add("/v1/models", cvQuery)
			add("/models", cvQuery)
			add("/v1/models", "")
			add("/models", "")
		}
		return out, nil
	}
	if strings.HasSuffix(strings.ToLower(cleanPath), "/models") {
		add(cleanPath, "")
	} else if strings.HasSuffix(cleanPath, "/v1") || strings.HasSuffix(cleanPath, "/v1beta/openai") {
		add(cleanPath+"/models", "")
	} else {
		add(cleanPath+"/v1/models", "")
		add(cleanPath+"/models", "")
	}
	add("/v1/models", "")
	return out, nil
}

func effectiveURLPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

func isSafeSameOriginRedirect(orig, next *url.URL) bool {
	if orig == nil || next == nil {
		return false
	}
	if !strings.EqualFold(orig.Hostname(), next.Hostname()) {
		return false
	}
	origScheme := strings.ToLower(orig.Scheme)
	nextScheme := strings.ToLower(next.Scheme)
	if origScheme == "https" && nextScheme != "https" {
		return false
	}
	if origScheme == nextScheme && effectiveURLPort(orig) == effectiveURLPort(next) {
		return true
	}
	// 仅允许同主机默认端口 http:80 -> https:443 升级
	return origScheme == "http" && nextScheme == "https" && effectiveURLPort(orig) == "80" && effectiveURLPort(next) == "443"
}

func endpointHTTPClient(timeout time.Duration) *http.Client {
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	return &http.Client{
		Timeout:   timeout,
		Transport: devnet.WrapTransport(devnet.SourceHTTP, tr),
		// 严禁跨域重定向转发自定义认证头（x-api-key / x-goog-api-key / Authorization）
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			if len(via) > 0 && !isSafeSameOriginRedirect(via[len(via)-1].URL, req.URL) {
				return errors.New("cross-origin redirect blocked for credential safety")
			}
			return nil
		},
	}
}

func stripQueryParam(rawURL, param string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	q := u.Query()
	q.Del(param)
	u.RawQuery = q.Encode()
	return u.String()
}

func applyProtocolAuthHeaders(req *http.Request, proto appcfg.Protocol, apiKey string, useAnthropicKey bool) {
	if apiKey == "" {
		return
	}
	switch proto {
	case appcfg.ProtocolAnthropicMessages:
		req.Header.Set("anthropic-version", "2023-06-01")
		if useAnthropicKey {
			req.Header.Set("x-api-key", apiKey)
		} else {
			req.Header.Set("Authorization", "Bearer "+apiKey)
		}
	case appcfg.ProtocolGemini:
		req.Header.Set("x-goog-api-key", apiKey)
	default:
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
}

func fetchModelsHTTP(ctx context.Context, proto appcfg.Protocol, baseURL, apiKey string) (endpointFetchResult, error) {
	return fetchModelsForVersion(ctx, proto, baseURL, apiKey, codexCatalogProbeClientVer)
}
func fetchModelsForVersion(ctx context.Context, proto appcfg.Protocol, baseURL, apiKey, version string) (endpointFetchResult, error) {
	if version == "" {
		version = codexCatalogProbeClientVer
	}
	candidates, err := buildModelsCandidateURLs(baseURL, proto)
	if err != nil {
		return endpointFetchResult{}, err
	}
	client := endpointHTTPClient(15 * time.Second)
	authModes := []bool{false}
	if proto == appcfg.ProtocolAnthropicMessages && apiKey != "" {
		authModes = []bool{true, false}
	}

	var lastErr error
	for _, target := range candidates {
		versioned := proto == appcfg.ProtocolOpenAIResponses && strings.Contains(target, "client_version=")
		if versioned {
			target = registry.CodexCatalogProbeURL(target, version)
		}
		for _, anthKey := range authModes {
			start := time.Now()
			req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
			if rerr != nil {
				lastErr = rerr
				continue
			}
			req.Header.Set("Accept", "application/json")
			if versioned {
				req.Header.Set("User-Agent", "codex_cli_rs/"+version)
			}
			applyProtocolAuthHeaders(req, proto, apiKey, anthKey)
			resp, derr := client.Do(req)
			if derr != nil {
				lastErr = derr
				break
			}
			raw, rerr := registry.ReadModelsResponse(resp.Body)
			_ = resp.Body.Close()
			if rerr != nil {
				return endpointFetchResult{}, rerr
			}
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				models, isCodexNative := parseFetchedModelsJSON(raw)
				if isCodexNative && len(models) == 0 {
					return endpointFetchResult{}, errors.New("empty Codex catalog")
				}
				if len(models) > 0 {
					res := endpointFetchResult{
						Models:               models,
						LatencyMs:            int(time.Since(start).Milliseconds()),
						UsedURL:              target,
						BaseURL:              baseURL,
						IsCodexNativeCatalog: isCodexNative && versioned,
					}
					if isCodexNative && versioned {
						res.CodexCatalogURL = stripQueryParam(target, "client_version")
					}
					return res, nil
				}
				lastErr = fmt.Errorf("HTTP %d: empty model list", resp.StatusCode)
				continue
			}
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				continue
			}
			break
		}
	}
	if lastErr == nil {
		lastErr = errors.New("failed to fetch models")
	}
	return endpointFetchResult{}, lastErr
}

func parseFetchedModelsJSON(raw []byte) ([]fetchedModelItem, bool) {
	if models, ok := registry.ParseCodexCatalog(raw); ok {
		out := make([]fetchedModelItem, 0, len(models))
		for _, m := range models {
			out = append(out, fetchedModelItem{
				ID:          m.Slug,
				DisplayName: *m.Name,
				CodexWindow: m.CodexWindow,
			})
		}
		return out, true
	}
	var payload struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
			Mode        string `json:"mode"`
		} `json:"data"`
		Models []struct {
			Slug             string `json:"slug"`
			ID               string `json:"id"`
			Name             string `json:"name"`
			DisplayName      string `json:"displayName"`
			DisplayNameSnake string `json:"display_name"`
			Mode             string `json:"mode"`
		} `json:"models"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return nil, false
	}
	seen := map[string]bool{}
	var out []fetchedModelItem
	add := func(id, disp, mode string) {
		id = strings.TrimSpace(strings.TrimPrefix(id, "models/"))
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, fetchedModelItem{ID: id, DisplayName: strings.TrimSpace(disp), Mode: strings.TrimSpace(mode)})
	}
	for _, d := range payload.Data {
		add(d.ID, d.DisplayName, d.Mode)
	}
	for _, item := range payload.Models {
		if item.Slug != "" {
			return nil, false
		}
		add(firstNonEmpty(item.ID, item.Name), firstNonEmpty(item.DisplayName, item.DisplayNameSnake), item.Mode)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, false
}

func probeEndpointHTTP(ctx context.Context, proto appcfg.Protocol, baseURL, apiKey, version string) endpointProbeResult {
	candidates, err := buildModelsCandidateURLs(baseURL, proto)
	if err != nil {
		return endpointProbeResult{OK: false, Detail: err.Error()}
	}
	client := endpointHTTPClient(12 * time.Second)
	target := candidates[0]
	if proto == appcfg.ProtocolOpenAIResponses {
		if version == "" {
			version = codexCatalogProbeClientVer
		}
		target = registry.CodexCatalogProbeURL(target, version)
	}
	start := time.Now()
	req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if rerr != nil {
		return endpointProbeResult{OK: false, Detail: rerr.Error(), UsedURL: target}
	}
	if proto == appcfg.ProtocolOpenAIResponses {
		req.Header.Set("User-Agent", "codex_cli_rs/"+version)
	}
	applyProtocolAuthHeaders(req, proto, apiKey, proto == appcfg.ProtocolAnthropicMessages)
	resp, derr := client.Do(req)
	lat := int(time.Since(start).Milliseconds())
	if derr != nil {
		return endpointProbeResult{OK: false, LatencyMs: lat, Detail: derr.Error(), UsedURL: target}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	ok := resp.StatusCode >= 200 && resp.StatusCode < 300
	detail := http.StatusText(resp.StatusCode)
	return endpointProbeResult{
		OK:         ok,
		StatusCode: resp.StatusCode,
		LatencyMs:  lat,
		Detail:     detail,
		UsedURL:    target,
	}
}
