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
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/win_tweak"
	"github.com/egoist/mygo"
)

const (
	winTweakTabOverview = 0 // 场景预设与概览
	winTweakTabUI       = 1 // 界面与资源管理器
	winTweakTabPrivacy  = 2 // 隐私、AI 与更新
	winTweakTabSystem   = 3 // 开发、性能与底层
	winTweakTabApps     = 4 // 应用与软件
	winTweakTabTools    = 5 // 空间回收、工具与快照
	winTweakTabDefender = 6 // Defender 开发者排除
	winTweakTabStartup  = 7 // 开机启动项治理
	winTweakTabAdvisor  = 8 // 6 维全面体检与安全优化闭环
)

type winTweakState struct {
	Svc             *wintweak.Service
	DemoBackend     *wintweak.MemoryBackend
	Report          wintweak.ScanReport
	Snapshots       []wintweak.SnapshotEntry
	Scanning        bool
	Busy            bool
	BusyLabel       string
	BusySpecID      string
	BusyPresetID    string
	BusySnapID      string
	BusyToolID      string
	Tab             int
	RiskFilter      string
	AppXCatFilter   string
	Expanded        map[string]bool
	AppXIncludeProv bool
	PendingEffect   wintweak.EffectTiming
	DemoSnapshotSeq int
	DemoSnapStore   map[string]map[string]string

	// 多选批量操作选区状态
	SelectedTweaks   uistore.SelectionSet
	SelectedAppX     uistore.SelectionSet
	SelectedSoftware uistore.SelectionSet
}

func defaultWinTweakState() winTweakState {
	return winTweakState{
		RiskFilter:    "all",
		AppXCatFilter: "all",
		Expanded:      map[string]bool{},
		DemoSnapStore: map[string]map[string]string{},
	}
}

// IsLoading 返回模块当前是否处于扫描或应用/回滚执行中。
func (m *Module) IsLoading() bool {
	if m.wtWS.Scanning || m.wtWS.Busy {
		return true
	}
	if m.sysOps != nil && (m.sysOps.DefenderLoading || m.sysOps.DefenderBusy || m.sysOps.StartupLoading || m.sysOps.StartupBusyID != "" || m.sysOps.StartupBatchBusy || m.sysOps.IMELoading || m.sysOps.IMEBusy) {
		return true
	}
	if m.advisor != nil && (m.advisor.Scanning || m.advisor.Applying || m.advisor.RollingBack) {
		return true
	}
	return false
}

func (m *Module) clearWinTweakBusy() {
	m.wtWS.Busy = false
	m.wtWS.BusyLabel = ""
	m.wtWS.BusySpecID = ""
	m.wtWS.BusyPresetID = ""
	m.wtWS.BusySnapID = ""
	m.wtWS.BusyToolID = ""
}

func (m *Module) initWinTweakDemo() {
	mem := wintweak.NewDemoBackend()
	svc := wintweak.NewService(mem, "", "", 20)
	rep := svc.Scan(context.Background())

	now := time.Now().UTC()
	demoSnaps := []wintweak.SnapshotEntry{
		{
			Meta: appcfg.SnapshotMeta{
				ID:        "demo_wt_snap_1",
				AgentID:   "win11_tweak",
				SnapPath:  "demo://wintweak/dev_power",
				CreatedAt: now.Add(-25 * time.Minute),
			},
			ActionTitle: i18n.T("t_wintweak_preset_dev_power_title"),
			ChangeCount: 4,
			SystemBuild: rep.System.FullBuild,
			DiffPreview: i18n.T("t_wintweak_msg_demo_snap_diff"),
		},
		{
			Meta: appcfg.SnapshotMeta{
				ID:         "demo_wt_baseline",
				AgentID:    "win11_tweak",
				SnapPath:   "demo://wintweak/baseline",
				CreatedAt:  now.Add(-2 * time.Hour),
				IsBaseline: true,
			},
			ActionTitle: i18n.T("t_wintweak_snapshot_baseline_title"),
			ChangeCount: 6,
			SystemBuild: rep.System.FullBuild,
			DiffPreview: i18n.T("t_wintweak_msg_demo_baseline_diff"),
		},
	}

	snapStore := map[string]map[string]string{
		"demo://wintweak/dev_power": {
			"classic_context_menu": "modern",
			"enable_long_paths":    "disabled",
		},
		"demo://wintweak/baseline": {
			"classic_context_menu": "modern",
			"show_file_ext":        "disabled",
			"explorer_launch_to":   "home",
			"taskbar_end_task":     "disabled",
			"enable_long_paths":    "disabled",
			"enable_dev_mode":      "disabled",
		},
	}

	m.wtWS.DemoBackend = mem
	m.wtWS.Svc = svc
	m.wtWS.Report = rep
	m.wtWS.Snapshots = demoSnaps
	m.wtWS.DemoSnapStore = snapStore
}

