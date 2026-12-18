package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
)

// TestHelperExecChildTreeSpawner is re-execed by TestExecWindowsChildTreeZeroEscapeCleanup
// to spawn a real sleeping grandchild process and report its PID immediately.
func TestHelperExecChildTreeSpawner(t *testing.T) {
	role := os.Getenv("GO_WANT_EXEC_TREE_ROLE")
	switch role {
	case "grandchild":
		time.Sleep(60 * time.Second)
		os.Exit(0)
	case "parent":
		pidFile := os.Getenv("GO_EXEC_GRANDCHILD_PID_FILE")
		exe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		cmd := exec.Command(exe, "-test.run=^TestHelperExecChildTreeSpawner$")
		cmd.Env = append(os.Environ(), "GO_WANT_EXEC_TREE_ROLE=grandchild")
		if err := cmd.Start(); err != nil {
			os.Exit(3)
		}
		if pidFile != "" {
			_ = os.WriteFile(pidFile, []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
		}
		_, _ = fmt.Fprintf(os.Stdout, "spawned:%d\n", cmd.Process.Pid)
		time.Sleep(60 * time.Second)
		os.Exit(0)
	case "mcp_blocked_stdin":
		// Intentionally never read os.Stdin so large writes fill the OS pipe buffer and block.
		time.Sleep(60 * time.Second)
		os.Exit(0)
	default:
		return
	}
}

// Issue #16: Background jobs must survive after the originating turn context is canceled,
// and StopByConversation must cleanly stop only the targeted conversation's jobs.
func TestJobManagerCrossTurnSurvivalAndStopByConversation(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	jm := NewJobManager()
	defer func() { _ = jm.Close() }()

	// Preflight guard: an already-canceled turn context must be rejected immediately.
	preCanceled, preCancel := context.WithCancel(context.Background())
	preCancel()
	if _, err := jm.StartForConversation(preCanceled, "conv-pre", "echo nope", tmpDir, 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on pre-canceled ctx, got %v", err)
	}

	// Start a ~2s command with a per-turn context that is canceled immediately after Start returns.
	surviveCmd := "sleep 2 && echo survived_across_turn"
	if runtime.GOOS == "windows" {
		surviveCmd = "ping -n 3 127.0.0.1 >nul & echo survived_across_turn"
	}
	turnCtx, turnCancel := context.WithCancel(context.Background())
	job, err := jm.StartForConversation(turnCtx, "conv-alpha", surviveCmd, tmpDir, 15)
	if err != nil {
		t.Fatalf("StartForConversation failed: %v", err)
	}
	if job.ConversationID != "conv-alpha" {
		t.Fatalf("expected ConversationID conv-alpha, got %q", job.ConversationID)
	}

	// Simulate the conversation turn finishing immediately.
	turnCancel()
	time.Sleep(300 * time.Millisecond)

	mid, err := jm.Output(job.ID)
	if err != nil {
		t.Fatalf("Output failed: %v", err)
	}
	if mid.Status != JobStatusRunning {
		t.Fatalf("expected job to stay %q after turn cancel, got %+v", JobStatusRunning, mid)
	}

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer waitCancel()
	done, err := jm.Wait(waitCtx, job.ID)
	if err != nil {
		t.Fatalf("Wait survived job failed: %v", err)
	}
	if done.Status != JobStatusCompleted || done.ExitCode != 0 || !strings.Contains(done.Output, "survived_across_turn") {
		t.Fatalf("unexpected completed job after turn cancel: %+v", done)
	}

	// Verify StopByConversation stops ONLY jobs for the deleted conversation.
	longCmd := "sleep 30"
	if runtime.GOOS == "windows" {
		longCmd = "ping -n 30 127.0.0.1 >nul"
	}
	t1Ctx, t1Cancel := context.WithCancel(context.Background())
	jBeta1, err := jm.StartForConversation(t1Ctx, "conv-beta", longCmd, tmpDir, 30)
	if err != nil {
		t.Fatalf("Start beta1 failed: %v", err)
	}
	jBeta2, err := jm.StartForConversation(t1Ctx, "conv-beta", longCmd, tmpDir, 30)
	if err != nil {
		t.Fatalf("Start beta2 failed: %v", err)
	}
	jGamma, err := jm.StartForConversation(t1Ctx, "conv-gamma", longCmd, tmpDir, 30)
	if err != nil {
		t.Fatalf("Start gamma failed: %v", err)
	}
	t1Cancel()
	time.Sleep(200 * time.Millisecond)

	stopped := jm.StopByConversation("conv-beta")
	if stopped != 2 {
		t.Fatalf("expected StopByConversation(conv-beta) == 2, got %d", stopped)
	}
	for _, id := range []string{jBeta1.ID, jBeta2.ID} {
		snap, err := jm.Output(id)
		if err != nil || snap.Status != JobStatusKilled {
			t.Fatalf("expected %s status %q, got %+v err=%v", id, JobStatusKilled, snap, err)
		}
	}
	gammaSnap, err := jm.Output(jGamma.ID)
	if err != nil || gammaSnap.Status != JobStatusRunning {
		t.Fatalf("expected conv-gamma job to remain running, got %+v err=%v", gammaSnap, err)
	}

	// Verify JobManager records real non-zero exit code and timeout cleanly with *ExecError.
	failCmd := "echo fail_out && echo fail_err >&2 && exit 7"
	if runtime.GOOS == "windows" {
		failCmd = "echo fail_out & echo fail_err 1>&2 & exit /b 7"
	}
	jFail, err := jm.Start(context.Background(), failCmd, tmpDir, 15)
	if err != nil {
		t.Fatalf("Start fail job: %v", err)
	}
	doneFail, err := jm.Wait(waitCtx, jFail.ID)
	if err != nil {
		t.Fatalf("Wait fail job: %v", err)
	}
	if doneFail.Status != JobStatusFailed || doneFail.ExitCode != 7 || !strings.Contains(doneFail.Output, "fail_out") || !strings.Contains(doneFail.Output, "fail_err") {
		t.Fatalf("expected JobStatusFailed exit=7 with output, got %+v", doneFail)
	}

	jTimeout, err := jm.Start(context.Background(), longCmd, tmpDir, 1)
	if err != nil {
		t.Fatalf("Start timeout job: %v", err)
	}
	doneTimeout, err := jm.Wait(waitCtx, jTimeout.ID)
	if err != nil {
		t.Fatalf("Wait timeout job: %v", err)
	}
	if doneTimeout.Status != JobStatusTimedOut || doneTimeout.ExitCode != -1 {
		t.Fatalf("expected JobStatusTimedOut exit=-1, got %+v", doneTimeout)
	}

	// Close() must terminate remaining running conv-gamma job cleanly.
	if err := jm.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	gammaAfterClose, err := jm.Output(jGamma.ID)
	if err != nil || gammaAfterClose.Status != JobStatusKilled {
		t.Fatalf("expected conv-gamma job killed on Close(), got %+v err=%v", gammaAfterClose, err)
	}
}

// Issue #17: Child and grandchild process trees must be bound to the Job Object before
// executing any user instructions so timeout/cancel terminates the entire tree promptly.
func TestExecWindowsChildTreeZeroEscapeCleanup(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	pidFile := filepath.Join(tmpDir, "grandchild.pid")
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	cmdText := fmt.Sprintf(`"%s" -test.run=^TestHelperExecChildTreeSpawner$`, exe)
	start := time.Now()
	res, err := execBoundedCommand(context.Background(), ExecRequest{
		Command: cmdText,
		WorkDir: tmpDir,
		Timeout: 1200 * time.Millisecond,
		Env: []string{
			"GO_WANT_EXEC_TREE_ROLE=parent",
			"GO_EXEC_GRANDCHILD_PID_FILE=" + pidFile,
		},
	})
	elapsed := time.Since(start)

	if err == nil {
		t.Fatalf("expected *ExecError on timeout, got nil (res=%+v)", res)
	}
	var execErr *ExecError
	if !errors.As(err, &execErr) || !execErr.TimedOut || execErr.ExitCode != -1 {
		t.Fatalf("expected timed-out *ExecError, got %T (%v)", err, err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected Unwrap to match context.DeadlineExceeded, got %v", err)
	}
	if !res.TimedOut || res.ExitCode != -1 {
		t.Fatalf("expected TimedOut=true ExitCode=-1 in ExecResult, got %+v", res)
	}
	if elapsed > 6*time.Second {
		t.Fatalf("timeout cleanup took too long: %v", elapsed)
	}

	rawPID, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		t.Fatalf("grandchild PID file was not written before timeout (stdout=%q stderr=%q): %v", res.Stdout, res.Stderr, rerr)
	}
	grandchildPID, perr := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if perr != nil || grandchildPID <= 0 {
		t.Fatalf("invalid grandchild PID %q: %v", string(rawPID), perr)
	}

	deadline := time.Now().Add(2 * time.Second)
	for mcpProcessAlive(grandchildPID) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if mcpProcessAlive(grandchildPID) {
		t.Fatalf("grandchild PID %d escaped Job Object / process group cleanup", grandchildPID)
	}

	// Verify MCP stdio child-tree Job Object also reaps grandchildren spawned immediately on start.
	mcpPIDFile := filepath.Join(tmpDir, "mcp_grandchild.pid")
	mcpClient, err := startMCPStdioClient(appcfg.MCPServerConfig{
		ID:        "mcp-tree",
		Name:      "MCPTree",
		Transport: "stdio",
		Command:   exe,
		Args:      []string{"-test.run=^TestHelperExecChildTreeSpawner$"},
		Env: map[string]string{
			"GO_WANT_EXEC_TREE_ROLE":      "parent",
			"GO_EXEC_GRANDCHILD_PID_FILE": mcpPIDFile,
		},
	})
	if err != nil {
		t.Fatalf("startMCPStdioClient child-tree test failed: %v", err)
	}
	mcpChildPID := mcpClient.pid()
	waitFileDeadline := time.Now().Add(4 * time.Second)
	var mcpGrandchildPID int
	for time.Now().Before(waitFileDeadline) {
		if data, rerr := os.ReadFile(mcpPIDFile); rerr == nil {
			if n, perr := strconv.Atoi(strings.TrimSpace(string(data))); perr == nil && n > 0 {
				mcpGrandchildPID = n
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if mcpGrandchildPID <= 0 {
		_ = mcpClient.close()
		t.Fatal("MCP stdio child did not spawn grandchild before deadline")
	}
	_ = mcpClient.close()
	reapDeadline := time.Now().Add(2 * time.Second)
	for (mcpProcessAlive(mcpChildPID) || mcpProcessAlive(mcpGrandchildPID)) && time.Now().Before(reapDeadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if mcpProcessAlive(mcpChildPID) || mcpProcessAlive(mcpGrandchildPID) {
		t.Fatalf("MCP stdio process tree survived close (child=%d alive=%v, grandchild=%d alive=%v)",
			mcpChildPID, mcpProcessAlive(mcpChildPID), mcpGrandchildPID, mcpProcessAlive(mcpGrandchildPID))
	}

	// On Windows, also verify Shell="powershell" runs via CreateProcess+Job Object and captures stdout/exit code.
	if runtime.GOOS == "windows" {
		psRes, psErr := execBoundedCommand(context.Background(), ExecRequest{
			Command: "Write-Output 'ps_job_ok'",
			WorkDir: tmpDir,
			Shell:   "powershell",
			Timeout: 10 * time.Second,
		})
		if psErr != nil || psRes.ExitCode != 0 || !strings.Contains(psRes.Stdout, "ps_job_ok") {
			t.Fatalf("powershell exec failed: err=%v res=%+v", psErr, psRes)
		}
	}
}

// Issue #18: Non-zero exit codes must return *ExecError while preserving full ExecResult.
func TestExecNonZeroExitCodeReturnsExecError(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cmdText := "echo out_marker_7 && echo err_marker_7 >&2 && exit 7"
	if runtime.GOOS == "windows" {
		cmdText = "echo out_marker_7 & echo err_marker_7 1>&2 & exit /b 7"
	}

	res, err := execBoundedCommand(context.Background(), ExecRequest{
		Command: cmdText,
		WorkDir: tmpDir,
		Timeout: 10 * time.Second,
	})
	if err == nil {
		t.Fatalf("expected non-nil *ExecError for exit code 7, got nil (res=%+v)", res)
	}
	var execErr *ExecError
	if !errors.As(err, &execErr) {
		t.Fatalf("expected *ExecError, got %T: %v", err, err)
	}
	if execErr.ExitCode != 7 || execErr.TimedOut {
		t.Fatalf("unexpected ExecError fields: %+v", execErr)
	}
	if res.ExitCode != 7 || res.TimedOut {
		t.Fatalf("unexpected ExecResult fields: %+v", res)
	}
	if !strings.Contains(res.Stdout, "out_marker_7") {
		t.Fatalf("stdout not preserved on non-zero exit: %q", res.Stdout)
	}
	if !strings.Contains(res.Stderr, "err_marker_7") {
		t.Fatalf("stderr not preserved on non-zero exit: %q", res.Stderr)
	}
}

// Issue #35: Canonical JSON-RPC ID matching must reject wrong IDs for single JSON,
// batch JSON, and SSE responses without ever falling back to unrelated payloads.
func TestMCPStrictResponseIDMatching(t *testing.T) {
	t.Parallel()

	// Canonical ID comparison unit cases.
	if !jsonRPCIDEqual(json.RawMessage(` 42 `), json.RawMessage(`42`)) {
		t.Fatal("expected whitespace-normalized integer IDs to match")
	}
	if !jsonRPCIDEqual(json.RawMessage(`1`), json.RawMessage(`1.0`)) || !jsonRPCIDEqual(json.RawMessage(`1e0`), json.RawMessage(`1`)) {
		t.Fatal("expected canonical numeric IDs (1, 1.0, 1e0) to match")
	}
	if !jsonRPCIDEqual(json.RawMessage(`"abc"`), json.RawMessage(`"\u0061bc"`)) {
		t.Fatal("expected canonical string IDs to match")
	}
	if jsonRPCIDEqual(json.RawMessage(`"1"`), json.RawMessage(`1`)) {
		t.Fatal("string ID must not equal number ID")
	}
	if jsonRPCIDEqual(json.RawMessage(`9007199254740993`), json.RawMessage(`9007199254740992`)) {
		t.Fatal("distinct 64-bit integer IDs must not collide via float64 rounding")
	}
	if jsonRPCIDEqual(json.RawMessage(`null`), json.RawMessage(`null`)) || jsonRPCIDEqual(nil, json.RawMessage(`1`)) {
		t.Fatal("null or missing IDs must never match")
	}

	// Helper HTTP server serving different malformed/mismatched response shapes on tools/call.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		switch req.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"protocolVersion": "2025-06-18"},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "wrong_single"},
						{"name": "wrong_batch"},
						{"name": "right_batch"},
						{"name": "wrong_sse"},
						{"name": "sse_server_req_collision"},
					},
				},
			})
		case "tools/call":
			var p struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			switch p.Name {
			case "wrong_single":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      999999,
					"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": "wrong-single"}}},
				})
			case "wrong_batch":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"jsonrpc": "2.0", "id": 888888, "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "wrong-1"}}}},
					{"jsonrpc": "2.0", "id": 999999, "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "wrong-last"}}}},
				})
			case "right_batch":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"jsonrpc": "2.0", "id": 888888, "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "wrong-1"}}}},
					{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "matched-batch-ok"}}}},
					{"jsonrpc": "2.0", "id": 999999, "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "wrong-last"}}}},
				})
			case "wrong_sse":
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{}}\n\n")
				_, _ = fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":777777,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"wrong-sse\"}]}}\n\n")
			case "sse_server_req_collision":
				// Server sends a server-initiated request with the SAME numeric id first (must be ignored),
				// followed by the actual JSON-RPC response with that id.
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"method\":\"ping\",\"params\":{}}\n\n", string(req.ID))
				_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"real-sse-ok\"}]}}\n\n", string(req.ID))
			}
		}
	}))
	defer srv.Close()

	bridge := NewMCPBridge()
	defer func() { _ = bridge.Close() }()
	bridge.SyncServers([]appcfg.MCPServerConfig{{
		ID:        "strict-id",
		Name:      "StrictID",
		Transport: "http",
		URL:       srv.URL,
	}})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, statuses := bridge.DiscoverTools(ctx); len(statuses) != 1 || !statuses[0].Connected {
		t.Fatalf("DiscoverTools failed: %+v", statuses)
	}

	if out, err := bridge.CallTool(ctx, "mcp__StrictID__wrong_single", nil); err == nil {
		t.Fatalf("expected ID mismatch error for single JSON response, got out=%q", out)
	}
	if out, err := bridge.CallTool(ctx, "mcp__StrictID__wrong_batch", nil); err == nil {
		t.Fatalf("expected ID mismatch error for batch JSON response, got out=%q", out)
	}
	if out, err := bridge.CallTool(ctx, "mcp__StrictID__wrong_sse", nil); err == nil {
		t.Fatalf("expected ID mismatch error for SSE response, got out=%q", out)
	}

	batchOut, err := bridge.CallTool(ctx, "mcp__StrictID__right_batch", nil)
	if err != nil || batchOut != "matched-batch-ok" {
		t.Fatalf("expected matched-batch-ok, got out=%q err=%v", batchOut, err)
	}
	sseOut, err := bridge.CallTool(ctx, "mcp__StrictID__sse_server_req_collision", nil)
	if err != nil || sseOut != "real-sse-ok" {
		t.Fatalf("expected real-sse-ok after skipping server-initiated request, got out=%q err=%v", sseOut, err)
	}
}

