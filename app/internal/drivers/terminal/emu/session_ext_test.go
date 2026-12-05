package termemu

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type pipeMockStream struct {
	pr      *io.PipeReader
	pw      *io.PipeWriter
	mu      sync.Mutex
	written bytes.Buffer
	onWrite func([]byte)
	closed  atomic.Bool
}

func newPipeMockStream() *pipeMockStream {
	pr, pw := io.Pipe()
	return &pipeMockStream{pr: pr, pw: pw}
}

func (m *pipeMockStream) Read(p []byte) (int, error) { return m.pr.Read(p) }
func (m *pipeMockStream) Write(p []byte) (int, error) {
	if m.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	cp := append([]byte(nil), p...)
	m.mu.Lock()
	m.written.Write(cp)
	cb := m.onWrite
	m.mu.Unlock()
	if cb != nil {
		cb(cp)
	}
	return len(p), nil
}
func (m *pipeMockStream) Resize(cols, rows int) error { return nil }
func (m *pipeMockStream) Wait() error                 { return nil }
func (m *pipeMockStream) Close() error {
	if m.closed.CompareAndSwap(false, true) {
		_ = m.pw.Close()
		_ = m.pr.Close()
	}
	return nil
}

func (m *pipeMockStream) feed(s string) {
	_, _ = m.pw.Write([]byte(s))
}

func (m *pipeMockStream) feedBytes(b []byte) {
	_, _ = m.pw.Write(b)
}

func snapshotPlainText(snap FrameSnapshot) string {
	var out strings.Builder
	for i, line := range snap.Lines {
		var lb strings.Builder
		for _, c := range line.Cells {
			if c.Width == 0 {
				continue
			}
			if c.Text == "" {
				lb.WriteByte(' ')
			} else {
				lb.WriteString(c.Text)
			}
		}
		out.WriteString(strings.TrimRight(lb.String(), " "))
		if i < len(snap.Lines)-1 {
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting: %s", msg)
}

func TestSessionPauseFreezeAndResume(t *testing.T) {
	st := newPipeMockStream()
	sess := NewSession("pause-test", st, 80, 12, SessionHooks{})
	defer sess.Close()

	st.feed("before pause line\r\n")
	waitUntil(t, 2*time.Second, func() bool {
		return strings.Contains(snapshotPlainText(sess.Snapshot()), "before pause line")
	}, "initial output before pause")

	sess.SetPaused(true)
	if !sess.IsPaused() {
		t.Fatalf("expected IsPaused() == true")
	}
	frozen := sess.Snapshot()

	// 暂停期间持续灌入输出：底层流必须正常消费且不阻塞，但冻结快照保持不变
	st.feed("during pause line 1\r\nduring pause line 2\r\n")
	waitUntil(t, 2*time.Second, func() bool {
		return strings.Contains(sess.TailPlainText(10), "during pause line 2")
	}, "underlying stream consumption while paused")

	stillFrozen := sess.Snapshot()
	frozenText := snapshotPlainText(stillFrozen)
	if strings.Contains(frozenText, "during pause") {
		t.Fatalf("paused snapshot must not update with new output, got %q", frozenText)
	}
	if stillFrozen.Revision != frozen.Revision {
		t.Fatalf("paused snapshot revision changed: %d != %d", stillFrozen.Revision, frozen.Revision)
	}

	// 解除暂停后应立刻恢复显示最新实时输出
	sess.SetPaused(false)
	if sess.IsPaused() {
		t.Fatalf("expected IsPaused() == false")
	}
	liveText := snapshotPlainText(sess.Snapshot())
	if !strings.Contains(liveText, "during pause line 2") {
		t.Fatalf("expected live output immediately after unpause, got %q", liveText)
	}
}

func TestSessionResetTerminalAndClearScrollback(t *testing.T) {
	st := newPipeMockStream()
	sess := NewSession("reset-clear-test", st, 80, 10, SessionHooks{})
	defer sess.Close()

	// 写入 25 行产生 scrollback
	var sb strings.Builder
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&sb, "history line %02d\r\n", i)
	}
	st.feed(sb.String())
	waitUntil(t, 2*time.Second, func() bool {
		return strings.Contains(sess.TailPlainText(5), "history line 25")
	}, "scrollback lines written")

	if sess.Snapshot().ScrollbackLen == 0 {
		t.Fatalf("expected non-zero scrollback before ClearScrollback")
	}
	sess.ScrollBy(5)
	if sess.ScrollOffset() == 0 {
		t.Fatalf("expected scroll offset > 0")
	}

	sess.ClearScrollback()
	snap := sess.Snapshot()
	if snap.ScrollbackLen != 0 || sess.ScrollOffset() != 0 {
		t.Fatalf("expected scrollback=0 and offset=0 after ClearScrollback, got sb=%d off=%d", snap.ScrollbackLen, sess.ScrollOffset())
	}
	if !strings.Contains(snapshotPlainText(snap), "history line 25") {
		t.Fatalf("ClearScrollback should keep visible screen content, got %q", snapshotPlainText(snap))
	}

	// 进入备用屏并输出内容，然后调用 ResetTerminal() 发送 RIS (\x1bc) 恢复主屏并清屏
	st.feed("\x1b[?1049h\x1b[31mALT SCREEN GARBAGE")
	waitUntil(t, 2*time.Second, func() bool {
		return sess.Snapshot().AltScreen
	}, "enter alt screen")

	sess.ResetTerminal()
	afterReset := sess.Snapshot()
	if afterReset.AltScreen {
		t.Fatalf("expected AltScreen == false after ResetTerminal()")
	}
	if strings.Contains(snapshotPlainText(afterReset), "ALT SCREEN GARBAGE") {
		t.Fatalf("expected screen reset after ResetTerminal(), got %q", snapshotPlainText(afterReset))
	}
}

