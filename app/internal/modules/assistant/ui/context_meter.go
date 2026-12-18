package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/assistant"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type ctxPillKey struct {
	threadID   string
	turns      int
	pct        int
	compacted  bool
	compacting bool
	busy       bool
}

type ctxStatsCacheKey struct {
	threadID       string
	turns          int
	lastTurnID     string
	lastPhase      assistant.Phase
	lastPromptToks int64
	lastOutputToks int64
	lastInputToks  int64
	lastResultLen  int
	compactedUntil int
	modelLabel     string
	engineID       string
	maxTurns       int
}

func (m *Module) conversationModelLabel(c assistant.Conversation) string {
	if lbl := strings.TrimSpace(c.ModelLabel); lbl != "" {
		return lbl
	}
	if lbl := strings.TrimSpace(c.Last().Reply.ModelLabel); lbl != "" {
		return lbl
	}
	if eng := strings.TrimSpace(c.Last().Request.Engine); eng != "" {
		if src := m.source(eng); src.Label != "" {
			return src.Label
		}
	}
	return ""
}

func shortModelLabel(raw string) string {
	txt := strings.TrimSpace(raw)
	if txt == "" {
		return ""
	}
	if idx := strings.LastIndex(txt, " · "); idx >= 0 {
		if after := strings.TrimSpace(txt[idx+len(" · "):]); after != "" {
			txt = after
		}
	}
	return uikit.TruncateText(txt, 22)
}

func formatCompactCount(n int) string {
	if n < 0 {
		n = 0
	}
	if n >= 1_000_000 {
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000.0)
	}
	if n >= 1_000 {
		return fmt.Sprintf("%.1fK", float64(n)/1_000.0)
	}
	return fmt.Sprintf("%d", n)
}

func formatCostCompact(usd float64) string {
	if usd < 0.0001 {
		return ""
	}
	if usd < 0.01 {
		return fmt.Sprintf("$%.4f", usd)
	}
	return fmt.Sprintf("$%.3f", usd)
}

func (m *Module) currentContextStats(c assistant.Conversation) assistant.ContextStats {
	modelLbl := m.conversationModelLabel(c)
	engineID := ""
	if modelLbl == "" {
		engineID = m.chatDraft.Engine
		if src := m.source(engineID); src.Label != "" {
			modelLbl = src.Label
		}
	}
	last := c.Last()
	promptToks := last.Reply.LastPromptTokens
	if promptToks == 0 {
		promptToks = last.Reply.InputTokens
	}
	outputToks := last.Reply.LastOutputTokens
	if outputToks == 0 {
		outputToks = last.Reply.OutputTokens
	}
	key := ctxStatsCacheKey{
		threadID:       c.ID,
		turns:          len(c.Turns),
		lastTurnID:     last.Reply.ID,
		lastPhase:      last.Reply.Phase,
		lastPromptToks: promptToks,
		lastOutputToks: outputToks,
		lastInputToks:  last.Reply.InputTokens + last.Reply.SubagentInputTokens,
		lastResultLen:  len(last.Reply.Result),
		compactedUntil: c.CompactedUntil,
		modelLabel:     modelLbl,
		engineID:       engineID,
		maxTurns:       m.settings.ContextTurns,
	}
	if m.ctxStatsValid && m.ctxStatsKey == key {
		return m.ctxStatsVal
	}
	val := c.ContextStats(m.settings.ContextTurns, modelLbl)
	m.ctxStatsKey = key
	m.ctxStatsVal = val
	m.ctxStatsValid = true
	m.ctxStatsComputes++
	return val
}

// refreshContextBreakdown computes Rules / Memory / MCP / Skills breakdown strictly off the UI thread.
func (m *Module) refreshContextBreakdown() {
	book := m.chats()
	if book == nil {
		return
	}
	tid := m.threadID
	cfg := cloneSettings(m.settings.Normalized())
	if wd := strings.TrimSpace(m.chatDraft.WorkDir); wd != "" {
		cfg.DefaultWorkDir = wd
	}
	c := m.currentChat()
	modelLbl := m.conversationModelLabel(c)
	if modelLbl == "" {
		if src := m.source(m.chatDraft.Engine); src.Label != "" {
			modelLbl = src.Label
		}
	}
	m.ctxBreakdownSerial++
	serial := m.ctxBreakdownSerial

	m.background(func(ctx context.Context) {
		info := book.ContextBreakdown(tid, cfg, modelLbl)
		if ctx.Err() != nil {
			return
		}
		m.h.UpdateUI(func() {
			if ctx.Err() != nil || serial != m.ctxBreakdownSerial {
				return
			}
			m.ctxBreakdown = info
			m.ctxBreakdownThreadID = tid
			m.ctxBreakdownReady = true
			m.headerRev.Bump()
			m.paletteRev.Bump()
		})
	})
}