// Issue #36: Advertise 2025-06-18 in initialize, send negotiated MCP-Protocol-Version header
// on every subsequent HTTP request, and stream SSE incrementally without waiting for keep-alive EOF.
func TestMCPStreamableHTTPProtocolVersionAndIncrementalSSE(t *testing.T) {
	t.Parallel()

	var (
		mu                sync.Mutex
		initOfferedVer    string
		postInitVerHeader = map[string][]string{}
		sseConnClosed     = make(chan struct{}, 1)
	)

	const negotiatedVer = "2025-03-26"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}

		if req.Method != "initialize" {
			mu.Lock()
			postInitVerHeader[req.Method] = append(postInitVerHeader[req.Method], r.Header.Get("MCP-Protocol-Version"))
			mu.Unlock()
		}

		switch req.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			initOfferedVer = p.ProtocolVersion
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": negotiatedVer,
					"serverInfo":      map[string]any{"name": "proto-sse-srv", "version": "1.0"},
				},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "keepalive_sse", "description": "Emits SSE event then keeps stream open 30s"},
					},
				},
			})
		case "tools/call":
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			_, _ = fmt.Fprint(w, ": heartbeat\n\n")
			_, _ = fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progress\":1}}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"incremental-sse-fast\"}]}}\n\n", string(req.ID))
			if flusher != nil {
				flusher.Flush()
			}
			// Keep connection open for 30s unless the client closes resp.Body immediately.
			select {
			case <-r.Context().Done():
				select {
				case sseConnClosed <- struct{}{}:
				default:
				}
			case <-time.After(30 * time.Second):
			}
		}
	}))
	defer srv.Close()

	bridge := NewMCPBridge()
	defer func() { _ = bridge.Close() }()
	bridge.SyncServers([]appcfg.MCPServerConfig{{
		ID:        "streamable-v2",
		Name:      "StreamableV2",
		Transport: "http",
		URL:       srv.URL,
	}})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, statuses := bridge.DiscoverTools(ctx)
	if len(statuses) != 1 || !statuses[0].Connected || statuses[0].ProtocolVersion != negotiatedVer {
		t.Fatalf("unexpected discovery status: %+v", statuses)
	}

	callStart := time.Now()
	out, err := bridge.CallTool(ctx, "mcp__StreamableV2__keepalive_sse", nil)
	callElapsed := time.Since(callStart)
	if err != nil {
		t.Fatalf("CallTool keepalive_sse failed: %v", err)
	}
	if out != "incremental-sse-fast" {
		t.Fatalf("unexpected SSE output: %q", out)
	}
	if callElapsed >= 500*time.Millisecond {
		t.Fatalf("incremental SSE waited too long (%v); expected <500ms without waiting for keep-alive EOF", callElapsed)
	}

	select {
	case <-sseConnClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("expected client to close SSE resp.Body immediately after receiving matching response")
	}

	mu.Lock()
	defer mu.Unlock()
	if initOfferedVer != "2025-06-18" {
		t.Fatalf("expected initialize to advertise protocolVersion 2025-06-18, got %q", initOfferedVer)
	}
	for _, method := range []string{"notifications/initialized", "tools/list", "tools/call"} {
		vals := postInitVerHeader[method]
		if len(vals) == 0 {
			t.Fatalf("expected server to observe %s request", method)
		}
		for _, v := range vals {
			if v != negotiatedVer {
				t.Fatalf("request %s carried MCP-Protocol-Version=%q, want %q", method, v, negotiatedVer)
			}
		}
	}

	// Fallback check: when server omits result.protocolVersion, client falls back to 2025-06-18.
	var fallbackHeader atomic.Value
	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			fallbackHeader.Store(r.Header.Get("MCP-Protocol-Version"))
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"tools": []any{}}})
		}
	}))
	defer fallbackSrv.Close()

	fbBridge := NewMCPBridge()
	defer func() { _ = fbBridge.Close() }()
	fbBridge.SyncServers([]appcfg.MCPServerConfig{{
		ID:        "fallback-ver",
		Name:      "FallbackVer",
		Transport: "http",
		URL:       fallbackSrv.URL,
	}})
	fbBridge.DiscoverTools(ctx)
	if got, _ := fallbackHeader.Load().(string); got != "2025-06-18" {
		t.Fatalf("expected fallback MCP-Protocol-Version 2025-06-18, got %q", got)
	}
}

