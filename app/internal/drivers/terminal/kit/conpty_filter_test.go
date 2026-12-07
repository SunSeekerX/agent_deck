package termkit

import (
	"bytes"
	"testing"
)

func TestConPTYOutputFilterStripsKittyAndModifyOtherKeys(t *testing.T) {
	raw := "" +
		"header\x1b[?2004h" + // keep: bracketed paste
		"\x1b[?u" + // strip: Kitty query
		"\x1b[>7u" + // strip: Kitty push flags=7 (codex)
		"\x1b[=1;1u" + // strip: Kitty set flags
		"\x1b[<u" + // strip: Kitty pop
		"\x1b[>4;2m" + // strip: modifyOtherKeys=2
		"\x1b[?4m" + // strip: query modifyOtherKeys
		"\x1b[u" + // keep: ANSI restore cursor
		"\x1b[38;2;255;0;0mRED\x1b[0m" + // keep: SGR truecolor
		"\x1b[?2026h\x1b[>0qfooter" // keep: sync output + XTVERSION
	want := "header\x1b[?2004h\x1b[u\x1b[38;2;255;0;0mRED\x1b[0m\x1b[?2026h\x1b[>0qfooter"

	// 1. 整块过滤
	var f1 ConPTYOutputFilter
	if got := string(f1.Filter([]byte(raw))); got != want {
		t.Fatalf("single-chunk filter mismatch:\ngot:  %q\nwant: %q", got, want)
	}

	// 2. 逐字节/小分片跨边界流式过滤
	for _, step := range []int{1, 2, 3, 5, 7} {
		var f ConPTYOutputFilter
		var out bytes.Buffer
		b := []byte(raw)
		for i := 0; i < len(b); i += step {
			end := min(len(b), i+step)
			out.Write(f.Filter(b[i:end]))
		}
		if got := out.String(); got != want {
			t.Fatalf("chunk=%d filter mismatch:\ngot:  %q\nwant: %q", step, got, want)
		}
	}
}

func TestIsPowerShellCommand(t *testing.T) {
	if !IsPowerShellCommand([]string{`C:\Program Files\PowerShell\7\pwsh.exe`, "-NoLogo"}) {
		t.Fatal("expected pwsh.exe detected as PowerShell")
	}
	if !IsPowerShellCommand([]string{`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`}) {
		t.Fatal("expected powershell.exe detected as PowerShell")
	}
	if IsPowerShellCommand([]string{`C:\Windows\System32\cmd.exe`}) {
		t.Fatal("cmd.exe must not be treated as PowerShell")
	}
	if IsPowerShellCommand([]string{`wsl.exe`, "-d", "Ubuntu"}) {
		t.Fatal("wsl.exe must not be treated as PowerShell")
	}
}

func TestConPTYOutputFilterReusesScratchBufferZeroAlloc(t *testing.T) {
	var f ConPTYOutputFilter
	chunk := []byte("\x1b[32mINFO\x1b[0m build step ok \x1b[>7u\x1b[?2004h\r\n")
	splitA := []byte("prefix \x1b[>4")
	splitB := []byte(";2m suffix\r\n")

	// Warm up internal scratch buffers.
	if got := string(f.Filter(chunk)); got != "\x1b[32mINFO\x1b[0m build step ok \x1b[?2004h\r\n" {
		t.Fatalf("unexpected warm-up output: %q", got)
	}
	_ = f.Filter(splitA)
	if got := string(f.Filter(splitB)); got != " suffix\r\n" {
		t.Fatalf("unexpected split warm-up output: %q", got)
	}

	allocs := testing.AllocsPerRun(200, func() {
		out := f.Filter(chunk)
		if len(out) == 0 {
			t.Fatal("expected non-empty filtered output")
		}
		_ = f.Filter(splitA)
		out2 := f.Filter(splitB)
		if len(out2) == 0 {
			t.Fatal("expected non-empty split output")
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op after scratch warm-up, got %.2f", allocs)
	}
}
