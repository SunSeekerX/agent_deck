package ui

import (
	"fmt"
	"sort"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const (
	maxSidebarOrchTasks   = 4
	snippetContextPadding = 5
)

func (m *Module) orchestrationPane() host.OrchestrationPanePort {
	if m.host == nil {
		return nil
	}
	orch, ok := host.LookupService[host.OrchestrationPanePort](m.host.Services())
	if !ok {
		return nil
	}
	return orch
}

func (m *Module) orchestrationFoldersFP() uint64 {
	h := uint64(fnvOffset64)
	h = fnvMixInt(h, len(m.codeWS.Data.Folders))
	for _, f := range m.codeWS.Data.Folders {
		h = fnvMixStr(h, f.Path)
	}
	return h
}

func canonicalOrchPathKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if isWindowsMountUnixPath(trimmed) {
		return unixMountToWinSlashLower(cleanUnixPathExact(trimmed))
	}
	return canonicalSidebarDirKey(trimmed)
}

func orchPathMatchesFolder(taskPath, folderPath string) bool {
	if strings.TrimSpace(taskPath) == "" || strings.TrimSpace(folderPath) == "" {
		return false
	}
	if equalPath(taskPath, folderPath) || pathWithinDir(taskPath, folderPath) || pathWithinDir(folderPath, taskPath) {
		return true
	}
	tk := strings.TrimRight(canonicalOrchPathKey(taskPath), "/")
	fk := strings.TrimRight(canonicalOrchPathKey(folderPath), "/")
	if tk == "" || fk == "" {
		return false
	}
	return tk == fk || strings.HasPrefix(tk, fk+"/") || strings.HasPrefix(fk, tk+"/")
}

func orchTaskUrgency(t host.ReviewLoopTaskSummary) int {
	switch t.Status {
	case "blocked_429", "error":
		return 0
	case "awaiting_input", "triage", "awaiting_review":
		return 1
	case "ready_to_merge":
		return 2
	case "developing", "reviewing", "fixing", "planning":
		if t.NeedsAttention {
			return 1
		}
		return 3
	case "paused":
		return 4
	default:
		if t.NeedsAttention {
			return 1
		}
		return 5
	}
}

func orchTaskDotColor(p uikit.Palette, t host.ReviewLoopTaskSummary) mygostyle.Color {
	switch t.Status {
	case "blocked_429", "error":
		return p.Danger
	case "ready_to_merge", "merged":
		return p.Success
	case "awaiting_input", "awaiting_review", "triage":
		return p.Warning
	case "planning", "developing", "reviewing", "fixing":
		if t.NeedsAttention {
			return p.Warning
		}
		return p.Accent
	case "paused":
		if t.NeedsAttention {
			return p.Warning
		}
		return p.NavTextMuted
	default:
		if t.NeedsAttention {
			return p.Warning
		}
		return p.NavTextMuted
	}
}

func orchTaskStatusLabel(status string) string {
	switch status {
	case "planning":
		return i18n.T("t_rl_status_planning")
	case "developing":
		return i18n.T("t_rl_status_developing")
	case "awaiting_input":
		return i18n.T("t_rl_status_awaiting_input")
	case "awaiting_review":
		return i18n.T("t_rl_status_awaiting_review")
	case "reviewing":
		return i18n.T("t_rl_status_reviewing")
	case "triage":
		return i18n.T("t_rl_status_triage")
	case "fixing":
		return i18n.T("t_rl_status_fixing")
	case "ready_to_merge":
		return i18n.T("t_rl_status_ready_to_merge")
	case "merged":
		return i18n.T("t_rl_status_merged")
	case "blocked_429":
		return i18n.T("t_rl_status_blocked_429")
	case "error":
		return i18n.T("t_rl_status_error")
	case "paused":
		return i18n.T("t_rl_status_paused")
	default:
		return status
	}
}

