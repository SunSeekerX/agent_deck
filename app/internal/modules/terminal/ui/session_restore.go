package ui

import (
	"bytes"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	envscan "agent_deck/internal/core/env"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
)

func (m *Module) terminalSessionStateDir() string {
	if m.host != nil {
		if root := strings.TrimSpace(m.host.Layout().Root); root != "" {
			return filepath.Join(root, "state")
		}
		if dd := strings.TrimSpace(m.host.DataDir()); dd != "" {
			return filepath.Join(dd, "state")
		}
	}
	return ""
}

func (m *Module) terminalSessionStateStore() *termkit.SessionStateStore {
	dir := m.terminalSessionStateDir()
	if dir == "" {
		return nil
	}
	return termkit.NewSessionStateStore(dir)
}

func cloneSplitTreeExcluding(node *termkit.SplitNode, excluded map[string]bool) *termkit.SplitNode {
	if node == nil {
		return nil
	}
	if node.IsLeaf() {
		if node.PaneID == "" || excluded[node.PaneID] {
			return nil
		}
		return termkit.NewLeaf(node.PaneID)
	}
	first := cloneSplitTreeExcluding(node.First, excluded)
	second := cloneSplitTreeExcluding(node.Second, excluded)
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	return &termkit.SplitNode{
		Axis:   node.Axis,
		Ratio:  node.Ratio,
		First:  first,
		Second: second,
	}
}

func copyCappedVTBufferTail(raw []byte, maxBytes int) []byte {
	if len(raw) == 0 || maxBytes <= 0 {
		return nil
	}
	tail := termkit.StripOSC633Sequences(raw)
	if len(tail) > maxBytes {
		tail = tail[len(tail)-maxBytes:]
		if nl := bytes.IndexByte(tail, '\n'); nl >= 0 && nl+1 < len(tail) {
			tail = tail[nl+1:]
		} else if cr := bytes.IndexByte(tail, '\r'); cr >= 0 && cr+1 < len(tail) {
			tail = tail[cr+1:]
		} else {
			for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
				tail = tail[1:]
			}
		}
	}
	if len(tail) == 0 {
		return nil
	}
	bufCopy := make([]byte, len(tail))
	copy(bufCopy, tail)
	return bufCopy
}

func extractPersistedPaneBuffer(pane *terminalPane, periodic bool) []byte {
	raw := extractPersistedPaneBufferRaw(pane, periodic)
	if len(raw) == 0 {
		return nil
	}
	// 落盘前彻底剥离全部 OSC 633 控制序列，防止 buf_*.vt 残留原始命令行与敏感赋值文本。
	return termkit.StripOSC633Sequences(raw)
}

func extractPersistedPaneBufferRaw(pane *terminalPane, periodic bool) []byte {
	if pane == nil || pane.Elevated || pane.IsDebugTap {
		return nil
	}
	if pane.LazyPending && len(pane.LazyFeed) > 0 {
		return copyCappedVTBufferTail(pane.LazyFeed, termkit.DefaultMaxPaneBufferBytes)
	}
	if periodic {
		// Periodic 5-minute saves run on the UI thread: never export multi-megabyte scrollback
		// via C-FFI when a pane's output has exceeded the 512 KiB restore cap.
		if pane.OutputPreview != nil && pane.OutputPreview.BytesWritten() > uint64(termkit.DefaultMaxPaneBufferBytes) {
			if raw := pane.OutputPreview.Bytes(); len(raw) > 0 {
				return copyCappedVTBufferTail(raw, termkit.DefaultMaxPaneBufferBytes)
			}
		}
		if pane.Term != nil {
			if pane.OutputPreview != nil {
				// Output is known to fit within the restore cap: bounded History() stays fast.
				if raw := pane.Term.History(); len(raw) > 0 {
					return copyCappedVTBufferTail(raw, termkit.DefaultMaxPaneBufferBytes)
				}
			} else {
				// Without OutputPreview volume tracking, use the bounded viewport Snapshot().
				if raw := pane.Term.Snapshot(); len(raw) > 0 {
					return copyCappedVTBufferTail(raw, termkit.DefaultMaxPaneBufferBytes)
				}
			}
		}
		if pane.OutputPreview != nil {
			if raw := pane.OutputPreview.Bytes(); len(raw) > 0 {
				return copyCappedVTBufferTail(raw, termkit.DefaultMaxPaneBufferBytes)
			}
		}
		return nil
	}
	if pane.Term != nil {
		if raw := pane.Term.History(); len(raw) > 0 {
			return copyCappedVTBufferTail(raw, termkit.DefaultMaxPaneBufferBytes)
		}
	}
	if pane.OutputPreview != nil {
		if raw := pane.OutputPreview.Bytes(); len(raw) > 0 {
			return copyCappedVTBufferTail(raw, termkit.DefaultMaxPaneBufferBytes)
		}
	}
	return nil
}

