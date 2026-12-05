package sshcore

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/kit/i18n"
)

// TunnelPreset 描述常用内置端口转发模板（一键填充 Local/Remote/Dynamic 规则）
type TunnelPreset struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Category   string     `json:"category"`
	Mode       TunnelMode `json:"mode"`
	BindHost   string     `json:"bindHost"`
	ListenPort int        `json:"listenPort"`
	TargetHost string     `json:"targetHost,omitempty"`
	TargetPort int        `json:"targetPort,omitempty"`
}

// BuiltinTunnelPresets 返回内置高频数据库、Web 控制台、Webhook 穿透与全局 SOCKS5 隧道预设
func BuiltinTunnelPresets() []TunnelPreset {
	return []TunnelPreset{
		{
			ID:         "preset_mysql",
			Name:       "MySQL (3306)",
			Category:   "database",
			Mode:       TunnelLocal,
			BindHost:   "127.0.0.1",
			ListenPort: 3306,
			TargetHost: "127.0.0.1",
			TargetPort: 3306,
		},
		{
			ID:         "preset_redis",
			Name:       "Redis (6379)",
			Category:   "database",
			Mode:       TunnelLocal,
			BindHost:   "127.0.0.1",
			ListenPort: 6379,
			TargetHost: "127.0.0.1",
			TargetPort: 6379,
		},
		{
			ID:         "preset_postgres",
			Name:       "PostgreSQL (5432)",
			Category:   "database",
			Mode:       TunnelLocal,
			BindHost:   "127.0.0.1",
			ListenPort: 5432,
			TargetHost: "127.0.0.1",
			TargetPort: 5432,
		},
		{
			ID:         "preset_web_8080",
			Name:       "Web Console (8080)",
			Category:   "web",
			Mode:       TunnelLocal,
			BindHost:   "127.0.0.1",
			ListenPort: 8080,
			TargetHost: "127.0.0.1",
			TargetPort: 8080,
		},
		{
			ID:         "preset_webhook_remote",
			Name:       "Local Webhook (-R 9000 -> 3000)",
			Category:   "dev",
			Mode:       TunnelRemote,
			BindHost:   "127.0.0.1",
			ListenPort: 9000,
			TargetHost: "127.0.0.1",
			TargetPort: 3000,
		},
		{
			ID:         "preset_socks5",
			Name:       "Global SOCKS5 (-D 1080)",
			Category:   "proxy",
			Mode:       TunnelDynamic,
			BindHost:   "127.0.0.1",
			ListenPort: 1080,
		},
	}
}

// CheckLocalPortAvailable 检测指定本地端口是否空闲；若已被占用则向上探测返回一个可用空闲端口
func CheckLocalPortAvailable(bindHost string, port int) (bool, int) {
	if bindHost == "" {
		bindHost = "127.0.0.1"
	}
	tryBind := func(p int) (int, bool) {
		ln, err := net.Listen("tcp", net.JoinHostPort(bindHost, strconv.Itoa(p)))
		if err != nil {
			return 0, false
		}
		assigned := p
		if ta, ok := ln.Addr().(*net.TCPAddr); ok {
			assigned = ta.Port
		}
		_ = ln.Close()
		return assigned, true
	}

	if port > 0 && port <= 65535 {
		if _, ok := tryBind(port); ok {
			return true, port
		}
		limit := port + 200
		if limit > 65535 {
			limit = 65535
		}
		for p := port + 1; p <= limit; p++ {
			if freePort, ok := tryBind(p); ok {
				return false, freePort
			}
		}
	}
	if freePort, ok := tryBind(0); ok {
		return false, freePort
	}
	return false, 0
}

type desiredTunnel struct {
	rule    TunnelRule
	profile HostProfile
}

// TunnelManager 管理 Local (-L)、Remote (-R) 与 Dynamic SOCKS5 (-D) 端口转发生命周期（含断线自愈意图记录）
type TunnelManager struct {
	pool *Pool

	mu      sync.Mutex
	running map[string]*activeTunnel
	desired map[string]desiredTunnel
}

