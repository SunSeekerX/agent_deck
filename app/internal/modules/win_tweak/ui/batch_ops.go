package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/win_tweak"
)

// RequestApplySelectedWinTweaks 合并当前勾选的全部受支持调优项，单次备份并单次提权批量应用推荐值或还原系统默认。
func (m *Module) RequestApplySelectedWinTweaks(useRecommended bool) {
	if m.wtWS.Busy || m.wtWS.SelectedTweaks.Count() == 0 {
		return
	}
	var (
		items     []wintweak.PresetItem
		diffLines []string
		hasHigh   bool
	)
	for _, spec := range wintweak.Catalog() {
		if !m.wtWS.SelectedTweaks.Has(spec.ID) {
			continue
		}
		st, ok := m.wtWS.Report.States[spec.ID]
		if ok && !st.Supported {
			continue
		}
		cur := st.CurrentValue
		if cur == "" {
			cur = spec.DefaultValue
		}
		target := spec.DefaultValue
		if useRecommended {
			target = spec.RecommendedValue
		}
		if cur == target {
			continue
		}
		items = append(items, wintweak.PresetItem{SpecID: spec.ID, Value: target})
		if spec.Risk == wintweak.RiskHigh && useRecommended {
			hasHigh = true
		}
		if len(diffLines) < 12 {
			diffLines = append(diffLines, fmt.Sprintf("• %s: %s -> %s", spec.Title, spec.OptionLabel(cur), spec.OptionLabel(target)))
		}
	}
	if len(items) == 0 {
		m.toast(i18n.T("t_wintweak_ui_batch_tweaks_title"), i18n.T("t_wintweak_diff_no_op"), "info")
		return
	}
	if len(items) > len(diffLines) {
		diffLines = append(diffLines, fmt.Sprintf("... (+%d)", len(items)-len(diffLines)))
	}

	title := i18n.Tf("t_wintweak_ui_batch_apply_rec_title", i18n.Args{"count": len(items)})
	if !useRecommended {
		title = i18n.Tf("t_wintweak_ui_batch_reset_def_title", i18n.Args{"count": len(items)})
	}
	m.confirm(host.ConfirmSpec{
		Title: title,
		Message: i18n.Tf("t_wintweak_ui_batch_tweaks_confirm_msg", i18n.Args{
			"count": len(items),
			"diff":  strings.Join(diffLines, "\n"),
		}),
		ConfirmLabel: i18n.T("t_wintweak_msg_btn_backup_apply"),
		Danger:       hasHigh,
		OnConfirm: func() {
			m.wtWS.SelectedTweaks.Clear()
			m.applyWinTweakBatchAsync(title, items, "", "")
		},
	})
}

