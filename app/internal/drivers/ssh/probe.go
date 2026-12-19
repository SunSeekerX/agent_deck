package sshcore

import (
	"context"
	"net"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/crypto/ssh"
)

// ConnectionTestResult 描述一次分阶段 SSH 连接测试诊断结果（不写入连接池，也不修改 known_hosts）
type ConnectionTestResult struct {
	HostID              string    `json:"hostId,omitempty"`
	Endpoint            string    `json:"endpoint"`
	OK                  bool      `json:"ok"`
	Stage               string    `json:"stage"` // params | auth_config | jump | tcp | hostkey | auth | ok
	TotalMs             int64     `json:"totalMs"`
	TCPMs               int64     `json:"tcpMs"`
	SSHMs               int64     `json:"sshMs"`
	SFTPMs              int64     `json:"sftpMs"`
	ServerVersion       string    `json:"serverVersion,omitempty"`
	HostKeyType         string    `json:"hostKeyType,omitempty"`
	HostFingerprint     string    `json:"hostFingerprint,omitempty"`
	HostKeyStatus       string    `json:"hostKeyStatus,omitempty"` // matched | new | mismatch
	HostKeyMismatchAddr string    `json:"-"`                       // 实际失配的目标或跳板机，按已知指纹表的地址精确失效
	JumpChain           []string  `json:"jumpChain,omitempty"`
	SFTPOK              bool      `json:"sftpOk"`
	SFTPError           string    `json:"sftpError,omitempty"`
	Error               string    `json:"error,omitempty"`
	Hint                string    `json:"hint,omitempty"`
	TestedAt            time.Time `json:"testedAt"`
}

// ResetKnownHost 清除指定主机端口的 TOFU 指纹记录（用于远端重装系统后重新信任）
func (p *Pool) ResetKnownHost(host string, port int) error {
	if p == nil || p.store == nil {
		return nil
	}
	if port <= 0 || port > 65535 {
		port = 22
	}
	addr := net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port))
	if err := p.store.DeleteKnownHost(addr); err != nil {
		return err
	}
	p.notifyKnownHostChanged(addr)
	return nil
}

// ListKnownHosts 返回当前连接池关联存储中的全部已信任主机指纹记录
func (p *Pool) ListKnownHosts() ([]KnownHostEntry, error) {
	if p == nil || p.store == nil {
		return nil, nil
	}
	return p.store.ListKnownHosts()
}

// DeleteKnownHostAddr 按完整 host:port 地址清除指定主机的已信任指纹记录
func (p *Pool) DeleteKnownHostAddr(hostAddr string) error {
	if p == nil || p.store == nil {
		return nil
	}
	addr := strings.TrimSpace(hostAddr)
	if addr == "" {
		return nil
	}
	if err := p.store.DeleteKnownHost(addr); err != nil {
		return err
	}
	p.notifyKnownHostChanged(addr)
	return nil
}

