package ui

import (
	"agent_deck/internal/core/uikit"
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
)

const (
	sftpTailMaxDisplayBytes = 256 * 1024
	sftpTailMaxDisplayLines = 1500
)

var (
	sftpSearchReqSeq   atomic.Uint64
	sftpTailReqSeq     atomic.Uint64
	sftpDiffReqSeq     atomic.Uint64
	sftpPolicyBarWS    *sshWorkspaceState
	sftpDirSyncChecked = map[string]bool{}
	sftpDemoTailMu     sync.Mutex
	sftpDemoTailCancel context.CancelFunc
)

// --- SFTP directory bookmarks ---

func (a *Module) openAddSFTPBookmarkModal() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	a.touchSSHVaultActivity()
	hostID := firstNonEmpty(ws.sftpHostID, ws.selectedHostID)
	if hostID == "" {
		a.pushToast(i18n.T("t_ssh_toast_connect_host_first"), "", "warning")
		return
	}
	remotePath := firstNonEmpty(strings.TrimSpace(ws.sftpPath), strings.TrimSpace(ws.sftpPathInput), "~")
	name := path.Base(remotePath)
	if name == "" || name == "/" || name == "." || name == "~" {
		name = remotePath
	}
	ws.sftpBookmarkModal = sshSFTPBookmarkModalState{
		Open:       true,
		HostID:     hostID,
		Name:       name,
		RemotePath: remotePath,
	}
}

func (a *Module) commitSFTPBookmarkModal() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	a.touchSSHVaultActivity()
	m := &ws.sftpBookmarkModal
	m.ErrMsg = ""
	hostID := strings.TrimSpace(m.HostID)
	rp := strings.TrimSpace(m.RemotePath)
	name := strings.TrimSpace(m.Name)
	if hostID == "" || rp == "" {
		m.ErrMsg = i18n.T("t_ssh_sftp_bm_err_required")
		return
	}
	if name == "" {
		name = path.Base(rp)
		if name == "" || name == "/" || name == "." {
			name = rp
		}
	}

	bm := sshcore.SFTPBookmark{
		HostID:     hostID,
		Name:       name,
		RemotePath: rp,
		SortOrder:  (len(ws.sftpBookmarks) + 1) * 10,
	}

	if a.isDemo() {
		for i := range ws.sftpBookmarks {
			if ws.sftpBookmarks[i].HostID == hostID && ws.sftpBookmarks[i].RemotePath == rp {
				ws.sftpBookmarks[i].Name = name
				m.Open = false
				a.pushToast(i18n.T("t_ssh_sftp_bm_saved"), name, "success")
				return
			}
		}
		bm.ID = "demo-bm-" + uuid.NewString()[:6]
		bm.CreatedAt = time.Now().UnixMilli()
		ws.sftpBookmarks = append(ws.sftpBookmarks, bm)
		m.Open = false
		a.pushToast(i18n.T("t_ssh_sftp_bm_saved"), name, "success")
		return
	}

	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		m.ErrMsg = ro
		return
	}
	for _, existing := range ws.sftpBookmarks {
		if existing.HostID == hostID && existing.RemotePath == rp {
			bm.ID = existing.ID
			bm.SortOrder = existing.SortOrder
			bm.CreatedAt = existing.CreatedAt
			break
		}
	}
	saved, err := ws.store.SaveSFTPBookmark(bm)
	if err != nil {
		m.ErrMsg = i18n.FormatError(err)
		return
	}
	a.reloadSSHSFTPBookmarksOnly()
	m.Open = false
	a.pushToast(i18n.T("t_ssh_sftp_bm_saved"), saved.Name, "success")
}

func (a *Module) deleteSFTPBookmark(id string) {
	ws := a.sshWS
	if ws == nil || strings.TrimSpace(id) == "" {
		return
	}
	if a.isDemo() {
		kept := make([]sshcore.SFTPBookmark, 0, len(ws.sftpBookmarks))
		for _, bm := range ws.sftpBookmarks {
			if bm.ID != id {
				kept = append(kept, bm)
			}
		}
		ws.sftpBookmarks = kept
		a.pushToast(i18n.T("t_ssh_sftp_bm_deleted"), "", "info")
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		a.pushToast(i18n.T("t_ssh_sftp_op_failed"), ro, "error")
		return
	}
	if err := ws.store.DeleteSFTPBookmark(id); err != nil {
		a.pushToast(i18n.T("t_ssh_sftp_op_failed"), i18n.FormatError(err), "error")
		return
	}
	a.reloadSSHSFTPBookmarksOnly()
	a.pushToast(i18n.T("t_ssh_sftp_bm_deleted"), "", "info")
}

func (a *Module) sftpBookmarksForHost(hostID string) []sshcore.SFTPBookmark {
	ws := a.sshWS
	if ws == nil || strings.TrimSpace(hostID) == "" {
		return nil
	}
	var out []sshcore.SFTPBookmark
	for _, bm := range ws.sftpBookmarks {
		if bm.HostID == hostID {
			out = append(out, bm)
		}
	}
	return out
}

