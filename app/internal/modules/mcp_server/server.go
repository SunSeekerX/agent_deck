package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// ProtocolVersion 为内置 MCP Server 默认协商协议版本
	ProtocolVersion = "2024-11-05"

	hookEndpointFileName = "hook_endpoint.json"
	maxHookBodyBytes     = 256 * 1024

	rpcErrParseError     = -32700
	rpcErrInvalidRequest = -32600
	rpcErrMethodNotFound = -32601
	rpcErrInvalidParams  = -32602
	rpcErrInternalError  = -32603
)

// RPCRequest 描述标准 JSON-RPC 2.0 请求或通知报文
type RPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// RPCError 描述标准 JSON-RPC 2.0 错误对象
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// RPCResponse 描述标准 JSON-RPC 2.0 响应报文
type RPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// Server 为 AgentDeck 内置本地 JSON-RPC 2.0 MCP Server（支持 Stdio 与严格环回 HTTP 双传输）
type Server struct {
	deps  Dependencies
	store SessionStore

	mu            sync.Mutex
	httpSrv       *http.Server
	listener      net.Listener
	bound         string
	running       bool
	authToken     string
	hookCoordPath string
}

// New 构造内置本地 MCP Server 实例
func New(deps Dependencies) *Server {
	return &Server{
		deps:      deps,
		store:     deps.Store,
		authToken: strings.TrimSpace(deps.AuthToken),
	}
}

// SetAuthToken updates the optional local Bearer token enforced on /mcp, /notify, and /hook/.
func (s *Server) SetAuthToken(token string) {
	if s == nil {
		return
	}
	clean := strings.TrimSpace(token)
	s.mu.Lock()
	s.authToken = clean
	if s.running && s.bound != "" {
		if coordPath := s.hookEndpointFilePath(); coordPath != "" {
			if writeHookEndpointFileAtomic(coordPath, s.bound, clean) == nil {
				s.hookCoordPath = coordPath
			}
		}
	}
	s.mu.Unlock()
}

func (s *Server) currentAuthToken() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	tok := s.authToken
	s.mu.Unlock()
	return tok
}

func (s *Server) effectiveStore() SessionStore {
	if s == nil {
		return nil
	}
	if s.store != nil {
		return s.store
	}
	return s.deps.Store
}

func (s *Server) serverVersion() string {
	v := strings.TrimSpace(s.deps.ServerVersion)
	if v == "" {
		return "v1"
	}
	return v
}

func (s *Server) effectiveDataDir() string {
	if s == nil {
		return ""
	}
	if dir := strings.TrimSpace(s.deps.DataDir); dir != "" {
		return dir
	}
	if s.deps.Hub != nil {
		return strings.TrimSpace(s.deps.Hub.Layout.Root)
	}
	return ""
}

func canonicalDataDirPath(dir string) string {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" || trimmed == ":memory:" {
		return trimmed
	}
	if abs, err := filepath.Abs(trimmed); err == nil && strings.TrimSpace(abs) != "" {
		trimmed = abs
	}
	cleaned := evalSymlinksBestEffort(filepath.Clean(trimmed))
	return cleaned
}

func sameDataDirectory(a, b string) bool {
	a, b = canonicalDataDirPath(a), canonicalDataDirPath(b)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	left, leftErr := os.Stat(a)
	right, rightErr := os.Stat(b)
	return leftErr == nil && rightErr == nil && left.IsDir() && right.IsDir() && os.SameFile(left, right)
}

func evalSymlinksBestEffort(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil && strings.TrimSpace(resolved) != "" {
		return filepath.Clean(resolved)
	}
	cur := p
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil && strings.TrimSpace(resolved) != "" {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, resolved)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Clean(filepath.Join(parts...))
		}
	}
}

// ValidateLoopbackAddr 严格校验 HTTP 监听地址仅限本机环回（127.0.0.1 / localhost / ::1），拒绝任何 0.0.0.0 或外部 IP
func ValidateLoopbackAddr(addr string) (string, error) {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return "", fmt.Errorf("MCP server listen address cannot be empty")
	}
	host, portStr, err := net.SplitHostPort(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid MCP server listen address %q: %w", trimmed, err)
	}
	cleanHost := strings.TrimSpace(host)
	cleanHost = strings.TrimPrefix(cleanHost, "[")
	cleanHost = strings.TrimSuffix(cleanHost, "]")
	if !isLoopbackHost(cleanHost) {
		return "", fmt.Errorf("MCP server must bind to loopback only (127.0.0.1, localhost, or ::1), refused %q", host)
	}
	port, perr := strconv.Atoi(strings.TrimSpace(portStr))
	if perr != nil || port < 0 || port > 65535 {
		return "", fmt.Errorf("invalid MCP server port %q", portStr)
	}
	return net.JoinHostPort(cleanHost, strconv.Itoa(port)), nil
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

