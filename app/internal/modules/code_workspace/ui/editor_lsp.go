package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	lsp "agent_deck/internal/drivers/lsp"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type lspRenameModalState struct {
	ReqGen  uint64
	Open    bool
	TabPath string
	Pos     lsp.Position
	OldName string
	NewName string
	ErrMsg  string
	Busy    bool
	Origin  lspEditOrigin
	Input   *ui.TextInputElement
}

type lspCodeActionsModalState struct {
	Open    bool
	ReqGen  uint64
	TabPath string
	Actions []lsp.CodeAction
	Loading bool
	ErrMsg  string
	Origin  lspEditOrigin
}

// lspTabSyncQueue serializes didOpen -> didChange -> didSave -> didClose and query EnsureOpen
// per document path so late goroutines can never deliver stale text or resurrect a closed document (#29/#30).
type lspTabSyncQueue struct {
	mu         sync.Mutex
	closed     bool
	gen        uint64
	lastBufVer uint64
	jobs       []func()
	active     bool
}

func (q *lspTabSyncQueue) enqueue(fn func()) {
	q.mu.Lock()
	q.jobs = append(q.jobs, fn)
	if q.active {
		q.mu.Unlock()
		return
	}
	q.active = true
	q.mu.Unlock()
	go func() {
		for {
			q.mu.Lock()
			if len(q.jobs) == 0 {
				q.active = false
				q.mu.Unlock()
				return
			}
			job := q.jobs[0]
			q.jobs = q.jobs[1:]
			q.mu.Unlock()
			job()
		}
	}()
}

type lspQuerySnapshot struct {
	manager *lsp.Manager
	epoch   uint64
	q       *lspTabSyncQueue
	gen     uint64
	buf     *editor.Buffer
	version uint64
	path    string
}

func (m *Module) captureLSPQuery(tab *codeEditorTab) lspQuerySnapshot {
	snap := lspQuerySnapshot{path: tab.Path, buf: tab.EditBuf, version: tab.EditBuf.Version(), manager: m.codeWS.LSP}
	if snap.manager != nil && !m.codeWS.Data.DisableLSP && !m.isDemo() && !codews.IsRemoteSSHURI(tab.Path) {
		snap.epoch = snap.manager.Generation()
		snap.q = m.getOrCreateLSPSyncQueue(tab.Path)
		snap.q.mu.Lock()
		snap.gen = snap.q.gen
		snap.q.mu.Unlock()
	}
	return snap
}

func (s lspQuerySnapshot) current(m *Module) bool {
	t := m.findWorkspaceCodeTab(s.path)
	return t != nil && t.EditBuf == s.buf && t.EditBuf.Version() == s.version
}

func (s lspQuerySnapshot) valid(client *lsp.Client) bool {
	if s.q == nil || s.manager.Generation() != s.epoch || !s.manager.OwnsClient(client) || s.buf.Version() != s.version {
		return false
	}
	s.q.mu.Lock()
	defer s.q.mu.Unlock()
	return !s.q.closed && s.q.gen == s.gen && s.q.lastBufVer <= s.version
}

// Keep a result local to its queued job. A canceled caller never reads data
// being mutated by a later callback, even when the queue is still busy.
func (s lspQuerySnapshot) sync(ctx context.Context, client *lsp.Client, langID, text string) bool {
	if ctx.Err() != nil || !s.valid(client) {
		return false
	}
	done := make(chan bool, 1)
	s.q.enqueue(func() {
		if ctx.Err() != nil || !s.valid(client) {
			done <- false
			return
		}
		s.q.mu.Lock()
		if s.q.closed || s.q.gen != s.gen || s.version < s.q.lastBufVer {
			s.q.mu.Unlock()
			done <- false
			return
		}
		s.q.lastBufVer = s.version
		s.q.mu.Unlock()
		if ctx.Err() != nil {
			done <- false
			return
		}
		err := client.EnsureOpen(lsp.PathToURI(s.path), langID, text)
		done <- err == nil && s.valid(client)
	})
	select {
	case ok := <-done:
		return ok && ctx.Err() == nil && s.valid(client)
	case <-ctx.Done():
		return false
	}
}

func (m *Module) getOrCreateLSPSyncQueue(absPath string) *lspTabSyncQueue {
	k := canonicalTabPathKey(absPath)
	m.codeWS.lspSyncMu.Lock()
	defer m.codeWS.lspSyncMu.Unlock()
	if m.codeWS.lspSyncQueues == nil {
		m.codeWS.lspSyncQueues = map[string]*lspTabSyncQueue{}
	}
	q := m.codeWS.lspSyncQueues[k]
	if q == nil {
		q = &lspTabSyncQueue{}
		m.codeWS.lspSyncQueues[k] = q
	}
	return q
}

func toLSPCustomSpecs(items []codews.CustomLSPServerConfig) []lsp.CustomServerSpec {
	if len(items) == 0 {
		return nil
	}
	out := make([]lsp.CustomServerSpec, 0, len(items))
	for _, it := range items {
		out = append(out, lsp.CustomServerSpec{
			ID:          it.ID,
			DisplayName: it.Name,
			Command:     it.Command,
			Args:        append([]string(nil), it.Args...),
			Extensions:  append([]string(nil), it.Extensions...),
			Enabled:     it.Enabled,
		})
	}
	return out
}

// ensureLSPManager lazily constructs and configures the L2 LSP manager rooted at <DataDir>/lsp_servers.
func (m *Module) ensureLSPManager() *lsp.Manager {
	if m.codeWS.LSP != nil {
		m.codeWS.LSP.SetDisabled(m.codeWS.Data.DisableLSP)
		return m.codeWS.LSP
	}
	dd := m.dataDir()
	if dd == "" && m.codeWS.StatePath != "" {
		dd = filepath.Dir(m.codeWS.StatePath)
	}
	rootDir := filepath.Join(dd, "lsp_servers")
	mgr := lsp.NewManager(rootDir)
	mgr.SetDisabled(m.codeWS.Data.DisableLSP)
	mgr.SetCustomSpecs(toLSPCustomSpecs(m.codeWS.Data.CustomLSPServers))
	m.bindLSPCallbacks(mgr)
	mgr.SetStatusChangedHandler(func() {
		m.updateUI(func() {
			if m.quitting {
				return
			}
			m.refreshAllTabsActiveLSPBadges()
			m.editorRev.Bump()
			if m.cwsPower != nil && m.cwsPower.LSPExtModal.Open {
				m.cwsPower.LSPExtModal.Statuses = mgr.SnapshotStatuses()
				m.modalRev.Bump()
			}
		})
	})
	m.codeWS.LSP = mgr
	return mgr
}

func (m *Module) shutdownLSPManager() {
	if m.codeWS.LSP != nil {
		m.codeWS.LSP.Close()
	}
}

func (m *Module) canUseLSPForTab(tab *codeEditorTab) bool {
	if tab == nil || tab.Untitled || tab.IsBinary || tab.TooLarge || tab.TruncatedPreview || tab.isRasterImageFile() {
		return false
	}
	if m.codeWS.Data.DisableLSP || m.isDemo() || codews.IsRemoteSSHURI(tab.Path) || m.isPathUnderActiveDeletion(tab.Path) {
		return false
	}
	return true
}

func (m *Module) tabLSPLanguageID(tab *codeEditorTab) string {
	if tab == nil {
		return ""
	}
	if tab.CustomLangName != "" {
		return strings.ToLower(strings.TrimSpace(tab.CustomLangName))
	}
	if id := codews.LanguageIDForFilename(tab.Name); id != "" {
		return id
	}
	// Fall back to matched custom spec's declared LanguageID or clean extension stem (never empty for custom LSPs).
	if spec, ok := lsp.MatchServerForFile(tab.Name, toLSPCustomSpecs(m.codeWS.Data.CustomLSPServers)); ok {
		if len(spec.LanguageIDs) > 0 && strings.TrimSpace(spec.LanguageIDs[0]) != "" {
			return strings.TrimSpace(spec.LanguageIDs[0])
		}
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(strings.TrimSpace(tab.Name))), ".")
	return ext
}