func TestSessionLineTimestampsAndBounds(t *testing.T) {
	st := newPipeMockStream()
	sess := NewSession("ts-test", st, 80, 10, SessionHooks{})
	defer sess.Close()

	st.feed("alpha line\r\n")
	waitUntil(t, 2*time.Second, func() bool {
		return strings.Contains(sess.TailPlainText(5), "alpha line")
	}, "alpha line")

	time.Sleep(25 * time.Millisecond)
	st.feed("beta line\r\n")
	waitUntil(t, 2*time.Second, func() bool {
		return strings.Contains(sess.TailPlainText(5), "beta line")
	}, "beta line")

	snap := sess.Snapshot()
	if snap.Lines[0].Timestamp <= 0 || snap.Lines[1].Timestamp <= 0 {
		t.Fatalf("expected non-zero line timestamps, got line0=%d line1=%d", snap.Lines[0].Timestamp, snap.Lines[1].Timestamp)
	}
	if snap.Lines[1].Timestamp < snap.Lines[0].Timestamp {
		t.Fatalf("expected line1 timestamp >= line0 timestamp: %d < %d", snap.Lines[1].Timestamp, snap.Lines[0].Timestamp)
	}
	if snap.Lines[9].Timestamp != 0 {
		t.Fatalf("expected untouched bottom blank line to have timestamp 0, got %d", snap.Lines[9].Timestamp)
	}

	// 验证超过 scrollback 上限时环形缓冲自动裁剪且有界
	sess.SetScrollbackSize(500)
	var bulk strings.Builder
	for i := 0; i < 620; i++ {
		fmt.Fprintf(&bulk, "row-%04d\r\n", i)
	}
	st.feed(bulk.String())
	waitUntil(t, 3*time.Second, func() bool {
		return strings.Contains(sess.TailPlainText(5), "row-0619")
	}, "bulk 620 rows")

	sess.mu.RLock()
	ringCount := sess.tsRing.count
	ringCap := len(sess.tsRing.buf)
	maxAllowed := sess.sbLimit + sess.rows
	sess.mu.RUnlock()
	if ringCount > maxAllowed || ringCap > maxAllowed {
		t.Fatalf("timestamp ring exceeded scrollback bound: count=%d cap=%d max=%d", ringCount, ringCap, maxAllowed)
	}
}

