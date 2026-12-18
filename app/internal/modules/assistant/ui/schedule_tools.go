package ui

import (
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/modules/assistant"
	"context"
	"fmt"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"slices"
)

type scheduleToolSelection struct {
	serial            uint64
	open, loading     bool
	page              int
	options, selected []assistant.ScheduledTool
}

func (m *Module) scheduleExecution(q assistant.Request) assistant.Request {
	plan := q.PlanMode
	q = q.WithExecution(m.currentExecution())
	q.PlanMode = q.PlanMode || plan
	return q
}

func scheduledToolLabel(g assistant.ScheduledTool) string {
	switch g.Name {
	case "run_command":
		return tr("cfg_tool_shell")
	case "job_start":
		return tr("schedule_job_start")
	case "job_kill":
		return tr("schedule_job_stop")
	case "delegate_cli":
		return tr("cfg_cli_delegate")
	}
	switch g.Kind {
	case "mcp":
		return "MCP · " + g.Name
	case "http":
		return "HTTP · " + g.Name
	default:
		return tr("cfg_custom_kind_cmd") + " · " + g.Name
	}
}

func (m *Module) toggleScheduleTools() {
	t := &m.schedTools
	t.open = !t.open
	m.drawerRev.Bump()
	if !t.open || t.loading || t.options != nil {
		return
	}
	q := m.currentExecution()
	if m.schedEditMode == "edit" {
		q = m.schedEditTask.Request
	}
	serial, rt := t.serial, m.rt
	t.loading = m.background(func(ctx context.Context) {
		options := rt.ScheduleToolOptions(ctx, q)
		m.h.UpdateUI(func() {
			if ctx.Err() != nil || m.schedTools.serial != serial {
				return
			}
			t := &m.schedTools
			t.loading = false
			// A stale grant can be removed even when the corresponding tool is gone.
			for _, g := range t.selected {
				if !slices.Contains(options, g) {
					options = append(options, g)
				}
			}
			t.options = options
			m.drawerRev.Bump()
		})
	})
}

func (m *Module) renderScheduledTools(p uikit.Palette) {
	t := &m.schedTools
	if m.schedEditMode == "edit" {
		if m.schedEditTask.Request.PlanMode || m.schedEditTask.Request.PermissionMode.Effective() != assistant.PermAuto {
			return
		}
	} else if m.planMode || m.effectivePermMode() != assistant.PermAuto ||
		(m.schedEditMode == "proposal" && m.schedEditProposal != nil && m.schedEditProposal.PlanMode) ||
		(m.schedEditMode == "promote" && m.schedEditTask.Request.PlanMode) {
		return
	}
	label := tr("schedule_tools")
	if len(t.selected) > 0 {
		label += fmt.Sprintf(" (%d)", len(t.selected))
	}
	uikit.RenderPillButton(p, "as_sched_tools", uikit.IconShield, label, t.open, m.toggleScheduleTools)
	if !t.open {
		return
	}
	if t.loading {
		ui.Text(tr("loading")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
		return
	}
	ui.Text(tr("schedule_tools_notice")).Style(s.Width(s.Fill), s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
	const pageSize = 10
	first := min(len(t.options), t.page*pageSize)
	last := min(len(t.options), first+pageSize)
	for i, g := range t.options[first:last] {
		chosen := slices.Contains(t.selected, g)
		uikit.RenderToggleChip(p, fmt.Sprintf("as_sched_grant_%d", first+i), scheduledToolLabel(g), chosen, func() {
			if chosen {
				t.selected = slices.DeleteFunc(t.selected, func(a assistant.ScheduledTool) bool { return a == g })
			} else {
				t.selected = slices.DeleteFunc(t.selected, func(a assistant.ScheduledTool) bool { return a.Name == g.Name })
				t.selected = append(t.selected, g)
			}
			m.drawerRev.Bump()
		})
	}
	if len(t.options) > pageSize {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			if t.page > 0 {
				uikit.RenderPillButton(p, "as_sched_prev", uikit.IconChevronLeft, tr("prev"), false, func() { t.page--; m.drawerRev.Bump() })
			}
			if last < len(t.options) {
				uikit.RenderPillButton(p, "as_sched_next", uikit.IconChevronRight, tr("more"), false, func() { t.page++; m.drawerRev.Bump() })
			}
		})
	}
}
