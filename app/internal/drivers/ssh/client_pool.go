package sshcore

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/net/proxy"
)

// OpenSystemSSHAgent 暴露系统 SSH Agent 连接能力，供 ForwardAgent 复用
func OpenSystemSSHAgent() (agent.ExtendedAgent, io.Closer, error) {
	return openSystemSSHAgent()
}

const (
	defaultDialTimeout        = 15 * time.Second
	primarySessionWaitTimeout = 6 * time.Second
)

// Lease 表示一条可被多终端、SFTP、端口转发与远程监控共享的复用 SSH 连接租约
type Lease struct {
	HostID    string
	Profile   HostProfile
	Client    *ssh.Client
	LatencyMs int64
	Connected time.Time

	pool         *Pool
	jumps        []*ssh.Client
	agentClosers []io.Closer
	fwdMu        sync.Mutex
	fwdEnabled   bool
	stopCh       chan struct{}
	closeOnce    sync.Once
	closed       atomic.Bool
	openMu       sync.Mutex
	openSlots    chan struct{}

	// PrimarySessionGate（借鉴 NyaTerm）：保证首个交互式 Shell 优先占用第一条通道，
	// 防止并发启动的 SFTP/监控探测提前消费 sshd 的 pam_motd 欢迎横幅。
	primaryClaimed atomic.Bool
	primaryReady   chan struct{}
	primaryOnce    sync.Once
}

// ClaimPrimarySession 尝试抢占首条交互式 Shell 通道槽位；释放函数必须在请求 Shell 后调用
func (l *Lease) ClaimPrimarySession() func() {
	if l == nil {
		return func() {}
	}
	if !l.primaryClaimed.CompareAndSwap(false, true) {
		return func() {}
	}
	return func() {
		l.primaryOnce.Do(func() {
			close(l.primaryReady)
		})
	}
}

// WaitPrimarySession 让辅助通道（SFTP / 监控 / 远端 Agent 扫描）短暂等待首条交互式 Shell 就绪
func (l *Lease) WaitPrimarySession(ctx context.Context) {
	if l == nil || !l.primaryClaimed.Load() {
		return
	}
	select {
	case <-l.primaryReady:
	case <-ctx.Done():
	case <-time.After(primarySessionWaitTimeout):
	}
}

// NewAuxiliarySession 为 SFTP/监控/单次执行打开一条复用通道（自动礼让首条交互式 Shell）
func (l *Lease) NewAuxiliarySession(ctx context.Context) (*ssh.Session, error) {
	if l == nil || l.Client == nil || l.IsClosed() {
		return nil, i18n.NewError("t_err_ssh_disconnected", "SSH connection is disconnected", nil, nil)
	}
	l.WaitPrimarySession(ctx)
	return l.NewSession(ctx)
}

// NewSession 取消等待时丢弃并关闭迟到的通道，保留同连接上已运行的终端。
func (l *Lease) NewSession(ctx context.Context) (*ssh.Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if l == nil || l.IsClosed() {
		return nil, i18n.NewError("t_err_ssh_disconnected", "SSH connection is disconnected", nil, nil)
	}
	l.openMu.Lock()
	if l.openSlots == nil {
		l.openSlots = make(chan struct{}, 4)
	}
	slots := l.openSlots
	l.openMu.Unlock()
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-l.stopCh:
		return nil, io.ErrClosedPipe
	}
	if err := ctx.Err(); err != nil {
		<-slots
		return nil, err
	}
	type result struct {
		session *ssh.Session
		err     error
	}
	done := make(chan result)
	go func() {
		defer func() { <-slots }()
		session, err := l.Client.NewSession()
		select {
		case done <- result{session, err}:
		case <-ctx.Done():
			if session != nil {
				_ = session.Close()
			}
		case <-l.stopCh:
			if session != nil {
				_ = session.Close()
			}
		}
	}()
	select {
	case r := <-done:
		if err := ctx.Err(); err != nil {
			if r.session != nil {
				go func() { _ = r.session.Close() }()
			}
			return nil, err
		}
		return r.session, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-l.stopCh:
		return nil, io.ErrClosedPipe
	}
}

