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
	"github.com/egoist/mygo/ui"
)

// configProfileModalState 持有保存当前配置 / 新建上游配置 / 编辑备注弹窗状态。
type configProfileModalState struct {
	Open            bool
	Mode            int    // 0=保存当前磁盘配置快照, 1=新建上游/中转配置方案
	EditID          string // 空表示新建；非空表示重命名/修改备注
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
	BackupCurrent   bool
	ApplyNow        bool
	ErrMsg          string
}

func (m *Module) configProfilesForAgent(envID, agentID string) []registry.ConfigProfile {
	var out []registry.ConfigProfile
	for _, p := range m.configProfiles {
		if strings.EqualFold(p.EnvID, envID) && strings.EqualFold(p.AgentID, agentID) {
			out = append(out, p)
		}
	}
	return out
}

func (m *Module) syncAgentActiveProfilesLocked() {
	for i := range m.agents {
		ag := &m.agents[i]
		if m.isDemo() {
			ag.ConfigFingerprint = m.computeDemoAgentFingerprint(*ag)
		}
		if matched := registry.MatchActiveConfigProfile(*ag, m.configProfiles); matched != nil {
			ag.ActiveProfileID = matched.ID
			ag.ActiveProfile = matched.Name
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

func (m *Module) renderInstallKindBadge(c *ui.Context, p uikit.Palette, ag registry.DiscoveredAgent) {
	label := installKindBadgeText(ag)
	switch ag.EffectiveInstallKind() {
	case registry.InstallKindDesktop, registry.InstallKindIDE:
		uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, label)
	case registry.InstallKindHybrid:
		uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, label)
	case registry.InstallKindExtension:
		uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, label)
	default:
		uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, label)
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

func (m *Module) renderAgentQuickLaunchButtons(c *ui.Context, p uikit.Palette, keyPrefix string, ag registry.DiscoveredAgent, compact bool) {
	target, ico, label, ok := m.primaryLaunchButtonInfo(ag, compact)
	if !ok {
		return
	}
	if uikit.RenderPillButton(c, p, keyPrefix+"-open-"+ag.Key, ico, label, true) {
		m.launchAgentQuick(ag, target)
	}
	if target == "app" && ag.CanLaunchCLI() {
		if uikit.RenderPillButton(c, p, keyPrefix+"-opencli-"+ag.Key, uikit.IconTerminal, i18n.T("t_agents_kind_cli"), false) {
			m.launchAgentQuick(ag, "cli")
		}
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

// OpenSaveConfigProfileModal 打开「保存当前配置为方案」弹窗。
func (m *Module) OpenSaveConfigProfileModal(ag registry.DiscoveredAgent) {
	if isAgentRemoteSFTP(ag) {
		m.toast(i18n.T("t_profiles_toast_save_failed"), i18n.T("t_err_profiles_remote_unsupported"), "warning")
		return
	}
	m.profileModal = configProfileModalState{
		Open:          true,
		Mode:          0,
		EditID:        "",
		AgentKey:      ag.Key,
		Name:          registry.SuggestProfileName(ag),
		Note:          "",
		Model:         ag.Visual.Model,
		FastModel:     ag.Visual.FastModel,
		WireAPI:       ag.Visual.WireAPI,
		BackupCurrent: len(m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)) == 0,
		ApplyNow:      true,
	}
}

// OpenAddUpstreamProfileModal 打开「新增上游/中转配置方案」弹窗。
func (m *Module) OpenAddUpstreamProfileModal(ag registry.DiscoveredAgent) {
	if isAgentRemoteSFTP(ag) {
		m.toast(i18n.T("t_profiles_toast_save_failed"), i18n.T("t_err_profiles_remote_unsupported"), "warning")
		return
	}
	m.profileModal = configProfileModalState{
		Open:          true,
		Mode:          1,
		EditID:        "",
		AgentKey:      ag.Key,
		Name:          "",
		Note:          "",
		Model:         ag.Visual.Model,
		FastModel:     ag.Visual.FastModel,
		WireAPI:       ag.Visual.WireAPI,
		BackupCurrent: len(m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)) == 0,
		ApplyNow:      true,
	}
}

func (m *Module) openEditConfigProfileModal(ag registry.DiscoveredAgent, prof registry.ConfigProfile) {
	m.profileModal = configProfileModalState{
		Open:     true,
		Mode:     0,
		EditID:   prof.ID,
		AgentKey: ag.Key,
		Name:     prof.Name,
		Note:     prof.Note,
	}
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

func (m *Module) submitConfigProfileModal() {
	editID := strings.TrimSpace(m.profileModal.EditID)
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
			for i := range m.configProfiles {
				if m.configProfiles[i].ID == editID {
					m.configProfiles[i].Name = name
					m.configProfiles[i].Note = note
					m.configProfiles[i].UpdatedAt = time.Now().UTC()
					break
				}
			}
			m.syncAgentActiveProfilesLocked()
			m.profileModal.Open = false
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

	if editID != "" {
		go func() {
			updated, err := registry.RenameConfigProfile(dataDir, editID, name, note)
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
				m.syncAgentActiveProfilesLocked()
				m.publishAgentsRefreshed()
				m.toast(i18n.T("t_profiles_toast_updated"), updated.Name, "success")
			})
		}()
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
		}
		go func() {
			if modalSnap.BackupCurrent {
				existingList, _ := registry.ListConfigProfiles(dataDir)
				if registry.MatchActiveConfigProfile(ag, existingList) == nil {
					bakName := firstNonEmpty(registry.SuggestProfileName(ag), i18n.T("t_profiles_backup_auto_name"))
					_, _ = registry.CaptureCurrentConfigProfile(dataDir, ag, bakName, "")
				}
			}
			created, err := registry.CreateUpstreamConfigProfile(dataDir, ag, input)
			var list []registry.ConfigProfile
			var switchRes *registry.SwitchConfigProfileResult
			var savedRec *appcfg.ChangeRecord
			var nextVisual registry.VisualConfig
			var nextOAuth *registry.OAuthAccount
			var nextAuth registry.EndpointAuthInfo
			var nextFiles []registry.DiscoveredFile
			var nextFP string
			var reloadPlan *registry.ClientReloadPlan

			if err == nil && modalSnap.ApplyNow {
				var beforeClaudeRaw string
				if strings.EqualFold(ag.Spec.ID, "claude") && ag.PrimaryConfigPath != "" {
					if raw, rerr := os.ReadFile(ag.PrimaryConfigPath); rerr == nil {
						beforeClaudeRaw = string(raw)
					}
				}
				beforeOAuth := registry.DetectOAuthAccount(ag.Env, ag.Spec.ID)
				res, serr := registry.SwitchToConfigProfile(dataDir, snapDir, maxKeep, created, ag)
				if serr != nil {
					err = serr
				} else {
					switchRes = &res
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
						Summary:      i18n.Tf("t_profiles_changelog_switch_summary", i18n.Args{"name": created.Name, "files": len(res.WrittenPaths) + len(res.RemovedPaths)}),
						CanRollback:  len(res.RollbackFiles) > 0,
					})
					savedRec = &rec
				}
			}
			list, _ = registry.ListConfigProfiles(dataDir)

			m.updateUI(func() {
				if list != nil {
					m.configProfiles = list
				}
				if err != nil {
					m.toast(i18n.T("t_profiles_toast_save_failed"), i18n.FormatError(err), "error")
					m.syncAgentActiveProfilesLocked()
					return
				}
				if savedRec != nil {
					m.recordChange(*savedRec)
				}
				if switchRes != nil {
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
							m.loadEditorFileAt(m.editorDrawer.FileIndex)
						}
					}
					m.syncAgentActiveProfilesLocked()
					m.publishAgentsRefreshed()
					m.toast(
						i18n.T("t_profiles_toast_switched"),
						i18n.Tf("t_profiles_toast_switched_desc", i18n.Args{"agent": ag.Spec.Name, "name": created.Name, "hint": reloadKindShort(ag.Spec.ReloadKind)}),
						"success",
					)
					if reloadPlan != nil {
						m.PromptClientReload(*reloadPlan)
					}
					return
				}
				m.syncAgentActiveProfilesLocked()
				m.publishAgentsRefreshed()
				m.toast(i18n.T("t_profiles_toast_saved"), ag.Spec.Name+" · "+created.Name, "success")
			})
		}()
		return
	}

	go func() {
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
			m.publishAgentsRefreshed()
			m.toast(i18n.T("t_profiles_toast_saved"), ag.Spec.Name+" · "+saved.Name, "success")
		})
	}()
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
			m.publishAgentsRefreshed()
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
			m.publishAgentsRefreshed()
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
			m.publishAgentsRefreshed()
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

