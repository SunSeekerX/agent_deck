package syncmgr

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/secguard"
	"gopkg.in/yaml.v3"
)

// HighContextTokensThreshold 单个 MCP 工具清单估算上下文占用超过该阈值时触发高占告警
const HighContextTokensThreshold = 2000

const (
	defaultMCPAuditTimeout = 5 * time.Second
	maxMCPAuditRespBytes   = 2 << 20 // 2 MiB
	maxMCPToolsListPages   = 32
	maxMCPToolsTotal       = 2000
	mcpProtocolVersion     = "2024-11-05"
)

// MCPToolDigest captures a normalized per-tool signature for Rug Pull diff comparison.
type MCPToolDigest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	SchemaHash  string `json:"schemaHash,omitempty"`
}

// MCPAuditResult 描述单个 MCP 服务器的连通性探测、工具清单、上下文 Token 估算与安全体检结果
type MCPAuditResult struct {
	ServerID               string                   `json:"serverId"`
	ServerName             string                   `json:"serverName"`
	Transport              string                   `json:"transport"`
	Reachable              bool                     `json:"reachable"`
	LatencyMs              int64                    `json:"latencyMs"`
	ToolCount              int                      `json:"toolCount"`
	ToolNames              []string                 `json:"toolNames,omitempty"`
	EstimatedContextTokens int                      `json:"estimatedContextTokens"`
	HighContextWarning     bool                     `json:"highContextWarning"`
	UnpinnedPackageRisk    bool                     `json:"unpinnedPackageRisk,omitempty"`
	ToolFingerprint        string                   `json:"toolFingerprint,omitempty"`
	ToolDigests            map[string]MCPToolDigest `json:"toolDigests,omitempty"`
	SecurityFindings       []secguard.Finding       `json:"securityFindings,omitempty"`
	RugPullDetected        bool                     `json:"rugPullDetected,omitempty"`
	RugPullDiff            []string                 `json:"rugPullDiff,omitempty"`
	ProtocolVersion        string                   `json:"protocolVersion,omitempty"`
	ServerInfo             string                   `json:"serverInfo,omitempty"`
	Error                  string                   `json:"error,omitempty"`
	CheckedAt              time.Time                `json:"checkedAt"`
}

type jsonRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type mcpInitResult struct {
	ProtocolVersion string `json:"protocolVersion"`
	ServerInfo      struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"serverInfo"`
}

type mcpToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

type mcpToolsListResult struct {
	Tools      []mcpToolDefinition `json:"tools"`
	NextCursor string              `json:"nextCursor,omitempty"`
}

// AuditMCPServer 对单个 MCP 服务器执行有界超时的连通性与工具上下文 Token 占用体检。
// 支持 http / sse 与 stdio（Windows 下隐藏控制台窗口并在探测完成后强制清理子进程）。
func AuditMCPServer(ctx context.Context, srv appcfg.MCPServerConfig) MCPAuditResult {
	if ctx == nil {
		ctx = context.Background()
	}
	resolved := ResolveMCPServerSecrets(srv)
	transport := effectiveTransport(resolved)
	serverID := mcpServerKey(resolved)
	serverName := strings.TrimSpace(resolved.Name)
	if serverName == "" {
		serverName = serverID
	}

	res := MCPAuditResult{
		ServerID:            serverID,
		ServerName:          serverName,
		Transport:           transport,
		UnpinnedPackageRisk: transport == "stdio" && secguard.IsUnpinnedPackageCommand(resolved.Command, resolved.Args),
		CheckedAt:           time.Now().UTC(),
	}
	if res.UnpinnedPackageRisk {
		res.SecurityFindings = append(res.SecurityFindings, secguard.Finding{
			Code:     "unpinned_mcp_package",
			Severity: secguard.SeverityMedium,
			Source:   serverName,
			Detail:   "Stdio MCP command executes an unpinned npx/uvx package (vulnerable to supply-chain rug pulls)",
		})
	}

	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		ctx, cancel = context.WithTimeout(ctx, defaultMCPAuditTimeout)
		defer cancel()
	}

	start := time.Now()
	switch transport {
	case "http", "sse":
		auditHTTPMCPServer(ctx, resolved, &res)
	case "stdio":
		auditStdioMCPServer(ctx, resolved, &res)
	default:
		res.Error = i18n.FormatError(i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil))
	}
	res.LatencyMs = time.Since(start).Milliseconds()
	if res.LatencyMs < 1 && res.Reachable {
		res.LatencyMs = 1
	}
	res.HighContextWarning = res.EstimatedContextTokens > HighContextTokensThreshold
	return res
}

// AuditAllMCPServers 以有界并发对一组 MCP 服务器批量执行体检并返回按 ServerID 索引的结果映射。
func AuditAllMCPServers(ctx context.Context, servers []appcfg.MCPServerConfig) map[string]MCPAuditResult {
	if ctx == nil {
		ctx = context.Background()
	}
	out := make(map[string]MCPAuditResult, len(servers))
	if len(servers) == 0 {
		return out
	}

	const maxWorkers = 4
	sem := make(chan struct{}, maxWorkers)
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, srv := range servers {
		s := srv
		key := mcpServerKey(s)
		if key == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			perCtx, cancel := context.WithTimeout(ctx, defaultMCPAuditTimeout)
			defer cancel()
			r := AuditMCPServer(perCtx, s)
			mu.Lock()
			out[key] = r
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

func auditHTTPMCPServer(ctx context.Context, srv appcfg.MCPServerConfig, res *MCPAuditResult) {
	rawURL := strings.TrimSpace(srv.URL)
	if rawURL == "" {
		res.Error = i18n.FormatError(i18n.NewError("t_err_sync_mcp_missing_url", "{transport} MCP server is missing url field", i18n.Args{"transport": res.Transport}, nil))
		return
	}
	parsedURL, err := url.Parse(rawURL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
		res.Error = i18n.FormatError(i18n.NewError("t_err_sync_p2_mcp_audit_invalid_url", "Invalid MCP endpoint URL: {url}", i18n.Args{"url": rawURL}, err))
		return
	}

	client := &http.Client{}
	initReq := jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "initialize",
		Params: map[string]any{
			"protocolVersion": mcpProtocolVersion,
			"capabilities":    map[string]any{},
			"clientInfo": map[string]any{
				"name":    "AgentDeck",
				"version": "1.0",
			},
		},
	}

	initResp, statusCode, sessionID, postErr := sendHTTPJSONRPC(ctx, client, rawURL, srv.Headers, "", initReq)
	if postErr != nil {
		// 兼容旧式 SSE-first MCP 端点：POST 返回 404/405/406/501 时回退到 GET text/event-stream 探测
		if res.Transport == "sse" && (statusCode == http.StatusMethodNotAllowed || statusCode == http.StatusNotFound || statusCode == http.StatusNotAcceptable || statusCode == http.StatusNotImplemented) {
			auditLegacySSEFallback(ctx, client, rawURL, srv.Headers, res)
			return
		}
		res.Error = postErr.Error()
		return
	}

	res.Reachable = true
	if initResp != nil {
		applyInitMetadata(initResp, res)
	}

	// 发送 notifications/initialized（尽力而为，不阻断后续 tools/list）
	_ = sendHTTPNotification(ctx, client, rawURL, srv.Headers, sessionID, jsonRPCRequest{
		JSONRPC: "2.0",
		Method:  "notifications/initialized",
		Params:  map[string]any{},
	})

	allTools, truncatedPages, toolsErr := fetchAllHTTPTools(ctx, client, rawURL, srv.Headers, sessionID)
	if toolsErr != nil {
		// 服务器已完成 initialize 握手但未开放 tools/list 时仍保留 Reachable=true 并附诊断信息
		res.Error = toolsErr.Error()
		return
	}
	applyToolsListDefinitions(allTools, truncatedPages, res)
}

func fetchAllHTTPTools(ctx context.Context, client *http.Client, endpoint string, headers map[string]string, sessionID string) ([]mcpToolDefinition, bool, error) {
	var allTools []mcpToolDefinition
	seenCursors := map[string]bool{}
	cursor := ""
	truncated := false
	reqID := 2
	for page := 0; page < maxMCPToolsListPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		toolsReq := jsonRPCRequest{
			JSONRPC: "2.0",
			ID:      reqID,
			Method:  "tools/list",
			Params:  params,
		}
		reqID++
		toolsResp, _, nextSID, toolsErr := sendHTTPJSONRPC(ctx, client, endpoint, headers, sessionID, toolsReq)
		if nextSID != "" {
			sessionID = nextSID
		}
		if toolsErr != nil {
			if page == 0 {
				return nil, false, toolsErr
			}
			truncated = true
			break
		}
		if toolsResp == nil || len(toolsResp.Result) == 0 {
			if page == 0 {
				return nil, false, fmt.Errorf("tools/list returned empty response")
			}
			truncated = true
			break
		}
		tools, nextCursor, perr := parseToolsListPage(toolsResp)
		if perr != nil {
			if page == 0 {
				return nil, false, perr
			}
			truncated = true
			break
		}
		allTools = append(allTools, tools...)
		if len(allTools) >= maxMCPToolsTotal {
			if nextCursor != "" {
				truncated = true
			}
			break
		}
		if nextCursor == "" {
			break
		}
		if seenCursors[nextCursor] || page+1 >= maxMCPToolsListPages {
			truncated = true
			break
		}
		seenCursors[nextCursor] = true
		cursor = nextCursor
	}
	return allTools, truncated, nil
}

func auditLegacySSEFallback(ctx context.Context, client *http.Client, rawURL string, headers map[string]string, res *MCPAuditResult) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		res.Error = err.Error()
		return
	}
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		res.Error = err.Error()
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		res.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return
	}
	res.Reachable = true

	// 读取首段 SSE 事件，若发现 endpoint 事件则尝试对其发起 JSON-RPC 探测
	limited := io.LimitReader(resp.Body, 16*1024)
	scanner := bufio.NewScanner(limited)
	var eventName string
	var endpointData string
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if eventName == "endpoint" || strings.HasPrefix(data, "/") || strings.HasPrefix(data, "http://") || strings.HasPrefix(data, "https://") {
				endpointData = data
				break
			}
		}
		if ctx.Err() != nil {
			break
		}
	}

	if endpointData != "" {
		baseU, bErr := url.Parse(rawURL)
		relU, rErr := url.Parse(endpointData)
		if bErr == nil && rErr == nil {
			postTarget := baseU.ResolveReference(relU).String()
			initReq := jsonRPCRequest{
				JSONRPC: "2.0",
				ID:      1,
				Method:  "initialize",
				Params: map[string]any{
					"protocolVersion": mcpProtocolVersion,
					"capabilities":    map[string]any{},
					"clientInfo":      map[string]any{"name": "AgentDeck", "version": "1.0"},
				},
			}
			if initResp, _, sid, pErr := sendHTTPJSONRPC(ctx, client, postTarget, headers, "", initReq); pErr == nil && initResp != nil {
				applyInitMetadata(initResp, res)
				if allTools, truncated, tErr := fetchAllHTTPTools(ctx, client, postTarget, headers, sid); tErr == nil {
					applyToolsListDefinitions(allTools, truncated, res)
				} else {
					res.Error = tErr.Error()
				}
			}
		}
	}
}

func sendHTTPJSONRPC(ctx context.Context, client *http.Client, endpoint string, headers map[string]string, sessionID string, payload jsonRPCRequest) (*jsonRPCResponse, int, string, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}
	for k, v := range headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()

	nextSession := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id"))
	if nextSession == "" {
		nextSession = sessionID
	}
	rawResp, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMCPAuditRespBytes))
	if readErr != nil {
		return nil, resp.StatusCode, nextSession, readErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(rawResp))
		if len(msg) > 160 {
			msg = msg[:160]
		}
		if msg != "" {
			return nil, resp.StatusCode, nextSession, fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
		}
		return nil, resp.StatusCode, nextSession, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	parsed, err := decodeJSONRPCFromHTTPBody(resp.Header.Get("Content-Type"), rawResp)
	if err != nil {
		return nil, resp.StatusCode, nextSession, err
	}
	if parsed != nil && parsed.Error != nil {
		return parsed, resp.StatusCode, nextSession, fmt.Errorf("JSON-RPC %d: %s", parsed.Error.Code, parsed.Error.Message)
	}
	return parsed, resp.StatusCode, nextSession, nil
}

func sendHTTPNotification(ctx context.Context, client *http.Client, endpoint string, headers map[string]string, sessionID string, payload jsonRPCRequest) error {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}
	for k, v := range headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8192))
	return resp.Body.Close()
}

func decodeJSONRPCFromHTTPBody(contentType string, raw []byte) (*jsonRPCResponse, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "text/event-stream") || bytes.HasPrefix(trimmed, []byte("event:")) || bytes.HasPrefix(trimmed, []byte("data:")) {
		scanner := bufio.NewScanner(bytes.NewReader(trimmed))
		buf := make([]byte, 64*1024)
		scanner.Buffer(buf, maxMCPAuditRespBytes)
		var dataLines []string
		var lastParsed *jsonRPCResponse
		flush := func() {
			if len(dataLines) == 0 {
				return
			}
			chunk := strings.TrimSpace(strings.Join(dataLines, "\n"))
			dataLines = dataLines[:0]
			if chunk == "" || chunk == "[DONE]" {
				return
			}
			var r jsonRPCResponse
			if err := json.Unmarshal([]byte(chunk), &r); err == nil && (len(r.Result) > 0 || r.Error != nil) {
				cp := r
				lastParsed = &cp
			}
		}
		for scanner.Scan() {
			line := scanner.Text()
			if strings.TrimSpace(line) == "" {
				flush()
				continue
			}
			if strings.HasPrefix(line, "data:") {
				dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			}
		}
		flush()
		if lastParsed != nil {
			return lastParsed, nil
		}
		return nil, i18n.NewError("t_err_sync_p2_mcp_audit_bad_sse", "SSE response contained no valid JSON-RPC payload", nil, nil)
	}

	var single jsonRPCResponse
	if err := json.Unmarshal(trimmed, &single); err != nil {
		return nil, err
	}
	return &single, nil
}

func auditStdioMCPServer(ctx context.Context, srv appcfg.MCPServerConfig, res *MCPAuditResult) {
	cmdName := strings.TrimSpace(srv.Command)
	if cmdName == "" {
		res.Error = i18n.FormatError(i18n.NewError("t_err_sync_mcp_stdio_missing_cmd", "stdio MCP server is missing command field", nil, nil))
		return
	}

	cmd := exec.Command(cmdName, srv.Args...)
	procTree := prepareMCPAuditProcess(cmd)
	// 严格仅透传最小系统基础环境变量与该 MCP 显式声明的 Env，严禁把宿主 API Key / AWS / GitHub Token 暴露给待体检子进程
	cmd.Env = buildSafeMCPAuditEnv(os.Environ(), srv.Env)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		procTree.close()
		res.Error = err.Error()
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		procTree.close()
		res.Error = err.Error()
		return
	}
	stderrBuf := &limitedBuffer{max: 4096}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		procTree.close()
		res.Error = err.Error()
		return
	}
	if err := procTree.attach(cmd); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		procTree.killTree(cmd)
		_ = cmd.Wait()
		res.Error = err.Error()
		return
	}

	stopAudit := make(chan struct{})
	var stopOnce sync.Once
	closeStop := func() {
		stopOnce.Do(func() { close(stopAudit) })
	}

	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			_ = stdin.Close()
			procTree.killTree(cmd)
		case <-stopAudit:
		}
	}()

	msgCh := make(chan jsonRPCResponse, 16)
	readErrCh := make(chan error, 1)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		readStdioJSONRPC(stdout, stopAudit, msgCh, readErrCh)
	}()

	// 确保探测完成或超时取消后立即关闭管道、终止整棵子进程树（含孙进程）并等待读协程与 Wait 退出
	defer func() {
		closeStop()
		_ = stdin.Close()
		procTree.killTree(cmd)

		select {
		case <-readDone:
		case <-time.After(250 * time.Millisecond):
			_ = stdout.Close()
			select {
			case <-readDone:
			case <-time.After(500 * time.Millisecond):
			}
		}
		_ = stdout.Close()

		waitDone := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(waitDone)
		}()
		select {
		case <-waitDone:
		case <-time.After(1500 * time.Millisecond):
		}
		<-watchDone
		procTree.close()
	}()

	writeRPC := func(req jsonRPCRequest) error {
		b, mErr := json.Marshal(req)
		if mErr != nil {
			return mErr
		}
		b = append(b, '\n')
		_, wErr := stdin.Write(b)
		return wErr
	}

	if err := writeRPC(jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "initialize",
		Params: map[string]any{
			"protocolVersion": mcpProtocolVersion,
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "AgentDeck", "version": "1.0"},
		},
	}); err != nil {
		res.Error = err.Error()
		return
	}

	initResp, err := waitStdioRPCByID(ctx, msgCh, readErrCh, "1")
	if err != nil {
		if msg := strings.TrimSpace(stderrBuf.String()); msg != "" {
			res.Error = err.Error() + " (" + truncateAuditString(msg, 120) + ")"
		} else {
			res.Error = err.Error()
		}
		return
	}
	if initResp.Error != nil {
		res.Error = fmt.Sprintf("JSON-RPC %d: %s", initResp.Error.Code, initResp.Error.Message)
		return
	}
	res.Reachable = true
	applyInitMetadata(&initResp, res)

	_ = writeRPC(jsonRPCRequest{
		JSONRPC: "2.0",
		Method:  "notifications/initialized",
		Params:  map[string]any{},
	})

	var allTools []mcpToolDefinition
	seenCursors := map[string]bool{}
	cursor := ""
	truncated := false
	reqID := 2
	for page := 0; page < maxMCPToolsListPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		idStr := strconv.Itoa(reqID)
		if err := writeRPC(jsonRPCRequest{
			JSONRPC: "2.0",
			ID:      reqID,
			Method:  "tools/list",
			Params:  params,
		}); err != nil {
			if page == 0 {
				res.Error = err.Error()
				return
			}
			truncated = true
			break
		}
		reqID++

		toolsResp, err := waitStdioRPCByID(ctx, msgCh, readErrCh, idStr)
		if err != nil {
			if page == 0 {
				res.Error = err.Error()
				return
			}
			truncated = true
			break
		}
		if toolsResp.Error != nil {
			if page == 0 {
				res.Error = fmt.Sprintf("JSON-RPC %d: %s", toolsResp.Error.Code, toolsResp.Error.Message)
				return
			}
			truncated = true
			break
		}
		tools, nextCursor, perr := parseToolsListPage(&toolsResp)
		if perr != nil {
			if page == 0 {
				res.Error = perr.Error()
				return
			}
			truncated = true
			break
		}
		allTools = append(allTools, tools...)
		if len(allTools) >= maxMCPToolsTotal {
			if nextCursor != "" {
				truncated = true
			}
			break
		}
		if nextCursor == "" {
			break
		}
		if seenCursors[nextCursor] || page+1 >= maxMCPToolsListPages {
			truncated = true
			break
		}
		seenCursors[nextCursor] = true
		cursor = nextCursor
	}
	applyToolsListDefinitions(allTools, truncated, res)
}

func readStdioJSONRPC(r io.Reader, stop <-chan struct{}, out chan<- jsonRPCResponse, errCh chan<- error) {
	defer close(out)
	br := bufio.NewReaderSize(r, 64*1024)
	sendResp := func(resp jsonRPCResponse) bool {
		select {
		case out <- resp:
			return true
		case <-stop:
			return false
		}
	}
	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(strings.ToLower(trimmed), "content-length:") {
				// 兼容 Content-Length LSP 帧格式
				lenStr := strings.TrimSpace(trimmed[len("content-length:"):])
				n, convErr := strconv.Atoi(lenStr)
				if convErr == nil && n > 0 && n <= maxMCPAuditRespBytes {
					for {
						hdrLine, hErr := br.ReadString('\n')
						if hErr != nil || strings.TrimSpace(hdrLine) == "" {
							break
						}
					}
					payload := make([]byte, n)
					if _, rErr := io.ReadFull(br, payload); rErr == nil {
						var resp jsonRPCResponse
						if jErr := json.Unmarshal(payload, &resp); jErr == nil && len(bytes.TrimSpace(resp.ID)) > 0 {
							if !sendResp(resp) {
								return
							}
						}
					}
				}
			} else if strings.HasPrefix(trimmed, "{") {
				var resp jsonRPCResponse
				if jErr := json.Unmarshal([]byte(trimmed), &resp); jErr == nil && len(bytes.TrimSpace(resp.ID)) > 0 {
					if !sendResp(resp) {
						return
					}
				}
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				select {
				case errCh <- err:
				case <-stop:
				default:
				}
			}
			return
		}
	}
}

func waitStdioRPCByID(ctx context.Context, msgCh <-chan jsonRPCResponse, errCh <-chan error, wantID string) (jsonRPCResponse, error) {
	for {
		select {
		case <-ctx.Done():
			return jsonRPCResponse{}, ctx.Err()
		case err := <-errCh:
			return jsonRPCResponse{}, err
		case msg, ok := <-msgCh:
			if !ok {
				return jsonRPCResponse{}, io.EOF
			}
			idStr := strings.Trim(strings.TrimSpace(string(msg.ID)), `"`)
			if idStr == wantID {
				return msg, nil
			}
		}
	}
}

