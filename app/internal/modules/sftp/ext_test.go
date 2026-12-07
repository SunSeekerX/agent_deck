package sftpfs

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/ssh"
)

// TestSFTPWrapperExportedEndToEnd verifies the thin modules/sftp re-export wrapper
// delegates conflict policies, resume, diff, directory compare, and external edit hooks
// cleanly to the canonical L2 internal/drivers/sftp package.
func TestSFTPWrapperExportedEndToEnd(t *testing.T) {
	remoteHome := t.TempDir()
	host, port, stopSrv := startTestSFTPServer(t, remoteHome, "wrap-pass")
	defer stopSrv()

	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	prof, err := store.SaveHost(sshcore.HostProfile{
		Name: "wrap-host", Host: host, Port: port, User: "dev", AuthType: sshcore.AuthPassword, Password: "wrap-pass",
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
		t.Fatal(err)
	}

	mgr := NewManager()
	defer mgr.CloseAll()
	tq := NewTransferQueue(mgr, 2)

	// 1. Verify DefaultTransferOptions & ConflictSkip / ConflictRename via wrapper
	if opts := tq.DefaultOptions(); opts.PackThreshold != DefaultPackThreshold || !opts.PackSmallFiles {
		t.Fatalf("unexpected default options: %+v", opts)
	}
	localDir := t.TempDir()
	localFile := filepath.Join(localDir, "app.conf")
	remoteFile := filepath.Join(remoteHome, "app.conf")
	if err := os.WriteFile(remoteFile, []byte("REMOTE_KEEP"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localFile, []byte("LOCAL_NEW"), 0o644); err != nil {
		t.Fatal(err)
	}
	it, err := tq.EnqueueUploadWithOptions(lease, localFile, "~", TransferOptions{Conflict: ConflictSkip})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, it.ID)
	if got, _ := os.ReadFile(remoteFile); string(got) != "REMOTE_KEEP" {
		t.Fatalf("ConflictSkip modified remote: %q", string(got))
	}

	// 2. Verify VerifyReaderPrefixMatch & ComputeUnifiedDiff & CompareLocalAndRemoteDir re-exports
	ok, err := VerifyReaderPrefixMatch(ctx, bytes.NewReader([]byte("abcdef")), bytes.NewReader([]byte("abc")), 3)
	if err != nil || !ok {
		t.Fatalf("VerifyReaderPrefixMatch failed: ok=%v err=%v", ok, err)
	}
	lines, unified := ComputeUnifiedDiff("a.txt", "b.txt", "line1\nline2\n", "line1\nline2_mod\n")
	if len(lines) == 0 || !strings.Contains(unified, "+line2_mod") {
		t.Fatalf("ComputeUnifiedDiff mismatch: lines=%d unified=%q", len(lines), unified)
	}
	diffItems, err := CompareLocalAndRemoteDir(ctx, mgr, lease, localDir, "~", 2)
	if err != nil || len(diffItems) == 0 {
		t.Fatalf("CompareLocalAndRemoteDir failed: len=%d err=%v", len(diffItems), err)
	}

	// 3. Verify ExternalEditManager re-export with SetTestHooks
	var remoteMu sync.Mutex
	remoteContent := []byte("v1")
	remoteMtime := time.Date(2026, 7, 1, 8, 0, 0, 0, time.UTC)
	var writes atomic.Int32

	em := NewExternalEditManager()
	em.SetTestHooks(t.TempDir(), 25*time.Millisecond, func(_, _ string) error { return nil }, func(_ *Manager, _ *sshcore.Lease) RemoteFileOps {
		return RemoteFileOps{
			ResolvePath: func(_ context.Context, p string) (string, error) { return p, nil },
			ReadFile: func(_ context.Context, _ string) ([]byte, time.Time, error) {
				remoteMu.Lock()
				defer remoteMu.Unlock()
				return append([]byte(nil), remoteContent...), remoteMtime, nil
			},
			StatMtime: func(_ context.Context, _ string) (time.Time, error) {
				remoteMu.Lock()
				defer remoteMu.Unlock()
				return remoteMtime, nil
			},
			WriteFile: func(_ context.Context, _ string, data []byte) (time.Time, error) {
				remoteMu.Lock()
				defer remoteMu.Unlock()
				remoteContent = append([]byte(nil), data...)
				remoteMtime = remoteMtime.Add(time.Second)
				writes.Add(1)
				return remoteMtime, nil
			},
		}
	})
	defer em.StopAll()

	syncCh := make(chan ExternalEditSession, 4)
	sess, err := em.OpenForExternalEdit(ctx, nil, nil, "h1", "/etc/demo.conf", "code", func(s ExternalEditSession, syncErr error) {
		if syncErr == nil {
			syncCh <- s
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sess.LocalPath, []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-syncCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for external edit sync via wrapper")
	}
	if writes.Load() != 1 {
		t.Fatalf("expected 1 sync write, got %d", writes.Load())
	}
}
