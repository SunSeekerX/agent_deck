package ui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/secguard"
	syncmgr "agent_deck/internal/modules/mcp_sync"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (ctrl *Controller) mcpFingerprintsPath() string {
	cfgPath := ""
	if ctrl.host != nil {
		cfgPath = ctrl.host.ConfigPath()
	}
	return syncmgr.MCPFingerprintsPath(cfgPath, ctrl.dataDir())
}

// preserveUnresolvedAuditRisks ensures a failed or incomplete re-audit without a fresh tools/list
// fingerprint cannot silently clear an unresolved Rug Pull or high-severity poisoning alarm.
func preserveUnresolvedAuditRisks(prev syncmgr.MCPAuditResult, next *syncmgr.MCPAuditResult) {
	if next == nil || strings.TrimSpace(next.ToolFingerprint) != "" {
		return
	}
	if !syncmgr.HasHighMCPAuditSecurityRisks(prev) {
		return
	}
	if prev.RugPullDetected && !next.RugPullDetected {
		next.RugPullDetected = true
		next.RugPullDiff = append([]string(nil), prev.RugPullDiff...)
	}
	existing := make(map[string]bool, len(next.SecurityFindings))
	for _, f := range next.SecurityFindings {
		existing[f.Code+"|"+f.Detail] = true
	}
	for _, f := range prev.SecurityFindings {
		if f.Severity == secguard.SeverityHigh && !existing[f.Code+"|"+f.Detail] {
			next.SecurityFindings = append(next.SecurityFindings, f)
		}
	}
}

func (ctrl *Controller) acceptMCPFingerprint(srvKey string) {
	st := ctrl.ensureMCPSecUI()
	res, ok := st.AuditResults[srvKey]
	if !ok || strings.TrimSpace(res.ToolFingerprint) == "" {
		return
	}
	if !ctrl.isDemo() {
		if err := syncmgr.AcceptMCPFingerprint(ctrl.mcpFingerprintsPath(), res); err != nil {
			ctrl.toast(i18n.T("t_mcp_sec_fp_accept_fail"), err.Error(), "error")
			return
		}
	}
	res.RugPullDetected = false
	res.RugPullDiff = nil
	filtered := make([]secguard.Finding, 0, len(res.SecurityFindings))
	for _, f := range res.SecurityFindings {
		if f.Code != "mcp_rug_pull" {
			filtered = append(filtered, f)
		}
	}
	res.SecurityFindings = filtered
	st.AuditResults[srvKey] = res
	ctrl.mcpRev.Bump()
	ctrl.toast(i18n.T("t_mcp_sec_fp_accepted_title"), res.ServerName, "success")
}

// guardedToggleMCPEnabled gates turning ON an MCP server's master switch behind a confirmation modal
// whenever high-severity audit findings (Rug Pull / Tool Poisoning) are unresolved.
func (ctrl *Controller) guardedToggleMCPEnabled(srvIdx int, nextEnabled bool) {
	if srvIdx < 0 || srvIdx >= len(ctrl.mcpServers) {
		return
	}
	apply := func() {
		if srvIdx < 0 || srvIdx >= len(ctrl.mcpServers) {
			return
		}
		cur := &ctrl.mcpServers[srvIdx]
		cur.Disabled = !nextEnabled
		ctrl.saveMCPServersToConfig()
		ctrl.syncMCPServerAcrossEnabledAsync(*cur, nextEnabled, false)
		ctrl.mcpRev.Bump()
	}
	if !nextEnabled {
		apply()
		return
	}
	srv := ctrl.mcpServers[srvIdx]
	st := ctrl.ensureMCPSecUI()
	key := firstNonEmpty(srv.ID, srv.Name)
	auditRes, hasAudit := st.AuditResults[key]
	if !hasAudit || !syncmgr.HasHighMCPAuditSecurityRisks(auditRes) {
		apply()
		return
	}
	summary := formatMCPAuditRiskSummary(auditRes)
	ctrl.confirm(host.ConfirmSpec{
		Title: i18n.T("t_mcp_sec_sync_confirm_title"),
		Message: i18n.Tf("t_mcp_sec_sync_confirm_msg", i18n.Args{
			"name":    srv.Name,
			"summary": summary,
		}),
		ConfirmLabel: i18n.T("t_mcp_sec_sync_confirm_btn"),
		Danger:       true,
		OnConfirm:    apply,
	})
}

