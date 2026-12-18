package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/sessions"
)

func (m *Module) checkedSessionsInList() []sessions.SessionMeta {
	if m.selectedKeys.Count() == 0 {
		return nil
	}
	out := make([]sessions.SessionMeta, 0, m.selectedKeys.Count())
	for _, s := range m.allSessions {
		if m.selectedKeys.Has(s.Key) {
			out = append(out, s)
		}
	}
	return out
}

// BatchSetPinSelectedSessions 对所有已勾选会话批量设置置顶或取消置顶状态（单次加锁与单次快照落盘）。
func (m *Module) BatchSetPinSelectedSessions(pinned bool) {
	checked := m.checkedSessionsInList()
	if len(checked) == 0 {
		return
	}
	keys := make([]string, len(checked))
	for i, s := range checked {
		keys[i] = s.Key
	}
	changed := m.annotStore().SetPinnedBatch(keys, pinned)
	m.annotRev.Add(1)
	m.selectedKeys.Clear()
	if m.pinnedOnly && m.hasActiveSearchQuery() {
		m.applySessionFilterLocked()
	} else {
		m.listRev.Bump()
	}
	if pinned {
		m.toast(i18n.T("t_sessions_batch_pin_done"), i18n.Tf("t_sessions_batch_pin_desc", i18n.Args{"count": changed}), "success")
	} else {
		m.toast(i18n.T("t_sessions_batch_unpin_done"), i18n.Tf("t_sessions_batch_unpin_desc", i18n.Args{"count": changed}), "info")
	}
}

// BatchExportSelectedSessionsMarkdownAsync 将所有已勾选会话批量导出为 Markdown 文件集合。
func (m *Module) BatchExportSelectedSessionsMarkdownAsync() {
	if m.batchExportBusy {
		return
	}
	checked := m.checkedSessionsInList()
	if len(checked) == 0 {
		return
	}
	cfg := m.cfg()
	loc := cfg.EffectiveLocation()
	tzPref := cfg.NormalizedTimeZone()
	if m.isDemo() {
		totalBytes := 0
		for _, meta := range checked {
			det := sessions.SessionDetail{Meta: meta}
			if d, ok := m.demoDetails[meta.Key]; ok {
				det = d
			}
			totalBytes += len(sessions.ExportMarkdownInLocation(det, loc, tzPref))
		}
		m.selectedKeys.Clear()
		m.toast(
			i18n.T("t_sessions_toast_demo_mode"),
			i18n.Tf("t_sessions_batch_export_demo_desc", i18n.Args{"count": len(checked), "size": uikit.FormatBytes(int64(totalBytes))}),
			"success",
		)
		return
	}

	m.batchExportBusy = true
	exportDir := filepath.Join(m.resolveExportDir(), "agent_deck_sessions_"+time.Now().Format("20060102_150405"))
	store := m.store
	enableCache := m.cfg().Storage.EnableDetailCache
	snapList := make([]sessions.SessionMeta, 0, len(checked))
	for _, meta := range checked {
		if latest, ok := m.FindSession(meta.Key); ok {
			meta = latest
		}
		snapList = append(snapList, meta)
	}

	go func() {
		if mkErr := os.MkdirAll(exportDir, 0o755); mkErr != nil {
			m.runOnUI(func() {
				m.batchExportBusy = false
				m.toast(i18n.T("t_sessions_toast_export_failed"), i18n.FormatError(mkErr), "error")
			})
			return
		}
		okCnt, failCnt := 0, 0
		repl := strings.NewReplacer("/", "_", `\`, "_", ":", "_", " ", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_")
		for idx, meta := range snapList {
			if isLocalFileSessionSource(meta.SourcePath) {
				if fi, serr := os.Stat(meta.SourcePath); serr == nil && !fi.IsDir() {
					meta.SourceSize = fi.Size()
					meta.SourceMtime = fi.ModTime().UnixMilli()
				}
			}
			det, lerr := m.loadDetail(meta, store, enableCache)
			if lerr != nil {
				failCnt++
				continue
			}
			md := sessions.ExportMarkdownInLocation(det, loc, tzPref)
			base := fmt.Sprintf("%02d_%s_%s.md", idx+1, repl.Replace(meta.AgentID), repl.Replace(uikit.TruncateText(meta.SessionID, 16)))
			if werr := os.WriteFile(filepath.Join(exportDir, base), []byte(md), 0o644); werr != nil {
				failCnt++
				continue
			}
			okCnt++
		}
		m.runOnUI(func() {
			m.batchExportBusy = false
			m.selectedKeys.Clear()
			m.listRev.Bump()
			kind := "success"
			if failCnt > 0 && okCnt > 0 {
				kind = "warning"
			} else if failCnt > 0 {
				kind = "error"
			}
			m.toast(
				i18n.T("t_sessions_batch_export_done"),
				i18n.Tf("t_sessions_batch_export_desc", i18n.Args{"ok": okCnt, "fail": failCnt, "dir": exportDir}),
				kind,
			)
		})
	}()
}

// RequestDeleteSelectedSessions 预检并二次确认后批量删除所有勾选的可删本地会话文件。
func (m *Module) RequestDeleteSelectedSessions() {
	if m.cleanupBusy {
		return
	}
	checked := m.checkedSessionsInList()
	if len(checked) == 0 {
		return
	}
	var (
		deletable  []sessions.SessionMeta
		skipped    int
		totalBytes int64
	)
	for _, s := range checked {
		if !isDeletableSessionSource(s) {
			skipped++
			continue
		}
		deletable = append(deletable, s)
		if s.SourceSize > 0 {
			totalBytes += s.SourceSize
		}
	}
	if len(deletable) == 0 {
		m.toast(i18n.T("t_sessions_batch_del_title"), i18n.T("t_sessions_batch_del_none"), "info")
		return
	}

	details := make([]string, 0, 8)
	if skipped > 0 {
		details = append(details, i18n.Tf("t_sessions_cleanup_skipped_note", i18n.Args{"count": skipped}))
	}
	limit := len(deletable)
	if limit > 6 {
		limit = 6
	}
	for i := 0; i < limit; i++ {
		s := deletable[i]
		details = append(details, fmt.Sprintf("%s · %s (%s)",
			firstNonEmpty(s.AgentName, s.AgentID),
			uikit.TruncateText(firstNonEmpty(s.Title, s.SessionID), 42),
			uikit.FormatBytes(s.SourceSize),
		))
	}
	if len(deletable) > limit {
		details = append(details, i18n.Tf("t_sessions_cleanup_more_items", i18n.Args{"count": len(deletable) - limit}))
	}

	candCopy := append([]sessions.SessionMeta(nil), deletable...)
	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_sessions_batch_del_confirm_title", i18n.Args{"count": len(candCopy)}),
		Message: i18n.Tf("t_sessions_batch_del_confirm_msg", i18n.Args{
			"count": len(candCopy),
			"size":  uikit.FormatBytes(totalBytes),
		}) + recordScopeNote(candCopy),
		Details:      strings.Join(details, "\n"),
		ConfirmLabel: i18n.Tf("t_sessions_cleanup_confirm_ok", i18n.Args{"count": len(candCopy)}),
		Danger:       true,
		OnConfirm: func() {
			m.selectedKeys.Clear()
			m.executeOldSessionCleanupAsync(candCopy)
		},
	})
}
