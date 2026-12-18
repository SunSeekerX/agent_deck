package lsp

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Position represents a 0-based line and UTF-16 code unit character offset per LSP 3.17.
type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// Range represents a text range between Start (inclusive) and End (exclusive).
type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// Location represents a file URI and range inside it.
type Location struct {
	URI   string `json:"uri"`
	Range Range  `json:"range"`
}

// TextDocumentIdentifier identifies a document by URI.
type TextDocumentIdentifier struct {
	URI string `json:"uri"`
}

// VersionedTextDocumentIdentifier identifies a specific document version.
type VersionedTextDocumentIdentifier struct {
	URI     string `json:"uri"`
	Version int    `json:"version"`
}

// OptionalVersionedTextDocumentIdentifier identifies a document with an optional LSP version (nil = unversioned).
type OptionalVersionedTextDocumentIdentifier struct {
	URI     string `json:"uri"`
	Version *int   `json:"version"`
}

// TextDocumentPositionParams combines a document URI and cursor position.
type TextDocumentPositionParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Position     Position               `json:"position"`
}

// TextEdit replaces Range with NewText.
type TextEdit struct {
	Range   Range  `json:"range"`
	NewText string `json:"newText"`
}

// TextDocumentEdit groups edits targeting a single optionally-versioned document.
type TextDocumentEdit struct {
	TextDocument OptionalVersionedTextDocumentIdentifier `json:"textDocument"`
	Edits        []TextEdit                              `json:"edits"`
}

// VersionedDocumentEdits preserves the optional document version alongside edits for safe atomic apply.
type VersionedDocumentEdits struct {
	URI     string
	Version *int
	Edits   []TextEdit
}

// ApplyWorkspaceEditParams is sent by the server on workspace/applyEdit.
type ApplyWorkspaceEditParams struct {
	Label string        `json:"label,omitempty"`
	Edit  WorkspaceEdit `json:"edit"`
}

// ApplyWorkspaceEditResult is returned to the server in response to workspace/applyEdit.
type ApplyWorkspaceEditResult struct {
	Applied       bool   `json:"applied"`
	FailureReason string `json:"failureReason,omitempty"`
}

// WorkspaceEdit represents edits across one or more workspace documents.
type WorkspaceEdit struct {
	Changes         map[string][]TextEdit `json:"changes,omitempty"`
	DocumentChanges []json.RawMessage     `json:"documentChanges,omitempty"`
}

// NormalizedDocumentEdits returns deterministic per-document edits while preserving TextDocumentEdit versions.
func (we *WorkspaceEdit) NormalizedDocumentEdits() []VersionedDocumentEdits {
	docs, _ := we.CheckedDocumentEdits()
	return docs
}

// CheckedDocumentEdits refuses unsupported operations as a unit, including
// resource operations interleaved with otherwise valid text edits.
func (we *WorkspaceEdit) CheckedDocumentEdits() ([]VersionedDocumentEdits, error) {
	if we == nil {
		return nil, nil
	}
	if len(we.DocumentChanges) > 0 && len(we.Changes) > 0 {
		return nil, fmt.Errorf("ambiguous workspace edit")
	}
	out := make([]VersionedDocumentEdits, 0, len(we.DocumentChanges)+len(we.Changes))
	for i, raw := range we.DocumentChanges {
		var d TextDocumentEdit
		if err := json.Unmarshal(raw, &d); err != nil || d.TextDocument.URI == "" || d.Edits == nil {
			return nil, fmt.Errorf("unsupported workspace operation at index %d", i)
		}
		out = append(out, VersionedDocumentEdits{URI: d.TextDocument.URI, Version: d.TextDocument.Version, Edits: d.Edits})
	}
	for uri, edits := range we.Changes {
		if uri == "" || edits == nil {
			return nil, fmt.Errorf("invalid document changes")
		}
		out = append(out, VersionedDocumentEdits{URI: uri, Edits: append([]TextEdit(nil), edits...)})
	}
	if len(we.Changes) > 1 {
		sort.Slice(out, func(i, j int) bool { return out[i].URI < out[j].URI })
	}
	return out, nil
}

