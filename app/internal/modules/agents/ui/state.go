package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"github.com/egoist/mygo/ui/editor"
)

// --- 异步发现与刷新 ---

// RefreshAgentsAsync 并行发现全环境 Agent、配置方案与 OAuth 账号并回写 UI，同时保留远端 SSH 发现项。
func (m *Module) RefreshAgentsAsync() {
	if m.isDemo() {
		m.toast(i18n.T("t_demo_refresh_title"), i18n.T("t_demo_refresh_desc"), "info")
		return
	}
	m.RefreshAgentsForEnvsAsync(nil)
}

// RefreshAgentsForEnvsAsync 按指定环境列表（为空时使用宿主环境或自动探测）异步发现 Agent、配置方案与账号，
// 合并 SSH 远端已同步 Agent，并发布 AgentsRefreshedEvent。
func (m *Module) RefreshAgentsForEnvsAsync(explicitEnvs []envscan.Environment) {
	if m.isDemo() {
		return
	}
	if m.scanning && len(explicitEnvs) == 0 {
		return
	}
	m.scanSeq++
	seq := m.scanSeq
	m.scanning = true
	m.scanStage = i18n.T("t_nav_scan_stage_envs")

	cfg := m.cfg()
	envs := append([]envscan.Environment(nil), explicitEnvs...)
	if len(envs) == 0 {
		envs = append([]envscan.Environment(nil), m.environments()...)
	}
	includeWSL := cfg.IncludeWSL
	customCfgs := append([]appcfg.CustomConfigEntry(nil), cfg.CustomConfigs...)
	overrides := make(map[string]string, len(cfg.AgentPathOverrides))
	for k, v := range cfg.AgentPathOverrides {
		overrides[k] = v
	}
	dataDir := m.dataDir()
	pendingUninstallPlans := m.snapshotPendingUninstallPlans()
	discover := m.discoverFn
	if discover == nil {
		discover = registry.DiscoverAll
	}

	run := func() {
		if len(envs) == 0 && m.discoverFn == nil {
			envs = envscan.Discover(includeWSL)
		}
		localEnvs := make([]envscan.Environment, 0, len(envs))
		for _, env := range envs {
			if env.Kind == envscan.KindSSH {
				continue
			}
			localEnvs = append(localEnvs, env)
		}

		var (
			wg          sync.WaitGroup
			agents      []registry.DiscoveredAgent
			profiles    []registry.ConfigProfile
			accounts    []registry.SavedOAuthAccount
			goneTargets map[string]bool
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			agents = discover(localEnvs, customCfgs, overrides)
		}()
		go func() {
			defer wg.Done()
			if dataDir != "" {
				profiles, _ = registry.ListConfigProfiles(dataDir)
				accounts, _ = registry.ListSavedAccounts(dataDir)
			}
			if len(pendingUninstallPlans) > 0 {
				goneTargets = make(map[string]bool, len(pendingUninstallPlans))
				chkCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				for k, plan := range pendingUninstallPlans {
					if registry.IsUninstallPlanTargetGone(chkCtx, plan) {
						goneTargets[k] = true
					}
				}
			}
		}()
		wg.Wait()

		m.updateUI(func() {
			if m.scanSeq != seq {
				return
			}
			var remoteAgents []registry.DiscoveredAgent
			if prov, ok := host.UseService[registry.RemoteDiscoveryProvider](m.host); ok && prov != nil {
				remoteAgents = prov.RemoteSnapshot().Agents
			} else {
				for _, ag := range m.agents {
					if ag.Env.Kind == envscan.KindSSH {
						remoteAgents = append(remoteAgents, ag)
					}
				}
			}
			m.agents = append(agents, remoteAgents...)
			populateAgentsProtocolNoIO(m.agents)
			if profiles != nil {
				m.configProfiles = profiles
			}
			if accounts != nil {
				m.savedAccounts = accounts
			}
			m.syncAgentActiveProfilesLocked()
			m.reconcilePendingLifecycleLocked(goneTargets)
			m.scanning = false
			m.scanStage = ""
			m.agentVersionChecked = false
			m.publishAgentsRefreshed()
			m.bumpList()
			if m.host != nil && m.host.ActiveModule() == host.ModuleAgents {
				m.ensureAgentVersionsProbed()
			}
		})
	}

	if m.disableDesktop() {
		run()
	} else {
		go run()
	}
}

func (m *Module) mergeRemoteAgentsForEnv(targetEnvID string) {
	prov, ok := host.UseService[registry.RemoteDiscoveryProvider](m.host)
	if !ok || prov == nil {
		return
	}
	snap := prov.RemoteSnapshot()
	replaceEnvs := map[string]bool{}
	if id := strings.TrimSpace(targetEnvID); id != "" {
		replaceEnvs[id] = true
	}
	for _, env := range snap.Envs {
		if id := strings.TrimSpace(env.ID); id != "" {
			replaceEnvs[id] = true
		}
	}
	for _, ag := range snap.Agents {
		if id := strings.TrimSpace(ag.Env.ID); id != "" {
			replaceEnvs[id] = true
		}
	}
	next := make([]registry.DiscoveredAgent, 0, len(m.agents)+len(snap.Agents))
	for _, ag := range m.agents {
		if replaceEnvs[strings.TrimSpace(ag.Env.ID)] {
			continue
		}
		next = append(next, ag)
	}
	next = append(next, snap.Agents...)
	populateAgentsProtocolNoIO(next)
	m.agents = next
	m.syncAgentActiveProfilesLocked()
	m.publishAgentsRefreshed()
	m.bumpList()
}

// --- 查询、筛选与辅助工具 ---

func (m *Module) findAgentByKey(key string) (registry.DiscoveredAgent, int, bool) {
	for i, ag := range m.agents {
		if ag.Key == key {
			return ag, i, true
		}
	}
	return registry.DiscoveredAgent{}, -1, false
}

func (m *Module) installedAgentCount() int {
	n := 0
	for _, ag := range m.agents {
		if ag.Installed {
			n++
		}
	}
	return n
}

func (m *Module) agentCountInEnv(filter string) int {
	n := 0
	for _, ag := range m.agents {
		if ag.Installed && matchesEnvFilter(ag.Env.ID, filter) {
			n++
		}
	}
	return n
}

func matchesEnvFilter(envID, filter string) bool {
	f := strings.ToLower(strings.TrimSpace(filter))
	if f == "" || f == "all" {
		return true
	}
	id := strings.ToLower(strings.TrimSpace(envID))
	switch f {
	case "windows":
		return id == "windows" || (!strings.HasPrefix(id, "wsl:") && !strings.HasPrefix(id, "ssh:"))
	case "wsl":
		return strings.HasPrefix(id, "wsl:")
	case "ssh":
		return strings.HasPrefix(id, "ssh:")
	default:
		return id == f
	}
}

func shortEnvChipLabel(env envscan.Environment) string {
	switch env.Kind {
	case envscan.KindWindows:
		if env.OSVersion != "" {
			return "Windows " + strings.Fields(env.OSVersion)[0]
		}
		return "Windows"
	case envscan.KindWSL:
		name := strings.TrimSpace(env.Distro)
		if name != "" {
			if env.OSVersion != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(env.OSVersion)) {
				name += " " + env.OSVersion
			}
			return "WSL · " + name
		}
		return firstNonEmpty(env.Label, "WSL")
	case envscan.KindSSH:
		if strings.TrimSpace(env.SSHHost) != "" {
			return "SSH · " + env.SSHHost
		}
		return firstNonEmpty(env.Label, "SSH")
	default:
		return firstNonEmpty(env.Label, env.ID)
	}
}

func parseRemoteURI(uri string) (hostID, remotePath string, ok bool) {
	var rest string
	switch {
	case strings.HasPrefix(uri, "ssh://"):
		rest = strings.TrimPrefix(uri, "ssh://")
	case strings.HasPrefix(uri, "sftp://"):
		rest = strings.TrimPrefix(uri, "sftp://")
	default:
		return "", "", false
	}
	idx := strings.IndexByte(rest, '/')
	if idx <= 0 {
		return "", "", false
	}
	return rest[:idx], rest[idx:], true
}

