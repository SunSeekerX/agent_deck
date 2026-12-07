//go:build !mygo_noinspector

package devnet

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

type captureIDKey struct{}

type captureIDSlot struct {
	id atomic.Uint64
}

type store struct {
	mu           sync.RWMutex
	entries      []Entry
	index        map[uint64]int
	maxEntries   int
	nextID       atomic.Uint64
	version      atomic.Uint64
	totalCount   atomic.Int64
	pendingCount atomic.Int64
	errorCount   atomic.Int64
	enabled      atomic.Bool
	recording    atomic.Bool
	defaultOnce  sync.Once
	subMu        sync.Mutex
	nextSubID    uint64
	subscribers  map[uint64]func()
	notifyTimer  *time.Timer
}

var defaultStore = newStore(DefaultMaxEntries)

func newStore(maxEntries int) *store {
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntries
	}
	s := &store{
		entries:     make([]Entry, 0, min(maxEntries, 128)),
		index:       make(map[uint64]int, min(maxEntries, 128)),
		maxEntries:  maxEntries,
		subscribers: make(map[uint64]func()),
	}
	s.recording.Store(true)
	return s
}

// Enable 开启或关闭开发态网络捕获总线（非 DevMode 时保持关闭以实现零开销）
func Enable(on bool) {
	defaultStore.enabled.Store(on)
	defaultStore.scheduleNotify()
}

// IsEnabled 返回捕获总线是否已启用
func IsEnabled() bool {
	return defaultStore.enabled.Load()
}

// SetRecording 暂停或恢复网络请求录制
func SetRecording(on bool) {
	defaultStore.recording.Store(on)
	defaultStore.scheduleNotify()
}

// IsRecording 返回当前是否正在录制请求
func IsRecording() bool {
	return defaultStore.recording.Load()
}

// InstallDefaultTransport 包装 http.DefaultTransport，捕获所有使用默认客户端的出站 HTTP 请求
func InstallDefaultTransport() {
	defaultStore.defaultOnce.Do(func() {
		base := http.DefaultTransport
		if base == nil {
			base = &http.Transport{Proxy: http.ProxyFromEnvironment}
		}
		if _, already := base.(*captureTransport); already {
			return
		}
		http.DefaultTransport = WrapTransport(SourceHTTP, base, CaptureOptions{ProxyPolicy: ProxyPolicyEnv})
	})
}

// WrapTransport 为任意 http.RoundTripper 挂载开发态无侵入捕获层（支持透传 CloseIdleConnections 与代理策略）
func WrapTransport(source string, base http.RoundTripper, opts ...CaptureOptions) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
		if base == nil {
			base = &http.Transport{Proxy: http.ProxyFromEnvironment}
		}
	}
	// 避免双层嵌套重复记录同一请求
	if existing, ok := base.(*captureTransport); ok {
		base = existing.base
	}
	var opt CaptureOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	if opt.MaxBodyBytes <= 0 {
		opt.MaxBodyBytes = DefaultMaxBodyBytes
	}
	if strings.TrimSpace(opt.ProxyPolicy) == "" {
		if strings.TrimSpace(opt.ProxyURL) != "" {
			opt.ProxyPolicy = ProxyPolicyCustom
		} else {
			opt.ProxyPolicy = ProxyPolicyEnv
		}
	}
	if strings.TrimSpace(source) == "" {
		source = SourceHTTP
	}
	return &captureTransport{
		store:  defaultStore,
		source: source,
		base:   base,
		opts:   opt,
	}
}

// Snapshot 返回按时间倒序（最新在前）排列的请求快照切片
func Snapshot() []Entry {
	return defaultStore.snapshot()
}

// Get 按 ID 获取单条请求记录副本
func Get(id uint64) (Entry, bool) {
	return defaultStore.get(id)
}

// StatsSummary 返回当前录制状态与实时请求数/异常数统计（O(1) 无锁原子读取）
func StatsSummary() Stats {
	return defaultStore.stats()
}

// Version 返回捕获缓冲区的单调递增版本号（每次新增、更新或清空时递增），供 UI 缓存按需失效
func Version() uint64 {
	return defaultStore.version.Load()
}

// Clear 清空当前缓冲区内全部已捕获请求
func Clear() {
	defaultStore.clear()
}