func (m *Module) refreshDemoWinTweakLocalized() {
	if m.wtWS.Svc == nil {
		m.initWinTweakDemo()
		return
	}
	m.wtWS.Report = m.wtWS.Svc.Scan(context.Background())
	for i := range m.wtWS.Snapshots {
		if m.wtWS.Snapshots[i].Meta.IsBaseline {
			m.wtWS.Snapshots[i].ActionTitle = i18n.T("t_wintweak_snapshot_baseline_title")
			m.wtWS.Snapshots[i].DiffPreview = i18n.T("t_wintweak_msg_demo_baseline_diff")
		} else if m.wtWS.Snapshots[i].Meta.ID == "demo_wt_snap_1" {
			m.wtWS.Snapshots[i].ActionTitle = i18n.T("t_wintweak_preset_dev_power_title")
			m.wtWS.Snapshots[i].DiffPreview = i18n.T("t_wintweak_msg_demo_snap_diff")
		}
	}
}

func (m *Module) initWinTweakReal() {
	maxKeep := m.config().EffectiveMaxSnapshots()
	snapDir := m.snapDir()
	dataDir := m.dataDir()
	m.wtWS.Svc = wintweak.NewService(wintweak.NewPlatformBackend(), snapDir, dataDir, maxKeep)
	if snapDir != "" {
		m.wtWS.Snapshots = wintweak.ListTweakSnapshots(snapDir)
	}
}

// EnsureScanned 确保进入页面时已触发过一次全量状态探测。
func (m *Module) EnsureScanned() {
	if m.isDemo() {
		if len(m.wtWS.Report.States) == 0 {
			m.initWinTweakDemo()
		}
		return
	}
	if m.wtWS.Svc == nil {
		m.initWinTweakReal()
	}
	if len(m.wtWS.Report.States) > 0 || m.wtWS.Scanning {
		return
	}
	m.ScanWinTweakAsync(false)
}

// ScanWinTweakAsync 在后台协程全量探测 Windows 软硬件态势、调优项状态、AppX 与 WinGet 软件。
func (m *Module) ScanWinTweakAsync(notify bool) {
	if m.isDemo() {
		if m.wtWS.Svc == nil {
			m.initWinTweakDemo()
		} else {
			m.wtWS.Report = m.wtWS.Svc.Scan(context.Background())
		}
		m.bumpAll()
		if notify {
			m.toast(i18n.T("t_nav_demo_badge"), i18n.Tf("t_wintweak_ui_scanned_ms", i18n.Args{"ms": m.wtWS.Report.ElapsedMs}), "info")
		}
		return
	}
	if m.wtWS.Scanning {
		return
	}
	if m.wtWS.Svc == nil {
		m.initWinTweakReal()
	}
	m.wtWS.Scanning = true
	m.bumpHeader()
	svc := m.wtWS.Svc
	snapDir := m.snapDir()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		rep := svc.Scan(ctx)
		snaps := wintweak.ListTweakSnapshots(snapDir)
		m.updateUI(func() {
			m.wtWS.Scanning = false
			m.wtWS.Report = rep
			m.wtWS.Snapshots = snaps
			m.bumpAll()
			if notify {
				if rep.ScanError != "" {
					m.toast(i18n.T("t_nav_module_wintweak"), rep.ScanError, "warning")
				} else {
					m.toast(i18n.T("t_nav_module_wintweak"), i18n.Tf("t_wintweak_ui_scanned_ms", i18n.Args{"ms": rep.ElapsedMs}), "success")
				}
			}
		})
	}()
}

// RequestApplyWinTweakSingle 处理用户点击某条调优项的切换操作（中/高风险或需提权项强制二次确认）。
func (m *Module) RequestApplyWinTweakSingle(spec wintweak.TweakSpec, targetVal string) {
	if m.wtWS.Busy {
		return
	}
	st := m.wtWS.Report.States[spec.ID]
	if !st.Supported && spec.MinBuild > 0 {
		m.toast(spec.Title, i18n.Tf("t_wintweak_msg_build_too_low", i18n.Args{
			"current": m.wtWS.Report.System.BuildNumber,
			"min":     spec.MinBuild,
		}), "warning")
		return
	}
	if st.CurrentValue == targetVal {
		return
	}

	title := fmt.Sprintf("%s -> %s", spec.Title, spec.OptionLabel(targetVal))
	items := []wintweak.PresetItem{{SpecID: spec.ID, Value: targetVal}}
	needsUAC := spec.Scope == wintweak.ScopeMachine && !m.wtWS.Report.System.IsAdmin

	// 低风险且无需提权的用户态项可直接写入（仍强制先留档快照）；中/高风险或需 UAC 项弹窗明确展示原理与警示
	if spec.Risk == wintweak.RiskLow && !needsUAC {
		m.applyWinTweakBatchAsync(title, items, spec.ID, "")
		return
	}

	var msg strings.Builder
	msg.WriteString(i18n.Tf("t_wintweak_msg_confirm_single_head", i18n.Args{
		"title":  spec.Title,
		"before": st.CurrentLabel,
		"after":  spec.OptionLabel(targetVal),
	}))
	msg.WriteString(i18n.Tf("t_wintweak_msg_confirm_target", i18n.Args{"target": spec.InspectSummary}))
	msg.WriteString(i18n.Tf("t_wintweak_msg_confirm_effect", i18n.Args{"effect": wintweak.EffectLabel(spec.Effect)}))
	if needsUAC {
		msg.WriteString(i18n.T("t_wintweak_msg_confirm_uac_single"))
	}
	if spec.Warning != "" {
		msg.WriteString(i18n.Tf("t_wintweak_msg_confirm_warning", i18n.Args{"warning": spec.Warning}))
	}
	msg.WriteString(i18n.T("t_wintweak_msg_confirm_backup_note"))

	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_wintweak_msg_confirm_single_title"),
		Message:      msg.String(),
		ConfirmLabel: i18n.T("t_wintweak_msg_btn_backup_apply"),
		Danger:       spec.Risk == wintweak.RiskHigh,
		OnConfirm: func() {
			m.applyWinTweakBatchAsync(title, items, spec.ID, "")
		},
	})
}

