package ui

import (
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

const vscodeReloadWindowCommand = "Developer: Reload Window"

type clientReloadModalState struct {
	Open         bool
	PlanSeq      uint64
	Plan         registry.ClientReloadPlan
	BusyClientID string
	BatchBusy    bool
	Rechecking   bool
	Results      map[string]registry.ClientReloadActionResult
	Resolved     map[string]bool
	Fresh        map[string]bool
}

func (m *Module) nextClientReloadPlanSeq() uint64 {
	m.clientReloadPlanSeq++
	return m.clientReloadPlanSeq
}

func (m *Module) evalClientReload(req registry.ClientReloadRequest) registry.ClientReloadPlan {
	if m.clientReloadEvalFn != nil {
		return m.clientReloadEvalFn(req)
	}
	if m.host != nil && m.host.DisableDesktop() {
		return registry.ClientReloadPlan{}
	}
	return registry.EvaluateClientReload(req)
}

func (m *Module) execClientReload(cl registry.AffectedRunningClient, mode registry.ClientActionMode, env envscan.Environment) registry.ClientReloadActionResult {
	if m.clientReloadExecFn != nil {
		return m.clientReloadExecFn(cl, mode, env)
	}
	return registry.ExecuteClientReloadAction(cl, mode, env)
}

// PromptClientReload 实现 L2 registry.ClientReloadPort：
// 在配置/方案/快速引导/OAuth 账号/MCP 切换完成后接收运行中客户端检测结果；
// 若存在「变更前启动且需重启才能生效」的桌面软件、守护进程或 IDE 插件，
// 将新结果与尚未处理的前序待重启计划合并（绝不丢弃之前点击“稍后”保留的待处理客户端），并立即弹出统一处理弹窗。
func (m *Module) PromptClientReload(plan registry.ClientReloadPlan) {
	if !plan.HasActionableClients() {
		return
	}
	cp := cloneClientReloadPlan(plan)
	if !cp.ShouldPromptModal() {
		return
	}
	m.OpenClientReloadModal(cp)
}

func mergeClientReloadPlanTitles(prev, next string) string {
	p := strings.TrimSpace(prev)
	n := strings.TrimSpace(next)
	if p == "" {
		return n
	}
	if n == "" || strings.EqualFold(p, n) {
		return p
	}
	for _, part := range strings.Split(p, " · ") {
		if strings.EqualFold(strings.TrimSpace(part), n) {
			return p
		}
	}
	return p + " · " + n
}

// OpenClientReloadModal 显式打开运行中客户端重启处理弹窗（可由自动触发、首页横幅或编辑抽屉底部入口打开）。
func (m *Module) OpenClientReloadModal(plan registry.ClientReloadPlan) {
	cp := cloneClientReloadPlan(plan)
	if m.pendingReloadPlan != nil && m.pendingReloadPlan.ShouldPromptModal() {
		title := mergeClientReloadPlanTitles(m.pendingReloadPlan.AgentName, cp.AgentName)
		cp = registry.MergeClientReloadPlans(title, cp.Env, cp.ChangeKind, cp.ChangedAt, *m.pendingReloadPlan, cp)
	}
	if cp.ShouldPromptModal() {
		pending := cloneClientReloadPlan(cp)
		m.pendingReloadPlan = &pending
	}
	m.clientReloadModal = clientReloadModalState{
		Open:     true,
		PlanSeq:  m.nextClientReloadPlanSeq(),
		Plan:     cp,
		Results:  make(map[string]registry.ClientReloadActionResult),
		Resolved: make(map[string]bool),
		Fresh:    make(map[string]bool),
	}
	for _, cl := range cp.Clients {
		if !cl.Stale || cl.ManuallyConfirmed {
			m.clientReloadModal.Resolved[cl.Key()] = true
			m.clientReloadModal.Fresh[cl.Key()] = !cl.ManuallyConfirmed
		}
	}
}

func (m *Module) closeClientReloadModal() {
	m.clientReloadModal.Open = false
	m.syncPendingReloadPlanFromModalLocked()
}

func (m *Module) dismissPendingReloadBanner() {
	m.pendingReloadPlan = nil
	m.clientReloadModal.PlanSeq = m.nextClientReloadPlanSeq()
}

func (m *Module) syncPendingReloadPlanFromModalLocked() {
	if m.allRequiredClientsResolvedInModal() {
		m.pendingReloadPlan = nil
		return
	}
	rm := &m.clientReloadModal
	cp := cloneClientReloadPlan(rm.Plan)
	// 仅保留仍未解决的受影响客户端与对应子请求，避免后续合并时复活已重启完成的旧条目
	remaining := make([]registry.AffectedRunningClient, 0, len(cp.Clients))
	for _, cl := range cp.Clients {
		if cl.ManuallyConfirmed {
			remaining = append(remaining, cl)
			continue
		}
		if rm.Resolved[cl.Key()] || !cl.Stale {
			continue
		}
		remaining = append(remaining, cl)
	}
	cp.Clients = remaining
	if len(cp.SourceRequests) > 0 {
		filteredReqs := make([]registry.ClientReloadRequest, 0, len(cp.SourceRequests))
		for _, sr := range cp.SourceRequests {
			keep := false
			for _, cl := range remaining {
				if sr.MatchesClient(cl) {
					keep = true
					break
				}
			}
			for _, issue := range cp.ProbeErrors {
				keep = keep || issue.Request.Key() == sr.Key()
			}
			if keep {
				filteredReqs = append(filteredReqs, sr)
			}
		}
		cp.SourceRequests = filteredReqs
	}
	if cp.ShouldPromptModal() {
		m.pendingReloadPlan = &cp
	} else {
		m.pendingReloadPlan = nil
	}
}

func resolveEnvForClientInPlan(plan registry.ClientReloadPlan, cl registry.AffectedRunningClient) envscan.Environment {
	if cl.Env.Kind != "" {
		return cl.Env
	}
	var matched *envscan.Environment
	for _, sr := range plan.SourceRequests {
		if cl.IsWSLDaemon && sr.Env.Kind != envscan.KindWSL {
			continue
		}
		if !cl.IsWSLDaemon && sr.Env.Kind == envscan.KindWSL {
			continue
		}
		if sr.MatchesClient(cl) {
			if matched != nil && (matched.ID != sr.Env.ID || matched.Distro != sr.Env.Distro || matched.HomeDir != sr.Env.HomeDir) {
				return envscan.Environment{}
			}
			cp := sr.Env
			matched = &cp
		}
	}
	if matched != nil {
		return *matched
	}
	if len(plan.SourceRequests) > 0 {
		return envscan.Environment{}
	}
	return plan.Env
}

// requestClientReloadAction 为单个客户端派发重载/结束动作：
// 凡属完整 IDE 宿主（ClientKindIDEHost，如 VS Code / Cursor / Kiro / Antigravity），无论 ActionMode 为何，
// 只要执行重启或结束进程，均强制弹出二次确认提醒未保存编辑，绝不允许绕过确认直接终止 IDE。
func (m *Module) requestClientReloadAction(cl registry.AffectedRunningClient, mode registry.ClientActionMode) {
	if cl.Kind == registry.ClientKindIDEHost && (mode == registry.ActionRestartApp || mode == registry.ActionKillOnly) {
		clCopy := cl
		ideName := firstNonEmpty(cl.HostIDEName, cl.DisplayName)
		title := i18n.Tf("t_client_reload_confirm_ide_title", i18n.Args{"ide": ideName})
		label := i18n.T("t_client_reload_confirm_ide_ok")
		if mode == registry.ActionKillOnly {
			title = ideName + " · " + i18n.T("t_client_reload_btn_kill_only")
			label = i18n.T("t_client_reload_btn_kill_only")
		}
		m.confirm(host.ConfirmSpec{
			Title:        title,
			Message:      i18n.Tf("t_client_reload_confirm_ide_msg", i18n.Args{"ide": ideName}),
			ConfirmLabel: label,
			Danger:       true,
			OnConfirm: func() {
				m.runSingleClientReloadActionAsync(clCopy, mode)
			},
		})
		return
	}
	m.runSingleClientReloadActionAsync(cl, mode)
}

func (m *Module) allRequiredClientsResolvedInModal() bool {
	rm := &m.clientReloadModal
	if len(rm.Plan.ProbeErrors) > 0 {
		return false
	}
	for _, cl := range rm.Plan.Clients {
		if !cl.Required || cl.ManuallyConfirmed || cl.Kind == registry.ClientKindCLISession {
			continue
		}
		if cl.Stale && !rm.Resolved[cl.Key()] {
			return false
		}
	}
	return true
}

func (m *Module) batchRestartableClientsInModal() []registry.AffectedRunningClient {
	rm := &m.clientReloadModal
	out := make([]registry.AffectedRunningClient, 0, len(rm.Plan.Clients))
	for _, cl := range rm.Plan.Clients {
		if !cl.Required || !cl.Stale || rm.Resolved[cl.Key()] {
			continue
		}
		// 一键批量操作仅覆盖桌面软件、守护进程与独立插件后台进程，绝不批量关闭完整 IDE 编辑器窗口
		switch cl.ActionMode {
		case registry.ActionRestartApp:
			if cl.Kind == registry.ClientKindDesktopApp {
				out = append(out, cl)
			}
		case registry.ActionRestartDaemon, registry.ActionKillWorker:
			out = append(out, cl)
		}
	}
	return out
}

func (m *Module) runSingleClientReloadActionAsync(cl registry.AffectedRunningClient, mode registry.ClientActionMode) {
	rm := &m.clientReloadModal
	if rm.BusyClientID != "" || rm.BatchBusy {
		return
	}
	if m.isDemo() {
		msg := i18n.Tf("t_client_reload_result_restarted", i18n.Args{"name": cl.DisplayName})
		if mode == registry.ActionKillOnly {
			msg = i18n.Tf("t_client_reload_result_killed", i18n.Args{"name": cl.DisplayName, "count": max(1, len(cl.PIDs))})
		} else if mode == registry.ActionKillWorker {
			msg = i18n.Tf("t_client_reload_result_worker_killed", i18n.Args{"name": cl.DisplayName})
		} else if mode == registry.ActionRestartDaemon {
			msg = i18n.T("t_client_reload_result_daemon_restarted")
		}
		if rm.Results == nil {
			rm.Results = map[string]registry.ClientReloadActionResult{}
		}
		if rm.Resolved == nil {
			rm.Resolved = map[string]bool{}
		}
		if rm.Fresh == nil {
			rm.Fresh = map[string]bool{}
		}
		rm.Results[cl.Key()] = registry.ClientReloadActionResult{Success: true, Message: msg}
		rm.Resolved[cl.Key()] = true
		if mode == registry.ActionRestartApp || mode == registry.ActionRestartDaemon {
			rm.Fresh[cl.Key()] = true
		}
		if m.allRequiredClientsResolvedInModal() {
			m.pendingReloadPlan = nil
		}
		m.toast(cl.DisplayName, msg, "success")
		return
	}

	rm.BusyClientID = cl.Key()
	capturedSeq := rm.PlanSeq
	planEnv := resolveEnvForClientInPlan(rm.Plan, cl)
	req := rm.Plan.Request()

	run := func() {
		res := m.execClientReload(cl, mode, planEnv)
		var nextPlan *registry.ClientReloadPlan
		if res.Success {
			rechecked := m.evalClientReload(req)
			nextPlan = &rechecked
		}
		m.updateUI(func() {
			if m.clientReloadModal.PlanSeq != capturedSeq {
				return
			}
			m.clientReloadModal.BusyClientID = ""
			if m.clientReloadModal.Results == nil {
				m.clientReloadModal.Results = map[string]registry.ClientReloadActionResult{}
			}
			if m.clientReloadModal.Resolved == nil {
				m.clientReloadModal.Resolved = map[string]bool{}
			}
			if m.clientReloadModal.Fresh == nil {
				m.clientReloadModal.Fresh = map[string]bool{}
			}
			m.clientReloadModal.Results[cl.Key()] = res
			if res.Success {
				m.clientReloadModal.Resolved[cl.Key()] = true
				if mode == registry.ActionRestartApp || mode == registry.ActionRestartDaemon {
					m.clientReloadModal.Fresh[cl.Key()] = true
				}
				if nextPlan != nil {
					m.applyRecheckedPlanLocked(*nextPlan)
				}
				m.toast(cl.DisplayName, res.Message, "success")
			} else {
				m.toast(i18n.T("t_client_reload_toast_action_failed"), firstNonEmpty(res.Error, res.Message), "error")
			}
			m.syncPendingReloadPlanFromModalLocked()
		})
	}

	if m.disableDesktop() {
		run()
	} else {
		go run()
	}
}

func (m *Module) runBatchClientReloadAsync() {
	rm := &m.clientReloadModal
	if rm.BatchBusy || rm.BusyClientID != "" {
		return
	}
	targets := m.batchRestartableClientsInModal()
	if len(targets) == 0 {
		return
	}
	if m.isDemo() {
		for _, cl := range targets {
			if rm.Results == nil {
				rm.Results = map[string]registry.ClientReloadActionResult{}
			}
			if rm.Resolved == nil {
				rm.Resolved = map[string]bool{}
			}
			if rm.Fresh == nil {
				rm.Fresh = map[string]bool{}
			}
			rm.Resolved[cl.Key()] = true
			if cl.ActionMode == registry.ActionRestartApp || cl.ActionMode == registry.ActionRestartDaemon {
				rm.Fresh[cl.Key()] = true
			}
			rm.Results[cl.Key()] = registry.ClientReloadActionResult{
				Success: true,
				Message: i18n.Tf("t_client_reload_result_restarted", i18n.Args{"name": cl.DisplayName}),
			}
		}
		if m.allRequiredClientsResolvedInModal() {
			m.pendingReloadPlan = nil
		}
		m.toast(i18n.T("t_client_reload_modal_title"), i18n.Tf("t_client_reload_batch_done", i18n.Args{"ok": len(targets)}), "success")
		return
	}

	rm.BatchBusy = true
	capturedSeq := rm.PlanSeq
	planSnap := cloneClientReloadPlan(rm.Plan)
	req := planSnap.Request()

	run := func() {
		results := make(map[string]registry.ClientReloadActionResult, len(targets))
		okCnt, failCnt := 0, 0
		firstErr := ""
		for _, cl := range targets {
			res := m.execClientReload(cl, cl.ActionMode, resolveEnvForClientInPlan(planSnap, cl))
			results[cl.Key()] = res
			if res.Success {
				okCnt++
			} else {
				failCnt++
				if firstErr == "" {
					firstErr = firstNonEmpty(res.Error, res.Message)
				}
			}
		}
		rechecked := m.evalClientReload(req)
		m.updateUI(func() {
			if m.clientReloadModal.PlanSeq != capturedSeq {
				return
			}
			m.clientReloadModal.BatchBusy = false
			if m.clientReloadModal.Results == nil {
				m.clientReloadModal.Results = map[string]registry.ClientReloadActionResult{}
			}
			if m.clientReloadModal.Resolved == nil {
				m.clientReloadModal.Resolved = map[string]bool{}
			}
			if m.clientReloadModal.Fresh == nil {
				m.clientReloadModal.Fresh = map[string]bool{}
			}
			for id, res := range results {
				m.clientReloadModal.Results[id] = res
				if res.Success {
					m.clientReloadModal.Resolved[id] = true
					m.clientReloadModal.Fresh[id] = true
				}
			}
			m.applyRecheckedPlanLocked(rechecked)
			m.syncPendingReloadPlanFromModalLocked()
			if failCnt > 0 {
				m.toast(i18n.T("t_client_reload_toast_action_failed"), i18n.Tf("t_client_reload_batch_partial", i18n.Args{
					"ok":   okCnt,
					"fail": failCnt,
					"err":  firstErr,
				}), "warning")
			} else {
				m.toast(i18n.T("t_client_reload_modal_title"), i18n.Tf("t_client_reload_batch_done", i18n.Args{"ok": okCnt}), "success")
			}
		})
	}

	if m.disableDesktop() {
		run()
	} else {
		go run()
	}
}

func (m *Module) recheckClientReloadModalAsync() {
	rm := &m.clientReloadModal
	if rm.Rechecking || rm.BatchBusy || rm.BusyClientID != "" {
		return
	}
	if m.isDemo() {
		return
	}
	rm.Rechecking = true
	capturedSeq := rm.PlanSeq
	req := rm.Plan.Request()

	run := func() {
		rechecked := m.evalClientReload(req)
		m.updateUI(func() {
			if m.clientReloadModal.PlanSeq != capturedSeq {
				return
			}
			m.clientReloadModal.Rechecking = false
			m.applyRecheckedPlanLocked(rechecked)
			m.syncPendingReloadPlanFromModalLocked()
		})
	}

	if m.disableDesktop() {
		run()
	} else {
		go run()
	}
}

func (m *Module) applyRecheckedPlanLocked(rechecked registry.ClientReloadPlan) {
	rm := &m.clientReloadModal
	rechecked.ConfirmedRequests = append(rechecked.ConfirmedRequests, rm.Plan.ConfirmedRequests...)
	rechecked.ApplyConfirmations()
	rm.Plan.ProbeErrors = rechecked.ProbeErrors
	if rm.Resolved == nil {
		rm.Resolved = map[string]bool{}
	}
	if rm.Fresh == nil {
		rm.Fresh = map[string]bool{}
	}
	liveByID := make(map[string]registry.AffectedRunningClient, len(rechecked.Clients))
	for _, cl := range rechecked.Clients {
		liveByID[cl.Key()] = cl
	}
	// 更新既有列表中的运行态：已退出或已在新时间点后重启的条目标记为已解决，仍为陈旧进程的更新最新 PID 列表
	for i := range rm.Plan.Clients {
		cur := &rm.Plan.Clients[i]
		live, stillPresent := liveByID[cur.Key()]
		if !stillPresent {
			unknown := false
			for _, issue := range rechecked.ProbeErrors {
				unknown = unknown || issue.Request.MatchesClient(*cur)
			}
			if unknown {
				continue
			}
			cur.Stale = false
			cur.PIDs = nil
			rm.Resolved[cur.Key()] = true
			continue
		}
		confirmed := live.ManuallyConfirmed || (cur.ManuallyConfirmed && !live.ChangedAt.After(cur.ChangedAt))
		*cur = live
		cur.ManuallyConfirmed = confirmed
		if !live.Stale || confirmed {
			rm.Resolved[cur.Key()] = true
			rm.Fresh[cur.Key()] = !confirmed
		} else {
			delete(rm.Resolved, cur.Key())
			delete(rm.Fresh, cur.Key())
		}
	}
	// 若重新扫描发现了之前尚未启动的新受影响客户端且仍为陈旧，追加显示
	seen := make(map[string]bool, len(rm.Plan.Clients))
	for _, cl := range rm.Plan.Clients {
		seen[cl.Key()] = true
	}
	for _, live := range rechecked.Clients {
		if !seen[live.Key()] && live.Stale {
			rm.Plan.Clients = append(rm.Plan.Clients, live)
		}
	}
}

func (m *Module) renderPendingReloadBanner(c *ui.Context, p uikit.Palette) {
	if m.pendingReloadPlan == nil {
		return
	}
	cnt := m.pendingReloadPlan.RequiredBlockingCount()
	if cnt <= 0 && len(m.pendingReloadPlan.ProbeErrors) == 0 {
		m.pendingReloadPlan = nil
		return
	}
	names := make([]string, 0, cnt)
	for _, cl := range m.pendingReloadPlan.Clients {
		if cl.Required && cl.Stale && !cl.ManuallyConfirmed && cl.Kind != registry.ClientKindCLISession {
			names = append(names, cl.DisplayName)
		}
	}
	planCopy := cloneClientReloadPlan(*m.pendingReloadPlan)

	ui.Row(c.Key("agents-pending-reload-banner")).FillWidth().Padding(9, 12).Gap(10).Radius(9).
		AlignItems(ui.Center).Wrap().Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.45)).Children(func() {
		ui.Icon(c, uikit.IconAlert).Size(15, 15).TextColor(p.Warning).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(220).Gap(2).Children(func() {
			title := i18n.Tf("t_client_reload_banner_title", i18n.Args{"count": cnt})
			if len(planCopy.ProbeErrors) > 0 {
				title = i18n.T("t_client_reload_probe_failed")
			}
			ui.Text(c, title).
				FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Warning)
			if len(names) > 0 {
				ui.Text(c, planCopy.AgentName+" · "+strings.Join(names, " / ")).
					FontSize(p.FS(11)).TextColor(p.TextSecondary).SingleLine()
			}
		})
		if uikit.RenderPrimaryAction(c, p, "agents-reload-banner-open", uikit.IconRefresh, i18n.T("t_client_reload_banner_btn_manage")) {
			m.OpenClientReloadModal(planCopy)
		}
		if uikit.RenderPillButton(c, p, "agents-reload-banner-dismiss", nil, i18n.T("t_client_reload_banner_btn_dismiss"), false) {
			m.dismissPendingReloadBanner()
		}
	})
}

