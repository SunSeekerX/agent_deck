package gateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/config"
	_ "agent_deck/internal/drivers/protocols/all"
	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/devnet"
	"agent_deck/internal/kit/i18n"
)

var errUnsupportedProtocol = errors.New("unsupported protocol translation")

const (
	// maxGatewayBodyBytes 限制单个请求体大小，防止异常大包耗尽内存
	maxGatewayBodyBytes = 32 << 20
	// defaultRecentLogCap 内存中保留的最近请求日志条数上限
	defaultRecentLogCap = 500
	// defaultCapturedBodyCap 内存中保留的最近脱敏请求/响应体调试抓包条数上限
	defaultCapturedBodyCap = 50
	// maxCapturedBodyBytes 单条抓包的请求体或响应体最大保留字节数（32KB）
	maxCapturedBodyBytes = 32 * 1024
	// defaultGatewayTimeoutSec 未配置超时时的默认上游响应头超时秒数
	defaultGatewayTimeoutSec = 180
)

// Server 为 AgentDeck 本地协议路由、转换与聚合代理网关服务
type Server struct {
	lifecycleMu    sync.Mutex
	mu             sync.RWMutex
	router         *Router
	httpSrv        *http.Server
	listener       net.Listener
	httpClient     *http.Client
	httpTimeoutSec int
	running        bool
	listenAddr     string
	startedAt      time.Time
	logHook        func(RequestLog)
	recentLogs     []RequestLog
	recentLimit    int
	capturedBodies []CapturedBodyRecord
	capturedLimit  int
	oauthPool      *oauthPoolManager
	toolCalls      *toolCallIDs
	secGuard       *loopGuard
	run            *serverRun

	totalRequests         atomic.Int64
	successRequests       atomic.Int64
	failedRequests        atomic.Int64
	totalInputTokens      atomic.Int64
	totalOutputTokens     atomic.Int64
	totalCacheReadTokens  atomic.Int64
	totalCacheWriteTokens atomic.Int64
	totalReasoningTokens  atomic.Int64
	failoverCount         atomic.Int64
}

// NewServer 创建尚未启动的本地代理网关实例
func NewServer() *Server {
	return &Server{
		router:         NewRouter(appcfg.GatewayConfig{}),
		httpClient:     buildGatewayHTTPClient(defaultGatewayTimeoutSec),
		httpTimeoutSec: defaultGatewayTimeoutSec,
		recentLimit:    defaultRecentLogCap,
		recentLogs:     make([]RequestLog, 0, 64),
		capturedLimit:  defaultCapturedBodyCap,
		capturedBodies: make([]CapturedBodyRecord, 0, defaultCapturedBodyCap),
		oauthPool:      newOAuthPoolManager(),
		secGuard:       newLoopGuard(),
	}
}

// SetAlertHook registers a callback invoked whenever the gateway security guard raises a runtime alert.
func (s *Server) SetAlertHook(fn func(SecurityAlert)) {
	if s == nil || s.secGuard == nil {
		return
	}
	s.secGuard.setAlertHook(fn)
}

// RecentSecurityAlerts returns the most recent gateway security alerts (newest first).
func (s *Server) RecentSecurityAlerts(limit int) []SecurityAlert {
	if s == nil || s.secGuard == nil {
		return nil
	}
	return s.secGuard.recentAlerts(limit)
}

// ClearSecurityAlerts clears buffered runtime security alerts.
func (s *Server) ClearSecurityAlerts() {
	if s == nil || s.secGuard == nil {
		return
	}
	s.secGuard.clearAlerts()
}

// ResetLoopGuard clears per-agent sliding-window loop and burst counters.
func (s *Server) ResetLoopGuard() {
	if s == nil || s.secGuard == nil {
		return
	}
	s.secGuard.reset()
}

func effectiveGatewayTimeoutSec(timeoutSec int) int {
	if timeoutSec <= 0 {
		return defaultGatewayTimeoutSec
	}
	return timeoutSec
}

// buildGatewayHTTPClient 构造适配流式 SSE 的上游 HTTP 客户端
func buildGatewayHTTPClient(timeoutSec int) *http.Client {
	timeoutSec = effectiveGatewayTimeoutSec(timeoutSec)
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: time.Duration(timeoutSec) * time.Second,
		ExpectContinueTimeout: 2 * time.Second,
	}
	return &http.Client{Transport: devnet.WrapTransport(devnet.SourceGateway, transport)}
}

// Start 按指定配置绑定本地端口并启动 HTTP 代理网关
func (s *Server) Start(cfg appcfg.GatewayConfig) error {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	s.mu.Lock()
	if s.running {
		addr := s.listenAddr
		s.mu.Unlock()
		return i18n.NewError("t_err_gateway_already_running", "Proxy gateway is already running on {addr}", i18n.Args{"addr": addr}, nil)
	}

	addr := strings.TrimSpace(cfg.ListenAddr)
	if addr == "" {
		addr = "127.0.0.1:18787"
	}
	if !isLoopbackListenAddr(addr) && (!cfg.RequireAuth || strings.TrimSpace(cfg.AuthToken) == "") {
		s.mu.Unlock()
		applog.L("gateway").Warn("refused non-loopback gateway listen without authentication", "addr", addr)
		return i18n.NewError("t_err_gateway_non_loopback_requires_auth", "Non-loopback gateway address {addr} requires enabling authentication and setting an API token", i18n.Args{"addr": addr}, nil)
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.mu.Unlock()
		applog.L("gateway").Error("gateway listen failed", "addr", addr, "error", err)
		return i18n.NewError("t_err_gateway_listen_failed", "Failed to listen on gateway address {addr}", i18n.Args{"addr": addr}, err)
	}

	s.router.UpdateConfig(cfg)
	wantTimeout := effectiveGatewayTimeoutSec(cfg.DefaultTimeoutSec)
	if s.httpClient == nil || s.httpTimeoutSec != wantTimeout {
		s.httpClient = buildGatewayHTTPClient(wantTimeout)
		s.httpTimeoutSec = wantTimeout
	}
	s.listener = ln
	s.listenAddr = ln.Addr().String()
	s.startedAt = time.Now()
	s.running = true

	run := newServerRun()
	httpSrv := &http.Server{
		Handler:           run.handler(s.Handler()),
		ReadHeaderTimeout: 30 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return run.ctx },
	}
	s.httpSrv = httpSrv
	s.run = run
	s.mu.Unlock()

	applog.L("gateway").Info("proxy gateway started", "addr", ln.Addr().String(), "upstreams", len(cfg.Upstreams))

	go func() {
		defer close(run.serveDone)
		defer applog.Recover("gateway", "http_serve", nil)
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			applog.L("gateway").Error("proxy gateway serve exited unexpectedly", "addr", ln.Addr().String(), "error", err)
			s.mu.Lock()
			if s.httpSrv == httpSrv {
				s.running = false
			}
			s.mu.Unlock()
		}
	}()
	return nil
}

// ReloadConfig 在运行中热更新网关路由、上游列表与超时配置（仅在传输层超时实际变更时重建连接池，避免误拆 HTTP/2 长连接）。
// 若当前监听或目标配置为非环回地址，强制保持 RequireAuth=true（fail-closed），禁止通过热更新关闭鉴权。
func (s *Server) ReloadConfig(cfg appcfg.GatewayConfig) {
	wantTimeout := effectiveGatewayTimeoutSec(cfg.DefaultTimeoutSec)
	s.mu.Lock()
	exposed := (s.listenAddr != "" && !isLoopbackListenAddr(s.listenAddr)) ||
		(strings.TrimSpace(cfg.ListenAddr) != "" && !isLoopbackListenAddr(cfg.ListenAddr))
	if exposed && (!cfg.RequireAuth || strings.TrimSpace(cfg.AuthToken) == "") {
		applog.L("gateway").Warn("refused to disable authentication on non-loopback gateway during ReloadConfig", "listenAddr", s.listenAddr, "cfgListenAddr", cfg.ListenAddr)
		cfg.RequireAuth = true
	}
	var oldClient *http.Client
	if s.httpClient == nil || s.httpTimeoutSec != wantTimeout {
		oldClient = s.httpClient
		s.httpClient = buildGatewayHTTPClient(wantTimeout)
		s.httpTimeoutSec = wantTimeout
	}
	s.mu.Unlock()
	s.router.UpdateConfig(cfg)
	if oldClient != nil {
		oldClient.CloseIdleConnections()
	}
}

// Stop 在宽限期内等待请求完成；超时取消请求并等到处理函数和日志回调全部结束。
func (s *Server) Stop(ctx context.Context) error {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	s.mu.Lock()
	client := s.httpClient
	if s.httpSrv == nil {
		s.running = false
		s.mu.Unlock()
		if client != nil {
			client.CloseIdleConnections()
		}
		return nil
	}
	srv := s.httpSrv
	run := s.run
	s.running = false
	s.mu.Unlock()

	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	run.stopAccepting()
	var closeErr error
	if err := srv.Shutdown(ctx); err != nil {
		applog.L("gateway").Warn("gateway graceful shutdown timed out; cancelling active requests", "error", err)
		run.cancel(errGatewayStopping)
		closeErr = srv.Close()
	}
	<-run.serveDone
	run.handlers.Wait()
	run.cancel(nil)
	s.mu.Lock()
	s.httpSrv = nil
	s.listener = nil
	s.run = nil
	s.mu.Unlock()
	if client != nil {
		client.CloseIdleConnections()
	}
	applog.L("gateway").Info("proxy gateway stopped", "close_error", closeErr)
	return closeErr
}

// RequestCount 返回自进程启动以来的累计请求总数（无锁原子读取，供空闲节拍检测使用）
func (s *Server) RequestCount() int64 {
	if s == nil {
		return 0
	}
	return s.totalRequests.Load()
}

// Running 返回网关当前是否处于运行状态
func (s *Server) Running() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.running
}

// Addr 返回网关当前实际监听的地址
func (s *Server) Addr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listenAddr
}

// Stats 返回网关当前累计统计快照
func (s *Server) Stats() Stats {
	s.mu.RLock()
	running := s.running
	addr := s.listenAddr
	startedAt := s.startedAt
	s.mu.RUnlock()

	var uptime int64
	if running && !startedAt.IsZero() {
		uptime = int64(time.Since(startedAt).Seconds())
	}
	return Stats{
		Running:               running,
		ListenAddr:            addr,
		TotalRequests:         s.totalRequests.Load(),
		SuccessRequests:       s.successRequests.Load(),
		FailedRequests:        s.failedRequests.Load(),
		TotalInputTokens:      s.totalInputTokens.Load(),
		TotalOutputTokens:     s.totalOutputTokens.Load(),
		TotalCacheReadTokens:  s.totalCacheReadTokens.Load(),
		TotalCacheWriteTokens: s.totalCacheWriteTokens.Load(),
		TotalReasoningTokens:  s.totalReasoningTokens.Load(),
		FailoverCount:         s.failoverCount.Load(),
		UptimeSec:             uptime,
	}
}

// HealthSnapshot 返回所有配置上游的实时健康与熔断快照
func (s *Server) HealthSnapshot() []UpstreamHealth {
	return s.router.HealthSnapshot()
}

// ResetCircuitBreaker 手动复位指定上游的熔断器状态
func (s *Server) ResetCircuitBreaker(upstreamID string) bool {
	if s == nil || s.router == nil {
		return false
	}
	return s.router.ResetCircuitBreaker(upstreamID)
}

// ResetAllCircuitBreakers 手动复位全部上游的熔断器状态
func (s *Server) ResetAllCircuitBreakers() {
	if s == nil || s.router == nil {
		return
	}
	s.router.ResetAllCircuitBreakers()
}

