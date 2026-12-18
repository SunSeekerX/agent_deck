package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"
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

const (
	uninstallMaxLogLines       = 240
	uninstallLogFlushInterval  = 40 * time.Millisecond
	pendingLifecycleExpireTime = 3 * time.Minute
	pendingLifecycleMaxPolls   = 18
)

type agentUninstallModalState struct {
	Open             bool
	AgentKey         string
	Agent            registry.DiscoveredAgent
	InspectSeq       uint64
	Inspecting       bool
	Inspection       registry.AgentUninstallInspection
	SelectedLocID    string
	ManualExpanded   bool
	CleanupExpanded  bool
	SelectedCleanups map[string]bool
	Running          bool
	OutputLines      []string
	Result           *registry.AgentUninstallResult
}

type pendingLifecycleEntry struct {
	AgentID        string
	EnvID          string
	Action         string // "uninstall" | "install"
	Plan           *registry.AgentUninstallPlan
	PrevInstalled  bool
	PrevHasCLI     bool
	PrevHasApp     bool
	PrevCLIPath    string
	PrevAppExePath string
	PrevVersion    string
	StartedAt      time.Time
	PollCount      int
}

func (m *Module) bumpUninstall() {
	m.uninstallRev.Bump()
	m.modalRev.Bump()
}

func (m *Module) runInspectAgentUninstall(ctx context.Context, ag registry.DiscoveredAgent, allAgents []registry.DiscoveredAgent) registry.AgentUninstallInspection {
	if m.inspectUninstallFn != nil {
		return m.inspectUninstallFn(ctx, ag, allAgents)
	}
	return registry.InspectAgentUninstall(ctx, ag, allAgents)
}

func (m *Module) runExecuteAgentUninstall(ctx context.Context, ag registry.DiscoveredAgent, plan registry.AgentUninstallPlan, opts registry.UninstallExecOptions) registry.AgentUninstallResult {
	if m.executeUninstallFn != nil {
		return m.executeUninstallFn(ctx, ag, plan, opts)
	}
	return registry.ExecuteAgentUninstall(ctx, ag, plan, opts)
}

// OpenAgentUninstallModal 打开指定 Agent 的安全卸载与可选配置清理弹窗，并异步探测全部安装副本与归属。
func (m *Module) OpenAgentUninstallModal(ag registry.DiscoveredAgent) {
	seq := m.uninstallModal.InspectSeq + 1
	m.uninstallModal = agentUninstallModalState{
		Open:             true,
		AgentKey:         ag.Key,
		Agent:            ag,
		InspectSeq:       seq,
		Inspecting:       true,
		SelectedCleanups: map[string]bool{},
	}
	m.bumpUninstall()

	if m.isDemo() {
		ins := m.buildDemoUninstallInspection(ag)
		m.applyUninstallInspectionLocked(seq, ins)
		m.bumpUninstall()
		return
	}

	m.startUninstallInspectionAsync(ag, seq)
}

func (m *Module) refreshUninstallInspection() {
	um := &m.uninstallModal
	if !um.Open || um.Running || um.Inspecting {
		return
	}
	ag := um.Agent
	if latest, _, ok := m.findAgentByKey(um.AgentKey); ok {
		ag = latest
		um.Agent = latest
	}
	um.InspectSeq++
	seq := um.InspectSeq
	um.Inspecting = true
	um.Result = nil
	um.OutputLines = nil
	m.bumpUninstall()

	if m.isDemo() {
		ins := m.buildDemoUninstallInspection(ag)
		m.applyUninstallInspectionLocked(seq, ins)
		m.bumpUninstall()
		return
	}
	m.startUninstallInspectionAsync(ag, seq)
}

func (m *Module) startUninstallInspectionAsync(ag registry.DiscoveredAgent, seq uint64) {
	allSnap := append([]registry.DiscoveredAgent(nil), m.agents...)
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		ins := m.runInspectAgentUninstall(ctx, ag, allSnap)
		m.updateUI(func() {
			if !m.uninstallModal.Open || m.uninstallModal.InspectSeq != seq {
				return
			}
			m.applyUninstallInspectionLocked(seq, ins)
			m.bumpUninstall()
		})
	}
	if m.disableDesktop() {
		run()
	} else {
		go run()
	}
}

func (m *Module) applyUninstallInspectionLocked(seq uint64, ins registry.AgentUninstallInspection) {
	um := &m.uninstallModal
	if um.InspectSeq != seq {
		return
	}
	um.Inspecting = false
	um.Inspection = ins
	um.SelectedCleanups = map[string]bool{}
	um.CleanupExpanded = false
	// 安全铁律：仅当检测到唯一安装副本且拥有核验通过的卸载计划时自动预选；存在多副本时严禁预选
	if len(ins.Installations) == 1 && ins.Installations[0].Plan != nil {
		um.SelectedLocID = ins.Installations[0].ID
	} else {
		um.SelectedLocID = ""
	}
	um.ManualExpanded = !ins.HasAnyAutoPlan() && len(ins.ManualCommands) > 0
}

func (m *Module) selectedUninstallLocation() *registry.AgentInstallLocation {
	um := &m.uninstallModal
	if um.SelectedLocID == "" {
		return nil
	}
	for i := range um.Inspection.Installations {
		if um.Inspection.Installations[i].ID == um.SelectedLocID {
			return &um.Inspection.Installations[i]
		}
	}
	return nil
}

func (m *Module) effectiveCleanupLock(t registry.CleanupTarget) (bool, string) {
	if t.SharedWithSibling {
		return true, t.LockedBySiblingName
	}
	ins := m.uninstallModal.Inspection
	if len(ins.Installations) > 1 {
		var others []string
		for _, loc := range ins.Installations {
			if loc.ID == m.uninstallModal.SelectedLocID {
				continue
			}
			lbl := strings.TrimSpace(loc.SourceLabel)
			if lbl == "" {
				lbl = loc.Channel
			}
			if lbl != "" {
				others = append(others, lbl)
			}
			if len(others) >= 2 {
				break
			}
		}
		if len(others) > 0 {
			return true, ins.AgentName + " (" + strings.Join(others, " / ") + ")"
		}
		return true, ins.AgentName
	}
	return false, ""
}

func (m *Module) selectedCleanupCount() int {
	cnt := 0
	for _, t := range m.uninstallModal.Inspection.CleanupTargets {
		locked, _ := m.effectiveCleanupLock(t)
		if !locked && m.uninstallModal.SelectedCleanups[t.Path] {
			cnt++
		}
	}
	return cnt
}

func (m *Module) selectedCleanupPaths() []string {
	var out []string
	for _, t := range m.uninstallModal.Inspection.CleanupTargets {
		locked, _ := m.effectiveCleanupLock(t)
		if !locked && m.uninstallModal.SelectedCleanups[t.Path] {
			out = append(out, t.Path)
		}
	}
	return out
}

func (m *Module) closeUninstallModal() {
	if m.uninstallModal.Running {
		return
	}
	m.uninstallModal.Open = false
	m.uninstallModal.InspectSeq++
	m.bumpUninstall()
}