func (m *Module) buildPersistedPaneSpec(pane *terminalPane, sess *terminalSession, includeBuffer bool) (termkit.PersistedPaneSpec, []byte) {
	return m.buildPersistedPaneSpecOpts(pane, sess, includeBuffer, false)
}

func (m *Module) buildPersistedPaneSpecOpts(pane *terminalPane, sess *terminalSession, includeBuffer, periodic bool) (termkit.PersistedPaneSpec, []byte) {
	if pane == nil {
		return termkit.PersistedPaneSpec{}, nil
	}
	tabColor := ""
	agentID := ""
	if sess != nil {
		tabColor = sess.TabColor
		agentID = sess.AgentID
	}
	spec := termkit.PersistedPaneSpec{
		PaneID:     pane.ID,
		ProfileID:  pane.Profile.ID,
		Program:    pane.Profile.Program,
		Args:       append([]string(nil), pane.Profile.Args...),
		WorkDir:    pane.currentDir(),
		DisplayDir: pane.Spec.DisplayDir,
		Title:      pane.Title,
		AgentID:    agentID,
		EnvDistro:  firstNonEmpty(pane.Spec.Distro, pane.Profile.Distro, pane.Env.Distro),
		TabColor:   tabColor,
		Elevated:   pane.Elevated,
	}
	// 安全与模式边界：
	//   - 提权窗格与调试分屏绝不采集滚动缓冲与命令历史；
	//   - 仅在 includeBuffer == true（layout_and_content 或撤销关闭）时保存 RecentCommands，
	//     确保「仅恢复布局（layout）」模式零命令内容落盘。
	if !pane.Elevated && !pane.IsDebugTap && includeBuffer {
		if pane.LazyPending && len(pane.LazyHistory) > 0 {
			spec.RecentCommands = termkit.SanitizeWindowCommands(pane.LazyHistory, termkit.MaxWindowCommandHistory)
		} else if pane.HistoryRing != nil {
			spec.RecentCommands = pane.HistoryRing.ExportSafeCommands(termkit.MaxWindowCommandHistory)
		}
		return spec, extractPersistedPaneBuffer(pane, periodic)
	}
	return spec, nil
}

func (m *Module) buildPersistedSessionSpec(sess *terminalSession, order int, includeBuffers bool) (termkit.PersistedSessionSpec, map[string][]byte, bool) {
	return m.buildPersistedSessionSpecOpts(sess, order, includeBuffers, false)
}

func (m *Module) buildPersistedSessionSpecOpts(sess *terminalSession, order int, includeBuffers, periodic bool) (termkit.PersistedSessionSpec, map[string][]byte, bool) {
	if sess == nil || sess.IsService {
		return termkit.PersistedSessionSpec{}, nil, false
	}
	excluded := make(map[string]bool)
	for id, p := range sess.Panes {
		if p == nil || p.IsDebugTap {
			excluded[id] = true
		}
	}
	root := cloneSplitTreeExcluding(sess.Root, excluded)
	if root == nil {
		return termkit.PersistedSessionSpec{}, nil, false
	}
	ids := root.PaneIDs()
	if len(ids) == 0 {
		return termkit.PersistedSessionSpec{}, nil, false
	}
	panes := make([]termkit.PersistedPaneSpec, 0, len(ids))
	buffers := make(map[string][]byte, len(ids))
	for _, pid := range ids {
		p := sess.Panes[pid]
		if p == nil || p.IsDebugTap {
			continue
		}
		ps, buf := m.buildPersistedPaneSpecOpts(p, sess, includeBuffers, periodic)
		panes = append(panes, ps)
		if len(buf) > 0 {
			buffers[pid] = buf
		}
	}
	if len(panes) == 0 {
		return termkit.PersistedSessionSpec{}, nil, false
	}
	activeID := sess.ActivePaneID
	if excluded[activeID] || sess.Panes[activeID] == nil {
		activeID = panes[0].PaneID
	}
	title := strings.TrimSpace(sess.CustomTitle)
	if title == "" {
		title = strings.TrimSpace(sess.AutoTitle)
	}
	return termkit.PersistedSessionSpec{
		ID:           sess.ID,
		WorkspaceID:  sess.ProjectID,
		Title:        title,
		TabColor:     sess.TabColor,
		ActivePaneID: activeID,
		Root:         root,
		Panes:        panes,
		Pinned:       sess.Pinned,
		Order:        order,
	}, buffers, true
}

