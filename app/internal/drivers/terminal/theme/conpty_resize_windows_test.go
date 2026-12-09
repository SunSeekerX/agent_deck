//go:build windows

package termtheme

import (
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type conptyFilterConn struct {
	pty       *termkit.ConPTY
	outFilter termkit.ConPTYOutputFilter
	overflow  []byte
}

func (c *conptyFilterConn) Read(b []byte) (int, error) {
	if len(c.overflow) > 0 {
		n := copy(b, c.overflow)
		c.overflow = c.overflow[n:]
		return n, nil
	}
	for {
		n, err := c.pty.Read(b)
		if n > 0 {
			filtered := c.outFilter.Filter(b[:n])
			if len(filtered) == 0 {
				if err != nil {
					return 0, err
				}
				continue
			}
			copied := copy(b, filtered)
			if copied < len(filtered) {
				c.overflow = append(c.overflow[:0], filtered[copied:]...)
			}
			return copied, err
		}
		return 0, err
	}
}

func (c *conptyFilterConn) Write(b []byte) (int, error) { return c.pty.Write(b) }
func (c *conptyFilterConn) Resize(cols, rows int) error { return c.pty.Resize(cols, rows) }
func (c *conptyFilterConn) Close() error                { return c.pty.Close() }

func TestReconnectableConnConPTYResizePreservesScrollbackAndSearch(t *testing.T) {
	runCase := func(t *testing.T, name string, initW, initH float32, psCmd string, phase1Tok, phase2Tok string, resizeSeq func(wSig, hSig *ui.Signal[float32], tt *ui.Tester), tokenFn func(i int) string, total int, searchNeedle string) {
		t.Helper()

		rc := termkit.NewReconnectableConn(termkit.ReconnectableOptions{
			InitialCols:          80,
			InitialRows:          15,
			WaitForInitialResize: 250 * time.Millisecond,
			DisableKeepAlive:     true,
			Spawn: func(cols, rows int) (io.ReadWriteCloser, func() int, error) {
				pty, err := termkit.OpenConPTY(cols, rows)
				if err != nil {
					return nil, nil, err
				}
				_, _, err = pty.Spawn(
					`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
					[]string{"powershell.exe", "-NoProfile", "-Command", psCmd},
					`D:\code\ssx\agent_deck`,
					nil,
				)
				if err != nil {
					_ = pty.Close()
					return nil, nil, err
				}
				return &conptyFilterConn{pty: pty}, nil, nil
			},
		})
		defer rc.Close()

		term, err := terminal.New(terminal.Options{
			Conn:             rc,
			ResizeByConn:     true,
			ShellIntegration: false,
			Scrollback:       128 << 20,
		})
		if err != nil {
			t.Fatalf("%s: terminal.New: %v", name, err)
		}
		defer term.Close()
		rc.SetFrontendResizer(term)

		winW := ui.NewSignal[float32](initW)
		winH := ui.NewSignal[float32](initH)
		tt := ui.NewTesterWith(func() {
			ui.Box().Style(s.Width(winW.Get), s.Height(winH.Get)).Children(func() {
				terminal.View(term).Style(s.Width(s.Fill), s.Height(s.Fill))
			})
		}, 1400, 900, ui.TesterOptions{Dark: true})
		defer tt.Close()
		tt.Frame()
		tt.Frame()

		waitFor := func(needle string) {
			dl := time.Now().Add(12 * time.Second)
			for time.Now().Before(dl) {
				tt.Frame()
				if strings.Contains(term.Text(), needle) {
					return
				}
				time.Sleep(25 * time.Millisecond)
			}
			t.Fatalf("%s: timeout waiting for %q (text len=%d)", name, needle, len(term.Text()))
		}

		waitFor(phase1Tok)
		resizeSeq(winW, winH, tt)

		term.Send([]byte("\r"))
		waitFor(phase2Tok)

		txt := term.Text()
		var bad []string
		for i := 1; i <= total; i++ {
			tok := tokenFn(i)
			if cnt := strings.Count(txt, tok); cnt != 1 {
				bad = append(bad, fmt.Sprintf("%s(cnt=%d)", tok, cnt))
			}
		}
		if len(bad) > 0 {
			t.Fatalf("%s: scrollback discontinuity/duplication detected (%d/%d): %v", name, len(bad), total, bad)
		}

		// Verify live Search finds content in the exact range previously overwritten by ResizePullBack!
		term.Search(searchNeedle)
		dl := time.Now().Add(3 * time.Second)
		for time.Now().Before(dl) {
			tt.Frame()
			if !term.SearchStatus().Searching {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		st := term.SearchStatus()
		if st.Total != 1 || st.Searching {
			t.Fatalf("%s: Search(%q) = %+v, want Total=1 Searching=false", name, searchNeedle, st)
		}
	}

	t.Run("height_and_combined_resize", func(t *testing.T) {
		psCmd := `[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false); 1..80 | ForEach-Object { Write-Output ("HIST_LINE_" + $_.ToString("D3")) }; Write-Output 'P1_READY'; $null = [Console]::ReadLine(); 81..120 | ForEach-Object { Write-Output ("HIST_LINE_" + $_.ToString("D3")) }; Write-Output 'P2_DONE'`
		runCase(
			t, "height_and_combined_resize", 820, 260, psCmd, "P1_READY", "P2_DONE",
			func(wSig, hSig *ui.Signal[float32], tt *ui.Tester) {
				hSig.Set(640)
				for range 12 {
					tt.Frame()
					time.Sleep(20 * time.Millisecond)
				}
				hSig.Set(260)
				for range 12 {
					tt.Frame()
					time.Sleep(20 * time.Millisecond)
				}
				wSig.Set(1250)
				hSig.Set(700)
				for range 12 {
					tt.Frame()
					time.Sleep(20 * time.Millisecond)
				}
			},
			func(i int) string { return fmt.Sprintf("HIST_LINE_%03d", i) },
			120,
			"HIST_LINE_060",
		)
	})

	t.Run("width_only_grow_wrapped_lines", func(t *testing.T) {
		psCmd := `[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false); 1..40 | ForEach-Object { Write-Output ("WLINE_" + $_.ToString("D2") + "_" + ("z" * 95) + "_END_" + $_.ToString("D2")) }; Write-Output 'W_P1'; $null = [Console]::ReadLine(); 41..60 | ForEach-Object { Write-Output ("WLINE_" + $_.ToString("D2") + "_SHORT") }; Write-Output 'W_P2'`
		runCase(
			t, "width_only_grow_wrapped_lines", 650, 260, psCmd, "W_P1", "W_P2",
			func(wSig, _ *ui.Signal[float32], tt *ui.Tester) {
				wSig.Set(1250)
				for range 15 {
					tt.Frame()
					time.Sleep(20 * time.Millisecond)
				}
			},
			func(i int) string { return fmt.Sprintf("WLINE_%02d", i) },
			60,
			"WLINE_38",
		)
	})
}

type scriptedPipeConn struct {
	ch     chan []byte
	closed chan struct{}
}

func newScriptedPipeConn() *scriptedPipeConn {
	return &scriptedPipeConn{
		ch:     make(chan []byte, 16),
		closed: make(chan struct{}),
	}
}

func (s *scriptedPipeConn) Feed(data string) {
	s.ch <- []byte(data)
}

func (s *scriptedPipeConn) Read(p []byte) (int, error) {
	select {
	case b := <-s.ch:
		return copy(p, b), nil
	case <-s.closed:
		return 0, io.EOF
	}
}

func (s *scriptedPipeConn) Write(p []byte) (int, error) { return len(p), nil }
func (s *scriptedPipeConn) Resize(cols, rows int) error { return nil }
func (s *scriptedPipeConn) Close() error {
	select {
	case <-s.closed:
	default:
		close(s.closed)
	}
	return nil
}

func TestResizePreservesPendingCSIAndApplicationSavedCursor(t *testing.T) {
	t.Run("pending_csi_not_corrupted_on_resize", func(t *testing.T) {
		pipe := newScriptedPipeConn()
		rc := termkit.NewReconnectableConn(termkit.ReconnectableOptions{
			InitialCols:      40,
			InitialRows:      8,
			InitialConn:      pipe,
			DisableKeepAlive: true,
		})
		defer rc.Close()

		term, err := terminal.New(terminal.Options{
			Conn:             rc,
			ResizeByConn:     true,
			ShellIntegration: false,
		})
		if err != nil {
			t.Fatalf("terminal.New: %v", err)
		}
		defer term.Close()
		rc.SetFrontendResizer(term)

		// Establish baseline output, then send an incomplete SGR CSI "\x1b[31" right before resize.
		pipe.Feed("INIT\r\n")
		dl := time.Now().Add(2 * time.Second)
		for time.Now().Before(dl) && !strings.Contains(term.Text(), "INIT") {
			time.Sleep(10 * time.Millisecond)
		}
		pipe.Feed("\x1b[31")
		time.Sleep(30 * time.Millisecond)

		// Grow terminal while CSI "\x1b[31" is incomplete.
		if err := rc.ResizePixels(60, 14, 0, 0); err != nil {
			t.Fatalf("ResizePixels: %v", err)
		}

		// Finish SGR CSI with "mRED". Must NOT render literal "mRED".
		pipe.Feed("mRED\r\n")
		dl = time.Now().Add(2 * time.Second)
		for time.Now().Before(dl) && !strings.Contains(term.Text(), "RED") {
			time.Sleep(10 * time.Millisecond)
		}
		got := term.Text()
		if strings.Contains(got, "mRED") {
			t.Fatalf("resize corrupted pending CSI; rendered literal tail: %q", got)
		}
		if !strings.Contains(got, "RED") {
			t.Fatalf("expected RED after completing CSI, got: %q", got)
		}
	})

	t.Run("application_decsc_saved_cursor_preserved_across_resize", func(t *testing.T) {
		pipe := newScriptedPipeConn()
		rc := termkit.NewReconnectableConn(termkit.ReconnectableOptions{
			InitialCols:      40,
			InitialRows:      8,
			InitialConn:      pipe,
			DisableKeepAlive: true,
		})
		defer rc.Close()

		term, err := terminal.New(terminal.Options{
			Conn:             rc,
			ResizeByConn:     true,
			ShellIntegration: false,
		})
		if err != nil {
			t.Fatalf("terminal.New: %v", err)
		}
		defer term.Close()
		rc.SetFrontendResizer(term)

		// Application moves to row 2, saves cursor with DECSC (\x1b7), moves to row 4, prints READY.
		pipe.Feed("\x1b[2;1H\x1b7\x1b[4;1HREADY")
		dl := time.Now().Add(2 * time.Second)
		for time.Now().Before(dl) && !strings.Contains(term.Text(), "READY") {
			time.Sleep(10 * time.Millisecond)
		}

		// Grow height (triggers no-pull-back resize guard).
		if err := rc.ResizePixels(60, 14, 0, 0); err != nil {
			t.Fatalf("ResizePixels: %v", err)
		}

		// Application restores saved cursor with DECRC (\x1b8) and writes MARK -> must land on row 2!
		pipe.Feed("\x1b8MARK")
		dl = time.Now().Add(2 * time.Second)
		for time.Now().Before(dl) && !strings.Contains(term.Text(), "MARK") {
			time.Sleep(10 * time.Millisecond)
		}
		lines := strings.Split(strings.ReplaceAll(term.Text(), "\r\n", "\n"), "\n")
		markRow := -1
		for idx, ln := range lines {
			if strings.Contains(ln, "MARK") {
				markRow = idx + 1 // 1-based row
				break
			}
		}
		if markRow != 2 {
			t.Fatalf("DECSC row 2 was clobbered by resize; MARK landed on row %d (text=%q)", markRow, term.Text())
		}
	})
}

func TestResizePreservesWrapPendingReflowedCursorSplitUTF8AndPendingCSIHistory(t *testing.T) {
	waitContains := func(t *testing.T, term *terminal.Terminal, substr string) {
		t.Helper()
		dl := time.Now().Add(2 * time.Second)
		for time.Now().Before(dl) {
			if strings.Contains(term.Text(), substr) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for %q in %q", substr, term.Text())
	}

	t.Run("height_resize_preserves_pending_wrap", func(t *testing.T) {
		pipe := newScriptedPipeConn()
		rc := termkit.NewReconnectableConn(termkit.ReconnectableOptions{
			InitialCols:      40,
			InitialRows:      8,
			InitialConn:      pipe,
			DisableKeepAlive: true,
		})
		defer rc.Close()

		term, err := terminal.New(terminal.Options{Conn: rc, ResizeByConn: true, ShellIntegration: false})
		if err != nil {
			t.Fatalf("terminal.New: %v", err)
		}
		defer term.Close()
		rc.SetFrontendResizer(term)

		line40 := strings.Repeat("a", 40)
		pipe.Feed(line40)
		waitContains(t, term, line40)

		if err := rc.ResizePixels(40, 14, 0, 0); err != nil {
			t.Fatalf("ResizePixels: %v", err)
		}
		pipe.Feed("B")
		waitContains(t, term, "B")

		got := strings.TrimRight(strings.ReplaceAll(term.Text(), "\r\n", "\n"), "\n")
		// Terminal.Text() joins soft-wrapped lines, so 40 'a's + wrapped 'B' yields 40 'a's followed by 'B'
		// (whereas lost pending-wrap overwrites cell 40 and yields only 39 'a's + 'B').
		if got != line40+"B" {
			t.Fatalf("height resize overwrote full-line pending-wrap cell: got %q, want %q", got, line40+"B")
		}
	})

	t.Run("height_resize_with_scrollback_preserves_pending_wrap_and_history", func(t *testing.T) {
		pipe := newScriptedPipeConn()
		rc := termkit.NewReconnectableConn(termkit.ReconnectableOptions{
			InitialCols:      40,
			InitialRows:      8,
			InitialConn:      pipe,
			DisableKeepAlive: true,
		})
		defer rc.Close()

		term, err := terminal.New(terminal.Options{Conn: rc, ResizeByConn: true, ShellIntegration: false})
		if err != nil {
			t.Fatalf("terminal.New: %v", err)
		}
		defer term.Close()
		rc.SetFrontendResizer(term)

		var sb strings.Builder
		for i := 1; i <= 80; i++ {
			fmt.Fprintf(&sb, "ROW_%03d\r\n", i)
		}
		line40 := strings.Repeat("a", 40)
		sb.WriteString(line40)
		pipe.Feed(sb.String())
		waitContains(t, term, line40)

		if err := rc.ResizePixels(40, 14, 0, 0); err != nil {
			t.Fatalf("ResizePixels: %v", err)
		}
		pipe.Feed("B")
		waitContains(t, term, "B")

		got := strings.ReplaceAll(term.Text(), "\r\n", "\n")
		if !strings.Contains(got, "ROW_069") {
			t.Fatalf("scrollback history lost ROW_069 after height grow")
		}
		if strings.Contains(got, strings.Repeat("a", 39)+"B") && !strings.Contains(got, line40+"B") {
			t.Fatalf("pending-wrap lost with scrollback: tail=%q", got[max(0, len(got)-80):])
		}
		if !strings.Contains(got, line40+"B") {
			t.Fatalf("expected 40 'a's + wrapped 'B' with scrollback: tail=%q", got[max(0, len(got)-80):])
		}
	})

	t.Run("width_resize_preserves_reflowed_cursor", func(t *testing.T) {
		pipe := newScriptedPipeConn()
		rc := termkit.NewReconnectableConn(termkit.ReconnectableOptions{
			InitialCols:      40,
			InitialRows:      8,
			InitialConn:      pipe,
			DisableKeepAlive: true,
		})
		defer rc.Close()

		term, err := terminal.New(terminal.Options{Conn: rc, ResizeByConn: true, ShellIntegration: false})
		if err != nil {
			t.Fatalf("terminal.New: %v", err)
		}
		defer term.Close()
		rc.SetFrontendResizer(term)

		line45 := strings.Repeat("a", 45)
		pipe.Feed(line45)
		waitContains(t, term, line45)

		if err := rc.ResizePixels(80, 8, 0, 0); err != nil {
			t.Fatalf("ResizePixels: %v", err)
		}
		pipe.Feed("B")
		waitContains(t, term, "B")

		got := strings.TrimRight(strings.ReplaceAll(term.Text(), "\r\n", "\n"), "\n")
		if got != line45+"B" {
			t.Fatalf("width resize misplaced reflowed cursor: got %q, want %q", got, line45+"B")
		}
	})

	t.Run("split_utf8_across_resize_not_corrupted", func(t *testing.T) {
		pipe := newScriptedPipeConn()
		rc := termkit.NewReconnectableConn(termkit.ReconnectableOptions{
			InitialCols:      40,
			InitialRows:      8,
			InitialConn:      pipe,
			DisableKeepAlive: true,
		})
		defer rc.Close()

		term, err := terminal.New(terminal.Options{Conn: rc, ResizeByConn: true, ShellIntegration: false})
		if err != nil {
			t.Fatalf("terminal.New: %v", err)
		}
		defer term.Close()
		rc.SetFrontendResizer(term)

		pipe.Feed("OK:")
		waitContains(t, term, "OK:")
		// Send first 2 bytes of 3-byte UTF-8 "你" (\xe4\xbd\xa0), resize, then send final byte.
		pipe.Feed("\xe4\xbd")
		time.Sleep(30 * time.Millisecond)

		if err := rc.ResizePixels(60, 14, 0, 0); err != nil {
			t.Fatalf("ResizePixels: %v", err)
		}
		pipe.Feed("\xa0!\r\n")
		waitContains(t, term, "!")

		got := term.Text()
		if strings.Contains(got, "\ufffd") || !strings.Contains(got, "OK:你!") {
			t.Fatalf("resize corrupted split UTF-8 sequence: got %q", got)
		}
	})

	t.Run("pending_csi_during_resize_still_preserves_scrollback_history", func(t *testing.T) {
		pipe := newScriptedPipeConn()
		rc := termkit.NewReconnectableConn(termkit.ReconnectableOptions{
			InitialCols:      40,
			InitialRows:      8,
			InitialConn:      pipe,
			DisableKeepAlive: true,
		})
		defer rc.Close()

		term, err := terminal.New(terminal.Options{Conn: rc, ResizeByConn: true, ShellIntegration: false})
		if err != nil {
			t.Fatalf("terminal.New: %v", err)
		}
		defer term.Close()
		rc.SetFrontendResizer(term)

		var sb strings.Builder
		for i := 1; i <= 80; i++ {
			fmt.Fprintf(&sb, "ROW_%03d\r\n", i)
		}
		pipe.Feed(sb.String())
		waitContains(t, term, "ROW_080")

		pipe.Feed("\x1b[31")
		time.Sleep(30 * time.Millisecond)

		if err := rc.ResizePixels(40, 16, 0, 0); err != nil {
			t.Fatalf("ResizePixels: %v", err)
		}
		// Simulate ConPTY redrawing its active screen from row 1 after resize!
		pipe.Feed("m\x1b[1;1HREDRAW_ACTIVE\r\n")
		waitContains(t, term, "REDRAW_ACTIVE")

		got := term.Text()
		if !strings.Contains(got, "ROW_069") {
			t.Fatalf("resize during pending CSI re-enabled pullback and lost ROW_069 (len=%d)", len(got))
		}
		if strings.Contains(got, "mREDRAW") {
			t.Fatalf("pending CSI was corrupted during resize: %q", got)
		}
	})
}

func TestRealConPTYResizeCursorContinuation(t *testing.T) {
	run := func(t *testing.T, count int, initCols, initRows, nextCols, nextRows int, wantSuffix string) {
		t.Helper()
		psCmd := fmt.Sprintf(`[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false); [Console]::Write('a' * %d); $null = [Console]::ReadKey($true); [Console]::Write('B'); [Console]::WriteLine('__DONE__')`, count)
		rc := termkit.NewReconnectableConn(termkit.ReconnectableOptions{
			InitialCols:      initCols,
			InitialRows:      initRows,
			DisableKeepAlive: true,
			Spawn: func(cols, rows int) (io.ReadWriteCloser, func() int, error) {
				pty, err := termkit.OpenConPTY(cols, rows)
				if err != nil {
					return nil, nil, err
				}
				_, _, err = pty.Spawn(
					`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
					[]string{"powershell.exe", "-NoProfile", "-Command", psCmd},
					`D:\code\ssx\agent_deck`,
					nil,
				)
				if err != nil {
					_ = pty.Close()
					return nil, nil, err
				}
				return &conptyFilterConn{pty: pty}, nil, nil
			},
		})
		defer rc.Close()

		term, err := terminal.New(terminal.Options{Conn: rc, ResizeByConn: true, ShellIntegration: false})
		if err != nil {
			t.Fatalf("terminal.New: %v", err)
		}
		defer term.Close()
		rc.SetFrontendResizer(term)
		if err := rc.ResizePixels(initCols, initRows, 0, 0); err != nil {
			t.Fatalf("initial ResizePixels: %v", err)
		}

		wantPrefix := strings.Repeat("a", count)
		dl := time.Now().Add(8 * time.Second)
		for time.Now().Before(dl) && !strings.Contains(term.Text(), wantPrefix) {
			time.Sleep(20 * time.Millisecond)
		}
		if !strings.Contains(term.Text(), wantPrefix) {
			t.Fatalf("timeout waiting for initial %d 'a' chars; got %q", count, term.Text())
		}

		if err := rc.ResizePixels(nextCols, nextRows, 0, 0); err != nil {
			t.Fatalf("target ResizePixels: %v", err)
		}
		time.Sleep(80 * time.Millisecond)
		term.Send([]byte("x"))

		dl = time.Now().Add(8 * time.Second)
		for time.Now().Before(dl) && !strings.Contains(term.Text(), "__DONE__") {
			time.Sleep(20 * time.Millisecond)
		}
		got := strings.ReplaceAll(term.Text(), "\r\n", "\n")
		if !strings.Contains(got, wantSuffix) {
			t.Fatalf("real ConPTY resize continuation mismatch: got %q, want substring %q", got, wantSuffix)
		}
	}

	t.Run("full_line_height", func(t *testing.T) {
		run(t, 40, 40, 8, 40, 14, strings.Repeat("a", 40)+"B__DONE__")
	})
	t.Run("wrapped_line_width", func(t *testing.T) {
		run(t, 45, 40, 8, 80, 8, strings.Repeat("a", 45)+"B__DONE__")
	})
}