func (m *Module) executeSelectedUninstallBackground() {
	um := &m.uninstallModal
	if um.Running || um.Inspecting {
		return
	}
	loc := m.selectedUninstallLocation()
	if loc == nil || loc.Plan == nil || !loc.Plan.CanRunSilent {
		return
	}
	ag := um.Agent
	plan := *loc.Plan
	cleanupPaths := m.selectedCleanupPaths()

	m.trackFeature(telemetry.CategoryClick, "agents.uninstall.background", string(host.ModuleAgents), map[string]string{
		"agent":   ag.Spec.ID,
		"channel": plan.Channel,
	})

	// 自定义配置仅从 AgentDeck 纳管中移除，绝不删除磁盘原文件
	if plan.Kind == "custom" || strings.HasPrefix(ag.Spec.ID, "custom:") {
		m.removeCustomConfigForAgent(ag)
		return
	}

	if m.isDemo() {
		res := registry.AgentUninstallResult{
			Success:         true,
			VerifiedRemoved: true,
			Output:          "[demo] " + plan.Command,
			CleanedPaths:    cleanupPaths,
		}
		if len(cleanupPaths) > 0 {
			for _, p := range cleanupPaths {
				res.BackupPaths = append(res.BackupPaths, p+".demo.bak")
			}
		}
		um.OutputLines = []string{"[demo] " + plan.Command}
		um.Result = &res
		m.toast(i18n.T("t_demo_mode_title"), i18n.Tf("t_agents_uninst_toast_ok", i18n.Args{"name": ag.Spec.Name}), "success")
		m.bumpUninstall()
		return
	}

	um.Running = true
	um.OutputLines = nil
	um.Result = nil
	m.bumpUninstall()

	snapDir := m.snapDir()
	maxSnaps := m.cfg().EffectiveMaxSnapshots()
	allSnap := append([]registry.DiscoveredAgent(nil), m.agents...)

	run := func() {
		var (
			logMu      sync.Mutex
			pendingLog []string
			lastFlush  time.Time
		)
		flushLogs := func(force bool) {
			logMu.Lock()
			if len(pendingLog) == 0 {
				logMu.Unlock()
				return
			}
			now := time.Now()
			if !force && !lastFlush.IsZero() && now.Sub(lastFlush) < uninstallLogFlushInterval {
				logMu.Unlock()
				return
			}
			batch := pendingLog
			pendingLog = nil
			lastFlush = now
			logMu.Unlock()

			m.updateUI(func() {
				m.appendUninstallLogLinesLocked(batch)
				m.uninstallRev.Bump()
			})
		}

		opts := registry.UninstallExecOptions{
			Timeout:      180 * time.Second,
			SnapDir:      snapDir,
			MaxSnaps:     maxSnaps,
			CleanupPaths: cleanupPaths,
			AllAgents:    allSnap,
			OnOutput: func(line string) {
				logMu.Lock()
				pendingLog = append(pendingLog, line)
				logMu.Unlock()
				flushLogs(false)
			},
		}
		ctx, cancel := context.WithTimeout(context.Background(), 185*time.Second)
		defer cancel()

		res := m.runExecuteAgentUninstall(ctx, ag, plan, opts)
		flushLogs(true)

		m.updateUI(func() {
			m.uninstallModal.Running = false
			cp := res
			m.uninstallModal.Result = &cp
			if res.Output != "" && len(m.uninstallModal.OutputLines) == 0 {
				m.appendUninstallLogLinesLocked(strings.Split(res.Output, "\n"))
			}
			if res.Success {
				if m.agentVersions != nil {
					delete(m.agentVersions, ag.Key)
				}
				m.toast(i18n.T("t_agents_uninst_modal_title"), i18n.Tf("t_agents_uninst_toast_ok", i18n.Args{"name": ag.Spec.Name}), "success")
				m.RefreshAgentsAsync()
			} else if res.Error != "" {
				m.toast(i18n.T("t_agents_uninst_modal_title"), res.Error, "error")
			}
			m.bumpUninstall()
		})
	}

	if m.disableDesktop() {
		run()
	} else {
		go run()
	}
}

func (m *Module) appendUninstallLogLinesLocked(lines []string) {
	for _, line := range lines {
		trimmed := strings.TrimRight(line, "\r\n")
		if strings.TrimSpace(trimmed) == "" {
			continue
		}
		m.uninstallModal.OutputLines = append(m.uninstallModal.OutputLines, trimmed)
	}
	if len(m.uninstallModal.OutputLines) > uninstallMaxLogLines {
		m.uninstallModal.OutputLines = m.uninstallModal.OutputLines[len(m.uninstallModal.OutputLines)-uninstallMaxLogLines:]
	}
}

func (m *Module) removeCustomConfigForAgent(ag registry.DiscoveredAgent) {
	customID := strings.TrimPrefix(ag.Spec.ID, "custom:")
	if m.isDemo() {
		next := make([]registry.DiscoveredAgent, 0, len(m.agents))
		for _, item := range m.agents {
			if item.Key != ag.Key {
				next = append(next, item)
			}
		}
		m.agents = next
		m.uninstallModal.Open = false
		m.toast(i18n.T("t_demo_mode_title"), i18n.Tf("t_agents_uninst_toast_custom_removed", i18n.Args{"name": ag.Spec.Name}), "success")
		m.bumpList()
		m.bumpUninstall()
		return
	}
	if m.host != nil {
		m.host.UpdateConfig(func(cfg *appcfg.Config) {
			kept := make([]appcfg.CustomConfigEntry, 0, len(cfg.CustomConfigs))
			for _, entry := range cfg.CustomConfigs {
				if (customID != "" && entry.ID == customID) ||
					(ag.PrimaryConfigPath != "" && strings.EqualFold(strings.TrimSpace(entry.Path), strings.TrimSpace(ag.PrimaryConfigPath))) {
					continue
				}
				kept = append(kept, entry)
			}
			cfg.CustomConfigs = kept
		})
		m.host.SaveConfigAsync()
	}
	m.uninstallModal.Open = false
	m.toast(i18n.T("t_agents_uninst_custom_title"), i18n.Tf("t_agents_uninst_toast_custom_removed", i18n.Args{"name": ag.Spec.Name}), "success")
	m.RefreshAgentsAsync()
	m.bumpUninstall()
}

func (m *Module) resolveTerminalLaunchForPlan(ag registry.DiscoveredAgent, plan registry.AgentUninstallPlan, external bool) (host.TerminalLaunchRequest, string) {
	req := host.TerminalLaunchRequest{
		Title:         ag.Spec.Name + " Uninstall",
		WorkDir:       ag.Env.HomeDir,
		Env:           ag.Env,
		AgentID:       ag.Spec.ID,
		ForceExternal: external,
	}
	shellFamily := "powershell"
	if ag.Env.Kind == envscan.KindWSL {
		shellFamily = "sh"
	} else if m.host != nil {
		if planner, ok := m.host.Terminal().(host.CommandLaunchPlanner); ok {
			if prepared, termCtx, err := planner.PrepareCommandLaunch(req); err == nil {
				req = prepared
				if strings.TrimSpace(termCtx.ShellFamily) != "" {
					shellFamily = strings.ToLower(strings.TrimSpace(termCtx.ShellFamily))
				}
			}
		} else {
			prof := strings.ToLower(strings.TrimSpace(m.cfg().TerminalProfile))
			switch prof {
			case "cmd":
				shellFamily = "cmd"
			case "gitbash", "bash":
				shellFamily = "bash"
			case "pwsh", "powershell":
				shellFamily = prof
			}
		}
	}
	req.Command = registry.FormatUninstallPlanForShell(plan, shellFamily)
	return req, shellFamily
}

