package assistant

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
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/ir"
)

const (
	mcpProtocolVersion       = "2025-06-18"
	mcpClientProtocolVersion = mcpProtocolVersion
	mcpClientName            = "agent_deck"
	mcpClientVersion         = "1"

	mcpDiscoverPerServerTimeout = 10 * time.Second
	mcpDiscoveryCacheTTL        = 2 * time.Minute
	mcpDiscoverMaxWorkers       = 4
	mcpMaxToolOutputBytes       = 128 << 10 // 128 KiB
	mcpMaxRawResponseBytes      = 4 << 20   // 4 MiB
	mcpMaxPaginationPages       = 32
	mcpMaxToolsPerServer        = 512
	mcpMaxToolNameLen           = 64

	mcpRPCMethodNotFound = -32601
)

// MCPToolInfo describes a single tool discovered from a configured MCP server.
type MCPToolInfo struct {
	ServerID    string         `json:"server_id"`
	ServerName  string         `json:"server_name"`
	ToolName    string         `json:"tool_name"`
	FullName    string         `json:"full_name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema,omitempty"`
}

// MCPResourceInfo describes a single resource advertised by an MCP server.
type MCPResourceInfo struct {
	ServerID    string `json:"server_id"`
	ServerName  string `json:"server_name"`
	URI         string `json:"uri"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	MimeType    string `json:"mime_type,omitempty"`
}

// MCPServerStatus captures the live connectivity and tool inventory state of one MCP server.
type MCPServerStatus struct {
	ServerID        string    `json:"server_id"`
	ServerName      string    `json:"server_name"`
	Transport       string    `json:"transport"`
	Connected       bool      `json:"connected"`
	ToolCount       int       `json:"tool_count"`
	LastError       string    `json:"last_error,omitempty"`
	ProtocolVersion string    `json:"protocol_version,omitempty"`
	ServerInfo      string    `json:"server_info,omitempty"`
	CheckedAt       time.Time `json:"checked_at,omitempty"`
}

type mcpRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *mcpRPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("JSON-RPC %d: %s", e.Code, e.Message)
}

type mcpRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

type mcpInitResult struct {
	ProtocolVersion string `json:"protocolVersion"`
	ServerInfo      struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"serverInfo"`
}

type mcpWireTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"inputSchema,omitempty"`
}

type mcpWireToolsListResult struct {
	Tools      []mcpWireTool `json:"tools"`
	NextCursor string        `json:"nextCursor,omitempty"`
}

type mcpWireResource struct {
	URI         string `json:"uri"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	MimeType    string `json:"mimeType,omitempty"`
}

type mcpWireResourcesListResult struct {
	Resources  []mcpWireResource `json:"resources"`
	NextCursor string            `json:"nextCursor,omitempty"`
}