// guardedSyncSingleMCP checks audited MCP security findings before enabling sync to an Agent.
func (ctrl *Controller) guardedSyncSingleMCP(srvIdx int, agentID string, nextEnabled bool) {
	if srvIdx < 0 || srvIdx >= len(ctrl.mcpServers) {
		return
	}
	apply := func() {
		if srvIdx < 0 || srvIdx >= len(ctrl.mcpServers) {
			return
		}
		cur := &ctrl.mcpServers[srvIdx]
		if cur.EnabledAgents == nil {
			cur.EnabledAgents = map[string]bool{}
		}
		cur.EnabledAgents[agentID] = nextEnabled
		ctrl.saveMCPServersToConfig()
		ctrl.syncSingleMCPAsync(*cur, agentID, nextEnabled && !cur.Disabled)
		ctrl.mcpRev.Bump()
	}
	srv := ctrl.mcpServers[srvIdx]
	if !nextEnabled || srv.Disabled {
		apply()
		return
	}
	st := ctrl.ensureMCPSecUI()
	key := firstNonEmpty(srv.ID, srv.Name)
	auditRes, hasAudit := st.AuditResults[key]
	if !hasAudit || !syncmgr.HasHighMCPAuditSecurityRisks(auditRes) {
		apply()
		return
	}
	summary := formatMCPAuditRiskSummary(auditRes)
	ctrl.confirm(host.ConfirmSpec{
		Title: i18n.T("t_mcp_sec_sync_confirm_title"),
		Message: i18n.Tf("t_mcp_sec_sync_confirm_msg", i18n.Args{
			"name":    srv.Name,
			"summary": summary,
		}),
		ConfirmLabel: i18n.T("t_mcp_sec_sync_confirm_btn"),
		Danger:       true,
		OnConfirm:    apply,
	})
}

// guardedSyncAllMCP checks whether any enabled MCP server has unresolved high-severity audit risks.
func (ctrl *Controller) guardedSyncAllMCP() {
	st := ctrl.ensureMCPSecUI()
	var riskyNames []string
	for _, srv := range ctrl.mcpServers {
		if srv.Disabled {
			continue
		}
		key := firstNonEmpty(srv.ID, srv.Name)
		if res, ok := st.AuditResults[key]; ok && syncmgr.HasHighMCPAuditSecurityRisks(res) {
			riskyNames = append(riskyNames, srv.Name)
		}
	}
	if len(riskyNames) == 0 {
		ctrl.syncAllMCPAsync()
		return
	}
	ctrl.confirm(host.ConfirmSpec{
		Title: i18n.T("t_mcp_sec_sync_confirm_title"),
		Message: i18n.Tf("t_mcp_sec_sync_all_confirm_msg", i18n.Args{
			"count": len(riskyNames),
			"names": strings.Join(riskyNames, ", "),
		}),
		ConfirmLabel: i18n.T("t_mcp_sec_sync_confirm_btn"),
		Danger:       true,
		OnConfirm: func() {
			ctrl.syncAllMCPAsync()
		},
	})
}

func formatMCPAuditRiskSummary(res syncmgr.MCPAuditResult) string {
	var parts []string
	if res.RugPullDetected {
		parts = append(parts, i18n.T("t_mcp_sec_badge_rug_pull"))
		if len(res.RugPullDiff) > 0 {
			parts = append(parts, strings.Join(res.RugPullDiff[:min(len(res.RugPullDiff), 3)], "; "))
		}
	}
	for _, f := range res.SecurityFindings {
		if f.Code == "mcp_rug_pull" {
			continue
		}
		parts = append(parts, f.Detail)
		if len(parts) >= 4 {
			break
		}
	}
	return strings.Join(parts, " · ")
}