// TestConnection 对任意 HostProfile（支持未保存表单草稿）执行端到端分阶段连接测试，并在结束后立即释放所有临时连接
func (p *Pool) TestConnection(ctx context.Context, profile HostProfile, checkSFTP bool) ConnectionTestResult {
	started := time.Now()
	folders := p.loadFolders()
	profile = p.resolveProfileFolders(profile, folders)
	res := ConnectionTestResult{
		HostID:   profile.ID,
		Endpoint: profile.EndpointLabel(),
		TestedAt: started,
	}

	host := strings.TrimSpace(profile.Host)
	if host == "" {
		res.Stage = "params"
		res.Error = i18n.T("t_err_ssh_host_empty")
		res.Hint = i18n.T("t_err_ssh_hint_host_empty")
		return res
	}
	profile.Host = host
	addr := net.JoinHostPort(host, strconv.Itoa(profile.EffectivePort()))
	res.Endpoint = profile.EndpointLabel()

	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
	}

	// 阶段 1：校验并构建认证配置
	cfg, closers, err := p.buildClientConfig(ctx, profile, addr, false, false, false, "", nil, nil, nil)
	if err != nil {
		res.Stage = "auth_config"
		res.TotalMs = time.Since(started).Milliseconds()
		res.Error = err.Error()
		res.Hint = buildAuthConfigHint(err)
		return res
	}
	defer closeAllClosers(closers)

	// 替换为只读诊断 HostKey 回调：捕获公钥指纹并与 known_hosts 比对，同时严格遵守未知主机人工指纹确认策略（不写入新指纹）
	var hostKeyMismatch bool
	var hostKeyFailed bool
	cfg.HostKeyCallback = func(_ string, _ net.Addr, key ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(key)
		pubStr := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
		res.HostKeyType = key.Type()
		res.HostFingerprint = fp

		checkUnknownConfirm := func() error {
			res.HostKeyStatus = "new"
			if p == nil {
				return nil
			}
			p.mu.Lock()
			confirmReq := p.confirmUnknownHost
			confirmFn := p.hostKeyConfirmFn
			p.mu.Unlock()
			if !confirmReq {
				return nil
			}
			if confirmFn == nil || !InteractiveAuthEnabled(ctx) {
				hostKeyFailed = true
				return i18n.NewError("t_err_ssh_hostkey_rejected", "Connection rejected: untrusted host fingerprint for {host}", i18n.Args{"host": addr}, ErrHostKeyRejected)
			}
			approved, cerr := confirmFn(ctx, HostKeyConfirmRequest{
				HostID:      profile.ID,
				HostName:    profile.Name,
				HostAddr:    addr,
				KeyType:     key.Type(),
				Fingerprint: fp,
				PublicKey:   pubStr,
			})
			if cerr != nil {
				hostKeyFailed = true
				return cerr
			}
			if !approved {
				hostKeyFailed = true
				return i18n.NewError("t_err_ssh_hostkey_rejected", "Connection rejected: untrusted host fingerprint for {host}", i18n.Args{"host": addr}, ErrHostKeyRejected)
			}
			return nil
		}

		if p == nil || p.store == nil {
			return checkUnknownConfirm()
		}
		existing, found, gerr := p.store.GetKnownHost(addr)
		if gerr != nil {
			res.HostKeyStatus = "error"
			hostKeyFailed = true
			return gerr
		}
		if !found {
			return checkUnknownConfirm()
		}
		if existing.Fingerprint != fp {
			res.HostKeyStatus = "mismatch"
			res.HostKeyMismatchAddr = addr
			hostKeyMismatch = true
			hostKeyFailed = true
			return i18n.NewError("t_err_ssh_hostkey_mismatch", "Host key fingerprint mismatch (local: {local}, remote: {remote})", i18n.Args{"local": existing.Fingerprint, "remote": fp}, nil)
		}
		res.HostKeyStatus = "matched"
		return nil
	}

	// 阶段 2：网络 / 代理 / 跳板机链路拨号
	tcpStart := time.Now()
	var (
		rawConn net.Conn
		jumps   []*ssh.Client
	)
	defer func() {
		closeAllSSHClients(jumps)
	}()

	if strings.TrimSpace(profile.JumpHostID) != "" {
		if p == nil || p.store == nil {
			res.Stage = "jump"
			res.TotalMs = time.Since(started).Milliseconds()
			res.Error = i18n.Tf("t_err_ssh_jump_no_store", i18n.Args{"id": profile.JumpHostID})
			res.Hint = i18n.T("t_err_ssh_hint_jump_save_first")
			return res
		}
		jumpProfile, ok, gerr := p.store.GetHost(profile.JumpHostID)
		if gerr != nil || !ok {
			res.Stage = "jump"
			res.TotalMs = time.Since(started).Milliseconds()
			res.Error = i18n.Tf("t_err_ssh_jump_not_found", i18n.Args{"id": profile.JumpHostID})
			res.Hint = i18n.T("t_err_ssh_hint_jump_deleted")
			return res
		}
		res.JumpChain = append(res.JumpChain, jumpProfile.Name)
		visited := map[string]bool{
			firstNonEmptyStr(profile.ID, "__probe_target__"): true,
		}
		jumpClient, prevJumps, jumpClosers, _, derr := p.dialChain(withReadOnlyHostKey(ctx), jumpProfile, visited, folders)
		if derr != nil {
			res.Stage = "jump"
			if hk, ok := AsHostKeyChangedError(derr); ok {
				res.HostKeyMismatchAddr = hk.HostAddr
			}
			res.TCPMs = time.Since(tcpStart).Milliseconds()
			res.TotalMs = time.Since(started).Milliseconds()
			res.Error = i18n.FormatError(i18n.NewError("t_err_ssh_jump_connect_failed", "Failed to connect to jump host {name}", i18n.Args{"name": jumpProfile.Name}, derr))
			res.Hint = i18n.T("t_err_ssh_hint_jump_test_alone")
			return res
		}
		jumps = append(prevJumps, jumpClient)
		closers = append(closers, jumpClosers...)

		rawConn, err = jumpClient.Dial("tcp", addr)
		if err != nil {
			res.Stage = "tcp"
			res.TCPMs = time.Since(tcpStart).Milliseconds()
			res.TotalMs = time.Since(started).Milliseconds()
			res.Error = i18n.FormatError(i18n.NewError("t_err_ssh_jump_dial_target_failed", "Failed to connect to {addr} via jump host {name}", i18n.Args{"name": jumpProfile.Name, "addr": addr}, err))
			res.Hint = i18n.T("t_err_ssh_hint_jump_target_unreachable")
			return res
		}
	} else {
		rawConn, err = dialTransport(ctx, profile, addr)
		if err != nil {
			res.Stage = "tcp"
			res.TCPMs = time.Since(tcpStart).Milliseconds()
			res.TotalMs = time.Since(started).Milliseconds()
			res.Error = err.Error()
			res.Hint = buildTCPHint(profile, err)
			return res
		}
	}
	res.TCPMs = time.Since(tcpStart).Milliseconds()

	// 阶段 3：SSH 协议握手、公钥校验与身份认证
	sshStart := time.Now()
	type hsResult struct {
		c     ssh.Conn
		chans <-chan ssh.NewChannel
		reqs  <-chan *ssh.Request
		err   error
	}
	ch := make(chan hsResult, 1)
	go func() {
		c, chans, reqs, herr := ssh.NewClientConn(rawConn, addr, cfg)
		ch <- hsResult{c, chans, reqs, herr}
	}()

	var hs hsResult
	select {
	case <-ctx.Done():
		_ = rawConn.Close()
		res.Stage = "auth"
		res.SSHMs = time.Since(sshStart).Milliseconds()
		res.TotalMs = time.Since(started).Milliseconds()
		res.Error = i18n.T("t_err_ssh_handshake_timeout")
		res.Hint = i18n.T("t_err_ssh_hint_handshake_timeout")
		return res
	case hs = <-ch:
	}
	res.SSHMs = time.Since(sshStart).Milliseconds()

	if hs.err != nil {
		_ = rawConn.Close()
		res.TotalMs = time.Since(started).Milliseconds()
		res.Error = hs.err.Error()
		if hostKeyMismatch {
			res.Stage = "hostkey"
			res.Hint = i18n.T("t_err_ssh_hint_hostkey_mismatch")
		} else if hostKeyFailed {
			res.Stage = "hostkey"
		} else {
			res.Stage = "auth"
			res.Hint = buildAuthHint(profile, hs.err)
		}
		return res
	}

	res.ServerVersion = strings.TrimSpace(string(hs.c.ServerVersion()))
	client := ssh.NewClient(hs.c, hs.chans, hs.reqs)
	defer client.Close()

	// 阶段 4（可选）：探测 SFTP 子系统是否可用（零额外依赖，直接通过 SSH subsystem 请求探测）
	if checkSFTP {
		sftpStart := time.Now()
		if serr := probeSFTPSubsystem(ctx, client); serr != nil {
			res.SFTPOK = false
			res.SFTPError = serr.Error()
		} else {
			res.SFTPOK = true
		}
		res.SFTPMs = time.Since(sftpStart).Milliseconds()
	}

	res.OK = true
	res.Stage = "ok"
	res.TotalMs = time.Since(started).Milliseconds()
	return res
}

