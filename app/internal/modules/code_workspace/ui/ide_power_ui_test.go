package ui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	lsp "agent_deck/internal/drivers/lsp"
	sshcore "agent_deck/internal/drivers/ssh"
	codews "agent_deck/internal/modules/code_workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestEditorConfigVimEmmetAndSnippetsUI(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	dir := t.TempDir()

	ec := "root = true\n[*.html]\nindent_style = space\nindent_size = 2\ntrim_trailing_whitespace = true\ninsert_final_newline = true\nmax_line_length = 100\n"
	if err := os.WriteFile(filepath.Join(dir, ".editorconfig"), []byte(ec), 0o644); err != nil {
		t.Fatal(err)
	}
	htmlPath := filepath.Join(dir, "index.html")
	if err := os.WriteFile(htmlPath, []byte("div.hero>p{Hello}   "), 0o644); err != nil {
		t.Fatal(err)
	}

	m.openWorkspaceFile(htmlPath)
	tab := m.activeCodeTab()
	if tab == nil || tab.State == nil || tab.EditBuf == nil {
		t.Fatal("expected html tab loaded")
	}
	if !tab.EditorConfig.Matched || tab.State.TabSize != 2 || tab.State.Indent != editor.IndentSpaces {
		t.Fatalf("expected .editorconfig applied: ec=%+v indent=%v tabSize=%d", tab.EditorConfig, tab.State.Indent, tab.State.TabSize)
	}
	if len(tab.State.WrapGuides) != 1 || tab.State.WrapGuides[0] != 100 {
		t.Fatalf("expected WrapGuides [100] from .editorconfig, got %v", tab.State.WrapGuides)
	}

	// Emmet Tab expansion at end of "div.hero>p{Hello}"
	tab.EditBuf.Set("div.hero>p{Hello}")
	tab.State.Select(len("div.hero>p{Hello}"), len("div.hero>p{Hello}"))
	if !m.handleCodeEditorCustomInput(tab, tab.State, editor.InputEvent{Kind: editor.InputKeyDown, Key: ui.KeyTab}) {
		t.Fatal("expected Emmet Tab to expand html abbreviation")
	}
	if !strings.Contains(tab.EditBuf.String(), `<div class="hero">`) || !strings.Contains(tab.EditBuf.String(), `<p>Hello</p>`) {
		t.Fatalf("unexpected Emmet expanded buffer:\n%s", tab.EditBuf.String())
	}

	// Snippets + Emmet completions
	goPath := filepath.Join(dir, "app.go")
	_ = os.WriteFile(goPath, []byte("package main\niferr"), 0o644)
	m.openWorkspaceFile(goPath)
	goTab := m.activeCodeTab()
	snComps := m.buildSnippetAndEmmetCompletions(goTab, goTab.EditBuf.String(), editor.CompletionRequest{Offset: len("package main\niferr"), Prefix: "iferr", Explicit: true})
	foundIfErr := false
	for _, c := range snComps {
		if c.Label == "iferr" && c.Snippet != nil {
			foundIfErr = true
			break
		}
	}
	if !foundIfErr {
		t.Fatalf("expected built-in go iferr parsed snippet completion, got %+v", snComps)
	}

	// Vim mode toggle: Normal mode uses CursorBlock + NoInputMethod=true, Insert uses CursorBar + NoInputMethod=false
	m.ToggleVimMode()
	if !m.codeWS.Data.VimModeEnabled || goTab.State.CursorShape != editor.CursorBlock || !goTab.State.NoInputMethod {
		t.Fatalf("expected Vim Normal cursor block & IME disabled: shape=%v noIME=%v", goTab.State.CursorShape, goTab.State.NoInputMethod)
	}
	// 'i' switches to Insert mode
	m.handleCodeEditorCustomInput(goTab, goTab.State, editor.InputEvent{Kind: editor.InputText, Text: "i"})
	if goTab.State.CursorShape != editor.CursorBar || goTab.State.NoInputMethod {
		t.Fatalf("expected Vim Insert cursor bar & IME enabled")
	}
	// Esc returns to Normal mode
	m.handleCodeEditorCustomInput(goTab, goTab.State, editor.InputEvent{Kind: editor.InputKeyDown, Key: ui.KeyEscape})
	if goTab.State.CursorShape != editor.CursorBlock || !goTab.State.NoInputMethod {
		t.Fatalf("expected Esc to return to Vim Normal mode")
	}
	// ':w' saves the file (and cleans trailing whitespace per .editorconfig on htmlTab)
	m.activateCodeTab(htmlPath)
	tab.EditBuf.Set("<p>hi</p>   ")
	m.handleCodeEditorCustomInput(tab, tab.State, editor.InputEvent{Kind: editor.InputText, Text: ":"})
	m.handleCodeEditorCustomInput(tab, tab.State, editor.InputEvent{Kind: editor.InputText, Text: "w"})
	m.handleCodeEditorCustomInput(tab, tab.State, editor.InputEvent{Kind: editor.InputKeyDown, Key: ui.KeyEnter})
	diskRaw, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(diskRaw) != "<p>hi</p>\n" {
		t.Fatalf("expected :w + .editorconfig cleanup to save '<p>hi</p>\\n', got %q", string(diskRaw))
	}

	// Multi-Cursor Modifier switch
	m.SetMultiCursorModifier("cmd")
	if tab.State.MultiCursorModifier != ui.Cmd {
		t.Fatalf("expected MultiCursorModifier ui.Cmd, got %v", tab.State.MultiCursorModifier)
	}
}

func TestLocalHistoryTimelineAndInlineMergeConflictsUI(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	fp := filepath.Join(dir, "conflict.go")
	v1 := "package main\nfunc Version() int { return 1 }\n"
	if err := os.WriteFile(fp, []byte(v1), 0o644); err != nil {
		t.Fatal(err)
	}

	m.openWorkspaceFile(fp)
	tab := m.activeCodeTab()
	if tab == nil || tab.EditBuf == nil {
		t.Fatal("expected tab loaded")
	}

	// Save v2 -> records both before_save (v1) and save (v2) snapshots in Local History!
	v2 := "package main\nfunc Version() int { return 2 }\n"
	tab.EditBuf.Set(v2)
	m.saveCodeTab(tab, false)

	m.OpenLocalHistoryModal(fp)
	pw := m.ensureCWSPower()
	if !pw.LocalHistoryModal.Open || len(pw.LocalHistoryModal.Entries) < 2 {
		t.Fatalf("expected >= 2 local history entries, got %d (open=%v)", len(pw.LocalHistoryModal.Entries), pw.LocalHistoryModal.Open)
	}
	// Find v1 snapshot and restore it
	var v1ID string
	for _, ent := range pw.LocalHistoryModal.Entries {
		if ent.Label == "before_save" {
			v1ID = ent.ID
			break
		}
	}
	if v1ID == "" {
		t.Fatalf("expected before_save entry in %+v", pw.LocalHistoryModal.Entries)
	}
	if err := m.RestoreLocalHistoryVersion(fp, v1ID); err != nil {
		t.Fatalf("RestoreLocalHistoryVersion failed: %v", err)
	}
	if tab.EditBuf.String() != v1 {
		t.Fatalf("expected restored buffer %q, got %q", v1, tab.EditBuf.String())
	}

	// Inline 3-way Git Merge Conflict decorations & resolution
	conflictDoc := "package main\n<<<<<<< HEAD\nconst X = 1\n||||||| base\nconst X = 0\n=======\nconst X = 2\n>>>>>>> feat\n"
	tab.EditBuf.Set(conflictDoc)
	m.refreshTabMergeConflicts(tab)
	if len(tab.MergeConflicts) != 1 || len(tab.State.Blocks()) != 1 {
		t.Fatalf("expected 1 merge conflict and 1 inline editor.Block, got conflicts=%d blocks=%d", len(tab.MergeConflicts), len(tab.State.Blocks()))
	}
	if !m.ResolveTabMergeConflict(tab, 0, codews.MergeAcceptIncoming) {
		t.Fatal("ResolveTabMergeConflict failed")
	}
	if tab.EditBuf.String() != "package main\nconst X = 2\n" {
		t.Fatalf("unexpected resolved buffer: %q", tab.EditBuf.String())
	}
	if len(tab.MergeConflicts) != 0 || len(tab.State.Blocks()) != 0 {
		t.Fatalf("expected conflict blocks cleared after resolve")
	}

	// Headless GPU render check (zero untracked signal reads!)
	pal := uikit.ObsidianDarkPalette()
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Box().Style(s.Width(1200), s.Height(760)).Children(func() {
			m.renderLocalHistoryModal(pal)
		})
	}, 1200, 760, ui.TesterOptions{Dark: true})
	tt.Frame()
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("untracked signal reads in LocalHistoryModal: %v", untracked)
	}
}

type stubRemoteFilePort struct {
	mu    sync.Mutex
	files map[string][]byte
}

func (s *stubRemoteFilePort) ReadRemoteFile(_ context.Context, hostID, remotePath string) ([]byte, string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := hostID + ":" + remotePath
	b, ok := s.files[key]
	if !ok {
		return nil, hostID, time.Time{}, os.ErrNotExist
	}
	return append([]byte(nil), b...), hostID, time.Now().UTC(), nil
}

func (s *stubRemoteFilePort) WriteRemoteFile(_ context.Context, hostID, remotePath string, content []byte) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := hostID + ":" + remotePath
	s.files[key] = append([]byte(nil), content...)
	return time.Now().UTC(), nil
}

func TestTearOutEditorWindowAndRemoteSSHWorkspaceUI(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	rfp := &stubRemoteFilePort{
		files: map[string][]byte{
			"prod:/srv/app/main.go": []byte("package remote\nfunc Ping() string { return \"ok\" }\n"),
		},
	}
	host.ProvideService[sshcore.RemoteFilePort](h, rfp)

	// 1. Mount remote SSH folder and open/edit/save remote file
	if err := m.MountRemoteSSHFolder("prod", "/srv/app", "Prod App"); err != nil {
		t.Fatalf("MountRemoteSSHFolder failed: %v", err)
	}
	if len(m.codeWS.Data.Folders) != 1 || m.codeWS.Data.Folders[0].Source != "ssh" || m.codeWS.Data.Folders[0].Path != "ssh://prod/srv/app" {
		t.Fatalf("unexpected remote folder: %+v", m.codeWS.Data.Folders)
	}

	remoteFileURI := codews.BuildRemoteSSHURI("prod", "/srv/app/main.go")
	m.openWorkspaceFile(remoteFileURI)
	rtab := m.activeCodeTab()
	if rtab == nil || rtab.EditBuf == nil || rtab.RemoteHostID != "prod" {
		t.Fatalf("expected remote tab loaded, got %+v", rtab)
	}
	if !strings.Contains(rtab.EditBuf.String(), `return "ok"`) {
		t.Fatalf("unexpected remote content: %q", rtab.EditBuf.String())
	}
	rtab.EditBuf.Set("package remote\nfunc Ping() string { return \"pong\" }\n")
	m.saveCodeTab(rtab, false)
	if got := string(rfp.files["prod:/srv/app/main.go"]); !strings.Contains(got, `"pong"`) {
		t.Fatalf("expected remote SFTP save to persist 'pong', got %q", got)
	}

	// 2. Tear out editor tab -> shared live buffer -> dock back cleanly
	if err := m.TearOutEditorTab(rtab.Path, true, false); err != nil {
		t.Fatalf("TearOutEditorTab failed: %v", err)
	}
	entry := m.codeWS.EditorTearOuts[canonicalTabPathKey(rtab.Path)]
	if entry == nil || entry.State == nil || entry.State.Buffer != rtab.EditBuf {
		t.Fatalf("expected popped-out window sharing live EditBuf")
	}
	m.DockEditorTearOutWindow(rtab.Path)
	if len(m.codeWS.EditorTearOuts) != 0 {
		t.Fatalf("expected tear-out window removed after dock back")
	}

	// 3. Headless GPU render check for Mount Remote SSH modal
	m.OpenMountRemoteSSHModal()
	pal := uikit.ObsidianDarkPalette()
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Box().Style(s.Width(1200), s.Height(760)).Children(func() {
			m.renderMountRemoteSSHModal(pal)
		})
	}, 1200, 760, ui.TesterOptions{Dark: true})
	tt.Frame()
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("untracked signal reads in MountRemoteSSHModal: %v", untracked)
	}
}

