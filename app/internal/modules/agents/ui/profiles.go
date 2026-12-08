package ui

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// configProfileModalState 持有保存当前配置 / 新建上游配置 / 原地编辑已有方案弹窗状态。
type configProfileModalState struct {
	Open            bool
	Mode            int    // 0=保存当前磁盘配置快照, 1=新建上游/中转配置方案
	EditID          string // 空表示保存当前/新建上游；非空表示原地编辑已有方案
	TargetProfileID string // 仅 Mode==0 且 EditID=="" 时生效：非空表示覆盖更新目标方案，空表示另存为新方案
	AgentKey        string
	Name            string
	Note            string
	BaseURL         string
	APIKey          string
	ShowAPIKey      bool
	Model           string
	FastModel       string
	WireAPI         string
	AuthMode        string
	OfficialDefault bool
	AuthEdited      bool
	EditingActive   bool
	BackupCurrent   bool
	ApplyNow        bool
	ErrMsg          string
}

func profileAgentIndexKey(envID, agentID string) string {
	return strings.ToLower(strings.TrimSpace(envID)) + "\x00" + strings.ToLower(strings.TrimSpace(agentID))
}

func (m *Module) rebuildConfigProfilesIndexLocked() {
	if len(m.configProfiles) == 0 {
		m.configProfilesByAgent = nil
		m.configProfilesIndexLen = 0
		m.configProfilesIndexFirst = nil
		return
	}
	idx := make(map[string][]registry.ConfigProfile, len(m.configProfiles))
	for _, p := range m.configProfiles {
		k := profileAgentIndexKey(p.EnvID, p.AgentID)
		idx[k] = append(idx[k], p)
	}
	m.configProfilesByAgent = idx
	m.configProfilesIndexLen = len(m.configProfiles)
	m.configProfilesIndexFirst = &m.configProfiles[0]
}

func (m *Module) ensureConfigProfilesIndexLocked() {
	n := len(m.configProfiles)
	if n == 0 {
		if m.configProfilesIndexLen != 0 || m.configProfilesByAgent != nil {
			m.rebuildConfigProfilesIndexLocked()
		}
		return
	}
	if m.configProfilesByAgent == nil || m.configProfilesIndexLen != n || m.configProfilesIndexFirst != &m.configProfiles[0] {
		m.rebuildConfigProfilesIndexLocked()
	}
}

func (m *Module) configProfilesForAgent(envID, agentID string) []registry.ConfigProfile {
	if len(m.configProfiles) == 0 {
		return nil
	}
	m.ensureConfigProfilesIndexLocked()
	return m.configProfilesByAgent[profileAgentIndexKey(envID, agentID)]
}

func (m *Module) rememberLastActiveProfileLocked(agentKey, profileID string) {
	k := strings.TrimSpace(agentKey)
	pid := strings.TrimSpace(profileID)
	if k == "" || pid == "" {
		return
	}
	if m.lastActiveProfileByAgent == nil {
		m.lastActiveProfileByAgent = map[string]string{}
	}
	m.lastActiveProfileByAgent[k] = pid
}

func (m *Module) preferredUpdateTargetProfile(ag registry.DiscoveredAgent) (registry.ConfigProfile, bool) {
	profs := m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)
	if len(profs) == 0 {
		return registry.ConfigProfile{}, false
	}
	if activeID := strings.TrimSpace(ag.ActiveProfileID); activeID != "" {
		for _, p := range profs {
			if p.ID == activeID {
				return p, true
			}
		}
	}
	if lastID := strings.TrimSpace(m.lastActiveProfileByAgent[ag.Key]); lastID != "" {
		for _, p := range profs {
			if p.ID == lastID {
				return p, true
			}
		}
	}
	return registry.ConfigProfile{}, false
}

func (m *Module) syncAgentActiveProfilesLocked() {
	m.rebuildConfigProfilesIndexLocked()
	for i := range m.agents {
		ag := &m.agents[i]
		if m.isDemo() {
			ag.ConfigFingerprint = m.computeDemoAgentFingerprint(*ag)
		}
		candidates := m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)
		if matched := registry.MatchActiveConfigProfile(*ag, candidates); matched != nil {
			ag.ActiveProfileID = matched.ID
			ag.ActiveProfile = matched.Name
			m.rememberLastActiveProfileLocked(ag.Key, matched.ID)
		} else {
			ag.ActiveProfileID = ""
			ag.ActiveProfile = ""
		}
	}
}

func (m *Module) computeDemoAgentFingerprint(ag registry.DiscoveredAgent) string {
	targets := registry.ProfileTargetFiles(ag)
	if len(targets) == 0 {
		return ""
	}
	bundle := make([]registry.ConfigProfileFile, 0, len(targets))
	for _, f := range targets {
		content, exists := m.demoFiles[f.AbsPath]
		bundle = append(bundle, registry.ConfigProfileFile{
			Role: f.Spec.Role, Label: f.Spec.Label, RelPath: f.Spec.RelPath,
			Format: f.Format, Exists: exists, Content: content,
		})
	}
	return registry.ComputeConfigFilesFingerprint(bundle)
}

// --- 安装形态展示与一键快速打开 ---

func installKindBadgeText(ag registry.DiscoveredAgent) string {
	switch ag.EffectiveInstallKind() {
	case registry.InstallKindDesktop:
		return i18n.T("t_agents_kind_desktop")
	case registry.InstallKindIDE:
		return i18n.T("t_agents_kind_ide")
	case registry.InstallKindHybrid:
		return i18n.T("t_agents_kind_hybrid")
	case registry.InstallKindExtension:
		if hostName := strings.TrimSpace(ag.AppDisplayName); hostName != "" {
			return i18n.Tf("t_agents_kind_extension_host", i18n.Args{"host": hostName})
		}
		return i18n.T("t_agents_kind_extension")
	case registry.InstallKindCLI:
		return i18n.T("t_agents_kind_cli")
	default:
		return i18n.T("t_agents_kind_unknown")
	}
}

func (m *Module) renderInstallKindBadge(p uikit.Palette, ag registry.DiscoveredAgent) {
	label := installKindBadgeText(ag)
	switch ag.EffectiveInstallKind() {
	case registry.InstallKindDesktop, registry.InstallKindIDE:
		uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, label)
	case registry.InstallKindHybrid:
		uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, label)
	case registry.InstallKindExtension:
		uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, label)
	default:
		uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, label)
	}
}

func (m *Module) primaryLaunchButtonInfo(ag registry.DiscoveredAgent, compact bool) (target string, icon *ui.SVG, label string, ok bool) {
	kind := ag.EffectiveInstallKind()
	canApp := ag.CanLaunchApp()
	canCLI := ag.CanLaunchCLI()

	if canApp && (kind == registry.InstallKindDesktop || kind == registry.InstallKindIDE || kind == registry.InstallKindHybrid || kind == registry.InstallKindExtension) {
		if compact {
			return "app", uikit.IconExternalLink, i18n.T("t_agents_launch_open_short"), true
		}
		switch kind {
		case registry.InstallKindExtension:
			if hostName := strings.TrimSpace(ag.AppDisplayName); hostName != "" {
				return "app", uikit.IconExternalLink, i18n.Tf("t_agents_launch_open_host", i18n.Args{"host": hostName}), true
			}
			return "app", uikit.IconExternalLink, i18n.T("t_agents_launch_open_ide"), true
		case registry.InstallKindIDE:
			return "app", uikit.IconExternalLink, i18n.T("t_agents_launch_open_ide"), true
		default:
			return "app", uikit.IconExternalLink, i18n.T("t_agents_launch_open_app"), true
		}
	}
	if canCLI {
		if compact {
			return "cli", uikit.IconTerminal, i18n.T("t_agents_launch_open_short"), true
		}
		return "cli", uikit.IconTerminal, i18n.T("t_agents_launch_open_cli"), true
	}
	if canApp {
		if compact {
			return "app", uikit.IconExternalLink, i18n.T("t_agents_launch_open_short"), true
		}
		return "app", uikit.IconExternalLink, i18n.T("t_agents_launch_open_app"), true
	}
	return "", nil, "", false
}

func (m *Module) renderAgentQuickLaunchButtons(p uikit.Palette, keyPrefix string, ag registry.DiscoveredAgent, compact bool) {
	target, ico, label, ok := m.primaryLaunchButtonInfo(ag, compact)
	if !ok {
		return
	}
	uikit.RenderPillButton(p, keyPrefix+"-open-"+ag.Key, ico, label, true, func() {
		m.launchAgentQuick(ag, target)
	})

	if target == "app" && ag.CanLaunchCLI() {
		uikit.RenderPillButton(p, keyPrefix+"-opencli-"+ag.Key, uikit.IconTerminal, i18n.T("t_agents_kind_cli"), false, func() {
			m.launchAgentQuick(ag, "cli")
		})

	}
}

func (m *Module) launchAgentQuick(ag registry.DiscoveredAgent, target string) {
	m.trackFeature(telemetry.CategoryLaunch, "agents.quick_launch", string(host.ModuleAgents), map[string]string{"agent": ag.Spec.ID, "target": target})
	mode := strings.ToLower(strings.TrimSpace(target))
	if mode == "" || mode == "auto" {
		t, _, _, ok := m.primaryLaunchButtonInfo(ag, false)
		if !ok {
			m.toast(i18n.T("t_agents_launch_failed_app"), i18n.T("t_agents_launch_missing_app"), "warning")
			return
		}
		mode = t
	}

	if mode == "app" {
		dispName := firstNonEmpty(ag.AppDisplayName, ag.Spec.Name)
		if m.isDemo() {
			m.toast(i18n.T("t_demo_mode_title"), i18n.Tf("t_agents_launch_demo_app", i18n.Args{"name": dispName}), "success")
			return
		}
		if strings.TrimSpace(ag.AppExePath) == "" {
			m.toast(i18n.T("t_agents_launch_failed_app"), i18n.T("t_agents_launch_missing_app"), "warning")
			return
		}
		if err := registry.LaunchDesktopApp(ag.AppExePath, ag.Env.HomeDir); err != nil {
			m.toast(i18n.T("t_agents_launch_failed_app"), i18n.FormatError(err), "error")
			return
		}
		m.toast(i18n.Tf("t_agents_launch_started_app", i18n.Args{"name": dispName}), filepath.Base(ag.AppExePath), "success")
		return
	}

	cmd := resolveAgentQuickCLICommand(ag)
	if cmd == "" {
		m.toast(i18n.T("t_agents_launch_failed_cli"), i18n.T("t_agents_launch_missing_cli"), "warning")
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), i18n.Tf("t_agents_launch_demo_cli", i18n.Args{"cmd": cmd}), "success")
		return
	}
	if m.host == nil || m.host.Terminal() == nil {
		m.toast(i18n.T("t_agents_launch_failed_cli"), i18n.T("t_agents_launch_missing_cli"), "warning")
		return
	}
	if err := m.host.Terminal().Open(host.TerminalLaunchRequest{
		Title:   ag.Spec.Name,
		WorkDir: ag.Env.HomeDir,
		Command: cmd,
		Env:     ag.Env,
		AgentID: ag.Spec.ID,
	}); err != nil {
		m.toast(i18n.T("t_agents_launch_failed_cli"), i18n.FormatError(err), "error")
		return
	}
	m.toast(i18n.Tf("t_agents_launch_started_cli", i18n.Args{"name": ag.Spec.Name}), cmd+" · "+ag.Env.Label, "success")
}

func resolveAgentQuickCLICommand(ag registry.DiscoveredAgent) string {
	cliPath := strings.TrimSpace(ag.CLIPath)
	if cliPath != "" {
		if ag.Env.Kind == envscan.KindWSL {
			unixPath := ""
			if _, u, ok := envscan.ToWSLUnixPath(cliPath); ok {
				unixPath = u
			} else if strings.HasPrefix(cliPath, "/") {
				unixPath = cliPath
			}
			if unixPath != "" {
				if strings.ContainsAny(unixPath, " \t'\"$&();|<>`\\") {
					return "'" + strings.ReplaceAll(unixPath, "'", `'\''`) + "'"
				}
				return unixPath
			}
		} else {
			if strings.ContainsAny(cliPath, " \t&()[]{}^=;!'+,`~") {
				return "& '" + strings.ReplaceAll(cliPath, "'", "''") + "'"
			}
			return cliPath
		}
	}
	return strings.TrimSpace(ag.Spec.CLICommand)
}