func (m *Module) executeUninstallInTerminal(ag registry.DiscoveredAgent, plan registry.AgentUninstallPlan, external bool) {
	// 若用户勾选了可选配置清理，拒绝在终端模式静默丢弃清理项，强制引导走后台安全卸载（快照 + 回收站/WSL Trash）
	if len(m.selectedCleanupPaths()) > 0 {
		m.toast(i18n.T("t_agents_uninst_modal_title"), i18n.T("t_agents_uninst_cleanup_bg_only_hint"), "warning")
		return
	}

	m.trackFeature(telemetry.CategoryLaunch, "agents.uninstall.terminal", string(host.ModuleAgents), map[string]string{
		"agent":   ag.Spec.ID,
		"channel": plan.Channel,
	})
	if m.isDemo() {
		req, _ := m.resolveTerminalLaunchForPlan(ag, plan, external)
		m.toast(i18n.T("t_demo_mode_title"), i18n.Tf("t_agents_uninst_toast_term_started", i18n.Args{"name": ag.Spec.Name})+" · "+req.Command, "info")
		m.closeUninstallModal()
		return
	}

	// 与后台卸载保持同等安全门槛：打开终端前必须重算归属与计划，杜绝执行预览后已漂移的旧命令
	allSnap := append([]registry.DiscoveredAgent(nil), m.agents...)
	seq := m.uninstallModal.InspectSeq
	m.uninstallModal.Running = true
	m.bumpUninstall()

	verifyAndLaunch := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		fresh := m.runInspectAgentUninstall(ctx, ag, allSnap)
		var matched *registry.AgentUninstallPlan
		for i := range fresh.Installations {
			loc := fresh.Installations[i]
			if loc.Plan != nil && loc.Plan.SameTarget(plan) {
				if plan.DesktopRegistryKey != "" && loc.Plan.DesktopRegistryKey != plan.DesktopRegistryKey {
					continue
				}
				matched = loc.Plan
				break
			}
		}
		ok := matched != nil && matched.EqualForConfirmation(plan)

		m.updateUI(func() {
			m.uninstallModal.Running = false
			if !m.uninstallModal.Open || m.uninstallModal.InspectSeq != seq {
				m.bumpUninstall()
				return
			}
			if !ok {
				m.applyUninstallInspectionLocked(seq, fresh)
				m.toast(i18n.T("t_agents_uninst_modal_title"), i18n.T("t_agents_uninst_reverify_failed"), "error")
				m.bumpUninstall()
				return
			}
			verifiedPlan := *matched
			req, _ := m.resolveTerminalLaunchForPlan(ag, verifiedPlan, external)
			if strings.TrimSpace(req.Command) == "" {
				m.bumpUninstall()
				return
			}
			if m.host != nil && m.host.Terminal() != nil {
				if err := m.host.Terminal().Open(req); err != nil {
					m.toast(i18n.T("t_agents_toast_term_launch_failed"), i18n.FormatError(err), "error")
					m.bumpUninstall()
					return
				}
			}
			m.markPendingUninstall(ag, &verifiedPlan)
			m.toast(i18n.T("t_agents_uninst_modal_title"), i18n.Tf("t_agents_uninst_toast_term_started", i18n.Args{"name": ag.Spec.Name}), "info")
			m.closeUninstallModal()
		})
	}

	if m.disableDesktop() {
		verifyAndLaunch()
	} else {
		go verifyAndLaunch()
	}
}

func (m *Module) executeManualUninstallInTerminal(ag registry.DiscoveredAgent, item registry.ManualUninstallItem) {
	// 与自动计划终端入口保持一致：已勾选可选配置清理时绝不静默丢弃，引导改用后台安全卸载
	if len(m.selectedCleanupPaths()) > 0 {
		m.toast(i18n.T("t_agents_uninst_modal_title"), i18n.T("t_agents_uninst_cleanup_bg_only_hint"), "warning")
		return
	}
	cmd := strings.TrimSpace(item.Command)
	if cmd == "" {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), i18n.Tf("t_agents_uninst_toast_term_started", i18n.Args{"name": ag.Spec.Name})+" · "+cmd, "info")
		return
	}
	m.markPendingUninstall(ag, nil)
	if m.host != nil && m.host.Terminal() != nil {
		if err := m.host.Terminal().Open(host.TerminalLaunchRequest{
			Title:   ag.Spec.Name + " Uninstall",
			WorkDir: ag.Env.HomeDir,
			Command: cmd,
			Env:     ag.Env,
			AgentID: ag.Spec.ID,
		}); err != nil {
			m.toast(i18n.T("t_agents_toast_term_launch_failed"), i18n.FormatError(err), "error")
			return
		}
	}
	m.toast(i18n.T("t_agents_uninst_modal_title"), i18n.Tf("t_agents_uninst_toast_term_started", i18n.Args{"name": ag.Spec.Name}), "info")
}

func (m *Module) markPendingUninstall(ag registry.DiscoveredAgent, plan *registry.AgentUninstallPlan) {
	if m.pendingAgentLifecycle == nil {
		m.pendingAgentLifecycle = map[string]pendingLifecycleEntry{}
	}
	key := ag.Env.ID + "::" + ag.Spec.ID
	var planCopy *registry.AgentUninstallPlan
	if plan != nil {
		cp := *plan
		planCopy = &cp
	}
	m.pendingAgentLifecycle[key] = pendingLifecycleEntry{
		AgentID:        ag.Spec.ID,
		EnvID:          ag.Env.ID,
		Action:         "uninstall",
		Plan:           planCopy,
		PrevInstalled:  ag.Installed,
		PrevHasCLI:     ag.HasCLI,
		PrevHasApp:     ag.HasDesktopApp,
		PrevCLIPath:    ag.CLIPath,
		PrevAppExePath: ag.AppExePath,
		StartedAt:      time.Now(),
	}
	m.pendingLifecycleCount.Store(int32(len(m.pendingAgentLifecycle)))
}

func (m *Module) markPendingInstall(envID, agentID string) {
	if m.pendingAgentLifecycle == nil {
		m.pendingAgentLifecycle = map[string]pendingLifecycleEntry{}
	}
	var prevInst, prevCLI, prevApp bool
	var prevCLIPath, prevAppExe, prevVer string
	for _, ag := range m.agents {
		if ag.Env.ID == envID && strings.EqualFold(ag.Spec.ID, agentID) {
			prevInst = ag.Installed
			prevCLI = ag.HasCLI
			prevApp = ag.HasDesktopApp
			prevCLIPath = ag.CLIPath
			prevAppExe = ag.AppExePath
			if info, ok := m.versionInfoForAgent(ag); ok {
				prevVer = info.InstalledVersion
			}
			break
		}
	}
	key := envID + "::" + agentID
	m.pendingAgentLifecycle[key] = pendingLifecycleEntry{
		AgentID:        agentID,
		EnvID:          envID,
		Action:         "install",
		PrevInstalled:  prevInst,
		PrevHasCLI:     prevCLI,
		PrevHasApp:     prevApp,
		PrevCLIPath:    prevCLIPath,
		PrevAppExePath: prevAppExe,
		PrevVersion:    prevVer,
		StartedAt:      time.Now(),
	}
	m.pendingLifecycleCount.Store(int32(len(m.pendingAgentLifecycle)))
}

func (m *Module) snapshotPendingUninstallPlans() map[string]registry.AgentUninstallPlan {
	if len(m.pendingAgentLifecycle) == 0 {
		return nil
	}
	out := map[string]registry.AgentUninstallPlan{}
	for key, entry := range m.pendingAgentLifecycle {
		if entry.Action == "uninstall" && entry.Plan != nil {
			out[key] = *entry.Plan
		}
	}
	return out
}

