package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/win_tweak"
	"github.com/egoist/mygo"
)

// sysOpsUIState 承载 Windows Defender 开发者排除加速与 Windows 开机启动项治理状态。
type sysOpsUIState struct {
	// Windows Defender 开发者排除加速状态
	DefenderLoaded       bool
	DefenderLoading      bool
	DefenderBusy         bool
	DefenderState        wintweak.DefenderExclusionState
	DefenderRecs         []wintweak.RecommendedExclusion
	DefenderChecked      map[string]bool
	DefenderCustomDraft  string
	DefenderLastSnapPath string
	DefenderDemoBefore   []string
	DefenderRunner       uistore.LatestRunner

	// Windows 开机启动项治理状态
	StartupLoaded       bool
	StartupLoading      bool
	StartupBusyID       string
	StartupBatchBusy    bool
	StartupScopeFilter  string // all | user | machine
	StartupItems        []wintweak.StartupItem
	SelectedStartups    uistore.SelectionSet
	StartupErr          string
	StartupLastSnapPath string
	StartupDemoUndoID   string
	StartupDemoUndoPrev bool
	StartupRunner       uistore.LatestRunner
}

func defaultSysOpsUIState() *sysOpsUIState {
	return &sysOpsUIState{
		DefenderChecked:    map[string]bool{},
		StartupScopeFilter: "all",
	}
}

func (m *Module) ensureSysOpsUI() *sysOpsUIState {
	if m.sysOps == nil {
		m.sysOps = defaultSysOpsUIState()
	}
	if m.sysOps.DefenderChecked == nil {
		m.sysOps.DefenderChecked = map[string]bool{}
	}
	if m.sysOps.StartupScopeFilter == "" {
		m.sysOps.StartupScopeFilter = "all"
	}
	return m.sysOps
}

