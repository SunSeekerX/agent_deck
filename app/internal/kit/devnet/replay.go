//go:build !mygo_noinspector

package devnet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

// Replay 重新发起一条已捕获的 HTTP 请求（保留原代理路径与完整请求体），并通过请求专属上下文槽精准返回新条目 ID
func Replay(ctx context.Context, orig Entry) (uint64, error) {
	if strings.TrimSpace(orig.URL) == "" {
		return 0, fmt.Errorf("无法重放空 URL 请求")
	}
	hasBody := orig.ReqHasBody || orig.ReqBytes > 0
	if orig.MetadataOnly && hasBody {
		return 0, fmt.Errorf("当前记录为仅元数据模式，未缓存请求正文，无法重放")
	}
	if orig.ReqBinary {
		return 0, fmt.Errorf("二进制请求体未完整缓存，暂不支持重放")
	}
	if orig.ReqTruncated {
		return 0, fmt.Errorf("请求体超过 64KB 已被截断，为防发送残缺报文已中止重放")
	}
	if hasBody {
		if !orig.ReqBodyComplete || orig.ReqBytes > int64(len(orig.ReqBody)) {
			return 0, fmt.Errorf("请求正文包含非 UTF-8 字节或尚未完整捕获，为防发送残缺或被改写内容已中止重放")
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	method := strings.TrimSpace(orig.Method)
	if method == "" {
		method = http.MethodGet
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
	if hasBody {
		body = strings.NewReader(orig.ReqBody)
	}
	slot := &captureIDSlot{}
	reqCtx := context.WithValue(ctx, captureIDKey{}, slot)
	req, err := http.NewRequestWithContext(reqCtx, method, orig.URL, body)
	if err != nil {
		return 0, err
	}
	for k, vals := range orig.ReqHeaders {
		lk := strings.ToLower(k)
		switch lk {
		case "host", "content-length", "transfer-encoding", "connection", "proxy-connection", "keep-alive", "upgrade":
			continue
		}
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}

	resp, err := client.Do(req)
	var bodyErr error
	if resp != nil && resp.Body != nil {
		// 仅消费前 128KB 即可触发预览捕获并关闭，防止超大下载阻塞重放协程；同步透传非 EOF 读取/关闭错误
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

func buildReplayTransport(policy, proxyURL string) (*http.Transport, error) {
	dialer := &net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 25 * time.Second,
	}

	switch strings.ToLower(strings.TrimSpace(policy)) {
	case ProxyPolicyDirect:
		tr.Proxy = nil
		return tr, nil
	case ProxyPolicyCustom:
		p := strings.TrimSpace(proxyURL)
		if p == "" {
			return nil, fmt.Errorf("重放代理配置缺失")
		}
		u, err := url.Parse(p)
		if err != nil || u.Host == "" {
			return nil, fmt.Errorf("解析重放代理地址失败: %s", SanitizeURL(p, false))
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https":
			tr.Proxy = http.ProxyURL(u)
		case "socks5", "socks5h":
			var auth *proxy.Auth
			if u.User != nil {
				pwd, _ := u.User.Password()
				auth = &proxy.Auth{
					User:     u.User.Username(),
					Password: pwd,
				}
			}
			socksDialer, serr := proxy.SOCKS5("tcp", u.Host, auth, dialer)
			if serr != nil {
				return nil, fmt.Errorf("初始化 SOCKS5 重放代理失败: %w", serr)
			}
			tr.Proxy = nil
			if cd, ok := socksDialer.(proxy.ContextDialer); ok {
				tr.DialContext = cd.DialContext
			} else {
				tr.DialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
					return socksDialer.Dial(network, addr)
				}
			}
		default:
			return nil, fmt.Errorf("不支持的重放代理协议: %s", u.Scheme)
		}
		return tr, nil
	default:
		tr.Proxy = http.ProxyFromEnvironment
		return tr, nil
	}
}