// RequestApplyWinTweakPreset 预览场景预设全部变动项，用户确认后一次性原子留档并批量应用。
func (m *Module) RequestApplyWinTweakPreset(preset wintweak.PresetSpec) {
	if m.wtWS.Busy {
		return
	}
	plan := wintweak.PreviewPlan(m.wtWS.Report.States, preset.Items)
	active := make([]wintweak.PlannedChange, 0, len(plan))
	needsAdmin := false
	for _, ch := range plan {
		if ch.NoOp {
			continue
		}
		active = append(active, ch)
		if ch.Spec.Scope == wintweak.ScopeMachine {
			needsAdmin = true
		}
	}
	if len(active) == 0 {
		m.toast(preset.Title, i18n.T("t_wintweak_msg_preset_noop"), "info")
		return
	}

	var msg strings.Builder
	msg.WriteString(i18n.Tf("t_wintweak_msg_confirm_preset_head", i18n.Args{
		"title": preset.Title,
		"count": len(active),
	}))
	limit := 8
	for i, ch := range active {
		if i >= limit {
			msg.WriteString(i18n.Tf("t_wintweak_msg_confirm_preset_more", i18n.Args{"count": len(active) - limit}))
			break
		}
		msg.WriteString(fmt.Sprintf("• %s: %s -> %s\n", ch.Spec.Title, ch.BeforeLabel, ch.AfterLabel))
	}
	if needsAdmin && !m.wtWS.Report.System.IsAdmin {
		msg.WriteString(i18n.T("t_wintweak_msg_confirm_uac_batch"))
	}
	msg.WriteString(i18n.T("t_wintweak_msg_confirm_batch_backup"))

	items := append([]wintweak.PresetItem(nil), preset.Items...)
	m.confirm(host.ConfirmSpec{
		Title:        i18n.Tf("t_wintweak_msg_confirm_preset_title", i18n.Args{"title": preset.Title}),
		Message:      msg.String(),
		ConfirmLabel: i18n.Tf("t_wintweak_msg_btn_backup_apply_count", i18n.Args{"count": len(active)}),
		Danger:       preset.Risk == wintweak.RiskHigh,
		OnConfirm: func() {
			m.applyWinTweakBatchAsync(preset.Title, items, "", preset.ID)
		},
	})
}

func (m *Module) applyWinTweakBatchAsync(title string, items []wintweak.PresetItem, specID, presetID string) {
	if m.wtWS.Svc == nil {
		if m.isDemo() {
			m.initWinTweakDemo()
		} else {
			m.initWinTweakReal()
		}
	}

	if m.isDemo() {
		plan := wintweak.PreviewPlan(m.wtWS.Report.States, items)
		beforeMap := map[string]string{}
		for _, ch := range plan {
			if !ch.NoOp {
				beforeMap[ch.Spec.ID] = ch.BeforeValue
			}
		}
		res, err := m.wtWS.Svc.ApplyBatch(context.Background(), m.wtWS.Report.System, m.wtWS.Report.States, title, items)
		if err != nil {
			m.toast(i18n.T("t_wintweak_msg_demo_apply_failed"), i18n.FormatError(err), "error")
			return
		}
		demoSpecIDs := collectAffectedSpecIDs(items, res.AppliedChanges)
		m.mergeIncrementalTweakStatesLocked(m.wtWS.Svc.ProbeSpecs(context.Background(), m.wtWS.Report.System, demoSpecIDs))
		if res.AppliedCount > 0 {
			m.wtWS.DemoSnapshotSeq++
			snapKey := fmt.Sprintf("demo://wintweak/snap_%d", m.wtWS.DemoSnapshotSeq)
			if m.wtWS.DemoSnapStore == nil {
				m.wtWS.DemoSnapStore = map[string]map[string]string{}
			}
			m.wtWS.DemoSnapStore[snapKey] = beforeMap
			entry := wintweak.SnapshotEntry{
				Meta: appcfg.SnapshotMeta{
					ID:        fmt.Sprintf("demo_wt_%d", m.wtWS.DemoSnapshotSeq),
					AgentID:   "win11_tweak",
					SnapPath:  snapKey,
					CreatedAt: time.Now().UTC(),
				},
				ActionTitle: title,
				ChangeCount: res.AppliedCount,
				SystemBuild: m.wtWS.Report.System.FullBuild,
				DiffPreview: res.DiffPreview,
			}
			m.wtWS.Snapshots = append([]wintweak.SnapshotEntry{entry}, m.wtWS.Snapshots...)
			if m.host != nil {
				m.host.RecordChange(appcfg.ChangeRecord{
					ID:           fmt.Sprintf("demo-wt-chg-%d", m.wtWS.DemoSnapshotSeq),
					Timestamp:    time.Now().UTC(),
					Category:     "wintweak",
					Action:       i18n.T("t_wintweak_changelog_action_apply"),
					ActionCode:   "wintweak_apply",
					AgentID:      "win11_tweak",
					AgentName:    i18n.T("t_wintweak_changelog_agent_name"),
					EnvID:        "windows",
					EnvLabel:     m.wtWS.Report.System.OSName,
					TargetPath:   wintweak.SnapshotBucketTargetPath,
					SnapshotPath: snapKey,
					Summary:      title,
					AddedLines:   res.AppliedCount,
					RemovedLines: res.AppliedCount,
					DiffPreview:  res.DiffPreview,
					CanRollback:  true,
				})
			}
			m.updatePendingEffectFromResult(res)
			m.bumpAll()
			m.toast(
				i18n.T("t_wintweak_msg_demo_applied_title"),
				i18n.Tf("t_wintweak_msg_demo_applied_desc", i18n.Args{"title": title, "count": res.AppliedCount}),
				"success",
			)
		}
		return
	}

	m.wtWS.Busy = true
	m.wtWS.BusySpecID = specID
	m.wtWS.BusyPresetID = presetID
	m.wtWS.BusyLabel = i18n.Tf("t_wintweak_ui_busy_applying", i18n.Args{"title": title})
	m.bumpAll()
	svc := m.wtWS.Svc
	sys := m.wtWS.Report.System
	statesCopy := make(map[string]wintweak.TweakState, len(m.wtWS.Report.States))
	for k, v := range m.wtWS.Report.States {
		statesCopy[k] = v
	}
	snapDir := m.snapDir()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		res, err := svc.ApplyBatch(ctx, sys, statesCopy, title, items)
		affectedIDs := collectAffectedSpecIDs(items, res.AppliedChanges)
		updatedStates := svc.ProbeSpecs(ctx, sys, affectedIDs)
		snaps := wintweak.ListTweakSnapshots(snapDir)
		m.updateUI(func() {
			m.clearWinTweakBusy()
			m.mergeIncrementalTweakStatesLocked(updatedStates)
			m.wtWS.Snapshots = snaps
			if m.host != nil {
				m.host.RefreshChangeLogs()
			}
			if err != nil {
				m.bumpAll()
				m.toast(i18n.T("t_wintweak_msg_apply_failed"), i18n.FormatError(err), "error")
				return
			}
			m.updatePendingEffectFromResult(res)
			m.bumpAll()
			descKey := "t_wintweak_msg_applied_desc"
			if res.BaselineCreated {
				descKey = "t_wintweak_msg_applied_desc_baseline"
			}
			m.toast(title, i18n.Tf(descKey, i18n.Args{"count": res.AppliedCount}), "success")
		})
	}()
}

