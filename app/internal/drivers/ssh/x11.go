package sshcore

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/crypto/ssh"
)

const (
	x11AuthProtoMITMagicCookie = "MIT-MAGIC-COOKIE-1"
	x11MaxAuthFieldLen         = 4096
	x11DefaultWSLgSocket       = "/mnt/wslg/.X11-unix/X0"

	x11FamilyInternet  uint16 = 0
	x11FamilyInternet6 uint16 = 6
	x11FamilyLocal     uint16 = 256
	x11FamilyWild      uint16 = 65535
)

var (
	errInvalidX11Setup = errors.New("invalid X11 client connection setup packet")

	x11DetectWSLgFn   = detectWindowsWSLgX11
	x11DialWSLgFn     = dialWindowsWSLgX11
	x11DialEndpointFn = dialX11Endpoint
)

type x11Endpoint struct {
	network string
	addr    string
}

type sshX11Request struct {
	SingleConnection bool
	AuthProtocol     string
	AuthCookie       string
	ScreenNumber     uint32
}

type x11SetupPacket struct {
	byteOrder byte
	major     uint16
	minor     uint16
	authName  string
	authData  []byte
}

// DetectLocalX11Display 按优先级探测本地 X11 Server（DISPLAY 环境变量 -> 127.0.0.1:6000 -> WSLg/Unix Socket）
func DetectLocalX11Display() (network, addr string, available bool) {
	candidates := buildX11DisplayCandidates(os.Getenv("DISPLAY"), runtime.GOOS)
	for _, c := range candidates {
		conn, err := x11DialEndpointFn(c.network, c.addr, 150*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return c.network, c.addr, true
		}
	}
	if netName, epAddr, ok := x11DetectWSLgFn(); ok {
		return netName, epAddr, true
	}
	return "", "", false
}

func dialX11Endpoint(network, addr string, timeout time.Duration) (net.Conn, error) {
	if network == "wslg" {
		return x11DialWSLgFn(addr, timeout)
	}
	return net.DialTimeout(network, addr, timeout)
}

func buildX11DisplayCandidates(displayEnv, goos string) []x11Endpoint {
	var out []x11Endpoint
	seen := map[string]bool{}
	add := func(network, addr string) {
		addr = strings.TrimSpace(addr)
		if network == "" || addr == "" {
			return
		}
		key := network + "|" + addr
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, x11Endpoint{network: network, addr: addr})
	}

	// 1. 优先解析 DISPLAY 环境变量
	disp := strings.TrimSpace(displayEnv)
	if disp != "" {
		if strings.HasPrefix(disp, "/") {
			if goos != "windows" {
				add("unix", disp)
			}
		} else if colon := strings.LastIndexByte(disp, ':'); colon >= 0 {
			hostPart := strings.TrimSpace(disp[:colon])
			numPart := strings.TrimSpace(disp[colon+1:])
			if dot := strings.IndexByte(numPart, '.'); dot >= 0 {
				numPart = numPart[:dot]
			}
			if dispNum, err := strconv.Atoi(numPart); err == nil && dispNum >= 0 && dispNum < 1000 {
				port := strconv.Itoa(6000 + dispNum)
				if hostPart == "" || hostPart == "unix" {
					if goos != "windows" {
						add("unix", "/tmp/.X11-unix/X"+strconv.Itoa(dispNum))
						add("unix", "/mnt/wslg/.X11-unix/X"+strconv.Itoa(dispNum))
					}
					add("tcp", net.JoinHostPort("127.0.0.1", port))
				} else {
					add("tcp", net.JoinHostPort(hostPart, port))
				}
			}
		}
	}

	// 2. 探测 Windows 常见 X Server 默认监听端口（VcXsrv / Xming）
	add("tcp", "127.0.0.1:6000")

	// 3. 探测 WSLg 与标准 Unix X11 Socket（Windows 侧不可直接拨号 Linux Unix 路径，改由 WSLg 桥接探测）
	if goos != "windows" {
		add("unix", "/mnt/wslg/.X11-unix/X0")
		add("unix", "/tmp/.X11-unix/X0")
	}

	return out
}

