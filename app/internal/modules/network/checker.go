package netcheck

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/kit/devnet"
	"agent_deck/internal/kit/i18n"
)

var (
	embeddedProxyCredRe = regexp.MustCompile(`(?i)\b((?:https?|socks5h?)://)([^/\s"'<>@]+)@`)
	snapshotURLInTextRe = regexp.MustCompile(`(?i)\b(?:https?|socks5h?|wss?)://[^\s"'<>` + "`" + `\)]+`)
)

func redactEmbeddedCreds(s string) string {
	return embeddedProxyCredRe.ReplaceAllString(s, `$1`)
}

// RedactEmbeddedCredentials 剥离文本中任意内嵌代理/URL 认证凭据（user:pass@），防止泄露至界面、日志与快照
func RedactEmbeddedCredentials(s string) string {
	return redactEmbeddedCreds(s)
}

func redactQueryValues(rawQuery string) string {
	parts := strings.Split(rawQuery, "&")
	for i, part := range parts {
		if part == "" {
			continue
		}
		if eq := strings.IndexByte(part, '='); eq >= 0 {
			k := part[:eq]
			if part[eq+1:] != "" {
				parts[i] = k + "=***"
			}
		} else {
			parts[i] = "***"
		}
	}
	return strings.Join(parts, "&")
}

// RedactURLForSnapshot 清理持久化快照中的 URL 内嵌凭据（user:pass@）、#fragment 与全部查询参数值（token/key/sig 等）。
func RedactURLForSnapshot(raw string) string {
	if raw == "" {
		return ""
	}
	out := redactEmbeddedCreds(raw)
	if hash := strings.IndexByte(out, '#'); hash >= 0 {
		out = out[:hash]
	}
	if qIdx := strings.IndexByte(out, '?'); qIdx >= 0 {
		base, rawQ := out[:qIdx], out[qIdx+1:]
		if rawQ == "" {
			return base
		}
		return base + "?" + redactQueryValues(rawQ)
	}
	return out
}

// RedactTextForSnapshot 脱敏持久化错误详情或参数文本中的内嵌凭据、URL 查询令牌及锚点片段。
func RedactTextForSnapshot(s string) string {
	if s == "" {
		return ""
	}
	out := redactEmbeddedCreds(s)
	if strings.Contains(out, "://") {
		out = snapshotURLInTextRe.ReplaceAllStringFunc(out, func(m string) string {
			// 剥离尾部紧邻的句末标点后再还原，避免把错误句尾冒号/逗号吞入查询值
			trimmed := strings.TrimRight(m, ".,;:")
			suffix := m[len(trimmed):]
			return RedactURLForSnapshot(trimmed) + suffix
		})
	}
	return out
}

// SanitizeProbeResult 对单条探测结果执行全字段脱敏（兼容旧格式快照加载与新快照持久化）
func SanitizeProbeResult(r ProbeResult) ProbeResult {
	r = normalizeLegacyProxyError(r)
	r.Target.URL = RedactURLForSnapshot(r.Target.URL)
	r.ViaProxy = RedactProxyURL(r.ViaProxy)
	r.ErrorKind = RedactTextForSnapshot(r.ErrorKind)
	r.ErrorDetail = RedactTextForSnapshot(r.ErrorDetail)
	r.ErrorCause = RedactTextForSnapshot(r.ErrorCause)
	r.StatusLabel = RedactTextForSnapshot(r.StatusLabel)
	if len(r.ErrorDetailArgs) > 0 {
		cleanArgs := make(map[string]string, len(r.ErrorDetailArgs))
		for k, v := range r.ErrorDetailArgs {
			if strings.Contains(strings.ToLower(k), "proxy") {
				cleanArgs[k] = RedactProxyURL(v)
			} else {
				cleanArgs[k] = RedactTextForSnapshot(v)
			}
		}
		r.ErrorDetailArgs = cleanArgs
	}
	return r
}

const (
	defaultProbeTimeout     = 5 * time.Second
	defaultProbeConcurrency = 12
	defaultUserAgent        = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) AgentDeck/1.0"
)

// ResolveEffectiveProxy 根据检测模式解析最终生效代理 URL 与来源描述
func ResolveEffectiveProxy(mode ProxyMode, customProxy string) (proxyURL, source string, err error) {
	proxyURL, source, _, _, err = ResolveEffectiveProxyWithBypass(mode, customProxy)
	return proxyURL, source, err
}

// BuildHTTPClient 构建支持直连、HTTP/HTTPS 代理及 SOCKS5 代理的轻量诊断客户端（自动遵守 NO_PROXY 与 Windows 系统代理例外）
func BuildHTTPClient(proxyURL string, timeout time.Duration) (*http.Client, error) {
	noProxy, sysOverride := detectDefaultBypassRules(proxyURL)
	return BuildHTTPClientWithBypass(proxyURL, noProxy, sysOverride, timeout)
}