func (m *Module) selectSidebarOrchTasks(summaries []host.ReviewLoopTaskSummary) (total int, visible []host.ReviewLoopTaskSummary) {
	if len(summaries) == 0 {
		return 0, nil
	}
	active := make([]host.ReviewLoopTaskSummary, 0, len(summaries))
	for _, t := range summaries {
		if t.Status == "merged" {
			continue
		}
		active = append(active, t)
	}
	if len(active) == 0 {
		return 0, nil
	}

	pool := active
	if len(m.codeWS.Data.Folders) > 0 {
		var matched []host.ReviewLoopTaskSummary
		for _, t := range active {
			for _, f := range m.codeWS.Data.Folders {
				if orchPathMatchesFolder(t.ProjectRoot, f.Path) || orchPathMatchesFolder(t.WorktreePath, f.Path) {
					matched = append(matched, t)
					break
				}
			}
		}
		if len(matched) > 0 {
			pool = matched
		}
	}

	sort.SliceStable(pool, func(i, j int) bool {
		ui, uj := orchTaskUrgency(pool[i]), orchTaskUrgency(pool[j])
		if ui != uj {
			return ui < uj
		}
		if pool[i].FindingP0 != pool[j].FindingP0 {
			return pool[i].FindingP0 > pool[j].FindingP0
		}
		if pool[i].FindingP1 != pool[j].FindingP1 {
			return pool[i].FindingP1 > pool[j].FindingP1
		}
		return false
	})

	total = len(pool)
	if len(pool) > maxSidebarOrchTasks {
		visible = pool[:maxSidebarOrchTasks]
	} else {
		visible = pool
	}
	return total, visible
}

func (m *Module) renderSidebarOrchestrationTasks(p uikit.Palette) {
	type sidebarOrchKey struct {
		hasOrch  bool
		localRev uint64
		portRev  uint64
		folderFP uint64
		locale   string
	}
	ui.DynamicOn(func() sidebarOrchKey {
		m.orchRev.Track()
		_ = m.sidebarRev.Get()
		orch := m.orchestrationPane()
		if orch == nil {
			return sidebarOrchKey{locale: i18n.Active()}
		}
		return sidebarOrchKey{
			hasOrch:  true,
			localRev: m.orchRev.Peek(),
			portRev:  orch.Revision(),
			folderFP: m.orchestrationFoldersFP(),
			locale:   i18n.Active(),
		}
	}, func(k sidebarOrchKey) {
		if !k.hasOrch {
			return
		}
		orch := m.orchestrationPane()
		if orch == nil {
			return
		}
		total, tasks := m.selectSidebarOrchTasks(orch.TaskSummaries())
		if len(tasks) == 0 {
			return
		}

		ui.Column().Key("cws-orch-section").Unselectable().Style(
			mygostyle.Width(mygostyle.Fill),
			mygostyle.NoShrink(true),
			mygostyle.Padding(6, 8, 6, 8),
			mygostyle.Gap(4),
			mygostyle.BorderColor(p.NavDivider),
			mygostyle.BorderWidth(1, 0, 0, 0),
		).Children(func() {
			ui.Row().Style(
				mygostyle.Width(mygostyle.Fill),
				mygostyle.Align(mygostyle.Center),
				mygostyle.Gap(5),
				mygostyle.Padding(0, 2),
			).Children(func() {
				ui.Icon(uikit.IconGitBranch).Style(uikit.SizeAttr(11, 11), mygostyle.TextColor(p.NavActiveAccent), mygostyle.NoShrink(true))
				ui.Text(i18n.Tf("t_rl_ws_tasks_title", i18n.Args{"count": total})).Style(
					mygostyle.FontSize(p.FS(10.5)),
					mygostyle.FontWeight(mygostyle.Weight(p.FW(600))),
					mygostyle.TextColor(p.NavTextSecondary),
					mygostyle.Grow(1),
					mygostyle.MinWidth(0),
					mygostyle.SingleLine(true),
				)
			})

			for _, task := range tasks {
				m.renderSidebarOrchTaskRow(p, task)
			}
		})
	})
}