// IsClosed 返回底层连接是否已关闭
func (l *Lease) IsClosed() bool {
	if l == nil || l.closed.Load() || l.Client == nil {
		return true
	}
	return false
}

// EnsureAgentForwarding 在当前复用连接上幂等挂载本机 SSH Agent 转发处理器（随连接关闭自动回收）
func (l *Lease) EnsureAgentForwarding() error {
	if l == nil || l.IsClosed() {
		return i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	l.fwdMu.Lock()
	defer l.fwdMu.Unlock()
	if l.fwdEnabled {
		return nil
	}
	ag, closer, err := openSystemSSHAgent()
	if err != nil {
		return err
	}
	if err := agent.ForwardToAgent(l.Client, ag); err != nil {
		_ = closer.Close()
		return err
	}
	l.agentClosers = append(l.agentClosers, closer)
	l.fwdEnabled = true
	return nil
}

func (l *Lease) closeAll() {
	l.closeOnce.Do(func() {
		l.closed.Store(true)
		l.primaryOnce.Do(func() { close(l.primaryReady) })
		close(l.stopCh)
		if l.Client != nil {
			_ = l.Client.Close()
		}
		for i := len(l.jumps) - 1; i >= 0; i-- {
			if l.jumps[i] != nil {
				_ = l.jumps[i].Close()
			}
		}
		for _, c := range l.agentClosers {
			if c != nil {
				_ = c.Close()
			}
		}
	})
}

// Pool 管理全局 SSH 单连接多路复用池，支持引用计数、自动保活、跳板机链、2FA 挑战与首次指纹确认
type Pool struct {
	store *Store

	mu                 sync.Mutex
	leases             map[string]*Lease
	refs               map[string]int
	onState            func(hostID string, connected bool, errMsg string)
	challengeFn        func(ctx context.Context, req AuthChallengeRequest) ([]string, error)
	hostKeyConfirmFn   func(ctx context.Context, req HostKeyConfirmRequest) (bool, error)
	confirmUnknownHost bool
}

// NewPool 创建 SSH 连接复用池
func NewPool(store *Store) *Pool {
	return &Pool{
		store:  store,
		leases: map[string]*Lease{},
		refs:   map[string]int{},
	}
}

// SetStateHook 注册连接上下线状态回调
func (p *Pool) SetStateHook(fn func(hostID string, connected bool, errMsg string)) {
	p.mu.Lock()
	p.onState = fn
	p.mu.Unlock()
}

// SetChallengeHandler 注册交互式 2FA/OTP 动态认证回调
func (p *Pool) SetChallengeHandler(fn func(ctx context.Context, req AuthChallengeRequest) ([]string, error)) {
	p.mu.Lock()
	p.challengeFn = fn
	p.mu.Unlock()
}

// SetHostKeyConfirmHandler 注册首次连接未知主机指纹人工核验回调及开关
func (p *Pool) SetHostKeyConfirmHandler(confirmUnknown bool, fn func(ctx context.Context, req HostKeyConfirmRequest) (bool, error)) {
	p.mu.Lock()
	p.confirmUnknownHost = confirmUnknown
	p.hostKeyConfirmFn = fn
	p.mu.Unlock()
}

// SetConfirmUnknownHostKey 动态切换首次连接未知主机是否弹窗核验指纹
func (p *Pool) SetConfirmUnknownHostKey(confirm bool) {
	p.mu.Lock()
	p.confirmUnknownHost = confirm
	p.mu.Unlock()
}

// GetActiveLease 查询已存在的活跃连接（不增加引用、不触发新建连）
func (p *Pool) GetActiveLease(hostID string) (*Lease, bool) {
	if p == nil {
		return nil, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	l, ok := p.leases[hostID]
	if !ok || l.IsClosed() {
		return nil, false
	}
	return l, true
}

// ActiveHostIDs 返回当前所有已连接在线的主机 ID 列表
func (p *Pool) ActiveHostIDs() []string {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for id, l := range p.leases {
		if l != nil && !l.IsClosed() {
			out = append(out, id)
		}
	}
	return out
}

// Acquire 获取或建立目标主机的复用 SSH 连接租约，并递增引用计数
func (p *Pool) Acquire(ctx context.Context, profile HostProfile) (*Lease, error) {
	key := profile.ID
	var folders []Folder
	if key == "" {
		folders = p.loadFolders()
		profile = resolveProfileFolders(profile, folders)
		key = profile.EndpointLabel()
	}

	p.mu.Lock()
	if existing, ok := p.leases[key]; ok && !existing.IsClosed() {
		p.refs[key]++
		p.mu.Unlock()
		return existing, nil
	}
	p.mu.Unlock()

	if folders == nil {
		folders = p.loadFolders()
		profile = resolveProfileFolders(profile, folders)
	}

	visited := map[string]bool{}
	started := time.Now()
	client, jumps, closers, err := p.dialChain(ctx, profile, visited, folders)
	if err != nil {
		p.notifyState(key, false, err.Error())
		return nil, err
	}
	latency := time.Since(started).Milliseconds()

	lease := &Lease{
		HostID:       key,
		Profile:      profile,
		Client:       client,
		LatencyMs:    latency,
		Connected:    time.Now(),
		pool:         p,
		jumps:        jumps,
		agentClosers: closers,
		stopCh:       make(chan struct{}),
		primaryReady: make(chan struct{}),
	}

	p.mu.Lock()
	if existing, ok := p.leases[key]; ok && !existing.IsClosed() {
		// 并发建连竞态：复用先建立好的连接，关闭刚多建的
		p.refs[key]++
		p.mu.Unlock()
		lease.closeAll()
		return existing, nil
	}
	p.leases[key] = lease
	p.refs[key] = 1
	p.mu.Unlock()

	go p.watchLease(lease)
	p.notifyState(key, true, "")
	return lease, nil
}

// Release 递减租约引用计数；仅当引用归零且 force=true 或调用 Disconnect 时才主动断开
func (p *Pool) Release(hostID string, disconnectIfIdle bool) {
	p.mu.Lock()
	if p.refs[hostID] > 0 {
		p.refs[hostID]--
	}
	var toClose *Lease
	if disconnectIfIdle && p.refs[hostID] <= 0 {
		toClose = p.leases[hostID]
		delete(p.leases, hostID)
		delete(p.refs, hostID)
	}
	p.mu.Unlock()
	if toClose != nil {
		toClose.closeAll()
		p.notifyState(hostID, false, "")
	}
}

// Disconnect 强制断开指定主机的复用连接
func (p *Pool) Disconnect(hostID string) {
	p.mu.Lock()
	toClose := p.leases[hostID]
	delete(p.leases, hostID)
	delete(p.refs, hostID)
	p.mu.Unlock()
	if toClose != nil {
		toClose.closeAll()
		p.notifyState(hostID, false, "")
	}
}

// CloseAll 关闭连接池中的全部 SSH 连接（用于应用退出收尾）
func (p *Pool) CloseAll() {
	p.mu.Lock()
	all := make([]*Lease, 0, len(p.leases))
	for _, l := range p.leases {
		all = append(all, l)
	}
	p.leases = map[string]*Lease{}
	p.refs = map[string]int{}
	p.mu.Unlock()
	for _, l := range all {
		l.closeAll()
	}
}

func (p *Pool) notifyState(hostID string, connected bool, errMsg string) {
	p.mu.Lock()
	cb := p.onState
	p.mu.Unlock()
	if cb != nil {
		cb(hostID, connected, errMsg)
	}
}

func (p *Pool) watchLease(l *Lease) {
	// 监控底层连接自然断开
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- l.Client.Wait()
	}()

	interval := time.Duration(l.Profile.EffectiveKeepAlive()) * time.Second
	var ticker *time.Ticker
	var tickCh <-chan time.Time
	if interval > 0 {
		ticker = time.NewTicker(interval)
		tickCh = ticker.C
		defer ticker.Stop()
	}

	missed := 0
	var inflightCh chan error
	reqTimeout := interval
	if reqTimeout <= 0 || reqTimeout > 10*time.Second {
		reqTimeout = 10 * time.Second
	}
	if reqTimeout < 200*time.Millisecond {
		reqTimeout = 200 * time.Millisecond
	}
	for {
		select {
		case <-l.stopCh:
			return
		case err := <-doneCh:
			p.evictLease(l, err)
			return
		case <-tickCh:
			if inflightCh == nil {
				ch := make(chan error, 1)
				inflightCh = ch
				go func() {
					_, _, err := l.Client.SendRequest("keepalive@openssh.com", true, nil)
					ch <- err
				}()
			}
			timer := time.NewTimer(reqTimeout)
			select {
			case <-l.stopCh:
				timer.Stop()
				return
			case err := <-doneCh:
				timer.Stop()
				p.evictLease(l, err)
				return
			case err := <-inflightCh:
				timer.Stop()
				inflightCh = nil
				if err != nil {
					missed++
					if missed >= 3 {
						p.evictLease(l, i18n.NewError("t_err_ssh_keepalive_timeout", "SSH keepalive timed out", nil, err))
						return
					}
				} else {
					missed = 0
				}
			case <-timer.C:
				missed++
				if missed >= 3 {
					p.evictLease(l, i18n.NewError("t_err_ssh_keepalive_timeout", "SSH keepalive timed out", nil, context.DeadlineExceeded))
					return
				}
			}
		}
	}
}

func (p *Pool) evictLease(l *Lease, err error) {
	l.closeAll()
	p.mu.Lock()
	if cur, ok := p.leases[l.HostID]; ok && cur == l {
		delete(p.leases, l.HostID)
		delete(p.refs, l.HostID)
	}
	p.mu.Unlock()
	msg := ""
	if err != nil && !errors.Is(err, io.EOF) {
		msg = err.Error()
	}
	p.notifyState(l.HostID, false, msg)
}

func (p *Pool) loadFolders() []Folder {
	if p == nil || p.store == nil {
		return []Folder{}
	}
	folders, err := p.store.ListFolders()
	if err != nil || folders == nil {
		return []Folder{}
	}
	return folders
}

func resolveProfileFolders(profile HostProfile, folders []Folder) HostProfile {
	if len(folders) > 0 && profile.InheritFolderDefaults && strings.TrimSpace(profile.FolderID) != "" {
		eff, _ := ResolveEffectiveHost(profile, folders)
		return eff
	}
	return profile
}

func (p *Pool) dialChain(ctx context.Context, profile HostProfile, visited map[string]bool, folders []Folder) (*ssh.Client, []*ssh.Client, []io.Closer, error) {
	if folders == nil {
		folders = p.loadFolders()
	}
	profile = resolveProfileFolders(profile, folders)

	visitKey := profile.ID
	if visitKey == "" {
		visitKey = profile.EndpointLabel()
	}
	if visited[visitKey] {
		return nil, nil, nil, i18n.NewError("t_err_ssh_jump_cycle", "Circular jump host configuration detected: {name}", i18n.Args{"name": profile.Name}, nil)
	}
	visited[visitKey] = true

	addr := net.JoinHostPort(profile.Host, strconv.Itoa(profile.EffectivePort()))
	cfg, closers, err := p.buildClientConfig(ctx, profile, addr)
	if err != nil {
		return nil, nil, nil, err
	}

	var (
		rawConn net.Conn
		jumps   []*ssh.Client
	)

	// 1. 若配置了跳板机，递归连上跳板机后经由 direct-tcpip 隧道拨号
	if strings.TrimSpace(profile.JumpHostID) != "" {
		if p.store == nil {
			closeAllClosers(closers)
			return nil, nil, nil, i18n.NewError("t_err_ssh_jump_no_store", "Cannot resolve jump host {id} (host store not attached)", i18n.Args{"id": profile.JumpHostID}, nil)
		}
		jumpProfile, ok, gerr := p.store.GetHost(profile.JumpHostID)
		if gerr != nil || !ok {
			closeAllClosers(closers)
			return nil, nil, nil, i18n.NewError("t_err_ssh_jump_not_found", "Jump host configuration not found: {id}", i18n.Args{"id": profile.JumpHostID}, nil)
		}
		jumpClient, prevJumps, jumpClosers, derr := p.dialChain(ctx, jumpProfile, visited, folders)
		if derr != nil {
			closeAllClosers(closers)
			return nil, nil, nil, i18n.NewError("t_err_ssh_jump_connect_failed", "Failed to connect to jump host {name}", i18n.Args{"name": jumpProfile.Name}, derr)
		}
		jumps = append(prevJumps, jumpClient)
		closers = append(closers, jumpClosers...)

		rawConn, err = jumpClient.Dial("tcp", addr)
		if err != nil {
			closeAllSSHClients(jumps)
			closeAllClosers(closers)
			return nil, nil, nil, i18n.NewError("t_err_ssh_jump_dial_target_failed", "Failed to connect to {addr} via jump host {name}", i18n.Args{"name": jumpProfile.Name, "addr": addr}, err)
		}
	} else {
		rawConn, err = dialTransport(ctx, profile, addr)
		if err != nil {
			closeAllClosers(closers)
			return nil, nil, nil, err
		}
	}

	// 支持 ctx 取消中断握手
	type handshakeRes struct {
		c     ssh.Conn
		chans <-chan ssh.NewChannel
		reqs  <-chan *ssh.Request
		err   error
	}
	resCh := make(chan handshakeRes, 1)
	go func() {
		c, chans, reqs, herr := ssh.NewClientConn(rawConn, addr, cfg)
		resCh <- handshakeRes{c, chans, reqs, herr}
	}()

	var hs handshakeRes
	select {
	case <-ctx.Done():
		_ = rawConn.Close()
		closeAllSSHClients(jumps)
		closeAllClosers(closers)
		return nil, nil, nil, i18n.NewError("t_err_ssh_handshake_timeout", "SSH handshake canceled or timed out", nil, ctx.Err())
	case hs = <-resCh:
	}

	if hs.err != nil {
		_ = rawConn.Close()
		closeAllSSHClients(jumps)
		closeAllClosers(closers)
		return nil, nil, nil, i18n.NewError("t_err_ssh_auth_handshake_failed", "SSH authentication or handshake failed ({addr})", i18n.Args{"addr": addr}, hs.err)
	}
	return ssh.NewClient(hs.c, hs.chans, hs.reqs), jumps, closers, nil
}

func (p *Pool) buildClientConfig(ctx context.Context, profile HostProfile, hostAddr string) (*ssh.ClientConfig, []io.Closer, error) {
	var (
		auths   []ssh.AuthMethod
		closers []io.Closer
	)

	addPrivateKey := func() error {
		var keyBytes []byte
		passphrase := profile.Passphrase
		// 1. 优先解析密钥库托管密钥（KeyID）：严格使用托管密钥自身口令，避免旧本地私钥口令覆盖导致解密失败
		if strings.TrimSpace(profile.KeyID) != "" {
			if p.store == nil {
				return i18n.NewError("t_err_ssh_read_key_failed", "Failed to read private key file {path}", i18n.Args{"path": profile.KeyID}, nil)
			}
			rec, found, kerr := p.store.GetKey(profile.KeyID)
			if kerr != nil || !found || strings.TrimSpace(rec.PrivateKey) == "" {
				return i18n.NewError("t_err_ssh_read_key_failed", "Failed to read private key file {path}", i18n.Args{"path": profile.KeyID}, kerr)
			}
			keyBytes = []byte(rec.PrivateKey)
			passphrase = rec.Passphrase
		}
		if len(keyBytes) == 0 && strings.TrimSpace(profile.KeyContent) != "" {
			keyBytes = []byte(profile.KeyContent)
		} else if len(keyBytes) == 0 && strings.TrimSpace(profile.KeyPath) != "" {
			raw, err := os.ReadFile(expandTildePath(profile.KeyPath))
			if err != nil {
				return i18n.NewError("t_err_ssh_read_key_failed", "Failed to read private key file {path}", i18n.Args{"path": profile.KeyPath}, err)
			}
			keyBytes = raw
		}
		if len(keyBytes) == 0 {
			return nil
		}
		var (
			signer ssh.Signer
			err    error
		)
		if passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(keyBytes, []byte(passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey(keyBytes)
		}
		if err != nil {
			return i18n.NewError("t_err_ssh_parse_key_failed", "Failed to parse SSH private key", nil, err)
		}
		auths = append(auths, ssh.PublicKeys(signer))
		return nil
	}

	addAgent := func() {
		if ag, closer, err := openSystemSSHAgent(); err == nil {
			closers = append(closers, closer)
			auths = append(auths, ssh.PublicKeysCallback(ag.Signers))
		}
	}

	pw := profile.Password
	totpSec := profile.TOTPSecret
	usedSavedPassword := false
	usedAutoTOTP := false

	// 统一 KeyboardInteractive 处理器：自动区分静态密码 / 托管 TOTP 自动算码 / 交互式 2FA 弹窗输入
	addKeyboardInteractive := func() {
		p.mu.Lock()
		chFn := p.challengeFn
		p.mu.Unlock()
		if pw == "" && totpSec == "" && chFn == nil {
			return
		}
		auths = append(auths, ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
			if len(questions) == 0 {
				return nil, nil
			}
			ans := make([]string, len(questions))
			needPrompt := false
			for i, q := range questions {
				switch {
				case IsOTPChallengePrompt(q) && totpSec != "" && !usedAutoTOTP:
					if code, _, terr := GenerateTOTPCode(totpSec, time.Now()); terr == nil {
						ans[i] = code
						usedAutoTOTP = true
						continue
					}
					needPrompt = true
				case IsPasswordChallengePrompt(q) && pw != "" && !usedSavedPassword:
					ans[i] = pw
					usedSavedPassword = true
				case !IsOTPChallengePrompt(q) && pw != "" && !usedSavedPassword && len(questions) == 1 && chFn == nil:
					ans[i] = pw
					usedSavedPassword = true
				default:
					needPrompt = true
				}
			}
			if !needPrompt {
				return ans, nil
			}
			if chFn == nil {
				// 无交互处理器时对剩余问题回退密码（兼容无 UI 单测环境）
				for i := range questions {
					if ans[i] == "" {
						ans[i] = pw
					}
				}
				return ans, nil
			}
			prompted, perr := chFn(ctx, AuthChallengeRequest{
				HostID:      profile.ID,
				HostName:    profile.Name,
				Endpoint:    profile.EndpointLabel(),
				User:        user,
				Instruction: instruction,
				Questions:   questions,
				Echos:       echos,
			})
			if perr != nil {
				return nil, perr
			}
			for i := range questions {
				if i < len(prompted) && prompted[i] != "" {
					ans[i] = prompted[i]
				}
			}
			return ans, nil
		}))
	}

	addPassword := func() {
		if pw != "" {
			auths = append(auths, ssh.Password(pw))
		}
	}

	switch profile.AuthType {
	case AuthKey:
		if err := addPrivateKey(); err != nil {
			return nil, nil, err
		}
		addAgent()
		addPassword()
		addKeyboardInteractive()
	case AuthAgent:
		addAgent()
		_ = addPrivateKey()
		addPassword()
		addKeyboardInteractive()
	case AuthKeyAndPassword:
		if err := addPrivateKey(); err != nil {
			return nil, nil, err
		}
		addPassword()
		addKeyboardInteractive()
	default:
		addPassword()
		addKeyboardInteractive()
		_ = addPrivateKey()
		addAgent()
	}

	if len(auths) == 0 {
		closeAllClosers(closers)
		return nil, nil, i18n.NewError("t_err_ssh_no_auth_method", "No usable SSH authentication method provided (configure password, private key, or start ssh-agent)", nil, nil)
	}

	user := strings.TrimSpace(profile.User)
	if user == "" {
		user = "root"
	}

	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            auths,
		HostKeyCallback: p.tofuHostKeyCallback(ctx, profile, hostAddr),
		Timeout:         profile.EffectiveConnectTimeout(),
	}
	return cfg, closers, nil
}