// Subscribe 注册变更通知（内部防抖合并，避免高并发请求刷爆 UI 线程），返回取消订阅函数
func Subscribe(fn func()) func() {
	if fn == nil {
		return func() {}
	}
	defaultStore.subMu.Lock()
	defaultStore.nextSubID++
	id := defaultStore.nextSubID
	defaultStore.subscribers[id] = fn
	defaultStore.subMu.Unlock()
	return func() {
		defaultStore.subMu.Lock()
		delete(defaultStore.subscribers, id)
		defaultStore.subMu.Unlock()
	}
}

func (s *store) scheduleNotify() {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	if len(s.subscribers) == 0 {
		return
	}
	if s.notifyTimer != nil {
		return
	}
	s.notifyTimer = time.AfterFunc(45*time.Millisecond, func() {
		s.subMu.Lock()
		s.notifyTimer = nil
		subs := make([]func(), 0, len(s.subscribers))
		for _, fn := range s.subscribers {
			subs = append(subs, fn)
		}
		s.subMu.Unlock()
		for _, fn := range subs {
			fn()
		}
	})
}

func (s *store) add(e Entry) uint64 {
	id := s.nextID.Add(1)
	e.ID = id
	e.Seq = id
	s.mu.Lock()
	if len(s.entries) >= s.maxEntries {
		// 裁剪最旧的 1/5 条目以摊薄重建索引成本，同步扣除被淘汰条目的原子计数
		drop := max(1, s.maxEntries/5)
		var dropPending, dropErrors int64
		for i := 0; i < drop; i++ {
			if s.entries[i].Pending {
				dropPending++
			}
			if s.entries[i].IsError() {
				dropErrors++
			}
		}
		if dropPending > 0 {
			s.pendingCount.Add(-dropPending)
		}
		if dropErrors > 0 {
			s.errorCount.Add(-dropErrors)
		}
		s.entries = append(s.entries[:0], s.entries[drop:]...)
		s.rebuildIndexLocked()
	}
	s.index[id] = len(s.entries)
	s.entries = append(s.entries, e)
	if e.Pending {
		s.pendingCount.Add(1)
	}
	if e.IsError() {
		s.errorCount.Add(1)
	}
	s.totalCount.Store(int64(len(s.entries)))
	s.version.Add(1)
	s.mu.Unlock()
	s.scheduleNotify()
	return id
}

func (s *store) update(id uint64, fn func(e *Entry)) {
	s.mu.Lock()
	idx, ok := s.index[id]
	if ok && idx >= 0 && idx < len(s.entries) && s.entries[idx].ID == id {
		wasPending := s.entries[idx].Pending
		wasError := s.entries[idx].IsError()
		fn(&s.entries[idx])
		nowPending := s.entries[idx].Pending
		nowError := s.entries[idx].IsError()
		if wasPending != nowPending {
			if nowPending {
				s.pendingCount.Add(1)
			} else {
				s.pendingCount.Add(-1)
			}
		}
		if wasError != nowError {
			if nowError {
				s.errorCount.Add(1)
			} else {
				s.errorCount.Add(-1)
			}
		}
		s.version.Add(1)
	}
	s.mu.Unlock()
	s.scheduleNotify()
}

func (s *store) rebuildIndexLocked() {
	clear(s.index)
	for i := range s.entries {
		s.index[s.entries[i].ID] = i
	}
}

func (s *store) snapshot() []Entry {
	s.mu.RLock()
	n := len(s.entries)
	out := make([]Entry, n)
	for i := 0; i < n; i++ {
		out[i] = cloneEntry(s.entries[n-1-i])
	}
	s.mu.RUnlock()
	return out
}

func (s *store) get(id uint64) (Entry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	idx, ok := s.index[id]
	if !ok || idx < 0 || idx >= len(s.entries) || s.entries[idx].ID != id {
		return Entry{}, false
	}
	return cloneEntry(s.entries[idx]), true
}

func (s *store) stats() Stats {
	return Stats{
		Total:     int(s.totalCount.Load()),
		Pending:   int(s.pendingCount.Load()),
		Errors:    int(s.errorCount.Load()),
		Recording: s.recording.Load(),
		Enabled:   s.enabled.Load(),
	}
}

func (s *store) clear() {
	s.mu.Lock()
	s.entries = s.entries[:0]
	clear(s.index)
	s.totalCount.Store(0)
	s.pendingCount.Store(0)
	s.errorCount.Store(0)
	s.version.Add(1)
	s.mu.Unlock()
	s.scheduleNotify()
}