// BuildHTTPClientWithBypass 构建带显式 NO_PROXY / Windows ProxyOverride 例外规则的轻量诊断客户端
func BuildHTTPClientWithBypass(proxyURL, noProxy, sysOverride string, timeout time.Duration) (*http.Client, error) {
	if timeout <= 0 {
		timeout = defaultProbeTimeout
	}
	dialer := &net.Dialer{
		Timeout:   timeout,
		KeepAlive: 0,
	}
	tr := &http.Transport{
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext:           dialer.DialContext,
	}

	if err := applyProxyToTransport(tr, dialer, proxyURL, noProxy, sysOverride); err != nil {
		return nil, err
	}

	rawProxy := strings.TrimSpace(proxyURL)
	capOpts := devnet.CaptureOptions{ProxyPolicy: devnet.ProxyPolicyDirect}
	if rawProxy != "" {
		capOpts = devnet.CaptureOptions{
			ProxyPolicy:  devnet.ProxyPolicyCustom,
			ProxyURL:     rawProxy,
			ResolveProxy: buildDevNetProxyResolver(rawProxy, noProxy, sysOverride),
		}
	}
	return &http.Client{
		Transport: devnet.WrapTransport(devnet.SourceNetCheck, tr, capOpts),
		Timeout:   timeout,
		// 仅检测目标入口本身是否可达，不自动跨多跳转消耗额外时间
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

// PendingResults 将一组探测目标预置为待测/探测中占位结果，用于首帧立即可见与流式原地更新
func PendingResults(targets []ProbeTarget, status ProbeStatus) []ProbeResult {
	if status != StatusPending && status != StatusRunning {
		status = StatusRunning
	}
	out := make([]ProbeResult, len(targets))
	for i, t := range targets {
		out[i] = ProbeResult{
			Target: t,
			Status: status,
		}
	}
	return out
}

// RunCheck 并发执行一组网络探测目标（自动按 URL 去重避免重复请求），返回带分段耗时与中文诊断建议的完整报告
func RunCheck(ctx context.Context, targets []ProbeTarget, opts Options, onProgress func(ProgressEvent)) CheckReport {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Timeout <= 0 {
		opts.Timeout = defaultProbeTimeout
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = defaultProbeConcurrency
	}
	if opts.Mode == "" {
		opts.Mode = ProxyAuto
	}

	started := time.Now()
	report := CheckReport{
		Mode:      opts.Mode,
		StartedAt: started,
		Results:   make([]ProbeResult, len(targets)),
	}

	proxyURL, proxySrc, noProxy, sysOverride, perr := opts.AutoProxy.resolve(opts.Mode, opts.CustomProxy)
	safeProxy := RedactProxyURL(proxyURL)
	report.EffectiveProxy = safeProxy
	report.ProxySource = proxySrc

	if perr != nil {
		for i, t := range targets {
			res := ProbeResult{
				Target:    t,
				Status:    StatusFail,
				Reachable: false,
				ErrorCode: "proxy_config",
				ErrorKind: i18n.T("t_net_err_proxy_config"),
				CheckedAt: time.Now(),
			}
			AttachLocalizedError(&res, perr)
			report.Results[i] = res
		}
		report.FinishedAt = time.Now()
		report.ElapsedMs = time.Since(started).Milliseconds()
		report.Summary = BuildSummary(report.Results, safeProxy, proxySrc)
		return report
	}

	client, cerr := BuildHTTPClientWithBypass(proxyURL, noProxy, sysOverride, opts.Timeout)
	if cerr != nil {
		for i, t := range targets {
			res := ProbeResult{
				Target:    t,
				Status:    StatusFail,
				Reachable: false,
				ErrorCode: "proxy_init",
				ErrorKind: i18n.T("t_net_err_proxy_init"),
				ViaProxy:  safeProxy,
				CheckedAt: time.Now(),
			}
			AttachLocalizedError(&res, cerr)
			report.Results[i] = res
		}
		report.FinishedAt = time.Now()
		report.ElapsedMs = time.Since(started).Milliseconds()
		report.Summary = BuildSummary(report.Results, safeProxy, proxySrc)
		return report
	}
	defer client.CloseIdleConnections()

	// 可选并行探测国内外出口 IP（带严格 2.5s 超时，不阻塞主列表；就绪后即刻流式回传 UI）
	var exitWG sync.WaitGroup
	var exitIP ExitIPInfo
	if opts.IncludeExitIP {
		exitWG.Add(1)
		go func() {
			defer exitWG.Done()
			info := probeExitIPInfo(ctx, client)
			exitIP = info
			if onProgress != nil && (info.DomesticIP != "" || info.GlobalIP != "") {
				cp := info
				onProgress(ProgressEvent{Total: len(targets), ExitIP: &cp})
			}
		}()
	}

	// 按 URL 合并去重请求（如 workbuddy 与 codebuddy 共享同一官网），减少冗余外网连接
	type urlJob struct {
		url     string
		sample  ProbeTarget
		indices []int
	}
	jobByURL := map[string]*urlJob{}
	jobs := make([]*urlJob, 0, len(targets))
	for i, t := range targets {
		key := strings.TrimRight(strings.TrimSpace(t.URL), "/")
		if existing, ok := jobByURL[key]; ok {
			existing.indices = append(existing.indices, i)
			continue
		}
		j := &urlJob{url: t.URL, sample: t, indices: []int{i}}
		jobByURL[key] = j
		jobs = append(jobs, j)
	}

	workerCount := opts.Concurrency
	if workerCount > len(jobs) && len(jobs) > 0 {
		workerCount = len(jobs)
	}

	jobCh := make(chan *urlJob, len(jobs))
	for _, j := range jobs {
		jobCh <- j
	}
	close(jobCh)

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		doneCnt  int
		totalCnt = len(targets)
	)
	for w := 0; w < workerCount; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobCh {
				res := ProbeOne(ctx, client, job.sample, proxyURL, opts.Timeout)
				mu.Lock()
				for _, idx := range job.indices {
					item := res
					item.Target = targets[idx]
					report.Results[idx] = item
					doneCnt++
					curDone := doneCnt
					mu.Unlock()
					if onProgress != nil {
						onProgress(ProgressEvent{Done: curDone, Total: totalCnt, Latest: item})
					}
					mu.Lock()
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	exitWG.Wait()

	report.ExitIP = exitIP
	report.FinishedAt = time.Now()
	report.ElapsedMs = time.Since(started).Milliseconds()
	if safeProxy != "" && len(report.Results) > 0 {
		anyViaProxy := false
		for _, r := range report.Results {
			if strings.TrimSpace(r.ViaProxy) != "" {
				anyViaProxy = true
				break
			}
		}
		if !anyViaProxy {
			report.EffectiveProxy = ""
			report.ProxySource = "direct"
		}
	}
	report.Summary = BuildSummary(report.Results, report.EffectiveProxy, report.ProxySource)
	return report
}

// ProbeOne 对单个目标执行 DNS / TCP / TLS / HTTP 首字节全链路探测
func ProbeOne(ctx context.Context, client *http.Client, target ProbeTarget, viaProxy string, timeout time.Duration) ProbeResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = defaultProbeTimeout
	}
	method := http.MethodHead
	if target.PreferGET {
		method = http.MethodGet
	}

	res, isReset := doSingleHTTPProbe(ctx, client, target, method, viaProxy, timeout)
	// 部分站点或 API 端点不支持 HEAD（返回 405/501 或直接断开），轻量回退 GET 重试一次
	if method == http.MethodHead && (res.StatusCode == http.StatusMethodNotAllowed || res.StatusCode == http.StatusNotImplemented || (res.Status == StatusFail && isReset)) {
		if ctx.Err() == nil {
			res, _ = doSingleHTTPProbe(ctx, client, target, http.MethodGet, viaProxy, timeout)
		}
	}
	return res
}

func doSingleHTTPProbe(parent context.Context, client *http.Client, target ProbeTarget, method, viaProxy string, timeout time.Duration) (ProbeResult, bool) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	var (
		dnsStart, connStart, tlsStart time.Time
		dnsDur, tcpDur, tlsDur        time.Duration
		ttfbDur                       time.Duration
		resolvedIP                    string
		reqStart                      = time.Now()
	)

	trace := &httptrace.ClientTrace{
		DNSStart: func(_ httptrace.DNSStartInfo) {
			dnsStart = time.Now()
		},
		DNSDone: func(info httptrace.DNSDoneInfo) {
			if !dnsStart.IsZero() {
				dnsDur = time.Since(dnsStart)
			}
			if len(info.Addrs) > 0 {
				resolvedIP = info.Addrs[0].IP.String()
			}
		},
		ConnectStart: func(_, _ string) {
			connStart = time.Now()
		},
		ConnectDone: func(_, addr string, err error) {
			if !connStart.IsZero() {
				tcpDur = time.Since(connStart)
			}
			if err == nil && resolvedIP == "" {
				if host, _, splitErr := net.SplitHostPort(addr); splitErr == nil {
					resolvedIP = host
				}
			}
		},
		TLSHandshakeStart: func() {
			tlsStart = time.Now()
		},
		TLSHandshakeDone: func(_ tls.ConnectionState, _ error) {
			if !tlsStart.IsZero() {
				tlsDur = time.Since(tlsStart)
			}
		},
		GotFirstResponseByte: func() {
			ttfbDur = time.Since(reqStart)
		},
	}

	safeViaProxy := RedactProxyURL(viaProxy)
	tracedCtx, routeTracker := withProxyRouteTracker(httptrace.WithClientTrace(ctx, trace))
	req, err := http.NewRequestWithContext(tracedCtx, method, target.URL, nil)
	if err != nil {
		return ProbeResult{
			Target:      target,
			Status:      StatusFail,
			Reachable:   false,
			ErrorCode:   "invalid_request",
			ErrorKind:   i18n.T("t_net_err_invalid_request"),
			ErrorDetail: redactEmbeddedCreds(err.Error()),
			ViaProxy:    "",
			CheckedAt:   time.Now(),
		}, false
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	req.Header.Set("Accept", "*/*")

	resp, err := client.Do(req)
	actualViaProxy := routeTracker.route(safeViaProxy)
	totalMs := time.Since(reqStart).Milliseconds()
	if totalMs <= 0 {
		totalMs = 1
	}

	res := ProbeResult{
		Target:     target,
		DNSms:      dnsDur.Milliseconds(),
		TCPms:      tcpDur.Milliseconds(),
		TLSms:      tlsDur.Milliseconds(),
		TTFBms:     ttfbDur.Milliseconds(),
		TotalMs:    totalMs,
		ResolvedIP: resolvedIP,
		ViaProxy:   actualViaProxy,
		CheckedAt:  time.Now(),
	}

	if err != nil {
		code, kind, detail, isReset := classifyNetworkError(err, actualViaProxy)
		res.Status = StatusFail
		res.Reachable = false
		res.ErrorCode = code
		res.ErrorKind = kind
		res.ErrorDetail = detail
		res.StatusLabel = kind
		return res, isReset
	}
	defer resp.Body.Close()
	_, _ = io.CopyN(io.Discard, resp.Body, 2048)

	res.StatusCode = resp.StatusCode
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 400:
		res.Status = StatusOK
		res.Reachable = true
		res.StatusLabel = i18n.Tf("t_net_status_reachable", i18n.Args{"code": resp.StatusCode})
	case resp.StatusCode == http.StatusUnauthorized:
		res.Status = StatusAuthOK
		res.Reachable = true
		res.StatusLabel = i18n.T("t_net_status_auth_401")
	case resp.StatusCode == http.StatusForbidden:
		res.Status = StatusAuthOK
		res.Reachable = true
		res.StatusLabel = i18n.T("t_net_status_auth_403")
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusBadRequest:
		res.Status = StatusAuthOK
		res.Reachable = true
		res.StatusLabel = i18n.Tf("t_net_status_link_reachable", i18n.Args{"code": resp.StatusCode})
	case resp.StatusCode == http.StatusTooManyRequests:
		res.Status = StatusWarn
		res.Reachable = true
		res.ErrorCode = "http_error"
		res.StatusLabel = i18n.T("t_net_status_rate_limit_429")
	default:
		res.Status = StatusWarn
		res.Reachable = true
		res.ErrorCode = "http_error"
		res.StatusLabel = i18n.Tf("t_net_status_server_error", i18n.Args{"code": resp.StatusCode})
	}
	return res, false
}