func isSafeWSLgSocketPath(p string) bool {
	if p == "" || !strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
		return false
	}
	for _, r := range p {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !isAlphaNum && r != '/' && r != '.' && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func isSafeWSLgDistroName(distro string) bool {
	if distro == "" {
		return true
	}
	if strings.HasPrefix(distro, "-") {
		return false
	}
	for _, r := range distro {
		if r < 0x20 || r == 0x7f {
			return false
		}
		switch r {
		case ' ', '\t', ';', '|', '&', '$', '`', '(', ')', '<', '>', '"', '\'', '\\', '/', ':':
			return false
		}
	}
	return true
}

func parseWSLgX11Addr(addr string) (distro, sockPath string, ok bool) {
	s := strings.TrimSpace(addr)
	if s == "" {
		return "", "", false
	}
	if strings.HasPrefix(s, "/") {
		sockPath = s
	} else if idx := strings.IndexByte(s, ':'); idx >= 0 {
		distro = strings.TrimSpace(s[:idx])
		sockPath = strings.TrimSpace(s[idx+1:])
	} else {
		return "", "", false
	}
	if sockPath == "" {
		sockPath = x11DefaultWSLgSocket
	}
	if !isSafeWSLgSocketPath(sockPath) || !isSafeWSLgDistroName(distro) {
		return "", "", false
	}
	return distro, sockPath, true
}

func buildWSLgProbeArgs(distro, sockPath string) []string {
	script := "test -S '" + sockPath + "' && (command -v socat >/dev/null 2>&1 || command -v python3 >/dev/null 2>&1)"
	if distro != "" {
		return []string{"-d", distro, "--", "sh", "-c", script}
	}
	return []string{"--", "sh", "-c", script}
}

func buildWSLgBridgeScript(sockPath string) string {
	const pyBridge = "import os,select,socket,sys\n" +
		"s=socket.socket(socket.AF_UNIX,socket.SOCK_STREAM)\n" +
		"s.connect(sys.argv[1])\n" +
		"r=sys.stdin.buffer.fileno()\n" +
		"w=sys.stdout.buffer.fileno()\n" +
		"sf=s.fileno()\n" +
		"while True:\n" +
		" rs,_,_=select.select([r,sf],[],[])\n" +
		" if r in rs:\n" +
		"  d=os.read(r,65536)\n" +
		"  if not d: break\n" +
		"  s.sendall(d)\n" +
		" if sf in rs:\n" +
		"  d=s.recv(65536)\n" +
		"  if not d: break\n" +
		"  mv=memoryview(d)\n" +
		"  while mv:\n" +
		"   n=os.write(w,mv)\n" +
		"   mv=mv[n:]\n"
	return "if command -v socat >/dev/null 2>&1; then exec socat STDIO UNIX-CONNECT:'" + sockPath +
		"'; elif command -v python3 >/dev/null 2>&1; then exec python3 -u -c '" + pyBridge + "' '" + sockPath +
		"'; else exit 127; fi"
}

func buildWSLgBridgeArgs(distro, sockPath string) []string {
	script := buildWSLgBridgeScript(sockPath)
	if distro != "" {
		return []string{"-d", distro, "--", "sh", "-c", script}
	}
	return []string{"--", "sh", "-c", script}
}

func decodeWSLListOutput(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	// 兼容 wsl.exe 默认 UTF-16LE 与 WSL_UTF8=1 输出
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		raw = raw[2:]
	} else if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		raw = raw[3:]
	}
	cleaned := make([]byte, 0, len(raw))
	for _, b := range raw {
		if b != 0 {
			cleaned = append(cleaned, b)
		}
	}
	var out []string
	for _, line := range strings.Split(string(cleaned), "\n") {
		name := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if name != "" && isSafeWSLgDistroName(name) {
			out = append(out, name)
		}
	}
	return out
}