func (m *Module) capturePersistedTerminalLayout(includeBuffers bool) (termkit.PersistedTerminalLayout, map[string][]byte) {
	return m.capturePersistedTerminalLayoutOpts(includeBuffers, false)
}

func (m *Module) capturePersistedTerminalLayoutOpts(includeBuffers, periodic bool) (termkit.PersistedTerminalLayout, map[string][]byte) {
	layout := termkit.PersistedTerminalLayout{
		Version:         termkit.CurrentTerminalLayoutVersion,
		SavedAt:         time.Now().UTC(),
		ActiveSessionID: m.ws.ActiveSessionID,
	}
	allBuffers := make(map[string][]byte)
	order := 0
	collect := func(s *terminalSession) {
		ps, bufs, ok := m.buildPersistedSessionSpecOpts(s, order, includeBuffers, periodic)
		if !ok {
			return
		}
		layout.Sessions = append(layout.Sessions, ps)
		for k, v := range bufs {
			allBuffers[k] = v
		}
		order++
	}
	for _, s := range m.ws.Sessions {
		collect(s)
	}
	for _, entry := range m.ws.TearOutWindows {
		if entry != nil && entry.Session != nil {
			collect(entry.Session)
		}
	}
	return layout, allBuffers
}

// saveTerminalSessionStateSync 同步落盘终端会话布局与（按策略）非提权滚动缓冲。
func (m *Module) saveTerminalSessionStateSync() error {
	if m.isDemo() || !m.writable() {
		return nil
	}
	mode := m.cfg().Terminal.NormalizedSessionRestoreMode()
	if mode == "off" {
		return nil
	}
	store := m.terminalSessionStateStore()
	if store == nil {
		return nil
	}
	seq := m.sessionSaveSeq.Add(1)
	layout, buffers := m.capturePersistedTerminalLayout(mode == "layout_and_content")
	m.sessionSaveMu.Lock()
	defer m.sessionSaveMu.Unlock()
	if seq != m.sessionSaveSeq.Load() {
		return nil
	}
	histErr := m.saveCommandHistoryStoreSync()
	saveErr := store.SaveLayoutAndBuffers(layout, buffers, termkit.DefaultMaxPaneBufferBytes)
	if saveErr != nil {
		return saveErr
	}
	return histErr
}

// saveTerminalSessionStateAsync 在 UI 线程采集快照后于后台协程无锁落盘（供 OnTick 5 分钟周期落盘）。
func (m *Module) saveTerminalSessionStateAsync() {
	if m.isDemo() || !m.writable() || m.quitting {
		return
	}
	mode := m.cfg().Terminal.NormalizedSessionRestoreMode()
	if mode == "off" {
		return
	}
	store := m.terminalSessionStateStore()
	if store == nil {
		return
	}
	if !m.sessionPersisting.CompareAndSwap(false, true) {
		return
	}
	seq := m.sessionSaveSeq.Add(1)
	layout, buffers := m.capturePersistedTerminalLayoutOpts(mode == "layout_and_content", true)
	m.saveCommandHistoryStoreAsync()
	go func() {
		defer m.sessionPersisting.Store(false)
		m.sessionSaveMu.Lock()
		defer m.sessionSaveMu.Unlock()
		if seq != m.sessionSaveSeq.Load() {
			return
		}
		_ = store.SaveLayoutAndBuffers(layout, buffers, termkit.DefaultMaxPaneBufferBytes)
	}()
}

