package ui

import (
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func firstMarkdownImageTarget(t *testing.T, text string) string {
	t.Helper()
	_, tail, ok := strings.Cut(text, "![image](")
	target, _, closed := strings.Cut(tail, ")")
	if !ok || !closed || target == "" {
		t.Fatalf("missing image link: %q", text)
	}
	return target
}

func clipboardToastCount(h *stubCodeWSHost) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.toasts)
}

func markdownPasteTestContext(t *testing.T) *ui.Context {
	t.Helper()
	var c *ui.Context
	tt := ui.NewTester(func() { c = ui.Current(); ui.Column() }, 400, 300)
	t.Cleanup(tt.Close)
	tt.Frame()
	c.Clipboard().SetData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, makeWorkspaceTestPNG(t)))))
	return c
}

func nextMarkdownPasteUpdate(t *testing.T, updates <-chan func()) func() {
	t.Helper()
	select {
	case fn := <-updates:
		return fn
	case <-time.After(5 * time.Second):
		t.Fatal("missing image save completion")
		return nil
	}
}

func TestMarkdownPasteImmediateLinkSurvivesLongRepeatedEdits(t *testing.T) {
	for _, chunk := range []string{"a", "中文"} {
		t.Run(chunk, func(t *testing.T) {
			m, h := newTestCodeWSModule(t, false)
			dir := t.TempDir()
			doc := filepath.Join(dir, "doc.md")
			original := strings.Repeat(chunk, 4)
			if err := os.WriteFile(doc, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			m.openWorkspaceFile(doc)
			tab := m.activeCodeTab()
			tab.State.Select(2*len(chunk), 2*len(chunk))
			c := markdownPasteTestContext(t)
			updates := make(chan func(), 64)
			m.uiUpdateHook = func(fn func()) { updates <- fn }
			count := clipboardToastCount(h)
			if !m.tryPasteClipboardImageIntoMarkdownTab(tab, tab.State, c) {
				t.Fatal("paste was not handled")
			}
			name := firstMarkdownImageTarget(t, tab.EditBuf.String())
			if !strings.HasPrefix(name, "image_") || !strings.HasSuffix(name, ".png") {
				t.Fatalf("invalid unique image filename: %q", name)
			}
			for i := 0; i < 600; i++ {
				tab.EditBuf.Edit(editor.Edit{Start: 0, End: 0, Text: chunk})
			}
			version := tab.EditBuf.Version()
			for clipboardToastCount(h) == count {
				nextMarkdownPasteUpdate(t, updates)()
			}
			want := strings.Repeat(chunk, 602) + "![image](" + name + ")" + strings.Repeat(chunk, 2)
			if got := tab.EditBuf.String(); got != want || tab.EditBuf.Version() != version {
				t.Fatal("save completion changed the already inserted image or later edits")
			}
			if raw, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(raw, makeWorkspaceTestPNG(t)) {
				t.Fatalf("image not saved at its final link: %v", err)
			}
		})
	}
}

func TestMarkdownPasteUndoWhileImageIsSaving(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	doc := filepath.Join(dir, "doc.md")
	if err := os.WriteFile(doc, []byte("body"), 0600); err != nil {
		t.Fatal(err)
	}
	m.openWorkspaceFile(doc)
	tab := m.activeCodeTab()
	c := markdownPasteTestContext(t)
	updates := make(chan func(), 32)
	m.uiUpdateHook = func(fn func()) { updates <- fn }
	count := clipboardToastCount(h)
	m.tryPasteClipboardImageIntoMarkdownTab(tab, tab.State, c)
	if !tab.EditBuf.Undo() || tab.EditBuf.String() != "body" {
		t.Fatal("image link could not be undone immediately")
	}
	for clipboardToastCount(h) == count {
		nextMarkdownPasteUpdate(t, updates)()
	}
	if tab.EditBuf.String() != "body" {
		t.Fatal("save completion reinserted an undone image")
	}
}

func TestMarkdownImageSaveRetryAndNoOverwrite(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	doc := filepath.Join(dir, "doc.md")
	if err := os.WriteFile(doc, []byte("body"), 0600); err != nil {
		t.Fatal(err)
	}
	m.openWorkspaceFile(doc)
	tab := m.activeCodeTab()
	name, err := newMarkdownImageFilename(".png")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	png := makeWorkspaceTestPNG(t)
	op := &markdownImageSave{tab: tab, buf: tab.EditBuf, path: path, linkTarget: name, bytes: bytes.Clone(png)}
	tab.State.Insert("![image](" + name + ")")
	before := tab.EditBuf.String()
	m.saveMarkdownImage(op)
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "existing" {
		t.Fatal("save overwrote an existing file")
	}
	h.mu.Lock()
	toast := h.toasts[len(h.toasts)-1]
	h.mu.Unlock()
	if toast.OnAction == nil || toast.Action == "" || len(op.bytes) == 0 {
		t.Fatal("failed save has no retry with retained clipboard data")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	toast.OnAction()
	if raw, err := os.ReadFile(path); err != nil || !bytes.Equal(raw, png) {
		t.Fatalf("retry did not save the original clipboard image: %v", err)
	}
	if tab.EditBuf.String() != before || len(op.bytes) != 0 {
		t.Fatal("retry inserted a second link or retained image bytes after success")
	}
	if temps, _ := filepath.Glob(filepath.Join(dir, ".agentdeck_image_*.tmp")); len(temps) != 0 {
		t.Fatalf("save left temporary files: %v", temps)
	}
}

func TestMarkdownMovedImageLinkRevalidatesLateScan(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	root := t.TempDir()
	oldDir, newDir, finalDir := filepath.Join(root, "old#photos"), filepath.Join(root, "new"), filepath.Join(root, "final", "nested")
	for _, dir := range []string{oldDir, newDir, finalDir} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	doc := filepath.Join(oldDir, "doc.md")
	if err := os.WriteFile(doc, []byte("body"), 0600); err != nil {
		t.Fatal(err)
	}
	m.openWorkspaceFile(doc)
	tab := m.activeCodeTab()
	c := markdownPasteTestContext(t)
	updates := make(chan func(), 64)
	m.uiUpdateHook = func(fn func()) { updates <- fn }
	count := clipboardToastCount(h)
	m.tryPasteClipboardImageIntoMarkdownTab(tab, tab.State, c)
	name := firstMarkdownImageTarget(t, tab.EditBuf.String())
	saved := nextMarkdownPasteUpdate(t, updates)
	newDoc := filepath.Join(newDir, "doc.md")
	if err := os.Rename(doc, newDoc); err != nil {
		t.Fatal(err)
	}
	m.rebindOpenTabsAfterMove(doc, newDoc, false)
	saved()
	staleScan := nextMarkdownPasteUpdate(t, updates)
	tab.EditBuf.Edit(editor.Edit{Start: 0, End: 0, Text: "new text "})
	finalDoc := filepath.Join(finalDir, "doc.md")
	if err := os.Rename(newDoc, finalDoc); err != nil {
		t.Fatal(err)
	}
	m.rebindOpenTabsAfterMove(newDoc, finalDoc, false)
	staleScan()
	for clipboardToastCount(h) == count {
		nextMarkdownPasteUpdate(t, updates)()
	}
	want := "new text ![image](../../old%23photos/" + name + ")body"
	if got := tab.EditBuf.String(); got != want {
		t.Fatalf("late scan lost newer edits or the current document directory: %q", got)
	}
}

func TestMarkdownRelativeImageLinkEscapesPath(t *testing.T) {
	for _, name := range []string{"old#photos", "old%20photos", "old space(test)", "中文图片"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			link := markdownRelativeImageLink(filepath.Join(root, "new", "doc.md"), filepath.Join(root, name, "image.png"))
			parsed, err := url.Parse(link)
			if err != nil || parsed.Fragment != "" || parsed.RawQuery != "" || parsed.Path != "../"+name+"/image.png" || strings.ContainsAny(link, " ()") {
				t.Fatalf("image link changed its path: %q, %v", link, err)
			}
		})
	}
}

func TestMarkdownRelativeImageLinkAcrossWindowsVolumes(t *testing.T) {
	if filepath.VolumeName(`D:\docs\doc.md`) == "" {
		t.Skip("Windows volumes")
	}
	link := markdownRelativeImageLink(`D:\docs\doc.md`, `E:\old#photos\image.png`)
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "file" || u.Fragment != "" || u.Path != "/E:/old#photos/image.png" {
		t.Fatalf("cross-volume link is not a file URL: %q, %v", link, err)
	}
}