// SetLogHook 注册请求完成后的外部日志回调钩子
func (s *Server) SetLogHook(fn func(RequestLog)) {
	s.mu.Lock()
	s.logHook = fn
	s.mu.Unlock()
}

// RecentLogs 返回按时间倒序排列的最近请求日志（最新在前）
func (s *Server) RecentLogs(limit int) []RequestLog {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := len(s.recentLogs)
	if n == 0 {
		return nil
	}
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]RequestLog, 0, limit)
	for i := n - 1; i >= n-limit; i-- {
		out = append(out, s.recentLogs[i])
	}
	return out
}

// recordLog 写入环形日志缓冲并在锁外触发外部日志回调
func (s *Server) recordLog(entry RequestLog) {
	s.mu.Lock()
	if len(s.recentLogs) >= s.recentLimit {
		copy(s.recentLogs, s.recentLogs[1:])
		s.recentLogs[len(s.recentLogs)-1] = entry
	} else {
		s.recentLogs = append(s.recentLogs, entry)
	}
	hook := s.logHook
	s.mu.Unlock()

	if entry.StatusCode >= 500 || entry.ErrorMsg != "" {
		applog.L("gateway").Warn("gateway request failed",
			"agent", entry.AgentID,
			"upstream", entry.UpstreamName,
			"model", entry.RequestModel,
			"status", entry.StatusCode,
			"latency_ms", entry.LatencyMs,
			"error", entry.ErrorMsg,
		)
	}
	if hook != nil {
		hook(entry)
	}
}

// RecentCapturedBodies 返回按时间倒序排列的最近脱敏请求/响应体调试样本（最新在前，上限 50 条）
func (s *Server) RecentCapturedBodies() []CapturedBodyRecord {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := len(s.capturedBodies)
	if n == 0 {
		return nil
	}
	out := make([]CapturedBodyRecord, 0, n)
	for i := n - 1; i >= 0; i-- {
		out = append(out, s.capturedBodies[i])
	}
	return out
}

// ClearCapturedBodies 清空内存中的脱敏请求/响应体抓包缓存
func (s *Server) ClearCapturedBodies() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.capturedBodies = s.capturedBodies[:0]
	s.mu.Unlock()
}

// recordCapturedBody 脱敏、截断并写入环形调试抓包缓冲
func (s *Server) recordCapturedBody(rec CapturedBodyRecord, rawReq, rawResp []byte, respTruncated bool) {
	if s == nil {
		return
	}
	reqText, reqTrunc := truncateAndRedactBody(rawReq)
	respText, rt := truncateAndRedactBody(rawResp)
	rec.ID = nextSynthID("cap")
	if rec.Timestamp == 0 {
		rec.Timestamp = time.Now().Unix()
	}
	rec.RequestBody = reqText
	rec.ResponseBody = respText
	rec.Truncated = reqTrunc || rt || respTruncated

	s.mu.Lock()
	limit := s.capturedLimit
	if limit <= 0 {
		limit = defaultCapturedBodyCap
	}
	if len(s.capturedBodies) >= limit {
		copy(s.capturedBodies, s.capturedBodies[1:])
		s.capturedBodies[len(s.capturedBodies)-1] = rec
	} else {
		s.capturedBodies = append(s.capturedBodies, rec)
	}
	s.mu.Unlock()
}

type commitTrackingResponseWriter struct {
	http.ResponseWriter
	committed bool
}

func (w *commitTrackingResponseWriter) WriteHeader(code int) {
	if code >= 200 || code == http.StatusSwitchingProtocols {
		w.committed = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *commitTrackingResponseWriter) Write(p []byte) (int, error) {
	w.committed = true
	return w.ResponseWriter.Write(p)
}

func (w *commitTrackingResponseWriter) Flush() {
	_ = w.FlushError()
}

func (w *commitTrackingResponseWriter) FlushError() error {
	w.committed = true
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *commitTrackingResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// Handler 返回可直接挂载到 http.Server 或 httptest 的统一路由处理器（内置单请求 panic 隔离与落盘）
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tw := &commitTrackingResponseWriter{ResponseWriter: w}
		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					panic(http.ErrAbortHandler)
				}
				path := ""
				method := ""
				if r != nil {
					method = r.Method
					if r.URL != nil {
						path = r.URL.Path
					}
				}
				applog.ReportRecoveredPanic("gateway", "http_handler", rec, map[string]any{
					"method":    method,
					"path":      path,
					"committed": tw.committed,
				})
				if tw.committed {
					// 响应头或流式正文已提交给客户端：严禁追加伪造 JSON 冒充 200 正常结束，必须按 Go net/http 规范触发 ErrAbortHandler 中断连接
					panic(http.ErrAbortHandler)
				}
				tw.Header().Set("Content-Type", "application/json; charset=utf-8")
				tw.WriteHeader(http.StatusInternalServerError)
				_, _ = tw.Write([]byte(`{"error":{"type":"internal_error","message":"internal gateway panic recovered"}}` + "\n"))
			}
		}()
		s.serveHTTP(tw, r)
	})
}

// parseAgentPath 剥离 /proxy/{agent}/ 前缀并返回 agentID 与实际接口路径
func parseAgentPath(rawPath string) (string, string) {
	if !strings.HasPrefix(rawPath, "/proxy/") {
		return "", rawPath
	}
	rest := strings.TrimPrefix(rawPath, "/proxy/")
	idx := strings.IndexByte(rest, '/')
	if idx < 0 {
		return rest, "/"
	}
	return rest[:idx], rest[idx:]
}

// authenticateRequest 在开启 RequireAuth 或监听非环回地址时使用常量时间比对校验调用方 API Key
func (s *Server) authenticateRequest(r *http.Request) bool {
	cfg := s.router.ConfigSnapshot()
	s.mu.RLock()
	exposed := (s.listenAddr != "" && !isLoopbackListenAddr(s.listenAddr)) ||
		(strings.TrimSpace(cfg.ListenAddr) != "" && !isLoopbackListenAddr(cfg.ListenAddr))
	s.mu.RUnlock()
	if !cfg.RequireAuth && !exposed {
		return true
	}
	want := strings.TrimSpace(cfg.AuthToken)
	if want == "" {
		// 开启鉴权但未配置令牌时默认 fail-closed，防止误放行
		return false
	}
	var candidates []string
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			candidates = append(candidates, strings.TrimSpace(auth[7:]))
		} else {
			candidates = append(candidates, auth)
		}
	}
	if k := strings.TrimSpace(r.Header.Get("x-api-key")); k != "" {
		candidates = append(candidates, k)
	}
	if k := strings.TrimSpace(r.Header.Get("x-goog-api-key")); k != "" {
		candidates = append(candidates, k)
	}
	if k := strings.TrimSpace(r.URL.Query().Get("key")); k != "" {
		candidates = append(candidates, k)
	}
	wantBytes := []byte(want)
	for _, cand := range candidates {
		if len(cand) == len(wantBytes) && subtle.ConstantTimeCompare([]byte(cand), wantBytes) == 1 {
			return true
		}
	}
	return false
}