func collectAffectedSpecIDs(items []wintweak.PresetItem, changes []wintweak.SnapshotChange) []string {
	ids := make([]string, 0, len(items)+len(changes))
	seen := make(map[string]bool, len(items)+len(changes))
	for _, it := range items {
		if it.SpecID != "" && !seen[it.SpecID] {
			seen[it.SpecID] = true
			ids = append(ids, it.SpecID)
		}
	}
	for _, ch := range changes {
		if ch.SpecID != "" && !seen[ch.SpecID] {
			seen[ch.SpecID] = true
			ids = append(ids, ch.SpecID)
		}
	}
	return ids
}

func (m *Module) mergeIncrementalTweakStatesLocked(updated map[string]wintweak.TweakState) {
	if len(updated) == 0 {
		return
	}
	if m.wtWS.Report.States == nil {
		m.wtWS.Report.States = make(map[string]wintweak.TweakState, len(updated))
	}
	for id, st := range updated {
		m.wtWS.Report.States[id] = st
	}
	if st, ok := updated["disable_ucpd"]; ok && st.Supported {
		m.wtWS.Report.System.UCPDServiceDisabled = st.CurrentValue == "disabled"
		if m.wtWS.Report.System.UCPDServiceDisabled {
			m.wtWS.Report.System.UCPDStatusLabel = i18n.T("t_wintweak_status_ucpd_disabled_reg")
		} else {
			m.wtWS.Report.System.UCPDStatusLabel = i18n.T("t_wintweak_status_ucpd_enabled_default")
		}
	}
	m.wtWS.Report.ScannedAt = time.Now()
}

func (m *Module) updatePendingEffectFromResult(res wintweak.ApplyResult) {
	switch {
	case res.NeedsReboot:
		m.wtWS.PendingEffect = wintweak.EffectReboot
	case res.NeedsSignOut:
		m.wtWS.PendingEffect = wintweak.EffectSignOut
	case res.NeedsExplorer:
		m.wtWS.PendingEffect = wintweak.EffectExplorer
	}
}

// RequestRollbackWinTweakSnapshot 弹窗确认并一键回退指定历史调优快照。
func (m *Module) RequestRollbackWinTweakSnapshot(entry wintweak.SnapshotEntry) {
	if m.wtWS.Busy {
		return
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.T("t_wintweak_msg_confirm_rb_title"),
		Message: i18n.Tf("t_wintweak_msg_confirm_rb_msg", i18n.Args{
			"title": entry.ActionTitle,
			"count": entry.ChangeCount,
			"diff":  uikit.TruncateText(entry.DiffPreview, 360),
		}),
		ConfirmLabel: i18n.T("t_wintweak_msg_confirm_rb_btn"),
		OnConfirm: func() {
			m.rollbackWinTweakSnapshotAsync(entry)
		},
	})
}

