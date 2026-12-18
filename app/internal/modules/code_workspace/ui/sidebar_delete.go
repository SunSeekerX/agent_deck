package ui

import (
	"agent_deck/internal/kit/winfs"
	"context"
	"path/filepath"
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
)

func (m *Module) confirmDeleteTreeSelection() {
	items := m.selectedTreeItems(true)
	if len(items) == 0 || !m.canChangeTreeItems(items) {
		return
	}
	for _, it := range items {
		if codews.IsRemoteSSHURI(strings.TrimSpace(it.path)) {
			m.toast(i18n.T("t_codews_delproj_subdir_modal_title"), i18n.T("t_codews_delproj_err_ssh_unsupported"), "warning")
			return
		}
	}
	// 多选集合中只要包含任意文件夹（或子项目目录），统一升级进入专属占用/LSP/未保存预检删除弹窗（#22）
	for _, it := range items {
		if it.dir {
			m.OpenDeleteTreeSelectionModal(items)
			return
		}
	}

	m.confirmFileDeletion(items)
}

// Pure files retain the lightweight confirmation. Capture type and identity before presenting it.
func (m *Module) confirmFileDeletion(items []treeSelectionItem) {
	if !m.allowWorkspaceChange() || len(items) == 0 {
		return
	}
	epoch, revision := m.codeWS.WorkspaceEpoch, m.codeWS.WorkspaceRevision
	targets := make([]deleteTargetEntry, 0, len(items))
	for _, it := range items {
		if it.dir || codews.IsRemoteSSHURI(it.path) || !filepath.IsAbs(it.path) {
			return
		}
		d, u, w := envscan.ToWSLUnixPath(it.path)
		targets = append(targets, deleteTargetEntry{CleanPath: it.path, DisplayName: filepath.Base(it.path), IsWSLUNC: w, WSLDistro: d, WSLUnixPath: u})
	}
	probe := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		for i := range targets {
			t := &targets[i]
			id, err := captureDeleteIdentity(ctx, *t)
			if err != nil {
				return err
			}
			t.Identity = id
			st, _ := probeFolderRecycleSupportOS(t.diskPath())
			if st == recycleStatusProbeError {
				return winfs.ErrUnsupportedRecyclePath
			}
			t.Recycle = st
		}
		return nil
	}
	show := func(err error) {
		if epoch != m.codeWS.WorkspaceEpoch || revision != m.codeWS.WorkspaceRevision {
			return
		}
		if err != nil && !m.isDemo() && m.shouldRunWorkspaceIOAsync() {
			m.toast(i18n.T("t_codews_tree_toast_op_failed"), m.maskFreeText(deleteFailureMessage(err)), "error")
			return
		}
		m.confirmBoundFiles(items, targets, epoch, revision)
	}
	if m.isDemo() {
		show(nil)
		return
	}
	if !m.shouldRunWorkspaceIOAsync() {
		show(probe())
		return
	}
	go func() { err := probe(); m.updateUI(func() { show(err) }) }()
}

func (m *Module) confirmBoundFiles(items []treeSelectionItem, targets []deleteTargetEntry, epoch, revision uint64) {
	var recycle, permanent []string
	for _, item := range targets {
		if item.Recycle == recycleStatusSupported {
			recycle = append(recycle, item.CleanPath)
		} else {
			permanent = append(permanent, item.CleanPath)
		}
	}
	title := i18n.T("t_codews_tree_confirm_recycle_title")
	confirm := i18n.T("t_disk_action_recycle")
	var messages, details []string
	if len(permanent) > 0 {
		title = i18n.T("t_codews_tree_confirm_delete_title")
		confirm = i18n.T("t_disk_action_delete_perm")
		messages = append(messages, i18n.Tf("t_codews_tree_confirm_delete_msg", i18n.Args{"name": treeItemSummary(permanent[0], len(permanent)), "path": permanent[0]}))
		details = append(details, i18n.Tf("t_disk_multi_btn_delete_perm", i18n.Args{"count": len(permanent)}), strings.Join(permanent, "\n"))
	}
	if len(recycle) > 0 {
		messages = append(messages, i18n.Tf("t_codews_tree_confirm_recycle_msg", i18n.Args{"name": treeItemSummary(recycle[0], len(recycle)), "path": recycle[0]}))
		details = append(details, i18n.Tf("t_disk_multi_btn_recycle", i18n.Args{"count": len(recycle)}), strings.Join(recycle, "\n"))
	}
	_, dirty, snapshot := m.snapshotOpenTabsWithinTargets(targets)
	if dirty > 0 {
		messages = append(messages, i18n.Tf("t_codews_delproj_unsaved_warn", i18n.Args{"count": dirty}))
	}
	m.confirm(host.ConfirmSpec{
		Title: title, Message: strings.Join(messages, "\n"), Details: strings.Join(details, "\n"),
		ConfirmLabel: confirm, Danger: true,
		OnConfirm: func() {
			if m.isDemo() || epoch != m.codeWS.WorkspaceEpoch || revision != m.codeWS.WorkspaceRevision || !m.canChangeTreeItems(items) {
				return
			}
			if !m.allowWorkspaceChange() || m.codeWS.DeleteFolderModal.Open {
				return
			}
			for _, t := range targets {
				if !t.Identity.Valid {
					return
				}
			}
			m.codeWS.DeleteFolderModalSeq++
			dm := workspaceDeleteFolderModalState{
				Open: true, Gen: m.codeWS.DeleteFolderModalSeq, Epoch: epoch, Revision: revision, Targets: targets,
				DisplayName: treeItemSummary(targets[0].DisplayName, len(targets)), TargetSignature: buildDeleteTargetsSignature(targets),
				TargetPath: targets[0].CleanPath, CanRecycle: len(recycle) > 0, DeleteMode: "recycle",
				ConfirmPermanent: len(permanent) > 0, UnsavedSnapshot: snapshot, UnsavedTabCount: dirty,
			}
			m.codeWS.DeleteFolderModal = dm
			m.bumpOverlayVisibility(&m.modalRev)
			m.CommitDeleteFolderModalAsync()
		},
	})
}
