package ui

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// agentUpdateModalState 持有单个 Agent 的官方版本对比与一键官方更新弹窗状态。
type agentUpdateModalState struct {
	Open             bool
	AgentKey         string
	SelectedOptIndex int
}

// --- 认证方式与真实生效端点展示 ---

// populateAgentsProtocolNoIO 为缺少预计算协议字段的 Agent 在非渲染路径填充纯内存协议元数据。
func populateAgentsProtocolNoIO(agents []registry.DiscoveredAgent) {
	for i := range agents {
		ag := &agents[i]
		if strings.TrimSpace(ag.AuthInfo.ProtocolLabel) == "" {
			ag.AuthInfo.ProtocolCode, ag.AuthInfo.ProtocolLabel, ag.AuthInfo.ProtocolWirePath = registry.ResolveEffectiveProtocolNoIO(*ag, ag.AuthInfo)
		}
	}
}

func (m *Module) agentAuthInfoEffective(ag registry.DiscoveredAgent) registry.EndpointAuthInfo {
	if ag.AuthInfo.Kind != registry.AuthKindUnknown || ag.AuthInfo.EnvironmentUnknown {
		info := ag.AuthInfo
		if info.ProtocolLabel == "" {
			// 渲染帧绝不触发磁盘 I/O：仅使用纯内存静态回退（真实探测已在扫描/切换后台完成）
			info.ProtocolCode, info.ProtocolLabel, info.ProtocolWirePath = registry.ResolveEffectiveProtocolNoIO(ag, info)
		}
		return info
	}
	return registry.EndpointAuthInfo{Kind: registry.AuthKindUnknown, EnvironmentUnknown: true}
}

func (m *Module) agentProtocolBadge(ag registry.DiscoveredAgent, p uikit.Palette) (s.Color, s.Color, string, string) {
	info := m.agentAuthInfoEffective(ag)
	code := strings.ToLower(strings.TrimSpace(info.ProtocolCode))
	label := strings.TrimSpace(info.ProtocolLabel)
	wirePath := strings.TrimSpace(info.ProtocolWirePath)
	if label == "" {
		code, label, wirePath = registry.ResolveEffectiveProtocolNoIO(ag, info)
		code = strings.ToLower(strings.TrimSpace(code))
	}
	switch {
	case code == "claude_messages" || strings.HasSuffix(code, "_messages"):
		return p.PurpleSoft, p.Purple, label, wirePath
	case code == "openai_responses" || (strings.HasSuffix(code, "_responses") && code != "grok_responses"):
		return p.CyanSoft, p.Cyan, label, wirePath
	case code == "grok_responses":
		return p.AccentSoft, p.Accent, label, wirePath
	case strings.HasPrefix(code, "gemini_") || code == "antigravity_ccpa":
		return p.SuccessSoft, p.Success, label, wirePath
	case code == "kiro" || code == "cursor" || code == "windsurf":
		return p.PurpleSoft, p.Purple, label, wirePath
	case code == "bedrock" || code == "vertex_ai" || code == "azure_foundry":
		return p.WarningSoft, p.Warning, label, wirePath
	default:
		return p.SurfaceSub, p.TextSecondary, label, wirePath
	}
}

