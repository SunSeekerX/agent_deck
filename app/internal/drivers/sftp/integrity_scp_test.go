package sftpdrv

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/ssh"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func TestComputeLocalSHA256AndParseDigestLines(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "payload.bin")
	data := []byte("agent_deck integrity verification payload 2026")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	want := hex.EncodeToString(sum[:])

	got, err := ComputeLocalSHA256(tmp)
	if err != nil || got != want {
		t.Fatalf("ComputeLocalSHA256 got (%q, %v), want %q", got, err, want)
	}

	// sha256sum / shasum / openssl 输出解析测试
	cases := []struct {
		in    string
		want  string
		avail bool
	}{
		{want + "  /tmp/payload.bin\n", want, true},
		{"\\" + strings.ToUpper(want) + " *file with spaces.bin\n", want, true},
		{"SHA256(/tmp/payload.bin)= " + want + "\n", want, true},
		{"__NO_SHA256__\n", "", false},
		{"not a valid hash line\n", "", false},
	}
	for _, tc := range cases {
		d, ok := ParseSHA256DigestLine(tc.in)
		if ok != tc.avail || d != tc.want {
			t.Fatalf("ParseSHA256DigestLine(%q) = (%q, %v), want (%q, %v)", tc.in, d, ok, tc.want, tc.avail)
		}
	}
}

func TestSCPFallbackHelpersAndHeaderValidation(t *testing.T) {
	if !IsSFTPSubsystemUnavailable(errors.New("ssh: subsystem request failed")) {
		t.Fatalf("expected subsystem request failed to trigger SCP fallback")
	}
	if IsSFTPSubsystemUnavailable(errors.New("permission denied")) {
		t.Fatalf("permission denied must not be treated as SFTP subsystem missing")
	}

	// POSIX 单引号转义、~/ 主目录展开与注入拦截
	q, err := QuoteSCPRemotePath("/var/log/my 'file'.log")
	if err != nil || q != `'/var/log/my '\''file'\''.log'` {
		t.Fatalf("QuoteSCPRemotePath got (%q, %v)", q, err)
	}
	if qHome, err := QuoteSCPRemotePath("~"); err != nil || qHome != "~" {
		t.Fatalf("QuoteSCPRemotePath(~) got (%q, %v)", qHome, err)
	}
	if qTilde, err := QuoteSCPRemotePath("~/docs/my 'file'.txt"); err != nil || qTilde != `~/'docs/my '\''file'\''.txt'` {
		t.Fatalf("QuoteSCPRemotePath(~/) got (%q, %v)", qTilde, err)
	}
	for _, bad := range []string{"", "   ", "/tmp/a\nb", "/tmp/a\x00b"} {
		if _, err := QuoteSCPRemotePath(bad); err == nil {
			t.Fatalf("expected error for unsafe SCP path %q", bad)
		}
	}

	// SCP 文件头严格解析
	mode, size, name, err := ParseSCPFileHeader("C0644 1024 report.tar.gz\n")
	if err != nil || mode != 0o644 || size != 1024 || name != "report.tar.gz" {
		t.Fatalf("ParseSCPFileHeader valid got (%o, %d, %q, %v)", mode, size, name, err)
	}
	badHeaders := []string{
		"",
		"D0755 0 subdir",
		"C0644 -1 neg.bin",
		"C0644 10 ../escape.txt",
		"C0644 10 sub/dir.txt",
		"C0644 10 sub\\dir.txt",
		"C0644 10 ..",
		"C0644 10 " + strings.Repeat("a", 4100),
	}
	for _, hdr := range badHeaders {
		if _, _, _, err := ParseSCPFileHeader(hdr); err == nil {
			t.Fatalf("expected ParseSCPFileHeader to reject %q", hdr[:minInt(len(hdr), 40)])
		}
	}
}

