package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	SyncKindNone        = 0
	SyncKindFull        = 1
	SyncKindIncremental = 2
)

// ServerCapabilities stores the LSP 3.17 feature flags advertised by a server on initialize.
type ServerCapabilities struct {
	SyncKind        int
	OpenClose       bool
	SaveSupported   bool
	SaveIncludeText bool
	Completion      bool
	Hover           bool
	Definition      bool
	TypeDefinition  bool
	Implementation  bool
	References      bool
	Rename          bool
	PrepareRename   bool
	CodeAction      bool
	InlayHint       bool
	SignatureHelp   bool
	Formatting      bool
	WorkspaceSymbol bool
	TriggerChars    []string
	SignatureChars  []string
}

type rawServerCapabilities struct {
	TextDocumentSync           json.RawMessage `json:"textDocumentSync"`
	CompletionProvider         json.RawMessage `json:"completionProvider"`
	HoverProvider              json.RawMessage `json:"hoverProvider"`
	DefinitionProvider         json.RawMessage `json:"definitionProvider"`
	TypeDefinitionProvider     json.RawMessage `json:"typeDefinitionProvider"`
	ImplementationProvider     json.RawMessage `json:"implementationProvider"`
	ReferencesProvider         json.RawMessage `json:"referencesProvider"`
	RenameProvider             json.RawMessage `json:"renameProvider"`
	CodeActionProvider         json.RawMessage `json:"codeActionProvider"`
	InlayHintProvider          json.RawMessage `json:"inlayHintProvider"`
	SignatureHelpProvider      json.RawMessage `json:"signatureHelpProvider"`
	DocumentFormattingProvider json.RawMessage `json:"documentFormattingProvider"`
	WorkspaceSymbolProvider    json.RawMessage `json:"workspaceSymbolProvider"`
}

func capEnabled(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" || s == "false" {
		return false
	}
	return true
}

func parseCapabilities(raw rawServerCapabilities) ServerCapabilities {
	caps := ServerCapabilities{
		SyncKind:        SyncKindFull,
		OpenClose:       true,
		SaveSupported:   true,
		SaveIncludeText: false,
		Completion:      capEnabled(raw.CompletionProvider),
		Hover:           capEnabled(raw.HoverProvider),
		Definition:      capEnabled(raw.DefinitionProvider),
		TypeDefinition:  capEnabled(raw.TypeDefinitionProvider),
		Implementation:  capEnabled(raw.ImplementationProvider),
		References:      capEnabled(raw.ReferencesProvider),
		Rename:          capEnabled(raw.RenameProvider),
		CodeAction:      capEnabled(raw.CodeActionProvider),
		InlayHint:       capEnabled(raw.InlayHintProvider),
		SignatureHelp:   capEnabled(raw.SignatureHelpProvider),
		Formatting:      capEnabled(raw.DocumentFormattingProvider),
		WorkspaceSymbol: capEnabled(raw.WorkspaceSymbolProvider),
	}
	if tsRaw := bytes.TrimSpace(raw.TextDocumentSync); len(tsRaw) > 0 && !bytes.Equal(tsRaw, []byte("null")) {
		var kind int
		if err := json.Unmarshal(tsRaw, &kind); err == nil {
			caps.SyncKind = kind
			caps.OpenClose = kind != SyncKindNone
			caps.SaveSupported = kind != SyncKindNone
		} else {
			var syncOpts struct {
				OpenClose *bool           `json:"openClose"`
				Change    *int            `json:"change"`
				Save      json.RawMessage `json:"save"`
			}
			if err := json.Unmarshal(tsRaw, &syncOpts); err == nil {
				if syncOpts.OpenClose != nil {
					caps.OpenClose = *syncOpts.OpenClose
				}
				if syncOpts.Change != nil {
					caps.SyncKind = *syncOpts.Change
				}
				if saveRaw := bytes.TrimSpace(syncOpts.Save); len(saveRaw) > 0 {
					var b bool
					if json.Unmarshal(saveRaw, &b) == nil {
						caps.SaveSupported = b
						caps.SaveIncludeText = false
					} else {
						var saveObj struct {
							IncludeText bool `json:"includeText"`
						}
						if json.Unmarshal(saveRaw, &saveObj) == nil {
							caps.SaveSupported = true
							caps.SaveIncludeText = saveObj.IncludeText
						}
					}
				} else {
					caps.SaveSupported = false
				}
			}
		}
	}
	var compOpts struct {
		TriggerCharacters []string `json:"triggerCharacters"`
	}
	if json.Unmarshal(raw.CompletionProvider, &compOpts) == nil && len(compOpts.TriggerCharacters) > 0 {
		caps.TriggerChars = compOpts.TriggerCharacters
	}
	var sigOpts struct {
		TriggerCharacters []string `json:"triggerCharacters"`
	}
	if json.Unmarshal(raw.SignatureHelpProvider, &sigOpts) == nil && len(sigOpts.TriggerCharacters) > 0 {
		caps.SignatureChars = sigOpts.TriggerCharacters
	}
	var renOpts struct {
		PrepareProvider bool `json:"prepareProvider"`
	}
	if json.Unmarshal(raw.RenameProvider, &renOpts) == nil && renOpts.PrepareProvider {
		caps.PrepareRename = true
	}
	return caps
}