// restorePersistedTerminalSessions 启动时按 session_restore_mode 恢复上次会话分屏拓扑与（可选）彩色滚动缓冲。
func (m *Module) restorePersistedTerminalSessions() {
	if m.isDemo() {
		return
	}
	mode := m.cfg().Terminal.NormalizedSessionRestoreMode()
	if mode == "off" {
		return
	}
	store := m.terminalSessionStateStore()
	if store == nil {
		return
	}
	layout, err := store.LoadLayout()
	if err != nil || len(layout.Sessions) == 0 {
		return
	}
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}

	includeContent := mode == "layout_and_content"
	banner := termkit.FormatRestoredBanner(layout.SavedAt, i18n.T("t_term_restored_label"))
	restoredCount := 0
	lazyCount := 0
	var restoredActiveID string

	activeSpecIdx := 0
	for i, ps := range layout.Sessions {
		if layout.ActiveSessionID != "" && ps.ID == layout.ActiveSessionID {
			activeSpecIdx = i
			break
		}
	}

	deferActiveLive := !m.disableDesktop() && !m.isDemo()
	var activeRestoredSess *terminalSession

	for idx, ps := range layout.Sessions {
		isForeground := idx == activeSpecIdx
		deferLazy := deferActiveLive || (len(layout.Sessions) > 1 && !isForeground)
		sess, ok := m.restoreSessionFromSpecOpts(ps, deferLazy, func(paneSpec termkit.PersistedPaneSpec) []byte {
			if !includeContent || paneSpec.Elevated || paneSpec.BufferFile == "" {
				return nil
			}
			buf, berr := store.LoadBuffer(paneSpec.BufferFile)
			if berr != nil || len(buf) == 0 {
				return nil
			}
			out := make([]byte, 0, len(buf)+len(banner)+2)
			out = append(out, buf...)
			if !strings.HasSuffix(string(buf), "\n") {
				out = append(out, '\r', '\n')
			}
			out = append(out, banner...)
			return out
		})
		if !ok || sess == nil {
			continue
		}
		m.ws.Sessions = append(m.ws.Sessions, sess)
		restoredCount++
		if isForeground {
			activeRestoredSess = sess
		} else if deferLazy {
			lazyCount++
		}
		if ps.ID == layout.ActiveSessionID {
			restoredActiveID = sess.ID
		}
	}

	if restoredCount == 0 {
		return
	}
	if restoredActiveID != "" {
		m.ws.ActiveSessionID = restoredActiveID
	} else if len(m.ws.Sessions) > 0 {
		m.ws.ActiveSessionID = m.ws.Sessions[0].ID
	}
	m.syncTickHints()
	if deferActiveLive && activeRestoredSess != nil {
		target := activeRestoredSess
		time.AfterFunc(150*time.Millisecond, func() {
			m.updateUI(func() {
				m.materializeDeferredActiveTerminal(target)
			})
		})
	}
	toastDesc := i18n.Tf("t_term_restored_toast", i18n.Args{"count": restoredCount})
	if lazyCount > 0 {
		toastDesc = i18n.Tf("t_codews_mt_restored_lazy_toast", i18n.Args{"live": restoredCount - lazyCount, "lazy": lazyCount})
	}
	m.toast(
		i18n.T("t_term_restored_label"),
		toastDesc,
		"info",
	)
}

func (m *Module) totalTerminalPaneCount() int {
	total := 0
	for _, s := range m.allManagedTerminalSessions() {
		if s != nil {
			total += len(s.Panes)
		}
	}
	return total
}

func (m *Module) restoreSessionFromSpec(ps termkit.PersistedSessionSpec, loadBuf func(termkit.PersistedPaneSpec) []byte) (*terminalSession, bool) {
	return m.restoreSessionFromSpecOpts(ps, false, loadBuf)
}

