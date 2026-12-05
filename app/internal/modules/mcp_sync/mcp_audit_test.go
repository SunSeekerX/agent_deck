package syncmgr

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
)

// TestMCPAuditGrandchildHelper 作为跨平台自启动子进程桩，模拟会派生并遗留孙进程的 Stdio MCP 包装器。
// 正常执行 go test 时环境变量为空，立即返回不产生副作用。
func TestMCPAuditGrandchildHelper(t *testing.T) {
	mode := os.Getenv("AGENT_DECK_TEST_AUDIT_HELPER")
	if mode == "" {
		return
	}
	pidFile := os.Getenv("AGENT_DECK_TEST_PID_FILE")

	switch mode {
	case "grandchild":
		if pidFile != "" {
			tmp := pidFile + ".tmp"
			_ = os.WriteFile(tmp, []byte(strconv.Itoa(os.Getpid())), 0o600)
			_ = os.Rename(tmp, pidFile)
		}
		time.Sleep(60 * time.Second)
		os.Exit(0)

	case "hang_parent":
		spawnAuditTestGrandchild(pidFile)
		// 父进程故意不响应任何 JSON-RPC，且孙进程继承 stdout/stderr 管道句柄
		time.Sleep(60 * time.Second)
		os.Exit(0)

	case "mock_mcp":
		spawnAuditTestGrandchild(pidFile)
		waitForFileExist(pidFile, 3*time.Second)

		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal([]byte(line), &req) != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2024-11-05","serverInfo":{"name":"mock-stdio-mcp","version":"1.0"}}}`+"\n", string(req.ID))
			case "tools/list":
				fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"alpha","description":"Alpha tool","inputSchema":{"type":"object"}},{"name":"beta","description":"Beta tool","inputSchema":{"type":"object"}}]}}`+"\n", string(req.ID))
			}
		}
		// 即使 stdin 关闭也故意驻留，验证体检收尾会主动终止整个进程树
		time.Sleep(60 * time.Second)
		os.Exit(0)
	}
}

func spawnAuditTestGrandchild(pidFile string) {
	child := exec.Command(os.Args[0], "-test.run=^TestMCPAuditGrandchildHelper$")
	child.Env = append(os.Environ(),
		"AGENT_DECK_TEST_AUDIT_HELPER=grandchild",
		"AGENT_DECK_TEST_PID_FILE="+pidFile,
	)
	// 故意让孙进程继承 stdout/stderr，复现子进程残留阻塞管道与 cmd.Wait 的真实故障
	child.Stdout = os.Stdout
	child.Stderr = os.Stderr
	_ = child.Start()
}

func waitForFileExist(path string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(b)) != "" {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	return false
}

func readHelperPID(t *testing.T, pidFile string) int {
	t.Helper()
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("expected grandchild pid file %s to exist: %v", pidFile, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid grandchild pid %q: %v", string(raw), err)
	}
	t.Cleanup(func() {
		if isPIDAlive(pid) {
			if proc, err := os.FindProcess(pid); err == nil {
				_ = proc.Kill()
			}
		}
	})
	return pid
}

func assertPIDTerminated(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if !isPIDAlive(pid) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("expected grandchild process PID %d to be terminated with parent audit process tree, but it is still alive", pid)
}

func TestAuditStdioMCPServerTimeoutKillsGrandchildTree(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	// 等孙进程启动并落盘 PID 后立刻触发短超时取消，兼顾慢机稳定性与快速收敛
	var cancelAt time.Time
	cancelCh := make(chan time.Time, 1)
	go func() {
		if waitForFileExist(pidFile, 3*time.Second) {
			time.Sleep(60 * time.Millisecond)
			cancelCh <- time.Now()
			cancel()
		} else {
			cancelCh <- time.Now()
		}
	}()

	srv := appcfg.MCPServerConfig{
		ID:        "hang_tree",
		Name:      "hang_tree",
		Transport: "stdio",
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestMCPAuditGrandchildHelper$"},
		Env: map[string]string{
			"AGENT_DECK_TEST_AUDIT_HELPER": "hang_parent",
			"AGENT_DECK_TEST_PID_FILE":     pidFile,
		},
	}

	res := AuditMCPServer(ctx, srv)
	cancelAt = <-cancelCh
	afterCancel := time.Since(cancelAt)

	if res.Reachable || res.Error == "" {
		t.Fatalf("expected timeout audit to fail, got: %+v", res)
	}
	if afterCancel > 2*time.Second {
		t.Fatalf("expected AuditMCPServer to return promptly after cancellation (<2s), took %v", afterCancel)
	}

	grandchildPID := readHelperPID(t, pidFile)
	assertPIDTerminated(t, grandchildPID)
}

func TestAuditStdioMCPServerSuccessCleansUpGrandchildTree(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild_ok.pid")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	srv := appcfg.MCPServerConfig{
		ID:        "mock_stdio",
		Name:      "mock_stdio",
		Transport: "stdio",
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestMCPAuditGrandchildHelper$"},
		Env: map[string]string{
			"AGENT_DECK_TEST_AUDIT_HELPER": "mock_mcp",
			"AGENT_DECK_TEST_PID_FILE":     pidFile,
		},
	}

	start := time.Now()
	res := AuditMCPServer(ctx, srv)
	elapsed := time.Since(start)

	if !res.Reachable || res.ToolCount != 2 || res.ServerInfo != "mock-stdio-mcp 1.0" {
		t.Fatalf("unexpected stdio audit result: %+v", res)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("expected stdio audit happy path to finish promptly without hanging on grandchild, took %v", elapsed)
	}

	grandchildPID := readHelperPID(t, pidFile)
	assertPIDTerminated(t, grandchildPID)
}