func classifyNetworkError(err error, viaProxy string) (code, kind, detail string, isReset bool) {
	if err == nil {
		return "", "", "", false
	}
	if errors.Is(err, context.Canceled) {
		return "canceled", i18n.T("t_net_err_canceled"), i18n.T("t_net_err_canceled_detail"), false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout", i18n.T("t_net_err_timeout"), i18n.T("t_net_err_timeout_detail"), false
	}
	msg := redactEmbeddedCreds(err.Error())
	low := strings.ToLower(msg)

	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout", i18n.T("t_net_err_timeout"), i18n.T("t_net_err_timeout_net_detail"), false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) || strings.Contains(low, "no such host") {
		return "dns", i18n.T("t_net_err_dns"), msg, false
	}
	safeVia := RedactProxyURL(viaProxy)
	if safeVia != "" && (strings.Contains(low, "proxyconnect") || strings.Contains(low, "socks") || strings.Contains(low, "connectex")) && strings.Contains(low, extractHostPort(safeVia)) {
		return "proxy", i18n.T("t_net_err_proxy_unreachable"), i18n.Tf("t_net_err_proxy_unreachable_detail", i18n.Args{"proxy": safeVia}), false
	}
	if strings.Contains(low, "tls") || strings.Contains(low, "x509") || strings.Contains(low, "certificate") || strings.Contains(low, "handshake") || strings.Contains(low, "eof") {
		return "tls", i18n.T("t_net_err_tls"), i18n.T("t_net_err_tls_detail"), false
	}
	if strings.Contains(low, "connection refused") || strings.Contains(low, "actively refused") {
		return "conn_refused", i18n.T("t_net_err_conn_refused"), msg, false
	}
	if strings.Contains(low, "reset by peer") || strings.Contains(low, "forcibly closed") {
		return "conn_reset", i18n.T("t_net_err_conn_reset"), i18n.T("t_net_err_conn_reset_detail"), true
	}
	return "unknown", i18n.T("t_net_err_unreachable"), msg, false
}