func (m *Module) renderSidebarOrchTaskRow(p uikit.Palette, task host.ReviewLoopTaskSummary) {
	dotCol := orchTaskDotColor(p, task)
	statusText := orchTaskStatusLabel(task.Status)
	branch := strings.TrimSpace(firstNonEmpty(task.Branch, task.PausedBranch))

	bg := p.NavHoverBg.Alpha(0.45)
	if task.NeedsAttention {
		bg = p.NavActiveBg.Alpha(0.68)
	}
	row := ui.ButtonBase().Key("cws-orch-task-"+task.ID).Style(
		mygostyle.Width(mygostyle.Fill),
		mygostyle.MinWidth(0),
		mygostyle.Padding(5, 7),
		mygostyle.Radius(6),
		mygostyle.Justify(mygostyle.Start),
		mygostyle.Align(mygostyle.Stretch),
		mygostyle.Cursor(mygostyle.CursorPointer),
		mygostyle.Background(bg),
		mygostyle.Hover(mygostyle.Background(p.NavActiveBg)),
		uikit.ControlMotion,
	).Label(task.Title)
	if statusText != "" {
		tip := task.Title + " · " + statusText
		if branch != "" {
			tip += " (" + branch + ")"
		}
		row.Tooltip(tip)
	}
	taskID := task.ID
	row.OnClick(uikit.Action(func() {
		if orch := m.orchestrationPane(); orch != nil {
			orch.OpenTask(taskID)
		}
	}))
	row.Children(func() {
		ui.Column().Style(
			mygostyle.Grow(1),
			mygostyle.MinWidth(0),
			mygostyle.Gap(3),
		).Children(func() {
			// Line 1: urgency status dot + task title + round badge (R1/3).
			ui.Row().Style(
				mygostyle.Width(mygostyle.Fill),
				mygostyle.MinWidth(0),
				mygostyle.Align(mygostyle.Center),
				mygostyle.Gap(5),
			).Children(func() {
				ui.Box().Style(
					uikit.SizeAttr(6.5, 6.5),
					mygostyle.Radius(99),
					mygostyle.Background(dotCol),
					mygostyle.NoShrink(true),
				)
				ui.Text(task.Title).Style(
					mygostyle.FontSize(p.FS(11)),
					mygostyle.FontWeight(mygostyle.Weight(p.FW(600))),
					mygostyle.TextColor(p.NavText),
					mygostyle.Grow(1),
					mygostyle.MinWidth(0),
					mygostyle.SingleLine(true),
				)
				if task.Round > 0 {
					maxR := task.MaxRounds
					if maxR <= 0 {
						maxR = 3
					}
					roundStr := i18n.Tf("t_rl_round_badge", i18n.Args{
						"round": task.Round,
						"max":   maxR,
					})
					ui.Box().Style(
						mygostyle.Padding(1, 4),
						mygostyle.Radius(4),
						mygostyle.Background(p.NavActiveBg),
						mygostyle.NoShrink(true),
					).Children(func() {
						ui.Text(roundStr).Style(
							mygostyle.FontSize(p.FS(9.5)),
							mygostyle.Font(p.Mono()),
							mygostyle.FontFeatures("tnum"),
							mygostyle.FontWeight(mygostyle.Weight(p.MonoFW(600))),
							mygostyle.TextColor(p.NavTextSecondary),
							mygostyle.SingleLine(true),
						)
					})
				}
			})

			// Line 2: branch pill, compact status label (when uncrowded), and P0/P1 finding tags.
			hasFindings := task.FindingP0 > 0 || task.FindingP1 > 0
			if branch != "" || statusText != "" || hasFindings {
				ui.Row().Style(
					mygostyle.Width(mygostyle.Fill),
					mygostyle.MinWidth(0),
					mygostyle.Align(mygostyle.Center),
					mygostyle.Gap(4),
					mygostyle.Overflow(mygostyle.Clip),
				).Children(func() {
					if branch != "" {
						ui.Box().Style(
							mygostyle.Padding(1, 5),
							mygostyle.Radius(4),
							mygostyle.Background(p.NavActiveBg.Alpha(0.7)),
							mygostyle.Shrink(1),
							mygostyle.MinWidth(0),
							mygostyle.Overflow(mygostyle.Clip),
						).Children(func() {
							ui.Text(branch).Style(
								mygostyle.FontSize(p.FS(9.5)),
								mygostyle.Font(p.Mono()),
								mygostyle.FontWeight(mygostyle.Weight(p.MonoWeight())),
								mygostyle.TextColor(p.NavTextSecondary),
								mygostyle.SingleLine(true),
							).Direction(ui.LeftToRight)
						})
					}
					if statusText != "" && (branch == "" || !hasFindings) {
						ui.Text(statusText).Style(
							mygostyle.FontSize(p.FS(9.5)),
							mygostyle.FontWeight(mygostyle.Weight(p.FW(500))),
							mygostyle.TextColor(dotCol),
							mygostyle.NoShrink(true),
							mygostyle.SingleLine(true),
						)
					}
					if task.FindingP0 > 0 {
						uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, fmt.Sprintf("P0:%d", task.FindingP0))
					}
					if task.FindingP1 > 0 {
						uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, fmt.Sprintf("P1:%d", task.FindingP1))
					}
				})
			}
		})
	})
}

