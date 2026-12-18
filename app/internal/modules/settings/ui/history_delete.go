package ui

import (
	"path/filepath"
	"sort"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type historyDeleteModalState struct {
	Open                  bool
	Title                 string
	Message               string
	Details               string
	ConfirmLabel          string
	ClearAll              bool
	TargetIDs             []string
	DeleteOrphanSnapshots bool
	OrphanLoading         bool
	OrphanReady           bool
	OrphanCount           int
	OrphanBytes           int64
	PreviewGen            uint64
}

func (m *Controller) historyCanDelete() bool {
	if m.isDemo() || m.host == nil {
		return true
	}
	return m.host.Writable()
}

func (m *Controller) historyRecordRollbackable(rec appcfg.ChangeRecord) bool {
	if st, ok := m.historySnapCache[rec.ID]; ok && st.Ready {
		return rec.CanRollback && st.Exists
	}
	return rec.CanRollback
}

func (m *Controller) historySelectedCountFor(list []appcfg.ChangeRecord) int {
	if len(m.historySelectedIDs) == 0 || len(list) == 0 {
		return 0
	}
	n := 0
	for _, r := range list {
		if m.historySelectedIDs[r.ID] {
			n++
		}
	}
	return n
}

func (m *Controller) historySelectedVisibleIDs(list []appcfg.ChangeRecord) []string {
	if len(m.historySelectedIDs) == 0 || len(list) == 0 {
		return nil
	}
	out := make([]string, 0, len(m.historySelectedIDs))
	for _, r := range list {
		if m.historySelectedIDs[r.ID] {
			out = append(out, r.ID)
		}
	}
	return out
}

func (m *Controller) historyFilteredIDs() []string {
	list := m.filteredChangeLogs()
	if len(list) == 0 {
		return nil
	}
	out := make([]string, len(list))
	for i, r := range list {
		out[i] = r.ID
	}
	return out
}

func (m *Controller) historyOlderThanIDs(age time.Duration) []string {
	if age <= 0 || len(m.changeLogs) == 0 {
		return nil
	}
	cutoff := time.Now().UTC().Add(-age)
	var out []string
	for _, r := range m.changeLogs {
		if !r.Timestamp.IsZero() && r.Timestamp.UTC().Before(cutoff) {
			out = append(out, r.ID)
		}
	}
	return out
}

func (m *Controller) historyNonRollbackableIDs() []string {
	if len(m.changeLogs) == 0 {
		return nil
	}
	var out []string
	for _, r := range m.changeLogs {
		if !m.historyRecordRollbackable(r) {
			out = append(out, r.ID)
		}
	}
	return out
}

func (m *Controller) toggleHistorySelectMode() {
	if !m.historyCanDelete() || m.historyDeleteBusy {
		return
	}
	m.historySelectMode = !m.historySelectMode
	if !m.historySelectMode {
		m.historySelectedIDs = map[string]bool{}
	} else if m.historySelectedIDs == nil {
		m.historySelectedIDs = map[string]bool{}
	}
	m.historyRev.Bump()
}

func (m *Controller) toggleHistorySelectID(id string) {
	if id == "" {
		return
	}
	if m.historySelectedIDs == nil {
		m.historySelectedIDs = map[string]bool{}
	}
	if m.historySelectedIDs[id] {
		delete(m.historySelectedIDs, id)
	} else {
		m.historySelectedIDs[id] = true
	}
	m.historyRev.Bump()
}

func (m *Controller) selectAllFilteredHistory() {
	if m.historySelectedIDs == nil {
		m.historySelectedIDs = map[string]bool{}
	}
	for _, r := range m.filteredChangeLogs() {
		m.historySelectedIDs[r.ID] = true
	}
	m.historyRev.Bump()
}

func (m *Controller) clearSelectedHistoryIDs() {
	m.historySelectedIDs = map[string]bool{}
	m.historyRev.Bump()
}

func (m *Controller) requestDeleteSingleChangeLog(rec appcfg.ChangeRecord) {
	if rec.ID == "" {
		return
	}
	actionText := changeActionLabel(rec)
	fileName := filepath.Base(rec.TargetPath)
	if fileName == "." || fileName == "" {
		fileName = firstNonEmpty(rec.AgentName, i18n.T("t_history_fallback_config_file"))
	}
	m.openHistoryDeleteModal(
		i18n.T("t_history_delete_confirm_single_title"),
		i18n.Tf("t_history_delete_confirm_single_msg", i18n.Args{
			"action": actionText,
			"file":   fileName,
			"time":   m.formatDateTimeWithTZ(rec.Timestamp),
		}),
		firstNonEmpty(rec.TargetPath, rec.Summary),
		i18n.T("t_history_delete_confirm_btn"),
		[]string{rec.ID},
		false,
	)
}

func (m *Controller) requestDeleteSelectedChangeLogs() {
	ids := m.historySelectedVisibleIDs(m.filteredChangeLogs())
	if len(ids) == 0 {
		return
	}
	m.openHistoryDeleteModal(
		i18n.T("t_history_delete_confirm_batch_title"),
		i18n.Tf("t_history_delete_confirm_selected_msg", i18n.Args{"count": len(ids)}),
		"",
		i18n.Tf("t_history_delete_confirm_count_btn", i18n.Args{"count": len(ids)}),
		ids,
		false,
	)
}

func (m *Controller) requestDeleteFilteredChangeLogs() {
	ids := m.historyFilteredIDs()
	if len(ids) == 0 {
		return
	}
	m.openHistoryDeleteModal(
		i18n.T("t_history_delete_confirm_batch_title"),
		i18n.Tf("t_history_delete_confirm_filtered_msg", i18n.Args{"count": len(ids)}),
		"",
		i18n.Tf("t_history_delete_confirm_count_btn", i18n.Args{"count": len(ids)}),
		ids,
		false,
	)
}

func (m *Controller) requestDeleteOlderChangeLogs(days int) {
	ids := m.historyOlderThanIDs(time.Duration(days) * 24 * time.Hour)
	if len(ids) == 0 {
		return
	}
	m.openHistoryDeleteModal(
		i18n.T("t_history_delete_confirm_batch_title"),
		i18n.Tf("t_history_delete_confirm_older_msg", i18n.Args{"days": days, "count": len(ids)}),
		"",
		i18n.Tf("t_history_delete_confirm_count_btn", i18n.Args{"count": len(ids)}),
		ids,
		false,
	)
}

func (m *Controller) requestDeleteNonRollbackableChangeLogs() {
	ids := m.historyNonRollbackableIDs()
	if len(ids) == 0 {
		return
	}
	m.openHistoryDeleteModal(
		i18n.T("t_history_delete_confirm_batch_title"),
		i18n.Tf("t_history_delete_confirm_invalid_msg", i18n.Args{"count": len(ids)}),
		"",
		i18n.Tf("t_history_delete_confirm_count_btn", i18n.Args{"count": len(ids)}),
		ids,
		false,
	)
}

func (m *Controller) requestClearAllChangeLogs() {
	if len(m.changeLogs) == 0 {
		return
	}
	m.openHistoryDeleteModal(
		i18n.T("t_history_delete_confirm_clear_title"),
		i18n.Tf("t_history_delete_confirm_clear_msg", i18n.Args{"count": len(m.changeLogs)}),
		"",
		i18n.T("t_history_delete_confirm_clear_btn"),
		nil,
		true,
	)
}

func (m *Controller) estimateDemoOrphanSnapshots(ids []string) (int, int64) {
	dropSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		dropSet[id] = struct{}{}
	}
	ref := make(map[string]struct{})
	cand := make(map[string]struct{})
	addPath := func(dst map[string]struct{}, p string) {
		p = strings.TrimSpace(p)
		if p != "" {
			dst[strings.ToLower(p)] = struct{}{}
		}
	}
	for _, r := range m.changeLogs {
		_, drop := dropSet[r.ID]
		if drop {
			addPath(cand, r.SnapshotPath)
			for _, f := range r.Files {
				addPath(cand, f.SnapshotPath)
				addPath(cand, f.AfterSnapshotPath)
			}
		} else {
			addPath(ref, r.SnapshotPath)
			for _, f := range r.Files {
				addPath(ref, f.SnapshotPath)
				addPath(ref, f.AfterSnapshotPath)
			}
		}
	}
	n := 0
	for k := range cand {
		if _, used := ref[k]; !used {
			n++
		}
	}
	return n, int64(n) * 1024
}