func isAgentRemoteSFTP(ag registry.DiscoveredAgent) bool {
	_, _, ok := parseRemoteURI(ag.PrimaryConfigPath)
	return ok
}

func (m *Module) openRemoteParentInSFTP(targetPath string) bool {
	hostID, remotePath, ok := parseRemoteURI(targetPath)
	if !ok {
		return false
	}
	if m.host != nil {
		m.host.Navigate(host.ModuleSFTP, map[string]string{
			"host_id": hostID,
			"dir":     path.Dir(remotePath),
		})
	}
	return true
}

func hasBuiltinCommandGuide(agentID string) bool {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "codex", "codex_desktop", "claude", "antigravity", "antigravity_cli", "agy", "gemini", "grokbuild", "grok", "opencode", "opencode_desktop", "kiro", "kiro_cli", "cursor", "cursor_cli":
		return true
	default:
		return false
	}
}

func (m *Module) openCommandGuideForAgent(agentID string) {
	if cg, ok := m.cmdGuidePort(); ok && cg != nil {
		cg.OpenAgentGuide(agentID)
		return
	}
	if m.host != nil {
		m.host.Navigate(host.ModuleCommands, agentID)
	}
}

func (m *Module) openEnvPreflightForAgent(agentID string) {
	if envDoc, ok := m.envDoctorPort(); ok && envDoc != nil {
		envDoc.OpenAgentDoctor(agentID)
		return
	}
	if m.host != nil {
		m.host.Navigate(host.ModuleEnv, agentID)
	}
}

func (m *Module) handlePossibleFileLockError(err error, fallbackPath, op string, retryFn func() error) {
	if err == nil {
		return
	}
	if lockErr, ok := filelock.AsFileLockError(err); ok {
		if m.host != nil {
			m.host.OpenFileLock(host.FileLockSpec{
				Path:        firstNonEmpty(lockErr.Path, fallbackPath),
				Operation:   firstNonEmpty(lockErr.Operation, op),
				RetryLabel:  i18n.T("t_common_filelock_kill_and_retry"),
				RetryAction: retryFn,
			})
			return
		}
	}
	m.toast(i18n.Tf("t_common_op_failed", i18n.Args{"op": op}), i18n.FormatError(err), "error")
}

// --- OAuth 账号快速操作（编辑抽屉内嵌面板） ---

func (m *Module) isSavedAccountCurrentlyActive(acc registry.SavedOAuthAccount) bool {
	for _, ag := range m.agents {
		if ag.Spec.ID == acc.AgentID && ag.Env.ID == acc.EnvID && ag.OAuth != nil && ag.OAuth.Active {
			if acc.Fingerprint != "" && ag.OAuth.Fingerprint == acc.Fingerprint {
				return true
			}
		}
	}
	return false
}

func (m *Module) savedAccountsForAgent(agentID, envID string) []registry.SavedOAuthAccount {
	var out []registry.SavedOAuthAccount
	for _, acc := range m.savedAccounts {
		if acc.AgentID == agentID && (envID == "" || acc.EnvID == envID) {
			out = append(out, acc)
		}
	}
	return out
}

func (m *Module) findEnvByID(envID string) (envscan.Environment, bool) {
	for _, env := range m.environments() {
		if env.ID == envID {
			return env, true
		}
	}
	for _, ag := range m.agents {
		if ag.Env.ID == envID {
			return ag.Env, true
		}
	}
	return envscan.Environment{}, false
}

func (m *Module) captureAgentAccountAsync(ag registry.DiscoveredAgent, note string) {
	if ag.OAuth == nil {
		return
	}
	if m.isDemo() {
		now := time.Now().UTC()
		rec := registry.SavedOAuthAccount{
			ID: fmt.Sprintf("demo-cap-%s-%d", ag.Spec.ID, now.UnixMilli()), AgentID: ag.Spec.ID, AgentName: ag.Spec.Name,
			EnvID: ag.Env.ID, EnvLabel: ag.Env.Label, Provider: ag.OAuth.Provider, Account: ag.OAuth.Account,
			DisplayName: ag.OAuth.DisplayName, Plan: ag.OAuth.Plan, AuthMethod: ag.OAuth.AuthMethod, Note: note,
			ExpiresAt: ag.OAuth.ExpiresAt, Fingerprint: ag.OAuth.Fingerprint, SavedAt: now, LastUsedAt: now,
		}
		replaced := false
		for i := range m.savedAccounts {
			if m.savedAccounts[i].AgentID == rec.AgentID && m.savedAccounts[i].EnvID == rec.EnvID && m.savedAccounts[i].Fingerprint == rec.Fingerprint {
				rec.ID = m.savedAccounts[i].ID
				if rec.Note == "" {
					rec.Note = m.savedAccounts[i].Note
				}
				m.savedAccounts[i] = rec
				replaced = true
				break
			}
		}
		if !replaced {
			m.savedAccounts = append([]registry.SavedOAuthAccount{rec}, m.savedAccounts...)
		}
		m.publishAgentsRefreshed()
		m.toast(i18n.T("t_accounts_toast_demo_saved"), ag.Spec.Name+" · "+m.formatAccountDisplay(ag.OAuth.Account), "success")
		return
	}

	dataDir := m.dataDir()
	go func() {
		rec, err := registry.CaptureCurrentAccount(dataDir, ag, note)
		list, _ := registry.ListSavedAccounts(dataDir)
		m.updateUI(func() {
			if err != nil {
				m.toast(i18n.T("t_accounts_toast_save_failed"), i18n.FormatError(err), "error")
				return
			}
			m.savedAccounts = list
			m.publishAgentsRefreshed()
			m.toast(i18n.T("t_accounts_toast_saved"), rec.AgentName+" · "+m.formatAccountDisplay(rec.Account), "success")
		})
	}()
}

func (m *Module) confirmSwitchAccount(acc registry.SavedOAuthAccount) {
	extra := ""
	switch strings.ToLower(strings.TrimSpace(acc.AgentID)) {
	case "kiro", "kiro_cli":
		extra = i18n.T("t_accounts_confirm_switch_extra_kiro")
	case "claude":
		extra = i18n.T("t_accounts_confirm_switch_extra_claude")
	case "copilot", "vscode_copilot":
		extra = i18n.T("t_accounts_confirm_switch_extra_copilot")
	case "antigravity", "antigravity_cli":
		extra = i18n.T("t_accounts_confirm_switch_extra_antigravity")
	}
	message := func(env, account string) string {
		return i18n.Tf("t_accounts_confirm_switch_msg", i18n.Args{
			"agent": firstNonEmpty(acc.AgentName, acc.AgentID), "env": env, "account": account, "extra": extra,
		})
	}
	env := firstNonEmpty(acc.EnvLabel, acc.EnvID)
	m.confirm(host.ConfirmSpec{
		Title:         i18n.T("t_accounts_confirm_switch_title"),
		Message:       message(env, acc.Account),
		MaskedMessage: message(privacy.MaskEnvLabel(env), privacy.MaskAccount(acc.Account)),
		ConfirmLabel: i18n.T("t_accounts_confirm_switch_ok"),
		OnConfirm: func() {
			m.switchSavedAccountAsync(acc)
		},
	})
}

