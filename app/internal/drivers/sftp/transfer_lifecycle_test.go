package sftpdrv

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sshcore "agent_deck/internal/drivers/ssh"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func newTransferTestLease(t *testing.T, handler func(ssh.Channel, <-chan *ssh.Request)) (*sshcore.Lease, func()) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		sc, chs, reqs, err := ssh.NewServerConn(conn, cfg)
		if err != nil {
			return
		}
		defer sc.Close()
		go ssh.DiscardRequests(reqs)
		for newCh := range chs {
			ch, requests, err := newCh.Accept()
			if err != nil {
				continue
			}
			wg.Add(1)
			go func() { defer wg.Done(); defer ch.Close(); handler(ch, requests) }()
		}
		wg.Wait()
	}()
	client, err := ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{User: "review", HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: time.Second})
	if err != nil {
		ln.Close()
		t.Fatal(err)
	}
	return &sshcore.Lease{HostID: "review", Client: client}, func() {
		client.Close()
		ln.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("fake SSH server did not exit")
		}
	}
}

type blockedHomeRepo struct {
	probeSFTPRepo
	entered chan struct{}
	release <-chan struct{}
	once    sync.Once
}

func (r *blockedHomeRepo) RealPath(string) (string, error) {
	r.once.Do(func() { close(r.entered) })
	<-r.release
	return "/", nil
}
func TestTransferClientCancelDuringHandshake(t *testing.T) {
	for _, phase := range []string{"subsystem", "version", "home"} {
		t.Run(phase, func(t *testing.T) {
			entered := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once
			repo := &blockedHomeRepo{entered: entered, release: release}
			lease, stop := newTransferTestLease(t, func(ch ssh.Channel, reqs <-chan *ssh.Request) {
				for req := range reqs {
					if req.Type != "subsystem" {
						req.Reply(false, nil)
						continue
					}
					if phase == "subsystem" {
						once.Do(func() { close(entered) })
						<-release
						req.Reply(false, nil)
						return
					}
					req.Reply(true, nil)
					if phase == "version" {
						once.Do(func() { close(entered) })
						<-release
						return
					}
					server := sftp.NewRequestServer(ch, sftp.Handlers{FileList: repo})
					server.Serve()
					server.Close()
					return
				}
			})
			defer stop()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				cli, _, _, err := NewManager().OpenTransferClient(ctx, lease)
				if cli != nil {
					cli.Close()
				}
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				close(release)
				t.Fatal("initialization did not reach blocking phase")
			}
			cancel()
			returned := false
			select {
			case err := <-done:
				returned = true
				if !errors.Is(err, context.Canceled) {
					t.Errorf("expected cancellation, got %v", err)
				}
			case <-time.After(250 * time.Millisecond):
			}
			close(release)
			if !returned {
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Fatal("initialization did not stop after server release")
				}
				t.Error("cancellation waited for remote response")
			}
		})
	}
}
func TestTransferUploadCancelClosesOwnedChannel(t *testing.T) {
	release := make(chan struct{})
	writer := &probeWriteHandler{blockCh: release, entered: make(chan struct{})}
	repo := &probeSFTPRepo{writer: writer}
	lease, stop := newTransferTestLease(t, func(ch ssh.Channel, reqs <-chan *ssh.Request) {
		for req := range reqs {
			if req.Type == "subsystem" {
				req.Reply(true, nil)
				server := sftp.NewRequestServer(ch, sftp.Handlers{FileGet: repo, FilePut: repo, FileCmd: repo, FileList: repo})
				server.Serve()
				server.Close()
				return
			}
			req.Reply(false, nil)
		}
	})
	defer stop()
	local := filepath.Join(t.TempDir(), "upload.bin")
	if err := os.WriteFile(local, bytes.Repeat([]byte("x"), 128<<10), 0600); err != nil {
		close(release)
		t.Fatal(err)
	}
	mgr := NewManager()
	defer mgr.CloseAll()
	q := NewTransferQueue(mgr, 1)
	browse, _, err := mgr.Client(context.Background(), lease)
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- q.execUpload(ctx, &transferJob{lease: lease, item: TransferItem{ID: "dedicated-cancel"}, opts: DefaultTransferOptions()}, local, "/target")
	}()
	select {
	case <-writer.entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("write did not start")
	}
	cancel()
	returned := false
	select {
	case err := <-done:
		returned = true
		if !errors.Is(err, context.Canceled) {
			t.Errorf("expected cancellation, got %v", err)
		}
	case <-time.After(250 * time.Millisecond):
	}
	if _, err := browse.Getwd(); err != nil {
		t.Errorf("cancel closed unrelated browser channel: %v", err)
	}
	close(release)
	if !returned {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("upload failed to exit after server release")
		}
		t.Error("top-level dedicated upload still blocks after cancellation inside cli.Close")
	}
}