func (m *Controller) openHistoryDeleteModal(title, msg, details, confirmLabel string, ids []string, clearAll bool) {
	if !m.historyCanDelete() || m.historyDeleteBusy {
		return
	}
	if !clearAll && len(ids) == 0 {
		return
	}
	if clearAll && len(m.changeLogs) == 0 {
		return
	}
	gen := m.historyDeleteModal.PreviewGen + 1
	copiedIDs := append([]string(nil), ids...)
	if clearAll {
		copiedIDs = make([]string, len(m.changeLogs))
		for i, rec := range m.changeLogs {
			copiedIDs[i] = rec.ID
		}
	}
	m.historyDeleteModal = historyDeleteModalState{
		Open:                  true,
		Title:                 title,
		Message:               msg,
		Details:               details,
		ConfirmLabel:          confirmLabel,
		ClearAll:              clearAll,
		TargetIDs:             copiedIDs,
		DeleteOrphanSnapshots: false, // 默认保留本地快照
		PreviewGen:            gen,
	}

	if m.isDemo() {
		cnt, sz := m.estimateDemoOrphanSnapshots(copiedIDs)
		m.historyDeleteModal.OrphanReady = true
		m.historyDeleteModal.OrphanCount = cnt
		m.historyDeleteModal.OrphanBytes = sz
		m.modalRev.Bump()
		return
	}

	if m.host == nil || strings.TrimSpace(m.host.SnapDir()) == "" {
		m.historyDeleteModal.OrphanReady = true
		m.modalRev.Bump()
		return
	}

	m.historyDeleteModal.OrphanLoading = true
	m.modalRev.Bump()

	dataDir := m.host.DataDir()
	snapDir := m.host.SnapDir()
	go func() {
		prev, _ := appcfg.PreviewOrphanSnapshots(dataDir, snapDir, copiedIDs, false)
		m.updateUI(func() {
			if !m.historyDeleteModal.Open || m.historyDeleteModal.PreviewGen != gen {
				return
			}
			m.historyDeleteModal.OrphanLoading = false
			m.historyDeleteModal.OrphanReady = true
			m.historyDeleteModal.OrphanCount = prev.Count
			m.historyDeleteModal.OrphanBytes = prev.TotalBytes
			if prev.Count == 0 {
				m.historyDeleteModal.DeleteOrphanSnapshots = false
			}
			m.modalRev.Bump()
		})
	}()
}