func (m *Module) switchSavedAccountAsync(acc registry.SavedOAuthAccount) {
	if m.isDemo() {
		for i := range m.agents {
			if m.agents[i].Spec.ID == acc.AgentID && m.agents[i].Env.ID == acc.EnvID {
				m.agents[i].OAuth = &registry.OAuthAccount{
					Provider: acc.Provider, Account: acc.Account, DisplayName: acc.DisplayName,
					Plan: acc.Plan, AuthMethod: acc.AuthMethod, ExpiresAt: acc.ExpiresAt,
					Active: true, Fingerprint: acc.Fingerprint, CanSwitch: true,
				}
				registry.RefreshAgentAuthInfo(&m.agents[i])
			}
		}
		for i := range m.savedAccounts {
			if m.savedAccounts[i].ID == acc.ID {
				m.savedAccounts[i].LastUsedAt = time.Now().UTC()
			}
		}
		m.recordChange(appcfg.ChangeRecord{
			Category:    "account",
			Action:      i18n.T("t_accounts_changelog_switch_action"),
			ActionCode:  "oauth_switch",
			AgentID:     acc.AgentID,
			AgentName:   acc.AgentName,
			EnvID:       acc.EnvID,
			EnvLabel:    acc.EnvLabel,
			Summary:     i18n.Tf("t_accounts_changelog_switch_summary", i18n.Args{"account": acc.Account, "plan": firstNonEmpty(acc.Plan, acc.Provider)}),
			CanRollback: true,
		})
		m.publishAgentsRefreshed()
		m.toast(i18n.T("t_accounts_toast_demo_switched_title"), i18n.Tf("t_accounts_toast_demo_switched_desc", i18n.Args{
			"agent":   acc.AgentName,
			"account": m.formatAccountDisplay(acc.Account),
		}), "success")
		return
	}

	targetEnv, ok := m.findEnvByID(acc.EnvID)
	if !ok {
		m.toast(i18n.T("t_accounts_toast_env_unavailable_title"), i18n.Tf("t_accounts_toast_env_unavailable_desc", i18n.Args{
			"env": firstNonEmpty(acc.EnvLabel, acc.EnvID),
		}), "error")
		return
	}
	dataDir := m.dataDir()
	snapDir := m.snapDir()
	maxSnaps := m.cfg().EffectiveMaxSnapshots()
	var matchedAgents []registry.DiscoveredAgent
	for _, ag := range m.agents {
		if ag.Spec.ID == acc.AgentID && ag.Env.ID == targetEnv.ID {
			matchedAgents = append(matchedAgents, ag)
		}
	}
	go func() {
		res, err := registry.SwitchToSavedAccount(dataDir, snapDir, maxSnaps, acc, targetEnv)
		list, _ := registry.ListSavedAccounts(dataDir)
		nextAuths := make(map[string]registry.EndpointAuthInfo, len(matchedAgents))
		if err == nil && res.UpdatedOAuth != nil {
			for _, ag := range matchedAgents {
				agCopy := ag
				agCopy.OAuth = res.UpdatedOAuth
				nextAuths[agCopy.Key] = registry.DetectEndpointAuth(agCopy)
			}
		}
		m.updateUI(func() {
			if err != nil {
				targetPath := ""
				if len(res.WrittenPaths) > 0 {
					targetPath = res.WrittenPaths[0]
				}
				m.handlePossibleFileLockError(err, targetPath, i18n.T("t_accounts_op_switch_account"), func() error {
					_, rerr := registry.SwitchToSavedAccount(dataDir, snapDir, maxSnaps, acc, targetEnv)
					return rerr
				})
				return
			}
			m.savedAccounts = list
			if res.UpdatedOAuth != nil {
				for i := range m.agents {
					if m.agents[i].Spec.ID == acc.AgentID && m.agents[i].Env.ID == targetEnv.ID {
						m.agents[i].OAuth = res.UpdatedOAuth
						if auth, found := nextAuths[m.agents[i].Key]; found {
							m.agents[i].AuthInfo = auth
						}
					}
				}
			}
			if m.host != nil {
				m.host.RefreshChangeLogs()
			}
			m.publishAgentsRefreshed()
			m.toast(i18n.T("t_accounts_toast_switched_title"), i18n.Tf("t_accounts_toast_demo_switched_desc", i18n.Args{
				"agent":   acc.AgentName,
				"account": m.formatAccountDisplay(acc.Account),
			}), "success")
		})
	}()
}

// --- 代理网关模式切换与单 Agent 模型映射 ---

func (m *Module) gatewayModeForAgent(ag registry.DiscoveredAgent) appcfg.RouteMode {
	cfg := m.cfg()
	if raw := strings.TrimSpace(cfg.Gateway.AgentModes[ag.Key]); raw != "" {
		return appcfg.RouteMode(strings.ToLower(raw))
	}
	if raw := strings.TrimSpace(cfg.Gateway.AgentModes[ag.Spec.ID]); raw != "" {
		if ag.Visual.GatewayActive || ag.Env.IsPrimary {
			return appcfg.RouteMode(strings.ToLower(raw))
		}
	}
	return appcfg.RouteDirect
}

func (m *Module) gatewayProxyURLForAgent(ag registry.DiscoveredAgent) string {
	key := strings.TrimSpace(ag.Key)
	if key == "" {
		key = ag.Spec.ID
	}
	return "http://" + m.cfg().EffectiveGatewayClientAddr() + "/proxy/" + url.PathEscape(key)
}

func (m *Module) gatewayClientKey() string {
	cfg := m.cfg()
	if cfg.Gateway.RequireAuth && strings.TrimSpace(cfg.Gateway.AuthToken) != "" {
		return strings.TrimSpace(cfg.Gateway.AuthToken)
	}
	return "agentdeck-gateway"
}

func (m *Module) agentGatewayModelMapKey(ag registry.DiscoveredAgent) string {
	if key := strings.TrimSpace(ag.Key); key != "" {
		return key
	}
	return strings.TrimSpace(ag.Spec.ID)
}

func (m *Module) agentGatewayModelMap(ag registry.DiscoveredAgent) map[string]string {
	cfg := m.cfg()
	if len(cfg.Gateway.AgentModelMaps) == 0 {
		return nil
	}
	key := m.agentGatewayModelMapKey(ag)
	if mm, ok := cfg.Gateway.AgentModelMaps[key]; ok && len(mm) > 0 {
		return mm
	}
	if ag.Spec.ID != "" && ag.Spec.ID != key {
		if mm, ok := cfg.Gateway.AgentModelMaps[ag.Spec.ID]; ok && len(mm) > 0 {
			return mm
		}
	}
	return nil
}

func (m *Module) addAgentGatewayModelMapRule(ag registry.DiscoveredAgent, from, to string) {
	src := strings.TrimSpace(from)
	dst := strings.TrimSpace(to)
	if src == "" || dst == "" {
		return
	}
	key := m.agentGatewayModelMapKey(ag)
	if key == "" {
		return
	}
	if m.host != nil {
		m.host.UpdateConfig(func(cfg *appcfg.Config) {
			if cfg.Gateway.AgentModelMaps == nil {
				cfg.Gateway.AgentModelMaps = map[string]map[string]string{}
			}
			if cfg.Gateway.AgentModelMaps[key] == nil {
				cfg.Gateway.AgentModelMaps[key] = map[string]string{}
			}
			cfg.Gateway.AgentModelMaps[key][src] = dst
		})
		m.host.SaveConfigAsync()
	}
	m.editorDrawer.ModelMapFromDraft = ""
	m.editorDrawer.ModelMapToDraft = ""
	if gw, ok := m.gatewayPort(); ok && gw != nil {
		gw.Reload()
	}
	m.toast(i18n.T("t_agents_model_map_title"), i18n.T("t_agents_model_map_saved"), "success")
}

func (m *Module) deleteAgentGatewayModelMapRule(ag registry.DiscoveredAgent, from string) {
	src := strings.TrimSpace(from)
	if src == "" {
		return
	}
	removed := false
	key := m.agentGatewayModelMapKey(ag)
	if m.host != nil {
		m.host.UpdateConfig(func(cfg *appcfg.Config) {
			if len(cfg.Gateway.AgentModelMaps) == 0 {
				return
			}
			for _, k := range []string{key, ag.Spec.ID} {
				if mm, ok := cfg.Gateway.AgentModelMaps[k]; ok {
					if _, exists := mm[src]; exists {
						delete(mm, src)
						removed = true
					}
					if len(mm) == 0 {
						delete(cfg.Gateway.AgentModelMaps, k)
					}
				}
			}
		})
	}
	if !removed {
		return
	}
	if gw, ok := m.gatewayPort(); ok && gw != nil {
		gw.Reload()
	}
	if m.host != nil {
		m.host.SaveConfigAsync()
	}
	m.toast(i18n.T("t_agents_model_map_title"), i18n.T("t_agents_model_map_saved"), "info")
}