func (m *Module) agentAuthBadge(ag registry.DiscoveredAgent, p uikit.Palette) (s.Color, s.Color, string) {
	info := m.agentAuthInfoEffective(ag)
	if info.EnvironmentUnknown {
		return p.WarningSoft, p.Warning, i18n.T("t_agents_auth_env_unknown")
	}
	switch info.Kind {
	case registry.AuthKindGateway:
		return p.CyanSoft, p.Cyan, i18n.T("t_agents_auth_badge_gateway")
	case registry.AuthKindOfficialOAuth:
		base := i18n.T("t_agents_auth_badge_oauth")
		switch info.MethodCode {
		case "claude_oauth":
			base = i18n.T("t_agents_auth_badge_claude_oauth")
		case "chatgpt_oauth":
			base = i18n.T("t_agents_auth_badge_chatgpt_oauth")
		case "google_oauth":
			base = i18n.T("t_agents_auth_badge_google_oauth")
		case "xai_oidc":
			base = i18n.T("t_agents_auth_badge_xai_oidc")
		case "kiro_social":
			base = i18n.T("t_agents_auth_badge_kiro_social")
		case "kiro_idc":
			base = i18n.T("t_agents_auth_badge_kiro_idc")
		case "cursor_session":
			base = i18n.T("t_agents_auth_badge_cursor_session")
		case "github_oauth":
			base = i18n.T("t_agents_auth_badge_github_oauth")
		}
		detail := strings.TrimSpace(info.MethodDetail)
		switch info.MethodCode {
		case "kiro_social":
			detail = strings.TrimSpace(strings.TrimPrefix(detail, "social · "))
			detail = strings.TrimSpace(strings.TrimPrefix(detail, "social"))
		case "kiro_idc":
			detail = strings.TrimSpace(strings.TrimPrefix(detail, "IdC · "))
			detail = strings.TrimSpace(strings.TrimPrefix(detail, "IdC"))
		}
		if detail != "" && !strings.EqualFold(detail, "oauth") && !strings.EqualFold(detail, "Antigravity") && !strings.Contains(strings.ToLower(base), strings.ToLower(detail)) {
			shownDetail := detail
			if m.privacyMask() {
				if strings.Contains(shownDetail, "@") {
					shownDetail = privacy.MaskAccount(shownDetail)
				} else {
					shownDetail = privacy.MaskFreeText(shownDetail)
				}
			}
			return p.AccentSoft, p.Accent, base + " · " + uikit.TruncateText(shownDetail, 14)
		}
		return p.AccentSoft, p.Accent, base
	case registry.AuthKindOfficialAPIKey:
		return p.SuccessSoft, p.Success, i18n.T("t_agents_auth_badge_official_api_key")
	case registry.AuthKindOfficialToken:
		return p.SuccessSoft, p.Success, i18n.T("t_agents_auth_badge_official_token")
	case registry.AuthKindOfficialEnvKey:
		lbl := i18n.T("t_agents_auth_badge_env_key")
		if info.MethodDetail != "" {
			lbl += " · " + uikit.TruncateText(info.MethodDetail, 16)
		}
		return p.CyanSoft, p.Cyan, lbl
	case registry.AuthKindOfficialHelper:
		return p.CyanSoft, p.Cyan, i18n.T("t_agents_auth_badge_helper")
	case registry.AuthKindCloudBedrock:
		return p.AccentSoft, p.Accent, i18n.T("t_agents_auth_badge_bedrock")
	case registry.AuthKindCloudVertex:
		return p.AccentSoft, p.Accent, i18n.T("t_agents_auth_badge_vertex")
	case registry.AuthKindCloudFoundry:
		return p.AccentSoft, p.Accent, i18n.T("t_agents_auth_badge_foundry")
	case registry.AuthKindLocalProvider:
		lbl := i18n.T("t_agents_auth_badge_local")
		if info.ProviderLabel != "" {
			lbl += " · " + uikit.TruncateText(m.maskFreeText(info.ProviderLabel), 12)
		}
		return p.CyanSoft, p.Cyan, lbl
	case registry.AuthKindRelay:
		switch {
		case !info.KeyPresent && info.MethodCode == "none":
			return p.WarningSoft, p.Warning, i18n.T("t_agents_auth_badge_relay_nokey")
		case info.MethodCode == "chatgpt_oauth":
			return p.AccentSoft, p.Accent, i18n.T("t_agents_auth_badge_relay") + " · OAuth"
		case info.MethodCode == "auth_token":
			return p.AccentSoft, p.Accent, i18n.T("t_agents_auth_badge_relay_token")
		case info.MethodCode == "api_key" || info.MethodCode == "env_key":
			return p.AccentSoft, p.Accent, i18n.T("t_agents_auth_badge_relay_key")
		default:
			return p.AccentSoft, p.Accent, i18n.T("t_agents_auth_badge_relay")
		}
	case registry.AuthKindUnauthenticated:
		return p.WarningSoft, p.Warning, i18n.T("t_agents_auth_badge_unauth")
	case registry.AuthKindOfficialDefault:
		if info.MethodCode == "app_managed" {
			return p.SurfaceSub, p.TextSecondary, i18n.T("t_agents_auth_badge_app_managed")
		}
		return p.SurfaceSub, p.TextSecondary, i18n.T("t_agents_auth_badge_official_default")
	default:
		return p.SurfaceSub, p.TextSecondary, i18n.T("t_agents_auth_badge_official_default")
	}
}

func (m *Module) agentEffectiveEndpointDisplay(ag registry.DiscoveredAgent) (display string, copyVal string) {
	info := m.agentAuthInfoEffective(ag)
	ep := strings.TrimSpace(info.EffectiveEndpoint)
	if ep == "" {
		ep = strings.TrimSpace(ag.Visual.BaseURL)
	}
	if ep == "" {
		return i18n.T("t_agents_field_endpoint_default"), ""
	}
	if strings.HasPrefix(ep, "http://") || strings.HasPrefix(ep, "https://") {
		return m.maskEndpoint(ep), ep
	}
	return m.maskFreeText(ep), ""
}

func (m *Module) renderEditorAuthDiagnosticCard(p uikit.Palette, ag registry.DiscoveredAgent) {
	info := m.agentAuthInfoEffective(ag)
	bg, fg, authLbl := m.agentAuthBadge(ag, p)
	protoBg, protoFg, protoLbl, protoWire := m.agentProtocolBadge(ag, p)
	epText, epCopy := m.agentEffectiveEndpointDisplay(ag)

	explainKey := "t_agents_auth_explain_official"
	switch info.Kind {
	case registry.AuthKindRelay:
		explainKey = "t_agents_auth_explain_relay"
	case registry.AuthKindGateway:
		explainKey = "t_agents_auth_explain_gateway"
	}

	ui.Column().Style(s.Gap(6), s.Padding(10, 12), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(14, 14), s.TextColor(fg), s.NoShrink(true))

			ui.Text(i18n.T("t_agents_auth_panel_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
			uikit.RenderBadge(p, bg, fg, authLbl)
			if info.HasEnvOverride {
				uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_agents_auth_env_override_tag"))
			}
		})

		ui.Column().Style(s.Gap(3), s.Padding(7, 9), s.Radius(7), s.Background(p.SurfaceSub)).Children(func() {

			if protoLbl != "" {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

					ui.Text(i18n.T("t_agents_auth_protocol_label")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
					uikit.RenderTinyTag(p, protoBg, protoFg, protoLbl)
					if protoWire != "" {

						ui.Text(protoWire).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
					}
				})
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

				ui.Text(i18n.T("t_agents_auth_endpoint_label")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))

				epEl := ui.Text(epText).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.MonoFW(600))), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
				if epCopy != "" {
					epEl.Direction(ui.LeftToRight)
					uikit.RenderCopyIconButton(p, "ed-auth-ep", i18n.T("t_agents_copy_endpoint"), epCopy, m.copyTextToClipboard)
				}
			})

			if info.CredentialSource != "" {
				credSrc := m.maskPath(m.maskFreeText(info.CredentialSource))
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

					ui.Text(i18n.T("t_agents_auth_source_label")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))

					ui.Text(credSrc).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
				})
			}
			credVal := ""
			if info.AccountLabel != "" {
				credVal = m.formatAccountDisplay(info.AccountLabel)
			} else if info.MaskedCredential != "" {
				if m.privacyMask() {
					credVal = privacy.MaskPlaceholder
				} else {
					credVal = info.MaskedCredential
				}
			}
			if credVal != "" {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

					ui.Text(i18n.T("t_agents_auth_cred_label")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))

					ui.Text(credVal).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
				})
			}
		})

		ui.Text(i18n.T(explainKey)).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
	})
}

