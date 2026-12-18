package ui

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	lsp "agent_deck/internal/drivers/lsp"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui/editor"
)

// An edit keeps the process and buffer identities from the request, even
// across a same-path reload, server restart, or a delayed modal response.
type lspEditOrigin struct {
	manager    *lsp.Manager
	client     *lsp.Client
	generation uint64
	source     editorRevision
	expected   map[string]editorRevision
}

func (m *Module) captureLSPEditOrigin(client *lsp.Client, source *codeEditorTab) lspEditOrigin {
	o := lspEditOrigin{manager: m.codeWS.LSP, client: client, source: captureEditorRevision(source), expected: make(map[string]editorRevision, len(m.codeWS.Tabs))}
	if o.manager != nil {
		o.generation = o.manager.Generation()
	}
	for _, tab := range m.codeWS.Tabs {
		if tab != nil {
			o.expected[canonicalTabPathKey(tab.Path)] = captureEditorRevision(tab)
		}
	}
	return o
}

func (o lspEditOrigin) live() bool {
	return o.manager != nil && o.manager.Generation() == o.generation && o.manager.OwnsClient(o.client)
}

func (o lspEditOrigin) checkUI(m *Module) error {
	if !o.live() || m.quittingAtomic.Load() || m.codeWS.Data.DisableLSP || m.codeWS.LSP != o.manager {
		return context.Canceled
	}
	if o.source.tab != nil {
		tab := m.findWorkspaceCodeTab(o.source.path)
		if !o.source.matches(tab) || !writableLSPTab(tab) {
			return errEditorTargetChanged
		}
		if c, _ := o.manager.RunningClientForFileCached(tab.Path, m.workspaceFolderRootForPath(tab.Path)); c != o.client {
			return context.Canceled
		}
	}
	return nil
}

func writableLSPTab(t *codeEditorTab) bool {
	return t != nil && t.EditBuf != nil && !t.Loading && !t.Saving && !t.ReadOnly && !t.TruncatedPreview && !t.IsBinary && !t.TooLarge && t.LoadErr == ""
}

type lspEditTarget struct {
	path, rel, uri    string
	version           *int
	edits             []lsp.TextEdit
	revision          editorRevision
	buffer            editor.Snapshot
	synced            bool
	docVersion        int
	serverText        string
	original, updated string
	encoding, eol     string
	disk              editorDiskSnapshot
	encoded           []byte
	written           os.FileInfo
}

func normalizeLSPWorkspaceDocs(we *lsp.WorkspaceEdit, root string) ([]lspEditTarget, error) {
	if !filepath.IsAbs(root) {
		return nil, fmt.Errorf("missing language server project root")
	}
	docs, err := we.CheckedDocumentEdits()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]int, len(docs))
	var targets []lspEditTarget
	for _, doc := range docs {
		path, ok := lsp.StrictFileURIToPath(doc.URI)
		if !ok || !filepath.IsAbs(path) {
			return nil, fmt.Errorf("invalid LSP document URI %q", doc.URI)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." || !filepath.IsLocal(rel) || !pathWithinDir(path, root) {
			return nil, fmt.Errorf("LSP edit target %q is outside project root %q", path, root)
		}
		key := canonicalTabPathKey(path)
		if index, ok := seen[key]; ok {
			t := &targets[index]
			if (doc.Version == nil) != (t.version == nil) || doc.Version != nil && *doc.Version != *t.version {
				return nil, fmt.Errorf("conflicting document versions for %s", path)
			}
			t.edits = append(t.edits, doc.Edits...)
			continue
		}
		seen[key] = len(targets)
		targets = append(targets, lspEditTarget{path: path, rel: rel, uri: lsp.PathToURI(path), version: doc.Version, edits: doc.Edits})
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].rel < targets[j].rel })
	return targets, nil
}

type lspEditPlan struct {
	origin    lspEditOrigin
	targets   []lspEditTarget
	label     string
	writeHook func(string, []byte, os.FileMode) error
}

