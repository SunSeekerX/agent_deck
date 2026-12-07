package sftpdrv

import (
	sshcore "agent_deck/internal/drivers/ssh"
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResumedUploadMismatchKeepsOriginal(t *testing.T) {
	remoteHome := t.TempDir()
	opts := &mockSCPServerOpts{allowSFTP: true}
	host, port, stop := startMockSCPAndExecSSHServer(t, remoteHome, "fixture", opts)
	defer stop()
	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	prof, err := store.SaveHost(sshcore.HostProfile{Name: "review", Host: host, Port: port, User: "review", AuthType: sshcore.AuthPassword, Password: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	pool := sshcore.NewPool(store)
	defer pool.CloseAll()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	lease, err := pool.Acquire(ctx, prof)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager()
	defer mgr.CloseAll()
	cli, home, err := mgr.Client(ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	remote := path.Join(home, "resume.txt")
	f, err := cli.Create(remote)
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte("prefix"))
	f.Close()
	local := filepath.Join(t.TempDir(), "resume.txt")
	os.WriteFile(local, []byte("prefix-new-data"), 0600)
	opts.corruptFullSHA256.Store(true)
	q := NewTransferQueue(mgr, 1)
	job := &transferJob{lease: lease, item: TransferItem{ID: "review_resume"}, opts: TransferOptions{Resume: true, VerifySHA256: true, Conflict: ConflictOverwrite}}
	err = q.execUpload(ctx, job, local, remote)
	if err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("expected final digest mismatch, got %v", err)
	}
	got, _ := os.ReadFile(filepath.Join(remoteHome, "resume.txt"))
	if string(got) != "prefix" {
		t.Errorf("failed verified upload changed original remote file to %q", got)
	}
}

func TestDefaultSCPUploadFailureKeepsOriginalAndCleansStaging(t *testing.T) {
	remoteHome := t.TempDir()
	opts := &mockSCPServerOpts{}
	host, port, stop := startMockSCPAndExecSSHServer(t, remoteHome, "fixture", opts)
	defer stop()
	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	prof, err := store.SaveHost(sshcore.HostProfile{Name: "scp", Host: host, Port: port, User: "review", AuthType: sshcore.AuthPassword, Password: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	pool := sshcore.NewPool(store)
	defer pool.CloseAll()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	lease, err := pool.Acquire(ctx, prof)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager()
	defer mgr.CloseAll()
	q := NewTransferQueue(mgr, 1)
	local := filepath.Join(t.TempDir(), "data.txt")
	original := filepath.Join(remoteHome, "data.txt")
	if err := os.WriteFile(local, []byte("new payload"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(original, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	opts.failSCPUpload.Store(true)
	job := &transferJob{lease: lease, item: TransferItem{ID: "scp_atomic"}, opts: DefaultTransferOptions()}
	if err := q.execUpload(ctx, job, local, "~/data.txt"); err == nil {
		t.Fatal("expected SCP upload failure")
	}
	if raw, _ := os.ReadFile(original); string(raw) != "original" {
		t.Fatalf("failed SCP transfer changed original to %q", raw)
	}
	entries, err := os.ReadDir(remoteHome)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".agentdeck.scp.") {
			t.Fatalf("failed transfer left staging file %s", entry.Name())
		}
	}
	opts.failSCPUpload.Store(false)
	if err := q.execUpload(ctx, job, local, "~/data.txt"); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(original); string(raw) != "new payload" {
		t.Fatalf("successful default SCP transfer not committed: %q", raw)
	}
}

func TestResumedRemoteCopyMismatchKeepsOriginal(t *testing.T) {
	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	pool := sshcore.NewPool(store)
	defer pool.CloseAll()
	mgr := NewManager()
	defer mgr.CloseAll()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	makeRemote := func(name string, opts *mockSCPServerOpts) (*sshcore.Lease, string, string) {
		dir := t.TempDir()
		host, port, stop := startMockSCPAndExecSSHServer(t, dir, "fixture", opts)
		t.Cleanup(stop)
		prof, err := store.SaveHost(sshcore.HostProfile{Name: name, Host: host, Port: port, User: "review", AuthType: sshcore.AuthPassword, Password: "fixture"})
		if err != nil {
			t.Fatal(err)
		}
		lease, err := pool.Acquire(ctx, prof)
		if err != nil {
			t.Fatal(err)
		}
		_, home, err := mgr.Client(ctx, lease)
		if err != nil {
			t.Fatal(err)
		}
		return lease, home, dir
	}
	src, srcHome, srcDir := makeRemote("source", &mockSCPServerOpts{allowSFTP: true})
	dstOpts := &mockSCPServerOpts{allowSFTP: true}
	dst, dstHome, dstDir := makeRemote("destination", dstOpts)
	if err := os.WriteFile(filepath.Join(srcDir, "data.txt"), []byte("prefix-new payload"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dstDir, "data.txt"), []byte("prefix"), 0600); err != nil {
		t.Fatal(err)
	}
	dstOpts.corruptFullSHA256.Store(true)
	q := NewTransferQueue(mgr, 1)
	job := &transferJob{lease: src, dstLease: dst, opts: TransferOptions{Conflict: ConflictOverwrite, Resume: true, VerifySHA256: true}}
	err = q.execRemoteCopy(ctx, job, path.Join(srcHome, "data.txt"), path.Join(dstHome, "data.txt"))
	if err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("expected digest mismatch, got %v", err)
	}
	if raw, _ := os.ReadFile(filepath.Join(dstDir, "data.txt")); string(raw) != "prefix" {
		t.Fatalf("failed remote copy changed original: %q", raw)
	}
}