func startMockLSPForUITest(t *testing.T, rootDir, extraFilePath string) (*lsp.Client, func()) {
	t.Helper()
	clientRead, serverWrite := io.Pipe()
	serverRead, clientWrite := io.Pipe()

	writeFramed := func(w io.Writer, msg any) {
		body, _ := json.Marshal(msg)
		_, _ = fmt.Fprintf(w, "Content-Length: %d\r\n\r\n", len(body))
		_, _ = w.Write(body)
	}

	go func() {
		br := bufio.NewReader(serverRead)
		for {
			cl := -1
			for {
				line, err := br.ReadString('\n')
				if err != nil {
					return
				}
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					if cl >= 0 {
						break
					}
					continue
				}
				if idx := strings.IndexByte(trimmed, ':'); idx > 0 {
					if strings.EqualFold(strings.TrimSpace(trimmed[:idx]), "content-length") {
						cl, _ = strconv.Atoi(strings.TrimSpace(trimmed[idx+1:]))
					}
				}
			}
			if cl <= 0 {
				return
			}
			buf := make([]byte, cl)
			if _, err := io.ReadFull(br, buf); err != nil {
				return
			}
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(buf, &req) != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"capabilities": map[string]any{
							"completionProvider":         true,
							"hoverProvider":              true,
							"definitionProvider":         true,
							"referencesProvider":         true,
							"renameProvider":             map[string]any{"prepareProvider": true},
							"codeActionProvider":         true,
							"inlayHintProvider":          true,
							"signatureHelpProvider":      true,
							"documentFormattingProvider": true,
							"workspaceSymbolProvider":    true,
						},
					},
				})
			case "textDocument/didOpen":
				var p struct {
					TextDocument struct {
						URI string `json:"uri"`
					} `json:"textDocument"`
				}
				_ = json.Unmarshal(req.Params, &p)
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"method":  "textDocument/publishDiagnostics",
					"params": lsp.PublishDiagnosticsParams{
						URI: p.TextDocument.URI,
						Diagnostics: []lsp.Diagnostic{
							{Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 5}, End: lsp.Position{Line: 1, Character: 10}}, Severity: lsp.SeverityWarning, Source: "gopls", Message: "mock warning"},
						},
					},
				})
			case "textDocument/inlayHint":
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": []lsp.InlayHint{
						{Position: lsp.Position{Line: 1, Character: 12}, Label: json.RawMessage(`": int"`), Kind: 1},
					},
				})
			case "textDocument/signatureHelp":
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": lsp.SignatureHelp{
						Signatures: []lsp.SignatureInformation{{Label: "Greet(name string) string"}},
					},
				})
			case "textDocument/prepareRename":
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"range":       lsp.Range{Start: lsp.Position{Line: 1, Character: 5}, End: lsp.Position{Line: 1, Character: 10}},
						"placeholder": "Greet",
					},
				})
			case "textDocument/rename":
				var p struct {
					TextDocument lsp.TextDocumentIdentifier `json:"textDocument"`
					NewName      string                     `json:"newName"`
				}
				_ = json.Unmarshal(req.Params, &p)
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": lsp.WorkspaceEdit{
						Changes: map[string][]lsp.TextEdit{
							p.TextDocument.URI:           {{Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 5}, End: lsp.Position{Line: 1, Character: 10}}, NewText: p.NewName}},
							lsp.PathToURI(extraFilePath): {{Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 8}, End: lsp.Position{Line: 1, Character: 13}}, NewText: p.NewName}},
						},
					},
				})
			case "textDocument/codeAction":
				var p struct {
					TextDocument lsp.TextDocumentIdentifier `json:"textDocument"`
				}
				_ = json.Unmarshal(req.Params, &p)
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": []lsp.CodeAction{
						{
							Title: "Add Doc Comment",
							Kind:  "quickfix",
							Edit: &lsp.WorkspaceEdit{
								Changes: map[string][]lsp.TextEdit{
									p.TextDocument.URI: {{Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 0}, End: lsp.Position{Line: 1, Character: 0}}, NewText: "// Greet doc\n"}},
								},
							},
						},
					},
				})
			case "textDocument/formatting":
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": []lsp.TextEdit{
						{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 0}}, NewText: "// formatted\n"},
					},
				})
			case "shutdown":
				writeFramed(serverWrite, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": nil})
			case "exit":
				return
			}
		}
	}()

	conn := lsp.NewRPCConn(clientRead, clientWrite)
	client := lsp.NewClientFromConn("gopls", conn, rootDir)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := client.Initialize(ctx); err != nil {
		t.Fatalf("mock lsp initialize failed: %v", err)
	}
	return client, func() {
		client.ShutdownAndClose()
		_ = serverWrite.Close()
		_ = serverRead.Close()
	}
}

func TestLSPFullIntelligenceAndExtensionsManagerUI(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.go")
	callerPath := filepath.Join(dir, "caller.go")
	_ = os.WriteFile(mainPath, []byte("package main\nfunc Greet(name string) string { return name }\n"), 0o644)
	_ = os.WriteFile(callerPath, []byte("package main\nvar _ = Greet(\"hi\")\n"), 0o644)
	m.codeWS.Data.Folders = append(m.codeWS.Data.Folders, codews.WorkspaceFolder{ID: "f1", Name: "demo", Path: dir})

	client, cleanup := startMockLSPForUITest(t, dir, callerPath)
	defer cleanup()
	m.ensureLSPManager().InjectClientForTest("gopls", dir, client)

	m.openWorkspaceFile(mainPath)
	tab := m.activeCodeTab()
	if tab == nil || tab.State == nil {
		t.Fatal("expected main.go tab open")
	}

	// Wait briefly for async publishDiagnostics notification from mock pipe
	deadline := time.Now().Add(2 * time.Second)
	for len(tab.LSPDiags) == 0 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if len(tab.LSPDiags) != 1 || tab.LSPDiags[0].Message != "mock warning" {
		t.Fatalf("expected mock LSP diagnostic, got %+v", tab.LSPDiags)
	}

	// Signature Help
	tab.State.Select(len("package main\nfunc Greet("), len("package main\nfunc Greet("))
	m.TriggerSignatureHelpAtCursor(tab, tab.State)
	if !strings.Contains(tab.LSPSigText, "Greet(name string)") {
		t.Fatalf("expected signature help text, got %q", tab.LSPSigText)
	}

	// F2 Rename across open buffer + unopened file (with automatic Local History snapshots!)
	tab.State.Select(len("package main\nfunc Gr"), len("package main\nfunc Gr"))
	m.OpenLSPRenameModal()
	pw := m.ensureCWSPower()
	if !pw.LSPRenameModal.Open || pw.LSPRenameModal.OldName != "Greet" {
		t.Fatalf("expected rename modal prefilled with 'Greet', got %+v", pw.LSPRenameModal)
	}
	if err := m.ExecuteLSPRename("Welcome"); err != nil {
		t.Fatalf("ExecuteLSPRename failed: %v", err)
	}
	if !strings.Contains(tab.EditBuf.String(), "func Welcome(") {
		t.Fatalf("expected open tab renamed to Welcome, got %q", tab.EditBuf.String())
	}
	callerRaw, _ := os.ReadFile(callerPath)
	if !strings.Contains(string(callerRaw), `Welcome("hi")`) {
		t.Fatalf("expected unopened caller.go atomically renamed to Welcome, got %q", string(callerRaw))
	}

	// Ctrl+. Quick Fix / Code Actions
	m.OpenLSPCodeActionsModal()
	if !pw.LSPActionsModal.Open || len(pw.LSPActionsModal.Actions) != 1 {
		t.Fatalf("expected 1 code action, got %+v", pw.LSPActionsModal)
	}
	if err := m.ApplyLSPCodeAction(pw.LSPActionsModal.Actions[0]); err != nil {
		t.Fatalf("ApplyLSPCodeAction failed: %v", err)
	}
	if !strings.Contains(tab.EditBuf.String(), "// Greet doc") {
		t.Fatalf("expected code action edit applied, got %q", tab.EditBuf.String())
	}

	// FormatActiveCodeTab prefers LSP formatting
	m.FormatActiveCodeTab()
	if !strings.HasPrefix(tab.EditBuf.String(), "// formatted\n") {
		t.Fatalf("expected LSP formatting applied, got %q", tab.EditBuf.String())
	}

	// Custom LSP Server config + Extensions Manager headless GPU render (zero untracked signal reads!)
	if err := m.AddCustomLSPServerConfig("zls", "Zig (zls)", "zls", "--stdio", ".zig"); err != nil {
		t.Fatalf("AddCustomLSPServerConfig failed: %v", err)
	}
	m.OpenLSPExtensionsModal()
	pal := uikit.ObsidianDarkPalette()
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Box().Style(s.Width(1200), s.Height(760)).Children(func() {
			m.renderLSPExtensionsModal(pal)
			m.renderLSPRenameModal(pal)
			m.renderLSPCodeActionsModal(pal)
		})
	}, 1200, 760, ui.TesterOptions{Dark: true})
	tt.Frame()
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("untracked signal reads in LSP modals: %v", untracked)
	}
	m.RemoveCustomLSPServerConfig("zls")
}

// stubRemoteFilePortWithMeta extends stubRemoteFilePort with controllable mtime for conflict testing.
type stubRemoteFilePortWithMeta struct {
	mu     sync.Mutex
	files  map[string][]byte
	mtimes map[string]time.Time
}

func (s *stubRemoteFilePortWithMeta) ReadRemoteFile(_ context.Context, hostID, remotePath string) ([]byte, string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := hostID + ":" + remotePath
	b, ok := s.files[key]
	if !ok {
		return nil, hostID, time.Time{}, os.ErrNotExist
	}
	mt := s.mtimes[key]
	if mt.IsZero() {
		mt = time.Now().UTC()
		s.mtimes[key] = mt
	}
	return append([]byte(nil), b...), hostID, mt, nil
}

func (s *stubRemoteFilePortWithMeta) WriteRemoteFile(_ context.Context, hostID, remotePath string, content []byte) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := hostID + ":" + remotePath
	s.files[key] = append([]byte(nil), content...)
	mt := time.Now().UTC().Add(time.Second)
	s.mtimes[key] = mt
	return mt, nil
}

func findOpenTab(m *Module, p string) *codeEditorTab {
	for _, t := range m.codeWS.Tabs {
		if t != nil && equalPath(t.Path, p) {
			return t
		}
	}
	return nil
}

func mustRawLSPJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return json.RawMessage(b)
}