func serveTransferTestRepo(repo *probeSFTPRepo) func(ssh.Channel, <-chan *ssh.Request) {
	return func(ch ssh.Channel, reqs <-chan *ssh.Request) {
		for req := range reqs {
			if req.Type == "subsystem" {
				req.Reply(true, nil)
				server := sftp.NewRequestServer(ch, sftp.Handlers{FileGet: repo, FilePut: repo, FileCmd: repo, FileList: repo})
				server.Serve()
				server.Close()
				return
			}
			req.Reply(false, nil)
		}
	}
}
func TestRemoteTransferCancelClosesBothOwnedChannels(t *testing.T) {
	release := make(chan struct{})
	reader := &probeReadHandler{blockCh: release, entered: make(chan struct{})}
	srcLease, stopSrc := newTransferTestLease(t, serveTransferTestRepo(&probeSFTPRepo{reader: reader}))
	defer stopSrc()
	dstLease, stopDst := newTransferTestLease(t, serveTransferTestRepo(&probeSFTPRepo{writer: &probeWriteHandler{}}))
	defer stopDst()
	dstLease.HostID = "destination"
	mgr := NewManager()
	defer mgr.CloseAll()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- CopyRemoteToRemoteWithOptions(ctx, mgr, srcLease, "/source", dstLease, "/target", DefaultTransferOptions(), nil)
	}()
	select {
	case <-reader.entered:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("read did not start")
	}
	cancel()
	returned := false
	select {
	case err := <-done:
		returned = true
		if !errors.Is(err, context.Canceled) {
			t.Errorf("expected cancellation, got %v", err)
		}
	case <-time.After(250 * time.Millisecond):
	}
	close(release)
	if !returned {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("copy failed to exit after release")
		}
		t.Error("remote-copy call remains blocked after cancellation")
	}
}
func TestUploadRetryTemporaryFilesAreIsolatedFromCleanup(t *testing.T) {
	remoteHome, lease, mgr, stop := setupTestSFTPFixture(t)
	defer stop()
	cli, remoteDir, err := mgr.Client(context.Background(), lease)
	if err != nil {
		t.Fatal(err)
	}
	oldPath := remoteUploadTempPath(strings.TrimRight(remoteDir, "/") + "/target")
	retryPath := remoteUploadTempPath(strings.TrimRight(remoteDir, "/") + "/target")
	if oldPath == retryPath {
		t.Fatal("upload retry reused old temporary file")
	}
	oldLocal := filepath.Join(remoteHome, filepath.Base(oldPath))
	retryLocal := filepath.Join(remoteHome, filepath.Base(retryPath))
	if err := os.WriteFile(oldLocal, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	q := NewTransferQueue(mgr, 1)
	mgr.mu.Lock()
	q.cleanupRemoteTempCancelAware(cli, lease, oldPath, true)
	if err := os.WriteFile(retryLocal, []byte("retry"), 0600); err != nil {
		mgr.mu.Unlock()
		t.Fatal(err)
	}
	mgr.mu.Unlock()
	removed := false
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		_, err := os.Stat(oldLocal)
		if os.IsNotExist(err) {
			removed = true
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !removed {
		t.Fatal("old temporary file cleanup did not finish")
	}
	if got, err := os.ReadFile(retryLocal); err != nil || string(got) != "retry" {
		t.Fatalf("old cleanup altered retry file: %q %v", got, err)
	}
}

func TestTransferDownloadCancelClosesOwnedChannel(t *testing.T) {
	release := make(chan struct{})
	reader := &probeReadHandler{blockCh: release, entered: make(chan struct{})}
	lease, stop := newTransferTestLease(t, serveTransferTestRepo(&probeSFTPRepo{reader: reader}))
	defer stop()
	mgr := NewManager()
	defer mgr.CloseAll()
	q := NewTransferQueue(mgr, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	local := filepath.Join(t.TempDir(), "download.bin")
	done := make(chan error, 1)
	go func() {
		done <- q.execDownload(ctx, &transferJob{lease: lease, item: TransferItem{ID: "cancel-download"}, opts: DefaultTransferOptions()}, "/source", local)
	}()
	select {
	case <-reader.entered:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("read did not start")
	}
	cancel()
	returned := false
	select {
	case err := <-done:
		returned = true
		if !errors.Is(err, context.Canceled) {
			t.Errorf("expected cancellation, got %v", err)
		}
	case <-time.After(250 * time.Millisecond):
	}
	close(release)
	if !returned {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("download did not stop")
		}
		t.Error("download cancellation waited for server response")
	}
	if _, err := os.Stat(local + ".agentdeck.part"); !os.IsNotExist(err) {
		t.Errorf("canceled download retained partial file: %v", err)
	}
}

func TestUploadRetryDoesNotReuseAttemptState(t *testing.T) {
	_, lease, mgr, cleanup := setupTestSFTPFixture(t)
	defer cleanup()
	local := filepath.Join(t.TempDir(), "retry.txt")
	if err := os.WriteFile(local, []byte("retry"), 0600); err != nil {
		t.Fatal(err)
	}
	q := NewTransferQueue(mgr, 1)
	old := &transferJob{lease: lease, opts: DefaultTransferOptions(), item: TransferItem{ID: "retry-job", State: StateCanceled, Direction: DirectionUpload, LocalPath: local, RemotePath: "retry.txt"}}
	q.jobs[old.item.ID] = old
	q.order = []string{old.item.ID}
	q.sem <- struct{}{}
	if _, err := q.Retry(old.item.ID); err != nil {
		<-q.sem
		t.Fatal(err)
	}
	// 旧尝试的迟到进度与结束状态不得覆盖已排队的新尝试。
	q.addDoneBytes(old, 42)
	q.mu.Lock()
	old.item.State = StateCanceled
	q.mu.Unlock()
	snap := q.Snapshot()
	if len(snap) != 1 || snap[0].State != StateQueued || snap[0].DoneBytes != 0 {
		t.Errorf("old attempt overwrote retry state: %+v", snap)
	}
	<-q.sem
	waitTransferDone(t, q, old.item.ID)
}
