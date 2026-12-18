package ui

import (
	"path/filepath"
	"strings"

	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	"agent_deck/internal/kit/i18n"
)

func (m *Module) refreshHistoryPolicy() {
	tc := m.cfg().Terminal
	m.historyAllowed.Store(m.commandHistoryPersistenceEnabled())
	m.historySeedEnabled.Store(tc.ShellIntegrationEnabled())
	m.historyReloadEnv.Store(tc.ReloadEnvEnabled())
}

func (m *Module) commandHistoryPersistenceEnabled() bool {
	if m.isDemo() || !m.writable() {
		return false
	}
	return m.cfg().Terminal.NormalizedSessionRestoreMode() == "layout_and_content"
}

func (m *Module) ensureCommandHistoryStore() *termkit.CommandHistoryStore {
	m.historyStoreMu.Lock()
	defer m.historyStoreMu.Unlock()
	if m.ws.HistoryStore != nil {
		return m.ws.HistoryStore
	}
	if m.isDemo() {
		m.ws.HistoryStore = termkit.NewCommandHistoryStore("")
		return m.ws.HistoryStore
	}
	m.ws.HistoryStore = termkit.NewCommandHistoryStore(m.terminalSessionStateDir())
	return m.ws.HistoryStore
}

func (m *Module) recordTerminalCommandToStore(pane *terminalPane, mark termkit.CommandMark) {
	if pane == nil || pane.Elevated || pane.IsDebugTap || !m.historyAllowed.Load() {
		return
	}
	st := m.ensureCommandHistoryStore()
	if st == nil {
		return
	}
	shellFam := termkit.ShellFamily(pane.Profile.Program, pane.Spec.IsWSL)
	distro := firstNonEmpty(pane.Spec.Distro, pane.Profile.Distro, pane.Env.Distro)
	dir := pane.Spec.DisplayDir
	if d := pane.historyDir.Load(); d != nil {
		dir = *d
	}
	st.RecordWithEnv(dir, shellFam, pane.Spec.IsWSL, distro, mark, pane.Elevated)
}

func (m *Module) saveCommandHistoryStoreSync() error {
	if !m.commandHistoryPersistenceEnabled() {
		return nil
	}
	m.historyStoreMu.Lock()
	st := m.ws.HistoryStore
	m.historyStoreMu.Unlock()
	if st == nil {
		return nil
	}
	return st.SaveIfDirty()
}

func (m *Module) saveCommandHistoryStoreAsync() {
	if m.quitting || !m.commandHistoryPersistenceEnabled() {
		return
	}
	m.historyStoreMu.Lock()
	st := m.ws.HistoryStore
	m.historyStoreMu.Unlock()
	if st == nil || !st.Dirty() {
		return
	}
	go func() {
		_ = st.SaveIfDirty()
	}()
}

// OpenCommandHistoryModal 为指定（或当前活跃）终端窗格打开三层优先级模糊历史命令检索面板。
// 仅打开浏览面板时绝不自动物化懒启动待机窗格，保持零副作用。
func (m *Module) OpenCommandHistoryModal(sess *terminalSession, pane *terminalPane) {
	if sess == nil {
		sess = m.activeTerminalSession()
	}
	if sess != nil && pane == nil {
		pane = sess.activePane()
	}
	if sess == nil || pane == nil {
		m.toast(i18n.T("t_term_hist_title"), i18n.T("t_term_hist_no_active_term"), "info")
		return
	}

	workDir := pane.currentDir()
	isWSL := pane.Spec.IsWSL
	distro := firstNonEmpty(pane.Spec.Distro, pane.Profile.Distro, pane.Env.Distro)
	wslHome := strings.TrimSpace(pane.Env.HomeDir)
	shellFam := termkit.ShellFamily(pane.Profile.Program, isWSL)
	title := sess.displayTitle()
	if pTitle := strings.TrimSpace(pane.displayTitle()); pTitle != "" && !strings.EqualFold(pTitle, title) {
		title = title + " · " + pTitle
	}
	m.ws.CommandHistory.ResetForOpenWithEnv(sess.ID, pane.ID, title, workDir, shellFam, isWSL, distro)
	seq := m.ws.CommandHistory.LoadSeq
	m.ws.historyPane = pane
	pid := pane.RootPID
	if pane.Spec.IsWSL {
		pid = nil
	}
	m.ws.historyInput = pane.Term.HistoryInput(pane.cmdTracker, pid)
	m.bumpModal()

	if m.isDemo() || m.disableDesktop() {
		m.ws.CommandHistory.GlobalLoading = false
		m.bumpModal()
		return
	}

	opts := termkit.NativeShellHistoryOptions{
		ShellFamily: shellFam,
		IsWSL:       isWSL,
		WSLDistro:   distro,
		WSLHomeDir:  wslHome,
	}
	go func() {
		if isWSL {
			if detected := termkit.DetectWSLShellFamily(distro, wslHome); detected != "" {
				opts.ShellFamily = detected
			}
		}
		store := m.ensureCommandHistoryStore()
		directory := store.DirEntriesWithEnv(workDir, isWSL, distro)
		global := store.GlobalEntries(300)
		entries := termkit.ReadNativeShellHistory(opts)
		m.updateUI(func() {
			if !m.ws.CommandHistory.Open || m.ws.CommandHistory.LoadSeq != seq {
				return
			}
			m.ws.CommandHistory.GlobalEntries = append(global, entries...)
			m.ws.CommandHistory.DirEntries = directory
			m.ws.CommandHistory.GlobalLoading = false
			m.bumpModal()
		})
	}()
}

