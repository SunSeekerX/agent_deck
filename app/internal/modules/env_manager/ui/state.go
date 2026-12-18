package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/kit/i18n"
	envmgr "agent_deck/internal/modules/env_manager"
)

// envVarModalState 管理新增/编辑 Windows 环境变量的模态弹窗状态
type envVarModalState struct {
	Open      bool
	OpenSeq   uint64
	IsEdit    bool
	OrigScope envmgr.EnvVarScope
	OrigName  string
	Scope     envmgr.EnvVarScope
	Name      string
	Value     string
	RegType   string // REG_SZ | REG_EXPAND_SZ
	ErrMsg    string
}

// envMgrUIState 承载多版本管理、在线下载安装、Windows/WSL 环境变量、生态缓存清理、项目版本绑定、工具商店与全局包状态
type envMgrUIState struct {
	SelectedRuntimeID string
	VersionsSubTab    int                               // 0=已安装版本, 1=下载与安装新版本, 2=自定义本地 SDK 扫描目录, 3=全局包管理
	RemoteVersions    map[string][]envmgr.RemoteVersion // key: envID + ":" + runtimeID
	RemoteLoading     map[string]bool
	RemoteAutoTried   map[string]bool
	RemoteProgress    map[string]envmgr.RemoteFetchProgress
	RemoteCancel      map[string]context.CancelFunc
	RemoteFilter      string // all | lts
	CustomInstallVer  string
	DownloadActive    bool
	DownloadProgress  envmgr.DownloadProgress
	DownloadCancel    context.CancelFunc

	Busy      bool
	BusyLabel string

	VarSubTab       int    // 0=PATH, 1=Vars, 2=Shadows, 3=Snapshots
	PathScopeFilter string // all | user | machine | issues
	VarScopeFilter  string // all | user | machine
	PathSelected    map[string]bool
	VarSelected     map[string]bool
	RevealedSecrets map[string]bool
	NewPathDraft    string
	NewPathScope    envmgr.EnvVarScope
	ScanDirDraft    string
	Snapshots       []envmgr.EnvSnapshotSummary
	VarModal        envVarModalState
	EcoMirrorDrafts map[string]string

	// 页签 5：生态缓存空间统计清理 + 项目级版本绑定 + WSL2 治理
	CacheProjectSubTab int // 0=Caches, 1=Project Pins, 2=WSL2 Governor
	CacheReports       map[string]envmgr.EcoCacheReport
	CacheScanning      map[string]bool
	CacheCleaningID    string
	CacheBatchCleaning bool
	ProjectDirDraft    string
	ProjectPin         *envmgr.ProjectPinInspection
	ProjectPinErr      string
	PinSelected        map[string]bool
	PinVerDrafts       map[string]string

	// 页签 6：全能开发者工具商店
	StoreReports      map[string]envmgr.DevStoreReport
	StoreScanning     map[string]bool
	StoreCheckingUpd  map[string]bool
	StoreUpdCancel    map[string]context.CancelFunc
	StoreUpdElapsedMs map[string]int64
	StoreUpdCmd       map[string]string
	StoreCategory     string // all | runtime | pkg_build | ...
	StoreBundleID     string // "" | web_fullstack | go_cloud | ...
	StoreStatusFilter string // all | installed | missing | updatable

	// 多版本 -> 全局包管理子视图（VersionsSubTab == 3）
	GlobalPkgMgrByRT          map[string]string
	GlobalPkgReports          map[string]envmgr.GlobalPackagesReport // key: envID + ":" + managerID
	GlobalPkgLoading          map[string]bool
	GlobalPkgCheckingUpd      map[string]bool
	GlobalPkgUpdCancel        map[string]context.CancelFunc
	GlobalPkgUpdSeq           map[string]uint64
	GlobalPkgUpdElapsedMs     map[string]int64
	GlobalPkgUpdCmd           map[string]string
	GlobalPkgSelected         map[string]bool                                // key: envID + ":" + managerID + ":" + pkgName
	GlobalPkgTargetVer        map[string]string                              // key: envID + ":" + managerID + ":" + pkgName
	GlobalPkgVerOpts          map[string][]envmgr.GlobalPackageVersionOption // key: envID + ":" + managerID + ":" + pkgName
	GlobalPkgVerLoading       map[string]bool
	GlobalPkgVerExpanded      string
	GlobalPkgInstallDraft     string
	GlobalPkgFilter           string // all | outdated
	GlobalPkgAutoCheckPending map[string]bool
	GlobalPkgAutoCheckNotify  map[string]bool
}

func newEnvMgrUIState() envMgrUIState {
	return envMgrUIState{
		SelectedRuntimeID: "node",
		VersionsSubTab:    0,
		RemoteVersions:    map[string][]envmgr.RemoteVersion{},
		RemoteLoading:     map[string]bool{},
		RemoteAutoTried:   map[string]bool{},
		RemoteProgress:    map[string]envmgr.RemoteFetchProgress{},
		RemoteCancel:      map[string]context.CancelFunc{},
		RemoteFilter:      "all",
		PathScopeFilter:   "all",
		VarScopeFilter:    "all",
		PathSelected:      map[string]bool{},
		VarSelected:       map[string]bool{},
		RevealedSecrets:   map[string]bool{},
		NewPathScope:      envmgr.ScopeUser,
		EcoMirrorDrafts:   map[string]string{},
		CacheReports:      map[string]envmgr.EcoCacheReport{},
		CacheScanning:     map[string]bool{},
		PinSelected: map[string]bool{
			"nvmrc":          true,
			"python_version": true,
			"tool_versions":  false,
			"mise_toml":      false,
		},
		PinVerDrafts:              map[string]string{},
		StoreReports:              map[string]envmgr.DevStoreReport{},
		StoreScanning:             map[string]bool{},
		StoreCheckingUpd:          map[string]bool{},
		StoreUpdCancel:            map[string]context.CancelFunc{},
		StoreUpdElapsedMs:         map[string]int64{},
		StoreUpdCmd:               map[string]string{},
		StoreCategory:             "all",
		StoreStatusFilter:         "all",
		GlobalPkgMgrByRT:          map[string]string{},
		GlobalPkgReports:          map[string]envmgr.GlobalPackagesReport{},
		GlobalPkgLoading:          map[string]bool{},
		GlobalPkgCheckingUpd:      map[string]bool{},
		GlobalPkgUpdCancel:        map[string]context.CancelFunc{},
		GlobalPkgUpdSeq:           map[string]uint64{},
		GlobalPkgUpdElapsedMs:     map[string]int64{},
		GlobalPkgUpdCmd:           map[string]string{},
		GlobalPkgSelected:         map[string]bool{},
		GlobalPkgTargetVer:        map[string]string{},
		GlobalPkgVerOpts:          map[string][]envmgr.GlobalPackageVersionOption{},
		GlobalPkgVerLoading:       map[string]bool{},
		GlobalPkgFilter:           "all",
		GlobalPkgAutoCheckPending: map[string]bool{},
		GlobalPkgAutoCheckNotify:  map[string]bool{},
	}
}

func envRemoteCacheKey(envID, runtimeID string) string {
	return envID + ":" + runtimeID
}

// --- 环境选择与扫描控制器 ---

func (m *Module) localEnvsForTools() []envscan.Environment {
	if m.host == nil {
		return nil
	}
	envs := m.host.Environments()
	out := make([]envscan.Environment, 0, len(envs))
	for _, e := range envs {
		if e.Kind == envscan.KindSSH {
			continue
		}
		out = append(out, e)
	}
	return out
}

func (m *Module) selectedEnvForTools() (envscan.Environment, bool) {
	locals := m.localEnvsForTools()
	if len(locals) == 0 {
		return envscan.Environment{}, false
	}
	if m.selectedEnvID != "" {
		for _, e := range locals {
			if e.ID == m.selectedEnvID {
				return e, true
			}
		}
	}
	m.selectedEnvID = locals[0].ID
	return locals[0], true
}

func (m *Module) currentEnvReport() (*envmgr.EnvReport, bool) {
	env, ok := m.selectedEnvForTools()
	if !ok {
		return nil, false
	}
	rep, exists := m.reports[env.ID]
	if !exists {
		return nil, false
	}
	return &rep, true
}

func (m *Module) ensureSelectedEnvScanned() {
	if m.isDemo() {
		return
	}
	env, ok := m.selectedEnvForTools()
	if !ok {
		return
	}
	if _, exists := m.reports[env.ID]; exists {
		return
	}
	if m.scanning[env.ID] {
		return
	}
	m.ScanEnvAsync(env, false)
}

// ScanSelectedEnvAsync 重新扫描当前选中的运行环境（Windows 或指定 WSL）
func (m *Module) ScanSelectedEnvAsync(notify bool) {
	if m.isDemo() {
		if notify {
			m.toast(i18n.T("t_env_toast_demo_mode"), i18n.T("t_env_toast_demo_scan_desc"), "info")
		}
		return
	}
	env, ok := m.selectedEnvForTools()
	if !ok {
		if notify {
			m.toast(i18n.T("t_env_toast_no_env_title"), i18n.T("t_env_toast_no_env_desc"), "warning")
		}
		return
	}
	m.ScanEnvAsync(env, notify)
}

// ScanEnvAsync 在后台 goroutine 扫描指定环境的运行时、包管理器、Agent CLI、代理与 PATH
func (m *Module) ScanEnvAsync(env envscan.Environment, notify bool) {
	if m.isDemo() || env.ID == "" {
		return
	}
	if m.scanning[env.ID] {
		return
	}
	m.scanning[env.ID] = true
	gen := m.nextEnvRefreshGen(env.ID)

	extraDirs := append([]string(nil), m.cfg().EnvScanDirs...)
	go func(target envscan.Environment, reqGen uint64) {
		envmgr.InvalidateToolVersionCache()
		ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
		defer cancel()
		rep := scanEnvWithOptsFn(ctx, target, envmgr.ScanOptions{
			ExtraScanDirs: extraDirs,
		})
		m.updateUI(func() {
			m.scanning[target.ID] = false
			if m.envRefreshGen[target.ID] != reqGen {
				// 扫描期间已发生更新的环境变量变更或快速刷新：保留最新的 WinEnv/Shadows/PathEntries，防止旧扫描回写
				if existing, ok := m.reports[target.ID]; ok {
					rep.WinEnv = existing.WinEnv
					rep.Shadows = existing.Shadows
					rep.PathEntries = existing.PathEntries
				}
			}
			m.reports[target.ID] = rep
			if target.ID == m.selectedEnvID {
				m.pruneEnvSelection(rep.WinEnv)
			}
			m.refreshEnvSnapshots()
			if m.proxyDraft == "" && rep.Proxy.EffectiveProxy != "" {
				m.proxyDraft = rep.Proxy.EffectiveProxy
			}
			if m.npmRegDraft == "" && rep.NpmRegistry != "" {
				m.npmRegDraft = rep.NpmRegistry
			}
			if notify {
				if rep.ScanError != "" {
					m.toast(i18n.T("t_env_toast_scan_warn"), rep.ScanError, "warning")
				} else {
					ready, total := countReadyTools(rep.Tools)
					m.toast(i18n.T("t_env_toast_scan_done"), i18n.Tf("t_env_toast_scan_done_desc", i18n.Args{
						"env":   target.Label,
						"ready": ready,
						"total": total,
						"ms":    rep.ElapsedMs,
					}), "success")
				}
			}
		})
	}(env, gen)
}

func (m *Module) isLoading() bool {
	if m.ws.Busy || m.ws.DownloadActive || m.ws.CacheBatchCleaning || m.doctor.Busy || m.doctor.Fixing || m.wsl.Loading || m.wsl.Saving {
		return true
	}
	for _, v := range m.scanning {
		if v {
			return true
		}
	}
	for _, v := range m.ws.CacheScanning {
		if v {
			return true
		}
	}
	for _, v := range m.ws.RemoteLoading {
		if v {
			return true
		}
	}
	for _, v := range m.ws.StoreScanning {
		if v {
			return true
		}
	}
	for _, v := range m.ws.StoreCheckingUpd {
		if v {
			return true
		}
	}
	for _, v := range m.ws.GlobalPkgLoading {
		if v {
			return true
		}
	}
	for _, v := range m.ws.GlobalPkgCheckingUpd {
		if v {
			return true
		}
	}
	return false
}

func (m *Module) moduleBadge() string {
	rep, ok := m.currentEnvReport()
	if !ok {
		return ""
	}
	ready, total := countReadyTools(rep.Tools)
	if total == 0 {
		return ""
	}
	return fmt.Sprintf("%d/%d", ready, total)
}

func countReadyTools(tools []envmgr.ToolInfo) (ready, total int) {
	for _, t := range tools {
		total++
		if t.Installed && t.InPath {
			ready++
		}
	}
	return ready, total
}

func (m *Module) recordEnvChangeLog(actionCode, actionLabel, targetPath, snapshotPath, summary string) {
	if m.isDemo() || m.dataDir() == "" {
		return
	}
	entries := []appcfg.RollbackFileEntry{}
	if snapshotPath != "" {
		entries = append(entries, appcfg.RollbackFileEntry{
			TargetPath:    targetPath,
			SnapshotPath:  snapshotPath,
			ExistedBefore: true,
			Kind:          envmgr.EnvSnapshotKind,
		})
	}
	rec, _ := appcfg.AppendChangeLog(m.dataDir(), appcfg.ChangeRecord{
		Category:     "env",
		Action:       actionLabel,
		ActionCode:   actionCode,
		AgentID:      "system_env",
		AgentName:    i18n.T("t_env_changelog_agent_name"),
		EnvID:        "windows",
		EnvLabel:     i18n.T("t_env_changelog_env_windows"),
		TargetPath:   targetPath,
		SnapshotPath: snapshotPath,
		Summary:      summary,
		Files:        entries,
		CanRollback:  len(entries) > 0,
	})
	if rec.ID != "" {
		m.updateUI(func() {
			if m.host != nil {
				m.host.RecordChange(rec)
			}
		})
	}
}

func (m *Module) refreshEnvSnapshots() {
	if m.isDemo() || m.snapDir() == "" {
		return
	}
	m.ws.Snapshots = envmgr.ListEnvSnapshots(m.snapDir())
}

// RefreshWindowsEnvNowAsync 立即广播 WM_SETTINGCHANGE 并热同步当前进程环境变量块
func (m *Module) RefreshWindowsEnvNowAsync() {
	if m.isDemo() {
		m.toast(i18n.T("t_env_toast_env_refreshed_title"), i18n.T("t_env_toast_demo_env_refreshed"), "success")
		return
	}
	if m.ws.Busy {
		return
	}
	m.ws.Busy = true
	m.ws.BusyLabel = i18n.T("t_env_busy_refreshing_env")
	go func() {
		synced := envmgr.RefreshWindowsEnvironment()
		m.updateUI(func() {
			m.ws.Busy = false
			m.ws.BusyLabel = ""
			m.toast(
				i18n.T("t_env_toast_env_refreshed_title"),
				i18n.Tf("t_env_toast_env_refreshed_desc", i18n.Args{"count": synced}),
				"success",
			)
			m.ScanSelectedEnvAsync(false)
		})
	}()
}

// RequestAppendUserPath 弹出明确确认框，在用户确认后备份并写入 Windows 用户 PATH
func (m *Module) RequestAppendUserPath(dir, label string) {
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_env_confirm_path_title"),
		Message:      i18n.Tf("t_env_confirm_path_msg", i18n.Args{"label": label, "dir": dir}),
		ConfirmLabel: i18n.T("t_env_confirm_path_btn"),
		Danger:       false,
		OnConfirm: func() {
			m.appendWindowsUserPathAsync(dir, label)
		},
	})
}