type activeTunnel struct {
	rule       TunnelRule
	lease      *Lease
	listener   net.Listener
	listenAddr string
	targetAddr string
	startedAt  time.Time
	cancel     context.CancelFunc

	activeConns atomic.Int64
	bytesIn     atomic.Int64
	bytesOut    atomic.Int64
	lastErrMu   sync.Mutex
	lastErr     string
}

func (t *activeTunnel) setErr(err error) {
	if err == nil {
		return
	}
	t.lastErrMu.Lock()
	t.lastErr = err.Error()
	t.lastErrMu.Unlock()
}

func (t *activeTunnel) status() TunnelStatus {
	t.lastErrMu.Lock()
	lastErr := t.lastErr
	t.lastErrMu.Unlock()
	return TunnelStatus{
		RuleID:      t.rule.ID,
		HostID:      t.rule.HostID,
		Name:        t.rule.Name,
		Mode:        t.rule.Mode,
		ListenAddr:  t.listenAddr,
		TargetAddr:  t.targetAddr,
		Running:     true,
		ActiveConns: t.activeConns.Load(),
		BytesIn:     t.bytesIn.Load(),
		BytesOut:    t.bytesOut.Load(),
		StartedAt:   t.startedAt,
		LastErr:     lastErr,
	}
}

// NewTunnelManager 创建端口转发管理器
func NewTunnelManager(pool *Pool) *TunnelManager {
	return &TunnelManager{
		pool:    pool,
		running: map[string]*activeTunnel{},
		desired: map[string]desiredTunnel{},
	}
}

