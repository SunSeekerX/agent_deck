package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/drivers/winopt"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	wintweak "agent_deck/internal/modules/win_tweak"
	"github.com/egoist/mygo/ui"
)

const (
	advisorSubTabActions = 0
	advisorSubTabDetails = 1
	advisorSubTabStartup = 2
	advisorSubTabCompare = 3
)

type advisorUIState struct {
	ScanRunner         uistore.LatestRunner
	ApplyRunner        uistore.LatestRunner
	SubTabSig          *ui.Signal[int]
	StartupTierFilter  string
	IncludeBufferbloat bool
	Loaded             bool
	Scanning           bool
	Applying           bool
	RollingBack        bool
	Baseline           *winopt.DiagnosticReport
	Report             winopt.DiagnosticReport
	Comparison         *winopt.BeforeAfterComparison
	LastApply          *winopt.ApplyResult
	Checked            map[winopt.ActionID]bool
	ErrMsg             string
}

func defaultAdvisorUIState() *advisorUIState {
	return &advisorUIState{
		SubTabSig:          ui.NewSignal(advisorSubTabActions),
		StartupTierFilter:  "all",
		IncludeBufferbloat: true,
		Checked:            map[winopt.ActionID]bool{},
	}
}

func (m *Module) ensureAdvisorUI() *advisorUIState {
	if m.advisor == nil {
		m.advisor = defaultAdvisorUIState()
	}
	if m.advisor.SubTabSig == nil {
		m.advisor.SubTabSig = ui.NewSignal(advisorSubTabActions)
	}
	if m.advisor.Checked == nil {
		m.advisor.Checked = map[winopt.ActionID]bool{}
	}
	if m.advisor.StartupTierFilter == "" {
		m.advisor.StartupTierFilter = "all"
	}
	return m.advisor
}

func (m *Module) loadAdvisorDemoData() {
	st := m.ensureAdvisorUI()
	rep := winopt.BuildDemoReport()
	st.Report = rep
	cp := rep
	st.Baseline = &cp
	st.Comparison = nil
	st.LastApply = nil
	st.ErrMsg = ""
	st.Loaded = true
	st.Scanning = false
	st.Applying = false
	st.RollingBack = false
	st.Checked = map[winopt.ActionID]bool{}
	for _, act := range rep.Recommendations {
		st.Checked[act.ID] = act.DefaultChecked
	}
	m.bumpAdvisor()
}

func (m *Module) ensureAdvisorLoaded() {
	st := m.ensureAdvisorUI()
	if st.Loaded || st.Scanning {
		return
	}
	if m.isDemo() {
		m.loadAdvisorDemoData()
		return
	}
	m.ScanAdvisorAsync(false, false)
}

// ScanAdvisorAsync 在后台 goroutine 执行严格只读 6 维全面体检；compareWithBaseline=true 时自动计算 Before/After 数值对比。
func (m *Module) ScanAdvisorAsync(force bool, compareWithBaseline bool) {
	st := m.ensureAdvisorUI()
	if m.isDemo() {
		if compareWithBaseline && st.Baseline != nil {
			cmp := winopt.CompareReports(*st.Baseline, st.Report)
			st.Comparison = &cmp
			st.SubTabSig.Set(advisorSubTabCompare)
			m.bumpAdvisor()
			return
		}
		m.loadAdvisorDemoData()
		return
	}
	if st.Scanning && !force {
		return
	}
	st.Scanning = true
	st.ErrMsg = ""
	includeBB := st.IncludeBufferbloat
	m.bumpAdvisor()

	uistore.RunLatest(&st.ScanRunner, context.Background(), m.updateUI,
		func(ctx context.Context) struct {
			rep winopt.DiagnosticReport
			err error
		} {
			r, err := winopt.RunReadOnlyScan(ctx, winopt.ScanOptions{IncludeBufferbloat: includeBB})
			return struct {
				rep winopt.DiagnosticReport
				err error
			}{rep: r, err: err}
		},
		func(out struct {
			rep winopt.DiagnosticReport
			err error
		}) {
			st.Scanning = false
			if out.err != nil {
				st.ErrMsg = out.err.Error()
				m.bumpAdvisor()
				return
			}
			st.Loaded = true
			st.Report = out.rep
			if compareWithBaseline && st.Baseline != nil {
				cmp := winopt.CompareReports(*st.Baseline, out.rep)
				st.Comparison = &cmp
				st.SubTabSig.Set(advisorSubTabCompare)
			} else {
				cp := out.rep
				st.Baseline = &cp
				st.Comparison = nil
			}
			// 同步推荐勾选状态（保留用户显式取消，对新出现项套用安全默认勾选）
			nextChecked := map[winopt.ActionID]bool{}
			for _, act := range out.rep.Recommendations {
				if prev, ok := st.Checked[act.ID]; ok && !compareWithBaseline {
					nextChecked[act.ID] = prev
				} else {
					nextChecked[act.ID] = act.DefaultChecked
				}
			}
			st.Checked = nextChecked
			m.bumpAdvisor()
		})
}

