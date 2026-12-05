package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	envmgr "agent_deck/internal/modules/env_manager"
	"github.com/egoist/mygo/ui"
)

// envDoctorState 承载环境管理模块「安装医生」的 PowerShell 执行策略与环境变量冲突诊断状态
type envDoctorState struct {
	EnvID    string
	TargetID string
	Report   envmgr.DoctorReport
	Scanned  bool
	Busy     bool
	Fixing   bool
	Seq      uint64
}

func (m *Module) ensureEnvDoctorScanned(curEnv envscan.Environment, targetID string, rep *envmgr.EnvReport) {
	if curEnv.ID == "" {
		return
	}
	if targetID == "" {
		targetID = "claude"
	}
	if m.doctor.EnvID == curEnv.ID && m.doctor.TargetID == targetID && (m.doctor.Scanned || m.doctor.Busy) {
		return
	}
	m.runEnvDoctorAsync(curEnv, targetID, rep)
}

func (m *Module) runEnvDoctorAsync(curEnv envscan.Environment, targetID string, rep *envmgr.EnvReport) {
	if curEnv.ID == "" {
		return
	}
	if targetID == "" {
		targetID = "claude"
	}
	m.doctor.Seq++
	seq := m.doctor.Seq
	m.doctor.EnvID = curEnv.ID
	m.doctor.TargetID = targetID

	if m.isDemo() {
		m.doctor.Busy = false
		m.doctor.Scanned = true
		m.doctor.Report = envmgr.DoctorReport{
			TargetID:          targetID,
			Env:               curEnv,
			CheckedAt:         time.Now(),
			PSExecutionPolicy: "RemoteSigned",
			Checks: []envmgr.DoctorCheckItem{
				{
					ID:       "ps_policy",
					Severity: envmgr.DoctorOK,
					Title:    i18n.T("t_doctor_ps_policy_title"),
					Detail:   i18n.Tf("t_doctor_ps_policy_ok", i18n.Args{"policy": "RemoteSigned"}),
				},
				{
					ID:       "env_conflicts",
					Severity: envmgr.DoctorOK,
					Title:    i18n.T("t_doctor_env_conflicts_title"),
					Detail:   i18n.T("t_doctor_env_conflicts_ok"),
				},
			},
		}
		return
	}

	m.doctor.Busy = true
	var repCopy *envmgr.EnvReport
	if rep != nil {
		cp := *rep
		repCopy = &cp
	}
	ignoredVars := append([]string(nil), m.cfg().IgnoredDoctorEnvVars...)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		dr := envmgr.RunQuickstartDoctorWithOptions(ctx, targetID, curEnv, repCopy, false, ignoredVars)
		m.updateUI(func() {
			if m.doctor.Seq != seq {
				return
			}
			m.doctor.Report = dr
			m.doctor.Busy = false
			m.doctor.Scanned = true
		})
	}()
}

func (m *Module) fixEnvDoctorPSPolicyAsync(curEnv envscan.Environment, targetID string) {
	if m.doctor.Fixing {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), i18n.T("t_quickstart_fix_ps_done"), "info")
		return
	}
	m.doctor.Fixing = true
	snapDir := m.snapDir()
	dataDir := m.dataDir()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		rbEntry, err := envmgr.FixPowerShellExecutionPolicyWithBackup(ctx, snapDir)
		var savedRec *appcfg.ChangeRecord
		if err == nil && rbEntry.SnapshotPath != "" && dataDir != "" {
			rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:    "env",
				Action:      i18n.T("t_doctor_ps_policy_title"),
				ActionCode:  "ps_exec_policy",
				AgentID:     "windows_env",
				AgentName:   i18n.T("t_doctor_ps_policy_title"),
				EnvID:       curEnv.ID,
				EnvLabel:    curEnv.Label,
				TargetPath:  rbEntry.TargetPath,
				Summary:     i18n.T("t_quickstart_fix_ps_done"),
				Files:       []appcfg.RollbackFileEntry{rbEntry},
				CanRollback: true,
			})
			savedRec = &rec
		}
		m.updateUI(func() {
			m.doctor.Fixing = false
			if savedRec != nil && m.host != nil {
				m.host.RecordChange(*savedRec)
			}
			if err != nil {
				m.toast(i18n.T("t_quickstart_fix_failed"), i18n.FormatError(err), "error")
				return
			}
			m.toast(i18n.T("t_quickstart_fix_ok"), i18n.T("t_quickstart_fix_ps_done"), "success")
			rep, _ := m.currentEnvReport()
			m.runEnvDoctorAsync(curEnv, targetID, rep)
		})
	}()
}