func extractHostPort(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

func probeExitIPInfo(parent context.Context, client *http.Client) ExitIPInfo {
	var info ExitIPInfo
	ctx, cancel := context.WithTimeout(parent, 2500*time.Millisecond)
	defer cancel()

	var wg sync.WaitGroup
	var mu sync.Mutex

	// 1. Cloudflare trace 获取国际出口 IP 与国家代码/边缘机房（极轻纯文本，几百字节）
	wg.Add(1)
	go func() {
		defer wg.Done()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.cloudflare.com/cdn-cgi/trace", nil)
		if err != nil {
			return
		}
		req.Header.Set("User-Agent", defaultUserAgent)
		resp, err := client.Do(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		var ip, loc, colo string
		for _, line := range strings.Split(string(raw), "\n") {
			k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
			if !ok {
				continue
			}
			switch k {
			case "ip":
				ip = v
			case "loc":
				loc = v
			case "colo":
				colo = v
			}
		}
		if ip != "" {
			mu.Lock()
			info.GlobalIP = ip
			info.GlobalLoc = loc
			info.GlobalColo = colo
			mu.Unlock()
		}
	}()

	// 2. 国内直连轻量出口 IP 探测（独立直连客户端，严格 2s 超时）
	wg.Add(1)
	go func() {
		defer wg.Done()
		directClient, err := BuildHTTPClient("", 2*time.Second)
		if err != nil {
			return
		}
		defer directClient.CloseIdleConnections()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://myip.ipip.net/s", nil)
		if err != nil {
			return
		}
		req.Header.Set("User-Agent", "curl/8.0")
		resp, err := directClient.Do(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		ipStr := strings.TrimSpace(string(raw))
		if net.ParseIP(ipStr) != nil {
			mu.Lock()
			info.DomesticIP = ipStr
			mu.Unlock()
		}
	}()

	wg.Wait()
	return info
}

// BuildSummary 按分类汇总连通率、平均延迟并自动生成人类可读的中文诊断结论与建议
func BuildSummary(results []ProbeResult, effectiveProxy, proxySource string) CheckSummary {
	sum := CheckSummary{
		ByCategory: map[Category]CategorySummary{},
	}

	type acc struct {
		total, ok, fail, pending int
		msSum                    int64
	}
	byCat := map[Category]*acc{}
	var totalMs int64

	for _, r := range results {
		sum.Total++
		a := byCat[r.Target.Category]
		if a == nil {
			a = &acc{}
			byCat[r.Target.Category] = a
		}
		a.total++
		if r.Status == StatusPending || r.Status == StatusRunning {
			sum.Pending++
			a.pending++
		} else if r.Reachable {
			sum.Reachable++
			a.ok++
			a.msSum += r.TotalMs
			totalMs += r.TotalMs
		} else {
			sum.Failed++
			a.fail++
		}
	}

	if sum.Reachable > 0 {
		sum.AvgMs = totalMs / int64(sum.Reachable)
	}
	for cat, a := range byCat {
		avg := int64(0)
		if a.ok > 0 {
			avg = a.msSum / int64(a.ok)
		}
		sum.ByCategory[cat] = CategorySummary{
			Category:  cat,
			Label:     CategoryLabel(cat),
			Total:     a.total,
			Reachable: a.ok,
			Failed:    a.fail,
			Pending:   a.pending,
			AvgMs:     avg,
		}
	}

	dom := sum.ByCategory[CatDomestic]
	glb := sum.ByCategory[CatGlobal]
	api := sum.ByCategory[CatAIAPI]
	sites := sum.ByCategory[CatAgentSite]

	safeProxy := RedactProxyURL(effectiveProxy)
	proxyDesc := i18n.T("t_net_summary_direct_desc")
	if safeProxy != "" {
		proxyDesc = i18n.Tf("t_net_summary_proxy_desc", i18n.Args{"proxy": safeProxy})
	}

	completed := sum.Reachable + sum.Failed
	switch {
	case sum.Total == 0:
		sum.Headline = i18n.T("t_net_summary_not_run_headline")
		sum.Advice = i18n.T("t_net_summary_not_run_advice")
	case sum.Pending > 0 && completed == 0:
		sum.Headline = i18n.Tf("t_net_summary_probing_headline", i18n.Args{
			"total":     sum.Total,
			"proxyDesc": proxyDesc,
		})
		sum.Advice = i18n.T("t_net_summary_probing_advice")
	case sum.Pending > 0:
		sum.Headline = i18n.Tf("t_net_summary_probing_progress_headline", i18n.Args{
			"reachable": sum.Reachable,
			"done":      completed,
			"total":     sum.Total,
			"proxyDesc": proxyDesc,
		})
		sum.Advice = i18n.T("t_net_summary_probing_advice")
	case dom.Total > 0 && dom.Reachable == 0 && glb.Reachable == 0:
		sum.Headline = i18n.T("t_net_summary_offline_headline")
		if safeProxy != "" {
			sum.Advice = i18n.Tf("t_net_summary_offline_proxy_advice", i18n.Args{"proxy": safeProxy})
		} else {
			sum.Advice = i18n.T("t_net_summary_offline_direct_advice")
		}
	case dom.Total > 0 && dom.Reachable > 0 && glb.Total > 0 && glb.Reachable == 0:
		sum.Headline = i18n.Tf("t_net_summary_domestic_only_headline", i18n.Args{"ms": dom.AvgMs})
		if safeProxy == "" {
			sum.Advice = i18n.T("t_net_summary_domestic_only_no_proxy_advice")
		} else {
			sum.Advice = i18n.Tf("t_net_summary_domestic_only_proxy_advice", i18n.Args{"proxy": safeProxy})
		}
	case sum.Failed == 0:
		sum.Headline = i18n.Tf("t_net_summary_all_ok_headline", i18n.Args{
			"reachable": sum.Reachable,
			"total":     sum.Total,
			"avgMs":     sum.AvgMs,
			"proxyDesc": proxyDesc,
		})
		sum.Advice = i18n.T("t_net_summary_all_ok_advice")
	default:
		parts := []string{}
		if dom.Total > 0 {
			parts = append(parts, i18n.Tf("t_net_summary_part_domestic", i18n.Args{"reachable": dom.Reachable, "total": dom.Total}))
		}
		if glb.Total > 0 {
			parts = append(parts, i18n.Tf("t_net_summary_part_global", i18n.Args{"reachable": glb.Reachable, "total": glb.Total}))
		}
		if api.Total > 0 {
			parts = append(parts, i18n.Tf("t_net_summary_part_ai_api", i18n.Args{"reachable": api.Reachable, "total": api.Total}))
		}
		if sites.Total > 0 {
			parts = append(parts, i18n.Tf("t_net_summary_part_agent_site", i18n.Args{"reachable": sites.Reachable, "total": sites.Total}))
		}
		sum.Headline = i18n.Tf("t_net_summary_partial_headline", i18n.Args{
			"parts":     strings.Join(parts, " · "),
			"proxyDesc": proxyDesc,
		})
		if glb.Failed > 0 || api.Failed > 0 {
			sum.Advice = i18n.T("t_net_summary_partial_global_advice")
		} else {
			sum.Advice = i18n.T("t_net_summary_partial_minor_advice")
		}
	}
	_ = proxySource
	return sum
}

// MaskIPPrivacy 在开启隐私打码时脱敏出口 IP
func MaskIPPrivacy(ip string) string {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return ""
	}
	if strings.Contains(ip, ".") {
		parts := strings.Split(ip, ".")
		if len(parts) == 4 {
			return parts[0] + "." + parts[1] + ".*.*"
		}
	}
	if len(ip) > 8 {
		return ip[:4] + "••••" + ip[len(ip)-4:]
	}
	return "••••"
}

// LocalizedResultErrorKind 按当前活跃语言返回探测失败的分类文案，支持切换语言后对历史缓存快照实时重译
func LocalizedResultErrorKind(r ProbeResult) string {
	r = normalizeLegacyProxyError(r)
	switch strings.TrimSpace(r.ErrorCode) {
	case "canceled":
		return i18n.T("t_net_err_canceled")
	case "timeout":
		return i18n.T("t_net_err_timeout")
	case "dns":
		return i18n.T("t_net_err_dns")
	case "proxy":
		return i18n.T("t_net_err_proxy_unreachable")
	case "proxy_config":
		return i18n.T("t_net_err_proxy_config")
	case "proxy_init":
		return i18n.T("t_net_err_proxy_init")
	case "invalid_request":
		return i18n.T("t_net_err_invalid_request")
	case "config":
		return i18n.T("t_net_err_invalid_request")
	case "tls":
		return i18n.T("t_net_err_tls")
	case "conn_refused":
		return i18n.T("t_net_err_conn_refused")
	case "conn_reset":
		return i18n.T("t_net_err_conn_reset")
	case "unknown":
		return i18n.T("t_net_err_unreachable")
	}
	// 兼容旧缓存快照中未写入 ErrorCode 的存量中文错误类别
	switch strings.TrimSpace(r.ErrorKind) {
	case "已取消":
		return i18n.T("t_net_err_canceled")
	case "连接超时":
		return i18n.T("t_net_err_timeout")
	case "DNS 解析失败":
		return i18n.T("t_net_err_dns")
	case "代理不可达":
		return i18n.T("t_net_err_proxy_unreachable")
	case "代理配置错误", "代理配置无效":
		return i18n.T("t_net_err_proxy_config")
	case "代理初始化失败":
		return i18n.T("t_net_err_proxy_init")
	case "请求构建失败":
		return i18n.T("t_net_err_invalid_request")
	case "TLS 握手失败":
		return i18n.T("t_net_err_tls")
	case "连接被拒绝":
		return i18n.T("t_net_err_conn_refused")
	case "连接被重置":
		return i18n.T("t_net_err_conn_reset")
	case "无法连接":
		return i18n.T("t_net_err_unreachable")
	}
	return RedactEmbeddedCredentials(r.ErrorKind)
}

// AttachLocalizedError 将结构化本地化错误元数据写入 ProbeResult，确保缓存快照切换语言后详情可实时重译且不泄露代理凭据
func AttachLocalizedError(res *ProbeResult, err error) {
	if res == nil || err == nil {
		return
	}
	res.ErrorDetail = RedactEmbeddedCredentials(i18n.FormatError(err))
	var le *i18n.LocalizedError
	if errors.As(err, &le) && le != nil {
		res.ErrorDetailKey = le.Code
		if len(le.Args) > 0 {
			res.ErrorDetailArgs = make(map[string]string, len(le.Args))
			for k, v := range le.Args {
				s := fmt.Sprint(v)
				if strings.Contains(strings.ToLower(k), "proxy") {
					res.ErrorDetailArgs[k] = RedactProxyURL(s)
				} else {
					res.ErrorDetailArgs[k] = RedactEmbeddedCredentials(s)
				}
			}
		}
		if le.Cause != nil {
			res.ErrorCause = RedactEmbeddedCredentials(le.Cause.Error())
		}
	}
}

// LocalizedResultErrorDetail 按当前活跃语言返回探测失败详情，避免切换语言后残留检测时的旧语种提示，并始终脱敏代理凭据
func LocalizedResultErrorDetail(r ProbeResult) string {
	r = normalizeLegacyProxyError(r)
	safeVia := RedactProxyURL(r.ViaProxy)
	safeDetail := RedactEmbeddedCredentials(r.ErrorDetail)
	safeCause := RedactEmbeddedCredentials(r.ErrorCause)
	if key := strings.TrimSpace(r.ErrorDetailKey); key != "" {
		var args i18n.Args
		if len(r.ErrorDetailArgs) > 0 {
			args = make(i18n.Args, len(r.ErrorDetailArgs))
			for k, v := range r.ErrorDetailArgs {
				if strings.Contains(strings.ToLower(k), "proxy") {
					args[k] = RedactProxyURL(v)
				} else {
					args[k] = RedactEmbeddedCredentials(v)
				}
			}
		}
		msg := RedactEmbeddedCredentials(i18n.Lookupf(key, safeDetail, args))
		if safeCause != "" && !strings.Contains(msg, safeCause) {
			msg += ": " + safeCause
		}
		return RedactEmbeddedCredentials(msg)
	}
	switch strings.TrimSpace(r.ErrorCode) {
	case "canceled":
		return i18n.T("t_net_err_canceled_detail")
	case "timeout":
		return i18n.T("t_net_err_timeout_detail")
	case "proxy":
		if strings.TrimSpace(safeVia) != "" {
			return i18n.Tf("t_net_err_proxy_unreachable_detail", i18n.Args{"proxy": safeVia})
		}
	case "proxy_config":
		return i18n.T("t_err_net_invalid_custom_proxy")
	case "proxy_init":
		if strings.TrimSpace(safeVia) != "" {
			u, err := url.Parse(safeVia)
			if err != nil || u.Host == "" {
				return i18n.Tf("t_err_net_proxy_parse_failed", i18n.Args{"proxy": safeVia})
			}
			scheme := strings.ToLower(u.Scheme)
			if scheme != "http" && scheme != "https" && scheme != "socks5" && scheme != "socks5h" {
				return i18n.Tf("t_err_net_unsupported_proxy_scheme", i18n.Args{"scheme": u.Scheme})
			}
		}
		if strings.Contains(strings.ToLower(safeDetail), "socks5") {
			return i18n.T("t_err_net_socks5_init_failed")
		}
	case "tls":
		return i18n.T("t_net_err_tls_detail")
	case "conn_reset":
		return i18n.T("t_net_err_conn_reset_detail")
	}
	return safeDetail
}

// LocalizedResultStatus 按当前活跃语言动态生成单条探测结果状态文案，切换语言后无需重跑探测即可实时更新
func LocalizedResultStatus(r ProbeResult) string {
	switch r.Status {
	case StatusRunning:
		return i18n.T("t_network_status_probing")
	case StatusPending:
		return i18n.T("t_network_tile_pending")
	}
	if r.Reachable {
		if r.StatusCode > 0 {
			switch {
			case r.StatusCode >= 200 && r.StatusCode < 400:
				return i18n.Tf("t_net_status_reachable", i18n.Args{"code": r.StatusCode})
			case r.StatusCode == http.StatusUnauthorized:
				return i18n.T("t_net_status_auth_401")
			case r.StatusCode == http.StatusForbidden:
				return i18n.T("t_net_status_auth_403")
			case r.StatusCode == http.StatusNotFound || r.StatusCode == http.StatusMethodNotAllowed || r.StatusCode == http.StatusBadRequest:
				return i18n.Tf("t_net_status_link_reachable", i18n.Args{"code": r.StatusCode})
			case r.StatusCode == http.StatusTooManyRequests:
				return i18n.T("t_net_status_rate_limit_429")
			default:
				return i18n.Tf("t_net_status_server_error", i18n.Args{"code": r.StatusCode})
			}
		}
		if strings.TrimSpace(r.StatusLabel) != "" {
			return RedactEmbeddedCredentials(r.StatusLabel)
		}
		return i18n.T("t_network_status_unknown")
	}
	if k := strings.TrimSpace(LocalizedResultErrorKind(r)); k != "" {
		return k
	}
	if strings.TrimSpace(r.StatusLabel) != "" {
		return RedactEmbeddedCredentials(r.StatusLabel)
	}
	return i18n.T("t_network_status_unknown")
}

// LocalizedSummary 按当前活跃语言重新生成报告结论、建议与分组统计，避免缓存快照滞留旧语言
func LocalizedSummary(r CheckReport) CheckSummary {
	if len(r.Results) > 0 || r.Summary.Total == 0 {
		return BuildSummary(r.Results, r.EffectiveProxy, r.ProxySource)
	}
	return r.Summary
}

// FormatReport 生成结构化本地化网络诊断报告文本
func FormatReport(r CheckReport) string {
	sum := LocalizedSummary(r)
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", i18n.T("t_net_report_title"))
	fmt.Fprintf(&b, "- %s: %s\n", i18n.T("t_net_report_conclusion"), sum.Headline)
	fmt.Fprintf(&b, "- %s: %s", i18n.T("t_net_report_proxy_mode"), r.Mode)
	if safeProxy := RedactProxyURL(r.EffectiveProxy); safeProxy != "" {
		fmt.Fprintf(&b, " (%s)", safeProxy)
	} else {
		fmt.Fprintf(&b, " (%s)", i18n.T("t_net_report_direct"))
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "- %s\n", i18n.Tf("t_net_report_elapsed_reachable", i18n.Args{
		"elapsedMs": r.ElapsedMs,
		"reachable": sum.Reachable,
		"total":     sum.Total,
	}))
	if r.ExitIP.DomesticIP != "" || r.ExitIP.GlobalIP != "" {
		fmt.Fprintf(&b, "- %s\n", i18n.Tf("t_net_report_exit_ip", i18n.Args{
			"domestic": emptyDash(r.ExitIP.DomesticIP),
			"global":   emptyDash(r.ExitIP.GlobalIP),
			"loc":      r.ExitIP.GlobalLoc,
			"colo":     r.ExitIP.GlobalColo,
		}))
	}

	for _, cat := range append(OrderedCategories(), CatCustom) {
		var rows []ProbeResult
		for _, item := range r.Results {
			if item.Target.Category == cat {
				rows = append(rows, item)
			}
		}
		if len(rows) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n## %s\n", CategoryLabel(cat))
		for _, item := range rows {
			mark := "OK"
			if item.Status == StatusPending || item.Status == StatusRunning {
				mark = "WAIT"
			} else if !item.Reachable {
				mark = "FAIL"
			}
			fmt.Fprintf(&b, "- [%s] %-22s %4dms  %-18s %s\n", mark, LocalizedTargetName(item.Target), item.TotalMs, LocalizedResultStatus(item), item.Target.URL)
		}
	}
	return b.String()
}

func emptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
