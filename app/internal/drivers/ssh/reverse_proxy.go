package sshcore

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/kit/i18n"
)

var defaultLocalProxyCandidates = []string{
	"127.0.0.1:7890",
	"127.0.0.1:7897",
	"127.0.0.1:10808",
	"127.0.0.1:10809",
	"127.0.0.1:1080",
}

// DetectLocalProxyAddr 按环境变量 -> 系统代理 -> 常见本地代理端口并发探测（150ms 有界）返回可用本机代理地址
func DetectLocalProxyAddr() string {
	for _, envKey := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if addr := normalizeLocalProxyAddr(os.Getenv(envKey)); addr != "" {
			return addr
		}
	}
	if sysAddr := normalizeLocalProxyAddr(detectSystemProxyAddr()); sysAddr != "" {
		return sysAddr
	}
	return probeFirstListeningAddr(defaultLocalProxyCandidates, 150*time.Millisecond)
}

func probeFirstListeningAddr(candidates []string, timeout time.Duration) string {
	if len(candidates) == 0 {
		return ""
	}
	if timeout <= 0 {
		timeout = 150 * time.Millisecond
	}
	okList := make([]bool, len(candidates))
	var wg sync.WaitGroup
	for i, cand := range candidates {
		wg.Add(1)
		go func(idx int, addr string) {
			defer wg.Done()
			conn, err := net.DialTimeout("tcp", addr, timeout)
			if err == nil {
				_ = conn.Close()
				okList[idx] = true
			}
		}(i, cand)
	}
	wg.Wait()
	for i, ok := range okList {
		if ok {
			return candidates[i]
		}
	}
	return ""
}

// parseProxyServerSetting 解析 Windows 注册表 ProxyServer 字段（支持 host:port、URL 或 http=...;https=...;socks=... 格式）
func parseProxyServerSetting(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "=") {
		return normalizeLocalProxyAddr(raw)
	}
	// 优先选择 https / http，再回退 socks（socks= 自动保留 socks5:// 协议头）
	priorities := []string{"https=", "http=", "socks="}
	parts := strings.Split(raw, ";")
	for _, pref := range priorities {
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if len(p) > len(pref) && strings.EqualFold(p[:len(pref)], pref) {
				val := strings.TrimSpace(p[len(pref):])
				if pref == "socks=" && val != "" && !strings.Contains(val, "://") {
					val = "socks5://" + val
				}
				if addr := normalizeLocalProxyAddr(val); addr != "" {
					return addr
				}
			}
		}
	}
	return ""
}

func normalizeLocalProxySpec(raw string) (dialAddr, scheme, userinfo, fullURL string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", "", ""
	}
	parseTarget := s
	if !strings.Contains(s, "://") {
		if idx := strings.IndexByte(parseTarget, '/'); idx >= 0 {
			parseTarget = parseTarget[:idx]
		}
		parseTarget = "http://" + parseTarget
	}
	u, err := url.Parse(parseTarget)
	if err != nil || u.Host == "" {
		return "", "", "", ""
	}
	sch := strings.ToLower(strings.TrimSpace(u.Scheme))
	if sch == "socks" {
		sch = "socks5"
	}
	switch sch {
	case "http", "https", "socks5", "socks5h", "socks4", "socks4a":
	default:
		return "", "", "", ""
	}
	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		return "", "", "", ""
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return "", "", "", ""
	}
	host = strings.TrimSpace(host)
	if host == "" {
		host = "127.0.0.1"
	}
	dialAddr = net.JoinHostPort(host, strconv.Itoa(port))
	if u.User != nil {
		userinfo = u.User.String()
	}
	if userinfo != "" {
		fullURL = sch + "://" + userinfo + "@" + dialAddr
	} else {
		fullURL = sch + "://" + dialAddr
	}
	return dialAddr, sch, userinfo, fullURL
}