// collectWorkspaceFoldersForDefender 从宿主配置收集近期研发项目与扫描目录作为 Defender 推荐排除项。
func (m *Module) collectWorkspaceFoldersForDefender() []string {
	cfg := m.config()
	out := make([]string, 0, len(cfg.EnvProjectDirs)+len(cfg.EnvScanDirs))
	for _, d := range cfg.EnvProjectDirs {
		if p := strings.TrimSpace(d); p != "" {
			out = append(out, p)
		}
	}
	for _, d := range cfg.EnvScanDirs {
		if p := strings.TrimSpace(d); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// --- 1. Windows Defender 开发者排除加速 ---

type defenderLoadResult struct {
	state wintweak.DefenderExclusionState
	recs  []wintweak.RecommendedExclusion
}

func (m *Module) ensureDefenderExclusionsLoaded() {
	st := m.ensureSysOpsUI()
	if st.DefenderLoaded || st.DefenderLoading {
		return
	}
	m.RefreshDefenderExclusionsAsync(false)
}

// RefreshDefenderExclusionsAsync 异步读取本机 Defender 排除列表并匹配开发者加速推荐目录。
func (m *Module) RefreshDefenderExclusionsAsync(notify bool) {
	st := m.ensureSysOpsUI()
	if m.isDemo() {
		if !st.DefenderLoaded {
			existing := []string{
				`C:\Users\demo\.cargo`,
				`C:\Users\demo\AppData\Local\Programs\agent_deck`,
			}
			recs := []wintweak.RecommendedExclusion{
				{Path: `D:\code\ssx\agent_deck`, Category: "workspace", ReasonKey: "t_sysops_def_reason_workspace", Exists: true},
				{Path: `C:\Users\demo\.cargo`, Category: "cargo", ReasonKey: "t_sysops_def_reason_cargo", Exists: true},
				{Path: `C:\Users\demo\.gradle`, Category: "gradle", ReasonKey: "t_sysops_def_reason_gradle", Exists: true},
				{Path: `C:\Users\demo\AppData\Local\go-build`, Category: "go_build", ReasonKey: "t_sysops_def_reason_gobuild", Exists: true},
				{Path: `C:\Users\demo\AppData\Local\Programs\agent_deck`, Category: "agent_deck", ReasonKey: "t_sysops_def_reason_agentdeck", Exists: true},
			}
			recs = wintweak.MarkRecommendedExclusionStatus(recs, existing)
			st.DefenderState = wintweak.DefenderExclusionState{
				Supported:  true,
				Exclusions: existing,
			}
			st.DefenderRecs = recs
			for _, r := range recs {
				if r.Exists && !r.AlreadyExcluded {
					st.DefenderChecked[r.Path] = true
				}
			}
			st.DefenderLoaded = true
			m.bumpDefender()
		}
		if notify {
			m.toast(i18n.T("t_sysops_def_title"), i18n.T("t_nav_demo_badge"), "info")
		}
		return
	}

	st.DefenderLoading = true
	m.bumpDefender()
	folders := m.collectWorkspaceFoldersForDefender()
	uistore.RunLatest(
		&st.DefenderRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) defenderLoadResult {
			state := wintweak.ListDefenderExclusions(ctx)
			recs := wintweak.RecommendedDevExclusions(folders)
			recs = wintweak.MarkRecommendedExclusionStatus(recs, state.Exclusions)
			return defenderLoadResult{state: state, recs: recs}
		},
		func(res defenderLoadResult) {
			st.DefenderLoading = false
			st.DefenderLoaded = true
			st.DefenderState = res.state
			st.DefenderRecs = res.recs
			for _, r := range res.recs {
				if r.AlreadyExcluded {
					delete(st.DefenderChecked, r.Path)
				} else if r.Exists && len(st.DefenderChecked) == 0 {
					st.DefenderChecked[r.Path] = true
				}
			}
			m.bumpDefender()
			if notify {
				m.toast(i18n.T("t_sysops_def_title"), i18n.T("t_sysops_def_btn_refresh"), "info")
			}
		},
	)
}

// PickDefenderCustomDir 弹出原生目录选择器填充自定义排除目录输入框。
func (m *Module) PickDefenderCustomDir() {
	st := m.ensureSysOpsUI()
	if m.isDemo() || m.disableDesktop() {
		return
	}
	var parent *mygo.Window
	if m.host != nil {
		parent = m.host.Window()
	}
	title := i18n.T("t_sysops_def_btn_pick_dir")
	go func() {
		dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    parent,
			Title:     title,
			Directory: true,
		})
		if err != nil || len(dirs) == 0 {
			return
		}
		picked := strings.TrimSpace(dirs[0])
		if picked == "" {
			return
		}
		m.updateUI(func() {
			st.DefenderCustomDraft = picked
			m.defenderRev.Bump()
		})
	}()
}

// AddCustomDefenderCandidate 将自定义目录加入待应用排除候选清单并默认勾选。
func (m *Module) AddCustomDefenderCandidate() {
	st := m.ensureSysOpsUI()
	p := strings.TrimSpace(st.DefenderCustomDraft)
	if p == "" {
		return
	}
	p = filepath.Clean(p)
	for _, r := range st.DefenderRecs {
		if strings.EqualFold(r.Path, p) {
			st.DefenderChecked[r.Path] = true
			st.DefenderCustomDraft = ""
			m.defenderRev.Bump()
			return
		}
	}
	exists := true
	if !m.isDemo() {
		info, err := os.Stat(p)
		exists = err == nil && info.IsDir()
	}
	rec := wintweak.RecommendedExclusion{
		Path:      p,
		Category:  "workspace",
		ReasonKey: "t_sysops_def_reason_workspace",
		Exists:    exists,
	}
	st.DefenderRecs = append([]wintweak.RecommendedExclusion{rec}, st.DefenderRecs...)
	st.DefenderRecs = wintweak.MarkRecommendedExclusionStatus(st.DefenderRecs, st.DefenderState.Exclusions)
	st.DefenderChecked[p] = true
	st.DefenderCustomDraft = ""
	m.defenderRev.Bump()
}

func (m *Module) selectedDefenderAddPaths() []string {
	st := m.ensureSysOpsUI()
	var out []string
	for _, r := range st.DefenderRecs {
		if !r.AlreadyExcluded && st.DefenderChecked[r.Path] {
			out = append(out, r.Path)
		}
	}
	return out
}