// cachedRuleSecurityReport memoizes rule static scanning by (ruleID, buffer pointer, monotonic buffer Version)
// so View() performs O(1) zero-allocation hits across frames instead of rescanning the full buffer on every frame.
func (ctrl *Controller) cachedRuleSecurityReport(rf syncmgr.RuleFile) syncmgr.ContentSecurityReport {
	st := ctrl.ensureMCPSecUI()
	if ctrl.ruleBuf != nil {
		ver := ctrl.ruleBuf.Version()
		if st.RuleSecRuleID == rf.ID && st.RuleSecBufPtr == ctrl.ruleBuf && st.RuleSecVersion == ver {
			return st.RuleSecReport
		}
		rep := syncmgr.ScanRuleContent(rf.Title, ctrl.ruleBuf.String())
		st.RuleSecRuleID = rf.ID
		st.RuleSecBufPtr = ctrl.ruleBuf
		st.RuleSecVersion = ver
		st.RuleSecContent = ""
		st.RuleSecReport = rep
		return rep
	}
	if st.RuleSecRuleID == rf.ID && st.RuleSecBufPtr == nil && st.RuleSecContent == rf.Content {
		return st.RuleSecReport
	}
	rep := syncmgr.ScanRuleContent(rf.Title, rf.Content)
	st.RuleSecRuleID = rf.ID
	st.RuleSecBufPtr = nil
	st.RuleSecVersion = 0
	st.RuleSecContent = rf.Content
	st.RuleSecReport = rep
	return rep
}

// cachedSkillSecurityReport keys cached skill scan results on the full content SHA256 digest of
// SKILL.md and all auditable auxiliary files, preventing stale cache reuse after same-length or script edits.
func (ctrl *Controller) cachedSkillSecurityReport(sk syncmgr.SkillEntry) syncmgr.ContentSecurityReport {
	st := ctrl.ensureMCPSecUI()
	if st.SkillSecCache == nil {
		st.SkillSecCache = map[string]syncmgr.ContentSecurityReport{}
	}
	fp := syncmgr.ComputeSkillSecurityFingerprint(sk)
	cacheKey := sk.ID + "|" + fp
	if rep, ok := st.SkillSecCache[cacheKey]; ok {
		return rep
	}
	rep := syncmgr.ScanSkillEntry(sk)
	// Evict stale entries for this skill ID so the map stays compact.
	prefix := sk.ID + "|"
	for k := range st.SkillSecCache {
		if strings.HasPrefix(k, prefix) {
			delete(st.SkillSecCache, k)
		}
	}
	st.SkillSecCache[cacheKey] = rep
	return rep
}