// reconcilePendingLifecycleLocked 仅在一次全新 RefreshAgentsForEnvsAsync 完成后调用，
// 结合后台对具体卸载目标的精确核验结果（goneTargets）与最新 CLI/Desktop 运行时状态判断完成，避免旧数据误判与配置保留导致的死轮询。
func (m *Module) reconcilePendingLifecycleLocked(goneTargets map[string]bool) {
	if len(m.pendingAgentLifecycle) == 0 {
		m.pendingLifecycleCount.Store(0)
		return
	}
	now := time.Now()
	curByKey := make(map[string]registry.DiscoveredAgent, len(m.agents))
	for _, ag := range m.agents {
		curByKey[ag.Env.ID+"::"+ag.Spec.ID] = ag
	}

	for key, entry := range m.pendingAgentLifecycle {
		if now.Sub(entry.StartedAt) > pendingLifecycleExpireTime || entry.PollCount >= pendingLifecycleMaxPolls {
			delete(m.pendingAgentLifecycle, key)
			continue
		}
		cur, found := curByKey[key]
		switch entry.Action {
		case "uninstall":
			if entry.Plan != nil {
				if goneTargets[key] {
					delete(m.pendingAgentLifecycle, key)
				}
			} else {
				// 手动卸载命令无精确目标路径：只要 CLI/Desktop/Installed 任一由有变无即完成
				if !found || !cur.Installed || (entry.PrevHasCLI && !cur.HasCLI) || (entry.PrevHasApp && !cur.HasDesktopApp) {
					delete(m.pendingAgentLifecycle, key)
				}
			}
		case "install":
			if !entry.PrevHasCLI && !entry.PrevHasApp {
				// 仅保留配置时 cur.Installed 原本就为 true，绝不能凭 cur.Installed 提前结束；必须检测到真实 CLI/Desktop 程序或新装扩展
				runtimeInstalled := found && (cur.HasCLI || cur.HasDesktopApp)
				newlyDetectedExt := found && !entry.PrevInstalled && cur.Installed && strings.EqualFold(cur.Spec.Category, "Extension")
				if runtimeInstalled || newlyDetectedExt {
					delete(m.pendingAgentLifecycle, key)
				}
			} else if entry.PollCount >= 2 {
				// 重装已有程序：至少完成 2 次真实刷新后再根据版本/路径变化或上限结束
				if found {
					verChanged := false
					if info, ok := m.versionInfoForAgent(cur); ok && entry.PrevVersion != "" && info.InstalledVersion != "" && info.InstalledVersion != entry.PrevVersion {
						verChanged = true
					}
					pathChanged := (entry.PrevCLIPath != "" && cur.CLIPath != "" && !strings.EqualFold(cur.CLIPath, entry.PrevCLIPath)) ||
						(entry.PrevAppExePath != "" && cur.AppExePath != "" && !strings.EqualFold(cur.AppExePath, entry.PrevAppExePath))
					if verChanged || pathChanged {
						delete(m.pendingAgentLifecycle, key)
					}
				}
			}
		}
	}
	m.pendingLifecycleCount.Store(int32(len(m.pendingAgentLifecycle)))
}

func (m *Module) pollPendingLifecycleAsync() {
	if m.isDemo() || m.scanning || m.pendingLifecycleCount.Load() <= 0 {
		return
	}
	now := time.Now()
	for key, entry := range m.pendingAgentLifecycle {
		if now.Sub(entry.StartedAt) > pendingLifecycleExpireTime || entry.PollCount >= pendingLifecycleMaxPolls {
			delete(m.pendingAgentLifecycle, key)
			continue
		}
		entry.PollCount++
		m.pendingAgentLifecycle[key] = entry
	}
	m.pendingLifecycleCount.Store(int32(len(m.pendingAgentLifecycle)))
	if m.pendingLifecycleCount.Load() <= 0 {
		return
	}
	registry.InvalidateDiscoveryCaches()
	m.RefreshAgentsAsync()
}