func (m *Module) renderQuickProfileChip(c *ui.Context, p uikit.Palette, key string, prof registry.ConfigProfile, active bool, showHost bool) bool {
	text := profileQuickChipText(prof, 16, showHost)
	btn := ui.ButtonBase(c.Key(key)).Height(24).Padding(0, 9).Radius(99).
		AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(text).Shrink(0)
	if active {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if btn.Hovered() {
		btn.Background(p.CardHover).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}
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
		ui.Box(c).Size(6, 6).Radius(99).Background(dotCol).Shrink(0)
		ui.Text(c, text).FontSize(p.FS(11)).FontWeight(p.FW(weight)).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

func (m *Module) renderAgentCardProfileStrip(c *ui.Context, p uikit.Palette, ag registry.DiscoveredAgent) {
	if isAgentRemoteSFTP(ag) || len(registry.ProfileTargetFiles(ag)) == 0 {
		return
	}
	profs := m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)

	ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
		ui.Text(c, i18n.T("t_profiles_card_label")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
		limit := min(len(profs), 4)
		for i := 0; i < limit; i++ {
			prof := profs[i]
			active := ag.ActiveProfileID != "" && ag.ActiveProfileID == prof.ID
			if m.renderQuickProfileChip(c, p, "cprof-"+ag.Key+"-"+prof.ID, prof, active, false) && !active {
				m.switchConfigProfileAsync(ag, prof)
			}
		}
		if len(profs) > limit {
			moreLbl := i18n.Tf("t_profiles_action_more", i18n.Args{"count": len(profs) - limit})
			if uikit.RenderToggleChip(c, p, "cprof-more-"+ag.Key, moreLbl, false) {
				m.OpenAgentEditor(ag.Key, 0)
			}
		}
		saveLbl := i18n.T("t_profiles_action_save_short")
		if len(profs) == 0 {
			saveLbl = i18n.T("t_profiles_action_save_current")
		}
		if uikit.RenderPillButton(c, p, "cprof-add-"+ag.Key, uikit.IconPlus, saveLbl, false) {
			m.OpenSaveConfigProfileModal(ag)
		}
		if uikit.RenderPillButton(c, p, "cprof-up-"+ag.Key, uikit.IconLink, i18n.T("t_profiles_action_add_upstream"), false) {
			m.OpenAddUpstreamProfileModal(ag)
		}
	})
}