func x11Pad4(n int) int {
	return (4 - (n % 4)) % 4
}

func x11Align4(n int) int {
	return n + x11Pad4(n)
}

func readX11ClientSetupPacket(r io.Reader) (x11SetupPacket, error) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return x11SetupPacket{}, err
	}
	byteOrder := hdr[0]
	var bo binary.ByteOrder
	switch byteOrder {
	case 'B':
		bo = binary.BigEndian
	case 'l':
		bo = binary.LittleEndian
	default:
		return x11SetupPacket{byteOrder: byteOrder}, errInvalidX11Setup
	}
	major := bo.Uint16(hdr[2:4])
	minor := bo.Uint16(hdr[4:6])
	nameLen := int(bo.Uint16(hdr[6:8]))
	dataLen := int(bo.Uint16(hdr[8:10]))
	if nameLen > x11MaxAuthFieldLen || dataLen > x11MaxAuthFieldLen {
		return x11SetupPacket{byteOrder: byteOrder, major: major, minor: minor}, errInvalidX11Setup
	}
	var authName string
	if nameLen > 0 {
		buf := make([]byte, x11Align4(nameLen))
		if _, err := io.ReadFull(r, buf); err != nil {
			return x11SetupPacket{byteOrder: byteOrder, major: major, minor: minor}, err
		}
		authName = string(buf[:nameLen])
	}
	var authData []byte
	if dataLen > 0 {
		buf := make([]byte, x11Align4(dataLen))
		if _, err := io.ReadFull(r, buf); err != nil {
			return x11SetupPacket{byteOrder: byteOrder, major: major, minor: minor}, err
		}
		authData = append([]byte(nil), buf[:dataLen]...)
	}
	return x11SetupPacket{
		byteOrder: byteOrder,
		major:     major,
		minor:     minor,
		authName:  authName,
		authData:  authData,
	}, nil
}

func buildX11ClientSetupPacket(byteOrder byte, major, minor uint16, authName string, authData []byte) []byte {
	var bo binary.ByteOrder = binary.BigEndian
	if byteOrder == 'l' {
		bo = binary.LittleEndian
	}
	nameAligned := x11Align4(len(authName))
	dataAligned := x11Align4(len(authData))
	pkt := make([]byte, 12+nameAligned+dataAligned)
	pkt[0] = byteOrder
	pkt[1] = 0
	bo.PutUint16(pkt[2:4], major)
	bo.PutUint16(pkt[4:6], minor)
	bo.PutUint16(pkt[6:8], uint16(len(authName)))
	bo.PutUint16(pkt[8:10], uint16(len(authData)))
	bo.PutUint16(pkt[10:12], 0)
	copy(pkt[12:], authName)
	copy(pkt[12+nameAligned:], authData)
	return pkt
}

func buildX11AuthFailedReply(byteOrder byte, major, minor uint16, reason string) []byte {
	var bo binary.ByteOrder = binary.BigEndian
	if byteOrder == 'l' {
		bo = binary.LittleEndian
	}
	if len(reason) > 255 {
		reason = reason[:255]
	}
	aligned := x11Align4(len(reason))
	pkt := make([]byte, 8+aligned)
	pkt[0] = 0 // Failed
	pkt[1] = byte(len(reason))
	bo.PutUint16(pkt[2:4], major)
	bo.PutUint16(pkt[4:6], minor)
	bo.PutUint16(pkt[6:8], uint16(aligned/4))
	copy(pkt[8:], reason)
	return pkt
}

func extractX11DisplayNumber(network, addr string) string {
	switch network {
	case "unix", "wslg":
		s := addr
		if network == "wslg" {
			if _, sp, ok := parseWSLgX11Addr(addr); ok {
				s = sp
			}
		}
		base := filepath.Base(s)
		if strings.HasPrefix(base, "X") && len(base) > 1 {
			num := base[1:]
			if n, err := strconv.Atoi(num); err == nil && n >= 0 {
				return strconv.Itoa(n)
			}
		}
		return ""
	case "tcp":
		_, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			return ""
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 6000 || port >= 7000 {
			return ""
		}
		return strconv.Itoa(port - 6000)
	default:
		return ""
	}
}

