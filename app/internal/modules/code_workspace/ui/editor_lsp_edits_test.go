package ui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	lsp "agent_deck/internal/drivers/lsp"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui/editor"
)

func editorLSPFixture(t *testing.T) (*Module, *lsp.Client, *codeEditorTab, string, string) {
	t.Helper()
	m, _ := newTestCodeWSModule(t, false)
	root := t.TempDir()
	inside := editorTestFile(t, root, "inside.go", "package p\nfunc Greet() {}\n")
	disk := editorTestFile(t, root, "disk.go", "package p\nvar A = 1\n")
	outside := editorTestFile(t, t.TempDir(), "outside.go", "package x\nfunc f() {}\n")
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "project", Path: root, Name: "project"}}
	cli, closeClient := startMockLSPForUITest(t, root, outside)
	t.Cleanup(closeClient)
	m.ensureLSPManager().InjectClientForTest("gopls", root, cli)
	cli.SetDiagnosticsHandler(nil)
	m.openWorkspaceFile(inside)
	tab := m.activeCodeTab()
	if tab == nil || tab.lspClientRef != cli {
		t.Fatal("fixture did not open its LSP document")
	}
	return m, cli, tab, disk, outside
}

func editorLSPChanges(paths ...string) *lsp.WorkspaceEdit {
	we := &lsp.WorkspaceEdit{Changes: make(map[string][]lsp.TextEdit)}
	for _, path := range paths {
		we.Changes[lsp.PathToURI(path)] = []lsp.TextEdit{{NewText: "// updated\n"}}
	}
	return we
}

func TestLSPEditOriginAcrossAllCommands(t *testing.T) {
	m, cli, tab, disk, outside := editorLSPFixture(t)
	st := tab.State
	st.Select(17, 17)
	before := tab.EditBuf.String()
	m.OpenLSPRenameModalForTab(tab, st)
	if err := m.ExecuteLSPRename("Hello"); err == nil || !strings.Contains(err.Error(), "outside project root") {
		t.Fatalf("F2: %v", err)
	}
	m.cwsPower.LSPRenameModal.Open = false
	m.OpenLSPCodeActionsModalForTab(tab, st)
	mixed := editorLSPChanges(tab.Path, disk, outside)
	if err := m.ApplyLSPCodeAction(lsp.CodeAction{Title: "Fix", Edit: mixed}); err == nil || !strings.Contains(err.Error(), "outside project root") {
		t.Fatalf("quick fix: %v", err)
	}
	origin := m.captureLSPEditOrigin(cli, nil)
	if err := m.applyServerEdit(context.Background(), origin, "server", mixed); err == nil || !strings.Contains(err.Error(), "outside project root") {
		t.Fatalf("server: %v", err)
	}
	if tab.EditBuf.String() != before {
		t.Fatal("changed open buffer despite rejected batch")
	}
	expectEditorFile(t, disk, "package p\nvar A = 1\n")
	expectEditorFile(t, outside, "package x\nfunc f() {}\n")
}

func TestLSPEditProjectDirectoryLink(t *testing.T) {
	m, cli, tab, disk, outside := editorLSPFixture(t)
	link := filepath.Join(cli.RootDir(), "linked")
	if err := os.Symlink(filepath.Dir(outside), link); err != nil {
		t.Skipf("directory symlinks not available: %v", err)
	}
	edit := editorLSPChanges(tab.Path, disk, filepath.Join(link, filepath.Base(outside)))
	if err := m.applyServerEdit(context.Background(), m.captureLSPEditOrigin(cli, nil), "server", edit); err == nil {
		t.Fatal("outside linked folder accepted")
	}
	expectEditorFile(t, disk, "package p\nvar A = 1\n")
	expectEditorFile(t, outside, "package x\nfunc f() {}\n")
}