func probeSFTPSubsystem(ctx context.Context, client *ssh.Client) error {
	type res struct{ err error }
	done := make(chan res, 1)
	go func() {
		ch, reqs, err := client.OpenChannel("session", nil)
		if err != nil {
			done <- res{err: i18n.NewError("t_err_ssh_open_channel_failed", "Failed to open SSH channel", nil, err)}
			return
		}
		defer ch.Close()
		go ssh.DiscardRequests(reqs)
		ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"sftp"}))
		if err != nil {
			done <- res{err: err}
			return
		}
		if !ok {
			done <- res{err: i18n.NewError("t_err_ssh_sftp_subsystem_disabled", "Remote sshd does not have the sftp subsystem enabled", nil, nil)}
			return
		}
		done <- res{err: nil}
	}()
	select {
	case <-ctx.Done():
		return i18n.NewError("t_err_ssh_sftp_probe_timeout", "SFTP probe timed out", nil, nil)
	case r := <-done:
		return r.err
	}
}

func buildAuthConfigHint(err error) string {
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "passphrase") || strings.Contains(low, "encrypted"):
		return i18n.T("t_err_ssh_hint_key_passphrase")
	case strings.Contains(low, "no such file") || strings.Contains(low, "cannot find"):
		return i18n.T("t_err_ssh_hint_key_not_found")
	default:
		return i18n.T("t_err_ssh_hint_auth_config_default")
	}
}

func buildTCPHint(profile HostProfile, err error) string {
	low := strings.ToLower(err.Error())
	if profile.ProxyType != "" && profile.ProxyType != ProxyNone {
		return i18n.T("t_err_ssh_hint_proxy_failed")
	}
	switch {
	case strings.Contains(low, "refused"):
		return i18n.Tf("t_err_ssh_hint_port_refused", i18n.Args{"port": profile.EffectivePort()})
	case strings.Contains(low, "no such host") || strings.Contains(low, "lookup"):
		return i18n.T("t_err_ssh_hint_dns_failed")
	case strings.Contains(low, "timeout") || strings.Contains(low, "deadline"):
		return i18n.T("t_err_ssh_hint_tcp_timeout")
	default:
		return i18n.T("t_err_ssh_hint_tcp_default")
	}
}

func buildAuthHint(profile HostProfile, err error) string {
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "unable to authenticate") || strings.Contains(low, "handshake failed"):
		switch profile.AuthType {
		case AuthPassword:
			return i18n.T("t_err_ssh_hint_auth_password_rejected")
		case AuthKey, AuthKeyAndPassword:
			return i18n.T("t_err_ssh_hint_auth_key_rejected")
		case AuthAgent:
			return i18n.T("t_err_ssh_hint_auth_agent_rejected")
		default:
			return i18n.T("t_err_ssh_hint_auth_generic_rejected")
		}
	case strings.Contains(low, "eof"):
		return i18n.T("t_err_ssh_hint_auth_eof")
	default:
		return i18n.T("t_err_ssh_hint_auth_default")
	}
}