// readLocalXAuthority 纯 Go 解析本机 .Xauthority 文件并返回与目标显示端点最匹配的认证凭据
func readLocalXAuthority(network, addr, authFile string) (authName string, authData []byte, found bool) {
	path := strings.TrimSpace(authFile)
	if path == "" {
		path = strings.TrimSpace(os.Getenv("XAUTHORITY"))
	}
	if path == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			path = filepath.Join(home, ".Xauthority")
		}
	}
	if path == "" {
		return "", nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return "", nil, false
	}

	wantDisp := extractX11DisplayNumber(network, addr)
	var targetHost string
	var targetIP net.IP
	if network == "tcp" {
		if h, _, serr := net.SplitHostPort(addr); serr == nil {
			targetHost = strings.TrimSpace(h)
			targetIP = net.ParseIP(targetHost)
		}
	}
	localHost, _ := os.Hostname()
	isLocalTarget := network == "unix" || network == "wslg" ||
		targetHost == "" || strings.EqualFold(targetHost, "localhost") ||
		(targetIP != nil && targetIP.IsLoopback())

	r := bytes.NewReader(raw)
	readCounted := func() ([]byte, error) {
		var ln uint16
		if err := binary.Read(r, binary.BigEndian, &ln); err != nil {
			return nil, err
		}
		if ln == 0 {
			return nil, nil
		}
		buf := make([]byte, ln)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		return buf, nil
	}

	bestScore := 0
	var bestName string
	var bestData []byte
	for {
		var family uint16
		if err := binary.Read(r, binary.BigEndian, &family); err != nil {
			break
		}
		recAddr, err := readCounted()
		if err != nil {
			break
		}
		recNumBytes, err := readCounted()
		if err != nil {
			break
		}
		recNameBytes, err := readCounted()
		if err != nil {
			break
		}
		recData, err := readCounted()
		if err != nil {
			break
		}
		recName := string(recNameBytes)
		if recName == "" {
			continue
		}
		recNum := string(recNumBytes)

		addrScore := 0
		switch family {
		case x11FamilyWild:
			addrScore = 1
		case x11FamilyLocal:
			if isLocalTarget {
				if localHost != "" && strings.EqualFold(string(recAddr), localHost) {
					addrScore = 2
				} else {
					addrScore = 1
				}
			}
		case x11FamilyInternet:
			if len(recAddr) == 4 {
				ip4 := net.IP(recAddr)
				if targetIP != nil && ip4.Equal(targetIP) {
					addrScore = 2
				} else if isLocalTarget && ip4.IsLoopback() {
					addrScore = 1
				}
			}
		case x11FamilyInternet6:
			if len(recAddr) == 16 {
				ip6 := net.IP(recAddr)
				if targetIP != nil && ip6.Equal(targetIP) {
					addrScore = 2
				} else if isLocalTarget && ip6.IsLoopback() {
					addrScore = 1
				}
			}
		}
		if addrScore == 0 {
			continue
		}

		dispScore := 0
		if wantDisp != "" {
			if recNum == wantDisp {
				dispScore = 4
			} else if recNum == "" {
				dispScore = 2
			}
		} else {
			switch recNum {
			case "":
				dispScore = 3
			case "0":
				dispScore = 2
			default:
				dispScore = 1
			}
		}
		if dispScore == 0 {
			continue
		}

		score := dispScore*10 + addrScore*2
		if recName == x11AuthProtoMITMagicCookie {
			score++
		}
		if score > bestScore {
			bestScore = score
			bestName = recName
			bestData = append([]byte(nil), recData...)
		}
	}
	if bestScore == 0 {
		return "", nil, false
	}
	return bestName, bestData, true
}

type x11ConnPair struct {
	ch    ssh.Channel
	local net.Conn
}