func (m *Module) renderAgentListProfileStrip(c *ui.Context, p uikit.Palette, ag registry.DiscoveredAgent) {
	if isAgentRemoteSFTP(ag) || len(registry.ProfileTargetFiles(ag)) == 0 {
		return
	}
	profs := m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)

	ui.Box(c).Height(1).FillWidth().Background(p.Divider)
	ui.Row(c).FillWidth().Padding(6, 12).Gap(6).AlignItems(ui.Center).Background(p.SurfaceSub).Wrap().Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(4).Shrink(0).Children(func() {
			ui.Icon(c, uikit.IconLayers).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
			ui.Text(c, i18n.T("t_profiles_strip_list_label")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).SingleLine()
		})

		if len(profs) == 0 {
			ui.Text(c, i18n.T("t_profiles_strip_empty_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
		} else {
			limit := min(len(profs), 6)
			for i := 0; i < limit; i++ {
				prof := profs[i]
				active := ag.ActiveProfileID != "" && ag.ActiveProfileID == prof.ID
				if m.renderQuickProfileChip(c, p, "lprof-"+ag.Key+"-"+prof.ID, prof, active, true) && !active {
					m.switchConfigProfileAsync(ag, prof)
				}
			}
			if len(profs) > limit {
				moreLbl := i18n.Tf("t_profiles_action_more", i18n.Args{"count": len(profs) - limit})
				if uikit.RenderToggleChip(c, p, "lprof-more-"+ag.Key, moreLbl, false) {
					m.OpenAgentEditor(ag.Key, 0)
				}
			}
		}

		ui.Spacer(c)
		saveLbl := i18n.T("t_profiles_action_save_short")
		if len(profs) == 0 {
			saveLbl = i18n.T("t_profiles_action_save_current")
		}
		if uikit.RenderPillButton(c, p, "lprof-save-"+ag.Key, uikit.IconPlus, saveLbl, false) {
			m.OpenSaveConfigProfileModal(ag)
		}
		if uikit.RenderPillButton(c, p, "lprof-up-"+ag.Key, uikit.IconLink, i18n.T("t_profiles_action_add_upstream"), false) {
			m.OpenAddUpstreamProfileModal(ag)
		}
		if len(profs) > 0 {
			if uikit.RenderPillButton(c, p, "lprof-mgr-"+ag.Key, uikit.IconEdit, i18n.T("t_profiles_action_manage"), false) {
				m.OpenAgentEditor(ag.Key, 0)
			}
		}
	})
}