// tofuHostKeyCallback 实现 TOFU（默认首次静默信任，开启 ConfirmUnknownHostKey 时弹窗核验 SHA256 指纹，指纹突变或存储异常一律拒连防 MITM）
func (p *Pool) tofuHostKeyCallback(ctx context.Context, profile HostProfile, hostAddr string) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(key)
		pubStr := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))

		confirmUnknown := func() error {
			p.mu.Lock()
			confirmReq := p.confirmUnknownHost
			confirmFn := p.hostKeyConfirmFn
			p.mu.Unlock()
			if !confirmReq {
				return nil
			}
			if confirmFn == nil {
				return i18n.NewError("t_err_ssh_hostkey_rejected", "Connection rejected: untrusted host fingerprint for {host}", i18n.Args{"host": hostAddr}, nil)
			}
			approved, cerr := confirmFn(ctx, HostKeyConfirmRequest{
				HostID:      profile.ID,
				HostName:    profile.Name,
				HostAddr:    hostAddr,
				KeyType:     key.Type(),
				Fingerprint: fp,
				PublicKey:   pubStr,
			})
			if cerr != nil {
				return cerr
			}
			if !approved {
				return i18n.NewError("t_err_ssh_hostkey_rejected", "Connection rejected: untrusted host fingerprint for {host}", i18n.Args{"host": hostAddr}, nil)
			}
			return nil
		}

		if p.store == nil {
			return confirmUnknown()
		}
		existing, found, err := p.store.GetKnownHost(hostAddr)
		if err != nil {
			// 数据库读取失败必须 fail-closed，绝不静默跳过指纹保护
			return fmt.Errorf("read known_hosts for %s: %w", hostAddr, err)
		}
		if !found {
			if err := confirmUnknown(); err != nil {
				return err
			}
			if serr := p.store.SaveKnownHost(KnownHostEntry{
				HostAddr:    hostAddr,
				KeyType:     key.Type(),
				Fingerprint: fp,
				PublicKey:   pubStr,
			}); serr != nil {
				return fmt.Errorf("save known_hosts for %s: %w", hostAddr, serr)
			}
			return nil
		}
		if existing.Fingerprint != fp {
			return i18n.NewError("t_err_ssh_hostkey_changed", "Host key fingerprint for {host} changed (old: {old}, new: {new}), possible MITM risk; reset the fingerprint in Host Manager if the server was reinstalled", i18n.Args{
				"host": hostAddr,
				"old":  existing.Fingerprint,
				"new":  fp,
			}, nil)
		}
		return nil
	}
}