func (m *Module) buildDemoUninstallInspection(ag registry.DiscoveredAgent) registry.AgentUninstallInspection {
	isWSL := ag.Env.Kind == envscan.KindWSL
	us, _ := registry.UninstallSpecForAgent(ag.Spec.ID)
	ins := registry.AgentUninstallInspection{
		AgentKey:             ag.Key,
		AgentID:              ag.Spec.ID,
		AgentName:            ag.Spec.Name,
		Env:                  ag.Env,
		ManualCommands:       registry.BuildManualUninstallCommands(ag.Spec, isWSL),
		SoftwareManagerQuery: us.SoftwareManagerQuery,
		InspectedAt:          time.Now().UTC(),
	}

	if strings.HasPrefix(ag.Spec.ID, "custom:") {
		ins.Installations = []registry.AgentInstallLocation{
			{
				ID:          "demo-custom:" + ag.Key,
				Kind:        "custom",
				Channel:     "custom",
				SourceLabel: i18n.T("t_agents_uninst_ch_custom"),
				Path:        ag.PrimaryConfigPath,
				IsDefault:   true,
				Plan: &registry.AgentUninstallPlan{
					AgentID:      ag.Spec.ID,
					EnvID:        ag.Env.ID,
					EnvKind:      ag.Env.Kind,
					Kind:         "custom",
					Channel:      "custom",
					Path:         ag.PrimaryConfigPath,
					Command:      "remove custom entry from AgentDeck",
					CanRunSilent: true,
				},
			},
		}
		return ins
	}

	switch ag.Spec.ID {
	case "codex":
		npmPath := `C:\Users\demo\AppData\Roaming\npm\codex.cmd`
		natPath := `C:\Users\demo\.codex\packages\standalone\releases\0.175.0\bin\codex.exe`
		ins.Installations = []registry.AgentInstallLocation{
			{
				ID:          "demo-codex-npm",
				Kind:        "cli",
				Channel:     "npm",
				SourceLabel: "npm (@openai/codex)",
				Path:        npmPath,
				Version:     "0.175.0",
				IsDefault:   true,
				Plan: &registry.AgentUninstallPlan{
					AgentID:          ag.Spec.ID,
					EnvID:            ag.Env.ID,
					EnvKind:          ag.Env.Kind,
					Kind:             "cli",
					Channel:          "npm",
					Path:             npmPath,
					Command:          "npm uninstall -g @openai/codex",
					CanRunSilent:     true,
					CanRunInTerminal: true,
				},
			},
			{
				ID:             "demo-codex-native",
				Kind:           "cli",
				Channel:        "native",
				SourceLabel:    "Native Binary",
				Path:           natPath,
				Version:        "0.174.0",
				ShadowedByPath: npmPath,
				Plan: &registry.AgentUninstallPlan{
					AgentID:            ag.Spec.ID,
					EnvID:              ag.Env.ID,
					EnvKind:            ag.Env.Kind,
					Kind:               "cli",
					Channel:            "native",
					Path:               natPath,
					RealPath:           natPath,
					Command:            "Remove verified native installation files",
					Native:             true,
					NativeRemovalPaths: []string{natPath},
					CanRunSilent:       true,
				},
			},
		}
		ins.HasMultipleInstalls = true
		ins.CleanupTargets = []registry.CleanupTarget{
			{
				ID:                  "demo-codex-dir",
				Label:               "~/.codex",
				Path:                ag.Env.JoinHome(".codex"),
				Kind:                "config_dir",
				SizeBytes:           48 * 1024,
				Exists:              true,
				SharedWithSibling:   true,
				LockedBySiblingName: "Codex Desktop",
			},
		}
	case "claude":
		natPath := ag.Env.JoinHome(".local", "bin", "claude.exe")
		if isWSL {
			natPath = "/home/demo/.local/bin/claude"
		}
		ins.Installations = []registry.AgentInstallLocation{
			{
				ID:          "demo-claude-native",
				Kind:        "cli",
				Channel:     "native",
				SourceLabel: "Native Binary",
				Path:        natPath,
				Version:     "2.1.318",
				IsDefault:   true,
				Plan: &registry.AgentUninstallPlan{
					AgentID:            ag.Spec.ID,
					EnvID:              ag.Env.ID,
					EnvKind:            ag.Env.Kind,
					Kind:               "cli",
					Channel:            "native",
					Path:               natPath,
					RealPath:           natPath,
					Command:            "Remove verified native installation files",
					Native:             true,
					NativeRemovalPaths: []string{natPath},
					CanRunSilent:       true,
					CanRunInTerminal:   isWSL,
				},
			},
		}
		ins.CleanupTargets = []registry.CleanupTarget{
			{
				ID:        "demo-claude-dir",
				Label:     "~/.claude",
				Path:      ag.Env.JoinHome(".claude"),
				Kind:      "config_dir",
				SizeBytes: 124 * 1024,
				Exists:    true,
			},
			{
				ID:        "demo-claude-json",
				Label:     "~/.claude.json",
				Path:      ag.Env.JoinHome(".claude.json"),
				Kind:      "oauth_file",
				SizeBytes: 4096,
				Exists:    true,
			},
		}
	default:
		kind := "cli"
		channel := "npm"
		src := "npm"
		cmd := "npm uninstall -g " + ag.Spec.ID
		if len(us.NPMPackages) > 0 {
			src = "npm (" + us.NPMPackages[0] + ")"
			cmd = "npm uninstall -g " + us.NPMPackages[0]
		} else if strings.EqualFold(ag.Spec.Category, "IDE") || strings.EqualFold(ag.Spec.Category, "Desktop") {
			kind = "desktop"
			channel = "desktop_reg"
			src = ag.Spec.Name
			cmd = `unins000.exe /VERYSILENT`
		} else if strings.EqualFold(ag.Spec.Category, "Extension") && len(us.VSCodeExtensionIDs) > 0 {
			kind = "extension"
			channel = "vscode_ext"
			src = "VS Code"
			cmd = "code --uninstall-extension " + us.VSCodeExtensionIDs[0]
		}
		ins.Installations = []registry.AgentInstallLocation{
			{
				ID:          "demo-" + ag.Spec.ID,
				Kind:        kind,
				Channel:     channel,
				SourceLabel: src,
				Path:        firstNonEmpty(ag.PrimaryConfigPath, ag.Spec.CLICommand),
				IsDefault:   true,
				Plan: &registry.AgentUninstallPlan{
					AgentID:          ag.Spec.ID,
					EnvID:            ag.Env.ID,
					EnvKind:          ag.Env.Kind,
					Kind:             kind,
					Channel:          channel,
					Path:             firstNonEmpty(ag.PrimaryConfigPath, ag.Spec.CLICommand),
					Command:          cmd,
					CanRunSilent:     true,
					CanRunInTerminal: kind == "cli" || kind == "extension",
				},
			},
		}
	}
	return ins
}

type agentUninstallModalKey struct {
	rev             uint64
	inspecting      bool
	running         bool
	selectedLocID   string
	manualExpanded  bool
	cleanupExpanded bool
	cleanupSelCount int
	logLineCount    int
	hasResult       bool
	resultOK        bool
	privacyMask     bool
}

func (m *Module) renderAgentUninstallModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.uninstallRev.Track()
		return m.uninstallModal.Open
	}, func() {
		ui.Overlay(func() {
			c := ui.Current()
			mask := uikit.NewDialogMaskLock("agents_uninstall_modal", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("auninst-back").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop), s.ZIndex(39), uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 39)

			makeKey := func() agentUninstallModalKey {
				m.uninstallRev.Track()
				um := &m.uninstallModal
				return agentUninstallModalKey{
					rev:             m.uninstallRev.Peek(),
					inspecting:      um.Inspecting,
					running:         um.Running,
					selectedLocID:   um.SelectedLocID,
					manualExpanded:  um.ManualExpanded,
					cleanupExpanded: um.CleanupExpanded,
					cleanupSelCount: m.selectedCleanupCount(),
					logLineCount:    len(um.OutputLines),
					hasResult:       um.Result != nil,
					resultOK:        um.Result != nil && um.Result.Success,
					privacyMask:     m.privacyMask(),
				}
			}

			ui.Column().Key("auninst-center-wrap").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve),
				s.Padding(10, 16, 14, 16), s.Align(s.Center), s.Justify(s.Center),
				s.ZIndex(40), uikit.EditorModalMotion,
			).PassThrough(true).Children(func() {
				ag := m.uninstallModal.Agent
				isCustom := strings.HasPrefix(ag.Spec.ID, "custom:")
				modalTitle := i18n.T("t_agents_uninst_modal_title")
				if isCustom {
					modalTitle = i18n.T("t_agents_uninst_custom_title")
				}
				panel := ui.Column().Key("auninst-panel").Selectable().Style(
					s.Width(m.coreModalWidthFunc(640, 48)),
					s.MaxWidth(s.Percent(100)),
					s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 700, 24)),
					s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(ag.Spec.Name + " · " + modalTitle)
				styleAgentDialog(panel, p, 13)
				mask.BindPanel(panel)

				panel.Children(func() {
					// 固定头部
					ui.DynamicOn(makeKey, func(_ agentUninstallModalKey) {
						um := &m.uninstallModal
						curAg := um.Agent
						curCustom := strings.HasPrefix(curAg.Spec.ID, "custom:")
						curTitle := i18n.T("t_agents_uninst_modal_title")
						if curCustom {
							curTitle = i18n.T("t_agents_uninst_custom_title")
						}
						ui.Row().Style(s.Padding(12, 16), s.Gap(9), s.Align(s.Center)).Children(func() {
							uikit.RenderAgentIcon(p, curAg.Spec.ID, 26)
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
								ui.Text(curAg.Spec.Name+" · "+curTitle).Style(
									s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))),
									s.TextColor(p.Text), s.SingleLine(true),
								)
								ui.Text(m.maskEnvLabel(curAg.Env.Label)).Style(
									s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true),
								)
							})
							if !um.Running {
								uikit.RenderIconButton(p, "auninst-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
									m.closeUninstallModal()
								})
							}
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					// 可滚动正文（ScrollView 挂在 DynamicOn 外部，保证滚距稳定）
					bodySV := ui.ScrollView().Key("auninst-body-scroll").Style(s.Grow(1), s.MinHeight(0))
					uikit.AttachResponsiveWheelScroll(bodySV, nil)
					bodySV.Children(func() {
						ui.DynamicOn(makeKey, func(_ agentUninstallModalKey) {
							m.renderAgentUninstallModalBody(p)
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					// 固定底栏
					ui.DynamicOn(makeKey, func(_ agentUninstallModalKey) {
						m.renderAgentUninstallModalFooter(p)
					})
				})
			})
		})
	})
}