func (m *Module) planLSPEdit(o lspEditOrigin, we *lsp.WorkspaceEdit, label string) (*lspEditPlan, error) {
	if err := o.checkUI(m); err != nil {
		return nil, err
	}
	targets, err := normalizeLSPWorkspaceDocs(we, o.client.RootDir())
	if err != nil {
		return nil, err
	}
	for i := range targets {
		t := &targets[i]
		if m.isPathUnderActiveDeletion(t.path) {
			return nil, errEditorTargetChanged
		}
		tab := m.findWorkspaceCodeTab(t.path)
		if o.expected != nil && !o.expected[canonicalTabPathKey(t.path)].matches(tab) {
			return nil, fmt.Errorf("%s: %w", t.path, errEditorTargetChanged)
		}
		t.revision = captureEditorRevision(tab)
		if tab != nil {
			if !writableLSPTab(tab) {
				return nil, fmt.Errorf("file is not editable: %s", t.path)
			}
			t.uri = lsp.PathToURI(tab.Path)
			t.buffer = tab.EditBuf.Snapshot()
			t.encoding, t.eol = tab.Encoding, tab.LineEnding
		}
		t.serverText, t.docVersion, t.synced = o.client.DocumentSnapshot(t.uri)
		if t.version != nil && (tab == nil || !t.synced || t.docVersion != *t.version) {
			return nil, fmt.Errorf("stale LSP document version for %s (edit=%d, current=%d)", t.path, *t.version, t.docVersion)
		}
		if tab != nil && !t.synced && tab.modified() || tab == nil && t.synced {
			return nil, fmt.Errorf("unsynchronized LSP document %s", t.path)
		}
	}
	return &lspEditPlan{origin: o, targets: targets, label: label, writeHook: m.codeWS.lspWriteDiskFileFn}, nil
}

func (t *lspEditTarget) prepare(root *os.Root) error {
	info, err := root.Lstat(t.rel)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("invalid LSP edit target: %s", t.path)
	}
	if t.revision.tab != nil {
		t.original = t.buffer.String()
		if t.synced && t.serverText != t.original {
			return fmt.Errorf("unsynchronized LSP document %s", t.path)
		}
	} else {
		if info.Size() > codews.DefaultMaxEditableFileBytes {
			return fmt.Errorf("file too large to edit: %s", t.path)
		}
		t.disk = editorDiskSnapshot{path: t.path, info: info}
		t.disk.data, err = root.ReadFile(t.rel)
		if err != nil {
			return err
		}
		var binary bool
		t.original, t.encoding, binary = codews.DetectAndDecodeText(t.disk.data)
		if binary || strings.IndexFunc(t.original, func(ch rune) bool { return ch < 0x20 && ch != '\t' && ch != '\n' && ch != '\r' && ch != '\f' }) >= 0 {
			return fmt.Errorf("cannot edit binary file: %s", t.path)
		}
		t.eol = codews.DetectLineEnding(t.original)
	}
	t.updated, err = lsp.ApplyCheckedTextEdits(t.original, t.edits)
	if err != nil {
		return fmt.Errorf("%s: %w", t.path, err)
	}
	if t.revision.tab == nil && t.updated != t.original {
		original, encodeErr := codews.EncodeTextWithEncoding(t.original, t.encoding)
		if encodeErr != nil {
			return encodeErr
		}
		// Automatic UTF-16 detection also accepts text without a BOM.
		skipBOM := 0
		if (t.encoding == codews.EncodingUTF16LE || t.encoding == codews.EncodingUTF16BE) && len(original) == len(t.disk.data)+2 {
			skipBOM = 2
		}
		if !bytes.Equal(original[skipBOM:], t.disk.data) {
			return fmt.Errorf("cannot losslessly decode %s", t.path)
		}
		t.encoded, err = codews.EncodeTextWithEncoding(codews.ConvertLineEnding(t.updated, t.eol), t.encoding)
		if err == nil && skipBOM > 0 && len(t.encoded) >= skipBOM {
			t.encoded = t.encoded[skipBOM:]
		}
	}
	return err
}