func (m *Module) cleanEnvDoctorConflictsAsync(curEnv envscan.Environment, targetID string, conflicts []envmgr.EnvConflictItem) {
	if m.doctor.Fixing || len(conflicts) == 0 {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), i18n.T("t_quickstart_fix_env_done"), "info")
		return
	}
	m.doctor.Fixing = true
	snapDir := m.snapDir()
	dataDir := m.dataDir()
	items := append([]envmgr.EnvConflictItem(nil), conflicts...)

	go func() {
		res, err := envmgr.CleanAgentEnvConflicts(items, snapDir)
		var savedRec *appcfg.ChangeRecord
		if err == nil && res.Changed && res.BackupPath != "" && dataDir != "" {
			rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:    "env",
				Action:      i18n.T("t_doctor_env_conflicts_title"),
				ActionCode:  "env_clean",
				AgentID:     "windows_env",
				AgentName:   i18n.T("t_doctor_env_conflicts_title"),
				EnvID:       curEnv.ID,
				EnvLabel:    curEnv.Label,
				TargetPath:  res.TargetPath,
				Summary:     res.Summary,
				Files:       []appcfg.RollbackFileEntry{{TargetPath: res.TargetPath, SnapshotPath: res.BackupPath, ExistedBefore: true, Kind: envmgr.EnvSnapshotKind}},
				CanRollback: true,
			})
			savedRec = &rec
		}
		m.updateUI(func() {
			m.doctor.Fixing = false
			if savedRec != nil && m.host != nil {
				m.host.RecordChange(*savedRec)
			}
			if err != nil {
				m.toast(i18n.T("t_quickstart_fix_failed"), i18n.FormatError(err), "error")
				return
			}
			m.toast(i18n.T("t_quickstart_fix_ok"), i18n.T("t_quickstart_fix_env_done"), "success")
			rep, _ := m.currentEnvReport()
			m.runEnvDoctorAsync(curEnv, targetID, rep)
		})
	}()
}

func (m *Module) ignoreDoctorEnvVar(name string) {
	upper := strings.ToUpper(strings.TrimSpace(name))
	if upper == "" || m.host == nil {
		return
	}
	added := false
	m.host.UpdateConfig(func(cfg *appcfg.Config) {
		for _, existing := range cfg.IgnoredDoctorEnvVars {
			if strings.EqualFold(strings.TrimSpace(existing), upper) {
				return
			}
		}
		cfg.IgnoredDoctorEnvVars = append(cfg.IgnoredDoctorEnvVars, upper)
		added = true
	})
	if !added {
		return
	}
	m.host.SaveConfigAsync()
	m.toast(i18n.T("t_quickstart_conflict_ignored_toast"), upper, "info")
}

