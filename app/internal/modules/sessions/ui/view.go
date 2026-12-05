package ui

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/sessions"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func (m *Module) renderSessionsModule(c *ui.Context, p uikit.Palette) {
	m.ensureSessionAnnotationsLoaded()
	displaySessions := m.filteredDisplaySessions(m.projectFilter)

	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		// Left session list rail (354px, multi-dimensional filters + virtual list)
		ui.Column(c).Width(354).Shrink(0).FillHeight().Background(p.Rail).BorderEndWidth(1).BorderColor(p.Divider).Children(func() {
			ui.Column(c).Padding(10, 10, 8, 10).Gap(7).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, i18n.T("t_sessions_list_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					ui.Text(c, i18n.Tn("t_sessions_list_count", len(displaySessions), nil)).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.Accent)
				})
				m.renderSessionEnvFilterRow(c, p)
				ui.Row(c).Gap(4).Wrap().Children(func() {
					chips := m.sessionAgentFilterChips()
					for _, ch := range chips {
						if uikit.RenderAgentChip(c, p, "sf-"+ch.id, ch.id, ch.label, m.sessionAgentFilter == ch.id) {
							m.sessionAgentFilter = ch.id
							m.applySessionFilterLocked()
						}
					}
				})
				m.renderSessionProjectFilterRow(c, p)
				m.renderSessionUtilityBar(c, p)
				m.renderSessionBodyIndexBar(c, p)
			})

			if len(displaySessions) == 0 {
				ui.Column(c).Selectable().Grow(1).Center().Padding(20).Gap(6).Children(func() {
					if m.scanning {
						ui.Icon(c, uikit.IconRefresh).Size(24, 24).TextColor(p.Accent)
						ui.Text(c, i18n.T("t_sessions_scanning_title")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text)
						ui.Text(c, i18n.T("t_sessions_scanning_desc")).FontSize(p.FS(11)).TextColor(p.TextSecondary)
						return
					}
					ui.Icon(c, uikit.IconSessions).Size(24, 24).TextColor(p.TextMuted)
					ui.Text(c, i18n.T("t_sessions_empty_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(p.Text)
					ui.Text(c, i18n.T("t_sessions_empty_desc")).FontSize(p.FS(11)).TextColor(p.TextMuted)
				})
			} else {
				m.sessionListState.Key = func(i int) any { return displaySessions[i].Key }
				ui.List(c, &m.sessionListState, len(displaySessions), func(i int) {
					m.renderSessionListItem(c, p, displaySessions[i])
				}).Grow(1).Padding(8).Gap(6)
			}
		})

		// Right structured conversation reader
		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			m.renderSessionDetailPane(c, p)
		})
	})
}

type sessionFilterChip struct {
	id    string
	label string
}

func (m *Module) sessionAgentFilterChips() []sessionFilterChip {
	chips := []sessionFilterChip{
		{"all", i18n.T("t_sessions_filter_all_agents")},
		{"claude", "Claude"},
		{"codex", "Codex"},
		{"gemini", "Gemini"},
		{"grokbuild", "Grok"},
		{"opencode", "OpenCode"},
		{"kiro", "Kiro"},
		{"cursor", "Cursor"},
		{"antigravity", "Agy"},
	}
	coreSet := map[string]bool{
		"all": true, "claude": true, "codex": true, "gemini": true,
		"grokbuild": true, "grok": true, "opencode": true, "kiro": true,
		"cursor": true, "antigravity": true,
	}
	extraLabels := map[string]string{}
	for _, s := range m.allSessions {
		id := strings.ToLower(strings.TrimSpace(s.AgentID))
		if id == "" || coreSet[id] {
			continue
		}
		if _, exists := extraLabels[id]; !exists {
			lbl := shortAgentName(id)
			if lbl == id && strings.TrimSpace(s.AgentName) != "" {
				lbl = strings.TrimSpace(s.AgentName)
			}
			extraLabels[id] = lbl
		}
	}
	if len(extraLabels) == 0 {
		return chips
	}
	extraIDs := make([]string, 0, len(extraLabels))
	for id := range extraLabels {
		extraIDs = append(extraIDs, id)
	}
	sort.Strings(extraIDs)
	for _, id := range extraIDs {
		chips = append(chips, sessionFilterChip{id: id, label: extraLabels[id]})
	}
	return chips
}

type sessionProjectOption struct {
	dir   string
	label string
	count int
}

func (m *Module) filteredDisplaySessions(projFilter string) []sessions.SessionMeta {
	pf := strings.TrimSpace(projFilter)
	pinnedOnly := m.pinnedOnly
	hasAnyPinned := m.annotStore().PinnedCount() > 0
	if pf == "" && !pinnedOnly && !hasAnyPinned {
		return m.sessions
	}
	pinned := make([]sessions.SessionMeta, 0, len(m.sessions))
	normal := make([]sessions.SessionMeta, 0, len(m.sessions))
	for _, s := range m.sessions {
		if pf != "" && !equalPath(s.ProjectDir, pf) {
			continue
		}
		isPin := m.isSessionPinned(s.Key)
		if pinnedOnly && !isPin {
			continue
		}
		if isPin {
			pinned = append(pinned, s)
		} else {
			normal = append(normal, s)
		}
	}
	if len(pinned) == 0 {
		return normal
	}
	return append(pinned, normal...)
}

func (m *Module) renderSessionUtilityBar(c *ui.Context, p uikit.Palette) {
	pinCount := m.pinnedSessionCount()
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
		pinLbl := i18n.Tf("t_sessions_filter_pinned_only", i18n.Args{"count": pinCount})
		if uikit.RenderPillButton(c, p, "sess-pin-only", uikit.IconPin, pinLbl, m.pinnedOnly) {
			m.pinnedOnly = !m.pinnedOnly
		}
		ui.Spacer(c)
		if uikit.RenderPillButton(c, p, "sess-clean-30", uikit.IconTrash, i18n.T("t_sessions_cleanup_btn_30d"), false) && !m.cleanupBusy {
			m.previewAndConfirmOldSessionCleanup(30)
		}
		if uikit.RenderPillButton(c, p, "sess-clean-90", uikit.IconTrash, i18n.T("t_sessions_cleanup_btn_90d"), false) && !m.cleanupBusy {
			m.previewAndConfirmOldSessionCleanup(90)
		}
	})
}