type openDocState struct {
	languageID string
	version    int
	text       string
}

type boundedTailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (b *boundedTailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max <= 0 {
		b.max = 4096
	}
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *boundedTailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}

// Client manages one initialized LSP 3.17 language server session over stdio JSON-RPC.
type Client struct {
	serverID string
	rootDir  string
	rootURI  string

	conn   *RPCConn
	cmd    *exec.Cmd
	guard  *processGuard
	stderr *boundedTailBuffer

	mu          sync.Mutex
	docWireMu   sync.Mutex
	docMu       sync.RWMutex
	initialized bool
	caps        ServerCapabilities
	docs        map[string]*openDocState

	diagMu        sync.RWMutex
	onDiagnostics func(uri string, version *int, diags []Diagnostic)
	onApplyEdit   func(label string, edit WorkspaceEdit) (bool, string)

	closed atomic.Bool
}

// NewClientFromConn wraps an existing RPCConn (primarily for in-memory io.Pipe tests).
func NewClientFromConn(serverID string, conn *RPCConn, rootDir string) *Client {
	c := &Client{
		serverID: serverID,
		rootDir:  rootDir,
		rootURI:  PathToURI(rootDir),
		conn:     conn,
		docs:     map[string]*openDocState{},
		stderr:   &boundedTailBuffer{max: 4096},
	}
	c.bindConnHandlers()
	return c
}

// StartClient spawns an LSP server executable, binds it to a Windows Job Object, and completes LSP initialize.
func StartClient(ctx context.Context, serverID, cmdPath string, args []string, rootDir string, extraEnv []string) (*Client, error) {
	if strings.TrimSpace(cmdPath) == "" {
		return nil, errors.New("lsp executable path is empty")
	}
	execBin, finalArgs := unwrapWindowsCmdShim(cmdPath, args)
	cmd := exec.Command(execBin, finalArgs...)
	prepareHiddenCmd(cmd)
	cmd.WaitDelay = 1200 * time.Millisecond
	if rootDir != "" {
		if st, err := os.Stat(rootDir); err == nil && st.IsDir() {
			cmd.Dir = rootDir
		}
	}
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("lsp stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("lsp stdout pipe: %w", err)
	}
	stderrBuf := &boundedTailBuffer{max: 4096}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start lsp %s: %w", serverID, err)
	}
	guard := attachProcessGuard(cmd)
	if runtime.GOOS == "windows" && guard == nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("could not attach language server to a Windows job")
	}
	conn := NewRPCConn(stdout, stdin)
	client := &Client{
		serverID: serverID,
		rootDir:  rootDir,
		rootURI:  PathToURI(rootDir),
		conn:     conn,
		cmd:      cmd,
		guard:    guard,
		stderr:   stderrBuf,
		docs:     map[string]*openDocState{},
	}
	client.bindConnHandlers()

	initCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		initCtx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	if err := client.Initialize(initCtx); err != nil {
		stderrMsg := stderrBuf.String()
		client.ShutdownAndClose()
		if stderrMsg != "" {
			return nil, fmt.Errorf("initialize lsp %s: %w (%s)", serverID, err, stderrMsg)
		}
		return nil, fmt.Errorf("initialize lsp %s: %w", serverID, err)
	}
	return client, nil
}

