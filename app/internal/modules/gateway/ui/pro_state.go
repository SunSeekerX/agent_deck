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
	"github.com/egoist/mygo/style"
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

// cachedOAuthCred pairs an extracted OAuth pool credential with its account expiry timestamp
// so fresh-before-stale ordering is preserved dynamically at request time without touching SQLite or DPAPI.
type cachedOAuthCred struct {
	cred      gateway.OAuthPoolCredential
	expiresAt time.Time
}

func buildOAuthPoolCacheMap(accounts []registry.SavedOAuthAccount) map[string][]cachedOAuthCred {
	byAgent := make(map[string][]cachedOAuthCred, len(oauthPoolSupportedAgents))
	for _, acc := range accounts {
		agentKey := normalizeOAuthPoolAgentKey(acc.AgentID)
		if agentKey == "" {
			continue
		}
		creds := savedAccountToOAuthPoolCredentials(acc)
		if len(creds) == 0 {
			continue
		}
		for _, cr := range creds {
			byAgent[agentKey] = append(byAgent[agentKey], cachedOAuthCred{
				cred:      cr,
				expiresAt: acc.ExpiresAt,
			})
		}
	}
	return byAgent
}

func lookupCachedOAuthPoolCreds(cache *map[string][]cachedOAuthCred, targetAgentID string, now time.Time) []gateway.OAuthPoolCredential {
	if cache == nil || len(*cache) == 0 {
		return nil
	}
	want := normalizeOAuthPoolAgentKey(targetAgentID)
	if want == "" {
		return nil
	}
	entries := (*cache)[want]
	if len(entries) == 0 {
		return nil
	}
	fresh := make([]gateway.OAuthPoolCredential, 0, len(entries))
	var stale []gateway.OAuthPoolCredential
	for _, entry := range entries {
		if !entry.expiresAt.IsZero() && now.After(entry.expiresAt) {
			stale = append(stale, entry.cred)
		} else {
			fresh = append(fresh, entry.cred)
		}
	}
	if len(stale) == 0 {
		return fresh
	}
	if len(fresh) == 0 {
		return stale
	}
	return append(fresh, stale...)
}

// refreshOAuthPoolCache synchronously reloads saved OAuth accounts and swaps the lock-free snapshot cache.
// Plaintext tokens stay strictly in-memory and are never logged or written back to disk.
func (m *Module) refreshOAuthPoolCache() *map[string][]cachedOAuthCred {
	var accounts []registry.SavedOAuthAccount
	if m.isDemo() {
		accounts = m.savedAccounts()
	} else {
		if dataDir := m.dataDir(); dataDir != "" {
			if list, err := registry.ListSavedAccounts(dataDir); err == nil && len(list) > 0 {
				accounts = list
			}
		}
		if len(accounts) == 0 {
			accounts = m.savedAccounts()
		}
	}
	snap := buildOAuthPoolCacheMap(accounts)
	m.oauthPoolCache.Store(&snap)
	m.oauthPoolCacheRev.Add(1)
	return &snap
}

// ensureGatewayOAuthPoolWired 惰性为本地网关挂载显式 OAuth 账号池提供器（严格仅在配置显式启用时触发）。
func (m *Module) ensureGatewayOAuthPoolWired() {
	if m.oauthPoolWired || m.gw == nil {
		return
	}
	m.oauthPoolWired = true
	m.syncGatewayOAuthPoolProvider()
}

