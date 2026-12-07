package ui

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
)

const (
	saveParticipantWorkspaces = "terminal_workspaces"
	saveParticipantArchives   = "terminal_archives"
	saveParticipantThemes     = "terminal_custom_themes"
)

type workspacesSavePayload struct {
	path string
	list []termkit.ProjectWorkspace
}

type archivesSavePayload struct {
	path string
	list []termkit.ArchivedConversation
}

type customSchemesSavePayload struct {
	path string
	list []termkit.ColorScheme
}

func (m *Module) newWorkspacesSaveQueue() *uistore.SerialSaveQueue[workspacesSavePayload] {
	var q *uistore.SerialSaveQueue[workspacesSavePayload]
	q = uistore.NewSerialSaveQueue(
		func(p workspacesSavePayload) error {
			fn := m.ws.WorkspacesSaveFn
			if fn == nil {
				fn = termkit.SaveWorkspacesAtomic
			}
			if err := fn(p.path, p.list); err != nil {
				return fmt.Errorf("%s: %w", p.path, err)
			}
			return nil
		},
		func(seq uint64, _ bool, err error) {
			m.updateUI(func() {
				if !q.IsLatestError(seq) {
					return
				}
				m.toast(i18n.T("t_termcmd_toast_save_workspaces_failed"), err.Error(), "error")
			})
		},
	)
	return q
}

func (m *Module) newArchivesSaveQueue() *uistore.SerialSaveQueue[archivesSavePayload] {
	var q *uistore.SerialSaveQueue[archivesSavePayload]
	q = uistore.NewSerialSaveQueue(
		func(p archivesSavePayload) error {
			fn := m.ws.ArchivesSaveFn
			if fn == nil {
				fn = termkit.SaveArchivesAtomic
			}
			if err := fn(p.path, p.list); err != nil {
				return fmt.Errorf("%s: %w", p.path, err)
			}
			return nil
		},
		func(seq uint64, _ bool, err error) {
			m.updateUI(func() {
				if !q.IsLatestError(seq) {
					return
				}
				m.toast(i18n.T("t_termcmd_toast_save_archives_failed"), err.Error(), "error")
			})
		},
	)
	return q
}

func (m *Module) newCustomSchemesSaveQueue() *uistore.SerialSaveQueue[customSchemesSavePayload] {
	var q *uistore.SerialSaveQueue[customSchemesSavePayload]
	q = uistore.NewSerialSaveQueue(
		func(p customSchemesSavePayload) error {
			saveFn := saveCustomSchemesAtomicFn
			if saveFn == nil {
				saveFn = termkit.SaveCustomSchemesAtomic
			}
			if err := saveFn(p.path, p.list); err != nil {
				return fmt.Errorf("%s: %w", p.path, err)
			}
			// 仅在自定义配色文件原子落盘成功后再发布通知，确保工作台与 SSH 订阅者读到最新文件内容
			m.updateUI(func() {
				m.publishConfigChanged("terminal_themes")
			})
			return nil
		},
		func(seq uint64, _ bool, err error) {
			m.updateUI(func() {
				if !q.IsLatestError(seq) {
					return
				}
				m.toast(i18n.T("t_terminal_toast_save_custom_themes_failed"), i18n.FormatError(err), "error")
			})
		},
	)
	return q
}

func (m *Module) registerSaveParticipants() {
	if m.wsSavePart == nil {
		m.wsSavePart = host.NewSerialSaveParticipant(nil, m.newWorkspacesSaveQueue)
	}
	if m.arcSavePart == nil {
		m.arcSavePart = host.NewSerialSaveParticipant(nil, m.newArchivesSaveQueue)
	}
	if m.themesSavePart == nil {
		m.themesSavePart = host.NewSerialSaveParticipant(nil, m.newCustomSchemesSaveQueue)
	}
	if m.host != nil && m.host.SaveQueues() != nil {
		m.host.SaveQueues().Register(saveParticipantWorkspaces, host.FuncSaveParticipant{
			FlushFn: m.wsSavePart.Flush,
			RetryFn: m.wsSavePart.RetryLatest,
			DiscardFn: func() {
				m.quitDiscarded = true
				m.wsSavePart.Discard()
			},
			ReopenFn: func() {
				m.quitDiscarded = false
				m.wsSavePart.Reopen()
			},
		})
		m.host.SaveQueues().Register(saveParticipantArchives, host.FuncSaveParticipant{
			FlushFn: m.arcSavePart.Flush,
			RetryFn: func() error {
				m.prepareTerminalQuitArchives()
				return m.arcSavePart.RetryLatest()
			},
			DiscardFn: func() {
				m.quitDiscarded = true
				m.arcSavePart.Discard()
			},
			ReopenFn: func() {
				m.quitDiscarded = false
				m.arcSavePart.Reopen()
			},
		})
		m.host.SaveQueues().Register(saveParticipantThemes, host.FuncSaveParticipant{
			FlushFn: m.themesSavePart.Flush,
			RetryFn: m.themesSavePart.RetryLatest,
			DiscardFn: func() {
				m.quitDiscarded = true
				m.themesSavePart.Discard()
			},
			ReopenFn: func() {
				m.quitDiscarded = false
				m.themesSavePart.Reopen()
			},
		})
	}
}