func applyInitMetadata(resp *jsonRPCResponse, res *MCPAuditResult) {
	if resp == nil || len(resp.Result) == 0 {
		return
	}
	var initData mcpInitResult
	if err := json.Unmarshal(resp.Result, &initData); err != nil {
		return
	}
	res.ProtocolVersion = strings.TrimSpace(initData.ProtocolVersion)
	if name := strings.TrimSpace(initData.ServerInfo.Name); name != "" {
		if ver := strings.TrimSpace(initData.ServerInfo.Version); ver != "" {
			res.ServerInfo = name + " " + ver
		} else {
			res.ServerInfo = name
		}
	}
}

func parseToolsListPage(resp *jsonRPCResponse) ([]mcpToolDefinition, string, error) {
	if resp == nil || len(bytes.TrimSpace(resp.Result)) == 0 {
		return nil, "", fmt.Errorf("tools/list returned empty result")
	}
	var list mcpToolsListResult
	if err := json.Unmarshal(resp.Result, &list); err != nil {
		return nil, "", err
	}
	if list.Tools == nil {
		return nil, "", fmt.Errorf("tools/list result missing required tools array")
	}
	return list.Tools, strings.TrimSpace(list.NextCursor), nil
}

func applyToolsListResult(resp *jsonRPCResponse, res *MCPAuditResult) {
	tools, nextCursor, err := parseToolsListPage(resp)
	if err != nil {
		if res != nil && res.Error == "" {
			res.Error = err.Error()
		}
		return
	}
	applyToolsListDefinitions(tools, nextCursor != "", res)
}