func (m *Module) topSessionProjectOptions(activeFilter string) []sessionProjectOption {
	counts := map[string]int{}
	canonical := map[string]string{}
	for _, s := range m.allSessions {
		if !matchesSessionAgentFilter(s.AgentID, m.sessionAgentFilter) {
			continue
		}
		if !matchesEnvFilter(s.EnvID, m.sessionEnvFilter) {
			continue
		}
		dir := strings.TrimSpace(s.ProjectDir)
		if dir == "" {
			continue
		}
		key := strings.ToLower(strings.TrimRight(filepath.ToSlash(dir), "/"))
		counts[key]++
		if _, ok := canonical[key]; !ok {
			canonical[key] = dir
		}
	}
	if len(counts) == 0 && strings.TrimSpace(activeFilter) == "" {
		return nil
	}
	opts := make([]sessionProjectOption, 0, len(counts))
	for key, cnt := range counts {
		dir := canonical[key]
		opts = append(opts, sessionProjectOption{
			dir:   dir,
			label: sessionProjectShortName(dir),
			count: cnt,
		})
	}
	sort.Slice(opts, func(i, j int) bool {
		if opts[i].count != opts[j].count {
			return opts[i].count > opts[j].count
		}
		return strings.ToLower(opts[i].label) < strings.ToLower(opts[j].label)
	})
	if len(opts) > 8 {
		opts = opts[:8]
	}
	if af := strings.TrimSpace(activeFilter); af != "" {
		found := false
		for _, opt := range opts {
			if equalPath(opt.dir, af) {
				found = true
				break
			}
		}
		if !found {
			opts = append(opts, sessionProjectOption{
				dir:   af,
				label: sessionProjectShortName(af),
				count: 0,
			})
		}
	}
	return opts
}