// refreshAllTabsActiveLSPBadges updates cached tab.ActiveLSPID on LSP lifecycle transitions
// using RunningClientForFileCached so UI thread executes ZERO os.Stat calls (#42).
func (m *Module) clearTabLSPState(tab *codeEditorTab) {
	tab.LSPDocVersion = 0
	tab.lspClientRef = nil
	tab.ActiveLSPID = ""
	tab.LSPDiagActive = false
	tab.RawLSPDiags = nil
	tab.LSPDiags = nil
	tab.LSPInlaysGen++
	for _, st := range m.allStatesForTab(tab) {
		st.SetInlays(nil)
	}
	tab.LSPSigGen++
	tab.LSPSigText = ""
	tab.LSPSigParam = ""
	m.scheduleTabDiagnostics(tab)
}

func (m *Module) refreshAllTabsActiveLSPBadges() {
	mgr := m.codeWS.LSP
	for _, tab := range m.codeWS.Tabs {
		if tab == nil {
			continue
		}
		var active *lsp.Client
		if mgr != nil && !m.codeWS.Data.DisableLSP && m.canUseLSPForTab(tab) {
			active, _ = mgr.RunningClientForFileCached(tab.Path, m.workspaceFolderRootForPath(tab.Path))
		}
		if active != tab.lspClientRef || active == nil && tab.ActiveLSPID != "" {
			m.clearTabLSPState(tab)
		}
		if active != nil {
			tab.lspClientRef = active
			tab.ActiveLSPID = active.ServerID()
		}
	}
}