func applyToolsListDefinitions(tools []mcpToolDefinition, truncatedPages bool, res *MCPAuditResult) {
	if res == nil {
		return
	}
	res.ToolCount = len(tools)
	names := make([]string, 0, len(tools))
	digests := make(map[string]MCPToolDigest, len(tools))
	canonicalParts := make([]string, 0, len(tools))

	for _, t := range tools {
		n := strings.TrimSpace(t.Name)
		if n != "" {
			names = append(names, n)
		}
		schemaClean := canonicalJSONBytes(t.InputSchema)
		schemaSum := sha256.Sum256(schemaClean)
		schemaHash := hex.EncodeToString(schemaSum[:8])
		desc := strings.TrimSpace(t.Description)
		if n != "" {
			digests[n] = MCPToolDigest{
				Name:        n,
				Description: desc,
				SchemaHash:  schemaHash,
			}
		}
		canonicalParts = append(canonicalParts, n+"\x00"+desc+"\x00"+string(schemaClean))

		// Tool Poisoning static scan across description and input schema
		if desc != "" {
			res.SecurityFindings = append(res.SecurityFindings, secguard.ScanPromptText("tool:"+n, desc)...)
		}
		if len(schemaClean) > 0 {
			res.SecurityFindings = append(res.SecurityFindings, secguard.ScanPromptText("schema:"+n, string(schemaClean))...)
		}
	}
	if truncatedPages {
		res.SecurityFindings = append(res.SecurityFindings, secguard.Finding{
			Code:     "mcp_tools_pagination_truncated",
			Severity: secguard.SeverityHigh,
			Source:   res.ServerName,
			Detail:   "MCP tools/list pagination was incomplete, exceeded scan limit, or returned a duplicate cursor; remaining tools could not be audited",
		})
		// Never emit a trusted baseline fingerprint for an incomplete tool list.
		res.ToolFingerprint = ""
	} else {
		sort.Strings(canonicalParts)
		// Always compute a canonical SHA256 fingerprint for complete lists (including valid empty "tools": []),
		// so removing all tools from a previously trusted server triggers a Rug Pull / mutation alarm.
		fpSum := sha256.Sum256([]byte(strings.Join(canonicalParts, "\n")))
		res.ToolFingerprint = hex.EncodeToString(fpSum[:])
	}
	res.ToolDigests = digests
	res.ToolNames = names
	res.EstimatedContextTokens = estimateMCPToolsTokens(tools)
	res.HighContextWarning = res.EstimatedContextTokens > HighContextTokensThreshold
}

func canonicalJSONBytes(raw json.RawMessage) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return trimmed
	}
	out, err := json.Marshal(v)
	if err != nil {
		return trimmed
	}
	return out
}