// ServeStdio 运行换行分隔的 JSON-RPC 2.0 Stdio MCP 传输循环（供 agent_deck.exe mcp-serve 直接被 AI CLI 拉起）
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if r == nil || w == nil {
		return fmt.Errorf("stdio reader and writer are required")
	}
	br := bufio.NewReaderSize(r, 64*1024)
	var writeMu sync.Mutex

	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		line, err := br.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			respBytes, hasResp := s.HandleRPC(ctx, trimmed)
			if hasResp && len(respBytes) > 0 {
				writeMu.Lock()
				_, werr := w.Write(append(respBytes, '\n'))
				writeMu.Unlock()
				if werr != nil {
					return werr
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

var (
	probeLoopbackTransport = &http.Transport{
		Proxy:             nil, // 严格直连本机环回，防止系统代理劫持 127.0.0.1
		DisableKeepAlives: true,
	}
	probeLoopbackClient = &http.Client{
		Timeout:   500 * time.Millisecond,
		Transport: probeLoopbackTransport,
	}
)

func newLoopbackHTTPClient(timeout time.Duration) (*http.Client, *http.Transport) {
	tr := &http.Transport{
		Proxy:               nil, // 严格直连本机环回，防止系统代理劫持 127.0.0.1
		MaxIdleConns:        4,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
	}, tr
}

func normalizeLoopbackMCPEndpoint(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("MCP HTTP endpoint cannot be empty")
	}
	if strings.Contains(trimmed, "://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return "", fmt.Errorf("invalid MCP HTTP endpoint %q: %w", trimmed, err)
		}
		if !strings.EqualFold(u.Scheme, "http") {
			return "", fmt.Errorf("MCP local proxy only supports http scheme, refused %q", u.Scheme)
		}
		normAddr, err := ValidateLoopbackAddr(u.Host)
		if err != nil {
			return "", err
		}
		path := strings.TrimSpace(u.Path)
		if path == "" || path == "/" {
			path = "/mcp"
		}
		return "http://" + normAddr + path, nil
	}
	normAddr, err := ValidateLoopbackAddr(trimmed)
	if err != nil {
		return "", err
	}
	return "http://" + normAddr + "/mcp", nil
}

// ProbeHTTPHealth 快速探测本机环回地址上是否运行着活体 AgentDeck HTTP MCP 服务。
func ProbeHTTPHealth(ctx context.Context, addr string) bool {
	return ProbeHTTPHealthForDataDir(ctx, addr, "")
}