func (m *Module) syncTabLSPOpen(tab *codeEditorTab) {
	if !m.canUseLSPForTab(tab) || tab.EditBuf == nil {
		return
	}
	mgr := m.ensureLSPManager()
	fp := tab.Path
	root := m.workspaceFolderRootForPath(fp)
	langID := m.tabLSPLanguageID(tab)
	text := tab.EditBuf.String()
	buf := tab.EditBuf
	bufVer := buf.Version()
	uri := lsp.PathToURI(fp)

	q := m.getOrCreateLSPSyncQueue(fp)
	q.mu.Lock()
	q.closed = false
	q.gen++
	q.lastBufVer = bufVer
	gen := q.gen
	q.mu.Unlock()
	if !m.shouldRunWorkspaceIOAsync() {
		// In headless/sync mode, sync only with already-running (e.g. injected mock) LSP clients
		// so unrelated unit tests never cold-spawn host language server processes inside t.TempDir().
		if client, spec := mgr.RunningClientForFile(fp, root); client != nil {
			_ = client.EnsureOpen(uri, langID, text)
			tab.ActiveLSPID = spec.ID
			tab.lspClientRef = client
			if v, ok := client.DocumentVersion(uri); ok {
				tab.LSPDocVersion = v
			}
			m.refreshTabLSPInlayHints(tab)
		}
		return
	}

	q.enqueue(func() {
		q.mu.Lock()
		if q.closed || q.gen != gen {
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		c, spec, err := mgr.ClientForFile(ctx, fp, root)
		cancel()
		if err != nil || c == nil {
			return
		}
		q.mu.Lock()
		if q.closed || q.gen != gen || bufVer < q.lastBufVer {
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
		if oerr := c.EnsureOpen(uri, langID, text); oerr != nil {
			return
		}
		docVer, _ := c.DocumentVersion(uri)
		m.updateUI(func() {
			if m.quitting {
				return
			}
			curTab := m.findWorkspaceCodeTab(fp)
			q.mu.Lock()
			current := !q.closed && gen == q.gen
			q.mu.Unlock()
			if !current || curTab != tab || !mgr.OwnsClient(c) || curTab.EditBuf != buf {
				return
			}
			curTab.ActiveLSPID = spec.ID
			if curTab.lspClientRef != c || docVer > curTab.LSPDocVersion {
				curTab.lspClientRef = c
				curTab.LSPDocVersion = docVer
			}
			m.refreshTabLSPInlayHints(curTab)
			m.editorRev.Bump()
		})
	})
}

func (m *Module) syncTabLSPChange(tab *codeEditorTab) {
	if !m.canUseLSPForTab(tab) || tab.EditBuf == nil {
		return
	}
	mgr := m.ensureLSPManager()
	fp := tab.Path
	root := m.workspaceFolderRootForPath(fp)
	langID := m.tabLSPLanguageID(tab)
	text := tab.EditBuf.String()
	buf := tab.EditBuf
	bufVer := buf.Version()
	uri := lsp.PathToURI(fp)

	if !m.shouldRunWorkspaceIOAsync() {
		if client, spec := mgr.RunningClientForFile(fp, root); client != nil {
			_ = client.DidChange(uri, langID, text)
			tab.ActiveLSPID = spec.ID
			tab.lspClientRef = client
			if v, ok := client.DocumentVersion(uri); ok {
				tab.LSPDocVersion = v
			}
			m.refreshTabLSPInlayHints(tab)
		}
		return
	}

	q := m.getOrCreateLSPSyncQueue(fp)
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	gen := q.gen
	if bufVer > q.lastBufVer {
		q.lastBufVer = bufVer
	}
	q.mu.Unlock()

	q.enqueue(func() {
		q.mu.Lock()
		if q.closed || q.gen != gen || bufVer < q.lastBufVer {
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		c, spec, err := mgr.ClientForFile(ctx, fp, root)
		cancel()
		if err != nil || c == nil {
			return
		}
		q.mu.Lock()
		if q.closed || q.gen != gen || bufVer < q.lastBufVer {
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
		if cerr := c.DidChange(uri, langID, text); cerr != nil {
			return
		}
		docVer, _ := c.DocumentVersion(uri)
		m.updateUI(func() {
			if m.quitting {
				return
			}
			curTab := m.findWorkspaceCodeTab(fp)
			q.mu.Lock()
			current := !q.closed && gen == q.gen
			q.mu.Unlock()
			if !current || curTab != tab || !mgr.OwnsClient(c) || curTab.EditBuf != buf {
				return
			}
			curTab.ActiveLSPID = spec.ID
			if curTab.lspClientRef != c || docVer > curTab.LSPDocVersion {
				curTab.lspClientRef = c
				curTab.LSPDocVersion = docVer
			}
			m.refreshTabLSPInlayHints(curTab)
		})
	})
}

func (m *Module) syncTabLSPSave(tab *codeEditorTab, savedText string, savedBufVer uint64) {
	if !m.canUseLSPForTab(tab) || m.codeWS.LSP == nil {
		return
	}
	fp := tab.Path
	root := m.workspaceFolderRootForPath(fp)
	langID := m.tabLSPLanguageID(tab)
	uri := lsp.PathToURI(fp)
	// 若保存完成后用户已经继续编辑，绝不拿旧保存快照调用 DidChange 倒退服务器内容（#30）。
	buf := tab.EditBuf
	stillLatestAtUI := buf != nil && buf.Version() == savedBufVer
	if !m.shouldRunWorkspaceIOAsync() {
		if c, _ := m.codeWS.LSP.RunningClientForFile(fp, root); c != nil {
			if stillLatestAtUI {
				_ = c.DidChange(uri, langID, savedText)
			}
			_ = c.DidSave(uri, savedText)
		}
		return
	}
	q := m.getOrCreateLSPSyncQueue(fp)
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	gen := q.gen
	q.mu.Unlock()

	mgr := m.codeWS.LSP
	q.enqueue(func() {
		q.mu.Lock()
		if q.closed || q.gen != gen {
			q.mu.Unlock()
			return
		}
		canSyncSavedAsLatest := stillLatestAtUI && q.lastBufVer <= savedBufVer
		q.mu.Unlock()
		if c, _ := mgr.RunningClientForFile(fp, root); c != nil {
			if canSyncSavedAsLatest && buf.Version() == savedBufVer {
				_ = c.DidChange(uri, langID, savedText)
			}
			_ = c.DidSave(uri, savedText)
		}
	})
}

func (m *Module) syncTabLSPClose(absPath string) {
	if m.codeWS.LSP == nil || absPath == "" || codews.IsRemoteSSHURI(absPath) {
		return
	}
	root := m.workspaceFolderRootForPath(absPath)
	q := m.getOrCreateLSPSyncQueue(absPath)
	q.mu.Lock()
	q.closed = true
	q.gen++
	q.lastBufVer = 0
	q.mu.Unlock()
	if !m.shouldRunWorkspaceIOAsync() {
		_ = m.codeWS.LSP.SyncClose(absPath, root)
		return
	}
	mgr := m.codeWS.LSP
	q.enqueue(func() {
		_ = mgr.SyncClose(absPath, root)
	})
}

func (m *Module) handleLSPPublishedDiagnostics(absPath, serverID string, version *int, diags []lsp.Diagnostic) {
	tab := m.findWorkspaceCodeTab(absPath)
	if tab == nil || tab.EditBuf == nil {
		return
	}
	// Drop stale diagnostics published for an older LSP document version (zero os.Stat via Cached lookup, #31/#42).
	if version != nil {
		curDocVer := tab.LSPDocVersion
		if m.codeWS.LSP != nil {
			if c, _ := m.codeWS.LSP.RunningClientForFileCached(tab.Path, m.workspaceFolderRootForPath(tab.Path)); c != nil {
				if tab.lspClientRef != nil && tab.lspClientRef != c {
					// 新语言服务器实例已替换旧实例，重置旧版本号避免新诊断被丢弃。
					tab.lspClientRef = c
					tab.LSPDocVersion = 0
					curDocVer = 0
				}
				if v, ok := c.DocumentVersion(lsp.PathToURI(tab.Path)); ok {
					curDocVer = v
					tab.LSPDocVersion = v
				}
			}
		}
		if curDocVer > 0 && *version < curDocVer {
			return
		}
	}
	content := tab.EditBuf.String()
	ver := tab.EditBuf.Version()
	li := lsp.NewLineIndex(content)
	converted := make([]codews.DiagnosticItem, 0, len(diags))
	for _, d := range diags {
		sOff := li.PositionToOffset(d.Range.Start)
		eOff := li.PositionToOffset(d.Range.End)
		if eOff <= sOff && sOff < len(content) {
			eOff = sOff + 1
		}
		sev := codews.DiagnosticError
		switch d.Severity {
		case lsp.SeverityWarning:
			sev = codews.DiagnosticWarning
		case lsp.SeverityInformation:
			sev = codews.DiagnosticInfo
		case lsp.SeverityHint:
			sev = codews.DiagnosticHint
		}
		src := d.Source
		if src == "" {
			src = serverID
		}
		line1, col1 := li.PositionToLineRuneCol(d.Range.Start)
		converted = append(converted, codews.DiagnosticItem{
			Line:     line1,
			Col:      col1,
			Start:    sOff,
			End:      eOff,
			Severity: sev,
			Message:  d.Message,
			Source:   src,
		})
	}
	tab.LSPDiagActive = true
	tab.RawLSPDiags = append([]lsp.Diagnostic(nil), diags...)
	tab.LSPDiags = converted
	if tab.ActiveLSPID == "" && serverID != "" {
		tab.ActiveLSPID = serverID
	}
	m.applyTabDiagnostics(tab, ver, converted)
}

// activeLSPStatusBadgeForTab reads cached tab.ActiveLSPID in O(1) with ZERO filesystem os.Stat calls on UI render.
func (m *Module) activeLSPStatusBadgeForTab(tab *codeEditorTab) (label string, running bool) {
	if m.codeWS.Data.DisableLSP {
		return "LSP: off", false
	}
	if tab == nil || !m.canUseLSPForTab(tab) || tab.ActiveLSPID == "" {
		return "LSP", false
	}
	return "LSP: " + tab.ActiveLSPID, true
}

// =============================================================================
// 1. LSP Completions, Hover, Definition / TypeDef / Impl / References
// =============================================================================

func mapLSPCompletionKind(kind int) editor.CompletionKind {
	switch kind {
	case lsp.CompletionKindFunction, lsp.CompletionKindConstructor:
		return editor.CompletionFunction
	case lsp.CompletionKindMethod:
		return editor.CompletionMethod
	case lsp.CompletionKindField, lsp.CompletionKindProperty:
		return editor.CompletionField
	case lsp.CompletionKindVariable:
		return editor.CompletionVariable
	case lsp.CompletionKindClass, lsp.CompletionKindInterface, lsp.CompletionKindStruct, lsp.CompletionKindEnum, lsp.CompletionKindTypeParam:
		return editor.CompletionType
	case lsp.CompletionKindModule:
		return editor.CompletionModule
	case lsp.CompletionKindConstant:
		return editor.CompletionConstant
	case lsp.CompletionKindKeyword:
		return editor.CompletionKeyword
	case lsp.CompletionKindSnippet:
		return editor.CompletionSnippet
	default:
		return editor.CompletionText
	}
}

func (m *Module) requestEditorCompletions(tab *codeEditorTab, st *editor.State, req editor.CompletionRequest) {
	if tab == nil || st == nil || tab.EditBuf == nil || tab.ReadOnly || tab.TruncatedPreview {
		return
	}
	text := tab.EditBuf.String()

	start := req.Offset - len(req.Prefix)
	if start < 0 {
		start = 0
	}

	buildFallback := func(lspItems []lsp.CompletionItem) ([]editor.Completion, *pendingCompletionSet) {
		items := make([]editor.Completion, 0, len(lspItems)+24)
		seen := make(map[string]bool, len(lspItems)+24)
		var pending []pendingCompletionEntry
		var li *lsp.LineIndex
		ensureLI := func() *lsp.LineIndex {
			if li == nil {
				li = lsp.NewLineIndex(text)
			}
			return li
		}
		unique := make(map[editor.Completion]bool)
		for _, liItem := range lspItems {
			if liItem.Label == "" {
				continue
			}
			seen[liItem.Label] = true
			comp := editor.Completion{
				Label:         liItem.Label,
				Detail:        liItem.Detail,
				Kind:          mapLSPCompletionKind(liItem.Kind),
				Documentation: liItem.DocumentationText(),
				FilterText:    liItem.FilterText,
			}
			ins := liItem.InsertText
			repStart, repEnd := start, req.Offset
			if liItem.TextEdit != nil {
				ins = liItem.TextEdit.NewText
				idx := ensureLI()
				repStart = idx.PositionToOffset(liItem.TextEdit.Range.Start)
				repEnd = idx.PositionToOffset(liItem.TextEdit.Range.End)
				if repStart > req.Offset || repEnd < req.Offset || idx.OffsetToPosition(repStart) != liItem.TextEdit.Range.Start || idx.OffsetToPosition(repEnd) != liItem.TextEdit.Range.End {
					continue
				}
			}
			plainInsert := ins
			if plainInsert == "" && liItem.TextEdit == nil {
				plainInsert = liItem.Label
			}

			if liItem.InsertTextFormat == lsp.InsertTextFormatSnippet && ins != "" {
				if sn := safeParseEditorSnippet(ins); sn != nil {
					comp.Snippet = sn

				} else {
					comp.Insert = ins
				}
			} else if ins != "" {
				comp.Insert = ins
			}
			for n := 2; unique[comp]; n++ {
				comp.Detail = fmt.Sprintf("%s (%d)", liItem.Detail, n)
			}
			unique[comp] = true
			if repStart != start || repEnd != req.Offset || len(liItem.AdditionalTextEdits) > 0 || liItem.TextEdit != nil && ins == "" {
				pending = append(pending, pendingCompletionEntry{
					Item:       comp,
					InsertText: plainInsert,

					Snippet:         comp.Snippet,
					ReplaceStart:    repStart,
					ReplaceEnd:      repEnd,
					AdditionalEdits: append([]lsp.TextEdit(nil), liItem.AdditionalTextEdits...),
				})
			}
			items = append(items, comp)
		}
		emmetAndSnip, emmetPending := m.buildSnippetAndEmmetCompletionsWithMeta(tab, text, req, start)
		for _, snItem := range emmetAndSnip {
			if !seen[snItem.Label] {
				seen[snItem.Label] = true
				items = append(items, snItem)
				for _, entry := range emmetPending {
					if entry.Item == snItem {
						pending = append(pending, entry)
					}
				}
			}
		}
		if len(lspItems) == 0 {
			docSyms := m.ensureTabSymbols(tab)
			for _, c := range codews.CollectEditorCompletions(tab.Name, text, req.Offset, req.Prefix, docSyms, 40) {
				if seen[c.Label] {
					continue
				}
				seen[c.Label] = true
				items = append(items, editor.Completion{
					Label:  c.Label,
					Detail: c.Detail,
					Kind:   mapCompletionKind(c.Kind),
				})
			}
		}
		var pset *pendingCompletionSet
		if len(pending) > 0 {
			pset = &pendingCompletionSet{

				BaseText:  text,
				ReqOffset: req.Offset,
				Start:     start,
				Entries:   pending,
			}
		}
		return items, pset
	}

	if m.canUseLSPForTab(tab) {
		mgr := m.ensureLSPManager()
		if client, _ := mgr.RunningClientForFileCached(tab.Path, m.workspaceFolderRootForPath(tab.Path)); client != nil && client.Capabilities().Completion {
			uri := lsp.PathToURI(tab.Path)
			pos := lsp.OffsetToLSPPosition(text, req.Offset)
			langID := m.tabLSPLanguageID(tab)
			query := m.captureLSPQuery(tab)
			if !m.shouldRunWorkspaceIOAsync() {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				if !query.sync(ctx, client, langID, text) {
					cancel()
					return
				}
				lspItems, _ := client.Completion(ctx, uri, pos)
				cancel()
				items, pset := buildFallback(lspItems)
				tab.showCompletions(st, start, items, pset)
				return
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
				if !query.sync(ctx, client, langID, text) {
					cancel()
					return
				}
				lspItems, _ := client.Completion(ctx, uri, pos)
				cancel()
				m.updateUI(func() {
					if m.quitting || !query.current(m) || !query.valid(client) || st.Buffer != query.buf {
						return
					}
					items, pset := buildFallback(lspItems)
					tab.showCompletions(st, start, items, pset)
				})
			}()
			return
		}
	}

	if !req.Explicit && len(req.Prefix) < 2 {
		delete(tab.completions, st)
		return
	}
	items, pset := buildFallback(nil)
	tab.showCompletions(st, start, items, pset)
}

func (m *Module) tryLSPHoverSnap(ctx context.Context, tabPath, wsRoot, langID, text string, query lspQuerySnapshot, offset int) (string, int, int, bool) {
	if query.q == nil {
		return "", 0, 0, false
	}
	client, _ := query.manager.RunningClientForFileCached(tabPath, wsRoot)
	if client == nil || !client.Capabilities().Hover {
		return "", 0, 0, false
	}
	uri := lsp.PathToURI(tabPath)
	if !query.sync(ctx, client, langID, text) {
		return "", 0, 0, false
	}
	hov, err := client.Hover(ctx, uri, lsp.OffsetToLSPPosition(text, offset))
	if err != nil || hov == nil {
		return "", 0, 0, false
	}
	hText := strings.TrimSpace(hov.Text())
	if hText == "" {
		return "", 0, 0, false
	}
	_, s, e := codews.ExtractWordAtOffset(text, offset)
	if hov.Range != nil {
		li := lsp.NewLineIndex(text)
		s = li.PositionToOffset(hov.Range.Start)
		e = li.PositionToOffset(hov.Range.End)
	}
	return hText, s, e, true
}

func (m *Module) snapshotOpenTabTexts() map[string]editor.Snapshot {
	out := make(map[string]editor.Snapshot, len(m.codeWS.Tabs))
	for _, t := range m.codeWS.Tabs {
		if t != nil && t.EditBuf != nil {
			out[canonicalTabPathKey(t.Path)] = t.EditBuf.Snapshot()
		}
	}
	return out
}

func (m *Module) snapshotFolderRoots() []string {
	roots := make([]string, 0, len(m.codeWS.Data.Folders))
	for _, f := range m.codeWS.Data.Folders {
		if f.Path != "" && !codews.IsRemoteSSHURI(f.Path) {
			roots = append(roots, f.Path)
		}
	}
	return roots
}

func lineIndexForLocalFileSnap(absPath string, openTexts map[string]editor.Snapshot, cache map[string]*lsp.LineIndex) *lsp.LineIndex {
	k := canonicalTabPathKey(absPath)
	if li, ok := cache[k]; ok {
		return li
	}
	if txt, ok := openTexts[k]; ok {
		li := lsp.NewLineIndex(txt.String())
		cache[k] = li
		return li
	}
	if info, err := os.Stat(absPath); err == nil && !info.IsDir() && info.Size() <= 2*1024*1024 {
		if raw, rerr := os.ReadFile(absPath); rerr == nil {
			dec, _, isBin := codews.DetectAndDecodeText(raw)
			if !isBin {
				li := lsp.NewLineIndex(dec)
				cache[k] = li
				return li
			}
		}
	}
	cache[k] = nil
	return nil
}

// lspLocationsToDefCandidatesFromSnap converts LSP locations into DefinitionCandidates using pre-snapshotted
// open tab contents and folder roots, safe to run in background goroutines with zero race on UI state (#42).
func lspLocationsToDefCandidatesFromSnap(locs []lsp.Location, openTexts map[string]editor.Snapshot, folderRoots []string) []codews.DefinitionCandidate {
	out := make([]codews.DefinitionCandidate, 0, len(locs))
	seen := make(map[string]bool, len(locs))
	liCache := make(map[string]*lsp.LineIndex, len(locs))
	for _, loc := range locs {
		abs, ok := lsp.StrictFileURIToPath(loc.URI)
		if !ok || abs == "" {
			continue
		}
		line := loc.Range.Start.Line + 1
		col := loc.Range.Start.Character + 1
		if li := lineIndexForLocalFileSnap(abs, openTexts, liCache); li != nil {
			line, col = li.PositionToLineRuneCol(loc.Range.Start)
		}
		k := fmt.Sprintf("%s:%d:%d", canonicalTabPathKey(abs), line, col)
		if seen[k] {
			continue
		}
		seen[k] = true
		rel := filepath.Base(abs)
		for _, root := range folderRoots {
			if r, err := filepath.Rel(root, abs); err == nil && !strings.HasPrefix(r, "..") {
				rel = filepath.ToSlash(r)
				break
			}
		}
		out = append(out, codews.DefinitionCandidate{
			Name:    filepath.Base(abs),
			Kind:    "sym",
			AbsPath: abs,
			RelPath: rel,
			Line:    line,
			Col:     col,
		})
	}
	return out
}

func (m *Module) lspLocationsToDefCandidates(locs []lsp.Location) []codews.DefinitionCandidate {
	return lspLocationsToDefCandidatesFromSnap(locs, m.snapshotOpenTabTexts(), m.snapshotFolderRoots())
}

// GoToLSPLocationAtCursor navigates via LSP textDocument/definition, typeDefinition, or implementation.
func (m *Module) GoToLSPLocationAtCursor(kind string) {
	tab, isSec := m.focusedCodeTabWithPane()
	if tab == nil || tab.EditBuf == nil {
		return
	}
	st := tab.State
	if isSec && tab.SecondaryState != nil {
		st = tab.SecondaryState
	}
	m.GoToLSPLocationForTab(tab, st, kind)
}

// GoToLSPLocationForTab navigates via LSP explicitly targeting (tab, st) (safe for split panes & tear-out windows).
func (m *Module) GoToLSPLocationForTab(tab *codeEditorTab, st *editor.State, kind string) {
	if tab == nil || tab.EditBuf == nil || st == nil {
		return
	}
	sel := ui.Untrack(func() editor.Selection { return st.Selection() })
	if kind == "definition" {
		m.GoToDefinitionAtOffset(tab, st, sel.Head)
		return
	}
	if !m.canUseLSPForTab(tab) {
		m.toast("LSP", i18n.T("t_codews_lsp_not_running"), "info")
		return
	}
	mgr := m.ensureLSPManager()
	client, _ := mgr.RunningClientForFileCached(tab.Path, m.workspaceFolderRootForPath(tab.Path))
	if client == nil {
		m.toast("LSP", i18n.T("t_codews_lsp_not_running"), "info")
		return
	}
	text := tab.EditBuf.String()
	query := m.captureLSPQuery(tab)
	tabPath := tab.Path
	uri := lsp.PathToURI(tabPath)
	pos := lsp.OffsetToLSPPosition(text, sel.Head)
	word, _, _ := codews.ExtractWordAtOffset(text, sel.Head)
	langID := m.tabLSPLanguageID(tab)
	openTexts := m.snapshotOpenTabTexts()
	folderRoots := m.snapshotFolderRoots()

	run := func(ctx context.Context) []codews.DefinitionCandidate {
		if !query.sync(ctx, client, langID, text) {
			return nil
		}
		var locs []lsp.Location
		if kind == "typeDefinition" {
			locs, _ = client.TypeDefinition(ctx, uri, pos)
		} else {
			locs, _ = client.Implementation(ctx, uri, pos)
		}
		return lspLocationsToDefCandidatesFromSnap(locs, openTexts, folderRoots)
	}
	finish := func(cands []codews.DefinitionCandidate) {
		if len(cands) == 0 {
			m.toast("LSP", i18n.Tf("t_codews_def_not_found", i18n.Args{"word": word}), "info")
			return
		}
		if len(cands) == 1 {
			m.recordCurrentCursorForNav()
			m.openWorkspaceFileAtLine(cands[0].AbsPath, cands[0].Line, max(1, cands[0].Col))
			return
		}
		pw := m.ensureCWSPower()
		pw.DefPickerModal = definitionPickerModalState{
			Open:        true,
			Word:        word,
			Items:       cands,
			SelectedIdx: 0,
		}
		m.bumpOverlayVisibility()
	}

	if !m.shouldRunWorkspaceIOAsync() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		cands := run(ctx)
		cancel()
		finish(cands)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		cands := run(ctx)
		cancel()
		m.updateUI(func() {
			if !m.quitting && query.current(m) && query.valid(client) {
				finish(cands)
			}
		})
	}()
}

// =============================================================================
// 2. Inlay Hints (GPU Native st.SetInlays) & Signature Help Strip
// =============================================================================

func (m *Module) refreshTabLSPInlayHints(tab *codeEditorTab) {
	if tab == nil || tab.EditBuf == nil {
		return
	}
	tab.LSPInlaysGen++
	if m.codeWS.Data.DisableInlayHints || !m.canUseLSPForTab(tab) || m.codeWS.LSP == nil {
		for _, st := range m.allStatesForTab(tab) {
			st.SetInlays(nil)
		}
		return
	}
	client, _ := m.codeWS.LSP.RunningClientForFileCached(tab.Path, m.workspaceFolderRootForPath(tab.Path))
	if client == nil || !client.Capabilities().InlayHint {
		return
	}
	gen := tab.LSPInlaysGen
	query := m.captureLSPQuery(tab)
	ver := query.version
	text := tab.EditBuf.String()
	tabPath := tab.Path
	uri := lsp.PathToURI(tabPath)
	langID := m.tabLSPLanguageID(tab)
	lineCnt := strings.Count(text, "\n") + 1
	rng := lsp.Range{
		Start: lsp.Position{Line: 0, Character: 0},
		End:   lsp.Position{Line: lineCnt, Character: 0},
	}

	applyHints := func(hints []lsp.InlayHint) {
		if tab.EditBuf == nil || tab.EditBuf.Version() != ver {
			return
		}
		li := lsp.NewLineIndex(text)
		inlays := make([]editor.Inlay, 0, len(hints))
		for _, h := range hints {
			lbl := h.LabelText()
			if lbl == "" {
				continue
			}
			if h.PaddingLeft && !strings.HasPrefix(lbl, " ") {
				lbl = " " + lbl
			}
			if h.PaddingRight && !strings.HasSuffix(lbl, " ") {
				lbl = lbl + " "
			}
			off := li.PositionToOffset(h.Position)
			inlays = append(inlays, editor.Inlay{Offset: off, Text: lbl})
		}
		tab.LSPInlaysVer = ver
		for _, st := range m.allStatesForTab(tab) {
			st.SetInlays(inlays)
		}
	}

	if !m.shouldRunWorkspaceIOAsync() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if !query.sync(ctx, client, langID, text) {
			cancel()
			return
		}
		hints, err := client.InlayHints(ctx, uri, rng)
		cancel()
		if err == nil {
			applyHints(hints)
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if !query.sync(ctx, client, langID, text) {
			cancel()
			return
		}
		hints, err := client.InlayHints(ctx, uri, rng)
		cancel()
		if err != nil {
			return
		}
		m.updateUI(func() {
			if m.quitting || !query.current(m) || !query.valid(client) || tab.LSPInlaysGen != gen {
				return
			}
			applyHints(hints)
		})
	}()
}

func (m *Module) applyGlobalInlayHintsDisabled(disable bool) {
	m.codeWS.Data.DisableInlayHints = disable
	for _, tab := range m.codeWS.Tabs {
		m.refreshTabLSPInlayHints(tab)
	}
}

// ToggleInlayHints enables or disables inline LSP type & parameter inlay hints across all tabs.
func (m *Module) ToggleInlayHints() {
	dis := !m.codeWS.Data.DisableInlayHints
	m.applyGlobalInlayHintsDisabled(dis)
	m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.DisableInlayHints = dis })
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
}

func (m *Module) triggerTabLSPSignatureHelp(tab *codeEditorTab, st *editor.State) {
	m.TriggerSignatureHelpAtCursor(tab, st)
}

// TriggerSignatureHelpAtCursor queries textDocument/signatureHelp using the post-insert text & cursor position.
func (m *Module) TriggerSignatureHelpAtCursor(tab *codeEditorTab, st *editor.State) {
	if tab == nil || st == nil || tab.EditBuf == nil || !m.canUseLSPForTab(tab) || m.codeWS.LSP == nil {
		return
	}
	client, _ := m.codeWS.LSP.RunningClientForFileCached(tab.Path, m.workspaceFolderRootForPath(tab.Path))
	if client == nil || !client.Capabilities().SignatureHelp {
		return
	}
	sel := ui.Untrack(func() editor.Selection { return st.Selection() })
	text := tab.EditBuf.String()
	query := m.captureLSPQuery(tab)
	tabPath := tab.Path
	uri := lsp.PathToURI(tabPath)
	langID := m.tabLSPLanguageID(tab)
	pos := lsp.OffsetToLSPPosition(text, sel.Head)
	tab.LSPSigGen++
	gen := tab.LSPSigGen

	applySig := func(sh *lsp.SignatureHelp) {
		if sh == nil || len(sh.Signatures) == 0 {
			if tab.LSPSigText != "" {
				tab.LSPSigText = ""
				tab.LSPSigParam = ""
				m.editorRev.Bump()
			}
			return
		}
		idx := sh.ActiveSignature
		if idx < 0 || idx >= len(sh.Signatures) {
			idx = 0
		}
		sig := sh.Signatures[idx]
		paramIdx := sh.ActiveParameter
		if sig.ActiveParameter != nil {
			paramIdx = *sig.ActiveParameter
		}
		tab.LSPSigText = sig.Label
		tab.LSPSigParam = ""
		if paramIdx >= 0 && paramIdx < len(sig.Parameters) {
			tab.LSPSigParam = fmt.Sprintf("#%d", paramIdx+1)
		}
		m.editorRev.Bump()
	}

	if !m.shouldRunWorkspaceIOAsync() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if !query.sync(ctx, client, langID, text) {
			cancel()
			return
		}
		sh, _ := client.SignatureHelp(ctx, uri, pos)
		cancel()
		applySig(sh)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if !query.sync(ctx, client, langID, text) {
			cancel()
			return
		}
		sh, _ := client.SignatureHelp(ctx, uri, pos)
		cancel()
		m.updateUI(func() {
			if m.quitting || !query.current(m) || !query.valid(client) || tab.LSPSigGen != gen {
				return
			}
			applySig(sh)
		})
	}()
}

