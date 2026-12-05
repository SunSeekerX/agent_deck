package ui

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	sshcore "agent_deck/internal/drivers/ssh"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type sessionFileHandler struct{ raw []byte }

func (h *sessionFileHandler) Fileread(*sftp.Request) (io.ReaderAt, error) {
	return bytes.NewReader(h.raw), nil
}

func TestRemoteSessionStreamUsesIndependentSSHChannel(t *testing.T) {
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
	payload := []byte(strings.Repeat("session data\n", 300000))
	var workers sync.WaitGroup
	workers.Add(1)
	go func() {
		defer workers.Done()
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		conn, channels, requests, err := ssh.NewServerConn(raw, cfg)
		if err != nil {
			return
		}
		defer conn.Close()
		go ssh.DiscardRequests(requests)
		for next := range channels {
			channel, reqs, err := next.Accept()
			if err != nil {
				continue
			}
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer channel.Close()
				for req := range reqs {
					if req.Type == "subsystem" {
						_ = req.Reply(true, nil)
						server := sftp.NewRequestServer(channel, sftp.Handlers{FileGet: &sessionFileHandler{raw: payload}})
						_ = server.Serve()
						_ = server.Close()
						return
					}
					if req.WantReply {
						_ = req.Reply(true, nil)
					}
				}
			}()
		}
	}()
	pool := sshcore.NewPool(nil)
	defer func() { pool.CloseAll(); _ = ln.Close(); workers.Wait() }()
	hostName, portText, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portText)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lease, err := pool.Acquire(ctx, sshcore.HostProfile{ID: "session-reader", Host: hostName, Port: port, User: "test", Password: "test-only", KeepAliveSec: -1})
	if err != nil {
		t.Fatal(err)
	}
	active, err := lease.NewSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer active.Close()
	m := New()
	m.host = newStubSSHHost(false)
	m.sshWS = &sshWorkspaceState{pool: pool, sftpMgr: sftpNewManager()}
	reader, err := m.OpenRemoteFile(ctx, lease.HostID, "/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if err = reader.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, payload) {
		t.Fatalf("large remote session truncated: got %d want %d", len(raw), len(payload))
	}
	canceled, stop := context.WithCancel(ctx)
	reader, err = m.OpenRemoteFile(canceled, lease.HostID, "/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	stop()
	_ = reader.Close()
	if ok, err := active.SendRequest("still-alive", true, nil); err != nil || !ok {
		t.Fatalf("closing session reader killed running terminal: %v %v", ok, err)
	}
}