// skillSecurityReportForRender avoids synchronous disk I/O inside View() frames while strictly binding
// cached reports to their owning skill ID via a monotonic generation counter. Switching from Skill A to
// Skill B while A's async scan is in flight NEVER returns A's report for B and cancels A's stale writeback.
func (ctrl *Controller) skillSecurityReportForRender(sk syncmgr.SkillEntry) syncmgr.ContentSecurityReport {
	st := ctrl.ensureMCPSecUI()
	const renderRefreshTTL = 2 * time.Second
	sameSkill := st.SkillRenderID == sk.ID && st.SkillRenderContent == sk.Content
	hasOwnedReport := st.SkillRenderReportSkillID == sk.ID
	if sameSkill && hasOwnedReport && !st.SkillRenderCheckedAt.IsZero() && time.Since(st.SkillRenderCheckedAt) < renderRefreshTTL {
		return st.SkillRenderReport
	}
	if ctrl.isDemo() || (strings.TrimSpace(sk.SkillMDPath) == "" && strings.TrimSpace(sk.DirPath) == "") {
		rep := ctrl.cachedSkillSecurityReport(sk)
		st.SkillRenderGen++
		st.SkillRenderID = sk.ID
		st.SkillRenderContent = sk.Content
		st.SkillRenderCheckedAt = time.Now()
		st.SkillRenderReportSkillID = sk.ID
		st.SkillRenderReport = rep
		st.SkillRenderScanning = false
		return rep
	}

	// On skill switch (or content change), immediately drop any report belonging to a previous skill
	// and start a fresh generation scan even if the previous skill's goroutine is still in flight.
	if !sameSkill || !st.SkillRenderScanning {
		st.SkillRenderGen++
		gen := st.SkillRenderGen
		st.SkillRenderID = sk.ID
		st.SkillRenderContent = sk.Content
		st.SkillRenderScanning = true
		if !hasOwnedReport {
			st.SkillRenderReportSkillID = ""
			st.SkillRenderReport = syncmgr.ContentSecurityReport{}
		}
		skCopy := sk
		go func() {
			fp := syncmgr.ComputeSkillSecurityFingerprint(skCopy)
			rep := syncmgr.ScanSkillEntry(skCopy)
			ctrl.updateUI(func() {
				cur := ctrl.ensureMCPSecUI()
				if cur.SkillSecCache == nil {
					cur.SkillSecCache = map[string]syncmgr.ContentSecurityReport{}
				}
				prefix := skCopy.ID + "|"
				for k := range cur.SkillSecCache {
					if strings.HasPrefix(k, prefix) {
						delete(cur.SkillSecCache, k)
					}
				}
				cur.SkillSecCache[prefix+fp] = rep
				if cur.SkillRenderGen != gen || cur.SkillRenderID != skCopy.ID {
					return
				}
				cur.SkillRenderScanning = false
				cur.SkillRenderContent = skCopy.Content
				cur.SkillRenderCheckedAt = time.Now()
				cur.SkillRenderReportSkillID = skCopy.ID
				cur.SkillRenderReport = rep
			})
		}()
	}
	if st.SkillRenderReportSkillID == sk.ID {
		return st.SkillRenderReport
	}
	return syncmgr.ContentSecurityReport{}
}

func (ctrl *Controller) invalidateSkillSecurityCache() {
	st := ctrl.ensureMCPSecUI()
	st.SkillSecCache = map[string]syncmgr.ContentSecurityReport{}
	st.SkillRenderCheckedAt = time.Time{}
	st.SkillRenderReportSkillID = ""
	st.SkillRenderReport = syncmgr.ContentSecurityReport{}
	st.SkillRenderGen++
	st.SkillRenderScanning = false
}

func (ctrl *Controller) stripInvisibleInCurrentRule(rf syncmgr.RuleFile) {
	if ctrl.ruleBuf == nil {
		return
	}
	cleaned, removed := secguard.StripInvisibleUnicode(ctrl.ruleBuf.String())
	if removed == 0 {
		return
	}
	ctrl.ruleBuf.Reset(cleaned)
	if ctrl.ruleEditor != nil {
		ctrl.ruleEditor.Buffer.Reset(cleaned)
		ctrl.ruleEditor.Refresh()
	}
	if d := ctrl.ruleDrafts[rf.ID]; d != nil {
		d.Editor.Buffer.Reset(cleaned)
	}
	ctrl.rulesRev.Bump()
	ctrl.toast(
		i18n.T("t_sec_strip_invisible_done_title"),
		i18n.Tf("t_sec_strip_invisible_done_desc", i18n.Args{"count": removed}),
		"success",
	)
}