// ProbeHTTPHealthForDataDir 探测本机环回地址上是否运行着活体 AgentDeck HTTP MCP 服务；
// 当 expectedDataDir 非空时，严格要求服务端 /health 返回的 data_dir 非空且规范化后完全一致，
// 防止跨数据目录误代理并泄露其他实例的会话或记忆。
func ProbeHTTPHealthForDataDir(ctx context.Context, addr, expectedDataDir string) bool {
	trimmed := strings.TrimSpace(addr)
	if strings.Contains(trimmed, "://") {
		u, err := url.Parse(trimmed)
		if err != nil || !strings.EqualFold(u.Scheme, "http") {
			return false
		}
		trimmed = u.Host
	}
	normAddr, err := ValidateLoopbackAddr(trimmed)
	if err != nil {
		return false
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 350*time.Millisecond)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+normAddr+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := probeLoopbackClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var payload struct {
		Status  string `json:"status"`
		Name    string `json:"name"`
		DataDir string `json:"data_dir"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&payload); err != nil {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(payload.Status), "ok") ||
		!strings.EqualFold(strings.TrimSpace(payload.Name), "agent_deck") {
		return false
	}
	wantDir := canonicalDataDirPath(expectedDataDir)
	if wantDir != "" {
		gotDir := canonicalDataDirPath(payload.DataDir)
		if !sameDataDirectory(gotDir, wantDir) {
			return false
		}
	}
	return true
}

// ServeStdioProxy 将换行分隔的 Stdio JSON-RPC 2.0 请求透明代理至本机环回 HTTP /mcp 端点。
// 当桌面 GUI 实例在线并启用 HTTP MCP 时，伴随 CLI 子进程无需打开任何本地存储锁即可共享实时语义检索与桌面通知。
func ServeStdioProxy(ctx context.Context, r io.Reader, w io.Writer, httpEndpoint string) error {
	return ServeStdioProxyWithToken(ctx, r, w, httpEndpoint, "")
}

// ServeStdioProxyWithToken proxies newline-delimited Stdio JSON-RPC 2.0 requests to a loopback HTTP /mcp endpoint
// with an optional local Bearer authentication token.
func ServeStdioProxyWithToken(ctx context.Context, r io.Reader, w io.Writer, httpEndpoint, authToken string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if r == nil || w == nil {
		return fmt.Errorf("stdio reader and writer are required")
	}
	endpoint, err := normalizeLoopbackMCPEndpoint(httpEndpoint)
	if err != nil {
		return err
	}
	client, tr := newLoopbackHTTPClient(30 * time.Second)
	defer tr.CloseIdleConnections()
	br := bufio.NewReaderSize(r, 64*1024)
	var writeMu sync.Mutex
	token := strings.TrimSpace(authToken)

	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		line, readErr := br.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			respBytes, hasResp, perr := forwardRPCOverHTTP(ctx, client, endpoint, token, trimmed)
			if perr != nil {
				if ctx.Err() != nil {
					return nil
				}
				return perr
			}
			if hasResp && len(respBytes) > 0 {
				writeMu.Lock()
				_, werr := w.Write(append(respBytes, '\n'))
				writeMu.Unlock()
				if werr != nil {
					return werr
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

func forwardRPCOverHTTP(ctx context.Context, client *http.Client, endpoint, authToken string, rawPayload []byte) ([]byte, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawPayload))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if authToken != "" {
		req.Header.Set("Authorization", "Bearer "+authToken)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("proxy MCP request to %s failed: %w", endpoint, err)
	}
	defer resp.Body.Close()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if readErr != nil {
		return nil, false, fmt.Errorf("read MCP proxy response from %s: %w", endpoint, readErr)
	}
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		return nil, false, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 200 {
			msg = msg[:200]
		}
		if msg != "" {
			return nil, false, fmt.Errorf("MCP proxy HTTP %d: %s", resp.StatusCode, msg)
		}
		return nil, false, fmt.Errorf("MCP proxy HTTP %d", resp.StatusCode)
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, false, nil
	}
	var compact bytes.Buffer
	if json.Compact(&compact, trimmed) == nil {
		return compact.Bytes(), true, nil
	}
	return trimmed, true, nil
}

// Handler 返回支持 POST /mcp（JSON-RPC 2.0）、POST /notify（本机 Hook 通知）、POST /hook/<agent> 与 GET /health 的 HTTP 处理器
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", s.handleHTTPMCP)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			s.handleHTTPMCP(w, r)
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("/notify", s.handleHTTPNotify)
	mux.HandleFunc("/hook/", s.handleHTTPHook)
	mux.HandleFunc("/health", s.handleHTTPHealth)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAllowedHTTPHostHeader(r.Host) {
			http.Error(w, "forbidden: loopback host required", http.StatusForbidden)
			return
		}
		if !isAllowedHTTPOriginHeader(r.Header.Get("Origin")) {
			http.Error(w, "forbidden: loopback origin required", http.StatusForbidden)
			return
		}
		if r.URL.Path != "/health" {
			requireToken := strings.HasPrefix(r.URL.Path, "/hook/")
			allowed, authenticated := s.authorizeHTTPRequest(r, requireToken)
			if !allowed {
				w.Header().Set("WWW-Authenticate", `Bearer realm="AgentDeck MCP"`)
				http.Error(w, "unauthorized: valid local MCP bearer token required", http.StatusUnauthorized)
				return
			}
			r = r.WithContext(withHTTPTransport(r.Context(), authenticated))
		}
		mux.ServeHTTP(w, r)
	})
}

func isAllowedHTTPHostHeader(rawHost string) bool {
	h := strings.TrimSpace(rawHost)
	if h == "" {
		return false
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	return isLoopbackHost(h)
}

func isAllowedHTTPOriginHeader(rawOrigin string) bool {
	origin := strings.TrimSpace(rawOrigin)
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	return isLoopbackHost(u.Hostname())
}

func isJSONContentType(rawCT string) bool {
	ct := strings.TrimSpace(rawCT)
	if ct == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return false
	}
	return strings.EqualFold(mediaType, "application/json")
}

type httpTransportCtxKey struct{}

type httpTransportAuthState struct {
	authenticated bool
}

func withHTTPTransport(ctx context.Context, hasAuthToken bool) context.Context {
	return context.WithValue(ctx, httpTransportCtxKey{}, httpTransportAuthState{
		authenticated: hasAuthToken,
	})
}

func isUnauthenticatedHTTPTransport(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	st, ok := ctx.Value(httpTransportCtxKey{}).(httpTransportAuthState)
	return ok && !st.authenticated
}

func (s *Server) authorizeHTTPRequest(r *http.Request, requireToken bool) (allowed bool, authenticated bool) {
	want := s.currentAuthToken()
	if want == "" {
		return !requireToken, false
	}
	var cand string
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			cand = strings.TrimSpace(auth[7:])
		} else if !requireToken {
			cand = auth
		}
	}
	if cand == "" && !requireToken {
		cand = strings.TrimSpace(r.Header.Get("X-AgentDeck-Token"))
	}
	if cand == "" {
		cand = strings.TrimSpace(r.Header.Get("X-AgentDeck-Hook-Token"))
	}
	ok := len(cand) == len(want) && subtle.ConstantTimeCompare([]byte(cand), []byte(want)) == 1
	return ok, ok
}

type hookEndpointFilePayload struct {
	Endpoint string `json:"endpoint"`
	Token    string `json:"token,omitempty"`
}

func (s *Server) hookEndpointFilePath() string {
	dir := strings.TrimSpace(s.effectiveDataDir())
	if dir == "" || dir == ":memory:" {
		return ""
	}
	return filepath.Join(dir, hookEndpointFileName)
}

func writeHookEndpointFileAtomic(path, boundAddr, token string) error {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(boundAddr) == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := json.Marshal(hookEndpointFilePayload{
		Endpoint: "http://" + strings.TrimSpace(boundAddr),
		Token:    strings.TrimSpace(token),
	})
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dir, ".hook_endpoint_tmp_*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// StartHTTP 启动严格限定于本机环回地址的 HTTP MCP + Hook 通知服务
func (s *Server) StartHTTP(addr string) error {
	normalized, err := ValidateLoopbackAddr(addr)
	if err != nil {
		return err
	}

	s.mu.Lock()
	if s.running {
		bound := s.bound
		s.mu.Unlock()
		return fmt.Errorf("MCP HTTP server is already running on %s", bound)
	}
	ln, err := net.Listen("tcp", normalized)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	s.listener = ln
	s.httpSrv = srv
	s.bound = ln.Addr().String()
	s.running = true
	if coordPath := s.hookEndpointFilePath(); coordPath != "" {
		if writeHookEndpointFileAtomic(coordPath, s.bound, s.authToken) == nil {
			s.hookCoordPath = coordPath
		}
	}
	s.mu.Unlock()

	go func() {
		err := srv.Serve(ln)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			// 服务异常退出时同步清理运行态
		}
		s.mu.Lock()
		var coordPath string
		if s.httpSrv == srv {
			s.running = false
			s.httpSrv = nil
			s.listener = nil
			s.bound = ""
			coordPath = s.hookCoordPath
			s.hookCoordPath = ""
		}
		s.mu.Unlock()
		if coordPath != "" {
			_ = os.Remove(coordPath)
		}
	}()
	return nil
}

// Stop 优雅关闭 HTTP MCP Server（支持幂等调用）
func (s *Server) Stop(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	srv := s.httpSrv
	coordPath := s.hookCoordPath
	s.httpSrv = nil
	s.listener = nil
	s.bound = ""
	s.running = false
	s.hookCoordPath = ""
	s.mu.Unlock()

	if coordPath != "" {
		_ = os.Remove(coordPath)
	}
	if srv == nil {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
	}
	srv.SetKeepAlivesEnabled(false)
	err := srv.Shutdown(ctx)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Running 返回 HTTP MCP Server 当前是否处于运行态
func (s *Server) Running() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// Addr 返回当前实际监听的环回地址（含端口）
func (s *Server) Addr() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bound
}

func (s *Server) handleHTTPHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":   "ok",
		"name":     "agent_deck",
		"version":  s.serverVersion(),
		"tools":    len(cachedToolSpecs),
		"data_dir": canonicalDataDirPath(s.effectiveDataDir()),
	})
}

func (s *Server) handleHTTPMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isJSONContentType(r.Header.Get("Content-Type")) {
		http.Error(w, "unsupported media type: application/json required", http.StatusUnsupportedMediaType)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2*1024*1024)
	defer r.Body.Close()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	if _, ok := ctx.Value(httpTransportCtxKey{}).(httpTransportAuthState); !ok {
		ctx = withHTTPTransport(ctx, false)
	}
	respBytes, hasResp := s.HandleRPC(ctx, raw)
	if !hasResp {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(respBytes)
}

func (s *Server) handleHTTPNotify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isJSONContentType(r.Header.Get("Content-Type")) {
		http.Error(w, "unsupported media type: application/json required", http.StatusUnsupportedMediaType)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	defer r.Body.Close()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "failed to read notify body", http.StatusBadRequest)
		return
	}
	var payload struct {
		Title   string `json:"title"`
		Body    string `json:"body"`
		Message string `json:"message"`
		Level   string `json:"level"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		http.Error(w, "invalid JSON payload", http.StatusBadRequest)
		return
	}
	title := strings.TrimSpace(payload.Title)
	body := strings.TrimSpace(payload.Body)
	if body == "" {
		body = strings.TrimSpace(payload.Message)
	}
	if title == "" && body == "" {
		http.Error(w, "title or body is required", http.StatusBadRequest)
		return
	}
	if title == "" {
		title = body
		body = ""
	}
	level := normalizeNotifyLevel(payload.Level)
	if s.deps.NotifyDesktop != nil {
		if err := s.deps.NotifyDesktop(r.Context(), NotifyInput{
			Title: title,
			Body:  body,
			Level: level,
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":    true,
		"title": title,
		"level": level,
	})
}

func (s *Server) handleHTTPHook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isJSONContentType(r.Header.Get("Content-Type")) {
		http.Error(w, "unsupported media type: application/json required", http.StatusUnsupportedMediaType)
		return
	}
	agentFromPath := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/hook/"))
	if agentFromPath == "" || strings.Contains(agentFromPath, "/") {
		http.Error(w, "agent identifier is required in /hook/<agent>", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxHookBodyBytes)
	defer r.Body.Close()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "hook payload exceeds 256 KiB limit", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "failed to read hook body", http.StatusBadRequest)
		return
	}
	hp, err := decodeAgentHookPayload(agentFromPath, raw)
	if err != nil {
		http.Error(w, "invalid JSON payload", http.StatusBadRequest)
		return
	}
	if s.deps.OnAgentHook != nil {
		s.deps.OnAgentHook(hp)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":         true,
		"agent_id":   hp.AgentID,
		"session_id": hp.SessionID,
		"event_name": hp.EventName,
		"state":      hp.State,
		"fully_idle": hp.FullyIdle,
	})
}