func TestSaveAsTruncatedPreviewGuardDirtyTargetAndDraftDiskEncoding(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	dir := t.TempDir()

	// 1. Large file truncated preview: default export path != original, Save As over original blocked, Save As new path allowed (#1).
	bigPath := filepath.Join(dir, "big.log")
	bigPayload := "HEAD\n" + strings.Repeat("0123456789abcdef0123456789abcdef\n", 70000) + "TAIL\n"
	if err := os.WriteFile(bigPath, []byte(bigPayload), 0o644); err != nil {
		t.Fatal(err)
	}
	m.openWorkspaceFile(bigPath)
	bigTab := m.activeCodeTab()
	m.OpenLargeFilePreviewSlice(bigTab, true)
	if defExport := defaultTruncatedExportPath(bigPath, bigTab.PreviewMode); equalPath(defExport, bigPath) {
		t.Fatalf("expected truncated export default path to differ from original: %q", defExport)
	}
	origInfo, _ := os.Stat(bigPath)
	if err := m.SaveCodeTabAsToPath(bigTab, bigPath); err == nil {
		t.Fatalf("expected SaveCodeTabAsToPath over original file for truncated preview to fail")
	}
	afterInfo, _ := os.Stat(bigPath)
	if afterInfo.Size() != origInfo.Size() {
		t.Fatalf("truncated preview Save As mutated original large file (%d -> %d)", origInfo.Size(), afterInfo.Size())
	}
	exportPath := filepath.Join(dir, "big_tail_export.log")
	if err := m.SaveCodeTabAsToPath(bigTab, exportPath); err != nil {
		t.Fatalf("expected exporting truncated preview to distinct path to succeed, got %v", err)
	}
	if _, err := os.Stat(exportPath); err != nil {
		t.Fatalf("exported preview file missing: %v", err)
	}

	// 2. Save As onto another open dirty tab refuses without explicit confirmation and preserves history when confirmed (#2, #52).
	aPath := filepath.Join(dir, "a.go")
	bPath := filepath.Join(dir, "b.go")
	_ = os.WriteFile(aPath, []byte("package a\n"), 0o644)
	_ = os.WriteFile(bPath, []byte("package b\n"), 0o644)
	m.openWorkspaceFile(aPath)
	tabA := m.activeCodeTab()
	m.openWorkspaceFile(bPath)
	tabB := m.activeCodeTab()
	tabB.EditBuf.Set("package b // unsaved work\n")
	tabB.invalidateCachedText()

	if err := m.SaveCodeTabAsToPath(tabA, bPath); err == nil {
		t.Fatalf("expected SaveCodeTabAsToPath onto dirty open tab B without confirmation to fail")
	}
	if findOpenTab(m, bPath) != tabB || !tabB.modified() {
		t.Fatalf("dirty tab B was unexpectedly discarded on rejected Save As")
	}
	if err := m.SaveCodeTabAsToPathOpts(tabA, bPath, true); err != nil {
		t.Fatalf("confirmed SaveCodeTabAsToPathOpts failed: %v", err)
	}
	m.flushLocalHistory(2 * time.Second)
	entries, err := m.ensureLocalHistoryStore().ListEntries(bPath)
	if err != nil || len(entries) < 2 {
		t.Fatalf("expected Local History to preserve B's prior content/unsaved draft before replacement, got %d entries (err=%v)", len(entries), err)
	}

	// 3. Draft snapshot & restore preserves distinct DiskEncoding vs target Encoding (#58).
	gbPath := filepath.Join(dir, "gb_draft.txt")
	if _, _, err := codews.SaveTextFileAtomicWithEncodingInfo(gbPath, "中文原文\n", codews.EncodingGB18030); err != nil {
		t.Fatal(err)
	}
	m.openWorkspaceFile(gbPath)
	gbTab := m.activeCodeTab()
	gbTab.Encoding = codews.EncodingUTF8BOM // pending encoding change
	gbTab.EditBuf.Set("中文已修改\n")
	gbTab.invalidateCachedText()
	drafts := m.snapshotSourceDrafts()
	var foundDraft *codews.SourceDraft
	for i := range drafts {
		if equalPath(drafts[i].Path, gbPath) {
			foundDraft = &drafts[i]
			break
		}
	}
	if foundDraft == nil || foundDraft.DiskEncoding != codews.EncodingGB18030 || foundDraft.Encoding != codews.EncodingUTF8BOM {
		t.Fatalf("draft lost DiskEncoding distinction: %+v", foundDraft)
	}
	m2, _ := newTestCodeWSModule(t, false)
	m2.restoreSourceDrafts(drafts)
	restored := findOpenTab(m2, gbPath)
	if restored == nil || restored.DiskEncoding != codews.EncodingGB18030 || restored.Encoding != codews.EncodingUTF8BOM {
		t.Fatalf("restored tab lost DiskEncoding: %+v", restored)
	}

	// 4. Non-UTF-8 save records exact disk byte count and disk-change polling preserves manual encoding (#59).
	gbTab.Encoding = codews.EncodingGB18030
	m.saveCodeTab(gbTab, false)
	diskRaw, _ := os.ReadFile(gbPath)
	if gbTab.Size != int64(len(diskRaw)) {
		t.Fatalf("expected GB18030 tab.Size=%d matching disk bytes, got %d", len(diskRaw), gbTab.Size)
	}
	m.pollCodeWorkspaceOpenTabsDiskChanges()
	if gbTab.DiskEncoding != codews.EncodingGB18030 || gbTab.Encoding != codews.EncodingGB18030 {
		t.Fatalf("disk poll overwrote GB18030 encoding: disk=%q cur=%q", gbTab.DiskEncoding, gbTab.Encoding)
	}

	// 5. CompareFiles decodes unopened non-UTF-8 files accurately (#63).
	gbTwinPath := filepath.Join(dir, "gb_twin.txt")
	if _, _, err := codews.SaveTextFileAtomicWithEncodingInfo(gbTwinPath, "中文已修改\n", codews.EncodingGB18030); err != nil {
		t.Fatal(err)
	}
	m.CompareFiles(gbPath, gbTwinPath)
	pw := m.ensureCWSPower()
	if !pw.CompareModal.Open || pw.CompareModal.OldBuf == nil || pw.CompareModal.NewBuf == nil || pw.CompareModal.OldBuf.String() != pw.CompareModal.NewBuf.String() {
		t.Fatalf("CompareFiles failed to decode unopened GB18030 file: left=%q right=%q", pw.CompareModal.OldBuf.String(), pw.CompareModal.NewBuf.String())
	}
}

func TestRemoteSSHConflictsEncodingImageReloadSidebarWatchAndHistoryRestore(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	gbOrig, err := codews.EncodeTextWithEncoding("远端GB18030内容\r\n", codews.EncodingGB18030)
	if err != nil {
		t.Fatal(err)
	}
	// Encode a valid 1x1 PNG for remote image preview verification (#21).
	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 0x3b, G: 0x82, B: 0xf6, A: 0xff})
	_ = png.Encode(&pngBuf, img)

	baseTime := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	rfp := &stubRemoteFilePortWithMeta{
		files: map[string][]byte{
			"prod:/srv/app/note.txt": gbOrig,
			"prod:/srv/app/logo.png": pngBuf.Bytes(),
		},
		mtimes: map[string]time.Time{
			"prod:/srv/app/note.txt": baseTime,
			"prod:/srv/app/logo.png": baseTime,
		},
	}
	host.ProvideService[sshcore.RemoteFilePort](h, rfp)

	// 1. MountRemoteSSHFolder marks folders changed and excludes ssh:// from local watchDirs (#17, #19).
	if err := m.MountRemoteSSHFolder("prod", "/srv/app", "Prod"); err != nil {
		t.Fatal(err)
	}
	m.ensureSidebarTreeRows(m.sortedCodeFolders(), nil, nil)
	for rootKey, subMap := range m.codeWS.treeRowsCache.watchDirs {
		if codews.IsRemoteSSHURI(rootKey) {
			t.Fatalf("remote ssh:// folder leaked into local filesystem watchDirs root: %q", rootKey)
		}
		for subDir := range subMap {
			if codews.IsRemoteSSHURI(subDir) {
				t.Fatalf("remote ssh:// subdir leaked into local filesystem watchDirs: %q", subDir)
			}
		}
	}

	// 2. Open remote GB18030 file, edit, save -> raw bytes written to remote MUST stay GB18030 (#4).
	noteURI := codews.BuildRemoteSSHURI("prod", "/srv/app/note.txt")
	m.openWorkspaceFile(noteURI)
	tab := m.activeCodeTab()
	if tab == nil || tab.DiskEncoding != codews.EncodingGB18030 || !strings.Contains(tab.EditBuf.String(), "远端GB18030内容") {
		t.Fatalf("remote GB18030 open failed: tab=%+v", tab)
	}
	tab.EditBuf.Set("远端已更新\n")
	tab.invalidateCachedText()
	m.saveCodeTab(tab, false)
	wantGB, _ := codews.EncodeTextWithEncoding("远端已更新\r\n", codews.EncodingGB18030)
	if !bytes.Equal(rfp.files["prod:/srv/app/note.txt"], wantGB) {
		t.Fatalf("remote save corrupted GB18030 encoding: got %x want %x", rfp.files["prod:/srv/app/note.txt"], wantGB)
	}

	// 3. Remote external modification conflict guard (#3): external change blocks silent overwrite and pops Confirm.
	rfp.mu.Lock()
	rfp.files["prod:/srv/app/note.txt"], _ = codews.EncodeTextWithEncoding("其他人远端修改\r\n", codews.EncodingGB18030)
	rfp.mtimes["prod:/srv/app/note.txt"] = time.Now().UTC().Add(5 * time.Second)
	rfp.mu.Unlock()
	tab.EditBuf.Set("我的冲突编辑\n")
	tab.invalidateCachedText()
	prevConfirms := len(h.confirms)
	m.saveCodeTab(tab, false)
	if len(h.confirms) == prevConfirms {
		t.Fatalf("expected external modification conflict Confirm dialog for remote file")
	}
	decodedNow, _ := codews.DecodeBytesWithEncoding(rfp.files["prod:/srv/app/note.txt"], codews.EncodingGB18030)
	if !strings.Contains(decodedNow, "其他人远端修改") {
		t.Fatalf("remote file was overwritten despite external conflict: %q", decodedNow)
	}

	// 4. Remote file deleted externally -> local save also detects conflict instead of silently recreating (#3).
	rfp.mu.Lock()
	delete(rfp.files, "prod:/srv/app/note.txt")
	rfp.mu.Unlock()
	prevConfirms = len(h.confirms)
	m.saveCodeTab(tab, false)
	if len(h.confirms) == prevConfirms {
		t.Fatalf("expected conflict Confirm dialog when remote file was deleted externally")
	}
	if _, exists := rfp.files["prod:/srv/app/note.txt"]; exists {
		t.Fatalf("deleted remote file was silently recreated without confirmation")
	}

	// 5. Remote reload, encoding reopen, secondary split open, and remote PNG raster image preview (#20, #21).
	rfp.mu.Lock()
	rfp.files["prod:/srv/app/note.txt"] = wantGB
	rfp.mtimes["prod:/srv/app/note.txt"] = time.Now().UTC().Add(10 * time.Second)
	rfp.mu.Unlock()
	m.reloadCodeTabForce(tab)
	if !strings.Contains(tab.EditBuf.String(), "远端已更新") {
		t.Fatalf("remote reload failed: %q", tab.EditBuf.String())
	}
	m.OpenFileInSecondarySplit(noteURI)
	if !equalPath(m.codeWS.Data.SecondaryFilePath, noteURI) {
		t.Fatalf("OpenFileInSecondarySplit mangled ssh:// URI: %q", m.codeWS.Data.SecondaryFilePath)
	}
	imgURI := codews.BuildRemoteSSHURI("prod", "/srv/app/logo.png")
	m.openWorkspaceFile(imgURI)
	imgTab := m.activeCodeTab()
	if imgTab == nil || !imgTab.isImageFile() || imgTab.LoadErr != "" || imgTab.ImageSource == nil || imgTab.ImageWidth != 1 || imgTab.ImageHeight != 1 {
		t.Fatalf("remote PNG image failed to load via remote port: %+v", imgTab)
	}

	// 6. Unopened remote file Local History restore actually writes restored bytes back over remote port (#54),
	//    and unopened local GB18030 file restore preserves GB18030 + CRLF (#10).
	m.closeCodeTab(noteURI)
	m.flushLocalHistory(2 * time.Second)
	histEntries, err := m.ensureLocalHistoryStore().ListEntries(noteURI)
	if err != nil || len(histEntries) == 0 {
		t.Fatalf("expected local history entries for remote file, got %d err=%v", len(histEntries), err)
	}
	// Restore oldest ("远端GB18030内容") while noteURI is CLOSED.
	oldest := histEntries[len(histEntries)-1]
	if err := m.RestoreLocalHistoryVersion(noteURI, oldest.ID); err != nil {
		t.Fatalf("unopened remote history restore failed: %v", err)
	}
	restoredRemote, err := codews.DecodeBytesWithEncoding(rfp.files["prod:/srv/app/note.txt"], codews.EncodingGB18030)
	if err != nil || !strings.Contains(restoredRemote, "远端GB18030内容") {
		t.Fatalf("unopened remote restore did not persist GB18030 bytes to remote: %q err=%v", restoredRemote, err)
	}

	localGB := filepath.Join(t.TempDir(), "unopened_gb.txt")
	if _, _, err := codews.SaveTextFileAtomicWithEncodingInfo(localGB, "第一版中文\r\n", codews.EncodingGB18030); err != nil {
		t.Fatal(err)
	}
	entLocal, _, err := m.ensureLocalHistoryStore().RecordSnapshotWithMeta(localGB, "第一版中文\n", "before_save", codews.EncodingGB18030, "CRLF")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := codews.SaveTextFileAtomicWithEncodingInfo(localGB, "第二版中文\r\n", codews.EncodingGB18030); err != nil {
		t.Fatal(err)
	}
	if err := m.RestoreLocalHistoryVersion(localGB, entLocal.ID); err != nil {
		t.Fatalf("unopened local GB18030 history restore failed: %v", err)
	}
	rawLocal, _ := os.ReadFile(localGB)
	wantLocalGB, _ := codews.EncodeTextWithEncoding("第一版中文\r\n", codews.EncodingGB18030)
	if !bytes.Equal(rawLocal, wantLocalGB) {
		t.Fatalf("unopened local history restore corrupted encoding/EOL: got %x want %x", rawLocal, wantLocalGB)
	}
}