func (m *Controller) closeHistoryDeleteModal() {
	if m.historyDeleteBusy {
		return
	}
	m.historyDeleteModal.Open = false
	m.historyDeleteModal.PreviewGen++
	m.modalRev.Bump()
}

func (m *Controller) applyDeletedChangeLogsInMemory(dropSet map[string]struct{}, updatedPredecessors []appcfg.ChangeRecord, extraRecords []appcfg.ChangeRecord) int {
	filteredBefore := m.filteredChangeLogs()
	selIdxBefore := -1
	for i, r := range filteredBefore {
		if r.ID == m.selectedChangeID {
			selIdxBefore = i
			break
		}
	}

	updatedByID := make(map[string]appcfg.ChangeRecord, len(updatedPredecessors))
	for _, upd := range updatedPredecessors {
		updatedByID[upd.ID] = upd
	}

	removed := 0
	kept := make([]appcfg.ChangeRecord, 0, len(m.changeLogs)+len(extraRecords))
	presentIDs := make(map[string]struct{}, len(m.changeLogs)+len(extraRecords))
	for _, r := range m.changeLogs {
		if _, drop := dropSet[r.ID]; drop {
			removed++
			delete(m.historySelectedIDs, r.ID)
			delete(m.historySnapCache, r.ID)
			delete(m.historySnapCheckBusy, r.ID)
			delete(m.historyFullDiffFile, r.ID)
			delete(m.historyDiffModeOverride, r.ID)
			continue
		}
		if upd, changed := updatedByID[r.ID]; changed {
			r.Files = append([]appcfg.RollbackFileEntry(nil), upd.Files...)
			r.CanRollback = upd.CanRollback
		}
		presentIDs[r.ID] = struct{}{}
		kept = append(kept, r)
	}

	mergedExtra := false
	for _, rec := range extraRecords {
		if rec.ID == "" {
			continue
		}
		if _, drop := dropSet[rec.ID]; drop {
			continue
		}
		if _, exists := presentIDs[rec.ID]; exists {
			continue
		}
		presentIDs[rec.ID] = struct{}{}
		kept = append(kept, rec)
		mergedExtra = true
	}
	if mergedExtra && len(kept) > 1 {
		sort.SliceStable(kept, func(i, j int) bool {
			ti, tj := kept[i].Timestamp, kept[j].Timestamp
			if !ti.Equal(tj) {
				return ti.After(tj)
			}
			return kept[i].ID > kept[j].ID
		})
	}
	m.changeLogs = kept

	if _, selDropped := dropSet[m.selectedChangeID]; selDropped || m.selectedChangeID == "" {
		nextSel := ""
		if selIdxBefore >= 0 {
			for i := selIdxBefore + 1; i < len(filteredBefore); i++ {
				if _, drop := dropSet[filteredBefore[i].ID]; !drop {
					nextSel = filteredBefore[i].ID
					break
				}
			}
			if nextSel == "" {
				for i := selIdxBefore - 1; i >= 0; i-- {
					if _, drop := dropSet[filteredBefore[i].ID]; !drop {
						nextSel = filteredBefore[i].ID
						break
					}
				}
			}
		}
		if nextSel == "" {
			if vis := m.filteredChangeLogs(); len(vis) > 0 {
				nextSel = vis[0].ID
			}
		}
		m.selectedChangeID = nextSel
	}
	if _, sumDropped := dropSet[m.historySummaryRecID]; sumDropped {
		m.historySummaryRecID = ""
		m.historySummaryText = ""
		m.historySummaryEditor = nil
	}

	if len(m.changeLogs) == 0 {
		m.historySelectMode = false
		m.historySelectedIDs = map[string]bool{}
	}
	m.changeLogReloadMu.Lock()
	m.changeLogGen++
	m.changeLogReloadMu.Unlock()
	m.resetHistoryDiffCache()
	m.historyRev.Bump()
	uikit.BumpChrome()
	return removed
}