// Start 启动一条端口转发规则（自动复用或建立对应主机的 SSH 连接，并记录自愈期望集合）
func (m *TunnelManager) Start(ctx context.Context, rule TunnelRule, profile HostProfile) (TunnelStatus, error) {
	m.mu.Lock()
	if existing, ok := m.running[rule.ID]; ok {
		m.desired[rule.ID] = desiredTunnel{rule: rule, profile: profile}
		st := existing.status()
		m.mu.Unlock()
		return st, nil
	}
	m.mu.Unlock()

	lease, err := m.pool.Acquire(ctx, profile)
	if err != nil {
		return TunnelStatus{}, i18n.NewError("t_err_ssh_tunnel_connect_failed", "Failed to establish SSH connection for tunnel", nil, err)
	}

	bindHost := rule.BindHost
	if bindHost == "" {
		bindHost = "127.0.0.1"
	}
	listenSpec := net.JoinHostPort(bindHost, strconv.Itoa(rule.ListenPort))

	var (
		ln         net.Listener
		targetAddr string
	)
	switch rule.Mode {
	case TunnelLocal:
		targetAddr = net.JoinHostPort(rule.TargetHost, strconv.Itoa(rule.TargetPort))
		ln, err = net.Listen("tcp", listenSpec)
	case TunnelDynamic:
		targetAddr = i18n.T("t_err_ssh_tunnel_socks5_dynamic")
		ln, err = net.Listen("tcp", listenSpec)
	case TunnelRemote:
		targetAddr = net.JoinHostPort(rule.TargetHost, strconv.Itoa(rule.TargetPort))
		ln, err = lease.Client.Listen("tcp", listenSpec)
	default:
		m.pool.Release(lease.HostID, false)
		return TunnelStatus{}, i18n.NewError("t_err_ssh_tunnel_unsupported_mode", "Unsupported tunnel mode: {mode}", i18n.Args{"mode": rule.Mode}, nil)
	}
	if err != nil {
		m.pool.Release(lease.HostID, false)
		return TunnelStatus{}, i18n.NewError("t_err_ssh_tunnel_bind_failed", "Failed to bind tunnel listener on {addr}", i18n.Args{"addr": listenSpec}, err)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	at := &activeTunnel{
		rule:       rule,
		lease:      lease,
		listener:   ln,
		listenAddr: ln.Addr().String(),
		targetAddr: targetAddr,
		startedAt:  time.Now(),
		cancel:     cancel,
	}

	m.mu.Lock()
	m.running[rule.ID] = at
	m.desired[rule.ID] = desiredTunnel{rule: rule, profile: profile}
	m.mu.Unlock()

	go m.serve(runCtx, at)
	return at.status(), nil
}

// Stop 停止指定隧道并释放监听端口（用户主动停止会从断线自愈集合中移除）
func (m *TunnelManager) Stop(ruleID string) {
	m.mu.Lock()
	at, ok := m.running[ruleID]
	delete(m.running, ruleID)
	delete(m.desired, ruleID)
	m.mu.Unlock()
	if !ok {
		return
	}
	at.cancel()
	_ = at.listener.Close()
	m.pool.Release(at.lease.HostID, false)
}

// StopAll 停止全部运行中的隧道并清空自愈集合
func (m *TunnelManager) StopAll() {
	m.mu.Lock()
	all := make([]*activeTunnel, 0, len(m.running))
	for _, at := range m.running {
		all = append(all, at)
	}
	m.running = map[string]*activeTunnel{}
	m.desired = map[string]desiredTunnel{}
	m.mu.Unlock()
	for _, at := range all {
		at.cancel()
		_ = at.listener.Close()
		m.pool.Release(at.lease.HostID, false)
	}
}

// ResumeHostTunnels 在 SSH 重连成功后自动拉起该主机原运行中但意外断开的全部隧道，返回成功恢复数量
func (m *TunnelManager) ResumeHostTunnels(ctx context.Context, hostID string, profile HostProfile) int {
	var (
		pending []*desiredTunnel
		stale   []*activeTunnel
	)
	m.mu.Lock()
	for id, d := range m.desired {
		targetHostID := d.rule.HostID
		if targetHostID == "" {
			targetHostID = d.profile.ID
		}
		if targetHostID != hostID {
			continue
		}
		if cur, active := m.running[id]; active {
			if cur.lease != nil && !cur.lease.IsClosed() {
				continue
			}
			delete(m.running, id)
			stale = append(stale, cur)
		}
		dc := d
		pending = append(pending, &dc)
	}
	m.mu.Unlock()

	for _, st := range stale {
		st.cancel()
		_ = st.listener.Close()
		if st.lease != nil {
			m.pool.Release(st.lease.HostID, false)
		}
	}

	resumed := 0
	for _, d := range pending {
		useProfile := d.profile
		if profile.Host != "" {
			useProfile = profile
		}
		if _, err := m.Start(ctx, d.rule, useProfile); err == nil {
			resumed++
		}
	}
	return resumed
}

// DesiredCount 返回指定主机（或全部主机）登记在自愈集合中的隧道数量
func (m *TunnelManager) DesiredCount(hostID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if hostID == "" {
		return len(m.desired)
	}
	count := 0
	for _, d := range m.desired {
		targetHostID := d.rule.HostID
		if targetHostID == "" {
			targetHostID = d.profile.ID
		}
		if targetHostID == hostID {
			count++
		}
	}
	return count
}

// IsRunning 查询某条隧道是否正在运行
func (m *TunnelManager) IsRunning(ruleID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.running[ruleID]
	return ok
}

// Statuses 返回所有运行中隧道的实时统计映射
func (m *TunnelManager) Statuses() map[string]TunnelStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]TunnelStatus, len(m.running))
	for id, at := range m.running {
		out[id] = at.status()
	}
	return out
}

func (m *TunnelManager) serve(ctx context.Context, at *activeTunnel) {
	// 当底层 SSH 租约意外断开时立即关闭本地监听，确保 -L/-D 隧道脱离死连接并保留 desired 以便重连自愈
	if at.lease != nil && at.lease.stopCh != nil {
		go func() {
			select {
			case <-ctx.Done():
			case <-at.lease.stopCh:
				_ = at.listener.Close()
			}
		}()
	}

	defer func() {
		// 非用户主动停止（异常断开）时保留 m.desired 以便重连自愈，同时取消子上下文并归还连接池引用
		at.cancel()
		needRelease := false
		m.mu.Lock()
		if cur, ok := m.running[at.rule.ID]; ok && cur == at {
			delete(m.running, at.rule.ID)
			needRelease = true
		}
		m.mu.Unlock()
		_ = at.listener.Close()
		if needRelease && at.lease != nil {
			m.pool.Release(at.lease.HostID, false)
		}
	}()

	for {
		conn, err := at.listener.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
				at.setErr(err)
				return
			}
		}
		go m.handleConn(ctx, at, conn)
	}
}