func (m *Module) appendWindowsUserPathAsync(dir, label string) {
	if m.isDemo() {
		if rep, ok := m.reports["windows"]; ok {
			for i := range rep.PathDiags {
				if strings.EqualFold(rep.PathDiags[i].Dir, dir) {
					rep.PathDiags[i].InPath = true
					rep.PathDiags[i].CanAutoFix = false
				}
			}
			rep.PathEntries = append(rep.PathEntries, dir)
			m.reports["windows"] = rep
		}
		m.toast(i18n.T("t_env_toast_demo_path_title"), i18n.Tf("t_env_toast_demo_path_desc", i18n.Args{"dir": dir}), "success")
		return
	}

	snapDir := m.snapDir()
	dataDir := m.dataDir()
	go func() {
		res, err := envmgr.AppendUserPathWithBackup(dir, snapDir)
		var savedRec *appcfg.ChangeRecord
		if err == nil && res.Changed && dataDir != "" {
			rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:     "config",
				Action:       i18n.T("t_history_action_env_path_append"),
				ActionCode:   "env_path_append",
				AgentID:      "system_env",
				AgentName:    i18n.T("t_env_changelog_agent_name"),
				EnvID:        "windows",
				EnvLabel:     i18n.T("t_env_changelog_env_windows"),
				TargetPath:   `HKCU\Environment\Path`,
				SnapshotPath: res.BackupPath,
				Summary:      i18n.Tf("t_env_changelog_path_summary", i18n.Args{"label": label, "dir": res.Dir}),
				AddedLines:   1,
			})
			if rec.ID != "" {
				savedRec = &rec
			}
		}
		m.updateUI(func() {
			if savedRec != nil && m.host != nil {
				m.host.RecordChange(*savedRec)
			}
			if err != nil {
				m.toast(i18n.T("t_env_toast_path_failed"), i18n.FormatError(err), "error")
				return
			}
			if !res.Changed {
				m.toast(i18n.T("t_env_toast_path_unchanged_title"), i18n.Tf("t_env_toast_path_unchanged_desc", i18n.Args{"dir": dir}), "info")
				return
			}
			m.toast(i18n.T("t_env_toast_path_done_title"), i18n.Tf("t_env_toast_path_done_desc", i18n.Args{"dir": res.Dir}), "success")
			m.ScanSelectedEnvAsync(false)
		})
	}()
}

// SwitchNpmRegistryAsync 为当前目标环境切换 npm 镜像源并立即刷新报告
func (m *Module) SwitchNpmRegistryAsync(env envscan.Environment, registryURL, presetName string) {
	u := strings.TrimSpace(registryURL)
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		m.toast(i18n.T("t_env_toast_mirror_invalid_title"), i18n.T("t_env_toast_mirror_invalid_desc"), "warning")
		return
	}
	if m.isDemo() {
		if rep, ok := m.reports[env.ID]; ok {
			rep.NpmRegistry = u
			m.reports[env.ID] = rep
		}
		m.npmRegDraft = u
		m.toast(i18n.T("t_env_toast_demo_mirror_title"), fmt.Sprintf("%s -> %s", firstNonEmpty(presetName, i18n.T("t_env_mirror_custom_name")), u), "success")
		return
	}

	go func(target envscan.Environment) {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		err := envmgr.SetNpmRegistry(ctx, target, u)
		m.updateUI(func() {
			if err != nil {
				m.toast(i18n.T("t_env_toast_mirror_failed"), i18n.FormatError(err), "error")
				return
			}
			if rep, ok := m.reports[target.ID]; ok {
				rep.NpmRegistry = u
				m.reports[target.ID] = rep
			}
			m.npmRegDraft = u
			m.toast(i18n.T("t_env_toast_mirror_done"), i18n.Tf("t_env_toast_mirror_done_desc", i18n.Args{"env": target.Label, "url": u}), "success")
		})
	}(env)
}

// --- 多版本运行时与在线下载安装控制器 ---

// EnsureRemoteVersionsAutoLoaded 首次选中支持远程版本的语言时自动后台拉取一次官方/LTS 列表
func (m *Module) EnsureRemoteVersionsAutoLoaded(curEnv envscan.Environment, group envmgr.RuntimeGroup) {
	if !group.SupportsRemote || curEnv.ID == "" || group.ID == "" {
		return
	}
	rk := envRemoteCacheKey(curEnv.ID, group.ID)
	if m.ws.RemoteAutoTried[rk] || m.ws.RemoteLoading[rk] || len(m.ws.RemoteVersions[rk]) > 0 {
		return
	}
	m.ws.RemoteAutoTried[rk] = true
	m.fetchRemoteVersionsInternal(curEnv, group, false)
}

// FetchRemoteVersionsAsync 异步拉取指定开发语言的可下载官方/原生管理器版本列表
func (m *Module) FetchRemoteVersionsAsync(group envmgr.RuntimeGroup) {
	curEnv, ok := m.selectedEnvForTools()
	if !ok {
		return
	}
	m.fetchRemoteVersionsInternal(curEnv, group, true)
}

// CancelRemoteFetch 取消指定运行时正在进行的远程版本清单拉取
func (m *Module) CancelRemoteFetch(curEnv envscan.Environment, runtimeID string) {
	rk := envRemoteCacheKey(curEnv.ID, runtimeID)
	if cancel := m.ws.RemoteCancel[rk]; cancel != nil {
		cancel()
	}
}

func (m *Module) fetchRemoteVersionsInternal(curEnv envscan.Environment, group envmgr.RuntimeGroup, notify bool) {
	if group.ID == "" || curEnv.ID == "" {
		return
	}
	rk := envRemoteCacheKey(curEnv.ID, group.ID)
	if m.ws.RemoteLoading[rk] {
		return
	}
	if m.isDemo() {
		list := buildDemoRemoteVersions(group.ID)
		m.ws.RemoteVersions[rk] = list
		m.ws.RemoteProgress[rk] = buildDemoRemoteFetchProgress(group.ID, len(list))
		if notify {
			m.toast(i18n.T("t_env_toast_remote_loaded_title"), i18n.Tf("t_env_toast_remote_loaded_desc", i18n.Args{"name": group.Name, "count": len(list)}), "info")
		}
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	m.ws.RemoteLoading[rk] = true
	m.ws.RemoteCancel[rk] = cancel
	m.ws.RemoteProgress[rk] = envmgr.RemoteFetchProgress{
		RuntimeID: group.ID,
		Active:    true,
		Command:   defaultRemoteFetchHint(curEnv, group),
	}
	started := time.Now()

	go func(env envscan.Environment, g envmgr.RuntimeGroup, cacheKey string) {
		defer cancel()
		stopTick := make(chan struct{})
		go func() {
			tk := time.NewTicker(250 * time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-stopTick:
					return
				case <-ctx.Done():
					return
				case <-tk.C:
					elapsed := time.Since(started).Milliseconds()
					m.updateUI(func() {
						if m.ws.RemoteLoading[cacheKey] {
							pr := m.ws.RemoteProgress[cacheKey]
							pr.ElapsedMs = elapsed
							m.ws.RemoteProgress[cacheKey] = pr
						}
					})
				}
			}
		}()

		onProg := func(pr envmgr.RemoteFetchProgress) {
			m.updateUI(func() {
				m.ws.RemoteProgress[cacheKey] = pr
			})
		}

		var list []envmgr.RemoteVersion
		var err error
		if env.Kind == envscan.KindWSL {
			list, err = envmgr.FetchWSLRemoteVersionsWithProgress(ctx, env, g.ID, g.Versions, g.Manager, onProg)
		} else {
			list, err = envmgr.FetchRemoteVersionsWithProgress(ctx, g.ID, g.Versions, g.Manager, onProg)
		}
		close(stopTick)

		m.updateUI(func() {
			m.ws.RemoteLoading[cacheKey] = false
			delete(m.ws.RemoteCancel, cacheKey)
			pr := m.ws.RemoteProgress[cacheKey]
			pr.Active = false
			pr.ElapsedMs = time.Since(started).Milliseconds()
			pr.ResultCnt = len(list)
			m.ws.RemoteProgress[cacheKey] = pr
			if len(list) > 0 || ctx.Err() == nil {
				m.ws.RemoteVersions[cacheKey] = list
			}
			if !notify || ctx.Err() == context.Canceled {
				return
			}
			if err != nil && len(list) == 0 {
				m.toast(i18n.T("t_env_toast_remote_failed"), i18n.FormatError(err), "warning")
			} else if err != nil {
				m.toast(i18n.T("t_env_toast_remote_fallback"), i18n.Tf("t_env_toast_remote_loaded_desc", i18n.Args{"name": g.Name, "count": len(list)}), "info")
			} else {
				m.toast(i18n.T("t_env_toast_remote_loaded_title"), i18n.Tf("t_env_toast_remote_loaded_desc", i18n.Args{"name": g.Name, "count": len(list)}), "success")
			}
		})
	}(curEnv, group, rk)
}

func defaultRemoteFetchHint(env envscan.Environment, g envmgr.RuntimeGroup) string {
	mgr := strings.ToLower(g.Manager)
	switch g.ID {
	case "node":
		if env.Kind == envscan.KindWindows && strings.Contains(mgr, "nvm") {
			return "nvm ls available  +  GET index.json"
		}
		return "GET nodejs.org / npmmirror index.json"
	case "python":
		if strings.Contains(mgr, "uv") {
			return "uv python list"
		}
		return "python release catalog"
	case "go":
		return "GET go.dev / golang.google.cn/dl/?mode=json"
	case "java":
		return "GET https://api.adoptium.net/v3/info/available_releases"
	case "rust":
		return "rustup toolchain channels"
	default:
		return g.Name + " release catalog"
	}
}

// RequestSwitchRuntimeVersion 弹出确认提示并切换指定语言运行时版本
func (m *Module) RequestSwitchRuntimeVersion(group envmgr.RuntimeGroup, rv envmgr.RuntimeVersion) {
	if rv.Active {
		return
	}
	msgKey := "t_env_confirm_switch_ver_msg"
	if rv.NeedsAdmin {
		msgKey = "t_env_confirm_switch_ver_admin_msg"
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_env_confirm_switch_ver_title", i18n.Args{"name": group.Name, "version": rv.Version}),
		Message: i18n.Tf(msgKey, i18n.Args{
			"name":  group.Name,
			"label": rv.Label,
			"path":  rv.RootDir,
			"hint":  rv.SwitchHint,
		}),
		ConfirmLabel: i18n.T("t_env_confirm_switch_ver_btn"),
		Danger:       false,
		OnConfirm: func() {
			m.switchRuntimeVersionAsync(group, rv)
		},
	})
}

func (m *Module) switchRuntimeVersionAsync(group envmgr.RuntimeGroup, rv envmgr.RuntimeVersion) {
	if m.isDemo() {
		if rep, ok := m.reports[m.selectedEnvID]; ok {
			for gi := range rep.RuntimeGroups {
				if rep.RuntimeGroups[gi].ID != group.ID {
					continue
				}
				for vi := range rep.RuntimeGroups[gi].Versions {
					match := rep.RuntimeGroups[gi].Versions[vi].ID == rv.ID
					rep.RuntimeGroups[gi].Versions[vi].Active = match
					if match {
						rep.RuntimeGroups[gi].ActiveVersion = rv.Version
						rep.RuntimeGroups[gi].ActivePath = rv.Executable
					}
				}
			}
			m.reports[m.selectedEnvID] = rep
		}
		m.toast(i18n.T("t_env_toast_switch_done_title"), i18n.Tf("t_env_toast_switch_done_desc", i18n.Args{"name": group.Name, "version": rv.Version}), "success")
		return
	}
	if m.ws.Busy {
		return
	}
	curEnv, ok := m.selectedEnvForTools()
	if !ok {
		return
	}
	m.ws.Busy = true
	m.ws.BusyLabel = i18n.Tf("t_env_busy_switching_ver", i18n.Args{"name": group.Name, "version": rv.Version})
	snapDir := m.snapDir()

	go func(targetEnv envscan.Environment) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var res envmgr.EnvMutationResult
		var err error
		if targetEnv.Kind == envscan.KindWSL {
			res, err = envmgr.SwitchWSLRuntimeVersion(ctx, targetEnv, rv)
		} else {
			res, err = envmgr.SwitchRuntimeVersion(ctx, rv, snapDir)
		}
		if err == nil && res.Changed && res.BackupPath != "" {
			m.recordEnvChangeLog("env_switch_version", i18n.T("t_env_changelog_switch_action"), res.TargetPath, res.BackupPath, res.Summary)
		}
		m.updateUI(func() {
			m.ws.Busy = false
			m.ws.BusyLabel = ""
			if err != nil {
				m.toast(i18n.T("t_env_toast_switch_failed"), i18n.FormatError(err), "error")
				return
			}
			m.refreshEnvSnapshots()
			m.toast(i18n.T("t_env_toast_switch_done_title"), i18n.Tf("t_env_toast_switch_done_desc", i18n.Args{"name": group.Name, "version": rv.Version}), "success")
			m.ScanSelectedEnvAsync(false)
		})
	}(curEnv)
}

// InstallRemoteVersion 执行远程版本安装
func (m *Module) InstallRemoteVersion(group envmgr.RuntimeGroup, rv envmgr.RemoteVersion, forceDirect bool, curEnv envscan.Environment) {
	if forceDirect && rv.DownloadURL != "" {
		m.startDirectDownloadAsync(group, rv)
		return
	}
	if rv.InstallMethod == "direct_zip" && rv.DownloadURL != "" && curEnv.Kind == envscan.KindWindows {
		m.startDirectDownloadAsync(group, rv)
		return
	}
	if rv.InstallCmd != "" {
		m.runInstallCommandInTerminal(
			i18n.Tf("t_env_term_install_title", i18n.Args{"name": rv.Label}),
			rv.InstallCmd,
			curEnv,
			false,
		)
	}
}