// RequestApplyCheckedDefenderExclusions 弹窗确认后通过单次 UAC 批量写入所选排除目录。
func (m *Module) RequestApplyCheckedDefenderExclusions() {
	st := m.ensureSysOpsUI()
	if st.DefenderBusy {
		return
	}
	toAdd := m.selectedDefenderAddPaths()
	if len(toAdd) == 0 {
		m.toast(i18n.T("t_sysops_def_title"), i18n.T("t_sysops_def_select_hint"), "info")
		return
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.T("t_sysops_def_confirm_apply_title"),
		Message: i18n.Tf("t_sysops_def_confirm_apply_msg", i18n.Args{
			"count": len(toAdd),
			"paths": strings.Join(toAdd, "\n"),
		}),
		ConfirmLabel: i18n.Tf("t_sysops_def_btn_apply_checked", i18n.Args{"count": len(toAdd)}),
		Danger:       false,
		OnConfirm: func() {
			m.applyDefenderExclusionsAsync(toAdd, nil)
		},
	})
}

// RequestRemoveDefenderExclusion 弹窗确认后先留档快照再移除单条 Defender 排除目录。
func (m *Module) RequestRemoveDefenderExclusion(path string) {
	st := m.ensureSysOpsUI()
	if st.DefenderBusy || strings.TrimSpace(path) == "" {
		return
	}
	target := strings.TrimSpace(path)
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_sysops_def_confirm_remove_title"),
		Message:      i18n.Tf("t_sysops_def_confirm_remove_msg", i18n.Args{"path": target}),
		ConfirmLabel: i18n.T("t_sysops_def_btn_remove"),
		Danger:       true,
		OnConfirm: func() {
			m.applyDefenderExclusionsAsync(nil, []string{target})
		},
	})
}

func (m *Module) applyDefenderExclusionsAsync(addPaths, removePaths []string) {
	st := m.ensureSysOpsUI()
	if m.isDemo() {
		st.DefenderDemoBefore = append([]string(nil), st.DefenderState.Exclusions...)
		remSet := map[string]bool{}
		for _, r := range removePaths {
			remSet[strings.ToLower(r)] = true
		}
		var next []string
		seen := map[string]bool{}
		for _, cur := range st.DefenderState.Exclusions {
			k := strings.ToLower(cur)
			if remSet[k] || seen[k] {
				continue
			}
			seen[k] = true
			next = append(next, cur)
		}
		for _, add := range addPaths {
			k := strings.ToLower(add)
			if !seen[k] {
				seen[k] = true
				next = append(next, add)
			}
			delete(st.DefenderChecked, add)
		}
		st.DefenderState.Exclusions = next
		st.DefenderRecs = wintweak.MarkRecommendedExclusionStatus(st.DefenderRecs, next)
		st.DefenderLastSnapPath = "demo://defender/prev"
		m.bumpDefender()
		if len(addPaths) > 0 {
			m.toast(i18n.T("t_sysops_def_title"), i18n.Tf("t_sysops_def_toast_applied", i18n.Args{"count": len(addPaths)}), "success")
		} else if len(removePaths) > 0 {
			m.toast(i18n.T("t_sysops_def_title"), i18n.Tf("t_sysops_def_toast_removed", i18n.Args{"path": removePaths[0]}), "success")
		}
		return
	}

	st.DefenderBusy = true
	m.bumpDefender()
	snapDir := m.snapDir()
	dataDir := m.dataDir()
	adds := append([]string(nil), addPaths...)
	rems := append([]string(nil), removePaths...)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		res, err := wintweak.ApplyDefenderExclusions(ctx, adds, rems, snapDir)
		if err == nil && res.SnapshotMeta.SnapPath != "" && dataDir != "" {
			_, _ = appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:     "wintweak",
				Action:       "defender_exclusions",
				ActionCode:   "defender_exclusions",
				AgentID:      "win11_tweak",
				AgentName:    "Windows Defender",
				TargetPath:   wintweak.DefenderExclusionTargetPath,
				SnapshotPath: res.SnapshotMeta.SnapPath,
				Files: []appcfg.RollbackFileEntry{{
					TargetPath:    wintweak.DefenderExclusionTargetPath,
					SnapshotPath:  res.SnapshotMeta.SnapPath,
					ExistedBefore: true,
					Kind:          wintweak.RollbackKindDefenderExclusions,
				}},
				Summary:     fmt.Sprintf("+%d / -%d Defender exclusions", len(adds), len(rems)),
				CanRollback: true,
			})
		}
		m.updateUI(func() {
			st.DefenderBusy = false
			if m.host != nil {
				m.host.RefreshChangeLogs()
			}
			if err != nil {
				m.bumpDefender()
				m.toast(i18n.T("t_sysops_def_toast_failed"), i18n.FormatError(err), "error")
				return
			}
			if res.SnapshotMeta.SnapPath != "" {
				st.DefenderLastSnapPath = res.SnapshotMeta.SnapPath
			}
			for _, add := range adds {
				delete(st.DefenderChecked, add)
			}
			m.bumpDefender()
			if len(adds) > 0 {
				m.toast(i18n.T("t_sysops_def_title"), i18n.Tf("t_sysops_def_toast_applied", i18n.Args{"count": len(adds)}), "success")
			} else if len(rems) > 0 {
				m.toast(i18n.T("t_sysops_def_title"), i18n.Tf("t_sysops_def_toast_removed", i18n.Args{"path": rems[0]}), "success")
			}
			m.RefreshDefenderExclusionsAsync(false)
		})
	}()
}

