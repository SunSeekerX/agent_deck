package sshcore

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"html"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/kit/i18n"
)

const (
	defaultHTTPShareTTLMinutes = 30
	maxHTTPShareTTLMinutes     = 24 * 60
)

// HTTPShareConfig 配置便携临时静态 HTTP 文件分享服务
type HTTPShareConfig struct {
	LocalPath  string `json:"localPath"`
	BindAddr   string `json:"bindAddr"` // 127.0.0.1 | 0.0.0.0
	Port       int    `json:"port"`
	TTLMinutes int    `json:"ttlMinutes"` // 默认 30
}

// HTTPShareStatus 描述便携临时 HTTP 分享服务的实时状态、访问链接与一键下载命令
type HTTPShareStatus struct {
	Running   bool      `json:"running"`
	SharePath string    `json:"sharePath"`
	IsDir     bool      `json:"isDir"`
	Token     string    `json:"token"`
	Port      int       `json:"port"`
	BindAddr  string    `json:"bindAddr"`
	URLs      []string  `json:"urls"`
	CurlCmd   string    `json:"curlCmd"`
	WgetCmd   string    `json:"wgetCmd"`
	ExpiresAt time.Time `json:"expiresAt"`
	Downloads int64     `json:"downloads"`
}

// HTTPShareServer 提供带随机 128-bit 令牌防扫描、严格路径穿越防护与定时自动停服的临时静态文件分享服务
type HTTPShareServer struct {
	mu        sync.Mutex
	gen       uint64
	running   bool
	sharePath string
	evalRoot  string
	isDir     bool
	token     string
	bindAddr  string
	port      int
	urls      []string
	curlCmd   string
	wgetCmd   string
	expiresAt time.Time
	downloads *atomic.Int64
	server    *http.Server
	stopTimer *time.Timer
}

// NewHTTPShareServer 创建便携临时静态 HTTP 文件分享服务实例
func NewHTTPShareServer() *HTTPShareServer {
	return &HTTPShareServer{}
}

// Start 启动临时静态 HTTP 文件/目录分享服务（默认 30 分钟后自动停服）
func (s *HTTPShareServer) Start(cfg HTTPShareConfig) (HTTPShareStatus, error) {
	ttlMins := cfg.TTLMinutes
	if ttlMins <= 0 {
		ttlMins = defaultHTTPShareTTLMinutes
	}
	if ttlMins > maxHTTPShareTTLMinutes {
		ttlMins = maxHTTPShareTTLMinutes
	}
	return s.startWithDuration(cfg, time.Duration(ttlMins)*time.Minute)
}

func (s *HTTPShareServer) startWithDuration(cfg HTTPShareConfig, ttl time.Duration) (HTTPShareStatus, error) {
	rawPath := strings.TrimSpace(cfg.LocalPath)
	if rawPath == "" {
		return HTTPShareStatus{}, i18n.NewError("t_err_ssh_share_path_empty", "Share path cannot be empty", nil, nil)
	}
	absPath, err := filepath.Abs(filepath.Clean(rawPath))
	if err != nil {
		return HTTPShareStatus{}, err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return HTTPShareStatus{}, i18n.NewError("t_err_ssh_share_path_missing", "Share path does not exist", nil, err)
	}
	evalRoot, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		evalRoot = absPath
	}

	bindAddr := strings.TrimSpace(cfg.BindAddr)
	if bindAddr == "" {
		bindAddr = "127.0.0.1"
	}
	port := cfg.Port
	if port < 0 || port > 65535 {
		return HTTPShareStatus{}, i18n.NewError("t_err_ssh_share_port_invalid", "Invalid share port: {port}", i18n.Args{"port": port}, nil)
	}

	var tokenRaw [16]byte
	if _, err := rand.Read(tokenRaw[:]); err != nil {
		return HTTPShareStatus{}, err
	}
	token := hex.EncodeToString(tokenRaw[:])

	// 参数校验通过后再停止旧服务，确保同端口重启不会触发 EADDRINUSE
	s.Stop()

	ln, err := net.Listen("tcp", net.JoinHostPort(bindAddr, strconv.Itoa(port)))
	if err != nil {
		return HTTPShareStatus{}, i18n.NewError("t_err_ssh_share_listen_failed", "Failed to bind HTTP share listener on {addr}", i18n.Args{"addr": net.JoinHostPort(bindAddr, strconv.Itoa(port))}, err)
	}
	actualPort := port
	if ta, ok := ln.Addr().(*net.TCPAddr); ok {
		actualPort = ta.Port
	}

	isDir := info.IsDir()
	urls := buildHTTPShareURLs(bindAddr, actualPort, token, absPath, isDir)
	primaryURL := ""
	if len(urls) > 0 {
		primaryURL = urls[0]
	}
	curlCmd, wgetCmd := buildHTTPShareDownloadCommands(primaryURL, isDir)
	dlCounter := &atomic.Int64{}

	handler := newHTTPShareHandler(absPath, evalRoot, isDir, token, dlCounter)
	httpSrv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	expiresAt := time.Now().Add(ttl)

	s.mu.Lock()
	s.gen++
	gen := s.gen
	s.running = true
	s.sharePath = absPath
	s.evalRoot = evalRoot
	s.isDir = isDir
	s.token = token
	s.bindAddr = bindAddr
	s.port = actualPort
	s.urls = urls
	s.curlCmd = curlCmd
	s.wgetCmd = wgetCmd
	s.expiresAt = expiresAt
	s.downloads = dlCounter
	s.server = httpSrv
	s.stopTimer = time.AfterFunc(ttl, func() {
		s.stopIfGen(gen)
	})
	st := s.statusLocked()
	s.mu.Unlock()

	go func() {
		_ = httpSrv.Serve(ln)
	}()

	return st, nil
}