type hookNestedPayload struct {
	EventName         string `json:"eventName"`
	EventSnake        string `json:"event_name"`
	EventShort        string `json:"event"`
	HookEvent         string `json:"hook_event_name"`
	State             string `json:"state"`
	ToolName          string `json:"toolName"`
	ToolSnake         string `json:"tool_name"`
	Tool              string `json:"tool"`
	NativeID          string `json:"nativeId"`
	NativeSnake       string `json:"native_id"`
	ConversationID    string `json:"conversationId"`
	ConversationSnake string `json:"conversation_id"`
	ThreadID          string `json:"threadId"`
	ThreadSnake       string `json:"thread_id"`
	SessionID         string `json:"sessionId"`
	SessionSnake      string `json:"session_id"`
	WorkDir           string `json:"workDir"`
	WorkDirSnake      string `json:"work_dir"`
	CWD               string `json:"cwd"`
	Message           string `json:"message"`
	Reason            string `json:"reason"`
	Prompt            string `json:"prompt"`
	FullyIdle         *bool  `json:"fullyIdle"`
	FullyIdleSnk      *bool  `json:"fully_idle"`
}

type hookHTTPBody struct {
	AgentID      string          `json:"agentId"`
	AgentIDSnake string          `json:"agent_id"`
	SessionID    string          `json:"sessionId"`
	SessionSnake string          `json:"session_id"`
	EventName    string          `json:"eventName"`
	EventSnake   string          `json:"event_name"`
	EventShort   string          `json:"event"`
	HookEvent    string          `json:"hook_event_name"`
	State        string          `json:"state"`
	ToolName     string          `json:"toolName"`
	ToolSnake    string          `json:"tool_name"`
	NativeID     string          `json:"nativeId"`
	NativeSnake  string          `json:"native_id"`
	WorkDir      string          `json:"workDir"`
	WorkDirSnake string          `json:"work_dir"`
	CWD          string          `json:"cwd"`
	Message      string          `json:"message"`
	FullyIdle    *bool           `json:"fullyIdle"`
	FullyIdleSnk *bool           `json:"fully_idle"`
	ReceivedAt   string          `json:"receivedAt"`
	Payload      json.RawMessage `json:"payload"`
}

