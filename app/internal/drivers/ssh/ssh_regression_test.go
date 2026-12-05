package sshcore

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"golang.org/x/crypto/ssh"
	"io"
	"net"
	"strconv"
	"testing"
	"time"
)

func TestSSHRegressionBackupCanDisableForwardAgent(t *testing.T) {
	src, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	original, err := src.SaveHost(HostProfile{Name: "review", Host: "127.0.0.1", User: "review", AuthType: AuthPassword, Password: "review-only", ForwardAgent: false, TmuxSession: "", EnvVars: ""})
	if err != nil {
		t.Fatal(err)
	}
	backup, err := ExportFromStore(src, ExportOptions{Format: ExportFormatAgentDeckEncrypted, Passphrase: "review-only-pass"})
	if err != nil {
		t.Fatal(err)
	}
	changed := original
	changed.ForwardAgent = true
	changed.TmuxSession = "old-session"
	changed.EnvVars = "OLD=1"
	if _, err = src.SaveHost(changed); err != nil {
		t.Fatal(err)
	}
	prev, err := ParseUniversalImport([]HostProfile{changed}, backup.Content, "review", ImportFormatAuto, "review-only-pass")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ApplyImportPreview(src, prev, DuplicateOverwrite); err != nil {
		t.Fatal(err)
	}
	got, _, err := src.GetHost(original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ForwardAgent || got.TmuxSession != "" || got.EnvVars != "" {
		t.Errorf("restoring full backup failed to restore explicit disabled/empty settings: forward=%t tmux=%q env=%q", got.ForwardAgent, got.TmuxSession, got.EnvVars)
	}
}

func TestSSHRegressionAuxOpenHonorsCancellation(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	doneServer := make(chan struct{})
	gotChannel := make(chan struct{}, 1)
	go func() {
		defer close(doneServer)
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		sc, chans, reqs, err := ssh.NewServerConn(raw, cfg)
		if err != nil {
			return
		}
		defer sc.Close()
		go ssh.DiscardRequests(reqs)
		for nc := range chans {
			gotChannel <- struct{}{}
			<-stop
			nc.Reject(ssh.Prohibited, "test cleanup")
		}
	}()
	pool := NewPool(nil)
	defer func() { close(stop); pool.CloseAll(); ln.Close(); <-doneServer }()
	host, ps, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(ps)
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer dialCancel()
	lease, err := pool.Acquire(dialCtx, HostProfile{Host: host, Port: port, User: "review", Password: "review", AuthType: AuthPassword, KeepAliveSec: -1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	go func() { _, err := runAuxCommandWithContext(ctx, lease, "echo test", io.Reader(nil)); finished <- err }()
	select {
	case <-gotChannel:
	case <-time.After(time.Second):
		t.Fatal("no auxiliary channel request")
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(150 * time.Millisecond):
		t.Error("canceled auxiliary operation stuck opening SSH channel before cancellation select")
		pool.CloseAll()
		<-finished
	}
}

func TestSSHRegressionContinuationPreservesShellTokens(t *testing.T) {
	for _, cmd := range []string{"re\\\nboot", "rm -\\\nrf /", "echo ok # note\\\nre\\\nboot", "# note\\\nre\\\nboot", "echo \\\\\nreboot"} {
		if _, hit := DetectDangerousCommand(cmd); !hit {
			t.Errorf("shell line continuation removes newline without adding space, but guard missed %q", cmd)
		}
	}
}

func TestCompleteBackupClearsSecretsButRedactedBackupPreservesThem(t *testing.T) {
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	original, err := store.SaveHost(HostProfile{Name: "restore", Host: "127.0.0.1", User: "review", AuthType: AuthPassword})
	if err != nil {
		t.Fatal(err)
	}
	complete, err := ExportFromStore(store, ExportOptions{Format: ExportFormatAgentDeckEncrypted, Passphrase: "review-only"})
	if err != nil {
		t.Fatal(err)
	}
	redacted, err := ExportFromStore(store, ExportOptions{Format: ExportFormatAgentDeckJSON})
	if err != nil {
		t.Fatal(err)
	}
	changed := original
	changed.Password = "keep-or-clear"
	changed.TOTPSecret = "JBSWY3DPEHPK3PXP"
	changed.ForwardAgent = true
	for _, tc := range []struct {
		name, content, pass string
		keepSecrets         bool
	}{
		{"redacted", redacted.Content, "", true},
		{"complete", complete.Content, "review-only", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := store.SaveHost(changed); err != nil {
				t.Fatal(err)
			}
			preview, err := ParseUniversalImport([]HostProfile{changed}, tc.content, "backup", ImportFormatAuto, tc.pass)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ApplyImportPreview(store, preview, DuplicateOverwrite); err != nil {
				t.Fatal(err)
			}
			restored, _, err := store.GetHost(original.ID)
			if err != nil {
				t.Fatal(err)
			}
			if restored.ForwardAgent {
				t.Error("disabled forwarding was not restored")
			}
			if (restored.Password != "") != tc.keepSecrets || (restored.TOTPSecret != "") != tc.keepSecrets {
				t.Error("backup credential inclusion flag not respected")
			}
		})
	}
}

func TestLegacyNativeBackupRestoresDisabledFields(t *testing.T) {
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	current, err := store.SaveHost(HostProfile{Name: "legacy", Host: "127.0.0.1", User: "review", Password: "keep", ForwardAgent: true, TmuxSession: "old", EnvVars: "OLD=1"})
	if err != nil {
		t.Fatal(err)
	}
	legacy := BackupEnvelope{Format: backupFormatID, Version: 1, Payload: &BackupPayload{Hosts: []BackupHost{{Name: current.Name, Host: current.Host, Port: 22, User: current.User, AuthType: AuthPassword}}}}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := ParseUniversalImport([]HostProfile{current}, string(raw), "legacy", ImportFormatAuto, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyImportPreview(store, preview, DuplicateOverwrite); err != nil {
		t.Fatal(err)
	}
	got, _, err := store.GetHost(current.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ForwardAgent || got.TmuxSession != "" || got.EnvVars != "" || got.Password != "keep" {
		t.Fatal("legacy native backup defaults or redacted credentials were not restored correctly")
	}
}
