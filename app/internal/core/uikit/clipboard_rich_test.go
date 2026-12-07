package uikit

import (
	"strconv"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func parseCFHTMLOffset(doc, key string) int {
	i := strings.Index(doc, key)
	if i < 0 {
		return -1
	}
	rest := doc[i+len(key):]
	j := strings.IndexAny(rest, "\r\n")
	if j < 0 {
		return -1
	}
	n, err := strconv.Atoi(strings.TrimSpace(rest[:j]))
	if err != nil {
		return -1
	}
	return n
}

func TestStripANSI(t *testing.T) {
	in := "\x1b]0;Window Title\x07\x1b[1;38;2;255;128;0mHello\x1b[0m \x1b]8;;https://example.com\x1b\\Link\x1b]8;;\x1b\\\x1b[2K!"
	got := StripANSI(in)
	if got != "Hello Link!" {
		t.Fatalf("StripANSI = %q, want %q", got, "Hello Link!")
	}
	if StripANSI("plain text") != "plain text" {
		t.Fatalf("plain text fast-path altered string")
	}
}

func TestANSIToHTMLCFHTMLOffsetsAndStyles(t *testing.T) {
	ansi := "\x1b[1;3;4;9;38;2;255;85;0;48;5;236m你好 <world> & \"go\"\x1b[0m\nnormal"
	doc := ANSIToHTML(ansi, "JetBrains Mono, monospace", 13.5, "#E6EDF3", "#0D1117")

	if !strings.HasPrefix(doc, "Version:0.9\r\n") {
		t.Fatalf("missing CF_HTML 0.9 header: %q", doc[:min(40, len(doc))])
	}
	sh := parseCFHTMLOffset(doc, "StartHTML:")
	eh := parseCFHTMLOffset(doc, "EndHTML:")
	sf := parseCFHTMLOffset(doc, "StartFragment:")
	ef := parseCFHTMLOffset(doc, "EndFragment:")
	if sh < 0 || eh != len(doc) || sf <= sh || ef <= sf || ef >= eh {
		t.Fatalf("invalid CF_HTML byte offsets: sh=%d eh=%d sf=%d ef=%d len=%d", sh, eh, sf, ef, len(doc))
	}

	frag := doc[sf:ef]
	if !strings.HasPrefix(frag, `<div style="white-space:pre;`) || !strings.HasSuffix(frag, `</div>`) {
		t.Fatalf("fragment must be wrapped in white-space:pre div, got %q", frag)
	}
	for _, want := range []string{
		"font-family:JetBrains Mono, monospace;",
		"font-size:13.5px;",
		"color:#FF5500;",
		"background-color:#303030;",
		"font-weight:bold;",
		"font-style:italic;",
		"text-decoration:underline line-through;",
		"你好 &lt;world&gt; &amp; &#34;go&#34;",
		"\nnormal",
	} {
		if !strings.Contains(frag, want) {
			t.Errorf("CF_HTML fragment missing %q\nfull fragment: %s", want, frag)
		}
	}
}

func TestANSIToHTMLColonSubparamsAndReverse(t *testing.T) {
	ansi := "\x1b[7;38:2::10:20:30mINV\x1b[27;4:3mU\x1b[0m"
	doc := ANSIToHTML(ansi, "", 0, "#EEEEEE", "#111111")
	if !strings.Contains(doc, "color:#111111;background-color:#0A141E;") {
		t.Errorf("reverse video did not swap FG/BG as expected: %s", doc)
	}
	if !strings.Contains(doc, "text-decoration:underline;") {
		t.Errorf("colon underline subparam 4:3 not applied: %s", doc)
	}
}

func TestANSIToRTFFontColorTableAndUnicode(t *testing.T) {
	ansi := "\x1b[1;31mError:\x1b[0m 中文 {braces} \\slash\nline2"
	rtf := ANSIToRTF(ansi, `"Maple Mono NF CN", Consolas`, 12, "#E6EDF3", "#0D1117")

	for _, want := range []string{
		`{\rtf1\ansi\deff0\uc1`,
		`{\fonttbl{\f0\fmodern\fcharset0 Maple Mono NF CN;}}`,
		`{\colortbl;\red230\green237\blue243;\red13\green17\blue23;\red197\green15\blue31;}`,
		`\f0\fs24\cf1 `,
		`{\b\cf3 Error:}`,
		`\u20013?\u25991?`,
		`\{braces\} \\slash\line line2`,
	} {
		if !strings.Contains(rtf, want) {
			t.Errorf("RTF output missing %q\nfull rtf: %s", want, rtf)
		}
	}
	if !strings.HasSuffix(rtf, "}") {
		t.Fatalf("RTF must terminate with closing brace")
	}
}

func TestWriteRichClipboardMultiFormat(t *testing.T) {
	// Zero Clipboard or empty text returns false safely.
	if WriteRichClipboard(ui.Clipboard{}, "\x1b[31mhi\x1b[0m", "Consolas", 12, "#fff", "#000") {
		t.Fatal("expected WriteRichClipboard with zero ui.Clipboard to return false")
	}

	var wrote bool
	ansi := "\x1b[1;32mPASS\x1b[0m ok"
	tt := ui.NewTester(func() {
		c := ui.Current()
		if !wrote {
			wrote = WriteRichClipboard(c.Clipboard(), ansi, "Consolas", 12, "#E6EDF3", "#0D1117")
		}
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
	}, 200, 100)
	tt.Frame()

	if !wrote {
		t.Fatal("expected WriteRichClipboard inside tester window to return true")
	}
	data := tt.ClipboardData()
	plainBytes, err := data.Read(transfer.Text)
	if err != nil || string(plainBytes) != "PASS ok" {
		t.Fatalf("clipboard transfer.Text = (%q, %v), want PASS ok", string(plainBytes), err)
	}
	htmlBytes, err := data.Read(transfer.HTML)
	if err != nil || !strings.HasPrefix(string(htmlBytes), "<div style=\"white-space:pre;") || strings.Contains(string(htmlBytes), "Version:0.9") {
		t.Fatalf("clipboard transfer.HTML should hold unwrapped fragment for MyGo CF_HTML encoder, got (%q, %v)", string(htmlBytes), err)
	}
	rtfBytes, err := data.Read(FormatRTF)
	if err != nil || !strings.HasPrefix(string(rtfBytes), `{\rtf1\ansi`) {
		t.Fatalf("clipboard FormatRTF = (%q, %v)", string(rtfBytes), err)
	}
}