func dialTransport(ctx context.Context, profile HostProfile, targetAddr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: profile.EffectiveConnectTimeout(), KeepAlive: 30 * time.Second}
	switch profile.ProxyType {
	case ProxySOCKS5:
		proxyAddr := net.JoinHostPort(profile.ProxyHost, strconv.Itoa(profile.ProxyPort))
		var auth *proxy.Auth
		if profile.ProxyUser != "" || profile.ProxyPass != "" {
			auth = &proxy.Auth{User: profile.ProxyUser, Password: profile.ProxyPass}
		}
		d, err := proxy.SOCKS5("tcp", proxyAddr, auth, dialer)
		if err != nil {
			return nil, i18n.NewError("t_err_net_socks5_init_failed", "Failed to initialize SOCKS5 proxy", nil, err)
		}
		if cd, ok := d.(proxy.ContextDialer); ok {
			return cd.DialContext(ctx, "tcp", targetAddr)
		}
		return d.Dial("tcp", targetAddr)

	case ProxyHTTP:
		return dialHTTPConnectProxy(ctx, dialer, profile, targetAddr)

	case ProxyCommand:
		return dialProxyCommand(profile, targetAddr)

	default:
		conn, err := dialer.DialContext(ctx, "tcp", targetAddr)
		if err != nil {
			return nil, i18n.NewError("t_err_ssh_tcp_connect_failed", "Failed to establish TCP connection to {addr}", i18n.Args{"addr": targetAddr}, err)
		}
		return conn, nil
	}
}

