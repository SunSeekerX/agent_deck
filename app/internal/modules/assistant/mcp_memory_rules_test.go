package assistant

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	appcfg "agent_deck/internal/core/config"
)

// TestHelperMCPStdioServer is re-execed by TestMCPStdioSubprocessAndJobCleanup as a native
// cross-platform MCP stdio server supporting both NDJSON and Content-Length framing.
func TestHelperMCPStdioServer(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER") != "1" {
		return
	}

	mode := strings.ToLower(strings.TrimSpace(os.Getenv("MCP_HELPER_FRAMING")))
	emitFrame := func(v any) {
		raw, err := json.Marshal(v)
		if err != nil {
			return
		}
		if mode == "content-length" {
			_, _ = fmt.Fprintf(os.Stdout, "Content-Length: %d\r\nContent-Type: application/vscode-jsonrpc; charset=utf-8\r\n\r\n%s", len(raw), raw)
		} else {
			_, _ = os.Stdout.Write(append(raw, '\n'))
		}
	}

	// Emit harmless startup log noise on stdout to verify client skips non-JSON lines.
	if mode != "content-length" {
		_, _ = fmt.Fprintln(os.Stdout, "mcp-helper-booting...")
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64<<10), 2<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		// Notifications have no ID; do not send a response.
		if len(bytes.TrimSpace(req.ID)) == 0 {
			continue
		}

		switch req.Method {
		case "initialize":
			// Send an interleaved server notification before the actual response.
			emitFrame(map[string]any{
				"jsonrpc": "2.0",
				"method":  "notifications/message",
				"params":  map[string]any{"level": "info", "data": "ready"},
			})
			emitFrame(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2024-11-05",
					"capabilities":    map[string]any{"tools": map[string]any{}, "resources": map[string]any{}},
					"serverInfo":      map[string]any{"name": "stdio-helper", "version": "1.0"},
				},
			})
		case "tools/list":
			emitFrame(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        "echo.text",
							"description": "Echo input text back",
							"inputSchema": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"text": map[string]any{"type": "string"},
								},
								"required": []string{"text"},
							},
						},
						{
							"name":        "inspect_env",
							"description": "Report selected environment variables",
							"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
						},
						{
							"name":        "get_pid",
							"description": "Return child process PID",
							"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
						},
						{
							"name":        "fail_tool",
							"description": "Returns an MCP isError tool result",
							"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
						},
					},
				},
			})
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			switch p.Name {
			case "echo.text":
				txt, _ := p.Arguments["text"].(string)
				emitFrame(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": "echo:" + txt},
							{
								"type": "resource",
								"resource": map[string]any{
									"uri":      "mem://echo",
									"mimeType": "text/plain",
									"text":     "resource-echo:" + txt,
								},
							},
						},
					},
				})
			case "inspect_env":
				snapshot := map[string]string{
					"OPENAI_API_KEY":        os.Getenv("OPENAI_API_KEY"),
					"AWS_SECRET_ACCESS_KEY": os.Getenv("AWS_SECRET_ACCESS_KEY"),
					"ANTHROPIC_API_KEY":     os.Getenv("ANTHROPIC_API_KEY"),
					"EXPLICIT_MCP_TOKEN":    os.Getenv("EXPLICIT_MCP_TOKEN"),
					"HTTP_PROXY":            os.Getenv("HTTP_PROXY"),
				}
				enc, _ := json.Marshal(snapshot)
				emitFrame(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": string(enc)},
						},
					},
				})
			case "get_pid":
				emitFrame(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": strconv.Itoa(os.Getpid())},
						},
					},
				})
			case "fail_tool":
				emitFrame(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"isError": true,
						"content": []map[string]any{
							{"type": "text", "text": "simulated tool failure"},
						},
					},
				})
			default:
				emitFrame(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32602, "message": "unknown tool"},
				})
			}
		case "resources/list":
			emitFrame(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"resources": []map[string]any{
						{"uri": "stdio://notes/readme", "name": "Readme", "mimeType": "text/markdown"},
					},
				},
			})
		case "resources/read":
			emitFrame(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"contents": []map[string]any{
						{"uri": "stdio://notes/readme", "mimeType": "text/markdown", "text": "# Stdio Resource"},
					},
				},
			})
		default:
			emitFrame(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32601, "message": "method not found"},
			})
		}
	}
	os.Exit(0)
}