type gatewayModeOperation struct {
	done chan struct{}
	err  error
}

type gatewayModeOperationKey struct {
	mod   *Module
	agent string
}

var gatewayModeOperations sync.Map

type gatewayModeChangeResult struct {
	visual           registry.VisualConfig
	authInfo         *registry.EndpointAuthInfo
	fingerprint      string
	fileFingerprints map[string]string
	backup           *appcfg.DirectEndpointBackup
	record           *appcfg.ChangeRecord
	editorPath       string
	editorText       string
	editorMtime      time.Time
	snapshots        []appcfg.SnapshotMeta
	written          bool
	configRemovedEnv bool
}

func matchesAgentGatewayEndpoint(baseURL, gatewayURL, legacyAgentID string) bool {
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || base.User != nil {
		return false
	}
	gateway, err := url.Parse(strings.TrimSpace(gatewayURL))
	if err != nil || !strings.EqualFold(base.Scheme, gateway.Scheme) || !strings.EqualFold(base.Host, gateway.Host) || base.Host == "" {
		return false
	}
	basePath := strings.TrimRight(base.Path, "/")
	for _, expected := range []string{strings.TrimRight(gateway.Path, "/"), "/proxy/" + legacyAgentID} {
		if expected != "" && (basePath == expected || strings.HasPrefix(basePath, expected+"/")) {
			return true
		}
	}
	return false
}

func planGatewayModeChange(current registry.VisualConfig, mode appcfg.RouteMode, gatewayURL, gatewayKey, agentID string, backup appcfg.DirectEndpointBackup, hasBackup bool) (gatewayModeChangeResult, bool) {
	result := gatewayModeChangeResult{visual: current}
	isGateway := matchesAgentGatewayEndpoint(current.BaseURL, gatewayURL, agentID)
	if mode == appcfg.RouteDirect {
		result.visual.GatewayActive = false
		if !isGateway {
			return result, false
		}
		result.visual.BaseURL, result.visual.APIKey = "", ""
		if hasBackup {
			result.visual.BaseURL, result.visual.APIKey = backup.BaseURL, backup.APIKey
		}
		return result, true
	}
	if isGateway {
		if hasBackup {
			result.backup = &backup
		}
	} else if current.BaseURL != "" || current.APIKey != "" {
		result.backup = &appcfg.DirectEndpointBackup{BaseURL: current.BaseURL, APIKey: current.APIKey}
	}
	result.visual.BaseURL, result.visual.APIKey = gatewayURL, gatewayKey
	result.visual.GatewayActive = true
	return result, true
}

func executeGatewayModeChange(ag registry.DiscoveredAgent, mode appcfg.RouteMode, gatewayURL, gatewayKey string, backup appcfg.DirectEndpointBackup, hasBackup bool, snapDir, dataDir, editorPath string, maxSnaps int) (gatewayModeChangeResult, error) {
	beforeRaw, err := os.ReadFile(ag.PrimaryConfigPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return gatewayModeChangeResult{}, err
	}
	if err == nil {
		format := formats.Detect(ag.PrimaryConfigPath)
		if file, ok := ag.PrimaryFile(); ok && file.Format != "" {
			format = file.Format
		}
		if err := formats.Validate(format, string(beforeRaw)); err != nil {
			return gatewayModeChangeResult{}, err
		}
	}
	current := registry.ReadVisualConfig(ag)
	result, write := planGatewayModeChange(current, mode, gatewayURL, gatewayKey, ag.Spec.ID, backup, hasBackup)
	if write {
		directURL, directKey := "", ""
		if mode == appcfg.RouteDirect {
			directURL, directKey = result.visual.BaseURL, result.visual.APIKey
		}
		if err := registry.ConfigureGatewayRouteWithAuth(ag, mode, gatewayURL, gatewayKey, directURL, directKey, snapDir, maxSnaps); err != nil {
			return gatewayModeChangeResult{}, err
		}
		result.visual = registry.ReadVisualConfig(ag)
		afterRaw, _ := os.ReadFile(ag.PrimaryConfigPath)
		if !bytes.Equal(beforeRaw, afterRaw) {
			result.written = true
			if ag.Spec.ID == "claude" {
				result.configRemovedEnv = registry.DetectClaudeRemovedEnv(string(beforeRaw), string(afterRaw))
			}
			diffText, add, del := appcfg.BuildCompactDiff(string(beforeRaw), string(afterRaw), 60)
			snapPath := appcfg.LatestSnapshotPath(snapDir, ag.Spec.ID, ag.PrimaryConfigPath)
			rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category: "gateway", Action: i18n.T("t_agents_changelog_gateway_switch"), ActionCode: "gateway_switch",
				AgentID: ag.Spec.ID, AgentName: ag.Spec.Name, EnvID: ag.Env.ID, EnvLabel: ag.Env.Label,
				TargetPath: ag.PrimaryConfigPath, SnapshotPath: snapPath,
				Summary:    i18n.Tf("t_agents_changelog_gateway_switch_summary", i18n.Args{"mode": mode}),
				AddedLines: add, RemovedLines: del, DiffPreview: diffText, CanRollback: snapPath != "",
			})
			result.record = &rec
		}
	}
	if editorPath != "" {
		if raw, err := os.ReadFile(editorPath); err == nil {
			result.editorPath, result.editorText = editorPath, string(raw)
			if info, err := os.Stat(editorPath); err == nil {
				result.editorMtime = info.ModTime()
			}
			result.snapshots, _ = appcfg.ListSnapshots(snapDir, ag.Spec.ID, editorPath)
		}
	}
	agCopy := ag
	agCopy.Visual = result.visual
	auth := registry.DetectEndpointAuth(agCopy)
	result.authInfo = &auth
	registry.RefreshAgentConfigFingerprint(&agCopy)
	result.fingerprint = agCopy.ConfigFingerprint
	result.fileFingerprints = agCopy.ConfigFileFingerprints
	return result, nil
}

func (m *Module) commitGatewayModeChange(ag registry.DiscoveredAgent, mode appcfg.RouteMode, modeKey string, result gatewayModeChangeResult) {
	if m.host != nil {
		m.host.UpdateConfig(func(cfg *appcfg.Config) {
			if cfg.Gateway.AgentModes == nil {
				cfg.Gateway.AgentModes = map[string]string{}
			}
			if cfg.Gateway.DirectBackups == nil {
				cfg.Gateway.DirectBackups = map[string]appcfg.DirectEndpointBackup{}
			}
			cfg.Gateway.AgentModes[modeKey] = string(mode)
			if result.backup == nil {
				delete(cfg.Gateway.DirectBackups, modeKey)
			} else {
				cfg.Gateway.DirectBackups[modeKey] = *result.backup
			}
		})
	}
	if result.record != nil {
		m.recordChange(*result.record)
	}
	if _, idx, ok := m.findAgentByKey(ag.Key); ok {
		m.agents[idx].Visual = result.visual
		if result.authInfo != nil {
			m.agents[idx].AuthInfo = *result.authInfo
		} else if m.isDemo() {
			registry.RefreshAgentAuthInfo(&m.agents[idx])
		}
		if !m.isDemo() && result.fingerprint != "" {
			m.agents[idx].ConfigFingerprint = result.fingerprint
			m.agents[idx].ConfigFileFingerprints = result.fileFingerprints
		}
		m.syncAgentActiveProfilesLocked()
		m.syncEditorActiveProfileLinkLocked(ag.Key)
	}
	if m.editorDrawer.Open && m.editorDrawer.AgentKey == ag.Key {
		m.editorDrawer.BaseURL, m.editorDrawer.APIKey = result.visual.BaseURL, result.visual.APIKey
		m.editorDrawer.AuthMode = result.visual.AuthMode
		if result.editorPath != "" && result.editorPath == m.editorDrawer.LoadedPath {
			m.editorDrawer.OriginalText = result.editorText
			m.editorDrawer.LoadedMtime = result.editorMtime
			m.editorDrawer.ExternalModified = false
			original, edited := editor.NewBuffer(result.editorText), editor.NewBuffer(result.editorText)
			lang := editor.LanguageForText(filepath.Base(result.editorPath), result.editorText)
			original.SetLanguage(lang)
			edited.SetLanguage(lang)
			m.editorDrawer.OriginalBuf, m.editorDrawer.EditBuf = original, edited
			m.editorDrawer.CodeEditor = &editor.State{Buffer: edited, DiffBase: original, SoftWrap: m.editorDrawer.SoftWrap}
			m.editorDrawer.DiffViewer = &editor.DiffState{Old: original, New: edited, Layout: editor.DiffSplit, Editable: true, Wrap: m.editorDrawer.SoftWrap}
			m.editorDrawer.Snapshots = result.snapshots
			m.syncEditorWatchSnapshot()
		}
	}
	if gw, ok := m.gatewayPort(); ok && gw != nil {
		gw.Reload()
	}
	if m.host != nil {
		m.host.SaveConfigAsync()
	}
	m.publishAgentsRefreshed()
}