func (m *Module) rollbackWinTweakSnapshotAsync(entry wintweak.SnapshotEntry) {
	if m.isDemo() {
		if restoreMap, ok := m.wtWS.DemoSnapStore[entry.Meta.SnapPath]; ok && len(restoreMap) > 0 {
			items := make([]wintweak.PresetItem, 0, len(restoreMap))
			for id, val := range restoreMap {
				items = append(items, wintweak.PresetItem{SpecID: id, Value: val})
			}
			rbTitle := i18n.Tf("t_wintweak_rollback_action_title", i18n.Args{"title": entry.ActionTitle})
			res, _ := m.wtWS.Svc.ApplyBatch(context.Background(), m.wtWS.Report.System, m.wtWS.Report.States, rbTitle, items)
			demoSpecIDs := collectAffectedSpecIDs(items, res.AppliedChanges)
			m.mergeIncrementalTweakStatesLocked(m.wtWS.Svc.ProbeSpecs(context.Background(), m.wtWS.Report.System, demoSpecIDs))
		}
		m.bumpAll()
		m.toast(
			i18n.T("t_wintweak_msg_demo_rb_title"),
			i18n.Tf("t_wintweak_msg_demo_rb_desc", i18n.Args{"title": entry.ActionTitle}),
			"success",
		)
		return
	}

	m.wtWS.Busy = true
	m.wtWS.BusySnapID = entry.Meta.ID
	m.wtWS.BusyLabel = i18n.Tf("t_wintweak_ui_busy_rollback", i18n.Args{"title": entry.ActionTitle})
	m.bumpAll()
	svc := m.wtWS.Svc
	sys := m.wtWS.Report.System
	snapDir := m.snapDir()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		res, err := svc.RollbackFromSnapshot(ctx, sys, entry.Meta.SnapPath)
		affectedIDs := collectAffectedSpecIDs(nil, res.AppliedChanges)
		var updatedStates map[string]wintweak.TweakState
		var fullRep *wintweak.ScanReport
		if len(affectedIDs) > 0 {
			updatedStates = svc.ProbeSpecs(ctx, sys, affectedIDs)
		} else {
			rep := svc.Scan(ctx)
			fullRep = &rep
		}
		snaps := wintweak.ListTweakSnapshots(snapDir)
		m.updateUI(func() {
			m.clearWinTweakBusy()
			if fullRep != nil {
				m.wtWS.Report = *fullRep
			} else {
				m.mergeIncrementalTweakStatesLocked(updatedStates)
			}
			m.wtWS.Snapshots = snaps
			if m.host != nil {
				m.host.RefreshChangeLogs()
			}
			if err != nil {
				m.bumpAll()
				m.toast(i18n.T("t_wintweak_msg_rb_failed"), i18n.FormatError(err), "error")
				return
			}
			m.updatePendingEffectFromResult(res)
			m.bumpAll()
			m.toast(
				i18n.T("t_wintweak_msg_rb_ok_title"),
				i18n.Tf("t_wintweak_msg_rb_ok_desc", i18n.Args{"count": res.AppliedCount}),
				"success",
			)
		})
	}()
}

// RequestRestartExplorer 确认后安全重启文件资源管理器使界面/菜单/任务栏更改立即生效。
func (m *Module) RequestRestartExplorer() {
	if m.wtWS.Busy {
		return
	}
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_wintweak_msg_exp_title"),
		Message:      i18n.T("t_wintweak_msg_exp_msg"),
		ConfirmLabel: i18n.T("t_wintweak_msg_exp_btn"),
		OnConfirm: func() {
			if m.isDemo() {
				m.wtWS.PendingEffect = ""
				m.bumpHeader()
				m.toast(i18n.T("t_nav_demo_badge"), i18n.T("t_wintweak_msg_exp_demo"), "success")
				return
			}
			if m.wtWS.Svc == nil {
				m.initWinTweakReal()
			}
			m.wtWS.Busy = true
			m.wtWS.BusyToolID = "restart_explorer"
			m.wtWS.BusyLabel = i18n.Tf("t_wintweak_ui_busy_applying", i18n.Args{"title": i18n.T("t_wintweak_ui_btn_restart_explorer")})
			m.bumpHeader()
			svc := m.wtWS.Svc
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				err := svc.Backend().RestartExplorer(ctx)
				m.updateUI(func() {
					m.clearWinTweakBusy()
					if err != nil {
						m.bumpHeader()
						m.toast(i18n.T("t_wintweak_msg_exp_failed"), i18n.FormatError(err), "error")
						return
					}
					if m.wtWS.PendingEffect == wintweak.EffectExplorer {
						m.wtWS.PendingEffect = ""
					}
					m.bumpHeader()
					m.toast(i18n.T("t_wintweak_msg_exp_ok_title"), i18n.T("t_wintweak_msg_exp_ok_desc"), "success")
				})
			}()
		},
	})
}