func (m *Module) renderTabSignatureHelpBanner(p uikit.Palette, tab *codeEditorTab) {
	ui.Show(func() bool {
		m.editorRev.Track()
		return tab != nil && tab.LSPSigText != ""
	}, func() {
		ui.Row().Unselectable().Style(
			style.MinHeight(26), style.NoShrink(true), style.Padding(3, 10), style.Gap(8),
			style.Align(style.Center), style.Background(p.AccentSoft),
			style.BorderColor(p.AccentBorder), style.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			uikit.RenderTinyTag(p, p.Card, p.Accent, "fn")
			ui.Text(func() string {
				m.editorRev.Track()
				if tab == nil {
					return ""
				}
				return tab.LSPSigText
			}).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.Text), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).Direction(ui.LeftToRight)
			uikit.RenderIconButton(p, "cws-sig-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
				tab.LSPSigText = ""
				tab.LSPSigParam = ""
				m.editorRev.Bump()
			})
		})
	})
}

// =============================================================================
// 3. Transactional LSP WorkspaceEdit Applier, F2 Rename & Ctrl+. Code Actions
// =============================================================================

// OpenLSPRenameModal triggers LSP prepareRename and opens the F2 Rename Symbol dialog.
func (m *Module) OpenLSPRenameModal() {
	tab, isSec := m.focusedCodeTabWithPane()
	if tab == nil || tab.EditBuf == nil {
		return
	}
	st := tab.State
	if isSec && tab.SecondaryState != nil {
		st = tab.SecondaryState
	}
	m.OpenLSPRenameModalForTab(tab, st)
}