func (m *Module) renderEditorProfilesPanel(c *ui.Context, p uikit.Palette, ag registry.DiscoveredAgent) {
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

	ui.Column(c).Gap(8).Padding(10, 12).Radius(9).Background(p.Card).Border(1, p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
			ui.Icon(c, uikit.IconLayers).Size(14, 14).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_profiles_drawer_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)
			if ag.ActiveProfile != "" {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, ag.ActiveProfile)
			} else if len(profs) > 0 {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_profiles_badge_unsaved"))
			}
			ui.Spacer(c)
			if uikit.RenderPillButton(c, p, "ed-prof-save", uikit.IconPlus, i18n.T("t_profiles_action_save_current"), false) {
				m.OpenSaveConfigProfileModal(ag)
			}
			if uikit.RenderPillButton(c, p, "ed-prof-add-up", uikit.IconLink, i18n.T("t_profiles_action_add_upstream"), true) {
				m.OpenAddUpstreamProfileModal(ag)
			}
		})

		ui.Text(c, i18n.T("t_profiles_drawer_hint")+" · "+i18n.Tf("t_profiles_drawer_files_hint", i18n.Args{"files": strings.Join(fileNames, " + ")})).
			FontSize(p.FS(10.5)).TextColor(p.TextMuted)

		if len(profs) == 0 {
			ui.Box(c).Padding(8, 10).Radius(7).Background(p.SurfaceSub).Children(func() {
				ui.Text(c, i18n.T("t_profiles_drawer_empty")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			})
			return
		}

		ui.Column(c).Gap(6).Children(func() {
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
				ui.Row(c.Key("ed-prof-"+profCopy.ID)).FillWidth().Padding(8, 10).Gap(8).Radius(8).
					AlignItems(ui.Center).Background(rowBg).Border(1, rowBorder).Wrap().Children(func() {
					ui.Column(c).Grow(1).MinWidth(160).Gap(2).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
							ui.Text(c, profCopy.Name).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
							renderProfileKindTag(c, p, profCopy.Kind)
							if active {
								uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_profiles_badge_active"))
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
						ui.Text(c, strings.Join(meta, " · ")).FontSize(p.FS(10.5)).TextColor(p.TextSecondary).SingleLine()
					})

					if !active {
						if uikit.RenderPillButton(c, p, "ed-prof-sw-"+profCopy.ID, uikit.IconSwitch, i18n.T("t_profiles_action_switch"), true) {
							m.switchConfigProfileAsync(ag, profCopy)
						}
						if uikit.RenderPillButton(c, p, "ed-prof-ow-"+profCopy.ID, uikit.IconRefresh, i18n.T("t_profiles_action_overwrite"), false) {
							m.confirm(host.ConfirmSpec{
								Title:        i18n.T("t_profiles_confirm_overwrite_title"),
								Message:      i18n.Tf("t_profiles_confirm_overwrite_msg", i18n.Args{"agent": ag.Spec.Name, "name": profCopy.Name}),
								ConfirmLabel: i18n.T("t_profiles_confirm_overwrite_ok"),
								OnConfirm: func() {
									m.updateConfigProfileFromCurrentAsync(ag, profCopy)
								},
							})
						}
					}
					if len(profs) > 1 {
						if profIdx > 0 {
							if uikit.RenderPillButton(c, p, "ed-prof-top-"+profCopy.ID, uikit.IconPin, i18n.T("t_profiles_action_pin_top"), false) {
								m.moveConfigProfileAsync(ag, profCopy.ID, 0, true)
							}
							if uikit.RenderPillButton(c, p, "ed-prof-up-"+profCopy.ID, uikit.IconArrowUp, i18n.T("t_profiles_action_move_up"), false) {
								m.moveConfigProfileAsync(ag, profCopy.ID, -1, false)
							}
						}
						if profIdx < len(profs)-1 {
							if uikit.RenderPillButton(c, p, "ed-prof-dn-"+profCopy.ID, uikit.IconChevronDown, i18n.T("t_profiles_action_move_down"), false) {
								m.moveConfigProfileAsync(ag, profCopy.ID, 1, false)
							}
						}
					}
					if uikit.RenderPillButton(c, p, "ed-prof-ed-"+profCopy.ID, uikit.IconEdit, i18n.T("t_profiles_action_edit"), false) {
						m.openEditConfigProfileModal(ag, profCopy)
					}
					if uikit.RenderPillButton(c, p, "ed-prof-del-"+profCopy.ID, uikit.IconTrash, i18n.T("t_profiles_action_delete"), false) {
						m.confirm(host.ConfirmSpec{
							Title:        i18n.T("t_profiles_confirm_delete_title"),
							Message:      i18n.Tf("t_profiles_confirm_delete_msg", i18n.Args{"name": profCopy.Name}),
							ConfirmLabel: i18n.T("t_profiles_confirm_delete_ok"),
							Danger:       true,
							OnConfirm: func() {
								m.deleteConfigProfileAsync(profCopy)
							},
						})
					}
				})
			}
		})
	})
}