func decodeAgentHookPayload(agentFromPath string, raw []byte) (AgentHookPayload, error) {
	var body hookHTTPBody
	if err := json.Unmarshal(raw, &body); err != nil {
		return AgentHookPayload{}, err
	}
	var nested hookNestedPayload
	if trimmed := bytes.TrimSpace(body.Payload); len(trimmed) > 0 && trimmed[0] == '{' {
		_ = json.Unmarshal(trimmed, &nested)
	}

	agentID := strings.ToLower(firstNonEmptyHookStr(agentFromPath, body.AgentID, body.AgentIDSnake))
	eventName := firstNonEmptyHookStr(
		body.EventName, body.EventSnake, body.EventShort, body.HookEvent,
		nested.EventName, nested.EventSnake, nested.EventShort, nested.HookEvent,
	)
	fullyIdlePtr := firstNonNilBool(body.FullyIdle, body.FullyIdleSnk, nested.FullyIdle, nested.FullyIdleSnk)
	state, resolvedFullyIdle := normalizeAgentHookState(eventName, firstNonEmptyHookStr(body.State, nested.State), fullyIdlePtr)

	receivedAt := time.Now().UTC()
	if rawAt := strings.TrimSpace(body.ReceivedAt); rawAt != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, rawAt); err == nil {
			receivedAt = parsed
		} else if parsed, err := time.Parse(time.RFC3339, rawAt); err == nil {
			receivedAt = parsed
		}
	}

	return AgentHookPayload{
		AgentID:   agentID,
		SessionID: firstNonEmptyHookStr(body.SessionID, body.SessionSnake),
		EventName: eventName,
		State:     state,
		ToolName:  firstNonEmptyHookStr(body.ToolName, body.ToolSnake, nested.ToolName, nested.ToolSnake, nested.Tool),
		NativeID: firstNonEmptyHookStr(
			body.NativeID, body.NativeSnake,
			nested.NativeID, nested.NativeSnake,
			nested.ConversationID, nested.ConversationSnake,
			nested.ThreadID, nested.ThreadSnake,
			nested.SessionID, nested.SessionSnake,
		),
		WorkDir:    firstNonEmptyHookStr(body.WorkDir, body.WorkDirSnake, body.CWD, nested.WorkDir, nested.WorkDirSnake, nested.CWD),
		Message:    firstNonEmptyHookStr(body.Message, nested.Message, nested.Reason, nested.Prompt),
		FullyIdle:  resolvedFullyIdle,
		ReceivedAt: receivedAt,
	}, nil
}