// --- 完整配置文件方案（保存 / 切换 / 更新 / 编辑 / 删除） ---

// OpenSaveConfigProfileModal 打开「保存当前配置为方案」弹窗；若存在当前/上次生效方案，默认定位为原地更新该方案（可一键切换另存为新方案）。
func (m *Module) OpenSaveConfigProfileModal(ag registry.DiscoveredAgent) {
	if isAgentRemoteSFTP(ag) {
		m.toast(i18n.T("t_profiles_toast_save_failed"), i18n.T("t_err_profiles_remote_unsupported"), "warning")
		return
	}
	targetID := ""
	name := registry.SuggestProfileName(ag)
	note := ""
	if target, ok := m.preferredUpdateTargetProfile(ag); ok {
		targetID = target.ID
		name = target.Name
		note = target.Note
	}
	m.profileModal = configProfileModalState{
		Open:            true,
		Mode:            0,
		EditID:          "",
		TargetProfileID: targetID,
		AgentKey:        ag.Key,
		Name:            name,
		Note:            note,
		Model:           ag.Visual.Model,
		FastModel:       ag.Visual.FastModel,
		WireAPI:         ag.Visual.WireAPI,
		BackupCurrent:   len(m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)) == 0,
		ApplyNow:        true,
	}
	m.bumpModal()
}

// OpenSaveNewConfigProfileModal 打开「另存为新方案」弹窗（明确创建新方案，不覆盖已有方案）。
func (m *Module) OpenSaveNewConfigProfileModal(ag registry.DiscoveredAgent) {
	if isAgentRemoteSFTP(ag) {
		m.toast(i18n.T("t_profiles_toast_save_failed"), i18n.T("t_err_profiles_remote_unsupported"), "warning")
		return
	}
	m.profileModal = configProfileModalState{
		Open:            true,
		Mode:            0,
		EditID:          "",
		TargetProfileID: "",
		AgentKey:        ag.Key,
		Name:            registry.SuggestProfileName(ag),
		Note:            "",
		Model:           ag.Visual.Model,
		FastModel:       ag.Visual.FastModel,
		WireAPI:         ag.Visual.WireAPI,
		BackupCurrent:   len(m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)) == 0,
		ApplyNow:        true,
	}
	m.bumpModal()
}

// OpenAddUpstreamProfileModal 打开「新增上游/中转配置方案」弹窗。
func (m *Module) OpenAddUpstreamProfileModal(ag registry.DiscoveredAgent) {
	if isAgentRemoteSFTP(ag) {
		m.toast(i18n.T("t_profiles_toast_save_failed"), i18n.T("t_err_profiles_remote_unsupported"), "warning")
		return
	}
	m.profileModal = configProfileModalState{
		Open:            true,
		Mode:            1,
		EditID:          "",
		TargetProfileID: "",
		AgentKey:        ag.Key,
		Name:            "",
		Note:            "",
		Model:           ag.Visual.Model,
		FastModel:       ag.Visual.FastModel,
		WireAPI:         ag.Visual.WireAPI,
		BackupCurrent:   len(m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)) == 0,
		ApplyNow:        true,
	}
	m.bumpModal()
}

func (m *Module) openEditConfigProfileModal(ag registry.DiscoveredAgent, prof registry.ConfigProfile) {
	vis := registry.ReadConfigProfileVisual(ag, prof)
	hasClaudeCloud := strings.EqualFold(ag.Spec.ID, "claude") && registry.HasClaudeCloudTrack(vis.ExtraEnv)
	isOfficial := strings.TrimSpace(vis.BaseURL) == "" && strings.EqualFold(strings.TrimSpace(prof.Kind), "official") && !hasClaudeCloud
	isActive := ag.ActiveProfileID != "" && ag.ActiveProfileID == prof.ID
	m.profileModal = configProfileModalState{
		Open:            true,
		Mode:            0,
		EditID:          prof.ID,
		TargetProfileID: "",
		AgentKey:        ag.Key,
		Name:            prof.Name,
		Note:            prof.Note,
		BaseURL:         vis.BaseURL,
		APIKey:          vis.APIKey,
		Model:           vis.Model,
		FastModel:       vis.FastModel,
		WireAPI:         vis.WireAPI,
		AuthMode:        vis.AuthMode,
		OfficialDefault: isOfficial,
		AuthEdited:      false,
		EditingActive:   isActive,
		ApplyNow:        isActive,
	}
	m.bumpModal()
}

func snapshotAgentFileStats(files []registry.DiscoveredFile) []registry.DiscoveredFile {
	out := make([]registry.DiscoveredFile, len(files))
	for i, f := range files {
		if info, err := os.Stat(f.AbsPath); err == nil && !info.IsDir() {
			f.Exists = true
			f.Size = info.Size()
			f.ModTime = info.ModTime().UTC()
		} else {
			f.Exists = false
			f.Size = 0
		}
		out[i] = f
	}
	return out
}

type profileDiskApplyOutcome struct {
	switchRes  *registry.SwitchConfigProfileResult
	savedRec   *appcfg.ChangeRecord
	nextVisual registry.VisualConfig
	nextOAuth  *registry.OAuthAccount
	nextAuth   registry.EndpointAuthInfo
	nextFiles  []registry.DiscoveredFile
	nextFP     string
	nextFileFP map[string]string
	reloadPlan *registry.ClientReloadPlan
}

func (m *Module) applyProfileToDiskBg(dataDir, snapDir string, maxKeep int, prof registry.ConfigProfile, ag registry.DiscoveredAgent) (profileDiskApplyOutcome, error) {
	var beforeClaudeRaw string
	if strings.EqualFold(ag.Spec.ID, "claude") && ag.PrimaryConfigPath != "" {
		if raw, rerr := os.ReadFile(ag.PrimaryConfigPath); rerr == nil {
			beforeClaudeRaw = string(raw)
		}
	}
	beforeOAuth := registry.DetectOAuthAccount(ag.Env, ag.Spec.ID)
	res, err := registry.SwitchToConfigProfile(dataDir, snapDir, maxKeep, prof, ag)
	if err != nil {
		return profileDiskApplyOutcome{}, err
	}
	nextFiles := snapshotAgentFileStats(ag.Files)
	ag.Files = nextFiles
	nextVisual := registry.ReadVisualConfig(ag)
	nextOAuth := registry.DetectOAuthAccount(ag.Env, ag.Spec.ID)
	ag.Visual = nextVisual
	ag.OAuth = nextOAuth
	nextAuth := registry.DetectEndpointAuth(ag)
	registry.RefreshAgentConfigFingerprint(&ag)
	removedEnv := false
	if strings.EqualFold(ag.Spec.ID, "claude") && ag.PrimaryConfigPath != "" {
		afterClaudeRaw, _ := os.ReadFile(ag.PrimaryConfigPath)
		removedEnv = registry.DetectClaudeRemovedEnv(beforeClaudeRaw, string(afterClaudeRaw))
	}
	touchedPaths := append(append([]string(nil), res.WrittenPaths...), res.RemovedPaths...)
	changeKind := registry.InferChangeKindForProfileSwitch(ag.Spec.ID, touchedPaths, beforeOAuth, nextOAuth)
	pl := m.evalClientReload(registry.ClientReloadRequest{
		AgentID:          ag.Spec.ID,
		AgentName:        ag.Spec.Name,
		Env:              ag.Env,
		ChangeKind:       changeKind,
		ChangedAt:        time.Now(),
		WrittenPaths:     touchedPaths,
		ConfigRemovedEnv: removedEnv,
	})
	primaryTarget := ag.PrimaryConfigPath
	primarySnap := ""
	if len(res.RollbackFiles) > 0 {
		primaryTarget = res.RollbackFiles[0].TargetPath
		primarySnap = res.RollbackFiles[0].SnapshotPath
	}
	rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
		Category:     "config",
		Action:       i18n.T("t_profiles_changelog_switch_action"),
		ActionCode:   "visual_save",
		AgentID:      ag.Spec.ID,
		AgentName:    ag.Spec.Name,
		EnvID:        ag.Env.ID,
		EnvLabel:     ag.Env.Label,
		TargetPath:   primaryTarget,
		SnapshotPath: primarySnap,
		Files:        res.RollbackFiles,
		Summary:      i18n.Tf("t_profiles_changelog_switch_summary", i18n.Args{"name": prof.Name, "files": len(res.WrittenPaths) + len(res.RemovedPaths)}),
		CanRollback:  len(res.RollbackFiles) > 0,
	})
	return profileDiskApplyOutcome{
		switchRes:  &res,
		savedRec:   &rec,
		nextVisual: nextVisual,
		nextOAuth:  nextOAuth,
		nextAuth:   nextAuth,
		nextFiles:  nextFiles,
		nextFP:     ag.ConfigFingerprint,
		nextFileFP: ag.ConfigFileFingerprints,
		reloadPlan: &pl,
	}, nil
}

func (m *Module) commitAppliedProfileOutcomeLocked(ag registry.DiscoveredAgent, out profileDiskApplyOutcome) {
	if out.savedRec != nil {
		m.recordChange(*out.savedRec)
	}
	if out.switchRes == nil {
		return
	}
	if _, idx, ok := m.findAgentByKey(ag.Key); ok {
		m.agents[idx].Visual = out.nextVisual
		m.agents[idx].OAuth = out.nextOAuth
		m.agents[idx].AuthInfo = out.nextAuth
		m.agents[idx].Files = out.nextFiles
		m.agents[idx].ConfigFingerprint = out.nextFP
		m.agents[idx].ConfigFileFingerprints = out.nextFileFP
		if m.editorDrawer.Open && m.editorDrawer.AgentKey == ag.Key {
			m.editorDrawer.BaseURL = out.nextVisual.BaseURL
			m.editorDrawer.APIKey = out.nextVisual.APIKey
			m.editorDrawer.Model = out.nextVisual.Model
			m.editorDrawer.FastModel = out.nextVisual.FastModel
			m.editorDrawer.WireAPI = out.nextVisual.WireAPI
			m.editorDrawer.AuthMode = out.nextVisual.AuthMode
			m.editorDrawer.SonnetModel = out.nextVisual.SonnetModel
			m.editorDrawer.OpusModel = out.nextVisual.OpusModel
			m.editorDrawer.HaikuModel = out.nextVisual.HaikuModel
			m.editorDrawer.SubagentModel = out.nextVisual.SubagentModel
			m.editorDrawer.ReasoningModel = out.nextVisual.ReasoningModel
			m.loadEditorFileAt(m.editorDrawer.FileIndex)
		}
	}
}