func TestLSPEditRejectsStaleMissingBinaryAndMalformed(t *testing.T) {
	m, cli, tab, disk, _ := editorLSPFixture(t)
	o := m.captureLSPEditOrigin(cli, nil)
	bad := editorTestFile(t, cli.RootDir(), "raw.bin", "\x00\x01\x02\x03\x00\xff")
	text := tab.EditBuf.String()
	v, ok := cli.DocumentVersion(lsp.PathToURI(tab.Path))
	if !ok {
		t.Fatal("missing LSP version")
	}
	versioned := func(path string) *lsp.WorkspaceEdit {
		return &lsp.WorkspaceEdit{DocumentChanges: []json.RawMessage{mustRawLSPJSON(t, lsp.TextDocumentEdit{TextDocument: lsp.OptionalVersionedTextDocumentIdentifier{URI: lsp.PathToURI(path), Version: &v}, Edits: []lsp.TextEdit{{NewText: "// stale\n"}}})}}
	}
	reject := func(edit *lsp.WorkspaceEdit) {
		t.Helper()
		var result error
		m.dispatchLSPEdit(o, edit, "rename", func(_ int, err error) { result = err })
		if result == nil {
			t.Fatalf("edit should be rejected: %+v", edit)
		}
		expectEditorFile(t, disk, "package p\nvar A = 1\n")
	}
	reject(versioned(disk))
	reject(editorLSPChanges(disk, bad))
	broken := versioned(tab.Path)
	broken.DocumentChanges = append(broken.DocumentChanges, json.RawMessage(`{"kind":"create","uri":"file:///missing"}`))
	reject(broken)
	first := versioned(tab.Path)
	tab.EditBuf.Edit(editor.Edit{Start: 0, End: 0, Text: "// unsent\n"})
	o = m.captureLSPEditOrigin(cli, nil)
	reject(first)
	if tab.EditBuf.String() != "// unsent\n"+text {
		t.Fatal("unsent text overwritten")
	}
	tab.EditBuf = editor.NewBuffer(text)
	reject(editorLSPChanges(tab.Path, disk))
	o = m.captureLSPEditOrigin(cli, nil)
	if err := cli.DidClose(lsp.PathToURI(tab.Path)); err != nil {
		t.Fatal(err)
	}
	reject(first)
}

func TestLSPEditChecksDiskBeforeEachWrite(t *testing.T) {
	m, cli, _, disk, _ := editorLSPFixture(t)
	second := editorTestFile(t, cli.RootDir(), "second.go", "second")
	sibling := editorTestFile(t, cli.RootDir(), "second.go.bak", "backup")
	m.codeWS.lspWriteDiskFileFn = func(p string, data []byte, perm os.FileMode) error {
		if p == disk {
			if err := os.WriteFile(second, []byte("external"), 0644); err != nil {
				return err
			}
		}
		return os.WriteFile(p, data, perm)
	}
	var result error
	m.dispatchLSPEdit(m.captureLSPEditOrigin(cli, nil), editorLSPChanges(disk, second), "rename", func(_ int, err error) { result = err })
	if !errors.Is(result, errEditorTargetChanged) {
		t.Fatalf("external edit was not detected: %v", result)
	}
	expectEditorFile(t, disk, "package p\nvar A = 1\n")
	expectEditorFile(t, second, "external")
	expectEditorFile(t, sibling, "backup")
}