// OpenLSPRenameModalForTab opens F2 Rename explicitly targeting (tab, st).
func (m *Module) OpenLSPRenameModalForTab(tab *codeEditorTab, st *editor.State) {
	if tab == nil || tab.EditBuf == nil || st == nil || tab.ReadOnly || tab.TruncatedPreview {
		return
	}
	if !m.canUseLSPForTab(tab) {
		m.toast(i18n.T("t_codews_lsp_rename_title"), i18n.T("t_codews_lsp_not_running"), "info")
		return
	}
	mgr := m.ensureLSPManager()
	client, _ := mgr.RunningClientForFileCached(tab.Path, m.workspaceFolderRootForPath(tab.Path))
	if client == nil || !client.Capabilities().Rename {
		m.toast(i18n.T("t_codews_lsp_rename_title"), i18n.T("t_codews_lsp_not_running"), "info")
		return
	}
	sel := ui.Untrack(func() editor.Selection { return st.Selection() })
	text := tab.EditBuf.String()
	query := m.captureLSPQuery(tab)
	tabPath := tab.Path
	pos := lsp.OffsetToLSPPosition(text, sel.Head)
	word, _, _ := codews.ExtractWordAtOffset(text, sel.Head)
	uri := lsp.PathToURI(tabPath)
	langID := m.tabLSPLanguageID(tab)
	origin := m.captureLSPEditOrigin(client, tab)
	rm := &m.ensureCWSPower().LSPRenameModal
	if rm.Busy {
		return
	}
	rm.ReqGen++
	gen := rm.ReqGen

	openWith := func(placeholder string) {
		if gen != rm.ReqGen || origin.checkUI(m) != nil {
			return
		}
		if placeholder == "" {
			placeholder = word
		}
		if placeholder == "" {
			m.toast(i18n.T("t_codews_lsp_rename_title"), i18n.T("t_codews_lsp_rename_no_symbol"), "info")
			return
		}
		pw := m.ensureCWSPower()
		pw.LSPRenameModal = lspRenameModalState{
			Open:    true,
			TabPath: tabPath,
			Pos:     pos,
			OldName: placeholder,
			NewName: placeholder,
			Origin:  origin, ReqGen: gen,
		}
		m.bumpOverlayVisibility()
	}

	if client.Capabilities().PrepareRename {
		if !m.shouldRunWorkspaceIOAsync() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			if !query.sync(ctx, client, langID, text) {
				cancel()
				return
			}
			prep, err := client.PrepareRename(ctx, uri, pos)
			cancel()
			if err != nil {
				m.toast(i18n.T("t_codews_lsp_rename_title"), err.Error(), "warning")
				return
			}
			ph := word
			if prep != nil && prep.Placeholder != "" {
				ph = prep.Placeholder
			}
			openWith(ph)
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if !query.sync(ctx, client, langID, text) {
				cancel()
				return
			}
			prep, err := client.PrepareRename(ctx, uri, pos)
			cancel()
			m.updateUI(func() {
				if m.quitting {
					return
				}
				if err != nil {
					m.toast(i18n.T("t_codews_lsp_rename_title"), err.Error(), "warning")
					return
				}
				ph := word
				if prep != nil && prep.Placeholder != "" {
					ph = prep.Placeholder
				}
				openWith(ph)
			})
		}()
		return
	}
	openWith(word)
}