// RunFlushDNSAsync 异步刷新 Windows DNS 缓存。
func (m *Module) RunFlushDNSAsync() {
	if m.wtWS.Busy {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_nav_demo_badge"), i18n.T("t_wintweak_msg_dns_demo"), "success")
		return
	}
	if m.wtWS.Svc == nil {
		m.initWinTweakReal()
	}
	m.wtWS.Busy = true
	m.wtWS.BusyToolID = "flush_dns"
	m.wtWS.BusyLabel = i18n.Tf("t_wintweak_ui_busy_applying", i18n.Args{"title": i18n.T("t_wintweak_ui_btn_flush_dns")})
	m.bumpAll()
	svc := m.wtWS.Svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		err := svc.Backend().FlushDNSCache(ctx)
		m.updateUI(func() {
			m.clearWinTweakBusy()
			m.bumpAll()
			if err != nil {
				m.toast(i18n.T("t_wintweak_msg_dns_failed"), i18n.FormatError(err), "error")
				return
			}
			m.toast(i18n.T("t_wintweak_msg_dns_ok_title"), i18n.T("t_wintweak_msg_dns_ok_desc"), "success")
		})
	}()
}

// RunRefreshIconCacheAsync 异步重建 Windows 图标缓存。
func (m *Module) RunRefreshIconCacheAsync() {
	if m.wtWS.Busy {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_nav_demo_badge"), i18n.T("t_wintweak_msg_icon_demo"), "success")
		return
	}
	if m.wtWS.Svc == nil {
		m.initWinTweakReal()
	}
	m.wtWS.Busy = true
	m.wtWS.BusyToolID = "refresh_icon"
	m.wtWS.BusyLabel = i18n.Tf("t_wintweak_ui_busy_applying", i18n.Args{"title": i18n.T("t_wintweak_ui_btn_refresh_icon")})
	m.bumpAll()
	svc := m.wtWS.Svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		err := svc.Backend().RefreshIconCache(ctx)
		m.updateUI(func() {
			m.clearWinTweakBusy()
			m.bumpAll()
			if err != nil {
				m.toast(i18n.T("t_wintweak_msg_icon_failed"), i18n.FormatError(err), "error")
				return
			}
			m.toast(i18n.T("t_wintweak_msg_icon_ok_title"), i18n.T("t_wintweak_msg_icon_ok_desc"), "success")
		})
	}()
}

// LaunchWinQuickTool 启动经典 Windows 系统控制面板或快捷管理工具。
func (m *Module) LaunchWinQuickTool(tool wintweak.QuickTool) {
	if m.isDemo() {
		m.toast(i18n.T("t_nav_demo_badge"), i18n.Tf("t_wintweak_msg_tool_demo", i18n.Args{"name": tool.Name}), "info")
		return
	}
	if m.wtWS.Svc == nil {
		m.initWinTweakReal()
	}
	if err := m.wtWS.Svc.Backend().LaunchQuickTool(tool); err != nil {
		m.toast(i18n.T("t_wintweak_msg_tool_failed"), i18n.FormatError(err), "error")
		return
	}
	m.toast(i18n.T("t_wintweak_msg_tool_launched"), tool.Name, "info")
}

// OpenWinHostsFile 以管理员编辑入口打开系统 hosts 文件。
func (m *Module) OpenWinHostsFile() {
	if m.isDemo() {
		m.toast(i18n.T("t_nav_demo_badge"), i18n.T("t_wintweak_msg_hosts_demo"), "info")
		return
	}
	if m.wtWS.Svc == nil {
		m.initWinTweakReal()
	}
	if err := m.wtWS.Svc.Backend().OpenHostsFile(); err != nil {
		m.toast(i18n.T("t_wintweak_msg_hosts_failed"), i18n.FormatError(err), "error")
	}
}

// RequestRelaunchAdmin 弹窗确认后以管理员权限重启当前应用。
func (m *Module) RequestRelaunchAdmin() {
	if m.isDemo() {
		m.wtWS.Report.System.IsAdmin = true
		m.bumpHeader()
		m.toast(i18n.T("t_nav_demo_badge"), i18n.T("t_wintweak_msg_admin_demo"), "success")
		return
	}
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_wintweak_msg_admin_title"),
		Message:      i18n.T("t_wintweak_msg_admin_msg"),
		ConfirmLabel: i18n.T("t_wintweak_msg_admin_btn"),
		OnConfirm: func() {
			if m.wtWS.Svc == nil {
				m.initWinTweakReal()
			}
			if err := m.wtWS.Svc.Backend().RelaunchAsAdmin(); err != nil {
				m.toast(i18n.T("t_wintweak_msg_admin_failed"), i18n.FormatError(err), "error")
				return
			}
			m.toast(i18n.T("t_wintweak_msg_admin_ok_title"), i18n.T("t_wintweak_msg_admin_ok_desc"), "info")
			if m.host != nil {
				m.host.RequestQuitForRelaunch()
			}
		},
	})
}

// RunCleanupActionInTerminal 在终端中执行空间回收或组件瘦身命令。
func (m *Module) RunCleanupActionInTerminal(act wintweak.CleanupAction) {
	run := func() {
		m.runCommandInTerminal(act.Name, act.Command, m.windowsHostEnv(), false)
	}
	if act.Risk == wintweak.RiskLow && act.Warning == "" {
		run()
		return
	}
	msg := i18n.Tf("t_wintweak_msg_cleanup_msg", i18n.Args{"desc": act.Description, "cmd": act.Command})
	if act.Warning != "" {
		msg = i18n.Tf("t_wintweak_msg_cleanup_msg_warn", i18n.Args{
			"desc":    act.Description,
			"cmd":     act.Command,
			"warning": act.Warning,
		})
	}
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_wintweak_msg_cleanup_title"),
		Message:      msg,
		ConfirmLabel: i18n.T("t_wintweak_msg_cleanup_btn"),
		Danger:       act.Risk == wintweak.RiskHigh,
		OnConfirm:    run,
	})
}