func (m *Module) startDirectDownloadAsync(_ envmgr.RuntimeGroup, rv envmgr.RemoteVersion) {
	if m.isDemo() {
		m.toast(i18n.T("t_env_toast_download_done_title"), i18n.Tf("t_env_toast_download_done_desc", i18n.Args{"label": rv.Label}), "success")
		return
	}
	if m.ws.DownloadActive {
		m.toast(i18n.T("t_env_toast_download_busy_title"), i18n.T("t_env_toast_download_busy_desc"), "warning")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.ws.DownloadActive = true
	m.ws.DownloadCancel = cancel
	m.ws.DownloadProgress = envmgr.DownloadProgress{
		RuntimeID: rv.RuntimeID,
		Version:   rv.Version,
		Stage:     "downloading",
	}

	go func() {
		defer cancel()
		dir, err := envmgr.DownloadAndExtractRuntime(ctx, rv, func(pr envmgr.DownloadProgress) {
			m.updateUI(func() {
				m.ws.DownloadProgress = pr
			})
		})
		m.updateUI(func() {
			m.ws.DownloadActive = false
			m.ws.DownloadCancel = nil
			if err != nil {
				if ctx.Err() != nil {
					m.toast(i18n.T("t_env_toast_download_cancelled"), rv.Label, "info")
				} else {
					m.toast(i18n.T("t_env_toast_download_failed"), i18n.FormatError(err), "error")
				}
				return
			}
			m.toast(
				i18n.T("t_env_toast_download_done_title"),
				i18n.Tf("t_env_toast_download_done_path", i18n.Args{"label": rv.Label, "dir": dir}),
				"success",
			)
			m.ScanSelectedEnvAsync(false)
		})
	}()
}

// CancelRuntimeDownload 取消正在进行的内置运行时归档下载
func (m *Module) CancelRuntimeDownload() {
	if m.ws.DownloadCancel != nil {
		m.ws.DownloadCancel()
	}
}

// InstallCustomVersionByInput 根据自定义输入框版本号构造安装命令并执行
func (m *Module) InstallCustomVersionByInput(group envmgr.RuntimeGroup, rawVer string, curEnv envscan.Environment) {
	v := strings.TrimSpace(rawVer)
	if v == "" {
		return
	}
	var cmd string
	switch group.ID {
	case "node":
		if strings.Contains(strings.ToLower(group.Manager), "nvm") {
			cmd = "nvm install " + strings.TrimPrefix(v, "v")
		} else {
			cmd = "winget install OpenJS.NodeJS.LTS"
		}
	case "rust":
		cmd = "rustup toolchain install " + v
	case "python":
		if strings.Contains(strings.ToLower(group.Manager), "uv") {
			cmd = "uv python install " + v
		} else {
			cmd = "winget install Python.Python." + v
		}
	case "go":
		ver := strings.TrimPrefix(v, "go")
		if group.ActivePath != "" {
			cmd = fmt.Sprintf("go install golang.org/dl/go%s@latest && go%s download", ver, ver)
		} else {
			m.startDirectDownloadAsync(group, envmgr.RemoteVersion{
				RuntimeID:     "go",
				Version:       ver,
				Label:         "Go " + ver,
				DownloadURL:   fmt.Sprintf("https://go.dev/dl/go%s.windows-amd64.zip", ver),
				InstallMethod: "direct_zip",
			})
			m.ws.CustomInstallVer = ""
			return
		}
	case "java":
		cmd = fmt.Sprintf("winget install EclipseAdoptium.Temurin.%s.JDK", v)
	case "php":
		cmd = "winget install PHP.PHP." + v
	case "dotnet":
		cmd = "winget install Microsoft.DotNet.SDK." + strings.Split(v, ".")[0]
	default:
		return
	}
	m.ws.CustomInstallVer = ""
	m.runInstallCommandInTerminal(i18n.Tf("t_env_term_install_title", i18n.Args{"name": group.Name + " " + v}), cmd, curEnv, false)
}

// RequestUninstallRuntimeVersion 确认并卸载受控的非激活运行时版本
func (m *Module) RequestUninstallRuntimeVersion(_ envmgr.RuntimeGroup, rv envmgr.RuntimeVersion) {
	m.confirm(host.ConfirmSpec{
		Title:        i18n.Tf("t_env_confirm_uninstall_title", i18n.Args{"label": rv.Label}),
		Message:      i18n.Tf("t_env_confirm_uninstall_msg", i18n.Args{"label": rv.Label, "path": rv.RootDir}),
		ConfirmLabel: i18n.T("t_env_confirm_uninstall_btn"),
		Danger:       true,
		OnConfirm: func() {
			m.uninstallRuntimeVersionAsync(rv)
		},
	})
}

func (m *Module) uninstallRuntimeVersionAsync(rv envmgr.RuntimeVersion) {
	if m.isDemo() {
		m.toast(i18n.T("t_env_toast_uninstall_done_title"), rv.Label, "success")
		return
	}
	if m.ws.Busy {
		return
	}
	curEnv, ok := m.selectedEnvForTools()
	if !ok {
		return
	}
	m.ws.Busy = true
	m.ws.BusyLabel = i18n.Tf("t_env_busy_uninstalling_ver", i18n.Args{"label": rv.Label})
	go func(targetEnv envscan.Environment) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var err error
		if targetEnv.Kind == envscan.KindWSL {
			err = envmgr.UninstallWSLRuntimeVersion(ctx, targetEnv, rv)
		} else {
			err = envmgr.UninstallRuntimeVersion(ctx, rv)
		}
		m.updateUI(func() {
			m.ws.Busy = false
			m.ws.BusyLabel = ""
			if err != nil {
				m.toast(i18n.T("t_env_toast_uninstall_failed"), i18n.FormatError(err), "error")
				return
			}
			m.toast(i18n.T("t_env_toast_uninstall_done_title"), rv.Label, "success")
			m.ScanSelectedEnvAsync(false)
		})
	}(curEnv)
}

// --- Windows 环境变量与 PATH 完整操作 ---

// OpenNewEnvVarModal 打开新增 Windows 环境变量模态弹窗
func (m *Module) OpenNewEnvVarModal(scope envmgr.EnvVarScope) {
	if scope != envmgr.ScopeMachine {
		scope = envmgr.ScopeUser
	}
	seq := m.ws.VarModal.OpenSeq + 1
	m.ws.VarModal = envVarModalState{
		Open:    true,
		OpenSeq: seq,
		IsEdit:  false,
		Scope:   scope,
		RegType: "REG_SZ",
	}
	m.modalRev.Bump()
}

// OpenEditEnvVarModal 打开编辑 Windows 环境变量模态弹窗
func (m *Module) OpenEditEnvVarModal(v envmgr.EnvVarEntry) {
	m.relockPrivacy()
	rt := v.RegType
	if rt == "" {
		rt = "REG_SZ"
	}
	seq := m.ws.VarModal.OpenSeq + 1
	m.ws.VarModal = envVarModalState{
		Open:      true,
		OpenSeq:   seq,
		IsEdit:    true,
		OrigScope: v.Scope,
		OrigName:  v.Name,
		Scope:     v.Scope,
		Name:      v.Name,
		Value:     v.Value,
		RegType:   rt,
	}
	m.modalRev.Bump()
}

func (m *Module) commitEnvVarModal() {
	vm := &m.ws.VarModal
	name := strings.TrimSpace(vm.Name)
	if name == "" || strings.ContainsAny(name, "=\x00") {
		vm.ErrMsg = i18n.T("t_env_vars_err_name_required")
		m.modalRev.Bump()
		return
	}
	if strings.EqualFold(name, "Path") {
		vm.ErrMsg = i18n.T("t_env_vars_err_use_path_tab")
		m.modalRev.Bump()
		return
	}
	scope := vm.Scope
	val := vm.Value
	regType := vm.RegType
	isRename := vm.IsEdit && (!strings.EqualFold(vm.OrigName, name) || vm.OrigScope != scope)
	origScope := vm.OrigScope
	origName := vm.OrigName
	vm.Open = false
	m.modalRev.Bump()

	if m.isDemo() {
		if rep, ok := m.reports[m.selectedEnvID]; ok {
			updated := false
			for i := range rep.WinEnv.Vars {
				if rep.WinEnv.Vars[i].Scope == scope && strings.EqualFold(rep.WinEnv.Vars[i].Name, name) {
					rep.WinEnv.Vars[i].Value = val
					rep.WinEnv.Vars[i].Expanded = val
					rep.WinEnv.Vars[i].RegType = regType
					updated = true
					break
				}
			}
			if !updated {
				rep.WinEnv.Vars = append(rep.WinEnv.Vars, envmgr.EnvVarEntry{
					Name:     name,
					Value:    val,
					Expanded: val,
					Scope:    scope,
					RegType:  regType,
					IsSecret: envmgr.IsSensitiveEnvName(name),
				})
			}
			m.reports[m.selectedEnvID] = rep
		}
		m.bodyRev.Bump()
		m.toast(i18n.T("t_env_toast_var_saved_title"), name, "success")
		return
	}

	m.ws.Busy = true
	m.ws.BusyLabel = i18n.Tf("t_env_busy_saving_var", i18n.Args{"name": name})
	m.headerRev.Bump()
	snapDir := m.snapDir()
	go func() {
		changes := []envmgr.EnvVarChange{{
			Scope:   scope,
			Name:    name,
			Value:   val,
			RegType: regType,
		}}
		if isRename && origName != "" {
			changes = append(changes, envmgr.EnvVarChange{
				Scope:  origScope,
				Name:   origName,
				Delete: true,
			})
		}
		res, err := envmgr.ApplyEnvBatchWithBackup(changes, fmt.Sprintf("Set %s env %s", scope, name), snapDir)
		if res.Changed {
			m.recordEnvChangeLog("env_var_set", i18n.T("t_env_changelog_var_set"), res.TargetPath, res.BackupPath, res.Summary)
		}
		m.updateUI(func() {
			m.ws.Busy = false
			m.ws.BusyLabel = ""
			if m.handleEnvMutationError(res, err, "t_env_toast_var_save_failed") {
				return
			}
			m.refreshEnvSnapshots()
			m.toast(i18n.T("t_env_toast_var_saved_title"), i18n.Tf("t_env_toast_var_saved_desc", i18n.Args{"name": name}), "success")
			m.refreshWinEnvStateFastAsync()
		})
	}()
}

// RequestDeleteEnvVar 弹出确认框删除指定作用域的环境变量
func (m *Module) RequestDeleteEnvVar(v envmgr.EnvVarEntry) {
	m.confirm(host.ConfirmSpec{
		Title:        i18n.Tf("t_env_confirm_del_var_title", i18n.Args{"name": v.Name}),
		Message:      i18n.Tf("t_env_confirm_del_var_msg", i18n.Args{"scope": string(v.Scope), "name": v.Name}),
		ConfirmLabel: i18n.T("t_env_confirm_del_var_btn"),
		Danger:       true,
		OnConfirm: func() {
			m.deleteEnvVarAsync(v)
		},
	})
}

func (m *Module) deleteEnvVarAsync(v envmgr.EnvVarEntry) {
	target := envVarDeletionTarget(v)
	if m.isDemo() {
		if rep, ok := m.reports[m.selectedEnvID]; ok {
			if m.handleEnvMutationError(envmgr.EnvMutationResult{}, envmgr.ValidateEnvVarDeletionTargets(rep.WinEnv.Vars, []envmgr.EnvVarChange{target}), "t_env_toast_var_delete_failed") {
				return
			}
			out := make([]envmgr.EnvVarEntry, 0, len(rep.WinEnv.Vars))
			for _, cur := range rep.WinEnv.Vars {
				if cur.Scope == v.Scope && strings.EqualFold(cur.Name, v.Name) {
					continue
				}
				out = append(out, cur)
			}
			rep.WinEnv.Vars = out
			m.reports[m.selectedEnvID] = rep
		}
		m.ClearEnvVarSelection()
		m.toast(i18n.T("t_env_toast_var_deleted_title"), v.Name, "success")
		return
	}
	m.ws.Busy = true
	m.ws.BusyLabel = i18n.Tf("t_env_busy_deleting_var", i18n.Args{"name": v.Name})
	snapDir := m.snapDir()
	go func() {
		res, err := deleteEnvVarWithBackupFn(v.Scope, v.Name, snapDir, target.Expected)
		if res.Changed {
			m.recordEnvChangeLog("env_var_del", i18n.T("t_env_changelog_var_del"), res.TargetPath, res.BackupPath, res.Summary)
		}
		m.updateUI(func() {
			m.ws.Busy = false
			m.ws.BusyLabel = ""
			if m.handleEnvMutationError(res, err, "t_env_toast_var_delete_failed") {
				return
			}
			m.refreshEnvSnapshots()
			m.ClearEnvVarSelection()
			m.toast(i18n.T("t_env_toast_var_deleted_title"), v.Name, "success")
			m.refreshWinEnvStateFastAsync()
		})
	}()
}

var (
	removePathTargetsWithBackupFn  = envmgr.RemovePathTargetsWithBackup
	deleteEnvVarsBatchWithBackupFn = envmgr.DeleteEnvVarsBatchWithBackup
	updatePathEntriesWithBackupFn  = envmgr.UpdatePathEntriesWithBackup
	deleteEnvVarWithBackupFn       = envmgr.DeleteEnvVarWithBackup
	readWinEnvStateFn              = envmgr.ReadWinEnvState
	scanCommandShadowsFn           = envmgr.ScanCommandShadows
	scanEnvWithOptsFn              = envmgr.ScanEnvironmentWithOptions
)

func (m *Module) nextEnvRefreshGen(envID string) uint64 {
	if m.envRefreshGen == nil {
		m.envRefreshGen = map[string]uint64{}
	}
	m.envRefreshGen[envID]++
	return m.envRefreshGen[envID]
}

type pathItemIdentity struct {
	Key        string
	Occurrence int
	Count      int
}

func (m *Module) handleEnvMutationError(res envmgr.EnvMutationResult, err error, titleKey string) bool {
	if err == nil {
		return false
	}
	m.toast(i18n.T(titleKey), i18n.FormatError(err), "error")
	if res.BackupPath != "" || res.Changed {
		m.refreshEnvSnapshots()
	}
	if res.Changed || errors.Is(err, envmgr.ErrEnvChanged) {
		m.ClearPathSelection()
		m.ClearEnvVarSelection()
		m.refreshWinEnvStateFastAsync()
	}
	return true
}

// refreshWinEnvStateFastAsync 仅毫秒级增量刷新 Windows 环境变量、PATH 健康度与命令遮蔽，
// 避免删除/修改单条环境变量后同步触发耗时的全量运行时与子进程扫描。
func (m *Module) refreshWinEnvStateFastAsync() {
	if m.isDemo() {
		return
	}
	env, ok := m.selectedEnvForTools()
	if !ok || env.Kind == envscan.KindWSL {
		m.ScanSelectedEnvAsync(false)
		return
	}
	envID := env.ID
	reqGen := m.nextEnvRefreshGen(envID)
	go func(gen uint64) {
		winEnv := readWinEnvStateFn()
		shadows := scanCommandShadowsFn(winEnv)
		pathEntries := make([]string, 0, len(winEnv.PathItems))
		seenPath := make(map[string]bool, len(winEnv.PathItems))
		for _, it := range winEnv.PathItems {
			norm := envmgr.NormalizePathKey(it.Expanded)
			if norm == "" || seenPath[norm] {
				continue
			}
			seenPath[norm] = true
			pathEntries = append(pathEntries, it.Expanded)
		}
		m.updateUI(func() {
			// 若已有更新的刷新或全量扫描启动，丢弃过期的旧结果，防止把已删除/刚修改的条目重新覆盖回来
			if m.envRefreshGen[envID] != gen {
				return
			}
			if rep, exists := m.reports[envID]; exists {
				rep.WinEnv = winEnv
				rep.Shadows = shadows
				rep.PathEntries = pathEntries
				rep.ScannedAt = time.Now()
				m.reports[envID] = rep
				if envID == m.selectedEnvID {
					m.pruneEnvSelection(winEnv)
				}
			}
		})
	}(reqGen)
}

func pathSlotKey(scope envmgr.EnvVarScope, index int) string {
	return fmt.Sprintf("%s:%d", scope, index)
}

func buildPathIdentityLookup(allItems []envmgr.PathItem) map[string]pathItemIdentity {
	keys, occs := envmgr.BuildPathItemIdentities(allItems)
	targets := envmgr.BuildPathRemovalTargets(allItems)
	out := make(map[string]pathItemIdentity, len(allItems))
	for i, it := range allItems {
		out[pathSlotKey(it.Scope, it.Index)] = pathItemIdentity{
			Key:        keys[i],
			Occurrence: occs[i],
			Count:      targets[i].Count,
		}
	}
	return out
}

func envVarSelectionKey(v envmgr.EnvVarEntry) string {
	return string(v.Scope) + ":" + strings.ToUpper(strings.TrimSpace(v.Name))
}