func sessionProjectShortName(dir string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(dir), `/\`)
	if trimmed == "" {
		return ""
	}
	base := filepath.Base(trimmed)
	if base == "" || base == "." || base == "/" || base == `\` {
		return trimmed
	}
	return base
}

func (m *Module) renderSessionProjectFilterRow(c *ui.Context, p uikit.Palette) {
	opts := m.topSessionProjectOptions(m.projectFilter)
	if len(opts) == 0 {
		return
	}
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(5).Children(func() {
		ui.Text(c, i18n.T("t_sessions_filter_project_label")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
		ui.ScrollHorizontal(c.Key("sess-proj-scroll")).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				if uikit.RenderToggleChip(c, p, "sp-all", i18n.T("t_sessions_filter_all_projects"), m.projectFilter == "") {
					m.projectFilter = ""
				}
				for i, opt := range opts {
					optCopy := opt
					active := equalPath(m.projectFilter, optCopy.dir)
					lbl := fmt.Sprintf("%s (%d)", uikit.TruncateText(optCopy.label, 18), optCopy.count)
					if uikit.RenderToggleChip(c, p, fmt.Sprintf("sp-%d-%s", i, optCopy.label), lbl, active) {
						if active {
							m.projectFilter = ""
						} else {
							m.projectFilter = optCopy.dir
						}
						matched := m.filteredDisplaySessions(m.projectFilter)
						if len(matched) > 0 {
							found := false
							for _, ms := range matched {
								if ms.Key == m.selectedSessionKey {
									found = true
									break
								}
							}
							if !found {
								m.SelectSession(matched[0])
							}
						}
					}
				}
			})
		})
	})
}

func (m *Module) renderSessionListItem(c *ui.Context, p uikit.Palette, meta sessions.SessionMeta) {
	selected := m.selectedSessionKey == meta.Key
	ann := m.sessionAnnotationFor(meta.Key)

	btn := ui.ButtonBase(c.Key("sitem-"+meta.Key)).FillWidth().Padding(9, 10).
		Cursor(ui.CursorPointer).Label(meta.Title)
	uikit.StyleCard(btn, p, selected, btn.Hovered())

	btn.Children(func() {
		ui.Column(c).FillWidth().Gap(5).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
				uikit.RenderAgentIcon(c, p, meta.AgentID, 20)
				if ann.Pinned {
					ui.Icon(c, uikit.IconPin).Size(12, 12).TextColor(p.Warning).Shrink(0)
				}
				ui.Text(c, firstNonEmpty(meta.Title, meta.SessionID)).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
				ui.Text(c, m.formatShortTime(meta.LastActiveAt)).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).Shrink(0).SingleLine()
			})
			if meta.Summary != "" {
				ui.Text(c, uikit.TruncateText(meta.Summary, 64)).FontSize(p.FS(11)).TextColor(p.TextSecondary).SingleLine()
			}
			if len(ann.Tags) > 0 || ann.Note != "" {
				ui.Row(c).AlignItems(ui.Center).Gap(4).Wrap().Children(func() {
					for ti, tag := range ann.Tags {
						if ti >= 3 {
							break
						}
						uikit.RenderTinyTag(c, p, p.PurpleSoft, p.Purple, "#"+tag)
					}
					if ann.Note != "" {
						ui.Text(c, uikit.TruncateText(ann.Note, 36)).FontSize(p.FS(10)).TextColor(p.TextSecondary).Grow(1).SingleLine()
					}
				})
			}
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				envTag, isWSL := shortSessionEnvBadge(meta.EnvID, meta.EnvLabel)
				osFam := m.resolveEnvOSFamily(meta.EnvID, meta.EnvLabel)
				if isWSL {
					ui.Row(c).Padding(1, 5).Radius(5).Gap(4).AlignItems(ui.Center).Background(p.CyanSoft).Shrink(0).Children(func() {
						uikit.RenderOSIcon(c, p, osFam, 11, p.Cyan)
						ui.Text(c, envTag).FontSize(p.FS(9.5)).FontWeight(p.FW(600)).TextColor(p.Cyan).SingleLine()
					})
				} else {
					ui.Row(c).Padding(1, 5).Radius(5).Gap(4).AlignItems(ui.Center).Background(p.SurfaceSub).Shrink(0).Children(func() {
						uikit.RenderOSIcon(c, p, osFam, 11, p.TextMuted)
						ui.Text(c, envTag).FontSize(p.FS(9.5)).FontWeight(p.FW(500)).TextColor(p.TextMuted).SingleLine()
					})
				}
				proj := filepath.Base(strings.TrimRight(meta.ProjectDir, `/\`))
				if proj == "" || proj == "." {
					proj = meta.EnvLabel
				}
				ui.Text(c, proj).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Grow(1).SingleLine()
				if shortID := shortSessionIDTag(meta.SessionID); shortID != "" {
					ui.Text(c, "#"+shortID).FontSize(p.FS(9.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).Shrink(0).SingleLine()
				}
				if meta.TotalInputTokens+meta.TotalOutputTokens > 0 {
					ui.Text(c, i18n.Tf("t_sessions_item_tokens", i18n.Args{"tokens": uikit.FormatTokens(meta.TotalInputTokens + meta.TotalOutputTokens)})).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.Cyan).Direction(ui.LeftToRight).Shrink(0)
				}
				if meta.MessageCount > 0 {
					ui.Text(c, i18n.Tn("t_sessions_item_msg_count", meta.MessageCount, nil)).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextMuted).Shrink(0)
				}
			})
		})
	})
	if btn.Clicked() {
		m.SelectSession(meta)
	}
}

func (m *Module) renderSessionBodyIndexBar(c *ui.Context, p uikit.Palette) {
	if m.isDemo() {
		return
	}
	running := m.bodyIndexRunning.Load()
	prog := m.bodyIndexStats
	if !running && prog.Pending <= 0 {
		return
	}
	ui.Row(c).FillWidth().Padding(5, 8).Radius(7).Gap(6).AlignItems(ui.Center).
		Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
		dotCol := p.Warning
		statusText := i18n.Tf("t_sessions_body_index_progress", i18n.Args{
			"indexed": prog.Indexed,
			"total":   prog.Total,
			"pending": prog.Pending,
		})
		if running {
			dotCol = p.Accent
			statusText = i18n.Tf("t_sessions_body_index_running", i18n.Args{
				"indexed": prog.Indexed,
				"total":   prog.Total,
			})
		} else if m.bodyIndexPaused {
			statusText = i18n.Tf("t_sessions_body_index_paused", i18n.Args{
				"indexed": prog.Indexed,
				"total":   prog.Total,
			})
		}
		ui.Box(c).Size(6, 6).Radius(99).Background(dotCol).Shrink(0)
		ui.Text(c, statusText).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextSecondary).Grow(1).SingleLine()
		if prog.Sampled > 0 {
			uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_sessions_body_index_sampled", i18n.Args{"count": prog.Sampled}))
		}
		if running {
			if uikit.RenderPillButton(c, p, "sess-idx-pause", nil, i18n.T("t_sessions_body_index_pause"), false) {
				m.PauseBodyIndexing()
			}
		} else if prog.Pending > 0 {
			if uikit.RenderPillButton(c, p, "sess-idx-full", uikit.IconSearch, i18n.T("t_sessions_body_index_build_full"), false) {
				m.StartFullBodyIndexingAsync()
			}
		}
	})
}

func (m *Module) sessionCountForEnvFilter(filter string) int {
	n := 0
	for _, s := range m.allSessions {
		if !matchesSessionAgentFilter(s.AgentID, m.sessionAgentFilter) {
			continue
		}
		if matchesEnvFilter(s.EnvID, filter) {
			n++
		}
	}
	return n
}

func (m *Module) renderSessionEnvFilterRow(c *ui.Context, p uikit.Palette) {
	type envOption struct {
		id    string
		label string
		count int
		isWSL bool
	}

	opts := []envOption{
		{id: "all", label: i18n.T("t_sessions_filter_all_envs"), count: m.sessionCountForEnvFilter("all")},
		{id: "windows", label: "Windows", count: m.sessionCountForEnvFilter("windows")},
	}

	wslOrder := make([]string, 0, 4)
	wslLabels := map[string]string{}
	addWSL := func(id, label string) {
		if _, exists := wslLabels[id]; exists {
			return
		}
		wslOrder = append(wslOrder, id)
		wslLabels[id] = label
	}
	for _, env := range m.environments() {
		if env.Kind == envscan.KindWSL {
			addWSL(env.ID, shortEnvChipLabel(env))
		}
	}
	for _, s := range m.allSessions {
		if isWSLEnvID(s.EnvID) {
			lbl, _ := shortSessionEnvBadge(s.EnvID, s.EnvLabel)
			addWSL(s.EnvID, lbl)
		}
	}

	if len(wslOrder) > 0 {
		wslTotal := m.sessionCountForEnvFilter("wsl")
		if len(wslOrder) == 1 {
			id := wslOrder[0]
			opts = append(opts, envOption{
				id:    id,
				label: wslLabels[id],
				count: m.sessionCountForEnvFilter(id),
				isWSL: true,
			})
		} else {
			opts = append(opts, envOption{id: "wsl", label: i18n.T("t_sessions_filter_all_wsl"), count: wslTotal, isWSL: true})
			for _, id := range wslOrder {
				lbl := strings.TrimPrefix(wslLabels[id], "WSL · ")
				opts = append(opts, envOption{
					id:    id,
					label: lbl,
					count: m.sessionCountForEnvFilter(id),
					isWSL: true,
				})
			}
		}
	}

	sshSeen := map[string]bool{}
	addSSH := func(id, label string) {
		key := strings.ToLower(strings.TrimSpace(id))
		if key == "" || sshSeen[key] {
			return
		}
		sshSeen[key] = true
		opts = append(opts, envOption{
			id:    id,
			label: label,
			count: m.sessionCountForEnvFilter(id),
		})
	}
	for _, env := range m.environments() {
		if env.Kind == envscan.KindSSH {
			addSSH(env.ID, shortEnvChipLabel(env))
		}
	}
	if len(m.remoteEnvs) > 0 {
		keys := make([]string, 0, len(m.remoteEnvs))
		for k := range m.remoteEnvs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			env := m.remoteEnvs[k]
			addSSH(env.ID, shortEnvChipLabel(env))
		}
	}
	for _, s := range m.allSessions {
		if isSSHEnvID(s.EnvID) {
			lbl, _ := shortSessionEnvBadge(s.EnvID, s.EnvLabel)
			addSSH(s.EnvID, lbl)
		}
	}

	ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
		for _, opt := range opts {
			active := m.sessionEnvFilter == opt.id
			if opt.isWSL && len(wslOrder) == 1 && m.sessionEnvFilter == "wsl" {
				active = true
			}
			txt := fmt.Sprintf("%s (%d)", opt.label, opt.count)
			btn := ui.ButtonBase(c.Key("senv-"+opt.id)).Height(23).Padding(0, 7).Radius(99).
				AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(opt.label).Shrink(0)
			if active {
				if opt.isWSL {
					btn.Background(p.CyanSoft).Border(1, p.Cyan.Alpha(0.45))
				} else {
					btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
				}
			} else if btn.Hovered() {
				btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
			} else {
				btn.Background(p.Card).Border(1, p.Border)
			}
			fg := p.TextSecondary
			if active {
				if opt.isWSL {
					fg = p.Cyan
				} else {
					fg = p.Accent
				}
			}
			btn.Children(func() {
				if opt.id == "all" {
					ui.Icon(c, uikit.IconGlobe).Size(11, 11).TextColor(fg).Shrink(0)
				} else {
					uikit.RenderOSIcon(c, p, m.resolveEnvOSFamily(opt.id, opt.label), 11.5, fg)
				}
				ui.Text(c, txt).FontSize(p.FS(10.5)).FontWeight(p.FW(500)).FontFeatures("tnum").TextColor(fg).SingleLine()
			})
			if btn.Clicked() {
				m.sessionEnvFilter = opt.id
				m.applySessionFilterLocked()
			}
		}
	})
}

func (m *Module) renderSessionDetailPane(c *ui.Context, p uikit.Palette) {
	if m.sessionLoading {
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Text(c, i18n.T("t_sessions_detail_loading")).FontSize(p.FS(13)).TextColor(p.TextSecondary)
		})
		return
	}
	if m.sessionDetail == nil {
		ui.Column(c).Selectable().Grow(1).Center().Gap(8).Children(func() {
			ui.Icon(c, uikit.IconSessions).Size(32, 32).TextColor(p.TextMuted)
			ui.Text(c, i18n.T("t_sessions_detail_empty_title")).FontSize(p.FS(14)).FontWeight(p.FW(600)).TextColor(p.Text)
			ui.Text(c, i18n.T("t_sessions_detail_empty_desc")).FontSize(p.FS(12)).TextColor(p.TextMuted)
		})
		return
	}

	detail := m.sessionDetail
	meta := detail.Meta
	ann := m.sessionAnnotationFor(meta.Key)
	targetEnv := m.envForSessionMeta(meta)
	resumeCmd := effectiveResumeCommand(meta, targetEnv)

	ui.Column(c).Selectable().Padding(12, 16, 10, 16).Gap(8).Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			uikit.RenderAgentIcon(c, p, meta.AgentID, 24)
			tintBg, tintFg, _ := p.AgentTint(meta.AgentID)
			uikit.RenderBadge(c, p, tintBg, tintFg, firstNonEmpty(meta.AgentName, meta.AgentID))
			ui.Row(c).Padding(2, 7).Radius(99).Gap(5).AlignItems(ui.Center).Background(p.SurfaceSub).Shrink(0).Children(func() {
				uikit.RenderOSIcon(c, p, m.resolveEnvOSFamily(meta.EnvID, meta.EnvLabel), 11.5, p.TextSecondary)
				ui.Text(c, firstNonEmpty(meta.EnvLabel, meta.EnvID)).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).SingleLine()
			})
			if meta.Model != "" {
				uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, meta.Model)
			}
			ui.Spacer(c)
			if resumeCmd != "" {
				primaryLabel := i18n.T("t_sessions_action_resume_embedded")
				if !m.cfg().PreferEmbeddedTerminal() {
					primaryLabel = i18n.T("t_sessions_action_resume_external")
				}
				if uikit.RenderPrimaryAction(c, p, "sess-resume", uikit.IconTerminal, primaryLabel) {
					metaCopy := meta
					metaCopy.ResumeCommand = resumeCmd
					m.resumeSessionInTerminal(metaCopy, false)
				}
				if uikit.RenderIconButton(c, p, "sess-resume-wt", uikit.IconExternalLink, i18n.T("t_sessions_action_resume_wt_tip"), false) {
					metaCopy := meta
					metaCopy.ResumeCommand = resumeCmd
					m.resumeSessionInTerminal(metaCopy, true)
				}
			}
			if uikit.RenderPillButton(c, p, "sess-handoff", uikit.IconSwitch, i18n.T("t_sessions_action_handoff"), false) {
				m.HandoffToChat(detail)
			}
			if uikit.RenderPillButton(c, p, "sess-extract-rs", uikit.IconSparkle, i18n.T("t_sessions_action_extract_rs"), false) {
				m.ExtractRuleSkillToChat(detail)
			}
			pinLbl := i18n.T("t_sessions_action_pin")
			if ann.Pinned {
				pinLbl = i18n.T("t_sessions_action_pinned")
			}
			if uikit.RenderPillButton(c, p, "sess-pin", uikit.IconPin, pinLbl, ann.Pinned) {
				m.TogglePinSession(meta.Key)
			}
			hasAnnot := ann.Note != "" || len(ann.Tags) > 0
			if uikit.RenderPillButton(c, p, "sess-note-btn", uikit.IconTag, i18n.T("t_sessions_action_note"), m.noteEditingKey == meta.Key || hasAnnot) {
				m.openSessionNoteEditor(meta.Key)
			}
			if uikit.RenderPillButton(c, p, "sess-export", uikit.IconDownload, i18n.T("t_sessions_action_export_md"), false) {
				m.exportSessionMarkdown(*detail)
			}
			if uikit.RenderPillButton(c, p, "sess-export-json", uikit.IconDownload, i18n.T("t_sessions_action_export_json"), false) {
				m.exportSessionJSON(*detail)
			}
			if uikit.RenderIconButton(c, p, "sess-loc", uikit.IconFolder, i18n.T("t_sessions_action_reveal_source_tip"), false) {
				_ = registry.OpenInExplorer(meta.SourcePath)
			}
			if uikit.RenderIconButton(c, p, "sess-del", uikit.IconTrash, i18n.T("t_sessions_action_delete_tip"), false) {
				metaCopy := meta
				m.confirm(host.ConfirmSpec{
					Title: i18n.T("t_sessions_confirm_delete_title"),
					Message: i18n.Tf("t_sessions_confirm_delete_msg", i18n.Args{
						"title": firstNonEmpty(meta.Title, meta.SessionID),
						"file":  filepath.Base(meta.SourcePath),
					}),
					ConfirmLabel: i18n.T("t_sessions_confirm_delete_ok"),
					Danger:       true,
					OnConfirm: func() {
						m.deleteSessionAsync(metaCopy)
					},
				})
			}
		})

		ui.Text(c, firstNonEmpty(meta.Title, meta.SessionID)).FontSize(p.FS(15)).FontWeight(p.FW(700)).TextColor(p.Text)

		if m.noteEditingKey == meta.Key {
			ui.Column(c.Key("sess-note-editor")).FillWidth().Padding(9, 11).Gap(7).Radius(8).
				Background(p.SurfaceSub).Border(1, p.AccentBorder).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, i18n.T("t_sessions_annot_note_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Width(64).Shrink(0)
					ui.Row(c).Grow(1).MinWidth(0).Height(28).Padding(0, 8).Radius(6).
						Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
						ui.TextInputBase(c.Key("sess-note-inp"), &m.noteDraft).
							Grow(1).MinWidth(0).FontSize(p.FS(11.5)).TextColor(p.Text).
							Placeholder(i18n.T("t_sessions_annot_note_placeholder")).
							Label(i18n.T("t_sessions_annot_note_label"))
					})
				})
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, i18n.T("t_sessions_annot_tags_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Width(64).Shrink(0)
					ui.Row(c).Grow(1).MinWidth(0).Height(28).Padding(0, 8).Radius(6).
						Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
						ui.TextInputBase(c.Key("sess-tags-inp"), &m.tagsDraft).
							Grow(1).MinWidth(0).FontSize(p.FS(11.5)).TextColor(p.Text).
							Placeholder(i18n.T("t_sessions_annot_tags_placeholder")).
							Label(i18n.T("t_sessions_annot_tags_label"))
					})
					if uikit.RenderPillButton(c, p, "sess-note-cancel", nil, i18n.T("t_modals_action_cancel"), false) {
						m.noteEditingKey = ""
					}
					if uikit.RenderPrimaryAction(c, p, "sess-note-save", uikit.IconCheck, i18n.T("t_sessions_annot_save_btn")) {
						m.commitSessionNoteEditor(meta.Key)
					}
				})
			})
		} else if ann.Note != "" || len(ann.Tags) > 0 {
			ui.Row(c).FillWidth().Padding(6, 10).Gap(6).Radius(7).AlignItems(ui.Center).Wrap().
				Background(p.PurpleSoft.Alpha(0.45)).Border(1, p.Purple.Alpha(0.25)).Children(func() {
				ui.Icon(c, uikit.IconTag).Size(12, 12).TextColor(p.Purple).Shrink(0)
				for _, tag := range ann.Tags {
					uikit.RenderTinyTag(c, p, p.PurpleSoft, p.Purple, "#"+tag)
				}
				if ann.Note != "" {
					ui.Text(c, ann.Note).FontSize(p.FS(11.5)).TextColor(p.Text).Grow(1)
				} else {
					ui.Spacer(c)
				}
				if uikit.RenderPillButton(c, p, "sess-note-edit", uikit.IconEdit, i18n.T("t_sessions_annot_edit_btn"), false) {
					m.openSessionNoteEditor(meta.Key)
				}
			})
		}

		if meta.SessionID != "" || resumeCmd != "" {
			ui.Column(c).Gap(5).Padding(8, 10).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
				if meta.SessionID != "" {
					ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
						ui.Text(c, i18n.T("t_sessions_meta_session_id")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Width(m.kvLabelWidth(56, 86)).Shrink(0)
						ui.Text(c, meta.SessionID).FontSize(p.FS(11.5)).FontWeight(p.MonoFW(600)).Font(p.Mono()).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
						uikit.RenderCopyPillButton(c, p, "sess-id-"+meta.Key, i18n.T("t_sessions_action_copy_id"), i18n.T("t_sessions_meta_session_id"), meta.SessionID, m.copyToClipboard)
					})
				}
				if resumeCmd != "" {
					ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
						ui.Text(c, i18n.T("t_sessions_meta_resume_cmd")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Width(m.kvLabelWidth(56, 86)).Shrink(0)
						ui.Text(c, resumeCmd).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Accent).Direction(ui.LeftToRight).Grow(1).SingleLine()
						uikit.RenderCopyPillButton(c, p, "sess-cmd-"+meta.Key, i18n.T("t_sessions_action_copy_cmd"), i18n.T("t_sessions_meta_resume_cmd"), resumeCmd, m.copyToClipboard)
					})
				}
			})
		}

		ui.Row(c).Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
			if meta.ProjectDir != "" {
				ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
					ui.Text(c, i18n.T("t_sessions_meta_dir_prefix")).FontSize(p.FS(11)).TextColor(p.TextSecondary)
					ui.Text(c, meta.ProjectDir).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight)
					uikit.RenderCopyIconButton(c, p, "sess-cwd-"+meta.Key, i18n.T("t_sessions_copy_project_dir"), meta.ProjectDir, m.copyToClipboard)
				})
			}
			ui.Text(c, i18n.Tf("t_sessions_meta_last_active", i18n.Args{"time": m.formatDateTimeMillisWithTZ(meta.LastActiveAt)})).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted)
			if meta.TotalInputTokens > 0 || meta.TotalOutputTokens > 0 {
				ui.Text(c, i18n.Tf("t_sessions_meta_tokens_io", i18n.Args{
					"in":  uikit.FormatTokens(meta.TotalInputTokens),
					"out": uikit.FormatTokens(meta.TotalOutputTokens),
				})).FontSize(p.FS(11)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Cyan)
			}
			ui.Spacer(c)
			if uikit.RenderToggleChip(c, p, "sess-injected", i18n.T("t_sessions_action_show_injected"), m.showInjectedMsgs) {
				m.showInjectedMsgs = !m.showInjectedMsgs
			}
		})

		if len(detail.Turns) > 1 {
			outlineLbl := i18n.Tf("t_sessions_outline_count", i18n.Args{"count": len(detail.Turns)})
			jumpToTurn := func(rawMsgIdx int) {
				m.detailSearch = ""
				target := visibleMessageIndexForRaw(detail.Messages, m.showInjectedMsgs, rawMsgIdx)
				m.messageListState.ScrollTo(target, ui.Start)
			}
			if m.outlineExpanded {
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, outlineLbl).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "turn-collapse", uikit.IconArrowUp, i18n.T("t_sessions_outline_collapse"), true) {
							m.outlineExpanded = false
						}
					})
					ui.Scroll(c.Key("sess-turns-v-" + meta.Key)).FillWidth().MaxHeight(128).Children(func() {
						ui.Row(c).Gap(5).Wrap().Children(func() {
							for i, turn := range detail.Turns {
								label := fmt.Sprintf("T%d %s", i+1, uikit.TruncateText(turn.Title, 18))
								if uikit.RenderToggleChip(c, p, fmt.Sprintf("turn-%d", i), label, false) {
									jumpToTurn(turn.MessageIndex)
								}
							}
						})
					})
				})
			} else {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, outlineLbl).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
					ui.ScrollHorizontal(c.Key("sess-turns-h-" + meta.Key)).Grow(1).MinWidth(0).Children(func() {
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							for i, turn := range detail.Turns {
								label := fmt.Sprintf("T%d %s", i+1, uikit.TruncateText(turn.Title, 18))
								if uikit.RenderToggleChip(c, p, fmt.Sprintf("turn-%d", i), label, false) {
									jumpToTurn(turn.MessageIndex)
								}
							}
						})
					})
					if len(detail.Turns) > 6 {
						if uikit.RenderPillButton(c, p, "turn-expand", uikit.IconChevronDown, i18n.Tf("t_sessions_outline_expand", i18n.Args{"count": len(detail.Turns)}), false) {
							m.outlineExpanded = true
						}
					}
				})
			}
		}
	})

	baseVisible := make([]sessions.SessionMessage, 0, len(detail.Messages))
	for _, msg := range detail.Messages {
		if msg.Injected && !m.showInjectedMsgs {
			continue
		}
		baseVisible = append(baseVisible, msg)
	}

	detailQuery := strings.ToLower(strings.TrimSpace(m.detailSearch))
	visibleMsgs := baseVisible
	if detailQuery != "" {
		visibleMsgs = make([]sessions.SessionMessage, 0, len(baseVisible))
		for _, msg := range baseVisible {
			if matchesSessionMessageQuery(msg, detailQuery) {
				visibleMsgs = append(visibleMsgs, msg)
			}
		}
	}

	ui.Row(c).FillWidth().Padding(7, 16).Gap(8).AlignItems(ui.Center).
		Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Height(28).Padding(0, 9).Radius(7).
			Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Icon(c, uikit.IconSearch).Size(12.5, 12.5).TextColor(p.TextMuted).Shrink(0)
			ui.TextInputBase(c.Key("sess-in-search"), &m.detailSearch).
				Grow(1).MinWidth(0).FontSize(p.FS(11.5)).TextColor(p.Text).
				Placeholder(i18n.T("t_sessions_in_search_placeholder")).
				Label(i18n.T("t_sessions_in_search_placeholder"))
		})
		if detailQuery != "" {
			bg, fg := p.AccentSoft, p.Accent
			if len(visibleMsgs) == 0 {
				bg, fg = p.WarningSoft, p.Warning
			}
			uikit.RenderBadge(c, p, bg, fg, i18n.Tf("t_sessions_in_search_matches", i18n.Args{
				"matched": len(visibleMsgs),
				"total":   len(baseVisible),
			}))
			if uikit.RenderPillButton(c, p, "sess-in-search-clear", uikit.IconClose, i18n.T("t_sessions_in_search_clear"), false) {
				m.detailSearch = ""
			}
		}
	})

	if len(visibleMsgs) == 0 {
		ui.Column(c).Grow(1).Center().Children(func() {
			emptyKey := "t_sessions_detail_no_messages"
			if detailQuery != "" {
				emptyKey = "t_sessions_in_search_empty"
			}
			ui.Text(c, i18n.T(emptyKey)).FontSize(p.FS(13)).TextColor(p.TextMuted)
		})
		return
	}

	m.messageListState.Key = func(i int) any { return fmt.Sprintf("%s-%d-%s", meta.Key, i, detailQuery) }
	ui.List(c, &m.messageListState, len(visibleMsgs), func(i int) {
		m.renderSessionMessageCard(c, p, meta.Key, i, visibleMsgs[i], detailQuery != "")
	}).Grow(1).Padding(14, 18).Gap(12)
}

func (m *Module) renderSessionMessageCard(c *ui.Context, p uikit.Palette, sessKey string, idx int, msg sessions.SessionMessage, searchHighlighted bool) {
	isUser := msg.Role == "user"
	cardBg := p.Card
	borderCol := p.Border
	roleLabel := i18n.T("t_sessions_role_assistant")
	roleCol := p.Accent
	switch msg.Role {
	case "user":
		cardBg = p.CardSelected
		borderCol = p.AccentBorder
		roleLabel = i18n.T("t_sessions_role_user")
		roleCol = p.Accent
	case "tool":
		cardBg = p.SurfaceSub
		roleLabel = i18n.T("t_sessions_role_tool")
		roleCol = p.Cyan
	case "system":
		cardBg = p.SurfaceSub
		roleLabel = i18n.T("t_sessions_role_system")
		roleCol = p.Warning
	}
	if searchHighlighted {
		borderCol = p.Warning
	}

	ui.Column(c.Key(fmt.Sprintf("msg-%s-%d", sessKey, idx))).Selectable().FillWidth().Padding(12, 14).Gap(8).
		Radius(11).Background(cardBg).Border(1, borderCol).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, roleLabel).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(roleCol).SingleLine()
			if searchHighlighted {
				uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_sessions_in_search_badge_match"))
			}
			if msg.TurnID != "" {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, msg.TurnID)
			}
			if msg.Injected {
				uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_sessions_badge_injected"))
			}
			if msg.Meta != nil && msg.Meta.Model != "" {
				ui.Text(c, msg.Meta.Model).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
			}
			ui.Spacer(c)
			if msg.Timestamp > 0 {
				ui.Text(c, m.formatDateTimeMillis(msg.Timestamp)).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
			}
		})

		if len(msg.Blocks) == 0 && strings.TrimSpace(msg.PlainText) != "" {
			if isUser {
				ui.Text(c, msg.PlainText).Selectable().FontSize(p.FS(13)).TextColor(p.Text)
			} else {
				markdown.View(c, msg.PlainText, nil)
			}
		} else {
			for bi, blk := range msg.Blocks {
				blkKey := fmt.Sprintf("%s-%d-%d", sessKey, idx, bi)
				m.renderSessionBlock(c, p, blkKey, isUser, blk)
			}
		}

		if msg.Meta != nil && (msg.Meta.InputTokens > 0 || msg.Meta.OutputTokens > 0) {
			ui.Row(c).Gap(10).Padding(4, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(p.Divider).Wrap().Children(func() {
				ui.Text(c, i18n.Tf("t_sessions_usage_in_out", i18n.Args{
					"in":  uikit.FormatTokens(msg.Meta.InputTokens),
					"out": uikit.FormatTokens(msg.Meta.OutputTokens),
				})).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.Cyan)
				if msg.Meta.CacheReadTokens > 0 {
					ui.Text(c, i18n.Tf("t_sessions_usage_cache", i18n.Args{"count": uikit.FormatTokens(msg.Meta.CacheReadTokens)})).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.Success)
				}
				if msg.Meta.ReasoningTokens > 0 {
					ui.Text(c, i18n.Tf("t_sessions_usage_think", i18n.Args{"count": uikit.FormatTokens(msg.Meta.ReasoningTokens)})).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.Purple)
				}
				if msg.Meta.CostUSD > 0 {
					ui.Textf(c, "$%.4f", msg.Meta.CostUSD).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Success).Direction(ui.LeftToRight)
				}
				if msg.Meta.StopReason != "" {
					ui.Spacer(c)
					ui.Text(c, msg.Meta.StopReason).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Direction(ui.LeftToRight)
				}
			})
		}
	})
}

func (m *Module) renderSessionBlock(c *ui.Context, p uikit.Palette, key string, isUser bool, blk sessions.SessionBlock) {
	switch blk.Type {
	case sessions.BlockText:
		if isUser {
			ui.Text(c, blk.Text).Selectable().FontSize(p.FS(13)).TextColor(p.Text)
		} else {
			markdown.View(c, blk.Text, nil)
		}

	case sessions.BlockThinking:
		expanded := m.expandedBlocks[key]
		ui.Column(c).Selectable().FillWidth().Padding(8, 10).Gap(6).Radius(8).
			Background(p.PurpleSoft).Border(1, p.Purple.Alpha(0.28)).Children(func() {
			hdr := ui.ButtonBase(c.Key("thk-" + key)).FillWidth().AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer).Label(i18n.T("t_sessions_block_toggle_thinking_aria"))
			hdr.Children(func() {
				chev := uikit.IconChevronRight
				if expanded {
					chev = uikit.IconChevronDown
				}
				ui.Icon(c, chev).Size(12.5, 12.5).TextColor(p.Purple).Shrink(0)
				title := i18n.T("t_sessions_block_thinking")
				if blk.Redacted {
					title = i18n.T("t_sessions_block_thinking_redacted")
				} else if blk.Summary != "" {
					title = i18n.Tf("t_sessions_block_thinking_summary", i18n.Args{"summary": blk.Summary})
				}
				ui.Text(c, title).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Purple).Grow(1).SingleLine()
			})
			if hdr.Clicked() && !blk.Redacted {
				m.expandedBlocks[key] = !expanded
			}
			if expanded && blk.Text != "" {
				ui.Text(c, blk.Text).Selectable().FontSize(p.FS(12)).TextColor(p.TextSecondary)
			}
		})

	case sessions.BlockToolCall, sessions.BlockToolResult, sessions.BlockDiff:
		expanded := m.expandedBlocks[key]
		kindLabel := strings.ToUpper(string(blk.ToolKind))
		if kindLabel == "" {
			if blk.Type == sessions.BlockDiff || blk.Diff != nil {
				kindLabel = "DIFF"
			} else {
				kindLabel = "TOOL"
			}
		}
		ui.Column(c).Selectable().FillWidth().Padding(8, 10).Gap(6).Radius(8).
			Background(p.CodeBg).Border(1, p.Border).Children(func() {
			hdr := ui.ButtonBase(c.Key("tc-" + key)).FillWidth().AlignItems(ui.Center).Gap(7).Cursor(ui.CursorPointer).Label(i18n.T("t_sessions_block_tool_call_aria"))
			hdr.Children(func() {
				chev := uikit.IconChevronRight
				if expanded {
					chev = uikit.IconChevronDown
				}
				ui.Icon(c, chev).Size(11.5, 11.5).TextColor(p.TextMuted).Shrink(0)
				uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, kindLabel)
				title := firstNonEmpty(blk.Title, blk.ToolName, i18n.T("t_sessions_block_tool_output_default"))
				titleEl := ui.Text(c, title).FontSize(p.FS(12)).FontWeight(p.MonoFW(600)).Font(p.Mono()).TextColor(p.Text).Grow(1).SingleLine()
				if blk.Title != "" || blk.ToolName != "" {
					titleEl.Direction(ui.LeftToRight)
				}
				if blk.Diff != nil {
					ui.Textf(c, "+%d", blk.Diff.Added).FontSize(p.FS(11)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Success).Direction(ui.LeftToRight).Shrink(0)
					ui.Textf(c, "-%d", blk.Diff.Removed).FontSize(p.FS(11)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Danger).Direction(ui.LeftToRight).Shrink(0)
				}
				if blk.DurationMs > 0 {
					ui.Textf(c, "%dms", blk.DurationMs).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.Cyan).Direction(ui.LeftToRight).Shrink(0)
				}
				if blk.Status == "error" {
					uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.T("t_sessions_block_error_badge"))
				}
			})
			if hdr.Clicked() {
				m.expandedBlocks[key] = !expanded
			}
			if expanded {
				if blk.Detail != "" {
					ui.Text(c, blk.Detail).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
				}
				if blk.Diff != nil && (blk.Diff.FilePath != "" || strings.TrimSpace(blk.Diff.Preview) != "") {
					m.renderSessionDiffBlock(c, p, key, blk.Diff)
				}
				if blk.InputPreview != "" {
					ui.Text(c, i18n.Tf("t_sessions_block_input_preview", i18n.Args{"content": blk.InputPreview})).Selectable().FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight)
				}
				if blk.OutputPreview != "" {
					ui.Text(c, i18n.Tf("t_sessions_block_output_preview", i18n.Args{"content": blk.OutputPreview})).Selectable().FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight)
				}
			}
		})

	default:
		if blk.Text != "" {
			ui.Text(c, blk.Text).Selectable().FontSize(p.FS(12)).TextColor(p.TextMuted)
		}
	}
}

func (m *Module) renderSessionDiffBlock(c *ui.Context, p uikit.Palette, key string, diff *sessions.DiffSummary) {
	if diff == nil {
		return
	}
	ui.Column(c.Key("sdiff-"+key)).Selectable().FillWidth().Padding(8, 10).Gap(5).Radius(7).
		Background(p.Canvas).Border(1, p.Border).Children(func() {
		if strings.TrimSpace(diff.FilePath) != "" {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Icon(c, uikit.IconFile).Size(12, 12).TextColor(p.Cyan).Shrink(0)
				ui.Text(c, diff.FilePath).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoFW(600)).
					TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
				uikit.RenderCopyIconButton(c, p, "sdiff-path-"+key, i18n.T("t_sessions_diff_file_label"), diff.FilePath, m.copyToClipboard)
			})
		}
		if strings.TrimSpace(diff.Preview) == "" {
			return
		}
		lines := strings.Split(strings.ReplaceAll(diff.Preview, "\r\n", "\n"), "\n")
		const maxLines = 180
		truncated := 0
		if len(lines) > maxLines {
			truncated = len(lines) - maxLines
			lines = lines[:maxLines]
		}
		ui.Column(c).FillWidth().Padding(5, 6).Gap(1).Radius(6).Background(p.CodeBg).Direction(ui.LeftToRight).Children(func() {
			for _, ln := range lines {
				bg := ui.Transparent
				fg := p.TextSecondary
				switch {
				case strings.HasPrefix(ln, "+++") || strings.HasPrefix(ln, "---") || strings.HasPrefix(ln, "@@"):
					bg = p.CyanSoft.Alpha(0.5)
					fg = p.Cyan
				case strings.HasPrefix(ln, "+"):
					bg = p.SuccessSoft
					fg = p.Success
				case strings.HasPrefix(ln, "-"):
					bg = p.DangerSoft
					fg = p.Danger
				}
				row := ui.Box(c).FillWidth().Padding(1, 5).Radius(3)
				if bg != ui.Transparent {
					row.Background(bg)
				}
				row.Children(func() {
					ui.Text(c, ln).Selectable().Font(p.Mono()).FontWeight(p.MonoWeight()).
						FontSize(p.FS(11)).TextColor(fg).Direction(ui.LeftToRight)
				})
			}
			if truncated > 0 {
				ui.Text(c, i18n.Tf("t_sessions_diff_truncated", i18n.Args{"count": truncated})).
					FontSize(p.FS(10.5)).TextColor(p.TextMuted).Padding(4, 5, 0, 5)
			}
		})
	})
}

func shortSessionIDTag(id string) string {
	s := strings.TrimSpace(id)
	if s == "" {
		return ""
	}
	if len(s) <= 8 {
		return s
	}
	return s[:8]
}

func (m *Module) envForSessionMeta(meta sessions.SessionMeta) envscan.Environment {
	for _, env := range m.environments() {
		if env.ID == meta.EnvID {
			return env
		}
	}
	if env, ok := m.remoteEnvs[strings.ToLower(strings.TrimSpace(meta.EnvID))]; ok && env.ID != "" {
		return env
	}
	if isWSLEnvID(meta.EnvID) {
		return envscan.Environment{ID: meta.EnvID, Label: meta.EnvLabel, Kind: envscan.KindWSL}
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(meta.EnvID)), "ssh:") {
		return envscan.Environment{ID: meta.EnvID, Label: meta.EnvLabel, Kind: envscan.KindSSH}
	}
	return envscan.Environment{ID: meta.EnvID, Label: meta.EnvLabel, Kind: envscan.KindWindows}
}

func visibleMessageIndexForRaw(msgs []sessions.SessionMessage, showInjected bool, rawIdx int) int {
	if len(msgs) == 0 {
		return 0
	}
	if showInjected {
		if rawIdx < 0 {
			return 0
		}
		if rawIdx >= len(msgs) {
			return len(msgs) - 1
		}
		return rawIdx
	}
	vis := 0
	lastVis := 0
	for i, msg := range msgs {
		if msg.Injected {
			continue
		}
		if i >= rawIdx {
			return vis
		}
		lastVis = vis
		vis++
	}
	return lastVis
}