func (m *Module) submitConfigProfileModal() {
	editID := strings.TrimSpace(m.profileModal.EditID)
	targetID := strings.TrimSpace(m.profileModal.TargetProfileID)
	ag, _, hasAgent := m.findAgentByKey(m.profileModal.AgentKey)
	if editID == "" && !hasAgent {
		m.profileModal.Open = false
		return
	}

	isAddUpstream := editID == "" && m.profileModal.Mode == 1
	name := strings.TrimSpace(m.profileModal.Name)
	note := strings.TrimSpace(m.profileModal.Note)

	if isAddUpstream {
		baseURL := strings.TrimSpace(m.profileModal.BaseURL)
		if !m.profileModal.OfficialDefault && baseURL == "" {
			m.profileModal.ErrMsg = i18n.T("t_profiles_err_upstream_required")
			return
		}
		if name == "" {
			if m.profileModal.OfficialDefault {
				name = i18n.T("t_profiles_modal_preset_official")
			} else if u, err := url.Parse(baseURL); err == nil && u.Host != "" {
				name = u.Host
			} else {
				name = baseURL
			}
		}
	} else if name == "" {
		m.profileModal.ErrMsg = i18n.T("t_err_profiles_name_required")
		return
	}

	if m.isDemo() {
		if editID != "" {
			applyNow := m.profileModal.ApplyNow
			baseURL := strings.TrimSpace(m.profileModal.BaseURL)
			apiKey := strings.TrimSpace(m.profileModal.APIKey)
			modelName := strings.TrimSpace(m.profileModal.Model)
			var updatedProf registry.ConfigProfile
			var found bool
			var changedFiles bool
			for i := range m.configProfiles {
				if m.configProfiles[i].ID != editID {
					continue
				}
				found = true
				old := m.configProfiles[i]
				kind := "custom"
				if m.profileModal.OfficialDefault {
					baseURL = ""
					apiKey = ""
					kind = "official"
				} else if baseURL == "" && strings.EqualFold(old.Kind, "official") {
					kind = "official"
				} else if strings.Contains(baseURL, "/proxy/") && (strings.Contains(baseURL, "127.0.0.1") || strings.Contains(baseURL, "localhost")) {
					kind = "gateway"
				}
				m.configProfiles[i].Name = name
				m.configProfiles[i].Note = note
				m.configProfiles[i].Kind = kind
				if modelName != "" || old.Model != "" {
					m.configProfiles[i].Model = modelName
				}
				m.configProfiles[i].BaseURL = baseURL
				if apiKey != "" {
					m.configProfiles[i].AuthSummary = firstNonEmpty(m.profileModal.AuthMode, uikit.MaskSecret(apiKey))
				} else if m.profileModal.AuthEdited {
					m.configProfiles[i].AuthSummary = strings.TrimSpace(m.profileModal.AuthMode)
				}
				if hasAgent && (baseURL != old.BaseURL || modelName != old.Model || m.profileModal.AuthEdited || kind != old.Kind) {
					changedFiles = true
					targets := registry.ProfileTargetFiles(ag)
					files := make([]registry.ConfigProfileFile, 0, len(targets))
					for idxF, f := range targets {
						content := m.demoFiles[f.AbsPath]
						if idxF == 0 {
							content = fmt.Sprintf("{\n  \"model\": %q,\n  \"baseUrl\": %q\n}\n", modelName, baseURL)
						}
						files = append(files, registry.ConfigProfileFile{
							Role: f.Spec.Role, Label: f.Spec.Label, RelPath: f.Spec.RelPath, Format: f.Format, Exists: true, Content: content,
						})
					}
					m.configProfiles[i].Files = files
					m.configProfiles[i].Fingerprint = registry.ComputeConfigFilesFingerprint(files)
				}
				m.configProfiles[i].UpdatedAt = time.Now().UTC()
				updatedProf = m.configProfiles[i]
				break
			}
			m.profileModal.Open = false
			if found && hasAgent && applyNow && (changedFiles || ag.ActiveProfileID != updatedProf.ID) {
				if _, idx, ok := m.findAgentByKey(ag.Key); ok && updatedProf.Kind == "custom" && apiKey != "" {
					m.agents[idx].Visual.APIKey = apiKey
					m.agents[idx].Visual.AuthMode = m.profileModal.AuthMode
				}
				m.switchConfigProfileAsync(ag, updatedProf)
				return
			}
			m.syncAgentActiveProfilesLocked()
			if hasAgent {
				m.syncEditorActiveProfileLinkLocked(ag.Key)
			}
			m.publishAgentsRefreshed()
			m.toast(i18n.T("t_profiles_toast_updated"), name, "success")
			return
		}

		if isAddUpstream {
			now := time.Now().UTC()
			if m.profileModal.BackupCurrent && len(m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)) == 0 {
				targets := registry.ProfileTargetFiles(ag)
				bFiles := make([]registry.ConfigProfileFile, 0, len(targets))
				for _, f := range targets {
					content, exists := m.demoFiles[f.AbsPath]
					bFiles = append(bFiles, registry.ConfigProfileFile{
						Role: f.Spec.Role, Label: f.Spec.Label, RelPath: f.Spec.RelPath, Format: f.Format, Exists: exists, Content: content,
					})
				}
				bKind := "custom"
				if ag.Visual.GatewayActive {
					bKind = "gateway"
				} else if strings.TrimSpace(ag.Visual.BaseURL) == "" {
					bKind = "official"
				}
				m.configProfiles = append(m.configProfiles, registry.ConfigProfile{
					ID: fmt.Sprintf("demo-prof-bak-%d", now.UnixNano()), AgentID: ag.Spec.ID, AgentName: ag.Spec.Name,
					EnvID: ag.Env.ID, EnvLabel: ag.Env.Label, Name: firstNonEmpty(registry.SuggestProfileName(ag), i18n.T("t_profiles_backup_auto_name")),
					Kind: bKind, Model: ag.Visual.Model, BaseURL: ag.Visual.BaseURL,
					Fingerprint: registry.ComputeConfigFilesFingerprint(bFiles), SavedAt: now, UpdatedAt: now, LastUsedAt: now, Files: bFiles,
				})
			}

			baseURL := strings.TrimSpace(m.profileModal.BaseURL)
			apiKey := strings.TrimSpace(m.profileModal.APIKey)
			modelName := firstNonEmpty(strings.TrimSpace(m.profileModal.Model), ag.Visual.Model)
			kind := "custom"
			if m.profileModal.OfficialDefault {
				baseURL = ""
				apiKey = ""
				kind = "official"
			} else if strings.Contains(baseURL, "/proxy/") && (strings.Contains(baseURL, "127.0.0.1") || strings.Contains(baseURL, "localhost")) {
				kind = "gateway"
			}
			targets := registry.ProfileTargetFiles(ag)
			files := make([]registry.ConfigProfileFile, 0, len(targets))
			for i, f := range targets {
				content := m.demoFiles[f.AbsPath]
				if i == 0 {
					content = fmt.Sprintf("{\n  \"model\": %q,\n  \"baseUrl\": %q\n}\n", modelName, baseURL)
				}
				files = append(files, registry.ConfigProfileFile{
					Role: f.Spec.Role, Label: f.Spec.Label, RelPath: f.Spec.RelPath, Format: f.Format, Exists: true, Content: content,
				})
			}
			prof := registry.ConfigProfile{
				ID:          fmt.Sprintf("demo-prof-%d", now.UnixNano()+1),
				AgentID:     ag.Spec.ID,
				AgentName:   ag.Spec.Name,
				EnvID:       ag.Env.ID,
				EnvLabel:    ag.Env.Label,
				Name:        name,
				Note:        note,
				Kind:        kind,
				Model:       modelName,
				BaseURL:     baseURL,
				AuthSummary: firstNonEmpty(m.profileModal.AuthMode, uikit.MaskSecret(apiKey)),
				Fingerprint: registry.ComputeConfigFilesFingerprint(files),
				SavedAt:     now,
				UpdatedAt:   now,
				LastUsedAt:  now,
				Files:       files,
			}
			m.configProfiles = append([]registry.ConfigProfile{prof}, m.configProfiles...)
			applyNow := m.profileModal.ApplyNow
			m.profileModal.Open = false
			if applyNow {
				if _, idx, ok := m.findAgentByKey(ag.Key); ok && kind == "custom" && apiKey != "" {
					m.agents[idx].Visual.APIKey = apiKey
					m.agents[idx].Visual.AuthMode = m.profileModal.AuthMode
				}
				m.switchConfigProfileAsync(ag, prof)
			} else {
				m.syncAgentActiveProfilesLocked()
				m.syncEditorActiveProfileLinkLocked(ag.Key)
				m.publishAgentsRefreshed()
				m.toast(i18n.T("t_profiles_toast_saved"), ag.Spec.Name+" · "+name, "success")
			}
			return
		}

		targets := registry.ProfileTargetFiles(ag)
		files := make([]registry.ConfigProfileFile, 0, len(targets))
		for _, f := range targets {
			content, exists := m.demoFiles[f.AbsPath]
			files = append(files, registry.ConfigProfileFile{
				Role: f.Spec.Role, Label: f.Spec.Label, RelPath: f.Spec.RelPath, Format: f.Format, Exists: exists, Content: content,
			})
		}
		now := time.Now().UTC()
		kind := "custom"
		if ag.Visual.GatewayActive {
			kind = "gateway"
		} else if strings.TrimSpace(ag.Visual.BaseURL) == "" {
			kind = "official"
		}
		if targetID != "" {
			updated := false
			for i := range m.configProfiles {
				if m.configProfiles[i].ID == targetID {
					m.configProfiles[i].Name = name
					m.configProfiles[i].Note = note
					m.configProfiles[i].Kind = kind
					m.configProfiles[i].Model = ag.Visual.Model
					m.configProfiles[i].BaseURL = ag.Visual.BaseURL
					m.configProfiles[i].Fingerprint = registry.ComputeConfigFilesFingerprint(files)
					m.configProfiles[i].Files = files
					m.configProfiles[i].UpdatedAt = now
					m.configProfiles[i].LastUsedAt = now
					updated = true
					break
				}
			}
			if updated {
				m.syncAgentActiveProfilesLocked()
				m.syncEditorActiveProfileLinkLocked(ag.Key)
				m.profileModal.Open = false
				m.publishAgentsRefreshed()
				m.toast(i18n.T("t_profiles_toast_updated"), name, "success")
				return
			}
		}
		prof := registry.ConfigProfile{
			ID:          fmt.Sprintf("demo-prof-%d", now.UnixNano()),
			AgentID:     ag.Spec.ID,
			AgentName:   ag.Spec.Name,
			EnvID:       ag.Env.ID,
			EnvLabel:    ag.Env.Label,
			Name:        name,
			Note:        note,
			Kind:        kind,
			Model:       ag.Visual.Model,
			BaseURL:     ag.Visual.BaseURL,
			Fingerprint: registry.ComputeConfigFilesFingerprint(files),
			SavedAt:     now,
			UpdatedAt:   now,
			LastUsedAt:  now,
			Files:       files,
		}
		m.configProfiles = append([]registry.ConfigProfile{prof}, m.configProfiles...)
		m.syncAgentActiveProfilesLocked()
		m.syncEditorActiveProfileLinkLocked(ag.Key)
		m.profileModal.Open = false
		m.publishAgentsRefreshed()
		m.toast(i18n.T("t_profiles_toast_saved"), ag.Spec.Name+" · "+name, "success")
		return
	}

	dataDir := m.dataDir()
	snapDir := m.snapDir()
	maxKeep := m.cfg().EffectiveMaxSnapshots()
	modalSnap := m.profileModal
	m.profileModal.Open = false

	runBg := func(fn func()) {
		if m.disableDesktop() {
			fn()
		} else {
			go fn()
		}
	}

	if editID != "" {
		input := registry.UpstreamProfileInput{
			Name:            name,
			Note:            note,
			BaseURL:         strings.TrimSpace(modalSnap.BaseURL),
			APIKey:          strings.TrimSpace(modalSnap.APIKey),
			Model:           strings.TrimSpace(modalSnap.Model),
			FastModel:       strings.TrimSpace(modalSnap.FastModel),
			WireAPI:         strings.TrimSpace(modalSnap.WireAPI),
			AuthMode:        strings.TrimSpace(modalSnap.AuthMode),
			OfficialDefault: modalSnap.OfficialDefault,
			AuthEdited:      modalSnap.AuthEdited,
		}
		runBg(func() {
			var updated registry.ConfigProfile
			var err error
			if hasAgent {
				updated, err = registry.UpdateUpstreamConfigProfile(dataDir, editID, ag, input)
			} else {
				updated, err = registry.RenameConfigProfile(dataDir, editID, name, note)
			}
			var applied profileDiskApplyOutcome
			if err == nil && hasAgent && modalSnap.ApplyNow && (updated.Fingerprint == "" || updated.Fingerprint != ag.ConfigFingerprint) {
				applied, err = m.applyProfileToDiskBg(dataDir, snapDir, maxKeep, updated, ag)
			}
			list, _ := registry.ListConfigProfiles(dataDir)
			m.updateUI(func() {
				if list != nil {
					m.configProfiles = list
				}
				if err != nil {
					m.toast(i18n.T("t_profiles_toast_update_failed"), i18n.FormatError(err), "error")
					m.syncAgentActiveProfilesLocked()
					return
				}
				if applied.switchRes != nil {
					m.commitAppliedProfileOutcomeLocked(ag, applied)
				}
				m.syncAgentActiveProfilesLocked()
				if hasAgent {
					m.syncEditorActiveProfileLinkLocked(ag.Key)
				}
				m.publishAgentsRefreshed()
				m.bumpList()
				m.bumpEditor()
				if applied.switchRes != nil {
					m.toast(
						i18n.T("t_profiles_toast_updated"),
						i18n.Tf("t_profiles_toast_switched_desc", i18n.Args{"agent": ag.Spec.Name, "name": updated.Name, "hint": reloadKindShort(ag.Spec.ReloadKind)}),
						"success",
					)
					if applied.reloadPlan != nil {
						m.PromptClientReload(*applied.reloadPlan)
					}
					return
				}
				m.toast(i18n.T("t_profiles_toast_updated"), updated.Name, "success")
			})
		})
		return
	}

	if isAddUpstream {
		input := registry.UpstreamProfileInput{
			Name:            name,
			Note:            note,
			BaseURL:         strings.TrimSpace(modalSnap.BaseURL),
			APIKey:          strings.TrimSpace(modalSnap.APIKey),
			Model:           strings.TrimSpace(modalSnap.Model),
			FastModel:       strings.TrimSpace(modalSnap.FastModel),
			WireAPI:         strings.TrimSpace(modalSnap.WireAPI),
			AuthMode:        strings.TrimSpace(modalSnap.AuthMode),
			OfficialDefault: modalSnap.OfficialDefault,
			AuthEdited:      true,
		}
		runBg(func() {
			if modalSnap.BackupCurrent {
				existingList, _ := registry.ListConfigProfiles(dataDir)
				if registry.MatchActiveConfigProfile(ag, existingList) == nil {
					bakName := firstNonEmpty(registry.SuggestProfileName(ag), i18n.T("t_profiles_backup_auto_name"))
					_, _ = registry.CaptureCurrentConfigProfile(dataDir, ag, bakName, "")
				}
			}
			created, err := registry.CreateUpstreamConfigProfile(dataDir, ag, input)
			var applied profileDiskApplyOutcome
			if err == nil && modalSnap.ApplyNow {
				applied, err = m.applyProfileToDiskBg(dataDir, snapDir, maxKeep, created, ag)
			}
			list, _ := registry.ListConfigProfiles(dataDir)

			m.updateUI(func() {
				if list != nil {
					m.configProfiles = list
				}
				if err != nil {
					m.toast(i18n.T("t_profiles_toast_save_failed"), i18n.FormatError(err), "error")
					m.syncAgentActiveProfilesLocked()
					return
				}
				if applied.switchRes != nil {
					m.commitAppliedProfileOutcomeLocked(ag, applied)
					m.syncAgentActiveProfilesLocked()
					m.syncEditorActiveProfileLinkLocked(ag.Key)
					m.publishAgentsRefreshed()
					m.bumpList()
					m.bumpEditor()
					m.toast(
						i18n.T("t_profiles_toast_switched"),
						i18n.Tf("t_profiles_toast_switched_desc", i18n.Args{"agent": ag.Spec.Name, "name": created.Name, "hint": reloadKindShort(ag.Spec.ReloadKind)}),
						"success",
					)
					if applied.reloadPlan != nil {
						m.PromptClientReload(*applied.reloadPlan)
					}
					return
				}
				m.syncAgentActiveProfilesLocked()
				m.syncEditorActiveProfileLinkLocked(ag.Key)
				m.publishAgentsRefreshed()
				m.bumpList()
				m.bumpEditor()
				m.toast(i18n.T("t_profiles_toast_saved"), ag.Spec.Name+" · "+created.Name, "success")
			})
		})
		return
	}

	if targetID != "" {
		runBg(func() {
			updated, err := registry.UpdateConfigProfileFromCurrent(dataDir, targetID, ag, name, note)
			var list []registry.ConfigProfile
			if err == nil {
				list, _ = registry.ListConfigProfiles(dataDir)
			}
			m.updateUI(func() {
				if err != nil {
					m.toast(i18n.T("t_profiles_toast_update_failed"), i18n.FormatError(err), "error")
					return
				}
				if list != nil {
					m.configProfiles = list
				}
				if _, idx, ok := m.findAgentByKey(ag.Key); ok {
					m.agents[idx].ConfigFingerprint = updated.Fingerprint
				}
				m.syncAgentActiveProfilesLocked()
				m.syncEditorActiveProfileLinkLocked(ag.Key)
				m.publishAgentsRefreshed()
				m.bumpList()
				m.bumpEditor()
				m.toast(i18n.T("t_profiles_toast_updated"), updated.Name, "success")
			})
		})
		return
	}

	runBg(func() {
		saved, err := registry.CaptureCurrentConfigProfile(dataDir, ag, name, note)
		var list []registry.ConfigProfile
		if err == nil {
			list, _ = registry.ListConfigProfiles(dataDir)
		}
		m.updateUI(func() {
			if err != nil {
				m.toast(i18n.T("t_profiles_toast_save_failed"), i18n.FormatError(err), "error")
				return
			}
			if list != nil {
				m.configProfiles = list
			}
			if _, idx, ok := m.findAgentByKey(ag.Key); ok {
				m.agents[idx].ConfigFingerprint = saved.Fingerprint
			}
			m.syncAgentActiveProfilesLocked()
			m.syncEditorActiveProfileLinkLocked(ag.Key)
			m.publishAgentsRefreshed()
			m.bumpList()
			m.bumpEditor()
			m.toast(i18n.T("t_profiles_toast_saved"), ag.Spec.Name+" · "+saved.Name, "success")
		})
	})
}