func normalizeLocalProxyAddr(raw string) string {
	dialAddr, scheme, userinfo, fullURL := normalizeLocalProxySpec(raw)
	if dialAddr == "" {
		return ""
	}
	if scheme != "http" || userinfo != "" {
		return fullURL
	}
	return dialAddr
}

func maskProxyUserinfo(userinfo string) string {
	if userinfo == "" {
		return ""
	}
	if colon := strings.IndexByte(userinfo, ':'); colon >= 0 {
		return userinfo[:colon] + ":***"
	}
	return "***"
}

func formatLocalProxyDisplay(dialAddr, scheme, userinfo string) string {
	if dialAddr == "" {
		return ""
	}
	if userinfo != "" {
		if scheme == "" {
			scheme = "http"
		}
		return scheme + "://" + maskProxyUserinfo(userinfo) + "@" + dialAddr
	}
	if scheme != "" && scheme != "http" {
		return scheme + "://" + dialAddr
	}
	return dialAddr
}

func shellQuoteProxyURL(u string) string {
	if u == "" {
		return "''"
	}
	needsQuote := false
	for _, r := range u {
		isSafe := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == ':' || r == '/' || r == '.' || r == '-' || r == '_' || r == '@' || r == '%' || r == '[' || r == ']' || r == '+'
		if !isSafe {
			needsQuote = true
			break
		}
	}
	if !needsQuote {
		return u
	}
	return "'" + strings.ReplaceAll(u, "'", `'\''`) + "'"
}

// BuildReverseProxyCommands 生成注入远端 Shell 的代理 export 命令与一键撤销 unset 命令；
// 若 remoteAddr 已携带 scheme://[userinfo@]host:port 则保留原协议与凭据，否则默认补全 http://
func BuildReverseProxyCommands(remoteAddr string) (exportCmd, unsetCmd string) {
	remoteAddr = strings.TrimSpace(remoteAddr)
	proxyURL := remoteAddr
	if strings.Contains(remoteAddr, "://") {
		if _, _, _, fullURL := normalizeLocalProxySpec(remoteAddr); fullURL != "" {
			proxyURL = fullURL
		}
	} else {
		proxyURL = "http://" + remoteAddr
	}
	quoted := shellQuoteProxyURL(proxyURL)
	exportCmd = fmt.Sprintf(
		"export http_proxy=%s https_proxy=%s all_proxy=%s HTTP_PROXY=%s HTTPS_PROXY=%s ALL_PROXY=%s",
		quoted, quoted, quoted, quoted, quoted, quoted,
	)
	unsetCmd = "unset http_proxy https_proxy all_proxy HTTP_PROXY HTTPS_PROXY ALL_PROXY"
	return exportCmd, unsetCmd
}

// BuildReverseProxyCommandsForProxy 依据本机代理地址的协议类型与凭据，为远端转发端口生成精确的 export/unset 命令
func BuildReverseProxyCommandsForProxy(remoteAddr, localProxyRaw string) (exportCmd, unsetCmd string) {
	remoteAddr = strings.TrimSpace(remoteAddr)
	remoteHostPort := remoteAddr
	if strings.Contains(remoteAddr, "://") {
		if u, err := url.Parse(remoteAddr); err == nil && u.Host != "" {
			remoteHostPort = u.Host
		}
	}
	_, scheme, userinfo, _ := normalizeLocalProxySpec(localProxyRaw)
	if scheme == "" {
		scheme = "http"
	}
	proxyURL := scheme + "://" + remoteHostPort
	if userinfo != "" {
		proxyURL = scheme + "://" + userinfo + "@" + remoteHostPort
	}
	return BuildReverseProxyCommands(proxyURL)
}

// ReverseProxySession 描述一台远端主机上激活的反向代理注入通道及环境变量命令
type ReverseProxySession struct {
	HostID           string    `json:"hostId"`
	LocalProxyAddr   string    `json:"localProxyAddr"`
	RemoteAddr       string    `json:"remoteAddr"`
	RemotePort       int       `json:"remotePort"`
	ExportCmd        string    `json:"exportCmd"`
	UnsetCmd         string    `json:"unsetCmd"`
	StartedAt        time.Time `json:"startedAt"`
	ActiveConns      int64     `json:"activeConns"`
	BytesTransferred int64     `json:"bytesTransferred"`
}

