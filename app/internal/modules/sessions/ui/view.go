package ui

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/sessions"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

type sessionViewMemoKey struct {
	sessionsRev      uint64
	allCount         int
	searchResultsRev uint64
	filteredCount    int
	annotRev         uint64
	pinnedCount      int
	envFilter        string
	agentFilter      string
	projectFilter    string
	pinnedOnly       bool
	searchQuery      string
	locale           string
	privacyMask      bool
	envListCount     int
	remoteEnvCount   int
}

type sessionEnvOption struct {
	id    string
	label string
	count int
	isWSL bool
}

type sessionViewDerived struct {
	displaySessions   []sessions.SessionMeta
	visibleKeys       []string
	envOptions        []sessionEnvOption
	wslCount          int
	agentFilterChips  []sessionFilterChip
	topProjectOptions []sessionProjectOption
}

type detailTimelineMemoKey struct {
	sessionKey        string
	detailPtr         *sessions.SessionDetail
	msgCount          int
	viewMode          sessions.ReaderViewMode
	showInjectedMsgs  bool
	detailSearch      string
	expandedGroupsRev uint64
}

type markdownOptsMemoKey struct {
	dark           bool
	presetID       string
	fontScale      float32
	fontWeight     int
	monoFont       string
	monoFontWeight int
	locale         string
}

type sessionListRowItem struct {
	meta          sessions.SessionMeta
	selected      bool
	checked       bool
	pinned        bool
	note          string
	tagsKey       string
	timeZone      string
	relTimeBucket uint64
	privacyMask   bool
	locale        string
}

type sessionMsgRowItem struct {
	rowKey            string
	sessKey           string
	row               sessions.ReaderRow
	searchHighlighted bool
	timeZone          string
	relTimeBucket     uint64
	locale            string
}

func (m *Module) syncHostQuery() {
	if m.host != nil {
		curQ := m.host.Query()
		if curQ != m.lastQuery {
			m.lastQuery = curQ
			m.applySessionFilterCoreLocked(false)
		}
	}
}

func (m *Module) derivedViewState() sessionViewDerived {
	m.syncHostQuery()
	searchQuery := ""
	if m.host != nil && m.host.ActiveModule() == host.ModuleSessions {
		searchQuery = m.host.Query()
	}
	envs := m.environments()
	key := sessionViewMemoKey{
		sessionsRev:      m.sessionsRev.Load(),
		allCount:         len(m.allSessions),
		searchResultsRev: m.searchResultsRev,
		filteredCount:    len(m.sessions),
		annotRev:         m.annotRev.Load(),
		pinnedCount:      m.annotStore().PinnedCount(),
		envFilter:        m.sessionEnvFilter,
		agentFilter:      m.sessionAgentFilter,
		projectFilter:    strings.TrimSpace(m.projectFilter),
		pinnedOnly:       m.pinnedOnly,
		searchQuery:      searchQuery,
		locale:           m.effectiveLocale(),
		privacyMask:      m.privacyMask(),
		envListCount:     len(envs),
		remoteEnvCount:   len(m.remoteEnvs),
	}
	return m.viewMemo.Get(key, func() sessionViewDerived {
		return m.computeViewDerived(envs)
	})
}

func (m *Module) computeViewDerived(envs []envscan.Environment) sessionViewDerived {
	// Single pass over m.allSessions for env counts, WSL/SSH discovery, extra agent chips, and top project options.
	coreAgents := map[string]bool{
		"all": true, "claude": true, "codex": true, "gemini": true,
		"grokbuild": true, "grok": true, "opencode": true, "kiro": true,
		"cursor": true, "antigravity": true,
	}
	extraAgentLabels := map[string]string{}

	wslOrder := make([]string, 0, 4)
	wslLabels := map[string]string{}
	addWSL := func(id, label string) {
		if _, exists := wslLabels[id]; exists {
			return
		}
		wslOrder = append(wslOrder, id)
		wslLabels[id] = label
	}
	sshOrder := make([]string, 0, 4)
	sshSeen := map[string]bool{}
	sshLabels := map[string]string{}
	addSSH := func(id, label string) {
		key := strings.ToLower(strings.TrimSpace(id))
		if key == "" || sshSeen[key] {
			return
		}
		sshSeen[key] = true
		sshOrder = append(sshOrder, id)
		sshLabels[id] = label
	}
	for _, env := range envs {
		if env.Kind == envscan.KindWSL {
			addWSL(env.ID, shortEnvChipLabel(env))
		} else if env.Kind == envscan.KindSSH {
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

	var (
		allEnvCount int
		winEnvCount int
		wslEnvCount int
		countByEnv  = map[string]int{}
		projCounts  = map[string]int{}
		projCanon   = map[string]string{}
	)

	for _, s := range m.allSessions {
		aid := strings.ToLower(strings.TrimSpace(s.AgentID))
		if aid != "" && !coreAgents[aid] {
			if _, exists := extraAgentLabels[aid]; !exists {
				lbl := shortAgentName(aid)
				if lbl == aid && strings.TrimSpace(s.AgentName) != "" {
					lbl = strings.TrimSpace(s.AgentName)
				}
				extraAgentLabels[aid] = lbl
			}
		}

		envLower := strings.ToLower(strings.TrimSpace(s.EnvID))
		isWSL := strings.HasPrefix(envLower, "wsl:")
		isSSH := strings.HasPrefix(envLower, "ssh:")
		if isWSL {
			if _, exists := wslLabels[s.EnvID]; !exists {
				lbl, _ := shortSessionEnvBadge(s.EnvID, s.EnvLabel)
				addWSL(s.EnvID, lbl)
			}
		} else if isSSH {
			if !sshSeen[envLower] {
				lbl, _ := shortSessionEnvBadge(s.EnvID, m.maskEnvLabel(s.EnvLabel))
				addSSH(s.EnvID, lbl)
			}
		}

		if matchesSessionAgentFilter(s.AgentID, m.sessionAgentFilter) {
			allEnvCount++
			if envLower == "windows" || (!isWSL && !isSSH) {
				winEnvCount++
			}
			if isWSL {
				wslEnvCount++
			}
			if envLower != "" {
				countByEnv[envLower]++
			}
			if matchesEnvFilter(s.EnvID, m.sessionEnvFilter) {
				if dir := strings.TrimSpace(s.ProjectDir); dir != "" {
					pk := strings.ToLower(strings.TrimRight(filepath.ToSlash(dir), "/"))
					projCounts[pk]++
					if _, ok := projCanon[pk]; !ok {
						projCanon[pk] = dir
					}
				}
			}
		}
	}

	// Build env filter options
	envOpts := make([]sessionEnvOption, 0, 2+len(wslOrder)+len(sshOrder)+1)
	envOpts = append(envOpts,
		sessionEnvOption{id: "all", label: i18n.T("t_sessions_filter_all_envs"), count: allEnvCount},
		sessionEnvOption{id: "windows", label: "Windows", count: winEnvCount},
	)
	if len(wslOrder) == 1 {
		id := wslOrder[0]
		envOpts = append(envOpts, sessionEnvOption{
			id:    id,
			label: wslLabels[id],
			count: countByEnv[strings.ToLower(strings.TrimSpace(id))],
			isWSL: true,
		})
	} else if len(wslOrder) > 1 {
		envOpts = append(envOpts, sessionEnvOption{id: "wsl", label: i18n.T("t_sessions_filter_all_wsl"), count: wslEnvCount, isWSL: true})
		for _, id := range wslOrder {
			lbl := strings.TrimPrefix(wslLabels[id], "WSL · ")
			envOpts = append(envOpts, sessionEnvOption{
				id:    id,
				label: lbl,
				count: countByEnv[strings.ToLower(strings.TrimSpace(id))],
				isWSL: true,
			})
		}
	}
	for _, id := range sshOrder {
		envOpts = append(envOpts, sessionEnvOption{
			id:    id,
			label: sshLabels[id],
			count: countByEnv[strings.ToLower(strings.TrimSpace(id))],
		})
	}

	// Build agent filter chips
	agentChips := []sessionFilterChip{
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
	if len(extraAgentLabels) > 0 {
		extraIDs := make([]string, 0, len(extraAgentLabels))
		for id := range extraAgentLabels {
			extraIDs = append(extraIDs, id)
		}
		sort.Strings(extraIDs)
		for _, id := range extraIDs {
			agentChips = append(agentChips, sessionFilterChip{id: id, label: extraAgentLabels[id]})
		}
	}

	// Build top project filter options
	var projOpts []sessionProjectOption
	activeProj := strings.TrimSpace(m.projectFilter)
	if len(projCounts) > 0 || activeProj != "" {
		projOpts = make([]sessionProjectOption, 0, len(projCounts)+1)
		for pk, cnt := range projCounts {
			dir := projCanon[pk]
			projOpts = append(projOpts, sessionProjectOption{
				dir:   dir,
				label: sessionProjectShortName(dir),
				count: cnt,
			})
		}
		sort.Slice(projOpts, func(i, j int) bool {
			if projOpts[i].count != projOpts[j].count {
				return projOpts[i].count > projOpts[j].count
			}
			return strings.ToLower(projOpts[i].label) < strings.ToLower(projOpts[j].label)
		})
		if len(projOpts) > 8 {
			projOpts = projOpts[:8]
		}
		if activeProj != "" {
			found := false
			for _, opt := range projOpts {
				if equalPath(opt.dir, activeProj) {
					found = true
					break
				}
			}
			if !found {
				projOpts = append(projOpts, sessionProjectOption{
					dir:   activeProj,
					label: sessionProjectShortName(activeProj),
					count: 0,
				})
			}
		}
	}

	display := m.computeDisplaySessions(activeProj)
	visibleKeys := make([]string, len(display))
	for i, ds := range display {
		visibleKeys[i] = ds.Key
	}

	return sessionViewDerived{
		displaySessions:   display,
		visibleKeys:       visibleKeys,
		envOptions:        envOpts,
		wslCount:          len(wslOrder),
		agentFilterChips:  agentChips,
		topProjectOptions: projOpts,
	}
}

type sessionRailHeaderKey struct {
	listRev       uint64
	filterRev     uint64
	sessionsRev   uint64
	annotRev      uint64
	searchRev     uint64
	envFilter     string
	agentFilter   string
	projectFilter string
	pinnedOnly    bool
	query         string
	selCount      int
	timeZone      string
	privacyMask   bool
	locale        string
}

type sessionBodyIndexBarKey struct {
	progRev uint64
	running bool
	indexed int
	total   int
	pending int
	sampled int
	paused  bool
	locale  string
}

type sessionDetailHeaderKey struct {
	detailRev          uint64
	annotRev           uint64
	sessionKey         string
	detailPtr          *sessions.SessionDetail
	noteEditingKey     string
	showInjected       bool
	viewMode           sessions.ReaderViewMode
	detailMetaExpanded bool
	outlineExpanded    bool
	activeTurnIdx      int
	timeZone           string
	relTimeBucket      uint64
	privacyMask        bool
	locale             string
}

func adaptiveSessionRailWidth(winW float32) float32 {
	if winW <= 0 {
		return 348
	}
	const (
		narrowWin  = 1160.0
		wideWin    = 1520.0
		narrowRail = 336.0
		wideRail   = 380.0
	)
	if winW <= narrowWin {
		return narrowRail
	}
	if winW >= wideWin {
		return wideRail
	}
	t := (winW - narrowWin) / (wideWin - narrowWin)
	return narrowRail + t*(wideRail-narrowRail)
}

func selectionSetQuickSig(sel *uistore.SelectionSet) uint64 {
	if sel == nil || sel.Count() == 0 {
		return 0
	}
	var h uint64 = uint64(sel.Count()) * 1469598103934665603
	for _, id := range sel.IDs() {
		var itemH uint64 = 2166136261
		for i := 0; i < len(id); i++ {
			itemH ^= uint64(id[i])
			itemH *= 16777619
		}
		h ^= itemH
	}
	return h
}

func (m *Module) renderSessionsModule(p uikit.Palette) {
	m.ensureSessionAnnotationsLoaded()

	// Bridge host query changes outside View() so filter/list/detail signals stay in sync without view-body writes.
	ui.Watch(func() string {
		uikit.TrackQuery()
		if m.host == nil {
			return ""
		}
		return m.host.Query()
	}, func(cur, prev string) {
		if cur != prev && cur != m.lastQuery {
			m.lastQuery = cur
			m.applySessionFilterLocked()
		}
	})

	// Bridge shared uikit.RenderSelectAllChip / RenderSelectionBar clicks (which only bump global UIRev)
	// into scoped m.listRev only when SelectionSet actually changed — zero work on unrelated BumpUI().
	ui.Watch(func() uint64 {
		_ = uikit.UIRev().Get()
		return selectionSetQuickSig(&m.selectedKeys)
	}, func(cur, prev uint64) {
		if cur != prev {
			m.listRev.Bump()
		}
	})

	c := ui.Current()
	ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Align(style.Stretch)).Children(func() {
		// Left session list rail (adaptive width, collapsible for full-width distraction-free reading)
		ui.Show(func() bool {
			m.layoutRev.Track()
			return !m.readerFocusMode
		}, func() {
			ui.Column().Key("sess-left-rail").Style(
				style.Width(func() style.Length {
					return style.Px(adaptiveSessionRailWidth(c.Size().Get().Width))
				}),
				style.NoShrink(true), style.Height(style.Fill), style.Background(p.Rail),
				style.BorderColor(p.Divider), style.BorderWidth(style.Pad(0, 1, 0, 0).Logical()),
			).Children(func() {
				ui.DynamicOn(func() sessionRailHeaderKey {
					m.listRev.Track()
					m.filterRev.Track()
					uikit.TrackQuery()
					q := ""
					if m.host != nil {
						q = m.host.Query()
					}
					return sessionRailHeaderKey{
						listRev:       m.listRev.Peek(),
						filterRev:     m.filterRev.Peek(),
						sessionsRev:   m.sessionsRev.Load(),
						annotRev:      m.annotRev.Load(),
						searchRev:     m.searchResultsRev,
						envFilter:     m.sessionEnvFilter,
						agentFilter:   m.sessionAgentFilter,
						projectFilter: m.projectFilter,
						pinnedOnly:    m.pinnedOnly,
						query:         q,
						selCount:      m.selectedKeys.Count(),
						timeZone:      m.cfg().NormalizedTimeZone(),
						privacyMask:   m.privacyMask(),
						locale:        m.effectiveLocale(),
					}
				}, func(_ sessionRailHeaderKey) {
					m.ensureSessionAnnotationsLoaded()
					derived := m.derivedViewState()
					displaySessions := derived.displaySessions
					visibleKeys := derived.visibleKeys

					ui.Column().Style(style.Width(style.Fill), style.NoShrink(true)).Children(func() {
						ui.Column().Style(style.Padding(10, 10, 8, 10), style.Gap(7), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
								ui.Text(i18n.T("t_sessions_list_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
								uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, m.activeTimeZoneBadge())
								ui.Text(i18n.Tn("t_sessions_list_count", len(displaySessions), nil)).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.Accent))
							})
							m.renderSessionEnvFilterRow(p, derived.envOptions, derived.wslCount)
							ui.Row().Style(style.Gap(4), style.Wrap(true)).Children(func() {
								for _, ch := range derived.agentFilterChips {
									chID := ch.id
									uikit.RenderAgentChip(p, "sf-"+chID, chID, ch.label, m.sessionAgentFilter == chID, func() {
										m.sessionAgentFilter = chID
										m.applySessionFilterLocked()
									})
								}
							})
							m.renderSessionProjectFilterRow(p, derived.topProjectOptions)
							m.renderSessionUtilityBar(p, visibleKeys)
						})

						if m.selectedKeys.Count() > 0 {
							ui.Box().Style(style.Padding(6, 8, 2, 8), style.NoShrink(true)).Children(func() {
								m.renderSessionBatchBar(p, visibleKeys)
							})
						}
					})
				})

				// Dedicated body-index progress slot: isolated on m.indexProgRev so batch indexing never rebuilds filters, list, or detail reader.
				ui.DynamicOn(func() sessionBodyIndexBarKey {
					m.indexProgRev.Track()
					return sessionBodyIndexBarKey{
						progRev: m.indexProgRev.Peek(),
						running: m.bodyIndexRunning.Load(),
						indexed: m.bodyIndexStats.Indexed,
						total:   m.bodyIndexStats.Total,
						pending: m.bodyIndexStats.Pending,
						sampled: m.bodyIndexStats.Sampled,
						paused:  m.bodyIndexPaused,
						locale:  m.effectiveLocale(),
					}
				}, func(_ sessionBodyIndexBarKey) {
					m.renderSessionBodyIndexBar(p)
				})

				ui.Show(func() bool {
					m.listRev.Track()
					m.filterRev.Track()
					uikit.TrackQuery()
					return len(m.derivedViewState().displaySessions) == 0
				}, func() {
					ui.Column().Selectable().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Padding(20), style.Gap(6)).Children(func() {
						ui.DynamicOn(func() bool {
							m.listRev.Track()
							return m.scanning
						}, func(scanning bool) {
							if scanning {
								ui.Icon(uikit.IconRefresh).Style(uikit.SizeAttr(24, 24), style.TextColor(p.Accent))
								ui.Text(i18n.T("t_sessions_scanning_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
								ui.Text(i18n.T("t_sessions_scanning_desc")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
								return
							}

							ui.Icon(uikit.IconSessions).Style(uikit.SizeAttr(24, 24), style.TextColor(p.TextMuted))
							ui.Text(i18n.T("t_sessions_empty_title")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
							ui.Text(i18n.T("t_sessions_empty_desc")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
						})
					})
				}, func() {
					sessionRows := func() []sessionListRowItem {
						_ = m.listRev.Get()
						_ = m.filterRev.Get()
						_ = uikit.QueryRev().Get()
						ds := m.derivedViewState().displaySessions
						tz := m.cfg().NormalizedTimeZone()
						loc := m.effectiveLocale()
						tb := m.relTimeBucket
						out := make([]sessionListRowItem, len(ds))
						for i, meta := range ds {
							ann := m.sessionAnnotationFor(meta.Key)
							out[i] = sessionListRowItem{
								meta:          meta,
								selected:      m.selectedSessionKey == meta.Key,
								checked:       m.selectedKeys.Has(meta.Key),
								pinned:        ann.Pinned,
								note:          ann.Note,
								tagsKey:       strings.Join(ann.Tags, "\x00"),
								timeZone:      tz,
								relTimeBucket: tb,
								privacyMask:   m.privacyMask(),
								locale:        loc,
							}
						}
						return out
					}
					ui.List(sessionRows, func(it sessionListRowItem) string { return it.meta.Key }, func(it sessionListRowItem, _ ui.ListRow) {
						m.renderSessionListItem(p, it.meta)
					}).Style(style.Grow(1), style.Padding(8), style.Gap(6))
				})
			})
		})

		// Right structured conversation reader
		ui.Column().Key("sess-detail-pane").Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
			m.renderSessionDetailPane(p)
		})
	})
}