// --- 官方版本探测与一键更新 ---

func (m *Module) ensureAgentVersionsProbed() {
	if m.isDemo() || (m.disableDesktop() && m.agentVersionCheckFn == nil) || m.agentVersionChecking || m.agentVersionChecked {
		return
	}
	if m.installedAgentCount() == 0 {
		return
	}
	m.checkAgentVersionsAsync(false, true)
}

func (m *Module) nextAgentVersionGen() uint64 {
	m.agentVersionGen++
	return m.agentVersionGen
}

func (m *Module) syncPendingAgentUpdateCount() {
	m.pendingAgentUpdateCount.Store(int32(len(m.pendingAgentUpdates)))
}

func (m *Module) runAgentVersionCheck(ctx context.Context, targets []registry.DiscoveredAgent, opts registry.VersionCheckOptions) map[string]registry.AgentVersionInfo {
	if m.agentVersionCheckFn != nil {
		return m.agentVersionCheckFn(ctx, targets, opts)
	}
	return registry.CheckAgentVersions(ctx, targets, opts)
}

func (m *Module) applyAgentVersionResultLocked(key string, gen uint64, next registry.AgentVersionInfo) (applied bool, probeSucceeded bool, prev registry.AgentVersionInfo) {
	if m.agentVersionAppliedGen == nil {
		m.agentVersionAppliedGen = map[string]uint64{}
	}
	if m.agentVersions == nil {
		m.agentVersions = map[string]registry.AgentVersionInfo{}
	}
	if gen < m.agentVersionAppliedGen[key] {
		return false, false, m.agentVersions[key]
	}
	prev = m.agentVersions[key]
	probeSucceeded = strings.TrimSpace(next.InstalledVersion) != "" && strings.TrimSpace(next.Error) == ""
	if !probeSucceeded && strings.TrimSpace(prev.InstalledVersion) != "" {
		prev.Error = next.Error
		m.agentVersions[key] = prev
		m.agentVersionAppliedGen[key] = gen
		return false, false, prev
	}
	m.agentVersionAppliedGen[key] = gen
	m.agentVersions[key] = next
	if probeSucceeded && !next.HasUpdate && strings.TrimSpace(next.LatestVersion) != "" && m.pendingAgentUpdates != nil {
		delete(m.pendingAgentUpdates, key)
		m.syncPendingAgentUpdateCount()
	}
	return true, probeSucceeded, prev
}

func (m *Module) checkAgentVersionsAsync(forceRemote, silent bool) {
	if m.agentVersionChecking {
		return
	}
	if m.isDemo() {
		m.seedDemoAgentVersions()
		m.agentVersionChecked = true
		if !silent {
			cnt := m.updatableAgentCount("all")
			if cnt > 0 {
				m.toast(i18n.T("t_agents_ver_modal_title"), i18n.Tf("t_agents_ver_toast_checked_updates", i18n.Args{"count": cnt}), "info")
			} else {
				m.toast(i18n.T("t_agents_ver_modal_title"), i18n.T("t_agents_ver_toast_checked_all_latest"), "success")
			}
		}
		return
	}

	m.agentVersionChecking = true
	gen := m.nextAgentVersionGen()
	snapshot := append([]registry.DiscoveredAgent(nil), m.agents...)

	go func() {
		ctx, cancel := m.newVersionCheckContext(22 * time.Second)
		defer cancel()
		prevAppVer := make(map[string]string, len(snapshot))
		for i := range snapshot {
			if snapshot[i].HasDesktopApp {
				prevAppVer[snapshot[i].Key] = snapshot[i].AppVersion
			}
		}
		registry.RefreshAgentDesktopVersionsBatch(snapshot)
		updatedAppVer := make(map[string]string)
		for i := range snapshot {
			if snapshot[i].HasDesktopApp && snapshot[i].AppVersion != "" && snapshot[i].AppVersion != prevAppVer[snapshot[i].Key] {
				updatedAppVer[snapshot[i].Key] = snapshot[i].AppVersion
			}
		}
		var advCachePath string
		if m.host != nil && strings.TrimSpace(m.host.DataDir()) != "" {
			advCachePath = filepath.Join(m.host.DataDir(), "cache", "security_advisories_cache.json")
		}
		res := m.runAgentVersionCheck(ctx, snapshot, registry.VersionCheckOptions{
			ForceRemote:           forceRemote,
			SecurityAdvisoriesURL: strings.TrimSpace(m.cfg().SecurityAdvisoriesURL),
			SecurityCachePath:     advCachePath,
		})
		if ctx.Err() != nil {
			m.updateUI(func() {
				m.agentVersionChecking = false
				m.bumpVersions()
			})
			return
		}
		m.updateUI(func() {
			m.agentVersionChecking = false
			m.agentVersionChecked = true
			for k, v := range res {
				m.applyAgentVersionResultLocked(k, gen, v)
			}
			for k, ver := range updatedAppVer {
				if gen < m.agentVersionAppliedGen[k] {
					continue
				}
				if _, idx, ok := m.findAgentByKey(k); ok {
					m.agents[idx].AppVersion = ver
				}
			}
			m.bumpVersions()
			if !silent {
				var failures []string
				for _, ag := range snapshot {
					if result, ok := res[ag.Key]; ok && result.Error != "" {
						failures = append(failures, ag.Spec.Name+": "+result.Error)
					}
				}
				if len(failures) > 0 {
					m.toast(i18n.T("t_agents_ver_modal_title"), strings.Join(failures, "\n"), "warning")
					return
				}
				cnt := m.updatableAgentCount("all")
				if cnt > 0 {
					m.toast(i18n.T("t_agents_ver_modal_title"), i18n.Tf("t_agents_ver_toast_checked_updates", i18n.Args{"count": cnt}), "info")
				} else {
					m.toast(i18n.T("t_agents_ver_modal_title"), i18n.T("t_agents_ver_toast_checked_all_latest"), "success")
				}
			}
		})
	}()
}

