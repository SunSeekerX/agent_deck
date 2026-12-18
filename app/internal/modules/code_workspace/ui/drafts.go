package ui

import (
	"path/filepath"
	"strconv"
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
		if tab == nil || tab.TruncatedPreview {
			continue
		}
		if tab.modified() {
			drafts = append(drafts, codews.SourceDraft{
				Path: tab.Path, Content: tab.EditBuf.String(), BaseContent: tab.DiskContent,
				LineEnding: tab.LineEnding, DiskLineEnding: tab.DiskLineEnding,
				Encoding: tab.Encoding, DiskEncoding: tab.DiskEncoding, CustomLang: tab.CustomLangName, Untitled: tab.Untitled,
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
		isUntitled := draft.Untitled || strings.HasPrefix(strings.ToLower(draft.Path), "untitled://")
		name := filepath.Base(draft.Path)
		relPath := draft.Path
		untitledSeq := 0
		if isUntitled {
			name = strings.TrimPrefix(draft.Path, "untitled://")
			if name == "" {
				untitledSeq = m.nextUntitledSeq()
				name = "Untitled-" + strconv.Itoa(untitledSeq)
			} else if strings.HasPrefix(name, "Untitled-") {
				if n, err := strconv.Atoi(strings.SplitN(strings.TrimPrefix(name, "Untitled-"), " ", 2)[0]); err == nil && n > 0 {
					untitledSeq = n
					if n > m.codeWS.untitledSeq {
						m.codeWS.untitledSeq = n
					}
				}
			}
			relPath = name
		}
		tab := &codeEditorTab{
			Path:        draft.Path,
			Name:        name,
			RelPath:     relPath,
			Untitled:    isUntitled,
			UntitledSeq: untitledSeq,
			SoftWrap:    m.editorCfg().SoftWrapEnabled(),
		}
		targetEnc := codews.NormalizeEncoding(draft.Encoding)
		diskEnc := targetEnc
		if strings.TrimSpace(draft.DiskEncoding) != "" {
			diskEnc = codews.NormalizeEncoding(draft.DiskEncoding)
		}
		applyLoadedCodeTabResult(tab, codews.TextFileReadResult{
			Content:  draft.BaseContent,
			Encoding: diskEnc,
			ModTime:  draft.ModTime,
			Size:     draft.Size,
		}, nil)
		tab.DiskEncoding = diskEnc
		tab.Encoding = targetEnc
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
		if strings.TrimSpace(draft.CustomLang) != "" {
			m.setTabLanguageOverride(tab, draft.CustomLang)
		}
		tab.invalidateCachedText()
		m.onCodeTabLoaded(tab)
		m.codeWS.Tabs = append(m.codeWS.Tabs, tab)
	}
	m.syncTickNeedFlags()
}

// Keep the live buffer, undo history and floating editor. A deleted path must never become a save destination.
func (m *Module) preserveDeletedDraft(tab *codeEditorTab) {
	old := tab.Path
	m.cancelAutoSaveTimer(old)
	if tab.editDebounceTimer != nil {
		tab.editDebounceTimer.Stop()
		tab.editDebounceTimer = nil
	}
	tab.editDebounceGen++
	m.syncTabLSPClose(old)
	tab.saveRevision++
	tab.LoadGen++
	tab.GitHeadGen++
	tab.ActiveLSPID = ""
	tab.lspClientRef = nil
	tab.GitHeadBuf = nil
	tab.GitHeadLoading = false
	tab.GitHeadLoaded = false
	tab.FolderID = ""
	tab.Untitled = true
	tab.UntitledSeq = m.nextUntitledSeq()
	tab.Name = "Untitled-" + strconv.Itoa(tab.UntitledSeq) + " · " + filepath.Base(old)
	tab.RelPath = tab.Name
	tab.Path = "untitled://" + tab.Name
	tab.Saving = false
	tab.Loading = false
	tab.Preview = false
	tab.closeAfterSave = false
	tab.autoSavePending = false
	tab.ExternalChanged = false
	tab.ExternalDiskContent = ""
	tab.DiskLoaded = false
	tab.invalidateCachedText()
	if equalPath(m.codeWS.ActiveTabPath, old) {
		m.codeWS.ActiveTabPath = tab.Path
	}
	if equalPath(m.codeWS.Data.SecondaryFilePath, old) {
		m.codeWS.Data.SecondaryFilePath = tab.Path
	}
	m.rekeyEditorTearOutWindow(old, tab.Path)
	m.syncTearOutWindowForTab(tab)
	m.syncPinnedFilesToConfig()
	m.touchTabMRU(tab.Path)
	m.syncTickNeedFlags()
}
