//go:build windows

package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The language server starts its worker after the initialize request. It
// stays alive until the test holds process handles for both members.
func TestWindowsLSPJobHelper(t *testing.T) {
	mode := os.Getenv("AGENTDECK_LSP_JOB_TEST_MODE")
	if mode == "" {
		return
	}
	if mode == "worker" {
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	reader := bufio.NewReader(os.Stdin)
	read := func() rpcEnvelope {
		n := 0
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				os.Exit(1)
			}
			if line == "\r\n" {
				break
			}
			if strings.HasPrefix(line, "Content-Length:") {
				_, _ = fmt.Sscanf(line, "Content-Length: %d", &n)
			}
		}
		raw := make([]byte, n)
		if _, err := io.ReadFull(reader, raw); err != nil {
			os.Exit(1)
		}
		var req rpcEnvelope
		if err := json.Unmarshal(raw, &req); err != nil {
			os.Exit(1)
		}
		return req
	}
	req := read()
	exe, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	worker := exec.Command(exe, "-test.run=^TestWindowsLSPJobHelper$")
	worker.Env = append(os.Environ(), "AGENTDECK_LSP_JOB_TEST_MODE=worker")
	prepareHiddenCmd(worker)
	if err = worker.Start(); err != nil {
		os.Exit(1)
	}
	if err = os.WriteFile("worker.pid", []byte(strconv.Itoa(worker.Process.Pid)), 0600); err != nil {
		os.Exit(1)
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"capabilities": map[string]any{}}})
	_, _ = fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n", len(body))
	_, _ = os.Stdout.Write(body)
	for {
		if read().Method == "test/exit" {
			os.Exit(2)
		}
	}
}

func TestWindowsLSPJobReclaimsDescendantAfterEOF(t *testing.T) {
	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTDECK_LSP_JOB_TEST_MODE", "server")
	mgr := NewManager(filepath.Join(root, "servers"))
	defer mgr.Close()
	mgr.SetCustomSpecs([]CustomServerSpec{{ID: "job_ls", DisplayName: "Job LS", Command: exe, Args: []string{"-test.run=^TestWindowsLSPJobHelper$"}, Extensions: []string{".jobtest"}, Enabled: true}})
	closed := make(chan *Client, 1)
	mgr.SetClientClosedHandler(func(c *Client) { closed <- c })
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cli, _, err := mgr.ClientForFile(ctx, filepath.Join(root, "sample.jobtest"), root)
	if err != nil || cli == nil {
		t.Fatalf("start helper: %v", err)
	}
	if cli.guard == nil || cli.guard.job == 0 {
		t.Fatal("missing Windows job handle")
	}
	raw, err := os.ReadFile(filepath.Join(root, "worker.pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	open := func(pid int) windows.Handle {
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
		if err != nil {
			t.Fatalf("OpenProcess %d: %v", pid, err)
		}
		t.Cleanup(func() { _ = windows.CloseHandle(h) })
		if event, err := windows.WaitForSingleObject(h, 0); err != nil || event != uint32(windows.WAIT_TIMEOUT) {
			t.Fatalf("process %d wasn't running: %d %v", pid, event, err)
		}
		return h
	}
	server, child := open(cli.cmd.Process.Pid), open(pid)
	t.Logf("containing test process %d, server %d, worker %d", os.Getpid(), cli.cmd.Process.Pid, pid)
	if err := cli.conn.Notify("test/exit", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-closed:
		if c != cli || c.guard != nil || c.cmd.ProcessState == nil {
			t.Fatal("close handler ran before process/job cleanup")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for _, h := range []windows.Handle{server, child} {
		if event, err := windows.WaitForSingleObject(h, 3000); err != nil || event != windows.WAIT_OBJECT_0 {
			t.Fatalf("process still running: %d %v", event, err)
		}
	}
}