// buildSafeMCPAuditEnv constructs a minimal, secret-free environment for stdio MCP probing:
// only safe OS runtime variables plus explicitly declared server Env entries are passed.
func buildSafeMCPAuditEnv(hostEnv []string, explicit map[string]string) []string {
	allowedBase := map[string]bool{
		"PATH": true, "PATHEXT": true, "SYSTEMROOT": true, "WINDIR": true,
		"COMSPEC": true, "TEMP": true, "TMP": true, "TMPDIR": true,
		"HOME": true, "USERPROFILE": true, "HOMEDRIVE": true, "HOMEPATH": true,
		"APPDATA": true, "LOCALAPPDATA": true, "PROGRAMDATA": true, "PROGRAMFILES": true,
		"PROGRAMFILES(X86)": true, "COMMONPROGRAMFILES": true, "SYSTEMDRIVE": true,
		"XDG_CONFIG_HOME": true, "XDG_CACHE_HOME": true, "XDG_DATA_HOME": true, "XDG_RUNTIME_DIR": true,
		"LANG": true, "LC_ALL": true, "LC_CTYPE": true, "TERM": true, "COLORTERM": true,
		"NO_COLOR": true, "TZ": true, "NUMBER_OF_PROCESSORS": true, "PROCESSOR_ARCHITECTURE": true,
		"SSL_CERT_FILE": true, "SSL_CERT_DIR": true, "NODE_EXTRA_CA_CERTS": true,
		"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true, "ALL_PROXY": true,
		"NVM_HOME": true, "NVM_SYMLINK": true, "NODE_PATH": true, "PNPM_HOME": true,
		"UV_CACHE_DIR": true, "PIP_INDEX_URL": true, "NPM_CONFIG_REGISTRY": true,
		"GO_TEST_HELPER": true, "GOCACHE": true, "GOPATH": true, "GOROOT": true,
	}
	outMap := make(map[string]string, 32)
	keyOrder := make([]string, 0, 32)
	keyActual := make(map[string]string, 32)

	for _, kv := range hostEnv {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		k := kv[:eq]
		v := kv[eq+1:]
		up := strings.ToUpper(k)
		if !allowedBase[up] {
			continue
		}
		if hostEnvValueHasEmbeddedCredentials(v) {
			// Do not implicitly forward proxy/package-registry URLs carrying embedded credentials
			// (e.g. https://user:pass@private.pypi/simple) to untrusted stdio MCP child processes.
			continue
		}
		if _, exists := keyActual[up]; !exists {
			keyOrder = append(keyOrder, up)
		}
		keyActual[up] = k
		outMap[up] = v
	}
	for k, v := range explicit {
		cleanK := strings.TrimSpace(k)
		if cleanK == "" {
			continue
		}
		up := strings.ToUpper(cleanK)
		if _, exists := keyActual[up]; !exists {
			keyOrder = append(keyOrder, up)
		}
		keyActual[up] = cleanK
		outMap[up] = v
	}
	out := make([]string, 0, len(keyOrder))
	for _, up := range keyOrder {
		out = append(out, keyActual[up]+"="+outMap[up])
	}
	return out
}

func hostEnvValueHasEmbeddedCredentials(v string) bool {
	tr := strings.TrimSpace(v)
	if tr == "" {
		return false
	}
	if strings.Contains(tr, "://") {
		u, err := url.Parse(tr)
		if err != nil {
			return strings.Contains(tr, "@")
		}
		if u.User != nil {
			return true
		}
	} else if strings.Contains(tr, "@") {
		if u, err := url.Parse("http://" + tr); err == nil && u.User != nil && strings.TrimSpace(u.Hostname()) != "" {
			return true
		}
	}
	return len(secguard.ScanSecrets(tr)) > 0
}

func estimateMCPToolsTokens(tools []mcpToolDefinition) int {
	if len(tools) == 0 {
		return 0
	}
	total := 0
	for _, t := range tools {
		// 按名称 + 描述 + inputSchema 序列化体积折算近似 Token（含每个工具定义框架开销）
		schemaBytes := len(bytes.TrimSpace(t.InputSchema))
		chars := len(t.Name) + len(t.Description) + schemaBytes
		est := 18 + (chars*10+34)/35
		if est < 18 {
			est = 18
		}
		total += est
	}
	return total
}

type limitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() < b.max {
		remain := b.max - b.buf.Len()
		if len(p) > remain {
			_, _ = b.buf.Write(p[:remain])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func truncateAuditString(s string, maxLen int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

// --- 项目级工作区资产发现（CLAUDE.md / AGENTS.md / GEMINI.md / .cursor/rules / .mcp.json / 项目 Skills） ---

// ProjectAsset 描述单个代码项目目录中的 AI 规则、MCP 配置或项目级技能资产
type ProjectAsset struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"` // rule | cursor_rule | mcp | skill
	AgentID     string    `json:"agentId"`
	Name        string    `json:"name"`
	RelPath     string    `json:"relPath"`
	AbsPath     string    `json:"absPath"`
	Exists      bool      `json:"exists"`
	Size        int64     `json:"size"`
	ModTime     time.Time `json:"modTime"`
	Description string    `json:"description,omitempty"`
}

// ProjectAssetsReport 汇总单个项目工作区的全部 AI 资产扫描结果
type ProjectAssetsReport struct {
	ProjectDir   string         `json:"projectDir"`
	ProjectName  string         `json:"projectName"`
	Assets       []ProjectAsset `json:"assets"`
	ExistingCnt  int            `json:"existingCount"`
	RuleCount    int            `json:"ruleCount"`
	SkillCount   int            `json:"skillCount"`
	HasMCPConfig bool           `json:"hasMcpConfig"`
}

// DiscoverProjectAssets 扫描项目目录内的 CLAUDE.md、AGENTS.md、GEMINI.md、.cursor/rules/*.mdc、.mcp.json、.claude/skills/、.agents/skills/。
func DiscoverProjectAssets(projectDir string) ProjectAssetsReport {
	cleanDir := filepath.Clean(strings.TrimSpace(projectDir))
	report := ProjectAssetsReport{
		ProjectDir:  cleanDir,
		ProjectName: filepath.Base(cleanDir),
		Assets:      make([]ProjectAsset, 0, 8),
	}
	if cleanDir == "" || cleanDir == "." || !dirExists(cleanDir) {
		return report
	}

	// 1. 固定扫描 4 个核心项目级资产槽位（缺失项保留 Exists=false 以便 UI 一键创建模板）
	coreSpecs := []struct {
		rel     string
		kind    string
		agentID string
		name    string
	}{
		{"CLAUDE.md", "rule", "claude", "CLAUDE.md"},
		{"AGENTS.md", "rule", "codex", "AGENTS.md"},
		{"GEMINI.md", "rule", "gemini", "GEMINI.md"},
		{".mcp.json", "mcp", "claude", ".mcp.json"},
	}
	for _, spec := range coreSpecs {
		abs := filepath.Join(cleanDir, spec.rel)
		asset := ProjectAsset{
			ID:      fmt.Sprintf("%s:%s", cleanDir, spec.rel),
			Kind:    spec.kind,
			AgentID: spec.agentID,
			Name:    spec.name,
			RelPath: spec.rel,
			AbsPath: abs,
		}
		if info, err := os.Stat(abs); err == nil && !info.IsDir() {
			asset.Exists = true
			asset.Size = info.Size()
			asset.ModTime = info.ModTime().UTC()
			report.ExistingCnt++
			if spec.kind == "rule" {
				report.RuleCount++
			}
			if spec.kind == "mcp" {
				report.HasMCPConfig = true
			}
		}
		report.Assets = append(report.Assets, asset)
	}

	// 2. 扫描 .cursor/rules/*.mdc 与 *.md
	cursorRulesDir := filepath.Join(cleanDir, ".cursor", "rules")
	cursorRuleFound := false
	if entries, err := os.ReadDir(cursorRulesDir); err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(ent.Name()))
			if ext != ".mdc" && ext != ".md" {
				continue
			}
			abs := filepath.Join(cursorRulesDir, ent.Name())
			rel := filepath.ToSlash(filepath.Join(".cursor", "rules", ent.Name()))
			info, sErr := ent.Info()
			if sErr != nil {
				continue
			}
			cursorRuleFound = true
			report.ExistingCnt++
			report.RuleCount++
			report.Assets = append(report.Assets, ProjectAsset{
				ID:      fmt.Sprintf("%s:%s", cleanDir, rel),
				Kind:    "cursor_rule",
				AgentID: "cursor",
				Name:    ent.Name(),
				RelPath: rel,
				AbsPath: abs,
				Exists:  true,
				Size:    info.Size(),
				ModTime: info.ModTime().UTC(),
			})
		}
	}
	if !cursorRuleFound {
		rel := ".cursor/rules/project.mdc"
		report.Assets = append(report.Assets, ProjectAsset{
			ID:      fmt.Sprintf("%s:%s", cleanDir, rel),
			Kind:    "cursor_rule",
			AgentID: "cursor",
			Name:    "project.mdc",
			RelPath: rel,
			AbsPath: filepath.Join(cleanDir, ".cursor", "rules", "project.mdc"),
			Exists:  false,
		})
	}

	// 3. 扫描项目级 .claude/skills/ 与 .agents/skills/
	for _, skillRoot := range []struct {
		rel     string
		agentID string
	}{
		{".claude/skills", "claude"},
		{".agents/skills", "agents"},
	} {
		fullRoot := filepath.Join(cleanDir, filepath.FromSlash(skillRoot.rel))
		entries, err := os.ReadDir(fullRoot)
		if err != nil {
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, ent := range entries {
			name := ent.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			skillDir := filepath.Join(fullRoot, name)
			if !ent.IsDir() && !dirExists(skillDir) {
				continue
			}
			mdPath, mdInfo, ok := findSkillMD(skillDir)
			if !ok {
				continue
			}
			rawBytes, _ := os.ReadFile(mdPath)
			fm, _ := parseSkillMarkdown(string(rawBytes))
			display := strings.TrimSpace(fm.Name)
			if display == "" {
				display = name
			}
			rel := filepath.ToSlash(filepath.Join(skillRoot.rel, name, filepath.Base(mdPath)))
			report.ExistingCnt++
			report.SkillCount++
			report.Assets = append(report.Assets, ProjectAsset{
				ID:          fmt.Sprintf("%s:%s", cleanDir, rel),
				Kind:        "skill",
				AgentID:     skillRoot.agentID,
				Name:        display,
				RelPath:     rel,
				AbsPath:     mdPath,
				Exists:      true,
				Size:        mdInfo.Size(),
				ModTime:     mdInfo.ModTime().UTC(),
				Description: strings.TrimSpace(fm.Description),
			})
		}
	}

	return report
}