// RunAppXActionInTerminal 在终端中卸载或通过 WinGet 重装预装 AppX 应用。
func (m *Module) RunAppXActionInTerminal(app wintweak.AppXApp, install bool) {
	if !install && app.Protected {
		m.toast(app.Name, i18n.T("t_wintweak_msg_appx_locked"), "warning")
		return
	}
	if install {
		cmd := wintweak.AppXInstallCommand(app)
		if cmd == "" {
			m.toast(app.Name, i18n.T("t_wintweak_msg_appx_no_winget"), "info")
			return
		}
		m.runCommandInTerminal(i18n.Tf("t_wintweak_msg_term_install", i18n.Args{"name": app.Name}), cmd, m.windowsHostEnv(), false)
		return
	}
	cmd := wintweak.AppXUninstallCommand(app, m.wtWS.AppXIncludeProv)
	m.confirm(host.ConfirmSpec{
		Title: i18n.T("t_wintweak_msg_appx_rm_title"),
		Message: i18n.Tf("t_wintweak_msg_appx_rm_msg", i18n.Args{
			"name": app.Name,
			"cmd":  cmd,
		}),
		ConfirmLabel: i18n.T("t_wintweak_msg_appx_rm_btn"),
		Danger:       !app.SafeToRemove,
		OnConfirm: func() {
			m.runCommandInTerminal(i18n.Tf("t_wintweak_msg_term_uninstall", i18n.Args{"name": app.Name}), cmd, m.windowsHostEnv(), false)
		},
	})
}

// RunAppXPresetUninstallInTerminal 批量卸载命中指定预设的已安装非受保护预装应用（经透明确认与终端执行）。
func (m *Module) RunAppXPresetUninstallInTerminal(preset wintweak.AppXPreset) {
	appxList := m.wtWS.Report.AppX
	if len(appxList) == 0 {
		appxList = wintweak.AppXCatalog()
	}
	targets := wintweak.FilterInstalledAppXForPreset(appxList, preset)
	if len(targets) == 0 {
		m.toast(i18n.Lookup(preset.LabelKey, preset.Fallback), i18n.T("t_wintweak_msg_appx_preset_none"), "info")
		return
	}
	cmd := wintweak.BatchAppXUninstallCommand(targets, m.wtWS.AppXIncludeProv)
	if cmd == "" {
		return
	}
	names := make([]string, 0, len(targets))
	for i, a := range targets {
		if i >= 8 {
			names = append(names, fmt.Sprintf("... (+%d)", len(targets)-i))
			break
		}
		names = append(names, a.Name)
	}
	presetTitle := i18n.Lookup(preset.LabelKey, preset.Fallback)
	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_wintweak_msg_appx_batch_title", i18n.Args{"name": presetTitle, "count": len(targets)}),
		Message: i18n.Tf("t_wintweak_msg_appx_batch_msg", i18n.Args{
			"list": strings.Join(names, ", "),
			"cmd":  uikit.TruncateText(cmd, 360),
		}),
		ConfirmLabel: i18n.T("t_wintweak_msg_appx_rm_btn"),
		Danger:       !preset.SafeOnly,
		OnConfirm: func() {
			m.runCommandInTerminal(presetTitle, cmd, m.windowsHostEnv(), false)
		},
	})
}

// RequestCreateRestorePoint 弹窗确认后创建 Windows 系统还原点（自动检查并启用系统还原，按需 UAC 提权）。
func (m *Module) RequestCreateRestorePoint() {
	if m.wtWS.Busy {
		return
	}
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_wintweak_msg_rp_title"),
		Message:      i18n.T("t_wintweak_msg_rp_msg"),
		ConfirmLabel: i18n.T("t_wintweak_msg_rp_btn"),
		OnConfirm: func() {
			if m.isDemo() {
				m.toast(i18n.T("t_nav_demo_badge"), i18n.T("t_wintweak_msg_rp_ok"), "success")
				return
			}
			if m.wtWS.Svc == nil {
				m.initWinTweakReal()
			}
			m.wtWS.Busy = true
			m.wtWS.BusyToolID = "restore_point"
			m.wtWS.BusyLabel = i18n.Tf("t_wintweak_ui_busy_applying", i18n.Args{"title": i18n.T("t_wintweak_ui_btn_restore_point")})
			m.bumpAll()
			svc := m.wtWS.Svc
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer cancel()
				err := svc.CreateRestorePoint(ctx, "AgentDeck System Tweak Restore Point")
				m.updateUI(func() {
					m.clearWinTweakBusy()
					m.bumpAll()
					if err != nil {
						m.toast(i18n.T("t_wintweak_msg_rp_failed"), i18n.FormatError(err), "error")
						return
					}
					m.toast(i18n.T("t_wintweak_msg_rp_title"), i18n.T("t_wintweak_msg_rp_ok"), "success")
				})
			}()
		},
	})
}