// Extend 将当前运行中分享服务的到期时间延长指定分钟数（默认 +30 分钟）
func (s *HTTPShareServer) Extend(mins int) HTTPShareStatus {
	if mins <= 0 {
		mins = defaultHTTPShareTTLMinutes
	}
	if mins > maxHTTPShareTTLMinutes {
		mins = maxHTTPShareTTLMinutes
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return HTTPShareStatus{}
	}
	now := time.Now()
	base := s.expiresAt
	if base.Before(now) {
		base = now
	}
	newExp := base.Add(time.Duration(mins) * time.Minute)
	if maxExp := now.Add(time.Duration(maxHTTPShareTTLMinutes) * time.Minute); newExp.After(maxExp) {
		newExp = maxExp
	}
	s.expiresAt = newExp
	if s.stopTimer != nil {
		s.stopTimer.Stop()
	}
	gen := s.gen
	s.stopTimer = time.AfterFunc(time.Until(newExp), func() {
		s.stopIfGen(gen)
	})
	return s.statusLocked()
}

// Stop 立即停止 HTTP 分享服务并释放端口与定时器
func (s *HTTPShareServer) Stop() {
	s.mu.Lock()
	srv := s.server
	tm := s.stopTimer
	s.gen++
	s.running = false
	s.server = nil
	s.stopTimer = nil
	s.mu.Unlock()

	if tm != nil {
		tm.Stop()
	}
	if srv != nil {
		_ = srv.Close()
	}
}

func (s *HTTPShareServer) stopIfGen(gen uint64) {
	s.mu.Lock()
	if !s.running || s.gen != gen {
		s.mu.Unlock()
		return
	}
	srv := s.server
	s.gen++
	s.running = false
	s.server = nil
	s.stopTimer = nil
	s.mu.Unlock()

	if srv != nil {
		_ = srv.Close()
	}
}

// Status 返回当前分享服务的实时状态快照（含实时下载次数与剩余有效期）
func (s *HTTPShareServer) Status() HTTPShareStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked()
}

func (s *HTTPShareServer) statusLocked() HTTPShareStatus {
	if !s.running {
		return HTTPShareStatus{}
	}
	var dl int64
	if s.downloads != nil {
		dl = s.downloads.Load()
	}
	urlsCopy := make([]string, len(s.urls))
	copy(urlsCopy, s.urls)
	return HTTPShareStatus{
		Running:   true,
		SharePath: s.sharePath,
		IsDir:     s.isDir,
		Token:     s.token,
		Port:      s.port,
		BindAddr:  s.bindAddr,
		URLs:      urlsCopy,
		CurlCmd:   s.curlCmd,
		WgetCmd:   s.wgetCmd,
		ExpiresAt: s.expiresAt,
		Downloads: dl,
	}
}

// ListLANIPv4s 返回本机活跃非回环局域网 IPv4 地址列表（优先私网段）
func (s *HTTPShareServer) ListLANIPv4s() []string {
	return ListLANIPv4s()
}

// ListLANIPv4s 枚举本机活跃非回环、非链路本地 IPv4 地址并按局域网优先级排序
func ListLANIPv4s() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var ips []net.IP
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, aerr := iface.Addrs()
		if aerr != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			v4 := ip.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsUnspecified() {
				continue
			}
			str := v4.String()
			if seen[str] {
				continue
			}
			seen[str] = true
			ips = append(ips, v4)
		}
	}
	sort.Slice(ips, func(i, j int) bool {
		pi := lanIPv4Priority(ips[i])
		pj := lanIPv4Priority(ips[j])
		if pi != pj {
			return pi < pj
		}
		return ips[i].String() < ips[j].String()
	})
	out := make([]string, len(ips))
	for i, ip := range ips {
		out[i] = ip.String()
	}
	return out
}

func lanIPv4Priority(ip net.IP) int {
	v4 := ip.To4()
	if v4 == nil {
		return 9
	}
	switch {
	case v4[0] == 192 && v4[1] == 168:
		return 1
	case v4[0] == 10:
		return 2
	case v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31:
		return 3
	default:
		return 5
	}
}