func TestTearOutLifecycleReloadBulkCloseRenameReadOnlyAndConflicts(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	aPath := filepath.Join(dir, "a.go")
	bPath := filepath.Join(dir, "b.go")
	cPath := filepath.Join(dir, "c.go")
	confPath := filepath.Join(dir, "conflict.go")
	_ = os.WriteFile(aPath, []byte("package main\nfunc A(){\nprintln(1)\n}\n"), 0o644)
	_ = os.WriteFile(bPath, []byte("package main\nfunc B(){\nprintln(2)\n}\n"), 0o644)
	_ = os.WriteFile(cPath, []byte("package main\nfunc C() {}\n"), 0o644)
	_ = os.WriteFile(confPath, []byte("package main\n<<<<<<< HEAD\nvar x = 1\n=======\nvar x = 2\n>>>>>>> incoming\n"), 0o644)

	m.openWorkspaceFile(aPath)
	tabA := m.activeCodeTab()
	m.openWorkspaceFile(bPath)
	tabB := m.activeCodeTab()
	m.openWorkspaceFile(confPath)
	tabConf := m.activeCodeTab()

	if err := m.TearOutEditorTab(aPath, false, false); err != nil {
		t.Fatal(err)
	}
	if err := m.TearOutEditorTab(confPath, false, false); err != nil {
		t.Fatal(err)
	}
	entryA := m.codeWS.EditorTearOuts[canonicalTabPathKey(aPath)]
	entryConf := m.codeWS.EditorTearOuts[canonicalTabPathKey(confPath)]

	// 1. Reload creates new EditBuf -> tear-out MUST rebind to the new buffer pointer (#8).
	_ = os.WriteFile(aPath, []byte("package main\nfunc   A(){\nprintln(99)\n}\n"), 0o644)
	m.reloadCodeTab(tabA)
	if entryA.State.Buffer != tabA.EditBuf {
		t.Fatalf("tear-out buffer pointer stale after reload")
	}

	// 2. Formatting tear-out tab A while main active tab is B MUST format A and leave B untouched (#11).
	m.activateCodeTab(bPath)
	origB := tabB.EditBuf.String()
	m.FormatCodeTab(entryA.Tab)
	if tabB.EditBuf.String() != origB {
		t.Fatalf("formatting tear-out A modified main active tab B")
	}

	// 3. Merge conflict resolution updates tear-out decorations (#65).
	if len(tabConf.MergeConflicts) != 1 {
		t.Fatalf("expected 1 merge conflict, got %d", len(tabConf.MergeConflicts))
	}
	if !m.ResolveTabMergeConflict(tabConf, 0, codews.MergeAcceptCurrent) {
		t.Fatalf("ResolveTabMergeConflict failed")
	}
	if len(entryConf.State.Blocks()) != 0 || len(entryConf.State.LineBackgrounds) != 0 {
		t.Fatalf("expected tear-out conflict decorations cleared after resolution, got blocks=%d bgs=%d",
			len(entryConf.State.Blocks()), len(entryConf.State.LineBackgrounds))
	}

	// 4. Read-only lock blocks FormatCodeTab, History restore, LSP workspace edit, and syncs tear-out (#27).
	m.activateCodeTab(aPath)
	m.ToggleActiveTabReadOnly()
	if !tabA.ReadOnly || !entryA.State.ReadOnly {
		t.Fatalf("read-only toggle failed to sync tear-out state")
	}
	beforeRO := tabA.EditBuf.String()
	m.FormatCodeTab(tabA)
	if tabA.EditBuf.String() != beforeRO {
		t.Fatalf("FormatCodeTab bypassed single-tab ReadOnly lock")
	}
	roClient, roCleanup := startMockLSPForUITest(t, dir, aPath)
	defer roCleanup()
	m.ensureLSPManager().InjectClientForTest("gopls", dir, roClient)
	_, errRO := m.planLSPEdit(m.captureLSPEditOrigin(roClient, nil), &lsp.WorkspaceEdit{
		Changes: map[string][]lsp.TextEdit{
			lsp.PathToURI(aPath): {{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 1}}, NewText: "X"}},
		},
	}, "test")
	if errRO == nil {
		t.Fatalf("LSP workspace edit bypassed single-tab ReadOnly lock")
	}
	m.ToggleActiveTabReadOnly() // unlock

	// 5. Rename rekeys tear-out window cleanly (#25).
	aRenamed := filepath.Join(dir, "a_renamed.go")
	_ = os.Rename(aPath, aRenamed)
	m.remapWorkspacePathsAfterRename(aPath, aRenamed, false)
	if _, oldStill := m.codeWS.EditorTearOuts[canonicalTabPathKey(aPath)]; oldStill {
		t.Fatalf("old tear-out map key lingered after rename")
	}
	if rekeyed := m.codeWS.EditorTearOuts[canonicalTabPathKey(aRenamed)]; rekeyed == nil || !equalPath(rekeyed.Path, aRenamed) {
		t.Fatalf("tear-out not rekeyed after rename: %+v", rekeyed)
	}

	// 6. Bulk close operations (close right / close saved / preview replace / close all) destroy associated tear-outs (#9).
	m.openWorkspaceFile(cPath)
	if err := m.TearOutEditorTab(cPath, false, false); err != nil {
		t.Fatal(err)
	}
	prevConfirms := len(h.confirms)
	m.closeCodeTabsToRight(aRenamed)
	// tabConf was modified during conflict resolution, so closeCodeTabsToRight prompts confirmation before closing.
	if len(h.confirms) > prevConfirms {
		h.confirms[len(h.confirms)-1].OnConfirm()
	}
	if _, leaked := m.codeWS.EditorTearOuts[canonicalTabPathKey(cPath)]; leaked {
		t.Fatalf("closeCodeTabsToRight leaked tear-out window for c.go")
	}
	m.closeAllCodeTabsForce()
	if len(m.codeWS.EditorTearOuts) != 0 {
		t.Fatalf("closeAllCodeTabsForce leaked %d tear-out windows", len(m.codeWS.EditorTearOuts))
	}

	// Preview tab replacement also cleans up its tear-out.
	p1 := filepath.Join(dir, "p1.go")
	p2 := filepath.Join(dir, "p2.go")
	_ = os.WriteFile(p1, []byte("package p1\n"), 0o644)
	_ = os.WriteFile(p2, []byte("package p2\n"), 0o644)
	m.openWorkspaceFilePreview(p1)
	if err := m.TearOutEditorTab(p1, false, false); err != nil {
		t.Fatal(err)
	}
	m.openWorkspaceFilePreview(p2)
	if _, leaked := m.codeWS.EditorTearOuts[canonicalTabPathKey(p1)]; leaked {
		t.Fatalf("preview tab replacement leaked tear-out window for p1.go")
	}
}

func TestRealSystemDropSplitSequenceMultiCLILineColAndChainedWorkspaceDrop(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	fileA := filepath.Join(dir, "alpha.go")
	fileB := filepath.Join(dir, "beta.go")
	_ = os.WriteFile(fileA, []byte("line1\nline2\nline3\n123456\n"), 0o644)
	_ = os.WriteFile(fileB, []byte("package beta\n"), 0o644)
	m.openWorkspaceFile(fileA)

	// 1. Real MyGo headless DragFiles -> DropFiles sequence onto the right 28% split zone (#12).
	pal := uikit.ObsidianDarkPalette()
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Box().Style(s.Width(1000), s.Height(600)).Children(func() {
			m.renderCodeWorkspaceEditorPane(pal)
		})
	}, 1000, 600, ui.TesterOptions{Dark: true})
	tt.Frame()
	rightSplitPt := ui.Point{X: 900, Y: 300} // inside rightmost 28% (720..1000)
	tt.DragFiles(rightSplitPt)
	tt.Frame()
	tt.DropFiles(rightSplitPt, fileB)
	tt.Frame()
	if !m.isSplitEditorActive() || !equalPath(m.codeWS.Data.SecondaryFilePath, fileB) {
		t.Fatalf("real system drop onto right 28%% zone did not open secondary split: mode=%q sec=%q",
			m.codeWS.Data.SplitEditorMode, m.codeWS.Data.SecondaryFilePath)
	}

	// 2. Multi-file CLI drop with per-item path:line:col opens all files and jumps to line 4 col 3 (#13).
	m2, _ := newTestCodeWSModule(t, false)
	m2.HandleEditorDroppedPaths([]string{fileA + ":4:3", fileB}, false)
	tabA := findOpenTab(m2, fileA)
	tabB := findOpenTab(m2, fileB)
	if tabA == nil || tabB == nil {
		t.Fatalf("multi-file path:line:col drop missed a file: tabA=%v tabB=%v", tabA != nil, tabB != nil)
	}
	wantOff := len("line1\nline2\nline3\n12")
	if tabA.State.Cursor() != wantOff {
		t.Fatalf("expected fileA cursor at line 4 col 3 (offset %d), got %d", wantOff, tabA.State.Cursor())
	}

	// 3. Combined .deck_ws.json + folder + file drop chains cleanly after workspace switch (#14).
	m3, _ := newTestCodeWSModule(t, false)
	wsFile := filepath.Join(dir, "combo.deck_ws.json")
	baseDir := filepath.Join(dir, "base")
	extraDir := filepath.Join(dir, "extra")
	_ = os.MkdirAll(baseDir, 0o755)
	_ = os.MkdirAll(extraDir, 0o755)
	if err := codews.SaveWorkspaceFileAtomic(wsFile, "Combo", []codews.WorkspaceFolder{{ID: "b1", Name: "base", Path: baseDir}}); err != nil {
		t.Fatal(err)
	}
	m3.HandleEditorDroppedPaths([]string{wsFile, extraDir, fileB}, false)
	hasExtra := false
	for _, f := range m3.codeWS.Data.Folders {
		if equalPath(f.Path, extraDir) {
			hasExtra = true
		}
	}
	if !hasExtra || findOpenTab(m3, fileB) == nil {
		t.Fatalf("combined .deck_ws.json + folder + file drop lost items: folders=%+v hasFileB=%v", m3.codeWS.Data.Folders, findOpenTab(m3, fileB) != nil)
	}

	// 4. Busy workspace switch refuses dropping folders with retry warning toast (#15).
	m.codeWS.Operation = &workspaceOperation{done: make(chan struct{})}
	prevToasts := len(h.toasts)
	m.HandleEditorDroppedPaths([]string{extraDir}, false)
	m.codeWS.Operation = nil
	if len(h.toasts) <= prevToasts {
		t.Fatalf("expected warning toast when dropping folders during active workspace switch")
	}
}

