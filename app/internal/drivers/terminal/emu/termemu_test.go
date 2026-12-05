package termemu

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/ssh"
	"golang.org/x/crypto/ssh"
)

func TestSessionDemoStreamOSC7SearchAndExtract(t *testing.T) {
	var (
		mu      sync.Mutex
		lastCWD string
		dirty   int
	)
	stream := NewDemoStream("deploy", "prod-gpu-01", "/home/deploy", "uname -a")
	sess := NewSession("test-demo-1", stream, 96, 28, SessionHooks{
		OnDirty: func() {
			mu.Lock()
			dirty++
			mu.Unlock()
		},
		OnCWD: func(cwd string) {
			mu.Lock()
			lastCWD = cwd
			mu.Unlock()
		},
	})
	defer sess.Close()
	sess.SetVisible(true)

	// 等待初始输出渲染
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(sess.Search("prod-gpu-01")) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	matches := sess.Search("prod-gpu-01")
	if len(matches) == 0 {
		t.Fatalf("expected banner text 'prod-gpu-01' searchable in terminal buffer")
	}

	// 发送 cd 命令验证 OSC 7 目录跟踪回调
	if err := sess.SendRaw([]byte("cd /home/deploy/projects\r")); err != nil {
		t.Fatalf("SendRaw failed: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		got := lastCWD
		mu.Unlock()
		if got == "/home/deploy/projects" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	gotCWD := lastCWD
	mu.Unlock()
	if gotCWD != "/home/deploy/projects" {
		t.Fatalf("expected OSC 7 CWD '/home/deploy/projects', got %q", gotCWD)
	}

	// 验证快照、行哈希、选区文本提取与 Resize
	snap := sess.Snapshot()
	if snap.Cols != 96 || snap.Rows != 28 || len(snap.Lines) != 28 {
		t.Fatalf("unexpected snapshot dimensions: %dx%d lines=%d", snap.Cols, snap.Rows, len(snap.Lines))
	}
	extracted := sess.ExtractText(0, 0, len(snap.Lines)-1, snap.Cols-1)
	if !strings.Contains(extracted, "prod-gpu-01") {
		t.Fatalf("expected ExtractText to contain hostname, got %q", extracted)
	}

	sess.Resize(120, 36)
	snap2 := sess.Snapshot()
	if snap2.Cols != 120 || snap2.Rows != 36 {
		t.Fatalf("expected resized snapshot 120x36, got %dx%d", snap2.Cols, snap2.Rows)
	}
}

type slowResizeMockStream struct {
	pr          *io.PipeReader
	pw          *io.PipeWriter
	resizeDelay time.Duration
	mu          sync.Mutex
	resizes     [][2]int
	written     []byte
	closed      atomic.Bool
}

func newSlowResizeMockStream(delay time.Duration) *slowResizeMockStream {
	pr, pw := io.Pipe()
	return &slowResizeMockStream{pr: pr, pw: pw, resizeDelay: delay}
}

func (m *slowResizeMockStream) Read(p []byte) (int, error) { return m.pr.Read(p) }
func (m *slowResizeMockStream) Write(p []byte) (int, error) {
	m.mu.Lock()
	m.written = append(m.written, p...)
	m.mu.Unlock()
	return len(p), nil
}
func (m *slowResizeMockStream) Resize(cols, rows int) error {
	time.Sleep(m.resizeDelay)
	m.mu.Lock()
	m.resizes = append(m.resizes, [2]int{cols, rows})
	m.mu.Unlock()
	return nil
}
func (m *slowResizeMockStream) Wait() error { return nil }
func (m *slowResizeMockStream) Close() error {
	if m.closed.CompareAndSwap(false, true) {
		_ = m.pw.Close()
		_ = m.pr.Close()
	}
	return nil
}

func TestSessionAsyncResizeNonBlockingAndSnapshotCache(t *testing.T) {
	st := newSlowResizeMockStream(180 * time.Millisecond)
	sess := NewSession("async-resize-test", st, 80, 24, SessionHooks{})
	defer sess.Close()

	// 1. 连续调用 Resize 时 UI 线程必须即时返回（绝不等待远端 180ms WindowChange RPC）
	t0 := time.Now()
	sess.Resize(90, 26)
	sess.Resize(100, 28)
	sess.Resize(118, 34)
	if elapsed := time.Since(t0); elapsed > 40*time.Millisecond {
		t.Fatalf("Session.Resize blocked caller for %v; must be async non-blocking", elapsed)
	}

	// 2. 验证 Snapshot 修订号未变时 O(1) 复用缓存快照
	snapA := sess.Snapshot()
	snapB := sess.Snapshot()
	if snapA.Revision != snapB.Revision || snapA.Cols != 118 || snapA.Rows != 34 {
		t.Fatalf("expected cached snapshot 118x34 rev=%d, got %+v vs %+v", snapA.Revision, snapA.Cols, snapB.Cols)
	}
	if len(snapA.Lines) > 0 && len(snapB.Lines) > 0 && &snapA.Lines[0] != &snapB.Lines[0] {
		t.Fatalf("expected identical cached snapshot slice header on unchanged revision")
	}

	// 3. 验证 SendRaw 异步送达且不阻塞
	if err := sess.SendRaw([]byte("echo hi\r")); err != nil {
		t.Fatalf("SendRaw failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st.mu.Lock()
		gotW := string(st.written)
		resizes := append([][2]int(nil), st.resizes...)
		st.mu.Unlock()
		if strings.Contains(gotW, "echo hi\r") && len(resizes) > 0 && resizes[len(resizes)-1] == [2]int{118, 34} {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	t.Fatalf("timed out waiting for async resize/write delivery: written=%q resizes=%v", string(st.written), st.resizes)
}

func TestStripANSIAndSessionLoggingExport(t *testing.T) {
	// 1. 验证 StripANSI 精准清除 CSI/OSC/ESC 同时保留 UTF-8 中英文
	raw := "\x1b[31mERROR\x1b[0m: \x1b]7;file://host/var/log\x07\x1b]8;;https://example.com\x1b\\点击查看\x1b]8;;\x1b\\ 部署状态 OK\r\n"
	clean := StripANSI(raw)
	if clean != "ERROR: 点击查看 部署状态 OK\n" {
		t.Fatalf("StripANSI mismatch: got %q", clean)
	}

	// 2. 验证 Session 实时录制日志与纯文本导出
	st := newSlowResizeMockStream(1 * time.Millisecond)
	sess := NewSession("log-test", st, 90, 24, SessionHooks{})
	defer sess.Close()
	sess.SetVisible(true)

	logPath := filepath.Join(t.TempDir(), "prod_session.log")
	if err := sess.StartLogging(logPath, "prod-h100"); err != nil {
		t.Fatalf("StartLogging failed: %v", err)
	}
	if !sess.IsLogging() || sess.LogPath() != logPath {
		t.Fatalf("expected active logging at %q, got active=%v path=%q", logPath, sess.IsLogging(), sess.LogPath())
	}

	_, _ = st.pw.Write([]byte("\x1b[32mINFO\x1b[0m service started on https://api.prod.internal:8000\r\n\x1b[31mERROR\x1b[0m disk near limit\r\n"))

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(sess.ExportTranscript(), "disk near limit") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	sess.StopLogging()
	if sess.IsLogging() {
		t.Fatalf("expected IsLogging() == false after StopLogging()")
	}

	diskBytes, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile log failed: %v", err)
	}
	diskText := string(diskBytes)
	if !strings.Contains(diskText, "=== prod-h100") || !strings.Contains(diskText, "INFO service started") || !strings.Contains(diskText, "ERROR disk near limit") {
		t.Fatalf("unexpected log file content: %q", diskText)
	}
	if strings.Contains(diskText, "\x1b[") {
		t.Fatalf("log file should not contain raw ANSI escapes: %q", diskText)
	}

	transcript := sess.ExportTranscript()
	if !strings.Contains(transcript, "service started") || !strings.Contains(transcript, "disk near limit") {
		t.Fatalf("ExportTranscript missing expected output: %q", transcript)
	}
}

func TestSessionLoggerStreamingSplitANSIAndUTF8(t *testing.T) {
	// 回归 #19：颜色 ANSI 序列与中文 UTF-8 字节跨 Read 分块拆包时不得产生 "1m" 残留或 \uFFFD 乱码
	logPath := filepath.Join(t.TempDir(), "split_chunks.log")
	lg, err := OpenSessionLogger(logPath, "split-test")
	if err != nil {
		t.Fatal(err)
	}
	zh := []byte("中文链接")
	chunks := [][]byte{
		[]byte("\x1b[3"),             // CSI 拆包前半段
		[]byte("1mERROR "),           // CSI 拆包后半段
		zh[:2],                       // UTF-8 '中' 前 2 字节
		zh[2:4],                      // UTF-8 '中' 尾字节 + '文' 首字节
		zh[4:6],                      // UTF-8 '文' 剩余 2 字节
		[]byte("\x1b]8;;https://ex"), // OSC 8 拆包前半段
		[]byte("ample.com\x07"),      // OSC 8 终结
		zh[6:],                       // "链接"
		[]byte("\x1b]8;;\x1b"),       // OSC ST 拆包
		[]byte("\\\r\n"),             // ST 尾字节 + 换行
	}
	for _, ch := range chunks {
		lg.WriteRaw(ch)
	}
	if err := lg.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "ERROR 中文链接") {
		t.Fatalf("expected clean 'ERROR 中文链接' across split chunks (#19), got %q", text)
	}
	if strings.Contains(text, "1m") || strings.ContainsRune(text, '\uFFFD') {
		t.Fatalf("corrupted ANSI/UTF-8 residue detected in streaming log (#19): %q", text)
	}
}

func TestSSHStreamCleanExitVsUnexpectedDisconnect(t *testing.T) {
	// 回归 #12：正常 exit / Ctrl+D（返回 exit-status）不触发意外断线；网络强断（无 exit-status）必须判定为意外断线
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	var abruptMode atomic.Bool
	srvCfg := &ssh.ServerConfig{
		PasswordCallback: func(conn ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			return &ssh.Permissions{}, nil
		},
	}
	srvCfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			raw, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc, chans, reqs, herr := ssh.NewServerConn(c, srvCfg)
				if herr != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, rch, err := nc.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range rch {
							if req.WantReply {
								_ = req.Reply(true, nil)
							}
							if req.Type == "shell" {
								time.Sleep(40 * time.Millisecond)
								if abruptMode.Load() {
									// 模拟网络强断：不发送 exit-status 直接关闭底层 TCP
									_ = sc.Close()
									return
								}
								// 模拟正常输入 exit / Ctrl+D：发送 exit-status=0 后关闭通道
								_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
								return
							}
						}
					}()
				}
			}(raw)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port := 0
	for _, ch := range portStr {
		port = port*10 + int(ch-'0')
	}
	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	pool := sshcore.NewPool(store)
	defer pool.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	// 场景 A：正常 exit 退出
	abruptMode.Store(false)
	profClean, _ := store.SaveHost(sshcore.HostProfile{Name: "clean-exit", Host: host, Port: port, User: "u", AuthType: sshcore.AuthPassword, Password: "p"})
	leaseA, err := pool.Acquire(ctx, profClean)
	if err != nil {
		t.Fatal(err)
	}
	streamA, err := OpenSSHStream(ctx, leaseA, 80, 24, "")
	if err != nil {
		t.Fatal(err)
	}
	exitChA := make(chan error, 1)
	sessA := NewSession("s-clean", streamA, 80, 24, SessionHooks{
		OnExit: func(err error) { exitChA <- err },
	})
	defer sessA.Close()
	select {
	case errA := <-exitChA:
		if IsUnexpectedDisconnect(errA) {
			t.Fatalf("clean shell exit should NOT be classified as unexpected disconnect (#12), got err=%v", errA)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for clean exit OnExit")
	}
	pool.Release(profClean.ID, true)

	// 场景 B：底层网络中断（无 exit-status）
	abruptMode.Store(true)
	profDrop, _ := store.SaveHost(sshcore.HostProfile{Name: "abrupt-drop", Host: host, Port: port, User: "u", AuthType: sshcore.AuthPassword, Password: "p"})
	leaseB, err := pool.Acquire(ctx, profDrop)
	if err != nil {
		t.Fatal(err)
	}
	streamB, err := OpenSSHStream(ctx, leaseB, 80, 24, "")
	if err != nil {
		t.Fatal(err)
	}
	exitChB := make(chan error, 1)
	sessB := NewSession("s-drop", streamB, 80, 24, SessionHooks{
		OnExit: func(err error) { exitChB <- err },
	})
	defer sessB.Close()
	select {
	case errB := <-exitChB:
		if !IsUnexpectedDisconnect(errB) {
			t.Fatalf("abrupt disconnect MUST be classified as unexpected disconnect (#12), got err=%v", errB)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for abrupt disconnect OnExit")
	}
}
