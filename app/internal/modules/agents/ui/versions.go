package ui

import (
	"context"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

// agentUpdateModalState 持有单个 Agent 的官方版本对比与一键官方更新弹窗状态。
type agentUpdateModalState struct {
	Open             bool
	AgentKey         string
	SelectedOptIndex int
}

// --- 认证方式与真实生效端点展示 ---

func (m *Module) agentAuthInfoEffective(ag registry.DiscoveredAgent) registry.EndpointAuthInfo {
	if ag.AuthInfo.Kind != registry.AuthKindUnknown || ag.AuthInfo.EnvironmentUnknown {
		info := ag.AuthInfo
		if info.ProtocolLabel == "" {
			info.ProtocolCode, info.ProtocolLabel, info.ProtocolWirePath = registry.ResolveEffectiveProtocol(ag, info)
		}
		return info
	}
	return registry.EndpointAuthInfo{Kind: registry.AuthKindUnknown, EnvironmentUnknown: true}
}

func (m *Module) agentProtocolBadge(ag registry.DiscoveredAgent, p uikit.Palette) (ui.Color, ui.Color, string, string) {
	info := m.agentAuthInfoEffective(ag)
	code := strings.ToLower(strings.TrimSpace(info.ProtocolCode))
	label := strings.TrimSpace(info.ProtocolLabel)
	wirePath := strings.TrimSpace(info.ProtocolWirePath)
	if label == "" {
		code, label, wirePath = registry.ResolveEffectiveProtocol(ag, info)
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

func (m *Module) agentAuthBadge(ag registry.DiscoveredAgent, p uikit.Palette) (ui.Color, ui.Color, string) {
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
			return p.AccentSoft, p.Accent, base + " · " + uikit.TruncateText(detail, 14)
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
			lbl += " · " + uikit.TruncateText(info.ProviderLabel, 12)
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
		return ep, ep
	}
	return ep, ""
}

func (m *Module) renderEditorAuthDiagnosticCard(c *ui.Context, p uikit.Palette, ag registry.DiscoveredAgent) {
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

	ui.Column(c).Gap(6).Padding(10, 12).Radius(9).Background(p.Card).Border(1, p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
			ui.Icon(c, uikit.IconShield).Size(14, 14).TextColor(fg).Shrink(0)
			ui.Text(c, i18n.T("t_agents_auth_panel_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)
			uikit.RenderBadge(c, p, bg, fg, authLbl)
			if info.HasEnvOverride {
				uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.T("t_agents_auth_env_override_tag"))
			}
		})

		ui.Column(c).Gap(3).Padding(7, 9).Radius(7).Background(p.SurfaceSub).Children(func() {
			if protoLbl != "" {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_agents_auth_protocol_label")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
					uikit.RenderTinyTag(c, p, protoBg, protoFg, protoLbl)
					if protoWire != "" {
						ui.Text(c, protoWire).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).SingleLine()
					}
				})
			}
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.T("t_agents_auth_endpoint_label")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
				epEl := ui.Text(c, epText).FontSize(p.FS(11.5)).FontWeight(p.MonoFW(600)).Font(p.Mono()).TextColor(p.Text).Grow(1).SingleLine()
				if epCopy != "" {
					epEl.Direction(ui.LeftToRight)
					uikit.RenderCopyIconButton(c, p, "ed-auth-ep", i18n.T("t_agents_copy_endpoint"), epCopy, m.copyTextToClipboard)
				}
			})
			if info.CredentialSource != "" {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, i18n.T("t_agents_auth_source_label")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, info.CredentialSource).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).Grow(1).SingleLine()
				})
			}
			credVal := ""
			if info.AccountLabel != "" {
				credVal = m.formatAccountDisplay(info.AccountLabel)
			} else if info.MaskedCredential != "" {
				credVal = info.MaskedCredential
			}
			if credVal != "" {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, i18n.T("t_agents_auth_cred_label")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, credVal).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).Grow(1).SingleLine()
				})
			}
		})

		ui.Text(c, i18n.T(explainKey)).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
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
		updatedAppVer := make(map[string]string)
		for i := range snapshot {
			if snapshot[i].HasDesktopApp {
				prev := snapshot[i].AppVersion
				registry.RefreshAgentDesktopVersion(&snapshot[i])
				if snapshot[i].AppVersion != "" && snapshot[i].AppVersion != prev {
					updatedAppVer[snapshot[i].Key] = snapshot[i].AppVersion
				}
			}
		}
		res := m.runAgentVersionCheck(ctx, snapshot, registry.VersionCheckOptions{
			ForceRemote: forceRemote,
		})
		if ctx.Err() != nil {
			m.updateUI(func() { m.agentVersionChecking = false })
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
			m.updateUI(func() { m.agentVersionChecking = false })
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
		for i := range probeTargets {
			if probeTargets[i].HasDesktopApp {
				registry.RefreshAgentDesktopVersion(&probeTargets[i])
			}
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
			return info, true
		}
	}
	if !ag.HasCLI && strings.TrimSpace(ag.AppVersion) != "" {
		ch := registry.DetectInstallChannel(ag)
		return registry.AgentVersionInfo{
			AgentKey:         ag.Key,
			InstalledVersion: registry.ExtractAgentSemVer(ag.AppVersion),
			RawInstalled:     ag.AppVersion,
			InstallChannel:   ch,
			Options:          registry.BuildAgentUpdateOptions(ag, ch),
		}, true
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
		return
	}
	if strings.TrimSpace(opt.DownloadURL) != "" {
		if m.isDemo() {
			m.toast(i18n.T("t_demo_mode_title"), i18n.Tf("t_agents_ver_toast_download_opened", i18n.Args{"name": ag.Spec.Name}), "info")
			m.agentUpdateModal.Open = false
			return
		}
		m.markAgentPendingUpdate(ag.Key)
		_ = registry.OpenURL(opt.DownloadURL)
		m.toast(i18n.T("t_agents_ver_modal_title"), i18n.Tf("t_agents_ver_toast_download_opened", i18n.Args{"name": ag.Spec.Name}), "info")
		m.agentUpdateModal.Open = false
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

func (m *Module) renderAgentVersionPill(c *ui.Context, p uikit.Palette, keyPrefix string, ag registry.DiscoveredAgent) {
	if strings.HasPrefix(ag.Spec.ID, "custom:") || isAgentRemoteSFTP(ag) {
		return
	}
	info, ok := m.versionInfoForAgent(ag)
	if !ok {
		return
	}
	if info.InstalledVersion == "" {
		if uikit.RenderToggleChip(c, p, keyPrefix+"-unknown-"+ag.Key, i18n.T("t_agents_ver_unknown"), false) {
			m.OpenAgentUpdateModal(ag)
		}
		return
	}

	if info.HasUpdate {
		lbl := i18n.Tf("t_agents_ver_update_pill", i18n.Args{"latest": info.LatestVersion})
		btn := ui.ButtonBase(c.Key(keyPrefix+"-upd-"+ag.Key)).Height(22).Padding(0, 8).Radius(99).
			AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(lbl).Shrink(0)
		if btn.Hovered() {
			btn.Background(p.Warning.Alpha(0.24)).Border(1, p.Warning)
		} else {
			btn.Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.55))
		}
		btn.Children(func() {
			ui.Icon(c, uikit.IconArrowUp).Size(11, 11).TextColor(p.Warning).Shrink(0)
			if info.InstalledVersion != "" {
				ui.Text(c, "v"+info.InstalledVersion+" -> ").FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).SingleLine()
			}
			ui.Text(c, lbl).FontSize(p.FS(10.5)).FontWeight(p.FW(700)).TextColor(p.Warning).SingleLine()
		})
		if btn.Clicked() {
			m.OpenAgentUpdateModal(ag)
		}
		return
	}

	if info.InstalledVersion != "" {
		verLbl := "v" + info.InstalledVersion
		btn := ui.ButtonBase(c.Key(keyPrefix+"-ver-"+ag.Key)).Height(20).Padding(0, 7).Radius(99).
			AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(verLbl).Shrink(0)
		if btn.Hovered() {
			btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
		} else {
			btn.Background(p.SurfaceSub).Border(1, p.Border)
		}
		btn.Children(func() {
			ui.Text(c, verLbl).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).SingleLine()
			if info.LatestVersion != "" && !info.HasUpdate {
				ui.Icon(c, uikit.IconCheck).Size(10, 10).TextColor(p.Success).Shrink(0)
			}
		})
		if btn.Clicked() {
			m.OpenAgentUpdateModal(ag)
		}
	}
}

