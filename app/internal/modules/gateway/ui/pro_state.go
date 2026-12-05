package ui

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/gateway"
	"github.com/egoist/mygo/ui"
)

// ==================== 本地网关高级治理：ModelRoutes + OAuth 账号池 + LogBodies ====================

var (
	oauthPoolSupportedAgents = []struct {
		ID    string
		Label string
	}{
		{"claude", "Claude"},
		{"codex", "Codex"},
		{"kiro", "Kiro"},
		{"grokbuild", "Grok"},
		{"opencode", "OpenCode"},
	}

	awsRegionPattern = regexp.MustCompile("^[a-z]{2}(-[a-z]+)+-[0-9]+$")
)

// ensureGatewayOAuthPoolWired 惰性为本地网关挂载显式 OAuth 账号池提供器（严格仅在配置显式启用时触发）。
func (m *Module) ensureGatewayOAuthPoolWired() {
	if m.oauthPoolWired || m.gw == nil {
		return
	}
	m.oauthPoolWired = true
	m.syncGatewayOAuthPoolProvider()
}

// syncGatewayOAuthPoolProvider 向本地网关注册并发安全的 OAuth 账号池凭证提取回调。
func (m *Module) syncGatewayOAuthPoolProvider() {
	if m.gw == nil {
		return
	}
	if m.isDemo() {
		snap := m.savedAccounts()
		m.gw.SetOAuthPoolProvider(func(agentID string) []gateway.OAuthPoolCredential {
			return extractOAuthPoolCredsFromAccounts(snap, agentID)
		})
		return
	}
	dataDir := m.dataDir()
	m.gw.SetOAuthPoolProvider(func(agentID string) []gateway.OAuthPoolCredential {
		if dataDir != "" {
			if accounts, err := registry.ListSavedAccounts(dataDir); err == nil && len(accounts) > 0 {
				return extractOAuthPoolCredsFromAccounts(accounts, agentID)
			}
		}
		if fallback := m.savedAccounts(); len(fallback) > 0 {
			return extractOAuthPoolCredsFromAccounts(fallback, agentID)
		}
		return nil
	})
}

func normalizeOAuthPoolAgentKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.LastIndexByte(s, ':'); idx >= 0 && idx < len(s)-1 {
		s = s[idx+1:]
	}
	if s == "grok" {
		return "grokbuild"
	}
	return s
}

func resolveKiroRegion(raw string) (string, bool) {
	r := strings.ToLower(strings.TrimSpace(raw))
	if r == "" {
		return "us-east-1", true
	}
	if len(r) > 32 || !awsRegionPattern.MatchString(r) {
		return "", false
	}
	return r, true
}

func extractOAuthPoolCredsFromAccounts(accounts []registry.SavedOAuthAccount, targetAgentID string) []gateway.OAuthPoolCredential {
	want := normalizeOAuthPoolAgentKey(targetAgentID)
	if want == "" {
		return nil
	}
	var fresh, stale []gateway.OAuthPoolCredential
	now := time.Now().UTC()
	for _, acc := range accounts {
		if normalizeOAuthPoolAgentKey(acc.AgentID) != want {
			continue
		}
		creds := savedAccountToOAuthPoolCredentials(acc)
		if len(creds) == 0 {
			continue
		}
		if !acc.ExpiresAt.IsZero() && now.After(acc.ExpiresAt) {
			stale = append(stale, creds...)
		} else {
			fresh = append(fresh, creds...)
		}
	}
	return append(fresh, stale...)
}