// ExecuteLSPRename sends textDocument/rename (guarded against double submission and concurrent edits since F2 open, #32).
func (m *Module) ExecuteLSPRename(newName string) error {
	if m.cwsPower == nil {
		return nil
	}
	rm := &m.cwsPower.LSPRenameModal
	if rm.Busy {
		return nil
	}
	trimmed := strings.TrimSpace(newName)
	if trimmed == "" || trimmed == rm.OldName {
		rm.Open = false
		m.bumpOverlayVisibility()
		return nil
	}
	tab := m.findWorkspaceCodeTab(rm.TabPath)
	if tab == nil || tab.EditBuf == nil {
		return fmt.Errorf("tab closed")
	}
	if tab.ReadOnly || tab.TruncatedPreview {
		return fmt.Errorf("%s", i18n.T("t_codews_readonly_toast_title"))
	}
	// 严格校验并沿用打开重命名弹窗时捕获的版本快照，防止等待 prepareRename 或输入期间浮窗/主窗改动造成错位重命名（#32）。
	origin := rm.Origin
	gen := rm.ReqGen
	if !origin.source.matches(tab) {
		err := fmt.Errorf("file %s changed since rename started; please reopen rename", tab.Name)
		rm.ErrMsg = err.Error()
		m.modalRev.Bump()
		return err
	}
	if err := origin.checkUI(m); err != nil {
		return err
	}
	client := origin.client
	tabPath := tab.Path
	uri := lsp.PathToURI(tabPath)
	pos := rm.Pos
	langID := m.tabLSPLanguageID(tab)
	text := tab.EditBuf.String()
	query := m.captureLSPQuery(tab)

	applyRenameResult := func(we *lsp.WorkspaceEdit, err error) error {
		if gen != rm.ReqGen || !rm.Open {
			if gen == rm.ReqGen {
				rm.Busy = false
			}
			return context.Canceled
		}
		if err != nil {
			rm.Busy = false
			rm.ErrMsg = err.Error()
			m.modalRev.Bump()
			return err
		}
		var outErr error
		m.dispatchLSPEdit(origin, we, "rename", func(n int, aerr error) {
			if gen != rm.ReqGen {
				return
			}
			rm.Busy = false
			if aerr != nil {
				rm.ErrMsg = aerr.Error()
				outErr = aerr
				m.modalRev.Bump()
				return
			}
			rm.Open = false
			m.bumpOverlayVisibility()
			m.toast(i18n.T("t_codews_lsp_rename_title"), i18n.Tf("t_codews_lsp_rename_done", i18n.Args{"name": trimmed, "files": n}), "success")
			m.trackFeature(telemetry.CategoryShortcut, "workspace.lsp.rename", "workspace", nil)
		})
		return outErr
	}

	if !m.shouldRunWorkspaceIOAsync() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if !query.sync(ctx, client, langID, text) {
			cancel()
			return context.Canceled
		}
		we, err := client.Rename(ctx, uri, pos, trimmed)
		cancel()
		return applyRenameResult(we, err)
	}
	rm.Busy = true
	rm.ErrMsg = ""
	m.modalRev.Bump()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if !query.sync(ctx, client, langID, text) {
			cancel()
			m.updateUI(func() {
				if !m.quitting && gen == rm.ReqGen {
					rm.Busy = false
					rm.ErrMsg = "tab closed"
					m.modalRev.Bump()
				}
			})
			return
		}
		we, err := client.Rename(ctx, uri, pos, trimmed)
		cancel()
		m.updateUI(func() {
			if !m.quitting {
				_ = applyRenameResult(we, err)
			}
		})
	}()
	return nil
}

func lspRangesOverlap(a, b lsp.Range) bool {
	less := func(x, y lsp.Position) bool {
		return x.Line < y.Line || x.Line == y.Line && x.Character < y.Character
	}
	if a.Start == a.End && b.Start == b.End {
		return a.Start == b.Start
	}
	if a.Start == a.End {
		return !less(a.Start, b.Start) && less(a.Start, b.End)
	}
	if b.Start == b.End {
		return !less(b.Start, a.Start) && less(b.Start, a.End)
	}
	return less(a.Start, b.End) && less(b.Start, a.End)
}