func (m *Module) renderEditorSendToTaskButton(p uikit.Palette, tab *codeEditorTab) {
	ui.Show(func() bool {
		m.orchRev.Track()
		return m.orchestrationPane() != nil
	}, func() {
		tabCopy := tab
		lbl := i18n.T("t_rl_ws_send_to_task")
		btn := ui.ButtonBase().Key("cws-ed-send-to-task").Style(
			mygostyle.Height(20),
			mygostyle.Padding(0, 7),
			mygostyle.Radius(5),
			mygostyle.Align(mygostyle.Center),
			mygostyle.Gap(4),
			mygostyle.Cursor(mygostyle.CursorPointer),
			mygostyle.NoShrink(true),
			mygostyle.Background(p.SurfaceSub),
			mygostyle.Hover(mygostyle.Background(p.AccentSoft)),
			uikit.ControlMotion,
		).Label(lbl)
		btn.Children(func() {
			ui.Icon(uikit.IconGitBranch).Style(uikit.SizeAttr(10.5, 10.5), mygostyle.TextColor(p.Accent), mygostyle.NoShrink(true))
			ui.Text(lbl).Style(
				mygostyle.FontSize(p.FS(10.5)),
				mygostyle.FontWeight(mygostyle.Weight(p.FW(600))),
				mygostyle.TextColor(p.TextSecondary),
				mygostyle.SingleLine(true),
			)
		})
		btn.OnClick(uikit.Action(func() {
			m.sendActiveTabSnippetToOrchestrationTask(tabCopy)
		}))
	})
}

func (m *Module) sendActiveTabSnippetToOrchestrationTask(tab *codeEditorTab) bool {
	orch := m.orchestrationPane()
	if orch == nil || tab == nil || tab.EditBuf == nil || tab.State == nil {
		return false
	}
	filePath, lineStart, lineEnd, snippet := extractEditorSnippetForTask(tab, tab.State)
	if orch.SendSnippetToActiveTask(filePath, lineStart, lineEnd, snippet) {
		m.toast(i18n.T("t_rl_ws_send_to_task"), i18n.T("t_rl_ws_sent_to_task"), "success")
		return true
	}
	m.toast(i18n.T("t_rl_ws_send_to_task"), i18n.T("t_rl_ws_no_active_task"), "warning")
	return false
}

func extractEditorSnippetForTask(tab *codeEditorTab, st *editor.State) (filePath string, lineStart, lineEnd int, snippet string) {
	filePath = strings.TrimSpace(tab.Path)
	if tab.Untitled || filePath == "" {
		filePath = firstNonEmpty(tab.Name, tab.RelPath, filePath)
	}
	type snippetExtract struct {
		lineStart int
		lineEnd   int
		snippet   string
	}
	res := ui.Untrack(func() snippetExtract {
		sel := st.Selection()
		s0, s1 := min(sel.Anchor, sel.Head), max(sel.Anchor, sel.Head)
		if s1 > s0 {
			p0 := tab.EditBuf.Pos(s0)
			p1 := tab.EditBuf.Pos(s1)
			endLine := p1.Line + 1
			if p1.Line > p0.Line && p1.Col == 0 {
				endLine = p1.Line
			}
			return snippetExtract{
				lineStart: p0.Line + 1,
				lineEnd:   endLine,
				snippet:   strings.TrimRight(st.SelectedText(), "\r\n"),
			}
		}

		pos := st.CursorPos()
		raw := strings.ReplaceAll(tab.EditBuf.String(), "\r\n", "\n")
		lines := strings.Split(raw, "\n")
		curLine := pos.Line
		if len(lines) > 1 && lines[len(lines)-1] == "" && curLine < len(lines)-1 {
			lines = lines[:len(lines)-1]
		}
		curLine = min(max(0, curLine), len(lines)-1)
		startIdx := max(0, curLine-snippetContextPadding)
		endIdx := min(len(lines)-1, curLine+snippetContextPadding)
		return snippetExtract{
			lineStart: startIdx + 1,
			lineEnd:   endIdx + 1,
			snippet:   strings.Join(lines[startIdx:endIdx+1], "\n"),
		}
	})
	return filePath, res.lineStart, res.lineEnd, res.snippet
}