func (m *Module) renderClientReloadModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("client-reload-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(38).Children(func() {
			if !m.clientReloadModal.Open {
				return
			}
			rm := &m.clientReloadModal
			back := ui.Box(c.Key("cr-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && rm.BusyClientID == "" && !rm.BatchBusy {
				m.closeClientReloadModal()
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("cr-panel")).Selectable().Width(m.coreModalWidth(c, 650, 48)).MaxHeight(680).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_client_reload_modal_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					// 顶部标题栏
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
						ui.Icon(c, uikit.IconAlert).Size(16, 16).TextColor(p.Warning).Shrink(0)
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c, i18n.T("t_client_reload_modal_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text)
							ui.Text(c, i18n.Tf("t_client_reload_modal_subtitle", i18n.Args{
								"agent":  firstNonEmpty(rm.Plan.AgentName, rm.Plan.AgentID),
								"change": clientReloadChangeLabel(rm.Plan.ChangeKind),
							})).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
						})
						if uikit.RenderIconButton(c, p, "cr-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) && rm.BusyClientID == "" && !rm.BatchBusy {
							m.closeClientReloadModal()
						}
					})

					// 客户端明细列表
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							if m.allRequiredClientsResolvedInModal() {
								ui.Row(c).FillWidth().Padding(10, 12).Gap(8).Radius(9).AlignItems(ui.Center).
									Background(p.SuccessSoft).Border(1, p.Success.Alpha(0.38)).Children(func() {
									ui.Icon(c, uikit.IconCheck).Size(15, 15).TextColor(p.Success).Shrink(0)
									ui.Text(c, i18n.T("t_client_reload_all_resolved")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Success).Grow(1)
								})
							}
							for _, issue := range rm.Plan.ProbeErrors {
								ui.Column(c.Key("cr-probe-"+issue.Request.Key())).FillWidth().Padding(11, 13).Gap(7).
									Radius(10).Background(p.WarningSoft).Children(func() {
									ui.Text(c, i18n.T("t_client_reload_probe_failed")).FontSize(p.FS(12)).TextColor(p.Warning)
									ui.Text(c, firstNonEmpty(issue.Request.AgentName, issue.Request.AgentID)+" · "+firstNonEmpty(issue.Request.Env.Label, issue.Request.Env.ID)).FontSize(p.FS(11.5)).TextColor(p.Text)
									ui.Text(c, issue.Message).FontSize(p.FS(11)).TextColor(p.TextSecondary)
									if uikit.RenderPillButton(c, p, "cr-probe-confirm-"+issue.Request.Key(), uikit.IconCheck, i18n.T("t_client_reload_btn_confirm_reloaded"), false) {
										m.acknowledgeReloadProbe(issue)
									}
								})
							}

							for i := range rm.Plan.Clients {
								cl := rm.Plan.Clients[i]
								m.renderClientReloadCard(c, p, cl)
							}
						})
					})

					// 底部操作栏
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Wrap().Background(p.Card).Shrink(0).Children(func() {
						recheckLbl := i18n.T("t_client_reload_btn_recheck")
						if rm.Rechecking {
							recheckLbl = i18n.T("t_client_reload_btn_working")
						}
						if uikit.RenderPillButton(c, p, "cr-recheck", uikit.IconRefresh, recheckLbl, false) {
							m.recheckClientReloadModalAsync()
						}
						ui.Spacer(c)
						batchTargets := m.batchRestartableClientsInModal()
						if len(batchTargets) > 1 {
							batchLbl := i18n.T("t_client_reload_btn_restart_all")
							if rm.BatchBusy {
								batchLbl = i18n.T("t_client_reload_btn_working")
							}
							if uikit.RenderDangerAction(c, p, "cr-restart-all", uikit.IconRefresh, batchLbl) {
								m.runBatchClientReloadAsync()
							}
						}
						closeLbl := i18n.T("t_client_reload_btn_later")
						if m.allRequiredClientsResolvedInModal() {
							closeLbl = i18n.T("t_client_reload_btn_done")
						}
						if uikit.RenderPillButton(c, p, "cr-later", nil, closeLbl, false) && rm.BusyClientID == "" && !rm.BatchBusy {
							m.closeClientReloadModal()
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderClientReloadCard(c *ui.Context, p uikit.Palette, cl registry.AffectedRunningClient) {
	rm := &m.clientReloadModal
	resolved := rm.Resolved[cl.Key()] || !cl.Stale || cl.ManuallyConfirmed
	fresh := rm.Fresh[cl.Key()]
	busy := rm.BatchBusy || rm.BusyClientID == cl.Key()
	res, hasRes := rm.Results[cl.Key()]

	cardBg := p.SurfaceSub
	cardBorder := p.Border
	if resolved {
		cardBg = p.SuccessSoft
		cardBorder = p.Success.Alpha(0.32)
	} else if cl.Required {
		cardBg = p.Card
		cardBorder = p.Warning.Alpha(0.45)
	}

	ui.Column(c.Key("cr-card-"+cl.Key())).FillWidth().Padding(11, 13).Gap(7).Radius(10).
		Background(cardBg).Border(1, cardBorder).Children(func() {
		// 标题与徽标行
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, clientReloadKindLabel(cl.Kind))
			ui.Text(c, cl.DisplayName).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			if resolved {
				statusLbl := i18n.T("t_client_reload_badge_exited")
				if cl.ManuallyConfirmed {
					statusLbl = i18n.T("t_client_reload_badge_confirmed")
				} else if fresh {
					statusLbl = i18n.T("t_client_reload_badge_fresh")
				}
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, statusLbl)
			} else {
				if cl.Required {
					uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_client_reload_badge_required"))
				} else {
					uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.T("t_client_reload_badge_optional"))
				}
				if cl.Stale {
					uikit.RenderTinyTag(c, p, p.DangerSoft, p.Danger, i18n.T("t_client_reload_badge_stale"))
				}
			}
		})

		// 进程元信息
		if cl.ProcessName != "" || len(cl.PIDs) > 0 {
			procName := firstNonEmpty(cl.ProcessName, cl.DisplayName)
			procCount := max(1, len(cl.PIDs))
			var meta string
			if !cl.StartedAt.IsZero() {
				meta = i18n.Tf("t_client_reload_proc_meta", i18n.Args{
					"proc":  procName,
					"count": procCount,
					"time":  cl.StartedAt.In(time.Local).Format("15:04:05"),
				})
			} else {
				meta = i18n.Tf("t_client_reload_proc_meta_notime", i18n.Args{
					"proc":  procName,
					"count": procCount,
				})
			}
			if cl.Env.Kind != "" {
				ui.Text(c, firstNonEmpty(cl.Env.Label, cl.Env.ID, string(cl.Env.Kind))).FontSize(p.FS(11)).TextColor(p.TextMuted)
			}
			ui.Text(c, meta).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight)
		}

		// 原因说明与操作建议
		if reason := cl.LocalizedReason(); reason != "" {
			ui.Text(c, reason).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
		}
		if guide := cl.LocalizedGuideHint(); guide != "" && !resolved {
			ui.Text(c, guide).FontSize(p.FS(11)).TextColor(p.TextMuted)
		}

		// 执行回执
		if hasRes {
			fg := p.Success
			txt := res.Message
			if !res.Success {
				fg = p.Danger
				txt = firstNonEmpty(res.Error, res.Message)
			}
			if txt != "" {
				ui.Text(c, txt).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(fg)
			}
		}

		// 精确操作按钮行（全部带清晰简短文字标签）
		if !resolved {
			ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				switch cl.ActionMode {
				case registry.ActionRestartApp:
					if cl.CanRestartApp {
						lbl := i18n.T("t_client_reload_btn_restart_app")
						if cl.Kind == registry.ClientKindIDEHost {
							lbl = i18n.T("t_client_reload_btn_restart_ide")
						}
						if busy {
							lbl = i18n.T("t_client_reload_btn_working")
						}
						if uikit.RenderDangerAction(c, p, "cr-act-restart-"+cl.Key(), uikit.IconRefresh, lbl) {
							m.requestClientReloadAction(cl, registry.ActionRestartApp)
						}
					}
					if cl.CanKillOnly {
						lbl := i18n.T("t_client_reload_btn_kill_only")
						if busy {
							lbl = i18n.T("t_client_reload_btn_working")
						}
						if uikit.RenderPillButton(c, p, "cr-act-kill-"+cl.Key(), uikit.IconClose, lbl, false) {
							m.requestClientReloadAction(cl, registry.ActionKillOnly)
						}
					}

				case registry.ActionRestartDaemon:
					lbl := i18n.T("t_client_reload_btn_restart_daemon")
					if busy {
						lbl = i18n.T("t_client_reload_btn_working")
					}
					if uikit.RenderPrimaryAction(c, p, "cr-act-daemon-"+cl.Key(), uikit.IconRefresh, lbl) {
						m.runSingleClientReloadActionAsync(cl, registry.ActionRestartDaemon)
					}
					if cl.CanKillOnly {
						if uikit.RenderPillButton(c, p, "cr-act-daemon-kill-"+cl.Key(), uikit.IconClose, i18n.T("t_client_reload_btn_kill_only"), false) {
							m.runSingleClientReloadActionAsync(cl, registry.ActionKillOnly)
						}
					}

				case registry.ActionKillWorker:
					lbl := i18n.T("t_client_reload_btn_kill_worker")
					if busy {
						lbl = i18n.T("t_client_reload_btn_working")
					}
					if uikit.RenderPrimaryAction(c, p, "cr-act-worker-"+cl.Key(), uikit.IconRefresh, lbl) {
						m.runSingleClientReloadActionAsync(cl, registry.ActionKillWorker)
					}
					if uikit.RenderPillButton(c, p, "cr-act-copy-"+cl.Key(), uikit.IconCopy, i18n.T("t_client_reload_btn_copy_reload_cmd"), false) {
						m.copyVSCodeReloadCommand(firstNonEmpty(cl.HostIDEName, cl.DisplayName))
					}

				case registry.ActionReloadIDEGuide:
					if uikit.RenderPrimaryAction(c, p, "cr-act-copy-"+cl.Key(), uikit.IconCopy, i18n.T("t_client_reload_btn_copy_reload_cmd")) {
						m.copyVSCodeReloadCommand(firstNonEmpty(cl.HostIDEName, cl.DisplayName))
					}
					if cl.CanRestartApp {
						lbl := i18n.T("t_client_reload_btn_restart_ide")
						if busy {
							lbl = i18n.T("t_client_reload_btn_working")
						}
						if uikit.RenderDangerAction(c, p, "cr-act-ide-restart-"+cl.Key(), uikit.IconRefresh, lbl) {
							m.requestClientReloadAction(cl, registry.ActionRestartApp)
						}
					}

				case registry.ActionNewCLISession:
					if cl.CLICommand != "" {
						if uikit.RenderPillButton(c, p, "cr-act-cli-"+cl.Key(), uikit.IconTerminal, i18n.T("t_client_reload_btn_open_new_cli"), false) {
							if m.host != nil && m.host.Terminal() != nil {
								if err := m.host.Terminal().Open(host.TerminalLaunchRequest{
									Title:   cl.DisplayName,
									Command: cl.CLICommand,
									Env:     resolveEnvForClientInPlan(rm.Plan, cl),
									AgentID: cl.AgentID,
								}); err != nil {
									m.toast(i18n.T("t_agents_toast_term_launch_failed"), i18n.FormatError(err), "error")
								}
							}
						}
					}
					if cl.Kind == registry.ClientKindIDEHost || cl.Kind == registry.ClientKindIDEExtension {
						if uikit.RenderPillButton(c, p, "cr-confirm-"+cl.Key(), uikit.IconCheck, i18n.T("t_client_reload_btn_confirm_reloaded"), false) {
							m.acknowledgeClientReload(cl)
						}
					}
				}
			})
		}
	})
}