type mockSCPServerOpts struct {
	allowSFTP         bool
	hangExec          bool
	corruptSHA256     atomic.Bool
	corruptFullSHA256 atomic.Bool
	failSCPUpload     atomic.Bool
	sha256CallCount   atomic.Int32
}

// startMockSCPAndExecSSHServer 启动支持纯 Go SCP (scp -t / scp -f)、POSIX stat/mv/rm/sha256sum 及可选 SFTP 子系统的内存态测试 SSH 服务器
func startMockSCPAndExecSSHServer(t *testing.T, workDir, password string, opts *mockSCPServerOpts) (host string, port int, cleanup func()) {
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

	resolveVirtualPath := func(raw string) string {
		p := strings.TrimSpace(raw)
		if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		if p == "~" {
			return workDir
		}
		if strings.HasPrefix(p, "~/") {
			return filepath.Join(workDir, filepath.FromSlash(strings.TrimPrefix(p, "~/")))
		}
		if strings.HasPrefix(p, "/home/") {
			return filepath.Join(workDir, filepath.FromSlash(strings.TrimPrefix(p, "/home/")))
		}
		if fp := filepath.FromSlash(p); filepath.IsAbs(fp) {
			if _, serr := os.Stat(fp); serr == nil {
				return fp
			}
			if _, serr := os.Stat(filepath.Dir(fp)); serr == nil {
				return fp
			}
		}
		if strings.HasPrefix(p, "/") {
			return filepath.Join(workDir, filepath.FromSlash(strings.TrimPrefix(p, "/")))
		}
		return filepath.Join(workDir, filepath.FromSlash(p))
	}

	unquoteSCPArg := func(arg string) string {
		arg = strings.TrimSpace(arg)
		if arg == "~" || arg == "~/" {
			return "~"
		}
		if strings.HasPrefix(arg, "~/") {
			rest := strings.TrimPrefix(arg, "~/")
			if len(rest) >= 2 && rest[0] == '\'' && rest[len(rest)-1] == '\'' {
				rest = strings.ReplaceAll(rest[1:len(rest)-1], `'\''`, `'`)
			}
			return "~/" + rest
		}
		if len(arg) >= 2 && arg[0] == '\'' && arg[len(arg)-1] == '\'' {
			return strings.ReplaceAll(arg[1:len(arg)-1], `'\''`, `'`)
		}
		return arg
	}

	sendExit := func(ch ssh.Channel, code uint32) {
		var buf [4]byte
		binary.BigEndian.PutUint32(buf[:], code)
		_, _ = ch.SendRequest("exit-status", false, buf[:])
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var (
		wg      sync.WaitGroup
		connsMu sync.Mutex
		conns   = map[net.Conn]struct{}{}
	)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			connsMu.Lock()
			conns[conn] = struct{}{}
			connsMu.Unlock()
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer func() {
					connsMu.Lock()
					delete(conns, c)
					connsMu.Unlock()
					_ = c.Close()
				}()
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
								if opts.allowSFTP {
									_ = req.Reply(true, nil)
									srv, serr := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(workDir))
									if serr == nil {
										_ = srv.Serve()
										_ = srv.Close()
									}
									return
								}
								_ = req.Reply(false, nil)
								return
							}
							if req.Type == "exec" && len(req.Payload) >= 4 {
								if opts.hangExec {
									// 模拟远端挂起不响应 exec 请求（不调用 req.Reply），验证客户端取消可立即解除阻塞
									<-reqCh
									return
								}
								cmdLen := binary.BigEndian.Uint32(req.Payload[:4])
								cmd := ""
								if int(4+cmdLen) <= len(req.Payload) {
									cmd = string(req.Payload[4 : 4+cmdLen])
								}
								_ = req.Reply(true, nil)

								switch {
								case strings.HasPrefix(cmd, "scp -t -- "):
									target := resolveVirtualPath(unquoteSCPArg(strings.TrimPrefix(cmd, "scp -t -- ")))
									_, _ = ch.Write([]byte{0})
									br := bufio.NewReader(ch)
									hdrLine, rerr := br.ReadString('\n')
									if rerr != nil {
										sendExit(ch, 1)
										return
									}
									_, sz, _, perr := ParseSCPFileHeader(hdrLine)
									if perr != nil {
										_, _ = ch.Write([]byte{1})
										sendExit(ch, 1)
										return
									}
									_, _ = ch.Write([]byte{0})
									data := make([]byte, sz)
									if _, rerr := io.ReadFull(br, data); rerr != nil {
										sendExit(ch, 1)
										return
									}
									_, _ = br.ReadByte() // trailing 0
									_ = os.MkdirAll(filepath.Dir(target), 0o755)
									if werr := os.WriteFile(target, data, 0o644); werr != nil {
										_, _ = ch.Write([]byte{1})
										sendExit(ch, 1)
										return
									}
									if opts.failSCPUpload.Load() {
										_, _ = io.WriteString(ch, "\x01fixture upload failure\n")
										sendExit(ch, 1)
										return
									}
									_, _ = ch.Write([]byte{0})
									sendExit(ch, 0)
									return

								case strings.HasPrefix(cmd, "scp -f -- "):
									target := resolveVirtualPath(unquoteSCPArg(strings.TrimPrefix(cmd, "scp -f -- ")))
									br := bufio.NewReader(ch)
									if _, rerr := br.ReadByte(); rerr != nil {
										sendExit(ch, 1)
										return
									}
									raw, rerr := os.ReadFile(target)
									if rerr != nil {
										_, _ = ch.Write([]byte{1})
										_, _ = io.WriteString(ch, "no such file\n")
										sendExit(ch, 1)
										return
									}
									_, _ = fmt.Fprintf(ch, "C0644 %d %s\n", len(raw), filepath.Base(target))
									if _, rerr := br.ReadByte(); rerr != nil {
										sendExit(ch, 1)
										return
									}
									_, _ = ch.Write(raw)
									_, _ = ch.Write([]byte{0})
									_, _ = br.ReadByte()
									sendExit(ch, 0)
									return

								case strings.Contains(cmd, "sha256sum"):
									opts.sha256CallCount.Add(1)
									stdinRaw, _ := io.ReadAll(ch)
									lines := strings.Split(strings.TrimRight(string(stdinRaw), "\r\n"), "\n")
									var pLine string
									var prefixOff int64 = -1
									if strings.Contains(cmd, "head -c") && len(lines) >= 2 {
										fmt.Sscanf(lines[0], "%d", &prefixOff)
										pLine = lines[1]
									} else if len(lines) >= 1 {
										pLine = lines[0]
									}
									fp := resolveVirtualPath(pLine)
									raw, rerr := os.ReadFile(fp)
									if rerr != nil {
										sendExit(ch, 2)
										return
									}
									if prefixOff >= 0 && int64(len(raw)) >= prefixOff {
										raw = raw[:prefixOff]
									}
									var hexSum string
									if opts.corruptSHA256.Load() || (opts.corruptFullSHA256.Load() && prefixOff < 0) {
										hexSum = strings.Repeat("a", 64)
									} else {
										sum := sha256.Sum256(raw)
										hexSum = hex.EncodeToString(sum[:])
									}
									_, _ = fmt.Fprintf(ch, "%s  %s\n", hexSum, pLine)
									sendExit(ch, 0)
									return

								case strings.Contains(cmd, "__MISSING__"):
									stdinRaw, _ := io.ReadAll(ch)
									pLine := strings.TrimSpace(string(stdinRaw))
									fp := resolveVirtualPath(pLine)
									fi, serr := os.Stat(fp)
									if serr != nil {
										_, _ = io.WriteString(ch, "__MISSING__\n")
									} else if fi.IsDir() {
										_, _ = io.WriteString(ch, "__DIR__\n")
									} else {
										_, _ = fmt.Fprintf(ch, "__FILE__ %d %d\n", fi.ModTime().Unix(), fi.Size())
									}
									sendExit(ch, 0)
									return

								case strings.Contains(cmd, "mv -f --"):
									stdinRaw, _ := io.ReadAll(ch)
									lines := strings.Split(strings.TrimRight(string(stdinRaw), "\r\n"), "\n")
									if len(lines) >= 2 {
										src := resolveVirtualPath(lines[0])
										dst := resolveVirtualPath(lines[1])
										if err := replaceLocalFileAtomic(src, dst); err != nil {
											sendExit(ch, 1)
											return
										}
									}
									sendExit(ch, 0)
									return

								case strings.Contains(cmd, "rm -f --"):
									stdinRaw, _ := io.ReadAll(ch)
									pLine := strings.TrimSpace(string(stdinRaw))
									_ = os.Remove(resolveVirtualPath(pLine))
									sendExit(ch, 0)
									return

								default:
									sendExit(ch, 1)
									return
								}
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
		connsMu.Lock()
		for c := range conns {
			_ = c.Close()
		}
		connsMu.Unlock()
		wg.Wait()
	}
}