func TestSessionSearchWithOptionsAndExportMatchedLines(t *testing.T) {
	st := newPipeMockStream()
	sess := NewSession("search-ext-test", st, 90, 12, SessionHooks{})
	defer sess.Close()

	st.feed(strings.Join([]string{
		"ERROR: failed to bind port 8080",
		"error: retry timeout on port 9090",
		"INFO: err handling ok, errCode=42, err twice",
		"WARN: disk 95% full at /var/log",
		"",
	}, "\r\n"))

	waitUntil(t, 2*time.Second, func() bool {
		return strings.Contains(sess.TailPlainText(10), "disk 95% full")
	}, "search fixture output")

	// 1. 大小写敏感 vs 不敏感
	mSensitive, err := sess.SearchWithOptions(SearchOptions{Query: "ERROR", CaseSensitive: true})
	if err != nil {
		t.Fatalf("SearchWithOptions case-sensitive failed: %v", err)
	}
	if len(mSensitive) != 1 || mSensitive[0].AbsLine != 0 {
		t.Fatalf("expected 1 case-sensitive match on line 0, got %+v", mSensitive)
	}

	mInsensitive := sess.Search("ERROR")
	if len(mInsensitive) != 2 {
		t.Fatalf("expected 2 case-insensitive matches via Search(), got %+v", mInsensitive)
	}

	// 2. 全词匹配（err 不应匹配 ERROR/error/errCode，应仅匹配第 2 行两处独立 err）
	mWhole, err := sess.SearchWithOptions(SearchOptions{Query: "err", WholeWord: true})
	if err != nil {
		t.Fatalf("SearchWithOptions whole-word failed: %v", err)
	}
	if len(mWhole) != 2 || mWhole[0].AbsLine != 2 || mWhole[1].AbsLine != 2 {
		t.Fatalf("expected 2 whole-word 'err' matches on line 2, got %+v", mWhole)
	}

	// 3. 正则搜索与非法正则报错
	mRegex, err := sess.SearchWithOptions(SearchOptions{Query: `port\s+\d{4}$`, Regex: true})
	if err != nil {
		t.Fatalf("SearchWithOptions regex failed: %v", err)
	}
	if len(mRegex) != 2 {
		t.Fatalf("expected 2 regex matches for 'port \\d{4}$', got %+v", mRegex)
	}
	if _, err := sess.SearchWithOptions(SearchOptions{Query: "[unclosed", Regex: true}); err == nil {
		t.Fatalf("expected error for invalid regex")
	}

	// 4. ExportMatchedLines 去重行号按顺序导出
	exported, count, err := sess.ExportMatchedLines(SearchOptions{Query: "err", WholeWord: true})
	if err != nil {
		t.Fatalf("ExportMatchedLines failed: %v", err)
	}
	if count != 1 || exported != "INFO: err handling ok, errCode=42, err twice" {
		t.Fatalf("unexpected exported matched lines: count=%d text=%q", count, exported)
	}

	exportedPorts, portLines, err := sess.ExportMatchedLines(SearchOptions{Query: `port\s+\d+`, Regex: true})
	if err != nil {
		t.Fatalf("ExportMatchedLines regex failed: %v", err)
	}
	if portLines != 2 || !strings.Contains(exportedPorts, "8080") || !strings.Contains(exportedPorts, "9090") {
		t.Fatalf("unexpected exported regex lines: count=%d text=%q", portLines, exportedPorts)
	}
}