func dialHTTPConnectProxy(ctx context.Context, dialer *net.Dialer, profile HostProfile, targetAddr string) (net.Conn, error) {
	proxyAddr := net.JoinHostPort(profile.ProxyHost, strconv.Itoa(profile.ProxyPort))
	conn, err := dialer.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, i18n.NewError("t_err_ssh_http_proxy_connect_failed", "Failed to connect to HTTP proxy {addr}", i18n.Args{"addr": proxyAddr}, err)
	}
	reqLine := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n", targetAddr, targetAddr)
	if profile.ProxyUser != "" {
		cred := base64.StdEncoding.EncodeToString([]byte(profile.ProxyUser + ":" + profile.ProxyPass))
		reqLine += "Proxy-Authorization: Basic " + cred + "\r\n"
	}
	reqLine += "\r\n"
	if _, err := io.WriteString(conn, reqLine); err != nil {
		_ = conn.Close()
		return nil, i18n.NewError("t_err_ssh_http_proxy_send_failed", "Failed to send HTTP CONNECT request", nil, err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		_ = conn.Close()
		return nil, i18n.NewError("t_err_ssh_http_proxy_read_failed", "Failed to read HTTP proxy response", nil, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, i18n.NewError("t_err_ssh_http_proxy_rejected", "HTTP proxy rejected connection: {status}", i18n.Args{"status": resp.Status}, nil)
	}
	return &bufferedConn{Conn: conn, r: br}, nil
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }

func dialProxyCommand(profile HostProfile, targetAddr string) (net.Conn, error) {
	tpl := strings.TrimSpace(profile.ProxyCommand)
	if tpl == "" {
		return nil, i18n.NewError("t_err_ssh_proxy_cmd_empty", "ProxyCommand cannot be empty", nil, nil)
	}
	host, port, _ := net.SplitHostPort(targetAddr)
	user := strings.TrimSpace(profile.User)
	if user == "" {
		user = "root"
	}
	expanded := strings.NewReplacer(
		"%h", host,
		"%p", port,
		"%r", user,
	).Replace(tpl)
	cmd := buildProxyShellCommand(expanded)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, i18n.NewError("t_err_ssh_proxy_cmd_start_failed", "Failed to start ProxyCommand", nil, err)
	}
	return &cmdPipeConn{cmd: cmd, r: stdout, w: stdin}, nil
}