// ExportTweakProfileAsync 将当前已调优项导出为可跨机迁移的 JSON 方案文件。
func (m *Module) ExportTweakProfileAsync() {
	raw, err := wintweak.ExportTweakProfile(m.wtWS.Report.System, m.wtWS.Report.States, false)
	if err != nil {
		m.toast(i18n.T("t_wintweak_ui_btn_export_profile"), err.Error(), "error")
		return
	}
	if m.isDemo() || m.disableDesktop() {
		m.copyText(i18n.T("t_wintweak_ui_btn_export_profile"), string(raw))
		return
	}
	var parent *mygo.Window
	if m.host != nil {
		parent = m.host.Window()
	}
	title := i18n.T("t_wintweak_ui_btn_export_profile")
	defName := fmt.Sprintf("agentdeck_wintweak_profile_%s.json", time.Now().Format("20060102"))
	go func() {
		dst, serr := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:            parent,
			Title:             title,
			DefaultPath:       defName,
			Filters:           []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
			CreateDirectories: true,
		})
		if serr != nil || strings.TrimSpace(dst) == "" {
			return
		}
		outPath := dst
		if filepath.Ext(outPath) == "" {
			outPath += ".json"
		}
		werr := os.WriteFile(outPath, raw, 0o644)
		m.updateUI(func() {
			if werr != nil {
				m.toast(title, werr.Error(), "error")
				return
			}
			m.toast(title, i18n.Tf("t_wintweak_msg_profile_exported", i18n.Args{"path": outPath}), "success")
		})
	}()
}

// ImportTweakProfileAsync 打开调优方案 JSON 文件，预演差异并经确认与快照备份后批量应用。
func (m *Module) ImportTweakProfileAsync() {
	if m.wtWS.Busy {
		return
	}
	if m.isDemo() || m.disableDesktop() {
		m.toast(i18n.T("t_nav_demo_badge"), i18n.T("t_wintweak_msg_profile_demo_hint"), "info")
		return
	}
	var parent *mygo.Window
	if m.host != nil {
		parent = m.host.Window()
	}
	title := i18n.T("t_wintweak_ui_btn_import_profile")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: parent,
			Title:  title,
			Filters: []mygo.FileFilter{
				{Name: "JSON", Extensions: []string{"json"}},
				{Name: "All Files", Extensions: []string{"*"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		raw, rerr := os.ReadFile(paths[0])
		if rerr != nil {
			m.updateUI(func() { m.toast(title, rerr.Error(), "error") })
			return
		}
		items, skipped, perr := wintweak.ParseTweakProfile(raw)
		m.updateUI(func() {
			if perr != nil {
				m.toast(title, i18n.FormatError(perr), "error")
				return
			}
			plan := wintweak.PreviewPlan(m.wtWS.Report.States, items)
			var diffLines []string
			activeCnt := 0
			for _, ch := range plan {
				if ch.NoOp {
					continue
				}
				activeCnt++
				if len(diffLines) < 8 {
					diffLines = append(diffLines, fmt.Sprintf("- %s: %s -> %s", ch.Spec.Title, ch.BeforeLabel, ch.AfterLabel))
				}
			}
			if activeCnt == 0 {
				m.toast(title, i18n.T("t_wintweak_diff_no_op"), "info")
				return
			}
			if activeCnt > len(diffLines) {
				diffLines = append(diffLines, fmt.Sprintf("... (+%d)", activeCnt-len(diffLines)))
			}
			m.confirm(host.ConfirmSpec{
				Title: title,
				Message: i18n.Tf("t_wintweak_msg_profile_import_confirm", i18n.Args{
					"count":   activeCnt,
					"skipped": len(skipped),
					"diff":    strings.Join(diffLines, "\n"),
				}),
				ConfirmLabel: i18n.T("t_wintweak_msg_btn_backup_apply"),
				OnConfirm: func() {
					m.applyWinTweakBatchAsync(title, items, "", "")
				},
			})
		})
	}()
}

// RunSoftwareActionInTerminal 通过 WinGet 安装或卸载精选软件。
func (m *Module) RunSoftwareActionInTerminal(sw wintweak.CuratedSoftware, install bool) {
	if install {
		cmd := wintweak.SoftwareInstallCommand(sw)
		m.runCommandInTerminal(i18n.Tf("t_wintweak_msg_term_install", i18n.Args{"name": sw.Name}), cmd, m.windowsHostEnv(), false)
		return
	}
	cmd := wintweak.SoftwareUninstallCommand(sw)
	m.confirm(host.ConfirmSpec{
		Title: i18n.T("t_wintweak_msg_sw_rm_title"),
		Message: i18n.Tf("t_wintweak_msg_sw_rm_msg", i18n.Args{
			"name": sw.Name,
			"id":   sw.WingetID,
			"cmd":  cmd,
		}),
		ConfirmLabel: i18n.T("t_wintweak_msg_sw_rm_btn"),
		OnConfirm: func() {
			m.runCommandInTerminal(i18n.Tf("t_wintweak_msg_term_uninstall", i18n.Args{"name": sw.Name}), cmd, m.windowsHostEnv(), false)
		},
	})
}

func (m *Module) countModifiedWinTweaks() (modified, total int) {
	for _, st := range m.wtWS.Report.States {
		total++
		if st.Modified {
			modified++
		}
	}
	return modified, total
}

func (m *Module) winTweakModuleBadge() string {
	mod, _ := m.countModifiedWinTweaks()
	if mod > 0 {
		return fmt.Sprintf("%d", mod)
	}
	return ""
}