func TestLSPTransactionalRollbackVersionCheckDiagnosticsCodeActionsCompletionsAndExtensions(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	aPath := filepath.Join(dir, "a.go")
	bPath := filepath.Join(dir, "b.go")
	dirAsFile := filepath.Join(dir, "not_a_file")
	_ = os.MkdirAll(dirAsFile, 0o755)
	_ = os.WriteFile(aPath, []byte("package main\nvar emoji = \"a😀b\"\n"), 0o644)
	_ = os.WriteFile(bPath, []byte("package main\nvar other = 1\n"), 0o644)
	m.codeWS.Data.Folders = append(m.codeWS.Data.Folders, codews.WorkspaceFolder{ID: "f1", Name: "d", Path: dir})

	m.openWorkspaceFile(aPath)
	tabA := m.activeCodeTab()

	// 1. Version mismatch rejects workspace edit without modifying buffer (#6).
	client, clean := startMockLSPForUITest(t, dir, bPath)
	defer clean()
	m.ensureLSPManager().InjectClientForTest("gopls", dir, client)
	badSnap := m.captureLSPEditOrigin(client, nil)
	badRev := captureEditorRevision(tabA)
	badRev.version += 99
	badSnap.expected[canonicalTabPathKey(aPath)] = badRev
	origA := tabA.EditBuf.String()
	_, err := m.planLSPEdit(badSnap, &lsp.WorkspaceEdit{
		Changes: map[string][]lsp.TextEdit{
			lsp.PathToURI(aPath): {{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 7}}, NewText: "BROKEN"}},
		},
	}, "rename")
	if err == nil || tabA.EditBuf.String() != origA {
		t.Fatalf("expected stale buffer version edit rejected cleanly, got err=%v text=%q", err, tabA.EditBuf.String())
	}

	// 2. Transactional rollback: edit spanning open a.go + unopened b.go + unreadable directory MUST roll back a.go and b.go (#7).
	origB := "package main\nvar other = 1\n"
	err = nil
	m.dispatchLSPEdit(m.captureLSPEditOrigin(client, nil), &lsp.WorkspaceEdit{
		DocumentChanges: []json.RawMessage{
			mustRawLSPJSON(t, lsp.TextDocumentEdit{
				TextDocument: lsp.OptionalVersionedTextDocumentIdentifier{URI: lsp.PathToURI(aPath)},
				Edits:        []lsp.TextEdit{{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 7}}, NewText: "MODIFIED"}},
			}),
			mustRawLSPJSON(t, lsp.TextDocumentEdit{
				TextDocument: lsp.OptionalVersionedTextDocumentIdentifier{URI: lsp.PathToURI(bPath)},
				Edits:        []lsp.TextEdit{{Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 4}, End: lsp.Position{Line: 1, Character: 9}}, NewText: "renamed"}},
			}),
			mustRawLSPJSON(t, lsp.TextDocumentEdit{
				TextDocument: lsp.OptionalVersionedTextDocumentIdentifier{URI: lsp.PathToURI(dirAsFile)},
				Edits:        []lsp.TextEdit{{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 1}}, NewText: "fail"}},
			}),
		},
	}, "rename", func(_ int, e error) { err = e })
	m.codeWS.LSP.StopServer("gopls")
	if err == nil {
		t.Fatalf("expected multi-file edit targeting a directory to fail")
	}
	if tabA.EditBuf.String() != origA {
		t.Fatalf("open buffer a.go was NOT rolled back after multi-file edit failure: %q", tabA.EditBuf.String())
	}
	if rawB, _ := os.ReadFile(bPath); string(rawB) != origB {
		t.Fatalf("unopened disk file b.go was NOT rolled back after multi-file edit failure: %q", string(rawB))
	}

	// 3. Stale diagnostic version is dropped; empty [] LSP diagnostics clear stale errors (#37).
	tabA.LSPDocVersion = 5
	vOld := 3
	m.handleLSPPublishedDiagnostics(aPath, "gopls", &vOld, []lsp.Diagnostic{
		{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 5}}, Severity: lsp.SeverityError, Message: "stale error"},
	})
	if len(tabA.LSPDiags) != 0 {
		t.Fatalf("stale diagnostic version=3 was applied despite LSPDocVersion=5")
	}
	vCur := 5
	m.handleLSPPublishedDiagnostics(aPath, "gopls", &vCur, []lsp.Diagnostic{
		{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 5}}, Severity: lsp.SeverityError, Message: "current error"},
	})
	if len(tabA.LSPDiags) != 1 || !tabA.LSPDiagActive {
		t.Fatalf("expected current version diagnostic applied")
	}
	m.handleLSPPublishedDiagnostics(aPath, "gopls", &vCur, []lsp.Diagnostic{})
	if len(tabA.LSPDiags) != 0 || !tabA.LSPDiagActive {
		t.Fatalf("empty LSP diagnostic publish failed to clear old errors: len=%d active=%v", len(tabA.LSPDiags), tabA.LSPDiagActive)
	}

	// 4. Emoji UTF-16 jump accuracy: 'b' in `var emoji = "a😀b"` is UTF-16 col 16, rune col 16 (1-based) (#38).
	cands := m.lspLocationsToDefCandidates([]lsp.Location{
		{URI: lsp.PathToURI(aPath), Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 16}, End: lsp.Position{Line: 1, Character: 17}}},
	})
	if len(cands) != 1 || cands[0].Line != 2 || cands[0].Col != 16 {
		t.Fatalf("expected Emoji UTF-16 col 16 -> 1-based (line=2, runeCol=16), got %+v", cands)
	}

	// 5. Rename Busy guard silently ignores duplicate submission without sending a second LSP request (#39).
	pw := m.ensureCWSPower()
	pw.LSPRenameModal.Open = true
	pw.LSPRenameModal.TabPath = aPath
	pw.LSPRenameModal.OldName = "emoji"
	pw.LSPRenameModal.Busy = true
	// While Busy=true, ExecuteLSPRename returns early (nil) and leaves modal open/busy rather than hitting the LSP client.
	if err := m.ExecuteLSPRename("icon"); err != nil || !pw.LSPRenameModal.Open || !pw.LSPRenameModal.Busy {
		t.Fatalf("expected ExecuteLSPRename to short-circuit cleanly while Busy=true, got err=%v open=%v busy=%v",
			err, pw.LSPRenameModal.Open, pw.LSPRenameModal.Busy)
	}
	pw.LSPRenameModal.Busy = false
	// Once Busy=false, with no running LSP client it proceeds past the guard and reports LSP not running.
	if err := m.ExecuteLSPRename("icon"); err == nil {
		t.Fatalf("expected ExecuteLSPRename with Busy=false and no LSP client to reach client check and return error")
	}
	pw.LSPRenameModal.Open = false

	// 6. Completion post-accept fixup replaces full TextEdit.Range (no suffix residue) + applies AdditionalTextEdits (#35).
	beforeIns := "package main\nfunc main() { fmt.Prtln() }\n"
	tabA.EditBuf.Set(beforeIns)
	tabA.invalidateCachedText()
	// Simulate MyGo inserting "Println" over word prefix "Pr" before "tln", leaving "fmt.Printlntln()"
	prStart := strings.Index(beforeIns, "Prtln")
	tabACompletion := &pendingCompletionSet{
		BaseText:  beforeIns,
		ReqOffset: prStart + 2,
		Start:     prStart,
		Entries: []pendingCompletionEntry{
			{
				InsertText:   "Println",
				ReplaceStart: prStart,
				ReplaceEnd:   prStart + len("Prtln"),
				AdditionalEdits: []lsp.TextEdit{
					{Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 0}, End: lsp.Position{Line: 1, Character: 0}}, NewText: "import \"fmt\"\n"},
				},
			},
		},
	}
	tabA.EditBuf.Edit(editor.Edit{Start: prStart + 2, End: prStart + 2, Text: "i"})
	tabA.State.Select(prStart+3, prStart+3)
	if !tabACompletion.insert(tabA, tabA.State, tabACompletion.Entries[0]) {
		t.Fatal("completion failed after filtering in the middle of a word")
	}
	gotComp := tabA.EditBuf.String()
	if !strings.Contains(gotComp, `import "fmt"`) || !strings.Contains(gotComp, "fmt.Println()") || strings.Contains(gotComp, "Printlntln") {
		t.Fatalf("completion TextEdit.Range + AdditionalTextEdits fixup failed: %q", gotComp)
	}

	// 7. LSP Extensions modal: statusHash reactivity (#45), quote-aware splitShellArgs (#48), workspace symbol 60-hit cap (#86).
	s1 := []lsp.ServerStatus{{Spec: lsp.ServerSpec{ID: "gopls"}, Running: false, Source: lsp.SourceMissing}}
	s2 := []lsp.ServerStatus{{Spec: lsp.ServerSpec{ID: "gopls"}, Running: true, Source: lsp.SourceSystemPath}}
	if hashLSPServerStatuses(s1) == hashLSPServerStatuses(s2) {
		t.Fatalf("hashLSPServerStatuses failed to detect server state transition")
	}
	parsedArgs := splitShellArgs(`--stdio --config "C:/my dir/cfg.json" '--flag=a b'`)
	if len(parsedArgs) != 4 || parsedArgs[2] != "C:/my dir/cfg.json" || parsedArgs[3] != "--flag=a b" {
		t.Fatalf("splitShellArgs mangled quoted arguments: %#v", parsedArgs)
	}
	_ = h
}

func TestDesktopAsyncSaveVimWQSplitModesAutoSaveHistoryOrderEmmetEditorConfigZenAndRightSplit(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	dir := t.TempDir()

	// Enable REAL desktop async execution path (shouldRunWorkspaceIOAsync() == true)!
	uiQueue := make(chan func(), 128)
	m.uiUpdateHook = func(fn func()) {
		uiQueue <- fn
	}
	pumpUntil := func(cond func() bool) bool {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			for {
				select {
				case fn := <-uiQueue:
					fn()
				default:
					goto check
				}
			}
		check:
			if cond() {
				return true
			}
			time.Sleep(10 * time.Millisecond)
		}
		return cond()
	}

	// 1. Async Vim :wq closes tab ONLY after async save completes (#66).
	wqPath := filepath.Join(dir, "wq.go")
	_ = os.WriteFile(wqPath, []byte("package wq\n"), 0o644)
	m.openWorkspaceFile(wqPath)
	if !pumpUntil(func() bool {
		tab := findOpenTab(m, wqPath)
		return tab != nil && !tab.Loading && tab.EditBuf != nil
	}) {
		t.Fatal("timed out waiting for async file load")
	}
	wqTab := findOpenTab(m, wqPath)
	wqTab.EditBuf.Set("package wq\n// saved via async :wq\n")
	wqTab.invalidateCachedText()
	m.executeVimExCommand(wqTab, wqTab.State, codews.ParseVimExCommand("wq"))
	if !pumpUntil(func() bool { return findOpenTab(m, wqPath) == nil }) {
		t.Fatalf("async Vim :wq failed to close tab after save completion")
	}
	if raw, _ := os.ReadFile(wqPath); !strings.Contains(string(raw), "saved via async :wq") {
		t.Fatalf("async Vim :wq did not persist edits: %q", string(raw))
	}

	// 2. Vim :vs (side-by-side = "horizontal" pane layout) vs :sp (top/bottom = "vertical" pane layout), idempotent when already split (#67).
	spPath := filepath.Join(dir, "split.go")
	_ = os.WriteFile(spPath, []byte("package sp\nfunc F() {}\n"), 0o644)
	m.openWorkspaceFile(spPath)
	if !pumpUntil(func() bool {
		tab := findOpenTab(m, spPath)
		return tab != nil && !tab.Loading
	}) {
		t.Fatal("timed out loading split.go")
	}
	spTab := findOpenTab(m, spPath)
	m.executeVimExCommand(spTab, spTab.State, codews.ParseVimExCommand("vs"))
	if m.codeWS.Data.SplitEditorMode != "horizontal" {
		t.Fatalf(":vs expected side-by-side horizontal split, got %q", m.codeWS.Data.SplitEditorMode)
	}
	m.executeVimExCommand(spTab, spTab.State, codews.ParseVimExCommand("vs"))
	if m.codeWS.Data.SplitEditorMode != "horizontal" {
		t.Fatalf("repeated :vs should keep split open, got %q", m.codeWS.Data.SplitEditorMode)
	}
	m.executeVimExCommand(spTab, spTab.State, codews.ParseVimExCommand("sp"))
	if m.codeWS.Data.SplitEditorMode != "vertical" {
		t.Fatalf(":sp expected stacked vertical split, got %q", m.codeWS.Data.SplitEditorMode)
	}

	// 3. Right split focus: F8 (JumpToNextDiagnostic) and Alt+F2 (JumpToNextBookmark) move SecondaryState, NOT primary State (#76).
	m.EnsureSplitEditor("vertical")
	secState := m.ensureTabSecondaryState(spTab)
	spTab.EditBuf.Set("line1\nline2\nline3\nline4\n")
	spTab.invalidateCachedText()
	spTab.State.Select(0, 0)
	secState.Select(0, 0)
	spTab.Diagnostics = []codews.DiagnosticItem{{Line: 3, Col: 1, Severity: codews.DiagnosticError, Message: "err"}}
	m.codeWS.Data.SecondaryFilePath = spPath
	m.codeWS.FocusedSplitPane = 1
	if !m.JumpToNextDiagnostic(1) {
		t.Fatal("JumpToNextDiagnostic in secondary split returned false")
	}
	if secState.Cursor() == 0 || spTab.State.Cursor() != 0 {
		t.Fatalf("right-split JumpToNextDiagnostic moved wrong pane: primary=%d secondary=%d", spTab.State.Cursor(), secState.Cursor())
	}
	m.ToggleBookmarkAtLine(spPath, 4)
	secState.Select(0, 0)
	if !m.JumpToNextBookmark(1) {
		t.Fatal("JumpToNextBookmark in secondary split returned false")
	}
	if secState.Cursor() == 0 || spTab.State.Cursor() != 0 {
		t.Fatalf("right-split JumpToNextBookmark moved wrong pane: primary=%d secondary=%d", spTab.State.Cursor(), secState.Cursor())
	}
	m.codeWS.FocusedSplitPane = 0

	// 4. Auto-save skips untitled tabs cleanly without popping Save dialog (#26).
	uTab := m.NewUntitledCodeTab()
	uTab.EditBuf.Set("scratch")
	uTab.invalidateCachedText()
	m.SetAutoSaveMode("onFocusChange")
	m.maybeAutoSaveTabOnFocusLoss(uTab)
	if !uTab.Untitled || !uTab.modified() {
		t.Fatalf("auto-save should skip untitled tab cleanly")
	}

	// 5. FIFO Local History ordering + forceOverwrite captures actual external disk content (including empty file) (#49, #50, #51).
	histPath := filepath.Join(dir, "hist.txt")
	_ = os.WriteFile(histPath, []byte(""), 0o644) // empty original file!
	m.openWorkspaceFile(histPath)
	if !pumpUntil(func() bool {
		tab := findOpenTab(m, histPath)
		return tab != nil && !tab.Loading
	}) {
		t.Fatal("timed out loading hist.txt")
	}
	hTab := findOpenTab(m, histPath)
	// Simulate external modification before forceOverwrite save
	_ = os.WriteFile(histPath, []byte("EXTERNAL_DISK_VALUE\n"), 0o644)
	hTab.EditBuf.Set("LOCAL_OVERWRITE_VALUE\n")
	hTab.invalidateCachedText()
	m.saveCodeTab(hTab, true)
	if !pumpUntil(func() bool { return !hTab.Saving && !hTab.modified() }) {
		t.Fatal("timed out waiting for async forceOverwrite save")
	}
	m.flushLocalHistory(3 * time.Second)
	ents, err := m.ensureLocalHistoryStore().ListEntries(histPath)
	if err != nil || len(ents) < 2 {
		t.Fatalf("expected >=2 ordered history entries (save + before_save), got %d err=%v", len(ents), err)
	}
	newestBody, _ := m.ensureLocalHistoryStore().ReadSnapshot(histPath, ents[0].ID)
	prevBody, _ := m.ensureLocalHistoryStore().ReadSnapshot(histPath, ents[1].ID)
	if !strings.Contains(newestBody, "LOCAL_OVERWRITE_VALUE") || !strings.Contains(prevBody, "EXTERNAL_DISK_VALUE") {
		t.Fatalf("history order or external capture wrong: newest=%q prev=%q", newestBody, prevBody)
	}

	// Switch back to sync hook for remaining deterministic UI tests
	m.uiUpdateHook = nil

	// 6. Emmet completion menu replaces entire `div.hero` without leaving `div.` residue (#71).
	htmlPath := filepath.Join(dir, "emmet.html")
	_ = os.WriteFile(htmlPath, []byte("div.hero"), 0o644)
	m.openWorkspaceFile(htmlPath)
	htmlTab := m.activeCodeTab()
	comps, meta := m.buildSnippetAndEmmetCompletionsWithMeta(htmlTab, "div.hero", editor.CompletionRequest{Prefix: "hero", Offset: len("div.hero")}, len("div."))
	if len(comps) == 0 || len(meta) == 0 || meta[0].ReplaceStart != 0 {
		t.Fatalf("expected Emmet completion metadata covering full expression [0..8], got comps=%+v meta=%+v", comps, meta)
	}
	htmlTabCompletion := &pendingCompletionSet{
		BaseText:  "div.hero",
		ReqOffset: len("div.hero"),
		Start:     len("div."),
		Entries:   meta,
	}
	htmlTab.State.Select(len("div.hero"), len("div.hero"))
	if !htmlTabCompletion.insert(htmlTab, htmlTab.State, meta[0]) {
		t.Fatal("Emmet completion failed")
	}
	if strings.Contains(htmlTab.EditBuf.String(), "div.<") || !strings.Contains(htmlTab.EditBuf.String(), `<div class="hero">`) {
		t.Fatalf("Emmet completion left prefix residue: %q", htmlTab.EditBuf.String())
	}

	// 7. EditorConfig applies EOL/charset on save for existing files, and disabling restores original indent (#72, #73).
	ecDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(ecDir, ".editorconfig"), []byte("root = true\n[*.txt]\nindent_style = space\nindent_size = 2\nend_of_line = crlf\ncharset = latin1\n"), 0o644)
	ecFile := filepath.Join(ecDir, "existing.txt")
	_ = os.WriteFile(ecFile, []byte("café\nline2\n"), 0o644)
	m.openWorkspaceFile(ecFile)
	ecTab := m.activeCodeTab()
	if ecTab.State.TabSize != 2 || ecTab.State.Indent != editor.IndentSpaces {
		t.Fatalf("EditorConfig indent not applied: tabSize=%d indent=%v", ecTab.State.TabSize, ecTab.State.Indent)
	}
	ecTab.EditBuf.Set("café\nline2\nline3\n")
	ecTab.invalidateCachedText()
	m.saveCodeTab(ecTab, false)
	rawEC, _ := os.ReadFile(ecFile)
	wantEC, _ := codews.EncodeTextWithEncoding("café\r\nline2\r\nline3\r\n", codews.EncodingISO88591)
	if !bytes.Equal(rawEC, wantEC) {
		t.Fatalf("EditorConfig EOL/charset not applied on save for existing file: got %x want %x", rawEC, wantEC)
	}
	m.ToggleEditorConfigEnabled()
	if ecTab.State.TabSize == 2 && ecTab.DefaultTabSize != 2 {
		t.Fatalf("disabling EditorConfig did not restore original TabSize (%d)", ecTab.DefaultTabSize)
	}
	m.ToggleEditorConfigEnabled()

	// 8. Ctrl+T workspace symbol search keeps `#` prefix on first typed characters (#75).
	m.OpenWorkspaceSymbolsModal()
	pal := uikit.ObsidianDarkPalette()
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Box().Style(s.Width(1000), s.Height(700)).Children(func() {
			m.renderQuickOpenModal(pal)
		})
	}, 1000, 700, ui.TesterOptions{Dark: true})
	tt.Frame()
	tt.Type("Foo")
	tt.Frame()
	if !strings.HasPrefix(m.codeWS.QuickOpen.Query, "#") {
		t.Fatalf("Ctrl+T QuickOpen overwrote leading '#' on first input: query=%q", m.codeWS.QuickOpen.Query)
	}
	m.codeWS.QuickOpen.Open = false

	// 9. Zen mode persists previous layout & sidebar state across restart (#77).
	m.codeWS.Data.LayoutMode = codews.LayoutSplitH
	h.cfg.SidebarCollapsed = false
	m.ToggleZenMode()
	savedState := m.snapshotCodeWorkspaceForSave()
	if !savedState.ZenModeActive || savedState.ZenPrevLayout != codews.LayoutSplitH || savedState.ZenPrevSidebarCollapsed {
		t.Fatalf("Zen mode state not snapshotted for persistence: %+v", savedState)
	}
	mRestart, hRestart := newTestCodeWSModule(t, false)
	mRestart.codeWS.Data = savedState
	mRestart.codeWS.zenModeActive = savedState.ZenModeActive
	mRestart.codeWS.zenPrevLayout = savedState.ZenPrevLayout
	mRestart.codeWS.zenPrevSidebarCollapsed = savedState.ZenPrevSidebarCollapsed
	hRestart.cfg.SidebarCollapsed = true
	mRestart.ToggleZenMode()
	if mRestart.codeWS.Data.LayoutMode != codews.LayoutSplitH || hRestart.cfg.SidebarCollapsed {
		t.Fatalf("Zen mode failed to restore previous layout after restart: layout=%q collapsed=%v",
			mRestart.codeWS.Data.LayoutMode, hRestart.cfg.SidebarCollapsed)
	}
}