type cmdPipeConn struct {
	cmd       *exec.Cmd
	r         io.ReadCloser
	w         io.WriteCloser
	closeOnce sync.Once
}

func (c *cmdPipeConn) Read(p []byte) (int, error)  { return c.r.Read(p) }
func (c *cmdPipeConn) Write(p []byte) (int, error) { return c.w.Write(p) }
func (c *cmdPipeConn) Close() error {
	c.closeOnce.Do(func() {
		_ = c.w.Close()
		_ = c.r.Close()
		if c.cmd != nil && c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
			_ = c.cmd.Wait()
		}
	})
	return nil
}
func (c *cmdPipeConn) LocalAddr() net.Addr                { return dummyAddr("proxycmd-local") }
func (c *cmdPipeConn) RemoteAddr() net.Addr               { return dummyAddr("proxycmd-remote") }
func (c *cmdPipeConn) SetDeadline(_ time.Time) error      { return nil }
func (c *cmdPipeConn) SetReadDeadline(_ time.Time) error  { return nil }
func (c *cmdPipeConn) SetWriteDeadline(_ time.Time) error { return nil }

type dummyAddr string

func (d dummyAddr) Network() string { return "pipe" }
func (d dummyAddr) String() string  { return string(d) }

func closeAllClosers(cs []io.Closer) {
	for _, c := range cs {
		if c != nil {
			_ = c.Close()
		}
	}
}

func closeAllSSHClients(cs []*ssh.Client) {
	for i := len(cs) - 1; i >= 0; i-- {
		if cs[i] != nil {
			_ = cs[i].Close()
		}
	}
}