func (m *Module) copyVSCodeReloadCommand(ideName string) {
	if m.host != nil {
		m.host.CopyToClipboard(vscodeReloadWindowCommand)
	}
	m.toast(
		i18n.T("t_client_reload_copied_cmd_title"),
		i18n.Tf("t_client_reload_copied_cmd_desc", i18n.Args{"ide": ideName}),
		"info",
	)
}

func (m *Module) acknowledgeClientReload(client registry.AffectedRunningClient) {
	rm := &m.clientReloadModal
	if rm.BatchBusy || rm.BusyClientID != "" || rm.Rechecking {
		return
	}
	for i := range rm.Plan.Clients {
		cl := &rm.Plan.Clients[i]
		if cl.Key() != client.Key() {
			continue
		}
		cl.ManuallyConfirmed = true
		rm.Resolved[cl.Key()] = true
		rm.Fresh[cl.Key()] = false
		rm.Results[cl.Key()] = registry.ClientReloadActionResult{Success: true, Message: i18n.T("t_client_reload_result_confirmed")}
		break
	}
	m.syncPendingReloadPlanFromModalLocked()
}

func (m *Module) acknowledgeReloadProbe(issue registry.ClientReloadProbeError) {
	rm := &m.clientReloadModal
	if rm.BatchBusy || rm.BusyClientID != "" || rm.Rechecking {
		return
	}
	rm.Plan.ConfirmedRequests = append(rm.Plan.ConfirmedRequests, issue.Request)
	rm.Plan.ApplyConfirmations()
	for i := range rm.Plan.Clients {
		cl := &rm.Plan.Clients[i]
		if issue.Request.MatchesClient(*cl) {
			cl.ManuallyConfirmed = true
			rm.Resolved[cl.Key()] = true
			rm.Fresh[cl.Key()] = false
		}
	}
	m.toast(i18n.T("t_client_reload_badge_confirmed"), i18n.T("t_client_reload_result_confirmed"), "info")
	m.syncPendingReloadPlanFromModalLocked()
}