func (m *Module) updateConfigProfileFromCurrentAsync(ag registry.DiscoveredAgent, prof registry.ConfigProfile) {
	if m.isDemo() {
		targets := registry.ProfileTargetFiles(ag)
		files := make([]registry.ConfigProfileFile, 0, len(targets))
		for _, f := range targets {
			content, exists := m.demoFiles[f.AbsPath]
			files = append(files, registry.ConfigProfileFile{
				Role: f.Spec.Role, Label: f.Spec.Label, RelPath: f.Spec.RelPath, Format: f.Format, Exists: exists, Content: content,
			})
		}
		for i := range m.configProfiles {
			if m.configProfiles[i].ID == prof.ID {
				m.configProfiles[i].Files = files
				m.configProfiles[i].Model = ag.Visual.Model
				m.configProfiles[i].BaseURL = ag.Visual.BaseURL
				m.configProfiles[i].Fingerprint = registry.ComputeConfigFilesFingerprint(files)
				m.configProfiles[i].UpdatedAt = time.Now().UTC()
				break
			}
		}
		m.syncAgentActiveProfilesLocked()
		m.syncEditorActiveProfileLinkLocked(ag.Key)
		m.publishAgentsRefreshed()
		m.toast(i18n.T("t_profiles_toast_updated"), prof.Name, "success")
		return
	}

	dataDir := m.dataDir()
	go func() {
		updated, err := registry.UpdateConfigProfileFromCurrent(dataDir, prof.ID, ag, prof.Name, prof.Note)
		var list []registry.ConfigProfile
		if err == nil {
			list, _ = registry.ListConfigProfiles(dataDir)
		}
		m.updateUI(func() {
			if err != nil {
				m.toast(i18n.T("t_profiles_toast_update_failed"), i18n.FormatError(err), "error")
				return
			}
			if list != nil {
				m.configProfiles = list
			}
			if _, idx, ok := m.findAgentByKey(ag.Key); ok {
				m.agents[idx].ConfigFingerprint = updated.Fingerprint
			}
			m.syncAgentActiveProfilesLocked()
			m.syncEditorActiveProfileLinkLocked(ag.Key)
			m.publishAgentsRefreshed()
			m.bumpList()
			m.bumpEditor()
			m.toast(i18n.T("t_profiles_toast_updated"), updated.Name, "success")
		})
	}()
}

func (m *Module) deleteConfigProfileAsync(prof registry.ConfigProfile) {
	if m.isDemo() {
		out := make([]registry.ConfigProfile, 0, len(m.configProfiles))
		for _, p := range m.configProfiles {
			if p.ID != prof.ID {
				out = append(out, p)
			}
		}
		m.configProfiles = out
		m.syncAgentActiveProfilesLocked()
		if m.editorDrawer.Open && m.editorDrawer.ActiveProfileID == prof.ID {
			m.syncEditorActiveProfileLinkLocked(m.editorDrawer.AgentKey)
		}
		m.publishAgentsRefreshed()
		m.toast(i18n.T("t_profiles_toast_deleted"), prof.Name, "info")
		return
	}

	dataDir := m.dataDir()
	go func() {
		err := registry.DeleteConfigProfile(dataDir, prof.ID)
		var list []registry.ConfigProfile
		if err == nil {
			list, _ = registry.ListConfigProfiles(dataDir)
		}
		m.updateUI(func() {
			if err != nil {
				m.toast(i18n.T("t_profiles_toast_delete_failed"), i18n.FormatError(err), "error")
				return
			}
			m.configProfiles = list
			m.syncAgentActiveProfilesLocked()
			if m.editorDrawer.Open && m.editorDrawer.ActiveProfileID == prof.ID {
				m.syncEditorActiveProfileLinkLocked(m.editorDrawer.AgentKey)
				m.bumpEditor()
			}
			m.publishAgentsRefreshed()
			m.bumpList()
			m.toast(i18n.T("t_profiles_toast_deleted"), prof.Name, "info")
		})
	}()
}

func (m *Module) moveConfigProfileAsync(ag registry.DiscoveredAgent, profID string, delta int, pinTop bool) {
	profs := m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)
	if len(profs) <= 1 {
		return
	}
	idx := -1
	for i, p := range profs {
		if p.ID == profID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	targetIdx := idx + delta
	if pinTop {
		targetIdx = 0
	}
	if targetIdx < 0 {
		targetIdx = 0
	}
	if targetIdx >= len(profs) {
		targetIdx = len(profs) - 1
	}
	if targetIdx == idx {
		return
	}

	reordered := make([]registry.ConfigProfile, 0, len(profs))
	reordered = append(reordered, profs[:idx]...)
	reordered = append(reordered, profs[idx+1:]...)
	item := profs[idx]
	nextSlice := make([]registry.ConfigProfile, 0, len(profs))
	nextSlice = append(nextSlice, reordered[:targetIdx]...)
	nextSlice = append(nextSlice, item)
	nextSlice = append(nextSlice, reordered[targetIdx:]...)

	orderedIDs := make([]string, len(nextSlice))
	for i := range nextSlice {
		nextSlice[i].SortOrder = (i + 1) * 10
		orderedIDs[i] = nextSlice[i].ID
	}

	if m.isDemo() {
		pos := 0
		for i := range m.configProfiles {
			if strings.EqualFold(m.configProfiles[i].EnvID, ag.Env.ID) && strings.EqualFold(m.configProfiles[i].AgentID, ag.Spec.ID) {
				if pos < len(nextSlice) {
					m.configProfiles[i] = nextSlice[pos]
					pos++
				}
			}
		}
		m.syncAgentActiveProfilesLocked()
		m.toast(i18n.T("t_profiles_toast_reordered"), ag.Spec.Name, "success")
		return
	}

	dataDir := m.dataDir()
	go func() {
		list, err := registry.ReorderConfigProfiles(dataDir, ag.Env.ID, ag.Spec.ID, orderedIDs)
		m.updateUI(func() {
			if err != nil {
				m.toast(i18n.T("t_profiles_toast_update_failed"), i18n.FormatError(err), "error")
				return
			}
			m.configProfiles = list
			m.syncAgentActiveProfilesLocked()
			m.toast(i18n.T("t_profiles_toast_reordered"), ag.Spec.Name, "success")
		})
	}()
}