// compactCurrentChat summarizes completed turns into CompactedSummary off the UI thread,
// requiring explicit model-switch confirmation when switching away from the thread's bound engine.
func (m *Module) compactCurrentChat() {
	c := m.currentChat()
	if c.ID == "" || len(c.Turns) == 0 || m.compacting || m.sending || c.Last().Reply.Phase.Busy() {
		return
	}
	if m.chats() == nil {
		return
	}
	tid := c.ID
	prevEngine := boundEngineFor(c)
	targetEngine := strings.TrimSpace(m.chatDraft.Engine)
	if targetEngine == "" || m.source(targetEngine).CLI {
		if prevEngine != "" && !m.source(prevEngine).CLI {
			targetEngine = prevEngine
		} else {
			targetEngine = m.defaultModelID()
		}
	}
	if prevEngine != "" && targetEngine != "" && targetEngine != prevEngine {
		m.confirmModelSwitch(c, prevEngine, targetEngine, func() {
			m.runCompactCurrentChat(tid, targetEngine, true)
		})
		return
	}
	m.runCompactCurrentChat(tid, targetEngine, false)
}

func (m *Module) runCompactCurrentChat(tid, engineID string, allowModelSwitch bool) {
	if tid == "" || m.compacting || m.sending {
		return
	}
	if cur, ok := m.chatData.ByID[tid]; !ok || len(cur.Turns) == 0 || cur.Last().Reply.Phase.Busy() {
		return
	}
	book := m.chats()
	if book == nil {
		return
	}

	m.compacting = true
	m.headerRev.Bump()
	m.composerRev.Bump()
	m.paletteRev.Bump()

	m.background(func(ctx context.Context) {
		err := book.CompactWithOptions(ctx, tid, engineID, allowModelSwitch)
		var snap assistant.ChatSnapshot
		if err == nil {
			snap = book.Snapshot()
		}
		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			uikit.BatchUI(func() {
				m.compacting = false
				if err != nil {
					m.report(err)
					m.headerRev.Bump()
					m.composerRev.Bump()
					m.paletteRev.Bump()
					return
				}
				m.chatData = snap
				m.filterChats(false)
				m.headerRev.Bump()
				m.chatRev.Bump()
				m.composerRev.Bump()
				m.paletteRev.Bump()
				if m.h != nil {
					m.h.Toast(host.ToastSpec{
						Title:       tr("name"),
						Description: tr("ctx_compacted"),
						Kind:        "success",
					})
				}
			})
			m.refreshContextBreakdown()
		})
	})
}