func TestSCPFallbackConflictPolicyPreCommitSHA256AndCancelDuringExec(t *testing.T) {
	remoteHome := t.TempDir()
	opts := &mockSCPServerOpts{allowSFTP: false}
	host, port, stopSrv := startMockSCPAndExecSSHServer(t, remoteHome, "scppass", opts)
	defer stopSrv()

	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	prof, err := store.SaveHost(sshcore.HostProfile{
		Name: "scp-only", Host: host, Port: port, User: "ops",
		AuthType: sshcore.AuthPassword, Password: "scppass",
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
		t.Fatalf("pool.Acquire: %v", err)
	}
	mgr := NewManager()
	defer mgr.CloseAll()
	tq := NewTransferQueue(mgr, 2)

	// 1. Issue #2 & #12: SCP 回退上传到 ~/ 目录时严格执行 ConflictSkip 与 ConflictRename
	existingRemote := filepath.Join(remoteHome, "keep.txt")
	if err := os.WriteFile(existingRemote, []byte("ORIGINAL_REMOTE"), 0o644); err != nil {
		t.Fatal(err)
	}
	localSrc := filepath.Join(t.TempDir(), "keep.txt")
	if err := os.WriteFile(localSrc, []byte("NEW_PAYLOAD"), 0o644); err != nil {
		t.Fatal(err)
	}

	skipOpts := DefaultTransferOptions()
	skipOpts.Conflict = ConflictSkip
	skipOpts.AllowSCPFallback = true
	itSkip, err := tq.EnqueueUploadWithOptions(lease, localSrc, "~", skipOpts)
	if err != nil {
		t.Fatal(err)
	}
	waitTransferState(t, tq, itSkip.ID, StateCompleted)
	if got, _ := os.ReadFile(existingRemote); string(got) != "ORIGINAL_REMOTE" {
		t.Fatalf("SCP ConflictSkip overwrote existing remote file: got %q", string(got))
	}

	renOpts := DefaultTransferOptions()
	renOpts.Conflict = ConflictRename
	renOpts.AllowSCPFallback = true
	renOpts.VerifySHA256 = true
	itRen, err := tq.EnqueueUploadWithOptions(lease, localSrc, "~", renOpts)
	if err != nil {
		t.Fatal(err)
	}
	resRen := waitTransferState(t, tq, itRen.ID, StateCompleted)
	if resRen.IntegrityStatus != IntegrityVerified {
		t.Fatalf("expected SCP rename upload IntegrityVerified, got %q", resRen.IntegrityStatus)
	}
	if got, _ := os.ReadFile(existingRemote); string(got) != "ORIGINAL_REMOTE" {
		t.Fatalf("SCP ConflictRename mutated original file: got %q", string(got))
	}
	if got, _ := os.ReadFile(filepath.Join(remoteHome, "keep_1.txt")); string(got) != "NEW_PAYLOAD" {
		t.Fatalf("SCP ConflictRename missing keep_1.txt: got %q", string(got))
	}

	// 2. Issue #3: SCP 上传校验 SHA-256 失败时，原远端文件不得被覆盖且临时文件已清理
	opts.corruptSHA256.Store(true)
	verOpts := DefaultTransferOptions()
	verOpts.Conflict = ConflictOverwrite
	verOpts.AllowSCPFallback = true
	verOpts.VerifySHA256 = true
	itUpBad, err := tq.EnqueueUploadWithOptions(lease, localSrc, "~", verOpts)
	if err != nil {
		t.Fatal(err)
	}
	waitTransferState(t, tq, itUpBad.ID, StateFailed)
	if got, _ := os.ReadFile(existingRemote); string(got) != "ORIGINAL_REMOTE" {
		t.Fatalf("SCP upload SHA-256 mismatch destroyed original remote file: got %q", string(got))
	}

	// 3. Issue #2 & #3: SCP 下载支持 ConflictSkip，且校验失败时原本地文件不得被替换
	localDstDir := t.TempDir()
	localDst := filepath.Join(localDstDir, "keep.txt")
	if err := os.WriteFile(localDst, []byte("ORIGINAL_LOCAL"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts.corruptSHA256.Store(false)
	itDlSkip, err := tq.EnqueueDownloadWithOptions(lease, "~/keep.txt", localDstDir, 0, skipOpts)
	if err != nil {
		t.Fatal(err)
	}
	waitTransferState(t, tq, itDlSkip.ID, StateCompleted)
	if got, _ := os.ReadFile(localDst); string(got) != "ORIGINAL_LOCAL" {
		t.Fatalf("SCP download ConflictSkip overwrote local file: got %q", string(got))
	}

	opts.corruptSHA256.Store(true)
	itDlBad, err := tq.EnqueueDownloadWithOptions(lease, "~/keep.txt", localDstDir, 0, verOpts)
	if err != nil {
		t.Fatal(err)
	}
	waitTransferState(t, tq, itDlBad.ID, StateFailed)
	if got, _ := os.ReadFile(localDst); string(got) != "ORIGINAL_LOCAL" {
		t.Fatalf("SCP download SHA-256 mismatch destroyed original local file: got %q", string(got))
	}

	// 4. Issue #10: 远端不响应 exec 请求时取消 ctx 必须立即解除阻塞
	hangOpts := &mockSCPServerOpts{allowSFTP: false, hangExec: true}
	hHost, hPort, stopHang := startMockSCPAndExecSSHServer(t, t.TempDir(), "hangpass", hangOpts)
	defer stopHang()
	hProf, err := store.SaveHost(sshcore.HostProfile{
		Name: "scp-hang", Host: hHost, Port: hPort, User: "ops",
		AuthType: sshcore.AuthPassword, Password: "hangpass",
	})
	if err != nil {
		t.Fatal(err)
	}
	hLease, err := pool.Acquire(ctx, hProf)
	if err != nil {
		t.Fatalf("pool.Acquire hang: %v", err)
	}
	cctx, ccancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer ccancel()
	t0 := time.Now()
	if _, _, err := SCPDownloadFile(cctx, hLease, "~/any.txt", filepath.Join(t.TempDir(), "any.txt"), nil); err == nil {
		t.Fatalf("expected error when exec request hangs and context cancels")
	}
	if time.Since(t0) > 2*time.Second {
		t.Fatalf("SCPDownloadFile cancel took too long: %v", time.Since(t0))
	}
}

func TestSHA256VerificationAcrossDirResumeAndRemoteCopy(t *testing.T) {
	// 1. 开启 VerifySHA256 时目录上传必须关闭打包快传以逐文件校验
	packOpts := DefaultTransferOptions()
	packOpts.PackSmallFiles = true
	packOpts.VerifySHA256 = true
	if shouldPackUploadDir(30, 30000, 1000, false, packOpts) {
		t.Fatalf("shouldPackUploadDir must return false when VerifySHA256=true")
	}

	remoteHome := t.TempDir()
	srvOpts := &mockSCPServerOpts{allowSFTP: true}
	host, port, stopSrv := startMockSCPAndExecSSHServer(t, remoteHome, "sftpver", srvOpts)
	defer stopSrv()

	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	prof, err := store.SaveHost(sshcore.HostProfile{
		Name: "sftp-ver", Host: host, Port: port, User: "ops",
		AuthType: sshcore.AuthPassword, Password: "sftpver",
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
		t.Fatalf("pool.Acquire: %v", err)
	}
	mgr := NewManager()
	defer mgr.CloseAll()
	resolvedHome, _, err := mgr.ListDir(ctx, lease, "~")
	if err != nil {
		t.Fatal(err)
	}
	tq := NewTransferQueue(mgr, 2)

	// 2. 目录递归上传开启 VerifySHA256：必须逐文件调用校验并标注 IntegrityVerified
	localDir := filepath.Join(t.TempDir(), "bundle")
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "a.txt"), []byte("alpha-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "b.txt"), []byte("beta-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirOpts := DefaultTransferOptions()
	dirOpts.VerifySHA256 = true
	dirOpts.PackSmallFiles = true
	dirOpts.PackThreshold = 1
	beforeCalls := srvOpts.sha256CallCount.Load()
	itDir, err := tq.EnqueueUploadWithOptions(lease, localDir, resolvedHome, dirOpts)
	if err != nil {
		t.Fatal(err)
	}
	resDir := waitTransferState(t, tq, itDir.ID, StateCompleted)
	if resDir.IntegrityStatus != IntegrityVerified || srvOpts.sha256CallCount.Load()-beforeCalls < 2 {
		t.Fatalf("expected recursive dir upload SHA-256 verified for all files, status=%q calls=%d",
			resDir.IntegrityStatus, srvOpts.sha256CallCount.Load()-beforeCalls)
	}

	// 3. 断点续传下载（既有本地前缀文件）开启 VerifySHA256：摘要不匹配时原本地文件不得受损
	remoteFile := path.Join(resolvedHome, "bundle", "a.txt")
	dlDir := t.TempDir()
	dlTarget := filepath.Join(dlDir, "a.txt")
	if err := os.WriteFile(dlTarget, []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	resOpts := DefaultTransferOptions()
	resOpts.Resume = true
	resOpts.VerifySHA256 = true
	srvOpts.corruptSHA256.Store(true)
	itResFail, err := tq.EnqueueDownloadWithOptions(lease, remoteFile, dlDir, 0, resOpts)
	if err != nil {
		t.Fatal(err)
	}
	waitTransferState(t, tq, itResFail.ID, StateFailed)
	if got, _ := os.ReadFile(dlTarget); string(got) != "alpha" {
		t.Fatalf("resumed download SHA-256 mismatch mutated original local file: got %q", string(got))
	}

	// 4. 远端互传开启 VerifySHA256：正常时通过并标注 IntegrityVerified
	srvOpts.corruptSHA256.Store(false)
	rcOpts := DefaultTransferOptions()
	rcOpts.VerifySHA256 = true
	itRC, err := tq.EnqueueRemoteCopyWithOptions(lease, lease, remoteFile, path.Join(resolvedHome, "copied_a.txt"), 0, rcOpts)
	if err != nil {
		t.Fatal(err)
	}
	resRC := waitTransferState(t, tq, itRC.ID, StateCompleted)
	if resRC.IntegrityStatus != IntegrityVerified {
		t.Fatalf("expected remote-to-remote copy IntegrityVerified, got %q", resRC.IntegrityStatus)
	}
}
