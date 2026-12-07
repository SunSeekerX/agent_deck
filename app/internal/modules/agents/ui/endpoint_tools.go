package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	ollamaDefaultBaseURL   = "http://127.0.0.1:11434/v1"
	lmStudioDefaultBaseURL = "http://127.0.0.1:1234/v1"
)

type fetchedModelItem struct {
	ID          string
	DisplayName string
}

type endpointFetchResult struct {
	Models    []fetchedModelItem
	LatencyMs int
	UsedURL   string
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
	ContextKey     string
	PickerOpen     bool
	PickerQuery    string
	FetchingModels bool
	FetchSeq       uint64
	FetchResult    *endpointFetchResult
	FetchErr       string
	ModelQuery     string
	Probing        bool
	ProbeSeq       uint64
	ProbeResult    *endpointProbeResult
}

type endpointToolTarget struct {
	Scope        string
	ContextKey   string
	Protocol     appcfg.Protocol
	BaseURL      *string
	APIKey       *string
	Model        *string
	FastModel    *string
	Name         *string
	WireAPI      *string
	OnURLChanged func()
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
		*st = endpointToolState{ContextKey: target.ContextKey}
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
				*target.BaseURL = ollamaDefaultBaseURL
				if target.Name != nil && strings.TrimSpace(*target.Name) == "" {
					*target.Name = "Ollama"
				}
				if target.OnURLChanged != nil {
					target.OnURLChanged()
				}
				m.fetchModelsAsync(st, target.Protocol, *target.BaseURL, "")
				m.bumpEndpointTools(st)
			})

			lmsActive := strings.HasPrefix(strings.ToLower(strings.TrimSpace(*target.BaseURL)), "http://127.0.0.1:1234") ||
				strings.HasPrefix(strings.ToLower(strings.TrimSpace(*target.BaseURL)), "http://localhost:1234")
			uikit.RenderPillButton(p, keyPrefix+"lms-btn", uikit.IconEnv, i18n.T("t_shared_ep_btn_lmstudio"), lmsActive, func() {
				*target.BaseURL = lmStudioDefaultBaseURL
				if target.Name != nil && strings.TrimSpace(*target.Name) == "" {
					*target.Name = "LM Studio"
				}
				if target.OnURLChanged != nil {
					target.OnURLChanged()
				}
				m.fetchModelsAsync(st, target.Protocol, *target.BaseURL, "")
				m.bumpEndpointTools(st)
			})

			fetchLbl := i18n.T("t_shared_ep_btn_fetch_models")
			if st.FetchingModels {
				fetchLbl = i18n.T("t_shared_ep_btn_fetching")
			}
			uikit.RenderPillButton(p, keyPrefix+"fetch-btn", uikit.IconSparkle, fetchLbl, st.FetchingModels, func() {
				if !st.FetchingModels {
					m.fetchModelsAsync(st, target.Protocol, *target.BaseURL, *target.APIKey)
					m.bumpEndpointTools(st)
				} else {
					uikit.MarkScopedUpdate()
				}
			})

			probeLbl := i18n.T("t_shared_ep_btn_probe")
			if st.Probing {
				probeLbl = i18n.T("t_shared_ep_btn_probing")
			}
			uikit.RenderPillButton(p, keyPrefix+"probe-btn", uikit.IconBolt, probeLbl, st.Probing, func() {
				if !st.Probing {
					m.probeEndpointAsync(st, target.Protocol, *target.BaseURL, *target.APIKey)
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
									rowBtn := ui.ButtonBase().Key(keyPrefix+"rel-"+preCopy.ID).Style(rowAttrs...).Label(preCopy.Name)
									rowBtn.Children(func() {
										ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
											ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
												ui.Text(agentsPresetLabel(preCopy)).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true))
												if preCopy.Vendor != "" && !strings.EqualFold(preCopy.Vendor, preCopy.Name) {
													uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, preCopy.Vendor)
												}
											})

											ui.Text(ep).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
										})
										uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_shared_ep_relay_pick_tag"))
									})
									rowBtn.OnClick(uikit.Action(func() {
										*target.BaseURL = ep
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
										st.FetchResult = nil
										st.FetchErr = ""
										st.ProbeResult = nil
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
				"detail": uikit.TruncateText(pr.Detail, 120),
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

				ui.Text(st.FetchErr).Selectable().Style(style.FontSize(p.FS(11)), style.TextColor(p.Danger), style.Grow(1))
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

					ui.Text(i18n.T("t_shared_ep_models_click_hint")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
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
							uikit.RenderToggleChip(p, keyPrefix+"mod-"+mID, mID, selected, func() {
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

func (m *Module) fetchModelsAsync(st *endpointToolState, proto appcfg.Protocol, baseURL, apiKey string) {
	urlStr := strings.TrimSpace(baseURL)
	if urlStr == "" {
		st.FetchErr = i18n.T("t_shared_ep_err_missing_url")
		return
	}
	st.FetchSeq++
	seq := st.FetchSeq
	st.FetchingModels = true
	st.FetchErr = ""
	st.FetchResult = nil

	if m.isDemo() {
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
		st.FetchResult = &endpointFetchResult{Models: demoModels, LatencyMs: 42, UsedURL: urlStr}
		m.bumpEndpointTools(st)
		return
	}

	keyStr := strings.TrimSpace(apiKey)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		res, err := fetchModelsHTTP(ctx, proto, urlStr, keyStr)
		m.updateUI(func() {
			if st.FetchSeq != seq {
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
			st.FetchResult = &cp
			m.bumpEndpointTools(st)
		})
	}()
}

func (m *Module) probeEndpointAsync(st *endpointToolState, proto appcfg.Protocol, baseURL, apiKey string) {
	urlStr := strings.TrimSpace(baseURL)
	if urlStr == "" {
		st.ProbeResult = &endpointProbeResult{
			OK:     false,
			Detail: i18n.T("t_shared_ep_err_missing_url"),
		}
		m.bumpEndpointTools(st)
		return
	}
	st.ProbeSeq++
	seq := st.ProbeSeq
	st.Probing = true
	st.ProbeResult = nil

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

	keyStr := strings.TrimSpace(apiKey)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		res := probeEndpointHTTP(ctx, proto, urlStr, keyStr)
		m.updateUI(func() {
			if st.ProbeSeq != seq {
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
		cl.RawQuery = q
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
	if strings.HasSuffix(cleanPath, "/v1") || strings.HasSuffix(cleanPath, "/v1beta/openai") {
		add(cleanPath+"/models", "")
	} else {
		add(cleanPath+"/v1/models", "")
		add(cleanPath+"/models", "")
	}
	add("/v1/models", "")
	return out, nil
}

func endpointHTTPClient(timeout time.Duration) *http.Client {
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	return &http.Client{
		Timeout:   timeout,
		Transport: devnet.WrapTransport(devnet.SourceHTTP, tr),
	}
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
		for _, anthKey := range authModes {
			start := time.Now()
			req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
			if rerr != nil {
				lastErr = rerr
				continue
			}
			req.Header.Set("Accept", "application/json")
			applyProtocolAuthHeaders(req, proto, apiKey, anthKey)
			resp, derr := client.Do(req)
			if derr != nil {
				lastErr = derr
				break
			}
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				models := parseFetchedModelsJSON(raw)
				if len(models) > 0 {
					return endpointFetchResult{
						Models:    models,
						LatencyMs: int(time.Since(start).Milliseconds()),
						UsedURL:   target,
					}, nil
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

func parseFetchedModelsJSON(raw []byte) []fetchedModelItem {
	var payload struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
		Models []struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			DisplayName string `json:"displayName"`
		} `json:"models"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []fetchedModelItem
	add := func(id, disp string) {
		id = strings.TrimSpace(strings.TrimPrefix(id, "models/"))
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, fetchedModelItem{ID: id, DisplayName: strings.TrimSpace(disp)})
	}
	for _, d := range payload.Data {
		add(d.ID, d.DisplayName)
	}
	for _, item := range payload.Models {
		add(firstNonEmpty(item.ID, item.Name), item.DisplayName)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func probeEndpointHTTP(ctx context.Context, proto appcfg.Protocol, baseURL, apiKey string) endpointProbeResult {
	candidates, err := buildModelsCandidateURLs(baseURL, proto)
	if err != nil {
		return endpointProbeResult{OK: false, Detail: err.Error()}
	}
	client := endpointHTTPClient(12 * time.Second)
	target := candidates[0]
	start := time.Now()
	req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if rerr != nil {
		return endpointProbeResult{OK: false, Detail: rerr.Error(), UsedURL: target}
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