func (a *Module) renderSSHSFTPBookmarksBar(p uikit.Palette) {
	ws := a.sshWS
	if ws == nil {
		return
	}

	ui.Column().Key("sftp-ext-bar").Style(style.NoShrink(true), style.Padding(0, 8, 5, 8), style.Gap(4)).Children(func() {
		// Compact directory bookmark chips row
		ui.Row().Style(style.Gap(4), style.Align(style.Center), style.Wrap(true)).Children(func() {
			a.renderSSHTinyBtn(p, "sftp-bm-add", uikit.IconPin, i18n.T("t_ssh_sftp_bm_add_btn"), false, func() {
				a.openAddSFTPBookmarkModal()
				a.bumpModal()
			})

			ui.DynamicOn(func() uint64 {
				a.sftpRev.Track()
				a.treeRev.Track()
				hostID := firstNonEmpty(ws.sftpHostID, ws.selectedHostID)
				bms := a.sftpBookmarksForHost(hostID)
				h := newSSHHash64()
				h.writeString(ws.sftpHostID)
				h.writeString(ws.sftpPath)
				h.writeInt(len(bms))
				for _, bm := range bms {
					h.writeString(bm.ID)
					h.writeString(bm.HostID)
					h.writeString(bm.Name)
					h.writeString(bm.RemotePath)
				}
				return h.sum()
			}, func(_ uint64) {
				hostID := firstNonEmpty(ws.sftpHostID, ws.selectedHostID)
				bms := a.sftpBookmarksForHost(hostID)
				for _, bm := range bms {
					bmCopy := bm
					active := ws.sftpHostID == bmCopy.HostID && ws.sftpPath == bmCopy.RemotePath
					chipAttrs := []style.Attr{
						style.Height(22),
						style.Padding(0, 7),
						style.Radius(6),
						style.Align(style.Center),
						style.Gap(4),
						style.Cursor(style.CursorPointer),
						style.NoShrink(true),
						style.BorderWidth(1),
					}
					if active {
						chipAttrs = append(chipAttrs, style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder))
					} else {
						chipAttrs = append(chipAttrs,
							style.Background(p.Card),
							style.BorderColor(p.Border),
							style.Hover(style.Background(p.CardHover), style.BorderColor(p.BorderStrong)),
						)
					}
					chip := ui.ButtonBase().Key("sftp-bm-"+bmCopy.ID).Style(chipAttrs...).Label(bmCopy.RemotePath)
					fg := p.TextSecondary
					if active {
						fg = p.Accent
					}
					chip.Children(func() {
						ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(10.5, 10.5), style.TextColor(fg), style.NoShrink(true))
						ui.Text(uikit.TruncateText(bmCopy.Name, 18)).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(fg), style.SingleLine(true))
					})
					chip.OnClick(uikit.Action(func() {
						a.loadSFTPDirAsync(bmCopy.HostID, bmCopy.RemotePath)
						a.bumpSFTP()
					}))
					chip.ContextMenu(func(m *ui.Menu) {
						m.Item(i18n.T("t_ssh_sftp_menu_open_dir")).OnClick(uikit.Action(func() {
							a.loadSFTPDirAsync(bmCopy.HostID, bmCopy.RemotePath)
							a.bumpSFTP()
						}))
						m.Item(i18n.T("t_ssh_sftp_menu_cd_here")).OnClick(uikit.Action(func() {
							a.syncTerminalCDToSFTP(bmCopy.RemotePath)
						}))
						m.Separator()
						m.Item(i18n.T("t_ssh_sftp_bm_delete_menu")).OnClick(uikit.Action(func() {
							a.deleteSFTPBookmark(bmCopy.ID)
							a.bumpSFTP()
						}))
					})
				}
			})
		})

		// Compact extended tools row: remote search, directory compare, transfer policy
		ui.Row().Style(style.Gap(4), style.Align(style.Center), style.Wrap(true)).Children(func() {
			a.renderSSHTinyBtnReactive(p, "sftp-ext-search",
				func() *ui.SVG { return uikit.IconSearch },
				func() string { return i18n.T("t_ssh_sftp_ext_search_btn") },
				func() bool { a.modalRev.Track(); return ws.sftpSearchModal.Open },
				func() {
					a.openSFTPSearchModal()
					a.bumpModal()
				})
			a.renderSSHTinyBtnReactive(p, "sftp-ext-sync",
				func() *ui.SVG { return uikit.IconDiff },
				func() string { return i18n.T("t_ssh_sftp_ext_dir_sync_btn") },
				func() bool { a.modalRev.Track(); return ws.sftpDiffModal.Open && ws.sftpDiffModal.Mode == "dir" },
				func() {
					a.openSFTPDirSyncModal()
					a.bumpModal()
				})
			a.renderSSHTinyBtnReactive(p, "sftp-ext-policy",
				func() *ui.SVG { return uikit.IconSliders },
				func() string { return i18n.T("t_ssh_sftp_ext_policy_btn") },
				func() bool { a.sftpRev.Track(); return sftpPolicyBarWS == ws },
				func() {
					if sftpPolicyBarWS == ws {
						sftpPolicyBarWS = nil
					} else {
						sftpPolicyBarWS = ws
					}
					a.bumpSFTP()
				})
		})

		// Expandable inline SFTP transfer policy settings bar
		ui.Show(func() bool {
			a.sftpRev.Track()
			return sftpPolicyBarWS == ws
		}, func() {
			cfg := &a.sshCfg
			ui.Column().Key("sftp-policy-inline").Style(style.Width(style.Fill), style.Padding(7, 8), style.Gap(5), style.Radius(7), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
				ui.Row().Style(style.Gap(4), style.Align(style.Center), style.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_ssh_sftp_policy_conflict_label")).Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.SingleLine(true))
					for _, opt := range []struct {
						id    string
						label string
					}{
						{"overwrite", i18n.T("t_ssh_sftp_policy_overwrite")},
						{"overwrite_newer", i18n.T("t_ssh_sftp_policy_newer")},
						{"skip", i18n.T("t_ssh_sftp_policy_skip")},
						{"rename", i18n.T("t_ssh_sftp_policy_rename")},
					} {
						optCopy := opt
						renderSSHToggleChipReactive(p, "sftp-pol-"+optCopy.id,
							func() string { return optCopy.label },
							func() bool { a.sftpRev.Track(); return cfg.SFTPConflictPolicy == optCopy.id },
							func() {
								cfg.SFTPConflictPolicy = optCopy.id
								a.applySSHSettingsToTabs()
								a.bumpSFTP()
							})
					}
				})
				ui.Row().Style(style.Gap(4), style.Align(style.Center), style.Wrap(true)).Children(func() {
					renderSSHToggleChipReactive(p, "sftp-pol-resume",
						func() string { return i18n.T("t_ssh_sftp_policy_resume") },
						func() bool { a.sftpRev.Track(); return cfg.SFTPResumeEnabled },
						func() {
							cfg.SFTPResumeEnabled = !cfg.SFTPResumeEnabled
							a.applySSHSettingsToTabs()
							a.bumpSFTP()
						})
					renderSSHToggleChipReactive(p, "sftp-pol-pack",
						func() string { return i18n.T("t_ssh_sftp_policy_pack") },
						func() bool { a.sftpRev.Track(); return cfg.SFTPPackSmallFiles },
						func() {
							cfg.SFTPPackSmallFiles = !cfg.SFTPPackSmallFiles
							a.applySSHSettingsToTabs()
							a.bumpSFTP()
						})
				})
				if len(ws.availExtEditors) > 0 {
					ui.Row().Style(style.Gap(4), style.Align(style.Center), style.Wrap(true)).Children(func() {
						ui.Text(i18n.T("t_ssh_sftp_policy_ext_editor")).Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.SingleLine(true))
						for _, ed := range ws.availExtEditors {
							edCopy := ed
							renderSSHToggleChipReactive(p, "sftp-ed-"+edCopy.ID,
								func() string { return edCopy.Name },
								func() bool {
									a.sftpRev.Track()
									return strings.TrimSpace(cfg.SFTPExternalEditor) == strings.TrimSpace(edCopy.Command)
								},
								func() {
									cfg.SFTPExternalEditor = edCopy.Command
									a.saveSSHConfigAsync()
									a.bumpSFTP()
								})
						}
					})
				}
			})
		})
	})
}

// --- External editor hot-sync ---