func (ctrl *Controller) stripInvisibleInSkill(sk syncmgr.SkillEntry, rep syncmgr.ContentSecurityReport) {
	if syncmgr.IsSkillReadOnly(sk) {
		ctrl.toast(i18n.T("t_sec_strip_invisible_fail_title"), i18n.T("t_rules_badge_readonly"), "warning")
		return
	}
	if ctrl.isDemo() {
		cleaned, removed := secguard.StripInvisibleUnicode(sk.Content)
		for i := range ctrl.skills {
			if ctrl.skills[i].ID == sk.ID {
				ctrl.skills[i].Content = cleaned
				break
			}
		}
		ctrl.invalidateSkillSecurityCache()
		ctrl.toast(i18n.T("t_sec_strip_invisible_done_title"), i18n.Tf("t_sec_strip_invisible_done_desc", i18n.Args{"count": removed}), "success")
		return
	}
	targets := rep.AffectedFiles
	if len(targets) == 0 && strings.TrimSpace(sk.SkillMDPath) != "" {
		targets = []string{sk.SkillMDPath}
	}
	// Enforce strict path containment and .system / read-only boundaries for EVERY file written,
	// so a stale or cross-skill report can never modify another skill or a read-only builtin skill.
	safeTargets := make([]string, 0, len(targets))
	for _, p := range targets {
		if syncmgr.IsSkillTargetPathAllowed(sk, p) {
			safeTargets = append(safeTargets, p)
		}
	}
	if len(safeTargets) == 0 {
		ctrl.toast(i18n.T("t_sec_strip_invisible_fail_title"), i18n.T("t_rules_badge_readonly"), "warning")
		return
	}
	snapDir := ctrl.snapDir()
	maxSnaps := ctrl.cfg().EffectiveMaxSnapshots()
	totalRemoved := 0
	for _, p := range safeTargets {
		n, _, err := syncmgr.SanitizeFileInvisibleUnicode(p, sk.AgentID, snapDir, maxSnaps)
		if err != nil {
			ctrl.toast(i18n.T("t_sec_strip_invisible_fail_title"), err.Error(), "error")
			return
		}
		totalRemoved += n
	}
	if strings.TrimSpace(sk.SkillMDPath) != "" {
		if raw, err := os.ReadFile(sk.SkillMDPath); err == nil {
			for i := range ctrl.skills {
				if ctrl.skills[i].ID == sk.ID {
					ctrl.skills[i].Content = string(raw)
					break
				}
			}
		}
	}
	ctrl.invalidateSkillSecurityCache()
	ctrl.toast(
		i18n.T("t_sec_strip_invisible_done_title"),
		i18n.Tf("t_sec_strip_invisible_done_desc", i18n.Args{"count": totalRemoved}),
		"success",
	)
}