func TestSessionOutputWatchPatternAndSilence(t *testing.T) {
	st := newPipeMockStream()
	sess := NewSession("watch-test", st, 80, 12, SessionHooks{})
	defer sess.Close()
	// 故意设为后台隐藏标签，验证静默监控依然生效
	sess.SetVisible(false)

	type watchHit struct {
		reason string
		detail string
	}
	hitCh := make(chan watchHit, 8)

	// 1. 关键词正则监控（带 ANSI 转义与 NotifyOnce=true）
	sess.SetOutputWatch(OutputWatchConfig{
		Enabled:    true,
		Pattern:    `BUILD\s+FAILED`,
		NotifyOnce: true,
	}, func(reason, detail string) {
		hitCh <- watchHit{reason: reason, detail: detail}
	})

	st.feed("compiling...\r\n\x1b[31mBUILD FAILED\x1b[0m at main.go:12\r\nBUILD FAILED second\r\n")
	select {
	case hit := <-hitCh:
		if hit.reason != "pattern" || !strings.Contains(hit.detail, "BUILD FAILED") || strings.Contains(hit.detail, "\x1b[") {
			t.Fatalf("unexpected pattern watch hit: %+v", hit)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for pattern output watch")
	}

	// NotifyOnce=true 触发一次后应自动关闭且不重复通知
	if sess.OutputWatch().Enabled {
		t.Fatalf("expected watch Enabled == false after NotifyOnce trigger")
	}
	select {
	case extra := <-hitCh:
		t.Fatalf("did not expect second trigger with NotifyOnce=true, got %+v", extra)
	case <-time.After(120 * time.Millisecond):
	}

	// 2. 静默超时监控（SilenceSec=1）
	sess.SetOutputWatch(OutputWatchConfig{
		Enabled:    true,
		SilenceSec: 1,
		NotifyOnce: true,
	}, func(reason, detail string) {
		hitCh <- watchHit{reason: reason, detail: detail}
	})

	st.feed("long build finished\r\n")
	select {
	case hit := <-hitCh:
		if hit.reason != "silence" {
			t.Fatalf("expected silence watch hit, got %+v", hit)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for silence output watch")
	}
}

func TestSessionTailPlainTextAndZmodemHook(t *testing.T) {
	st := newPipeMockStream()
	sess := NewSession("zmodem-hook-test", st, 80, 20, SessionHooks{})
	defer sess.Close()

	// 验证 TailPlainText 自动跳过底部空行
	st.feed("line-1\r\nline-2\r\nline-3")
	waitUntil(t, 2*time.Second, func() bool {
		return strings.Contains(sess.TailPlainText(2), "line-3")
	}, "tail plain text")
	if got := sess.TailPlainText(2); got != "line-2\nline-3" {
		t.Fatalf("TailPlainText(2) = %q, want %q", got, "line-2\nline-3")
	}

	// 挂载 Zmodem 回调并验证通过 Session.readLoop 完成完整 sz 文件下载
	saveDir := t.TempDir()
	payload := []byte("session-zmodem-download-body-1234567890")
	doneCh := make(chan error, 1)

	var step atomic.Int32
	st.mu.Lock()
	st.onWrite = func(b []byte) {
		// 模拟远端 sz 响应本地 ZRINIT -> 发送 ZFILE；响应 ZRPOS -> 发送 ZDATA+ZEOF；响应 ZRINIT -> 发送 ZFIN
		if bytes.Contains(b, []byte("**\x18B01")) {
			cur := step.Add(1)
			if cur == 1 {
				meta := fmt.Sprintf("remote.txt\x00%d 0\x00", len(payload))
				pkt := append(
					EncodeZmodemHeader(ZmodemFrame{Format: ZBIN32, Type: ZFILE}),
					EncodeZmodemSubpacket([]byte(meta), ZCRCW, true)...,
				)
				go st.feedBytes(pkt)
			} else if cur == 2 {
				go st.feedBytes(EncodeZmodemHeader(ZmodemFrame{Format: ZHEX, Type: ZFIN}))
			}
		} else if bytes.Contains(b, []byte("**\x18B09")) {
			var dh ZmodemFrame
			dh.Format = ZBIN32
			dh.Type = ZDATA
			dh.SetPosition(0)
			var eh ZmodemFrame
			eh.Format = ZHEX
			eh.Type = ZEOF
			eh.SetPosition(uint32(len(payload)))
			pkt := EncodeZmodemHeader(dh)
			pkt = append(pkt, EncodeZmodemSubpacket(payload, ZCRCE, true)...)
			pkt = append(pkt, EncodeZmodemHeader(eh)...)
			go st.feedBytes(pkt)
		} else if bytes.Contains(b, []byte("**\x18B08")) {
			go st.feedBytes([]byte("OOpost-zmodem-prompt$ "))
		}
	}
	st.mu.Unlock()

	sess.SetZmodemCallbacks(ZmodemCallbacks{
		OnDownloadStart: func(fileName string, size int64) (string, bool) {
			return filepath.Join(saveDir, fileName), true
		},
		OnComplete: func(dir, fileName, savePath string, err error) {
			doneCh <- err
		},
	})

	st.feedBytes(EncodeZmodemHeader(ZmodemFrame{Format: ZHEX, Type: ZRQINIT}))

	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("session Zmodem download failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for session Zmodem download completion")
	}

	waitUntil(t, 2*time.Second, func() bool {
		return !sess.IsZmodemActive() && strings.Contains(sess.TailPlainText(5), "post-zmodem-prompt$")
	}, "post-zmodem passthrough prompt")

	got, err := os.ReadFile(filepath.Join(saveDir, "remote.txt"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("downloaded file mismatch: err=%v got=%q want=%q", err, string(got), string(payload))
	}

	// 验证 CancelZmodem 对空闲态与活跃态均安全无阻塞
	sess.CancelZmodem()
	if sess.IsZmodemActive() {
		t.Fatalf("expected IsZmodemActive() == false after CancelZmodem")
	}
}