// syncGatewayOAuthPoolProvider 立即刷新内存 OAuth 凭据快照缓存并向本地网关注册无锁读取回调。
func (m *Module) syncGatewayOAuthPoolProvider() {
	m.refreshOAuthPoolCache()
	if m.gw == nil {
		return
	}
	m.gw.SetOAuthPoolProvider(func(agentID string) []gateway.OAuthPoolCredential {
		return lookupCachedOAuthPoolCreds(m.oauthPoolCache.Load(), agentID, time.Now().UTC())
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
				AccountID   string `json:"account_id"`
			} `json:"tokens"`
		}
		if json.Unmarshal([]byte(raw), &doc) != nil {
			return nil
		}
		tok := ""
		baseURL := "https://api.openai.com/v1"
		var extraHeaders map[string]string
		if doc.Tokens != nil && strings.TrimSpace(doc.Tokens.AccessToken) != "" {
			tok = strings.TrimSpace(doc.Tokens.AccessToken)
			baseURL = "https://chatgpt.com/backend-api/codex"
			extraHeaders = map[string]string{"originator": "codex_cli_rs"}
			if acctID := strings.TrimSpace(doc.Tokens.AccountID); acctID != "" {
				extraHeaders["chatgpt-account-id"] = acctID
			}
		} else if strings.TrimSpace(doc.OpenAIAPIKey) != "" {
			tok = strings.TrimSpace(doc.OpenAIAPIKey)
		}
		if tok == "" {
			return nil
		}
		return []gateway.OAuthPoolCredential{{
			AccountID:    acc.ID,
			Label:        label,
			AgentID:      agentID,
			Provider:     "openai",
			BaseURL:      baseURL,
			Protocol:     appcfg.ProtocolOpenAIResponses,
			AuthHeader:   "Authorization",
			Token:        tok,
			ExtraHeaders: extraHeaders,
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
		ent, ok := registry.SavedGrokAuthEntry(acc)
		if !ok || ent.Key == "" {
			return nil
		}
		baseURL := "https://api.x.ai/v1"
		var extraHeaders map[string]string
		if ent.AuthMode == "oidc" {
			baseURL = "https://cli-chat-proxy.grok.com/v1"
			// 仅写入 cli-chat-proxy 认证中间件头；x-grok-client-version/identifier/mode 由协议驱动按入站优先、缺失补默认注入，避免覆盖客户端显式值。
			extraHeaders = map[string]string{
				"X-XAI-Token-Auth":       "xai-grok-cli",
				"x-authenticateresponse": "authenticate-response",
			}
		}
		return []gateway.OAuthPoolCredential{{
			AccountID:    acc.ID,
			Label:        label,
			AgentID:      agentID,
			Provider:     "xai",
			BaseURL:      baseURL,
			Protocol:     appcfg.ProtocolGrokResponses,
			AuthHeader:   "Authorization",
			Token:        ent.Key,
			ExtraHeaders: extraHeaders,
		}}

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

type gwRoutesCardKey struct {
	rev           uint64
	upstreamCnt   int
	routeCnt      int
	selectedDraft string
	locale        string
	privacyMask   bool
}

type gwLogBodiesKey struct {
	rev         uint64
	logBodies   bool
	captureCnt  int
	expandedID  string
	locale      string
	privacyMask bool
}

// renderGatewayModelRoutesCard 渲染全局精确模型路由（ModelRoutes: request_model -> upstream_id）配置卡。
func (m *Module) renderGatewayModelRoutesCard(p uikit.Palette) {
	routesKey := func() gwRoutesCardKey {
		m.listRev.Track()
		m.statusRev.Track()
		cfg := m.cfg()
		return gwRoutesCardKey{
			rev:           m.listRev.Peek(),
			upstreamCnt:   len(cfg.Gateway.Upstreams),
			routeCnt:      len(cfg.Gateway.ModelRoutes),
			selectedDraft: m.routeUpstreamDraft,
			locale:        i18n.Active(),
			privacyMask:   m.privacyMask(),
		}
	}

	card := ui.Column().Key("gw-pro-model-routes").Selectable().Style(style.Width(style.Fill), style.Padding(11, 14), style.Gap(8))
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.DynamicOn(routesKey, func(rk gwRoutesCardKey) {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
				ui.Text(i18n.T("t_gateway_pro_routes_title")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, fmt.Sprintf("%d", rk.routeCnt))
				ui.Text(i18n.T("t_gateway_pro_routes_desc")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
			})
		})

		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
			// 模型名称输入框独立于芯片刷新，仅在提交清空草稿时重置
			ui.DynamicOn(func() uint64 {
				m.listRev.Track()
				return m.routeDraftClearSeq
			}, func(_ uint64) {
				ui.Box().Style(style.Width(220)).Direction(ui.LeftToRight).Children(func() {
					uikit.RenderStyledInput(p, "gw-route-model-in", &m.routeModelDraft,
						i18n.T("t_gateway_pro_routes_model_ph"), i18n.T("t_gateway_pro_routes_model_aria"), false)
				})
			})

			ui.Text("->").Style(style.FontSize(p.FS(12)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.NoShrink(true))

			ui.DynamicOn(routesKey, func(_ gwRoutesCardKey) {
				cfg := m.cfg()
				upstreams := cfg.Gateway.Upstreams
				upNameByID := make(map[string]string, len(upstreams))
				for _, u := range upstreams {
					upNameByID[u.ID] = firstNonEmpty(u.Name, u.ID)
				}
				if m.routeUpstreamDraft == "" && len(upstreams) > 0 {
					m.routeUpstreamDraft = upstreams[0].ID
				}
				if len(upstreams) == 0 {
					ui.Text(i18n.T("t_gateway_pro_routes_no_upstreams")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
				} else {
					ui.Row().Style(style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
						for _, u := range upstreams {
							uID := u.ID
							uLabel := m.maskFreeText(firstNonEmpty(u.Name, u.ID))
							uikit.RenderToggleChip(p, "gw-rt-up-"+uID, uLabel, m.routeUpstreamDraft == uID, func() {
								m.routeUpstreamDraft = uID
								m.listRev.Bump()
							})
						}
					})
					uikit.RenderPrimaryAction(p, "gw-rt-add", uikit.IconPlus, i18n.T("t_gateway_pro_btn_add_route"), func() {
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
							m.routeDraftClearSeq++
							m.Reload()
							m.saveConfigAsync()
							m.listRev.Bump()
							m.toast(i18n.T("t_gateway_pro_routes_saved"), reqModel+" -> "+firstNonEmpty(upNameByID[targetUp], targetUp), "success")
						}
					})
				}
			})
		})

		ui.DynamicOn(routesKey, func(_ gwRoutesCardKey) {
			cfg := m.cfg()
			upstreams := cfg.Gateway.Upstreams
			upNameByID := make(map[string]string, len(upstreams))
			for _, u := range upstreams {
				upNameByID[u.ID] = firstNonEmpty(u.Name, u.ID)
			}
			keys := make([]string, 0, len(cfg.Gateway.ModelRoutes))
			for k := range cfg.Gateway.ModelRoutes {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			if len(keys) == 0 {
				ui.Text(i18n.T("t_gateway_pro_routes_empty")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
			} else {
				ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
					for _, rk := range keys {
						kCopy := rk
						targetID := cfg.Gateway.ModelRoutes[kCopy]
						targetLabel := m.maskFreeText(firstNonEmpty(upNameByID[targetID], targetID))
						ui.Row().Key("gw-rt-row-"+kCopy).Style(style.Width(style.Fill), style.Padding(6, 10), style.Gap(8), style.Radius(7), style.Background(p.SurfaceSub), style.Align(style.Center), style.Wrap(true)).Children(func() {
							ui.Text(kCopy).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(600))), style.TextColor(p.Text)).Direction(ui.LeftToRight)
							ui.Text("->").Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.TextMuted))
							uikit.RenderBadge(p, p.CyanSoft, p.Cyan, targetLabel)
							ui.Text(targetID).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
							ui.Spacer()
							uikit.RenderPillButton(p, "gw-rt-del-"+kCopy, uikit.IconTrash, i18n.T("t_gateway_pro_btn_delete"), false, func() {
								m.updateConfig(func(cf *appcfg.Config) {
									delete(cf.Gateway.ModelRoutes, kCopy)
								})
								m.Reload()
								m.saveConfigAsync()
								m.listRev.Bump()
								m.toast(i18n.T("t_gateway_pro_routes_deleted"), kCopy, "info")
							})
						})
					}
				})
			}
		})
	})
}