func TestAsyncSaveAsRaceDirtyBackupContentHistoryFailureReadOnlyAndBakGuard(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	dir := t.TempDir()

	// 1. Desktop async Save As: target tab B starts clean, gets edited WHILE disk write is in flight ->
	//    finishSaveCodeTabAs MUST NOT silently discard B or its new unsaved edits (#3).
	aPath := filepath.Join(dir, "a_async.go")
	bPath := filepath.Join(dir, "b_async.go")
	_ = os.WriteFile(aPath, []byte("package a\n"), 0o644)
	_ = os.WriteFile(bPath, []byte("package b\n"), 0o644)
	m.openWorkspaceFile(aPath)
	tabA := findOpenTab(m, aPath)
	m.openWorkspaceFile(bPath)
	tabB := findOpenTab(m, bPath)

	uiQueue := make(chan func(), 64)
	m.uiUpdateHook = func(fn func()) { uiQueue <- fn }
	if err := m.saveCodeTabAsAsync(tabA, bPath, false); err != nil {
		t.Fatalf("saveCodeTabAsAsync failed to start: %v", err)
	}
	// Simulate user editing clean tab B while A's Save As is writing to disk!
	tabB.EditBuf.Set("package b // NEW_EDIT_DURING_SAVE_AS\n")
	tabB.invalidateCachedText()

	deadline := time.Now().Add(3 * time.Second)
	for tabA.Saving && time.Now().Before(deadline) {
		select {
		case fn := <-uiQueue:
			fn()
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	m.uiUpdateHook = nil
	if findOpenTab(m, bPath) != tabB || !strings.Contains(tabB.EditBuf.String(), "NEW_EDIT_DURING_SAVE_AS") {
		t.Fatalf("async Save As discarded tab B's concurrent unsaved edits! tab=%v", findOpenTab(m, bPath))
	}

	// 2. Confirmed overwrite of dirty tab B MUST actually store B's unsaved draft body in Local History (#2/#4).
	cPath := filepath.Join(dir, "c_src.go")
	dPath := filepath.Join(dir, "d_dst.go")
	_ = os.WriteFile(cPath, []byte("package c\n"), 0o644)
	_ = os.WriteFile(dPath, []byte("package d_orig\n"), 0o644)
	m.openWorkspaceFile(cPath)
	tabC := findOpenTab(m, cPath)
	m.openWorkspaceFile(dPath)
	tabD := findOpenTab(m, dPath)
	tabD.EditBuf.Set("package d // UNSAVED_DRAFT_BODY_MUST_SURVIVE\n")
	tabD.invalidateCachedText()

	if err := m.SaveCodeTabAsToPathOpts(tabC, dPath, true); err != nil {
		t.Fatalf("confirmed Save As failed: %v", err)
	}
	m.flushLocalHistory(2 * time.Second)
	ents, err := m.ensureLocalHistoryStore().ListEntries(dPath)
	if err != nil || len(ents) == 0 {
		t.Fatalf("missing history entries for d_dst.go: %v", err)
	}
	foundDraftBody := false
	for _, ent := range ents {
		if body, rerr := m.ensureLocalHistoryStore().ReadSnapshot(dPath, ent.ID); rerr == nil && strings.Contains(body, "UNSAVED_DRAFT_BODY_MUST_SURVIVE") {
			foundDraftBody = true
			break
		}
	}
	if !foundDraftBody {
		t.Fatalf("confirmed Save As did NOT persist target tab's actual unsaved draft content in Local History")
	}

	// 3. When history backup FAILS (corrupt index.json), confirmed Save As over dirty tab MUST abort and preserve the dirty tab (#4).
	ePath := filepath.Join(dir, "e_src.go")
	fPath := filepath.Join(dir, "f_corrupt_hist.go")
	_ = os.WriteFile(ePath, []byte("package e\n"), 0o644)
	_ = os.WriteFile(fPath, []byte("package f\n"), 0o644)
	m.openWorkspaceFile(ePath)
	tabE := findOpenTab(m, ePath)
	m.openWorkspaceFile(fPath)
	tabF := findOpenTab(m, fPath)
	tabF.EditBuf.Set("package f // DO_NOT_LOSE_WHEN_HIST_FAILS\n")
	tabF.invalidateCachedText()
	// Seed and then corrupt fPath's history index.json
	_, _, _ = m.ensureLocalHistoryStore().RecordSnapshot(fPath, "seed", "save")
	histRoot := m.ensureLocalHistoryStore().RootDir
	_ = filepath.Walk(histRoot, func(p string, info os.FileInfo, werr error) error {
		if werr == nil && !info.IsDir() && info.Name() == "index.json" {
			if raw, _ := os.ReadFile(p); strings.Contains(string(raw), "f_corrupt_hist.go") {
				_ = os.WriteFile(p, []byte("{corrupt"), 0o644)
			}
		}
		return nil
	})
	if err := m.SaveCodeTabAsToPathOpts(tabE, fPath, true); err == nil {
		t.Fatalf("expected Save As over dirty tab to fail when Local History backup fails")
	}
	if findOpenTab(m, fPath) != tabF || !strings.Contains(tabF.EditBuf.String(), "DO_NOT_LOSE_WHEN_HIST_FAILS") {
		t.Fatalf("dirty tab F was deleted despite Local History backup failure")
	}

	// 4. Single-tab ReadOnly lock cannot be bypassed by Save As to original path (#26).
	roPath := filepath.Join(dir, "locked.go")
	_ = os.WriteFile(roPath, []byte("package locked\n"), 0o644)
	m.openWorkspaceFile(roPath)
	roTab := findOpenTab(m, roPath)
	roTab.ReadOnly = true
	if err := m.SaveCodeTabAsToPath(roTab, roPath); err == nil {
		t.Fatalf("expected SaveCodeTabAsToPath to refuse overwriting same path while tab.ReadOnly=true")
	}

	// 5. Truncated large file preview whose path is `big.log.bak` cannot be exported to `big.log` (would clobber big.log.bak via AtomicWriteFile .bak, #27).
	bakBigPath := filepath.Join(dir, "big.log.bak")
	bigBody := strings.Repeat("0123456789abcdef0123456789abcdef\n", 70000)
	_ = os.WriteFile(bakBigPath, []byte(bigBody), 0o644)
	m.openWorkspaceFile(bakBigPath)
	bakTab := findOpenTab(m, bakBigPath)
	m.OpenLargeFilePreviewSlice(bakTab, false)
	if err := m.SaveCodeTabAsToPath(bakTab, filepath.Join(dir, "big.log")); err == nil {
		t.Fatalf("expected truncated preview of big.log.bak to reject Save As to big.log (.bak clobber guard)")
	}
}

func TestRemoteSSHCompactFoldersNilMapSafetyExpandedDirsAndAllowChangeGuard(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	m.codeWS.Data.DisableCompactFolders = false

	// 1. MountRemoteSSHFolder obeys allowWorkspaceChange() during busy workspace operations (#25).
	m.codeWS.Operation = &workspaceOperation{done: make(chan struct{})}
	if err := m.MountRemoteSSHFolder("prod", "/srv/app", "Prod"); err == nil {
		t.Fatalf("expected MountRemoteSSHFolder to fail while workspace operation is busy")
	}
	if len(m.codeWS.Data.Folders) != 0 {
		t.Fatalf("MountRemoteSSHFolder mutated Folders despite busy operation")
	}
	m.codeWS.Operation = nil

	if err := m.MountRemoteSSHFolder("prod", "/srv/app", "Prod"); err != nil {
		t.Fatalf("MountRemoteSSHFolder failed: %v", err)
	}
	folder := m.codeWS.Data.Folders[0]
	rootURI := folder.Path
	srcURI := codews.JoinRemoteSSHURI(rootURI, "src")
	mainURI := codews.JoinRemoteSSHURI(srcURI, "main")
	javaURI := codews.JoinRemoteSSHURI(mainURI, "java")

	// 2. Populate nested single-child remote directories (clearing the mount-time offline DirError) -> Compact Folders merges src/main/java without nil map panic (#2).
	delete(m.codeWS.DirErrors, rootURI)
	m.codeWS.DirCache[rootURI] = []codews.DirEntry{{Name: "src", Path: srcURI, IsDir: true}}
	m.codeWS.DirCache[srcURI] = []codews.DirEntry{{Name: "main", Path: mainURI, IsDir: true}}
	m.codeWS.DirCache[mainURI] = []codews.DirEntry{{Name: "java", Path: javaURI, IsDir: true}}
	m.codeWS.DirCache[javaURI] = []codews.DirEntry{{Name: "App.java", Path: codews.JoinRemoteSSHURI(javaURI, "App.java"), IsDir: false}}
	m.codeWS.TreeRevision++

	// 3. Expanding remote subdirs preserves exact ssh:// URI in ExpandedDirs (#23).
	m.setWorkspaceDirExpandedState(folder.ID, rootURI, srcURI, true)
	m.setWorkspaceDirExpandedState(folder.ID, rootURI, mainURI, true)
	m.setWorkspaceDirExpandedState(folder.ID, rootURI, javaURI, true)
	if !m.isWorkspaceDirExpanded(folder.ID, rootURI, srcURI) || !m.isWorkspaceDirExpanded(folder.ID, rootURI, mainURI) {
		t.Fatalf("remote SSH ExpandedDirs did not preserve ssh:// keys: %+v", m.codeWS.Data.ExpandedDirs)
	}

	rows, _ := m.ensureSidebarTreeRows(m.sortedCodeFolders(), nil, nil)
	foundCompact := false
	foundLeafFile := false
	for _, r := range rows {
		if r.Kind == sidebarRowDir && r.Entry.Name == "src/main/java" {
			foundCompact = true
		}
		if r.Kind == sidebarRowFile && r.Entry.Name == "App.java" {
			foundLeafFile = true
		}
	}
	if !foundCompact || !foundLeafFile {
		t.Fatalf("expected compacted remote SSH folder row 'src/main/java' + leaf 'App.java', got rows=%+v", rows)
	}
	if _, watched := m.codeWS.treeRowsCache.watchDirs[rootURI]; watched {
		t.Fatalf("remote SSH root must never be registered in local watchDirs")
	}
}

func TestLSPRealDiskWriteRollbackExternalGuardAsyncVersionApplyEditScopeAndRestart(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	outsideDir := t.TempDir()
	f1 := filepath.Join(dir, "f1.go")
	f2 := filepath.Join(dir, "f2.go")
	openPath := filepath.Join(dir, "open.go")
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	_ = os.WriteFile(f1, []byte("package p\nvar A = 1\n"), 0o644)
	_ = os.WriteFile(f2, []byte("package p\nvar B = 2\n"), 0o644)
	_ = os.WriteFile(openPath, []byte("package p\nfunc Foo() {}\n"), 0o644)
	_ = os.WriteFile(outsideFile, []byte("DO_NOT_TOUCH"), 0o644)
	m.codeWS.Data.Folders = append(m.codeWS.Data.Folders, codews.WorkspaceFolder{ID: "f", Name: "p", Path: dir})

	cli, cleanCli := startMockLSPForUITest(t, dir, f1)
	defer cleanCli()
	mgr := m.ensureLSPManager()
	mgr.InjectClientForTest("gopls", dir, cli)
	origin := m.captureLSPEditOrigin(cli, nil)
	twoDiskEdit := &lsp.WorkspaceEdit{
		DocumentChanges: []json.RawMessage{
			mustRawLSPJSON(t, lsp.TextDocumentEdit{
				TextDocument: lsp.OptionalVersionedTextDocumentIdentifier{URI: lsp.PathToURI(f1)},
				Edits:        []lsp.TextEdit{{Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 4}, End: lsp.Position{Line: 1, Character: 5}}, NewText: "A2"}},
			}),
			mustRawLSPJSON(t, lsp.TextDocumentEdit{
				TextDocument: lsp.OptionalVersionedTextDocumentIdentifier{URI: lsp.PathToURI(f2)},
				Edits:        []lsp.TextEdit{{Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 4}, End: lsp.Position{Line: 1, Character: 5}}, NewText: "B2"}},
			}),
		},
	}

	// 1. REAL write-phase rollback: f1 ACTUALLY commits to disk, then f2 write fails -> f1 MUST be rolled back (#7).
	f1Written := false
	m.codeWS.lspWriteDiskFileFn = func(p string, data []byte, perm os.FileMode) error {
		if equalPath(p, f2) {
			return fmt.Errorf("simulated disk I/O error on f2")
		}
		if equalPath(p, f1) && !f1Written {
			f1Written = true
		}
		return appcfg.AtomicWriteFile(p, data, perm)
	}
	var writeErr error
	m.dispatchLSPEdit(origin, twoDiskEdit, "rename", func(_ int, err error) { writeErr = err })
	if writeErr == nil {
		t.Fatalf("expected f2 write error")
	}
	if !f1Written {
		t.Fatalf("test setup error: f1 never actually reached write phase")
	}
	if raw1, _ := os.ReadFile(f1); string(raw1) != "package p\nvar A = 1\n" {
		t.Fatalf("f1 was NOT rolled back after f2 write failure: %q", string(raw1))
	}

	// 2. Rollback safety against concurrent external writes (#8): if an external process modifies f1 after f1 commits
	//    and before f2 fails, rollback MUST skip overwriting f1 and report the skip in the error!
	m.codeWS.lspWriteDiskFileFn = func(p string, data []byte, perm os.FileMode) error {
		if equalPath(p, f2) {
			// External program modifies f1 before f2 fails!
			_ = os.WriteFile(f1, []byte("EXTERNAL_CONCURRENT_WRITE\n"), 0o644)
			return fmt.Errorf("simulated f2 failure")
		}
		return appcfg.AtomicWriteFile(p, data, perm)
	}
	var errExt error
	m.dispatchLSPEdit(origin, twoDiskEdit, "rename", func(_ int, err error) { errExt = err })
	m.codeWS.lspWriteDiskFileFn = nil
	if errExt == nil || !strings.Contains(errExt.Error(), "rollback skipped") {
		t.Fatalf("expected rollback error to report skipped externally modified file, got %v", errExt)
	}
	if raw1, _ := os.ReadFile(f1); string(raw1) != "EXTERNAL_CONCURRENT_WRITE\n" {
		t.Fatalf("rollback clobbered external concurrent write: %q", string(raw1))
	}
	_ = os.WriteFile(f1, []byte("package p\nvar A = 1\n"), 0o644)

	// 3. Desktop async mixed open+unopened LSP edit preserves *int Version AND rolls back disk if open tab closes in flight (#6/#7).
	m.openWorkspaceFile(openPath)
	openTab := findOpenTab(m, openPath)
	_ = cli.EnsureOpen(lsp.PathToURI(openPath), "go", openTab.EditBuf.String())
	_ = cli.DidChange(lsp.PathToURI(openPath), "go", openTab.EditBuf.String()+"// v2\n")
	openTab.EditBuf.Set(openTab.EditBuf.String() + "// v2\n")
	openTab.invalidateCachedText()

	uiQueue := make(chan func(), 64)
	m.uiUpdateHook = func(fn func()) { uiQueue <- fn }
	staleVer := 1 // server is already at version 2!
	mixedStale := &lsp.WorkspaceEdit{
		DocumentChanges: []json.RawMessage{
			mustRawLSPJSON(t, lsp.TextDocumentEdit{
				TextDocument: lsp.OptionalVersionedTextDocumentIdentifier{URI: lsp.PathToURI(openPath), Version: &staleVer},
				Edits:        []lsp.TextEdit{{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 7}}, NewText: "BAD"}},
			}),
			mustRawLSPJSON(t, lsp.TextDocumentEdit{
				TextDocument: lsp.OptionalVersionedTextDocumentIdentifier{URI: lsp.PathToURI(f1)},
				Edits:        []lsp.TextEdit{{Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 4}, End: lsp.Position{Line: 1, Character: 5}}, NewText: "A_STALE"}},
			}),
		},
	}
	var doneErr error
	doneCalled := false
	m.dispatchLSPEdit(m.captureLSPEditOrigin(cli, nil), mixedStale, "rename", func(_ int, err error) {
		doneErr = err
		doneCalled = true
	})
	if !doneCalled || doneErr == nil || !strings.Contains(doneErr.Error(), "stale LSP document version") {
		t.Fatalf("desktop async mixed edit dropped *int Version check: called=%v err=%v", doneCalled, doneErr)
	}
	if raw1, _ := os.ReadFile(f1); string(raw1) != "package p\nvar A = 1\n" {
		t.Fatalf("f1 modified despite stale open tab version: %q", string(raw1))
	}

	// Now test tab closing while disk commit runs in background -> disk file MUST roll back BEFORE onDone fires (#7/#8).
	writeHit := make(chan struct{})
	releaseWrite := make(chan struct{})
	m.codeWS.lspWriteDiskFileFn = func(p string, data []byte, perm os.FileMode) error {
		if equalPath(p, f1) && bytes.Contains(data, []byte("A_CLOSE_TEST")) {
			close(writeHit)
			<-releaseWrite
		}
		return appcfg.AtomicWriteFile(p, data, perm)
	}
	curVer := 2
	mixedClose := &lsp.WorkspaceEdit{
		DocumentChanges: []json.RawMessage{
			mustRawLSPJSON(t, lsp.TextDocumentEdit{
				TextDocument: lsp.OptionalVersionedTextDocumentIdentifier{URI: lsp.PathToURI(openPath), Version: &curVer},
				Edits:        []lsp.TextEdit{{Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 5}, End: lsp.Position{Line: 1, Character: 8}}, NewText: "Bar"}},
			}),
			mustRawLSPJSON(t, lsp.TextDocumentEdit{
				TextDocument: lsp.OptionalVersionedTextDocumentIdentifier{URI: lsp.PathToURI(f1)},
				Edits:        []lsp.TextEdit{{Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 4}, End: lsp.Position{Line: 1, Character: 5}}, NewText: "A_CLOSE_TEST"}},
			}),
		},
	}
	var closeOutcomeErr error
	var closeDone atomic.Bool
	var diskAtCallback string
	m.dispatchLSPEdit(m.captureLSPEditOrigin(cli, nil), mixedClose, "rename", func(_ int, err error) {
		closeOutcomeErr = err
		rawNow, _ := os.ReadFile(f1)
		diskAtCallback = string(rawNow)
		closeDone.Store(true)
	})
	select {
	case <-writeHit:
	case <-time.After(4 * time.Second):
		close(releaseWrite)
		t.Fatalf("write stage not reached: %v", closeOutcomeErr)
	}
	// Close open.go on UI thread while f1 write is in flight!
	m.closeCodeTabForce(openPath)
	close(releaseWrite)
	deadline := time.Now().Add(3 * time.Second)
	for !closeDone.Load() && time.Now().Before(deadline) {
		select {
		case fn := <-uiQueue:
			fn()
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	m.codeWS.lspWriteDiskFileFn = nil
	m.uiUpdateHook = nil
	if !closeDone.Load() || closeOutcomeErr == nil {
		t.Fatalf("expected async edit to fail when open tab closed in flight: done=%v err=%v", closeDone.Load(), closeOutcomeErr)
	}
	if diskAtCallback != "package p\nvar A = 1\n" {
		t.Fatalf("onDone fired before rollback completed (or rollback failed): diskAtCallback=%q", diskAtCallback)
	}

	// 4. workspace/applyEdit scope security (#9): rejects out-of-project paths & non-file URIs.
	if _, err := m.planLSPEdit(m.captureLSPEditOrigin(cli, nil), &lsp.WorkspaceEdit{
		Changes: map[string][]lsp.TextEdit{
			lsp.PathToURI(outsideFile): {{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 1}}, NewText: "X"}},
		},
	}, "code_action"); err == nil {
		t.Fatalf("planLSPEdit allowed editing file outside project root")
	}
	if _, err := m.planLSPEdit(m.captureLSPEditOrigin(cli, nil), &lsp.WorkspaceEdit{
		Changes: map[string][]lsp.TextEdit{
			outsideFile: {{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 1}}, NewText: "X"}},
		},
	}, "code_action"); err == nil {
		t.Fatalf("planLSPEdit allowed raw non-file:// path string")
	}
	if rawOut, _ := os.ReadFile(outsideFile); string(rawOut) != "DO_NOT_TOUCH" {
		t.Fatalf("outside file was touched")
	}

	// 5. Server restart resets LSPDocVersion so new server's v1 diagnostics are NOT dropped (#31).
	m.openWorkspaceFile(openPath)
	openTab = findOpenTab(m, openPath)
	openTab.ActiveLSPID = "gopls"
	openTab.LSPDocVersion = 100
	mgr.StopServer("gopls")
	if openTab.LSPDocVersion != 0 {
		t.Fatalf("StopServer did not reset tab.LSPDocVersion (got %d)", openTab.LSPDocVersion)
	}
	v1 := 1
	m.handleLSPPublishedDiagnostics(openPath, "gopls", &v1, []lsp.Diagnostic{
		{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 5}}, Severity: lsp.SeverityError, Message: "fresh after restart"},
	})
	if len(openTab.LSPDiags) != 1 || openTab.LSPDiags[0].Message != "fresh after restart" {
		t.Fatalf("v1 diagnostic after LSP restart was dropped: %+v", openTab.LSPDiags)
	}

	// 6. F2 Rename validates ExpectedBufVers captured at modal open (catches tear-out edit during rename prompt, #32).
	cli2, cleanCli2 := startMockLSPForUITest(t, dir, f1)
	defer cleanCli2()
	mgr.InjectClientForTest("gopls", dir, cli2)
	openTab.State.Select(len("package p\nfunc F"), len("package p\nfunc F"))
	m.OpenLSPRenameModalForTab(openTab, openTab.State)
	// Edit buffer while rename modal is open (simulating tear-out window edit).
	openTab.EditBuf.Set("package p\n// edited in tear-out\nfunc Foo() {}\n")
	openTab.invalidateCachedText()
	if err := m.ExecuteLSPRename("Baz"); err == nil || !strings.Contains(err.Error(), "changed since rename started") {
		t.Fatalf("ExecuteLSPRename failed to honor ExpectedBufVers captured at F2 open: err=%v", err)
	}

	// 7. overlappingLSPDiagnostics strictly checks column range overlap on the same line (#35).
	sameLineDiags := []lsp.Diagnostic{
		{Range: lsp.Range{Start: lsp.Position{Line: 2, Character: 0}, End: lsp.Position{Line: 2, Character: 4}}, Message: "left_err"},
		{Range: lsp.Range{Start: lsp.Position{Line: 2, Character: 20}, End: lsp.Position{Line: 2, Character: 25}}, Message: "right_err"},
	}
	ov := overlappingLSPDiagnostics(sameLineDiags, lsp.Range{Start: lsp.Position{Line: 2, Character: 22}, End: lsp.Position{Line: 2, Character: 22}})
	if len(ov) != 1 || ov[0].Message != "right_err" {
		t.Fatalf("overlappingLSPDiagnostics degenerated to whole-line match: %+v", ov)
	}
}