func (t *lspEditTarget) checkDisk(root *os.Root, info os.FileInfo, want []byte) error {
	now, err := root.Lstat(t.rel)
	if err != nil {
		return err
	}
	if info == nil || !now.Mode().IsRegular() || !os.SameFile(info, now) || info.Mode() != now.Mode() || !now.ModTime().Equal(info.ModTime()) || now.Size() != int64(len(want)) {
		return errEditorTargetChanged
	}
	raw, err := root.ReadFile(t.rel)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, want) {
		return errEditorTargetChanged
	}
	return nil
}

// Stage beside the target. All reads, replacements and rollback stay relative
// to the same open project root. A sibling .bak may itself be a workspace file.
func (t *lspEditTarget) replace(root *os.Root, previous os.FileInfo, want, data []byte, hook func(string, []byte, os.FileMode) error) (os.FileInfo, error) {
	mode := t.disk.info.Mode().Perm()
	if hook != nil {
		if err := t.checkDisk(root, previous, want); err != nil {
			return nil, err
		}
		if err := hook(t.path, data, mode); err != nil {
			return nil, err
		}
		return root.Lstat(t.rel)
	}
	temp := filepath.Join(filepath.Dir(t.rel), ".agent_deck_lsp_"+rand.Text())
	f, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return nil, err
	}
	defer root.Remove(temp)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	info, err := root.Lstat(temp)
	if err != nil {
		return nil, err
	}
	if err = t.checkDisk(root, previous, want); err != nil {
		return nil, err
	}
	if err = root.Rename(temp, t.rel); err != nil {
		return nil, err
	}
	return info, nil
}

func (p *lspEditPlan) canceled(ctx context.Context, m *Module) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.quittingAtomic.Load() || !p.origin.live() {
		return context.Canceled
	}
	return nil
}

func (p *lspEditPlan) commitUI(ctx context.Context, m *Module) error {
	if err := p.origin.checkUI(m); err != nil {
		return err
	}
	for i := range p.targets {
		t := &p.targets[i]
		tab := m.findWorkspaceCodeTab(t.path)
		if !t.revision.matches(tab) || tab != nil && !writableLSPTab(tab) {
			return fmt.Errorf("%s: %w", t.path, errEditorTargetChanged)
		}
		body, v, ok := p.origin.client.DocumentSnapshot(t.uri)
		if ok != t.synced || v != t.docVersion || body != t.serverText {
			return fmt.Errorf("stale LSP document version for %s", t.path)
		}
	}
	// This is the commit point. A timeout after the UI has committed cannot
	// cause the RPC to report failure and retry these same edits.
	if err := p.canceled(ctx, m); err != nil {
		return err
	}
	for i := range p.targets {
		t := &p.targets[i]
		if t.original == t.updated {
			continue
		}
		m.recordLocalHistorySnapshotWithMeta(t.path, t.original, p.label, t.encoding, t.eol)
		if tab := t.revision.tab; tab != nil {
			tab.EditBuf.Edit(editor.Edit{Start: 0, End: len(t.original), Text: t.updated})
			tab.Preview = false
			tab.invalidateCachedText()
			m.refreshTabMergeConflicts(tab)
			m.scheduleTabDiagnostics(tab)
			m.syncTabLSPChange(tab)
			m.syncTearOutWindowForTab(tab)
		}
	}
	m.editorRev.Bump()
	return nil
}

func (p *lspEditPlan) run(ctx context.Context, m *Module, async bool) (touched int, err error) {
	if err = p.canceled(ctx, m); err != nil {
		return 0, err
	}
	root, err := os.OpenRoot(p.origin.client.RootDir())
	if err != nil {
		return 0, err
	}
	defer root.Close()
	for i := range p.targets {
		if err = p.canceled(ctx, m); err != nil {
			return 0, err
		}
		t := &p.targets[i]
		if err = t.prepare(root); err != nil {
			return 0, err
		}
		if t.original != t.updated {
			touched++
		}
	}
	select {
	case m.editorDisk <- struct{}{}:
		defer func() { <-m.editorDisk }()
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-m.editorStop:
		return 0, context.Canceled
	}
	defer func() {
		if err == nil {
			return
		}
		for i := len(p.targets) - 1; i >= 0; i-- {
			t := &p.targets[i]
			if t.written == nil {
				continue
			}
			if _, e := t.replace(root, t.written, t.encoded, t.disk.data, nil); e != nil {
				err = errors.Join(err, fmt.Errorf("rollback skipped or failed for %s: %w", t.path, e))
			}
		}
	}()
	for i := range p.targets {
		t := &p.targets[i]
		if t.revision.tab != nil || t.original == t.updated {
			continue
		}
		if err = p.canceled(ctx, m); err != nil {
			return 0, err
		}
		t.written, err = t.replace(root, t.disk.info, t.disk.data, t.encoded, p.writeHook)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", t.path, err)
		}
	}
	for i := range p.targets {
		t := &p.targets[i]
		if t.written != nil {
			if err = t.checkDisk(root, t.written, t.encoded); err != nil {
				return 0, fmt.Errorf("%s: %w", t.path, err)
			}
		}
	}
	commit := func() error { return p.commitUI(ctx, m) }
	if async {
		err = m.editorUIStep(ctx, commit)
	} else {
		err = commit()
	}
	if err != nil {
		return 0, err
	}
	return touched, nil
}