func buildHTTPShareURLs(bindAddr string, port int, token, absPath string, isDir bool) []string {
	suffix := "/s/" + token + "/"
	if !isDir {
		suffix = "/s/" + token + "/" + url.PathEscape(filepath.Base(absPath))
	}
	if bindAddr == "0.0.0.0" || bindAddr == "::" {
		lanIPs := ListLANIPv4s()
		urls := make([]string, 0, len(lanIPs)+1)
		for _, ip := range lanIPs {
			urls = append(urls, fmt.Sprintf("http://%s:%d%s", ip, port, suffix))
		}
		urls = append(urls, fmt.Sprintf("http://127.0.0.1:%d%s", port, suffix))
		return urls
	}
	host := bindAddr
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return []string{fmt.Sprintf("http://%s:%d%s", host, port, suffix)}
}

func buildHTTPShareDownloadCommands(primaryURL string, isDir bool) (curlCmd, wgetCmd string) {
	if primaryURL == "" {
		return "", ""
	}
	if isDir {
		return fmt.Sprintf("curl -fL %q", primaryURL), fmt.Sprintf("wget -r -np -nH --cut-dirs=2 %q", primaryURL)
	}
	return fmt.Sprintf("curl -fLO %q", primaryURL), fmt.Sprintf("wget %q", primaryURL)
}

func newHTTPShareHandler(absRoot, evalRoot string, isDir bool, token string, downloads *atomic.Int64) http.Handler {
	tokenBytes := []byte(token)
	baseName := filepath.Base(absRoot)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		// 严格检查原始请求路径，拒绝路径穿越与控制字符
		rawPath := r.URL.Path
		escPath := r.URL.EscapedPath()
		if hasPathTraversal(rawPath) || hasPathTraversal(escPath) {
			http.NotFound(w, r)
			return
		}

		if !strings.HasPrefix(rawPath, "/s/") {
			http.NotFound(w, r)
			return
		}
		rest := rawPath[len("/s/"):]
		reqToken := rest
		subPath := ""
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			reqToken = rest[:slash]
			subPath = rest[slash+1:]
		}
		if len(reqToken) != len(tokenBytes) || subtle.ConstantTimeCompare([]byte(reqToken), tokenBytes) != 1 {
			http.NotFound(w, r)
			return
		}

		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")

		if !isDir {
			if subPath != "" && subPath != baseName {
				http.NotFound(w, r)
				return
			}
			serveSingleSharedFile(w, r, absRoot, baseName, downloads)
			return
		}

		cleanRel := strings.TrimPrefix(path.Clean("/"+subPath), "/")
		targetPath := absRoot
		if cleanRel != "" {
			targetPath = filepath.Join(absRoot, filepath.FromSlash(cleanRel))
		}
		if !isPathWithinRoot(absRoot, targetPath) {
			http.NotFound(w, r)
			return
		}
		evalTarget, err := filepath.EvalSymlinks(targetPath)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if !isPathWithinRoot(evalRoot, evalTarget) {
			http.NotFound(w, r)
			return
		}

		st, err := os.Stat(evalTarget)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if !st.IsDir() {
			serveSingleSharedFile(w, r, evalTarget, st.Name(), downloads)
			return
		}
		serveSharedDirListing(w, r, evalTarget, "/s/"+token+"/"+cleanRel)
	})
}

func hasPathTraversal(p string) bool {
	if strings.ContainsAny(p, "\\\x00") {
		return true
	}
	low := strings.ToLower(p)
	if strings.Contains(low, "%2e%2e") || strings.Contains(low, "%5c") || strings.Contains(low, "%00") {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isPathWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func serveSingleSharedFile(w http.ResponseWriter, r *http.Request, filePath, displayName string, downloads *atomic.Int64) {
	f, err := os.Open(filePath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	if cd := mime.FormatMediaType("attachment", map[string]string{"filename": displayName}); cd != "" {
		w.Header().Set("Content-Disposition", cd)
	}
	if r.Method == http.MethodGet && downloads != nil {
		downloads.Add(1)
	}
	http.ServeContent(w, r, displayName, st.ModTime(), f)
}

func serveSharedDirListing(w http.ResponseWriter, r *http.Request, dirPath, urlBase string) {
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	sort.Slice(entries, func(i, j int) bool {
		di, dj := entries[i].IsDir(), entries[j].IsDir()
		if di != dj {
			return di
		}
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})
	if !strings.HasSuffix(urlBase, "/") {
		urlBase += "/"
	}
	var b strings.Builder
	b.WriteString("<!doctype html><html><head><meta charset=\"utf-8\"><title>Shared Files</title></head><body><h3>Shared Files</h3><ul>")
	for _, e := range entries {
		name := e.Name()
		href := urlBase + url.PathEscape(name)
		label := name
		if e.IsDir() {
			href += "/"
			label += "/"
		}
		fmt.Fprintf(&b, "<li><a href=\"%s\">%s</a></li>", html.EscapeString(href), html.EscapeString(label))
	}
	b.WriteString("</ul></body></html>")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte(b.String()))
	}
}