// CreateProjectAssetTemplate 在项目目录内安全创建缺失的 AI 规则或 .mcp.json 模板文件（绝不覆盖已有文件）。
func CreateProjectAssetTemplate(projectDir, relPath, snapDir string, maxSnaps int) (string, error) {
	cleanDir, err := filepath.Abs(filepath.Clean(strings.TrimSpace(projectDir)))
	if err != nil || !dirExists(cleanDir) {
		return "", i18n.NewError("t_err_sync_p2_project_dir_invalid", "Project directory does not exist: {path}", i18n.Args{"path": projectDir}, err)
	}
	cleanRel := filepath.Clean(filepath.FromSlash(strings.TrimSpace(relPath)))
	if err := validateRelSubPath(cleanRel); err != nil {
		return "", err
	}
	targetPath := filepath.Clean(filepath.Join(cleanDir, cleanRel))
	if !isStrictChildPath(cleanDir, targetPath) {
		return "", i18n.NewError("t_err_sync_skill_path_escape", "Target path escapes root directory: {path}", i18n.Args{"path": targetPath}, nil)
	}
	if fileExists(targetPath) {
		return targetPath, i18n.NewError("t_err_sync_p2_asset_exists", "Asset file already exists: {path}", i18n.Args{"path": targetPath}, nil)
	}

	projectName := filepath.Base(cleanDir)
	slashRel := strings.ToLower(filepath.ToSlash(cleanRel))
	var content string
	switch {
	case slashRel == ".mcp.json":
		content = "{\n  \"mcpServers\": {}\n}\n"
		if err := formats.Validate(formats.FormatJSON, content); err != nil {
			return "", err
		}
	case strings.HasSuffix(slashRel, ".mdc"):
		content = fmt.Sprintf("---\ndescription: Project engineering guidelines for %s\nglobs:\nalwaysApply: true\n---\n\n# %s Rules\n\n- Keep changes minimal, focused, and well-tested.\n- Follow the repository's existing conventions and architecture.\n", projectName, projectName)
	default:
		title := filepath.Base(cleanRel)
		content = fmt.Sprintf("# %s (%s)\n\n## Architecture & Conventions\n\n- Document build, test, and coding conventions for AI agents working in this repository.\n\n## Verification\n\n- Run unit tests and linters before committing changes.\n", title, projectName)
	}

	if snapDir != "" && fileExists(targetPath) {
		_, _ = appcfg.CreateSnapshot(snapDir, "project", targetPath, maxSnaps)
	}
	if err := appcfg.AtomicWriteFile(targetPath, []byte(content), 0o644); err != nil {
		return "", err
	}
	return targetPath, nil
}

// --- Skill 生命周期管理（新建 / 删除 / 基于 ~/.agents/skills SSOT 符号链接或原子复制分发） ---