func TestMCPStreamableHTTPAndSSE(t *testing.T) {
	t.Parallel()

	var (
		mu              sync.Mutex
		seenAuthHeaders []string
		seenSessionIDs  []string
		seenProtoVers   []string
		seenInitialized bool
		toolsListCalls  atomic.Int32
	)
	const expectedSession = "sess-streamable-42"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenAuthHeaders = append(seenAuthHeaders, r.Header.Get("Authorization"))
		seenSessionIDs = append(seenSessionIDs, r.Header.Get("Mcp-Session-Id"))
		seenProtoVers = append(seenProtoVers, r.Header.Get("MCP-Protocol-Version"))
		mu.Unlock()

		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}

		switch req.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Mcp-Session-Id", expectedSession)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2024-11-05",
					"capabilities":    map[string]any{"tools": map[string]any{}, "resources": map[string]any{}},
					"serverInfo":      map[string]any{"name": "demo-http-mcp", "version": "2.0"},
				},
			})
		case "notifications/initialized":
			mu.Lock()
			seenInitialized = true
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			toolsListCalls.Add(1)
			var p struct {
				Cursor string `json:"cursor"`
			}
			_ = json.Unmarshal(req.Params, &p)
			w.Header().Set("Content-Type", "application/json")
			if p.Cursor == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"tools": []map[string]any{
							{
								"name":        "sum.numbers",
								"description": "Adds two numbers via JSON response",
								"inputSchema": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"a": map[string]any{"type": "number"},
										"b": map[string]any{"type": "number"},
									},
								},
							},
							{
								"name":        "sum/numbers", // collides with sum.numbers after sanitization
								"description": "Colliding tool name to test dedup",
							},
							{
								"name":        "stream_sse",
								"description": "Returns tool output over text/event-stream SSE",
							},
							{
								"name":        "huge_output",
								"description": "Returns >128 KiB to test output truncation",
							},
							{
								"name":        "very_long_tool_name_that_definitely_exceeds_sixty_four_characters_total_budget_xyz",
								"description": "Long tool name truncation test",
							},
						},
						"nextCursor": "page-2",
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        "page2_tool",
							"description": "Second page tool",
						},
					},
				},
			})
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			switch p.Name {
			case "sum.numbers":
				a, _ := p.Arguments["a"].(float64)
				b, _ := p.Arguments["b"].(float64)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": fmt.Sprintf("sum=%.0f", a+b)},
						},
					},
				})
			case "stream_sse":
				w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				// Emit a progress notification event first, then the actual JSON-RPC response event.
				_, _ = fmt.Fprintf(w, ": keepalive comment\n")
				_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progress\":50}}\n\n")
				respBytes, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": "sse-payload-ok"},
						},
					},
				})
				_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", respBytes)
			case "huge_output":
				w.Header().Set("Content-Type", "application/json")
				big := strings.Repeat("你", 60000) // ~180 KiB multi-byte UTF-8
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": big},
						},
					},
				})
			default:
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{{"type": "text", "text": "ok:" + p.Name}},
					},
				})
			}
		case "resources/list":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"resources": []map[string]any{
						{"uri": "docs://guide", "name": "Guide", "mimeType": "text/plain"},
					},
				},
			})
		case "resources/read":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"contents": []map[string]any{
						{"uri": "docs://guide", "mimeType": "text/plain", "text": "Hello from HTTP resource"},
					},
				},
			})
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32601, "message": "method not found"},
			})
		}
	}))
	defer srv.Close()

	// Secondary server that does NOT implement resources/list to verify graceful optionality.
	noResSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"protocolVersion": "2024-11-05"},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"tools": []any{}},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32601, "message": "method not found"},
			})
		}
	}))
	defer noResSrv.Close()

	bridge := NewMCPBridge()
	defer func() { _ = bridge.Close() }()

	bridge.SyncServers([]appcfg.MCPServerConfig{
		{
			ID:        "http-demo",
			Name:      "Demo.HTTP",
			Transport: "http",
			URL:       srv.URL,
			Headers:   map[string]string{"Authorization": "Bearer test-token-123"},
		},
		{
			ID:        "no-res",
			Name:      "NoResources",
			Transport: "sse",
			URL:       noResSrv.URL,
		},
		{
			ID:        "disabled-srv",
			Name:      "DisabledOne",
			Transport: "http",
			URL:       srv.URL,
			Disabled:  true,
		},
	})

	ctx := context.Background()
	tools, statuses := bridge.DiscoverTools(ctx)
	if len(statuses) != 2 {
		t.Fatalf("expected 2 active server statuses (disabled skipped), got %d", len(statuses))
	}
	if !statuses[0].Connected || statuses[0].ToolCount != 6 || statuses[0].LastError != "" {
		t.Fatalf("unexpected primary HTTP server status: %+v", statuses[0])
	}
	if len(tools) != 6 {
		t.Fatalf("expected 6 paginated tools, got %d", len(tools))
	}

	// Verify ToolDefs naming regex ^[a-zA-Z0-9_-]{1,64}$ and zero duplicates.
	nameRe := regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	defs := bridge.ToolDefs(ctx)
	if len(defs) != 6 {
		t.Fatalf("expected 6 ir.ToolDefs, got %d", len(defs))
	}
	seenDefNames := make(map[string]bool, len(defs))
	for _, d := range defs {
		if !nameRe.MatchString(d.Name) {
			t.Fatalf("invalid sanitized tool name %q", d.Name)
		}
		if seenDefNames[d.Name] {
			t.Fatalf("duplicate sanitized tool name %q", d.Name)
		}
		seenDefNames[d.Name] = true
		if d.InputSchema == nil || d.InputSchema["type"] != "object" {
			t.Fatalf("expected normalized object InputSchema for %s, got %#v", d.Name, d.InputSchema)
		}
	}

	// Verify 2-minute TTL cache prevented a second tools/list round trip during ToolDefs.
	if got := toolsListCalls.Load(); got != 2 { // 2 pages on initial discovery only
		t.Fatalf("expected exactly 2 paginated tools/list calls with TTL cache, got %d", got)
	}

	// Call JSON-response tool and its sanitized-collision sibling.
	sumOut, err := bridge.CallTool(ctx, "mcp__Demo_HTTP__sum_numbers", map[string]any{"a": 19, "b": 23})
	if err != nil {
		t.Fatalf("CallTool sum_numbers failed: %v", err)
	}
	if sumOut != "sum=42" {
		t.Fatalf("expected sum=42, got %q", sumOut)
	}
	dupOut, err := bridge.CallTool(ctx, "mcp__Demo_HTTP__sum_numbers_2", nil)
	if err != nil {
		t.Fatalf("CallTool colliding dedup tool failed: %v", err)
	}
	if dupOut != "ok:sum/numbers" {
		t.Fatalf("expected ok:sum/numbers, got %q", dupOut)
	}

	// Call SSE-response tool.
	sseOut, err := bridge.CallTool(ctx, "mcp__Demo_HTTP__stream_sse", nil)
	if err != nil {
		t.Fatalf("CallTool stream_sse failed: %v", err)
	}
	if sseOut != "sse-payload-ok" {
		t.Fatalf("expected sse-payload-ok, got %q", sseOut)
	}

	// Call huge_output tool and verify 128 KiB valid UTF-8 cap.
	hugeOut, err := bridge.CallTool(ctx, "mcp__Demo_HTTP__huge_output", nil)
	if err != nil {
		t.Fatalf("CallTool huge_output failed: %v", err)
	}
	if len(hugeOut) > mcpMaxToolOutputBytes {
		t.Fatalf("expected huge output capped <= %d bytes, got %d", mcpMaxToolOutputBytes, len(hugeOut))
	}
	if !utf8.ValidString(hugeOut) {
		t.Fatalf("truncated huge output is not valid UTF-8")
	}
	if !strings.Contains(hugeOut, "truncated at 128 KiB") {
		t.Fatalf("expected truncation notice in huge output")
	}

	// Verify resources/list gracefully skips servers returning -32601 and returns supported resources.
	resources, err := bridge.ListResources(ctx, "")
	if err != nil {
		t.Fatalf("ListResources failed: %v", err)
	}
	if len(resources) != 1 || resources[0].URI != "docs://guide" {
		t.Fatalf("unexpected resources: %+v", resources)
	}
	resText, err := bridge.ReadResource(ctx, "http-demo", "docs://guide")
	if err != nil {
		t.Fatalf("ReadResource failed: %v", err)
	}
	if !strings.Contains(resText, "Hello from HTTP resource") {
		t.Fatalf("unexpected resource body: %q", resText)
	}

	// Verify Authorization header, notifications/initialized, and Mcp-Session-Id propagation.
	mu.Lock()
	defer mu.Unlock()
	if !seenInitialized {
		t.Fatalf("expected notifications/initialized to be sent")
	}
	for i, auth := range seenAuthHeaders {
		if auth != "Bearer test-token-123" {
			t.Fatalf("request %d missing custom Authorization header: %q", i, auth)
		}
	}
	if len(seenSessionIDs) < 3 {
		t.Fatalf("expected >= 3 HTTP requests, got %d", len(seenSessionIDs))
	}
	for i := 1; i < len(seenSessionIDs); i++ {
		if seenSessionIDs[i] != expectedSession {
			t.Fatalf("request %d did not carry Mcp-Session-Id %q, got %q", i, expectedSession, seenSessionIDs[i])
		}
		if seenProtoVers[i] != "2024-11-05" {
			t.Fatalf("request %d did not carry negotiated MCP-Protocol-Version 2024-11-05, got %q", i, seenProtoVers[i])
		}
	}
}

