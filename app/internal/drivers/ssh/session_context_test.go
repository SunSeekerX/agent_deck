package sshcore

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestSessionCancellationPreservesActiveChannelAndBoundsPendingOpens(t *testing.T) {
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pending := make(chan ssh.NewChannel, 8)
	var workers sync.WaitGroup
	workers.Add(1)
	go func() {
		defer workers.Done()
		raw, err := listener.Accept()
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
		first := true
		for next := range channels {
			if !first {
				pending <- next
				continue
			}
			first = false
			ch, requests, err := next.Accept()
			if err != nil {
				return
			}
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer ch.Close()
				for request := range requests {
					if request.WantReply {
						_ = request.Reply(true, nil)
					}
				}
			}()
		}
	}()
	pool := NewPool(nil)
	defer func() {
		pool.CloseAll()
		_ = listener.Close()
		workers.Wait()
	}()
	host, portString, _ := net.SplitHostPort(listener.Addr().String())
	port, _ := strconv.Atoi(portString)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	lease, err := pool.Acquire(ctx, HostProfile{Host: host, Port: port, User: "review", Password: "test-only", KeepAliveSec: -1})
	if err != nil {
		t.Fatal(err)
	}
	active, err := lease.NewSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer active.Close()
	for i := 0; i < 12; i++ {
		openCtx, stop := context.WithTimeout(ctx, 15*time.Millisecond)
		session, err := lease.NewSession(openCtx)
		stop()
		if err == nil || session != nil {
			t.Fatal("unacknowledged channel unexpectedly opened")
		}
	}
	if got := len(pending); got != 4 {
		t.Fatalf("expected four bounded pending opens, got %d", got)
	}
	if ok, err := active.SendRequest("still-alive", true, nil); err != nil || !ok {
		t.Fatalf("canceling new sessions broke active terminal: ok=%v err=%v", ok, err)
	}
	next := <-pending
	late, requests, err := next.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer late.Close()
	go ssh.DiscardRequests(requests)
	closed := make(chan error, 1)
	go func() {
		var buf [1]byte
		_, err := late.Read(buf[:])
		closed <- err
	}()
	select {
	case err := <-closed:
		if err != io.EOF {
			t.Fatalf("late abandoned session not closed cleanly: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("late abandoned session was not reclaimed")
	}
	for len(pending) > 0 {
		_ = (<-pending).Reject(ssh.Prohibited, "test completed")
	}
	for len(lease.openSlots) > 0 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if len(lease.openSlots) != 0 {
		t.Fatal("pending opens did not drain after server replies")
	}
}