func envVarDeletionTarget(v envmgr.EnvVarEntry) envmgr.EnvVarChange {
	kind := v.RegType
	if kind == "" {
		kind = "REG_SZ"
	}
	return envmgr.EnvVarChange{Scope: v.Scope, Name: v.Name, Delete: true,
		Expected: &envmgr.EnvSnapshotVarState{Scope: v.Scope, Name: v.Name, Existed: true, Value: v.Value, RegType: kind}}
}

func (m *Module) pruneEnvSelection(winEnv envmgr.WinEnvState) {
	if len(m.ws.PathSelected) > 0 {
		keys, _ := envmgr.BuildPathItemIdentities(winEnv.PathItems)
		valid := make(map[string]bool, len(keys))
		for _, k := range keys {
			valid[k] = true
		}
		for k := range m.ws.PathSelected {
			if !valid[k] {
				delete(m.ws.PathSelected, k)
			}
		}
	}
	if len(m.ws.VarSelected) > 0 {
		valid := make(map[string]bool, len(winEnv.Vars))
		for _, v := range winEnv.Vars {
			valid[envVarSelectionKey(v)] = true
		}
		for k := range m.ws.VarSelected {
			if !valid[k] {
				delete(m.ws.VarSelected, k)
			}
		}
	}
}

// SelectPathItems 勾选指定 PATH 列表中的全部条目或仅勾选失效/重复异常项。
// 当 onlyIssues 为 true 时，会先清空既有选择再仅勾选异常项，绝不保留之前误选的正常目录。
func (m *Module) SelectPathItems(items []envmgr.PathItem, onlyIssues bool) {
	if m.ws.PathSelected == nil {
		m.ws.PathSelected = map[string]bool{}
	}
	if onlyIssues {
		clear(m.ws.PathSelected)
	}
	var idMap map[string]pathItemIdentity
	if rep, ok := m.currentEnvReport(); ok && len(rep.WinEnv.PathItems) > 0 {
		idMap = buildPathIdentityLookup(rep.WinEnv.PathItems)
	} else {
		idMap = buildPathIdentityLookup(items)
	}
	for _, it := range items {
		if onlyIssues && it.Exists && !it.Duplicate {
			continue
		}
		id, ok := idMap[pathSlotKey(it.Scope, it.Index)]
		if !ok {
			continue
		}
		m.ws.PathSelected[id.Key] = true
	}
}

// ClearPathSelection 清空当前 PATH 多选状态
func (m *Module) ClearPathSelection() {
	clear(m.ws.PathSelected)
}

// SelectedPathTargets 返回当前报告中全部处于勾选状态的 PATH 条目及其精确移除身份目标。
func (m *Module) SelectedPathTargets(winEnv envmgr.WinEnvState) ([]envmgr.PathItem, []envmgr.PathRemovalTarget) {
	if len(m.ws.PathSelected) == 0 {
		return nil, nil
	}
	keys, _ := envmgr.BuildPathItemIdentities(winEnv.PathItems)
	allTargets := envmgr.BuildPathRemovalTargets(winEnv.PathItems)
	items := make([]envmgr.PathItem, 0, len(m.ws.PathSelected))
	targets := make([]envmgr.PathRemovalTarget, 0, len(m.ws.PathSelected))
	for i, it := range winEnv.PathItems {
		if m.ws.PathSelected[keys[i]] {
			items = append(items, it)
			allTargets[i].ExpectedRaw = winEnv.UserPathRaw
			if it.Scope == envmgr.ScopeMachine {
				allTargets[i].ExpectedRaw = winEnv.MachinePathRaw
			}
			targets = append(targets, allTargets[i])
		}
	}
	return items, targets
}

// SelectedPathItems 返回当前报告中全部处于勾选状态的 PATH 条目
func (m *Module) SelectedPathItems(winEnv envmgr.WinEnvState) []envmgr.PathItem {
	items, _ := m.SelectedPathTargets(winEnv)
	return items
}

// RequestDeleteSelectedPathItems 弹窗确认后一次性备份并批量移除所有已勾选 PATH 条目（支持跨 User/Machine 作用域）。
// 弹窗阶段仅采集待删条目的稳定身份目标，真正写入时基于最新实时 PATH 重新计算，绝不覆盖确认期间新增或变更的其他目录。
func (m *Module) RequestDeleteSelectedPathItems() {
	rep, ok := m.currentEnvReport()
	if !ok {
		return
	}
	selected, targets := m.SelectedPathTargets(rep.WinEnv)
	if len(selected) == 0 {
		return
	}

	var userTargets, machineTargets []envmgr.PathRemovalTarget
	details := make([]string, 0, len(selected))
	for i, it := range selected {
		if it.Scope == envmgr.ScopeMachine {
			machineTargets = append(machineTargets, targets[i])
		} else {
			userTargets = append(userTargets, targets[i])
		}
		details = append(details, fmt.Sprintf("[%s] %s", it.Scope, it.Raw))
	}

	var scopeParts []string
	if len(userTargets) > 0 {
		scopeParts = append(scopeParts, fmt.Sprintf("%s %d", i18n.T("t_env_vars_scope_user"), len(userTargets)))
	}
	if len(machineTargets) > 0 {
		// 预先校验当前已知的系统 PATH 不至于被清空，提前给出明确提示
		after, removed, err := envmgr.RemovePathTargetsFromRaw(rep.WinEnv.MachinePathRaw, machineTargets)
		if m.handleEnvMutationError(envmgr.EnvMutationResult{}, err, "t_env_toast_path_failed") {
			return
		}
		if len(removed) > 0 && len(after) == 0 {
			m.toast(
				i18n.T("t_env_toast_path_failed"),
				i18n.T("t_err_envmgr_machine_path_empty"),
				"error",
			)
			return
		}
		scopeParts = append(scopeParts, fmt.Sprintf("%s %d", i18n.T("t_env_vars_scope_machine"), len(machineTargets)))
	}

	count := len(selected)
	scopesDesc := strings.Join(scopeParts, " · ")
	summary := fmt.Sprintf("Batch remove %d PATH entries (%s)", count, scopesDesc)
	targetsCopy := append([]envmgr.PathRemovalTarget(nil), targets...)

	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_env_vars_confirm_batch_del_path_title", i18n.Args{"count": count}),
		Message: i18n.Tf("t_env_vars_confirm_batch_del_path_msg", i18n.Args{
			"count":  count,
			"scopes": scopesDesc,
		}),
		Details:      strings.Join(details, "\n"),
		ConfirmLabel: i18n.T("t_env_confirm_del_path_btn"),
		Danger:       true,
		OnConfirm: func() {
			m.deleteSelectedPathItemsAsync(targetsCopy, summary)
		},
	})
}

func (m *Module) deleteSelectedPathItemsAsync(targets []envmgr.PathRemovalTarget, summary string) {
	if len(targets) == 0 {
		return
	}
	if m.isDemo() {
		if rep, ok := m.reports[m.selectedEnvID]; ok {
			var userTargets, machineTargets []envmgr.PathRemovalTarget
			for _, t := range targets {
				if t.Scope == envmgr.ScopeMachine {
					machineTargets = append(machineTargets, t)
				} else {
					userTargets = append(userTargets, t)
				}
			}
			var nextUserRaw, nextMachRaw string
			nextUserRaw = rep.WinEnv.UserPathRaw
			nextMachRaw = rep.WinEnv.MachinePathRaw
			if len(machineTargets) > 0 {
				after, removed, err := envmgr.RemovePathTargetsFromRaw(rep.WinEnv.MachinePathRaw, machineTargets)
				if m.handleEnvMutationError(envmgr.EnvMutationResult{}, err, "t_env_toast_path_failed") {
					return
				}
				if len(removed) > 0 {
					if len(after) == 0 {
						m.toast(i18n.T("t_env_toast_path_failed"), i18n.T("t_err_envmgr_machine_path_empty"), "error")
						return
					}
					nextMachRaw = strings.Join(after, ";")
				}
			}
			if len(userTargets) > 0 {
				after, removed, err := envmgr.RemovePathTargetsFromRaw(rep.WinEnv.UserPathRaw, userTargets)
				if m.handleEnvMutationError(envmgr.EnvMutationResult{}, err, "t_env_toast_path_failed") {
					return
				}
				if len(removed) > 0 {
					nextUserRaw = strings.Join(after, ";")
				}
			}
			rep.WinEnv.UserPathRaw = nextUserRaw
			rep.WinEnv.UserPathLen = len(nextUserRaw)
			rep.WinEnv.MachinePathRaw = nextMachRaw
			rep.WinEnv.MachinePathLen = len(nextMachRaw)
			items, inv, dup := envmgr.BuildPathItems(rep.WinEnv.MachinePathRaw, rep.WinEnv.UserPathRaw, nil, func(p string) bool {
				return !strings.Contains(strings.ToLower(p), "missing")
			})
			rep.WinEnv.PathItems = items
			rep.WinEnv.InvalidPathCnt = inv
			rep.WinEnv.DupPathCnt = dup
			m.reports[m.selectedEnvID] = rep
		}
		m.ClearPathSelection()
		m.toast(i18n.T("t_env_toast_path_updated_title"), summary, "success")
		return
	}
	if m.ws.Busy {
		return
	}
	m.ws.Busy = true
	m.ws.BusyLabel = i18n.T("t_env_busy_updating_path")
	snapDir := m.snapDir()
	go func() {
		res, err := removePathTargetsWithBackupFn(targets, summary, snapDir)
		if res.Changed {
			m.recordEnvChangeLog("env_path_update", i18n.T("t_env_changelog_path_update"), res.TargetPath, res.BackupPath, res.Summary)
		}
		m.updateUI(func() {
			m.ws.Busy = false
			m.ws.BusyLabel = ""
			if m.handleEnvMutationError(res, err, "t_env_toast_path_failed") {
				return
			}
			m.ClearPathSelection()
			m.refreshEnvSnapshots()
			m.toast(i18n.T("t_env_toast_path_updated_title"), summary, "success")
			m.refreshWinEnvStateFastAsync()
		})
	}()
}

// SelectEnvVars 勾选指定环境变量列表中的全部非 Path 条目
func (m *Module) SelectEnvVars(vars []envmgr.EnvVarEntry) {
	if m.ws.VarSelected == nil {
		m.ws.VarSelected = map[string]bool{}
	}
	for _, v := range vars {
		if strings.EqualFold(strings.TrimSpace(v.Name), "Path") {
			continue
		}
		m.ws.VarSelected[envVarSelectionKey(v)] = true
	}
}

// ClearEnvVarSelection 清空当前环境变量多选状态
func (m *Module) ClearEnvVarSelection() {
	clear(m.ws.VarSelected)
}

// SelectedEnvVars 返回当前报告中全部处于勾选状态的环境变量（自动排除 Path）
func (m *Module) SelectedEnvVars(winEnv envmgr.WinEnvState) []envmgr.EnvVarEntry {
	if len(m.ws.VarSelected) == 0 {
		return nil
	}
	out := make([]envmgr.EnvVarEntry, 0, len(m.ws.VarSelected))
	for _, v := range winEnv.Vars {
		if strings.EqualFold(strings.TrimSpace(v.Name), "Path") {
			continue
		}
		if m.ws.VarSelected[envVarSelectionKey(v)] {
			out = append(out, v)
		}
	}
	return out
}

// RequestDeleteSelectedEnvVars 弹窗确认后一次性备份并批量删除所有已勾选的环境变量
func (m *Module) RequestDeleteSelectedEnvVars() {
	rep, ok := m.currentEnvReport()
	if !ok {
		return
	}
	selected := m.SelectedEnvVars(rep.WinEnv)
	if len(selected) == 0 {
		return
	}

	userCnt, machineCnt := 0, 0
	details := make([]string, 0, len(selected))
	targets := make([]envmgr.EnvVarChange, 0, len(selected))
	for _, v := range selected {
		if v.Scope == envmgr.ScopeMachine {
			machineCnt++
		} else {
			userCnt++
		}
		dispVal := v.Value
		if v.IsSecret || envmgr.IsSensitiveEnvName(v.Name) {
			dispVal = envmgr.MaskEnvValue(v.Value)
		}
		details = append(details, fmt.Sprintf("[%s] %s = %s", v.Scope, v.Name, dispVal))
		targets = append(targets, envVarDeletionTarget(v))
	}

	var scopeParts []string
	if userCnt > 0 {
		scopeParts = append(scopeParts, fmt.Sprintf("%s %d", i18n.T("t_env_vars_scope_user"), userCnt))
	}
	if machineCnt > 0 {
		scopeParts = append(scopeParts, fmt.Sprintf("%s %d", i18n.T("t_env_vars_scope_machine"), machineCnt))
	}
	scopesDesc := strings.Join(scopeParts, " · ")

	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_env_vars_confirm_batch_del_vars_title", i18n.Args{"count": len(selected)}),
		Message: i18n.Tf("t_env_vars_confirm_batch_del_vars_msg", i18n.Args{
			"count":  len(selected),
			"scopes": scopesDesc,
		}),
		Details:      strings.Join(details, "\n"),
		ConfirmLabel: i18n.T("t_env_confirm_del_var_btn"),
		Danger:       true,
		OnConfirm: func() {
			m.deleteSelectedEnvVarsAsync(targets)
		},
	})
}

func (m *Module) deleteSelectedEnvVarsAsync(targets []envmgr.EnvVarChange) {
	if len(targets) == 0 {
		return
	}
	if m.isDemo() {
		delSet := make(map[string]bool, len(targets))
		for _, t := range targets {
			delSet[string(t.Scope)+":"+strings.ToUpper(strings.TrimSpace(t.Name))] = true
		}
		if rep, ok := m.reports[m.selectedEnvID]; ok {
			if m.handleEnvMutationError(envmgr.EnvMutationResult{}, envmgr.ValidateEnvVarDeletionTargets(rep.WinEnv.Vars, targets), "t_env_toast_var_delete_failed") {
				return
			}
			out := make([]envmgr.EnvVarEntry, 0, len(rep.WinEnv.Vars))
			for _, cur := range rep.WinEnv.Vars {
				if delSet[envVarSelectionKey(cur)] {
					continue
				}
				out = append(out, cur)
			}
			rep.WinEnv.Vars = out
			m.reports[m.selectedEnvID] = rep
		}
		m.ClearEnvVarSelection()
		m.toast(
			i18n.T("t_env_toast_var_deleted_title"),
			i18n.Tf("t_env_toast_vars_batch_deleted_desc", i18n.Args{"count": len(targets)}),
			"success",
		)
		return
	}
	if m.ws.Busy {
		return
	}
	m.ws.Busy = true
	m.ws.BusyLabel = i18n.Tf("t_env_busy_deleting_vars_batch", i18n.Args{"count": len(targets)})
	snapDir := m.snapDir()
	go func() {
		res, err := deleteEnvVarsBatchWithBackupFn(targets, snapDir)
		if res.Changed {
			m.recordEnvChangeLog("env_var_del", i18n.T("t_env_changelog_var_del"), res.TargetPath, res.BackupPath, res.Summary)
		}
		m.updateUI(func() {
			m.ws.Busy = false
			m.ws.BusyLabel = ""
			if m.handleEnvMutationError(res, err, "t_env_toast_var_delete_failed") {
				return
			}
			m.ClearEnvVarSelection()
			m.refreshEnvSnapshots()
			m.toast(
				i18n.T("t_env_toast_var_deleted_title"),
				i18n.Tf("t_env_toast_vars_batch_deleted_desc", i18n.Args{"count": len(targets)}),
				"success",
			)
			m.refreshWinEnvStateFastAsync()
		})
	}()
}