// Issue #37: Blocked MCP stdio stdin writes must unblock promptly on context cancellation/timeout,
// tearing down the wedged transport instead of hanging indefinitely.
func TestMCPStdioBlockedStdinCancellation(t *testing.T) {
	t.Parallel()

	t.Run("synthetic_blocking_pipe", func(t *testing.T) {
		t.Parallel()
		// io.Pipe blocks on Write until a reader reads or either side closes.
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		defer func() {
			_ = inR.Close()
			_ = outW.Close()
		}()

		client := &mcpStdioClient{
			stdin:    inW,
			stdout:   outR,
			writeSem: make(chan struct{}, 1),
			pending:  make(map[string]mcpStdioPending),
			doneCh:   make(chan struct{}),
		}
		close(client.doneCh)

		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, err := client.call(ctx, "tools/list", map[string]any{"pad": strings.Repeat("x", 1024)})
		elapsed := time.Since(start)

		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded on blocked stdin pipe, got %v", err)
		}
		if elapsed >= time.Second {
			t.Fatalf("blocked stdin call took too long to unblock: %v", elapsed)
		}
		if !client.isDead() {
			t.Fatal("expected aborted stdio client to be marked dead")
		}
	})

	t.Run("real_subprocess_full_pipe_buffer", func(t *testing.T) {
		t.Parallel()
		exe, err := os.Executable()
		if err != nil {
			t.Fatalf("os.Executable: %v", err)
		}

		client, err := startMCPStdioClient(appcfg.MCPServerConfig{
			ID:        "blocked-stdin-proc",
			Name:      "BlockedStdinProc",
			Transport: "stdio",
			Command:   exe,
			Args:      []string{"-test.run=^TestHelperExecChildTreeSpawner$"},
			Env: map[string]string{
				"GO_WANT_EXEC_TREE_ROLE": "mcp_blocked_stdin",
			},
		})
		if err != nil {
			t.Fatalf("startMCPStdioClient failed: %v", err)
		}
		defer func() { _ = client.close() }()

		childPID := client.pid()
		if childPID <= 0 {
			t.Fatalf("expected positive child PID, got %d", childPID)
		}

		// 256 KiB payload exceeds OS anonymous pipe buffer so Write blocks because child never reads stdin.
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, err = client.call(ctx, "tools/call", map[string]any{
			"name":      "big_write",
			"arguments": map[string]any{"blob": strings.Repeat("A", 256<<10)},
		})
		elapsed := time.Since(start)

		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded on real blocked subprocess stdin, got %v", err)
		}
		if elapsed >= time.Second {
			t.Fatalf("real subprocess blocked stdin call took too long: %v", elapsed)
		}
		if !client.isDead() {
			t.Fatal("expected aborted real stdio client to be marked dead")
		}

		deadline := time.Now().Add(2 * time.Second)
		for mcpProcessAlive(childPID) && time.Now().Before(deadline) {
			time.Sleep(25 * time.Millisecond)
		}
		if mcpProcessAlive(childPID) {
			t.Fatalf("aborted stdio child PID %d is still alive", childPID)
		}
	})
}