func (m *Module) renderContextMeterPill(p uikit.Palette, openSig *ui.Signal[bool]) {
	ui.DynamicOn(func() ctxPillKey {
		m.chatRev.Track()
		m.headerRev.Track()
		c := m.currentChat()
		if c.ID == "" {
			return ctxPillKey{}
		}
		stats := m.currentContextStats(c)
		return ctxPillKey{
			threadID:   c.ID,
			turns:      stats.Turns,
			pct:        stats.UsagePercent,
			compacted:  stats.Compacted,
			compacting: m.compacting,
			busy:       c.Last().Reply.Phase.Busy(),
		}
	}, func(ck ctxPillKey) {
		if ck.threadID == "" {
			return
		}
		c := m.currentChat()
		stats := m.currentContextStats(c)

		pillLabel := i18n.Tf("t_assistant_ctx_turns", i18n.Args{"count": stats.Turns}) + fmt.Sprintf(" · %d%%", stats.UsagePercent)
		if ck.compacting {
			pillLabel = tr("ctx_compacting")
		}

		tipParts := []string{
			fmt.Sprintf("%s / %s", uikit.FormatTokens(stats.EstimatedTokens), uikit.FormatTokens(stats.BudgetTokens)),
		}
		if cost := formatCostCompact(stats.EstimatedCostUSD); cost != "" {
			tipParts = append(tipParts, cost)
		}
		if stats.Unlimited {
			tipParts = append(tipParts, tr("dsh_ctx_full"))
		}

		pill := uikit.RenderHarnessContextPill(p, uikit.HarnessContextPillProps{
			Key:          "header-" + ck.threadID,
			Label:        pillLabel,
			Tooltip:      strings.Join(tipParts, " · "),
			Percent:      stats.UsagePercent,
			Compacted:    stats.Compacted,
			CompactedTag: tr("ctx_compacted_badge"),
			OpenSig:      openSig,
		})

		pill.PopoverMenuButton(func(menu *ui.Menu) {
			cur := m.currentChat()
			if cur.ID == "" {
				menu.Item(tr("ctx_empty")).Disabled(true)
				return
			}
			m.refreshContextBreakdown()
			st := m.currentContextStats(cur)
			busy := cur.Last().Reply.Phase.Busy()

			winText := fmt.Sprintf("%s / %s (%d%%)", uikit.FormatTokens(st.EstimatedTokens), uikit.FormatTokens(st.BudgetTokens), st.UsagePercent)
			if st.Unlimited {
				winText += " · " + tr("dsh_ctx_full")
			}
			if cost := formatCostCompact(st.EstimatedCostUSD); cost != "" {
				winText += " · " + cost
			}
			menu.Item(tr("ctx_window") + ": " + winText).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).Disabled(true)

			if st.TotalInputTokens > 0 || st.TotalOutputTokens > 0 {
				menu.Item(fmt.Sprintf("%s: %s  ·  %s: %s",
					tr("ctx_tokens_in"), uikit.FormatTokens(st.TotalInputTokens),
					tr("ctx_tokens_out"), uikit.FormatTokens(st.TotalOutputTokens),
				)).Disabled(true)
			}
			if st.TotalCacheTokens > 0 {
				menu.Item(tr("ctx_tokens_cache") + ": " + uikit.FormatTokens(st.TotalCacheTokens)).Disabled(true)
			}
			if st.TotalChars > 0 {
				menu.Item(tr("ctx_chars") + ": " + formatCompactCount(st.TotalChars)).Disabled(true)
			}

			// Loaded DSH context inventory (read strictly from cached off-UI-thread snapshots).
			rulesCount, memCount, mcpConn, mcpTotal, mcpTools, skillsCount := m.cachedContextInventory()
			menu.Separator()
			menu.Item(fmt.Sprintf("%s: %d  ·  %s: %d",
				tr("dsh_project_rules"), rulesCount,
				tr("dsh_memory_title"), memCount,
			)).Icon(uikit.MenuIconForSVG(uikit.IconRules)).Disabled(true)
			menu.Item(fmt.Sprintf("%s: %d/%d (%d)  ·  %s: %d",
				tr("dsh_mcp_bridge"), mcpConn, mcpTotal, mcpTools,
				tr("slash_skills"), skillsCount,
			)).Icon(uikit.MenuIconForSVG(uikit.IconMCP)).Disabled(true)

			menu.Separator()
			compactLbl := tr("ctx_compact")
			if m.compacting {
				compactLbl = tr("ctx_compacting")
			}
			menu.Item(compactLbl).Icon(uikit.MenuIconForSVG(uikit.IconBroom)).Disabled(m.compacting || busy || st.Turns == 0).OnClick(uikit.Action(func() {
				m.compactCurrentChat()
			}))
			menu.Item(tr("dsh_fork")).Icon(uikit.MenuIconForSVG(uikit.IconGitBranch)).Disabled(busy || len(cur.Turns) == 0).OnClick(uikit.Action(func() {
				m.forkChat(cur.ID, "")
			}))
			menu.Item(tr("export_md")).Icon(uikit.MenuIconForSVG(uikit.IconDownload)).Disabled(len(cur.Turns) == 0).OnClick(uikit.Action(func() {
				m.exportLocal("markdown", cur.Title, cur.ExportMarkdown(), time.Time{})
			}))
		}, ui.PopoverMenuButtonOptions{Open: openSig})
	})
}