// AddPathEntryAsync 向指定作用域 PATH 追加一条新目录
func (m *Module) AddPathEntryAsync(scope envmgr.EnvVarScope, rawDir string) {
	dir := strings.TrimSpace(rawDir)
	if dir == "" {
		return
	}
	rep, ok := m.currentEnvReport()
	if !ok {
		return
	}
	raw := rep.WinEnv.UserPathRaw
	if scope == envmgr.ScopeMachine {
		raw = rep.WinEnv.MachinePathRaw
	}
	entries := envmgr.SplitRawPathEntries(raw)
	entries = append(entries, dir)
	m.ws.NewPathDraft = ""
	m.updateScopePathAsync(scope, entries, fmt.Sprintf("Add PATH (%s): %s", scope, dir))
}

// MovePathItemAsync 在所属作用域 PATH 内上移、下移或置顶某条目
func (m *Module) MovePathItemAsync(item envmgr.PathItem, delta int) {
	rep, ok := m.currentEnvReport()
	if !ok {
		return
	}
	raw := rep.WinEnv.UserPathRaw
	if item.Scope == envmgr.ScopeMachine {
		raw = rep.WinEnv.MachinePathRaw
	}
	entries := envmgr.SplitRawPathEntries(raw)
	moved, changed := envmgr.MovePathEntry(entries, item.Index, delta)
	if !changed {
		return
	}
	m.updateScopePathAsync(item.Scope, moved, fmt.Sprintf("Reorder %s PATH: %s", item.Scope, item.Raw))
}

// RequestDeletePathItem 确认后按稳定身份实时重读并删除指定 PATH 条目
func (m *Module) RequestDeletePathItem(item envmgr.PathItem) {
	occ, count := 0, 0
	expectedRaw := ""
	if rep, ok := m.currentEnvReport(); ok {
		expectedRaw = rep.WinEnv.UserPathRaw
		if item.Scope == envmgr.ScopeMachine {
			expectedRaw = rep.WinEnv.MachinePathRaw
		}
		idMap := buildPathIdentityLookup(rep.WinEnv.PathItems)
		if id, found := idMap[pathSlotKey(item.Scope, item.Index)]; found {
			occ = id.Occurrence
			count = id.Count
		}
	}
	target := envmgr.PathRemovalTarget{
		Scope:       item.Scope,
		Raw:         item.Raw,
		Occurrence:  occ,
		Count:       count,
		ExpectedRaw: expectedRaw,
	}
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_env_confirm_del_path_title"),
		Message:      i18n.Tf("t_env_confirm_del_path_msg", i18n.Args{"scope": string(item.Scope), "dir": item.Raw}),
		ConfirmLabel: i18n.T("t_env_confirm_del_path_btn"),
		Danger:       true,
		OnConfirm: func() {
			m.deleteSelectedPathItemsAsync([]envmgr.PathRemovalTarget{target}, fmt.Sprintf("Remove %s PATH: %s", item.Scope, item.Raw))
		},
	})
}

func (m *Module) updateScopePathAsync(scope envmgr.EnvVarScope, entries []string, summary string) {
	if m.isDemo() {
		if rep, ok := m.reports[m.selectedEnvID]; ok {
			joined := strings.Join(entries, ";")
			if scope == envmgr.ScopeMachine {
				rep.WinEnv.MachinePathRaw = joined
				rep.WinEnv.MachinePathLen = len(joined)
			} else {
				rep.WinEnv.UserPathRaw = joined
				rep.WinEnv.UserPathLen = len(joined)
			}
			items, inv, dup := envmgr.BuildPathItems(rep.WinEnv.MachinePathRaw, rep.WinEnv.UserPathRaw, nil, func(p string) bool {
				return !strings.Contains(strings.ToLower(p), "missing")
			})
			rep.WinEnv.PathItems = items
			rep.WinEnv.InvalidPathCnt = inv
			rep.WinEnv.DupPathCnt = dup
			m.reports[m.selectedEnvID] = rep
		}
		m.ClearPathSelection()
		m.toast(i18n.T("t_env_toast_path_updated_title"), summary, "success")
		return
	}
	if m.ws.Busy {
		return
	}
	m.ws.Busy = true
	m.ws.BusyLabel = i18n.T("t_env_busy_updating_path")
	snapDir := m.snapDir()
	go func() {
		res, err := updatePathEntriesWithBackupFn(scope, entries, summary, snapDir)
		if res.Changed {
			m.recordEnvChangeLog("env_path_update", i18n.T("t_env_changelog_path_update"), res.TargetPath, res.BackupPath, res.Summary)
		}
		m.updateUI(func() {
			m.ws.Busy = false
			m.ws.BusyLabel = ""
			if m.handleEnvMutationError(res, err, "t_env_toast_path_failed") {
				return
			}
			m.ClearPathSelection()
			m.refreshEnvSnapshots()
			m.toast(i18n.T("t_env_toast_path_updated_title"), summary, "success")
			m.refreshWinEnvStateFastAsync()
		})
	}()
}

// RequestCleanupPath 预览待移除的失效目录与重复条目，经确认后备份并一键清理
func (m *Module) RequestCleanupPath(scope envmgr.EnvVarScope) {
	rep, ok := m.currentEnvReport()
	if !ok {
		return
	}
	invCnt, dupCnt := 0, 0
	for _, it := range rep.WinEnv.PathItems {
		if it.Scope != scope {
			continue
		}
		if !it.Exists {
			invCnt++
		}
		if it.Duplicate {
			dupCnt++
		}
	}
	if invCnt == 0 && dupCnt == 0 {
		m.toast(i18n.T("t_env_toast_cleanup_none_title"), i18n.T("t_env_toast_cleanup_none_desc"), "info")
		return
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_env_confirm_cleanup_title", i18n.Args{"scope": string(scope)}),
		Message: i18n.Tf("t_env_confirm_cleanup_msg", i18n.Args{
			"scope":   string(scope),
			"invalid": invCnt,
			"dups":    dupCnt,
		}),
		ConfirmLabel: i18n.T("t_env_confirm_cleanup_btn"),
		Danger:       false,
		OnConfirm: func() {
			m.cleanupPathAsync(scope)
		},
	})
}

func (m *Module) cleanupPathAsync(scope envmgr.EnvVarScope) {
	if m.isDemo() {
		if rep, ok := m.reports[m.selectedEnvID]; ok {
			raw := rep.WinEnv.UserPathRaw
			if scope == envmgr.ScopeMachine {
				raw = rep.WinEnv.MachinePathRaw
			}
			plan := envmgr.PlanPathCleanup(scope, raw, nil, func(p string) bool {
				return !strings.Contains(strings.ToLower(p), "missing")
			}, true, true)
			m.updateScopePathAsync(scope, plan.AfterEntries, fmt.Sprintf("Clean %s PATH", scope))
		}
		return
	}
	if m.ws.Busy {
		return
	}
	m.ws.Busy = true
	m.ws.BusyLabel = i18n.T("t_env_busy_cleaning_path")
	snapDir := m.snapDir()
	go func() {
		plan, res, err := envmgr.CleanupPathWithBackup(scope, true, true, snapDir)
		if res.Changed {
			m.recordEnvChangeLog("env_path_cleanup", i18n.T("t_env_changelog_path_cleanup"), res.TargetPath, res.BackupPath, res.Summary)
		}
		m.updateUI(func() {
			m.ws.Busy = false
			m.ws.BusyLabel = ""
			if m.handleEnvMutationError(res, err, "t_env_toast_cleanup_failed") {
				return
			}
			m.ClearPathSelection()
			m.refreshEnvSnapshots()
			m.toast(
				i18n.T("t_env_toast_cleanup_done_title"),
				i18n.Tf("t_env_toast_cleanup_done_desc", i18n.Args{
					"invalid": len(plan.RemovedInvalid),
					"dups":    len(plan.RemovedDups),
				}),
				"success",
			)
			m.refreshWinEnvStateFastAsync()
		})
	}()
}

// RequestRestoreEnvSnapshot 确认后从指定快照回退 Windows 环境变量与 PATH
func (m *Module) RequestRestoreEnvSnapshot(snap envmgr.EnvSnapshotSummary) {
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_env_confirm_restore_snap_title"),
		Message:      i18n.Tf("t_env_confirm_restore_snap_msg", i18n.Args{"summary": snap.Summary, "file": snap.FileName}),
		ConfirmLabel: i18n.T("t_env_confirm_restore_snap_btn"),
		Danger:       false,
		OnConfirm: func() {
			m.restoreEnvSnapshotAsync(snap)
		},
	})
}

func (m *Module) restoreEnvSnapshotAsync(snap envmgr.EnvSnapshotSummary) {
	if m.isDemo() {
		m.toast(i18n.T("t_env_toast_restore_done_title"), snap.Summary, "success")
		return
	}
	m.ws.Busy = true
	m.ws.BusyLabel = i18n.T("t_env_busy_restoring_snap")
	snapDir := m.snapDir()
	go func() {
		res, err := envmgr.RestoreEnvSnapshot(snap.Path, snapDir)
		if res.Changed {
			m.recordEnvChangeLog("env_rollback", i18n.T("t_env_changelog_rollback"), res.TargetPath, res.BackupPath, res.Summary)
		}
		m.updateUI(func() {
			m.ws.Busy = false
			m.ws.BusyLabel = ""
			if m.handleEnvMutationError(res, err, "t_env_toast_restore_failed") {
				return
			}
			m.refreshEnvSnapshots()
			m.toast(i18n.T("t_env_toast_restore_done_title"), snap.Summary, "success")
			m.refreshWinEnvStateFastAsync()
		})
	}()
}

// SwitchEcoMirrorAsync 一键切换 Go / pip / uv / Rustup / npm 等多生态镜像源
func (m *Module) SwitchEcoMirrorAsync(env envscan.Environment, ecoID, mirrorURL, presetLabel string) {
	if ecoID == "npm" {
		m.SwitchNpmRegistryAsync(env, mirrorURL, presetLabel)
		return
	}
	if m.isDemo() {
		if rep, ok := m.reports[env.ID]; ok {
			for i := range rep.Mirrors {
				if rep.Mirrors[i].EcoID == ecoID {
					rep.Mirrors[i].CurrentURL = mirrorURL
					break
				}
			}
			m.reports[env.ID] = rep
		}
		m.toast(i18n.T("t_env_toast_eco_mirror_done"), fmt.Sprintf("%s -> %s", ecoID, mirrorURL), "success")
		return
	}
	m.ws.Busy = true
	m.ws.BusyLabel = i18n.Tf("t_env_busy_switching_mirror", i18n.Args{"eco": ecoID})
	snapDir := m.snapDir()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := envmgr.SwitchEcoMirror(ctx, env, ecoID, mirrorURL, snapDir)
		m.updateUI(func() {
			m.ws.Busy = false
			m.ws.BusyLabel = ""
			if err != nil {
				m.toast(i18n.T("t_env_toast_eco_mirror_failed"), i18n.FormatError(err), "error")
				return
			}
			m.refreshEnvSnapshots()
			m.toast(i18n.T("t_env_toast_eco_mirror_done"), fmt.Sprintf("%s -> %s", ecoID, mirrorURL), "success")
			m.ScanSelectedEnvAsync(false)
		})
	}()
}

// AddCustomEnvScanDir 添加自定义运行时扫描根目录并持久化保存
func (m *Module) AddCustomEnvScanDir(raw string) {
	dir := filepath.Clean(strings.TrimSpace(raw))
	if dir == "" || dir == "." || m.host == nil {
		return
	}
	added := false
	m.host.UpdateConfig(func(cfg *appcfg.Config) {
		for _, existing := range cfg.EnvScanDirs {
			if strings.EqualFold(filepath.Clean(existing), dir) {
				return
			}
		}
		cfg.EnvScanDirs = append(cfg.EnvScanDirs, dir)
		added = true
	})
	m.ws.ScanDirDraft = ""
	if !added {
		return
	}
	m.host.SaveConfigAsync()
	m.toast(i18n.T("t_env_toast_scan_dir_added"), dir, "success")
	m.ScanSelectedEnvAsync(false)
}

// RemoveCustomEnvScanDir 移除指定的自定义扫描根目录
func (m *Module) RemoveCustomEnvScanDir(dir string) {
	if m.host == nil {
		return
	}
	m.host.UpdateConfig(func(cfg *appcfg.Config) {
		out := make([]string, 0, len(cfg.EnvScanDirs))
		for _, cur := range cfg.EnvScanDirs {
			if strings.EqualFold(filepath.Clean(cur), filepath.Clean(dir)) {
				continue
			}
			out = append(out, cur)
		}
		cfg.EnvScanDirs = out
	})
	m.host.SaveConfigAsync()
	m.ScanSelectedEnvAsync(false)
}

// --- 生态全局缓存统计与原生清理控制器 ---

// EnsureEcoCachesScanned 首次进入「缓存与项目」页签时按需并发统计各生态缓存空间
func (m *Module) EnsureEcoCachesScanned(env envscan.Environment) {
	if m.isDemo() || env.ID == "" {
		return
	}
	if _, ok := m.ws.CacheReports[env.ID]; ok {
		return
	}
	if m.ws.CacheScanning[env.ID] {
		return
	}
	m.ScanEcoCachesAsync(env, false)
}

// ScanEcoCachesAsync 在后台并发统计指定环境各生态真实缓存占用体积
func (m *Module) ScanEcoCachesAsync(env envscan.Environment, notify bool) {
	if env.ID == "" {
		return
	}
	if m.isDemo() {
		if notify {
			m.toast(i18n.T("t_env_toast_cache_scan_done"), i18n.T("t_env_toast_demo_scan_desc"), "info")
		}
		return
	}
	if m.ws.CacheScanning[env.ID] {
		return
	}
	m.ws.CacheScanning[env.ID] = true
	go func(target envscan.Environment) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		rep := envmgr.ScanEcoCaches(ctx, target)
		m.updateUI(func() {
			m.ws.CacheScanning[target.ID] = false
			m.ws.CacheReports[target.ID] = rep
			if notify {
				m.toast(
					i18n.T("t_env_toast_cache_scan_done"),
					i18n.Tf("t_env_toast_cache_scan_desc", i18n.Args{
						"count": len(rep.Entries),
						"size":  envmgr.FormatByteSize(rep.TotalBytes),
						"ms":    rep.ElapsedMs,
					}),
					"success",
				)
			}
		})
	}(env)
}

// RequestCleanEcoCache 弹窗预览真实路径、占用体积与原生清理命令，经用户确认后执行清理
func (m *Module) RequestCleanEcoCache(env envscan.Environment, entry envmgr.EcoCacheEntry) {
	msgKey := "t_env_confirm_clean_cache_msg"
	if entry.Caution {
		msgKey = "t_env_confirm_clean_cache_caution_msg"
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_env_confirm_clean_cache_title", i18n.Args{"name": entry.Name}),
		Message: i18n.Tf(msgKey, i18n.Args{
			"name": entry.Name,
			"size": envmgr.FormatByteSize(entry.SizeBytes),
			"path": entry.Path,
			"cmd":  entry.CleanCmd,
		}),
		ConfirmLabel: i18n.T("t_env_confirm_clean_cache_btn"),
		Danger:       entry.Caution,
		OnConfirm: func() {
			m.cleanEcoCacheAsync(env, entry)
		},
	})
}