func savedAccountToOAuthPoolCredentials(acc registry.SavedOAuthAccount) []gateway.OAuthPoolCredential {
	agentID := normalizeOAuthPoolAgentKey(acc.AgentID)
	label := firstNonEmpty(strings.TrimSpace(acc.Note), strings.TrimSpace(acc.Account), acc.ID)

	findFile := func(relKey string) string {
		for _, f := range acc.Files {
			if f.RelKey == relKey {
				return f.Content
			}
		}
		return ""
	}

	switch agentID {
	case "claude":
		raw := findFile("claude_credentials")
		if raw == "" {
			return nil
		}
		var doc struct {
			ClaudeAiOauth *struct {
				AccessToken string `json:"accessToken"`
			} `json:"claudeAiOauth"`
			AccessToken string `json:"access_token"`
		}
		if json.Unmarshal([]byte(raw), &doc) != nil {
			return nil
		}
		tok := strings.TrimSpace(doc.AccessToken)
		if doc.ClaudeAiOauth != nil && strings.TrimSpace(doc.ClaudeAiOauth.AccessToken) != "" {
			tok = strings.TrimSpace(doc.ClaudeAiOauth.AccessToken)
		}
		if tok == "" {
			return nil
		}
		return []gateway.OAuthPoolCredential{{
			AccountID:  acc.ID,
			Label:      label,
			AgentID:    agentID,
			Provider:   "anthropic",
			BaseURL:    "https://api.anthropic.com",
			Protocol:   appcfg.ProtocolAnthropicMessages,
			AuthHeader: "Authorization",
			Token:      tok,
		}}

	case "codex":
		raw := findFile("codex_auth")
		if raw == "" {
			return nil
		}
		var doc struct {
			OpenAIAPIKey string `json:"OPENAI_API_KEY"`
			Tokens       *struct {
				AccessToken string `json:"access_token"`
			} `json:"tokens"`
		}
		if json.Unmarshal([]byte(raw), &doc) != nil {
			return nil
		}
		tok := ""
		baseURL := "https://api.openai.com/v1"
		if doc.Tokens != nil && strings.TrimSpace(doc.Tokens.AccessToken) != "" {
			tok = strings.TrimSpace(doc.Tokens.AccessToken)
			baseURL = "https://chatgpt.com/backend-api/codex"
		} else if strings.TrimSpace(doc.OpenAIAPIKey) != "" {
			tok = strings.TrimSpace(doc.OpenAIAPIKey)
		}
		if tok == "" {
			return nil
		}
		return []gateway.OAuthPoolCredential{{
			AccountID:  acc.ID,
			Label:      label,
			AgentID:    agentID,
			Provider:   "openai",
			BaseURL:    baseURL,
			Protocol:   appcfg.ProtocolOpenAIResponses,
			AuthHeader: "Authorization",
			Token:      tok,
		}}

	case "gemini", "antigravity":
		// Gemini CLI (Code Assist) 与 Antigravity (CCPA/AICode) 原生 OAuth 令牌不兼容公开 generativelanguage.googleapis.com，严禁错配转发。
		return nil

	case "kiro":
		tok := ""
		rawRegion := ""
		if raw := findFile("kiro_token"); raw != "" {
			var doc struct {
				AccessToken string `json:"accessToken"`
				Region      string `json:"region"`
				ProfileArn  string `json:"profileArn"`
			}
			if json.Unmarshal([]byte(raw), &doc) == nil {
				tok = strings.TrimSpace(doc.AccessToken)
				rawRegion = strings.TrimSpace(doc.Region)
			}
		}
		if tok == "" {
			if raw := findFile("kiro_cli_sqlite"); raw != "" {
				var snap struct {
					AuthKV map[string]string `json:"authKv"`
					State  map[string]string `json:"state"`
				}
				if json.Unmarshal([]byte(raw), &snap) == nil {
					if rawTok := strings.TrimSpace(snap.AuthKV["kirocli:social:token"]); rawTok != "" {
						var st struct {
							AccessToken string `json:"access_token"`
							Region      string `json:"region"`
						}
						if json.Unmarshal([]byte(rawTok), &st) == nil {
							tok = strings.TrimSpace(st.AccessToken)
							rawRegion = firstNonEmpty(st.Region, rawRegion)
						}
					}
					if tok == "" {
						if rawTok := strings.TrimSpace(snap.AuthKV["kirocli:odic:token"]); rawTok != "" {
							var ot struct {
								AccessToken string `json:"access_token"`
								Region      string `json:"region"`
							}
							if json.Unmarshal([]byte(rawTok), &ot) == nil {
								tok = strings.TrimSpace(ot.AccessToken)
								rawRegion = firstNonEmpty(ot.Region, rawRegion)
							}
						}
					}
					if rawRegion == "" {
						rawRegion = strings.TrimSpace(snap.State["auth.idc.region"])
					}
				}
			}
		}
		if tok == "" {
			return nil
		}
		region, validRegion := resolveKiroRegion(rawRegion)
		if !validRegion {
			return nil
		}
		return []gateway.OAuthPoolCredential{{
			AccountID:  acc.ID,
			Label:      label,
			AgentID:    agentID,
			Provider:   "kiro",
			BaseURL:    "https://codewhisperer." + region + ".amazonaws.com",
			Protocol:   appcfg.ProtocolKiroEventStream,
			AuthHeader: "Authorization",
			Token:      tok,
		}}

	case "grokbuild":
		raw := findFile("grok_auth")
		if raw == "" {
			return nil
		}
		var entries map[string]struct {
			Key string `json:"key"`
		}
		if json.Unmarshal([]byte(raw), &entries) != nil || len(entries) == 0 {
			return nil
		}
		keys := make([]string, 0, len(entries))
		for k := range entries {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if tok := strings.TrimSpace(entries[k].Key); tok != "" {
				return []gateway.OAuthPoolCredential{{
					AccountID:  acc.ID,
					Label:      label,
					AgentID:    agentID,
					Provider:   "xai",
					BaseURL:    "https://api.x.ai/v1",
					Protocol:   appcfg.ProtocolGrokResponses,
					AuthHeader: "Authorization",
					Token:      tok,
				}}
			}
		}

	case "opencode":
		raw := findFile("opencode_auth")
		if raw == "" {
			return nil
		}
		var entries map[string]struct {
			Type   string `json:"type"`
			Access string `json:"access"`
			Key    string `json:"key"`
		}
		if json.Unmarshal([]byte(raw), &entries) != nil || len(entries) == 0 {
			return nil
		}
		providerKeys := make([]string, 0, len(entries))
		for k := range entries {
			providerKeys = append(providerKeys, k)
		}
		sort.Strings(providerKeys)

		creds := make([]gateway.OAuthPoolCredential, 0, len(providerKeys))
		seenProviders := make(map[string]bool, len(providerKeys))
		for _, rawKey := range providerKeys {
			ent := entries[rawKey]
			provKey := strings.ToLower(strings.TrimSpace(rawKey))
			entryType := strings.ToLower(strings.TrimSpace(ent.Type))

			var (
				tok      string
				isAPIKey bool
			)
			switch entryType {
			case "api":
				tok = strings.TrimSpace(ent.Key)
				isAPIKey = true
			case "oauth":
				tok = strings.TrimSpace(ent.Access)
				isAPIKey = false
			case "":
				if v := strings.TrimSpace(ent.Access); v != "" {
					tok = v
					isAPIKey = false
				} else if v := strings.TrimSpace(ent.Key); v != "" {
					tok = v
					isAPIKey = true
				}
			default:
				continue
			}
			if tok == "" {
				continue
			}

			switch provKey {
			case "openai":
				if seenProviders["openai"] {
					continue
				}
				seenProviders["openai"] = true
				baseURL := "https://chatgpt.com/backend-api/codex"
				if isAPIKey {
					baseURL = "https://api.openai.com/v1"
				}
				creds = append(creds, gateway.OAuthPoolCredential{
					AccountID:  acc.ID + ":openai",
					Label:      label + " (OpenAI)",
					AgentID:    agentID,
					Provider:   "openai",
					BaseURL:    baseURL,
					Protocol:   appcfg.ProtocolOpenAIResponses,
					AuthHeader: "Authorization",
					Token:      tok,
				})
			case "anthropic":
				if seenProviders["anthropic"] {
					continue
				}
				seenProviders["anthropic"] = true
				authHeader := "Authorization"
				if isAPIKey {
					authHeader = "x-api-key"
				}
				creds = append(creds, gateway.OAuthPoolCredential{
					AccountID:  acc.ID + ":anthropic",
					Label:      label + " (Anthropic)",
					AgentID:    agentID,
					Provider:   "anthropic",
					BaseURL:    "https://api.anthropic.com",
					Protocol:   appcfg.ProtocolAnthropicMessages,
					AuthHeader: authHeader,
					Token:      tok,
				})
			case "xai", "grok":
				if seenProviders["xai"] {
					continue
				}
				seenProviders["xai"] = true
				creds = append(creds, gateway.OAuthPoolCredential{
					AccountID:  acc.ID + ":xai",
					Label:      label + " (xAI)",
					AgentID:    agentID,
					Provider:   "xai",
					BaseURL:    "https://api.x.ai/v1",
					Protocol:   appcfg.ProtocolGrokResponses,
					AuthHeader: "Authorization",
					Token:      tok,
				})
			default:
				// 其他或未知提供商（如 google / google-vertex / amazon-bedrock / openrouter 等）一律跳过，绝不跨厂商错发凭据。
				continue
			}
		}
		return creds
	}
	return nil
}

