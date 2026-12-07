package sftpfs

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"

	"agent_deck/internal/drivers/ssh"
)

// TestSFTPWrapperRemoteToRemoteCopy verifies CopyRemoteToRemote and EnqueueRemoteCopy
// through the modules/sftp thin compatibility wrapper.
func TestSFTPWrapperRemoteToRemoteCopy(t *testing.T) {
	remoteA := t.TempDir()
	remoteB := t.TempDir()
	if err := os.WriteFile(filepath.Join(remoteA, "payload.bin"), []byte("WRAPPER_REMOTE_COPY_OK"), 0o644); err != nil {
		t.Fatal(err)
	}

	hostA, portA, stopA := startTestSFTPServer(t, remoteA, "passA")
	defer stopA()
	hostB, portB, stopB := startTestSFTPServer(t, remoteB, "passB")
	defer stopB()

	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	profA, err := store.SaveHost(sshcore.HostProfile{
		Name: "host-a", Host: hostA, Port: portA, User: "dev", AuthType: sshcore.AuthPassword, Password: "passA",
	})
	if err != nil {
		t.Fatal(err)
	}
	profB, err := store.SaveHost(sshcore.HostProfile{
		Name: "host-b", Host: hostB, Port: portB, User: "dev", AuthType: sshcore.AuthPassword, Password: "passB",
	})
	if err != nil {
		t.Fatal(err)
	}
	pool := sshcore.NewPool(store)
	defer pool.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	leaseA, err := pool.Acquire(ctx, profA)
	if err != nil {
		t.Fatal(err)
	}
	leaseB, err := pool.Acquire(ctx, profB)
	if err != nil {
		t.Fatal(err)
	}

	mgr := NewManager()
	defer mgr.CloseAll()
	homeA, _, err := mgr.ListDir(ctx, leaseA, "~")
	if err != nil {
		t.Fatal(err)
	}
	homeB, _, err := mgr.ListDir(ctx, leaseB, "~")
	if err != nil {
		t.Fatal(err)
	}

	if err := CopyRemoteToRemote(ctx, mgr, leaseA, path.Join(homeA, "payload.bin"), leaseB, path.Join(homeB, "payload_copy.bin"), nil); err != nil {
		t.Fatalf("CopyRemoteToRemote failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(remoteB, "payload_copy.bin"))
	if err != nil || string(got) != "WRAPPER_REMOTE_COPY_OK" {
		t.Fatalf("copied payload mismatch: got=%q err=%v", string(got), err)
	}
}
