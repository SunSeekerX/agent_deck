package ui

import (
	"path/filepath"
	"strings"

	codews "agent_deck/internal/modules/code_workspace"
)

func normalizeDraftLineEnding(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "CRLF") {
		return "CRLF"
	}
	if strings.EqualFold(strings.TrimSpace(raw), "LF") {
		return "LF"
	}
	return ""
}

func (m *Module) snapshotSourceDrafts() []codews.SourceDraft {
	var drafts []codews.SourceDraft
	for _, tab := range m.codeWS.Tabs {
		if tab.modified() {
			drafts = append(drafts, codews.SourceDraft{
				Path: tab.Path, Content: tab.EditBuf.String(), BaseContent: tab.DiskContent,
				LineEnding: tab.LineEnding, DiskLineEnding: tab.DiskLineEnding,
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
		if tab.EditBuf != nil {
			tab.EditBuf.Set(draft.Content)
		}
		if diskEOL := normalizeDraftLineEnding(draft.DiskLineEnding); diskEOL != "" {
			tab.DiskLineEnding = diskEOL
		}
		if curEOL := normalizeDraftLineEnding(draft.LineEnding); curEOL != "" {
			tab.LineEnding = curEOL
			if tab.EditBuf != nil {
				if curEOL == "CRLF" {
					tab.EditBuf.SetLineEnding("\r\n")
				} else {
					tab.EditBuf.SetLineEnding("\n")
				}
			}
		}
		tab.invalidateCachedText()
		m.codeWS.Tabs = append(m.codeWS.Tabs, tab)
	}
	m.syncTickNeedFlags()
}
