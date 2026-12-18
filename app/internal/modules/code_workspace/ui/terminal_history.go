package ui

import (
	"path/filepath"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	sshcore "agent_deck/internal/drivers/ssh"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	"agent_deck/internal/kit/i18n"
)

func (m *Module) embeddedHistoryStateDir() string {
	if m.host != nil {
		if root := strings.TrimSpace(m.host.Layout().Root); root != "" {
			return filepath.Join(root, "state")
		}
		if dd := strings.TrimSpace(m.host.DataDir()); dd != "" {
			return filepath.Join(dd, "state")
		}
	}
	if d := strings.TrimSpace(m.dataDir()); d != "" {
		return filepath.Join(d, "state")
	}
	return ""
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

func (m *Module) refreshHistoryPolicy() {
	tc := m.cfg().Terminal
	m.historyAllowed.Store(m.embeddedCommandHistoryPersistenceEnabled())
	m.historySeedEnabled.Store(tc.ShellIntegrationEnabled())
	m.historyReloadEnv.Store(tc.ReloadEnvEnabled())
}

func (m *Module) embeddedCommandHistoryPersistenceEnabled() bool {
	if m.isDemo() || !m.writable() {
		return false
	}
	return m.cfg().Terminal.NormalizedSessionRestoreMode() == "layout_and_content"
}

func (m *Module) ensureEmbeddedCommandHistoryStore() *termkit.CommandHistoryStore {
	m.historyStoreMu.Lock()
	defer m.historyStoreMu.Unlock()
	if m.term.HistoryStore != nil {
		return m.term.HistoryStore
	}
	if m.isDemo() {
		m.term.HistoryStore = termkit.NewCommandHistoryStoreWithFilename("", "workspace_command_history.json")
		return m.term.HistoryStore
	}
	m.term.HistoryStore = termkit.NewCommandHistoryStoreWithFilename(m.embeddedHistoryStateDir(), "workspace_command_history.json")
	return m.term.HistoryStore
}

func (m *Module) recordEmbeddedCommandToStore(pane *embeddedTermPane, mark termkit.CommandMark) {
	if pane == nil || pane.Elevated || !m.historyAllowed.Load() {
		return
	}
	st := m.ensureEmbeddedCommandHistoryStore()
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

func (m *Module) saveEmbeddedCommandHistoryStoreSync() error {
	if !m.embeddedCommandHistoryPersistenceEnabled() {
		return nil
	}
	m.historyStoreMu.Lock()
	st := m.term.HistoryStore
	m.historyStoreMu.Unlock()
	if st == nil {
		return nil
	}
	return st.SaveIfDirty()
}

func (m *Module) saveEmbeddedCommandHistoryStoreAsync() {
	if m.quitting || !m.embeddedCommandHistoryPersistenceEnabled() {
		return
	}
	m.historyStoreMu.Lock()
	st := m.term.HistoryStore
	m.historyStoreMu.Unlock()
	if st == nil || !st.Dirty() {
		return
	}
	go func() {
		_ = st.SaveIfDirty()
	}()
}

// OpenEmbeddedCommandHistoryModal 为工作台指定（或当前活跃）终端窗格打开三层模糊命令历史检索浮层。
// 仅打开浏览面板时绝不自动物化懒启动或 ManualStartOnly 待机窗格，保持零副作用。
func (m *Module) OpenEmbeddedCommandHistoryModal(sess *embeddedTermSession, pane *embeddedTermPane) {
	if sess == nil {
		sess = m.workspaceFindSessionByID(firstNonEmpty(m.codeWS.ActiveTermID, m.term.ActiveSessionID))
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
	m.term.CommandHistoryModal.ResetForOpenWithEnv(sess.ID, pane.ID, title, workDir, shellFam, isWSL, distro)
	seq := m.term.CommandHistoryModal.LoadSeq
	m.term.historyPane = pane
	pid := pane.RootPID
	if pane.Spec.IsWSL {
		pid = nil
	}
	m.term.historyInput = pane.Term.HistoryInput(pane.cmdTracker, pid)
	m.bumpOverlayVisibility()

	if m.isDemo() || m.disableDesktop() {
		m.term.CommandHistoryModal.GlobalLoading = false
		m.bumpOverlayVisibility()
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
		store := m.ensureEmbeddedCommandHistoryStore()
		directory := store.DirEntriesWithEnv(workDir, isWSL, distro)
		global := store.GlobalEntries(300)
		entries := termkit.ReadNativeShellHistory(opts)
		m.updateUI(func() {
			if !m.term.CommandHistoryModal.Open || m.term.CommandHistoryModal.LoadSeq != seq {
				return
			}
			m.term.CommandHistoryModal.GlobalEntries = append(global, entries...)
			m.term.CommandHistoryModal.DirEntries = directory
			m.term.CommandHistoryModal.GlobalLoading = false
			m.bumpOverlayVisibility()
		})
	}()
}

// CloseEmbeddedCommandHistoryModal 关闭工作台终端历史命令面板并还原终端焦点。
func (m *Module) CloseEmbeddedCommandHistoryModal() {
	sessID := m.term.CommandHistoryModal.SessionID
	paneID := m.term.CommandHistoryModal.PaneID
	m.term.CommandHistoryModal.Close()
	m.term.historyPane = nil
	m.term.historyInput = terminal.HistoryInput{}
	m.bumpOverlayVisibility()
	if sess := m.findTerminalSession(sessID); sess != nil {
		if pane := sess.Panes[paneID]; pane != nil {
			pane.requestFocus()
		}
	}
}

func (m *Module) applyEmbeddedCommandHistorySelection(cmd string, execute bool) {
	st := &m.term.CommandHistoryModal
	if !st.Open || st.Sending {
		return
	}
	blocked := m.blockedHistoryInput
	seq := st.LoadSeq
	if !m.historyTargetReady() || termkit.IsSensitiveCommand(cmd) || strings.ContainsRune(cmd, '\t') {
		blocked()
		return
	}
	if strings.ContainsAny(cmd, "\r\n") && !m.term.historyInput.Bracketed() {
		if execute {
			blocked()
			return
		}
		dec := termkit.EvaluatePasteSafety(cmd, false, termkit.PastePolicy{MultiLineWarn: "always"})
		m.openPasteConfirmModal(st.SessionID, st.PaneID, dec)
		m.term.PasteConfirm.HistorySeq = seq
		return
	}

	if execute {
		match, danger := sshcore.DetectDangerousCommand(cmd)
		ruleID, pat, other := termkit.DetectDangerousCommand(cmd)
		if danger {
			ruleID, pat = match.RuleID, match.Pattern
		}
		if danger || other {
			if m.host == nil {
				blocked()
				return
			}
			m.host.Confirm(host.ConfirmSpec{
				Title:   i18n.T("t_term_parity_danger_title"),
				Message: i18n.Tf("t_term_parity_danger_desc", i18n.Args{"rule": firstNonEmpty(pat, ruleID)}),
				Details: cmd, ConfirmLabel: i18n.T("t_term_parity_danger_confirm"), Danger: true,
				OnConfirm: func() { m.submitHistoryCommand(seq, cmd, true) },
			})
			return
		}
	}
	m.submitHistoryCommand(seq, cmd, execute)
}

func (m *Module) historyTargetReady() bool {
	st := &m.term.CommandHistoryModal
	sess := m.findTerminalSession(st.SessionID)
	if sess == nil {
		return false
	}
	pane := sess.Panes[st.PaneID]
	return pane != nil && pane == m.term.historyPane && !pane.LazyPending && !pane.ReadOnly && !pane.Exited && pane.Running && m.term.historyInput.Ready(pane.Term)
}

func (m *Module) blockedHistoryInput() {
	m.toast(i18n.T("t_term_hist_title"), i18n.T("t_term_hist_copy_only"), "warning")
}

func (m *Module) submitHistoryCommand(seq uint64, cmd string, execute bool) {
	st := &m.term.CommandHistoryModal
	if !st.Open || st.LoadSeq != seq || st.Sending {
		return
	}
	if !m.historyTargetReady() {
		m.blockedHistoryInput()
		return
	}
	st.Sending = true
	if !m.term.historyInput.Send(cmd, execute, func(ok bool) {
		m.updateUI(func() {
			if !st.Open || st.LoadSeq != seq {
				return
			}
			st.Sending = false
			if ok {
				m.CloseEmbeddedCommandHistoryModal()
			} else {
				m.blockedHistoryInput()
			}
		})
	}) {
		st.Sending = false
		m.blockedHistoryInput()
	}
}

func (m *Module) renderEmbeddedCommandHistoryModal(p uikit.Palette) {
	termtheme.RenderCommandHistoryModal(p, termtheme.CommandHistoryModalProps{
		KeyPrefix: "cws-term-hist",
		State:     &m.term.CommandHistoryModal,
		TrackRev:  m.modalRev.Track,
		WindowMarks: func() []termkit.CommandMark {
			sess := m.findTerminalSession(m.term.CommandHistoryModal.SessionID)
			if sess == nil {
				return nil
			}
			pane := sess.Panes[m.term.CommandHistoryModal.PaneID]
			if pane == nil || pane.CommandHistory == nil {
				return nil
			}
			return pane.CommandHistory.RecentCommands()
		},
		DirEntries: func() []termkit.CommandHistoryEntry { return m.term.CommandHistoryModal.DirEntries },
		OnClose:    m.CloseEmbeddedCommandHistoryModal,
		OnSelect: func(cmd string, execute bool) {
			m.applyEmbeddedCommandHistorySelection(cmd, execute)
		},
		OnCopy: func(cmd string) {
			m.copyToClipboard(cmd)
			m.toast(i18n.T("t_common_copied"), i18n.T("t_term_hist_copied_toast"), "success")
		},
	})
}

func (m *Module) prepareHistorySeedEnvForEmbeddedPane(pane *embeddedTermPane, shellFamily string, isWSL bool, ring *termkit.CommandHistoryRing) (string, map[string]string) {
	if pane == nil || pane.Elevated || ring == nil || !m.historyAllowed.Load() || m.disableDesktop() {
		return "", nil
	}
	if !m.historySeedEnabled.Load() {
		return "", nil
	}
	cmds := ring.ExportSafeCommands(termkit.MaxWindowCommandHistory)
	if len(cmds) == 0 {
		return "", nil
	}
	seedDir := ""
	if d := strings.TrimSpace(m.dataDir()); d != "" {
		seedDir = filepath.Join(d, "tmp", "shell_init")
	}
	seedPath, extra, err := termkit.WriteShellHistorySeedFile(seedDir, shellFamily, isWSL, pane.ID, cmds)
	if err != nil {
		return "", nil
	}
	return seedPath, extra
}