func cloneEntry(e Entry) Entry {
	if e.ReqHeaders != nil {
		e.ReqHeaders = e.ReqHeaders.Clone()
	}
	if e.RespHeaders != nil {
		e.RespHeaders = e.RespHeaders.Clone()
	}
	return e
}

type captureTransport struct {
	store  *store
	source string
	base   http.RoundTripper
	opts   CaptureOptions
}

// CloseIdleConnections 透传给底层 RoundTripper，确保开发态连接池回收语义与正式版一致
func (t *captureTransport) CloseIdleConnections() {
	if t == nil || t.base == nil {
		return
	}
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func (t *captureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.store == nil || !t.store.enabled.Load() || !t.store.recording.Load() {
		return t.base.RoundTrip(req)
	}

	reqClone := req.Clone(req.Context())
	startAt := time.Now()

	source := t.source
	if tag := strings.TrimSpace(reqClone.Header.Get("X-AgentDeck-DevNet-Source")); tag != "" {
		source = tag
		reqClone.Header.Del("X-AgentDeck-DevNet-Source")
	}

	proxyPolicy := t.opts.ProxyPolicy
	proxyURL := t.opts.ProxyURL
	if t.opts.ResolveProxy != nil {
		if rp, ru := t.opts.ResolveProxy(reqClone); strings.TrimSpace(rp) != "" {
			proxyPolicy = strings.TrimSpace(rp)
			proxyURL = strings.TrimSpace(ru)
		}
	}

	hasReqBody := reqClone.Body != nil && reqClone.Body != http.NoBody
	entry := Entry{
		Source:          source,
		Method:          reqClone.Method,
		URL:             reqClone.URL.String(),
		Scheme:          reqClone.URL.Scheme,
		Host:            reqClone.URL.Host,
		Path:            reqClone.URL.RequestURI(),
		ProxyPolicy:     proxyPolicy,
		ProxyURL:        proxyURL,
		StartedAt:       startAt,
		Pending:         true,
		MetadataOnly:    t.opts.MetadataOnly,
		ReqHeaders:      reqClone.Header.Clone(),
		ReqContentType:  reqClone.Header.Get("Content-Type"),
		ReqBytes:        max(int64(0), reqClone.ContentLength),
		ReqHasBody:      hasReqBody,
		ReqBodyComplete: !hasReqBody,
	}
	if entry.Host == "" {
		entry.Host = reqClone.Host
	}
	if entry.Path == "" {
		entry.Path = "/"
	}

	id := t.store.add(entry)
	if slot, ok := reqClone.Context().Value(captureIDKey{}).(*captureIDSlot); ok && slot != nil {
		slot.id.Store(id)
	}

	var reqCap *limitedTeeReader
	if hasReqBody {
		maxReq := t.opts.MaxBodyBytes
		if t.opts.MetadataOnly {
			maxReq = 0
		}
		// 挂载实时回调：即使在 HTTP/2 响应头提前返回后请求体继续写入，也能完整更新 ReqBody 与 ReqBodyComplete
		reqCap = newLimitedTeeReader(reqClone.Body, maxReq, func(data []byte, total int64, trunc bool, done bool, eof bool, readErr error) {
			t.store.update(id, func(e *Entry) {
				if total > 0 || done {
					e.ReqBytes = total
				}
				if !t.opts.MetadataOnly {
					lossless := applyBodyPreview(data, trunc, e.ReqContentType, &e.ReqBody, &e.ReqTruncated, &e.ReqBinary)
					if eof && readErr == nil && !trunc && !e.ReqBinary && lossless {
						e.ReqBodyComplete = true
					}
				}
				if readErr != nil && e.Error == "" {
					e.Error = readErr.Error()
				}
			})
		})
		reqClone.Body = reqCap
	}

	// 叠加 httptrace.ClientTrace 精确采集 DNS/TCP/TLS/TTFB 分段耗时，不破坏业务侧已有 trace
	var (
		traceMu        sync.Mutex
		dnsStart       time.Time
		connectStart   time.Time
		tlsStart       time.Time
		gotFirstByteAt time.Time
		dnsMs          float64
		tcpMs          float64
		tlsMs          float64
		ttfbMs         float64
		reusedConn     bool
		remoteAddr     string
		tlsVer         string
	)
	trace := &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) {
			traceMu.Lock()
			dnsStart = time.Now()
			traceMu.Unlock()
		},
		DNSDone: func(httptrace.DNSDoneInfo) {
			traceMu.Lock()
			if !dnsStart.IsZero() {
				dnsMs = msSince(dnsStart)
			}
			traceMu.Unlock()
		},
		ConnectStart: func(_, _ string) {
			traceMu.Lock()
			connectStart = time.Now()
			traceMu.Unlock()
		},
		ConnectDone: func(_, addr string, err error) {
			traceMu.Lock()
			if !connectStart.IsZero() {
				tcpMs = msSince(connectStart)
			}
			if err == nil && addr != "" {
				remoteAddr = addr
			}
			traceMu.Unlock()
		},
		TLSHandshakeStart: func() {
			traceMu.Lock()
			tlsStart = time.Now()
			traceMu.Unlock()
		},
		TLSHandshakeDone: func(cs tls.ConnectionState, err error) {
			traceMu.Lock()
			if !tlsStart.IsZero() {
				tlsMs = msSince(tlsStart)
			}
			if err == nil {
				tlsVer = tlsVersionName(cs.Version)
			}
			traceMu.Unlock()
		},
		GotConn: func(info httptrace.GotConnInfo) {
			traceMu.Lock()
			reusedConn = info.Reused
			if info.Conn != nil && info.Conn.RemoteAddr() != nil {
				remoteAddr = info.Conn.RemoteAddr().String()
			}
			traceMu.Unlock()
		},
		GotFirstResponseByte: func() {
			traceMu.Lock()
			gotFirstByteAt = time.Now()
			ttfbMs = float64(gotFirstByteAt.Sub(startAt).Microseconds()) / 1000.0
			traceMu.Unlock()
		},
	}

	reqClone = reqClone.WithContext(httptrace.WithClientTrace(reqClone.Context(), trace))
	resp, err := t.base.RoundTrip(reqClone)
	headersDoneAt := time.Now()

	traceMu.Lock()
	snapDNS := dnsMs
	snapTCP := tcpMs
	snapTLS := tlsMs
	snapTTFB := ttfbMs
	snapFirstByte := gotFirstByteAt
	snapReused := reusedConn
	snapRemote := remoteAddr
	snapTLSVer := tlsVer
	traceMu.Unlock()

	if snapFirstByte.IsZero() {
		snapFirstByte = headersDoneAt
		snapTTFB = float64(headersDoneAt.Sub(startAt).Microseconds()) / 1000.0
	}

	var reqBodyBytes []byte
	var reqTotalBytes int64
	var reqTrunc bool
	var reqEOF bool
	var reqReadErr error
	if reqCap != nil {
		reqBodyBytes, reqTotalBytes, reqTrunc, reqEOF, reqReadErr = reqCap.snapshot()
	}

	if err != nil {
		t.store.update(id, func(e *Entry) {
			e.Pending = false
			e.CompletedAt = headersDoneAt
			e.Error = err.Error()
			e.RemoteAddr = snapRemote
			e.TLSVersion = snapTLSVer
			e.Timing = Timing{
				DNSMs:      snapDNS,
				TCPMs:      snapTCP,
				TLSMs:      snapTLS,
				TTFBMs:     snapTTFB,
				TotalMs:    float64(headersDoneAt.Sub(startAt).Microseconds()) / 1000.0,
				ReusedConn: snapReused,
			}
			if reqTotalBytes > e.ReqBytes {
				e.ReqBytes = reqTotalBytes
			}
			if !t.opts.MetadataOnly && !e.ReqBodyComplete && len(reqBodyBytes) >= len(e.ReqBody) {
				lossless := applyBodyPreview(reqBodyBytes, reqTrunc, e.ReqContentType, &e.ReqBody, &e.ReqTruncated, &e.ReqBinary)
				if reqEOF && reqReadErr == nil && !reqTrunc && !e.ReqBinary && lossless {
					e.ReqBodyComplete = true
				}
			}
		})
		return nil, err
	}

	respHeaders := resp.Header.Clone()
	respCT := resp.Header.Get("Content-Type")
	t.store.update(id, func(e *Entry) {
		e.Protocol = resp.Proto
		e.StatusCode = resp.StatusCode
		e.StatusText = resp.Status
		e.RemoteAddr = snapRemote
		e.TLSVersion = snapTLSVer
		e.RespHeaders = respHeaders
		e.RespContentType = respCT
		if resp.ContentLength > 0 {
			e.RespBytes = resp.ContentLength
		}
		if reqTotalBytes > e.ReqBytes {
			e.ReqBytes = reqTotalBytes
		}
		if !t.opts.MetadataOnly && !e.ReqBodyComplete && len(reqBodyBytes) >= len(e.ReqBody) {
			lossless := applyBodyPreview(reqBodyBytes, reqTrunc, e.ReqContentType, &e.ReqBody, &e.ReqTruncated, &e.ReqBinary)
			if reqEOF && reqReadErr == nil && !reqTrunc && !e.ReqBinary && lossless {
				e.ReqBodyComplete = true
			}
		}
		e.Timing = Timing{
			DNSMs:      snapDNS,
			TCPMs:      snapTCP,
			TLSMs:      snapTLS,
			TTFBMs:     snapTTFB,
			TotalMs:    float64(headersDoneAt.Sub(startAt).Microseconds()) / 1000.0,
			ReusedConn: snapReused,
		}
	})

	if resp.Body == nil || resp.Body == http.NoBody {
		t.store.update(id, func(e *Entry) {
			e.Pending = false
			e.CompletedAt = headersDoneAt
		})
		return resp, nil
	}

	maxResp := t.opts.MaxBodyBytes
	if t.opts.MetadataOnly {
		maxResp = 0
	}
	resp.Body = newLimitedTeeReader(resp.Body, maxResp, func(data []byte, total int64, trunc bool, done bool, _ bool, readErr error) {
		now := time.Now()
		dlMs := float64(now.Sub(snapFirstByte).Microseconds()) / 1000.0
		if dlMs < 0 {
			dlMs = 0
		}
		totalMs := float64(now.Sub(startAt).Microseconds()) / 1000.0
		t.store.update(id, func(e *Entry) {
			if total > 0 || done {
				e.RespBytes = total
			}
			e.Timing.DownloadMs = dlMs
			e.Timing.TotalMs = totalMs
			if !t.opts.MetadataOnly {
				applyBodyPreview(data, trunc, e.RespContentType, &e.RespBody, &e.RespTruncated, &e.RespBinary)
			}
			if readErr != nil && e.Error == "" {
				e.Error = readErr.Error()
			}
			if done {
				e.Pending = false
				e.CompletedAt = now
			}
		})
	})

	return resp, nil
}

