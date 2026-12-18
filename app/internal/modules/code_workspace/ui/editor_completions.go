package ui

import (
	"sort"
	"strconv"
	"strings"

	lsp "agent_deck/internal/drivers/lsp"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type pendingCompletionEntry struct {
	Item                     editor.Completion
	InsertText               string
	Snippet                  *editor.Snippet
	ReplaceStart, ReplaceEnd int
	AdditionalEdits          []lsp.TextEdit
}

type pendingCompletionSet struct {
	BaseText         string
	ReqOffset, Start int
	Entries          []pendingCompletionEntry
	buf              *editor.Buffer
	menu             *editor.CompletionMenu
	items            []editor.Completion
}

func (t *codeEditorTab) showCompletions(st *editor.State, start int, items []editor.Completion, ps *pendingCompletionSet) {
	if ps == nil || len(items) == 0 {
		delete(t.completions, st)
	} else {
		ps.buf = t.EditBuf
		if t.completions == nil {
			t.completions = make(map[*editor.State]*pendingCompletionSet)
		}
		t.completions[st] = ps
	}
	st.ShowCompletions(start, items)
}

// Match the actual filtered item in this editor. Manual typing and edits
// from other panes never choose an item, even when the inserted text matches.
func (ps *pendingCompletionSet) choose(t *codeEditorTab, st *editor.State, i int) bool {
	if ps == nil || ps.menu == nil || i < 0 || i >= len(ps.items) || t.completions[st] != ps {
		return false
	}
	menu := ps.menu
	if live := menu.Items(); i >= len(live) || live[i] != ps.items[i] {
		return false
	}
	for _, entry := range ps.Entries {
		if entry.Item != ps.items[i] {
			continue
		}
		if len(ui.Untrack(st.Selections)) != 1 {
			return false
		}
		menu.Close()
		delete(t.completions, st)
		if ps.buf == t.EditBuf {
			ps.insert(t, st, entry)
		}
		return true
	}
	return false
}

// All original LSP ranges refer to BaseText. Only the prefix between Start
// and the current caret may have changed since the request.
func (ps *pendingCompletionSet) insert(t *codeEditorTab, st *editor.State, e pendingCompletionEntry) bool {
	if !writableLSPTab(t) || st.Buffer != t.EditBuf || st.ReadOnly {
		return false
	}
	sel := ui.Untrack(st.Selection)
	caret := sel.Head
	base := ps.BaseText
	cur := t.EditBuf.String()
	if caret != sel.Anchor || ps.Start < 0 || ps.Start > ps.ReqOffset || ps.ReqOffset > len(base) || caret < ps.Start || caret > len(cur) ||
		cur[:ps.Start] != base[:ps.Start] || cur[caret:] != base[ps.ReqOffset:] {
		return false
	}
	delta := caret - ps.ReqOffset
	start, end := e.ReplaceStart, e.ReplaceEnd+delta
	if start < 0 || start > caret || start > ps.ReqOffset || end < caret || end > len(cur) {
		return false
	}

	var edits []editor.Edit
	before := 0
	if len(e.AdditionalEdits) > 0 {
		idx := lsp.NewLineIndex(base)
		for _, add := range e.AdditionalEdits {
			a, b := idx.PositionToOffset(add.Range.Start), idx.PositionToOffset(add.Range.End)
			if b < a || idx.OffsetToPosition(a) != add.Range.Start || idx.OffsetToPosition(b) != add.Range.End {
				return false
			}
			body := strings.ReplaceAll(add.NewText, "\r\n", "\n")
			switch {
			case b <= min(start, ps.Start):
				before += len(body) - (b - a)
			case a >= e.ReplaceEnd:
				a += delta
				b += delta
			default:
				return false
			}
			edits = append(edits, editor.Edit{Start: a, End: b, Text: body})
		}
		sort.SliceStable(edits, func(i, j int) bool { return edits[i].Start < edits[j].Start })
		for i := 1; i < len(edits); i++ {
			if edits[i-1].End > edits[i].Start {
				return false
			}
		}
	}
	applied := false
	t.EditBuf.Transact(func() {
		if len(edits) > 0 {
			t.EditBuf.Edit(edits...)
		}
		start += before
		end += before
		if e.Snippet != nil {
			st.Select(start, end)
			applied = st.InsertSnippet(e.Snippet)
		} else {
			ins := strings.ReplaceAll(e.InsertText, "\r\n", "\n")
			t.EditBuf.Edit(editor.Edit{Start: start, End: end, Text: ins})
			st.Select(start+len(ins), start+len(ins))
			applied = true
		}
	})
	return applied
}

func (t *codeEditorTab) renderCompletions(st *editor.State, panel ui.Element, menu *editor.CompletionMenu) {
	ps := t.completions[st]
	if ps == nil || ps.buf != t.EditBuf {
		editor.DefaultCompletions(panel, menu)
		return
	}
	ps.menu = menu
	items := menu.Items()
	ps.items = items
	ui.OnCleanup(func() {
		if ps.menu == menu {
			ps.menu = nil
			ps.items = nil
			if t.completions[st] == ps && len(menu.Items()) == 0 {
				delete(t.completions, st)
			}
		}
	})
	font := menu.Font()
	height := menu.LineHeight() + 4
	sel := menu.Selected()
	panel.Style(style.Padding(4), style.Width(410), style.MaxWidth(560))
	ids := make([]int, len(items))
	for i := range ids {
		ids[i] = i
	}
	list := ui.List(func() []int { return ids }, strconv.Itoa, func(i int, _ ui.ListRow) {
		item := items[i]
		menu.Item(i).Key("cws-completion-"+strconv.Itoa(i)).OnClick(func() {
			if ps.menu == menu && !ps.choose(t, st, i) {
				menu.Choose(i)
			}
		}).Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Height(height), style.Gap(6), style.Padding(1, 6), style.Radius(4), style.Checked(style.Background(style.Palette.Selection))).Children(func() {
			ui.Text(item.Kind.Icon()).Style(style.FontSize(font.Size), style.Width(16), style.TextColor(menu.Theme().TokenColor(item.Kind.Token())))
			ui.Text(item.Label).Style(style.Font(font.Family), style.FontSize(font.Size), style.SingleLine(true), style.TextColor(menu.Theme().Text))
			if item.Detail != "" {
				ui.Text(item.Detail).Style(style.FontSize(font.Size-1), style.Grow(1), style.SingleLine(true), style.TextColor(style.Palette.TextMuted))
			}
		})
	})
	list.RowHeight(height).Style(style.Height(height * float32(min(9, len(items)))))
	ui.Effect(func() { list.ScrollTo(sel.Get(), style.Center) })
	ui.DynamicOn(sel.Get, func(i int) {
		if i >= 0 && i < len(items) && items[i].Documentation != "" {
			ui.Text(items[i].Documentation).Style(style.Padding(4), style.FontSize(font.Size), style.TextColor(style.Palette.TextMuted), style.MaxHeight(130))
		}
	})
}