func (a *Module) openRemoteFileExternalEditor(hostID, remotePath, editorCmd string) {
	ws := a.sshWS
	if ws == nil || strings.TrimSpace(hostID) == "" || strings.TrimSpace(remotePath) == "" {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	cmd := strings.TrimSpace(editorCmd)
	if cmd == "" {
		cmd = strings.TrimSpace(a.sshCfg.SFTPExternalEditor)
	}
	fileName := path.Base(remotePath)

	if a.isDemo() {
		now := time.Now()
		for i := range ws.extEditSessions {
			if ws.extEditSessions[i].HostID == hostID && ws.extEditSessions[i].RemotePath == remotePath {
				ws.extEditSessions[i].SyncCount++
				ws.extEditSessions[i].LastSyncAt = now
				a.pushToast(i18n.T("t_ssh_extedit_opened_title"), fileName, "success")
				return
			}
		}
		ws.extEditSessions = append([]sftpExternalEditSession{{
			ID:          "demo-ext-" + uuid.NewString()[:6],
			HostID:      hostID,
			RemotePath:  remotePath,
			LocalPath:   filepath.Join(os.TempDir(), "agentdeck_extedit", fileName),
			EditorCmd:   firstNonEmpty(cmd, "system"),
			RemoteMtime: now,
			LastSyncAt:  now,
			SyncCount:   1,
			Active:      true,
		}}, ws.extEditSessions...)
		a.pushToast(i18n.T("t_ssh_extedit_opened_title"), i18n.Tf("t_ssh_extedit_opened_desc", i18n.Args{"file": fileName}), "success")
		return
	}

	if ws.pool == nil || ws.sftpMgr == nil {
		a.pushToast(i18n.T("t_ssh_toast_remote_open_failed"), i18n.T("t_ssh_sftp_err_not_connected"), "warning")
		return
	}
	lease, ok := ws.pool.GetActiveLease(hostID)
	if !ok {
		a.pushToast(i18n.T("t_ssh_toast_remote_open_failed"), i18n.T("t_ssh_toast_not_connected"), "warning")
		return
	}
	if ws.extEditMgr == nil {
		ws.extEditMgr = sftpNewExternalEditManager()
	}
	mgr := ws.extEditMgr
	sftpMgr := ws.sftpMgr

	onSync := func(sess sftpExternalEditSession, err error) {
		snap := mgr.ListSessions()
		a.updateUI(func() {
			if a.sshWS != ws {
				return
			}
			ws.extEditSessions = snap
			if err != nil {
				a.pushToast(i18n.T("t_ssh_extedit_sync_failed"), path.Base(sess.RemotePath)+" · "+i18n.FormatError(err), "error")
				return
			}
			a.pushToast(
				i18n.T("t_ssh_extedit_synced_title"),
				i18n.Tf("t_ssh_extedit_synced_desc", i18n.Args{"file": path.Base(sess.RemotePath), "count": sess.SyncCount}),
				"success",
			)
			if ws.sftpHostID == sess.HostID && ws.sftpPath == path.Dir(sess.RemotePath) {
				a.loadSFTPDirAsync(sess.HostID, ws.sftpPath)
			}
		})
	}
	onConflict := func(conflict sftpExternalEditConflict) {
		snap := mgr.ListSessions()
		a.updateUI(func() {
			if a.sshWS != ws {
				return
			}
			ws.extEditSessions = snap
			ws.extEditConflictModal = sshExtEditConflictModalState{
				Open:     true,
				Conflict: conflict,
			}
		})
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		sess, err := mgr.OpenForExternalEdit(ctx, sftpMgr, lease, hostID, remotePath, cmd, onSync, onConflict)
		snap := mgr.ListSessions()
		a.updateUI(func() {
			if a.sshWS != ws {
				return
			}
			ws.extEditSessions = snap
			if err != nil {
				a.pushToast(i18n.T("t_ssh_extedit_open_failed"), i18n.FormatError(err), "error")
				return
			}
			name := fileName
			if sess != nil {
				name = path.Base(sess.RemotePath)
			}
			a.pushToast(i18n.T("t_ssh_extedit_opened_title"), i18n.Tf("t_ssh_extedit_opened_desc", i18n.Args{"file": name}), "success")
		})
	}()
}

func (a *Module) resolveExtEditConflict(action string) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	m := &ws.extEditConflictModal
	if !m.Open || m.Busy {
		return
	}
	sessID := m.Conflict.SessionID
	remotePath := m.Conflict.RemotePath
	fileName := path.Base(remotePath)

	switch action {
	case "stop":
		m.Open = false
		m.Busy = false
		m.ErrMsg = ""
		a.stopExtEditSessionAsync(sessID, fileName)

	case "force_push":
		if a.isDemo() {
			m.Open = false
			m.ErrMsg = ""
			a.pushToast(i18n.T("t_ssh_extedit_force_pushed"), fileName, "success")
			return
		}
		if ws.extEditMgr == nil || sessID == "" {
			m.Open = false
			return
		}
		mgr := ws.extEditMgr
		m.Busy = true
		m.ErrMsg = ""
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			err := mgr.ForcePushSession(ctx, sessID)
			snap := mgr.ListSessions()
			a.updateUI(func() {
				if a.sshWS != ws {
					return
				}
				ws.extEditSessions = snap
				ws.extEditConflictModal.Busy = false
				if err != nil {
					ws.extEditConflictModal.ErrMsg = i18n.FormatError(err)
					return
				}
				ws.extEditConflictModal.Open = false
				ws.extEditConflictModal.ErrMsg = ""
				a.pushToast(i18n.T("t_ssh_extedit_force_pushed"), fileName, "success")
			})
		}()

	case "pull_remote":
		if a.isDemo() {
			m.Open = false
			m.ErrMsg = ""
			a.pushToast(i18n.T("t_ssh_extedit_pulled_remote"), fileName, "info")
			return
		}
		if ws.extEditMgr == nil || sessID == "" {
			m.Open = false
			return
		}
		mgr := ws.extEditMgr
		m.Busy = true
		m.ErrMsg = ""
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			err := mgr.PullRemoteSession(ctx, sessID)
			snap := mgr.ListSessions()
			a.updateUI(func() {
				if a.sshWS != ws {
					return
				}
				ws.extEditSessions = snap
				ws.extEditConflictModal.Busy = false
				if err != nil {
					ws.extEditConflictModal.ErrMsg = i18n.FormatError(err)
					return
				}
				ws.extEditConflictModal.Open = false
				ws.extEditConflictModal.ErrMsg = ""
				a.pushToast(i18n.T("t_ssh_extedit_pulled_remote"), fileName, "success")
			})
		}()
	}
}

func (a *Module) stopExtEditSessionAsync(sessionID, fileName string) {
	ws := a.sshWS
	if ws == nil || sessionID == "" {
		return
	}
	a.touchSSHVaultActivity()
	if a.isDemo() {
		kept := make([]sftpExternalEditSession, 0, len(ws.extEditSessions))
		for _, s := range ws.extEditSessions {
			if s.ID != sessionID {
				kept = append(kept, s)
			}
		}
		ws.extEditSessions = kept
		if fileName != "" {
			a.pushToast(i18n.T("t_ssh_extedit_stopped_title"), fileName, "info")
		}
		return
	}
	if ws.extEditMgr == nil {
		return
	}
	mgr := ws.extEditMgr
	go func() {
		preservedPath, _ := mgr.StopSessionPreserved(sessionID)
		snap := mgr.ListSessions()
		a.updateUI(func() {
			if a.sshWS != ws {
				return
			}
			ws.extEditSessions = snap
			if preservedPath != "" {
				a.pushToast(
					i18n.T("t_ssh_extedit_stopped_preserved_title"),
					i18n.Tf("t_ssh_extedit_stopped_preserved_desc", i18n.Args{"path": preservedPath}),
					"warning",
				)
				return
			}
			if fileName != "" {
				a.pushToast(i18n.T("t_ssh_extedit_stopped_title"), fileName, "info")
			}
		})
	}()
}

