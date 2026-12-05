//go:build windows

package instance

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestDirectoryScopedLaunchForwarding(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	root := t.TempDir()
	first, primary, err := Acquire(ctx, root, Launch{}, false)
	if err != nil || !primary {
		t.Fatalf("first acquire: primary=%v err=%v", primary, err)
	}
	defer first.Close()
	want := Launch{Args: []string{"--module", "settings", "--open-file", "中文 空格.go:12"}, WorkingDir: root}
	second, primary, err := Acquire(ctx, filepath.Join(root, "."), want, false)
	if err != nil || primary || second != nil {
		t.Fatalf("forward: primary=%v err=%v", primary, err)
	}
	got := make(chan Launch, 1)
	first.SetHandler(func(launch Launch) { got <- launch })
	select {
	case actual := <-got:
		if !reflect.DeepEqual(actual, want) {
			t.Fatalf("launch changed: %+v", actual)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	other, primary, err := Acquire(ctx, t.TempDir(), Launch{}, false)
	if err != nil || !primary {
		t.Fatalf("independent data directory: primary=%v err=%v", primary, err)
	}
	other.Close()
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("launch broker wrote files: %v %v", entries, err)
	}
	first.Close()
	again, primary, err := Acquire(ctx, root, Launch{}, false)
	if err != nil || !primary {
		t.Fatalf("reacquire after close: primary=%v err=%v", primary, err)
	}
	again.Close()
}

func TestRelaunchWaitsForExistingDirectory(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	root := t.TempDir()
	first, _, err := Acquire(ctx, root, Launch{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	type result struct {
		broker  *Broker
		primary bool
		err     error
	}
	results := make(chan result, 1)
	go func() { b, primary, err := Acquire(ctx, root, Launch{}, true); results <- result{b, primary, err} }()
	select {
	case r := <-results:
		if r.broker != nil {
			r.broker.Close()
		}
		t.Fatal("relaunch bypassed active instance")
	case <-time.After(75 * time.Millisecond):
	}
	first.Close()
	select {
	case r := <-results:
		if r.err != nil || !r.primary {
			t.Fatalf("relaunch: primary=%v err=%v", r.primary, r.err)
		}
		r.broker.Close()
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestProcessExitReleasesDirectoryInstance(t *testing.T) {
	if root := os.Getenv("AGENT_DECK_INSTANCE_CHILD_ROOT"); root != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		broker, primary, err := Acquire(ctx, root, Launch{}, false)
		cancel()
		if err != nil || !primary {
			os.Exit(12)
		}
		defer broker.Close()
		fmt.Println("ready")
		time.Sleep(20 * time.Second)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	root := t.TempDir()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProcessExitReleasesDirectoryInstance$")
	cmd.Env = append(os.Environ(), "AGENT_DECK_INSTANCE_CHILD_ROOT="+root)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	ready := make(chan string, 1)
	go func() { line, _ := bufio.NewReader(out).ReadString('\n'); ready <- line }()
	select {
	case line := <-ready:
		if line != "ready\n" {
			t.Fatalf("child readiness: %q", line)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	broker, primary, err := Acquire(ctx, root, Launch{}, false)
	if err != nil || !primary {
		t.Fatalf("crashed instance retained lock: primary=%v err=%v", primary, err)
	}
	broker.Close()
}