func (m *Module) restoreSessionFromSpecOpts(ps termkit.PersistedSessionSpec, deferLazy bool, loadBuf func(termkit.PersistedPaneSpec) []byte) (*terminalSession, bool) {
	if len(ps.Panes) == 0 {
		return nil, false
	}
	sessID := m.nextTerminalID("ts")
	panesByOldID := make(map[string]*terminalPane, len(ps.Panes))
	oldToNewID := make(map[string]string, len(ps.Panes))
	panes := make(map[string]*terminalPane, len(ps.Panes))
	var firstProf termkit.Profile
	var firstPane *terminalPane

	for _, pspec := range ps.Panes {
		prof := m.resolveProfileForPersistedPane(pspec)
		env := m.findEnvForProfile(prof, pspec.EnvDistro)
		var feed []byte
		if !m.commandHistoryPersistenceEnabled() || pspec.Elevated || m.isPaneElevated(prof.Elevate) {
			pspec.RecentCommands = nil
		} else if loadBuf != nil {
			feed = loadBuf(pspec)
		}
		var pane *terminalPane
		var err error
		if deferLazy {
			pane = m.createLazyTerminalPane(prof, pspec.WorkDir, env, pspec.Title, feed, pspec.RecentCommands)
		} else {
			pane, err = m.createTerminalPaneInternal(sessID, prof, pspec.WorkDir, "", env, pspec.Title, termkit.LaunchOptions{}, nil, "", feed, pspec.RecentCommands)
		}
		if err != nil || pane == nil {
			continue
		}
		panesByOldID[pspec.PaneID] = pane
		oldToNewID[pspec.PaneID] = pane.ID
		panes[pane.ID] = pane
		if firstPane == nil {
			firstPane = pane
			firstProf = prof
		}
	}
	if firstPane == nil {
		return nil, false
	}

	var root *termkit.SplitNode
	if ps.Root != nil {
		root = remapSplitTreePaneIDs(ps.Root, oldToNewID)
	}
	if root == nil || root.PaneCount() == 0 {
		root = termkit.NewLeaf(firstPane.ID)
		for _, pspec := range ps.Panes {
			if p := panesByOldID[pspec.PaneID]; p != nil && p.ID != firstPane.ID {
				root.SplitPane(firstPane.ID, p.ID, termkit.SplitHorizontal)
			}
		}
	}

	activePaneID := oldToNewID[ps.ActivePaneID]
	if activePaneID == "" || panes[activePaneID] == nil {
		activePaneID = firstPane.ID
	}

	now := time.Now()
	sess := &terminalSession{
		ID:           sessID,
		CustomTitle:  strings.TrimSpace(ps.Title),
		AutoTitle:    firstNonEmpty(ps.Title, firstProf.Name),
		ProjectID:    ps.WorkspaceID,
		AgentID:      ps.Panes[0].AgentID,
		Profile:      firstProf,
		Env:          firstPane.Env,
		Root:         root,
		Panes:        panes,
		ActivePaneID: activePaneID,
		Pinned:       ps.Pinned,
		TabColor:     ps.TabColor,
		Activity:     "idle",
		LastOutputAt: now,
		CreatedAt:    now,
		LastActiveAt: now,
	}
	return sess, true
}

func remapSplitTreePaneIDs(node *termkit.SplitNode, idMap map[string]string) *termkit.SplitNode {
	if node == nil {
		return nil
	}
	if node.IsLeaf() {
		newID := idMap[node.PaneID]
		if newID == "" {
			return nil
		}
		return termkit.NewLeaf(newID)
	}
	first := remapSplitTreePaneIDs(node.First, idMap)
	second := remapSplitTreePaneIDs(node.Second, idMap)
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	return &termkit.SplitNode{
		Axis:   node.Axis,
		Ratio:  node.Ratio,
		First:  first,
		Second: second,
	}
}

func (m *Module) resolveProfileForPersistedPane(ps termkit.PersistedPaneSpec) termkit.Profile {
	if ps.ProfileID != "" {
		if found, ok := m.findTerminalProfile(ps.ProfileID); ok {
			return found
		}
	}
	if ps.EnvDistro != "" {
		for _, p := range m.ws.Profiles {
			if isWSLTermProfile(p) && strings.EqualFold(p.Distro, ps.EnvDistro) {
				return p
			}
		}
	}
	if ps.Program != "" {
		for _, p := range m.ws.Profiles {
			if strings.EqualFold(filepath.Base(p.Program), filepath.Base(ps.Program)) {
				return p
			}
		}
	}
	return m.defaultTerminalProfile()
}

// --- 150 条撤销关闭历史栈（Ctrl+Shift+T） ---

func (m *Module) ensureClosedHistoryStack() *termkit.ClosedHistoryStack {
	if m.ws.ClosedHistory == nil {
		m.ws.ClosedHistory = termkit.NewClosedHistoryStack()
	}
	return m.ws.ClosedHistory
}

func (m *Module) pushClosedSession(sess *terminalSession) {
	if sess == nil || sess.IsService || m.quitting {
		return
	}
	ps, bufs, ok := m.buildPersistedSessionSpec(sess, 0, true)
	if !ok {
		return
	}
	var primaryBuf []byte
	if b := bufs[ps.ActivePaneID]; len(b) > 0 {
		primaryBuf = b
	} else {
		for _, p := range ps.Panes {
			if b := bufs[p.PaneID]; len(b) > 0 {
				primaryBuf = b
				break
			}
		}
	}
	m.ensureClosedHistoryStack().Push(termkit.ClosedEntry{
		Kind:      "session",
		SessionID: sess.ID,
		Session:   ps,
		Buffer:    primaryBuf,
		ClosedAt:  time.Now().UTC(),
	})
}