type sessionFilterChip struct {
	id    string
	label string
}

type sessionProjectOption struct {
	dir   string
	label string
	count int
}

func (m *Module) filteredDisplaySessions(projFilter string) []sessions.SessionMeta {
	if strings.TrimSpace(projFilter) == strings.TrimSpace(m.projectFilter) {
		return m.derivedViewState().displaySessions
	}
	return m.computeDisplaySessions(strings.TrimSpace(projFilter))
}

func (m *Module) computeDisplaySessions(pf string) []sessions.SessionMeta {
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

func (m *Module) renderSessionUtilityBar(p uikit.Palette, visibleKeys []string) {
	pinCount := m.pinnedSessionCount()
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(5), style.Wrap(true)).Children(func() {
		uikit.RenderSelectAllChip(p, "sess-sel-all", &m.selectedKeys, visibleKeys)
		pinLbl := i18n.Tf("t_sessions_filter_pinned_only", i18n.Args{"count": pinCount})
		uikit.RenderPillButton(p, "sess-pin-only", uikit.IconPin, pinLbl, m.pinnedOnly, func() {
			m.pinnedOnly = !m.pinnedOnly
			m.applySessionFilterLocked()
		})

		ui.Spacer()
		uikit.RenderPillButton(p, "sess-clean-30", uikit.IconTrash, i18n.T("t_sessions_cleanup_btn_30d"), false, func() {
			if !m.cleanupBusy {
				m.previewAndConfirmOldSessionCleanup(30)
			}
		})

		uikit.RenderPillButton(p, "sess-clean-90", uikit.IconTrash, i18n.T("t_sessions_cleanup_btn_90d"), false, func() {
			if !m.cleanupBusy {
				m.previewAndConfirmOldSessionCleanup(90)
			}
		})

	})
}

func (m *Module) renderSessionBatchBar(p uikit.Palette, visibleKeys []string) {
	hasUnpinned, hasPinned := false, false
	for _, key := range m.selectedKeys.IDs() {
		if _, ok := m.FindSession(key); !ok {
			continue
		}
		if m.isSessionPinned(key) {
			hasPinned = true
		} else {
			hasUnpinned = true
		}
		if hasPinned && hasUnpinned {
			break
		}
	}
	uikit.RenderSelectionBar(p, "sess-batch-bar", &m.selectedKeys, visibleKeys, func() {
		if hasUnpinned {
			uikit.RenderPillButton(p, "sess-b-pin", uikit.IconPin, i18n.T("t_sessions_batch_btn_pin"), false, func() {
				m.BatchSetPinSelectedSessions(true)
			})

		}
		if hasPinned {
			uikit.RenderPillButton(p, "sess-b-unpin", uikit.IconPin, i18n.T("t_sessions_batch_btn_unpin"), false, func() {
				m.BatchSetPinSelectedSessions(false)
			})

		}
		uikit.RenderPrimaryAction(p, "sess-b-export", uikit.IconDownload, i18n.T("t_sessions_batch_btn_export_md"), func() {
			if !m.batchExportBusy {
				m.BatchExportSelectedSessionsMarkdownAsync()
			}
		})

		uikit.RenderDangerAction(p, "sess-b-del", uikit.IconTrash, i18n.T("t_sessions_batch_btn_delete"), func() {
			if !m.cleanupBusy {
				m.RequestDeleteSelectedSessions()
			}
		})

	})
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

func (m *Module) renderSessionProjectFilterRow(p uikit.Palette, opts []sessionProjectOption) {
	if len(opts) == 0 {
		return
	}
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(5)).Children(func() {

		ui.Text(i18n.T("t_sessions_filter_project_label")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true))
		ui.ScrollView().Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.Grow(1), style.MinWidth(0)).Key("sess-proj-scroll").Children(func() {
			ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
				uikit.RenderToggleChip(p, "sp-all", i18n.T("t_sessions_filter_all_projects"), m.projectFilter == "", func() {
					m.projectFilter = ""
					m.applySessionFilterLocked()
				})

				for i, opt := range opts {
					optCopy := opt
					active := equalPath(m.projectFilter, optCopy.dir)
					lbl := fmt.Sprintf("%s (%d)", uikit.TruncateText(optCopy.label, 18), optCopy.count)
					uikit.RenderToggleChip(p, fmt.Sprintf("sp-%d-%s", i, optCopy.label), lbl, active, func() {
						if active {
							m.projectFilter = ""
						} else {
							m.projectFilter = optCopy.dir
						}
						m.applySessionFilterLocked()
					})

				}
			})
		})
	})
}