func (m *Controller) confirmHistoryDeleteAsync() {
	if !m.historyDeleteModal.Open || m.historyDeleteBusy || !m.historyCanDelete() {
		return
	}
	clearAll := m.historyDeleteModal.ClearAll
	targetIDs := append([]string(nil), m.historyDeleteModal.TargetIDs...)
	if len(targetIDs) == 0 {
		return
	}
	deleteOrphans := m.historyDeleteModal.DeleteOrphanSnapshots
	demoSnaps := m.historyDeleteModal.OrphanCount
	demoBytes := m.historyDeleteModal.OrphanBytes

	m.historyDeleteModal.Open = false
	m.historyDeleteModal.PreviewGen++
	m.modalRev.Bump()

	initialDropSet := make(map[string]struct{}, len(targetIDs))
	for _, id := range targetIDs {
		initialDropSet[id] = struct{}{}
	}

	if m.isDemo() {
		removed := m.applyDeletedChangeLogsInMemory(initialDropSet, nil, nil)
		if deleteOrphans && demoSnaps > 0 {
			m.pushToast(
				i18n.T("t_history_delete_done_title"),
				i18n.Tf("t_history_delete_done_with_snaps_desc", i18n.Args{
					"count": removed,
					"snaps": demoSnaps,
					"size":  uikit.FormatBytes(demoBytes),
				}),
				"success",
			)
		} else {
			m.pushToast(
				i18n.T("t_history_delete_done_title"),
				i18n.Tf("t_history_delete_done_desc", i18n.Args{"count": removed}),
				"success",
			)
		}
		return
	}

	if m.host == nil {
		return
	}
	m.changeLogReloadMu.Lock()
	appendSeqAtStart := m.changeLogAppendedSeq
	m.changeLogReloadMu.Unlock()

	m.historyDeleteBusy = true
	m.historyRev.Bump()

	dataDir := m.host.DataDir()
	opts := appcfg.ChangeLogDeleteOptions{
		SnapDir:               m.host.SnapDir(),
		DeleteOrphanSnapshots: deleteOrphans,
	}
	go func() {
		var (
			res           appcfg.ChangeLogDeleteResult
			postRemaining []appcfg.ChangeRecord
			err           error
		)
		res, err = appcfg.DeleteChangeLogsWithOptions(dataDir, targetIDs, opts)
		if clearAll && err == nil {
			postRemaining, _ = appcfg.ListChangeLogs(dataDir, 500)
		}
		m.updateUI(func() {
			m.historyDeleteBusy = false
			if err != nil {
				m.historyRev.Bump()
				m.pushToast(i18n.T("t_history_delete_failed_title"), i18n.FormatError(err), "error")
				return
			}
			dropSet := make(map[string]struct{}, len(initialDropSet)+len(res.DeletedIDs))
			for id := range initialDropSet {
				dropSet[id] = struct{}{}
			}
			for _, id := range res.DeletedIDs {
				dropSet[id] = struct{}{}
			}
			for _, rem := range postRemaining {
				delete(dropSet, rem.ID)
			}

			removed := m.applyDeletedChangeLogsInMemory(dropSet, res.UpdatedRecords, postRemaining)
			m.changeLogReloadMu.Lock()
			hasNewAppends := m.changeLogAppendedSeq != appendSeqAtStart
			m.changeLogReloadMu.Unlock()
			if hasNewAppends {
				m.scheduleChangeLogsReload()
			}

			deletedCount := res.RecordsDeleted
			if deletedCount == 0 {
				deletedCount = removed
			}
			if res.SnapshotsDeleted > 0 {
				m.pushToast(
					i18n.T("t_history_delete_done_title"),
					i18n.Tf("t_history_delete_done_with_snaps_desc", i18n.Args{
						"count": deletedCount,
						"snaps": res.SnapshotsDeleted,
						"size":  uikit.FormatBytes(res.SnapshotBytesFreed),
					}),
					"success",
				)
			} else {
				m.pushToast(
					i18n.T("t_history_delete_done_title"),
					i18n.Tf("t_history_delete_done_desc", i18n.Args{"count": deletedCount}),
					"success",
				)
			}
		})
	}()
}