func (m *Module) renderAgentUninstallModalBody(p uikit.Palette) {
	um := &m.uninstallModal
	ag := um.Agent
	ins := um.Inspection
	isCustom := strings.HasPrefix(ag.Spec.ID, "custom:")

	ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(11)).Children(func() {
		if um.Inspecting {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(10, 12), s.Radius(9), s.Gap(8), s.Align(s.Center),
				s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
			).Children(func() {
				ui.Icon(uikit.IconRefresh).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))
				ui.Text(i18n.T("t_agents_uninst_inspecting")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
			})
			return
		}

		if strings.TrimSpace(ins.Error) != "" {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(9, 11), s.Radius(8), s.Gap(8), s.Align(s.Center),
				s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.5)),
			).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
				ui.Text(ins.Error).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Text), s.Grow(1))
			})
		}

		// 运行中进程提醒
		if len(ins.RunningClients) > 0 {
			names := make([]string, 0, len(ins.RunningClients))
			for _, cl := range ins.RunningClients {
				names = append(names, firstNonEmpty(cl.DisplayName, cl.ProcessName))
			}
			ui.Column().Style(
				s.Width(s.Fill), s.Padding(9, 11), s.Radius(8), s.Gap(3),
				s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.55)),
			).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Warning), s.NoShrink(true))
					ui.Text(i18n.Tf("t_agents_uninst_running_warn", i18n.Args{"count": len(ins.RunningClients)})).Style(
						s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Warning), s.Grow(1),
					)
				})
				ui.Text(strings.Join(names, " · ")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
			})
		}

		// 多安装副本冲突警示
		if ins.HasMultipleInstalls {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(9, 11), s.Radius(8), s.Gap(8), s.Align(s.Center),
				s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.55)),
			).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
				ui.Text(i18n.Tf("t_agents_uninst_multi_warn", i18n.Args{"count": len(ins.Installations)})).Style(
					s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1),
				)
			})
		}

		// 安装副本单选列表
		if len(ins.Installations) == 0 {
			ui.Column().Style(
				s.Width(s.Fill), s.Padding(10, 12), s.Radius(9), s.Gap(4),
				s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
			).Children(func() {
				ui.Text(i18n.T("t_agents_uninst_no_installs")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
			})
		} else {
			uikit.RenderFieldLabel(p, i18n.T("t_agents_uninst_targets_label"), "")
			if len(ins.Installations) > 60 {
				ui.List(ins.Installations, func(loc registry.AgentInstallLocation) string { return loc.ID }, func(loc registry.AgentInstallLocation, _ ui.ListRow) {
					m.renderUninstallLocationCard(p, loc)
				}).Key("auninst-locations").Style(s.Width(s.Fill), s.Height(320), s.Gap(7))
			} else {
				ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
					for _, loc := range ins.Installations {
						m.renderUninstallLocationCard(p, loc)
					}
				})
			}
		}

		// 已选卸载计划预览
		if sel := m.selectedUninstallLocation(); sel != nil && sel.Plan != nil {
			m.renderUninstallPlanPreview(p, *sel.Plan, isCustom)
		} else if ins.HasAnyAutoPlan() && !um.Running {
			ui.Text(i18n.T("t_agents_uninst_select_prompt")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
		}

		// 官方手动卸载命令（可折叠，无自动方案时自动展开）
		if len(ins.ManualCommands) > 0 && !isCustom {
			m.renderManualUninstallSection(p, ag, ins.ManualCommands)
		}

		// 可选专属配置与缓存清理（默认折叠、全部未勾选、兄弟共享硬锁）
		if len(ins.CleanupTargets) > 0 && !isCustom {
			m.renderOptionalCleanupSection(p, ins.CleanupTargets)
		}

		// 实时执行输出与结果卡片
		if um.Running || len(um.OutputLines) > 0 || um.Result != nil {
			m.renderUninstallExecutionSection(p, ag)
		}
	})
}

func (m *Module) renderUninstallLocationCard(p uikit.Palette, loc registry.AgentInstallLocation) {
	um := &m.uninstallModal
	selectable := loc.Plan != nil && !um.Running
	selected := um.SelectedLocID == loc.ID

	bg := p.SurfaceSub
	border := p.Border
	if selected {
		bg = p.DangerSoft.Alpha(0.55)
		border = p.Danger.Alpha(0.7)
	}
	attrs := []s.Attr{
		s.Width(s.Fill), s.Padding(9, 11), s.Radius(9), s.Gap(4),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
	}
	if selectable {
		attrs = append(attrs, s.Cursor(s.CursorPointer))
		if !selected {
			attrs = append(attrs, s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)))
		}
	}

	ariaLbl := loc.SourceLabel + " " + loc.Path
	btn := ui.ButtonBase().Key("auninst-loc-" + loc.ID).Style(attrs...).Label(ariaLbl)
	if !selectable {
		btn.Disabled(true)
	}
	btn.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				// 单选圆点指示器
				dotBorder := p.BorderStrong
				dotFill := s.Transparent
				if selected {
					dotBorder = p.Danger
					dotFill = p.Danger
				}
				ui.Box().Style(
					uikit.SizeAttr(13, 13), s.Radius(99), s.BorderWidth(1.5), s.BorderColor(dotBorder),
					s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				).Children(func() {
					if selected {
						ui.Box().Style(uikit.SizeAttr(6.5, 6.5), s.Radius(99), s.Background(dotFill))
					}
				})

				uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, uninstallChannelLabel(loc.Channel))
				ui.Text(loc.SourceLabel).Style(
					s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true),
				)
				if loc.Version != "" {
					uikit.RenderTinyTag(p, p.Card, p.TextSecondary, "v"+loc.Version)
				}
				if loc.IsDefault {
					uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_agents_uninst_badge_default"))
				} else if loc.ShadowedByPath != "" {
					uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_agents_uninst_badge_shadowed"))
				}
			})

			if strings.TrimSpace(loc.Path) != "" {
				ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
					ui.Text(i18n.T("t_agents_uninst_path_label")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
					ui.Text(m.maskPath(loc.Path)).Style(
						s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())),
						s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true),
					).Direction(ui.LeftToRight)
				})
			}

			if strings.TrimSpace(loc.RealPath) != "" && !strings.EqualFold(loc.RealPath, loc.Path) {
				ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
					ui.Text(i18n.T("t_agents_uninst_realpath_label")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
					ui.Text(m.maskPath(loc.RealPath)).Style(
						s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())),
						s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true),
					).Direction(ui.LeftToRight)
				})
			}

			if loc.ReinstalledByUpdater {
				ui.Text(i18n.T("t_agents_uninst_grok_updater_warn")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Warning))
			}

			if loc.Plan == nil && strings.TrimSpace(loc.UnavailableReason) != "" {
				ui.Text(loc.UnavailableReason).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
			}
		})
	})
	if selectable {
		btn.OnClick(uikit.Action(func() {
			m.uninstallModal.SelectedLocID = loc.ID
			m.uninstallRev.Bump()
		}))
	}
}