// NormalizedChanges flattens both Changes and DocumentChanges into a map[uri][]TextEdit.
func (we *WorkspaceEdit) NormalizedChanges() map[string][]TextEdit {
	docs := we.NormalizedDocumentEdits()
	if len(docs) == 0 {
		return nil
	}
	out := make(map[string][]TextEdit, len(docs))
	for _, d := range docs {
		out[d.URI] = append(out[d.URI], d.Edits...)
	}
	return out
}

// MarkupContent holds plaintext or markdown documentation.
type MarkupContent struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// CompletionItemKind enumerates LSP 3.17 completion kinds.
const (
	CompletionKindText        = 1
	CompletionKindMethod      = 2
	CompletionKindFunction    = 3
	CompletionKindConstructor = 4
	CompletionKindField       = 5
	CompletionKindVariable    = 6
	CompletionKindClass       = 7
	CompletionKindInterface   = 8
	CompletionKindModule      = 9
	CompletionKindProperty    = 10
	CompletionKindUnit        = 11
	CompletionKindValue       = 12
	CompletionKindEnum        = 13
	CompletionKindKeyword     = 14
	CompletionKindSnippet     = 15
	CompletionKindConstant    = 21
	CompletionKindStruct      = 22
	CompletionKindTypeParam   = 25
)

const (
	InsertTextFormatPlainText = 1
	InsertTextFormatSnippet   = 2
)

// CompletionItem represents one server completion suggestion.
type CompletionItem struct {
	Label               string          `json:"label"`
	Kind                int             `json:"kind,omitempty"`
	Detail              string          `json:"detail,omitempty"`
	Documentation       json.RawMessage `json:"documentation,omitempty"`
	SortText            string          `json:"sortText,omitempty"`
	FilterText          string          `json:"filterText,omitempty"`
	InsertText          string          `json:"insertText,omitempty"`
	InsertTextFormat    int             `json:"insertTextFormat,omitempty"`
	TextEdit            *TextEdit       `json:"textEdit,omitempty"`
	AdditionalTextEdits []TextEdit      `json:"additionalTextEdits,omitempty"`
}

// DocumentationText extracts plain/markdown documentation text from a CompletionItem.
func (c CompletionItem) DocumentationText() string {
	return decodeMarkupOrString(c.Documentation)
}

// CompletionList wraps a list of completions.
type CompletionList struct {
	IsIncomplete bool             `json:"isIncomplete"`
	Items        []CompletionItem `json:"items"`
}

// Hover holds hover documentation and optional target range.
type Hover struct {
	Contents json.RawMessage `json:"contents"`
	Range    *Range          `json:"range,omitempty"`
}

// Text extracts readable hover text from MarkupContent, MarkedString, or []MarkedString.
func (h Hover) Text() string {
	return decodeMarkupOrString(h.Contents)
}