func (m *Module) switchConfigProfileAsync(ag registry.DiscoveredAgent, prof registry.ConfigProfile) {
	m.trackFeature(telemetry.CategorySwitch, "agents.profile.switch", string(host.ModuleAgents), map[string]string{"agent": ag.Spec.ID})
	if m.isDemo() {
		targets := registry.ProfileTargetFiles(ag)
		for _, pf := range prof.Files {
			for _, t := range targets {
				if strings.EqualFold(t.Spec.Role, pf.Role) || (pf.RelPath != "" && strings.EqualFold(filepath.ToSlash(t.Spec.RelPath), filepath.ToSlash(pf.RelPath))) {
					if pf.Exists {
						m.demoFiles[t.AbsPath] = pf.Content
					} else {
						delete(m.demoFiles, t.AbsPath)
					}
					break
				}
			}
		}
		if _, idx, ok := m.findAgentByKey(ag.Key); ok {
			m.agents[idx].Visual.Model = prof.Model
			m.agents[idx].Visual.BaseURL = prof.BaseURL
			m.agents[idx].Visual.GatewayActive = prof.Kind == "gateway"
			switch strings.ToLower(strings.TrimSpace(prof.Kind)) {
			case "gateway":
				m.agents[idx].Visual.APIKey = m.gatewayClientKey()
				m.agents[idx].Visual.AuthMode = ""
			case "official":
				m.agents[idx].Visual.APIKey = ""
				m.agents[idx].Visual.AuthMode = ""
			default:
				curKey := strings.TrimSpace(m.agents[idx].Visual.APIKey)
				if curKey == "" || curKey == m.gatewayClientKey() || curKey == "agentdeck-gateway" {
					m.agents[idx].Visual.APIKey = firstNonEmpty(strings.TrimSpace(prof.AuthSummary), "sk-demo-upstream")
				}
			}
			m.agents[idx].AuthInfo = registry.DetectEndpointAuth(m.agents[idx])
			if m.editorDrawer.Open && m.editorDrawer.AgentKey == ag.Key {
				m.editorDrawer.Model = m.agents[idx].Visual.Model
				m.editorDrawer.BaseURL = m.agents[idx].Visual.BaseURL
				m.editorDrawer.APIKey = m.agents[idx].Visual.APIKey
				m.loadEditorFileAt(m.editorDrawer.FileIndex)
			}
		}
		m.syncAgentActiveProfilesLocked()
		m.syncEditorActiveProfileLinkLocked(ag.Key)
		m.recordChange(appcfg.ChangeRecord{
			Category:    "config",
			Action:      i18n.T("t_profiles_changelog_switch_action"),
			ActionCode:  "visual_save",
			AgentID:     ag.Spec.ID,
			AgentName:   ag.Spec.Name,
			EnvID:       ag.Env.ID,
			EnvLabel:    ag.Env.Label,
			TargetPath:  ag.PrimaryConfigPath,
			Summary:     i18n.Tf("t_profiles_changelog_switch_summary", i18n.Args{"name": prof.Name, "files": len(prof.Files)}),
			CanRollback: true,
		})
		m.publishAgentsRefreshed()
		m.toast(
			i18n.T("t_profiles_toast_switched"),
			i18n.Tf("t_profiles_toast_switched_desc", i18n.Args{"agent": ag.Spec.Name, "name": prof.Name, "hint": reloadKindShort(ag.Spec.ReloadKind)}),
			"success",
		)
		return
	}

	dataDir := m.dataDir()
	snapDir := m.snapDir()
	maxKeep := m.cfg().EffectiveMaxSnapshots()

	go func() {
		var beforeClaudeRaw string
		if strings.EqualFold(ag.Spec.ID, "claude") && ag.PrimaryConfigPath != "" {
			if raw, rerr := os.ReadFile(ag.PrimaryConfigPath); rerr == nil {
				beforeClaudeRaw = string(raw)
			}
		}
		beforeOAuth := registry.DetectOAuthAccount(ag.Env, ag.Spec.ID)
		res, err := registry.SwitchToConfigProfile(dataDir, snapDir, maxKeep, prof, ag)
		var savedRec *appcfg.ChangeRecord
		var nextList []registry.ConfigProfile
		var nextVisual registry.VisualConfig
		var nextOAuth *registry.OAuthAccount
		var nextAuth registry.EndpointAuthInfo
		var nextFiles []registry.DiscoveredFile
		var nextFP string
		var reloadPlan *registry.ClientReloadPlan

		if err == nil {
			nextList, _ = registry.ListConfigProfiles(dataDir)
			nextFiles = snapshotAgentFileStats(ag.Files)
			ag.Files = nextFiles
			nextVisual = registry.ReadVisualConfig(ag)
			nextOAuth = registry.DetectOAuthAccount(ag.Env, ag.Spec.ID)
			ag.Visual = nextVisual
			ag.OAuth = nextOAuth
			nextAuth = registry.DetectEndpointAuth(ag)
			registry.RefreshAgentConfigFingerprint(&ag)
			nextFP = ag.ConfigFingerprint
			removedEnv := false
			if strings.EqualFold(ag.Spec.ID, "claude") && ag.PrimaryConfigPath != "" {
				afterClaudeRaw, _ := os.ReadFile(ag.PrimaryConfigPath)
				removedEnv = registry.DetectClaudeRemovedEnv(beforeClaudeRaw, string(afterClaudeRaw))
			}
			touchedPaths := append(append([]string(nil), res.WrittenPaths...), res.RemovedPaths...)
			changeKind := registry.InferChangeKindForProfileSwitch(ag.Spec.ID, touchedPaths, beforeOAuth, nextOAuth)
			pl := m.evalClientReload(registry.ClientReloadRequest{
				AgentID:          ag.Spec.ID,
				AgentName:        ag.Spec.Name,
				Env:              ag.Env,
				ChangeKind:       changeKind,
				ChangedAt:        time.Now(),
				WrittenPaths:     touchedPaths,
				ConfigRemovedEnv: removedEnv,
			})
			reloadPlan = &pl

			primaryTarget := ag.PrimaryConfigPath
			primarySnap := ""
			if len(res.RollbackFiles) > 0 {
				primaryTarget = res.RollbackFiles[0].TargetPath
				primarySnap = res.RollbackFiles[0].SnapshotPath
			}
			rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:     "config",
				Action:       i18n.T("t_profiles_changelog_switch_action"),
				ActionCode:   "visual_save",
				AgentID:      ag.Spec.ID,
				AgentName:    ag.Spec.Name,
				EnvID:        ag.Env.ID,
				EnvLabel:     ag.Env.Label,
				TargetPath:   primaryTarget,
				SnapshotPath: primarySnap,
				Files:        res.RollbackFiles,
				Summary:      i18n.Tf("t_profiles_changelog_switch_summary", i18n.Args{"name": prof.Name, "files": len(res.WrittenPaths) + len(res.RemovedPaths)}),
				CanRollback:  len(res.RollbackFiles) > 0,
			})
			savedRec = &rec
		}

		m.updateUI(func() {
			if err != nil {
				m.handlePossibleFileLockError(err, ag.PrimaryConfigPath, i18n.T("t_profiles_op_switch"), func() error {
					rres, rerr := registry.SwitchToConfigProfile(dataDir, snapDir, maxKeep, prof, ag)
					if rerr != nil {
						return rerr
					}
					rNextOAuth := registry.DetectOAuthAccount(ag.Env, ag.Spec.ID)
					rRemovedEnv := false
					if strings.EqualFold(ag.Spec.ID, "claude") && ag.PrimaryConfigPath != "" {
						afterRaw, _ := os.ReadFile(ag.PrimaryConfigPath)
						rRemovedEnv = registry.DetectClaudeRemovedEnv(beforeClaudeRaw, string(afterRaw))
					}
					touched := append(append([]string(nil), rres.WrittenPaths...), rres.RemovedPaths...)
					pl := m.evalClientReload(registry.ClientReloadRequest{
						AgentID:          ag.Spec.ID,
						AgentName:        ag.Spec.Name,
						Env:              ag.Env,
						ChangeKind:       registry.InferChangeKindForProfileSwitch(ag.Spec.ID, touched, beforeOAuth, rNextOAuth),
						ChangedAt:        time.Now(),
						WrittenPaths:     touched,
						ConfigRemovedEnv: rRemovedEnv,
					})
					m.updateUI(func() {
						m.RefreshAgentsAsync()
						m.PromptClientReload(pl)
					})
					return nil
				})
				return
			}
			if nextList != nil {
				m.configProfiles = nextList
			}
			if savedRec != nil {
				m.recordChange(*savedRec)
			}
			if _, idx, ok := m.findAgentByKey(ag.Key); ok {
				m.agents[idx].Visual = nextVisual
				m.agents[idx].OAuth = nextOAuth
				m.agents[idx].AuthInfo = nextAuth
				m.agents[idx].Files = nextFiles
				m.agents[idx].ConfigFingerprint = nextFP
				m.agents[idx].ConfigFileFingerprints = ag.ConfigFileFingerprints
				if m.editorDrawer.Open && m.editorDrawer.AgentKey == ag.Key {
					m.editorDrawer.BaseURL = nextVisual.BaseURL
					m.editorDrawer.APIKey = nextVisual.APIKey
					m.editorDrawer.Model = nextVisual.Model
					m.editorDrawer.FastModel = nextVisual.FastModel
					m.editorDrawer.WireAPI = nextVisual.WireAPI
					m.editorDrawer.AuthMode = nextVisual.AuthMode
					m.editorDrawer.SonnetModel = nextVisual.SonnetModel
					m.editorDrawer.OpusModel = nextVisual.OpusModel
					m.editorDrawer.HaikuModel = nextVisual.HaikuModel
					m.editorDrawer.SubagentModel = nextVisual.SubagentModel
					m.editorDrawer.ReasoningModel = nextVisual.ReasoningModel
					rel := registry.EvaluateReload(m.agents[idx])
					if reloadPlan != nil {
						rel.Plan = reloadPlan
					}
					m.editorDrawer.LastReload = &rel
					m.loadEditorFileAt(m.editorDrawer.FileIndex)
				}
			}
			m.syncAgentActiveProfilesLocked()
			m.syncEditorActiveProfileLinkLocked(ag.Key)
			m.publishAgentsRefreshed()
			m.bumpList()
			m.bumpEditor()
			m.toast(
				i18n.T("t_profiles_toast_switched"),
				i18n.Tf("t_profiles_toast_switched_desc", i18n.Args{"agent": ag.Spec.Name, "name": prof.Name, "hint": reloadKindShort(ag.Spec.ReloadKind)}),
				"success",
			)
			if reloadPlan != nil {
				m.PromptClientReload(*reloadPlan)
			}
		})
	}()
}

// --- 快捷配置切换条与弹窗 UI ---

func profileQuickChipText(prof registry.ConfigProfile, maxName int, includeHost bool) string {
	lbl := uikit.TruncateText(prof.Name, maxName)
	if !includeHost || strings.TrimSpace(prof.BaseURL) == "" {
		return lbl
	}
	u, err := url.Parse(strings.TrimSpace(prof.BaseURL))
	if err != nil || u.Host == "" {
		return lbl
	}
	h := u.Host
	if strings.Contains(strings.ToLower(prof.Name), strings.ToLower(h)) {
		return lbl
	}
	return lbl + " · " + uikit.TruncateText(h, 20)
}

func (m *Module) renderQuickProfileChip(p uikit.Palette, key string, ag registry.DiscoveredAgent, prof registry.ConfigProfile, active bool, idx, total int, showHost bool, onClick func()) {
	text := profileQuickChipText(prof, 16, showHost)
	attrs := []s.Attr{
		s.Height(24), s.Padding(0, 9), s.Radius(99), s.Align(s.Center), s.Gap(5),
		s.Cursor(s.CursorPointer), s.NoShrink(true), s.BorderWidth(1),
	}
	if active {
		attrs = append(attrs, s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder))
	} else {
		attrs = append(attrs,
			s.Background(p.Card), s.BorderColor(p.Border),
			s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
		)
	}
	btn := ui.ButtonBase().Key(key).Style(attrs...).Label(text)
	dotCol := p.TextMuted
	switch strings.ToLower(strings.TrimSpace(prof.Kind)) {
	case "official":
		dotCol = p.Accent
	case "gateway":
		dotCol = p.Cyan
	default:
		if active {
			dotCol = p.Success
		}
	}
	if active {
		dotCol = p.Success
	}
	fg := p.TextSecondary
	weight := 500
	if active {
		fg = p.Accent
		weight = 600
	}
	btn.Children(func() {
		ui.Box().Style(uikit.SizeAttr(6, 6), s.Radius(99), s.Background(dotCol), s.NoShrink(true))
		ui.Text(text).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(weight))), s.TextColor(fg), s.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
	profCopy := prof
	btn.ContextMenu(func(menu *ui.Menu) {
		m.appendSingleProfileManageMenu(menu, ag, profCopy, active, idx, total)
	})
}

func profileMenuIcon(kind string) ui.MenuIcon {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "official":
		return uikit.MenuIconForSVG(uikit.IconKey)
	case "gateway":
		return uikit.MenuIconForSVG(uikit.IconGateway)
	default:
		return uikit.MenuIconForSVG(uikit.IconLayers)
	}
}

func profileMenuItemLabel(prof registry.ConfigProfile) string {
	lbl := strings.TrimSpace(prof.Name)
	if lbl == "" {
		lbl = prof.ID
	}
	if m := strings.TrimSpace(prof.Model); m != "" && !strings.Contains(strings.ToLower(lbl), strings.ToLower(m)) {
		return lbl + " · " + uikit.TruncateText(m, 26)
	}
	if raw := strings.TrimSpace(prof.BaseURL); raw != "" {
		if u, err := url.Parse(raw); err == nil && u.Host != "" && !strings.Contains(strings.ToLower(lbl), strings.ToLower(u.Host)) {
			return lbl + " · " + uikit.TruncateText(u.Host, 24)
		}
	}
	return lbl
}