type x11ClientBridge struct {
	mu          sync.Mutex
	refs        int
	network     string
	addr        string
	fakeCookies map[string]int
	conns       map[*x11ConnPair]struct{}
}

func (b *x11ClientBridge) verifyFakeCookie(authName string, authData []byte) bool {
	if authName != x11AuthProtoMITMagicCookie || len(authData) == 0 {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	matched := false
	for ck, cnt := range b.fakeCookies {
		if cnt <= 0 {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(ck), authData) == 1 {
			matched = true
		}
	}
	return matched
}

func (b *x11ClientBridge) serve(client *ssh.Client, chans <-chan ssh.NewChannel) {
	defer func() {
		x11RegMu.Lock()
		if cur, ok := x11RegMap[client]; ok && cur == b {
			delete(x11RegMap, client)
		}
		x11RegMu.Unlock()
		b.closeActiveConns()
	}()

	for newCh := range chans {
		b.mu.Lock()
		active := b.refs > 0
		network := b.network
		addr := b.addr
		b.mu.Unlock()

		if !active {
			_ = newCh.Reject(ssh.Prohibited, "x11 forwarding inactive")
			continue
		}
		go b.handleChannel(newCh, network, addr)
	}
}

func (b *x11ClientBridge) handleChannel(newCh ssh.NewChannel, network, addr string) {
	ch, reqs, err := newCh.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)

	// 1. 严格读取并核验 X11 客户端连接握手包中的会话伪 Cookie（验证失败绝不回连本地 X Server）
	pkt, err := readX11ClientSetupPacket(ch)
	if err != nil {
		if errors.Is(err, errInvalidX11Setup) {
			_, _ = ch.Write(buildX11AuthFailedReply(pkt.byteOrder, pkt.major, pkt.minor, "X11 authentication failed"))
		}
		_ = ch.Close()
		return
	}
	if !b.verifyFakeCookie(pkt.authName, pkt.authData) {
		_, _ = ch.Write(buildX11AuthFailedReply(pkt.byteOrder, pkt.major, pkt.minor, "X11 authentication failed"))
		_ = ch.Close()
		return
	}

	// 2. 伪 Cookie 核验通过后再建立至本地 X11 Server 的连接
	localConn, err := x11DialEndpointFn(network, addr, 3*time.Second)
	if err != nil {
		_, _ = ch.Write(buildX11AuthFailedReply(pkt.byteOrder, pkt.major, pkt.minor, "X11 local display unavailable"))
		_ = ch.Close()
		return
	}

	pair := &x11ConnPair{ch: ch, local: localConn}
	b.mu.Lock()
	if b.refs <= 0 {
		b.mu.Unlock()
		_ = ch.Close()
		_ = localConn.Close()
		return
	}
	if b.conns == nil {
		b.conns = map[*x11ConnPair]struct{}{}
	}
	b.conns[pair] = struct{}{}
	b.mu.Unlock()

	defer func() {
		_ = ch.Close()
		_ = localConn.Close()
		b.mu.Lock()
		delete(b.conns, pair)
		b.mu.Unlock()
	}()

	// 3. 将伪 Cookie 翻译替换为本机 .Xauthority 真实 Cookie（无本地 Cookie 时清空凭据以兼容 VcXsrv -ac / WSLg）
	realName, realData, found := readLocalXAuthority(network, addr, "")
	if !found {
		realName = ""
		realData = nil
	}
	rewritten := buildX11ClientSetupPacket(pkt.byteOrder, pkt.major, pkt.minor, realName, realData)
	if _, err := localConn.Write(rewritten); err != nil {
		return
	}

	// 4. 双向透传后续 X11 协议流
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(localConn, ch)
		_ = localConn.Close()
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(ch, localConn)
		_ = ch.Close()
	}()
	wg.Wait()
}

func (b *x11ClientBridge) closeActiveConns() {
	b.mu.Lock()
	pairs := make([]*x11ConnPair, 0, len(b.conns))
	for p := range b.conns {
		pairs = append(pairs, p)
	}
	b.conns = map[*x11ConnPair]struct{}{}
	b.mu.Unlock()

	for _, p := range pairs {
		_ = p.ch.Close()
		_ = p.local.Close()
	}
}