func overlappingLSPDiagnostics(all []lsp.Diagnostic, rng lsp.Range) []lsp.Diagnostic {
	if len(all) == 0 {
		return nil
	}
	var out []lsp.Diagnostic
	for _, d := range all {
		// 严格按精确行列范围判断重叠，不退化为整行匹配（#35）。
		if lspRangesOverlap(d.Range, rng) {
			out = append(out, d)
		}
	}
	return out
}

// OpenLSPCodeActionsModal triggers textDocument/codeAction (Ctrl+.) and shows available Quick Fixes / Refactorings.
func (m *Module) OpenLSPCodeActionsModal() {
	tab, isSec := m.focusedCodeTabWithPane()
	if tab == nil || tab.EditBuf == nil {
		return
	}
	st := tab.State
	if isSec && tab.SecondaryState != nil {
		st = tab.SecondaryState
	}
	m.OpenLSPCodeActionsModalForTab(tab, st)
}

// OpenLSPCodeActionsModalForTab triggers Ctrl+. Quick Fix explicitly targeting (tab, st).
func (m *Module) OpenLSPCodeActionsModalForTab(tab *codeEditorTab, st *editor.State) {
	if tab == nil || tab.EditBuf == nil || st == nil || tab.ReadOnly || tab.TruncatedPreview {
		return
	}
	if !m.canUseLSPForTab(tab) {
		m.toast(i18n.T("t_codews_lsp_actions_title"), i18n.T("t_codews_lsp_not_running"), "info")
		return
	}
	mgr := m.ensureLSPManager()
	client, _ := mgr.RunningClientForFileCached(tab.Path, m.workspaceFolderRootForPath(tab.Path))
	if client == nil || !client.Capabilities().CodeAction {
		m.toast(i18n.T("t_codews_lsp_actions_title"), i18n.T("t_codews_lsp_not_running"), "info")
		return
	}
	sel := ui.Untrack(func() editor.Selection { return st.Selection() })
	text := tab.EditBuf.String()
	query := m.captureLSPQuery(tab)
	s0, s1 := min(sel.Anchor, sel.Head), max(sel.Anchor, sel.Head)
	li := lsp.NewLineIndex(text)
	rng := lsp.Range{
		Start: li.OffsetToPosition(s0),
		End:   li.OffsetToPosition(s1),
	}
	uri := lsp.PathToURI(tab.Path)
	langID := m.tabLSPLanguageID(tab)
	ctxDiags := overlappingLSPDiagnostics(tab.RawLSPDiags, rng)
	origin := m.captureLSPEditOrigin(client, tab)

	pw := m.ensureCWSPower()
	am := &pw.LSPActionsModal
	am.ReqGen++
	gen := am.ReqGen
	tabPath := tab.Path
	am.Open = true
	am.TabPath = tabPath
	am.Actions = nil
	am.ErrMsg = ""
	am.Origin = origin

	applyRes := func(actions []lsp.CodeAction, err error) {
		if err == nil {
			err = origin.checkUI(m)
		}
		am.Loading = false
		if err != nil {
			am.ErrMsg = err.Error()
		} else {
			am.Actions = actions
		}
		m.modalRev.Bump()
	}

	if !m.shouldRunWorkspaceIOAsync() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if !query.sync(ctx, client, langID, text) {
			cancel()
			return
		}
		actions, err := client.CodeAction(ctx, uri, rng, ctxDiags)
		cancel()
		applyRes(actions, err)
		m.bumpOverlayVisibility()
		return
	}
	am.Loading = true
	m.bumpOverlayVisibility()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		if !query.sync(ctx, client, langID, text) {
			cancel()
			m.updateUI(func() {
				if !m.quitting && am.Open && gen == am.ReqGen {
					applyRes(nil, context.Canceled)
				}
			})
			return
		}
		actions, err := client.CodeAction(ctx, uri, rng, ctxDiags)
		cancel()
		m.updateUI(func() {
			if m.quitting || !am.Open || am.ReqGen != gen || !equalPath(am.TabPath, tabPath) {
				return
			}
			applyRes(actions, err)
		})
	}()
	m.trackFeature(telemetry.CategoryShortcut, "workspace.lsp.code_actions", "workspace", nil)
}

// ApplyLSPCodeAction applies one selected LSP CodeAction's WorkspaceEdit and/or server command.
func (m *Module) ApplyLSPCodeAction(action lsp.CodeAction) error {
	if m.cwsPower == nil {
		return context.Canceled
	}
	am := &m.cwsPower.LSPActionsModal
	return m.applyLSPCodeActionForTab(am.Origin, am.ReqGen, action)
}

func (m *Module) applyLSPCodeActionForTab(origin lspEditOrigin, gen uint64, action lsp.CodeAction) error {
	if m.cwsPower == nil || !m.cwsPower.LSPActionsModal.Open || gen != m.cwsPower.LSPActionsModal.ReqGen {
		return context.Canceled
	}
	if err := origin.checkUI(m); err != nil {
		m.toast(i18n.T("t_codews_lsp_actions_title"), err.Error(), "error")
		return err
	}
	if m.cwsPower != nil {
		m.cwsPower.LSPActionsModal.Open = false
		m.bumpOverlayVisibility()
	}
	runCommand := func() error {
		if action.Command == nil {
			m.toast(i18n.T("t_codews_lsp_actions_title"), action.Title, "success")
			return nil
		}
		if !origin.live() {
			return context.Canceled
		}
		client := origin.client
		cmdCopy := *action.Command
		if !m.shouldRunWorkspaceIOAsync() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			err := client.ExecuteCommand(ctx, cmdCopy)
			cancel()
			if err != nil {
				m.toast(i18n.T("t_codews_lsp_actions_title"), err.Error(), "error")
				return err
			}
			m.toast(i18n.T("t_codews_lsp_actions_title"), action.Title, "success")
			return nil
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := client.ExecuteCommand(ctx, cmdCopy)
			cancel()
			m.updateUI(func() {
				if m.quitting {
					return
				}
				if err != nil {
					m.toast(i18n.T("t_codews_lsp_actions_title"), err.Error(), "error")
					return
				}
				m.toast(i18n.T("t_codews_lsp_actions_title"), action.Title, "success")
			})
		}()
		return nil
	}

	if action.Edit != nil {
		var retErr error
		m.dispatchLSPEdit(origin, action.Edit, "code_action", func(_ int, err error) {
			if err != nil {
				retErr = err
				m.toast(i18n.T("t_codews_lsp_actions_title"), err.Error(), "error")
				return
			}
			retErr = runCommand()
		})
		return retErr
	}
	return runCommand()
}

// tryFormatViaLSPWithOpts attempts whole-document formatting through a running LSP server with bounded ctx.
func (m *Module) tryFormatViaLSPWithOpts(ctx context.Context, tabPath, wsRoot, langID, orig string, query lspQuerySnapshot, tabSize int, insertSpaces bool) (formatted, tool string, ok bool) {
	if query.q == nil {
		return "", "", false
	}
	client, spec := query.manager.RunningClientForFileCached(tabPath, wsRoot)
	if client == nil || !client.Capabilities().Formatting {
		return "", "", false
	}
	uri := lsp.PathToURI(tabPath)
	if !query.sync(ctx, client, langID, orig) {
		return "", "", false
	}
	edits, err := client.Formatting(ctx, uri, tabSize, insertSpaces)
	if err != nil {
		return "", "", false
	}
	return lsp.ApplyTextEdits(orig, edits), "LSP (" + spec.ID + ")", true
}