func (a *Module) renderSSHSFTPActiveExtEditsBar(p uikit.Palette) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	ui.Show(func() bool {
		a.sftpRev.Track()
		return len(ws.extEditSessions) > 0
	}, func() {
		ui.DynamicOn(func() uint64 {
			a.sftpRev.Track()
			h := newSSHHash64()
			h.writeInt(len(ws.extEditSessions))
			for _, sess := range ws.extEditSessions {
				h.writeString(sess.ID)
				h.writeString(sess.RemotePath)
				h.writeInt(sess.SyncCount)
				h.writeString(sess.LastErr)
			}
			return h.sum()
		}, func(_ uint64) {
			if len(ws.extEditSessions) == 0 {
				return
			}
			ui.Column().Key("sftp-extedit-active-bar").Style(style.NoShrink(true), style.Padding(6, 8), style.Gap(4), style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder), style.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(5)).Children(func() {
					ui.Icon(uikit.IconExternalLink).Style(uikit.SizeAttr(11.5, 11.5), style.TextColor(p.Accent), style.NoShrink(true))
					ui.Text(i18n.Tf("t_ssh_extedit_active_title", i18n.Args{"count": len(ws.extEditSessions)})).
						Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Accent), style.Grow(1), style.SingleLine(true))
				})
				for _, sess := range ws.extEditSessions {
					sc := sess
					ui.Row().Key("exted-row-"+sc.ID).Style(style.Width(style.Fill), style.Padding(3, 6), style.Gap(5), style.Radius(5), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
						ui.Text(path.Base(sc.RemotePath)).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.Font(p.Mono()), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
						uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_ssh_extedit_sync_count", i18n.Args{"count": sc.SyncCount}))
						if sc.LastErr != "" {
							ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(11, 11), style.TextColor(p.Warning), style.NoShrink(true))
						}
						a.renderSSHTinyBtn(p, "exted-stop-"+sc.ID, uikit.IconStop, i18n.T("t_ssh_extedit_stop_btn"), false, func() {
							a.stopExtEditSessionAsync(sc.ID, path.Base(sc.RemotePath))
							a.bumpSFTP()
						})
					})
				}
			})
		})
	})
}

// --- Remote SFTP file & content search ---

func (a *Module) openSFTPSearchModal() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	a.touchSSHVaultActivity()
	hostID := firstNonEmpty(ws.sftpHostID, ws.selectedHostID)
	if hostID == "" {
		a.pushToast(i18n.T("t_ssh_toast_connect_host_first"), "", "warning")
		return
	}
	rootDir := firstNonEmpty(strings.TrimSpace(ws.sftpPath), "~")
	prevQuery := ws.sftpSearchModal.Query
	prevContent := ws.sftpSearchModal.SearchContent
	ws.sftpSearchModal = sshSFTPSearchModalState{
		Open:          true,
		HostID:        hostID,
		RootDir:       rootDir,
		Query:         prevQuery,
		SearchContent: prevContent,
	}
}

func (a *Module) runSFTPSearchAsync() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if a.guardSSHVaultLocked() {
		ws.sftpSearchModal.ErrMsg = i18n.T("t_ssh_vault_locked_desc")
		return
	}
	a.touchSSHVaultActivity()
	m := &ws.sftpSearchModal
	q := strings.TrimSpace(m.Query)
	if q == "" {
		m.ErrMsg = i18n.T("t_ssh_sftp_search_err_empty")
		return
	}
	hostID := firstNonEmpty(m.HostID, ws.sftpHostID, ws.selectedHostID)
	rootDir := firstNonEmpty(strings.TrimSpace(m.RootDir), "~")
	searchContent := m.SearchContent
	m.ErrMsg = ""
	m.Hits = nil

	if a.isDemo() {
		m.Hits = runDemoSFTPSearch(ws, rootDir, q, searchContent)
		m.Loading = false
		return
	}

	if ws.pool == nil {
		m.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}
	lease, ok := ws.pool.GetActiveLease(hostID)
	if !ok {
		m.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}

	seq := sftpSearchReqSeq.Add(1)
	m.Loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
		defer cancel()
		hits, err := sftpSearchRemoteFiles(ctx, lease, rootDir, q, searchContent, 150)
		a.updateUI(func() {
			if a.sshWS != ws || sftpSearchReqSeq.Load() != seq {
				return
			}
			ws.sftpSearchModal.Loading = false
			if err != nil {
				ws.sftpSearchModal.ErrMsg = i18n.FormatError(err)
				return
			}
			ws.sftpSearchModal.Hits = hits
		})
	}()
}

func runDemoSFTPSearch(ws *sshWorkspaceState, rootDir, query string, searchContent bool) []sftpRemoteSearchHit {
	resolvedRoot := sftpResolvePath(rootDir, "/home/deploy")
	inRoot := func(p string) bool {
		if resolvedRoot == "/" || resolvedRoot == "" {
			return true
		}
		return p == resolvedRoot || strings.HasPrefix(p, resolvedRoot+"/")
	}
	lowQ := strings.ToLower(query)
	var hits []sftpRemoteSearchHit

	if searchContent {
		paths := make([]string, 0, len(ws.demoSFTPFiles))
		for fp := range ws.demoSFTPFiles {
			if inRoot(fp) {
				paths = append(paths, fp)
			}
		}
		sort.Strings(paths)
		for _, fp := range paths {
			content := ws.demoSFTPFiles[fp]
			perFile := 0
			for idx, line := range strings.Split(content, "\n") {
				if strings.Contains(strings.ToLower(line), lowQ) {
					hits = append(hits, sftpRemoteSearchHit{
						Path:    fp,
						Line:    idx + 1,
						Snippet: uikit.TruncateText(strings.TrimSpace(line), 160),
					})
					perFile++
					if perFile >= 5 {
						break
					}
				}
			}
		}
		return hits
	}

	seen := map[string]bool{}
	for _, entries := range ws.demoSFTPDirs {
		for _, e := range entries {
			if seen[e.Path] || !inRoot(e.Path) {
				continue
			}
			if strings.Contains(strings.ToLower(e.Name), lowQ) || strings.Contains(strings.ToLower(e.Path), lowQ) {
				seen[e.Path] = true
				hits = append(hits, sftpRemoteSearchHit{Path: e.Path, IsDir: e.IsDir})
			}
		}
	}
	for fp := range ws.demoSFTPFiles {
		if seen[fp] || !inRoot(fp) {
			continue
		}
		if strings.Contains(strings.ToLower(fp), lowQ) {
			seen[fp] = true
			hits = append(hits, sftpRemoteSearchHit{Path: fp, IsDir: false})
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Path < hits[j].Path })
	return hits
}

// --- Large remote log Tail preview & live follow ---