func (m *Module) selectedAdvisorActionIDs() []winopt.ActionID {
	st := m.ensureAdvisorUI()
	var ids []winopt.ActionID
	for _, act := range st.Report.Recommendations {
		if st.Checked[act.ID] {
			ids = append(ids, act.ID)
		}
	}
	return ids
}

func (m *Module) advisorBackupBaseDir() string {
	if m.host != nil && strings.TrimSpace(m.host.SnapDir()) != "" {
		return filepath.Join(m.host.SnapDir(), "winopt_backups")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Documents")
}

// RequestApplyCheckedAdvisorActions 弹出确认框，经用户确认后先创建脱机备份与还原脚本再执行安全优化。
func (m *Module) RequestApplyCheckedAdvisorActions() {
	st := m.ensureAdvisorUI()
	if st.Applying || st.RollingBack || st.Scanning {
		return
	}
	ids := m.selectedAdvisorActionIDs()
	if len(ids) == 0 {
		m.toast(i18n.T("t_winopt_tab_advisor"), i18n.T("t_winopt_msg_none_selected"), "info")
		return
	}
	hasNIC := false
	for _, id := range ids {
		if id == winopt.ActionDisableNICPowerSave {
			hasNIC = true
			break
		}
	}
	msgKey := "t_winopt_confirm_apply_msg"
	if hasNIC {
		msgKey = "t_winopt_confirm_apply_msg_net"
	}
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_winopt_confirm_apply_title"),
		Message:      i18n.Tf(msgKey, i18n.Args{"count": len(ids)}),
		ConfirmLabel: i18n.T("t_winopt_btn_confirm_apply"),
		OnConfirm: func() {
			m.executeAdvisorActions(ids)
		},
	})
}

func (m *Module) executeAdvisorActions(ids []winopt.ActionID) {
	st := m.ensureAdvisorUI()
	baseline := st.Report
	if st.Baseline == nil {
		cp := baseline
		st.Baseline = &cp
	}

	if m.isDemo() {
		res, after, err := winopt.SimulateDemoApply(baseline, ids)
		if err != nil {
			st.ErrMsg = err.Error()
			m.bumpAdvisor()
			return
		}
		st.LastApply = &res
		st.Report = after
		cmp := winopt.CompareReports(*st.Baseline, after)
		st.Comparison = &cmp
		st.SubTabSig.Set(advisorSubTabCompare)
		st.Checked = map[winopt.ActionID]bool{}
		for _, act := range after.Recommendations {
			st.Checked[act.ID] = act.DefaultChecked
		}
		if res.NeedsReboot {
			m.wtWS.PendingEffect = wintweak.EffectReboot
			m.bumpHeader()
		}
		if m.host != nil {
			m.host.RecordChange(appcfg.ChangeRecord{
				ID:        fmt.Sprintf("winopt_demo_%d", time.Now().UnixNano()),
				Timestamp: time.Now().UTC(),
				Category:  "wintweak",
				AgentID:   "win_opt_advisor",
				Action:    "apply",
				Summary:   i18n.Tf("t_winopt_toast_applied_desc", i18n.Args{"count": res.AppliedCount, "gb": fmt.Sprintf("%.2f", res.ImmediateFreedMB/1024.0)}),
			})
		}
		m.toast(i18n.T("t_winopt_toast_applied_title"), i18n.Tf("t_winopt_toast_applied_desc", i18n.Args{"count": res.AppliedCount, "gb": fmt.Sprintf("%.2f", res.ImmediateFreedMB/1024.0)}), "success")
		m.bumpAdvisor()
		return
	}

	st.Applying = true
	st.ErrMsg = ""
	req := winopt.ApplyRequest{
		BackupBaseDir: m.advisorBackupBaseDir(),
		ActionIDs:     ids,
		Baseline:      baseline,
	}
	m.bumpAdvisor()

	uistore.RunLatest(&st.ApplyRunner, context.Background(), m.updateUI,
		func(ctx context.Context) struct {
			res winopt.ApplyResult
			err error
		} {
			r, err := winopt.ApplyPlan(ctx, req)
			return struct {
				res winopt.ApplyResult
				err error
			}{res: r, err: err}
		},
		func(out struct {
			res winopt.ApplyResult
			err error
		}) {
			st.Applying = false
			if out.err != nil {
				st.ErrMsg = out.err.Error()
				m.toast(i18n.T("t_winopt_tab_advisor"), out.err.Error(), "error")
				m.bumpAdvisor()
				return
			}
			cpRes := out.res
			st.LastApply = &cpRes
			if out.res.NeedsReboot {
				m.wtWS.PendingEffect = wintweak.EffectReboot
				m.bumpHeader()
			}
			if m.host != nil {
				m.host.RecordChange(appcfg.ChangeRecord{
					ID:        fmt.Sprintf("winopt_%d", time.Now().UnixNano()),
					Timestamp: time.Now().UTC(),
					Category:  "wintweak",
					AgentID:   "win_opt_advisor",
					Action:    "apply",
					Summary:   i18n.Tf("t_winopt_toast_applied_desc", i18n.Args{"count": out.res.AppliedCount, "gb": fmt.Sprintf("%.2f", out.res.ImmediateFreedMB/1024.0)}),
				})
			}
			m.toast(i18n.T("t_winopt_toast_applied_title"), i18n.Tf("t_winopt_toast_applied_desc", i18n.Args{"count": out.res.AppliedCount, "gb": fmt.Sprintf("%.2f", out.res.ImmediateFreedMB/1024.0)}), "success")
			m.bumpAdvisor()
			// 自动发起一次同条件复测，直接生成 Before vs After 数值对比
			m.ScanAdvisorAsync(true, true)
		})
}