// collectLSPWorkspaceSymbolsFromClients queries workspace/symbol on a pre-snapshotted client slice (0 data race on Tabs).
func (m *Module) collectLSPWorkspaceSymbolsFromClients(ctx context.Context, clients []*lsp.Client, query string, maxResults int) []codews.WorkspaceSymbolHit {
	if len(clients) == 0 {
		return nil
	}
	if maxResults <= 0 {
		maxResults = 60
	}
	var out []codews.WorkspaceSymbolHit
	seen := map[string]bool{}
	for _, client := range clients {
		if client == nil || client.IsClosed() || !client.Capabilities().WorkspaceSymbol {
			continue
		}
		ckey := client.ServerID() + "|" + client.RootDir()
		if seen[ckey] {
			continue
		}
		seen[ckey] = true
		syms, err := client.WorkspaceSymbols(ctx, query)
		if err != nil {
			continue
		}
		for _, s := range syms {
			abs := lsp.URIToPath(s.Location.URI)
			if abs == "" {
				continue
			}
			rel := filepath.Base(abs)
			if r, rerr := filepath.Rel(client.RootDir(), abs); rerr == nil && !strings.HasPrefix(r, "..") {
				rel = filepath.ToSlash(r)
			}
			out = append(out, codews.WorkspaceSymbolHit{
				AbsPath:  abs,
				RelPath:  rel,
				FileName: filepath.Base(abs),
				Symbol: codews.DocumentSymbol{
					Name: s.Name,
					Kind: "sym",
					Line: s.Location.Range.Start.Line + 1,
				},
				Score: 100,
			})
			if len(out) >= maxResults {
				return out
			}
		}
	}
	return out
}

// =============================================================================
// 4. Rename & Quick Fix Modals
// =============================================================================

func (m *Module) renderLSPRenameModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.cwsPower != nil && m.cwsPower.LSPRenameModal.Open
	}, func() {
		ui.Overlay(func() {
			rm := &m.cwsPower.LSPRenameModal
			c := ui.Current()
			mask := uikit.NewDialogMaskLock("cws-lspr", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.modalRev.Track()
					return rm.Busy
				},
				OnClose: uikit.Action(func() {
					rm.Open = false
					m.bumpOverlayVisibility()
				}),
			})
			back := ui.Box().Key("cws-lspr-back").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
				style.Background(p.Backdrop), style.ZIndex(46), uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 46)

			ui.Box().Key("cws-lspr-wrap").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve),
				style.Padding(12, 16), style.Align(style.Center), style.Justify(style.Center),
				style.ZIndex(47), uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				panel := ui.Column().Key("cws-lspr-panel").Selectable().Style(
					style.Width(440), style.MaxWidth(style.Percent(95)), style.Overflow(style.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_lsp_rename_title"))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 12, false)

				panel.Children(func() {
					ui.Row().Unselectable().Style(
						style.Height(40), style.NoShrink(true), style.Padding(0, 14), style.Gap(8),
						style.Align(style.Center), style.Background(p.Card),
						style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0),
					).Children(func() {
						ui.Icon(uikit.IconEdit).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(i18n.T("t_codews_lsp_rename_title")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						uikit.RenderIconButton(p, "cws-lspr-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							if !rm.Busy {
								rm.Open = false
								m.bumpOverlayVisibility()
							}
						})
					})
					ui.Column().Style(style.Padding(14), style.Gap(8)).Children(func() {
						uikit.RenderFieldLabel(p, i18n.Tf("t_codews_lsp_rename_from", i18n.Args{"name": rm.OldName}), "")
						inp := uikit.RenderStyledInput(p, "cws-lspr-input", &rm.NewName, rm.OldName, i18n.T("t_codews_lsp_rename_title"), false)
						rm.Input = inp
						inp.OnSubmit(uikit.Action(func() {
							if !rm.Busy {
								_ = m.ExecuteLSPRename(rm.NewName)
							}
						}))
						ui.Show(func() bool {
							m.modalRev.Track()
							return rm.ErrMsg != ""
						}, func() {
							ui.Text(func() string {
								m.modalRev.Track()
								return rm.ErrMsg
							}).Style(style.FontSize(p.FS(11)), style.TextColor(p.Danger))
						})
					})
					ui.DynamicOn(func() bool {
						m.modalRev.Track()
						return rm.Busy
					}, func(busy bool) {
						ui.Row().Unselectable().Style(
							style.Padding(10, 14), style.Gap(8), style.Align(style.Center), style.Justify(style.End),
							style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.BorderWidth(1, 0, 0, 0),
						).Children(func() {
							cancelBtn := uikit.RenderPillButton(p, "cws-lspr-cancel", nil, i18n.T("t_common_cancel"), false, func() {
								if !rm.Busy {
									rm.Open = false
									m.bumpOverlayVisibility()
								}
							})
							if busy {
								cancelBtn.Disabled(true)
							}
							applyBtn := uikit.RenderPrimaryAction(p, "cws-lspr-ok", uikit.IconCheck, i18n.T("t_codews_lsp_rename_apply"), func() {
								if !rm.Busy {
									_ = m.ExecuteLSPRename(rm.NewName)
								}
							})
							if busy {
								applyBtn.Disabled(true)
							}
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderLSPCodeActionsModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.cwsPower != nil && m.cwsPower.LSPActionsModal.Open
	}, func() {
		ui.Overlay(func() {
			am := &m.cwsPower.LSPActionsModal
			c := ui.Current()
			back := ui.Box().Key("cws-lspa-back").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
				style.Background(p.Backdrop), style.ZIndex(46), uikit.BackdropMotion,
			)
			back.OnClick(uikit.Action(func() {
				am.Open = false
				m.bumpOverlayVisibility()
			}))

			ui.Box().Key("cws-lspa-wrap").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(0),
				style.Padding(12, 16), style.Align(style.Center), style.Justify(style.Center),
				style.ZIndex(47), uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				panel := ui.Column().Key("cws-lspa-panel").Selectable().Style(
					style.Width(520), style.MaxWidth(style.Percent(95)), style.MaxHeight(420), style.Overflow(style.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_lsp_actions_title"))
				uikit.StyleFloatingPanel(panel, p, 12, false)

				panel.Children(func() {
					ui.Row().Unselectable().Style(
						style.Height(40), style.NoShrink(true), style.Padding(0, 14), style.Gap(8),
						style.Align(style.Center), style.Background(p.Card),
						style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0),
					).Children(func() {
						ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(i18n.T("t_codews_lsp_actions_title")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						uikit.RenderIconButton(p, "cws-lspa-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							am.Open = false
							m.bumpOverlayVisibility()
						})
					})
					ui.DynamicOn(func() struct {
						loading bool
						count   int
						errMsg  string
						reqGen  uint64
						locale  string
					} {
						m.modalRev.Track()
						return struct {
							loading bool
							count   int
							errMsg  string
							reqGen  uint64
							locale  string
						}{
							loading: am.Loading,
							count:   len(am.Actions),
							errMsg:  am.ErrMsg,
							reqGen:  am.ReqGen,
							locale:  i18n.Active(),
						}
					}, func(ak struct {
						loading bool
						count   int
						errMsg  string
						reqGen  uint64
						locale  string
					}) {
						capturedOrigin := am.Origin
						ui.ScrollView().Style(style.MaxHeight(350)).Children(func() {
							ui.Column().Style(style.Padding(8, 10), style.Gap(4)).Children(func() {
								if ak.loading {
									ui.Text(i18n.T("t_common_loading")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
									return
								}
								if ak.errMsg != "" {
									ui.Text(ak.errMsg).Style(style.FontSize(p.FS(12)), style.TextColor(p.Danger))
									return
								}
								if len(am.Actions) == 0 {
									ui.Text(i18n.T("t_codews_lsp_actions_empty")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
									return
								}
								for i, act := range am.Actions {
									aCopy := act
									row := ui.ButtonBase().Key(fmt.Sprintf("cws-lspa-item-%d", i)).Style(
										style.Width(style.Fill), style.Padding(8, 10), style.Radius(7),
										style.Align(style.Center), style.Justify(style.Start), style.Gap(8),
										style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Divider),
										style.Cursor(style.CursorPointer), style.Hover(style.Background(p.CardHover)),
									).Label(aCopy.Title)
									row.Children(func() {
										if aCopy.Kind != "" {
											uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, aCopy.Kind)
										}
										ui.Text(aCopy.Title).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
									})
									row.OnClick(uikit.Action(func() {
										_ = m.applyLSPCodeActionForTab(capturedOrigin, ak.reqGen, aCopy)
									}))
								}
							})
						})
					})
				})
			})
		})
	})
}