func TestTearOutRealResponsiveWatchAutoSaveDelayedSplitDropCompletionsAndExtensions(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	aPath := filepath.Join(dir, "tear_a.go")
	bPath := filepath.Join(dir, "main_b.go")
	_ = os.WriteFile(aPath, []byte("package a\nfunc A() {}\n"), 0o644)
	_ = os.WriteFile(bPath, []byte("package b\nfunc B() {}\n"), 0o644)

	m.openWorkspaceFile(aPath)
	tabA := findOpenTab(m, aPath)
	m.openWorkspaceFile(bPath) // main window now shows B, NOT A!
	if err := m.TearOutEditorTab(aPath, false, false); err != nil {
		t.Fatal(err)
	}
	entryA := m.codeWS.EditorTearOuts[canonicalTabPathKey(aPath)]

	// 1. REAL headless render of tear-out window: editing inside tear-out fires State.Version() watch + focus-loss auto-save (#40)!
	pal := uikit.ObsidianDarkPalette()
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	ttTear := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Box().Style(s.Width(800), s.Height(500)).Children(func() {
			m.renderEditorTearOutWindow(entryA)
		})
	}, 800, 500, ui.TesterOptions{Dark: true})
	ttTear.SetWindowActive(true)
	ttTear.Frame()

	prevWatched := tabA.lastWatchedEditVer
	tabA.EditBuf.Edit(editor.Edit{Start: len(tabA.EditBuf.String()), End: len(tabA.EditBuf.String()), Text: "func Broken( {\n"})
	ttTear.Frame()
	if tabA.lastWatchedEditVer == prevWatched || tabA.DiagErrCount == 0 {
		t.Fatalf("tear-out reactive ui.Watch(State.Version) did not trigger edit handler/diagnostics: watched=%d->%d errs=%d",
			prevWatched, tabA.lastWatchedEditVer, tabA.DiagErrCount)
	}
	m.SetAutoSaveMode("onFocusChange")
	ttTear.SetWindowActive(false)
	ttTear.Frame()
	if rawA, _ := os.ReadFile(aPath); !strings.Contains(string(rawA), "func Broken(") {
		t.Fatalf("tear-out focus-loss auto-save did not persist edits: %q", string(rawA))
	}

	// 2. Delayed system file drop (>600ms hover on right 28% split zone) MUST STILL open in split pane (#39).
	mDrop, _ := newTestCodeWSModule(t, false)
	mDrop.openWorkspaceFile(aPath)
	ttDrop := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Box().Style(s.Width(1000), s.Height(600)).Children(func() {
			mDrop.renderCodeWorkspaceEditorPane(pal)
		})
	}, 1000, 600, ui.TesterOptions{Dark: true})
	ttDrop.Frame()
	rightPt := ui.Point{X: 900, Y: 300}
	ttDrop.DragFiles(rightPt)
	ttDrop.Frame()
	time.Sleep(600 * time.Millisecond)
	ttDrop.DropFiles(rightPt, bPath)
	ttDrop.Frame()
	if !mDrop.isSplitEditorActive() || !equalPath(mDrop.codeWS.Data.SecondaryFilePath, bPath) {
		t.Fatalf("delayed (>600ms) right split file drop failed: mode=%q sec=%q",
			mDrop.codeWS.Data.SplitEditorMode, mDrop.codeWS.Data.SecondaryFilePath)
	}

	// 3. Completion post-edit: filter typing keeps pendingComp alive, single-char manual typing does NOT trigger
	//    additional edits, ambiguous duplicate-insert items do NOT guess wrong import, and Emmet keeps live snippet (#33/#34).
	goComp := filepath.Join(dir, "comp.go")
	_ = os.WriteFile(goComp, []byte("package main\nfunc f() { Pr }\n"), 0o644)
	m.openWorkspaceFile(goComp)
	cTab := findOpenTab(m, goComp)
	baseTxt := cTab.EditBuf.String()
	prStart := strings.Index(baseTxt, "Pr")
	cTabCompletion := &pendingCompletionSet{
		BaseText:  baseTxt,
		ReqOffset: prStart + 2,
		Start:     prStart,
		Entries: []pendingCompletionEntry{
			{
				Item:         editor.Completion{Label: "Println"},
				InsertText:   "Println",
				ReplaceStart: prStart,
				ReplaceEnd:   prStart + 2,
				AdditionalEdits: []lsp.TextEdit{
					{Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 0}, End: lsp.Position{Line: 1, Character: 0}}, NewText: "import \"fmt\"\n"},
				},
			},
			{
				Item:         editor.Completion{Label: "P"},
				InsertText:   "Pri",
				ReplaceStart: prStart,
				ReplaceEnd:   prStart + 2,
				AdditionalEdits: []lsp.TextEdit{
					{Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 0}, End: lsp.Position{Line: 1, Character: 0}}, NewText: "import \"wrong\"\n"},
				},
			},
		},
	}
	cTab.EditBuf.Edit(editor.Edit{Start: prStart + 2, End: prStart + 2, Text: "i"})
	cTab.State.Select(prStart+3, prStart+3)
	m.onCodeTabBufferEdited(cTab, cTab.State, cTab.EditBuf.Version())
	if strings.Contains(cTab.EditBuf.String(), "import") {
		t.Fatal("manual typing triggered auto-import")
	}
	if !cTabCompletion.insert(cTab, cTab.State, cTabCompletion.Entries[0]) || !strings.Contains(cTab.EditBuf.String(), "import \"fmt\"") || strings.Contains(cTab.EditBuf.String(), "wrong") {
		t.Fatalf("incorrect selected completion: %q", cTab.EditBuf.String())
	}

	// Emmet completion acceptance with Snippet preserves live snippet placeholders (no `div.` residue, cursor inside tag, #34).
	emFile := filepath.Join(dir, "em_snip.html")
	_ = os.WriteFile(emFile, []byte("div.hero"), 0o644)
	m.openWorkspaceFile(emFile)
	emTab := findOpenTab(m, emFile)
	comps, meta := m.buildSnippetAndEmmetCompletionsWithMeta(emTab, "div.hero", editor.CompletionRequest{Prefix: "hero", Offset: len("div.hero")}, len("div."))
	if len(comps) == 0 || len(meta) == 0 || meta[0].Snippet == nil {
		t.Fatalf("expected Emmet completion with Snippet attached: comps=%+v meta=%+v", comps, meta)
	}
	emTabCompletion := &pendingCompletionSet{
		BaseText:  "div.hero",
		ReqOffset: len("div.hero"),
		Start:     len("div."),
		Entries:   meta,
	}
	emTab.State.Select(len("div.hero"), len("div.hero"))
	if !emTabCompletion.insert(emTab, emTab.State, meta[0]) {
		t.Fatal("Emmet snippet completion failed")
	}
	gotEm := emTab.EditBuf.String()
	if gotEm != `<div class="hero"></div>` {
		t.Fatalf("unexpected Emmet output: %q", gotEm)
	}
	// Cursor must be placed at the $0 tabstop INSIDE `<div class="hero">|</div>` (index 18), not at EOF (24)!
	if emTab.State.Cursor() != len(`<div class="hero">`) {
		t.Fatalf("Emmet snippet cursor lost tabstop position: got %d want %d", emTab.State.Cursor(), len(`<div class="hero">`))
	}

	// 4. splitShellArgs preserves Windows native backslash paths (#36).
	winArgs := splitShellArgs(`--config "C:\my dir\cfg.json" --root D:\code\proj`)
	if len(winArgs) != 4 || winArgs[1] != `C:\my dir\cfg.json` || winArgs[3] != `D:\code\proj` {
		t.Fatalf("splitShellArgs destroyed Windows backslash paths: %#v", winArgs)
	}

	// 5. Failed LSP server install surfaces ErrMsg (not misclassified as user cancel after cancel(), #37).
	uiQ2 := make(chan func(), 32)
	m.uiUpdateHook = func(fn func()) { uiQ2 <- fn }
	m.StartInstallLSPServer("nonexistent_server_id_xyz")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case fn := <-uiQ2:
			fn()
		default:
			time.Sleep(10 * time.Millisecond)
		}
		if m.cwsPower != nil && m.cwsPower.LSPExtModal.InstallingID == "" {
			break
		}
	}
	m.uiUpdateHook = nil
	if m.cwsPower == nil || m.cwsPower.LSPExtModal.ErrMsg == "" {
		t.Fatalf("failed LSP install was misclassified as user cancel (ErrMsg empty)")
	}

	// 6. Untitled file `:wq` sets closeAfterSave and closes tab once Save As completes (#41).
	uTab := m.NewUntitledCodeTab()
	uTab.EditBuf.Set("untitled :wq content\n")
	uTab.invalidateCachedText()
	uTab.closeAfterSave = true
	uDst := filepath.Join(dir, "untitled_wq.txt")
	if err := m.SaveCodeTabAsToPath(uTab, uDst); err != nil {
		t.Fatalf("untitled SaveCodeTabAsToPath failed: %v", err)
	}
	if findOpenTab(m, uDst) != nil {
		t.Fatalf("untitled tab with closeAfterSave=true remained open after Save As completed")
	}

	// 7. Concurrent localHistoryWorker Enqueue + Close never panics (#11).
	w := newLocalHistoryWorker()
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				w.Enqueue(func() {})
			}
		}()
	}
	time.Sleep(2 * time.Millisecond)
	w.Close(2 * time.Second)
	wg.Wait()
}