func renderProfileKindTag(c *ui.Context, p uikit.Palette, kind string) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "official":
		uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.T("t_profiles_kind_official"))
	case "gateway":
		uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, i18n.T("t_profiles_kind_gateway"))
	default:
		uikit.RenderTinyTag(c, p, p.Card, p.TextMuted, i18n.T("t_profiles_kind_custom"))
	}
}

func renderModalCheckboxRow(c *ui.Context, p uikit.Palette, key, label string, checked bool) bool {
	btn := ui.ButtonBase(c.Key(key)).FillWidth().Padding(4, 6).Radius(6).
		AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer).Label(label)
	if btn.Hovered() {
		btn.Background(p.Card)
	}
	btn.Children(func() {
		box := ui.Box(c).Size(15, 15).Radius(4).Center().Shrink(0)
		if checked {
			box.Background(p.Accent).Border(1, p.Accent).Children(func() {
				ui.Icon(c, uikit.IconCheck).Size(10, 10).TextColor(p.AccentText)
			})
		} else {
			box.Background(p.Card).Border(1, p.BorderStrong)
		}
		fg := p.TextSecondary
		weight := 500
		if checked {
			fg = p.Text
			weight = 600
		}
		ui.Text(c, label).FontSize(p.FS(11.5)).FontWeight(p.FW(weight)).TextColor(fg).Grow(1)
	})
	return btn.Clicked()
}