// RequestRollbackAdvisorBackup 触发上次脱机备份的完整或仅网卡一键还原。
func (m *Module) RequestRollbackAdvisorBackup(networkOnly bool) {
	st := m.ensureAdvisorUI()
	if st.LastApply == nil || st.LastApply.Backup.BackupDir == "" || st.RollingBack || st.Applying {
		return
	}
	dir := st.LastApply.Backup.BackupDir
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_winopt_confirm_rollback_title"),
		Message:      i18n.Tf("t_winopt_confirm_rollback_msg", i18n.Args{"dir": dir}),
		ConfirmLabel: i18n.T("t_winopt_btn_rollback_all"),
		Danger:       true,
		OnConfirm: func() {
			m.executeAdvisorRollback(dir, networkOnly)
		},
	})
}

func (m *Module) executeAdvisorRollback(backupDir string, networkOnly bool) {
	st := m.ensureAdvisorUI()
	if m.isDemo() {
		if st.Baseline != nil {
			st.Report = *st.Baseline
			st.Comparison = nil
			st.LastApply = nil
			st.Checked = map[winopt.ActionID]bool{}
			for _, act := range st.Report.Recommendations {
				st.Checked[act.ID] = act.DefaultChecked
			}
			m.toast(i18n.T("t_winopt_toast_rollback_title"), i18n.T("t_winopt_toast_rollback_desc"), "success")
			m.bumpAdvisor()
		}
		return
	}

	st.RollingBack = true
	st.ErrMsg = ""
	m.bumpAdvisor()

	uistore.RunLatest(&st.ApplyRunner, context.Background(), m.updateUI,
		func(ctx context.Context) error {
			_, err := winopt.RunRollback(ctx, winopt.RollbackRequest{
				BackupDir:   backupDir,
				NetworkOnly: networkOnly,
			})
			return err
		},
		func(err error) {
			st.RollingBack = false
			if err != nil {
				st.ErrMsg = err.Error()
				m.toast(i18n.T("t_winopt_toast_rollback_title"), err.Error(), "error")
				m.bumpAdvisor()
				return
			}
			m.toast(i18n.T("t_winopt_toast_rollback_title"), i18n.T("t_winopt_toast_rollback_desc"), "success")
			m.bumpAdvisor()
			m.ScanAdvisorAsync(true, false)
		})
}

func (m *Module) copyAdvisorMarkdownReport() {
	st := m.ensureAdvisorUI()
	var backup *winopt.BackupArtifact
	if st.LastApply != nil {
		b := st.LastApply.Backup
		backup = &b
	}
	md := winopt.FormatMarkdownReport(st.Report, st.Comparison, backup)
	m.copyText(i18n.T("t_winopt_btn_copy_md"), md)
}