type teeUpdateFunc func(data []byte, total int64, trunc bool, done bool, eof bool, readErr error)

type limitedTeeReader struct {
	rc       io.ReadCloser
	limit    int
	mu       sync.Mutex
	buf      bytes.Buffer
	total    int64
	trunc    bool
	eofSeen  bool
	readErr  error
	finished bool
	onUpdate teeUpdateFunc
	lastPush time.Time
}

func newLimitedTeeReader(rc io.ReadCloser, limit int, onUpdate teeUpdateFunc) *limitedTeeReader {
	return &limitedTeeReader{
		rc:       rc,
		limit:    limit,
		onUpdate: onUpdate,
	}
}

func (r *limitedTeeReader) Read(p []byte) (int, error) {
	n, err := r.rc.Read(p)
	var (
		shouldPush bool
		isDone     bool
		isEOF      bool
		pushErr    error
		snapData   []byte
		snapTotal  int64
		snapTrunc  bool
	)
	r.mu.Lock()
	if n > 0 {
		r.total += int64(n)
		if r.limit > 0 {
			rem := r.limit - r.buf.Len()
			if rem > 0 {
				take := min(n, rem)
				_, _ = r.buf.Write(p[:take])
				if n > rem {
					r.trunc = true
				}
			} else {
				r.trunc = true
			}
		}
		if r.onUpdate != nil && time.Since(r.lastPush) >= 120*time.Millisecond {
			r.lastPush = time.Now()
			shouldPush = true
			snapData = append([]byte(nil), r.buf.Bytes()...)
			snapTotal = r.total
			snapTrunc = r.trunc
		}
	}
	if err != nil && !r.finished {
		r.finished = true
		if errors.Is(err, io.EOF) {
			r.eofSeen = true
		} else {
			r.readErr = err
		}
		if r.onUpdate != nil {
			shouldPush = true
			isDone = true
			isEOF = r.eofSeen
			pushErr = r.readErr
			snapData = append([]byte(nil), r.buf.Bytes()...)
			snapTotal = r.total
			snapTrunc = r.trunc
		}
	}
	r.mu.Unlock()
	if shouldPush {
		r.onUpdate(snapData, snapTotal, snapTrunc, isDone, isEOF, pushErr)
	}
	return n, err
}

