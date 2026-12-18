package ui

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type markdownImageSave struct {
	tab        *codeEditorTab
	buf        *editor.Buffer
	path       string
	linkTarget string
	bytes      []byte
	saving     bool
}

func newMarkdownImageFilename(ext string) (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return "image_" + time.Now().Format("20060102_150405") + "_" + hex.EncodeToString(random[:]) + ext, nil
}

// 立即插入最终链接，让后续编辑和撤销直接操作真实文本，不依赖有限的编辑历史。
func (m *Module) tryPasteClipboardImageIntoMarkdownTab(tab *codeEditorTab, st *editor.State, c *ui.Context) bool {
	if tab == nil || !tab.isMarkdown() || st == nil || st.ReadOnly || tab.EditBuf == nil || m.readClipboardHasPlainText(c) {
		return false
	}
	tabPath := filepath.Clean(strings.TrimSpace(tab.Path))
	if tabPath == "" || tabPath == "." {
		return false
	}
	payload, ok := m.readClipboardImage(c)
	if !ok {
		return false
	}
	ext, ok := termkit.DetectClipboardImageFormat(payload.Bytes)
	if !ok {
		return false
	}
	name, err := newMarkdownImageFilename(ext)
	if err != nil {
		m.toast(i18n.T("t_term_toast_paste_image_failed"), err.Error(), "error")
		return true
	}
	op := &markdownImageSave{
		tab: tab, buf: tab.EditBuf, path: filepath.Join(filepath.Dir(tabPath), name),
		linkTarget: encodeMarkdownLinkTarget(name), bytes: slices.Clone(payload.Bytes),
	}
	st.Insert(fmt.Sprintf("![image](%s)", op.linkTarget))
	m.editorRev.Bump()
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), name, "info")
		return true
	}
	m.saveMarkdownImage(op)
	return true
}

func saveMarkdownImageFile(dst string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(dst), ".agentdeck_image_*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return codews.RenamePathNoReplace(f.Name(), dst)
}

func (m *Module) saveMarkdownImage(op *markdownImageSave) {
	if op.saving || len(op.bytes) == 0 {
		return
	}
	op.saving = true
	finish := func(err error) {
		op.saving = false
		if err != nil {
			if m.host != nil {
				m.host.Toast(host.ToastSpec{
					ID: "markdown-image-" + filepath.Base(op.path), Timeout: 30 * time.Second,
					Title: i18n.T("t_term_toast_paste_image_failed"), Description: err.Error(), Kind: "error",
					Action:   i18n.T("t_codews_paste_image_retry"),
					OnAction: uikit.Action(func() { m.saveMarkdownImage(op) }),
				})
			}
			return
		}
		op.bytes = nil
		m.finishMarkdownImage(op)
	}
	if !m.shouldRunWorkspaceIOAsync() {
		finish(saveMarkdownImageFile(op.path, op.bytes))
		return
	}
	go func() {
		err := saveMarkdownImageFile(op.path, op.bytes)
		m.updateUI(func() { finish(err) })
	}()
}

func (m *Module) finishMarkdownImage(op *markdownImageSave) {
	notify := func() {
		if dir := filepath.Dir(op.path); m.pathBelongsToWorkspaceFolders(dir) {
			m.invalidateTreeDirAndReload(dir)
			m.sidebarRev.Bump()
		}
		if m.host != nil {
			m.host.Toast(host.ToastSpec{
				ID: "markdown-image-" + filepath.Base(op.path), Kind: "success",
				Title: i18n.T("t_codews_tree_toast_pasted_image"), Description: filepath.Base(op.path),
			})
		}
	}
	if !slices.Contains(m.codeWS.Tabs, op.tab) || op.tab.EditBuf != op.buf || !op.tab.isMarkdown() {
		notify()
		return
	}
	target := markdownRelativeImageLink(op.tab.Path, op.path)
	if target == "" || target == op.linkTarget {
		notify()
		return
	}
	snapshot := op.buf.Snapshot()
	tabPath := op.tab.Path
	findEdits := func() []editor.Edit {
		text := snapshot.String()
		needle := "](" + op.linkTarget + ")"
		var edits []editor.Edit
		for off := 0; off < len(text); {
			at := strings.Index(text[off:], needle)
			if at < 0 {
				break
			}
			start := off + at + 2
			edits = append(edits, editor.Edit{Start: start, End: start + len(op.linkTarget), Text: target})
			off = start + len(op.linkTarget) + 1
		}
		return edits
	}
	apply := func(edits []editor.Edit) {
		if !slices.Contains(m.codeWS.Tabs, op.tab) || op.tab.EditBuf != op.buf || !op.tab.isMarkdown() {
			notify()
			return
		}
		if op.buf.Version() != snapshot.Version() || op.tab.Path != tabPath {
			m.finishMarkdownImage(op)
			return
		}
		if len(edits) > 0 {
			op.buf.Edit(edits...)
			m.editorRev.Bump()
		}
		op.linkTarget = target
		notify()
	}
	if !m.shouldRunWorkspaceIOAsync() {
		apply(findEdits())
		return
	}
	go func() {
		edits := findEdits()
		m.updateUI(func() { apply(edits) })
	}()
}