func (a *Module) openSFTPTailModal(hostID, remotePath string) {
	ws := a.sshWS
	if ws == nil || strings.TrimSpace(remotePath) == "" {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	a.stopSFTPTailStreamLocked()
	hostID = firstNonEmpty(hostID, ws.sftpHostID, ws.selectedHostID)
	ws.sftpTailModal = sshSFTPTailModalState{
		Open:       true,
		HostID:     hostID,
		RemotePath: remotePath,
		Lines:      200,
	}
	a.loadSFTPTailAsync(false)
}

func (a *Module) stopSFTPTailStreamLocked() {
	sftpTailReqSeq.Add(1)
	sftpDemoTailMu.Lock()
	if sftpDemoTailCancel != nil {
		sftpDemoTailCancel()
		sftpDemoTailCancel = nil
	}
	sftpDemoTailMu.Unlock()
	if a.sshWS == nil {
		return
	}
	m := &a.sshWS.sftpTailModal
	if m.Stream != nil {
		old := m.Stream
		m.Stream = nil
		go func() { _ = old.Close() }()
	}
	m.Following = false
	m.Loading = false
}

func (a *Module) closeSFTPTailModal() {
	a.stopSFTPTailStreamLocked()
	if a.sshWS != nil {
		a.sshWS.sftpTailModal.Open = false
	}
}

func (a *Module) loadSFTPTailAsync(follow bool) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	a.stopSFTPTailStreamLocked()

	m := &ws.sftpTailModal
	lines := m.Lines
	if lines <= 0 {
		lines = 200
		m.Lines = lines
	}
	hostID := firstNonEmpty(m.HostID, ws.sftpHostID, ws.selectedHostID)
	remotePath := strings.TrimSpace(m.RemotePath)
	m.ErrMsg = ""
	if remotePath == "" {
		m.ErrMsg = i18n.T("t_ssh_sftp_tail_err_path")
		return
	}

	seq := sftpTailReqSeq.Add(1)

	if a.isDemo() {
		baseContent := buildDemoTailContent(ws, remotePath, lines)
		m.Content = baseContent
		m.Loading = false
		m.Following = follow
		if follow {
			ctx, cancel := context.WithCancel(context.Background())
			sftpDemoTailMu.Lock()
			sftpDemoTailCancel = cancel
			sftpDemoTailMu.Unlock()
			go func() {
				ticker := time.NewTicker(1800 * time.Millisecond)
				defer ticker.Stop()
				tick := 0
				for {
					select {
					case <-ctx.Done():
						return
					case <-a.stopCh:
						return
					case now := <-ticker.C:
						tick++
						line := fmt.Sprintf("%s [INFO] worker-%d request_id=req-%04d latency=%dms status=200",
							now.Format("2006-01-02 15:04:05"), (tick%4)+1, 1000+tick, 14+(tick*7)%35)
						a.updateUI(func() {
							if a.sshWS != ws || !ws.sftpTailModal.Open || sftpTailReqSeq.Load() != seq {
								return
							}
							ws.sftpTailModal.Content = appendBoundedTailLines(ws.sftpTailModal.Content, []string{line})
						})
					}
				}
			}()
		}
		return
	}

	if ws.pool == nil {
		m.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}
	lease, ok := ws.pool.GetActiveLease(hostID)
	if !ok {
		m.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}

	m.Loading = true
	m.Following = follow

	if !follow {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
			defer cancel()
			text, err := sftpReadRemoteTailLines(ctx, lease, remotePath, lines)
			a.updateUI(func() {
				if a.sshWS != ws || sftpTailReqSeq.Load() != seq {
					return
				}
				ws.sftpTailModal.Loading = false
				if err != nil {
					ws.sftpTailModal.ErrMsg = i18n.FormatError(err)
					return
				}
				ws.sftpTailModal.Content = trimTailContent(text)
			})
		}()
		return
	}

	// Live tail -F with 120ms batched UI flushes to keep 60fps under heavy log bursts
	m.Content = ""
	go func() {
		var (
			bufMu   sync.Mutex
			pending []string
		)
		flushPending := func() {
			bufMu.Lock()
			if len(pending) == 0 {
				bufMu.Unlock()
				return
			}
			batch := pending
			pending = nil
			bufMu.Unlock()
			a.updateUI(func() {
				if a.sshWS != ws || !ws.sftpTailModal.Open || sftpTailReqSeq.Load() != seq {
					return
				}
				ws.sftpTailModal.Content = appendBoundedTailLines(ws.sftpTailModal.Content, batch)
			})
		}

		stream, err := sftpStartRemoteTailFollow(context.Background(), lease, remotePath, lines, func(line string) {
			bufMu.Lock()
			pending = append(pending, line)
			if len(pending) > sftpTailMaxDisplayLines {
				pending = append([]string(nil), pending[len(pending)-sftpTailMaxDisplayLines:]...)
			}
			bufMu.Unlock()
		})
		if err != nil {
			a.updateUI(func() {
				if a.sshWS != ws || sftpTailReqSeq.Load() != seq {
					return
				}
				ws.sftpTailModal.Loading = false
				ws.sftpTailModal.Following = false
				ws.sftpTailModal.ErrMsg = i18n.FormatError(err)
			})
			return
		}

		a.updateUI(func() {
			if a.sshWS != ws || !ws.sftpTailModal.Open || sftpTailReqSeq.Load() != seq {
				go func() { _ = stream.Close() }()
				return
			}
			ws.sftpTailModal.Loading = false
			ws.sftpTailModal.Stream = stream
		})

		ticker := time.NewTicker(120 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stream.Done():
				flushPending()
				serr := stream.Err()
				a.updateUI(func() {
					if a.sshWS != ws || sftpTailReqSeq.Load() != seq {
						return
					}
					ws.sftpTailModal.Following = false
					if ws.sftpTailModal.Stream == stream {
						ws.sftpTailModal.Stream = nil
					}
					if serr != nil {
						ws.sftpTailModal.ErrMsg = i18n.FormatError(serr)
					}
				})
				return
			case <-a.stopCh:
				_ = stream.Close()
				return
			case <-ticker.C:
				flushPending()
			}
		}
	}()
}

func buildDemoTailContent(ws *sshWorkspaceState, remotePath string, lines int) string {
	if raw, ok := ws.demoSFTPFiles[remotePath]; ok && strings.TrimSpace(raw) != "" {
		return trimTailContent(raw)
	}
	now := time.Now()
	count := min(lines, 18)
	out := make([]string, 0, count)
	for i := count; i >= 1; i-- {
		ts := now.Add(-time.Duration(i*3) * time.Second).Format("2006-01-02 15:04:05")
		level := "INFO"
		msg := fmt.Sprintf("inference batch=%d tokens=1024 throughput=84.2 tok/s", 420-i)
		if i%7 == 0 {
			level = "WARN"
			msg = "kv-cache pressure above 78%, scheduling prefix eviction"
		}
		out = append(out, fmt.Sprintf("%s [%s] %s: %s", ts, level, path.Base(remotePath), msg))
	}
	return strings.Join(out, "\n")
}

func appendBoundedTailLines(existing string, batch []string) string {
	if len(batch) == 0 {
		return existing
	}
	added := strings.Join(batch, "\n")
	if existing == "" {
		return trimTailContent(added)
	}
	return trimTailContent(existing + "\n" + added)
}