func (m *TunnelManager) handleConn(ctx context.Context, at *activeTunnel, src net.Conn) {
	at.activeConns.Add(1)
	defer func() {
		_ = src.Close()
		at.activeConns.Add(-1)
	}()

	var (
		dst net.Conn
		err error
	)
	switch at.rule.Mode {
	case TunnelLocal:
		dst, err = at.lease.Client.Dial("tcp", at.targetAddr)
	case TunnelRemote:
		dst, err = (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", at.targetAddr)
	case TunnelDynamic:
		var destAddr string
		destAddr, err = handshakeSOCKS5(src)
		if err != nil {
			at.setErr(err)
			return
		}
		dst, err = at.lease.Client.Dial("tcp", destAddr)
		if err != nil {
			// RFC 1928: 0x05 Connection refused
			_, _ = src.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
			at.setErr(err)
			return
		}
		// RFC 1928: 0x00 Succeeded
		if _, werr := src.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); werr != nil {
			_ = dst.Close()
			return
		}
	}
	if err != nil {
		at.setErr(err)
		return
	}
	defer func() { _ = dst.Close() }()

	done := make(chan struct{}, 2)
	go func() {
		n, _ := io.Copy(dst, src)
		at.bytesOut.Add(n)
		done <- struct{}{}
	}()
	go func() {
		n, _ := io.Copy(src, dst)
		at.bytesIn.Add(n)
		done <- struct{}{}
	}()
	select {
	case <-ctx.Done():
	case <-done:
	}
}

// handshakeSOCKS5 实现最小完备的 RFC 1928 SOCKS5 CONNECT 握手（支持 IPv4 / Domain / IPv6）
func handshakeSOCKS5(conn net.Conn) (string, error) {
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	defer func() { _ = conn.SetDeadline(time.Time{}) }()

	var hdr [2]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return "", err
	}
	if hdr[0] != 0x05 {
		return "", i18n.NewError("t_err_ssh_socks5_invalid_version", "Invalid SOCKS5 version: {ver}", i18n.Args{"ver": hdr[0]}, nil)
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(conn, methods); err != nil {
		return "", err
	}
	// 回复无需认证 (0x00)
	if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
		return "", err
	}

	var req [4]byte
	if _, err := io.ReadFull(conn, req[:]); err != nil {
		return "", err
	}
	if req[0] != 0x05 || req[1] != 0x01 {
		_, _ = conn.Write([]byte{0x05, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return "", i18n.NewError("t_err_ssh_socks5_connect_only", "Only SOCKS5 CONNECT command is supported", nil, nil)
	}

	var host string
	switch req[3] {
	case 0x01: // IPv4
		var ip [4]byte
		if _, err := io.ReadFull(conn, ip[:]); err != nil {
			return "", err
		}
		host = net.IP(ip[:]).String()
	case 0x03: // Domain
		var lb [1]byte
		if _, err := io.ReadFull(conn, lb[:]); err != nil {
			return "", err
		}
		dom := make([]byte, lb[0])
		if _, err := io.ReadFull(conn, dom); err != nil {
			return "", err
		}
		host = string(dom)
	case 0x04: // IPv6
		var ip [16]byte
		if _, err := io.ReadFull(conn, ip[:]); err != nil {
			return "", err
		}
		host = net.IP(ip[:]).String()
	default:
		return "", i18n.NewError("t_err_ssh_socks5_unsupported_atyp", "Unsupported SOCKS5 address type: {atyp}", i18n.Args{"atyp": req[3]}, nil)
	}

	var pb [2]byte
	if _, err := io.ReadFull(conn, pb[:]); err != nil {
		return "", err
	}
	port := int(binary.BigEndian.Uint16(pb[:]))
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}