func (m *Module) renderUninstallPlanPreview(p uikit.Palette, plan registry.AgentUninstallPlan, isCustom bool) {
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(10, 12), s.Radius(9), s.Gap(7),
		s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Success), s.NoShrink(true))
			safeKey := "t_agents_uninst_keep_data_safe"
			if isCustom {
				safeKey = "t_agents_uninst_custom_safe"
			}
			ui.Text(i18n.T(safeKey)).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Success), s.Grow(1))
		})

		if !isCustom && strings.TrimSpace(plan.Command) != "" {
			uikit.RenderFieldLabel(p, i18n.T("t_agents_uninst_cmd_label"), "")
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(7, 9), s.Radius(7), s.Gap(8), s.Align(s.Center),
				s.Background(p.CodeBg), s.BorderWidth(1), s.BorderColor(p.Border),
			).Children(func() {
				ui.Text(m.maskPath(plan.Command)).Style(
					s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())),
					s.TextColor(p.Text), s.Grow(1),
				).Direction(ui.LeftToRight)
				uikit.RenderCopyPillButton(p, "auninst-copy-plan", i18n.T("t_common_copy"), i18n.T("t_agents_uninst_cmd_label"), plan.Command, m.copyTextToClipboard)
			})
		}

		if plan.Native && len(plan.NativeRemovalPaths) > 0 {
			uikit.RenderFieldLabel(p, i18n.T("t_agents_uninst_native_files_label"), "")
			ui.Column().Style(s.Width(s.Fill), s.Gap(2), s.Padding(6, 8), s.Radius(6), s.Background(p.CodeBg)).Children(func() {
				for _, rp := range plan.NativeRemovalPaths {
					ui.Text(m.maskPath(rp)).Style(
						s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())),
						s.TextColor(p.TextSecondary), s.SingleLine(true),
					).Direction(ui.LeftToRight)
				}
			})
		}

		if plan.RequiresElevation {
			ui.Text(i18n.T("t_agents_uninst_uac_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Warning))
		}

		for _, note := range plan.Notes {
			if strings.TrimSpace(note) != "" {
				ui.Text(note).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
			}
		}
	})
}

func (m *Module) renderManualUninstallSection(p uikit.Palette, ag registry.DiscoveredAgent, items []registry.ManualUninstallItem) {
	expanded := m.uninstallModal.ManualExpanded
	ui.Column().Style(
		s.Width(s.Fill), s.Radius(9), s.BorderWidth(1), s.BorderColor(p.Border), s.Background(p.Card), s.Overflow(s.Clip),
	).Children(func() {
		hdr := ui.ButtonBase().Key("auninst-manual-toggle").Style(
			s.Width(s.Fill), s.Padding(8, 11), s.Align(s.Center), s.Gap(6),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(p.SurfaceSub)),
		).Label(i18n.T("t_agents_uninst_manual_toggle"))
		hdr.Children(func() {
			ico := uikit.IconChevronRight
			if expanded {
				ico = uikit.IconChevronDown
			}
			ui.Icon(ico).Style(uikit.SizeAttr(12, 12), s.TextColor(p.TextMuted), s.NoShrink(true))
			ui.Text(i18n.T("t_agents_uninst_manual_toggle")).Style(
				s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Grow(1),
			)
			uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("%d", len(items)))
		})
		hdr.OnClick(uikit.Action(func() {
			m.uninstallModal.ManualExpanded = !m.uninstallModal.ManualExpanded
			m.uninstallRev.Bump()
		}))

		if expanded {
			ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
			ui.Column().Style(s.Width(s.Fill), s.Padding(9, 11), s.Gap(6)).Children(func() {
				for idx, item := range items {
					it := item
					ui.Row().Key(fmt.Sprintf("auninst-man-%d", idx)).Style(
						s.Width(s.Fill), s.Padding(6, 8), s.Radius(7), s.Gap(6), s.Align(s.Center),
						s.Background(p.SurfaceSub),
					).Children(func() {
						lbl := it.Label
						if it.Variant != "" {
							lbl += " (" + it.Variant + ")"
						}
						uikit.RenderTinyTag(p, p.Card, p.TextSecondary, lbl)
						ui.Text(it.Command).Style(
							s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())),
							s.TextColor(p.Text), s.Grow(1), s.SingleLine(true),
						).Direction(ui.LeftToRight)
						uikit.RenderCopyIconButton(p, fmt.Sprintf("auninst-mancp-%d", idx), i18n.T("t_common_copy"), it.Command, m.copyTextToClipboard)
						if ag.Env.Kind != envscan.KindSSH && !m.uninstallModal.Running {
							manTermBtn := uikit.RenderPillButton(p, fmt.Sprintf("auninst-manrun-%d", idx), uikit.IconTerminal, i18n.T("t_agents_uninst_run_in_term"), false, func() {
								m.executeManualUninstallInTerminal(ag, it)
							})
							if m.selectedCleanupCount() > 0 {
								manTermBtn.Disabled(true)
							}
						}
					})
				}
			})
		}
	})
}

func (m *Module) renderOptionalCleanupSection(p uikit.Palette, targets []registry.CleanupTarget) {
	um := &m.uninstallModal
	expanded := um.CleanupExpanded
	selCnt := m.selectedCleanupCount()

	ui.Column().Style(
		s.Width(s.Fill), s.Radius(9), s.BorderWidth(1), s.BorderColor(p.Border), s.Background(p.Card), s.Overflow(s.Clip),
	).Children(func() {
		hdr := ui.ButtonBase().Key("auninst-cleanup-toggle").Style(
			s.Width(s.Fill), s.Padding(8, 11), s.Align(s.Center), s.Gap(6),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(p.SurfaceSub)),
		).Label(i18n.T("t_agents_uninst_cleanup_toggle"))
		hdr.Children(func() {
			ico := uikit.IconChevronRight
			if expanded {
				ico = uikit.IconChevronDown
			}
			ui.Icon(ico).Style(uikit.SizeAttr(12, 12), s.TextColor(p.TextMuted), s.NoShrink(true))
			ui.Text(i18n.T("t_agents_uninst_cleanup_toggle")).Style(
				s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Grow(1),
			)
			if selCnt > 0 {
				uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.Tf("t_agents_uninst_cleanup_selected_badge", i18n.Args{"count": selCnt}))
			} else {
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("%d", len(targets)))
			}
		})
		hdr.OnClick(uikit.Action(func() {
			m.uninstallModal.CleanupExpanded = !m.uninstallModal.CleanupExpanded
			m.uninstallRev.Bump()
		}))

		if expanded {
			ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
			ui.Column().Style(s.Width(s.Fill), s.Padding(9, 11), s.Gap(7)).Children(func() {
				ui.Text(i18n.T("t_agents_uninst_cleanup_safety_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
				if selCnt > 0 {
					ui.Text(i18n.T("t_agents_uninst_cleanup_bg_only_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Warning))
				}

				for idx, t := range targets {
					tc := t
					locked, lockedBy := m.effectiveCleanupLock(tc)
					checked := !locked && um.SelectedCleanups[tc.Path]
					disabled := locked || um.Running

					ui.Row().Key(fmt.Sprintf("auninst-clnrow-%d", idx)).Style(
						s.Width(s.Fill), s.Padding(7, 9), s.Radius(7), s.Gap(8), s.Align(s.Center),
						s.Background(p.SurfaceSub),
					).Children(func() {
						uikit.RenderCheckbox(p, fmt.Sprintf("auninst-cln-%d", idx), checked, disabled, tc.Label, func() {
							if locked || m.uninstallModal.Running {
								return
							}
							if m.uninstallModal.SelectedCleanups == nil {
								m.uninstallModal.SelectedCleanups = map[string]bool{}
							}
							m.uninstallModal.SelectedCleanups[tc.Path] = !m.uninstallModal.SelectedCleanups[tc.Path]
							m.uninstallRev.Bump()
						})

						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
								ui.Text(tc.Label).Style(
									s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))),
									s.TextColor(p.Text), s.SingleLine(true),
								)
								uikit.RenderTinyTag(p, p.Card, p.TextMuted, cleanupKindLabel(tc.Kind))
								if tc.SizeBytes > 0 {
									uikit.RenderTinyTag(p, p.Card, p.TextMuted, formatBytesCompact(tc.SizeBytes))
								}
								if locked {
									sibName := firstNonEmpty(lockedBy, "sibling")
									uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.Tf("t_agents_uninst_cleanup_locked", i18n.Args{"sibling": sibName}))
								}
							})
							ui.Text(m.maskPath(tc.Path)).Style(
								s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())),
								s.TextColor(p.TextMuted), s.SingleLine(true),
							).Direction(ui.LeftToRight)
						})
					})
				}
			})
		}
	})
}

