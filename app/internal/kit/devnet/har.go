//go:build !mygo_noinspector

package devnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ModifiedReplayRequest 描述在 DevTools 网络面板中编辑并重放单条 HTTP 请求的自定义覆盖项
type ModifiedReplayRequest struct {
	Method  string
	URL     string
	Headers http.Header
	Body    string
	HasBody bool
}

type harArchive struct {
	Log harLog `json:"log"`
}

type harLog struct {
	Version string     `json:"version"`
	Creator harCreator `json:"creator"`
	Entries []harEntry `json:"entries"`
}

type harCreator struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type harNameValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type harPostData struct {
	MimeType string `json:"mimeType"`
	Text     string `json:"text"`
}

type harRequest struct {
	Method      string         `json:"method"`
	URL         string         `json:"url"`
	HTTPVersion string         `json:"httpVersion"`
	Cookies     []harNameValue `json:"cookies"`
	Headers     []harNameValue `json:"headers"`
	QueryString []harNameValue `json:"queryString"`
	PostData    *harPostData   `json:"postData,omitempty"`
	HeadersSize int64          `json:"headersSize"`
	BodySize    int64          `json:"bodySize"`
}

type harContent struct {
	Size     int64  `json:"size"`
	MimeType string `json:"mimeType"`
	Text     string `json:"text,omitempty"`
}

type harResponse struct {
	Status      int            `json:"status"`
	StatusText  string         `json:"statusText"`
	HTTPVersion string         `json:"httpVersion"`
	Cookies     []harNameValue `json:"cookies"`
	Headers     []harNameValue `json:"headers"`
	Content     harContent     `json:"content"`
	RedirectURL string         `json:"redirectURL"`
	HeadersSize int64          `json:"headersSize"`
	BodySize    int64          `json:"bodySize"`
}

type harTimings struct {
	Blocked float64 `json:"blocked"`
	DNS     float64 `json:"dns"`
	Connect float64 `json:"connect"`
	Send    float64 `json:"send"`
	Wait    float64 `json:"wait"`
	Receive float64 `json:"receive"`
	SSL     float64 `json:"ssl"`
}

type harEntry struct {
	StartedDateTime string         `json:"startedDateTime"`
	Time            float64        `json:"time"`
	Request         harRequest     `json:"request"`
	Response        harResponse    `json:"response"`
	Cache           map[string]any `json:"cache"`
	Timings         harTimings     `json:"timings"`
	ServerIPAddress string         `json:"serverIPAddress,omitempty"`
	Comment         string         `json:"comment,omitempty"`
}