// RequestRollbackDefenderExclusions 弹窗确认后回滚上一次 Defender 排除列表变更。
func (m *Module) RequestRollbackDefenderExclusions() {
	st := m.ensureSysOpsUI()
	if st.DefenderBusy || st.DefenderLastSnapPath == "" {
		return
	}
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_sysops_def_confirm_rollback_title"),
		Message:      i18n.T("t_sysops_def_confirm_rollback_msg"),
		ConfirmLabel: i18n.T("t_sysops_def_btn_rollback"),
		Danger:       false,
		OnConfirm: func() {
			m.rollbackDefenderExclusionsAsync()
		},
	})
}

func (m *Module) rollbackDefenderExclusionsAsync() {
	st := m.ensureSysOpsUI()
	if m.isDemo() {
		if len(st.DefenderDemoBefore) > 0 {
			st.DefenderState.Exclusions = append([]string(nil), st.DefenderDemoBefore...)
			st.DefenderRecs = wintweak.MarkRecommendedExclusionStatus(st.DefenderRecs, st.DefenderState.Exclusions)
		}
		st.DefenderLastSnapPath = ""
		m.bumpDefender()
		m.toast(i18n.T("t_sysops_def_title"), i18n.T("t_sysops_def_toast_rollback"), "success")
		return
	}
	st.DefenderBusy = true
	m.bumpDefender()
	snapPath := st.DefenderLastSnapPath
	snapDir := m.snapDir()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, err := wintweak.RestoreDefenderExclusionsFromSnapshot(ctx, snapPath, snapDir)
		m.updateUI(func() {
			st.DefenderBusy = false
			if err != nil {
				m.bumpDefender()
				m.toast(i18n.T("t_sysops_def_toast_failed"), i18n.FormatError(err), "error")
				return
			}
			st.DefenderLastSnapPath = ""
			m.bumpDefender()
			m.toast(i18n.T("t_sysops_def_title"), i18n.T("t_sysops_def_toast_rollback"), "success")
			m.RefreshDefenderExclusionsAsync(false)
		})
	}()
}

// --- 2. Windows 开机启动项治理 ---

type startupLoadResult struct {
	items []wintweak.StartupItem
	err   error
}

func (m *Module) ensureStartupItemsLoaded() {
	st := m.ensureSysOpsUI()
	if st.StartupLoaded || st.StartupLoading {
		return
	}
	m.RefreshStartupItemsAsync(false)
}