func (m *Module) checkSingleAgentVersionAsync(ag registry.DiscoveredAgent) {
	if m.isDemo() {
		m.seedDemoAgentVersions()
		return
	}
	if m.agentVersionChecking {
		return
	}
	m.agentVersionChecking = true
	gen := m.nextAgentVersionGen()
	target := ag
	go func() {
		ctx, cancel := m.newVersionCheckContext(15 * time.Second)
		defer cancel()
		if target.HasDesktopApp {
			registry.RefreshAgentDesktopVersion(&target)
		}
		res := m.runAgentVersionCheck(ctx, []registry.DiscoveredAgent{target}, registry.VersionCheckOptions{
			ForceRemote: true,
		})
		if ctx.Err() != nil {
			m.updateUI(func() {
				m.agentVersionChecking = false
				m.bumpVersions()
			})
			return
		}
		m.updateUI(func() {
			m.agentVersionChecking = false
			for k, v := range res {
				m.applyAgentVersionResultLocked(k, gen, v)
			}
			if target.AppVersion != "" && gen >= m.agentVersionAppliedGen[target.Key] {
				if _, idx, ok := m.findAgentByKey(target.Key); ok {
					m.agents[idx].AppVersion = target.AppVersion
				}
			}
			m.bumpVersions()
		})
	}()
}

func (m *Module) markAgentPendingUpdate(agentKey string) {
	if m.isDemo() || strings.TrimSpace(agentKey) == "" {
		return
	}
	if m.pendingAgentUpdates == nil {
		m.pendingAgentUpdates = make(map[string]time.Time)
	}
	m.pendingAgentUpdates[agentKey] = time.Now()
	m.syncPendingAgentUpdateCount()
}

func (m *Module) refreshPendingAgentVersionsAsync() {
	if m.isDemo() || (m.disableDesktop() && m.agentVersionCheckFn == nil) || m.agentPendingRefreshing || len(m.pendingAgentUpdates) == 0 {
		return
	}
	now := time.Now()
	targets := make([]registry.DiscoveredAgent, 0, len(m.pendingAgentUpdates))
	for k, ts := range m.pendingAgentUpdates {
		if now.Sub(ts) > 10*time.Minute {
			delete(m.pendingAgentUpdates, k)
			continue
		}
		if ag, _, ok := m.findAgentByKey(k); ok {
			targets = append(targets, ag)
		} else {
			delete(m.pendingAgentUpdates, k)
		}
	}
	m.syncPendingAgentUpdateCount()
	if len(targets) == 0 {
		return
	}
	m.agentPendingRefreshing = true
	gen := m.nextAgentVersionGen()

	type refreshedAgentState struct {
		AppVersion string
		Visual     registry.VisualConfig
		OAuth      *registry.OAuthAccount
		Auth       registry.EndpointAuthInfo
		FP         string
		FileFPs    map[string]string
	}

	go func() {
		ctx, cancel := m.newVersionCheckContext(14 * time.Second)
		defer cancel()
		refreshed := make(map[string]refreshedAgentState, len(targets))
		probeTargets := append([]registry.DiscoveredAgent(nil), targets...)
		registry.RefreshAgentDesktopVersionsBatch(probeTargets)
		for i := range probeTargets {
			tmp := probeTargets[i]
			tmp.Visual = registry.ReadVisualConfig(tmp)
			tmp.OAuth = registry.DetectOAuthAccount(tmp.Env, tmp.Spec.ID)
			tmp.AuthInfo = registry.DetectEndpointAuth(tmp)
			registry.RefreshAgentConfigFingerprint(&tmp)
			refreshed[targets[i].Key] = refreshedAgentState{
				AppVersion: tmp.AppVersion,
				Visual:     tmp.Visual,
				OAuth:      tmp.OAuth,
				Auth:       tmp.AuthInfo,
				FP:         tmp.ConfigFingerprint,
				FileFPs:    tmp.ConfigFileFingerprints,
			}
		}
		res := m.runAgentVersionCheck(ctx, probeTargets, registry.VersionCheckOptions{
			ForceRemote: false,
		})
		if ctx.Err() != nil {
			m.updateUI(func() { m.agentPendingRefreshing = false })
			return
		}
		m.updateUI(func() {
			m.agentPendingRefreshing = false
			for _, t := range targets {
				k := t.Key
				next, hasRes := res[k]
				if !hasRes {
					continue
				}
				applied, probeSucceeded, prev := m.applyAgentVersionResultLocked(k, gen, next)
				if !applied || !probeSucceeded {
					continue
				}
				if st, ok := refreshed[k]; ok {
					if current, idx, found := m.findAgentByKey(k); found && current.ConfigFingerprint == t.ConfigFingerprint && current.AuthInfo == t.AuthInfo {
						if st.AppVersion != "" && current.AppVersion == t.AppVersion {
							m.agents[idx].AppVersion = st.AppVersion
						}
						m.agents[idx].Visual = st.Visual
						m.agents[idx].OAuth = st.OAuth
						m.agents[idx].AuthInfo = st.Auth
						m.agents[idx].ConfigFingerprint = st.FP
						m.agents[idx].ConfigFileFingerprints = st.FileFPs
					}
				}
				versionChanged := strings.TrimSpace(next.InstalledVersion) != "" && next.InstalledVersion != prev.InstalledVersion
				caughtUp := prev.HasUpdate && !next.HasUpdate && strings.TrimSpace(next.LatestVersion) != ""
				if versionChanged || caughtUp {
					if caughtUp {
						delete(m.pendingAgentUpdates, k)
						m.syncPendingAgentUpdateCount()
					}
					m.toast(i18n.T("t_agents_ver_modal_title"), t.Spec.Name+" · v"+next.InstalledVersion, "success")
				}
			}
			m.syncAgentActiveProfilesLocked()
		})
	}()
}