func TestLSPEditDesktopCommitCancellation(t *testing.T) {
	for _, mode := range []string{"before_start", "open_only", "mixed", "shutdown", "restart", "same_version_reload", "external", "success"} {
		t.Run(mode, func(t *testing.T) {
			m, cli, tab, disk, _ := editorLSPFixture(t)
			sibling := editorTestFile(t, cli.RootDir(), "disk.go.bak", "backup")
			before := tab.EditBuf.String()
			origin := lspEditOrigin{client: cli, manager: m.codeWS.LSP, generation: m.codeWS.LSP.Generation()}
			queue := editorTestUI(t, m)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			edit := editorLSPChanges(tab.Path, disk)
			if mode == "open_only" {
				edit = editorLSPChanges(tab.Path)
			}
			done := make(chan error, 1)
			go func() { done <- m.applyServerEdit(ctx, origin, "server", edit) }()
			preflight := editorNextUpdate(t, queue)
			var commit func()
			switch mode {
			case "before_start":
				cancel()
			default:
				preflight()
				commit = editorNextUpdate(t, queue)
				if mode != "open_only" {
					expectEditorFile(t, disk, "// updated\npackage p\nvar A = 1\n")
				}
				switch mode {
				case "shutdown":
					if err := m.Shutdown(context.Background()); err != nil {
						t.Fatal(err)
					}
				case "restart":
					m.codeWS.LSP.SetDisabled(true)
					m.codeWS.LSP.SetDisabled(false)
					commit()
				case "same_version_reload":
					tab.EditBuf = editor.NewBuffer(before)
					commit()
				case "external":
					editorTestFile(t, cli.RootDir(), "disk.go", "external")
					cancel()
				case "success":
					commit()
				default:
					cancel()
				}
			}
			select {
			case err := <-done:
				if (err == nil) != (mode == "success") {
					t.Fatalf("unexpected result: %v", err)
				}
				if mode == "external" && !strings.Contains(err.Error(), "rollback skipped") {
					t.Fatalf("unreported rollback conflict: %v", err)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("blocked after canceled UI handoff")
			}
			if mode == "before_start" {
				preflight()
			} else {
				commit()
			}
			wantText, wantDisk := before, "package p\nvar A = 1\n"
			if mode == "success" {
				wantText = "// updated\n" + before
				wantDisk = "// updated\n" + wantDisk
			}
			if mode == "external" {
				wantDisk = "external"
			}
			if got := tab.EditBuf.String(); got != wantText {
				t.Fatalf("late callback applied text: %q", got)
			}
			if m.editorWrites.Load() != 0 {
				t.Fatal("unfinished editor work after server response")
			}
			expectEditorFile(t, disk, wantDisk)
			expectEditorFile(t, sibling, "backup")
		})
	}
}

func TestLSPEditCancellationWhileWaitingForDisk(t *testing.T) {
	m, cli, _, disk, _ := editorLSPFixture(t)
	m.editorDisk <- struct{}{}
	defer func() { <-m.editorDisk }()
	origin := m.captureLSPEditOrigin(cli, nil)
	plan, err := m.planLSPEdit(origin, editorLSPChanges(disk), "code_action")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := plan.run(ctx, m, true); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("wrong timeout result: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled edit remained queued behind a save")
	}
	expectEditorFile(t, disk, "package p\nvar A = 1\n")
}

func TestLSPQueryQueueRejectsCanceledAndReopenedBuffers(t *testing.T) {
	m, cli, tab, _, _ := editorLSPFixture(t)
	snap := m.captureLSPQuery(tab)
	q := snap.q
	gate := make(chan struct{})
	q.enqueue(func() { <-gate })
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if snap.sync(ctx, cli, "go", "stale") {
		t.Fatal("blocked stale query succeeded")
	}
	close(gate)
	drained := make(chan struct{})
	q.enqueue(func() { close(drained) })
	select {
	case <-drained:
	case <-time.After(2 * time.Second):
		t.Fatal("query queue stuck")
	}
	if text, _, _ := cli.DocumentSnapshot(lsp.PathToURI(tab.Path)); text != tab.EditBuf.String() {
		t.Fatalf("late query replaced server text: %q", text)
	}
	m.syncTabLSPClose(tab.Path)
	m.syncTabLSPOpen(tab)
	if snap.sync(context.Background(), cli, "go", "from prior generation") {
		t.Fatal("reopened document accepted a stale query")
	}
	txt := tab.EditBuf.String()
	tab.EditBuf.Edit(editor.Edit{Text: "// changed\n"})
	if err := cli.DidChange(lsp.PathToURI(tab.Path), "go", tab.EditBuf.String()); err != nil {
		t.Fatal(err)
	}
	m.syncTabLSPSave(tab, txt, 0)
	if body, _, _ := cli.DocumentSnapshot(lsp.PathToURI(tab.Path)); body != tab.EditBuf.String() {
		t.Fatal("version zero save rewound document contents")
	}
	a, b, c := lsp.Position{Character: 1}, lsp.Position{Character: 2}, lsp.Position{Character: 3}
	if lspRangesOverlap(lsp.Range{Start: a, End: b}, lsp.Range{Start: b, End: c}) || lspRangesOverlap(lsp.Range{Start: a, End: b}, lsp.Range{Start: b, End: b}) || !lspRangesOverlap(lsp.Range{Start: b, End: b}, lsp.Range{Start: b, End: c}) {
		t.Fatal("diagnostic intersection must use half-open ranges")
	}
}
