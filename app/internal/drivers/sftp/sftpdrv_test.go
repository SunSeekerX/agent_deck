package sftpdrv

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/drivers/ssh"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// startTestSFTPServer 启动带真实 pkg/sftp.NewServer 的内存态 SSH+SFTP 服务器
func startTestSFTPServer(t *testing.T, workDir, password string) (host string, port int, cleanup func()) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == password {
				return &ssh.Permissions{}, nil
			}
			return nil, io.EOF
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					if newCh.ChannelType() != "session" {
						_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					ch, reqCh, err := newCh.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range reqCh {
							if req.Type == "subsystem" && len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
								_ = req.Reply(true, nil)
								srv, serr := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(workDir))
								if serr == nil {
									_ = srv.Serve()
									_ = srv.Close()
								}
								return
							}
							if req.WantReply {
								_ = req.Reply(false, nil)
							}
						}
					}()
				}
			}(conn)
		}
	}()

	h, pStr, _ := net.SplitHostPort(ln.Addr().String())
	p := 0
	for _, ch := range pStr {
		p = p*10 + int(ch-'0')
	}
	return h, p, func() {
		_ = ln.Close()
		<-done
	}
}

func TestSFTPAtomicEditTransfersAndRemoteAgentDiscovery(t *testing.T) {
	remoteHome := t.TempDir()
	// 预置远端 Linux AI Agent 配置与 Rules（模拟真实远端主机）
	claudeDir := filepath.Join(remoteHome, ".claude")
	codexDir := filepath.Join(remoteHome, ".codex")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(`{"model":"claude-sonnet-4-5","env":{"ANTHROPIC_BASE_URL":"https://api.example.com"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeDir, "CLAUDE.md"), []byte("# Remote Claude Rules\nUse strict Go.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir, "config.toml"), []byte("model = \"gpt-5.4\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	host, port, stopSrv := startTestSFTPServer(t, remoteHome, "sftppass")
	defer stopSrv()

	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	prof, err := store.SaveHost(sshcore.HostProfile{
		Name:     "remote-dev",
		Host:     host,
		Port:     port,
		User:     "dev",
		AuthType: sshcore.AuthPassword,
		Password: "sftppass",
		OSFamily: "ubuntu",
	})
	if err != nil {
		t.Fatal(err)
	}

	pool := sshcore.NewPool(store)
	defer pool.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	lease, err := pool.Acquire(ctx, prof)
	if err != nil {
		t.Fatalf("pool.Acquire failed: %v", err)
	}

	mgr := NewManager()
	defer mgr.CloseAll()

	// 1. 验证 ListDir / Mkdir / WriteTextFileAtomic / ReadTextFile / Rename / Remove
	resolvedHome, entries, err := mgr.ListDir(ctx, lease, "~")
	if err != nil || len(entries) < 2 {
		t.Fatalf("ListDir failed: resolved=%q len=%d err=%v", resolvedHome, len(entries), err)
	}

	subDir := filepath.ToSlash(filepath.Join(resolvedHome, "sub_work"))
	if err := mgr.Mkdir(ctx, lease, subDir); err != nil {
		t.Fatalf("Mkdir failed: %v", err)
	}
	targetFile := filepath.ToSlash(filepath.Join(resolvedHome, "hello.json"))
	if err := mgr.WriteTextFileAtomic(ctx, lease, targetFile, `{"v":1}`); err != nil {
		t.Fatalf("WriteTextFileAtomic v1 failed: %v", err)
	}
	if err := mgr.WriteTextFileAtomic(ctx, lease, targetFile, `{"v":2,"atomic":true}`); err != nil {
		t.Fatalf("WriteTextFileAtomic v2 failed: %v", err)
	}
	gotText, _, err := mgr.ReadTextFile(ctx, lease, targetFile, DefaultMaxEditBytes)
	if err != nil || gotText != `{"v":2,"atomic":true}` {
		t.Fatalf("ReadTextFile mismatch: got %q err=%v", gotText, err)
	}
	// 保护校验：禁止删除根目录 "/"
	if err := mgr.Remove(ctx, lease, "/"); err == nil {
		t.Fatalf("expected Remove('/') to be blocked")
	}

	// 2. 验证 TransferQueue 上传与下载
	tq := NewTransferQueue(mgr, 2)
	localUploadDir := t.TempDir()
	localSrc := filepath.Join(localUploadDir, "upload_payload.txt")
	if err := os.WriteFile(localSrc, []byte("AGENTDECK_SFTP_UPLOAD_OK"), 0o644); err != nil {
		t.Fatal(err)
	}
	upItem, err := tq.EnqueueUpload(lease, localSrc, resolvedHome)
	if err != nil {
		t.Fatalf("EnqueueUpload failed: %v", err)
	}
	waitTransferDone(t, tq, upItem.ID)

	localDownDir := t.TempDir()
	remoteUploaded := filepath.ToSlash(filepath.Join(resolvedHome, "upload_payload.txt"))
	downItem, err := tq.EnqueueDownload(lease, remoteUploaded, localDownDir, 24)
	if err != nil {
		t.Fatalf("EnqueueDownload failed: %v", err)
	}
	waitTransferDone(t, tq, downItem.ID)
	rawDown, err := os.ReadFile(filepath.Join(localDownDir, "upload_payload.txt"))
	if err != nil || string(rawDown) != "AGENTDECK_SFTP_UPLOAD_OK" {
		t.Fatalf("downloaded payload mismatch: %q err=%v", string(rawDown), err)
	}

	// 3. 验证远端 AI Agent 与 Rules 自动发现
	disc, err := mgr.DiscoverRemoteHost(ctx, lease, &sshcore.RemoteStats{
		HomeDir:   resolvedHome,
		OSFamily:  "ubuntu",
		OSVersion: "24.04",
		OSPretty:  "Ubuntu 24.04 LTS",
	})
	if err != nil {
		t.Fatalf("DiscoverRemoteHost failed: %v", err)
	}
	if disc.Env.Kind != envscan.KindSSH || disc.Env.ID != "ssh:"+prof.ID {
		t.Fatalf("unexpected remote env: %+v", disc.Env)
	}
	foundClaude, foundCodex := false, false
	for _, ag := range disc.Agents {
		if ag.Spec.ID == "claude" && ag.Visual.Model == "claude-sonnet-4-5" {
			foundClaude = true
		}
		if ag.Spec.ID == "codex" {
			foundCodex = true
		}
		if !strings.HasPrefix(ag.PrimaryConfigPath, RemotePathPrefix) {
			t.Fatalf("expected ssh:// remote URI, got %q", ag.PrimaryConfigPath)
		}
	}
	if !foundClaude || !foundCodex {
		t.Fatalf("expected both claude and codex discovered remotely, got %+v", disc.Agents)
	}
	if len(disc.Rules) == 0 {
		t.Fatalf("expected remote CLAUDE.md rule discovered")
	}

	// 4. 验证 URI 编解码往返
	uri := FormatRemoteURI("host-1", "/home/deploy/.claude/settings.json")
	hid, rp, ok := ParseRemoteURI(uri)
	if !ok || hid != "host-1" || rp != "/home/deploy/.claude/settings.json" {
		t.Fatalf("ParseRemoteURI mismatch: ok=%v hid=%q rp=%q", ok, hid, rp)
	}

	// 5. 回归 #9：Rename 遇到同名目标文件必须明确拒绝并返回 os.ErrExist，绝不静默覆盖丢失内容
	fileA := filepath.ToSlash(filepath.Join(resolvedHome, "rename_a.txt"))
	fileB := filepath.ToSlash(filepath.Join(resolvedHome, "rename_b.txt"))
	if err := mgr.WriteTextFileAtomic(ctx, lease, fileA, "CONTENT_A"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.WriteTextFileAtomic(ctx, lease, fileB, "CONTENT_B_KEEP"); err != nil {
		t.Fatal(err)
	}
	rerr := mgr.Rename(ctx, lease, fileA, fileB)
	if !errors.Is(rerr, os.ErrExist) {
		t.Fatalf("expected Rename to reject overwriting existing file with os.ErrExist (#9), got %v", rerr)
	}
	gotB, _, err := mgr.ReadTextFile(ctx, lease, fileB, DefaultMaxEditBytes)
	if err != nil || gotB != "CONTENT_B_KEEP" {
		t.Fatalf("existing destination file B was corrupted on blocked Rename: got %q err=%v", gotB, err)
	}

	// 6. 回归 #20：拖拽上传使用 "~" 或 "" 时必须正确展开到远端 $HOME，绝不创建名为 "~" 的字面子目录
	tildeSrc := filepath.Join(localUploadDir, "dropped_to_home.txt")
	if err := os.WriteFile(tildeSrc, []byte("TILDE_OK"), 0o644); err != nil {
		t.Fatal(err)
	}
	upTilde, err := tq.EnqueueUpload(lease, tildeSrc, "~")
	if err != nil {
		t.Fatalf("EnqueueUpload(~) failed: %v", err)
	}
	waitTransferDone(t, tq, upTilde.ID)
	if _, statErr := os.Stat(filepath.Join(remoteHome, "~")); statErr == nil {
		t.Fatalf("literal '~' directory was mistakenly created on remote home (#20)")
	}
	gotHomeBytes, err := os.ReadFile(filepath.Join(remoteHome, "dropped_to_home.txt"))
	if err != nil || string(gotHomeBytes) != "TILDE_OK" {
		t.Fatalf("expected file uploaded directly into remote home, got %q err=%v", string(gotHomeBytes), err)
	}

	// 7. 回归 #22：ParsePOSIXOctalMode / FormatPOSIXOctalMode 与 Chmod 必须保留 sticky/setgid/setuid 特殊位
	mSticky, err := ParsePOSIXOctalMode("1777")
	if err != nil || mSticky&fs.ModeSticky == 0 || mSticky.Perm() != 0o777 || FormatPOSIXOctalMode(mSticky) != "1777" {
		t.Fatalf("Parse/FormatPOSIXOctalMode sticky mismatch: mode=%v fmt=%q err=%v", mSticky, FormatPOSIXOctalMode(mSticky), err)
	}
	mSetgid, err := ParsePOSIXOctalMode("2755")
	if err != nil || mSetgid&fs.ModeSetgid == 0 || mSetgid.Perm() != 0o755 || FormatPOSIXOctalMode(mSetgid) != "2755" {
		t.Fatalf("Parse/FormatPOSIXOctalMode setgid mismatch: mode=%v fmt=%q err=%v", mSetgid, FormatPOSIXOctalMode(mSetgid), err)
	}
	if err := mgr.Chmod(ctx, lease, fileA, mSticky); err != nil {
		t.Fatalf("Chmod with sticky bit failed: %v", err)
	}
}

func waitTransferDone(t *testing.T, tq *TransferQueue, id string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		for _, it := range tq.Snapshot() {
			if it.ID == id {
				switch it.State {
				case StateCompleted:
					return
				case StateFailed, StateCanceled:
					t.Fatalf("transfer %s ended with %s: %s", id, it.State, it.Error)
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("transfer %s timed out", id)
}

type probeWriteHandler struct {
	delay     time.Duration
	blockCh   <-chan struct{}
	entered   chan struct{}
	enterOnce sync.Once
	inFlight  atomic.Int32
	maxFlight atomic.Int32
}

func (h *probeWriteHandler) WriteAt(p []byte, _ int64) (int, error) {
	cur := h.inFlight.Add(1)
	defer h.inFlight.Add(-1)
	for {
		prev := h.maxFlight.Load()
		if cur <= prev || h.maxFlight.CompareAndSwap(prev, cur) {
			break
		}
	}
	if h.entered != nil {
		h.enterOnce.Do(func() { close(h.entered) })
	}
	if h.blockCh != nil {
		<-h.blockCh
	}
	if h.delay > 0 {
		time.Sleep(h.delay)
	}
	return len(p), nil
}

type probeReadHandler struct {
	blockCh   <-chan struct{}
	entered   chan struct{}
	enterOnce sync.Once
}

func (h *probeReadHandler) ReadAt(p []byte, _ int64) (int, error) {
	if h.entered != nil {
		h.enterOnce.Do(func() { close(h.entered) })
	}
	if h.blockCh != nil {
		<-h.blockCh
	}
	return 0, io.EOF
}

type probeSFTPRepo struct {
	writer *probeWriteHandler
	reader *probeReadHandler
}

func (r *probeSFTPRepo) Fileread(_ *sftp.Request) (io.ReaderAt, error) {
	if r.reader != nil {
		return r.reader, nil
	}
	return bytes.NewReader(nil), nil
}

func (r *probeSFTPRepo) Filewrite(_ *sftp.Request) (io.WriterAt, error) {
	return r.writer, nil
}

type probeFileInfo struct {
	name string
	size int64
}

func (fi probeFileInfo) Name() string       { return fi.name }
func (fi probeFileInfo) Size() int64        { return fi.size }
func (fi probeFileInfo) Mode() fs.FileMode  { return 0o644 }
func (fi probeFileInfo) ModTime() time.Time { return time.Time{} }
func (fi probeFileInfo) IsDir() bool        { return false }
func (fi probeFileInfo) Sys() any           { return nil }

type probeListerAt []os.FileInfo

func (l probeListerAt) ListAt(dst []os.FileInfo, offset int64) (int, error) {
	if offset >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(dst, l[offset:])
	if offset+int64(n) >= int64(len(l)) {
		return n, io.EOF
	}
	return n, nil
}

func (r *probeSFTPRepo) Filecmd(_ *sftp.Request) error { return nil }
func (r *probeSFTPRepo) Filelist(req *sftp.Request) (sftp.ListerAt, error) {
	if r.reader != nil {
		return probeListerAt{probeFileInfo{name: filepath.Base(req.Filepath), size: 128 * 1024}}, nil
	}
	return nil, os.ErrNotExist
}

func newInMemorySFTPClient(t *testing.T, repo *probeSFTPRepo) (*sftp.Client, func()) {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	rwc := struct {
		io.Reader
		io.WriteCloser
	}{Reader: c2sR, WriteCloser: s2cW}

	srv := sftp.NewRequestServer(rwc, sftp.Handlers{
		FileGet:  repo,
		FilePut:  repo,
		FileCmd:  repo,
		FileList: repo,
	})
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = srv.Serve()
	}()

	cli, err := sftp.NewClientPipe(
		s2cR,
		c2sW,
		sftp.MaxPacketChecked(32768),
		sftp.UseConcurrentReads(true),
		sftp.UseConcurrentWrites(true),
		sftp.MaxConcurrentRequestsPerFile(maxSFTPPipelineConcurrency),
	)
	if err != nil {
		_ = c2sW.Close()
		_ = s2cW.Close()
		_ = srv.Close()
		t.Fatalf("sftp.NewClientPipe failed: %v", err)
	}
	cleanup := func() {
		// 先关闭双向管道与服务端使 clientConn.recv 立即收到 EOF 并解除 WaitGroup，再关闭 cli
		_ = c2sW.Close()
		_ = s2cW.Close()
		_ = c2sR.Close()
		_ = s2cR.Close()
		_ = srv.Close()
		_ = cli.Close()
		select {
		case <-srvDone:
		case <-time.After(2 * time.Second):
		}
	}
	return cli, cleanup
}

func TestSFTPUploadProgressReaderPreservesConcurrentPipelining(t *testing.T) {
	writer := &probeWriteHandler{delay: 40 * time.Millisecond}
	cli, cleanup := newInMemorySFTPClient(t, &probeSFTPRepo{writer: writer})
	defer cleanup()

	payload := bytes.Repeat([]byte("A"), 256*1024) // 8 packets at 32 KiB
	f, err := cli.Create("/upload_pipelined.bin")
	if err != nil {
		t.Fatalf("cli.Create failed: %v", err)
	}
	defer func() { _ = f.Close() }()

	tq := NewTransferQueue(nil, 1)
	job := &transferJob{item: TransferItem{ID: "job-pipe"}}
	if err := tq.copyWithProgressAndHash(context.Background(), job, f, bytes.NewReader(payload), nil); err != nil {
		t.Fatalf("copyWithProgressAndHash failed: %v", err)
	}
	if got := writer.maxFlight.Load(); got < 4 {
		t.Fatalf("expected concurrent upload pipelining (>=4 in-flight writes), got maxInFlight=%d", got)
	}
}

func TestSFTPCancelInterruptsHungTransferImmediately(t *testing.T) {
	t.Run("hung_upload", func(t *testing.T) {
		release := make(chan struct{})
		writer := &probeWriteHandler{
			blockCh: release,
			entered: make(chan struct{}),
		}
		cli, cleanup := newInMemorySFTPClient(t, &probeSFTPRepo{writer: writer})
		defer func() {
			close(release)
			cleanup()
		}()

		tq := NewTransferQueue(nil, 1)
		upFile, err := cli.Create("/hung_upload.bin")
		if err != nil {
			t.Fatalf("cli.Create failed: %v", err)
		}
		upCtx, cancelUp := context.WithCancel(context.Background())
		upErrCh := make(chan error, 1)
		go func() {
			job := &transferJob{item: TransferItem{ID: "job-hung-up"}}
			upErrCh <- tq.copyWithProgressAndHash(upCtx, job, upFile, bytes.NewReader(bytes.Repeat([]byte("U"), 128*1024)), nil)
		}()

		select {
		case <-writer.entered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for hung upload to enter server write handler")
		}

		cancelUp()
		select {
		case err := <-upErrCh:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled on hung upload, got %v", err)
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatal("upload cancel blocked waiting for hung server reply / File.Close mutex")
		}
	})

	t.Run("hung_download", func(t *testing.T) {
		release := make(chan struct{})
		reader := &probeReadHandler{
			blockCh: release,
			entered: make(chan struct{}),
		}
		cli, cleanup := newInMemorySFTPClient(t, &probeSFTPRepo{reader: reader})
		defer func() {
			close(release)
			cleanup()
		}()

		tq := NewTransferQueue(nil, 1)
		downFile, err := cli.Open("/hung_download.bin")
		if err != nil {
			t.Fatalf("cli.Open failed: %v", err)
		}
		downCtx, cancelDown := context.WithCancel(context.Background())
		downErrCh := make(chan error, 1)
		go func() {
			job := &transferJob{item: TransferItem{ID: "job-hung-down"}}
			var sink bytes.Buffer
			downErrCh <- tq.copyWithProgressAndHash(downCtx, job, &sink, downFile, nil)
		}()

		select {
		case <-reader.entered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for hung download to enter server read handler")
		}

		cancelDown()
		select {
		case err := <-downErrCh:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled on hung download, got %v", err)
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatal("download cancel blocked waiting for hung server reply / File.Close mutex")
		}
	})
}

type atomicPolicySFTPRepo struct {
	raceName          string
	failMode          bool
	chmodCalled       bool
	usedPosixRename   bool
	flags             []sftp.FileOpenFlags
	zeroMode          bool
	chmodMode         uint32
	mu                sync.Mutex
	files             map[string][]byte
	denyTmpCreate     bool
	statErr           error
	truncatedExisting bool
}

type atomicMemWriterAt struct {
	repo *atomicPolicySFTPRepo
	path string
}

func (w *atomicMemWriterAt) WriteAt(p []byte, off int64) (int, error) {
	w.repo.mu.Lock()
	defer w.repo.mu.Unlock()
	cur := w.repo.files[w.path]
	end := int(off) + len(p)
	if end > len(cur) {
		grown := make([]byte, end)
		copy(grown, cur)
		cur = grown
	}
	copy(cur[off:], p)
	w.repo.files[w.path] = cur
	return len(p), nil
}

func (r *atomicPolicySFTPRepo) Fileread(req *sftp.Request) (io.ReaderAt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.files[req.Filepath]
	if !ok {
		return nil, os.ErrNotExist
	}
	return bytes.NewReader(append([]byte(nil), b...)), nil
}

func (r *atomicPolicySFTPRepo) Filewrite(req *sftp.Request) (io.WriterAt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	base := filepath.Base(req.Filepath)
	flags := req.Pflags()
	r.flags = append(r.flags, flags)
	if r.raceName != "" && strings.HasPrefix(base, ".agentdeck_tmp_") {
		r.files[r.raceName] = []byte("new target")
	}
	if r.denyTmpCreate && strings.HasPrefix(base, ".agentdeck_tmp_") {
		return nil, os.ErrPermission
	}
	if _, exists := r.files[req.Filepath]; exists {
		if flags.Excl {
			return nil, os.ErrExist
		}
		r.truncatedExisting = true
	}
	r.files[req.Filepath] = []byte{}
	return &atomicMemWriterAt{repo: r, path: req.Filepath}, nil
}

func (r *atomicPolicySFTPRepo) PosixRename(req *sftp.Request) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.usedPosixRename = true
	b, ok := r.files[req.Filepath]
	if !ok {
		return os.ErrNotExist
	}
	r.files[req.Target] = b
	delete(r.files, req.Filepath)
	return nil
}

func (r *atomicPolicySFTPRepo) Filecmd(req *sftp.Request) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch req.Method {
	case "Setstat":
		r.chmodCalled = true
		r.chmodMode = req.Attributes().Mode
		if r.failMode {
			return os.ErrPermission
		}
	case "Rename":
		if _, exists := r.files[req.Target]; exists {
			return os.ErrExist
		}
		b, ok := r.files[req.Filepath]
		if !ok {
			return os.ErrNotExist
		}
		r.files[req.Target] = append([]byte(nil), b...)
		delete(r.files, req.Filepath)
	case "Remove":
		delete(r.files, req.Filepath)
	}
	return nil
}

type atomicPolicyInfo struct{ probeFileInfo }

func (fi atomicPolicyInfo) Mode() fs.FileMode { return 0 }

func (r *atomicPolicySFTPRepo) Filelist(req *sftp.Request) (sftp.ListerAt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.statErr != nil {
		return nil, r.statErr
	}
	b, ok := r.files[req.Filepath]
	if !ok {
		return nil, os.ErrNotExist
	}
	info := probeFileInfo{name: filepath.Base(req.Filepath), size: int64(len(b))}
	if r.zeroMode {
		return probeListerAt{atomicPolicyInfo{info}}, nil
	}
	return probeListerAt{info}, nil
}

func newAtomicPolicySFTPClient(t *testing.T, repo *atomicPolicySFTPRepo) (*sftp.Client, func()) {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	rwc := struct {
		io.Reader
		io.WriteCloser
	}{Reader: c2sR, WriteCloser: s2cW}
	srv := sftp.NewRequestServer(rwc, sftp.Handlers{
		FileGet:  repo,
		FilePut:  repo,
		FileCmd:  repo,
		FileList: repo,
	})
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = srv.Serve()
	}()
	cli, err := sftp.NewClientPipe(s2cR, c2sW, sftp.MaxPacketChecked(32768))
	if err != nil {
		t.Fatalf("sftp.NewClientPipe failed: %v", err)
	}
	return cli, func() {
		_ = c2sW.Close()
		_ = s2cW.Close()
		_ = c2sR.Close()
		_ = s2cR.Close()
		_ = srv.Close()
		_ = cli.Close()
		select {
		case <-srvDone:
		case <-time.After(2 * time.Second):
		}
	}
}

func TestWriteBytesAtomicRefusesTruncatingExistingFileAndPreservesRawBytes(t *testing.T) {
	t.Parallel()
	origGB18030 := []byte{0xD6, 0xD0, 0xCE, 0xC4, 0x0D, 0x0A} // "中文\r\n" in GB18030
	repo := &atomicPolicySFTPRepo{
		files: map[string][]byte{
			"/srv/locked/config.ini": append([]byte(nil), origGB18030...),
		},
		denyTmpCreate: true,
	}
	cli, cleanup := newAtomicPolicySFTPClient(t, repo)
	defer cleanup()

	mgr := NewManager()
	lease := &sshcore.Lease{HostID: "atomic-host", Client: &ssh.Client{}}
	cc := &cachedClient{lease: lease, client: cli, home: "/srv"}
	cc.lastVerifiedNano.Store(time.Now().UnixNano())
	mgr.clients[lease.HostID] = cc

	ctx := context.Background()

	// 1. Existing file + temp creation denied MUST fail without truncating the original file.
	if _, err := mgr.WriteBytesAtomic(ctx, lease, "/srv/locked/config.ini", []byte("partial-bad")); err == nil {
		t.Fatalf("expected WriteBytesAtomic to fail when temp file creation is denied for existing file")
	}
	repo.mu.Lock()
	truncated := repo.truncatedExisting
	repo.mu.Unlock()
	if truncated {
		t.Fatalf("WriteBytesAtomic fell back to truncating the existing remote file")
	}
	got, _, err := mgr.ReadRawBytes(ctx, lease, "/srv/locked/config.ini", DefaultMaxEditBytes)
	if err != nil {
		t.Fatalf("ReadRawBytes failed: %v", err)
	}
	if !bytes.Equal(got, origGB18030) {
		t.Fatalf("original remote GB18030 bytes altered: got %x want %x", got, origGB18030)
	}

	// 2. When temp creation is allowed, atomic replace preserves exact arbitrary non-UTF-8 bytes (UTF-16 LE BOM).
	repo.mu.Lock()
	repo.denyTmpCreate = false
	repo.mu.Unlock()
	utf16Payload := []byte{0xFF, 0xFE, 'H', 0x00, 'i', 0x00}
	st, err := mgr.WriteBytesAtomic(ctx, lease, "/srv/locked/config.ini", utf16Payload)
	if err != nil {
		t.Fatalf("WriteBytesAtomic with temp file allowed failed: %v", err)
	}
	if st == nil || st.Size() != int64(len(utf16Payload)) {
		t.Fatalf("expected updated FileInfo size %d, got %+v", len(utf16Payload), st)
	}
	got2, _, err := mgr.ReadRawBytes(ctx, lease, "/srv/locked/config.ini", DefaultMaxEditBytes)
	if err != nil || !bytes.Equal(got2, utf16Payload) {
		t.Fatalf("raw UTF-16 bytes roundtrip mismatch: got %x want %x err=%v", got2, utf16Payload, err)
	}

	// 3. Non-ErrNotExist Stat failure (e.g. permission denied) + temp create denied MUST NEVER treat target as missing or truncate it (#5).
	repo.mu.Lock()
	repo.denyTmpCreate = true
	repo.statErr = os.ErrPermission
	repo.truncatedExisting = false
	repo.mu.Unlock()
	if _, err := mgr.WriteBytesAtomic(ctx, lease, "/srv/locked/config.ini", []byte("must-not-truncate")); err == nil {
		t.Fatalf("expected WriteBytesAtomic to fail when Stat returns permission error")
	}
	repo.mu.Lock()
	truncatedOnPerm := repo.truncatedExisting
	repo.statErr = nil
	repo.mu.Unlock()
	if truncatedOnPerm {
		t.Fatalf("WriteBytesAtomic truncated existing file after non-NotExist Stat error")
	}
	got3, _, err := mgr.ReadRawBytes(ctx, lease, "/srv/locked/config.ini", DefaultMaxEditBytes)
	if err != nil || !bytes.Equal(got3, utf16Payload) {
		t.Fatalf("existing file altered after Stat error: got %x want %x err=%v", got3, utf16Payload, err)
	}

	// 4. ResolvePath preserves legal POSIX trailing spaces (#21).
	if resolved := ResolvePath("/srv/app/trailing ", "/home/u"); resolved != "/srv/app/trailing " {
		t.Fatalf("ResolvePath stripped legal trailing space: got %q", resolved)
	}
}

func TestSFTPEditorExclusiveCreateAndPermissions(t *testing.T) {
	for _, mode := range []string{"create", "fallback", "appeared", "appeared_fallback", "already_exists", "chmod_denied", "permission_zero"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			const name = "/srv/target.txt "
			repo := &atomicPolicySFTPRepo{files: map[string][]byte{}, denyTmpCreate: strings.Contains(mode, "fallback"), failMode: mode == "chmod_denied", zeroMode: mode == "permission_zero"}
			if strings.HasPrefix(mode, "appeared") {
				repo.raceName = name
			}
			if repo.failMode || repo.zeroMode || mode == "already_exists" {
				repo.files[name] = []byte("original")
			}
			cli, cleanup := newAtomicPolicySFTPClient(t, repo)
			defer cleanup()
			mgr := NewManager()
			lease := &sshcore.Lease{HostID: "editor", Client: &ssh.Client{}}
			cc := &cachedClient{lease: lease, client: cli, home: "/srv"}
			cc.lastVerifiedNano.Store(time.Now().UnixNano())
			mgr.clients[lease.HostID] = cc
			var err error
			if repo.failMode || repo.zeroMode || mode == "appeared" {
				_, err = mgr.WriteBytesAtomic(context.Background(), lease, name, []byte("replacement"))
			} else {
				_, err = mgr.CreateBytesAtomic(context.Background(), lease, name, []byte("replacement"))
			}
			repo.mu.Lock()
			defer repo.mu.Unlock()
			want := "replacement"
			if repo.raceName != "" {
				want = "new target"
			} else if repo.failMode || mode == "already_exists" {
				want = "original"
			}
			if (err == nil) != (want == "replacement") || string(repo.files[name]) != want || len(repo.files) != 1 || repo.truncatedExisting {
				t.Fatalf("unexpected remote state in %s: files=%q err=%v", mode, repo.files, err)
			}
			if (repo.failMode || repo.zeroMode) && !repo.chmodCalled || repo.zeroMode && repo.chmodMode&0777 != 0 {
				t.Fatalf("permission preservation failed: %o", repo.chmodMode)
			}
			if !repo.zeroMode && repo.usedPosixRename {
				t.Fatal("used replace-existing operation for a missing target")
			}
			if repo.denyTmpCreate && len(repo.flags) != 2 {
				t.Fatalf("expected fallback attempt, got %+v", repo.flags)
			}
			for _, flags := range repo.flags {
				if !flags.Excl || !flags.Write || !flags.Creat || flags.Trunc {
					t.Fatalf("nonexclusive create flags: %+v", flags)
				}
			}
		})
	}
}