func (m *Module) versionInfoForAgent(ag registry.DiscoveredAgent) (registry.AgentVersionInfo, bool) {
	if m.agentVersions != nil {
		if info, ok := m.agentVersions[ag.Key]; ok {
			if info.SecurityAdvisory == nil && info.InstalledVersion != "" {
				if match := registry.EvaluateSecurityAdvisory(ag.Spec.ID, info.InstalledVersion, nil); match.Matched {
					cp := match
					info.SecurityAdvisory = &cp
					info.HasUpdate = true
				}
			}
			return info, true
		}
	}
	if !ag.HasCLI && strings.TrimSpace(ag.AppVersion) != "" {
		ch := registry.DetectInstallChannel(ag)
		ver := registry.ExtractAgentSemVer(ag.AppVersion)
		info := registry.AgentVersionInfo{
			AgentKey:         ag.Key,
			InstalledVersion: ver,
			RawInstalled:     ag.AppVersion,
			InstallChannel:   ch,
			Options:          registry.BuildAgentUpdateOptions(ag, ch),
		}
		if match := registry.EvaluateSecurityAdvisory(ag.Spec.ID, ver, nil); match.Matched {
			cp := match
			info.SecurityAdvisory = &cp
			info.HasUpdate = true
		}
		return info, true
	}
	return registry.AgentVersionInfo{}, false
}

func (m *Module) updatableAgentCount(envFilter string) int {
	cnt := 0
	for _, ag := range m.agents {
		if !ag.Installed || !matchesEnvFilter(ag.Env.ID, envFilter) {
			continue
		}
		if info, ok := m.versionInfoForAgent(ag); ok && info.HasUpdate {
			cnt++
		}
	}
	return cnt
}

// OpenAgentUpdateModal 打开指定 Agent 的官方版本对比与一键更新弹窗。
func (m *Module) OpenAgentUpdateModal(ag registry.DiscoveredAgent) {
	m.agentUpdateModal = agentUpdateModalState{
		Open:             true,
		AgentKey:         ag.Key,
		SelectedOptIndex: 0,
	}
	if !m.isDemo() {
		if info, ok := m.agentVersions[ag.Key]; !ok || info.LatestVersion == "" {
			m.checkSingleAgentVersionAsync(ag)
		}
	}
	m.bumpModal()
}

func (m *Module) executeAgentUpdate(ag registry.DiscoveredAgent, opt registry.UpdateOption, external bool) {
	m.trackFeature(telemetry.CategoryLaunch, "agents.official_update", string(host.ModuleAgents), map[string]string{
		"agent":   ag.Spec.ID,
		"channel": opt.Channel,
	})
	if strings.TrimSpace(opt.Command) != "" {
		if m.isDemo() {
			m.toast(i18n.T("t_demo_mode_title"), i18n.Tf("t_agents_ver_toast_update_started", i18n.Args{"name": ag.Spec.Name})+" · "+opt.Command, "success")
			m.agentUpdateModal.Open = false
			return
		}
		preflightFn := m.agentUpdatePreflightFn
		if preflightFn == nil {
			preflightFn = registry.CheckAgentUpdatePreflight
		}
		preflight, err := preflightFn(ag, opt)
		if err != nil {
			m.toast(i18n.T("t_agents_ver_update_preflight_failed_title"), i18n.Tf("t_agents_ver_update_preflight_failed", i18n.Args{"error": i18n.FormatError(err)}), "error")
			return
		}
		if preflight.RunningProcessCount > 0 {
			m.toast(i18n.T("t_agents_ver_update_running_title"), i18n.Tf("t_agents_ver_update_running_blocked", i18n.Args{"count": preflight.RunningProcessCount}), "warning")
			return
		}
		title := ag.Spec.Name + " Update"
		m.markAgentPendingUpdate(ag.Key)
		if m.host != nil && m.host.Terminal() != nil {
			if err := m.host.Terminal().Open(host.TerminalLaunchRequest{
				Title:         title,
				WorkDir:       ag.Env.HomeDir,
				Command:       opt.Command,
				Env:           ag.Env,
				AgentID:       ag.Spec.ID,
				ForceExternal: external,
			}); err != nil {
				m.toast(i18n.T("t_agents_toast_term_launch_failed"), i18n.FormatError(err), "error")
			}
		}
		m.agentUpdateModal.Open = false
		m.bumpModal()
		return
	}
	if strings.TrimSpace(opt.DownloadURL) != "" {
		if m.isDemo() {
			m.toast(i18n.T("t_demo_mode_title"), i18n.Tf("t_agents_ver_toast_download_opened", i18n.Args{"name": ag.Spec.Name}), "info")
			m.agentUpdateModal.Open = false
			m.bumpModal()
			return
		}
		m.markAgentPendingUpdate(ag.Key)
		_ = registry.OpenURL(opt.DownloadURL)
		m.toast(i18n.T("t_agents_ver_modal_title"), i18n.Tf("t_agents_ver_toast_download_opened", i18n.Args{"name": ag.Spec.Name}), "info")
		m.agentUpdateModal.Open = false
		m.bumpModal()
	}
}

