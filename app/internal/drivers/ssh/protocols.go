package sshcore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
	"golang.org/x/crypto/ssh"
)

// SerialPortInfo 描述单个本机串口设备名称与底层设备标识
type SerialPortInfo struct {
	Name   string `json:"name"`
	Device string `json:"device"`
}

// SerialPreset 定义常见网络设备与嵌入式硬件的一键串口参数预设
type SerialPreset struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	BaudRate    int    `json:"baudRate"`
	DataBits    int    `json:"dataBits"`
	StopBits    int    `json:"stopBits"`
	Parity      string `json:"parity"`
	FlowControl string `json:"flowControl"`
}

// BuiltinSerialPresets 返回常用交换机/路由器与 Linux 嵌入式串口预设
func BuiltinSerialPresets() []SerialPreset {
	return []SerialPreset{
		{ID: "network_console", Label: "Network Console (9600 8N1)", BaudRate: 9600, DataBits: 8, StopBits: 1, Parity: "none", FlowControl: "none"},
		{ID: "linux_embedded", Label: "Linux / MCU (115200 8N1)", BaudRate: 115200, DataBits: 8, StopBits: 1, Parity: "none", FlowControl: "none"},
		{ID: "industrial", Label: "Industrial (38400 8N1)", BaudRate: 38400, DataBits: 8, StopBits: 1, Parity: "none", FlowControl: "none"},
		{ID: "highspeed", Label: "High-Speed (921600 8N1 RTS/CTS)", BaudRate: 921600, DataBits: 8, StopBits: 1, Parity: "none", FlowControl: "rtscts"},
	}
}

func sortSerialPorts(ports []SerialPortInfo) {
	sort.Slice(ports, func(i, j int) bool {
		pi, ni, oki := splitTrailingNumber(ports[i].Name)
		pj, nj, okj := splitTrailingNumber(ports[j].Name)
		if oki && okj && strings.EqualFold(pi, pj) && ni != nj {
			return ni < nj
		}
		return strings.ToUpper(ports[i].Name) < strings.ToUpper(ports[j].Name)
	})
}

func splitTrailingNumber(s string) (prefix string, num int, ok bool) {
	end := len(s)
	idx := end
	for idx > 0 && s[idx-1] >= '0' && s[idx-1] <= '9' {
		idx--
	}
	if idx == end {
		return s, 0, false
	}
	n, err := strconv.Atoi(s[idx:])
	if err != nil {
		return s, 0, false
	}
	return s[:idx], n, true
}

func formatSerialHexChunk(data []byte, offset *uint64) []byte {
	if len(data) == 0 {
		return nil
	}
	var base uint64
	if offset != nil {
		base = *offset
	}
	var out bytes.Buffer
	out.Grow((len(data)/16 + 1) * 78)
	for pos := 0; pos < len(data); pos += 16 {
		end := pos + 16
		if end > len(data) {
			end = len(data)
		}
		line := data[pos:end]
		fmt.Fprintf(&out, "%08x  ", base+uint64(pos))
		for i := 0; i < 16; i++ {
			if i == 8 {
				out.WriteByte(' ')
			}
			if i < len(line) {
				fmt.Fprintf(&out, "%02x ", line[i])
			} else {
				out.WriteString("   ")
			}
		}
		out.WriteString(" |")
		for _, b := range line {
			if b >= 0x20 && b <= 0x7e {
				out.WriteByte(b)
			} else {
				out.WriteByte('.')
			}
		}
		out.WriteString("|\r\n")
	}
	if offset != nil {
		*offset = base + uint64(len(data))
	}
	return out.Bytes()
}

// --- Telnet RFC 854 / RFC 1073 (NAWS) 流实现 ---

const (
	telnetSE   byte = 240
	telnetSB   byte = 250
	telnetWILL byte = 251
	telnetWONT byte = 252
	telnetDO   byte = 253
	telnetDONT byte = 254
	telnetIAC  byte = 255

	telnetOptEcho  byte = 1
	telnetOptSGA   byte = 3
	telnetOptTTYPE byte = 24
	telnetOptNAWS  byte = 31
)

type telnetParseState uint8