// renderGatewayOAuthPoolCard 渲染显式 OAuth 多账号轮转池卡片（默认严格关闭）。
func (m *Module) renderGatewayOAuthPoolCard(p uikit.Palette) {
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

	card := ui.Column().Key("gw-pro-oauth-pool").Selectable().Style(style.Width(style.Fill), style.Padding(11, 14), style.Gap(8))
	uikit.StyleCard(card, p, poolEnabled, false).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))

			ui.Text(i18n.T("t_gateway_pro_oauth_pool_title")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
			if poolEnabled {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_gateway_pro_oauth_pool_on"))
			} else {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_gateway_pro_oauth_pool_off"))
			}
			ui.Spacer()
			uikit.RenderPillButton(p, "gw-pool-inspect", uikit.IconEye, i18n.T("t_accounts_action_config"), false, func() {
				m.OpenOAuthPoolModal()
			})

			if poolEnabled {
				uikit.RenderPillButton(p, "gw-pool-rst", uikit.IconRefresh, i18n.T("t_gateway_pro_btn_reset_pool_cooldown"), false, func() {
					if m.gw != nil {
						m.gw.ResetOAuthPoolCooldowns()
					}
					m.toast(i18n.T("t_gateway_pro_pool_cooldown_reset"), "", "success")
				})

			}
			swVal := poolEnabled
			swSig := uikit.BindBool(&swVal, func(v bool) {
				m.updateConfig(func(cf *appcfg.Config) {
					cf.Gateway.OAuthPoolEnabled = v
				})
				m.syncGatewayOAuthPoolProvider()
				m.Reload()
				m.saveConfigAsync()
				m.listRev.Bump()
				m.modalRev.Bump()
			})
			ui.Switch(swSig, "").Key("gw-pool-master").
				Label(i18n.T("t_gateway_pro_oauth_pool_switch_a11y"))
		})

		ui.Text(i18n.T("t_gateway_pro_oauth_pool_desc")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))

		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {

			ui.Text(i18n.T("t_gateway_pro_oauth_pool_agents_label")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true))
			for _, ag := range oauthPoolSupportedAgents {
				agID := ag.ID
				cnt := savedCountByAgent[agID]
				lbl := fmt.Sprintf("%s (%d)", ag.Label, cnt)
				active := enabledSet[agID]
				uikit.RenderToggleChip(p, "gw-pool-ag-"+agID, lbl, active, func() {
					m.toggleOAuthPoolAgent(agID)
				})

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
	m.listRev.Bump()
	m.modalRev.Bump()
}