// RunSelectedAppXBatchAction 对勾选的多款 AppX 预装应用执行批量卸载（自动跳过受保护项）或批量 WinGet 重装。
func (m *Module) RunSelectedAppXBatchAction(install bool) {
	if m.wtWS.SelectedAppX.Count() == 0 {
		return
	}
	all := m.wtWS.Report.AppX
	if len(all) == 0 {
		all = wintweak.AppXCatalog()
	}
	var targets []wintweak.AppXApp
	for _, app := range all {
		if !m.wtWS.SelectedAppX.Has(app.ID) {
			continue
		}
		if install {
			if !app.Installed && strings.TrimSpace(app.WingetID) != "" {
				targets = append(targets, app)
			}
		} else {
			if app.Installed && !app.Protected {
				targets = append(targets, app)
			}
		}
	}
	if len(targets) == 0 {
		m.toast(i18n.T("t_wintweak_ui_appx_title"), i18n.T("t_wintweak_msg_appx_preset_none"), "info")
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

	if install {
		cmd := wintweak.BatchAppXInstallCommand(targets)
		if cmd == "" {
			return
		}
		title := i18n.Tf("t_wintweak_ui_appx_batch_reinstall_title", i18n.Args{"count": len(targets)})
		m.wtWS.SelectedAppX.Clear()
		m.runCommandInTerminal(title, cmd, m.windowsHostEnv(), false)
		return
	}

	cmd := wintweak.BatchAppXUninstallCommand(targets, m.wtWS.AppXIncludeProv)
	if cmd == "" {
		return
	}
	title := i18n.Tf("t_wintweak_msg_appx_batch_title", i18n.Args{
		"name":  i18n.T("t_wintweak_ui_appx_title"),
		"count": len(targets),
	})
	m.confirm(host.ConfirmSpec{
		Title: title,
		Message: i18n.Tf("t_wintweak_msg_appx_batch_msg", i18n.Args{
			"list": strings.Join(names, ", "),
			"cmd":  uikit.TruncateText(cmd, 360),
		}),
		ConfirmLabel: i18n.T("t_wintweak_msg_appx_rm_btn"),
		Danger:       true,
		OnConfirm: func() {
			m.wtWS.SelectedAppX.Clear()
			m.runCommandInTerminal(title, cmd, m.windowsHostEnv(), false)
		},
	})
}

// RunSelectedSoftwareBatchAction 对勾选的多款精选软件合成单条顺序 WinGet 命令一键批量安装或卸载。
func (m *Module) RunSelectedSoftwareBatchAction(install bool) {
	if m.wtWS.SelectedSoftware.Count() == 0 {
		return
	}
	all := m.wtWS.Report.Software
	if len(all) == 0 {
		all = wintweak.CuratedSoftwareCatalog()
	}
	var targets []wintweak.CuratedSoftware
	for _, sw := range all {
		if !m.wtWS.SelectedSoftware.Has(sw.ID) {
			continue
		}
		if install && !sw.Installed {
			targets = append(targets, sw)
		} else if !install && sw.Installed {
			targets = append(targets, sw)
		}
	}
	if len(targets) == 0 {
		m.toast(i18n.T("t_wintweak_ui_sw_title"), i18n.T("t_wintweak_diff_no_op"), "info")
		return
	}
	cmd := wintweak.BatchSoftwareWinGetCommand(targets, install)
	if cmd == "" {
		return
	}
	names := make([]string, 0, len(targets))
	for i, sw := range targets {
		if i >= 8 {
			names = append(names, fmt.Sprintf("... (+%d)", len(targets)-i))
			break
		}
		names = append(names, sw.Name)
	}
	if install {
		title := i18n.Tf("t_wintweak_ui_sw_batch_install_title", i18n.Args{"count": len(targets)})
		m.wtWS.SelectedSoftware.Clear()
		m.runCommandInTerminal(title, cmd, m.windowsHostEnv(), false)
		return
	}
	title := i18n.Tf("t_wintweak_ui_sw_batch_uninstall_title", i18n.Args{"count": len(targets)})
	m.confirm(host.ConfirmSpec{
		Title: title,
		Message: i18n.Tf("t_wintweak_ui_sw_batch_uninstall_msg", i18n.Args{
			"list": strings.Join(names, ", "),
			"cmd":  uikit.TruncateText(cmd, 360),
		}),
		ConfirmLabel: i18n.T("t_wintweak_msg_sw_rm_btn"),
		Danger:       true,
		OnConfirm: func() {
			m.wtWS.SelectedSoftware.Clear()
			m.runCommandInTerminal(title, cmd, m.windowsHostEnv(), false)
		},
	})
}

// RequestToggleSelectedStartupItems 弹窗确认后批量可逆禁用或启用所有勾选的开机启动项。
func (m *Module) RequestToggleSelectedStartupItems(targetEnabled bool) {
	st := m.ensureSysOpsUI()
	if st.StartupBatchBusy || st.StartupBusyID != "" || st.SelectedStartups.Count() == 0 {
		return
	}
	var targets []wintweak.StartupItem
	for _, it := range st.StartupItems {
		if st.SelectedStartups.Has(it.ID) && it.Enabled != targetEnabled {
			targets = append(targets, it)
		}
	}
	if len(targets) == 0 {
		m.toast(i18n.T("t_sysops_start_title"), i18n.T("t_wintweak_diff_no_op"), "info")
		return
	}
	names := make([]string, 0, len(targets))
	for i, it := range targets {
		if i >= 8 {
			names = append(names, fmt.Sprintf("... (+%d)", len(targets)-i))
			break
		}
		names = append(names, it.Name)
	}
	title := i18n.Tf("t_sysops_start_batch_disable_title", i18n.Args{"count": len(targets)})
	btn := i18n.T("t_sysops_start_btn_disable")
	danger := true
	if targetEnabled {
		title = i18n.Tf("t_sysops_start_batch_enable_title", i18n.Args{"count": len(targets)})
		btn = i18n.T("t_sysops_start_btn_enable")
		danger = false
	}
	m.confirm(host.ConfirmSpec{
		Title:        title,
		Message:      i18n.Tf("t_sysops_start_batch_confirm_msg", i18n.Args{"count": len(targets), "list": strings.Join(names, ", ")}),
		ConfirmLabel: btn,
		Danger:       danger,
		OnConfirm: func() {
			m.toggleSelectedStartupItemsAsync(targets, targetEnabled)
		},
	})
}

func (m *Module) toggleSelectedStartupItemsAsync(targets []wintweak.StartupItem, targetEnabled bool) {
	st := m.ensureSysOpsUI()
	if m.isDemo() {
		idSet := map[string]bool{}
		for _, it := range targets {
			idSet[it.ID] = true
		}
		for i := range st.StartupItems {
			if idSet[st.StartupItems[i].ID] {
				st.StartupItems[i].Enabled = targetEnabled
			}
		}
		st.SelectedStartups.Clear()
		m.bumpStartup()
		m.toast(i18n.T("t_sysops_start_title"), i18n.Tf("t_sysops_start_batch_done", i18n.Args{"ok": len(targets), "fail": 0}), "success")
		return
	}

	st.StartupBatchBusy = true
	m.bumpStartup()
	snapDir := m.snapDir()
	dataDir := m.dataDir()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		okCnt, failCnt := 0, 0
		lastSnap := ""
		for _, item := range targets {
			meta, err := wintweak.SetStartupItemEnabled(ctx, item, targetEnabled, snapDir)
			if err != nil {
				failCnt++
				continue
			}
			okCnt++
			if meta.SnapPath != "" {
				lastSnap = meta.SnapPath
				if dataDir != "" {
					_, _ = appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
						Category:     "wintweak",
						Action:       item.Name,
						ActionCode:   "startup_toggle",
						AgentID:      "win11_tweak",
						AgentName:    "Windows Startup",
						EnvID:        "windows",
						EnvLabel:     "Windows",
						TargetPath:   item.Location,
						SnapshotPath: meta.SnapPath,
						CanRollback:  true,
					})
				}
			}
		}
		m.updateUI(func() {
			cur := m.ensureSysOpsUI()
			cur.StartupBatchBusy = false
			cur.SelectedStartups.Clear()
			if lastSnap != "" {
				cur.StartupLastSnapPath = lastSnap
			}
			m.bumpStartup()
			kind := "success"
			if failCnt > 0 && okCnt > 0 {
				kind = "warning"
			} else if failCnt > 0 {
				kind = "error"
			}
			m.toast(i18n.T("t_sysops_start_title"), i18n.Tf("t_sysops_start_batch_done", i18n.Args{"ok": okCnt, "fail": failCnt}), kind)
			m.RefreshStartupItemsAsync(false)
		})
	}()
}