func TestMCPHTTPURLSecurityValidation(t *testing.T) {
	t.Parallel()

	allowed := []struct {
		raw      string
		loopback bool
	}{
		{"http://localhost:8080/mcp", true},
		{"http://127.0.0.1:9000/rpc", true},
		{"http://[::1]:3000/mcp", true},
		{"https://127.0.0.1:8443/mcp", true},
		{"https://mcp.example.com/v1/rpc", false},
	}
	for _, tc := range allowed {
		_, isLB, err := validateMCPServerURL(tc.raw)
		if err != nil {
			t.Errorf("expected URL %q to be allowed, got error: %v", tc.raw, err)
		}
		if isLB != tc.loopback {
			t.Errorf("URL %q loopback=%v, want %v", tc.raw, isLB, tc.loopback)
		}
	}

	blocked := []string{
		"",
		"http://mcp.example.com/rpc",       // remote plain HTTP disallowed
		"https://192.168.1.50/mcp",         // RFC1918 private disallowed
		"http://169.254.169.254/metadata",  // link-local metadata disallowed
		"https://user:pass@example.com/mc", // credentials in URL disallowed
		"file:///etc/passwd",               // non-HTTP scheme disallowed
	}
	for _, raw := range blocked {
		if _, _, err := validateMCPServerURL(raw); err == nil {
			t.Errorf("expected URL %q to be rejected", raw)
		}
	}
}