// renderGatewayLogBodiesCard 渲染网关请求/响应体脱敏抓包调试面板（LogBodies，最多 50 条）。
func (m *Module) renderGatewayLogBodiesCard(p uikit.Palette) {
	capKey := func() gwLogBodiesKey {
		m.listRev.Track()
		m.statusRev.Track()
		cfg := m.cfg()
		cnt := 0
		if m.gw != nil {
			cnt = len(m.gw.RecentCapturedBodies())
		}
		return gwLogBodiesKey{
			rev:         m.listRev.Peek(),
			logBodies:   cfg.Gateway.LogBodies,
			captureCnt:  cnt,
			expandedID:  m.expandedCaptureID,
			locale:      i18n.Active(),
			privacyMask: m.privacyMask(),
		}
	}

	card := ui.Column().Key("gw-pro-log-bodies").Selectable().Style(style.Width(style.Fill), style.Padding(10, 14), style.Gap(8), style.NoShrink(true))
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.DynamicOn(capKey, func(ck gwLogBodiesKey) {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				ui.Icon(uikit.IconCode).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Cyan), style.NoShrink(true))
				ui.Text(i18n.T("t_gateway_pro_log_bodies_title")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
				uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("%d/50", ck.captureCnt))
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_gateway_pro_log_bodies_redacted_badge"))
				ui.Spacer()
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Text(i18n.T("t_gateway_pro_log_bodies_switch")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
					logBodies := ck.logBodies
					logBodiesSig := uikit.BindBool(&logBodies, func(v bool) {
						m.updateConfig(func(cf *appcfg.Config) {
							cf.Gateway.LogBodies = v
						})
						m.Reload()
						m.saveConfigAsync()
						m.listRev.Bump()
					})
					ui.Switch(logBodiesSig, "").Key("gw-log-bodies-sw").
						Label(i18n.T("t_gateway_pro_log_bodies_switch_a11y"))
				})
				if ck.captureCnt > 0 {
					uikit.RenderPillButton(p, "gw-cap-clear", uikit.IconTrash, i18n.T("t_gateway_pro_btn_clear_captures"), false, func() {
						if m.gw != nil {
							m.gw.ClearCapturedBodies()
						}
						m.expandedCaptureID = ""
						m.listRev.Bump()
						m.toast(i18n.T("t_gateway_pro_captures_cleared"), "", "info")
					})
				}
			})
		})

		ui.Show(func() bool {
			m.listRev.Track()
			m.statusRev.Track()
			return m.gw == nil || len(m.gw.RecentCapturedBodies()) == 0
		}, func() {
			ui.Text(func() string {
				m.listRev.Track()
				m.statusRev.Track()
				if !m.cfg().Gateway.LogBodies {
					return i18n.T("t_gateway_pro_log_bodies_off_hint")
				}
				return i18n.T("t_gateway_pro_log_bodies_empty")
			}).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
		})

		// 抓包列表 ScrollView 挂载在 DynamicOn 外部，展开抓包详情绝不滚回顶部
		ui.Show(func() bool {
			m.listRev.Track()
			m.statusRev.Track()
			return m.gw != nil && len(m.gw.RecentCapturedBodies()) > 0
		}, func() {
			ui.ScrollView().Key("gw-cap-scroll").Style(style.Width(style.Fill), style.MaxHeight(260)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
					ui.DynamicOn(capKey, func(_ gwLogBodiesKey) {
						var records []gateway.CapturedBodyRecord
						if m.gw != nil {
							records = m.gw.RecentCapturedBodies()
						}
						loc := m.cfg().EffectiveLocation()
						for _, rec := range records {
							rCopy := rec
							expanded := m.expandedCaptureID == rCopy.ID
							stBg, stFg := p.SuccessSoft, p.Success
							if rCopy.StatusCode >= 400 || rCopy.StatusCode == 0 {
								stBg, stFg = p.DangerSoft, p.Danger
							}

							itemBox := ui.Column().Key("gw-cap-"+rCopy.ID).Style(style.Width(style.Fill), style.Radius(7), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border))
							itemBox.Children(func() {
								displayPath := m.maskEndpoint(rCopy.Path)
								hdr := ui.ButtonBase().Key("gw-cap-hdr-"+rCopy.ID).Style(style.Width(style.Fill), style.Padding(6, 10), style.Gap(8), style.Align(style.Center), style.Cursor(style.CursorPointer)).Label(displayPath)
								hdr.Children(func() {
									chev := uikit.IconChevronRight
									if expanded {
										chev = uikit.IconChevronDown
									}
									ui.Icon(chev).Style(uikit.SizeAttr(11, 11), style.TextColor(p.TextMuted), style.NoShrink(true))
									ui.Text(uikit.FormatShortTime(rCopy.Timestamp, loc)).Style(style.Width(66), style.NoShrink(true), style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
									uikit.RenderBadge(p, stBg, stFg, fmt.Sprintf("%d", rCopy.StatusCode))
									uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, rCopy.Method)
									ui.Text(displayPath).Style(style.Grow(1), style.MinWidth(80), style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
									if rCopy.RequestModel != "" {
										uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, rCopy.RequestModel)
									}
									if rCopy.Truncated {
										uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_gateway_pro_cap_truncated"))
									}
									ui.Textf("%dms", rCopy.LatencyMs).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.Cyan)).Direction(ui.LeftToRight)
								})
								hdr.OnClick(m.listRev.Action(func() {
									if expanded {
										m.expandedCaptureID = ""
									} else {
										m.expandedCaptureID = rCopy.ID
									}
								}))

								if expanded {
									ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
									ui.Column().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(8), style.Background(p.Card)).Children(func() {
										ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
											ui.Text(i18n.T("t_gateway_pro_cap_req_label")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
											ui.Spacer()
											uikit.RenderPillButton(p, "gw-cap-cpreq-"+rCopy.ID, uikit.IconCopy, i18n.T("t_gateway_pro_btn_copy_req"), false, func() {
												m.copyToClipboard(i18n.T("t_gateway_pro_cap_req_label"), rCopy.RequestBody)
											})
											uikit.RenderPillButton(p, "gw-cap-cpresp-"+rCopy.ID, uikit.IconCopy, i18n.T("t_gateway_pro_btn_copy_resp"), false, func() {
												m.copyToClipboard(i18n.T("t_gateway_pro_cap_resp_label"), rCopy.ResponseBody)
											})
										})
										ui.Box().Style(style.Width(style.Fill), style.Padding(7, 9), style.Radius(6), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Divider)).Direction(ui.LeftToRight).Children(func() {
											reqPreview := uikit.TruncateText(m.maskConfigText(firstNonEmpty(rCopy.RequestBody, i18n.T("t_gateway_pro_cap_empty_body"))), 1200)
											ui.Text(reqPreview).Selectable().Style(style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontSize(p.FS(10.5)), style.TextColor(p.TextSecondary))
										})
										ui.Text(i18n.T("t_gateway_pro_cap_resp_label")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
										ui.Box().Style(style.Width(style.Fill), style.Padding(7, 9), style.Radius(6), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Divider)).Direction(ui.LeftToRight).Children(func() {
											respPreview := uikit.TruncateText(m.maskConfigText(firstNonEmpty(rCopy.ResponseBody, i18n.T("t_gateway_pro_cap_empty_body"))), 1200)
											ui.Text(respPreview).Selectable().Style(style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontSize(p.FS(10.5)), style.TextColor(p.TextSecondary))
										})
									})
								}
							})
						}
					})
				})
			})
		})
	})
}