// CreateSkillFile 在指定环境与目标 Agent 的 skills 目录下原子创建新的 SKILL.md 文件。
func CreateSkillFile(targetAgentID string, env envscan.Environment, skillDirName, displayName, description, body string) (string, error) {
	targetRoot, ok := skillTargetRootDir(targetAgentID, env)
	if !ok || strings.TrimSpace(targetRoot) == "" {
		return "", i18n.NewError("t_err_sync_skill_target_unsupported", "Unsupported target agent or skills directory unavailable: {agent}", i18n.Args{"agent": targetAgentID}, nil)
	}
	dirName := strings.TrimSpace(skillDirName)
	if err := validateSingleDirSegment(dirName); err != nil {
		return "", i18n.NewError("t_err_sync_skill_invalid_dir_name", "Invalid skill directory name", nil, err)
	}
	if strings.HasPrefix(dirName, ".") {
		return "", i18n.NewError("t_err_sync_skill_invalid_dir_name", "Skill directory name cannot start with a dot", nil, nil)
	}

	rootAbs, err := filepath.Abs(filepath.Clean(targetRoot))
	if err != nil {
		return "", err
	}
	skillDir := filepath.Clean(filepath.Join(rootAbs, dirName))
	if !isStrictChildPath(rootAbs, skillDir) {
		return "", i18n.NewError("t_err_sync_skill_path_escape", "Target path escapes skills root: {path}", i18n.Args{"path": skillDir}, nil)
	}
	skillMDPath := filepath.Join(skillDir, "SKILL.md")
	if fileExists(skillMDPath) {
		return "", i18n.NewError("t_err_sync_p2_skill_already_exists", "Skill already exists: {path}", i18n.Args{"path": skillMDPath}, nil)
	}

	name := strings.TrimSpace(displayName)
	if name == "" {
		name = dirName
	}
	fmBytes, err := yaml.Marshal(skillFrontmatter{
		Name:        name,
		Description: strings.TrimSpace(description),
	})
	if err != nil {
		return "", err
	}
	trimmedBody := strings.TrimSpace(body)
	if trimmedBody == "" {
		trimmedBody = fmt.Sprintf("# %s\n\nDescribe when and how the agent should apply this skill.\n", name)
	}
	fullContent := "---\n" + strings.TrimSpace(string(fmBytes)) + "\n---\n\n" + trimmedBody + "\n"

	if err := appcfg.AtomicWriteFile(skillMDPath, []byte(fullContent), 0o644); err != nil {
		return "", err
	}
	return skillMDPath, nil
}

// DeleteSkillDir 安全删除用户技能目录（严格校验位于已知 skills 根目录内，禁止删除内置 .system 只读技能；
// 若目标为符号链接则仅解除链接而不删除 SSOT 源目录）。
func DeleteSkillDir(skill SkillEntry, env envscan.Environment) error {
	rawDir := strings.TrimSpace(skill.DirPath)
	if rawDir == "" {
		return i18n.NewError("t_err_sync_skill_src_empty", "Source skill directory cannot be empty", nil, nil)
	}
	dirAbs, err := filepath.Abs(filepath.Clean(rawDir))
	if err != nil {
		return err
	}

	// 严禁删除 .system 内置技能目录
	if strings.Contains(filepath.ToSlash(dirAbs), "/.system/") || strings.EqualFold(filepath.Base(dirAbs), ".system") {
		return i18n.NewError("t_err_sync_p2_skill_delete_readonly", "Built-in read-only skill cannot be deleted", nil, nil)
	}

	// 严格校验目标目录位于当前环境已知 skills 根目录之一
	allowed := false
	for _, root := range envSkillRoots(env) {
		rootAbs, rErr := filepath.Abs(filepath.Clean(root.dirPath))
		if rErr != nil {
			continue
		}
		if isStrictChildPath(rootAbs, dirAbs) {
			allowed = true
			break
		}
	}
	if !allowed {
		return i18n.NewError("t_err_sync_skill_path_escape", "Target path escapes known skills roots; delete rejected: {path}", i18n.Args{"path": dirAbs}, nil)
	}

	info, err := os.Lstat(dirAbs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		// 仅移除符号链接本身，保留 ~/.agents/skills SSOT 源目录
		return os.Remove(dirAbs)
	}
	if skill.ReadOnly {
		return i18n.NewError("t_err_sync_p2_skill_delete_readonly", "Read-only skill cannot be deleted", nil, nil)
	}
	return os.RemoveAll(dirAbs)
}

// DistributeSkillViaLink 基于 ~/.agents/skills 单一事实源（SSOT）优先以符号链接方式分发技能到目标 Agent/环境；
// 若跨系统边界或当前系统无符号链接权限，则自动无损回退至原子目录复制。
// 返回目标目录路径与实际分发模式（"symlink" 或 "copy"）。
func DistributeSkillViaLink(skill SkillEntry, targetAgentID string, targetEnv envscan.Environment, preferLink bool) (dstPath string, mode string, err error) {
	normTarget := normalizeAgentID(targetAgentID)
	if !preferLink || normTarget == "agents" || normTarget == "shared" {
		dst, cErr := CopySkillToAgent(skill, targetAgentID, targetEnv)
		return dst, "copy", cErr
	}

	srcRaw := strings.TrimSpace(skill.DirPath)
	if srcRaw == "" {
		return "", "", i18n.NewError("t_err_sync_skill_src_empty", "Source skill directory cannot be empty", nil, nil)
	}
	srcAbs, err := filepath.Abs(filepath.Clean(srcRaw))
	if err != nil {
		return "", "", err
	}
	if !dirExists(srcAbs) {
		return "", "", i18n.NewError("t_err_sync_skill_src_not_dir", "Source skill path is not a directory: {path}", i18n.Args{"path": srcAbs}, nil)
	}
	if err := validateNoPathTraversalToken(skill.Name); err != nil {
		return "", "", err
	}
	dirName := strings.TrimSpace(filepath.Base(srcAbs))
	if err := validateSingleDirSegment(dirName); err != nil {
		return "", "", err
	}

	targetRoot, ok := skillTargetRootDir(normTarget, targetEnv)
	if !ok || strings.TrimSpace(targetRoot) == "" {
		return "", "", i18n.NewError("t_err_sync_skill_target_unsupported", "Unsupported target agent or skills directory unavailable: {agent}", i18n.Args{"agent": targetAgentID}, nil)
	}
	targetRootAbs, err := filepath.Abs(filepath.Clean(targetRoot))
	if err != nil {
		return "", "", err
	}
	dstDir := filepath.Clean(filepath.Join(targetRootAbs, dirName))
	if !isStrictChildPath(targetRootAbs, dstDir) {
		return "", "", i18n.NewError("t_err_sync_skill_path_escape", "Target path escapes skills root: {path}", i18n.Args{"path": dstDir}, nil)
	}

	// 跨环境（如 Windows <-> WSL）直接走原子复制，避免跨文件系统符号链接失效
	if skill.EnvID != "" && targetEnv.ID != "" && !strings.EqualFold(skill.EnvID, targetEnv.ID) {
		dst, cErr := CopySkillToAgent(skill, targetAgentID, targetEnv)
		return dst, "copy", cErr
	}

	// 优先以 ~/.agents/skills/<dirName> 作为 SSOT 链接源
	linkTarget := canonicalPath(srcAbs)
	if ssotRoot, hasSSOT := skillTargetRootDir("agents", targetEnv); hasSSOT && ssotRoot != "" {
		ssotRootAbs, sErr := filepath.Abs(filepath.Clean(ssotRoot))
		if sErr == nil {
			ssotSkillDir := filepath.Clean(filepath.Join(ssotRootAbs, dirName))
			if !isSameOrNestedPath(canonicalPath(srcAbs), canonicalPath(ssotSkillDir)) {
				if copiedSSOT, cErr := CopySkillToAgent(skill, "agents", targetEnv); cErr == nil && dirExists(copiedSSOT) {
					linkTarget = canonicalPath(copiedSSOT)
				}
			} else {
				linkTarget = canonicalPath(ssotSkillDir)
			}
		}
	}

	if isSameOrNestedPath(linkTarget, canonicalPath(dstDir)) {
		return "", "", i18n.NewError("t_err_sync_skill_self_or_nested", "Cannot link skill onto itself or a nested directory: {src} -> {dst}", i18n.Args{"src": linkTarget, "dst": dstDir}, nil)
	}

	if err := os.MkdirAll(targetRootAbs, 0o755); err != nil {
		return "", "", err
	}

	// 先将旧目标（若有）移至备份，尝试创建符号链接；失败则自动恢复备份并回退到原子复制
	var backupPath string
	if _, statErr := os.Lstat(dstDir); statErr == nil {
		backupPath = dstDir + ".agent_deck_old_" + fmt.Sprintf("%d", time.Now().UnixNano())
		if rErr := os.Rename(dstDir, backupPath); rErr != nil {
			dst, cErr := CopySkillToAgent(skill, targetAgentID, targetEnv)
			return dst, "copy", cErr
		}
	}

	if linkErr := os.Symlink(linkTarget, dstDir); linkErr != nil {
		if backupPath != "" {
			_ = os.Rename(backupPath, dstDir)
		}
		dst, cErr := CopySkillToAgent(skill, targetAgentID, targetEnv)
		return dst, "copy", cErr
	}

	if backupPath != "" {
		_ = os.RemoveAll(backupPath)
	}
	return dstDir, "symlink", nil
}