func trimTailContent(text string) string {
	if len(text) > sftpTailMaxDisplayBytes {
		cut := len(text) - sftpTailMaxDisplayBytes
		if nl := strings.IndexByte(text[cut:], '\n'); nl >= 0 && cut+nl+1 < len(text) {
			text = text[cut+nl+1:]
		} else {
			text = text[cut:]
		}
	}
	if strings.Count(text, "\n") > sftpTailMaxDisplayLines {
		parts := strings.Split(text, "\n")
		if len(parts) > sftpTailMaxDisplayLines {
			text = strings.Join(parts[len(parts)-sftpTailMaxDisplayLines:], "\n")
		}
	}
	return text
}

// --- Directory compare & sync, plus file Unified Diff ---

func (a *Module) openSFTPDirSyncModal() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	hostID := firstNonEmpty(ws.sftpHostID, ws.selectedHostID)
	if hostID == "" {
		a.pushToast(i18n.T("t_ssh_toast_connect_host_first"), "", "warning")
		return
	}
	remoteDir := firstNonEmpty(strings.TrimSpace(ws.sftpPath), "~")
	sftpDirSyncChecked = map[string]bool{}
	ws.sftpDiffModal = sshSFTPDiffModalState{
		Open:       true,
		Mode:       "dir",
		HostID:     hostID,
		RemotePath: remoteDir,
	}

	if a.isDemo() {
		now := time.Now()
		ws.sftpDiffModal.LocalPath = `C:\workspace\deploy`
		ws.sftpDiffModal.DirItems = []sftpDirDiffItem{
			{RelPath: "deploy.sh", LocalSize: 2048, RemoteSize: 1842, LocalMtime: now, RemoteMtime: now.Add(-time.Hour), Kind: sftpDiffLocalNewer},
			{RelPath: "config/staging.env", LocalSize: 512, LocalMtime: now, Kind: sftpDiffLocalOnly},
			{RelPath: "docker-compose.yml", LocalSize: 2490, RemoteSize: 2490, LocalMtime: now.Add(-3 * time.Hour), RemoteMtime: now.Add(-3 * time.Hour), Kind: sftpDiffSame},
			{RelPath: "logs/runtime.log", RemoteSize: 18420, RemoteMtime: now.Add(-5 * time.Minute), Kind: sftpDiffRemoteOnly},
			{RelPath: ".claude/settings.json", LocalSize: 410, RemoteSize: 428, LocalMtime: now.Add(-2 * time.Hour), RemoteMtime: now.Add(-15 * time.Minute), Kind: sftpDiffRemoteNewer},
		}
		for _, it := range ws.sftpDiffModal.DirItems {
			if it.Kind != sftpDiffSame {
				sftpDirSyncChecked[it.RelPath] = true
			}
		}
		return
	}

	a.pickLocalDirAndCompareSFTP()
}

func (a *Module) pickLocalDirAndCompareSFTP() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	m := &ws.sftpDiffModal
	hostID := m.HostID
	remoteDir := m.RemotePath
	if a.isDemo() || a.disableDesktop() {
		if m.LocalPath != "" {
			a.compareSFTPDirAsync(hostID, m.LocalPath, remoteDir)
		}
		return
	}
	title := i18n.T("t_ssh_sftp_sync_pick_local_dir")
	go func() {
		dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    a.win(),
			Title:     title,
			Directory: true,
		})
		if err != nil || len(dirs) == 0 {
			return
		}
		localDir := dirs[0]
		a.updateUI(func() {
			if a.sshWS != ws || !ws.sftpDiffModal.Open {
				return
			}
			ws.sftpDiffModal.LocalPath = localDir
			a.compareSFTPDirAsync(hostID, localDir, remoteDir)
		})
	}()
}

func (a *Module) compareSFTPDirAsync(hostID, localDir, remoteDir string) {
	ws := a.sshWS
	if ws == nil || strings.TrimSpace(localDir) == "" {
		return
	}
	if a.guardSSHVaultLocked() {
		ws.sftpDiffModal.ErrMsg = i18n.T("t_ssh_vault_locked_desc")
		return
	}
	a.touchSSHVaultActivity()
	m := &ws.sftpDiffModal
	m.ErrMsg = ""
	if a.isDemo() {
		m.Loading = false
		return
	}
	if ws.pool == nil || ws.sftpMgr == nil {
		m.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}
	lease, ok := ws.pool.GetActiveLease(hostID)
	if !ok {
		m.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}
	seq := sftpDiffReqSeq.Add(1)
	m.Loading = true
	sftpMgr := ws.sftpMgr
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		items, err := sftpCompareLocalAndRemoteDir(ctx, sftpMgr, lease, localDir, remoteDir, 6)
		a.updateUI(func() {
			if a.sshWS != ws || sftpDiffReqSeq.Load() != seq {
				return
			}
			ws.sftpDiffModal.Loading = false
			if err != nil {
				ws.sftpDiffModal.ErrMsg = i18n.FormatError(err)
				return
			}
			ws.sftpDiffModal.DirItems = items
			sftpDirSyncChecked = map[string]bool{}
			for _, it := range items {
				if it.Kind != sftpDiffSame {
					sftpDirSyncChecked[it.RelPath] = true
				}
			}
		})
	}()
}

func (a *Module) executeSFTPDirSyncSelected() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	m := &ws.sftpDiffModal
	if m.Mode != "dir" || len(m.DirItems) == 0 {
		return
	}

	var selected []sftpDirDiffItem
	for _, it := range m.DirItems {
		if sftpDirSyncChecked[it.RelPath] && it.Kind != sftpDiffSame {
			selected = append(selected, it)
		}
	}
	if len(selected) == 0 {
		m.ErrMsg = i18n.T("t_ssh_sftp_sync_none_selected")
		return
	}
	m.ErrMsg = ""

	if a.isDemo() {
		uploads, downloads := 0, 0
		for i := range m.DirItems {
			if !sftpDirSyncChecked[m.DirItems[i].RelPath] {
				continue
			}
			switch m.DirItems[i].Kind {
			case sftpDiffLocalOnly, sftpDiffLocalNewer, sftpDiffSizeDiff:
				uploads++
				m.DirItems[i].Kind = sftpDiffSame
			case sftpDiffRemoteOnly, sftpDiffRemoteNewer:
				downloads++
				m.DirItems[i].Kind = sftpDiffSame
			}
			delete(sftpDirSyncChecked, m.DirItems[i].RelPath)
		}
		a.pushToast(
			i18n.T("t_ssh_sftp_sync_enqueued_title"),
			i18n.Tf("t_ssh_sftp_sync_enqueued_desc", i18n.Args{"up": uploads, "down": downloads}),
			"success",
		)
		return
	}

	if ws.pool == nil || ws.xferQueue == nil {
		m.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}
	lease, ok := ws.pool.GetActiveLease(m.HostID)
	if !ok {
		m.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}
	localRoot := m.LocalPath
	remoteRoot := m.RemotePath
	xferQueue := ws.xferQueue
	sftpMgr := ws.sftpMgr

	go func() {
		uploads, downloads := 0, 0
		var firstErr error
		for _, it := range selected {
			localTarget := filepath.Join(localRoot, filepath.FromSlash(it.RelPath))
			remoteTarget := path.Join(remoteRoot, it.RelPath)
			switch it.Kind {
			case sftpDiffLocalOnly, sftpDiffLocalNewer, sftpDiffSizeDiff:
				if it.IsDir {
					if sftpMgr != nil {
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						_ = sftpMgr.Mkdir(ctx, lease, remoteTarget)
						cancel()
					}
					continue
				}
				if _, err := xferQueue.EnqueueUpload(lease, localTarget, path.Dir(remoteTarget)); err != nil {
					if firstErr == nil {
						firstErr = err
					}
				} else {
					uploads++
				}
			case sftpDiffRemoteOnly, sftpDiffRemoteNewer:
				if it.IsDir {
					_ = os.MkdirAll(localTarget, 0o755)
					continue
				}
				localParent := filepath.Dir(localTarget)
				_ = os.MkdirAll(localParent, 0o755)
				if _, err := xferQueue.EnqueueDownload(lease, remoteTarget, localParent, it.RemoteSize); err != nil {
					if firstErr == nil {
						firstErr = err
					}
				} else {
					downloads++
				}
			}
		}
		a.updateUI(func() {
			if a.sshWS != ws {
				return
			}
			if uploads+downloads > 0 {
				a.pushToast(
					i18n.T("t_ssh_sftp_sync_enqueued_title"),
					i18n.Tf("t_ssh_sftp_sync_enqueued_desc", i18n.Args{"up": uploads, "down": downloads}),
					"success",
				)
				ws.sftpDiffModal.Open = false
			} else if firstErr != nil {
				ws.sftpDiffModal.ErrMsg = i18n.FormatError(firstErr)
			}
		})
	}()
}