func agentInstallChannelLabel(channel string) string {
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case "native":
		return i18n.T("t_agents_ver_channel_native")
	case "npm":
		return i18n.T("t_agents_ver_channel_npm")
	case "pnpm":
		return i18n.T("t_agents_ver_channel_pnpm")
	case "bun":
		return i18n.T("t_agents_ver_channel_bun")
	case "winget":
		return i18n.T("t_agents_ver_channel_winget")
	case "scoop":
		return i18n.T("t_agents_ver_channel_scoop")
	case "uv":
		return i18n.T("t_agents_ver_channel_uv")
	case "pipx":
		return i18n.T("t_agents_ver_channel_pipx")
	case "desktop":
		return i18n.T("t_agents_ver_channel_desktop")
	case "download":
		return i18n.T("t_agents_ver_channel_download")
	default:
		if strings.TrimSpace(channel) != "" {
			return channel
		}
		return i18n.T("t_agents_ver_channel_native")
	}
}

func (m *Module) renderAgentVersionPill(p uikit.Palette, keyPrefix string, ag registry.DiscoveredAgent) {
	if strings.HasPrefix(ag.Spec.ID, "custom:") || isAgentRemoteSFTP(ag) {
		return
	}
	info, ok := m.versionInfoForAgent(ag)
	if !ok {
		return
	}
	if info.InstalledVersion == "" {
		uikit.RenderToggleChip(p, keyPrefix+"-unknown-"+ag.Key, i18n.T("t_agents_ver_unknown"), false, func() {
			m.OpenAgentUpdateModal(ag)
		})

		return
	}

	if info.SecurityAdvisory != nil && info.SecurityAdvisory.Matched {
		cveLabel := i18n.T("t_agents_ver_cve_pill")
		if len(info.SecurityAdvisory.CVEs) > 0 {
			cveLabel = i18n.Tf("t_agents_ver_cve_pill_id", i18n.Args{"cve": info.SecurityAdvisory.CVEs[0]})
		}
		btn := ui.ButtonBase().Key(keyPrefix+"-cve-"+ag.Key).Style(
			s.Height(22), s.Padding(0, 8), s.Radius(99), s.Align(s.Center), s.Gap(4),
			s.Cursor(s.CursorPointer), s.NoShrink(true),
			s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.65)),
			s.Hover(s.Background(p.Danger.Alpha(0.24)), s.BorderColor(p.Danger)),
		).Label(cveLabel)
		btn.Children(func() {
			ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Danger), s.NoShrink(true))
			if info.InstalledVersion != "" {
				ui.Text("v"+info.InstalledVersion+" · ").Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
			}
			ui.Text(cveLabel).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Danger), s.SingleLine(true))
		})
		btn.OnClick(uikit.Action(func() {
			m.OpenAgentUpdateModal(ag)
		}))
		return
	}

	if info.HasUpdate {
		lbl := i18n.Tf("t_agents_ver_update_pill", i18n.Args{"latest": info.LatestVersion})
		btn := ui.ButtonBase().Key(keyPrefix+"-upd-"+ag.Key).Style(
			s.Height(22), s.Padding(0, 8), s.Radius(99), s.Align(s.Center), s.Gap(4),
			s.Cursor(s.CursorPointer), s.NoShrink(true),
			s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.55)),
			s.Hover(s.Background(p.Warning.Alpha(0.24)), s.BorderColor(p.Warning)),
		).Label(lbl)
		btn.Children(func() {
			ui.Icon(uikit.IconArrowUp).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Warning), s.NoShrink(true))
			if info.InstalledVersion != "" {
				ui.Text("v"+info.InstalledVersion+" -> ").Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
			}
			ui.Text(lbl).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Warning), s.SingleLine(true))
		})
		btn.OnClick(uikit.Action(func() {
			m.OpenAgentUpdateModal(ag)
		}))
		return
	}

	if info.InstalledVersion != "" {
		verLbl := "v" + info.InstalledVersion
		btn := ui.ButtonBase().Key(keyPrefix+"-ver-"+ag.Key).Style(
			s.Height(20), s.Padding(0, 7), s.Radius(99), s.Align(s.Center), s.Gap(4),
			s.Cursor(s.CursorPointer), s.NoShrink(true),
			s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
			s.Hover(s.BorderColor(p.BorderStrong)),
		).Label(verLbl)
		btn.Children(func() {
			ui.Text(verLbl).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
			if info.LatestVersion != "" && !info.HasUpdate {
				ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(10, 10), s.TextColor(p.Success), s.NoShrink(true))
			}
		})
		btn.OnClick(uikit.Action(func() {
			m.OpenAgentUpdateModal(ag)
		}))
	}
}

type agentUpdateModalBodyKey struct {
	modalRev         uint64
	versionRev       uint64
	agentKey         string
	selectedOptIndex int
	checking         bool
	installedVer     string
	latestVer        string
	hasUpdate        bool
}