func normalizeAgentHookState(eventName, explicitState string, fullyIdle *bool) (string, bool) {
	norm := strings.NewReplacer("_", "", "-", "", " ", "").Replace(strings.ToLower(strings.TrimSpace(eventName)))
	switch norm {
	case "preinvocation", "userpromptsubmit", "pretooluse", "posttooluse":
		return "working", false
	case "postinvocation":
		if fullyIdle != nil && *fullyIdle {
			return "done", true
		}
		return "working", false
	case "permissionrequest":
		return "waiting", false
	case "stop", "interrupt":
		if fullyIdle != nil && !*fullyIdle {
			return "working", false
		}
		return "done", true
	case "sessionstart":
		return "idle", true
	case "error", "failed":
		return "error", false
	}
	switch strings.ToLower(strings.TrimSpace(explicitState)) {
	case "working", "waiting", "done", "error", "idle":
		st := strings.ToLower(strings.TrimSpace(explicitState))
		fi := st == "done" || st == "idle"
		if fullyIdle != nil {
			fi = *fullyIdle
		}
		return st, fi
	default:
		if fullyIdle != nil {
			if !*fullyIdle {
				return "working", false
			}
			return "idle", true
		}
		return "idle", false
	}
}

func firstNonEmptyHookStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func firstNonNilBool(vals ...*bool) *bool {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

// HandleRPC 解码并分派单条或批量 JSON-RPC 2.0 报文；纯 Notification 返回 (nil, false)
func (s *Server) HandleRPC(ctx context.Context, raw []byte) ([]byte, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return mustMarshalRPC(RPCResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &RPCError{Code: rpcErrInvalidRequest, Message: "empty JSON-RPC payload"},
		}), true
	}

	if trimmed[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			return mustMarshalRPC(RPCResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &RPCError{Code: rpcErrParseError, Message: "parse error: " + err.Error()},
			}), true
		}
		if len(batch) == 0 {
			return mustMarshalRPC(RPCResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &RPCError{Code: rpcErrInvalidRequest, Message: "empty batch request"},
			}), true
		}
		resps := make([]RPCResponse, 0, len(batch))
		for _, item := range batch {
			if resp, ok := s.dispatchSingle(ctx, item); ok {
				resps = append(resps, resp)
			}
		}
		if len(resps) == 0 {
			return nil, false
		}
		out, _ := json.Marshal(resps)
		return out, true
	}

	resp, ok := s.dispatchSingle(ctx, trimmed)
	if !ok {
		return nil, false
	}
	return mustMarshalRPC(resp), true
}

