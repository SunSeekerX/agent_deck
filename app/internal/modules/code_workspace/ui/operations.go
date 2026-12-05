package ui

import (
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
)

// workspaceOperation tracks an exclusive UI-initiated workspace lifecycle operation until UI state is updated.
type workspaceOperation struct {
	done chan struct{}
	err  error
}

func (m *Module) workspaceChangesBlocked() bool {
	return m.codeWS.Operation != nil || m.quitSaveBusy || m.quitApproved || m.quitting
}

func workspaceOperationBusyError() error {
	return i18n.NewError("t_codews_err_operation_busy", "A workspace operation is in progress. Please try again after it finishes.", nil, nil)
}

func (m *Module) allowWorkspaceChange() bool {
	var err error
	if m.workspaceChangesBlocked() {
		err = workspaceOperationBusyError()
	} else {
		err = m.requireWritableWorkspace()
	}
	if err != nil {
		m.toast(i18n.T("t_codews_toast_ws_save_failed"), i18n.FormatError(err), "error")
		return false
	}
	return true
}

func (m *Module) beginWorkspaceOperation() (*workspaceOperation, error) {
	if m.workspaceChangesBlocked() {
		return nil, workspaceOperationBusyError()
	}
	op := &workspaceOperation{done: make(chan struct{})}
	m.codeWS.Operation = op
	return op, nil
}

func (m *Module) finishWorkspaceOperation(op *workspaceOperation, err error) {
	if m.codeWS.Operation != op {
		return
	}
	op.err = err
	m.codeWS.Operation = nil
	close(op.done)
}

func (m *Module) currentWorkspaceSaveRequest() <-chan error {
	path := m.codeWS.Data.ActiveWorkspaceFile
	q := m.ensureWSFileQueue()
	if !m.writable() || m.isDemo() || !codews.IsAgentDeckWorkspaceFile(path) || m.isActiveWorkspaceFileCorrupt(path) {
		return nil
	}
	if !m.codeWS.WorkspaceFileDirty && !q.HasPendingOrErr(path) {
		return nil
	}
	return q.SubmitWSFile(path, m.activeWorkspaceDisplayName(), m.codeWS.Data.Folders, m.codeWorkspacesDir(), m.makeManagedUpdateCallback())
}

func (m *Module) acceptWorkspaceFolderResult(epoch uint64) bool {
	if m.codeWS.WorkspaceEpoch != epoch {
		m.toast(i18n.T("t_codews_toast_add_cancelled"), i18n.T("t_codews_workspace_changed_retry"), "info")
		return false
	}
	return m.allowWorkspaceChange()
}