// CloseCommandHistoryModal 关闭命令历史检索浮层并将键盘焦点还给目标终端窗格。
func (m *Module) CloseCommandHistoryModal() {
	sessID := m.ws.CommandHistory.SessionID
	paneID := m.ws.CommandHistory.PaneID
	m.ws.CommandHistory.Close()
	m.ws.historyPane = nil
	m.ws.historyInput = terminal.HistoryInput{}
	m.bumpModal()
	if sess, _ := m.findSessionByIDAny(sessID); sess != nil {
		if pane := sess.Panes[paneID]; pane != nil && pane.ViewHandle.Valid() {
			pane.ViewHandle.Focus()
		}
	}
}

func (m *Module) applyCommandHistorySelection(cmd string, execute bool) {
	st := &m.ws.CommandHistory
	if !st.Open || st.Sending {
		return
	}
	blocked := m.blockedHistoryInput
	seq := st.LoadSeq
	if !m.historyTargetReady() || termkit.IsSensitiveCommand(cmd) || strings.ContainsRune(cmd, '\t') {
		blocked()
		return
	}
	if strings.ContainsAny(cmd, "\r\n") && !m.ws.historyInput.Bracketed() {
		if execute {
			blocked()
			return
		}
		dec := termkit.EvaluatePasteSafety(cmd, false, termkit.PastePolicy{MultiLineWarn: "always"})
		m.openPasteConfirmModal(st.SessionID, st.PaneID, dec)
		m.ws.PasteConfirm.HistorySeq = seq
		return
	}
	if execute {
		if ruleID, pat, danger := detectLocalDangerousCommand(cmd); danger && m.ensureLocalParity().DangerGuardEnabled {
			m.ws.LocalParity.DangerConfirm = localTermDangerConfirmState{Open: true, SessionID: st.SessionID, PaneID: st.PaneID, StrictTarget: true, RuleID: ruleID, Pattern: pat, Command: cmd, AutoEnter: true, HistorySeq: seq}
			m.bumpModal()
			return
		}
	}
	m.submitHistoryCommand(seq, cmd, execute)
}

func (m *Module) historyTargetReady() bool {
	st := &m.ws.CommandHistory
	sess, _ := m.findSessionByIDAny(st.SessionID)
	if sess == nil {
		return false
	}
	pane := sess.Panes[st.PaneID]
	return pane != nil && pane == m.ws.historyPane && !pane.LazyPending && !pane.ReadOnly && !pane.Exited && pane.Running && m.ws.historyInput.Ready(pane.Term)
}

func (m *Module) blockedHistoryInput() {
	m.toast(i18n.T("t_term_hist_title"), i18n.T("t_term_hist_copy_only"), "warning")
}

func (m *Module) submitHistoryCommand(seq uint64, cmd string, execute bool) {
	st := &m.ws.CommandHistory
	if !st.Open || st.LoadSeq != seq || st.Sending {
		return
	}
	if !m.historyTargetReady() {
		m.blockedHistoryInput()
		return
	}
	st.Sending = true
	if !m.ws.historyInput.Send(cmd, execute, func(ok bool) {
		m.updateUI(func() {
			if !st.Open || st.LoadSeq != seq {
				return
			}
			st.Sending = false
			if ok {
				m.CloseCommandHistoryModal()
			} else {
				m.blockedHistoryInput()
			}
		})
	}) {
		st.Sending = false
		m.blockedHistoryInput()
	}
}

func (m *Module) renderCommandHistoryModal(p uikit.Palette) {
	termtheme.RenderCommandHistoryModal(p, termtheme.CommandHistoryModalProps{
		KeyPrefix: "term-hist",
		State:     &m.ws.CommandHistory,
		TrackRev:  m.modalRev.Track,
		WindowMarks: func() []termkit.CommandMark {
			sess, _ := m.findSessionByIDAny(m.ws.CommandHistory.SessionID)
			if sess == nil {
				return nil
			}
			pane := sess.Panes[m.ws.CommandHistory.PaneID]
			if pane == nil || pane.HistoryRing == nil {
				return nil
			}
			return pane.HistoryRing.RecentCommands()
		},
		DirEntries: func() []termkit.CommandHistoryEntry { return m.ws.CommandHistory.DirEntries },
		OnClose:    m.CloseCommandHistoryModal,
		OnSelect: func(cmd string, execute bool) {
			m.applyCommandHistorySelection(cmd, execute)
		},
		OnCopy: func(cmd string) {
			m.copyToClipboard(cmd)
			m.toast(i18n.T("t_common_copied"), i18n.T("t_term_hist_copied_toast"), "success")
		},
	})
}

func (m *Module) prepareHistorySeedEnvForPane(pane *terminalPane, shellFamily string, isWSL bool, ring *termkit.CommandHistoryRing) (string, map[string]string) {
	if pane == nil || pane.Elevated || pane.IsDebugTap || ring == nil || !m.historyAllowed.Load() || m.disableDesktop() {
		return "", nil
	}
	if !m.historySeedEnabled.Load() {
		return "", nil
	}
	cmds := ring.ExportSafeCommands(termkit.MaxWindowCommandHistory)
	if len(cmds) == 0 {
		return "", nil
	}
	seedDir := m.terminalShellTempDir()
	if seedDir == "" {
		seedDir = filepath.Join(m.terminalSessionStateDir(), "tmp")
	}
	seedPath, extra, err := termkit.WriteShellHistorySeedFile(seedDir, shellFamily, isWSL, pane.ID, cmds)
	if err != nil {
		return "", nil
	}
	return seedPath, extra
}