// ExportHAR 将已捕获的网络请求条目导出为标准 HAR 1.2 JSON；默认脱敏 URL、请求/响应头与正文中的凭据
func ExportHAR(entries []Entry, includeSensitive bool) ([]byte, error) {
	ordered := make([]Entry, len(entries))
	copy(ordered, entries)
	sort.SliceStable(ordered, func(i, j int) bool {
		if !ordered[i].StartedAt.Equal(ordered[j].StartedAt) {
			return ordered[i].StartedAt.Before(ordered[j].StartedAt)
		}
		return ordered[i].Seq < ordered[j].Seq
	})

	harEntries := make([]harEntry, 0, len(ordered))
	for _, e := range ordered {
		harEntries = append(harEntries, buildHAREntry(e, includeSensitive))
	}

	doc := harArchive{
		Log: harLog{
			Version: "1.2",
			Creator: harCreator{
				Name:    "AgentDeck",
				Version: "1",
			},
			Entries: harEntries,
		},
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func buildHAREntry(e Entry, includeSensitive bool) harEntry {
	started := e.StartedAt
	if started.IsZero() {
		started = time.Now()
	}
	proto := strings.TrimSpace(e.Protocol)
	if proto == "" {
		proto = "HTTP/1.1"
	}
	method := strings.TrimSpace(e.Method)
	if method == "" {
		method = http.MethodGet
	}

	safeURL := SanitizeURL(e.URL, includeSensitive)
	reqHeaders := buildHARHeaders(e.ReqHeaders, includeSensitive)
	respHeaders := buildHARHeaders(e.RespHeaders, includeSensitive)
	queryItems := buildHARQueryString(safeURL)

	var postData *harPostData
	if !e.MetadataOnly && !e.ReqBinary && e.ReqBody != "" {
		safeReqBody := SanitizeBody(e.ReqBody, e.ReqContentType, includeSensitive)
		mime := strings.TrimSpace(e.ReqContentType)
		if mime == "" {
			mime = "text/plain"
		}
		postData = &harPostData{
			MimeType: mime,
			Text:     safeReqBody,
		}
	}

	respMime := strings.TrimSpace(e.RespContentType)
	if respMime == "" {
		respMime = "application/octet-stream"
	}
	respText := ""
	if !e.MetadataOnly && !e.RespBinary && e.RespBody != "" {
		respText = SanitizeBody(e.RespBody, e.RespContentType, includeSensitive)
	}

	statusText := strings.TrimSpace(e.StatusText)
	if e.StatusCode > 0 {
		prefix := strconv.Itoa(e.StatusCode)
		if strings.HasPrefix(statusText, prefix) {
			statusText = strings.TrimSpace(strings.TrimPrefix(statusText, prefix))
		}
	}
	if statusText == "" && e.StatusCode > 0 {
		statusText = http.StatusText(e.StatusCode)
	}

	redirectURL := ""
	if e.RespHeaders != nil {
		if loc := strings.TrimSpace(e.RespHeaders.Get("Location")); loc != "" {
			redirectURL = SanitizeURL(loc, includeSensitive)
		}
	}

	dnsMs := harOptionalTiming(e.Timing.DNSMs)
	tcpMs := harOptionalTiming(e.Timing.TCPMs)
	tlsMs := harOptionalTiming(e.Timing.TLSMs)
	waitMs := e.Timing.TTFBMs - (maxFloat0(e.Timing.DNSMs) + maxFloat0(e.Timing.TCPMs) + maxFloat0(e.Timing.TLSMs))
	if waitMs < 0 {
		waitMs = maxFloat0(e.Timing.TTFBMs)
	}
	recvMs := maxFloat0(e.Timing.DownloadMs)
	totalMs := maxFloat0(e.Timing.TotalMs)
	if totalMs == 0 {
		totalMs = maxFloat0(e.Timing.DNSMs) + maxFloat0(e.Timing.TCPMs) + maxFloat0(e.Timing.TLSMs) + waitMs + recvMs
	}

	commentParts := []string{}
	if e.Source != "" {
		commentParts = append(commentParts, "source="+e.Source)
	}
	if e.Error != "" {
		commentParts = append(commentParts, "error="+e.Error)
	}
	if e.MetadataOnly {
		commentParts = append(commentParts, "metadata_only=true")
	}

	return harEntry{
		StartedDateTime: started.UTC().Format(time.RFC3339Nano),
		Time:            totalMs,
		Request: harRequest{
			Method:      method,
			URL:         safeURL,
			HTTPVersion: proto,
			Cookies:     []harNameValue{},
			Headers:     reqHeaders,
			QueryString: queryItems,
			PostData:    postData,
			HeadersSize: -1,
			BodySize:    e.ReqBytes,
		},
		Response: harResponse{
			Status:      e.StatusCode,
			StatusText:  statusText,
			HTTPVersion: proto,
			Cookies:     []harNameValue{},
			Headers:     respHeaders,
			Content: harContent{
				Size:     e.RespBytes,
				MimeType: respMime,
				Text:     respText,
			},
			RedirectURL: redirectURL,
			HeadersSize: -1,
			BodySize:    e.RespBytes,
		},
		Cache: map[string]any{},
		Timings: harTimings{
			Blocked: -1,
			DNS:     dnsMs,
			Connect: tcpMs,
			Send:    0,
			Wait:    waitMs,
			Receive: recvMs,
			SSL:     tlsMs,
		},
		ServerIPAddress: extractRemoteHost(e.RemoteAddr),
		Comment:         strings.Join(commentParts, "; "),
	}
}

func buildHARHeaders(h http.Header, includeSensitive bool) []harNameValue {
	if len(h) == 0 {
		return []harNameValue{}
	}
	keys := sortedHeaderKeys(h)
	out := make([]harNameValue, 0, len(keys))
	for _, k := range keys {
		for _, v := range h[k] {
			val := v
			if !includeSensitive {
				val = MaskHeaderValue(k, val)
			}
			out = append(out, harNameValue{Name: k, Value: val})
		}
	}
	return out
}

func buildHARQueryString(safeURL string) []harNameValue {
	u, err := url.Parse(safeURL)
	if err != nil || u.RawQuery == "" {
		return []harNameValue{}
	}
	q := u.Query()
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]harNameValue, 0, len(keys))
	for _, k := range keys {
		for _, v := range q[k] {
			out = append(out, harNameValue{Name: k, Value: v})
		}
	}
	return out
}

func extractRemoteHost(remoteAddr string) string {
	s := strings.TrimSpace(remoteAddr)
	if s == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		return host
	}
	return s
}