// renderGatewayModelRoutesCard 渲染全局精确模型路由（ModelRoutes: request_model -> upstream_id）配置卡。
func (m *Module) renderGatewayModelRoutesCard(c *ui.Context, p uikit.Palette) {
	cfg := m.cfg()
	upstreams := cfg.Gateway.Upstreams
	upNameByID := make(map[string]string, len(upstreams))
	for _, u := range upstreams {
		upNameByID[u.ID] = firstNonEmpty(u.Name, u.ID)
	}
	if m.routeUpstreamDraft == "" && len(upstreams) > 0 {
		m.routeUpstreamDraft = upstreams[0].ID
	}

	keys := make([]string, 0, len(cfg.Gateway.ModelRoutes))
	for k := range cfg.Gateway.ModelRoutes {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	card := ui.Column(c.Key("gw-pro-model-routes")).Selectable().FillWidth().Padding(11, 14).Gap(8)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconLayers).Size(14, 14).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_gateway_pro_routes_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, fmt.Sprintf("%d", len(keys)))
			ui.Text(c, i18n.T("t_gateway_pro_routes_desc")).FontSize(p.FS(11)).TextColor(p.TextMuted)
		})

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Box(c).Width(220).Direction(ui.LeftToRight).Children(func() {
				uikit.RenderStyledInput(c, p, "gw-route-model-in", &m.routeModelDraft,
					i18n.T("t_gateway_pro_routes_model_ph"), i18n.T("t_gateway_pro_routes_model_aria"), false)
			})
			ui.Text(c, "->").FontSize(p.FS(12)).Font(p.Mono()).TextColor(p.TextMuted).Shrink(0)
			if len(upstreams) == 0 {
				ui.Text(c, i18n.T("t_gateway_pro_routes_no_upstreams")).FontSize(p.FS(11)).TextColor(p.TextMuted)
			} else {
				ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
					for _, u := range upstreams {
						uID := u.ID
						uLabel := firstNonEmpty(u.Name, u.ID)
						if uikit.RenderToggleChip(c, p, "gw-rt-up-"+uID, uLabel, m.routeUpstreamDraft == uID) {
							m.routeUpstreamDraft = uID
						}
					}
				})
				if uikit.RenderPrimaryAction(c, p, "gw-rt-add", uikit.IconPlus, i18n.T("t_gateway_pro_btn_add_route")) {
					reqModel := strings.TrimSpace(m.routeModelDraft)
					targetUp := strings.TrimSpace(m.routeUpstreamDraft)
					if reqModel == "" || targetUp == "" {
						m.toast(i18n.T("t_gateway_pro_routes_missing_fields"), "", "warning")
					} else {
						m.updateConfig(func(cf *appcfg.Config) {
							if cf.Gateway.ModelRoutes == nil {
								cf.Gateway.ModelRoutes = make(map[string]string)
							}
							cf.Gateway.ModelRoutes[reqModel] = targetUp
						})
						m.routeModelDraft = ""
						m.Reload()
						m.saveConfigAsync()
						m.toast(i18n.T("t_gateway_pro_routes_saved"), reqModel+" -> "+firstNonEmpty(upNameByID[targetUp], targetUp), "success")
					}
				}
			}
		})

		if len(keys) == 0 {
			ui.Text(c, i18n.T("t_gateway_pro_routes_empty")).FontSize(p.FS(11)).TextColor(p.TextMuted)
		} else {
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				for _, rk := range keys {
					kCopy := rk
					targetID := cfg.Gateway.ModelRoutes[kCopy]
					targetLabel := firstNonEmpty(upNameByID[targetID], targetID)
					ui.Row(c.Key("gw-rt-row-"+kCopy)).FillWidth().Padding(6, 10).Gap(8).Radius(7).
						Background(p.SurfaceSub).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Text(c, kCopy).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).
							TextColor(p.Text).Direction(ui.LeftToRight)
						ui.Text(c, "->").FontSize(p.FS(11)).Font(p.Mono()).TextColor(p.TextMuted)
						uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, targetLabel)
						ui.Text(c, targetID).FontSize(p.FS(10)).Font(p.Mono()).TextColor(p.TextMuted).Direction(ui.LeftToRight)
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "gw-rt-del-"+kCopy, uikit.IconTrash, i18n.T("t_gateway_pro_btn_delete"), false) {
							m.updateConfig(func(cf *appcfg.Config) {
								delete(cf.Gateway.ModelRoutes, kCopy)
							})
							m.Reload()
							m.saveConfigAsync()
							m.toast(i18n.T("t_gateway_pro_routes_deleted"), kCopy, "info")
						}
					})
				}
			})
		}
	})
}