const (
	telnetStateData telnetParseState = iota
	telnetStateIAC
	telnetStateDO
	telnetStateDONT
	telnetStateWILL
	telnetStateWONT
	telnetStateSB
	telnetStateSBIAC
)

// TelnetStream 封装纯 Go Telnet TCP 连接与 RFC 854 IAC/NAWS 协商状态机，满足交互式终端 5 方法流契约
type TelnetStream struct {
	conn net.Conn
	pr   *io.PipeReader
	pw   *io.PipeWriter

	writeMu     sync.Mutex
	cols        atomic.Int32
	rows        atomic.Int32
	nawsEnabled atomic.Bool
	closed      atomic.Bool
	waitDone    chan struct{}
	waitErr     error
}

// OpenTelnetStream 建立 TCP 连接并启动支持 IAC/NAWS 协商的交互式 Telnet 流
func OpenTelnetStream(ctx context.Context, host string, port int, cols, rows int) (*TelnetStream, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, i18n.NewError("t_err_ssh_host_empty", "Host address cannot be empty", nil, nil)
	}
	if port <= 0 || port > 65535 {
		port = 23
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, i18n.NewError("t_err_ssh_telnet_connect_failed", "Failed to connect to Telnet host {addr}", i18n.Args{"addr": addr}, err)
	}
	return NewTelnetStreamFromConn(conn, cols, rows), nil
}

// NewTelnetStreamFromConn 将已有 net.Conn 包装为带 RFC 854 IAC 状态机的 TelnetStream（便于单测与自定义传输）
func NewTelnetStreamFromConn(conn net.Conn, cols, rows int) *TelnetStream {
	if cols <= 0 {
		cols = 100
	}
	if rows <= 0 {
		rows = 30
	}
	pr, pw := io.Pipe()
	st := &TelnetStream{
		conn:     conn,
		pr:       pr,
		pw:       pw,
		waitDone: make(chan struct{}),
	}
	st.cols.Store(int32(clampUint16(cols)))
	st.rows.Store(int32(clampUint16(rows)))
	go st.readLoop()
	return st
}

func clampUint16(v int) int {
	if v < 1 {
		return 1
	}
	if v > 65535 {
		return 65535
	}
	return v
}

func (t *TelnetStream) readLoop() {
	defer func() {
		close(t.waitDone)
		if t.waitErr != nil {
			_ = t.pw.CloseWithError(t.waitErr)
		} else {
			_ = t.pw.Close()
		}
	}()

	state := telnetStateData
	var sbBuf []byte
	localOpt := map[byte]bool{}
	remoteOpt := map[byte]bool{}

	rawBuf := make([]byte, 4096)
	outBuf := make([]byte, 0, 4096)

	for {
		n, err := t.conn.Read(rawBuf)
		if n > 0 {
			outBuf = outBuf[:0]
			for _, b := range rawBuf[:n] {
				switch state {
				case telnetStateData:
					if b == telnetIAC {
						state = telnetStateIAC
					} else {
						outBuf = append(outBuf, b)
					}

				case telnetStateIAC:
					switch b {
					case telnetIAC:
						outBuf = append(outBuf, telnetIAC)
						state = telnetStateData
					case telnetDO:
						state = telnetStateDO
					case telnetDONT:
						state = telnetStateDONT
					case telnetWILL:
						state = telnetStateWILL
					case telnetWONT:
						state = telnetStateWONT
					case telnetSB:
						sbBuf = sbBuf[:0]
						state = telnetStateSB
					default:
						state = telnetStateData
					}

				case telnetStateDO:
					switch b {
					case telnetOptNAWS:
						if !localOpt[b] {
							localOpt[b] = true
							_ = t.writeRaw([]byte{telnetIAC, telnetWILL, telnetOptNAWS})
						}
						t.nawsEnabled.Store(true)
						_ = t.sendNAWS(int(t.cols.Load()), int(t.rows.Load()))
					case telnetOptSGA, telnetOptTTYPE:
						if !localOpt[b] {
							localOpt[b] = true
							_ = t.writeRaw([]byte{telnetIAC, telnetWILL, b})
						}
					default:
						_ = t.writeRaw([]byte{telnetIAC, telnetWONT, b})
					}
					state = telnetStateData

				case telnetStateDONT:
					if b == telnetOptNAWS {
						t.nawsEnabled.Store(false)
					}
					if localOpt[b] {
						localOpt[b] = false
						_ = t.writeRaw([]byte{telnetIAC, telnetWONT, b})
					}
					state = telnetStateData

				case telnetStateWILL:
					switch b {
					case telnetOptEcho, telnetOptSGA:
						if !remoteOpt[b] {
							remoteOpt[b] = true
							_ = t.writeRaw([]byte{telnetIAC, telnetDO, b})
						}
					default:
						_ = t.writeRaw([]byte{telnetIAC, telnetDONT, b})
					}
					state = telnetStateData

				case telnetStateWONT:
					if remoteOpt[b] {
						remoteOpt[b] = false
						_ = t.writeRaw([]byte{telnetIAC, telnetDONT, b})
					}
					state = telnetStateData

				case telnetStateSB:
					if b == telnetIAC {
						state = telnetStateSBIAC
					} else if len(sbBuf) < 512 {
						sbBuf = append(sbBuf, b)
					}

				case telnetStateSBIAC:
					if b == telnetIAC {
						if len(sbBuf) < 512 {
							sbBuf = append(sbBuf, telnetIAC)
						}
						state = telnetStateSB
					} else if b == telnetSE {
						t.handleSubnegotiation(sbBuf)
						sbBuf = sbBuf[:0]
						state = telnetStateData
					} else {
						sbBuf = sbBuf[:0]
						state = telnetStateData
					}
				}
			}
			if len(outBuf) > 0 {
				if _, werr := t.pw.Write(outBuf); werr != nil {
					return
				}
			}
		}
		if err != nil {
			if !t.closed.Load() && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				t.waitErr = err
			}
			return
		}
	}
}

