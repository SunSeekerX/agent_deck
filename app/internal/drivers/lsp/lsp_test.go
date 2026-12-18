package lsp

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestURIConversionUTF16PositionsAndApplyTextEdits(t *testing.T) {
	t.Parallel()

	// UTF-16 conversion with ASCII + CJK + surrogate-pair emoji (😀 = 4 UTF-8 bytes, 2 UTF-16 units)
	content := "line0\na中😀b\nend"
	bOff := strings.Index(content, "b")
	pos := OffsetToLSPPosition(content, bOff)
	if pos.Line != 1 || pos.Character != 4 { // 'a'(1) + '中'(1) + '😀'(2) = 4
		t.Fatalf("expected (1,4), got %+v", pos)
	}
	roundtrip := LSPPositionToOffset(content, pos)
	if roundtrip != bOff {
		t.Fatalf("roundtrip byte offset mismatch: want %d got %d", bOff, roundtrip)
	}

	// ApplyTextEdits in reverse order without shifting earlier offsets
	edited := ApplyTextEdits("foo + foo", []TextEdit{
		{Range: Range{Start: Position{0, 0}, End: Position{0, 3}}, NewText: "barBaz"},
		{Range: Range{Start: Position{0, 6}, End: Position{0, 9}}, NewText: "barBaz"},
	})
	if edited != "barBaz + barBaz" {
		t.Fatalf("unexpected ApplyTextEdits output: %q", edited)
	}

	// PathToURI / URIToPath
	tmpDir := t.TempDir()
	sample := filepath.Join(tmpDir, "hello world.go")
	uri := PathToURI(sample)
	if !strings.HasPrefix(uri, "file://") {
		t.Fatalf("expected file:// uri, got %q", uri)
	}
	back := URIToPath(uri)
	if !strings.EqualFold(filepath.Clean(back), filepath.Clean(sample)) {
		t.Fatalf("uri roundtrip mismatch: %q vs %q", back, sample)
	}
}

// startMockLSPServer runs an in-memory LSP 3.17 JSON-RPC 2.0 server over io.Pipe for deterministic tests.
func startMockLSPServer(t *testing.T, rootDir string) (*Client, func()) {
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
			var req rpcEnvelope
			if err := json.Unmarshal(buf, &req); err != nil {
				continue
			}

			switch req.Method {
			case "initialize":
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"capabilities": map[string]any{
							"completionProvider":         map[string]any{"triggerCharacters": []string{"."}},
							"hoverProvider":              true,
							"definitionProvider":         true,
							"typeDefinitionProvider":     true,
							"implementationProvider":     true,
							"referencesProvider":         true,
							"renameProvider":             map[string]any{"prepareProvider": true},
							"codeActionProvider":         true,
							"inlayHintProvider":          true,
							"signatureHelpProvider":      map[string]any{"triggerCharacters": []string{"(", ","}},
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
					"params": PublishDiagnosticsParams{
						URI: p.TextDocument.URI,
						Diagnostics: []Diagnostic{
							{
								Range:    Range{Start: Position{0, 0}, End: Position{0, 5}},
								Severity: SeverityWarning,
								Source:   "mock-gopls",
								Message:  "unused helper symbol",
							},
						},
					},
				})
			case "textDocument/completion":
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": CompletionList{
						Items: []CompletionItem{
							{Label: "Println", Kind: CompletionKindFunction, Detail: "func(a ...any)", InsertText: "Println($1)$0", InsertTextFormat: InsertTextFormatSnippet},
						},
					},
				})
			case "textDocument/hover":
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"contents": MarkupContent{Kind: "markdown", Value: "```go\nfunc Hello() string\n```"},
					},
				})
			case "textDocument/definition", "textDocument/references":
				var p TextDocumentPositionParams
				_ = json.Unmarshal(req.Params, &p)
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": []Location{
						{URI: p.TextDocument.URI, Range: Range{Start: Position{2, 5}, End: Position{2, 10}}},
					},
				})
			case "textDocument/prepareRename":
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"range":       Range{Start: Position{0, 5}, End: Position{0, 10}},
						"placeholder": "Hello",
					},
				})
			case "textDocument/rename":
				var p struct {
					TextDocument TextDocumentIdentifier `json:"textDocument"`
					NewName      string                 `json:"newName"`
				}
				_ = json.Unmarshal(req.Params, &p)
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": WorkspaceEdit{
						Changes: map[string][]TextEdit{
							p.TextDocument.URI: {{Range: Range{Start: Position{0, 5}, End: Position{0, 10}}, NewText: p.NewName}},
						},
					},
				})
			case "textDocument/codeAction":
				var p struct {
					TextDocument TextDocumentIdentifier `json:"textDocument"`
				}
				_ = json.Unmarshal(req.Params, &p)
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": []CodeAction{
						{
							Title:       "Organize Imports",
							Kind:        "source.organizeImports",
							IsPreferred: true,
							Edit: &WorkspaceEdit{
								Changes: map[string][]TextEdit{
									p.TextDocument.URI: {{Range: Range{Start: Position{0, 0}, End: Position{0, 0}}, NewText: "// organized\n"}},
								},
							},
						},
					},
				})
			case "textDocument/inlayHint":
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": []InlayHint{
						{Position: Position{0, 10}, Label: json.RawMessage(`": string"`), Kind: 1},
					},
				})
			case "textDocument/signatureHelp":
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": SignatureHelp{
						Signatures:      []SignatureInformation{{Label: "Hello(name string, count int) error"}},
						ActiveSignature: 0,
						ActiveParameter: 1,
					},
				})
			case "textDocument/formatting":
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": []TextEdit{
						{Range: Range{Start: Position{0, 0}, End: Position{0, 5}}, NewText: "func "},
					},
				})
			case "workspace/symbol":
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": []WorkspaceSymbol{
						{Name: "Hello", Kind: 12, Location: Location{URI: PathToURI(filepath.Join(rootDir, "main.go")), Range: Range{Start: Position{0, 5}, End: Position{0, 10}}}},
					},
				})
			case "shutdown":
				writeFramed(serverWrite, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": nil})
			case "exit":
				return
			}
		}
	}()

	conn := NewRPCConn(clientRead, clientWrite)
	client := NewClientFromConn("gopls", conn, rootDir)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := client.Initialize(ctx); err != nil {
		t.Fatalf("mock initialize failed: %v", err)
	}
	cleanup := func() {
		client.ShutdownAndClose()
		_ = serverWrite.Close()
		_ = serverRead.Close()
	}
	return client, cleanup
}