func (m *Module) dispatchLSPEdit(origin lspEditOrigin, we *lsp.WorkspaceEdit, label string, onDone func(int, error)) {
	p, err := m.planLSPEdit(origin, we, label)
	if err != nil {
		onDone(0, err)
		return
	}
	if !m.shouldRunWorkspaceIOAsync() {
		onDone(p.run(context.Background(), m, false))
		return
	}
	done := m.beginEditorWrite()
	go func() {
		defer done()
		n, err := p.run(context.Background(), m, true)
		m.updateUI(func() {
			if !m.quitting {
				onDone(n, err)
			}
		})
	}()
}

// applyServerEdit is called on a JSON-RPC worker. Both UI steps can be
// abandoned on shutdown. The worker, not a queued UI closure, owns rollback.
func (m *Module) applyServerEdit(ctx context.Context, origin lspEditOrigin, label string, edit *lsp.WorkspaceEdit) error {
	if strings.TrimSpace(label) == "" {
		label = "code_action"
	}
	var plan *lspEditPlan
	var done func()
	err := m.editorUIStep(ctx, func() error {
		var e error
		plan, e = m.planLSPEdit(origin, edit, label)
		if e == nil {
			done = m.beginEditorWrite()
		}
		return e
	})
	if err != nil {
		return err
	}
	defer done()
	_, err = plan.run(ctx, m, true)
	return err
}

func (m *Module) bindLSPCallbacks(mgr *lsp.Manager) {
	mgr.SetApplyEditHandler(func(c *lsp.Client, label string, edit lsp.WorkspaceEdit) (bool, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		origin := lspEditOrigin{client: c, manager: mgr, generation: mgr.Generation()}
		if err := m.applyServerEdit(ctx, origin, label, &edit); err != nil {
			return false, err.Error()
		}
		return true, ""
	})
	mgr.SetDiagnosticsHandler(func(c *lsp.Client, path string, version *int, diags []lsp.Diagnostic) {
		gen := mgr.Generation()
		m.updateUI(func() {
			if m.quitting || m.codeWS.LSP != mgr || !mgr.OwnsClient(c) || gen != mgr.Generation() || m.codeWS.Data.DisableLSP {
				return
			}
			tab := m.findWorkspaceCodeTab(path)
			if tab == nil || tab.EditBuf == nil {
				return
			}
			cur, _ := mgr.RunningClientForFileCached(path, m.workspaceFolderRootForPath(path))
			if cur != c {
				return
			}
			text, v, ok := c.DocumentSnapshot(lsp.PathToURI(tab.Path))
			if !ok || version != nil && *version != v || text != tab.EditBuf.String() {
				return
			}
			tab.lspClientRef = c
			tab.LSPDocVersion = v
			m.handleLSPPublishedDiagnostics(path, c.ServerID(), version, diags)
		})
	})
	mgr.SetClientClosedHandler(func(c *lsp.Client) {
		m.updateUI(func() {
			if m.quitting || m.codeWS.LSP != mgr {
				return
			}
			for _, tab := range m.codeWS.Tabs {
				if tab != nil && tab.lspClientRef == c {
					m.clearTabLSPState(tab)
				}
			}
			m.editorRev.Bump()
		})
	})
}