func (m *Module) pushClosedPane(sess *terminalSession, pane *terminalPane, axis termkit.SplitAxis) {
	if sess == nil || pane == nil || sess.IsService || pane.IsDebugTap || m.quitting {
		return
	}
	ps, buf := m.buildPersistedPaneSpec(pane, sess, true)
	m.ensureClosedHistoryStack().Push(termkit.ClosedEntry{
		Kind:      "pane",
		SessionID: sess.ID,
		Pane:      ps,
		SplitAxis: axis,
		Buffer:    buf,
		ClosedAt:  time.Now().UTC(),
	})
}

// ClosedTerminalHistoryCount 返回撤销关闭历史栈当前条数。
func (m *Module) ClosedTerminalHistoryCount() int {
	if m.ws.ClosedHistory == nil {
		return 0
	}
	return m.ws.ClosedHistory.Len()
}

// RestoreLastClosedTerminal 从 150 条撤销栈恢复最近关闭的会话或分屏；栈空返回 false。
func (m *Module) RestoreLastClosedTerminal() bool {
	entry, ok := m.ensureClosedHistoryStack().Pop()
	if !ok {
		return false
	}
	banner := termkit.FormatRestoredBanner(entry.ClosedAt, i18n.T("t_term_restored_label"))

	if entry.Kind == "pane" {
		if targetSess, isSvc := m.findSessionByIDAny(entry.SessionID); targetSess != nil && !isSvc {
			cur := targetSess.activePane()
			if cur != nil {
				prof := m.resolveProfileForPersistedPane(entry.Pane)
				env := m.findEnvForProfile(prof, entry.Pane.EnvDistro)
				var feed []byte
				if !entry.Pane.Elevated && len(entry.Buffer) > 0 {
					feed = append(append([]byte(nil), entry.Buffer...), banner...)
				}
				pane, err := m.createTerminalPaneInternal(targetSess.ID, prof, entry.Pane.WorkDir, "", env, entry.Pane.Title, termkit.LaunchOptions{}, nil, "", feed, entry.Pane.RecentCommands)
				if err == nil && pane != nil {
					if targetSess.Root.SplitPane(cur.ID, pane.ID, entry.SplitAxis) {
						targetSess.Panes[pane.ID] = pane
						targetSess.ActivePaneID = pane.ID
						targetSess.LastActiveAt = time.Now()
						pane.ViewHandle.Focus()
						m.toast(
							i18n.T("t_term_btn_undo_closed"),
							i18n.Tf("t_term_undo_closed_toast", i18n.Args{"title": pane.displayTitle()}),
							"success",
						)
						return true
					}
					if pane.Term != nil {
						_ = pane.Term.Close()
					}
				}
			}
		}
		// 若原会话已被关闭，自动作为独立新会话恢复该窗格
		entry.Kind = "session"
		entry.Session = termkit.PersistedSessionSpec{
			Title:        entry.Pane.Title,
			TabColor:     entry.Pane.TabColor,
			ActivePaneID: entry.Pane.PaneID,
			Root:         termkit.NewLeaf(entry.Pane.PaneID),
			Panes:        []termkit.PersistedPaneSpec{entry.Pane},
		}
	}

	sess, restored := m.restoreSessionFromSpec(entry.Session, func(ps termkit.PersistedPaneSpec) []byte {
		if ps.Elevated || len(entry.Buffer) == 0 {
			return nil
		}
		if ps.PaneID == entry.Session.ActivePaneID || len(entry.Session.Panes) == 1 {
			out := make([]byte, 0, len(entry.Buffer)+len(banner)+2)
			out = append(out, entry.Buffer...)
			if !strings.HasSuffix(string(entry.Buffer), "\n") {
				out = append(out, '\r', '\n')
			}
			out = append(out, banner...)
			return out
		}
		return nil
	})
	if !restored || sess == nil {
		return false
	}

	insertAt := 0
	for insertAt < len(m.ws.Sessions) && m.ws.Sessions[insertAt].Pinned {
		insertAt++
	}
	m.ws.Sessions = append(m.ws.Sessions, nil)
	copy(m.ws.Sessions[insertAt+1:], m.ws.Sessions[insertAt:])
	m.ws.Sessions[insertAt] = sess
	m.ws.ActiveSessionID = sess.ID
	m.syncTickHints()
	if ap := sess.activePane(); ap != nil {
		ap.ViewHandle.Focus()
	}
	m.toast(
		i18n.T("t_term_btn_undo_closed"),
		i18n.Tf("t_term_undo_closed_toast", i18n.Args{"title": sess.displayTitle()}),
		"success",
	)
	return true
}