func (m *Module) renderAgentUpdateModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		if !m.agentUpdateModal.Open {
			return false
		}
		_, _, hasAgent := m.findAgentByKey(m.agentUpdateModal.AgentKey)
		return hasAgent
	}, func() {
		ui.Overlay(func() {
			c := ui.Current()
			mask := uikit.NewDialogMaskLock("agents_update_modal", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					m.agentUpdateModal.Open = false
				}),
			})
			back := ui.Box().Key("agent-upd-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(33), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 33)

			title := i18n.T("t_agents_ver_modal_title")
			ui.Column().Key("agent-upd-center-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(34), uikit.EditorModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("agent-upd-panel").Selectable().Style(s.Width(m.coreModalWidthFunc(540, 40)), s.Overflow(s.Clip)).
					Modal().Role(ui.RoleDialog).Label(title)
				styleAgentDialog(panel, p, 13)
				mask.BindPanel(panel)
					panel.Children(func() {
						ui.DynamicOn(func() agentUpdateModalBodyKey {
							m.modalRev.Track()
							m.versionRev.Track()
							ag, _, ok := m.findAgentByKey(m.agentUpdateModal.AgentKey)
							var instVer, latVer string
							var hasUpd bool
							if ok {
								if info, hasInfo := m.versionInfoForAgent(ag); hasInfo {
									instVer = info.InstalledVersion
									latVer = info.LatestVersion
									hasUpd = info.HasUpdate
								}
							}
							return agentUpdateModalBodyKey{
								modalRev:         m.modalRev.Peek(),
								versionRev:       m.versionRev.Peek(),
								agentKey:         m.agentUpdateModal.AgentKey,
								selectedOptIndex: m.agentUpdateModal.SelectedOptIndex,
								checking:         m.agentVersionChecking,
								installedVer:     instVer,
								latestVer:        latVer,
								hasUpdate:        hasUpd,
							}
						}, func(_ agentUpdateModalBodyKey) {
							ag, _, hasAgent := m.findAgentByKey(m.agentUpdateModal.AgentKey)
							if !hasAgent {
								return
							}

							info, ok := m.versionInfoForAgent(ag)
							if !ok {
								ch := registry.DetectInstallChannel(ag)
								info = registry.AgentVersionInfo{
									AgentKey:       ag.Key,
									InstallChannel: ch,
									Options:        registry.BuildAgentUpdateOptions(ag, ch),
								}
							}
							opts := info.Options
							if len(opts) == 0 {
								opts = registry.BuildAgentUpdateOptions(ag, info.InstallChannel)
							}
							selIdx := m.agentUpdateModal.SelectedOptIndex
							if selIdx < 0 || selIdx >= len(opts) {
								selIdx = 0
							}

							ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center)).Children(func() {
								uikit.RenderAgentIcon(p, ag.Spec.ID, 26)
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
									ui.Text(ag.Spec.Name+" · "+title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
									ui.Text(ag.Env.Label).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true))
								})
								uikit.RenderIconButton(p, "aupd-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
									m.agentUpdateModal.Open = false
									m.bumpModal()
								})
							})

							ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

							ui.Column().Style(s.Padding(14, 16), s.Gap(11)).Children(func() {
								ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Padding(10, 12), s.Radius(9), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.Wrap(true)).Children(func() {
									ui.Column().Style(s.Grow(1), s.MinWidth(120), s.Gap(2)).Children(func() {
										ui.Text(i18n.T("t_agents_ver_installed_label")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
										instText := i18n.T("t_agents_ver_unknown")
										if info.InstalledVersion != "" {
											instText = "v" + info.InstalledVersion
										}
										el := ui.Text(instText).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.MonoFW(700))), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true))
										if info.InstalledVersion != "" {
											el.Direction(ui.LeftToRight)
										}
									})

									ui.Column().Style(s.Grow(1), s.MinWidth(120), s.Gap(2)).Children(func() {
										ui.Text(i18n.T("t_agents_ver_latest_label")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
										latText := i18n.T("t_agents_ver_unknown")
										latColor := p.Text
										if info.LatestVersion != "" {
											latText = "v" + info.LatestVersion
											if info.SecurityAdvisory != nil && info.SecurityAdvisory.Matched {
												latColor = p.Danger
											} else if info.HasUpdate {
												latColor = p.Warning
											} else {
												latColor = p.Success
											}
										}
										el := ui.Text(latText).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.MonoFW(700))), s.Font(p.Mono()), s.TextColor(latColor), s.SingleLine(true))
										if info.LatestVersion != "" {
											el.Direction(ui.LeftToRight)
										}
									})

									ui.Column().Style(s.Align(s.End), s.Gap(4)).Children(func() {
										if info.SecurityAdvisory != nil && info.SecurityAdvisory.Matched {
											uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_agents_ver_cve_pill"))
										} else if info.HasUpdate {
											uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_agents_ver_has_update_short"))
										} else if info.InstalledVersion != "" && info.LatestVersion != "" {
											uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_agents_ver_uptodate_short"))
										}
										uikit.RenderTinyTag(p, p.Card, p.TextSecondary, i18n.T("t_agents_ver_channel_label")+": "+agentInstallChannelLabel(info.InstallChannel))
									})
								})

								if info.SecurityAdvisory != nil && info.SecurityAdvisory.Matched {
									adv := info.SecurityAdvisory
									ui.Column().Style(s.Width(s.Fill), s.Padding(9, 11), s.Radius(8), s.Gap(4), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger)).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
											ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))
											ui.Text(i18n.T("t_agents_ver_cve_card_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Danger))
											if len(adv.CVEs) > 0 {
												uikit.RenderTinyTag(p, p.Card, p.Danger, strings.Join(adv.CVEs, ", "))
											}
											uikit.RenderTinyTag(p, p.Card, p.TextSecondary, i18n.Tf("t_agents_ver_cve_min_safe", i18n.Args{"ver": adv.MinSafeVersion}))
										})
										if adv.Summary != "" {
											ui.Text(adv.Summary).Style(s.FontSize(p.FS(11)), s.TextColor(p.Text))
										}
									})
								}

								if info.LatestSource != "" {
									ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
										ui.Text(i18n.T("t_agents_ver_source_label")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
										ui.Text(info.LatestSource).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
									})
								}

								if len(opts) == 0 {
									ui.Text(i18n.T("t_agents_ver_no_options")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
								} else {
									if len(opts) > 1 {
										uikit.RenderFieldLabel(p, i18n.T("t_agents_ver_method_label"), "")
										ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
											for i, o := range opts {
												idx := i
												lbl := o.Label
												if o.Recommended {
													lbl += " (" + i18n.T("t_agents_ver_recommended_tag") + ")"
												}
												uikit.RenderToggleChip(p, "aupd-opt-"+o.Channel, lbl, selIdx == idx, func() {
													m.agentUpdateModal.SelectedOptIndex = idx
													m.bumpModal()
												})
											}
										})
									}

									curOpt := opts[selIdx]
									if curOpt.Command != "" {
										uikit.RenderFieldLabel(p, i18n.T("t_agents_ver_cmd_label"), "")
										ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.Gap(8)).Children(func() {
											ui.Text(curOpt.Command).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
											uikit.RenderCopyPillButton(p, "aupd-copy-cmd", i18n.T("t_common_copy"), i18n.T("t_agents_ver_copy_cmd"), curOpt.Command, m.copyTextToClipboard)
										})
									} else if curOpt.DownloadURL != "" {
										ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.Gap(8)).Children(func() {
											ui.Text(curOpt.DownloadURL).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
											uikit.RenderCopyPillButton(p, "aupd-copy-url", i18n.T("t_common_copy"), i18n.T("t_agents_copy_endpoint"), curOpt.DownloadURL, m.copyTextToClipboard)
										})
									}
								}
							})

							ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

							ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Background(p.Card), s.Align(s.Center), s.Wrap(true)).Children(func() {
								recheckLbl := i18n.T("t_agents_ver_recheck")
								if m.agentVersionChecking {
									recheckLbl = i18n.T("t_agents_ver_checking")
								}
								uikit.RenderPillButton(p, "aupd-recheck", uikit.IconRefresh, recheckLbl, false, func() {
									m.checkSingleAgentVersionAsync(ag)
									m.bumpVersions()
								})

								if ag.Spec.Install != nil && len(ag.Spec.Install.Methods) > 0 && !isAgentRemoteSFTP(ag) {
									uikit.RenderPillButton(p, "aupd-reinstall", uikit.IconDownload, i18n.T("t_agents_inst_btn_reinstall"), false, func() {
										m.agentUpdateModal.Open = false
										m.bumpModal()
										m.OpenAgentInstallModal(ag.Spec, ag.Env.ID)
									})
								}

								if !isAgentRemoteSFTP(ag) {
									uikit.RenderDangerAction(p, "aupd-uninstall", uikit.IconTrash, i18n.T("t_agents_uninst_btn_short"), func() {
										m.agentUpdateModal.Open = false
										m.bumpModal()
										m.OpenAgentUninstallModal(ag)
									})
								}

								ui.Spacer()
								uikit.RenderPillButton(p, "aupd-cancel", nil, i18n.T("t_agents_action_close"), false, func() {
									m.agentUpdateModal.Open = false
									m.bumpModal()
								})

								if len(opts) > 0 {
									curOpt := opts[selIdx]
									if curOpt.Command != "" {
										uikit.RenderPillButton(p, "aupd-run-ext", uikit.IconExternalLink, i18n.T("t_agents_ver_run_external"), false, func() {
											m.executeAgentUpdate(ag, curOpt, true)
										})

										uikit.RenderPrimaryAction(p, "aupd-run-emb", uikit.IconTerminal, i18n.T("t_agents_ver_run_embedded"), func() {
											m.executeAgentUpdate(ag, curOpt, false)
										})
									} else if curOpt.DownloadURL != "" {
										uikit.RenderPrimaryAction(p, "aupd-dl", uikit.IconExternalLink, i18n.T("t_agents_ver_open_download"), func() {
											m.executeAgentUpdate(ag, curOpt, false)
										})
									}
								}
							})
						})
					})
			})
		})
	})
}