func (t *TelnetStream) handleSubnegotiation(sb []byte) {
	// RFC 1091: IAC SB TTYPE SEND(1) IAC SE -> IAC SB TTYPE IS(0) "xterm-256color" IAC SE
	if len(sb) >= 2 && sb[0] == telnetOptTTYPE && sb[1] == 1 {
		const term = "xterm-256color"
		reply := make([]byte, 0, len(term)+6)
		reply = append(reply, telnetIAC, telnetSB, telnetOptTTYPE, 0)
		reply = append(reply, term...)
		reply = append(reply, telnetIAC, telnetSE)
		_ = t.writeRaw(reply)
	}
}

func (t *TelnetStream) writeRaw(p []byte) error {
	if t.closed.Load() {
		return io.ErrClosedPipe
	}
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if t.closed.Load() {
		return io.ErrClosedPipe
	}
	_, err := t.conn.Write(p)
	return err
}

func (t *TelnetStream) sendNAWS(cols, rows int) error {
	c := uint16(clampUint16(cols))
	r := uint16(clampUint16(rows))
	payload := [4]byte{byte(c >> 8), byte(c), byte(r >> 8), byte(r)}
	buf := make([]byte, 0, 12)
	buf = append(buf, telnetIAC, telnetSB, telnetOptNAWS)
	for _, b := range payload {
		buf = append(buf, b)
		if b == telnetIAC {
			buf = append(buf, telnetIAC)
		}
	}
	buf = append(buf, telnetIAC, telnetSE)
	return t.writeRaw(buf)
}

func (t *TelnetStream) Read(p []byte) (int, error) {
	return t.pr.Read(p)
}

func (t *TelnetStream) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if t.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	escaped := p
	if bytes.IndexByte(p, telnetIAC) >= 0 {
		escaped = make([]byte, 0, len(p)+8)
		for _, b := range p {
			escaped = append(escaped, b)
			if b == telnetIAC {
				escaped = append(escaped, telnetIAC)
			}
		}
	}
	if err := t.writeRaw(escaped); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (t *TelnetStream) Resize(cols, rows int) error {
	c := clampUint16(cols)
	r := clampUint16(rows)
	t.cols.Store(int32(c))
	t.rows.Store(int32(r))
	if t.closed.Load() || !t.nawsEnabled.Load() {
		return nil
	}
	return t.sendNAWS(c, r)
}

func (t *TelnetStream) Wait() error {
	<-t.waitDone
	return t.waitErr
}