// RefreshStartupItemsAsync 异步枚举注册表 Run 与 Startup 文件夹开机启动项。
func (m *Module) RefreshStartupItemsAsync(notify bool) {
	st := m.ensureSysOpsUI()
	if m.isDemo() {
		if !st.StartupLoaded {
			st.StartupItems = []wintweak.StartupItem{
				{
					ID:          "reg:user:agentdeck",
					Name:        "AgentDeck",
					Command:     `"%LOCALAPPDATA%\Programs\agent_deck\agent_deck.exe" --tray`,
					Location:    `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`,
					Scope:       wintweak.StartupScopeUser,
					Source:      wintweak.StartupSourceRegistryRun,
					Enabled:     true,
					RegistryKey: `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`,
				},
				{
					ID:          "reg:user:onedrive",
					Name:        "OneDrive",
					Command:     `"C:\Users\demo\AppData\Local\Microsoft\OneDrive\OneDrive.exe" /background`,
					Location:    `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`,
					Scope:       wintweak.StartupScopeUser,
					Source:      wintweak.StartupSourceRegistryRun,
					Enabled:     false,
					RegistryKey: `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`,
				},
				{
					ID:       "folder:user:docker.lnk",
					Name:     "Docker Desktop.lnk",
					Command:  `C:\Users\demo\AppData\Roaming\Microsoft\Windows\Start Menu\Programs\Startup\Docker Desktop.lnk`,
					Location: `C:\Users\demo\AppData\Roaming\Microsoft\Windows\Start Menu\Programs\Startup`,
					Scope:    wintweak.StartupScopeUser,
					Source:   wintweak.StartupSourceStartupFolder,
					Enabled:  true,
					FilePath: `C:\Users\demo\AppData\Roaming\Microsoft\Windows\Start Menu\Programs\Startup\Docker Desktop.lnk`,
				},
				{
					ID:          "reg:machine:securityhealth",
					Name:        "SecurityHealth",
					Command:     `%windir%\system32\SecurityHealthSystray.exe`,
					Location:    `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Run`,
					Scope:       wintweak.StartupScopeMachine,
					Source:      wintweak.StartupSourceRegistryRun,
					Enabled:     true,
					RegistryKey: `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Run`,
				},
			}
			st.StartupLoaded = true
			m.bumpStartup()
		}
		if notify {
			m.toast(i18n.T("t_sysops_start_title"), i18n.T("t_nav_demo_badge"), "info")
		}
		return
	}

	st.StartupLoading = true
	st.StartupErr = ""
	m.bumpStartup()
	uistore.RunLatest(
		&st.StartupRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) startupLoadResult {
			items, err := wintweak.ListStartupItems(ctx)
			return startupLoadResult{items: items, err: err}
		},
		func(res startupLoadResult) {
			st.StartupLoading = false
			st.StartupLoaded = true
			st.StartupItems = res.items
			if res.err != nil {
				st.StartupErr = res.err.Error()
			}
			m.bumpStartup()
			if notify && res.err == nil {
				m.toast(i18n.T("t_sysops_start_title"), i18n.T("t_sysops_start_btn_refresh"), "info")
			}
		},
	)
}

// RequestToggleStartupItem 弹窗确认后可逆禁用或恢复单条开机启动项。
func (m *Module) RequestToggleStartupItem(item wintweak.StartupItem, targetEnabled bool) {
	st := m.ensureSysOpsUI()
	if st.StartupBusyID != "" {
		return
	}
	scopeLbl := i18n.T("t_sysops_start_scope_user")
	if item.Scope == wintweak.StartupScopeMachine {
		scopeLbl = i18n.T("t_sysops_start_scope_machine")
	}
	titleKey := "t_sysops_start_confirm_disable_title"
	msgKey := "t_sysops_start_confirm_disable_msg"
	btnKey := "t_sysops_start_btn_disable"
	danger := true
	if targetEnabled {
		titleKey = "t_sysops_start_confirm_enable_title"
		msgKey = "t_sysops_start_confirm_enable_msg"
		btnKey = "t_sysops_start_btn_enable"
		danger = false
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf(titleKey, i18n.Args{"name": item.Name}),
		Message: i18n.Tf(msgKey, i18n.Args{
			"name":  item.Name,
			"scope": scopeLbl,
			"loc":   item.Location,
		}),
		ConfirmLabel: i18n.T(btnKey),
		Danger:       danger,
		OnConfirm: func() {
			m.toggleStartupItemAsync(item, targetEnabled)
		},
	})
}