func (a *Module) openSFTPFileDiffWithLocal(entry sftpEntry) {
	ws := a.sshWS
	if ws == nil || entry.IsDir {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	hostID := firstNonEmpty(ws.sftpHostID, ws.selectedHostID)
	if hostID == "" {
		a.pushToast(i18n.T("t_ssh_toast_connect_host_first"), "", "warning")
		return
	}
	hostLabel := hostID
	if h, ok := a.findSSHHost(hostID); ok {
		hostLabel = h.Name
	}

	if a.isDemo() {
		remoteText := ws.demoSFTPFiles[entry.Path]
		if remoteText == "" {
			remoteText = "server {\n  listen 443 ssl;\n  server_name api.prod.internal;\n  proxy_read_timeout 60s;\n}\n"
		}
		localText := strings.Replace(remoteText, "60s", "120s", 1)
		if localText == remoteText {
			localText = remoteText + "# local preview change\n"
		}
		oldLbl := "local/" + entry.Name
		newLbl := hostLabel + ":" + entry.Path
		lines, unified := sftpComputeUnifiedDiff(oldLbl, newLbl, localText, remoteText)
		ws.sftpDiffModal = sshSFTPDiffModalState{
			Open:       true,
			Mode:       "file",
			HostID:     hostID,
			LocalPath:  oldLbl,
			RemotePath: entry.Path,
			DiffLines:  lines,
			UnifiedTxt: unified,
			OldLabel:   oldLbl,
			NewLabel:   newLbl,
		}
		return
	}

	if ws.pool == nil || ws.sftpMgr == nil {
		a.pushToast(i18n.T("t_ssh_toast_remote_read_failed"), i18n.T("t_ssh_sftp_err_not_connected"), "warning")
		return
	}
	lease, ok := ws.pool.GetActiveLease(hostID)
	if !ok {
		a.pushToast(i18n.T("t_ssh_toast_remote_read_failed"), i18n.T("t_ssh_toast_not_connected"), "warning")
		return
	}
	if a.disableDesktop() {
		return
	}
	pickTitle := i18n.Tf("t_ssh_sftp_diff_pick_local_file", i18n.Args{"name": entry.Name})
	sftpMgr := ws.sftpMgr
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: a.win(),
			Title:  pickTitle,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		localPath := paths[0]
		seq := sftpDiffReqSeq.Add(1)
		a.updateUI(func() {
			if a.sshWS != ws {
				return
			}
			ws.sftpDiffModal = sshSFTPDiffModalState{
				Open:       true,
				Mode:       "file",
				HostID:     hostID,
				LocalPath:  localPath,
				RemotePath: entry.Path,
				OldLabel:   localPath,
				NewLabel:   hostLabel + ":" + entry.Path,
				Loading:    true,
			}
		})

		info, serr := os.Stat(localPath)
		if serr != nil {
			a.updateUI(func() {
				if a.sshWS == ws && sftpDiffReqSeq.Load() == seq {
					ws.sftpDiffModal.Loading = false
					ws.sftpDiffModal.ErrMsg = serr.Error()
				}
			})
			return
		}
		if info.Size() > sftpDefaultMaxEditBytes {
			a.updateUI(func() {
				if a.sshWS == ws && sftpDiffReqSeq.Load() == seq {
					ws.sftpDiffModal.Loading = false
					ws.sftpDiffModal.ErrMsg = i18n.T("t_ssh_sftp_diff_file_too_large")
				}
			})
			return
		}
		localBytes, rerr := os.ReadFile(localPath)
		if rerr != nil {
			a.updateUI(func() {
				if a.sshWS == ws && sftpDiffReqSeq.Load() == seq {
					ws.sftpDiffModal.Loading = false
					ws.sftpDiffModal.ErrMsg = rerr.Error()
				}
			})
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		remoteText, _, remErr := sftpMgr.ReadTextFile(ctx, lease, entry.Path, sftpDefaultMaxEditBytes)
		if remErr != nil {
			a.updateUI(func() {
				if a.sshWS == ws && sftpDiffReqSeq.Load() == seq {
					ws.sftpDiffModal.Loading = false
					ws.sftpDiffModal.ErrMsg = i18n.FormatError(remErr)
				}
			})
			return
		}
		oldLbl := localPath
		newLbl := hostLabel + ":" + entry.Path
		diffLines, unified := sftpComputeUnifiedDiff(oldLbl, newLbl, string(localBytes), remoteText)
		a.updateUI(func() {
			if a.sshWS != ws || sftpDiffReqSeq.Load() != seq {
				return
			}
			ws.sftpDiffModal.Loading = false
			ws.sftpDiffModal.DiffLines = diffLines
			ws.sftpDiffModal.UnifiedTxt = unified
			ws.sftpDiffModal.OldLabel = oldLbl
			ws.sftpDiffModal.NewLabel = newLbl
		})
	}()
}

func (a *Module) openSFTPFileDiffBetweenHosts(leftHostID, leftPath, rightHostID, rightPath string) {
	ws := a.sshWS
	if ws == nil || strings.TrimSpace(leftHostID) == "" || strings.TrimSpace(leftPath) == "" {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	if strings.TrimSpace(rightPath) == "" {
		rightPath = leftPath
	}
	if strings.TrimSpace(rightHostID) == "" {
		for _, h := range ws.hosts {
			if h.ID != leftHostID && h.EffectiveProtocol() == sshcore.ProtocolSSH {
				rightHostID = h.ID
				break
			}
		}
	}
	leftLabel := leftHostID
	if h, ok := a.findSSHHost(leftHostID); ok {
		leftLabel = h.Name
	}
	rightLabel := rightHostID
	if h, ok := a.findSSHHost(rightHostID); ok {
		rightLabel = h.Name
	}
	oldLbl := leftLabel + ":" + leftPath
	newLbl := rightLabel + ":" + rightPath

	ws.sftpDiffModal = sshSFTPDiffModalState{
		Open:       true,
		Mode:       "file",
		HostID:     leftHostID,
		RemotePath: leftPath,
		RightHost:  rightHostID,
		RightPath:  rightPath,
		OldLabel:   oldLbl,
		NewLabel:   newLbl,
	}

	if rightHostID == "" {
		ws.sftpDiffModal.ErrMsg = i18n.T("t_ssh_sftp_diff_need_second_host")
		return
	}

	if a.isDemo() {
		leftText := ws.demoSFTPFiles[leftPath]
		if leftText == "" {
			leftText = "worker_processes auto;\nhttp {\n  keepalive_timeout 65;\n  upstream api { server 10.24.8.101:8000; }\n}\n"
		}
		rightText := strings.Replace(leftText, "10.24.8.101", "10.24.8.102", 1)
		if rightText == leftText {
			rightText = leftText + "# staging override on " + rightLabel + "\n"
		}
		lines, unified := sftpComputeUnifiedDiff(oldLbl, newLbl, leftText, rightText)
		ws.sftpDiffModal.DiffLines = lines
		ws.sftpDiffModal.UnifiedTxt = unified
		return
	}

	if ws.pool == nil || ws.sftpMgr == nil {
		ws.sftpDiffModal.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}
	leftLease, okL := ws.pool.GetActiveLease(leftHostID)
	if !okL {
		ws.sftpDiffModal.ErrMsg = i18n.Tf("t_ssh_toast_remote_not_connected_desc", i18n.Args{"host": leftLabel})
		return
	}
	rightLease, okR := ws.pool.GetActiveLease(rightHostID)
	if !okR {
		ws.sftpDiffModal.ErrMsg = i18n.Tf("t_ssh_toast_remote_not_connected_desc", i18n.Args{"host": rightLabel})
		return
	}

	seq := sftpDiffReqSeq.Add(1)
	ws.sftpDiffModal.Loading = true
	sftpMgr := ws.sftpMgr

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		var (
			wg                  sync.WaitGroup
			leftText, rightText string
			leftErr, rightErr   error
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			leftText, _, leftErr = sftpMgr.ReadTextFile(ctx, leftLease, leftPath, sftpDefaultMaxEditBytes)
		}()
		go func() {
			defer wg.Done()
			rightText, _, rightErr = sftpMgr.ReadTextFile(ctx, rightLease, rightPath, sftpDefaultMaxEditBytes)
		}()
		wg.Wait()

		a.updateUI(func() {
			if a.sshWS != ws || sftpDiffReqSeq.Load() != seq {
				return
			}
			ws.sftpDiffModal.Loading = false
			if leftErr != nil {
				ws.sftpDiffModal.ErrMsg = leftLabel + ": " + i18n.FormatError(leftErr)
				return
			}
			if rightErr != nil {
				ws.sftpDiffModal.ErrMsg = rightLabel + ": " + i18n.FormatError(rightErr)
				return
			}
			diffLines, unified := sftpComputeUnifiedDiff(oldLbl, newLbl, leftText, rightText)
			ws.sftpDiffModal.DiffLines = diffLines
			ws.sftpDiffModal.UnifiedTxt = unified
		})
	}()
}

func (a *Module) openSFTPDirItemFileDiff(it sftpDirDiffItem) {
	ws := a.sshWS
	if ws == nil || it.IsDir || strings.TrimSpace(it.RelPath) == "" {
		return
	}
	m := ws.sftpDiffModal
	hostID := m.HostID
	localFile := filepath.Join(m.LocalPath, filepath.FromSlash(it.RelPath))
	remoteFile := path.Join(m.RemotePath, it.RelPath)
	hostLabel := hostID
	if h, ok := a.findSSHHost(hostID); ok {
		hostLabel = h.Name
	}
	oldLbl := localFile
	newLbl := hostLabel + ":" + remoteFile

	if a.isDemo() {
		remoteText := ws.demoSFTPFiles[remoteFile]
		if remoteText == "" {
			remoteText = "# remote " + it.RelPath + "\nversion: 2\nworkers: 4\n"
		}
		localText := strings.Replace(remoteText, "workers: 4", "workers: 8", 1)
		if localText == remoteText {
			localText = remoteText + "# local edit\n"
		}
		lines, unified := sftpComputeUnifiedDiff(oldLbl, newLbl, localText, remoteText)
		ws.sftpDiffModal = sshSFTPDiffModalState{
			Open:       true,
			Mode:       "file",
			HostID:     hostID,
			LocalPath:  localFile,
			RemotePath: remoteFile,
			DiffLines:  lines,
			UnifiedTxt: unified,
			OldLabel:   oldLbl,
			NewLabel:   newLbl,
		}
		return
	}

	if ws.pool == nil || ws.sftpMgr == nil {
		ws.sftpDiffModal.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}
	lease, ok := ws.pool.GetActiveLease(hostID)
	if !ok {
		ws.sftpDiffModal.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}
	seq := sftpDiffReqSeq.Add(1)
	ws.sftpDiffModal = sshSFTPDiffModalState{
		Open:       true,
		Mode:       "file",
		HostID:     hostID,
		LocalPath:  localFile,
		RemotePath: remoteFile,
		OldLabel:   oldLbl,
		NewLabel:   newLbl,
		Loading:    true,
	}
	sftpMgr := ws.sftpMgr
	go func() {
		localBytes, rerr := os.ReadFile(localFile)
		if rerr != nil {
			a.updateUI(func() {
				if a.sshWS == ws && sftpDiffReqSeq.Load() == seq {
					ws.sftpDiffModal.Loading = false
					ws.sftpDiffModal.ErrMsg = rerr.Error()
				}
			})
			return
		}
		if int64(len(localBytes)) > sftpDefaultMaxEditBytes {
			a.updateUI(func() {
				if a.sshWS == ws && sftpDiffReqSeq.Load() == seq {
					ws.sftpDiffModal.Loading = false
					ws.sftpDiffModal.ErrMsg = i18n.T("t_ssh_sftp_diff_file_too_large")
				}
			})
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		remoteText, _, remErr := sftpMgr.ReadTextFile(ctx, lease, remoteFile, sftpDefaultMaxEditBytes)
		a.updateUI(func() {
			if a.sshWS != ws || sftpDiffReqSeq.Load() != seq {
				return
			}
			ws.sftpDiffModal.Loading = false
			if remErr != nil {
				ws.sftpDiffModal.ErrMsg = i18n.FormatError(remErr)
				return
			}
			lines, unified := sftpComputeUnifiedDiff(oldLbl, newLbl, string(localBytes), remoteText)
			ws.sftpDiffModal.DiffLines = lines
			ws.sftpDiffModal.UnifiedTxt = unified
		})
	}()
}