type activeReverseProxy struct {
	hostID         string
	localProxyAddr string
	localDialAddr  string
	remoteAddr     string
	remotePort     int
	exportCmd      string
	unsetCmd       string
	startedAt      time.Time
	listener       net.Listener
	cancel         context.CancelFunc

	activeConns      atomic.Int64
	bytesTransferred atomic.Int64
}

func (a *activeReverseProxy) snapshot() ReverseProxySession {
	return ReverseProxySession{
		HostID:           a.hostID,
		LocalProxyAddr:   a.localProxyAddr,
		RemoteAddr:       a.remoteAddr,
		RemotePort:       a.remotePort,
		ExportCmd:        a.exportCmd,
		UnsetCmd:         a.unsetCmd,
		StartedAt:        a.startedAt,
		ActiveConns:      a.activeConns.Load(),
		BytesTransferred: a.bytesTransferred.Load(),
	}
}

// ReverseProxyManager 管理每台远端主机的免配置反向代理注入（远端随机端口回连本机代理）
type ReverseProxyManager struct {
	mu       sync.Mutex
	sessions map[string]*activeReverseProxy
}

// NewReverseProxyManager 创建一键反向代理注入管理器
func NewReverseProxyManager() *ReverseProxyManager {
	return &ReverseProxyManager{
		sessions: map[string]*activeReverseProxy{},
	}
}

// Start 在远端 SSH 主机分配随机无冲突监听端口并将流量转发回本机代理端口
func (m *ReverseProxyManager) Start(ctx context.Context, lease *Lease, hostID, localProxyAddr string) (ReverseProxySession, error) {
	if lease == nil || lease.IsClosed() {
		return ReverseProxySession{}, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		hostID = lease.HostID
	}

	rawSpec := strings.TrimSpace(localProxyAddr)
	dialAddr, scheme, userinfo, _ := normalizeLocalProxySpec(rawSpec)
	if dialAddr == "" {
		rawSpec = DetectLocalProxyAddr()
		dialAddr, scheme, userinfo, _ = normalizeLocalProxySpec(rawSpec)
	}
	if dialAddr == "" {
		return ReverseProxySession{}, i18n.NewError("t_err_ssh_revproxy_no_local", "No reachable local proxy address detected", nil, nil)
	}
	displayLocal := formatLocalProxyDisplay(dialAddr, scheme, userinfo)

	if err := ctx.Err(); err != nil {
		return ReverseProxySession{}, err
	}

	// 若该主机已有旧反向代理会话，先优雅停止再重建，避免残留旧端口
	m.Stop(hostID)

	type listenRes struct {
		ln  net.Listener
		err error
	}
	ch := make(chan listenRes, 1)
	go func() {
		ln, err := lease.Client.Listen("tcp", "127.0.0.1:0")
		ch <- listenRes{ln: ln, err: err}
	}()

	var ln net.Listener
	select {
	case <-ctx.Done():
		go func() {
			r := <-ch
			if r.ln != nil {
				_ = r.ln.Close()
			}
		}()
		return ReverseProxySession{}, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return ReverseProxySession{}, i18n.NewError("t_err_ssh_revproxy_listen_failed", "Failed to open remote reverse proxy listener", nil, r.err)
		}
		ln = r.ln
	}

	remotePort := 0
	if ta, ok := ln.Addr().(*net.TCPAddr); ok {
		remotePort = ta.Port
	} else if _, ps, err := net.SplitHostPort(ln.Addr().String()); err == nil {
		remotePort, _ = strconv.Atoi(ps)
	}
	if remotePort <= 0 {
		_ = ln.Close()
		return ReverseProxySession{}, i18n.NewError("t_err_ssh_revproxy_listen_failed", "Failed to allocate remote port for reverse proxy", nil, nil)
	}

	remoteAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(remotePort))
	exportCmd, unsetCmd := BuildReverseProxyCommandsForProxy(remoteAddr, rawSpec)

	runCtx, cancel := context.WithCancel(context.Background())
	ap := &activeReverseProxy{
		hostID:         hostID,
		localProxyAddr: displayLocal,
		localDialAddr:  dialAddr,
		remoteAddr:     remoteAddr,
		remotePort:     remotePort,
		exportCmd:      exportCmd,
		unsetCmd:       unsetCmd,
		startedAt:      time.Now(),
		listener:       ln,
		cancel:         cancel,
	}

	m.mu.Lock()
	if prev, ok := m.sessions[hostID]; ok {
		prev.cancel()
		_ = prev.listener.Close()
	}
	m.sessions[hostID] = ap
	m.mu.Unlock()

	go m.serve(runCtx, ap)
	return ap.snapshot(), nil
}