func (m *Module) renderSessionListItem(p uikit.Palette, meta sessions.SessionMeta) {
	selected := m.selectedSessionKey == meta.Key
	checked := m.selectedKeys.Has(meta.Key)
	ann := m.sessionAnnotationFor(meta.Key)
	titleText := firstNonEmpty(meta.Title, meta.FirstMessage, meta.SessionID)
	firstText := strings.TrimSpace(meta.FirstMessage)
	lastText := strings.TrimSpace(meta.LastMessage)
	if firstText == "" && lastText == "" && strings.TrimSpace(meta.Summary) != "" && strings.TrimSpace(meta.Summary) != titleText {
		firstText = strings.TrimSpace(meta.Summary)
	}
	titleEqualsFirst := firstText != "" && samePreviewSnippet(titleText, firstText)
	now := m.currentRelNow()

	ui.Row().Key("srow-"+meta.Key).Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(5)).Children(func() {
		uikit.RenderCheckbox(p, "schk-"+meta.Key, checked, false, titleText, func() {
			m.selectedKeys.Toggle(meta.Key)
			m.listRev.Bump()
		})

		btn := ui.ButtonBase().Key("sitem-"+meta.Key).Style(style.Grow(1), style.MinWidth(0), style.Padding(7, 9), style.Cursor(style.CursorPointer)).Label(titleText)
		uikit.StyleCard(btn, p, selected || checked, false)
		if !(selected || checked) {
			if p.CardBlurRadius == 0 && p.CardGradTop.A == 0 {
				btn.Style(style.Hover(style.Background(p.CardHover), style.BorderColor(p.BorderStrong)))
			} else {
				btn.Style(style.Hover(style.BorderColor(p.BorderStrong)))
			}
		}

		btn.Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
				// 1. 系统 + 路径（最优先一眼看到）
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(5)).Children(func() {
					uikit.RenderAgentIcon(p, meta.AgentID, 17)
					envTag, isWSL := shortSessionEnvBadge(meta.EnvID, m.maskEnvLabel(meta.EnvLabel))
					osFam := m.resolveEnvOSFamily(meta.EnvID, meta.EnvLabel)
					isSSH := isSSHEnvID(meta.EnvID)
					envBg, envFg := p.SurfaceSub, p.TextSecondary
					envFW := p.FW(500)
					if isSSH {
						envBg, envFg, envFW = p.PurpleSoft, p.Purple, p.FW(600)
					} else if isWSL {
						envBg, envFg, envFW = p.CyanSoft, p.Cyan, p.FW(600)
					}
					ui.Row().Style(style.Padding(1, 5), style.Radius(5), style.Gap(3.5), style.Align(style.Center), style.Background(envBg), style.NoShrink(true)).Children(func() {
						uikit.RenderOSIcon(p, osFam, 10.5, envFg)
						ui.Text(envTag).Style(style.FontSize(p.FS(9.5)), style.FontWeight(style.Weight(envFW)), style.TextColor(envFg), style.SingleLine(true))
					})

					displayPath := formatSessionDisplayPath(m.maskPath(meta.ProjectDir), 42)
					if displayPath != "" {
						ui.Text(displayPath).Style(
							style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())),
							style.TextColor(p.TextSecondary), style.Grow(1), style.MinWidth(0), style.SingleLine(true),
						).Direction(ui.LeftToRight)
					} else {
						ui.Spacer()
					}
					if ann.Pinned {
						ui.Icon(uikit.IconPin).Style(uikit.SizeAttr(11.5, 11.5), style.TextColor(p.Warning), style.NoShrink(true))
					}
				})

				// 2. 标题（若无独立标题且标题即第一句话，附轻量 [首] 标注避免双行逐字重复）
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(5)).Children(func() {
					if titleEqualsFirst {
						uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_sessions_preview_first"))
					}
					ui.Text(titleText).Style(
						style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(600))),
						style.TextColor(p.Text), style.Grow(1), style.MinWidth(0), style.SingleLine(true),
					)
				})

				// 3. 第一句话（与标题不同时独立展示）
				if firstText != "" && !titleEqualsFirst {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(5)).Children(func() {
						uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_sessions_preview_first"))
						ui.Text(uikit.TruncateText(firstText, 76)).Style(
							style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary),
							style.Grow(1), style.MinWidth(0), style.SingleLine(true),
						)
					})
				}

				// 4. 最后一句话 + 结束状态
				if lastText != "" || meta.EndStatus != "" {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(5)).Children(func() {
						if meta.EndStatus != "" {
							stBg, stFg, stLbl := sessionEndStatusStyle(p, meta.EndStatus)
							if stLbl != "" {
								uikit.RenderTinyTag(p, stBg, stFg, stLbl)
							}
						}
						if roleLbl := sessionLastRoleLabel(meta.LastMessageRole, meta.EndStatus != ""); roleLbl != "" {
							uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, roleLbl)
						}
						if lastText != "" {
							lastCol := p.TextSecondary
							if meta.EndStatus == sessions.SessionStatusError {
								lastCol = p.Danger
							}
							ui.Text(uikit.TruncateText(lastText, 70)).Style(
								style.FontSize(p.FS(11)), style.TextColor(lastCol),
								style.Grow(1), style.MinWidth(0), style.SingleLine(true),
							)
						} else {
							ui.Spacer()
						}
					})
				}

				// 5. 时间（业务时区 年月日 时分秒 + 友好相对时间）与轻量辅助统计
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(4), style.Wrap(true)).Children(func() {
					absTime := m.formatDateTimeMillis(meta.LastActiveAt)
					ui.Text(absTime).Style(
						style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())),
						style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true),
					).Direction(ui.LeftToRight)

					if relTime := uikit.FormatCompactRelativeTime(meta.LastActiveAt, now); relTime != "" {
						relBg, relFg := p.SurfaceSub, p.TextMuted
						if meta.LastActiveAt > 0 {
							age := now.Sub(time.UnixMilli(meta.LastActiveAt))
							if age < time.Hour && age >= -30*time.Second {
								relBg, relFg = p.AccentSoft, p.Accent
							}
						}
						ui.Box().Style(style.Padding(1, 5), style.Radius(5), style.Background(relBg), style.NoShrink(true)).Children(func() {
							ui.Text(relTime).Style(style.FontSize(p.FS(9.5)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(relFg), style.SingleLine(true))
						})
					}

					ui.Spacer()
					if meta.TotalInputTokens+meta.TotalOutputTokens > 0 {
						ui.Text(i18n.Tf("t_sessions_item_tokens", i18n.Args{"tokens": uikit.FormatTokens(meta.TotalInputTokens + meta.TotalOutputTokens)})).Style(style.FontSize(p.FS(9.5)), style.FontFeatures("tnum"), style.TextColor(p.Cyan), style.NoShrink(true), style.SingleLine(true)).Direction(ui.LeftToRight)
					}
					if meta.MessageCount > 0 {
						ui.Text(i18n.Tn("t_sessions_item_msg_count", meta.MessageCount, nil)).Style(style.FontSize(p.FS(9.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
					}
				})

				// 6. 备注/标签（仅用户手动添加时展示）
				if len(ann.Tags) > 0 || ann.Note != "" {
					ui.Row().Style(style.Align(style.Center), style.Gap(4), style.Wrap(true)).Children(func() {
						for ti, tag := range ann.Tags {
							if ti >= 3 {
								break
							}
							uikit.RenderTinyTag(p, p.PurpleSoft, p.Purple, "#"+tag)
						}
						if ann.Note != "" {
							ui.Text(uikit.TruncateText(ann.Note, 40)).Style(style.FontSize(p.FS(10)), style.TextColor(p.TextSecondary), style.Grow(1), style.SingleLine(true))
						}
					})
				}
			})
		})
		btn.OnClick(m.listRev.Action(func() {
			m.SelectSession(meta)
		}))
	})
}

func samePreviewSnippet(title, first string) bool {
	t := strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(title, "..."), "…"))
	f := strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(first, "..."), "…"))
	if t == "" || f == "" {
		return false
	}
	return t == f || strings.HasPrefix(f, t)
}