// serveHTTP 为所有网关端点的统一 HTTP 入口
func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	cfg := s.router.Config()
	if !s.isAllowedRequestHost(r.Host, cfg.AllowedOrigins) {
		writeJSONError(w, http.StatusForbidden, "Forbidden: untrusted Host header (DNS rebinding protection)")
		return
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" && !isAllowedGatewayOrigin(origin, cfg.AllowedOrigins) {
		writeJSONError(w, http.StatusForbidden, "Forbidden: cross-origin browser request blocked by gateway CORS policy")
		return
	}
	applyCORSHeaders(w, r, cfg.AllowedOrigins)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	agentID, subPath := parseAgentPath(r.URL.Path)

	if r.Method == http.MethodGet && subPath == "/health" {
		s.handleHealth(w)
		return
	}

	if !s.authenticateRequest(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="AgentDeck Gateway"`)
		writeJSONError(w, http.StatusUnauthorized, "Gateway authentication failed: please provide a valid local gateway API key")
		return
	}

	switch {
	case r.Method == http.MethodGet && subPath == "/v1/models":
		s.handleModels(w)
		return
	case r.Method == http.MethodGet && subPath == "/v1beta/models":
		s.handleGeminiModels(w, r, agentID)
		return
	case r.Method == http.MethodPost && subPath == "/v1/embeddings":
		s.handleEmbeddings(w, r, agentID)
		return
	}

	if match, ok := ir.DefaultRegistry.MatchInbound(r.Method, subPath, r.URL.Query()); ok && match.Matched {
		s.handleProxy(w, r, agentID, appcfg.Protocol(match.Protocol), match.PathModel, match.IsStream, match.IsCountTokens)
		return
	}
	writeJSONError(w, http.StatusNotFound, fmt.Sprintf("Unmatched proxy endpoint: %s %s", r.Method, r.URL.Path))
}

// handleHealth 输出网关健康状态、统计与各上游熔断快照
func (s *Server) handleHealth(w http.ResponseWriter) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "ok",
		"stats":     s.Stats(),
		"upstreams": s.HealthSnapshot(),
	})
}

// handleModels 输出 Aggregation 模式汇总后的 /v1/models 列表
func (s *Server) handleModels(w http.ResponseWriter) {
	writeJSON(w, http.StatusOK, s.router.BuildModelsList())
}

// handleGeminiModels 优先透明转发健康 Gemini 上游的 /v1beta/models，不可用时回退到本地聚合模型清单
func (s *Server) handleGeminiModels(w http.ResponseWriter, r *http.Request, agentID string) {
	cfg := s.router.ConfigSnapshot()
	geminiUpstreams := s.router.SelectProtocolCandidates(agentID, appcfg.ProtocolGemini)
	if len(geminiUpstreams) > 0 {
		s.mu.RLock()
		client := s.httpClient
		s.mu.RUnlock()

		for _, upstream := range geminiUpstreams {
			targetURL := buildGeminiModelsURL(upstream)
			upReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil)
			if err != nil {
				continue
			}
			applyUpstreamHeaders(upReq, r.Header, upstream, true, false)
			resp, doErr := client.Do(upReq)
			if doErr != nil {
				continue
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			resp.Body.Close()
			if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
				continue
			}
			ct := resp.Header.Get("Content-Type")
			if ct == "" {
				ct = "application/json; charset=utf-8"
			}
			if cfg.LogBodies {
				s.recordCapturedBody(CapturedBodyRecord{
					Timestamp:    time.Now().Unix(),
					Method:       r.Method,
					Path:         r.URL.Path,
					AgentID:      agentID,
					UpstreamID:   upstream.ID,
					UpstreamName: upstream.Name,
					StatusCode:   resp.StatusCode,
				}, nil, body, false)
			}
			w.Header().Set("Content-Type", ct)
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(body)
			return
		}
	}

	payload := s.router.BuildGeminiModelsList()
	if cfg.LogBodies {
		if raw, err := json.Marshal(payload); err == nil {
			s.recordCapturedBody(CapturedBodyRecord{
				Timestamp:  time.Now().Unix(),
				Method:     r.Method,
				Path:       r.URL.Path,
				AgentID:    agentID,
				StatusCode: http.StatusOK,
			}, nil, raw, false)
		}
	}
	writeJSON(w, http.StatusOK, payload)
}

// handleEmbeddings 将 POST /v1/embeddings 透明转发至 OpenAI 兼容上游并支持故障转移与退避
func (s *Server) handleEmbeddings(w http.ResponseWriter, r *http.Request, agentID string) {
	startTime := time.Now()
	s.totalRequests.Add(1)

	reqBody, err := io.ReadAll(io.LimitReader(r.Body, maxGatewayBodyBytes+1))
	if err != nil {
		s.failedRequests.Add(1)
		writeJSONError(w, http.StatusBadRequest, "Failed to read request body: "+err.Error())
		return
	}
	if len(reqBody) > maxGatewayBodyBytes {
		s.failedRequests.Add(1)
		writeJSONError(w, http.StatusRequestEntityTooLarge, "Request body exceeds size limit")
		return
	}

	reqModel := ""
	if len(reqBody) > 0 {
		reqModel, _ = extractTopLevelModelAndStream(reqBody, true, false)
	}

	cfg := s.router.ConfigSnapshot()
	candidates := s.router.SelectProtocolCandidates(
		agentID,
		appcfg.ProtocolOpenAIChat,
		appcfg.ProtocolOpenAIResponses,
		appcfg.ProtocolGrokResponses,
	)
	if len(candidates) == 0 {
		s.failedRequests.Add(1)
		errMsg := "No healthy OpenAI-compatible upstream available for /v1/embeddings"
		s.recordRequestLog(r.Context(), RequestLog{
			Timestamp:      time.Now().Unix(),
			AgentID:        agentID,
			SourceProtocol: string(appcfg.ProtocolOpenAIChat),
			RequestModel:   reqModel,
			StatusCode:     http.StatusServiceUnavailable,
			LatencyMs:      time.Since(startTime).Milliseconds(),
			ErrorMsg:       errMsg,
		})
		writeJSONError(w, http.StatusServiceUnavailable, errMsg)
		return
	}

	s.mu.RLock()
	client := s.httpClient
	s.mu.RUnlock()

	var lastStatus int
	var lastErrBody []byte
	var lastErrCT string
	var lastErrMsg string
	var lastUpstream appcfg.GatewayUpstream

	for idx, upstream := range candidates {
		lastUpstream = upstream
		outBody, secretLeakAction, blockMsg := s.inspectThirdPartyOutboundSecrets(*cfg, agentID, upstream, reqBody)
		if secretLeakAction == "block" {
			s.failedRequests.Add(1)
			s.recordRequestLog(r.Context(), RequestLog{
				Timestamp:        time.Now().UnixMilli(),
				AgentID:          agentID,
				SourceProtocol:   string(appcfg.ProtocolOpenAIChat),
				TargetProtocol:   string(upstream.Protocol),
				UpstreamID:       upstream.ID,
				UpstreamName:     upstream.Name,
				RequestModel:     reqModel,
				UpstreamModel:    reqModel,
				SecretLeakAction: secretLeakAction,
				StatusCode:       http.StatusBadRequest,
				LatencyMs:        time.Since(startTime).Milliseconds(),
				ErrorMsg:         blockMsg,
			})
			writeJSONError(w, http.StatusBadRequest, blockMsg)
			return
		}
		targetURL := buildEmbeddingsURL(upstream)
		upReq, rerr := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(outBody))
		if rerr != nil {
			s.router.RecordFailure(upstream.ID, time.Since(startTime).Milliseconds(), rerr.Error())
			lastStatus = http.StatusBadGateway
			lastErrMsg = rerr.Error()
			if cfg.EnableFailover && idx+1 < len(candidates) {
				s.failoverCount.Add(1)
				continue
			}
			break
		}
		applyUpstreamHeaders(upReq, r.Header, upstream, true, false)

		attemptStart := time.Now()
		resp, doErr := client.Do(upReq)
		attemptLatency := time.Since(attemptStart).Milliseconds()
		if doErr != nil {
			if r.Context().Err() != nil {
				lastStatus = http.StatusServiceUnavailable
				lastErrMsg = context.Cause(r.Context()).Error()
				break
			}
			s.router.RecordFailure(upstream.ID, attemptLatency, doErr.Error())
			lastStatus = http.StatusBadGateway
			lastErrBody = nil
			lastErrCT = ""
			lastErrMsg = doErr.Error()
			if cfg.EnableFailover && idx+1 < len(candidates) {
				s.failoverCount.Add(1)
				continue
			}
			break
		}

		if shouldFailoverUpstreamStatus(resp.StatusCode, cfg.EnableFailover, idx+1 < len(candidates)) {
			errBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
			resp.Body.Close()
			retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
			errSummary := fmt.Sprintf("HTTP %d: %s", resp.StatusCode, compactErrorSnippet(errBytes))
			s.router.RecordFailureWithCooldown(upstream.ID, attemptLatency, errSummary, retryAfter)
			lastStatus = resp.StatusCode
			lastErrBody = errBytes
			lastErrCT = resp.Header.Get("Content-Type")
			lastErrMsg = errSummary
			if cfg.EnableFailover && idx+1 < len(candidates) {
				s.failoverCount.Add(1)
				continue
			}
			break
		}

		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			s.failedRequests.Add(1)
			writeJSONError(w, http.StatusBadGateway, "Failed to read embeddings response: "+readErr.Error())
			return
		}
		totalLatency := time.Since(startTime).Milliseconds()
		ct := resp.Header.Get("Content-Type")
		if ct == "" {
			ct = "application/json"
		}
		if cfg.LogBodies {
			s.recordCapturedBody(CapturedBodyRecord{
				Timestamp:    time.Now().Unix(),
				Method:       r.Method,
				Path:         r.URL.Path,
				AgentID:      agentID,
				UpstreamID:   upstream.ID,
				UpstreamName: upstream.Name,
				RequestModel: reqModel,
				StatusCode:   resp.StatusCode,
				LatencyMs:    totalLatency,
			}, reqBody, body, false)
		}
		if resp.StatusCode >= 400 {
			s.failedRequests.Add(1)
			s.recordRequestLog(r.Context(), RequestLog{
				Timestamp:      time.Now().Unix(),
				AgentID:        agentID,
				SourceProtocol: string(appcfg.ProtocolOpenAIChat),
				TargetProtocol: string(upstream.Protocol),
				UpstreamID:     upstream.ID,
				UpstreamName:   upstream.Name,
				RequestModel:   reqModel,
				UpstreamModel:  reqModel,
				StatusCode:     resp.StatusCode,
				LatencyMs:      totalLatency,
				ErrorMsg:       compactErrorSnippet(body),
			})
		} else {
			s.router.RecordSuccess(upstream.ID, attemptLatency)
			s.successRequests.Add(1)
			usage := extractUsageByProtocol(appcfg.ProtocolOpenAIChat, body)
			s.totalInputTokens.Add(usage.InputTokens)
			s.recordRequestLog(r.Context(), RequestLog{
				Timestamp:      time.Now().Unix(),
				AgentID:        agentID,
				SourceProtocol: string(appcfg.ProtocolOpenAIChat),
				TargetProtocol: string(upstream.Protocol),
				UpstreamID:     upstream.ID,
				UpstreamName:   upstream.Name,
				RequestModel:   reqModel,
				UpstreamModel:  reqModel,
				StatusCode:     resp.StatusCode,
				LatencyMs:      totalLatency,
				InputTokens:    usage.InputTokens,
			})
		}
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
		return
	}

	s.failedRequests.Add(1)
	if lastStatus == 0 {
		lastStatus = http.StatusBadGateway
	}
	totalLatency := time.Since(startTime).Milliseconds()
	s.recordRequestLog(r.Context(), RequestLog{
		Timestamp:      time.Now().Unix(),
		AgentID:        agentID,
		SourceProtocol: string(appcfg.ProtocolOpenAIChat),
		TargetProtocol: string(lastUpstream.Protocol),
		UpstreamID:     lastUpstream.ID,
		UpstreamName:   lastUpstream.Name,
		RequestModel:   reqModel,
		UpstreamModel:  reqModel,
		StatusCode:     lastStatus,
		LatencyMs:      totalLatency,
		ErrorMsg:       lastErrMsg,
	})
	if cfg.LogBodies {
		s.recordCapturedBody(CapturedBodyRecord{
			Timestamp:    time.Now().Unix(),
			Method:       r.Method,
			Path:         r.URL.Path,
			AgentID:      agentID,
			UpstreamID:   lastUpstream.ID,
			UpstreamName: lastUpstream.Name,
			RequestModel: reqModel,
			StatusCode:   lastStatus,
			LatencyMs:    totalLatency,
		}, reqBody, lastErrBody, false)
	}
	if len(lastErrBody) > 0 {
		if lastErrCT == "" {
			lastErrCT = "application/json"
		}
		w.Header().Set("Content-Type", lastErrCT)
		w.WriteHeader(lastStatus)
		_, _ = w.Write(lastErrBody)
		return
	}
	writeJSONError(w, lastStatus, lastErrMsg)
}

type proxyAttempt struct {
	upstream       appcfg.GatewayUpstream
	oauthAccountID string
}

// handleProxy 执行请求解析、候选上游调度、跨协议转换、流式透传与优先级故障转移
func (s *Server) handleProxy(
	w http.ResponseWriter,
	r *http.Request,
	agentID string,
	sourceProto appcfg.Protocol,
	pathModel string,
	pathStream bool,
	isCountTokens bool,
) {
	startTime := time.Now()
	s.totalRequests.Add(1)

	reqBody, err := io.ReadAll(io.LimitReader(r.Body, maxGatewayBodyBytes+1))
	if err != nil {
		s.failedRequests.Add(1)
		s.recordRequestLog(r.Context(), RequestLog{
			Timestamp: time.Now().Unix(), AgentID: agentID, SourceProtocol: string(sourceProto),
			StatusCode: http.StatusBadRequest, LatencyMs: time.Since(startTime).Milliseconds(), ErrorMsg: err.Error(),
		})
		writeJSONError(w, http.StatusBadRequest, "Failed to read request body: "+err.Error())
		return
	}
	if len(reqBody) > maxGatewayBodyBytes {
		s.failedRequests.Add(1)
		writeJSONError(w, http.StatusRequestEntityTooLarge, "Request body exceeds size limit")
		return
	}

	reqModel := strings.TrimSpace(pathModel)
	isStream := pathStream
	if len(reqBody) > 0 {
		if reqModel == "" || !isStream {
			m, st := extractTopLevelModelAndStream(reqBody, reqModel == "", !isStream)
			if reqModel == "" && m != "" {
				reqModel = m
			}
			if !isStream && st {
				isStream = true
			}
		}
		if reqModel == "" {
			if codec, ok := ir.DefaultRegistry.Get(ir.ProtocolID(sourceProto)); ok {
				if meta, ok := codec.(ir.RequestMetaExtractor); ok {
					m, st := meta.ExtractRequestMeta(reqBody)
					if m != "" {
						reqModel = m
					}
					if st {
						isStream = true
					}
				}
			}
		}
	}

	cfg := s.router.ConfigSnapshot()

	// DoW / Agent 死循环与突发速率检测（默认告警，开启 LoopGuardEnabled 后自动 429 熔断）
	if !isCountTokens && s.secGuard != nil {
		if blocked, reason := s.secGuard.checkAndRecordRequest(*cfg, agentID, reqBody); blocked {
			s.failedRequests.Add(1)
			s.recordRequestLog(r.Context(), RequestLog{
				Timestamp:      time.Now().UnixMilli(),
				AgentID:        agentID,
				SourceProtocol: string(sourceProto),
				RequestModel:   reqModel,
				StatusCode:     http.StatusTooManyRequests,
				LatencyMs:      time.Since(startTime).Milliseconds(),
				ErrorMsg:       reason,
			})
			w.Header().Set("Retry-After", "30")
			writeJSONError(w, http.StatusTooManyRequests, reason)
			return
		}
	}

	routeMode, candidates := s.router.SelectCandidates(agentID, sourceProto, reqModel)

	// 显式 OAuth 账号池（严格默认关闭，仅当 OAuthPoolEnabled==true 且命中 OAuthPoolAgents 时激活）
	poolModel := s.router.ResolveAgentModelOverride(agentID, reqModel)
	if poolModel == "" {
		poolModel = reqModel
	}
	poolCreds := s.selectOAuthPoolCandidatesForRequest(*cfg, agentID, sourceProto, poolModel)
	attempts := make([]proxyAttempt, 0, len(poolCreds)+len(candidates))
	for _, cred := range poolCreds {
		attempts = append(attempts, proxyAttempt{
			upstream:       oauthCredentialToUpstream(cred, sourceProto),
			oauthAccountID: cred.AccountID,
		})
	}
	for _, u := range candidates {
		attempts = append(attempts, proxyAttempt{upstream: u})
	}

	if len(attempts) == 0 {
		s.failedRequests.Add(1)
		errMsg := "No healthy upstream channel available"
		s.recordRequestLog(r.Context(), RequestLog{
			Timestamp:      time.Now().Unix(),
			AgentID:        agentID,
			RouteMode:      string(routeMode),
			SourceProtocol: string(sourceProto),
			RequestModel:   reqModel,
			StatusCode:     http.StatusServiceUnavailable,
			LatencyMs:      time.Since(startTime).Milliseconds(),
			ErrorMsg:       errMsg,
		})
		writeJSONError(w, http.StatusServiceUnavailable, errMsg)
		return
	}

	s.mu.RLock()
	client := s.httpClient
	toolCalls := s.toolCalls
	s.mu.RUnlock()

	var lastStatus int
	var lastErrBody []byte
	var lastErrCT string
	var lastErrMsg string
	var lastUpstream appcfg.GatewayUpstream
	var lastTargetModel string

	for idx, attempt := range attempts {
		upstream := attempt.upstream
		isPoolAttempt := attempt.oauthAccountID != ""
		hasNext := idx+1 < len(attempts)
		canFailover := (cfg.EnableFailover || isPoolAttempt) && hasNext

		lastUpstream = upstream
		mappedReqModel := s.router.ResolveAgentModelOverride(agentID, reqModel)
		targetModel := ResolveTargetModel(upstream, mappedReqModel)
		if mappedReqModel != reqModel && len(upstream.ModelMap) == 0 && !containsModel(upstream.Models, mappedReqModel) {
			targetModel = mappedReqModel
		}
		lastTargetModel = targetModel

		// 非 Anthropic 上游收到 count_tokens 请求时，在本地估算输入 Token 返回兼容格式
		if isCountTokens && upstream.Protocol != appcfg.ProtocolAnthropicMessages {
			estimated := estimateAnthropicInputTokens(reqBody)
			respPayload := map[string]any{"input_tokens": estimated}
			totalLatency := time.Since(startTime).Milliseconds()
			s.successRequests.Add(1)
			s.recordRequestLog(r.Context(), RequestLog{
				Timestamp:      time.Now().Unix(),
				AgentID:        agentID,
				RouteMode:      string(routeMode),
				SourceProtocol: string(sourceProto),
				TargetProtocol: string(upstream.Protocol),
				UpstreamID:     upstream.ID,
				UpstreamName:   upstream.Name,
				RequestModel:   reqModel,
				UpstreamModel:  targetModel,
				StatusCode:     http.StatusOK,
				LatencyMs:      totalLatency,
			})
			if cfg.LogBodies {
				if rawResp, merr := json.Marshal(respPayload); merr == nil {
					s.recordCapturedBody(CapturedBodyRecord{
						Timestamp:    time.Now().Unix(),
						Method:       r.Method,
						Path:         r.URL.Path,
						AgentID:      agentID,
						UpstreamID:   upstream.ID,
						UpstreamName: upstream.Name,
						RequestModel: reqModel,
						StatusCode:   http.StatusOK,
						LatencyMs:    totalLatency,
					}, reqBody, rawResp, false)
				}
			}
			writeJSON(w, http.StatusOK, respPayload)
			return
		}

		outBody, sameProto, terr := toolCalls.prepareOutboundBody(sourceProto, upstream.Protocol, reqBody, reqModel, targetModel, isStream, isCountTokens)
		if terr != nil {
			// 若当前上游协议不兼容且还有后续候选上游，自动跳过尝试下一个兼容上游
			if errors.Is(terr, errUnsupportedProtocol) && hasNext {
				lastStatus = http.StatusBadRequest
				lastErrMsg = terr.Error()
				continue
			}
			s.failedRequests.Add(1)
			s.recordRequestLog(r.Context(), RequestLog{
				Timestamp:      time.Now().Unix(),
				AgentID:        agentID,
				RouteMode:      string(routeMode),
				SourceProtocol: string(sourceProto),
				TargetProtocol: string(upstream.Protocol),
				UpstreamID:     upstream.ID,
				UpstreamName:   upstream.Name,
				RequestModel:   reqModel,
				UpstreamModel:  targetModel,
				StatusCode:     http.StatusBadRequest,
				LatencyMs:      time.Since(startTime).Milliseconds(),
				ErrorMsg:       terr.Error(),
			})
			writeJSONError(w, http.StatusBadRequest, terr.Error())
			return
		}

		// 明文非环回 HTTP 上游提醒
		if IsPlaintextRemoteHTTP(upstream.BaseURL) && s.secGuard != nil {
			s.secGuard.emitAlert(SecurityAlert{
				Kind:         "plaintext_relay",
				Severity:     "high",
				AgentID:      agentID,
				UpstreamID:   upstream.ID,
				UpstreamName: upstream.Name,
				Detail:       fmt.Sprintf("Upstream %s uses unencrypted http:// (%s); API keys and source code are sent in plaintext", upstream.Name, upstream.BaseURL),
				ActionTaken:  "warn",
			}, "plaintext:"+upstream.ID, plaintextWarnThrottle)
		}

		// 第三方中转站出站凭据外泄扫描（warn / redact / block / off），覆盖 count_tokens 等全部外发提示词请求
		var secretLeakAction string
		if !isPoolAttempt {
			var blockMsg string
			outBody, secretLeakAction, blockMsg = s.inspectThirdPartyOutboundSecrets(*cfg, agentID, upstream, outBody)
			if secretLeakAction == "block" {
				s.failedRequests.Add(1)
				s.recordRequestLog(r.Context(), RequestLog{
					Timestamp:        time.Now().UnixMilli(),
					AgentID:          agentID,
					RouteMode:        string(routeMode),
					SourceProtocol:   string(sourceProto),
					TargetProtocol:   string(upstream.Protocol),
					UpstreamID:       upstream.ID,
					UpstreamName:     upstream.Name,
					RequestModel:     reqModel,
					UpstreamModel:    targetModel,
					SecretLeakAction: secretLeakAction,
					StatusCode:       http.StatusBadRequest,
					LatencyMs:        time.Since(startTime).Milliseconds(),
					ErrorMsg:         blockMsg,
				})
				writeJSONError(w, http.StatusBadRequest, blockMsg)
				return
			}
		}

		targetURL := buildUpstreamURL(upstream, targetModel, isStream, isCountTokens, r.URL.RawQuery)
		upReq, rerr := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(outBody))
		if rerr != nil {
			if isPoolAttempt {
				s.recordOAuthPoolFailure(*cfg, attempt.oauthAccountID, 0, rerr.Error())
			} else {
				s.router.RecordFailure(upstream.ID, time.Since(startTime).Milliseconds(), rerr.Error())
			}
			lastStatus = http.StatusBadGateway
			lastErrMsg = rerr.Error()
			if canFailover {
				s.failoverCount.Add(1)
				continue
			}
			break
		}
		applyUpstreamHeaders(upReq, r.Header, upstream, sameProto, isStream)

		attemptStart := time.Now()
		resp, doErr := client.Do(upReq)
		attemptLatency := time.Since(attemptStart).Milliseconds()
		if doErr != nil {
			if r.Context().Err() != nil {
				lastStatus = http.StatusServiceUnavailable
				lastErrMsg = context.Cause(r.Context()).Error()
				break
			}
			// 未向下游写出任何字节，连接错误可安全故障转移
			if isPoolAttempt {
				s.recordOAuthPoolFailure(*cfg, attempt.oauthAccountID, 0, doErr.Error())
			} else {
				s.router.RecordFailure(upstream.ID, attemptLatency, doErr.Error())
			}
			lastStatus = http.StatusBadGateway
			lastErrBody = nil
			lastErrCT = ""
			lastErrMsg = doErr.Error()
			if canFailover {
				s.failoverCount.Add(1)
				continue
			}
			break
		}

		// 429 / 5xx，以及存在下一候选时的 401 / 402 / 403（或 OAuth 账号池轮转场景）触发退避与自动切流
		isAuthOrQuotaCode := resp.StatusCode == http.StatusUnauthorized ||
			resp.StatusCode == http.StatusPaymentRequired ||
			resp.StatusCode == http.StatusForbidden
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 || (isAuthOrQuotaCode && (canFailover || isPoolAttempt)) {
			errBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
			resp.Body.Close()
			retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
			errSummary := fmt.Sprintf("HTTP %d: %s", resp.StatusCode, compactErrorSnippet(errBytes))
			if isPoolAttempt {
				s.recordOAuthPoolFailure(*cfg, attempt.oauthAccountID, retryAfter, errSummary)
			} else {
				s.router.RecordFailureWithCooldown(upstream.ID, attemptLatency, errSummary, retryAfter)
			}
			lastStatus = resp.StatusCode
			lastErrBody = errBytes
			lastErrCT = resp.Header.Get("Content-Type")
			lastErrMsg = errSummary
			if canFailover {
				s.failoverCount.Add(1)
				continue
			}
			break
		}

		// 其他 4xx（或无备选上游时的 401/402/403）原样透传状态码与错误体；若上游显式给出 Retry-After 仍记录冷却
		if resp.StatusCode >= 400 {
			errBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			if retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()); retryAfter > 0 {
				s.router.RecordFailureWithCooldown(upstream.ID, attemptLatency, fmt.Sprintf("HTTP %d: %s", resp.StatusCode, compactErrorSnippet(errBytes)), retryAfter)
			}
			totalLatency := time.Since(startTime).Milliseconds()
			s.failedRequests.Add(1)
			ct := resp.Header.Get("Content-Type")
			if ct == "" {
				ct = "application/json"
			}
			if cfg.LogBodies {
				s.recordCapturedBody(CapturedBodyRecord{
					Timestamp:    time.Now().Unix(),
					Method:       r.Method,
					Path:         r.URL.Path,
					AgentID:      agentID,
					UpstreamID:   upstream.ID,
					UpstreamName: upstream.Name,
					RequestModel: reqModel,
					StatusCode:   resp.StatusCode,
					LatencyMs:    totalLatency,
				}, reqBody, errBytes, false)
			}
			w.Header().Set("Content-Type", ct)
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(errBytes)
			s.recordRequestLog(r.Context(), RequestLog{
				Timestamp:      time.Now().Unix(),
				AgentID:        agentID,
				RouteMode:      string(routeMode),
				SourceProtocol: string(sourceProto),
				TargetProtocol: string(upstream.Protocol),
				UpstreamID:     upstream.ID,
				UpstreamName:   upstream.Name,
				RequestModel:   reqModel,
				UpstreamModel:  targetModel,
				StatusCode:     resp.StatusCode,
				LatencyMs:      totalLatency,
				ErrorMsg:       compactErrorSnippet(errBytes),
			})
			return
		}

		// 上游已返回 2xx，正式提交响应流（此后禁止再切换候选）
		upstreamCT := resp.Header.Get("Content-Type")
		respIsStream := isStream || strings.Contains(strings.ToLower(upstreamCT), "text/event-stream")

		var captureW *bodyCaptureResponseWriter
		destW := w
		if cfg.LogBodies {
			captureW = newBodyCaptureResponseWriter(w, maxCapturedBodyBytes)
			destW = captureW
		}
		identityW := newResponseIdentityWriter(destW, ir.ProtocolID(sourceProto), respIsStream)
		destW = identityW
		modelProbe := newUpstreamModelProbeReader(resp.Body, respIsStream)
		resp.Body = modelProbe

		var usage Usage
		var handleErr error

		isBinaryEventStream := strings.Contains(strings.ToLower(upstreamCT), "application/vnd.amazon.eventstream")
		if sameProto {
			if respIsStream && !isBinaryEventStream {
				usage, handleErr = passthroughSSE(resp, destW, upstream.Protocol)
			} else {
				usage, handleErr = passthroughJSON(resp, destW, upstream.Protocol)
			}
		} else {
			var customTools map[string]bool
			if isSameProtocolFamily(sourceProto, appcfg.ProtocolOpenAIResponses) {
				customTools = extractCustomToolNames(reqBody)
			}
			convertedWriter := &toolCallResponseWriter{ResponseWriter: destW, ids: toolCalls, protocol: sourceProto}
			if respIsStream {
				usage, handleErr = translateStreamResponse(sourceProto, upstream.Protocol, resp, convertedWriter, reqModel, customTools)
			} else {
				usage, handleErr = translateJSONResponse(sourceProto, upstream.Protocol, resp, convertedWriter, reqModel, customTools)
			}
		}
		resp.Body.Close()
		if errors.Is(context.Cause(r.Context()), errGatewayStopping) {
			handleErr = errGatewayStopping
		}

		totalLatency := time.Since(startTime).Milliseconds()
		if cfg.LogBodies && captureW != nil {
			recStatus := resp.StatusCode
			if handleErr != nil {
				recStatus = http.StatusBadGateway
			}
			s.recordCapturedBody(CapturedBodyRecord{
				Timestamp:    time.Now().Unix(),
				Method:       r.Method,
				Path:         r.URL.Path,
				AgentID:      agentID,
				UpstreamID:   upstream.ID,
				UpstreamName: upstream.Name,
				RequestModel: reqModel,
				StatusCode:   recStatus,
				LatencyMs:    totalLatency,
			}, reqBody, captureW.buf.Bytes(), captureW.truncated)
		}

		if handleErr != nil {
			s.failedRequests.Add(1)
			s.recordRequestLog(r.Context(), RequestLog{
				ResponseID:       identityW.id,
				Timestamp:        time.Now().UnixMilli(),
				AgentID:          agentID,
				RouteMode:        string(routeMode),
				SourceProtocol:   string(sourceProto),
				TargetProtocol:   string(upstream.Protocol),
				UpstreamID:       upstream.ID,
				UpstreamName:     upstream.Name,
				RequestModel:     reqModel,
				UpstreamModel:    targetModel,
				StatusCode:       http.StatusBadGateway,
				LatencyMs:        totalLatency,
				InputTokens:      usage.InputTokens,
				OutputTokens:     usage.OutputTokens,
				CacheReadTokens:  usage.CacheReadTokens,
				CacheWriteTokens: usage.CacheWriteTokens,
				ReasoningTokens:  usage.ReasoningTokens,
				ErrorMsg:         handleErr.Error(),
			})
			return
		}

		if isPoolAttempt {
			s.recordOAuthPoolSuccess(attempt.oauthAccountID)
		} else {
			s.router.RecordSuccess(upstream.ID, attemptLatency)
		}
		s.successRequests.Add(1)
		s.totalInputTokens.Add(usage.InputTokens)
		s.totalOutputTokens.Add(usage.OutputTokens)
		s.totalCacheReadTokens.Add(usage.CacheReadTokens)
		s.totalCacheWriteTokens.Add(usage.CacheWriteTokens)
		s.totalReasoningTokens.Add(usage.ReasoningTokens)
		if s.secGuard != nil {
			s.secGuard.recordTokens(*cfg, agentID, usage.InputTokens+usage.OutputTokens)
		}
		respModel := modelProbe.Model()
		expectedModel := strings.TrimSpace(targetModel)
		if expectedModel == "" {
			expectedModel = strings.TrimSpace(reqModel)
		}
		downgraded := false
		if !cfg.DisableModelDowngradeAlert && !isCountTokens && respModel != "" && expectedModel != "" && IsModelDowngrade(expectedModel, respModel) {
			downgraded = true
			if s.secGuard != nil {
				s.secGuard.emitAlert(SecurityAlert{
					Kind:         "model_downgrade",
					Severity:     "high",
					AgentID:      agentID,
					UpstreamID:   upstream.ID,
					UpstreamName: upstream.Name,
					Detail:       fmt.Sprintf("Requested model %q on %s but upstream responded as %q", expectedModel, upstream.Name, respModel),
					ActionTaken:  "warn",
				}, "downgrade:"+upstream.ID+":"+expectedModel+":"+respModel, alertThrottleInterval)
			}
		}
		s.recordRequestLog(r.Context(), RequestLog{
			ResponseID:       identityW.id,
			Timestamp:        time.Now().UnixMilli(),
			AgentID:          agentID,
			RouteMode:        string(routeMode),
			SourceProtocol:   string(sourceProto),
			TargetProtocol:   string(upstream.Protocol),
			UpstreamID:       upstream.ID,
			UpstreamName:     upstream.Name,
			RequestModel:     reqModel,
			UpstreamModel:    targetModel,
			ResponseModel:    respModel,
			ModelDowngraded:  downgraded,
			SecretLeakAction: secretLeakAction,
			StatusCode:       resp.StatusCode,
			LatencyMs:        totalLatency,
			InputTokens:      usage.InputTokens,
			OutputTokens:     usage.OutputTokens,
			CacheReadTokens:  usage.CacheReadTokens,
			CacheWriteTokens: usage.CacheWriteTokens,
			ReasoningTokens:  usage.ReasoningTokens,
		})
		return
	}

	// 全部候选上游均失败，返回最后一次失败状态
	s.failedRequests.Add(1)
	if lastStatus == 0 {
		lastStatus = http.StatusBadGateway
	}
	totalLatency := time.Since(startTime).Milliseconds()
	s.recordRequestLog(r.Context(), RequestLog{
		Timestamp:      time.Now().Unix(),
		AgentID:        agentID,
		RouteMode:      string(routeMode),
		SourceProtocol: string(sourceProto),
		TargetProtocol: string(lastUpstream.Protocol),
		UpstreamID:     lastUpstream.ID,
		UpstreamName:   lastUpstream.Name,
		RequestModel:   reqModel,
		UpstreamModel:  lastTargetModel,
		StatusCode:     lastStatus,
		LatencyMs:      totalLatency,
		ErrorMsg:       lastErrMsg,
	})
	if cfg.LogBodies {
		s.recordCapturedBody(CapturedBodyRecord{
			Timestamp:    time.Now().Unix(),
			Method:       r.Method,
			Path:         r.URL.Path,
			AgentID:      agentID,
			UpstreamID:   lastUpstream.ID,
			UpstreamName: lastUpstream.Name,
			RequestModel: reqModel,
			StatusCode:   lastStatus,
			LatencyMs:    totalLatency,
		}, reqBody, lastErrBody, false)
	}
	if len(lastErrBody) > 0 {
		if lastErrCT == "" {
			lastErrCT = "application/json"
		}
		w.Header().Set("Content-Type", lastErrCT)
		w.WriteHeader(lastStatus)
		_, _ = w.Write(lastErrBody)
		return
	}
	writeJSONError(w, lastStatus, lastErrMsg)
}

// prepareOutboundBody 根据源/目标协议决定同协议模型替换或跨协议请求转换（覆盖 5×5 全协议矩阵）
func prepareOutboundBody(
	sourceProto, targetProto appcfg.Protocol,
	body []byte,
	reqModel, targetModel string,
	isStream bool,
	isCountTokens bool,
) ([]byte, bool, error) {
	if isSameProtocolFamily(sourceProto, targetProto) {
		if codec, ok := ir.DefaultRegistry.Get(ir.ProtocolID(targetProto)); ok {
			return codec.PatchSameProtocolBody(body, reqModel, targetModel), true, nil
		}
		return body, true, nil
	}

	if isCountTokens {
		return body, false, nil
	}

	switch sourceProto {
	case appcfg.ProtocolAnthropicMessages:
		switch targetProto {
		case appcfg.ProtocolOpenAIChat:
			b, err := AnthropicToOpenAIChatReq(body, targetModel)
			return b, false, err
		case appcfg.ProtocolOpenAIResponses:
			b, err := AnthropicToOpenAIResponsesReq(body, targetModel, false)
			return b, false, err
		case appcfg.ProtocolGrokResponses:
			b, err := AnthropicToOpenAIResponsesReq(body, targetModel, true)
			return b, false, err
		case appcfg.ProtocolGemini:
			b, err := AnthropicToGeminiReq(body, targetModel)
			return b, false, err
		}

	case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
		switch targetProto {
		case appcfg.ProtocolOpenAIChat:
			b, err := ResponsesToOpenAIChatReq(body, targetModel)
			return b, false, err
		case appcfg.ProtocolAnthropicMessages:
			b, err := ResponsesToAnthropicReq(body, targetModel)
			return b, false, err
		case appcfg.ProtocolGemini:
			anthBody, err := ResponsesToAnthropicReq(body, targetModel)
			if err != nil {
				return nil, false, err
			}
			b, err := AnthropicToGeminiReq(anthBody, targetModel)
			return b, false, err
		}

	case appcfg.ProtocolOpenAIChat:
		anthBody, err := OpenAIChatToAnthropicReq(body, targetModel)
		if err != nil {
			return nil, false, err
		}
		switch targetProto {
		case appcfg.ProtocolAnthropicMessages:
			return anthBody, false, nil
		case appcfg.ProtocolOpenAIResponses:
			b, err := AnthropicToOpenAIResponsesReq(anthBody, targetModel, false)
			return b, false, err
		case appcfg.ProtocolGrokResponses:
			b, err := AnthropicToOpenAIResponsesReq(anthBody, targetModel, true)
			return b, false, err
		case appcfg.ProtocolGemini:
			b, err := AnthropicToGeminiReq(anthBody, targetModel)
			return b, false, err
		}

	case appcfg.ProtocolGemini:
		resolvedModel := strings.TrimSpace(targetModel)
		if resolvedModel == "" {
			resolvedModel = reqModel
		}
		anthBody, err := GeminiToAnthropicReq(body, resolvedModel, isStream)
		if err != nil {
			return nil, false, err
		}
		switch targetProto {
		case appcfg.ProtocolAnthropicMessages:
			return anthBody, false, nil
		case appcfg.ProtocolOpenAIChat:
			b, err := AnthropicToOpenAIChatReq(anthBody, resolvedModel)
			return b, false, err
		case appcfg.ProtocolOpenAIResponses:
			b, err := AnthropicToOpenAIResponsesReq(anthBody, resolvedModel, false)
			return b, false, err
		case appcfg.ProtocolGrokResponses:
			b, err := AnthropicToOpenAIResponsesReq(anthBody, resolvedModel, true)
			return b, false, err
		}
	}

	// Star Canonical IR 通用跨协议回退：自动承接新增注册协议（如 kiro_eventstream）与既有协议互转
	if srcCodec, okSrc := ir.DefaultRegistry.Get(ir.ProtocolID(sourceProto)); okSrc {
		if dstCodec, okDst := ir.DefaultRegistry.Get(ir.ProtocolID(targetProto)); okDst {
			resolvedModel := strings.TrimSpace(targetModel)
			if resolvedModel == "" {
				resolvedModel = reqModel
			}
			canon, err := srcCodec.DecodeRequest(body, reqModel, isStream)
			if err != nil {
				return nil, false, err
			}
			encoded, err := dstCodec.EncodeRequest(canon, resolvedModel)
			if err != nil {
				return nil, false, err
			}
			return encoded, false, nil
		}
	}

	return nil, false, fmt.Errorf("%w: protocol translation %s -> %s is not supported", errUnsupportedProtocol, sourceProto, targetProto)
}

// upstreamToSpec 将网关上游配置转换为协议驱动层使用的 UpstreamSpec
func upstreamToSpec(upstream appcfg.GatewayUpstream) ir.UpstreamSpec {
	return ir.UpstreamSpec{
		BaseURL:      upstream.BaseURL,
		APIKey:       upstream.APIKey,
		Protocol:     ir.ProtocolID(upstream.Protocol),
		ExtraHeaders: upstream.ExtraHeaders,
	}
}

// hasExplicitAPIVersionPath 委托协议驱动共享工具判断 BaseURL 是否已含显式 API 版本段
func hasExplicitAPIVersionPath(base string) bool {
	return ir.HasExplicitAPIVersionPath(base)
}

// buildUpstreamURL 经协议驱动注册表按目标协议拼接标准上游请求地址
func buildUpstreamURL(upstream appcfg.GatewayUpstream, targetModel string, isStream bool, isCountTokens bool, rawQuery string) string {
	if codec, ok := ir.DefaultRegistry.Get(ir.ProtocolID(upstream.Protocol)); ok {
		return codec.BuildUpstreamURL(upstreamToSpec(upstream), targetModel, isStream, isCountTokens, rawQuery)
	}
	return strings.TrimRight(strings.TrimSpace(upstream.BaseURL), "/")
}

// applyUpstreamHeaders 经协议驱动注册表注入对应官方协议认证头、版本头及自定义扩展头
func applyUpstreamHeaders(upReq *http.Request, incoming http.Header, upstream appcfg.GatewayUpstream, sameProto bool, isStream bool) {
	spec := upstreamToSpec(upstream)
	if codec, ok := ir.DefaultRegistry.Get(spec.Protocol); ok {
		codec.ApplyUpstreamHeaders(upReq, incoming, spec, sameProto, isStream)
		return
	}
	ir.ApplyDefaultUpstreamHeaders(upReq, spec, isStream)
}

// passthroughJSON 同协议非流式响应透传并顺带提取 Usage
func passthroughJSON(resp *http.Response, w http.ResponseWriter, proto appcfg.Protocol) (Usage, error) {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return Usage{}, err
	}
	usage := extractUsageByProtocol(proto, body)
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/json"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(resp.StatusCode)
	_, werr := w.Write(body)
	return usage, werr
}

var (
	sseReaderPool = sync.Pool{
		New: func() any {
			return bufio.NewReaderSize(nil, 64*1024)
		},
	}
	sseDataPrefixBytes = []byte("data:")
	sseDoneBytes       = []byte("[DONE]")
	sseNewlineLF       = []byte("\n")
	sseNewlineCRLF     = []byte("\r\n")
	usageBytesByProto  = map[appcfg.Protocol][]byte{
		appcfg.ProtocolAnthropicMessages: []byte(`"usage"`),
		appcfg.ProtocolOpenAIResponses:   []byte(`"usage"`),
		appcfg.ProtocolGrokResponses:     []byte(`"usage"`),
		appcfg.ProtocolOpenAIChat:        []byte(`"usage"`),
		appcfg.ProtocolGemini:            []byte(`"usageMetadata"`),
	}
)

// passthroughSSE 同协议 SSE 透明流式转发并被动提取 Usage 供统计与日志记录
func passthroughSSE(resp *http.Response, w http.ResponseWriter, proto appcfg.Protocol) (Usage, error) {
	setSSEHeaders(w)
	w.WriteHeader(resp.StatusCode)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	br := sseReaderPool.Get().(*bufio.Reader)
	br.Reset(resp.Body)
	defer func() {
		br.Reset(nil)
		sseReaderPool.Put(br)
	}()

	var merger ir.StreamUsageExtractor
	if codec, ok := ir.DefaultRegistry.Get(ir.ProtocolID(proto)); ok {
		merger, _ = codec.(ir.StreamUsageExtractor)
	}
	usageMarker := usageBytesByProto[proto]
	var irUsage ir.Usage
	var overflow []byte

	processLine := func(line []byte) {
		if merger == nil || len(line) == 0 {
			return
		}
		trimmed := bytes.TrimSpace(line)
		if !bytes.HasPrefix(trimmed, sseDataPrefixBytes) {
			return
		}
		data := bytes.TrimSpace(trimmed[len(sseDataPrefixBytes):])
		if len(data) == 0 || bytes.Equal(data, sseDoneBytes) {
			return
		}
		if usageMarker == nil || ir.ContainsJSONMarkerOrEscapedIdent(data, usageMarker) {
			merger.MergeStreamUsage(data, &irUsage)
		}
	}

	for {
		frag, err := br.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			if len(frag) > 0 {
				if _, werr := w.Write(frag); werr != nil {
					return usageFromIR(irUsage), werr
				}
				if merger != nil {
					overflow = append(overflow, frag...)
				}
			}
			continue
		}
		if len(frag) > 0 {
			if _, werr := w.Write(frag); werr != nil {
				return usageFromIR(irUsage), werr
			}
		}
		if len(overflow) > 0 {
			overflow = append(overflow, frag...)
			processLine(overflow)
			overflow = overflow[:0]
		} else if len(frag) > 0 {
			if flusher != nil && (bytes.Equal(frag, sseNewlineLF) || bytes.Equal(frag, sseNewlineCRLF)) {
				flusher.Flush()
			}
			processLine(frag)
		}
		if err != nil {
			if err == io.EOF {
				if flusher != nil {
					flusher.Flush()
				}
				return usageFromIR(irUsage), nil
			}
			return usageFromIR(irUsage), err
		}
	}
}

// translateJSONResponse 执行跨协议非流式响应转换并写回客户端
func translateJSONResponse(sourceProto, targetProto appcfg.Protocol, resp *http.Response, w http.ResponseWriter, reqModel string, customTools map[string]bool) (Usage, error) {
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return Usage{}, err
	}

	var out []byte
	var usage Usage
	var terr error
	matchedPair := true

	switch sourceProto {
	case appcfg.ProtocolAnthropicMessages:
		switch targetProto {
		case appcfg.ProtocolOpenAIChat:
			out, usage, terr = OpenAIChatToAnthropicResp(raw, reqModel)
		case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
			out, usage, terr = OpenAIResponsesToAnthropicResp(raw, reqModel)
		case appcfg.ProtocolGemini:
			out, usage, terr = GeminiToAnthropicResp(raw, reqModel)
		default:
			matchedPair = false
		}

	case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
		switch targetProto {
		case appcfg.ProtocolOpenAIChat:
			out, usage, terr = openAIChatToResponsesRespWithCustom(raw, reqModel, customTools)
		case appcfg.ProtocolAnthropicMessages:
			out, usage, terr = anthropicToResponsesRespWithCustom(raw, reqModel, customTools)
		case appcfg.ProtocolGemini:
			anthRaw, gUsage, gErr := GeminiToAnthropicResp(raw, reqModel)
			if gErr != nil {
				terr = gErr
			} else {
				out, _, terr = anthropicToResponsesRespWithCustom(anthRaw, reqModel, customTools)
				usage = gUsage
			}
		default:
			matchedPair = false
		}

	case appcfg.ProtocolOpenAIChat:
		switch targetProto {
		case appcfg.ProtocolAnthropicMessages:
			out, usage, terr = AnthropicToOpenAIChatResp(raw, reqModel)
		case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
			anthRaw, rUsage, rErr := OpenAIResponsesToAnthropicResp(raw, reqModel)
			if rErr != nil {
				terr = rErr
			} else {
				out, _, terr = AnthropicToOpenAIChatResp(anthRaw, reqModel)
				usage = rUsage
			}
		case appcfg.ProtocolGemini:
			anthRaw, gUsage, gErr := GeminiToAnthropicResp(raw, reqModel)
			if gErr != nil {
				terr = gErr
			} else {
				out, _, terr = AnthropicToOpenAIChatResp(anthRaw, reqModel)
				usage = gUsage
			}
		default:
			matchedPair = false
		}

	case appcfg.ProtocolGemini:
		switch targetProto {
		case appcfg.ProtocolAnthropicMessages:
			out, usage, terr = AnthropicToGeminiResp(raw, reqModel)
		case appcfg.ProtocolOpenAIChat:
			anthRaw, cUsage, cErr := OpenAIChatToAnthropicResp(raw, reqModel)
			if cErr != nil {
				terr = cErr
			} else {
				out, _, terr = AnthropicToGeminiResp(anthRaw, reqModel)
				usage = cUsage
			}
		case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
			anthRaw, rUsage, rErr := OpenAIResponsesToAnthropicResp(raw, reqModel)
			if rErr != nil {
				terr = rErr
			} else {
				out, _, terr = AnthropicToGeminiResp(anthRaw, reqModel)
				usage = rUsage
			}
		default:
			matchedPair = false
		}

	default:
		matchedPair = false
	}

	if !matchedPair {
		out, usage, terr = translateJSONResponseViaIR(sourceProto, targetProto, raw, reqModel)
	}

	if terr != nil {
		writeJSONError(w, http.StatusBadGateway, "Response protocol translation failed: "+terr.Error())
		return usage, terr
	}
	if tw, ok := w.(*toolCallResponseWriter); ok &&
		(sourceProto == appcfg.ProtocolAnthropicMessages ||
			sourceProto == appcfg.ProtocolOpenAIResponses ||
			sourceProto == appcfg.ProtocolGrokResponses ||
			sourceProto == appcfg.ProtocolOpenAIChat) {
		out, terr = rewriteToolCallBodyShorten(out, sourceProto, tw.ids.shorten)
		if terr != nil {
			writeJSONError(w, http.StatusBadGateway, "Response tool-call ID translation failed: "+terr.Error())
			return usage, terr
		}
	}

	respCT := "application/json"
	if ir.ProtocolID(sourceProto) == ir.ProtocolKiroEventStream {
		respCT = "application/vnd.amazon.eventstream"
	}
	w.Header().Set("Content-Type", respCT)
	w.WriteHeader(http.StatusOK)
	_, werr := w.Write(out)
	return usage, werr
}

// translateJSONResponseViaIR 经协议驱动注册表的 CanonicalResponse 星型枢纽完成通用响应转换
func translateJSONResponseViaIR(sourceProto, targetProto appcfg.Protocol, raw []byte, reqModel string) ([]byte, Usage, error) {
	dstCodec, okDst := ir.DefaultRegistry.Get(ir.ProtocolID(targetProto))
	srcCodec, okSrc := ir.DefaultRegistry.Get(ir.ProtocolID(sourceProto))
	if !okDst || !okSrc {
		return nil, Usage{}, fmt.Errorf("unsupported non-streaming response translation: %s -> %s", targetProto, sourceProto)
	}
	dstRespCodec, okDstR := dstCodec.(ir.ResponseCodec)
	srcRespCodec, okSrcR := srcCodec.(ir.ResponseCodec)
	if !okDstR || !okSrcR {
		return nil, Usage{}, fmt.Errorf("unsupported non-streaming response translation: %s -> %s", targetProto, sourceProto)
	}
	canon, err := dstRespCodec.DecodeResponse(raw, reqModel)
	if err != nil {
		return nil, Usage{}, err
	}
	out, err := srcRespCodec.EncodeResponse(canon, reqModel)
	if err != nil {
		return nil, usageFromIR(canon.Usage), err
	}
	return out, usageFromIR(canon.Usage), nil
}

type streamTranslatorFunc func(io.Reader, http.ResponseWriter, http.Flusher, string) (Usage, error)

func resolveStreamTranslator(sourceProto, targetProto appcfg.Protocol, customTools map[string]bool) (streamTranslatorFunc, error) {
	switch sourceProto {
	case appcfg.ProtocolAnthropicMessages:
		switch targetProto {
		case appcfg.ProtocolOpenAIChat:
			return StreamOpenAIChatToAnthropic, nil
		case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
			return StreamOpenAIResponsesToAnthropic, nil
		case appcfg.ProtocolGemini:
			return StreamGeminiToAnthropic, nil
		case appcfg.ProtocolKiroEventStream:
			return StreamKiroToAnthropic, nil
		}

	case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
		toResponses := func(in io.Reader, dst http.ResponseWriter, fl http.Flusher, m string) (Usage, error) {
			return streamAnthropicToResponsesWithCustom(in, dst, fl, m, customTools)
		}
		switch targetProto {
		case appcfg.ProtocolOpenAIChat:
			return func(in io.Reader, dst http.ResponseWriter, fl http.Flusher, m string) (Usage, error) {
				return streamOpenAIChatToResponsesWithCustom(in, dst, fl, m, customTools)
			}, nil
		case appcfg.ProtocolAnthropicMessages:
			return toResponses, nil
		case appcfg.ProtocolGemini:
			return func(in io.Reader, dst http.ResponseWriter, fl http.Flusher, m string) (Usage, error) {
				return pipeStreamViaAnthropic(in, dst, fl, m, StreamGeminiToAnthropic, toResponses)
			}, nil
		case appcfg.ProtocolKiroEventStream:
			return func(in io.Reader, dst http.ResponseWriter, fl http.Flusher, m string) (Usage, error) {
				return pipeStreamViaAnthropic(in, dst, fl, m, StreamKiroToAnthropic, toResponses)
			}, nil
		}

	case appcfg.ProtocolOpenAIChat:
		switch targetProto {
		case appcfg.ProtocolAnthropicMessages:
			return StreamAnthropicToOpenAIChat, nil
		case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
			return func(in io.Reader, dst http.ResponseWriter, fl http.Flusher, m string) (Usage, error) {
				return pipeStreamViaAnthropic(in, dst, fl, m, StreamOpenAIResponsesToAnthropic, StreamAnthropicToOpenAIChat)
			}, nil
		case appcfg.ProtocolGemini:
			return func(in io.Reader, dst http.ResponseWriter, fl http.Flusher, m string) (Usage, error) {
				return pipeStreamViaAnthropic(in, dst, fl, m, StreamGeminiToAnthropic, StreamAnthropicToOpenAIChat)
			}, nil
		case appcfg.ProtocolKiroEventStream:
			return func(in io.Reader, dst http.ResponseWriter, fl http.Flusher, m string) (Usage, error) {
				return pipeStreamViaAnthropic(in, dst, fl, m, StreamKiroToAnthropic, StreamAnthropicToOpenAIChat)
			}, nil
		}

	case appcfg.ProtocolGemini:
		switch targetProto {
		case appcfg.ProtocolAnthropicMessages:
			return StreamAnthropicToGemini, nil
		case appcfg.ProtocolOpenAIChat:
			return func(in io.Reader, dst http.ResponseWriter, fl http.Flusher, m string) (Usage, error) {
				return pipeStreamViaAnthropic(in, dst, fl, m, StreamOpenAIChatToAnthropic, StreamAnthropicToGemini)
			}, nil
		case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
			return func(in io.Reader, dst http.ResponseWriter, fl http.Flusher, m string) (Usage, error) {
				return pipeStreamViaAnthropic(in, dst, fl, m, StreamOpenAIResponsesToAnthropic, StreamAnthropicToGemini)
			}, nil
		case appcfg.ProtocolKiroEventStream:
			return func(in io.Reader, dst http.ResponseWriter, fl http.Flusher, m string) (Usage, error) {
				return pipeStreamViaAnthropic(in, dst, fl, m, StreamKiroToAnthropic, StreamAnthropicToGemini)
			}, nil
		}
	}

	return nil, fmt.Errorf("unsupported streaming response translation: %s -> %s", targetProto, sourceProto)
}

// translateStreamResponse 执行跨协议 SSE 流式响应实时转换并写回客户端；
// 先校验流式转换器存在再提交 200 SSE 响应头，避免不支持的协议组合返回空 200。
func translateStreamResponse(sourceProto, targetProto appcfg.Protocol, resp *http.Response, w http.ResponseWriter, reqModel string, customTools map[string]bool) (Usage, error) {
	fn, err := resolveStreamTranslator(sourceProto, targetProto, customTools)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return Usage{}, err
	}
	setSSEHeaders(w)
	stream := &streamCommitWriter{ResponseWriter: w}
	usage, err := fn(resp.Body, stream, stream, reqModel)
	if !stream.committed {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		writeJSONError(w, http.StatusBadGateway, err.Error())
	}
	return usage, err
}

// Delay successful status until the translator has actual output; decoding failures before output remain HTTP errors.
type streamCommitWriter struct {
	http.ResponseWriter
	committed bool
}

func (w *streamCommitWriter) Write(body []byte) (int, error) {
	if len(body) == 0 {
		return 0, nil
	}
	if len(body) > 0 && !w.committed {
		w.ResponseWriter.WriteHeader(http.StatusOK)
		w.committed = true
	}
	return w.ResponseWriter.Write(body)
}

func (w *streamCommitWriter) rewriteToolCalls(payload any) error {
	if rewriter, ok := w.ResponseWriter.(interface{ rewriteToolCalls(any) error }); ok {
		return rewriter.rewriteToolCalls(payload)
	}
	return nil
}

func (w *streamCommitWriter) Flush() {
	if w.committed {
		if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
			flusher.Flush()
		}
	}
}

// pipeStreamViaAnthropic 通过管道串联 stage1(上游->Anthropic) 与 stage2(Anthropic->客户端) 实现全矩阵流式互转
func pipeStreamViaAnthropic(
	upstream io.Reader,
	w http.ResponseWriter,
	flusher http.Flusher,
	reqModel string,
	stage1 func(io.Reader, http.ResponseWriter, http.Flusher, string) (Usage, error),
	stage2 func(io.Reader, http.ResponseWriter, http.Flusher, string) (Usage, error),
) (Usage, error) {
	pr, pw := io.Pipe()
	pwResp := &pipeResponseWriter{w: pw, header: make(http.Header)}
	var u1 Usage
	var err1 error
	done := make(chan struct{})
	go func() {
		defer close(done)
		u1, err1 = stage1(upstream, pwResp, nil, reqModel)
		_ = pw.CloseWithError(err1)
	}()
	u2, err2 := stage2(pr, w, flusher, reqModel)
	_ = pr.Close()
	<-done
	if err1 != nil {
		return u1, err1
	}
	if u2.InputTokens > 0 || u2.OutputTokens > 0 {
		return u2, err2
	}
	return u1, err2
}

// pipeResponseWriter 适配器用于将流式转换器输出写入内存管道
type pipeResponseWriter struct {
	w      io.Writer
	header http.Header
}

func (p *pipeResponseWriter) Header() http.Header         { return p.header }
func (p *pipeResponseWriter) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *pipeResponseWriter) WriteHeader(int)             {}

// usageFromIR 将协议驱动层 ir.Usage 转换为网关层 Usage
func usageFromIR(u ir.Usage) Usage {
	return Usage{
		InputTokens:      u.InputTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.CacheReadTokens,
		CacheWriteTokens: u.CacheWriteTokens,
		ReasoningTokens:  u.ReasoningTokens,
	}
}

// usageToIR 将网关层 Usage 转换为协议驱动层 ir.Usage
func usageToIR(u Usage) ir.Usage {
	return ir.Usage{
		InputTokens:      u.InputTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.CacheReadTokens,
		CacheWriteTokens: u.CacheWriteTokens,
		ReasoningTokens:  u.ReasoningTokens,
	}
}

// extractUsageByProtocol 经协议驱动注册表从非流式响应中提取 Usage
func extractUsageByProtocol(proto appcfg.Protocol, body []byte) Usage {
	if codec, ok := ir.DefaultRegistry.Get(ir.ProtocolID(proto)); ok {
		return usageFromIR(codec.ExtractUsage(body))
	}
	return Usage{}
}

// mergeStreamUsage 经协议驱动注册表从同协议 SSE 载荷中提取并合并 Token 统计
func mergeStreamUsage(proto appcfg.Protocol, data []byte, dst *Usage) {
	if dst == nil {
		return
	}
	codec, ok := ir.DefaultRegistry.Get(ir.ProtocolID(proto))
	if !ok {
		return
	}
	merger, ok := codec.(ir.StreamUsageExtractor)
	if !ok {
		return
	}
	irUsage := usageToIR(*dst)
	merger.MergeStreamUsage(data, &irUsage)
	*dst = usageFromIR(irUsage)
}

// estimateAnthropicInputTokens 对跨协议 count_tokens 请求给出保守的本地 Token 估算
func estimateAnthropicInputTokens(body []byte) int64 {
	n := int64(len(body)) / 4
	if n < 1 {
		return 1
	}
	return n
}

// setSSEHeaders 写入标准 SSE 响应头并禁用中间层缓冲
func setSSEHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
}

// compactErrorSnippet 截断上游错误响应体作为单行摘要
func compactErrorSnippet(b []byte) string {
	s := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(string(b), "\r", " "), "\n", " "))
	if len(s) > 240 {
		return s[:240] + "..."
	}
	return s
}

// writeJSON 写入标准 JSON 响应
func writeJSON(w http.ResponseWriter, status int, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// writeJSONError 写入统一结构的网关 JSON 错误响应
func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"type":    "gateway_error",
			"message": msg,
		},
	})
}

func isLoopbackHostName(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

// isLoopbackListenAddr reports whether a TCP listen address binds strictly to loopback.
func isLoopbackListenAddr(addr string) bool {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return true
	}
	host, _, err := net.SplitHostPort(trimmed)
	if err != nil {
		return isLoopbackHostName(trimmed)
	}
	if strings.TrimSpace(host) == "" {
		// ":18787" listens on all interfaces (0.0.0.0 / ::).
		return false
	}
	return isLoopbackHostName(host)
}

func (s *Server) isAllowedRequestHost(rawHost string, allowedOrigins []string) bool {
	s.mu.RLock()
	boundAddr := s.listenAddr
	s.mu.RUnlock()
	if boundAddr == "" || !isLoopbackListenAddr(boundAddr) {
		return true
	}
	h := strings.TrimSpace(rawHost)
	if h == "" {
		return false
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	if isLoopbackHostName(h) {
		return true
	}
	for _, ao := range allowedOrigins {
		if u, err := url.Parse(strings.TrimSpace(ao)); err == nil && strings.EqualFold(u.Hostname(), strings.Trim(h, "[]")) {
			return true
		}
	}
	return false
}

// isAllowedGatewayOrigin verifies that a browser Origin is either a loopback debug origin or explicitly allowlisted.
func isAllowedGatewayOrigin(origin string, allowedOrigins []string) bool {
	if isLocalDebugOrigin(origin) {
		return true
	}
	trimmed := strings.TrimRight(strings.TrimSpace(origin), "/")
	for _, allowed := range allowedOrigins {
		a := strings.TrimRight(strings.TrimSpace(allowed), "/")
		if a == "" {
			continue
		}
		if strings.EqualFold(a, trimmed) {
			return true
		}
	}
	return false
}

// applyCORSHeaders 为本机环回或白名单来源写入受控 CORS 响应头（不再向公网网页放开通配符 *）
func applyCORSHeaders(w http.ResponseWriter, r *http.Request, allowedOrigins []string) {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" && isAllowedGatewayOrigin(origin, allowedOrigins) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Add("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Api-Key, X-Goog-Api-Key, Anthropic-Version, Anthropic-Beta, X-Requested-With")
		w.Header().Set("Access-Control-Max-Age", "86400")
	}
}

// isLocalDebugOrigin 判断 Origin 是否属于本机环回调试来源
func isLocalDebugOrigin(origin string) bool {
	low := strings.ToLower(strings.TrimSpace(origin))
	if strings.HasPrefix(low, "tauri://localhost") {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return isLoopbackHostName(u.Hostname())
}

// buildGeminiModelsURL 拼接 Gemini 上游的 /v1beta/models 列表地址
func buildGeminiModelsURL(upstream appcfg.GatewayUpstream) string {
	base := strings.TrimRight(strings.TrimSpace(upstream.BaseURL), "/")
	lowBase := strings.ToLower(base)
	if strings.HasSuffix(lowBase, "/models") {
		return base
	}
	if hasExplicitAPIVersionPath(base) {
		return base + "/models"
	}
	return base + "/v1beta/models"
}

// buildEmbeddingsURL 拼接 OpenAI 兼容上游的 /v1/embeddings 地址
func buildEmbeddingsURL(upstream appcfg.GatewayUpstream) string {
	base := strings.TrimRight(strings.TrimSpace(upstream.BaseURL), "/")
	lowBase := strings.ToLower(base)
	if strings.HasSuffix(lowBase, "/embeddings") {
		return base
	}
	if hasExplicitAPIVersionPath(base) {
		return base + "/embeddings"
	}
	return base + "/v1/embeddings"
}

// shouldFailoverUpstreamStatus 判断上游 HTTP 状态码是否应触发退避与故障转移（含 401/402/403 在存在备选上游时切流）
func shouldFailoverUpstreamStatus(status int, enableFailover bool, hasNext bool) bool {
	if status == http.StatusTooManyRequests || status >= 500 {
		return true
	}
	if enableFailover && hasNext && (status == http.StatusUnauthorized || status == http.StatusPaymentRequired || status == http.StatusForbidden) {
		return true
	}
	return false
}

// parseRetryAfter 解析上游 Retry-After 响应头（支持整数秒与 HTTP-Date），结果上限为 10 分钟
func parseRetryAfter(raw string, now time.Time) time.Duration {
	v := strings.TrimSpace(raw)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return 0
		}
		d := time.Duration(secs) * time.Second
		if d > maxRetryAfterCooldown {
			return maxRetryAfterCooldown
		}
		return d
	}
	if t, err := http.ParseTime(v); err == nil {
		if !t.After(now) {
			return 0
		}
		d := t.Sub(now)
		if d > maxRetryAfterCooldown {
			return maxRetryAfterCooldown
		}
		return d
	}
	return 0
}

// bodyCaptureResponseWriter 在透传或转换响应的同时，以 32KB 上限截取响应体供 LogBodies 调试查看
type bodyCaptureResponseWriter struct {
	http.ResponseWriter
	limit     int
	buf       bytes.Buffer
	truncated bool
}

func newBodyCaptureResponseWriter(w http.ResponseWriter, limit int) *bodyCaptureResponseWriter {
	if limit <= 0 {
		limit = maxCapturedBodyBytes
	}
	return &bodyCaptureResponseWriter{
		ResponseWriter: w,
		limit:          limit,
	}
}

func (c *bodyCaptureResponseWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		rem := c.limit - c.buf.Len()
		if rem > 0 {
			if len(p) <= rem {
				_, _ = c.buf.Write(p)
			} else {
				_, _ = c.buf.Write(p[:rem])
				c.truncated = true
			}
		} else {
			c.truncated = true
		}
	}
	return c.ResponseWriter.Write(p)
}

func (c *bodyCaptureResponseWriter) Flush() {
	if fl, ok := c.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (c *bodyCaptureResponseWriter) Unwrap() http.ResponseWriter {
	return c.ResponseWriter
}

var (
	reRedactBearer     = regexp.MustCompile(`(?i)\b(Bearer\s+)([^\s"',}\]]+)`)
	reRedactKeyPrefix  = regexp.MustCompile(`\b(sk-[A-Za-z0-9_\-]{6,}|gsk_[A-Za-z0-9_\-]{6,}|xai-[A-Za-z0-9_\-]{6,}|AIza[0-9A-Za-z_\-]{12,}|gh[pou]_[A-Za-z0-9]{10,}|ya29\.[A-Za-z0-9_\-\.]{8,})`)
	reRedactJSONSecret = regexp.MustCompile(`(?i)("(?:api_?key|authorization|cookie|set-cookie|x-api-key|x-goog-api-key|access_token|refresh_token|client_secret|password|secret)"\s*:\s*")([^"]*)(")`)
	reRedactKVSecret   = regexp.MustCompile(`(?i)\b((?:authorization|cookie|set-cookie|x-api-key|x-goog-api-key|api_?key)\s*[:=]\s*)([^\s&;,\r\n"']+)`)
)

// truncateAndRedactBody 将原始抓包内容限制在 32KB 内并自动脱敏常见凭据与敏感字段
func truncateAndRedactBody(raw []byte) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	truncated := false
	data := raw
	if len(data) > maxCapturedBodyBytes {
		data = data[:maxCapturedBodyBytes]
		truncated = true
	}
	text := string(data)
	text = reRedactJSONSecret.ReplaceAllString(text, `${1}[REDACTED]${3}`)
	text = reRedactBearer.ReplaceAllString(text, `${1}[REDACTED]`)
	text = reRedactKVSecret.ReplaceAllString(text, `${1}[REDACTED]`)
	text = reRedactKeyPrefix.ReplaceAllString(text, `[REDACTED]`)
	return text, truncated
}

func skipJSONWhitespace(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

// skipJSONString advances past a JSON string starting at b[i] == '"' using SIMD bytes.IndexByte.
func skipJSONString(b []byte, i int) (int, bool) {
	i++
	for i < len(b) {
		off := bytes.IndexByte(b[i:], '"')
		if off < 0 {
			return 0, false
		}
		quotePos := i + off
		bs := 0
		for p := quotePos - 1; p >= i && b[p] == '\\'; p-- {
			bs++
		}
		if bs%2 == 0 {
			return quotePos + 1, true
		}
		i = quotePos + 1
	}
	return 0, false
}

func skipJSONValue(b []byte, i int) (int, bool) {
	i = skipJSONWhitespace(b, i)
	if i >= len(b) {
		return 0, false
	}
	switch b[i] {
	case '"':
		return skipJSONString(b, i)
	case '{', '[':
		depth := 1
		i++
		for i < len(b) && depth > 0 {
			switch b[i] {
			case '"':
				var ok bool
				i, ok = skipJSONString(b, i)
				if !ok {
					return 0, false
				}
			case '{', '[':
				depth++
				i++
			case '}', ']':
				depth--
				i++
			default:
				i++
			}
		}
		if depth != 0 {
			return 0, false
		}
		return i, true
	default:
		start := i
		for i < len(b) {
			switch b[i] {
			case ',', '}', ']', ' ', '\t', '\r', '\n':
				if i == start {
					return 0, false
				}
				return i, true
			default:
				i++
			}
		}
		if i == start {
			return 0, false
		}
		return i, true
	}
}

// extractTopLevelModelAndStream reads top-level "model" and "stream" fields from a JSON object body
// without decoding nested messages/input/tools arrays, falling back to encoding/json only on exotic syntax.
func extractTopLevelModelAndStream(body []byte, needModel, needStream bool) (model string, stream bool) {
	if len(body) == 0 || (!needModel && !needStream) {
		return "", false
	}
	i := skipJSONWhitespace(body, 0)
	if i >= len(body) || body[i] != '{' {
		return "", false
	}
	i++
	fallback := false
	for {
		i = skipJSONWhitespace(body, i)
		if i >= len(body) {
			fallback = true
			break
		}
		if body[i] == '}' {
			if skipJSONWhitespace(body, i+1) == len(body) {
				return model, stream
			}
			fallback = true
			break
		}
		if body[i] != '"' {
			fallback = true
			break
		}
		keyStart := i
		keyEnd, ok := skipJSONString(body, i)
		if !ok {
			fallback = true
			break
		}
		i = skipJSONWhitespace(body, keyEnd)
		if i >= len(body) || body[i] != ':' {
			fallback = true
			break
		}
		i = skipJSONWhitespace(body, i+1)
		if i >= len(body) {
			fallback = true
			break
		}

		keyRaw := body[keyStart+1 : keyEnd-1]
		isModelKey := false
		isStreamKey := false
		if bytes.IndexByte(keyRaw, '\\') >= 0 {
			var decodedKey string
			if json.Unmarshal(body[keyStart:keyEnd], &decodedKey) != nil {
				fallback = true
				break
			}
			isModelKey = decodedKey == "model"
			isStreamKey = decodedKey == "stream"
			if (!isModelKey && strings.EqualFold(decodedKey, "model")) || (!isStreamKey && strings.EqualFold(decodedKey, "stream")) {
				fallback = true
				break
			}
		} else {
			if len(keyRaw) == 5 {
				if string(keyRaw) == "model" {
					isModelKey = true
				} else if strings.EqualFold(string(keyRaw), "model") {
					fallback = true
					break
				}
			} else if len(keyRaw) == 6 {
				if string(keyRaw) == "stream" {
					isStreamKey = true
				} else if strings.EqualFold(string(keyRaw), "stream") {
					fallback = true
					break
				}
			}
		}

		valStart := i
		valEnd, ok := skipJSONValue(body, i)
		if !ok {
			fallback = true
			break
		}
		valBytes := body[valStart:valEnd]

		if needModel && isModelKey {
			if len(valBytes) < 2 || valBytes[0] != '"' {
				fallback = true
				break
			}
			inner := valBytes[1 : len(valBytes)-1]
			if bytes.IndexByte(inner, '\\') >= 0 {
				var s string
				if json.Unmarshal(valBytes, &s) != nil {
					fallback = true
					break
				}
				model = strings.TrimSpace(s)
			} else {
				model = strings.TrimSpace(string(inner))
			}
		} else if needStream && isStreamKey {
			if bytes.Equal(valBytes, []byte("true")) {
				stream = true
			} else if bytes.Equal(valBytes, []byte("false")) {
				stream = false
			} else {
				fallback = true
				break
			}
		}

		i = skipJSONWhitespace(body, valEnd)
		if i >= len(body) {
			fallback = true
			break
		}
		if body[i] == ',' {
			i++
			continue
		}
		if body[i] == '}' {
			if skipJSONWhitespace(body, i+1) == len(body) {
				return model, stream
			}
			fallback = true
			break
		}
		fallback = true
		break
	}
	if !fallback {
		return model, stream
	}

	model = ""
	stream = false
	var meta map[string]json.RawMessage
	if json.Unmarshal(body, &meta) == nil {
		if needModel {
			model = strings.TrimSpace(ir.RawString(meta["model"]))
		}
		if needStream {
			stream = ir.RawBool(meta["stream"])
		}
	}
	return model, stream
}