func clientReloadKindLabel(k registry.AffectedClientKind) string {
	switch k {
	case registry.ClientKindDesktopApp:
		return i18n.T("t_client_reload_kind_desktop")
	case registry.ClientKindDaemon:
		return i18n.T("t_client_reload_kind_daemon")
	case registry.ClientKindIDEExtension:
		return i18n.T("t_client_reload_kind_extension")
	case registry.ClientKindIDEHost:
		return i18n.T("t_client_reload_kind_ide")
	default:
		return i18n.T("t_client_reload_kind_cli")
	}
}

func clientReloadChangeLabel(k registry.ClientChangeKind) string {
	switch k {
	case registry.ChangeKindAccount:
		return i18n.T("t_client_reload_change_account")
	case registry.ChangeKindMCP:
		return i18n.T("t_client_reload_change_mcp")
	default:
		return i18n.T("t_client_reload_change_config")
	}
}

func cloneClientReloadPlan(src registry.ClientReloadPlan) registry.ClientReloadPlan {
	dst := src
	dst.ProbeErrors = append([]registry.ClientReloadProbeError(nil), src.ProbeErrors...)
	dst.ConfirmedRequests = append([]registry.ClientReloadRequest(nil), src.ConfirmedRequests...)
	if len(src.WrittenPaths) > 0 {
		dst.WrittenPaths = append([]string(nil), src.WrittenPaths...)
	}
	if len(src.SourceRequests) > 0 {
		dst.SourceRequests = make([]registry.ClientReloadRequest, len(src.SourceRequests))
		for i, sr := range src.SourceRequests {
			cpReq := sr
			if len(sr.WrittenPaths) > 0 {
				cpReq.WrittenPaths = append([]string(nil), sr.WrittenPaths...)
			}
			cpReq.SubRequests = nil
			dst.SourceRequests[i] = cpReq
		}
	}
	if len(src.Clients) > 0 {
		dst.Clients = make([]registry.AffectedRunningClient, len(src.Clients))
		for i, cl := range src.Clients {
			cp := cl
			if len(cl.PIDs) > 0 {
				cp.PIDs = append([]int(nil), cl.PIDs...)
			}
			if len(cl.PIDStartTimes) > 0 {
				cp.PIDStartTimes = make(map[int]time.Time, len(cl.PIDStartTimes))
				for pid, st := range cl.PIDStartTimes {
					cp.PIDStartTimes[pid] = st
				}
			}
			if len(cl.PIDFiletimes) > 0 {
				cp.PIDFiletimes = make(map[int]uint64, len(cl.PIDFiletimes))
				for pid, ft := range cl.PIDFiletimes {
					cp.PIDFiletimes[pid] = ft
				}
			}
			if len(cl.ReasonArgs) > 0 {
				cp.ReasonArgs = make(i18n.Args, len(cl.ReasonArgs))
				for k, v := range cl.ReasonArgs {
					cp.ReasonArgs[k] = v
				}
			}
			if len(cl.GuideHintArgs) > 0 {
				cp.GuideHintArgs = make(i18n.Args, len(cl.GuideHintArgs))
				for k, v := range cl.GuideHintArgs {
					cp.GuideHintArgs[k] = v
				}
			}
			dst.Clients[i] = cp
		}
	}
	return dst
}