// renderGatewayOAuthPoolCard 渲染显式 OAuth 多账号轮转池卡片（默认严格关闭）。
func (m *Module) renderGatewayOAuthPoolCard(c *ui.Context, p uikit.Palette) {
	m.ensureGatewayOAuthPoolWired()
	cfg := m.cfg()
	poolEnabled := cfg.Gateway.OAuthPoolEnabled
	enabledSet := make(map[string]bool, len(cfg.Gateway.OAuthPoolAgents))
	for _, id := range cfg.Gateway.OAuthPoolAgents {
		if norm := normalizeOAuthPoolAgentKey(id); norm != "" {
			enabledSet[norm] = true
		}
	}
	savedCountByAgent := make(map[string]int)
	for _, acc := range m.savedAccounts() {
		if norm := normalizeOAuthPoolAgentKey(acc.AgentID); norm != "" {
			savedCountByAgent[norm]++
		}
	}

	card := ui.Column(c.Key("gw-pro-oauth-pool")).Selectable().FillWidth().Padding(11, 14).Gap(8)
	uikit.StyleCard(card, p, poolEnabled, false).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconShield).Size(14, 14).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_gateway_pro_oauth_pool_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			if poolEnabled {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_gateway_pro_oauth_pool_on"))
			} else {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_gateway_pro_oauth_pool_off"))
			}
			ui.Spacer(c)
			if uikit.RenderPillButton(c, p, "gw-pool-inspect", uikit.IconEye, i18n.T("t_accounts_action_config"), false) {
				m.OpenOAuthPoolModal()
			}
			if poolEnabled {
				if uikit.RenderPillButton(c, p, "gw-pool-rst", uikit.IconRefresh, i18n.T("t_gateway_pro_btn_reset_pool_cooldown"), false) {
					if m.gw != nil {
						m.gw.ResetOAuthPoolCooldowns()
					}
					m.toast(i18n.T("t_gateway_pro_pool_cooldown_reset"), "", "success")
				}
			}
			swVal := poolEnabled
			if ui.Switch(c.Key("gw-pool-master"), &swVal).
				Label(i18n.T("t_gateway_pro_oauth_pool_switch_a11y")).Changed() {
				m.updateConfig(func(cf *appcfg.Config) {
					cf.Gateway.OAuthPoolEnabled = swVal
				})
				m.syncGatewayOAuthPoolProvider()
				m.Reload()
				m.saveConfigAsync()
			}
		})

		ui.Text(c, i18n.T("t_gateway_pro_oauth_pool_desc")).FontSize(p.FS(11)).TextColor(p.TextSecondary)

		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Text(c, i18n.T("t_gateway_pro_oauth_pool_agents_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
			for _, ag := range oauthPoolSupportedAgents {
				agID := ag.ID
				cnt := savedCountByAgent[agID]
				lbl := fmt.Sprintf("%s (%d)", ag.Label, cnt)
				active := enabledSet[agID]
				if uikit.RenderToggleChip(c, p, "gw-pool-ag-"+agID, lbl, active) {
					m.toggleOAuthPoolAgent(agID)
				}
			}
		})
	})
}