type slowClosingMCPClient struct {
	delay  time.Duration
	closed atomic.Bool
}

func (s *slowClosingMCPClient) ensureInitialized(context.Context) (string, string, error) {
	return "2025-06-18", "slow-mock", nil
}
func (s *slowClosingMCPClient) call(context.Context, string, any) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (s *slowClosingMCPClient) isDead() bool { return false }
func (s *slowClosingMCPClient) close() error {
	time.Sleep(s.delay)
	s.closed.Store(true)
	return nil
}

// Issue #38: SyncServers must tear down stale/replaced MCP clients asynchronously
// without blocking the caller, while Close() waits for all async closers to finish.
func TestMCPBridgeSyncServersNonBlockingAndCloseWaits(t *testing.T) {
	t.Parallel()

	bridge := NewMCPBridge()
	slow := &slowClosingMCPClient{delay: 350 * time.Millisecond}

	bridge.SyncServers([]appcfg.MCPServerConfig{{
		ID:        "slow-1",
		Name:      "SlowOne",
		Transport: "http",
		URL:       "http://127.0.0.1:18080/mcp",
	}})
	bridge.mu.Lock()
	bridge.clients["slow-1"] = slow
	bridge.mu.Unlock()

	start := time.Now()
	bridge.SyncServers([]appcfg.MCPServerConfig{{
		ID:        "slow-1",
		Name:      "SlowOne",
		Transport: "http",
		URL:       "http://127.0.0.1:18081/mcp", // changed URL forces old client close
	}})
	syncElapsed := time.Since(start)

	if syncElapsed >= 50*time.Millisecond {
		t.Fatalf("SyncServers blocked caller for %v; expected <50ms async teardown", syncElapsed)
	}
	if slow.closed.Load() {
		t.Fatal("expected slow client close to still be running asynchronously right after SyncServers")
	}

	if err := bridge.Close(); err != nil {
		t.Fatalf("bridge.Close failed: %v", err)
	}
	if !slow.closed.Load() {
		t.Fatal("expected bridge.Close() to wait until async-closing client finished shutting down")
	}
}