func (r *limitedTeeReader) Close() error {
	err := r.rc.Close()
	var (
		shouldPush bool
		isEOF      bool
		pushErr    error
		snapData   []byte
		snapTotal  int64
		snapTrunc  bool
	)
	r.mu.Lock()
	if !r.finished {
		r.finished = true
		if err != nil && r.readErr == nil {
			r.readErr = err
		}
		if r.onUpdate != nil {
			shouldPush = true
			isEOF = r.eofSeen
			pushErr = r.readErr
			snapData = append([]byte(nil), r.buf.Bytes()...)
			snapTotal = r.total
			snapTrunc = r.trunc
		}
	} else if err != nil && r.readErr == nil {
		r.readErr = err
		if r.onUpdate != nil {
			shouldPush = true
			isEOF = r.eofSeen
			pushErr = r.readErr
			snapData = append([]byte(nil), r.buf.Bytes()...)
			snapTotal = r.total
			snapTrunc = r.trunc
		}
	}
	r.mu.Unlock()
	if shouldPush {
		r.onUpdate(snapData, snapTotal, snapTrunc, true, isEOF, pushErr)
	}
	return err
}

func (r *limitedTeeReader) snapshot() (data []byte, total int64, trunc bool, eof bool, readErr error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]byte(nil), r.buf.Bytes()...), r.total, r.trunc, r.eofSeen, r.readErr
}