func (m *Module) terminalWorkspacesFilePath() string {
	if m.host != nil {
		if cp := strings.TrimSpace(m.host.ConfigPath()); cp != "" {
			return filepath.Join(filepath.Dir(cp), "terminal_workspaces.json")
		}
		if dd := strings.TrimSpace(m.host.DataDir()); dd != "" {
			return filepath.Join(dd, "config", "terminal_workspaces.json")
		}
	}
	return ""
}

func (m *Module) terminalArchivesFilePath() string {
	if m.host != nil {
		if cp := strings.TrimSpace(m.host.ConfigPath()); cp != "" {
			return filepath.Join(filepath.Dir(cp), "terminal_archives.json")
		}
		if dd := strings.TrimSpace(m.host.DataDir()); dd != "" {
			return filepath.Join(dd, "config", "terminal_archives.json")
		}
	}
	return ""
}

// loadTerminalCommanderData 加载持久化的项目分组、常驻服务模板与次抛归档历史，并恢复 NextSeq 避免重启撞 ID
func (m *Module) loadTerminalCommanderData() {
	if m.isDemo() {
		return
	}
	wsPath := m.terminalWorkspacesFilePath()
	m.ws.WorkspacesPath = wsPath
	if wsPath != "" {
		if list, err := termkit.LoadWorkspaces(wsPath); err == nil {
			m.ws.Workspaces = list
		}
	}
	arcPath := m.terminalArchivesFilePath()
	m.ws.ArchivesPath = arcPath
	if arcPath != "" {
		if list, err := termkit.LoadArchives(arcPath); err == nil {
			m.ws.Archives = list
			m.bumpArchivesRev()
		}
	}
	m.syncTerminalNextSeqFromPersisted()
	m.restorePersistedTerminalSessions()
}

func (m *Module) syncTerminalNextSeqFromPersisted() {
	maxSeq := m.ws.NextSeq
	bump := func(id string) {
		if n := extractTrailingSeq(id); n > maxSeq {
			maxSeq = n
		}
	}
	for _, w := range m.ws.Workspaces {
		bump(w.ID)
		for _, svc := range w.Services {
			bump(svc.ID)
		}
	}
	for _, arc := range m.ws.Archives {
		bump(arc.ID)
	}
	m.ws.NextSeq = maxSeq
}