func (m *Module) cleanEcoCacheAsync(env envscan.Environment, entry envmgr.EcoCacheEntry) {
	if m.isDemo() {
		if rep, ok := m.ws.CacheReports[env.ID]; ok {
			freed := int64(0)
			for i := range rep.Entries {
				if rep.Entries[i].ID == entry.ID {
					freed = rep.Entries[i].SizeBytes
					rep.TotalBytes -= freed
					if rep.TotalBytes < 0 {
						rep.TotalBytes = 0
					}
					rep.Entries[i].SizeBytes = 0
					rep.Entries[i].FileCount = 0
					break
				}
			}
			m.ws.CacheReports[env.ID] = rep
			m.toast(i18n.T("t_env_toast_cache_clean_done"), i18n.Tf("t_env_toast_cache_clean_desc", i18n.Args{"name": entry.Name, "freed": envmgr.FormatByteSize(freed)}), "success")
		}
		return
	}
	if m.ws.CacheCleaningID != "" {
		return
	}
	m.ws.CacheCleaningID = entry.ID
	m.ws.Busy = true
	m.ws.BusyLabel = i18n.Tf("t_env_busy_cleaning_cache", i18n.Args{"name": entry.Name})

	go func(target envscan.Environment, ent envmgr.EcoCacheEntry) {
		ctx, cancel := context.WithTimeout(context.Background(), 95*time.Second)
		defer cancel()
		res, err := envmgr.CleanEcoCache(ctx, target, ent)
		m.updateUI(func() {
			m.ws.CacheCleaningID = ""
			m.ws.Busy = false
			m.ws.BusyLabel = ""
			if err != nil {
				m.toast(i18n.T("t_env_toast_cache_clean_failed"), i18n.FormatError(err), "error")
				return
			}
			if rep, ok := m.ws.CacheReports[target.ID]; ok {
				var total int64
				for i := range rep.Entries {
					if rep.Entries[i].ID == ent.ID {
						rep.Entries[i].SizeBytes = res.AfterBytes
					}
					total += rep.Entries[i].SizeBytes
				}
				rep.TotalBytes = total
				m.ws.CacheReports[target.ID] = rep
			}
			m.toast(
				i18n.T("t_env_toast_cache_clean_done"),
				i18n.Tf("t_env_toast_cache_clean_desc", i18n.Args{"name": ent.Name, "freed": envmgr.FormatByteSize(res.FreedBytes)}),
				"success",
			)
		})
	}(env, entry)
}

// RequestCleanAllSafeEcoCaches 一键确认并批量清理全部安全可清理生态缓存
func (m *Module) RequestCleanAllSafeEcoCaches(curEnv envscan.Environment, rep envmgr.EcoCacheReport) {
	if m.ws.CacheBatchCleaning || m.ws.CacheCleaningID != "" {
		return
	}
	safeAll := envmgr.FilterSafeCleanableCaches(rep.Entries)
	safe := make([]envmgr.EcoCacheEntry, 0, len(safeAll))
	var totalBytes int64
	names := make([]string, 0, len(safeAll))
	for _, e := range safeAll {
		if e.SizeBytes > 0 {
			safe = append(safe, e)
			totalBytes += e.SizeBytes
			names = append(names, e.Name)
		}
	}
	if len(safe) == 0 {
		m.toast(i18n.T("t_env_cache_title"), i18n.T("t_sysops_cache_safe_none"), "info")
		return
	}

	m.confirm(host.ConfirmSpec{
		Title: i18n.T("t_sysops_cache_confirm_safe_title"),
		Message: i18n.Tf("t_sysops_cache_confirm_safe_msg", i18n.Args{
			"count": len(safe),
			"size":  envmgr.FormatByteSize(totalBytes),
			"names": strings.Join(names, ", "),
		}),
		ConfirmLabel: i18n.T("t_sysops_cache_confirm_safe_btn"),
		Danger:       false,
		OnConfirm: func() {
			m.cleanAllSafeEcoCachesAsync(curEnv, safe)
		},
	})
}

func (m *Module) cleanAllSafeEcoCachesAsync(curEnv envscan.Environment, safe []envmgr.EcoCacheEntry) {
	if m.isDemo() {
		var freed int64
		if rep, ok := m.ws.CacheReports[curEnv.ID]; ok {
			safeSet := map[string]bool{}
			for _, e := range safe {
				safeSet[e.ID] = true
			}
			var newTotal int64
			for i := range rep.Entries {
				if safeSet[rep.Entries[i].ID] {
					freed += rep.Entries[i].SizeBytes
					rep.Entries[i].SizeBytes = 0
				}
				newTotal += rep.Entries[i].SizeBytes
			}
			rep.TotalBytes = newTotal
			m.ws.CacheReports[curEnv.ID] = rep
		}
		m.toast(
			i18n.T("t_sysops_cache_safe_done_title"),
			i18n.Tf("t_sysops_cache_safe_done_desc", i18n.Args{"count": len(safe), "size": envmgr.FormatByteSize(freed)}),
			"success",
		)
		return
	}

	m.ws.CacheBatchCleaning = true
	entriesCopy := append([]envmgr.EcoCacheEntry(nil), safe...)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		res, _ := envmgr.CleanAllSafeCaches(ctx, curEnv, entriesCopy)
		m.updateUI(func() {
			m.ws.CacheBatchCleaning = false
			if len(res.Failed) > 0 {
				m.toast(
					i18n.T("t_sysops_cache_safe_done_title"),
					i18n.Tf("t_sysops_cache_safe_partial_desc", i18n.Args{
						"ok":   len(res.Cleaned),
						"fail": len(res.Failed),
						"size": envmgr.FormatByteSize(res.TotalFreedBytes),
					}),
					"warning",
				)
			} else {
				m.toast(
					i18n.T("t_sysops_cache_safe_done_title"),
					i18n.Tf("t_sysops_cache_safe_done_desc", i18n.Args{
						"count": len(res.Cleaned),
						"size":  envmgr.FormatByteSize(res.TotalFreedBytes),
					}),
					"success",
				)
			}
			m.ScanEcoCachesAsync(curEnv, true)
		})
	}()
}

// --- 项目级版本绑定识别与安全生成控制器 ---

func (m *Module) syncDefaultPinDraftsFromReport(rep *envmgr.EnvReport) {
	if rep == nil {
		return
	}
	for _, g := range rep.RuntimeGroups {
		if g.ActiveVersion == "" {
			continue
		}
		if strings.TrimSpace(m.ws.PinVerDrafts[g.ID]) == "" {
			v := g.ActiveVersion
			if g.ID == "rust" && strings.Contains(v, "(") {
				if idx := strings.IndexByte(v, '('); idx >= 0 {
					if end := strings.IndexByte(v[idx:], ')'); end > 1 {
						v = strings.TrimSpace(v[idx+1 : idx+end])
					}
				}
			}
			m.ws.PinVerDrafts[g.ID] = v
		}
	}
}

func (m *Module) rememberEnvProjectDir(dir string) {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." || m.host == nil {
		return
	}
	m.host.UpdateConfig(func(cfg *appcfg.Config) {
		out := []string{clean}
		for _, cur := range cfg.EnvProjectDirs {
			if strings.EqualFold(filepath.Clean(cur), clean) {
				continue
			}
			out = append(out, cur)
			if len(out) >= 8 {
				break
			}
		}
		cfg.EnvProjectDirs = out
	})
	if !m.isDemo() {
		m.host.SaveConfigAsync()
	}
}

// InspectProjectPinsNow 扫描指定项目目录的版本绑定文件并比对本机当前版本
func (m *Module) InspectProjectPinsNow(rawDir string) {
	dir := strings.TrimSpace(rawDir)
	if dir == "" {
		m.ws.ProjectPinErr = i18n.T("t_env_proj_err_empty_dir")
		return
	}
	m.ws.ProjectDirDraft = dir
	m.ws.ProjectPinErr = ""

	if m.isDemo() {
		m.rememberEnvProjectDir(dir)
		if m.ws.ProjectPin != nil {
			m.ws.ProjectPin.ProjectDir = dir
		}
		m.toast(i18n.T("t_env_toast_proj_scan_done"), dir, "info")
		return
	}

	var groups []envmgr.RuntimeGroup
	if rep, ok := m.currentEnvReport(); ok {
		groups = rep.RuntimeGroups
	}
	insp, err := envmgr.InspectProjectPins(dir, groups)
	if err != nil {
		m.ws.ProjectPinErr = i18n.FormatError(err)
		return
	}
	m.ws.ProjectPin = &insp
	m.rememberEnvProjectDir(insp.ProjectDir)
	m.toast(
		i18n.T("t_env_toast_proj_scan_done"),
		i18n.Tf("t_env_toast_proj_scan_desc", i18n.Args{"count": len(insp.Files), "mismatch": insp.MismatchCount}),
		"success",
	)
}

// GenerateSelectedProjectPinFiles 安全生成或更新所勾选的项目版本绑定文件
func (m *Module) GenerateSelectedProjectPinFiles() {
	dir := strings.TrimSpace(m.ws.ProjectDirDraft)
	if dir == "" {
		m.toast(i18n.T("t_env_toast_proj_write_failed"), i18n.T("t_env_proj_err_empty_dir"), "warning")
		return
	}

	var specs []envmgr.PinFileWriteSpec
	addIfSelected := func(kind, rtID string) {
		if !m.ws.PinSelected[kind] {
			return
		}
		if v := strings.TrimSpace(m.ws.PinVerDrafts[rtID]); v != "" {
			specs = append(specs, envmgr.PinFileWriteSpec{Kind: kind, RuntimeID: rtID, Version: v})
		}
	}
	addIfSelected("nvmrc", "node")
	addIfSelected("python_version", "python")
	addIfSelected("java_version", "java")
	addIfSelected("global_json", "dotnet")
	addIfSelected("rust_toolchain", "rust")

	if m.ws.PinSelected["tool_versions"] {
		for _, rtID := range []string{"node", "python", "java", "go", "rust"} {
			if v := strings.TrimSpace(m.ws.PinVerDrafts[rtID]); v != "" {
				specs = append(specs, envmgr.PinFileWriteSpec{Kind: "tool_versions", RuntimeID: rtID, Version: v})
			}
		}
	}
	if m.ws.PinSelected["mise_toml"] {
		for _, rtID := range []string{"node", "python", "java", "go", "rust"} {
			if v := strings.TrimSpace(m.ws.PinVerDrafts[rtID]); v != "" {
				specs = append(specs, envmgr.PinFileWriteSpec{Kind: "mise_toml", RuntimeID: rtID, Version: v})
			}
		}
	}

	if len(specs) == 0 {
		m.toast(i18n.T("t_env_toast_proj_write_failed"), i18n.T("t_env_proj_err_no_selection"), "warning")
		return
	}

	if m.isDemo() {
		m.toast(i18n.T("t_env_toast_proj_write_done"), i18n.Tf("t_env_toast_proj_write_desc", i18n.Args{"count": len(specs), "dir": dir}), "success")
		return
	}

	results, err := envmgr.GenerateOrUpdatePinFiles(dir, specs, m.snapDir())
	if err != nil {
		m.toast(i18n.T("t_env_toast_proj_write_failed"), i18n.FormatError(err), "error")
		return
	}
	changed := 0
	for _, r := range results {
		if r.Changed {
			changed++
		}
	}
	m.toast(i18n.T("t_env_toast_proj_write_done"), i18n.Tf("t_env_toast_proj_write_desc", i18n.Args{"count": changed, "dir": dir}), "success")
	m.InspectProjectPinsNow(dir)
}

// SwitchLocalFromProjectPin 一键按项目绑定文件中的目标版本切换本机对应语言版本
func (m *Module) SwitchLocalFromProjectPin(pf envmgr.ProjectVersionFile) {
	if pf.LocalTarget == nil {
		return
	}
	rep, ok := m.currentEnvReport()
	if !ok {
		return
	}
	for _, g := range rep.RuntimeGroups {
		if g.ID == pf.RuntimeID {
			m.RequestSwitchRuntimeVersion(g, *pf.LocalTarget)
			return
		}
	}
}

// --- 全能开发者工具商店控制器 ---

// EnsureDevStoreScanned 首次进入「工具商店」页签时按需扫描各开发工具安装状态
func (m *Module) EnsureDevStoreScanned(env envscan.Environment, rep *envmgr.EnvReport) {
	if m.isDemo() || env.ID == "" {
		return
	}
	if _, ok := m.ws.StoreReports[env.ID]; ok {
		return
	}
	if m.ws.StoreScanning[env.ID] {
		return
	}
	m.ScanDevStoreAsync(env, rep, false)
}

// ScanDevStoreAsync 异步探测开发者工具商店全部软件在指定环境的安装状态与版本路径
func (m *Module) ScanDevStoreAsync(env envscan.Environment, rep *envmgr.EnvReport, notify bool) {
	if env.ID == "" {
		return
	}
	if m.isDemo() {
		if notify {
			m.toast(i18n.T("t_env_store_toast_scan_done"), i18n.T("t_env_toast_demo_scan_desc"), "info")
		}
		return
	}
	if m.ws.StoreScanning[env.ID] {
		return
	}
	m.ws.StoreScanning[env.ID] = true
	var repCopy *envmgr.EnvReport
	if rep != nil {
		cp := *rep
		repCopy = &cp
	}
	go func(target envscan.Environment, envRep *envmgr.EnvReport) {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		sRep := envmgr.ScanDevStore(ctx, target, envRep)
		m.updateUI(func() {
			if prev, ok := m.ws.StoreReports[target.ID]; ok && prev.CheckedUpdate {
				updByID := map[string]string{}
				for _, it := range prev.Items {
					if it.HasUpdate && it.AvailableVer != "" {
						updByID[it.Item.ID] = it.AvailableVer
					}
				}
				updCnt := 0
				for i := range sRep.Items {
					if sRep.Items[i].Installed {
						if av, ok := updByID[sRep.Items[i].Item.ID]; ok {
							sRep.Items[i].HasUpdate = true
							sRep.Items[i].AvailableVer = av
							updCnt++
						}
					}
				}
				sRep.UpdatableCnt = updCnt
				sRep.CheckedUpdate = true
				sRep.UpdateCmd = prev.UpdateCmd
			}
			m.ws.StoreScanning[target.ID] = false
			m.ws.StoreReports[target.ID] = sRep
			if notify {
				m.toast(
					i18n.T("t_env_store_toast_scan_done"),
					i18n.Tf("t_env_store_toast_scan_desc", i18n.Args{
						"installed": sRep.InstalledCnt,
						"total":     len(sRep.Items),
						"ms":        sRep.ElapsedMs,
					}),
					"success",
				)
			}
		})
	}(env, repCopy)
}