func (m *Module) renderUninstallExecutionSection(p uikit.Palette, ag registry.DiscoveredAgent) {
	um := &m.uninstallModal
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		if um.Result != nil {
			res := um.Result
			if res.Success {
				ui.Column().Style(
					s.Width(s.Fill), s.Padding(9, 11), s.Radius(8), s.Gap(3),
					s.Background(p.SuccessSoft), s.BorderWidth(1), s.BorderColor(p.Success.Alpha(0.5)),
				).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Success), s.NoShrink(true))
						ui.Text(i18n.Tf("t_agents_uninst_result_ok", i18n.Args{"name": ag.Spec.Name})).Style(
							s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Success),
						)
					})
					if len(res.CleanedPaths) > 0 || len(res.BackupPaths) > 0 {
						ui.Text(i18n.Tf("t_agents_uninst_result_cleaned", i18n.Args{
							"backups": len(res.BackupPaths),
							"cleaned": len(res.CleanedPaths),
						})).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
					}
				})
			} else {
				ui.Row().Style(
					s.Width(s.Fill), s.Padding(9, 11), s.Radius(8), s.Gap(6), s.Align(s.Center),
					s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.55)),
				).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(i18n.Tf("t_agents_uninst_result_fail", i18n.Args{"err": res.Error})).Style(
						s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1),
					)
				})
			}
		}

		if len(um.OutputLines) > 0 {
			uikit.RenderFieldLabel(p, i18n.T("t_agents_uninst_log_title"), "")
			logSV := ui.ScrollView().Key("auninst-log-scroll").Style(
				s.Width(s.Fill), s.MaxHeight(160), s.Radius(8),
				s.Background(p.CodeBg), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip),
			)
			uikit.AttachResponsiveWheelScroll(logSV, nil)
			logSV.Children(func() {
				ui.Column().Selectable().Style(s.Width(s.Fill), s.Padding(8, 10)).Children(func() {
					ui.Text(strings.Join(um.OutputLines, "\n")).Style(
						s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())),
						s.TextColor(p.TextSecondary),
					).Direction(ui.LeftToRight)
				})
			})
		}
	})
}

func (m *Module) renderAgentUninstallModalFooter(p uikit.Palette) {
	um := &m.uninstallModal
	ag := um.Agent
	ins := um.Inspection
	isCustom := strings.HasPrefix(ag.Spec.ID, "custom:")
	sel := m.selectedUninstallLocation()

	ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Background(p.Card), s.Align(s.Center), s.Wrap(true)).Children(func() {
		if !um.Running && !um.Inspecting && !isCustom {
			uikit.RenderPillButton(p, "auninst-refresh", uikit.IconRefresh, i18n.T("t_agents_uninst_btn_refresh"), false, func() {
				m.refreshUninstallInspection()
			})
		}

		if !um.Running && ins.SoftwareManagerQuery != "" && ag.Env.Kind == envscan.KindWindows {
			query := ins.SoftwareManagerQuery
			uikit.RenderPillButton(p, "auninst-swmgr", uikit.IconPackage, i18n.T("t_agents_uninst_btn_software_mgr"), false, func() {
				m.closeUninstallModal()
				if m.host != nil {
					m.host.Navigate(host.ModuleSoftware, query)
				}
			})
		}

		if !um.Running && ag.PrimaryConfigPath != "" && ag.Env.Kind != envscan.KindSSH {
			uikit.RenderPillButton(p, "auninst-dir", uikit.IconFolder, i18n.T("t_agents_action_dir_short"), false, func() {
				_ = registry.OpenInExplorer(ag.PrimaryConfigPath)
			})
		}

		ui.Spacer()

		if !um.Running {
			uikit.RenderPillButton(p, "auninst-cancel", nil, i18n.T("t_agents_action_close"), false, func() {
				m.closeUninstallModal()
			})
		}

		if sel != nil && sel.Plan != nil && !um.Running {
			planCopy := *sel.Plan
			if planCopy.CanRunInTerminal && !isCustom {
				termBtn := uikit.RenderPillButton(p, "auninst-run-term", uikit.IconTerminal, i18n.T("t_agents_uninst_btn_term"), false, func() {
					m.executeUninstallInTerminal(ag, planCopy, false)
				})
				if m.selectedCleanupCount() > 0 {
					termBtn.Disabled(true)
				}
			}
			if planCopy.CanRunSilent {
				confirmLbl := i18n.T("t_agents_uninst_btn_confirm")
				if isCustom {
					confirmLbl = i18n.T("t_agents_uninst_btn_remove_custom")
				}
				uikit.RenderDangerAction(p, "auninst-confirm", uikit.IconTrash, confirmLbl, func() {
					m.executeSelectedUninstallBackground()
				})
			}
		} else if um.Running {
			uikit.RenderDangerAction(p, "auninst-running", uikit.IconRefresh, i18n.T("t_agents_uninst_btn_running"))
		}
	})
}

func uninstallChannelLabel(channel string) string {
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case "npm":
		return i18n.T("t_agents_ver_channel_npm")
	case "pnpm":
		return i18n.T("t_agents_ver_channel_pnpm")
	case "bun":
		return i18n.T("t_agents_ver_channel_bun")
	case "winget":
		return i18n.T("t_agents_ver_channel_winget")
	case "scoop":
		return i18n.T("t_agents_ver_channel_scoop")
	case "uv":
		return i18n.T("t_agents_ver_channel_uv")
	case "pipx":
		return i18n.T("t_agents_ver_channel_pipx")
	case "brew_formula", "brew_cask":
		return i18n.T("t_agents_uninst_ch_brew")
	case "native":
		return i18n.T("t_agents_ver_channel_native")
	case "hermes", "self":
		return i18n.T("t_agents_uninst_ch_self")
	case "desktop_reg", "desktop_msix":
		return i18n.T("t_agents_uninst_ch_desktop")
	case "vscode_ext":
		return i18n.T("t_agents_uninst_ch_ext")
	case "custom":
		return i18n.T("t_agents_uninst_ch_custom")
	default:
		return i18n.T("t_agents_uninst_ch_unknown")
	}
}

func cleanupKindLabel(kind string) string {
	switch kind {
	case "config_dir":
		return i18n.T("t_agents_uninst_cleanup_kind_dir")
	case "oauth_file":
		return i18n.T("t_agents_uninst_cleanup_kind_oauth")
	default:
		return i18n.T("t_agents_uninst_cleanup_kind_file")
	}
}

func formatBytesCompact(n int64) string {
	switch {
	case n >= 1024*1024*1024:
		return fmt.Sprintf("%.1f GB", float64(n)/(1024*1024*1024))
	case n >= 1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%d B", n)
	}
}
