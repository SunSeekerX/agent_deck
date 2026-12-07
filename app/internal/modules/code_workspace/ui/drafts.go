package ui

import (
	"path/filepath"

	codews "agent_deck/internal/modules/code_workspace"
)

func (m *Module) snapshotSourceDrafts() []codews.SourceDraft {
	var drafts []codews.SourceDraft
	for _, tab := range m.codeWS.Tabs {
		if tab.modified() {
			drafts = append(drafts, codews.SourceDraft{
				Path: tab.Path, Content: tab.EditBuf.String(), BaseContent: tab.DiskContent,
				DiskLoaded: tab.DiskLoaded, ModTime: tab.ModTime, Size: tab.Size,
			})
		}
	}
	return drafts
}

func (m *Module) restoreSourceDrafts(drafts []codews.SourceDraft) {
	for _, draft := range drafts {
		if draft.Path == "" {
			continue
		}
		duplicate := false
		for _, tab := range m.codeWS.Tabs {
			if equalPath(tab.Path, draft.Path) {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		tab := &codeEditorTab{Path: draft.Path, Name: filepath.Base(draft.Path), RelPath: draft.Path, SoftWrap: true}
		applyLoadedCodeTabResult(tab, codews.TextFileReadResult{Content: draft.BaseContent, ModTime: draft.ModTime, Size: draft.Size}, nil)
		tab.DiskLoaded = draft.DiskLoaded
		tab.EditBuf.Set(draft.Content)
		tab.invalidateCachedText()
		m.codeWS.Tabs = append(m.codeWS.Tabs, tab)
	}
	m.syncTickNeedFlags()
}