// CheckDevStoreUpgradesAsync 手动触发一次原生可更新版本检查
func (m *Module) CheckDevStoreUpgradesAsync(env envscan.Environment) {
	if env.ID == "" {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_env_store_toast_upd_done"), i18n.Tf("t_env_store_toast_upd_desc", i18n.Args{"count": 2}), "info")
		return
	}
	if m.ws.StoreCheckingUpd[env.ID] {
		return
	}
	sRep, ok := m.ws.StoreReports[env.ID]
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	m.ws.StoreCheckingUpd[env.ID] = true
	m.ws.StoreUpdCancel[env.ID] = cancel
	m.ws.StoreUpdElapsedMs[env.ID] = 0
	hintCmd := "winget upgrade --disable-interactivity"
	if env.Kind == envscan.KindWSL {
		hintCmd = fmt.Sprintf("wsl -d %s -- apt list --upgradable", env.Distro)
	}
	m.ws.StoreUpdCmd[env.ID] = hintCmd
	started := time.Now()
	itemsCopy := append([]envmgr.DevStoreStatus(nil), sRep.Items...)

	go func(target envscan.Environment, items []envmgr.DevStoreStatus) {
		defer cancel()
		stopTick := make(chan struct{})
		go func() {
			tk := time.NewTicker(250 * time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-stopTick:
					return
				case <-ctx.Done():
					return
				case <-tk.C:
					el := time.Since(started).Milliseconds()
					m.updateUI(func() {
						if m.ws.StoreCheckingUpd[target.ID] {
							m.ws.StoreUpdElapsedMs[target.ID] = el
						}
					})
				}
			}
		}()

		upds, cmdStr, err := envmgr.CheckStoreUpgrades(ctx, target, items)
		close(stopTick)

		m.updateUI(func() {
			m.ws.StoreCheckingUpd[target.ID] = false
			delete(m.ws.StoreUpdCancel, target.ID)
			m.ws.StoreUpdElapsedMs[target.ID] = time.Since(started).Milliseconds()
			if cmdStr != "" {
				m.ws.StoreUpdCmd[target.ID] = cmdStr
			}
			if ctx.Err() == context.Canceled {
				return
			}
			if err != nil && len(upds) == 0 {
				m.toast(i18n.T("t_env_store_toast_upd_failed"), i18n.FormatError(err), "warning")
				return
			}
			curRep := m.ws.StoreReports[target.ID]
			curRep.ApplyUpgradeResults(upds, cmdStr)
			m.ws.StoreReports[target.ID] = curRep
			m.toast(i18n.T("t_env_store_toast_upd_done"), i18n.Tf("t_env_store_toast_upd_desc", i18n.Args{"count": curRep.UpdatableCnt}), "success")
		})
	}(env, itemsCopy)
}

// CancelDevStoreUpgradeCheck 取消正在进行的商店可更新版本检查
func (m *Module) CancelDevStoreUpgradeCheck(env envscan.Environment) {
	if cancel := m.ws.StoreUpdCancel[env.ID]; cancel != nil {
		cancel()
	}
}

// StoreInstallItem 通过终端执行单款开发工具的原生安装命令
func (m *Module) StoreInstallItem(env envscan.Environment, st envmgr.DevStoreStatus) {
	if st.InstallCmd == "" {
		return
	}
	m.runInstallCommandInTerminal(
		i18n.Tf("t_env_term_install_title", i18n.Args{"name": st.Item.Name}),
		st.InstallCmd,
		env,
		false,
	)
}

// StoreSwitchVersion 跳转至「多版本与 SDK 管理」页签并定位到该运行时
func (m *Module) StoreSwitchVersion(st envmgr.DevStoreStatus) {
	if st.Item.RuntimeID == "" {
		return
	}
	m.ws.SelectedRuntimeID = st.Item.RuntimeID
	m.ws.VersionsSubTab = 0
	m.activeTab = 3
	m.tabRev.Bump()
	m.bodyRev.Bump()
}

// StoreUpgradeItem 通过终端执行单款开发工具的原生更新命令
func (m *Module) StoreUpgradeItem(env envscan.Environment, st envmgr.DevStoreStatus) {
	if st.UpgradeCmd == "" {
		return
	}
	title := i18n.Tf("t_env_store_term_upgrade_title", i18n.Args{"name": st.Item.Name})
	if st.Version != "" && st.AvailableVer != "" {
		title = fmt.Sprintf("%s (v%s -> v%s)", title, strings.TrimPrefix(st.Version, "v"), strings.TrimPrefix(st.AvailableVer, "v"))
	}
	m.runInstallCommandInTerminal(title, st.UpgradeCmd, env, false)
}

// StoreRequestUninstallItem 弹窗确认精确卸载命令后在终端执行卸载
func (m *Module) StoreRequestUninstallItem(env envscan.Environment, st envmgr.DevStoreStatus) {
	if st.UninstallCmd == "" {
		return
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_env_store_confirm_uninstall_title", i18n.Args{"name": st.Item.Name}),
		Message: i18n.Tf("t_env_store_confirm_uninstall_msg", i18n.Args{
			"name": st.Item.Name,
			"cmd":  st.UninstallCmd,
		}),
		ConfirmLabel: i18n.T("t_env_store_btn_uninstall"),
		Danger:       true,
		OnConfirm: func() {
			m.runInstallCommandInTerminal(
				i18n.Tf("t_env_store_term_uninstall_title", i18n.Args{"name": st.Item.Name}),
				st.UninstallCmd,
				env,
				false,
			)
		},
	})
}

// StoreRequestCleanItem 联动生态缓存清理或经确认后执行原生清理命令
func (m *Module) StoreRequestCleanItem(env envscan.Environment, st envmgr.DevStoreStatus) {
	if st.Item.CacheID != "" {
		if cRep, ok := m.ws.CacheReports[env.ID]; ok {
			for _, ent := range cRep.Entries {
				if ent.ID == st.Item.CacheID {
					m.RequestCleanEcoCache(env, ent)
					return
				}
			}
		}
	}
	if st.CleanCmd != "" {
		m.confirm(host.ConfirmSpec{
			Title: i18n.Tf("t_env_store_confirm_clean_title", i18n.Args{"name": st.Item.Name}),
			Message: i18n.Tf("t_env_store_confirm_clean_msg", i18n.Args{
				"name": st.Item.Name,
				"cmd":  st.CleanCmd,
			}),
			ConfirmLabel: i18n.T("t_env_store_btn_clean"),
			Danger:       false,
			OnConfirm: func() {
				m.runInstallCommandInTerminal(
					i18n.Tf("t_env_store_term_clean_title", i18n.Args{"name": st.Item.Name}),
					st.CleanCmd,
					env,
					false,
				)
			},
		})
		return
	}
	m.activeTab = 5
	m.ws.CacheProjectSubTab = 0
	m.tabRev.Bump()
	m.bodyRev.Bump()
}

// StoreRequestInstallBundleMissing 弹窗预览套装内全部缺失项的批量安装命令并在确认后执行
func (m *Module) StoreRequestInstallBundleMissing(env envscan.Environment, bundle envmgr.DevStoreBundle, missing []envmgr.DevStoreStatus) {
	batchCmd := envmgr.BuildBundleBatchInstallCmd(env, missing)
	if batchCmd == "" {
		return
	}
	names := make([]string, 0, len(missing))
	for _, st := range missing {
		if st.InstallCmd != "" {
			names = append(names, st.Item.Name)
		}
	}
	bName := i18n.T(bundle.LabelKey)
	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_env_store_confirm_bundle_title", i18n.Args{"bundle": bName, "count": len(names)}),
		Message: i18n.Tf("t_env_store_confirm_bundle_msg", i18n.Args{
			"names": strings.Join(names, ", "),
			"cmd":   batchCmd,
		}),
		ConfirmLabel: i18n.T("t_env_store_btn_bundle_install_confirm"),
		Danger:       false,
		OnConfirm: func() {
			m.runInstallCommandInTerminal(
				i18n.Tf("t_env_term_install_title", i18n.Args{"name": bName}),
				batchCmd,
				env,
				false,
			)
		},
	})
}

// --- 多生态全局包管理控制器 ---

func globalPkgReportKey(envID, managerID string) string {
	return envID + ":" + managerID
}

func globalPkgItemKey(envID, managerID, pkgName string) string {
	return envID + ":" + managerID + ":" + strings.ToLower(strings.TrimSpace(pkgName))
}

func globalPkgVerKey(managerID, pkgName string) string {
	return managerID + ":" + strings.ToLower(strings.TrimSpace(pkgName))
}

func (m *Module) activeGlobalPkgManager(runtimeID string) string {
	mgrs := envmgr.RuntimeGlobalManagers(runtimeID)
	if len(mgrs) == 0 {
		return ""
	}
	cur := m.ws.GlobalPkgMgrByRT[runtimeID]
	for _, mg := range mgrs {
		if mg.ID == cur {
			return cur
		}
	}
	m.ws.GlobalPkgMgrByRT[runtimeID] = mgrs[0].ID
	return mgrs[0].ID
}

// OpenRuntimeVersions 从工具链/商店一键直达某语言的多版本管理视图
func (m *Module) OpenRuntimeVersions(runtimeID string) {
	if runtimeID == "" {
		return
	}
	m.ws.SelectedRuntimeID = runtimeID
	m.ws.VersionsSubTab = 0
	m.activeTab = 3
	m.tabRev.Bump()
	m.bodyRev.Bump()
}

// OpenRuntimeGlobalPackages 从概览卡伴生包管理器芯片或工具链扫描页一键直达该语言的「全局包管理」视图
func (m *Module) OpenRuntimeGlobalPackages(runtimeID, managerID string) {
	if runtimeID == "" {
		return
	}
	m.ws.SelectedRuntimeID = runtimeID
	if managerID != "" {
		m.ws.GlobalPkgMgrByRT[runtimeID] = managerID
	}
	m.ws.VersionsSubTab = 3
	m.activeTab = 3
	m.tabRev.Bump()
	m.bodyRev.Bump()
}

// EnsureGlobalPackagesLoaded 首次切入某语言全局包管理子页签时按需加载已装全局包列表
func (m *Module) EnsureGlobalPackagesLoaded(env envscan.Environment, managerID string) {
	if m.isDemo() || env.ID == "" || managerID == "" {
		return
	}
	rk := globalPkgReportKey(env.ID, managerID)
	if _, ok := m.ws.GlobalPkgReports[rk]; ok {
		return
	}
	if m.ws.GlobalPkgLoading[rk] {
		return
	}
	m.LoadGlobalPackagesAsync(env, managerID, false)
}

// LoadGlobalPackagesAsync 异步列出指定环境下某包管理器的全部全局包
func (m *Module) LoadGlobalPackagesAsync(env envscan.Environment, managerID string, notify bool) {
	if env.ID == "" || managerID == "" {
		return
	}
	rk := globalPkgReportKey(env.ID, managerID)
	if m.isDemo() {
		if notify {
			m.toast(i18n.T("t_env_gpkg_toast_list_done"), i18n.T("t_env_toast_demo_scan_desc"), "info")
		}
		return
	}
	if m.ws.GlobalPkgLoading[rk] {
		return
	}
	m.ws.GlobalPkgLoading[rk] = true
	go func(target envscan.Environment, mgrID, key string) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		rep := envmgr.ListGlobalPackages(ctx, target, mgrID)
		m.updateUI(func() {
			m.ws.GlobalPkgLoading[key] = false
			if prev, ok := m.ws.GlobalPkgReports[key]; ok && prev.CheckedUpdate {
				latByName := map[string]string{}
				for _, p := range prev.Packages {
					if p.LatestVersion != "" {
						latByName[strings.ToLower(p.Name)] = p.LatestVersion
					}
				}
				outCnt := 0
				for i := range rep.Packages {
					if lv, ok := latByName[strings.ToLower(rep.Packages[i].Name)]; ok && lv != "" {
						rep.Packages[i].LatestVersion = lv
						rep.Packages[i].UpdateChecked = true
						rep.UpdateCheckedCount++
						if envmgr.IsPackageVersionOutdated(mgrID, rep.Packages[i].Version, lv) {
							rep.Packages[i].Outdated = true
							outCnt++
						}
					}
				}
				rep.OutdatedCount = outCnt
				rep.CheckedUpdate = rep.UpdateCheckedCount == len(rep.Packages)
				rep.OutdatedCmd = prev.OutdatedCmd
			}
			for _, pkg := range rep.Packages {
				ik := globalPkgItemKey(target.ID, mgrID, pkg.Name)
				if strings.TrimSpace(m.ws.GlobalPkgTargetVer[ik]) == "" {
					if pkg.Outdated && pkg.LatestVersion != "" {
						m.ws.GlobalPkgTargetVer[ik] = pkg.LatestVersion
					} else {
						m.ws.GlobalPkgTargetVer[ik] = "latest"
					}
				}
			}
			m.ws.GlobalPkgReports[key] = rep
			if notify {
				m.toast(i18n.T("t_env_gpkg_toast_list_done"), i18n.Tf("t_env_gpkg_toast_list_desc", i18n.Args{"count": len(rep.Packages), "ms": rep.ElapsedMs}), "success")
			}
			pendingCheck := m.ws.GlobalPkgAutoCheckPending[key]
			pendingNotify := m.ws.GlobalPkgAutoCheckNotify[key]
			delete(m.ws.GlobalPkgAutoCheckPending, key)
			delete(m.ws.GlobalPkgAutoCheckNotify, key)
			if len(rep.Packages) > 0 && !m.isDemo() && !m.disableDesktop() {
				if pendingCheck {
					m.checkGlobalPackagesOutdatedAsync(target, mgrID, pendingNotify)
				} else if !rep.CheckedUpdate {
					m.checkGlobalPackagesOutdatedAsync(target, mgrID, false)
				}
			}
		})
	}(env, managerID, rk)
}

var (
	checkGlobalPackagesOutdatedFn = envmgr.CheckGlobalPackagesOutdated
	globalPkgUpdTickInterval      = 250 * time.Millisecond
)

// CheckGlobalPackagesOutdatedAsync 按需检查全部已装全局包的最新可用版本
func (m *Module) CheckGlobalPackagesOutdatedAsync(env envscan.Environment, managerID string) {
	m.checkGlobalPackagesOutdatedAsync(env, managerID, true)
}