// unwrapWindowsCmdShim avoids spawning an extra cmd.exe shell when launching npm .cmd shims on Windows.
func unwrapWindowsCmdShim(cmdPath string, args []string) (string, []string) {
	if runtime.GOOS != "windows" {
		return cmdPath, args
	}
	low := strings.ToLower(cmdPath)
	if !strings.HasSuffix(low, ".cmd") && !strings.HasSuffix(low, ".bat") {
		return cmdPath, args
	}
	raw, err := os.ReadFile(cmdPath)
	if err == nil {
		text := string(raw)
		if idx := strings.Index(text, `"%dp0%\`); idx >= 0 {
			rest := text[idx+len(`"%dp0%\`):]
			if end := strings.IndexByte(rest, '"'); end > 0 {
				relScript := filepath.FromSlash(strings.ReplaceAll(rest[:end], `\`, `/`))
				scriptPath := filepath.Clean(filepath.Join(filepath.Dir(cmdPath), relScript))
				if st, serr := os.Stat(scriptPath); serr == nil && !st.IsDir() {
					if nodePath, nerr := exec.LookPath("node"); nerr == nil && nodePath != "" {
						outArgs := make([]string, 0, len(args)+1)
						outArgs = append(outArgs, scriptPath)
						outArgs = append(outArgs, args...)
						return nodePath, outArgs
					}
				}
			}
		}
	}
	outArgs := make([]string, 0, len(args)+4)
	outArgs = append(outArgs, "/d", "/s", "/c", cmdPath)
	outArgs = append(outArgs, args...)
	return "cmd.exe", outArgs
}

func (c *Client) bindConnHandlers() {
	c.conn.SetHandlers(
		func(method string, params json.RawMessage) {
			if method == "textDocument/publishDiagnostics" {
				var p PublishDiagnosticsParams
				if err := json.Unmarshal(params, &p); err == nil {
					c.diagMu.RLock()
					fn := c.onDiagnostics
					c.diagMu.RUnlock()
					if fn != nil {
						fn(p.URI, p.Version, p.Diagnostics)
					}
				}
			}
		},
		func(method string, params json.RawMessage) (any, error) {
			switch method {
			case "workspace/applyEdit":
				var req ApplyWorkspaceEditParams
				if err := json.Unmarshal(params, &req); err != nil {
					return ApplyWorkspaceEditResult{Applied: false, FailureReason: err.Error()}, nil
				}
				c.diagMu.RLock()
				fn := c.onApplyEdit
				c.diagMu.RUnlock()
				if fn == nil {
					return ApplyWorkspaceEditResult{Applied: false, FailureReason: "applyEdit handler not registered"}, nil
				}
				applied, reason := fn(req.Label, req.Edit)
				return ApplyWorkspaceEditResult{Applied: applied, FailureReason: reason}, nil
			case "workspace/configuration":
				var req struct {
					Items []json.RawMessage `json:"items"`
				}
				_ = json.Unmarshal(params, &req)
				res := make([]any, len(req.Items))
				for i := range res {
					res[i] = map[string]any{}
				}
				return res, nil
			case "client/registerCapability", "client/unregisterCapability", "window/workDoneProgress/create":
				return nil, nil
			case "workspace/workspaceFolders":
				if c.rootURI == "" {
					return []any{}, nil
				}
				return []map[string]string{{"uri": c.rootURI, "name": filepath.Base(c.rootDir)}}, nil
			default:
				return nil, nil
			}
		},
	)
}

func (c *Client) ServerID() string      { return c.serverID }
func (c *Client) RootDir() string       { return c.rootDir }
func (c *Client) Done() <-chan struct{} { return c.conn.Done() }
func (c *Client) IsClosed() bool        { return c.closed.Load() || (c.conn != nil && c.conn.closed.Load()) }
func (c *Client) PID() int {
	if c == nil || c.cmd == nil || c.cmd.Process == nil {
		return 0
	}
	return c.cmd.Process.Pid
}
func (c *Client) Capabilities() ServerCapabilities {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.caps
}

// DocumentVersion returns the current LSP document version tracked for uri, if open.
func (c *Client) DocumentVersion(uri string) (int, bool) {
	_, version, ok := c.DocumentSnapshot(uri)
	return version, ok
}

// DocumentSnapshot never waits on a server write. Published states are immutable.
func (c *Client) DocumentSnapshot(uri string) (string, int, bool) {
	c.docMu.RLock()
	st := c.docs[uri]
	c.docMu.RUnlock()
	if st == nil {
		return "", 0, false
	}
	return st.text, st.version, true
}

func (c *Client) SetDiagnosticsHandler(fn func(uri string, version *int, diags []Diagnostic)) {
	c.diagMu.Lock()
	c.onDiagnostics = fn
	c.diagMu.Unlock()
}

func (c *Client) SetApplyEditHandler(fn func(label string, edit WorkspaceEdit) (bool, string)) {
	c.diagMu.Lock()
	c.onApplyEdit = fn
	c.diagMu.Unlock()
}

// Initialize performs the LSP 3.17 initialize / initialized handshake.
func (c *Client) Initialize(ctx context.Context) error {
	params := map[string]any{
		"processId": os.Getpid(),
		"clientInfo": map[string]string{
			"name":    "AgentDeck",
			"version": "1",
		},
		"rootUri":  c.rootURI,
		"rootPath": c.rootDir,
		"workspaceFolders": func() any {
			if c.rootURI == "" {
				return nil
			}
			return []map[string]string{{"uri": c.rootURI, "name": filepath.Base(c.rootDir)}}
		}(),
		"capabilities": map[string]any{
			"general": map[string]any{
				"positionEncodings": []string{"utf-16"},
			},
			"textDocument": map[string]any{
				"synchronization": map[string]any{
					"dynamicRegistration": false,
					"willSave":            false,
					"didSave":             true,
				},
				"completion": map[string]any{
					"completionItem": map[string]any{
						"snippetSupport":       true,
						"documentationFormat":  []string{"markdown", "plaintext"},
						"insertReplaceSupport": false,
						"deprecatedSupport":    true,
						"labelDetailsSupport":  true,
					},
				},
				"hover": map[string]any{
					"contentFormat": []string{"markdown", "plaintext"},
				},
				"definition":     map[string]any{"linkSupport": true},
				"typeDefinition": map[string]any{"linkSupport": true},
				"implementation": map[string]any{"linkSupport": true},
				"references":     map[string]any{},
				"rename": map[string]any{
					"prepareSupport": true,
				},
				"codeAction": map[string]any{
					"codeActionLiteralSupport": map[string]any{
						"codeActionKind": map[string]any{
							"valueSet": []string{
								"",
								"quickfix",
								"refactor",
								"refactor.extract",
								"refactor.inline",
								"refactor.rewrite",
								"source",
								"source.organizeImports",
								"source.fixAll",
							},
						},
					},
				},
				"inlayHint": map[string]any{},
				"signatureHelp": map[string]any{
					"signatureInformation": map[string]any{
						"documentationFormat": []string{"markdown", "plaintext"},
						"parameterInformation": map[string]any{
							"labelOffsetSupport": true,
						},
						"activeParameterSupport": true,
					},
				},
				"formatting":         map[string]any{},
				"publishDiagnostics": map[string]any{"relatedInformation": true},
			},
			"workspace": map[string]any{
				"applyEdit":        true,
				"configuration":    true,
				"workspaceFolders": true,
				"workspaceEdit": map[string]any{
					"documentChanges": true,
				},
				"symbol": map[string]any{},
			},
		},
	}

	var result struct {
		Capabilities rawServerCapabilities `json:"capabilities"`
	}
	if err := c.conn.Call(ctx, "initialize", params, &result); err != nil {
		return err
	}
	c.mu.Lock()
	c.caps = parseCapabilities(result.Capabilities)
	c.initialized = true
	c.mu.Unlock()
	return c.conn.Notify("initialized", map[string]any{})
}

// computeIncrementalChange computes the minimal rune-aligned UTF-16 Range in oldText and replacement
// substring from newText for LSP TextDocumentSyncKind.Incremental (2).
func computeIncrementalChange(oldText, newText string) (Range, string) {
	// Common UTF-8 prefix backed up to rune boundary (strictly bounds-checked for append/delete at EOF).
	minLen := min(len(oldText), len(newText))
	prefix := 0
	for prefix < minLen && oldText[prefix] == newText[prefix] {
		prefix++
	}
	for prefix > 0 {
		oldMid := prefix < len(oldText) && !utf8.RuneStart(oldText[prefix])
		newMid := prefix < len(newText) && !utf8.RuneStart(newText[prefix])
		// Also avoid splitting a CRLF pair across the boundary.
		oldCRLF := prefix < len(oldText) && oldText[prefix-1] == '\r' && oldText[prefix] == '\n'
		newCRLF := prefix < len(newText) && newText[prefix-1] == '\r' && newText[prefix] == '\n'
		if !oldMid && !newMid && !oldCRLF && !newCRLF {
			break
		}
		prefix--
	}
	// Common UTF-8 suffix after prefix, aligned to rune boundary.
	oldRem := len(oldText) - prefix
	newRem := len(newText) - prefix
	maxSuffix := min(oldRem, newRem)
	suffix := 0
	for suffix < maxSuffix && oldText[len(oldText)-1-suffix] == newText[len(newText)-1-suffix] {
		suffix++
	}
	for suffix > 0 {
		oi := len(oldText) - suffix
		ni := len(newText) - suffix
		oldCRLF := oi > 0 && oldText[oi-1] == '\r' && oldText[oi] == '\n'
		newCRLF := ni > 0 && newText[ni-1] == '\r' && newText[ni] == '\n'
		if utf8.RuneStart(oldText[oi]) && utf8.RuneStart(newText[ni]) && !oldCRLF && !newCRLF {
			break
		}
		suffix--
	}
	oldEnd := len(oldText) - suffix
	newEnd := len(newText) - suffix
	li := NewLineIndex(oldText)
	return Range{
		Start: li.OffsetToPosition(prefix),
		End:   li.OffsetToPosition(oldEnd),
	}, newText[prefix:newEnd]
}

func (c *Client) DidOpen(uri, languageID, text string) error {
	return c.syncDocument(uri, languageID, text, true)
}

func (c *Client) EnsureOpen(uri, languageID, text string) error {
	return c.syncDocument(uri, languageID, text, false)
}

func (c *Client) syncDocument(uri, languageID, text string, open bool) error {
	if uri == "" {
		return nil
	}
	caps := c.Capabilities()
	c.docWireMu.Lock()
	defer c.docWireMu.Unlock()
	old, version, exists := c.DocumentSnapshot(uri)
	next := &openDocState{languageID: languageID, version: 1, text: text}
	var method string
	var params map[string]any
	if open || !exists {
		if caps.OpenClose {
			method = "textDocument/didOpen"
			params = map[string]any{"textDocument": map[string]any{"uri": uri, "languageId": languageID, "version": 1, "text": text}}
		}
	} else {
		if old == text {
			return nil
		}
		next.version = version + 1
		if caps.SyncKind != SyncKindNone {
			change := map[string]any{"text": text}
			if caps.SyncKind == SyncKindIncremental {
				change["range"], change["text"] = computeIncrementalChange(old, text)
			}
			method = "textDocument/didChange"
			params = map[string]any{
				"textDocument":   VersionedTextDocumentIdentifier{URI: uri, Version: next.version},
				"contentChanges": []map[string]any{change},
			}
		}
	}
	if method != "" {
		if err := c.conn.Notify(method, params); err != nil {
			return err
		}
	}
	c.docMu.Lock()
	c.docs[uri] = next
	c.docMu.Unlock()
	return nil
}

// DidChange pushes document content updates to the server honoring server SyncKind.
func (c *Client) DidChange(uri, languageID, text string) error {
	return c.EnsureOpen(uri, languageID, text)
}

// DidSave notifies the server that the document was saved, respecting server save capabilities.
func (c *Client) DidSave(uri, text string) error {
	if uri == "" {
		return nil
	}
	caps := c.Capabilities()
	c.docWireMu.Lock()
	defer c.docWireMu.Unlock()
	if !caps.SaveSupported {
		return nil
	}
	params := map[string]any{
		"textDocument": TextDocumentIdentifier{URI: uri},
	}
	if caps.SaveIncludeText {
		params["text"] = text
	}
	return c.conn.Notify("textDocument/didSave", params)
}

// DidClose unregisters a closed document from the server under strict serialization.
func (c *Client) DidClose(uri string) error {
	if uri == "" {
		return nil
	}
	caps := c.Capabilities()
	c.docWireMu.Lock()
	defer c.docWireMu.Unlock()
	c.docMu.Lock()
	_, ok := c.docs[uri]
	delete(c.docs, uri)
	c.docMu.Unlock()
	if !ok || !caps.OpenClose {
		return nil
	}
	return c.conn.Notify("textDocument/didClose", map[string]any{
		"textDocument": TextDocumentIdentifier{URI: uri},
	})
}

// Completion queries textDocument/completion.
func (c *Client) Completion(ctx context.Context, uri string, pos Position) ([]CompletionItem, error) {
	var raw json.RawMessage
	if err := c.conn.Call(ctx, "textDocument/completion", TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     pos,
	}, &raw); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '[' {
		var items []CompletionItem
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, err
		}
		return items, nil
	}
	var list CompletionList
	if err := json.Unmarshal(trimmed, &list); err != nil {
		return nil, err
	}
	return list.Items, nil
}

// Hover queries textDocument/hover.
func (c *Client) Hover(ctx context.Context, uri string, pos Position) (*Hover, error) {
	var h Hover
	if err := c.conn.Call(ctx, "textDocument/hover", TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     pos,
	}, &h); err != nil {
		return nil, err
	}
	if len(h.Contents) == 0 || strings.TrimSpace(h.Text()) == "" {
		return nil, nil
	}
	return &h, nil
}

func (c *Client) callLocations(ctx context.Context, method, uri string, pos Position) ([]Location, error) {
	var raw json.RawMessage
	if err := c.conn.Call(ctx, method, TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     pos,
	}, &raw); err != nil {
		return nil, err
	}
	return decodeLocations(raw)
}

func decodeLocations(raw json.RawMessage) ([]Location, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '{' {
		var loc Location
		if err := json.Unmarshal(trimmed, &loc); err == nil && loc.URI != "" {
			return []Location{loc}, nil
		}
		var link struct {
			TargetURI            string `json:"targetUri"`
			TargetSelectionRange Range  `json:"targetSelectionRange"`
			TargetRange          Range  `json:"targetRange"`
		}
		if err := json.Unmarshal(trimmed, &link); err == nil && link.TargetURI != "" {
			rng := link.TargetSelectionRange
			if rng.Start == (Position{}) && rng.End == (Position{}) {
				rng = link.TargetRange
			}
			return []Location{{URI: link.TargetURI, Range: rng}}, nil
		}
		return nil, nil
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(trimmed, &arr); err != nil {
		return nil, err
	}
	out := make([]Location, 0, len(arr))
	for _, item := range arr {
		locs, _ := decodeLocations(item)
		out = append(out, locs...)
	}
	return out, nil
}

func (c *Client) Definition(ctx context.Context, uri string, pos Position) ([]Location, error) {
	return c.callLocations(ctx, "textDocument/definition", uri, pos)
}

func (c *Client) TypeDefinition(ctx context.Context, uri string, pos Position) ([]Location, error) {
	return c.callLocations(ctx, "textDocument/typeDefinition", uri, pos)
}

func (c *Client) Implementation(ctx context.Context, uri string, pos Position) ([]Location, error) {
	return c.callLocations(ctx, "textDocument/implementation", uri, pos)
}

// References queries textDocument/references.
func (c *Client) References(ctx context.Context, uri string, pos Position, includeDeclaration bool) ([]Location, error) {
	var raw json.RawMessage
	params := map[string]any{
		"textDocument": TextDocumentIdentifier{URI: uri},
		"position":     pos,
		"context":      map[string]bool{"includeDeclaration": includeDeclaration},
	}
	if err := c.conn.Call(ctx, "textDocument/references", params, &raw); err != nil {
		return nil, err
	}
	return decodeLocations(raw)
}

// PrepareRename validates whether the symbol at pos can be renamed and returns its range/placeholder.
func (c *Client) PrepareRename(ctx context.Context, uri string, pos Position) (*PrepareRenameResult, error) {
	var raw json.RawMessage
	if err := c.conn.Call(ctx, "textDocument/prepareRename", TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     pos,
	}, &raw); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var withPlaceholder struct {
		Range       *Range `json:"range"`
		Placeholder string `json:"placeholder"`
	}
	if err := json.Unmarshal(trimmed, &withPlaceholder); err == nil && withPlaceholder.Range != nil {
		return &PrepareRenameResult{Range: *withPlaceholder.Range, Placeholder: withPlaceholder.Placeholder}, nil
	}
	var rng Range
	if err := json.Unmarshal(trimmed, &rng); err == nil && (rng.Start != (Position{}) || rng.End != (Position{})) {
		return &PrepareRenameResult{Range: rng}, nil
	}
	return &PrepareRenameResult{}, nil
}

// Rename computes workspace edits to rename the symbol at pos to newName.
func (c *Client) Rename(ctx context.Context, uri string, pos Position, newName string) (*WorkspaceEdit, error) {
	var we WorkspaceEdit
	params := map[string]any{
		"textDocument": TextDocumentIdentifier{URI: uri},
		"position":     pos,
		"newName":      newName,
	}
	if err := c.conn.Call(ctx, "textDocument/rename", params, &we); err != nil {
		return nil, err
	}
	return &we, nil
}

// CodeAction requests quick fixes and refactoring actions for rng.
func (c *Client) CodeAction(ctx context.Context, uri string, rng Range, diags []Diagnostic) ([]CodeAction, error) {
	if diags == nil {
		diags = []Diagnostic{}
	}
	var raw []json.RawMessage
	params := map[string]any{
		"textDocument": TextDocumentIdentifier{URI: uri},
		"range":        rng,
		"context": map[string]any{
			"diagnostics": diags,
		},
	}
	if err := c.conn.Call(ctx, "textDocument/codeAction", params, &raw); err != nil {
		return nil, err
	}
	out := make([]CodeAction, 0, len(raw))
	for _, item := range raw {
		var ca CodeAction
		if err := json.Unmarshal(item, &ca); err == nil && ca.Title != "" {
			if ca.Edit == nil && ca.Command == nil {
				var cmd Command
				if cerr := json.Unmarshal(item, &cmd); cerr == nil && cmd.Command != "" {
					ca.Command = &cmd
				}
			}
			out = append(out, ca)
			continue
		}
		// In LSP 3.17, a bare Command has string field `"command"`, which fails unmarshaling into *Command.
		var cmd Command
		if cerr := json.Unmarshal(item, &cmd); cerr == nil && cmd.Command != "" {
			title := strings.TrimSpace(cmd.Title)
			if title == "" {
				title = cmd.Command
			}
			out = append(out, CodeAction{
				Title:   title,
				Command: &cmd,
			})
		}
	}
	return out, nil
}

// InlayHints requests inline type/parameter hints for rng.
func (c *Client) InlayHints(ctx context.Context, uri string, rng Range) ([]InlayHint, error) {
	var hints []InlayHint
	params := map[string]any{
		"textDocument": TextDocumentIdentifier{URI: uri},
		"range":        rng,
	}
	if err := c.conn.Call(ctx, "textDocument/inlayHint", params, &hints); err != nil {
		return nil, err
	}
	return hints, nil
}

// SignatureHelp requests active function signature and parameter details at pos.
func (c *Client) SignatureHelp(ctx context.Context, uri string, pos Position) (*SignatureHelp, error) {
	var sh SignatureHelp
	if err := c.conn.Call(ctx, "textDocument/signatureHelp", TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     pos,
	}, &sh); err != nil {
		return nil, err
	}
	if len(sh.Signatures) == 0 {
		return nil, nil
	}
	return &sh, nil
}

// Formatting requests whole-document formatting edits.
func (c *Client) Formatting(ctx context.Context, uri string, tabSize int, insertSpaces bool) ([]TextEdit, error) {
	if tabSize <= 0 {
		tabSize = 4
	}
	var edits []TextEdit
	params := map[string]any{
		"textDocument": TextDocumentIdentifier{URI: uri},
		"options": map[string]any{
			"tabSize":      tabSize,
			"insertSpaces": insertSpaces,
		},
	}
	if err := c.conn.Call(ctx, "textDocument/formatting", params, &edits); err != nil {
		return nil, err
	}
	return edits, nil
}

// WorkspaceSymbols queries workspace/symbol for project-wide symbols.
func (c *Client) WorkspaceSymbols(ctx context.Context, query string) ([]WorkspaceSymbol, error) {
	var syms []WorkspaceSymbol
	if err := c.conn.Call(ctx, "workspace/symbol", map[string]string{"query": query}, &syms); err != nil {
		return nil, err
	}
	return syms, nil
}

// ExecuteCommand invokes workspace/executeCommand for CodeActions backed by server commands.
func (c *Client) ExecuteCommand(ctx context.Context, cmd Command) error {
	if cmd.Command == "" {
		return nil
	}
	return c.conn.Call(ctx, "workspace/executeCommand", map[string]any{
		"command":   cmd.Command,
		"arguments": cmd.Arguments,
	}, nil)
}

// ShutdownAndClose gracefully shuts down the language server and reclaims its child process tree.
func (c *Client) ShutdownAndClose() {
	if !c.closed.CompareAndSwap(false, true) {
		return
	}
	if c.conn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		_ = c.conn.Call(ctx, "shutdown", nil, nil)
		cancel()
		_ = c.conn.Notify("exit", nil)
		_ = c.conn.Close()
	}
	if c.cmd != nil && c.cmd.Process != nil {
		done := make(chan struct{})
		go func() {
			_ = c.cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(1200 * time.Millisecond):
			if c.guard != nil {
				c.guard.Close()
			}
			_ = c.cmd.Process.Kill()
			<-done
		}
	}
	if c.guard != nil {
		c.guard.Close()
		c.guard = nil
	}
}
