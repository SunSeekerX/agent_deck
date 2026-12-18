package ui

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/host"
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	sftpfs "agent_deck/internal/modules/sftp"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func startLocalTestSSHAndSFTPServer(t *testing.T, rootDir, password string) (string, int, func()) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	srvCfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == password {
				return &ssh.Permissions{}, nil
			}
			return nil, os.ErrPermission
		},
	}
	srvCfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	stop := func() { _ = ln.Close() }
	go func() {
		for {
			rawConn, aerr := ln.Accept()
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
					if nc.ChannelType() != "session" {
						_ = nc.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					ch, rch, err := nc.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range rch {
							if req.Type == "subsystem" && len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
								_ = req.Reply(true, nil)
								srv, serr := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(rootDir))
								if serr == nil {
									if err := srv.Serve(); err != nil && err != io.EOF {
										_ = srv.Close()
									}
								}
								return
							}
							if req.WantReply {
								_ = req.Reply(false, nil)
							}
						}
					}()
				}
			}(rawConn)
		}
	}()

	hostAddr, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		stop()
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		stop()
		t.Fatal(err)
	}
	return hostAddr, port, stop
}

func TestDualPaneBatchUploadPreflightPreservesFailedSelectionAndReportsReasons(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	remoteHome := t.TempDir()
	hostAddr, port, stopSrv := startLocalTestSSHAndSFTPServer(t, remoteHome, "testpass")
	defer stopSrv()

	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	prof, err := store.SaveHost(sshcore.HostProfile{
		ID:       "ssh-batch-1",
		Name:     "batch-node",
		Protocol: sshcore.ProtocolSSH,
		Host:     hostAddr,
		Port:     port,
		User:     "tester",
		AuthType: sshcore.AuthPassword,
		Password: "testpass",
	})
	if err != nil {
		t.Fatal(err)
	}

	pool := sshcore.NewPool(store)
	defer pool.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := pool.Acquire(ctx, prof); err != nil {
		t.Fatalf("pool.Acquire failed: %v", err)
	}

	stHost := newStubSFTPHost(t.TempDir(), false)
	host.ProvideService[sshcore.WorkspacePort](stHost, &stubSSHWorkspacePort{pool: pool, store: store})

	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	localDir := t.TempDir()
	good1 := filepath.Join(localDir, "good_1.txt")
	good2 := filepath.Join(localDir, "good_2.txt")
	missing1 := filepath.Join(localDir, "missing_1.txt")
	missing2 := filepath.Join(localDir, "missing_2.txt")
	if err := os.WriteFile(good1, []byte("hello-1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(good2, []byte("hello-2"), 0o644); err != nil {
		t.Fatal(err)
	}

	entries := []sftpfs.Entry{
		{Name: "good_1.txt", Path: good1, Size: 7},
		{Name: "missing_1.txt", Path: missing1, Size: 10},
		{Name: "good_2.txt", Path: good2, Size: 7},
		{Name: "missing_2.txt", Path: missing2, Size: 10},
	}

	mod.dual.Left.SourceType = "local"
	mod.dual.Left.Path = localDir
	mod.dual.Left.Entries = entries
	mod.dual.Left.Selected = map[string]bool{
		good1:    true,
		missing1: true,
		good2:    true,
		missing2: true,
	}
	mod.dual.Right.SourceType = "ssh"
	mod.dual.Right.HostID = prof.ID
	mod.dual.Right.Path = "~"

	// 1. 混合存在与不存在路径上传：有效项批量入队并从选中移除；失败项必须保留选中并上报失败原因
	mod.transferDualPaneSelection(&mod.dual.Left, &mod.dual.Right, entries)

	waitUntil(t, 4*time.Second, func() bool {
		stHost.mu.Lock()
		n := len(stHost.toasts)
		stHost.mu.Unlock()
		return n >= 1
	}, "partial batch upload toast reported")

	stHost.uiMu.Lock()
	leftSel := make(map[string]bool, len(mod.dual.Left.Selected))
	for k, v := range mod.dual.Left.Selected {
		leftSel[k] = v
	}
	stHost.uiMu.Unlock()

	if leftSel[good1] || leftSel[good2] {
		t.Fatalf("expected successfully enqueued files removed from selection, got %+v", leftSel)
	}
	if !leftSel[missing1] || !leftSel[missing2] {
		t.Fatalf("expected failed preflight files kept selected, got %+v", leftSel)
	}

	stHost.mu.Lock()
	firstToast := stHost.toasts[0]
	stHost.mu.Unlock()
	if firstToast.Kind != "warning" {
		t.Fatalf("expected warning toast for partial failure, got %+v", firstToast)
	}
	if !strings.Contains(firstToast.Description, "missing_1.txt") || !strings.Contains(firstToast.Description, "missing_2.txt") {
		t.Fatalf("expected failure filenames and reasons in toast description, got %+v", firstToast)
	}

	// 验证有效文件已真正通过 SFTP 传输落盘到远端目录
	waitUntil(t, 5*time.Second, func() bool {
		b1, e1 := os.ReadFile(filepath.Join(remoteHome, "good_1.txt"))
		b2, e2 := os.ReadFile(filepath.Join(remoteHome, "good_2.txt"))
		return e1 == nil && e2 == nil && string(b1) == "hello-1" && string(b2) == "hello-2"
	}, "enqueued valid files uploaded to remote server")

	// 2. 全部失败路径上传：不入队新任务、完整保留全部选中并上报错误提示
	beforeSnapLen := len(mod.xferQueue.Snapshot())
	onlyMissing := []sftpfs.Entry{
		{Name: "missing_1.txt", Path: missing1, Size: 10},
		{Name: "missing_2.txt", Path: missing2, Size: 10},
	}
	mod.transferDualPaneSelection(&mod.dual.Left, &mod.dual.Right, onlyMissing)

	waitUntil(t, 4*time.Second, func() bool {
		stHost.mu.Lock()
		n := len(stHost.toasts)
		stHost.mu.Unlock()
		return n >= 2
	}, "all-failed batch upload toast reported")

	if gotLen := len(mod.xferQueue.Snapshot()); gotLen != beforeSnapLen {
		t.Fatalf("expected no new queue items on all-failed preflight: before=%d after=%d", beforeSnapLen, gotLen)
	}
	stHost.uiMu.Lock()
	stillSelected1 := mod.dual.Left.Selected[missing1]
	stillSelected2 := mod.dual.Left.Selected[missing2]
	stHost.uiMu.Unlock()
	if !stillSelected1 || !stillSelected2 {
		t.Fatalf("expected all failed items preserved in selection, got %v/%v", stillSelected1, stillSelected2)
	}
	stHost.mu.Lock()
	secondToast := stHost.toasts[1]
	stHost.mu.Unlock()
	if secondToast.Kind != "error" || !strings.Contains(secondToast.Description, "missing_1.txt") {
		t.Fatalf("expected error toast with missing file reason, got %+v", secondToast)
	}

	// 3. SSH -> 本地 批量下载时若本地目标目录不存在：同样保留远端选中项并报错
	missingLocalDir := filepath.Join(t.TempDir(), "does_not_exist_dir")
	remoteEntries := []sftpfs.Entry{
		{Name: "good_1.txt", Path: "~/good_1.txt", Size: 7},
	}
	mod.dual.Right.Selected = map[string]bool{"~/good_1.txt": true}
	mod.dual.Left.Path = missingLocalDir
	mod.transferDualPaneSelection(&mod.dual.Right, &mod.dual.Left, remoteEntries)

	waitUntil(t, 4*time.Second, func() bool {
		stHost.mu.Lock()
		n := len(stHost.toasts)
		stHost.mu.Unlock()
		return n >= 3
	}, "download missing local dir toast reported")

	stHost.uiMu.Lock()
	rightKept := mod.dual.Right.Selected["~/good_1.txt"]
	stHost.uiMu.Unlock()
	if !rightKept {
		t.Fatal("expected remote selection preserved when local download destination directory is invalid")
	}
	stHost.mu.Lock()
	thirdToast := stHost.toasts[2]
	stHost.mu.Unlock()
	if thirdToast.Kind != "error" {
		t.Fatalf("expected error toast on missing download directory, got %+v", thirdToast)
	}
}