func (m *Module) checkGlobalPackagesOutdatedAsync(env envscan.Environment, managerID string, notify bool) {
	if env.ID == "" || managerID == "" {
		return
	}
	rk := globalPkgReportKey(env.ID, managerID)
	if m.isDemo() {
		if notify {
			rep := m.ws.GlobalPkgReports[rk]
			m.toast(i18n.T("t_env_gpkg_toast_outdated_done"), i18n.Tf("t_env_gpkg_toast_outdated_desc", i18n.Args{"count": rep.OutdatedCount}), "info")
		}
		return
	}
	if m.ws.GlobalPkgCheckingUpd[rk] {
		return
	}
	rep, ok := m.ws.GlobalPkgReports[rk]
	if m.ws.GlobalPkgLoading[rk] || !ok || len(rep.Packages) == 0 {
		m.ws.GlobalPkgAutoCheckPending[rk] = true
		if notify {
			m.ws.GlobalPkgAutoCheckNotify[rk] = true
		}
		if !m.ws.GlobalPkgLoading[rk] {
			m.LoadGlobalPackagesAsync(env, managerID, false)
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	m.ws.GlobalPkgCheckingUpd[rk] = true
	m.ws.GlobalPkgUpdSeq[rk]++
	seq := m.ws.GlobalPkgUpdSeq[rk]
	m.ws.GlobalPkgUpdCancel[rk] = cancel
	m.ws.GlobalPkgUpdElapsedMs[rk] = 0
	m.ws.GlobalPkgUpdCmd[rk] = defaultGlobalOutdatedCmdHint(env, managerID)
	m.bodyRev.Bump()
	m.globalPkgElapsedRev.Bump()
	started := time.Now()
	pkgsCopy := append([]envmgr.GlobalPackage(nil), rep.Packages...)
	tickInterval := globalPkgUpdTickInterval
	if tickInterval <= 0 {
		tickInterval = 250 * time.Millisecond
	}

	go func(target envscan.Environment, mgrID, key string, pkgs []envmgr.GlobalPackage, showToast bool) {
		defer cancel()
		stopTick := make(chan struct{})
		go func() {
			tk := time.NewTicker(tickInterval)
			defer tk.Stop()
			for {
				select {
				case <-stopTick:
					return
				case <-ctx.Done():
					return
				case <-tk.C:
					el := time.Since(started).Milliseconds()
					m.runScopedUI(func() {
						if m.ws.GlobalPkgCheckingUpd[key] && m.ws.GlobalPkgUpdSeq[key] == seq {
							m.ws.GlobalPkgUpdElapsedMs[key] = el
							m.globalPkgElapsedRev.Bump()
						}
					})
				}
			}
		}()

		latestMap, cmdStr, err := checkGlobalPackagesOutdatedFn(ctx, target, mgrID, pkgs)
		close(stopTick)
		checkCtxErr := ctx.Err()

		m.updateUI(func() {
			if m.ws.GlobalPkgUpdSeq[key] != seq {
				return
			}
			m.ws.GlobalPkgCheckingUpd[key] = false
			delete(m.ws.GlobalPkgUpdCancel, key)
			m.ws.GlobalPkgUpdElapsedMs[key] = time.Since(started).Milliseconds()
			m.globalPkgElapsedRev.Bump()
			if cmdStr != "" {
				m.ws.GlobalPkgUpdCmd[key] = cmdStr
			}
			if checkCtxErr == context.Canceled {
				return
			}

			cur := m.ws.GlobalPkgReports[key]
			outCnt, checkedCount := 0, 0
			for i := range cur.Packages {
				p := &cur.Packages[i]
				if lv, ok := latestMap[strings.ToLower(p.Name)]; ok && lv != "" {
					previousLatest := p.LatestVersion
					p.LatestVersion = lv
					p.UpdateChecked = true
					checkedCount++
					p.Outdated = envmgr.IsPackageVersionOutdated(mgrID, p.Version, lv)
					if p.Outdated {
						ik := globalPkgItemKey(target.ID, mgrID, p.Name)
						draft := m.ws.GlobalPkgTargetVer[ik]
						if draft == "" || draft == "latest" || draft == previousLatest {
							m.ws.GlobalPkgTargetVer[ik] = lv
						}
					}
				} else {
					p.UpdateChecked = false
				}
				if p.Outdated {
					outCnt++
				}
			}
			cur.OutdatedCount = outCnt
			cur.UpdateCheckedCount = checkedCount
			cur.CheckedUpdate = err == nil && checkedCount == len(cur.Packages)
			cur.UpdateError = ""
			if err != nil {
				cur.UpdateError = i18n.FormatError(err)
			} else if !cur.CheckedUpdate {
				cur.UpdateError = i18n.Tf("t_err_env_gpkg_check_incomplete", i18n.Args{"failed": len(cur.Packages) - checkedCount, "total": len(cur.Packages)})
			}
			cur.OutdatedCmd = cmdStr
			m.ws.GlobalPkgReports[key] = cur
			if showToast && cur.UpdateError != "" {
				m.toast(i18n.T("t_env_gpkg_toast_outdated_failed"), cur.UpdateError, "warning")
			} else if showToast {
				m.toast(i18n.T("t_env_gpkg_toast_outdated_done"), i18n.Tf("t_env_gpkg_toast_outdated_desc", i18n.Args{"count": outCnt}), "success")
			}
		})
	}(env, managerID, rk, pkgsCopy, notify)
}

func defaultGlobalOutdatedCmdHint(env envscan.Environment, managerID string) string {
	switch managerID {
	case "npm", "pnpm":
		return envmgr.GlobalPackagesUpdateCommand(managerID)
	case "pip":
		if env.Kind == envscan.KindWSL {
			return "python3 -m pip list --outdated --format=json"
		}
		return "python -m pip list --outdated --format=json"
	case "uv_tool":
		return "GET https://pypi.org/pypi/<pkg>/json"
	case "cargo":
		return "GET https://crates.io/api/v1/crates/<crate>"
	default:
		return ""
	}
}

// CancelGlobalPackagesOutdatedCheck 取消正在进行的全局包更新检查
func (m *Module) CancelGlobalPackagesOutdatedCheck(env envscan.Environment, managerID string) {
	rk := globalPkgReportKey(env.ID, managerID)
	if cancel := m.ws.GlobalPkgUpdCancel[rk]; cancel != nil {
		m.ws.GlobalPkgUpdSeq[rk]++
		m.ws.GlobalPkgCheckingUpd[rk] = false
		delete(m.ws.GlobalPkgUpdCancel, rk)
		cancel()
		m.bodyRev.Bump()
		m.globalPkgElapsedRev.Bump()
	}
}

// ToggleFetchGlobalPackageVersions 展开并按需拉取单个全局包的 dist-tags 与历史版本选项
func (m *Module) ToggleFetchGlobalPackageVersions(managerID, pkgName string) {
	env, _ := m.selectedEnvForTools()
	vk := env.ID + ":" + globalPkgVerKey(managerID, pkgName)
	if m.ws.GlobalPkgVerExpanded == vk {
		m.ws.GlobalPkgVerExpanded = ""
		m.bodyRev.Bump()
		return
	}
	m.ws.GlobalPkgVerExpanded = vk
	if len(m.ws.GlobalPkgVerOpts[vk]) > 0 || m.ws.GlobalPkgVerLoading[vk] {
		m.bodyRev.Bump()
		return
	}
	if m.isDemo() {
		m.ws.GlobalPkgVerOpts[vk] = buildDemoPkgVersionOptions(pkgName)
		m.bodyRev.Bump()
		return
	}
	m.ws.GlobalPkgVerLoading[vk] = true
	m.bodyRev.Bump()
	go func(mgrID, pkg, key string) {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		opts, _, err := envmgr.FetchGlobalPackageVersions(ctx, env, mgrID, pkg)
		m.updateUI(func() {
			m.ws.GlobalPkgVerLoading[key] = false
			if len(opts) > 0 {
				m.ws.GlobalPkgVerOpts[key] = opts
			} else if err != nil {
				m.toast(i18n.T("t_env_gpkg_toast_vers_failed"), i18n.FormatError(err), "warning")
			}
		})
	}(managerID, pkgName, vk)
}

// SelectAllGlobalPackages 全选或仅选「有更新」的全局包
func (m *Module) SelectAllGlobalPackages(env envscan.Environment, managerID string, onlyOutdated bool) {
	rk := globalPkgReportKey(env.ID, managerID)
	rep, ok := m.ws.GlobalPkgReports[rk]
	if !ok {
		return
	}
	for _, pkg := range rep.Packages {
		ik := globalPkgItemKey(env.ID, managerID, pkg.Name)
		if onlyOutdated {
			m.ws.GlobalPkgSelected[ik] = pkg.Outdated
			if pkg.Outdated && pkg.LatestVersion != "" {
				m.ws.GlobalPkgTargetVer[ik] = pkg.LatestVersion
			}
		} else {
			m.ws.GlobalPkgSelected[ik] = true
		}
	}
}

// ClearGlobalPackageSelection 清空当前包管理器下的勾选状态
func (m *Module) ClearGlobalPackageSelection(env envscan.Environment, managerID string) {
	rk := globalPkgReportKey(env.ID, managerID)
	rep, ok := m.ws.GlobalPkgReports[rk]
	if !ok {
		return
	}
	for _, pkg := range rep.Packages {
		delete(m.ws.GlobalPkgSelected, globalPkgItemKey(env.ID, managerID, pkg.Name))
	}
}

// RequestApplySelectedGlobalPackages 按用户指定的目标版本构造批量命令并弹窗确认执行
func (m *Module) RequestApplySelectedGlobalPackages(env envscan.Environment, managerID string) {
	rk := globalPkgReportKey(env.ID, managerID)
	rep, ok := m.ws.GlobalPkgReports[rk]
	if !ok {
		return
	}
	var specs []envmgr.GlobalPkgActionSpec
	var transitions []string
	for _, pkg := range rep.Packages {
		ik := globalPkgItemKey(env.ID, managerID, pkg.Name)
		if !m.ws.GlobalPkgSelected[ik] {
			continue
		}
		tv := strings.TrimSpace(m.ws.GlobalPkgTargetVer[ik])
		if tv == "" {
			tv = "latest"
		}
		specs = append(specs, envmgr.GlobalPkgActionSpec{Name: pkg.Name, TargetVersion: tv})
		cur := firstNonEmpty(strings.TrimPrefix(pkg.Version, "v"), "?")
		next := strings.TrimPrefix(tv, "v")
		if next != "latest" {
			next = "v" + next
		}
		transitions = append(transitions, fmt.Sprintf("%s: v%s -> %s", pkg.Name, cur, next))
	}
	if len(specs) == 0 {
		m.toast(i18n.T("t_env_gpkg_toast_none_selected"), i18n.T("t_env_gpkg_toast_none_selected_desc"), "warning")
		return
	}
	cmd := envmgr.BuildGlobalPkgBatchCommand(env, managerID, specs)
	if cmd == "" {
		return
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_env_gpkg_confirm_batch_title", i18n.Args{"count": len(specs), "mgr": managerID}),
		Message: i18n.Tf("t_env_gpkg_confirm_batch_msg", i18n.Args{
			"count": len(specs),
			"cmd":   strings.Join(transitions, "\n") + "\n\n$ " + cmd,
		}),
		ConfirmLabel: i18n.T("t_env_gpkg_btn_run_batch_confirm"),
		Danger:       false,
		OnConfirm: func() {
			m.runInstallCommandInTerminal(
				i18n.Tf("t_env_gpkg_term_batch_title", i18n.Args{"mgr": managerID, "count": len(specs)}),
				cmd,
				env,
				false,
			)
		},
	})
}

// RequestUpgradeAllGlobalPackagesToLatest 一键将当前管理器下全部已安装全局包更新至最新版本
func (m *Module) RequestUpgradeAllGlobalPackagesToLatest(env envscan.Environment, managerID string) {
	rk := globalPkgReportKey(env.ID, managerID)
	rep, ok := m.ws.GlobalPkgReports[rk]
	if !ok || len(rep.Packages) == 0 {
		return
	}
	specs := make([]envmgr.GlobalPkgActionSpec, 0, len(rep.Packages))
	for _, pkg := range rep.Packages {
		specs = append(specs, envmgr.GlobalPkgActionSpec{Name: pkg.Name, TargetVersion: "latest"})
	}
	cmd := envmgr.BuildGlobalPkgBatchCommand(env, managerID, specs)
	if cmd == "" {
		return
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_env_gpkg_confirm_upgrade_all_title", i18n.Args{"count": len(specs), "mgr": managerID}),
		Message: i18n.Tf("t_env_gpkg_confirm_batch_msg", i18n.Args{
			"count": len(specs),
			"cmd":   cmd,
		}),
		ConfirmLabel: i18n.T("t_env_gpkg_btn_upgrade_all"),
		Danger:       false,
		OnConfirm: func() {
			m.runInstallCommandInTerminal(
				i18n.Tf("t_env_gpkg_term_batch_title", i18n.Args{"mgr": managerID, "count": len(specs)}),
				cmd,
				env,
				false,
			)
		},
	})
}

// ApplySingleGlobalPackage 立即为单个包应用选定目标版本
func (m *Module) ApplySingleGlobalPackage(env envscan.Environment, managerID, pkgName string) {
	ik := globalPkgItemKey(env.ID, managerID, pkgName)
	tv := strings.TrimSpace(m.ws.GlobalPkgTargetVer[ik])
	if tv == "" {
		tv = "latest"
	}
	cmd := envmgr.BuildGlobalPkgBatchCommand(env, managerID, []envmgr.GlobalPkgActionSpec{
		{Name: pkgName, TargetVersion: tv},
	})
	if cmd == "" {
		return
	}
	m.runInstallCommandInTerminal(
		fmt.Sprintf("%s@%s", pkgName, tv),
		cmd,
		env,
		false,
	)
}

// RequestUninstallSelectedGlobalPackages 确认后在内置终端批量卸载当前管理器下所有已勾选全局包
func (m *Module) RequestUninstallSelectedGlobalPackages(env envscan.Environment, managerID string) {
	rk := globalPkgReportKey(env.ID, managerID)
	rep, ok := m.ws.GlobalPkgReports[rk]
	if !ok || len(rep.Packages) == 0 {
		return
	}
	names := make([]string, 0)
	for _, pkg := range rep.Packages {
		if m.ws.GlobalPkgSelected[globalPkgItemKey(env.ID, managerID, pkg.Name)] {
			names = append(names, pkg.Name)
		}
	}
	if len(names) == 0 {
		return
	}
	cmd := envmgr.BuildGlobalPkgBatchUninstallCommand(env, managerID, names)
	if cmd == "" {
		return
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_env_gpkg_confirm_batch_uninstall_title", i18n.Args{
			"count": len(names),
			"mgr":   managerID,
		}),
		Message: i18n.Tf("t_env_gpkg_confirm_batch_uninstall_msg", i18n.Args{
			"count": len(names),
		}),
		Details:      strings.Join(names, "\n") + "\n\n$ " + cmd,
		ConfirmLabel: i18n.T("t_env_store_btn_uninstall"),
		Danger:       true,
		OnConfirm: func() {
			m.ClearGlobalPackageSelection(env, managerID)
			m.runInstallCommandInTerminal(
				i18n.Tf("t_env_gpkg_term_batch_uninstall_title", i18n.Args{
					"mgr":   managerID,
					"count": len(names),
				}),
				cmd,
				env,
				false,
			)
		},
	})
}

// RequestUninstallGlobalPackage 确认后卸载指定全局包
func (m *Module) RequestUninstallGlobalPackage(env envscan.Environment, managerID, pkgName string) {
	cmd := envmgr.BuildGlobalPkgUninstallCommand(env, managerID, pkgName)
	if cmd == "" {
		return
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_env_store_confirm_uninstall_title", i18n.Args{"name": pkgName}),
		Message: i18n.Tf("t_env_store_confirm_uninstall_msg", i18n.Args{
			"name": pkgName,
			"cmd":  cmd,
		}),
		ConfirmLabel: i18n.T("t_env_store_btn_uninstall"),
		Danger:       true,
		OnConfirm: func() {
			m.runInstallCommandInTerminal(
				i18n.Tf("t_env_store_term_uninstall_title", i18n.Args{"name": pkgName}),
				cmd,
				env,
				false,
			)
		},
	})
}

// InstallNewGlobalPackageFromDraft 根据顶部输入框内容（支持 pkg 或 pkg@ver）安装新全局包
func (m *Module) InstallNewGlobalPackageFromDraft(env envscan.Environment, managerID string) {
	raw := strings.TrimSpace(m.ws.GlobalPkgInstallDraft)
	if raw == "" {
		return
	}
	name, ver := raw, "latest"
	if idx := strings.LastIndex(raw, "@"); idx > 0 {
		name = strings.TrimSpace(raw[:idx])
		ver = strings.TrimSpace(raw[idx+1:])
	} else if idx := strings.Index(raw, "=="); idx > 0 {
		name = strings.TrimSpace(raw[:idx])
		ver = strings.TrimSpace(raw[idx+2:])
	}
	cmd := envmgr.BuildGlobalPkgBatchCommand(env, managerID, []envmgr.GlobalPkgActionSpec{
		{Name: name, TargetVersion: ver},
	})
	if cmd == "" {
		return
	}
	m.ws.GlobalPkgInstallDraft = ""
	m.runInstallCommandInTerminal(
		i18n.Tf("t_env_term_install_title", i18n.Args{"name": raw}),
		cmd,
		env,
		false,
	)
}