// RestoreLastClosedTerminalWithToast 供按钮或命令面板调用：栈空时弹温和提示。
func (m *Module) RestoreLastClosedTerminalWithToast() {
	if !m.RestoreLastClosedTerminal() {
		m.toast(i18n.T("t_term_btn_undo_closed"), i18n.T("t_term_undo_closed_empty"), "info")
	}
}

func (m *Module) isPaneElevated(profElevate bool) bool {
	if profElevate {
		return true
	}
	if m.disableDesktop() {
		return false
	}
	return termkit.IsCurrentProcessElevated()
}

func (m *Module) createLazyTerminalPane(prof termkit.Profile, workDir string, env envscan.Environment, initialTitle string, feed []byte, recentCommands []string) *terminalPane {
	spec := termkit.BuildLaunchSpecWithOptions(prof, workDir, "", env, termkit.LaunchOptions{})
	paneID := m.nextTerminalID("tp")
	var feedCopy []byte
	if len(feed) > 0 {
		feedCopy = make([]byte, len(feed))
		copy(feedCopy, feed)
	}
	elevated := m.isPaneElevated(prof.Elevate)
	m.refreshHistoryPolicy()
	ring := termkit.NewCommandHistoryRing(termkit.DefaultCommandHistoryLimit)
	ring.BindPersistence(&m.historyAllowed)
	var histCopy []string
	if !elevated && len(recentCommands) > 0 {
		histCopy = termkit.SanitizeWindowCommands(recentCommands, termkit.MaxWindowCommandHistory)
		ring.SeedCommands(histCopy)
	}
	return &terminalPane{
		ID:          paneID,
		Title:       strings.TrimSpace(initialTitle),
		Profile:     prof,
		Spec:        spec,
		Env:         env,
		WorkDir:     workDir,
		Running:     false,
		LazyPending: true,
		LazyFeed:    feedCopy,
		LazyHistory: histCopy,
		CreatedAt:   time.Now(),
		HistoryRing: ring,
		Elevated:    elevated,
	}
}

func (m *Module) materializeLazyTerminalPane(sess *terminalSession, pane *terminalPane) bool {
	if sess == nil || pane == nil || !pane.LazyPending {
		return false
	}
	pane.LazyPending = false
	feed := pane.LazyFeed
	pane.LazyFeed = nil
	seedHistory := pane.LazyHistory
	pane.LazyHistory = nil
	fresh, err := m.createTerminalPaneInternal(sess.ID, pane.Profile, pane.WorkDir, pane.Command, pane.Env, pane.Title, pane.LaunchOpts, pane.ExtraEnv, pane.ID, feed, seedHistory)
	if err != nil || fresh == nil {
		pane.Exited = true
		pane.ExitCode = 1
		if err != nil {
			pane.ErrorMsg = err.Error()
		}
		return false
	}
	sess.Panes[pane.ID] = fresh
	fresh.ViewHandle.Focus()
	m.syncTickHints()
	return true
}

// materializeDeferredActiveTerminal 仅在目标会话仍位于活跃会话列表（未被关闭）时才执行延迟拉起，
// 避免定时回调在用户关闭会话后复活脱离管理的幽灵终端。
func (m *Module) materializeDeferredActiveTerminal(target *terminalSession) bool {
	if m.quitting || target == nil {
		return false
	}
	found, _ := m.findSessionByIDAny(target.ID)
	if found != target {
		return false
	}
	return m.materializeLazyTerminalSession(target)
}

func (m *Module) materializeLazyTerminalSession(sess *terminalSession) bool {
	if sess == nil {
		return false
	}
	ok := false
	for _, p := range sess.Panes {
		if p != nil && p.LazyPending {
			if m.materializeLazyTerminalPane(sess, p) {
				ok = true
			}
		}
	}
	return ok
}