func TestLSPClientAndManagerFullProtocolRoundtrip(t *testing.T) {
	t.Parallel()
	rootDir := t.TempDir()
	mainPath := filepath.Join(rootDir, "main.go")
	mainURI := PathToURI(mainPath)

	client, cleanup := startMockLSPServer(t, rootDir)
	defer cleanup()

	mgr := NewManager(filepath.Join(rootDir, "lsp_servers"))
	diagCh := make(chan []Diagnostic, 1)
	mgr.SetDiagnosticsHandler(func(source *Client, absPath string, _ *int, diags []Diagnostic) {
		if source == client && source.ServerID() == "gopls" && strings.EqualFold(filepath.Base(absPath), "main.go") {
			select {
			case diagCh <- diags:
			default:
			}
		}
	})
	mgr.InjectClientForTest("gopls", rootDir, client)

	caps := client.Capabilities()
	if !caps.Completion || !caps.Hover || !caps.Rename || !caps.PrepareRename || !caps.CodeAction || !caps.InlayHint || !caps.SignatureHelp {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := mgr.SyncOpen(ctx, mainPath, rootDir, "go", "func Hello() {}"); err != nil {
		t.Fatalf("SyncOpen failed: %v", err)
	}
	select {
	case diags := <-diagCh:
		if len(diags) != 1 || diags[0].Message != "unused helper symbol" {
			t.Fatalf("unexpected published diagnostics: %+v", diags)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for publishDiagnostics")
	}

	gotClient, spec, err := mgr.ClientForFile(ctx, mainPath, rootDir)
	if err != nil || gotClient != client || spec.ID != "gopls" {
		t.Fatalf("expected pooled injected gopls client, got %v %v %v", gotClient, spec.ID, err)
	}

	comps, err := client.Completion(ctx, mainURI, Position{0, 6})
	if err != nil || len(comps) != 1 || comps[0].Label != "Println" {
		t.Fatalf("Completion failed: %+v %v", comps, err)
	}
	hov, err := client.Hover(ctx, mainURI, Position{0, 6})
	if err != nil || hov == nil || !strings.Contains(hov.Text(), "func Hello()") {
		t.Fatalf("Hover failed: %+v %v", hov, err)
	}
	defs, err := client.Definition(ctx, mainURI, Position{0, 6})
	if err != nil || len(defs) != 1 || defs[0].Range.Start.Line != 2 {
		t.Fatalf("Definition failed: %+v %v", defs, err)
	}
	refs, err := client.References(ctx, mainURI, Position{0, 6}, true)
	if err != nil || len(refs) != 1 {
		t.Fatalf("References failed: %+v %v", refs, err)
	}
	prep, err := client.PrepareRename(ctx, mainURI, Position{0, 6})
	if err != nil || prep == nil || prep.Placeholder != "Hello" {
		t.Fatalf("PrepareRename failed: %+v %v", prep, err)
	}
	we, err := client.Rename(ctx, mainURI, Position{0, 6}, "Greet")
	if err != nil || len(we.NormalizedChanges()[mainURI]) != 1 {
		t.Fatalf("Rename failed: %+v %v", we, err)
	}
	actions, err := client.CodeAction(ctx, mainURI, Range{}, nil)
	if err != nil || len(actions) != 1 || actions[0].Title != "Organize Imports" {
		t.Fatalf("CodeAction failed: %+v %v", actions, err)
	}
	hints, err := client.InlayHints(ctx, mainURI, Range{})
	if err != nil || len(hints) != 1 || hints[0].LabelText() != ": string" {
		t.Fatalf("InlayHints failed: %+v %v", hints, err)
	}
	sig, err := client.SignatureHelp(ctx, mainURI, Position{0, 11})
	if err != nil || sig == nil || sig.ActiveParameter != 1 {
		t.Fatalf("SignatureHelp failed: %+v %v", sig, err)
	}
	fmts, err := client.Formatting(ctx, mainURI, 4, false)
	if err != nil || len(fmts) != 1 {
		t.Fatalf("Formatting failed: %+v %v", fmts, err)
	}
	syms, err := client.WorkspaceSymbols(ctx, "Hel")
	if err != nil || len(syms) != 1 || syms[0].Name != "Hello" {
		t.Fatalf("WorkspaceSymbols failed: %+v %v", syms, err)
	}

	statuses := mgr.SnapshotStatuses()
	foundRunning := false
	for _, st := range statuses {
		if st.Spec.ID == "gopls" && st.Running {
			foundRunning = true
		}
	}
	if !foundRunning {
		t.Fatalf("expected SnapshotStatuses to report gopls running")
	}
}

func TestRegistryDetectionAndUninstallSafety(t *testing.T) {
	root := t.TempDir()
	// Use a dedicated fake server spec so PATH priority vs isolated install fallback is deterministic
	// regardless of whether the host machine happens to have gopls on PATH.
	fakeSpec := ServerSpec{
		ID:              "test_lsp_bin",
		DisplayName:     "Test LSP",
		Extensions:      []string{".tlsp"},
		ExecutableNames: []string{"agentdeck_test_fake_lsp"},
	}
	binName := "agentdeck_test_fake_lsp"
	if runtime.GOOS == "windows" {
		binName = "agentdeck_test_fake_lsp.exe"
	}
	isolatedBin := filepath.Join(root, fakeSpec.ID, "bin", binName)
	if err := os.MkdirAll(filepath.Dir(isolatedBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(isolatedBin, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. When absent from PATH, ResolveExecutable falls back to isolated installed dir.
	resolved, src := ResolveExecutable(fakeSpec, root, "main.tlsp")
	if src != SourceInstalled || !strings.EqualFold(resolved, isolatedBin) {
		t.Fatalf("expected isolated installed binary fallback, got %q (%s)", resolved, src)
	}

	// 2. When ALSO present on system PATH, ResolveExecutable MUST prefer system PATH (per DEC.md #46).
	pathDir := t.TempDir()
	pathBin := filepath.Join(pathDir, binName)
	if err := os.WriteFile(pathBin, []byte("sys"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", pathDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	resolvedPath, srcPath := ResolveExecutable(fakeSpec, root, "main.tlsp")
	if srcPath != SourceSystemPath || !strings.EqualFold(resolvedPath, pathBin) {
		t.Fatalf("expected system PATH priority over isolated dir, got %q (%s)", resolvedPath, srcPath)
	}

	// 3. Uninstall must reject path traversal IDs and safely remove isolated dir.
	if err := UninstallServer(root, "../escape"); err == nil {
		t.Fatalf("expected traversal uninstall to fail")
	}
	if err := UninstallServer(root, fakeSpec.ID); err != nil {
		t.Fatalf("uninstall failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, fakeSpec.ID)); !os.IsNotExist(err) {
		t.Fatalf("expected isolated dir removed")
	}
}

func TestLSPMultiBinaryAndNestedProjectIsolation(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	subRoot := filepath.Join(root, "submod")
	if err := os.MkdirAll(subRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module root\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subRoot, "go.mod"), []byte("module submod\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(filepath.Join(root, "lsp_servers"))
	htmlCli, cleanHTML := startMockLSPServer(t, root)
	defer cleanHTML()
	cssCli, cleanCSS := startMockLSPServer(t, root)
	defer cleanCSS()
	jsonCli, cleanJSON := startMockLSPServer(t, root)
	defer cleanJSON()

	mgr.InjectClientForFileTest("web_ls", "vscode-html-language-server", root, htmlCli)
	mgr.InjectClientForFileTest("web_ls", "vscode-css-language-server", root, cssCli)
	mgr.InjectClientForFileTest("web_ls", "vscode-json-language-server", root, jsonCli)

	cHTML, _ := mgr.RunningClientForFile(filepath.Join(root, "index.html"), root)
	cCSS, _ := mgr.RunningClientForFile(filepath.Join(root, "app.css"), root)
	cJSON, _ := mgr.RunningClientForFile(filepath.Join(root, "data.json"), root)
	if cHTML != htmlCli || cCSS != cssCli || cJSON != jsonCli {
		t.Fatalf("web_ls multi-binary isolation failed: html=%v css=%v json=%v", cHTML == htmlCli, cCSS == cssCli, cJSON == jsonCli)
	}

	// Nested subproject with its own go.mod MUST NOT inherit parent gopls client.
	parentGoCli, cleanGo := startMockLSPServer(t, root)
	defer cleanGo()
	mgr.InjectClientForTest("gopls", root, parentGoCli)
	if got, _ := mgr.RunningClientForFile(filepath.Join(root, "main.go"), root); got != parentGoCli {
		t.Fatalf("expected parent main.go to match parent gopls client")
	}
	if got, _ := mgr.RunningClientForFile(filepath.Join(subRoot, "sub.go"), root); got != nil {
		t.Fatalf("nested subproject with own go.mod must not reuse parent gopls client")
	}
}

func TestLSPDocumentSyncOrderingIncrementalApplyEditAndBareCommand(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	filePath := filepath.Join(root, "app.go")
	fileURI := PathToURI(filePath)

	clientRead, serverWrite := io.Pipe()
	serverRead, clientWrite := io.Pipe()

	type contentChangePayload struct {
		Range *Range `json:"range,omitempty"`
		Text  string `json:"text"`
	}
	mustRawJSON := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return json.RawMessage(b)
	}
	var (
		mu             sync.Mutex
		events         []string
		changePayloads []contentChangePayload
		saveHadText    bool
		applyRespCh    = make(chan ApplyWorkspaceEditResult, 1)
	)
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
				if idx := strings.IndexByte(trimmed, ':'); idx > 0 && strings.EqualFold(strings.TrimSpace(trimmed[:idx]), "content-length") {
					cl, _ = strconv.Atoi(strings.TrimSpace(trimmed[idx+1:]))
				}
			}
			buf := make([]byte, cl)
			if _, err := io.ReadFull(br, buf); err != nil {
				return
			}
			var msg rpcEnvelope
			if err := json.Unmarshal(buf, &msg); err != nil {
				continue
			}
			if msg.Method == "" && len(msg.ID) > 0 {
				var res ApplyWorkspaceEditResult
				_ = json.Unmarshal(msg.Result, &res)
				applyRespCh <- res
				continue
			}
			switch msg.Method {
			case "initialize":
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": map[string]any{
						"capabilities": map[string]any{
							"textDocumentSync": map[string]any{
								"openClose": true,
								"change":    2, // Incremental!
								"save":      map[string]any{"includeText": false},
							},
							"codeActionProvider": true,
						},
					},
				})
			case "textDocument/didOpen":
				mu.Lock()
				events = append(events, "didOpen")
				mu.Unlock()
				// Publish versioned diagnostics (version=1)
				v1 := 1
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"method":  "textDocument/publishDiagnostics",
					"params": PublishDiagnosticsParams{
						URI:     fileURI,
						Version: &v1,
						Diagnostics: []Diagnostic{
							{Range: Range{Start: Position{0, 0}, End: Position{0, 3}}, Severity: SeverityError, Message: "v1 err"},
						},
					},
				})
			case "textDocument/didChange":
				var p struct {
					TextDocument struct {
						Version int `json:"version"`
					} `json:"textDocument"`
					ContentChanges []contentChangePayload `json:"contentChanges"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				mu.Lock()
				events = append(events, fmt.Sprintf("didChange:v%d", p.TextDocument.Version))
				changePayloads = append(changePayloads, p.ContentChanges...)
				mu.Unlock()
			case "textDocument/didSave":
				var p map[string]any
				_ = json.Unmarshal(msg.Params, &p)
				mu.Lock()
				events = append(events, "didSave")
				_, saveHadText = p["text"]
				mu.Unlock()
			case "textDocument/didClose":
				mu.Lock()
				events = append(events, "didClose")
				mu.Unlock()
			case "textDocument/codeAction":
				// Return a bare LSP Command object (where "command" is a string, not *Command)
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": []map[string]any{
						{"title": "Bare Cmd Action", "command": "mock.apply", "arguments": []any{"arg1"}},
					},
				})
			case "workspace/executeCommand":
				// Trigger server->client workspace/applyEdit callback!
				writeFramed(serverWrite, map[string]any{
					"jsonrpc": "2.0",
					"id":      999,
					"method":  "workspace/applyEdit",
					"params": ApplyWorkspaceEditParams{
						Label: "Server Edit",
						Edit: WorkspaceEdit{
							DocumentChanges: []json.RawMessage{
								mustRawJSON(TextDocumentEdit{
									TextDocument: OptionalVersionedTextDocumentIdentifier{URI: fileURI},
									Edits: []TextEdit{
										{Range: Range{Start: Position{0, 0}, End: Position{0, 0}}, NewText: "// applied\n"},
									},
								}),
							},
						},
					},
				})
				writeFramed(serverWrite, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})
			case "shutdown":
				writeFramed(serverWrite, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})
			case "exit":
				return
			}
		}
	}()

	conn := NewRPCConn(clientRead, clientWrite)
	cli := NewClientFromConn("mock", conn, root)
	defer func() {
		cli.ShutdownAndClose()
		_ = serverWrite.Close()
		_ = serverRead.Close()
	}()

	diagVerCh := make(chan int, 1)
	cli.SetDiagnosticsHandler(func(_ string, ver *int, _ []Diagnostic) {
		if ver != nil {
			select {
			case diagVerCh <- *ver:
			default:
			}
		}
	})
	var appliedLabel string
	cli.SetApplyEditHandler(func(label string, edit WorkspaceEdit) (bool, string) {
		appliedLabel = label
		return len(edit.NormalizedDocumentEdits()) == 1, ""
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := cli.Initialize(ctx); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	caps := cli.Capabilities()
	if caps.SyncKind != SyncKindIncremental || caps.SaveIncludeText {
		t.Fatalf("unexpected parsed sync capabilities: %+v", caps)
	}

	if err := cli.DidOpen(fileURI, "go", "hello world\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case v := <-diagVerCh:
		if v != 1 {
			t.Fatalf("expected diagnostic version 1, got %d", v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for versioned diagnostics")
	}

	if err := cli.DidChange(fileURI, "go", "hello go world\n"); err != nil {
		t.Fatal(err)
	}
	if err := cli.DidSave(fileURI, "hello go world\n"); err != nil {
		t.Fatal(err)
	}

	// Bare Command code action decoding
	acts, err := cli.CodeAction(ctx, fileURI, Range{}, nil)
	if err != nil || len(acts) != 1 || acts[0].Command == nil || acts[0].Command.Command != "mock.apply" {
		t.Fatalf("bare Command codeAction decode failed: %+v err=%v", acts, err)
	}

	// Server->client workspace/applyEdit callback
	if err := cli.ExecuteCommand(ctx, Command{Command: "mock.apply"}); err != nil {
		t.Fatalf("ExecuteCommand failed: %v", err)
	}
	select {
	case res := <-applyRespCh:
		if !res.Applied || appliedLabel != "Server Edit" {
			t.Fatalf("workspace/applyEdit not handled cleanly: res=%+v label=%q", res, appliedLabel)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for workspace/applyEdit response")
	}

	if err := cli.DidClose(fileURI); err != nil {
		t.Fatal(err)
	}
	// Wait briefly for server goroutine to process final didClose
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(events)
		mu.Unlock()
		if n >= 4 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	wantOrder := "didOpen,didChange:v2,didSave,didClose"
	if strings.Join(events, ",") != wantOrder {
		t.Fatalf("expected strict doc sync order %q, got %q", wantOrder, strings.Join(events, ","))
	}
	if len(changePayloads) != 1 || changePayloads[0].Range == nil || changePayloads[0].Text != "go " {
		t.Fatalf("expected incremental change payload ('go ' with Range), got %+v", changePayloads)
	}
	if saveHadText {
		t.Fatalf("didSave included text despite SaveIncludeText=false")
	}

	// NormalizedDocumentEdits must preserve document versions (finding #6)
	v5 := 5
	we := WorkspaceEdit{
		DocumentChanges: []json.RawMessage{
			mustRawJSON(TextDocumentEdit{
				TextDocument: OptionalVersionedTextDocumentIdentifier{URI: fileURI, Version: &v5},
				Edits:        []TextEdit{{Range: Range{Start: Position{0, 0}, End: Position{0, 1}}, NewText: "X"}},
			}),
		},
	}
	norm := we.NormalizedDocumentEdits()
	if len(norm) != 1 || norm[0].Version == nil || *norm[0].Version != 5 {
		t.Fatalf("NormalizedDocumentEdits dropped version: %+v", norm)
	}
}

func TestLSPCancelInFlightStartAndCrashCleanup(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	mgr := NewManager(filepath.Join(root, "lsp_servers"))

	// 1. In-flight starting entry canceled by SetDisabled(true) must trigger flight cancel func.
	var canceled atomic.Bool
	flight := &startFlight{
		done:     make(chan struct{}),
		serverID: "gopls",
		cancel:   func() { canceled.Store(true) },
	}
	mgr.mu.Lock()
	mgr.starting["gopls\x00"+normalizeRootKey(root)] = flight
	mgr.mu.Unlock()

	mgr.SetDisabled(true)
	if !canceled.Load() || !flight.canceled.Load() {
		t.Fatalf("SetDisabled(true) failed to cancel in-flight LSP start")
	}
	close(flight.done)
	mgr.SetDisabled(false)

	// 2. Unexpected peer EOF cleans up the client and closes it completely.
	clientRead, serverWrite := io.Pipe()
	serverRead, clientWrite := io.Pipe()
	crashNow := make(chan struct{})
	go func() {
		br := bufio.NewReader(serverRead)
		readMsg := func() ([]byte, error) {
			cl := -1
			for {
				line, err := br.ReadString('\n')
				if err != nil {
					return nil, err
				}
				trimmed := strings.TrimSpace(line)
				if trimmed == "" && cl >= 0 {
					break
				}
				if idx := strings.IndexByte(trimmed, ':'); idx > 0 && strings.EqualFold(strings.TrimSpace(trimmed[:idx]), "content-length") {
					cl, _ = strconv.Atoi(strings.TrimSpace(trimmed[idx+1:]))
				}
			}
			buf := make([]byte, cl)
			_, err := io.ReadFull(br, buf)
			return buf, err
		}
		buf, err := readMsg()
		if err != nil {
			return
		}
		var req rpcEnvelope
		_ = json.Unmarshal(buf, &req)
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"capabilities": map[string]any{}}})
		_, _ = fmt.Fprintf(serverWrite, "Content-Length: %d\r\n\r\n", len(body))
		_, _ = serverWrite.Write(body)
		// Drain the client's `initialized` notification before crashing.
		_, _ = readMsg()
		<-crashNow
		_ = serverWrite.Close()
		_ = serverRead.Close()
	}()
	cli := NewClientFromConn("gopls", NewRPCConn(clientRead, clientWrite), root)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := cli.Initialize(ctx); err != nil {
		close(crashNow)
		t.Fatalf("Initialize failed: %v", err)
	}
	close(crashNow)
	select {
	case <-cli.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("expected client.Done() to close on server crash")
	}
	cli.ShutdownAndClose()
	if !cli.IsClosed() {
		t.Fatalf("expected client marked closed after crash cleanup")
	}
}

func TestLSPInstallerAtomicStagingAndGzipOverflowLimit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1. Valid gzip succeeds; oversized gzip fails beyond limit AND deletes truncated output file (#44).
	okGZ := filepath.Join(dir, "ok.gz")
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	_, _ = gw.Write([]byte("valid-binary-data-0123456789"))
	_ = gw.Close()
	if err := os.WriteFile(okGZ, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	okOut := filepath.Join(dir, "ok.bin")
	if err := extractSingleGzip(okGZ, okOut); err != nil {
		t.Fatalf("extractSingleGzip valid failed: %v", err)
	}
	if raw, _ := os.ReadFile(okOut); string(raw) != "valid-binary-data-0123456789" {
		t.Fatalf("unexpected gzip output: %q", raw)
	}
	overOut := filepath.Join(dir, "over.bin")
	if err := extractSingleGzipLimit(okGZ, overOut, 10); err == nil {
		t.Fatalf("expected gzip exceeding limit=10 to fail")
	}
	if _, err := os.Stat(overOut); !os.IsNotExist(err) {
		t.Fatalf("expected oversized gzip output file to be deleted")
	}

	// 2. Truncated/corrupt gzip must return error AND delete any partially written output file.
	badGZ := filepath.Join(dir, "bad.gz")
	_ = os.WriteFile(badGZ, buf.Bytes()[:len(buf.Bytes())-6], 0o644)
	badOut := filepath.Join(dir, "bad.bin")
	if err := extractSingleGzip(badGZ, badOut); err == nil {
		t.Fatalf("expected corrupt gzip extraction to fail")
	}
	if _, err := os.Stat(badOut); !os.IsNotExist(err) {
		t.Fatalf("expected failed extractSingleGzip to remove partial output file")
	}

	// 3. Staged directory commit swaps atomically over previous installation, and missing-binary staging keeps previous intact (#44).
	serversRoot := filepath.Join(dir, "servers")
	targetDir := filepath.Join(serversRoot, "demo_ls")
	binName := "demo_ls"
	if runtime.GOOS == "windows" {
		binName = "demo_ls.exe"
	}
	if err := os.MkdirAll(filepath.Join(targetDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "bin", binName), []byte("v1-old"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Missing binary in staging MUST fail and preserve v1-old untouched.
	badStage := filepath.Join(serversRoot, ".staging_bad")
	if err := os.MkdirAll(badStage, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := commitStagedServerDir(serversRoot, "demo_ls", targetDir, badStage, []string{"demo_ls"}); err == nil {
		t.Fatalf("expected staging without executable to fail")
	}
	if raw, _ := os.ReadFile(filepath.Join(targetDir, "bin", binName)); string(raw) != "v1-old" {
		t.Fatalf("failed staging corrupted existing installation: %q", raw)
	}
	// Valid staging swaps cleanly to v2-new and leaves no leftover backup dir.
	goodStage := filepath.Join(serversRoot, ".staging_good")
	if err := os.MkdirAll(filepath.Join(goodStage, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(goodStage, "bin", binName), []byte("v2-new"), 0o755); err != nil {
		t.Fatal(err)
	}
	resolved, err := commitStagedServerDir(serversRoot, "demo_ls", targetDir, goodStage, []string{"demo_ls"})
	if err != nil || !strings.HasSuffix(strings.ToLower(resolved), binName) {
		t.Fatalf("commitStagedServerDir valid swap failed: %q err=%v", resolved, err)
	}
	if raw, _ := os.ReadFile(filepath.Join(targetDir, "bin", binName)); string(raw) != "v2-new" {
		t.Fatalf("expected v2-new after atomic swap, got %q", raw)
	}
	entries, _ := os.ReadDir(serversRoot)
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".backup_") {
			t.Fatalf("leftover backup dir after successful swap: %s", ent.Name())
		}
	}
}

func TestLSPIncrementalChangeEOFAppendDeleteAndUTF8(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		oldText string
		newText string
	}{
		{"eof_append_ascii", "abc", "abcd"},
		{"eof_append_multi", "abc", "abcdef\n"},
		{"eof_delete_ascii", "abcd", "abc"},
		{"empty_to_nonempty", "", "hello"},
		{"nonempty_to_empty", "hello", ""},
		{"prefix_insert", "world", "hello world"},
		{"middle_replace", "hello world", "hello go world"},
		{"utf8_cjk_eof_append", "中文", "中文测试"},
		{"utf8_emoji_replace", "a😀b", "a😁b"},
		{"utf8_shared_lead_bytes", "中", "国"},
		{"crlf_to_lf", "a\r\nb", "a\nb"},
	}
	for _, tc := range cases {
		rng, rep := computeIncrementalChange(tc.oldText, tc.newText)
		got := ApplyTextEdits(tc.oldText, []TextEdit{{Range: rng, NewText: rep}})
		if got != tc.newText {
			t.Fatalf("%s: incremental edit (%+v, %q) produced %q, want %q", tc.name, rng, rep, got, tc.newText)
		}
	}
}

func TestLSPStrictFileURIAndWSLCaseSensitiveRootKey(t *testing.T) {
	t.Parallel()
	if _, ok := StrictFileURIToPath(`C:\Windows\System32\drivers\etc\hosts`); ok {
		t.Fatalf("StrictFileURIToPath must reject raw non-URI local path")
	}
	if _, ok := StrictFileURIToPath("http://example.com/a.go"); ok {
		t.Fatalf("StrictFileURIToPath must reject non-file URI scheme")
	}
	if _, ok := StrictFileURIToPath("file:///tmp/bad\x00.go"); ok {
		t.Fatalf("StrictFileURIToPath must reject NUL byte")
	}
	tmp := filepath.Join(t.TempDir(), "ok.go")
	if p, ok := StrictFileURIToPath(PathToURI(tmp)); !ok || !strings.EqualFold(p, tmp) {
		t.Fatalf("StrictFileURIToPath failed on valid file URI: %q ok=%v", p, ok)
	}
	if runtime.GOOS == "windows" {
		k1 := normalizeRootKey(`\\wsl.localhost\Ubuntu\home\dev\App`)
		k2 := normalizeRootKey(`\\wsl.localhost\Ubuntu\home\dev\app`)
		if k1 == k2 {
			t.Fatalf("normalizeRootKey must preserve case for WSL Linux paths: %q == %q", k1, k2)
		}
	}
}

// TestHelperLSPCrashProcess acts as a real child OS process for TestLSPRealSubprocessCrashReapsProcessAndJob.
func TestHelperLSPCrashProcess(t *testing.T) {
	if os.Getenv("AGENTDECK_TEST_LSP_HELPER") != "1" {
		return
	}
	br := bufio.NewReader(os.Stdin)
	cl := -1
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			os.Exit(0)
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" && cl >= 0 {
			break
		}
		if idx := strings.IndexByte(trimmed, ':'); idx > 0 && strings.EqualFold(strings.TrimSpace(trimmed[:idx]), "content-length") {
			cl, _ = strconv.Atoi(strings.TrimSpace(trimmed[idx+1:]))
		}
	}
	buf := make([]byte, cl)
	_, _ = io.ReadFull(br, buf)
	var req rpcEnvelope
	_ = json.Unmarshal(buf, &req)
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"capabilities": map[string]any{}}})
	_, _ = fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n", len(body))
	_, _ = os.Stdout.Write(body)
	// Crash abruptly right after responding to initialize.
	time.Sleep(40 * time.Millisecond)
	os.Exit(2)
}

func TestLSPRealSubprocessCrashReapsProcessAndJob(t *testing.T) {
	if os.Getenv("AGENTDECK_TEST_LSP_HELPER") == "1" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTDECK_TEST_LSP_HELPER", "1")
	root := t.TempDir()
	sample := filepath.Join(root, "demo.crashls")
	_ = os.WriteFile(sample, []byte("x"), 0o644)

	mgr := NewManager(filepath.Join(root, "servers"))
	mgr.SetCustomSpecs([]CustomServerSpec{
		{
			ID:          "crash_ls",
			DisplayName: "Crash LS",
			Command:     exe,
			Args:        []string{"-test.run=^TestHelperLSPCrashProcess$"},
			Extensions:  []string{".crashls"},
			Enabled:     true,
		},
	})
	closedCh := make(chan string, 1)
	mgr.SetClientClosedHandler(func(source *Client) {
		select {
		case closedCh <- source.ServerID():
		default:
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, _, err := mgr.ClientForFile(ctx, sample, root)
	if err != nil || cli == nil {
		t.Fatalf("failed to start real helper LSP subprocess: cli=%v err=%v", cli, err)
	}
	// Do NOT call ShutdownAndClose manually — verify Manager automatically reaps crashed subprocess & notifies closed!
	select {
	case sid := <-closedCh:
		if sid != "crash_ls" {
			t.Fatalf("unexpected closed serverID: %q", sid)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Manager to detect and reap crashed real LSP subprocess")
	}
	if !cli.IsClosed() {
		t.Fatalf("expected crashed real LSP subprocess client to be marked closed by Manager reaper")
	}
	if got, _ := mgr.RunningClientForFileCached(sample, root); got != nil {
		t.Fatalf("crashed real LSP subprocess still present in pool")
	}
}

func TestLSPLineIndexEmojiUTF16Accuracy(t *testing.T) {
	t.Parallel()
	// "a😀b" -> 'a'(rune 0, utf16 0), '😀'(rune 1, utf16 1..2), 'b'(rune 2, utf16 3)
	text := "first\na😀b\nend"
	idx := NewLineIndex(text)
	line1, runeCol1 := idx.PositionToLineRuneCol(Position{Line: 1, Character: 3})
	if line1 != 2 || runeCol1 != 3 { // 1-based line 2, 1-based rune col 3 ('b')
		t.Fatalf("expected (line=2, runeCol=3) for 'b' after emoji, got (%d, %d)", line1, runeCol1)
	}
	off := idx.PositionToOffset(Position{Line: 1, Character: 3})
	if text[off] != 'b' {
		t.Fatalf("expected offset at 'b', got %q", text[off])
	}
	posBack := idx.OffsetToPosition(off)
	if posBack.Line != 1 || posBack.Character != 3 {
		t.Fatalf("roundtrip OffsetToPosition mismatch: %+v", posBack)
	}
}