type mcpWireResourceContent struct {
	URI      string `json:"uri,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
}

type mcpWireResourcesReadResult struct {
	Contents []mcpWireResourceContent `json:"contents"`
}

type mcpWireContentBlock struct {
	Type     string                  `json:"type"`
	Text     string                  `json:"text,omitempty"`
	Data     string                  `json:"data,omitempty"`
	MimeType string                  `json:"mimeType,omitempty"`
	Resource *mcpWireResourceContent `json:"resource,omitempty"`
}

type mcpWireCallToolResult struct {
	Content []mcpWireContentBlock `json:"content"`
	IsError bool                  `json:"isError,omitempty"`
}

type mcpServerEntry struct {
	ID          string
	Name        string
	Transport   string
	Config      appcfg.MCPServerConfig
	Fingerprint string
}

type mcpToolRoute struct {
	ServerID string
	ToolName string
}

type mcpTransportClient interface {
	ensureInitialized(ctx context.Context) (protocolVersion string, serverInfo string, err error)
	call(ctx context.Context, method string, params any) (json.RawMessage, error)
	isDead() bool
	close() error
}

// MCPBridge manages native Go MCP client connections across stdio and Streamable HTTP/SSE servers.
type MCPBridge struct {
	mu              sync.Mutex
	generation      uint64
	order           []string
	entries         map[string]mcpServerEntry
	clients         map[string]mcpTransportClient
	statuses        map[string]MCPServerStatus
	cachedTools     []MCPToolInfo
	toolRoutes      map[string]mcpToolRoute
	cacheGen        uint64
	cacheExpiresAt  time.Time
	cacheTTL        time.Duration
	discoverTimeout time.Duration
	loopbackHTTP    *http.Client
	publicHTTP      *http.Client

	closeMu       sync.Mutex
	closingCount  int
	closingIdleCh chan struct{}
}

// NewMCPBridge constructs a new MCPBridge with isolated HTTP transports and default timeouts.
func NewMCPBridge() *MCPBridge {
	return &MCPBridge{
		entries:         make(map[string]mcpServerEntry),
		clients:         make(map[string]mcpTransportClient),
		statuses:        make(map[string]MCPServerStatus),
		toolRoutes:      make(map[string]mcpToolRoute),
		cacheTTL:        mcpDiscoveryCacheTTL,
		discoverTimeout: mcpDiscoverPerServerTimeout,
		loopbackHTTP:    newMCPLoopbackHTTPClient(),
		publicHTTP:      newMCPPublicHTTPClient(),
	}
}

func newMCPLoopbackHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext:            loopbackOnlyDial,
			MaxResponseHeaderBytes: 64 << 10,
			TLSHandshakeTimeout:    10 * time.Second,
			ResponseHeaderTimeout:  60 * time.Second,
			IdleConnTimeout:        30 * time.Second,
		},
		Timeout:       120 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func newMCPPublicHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext:            publicDial,
			MaxResponseHeaderBytes: 64 << 10,
			TLSHandshakeTimeout:    12 * time.Second,
			ResponseHeaderTimeout:  60 * time.Second,
			IdleConnTimeout:        30 * time.Second,
		},
		Timeout:       120 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// SyncServers replaces the active MCP server configuration list, skipping disabled entries
// and cleanly shutting down any removed or reconfigured server sessions.
func (b *MCPBridge) SyncServers(servers []appcfg.MCPServerConfig) {
	if b == nil {
		return
	}

	nextOrder := make([]string, 0, len(servers))
	nextEntries := make(map[string]mcpServerEntry, len(servers))
	for _, raw := range servers {
		if raw.Disabled {
			continue
		}
		entry, ok := normalizeMCPServerEntry(raw)
		if !ok {
			continue
		}
		if _, dup := nextEntries[entry.ID]; dup {
			continue
		}
		nextOrder = append(nextOrder, entry.ID)
		nextEntries[entry.ID] = entry
	}

	var toClose []mcpTransportClient

	b.mu.Lock()
	changed := len(nextOrder) != len(b.order)
	if !changed {
		for i, id := range nextOrder {
			if b.order[i] != id {
				changed = true
				break
			}
			oldEntry, ok := b.entries[id]
			if !ok || oldEntry.Fingerprint != nextEntries[id].Fingerprint {
				changed = true
				break
			}
		}
	}

	if changed {
		for id, client := range b.clients {
			nextEntry, keep := nextEntries[id]
			oldEntry, hadOld := b.entries[id]
			if !keep || !hadOld || oldEntry.Fingerprint != nextEntry.Fingerprint {
				toClose = append(toClose, client)
				delete(b.clients, id)
			}
		}

		nextStatuses := make(map[string]MCPServerStatus, len(nextOrder))
		for _, id := range nextOrder {
			entry := nextEntries[id]
			if prev, ok := b.statuses[id]; ok {
				if oldEntry, hadOld := b.entries[id]; hadOld && oldEntry.Fingerprint == entry.Fingerprint {
					nextStatuses[id] = prev
					continue
				}
			}
			nextStatuses[id] = MCPServerStatus{
				ServerID:   entry.ID,
				ServerName: entry.Name,
				Transport:  entry.Transport,
			}
		}

		b.order = nextOrder
		b.entries = nextEntries
		b.statuses = nextStatuses
		b.cachedTools = nil
		b.toolRoutes = make(map[string]mcpToolRoute)
		b.cacheExpiresAt = time.Time{}
		b.generation++
	}
	b.mu.Unlock()

	b.closeClientsAsync(toClose)
}

func (b *MCPBridge) closeClientsAsync(clients []mcpTransportClient) {
	if b == nil || len(clients) == 0 {
		return
	}
	for _, c := range clients {
		if c == nil {
			continue
		}
		client := c
		b.closeMu.Lock()
		if b.closingCount == 0 {
			b.closingIdleCh = make(chan struct{})
		}
		b.closingCount++
		b.closeMu.Unlock()

		go func() {
			defer func() {
				b.closeMu.Lock()
				b.closingCount--
				if b.closingCount == 0 && b.closingIdleCh != nil {
					close(b.closingIdleCh)
					b.closingIdleCh = nil
				}
				b.closeMu.Unlock()
			}()
			_ = client.close()
		}()
	}
}

func (b *MCPBridge) waitAsyncClosers(timeout time.Duration) {
	if b == nil {
		return
	}
	b.closeMu.Lock()
	ch := b.closingIdleCh
	b.closeMu.Unlock()
	if ch == nil {
		return
	}
	if timeout <= 0 {
		<-ch
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
	}
}

// DiscoverTools queries all enabled MCP servers concurrently with bounded parallelism and a 10s
// per-server timeout, caching results for 2 minutes so repeated agent turns are instant.
func (b *MCPBridge) DiscoverTools(ctx context.Context) ([]MCPToolInfo, []MCPServerStatus) {
	if b == nil {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	b.mu.Lock()
	if len(b.order) == 0 {
		b.mu.Unlock()
		return nil, nil
	}
	now := time.Now()
	if b.cacheGen == b.generation && now.Before(b.cacheExpiresAt) {
		tools := cloneMCPToolInfos(b.cachedTools)
		statuses := b.snapshotStatusesLocked()
		b.mu.Unlock()
		return tools, statuses
	}

	gen := b.generation
	entries := make([]mcpServerEntry, 0, len(b.order))
	existingClients := make(map[string]mcpTransportClient, len(b.order))
	for _, id := range b.order {
		entries = append(entries, b.entries[id])
		if c, ok := b.clients[id]; ok && c != nil && !c.isDead() {
			existingClients[id] = c
		}
	}
	timeout := b.discoverTimeout
	if timeout <= 0 {
		timeout = mcpDiscoverPerServerTimeout
	}
	ttl := b.cacheTTL
	if ttl <= 0 {
		ttl = mcpDiscoveryCacheTTL
	}
	b.mu.Unlock()

	type serverDiscoverResult struct {
		entry      mcpServerEntry
		client     mcpTransportClient
		createdNew bool
		tools      []mcpWireTool
		status     MCPServerStatus
	}

	results := make([]serverDiscoverResult, len(entries))
	workers := min(len(entries), mcpDiscoverMaxWorkers)
	jobs := make(chan int, len(entries))
	for i := range entries {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				entry := entries[idx]
				perCtx, cancel := context.WithTimeout(ctx, timeout)

				client := existingClients[entry.ID]
				createdNew := false
				status := MCPServerStatus{
					ServerID:   entry.ID,
					ServerName: entry.Name,
					Transport:  entry.Transport,
					CheckedAt:  time.Now().UTC(),
				}

				var err error
				if client == nil {
					client, err = b.newTransportClient(entry)
					if err == nil {
						createdNew = true
					}
				}

				var wireTools []mcpWireTool
				if err == nil {
					protoVer, srvInfo, initErr := client.ensureInitialized(perCtx)
					if initErr != nil {
						err = initErr
					} else {
						status.ProtocolVersion = protoVer
						status.ServerInfo = srvInfo
						status.Connected = true
						wireTools, err = listToolsFromClient(perCtx, client)
					}
				}
				cancel()

				if err != nil {
					status.LastError = err.Error()
					if !status.Connected {
						if client != nil {
							_ = client.close()
							client = nil
						}
					}
				} else {
					status.ToolCount = len(wireTools)
				}

				results[idx] = serverDiscoverResult{
					entry:      entry,
					client:     client,
					createdNew: createdNew,
					tools:      wireTools,
					status:     status,
				}
			}
		}()
	}
	wg.Wait()

	allTools := make([]MCPToolInfo, 0, len(entries)*4)
	routes := make(map[string]mcpToolRoute, len(entries)*4)
	usedNames := make(map[string]bool, len(entries)*4)
	statusesOut := make([]MCPServerStatus, 0, len(results))

	for _, res := range results {
		statusesOut = append(statusesOut, res.status)
		for _, wt := range res.tools {
			rawToolName := strings.TrimSpace(wt.Name)
			if rawToolName == "" {
				continue
			}
			fullName := buildUniqueMCPFullName(res.entry.ID, res.entry.Name, rawToolName, usedNames)
			info := MCPToolInfo{
				ServerID:    res.entry.ID,
				ServerName:  res.entry.Name,
				ToolName:    rawToolName,
				FullName:    fullName,
				Description: strings.TrimSpace(wt.Description),
				InputSchema: cloneAnyMap(wt.InputSchema),
			}
			allTools = append(allTools, info)
			routes[fullName] = mcpToolRoute{
				ServerID: res.entry.ID,
				ToolName: rawToolName,
			}
		}
	}

	var closeExcess []mcpTransportClient
	b.mu.Lock()
	if b.generation != gen {
		for _, res := range results {
			if res.createdNew && res.client != nil {
				closeExcess = append(closeExcess, res.client)
			}
		}
		b.mu.Unlock()
		b.closeClientsAsync(closeExcess)
		return cloneMCPToolInfos(allTools), statusesOut
	}

	for _, res := range results {
		b.statuses[res.entry.ID] = res.status
		if res.client == nil {
			if existing, ok := b.clients[res.entry.ID]; ok && existing != nil && existing.isDead() {
				closeExcess = append(closeExcess, existing)
				delete(b.clients, res.entry.ID)
			}
			continue
		}
		if res.createdNew {
			if existing, ok := b.clients[res.entry.ID]; ok && existing != nil && !existing.isDead() {
				closeExcess = append(closeExcess, res.client)
			} else {
				if existing != nil {
					closeExcess = append(closeExcess, existing)
				}
				b.clients[res.entry.ID] = res.client
			}
		}
	}

	b.cachedTools = cloneMCPToolInfos(allTools)
	b.toolRoutes = routes
	b.cacheGen = gen
	if ctx.Err() == nil {
		b.cacheExpiresAt = time.Now().Add(ttl)
	} else {
		b.cacheExpiresAt = time.Time{}
	}
	finalStatuses := b.snapshotStatusesLocked()
	b.mu.Unlock()

	b.closeClientsAsync(closeExcess)

	return allTools, finalStatuses
}

// ToolDefs returns discovered MCP tools converted into provider-safe ir.ToolDef declarations
// with sanitized names matching ^[a-zA-Z0-9_-]{1,64}$ and deterministic collision deduplication.
func (b *MCPBridge) ToolDefs(ctx context.Context) []ir.ToolDef {
	if b == nil {
		return nil
	}
	tools, _ := b.DiscoverTools(ctx)
	if len(tools) == 0 {
		return nil
	}
	defs := make([]ir.ToolDef, 0, len(tools))
	used := make(map[string]bool, len(tools))
	for _, t := range tools {
		name := t.FullName
		if !isValidMCPToolName(name) || used[name] {
			name = buildUniqueMCPFullName(t.ServerID, t.ServerName, t.ToolName, used)
		} else {
			used[name] = true
		}
		schema := normalizeMCPInputSchema(t.InputSchema)
		desc := strings.TrimSpace(t.Description)
		if desc == "" {
			desc = fmt.Sprintf("MCP tool %s from server %s", t.ToolName, t.ServerName)
		}
		defs = append(defs, ir.ToolDef{
			Kind:        "function",
			Name:        name,
			Description: desc,
			InputSchema: schema,
		})
	}
	return defs
}

// CallTool invokes a discovered MCP tool by its sanitized FullName and returns bounded UTF-8 text
// (capped at 128 KiB).
func (b *MCPBridge) CallTool(ctx context.Context, fullName string, args map[string]any) (string, error) {
	if b == nil {
		return "", fmt.Errorf("mcp bridge is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	fullName = strings.TrimSpace(fullName)
	if fullName == "" {
		return "", fmt.Errorf("%w: MCP tool name is required", ErrInput)
	}

	route, ok := b.lookupRoute(fullName)
	if !ok {
		b.DiscoverTools(ctx)
		route, ok = b.lookupRoute(fullName)
		if !ok {
			return "", fmt.Errorf("unknown MCP tool %q", fullName)
		}
	}

	return b.invokeTool(ctx, fullName, route, args, nil)
}

func (b *MCPBridge) invokeTool(ctx context.Context, fullName string, route mcpToolRoute, args map[string]any, grant *ScheduledTool) (string, error) {
	if grant != nil && !b.scheduleRouteMatches(*grant, nil) {
		return "", ErrScope
	}
	client, err := b.getOrCreateClient(ctx, route.ServerID)
	if err != nil {
		b.recordServerError(route.ServerID, err)
		return "", err
	}

	if grant != nil && !b.scheduleRouteMatches(*grant, client) {
		return "", ErrScope
	}
	callArgs := args
	if callArgs == nil {
		callArgs = map[string]any{}
	}
	raw, err := client.call(ctx, "tools/call", map[string]any{
		"name":      route.ToolName,
		"arguments": callArgs,
	})
	if err != nil {
		b.recordServerError(route.ServerID, err)
		if client.isDead() {
			b.dropClient(route.ServerID, client)
		}
		return "", fmt.Errorf("mcp tools/call %s: %w", fullName, err)
	}
	b.clearServerError(route.ServerID)

	text, isErr := extractMCPCallToolOutput(raw)
	if isErr {
		preview := firstSingleLine(text, 200)
		if preview == "" {
			preview = "tool reported error"
		}
		return text, fmt.Errorf("mcp tool %s error: %s", fullName, preview)
	}
	return text, nil
}

// ListResources lists optional MCP resources from a specific server (matched by ID or Name),
// or across all enabled servers when serverKey is empty. Servers that do not implement
// resources/list are gracefully skipped without failing the call.
func (b *MCPBridge) ListResources(ctx context.Context, serverKey string) ([]MCPResourceInfo, error) {
	if b == nil {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	targets, err := b.resolveTargetEntries(serverKey)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, nil
	}

	var out []MCPResourceInfo
	var firstErr error
	for _, entry := range targets {
		client, cerr := b.getOrCreateClient(ctx, entry.ID)
		if cerr != nil {
			if firstErr == nil {
				firstErr = cerr
			}
			continue
		}
		resources, rerr := listResourcesFromClient(ctx, client, entry.ID, entry.Name)
		if rerr != nil {
			if isMCPMethodNotFound(rerr) {
				continue
			}
			if firstErr == nil {
				firstErr = rerr
			}
			continue
		}
		out = append(out, resources...)
	}
	if len(out) == 0 && firstErr != nil && strings.TrimSpace(serverKey) != "" {
		return nil, firstErr
	}
	return out, nil
}

// ReadResource reads one resource URI from the specified MCP server (matched by ID or Name),
// returning bounded UTF-8 text (capped at 128 KiB).
func (b *MCPBridge) ReadResource(ctx context.Context, serverKey, uri string) (string, error) {
	if b == nil {
		return "", fmt.Errorf("mcp bridge is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	uri = strings.TrimSpace(uri)
	if uri == "" {
		return "", fmt.Errorf("%w: resource URI is required", ErrInput)
	}
	targets, err := b.resolveTargetEntries(serverKey)
	if err != nil {
		return "", err
	}
	if len(targets) == 0 {
		return "", fmt.Errorf("no matching MCP server for %q", serverKey)
	}
	entry := targets[0]
	client, err := b.getOrCreateClient(ctx, entry.ID)
	if err != nil {
		return "", err
	}
	raw, err := client.call(ctx, "resources/read", map[string]any{"uri": uri})
	if err != nil {
		if isMCPMethodNotFound(err) {
			return "", fmt.Errorf("mcp server %s does not support resources/read", entry.Name)
		}
		return "", fmt.Errorf("mcp resources/read %s: %w", uri, err)
	}
	return extractMCPResourceReadOutput(raw), nil
}

// StatusSnapshot returns a lock-safe, deterministic copy of all configured MCP server statuses.
func (b *MCPBridge) StatusSnapshot() []MCPServerStatus {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.snapshotStatusesLocked()
}

// InvalidateCache clears the discovery TTL cache so the next DiscoverTools call re-queries servers.
func (b *MCPBridge) InvalidateCache() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.cacheExpiresAt = time.Time{}
	b.mu.Unlock()
}

// Close shuts down all active MCP sessions (including terminating all Windows Job Objects
// for stdio subprocesses) and releases idle HTTP connections.
func (b *MCPBridge) Close() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	clients := make([]mcpTransportClient, 0, len(b.clients))
	for id, c := range b.clients {
		if c != nil {
			clients = append(clients, c)
		}
		delete(b.clients, id)
	}
	for id, st := range b.statuses {
		st.Connected = false
		b.statuses[id] = st
	}
	b.cachedTools = nil
	b.toolRoutes = make(map[string]mcpToolRoute)
	b.cacheExpiresAt = time.Time{}
	b.generation++
	loopClient := b.loopbackHTTP
	pubClient := b.publicHTTP
	b.mu.Unlock()

	var (
		errMu sync.Mutex
		errs  []error
		wg    sync.WaitGroup
	)
	for _, c := range clients {
		client := c
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := client.close(); err != nil {
				errMu.Lock()
				errs = append(errs, err)
				errMu.Unlock()
			}
		}()
	}
	wg.Wait()
	b.waitAsyncClosers(5 * time.Second)
	if loopClient != nil {
		loopClient.CloseIdleConnections()
	}
	if pubClient != nil {
		pubClient.CloseIdleConnections()
	}
	return errors.Join(errs...)
}

func (b *MCPBridge) snapshotStatusesLocked() []MCPServerStatus {
	if len(b.order) == 0 {
		return nil
	}
	out := make([]MCPServerStatus, 0, len(b.order))
	for _, id := range b.order {
		if st, ok := b.statuses[id]; ok {
			out = append(out, st)
			continue
		}
		if entry, ok := b.entries[id]; ok {
			out = append(out, MCPServerStatus{
				ServerID:   entry.ID,
				ServerName: entry.Name,
				Transport:  entry.Transport,
			})
		}
	}
	return out
}

func (b *MCPBridge) lookupRoute(fullName string) (mcpToolRoute, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r, ok := b.toolRoutes[fullName]
	return r, ok
}

func (b *MCPBridge) resolveTargetEntries(serverKey string) ([]mcpServerEntry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := strings.TrimSpace(serverKey)
	if key == "" {
		out := make([]mcpServerEntry, 0, len(b.order))
		for _, id := range b.order {
			out = append(out, b.entries[id])
		}
		return out, nil
	}
	if entry, ok := b.entries[key]; ok {
		return []mcpServerEntry{entry}, nil
	}
	for _, id := range b.order {
		entry := b.entries[id]
		if strings.EqualFold(entry.ID, key) || strings.EqualFold(entry.Name, key) {
			return []mcpServerEntry{entry}, nil
		}
	}
	return nil, fmt.Errorf("unknown MCP server %q", serverKey)
}

func (b *MCPBridge) getOrCreateClient(ctx context.Context, serverID string) (mcpTransportClient, error) {
	b.mu.Lock()
	gen := b.generation
	entry, ok := b.entries[serverID]
	if !ok {
		b.mu.Unlock()
		return nil, fmt.Errorf("MCP server %q is not configured", serverID)
	}
	existing := b.clients[serverID]
	var stale mcpTransportClient
	if existing != nil && existing.isDead() {
		stale = existing
		delete(b.clients, serverID)
		existing = nil
	}
	b.mu.Unlock()

	if stale != nil {
		b.closeClientsAsync([]mcpTransportClient{stale})
	}

	client := existing
	createdNew := false
	if client == nil {
		var err error
		client, err = b.newTransportClient(entry)
		if err != nil {
			return nil, err
		}
		createdNew = true
	}

	protoVer, srvInfo, err := client.ensureInitialized(ctx)
	if err != nil {
		if createdNew {
			_ = client.close()
		}
		return nil, err
	}

	if createdNew {
		var discard mcpTransportClient
		b.mu.Lock()
		if b.generation != gen {
			discard = client
		} else if prev, exists := b.clients[serverID]; exists && prev != nil && !prev.isDead() {
			discard = client
			client = prev
		} else {
			if prev != nil {
				discard = prev
			}
			b.clients[serverID] = client
			st := b.statuses[serverID]
			st.ServerID = entry.ID
			st.ServerName = entry.Name
			st.Transport = entry.Transport
			st.Connected = true
			st.ProtocolVersion = protoVer
			st.ServerInfo = srvInfo
			st.LastError = ""
			st.CheckedAt = time.Now().UTC()
			b.statuses[serverID] = st
		}
		b.mu.Unlock()
		if discard != nil {
			b.closeClientsAsync([]mcpTransportClient{discard})
		}
	}
	return client, nil
}

func (b *MCPBridge) dropClient(serverID string, target mcpTransportClient) {
	b.mu.Lock()
	var toClose mcpTransportClient
	if cur, ok := b.clients[serverID]; ok && cur == target {
		delete(b.clients, serverID)
		toClose = cur
		if st, has := b.statuses[serverID]; has {
			st.Connected = false
			b.statuses[serverID] = st
		}
	}
	b.mu.Unlock()
	if toClose != nil {
		b.closeClientsAsync([]mcpTransportClient{toClose})
	}
}

func (b *MCPBridge) recordServerError(serverID string, err error) {
	if err == nil {
		return
	}
	b.mu.Lock()
	if st, ok := b.statuses[serverID]; ok {
		st.LastError = err.Error()
		st.CheckedAt = time.Now().UTC()
		b.statuses[serverID] = st
	}
	b.mu.Unlock()
}

func (b *MCPBridge) clearServerError(serverID string) {
	b.mu.Lock()
	if st, ok := b.statuses[serverID]; ok {
		st.Connected = true
		st.LastError = ""
		st.CheckedAt = time.Now().UTC()
		b.statuses[serverID] = st
	}
	b.mu.Unlock()
}

func (b *MCPBridge) newTransportClient(entry mcpServerEntry) (mcpTransportClient, error) {
	switch entry.Transport {
	case "stdio":
		return startMCPStdioClient(entry.Config)
	case "http", "sse":
		return newMCPHTTPClient(entry.Config, b.loopbackHTTP, b.publicHTTP)
	default:
		return nil, fmt.Errorf("unsupported MCP transport %q", entry.Transport)
	}
}

func normalizeMCPServerEntry(raw appcfg.MCPServerConfig) (mcpServerEntry, bool) {
	cfg := appcfg.MCPServerConfig{
		ID:        strings.TrimSpace(raw.ID),
		Name:      strings.TrimSpace(raw.Name),
		Transport: strings.ToLower(strings.TrimSpace(raw.Transport)),
		Command:   strings.TrimSpace(raw.Command),
		Args:      slices.Clone(raw.Args),
		URL:       strings.TrimSpace(raw.URL),
		Disabled:  raw.Disabled,
	}
	if len(raw.Env) > 0 {
		cfg.Env = make(map[string]string, len(raw.Env))
		for k, v := range raw.Env {
			cfg.Env[k] = v
		}
	}
	if len(raw.Headers) > 0 {
		cfg.Headers = make(map[string]string, len(raw.Headers))
		for k, v := range raw.Headers {
			cfg.Headers[k] = v
		}
	}

	if cfg.Transport == "" {
		if cfg.URL != "" {
			cfg.Transport = "http"
		} else if cfg.Command != "" {
			cfg.Transport = "stdio"
		}
	}

	id := cfg.ID
	if id == "" {
		id = cfg.Name
	}
	if id == "" {
		return mcpServerEntry{}, false
	}
	name := cfg.Name
	if name == "" {
		name = id
	}
	cfg.ID = id
	cfg.Name = name

	return mcpServerEntry{
		ID:          id,
		Name:        name,
		Transport:   cfg.Transport,
		Config:      cfg,
		Fingerprint: mcpServerFingerprint(cfg),
	}, true
}

func mcpServerFingerprint(cfg appcfg.MCPServerConfig) string {
	h := sha256.New()
	write := func(s string) {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	write(cfg.ID)
	write(cfg.Name)
	write(cfg.Transport)
	write(cfg.Command)
	write(cfg.URL)
	for _, arg := range cfg.Args {
		write("arg:" + arg)
	}
	if len(cfg.Env) > 0 {
		keys := make([]string, 0, len(cfg.Env))
		for k := range cfg.Env {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			write("env:" + k + "=" + cfg.Env[k])
		}
	}
	if len(cfg.Headers) > 0 {
		keys := make([]string, 0, len(cfg.Headers))
		for k := range cfg.Headers {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			write("hdr:" + k + "=" + cfg.Headers[k])
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// --- Stdio JSON-RPC 2.0 Transport ---

type mcpStdioReply struct {
	resp mcpRPCResponse
	err  error
}

type mcpStdioPending struct {
	reqID json.RawMessage
	ch    chan mcpStdioReply
}

type mcpStdioClient struct {
	proc      *mcpStdioProcess
	stdin     io.WriteCloser
	stdout    io.ReadCloser
	stderrBuf *cappedBuffer

	initMu          sync.Mutex
	initialized     bool
	protocolVersion string
	serverInfo      string

	writeSem chan struct{}
	nextID   atomic.Int64

	pendMu  sync.Mutex
	pending map[string]mcpStdioPending
	dead    bool
	exitErr error

	doneCh    chan struct{}
	abortOnce sync.Once
	closeOnce sync.Once
}

func startMCPStdioClient(cfg appcfg.MCPServerConfig) (*mcpStdioClient, error) {
	cmdName := strings.TrimSpace(cfg.Command)
	if cmdName == "" {
		return nil, fmt.Errorf("stdio MCP server %q is missing command", cfg.Name)
	}
	if strings.IndexByte(cmdName, 0) >= 0 {
		return nil, fmt.Errorf("%w: invalid MCP command", ErrInput)
	}

	env := buildSafeMCPEnv(os.Environ(), cfg.Env)
	stderrBuf := &cappedBuffer{limit: 8 << 10}
	proc, err := startMCPStdioProcess(cmdName, cfg.Args, env, stderrBuf)
	if err != nil {
		return nil, err
	}

	c := &mcpStdioClient{
		proc:      proc,
		stdin:     proc.stdin,
		stdout:    proc.stdout,
		stderrBuf: stderrBuf,
		writeSem:  make(chan struct{}, 1),
		pending:   make(map[string]mcpStdioPending),
		doneCh:    make(chan struct{}),
	}
	go c.runLifecycle()
	return c, nil
}

func (c *mcpStdioClient) pid() int {
	if c == nil || c.proc == nil {
		return 0
	}
	return c.proc.pid()
}

func (c *mcpStdioClient) getWriteSem() chan struct{} {
	c.pendMu.Lock()
	if c.writeSem == nil {
		c.writeSem = make(chan struct{}, 1)
	}
	sem := c.writeSem
	c.pendMu.Unlock()
	return sem
}

func (c *mcpStdioClient) runLifecycle() {
	defer close(c.doneCh)

	readErr := c.readLoop()
	var waitErr error
	if c.proc != nil {
		waitErr = c.proc.wait()
		c.proc.close()
	}

	finalErr := readErr
	if finalErr == nil || errors.Is(finalErr, io.EOF) {
		if waitErr != nil {
			finalErr = fmt.Errorf("mcp stdio process exited: %w", waitErr)
		} else {
			finalErr = io.EOF
		}
	}
	if c.stderrBuf != nil {
		if stderrMsg := strings.TrimSpace(c.stderrBuf.String()); stderrMsg != "" {
			finalErr = fmt.Errorf("%w (stderr: %s)", finalErr, firstSingleLine(stderrMsg, 180))
		}
	}

	c.pendMu.Lock()
	c.dead = true
	if c.exitErr == nil {
		c.exitErr = finalErr
	}
	errToSend := c.exitErr
	for id, pend := range c.pending {
		delete(c.pending, id)
		pend.ch <- mcpStdioReply{err: errToSend}
		close(pend.ch)
	}
	c.pendMu.Unlock()
}

func (c *mcpStdioClient) readLoop() error {
	br := bufio.NewReaderSize(c.stdout, 64<<10)
	for {
		line, err := readBoundedLine(br, mcpMaxRawResponseBytes)
		if len(line) > 0 {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(strings.ToLower(trimmed), "content-length:") {
				lenStr := strings.TrimSpace(trimmed[len("content-length:"):])
				n, convErr := strconv.Atoi(lenStr)
				if convErr == nil && n > 0 && n <= mcpMaxRawResponseBytes {
					headerErr := drainContentLengthHeaders(br)
					if headerErr != nil {
						return headerErr
					}
					payload := make([]byte, n)
					if _, rErr := io.ReadFull(br, payload); rErr != nil {
						return rErr
					}
					c.dispatchPayload(payload)
				}
			} else if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
				c.dispatchPayload([]byte(trimmed))
			}
		}
		if err != nil {
			if errors.Is(err, errMCPLineTooLong) {
				continue
			}
			return err
		}
	}
}

var errMCPLineTooLong = errors.New("mcp stdio line exceeds maximum size")

func readBoundedLine(br *bufio.Reader, maxBytes int) (string, error) {
	var buf bytes.Buffer
	exceeded := false
	for {
		frag, err := br.ReadSlice('\n')
		if !exceeded {
			if buf.Len()+len(frag) > maxBytes {
				exceeded = true
				buf.Reset()
			} else {
				_, _ = buf.Write(frag)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if exceeded {
			if err != nil && !errors.Is(err, io.EOF) {
				return "", err
			}
			return "", errMCPLineTooLong
		}
		return buf.String(), err
	}
}

func drainContentLengthHeaders(br *bufio.Reader) error {
	for {
		hdr, err := readBoundedLine(br, 16<<10)
		if strings.TrimSpace(hdr) == "" {
			if err != nil && !errors.Is(err, io.EOF) {
				return err
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (c *mcpStdioClient) dispatchPayload(payload []byte) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return
	}
	if trimmed[0] == '[' {
		var batch []mcpRPCResponse
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			return
		}
		for _, msg := range batch {
			c.deliverResponse(msg)
		}
		return
	}
	var msg mcpRPCResponse
	if err := json.Unmarshal(trimmed, &msg); err != nil {
		return
	}
	c.deliverResponse(msg)
}

func (c *mcpStdioClient) deliverResponse(msg mcpRPCResponse) {
	if strings.TrimSpace(msg.Method) != "" {
		return
	}
	if len(bytes.TrimSpace(msg.Result)) == 0 && msg.Error == nil {
		return
	}
	c.pendMu.Lock()
	var matchedCh chan mcpStdioReply
	for key, pend := range c.pending {
		if jsonRPCIDEqual(msg.ID, pend.reqID) {
			matchedCh = pend.ch
			delete(c.pending, key)
			break
		}
	}
	c.pendMu.Unlock()
	if matchedCh != nil {
		matchedCh <- mcpStdioReply{resp: msg}
		close(matchedCh)
	}
}

// abort tears down a wedged or canceled stdio transport immediately without blocking.
func (c *mcpStdioClient) abort(cause error) {
	if c == nil {
		return
	}
	if cause == nil {
		cause = errors.New("mcp stdio transport aborted")
	}

	c.pendMu.Lock()
	c.dead = true
	if c.exitErr == nil {
		c.exitErr = cause
	}
	errToSend := c.exitErr
	for id, pend := range c.pending {
		delete(c.pending, id)
		pend.ch <- mcpStdioReply{err: errToSend}
		close(pend.ch)
	}
	c.pendMu.Unlock()

	c.abortOnce.Do(func() {
		if c.proc != nil {
			c.proc.terminate()
		}
		if c.stdin != nil {
			cancelStdioFileIO(c.stdin)
			_ = c.stdin.Close()
		}
		if c.stdout != nil {
			cancelStdioFileIO(c.stdout)
			_ = c.stdout.Close()
		}
	})
}

func (c *mcpStdioClient) writeMessage(ctx context.Context, msg mcpRPCRequest) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.stdin == nil {
		return io.ErrClosedPipe
	}

	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	sem := c.getWriteSem()
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		c.abort(ctx.Err())
		return ctx.Err()
	}

	writeDone := make(chan error, 1)
	go func() {
		defer func() { <-sem }()
		_, werr := c.stdin.Write(raw)
		writeDone <- werr
	}()

	select {
	case werr := <-writeDone:
		return werr
	case <-ctx.Done():
		c.abort(ctx.Err())
		return ctx.Err()
	}
}

func (c *mcpStdioClient) ensureInitialized(ctx context.Context) (string, string, error) {
	c.initMu.Lock()
	defer c.initMu.Unlock()
	if c.initialized && !c.isDead() {
		return c.protocolVersion, c.serverInfo, nil
	}
	resBytes, err := c.call(ctx, "initialize", mcpInitializeParams())
	if err != nil {
		c.initialized = false
		c.protocolVersion = ""
		c.serverInfo = ""
		return "", "", err
	}
	protoVer, srvInfo := parseMCPInitMetadata(resBytes)
	if protoVer == "" {
		protoVer = mcpProtocolVersion
	}
	if err := c.writeMessage(ctx, mcpRPCRequest{
		JSONRPC: "2.0",
		Method:  "notifications/initialized",
		Params:  map[string]any{},
	}); err != nil {
		c.initialized = false
		c.protocolVersion = ""
		c.serverInfo = ""
		c.abort(err)
		return "", "", fmt.Errorf("mcp notifications/initialized: %w", err)
	}
	c.protocolVersion = protoVer
	c.serverInfo = srvInfo
	c.initialized = true
	return protoVer, srvInfo, nil
}

func (c *mcpStdioClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	idNum := c.nextID.Add(1)
	idKey := strconv.FormatInt(idNum, 10)
	reqID := json.RawMessage(idKey)
	ch := make(chan mcpStdioReply, 1)

	c.pendMu.Lock()
	if c.dead {
		err := c.exitErr
		c.pendMu.Unlock()
		if err == nil {
			err = io.EOF
		}
		return nil, err
	}
	if c.pending == nil {
		c.pending = make(map[string]mcpStdioPending)
	}
	c.pending[idKey] = mcpStdioPending{reqID: reqID, ch: ch}
	c.pendMu.Unlock()

	if err := c.writeMessage(ctx, mcpRPCRequest{
		JSONRPC: "2.0",
		ID:      idNum,
		Method:  method,
		Params:  params,
	}); err != nil {
		c.pendMu.Lock()
		delete(c.pending, idKey)
		c.pendMu.Unlock()
		return nil, err
	}

	select {
	case <-ctx.Done():
		c.pendMu.Lock()
		delete(c.pending, idKey)
		c.pendMu.Unlock()
		return nil, ctx.Err()
	case reply, ok := <-ch:
		if !ok {
			return nil, io.EOF
		}
		if reply.err != nil {
			return nil, reply.err
		}
		if reply.resp.Error != nil {
			return nil, reply.resp.Error
		}
		return reply.resp.Result, nil
	}
}

func (c *mcpStdioClient) isDead() bool {
	if c == nil {
		return true
	}
	c.pendMu.Lock()
	dead := c.dead
	c.pendMu.Unlock()
	return dead
}

func (c *mcpStdioClient) close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		if c.proc != nil {
			c.proc.terminate()
		}
		if c.stdin != nil {
			cancelStdioFileIO(c.stdin)
			_ = c.stdin.Close()
		}

		if c.doneCh != nil {
			select {
			case <-c.doneCh:
			case <-time.After(1500 * time.Millisecond):
				if c.stdout != nil {
					cancelStdioFileIO(c.stdout)
					_ = c.stdout.Close()
				}
				select {
				case <-c.doneCh:
				case <-time.After(500 * time.Millisecond):
				}
			}
		}
		if c.proc != nil {
			c.proc.close()
		}
	})
	return nil
}

// buildSafeMCPEnv constructs a filtered environment containing only safe OS essentials
// plus explicitly configured cfg.Env overrides, stripping unrelated secrets (AWS/OpenAI/Anthropic/GitHub keys).
func buildSafeMCPEnv(hostEnv []string, explicit map[string]string) []string {
	allowedBase := map[string]bool{
		"PATH": true, "PATHEXT": true, "SYSTEMROOT": true, "WINDIR": true,
		"COMSPEC": true, "TEMP": true, "TMP": true, "TMPDIR": true,
		"HOME": true, "USERPROFILE": true, "HOMEDRIVE": true, "HOMEPATH": true,
		"APPDATA": true, "LOCALAPPDATA": true, "PROGRAMDATA": true, "PROGRAMFILES": true,
		"PROGRAMFILES(X86)": true, "COMMONPROGRAMFILES": true, "COMMONPROGRAMFILES(X86)": true,
		"SYSTEMDRIVE": true, "OS": true, "COMPUTERNAME": true, "USERNAME": true,
		"USER": true, "LOGNAME": true, "SHELL": true,
		"NUMBER_OF_PROCESSORS": true, "PROCESSOR_ARCHITECTURE": true,
		"XDG_CONFIG_HOME": true, "XDG_CACHE_HOME": true, "XDG_DATA_HOME": true, "XDG_RUNTIME_DIR": true,
		"LANG": true, "LC_ALL": true, "LC_CTYPE": true, "TERM": true, "COLORTERM": true,
		"NO_COLOR": true, "TZ": true,
		"SSL_CERT_FILE": true, "SSL_CERT_DIR": true, "NODE_EXTRA_CA_CERTS": true,
		"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true, "ALL_PROXY": true,
		"NVM_HOME": true, "NVM_SYMLINK": true, "NODE_PATH": true, "PNPM_HOME": true,
		"UV_CACHE_DIR": true, "PIP_INDEX_URL": true, "NPM_CONFIG_REGISTRY": true,
		"GOCACHE": true, "GOPATH": true, "GOROOT": true,
	}

	keyOrder := make([]string, 0, 32)
	keyActual := make(map[string]string, 32)
	values := make(map[string]string, 32)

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
		if envValueHasEmbeddedCreds(v) {
			continue
		}
		if _, exists := keyActual[up]; !exists {
			keyOrder = append(keyOrder, up)
		}
		keyActual[up] = k
		values[up] = v
	}

	if len(explicit) > 0 {
		expKeys := make([]string, 0, len(explicit))
		for k := range explicit {
			expKeys = append(expKeys, k)
		}
		slices.Sort(expKeys)
		for _, k := range expKeys {
			cleanK := strings.TrimSpace(k)
			if cleanK == "" || strings.ContainsAny(cleanK, "=\x00\r\n") {
				continue
			}
			v := explicit[k]
			if strings.IndexByte(v, 0) >= 0 {
				continue
			}
			up := strings.ToUpper(cleanK)
			if _, exists := keyActual[up]; !exists {
				keyOrder = append(keyOrder, up)
			}
			keyActual[up] = cleanK
			values[up] = v
		}
	}

	out := make([]string, 0, len(keyOrder))
	for _, up := range keyOrder {
		out = append(out, keyActual[up]+"="+values[up])
	}
	return out
}

func envValueHasEmbeddedCreds(v string) bool {
	tr := strings.TrimSpace(v)
	if tr == "" {
		return false
	}
	if strings.Contains(tr, "://") {
		u, err := url.Parse(tr)
		if err != nil {
			return strings.Contains(tr, "@")
		}
		return u.User != nil
	}
	if strings.Contains(tr, "@") {
		if u, err := url.Parse("http://" + tr); err == nil && u.User != nil && strings.TrimSpace(u.Hostname()) != "" {
			return true
		}
	}
	return false
}

// --- Streamable HTTP / SSE JSON-RPC 2.0 Transport ---

type mcpHTTPClient struct {
	endpoint   string
	headers    map[string]string
	httpClient *http.Client

	initMu          sync.Mutex
	mu              sync.Mutex
	sessionID       string
	initialized     bool
	protocolVersion string
	serverInfo      string
	nextID          atomic.Int64
}

func validateMCPServerURL(raw string) (*url.URL, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 4096 || !utf8.ValidString(raw) || strings.ContainsAny(raw, "\\\r\n\t\x00") {
		return nil, false, fmt.Errorf("%w: invalid MCP URL", ErrTarget)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || strings.HasSuffix(u.Host, ":") {
		return nil, false, fmt.Errorf("%w: malformed MCP URL", ErrTarget)
	}
	if port := u.Port(); port != "" {
		if n, perr := strconv.ParseUint(port, 10, 16); perr != nil || n == 0 {
			return nil, false, fmt.Errorf("%w: invalid MCP URL port", ErrTarget)
		}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	isLoopback := host == "localhost"
	if !isLoopback {
		if ip, perr := netip.ParseAddr(host); perr == nil && ip.Zone() == "" && ip.Unmap().IsLoopback() {
			isLoopback = true
		}
	}
	if isLoopback {
		if u.Scheme != "http" && u.Scheme != "https" {
			return nil, false, fmt.Errorf("%w: loopback MCP URL must use http:// or https://", ErrTarget)
		}
		return u, true, nil
	}
	if u.Scheme != "https" {
		return nil, false, fmt.Errorf("%w: remote MCP URL must use https://", ErrTarget)
	}
	pub, err := publicURL(raw)
	if err != nil {
		return nil, false, fmt.Errorf("%w: remote MCP URL must target a public https:// host", ErrTarget)
	}
	return pub, false, nil
}

func newMCPHTTPClient(cfg appcfg.MCPServerConfig, loopbackHTTP, publicHTTP *http.Client) (*mcpHTTPClient, error) {
	parsed, isLoopback, err := validateMCPServerURL(cfg.URL)
	if err != nil {
		return nil, err
	}
	hc := publicHTTP
	if isLoopback {
		hc = loopbackHTTP
	}
	if hc == nil {
		if isLoopback {
			hc = newMCPLoopbackHTTPClient()
		} else {
			hc = newMCPPublicHTTPClient()
		}
	}
	hdrs := make(map[string]string, len(cfg.Headers))
	for k, v := range cfg.Headers {
		ck := strings.TrimSpace(k)
		if ck == "" || strings.ContainsAny(ck, "\r\n:\x00") || strings.ContainsAny(v, "\r\n\x00") {
			continue
		}
		hdrs[ck] = v
	}
	return &mcpHTTPClient{
		endpoint:   parsed.String(),
		headers:    hdrs,
		httpClient: hc,
	}, nil
}

func (c *mcpHTTPClient) ensureInitialized(ctx context.Context) (string, string, error) {
	c.initMu.Lock()
	defer c.initMu.Unlock()
	c.mu.Lock()
	if c.initialized {
		pv, si := c.protocolVersion, c.serverInfo
		c.mu.Unlock()
		return pv, si, nil
	}
	c.mu.Unlock()

	resBytes, err := c.doRPC(ctx, "initialize", mcpInitializeParams(), false)
	if err != nil {
		c.resetSession()
		return "", "", err
	}
	protoVer, srvInfo := parseMCPInitMetadata(resBytes)
	if protoVer == "" {
		protoVer = mcpProtocolVersion
	}

	// Store negotiated protocolVersion BEFORE sending notifications/initialized
	// so every post-initialize HTTP request carries MCP-Protocol-Version.
	c.mu.Lock()
	c.protocolVersion = protoVer
	c.serverInfo = srvInfo
	c.mu.Unlock()

	if err := c.postNotification(ctx, "notifications/initialized", map[string]any{}); err != nil {
		c.resetSession()
		return "", "", fmt.Errorf("mcp notifications/initialized: %w", err)
	}

	c.mu.Lock()
	c.initialized = true
	c.mu.Unlock()
	return protoVer, srvInfo, nil
}

func (c *mcpHTTPClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	initialized := c.initialized
	c.mu.Unlock()
	if !initialized {
		if _, _, err := c.ensureInitialized(ctx); err != nil {
			return nil, err
		}
	}
	return c.doRPC(ctx, method, params, true)
}

func (c *mcpHTTPClient) doRPC(ctx context.Context, method string, params any, allowReinit bool) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	idNum := c.nextID.Add(1)
	reqID := json.RawMessage(strconv.FormatInt(idNum, 10))
	payload := mcpRPCRequest{
		JSONRPC: "2.0",
		ID:      idNum,
		Method:  method,
		Params:  params,
	}

	resp, statusCode, err := c.postJSONRPC(ctx, payload, reqID)
	if err != nil {
		// Per MCP Streamable HTTP spec, HTTP 404/410 on an existing session indicates expiration.
		if allowReinit && (statusCode == http.StatusNotFound || statusCode == http.StatusGone) && c.hasSession() {
			c.resetSession()
			if _, _, initErr := c.ensureInitialized(ctx); initErr == nil {
				return c.doRPC(ctx, method, params, false)
			}
		}
		return nil, err
	}
	if resp == nil {
		return nil, fmt.Errorf("mcp HTTP response for %s was empty", method)
	}
	if resp.Error != nil {
		return nil, resp.Error
	}
	return resp.Result, nil
}

func (c *mcpHTTPClient) hasSession() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessionID != ""
}

func (c *mcpHTTPClient) resetSession() {
	c.mu.Lock()
	c.sessionID = ""
	c.protocolVersion = ""
	c.serverInfo = ""
	c.initialized = false
	c.mu.Unlock()
}

func (c *mcpHTTPClient) applyRequestHeaders(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	c.mu.Lock()
	sid := c.sessionID
	protoVer := c.protocolVersion
	c.mu.Unlock()
	if sid != "" {
		req.Header.Set("Mcp-Session-Id", sid)
	}
	if protoVer != "" {
		req.Header.Set("MCP-Protocol-Version", protoVer)
	}
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
}

func (c *mcpHTTPClient) postJSONRPC(ctx context.Context, payload mcpRPCRequest, reqID json.RawMessage) (*mcpRPCResponse, int, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, 0, err
	}
	c.applyRequestHeaders(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	if nextSID := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); nextSID != "" {
		c.mu.Lock()
		c.sessionID = nextSID
		c.mu.Unlock()
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		msg := firstSingleLine(string(raw), 180)
		if msg != "" {
			return nil, resp.StatusCode, fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
		}
		return nil, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		parsed, parseErr := readMCPSSEResponseStream(ctx, resp.Body, resp.Body, reqID)
		return parsed, resp.StatusCode, parseErr
	}

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, mcpMaxRawResponseBytes))
	if readErr != nil {
		return nil, resp.StatusCode, readErr
	}

	parsed, parseErr := decodeMCPHTTPResponse(ctx, resp.Header.Get("Content-Type"), raw, reqID)
	return parsed, resp.StatusCode, parseErr
}

func (c *mcpHTTPClient) postNotification(ctx context.Context, method string, params any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	bodyBytes, err := json.Marshal(mcpRPCRequest{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	c.applyRequestHeaders(req)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		msg := firstSingleLine(string(raw), 180)
		if msg != "" {
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	if nextSID := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); nextSID != "" {
		c.mu.Lock()
		c.sessionID = nextSID
		c.mu.Unlock()
	}
	if !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8<<10))
	}
	return nil
}

func (c *mcpHTTPClient) isDead() bool { return false }
func (c *mcpHTTPClient) close() error { return nil }

func decodeMCPHTTPResponse(ctx context.Context, contentType string, raw []byte, reqID json.RawMessage) (*mcpRPCResponse, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	ct := strings.ToLower(contentType)
	isSSE := strings.Contains(ct, "text/event-stream") ||
		bytes.HasPrefix(trimmed, []byte("event:")) ||
		bytes.HasPrefix(trimmed, []byte("data:")) ||
		bytes.HasPrefix(trimmed, []byte(":"))

	if isSSE {
		return readMCPSSEResponseStream(ctx, nil, bytes.NewReader(trimmed), reqID)
	}

	if trimmed[0] == '[' {
		var batch []mcpRPCResponse
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			return nil, fmt.Errorf("decode mcp JSON-RPC batch: %w", err)
		}
		return selectMatchingRPCResponse(batch, reqID)
	}

	var single mcpRPCResponse
	if err := json.Unmarshal(trimmed, &single); err != nil {
		return nil, fmt.Errorf("decode mcp JSON-RPC response: %w", err)
	}
	if strings.TrimSpace(single.Method) != "" {
		return nil, fmt.Errorf("mcp JSON-RPC response was unexpected notification/request %q", single.Method)
	}
	if !jsonRPCIDEqual(single.ID, reqID) {
		return nil, fmt.Errorf("mcp JSON-RPC response ID mismatch: got %s, want %s", formatRPCIDForError(single.ID), formatRPCIDForError(reqID))
	}
	return &single, nil
}

// readMCPSSEResponseStream incrementally reads an SSE stream line-by-line (bounded per event),
// ignoring server notifications and non-matching responses, and returns immediately once
// a JSON-RPC response matching reqID arrives without waiting for stream EOF.
func readMCPSSEResponseStream(ctx context.Context, body io.Closer, r io.Reader, reqID json.RawMessage) (*mcpRPCResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	stopCancel := context.AfterFunc(ctx, func() {
		if body != nil {
			_ = body.Close()
		}
	})
	defer stopCancel()

	br := bufio.NewReaderSize(r, 16<<10)
	var (
		dataLines  []string
		eventBytes int
		oversized  bool
	)

	flushEvent := func() *mcpRPCResponse {
		if oversized {
			dataLines = dataLines[:0]
			eventBytes = 0
			oversized = false
			return nil
		}
		if len(dataLines) == 0 {
			return nil
		}
		chunk := strings.TrimSpace(strings.Join(dataLines, "\n"))
		dataLines = dataLines[:0]
		eventBytes = 0
		if chunk == "" || chunk == "[DONE]" {
			return nil
		}
		if strings.HasPrefix(chunk, "[") {
			var batch []mcpRPCResponse
			if err := json.Unmarshal([]byte(chunk), &batch); err == nil {
				for i := range batch {
					if isMatchingJSONRPCResponse(batch[i], reqID) {
						cp := batch[i]
						return &cp
					}
				}
			}
			return nil
		}
		var item mcpRPCResponse
		if err := json.Unmarshal([]byte(chunk), &item); err == nil {
			if isMatchingJSONRPCResponse(item, reqID) {
				return &item
			}
		}
		return nil
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rawLine, err := readBoundedLine(br, mcpMaxRawResponseBytes)
		if errors.Is(err, errMCPLineTooLong) {
			oversized = true
			dataLines = dataLines[:0]
			eventBytes = 0
			continue
		}
		if len(rawLine) > 0 {
			line := strings.TrimSuffix(rawLine, "\n")
			line = strings.TrimSuffix(line, "\r")
			if line == "" {
				if matched := flushEvent(); matched != nil {
					return matched, nil
				}
			} else if !strings.HasPrefix(line, ":") {
				if rest, ok := strings.CutPrefix(line, "data:"); ok {
					rest = strings.TrimPrefix(rest, " ")
					if !oversized {
						if eventBytes+len(rest)+1 > mcpMaxRawResponseBytes {
							oversized = true
							dataLines = dataLines[:0]
							eventBytes = 0
						} else {
							dataLines = append(dataLines, rest)
							eventBytes += len(rest) + 1
						}
					}
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if matched := flushEvent(); matched != nil {
					return matched, nil
				}
				return nil, fmt.Errorf("mcp SSE response ended without matching JSON-RPC id %s", formatRPCIDForError(reqID))
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, err
		}
	}
}

func isMatchingJSONRPCResponse(msg mcpRPCResponse, reqID json.RawMessage) bool {
	if strings.TrimSpace(msg.Method) != "" {
		return false
	}
	if len(bytes.TrimSpace(msg.Result)) == 0 && msg.Error == nil {
		return false
	}
	return jsonRPCIDEqual(msg.ID, reqID)
}

func selectMatchingRPCResponse(candidates []mcpRPCResponse, reqID json.RawMessage) (*mcpRPCResponse, error) {
	if len(candidates) == 0 {
		return nil, fmt.Errorf("mcp response batch was empty")
	}
	for i := range candidates {
		if isMatchingJSONRPCResponse(candidates[i], reqID) {
			cp := candidates[i]
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("mcp JSON-RPC batch response did not contain matching id %s", formatRPCIDForError(reqID))
}

// jsonRPCIDEqual compares two JSON-RPC 2.0 IDs with canonical string and number normalization.
// Missing or null IDs never match.
func jsonRPCIDEqual(a, b json.RawMessage) bool {
	ta := bytes.TrimSpace(a)
	tb := bytes.TrimSpace(b)
	if len(ta) == 0 || len(tb) == 0 || bytes.Equal(ta, []byte("null")) || bytes.Equal(tb, []byte("null")) {
		return false
	}
	if ta[0] == '"' || tb[0] == '"' {
		if ta[0] != '"' || tb[0] != '"' {
			return false
		}
		var sa, sb string
		if json.Unmarshal(ta, &sa) != nil || json.Unmarshal(tb, &sb) != nil {
			return false
		}
		return sa == sb
	}
	if (ta[0] != '-' && (ta[0] < '0' || ta[0] > '9')) || (tb[0] != '-' && (tb[0] < '0' || tb[0] > '9')) {
		return false
	}
	var na, nb json.Number
	decA := json.NewDecoder(bytes.NewReader(ta))
	decA.UseNumber()
	decB := json.NewDecoder(bytes.NewReader(tb))
	decB.UseNumber()
	if err := decA.Decode(&na); err != nil || decA.More() {
		return false
	}
	if err := decB.Decode(&nb); err != nil || decB.More() {
		return false
	}
	if ia, errA := na.Int64(); errA == nil {
		if ib, errB := nb.Int64(); errB == nil {
			return ia == ib
		}
	}
	fa, errA := na.Float64()
	fb, errB := nb.Float64()
	return errA == nil && errB == nil && fa == fb
}

func formatRPCIDForError(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return "<missing>"
	}
	return s
}

// --- Shared Protocol Helpers ---

func mcpInitializeParams() map[string]any {
	return map[string]any{
		"protocolVersion": mcpClientProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    mcpClientName,
			"version": mcpClientVersion,
		},
	}
}

func parseMCPInitMetadata(raw json.RawMessage) (string, string) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", ""
	}
	var res mcpInitResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", ""
	}
	protoVer := strings.TrimSpace(res.ProtocolVersion)
	srvInfo := strings.TrimSpace(res.ServerInfo.Name)
	if ver := strings.TrimSpace(res.ServerInfo.Version); ver != "" {
		if srvInfo != "" {
			srvInfo += " " + ver
		} else {
			srvInfo = ver
		}
	}
	return protoVer, srvInfo
}

func listToolsFromClient(ctx context.Context, client mcpTransportClient) ([]mcpWireTool, error) {
	var all []mcpWireTool
	seenCursors := make(map[string]bool)
	cursor := ""

	for page := 0; page < mcpMaxPaginationPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := client.call(ctx, "tools/list", params)
		if err != nil {
			if page == 0 {
				return nil, err
			}
			break
		}
		var list mcpWireToolsListResult
		if err := json.Unmarshal(raw, &list); err != nil {
			if page == 0 {
				return nil, fmt.Errorf("decode tools/list: %w", err)
			}
			break
		}
		all = append(all, list.Tools...)
		if len(all) >= mcpMaxToolsPerServer {
			all = all[:mcpMaxToolsPerServer]
			break
		}
		next := strings.TrimSpace(list.NextCursor)
		if next == "" || seenCursors[next] {
			break
		}
		seenCursors[next] = true
		cursor = next
	}
	return all, nil
}

func listResourcesFromClient(ctx context.Context, client mcpTransportClient, serverID, serverName string) ([]MCPResourceInfo, error) {
	var all []MCPResourceInfo
	seenCursors := make(map[string]bool)
	cursor := ""

	for page := 0; page < mcpMaxPaginationPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := client.call(ctx, "resources/list", params)
		if err != nil {
			if page == 0 {
				return nil, err
			}
			break
		}
		var list mcpWireResourcesListResult
		if err := json.Unmarshal(raw, &list); err != nil {
			if page == 0 {
				return nil, fmt.Errorf("decode resources/list: %w", err)
			}
			break
		}
		for _, r := range list.Resources {
			uri := strings.TrimSpace(r.URI)
			if uri == "" {
				continue
			}
			all = append(all, MCPResourceInfo{
				ServerID:    serverID,
				ServerName:  serverName,
				URI:         uri,
				Name:        strings.TrimSpace(r.Name),
				Description: strings.TrimSpace(r.Description),
				MimeType:    strings.TrimSpace(r.MimeType),
			})
		}
		next := strings.TrimSpace(list.NextCursor)
		if next == "" || seenCursors[next] {
			break
		}
		seenCursors[next] = true
		cursor = next
	}
	return all, nil
}

func extractMCPCallToolOutput(raw json.RawMessage) (string, bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", false
	}
	var res mcpWireCallToolResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return capMCPOutput(string(bytes.TrimSpace(raw))), false
	}
	if len(res.Content) == 0 {
		if res.IsError {
			return "MCP tool returned an empty error result.", true
		}
		return "", false
	}

	var parts []string
	for _, blk := range res.Content {
		switch strings.ToLower(strings.TrimSpace(blk.Type)) {
		case "text":
			if blk.Text != "" {
				parts = append(parts, blk.Text)
			}
		case "resource":
			if blk.Resource != nil {
				if formatted := formatMCPResourceContent(*blk.Resource); formatted != "" {
					parts = append(parts, formatted)
				}
			}
		case "image", "audio":
			mt := strings.TrimSpace(blk.MimeType)
			if mt == "" {
				mt = "application/octet-stream"
			}
			parts = append(parts, fmt.Sprintf("[%s: %s, %d bytes base64]", blk.Type, mt, len(blk.Data)))
		default:
			if blk.Text != "" {
				parts = append(parts, blk.Text)
			} else if blk.Resource != nil {
				if formatted := formatMCPResourceContent(*blk.Resource); formatted != "" {
					parts = append(parts, formatted)
				}
			}
		}
	}
	joined := strings.Join(parts, "\n\n")
	return capMCPOutput(joined), res.IsError
}

func extractMCPResourceReadOutput(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ""
	}
	var res mcpWireResourcesReadResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return capMCPOutput(string(bytes.TrimSpace(raw)))
	}
	var parts []string
	for _, item := range res.Contents {
		if formatted := formatMCPResourceContent(item); formatted != "" {
			parts = append(parts, formatted)
		}
	}
	return capMCPOutput(strings.Join(parts, "\n\n"))
}

func formatMCPResourceContent(item mcpWireResourceContent) string {
	uri := strings.TrimSpace(item.URI)
	if item.Text != "" {
		if uri != "" {
			return fmt.Sprintf("[resource: %s]\n%s", uri, item.Text)
		}
		return item.Text
	}
	if item.Blob != "" {
		mt := strings.TrimSpace(item.MimeType)
		if mt == "" {
			mt = "application/octet-stream"
		}
		if uri != "" {
			return fmt.Sprintf("[binary resource: %s (%s, %d bytes base64)]", uri, mt, len(item.Blob))
		}
		return fmt.Sprintf("[binary resource: %s, %d bytes base64]", mt, len(item.Blob))
	}
	return ""
}

func capMCPOutput(s string) string {
	s = strings.ToValidUTF8(s, "\ufffd")
	if len(s) <= mcpMaxToolOutputBytes {
		return s
	}
	const notice = "\n... [output truncated at 128 KiB]"
	budget := mcpMaxToolOutputBytes - len(notice)
	if budget < 0 {
		budget = 0
	}
	return capUTF8Bytes(s, budget) + notice
}

func isMCPMethodNotFound(err error) bool {
	var rpcErr *mcpRPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == mcpRPCMethodNotFound
}

func sanitizeMCPIdentifier(raw, fallbackPrefix string) string {
	var b strings.Builder
	prevUnderscore := false
	for _, r := range strings.TrimSpace(raw) {
		isSafe := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_'
		if isSafe {
			if r == '_' {
				if prevUnderscore || b.Len() == 0 {
					continue
				}
				prevUnderscore = true
				b.WriteByte('_')
			} else {
				prevUnderscore = false
				b.WriteRune(r)
			}
		} else if b.Len() > 0 && !prevUnderscore {
			prevUnderscore = true
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_-")
	if out == "" {
		sum := sha256.Sum256([]byte(raw))
		return fallbackPrefix + "_" + hex.EncodeToString(sum[:3])
	}
	return out
}

func buildUniqueMCPFullName(serverID, serverName, toolName string, used map[string]bool) string {
	sPart := sanitizeMCPIdentifier(serverName, "srv")
	tPart := sanitizeMCPIdentifier(toolName, "fn")
	base := "mcp__" + sPart + "__" + tPart
	if len(base) > mcpMaxToolNameLen {
		sum := sha256.Sum256([]byte(serverID + "\x00" + serverName + "\x00" + toolName))
		hash8 := hex.EncodeToString(sum[:4])
		keep := mcpMaxToolNameLen - 1 - len(hash8)
		prefix := strings.TrimRight(base[:keep], "_-")
		base = prefix + "_" + hash8
	}
	if !used[base] {
		used[base] = true
		return base
	}
	for n := 2; ; n++ {
		suffix := "_" + strconv.Itoa(n)
		maxPrefix := mcpMaxToolNameLen - len(suffix)
		prefix := base
		if len(prefix) > maxPrefix {
			prefix = strings.TrimRight(prefix[:maxPrefix], "_-")
		}
		candidate := prefix + suffix
		if !used[candidate] {
			used[candidate] = true
			return candidate
		}
	}
}

func isValidMCPToolName(name string) bool {
	if len(name) == 0 || len(name) > mcpMaxToolNameLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func normalizeMCPInputSchema(schema map[string]any) map[string]any {
	if len(schema) == 0 {
		return map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		}
	}
	cp := cloneAnyMap(schema)
	if _, hasType := cp["type"]; !hasType {
		cp["type"] = "object"
	}
	if cp["type"] == "object" {
		if _, hasProps := cp["properties"]; !hasProps {
			cp["properties"] = map[string]any{}
		}
	}
	return cp
}

func cloneMCPToolInfos(src []MCPToolInfo) []MCPToolInfo {
	if len(src) == 0 {
		return nil
	}
	out := make([]MCPToolInfo, len(src))
	for i, t := range src {
		t.InputSchema = cloneAnyMap(t.InputSchema)
		out[i] = t
	}
	return out
}

func cloneAnyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneAnyValue(v)
	}
	return out
}

func cloneAnyValue(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		return cloneAnyMap(tv)
	case []any:
		cp := make([]any, len(tv))
		for i, elem := range tv {
			cp[i] = cloneAnyValue(elem)
		}
		return cp
	default:
		return v
	}
}

func firstSingleLine(s string, maxBytes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"))
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxBytes {
		return capUTF8Bytes(s, maxBytes)
	}
	return s
}
