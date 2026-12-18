package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/core/uikit"
	lsp "agent_deck/internal/drivers/lsp"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestEditorCompletionExplicitAcceptance(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	path := filepath.Join(t.TempDir(), "complete.go")
	initial := "package p\nfunc f() { Prtln }\n"
	if err := os.WriteFile(path, []byte(initial), 0644); err != nil {
		t.Fatal(err)
	}
	m.openWorkspaceFile(path)
	tab := m.activeCodeTab()
	st := tab.State
	m.codeWS.Data.LayoutMode = codews.LayoutCodeOnly
	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { m.renderCodeWorkspaceEditorPane(p) })
	}, 960, 620)
	t.Cleanup(tt.Close)
	tt.Frame()
	rect, ok := tt.Find("Code editor")
	if !ok {
		t.Fatal("missing editor")
	}
	tt.ClickAt(rect.Center())
	imp := func(name string) []lsp.TextEdit {
		at := lsp.Position{Line: 1}
		return []lsp.TextEdit{{Range: lsp.Range{Start: at, End: at}, NewText: "import \"" + name + "\"\n"}}
	}
	show := func(base string, start, offset int, entries ...pendingCompletionEntry) {
		tab.EditBuf.Set(base)
		st.Select(offset, offset)
		tt.Frame()
		items := make([]editor.Completion, len(entries))
		for i, e := range entries {
			items[i] = e.Item
		}
		tab.showCompletions(st, start, items, &pendingCompletionSet{Start: start, BaseText: base, ReqOffset: offset, Entries: entries})
		tt.Frame()
		if !tt.HasText(items[0].Label) {
			t.Fatalf("missing completion %q: %v", items[0].Label, tt.Texts())
		}
	}
	start := strings.Index(initial, "Pr")
	entry := pendingCompletionEntry{Item: editor.Completion{Label: "Println"}, InsertText: "Println", ReplaceStart: start, ReplaceEnd: start + 5, AdditionalEdits: imp("fmt")}
	show(initial, start, start+2, entry)
	tt.Type("i")
	tt.Frame()
	filtered := strings.Replace(initial, "Prtln", "Pritln", 1)
	if tab.EditBuf.String() != filtered {
		t.Fatalf("manual filter triggered a completion: %q", tab.EditBuf.String())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := tab.EditBuf.String(); got != "package p\nimport \"fmt\"\nfunc f() { Println }\n" {
		t.Fatalf("Enter after filtering: %q", got)
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if got := tab.EditBuf.String(); got != filtered {
		t.Fatalf("completion and import must undo together: %q", got)
	}

	base := "package p\nfunc f() { Prin }\n"
	entry.InsertText = "Print"
	entry.Item.Label = "Print"
	entry.ReplaceEnd = start + 4
	show(base, start, start+4, entry)
	tt.Type("t")
	tt.Frame()
	if got := tab.EditBuf.String(); strings.Contains(got, "import") {
		t.Fatalf("manual exact match applied an edit: %q", got)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	other := entry
	other.Item = editor.Completion{Label: "Print alternative", Insert: "Print"}
	other.AdditionalEdits = imp("other")
	show(base, start, start+4, entry, other)
	if err := tt.Click("Print alternative"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := tab.EditBuf.String(); got != "package p\nimport \"other\"\nfunc f() { Print }\n" {
		t.Fatalf("clicked completion used wrong import: %q", got)
	}

	tt.ClickAt(rect.Center())
	base = "package p\nfunc f() {  }\n"
	sn, err := editor.ParseSnippet("call(${1:first}, ${2:second})$0")
	if err != nil {
		t.Fatal(err)
	}
	entry = pendingCompletionEntry{Item: editor.Completion{Label: "Call template", Snippet: sn}, Snippet: sn, ReplaceStart: start, ReplaceEnd: start, AdditionalEdits: imp("fmt")}
	show(base, start, start, entry)
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if got := tab.EditBuf.String(); got != "package p\nimport \"fmt\"\nfunc f() { call(first, second) }\n" || st.SelectedText() != "first" {
		t.Fatalf("zero-width snippet: %q, selection %q", got, st.SelectedText())
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if st.SelectedText() != "second" {
		t.Fatalf("next snippet tabstop: %q", st.SelectedText())
	}
	if reads := tt.Untracked(); len(reads) != 0 {
		t.Fatalf("untracked editor reads: %v", reads)
	}
}
