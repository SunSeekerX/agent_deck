package netcheck

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/sysnet"
)

type serviceAuditTransport func(*http.Request) (*http.Response, error)

func (f serviceAuditTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestServiceAuditDoesNotBorrowAnotherOrigin(t *testing.T) {
	var otherOriginCalls atomic.Int32
	client := &http.Client{Transport: serviceAuditTransport(func(req *http.Request) (*http.Response, error) {
		body := "OK"
		if req.URL.Host == "chatgpt.com" || req.URL.Host == "claude.ai" {
			otherOriginCalls.Add(1)
			body = "loc=CN\n"
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})}
	specs := defaultAIServiceSpecs()
	// 即便调用方误配跨域 trace，也不能拿它判断 API 的出口。
	specs[0].TraceURL = "https://chatgpt.com/cdn-cgi/trace"
	specs[1].TraceURL = "https://claude.ai/cdn-cgi/trace"
	rep := RunExitAudit(context.Background(), ExitAuditOptions{
		Mode: ProxyDirect, Timeout: time.Second, Client: client, DirectClient: client,
		AIServiceSpecs: specs,
		DNSCompareFunc: func(context.Context, string) []sysnet.DNSCompareResult { return nil },
		IPv6ProbeFunc:  func(context.Context) (bool, string) { return false, "" },
		AdaptersFunc:   func() ([]sysnet.LocalAdapterInfo, error) { return nil, nil },
	}, nil)
	if otherOriginCalls.Load() != 0 {
		t.Fatal("queried unrelated web origin")
	}
	for _, svc := range rep.AIServices {
		if svc.Status != "reachable" || svc.RegionCode != "" || svc.RegionStatus != "unverified" {
			t.Fatalf("borrowed another origin: %+v", svc)
		}
	}
}

func TestServiceRegionRequiresExplicitDenial(t *testing.T) {
	for _, tc := range []struct {
		code                     int
		body, connection, region string
	}{
		{401, `{"error":{"type":"authentication_error"}}`, "reachable", "unverified"},
		{404, "Not Found", "reachable", "unverified"},
		{200, "Countries and territories", "reachable", "unverified"},
		{403, "Access denied", "blocked", "unverified"},
		{403, `{"error":{"code":"unsupported_country_region_territory"}}`, "blocked", "blocked"},
		{400, "User location is not supported", "blocked", "blocked"},
		{429, "Too many requests", "rate_limited", "unverified"},
		{502, "Gateway error", "unreachable", "unverified"},
	} {
		if got := ClassifyAIServiceHTTPStatus(tc.code); got != tc.connection {
			t.Errorf("HTTP %d: %s", tc.code, got)
		}
		if got := classifyAIServiceRegion(tc.code, tc.body); got != tc.region {
			t.Errorf("region (%d %s): %s", tc.code, tc.body, got)
		}
	}
}

func TestServiceTraceRequiresSameOrigin(t *testing.T) {
	for _, tc := range []struct {
		probe, trace string
		allowed      bool
	}{
		{"https://api.example.com/v1", "https://api.example.com:443/cdn-cgi/trace", true},
		{"https://api.example.com", "https://example.com/cdn-cgi/trace", false},
		{"https://api.example.com", "http://api.example.com/cdn-cgi/trace", false},
		{"https://api.example.com", "https://api.example.com:8443/cdn-cgi/trace", false},
		{"https://api.example.com", "", false},
	} {
		if got := sameProbeOrigin(tc.probe, tc.trace); got != tc.allowed {
			t.Errorf("origin comparison (%q,%q) = %v", tc.probe, tc.trace, got)
		}
	}
}

func TestExitAuditOfflineClientDoesNotHitPublicEndpointsByDefault(t *testing.T) {
	t.Parallel()

	var (
		mu            sync.Mutex
		externalHosts []string
	)
	client := &http.Client{Transport: serviceAuditTransport(func(req *http.Request) (*http.Response, error) {
		h := strings.ToLower(req.URL.Hostname())
		if h != "127.0.0.1" && h != "localhost" && h != "api.openai.com" {
			mu.Lock()
			externalHosts = append(externalHosts, h)
			mu.Unlock()
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("OK")), Request: req}, nil
	})}

	_ = RunExitAudit(context.Background(), ExitAuditOptions{
		Mode:         ProxyDirect,
		Timeout:      time.Second,
		Client:       client,
		DirectClient: client,
		AIServiceSpecs: []AIServiceProbeSpec{
			{ID: "openai", Name: "OpenAI", ProbeURL: "https://api.openai.com/v1/models"},
		},
		DNSCompareFunc: func(context.Context, string) []sysnet.DNSCompareResult { return nil },
		IPv6ProbeFunc:  func(context.Context) (bool, string) { return false, "" },
		AdaptersFunc:   func() ([]sysnet.LocalAdapterInfo, error) { return nil, nil },
	}, nil)

	if len(externalHosts) != 0 {
		t.Fatalf("offline exit audit leaked requests to public endpoints (including cloudflare/ipip): %v", externalHosts)
	}
}

func TestExitAuditDetectsCNSendSplitAndConflict(t *testing.T) {
	t.Parallel()

	runCase := func(t *testing.T, cfBody, altIP, ytBody string, googleLoc string, wantStatus CNSendStatus, wantReason string, wantYT string, wantGoogle string) {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/cf-trace":
				_, _ = w.Write([]byte(cfBody))
			case "/alt-ip":
				_, _ = w.Write([]byte(altIP))
			case "/dom-ip":
				_, _ = w.Write([]byte("116.231.42.88"))
			case "/yt-premium":
				_, _ = w.Write([]byte(ytBody))
			case "/google":
				if googleLoc != "" {
					http.Redirect(w, r, googleLoc, http.StatusFound)
					return
				}
				_, _ = w.Write([]byte("<html>Google</html>"))
			case "/ipwhois/38.147.160.22":
				_, _ = w.Write([]byte(`{"success":true,"ip":"38.147.160.22","country":"United States","country_code":"US","city":"Los Angeles","connection":{"asn":174,"org":"Cogent","isp":"Cogent"}}`))
			case "/ipinfo/38.147.160.22":
				_, _ = w.Write([]byte(`{"ip":"38.147.160.22","city":"Los Angeles","country":"US","org":"AS174 Cogent"}`))
			case "/ipsb/38.147.160.22":
				_, _ = w.Write([]byte(`{"ip":"38.147.160.22","country":"United States","country_code":"US","asn":174,"asn_organization":"Cogent"}`))
			case "/rdap/38.147.160.22":
				_, _ = w.Write([]byte(`{"country":"US","name":"COGENT","handle":"NET-1","port43":"whois.arin.net"}`))
			default:
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"type":"auth"}}`))
			}
		}))
		defer srv.Close()

		rep := RunExitAudit(context.Background(), ExitAuditOptions{
			Mode:          ProxyDirect,
			Timeout:       3 * time.Second,
			Client:        srv.Client(),
			DirectClient:  srv.Client(),
			CFTraceURL:    srv.URL + "/cf-trace",
			DomesticIPURL: srv.URL + "/dom-ip",
			IPAuditEndpoints: IPAuditEndpoints{
				FallbackIPURL:     srv.URL + "/alt-ip",
				YouTubePremiumURL: srv.URL + "/yt-premium",
				GoogleCheckURL:    srv.URL + "/google",
				IPWhoisFmt:        srv.URL + "/ipwhois/%s",
				IPInfoFmt:         srv.URL + "/ipinfo/%s",
				IPSBFmt:           srv.URL + "/ipsb/%s",
				RDAPFmt:           srv.URL + "/rdap/%s",
			},
			AIServiceSpecs: []AIServiceProbeSpec{
				{ID: "openai", Name: "OpenAI", ProbeURL: srv.URL + "/ai"},
			},
			DNSCompareFunc: func(context.Context, string) []sysnet.DNSCompareResult { return nil },
			IPv6ProbeFunc:  func(context.Context) (bool, string) { return false, "" },
			AdaptersFunc:   func() ([]sysnet.LocalAdapterInfo, error) { return nil, nil },
		}, nil)

		if rep.CNSendStatus != wantStatus || rep.CNSendReasonCode != wantReason {
			t.Fatalf("got (%q, %q), want (%q, %q) [yt=%q g=%q split=%v same=%v]",
				rep.CNSendStatus, rep.CNSendReasonCode, wantStatus, wantReason,
				rep.YouTubeRegionCode, rep.GoogleRegionCode, rep.ExitSplit, rep.SameExitProven)
		}
		if rep.YouTubeRegionCode != wantYT || rep.GoogleRegionCode != wantGoogle {
			t.Fatalf("regions got (yt=%q, g=%q), want (yt=%q, g=%q)", rep.YouTubeRegionCode, rep.GoogleRegionCode, wantYT, wantGoogle)
		}
	}

	t.Run("matching_echoes_alone_stay_suspected", func(t *testing.T) {
		runCase(t, "ip=38.147.160.22\nloc=US\ncolo=LAX\n", "38.147.160.22",
			`ytcfg.set({"INNERTUBE_CONTEXT_GL":"CN"}); YouTube Premium is not available in your country.`,
			"", CNSendSuspected, "channel_google_cn_unproven_exit", "CN", "")
	})
	t.Run("clean_overseas_exit", func(t *testing.T) {
		runCase(t, "ip=38.147.160.22\nloc=US\ncolo=LAX\n", "38.147.160.22",
			`ytcfg.set({"INNERTUBE_CONTEXT_GL":"US"}); Get YouTube Premium`,
			"", CNSendClean, "channel_google_clean", "US", "")
	})
	t.Run("split_exit_blocks_false_sent_cn", func(t *testing.T) {
		runCase(t, "ip=38.147.160.22\nloc=US\ncolo=LAX\n", "116.231.42.88",
			`ytcfg.set({"INNERTUBE_CONTEXT_GL":"CN"}); YouTube Premium is not available in your country.`,
			"", CNSendUnverified, "split_exit_detected", "CN", "")
	})
	t.Run("google_cn_overrides_youtube_us_clean", func(t *testing.T) {
		runCase(t, "ip=38.147.160.22\nloc=US\ncolo=LAX\n", "38.147.160.22",
			`ytcfg.set({"INNERTUBE_CONTEXT_GL":"US"}); Get YouTube Premium`,
			"https://www.google.cn/", CNSendSuspected, "google_youtube_cn_conflict", "US", "CN")
	})
	t.Run("unknown_exit_ip_stays_unverified", func(t *testing.T) {
		runCase(t, "", "",
			`ytcfg.set({"INNERTUBE_CONTEXT_GL":"US"}); Get YouTube Premium`,
			"", CNSendUnverified, "exit_ip_unavailable", "US", "")
	})
	// P1-1: Cloudflare 失败、仅备用回显源成功时，绝不能把备用 IP 与自身比较出 DualMatched=true / SameExitProven=true
	t.Run("fallback_only_never_self_compares_as_dual_matched", func(t *testing.T) {
		runCase(t, "", "38.147.160.22",
			`ytcfg.set({"INNERTUBE_CONTEXT_GL":"CN"}); YouTube Premium is not available in your country.`,
			"", CNSendSuspected, "channel_google_cn_unproven_exit", "CN", "")
	})
}

// TestExitAuditAdapterFailureRouteSplitAndNestedCFEndpoint 覆盖 P1-2、P1-3、P3-18
func TestExitAuditAdapterFailureRouteSplitAndNestedCFEndpoint(t *testing.T) {
	t.Parallel()

	var (
		mu          sync.Mutex
		publicLeaks []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nested-cf":
			_, _ = w.Write([]byte("ip=38.147.160.22\nloc=US\ncolo=LAX\n"))
		case "/alt-ip":
			_, _ = w.Write([]byte("38.147.160.22"))
		case "/yt":
			_, _ = w.Write([]byte(`ytcfg.set({"INNERTUBE_CONTEXT_GL":"CN"}); YouTube Premium is not available in your country.`))
		case "/g":
			w.WriteHeader(http.StatusOK)
		case "/ipwhois/38.147.160.22":
			_, _ = w.Write([]byte(`{"success":true,"ip":"38.147.160.22","country":"United States","country_code":"US","city":"Los Angeles"}`))
		case "/rdap/38.147.160.22":
			_, _ = w.Write([]byte(`{"country":"US","name":"COGENT","port43":"whois.arin.net"}`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	guardClient := &http.Client{
		Transport: serviceAuditTransport(func(req *http.Request) (*http.Response, error) {
			h := strings.ToLower(req.URL.Hostname())
			if h != "127.0.0.1" && h != "localhost" {
				mu.Lock()
				publicLeaks = append(publicLeaks, h)
				mu.Unlock()
				return nil, errors.New("blocked public host in test: " + h)
			}
			return srv.Client().Transport.RoundTrip(req)
		}),
		Timeout: 2 * time.Second,
	}

	// 1. P1-3 + P3-18: 仅注入嵌套 IPAuditEndpoints.CFTraceURL（不传顶层 CFTraceURL），且网卡枚举失败 -> 0 公网泄漏，且 SameExitProven=false
	rep := RunExitAudit(context.Background(), ExitAuditOptions{
		Mode:         ProxyDirect,
		Timeout:      2 * time.Second,
		Client:       guardClient,
		DirectClient: guardClient,
		IPAuditEndpoints: IPAuditEndpoints{
			CFTraceURL:        srv.URL + "/nested-cf",
			FallbackIPURL:     srv.URL + "/alt-ip",
			YouTubePremiumURL: srv.URL + "/yt",
			GoogleCheckURL:    srv.URL + "/g",
			IPWhoisFmt:        srv.URL + "/ipwhois/%s",
			RDAPFmt:           srv.URL + "/rdap/%s",
		},
		AIServiceSpecs: []AIServiceProbeSpec{
			{ID: "openai", Name: "OpenAI", ProbeURL: srv.URL + "/ai"},
		},
		DNSCompareFunc: func(context.Context, string) []sysnet.DNSCompareResult { return nil },
		IPv6ProbeFunc:  func(context.Context) (bool, string) { return false, "" },
		AdaptersFunc:   func() ([]sysnet.LocalAdapterInfo, error) { return nil, errors.New("enum failed") },
	}, nil)

	if len(publicLeaks) != 0 {
		t.Fatalf("nested IPAuditEndpoints leaked public requests: %v", publicLeaks)
	}
	if rep.GlobalExit.IP != "38.147.160.22" {
		t.Fatalf("expected nested IPAuditEndpoints.CFTraceURL to populate GlobalExit.IP, got %+v", rep.GlobalExit)
	}
	if rep.SameExitProven || rep.CNSendStatus != CNSendSuspected {
		t.Fatalf("failed adapter enumeration must keep SameExitProven=false and suspected_cn: same=%v status=%s reason=%s",
			rep.SameExitProven, rep.CNSendStatus, rep.CNSendReasonCode)
	}

	// 2. P1-2: 远端公网代理 38.147.160.22:8080 下，YouTube 命中 NO_PROXY 走直连 -> 必检出 route_split_detected 而非 sent_cn
	mockTransport := serviceAuditTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Hostname() {
		case "cf.test":
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ip=38.147.160.22\nloc=US\ncolo=LAX\n")), Request: req}, nil
		case "alt.test":
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("38.147.160.22")), Request: req}, nil
		case "yt.test":
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"INNERTUBE_CONTEXT_GL":"CN"} YouTube Premium is not available in your country.`)), Request: req}, nil
		case "g.test":
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("<html>OK</html>")), Request: req}, nil
		case "ipwhois.test":
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"success":true,"ip":"38.147.160.22","country":"United States","country_code":"US"}`)), Request: req}, nil
		case "rdap.test":
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"country":"US","name":"COGENT","port43":"whois.arin.net"}`)), Request: req}, nil
		default:
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("OK")), Request: req}, nil
		}
	})
	splitClient := &http.Client{Transport: mockTransport, Timeout: 2 * time.Second}
	repSplit := RunExitAudit(context.Background(), ExitAuditOptions{
		Mode:         ProxyCustom,
		CustomProxy:  "http://38.147.160.22:8080",
		NoProxy:      "yt.test,g.test",
		Timeout:      2 * time.Second,
		Client:       splitClient,
		DirectClient: splitClient,
		IPAuditEndpoints: IPAuditEndpoints{
			CFTraceURL:        "https://cf.test/trace",
			FallbackIPURL:     "https://alt.test/ip",
			YouTubePremiumURL: "https://yt.test/premium",
			GoogleCheckURL:    "https://g.test/",
			IPWhoisFmt:        "https://ipwhois.test/%s",
			RDAPFmt:           "https://rdap.test/%s",
		},
		AIServiceSpecs: []AIServiceProbeSpec{
			{ID: "openai", Name: "OpenAI", ProbeURL: "https://ai.test/v1"},
		},
		DNSCompareFunc: func(context.Context, string) []sysnet.DNSCompareResult { return nil },
		IPv6ProbeFunc:  func(context.Context) (bool, string) { return false, "" },
		AdaptersFunc:   func() ([]sysnet.LocalAdapterInfo, error) { return nil, nil },
	}, nil)
	if repSplit.SameExitProven || !repSplit.ExitSplit || repSplit.CNSendStatus != CNSendUnverified || repSplit.CNSendReasonCode != "route_split_detected" {
		t.Fatalf("NO_PROXY bypass on YouTube/Google must detect route_split_detected: same=%v split=%v status=%s reason=%s",
			repSplit.SameExitProven, repSplit.ExitSplit, repSplit.CNSendStatus, repSplit.CNSendReasonCode)
	}
}