func (m *Module) renderAgentUpdateModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("agent-upd-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(33).Children(func() {
			if !m.agentUpdateModal.Open {
				return
			}
			back := ui.Box(c.Key("agent-upd-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.agentUpdateModal.Open = false
			}
			ag, _, hasAgent := m.findAgentByKey(m.agentUpdateModal.AgentKey)
			if !hasAgent {
				m.agentUpdateModal.Open = false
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
			if m.agentUpdateModal.SelectedOptIndex < 0 || m.agentUpdateModal.SelectedOptIndex >= len(opts) {
				m.agentUpdateModal.SelectedOptIndex = 0
			}

			title := i18n.T("t_agents_ver_modal_title")
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("agent-upd-panel")).Width(m.coreModalWidth(c, 540, 40)).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						uikit.RenderAgentIcon(c, p, ag.Spec.ID, 26)
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							ui.Text(c, ag.Spec.Name+" · "+title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
							ui.Text(c, ag.Env.Label).FontSize(p.FS(11)).TextColor(p.TextMuted).SingleLine()
						})
						if uikit.RenderIconButton(c, p, "aupd-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							m.agentUpdateModal.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Column(c).Padding(14, 16).Gap(11).Children(func() {
						ui.Row(c).FillWidth().Gap(10).Padding(10, 12).Radius(9).Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Wrap().Children(func() {
							ui.Column(c).Grow(1).MinWidth(120).Gap(2).Children(func() {
								ui.Text(c, i18n.T("t_agents_ver_installed_label")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
								instText := i18n.T("t_agents_ver_unknown")
								if info.InstalledVersion != "" {
									instText = "v" + info.InstalledVersion
								}
								el := ui.Text(c, instText).FontSize(p.FS(14)).FontWeight(p.MonoFW(700)).Font(p.Mono()).TextColor(p.Text).SingleLine()
								if info.InstalledVersion != "" {
									el.Direction(ui.LeftToRight)
								}
							})

							ui.Column(c).Grow(1).MinWidth(120).Gap(2).Children(func() {
								ui.Text(c, i18n.T("t_agents_ver_latest_label")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
								latText := i18n.T("t_agents_ver_unknown")
								latColor := p.Text
								if info.LatestVersion != "" {
									latText = "v" + info.LatestVersion
									if info.HasUpdate {
										latColor = p.Warning
									} else {
										latColor = p.Success
									}
								}
								el := ui.Text(c, latText).FontSize(p.FS(14)).FontWeight(p.MonoFW(700)).Font(p.Mono()).TextColor(latColor).SingleLine()
								if info.LatestVersion != "" {
									el.Direction(ui.LeftToRight)
								}
							})

							ui.Column(c).AlignItems(ui.End).Gap(4).Children(func() {
								if info.HasUpdate {
									uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_agents_ver_has_update_short"))
								} else if info.InstalledVersion != "" && info.LatestVersion != "" {
									uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_agents_ver_uptodate_short"))
								}
								uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, i18n.T("t_agents_ver_channel_label")+": "+agentInstallChannelLabel(info.InstallChannel))
							})
						})

						if info.LatestSource != "" {
							ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Text(c, i18n.T("t_agents_ver_source_label")).FontSize(p.FS(11)).TextColor(p.TextMuted)
								ui.Text(c, info.LatestSource).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
							})
						}

						if len(opts) == 0 {
							ui.Text(c, i18n.T("t_agents_ver_no_options")).FontSize(p.FS(12)).TextColor(p.TextSecondary)
						} else {
							if len(opts) > 1 {
								uikit.RenderFieldLabel(c, p, i18n.T("t_agents_ver_method_label"), "")
								ui.Row(c).Gap(6).Wrap().Children(func() {
									for i, o := range opts {
										lbl := o.Label
										if o.Recommended {
											lbl += " (" + i18n.T("t_agents_ver_recommended_tag") + ")"
										}
										if uikit.RenderToggleChip(c, p, "aupd-opt-"+o.Channel, lbl, m.agentUpdateModal.SelectedOptIndex == i) {
											m.agentUpdateModal.SelectedOptIndex = i
										}
									}
								})
							}

							curOpt := opts[m.agentUpdateModal.SelectedOptIndex]
							if curOpt.Command != "" {
								uikit.RenderFieldLabel(c, p, i18n.T("t_agents_ver_cmd_label"), "")
								ui.Row(c).FillWidth().Padding(8, 10).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Gap(8).Children(func() {
									ui.Text(c, curOpt.Command).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Text).Grow(1).SingleLine()
									uikit.RenderCopyIconButton(c, p, "aupd-copy-cmd", i18n.T("t_agents_ver_copy_cmd"), curOpt.Command, m.copyTextToClipboard)
								})
							} else if curOpt.DownloadURL != "" {
								ui.Row(c).FillWidth().Padding(8, 10).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Gap(8).Children(func() {
									ui.Text(c, curOpt.DownloadURL).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).Grow(1).SingleLine()
									uikit.RenderCopyIconButton(c, p, "aupd-copy-url", i18n.T("t_agents_copy_endpoint"), curOpt.DownloadURL, m.copyTextToClipboard)
								})
							}
						}
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Background(p.Card).AlignItems(ui.Center).Wrap().Children(func() {
						recheckLbl := i18n.T("t_agents_ver_recheck")
						if m.agentVersionChecking {
							recheckLbl = i18n.T("t_agents_ver_checking")
						}
						if uikit.RenderPillButton(c, p, "aupd-recheck", uikit.IconRefresh, recheckLbl, false) {
							m.checkSingleAgentVersionAsync(ag)
						}
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "aupd-cancel", nil, i18n.T("t_agents_action_close"), false) {
							m.agentUpdateModal.Open = false
						}
						if len(opts) > 0 {
							curOpt := opts[m.agentUpdateModal.SelectedOptIndex]
							if curOpt.Command != "" {
								if uikit.RenderPillButton(c, p, "aupd-run-ext", uikit.IconExternalLink, i18n.T("t_agents_ver_run_external"), false) {
									m.executeAgentUpdate(ag, curOpt, true)
								}
								if uikit.RenderPrimaryAction(c, p, "aupd-run-emb", uikit.IconTerminal, i18n.T("t_agents_ver_run_embedded")) {
									m.executeAgentUpdate(ag, curOpt, false)
								}
							} else if curOpt.DownloadURL != "" {
								if uikit.RenderPrimaryAction(c, p, "aupd-dl", uikit.IconExternalLink, i18n.T("t_agents_ver_open_download")) {
									m.executeAgentUpdate(ag, curOpt, false)
								}
							}
						}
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
		"claude":      {"2.1.318", "2.1.336", "Anthropic Official", "native", true},
		"codex":       {"0.175.0", "0.175.0", "GitHub Releases", "npm", false},
		"gemini":      {"0.38.0", "0.40.1", "npm", "npm", true},
		"grokbuild":   {"1.0.95", "1.0.100", "xAI Official", "native", true},
		"opencode":    {"1.1.24", "1.1.24", "npm", "npm", false},
		"kiro":        {"3.8.2", "3.8.2", "Kiro CLI Official", "native", false},
		"cursor":      {"3.32.20", "3.32.25", "Cursor Official", "winget", true},
		"antigravity": {"1.5.21", "1.5.24", "Google Official", "native", true},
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