func (m *Module) appendSingleProfileManageMenu(menu *ui.Menu, ag registry.DiscoveredAgent, prof registry.ConfigProfile, active bool, idx, total int) {
	profCopy := prof
	if !active {
		menu.Item(i18n.T("t_profiles_action_switch")).Icon(uikit.MenuIconForSVG(uikit.IconSwitch)).OnClick(uikit.Action(func() {
			m.switchConfigProfileAsync(ag, profCopy)
		}))
		menu.Item(i18n.T("t_profiles_action_overwrite")).Icon(uikit.MenuIconForSVG(uikit.IconRefresh)).OnClick(uikit.Action(func() {
			m.confirm(host.ConfirmSpec{
				Title:        i18n.T("t_profiles_confirm_overwrite_title"),
				Message:      i18n.Tf("t_profiles_confirm_overwrite_msg", i18n.Args{"agent": ag.Spec.Name, "name": profCopy.Name}),
				ConfirmLabel: i18n.T("t_profiles_confirm_overwrite_ok"),
				OnConfirm: func() {
					m.updateConfigProfileFromCurrentAsync(ag, profCopy)
				},
			})
		}))
		menu.Separator()
	}
	menu.Item(i18n.T("t_profiles_action_edit")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).OnClick(uikit.Action(func() {
		m.openEditConfigProfileModal(ag, profCopy)
	}))
	if total > 1 {
		if idx > 0 {
			menu.Item(i18n.T("t_profiles_action_pin_top")).Icon(uikit.MenuIconForSVG(uikit.IconPin)).OnClick(uikit.Action(func() {
				m.moveConfigProfileAsync(ag, profCopy.ID, 0, true)
			}))
			menu.Item(i18n.T("t_profiles_action_move_up")).Icon(uikit.MenuIconForSVG(uikit.IconArrowUp)).OnClick(uikit.Action(func() {
				m.moveConfigProfileAsync(ag, profCopy.ID, -1, false)
			}))
		}
		if idx < total-1 {
			menu.Item(i18n.T("t_profiles_action_move_down")).Icon(uikit.MenuIconForSVG(uikit.IconChevronDown)).OnClick(uikit.Action(func() {
				m.moveConfigProfileAsync(ag, profCopy.ID, 1, false)
			}))
		}
	}
	menu.Separator()
	menu.Item(i18n.T("t_profiles_action_delete")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
		m.confirm(host.ConfirmSpec{
			Title:        i18n.T("t_profiles_confirm_delete_title"),
			Message:      i18n.Tf("t_profiles_confirm_delete_msg", i18n.Args{"name": profCopy.Name}),
			ConfirmLabel: i18n.T("t_profiles_confirm_delete_ok"),
			Danger:       true,
			OnConfirm: func() {
				m.deleteConfigProfileAsync(profCopy)
			},
		})
	}))
}

func (m *Module) appendAgentProfileMenu(menu *ui.Menu, ag registry.DiscoveredAgent) {
	profs := m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)
	if len(profs) > 0 {
		for _, prof := range profs {
			profCopy := prof
			active := ag.ActiveProfileID != "" && ag.ActiveProfileID == profCopy.ID
			menu.Item(profileMenuItemLabel(profCopy)).
				Icon(profileMenuIcon(profCopy.Kind)).
				Checked(active).
				OnClick(uikit.Action(func() {
					if !active {
						m.switchConfigProfileAsync(ag, profCopy)
					}
				}))
		}
		menu.Separator()
		menu.Submenu(i18n.T("t_profiles_menu_manage_items"), func(sub *ui.Menu) {
			for idx, prof := range profs {
				profCopy := prof
				profIdx := idx
				active := ag.ActiveProfileID != "" && ag.ActiveProfileID == profCopy.ID
				subLbl := profCopy.Name
				if active {
					subLbl += " (" + i18n.T("t_profiles_badge_active") + ")"
				}
				sub.Submenu(subLbl, func(itemMenu *ui.Menu) {
					m.appendSingleProfileManageMenu(itemMenu, ag, profCopy, active, profIdx, len(profs))
				}).Icon(profileMenuIcon(profCopy.Kind))
			}
		}).Icon(uikit.MenuIconForSVG(uikit.IconSliders))
		menu.Separator()
	}

	menu.Item(i18n.T("t_profiles_action_save_current")).Icon(uikit.MenuIconForSVG(uikit.IconPlus)).OnClick(uikit.Action(func() {
		m.OpenSaveConfigProfileModal(ag)
	}))
	if len(profs) > 0 {
		menu.Item(i18n.T("t_profiles_modal_target_new_chip")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
			m.OpenSaveNewConfigProfileModal(ag)
		}))
	}
	menu.Item(i18n.T("t_profiles_action_add_upstream")).Icon(uikit.MenuIconForSVG(uikit.IconLink)).OnClick(uikit.Action(func() {
		m.OpenAddUpstreamProfileModal(ag)
	}))
	menu.Item(i18n.T("t_profiles_menu_clone_local")).Icon(uikit.MenuIconForSVG(uikit.IconBolt)).OnClick(uikit.Action(func() {
		m.OpenLocalTemplatesModal(ag.Key, "")
	}))
	menu.Separator()
	menu.Item(i18n.T("t_profiles_action_manage")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).OnClick(uikit.Action(func() {
		m.OpenAgentEditor(ag.Key, 0)
	}))
}

func (m *Module) renderAgentProfileMenuButton(p uikit.Palette, key string, ag registry.DiscoveredAgent, tableCell bool) {
	profs := m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)
	hasActive := strings.TrimSpace(ag.ActiveProfile) != ""

	label := i18n.T("t_profiles_menu_btn")
	if tableCell {
		if hasActive {
			label = uikit.TruncateText(ag.ActiveProfile, 18)
		} else if len(profs) > 0 {
			label = i18n.Tf("t_profiles_menu_select_count", i18n.Args{"count": len(profs)})
		}
	} else if !hasActive && len(profs) > 0 {
		label = i18n.Tf("t_profiles_menu_select_count", i18n.Args{"count": len(profs)})
	}

	attrs := []s.Attr{
		s.Height(24), s.Padding(0, 8), s.Align(s.Center), s.Gap(5),
		s.Cursor(s.CursorPointer), s.BorderWidth(1),
	}
	if tableCell {
		attrs = append(attrs, s.Width(s.Fill), s.Radius(7))
	} else {
		attrs = append(attrs, s.Radius(99), s.NoShrink(true))
	}

	fg := p.TextSecondary
	weight := 500
	if tableCell && hasActive {
		attrs = append(attrs, s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder))
		fg = p.Accent
		weight = 600
	} else {
		attrs = append(attrs,
			s.Background(p.Card), s.BorderColor(p.Border),
			s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
		)
	}

	ariaLabel := ag.Spec.Name + " · " + i18n.T("t_agents_table_col_profile") + ": " + label
	btn := ui.ButtonBase().Key(key).Style(attrs...).Label(ariaLabel)
	btn.Children(func() {
		if tableCell && hasActive {
			ui.Box().Style(uikit.SizeAttr(6, 6), s.Radius(99), s.Background(p.Success), s.NoShrink(true))
		} else {
			ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(fg), s.NoShrink(true))
		}
		txtAttrs := []s.Attr{
			s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(weight))),
			s.TextColor(fg), s.SingleLine(true),
		}
		if tableCell {
			txtAttrs = append(txtAttrs, s.Grow(1), s.MinWidth(0))
		}
		ui.Text(label).Style(txtAttrs...)
		ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(10.5, 10.5), s.TextColor(p.TextMuted), s.NoShrink(true))
	})
	btn.Menu(func(menu *ui.Menu) {
		m.appendAgentProfileMenu(menu, ag)
	})
}

func (m *Module) renderAgentCardProfileStrip(p uikit.Palette, ag registry.DiscoveredAgent) {
	if isAgentRemoteSFTP(ag) || len(registry.ProfileTargetFiles(ag)) == 0 {
		return
	}
	profs := m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)

	ui.Row().Style(s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
		ui.Text(i18n.T("t_profiles_card_label")).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))
		limit := min(len(profs), 3)
		for i := 0; i < limit; i++ {
			prof := profs[i]
			active := ag.ActiveProfileID != "" && ag.ActiveProfileID == prof.ID
			m.renderQuickProfileChip(p, "cprof-"+ag.Key+"-"+prof.ID, ag, prof, active, i, len(profs), false, func() {
				if !active {
					m.switchConfigProfileAsync(ag, prof)
				}
			})
		}
		if len(profs) > limit {
			moreLbl := i18n.Tf("t_profiles_action_more", i18n.Args{"count": len(profs) - limit})
			moreBtn := ui.ButtonBase().Key("cprof-more-"+ag.Key).Style(
				s.Height(24), s.Padding(0, 8), s.Radius(99), s.Align(s.Center), s.Gap(4),
				s.Cursor(s.CursorPointer), s.NoShrink(true), s.BorderWidth(1),
				s.Background(p.Card), s.BorderColor(p.Border),
				s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
			).Label(moreLbl)
			moreBtn.Children(func() {
				ui.Text(moreLbl).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.SingleLine(true))
				ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
			})
			moreBtn.Menu(func(menu *ui.Menu) {
				m.appendAgentProfileMenu(menu, ag)
			})
		}
		m.renderAgentProfileMenuButton(p, "cprof-menu-"+ag.Key, ag, false)
	})
}

func (m *Module) renderEditorProfilesPanel(p uikit.Palette, ag registry.DiscoveredAgent) {
	if isAgentRemoteSFTP(ag) {
		return
	}
	targets := registry.ProfileTargetFiles(ag)
	if len(targets) == 0 {
		return
	}
	profs := m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)

	var fileNames []string
	for _, f := range targets {
		base := filepath.Base(f.AbsPath)
		if base == "" || base == "." {
			base = f.Spec.Role
		}
		fileNames = append(fileNames, base)
	}

	ui.Column().Style(s.Gap(8), s.Padding(10, 12), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))

			ui.Text(i18n.T("t_profiles_drawer_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
			if ag.ActiveProfile != "" {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, ag.ActiveProfile)
			} else if len(profs) > 0 {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_profiles_badge_unsaved"))
			}
			ui.Spacer()
			uikit.RenderPillButton(p, "ed-prof-save", uikit.IconPlus, i18n.T("t_profiles_action_save_current"), false, func() {
				m.OpenSaveConfigProfileModal(ag)
			})

			uikit.RenderPillButton(p, "ed-prof-local-tpl", uikit.IconBolt, i18n.T("t_local_tpl_quick_btn"), false, func() {
				m.OpenLocalTemplatesModal(ag.Key, "")
			})

			uikit.RenderPillButton(p, "ed-prof-add-up", uikit.IconLink, i18n.T("t_profiles_action_add_upstream"), true, func() {
				m.OpenAddUpstreamProfileModal(ag)
			})

		})

		ui.Text(i18n.T("t_profiles_drawer_hint")+" · "+i18n.Tf("t_profiles_drawer_files_hint", i18n.Args{"files": strings.Join(fileNames, " + ")})).
			Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))

		if len(profs) == 0 {

			ui.Box().Style(s.Padding(8, 10), s.Radius(7), s.Background(p.SurfaceSub)).Children(func() {

				ui.Text(i18n.T("t_profiles_drawer_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
			})
			return
		}

		ui.Column().Style(s.Gap(6)).Children(func() {

			for idx, prof := range profs {
				profCopy := prof
				profIdx := idx
				active := ag.ActiveProfileID != "" && ag.ActiveProfileID == profCopy.ID
				rowBg := p.SurfaceSub
				rowBorder := p.Border
				if active {
					rowBg = p.AccentSoft.Alpha(0.55)
					rowBorder = p.AccentBorder
				}

				ui.Row().Key("ed-prof-"+profCopy.ID).Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Radius(8), s.Align(s.Center), s.Background(rowBg), s.BorderWidth(1), s.BorderColor(rowBorder), s.Wrap(true)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(160), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

							ui.Text(profCopy.Name).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
							renderProfileKindTag(p, profCopy.Kind)
							if active {
								uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_profiles_badge_active"))
							}
						})
						meta := make([]string, 0, 3)
						if profCopy.Model != "" {
							meta = append(meta, profCopy.Model)
						}
						if profCopy.BaseURL != "" {
							meta = append(meta, uikit.TruncateText(profCopy.BaseURL, 34))
						} else {
							meta = append(meta, i18n.T("t_agents_field_endpoint_default"))
						}
						if profCopy.Note != "" {
							meta = append(meta, profCopy.Note)
						}

						ui.Text(strings.Join(meta, " · ")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary), s.SingleLine(true))
					})

					if !active {
						uikit.RenderPillButton(p, "ed-prof-sw-"+profCopy.ID, uikit.IconSwitch, i18n.T("t_profiles_action_switch"), true, func() {
							m.switchConfigProfileAsync(ag, profCopy)
						})

						uikit.RenderPillButton(p, "ed-prof-ow-"+profCopy.ID, uikit.IconRefresh, i18n.T("t_profiles_action_overwrite"), false, func() {
							m.confirm(host.ConfirmSpec{
								Title:        i18n.T("t_profiles_confirm_overwrite_title"),
								Message:      i18n.Tf("t_profiles_confirm_overwrite_msg", i18n.Args{"agent": ag.Spec.Name, "name": profCopy.Name}),
								ConfirmLabel: i18n.T("t_profiles_confirm_overwrite_ok"),
								OnConfirm: func() {
									m.updateConfigProfileFromCurrentAsync(ag, profCopy)
								},
							})
						})

					}
					if len(profs) > 1 {
						if profIdx > 0 {
							uikit.RenderPillButton(p, "ed-prof-top-"+profCopy.ID, uikit.IconPin, i18n.T("t_profiles_action_pin_top"), false, func() {
								m.moveConfigProfileAsync(ag, profCopy.ID, 0, true)
							})

							uikit.RenderPillButton(p, "ed-prof-up-"+profCopy.ID, uikit.IconArrowUp, i18n.T("t_profiles_action_move_up"), false, func() {
								m.moveConfigProfileAsync(ag, profCopy.ID, -1, false)
							})

						}
						if profIdx < len(profs)-1 {
							uikit.RenderPillButton(p, "ed-prof-dn-"+profCopy.ID, uikit.IconChevronDown, i18n.T("t_profiles_action_move_down"), false, func() {
								m.moveConfigProfileAsync(ag, profCopy.ID, 1, false)
							})

						}
					}
					uikit.RenderPillButton(p, "ed-prof-ed-"+profCopy.ID, uikit.IconEdit, i18n.T("t_profiles_action_edit"), false, func() {
						m.openEditConfigProfileModal(ag, profCopy)
					})

					uikit.RenderPillButton(p, "ed-prof-del-"+profCopy.ID, uikit.IconTrash, i18n.T("t_profiles_action_delete"), false, func() {
						m.confirm(host.ConfirmSpec{
							Title:        i18n.T("t_profiles_confirm_delete_title"),
							Message:      i18n.Tf("t_profiles_confirm_delete_msg", i18n.Args{"name": profCopy.Name}),
							ConfirmLabel: i18n.T("t_profiles_confirm_delete_ok"),
							Danger:       true,
							OnConfirm: func() {
								m.deleteConfigProfileAsync(profCopy)
							},
						})
					})

				})
			}
		})
	})
}