func harOptionalTiming(ms float64) float64 {
	if ms <= 0 {
		return -1
	}
	return ms
}

func maxFloat0(v float64) float64 {
	if v < 0 {
		return 0
	}
	return v
}

// FormatHeadersText 将 http.Header 格式化为逐行 "Name: Value" 文本，便于「编辑并重放」面板编辑
func FormatHeadersText(h http.Header, includeSensitive bool) string {
	if len(h) == 0 {
		return ""
	}
	var b strings.Builder
	for _, k := range sortedHeaderKeys(h) {
		lk := strings.ToLower(k)
		switch lk {
		case "host", "content-length", "transfer-encoding", "connection", "proxy-connection", "keep-alive", "upgrade":
			continue
		}
		for _, v := range h[k] {
			val := v
			if !includeSensitive {
				val = MaskHeaderValue(k, val)
			}
			b.WriteString(k)
			b.WriteString(": ")
			b.WriteString(val)
			b.WriteByte('\n')
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// ParseHeadersText 解析逐行 "Name: Value" 文本为 http.Header（自动跳过空行与无冒号无效行）
func ParseHeadersText(raw string) http.Header {
	out := make(http.Header)
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		idx := strings.IndexByte(trimmed, ':')
		if idx <= 0 {
			continue
		}
		name := strings.TrimSpace(trimmed[:idx])
		val := strings.TrimSpace(trimmed[idx+1:])
		if name == "" {
			continue
		}
		out.Add(name, val)
	}
	return out
}

// ReplayModified 允许修改 Method / URL / Headers / Body 后沿用原代理策略经 devnet 捕获通道重放，并返回新条目 ID
func ReplayModified(ctx context.Context, orig Entry, req ModifiedReplayRequest) (uint64, error) {
	targetURL := strings.TrimSpace(req.URL)
	if targetURL == "" {
		targetURL = strings.TrimSpace(orig.URL)
	}
	if targetURL == "" {
		return 0, fmt.Errorf("replay URL cannot be empty")
	}
	parsedURL, err := url.Parse(targetURL)
	if err != nil || parsedURL.Host == "" || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return 0, fmt.Errorf("invalid replay URL: %s", SanitizeURL(targetURL, false))
	}

	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = strings.ToUpper(strings.TrimSpace(orig.Method))
	}
	if method == "" {
		method = http.MethodGet
	}

	if ctx == nil {
		ctx = context.Background()
	}

	policy := strings.TrimSpace(orig.ProxyPolicy)
	proxyURL := strings.TrimSpace(orig.ProxyURL)
	if policy == "" {
		if proxyURL != "" {
			policy = ProxyPolicyCustom
		} else {
			policy = ProxyPolicyEnv
		}
	}

	baseTr, err := buildReplayTransport(policy, proxyURL)
	if err != nil {
		return 0, err
	}
	defer baseTr.CloseIdleConnections()

	client := &http.Client{
		Timeout: 30 * time.Second,
		Transport: WrapTransport(SourceReplay, baseTr, CaptureOptions{
			ProxyPolicy: policy,
			ProxyURL:    proxyURL,
		}),
	}

	var body io.Reader
	if req.HasBody || req.Body != "" {
		body = strings.NewReader(req.Body)
	}

	slot := &captureIDSlot{}
	reqCtx := context.WithValue(ctx, captureIDKey{}, slot)
	httpReq, err := http.NewRequestWithContext(reqCtx, method, targetURL, body)
	if err != nil {
		return 0, err
	}

	headers := req.Headers
	if headers == nil {
		headers = orig.ReqHeaders
	}
	for k, vals := range headers {
		lk := strings.ToLower(strings.TrimSpace(k))
		switch lk {
		case "", "host", "content-length", "transfer-encoding", "connection", "proxy-connection", "keep-alive", "upgrade":
			continue
		}
		for _, v := range vals {
			httpReq.Header.Add(k, v)
		}
	}

	resp, err := client.Do(httpReq)
	var bodyErr error
	if resp != nil && resp.Body != nil {
		_, copyErr := io.CopyN(io.Discard, resp.Body, DefaultMaxBodyBytes*2)
		closeErr := resp.Body.Close()
		if copyErr != nil && !errors.Is(copyErr, io.EOF) {
			bodyErr = copyErr
		} else if closeErr != nil {
			bodyErr = closeErr
		}
	}
	newID := slot.id.Load()
	if err != nil {
		return newID, err
	}
	if bodyErr != nil {
		return newID, bodyErr
	}
	return newID, nil
}