func TestMCPStdioSubprocessAndJobCleanup(t *testing.T) {
	// Not t.Parallel because we use t.Setenv to verify secret env stripping.
	t.Setenv("OPENAI_API_KEY", "sk-parent-secret-never-leak")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-parent-secret-never-leak")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-parent-secret-never-leak")
	t.Setenv("HTTP_PROXY", "http://alice:supersecret@proxy.local:8080")

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	for _, framing := range []string{"ndjson", "content-length"} {
		t.Run("framing_"+framing, func(t *testing.T) {
			bridge := NewMCPBridge()
			defer func() { _ = bridge.Close() }()

			bridge.SyncServers([]appcfg.MCPServerConfig{
				{
					ID:        "stdio-test",
					Name:      "Local Stdio",
					Transport: "stdio",
					Command:   exe,
					Args:      []string{"-test.run=^TestHelperMCPStdioServer$"},
					Env: map[string]string{
						"GO_WANT_MCP_HELPER": "1",
						"MCP_HELPER_FRAMING": framing,
						"EXPLICIT_MCP_TOKEN": "explicit-ok-99",
					},
				},
			})

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()

			tools, statuses := bridge.DiscoverTools(ctx)
			if len(statuses) != 1 || !statuses[0].Connected || statuses[0].ToolCount != 4 {
				t.Fatalf("unexpected stdio status (%s): %+v", framing, statuses)
			}
			if len(tools) != 4 {
				t.Fatalf("expected 4 stdio tools, got %d", len(tools))
			}

			// Verify MCP isError tool result returns both text and error.
			failOut, failErr := bridge.CallTool(ctx, "mcp__Local_Stdio__fail_tool", nil)
			if failErr == nil || !strings.Contains(failOut, "simulated tool failure") {
				t.Fatalf("expected error + message from isError tool, got out=%q err=%v", failOut, failErr)
			}

			// Call echo.text (checks text + resource content blocks).
			echoOut, err := bridge.CallTool(ctx, "mcp__Local_Stdio__echo_text", map[string]any{"text": "hello-" + framing})
			if err != nil {
				t.Fatalf("CallTool echo_text failed: %v", err)
			}
			if !strings.Contains(echoOut, "echo:hello-"+framing) || !strings.Contains(echoOut, "resource-echo:hello-"+framing) {
				t.Fatalf("unexpected echo output: %q", echoOut)
			}

			// Verify filtered environment stripped host secrets and kept explicit cfg.Env.
			envOut, err := bridge.CallTool(ctx, "mcp__Local_Stdio__inspect_env", nil)
			if err != nil {
				t.Fatalf("CallTool inspect_env failed: %v", err)
			}
			var gotEnv map[string]string
			if err := json.Unmarshal([]byte(envOut), &gotEnv); err != nil {
				t.Fatalf("unmarshal inspect_env: %v (raw=%q)", err, envOut)
			}
			if gotEnv["OPENAI_API_KEY"] != "" || gotEnv["AWS_SECRET_ACCESS_KEY"] != "" || gotEnv["ANTHROPIC_API_KEY"] != "" {
				t.Fatalf("host secret leaked into stdio child env: %+v", gotEnv)
			}
			if gotEnv["HTTP_PROXY"] != "" {
				t.Fatalf("credential-bearing HTTP_PROXY leaked into stdio child env: %q", gotEnv["HTTP_PROXY"])
			}
			if gotEnv["EXPLICIT_MCP_TOKEN"] != "explicit-ok-99" {
				t.Fatalf("explicit cfg.Env missing from stdio child: %+v", gotEnv)
			}

			// Verify optional resources/list & resources/read over stdio.
			resList, err := bridge.ListResources(ctx, "stdio-test")
			if err != nil || len(resList) != 1 || resList[0].URI != "stdio://notes/readme" {
				t.Fatalf("unexpected stdio resources: list=%+v err=%v", resList, err)
			}
			resBody, err := bridge.ReadResource(ctx, "stdio-test", "stdio://notes/readme")
			if err != nil || !strings.Contains(resBody, "# Stdio Resource") {
				t.Fatalf("unexpected stdio resource body: %q err=%v", resBody, err)
			}

			// Capture child PID, call Close(), and assert process terminated cleanly via Job Object / PGID.
			pidText, err := bridge.CallTool(ctx, "mcp__Local_Stdio__get_pid", nil)
			if err != nil {
				t.Fatalf("CallTool get_pid failed: %v", err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(pidText))
			if err != nil || pid <= 0 {
				t.Fatalf("invalid child PID %q: %v", pidText, err)
			}

			if err := bridge.Close(); err != nil {
				t.Fatalf("bridge.Close failed: %v", err)
			}

			deadline := time.Now().Add(3 * time.Second)
			for mcpProcessAlive(pid) && time.Now().Before(deadline) {
				time.Sleep(30 * time.Millisecond)
			}
			if mcpProcessAlive(pid) {
				t.Fatalf("stdio child PID %d is still alive after bridge.Close()", pid)
			}

			snap := bridge.StatusSnapshot()
			if len(snap) != 1 || snap[0].Connected {
				t.Fatalf("expected disconnected status snapshot after Close, got %+v", snap)
			}

			// Re-sync and verify removing the server via SyncServers(nil) also reaps the child PID cleanly.
			bridge.SyncServers([]appcfg.MCPServerConfig{
				{
					ID:        "stdio-remove-test",
					Name:      "Local Stdio Remove",
					Transport: "stdio",
					Command:   exe,
					Args:      []string{"-test.run=^TestHelperMCPStdioServer$"},
					Env: map[string]string{
						"GO_WANT_MCP_HELPER": "1",
						"MCP_HELPER_FRAMING": framing,
					},
				},
			})
			bridge.DiscoverTools(ctx)
			pidText2, err := bridge.CallTool(ctx, "mcp__Local_Stdio_Remove__get_pid", nil)
			if err != nil {
				t.Fatalf("CallTool get_pid (re-sync) failed: %v", err)
			}
			pid2, err := strconv.Atoi(strings.TrimSpace(pidText2))
			if err != nil || pid2 <= 0 {
				t.Fatalf("invalid second child PID %q: %v", pidText2, err)
			}
			bridge.SyncServers(nil)
			deadline2 := time.Now().Add(3 * time.Second)
			for mcpProcessAlive(pid2) && time.Now().Before(deadline2) {
				time.Sleep(30 * time.Millisecond)
			}
			if mcpProcessAlive(pid2) {
				t.Fatalf("stdio child PID %d survived SyncServers(nil)", pid2)
			}
		})
	}
}