func (m *Module) cachedContextInventory() (rulesCount, memCount, mcpConn, mcpTotal, mcpTools, skillsCount int) {
	if m.ctxBreakdownReady && m.ctxBreakdownThreadID == m.threadID {
		rulesCount = len(m.ctxBreakdown.RuleSources)
		memCount = len(m.ctxBreakdown.MemoryFiles)
		skillsCount = m.ctxBreakdown.SkillsCount
	}
	if skillsCount == 0 && len(m.cachedSkills) > 0 {
		skillsCount = len(m.cachedSkills)
	}
	statuses := m.rt.MCPStatus()
	mcpTotal = len(statuses)
	for _, st := range statuses {
		if st.Connected {
			mcpConn++
		}
		mcpTools += st.ToolCount
	}
	return rulesCount, memCount, mcpConn, mcpTotal, mcpTools, skillsCount
}

// renderInlineInspectorCard renders a compact, dismissible card above the composer for /context, /mcp, or /help.
func (m *Module) renderInlineInspectorCard(p uikit.Palette) {
	mode := m.inlinePanel
	if mode == "" {
		return
	}

	var title string
	var icon *ui.SVG
	switch mode {
	case "context":
		title = tr("ctx_window")
		icon = uikit.IconLayers
	case "mcp":
		title = tr("dsh_mcp_bridge")
		icon = uikit.IconMCP
	case "help":
		title = tr("slash_builtin")
		icon = uikit.IconInfo
	default:
		return
	}

	ui.Column().Key("as_inline_panel_"+mode).Selectable().Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Padding(10, 12),
		s.Gap(8),
		s.Radius(12),
		s.Background(p.Card),
		s.BorderWidth(1),
		s.BorderColor(p.Border),
		s.Shadow(s.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: 0, Color: p.ShadowCard}),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7)).Children(func() {
			ui.Icon(icon).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(title).Style(
				s.FontSize(p.FS(12)),
				s.FontWeight(s.Weight(p.FW(700))),
				s.TextColor(p.Text),
				s.Grow(1),
				s.SingleLine(true),
			)
			if mode == "context" {
				c := m.currentChat()
				if c.ID != "" && len(c.Turns) > 0 && !m.compacting && !c.Last().Reply.Phase.Busy() {
					uikit.RenderPillButton(p, "as_ctx_panel_compact", uikit.IconBroom, tr("ctx_compact"), false, func() {
						m.compactCurrentChat()
					})
				}
			}
			if mode == "mcp" {
				uikit.RenderPillButton(p, "as_mcp_panel_cfg", uikit.IconSettings, tr("cfg_btn"), false, func() {
					m.inlinePanel = ""
					m.paletteRev.Bump()
					m.openSettingsDrawer()
				})
			}
			uikit.RenderIconButton(p, "as_inline_panel_close", uikit.IconClose, i18n.T("t_common_close"), false, func() {
				m.inlinePanel = ""
				m.paletteRev.Bump()
			})
		})

		switch mode {
		case "context":
			m.renderContextInspectorBody(p)
		case "mcp":
			m.renderMCPInspectorBody(p)
		case "help":
			m.renderHelpInspectorBody(p)
		}
	})
}