func mustMarshalRPC(resp RPCResponse) []byte {
	out, _ := json.Marshal(resp)
	return out
}

func (s *Server) dispatchSingle(ctx context.Context, raw []byte) (RPCResponse, bool) {
	var req RPCRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return RPCResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &RPCError{Code: rpcErrParseError, Message: "parse error: " + err.Error()},
		}, true
	}

	isNotification := len(bytes.TrimSpace(req.ID)) == 0
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		if isNotification {
			return RPCResponse{}, false
		}
		return RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &RPCError{Code: rpcErrInvalidRequest, Message: "invalid JSON-RPC 2.0 request"},
		}, true
	}

	method := strings.TrimSpace(req.Method)
	switch method {
	case "initialize":
		protoVer := ProtocolVersion
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &params) == nil {
			if v := strings.TrimSpace(params.ProtocolVersion); v != "" {
				protoVer = v
			}
		}
		if isNotification {
			return RPCResponse{}, false
		}
		return RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": protoVer,
				"capabilities": map[string]any{
					"tools": map[string]any{
						"listChanged": false,
					},
				},
				"serverInfo": map[string]any{
					"name":    "agent_deck",
					"version": s.serverVersion(),
				},
				"instructions": "AgentDeck local loopback MCP server providing read-only cross-agent memory search, session handoff summaries, port inspection, desktop notifications, and workbench file navigation.",
			},
		}, true

	case "notifications/initialized", "initialized":
		return RPCResponse{}, false

	case "ping":
		if isNotification {
			return RPCResponse{}, false
		}
		return RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}, true

	case "tools/list":
		if isNotification {
			return RPCResponse{}, false
		}
		return RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": ToolSpecs(),
			},
		}, true

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			if isNotification {
				return RPCResponse{}, false
			}
			return RPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &RPCError{Code: rpcErrInvalidParams, Message: "tools/call requires a valid tool name"},
			}, true
		}
		res, rpcErr := s.callTool(ctx, params.Name, params.Arguments)
		if isNotification {
			return RPCResponse{}, false
		}
		if rpcErr != nil {
			return RPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   rpcErr,
			}, true
		}
		return RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  res,
		}, true

	default:
		if isNotification || strings.HasPrefix(method, "notifications/") {
			return RPCResponse{}, false
		}
		return RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &RPCError{Code: rpcErrMethodNotFound, Message: fmt.Sprintf("method not found: %s", method)},
		}, true
	}
}
