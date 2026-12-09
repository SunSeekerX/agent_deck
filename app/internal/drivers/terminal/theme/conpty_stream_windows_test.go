//go:build windows

package termtheme

import (
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func resizeStreamTerminal(t *testing.T) (*terminal.Terminal, *termkit.ReconnectableConn, *scriptedPipeConn) {
	pipe := newScriptedPipeConn()
	rc := termkit.NewReconnectableConn(termkit.ReconnectableOptions{InitialCols: 40, InitialRows: 8, WaitForInitialResize: 250 * time.Millisecond, Spawn: func(int, int) (io.ReadWriteCloser, func() int, error) { return pipe, nil, nil }})
	t.Cleanup(func() { rc.Close() })
	term, err := terminal.New(terminal.Options{Conn: rc, ResizeByConn: true, NoBlink: true, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	rc.SetFrontendResizer(term)
	rc.ResizePixels(40, 8, 0, 0)
	return term, rc, pipe
}
func waitResizeStream(t *testing.T, term *terminal.Terminal, needle string) {
	t.Helper()
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		if strings.Contains(term.Text(), needle) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("waiting for %q, got %q", needle, term.Text())
}
func TestResizeStreamUnicodeAndSGRWrapWithHistory(t *testing.T) {
	for _, tc := range []struct {
		name, last, token string
		n                 int
	}{{"wide_unicode", strings.Repeat("你", 20), "你", 20}, {"color_reset", strings.Repeat("a", 40) + "\x1b[0m", "a", 40}} {
		t.Run(tc.name, func(t *testing.T) {
			term, rc, pipe := resizeStreamTerminal(t)
			var b strings.Builder
			for i := 1; i <= 40; i++ {
				fmt.Fprintf(&b, "H%03d\r\n", i)
			}
			b.WriteString(tc.last)
			pipe.Feed(b.String())
			waitResizeStream(t, term, strings.Repeat(tc.token, tc.n))
			rc.ResizePixels(40, 16, 0, 0)
			pipe.Feed("Z")
			waitResizeStream(t, term, "Z")
			if got := strings.Count(term.Text(), tc.token); got != tc.n {
				t.Fatalf("height growth with history overwrote last full-line cell: count=%d want=%d tail=%q", got, tc.n, term.Text()[max(0, len(term.Text())-130):])
			}
		})
	}
}
func TestResizeStreamLongOSCResizePreservesHistory(t *testing.T) {
	term, rc, pipe := resizeStreamTerminal(t)
	var b strings.Builder
	for i := 1; i <= 80; i++ {
		fmt.Fprintf(&b, "ROW_%03d\r\n", i)
	}
	b.WriteString("\x1b]0;" + strings.Repeat("title", 18))
	pipe.Feed(b.String())
	waitResizeStream(t, term, "ROW_080")
	rc.ResizePixels(40, 20, 0, 0)
	pipe.Feed("\a\x1b[8;1HAFTER\r\n")
	waitResizeStream(t, term, "AFTER")
	for i := 1; i <= 80; i++ {
		key := fmt.Sprintf("ROW_%03d", i)
		if !strings.Contains(term.Text(), key) {
			t.Fatalf("long unfinished OSC bypassed hold/resize guard; missing history %s", key)
		}
	}
}
func TestResizeStreamStringTerminatorThenSplitUTF8(t *testing.T) {
	term, rc, pipe := resizeStreamTerminal(t)
	pipe.Feed("READY\x1b]0;" + strings.Repeat("t", 80))
	waitResizeStream(t, term, "READY")
	pipe.Feed("\aX\xe4")
	waitResizeStream(t, term, "X")
	rc.ResizePixels(40, 12, 0, 0)
	pipe.Feed("\xbd\xa0!")
	waitResizeStream(t, term, "!")
	if !strings.Contains(term.Text(), "X你!") {
		t.Fatalf("string-state fast return failed to retain subsequent incomplete UTF8: %q", term.Text())
	}
}
func TestResizeStreamRealConPTYUnicodeWrap(t *testing.T) {
	rc := termkit.NewReconnectableConn(termkit.ReconnectableOptions{InitialCols: 40, InitialRows: 8, WaitForInitialResize: 250 * time.Millisecond, Spawn: func(cols, rows int) (io.ReadWriteCloser, func() int, error) {
		pty, err := termkit.OpenConPTY(cols, rows)
		if err != nil {
			return nil, nil, err
		}
		script := "1..30 | ForEach-Object { [Console]::WriteLine('H' + $_) }; [Console]::Write(('你' * 20)); Start-Sleep -Milliseconds 1207; [Console]::Write('Z'); Start-Sleep -Milliseconds 307"
		_, _, err = pty.Spawn("C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe", []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script}, "D:\\code\\ssx\\agent_deck", nil)
		if err != nil {
			pty.Close()
			return nil, nil, err
		}
		return &conptyFilterConn{pty: pty}, nil, nil
	}})
	defer rc.Close()
	var wireMu sync.Mutex
	var wire strings.Builder
	rc.SetOutputWatcher(func(b []byte) { wireMu.Lock(); wire.Write(b); wireMu.Unlock() })
	defer func() {
		if t.Failed() {
			wireMu.Lock()
			defer wireMu.Unlock()
			t.Logf("ConPTY stream: %q", wire.String())
		}
	}()

	term, err := terminal.New(terminal.Options{Conn: rc, ResizeByConn: true, NoBlink: true, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	rc.SetFrontendResizer(term)
	rc.ResizePixels(40, 8, 0, 0)
	waitResizeStream(t, term, strings.Repeat("你", 20))
	rc.ResizePixels(40, 16, 0, 0)
	waitResizeStream(t, term, "Z")
	if got := strings.Count(term.Text(), "你"); got != 20 {
		t.Fatalf("real ConPTY full Unicode line lost a character after height resize: got=%d text=%q", got, term.Text())
	}
}

func TestResizeStreamMixedResizeKeepsCursorAndHistory(t *testing.T) {
	term, rc, pipe := resizeStreamTerminal(t)
	var b strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&b, "H%03d__________\r\n", i)
	}
	last := strings.Repeat("a", 45)
	b.WriteString(last)
	pipe.Feed(b.String())
	waitResizeStream(t, term, last)
	rc.ResizePixels(20, 16, 0, 0)
	pipe.Feed("Z")
	waitResizeStream(t, term, "Z")
	got := term.Text()
	if !strings.Contains(got, last+"Z") {
		t.Fatalf("simultaneous width shrink + height grow misplaced cursor: %q", got[max(0, len(got)-170):])
	}
	for i := 1; i <= 40; i++ {
		key := fmt.Sprintf("H%03d", i)
		if !strings.Contains(got, key) {
			t.Fatalf("mixed resize lost %s", key)
		}
	}
}

func TestResizeStreamRealConPTYMixedResize(t *testing.T) {
	rc := termkit.NewReconnectableConn(termkit.ReconnectableOptions{InitialCols: 40, InitialRows: 8, WaitForInitialResize: 250 * time.Millisecond, Spawn: func(cols, rows int) (io.ReadWriteCloser, func() int, error) {
		pty, err := termkit.OpenConPTY(cols, rows)
		if err != nil {
			return nil, nil, err
		}
		script := "1..30 | ForEach-Object { [Console]::WriteLine('H' + $_) }; [Console]::Write(('a' * 45)); Start-Sleep -Milliseconds 1207; [Console]::Write('Z'); Start-Sleep -Milliseconds 307"
		_, _, err = pty.Spawn("C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe", []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script}, "D:\\code\\ssx\\agent_deck", nil)
		if err != nil {
			pty.Close()
			return nil, nil, err
		}
		return &conptyFilterConn{pty: pty}, nil, nil
	}})
	defer rc.Close()
	term, err := terminal.New(terminal.Options{Conn: rc, ResizeByConn: true, NoBlink: true, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	rc.SetFrontendResizer(term)
	rc.ResizePixels(40, 8, 0, 0)
	waitResizeStream(t, term, strings.Repeat("a", 45))
	rc.ResizePixels(20, 16, 0, 0)
	waitResizeStream(t, term, "Z")
	if got := strings.Count(term.Text(), "a"); got != 45 {
		t.Fatalf("real ConPTY mixed width-shrink/height-grow lost a character: got=%d text=%q", got, term.Text())
	}
}