func (ctrl *Controller) guardedDistributeSkill(sk syncmgr.SkillEntry, targetAgent string, targetEnv envscan.Environment, preferLink bool) {
	if ctrl.securityClosed.Load() {
		return
	}
	proceedWithSnapshot := func(snap *syncmgr.StagedSkillSnapshot, rep syncmgr.ContentSecurityReport) {
		if ctrl.securityClosed.Load() {
			ctrl.cleanupSkillSnapshot(snap)
			return
		}
		if !rep.HasFindings() {
			if snap != nil {
				ctrl.distributeStagedSkillAsync(snap, sk, targetAgent, targetEnv, preferLink)
			} else {
				ctrl.distributeSkillAsync(sk, targetAgent, targetEnv, preferLink)
			}
			return
		}
		detail := ""
		if len(rep.Findings) > 0 {
			detail = rep.Findings[0].Detail
		}
		if snap != nil {
			st := ctrl.ensureMCPSecUI()
			if st.PendingSkillSnapshot != nil && st.PendingSkillSnapshot != snap {
				ctrl.cleanupSkillSnapshot(st.PendingSkillSnapshot)
			}
			st.PendingSkillSnapshot = snap
		}
		ctrl.confirm(host.ConfirmSpec{
			Title: i18n.T("t_rules_sec_sync_confirm_title"),
			Message: i18n.Tf("t_rules_sec_sync_confirm_msg", i18n.Args{
				"name":   sk.Name,
				"count":  len(rep.Findings),
				"detail": detail,
			}),
			ConfirmLabel: i18n.T("t_mcp_sec_sync_confirm_btn"),
			Danger:       true,
			OnConfirm: func() {
				if snap != nil {
					cur := ctrl.ensureMCPSecUI()
					if ctrl.securityClosed.Load() || cur.PendingSkillSnapshot != snap {
						return
					}
					cur.PendingSkillSnapshot = nil
					ctrl.distributeStagedSkillAsync(snap, sk, targetAgent, targetEnv, preferLink)
					return
				}
				ctrl.distributeSkillAsync(sk, targetAgent, targetEnv, preferLink)
			},
			OnCancel: func() {
				if snap != nil && ctrl.ensureMCPSecUI().PendingSkillSnapshot == snap {
					ctrl.releasePendingSkillSnapshot()
				}
			},
		})
	}
	if ctrl.isDemo() || (strings.TrimSpace(sk.SkillMDPath) == "" && strings.TrimSpace(sk.DirPath) == "") {
		proceedWithSnapshot(nil, ctrl.cachedSkillSecurityReport(sk))
		return
	}
	st := ctrl.ensureMCPSecUI()
	if st.SkillDistributeBusy {
		return
	}
	ctrl.releasePendingSkillSnapshot()
	st.SkillDistributeBusy = true
	ctx, seq := ctrl.skillStageRunner.Begin(context.Background())
	done := make(chan struct{})
	ctrl.skillStageDone = done
	skCopy := sk
	go func() {
		snap, err := syncmgr.StageAndScanSkillForDistributionContext(ctx, skCopy)
		ctrl.skillStageMu.Lock()
		stale := ctrl.securityClosed.Load() || !ctrl.skillStageRunner.IsCurrent(seq)
		if !stale {
			ctrl.skillStageReady = snap
		}
		ctrl.skillStageMu.Unlock()
		if stale {
			if snap != nil {
				snap.Cleanup()
			}
			close(done)
			return
		}
		close(done)
		ctrl.updateUI(func() {
			ctrl.skillStageMu.Lock()
			if ctrl.skillStageReady == snap {
				ctrl.skillStageReady = nil
			}
			ctrl.skillStageMu.Unlock()
			if ctrl.securityClosed.Load() || !ctrl.skillStageRunner.Finish(seq) {
				ctrl.cleanupSkillSnapshot(snap)
				return
			}
			cur := ctrl.ensureMCPSecUI()
			cur.SkillDistributeBusy = false
			if err != nil {
				ctrl.toast(i18n.T("t_rules_toast_copy_skill_failed"), i18n.FormatError(err), "error")
				return
			}
			if cur.SkillSecCache == nil {
				cur.SkillSecCache = map[string]syncmgr.ContentSecurityReport{}
			}
			prefix := skCopy.ID + "|"
			for k := range cur.SkillSecCache {
				if strings.HasPrefix(k, prefix) {
					delete(cur.SkillSecCache, k)
				}
			}
			if snap.CacheFP != "" {
				cur.SkillSecCache[prefix+snap.CacheFP] = snap.Report
			}
			proceedWithSnapshot(snap, snap.Report)
		})
	}()
}

func (ctrl *Controller) renderContentSecurityBanner(p uikit.Palette, keyPrefix string, rep syncmgr.ContentSecurityReport, onStrip func()) {
	if !rep.HasFindings() {
		return
	}
	bg := p.WarningSoft
	fg := p.Warning
	border := p.Warning
	if rep.HasHighRisk {
		bg = p.DangerSoft
		fg = p.Danger
		border = p.Danger
	}
	first := rep.Findings[0]
	summary := first.Detail
	if first.Line > 0 {
		summary = fmt.Sprintf("L%d: %s", first.Line, first.Detail)
	}

	ui.Row().Key(keyPrefix+"-sec-banner").Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.Background(bg), s.BorderColor(border), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {

		ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(fg), s.NoShrink(true))
		uikit.RenderBadge(p, bg, fg, i18n.Tf("t_rules_sec_findings_badge", i18n.Args{"count": len(rep.Findings)}))

		ui.Text(uikit.TruncateText(summary, 160)).Style(s.FontSize(p.FS(11)), s.TextColor(fg), s.Grow(1), s.SingleLine(true))
		if rep.CanStripInvisible && onStrip != nil {
			uikit.RenderPillButton(p, keyPrefix+"-strip-inv", uikit.IconShield, i18n.T("t_sec_btn_strip_invisible"), false, func() {
				onStrip()
			})

		}
	})
}