func extractTrailingSeq(id string) int {
	s := strings.TrimSpace(id)
	idx := strings.LastIndexByte(s, '-')
	if idx < 0 || idx+1 >= len(s) {
		return 0
	}
	n, err := strconv.Atoi(s[idx+1:])
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func (m *Module) nextUniqueProjectID(name string) string {
	m.syncTerminalNextSeqFromPersisted()
	for {
		m.ws.NextSeq++
		cand := termkit.FormatNewProjectID(name, m.ws.NextSeq)
		dup := false
		for _, w := range m.ws.Workspaces {
			if w.ID == cand {
				dup = true
				break
			}
		}
		if !dup {
			return cand
		}
	}
}

func (m *Module) nextUniqueServiceID() string {
	m.syncTerminalNextSeqFromPersisted()
	for {
		m.ws.NextSeq++
		cand := fmt.Sprintf("svc-%d", m.ws.NextSeq)
		dup := false
		for _, w := range m.ws.Workspaces {
			for _, svc := range w.Services {
				if svc.ID == cand {
					dup = true
					break
				}
			}
			if dup {
				break
			}
		}
		if !dup {
			return cand
		}
	}
}

func (m *Module) nextUniqueArchiveID() string {
	m.syncTerminalNextSeqFromPersisted()
	ts := time.Now().Unix()
	for {
		m.ws.NextSeq++
		cand := fmt.Sprintf("arc-%d-%d", ts, m.ws.NextSeq)
		dup := false
		for _, arc := range m.ws.Archives {
			if arc.ID == cand {
				dup = true
				break
			}
		}
		if !dup {
			return cand
		}
	}
}

func (m *Module) saveTerminalWorkspacesAsync() {
	if !m.writable() || m.isDemo() {
		return
	}
	path := m.ws.WorkspacesPath
	if path == "" {
		path = m.terminalWorkspacesFilePath()
		m.ws.WorkspacesPath = path
	}
	if path == "" {
		return
	}
	m.registerSaveParticipants()
	q := m.wsSavePart.Queue()
	if q == nil {
		return
	}
	copied := make([]termkit.ProjectWorkspace, len(m.ws.Workspaces))
	for i, w := range m.ws.Workspaces {
		wc := w
		wc.Services = append([]termkit.ServiceSpec(nil), w.Services...)
		copied[i] = wc
	}
	q.Enqueue(workspacesSavePayload{path: path, list: copied}, 0)
}

func (m *Module) saveTerminalArchivesAsync() {
	if !m.writable() || m.isDemo() {
		return
	}
	path := m.ws.ArchivesPath
	if path == "" {
		path = m.terminalArchivesFilePath()
		m.ws.ArchivesPath = path
	}
	if path == "" {
		return
	}
	m.registerSaveParticipants()
	q := m.arcSavePart.Queue()
	if q == nil {
		return
	}
	copied := append([]termkit.ArchivedConversation(nil), m.ws.Archives...)
	q.Enqueue(archivesSavePayload{path: path, list: copied}, 0)
}

// FlushTerminalCommanderSaves 同步等待全部在途项目分组、次抛归档与自定义配色写盘任务完成（用于应用优雅退出前防丢数据）
func (m *Module) FlushTerminalCommanderSaves() error {
	var errs []error
	if m.wsSavePart != nil {
		if err := m.wsSavePart.Flush(); err != nil {
			errs = append(errs, err)
		}
	}
	if m.arcSavePart != nil {
		if err := m.arcSavePart.Flush(); err != nil {
			errs = append(errs, err)
		}
	}
	if m.themesSavePart != nil {
		if err := m.themesSavePart.Flush(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// prepareTerminalQuitArchives 在 UI 线程采集快照；失败重试覆盖同一记录，不提前标记会话已归档。
func (m *Module) prepareTerminalQuitArchives() {
	if m.quitDiscarded || m.isDemo() || !m.writable() {
		return
	}
	if m.ws.QuitArchives == nil {
		m.ws.QuitArchives = make(map[*terminalSession]string)
	}
	changed := false
	for _, sess := range m.ws.Sessions {
		if sess == nil || sess.IsService || sess.Archived {
			continue
		}
		rec := m.buildArchiveRecordFromSession(sess)
		if sess.AgentID == "" && strings.TrimSpace(rec.Transcript) == "" {
			continue
		}
		if id := m.ws.QuitArchives[sess]; id != "" {
			rec.ID = id
		} else {
			m.ws.QuitArchives[sess] = rec.ID
		}
		found := false
		for i := range m.ws.Archives {
			if m.ws.Archives[i].ID == rec.ID {
				m.ws.Archives[i] = rec
				found = true
				break
			}
		}
		if !found {
			m.ws.Archives = append([]termkit.ArchivedConversation{rec}, m.ws.Archives...)
		}
		changed = true
	}
	if changed {
		if len(m.ws.Archives) > 200 {
			m.ws.Archives = m.ws.Archives[:200]
		}
		m.bumpArchivesRev()
		m.saveTerminalArchivesAsync()
	}
}

// RetryLatestTerminalCommanderSaves 重新采集当前活跃终端快照并重试失败的最新落盘，保持单写者顺序。
func (m *Module) RetryLatestTerminalCommanderSaves() error {
	m.prepareTerminalQuitArchives()
	var errs []error
	if m.wsSavePart != nil {
		if err := m.wsSavePart.RetryLatest(); err != nil {
			errs = append(errs, err)
		}
	}
	if m.arcSavePart != nil {
		if err := m.arcSavePart.RetryLatest(); err != nil {
			errs = append(errs, err)
		}
	}
	if m.themesSavePart != nil {
		if err := m.themesSavePart.RetryLatest(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// DiscardTerminalCommanderSaves 关闭队列并放弃全部尚未落盘的终端项目/归档/自定义配色快照。
func (m *Module) DiscardTerminalCommanderSaves() {
	m.quitDiscarded = true
	if m.wsSavePart != nil {
		m.wsSavePart.Discard()
	}
	if m.arcSavePart != nil {
		m.arcSavePart.Discard()
	}
	if m.themesSavePart != nil {
		m.themesSavePart.Discard()
	}
}

// ReopenTerminalCommanderSaves 在用户取消退出后恢复项目分组、归档与自定义配色落盘通道。
func (m *Module) ReopenTerminalCommanderSaves() {
	m.quitDiscarded = false
	if m.wsSavePart != nil {
		m.wsSavePart.Reopen()
	}
	if m.arcSavePart != nil {
		m.arcSavePart.Reopen()
	}
	if m.themesSavePart != nil {
		m.themesSavePart.Reopen()
	}
}