func decodeMarkupOrString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var mc MarkupContent
	if err := json.Unmarshal(raw, &mc); err == nil && mc.Value != "" {
		return strings.TrimSpace(mc.Value)
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err == nil {
		parts := make([]string, 0, len(arr))
		for _, item := range arr {
			if t := decodeMarkupOrString(item); t != "" {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, "\n\n")
	}
	return ""
}

// DiagnosticSeverity constants per LSP 3.17.
const (
	SeverityError       = 1
	SeverityWarning     = 2
	SeverityInformation = 3
	SeverityHint        = 4
)

// Diagnostic represents one server-published diagnostic.
type Diagnostic struct {
	Range    Range  `json:"range"`
	Severity int    `json:"severity,omitempty"`
	Code     any    `json:"code,omitempty"`
	Source   string `json:"source,omitempty"`
	Message  string `json:"message"`
}

// PublishDiagnosticsParams is sent by the server on textDocument/publishDiagnostics.
type PublishDiagnosticsParams struct {
	URI         string       `json:"uri"`
	Version     *int         `json:"version,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}

// CodeAction represents a Quick Fix or refactoring action returned by textDocument/codeAction.
type CodeAction struct {
	Title       string         `json:"title"`
	Kind        string         `json:"kind,omitempty"`
	IsPreferred bool           `json:"isPreferred,omitempty"`
	Edit        *WorkspaceEdit `json:"edit,omitempty"`
	Command     *Command       `json:"command,omitempty"`
}

// Command represents an executable LSP server command.
type Command struct {
	Title     string `json:"title"`
	Command   string `json:"command"`
	Arguments []any  `json:"arguments,omitempty"`
}

// InlayHint represents an inline type or parameter hint.
type InlayHint struct {
	Position     Position        `json:"position"`
	Label        json.RawMessage `json:"label"`
	Kind         int             `json:"kind,omitempty"` // 1=Type, 2=Parameter
	PaddingLeft  bool            `json:"paddingLeft,omitempty"`
	PaddingRight bool            `json:"paddingRight,omitempty"`
}

// LabelText flattens InlayHint.Label (either string or []InlayHintLabelPart).
func (h InlayHint) LabelText() string {
	if len(h.Label) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(h.Label, &s); err == nil {
		return s
	}
	var parts []struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(h.Label, &parts); err == nil {
		var b strings.Builder
		for _, p := range parts {
			b.WriteString(p.Value)
		}
		return b.String()
	}
	return ""
}

// SignatureHelp represents active function parameter signature information.
type SignatureHelp struct {
	Signatures      []SignatureInformation `json:"signatures"`
	ActiveSignature int                    `json:"activeSignature"`
	ActiveParameter int                    `json:"activeParameter"`
}

// SignatureInformation describes one function overload signature.
type SignatureInformation struct {
	Label           string                 `json:"label"`
	Documentation   json.RawMessage        `json:"documentation,omitempty"`
	Parameters      []ParameterInformation `json:"parameters,omitempty"`
	ActiveParameter *int                   `json:"activeParameter,omitempty"`
}

// ParameterInformation describes a single parameter in a signature.
type ParameterInformation struct {
	Label         json.RawMessage `json:"label"`
	Documentation json.RawMessage `json:"documentation,omitempty"`
}

// WorkspaceSymbol represents a symbol returned by workspace/symbol.
type WorkspaceSymbol struct {
	Name          string   `json:"name"`
	Kind          int      `json:"kind"`
	ContainerName string   `json:"containerName,omitempty"`
	Location      Location `json:"location"`
}

// PrepareRenameResult holds the validated range and placeholder for F2 rename.
type PrepareRenameResult struct {
	Range       Range
	Placeholder string
}

// PathToURI converts a local filesystem path (Windows or POSIX) into a canonical file:// URI.
func PathToURI(absPath string) string {
	clean := filepath.Clean(strings.TrimSpace(absPath))
	if clean == "" || clean == "." {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(clean), "file://") {
		return clean
	}
	slashed := filepath.ToSlash(clean)
	// UNC path: //host/share/... -> file://host/share/...
	if strings.HasPrefix(slashed, "//") {
		rest := strings.TrimPrefix(slashed, "//")
		parts := strings.SplitN(rest, "/", 2)
		host := parts[0]
		p := "/"
		if len(parts) == 2 {
			p = "/" + parts[1]
		}
		u := url.URL{Scheme: "file", Host: host, Path: p}
		return u.String()
	}
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := url.URL{Scheme: "file", Path: slashed}
	return u.String()
}

// URIToPath converts a file:// URI back to a local OS filesystem path.
func URIToPath(rawURI string) string {
	if p, ok := StrictFileURIToPath(rawURI); ok {
		return p
	}
	return strings.TrimSpace(rawURI)
}

// StrictFileURIToPath strictly validates and decodes a file:// URI into a clean absolute local OS path.
// Rejects non-file schemes, raw non-URI strings, NUL bytes, and relative paths.
func StrictFileURIToPath(rawURI string) (string, bool) {
	s := strings.TrimSpace(rawURI)
	if s == "" || strings.IndexByte(s, 0) >= 0 {
		return "", false
	}
	if !strings.HasPrefix(strings.ToLower(s), "file://") {
		return "", false
	}
	u, err := url.Parse(s)
	if err != nil || !strings.EqualFold(u.Scheme, "file") || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || strings.Contains(s, "#") || u.Port() != "" || u.Path == "" || !strings.HasPrefix(u.Path, "/") {
		return "", false
	}
	p := u.Path
	if strings.IndexByte(p, 0) >= 0 || !utf8.ValidString(p) {
		return "", false
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		if strings.IndexByte(u.Host, 0) >= 0 {
			return "", false
		}
		unc := filepath.FromSlash("//" + u.Host + p)
		return filepath.Clean(unc), true
	}
	// Windows drive letter: /C:/foo -> C:/foo
	if len(p) >= 3 && p[0] == '/' && ((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) && p[2] == ':' {
		if runtime.GOOS == "windows" || strings.Contains(s, ":/") || strings.Contains(s, "%3A") || strings.Contains(s, "%3a") {
			p = p[1:]
		}
	}
	if p == "" {
		return "", false
	}
	local := filepath.Clean(filepath.FromSlash(p))
	if !filepath.IsAbs(local) && !(len(local) >= 3 && ((local[0] >= 'A' && local[0] <= 'Z') || (local[0] >= 'a' && local[0] <= 'z')) && local[1] == ':') {
		return "", false
	}
	return local, true
}

// LineIndex precomputes line-start byte offsets in O(N) so batch UTF-16 <-> byte/rune
// conversions for diagnostics, inlay hints, and workspace edits avoid O(N*M) rescans.
type LineIndex struct {
	content    string
	lineStarts []int
}

// NewLineIndex builds a single-pass line index over content.
func NewLineIndex(content string) *LineIndex {
	starts := make([]int, 1, 64)
	starts[0] = 0
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return &LineIndex{content: content, lineStarts: starts}
}

func (li *LineIndex) lineBounds(line int) (start, end int, ok bool) {
	if li == nil || line < 0 || line >= len(li.lineStarts) {
		return 0, 0, false
	}
	start = li.lineStarts[line]
	if line+1 < len(li.lineStarts) {
		end = li.lineStarts[line+1] - 1 // exclude '\n'
	} else {
		end = len(li.content)
	}
	if end > start && li.content[end-1] == '\r' {
		end--
	}
	return start, end, true
}

// PositionToOffset converts a 0-based UTF-16 LSP Position to a UTF-8 byte offset in O(1) line lookup.
func (li *LineIndex) PositionToOffset(pos Position) int {
	if li == nil || pos.Line < 0 {
		return 0
	}
	if pos.Line >= len(li.lineStarts) {
		return len(li.content)
	}
	start, lineEnd, ok := li.lineBounds(pos.Line)
	if !ok {
		return len(li.content)
	}
	if pos.Character <= 0 {
		return start
	}
	units := 0
	off := start
	for off < lineEnd && units < pos.Character {
		r, sz := utf8.DecodeRuneInString(li.content[off:lineEnd])
		if sz == 0 {
			break
		}
		if r > 0xFFFF {
			units += 2
		} else {
			units++
		}
		off += sz
	}
	return off
}

// PositionToLineRuneCol converts a 0-based UTF-16 LSP Position into 1-based (line, Unicode rune column).
func (li *LineIndex) PositionToLineRuneCol(pos Position) (line1 int, col1 int) {
	if pos.Line < 0 {
		return 1, 1
	}
	line1 = pos.Line + 1
	if li == nil || pos.Line >= len(li.lineStarts) || pos.Character <= 0 {
		return line1, 1
	}
	start, lineEnd, ok := li.lineBounds(pos.Line)
	if !ok {
		return line1, 1
	}
	units := 0
	runes := 0
	off := start
	for off < lineEnd && units < pos.Character {
		r, sz := utf8.DecodeRuneInString(li.content[off:lineEnd])
		if sz == 0 {
			break
		}
		if r > 0xFFFF {
			units += 2
		} else {
			units++
		}
		runes++
		off += sz
	}
	return line1, runes + 1
}

// OffsetToPosition converts a UTF-8 byte offset into a 0-based UTF-16 LSP Position via binary search.
func (li *LineIndex) OffsetToPosition(byteOff int) Position {
	if li == nil || byteOff <= 0 {
		return Position{}
	}
	if byteOff > len(li.content) {
		byteOff = len(li.content)
	}
	line := sort.Search(len(li.lineStarts), func(i int) bool {
		return li.lineStarts[i] > byteOff
	}) - 1
	if line < 0 {
		line = 0
	}
	lineStart := li.lineStarts[line]
	utf16Col := 0
	for _, r := range li.content[lineStart:byteOff] {
		if r > 0xFFFF {
			utf16Col += 2
		} else {
			utf16Col++
		}
	}
	return Position{Line: line, Character: utf16Col}
}

// OffsetToLSPPosition converts a UTF-8 byte offset inside content to a 0-based LSP Position (UTF-16 character units).
func OffsetToLSPPosition(content string, byteOff int) Position {
	if byteOff < 0 {
		byteOff = 0
	}
	if byteOff > len(content) {
		byteOff = len(content)
	}
	line := 0
	lineStart := 0
	for i := 0; i < byteOff; i++ {
		if content[i] == '\n' {
			line++
			lineStart = i + 1
		}
	}
	utf16Col := 0
	for _, r := range content[lineStart:byteOff] {
		if r > 0xFFFF {
			utf16Col += 2
		} else {
			utf16Col++
		}
	}
	return Position{Line: line, Character: utf16Col}
}

// LSPPositionToOffset converts a 0-based LSP Position (UTF-16 character units) to a UTF-8 byte offset inside content.
func LSPPositionToOffset(content string, pos Position) int {
	if pos.Line < 0 {
		return 0
	}
	line := 0
	idx := 0
	for idx < len(content) && line < pos.Line {
		if content[idx] == '\n' {
			line++
		}
		idx++
	}
	if line < pos.Line {
		return len(content)
	}
	// Find end of this line (excluding \r\n)
	lineEnd := len(content)
	if nl := strings.IndexByte(content[idx:], '\n'); nl >= 0 {
		lineEnd = idx + nl
		if lineEnd > idx && content[lineEnd-1] == '\r' {
			lineEnd--
		}
	}
	if pos.Character <= 0 {
		return idx
	}
	units := 0
	off := idx
	for off < lineEnd && units < pos.Character {
		r, sz := utf8.DecodeRuneInString(content[off:lineEnd])
		if sz == 0 {
			break
		}
		r1, r2 := utf16.EncodeRune(r)
		if r1 != 0xFFFD && r2 != 0xFFFD {
			units += 2
		} else {
			units++
		}
		off += sz
	}
	return off
}

// ApplyTextEdits applies a batch of LSP TextEdits cleanly in reverse offset order using O(N) LineIndex.
func ApplyTextEdits(content string, edits []TextEdit) string {
	text, err := ApplyCheckedTextEdits(content, edits)
	if err != nil {
		return content
	}
	return text
}

func ApplyCheckedTextEdits(content string, edits []TextEdit) (string, error) {
	if len(edits) == 0 {
		return content, nil
	}
	li := NewLineIndex(content)
	type byteEdit struct {
		start int
		end   int
		text  string
		idx   int
	}
	mapped := make([]byteEdit, 0, len(edits))
	for i, e := range edits {
		s := li.PositionToOffset(e.Range.Start)
		en := li.PositionToOffset(e.Range.End)
		if en < s || li.OffsetToPosition(s) != e.Range.Start || li.OffsetToPosition(en) != e.Range.End {
			return "", fmt.Errorf("invalid text edit range at index %d", i)
		}
		mapped = append(mapped, byteEdit{start: s, end: en, text: e.NewText, idx: i})
	}
	sort.Slice(mapped, func(i, j int) bool {
		if mapped[i].start != mapped[j].start {
			return mapped[i].start < mapped[j].start
		}
		return mapped[i].idx < mapped[j].idx
	})
	var out strings.Builder
	out.Grow(len(content))
	prev := 0
	for _, e := range mapped {
		if e.start < prev {
			return "", fmt.Errorf("overlapping text edit at index %d", e.idx)
		}
		out.WriteString(content[prev:e.start])
		out.WriteString(e.text)
		prev = e.end
	}
	out.WriteString(content[prev:])
	return out.String(), nil
}