func (m *Module) applyAgentGatewayMode(ag registry.DiscoveredAgent, mode appcfg.RouteMode) *gatewayModeOperation {
	modeKey := ag.Key
	if strings.TrimSpace(modeKey) == "" {
		modeKey = ag.Spec.ID
	}
	key := gatewayModeOperationKey{mod: m, agent: modeKey}
	op := &gatewayModeOperation{done: make(chan struct{})}
	if current, loaded := gatewayModeOperations.LoadOrStore(key, op); loaded {
		return current.(*gatewayModeOperation)
	}
	finish := func(err error) { op.err = err; gatewayModeOperations.Delete(key); close(op.done) }
	if mode != appcfg.RouteDirect && mode != appcfg.RouteRouting && mode != appcfg.RouteAggregation {
		finish(i18n.NewError("t_err_mapper_unsupported_route_mode", "Unsupported gateway routing mode: {mode}", i18n.Args{"mode": mode}, nil))
		return op
	}
	gwBase, gwKey := m.gatewayProxyURLForAgent(ag), m.gatewayClientKey()
	backup, hasBackup := m.cfg().Gateway.DirectBackups[modeKey]
	if m.isDemo() {
		if live, _, ok := m.findAgentByKey(ag.Key); ok {
			ag.Visual = live.Visual
		}
		result, write := planGatewayModeChange(ag.Visual, mode, gwBase, gwKey, ag.Spec.ID, backup, hasBackup)
		m.commitGatewayModeChange(ag, mode, modeKey, result)
		if write {
			m.recordChange(appcfg.ChangeRecord{
				Category: "gateway", Action: i18n.T("t_agents_changelog_gateway_switch"), ActionCode: "gateway_switch",
				AgentID: ag.Spec.ID, AgentName: ag.Spec.Name, EnvID: ag.Env.ID, EnvLabel: ag.Env.Label,
				TargetPath: ag.PrimaryConfigPath,
				Summary:    i18n.Tf("t_agents_changelog_gateway_switch_demo", i18n.Args{"mode": mode, "url": gwBase}), CanRollback: true,
			})
		}
		m.toast(i18n.T("t_agents_toast_demo_mode"), i18n.Tf("t_agents_toast_demo_gateway_switched", i18n.Args{"name": ag.Spec.Name, "env": ag.Env.Label, "mode": mode}), "success")
		finish(nil)
		return op
	}
	snapDir, dataDir, maxSnaps := m.snapDir(), m.dataDir(), m.cfg().EffectiveMaxSnapshots()
	editorPath := ""
	if m.editorDrawer.Open && m.editorDrawer.AgentKey == ag.Key {
		editorPath = m.editorDrawer.LoadedPath
	}
	go func() {
		result, err := executeGatewayModeChange(ag, mode, gwBase, gwKey, backup, hasBackup, snapDir, dataDir, editorPath, maxSnaps)
		var reloadPlan registry.ClientReloadPlan
		if err == nil && result.written {
			reloadPlan = m.evalClientReload(registry.ClientReloadRequest{
				AgentID:          ag.Spec.ID,
				AgentName:        ag.Spec.Name,
				Env:              ag.Env,
				ChangeKind:       registry.ChangeKindConfig,
				ChangedAt:        time.Now(),
				WrittenPaths:     []string{ag.PrimaryConfigPath},
				ConfigRemovedEnv: result.configRemovedEnv,
			})
		}
		m.updateUI(func() {
			defer finish(err)
			if err != nil {
				m.handlePossibleFileLockError(err, ag.PrimaryConfigPath, i18n.T("t_agents_op_gateway_switch"), func() error {
					queued := make(chan *gatewayModeOperation, 1)
					m.updateUI(func() { queued <- m.applyAgentGatewayMode(ag, mode) })
					retry := <-queued
					<-retry.done
					return retry.err
				})
				return
			}
			m.commitGatewayModeChange(ag, mode, modeKey, result)
			m.toast(i18n.T("t_agents_toast_gateway_updated"), fmt.Sprintf("%s -> %s", ag.Spec.Name, mode), "success")
			if reloadPlan.HasActionableClients() {
				m.PromptClientReload(reloadPlan)
			}
		})
	}()
	return op
}

// --- 演示数据构建与本地化热刷新 ---

// LoadDemoData 载入覆盖主流 CLI/IDE/双形态 Agent、配置方案、OAuth 账号与版本对比的完整演示数据。
func (m *Module) LoadDemoData() {
	m.buildAndApplyDemoData()
}

// RefreshDemoLocalizedData 在语言热切换时重新构建本地化演示文本。
func (m *Module) RefreshDemoLocalizedData() {
	m.buildAndApplyDemoData()
}