// DistributeStagedSkill distributes strictly from a pre-inspected StagedSkillSnapshot so that
// files written to target Agents are cryptographically/physically bound to the scanned content.
func DistributeStagedSkill(snap *StagedSkillSnapshot, targetAgentID string, targetEnv envscan.Environment, preferLink bool) (dstPath string, mode string, err error) {
	if snap == nil || strings.TrimSpace(snap.StageDir) == "" || !dirExists(snap.StageDir) {
		return "", "", i18n.NewError("t_err_sync_skill_src_empty", "Source skill directory cannot be empty", nil, nil)
	}
	normTarget := normalizeAgentID(targetAgentID)
	copyFromStage := func() (string, string, error) {
		dst, cErr := copySkillDirToAgent(snap.StageDir, snap.DirName, snap.SkillName, snap.SourceDir, targetAgentID, targetEnv)
		return dst, "copy", cErr
	}
	if !preferLink || normTarget == "agents" || normTarget == "shared" {
		return copyFromStage()
	}

	if err := validateNoPathTraversalToken(snap.SkillName); err != nil {
		return "", "", err
	}
	if err := validateSingleDirSegment(snap.DirName); err != nil {
		return "", "", err
	}

	targetRoot, ok := skillTargetRootDir(normTarget, targetEnv)
	if !ok || strings.TrimSpace(targetRoot) == "" {
		return "", "", i18n.NewError("t_err_sync_skill_target_unsupported", "Unsupported target agent or skills directory unavailable: {agent}", i18n.Args{"agent": targetAgentID}, nil)
	}
	targetRootAbs, err := filepath.Abs(filepath.Clean(targetRoot))
	if err != nil {
		return "", "", err
	}
	dstDir := filepath.Clean(filepath.Join(targetRootAbs, snap.DirName))
	if !isStrictChildPath(targetRootAbs, dstDir) {
		return "", "", i18n.NewError("t_err_sync_skill_path_escape", "Target path escapes skills root: {path}", i18n.Args{"path": dstDir}, nil)
	}

	// Cross-environment distribution always copies from the verified snapshot.
	if snap.SourceEnvID != "" && targetEnv.ID != "" && !strings.EqualFold(snap.SourceEnvID, targetEnv.ID) {
		return copyFromStage()
	}

	// Prefer ~/.agents/skills/<dirName> as SSOT link target, populated exclusively from snap.StageDir.
	srcCanonical := canonicalPath(snap.SourceDir)
	linkTarget := srcCanonical
	linksLiveSource := true
	if ssotRoot, hasSSOT := skillTargetRootDir("agents", targetEnv); hasSSOT && ssotRoot != "" {
		if ssotRootAbs, sErr := filepath.Abs(filepath.Clean(ssotRoot)); sErr == nil {
			ssotSkillDir := filepath.Clean(filepath.Join(ssotRootAbs, snap.DirName))
			if !isSameOrNestedPath(srcCanonical, canonicalPath(ssotSkillDir)) {
				if copiedSSOT, cErr := copySkillDirToAgent(snap.StageDir, snap.DirName, snap.SkillName, snap.SourceDir, "agents", targetEnv); cErr == nil && dirExists(copiedSSOT) {
					linkTarget = canonicalPath(copiedSSOT)
					linksLiveSource = false
				}
			} else {
				linkTarget = canonicalPath(ssotSkillDir)
			}
		}
	}

	// When linking directly to the live SSOT directory, verify its full-disk digest still matches
	// the scanned snapshot; refuse to link mutated, uninspected content.
	if linksLiveSource && snap.DiskHash != "" && ComputeSkillDiskFingerprint(linkTarget) != snap.DiskHash {
		return "", "", i18n.NewError("t_err_sync_skill_src_read", "Failed to read source skill directory", nil, fmt.Errorf("source skill changed after security scan"))
	}

	if isSameOrNestedPath(linkTarget, canonicalPath(dstDir)) {
		return "", "", i18n.NewError("t_err_sync_skill_self_or_nested", "Cannot link skill onto itself or a nested directory: {src} -> {dst}", i18n.Args{"src": linkTarget, "dst": dstDir}, nil)
	}
	if err := os.MkdirAll(targetRootAbs, 0o755); err != nil {
		return "", "", err
	}

	var backupPath string
	if _, statErr := os.Lstat(dstDir); statErr == nil {
		backupPath = dstDir + ".agent_deck_old_" + fmt.Sprintf("%d", time.Now().UnixNano())
		if rErr := os.Rename(dstDir, backupPath); rErr != nil {
			return copyFromStage()
		}
	}

	if linkErr := os.Symlink(linkTarget, dstDir); linkErr != nil {
		if backupPath != "" {
			_ = os.Rename(backupPath, dstDir)
		}
		return copyFromStage()
	}

	// Post-link integrity check for direct SSOT links to narrow race windows further.
	if linksLiveSource && snap.DiskHash != "" && ComputeSkillDiskFingerprint(linkTarget) != snap.DiskHash {
		_ = os.Remove(dstDir)
		if backupPath != "" {
			_ = os.Rename(backupPath, dstDir)
		}
		return "", "", i18n.NewError("t_err_sync_skill_src_read", "Failed to read source skill directory", nil, fmt.Errorf("source skill changed after security scan"))
	}

	if backupPath != "" {
		_ = os.RemoveAll(backupPath)
	}
	return dstDir, "symlink", nil
}