var (
	x11RegMu  sync.Mutex
	x11RegMap = map[*ssh.Client]*x11ClientBridge{}
)

// SetupSSHX11Forwarding 探测本地 X11 Server 并在指定 SSH 会话上协商 RFC 4254 x11-req 通道桥接
func SetupSSHX11Forwarding(client *ssh.Client, sess *ssh.Session, screen uint32) (func(), error) {
	network, addr, ok := DetectLocalX11Display()
	if !ok {
		return nil, i18n.NewError("t_err_ssh_x11_no_server", "No local X11 server detected (start VcXsrv/Xming or set DISPLAY)", nil, nil)
	}
	return SetupSSHX11ForwardingTo(client, sess, screen, network, addr)
}

// SetupSSHX11ForwardingTo 在指定 SSH 会话上发送 x11-req 并将远端入站 x11 通道双向桥接至目标 X11 地址
func SetupSSHX11ForwardingTo(client *ssh.Client, sess *ssh.Session, screen uint32, network, addr string) (func(), error) {
	if client == nil || sess == nil {
		return nil, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	network = strings.TrimSpace(network)
	addr = strings.TrimSpace(addr)
	if network == "" || addr == "" {
		return nil, i18n.NewError("t_err_ssh_x11_no_server", "No local X11 server detected (start VcXsrv/Xming or set DISPLAY)", nil, nil)
	}

	var cookieRaw [16]byte
	if _, err := rand.Read(cookieRaw[:]); err != nil {
		return nil, err
	}
	cookieKey := string(cookieRaw[:])
	cookieHex := hex.EncodeToString(cookieRaw[:])

	x11RegMu.Lock()
	bridge, exists := x11RegMap[client]
	if !exists {
		chans := client.HandleChannelOpen("x11")
		if chans == nil {
			x11RegMu.Unlock()
			return nil, i18n.NewError("t_err_ssh_x11_register_failed", "Failed to register X11 channel handler on SSH client", nil, nil)
		}
		bridge = &x11ClientBridge{
			network:     network,
			addr:        addr,
			fakeCookies: map[string]int{},
			conns:       map[*x11ConnPair]struct{}{},
		}
		x11RegMap[client] = bridge
		go bridge.serve(client, chans)
	}
	bridge.mu.Lock()
	bridge.network = network
	bridge.addr = addr
	if bridge.fakeCookies == nil {
		bridge.fakeCookies = map[string]int{}
	}
	bridge.fakeCookies[cookieKey]++
	bridge.refs++
	bridge.mu.Unlock()
	x11RegMu.Unlock()

	release := func() {
		bridge.mu.Lock()
		if bridge.refs > 0 {
			bridge.refs--
		}
		if cnt := bridge.fakeCookies[cookieKey]; cnt <= 1 {
			delete(bridge.fakeCookies, cookieKey)
		} else {
			bridge.fakeCookies[cookieKey] = cnt - 1
		}
		shouldDrain := bridge.refs == 0
		bridge.mu.Unlock()
		if shouldDrain {
			bridge.closeActiveConns()
		}
	}

	reqPayload := ssh.Marshal(&sshX11Request{
		SingleConnection: false,
		AuthProtocol:     x11AuthProtoMITMagicCookie,
		AuthCookie:       cookieHex,
		ScreenNumber:     screen,
	})
	accepted, err := sess.SendRequest("x11-req", true, reqPayload)
	if err != nil {
		release()
		return nil, i18n.NewError("t_err_ssh_x11_req_failed", "Failed to negotiate X11 forwarding with remote host", nil, err)
	}
	if !accepted {
		release()
		return nil, i18n.NewError("t_err_ssh_x11_rejected", "Remote SSH server rejected X11 forwarding request", nil, nil)
	}

	var once sync.Once
	return func() {
		once.Do(release)
	}, nil
}