func (m *Controller) renderHistoryDeleteModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.historyDeleteModal.Open
	}, func() {
		ui.Overlay(func() {
			c := ui.Current()
			mask := uikit.NewDialogMaskLock(overlayHistoryDeleteModal, uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("hist-del-back").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop), s.ZIndex(54), uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 54)

			type delModalKey struct {
				title         string
				msg           string
				details       string
				confirmLabel  string
				deleteOrphans bool
				orphanLoading bool
				orphanReady   bool
				orphanCount   int
				orphanBytes   int64
				busy          bool
				locale        string
			}

			ui.Box().Key("hist-del-wrap").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve),
				s.Padding(12, 16), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(55), uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				panel := ui.Column().Key("hist-del-panel").Selectable().Style(
					s.Width(480), s.MaxWidth(s.Percent(100)),
					s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_history_delete_confirm_batch_title"))
				uikit.StyleFloatingPanel(panel, p, 14, false)
				mask.BindPanel(panel)

				panel.Children(func() {
					ui.DynamicOn(func() delModalKey {
						m.modalRev.Track()
						m.historyRev.Track()
						dm := m.historyDeleteModal
						return delModalKey{
							title:         dm.Title,
							msg:           dm.Message,
							details:       dm.Details,
							confirmLabel:  dm.ConfirmLabel,
							deleteOrphans: dm.DeleteOrphanSnapshots,
							orphanLoading: dm.OrphanLoading,
							orphanReady:   dm.OrphanReady,
							orphanCount:   dm.OrphanCount,
							orphanBytes:   dm.OrphanBytes,
							busy:          m.historyDeleteBusy,
							locale:        i18n.Active(),
						}
					}, func(k delModalKey) {
						// 1. 弹窗头
						ui.Row().Unselectable().Style(
							s.Width(s.Fill), s.Padding(14, 16, 10, 16), s.Gap(10), s.Align(s.Center),
						).Children(func() {
							ui.Box().Style(
								uikit.SizeAttr(32, 32), s.Radius(9),
								s.Background(p.DangerSoft), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
							).Children(func() {
								ui.Icon(uikit.IconTrash).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Danger))
							})
							ui.Text(k.title).Style(
								s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))),
								s.TextColor(p.Text), s.Grow(1), s.MinWidth(0),
							)
							uikit.RenderIconButton(p, "hist-del-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								m.closeHistoryDeleteModal()
							}).Disabled(k.busy)
						})

						// 2. 正文说明 + 可选孤立快照清理开关
						ui.Column().Style(s.Width(s.Fill), s.Padding(0, 16, 14, 16), s.Gap(10)).Children(func() {
							ui.Text(k.msg).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.Text))

							if k.details != "" {
								ui.Box().Style(
									s.Width(s.Fill), s.Padding(7, 10), s.Radius(7),
									s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
								).Children(func() {
									ui.Text(k.details).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
								})
							}

							ui.Row().Style(
								s.Width(s.Fill), s.Padding(7, 10), s.Radius(7), s.Gap(7), s.Align(s.Center),
								s.Background(p.SuccessSoft.Alpha(0.55)),
							).Children(func() {
								ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Success), s.NoShrink(true))
								ui.Text(i18n.T("t_history_delete_safe_note")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.Grow(1), s.MinWidth(0))
							})

							// 可选：同步清理无引用的非 baseline 孤立快照（默认不勾选）
							canToggleOrphans := !k.busy && (!k.orphanReady || k.orphanCount > 0)
							orphanSig := ui.NewSignal(k.deleteOrphans)
							firstWatch := true
							ui.Watch(orphanSig.Get, func(cur, _ bool) {
								if firstWatch {
									firstWatch = false
									return
								}
								if m.historyDeleteModal.DeleteOrphanSnapshots != cur {
									m.historyDeleteModal.DeleteOrphanSnapshots = cur
									m.modalRev.Bump()
								}
							})

							ui.Column().Style(
								s.Width(s.Fill), s.Padding(9, 11), s.Radius(8), s.Gap(6),
								s.Background(p.SurfaceSub.Alpha(0.7)), s.BorderWidth(1),
								s.BorderColor(func() s.Color {
									if k.deleteOrphans {
										return p.Warning.Alpha(0.6)
									}
									return p.Border
								}()),
							).Children(func() {
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
										ui.Text(i18n.T("t_history_delete_orphan_label")).Style(
											s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))),
											s.TextColor(p.Text),
										)
										var statusText string
										statusColor := p.TextMuted
										switch {
										case k.orphanLoading:
											statusText = i18n.T("t_history_delete_orphan_scanning")
										case k.orphanReady && k.orphanCount > 0:
											statusText = i18n.Tf("t_history_delete_orphan_preview", i18n.Args{
												"count": k.orphanCount,
												"size":  uikit.FormatBytes(k.orphanBytes),
											})
											statusColor = p.Warning
										case k.orphanReady:
											statusText = i18n.T("t_history_delete_orphan_none")
										}
										if statusText != "" {
											ui.Text(statusText).Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(statusColor))
										}
									})
									ui.Switch(orphanSig, "").Key("hist-del-orphan-sw").
										Label(i18n.T("t_history_delete_orphan_label")).
										Disabled(!canToggleOrphans)
								})
								if k.deleteOrphans {
									ui.Text(i18n.T("t_history_delete_orphan_warn")).Style(s.FontSize(p.FS(11)), s.TextColor(p.Warning))
								}
							})
						})

						// 3. 底栏按钮
						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						ui.Row().Unselectable().Style(
							s.Width(s.Fill), s.Padding(10, 16), s.Gap(8), s.Justify(s.End), s.Align(s.Center),
							s.Background(p.SurfaceSub.Alpha(0.35)),
						).Children(func() {
							uikit.RenderPillButton(p, "hist-del-cancel", nil, i18n.T("t_common_cancel"), false, func() {
								m.closeHistoryDeleteModal()
							}).Disabled(k.busy)
							uikit.RenderDangerAction(p, "hist-del-confirm", uikit.IconTrash, k.confirmLabel, func() {
								m.confirmHistoryDeleteAsync()
							}).Disabled(k.busy)
						})
					})
				})
			})
		})
	})
}