func renderProfileKindTag(p uikit.Palette, kind string) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "official":
		uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_profiles_kind_official"))
	case "gateway":
		uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, i18n.T("t_profiles_kind_gateway"))
	default:
		uikit.RenderTinyTag(p, p.Card, p.TextMuted, i18n.T("t_profiles_kind_custom"))
	}
}

func renderModalCheckboxRow(p uikit.Palette, key, label string, checked bool, onToggle func()) {
	btn := ui.ButtonBase().Key(key).Style(
		s.Width(s.Fill), s.Padding(4, 6), s.Radius(6), s.Align(s.Center), s.Gap(8),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(p.Card)),
	).Label(label)
	btn.Children(func() {
		boxAttrs := []s.Attr{
			uikit.SizeAttr(15, 15), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.BorderWidth(1),
		}
		if checked {
			boxAttrs = append(boxAttrs, s.Background(p.Accent), s.BorderColor(p.Accent))
			ui.Box().Style(boxAttrs...).Children(func() {
				ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(10, 10), s.TextColor(p.AccentText))
			})
		} else {
			boxAttrs = append(boxAttrs, s.Background(p.Card), s.BorderColor(p.BorderStrong))
			ui.Box().Style(boxAttrs...)
		}
		fg := p.TextSecondary
		weight := 500
		if checked {
			fg = p.Text
			weight = 600
		}

		ui.Text(label).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(weight))), s.TextColor(fg), s.Grow(1))
	})
	if onToggle != nil {
		btn.OnClick(uikit.Action(onToggle))
	}
}

type profileModalBodyKey struct {
	modalRev        uint64
	agentKey        string
	editID          string
	targetProfileID string
	mode            int
	errMsg          string
	showAPIKey      bool
	officialDefault bool
	backupCurrent   bool
	applyNow        bool
	pickerOpen      bool
	fetching        bool
	fetchErr        string
	fetchResPtr     *endpointFetchResult
	probing         bool
	probeResPtr     *endpointProbeResult
}