func (m *Module) seedDemoAgentVersions() {
	now := time.Now().UTC()
	m.agentVersions = map[string]registry.AgentVersionInfo{}
	demoSpecs := map[string]struct {
		inst, latest, src, ch string
		hasUpd                bool
	}{
		"claude":          {"2.1.318", "2.1.336", "Anthropic Official", "native", true},
		"codex":           {"0.175.0", "0.175.0", "GitHub Releases", "npm", false},
		"gemini":          {"0.38.0", "0.40.1", "npm", "npm", true},
		"grokbuild":       {"1.0.95", "1.0.100", "xAI Official", "native", true},
		"opencode":        {"1.1.24", "1.1.24", "npm", "npm", false},
		"kiro":            {"1.6.8", "1.6.8", "Kiro IDE Official", "desktop", false},
		"kiro_cli":        {"3.3.0", "3.8.2", "Kiro CLI Official", "native", true},
		"cursor":          {"3.32.20", "3.32.25", "Cursor Official", "winget", true},
		"cursor_cli":      {"2026.08.11", "", "", "native", false},
		"antigravity":     {"1.20.5", "", "", "desktop", false},
		"antigravity_cli": {"1.5.21", "1.5.25", "Google Official", "native", true},
	}
	for _, ag := range m.agents {
		if ds, ok := demoSpecs[ag.Spec.ID]; ok {
			m.agentVersions[ag.Key] = registry.AgentVersionInfo{
				AgentKey:         ag.Key,
				InstalledVersion: ds.inst,
				LatestVersion:    ds.latest,
				LatestSource:     ds.src,
				InstallChannel:   ds.ch,
				HasUpdate:        ds.hasUpd,
				CheckedAt:        now,
				Options:          registry.BuildAgentUpdateOptions(ag, ds.ch),
			}
		}
	}
}