func (m *Module) renderContextInspectorBody(p uikit.Palette) {
	c := m.currentChat()
	stats := m.currentContextStats(c)
	rulesCount, memCount, mcpConn, mcpTotal, mcpTools, skillsCount := m.cachedContextInventory()

	if c.ID == "" || len(c.Turns) == 0 {
		ui.Text(tr("ctx_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
	} else {
		winLine := fmt.Sprintf("%s: %s / %s (%d%%)",
			tr("ctx_window"),
			uikit.FormatTokens(stats.EstimatedTokens),
			uikit.FormatTokens(stats.BudgetTokens),
			stats.UsagePercent,
		)
		if stats.Unlimited {
			winLine += " · " + tr("dsh_ctx_full")
		}
		if cost := formatCostCompact(stats.EstimatedCostUSD); cost != "" {
			winLine += " · " + cost
		}
		ui.Text(winLine).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.Text))

		tokLine := fmt.Sprintf("%s: %s · %s: %s · %s: %s · %s: %s",
			tr("ctx_tokens_in"), uikit.FormatTokens(stats.TotalInputTokens),
			tr("ctx_tokens_out"), uikit.FormatTokens(stats.TotalOutputTokens),
			tr("ctx_tokens_cache"), uikit.FormatTokens(stats.TotalCacheTokens),
			tr("ctx_chars"), formatCompactCount(stats.TotalChars),
		)
		ui.Text(tokLine).Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary))
	}

	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
		uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("%s: %d", tr("dsh_project_rules"), rulesCount))
		uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("%s: %d", tr("dsh_memory_title"), memCount))
		uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("%s: %d/%d (%d)", tr("dsh_mcp_bridge"), mcpConn, mcpTotal, mcpTools))
		uikit.RenderTinyTag(p, p.PurpleSoft, p.Purple, fmt.Sprintf("%s: %d", tr("slash_skills"), skillsCount))
	})

	if m.ctxBreakdownReady && m.ctxBreakdownThreadID == m.threadID && len(m.ctxBreakdown.RuleSources) > 0 {
		var names []string
		for _, rs := range m.ctxBreakdown.RuleSources {
			names = append(names, filepath.Base(rs.Path)+" ("+rs.Scope+")")
		}
		ui.Text(strings.Join(names, " · ")).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
	}
}

func (m *Module) renderMCPInspectorBody(p uikit.Palette) {
	statuses := m.rt.MCPStatus()
	if len(statuses) == 0 {
		ui.Text(fmt.Sprintf("%s: 0", tr("dsh_mcp_bridge"))).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		for _, st := range statuses {
			bg, fg, lbl := p.SurfaceSub, p.TextMuted, i18n.T("t_hw_badge_down")
			if st.Connected {
				bg, fg, lbl = p.SuccessSoft, p.Success, i18n.T("t_hw_badge_up")
			} else if st.LastError != "" {
				bg, fg = p.DangerSoft, p.Danger
			}
			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Gap(6),
				s.Padding(4, 8),
				s.Radius(7),
				s.Background(p.SurfaceSub.Alpha(0.75)),
			).Children(func() {
				ui.Text(firstNonEmpty(st.ServerName, st.ServerID)).Style(
					s.FontSize(p.FS(11.5)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Text),
					s.SingleLine(true),
				)
				if st.Transport != "" {
					uikit.RenderTinyTag(p, p.Card, p.TextMuted, st.Transport)
				}
				ui.Spacer()
				if st.ToolCount > 0 {
					uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, fmt.Sprintf("%d", st.ToolCount))
				}
				uikit.RenderTinyTag(p, bg, fg, lbl)
			})
		}
	})
}

func (m *Module) renderHelpInspectorBody(p uikit.Palette) {
	cmds := builtinSlashCommands()
	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(5)).Children(func() {
		for _, cmd := range cmds {
			c := cmd
			btn := ui.ButtonBase().Key("as_help_cmd_"+c.name).Label("/"+c.name).Tooltip(c.desc()).Style(
				s.MinHeight(22),
				s.Padding(2, 7),
				s.Radius(6),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Background(p.SurfaceSub),
				s.BorderWidth(1),
				s.BorderColor(p.Border),
				s.Hover(s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder.Alpha(0.55))),
				uikit.ControlMotion,
			)
			btn.Children(func() {
				ui.Text("/"+c.name).Style(
					s.FontSize(p.FS(10.5)),
					s.Font(p.Mono()),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Accent),
					s.SingleLine(true),
				).Direction(ui.LeftToRight)
			})
			btn.OnClick(uikit.Action(func() {
				m.inlinePanel = ""
				m.runSlashItem(slashEntry{
					name:       c.name,
					desc:       c.desc(),
					icon:       c.icon,
					takesArgs:  c.takesArgs,
					allowBusy:  c.allowBusy,
					isSkill:    false,
				})
			}))
		}
	})
	if len(m.cachedSkills) > 0 {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Wrap(true), s.Gap(5)).Children(func() {
			ui.Text(tr("slash_skills")+":").Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))
			for _, sk := range m.cachedSkills {
				skill := sk
				uikit.RenderTinyTag(p, p.PurpleSoft, p.Purple, "/"+skill.Slug)
			}
		})
	}
}