func (m *Module) renderConfigProfileModal(p uikit.Palette) {
	winSize := ui.Current().Size()
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.profileModal.Open
	}, func() {
		ui.Overlay(func() {
			back := ui.Box().Key("cfgprof-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(32), uikit.BackdropMotion)
			back.OnClick(m.modalRev.Action(func() {
				m.profileModal.Open = false
			}))

			widthFn := func() float32 {
				m.modalRev.Track()
				isEdit := strings.TrimSpace(m.profileModal.EditID) != ""
				ag, _, hasAgent := m.findAgentByKey(m.profileModal.AgentKey)
				isEditStructured := isEdit && hasAgent && len(registry.ProfileTargetFiles(ag)) > 0
				w := float32(480)
				if isEditStructured || (!isEdit && m.profileModal.Mode == 1) {
					w = 560
				}
				if !m.isCJK() {
					w += 40
				}
				winW := winSize.Get().Width
				if winW > 0 && winW-32 < w {
					w = max(float32(300), winW-32)
				}
				return w
			}

			ui.Column().Key("cfgprof-center-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(ui.Current())), s.Right(0), s.Bottom(0), s.Padding(10, 16, 14, 16), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(33), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("cfgprof-panel").Selectable().Style(s.Width(widthFn), s.MaxWidth(s.Percent(100)), s.MaxHeight(uikit.OverlayMaxHeightFunc(ui.Current(), 720, 24)), s.Overflow(s.Clip)).
						Modal().Role(ui.RoleDialog).Label(i18n.T("t_profiles_modal_title_save"))
					uikit.StyleFloatingPanel(panel, p, 13, false)
					panel.Children(func() {
						// 顶部标题栏（按模式/编辑态精准刷新）
						ui.DynamicOn(func() [3]string {
							m.modalRev.Track()
							return [3]string{m.profileModal.AgentKey, m.profileModal.EditID, fmt.Sprintf("%d", m.profileModal.Mode)}
						}, func(_ [3]string) {
							ag, _, hasAgent := m.findAgentByKey(m.profileModal.AgentKey)
							isEdit := strings.TrimSpace(m.profileModal.EditID) != ""
							isUpstream := !isEdit && m.profileModal.Mode == 1
							title := i18n.T("t_profiles_modal_title_save")
							if isEdit {
								title = i18n.T("t_profiles_modal_title_edit")
							} else if isUpstream {
								title = i18n.T("t_profiles_modal_title_add_upstream")
							}
							ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center)).Children(func() {
								if hasAgent {
									uikit.RenderAgentIcon(p, ag.Spec.ID, 24)
								}
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
									ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
									if hasAgent {
										ui.Text(ag.Spec.Name+" · "+ag.Env.Label).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true))
									}
								})
								uikit.RenderIconButton(p, "cfgprof-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
									m.profileModal.Open = false
									m.bumpModal()
								})
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

						// ScrollView 挂载在 DynamicOn 外部只挂载一次，滚距永不回顶
						ui.ScrollView().Key("cfgprof-scroll").Style(s.Width(s.Fill), s.MaxHeight(560)).Children(func() {
							ui.DynamicOn(func() profileModalBodyKey {
								m.modalRev.Track()
								return profileModalBodyKey{
									modalRev:        m.modalRev.Peek(),
									agentKey:        m.profileModal.AgentKey,
									editID:          m.profileModal.EditID,
									targetProfileID: m.profileModal.TargetProfileID,
									mode:            m.profileModal.Mode,
									errMsg:          m.profileModal.ErrMsg,
									showAPIKey:      m.profileModal.ShowAPIKey,
									officialDefault: m.profileModal.OfficialDefault,
									backupCurrent:   m.profileModal.BackupCurrent,
									applyNow:        m.profileModal.ApplyNow,
									pickerOpen:      m.profileTools.PickerOpen,
									fetching:        m.profileTools.FetchingModels,
									fetchErr:        m.profileTools.FetchErr,
									fetchResPtr:     m.profileTools.FetchResult,
									probing:         m.profileTools.Probing,
									probeResPtr:     m.profileTools.ProbeResult,
								}
							}, func(_ profileModalBodyKey) {
								ag, _, hasAgent := m.findAgentByKey(m.profileModal.AgentKey)
								isEdit := strings.TrimSpace(m.profileModal.EditID) != ""
								showStructuredForm := hasAgent && ((isEdit && len(registry.ProfileTargetFiles(ag)) > 0) || (!isEdit && m.profileModal.Mode == 1))

								ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
									if !isEdit && hasAgent {
										modeSig := uikit.BindInt(&m.profileModal.Mode, func(v int) {
											m.profileModal.ErrMsg = ""
											if v == 0 && strings.TrimSpace(m.profileModal.Name) == "" {
												if target, ok := m.preferredUpdateTargetProfile(ag); ok {
													m.profileModal.TargetProfileID = target.ID
													m.profileModal.Name = target.Name
													m.profileModal.Note = target.Note
												} else {
													m.profileModal.TargetProfileID = ""
													m.profileModal.Name = registry.SuggestProfileName(ag)
												}
											}
											m.bumpModal()
										})
										uikit.RenderSegmented(p, modeSig,
											i18n.T("t_profiles_modal_tab_capture"),
											i18n.T("t_profiles_modal_tab_upstream"),
										).Key("cfgprof-mode")
									}

									if m.profileModal.ErrMsg != "" {
										ui.Text(m.profileModal.ErrMsg).Style(s.FontSize(p.FS(12)), s.TextColor(p.Danger))
									}

									if showStructuredForm {
										presets := registry.PresetsForProtocol(ag.Spec.Protocol)
										officialSig := ui.NewSignal(m.profileModal.OfficialDefault)
										codexAuthSig := ui.NewSignal(m.profileModal.AuthMode)
										baseURLSig := uikit.BindString(&m.profileModal.BaseURL, func(v string) {
											if strings.TrimSpace(v) != "" && m.profileModal.OfficialDefault {
												m.profileModal.OfficialDefault = false
												officialSig.Set(false)
											}
										})
										apiKeySig := uikit.BindString(&m.profileModal.APIKey, func(v string) {
											m.profileModal.AuthEdited = true
											if (ag.Spec.ID == "codex" || ag.Spec.ID == "codex_desktop") && v != "" {
												m.profileModal.AuthMode = "api_key"
												codexAuthSig.Set("api_key")
											}
										})

										uikit.RenderFieldLabel(p, i18n.T("t_profiles_modal_presets_label"), "")
										ui.Row().Style(s.Gap(5), s.Wrap(true)).Children(func() {
											ui.DynamicOn(officialSig.Get, func(isOfficial bool) {
												uikit.RenderToggleChip(p, "cfgprof-pre-official", i18n.T("t_profiles_modal_preset_official"), isOfficial, func() {
													m.profileModal.OfficialDefault = true
													m.profileModal.BaseURL = ""
													m.profileModal.APIKey = ""
													m.profileModal.AuthEdited = true
													if !isEdit || strings.TrimSpace(m.profileModal.Name) == "" {
														m.profileModal.Name = i18n.T("t_profiles_modal_preset_official")
													}
													m.profileModal.ErrMsg = ""
													m.bumpModal()
												})
											})

											gwURL := m.gatewayProxyURLForAgent(ag)
											gwActive := !m.profileModal.OfficialDefault && strings.EqualFold(strings.TrimRight(m.profileModal.BaseURL, "/"), strings.TrimRight(gwURL, "/"))
											uikit.RenderToggleChip(p, "cfgprof-pre-gw", i18n.T("t_profiles_modal_preset_gateway"), gwActive, func() {
												m.profileModal.OfficialDefault = false
												m.profileModal.BaseURL = gwURL
												m.profileModal.APIKey = m.gatewayClientKey()
												m.profileModal.AuthEdited = true
												if !isEdit || strings.TrimSpace(m.profileModal.Name) == "" {
													m.profileModal.Name = i18n.T("t_profiles_modal_preset_gateway")
												}
												m.profileModal.ErrMsg = ""
												m.bumpModal()
											})

											uikit.RenderPillButton(p, "cfgprof-pre-local-tpl", uikit.IconBolt, i18n.T("t_local_tpl_open_btn"), false, func() {
												m.profileModal.Open = false
												m.OpenLocalTemplatesModal(ag.Key, "")
											})

											limit := min(len(presets), 6)
											for _, pre := range presets[:limit] {
												preCopy := pre
												if preCopy.ID == "agentdeck_gateway" {
													continue
												}
												u := preCopy.BaseURLs[ag.Spec.Protocol]
												if u == "" {
													continue
												}
												active := !m.profileModal.OfficialDefault && strings.EqualFold(strings.TrimRight(m.profileModal.BaseURL, "/"), strings.TrimRight(u, "/"))
												uikit.RenderToggleChip(p, "cfgprof-pre-"+preCopy.ID, agentsPresetLabel(preCopy), active, func() {
													prevURL := m.profileModal.BaseURL
													m.profileModal.OfficialDefault = false
													m.profileModal.BaseURL = u
													if isEdit && registry.IsDifferentUpstreamEndpoint(prevURL, u) {
														m.profileModal.APIKey = ""
														m.profileModal.AuthEdited = false
													}
													if !isEdit || strings.TrimSpace(m.profileModal.Name) == "" {
														m.profileModal.Name = agentsPresetLabel(preCopy)
													}
													if dm := preCopy.DefaultModels[ag.Spec.Protocol]; dm != "" {
														m.profileModal.Model = dm
													}
													if fm := preCopy.FastModels[ag.Spec.Protocol]; fm != "" {
														m.profileModal.FastModel = fm
													}
													if preCopy.WireAPI != "" {
														m.profileModal.WireAPI = preCopy.WireAPI
													}
													m.profileModal.ErrMsg = ""
													m.bumpModal()
												})
											}
										})

										uikit.RenderFieldLabel(p, i18n.T("t_profiles_modal_name_label"), "")
										uikit.RenderStyledInput(p, "cfgprof-name", &m.profileModal.Name, i18n.T("t_profiles_modal_name_placeholder"), i18n.T("t_profiles_modal_name_aria"), false)

										uikit.RenderFieldLabel(p, i18n.T("t_profiles_modal_baseurl_label"), "")
										ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
											renderStyledInputSig(p, "cfgprof-baseurl", baseURLSig, i18n.T("t_profiles_modal_baseurl_placeholder"), i18n.T("t_agents_form_base_url_aria"), false)
										})

										ui.Row().Style(s.Align(s.Center)).Children(func() {
											ui.Text(i18n.T("t_profiles_modal_apikey_label")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1))
											eyeLbl := i18n.T("t_agents_form_show_key")
											if m.profileModal.ShowAPIKey {
												eyeLbl = i18n.T("t_agents_form_hide_key")
											}
											uikit.RenderToggleChip(p, "cfgprof-toggle-key", eyeLbl, m.profileModal.ShowAPIKey, func() {
												m.profileModal.ShowAPIKey = !m.profileModal.ShowAPIKey
												m.bumpModal()
											})
										})
										ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
											renderStyledInputSig(p, "cfgprof-apikey", apiKeySig, i18n.T("t_profiles_modal_apikey_placeholder"), i18n.T("t_agents_form_api_key_aria"), !m.profileModal.ShowAPIKey)
										})

										if isEdit {
											ui.Text(i18n.T("t_profiles_modal_edit_auth_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
										}

										if ag.Spec.ID == "codex" || ag.Spec.ID == "codex_desktop" {
											uikit.RenderFieldLabel(p, i18n.T("t_agents_form_auth_mode"), "")
											ui.DynamicOn(codexAuthSig.Get, func(curAuth string) {
												ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
													for _, choice := range []struct{ mode, key string }{
														{"api_key", "t_agents_form_api_key"},
														{"chatgpt", "t_agents_auth_badge_chatgpt_oauth"},
														{"none", "t_agents_auth_no_credentials"},
													} {
														ch := choice
														active := curAuth == ch.mode || (ch.mode == "api_key" && curAuth == "")
														uikit.RenderToggleChip(p, "cfgprof-auth-"+ch.mode, i18n.T(ch.key), active, func() {
															m.profileModal.AuthMode = ch.mode
															m.profileModal.AuthEdited = true
															codexAuthSig.Set(ch.mode)
															if ch.mode != "api_key" {
																m.profileModal.APIKey = ""
																apiKeySig.Set("")
															}
															uikit.MarkScopedUpdate()
														})
													}
												})
											})
										}

										var nameTarget *string
										if !isEdit {
											nameTarget = &m.profileModal.Name
										}
										m.renderEndpointToolbar(p, &m.profileTools, endpointToolTarget{
											Scope:      "profile",
											ContextKey: ag.Key + ":profile",
											Protocol:   ag.Spec.Protocol,
											BaseURL:    &m.profileModal.BaseURL,
											APIKey:     &m.profileModal.APIKey,
											Model:      &m.profileModal.Model,
											FastModel:  &m.profileModal.FastModel,
											Name:       nameTarget,
											WireAPI:    &m.profileModal.WireAPI,
											OnURLChanged: func() {
												m.profileModal.OfficialDefault = false
												m.profileModal.ErrMsg = ""
											},
										})

										ui.Row().Style(s.Gap(10)).Children(func() {
											ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
												uikit.RenderFieldLabel(p, i18n.T("t_profiles_modal_model_label"), "")
												ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
													uikit.RenderStyledInput(p, "cfgprof-model", &m.profileModal.Model, i18n.T("t_profiles_modal_model_placeholder"), i18n.T("t_agents_form_model_aria"), false)
												})
											})
											ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
												uikit.RenderFieldLabel(p, i18n.T("t_profiles_modal_note_label"), "")
												uikit.RenderStyledInput(p, "cfgprof-note", &m.profileModal.Note, i18n.T("t_profiles_modal_note_placeholder"), i18n.T("t_profiles_modal_note_aria"), false)
											})
										})

										ui.Column().Style(s.Gap(6), s.Padding(8, 10), s.Radius(8), s.Background(p.SurfaceSub)).Children(func() {
											if !isEdit {
												renderModalCheckboxRow(p, "cfgprof-bak-cur", i18n.T("t_profiles_modal_backup_current"), m.profileModal.BackupCurrent, func() {
													m.profileModal.BackupCurrent = !m.profileModal.BackupCurrent
													m.bumpModal()
												})
												renderModalCheckboxRow(p, "cfgprof-apply-now", i18n.T("t_profiles_modal_apply_now"), m.profileModal.ApplyNow, func() {
													m.profileModal.ApplyNow = !m.profileModal.ApplyNow
													m.bumpModal()
												})
											} else {
												applyLbl := i18n.T("t_profiles_modal_apply_now")
												if m.profileModal.EditingActive {
													applyLbl = i18n.T("t_profiles_modal_apply_after_edit")
												}
												renderModalCheckboxRow(p, "cfgprof-apply-now", applyLbl, m.profileModal.ApplyNow, func() {
													m.profileModal.ApplyNow = !m.profileModal.ApplyNow
													m.bumpModal()
												})
											}
										})
									} else {
										if !isEdit && hasAgent {
											profs := m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)
											if len(profs) > 0 {
												uikit.RenderFieldLabel(p, i18n.T("t_profiles_modal_target_label"), "")
												ui.Row().Style(s.Gap(5), s.Wrap(true)).Children(func() {
													for _, existingProf := range profs {
														ep := existingProf
														lbl := i18n.Tf("t_profiles_modal_target_update_chip", i18n.Args{"name": uikit.TruncateText(ep.Name, 16)})
														uikit.RenderToggleChip(p, "cfgprof-tgt-"+ep.ID, lbl, m.profileModal.TargetProfileID == ep.ID, func() {
															m.profileModal.TargetProfileID = ep.ID
															m.profileModal.Name = ep.Name
															m.profileModal.Note = ep.Note
															m.profileModal.ErrMsg = ""
															m.bumpModal()
														})
													}
													uikit.RenderToggleChip(p, "cfgprof-tgt-new", i18n.T("t_profiles_modal_target_new_chip"), strings.TrimSpace(m.profileModal.TargetProfileID) == "", func() {
														m.profileModal.TargetProfileID = ""
														m.profileModal.Name = registry.SuggestProfileName(ag)
														m.profileModal.Note = ""
														m.profileModal.ErrMsg = ""
														m.bumpModal()
													})
												})
											}
										}

										uikit.RenderFieldLabel(p, i18n.T("t_profiles_modal_name_label"), "")
										uikit.RenderStyledInput(p, "cfgprof-name", &m.profileModal.Name, i18n.T("t_profiles_modal_name_placeholder"), i18n.T("t_profiles_modal_name_aria"), false)

										ui.Row().Style(s.Gap(5), s.Wrap(true)).Children(func() {
											for _, qk := range []string{
												"t_profiles_modal_quick_official",
												"t_profiles_modal_quick_company",
												"t_profiles_modal_quick_personal",
												"t_profiles_modal_quick_gateway",
											} {
												lbl := i18n.T(qk)
												uikit.RenderToggleChip(p, "cfgprof-q-"+qk, lbl, strings.TrimSpace(m.profileModal.Name) == lbl, func() {
													m.profileModal.Name = lbl
													m.profileModal.ErrMsg = ""
													m.bumpModal()
												})
											}
										})

										uikit.RenderFieldLabel(p, i18n.T("t_profiles_modal_note_label"), "")
										uikit.RenderStyledInput(p, "cfgprof-note", &m.profileModal.Note, i18n.T("t_profiles_modal_note_placeholder"), i18n.T("t_profiles_modal_note_aria"), false)

										if !isEdit && hasAgent {
											targets := registry.ProfileTargetFiles(ag)
											if len(targets) > 0 {
												ui.Column().Style(s.Gap(5), s.Padding(8, 10), s.Radius(8), s.Background(p.SurfaceSub)).Children(func() {
													ui.Text(i18n.T("t_profiles_modal_files_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
													for _, f := range targets {
														exists := f.Exists
														if m.isDemo() {
															_, exists = m.demoFiles[f.AbsPath]
														}
														ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
															ui.Text(filepath.Base(f.AbsPath)).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
															if exists {
																uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_profiles_modal_file_exists"))
															} else {
																uikit.RenderTinyTag(p, p.Card, p.TextMuted, i18n.T("t_profiles_modal_file_missing"))
															}
														})
													}
												})
											}
										}
									}
								})
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

						ui.DynamicOn(func() [4]bool {
							m.modalRev.Track()
							isEdit := strings.TrimSpace(m.profileModal.EditID) != ""
							isUpstream := !isEdit && m.profileModal.Mode == 1
							isUpdateTarget := !isEdit && m.profileModal.Mode == 0 && strings.TrimSpace(m.profileModal.TargetProfileID) != ""
							return [4]bool{isEdit, isUpstream, m.profileModal.ApplyNow, isUpdateTarget}
						}, func(flags [4]bool) {
							ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Background(p.Card)).Children(func() {
								ui.Spacer()
								uikit.RenderPillButton(p, "cfgprof-cancel", nil, i18n.T("t_modals_action_cancel"), false, func() {
									m.profileModal.Open = false
									m.bumpModal()
								})

								saveBtnLbl := i18n.T("t_profiles_modal_save")
								switch {
								case flags[0]:
									if flags[2] {
										saveBtnLbl = i18n.T("t_profiles_modal_update_and_apply")
									} else {
										saveBtnLbl = i18n.T("t_profiles_modal_update")
									}
								case flags[1] && flags[2]:
									saveBtnLbl = i18n.T("t_profiles_modal_save_and_switch")
								case flags[3]:
									saveBtnLbl = i18n.T("t_profiles_modal_update")
								}
								uikit.RenderPrimaryAction(p, "cfgprof-save", uikit.IconCheck, saveBtnLbl, func() {
									m.submitConfigProfileModal()
									m.bumpModal()
									m.bumpList()
									m.bumpEditor()
								})
							})
						})
					})
			})
		})
	})
}
