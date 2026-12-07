package uikit

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func TestMarkdownOptionsCodeBlockRendering(t *testing.T) {
	p := PaletteFor(true)
	src := "```bash\necho hello\n```\n"

	// Full toolbar (Copy + Paste + Run).
	optsFull := MarkdownOptions(p, MarkdownCodeLabels{
		Copy:            "Copy",
		Copied:          "Copied",
		PasteToTerminal: "Paste to Terminal",
		RunInTerminal:   "Run",
	}, MarkdownCodeCallbacks{
		OnPaste: func(string) {},
		OnRun:   func(string) {},
	})
	if optsFull == nil || optsFull.CodeBlock == nil || optsFull.Theme == nil {
		t.Fatalf("MarkdownOptions returned incomplete options: %+v", optsFull)
	}
	ttFull := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(8)).Children(func() {
			markdown.View(src, optsFull)
		})
	}, 640, 320)
	ttFull.Frame()

	// Copy-only toolbar (nil OnPaste and OnRun hide optional buttons).
	optsMinimal := MarkdownOptions(p, MarkdownCodeLabels{}, MarkdownCodeCallbacks{})
	ttMin := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(8)).Children(func() {
			markdown.View(src, optsMinimal)
		})
	}, 640, 320)
	ttMin.Frame()
}