// renderEnvDoctorCard 在环境管理工具链与安装体检页签中嵌入「安装医生」卡片，检查并修复 PowerShell 执行策略与冲突 Agent 环境变量
func (m *Module) renderEnvDoctorCard(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, targetID string, rep *envmgr.EnvReport) {
	m.ensureEnvDoctorScanned(curEnv, targetID, rep)
	dr := m.doctor.Report

	var psCheck *envmgr.DoctorCheckItem
	issueCount := 0
	for i := range dr.Checks {
		chk := dr.Checks[i]
		if chk.ID == "ps_policy" {
			cp := chk
			psCheck = &cp
		}
		if chk.Severity != envmgr.DoctorOK {
			issueCount++
		}
	}
	var cleanableConflicts []envmgr.EnvConflictItem
	for _, cf := range dr.Conflicts {
		if !cf.IsPreference {
			cleanableConflicts = append(cleanableConflicts, cf)
		}
	}

	ui.Column(c.Key("env-doctor-card-"+curEnv.ID)).Padding(10, 14).Gap(7).Radius(11).
		Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconShield).Size(15, 15).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_env_doctor_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			if m.doctor.Busy {
				uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_env_doctor_checking"))
			} else if !m.doctor.Scanned {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_env_doctor_pending"))
			} else if issueCount == 0 && len(dr.Conflicts) == 0 {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_env_doctor_healthy"))
			} else {
				totalIssues := issueCount
				if totalIssues == 0 {
					totalIssues = len(dr.Conflicts)
				}
				uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_env_doctor_issues_badge", i18n.Args{"count": totalIssues}))
			}
			ui.Spacer(c)
			if uikit.RenderPillButton(c, p, "env-doc-recheck", uikit.IconRefresh, i18n.T("t_env_doctor_btn_recheck"), false) && !m.doctor.Busy {
				m.runEnvDoctorAsync(curEnv, targetID, rep)
			}
		})

		ui.Text(c, i18n.T("t_env_doctor_desc")).FontSize(p.FS(11)).TextColor(p.TextSecondary)

		if m.doctor.Busy && !m.doctor.Scanned {
			return
		}

		// 1. PowerShell 执行策略检查与一键修复（仅 Windows 环境展示）
		if curEnv.Kind == envscan.KindWindows && (psCheck != nil || dr.PSExecutionPolicy != "") {
			psOK := psCheck == nil || psCheck.Severity == envmgr.DoctorOK
			psBg, psFg := p.SuccessSoft, p.Success
			if !psOK {
				psBg, psFg = p.WarningSoft, p.Warning
			}
			psDetail := i18n.Tf("t_doctor_ps_policy_ok", i18n.Args{"policy": firstNonEmpty(dr.PSExecutionPolicy, "RemoteSigned")})
			if psCheck != nil && psCheck.Detail != "" {
				psDetail = psCheck.Detail
			}
			ui.Row(c).FillWidth().Padding(7, 10).Gap(8).Radius(8).AlignItems(ui.Center).Wrap().
				Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
				ui.Box(c).Size(7, 7).Radius(99).Background(psFg).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
						ui.Text(c, i18n.T("t_doctor_ps_policy_title")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
						if dr.PSExecutionPolicy != "" {
							uikit.RenderTinyTag(c, p, psBg, psFg, dr.PSExecutionPolicy)
						}
					})
					ui.Text(c, psDetail).FontSize(p.FS(11)).TextColor(p.TextSecondary)
				})
				if !psOK {
					fixLbl := i18n.T("t_env_doctor_btn_fix_ps")
					if m.doctor.Fixing {
						fixLbl = i18n.T("t_env_doctor_fixing")
					}
					if uikit.RenderPrimaryAction(c, p, "env-doc-fix-ps", uikit.IconBolt, fixLbl) && !m.doctor.Fixing {
						m.fixEnvDoctorPSPolicyAsync(curEnv, targetID)
					}
				}
			})
		}

		// 2. 冲突 Agent 环境变量检查与带备份清理
		if len(dr.Conflicts) == 0 {
			ui.Row(c).FillWidth().Padding(7, 10).Gap(8).Radius(8).AlignItems(ui.Center).
				Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
				ui.Box(c).Size(7, 7).Radius(99).Background(p.Success).Shrink(0)
				ui.Text(c, i18n.T("t_doctor_env_conflicts_title")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_doctor_env_conflicts_ok")).FontSize(p.FS(11)).TextColor(p.TextSecondary).Grow(1)
			})
		} else {
			ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(8).
				Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.35)).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Warning).Shrink(0)
					ui.Text(c, i18n.Tf("t_env_doctor_conflicts_header", i18n.Args{"count": len(dr.Conflicts)})).
						FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					toClean := cleanableConflicts
					if len(toClean) == 0 {
						toClean = dr.Conflicts
					}
					if curEnv.Kind == envscan.KindWindows && len(toClean) > 0 {
						cleanLbl := i18n.Tf("t_env_doctor_btn_clean_conflicts", i18n.Args{"count": len(toClean)})
						if m.doctor.Fixing {
							cleanLbl = i18n.T("t_env_doctor_fixing")
						}
						if uikit.RenderPrimaryAction(c, p, "env-doc-clean-env", uikit.IconTrash, cleanLbl) && !m.doctor.Fixing {
							m.cleanEnvDoctorConflictsAsync(curEnv, targetID, toClean)
						}
					}
				})
				for idx, cf := range dr.Conflicts {
					cfCopy := cf
					ui.Row(c.Key(fmt.Sprintf("env-doc-cf-%d-%s", idx, cfCopy.Name))).FillWidth().Padding(5, 8).Gap(6).Radius(6).
						AlignItems(ui.Center).Background(p.Card).Border(1, p.Border).Wrap().Children(func() {
						ui.Text(c, cfCopy.Name).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).TextColor(p.Text).Direction(ui.LeftToRight)
						uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, string(cfCopy.Scope))
						if cfCopy.MaskedValue != "" {
							ui.Text(c, cfCopy.MaskedValue).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).Grow(1).SingleLine()
						} else {
							ui.Spacer(c)
						}
						if uikit.RenderPillButton(c, p, fmt.Sprintf("env-doc-ign-%d", idx), nil, i18n.T("t_env_doctor_btn_ignore"), false) {
							m.ignoreDoctorEnvVar(cfCopy.Name)
							m.runEnvDoctorAsync(curEnv, targetID, rep)
						}
					})
				}
			})
		}
	})
}