func TestProjectInstructionsCascadingDedupAndCap(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	userHome := filepath.Join(tmp, "home")
	repoRoot := filepath.Join(tmp, "repo")
	midDir := filepath.Join(repoRoot, "pkg")
	leafDir := filepath.Join(midDir, "sub")

	for _, dir := range []string{
		filepath.Join(userHome, ".agent_deck"),
		filepath.Join(userHome, ".claude"),
		filepath.Join(repoRoot, ".git"),
		leafDir,
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	write := func(p, content string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	write(filepath.Join(userHome, ".agent_deck", "AGENTS.md"), "USER_GLOBAL_RULE")
	write(filepath.Join(userHome, ".claude", "CLAUDE.md"), "USER_CLAUDE_RULE")
	write(filepath.Join(repoRoot, "AGENTS.md"), "REPO_ROOT_SHARED_RULE")
	// Identical content to repoRoot/AGENTS.md — must be deduplicated via SHA-256!
	write(filepath.Join(repoRoot, "CLAUDE.md"), "REPO_ROOT_SHARED_RULE\r\n")
	write(filepath.Join(repoRoot, "AGENTS.local.md"), "REPO_LOCAL_RULE")
	write(filepath.Join(midDir, "AGENTS.md"), "ANCESTOR_PKG_RULE")
	write(filepath.Join(leafDir, "CLAUDE.md"), "WORKSPACE_LEAF_RULE")
	write(filepath.Join(leafDir, "CLAUDE.local.md"), "WORKSPACE_LOCAL_RULE")

	got := LoadProjectInstructions(leafDir, userHome)
	if len(got.Sources) != 7 {
		t.Fatalf("expected 7 deduplicated rule sources (1 dup skipped), got %d: %+v", len(got.Sources), got.Sources)
	}

	expectedOrder := []string{
		"USER_GLOBAL_RULE",
		"USER_CLAUDE_RULE",
		"REPO_ROOT_SHARED_RULE",
		"REPO_LOCAL_RULE",
		"ANCESTOR_PKG_RULE",
		"WORKSPACE_LEAF_RULE",
		"WORKSPACE_LOCAL_RULE",
	}
	prevIdx := -1
	for _, marker := range expectedOrder {
		idx := strings.Index(got.Combined, marker)
		if idx < 0 {
			t.Fatalf("missing expected marker %q in Combined", marker)
		}
		if idx <= prevIdx {
			t.Fatalf("marker %q appeared out of cascading order (idx=%d <= prev=%d)", marker, idx, prevIdx)
		}
		prevIdx = idx
	}
	if strings.Count(got.Combined, "REPO_ROOT_SHARED_RULE") != 1 {
		t.Fatalf("identical CLAUDE.md content was not deduplicated")
	}
	if got.Sources[0].Scope != "user" || got.Sources[2].Scope != "repo_root" || got.Sources[4].Scope != "ancestor" || got.Sources[5].Scope != "workspace" {
		t.Fatalf("unexpected source scopes: %+v", got.Sources)
	}

	// Test 64 KiB cap with multi-byte UTF-8 CJK characters.
	bigDir := filepath.Join(tmp, "big_repo")
	if err := os.MkdirAll(filepath.Join(bigDir, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir big_repo: %v", err)
	}
	write(filepath.Join(bigDir, "AGENTS.md"), strings.Repeat("规", 15000)) // ~45 KiB
	write(filepath.Join(bigDir, "CLAUDE.md"), strings.Repeat("则", 15000)) // ~45 KiB

	capped := LoadProjectInstructions(bigDir, "")
	if len(capped.Combined) > maxProjectInstructionsBytes {
		t.Fatalf("expected Combined <= %d bytes, got %d", maxProjectInstructionsBytes, len(capped.Combined))
	}
	if !utf8.ValidString(capped.Combined) {
		t.Fatalf("truncated project instructions are not valid UTF-8")
	}
	if !strings.Contains(capped.Combined, "truncated to 64 KiB budget") {
		t.Fatalf("expected 64 KiB truncation notice in Combined")
	}

	// Test git worktree where .git is a regular file instead of a directory.
	wtRoot := filepath.Join(tmp, "worktree_repo")
	wtSub := filepath.Join(wtRoot, "cmd")
	if err := os.MkdirAll(wtSub, 0o755); err != nil {
		t.Fatalf("mkdir worktree: %v", err)
	}
	write(filepath.Join(wtRoot, ".git"), "gitdir: ../.git/worktrees/wt1\n")
	write(filepath.Join(wtRoot, "AGENTS.md"), "WORKTREE_ROOT_RULE")
	write(filepath.Join(wtSub, "CLAUDE.md"), "WORKTREE_SUB_RULE")
	wtGot := LoadProjectInstructions(wtSub, "")
	if len(wtGot.Sources) != 2 || wtGot.Sources[0].Scope != "repo_root" || wtGot.Sources[1].Scope != "workspace" {
		t.Fatalf("unexpected worktree rule sources: %+v", wtGot.Sources)
	}

	// Test standalone non-git directory (must not walk into parent tmp directories).
	nonGitDir := filepath.Join(tmp, "standalone")
	if err := os.MkdirAll(nonGitDir, 0o755); err != nil {
		t.Fatalf("mkdir standalone: %v", err)
	}
	write(filepath.Join(tmp, "AGENTS.md"), "PARENT_OUTSIDE_GIT_SHOULD_NOT_LOAD")
	write(filepath.Join(nonGitDir, "AGENTS.md"), "STANDALONE_RULE")
	nonGitGot := LoadProjectInstructions(nonGitDir, "")
	if len(nonGitGot.Sources) != 1 || !strings.Contains(nonGitGot.Combined, "STANDALONE_RULE") || strings.Contains(nonGitGot.Combined, "PARENT_OUTSIDE_GIT_SHOULD_NOT_LOAD") {
		t.Fatalf("unexpected non-git instructions: %+v", nonGitGot)
	}
}

func TestDiscoverSkillsAndLoadBody(t *testing.T) {
	t.Parallel()

	// NormalizeSkillSlug cases.
	slugCases := map[string]string{
		"Code Review":        "code-review",
		"run_workflow":       "run_workflow",
		"My.Skill/v2!!":      "my-skill-v2",
		"  ---foo___bar--- ": "foo_bar",
		"!!!":                "",
	}
	slugRe := regexp.MustCompile(`^[a-z0-9_-]+$`)
	for raw, want := range slugCases {
		got := NormalizeSkillSlug(raw)
		if got != want {
			t.Errorf("NormalizeSkillSlug(%q) = %q, want %q", raw, got, want)
		}
		if got != "" && !slugRe.MatchString(got) {
			t.Errorf("NormalizeSkillSlug(%q) = %q fails regex", raw, got)
		}
	}

	workDir := t.TempDir()
	writeSkill := func(rootRel, dirName, content string) string {
		t.Helper()
		dir := filepath.Join(workDir, rootRel, dirName)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		p := filepath.Join(dir, "SKILL.md")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
		return p
	}

	agentsSkillPath := writeSkill(filepath.Join(".agents", "skills"), "code-review", `---
name: Code Review
description: Project-level code review checklist
---
# Code Review Instructions
SECRET_BODY_SHOULD_NOT_BE_IN_CATALOG
`)
	// Unquoted colon in hand-written YAML description tests fallback parser.
	writeSkill(filepath.Join(".claude", "skills"), "deploy_prod", `---
name: deploy_prod
description: Deploy safely: verify build and rollback plan
---
# Deploy Prod
Step 1: run checks.
`)

	hostSkills := []SkillRef{
		{
			Slug:        "code-review",
			Name:        "Host Code Review",
			Description: "Global host description that must be overridden by project skill",
			Source:      "host",
			Content:     "global body",
		},
		{
			Slug:        "alpha-helper",
			Name:        "Alpha Helper",
			Description: "Global helper skill",
			Source:      "host",
			Content:     "inline alpha body",
		},
	}

	skills := DiscoverSkills(workDir, hostSkills)
	if len(skills) != 3 {
		t.Fatalf("expected 3 merged skills, got %d: %+v", len(skills), skills)
	}
	// Deterministic ascending slug order: alpha-helper, code-review, deploy_prod.
	if skills[0].Slug != "alpha-helper" || skills[1].Slug != "code-review" || skills[2].Slug != "deploy_prod" {
		t.Fatalf("unexpected sorted skill slugs: %+v", skills)
	}
	if skills[1].Source != "project:.agents" || skills[1].FilePath != agentsSkillPath || skills[1].Description != "Project-level code review checklist" {
		t.Fatalf("expected project skill to override host skill, got %+v", skills[1])
	}
	if !strings.Contains(skills[2].Description, "Deploy safely") {
		t.Fatalf("fallback frontmatter parser missed description: %+v", skills[2])
	}

	catalog := BuildSkillsCatalogPrompt(skills)
	if !strings.Contains(catalog, "<available_skills>") || !strings.Contains(catalog, "- code-review: Project-level code review checklist") {
		t.Fatalf("unexpected catalog prompt:\n%s", catalog)
	}
	if strings.Contains(catalog, "SECRET_BODY_SHOULD_NOT_BE_IN_CATALOG") {
		t.Fatalf("catalog prompt must not dump full SKILL.md body")
	}

	// Load inline host skill body.
	inlineBody, err := LoadSkillBody(skills[0])
	if err != nil || inlineBody != "inline alpha body" {
		t.Fatalf("LoadSkillBody inline failed: body=%q err=%v", inlineBody, err)
	}
	// Load disk skill body.
	diskBody, err := LoadSkillBody(skills[1])
	if err != nil || !strings.Contains(diskBody, "SECRET_BODY_SHOULD_NOT_BE_IN_CATALOG") {
		t.Fatalf("LoadSkillBody disk failed: body=%q err=%v", diskBody, err)
	}

	// Verify 48 KiB UTF-8 truncation cap on oversized SKILL.md.
	hugePath := writeSkill(filepath.Join(".agents", "skills"), "huge-skill", strings.Repeat("技", 25000)) // ~75 KiB
	hugeBody, err := LoadSkillBody(SkillRef{Slug: "huge-skill", FilePath: hugePath})
	if err != nil {
		t.Fatalf("LoadSkillBody huge failed: %v", err)
	}
	if len(hugeBody) > maxSkillBodyBytes {
		t.Fatalf("expected skill body <= %d bytes, got %d", maxSkillBodyBytes, len(hugeBody))
	}
	if !utf8.ValidString(hugeBody) || !strings.Contains(hugeBody, "truncated at 48 KiB") {
		t.Fatalf("oversized skill body did not truncate cleanly as valid UTF-8")
	}
}

func TestMemoryGlobalProjectReadWriteSearch(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	workDirA := filepath.Join(t.TempDir(), "Project_Alpha")
	workDirB := filepath.Join(t.TempDir(), "Project_Beta")

	globalPath := MemoryPath(dataDir, workDirA, MemoryGlobal)
	projPathA := MemoryPath(dataDir, workDirA, MemoryProject)
	projPathB := MemoryPath(dataDir, workDirB, MemoryProject)

	if filepath.Base(globalPath) != "global_memory.md" {
		t.Fatalf("unexpected global memory path: %s", globalPath)
	}
	if projPathA == "" || projPathA == projPathB {
		t.Fatalf("project memory paths must be non-empty and distinct: A=%q B=%q", projPathA, projPathB)
	}
	if base := strings.TrimSuffix(filepath.Base(projPathA), ".md"); len(base) != 16 {
		t.Fatalf("expected 16-hex project hash filename, got %q", filepath.Base(projPathA))
	}
	// Case and trailing-slash invariance for same project directory.
	if got := MemoryPath(dataDir, strings.ToUpper(workDirA)+string(filepath.Separator), MemoryProject); got != projPathA {
		t.Fatalf("expected case/slash invariant project path %q, got %q", projPathA, got)
	}

	// Missing files return empty content with nil error.
	emptyText, gotPath, err := ReadMemory(dataDir, workDirA, MemoryGlobal)
	if err != nil || emptyText != "" || gotPath != globalPath {
		t.Fatalf("ReadMemory missing failed: text=%q path=%q err=%v", emptyText, gotPath, err)
	}

	// Append + Replace persistence on Global and Project scopes.
	if _, err := WriteMemory(dataDir, workDirA, MemoryGlobal, "append", "- User prefers concise Go code."); err != nil {
		t.Fatalf("WriteMemory global append 1: %v", err)
	}
	if _, err := WriteMemory(dataDir, workDirA, MemoryGlobal, "append", "- Always run go test -race on Windows."); err != nil {
		t.Fatalf("WriteMemory global append 2: %v", err)
	}
	if _, err := WriteMemory(dataDir, workDirA, MemoryProject, "replace", "# Project Alpha\n- Gateway runs on port 18888."); err != nil {
		t.Fatalf("WriteMemory project replace: %v", err)
	}
	if _, err := WriteMemory(dataDir, workDirB, MemoryProject, "replace", "# Project Beta\n- Isolated beta secret note."); err != nil {
		t.Fatalf("WriteMemory project B replace: %v", err)
	}

	gContent, _, err := ReadMemory(dataDir, workDirA, MemoryGlobal)
	if err != nil || !strings.Contains(gContent, "concise Go code") || !strings.Contains(gContent, "go test -race") {
		t.Fatalf("unexpected global memory content: %q (err=%v)", gContent, err)
	}
	pContent, _, err := ReadMemory(dataDir, workDirA, MemoryProject)
	if err != nil || !strings.Contains(pContent, "port 18888") {
		t.Fatalf("unexpected project memory content: %q (err=%v)", pContent, err)
	}

	// LoadMemoryPrompt returns both global and project A (never leaking project B).
	prompt, files := LoadMemoryPrompt(dataDir, workDirA)
	if len(files) != 2 {
		t.Fatalf("expected 2 loaded memory files, got %d: %v", len(files), files)
	}
	if !strings.Contains(prompt, "<persistent_memory>") || !strings.Contains(prompt, "## Global Memory") || !strings.Contains(prompt, "## Project Memory") {
		t.Fatalf("unexpected LoadMemoryPrompt formatting:\n%s", prompt)
	}
	if strings.Contains(prompt, "Isolated beta secret note") {
		t.Fatalf("project B memory leaked into project A prompt")
	}

	// SearchMemory case-insensitive across global + project A.
	hits, err := SearchMemory(dataDir, workDirA, "GO")
	if err != nil {
		t.Fatalf("SearchMemory failed: %v", err)
	}
	if !strings.Contains(hits, "[global]") || !strings.Contains(hits, "concise Go code") || !strings.Contains(hits, "go test -race") {
		t.Fatalf("unexpected SearchMemory hits for GO:\n%s", hits)
	}
	portHits, err := SearchMemory(dataDir, workDirA, "PORT 18888")
	if err != nil || !strings.Contains(portHits, "[project]") || !strings.Contains(portHits, "18888") {
		t.Fatalf("unexpected SearchMemory hits for PORT 18888: %q (err=%v)", portHits, err)
	}
	noHits, err := SearchMemory(dataDir, workDirA, "nonexistent-needle-xyz")
	if err != nil || noHits != "" {
		t.Fatalf("expected empty search hits, got %q (err=%v)", noHits, err)
	}

	// Validation: invalid UTF-8, NUL byte, invalid mode, and >32 KiB cap.
	if _, err := WriteMemory(dataDir, workDirA, MemoryGlobal, "replace", string([]byte{0xff, 0xfe})); !errors.Is(err, ErrInput) {
		t.Fatalf("expected ErrInput for invalid UTF-8, got %v", err)
	}
	if _, err := WriteMemory(dataDir, workDirA, MemoryGlobal, "replace", "abc\x00def"); !errors.Is(err, ErrInput) {
		t.Fatalf("expected ErrInput for NUL byte, got %v", err)
	}
	if _, err := WriteMemory(dataDir, workDirA, MemoryGlobal, "overwrite", "bad mode"); !errors.Is(err, ErrInput) {
		t.Fatalf("expected ErrInput for invalid mode, got %v", err)
	}
	if _, err := WriteMemory(dataDir, workDirA, MemoryGlobal, "replace", strings.Repeat("x", maxMemoryFileBytes+10)); !errors.Is(err, ErrLimit) {
		t.Fatalf("expected ErrLimit for >32 KiB memory write, got %v", err)
	}

	// Verify 16 KiB per-scope cap in LoadMemoryPrompt when a 24 KiB memory file exists.
	largeNote := strings.Repeat("记", 8000) // ~24 KiB (< 32 KiB file cap, > 16 KiB prompt cap)
	if _, err := WriteMemory(dataDir, workDirA, MemoryProject, "replace", largeNote); err != nil {
		t.Fatalf("WriteMemory 24 KiB project note failed: %v", err)
	}
	cappedPrompt, _ := LoadMemoryPrompt(dataDir, workDirA)
	if !utf8.ValidString(cappedPrompt) || !strings.Contains(cappedPrompt, "truncated at 16 KiB") {
		t.Fatalf("expected valid UTF-8 16 KiB prompt truncation for large memory section")
	}

	// Verify concurrent WriteMemory appends are race-free and lose zero entries.
	concDir := t.TempDir()
	var wg sync.WaitGroup
	const workers = 8
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		idx := i
		go func() {
			defer wg.Done()
			if _, err := WriteMemory(concDir, workDirA, MemoryGlobal, "append", fmt.Sprintf("- concurrent-note-%d", idx)); err != nil {
				t.Errorf("concurrent WriteMemory %d failed: %v", idx, err)
			}
		}()
	}
	wg.Wait()
	concContent, _, err := ReadMemory(concDir, workDirA, MemoryGlobal)
	if err != nil {
		t.Fatalf("ReadMemory after concurrent appends: %v", err)
	}
	for i := 0; i < workers; i++ {
		needle := fmt.Sprintf("concurrent-note-%d", i)
		if !strings.Contains(concContent, needle) {
			t.Fatalf("missing %q after concurrent WriteMemory appends", needle)
		}
	}
}