// Stop 停止指定主机的反向代理注入通道
func (m *ReverseProxyManager) Stop(hostID string) {
	m.mu.Lock()
	ap, ok := m.sessions[hostID]
	delete(m.sessions, hostID)
	m.mu.Unlock()
	if !ok {
		return
	}
	ap.cancel()
	_ = ap.listener.Close()
}

// StopAll 停止所有主机上的反向代理注入通道
func (m *ReverseProxyManager) StopAll() {
	m.mu.Lock()
	all := make([]*activeReverseProxy, 0, len(m.sessions))
	for _, ap := range m.sessions {
		all = append(all, ap)
	}
	m.sessions = map[string]*activeReverseProxy{}
	m.mu.Unlock()

	for _, ap := range all {
		ap.cancel()
		_ = ap.listener.Close()
	}
}

// Active 查询指定主机当前激活的反向代理会话状态
func (m *ReverseProxyManager) Active(hostID string) (ReverseProxySession, bool) {
	m.mu.Lock()
	ap, ok := m.sessions[hostID]
	m.mu.Unlock()
	if !ok {
		return ReverseProxySession{}, false
	}
	return ap.snapshot(), true
}

// ListActive 返回全部活跃反向代理会话快照
func (m *ReverseProxyManager) ListActive() []ReverseProxySession {
	m.mu.Lock()
	out := make([]ReverseProxySession, 0, len(m.sessions))
	for _, ap := range m.sessions {
		out = append(out, ap.snapshot())
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].HostID < out[j].HostID })
	return out
}

func (m *ReverseProxyManager) serve(ctx context.Context, ap *activeReverseProxy) {
	defer func() {
		m.mu.Lock()
		if cur, ok := m.sessions[ap.hostID]; ok && cur == ap {
			delete(m.sessions, ap.hostID)
		}
		m.mu.Unlock()
		_ = ap.listener.Close()
	}()

	for {
		remoteConn, err := ap.listener.Accept()
		if err != nil {
			return
		}
		go m.forwardConn(ctx, ap, remoteConn)
	}
}

func (m *ReverseProxyManager) forwardConn(ctx context.Context, ap *activeReverseProxy, remoteConn net.Conn) {
	ap.activeConns.Add(1)
	defer func() {
		_ = remoteConn.Close()
		ap.activeConns.Add(-1)
	}()

	dialer := &net.Dialer{Timeout: 8 * time.Second}
	dialTarget := ap.localDialAddr
	if dialTarget == "" {
		dialTarget = ap.localProxyAddr
	}
	localConn, err := dialer.DialContext(ctx, "tcp", dialTarget)
	if err != nil {
		return
	}
	defer func() { _ = localConn.Close() }()

	done := make(chan struct{}, 2)
	go func() {
		n, _ := io.Copy(localConn, remoteConn)
		ap.bytesTransferred.Add(n)
		done <- struct{}{}
	}()
	go func() {
		n, _ := io.Copy(remoteConn, localConn)
		ap.bytesTransferred.Add(n)
		done <- struct{}{}
	}()

	select {
	case <-ctx.Done():
	case <-done:
	}
}