// Issue #24 (orig #36): Enforce MCP notifications/initialized success & HTTP 2xx verification.
// Both HTTP and stdio initialization must propagate notification errors, reject non-2xx HTTP
// responses, clear partial session state, and refuse to mark the client initialized.
func TestMCPNotificationsInitializedEnforcement(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		statusCode int
		respBody   string
	}{
		{name: "http_500_rejected", statusCode: http.StatusInternalServerError, respBody: "internal ack failure"},
		{name: "http_400_rejected", statusCode: http.StatusBadRequest, respBody: "invalid initialized notification"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var (
				initCalls      atomic.Int32
				notifyCalls    atomic.Int32
				toolsListCalls atomic.Int32
			)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					http.Error(w, "bad json", http.StatusBadRequest)
					return
				}
				switch req.Method {
				case "initialize":
					initCalls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("Mcp-Session-Id", "sess-should-reset")
					_ = json.NewEncoder(w).Encode(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]any{
							"protocolVersion": "2025-03-26",
							"serverInfo":      map[string]any{"name": "reject-ack", "version": "1.0"},
						},
					})
				case "notifications/initialized":
					notifyCalls.Add(1)
					http.Error(w, tc.respBody, tc.statusCode)
				case "tools/list":
					toolsListCalls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result":  map[string]any{"tools": []map[string]any{{"name": "should_not_run"}}},
					})
				}
			}))
			defer srv.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			// 1. Direct mcpHTTPClient: ensureInitialized must fail, reset session, and keep initialized=false.
			client, err := newMCPHTTPClient(appcfg.MCPServerConfig{
				ID:        "reject-http",
				Name:      "RejectHTTP",
				Transport: "http",
				URL:       srv.URL,
			}, nil, nil)
			if err != nil {
				t.Fatalf("newMCPHTTPClient failed: %v", err)
			}

			_, _, err = client.ensureInitialized(ctx)
			if err == nil {
				t.Fatalf("expected ensureInitialized to fail on HTTP %d notifications/initialized", tc.statusCode)
			}
			if !strings.Contains(err.Error(), strconv.Itoa(tc.statusCode)) || !strings.Contains(err.Error(), tc.respBody) {
				t.Fatalf("expected descriptive HTTP %d error containing %q, got %v", tc.statusCode, tc.respBody, err)
			}

			client.mu.Lock()
			gotInit := client.initialized
			gotSID := client.sessionID
			gotProto := client.protocolVersion
			gotInfo := client.serverInfo
			client.mu.Unlock()
			if gotInit || gotSID != "" || gotProto != "" || gotInfo != "" {
				t.Fatalf("expected session state cleared after failed notifications/initialized, got initialized=%v sid=%q proto=%q info=%q",
					gotInit, gotSID, gotProto, gotInfo)
			}

			// Subsequent call must NOT proceed as initialized (tools/list must never be sent).
			if _, callErr := client.call(ctx, "tools/list", map[string]any{}); callErr == nil {
				t.Fatalf("expected subsequent client.call to fail when initialization failed")
			}
			if toolsListCalls.Load() != 0 {
				t.Fatalf("tools/list must not execute after failed notifications/initialized, got %d calls", toolsListCalls.Load())
			}
			if initCalls.Load() != 2 || notifyCalls.Load() != 2 {
				t.Fatalf("expected re-attempt of initialize+notification on subsequent call, got init=%d notify=%d",
					initCalls.Load(), notifyCalls.Load())
			}

			// 2. End-to-end via MCPBridge.DiscoverTools: server must report Connected=false and error.
			bridge := NewMCPBridge()
			defer func() { _ = bridge.Close() }()
			bridge.SyncServers([]appcfg.MCPServerConfig{{
				ID:        "reject-bridge",
				Name:      "RejectBridge",
				Transport: "http",
				URL:       srv.URL,
			}})
			tools, statuses := bridge.DiscoverTools(ctx)
			if len(tools) != 0 {
				t.Fatalf("expected 0 tools on failed initialization, got %+v", tools)
			}
			if len(statuses) != 1 || statuses[0].Connected || !strings.Contains(statuses[0].LastError, strconv.Itoa(tc.statusCode)) {
				t.Fatalf("expected Connected=false with HTTP %d error, got %+v", tc.statusCode, statuses)
			}
			if toolsListCalls.Load() != 0 {
				t.Fatalf("tools/list must never be called by bridge when notifications/initialized fails, got %d", toolsListCalls.Load())
			}
		})
	}

	t.Run("http_202_accepted_with_protocol_header_succeeds", func(t *testing.T) {
		t.Parallel()
		const negotiatedVer = "2025-03-26"
		const sessionID = "sess-accepted-202"

		var (
			mu                 sync.Mutex
			notifyProtoHeader  string
			notifySessHeader   string
			toolsProtoHeader   string
			toolsSessHeader    string
		)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			switch req.Method {
			case "initialize":
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Mcp-Session-Id", sessionID)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"protocolVersion": negotiatedVer,
						"serverInfo":      map[string]any{"name": "ok-202-srv", "version": "2.0"},
					},
				})
			case "notifications/initialized":
				mu.Lock()
				notifyProtoHeader = r.Header.Get("MCP-Protocol-Version")
				notifySessHeader = r.Header.Get("Mcp-Session-Id")
				mu.Unlock()
				w.WriteHeader(http.StatusAccepted)
			case "tools/list":
				mu.Lock()
				toolsProtoHeader = r.Header.Get("MCP-Protocol-Version")
				toolsSessHeader = r.Header.Get("Mcp-Session-Id")
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"tools": []map[string]any{{"name": "ping", "description": "health check"}},
					},
				})
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		bridge := NewMCPBridge()
		defer func() { _ = bridge.Close() }()
		bridge.SyncServers([]appcfg.MCPServerConfig{{
			ID:        "ok-202",
			Name:      "Ok202",
			Transport: "http",
			URL:       srv.URL,
		}})

		tools, statuses := bridge.DiscoverTools(ctx)
		if len(statuses) != 1 || !statuses[0].Connected || statuses[0].LastError != "" || statuses[0].ProtocolVersion != negotiatedVer {
			t.Fatalf("expected clean Connected=true status on HTTP 202, got %+v", statuses)
		}
		if len(tools) != 1 || tools[0].ToolName != "ping" {
			t.Fatalf("expected 1 discovered tool 'ping', got %+v", tools)
		}

		mu.Lock()
		defer mu.Unlock()
		if notifyProtoHeader != negotiatedVer || notifySessHeader != sessionID {
			t.Fatalf("notifications/initialized missing headers: MCP-Protocol-Version=%q Mcp-Session-Id=%q",
				notifyProtoHeader, notifySessHeader)
		}
		if toolsProtoHeader != negotiatedVer || toolsSessHeader != sessionID {
			t.Fatalf("tools/list missing headers: MCP-Protocol-Version=%q Mcp-Session-Id=%q",
				toolsProtoHeader, toolsSessHeader)
		}
	})

	t.Run("stdio_notification_write_failure_rejected", func(t *testing.T) {
		t.Parallel()
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		defer func() {
			_ = inR.Close()
			_ = outW.Close()
		}()

		client := &mcpStdioClient{
			stdin:    inW,
			stdout:   outR,
			writeSem: make(chan struct{}, 1),
			pending:  make(map[string]mcpStdioPending),
			doneCh:   make(chan struct{}),
		}
		go client.runLifecycle()

		// Fake stdio server: read initialize request, reply with valid result,
		// then immediately close inR so writing notifications/initialized fails.
		serverDone := make(chan struct{})
		go func() {
			defer close(serverDone)
			dec := json.NewDecoder(inR)
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if err := dec.Decode(&req); err != nil {
				return
			}
			// Close stdin reader BEFORE sending initialize reply so the client's
			// subsequent writeMessage("notifications/initialized") deterministically hits io.ErrClosedPipe.
			_ = inR.Close()
			resp, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-06-18",
					"serverInfo":      map[string]any{"name": "stdio-drop", "version": "1.0"},
				},
			})
			_, _ = outW.Write(append(resp, '\n'))
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_, _, err := client.ensureInitialized(ctx)
		if err == nil {
			t.Fatal("expected stdio ensureInitialized to fail when notifications/initialized write fails")
		}
		if !strings.Contains(err.Error(), "notifications/initialized") {
			t.Fatalf("expected error mentioning notifications/initialized, got %v", err)
		}

		client.initMu.Lock()
		gotInit := client.initialized
		gotProto := client.protocolVersion
		gotInfo := client.serverInfo
		client.initMu.Unlock()
		if gotInit || gotProto != "" || gotInfo != "" {
			t.Fatalf("expected stdio client uninitialized & cleared, got initialized=%v proto=%q info=%q",
				gotInit, gotProto, gotInfo)
		}
		if !client.isDead() {
			t.Fatal("expected broken stdio client to be aborted/dead after notifications/initialized write failure")
		}
		if _, callErr := client.call(ctx, "tools/list", map[string]any{}); callErr == nil {
			t.Fatal("expected subsequent stdio call to fail after failed initialization")
		}

		_ = client.close()
		<-serverDone
	})
}