func (m *Module) toggleOAuthPoolAgent(agentID string) {
	cfg := m.cfg()
	enabledSet := make(map[string]bool, len(cfg.Gateway.OAuthPoolAgents))
	for _, id := range cfg.Gateway.OAuthPoolAgents {
		if norm := normalizeOAuthPoolAgentKey(id); norm != "" {
			enabledSet[norm] = true
		}
	}
	norm := normalizeOAuthPoolAgentKey(agentID)
	if enabledSet[norm] {
		delete(enabledSet, norm)
	} else {
		enabledSet[norm] = true
	}
	next := make([]string, 0, len(enabledSet))
	for _, item := range oauthPoolSupportedAgents {
		if enabledSet[item.ID] {
			next = append(next, item.ID)
		}
	}
	m.updateConfig(func(cf *appcfg.Config) {
		cf.Gateway.OAuthPoolAgents = next
	})
	m.syncGatewayOAuthPoolProvider()
	m.Reload()
	m.saveConfigAsync()
}

// renderGatewayLogBodiesCard 渲染网关请求/响应体脱敏抓包调试面板（LogBodies，最多 50 条）。
func (m *Module) renderGatewayLogBodiesCard(c *ui.Context, p uikit.Palette) {
	cfg := m.cfg()
	var records []gateway.CapturedBodyRecord
	if m.gw != nil {
		records = m.gw.RecentCapturedBodies()
	}

	card := ui.Column(c.Key("gw-pro-log-bodies")).Selectable().FillWidth().Padding(10, 14).Gap(8).Shrink(0)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconCode).Size(14, 14).TextColor(p.Cyan).Shrink(0)
			ui.Text(c, i18n.T("t_gateway_pro_log_bodies_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("%d/50", len(records)))
			uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_gateway_pro_log_bodies_redacted_badge"))
			ui.Spacer(c)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("t_gateway_pro_log_bodies_switch")).FontSize(p.FS(11)).TextColor(p.TextSecondary)
				logBodies := cfg.Gateway.LogBodies
				if ui.Switch(c.Key("gw-log-bodies-sw"), &logBodies).
					Label(i18n.T("t_gateway_pro_log_bodies_switch_a11y")).Changed() {
					m.updateConfig(func(cf *appcfg.Config) {
						cf.Gateway.LogBodies = logBodies
					})
					m.Reload()
					m.saveConfigAsync()
				}
			})
			if len(records) > 0 {
				if uikit.RenderPillButton(c, p, "gw-cap-clear", uikit.IconTrash, i18n.T("t_gateway_pro_btn_clear_captures"), false) {
					if m.gw != nil {
						m.gw.ClearCapturedBodies()
					}
					m.expandedCaptureID = ""
					m.toast(i18n.T("t_gateway_pro_captures_cleared"), "", "info")
				}
			}
		})

		if !cfg.Gateway.LogBodies && len(records) == 0 {
			ui.Text(c, i18n.T("t_gateway_pro_log_bodies_off_hint")).FontSize(p.FS(11)).TextColor(p.TextMuted)
			return
		}
		if len(records) == 0 {
			ui.Text(c, i18n.T("t_gateway_pro_log_bodies_empty")).FontSize(p.FS(11)).TextColor(p.TextMuted)
			return
		}

		ui.Scroll(c).FillWidth().MaxHeight(260).Children(func() {
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				for _, rec := range records {
					rCopy := rec
					expanded := m.expandedCaptureID == rCopy.ID
					stBg, stFg := p.SuccessSoft, p.Success
					if rCopy.StatusCode >= 400 || rCopy.StatusCode == 0 {
						stBg, stFg = p.DangerSoft, p.Danger
					}
					itemBox := ui.Column(c.Key("gw-cap-"+rCopy.ID)).FillWidth().Radius(7).
						Background(p.SurfaceSub).Border(1, p.Border)
					itemBox.Children(func() {
						hdr := ui.ButtonBase(c.Key("gw-cap-hdr-"+rCopy.ID)).FillWidth().Padding(6, 10).Gap(8).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(rCopy.Path)
						hdr.Children(func() {
							chev := uikit.IconChevronRight
							if expanded {
								chev = uikit.IconChevronDown
							}
							ui.Icon(c, chev).Size(11, 11).TextColor(p.TextMuted).Shrink(0)
							ui.Text(c, m.formatShortTime(rCopy.Timestamp)).Width(66).Shrink(0).
								FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).Direction(ui.LeftToRight)
							uikit.RenderBadge(c, p, stBg, stFg, fmt.Sprintf("%d", rCopy.StatusCode))
							uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, rCopy.Method)
							ui.Text(c, rCopy.Path).Grow(1).MinWidth(80).FontSize(p.FS(11)).Font(p.Mono()).
								TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
							if rCopy.RequestModel != "" {
								uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, rCopy.RequestModel)
							}
							if rCopy.Truncated {
								uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.T("t_gateway_pro_cap_truncated"))
							}
							ui.Textf(c, "%dms", rCopy.LatencyMs).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.Cyan).Direction(ui.LeftToRight)
						})
						if hdr.Clicked() {
							if expanded {
								m.expandedCaptureID = ""
							} else {
								m.expandedCaptureID = rCopy.ID
							}
						}

						if expanded {
							ui.Box(c).Height(1).FillWidth().Background(p.Divider)
							ui.Column(c).FillWidth().Padding(8, 10).Gap(8).Background(p.Card).Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
									ui.Text(c, i18n.T("t_gateway_pro_cap_req_label")).FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Text)
									ui.Spacer(c)
									if uikit.RenderPillButton(c, p, "gw-cap-cpreq-"+rCopy.ID, uikit.IconCopy, i18n.T("t_gateway_pro_btn_copy_req"), false) {
										m.copyToClipboard(i18n.T("t_gateway_pro_cap_req_label"), rCopy.RequestBody)
									}
									if uikit.RenderPillButton(c, p, "gw-cap-cpresp-"+rCopy.ID, uikit.IconCopy, i18n.T("t_gateway_pro_btn_copy_resp"), false) {
										m.copyToClipboard(i18n.T("t_gateway_pro_cap_resp_label"), rCopy.ResponseBody)
									}
								})
								ui.Box(c).FillWidth().Padding(7, 9).Radius(6).Background(p.SurfaceSub).Border(1, p.Divider).Direction(ui.LeftToRight).Children(func() {
									reqPreview := uikit.TruncateText(firstNonEmpty(rCopy.RequestBody, i18n.T("t_gateway_pro_cap_empty_body")), 1200)
									ui.Text(c, reqPreview).Selectable().Font(p.Mono()).FontWeight(p.MonoWeight()).FontSize(p.FS(10.5)).TextColor(p.TextSecondary)
								})
								ui.Text(c, i18n.T("t_gateway_pro_cap_resp_label")).FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Text)
								ui.Box(c).FillWidth().Padding(7, 9).Radius(6).Background(p.SurfaceSub).Border(1, p.Divider).Direction(ui.LeftToRight).Children(func() {
									respPreview := uikit.TruncateText(firstNonEmpty(rCopy.ResponseBody, i18n.T("t_gateway_pro_cap_empty_body")), 1200)
									ui.Text(c, respPreview).Selectable().Font(p.Mono()).FontWeight(p.MonoWeight()).FontSize(p.FS(10.5)).TextColor(p.TextSecondary)
								})
							})
						}
					})
				}
			})
		})
	})
}