func (t *TelnetStream) Close() error {
	if !t.closed.CompareAndSwap(false, true) {
		return nil
	}
	_ = t.pw.Close()
	_ = t.pr.Close()
	return t.conn.Close()
}

// --- Windows RDP (.rdp 生成与 mstsc.exe 唤起) ---

func sanitizeRDPField(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	return strings.TrimSpace(s)
}

func formatRDPUser(user, domain string) string {
	u := sanitizeRDPField(user)
	d := sanitizeRDPField(domain)
	if u == "" {
		return ""
	}
	if d != "" && !strings.ContainsAny(u, `\@`) {
		return d + `\` + u
	}
	return u
}

// BuildRDPFileContent 生成符合 Windows mstsc.exe 规范的 .rdp 配置文件内容
func BuildRDPFileContent(profile HostProfile) string {
	host := sanitizeRDPField(profile.Host)
	port := profile.EffectivePort()
	if profile.Protocol == "" || profile.Protocol == ProtocolSSH {
		if profile.Port <= 0 {
			port = 3389
		}
	}

	cfg := RDPConfig{
		Width:             1440,
		Height:            900,
		ClipboardRedirect: true,
	}
	if profile.ProtocolCfg.RDP != nil {
		cfg = *profile.ProtocolCfg.RDP
		if cfg.Width <= 0 {
			cfg.Width = 1440
		}
		if cfg.Height <= 0 {
			cfg.Height = 900
		}
	}

	screenMode := 1
	if cfg.Fullscreen {
		screenMode = 2
	}
	clipFlag := 0
	if cfg.ClipboardRedirect {
		clipFlag = 1
	}
	driveSpec := ""
	if cfg.DriveRedirect {
		driveSpec = "*"
	}
	adminFlag := 0
	if cfg.AdminSession {
		adminFlag = 1
	}
	promptCreds := 1
	if strings.TrimSpace(profile.Password) != "" {
		promptCreds = 0
	}

	var b strings.Builder
	fullAddr := host
	if host != "" {
		fullAddr = net.JoinHostPort(host, strconv.Itoa(port))
	}
	fmt.Fprintf(&b, "full address:s:%s\r\n", fullAddr)
	if rdpUser := formatRDPUser(profile.User, cfg.Domain); rdpUser != "" {
		fmt.Fprintf(&b, "username:s:%s\r\n", rdpUser)
	}
	fmt.Fprintf(&b, "screen mode id:i:%d\r\n", screenMode)
	fmt.Fprintf(&b, "desktopwidth:i:%d\r\n", cfg.Width)
	fmt.Fprintf(&b, "desktopheight:i:%d\r\n", cfg.Height)
	fmt.Fprintf(&b, "redirectclipboard:i:%d\r\n", clipFlag)
	fmt.Fprintf(&b, "drivestoredirect:s:%s\r\n", driveSpec)
	fmt.Fprintf(&b, "administrative session:i:%d\r\n", adminFlag)
	fmt.Fprintf(&b, "prompt for credentials:i:%d\r\n", promptCreds)
	b.WriteString("enablecredsspsupport:i:1\r\n")
	b.WriteString("authentication level:i:2\r\n")
	b.WriteString("compression:i:1\r\n")
	b.WriteString("autoreconnection enabled:i:1\r\n")
	return b.String()
}

// LaunchRDP 生成临时 .rdp 文件、可选经 cmdkey 注入凭据并唤起 Windows mstsc.exe（后台延迟清理临时文件）
func LaunchRDP(profile HostProfile) error {
	host := sanitizeRDPField(profile.Host)
	if host == "" {
		return i18n.NewError("t_err_ssh_host_empty", "Host address cannot be empty", nil, nil)
	}
	if runtime.GOOS != "windows" {
		return i18n.NewError("t_err_ssh_rdp_windows_only", "RDP launch via mstsc.exe is only supported on Windows", nil, nil)
	}

	content := BuildRDPFileContent(profile)
	f, err := appcfg.CreateTemp("agentdeck_rdp_*.rdp")
	if err != nil {
		return i18n.NewError("t_err_ssh_rdp_temp_failed", "Failed to create temporary RDP file", nil, err)
	}
	tmpPath := f.Name()
	if _, werr := f.WriteString(content); werr != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return i18n.NewError("t_err_ssh_rdp_temp_failed", "Failed to write temporary RDP file", nil, werr)
	}
	if cerr := f.Close(); cerr != nil {
		_ = os.Remove(tmpPath)
		return cerr
	}

	var rdpCfg RDPConfig
	if profile.ProtocolCfg.RDP != nil {
		rdpCfg = *profile.ProtocolCfg.RDP
	}

	if pw := profile.Password; pw != "" {
		rdpUser := formatRDPUser(profile.User, rdpCfg.Domain)
		if rdpUser == "" {
			rdpUser = "Administrator"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cmd := exec.CommandContext(ctx, "cmdkey", "/generic:TERMSRV/"+host, "/user:"+rdpUser, "/pass:"+pw)
		configureHiddenProc(cmd)
		_ = cmd.Run()
		cancel()
	}

	args := make([]string, 0, 2)
	if rdpCfg.AdminSession {
		args = append(args, "/admin")
	}
	args = append(args, tmpPath)

	mstsc := exec.Command("mstsc.exe", args...)
	if err := mstsc.Start(); err != nil {
		_ = os.Remove(tmpPath)
		return i18n.NewError("t_err_ssh_rdp_launch_failed", "Failed to launch mstsc.exe", nil, err)
	}

	go func(path string) {
		timer := time.NewTimer(45 * time.Second)
		defer timer.Stop()
		<-timer.C
		_ = os.Remove(path)
	}(tmpPath)

	return nil
}

// --- Docker / Kubernetes Exec 交互式终端流 ---

func validateExecToken(name, field string) (string, error) {
	v := strings.TrimSpace(name)
	if v == "" {
		return "", i18n.NewError("t_err_ssh_exec_target_empty", "Exec target {field} cannot be empty", i18n.Args{"field": field}, nil)
	}
	if strings.ContainsAny(v, "\r\n\x00") {
		return "", i18n.NewError("t_err_ssh_exec_target_invalid", "Exec target {field} contains invalid control characters", i18n.Args{"field": field}, nil)
	}
	return v, nil
}

func posixShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func splitExecShell(raw string) []string {
	parts := strings.Fields(strings.TrimSpace(raw))
	if len(parts) == 0 {
		return []string{"/bin/sh"}
	}
	return parts
}

// BuildLocalExecArgs 构建本机 ConPTY 直启的 docker exec / kubectl exec 命令与参数列表
func BuildLocalExecArgs(cfg ExecTargetConfig, kind HostProtocol) (cmd string, args []string, err error) {
	shellParts := splitExecShell(cfg.Shell)
	switch kind {
	case ProtocolDocker:
		ctr, verr := validateExecToken(cfg.Container, "container")
		if verr != nil {
			return "", nil, verr
		}
		args = append([]string{"exec", "-it", ctr}, shellParts...)
		return "docker", args, nil

	case ProtocolK8s:
		pod, verr := validateExecToken(cfg.Pod, "pod")
		if verr != nil {
			return "", nil, verr
		}
		ns := strings.TrimSpace(cfg.Namespace)
		if ns == "" {
			ns = "default"
		} else if _, nerr := validateExecToken(ns, "namespace"); nerr != nil {
			return "", nil, nerr
		}
		args = make([]string, 0, 10+len(shellParts))
		if kubeCtx := strings.TrimSpace(cfg.KubeContext); kubeCtx != "" {
			if _, cerr := validateExecToken(kubeCtx, "kubeContext"); cerr != nil {
				return "", nil, cerr
			}
			args = append(args, "--context", kubeCtx)
		}
		args = append(args, "-n", ns, "exec", "-it", pod)
		if ctr := strings.TrimSpace(cfg.Container); ctr != "" {
			if _, cerr := validateExecToken(ctr, "container"); cerr != nil {
				return "", nil, cerr
			}
			args = append(args, "-c", ctr)
		}
		args = append(args, "--")
		args = append(args, shellParts...)
		return "kubectl", args, nil

	default:
		return "", nil, i18n.NewError("t_err_ssh_exec_unsupported_kind", "Unsupported exec protocol: {kind}", i18n.Args{"kind": kind}, nil)
	}
}

// BuildRemoteExecCommand 生成经安全 POSIX 单引号转义的远端 SSH docker/kubectl exec 命令行
func BuildRemoteExecCommand(cfg ExecTargetConfig, kind HostProtocol) (string, error) {
	bin, args, err := BuildLocalExecArgs(cfg, kind)
	if err != nil {
		return "", err
	}
	quoted := make([]string, 0, 1+len(args))
	quoted = append(quoted, bin)
	for _, a := range args {
		quoted = append(quoted, posixShellQuote(a))
	}
	return strings.Join(quoted, " "), nil
}

// RemoteExecStream 封装通过 SSH Lease 执行的远端 Docker/K8s PTY 交互式终端流（实现 5 方法 Stream 契约）
type RemoteExecStream struct {
	lease        *Lease
	session      *ssh.Session
	stdin        io.WriteCloser
	pr           *io.PipeReader
	pw           *io.PipeWriter
	writeMu      sync.Mutex
	resizeMu     sync.Mutex
	closed       atomic.Bool
	waitDone     chan struct{}
	waitErr      error
}

// OpenRemoteExecStream 通过已有 SSH Lease 申请远端 PTY 并启动 docker exec 或 kubectl exec 交互式终端
func OpenRemoteExecStream(ctx context.Context, lease *Lease, cfg ExecTargetConfig, kind HostProtocol, cols, rows int) (*RemoteExecStream, error) {
	if lease == nil || lease.IsClosed() {
		return nil, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	remoteCmd, err := BuildRemoteExecCommand(cfg, kind)
	if err != nil {
		return nil, err
	}
	if cols <= 0 {
		cols = 100
	}
	if rows <= 0 {
		rows = 30
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	sess, err := lease.NewSession(ctx)
	if err != nil {
		return nil, i18n.NewError("t_err_ssh_open_channel_failed", "Failed to open SSH channel", nil, err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		return nil, err
	}
	pr, pw := io.Pipe()
	sess.Stdout = pw
	sess.Stderr = pw

	st := &RemoteExecStream{
		lease:    lease,
		session:  sess,
		stdin:    stdin,
		pr:       pr,
		pw:       pw,
		waitDone: make(chan struct{}),
	}

	ready := make(chan error, 1)
	go func() {
		setup := func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			modes := ssh.TerminalModes{
				ssh.ECHO:          1,
				ssh.TTY_OP_ISPEED: 14400,
				ssh.TTY_OP_OSPEED: 14400,
			}
			if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
				return i18n.NewError("t_err_ssh_exec_pty_failed", "Failed to request remote PTY for container exec", nil, err)
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := sess.Start(remoteCmd); err != nil {
				return i18n.NewError("t_err_ssh_exec_start_failed", "Failed to start remote exec command", nil, err)
			}
			go func() {
				werr := sess.Wait()
				st.waitErr = werr
				close(st.waitDone)
				if werr == nil {
					_ = pw.Close()
				} else {
					var exitErr *ssh.ExitError
					if errors.As(werr, &exitErr) {
						_ = pw.Close()
					} else {
						_ = pw.CloseWithError(werr)
					}
				}
			}()
			return nil
		}
		ready <- setup()
	}()

	select {
	case <-ctx.Done():
		_ = st.Close()
		return nil, ctx.Err()
	case err := <-ready:
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			_ = st.Close()
			return nil, err
		}
	}
	return st, nil
}

func (s *RemoteExecStream) Read(p []byte) (int, error) {
	return s.pr.Read(p)
}

func (s *RemoteExecStream) Write(p []byte) (int, error) {
	if s.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	return s.stdin.Write(p)
}

func (s *RemoteExecStream) Resize(cols, rows int) error {
	if s.closed.Load() || s.session == nil {
		return nil
	}
	s.resizeMu.Lock()
	defer s.resizeMu.Unlock()
	if s.closed.Load() || s.session == nil {
		return nil
	}
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	return s.session.WindowChange(rows, cols)
}

func (s *RemoteExecStream) Wait() error {
	<-s.waitDone
	return s.waitErr
}

func (s *RemoteExecStream) Close() error {
	if !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	_ = s.pr.Close()
	_ = s.pw.Close()
	go func() {
		if s.session != nil {
			_ = s.session.Close()
		} else if s.stdin != nil {
			_ = s.stdin.Close()
		}
	}()
	return nil
}