func (m *Module) toggleStartupItemAsync(item wintweak.StartupItem, targetEnabled bool) {
	st := m.ensureSysOpsUI()
	stateLbl := i18n.T("t_sysops_start_status_disabled")
	if targetEnabled {
		stateLbl = i18n.T("t_sysops_start_status_enabled")
	}
	if m.isDemo() {
		for i := range st.StartupItems {
			if st.StartupItems[i].ID == item.ID {
				st.StartupDemoUndoID = item.ID
				st.StartupDemoUndoPrev = st.StartupItems[i].Enabled
				st.StartupItems[i].Enabled = targetEnabled
				st.StartupLastSnapPath = "demo://startup/prev"
				break
			}
		}
		m.bumpStartup()
		m.toast(
			i18n.T("t_sysops_start_title"),
			i18n.Tf("t_sysops_start_toast_toggled", i18n.Args{"name": item.Name, "state": stateLbl}),
			"success",
		)
		return
	}

	st.StartupBusyID = item.ID
	m.bumpStartup()
	snapDir := m.snapDir()
	dataDir := m.dataDir()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		meta, err := wintweak.SetStartupItemEnabled(ctx, item, targetEnabled, snapDir)
		if err == nil && meta.SnapPath != "" && dataDir != "" {
			_, _ = appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:     "wintweak",
				Action:       "startup_toggle",
				ActionCode:   "startup_toggle",
				AgentID:      "win11_tweak",
				AgentName:    "Windows Startup",
				TargetPath:   wintweak.StartupItemTargetPath,
				SnapshotPath: meta.SnapPath,
				Files: []appcfg.RollbackFileEntry{{
					TargetPath:    wintweak.StartupItemTargetPath,
					SnapshotPath:  meta.SnapPath,
					ExistedBefore: true,
					Kind:          wintweak.RollbackKindStartupItem,
				}},
				Summary:     fmt.Sprintf("%s -> enabled=%v", item.Name, targetEnabled),
				CanRollback: true,
			})
		}
		m.updateUI(func() {
			st.StartupBusyID = ""
			if m.host != nil {
				m.host.RefreshChangeLogs()
			}
			if err != nil {
				m.bumpStartup()
				m.toast(i18n.T("t_sysops_start_toast_failed"), i18n.FormatError(err), "error")
				return
			}
			if meta.SnapPath != "" {
				st.StartupLastSnapPath = meta.SnapPath
			}
			m.bumpStartup()
			m.toast(
				i18n.T("t_sysops_start_title"),
				i18n.Tf("t_sysops_start_toast_toggled", i18n.Args{"name": item.Name, "state": stateLbl}),
				"success",
			)
			m.RefreshStartupItemsAsync(false)
		})
	}()
}

// UndoLastStartupToggleAsync 撤销最近一次开机启动项的启停变更。
func (m *Module) UndoLastStartupToggleAsync() {
	st := m.ensureSysOpsUI()
	if st.StartupBusyID != "" || st.StartupLastSnapPath == "" {
		return
	}
	if m.isDemo() {
		for i := range st.StartupItems {
			if st.StartupItems[i].ID == st.StartupDemoUndoID {
				st.StartupItems[i].Enabled = st.StartupDemoUndoPrev
				break
			}
		}
		st.StartupLastSnapPath = ""
		m.bumpStartup()
		m.toast(i18n.T("t_sysops_start_title"), i18n.T("t_sysops_start_toast_undone"), "success")
		return
	}
	st.StartupBusyID = "__undo__"
	m.bumpStartup()
	snapPath := st.StartupLastSnapPath
	snapDir := m.snapDir()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		_, err := wintweak.RestoreStartupItemFromSnapshot(ctx, snapPath, snapDir)
		m.updateUI(func() {
			st.StartupBusyID = ""
			if err != nil {
				m.bumpStartup()
				m.toast(i18n.T("t_sysops_start_toast_failed"), i18n.FormatError(err), "error")
				return
			}
			st.StartupLastSnapPath = ""
			m.bumpStartup()
			m.toast(i18n.T("t_sysops_start_title"), i18n.T("t_sysops_start_toast_undone"), "success")
			m.RefreshStartupItemsAsync(false)
		})
	}()
}