func applyBodyPreview(raw []byte, trunc bool, contentType string, dstBody *string, dstTrunc *bool, dstBin *bool) bool {
	*dstTrunc = trunc
	if len(raw) == 0 {
		*dstBody = ""
		*dstBin = false
		return !trunc
	}
	if looksBinary(raw, contentType) {
		*dstBin = true
		*dstBody = ""
		return false
	}
	*dstBin = false
	validUTF8 := utf8.Valid(raw)
	if validUTF8 {
		*dstBody = string(raw)
		return !trunc
	}
	*dstBody = trimIncompleteUTF8(raw)
	return false
}

func looksBinary(raw []byte, contentType string) bool {
	ct := strings.ToLower(contentType)
	if strings.HasPrefix(ct, "image/") || strings.HasPrefix(ct, "audio/") || strings.HasPrefix(ct, "video/") ||
		strings.Contains(ct, "octet-stream") || strings.Contains(ct, "application/zip") || strings.Contains(ct, "application/gzip") ||
		strings.Contains(ct, "application/pdf") || strings.Contains(ct, "font/") {
		return true
	}
	checkLen := min(len(raw), 512)
	if bytes.IndexByte(raw[:checkLen], 0) >= 0 {
		return true
	}
	return false
}

func trimIncompleteUTF8(raw []byte) string {
	for len(raw) > 0 && !utf8.Valid(raw) {
		// 仅裁掉末尾最多 3 个因截断而残缺的 UTF-8 字节
		if len(raw) > 3 && utf8.Valid(raw[:len(raw)-1]) {
			raw = raw[:len(raw)-1]
			break
		}
		if len(raw) > 3 && utf8.Valid(raw[:len(raw)-2]) {
			raw = raw[:len(raw)-2]
			break
		}
		if len(raw) > 3 && utf8.Valid(raw[:len(raw)-3]) {
			raw = raw[:len(raw)-3]
			break
		}
		return string(bytes.ToValidUTF8(raw, []byte("?")))
	}
	return string(raw)
}

func msSince(t time.Time) float64 {
	return float64(time.Since(t).Microseconds()) / 1000.0
}

func tlsVersionName(v uint16) string {
	switch v {
	case tls.VersionTLS10:
		return "TLS 1.0"
	case tls.VersionTLS11:
		return "TLS 1.1"
	case tls.VersionTLS12:
		return "TLS 1.2"
	case tls.VersionTLS13:
		return "TLS 1.3"
	default:
		return ""
	}
}