func (m *Module) buildAndApplyDemoData() {
	now := time.Now()
	winEnv := envscan.Environment{
		ID: "windows", Kind: envscan.KindWindows, Label: "Windows 11 (24H2)",
		OSFamily: "windows11", OSVersion: "11 24H2", OSPrettyName: "Windows 11 Pro (24H2)",
		HomeDir: `C:\Users\demo`, AppDataDir: `C:\Users\demo\AppData\Roaming`,
		XDGConfigDir: `C:\Users\demo\.config`, XDGDataDir: `C:\Users\demo\.local\share`,
		IsPrimary: true, Available: true,
	}
	wslEnv := envscan.Environment{
		ID: "wsl:ubuntu-24.04:demo", Kind: envscan.KindWSL, Label: "WSL · Ubuntu 24.04 (demo)",
		Distro: "Ubuntu-24.04", OSFamily: "ubuntu", OSVersion: "24.04", OSPrettyName: "Ubuntu 24.04.1 LTS",
		HomeDir:      `\\wsl.localhost\Ubuntu-24.04\home\demo`,
		XDGConfigDir: `\\wsl.localhost\Ubuntu-24.04\home\demo\.config`,
		XDGDataDir:   `\\wsl.localhost\Ubuntu-24.04\home\demo\.local\share`,
		Available:    true,
	}

	rawFiles := map[string]string{
		`C:\Users\demo\.claude\settings.json`:                          "{\n  \"model\": \"claude-sonnet-4-5-20250929\",\n  \"env\": {\n    \"ANTHROPIC_BASE_URL\": \"http://127.0.0.1:18787/proxy/claude\",\n    \"ANTHROPIC_AUTH_TOKEN\": \"agentdeck-gateway\",\n    \"ANTHROPIC_SMALL_FAST_MODEL\": \"claude-haiku-4-5\"\n  },\n  \"permissions\": {\n    \"defaultMode\": \"acceptEdits\"\n  }\n}\n",
		`C:\Users\demo\.claude.json`:                                   "{\n  \"mcpServers\": {\n    \"filesystem\": {\n      \"command\": \"npx\",\n      \"args\": [\"-y\", \"@modelcontextprotocol/server-filesystem\", \"D:\\\\code\"]\n    }\n  }\n}\n",
		`C:\Users\demo\.codex\config.toml`:                             i18n.T("t_demo_raw_codex_comment") + "\nmodel = \"gpt-5.4\"\nmodel_provider = \"openai\"\napproval_policy = \"on-request\"\n\n[model_providers.custom]\nname = \"AgentDeck Gateway\"\nbase_url = \"http://127.0.0.1:18787/proxy/codex/v1\"\nwire_api = \"responses\"\n",
		`C:\Users\demo\.gemini\.env`:                                   i18n.T("t_demo_raw_gemini_comment") + "\nGEMINI_API_KEY=AIzaSyDemoKey000000000000000\nGOOGLE_GEMINI_BASE_URL=https://generativelanguage.googleapis.com\nGEMINI_MODEL=gemini-2.5-pro\n",
		`C:\Users\demo\.gemini\settings.json`:                          "{\n  \"security\": {\n    \"auth\": {\n      \"selectedType\": \"gemini-api-key\"\n    }\n  }\n}\n",
		`C:\Users\demo\.grok\config.toml`:                              i18n.T("t_demo_raw_grok_comment") + "\n[models]\ndefault = \"grok-4.7\"\n",
		`C:\Users\demo\.config\opencode\opencode.jsonc`:                "{\n" + i18n.T("t_demo_raw_opencode_comment") + "\n  \"model\": \"anthropic/claude-sonnet-4-5\"\n}\n",
		`C:\Users\demo\.kiro\settings\cli.json`:                        "{\n  \"telemetry\": false,\n  \"defaultModel\": \"auto\"\n}\n",
		`C:\Users\demo\.cursor\cli-config.json`:                        "{\n  \"model\": \"claude-4.5-sonnet\",\n  \"autoApproveRead\": true\n}\n",
		`C:\Users\demo\.gemini\antigravity\mcp_config.json`:            "{\n  \"mcpServers\": {}\n}\n",
		`\\wsl.localhost\Ubuntu-24.04\home\demo\.claude\settings.json`: "{\n  \"model\": \"claude-opus-4-1\",\n  \"env\": {\n    \"ANTHROPIC_BASE_URL\": \"https://api.anthropic.com\",\n    \"ANTHROPIC_AUTH_TOKEN\": \"sk-ant-wsl-demo-9988\"\n  }\n}\n",
	}

	makeAgent := func(id string, env envscan.Environment, running bool, pids []int, visual registry.VisualConfig, files []registry.DiscoveredFile) registry.DiscoveredAgent {
		spec, _ := registry.FindSpec(id)
		primary := ""
		if len(files) > 0 {
			primary = files[0].AbsPath
		}
		return registry.DiscoveredAgent{
			Key: env.ID + ":" + id, Spec: spec, Env: env, Installed: true, Running: running,
			RunningPIDs: pids, Visual: visual, Files: files, PrimaryConfigPath: primary,
		}
	}

	agents := []registry.DiscoveredAgent{
		makeAgent("claude", winEnv, true, []int{18420}, registry.VisualConfig{
			BaseURL: "http://127.0.0.1:18787/proxy/claude", APIKey: "agentdeck-gateway",
			Model: "claude-sonnet-4-5-20250929", FastModel: "claude-haiku-4-5", GatewayActive: true,
		}, []registry.DiscoveredFile{
			{Spec: registry.ConfigFileSpec{Role: "settings", Label: i18n.T("t_demo_file_settings_json"), Format: formats.FormatJSON, Editable: true, Primary: true}, AbsPath: `C:\Users\demo\.claude\settings.json`, Exists: true, Size: 268, ModTime: now.Add(-12 * time.Minute), Format: formats.FormatJSON},
			{Spec: registry.ConfigFileSpec{Role: "mcp", Label: i18n.T("t_demo_file_claude_mcp"), Format: formats.FormatJSON, Editable: true}, AbsPath: `C:\Users\demo\.claude.json`, Exists: true, Size: 224, ModTime: now.Add(-2 * time.Hour), Format: formats.FormatJSON},
		}),
		makeAgent("codex", winEnv, true, []int{22104}, registry.VisualConfig{
			BaseURL: "https://api.openai.com/v1", APIKey: "sk-proj-demo-codex-8812", Model: "gpt-5.4", WireAPI: "responses",
		}, []registry.DiscoveredFile{
			{Spec: registry.ConfigFileSpec{Role: "config", Label: i18n.T("t_demo_file_config_toml"), Format: formats.FormatTOML, Editable: true, Primary: true}, AbsPath: `C:\Users\demo\.codex\config.toml`, Exists: true, Size: 312, ModTime: now.Add(-25 * time.Minute), Format: formats.FormatTOML},
		}),
		makeAgent("gemini", winEnv, false, nil, registry.VisualConfig{
			BaseURL: "https://generativelanguage.googleapis.com", APIKey: "AIzaSyDemoKey000000000000000", Model: "gemini-2.5-pro",
		}, []registry.DiscoveredFile{
			{Spec: registry.ConfigFileSpec{Role: "env", Label: i18n.T("t_demo_file_env"), Format: formats.FormatEnv, Editable: true, Primary: true}, AbsPath: `C:\Users\demo\.gemini\.env`, Exists: true, Size: 158, ModTime: now.Add(-3 * time.Hour), Format: formats.FormatEnv},
			{Spec: registry.ConfigFileSpec{Role: "settings", Label: i18n.T("t_demo_file_settings_json"), Format: formats.FormatJSON, Editable: true}, AbsPath: `C:\Users\demo\.gemini\settings.json`, Exists: true, Size: 175, ModTime: now.Add(-3 * time.Hour), Format: formats.FormatJSON},
		}),
		makeAgent("grokbuild", winEnv, false, nil, registry.VisualConfig{
			BaseURL: "https://api.x.ai/v1", Model: "grok-4.7", WireAPI: "responses",
		}, []registry.DiscoveredFile{
			{Spec: registry.ConfigFileSpec{Role: "config", Label: i18n.T("t_demo_file_config_toml"), Format: formats.FormatTOML, Editable: true, Primary: true}, AbsPath: `C:\Users\demo\.grok\config.toml`, Exists: true, Size: 215, ModTime: now.Add(-5 * time.Hour), Format: formats.FormatTOML},
		}),
		makeAgent("opencode", winEnv, false, nil, registry.VisualConfig{
			BaseURL: "https://api.anthropic.com", Model: "anthropic/claude-sonnet-4-5",
		}, []registry.DiscoveredFile{
			{Spec: registry.ConfigFileSpec{Role: "config", Label: i18n.T("t_demo_file_opencode_jsonc"), Format: formats.FormatJSONC, Editable: true, Primary: true}, AbsPath: `C:\Users\demo\.config\opencode\opencode.jsonc`, Exists: true, Size: 240, ModTime: now.Add(-1 * time.Hour), Format: formats.FormatJSONC},
		}),
		makeAgent("kiro", winEnv, true, []int{9512}, registry.VisualConfig{
			Model: "auto",
		}, []registry.DiscoveredFile{
			{Spec: registry.ConfigFileSpec{Role: "ide_settings", Label: i18n.T("t_demo_file_settings_json"), Format: formats.FormatJSONC, Editable: true, Primary: true}, AbsPath: `C:\Users\demo\AppData\Roaming\Kiro\User\settings.json`, Exists: true, Size: 112, ModTime: now.Add(-6 * time.Hour), Format: formats.FormatJSONC},
		}),
		makeAgent("kiro_cli", winEnv, false, nil, registry.VisualConfig{
			Model: "auto",
		}, []registry.DiscoveredFile{
			{Spec: registry.ConfigFileSpec{Role: "settings", Label: i18n.T("t_demo_file_kiro_cli"), Format: formats.FormatJSON, Editable: true, Primary: true}, AbsPath: `C:\Users\demo\.kiro\settings\cli.json`, Exists: true, Size: 54, ModTime: now.Add(-6 * time.Hour), Format: formats.FormatJSON},
		}),
		makeAgent("cursor", winEnv, false, nil, registry.VisualConfig{
			Model: "claude-4.5-sonnet",
		}, []registry.DiscoveredFile{
			{Spec: registry.ConfigFileSpec{Role: "settings", Label: i18n.T("t_demo_file_settings_json"), Format: formats.FormatJSONC, Editable: true, Primary: true}, AbsPath: `C:\Users\demo\AppData\Roaming\Cursor\User\settings.json`, Exists: true, Size: 148, ModTime: now.Add(-8 * time.Hour), Format: formats.FormatJSONC},
		}),
		makeAgent("cursor_cli", winEnv, false, nil, registry.VisualConfig{
			Model: "claude-4.5-sonnet",
		}, []registry.DiscoveredFile{
			{Spec: registry.ConfigFileSpec{Role: "cli_config", Label: i18n.T("t_demo_file_cursor_cli"), Format: formats.FormatJSON, Editable: true, Primary: true}, AbsPath: `C:\Users\demo\.cursor\cli-config.json`, Exists: true, Size: 68, ModTime: now.Add(-8 * time.Hour), Format: formats.FormatJSON},
		}),
		makeAgent("antigravity", winEnv, true, []int{14320}, registry.VisualConfig{
			Model: "gemini-3-pro",
		}, []registry.DiscoveredFile{
			{Spec: registry.ConfigFileSpec{Role: "ide_settings", Label: i18n.T("t_demo_file_settings_json"), Format: formats.FormatJSONC, Editable: true, Primary: true}, AbsPath: `C:\Users\demo\AppData\Roaming\Antigravity\User\settings.json`, Exists: true, Size: 120, ModTime: now.Add(-40 * time.Minute), Format: formats.FormatJSONC},
			{Spec: registry.ConfigFileSpec{Role: "mcp", Label: i18n.T("t_demo_file_antigravity_mcp"), Format: formats.FormatJSON, Editable: true, SharedWithSibling: true}, AbsPath: `C:\Users\demo\.gemini\antigravity\mcp_config.json`, Exists: true, Size: 170, ModTime: now.Add(-40 * time.Minute), Format: formats.FormatJSON},
		}),
		makeAgent("antigravity_cli", winEnv, false, nil, registry.VisualConfig{
			Model: "gemini-3-pro",
		}, []registry.DiscoveredFile{
			{Spec: registry.ConfigFileSpec{Role: "settings", Label: i18n.T("t_demo_file_settings_json"), Format: formats.FormatJSON, Editable: true, Primary: true}, AbsPath: `C:\Users\demo\.gemini\antigravity-cli\settings.json`, Exists: true, Size: 96, ModTime: now.Add(-45 * time.Minute), Format: formats.FormatJSON},
		}),
		makeAgent("claude", wslEnv, false, nil, registry.VisualConfig{
			BaseURL: "https://api.anthropic.com", APIKey: "sk-ant-wsl-demo-9988", Model: "claude-opus-4-1",
		}, []registry.DiscoveredFile{
			{Spec: registry.ConfigFileSpec{Role: "settings", Label: i18n.T("t_demo_file_settings_json"), Format: formats.FormatJSON, Editable: true, Primary: true}, AbsPath: `\\wsl.localhost\Ubuntu-24.04\home\demo\.claude\settings.json`, Exists: true, Size: 162, ModTime: now.Add(-90 * time.Minute), Format: formats.FormatJSON},
		}),
	}

	agents[0].InstallKind, agents[0].HasCLI, agents[0].CLIPath = registry.InstallKindCLI, true, `C:\Users\demo\.local\bin\claude.exe`
	agents[1].InstallKind, agents[1].HasCLI, agents[1].CLIPath = registry.InstallKindCLI, true, `C:\Users\demo\AppData\Roaming\npm\codex.cmd`
	agents[2].InstallKind, agents[2].HasCLI, agents[2].CLIPath = registry.InstallKindCLI, true, `C:\Users\demo\AppData\Roaming\npm\gemini.cmd`
	agents[3].InstallKind, agents[3].HasCLI, agents[3].CLIPath = registry.InstallKindCLI, true, `C:\Users\demo\.local\bin\grok.exe`
	agents[4].InstallKind, agents[4].HasCLI, agents[4].CLIPath = registry.InstallKindCLI, true, `C:\Users\demo\.local\bin\opencode.exe`
	agents[5].InstallKind, agents[5].HasDesktopApp, agents[5].AppExePath, agents[5].AppDisplayName, agents[5].AppVersion = registry.InstallKindIDE, true, `C:\Users\demo\AppData\Local\Programs\Kiro\Kiro.exe`, "Kiro IDE", "1.6.8"
	agents[6].InstallKind, agents[6].HasCLI, agents[6].CLIPath = registry.InstallKindCLI, true, `C:\Users\demo\AppData\Local\Kiro-Cli\kiro-cli.exe`
	agents[7].InstallKind, agents[7].HasDesktopApp, agents[7].AppExePath, agents[7].AppDisplayName, agents[7].AppVersion = registry.InstallKindIDE, true, `C:\Users\demo\AppData\Local\Programs\cursor\Cursor.exe`, "Cursor IDE", "3.32.20"
	agents[8].InstallKind, agents[8].HasCLI, agents[8].CLIPath = registry.InstallKindCLI, true, `C:\Users\demo\AppData\Local\cursor-agent\cursor-agent.ps1`
	agents[9].InstallKind, agents[9].HasDesktopApp, agents[9].AppExePath, agents[9].AppDisplayName, agents[9].AppVersion = registry.InstallKindIDE, true, `C:\Users\demo\AppData\Local\Programs\Antigravity\Antigravity.exe`, "Antigravity IDE", "1.20.5"
	agents[10].InstallKind, agents[10].HasCLI, agents[10].CLIPath = registry.InstallKindCLI, true, `C:\Users\demo\.local\bin\agy.exe`
	agents[11].InstallKind, agents[11].HasCLI, agents[11].CLIPath = registry.InstallKindCLI, true, `\\wsl.localhost\Ubuntu-24.04\home\demo\.local\bin\claude`

	agents[0].OAuth = &registry.OAuthAccount{
		Provider: "Anthropic Claude", Account: "dev.primary@gmail.com", DisplayName: "Demo Main",
		Plan: "Max 20x", AuthMethod: "oauth", ExpiresAt: now.Add(6 * time.Hour).UTC(), Active: true,
		SourcePath: `C:\Users\demo\.claude\.credentials.json`, Fingerprint: "demo-claude-1", CanSwitch: true,
	}
	agents[1].OAuth = &registry.OAuthAccount{
		Provider: "OpenAI ChatGPT", Account: "codex.pro@example.com", DisplayName: "Codex Dev",
		Plan: "ChatGPT Plus", AuthMethod: "chatgpt", ExpiresAt: now.Add(18 * time.Hour).UTC(), Active: true,
		SourcePath: `C:\Users\demo\.codex\auth.json`, Fingerprint: "demo-codex-1", CanSwitch: true,
	}
	agents[2].OAuth = &registry.OAuthAccount{
		Provider: "Google OAuth", Account: "gemini.work@gmail.com",
		Plan: "OAuth", AuthMethod: "oauth", ExpiresAt: now.Add(55 * time.Minute).UTC(), Active: true,
		SourcePath: `C:\Users\demo\.gemini\oauth_creds.json`, Fingerprint: "demo-gemini-1", CanSwitch: true,
	}
	agents[5].OAuth = &registry.OAuthAccount{
		Provider: "Kiro (Google)", Account: "Google · EHGA3GRVQMUK",
		Plan: "social · IDE", AuthMethod: "social", ExpiresAt: now.Add(3 * time.Hour).UTC(), Active: true,
		SourcePath: `C:\Users\demo\.aws\sso\cache\kiro-auth-token.json`, Fingerprint: "demo-kiro-ide-1", CanSwitch: true,
	}
	agents[6].OAuth = &registry.OAuthAccount{
		Provider: "Kiro (Google)", Account: "Google · EHGA3GRVQMUK",
		Plan: "social · CLI", AuthMethod: "social", ExpiresAt: now.Add(3 * time.Hour).UTC(), Active: true,
		SourcePath: `C:\Users\demo\AppData\Local\kiro-cli\data.sqlite3`, Fingerprint: "demo-kiro-cli-1", CanSwitch: true,
	}

	claudeGwFiles := []registry.ConfigProfileFile{
		{Role: "settings", Label: i18n.T("t_demo_file_settings_json"), RelPath: ".claude/settings.json", Format: formats.FormatJSON, Exists: true, Content: rawFiles[`C:\Users\demo\.claude\settings.json`]},
	}
	claudeOffFiles := []registry.ConfigProfileFile{
		{Role: "settings", Label: i18n.T("t_demo_file_settings_json"), RelPath: ".claude/settings.json", Format: formats.FormatJSON, Exists: true, Content: "{\n  \"model\": \"claude-sonnet-4-5-20250929\"\n}\n"},
	}
	codexOffFiles := []registry.ConfigProfileFile{
		{Role: "config", Label: i18n.T("t_demo_file_config_toml"), RelPath: ".codex/config.toml", Format: formats.FormatTOML, Exists: true, Content: rawFiles[`C:\Users\demo\.codex\config.toml`]},
	}
	codexRelayFiles := []registry.ConfigProfileFile{
		{Role: "config", Label: i18n.T("t_demo_file_config_toml"), RelPath: ".codex/config.toml", Format: formats.FormatTOML, Exists: true, Content: "model = \"gpt-5.4\"\nbase_url = \"https://relay.example.com/v1\"\n"},
	}

	configProfiles := []registry.ConfigProfile{
		{
			ID: "demo-prof-claude-gw", AgentID: "claude", AgentName: "Claude Code", EnvID: winEnv.ID, EnvLabel: winEnv.Label,
			Name: i18n.T("t_profiles_demo_claude_gateway_name"), Note: i18n.T("t_profiles_demo_claude_gateway_note"),
			Kind: "gateway", Model: "claude-sonnet-4-5-20250929", BaseURL: "http://127.0.0.1:18787/proxy/claude",
			Fingerprint: registry.ComputeConfigFilesFingerprint(claudeGwFiles),
			SavedAt:     now.Add(-12 * time.Hour).UTC(), LastUsedAt: now.Add(-10 * time.Minute).UTC(), Files: claudeGwFiles,
		},
		{
			ID: "demo-prof-claude-off", AgentID: "claude", AgentName: "Claude Code", EnvID: winEnv.ID, EnvLabel: winEnv.Label,
			Name: i18n.T("t_profiles_demo_claude_official_name"), Note: i18n.T("t_profiles_demo_claude_official_note"),
			Kind: "official", Model: "claude-sonnet-4-5-20250929", BaseURL: "",
			Fingerprint: registry.ComputeConfigFilesFingerprint(claudeOffFiles),
			SavedAt:     now.Add(-48 * time.Hour).UTC(), LastUsedAt: now.Add(-6 * time.Hour).UTC(), Files: claudeOffFiles,
		},
		{
			ID: "demo-prof-codex-off", AgentID: "codex", AgentName: "Codex CLI", EnvID: winEnv.ID, EnvLabel: winEnv.Label,
			Name: i18n.T("t_profiles_demo_codex_official_name"), Note: i18n.T("t_profiles_demo_codex_official_note"),
			Kind: "official", Model: "gpt-5.4", BaseURL: "https://api.openai.com/v1",
			Fingerprint: registry.ComputeConfigFilesFingerprint(codexOffFiles),
			SavedAt:     now.Add(-36 * time.Hour).UTC(), LastUsedAt: now.Add(-20 * time.Minute).UTC(), Files: codexOffFiles,
		},
		{
			ID: "demo-prof-codex-relay", AgentID: "codex", AgentName: "Codex CLI", EnvID: winEnv.ID, EnvLabel: winEnv.Label,
			Name: i18n.T("t_profiles_demo_codex_relay_name"), Note: i18n.T("t_profiles_demo_codex_relay_note"),
			Kind: "custom", Model: "gpt-5.4", BaseURL: "https://relay.example.com/v1",
			Fingerprint: registry.ComputeConfigFilesFingerprint(codexRelayFiles),
			SavedAt:     now.Add(-72 * time.Hour).UTC(), LastUsedAt: now.Add(-12 * time.Hour).UTC(), Files: codexRelayFiles,
		},
	}

	for i := range configProfiles {
		prof := &configProfiles[i]
		for _, ag := range agents {
			if ag.Env.ID != prof.EnvID || ag.Spec.ID != prof.AgentID {
				continue
			}
			seen := make(map[string]bool, len(prof.Files))
			for _, f := range prof.Files {
				seen[f.Role] = true
			}
			for _, f := range registry.ProfileTargetFiles(ag) {
				if seen[f.Spec.Role] {
					continue
				}
				content, exists := rawFiles[f.AbsPath]
				prof.Files = append(prof.Files, registry.ConfigProfileFile{
					Role: f.Spec.Role, Label: f.Spec.Label, RelPath: f.Spec.RelPath,
					Format: f.Format, Exists: exists, Content: content,
				})
			}
			prof.Fingerprint = registry.ComputeConfigFilesFingerprint(prof.Files)
			break
		}
	}

	savedAccounts := []registry.SavedOAuthAccount{
		{
			ID: "demo-acc-claude-1", AgentID: "claude", AgentName: "Claude Code", EnvID: winEnv.ID, EnvLabel: winEnv.Label,
			Provider: "Anthropic Claude", Account: "dev.primary@gmail.com", DisplayName: "Demo Main", Plan: "Max 20x", AuthMethod: "oauth",
			Note: i18n.T("t_demo_account_note_claude_1"), ExpiresAt: now.Add(6 * time.Hour).UTC(), Fingerprint: "demo-claude-1",
			SavedAt: now.Add(-36 * time.Hour).UTC(), LastUsedAt: now.Add(-10 * time.Minute).UTC(),
		},
		{
			ID: "demo-acc-claude-2", AgentID: "claude", AgentName: "Claude Code", EnvID: winEnv.ID, EnvLabel: winEnv.Label,
			Provider: "Anthropic Claude", Account: "backup.claude@example.com", DisplayName: "Backup", Plan: "Pro", AuthMethod: "oauth",
			Note: i18n.T("t_demo_account_note_claude_2"), ExpiresAt: now.Add(11 * time.Hour).UTC(), Fingerprint: "demo-claude-2",
			SavedAt: now.Add(-72 * time.Hour).UTC(), LastUsedAt: now.Add(-20 * time.Hour).UTC(),
		},
		{
			ID: "demo-acc-codex-1", AgentID: "codex", AgentName: "Codex CLI", EnvID: winEnv.ID, EnvLabel: winEnv.Label,
			Provider: "OpenAI ChatGPT", Account: "codex.pro@example.com", DisplayName: "Codex Dev", Plan: "ChatGPT Plus", AuthMethod: "chatgpt",
			Note: i18n.T("t_demo_account_note_codex_1"), ExpiresAt: now.Add(18 * time.Hour).UTC(), Fingerprint: "demo-codex-1",
			SavedAt: now.Add(-16 * time.Hour).UTC(), LastUsedAt: now.Add(-30 * time.Minute).UTC(),
		},
	}

	m.demoFiles = rawFiles
	m.agents = agents
	m.configProfiles = configProfiles
	m.savedAccounts = savedAccounts
	for i := range m.agents {
		registry.RefreshAgentAuthInfo(&m.agents[i])
	}
	populateAgentsProtocolNoIO(m.agents)
	m.syncTickConfigAtoms()
	m.seedDemoAgentVersions()
	m.agentVersionChecked = true
	m.syncAgentActiveProfilesLocked()
	m.publishAgentsRefreshed()
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