func (m *Module) renderConfigProfileModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("cfgprof-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(32).Children(func() {
			if !m.profileModal.Open {
				return
			}
			back := ui.Box(c.Key("cfgprof-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.profileModal.Open = false
			}
			ag, _, hasAgent := m.findAgentByKey(m.profileModal.AgentKey)
			isEdit := strings.TrimSpace(m.profileModal.EditID) != ""
			isUpstream := !isEdit && m.profileModal.Mode == 1
			title := i18n.T("t_profiles_modal_title_save")
			if isEdit {
				title = i18n.T("t_profiles_modal_title_edit")
			} else if isUpstream {
				title = i18n.T("t_profiles_modal_title_add_upstream")
			}
			modalWidth := float32(480)
			if isUpstream {
				modalWidth = 560
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("cfgprof-panel")).Width(m.coreModalWidth(c, modalWidth, 40)).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						if hasAgent {
							uikit.RenderAgentIcon(c, p, ag.Spec.ID, 24)
						}
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
							if hasAgent {
								ui.Text(c, ag.Spec.Name+" · "+ag.Env.Label).FontSize(p.FS(11)).TextColor(p.TextMuted).SingleLine()
							}
						})
						if uikit.RenderIconButton(c, p, "cfgprof-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							m.profileModal.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).FillWidth().MaxHeight(560).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							if !isEdit && hasAgent {
								prevMode := m.profileModal.Mode
								ui.Segmented(c.Key("cfgprof-mode"), &m.profileModal.Mode,
									i18n.T("t_profiles_modal_tab_capture"),
									i18n.T("t_profiles_modal_tab_upstream"),
								)
								if m.profileModal.Mode != prevMode {
									m.profileModal.ErrMsg = ""
									if m.profileModal.Mode == 0 && strings.TrimSpace(m.profileModal.Name) == "" {
										m.profileModal.Name = registry.SuggestProfileName(ag)
									}
								}
							}

							if m.profileModal.ErrMsg != "" {
								ui.Text(c, m.profileModal.ErrMsg).FontSize(p.FS(12)).TextColor(p.Danger)
							}

							if !isEdit && m.profileModal.Mode == 1 && hasAgent {
								presets := registry.PresetsForProtocol(ag.Spec.Protocol)
								uikit.RenderFieldLabel(c, p, i18n.T("t_profiles_modal_presets_label"), "")
								ui.Row(c).Gap(5).Wrap().Children(func() {
									if uikit.RenderToggleChip(c, p, "cfgprof-pre-official", i18n.T("t_profiles_modal_preset_official"), m.profileModal.OfficialDefault) {
										m.profileModal.OfficialDefault = true
										m.profileModal.BaseURL = ""
										m.profileModal.APIKey = ""
										m.profileModal.Name = i18n.T("t_profiles_modal_preset_official")
										m.profileModal.ErrMsg = ""
									}
									gwURL := m.gatewayProxyURLForAgent(ag)
									gwActive := !m.profileModal.OfficialDefault && strings.EqualFold(strings.TrimRight(m.profileModal.BaseURL, "/"), strings.TrimRight(gwURL, "/"))
									if uikit.RenderToggleChip(c, p, "cfgprof-pre-gw", i18n.T("t_profiles_modal_preset_gateway"), gwActive) {
										m.profileModal.OfficialDefault = false
										m.profileModal.BaseURL = gwURL
										m.profileModal.APIKey = m.gatewayClientKey()
										m.profileModal.Name = i18n.T("t_profiles_modal_preset_gateway")
										m.profileModal.ErrMsg = ""
									}
									limit := min(len(presets), 6)
									for _, pre := range presets[:limit] {
										if pre.ID == "agentdeck_gateway" {
											continue
										}
										u := pre.BaseURLs[ag.Spec.Protocol]
										if u == "" {
											continue
										}
										active := !m.profileModal.OfficialDefault && strings.EqualFold(strings.TrimRight(m.profileModal.BaseURL, "/"), strings.TrimRight(u, "/"))
										if uikit.RenderToggleChip(c, p, "cfgprof-pre-"+pre.ID, agentsPresetLabel(pre), active) {
											m.profileModal.OfficialDefault = false
											m.profileModal.BaseURL = u
											m.profileModal.Name = agentsPresetLabel(pre)
											if dm := pre.DefaultModels[ag.Spec.Protocol]; dm != "" {
												m.profileModal.Model = dm
											}
											if fm := pre.FastModels[ag.Spec.Protocol]; fm != "" {
												m.profileModal.FastModel = fm
											}
											if pre.WireAPI != "" {
												m.profileModal.WireAPI = pre.WireAPI
											}
											m.profileModal.ErrMsg = ""
										}
									}
								})

								uikit.RenderFieldLabel(c, p, i18n.T("t_profiles_modal_name_label"), "")
								uikit.RenderStyledInput(c, p, "cfgprof-name", &m.profileModal.Name, i18n.T("t_profiles_modal_name_placeholder"), i18n.T("t_profiles_modal_name_aria"), false)

								uikit.RenderFieldLabel(c, p, i18n.T("t_profiles_modal_baseurl_label"), "")
								prevBase := m.profileModal.BaseURL
								ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
									uikit.RenderStyledInput(c, p, "cfgprof-baseurl", &m.profileModal.BaseURL, i18n.T("t_profiles_modal_baseurl_placeholder"), i18n.T("t_agents_form_base_url_aria"), false)
								})
								if m.profileModal.BaseURL != prevBase && strings.TrimSpace(m.profileModal.BaseURL) != "" {
									m.profileModal.OfficialDefault = false
								}

								ui.Row(c).AlignItems(ui.Center).Children(func() {
									ui.Text(c, i18n.T("t_profiles_modal_apikey_label")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1)
									eyeLbl := i18n.T("t_agents_form_show_key")
									if m.profileModal.ShowAPIKey {
										eyeLbl = i18n.T("t_agents_form_hide_key")
									}
									if uikit.RenderToggleChip(c, p, "cfgprof-toggle-key", eyeLbl, m.profileModal.ShowAPIKey) {
										m.profileModal.ShowAPIKey = !m.profileModal.ShowAPIKey
									}
								})
								ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
									previousKey := m.profileModal.APIKey
									uikit.RenderStyledInput(c, p, "cfgprof-apikey", &m.profileModal.APIKey, i18n.T("t_profiles_modal_apikey_placeholder"), i18n.T("t_agents_form_api_key_aria"), !m.profileModal.ShowAPIKey)
									if ag.Spec.ID == "codex" && previousKey != m.profileModal.APIKey && m.profileModal.APIKey != "" {
										m.profileModal.AuthMode = "api_key"
									}
								})

								if ag.Spec.ID == "codex" {
									uikit.RenderFieldLabel(c, p, i18n.T("t_agents_form_auth_mode"), "")
									ui.Row(c).Gap(6).Wrap().Children(func() {
										for _, choice := range []struct{ mode, key string }{
											{"api_key", "t_agents_form_api_key"},
											{"chatgpt", "t_agents_auth_badge_chatgpt_oauth"},
											{"none", "t_agents_auth_no_credentials"},
										} {
											active := m.profileModal.AuthMode == choice.mode || (choice.mode == "api_key" && m.profileModal.AuthMode == "")
											if uikit.RenderToggleChip(c, p, "cfgprof-auth-"+choice.mode, i18n.T(choice.key), active) {
												m.profileModal.AuthMode = choice.mode
												if choice.mode != "api_key" {
													m.profileModal.APIKey = ""
												}
											}
										}
									})
								}

								m.renderEndpointToolbar(c, p, &m.profileTools, endpointToolTarget{
									Scope:      "profile",
									ContextKey: ag.Key + ":profile",
									Protocol:   ag.Spec.Protocol,
									BaseURL:    &m.profileModal.BaseURL,
									APIKey:     &m.profileModal.APIKey,
									Model:      &m.profileModal.Model,
									FastModel:  &m.profileModal.FastModel,
									Name:       &m.profileModal.Name,
									WireAPI:    &m.profileModal.WireAPI,
									OnURLChanged: func() {
										m.profileModal.OfficialDefault = false
										m.profileModal.ErrMsg = ""
									},
								})

								ui.Row(c).Gap(10).Children(func() {
									ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_profiles_modal_model_label"), "")
										ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
											uikit.RenderStyledInput(c, p, "cfgprof-model", &m.profileModal.Model, i18n.T("t_profiles_modal_model_placeholder"), i18n.T("t_agents_form_model_aria"), false)
										})
									})
									ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_profiles_modal_note_label"), "")
										uikit.RenderStyledInput(c, p, "cfgprof-note", &m.profileModal.Note, i18n.T("t_profiles_modal_note_placeholder"), i18n.T("t_profiles_modal_note_aria"), false)
									})
								})

								ui.Column(c).Gap(6).Padding(8, 10).Radius(8).Background(p.SurfaceSub).Children(func() {
									if renderModalCheckboxRow(c, p, "cfgprof-bak-cur", i18n.T("t_profiles_modal_backup_current"), m.profileModal.BackupCurrent) {
										m.profileModal.BackupCurrent = !m.profileModal.BackupCurrent
									}
									if renderModalCheckboxRow(c, p, "cfgprof-apply-now", i18n.T("t_profiles_modal_apply_now"), m.profileModal.ApplyNow) {
										m.profileModal.ApplyNow = !m.profileModal.ApplyNow
									}
								})
							} else {
								uikit.RenderFieldLabel(c, p, i18n.T("t_profiles_modal_name_label"), "")
								uikit.RenderStyledInput(c, p, "cfgprof-name", &m.profileModal.Name, i18n.T("t_profiles_modal_name_placeholder"), i18n.T("t_profiles_modal_name_aria"), false)

								ui.Row(c).Gap(5).Wrap().Children(func() {
									for _, qk := range []string{
										"t_profiles_modal_quick_official",
										"t_profiles_modal_quick_company",
										"t_profiles_modal_quick_personal",
										"t_profiles_modal_quick_gateway",
									} {
										lbl := i18n.T(qk)
										if uikit.RenderToggleChip(c, p, "cfgprof-q-"+qk, lbl, strings.TrimSpace(m.profileModal.Name) == lbl) {
											m.profileModal.Name = lbl
											m.profileModal.ErrMsg = ""
										}
									}
								})

								uikit.RenderFieldLabel(c, p, i18n.T("t_profiles_modal_note_label"), "")
								uikit.RenderStyledInput(c, p, "cfgprof-note", &m.profileModal.Note, i18n.T("t_profiles_modal_note_placeholder"), i18n.T("t_profiles_modal_note_aria"), false)

								if !isEdit && hasAgent {
									targets := registry.ProfileTargetFiles(ag)
									if len(targets) > 0 {
										ui.Column(c).Gap(5).Padding(8, 10).Radius(8).Background(p.SurfaceSub).Children(func() {
											ui.Text(c, i18n.T("t_profiles_modal_files_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
											for _, f := range targets {
												exists := f.Exists
												if m.isDemo() {
													_, exists = m.demoFiles[f.AbsPath]
												}
												ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
													ui.Text(c, filepath.Base(f.AbsPath)).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
													if exists {
														uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_profiles_modal_file_exists"))
													} else {
														uikit.RenderTinyTag(c, p, p.Card, p.TextMuted, i18n.T("t_profiles_modal_file_missing"))
													}
												})
											}
										})
									}
								}
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Background(p.Card).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "cfgprof-cancel", nil, i18n.T("t_modals_action_cancel"), false) {
							m.profileModal.Open = false
						}
						saveBtnLbl := i18n.T("t_profiles_modal_save")
						if isUpstream && m.profileModal.ApplyNow {
							saveBtnLbl = i18n.T("t_profiles_modal_save_and_switch")
						}
						if uikit.RenderPrimaryAction(c, p, "cfgprof-save", uikit.IconCheck, saveBtnLbl) {
							m.submitConfigProfileModal()
						}
					})
				})
			})
		})
	})
}