func formatSessionDisplayPath(dir string, maxRunes int) string {
	s := strings.TrimSpace(dir)
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if maxRunes <= 0 || len(runes) <= maxRunes {
		return s
	}
	sep := "/"
	if strings.Contains(s, `\`) && !strings.HasPrefix(s, "/") {
		sep = `\`
	}
	norm := strings.ReplaceAll(s, `\`, "/")
	prefix := ""
	rest := norm
	switch {
	case strings.HasPrefix(norm, "//"):
		parts := strings.Split(strings.TrimPrefix(norm, "//"), "/")
		if len(parts) >= 2 {
			prefix = "//" + parts[0] + "/" + parts[1]
			rest = strings.Join(parts[2:], "/")
		}
	case len(norm) >= 2 && norm[1] == ':':
		prefix = norm[:2]
		rest = strings.TrimPrefix(norm[2:], "/")
	case strings.HasPrefix(norm, "/"):
		prefix = ""
		rest = strings.TrimPrefix(norm, "/")
	}
	segs := make([]string, 0, 8)
	for _, seg := range strings.Split(rest, "/") {
		if seg != "" {
			segs = append(segs, seg)
		}
	}
	if len(segs) >= 2 {
		tail := segs[len(segs)-2] + sep + segs[len(segs)-1]
		var candidate string
		if prefix != "" {
			candidate = strings.ReplaceAll(prefix, "/", sep) + sep + "…" + sep + tail
			// For long UNC paths (\\host\share\...), shorten prefix to \\host before falling back.
			if len([]rune(candidate)) > maxRunes && strings.HasPrefix(prefix, "//") {
				if idx := strings.Index(strings.TrimPrefix(prefix, "//"), "/"); idx > 0 {
					hostOnly := "//" + strings.TrimPrefix(prefix, "//")[:idx]
					candidate = strings.ReplaceAll(hostOnly, "/", sep) + sep + "…" + sep + tail
				}
			}
			if len([]rune(candidate)) > maxRunes {
				candidate = "…" + sep + tail
			}
		} else if strings.HasPrefix(norm, "/") {
			candidate = "/" + segs[0] + "/…/" + tail
			if len([]rune(candidate)) > maxRunes {
				candidate = "…/" + tail
			}
		} else {
			candidate = "…" + sep + tail
		}
		if len([]rune(candidate)) <= maxRunes {
			return candidate
		}
	}
	tailKeep := maxRunes - 2
	if tailKeep < 8 {
		tailKeep = 8
	}
	if tailKeep >= len(runes) {
		return s
	}
	return "…" + string(runes[len(runes)-tailKeep:])
}

func sessionEndStatusStyle(p uikit.Palette, status string) (bg, fg style.Color, label string) {
	switch status {
	case sessions.SessionStatusCompleted:
		return p.SuccessSoft, p.Success, i18n.T("t_sessions_status_completed")
	case sessions.SessionStatusWaitingReply:
		return p.AccentSoft, p.Accent, i18n.T("t_sessions_status_waiting_reply")
	case sessions.SessionStatusToolPending:
		return p.WarningSoft, p.Warning, i18n.T("t_sessions_status_tool_pending")
	case sessions.SessionStatusInterrupted:
		return p.WarningSoft, p.Warning, i18n.T("t_sessions_status_interrupted")
	case sessions.SessionStatusError:
		return p.DangerSoft, p.Danger, i18n.T("t_sessions_status_error")
	case sessions.SessionStatusMaxTokens:
		return p.PurpleSoft, p.Purple, i18n.T("t_sessions_status_max_tokens")
	default:
		return style.Transparent, p.TextMuted, ""
	}
}

func sessionLastRoleLabel(role string, hasStatusBadge bool) string {
	switch role {
	case "assistant":
		return i18n.T("t_sessions_preview_role_ai")
	case "user":
		return i18n.T("t_sessions_preview_role_user")
	case "tool":
		return i18n.T("t_sessions_preview_role_tool")
	case "system":
		return i18n.T("t_sessions_preview_role_sys")
	default:
		if hasStatusBadge {
			return ""
		}
		return i18n.T("t_sessions_preview_last")
	}
}

func (m *Module) renderSessionBodyIndexBar(p uikit.Palette) {
	if m.isDemo() {
		return
	}
	running := m.bodyIndexRunning.Load()
	prog := m.bodyIndexStats
	if !running && prog.Pending <= 0 {
		return
	}

	ui.Box().Style(style.Width(style.Fill), style.Padding(6, 10), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0), style.NoShrink(true)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Padding(5, 8), style.Radius(7), style.Gap(6), style.Align(style.Center), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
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

			ui.Box().Style(uikit.SizeAttr(6, 6), style.Radius(99), style.Background(dotCol), style.NoShrink(true))

			ui.Text(statusText).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.Grow(1), style.SingleLine(true))
			if prog.Sampled > 0 {
				uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_sessions_body_index_sampled", i18n.Args{"count": prog.Sampled}))
			}
			if running {
				uikit.RenderPillButton(p, "sess-idx-pause", nil, i18n.T("t_sessions_body_index_pause"), false, func() {
					m.PauseBodyIndexing()
				})

			} else if prog.Pending > 0 {
				uikit.RenderPillButton(p, "sess-idx-full", uikit.IconSearch, i18n.T("t_sessions_body_index_build_full"), false, func() {
					m.StartFullBodyIndexingAsync()
				})

			}
		})
	})
}

func (m *Module) renderSessionEnvFilterRow(p uikit.Palette, opts []sessionEnvOption, wslCount int) {
	ui.Row().Style(style.Gap(4), style.Wrap(true), style.Align(style.Center)).Children(func() {
		for _, opt := range opts {
			optCopy := opt
			active := m.sessionEnvFilter == optCopy.id
			if optCopy.isWSL && wslCount == 1 && m.sessionEnvFilter == "wsl" {
				active = true
			}
			txt := fmt.Sprintf("%s (%d)", optCopy.label, optCopy.count)
			attrs := []style.Attr{
				style.Height(23), style.Padding(0, 7), style.Radius(99), style.Align(style.Center), style.Gap(4), style.Cursor(style.CursorPointer), style.NoShrink(true),
				style.BorderWidth(1),
			}
			if active {
				if optCopy.isWSL {
					attrs = append(attrs, style.Background(p.CyanSoft), style.BorderColor(p.Cyan.Alpha(0.45)))
				} else {
					attrs = append(attrs, style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder))
				}
			} else {
				attrs = append(attrs,
					style.Background(p.Card), style.BorderColor(p.Border),
					style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.BorderStrong)),
				)
			}
			btn := ui.ButtonBase().Key("senv-"+optCopy.id).Style(attrs...).Label(optCopy.label)
			fg := p.TextSecondary
			if active {
				if optCopy.isWSL {
					fg = p.Cyan
				} else {
					fg = p.Accent
				}
			}
			btn.Children(func() {
				if optCopy.id == "all" {
					ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(11, 11), style.TextColor(fg), style.NoShrink(true))
				} else {
					uikit.RenderOSIcon(p, m.resolveEnvOSFamily(optCopy.id, optCopy.label), 11.5, fg)
				}

				ui.Text(txt).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(500))), style.FontFeatures("tnum"), style.TextColor(fg), style.SingleLine(true))
			})
			btn.OnClick(m.filterRev.Action(func() {
				m.sessionEnvFilter = optCopy.id
				m.applySessionFilterLocked()
			}))
		}
	})
}

func (m *Module) currentSessionResumeCmd() string {
	if m.sessionDetail == nil {
		return ""
	}
	meta := m.sessionDetail.Meta
	return effectiveResumeCommand(meta, m.envForSessionMeta(meta))
}

func renderSessionCompactAction(
	p uikit.Palette,
	key string,
	icon *ui.SVG,
	labelFn func() string,
	activeFn func() bool,
	onClick func(),
) ui.Element {
	fgFn := func() style.Color {
		if activeFn != nil && activeFn() {
			if p.AccentActiveFG.A > 0 {
				return p.AccentActiveFG
			}
			return p.Accent
		}
		return p.TextSecondary
	}
	btn := ui.ButtonBase().Key(key).Style(
		style.MinHeight(26), style.Padding(3, 8), style.Radius(p.ControlRadius),
		style.Align(style.Center), style.Gap(4.5), style.Cursor(style.CursorPointer), style.NoShrink(true),
		style.BorderWidth(1), uikit.ControlMotion,
		style.Background(func() style.Color {
			if activeFn != nil && activeFn() {
				return p.AccentSoft
			}
			return p.SurfaceSub.Alpha(0.82)
		}),
		style.BorderColor(func() style.Color {
			if activeFn != nil && activeFn() {
				return p.AccentBorder.Alpha(0.6)
			}
			return style.Transparent
		}),
		style.Hover(style.Background(p.CardHover), style.BorderColor(p.Border)),
	).Label(labelFn)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(uikit.SizeAttr(12.5, 12.5), style.NoShrink(true), style.TextColor(fgFn))
		}
		ui.Text(labelFn).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(500))), style.SingleLine(true), style.TextColor(fgFn))
	})
	if onClick != nil {
		btn.OnClick(onClick)
	}
	return btn
}

func (m *Module) renderSessionDetailPane(p uikit.Palette) {
	const (
		detailStateLoading = 0
		detailStateEmpty   = 1
		detailStateReady   = 2
	)
	type detailPaneKey struct {
		mode       int
		sessionKey string
	}
	ui.DynamicOn(func() detailPaneKey {
		m.detailRev.Track()
		if m.sessionLoading && m.sessionDetail == nil {
			return detailPaneKey{mode: detailStateLoading}
		}
		if m.sessionDetail == nil {
			return detailPaneKey{mode: detailStateEmpty}
		}
		return detailPaneKey{mode: detailStateReady, sessionKey: m.sessionDetail.Meta.Key}
	}, func(k detailPaneKey) {
		switch k.mode {
		case detailStateLoading:
			m.msgList = nil
			ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(6)).Children(func() {
				ui.Text(i18n.T("t_sessions_detail_loading")).Style(style.FontSize(p.FS(13)), style.TextColor(p.TextSecondary))
			})
			return
		case detailStateEmpty:
			m.msgList = nil
			ui.Column().Selectable().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(8)).Children(func() {
				ui.Icon(uikit.IconSessions).Style(uikit.SizeAttr(32, 32), style.TextColor(p.TextMuted))
				ui.Text(i18n.T("t_sessions_detail_empty_title")).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
				ui.Text(i18n.T("t_sessions_detail_empty_desc")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
			})
			return
		}

		c := ui.Current()
		// Popover open signal declared in the stable detailStateReady scope so ticks/detail updates never unmount the menu anchor.
		moreMenuOpen := ui.NewSignal(false)
		detailSearchSig := uikit.BindString(&m.detailSearch)
		ui.Watch(func() string {
			_ = m.detailRev.Get()
			return m.detailSearch
		}, func(v, _ string) {
			if detailSearchSig.Peek() != v {
				detailSearchSig.Set(v)
			}
		})
		viewModeSig := ui.NewSignal(readerViewModeIndex(m.ReaderViewMode()))
		ui.Watch(func() int {
			_ = m.detailRev.Get()
			return readerViewModeIndex(m.ReaderViewMode())
		}, func(v, _ int) {
			if viewModeSig.Peek() != v {
				viewModeSig.Set(v)
			}
		})
		firstViewModeWatch := true
		ui.Watch(viewModeSig.Get, func(v, _ int) {
			if firstViewModeWatch {
				firstViewModeWatch = false
				return
			}
			target := readerViewModeFromIndex(v)
			if target != m.ReaderViewMode() {
				m.SetReaderViewMode(target)
			}
		})

		var (
			searchInput *ui.TextInputElement
			msgList     *ui.ListElement[sessionMsgRowItem, string]
		)

		// Content-first compact reader header:
		// Row 1 (stable outer scope): [Focus/Show List] [Dialogue|Full] + [Resume] [Search] [Details] [More ▾]
		// Row 2 (dynamic metadata strip): Agent + Env + single-line title (+ optional note / collapsible details drawer)
		ui.Column().Selectable().Style(
			style.Width(style.Fill), style.Padding(8, 12, 8, 12), style.Gap(6),
			style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0), style.NoShrink(true),
		).Children(func() {
			// Row 1: stable compact action bar (never unmounted on detailRev/tick updates)
			ui.Row().Key("sess-reader-toolbar").Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(5), style.Wrap(true)).Children(func() {
				renderSessionCompactAction(
					p,
					"sess-focus-reader",
					uikit.IconSidebar,
					func() string {
						m.layoutRev.Track()
						m.detailRev.Track()
						if m.readerFocusMode {
							return i18n.T("t_sessions_action_show_list")
						}
						return i18n.T("t_sessions_action_focus_reader")
					},
					func() bool {
						m.layoutRev.Track()
						return m.readerFocusMode
					},
					func() {
						m.readerFocusMode = !m.readerFocusMode
						m.layoutRev.Bump()
					},
				)

				ui.DynamicOn(func() string {
					m.detailRev.Track()
					return m.effectiveLocale()
				}, func(_ string) {
					seg := uikit.RenderSegmented(p, viewModeSig,
						i18n.T("t_sessions_view_dialogue"),
						i18n.T("t_sessions_view_full"),
					)
					seg.Key("sess-view-mode-seg").Style(style.NoShrink(true), style.Padding(2))
					for i := 0; i < 2; i++ {
						seg.Choice(i).Style(
							style.MinHeight(22),
							style.Padding(2, 8),
							style.FontSize(p.FS(11.5)),
						)
					}
				})

				ui.Spacer()

				ui.Show(func() bool {
					m.detailRev.Track()
					return m.currentSessionResumeCmd() != ""
				}, func() {
					resumeLblFn := func() string {
						m.detailRev.Track()
						return i18n.T("t_sessions_action_resume_short")
					}
					resumeBtn := ui.ButtonBase().Key("sess-resume").Style(
						style.MinHeight(26), style.Padding(3, 10),
						style.Align(style.Center), style.Gap(5), style.Cursor(style.CursorPointer), style.NoShrink(true),
						uikit.ControlMotion,
					).Label(resumeLblFn)
					uikit.StylePrimaryButton(resumeBtn, p, false, false)
					resumeBtn.Children(func() {
						ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.AccentText), style.NoShrink(true))
						ui.Text(resumeLblFn).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.AccentText), style.SingleLine(true))
					})
					resumeBtn.OnClick(func() {
						if m.sessionDetail == nil {
							return
						}
						metaCopy := m.sessionDetail.Meta
						metaCopy.ResumeCommand = effectiveResumeCommand(metaCopy, m.envForSessionMeta(metaCopy))
						m.resumeSessionInTerminal(metaCopy, false)
					})
				})

				renderSessionCompactAction(
					p,
					"sess-toggle-search",
					uikit.IconSearch,
					func() string {
						m.detailRev.Track()
						return i18n.T("t_common_search")
					},
					func() bool {
						m.detailRev.Track()
						return m.detailSearchOpen || strings.TrimSpace(detailSearchSig.Get()) != ""
					},
					func() {
						if m.detailSearchOpen || strings.TrimSpace(detailSearchSig.Peek()) != "" {
							m.detailSearchOpen = false
							m.detailSearch = ""
							if detailSearchSig.Peek() != "" {
								detailSearchSig.Set("")
							}
							m.detailRev.Bump()
							return
						}
						m.detailSearchOpen = true
						m.detailRev.Bump()
						c.After(0, func() {
							if searchInput != nil && searchInput.Valid() {
								searchInput.Focus()
							}
						})
					},
				)

				renderSessionCompactAction(
					p,
					"sess-toggle-details",
					uikit.IconInfo,
					func() string {
						m.detailRev.Track()
						return i18n.T("t_sessions_action_details")
					},
					func() bool {
						m.detailRev.Track()
						return m.detailMetaExpanded
					},
					func() {
						m.detailMetaExpanded = !m.detailMetaExpanded
						m.detailRev.Bump()
					},
				)

				moreLblFn := func() string {
					m.detailRev.Track()
					return i18n.T("t_sessions_action_more")
				}
				moreFgFn := func() style.Color {
					if moreMenuOpen.Get() {
						if p.AccentActiveFG.A > 0 {
							return p.AccentActiveFG
						}
						return p.Accent
					}
					return p.TextSecondary
				}
				moreBtn := ui.ButtonBase().Key("sess-more-menu").Style(
					style.MinHeight(26), style.Padding(3, 8), style.Radius(p.ControlRadius),
					style.Align(style.Center), style.Gap(4), style.Cursor(style.CursorPointer), style.NoShrink(true),
					style.BorderWidth(1), uikit.ControlMotion,
					style.Background(func() style.Color {
						if moreMenuOpen.Get() {
							return p.AccentSoft
						}
						return p.SurfaceSub.Alpha(0.82)
					}),
					style.BorderColor(func() style.Color {
						if moreMenuOpen.Get() {
							return p.AccentBorder.Alpha(0.6)
						}
						return style.Transparent
					}),
					style.Hover(style.Background(p.CardHover), style.BorderColor(p.Border)),
				).Label(moreLblFn)
				moreBtn.Children(func() {
					ui.Icon(uikit.IconMore).Style(uikit.SizeAttr(12.5, 12.5), style.NoShrink(true), style.TextColor(moreFgFn))
					ui.Text(moreLblFn).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(500))), style.SingleLine(true), style.TextColor(moreFgFn))
					ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(11, 11), style.NoShrink(true), style.TextColor(p.TextMuted))
				})
				moreBtn.PopoverMenuButton(func(menu *ui.Menu) {
					curDetail := m.sessionDetail
					if curDetail == nil {
						return
					}
					meta := curDetail.Meta
					ann := m.sessionAnnotationFor(meta.Key)
					resumeCmd := effectiveResumeCommand(meta, m.envForSessionMeta(meta))

					if resumeCmd != "" {
						menu.Item(i18n.T("t_sessions_action_resume_external_menu")).
							Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).
							OnClick(func() {
								metaCopy := meta
								metaCopy.ResumeCommand = resumeCmd
								m.resumeSessionInTerminal(metaCopy, true)
							})
					}
					menu.Item(i18n.T("t_sessions_action_handoff")).
						Icon(uikit.MenuIconForSVG(uikit.IconSwitch)).
						OnClick(func() {
							if d := m.sessionDetail; d != nil {
								m.HandoffToChat(d)
							}
						})
					menu.Item(i18n.T("t_sessions_action_extract_rs")).
						Icon(uikit.MenuIconForSVG(uikit.IconSparkle)).
						OnClick(func() {
							if d := m.sessionDetail; d != nil {
								m.ExtractRuleSkillToChat(d)
							}
						})
					menu.Separator()
					pinLabel := i18n.T("t_sessions_action_pin")
					if ann.Pinned {
						pinLabel = i18n.T("t_sessions_action_unpin")
					}
					menu.Item(pinLabel).
						Icon(uikit.MenuIconForSVG(uikit.IconPin)).
						OnClick(func() {
							m.TogglePinSession(meta.Key)
						})
					menu.Item(i18n.T("t_sessions_action_note")).
						Icon(uikit.MenuIconForSVG(uikit.IconTag)).
						OnClick(func() {
							m.openSessionNoteEditor(meta.Key)
						})
					menu.Item(i18n.T("t_sessions_action_show_injected")).
						Icon(uikit.MenuIconForSVG(uikit.IconEye)).
						Checked(m.showInjectedMsgs).
						OnClick(func() {
							m.showInjectedMsgs = !m.showInjectedMsgs
							m.detailRev.Bump()
						})
					menu.Separator()
					menu.Item(i18n.T("t_sessions_action_export_md")).
						Icon(uikit.MenuIconForSVG(uikit.IconDownload)).
						OnClick(func() {
							if d := m.sessionDetail; d != nil {
								m.exportSessionMarkdown(*d)
							}
						})
					menu.Item(i18n.T("t_sessions_action_export_json")).
						Icon(uikit.MenuIconForSVG(uikit.IconDownload)).
						OnClick(func() {
							if d := m.sessionDetail; d != nil {
								m.exportSessionJSON(*d)
							}
						})
					menu.Item(i18n.T("t_sessions_action_reveal_source_tip")).
						Icon(uikit.MenuIconForSVG(uikit.IconFolder)).
						Disabled(strings.TrimSpace(meta.SourcePath) == "").
						OnClick(func() {
							_ = registry.OpenInExplorer(meta.SourcePath)
						})
					menu.Separator()
					menu.Item(i18n.T("t_sessions_op_delete_session")).
						Icon(uikit.MenuIconForSVG(uikit.IconTrash)).
						Danger().
						OnClick(func() {
							metaCopy := meta
							m.confirm(host.ConfirmSpec{
								Title: i18n.T("t_sessions_confirm_delete_title"),
								Message: i18n.Tf("t_sessions_confirm_delete_msg", i18n.Args{
									"title": firstNonEmpty(metaCopy.Title, metaCopy.SessionID),
									"file":  filepath.Base(metaCopy.SourcePath),
								}) + recordScopeNote([]sessions.SessionMeta{metaCopy}),
								ConfirmLabel: i18n.T("t_sessions_confirm_delete_ok"),
								Danger:       true,
								OnConfirm: func() {
									m.deleteSessionAsync(metaCopy)
								},
							})
						})
				}, ui.PopoverMenuButtonOptions{Open: moreMenuOpen})
			})

			// Row 2 + optional inline note editor + collapsible metadata/outline details
			ui.DynamicOn(func() sessionDetailHeaderKey {
				m.detailRev.Track()
				sessKey := ""
				if m.sessionDetail != nil {
					sessKey = m.sessionDetail.Meta.Key
				}
				return sessionDetailHeaderKey{
					detailRev:          m.detailRev.Peek(),
					annotRev:           m.annotRev.Load(),
					sessionKey:         sessKey,
					detailPtr:          m.sessionDetail,
					noteEditingKey:     m.noteEditingKey,
					showInjected:       m.showInjectedMsgs,
					viewMode:           m.ReaderViewMode(),
					detailMetaExpanded: m.detailMetaExpanded,
					outlineExpanded:    m.outlineExpanded,
					activeTurnIdx:      m.activeTurnIdx,
					timeZone:           m.cfg().NormalizedTimeZone(),
					relTimeBucket:      m.relTimeBucket,
					privacyMask:        m.privacyMask(),
					locale:             m.effectiveLocale(),
				}
			}, func(_ sessionDetailHeaderKey) {
				detail := m.sessionDetail
				if detail == nil {
					return
				}
				meta := detail.Meta
				ann := m.sessionAnnotationFor(meta.Key)
				targetEnv := m.envForSessionMeta(meta)
				resumeCmd := effectiveResumeCommand(meta, targetEnv)

				ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
					// Row 2: compact single-line identity + truncated title strip
					ui.Row().Key("sess-reader-title-row").Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						uikit.RenderAgentIcon(p, meta.AgentID, 18)
						envTag, isWSL := shortSessionEnvBadge(meta.EnvID, m.maskEnvLabel(meta.EnvLabel))
						envBg, envFg := p.SurfaceSub, p.TextSecondary
						if isSSHEnvID(meta.EnvID) {
							envBg, envFg = p.PurpleSoft, p.Purple
						} else if isWSL {
							envBg, envFg = p.CyanSoft, p.Cyan
						}
						ui.Row().Style(style.Padding(1, 5), style.Radius(5), style.Gap(3.5), style.Align(style.Center), style.Background(envBg), style.NoShrink(true)).Children(func() {
							uikit.RenderOSIcon(p, m.resolveEnvOSFamily(meta.EnvID, meta.EnvLabel), 10.5, envFg)
							ui.Text(envTag).Style(style.FontSize(p.FS(9.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(envFg), style.SingleLine(true))
						})
						ui.Text(firstNonEmpty(meta.Title, meta.SessionID)).Style(
							style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))),
							style.TextColor(p.Text), style.Grow(1), style.MinWidth(0), style.SingleLine(true),
						)
						if ann.Pinned {
							ui.Icon(uikit.IconPin).Style(uikit.SizeAttr(12, 12), style.TextColor(p.Warning), style.NoShrink(true))
						}
						if meta.EndStatus != "" {
							stBg, stFg, stLbl := sessionEndStatusStyle(p, meta.EndStatus)
							if stLbl != "" {
								uikit.RenderTinyTag(p, stBg, stFg, stLbl)
							}
						}
					})

					if m.noteEditingKey == meta.Key {
						ui.Column().Key("sess-note-editor").Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(6), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.AccentBorder)).Children(func() {
							ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
								ui.Text(i18n.T("t_sessions_annot_note_label")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.Width(64), style.NoShrink(true))
								ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Height(28), style.Padding(0, 8), style.Radius(6), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
									ui.TextInputBase(uikit.BindString(&m.noteDraft)).
										Placeholder(i18n.T("t_sessions_annot_note_placeholder")).
										OnSubmit(uikit.Action(func() {
											m.commitSessionNoteEditor(meta.Key)
										})).
										Key("sess-note-inp").
										Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11.5)), style.TextColor(p.Text)).
										Label(i18n.T("t_sessions_annot_note_label"))
								})
							})
							ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
								ui.Text(i18n.T("t_sessions_annot_tags_label")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.Width(64), style.NoShrink(true))
								ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Height(28), style.Padding(0, 8), style.Radius(6), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
									ui.TextInputBase(uikit.BindString(&m.tagsDraft)).
										Placeholder(i18n.T("t_sessions_annot_tags_placeholder")).
										OnSubmit(uikit.Action(func() {
											m.commitSessionNoteEditor(meta.Key)
										})).
										Key("sess-tags-inp").
										Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11.5)), style.TextColor(p.Text)).
										Label(i18n.T("t_sessions_annot_tags_label"))
								})
								uikit.RenderPillButton(p, "sess-note-cancel", nil, i18n.T("t_modals_action_cancel"), false, func() {
									m.noteEditingKey = ""
									m.detailRev.Bump()
								})
								uikit.RenderPrimaryAction(p, "sess-note-save", uikit.IconCheck, i18n.T("t_sessions_annot_save_btn"), func() {
									m.commitSessionNoteEditor(meta.Key)
								})
							})
						})
					} else if ann.Note != "" || len(ann.Tags) > 0 {
						ui.Row().Style(style.Width(style.Fill), style.Padding(5, 9), style.Gap(6), style.Radius(7), style.Align(style.Center), style.Wrap(true), style.Background(p.PurpleSoft.Alpha(0.45)), style.BorderWidth(1), style.BorderColor(p.Purple.Alpha(0.25))).Children(func() {
							ui.Icon(uikit.IconTag).Style(uikit.SizeAttr(12, 12), style.TextColor(p.Purple), style.NoShrink(true))
							for _, tag := range ann.Tags {
								uikit.RenderTinyTag(p, p.PurpleSoft, p.Purple, "#"+tag)
							}
							if ann.Note != "" {
								ui.Text(ann.Note).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Text), style.Grow(1))
							} else {
								ui.Spacer()
							}
							uikit.RenderPillButton(p, "sess-note-edit", uikit.IconEdit, i18n.T("t_sessions_annot_edit_btn"), false, func() {
								m.openSessionNoteEditor(meta.Key)
							})
						})
					}

					// Collapsible metadata & turn-outline panel (collapsed by default for content-first reading)
					if m.detailMetaExpanded {
						metaSV := ui.ScrollView().Key("sess-meta-drawer-"+meta.Key).Style(style.Width(style.Fill), style.MaxHeight(240))
						uikit.AttachResponsiveWheelScroll(metaSV, nil)
						metaSV.Children(func() {
							ui.Column().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(7), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
								// Full multi-line title & full badges
								ui.Text(firstNonEmpty(meta.Title, meta.SessionID)).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
								ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
									tintBg, tintFg, _ := p.AgentTint(meta.AgentID)
									uikit.RenderBadge(p, tintBg, tintFg, firstNonEmpty(meta.AgentName, meta.AgentID))
									ui.Row().Style(style.Padding(2, 7), style.Radius(99), style.Gap(5), style.Align(style.Center), style.Background(p.Card), style.NoShrink(true)).Children(func() {
										uikit.RenderOSIcon(p, m.resolveEnvOSFamily(meta.EnvID, meta.EnvLabel), 11, p.TextSecondary)
										ui.Text(firstNonEmpty(m.maskEnvLabel(meta.EnvLabel), meta.EnvID)).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true))
									})
									if meta.Model != "" {
										uikit.RenderBadge(p, p.CyanSoft, p.Cyan, meta.Model)
									}
									if meta.EndStatus != "" {
										stBg, stFg, stLbl := sessionEndStatusStyle(p, meta.EndStatus)
										if stLbl != "" {
											uikit.RenderBadge(p, stBg, stFg, stLbl)
										}
									}
								})

								if meta.SessionID != "" || resumeCmd != "" {
									ui.Column().Style(style.Gap(5), style.Padding(6, 8), style.Radius(7), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
										if meta.SessionID != "" {
											ui.Row().Style(style.Align(style.Center), style.Gap(7)).Children(func() {
												ui.Text(i18n.T("t_sessions_meta_session_id")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.Width(m.kvLabelWidth(56, 86)), style.NoShrink(true))
												ui.Text(meta.SessionID).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.MonoFW(600))), style.Font(p.Mono()), style.TextColor(p.Text), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).Direction(ui.LeftToRight)
												uikit.RenderCopyPillButton(p, "sess-id-"+meta.Key, i18n.T("t_sessions_action_copy_id"), i18n.T("t_sessions_meta_session_id"), meta.SessionID, m.copyToClipboard)
											})
										}
										if resumeCmd != "" {
											ui.Row().Style(style.Align(style.Center), style.Gap(7)).Children(func() {
												ui.Text(i18n.T("t_sessions_meta_resume_cmd")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.Width(m.kvLabelWidth(56, 86)), style.NoShrink(true))
												ui.Text(m.maskFreeText(resumeCmd)).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Accent), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).Direction(ui.LeftToRight)
												uikit.RenderCopyPillButton(p, "sess-cmd-"+meta.Key, i18n.T("t_sessions_action_copy_cmd"), i18n.T("t_sessions_meta_resume_cmd"), resumeCmd, m.copyToClipboard)
											})
										}
									})
								}

								ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
									if meta.ProjectDir != "" {
										ui.Row().Style(style.Align(style.Center), style.Gap(5)).Children(func() {
											ui.Text(i18n.T("t_sessions_meta_dir_prefix")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
											ui.Text(m.maskPath(meta.ProjectDir)).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
											uikit.RenderCopyPillButton(p, "sess-cwd-"+meta.Key, i18n.T("t_common_copy"), i18n.T("t_sessions_copy_project_dir"), meta.ProjectDir, m.copyToClipboard)
										})
									}
									if meta.CreatedAt > 0 && meta.CreatedAt != meta.LastActiveAt {
										ui.Text(i18n.Tf("t_sessions_meta_created_at", i18n.Args{"time": m.formatDateTimeMillisWithTZ(meta.CreatedAt)})).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted))
									}
									ui.Text(i18n.Tf("t_sessions_meta_last_active", i18n.Args{"time": m.formatDateTimeWithRelative(meta.LastActiveAt, true)})).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted))
									if meta.TotalInputTokens > 0 || meta.TotalOutputTokens > 0 {
										ui.Text(i18n.Tf("t_sessions_meta_tokens_io", i18n.Args{
											"in":  uikit.FormatTokens(meta.TotalInputTokens),
											"out": uikit.FormatTokens(meta.TotalOutputTokens),
										})).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.Cyan))
									}
									ui.Spacer()
									uikit.RenderToggleChip(p, "sess-injected", i18n.T("t_sessions_action_show_injected"), m.showInjectedMsgs, func() {
										m.showInjectedMsgs = !m.showInjectedMsgs
										m.detailRev.Bump()
									})
								})

								if len(detail.Turns) > 1 {
									outlineLbl := i18n.Tf("t_sessions_outline_count", i18n.Args{"count": len(detail.Turns)})
									jumpToTurn := func(turnIdx, rawMsgIdx int) {
										m.activeTurnIdx = turnIdx
										m.detailSearch = ""
										if detailSearchSig.Peek() != "" {
											detailSearchSig.Set("")
										}
										target := m.derivedDetailTimeline(detail).RowIndexForRawMessage(rawMsgIdx)
										if msgList != nil && msgList.Valid() {
											msgList.ScrollTo(target, style.Start)
										}
										m.detailRev.Bump()
									}
									if m.outlineExpanded {
										ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
											ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
												ui.Text(outlineLbl).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true))
												ui.Spacer()
												uikit.RenderPillButton(p, "turn-collapse", uikit.IconArrowUp, i18n.T("t_sessions_outline_collapse"), true, func() {
													m.outlineExpanded = false
													m.detailRev.Bump()
												})
											})
											ui.ScrollView().Key("sess-turns-v-"+meta.Key).Style(style.Width(style.Fill), style.MaxHeight(108)).Children(func() {
												ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
													m.renderWindowedTurnChips(p, detail.Turns, jumpToTurn)
												})
											})
										})
									} else {
										ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
											ui.Text(outlineLbl).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true))
											ui.ScrollView().Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.Grow(1), style.MinWidth(0)).Key("sess-turns-h-" + meta.Key).Children(func() {
												ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
													m.renderWindowedTurnChips(p, detail.Turns, jumpToTurn)
												})
											})
											if len(detail.Turns) > 6 {
												uikit.RenderPillButton(p, "turn-expand", uikit.IconChevronDown, i18n.Tf("t_sessions_outline_expand", i18n.Args{"count": len(detail.Turns)}), false, func() {
													m.outlineExpanded = true
													m.detailRev.Bump()
												})
											}
										})
									}
								}
							})
						})
					}
				})
			})
		})

		// On-demand collapsible in-session search bar (collapsed by default to maximize message reading viewport)
		ui.Show(func() bool {
			m.detailRev.Track()
			return m.detailSearchOpen || strings.TrimSpace(detailSearchSig.Get()) != ""
		}, func() {
			ui.Row().Key("sess-in-search-bar").Style(style.Width(style.Fill), style.Padding(6, 12), style.Gap(7), style.Align(style.Center), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Height(28), style.Padding(0, 9), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.Gap(6)).Children(func() {
					ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.TextMuted), style.NoShrink(true))
					searchInput = ui.TextInputBase(detailSearchSig).
						Placeholder(i18n.T("t_sessions_in_search_placeholder"))
					searchInput.
						Key("sess-in-search").
						Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11.5)), style.TextColor(p.Text)).
						Label(i18n.T("t_sessions_in_search_placeholder"))
				})
				type searchMetaKey struct {
					detailRev    uint64
					q            string
					showInjected bool
					viewMode     sessions.ReaderViewMode
				}
				ui.DynamicOn(func() searchMetaKey {
					return searchMetaKey{
						detailRev:    m.detailRev.Get(),
						q:            detailSearchSig.Get(),
						showInjected: m.showInjectedMsgs,
						viewMode:     m.ReaderViewMode(),
					}
				}, func(_ searchMetaKey) {
					if m.sessionDetail == nil {
						return
					}
					timeline := m.derivedDetailTimeline(m.sessionDetail)
					if timeline.Query != "" {
						bg, fg := p.AccentSoft, p.Accent
						if timeline.MatchedMsgs == 0 {
							bg, fg = p.WarningSoft, p.Warning
						}
						uikit.RenderBadge(p, bg, fg, i18n.Tf("t_sessions_in_search_matches", i18n.Args{
							"matched": timeline.MatchedMsgs,
							"total":   timeline.TotalPairedMsgs,
						}))
						if timeline.HiddenProcessHits > 0 {
							uikit.RenderBadge(p, p.CyanSoft, p.Cyan, i18n.Tf("t_sessions_in_search_proc_hits", i18n.Args{
								"count": timeline.HiddenProcessHits,
							}))
						}
						uikit.RenderPillButton(p, "sess-in-search-clear", uikit.IconClose, i18n.T("t_sessions_in_search_clear"), false, func() {
							m.detailSearch = ""
							detailSearchSig.Set("")
							m.detailRev.Bump()
						})
					}
				})
				uikit.RenderIconButton(p, "sess-in-search-close", uikit.IconClose, i18n.T("t_common_close"), false, func() {
					m.detailSearchOpen = false
					m.detailSearch = ""
					detailSearchSig.Set("")
					m.detailRev.Bump()
				})
			})
		})

		ui.Show(func() bool {
			_ = m.detailRev.Get()
			_ = detailSearchSig.Get()
			if m.sessionDetail == nil {
				return true
			}
			return len(m.derivedDetailTimeline(m.sessionDetail).Rows) == 0
		}, func() {
			m.msgList = nil
			ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				type emptyKey struct {
					detailRev uint64
					q         string
				}
				ui.DynamicOn(func() emptyKey {
					return emptyKey{detailRev: m.detailRev.Get(), q: detailSearchSig.Get()}
				}, func(_ emptyKey) {
					lblKey := "t_sessions_detail_no_messages"
					if strings.TrimSpace(m.detailSearch) != "" {
						lblKey = "t_sessions_in_search_empty"
					}
					ui.Text(i18n.T(lblKey)).Style(style.FontSize(p.FS(13)), style.TextColor(p.TextMuted))
				})
			})
		}, func() {
			msgRows := func() []sessionMsgRowItem {
				_ = m.detailRev.Get()
				_ = detailSearchSig.Get()
				if m.sessionDetail == nil {
					return nil
				}
				d := m.sessionDetail
				timeline := m.derivedDetailTimeline(d)
				tz := m.cfg().NormalizedTimeZone()
				tb := m.relTimeBucket
				loc := m.effectiveLocale()
				out := make([]sessionMsgRowItem, len(timeline.Rows))
				for i, row := range timeline.Rows {
					rk := fmt.Sprintf("%s-%s-%s-%s", d.Meta.Key, timeline.Mode, row.Key, timeline.Query)
					if row.Kind == sessions.ReaderRowProcessGroup && row.ProcessGroup != nil {
						st := row.ProcessGroup.Stats
						rk = fmt.Sprintf("%s-%d-%d-%d-%d-%d-%d-%d-%t-%s", rk,
							st.ToolCalls, st.EditedFiles, st.LinesAdded, st.LinesRemoved,
							st.ThinkingBlocks, st.SystemEvents, st.ErrorCount, st.Interrupted, loc)
					}
					out[i] = sessionMsgRowItem{
						rowKey:            rk,
						sessKey:           d.Meta.Key,
						row:               row,
						searchHighlighted: timeline.Query != "",
						timeZone:          tz,
						relTimeBucket:     tb,
						locale:            loc,
					}
				}
				return out
			}
			msgList = ui.List(msgRows, func(it sessionMsgRowItem) string { return it.rowKey }, func(it sessionMsgRowItem, _ ui.ListRow) {
				switch it.row.Kind {
				case sessions.ReaderRowProcessGroup:
					if it.row.ProcessGroup != nil {
						m.renderSessionProcessGroupHeader(p, it.sessKey, it.row.ProcessGroup)
					}
				case sessions.ReaderRowProcessBlock:
					if it.row.ProcessItem != nil {
						m.renderSessionProcessBlockRow(p, it.sessKey, it.row.ProcessItem)
					}
				default:
					m.renderSessionMessageCard(p, it.sessKey, it.row, it.searchHighlighted)
				}
			}).KeepOffset(true)
			msgList.Key("sess-msg-list").Style(style.Grow(1), style.MinHeight(0), style.Padding(12, 16), style.Gap(10))
			m.msgList = msgList
		})
	})
}

func (m *Module) toggleProcessGroup(sessKey, groupID string) {
	if m.expandedGroups == nil {
		m.expandedGroups = make(map[string]bool)
	}
	groupKey := sessKey + ":" + groupID
	if m.expandedGroups[groupKey] {
		delete(m.expandedGroups, groupKey)
	} else {
		m.expandedGroups[groupKey] = true
	}
	m.expandedGroupsRev++
	if m.msgList != nil && m.msgList.Valid() {
		m.msgList.HoldPlace()
	}
	m.detailRev.Bump()
}

func (m *Module) renderSessionProcessGroupHeader(p uikit.Palette, sessKey string, grp *sessions.ReaderProcessGroup) {
	groupKey := sessKey + ":" + grp.ID
	stats := grp.Stats

	var parts []string
	if stats.ToolCalls > 0 {
		parts = append(parts, i18n.Tn("t_sessions_proc_tools", stats.ToolCalls, nil))
	}
	if stats.EditedFiles > 0 {
		parts = append(parts, i18n.Tn("t_sessions_proc_files", stats.EditedFiles, nil))
	}
	if stats.ThinkingBlocks > 0 {
		parts = append(parts, i18n.Tn("t_sessions_proc_thinking", stats.ThinkingBlocks, nil))
	}
	if stats.SystemEvents > 0 && (len(parts) == 0 || (stats.ToolCalls == 0 && stats.ThinkingBlocks == 0)) {
		parts = append(parts, i18n.Tn("t_sessions_proc_events", stats.SystemEvents, nil))
	}
	if len(parts) == 0 && len(grp.Items) > 0 {
		parts = append(parts, i18n.Tn("t_sessions_proc_events", len(grp.Items), nil))
	}
	summaryText := strings.Join(parts, " · ")

	dotCol := p.TextMuted.Alpha(0.6)
	if stats.ErrorCount > 0 {
		dotCol = p.Danger
	} else if stats.Interrupted {
		dotCol = p.Warning
	} else if stats.EditedFiles > 0 {
		dotCol = p.Accent
	} else if stats.ToolCalls > 0 {
		dotCol = p.Cyan
	} else if stats.ThinkingBlocks > 0 {
		dotCol = p.Purple
	}

	isExpanded := func() bool {
		_ = m.detailRev.Get()
		return m.expandedGroups[groupKey]
	}

	hdr := ui.ButtonBase().Key("pgrp-btn-"+groupKey).Style(
		style.Width(style.Fill), style.Padding(5, 10), style.Radius(9),
		style.Align(style.Center), style.Gap(7), style.Cursor(style.CursorPointer),
		style.BorderWidth(1), uikit.ControlMotion,
		style.Background(func() style.Color {
			if isExpanded() {
				return p.SurfaceSub
			}
			return p.SurfaceSub.Alpha(0.72)
		}),
		style.BorderColor(func() style.Color {
			if isExpanded() {
				return p.Border
			}
			return style.Transparent
		}),
		style.Hover(style.Background(p.CardHover), style.BorderColor(p.Border)),
	).Label(i18n.T("t_sessions_proc_summary_aria"))
	hdr.Children(func() {
		ui.Show(isExpanded, func() {
			ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(11, 11), style.TextColor(p.TextMuted), style.NoShrink(true))
		}, func() {
			ui.Icon(uikit.IconChevronRight).Style(uikit.SizeAttr(11, 11), style.TextColor(p.TextMuted), style.NoShrink(true))
		})
		ui.Box().Style(uikit.SizeAttr(6, 6), style.Radius(99), style.Background(dotCol), style.NoShrink(true))
		if summaryText != "" {
			ui.Text(summaryText).Style(
				style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(500))),
				style.FontFeatures("tnum"), style.TextColor(p.TextSecondary),
				style.SingleLine(true), style.MinWidth(0), style.Shrink(1),
			)
		}
		if stats.LinesAdded > 0 || stats.LinesRemoved > 0 {
			ui.Row().Style(style.Align(style.Center), style.Gap(4), style.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {
				if stats.LinesAdded > 0 {
					ui.Textf("+%d", stats.LinesAdded).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.Success), style.NoShrink(true))
				}
				if stats.LinesRemoved > 0 {
					ui.Textf("-%d", stats.LinesRemoved).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.Danger), style.NoShrink(true))
				}
			})
		}
		ui.Spacer()
		if stats.ErrorCount > 0 {
			uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.Tf("t_sessions_proc_errors", i18n.Args{"count": stats.ErrorCount}))
		}
		if stats.Interrupted {
			uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_sessions_proc_interrupted"))
		}
	})
	hdr.OnClick(func() {
		m.toggleProcessGroup(sessKey, grp.ID)
	})
}

// renderSessionProcessBlockRow 将展开的过程胶囊内的单个过程块渲染为外层虚拟列表的独立行，
// 避免长工具调用链路（200+ 步）在单行内同步构建全部控件。
func (m *Module) renderSessionProcessBlockRow(p uikit.Palette, sessKey string, item *sessions.ReaderProcessItem) {
	blkKey := fmt.Sprintf("%s-r%d-b%d", sessKey, item.RawMsgIdx, item.RawBlockIdx)
	padBottom := float32(0)
	if item.IsLast {
		padBottom = 4
	}
	ui.Column().Key("pblk-"+blkKey).Selectable().Style(
		style.Width(style.Fill),
		style.Padding(style.Pad(0, 0, padBottom, 12).Logical()),
		style.BorderColor(p.Divider),
		style.BorderWidth(style.Pad(0, 0, 0, 2).Logical()),
	).Children(func() {
		m.renderSessionBlock(p, blkKey, item.Role, item.Block, false, true)
	})
}

func (m *Module) renderSessionMessageCard(p uikit.Palette, sessKey string, row sessions.ReaderRow, searchHighlighted bool) {
	msg := row.Message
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

	ui.Column().Key(fmt.Sprintf("msg-%s-%s", sessKey, row.Key)).Selectable().Style(style.Width(style.Fill), style.Padding(12, 14), style.Gap(8), style.Radius(11), style.Background(cardBg), style.BorderWidth(1), style.BorderColor(borderCol)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {

			ui.Text(roleLabel).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(roleCol), style.SingleLine(true), style.NoShrink(true))
			if searchHighlighted {
				m.renderSearchMatchBadges(p, row.SearchMatchKind)
			}
			if msg.TurnID != "" {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, msg.TurnID)
			}
			if msg.Injected {
				uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_sessions_badge_injected"))
			}
			if msg.Meta != nil && msg.Meta.Model != "" {

				ui.Text(msg.Meta.Model).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.SingleLine(true), style.MinWidth(0), style.Shrink(1)).Direction(ui.LeftToRight)
			}
			ui.Spacer()
			if msg.Timestamp > 0 {
				ui.Text(m.formatDateTimeWithRelative(msg.Timestamp, false)).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true))
			}
		})

		if len(msg.Blocks) == 0 && strings.TrimSpace(msg.PlainText) != "" {
			if isUser {
				ui.Text(msg.PlainText).Selectable().Style(style.FontSize(p.FS(13)), style.TextColor(p.Text))
			} else if msg.Role == "tool" {
				ui.Box().Selectable().Style(style.Width(style.Fill), style.Padding(8, 10), style.Radius(8), style.Background(p.CodeBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
					ui.Text(msg.PlainText).Selectable().Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).Direction(ui.LeftToRight)
				})
			} else {
				markdown.View(msg.PlainText, m.markdownOptions(p))
			}
		} else {
			persistExpand := !searchHighlighted
			for bi, blk := range msg.Blocks {
				rawBlkIdx := bi
				if bi < len(row.RawBlockIndices) {
					rawBlkIdx = row.RawBlockIndices[bi]
				}
				blkKey := fmt.Sprintf("%s-r%d-b%d", sessKey, row.RawMsgStartIdx, rawBlkIdx)
				if searchHighlighted {
					blkKey = fmt.Sprintf("%s-s%d-b%d", sessKey, row.RawMsgStartIdx, rawBlkIdx)
				}
				autoExp := row.AutoExpandBlocks != nil && row.AutoExpandBlocks[bi]
				m.renderSessionBlock(p, blkKey, msg.Role, blk, autoExp, persistExpand)
			}
		}

		if msg.Meta != nil && (msg.Meta.InputTokens > 0 || msg.Meta.OutputTokens > 0) {

			ui.Row().Style(style.Gap(10), style.Padding(4, 0, 0, 0), style.BorderColor(p.Divider), style.Wrap(true), style.BorderWidth(1, 0, 0, 0)).Children(func() {

				ui.Text(i18n.Tf("t_sessions_usage_in_out", i18n.Args{
					"in":  uikit.FormatTokens(msg.Meta.InputTokens),
					"out": uikit.FormatTokens(msg.Meta.OutputTokens),
				})).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.Cyan))
				if msg.Meta.CacheReadTokens > 0 {

					ui.Text(i18n.Tf("t_sessions_usage_cache", i18n.Args{"count": uikit.FormatTokens(msg.Meta.CacheReadTokens)})).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.Success))
				}
				if msg.Meta.ReasoningTokens > 0 {

					ui.Text(i18n.Tf("t_sessions_usage_think", i18n.Args{"count": uikit.FormatTokens(msg.Meta.ReasoningTokens)})).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.Purple))
				}
				if msg.Meta.CostUSD > 0 {

					ui.Textf("$%.4f", msg.Meta.CostUSD).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.Success)).Direction(ui.LeftToRight)
				}
				if msg.Meta.StopReason != "" {
					ui.Spacer()

					ui.Text(msg.Meta.StopReason).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
				}
			})
		}
	})
}

func (m *Module) renderSearchMatchBadges(p uikit.Palette, kind sessions.ReaderSearchMatchKind) {
	if !kind.HasProcessHit() || kind&sessions.SearchMatchDialogue != 0 {
		uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_sessions_in_search_badge_match"))
	}
	if kind&sessions.SearchMatchTool != 0 {
		uikit.RenderBadge(p, p.CyanSoft, p.Cyan, i18n.T("t_sessions_in_search_hit_tool"))
	}
	if kind&sessions.SearchMatchOutput != 0 {
		uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_sessions_in_search_hit_output"))
	}
	if kind&sessions.SearchMatchThinking != 0 {
		uikit.RenderBadge(p, p.PurpleSoft, p.Purple, i18n.T("t_sessions_in_search_hit_thinking"))
	}
	if kind&sessions.SearchMatchSystem != 0 {
		uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_sessions_in_search_hit_system"))
	}
}

func (m *Module) renderSessionBlock(p uikit.Palette, key string, role string, blk sessions.SessionBlock, autoExpand bool, persistExpand bool) {
	switch blk.Type {
	case sessions.BlockText:
		switch role {
		case "user":
			ui.Text(blk.Text).Selectable().Style(style.FontSize(p.FS(13)), style.TextColor(p.Text))
		case "tool":
			ui.Box().Selectable().Style(style.Width(style.Fill), style.Padding(8, 10), style.Radius(8), style.Background(p.CodeBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
				ui.Text(blk.Text).Selectable().Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).Direction(ui.LeftToRight)
			})
		case "system":
			ui.Text(blk.Text).Selectable().Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary))
		default:
			markdown.View(blk.Text, m.markdownOptions(p))
		}

	case sessions.BlockThinking:
		hasSummary := strings.TrimSpace(blk.Summary) != ""
		hasText := strings.TrimSpace(blk.Text) != ""
		canExpand := !blk.Redacted && (hasText || hasSummary)
		initExp := false
		if canExpand {
			if persistExpand {
				initExp = m.expandedBlocks[key] || autoExpand
			} else {
				initExp = autoExpand
			}
		}
		expSig := ui.NewSignal(initExp)

		ui.Column().Selectable().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(6), style.Radius(8), style.Background(p.PurpleSoft), style.BorderWidth(1), style.BorderColor(p.Purple.Alpha(0.28))).Children(func() {
			hdr := ui.ButtonBase().Key("thk-"+key).Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6), style.Cursor(style.CursorPointer)).Label(i18n.T("t_sessions_block_toggle_thinking_aria"))
			hdr.Children(func() {
				ui.Show(expSig.Get, func() {
					ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Purple), style.NoShrink(true))
				}, func() {
					ui.Icon(uikit.IconChevronRight).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Purple), style.NoShrink(true))
				})
				title := i18n.T("t_sessions_block_thinking")
				if blk.Redacted {
					title = i18n.T("t_sessions_block_thinking_redacted")
				} else if hasSummary {
					title = i18n.Tf("t_sessions_block_thinking_summary", i18n.Args{"summary": blk.Summary})
				}

				ui.Text(title).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Purple), style.Grow(1), style.SingleLine(true))
			})
			hdr.OnClick(func() {
				if canExpand {
					next := !expSig.Peek()
					if persistExpand {
						m.expandedBlocks[key] = next
					}
					expSig.Set(next)
				}
			})

			ui.Show(func() bool {
				return !blk.Redacted && expSig.Get() && (hasText || hasSummary)
			}, func() {
				if hasSummary {
					ui.Text(blk.Summary).Selectable().Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
				}
				if hasText {
					ui.Text(blk.Text).Selectable().Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary))
				}
			})
		})

	case sessions.BlockToolCall, sessions.BlockToolResult, sessions.BlockDiff:
		initExp := autoExpand
		if persistExpand {
			initExp = m.expandedBlocks[key] || autoExpand
		}
		expSig := ui.NewSignal(initExp)
		kindLabel := strings.ToUpper(string(blk.ToolKind))
		if kindLabel == "" {
			if blk.Type == sessions.BlockDiff || blk.Diff != nil {
				kindLabel = "DIFF"
			} else {
				kindLabel = "TOOL"
			}
		}

		ui.Column().Selectable().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(6), style.Radius(8), style.Background(p.CodeBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
			hdr := ui.ButtonBase().Key("tc-"+key).Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(7), style.Cursor(style.CursorPointer)).Label(i18n.T("t_sessions_block_tool_call_aria"))
			hdr.Children(func() {
				ui.Show(expSig.Get, func() {
					ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(11.5, 11.5), style.TextColor(p.TextMuted), style.NoShrink(true))
				}, func() {
					ui.Icon(uikit.IconChevronRight).Style(uikit.SizeAttr(11.5, 11.5), style.TextColor(p.TextMuted), style.NoShrink(true))
				})
				uikit.RenderBadge(p, p.CyanSoft, p.Cyan, kindLabel)
				title := firstNonEmpty(blk.Title, blk.ToolName, i18n.T("t_sessions_block_tool_output_default"))

				titleEl := ui.Text(title).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.MonoFW(600))), style.Font(p.Mono()), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
				if blk.Title != "" || blk.ToolName != "" {
					titleEl.Direction(ui.LeftToRight)
				}
				if blk.Diff != nil {
					ui.Textf("+%d", blk.Diff.Added).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.Success), style.NoShrink(true)).Direction(ui.LeftToRight)
					ui.Textf("-%d", blk.Diff.Removed).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.Danger), style.NoShrink(true)).Direction(ui.LeftToRight)
				}
				if blk.DurationMs > 0 {
					ui.Textf("%dms", blk.DurationMs).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.Cyan), style.NoShrink(true)).Direction(ui.LeftToRight)
				}
				if blk.Status == "error" {
					uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_sessions_block_error_badge"))
				} else if blk.Status == "interrupted" {
					uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_sessions_block_interrupted_badge"))
				}
			})
			hdr.OnClick(func() {
				next := !expSig.Peek()
				if persistExpand {
					m.expandedBlocks[key] = next
				}
				expSig.Set(next)
			})

			ui.Show(expSig.Get, func() {
				if blk.Detail != "" {
					ui.Text(blk.Detail).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
				}
				if blk.Diff != nil {
					m.renderSessionDiffBlock(p, key, blk)
				}
				if blk.InputPreview != "" {
					ui.Text(i18n.Tf("t_sessions_block_input_preview", i18n.Args{"content": blk.InputPreview})).Selectable().Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
				}
				if blk.OutputPreview != "" {
					ui.Text(i18n.Tf("t_sessions_block_output_preview", i18n.Args{"content": blk.OutputPreview})).Selectable().Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).Direction(ui.LeftToRight)
				}
			})
		})

	default:
		if blk.Text != "" {
			if role == "user" && blk.Status == "" {
				ui.Text(blk.Text).Selectable().Style(style.FontSize(p.FS(12.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(600))), style.TextColor(p.Accent))
				return
			}
			col := p.TextMuted
			if blk.Status == "error" {
				col = p.Danger
			} else if blk.Status == "interrupted" {
				col = p.Warning
			}
			ui.Text(blk.Text).Selectable().Style(style.FontSize(p.FS(12)), style.TextColor(col))
		}
	}
}

func (m *Module) renderSessionDiffBlock(p uikit.Palette, key string, blk sessions.SessionBlock) {
	diff := blk.Diff
	paths := diff.Paths()
	// OpenCode 独立 patch 的预览本身就是路径清单。
	showPreview := !(blk.Type == sessions.BlockDiff && len(diff.Files) > 0) && strings.TrimSpace(diff.Preview) != ""
	if len(paths) == 0 && !showPreview {
		return
	}
	if q := strings.ToLower(strings.TrimSpace(m.detailSearch)); q != "" && len(paths) > 1 {
		var matches []string
		for _, path := range paths {
			if strings.Contains(strings.ToLower(path), q) {
				matches = append(matches, path)
			}
		}
		if len(matches) > 0 {
			paths = matches
		}
	}

	ui.Column().Key("sdiff-"+key).Selectable().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(5), style.Radius(7), style.Background(p.Canvas), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {

		const pageSize = 6
		renderPaths := func(start int) {
			for i, path := range paths[start:min(start+pageSize, len(paths))] {
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
					ui.Icon(uikit.IconFile).Style(uikit.SizeAttr(12, 12), style.TextColor(p.Cyan), style.NoShrink(true))
					ui.Text(path).Selectable().Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(600))), style.TextColor(p.Text), style.Grow(1), style.MinWidth(0)).Direction(ui.LeftToRight)
					uikit.RenderCopyPillButton(p, fmt.Sprintf("sdiff-path-%s-%d", key, start+i), i18n.T("t_common_copy"), i18n.T("t_sessions_diff_file_label"), path, m.copyToClipboard)
				})
			}
		}
		if len(paths) <= pageSize {
			renderPaths(0)
		} else {
			offset := ui.NewSignal(0)
			ui.DynamicOn(offset.Get, func(start int) {
				renderPaths(start)
				ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
					if start > 0 {
						uikit.RenderPillButton(p, "sdiff-prev-"+key, uikit.IconArrowUp, i18n.T("t_codews_preview_prev_page"), false, func() { offset.Set(start - pageSize) })
					}
					ui.Textf("%d–%d / %d", start+1, min(start+pageSize, len(paths)), len(paths)).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
					if start+pageSize < len(paths) {
						uikit.RenderPillButton(p, "sdiff-next-"+key, uikit.IconChevronDown, i18n.T("t_codews_preview_next_page"), false, func() { offset.Set(start + pageSize) })
					}
				})
			})
		}
		if !showPreview {
			return
		}
		lines := strings.Split(strings.ReplaceAll(diff.Preview, "\r\n", "\n"), "\n")
		const maxLines = 180
		truncated := 0
		if len(lines) > maxLines {
			truncated = len(lines) - maxLines
			lines = lines[:maxLines]
		}

		ui.Column().Style(style.Width(style.Fill), style.Padding(5, 6), style.Gap(1), style.Radius(6), style.Background(p.CodeBg)).Direction(ui.LeftToRight).Children(func() {

			for _, ln := range lines {
				bg := style.Transparent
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
				rowAttrs := []style.Attr{style.Width(style.Fill), style.Padding(1, 5), style.Radius(3)}
				if bg != style.Transparent {
					rowAttrs = append(rowAttrs, style.Background(bg))
				}
				ui.Box().Style(rowAttrs...).Children(func() {
					ui.Text(ln).Selectable().Style(style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontSize(p.FS(11)), style.TextColor(fg)).Direction(ui.LeftToRight)
				})
			}
			if truncated > 0 {

				ui.Text(i18n.Tf("t_sessions_diff_truncated", i18n.Args{"count": truncated})).
					Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.Padding(4, 5, 0, 5))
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

func readerViewModeIndex(mode sessions.ReaderViewMode) int {
	if sessions.NormalizeReaderViewMode(string(mode)) == sessions.ReaderViewFull {
		return 1
	}
	return 0
}

func readerViewModeFromIndex(idx int) sessions.ReaderViewMode {
	if idx == 1 {
		return sessions.ReaderViewFull
	}
	return sessions.ReaderViewDialogue
}

func (m *Module) loadReaderPrefsFromConfig() {
	cfg := m.cfg()
	sec, err := appcfg.DecodeSection[sessionsReaderConfig](&cfg, sessionsConfigSection)
	if err != nil {
		m.readerViewMode = sessions.ReaderViewDialogue
		return
	}
	m.readerViewMode = sessions.NormalizeReaderViewMode(sec.ReaderViewMode)
}

// ReaderViewMode returns the active session conversation reader view mode.
func (m *Module) ReaderViewMode() sessions.ReaderViewMode {
	return sessions.NormalizeReaderViewMode(string(m.readerViewMode))
}

// SetReaderViewMode switches between dialogue and full reader view modes, preserves
// the approximate scroll anchor, and persists the preference under [modules.sessions].
func (m *Module) SetReaderViewMode(mode sessions.ReaderViewMode) {
	next := sessions.NormalizeReaderViewMode(string(mode))
	if m.readerViewMode == next {
		return
	}
	anchorRawIdx := -1
	if m.sessionDetail != nil && m.msgList != nil && m.msgList.Valid() {
		curTimeline := m.derivedDetailTimeline(m.sessionDetail)
		if firstVis, lastVis := m.msgList.Visible(); lastVis >= firstVis && firstVis > 0 && firstVis < len(curTimeline.Rows) {
			anchorRawIdx = curTimeline.Rows[firstVis].RawMsgStartIdx
		}
	}
	m.readerViewMode = next
	if m.host != nil && !m.isDemo() {
		m.host.UpdateConfig(func(cfg *appcfg.Config) {
			_ = appcfg.EncodeSection(cfg, sessionsConfigSection, sessionsReaderConfig{
				ReaderViewMode: string(next),
			})
		})
		m.host.SaveConfigAsync()
	}
	if anchorRawIdx >= 0 && m.sessionDetail != nil && m.msgList != nil && m.msgList.Valid() {
		nextTimeline := m.derivedDetailTimeline(m.sessionDetail)
		target := nextTimeline.RowIndexForRawMessage(anchorRawIdx)
		m.msgList.ScrollTo(target, style.Start)
	}
	m.detailRev.Bump()
}

func (m *Module) derivedDetailTimeline(detail *sessions.SessionDetail) sessions.ReaderTimeline {
	key := detailTimelineMemoKey{
		sessionKey:        detail.Meta.Key,
		detailPtr:         detail,
		msgCount:          len(detail.Messages),
		viewMode:          m.ReaderViewMode(),
		showInjectedMsgs:  m.showInjectedMsgs,
		detailSearch:      m.detailSearch,
		expandedGroupsRev: m.expandedGroupsRev,
	}
	return m.detailTimelineMemo.Get(key, func() sessions.ReaderTimeline {
		var expanded map[string]bool
		if key.viewMode == sessions.ReaderViewDialogue && strings.TrimSpace(key.detailSearch) == "" && len(m.expandedGroups) > 0 {
			prefix := key.sessionKey + ":"
			for fullKey, on := range m.expandedGroups {
				if on && strings.HasPrefix(fullKey, prefix) {
					if expanded == nil {
						expanded = make(map[string]bool)
					}
					expanded[strings.TrimPrefix(fullKey, prefix)] = true
				}
			}
		}
		return sessions.BuildReaderTimeline(detail.Messages, sessions.ReaderTimelineOptions{
			Mode:           key.viewMode,
			ShowInjected:   key.showInjectedMsgs,
			SearchQuery:    key.detailSearch,
			ExpandedGroups: expanded,
		})
	})
}

func (m *Module) renderWindowedTurnChips(p uikit.Palette, turns []sessions.TurnAnchor, jumpToTurn func(turnIdx, rawMsgIdx int)) {
	const (
		turnWindowThreshold = 60
		turnWindowSpan      = 48
	)
	renderChip := func(i int, active bool) {
		turn := turns[i]
		label := fmt.Sprintf("T%d %s", i+1, uikit.TruncateText(turn.Title, 18))
		uikit.RenderToggleChip(p, fmt.Sprintf("turn-%d", i), label, active, func() {
			jumpToTurn(i, turn.MessageIndex)
		})

	}
	n := len(turns)
	if n <= turnWindowThreshold {
		for i := range turns {
			renderChip(i, i == m.activeTurnIdx && n > 1 && m.activeTurnIdx > 0)
		}
		return
	}
	anchor := m.activeTurnIdx
	if anchor < 0 {
		anchor = 0
	}
	if anchor >= n {
		anchor = n - 1
	}
	half := turnWindowSpan / 2
	winStart := anchor - half
	if winStart < 0 {
		winStart = 0
	}
	winEnd := winStart + turnWindowSpan
	if winEnd > n {
		winEnd = n
		winStart = n - turnWindowSpan
		if winStart < 0 {
			winStart = 0
		}
	}

	if winStart > 0 {
		renderChip(0, anchor == 0)
		if winStart > 1 {

			ui.Text("...").Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.NoShrink(true))
		}
	}
	for i := winStart; i < winEnd; i++ {
		renderChip(i, i == anchor)
	}

	if winEnd < n {
		if winEnd < n-1 {

			ui.Text("...").Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.NoShrink(true))
		}
		renderChip(n-1, anchor == n-1)
	}
}

func (m *Module) markdownOptions(p uikit.Palette) *markdown.Options {
	key := markdownOptsMemoKey{
		dark:           p.Dark,
		presetID:       p.PresetID,
		fontScale:      p.FontScale,
		fontWeight:     p.FontWeight,
		monoFont:       p.MonoFont,
		monoFontWeight: p.MonoFontWeight,
		locale:         m.effectiveLocale(),
	}
	return m.markdownOptsMemo.Get(key, func() *markdown.Options {
		return uikit.MarkdownOptions(p, uikit.MarkdownCodeLabels{
			Copy:            i18n.T("t_md_code_copy"),
			Copied:          i18n.T("t_md_code_copied"),
			PasteToTerminal: i18n.T("t_md_code_paste_terminal"),
			RunInTerminal:   i18n.T("t_md_code_run_terminal"),
		}, uikit.MarkdownCodeCallbacks{
			OnPaste: m.pasteMarkdownCodeToTerminal,
			OnRun:   m.runMarkdownCodeInTerminal,
		})
	})
}

func (m *Module) pasteMarkdownCodeToTerminal(code string) {
	clean := strings.TrimRight(code, "\r\n")
	if strings.TrimSpace(clean) == "" || m.host == nil {
		return
	}
	if dp, ok := host.LookupService[host.TerminalCommandDispatchPort](m.host.Services()); ok && dp != nil {
		if dp.PasteIntoActiveTerminal(clean) {
			return
		}
	}
	if bus := m.host.Events(); bus != nil {
		uistore.Publish(bus, host.TerminalPasteRequestEvent{Text: clean})
	}
}

func (m *Module) runMarkdownCodeInTerminal(code string) {
	clean := strings.TrimRight(code, "\r\n")
	if strings.TrimSpace(clean) == "" || m.host == nil {
		return
	}
	if dp, ok := host.LookupService[host.TerminalCommandDispatchPort](m.host.Services()); ok && dp != nil {
		if dp.RunInNewTerminal(clean) {
			return
		}
	}
	req := host.TerminalLaunchRequest{
		Title:   uikit.TruncateText(strings.Join(strings.Fields(clean), " "), 36),
		Command: clean,
	}
	if tp, ok := host.LookupService[host.TerminalPort](m.host.Services()); ok && tp != nil {
		if err := tp.Open(req); err == nil {
			return
		}
	}
	if tp := m.host.Terminal(); tp != nil {
		_ = tp.Open(req)
	}
}
