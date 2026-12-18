package netcheck

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/sysnet"
)

type countingRoundTripper struct {
	base http.RoundTripper
	hits atomic.Int32
}

func (c *countingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	c.hits.Add(1)
	return c.base.RoundTrip(req)
}

func TestParseBatchIPTargetsMixedFormatsAndEdgeCases(t *testing.T) {
	t.Parallel()

	raw := strings.Join([]string{
		"# comment line",
		"// another comment",
		"1.1.1.1 Cloudflare DNS",
		"8.8.8.8, 2606:4700:4700::1111; 1.1.1.1",
		"223.5.5.5, Aliyun-DNS",
		"socks5://User:PassA@127.0.0.1:10808?token=sec1#frag Tokyo-A",
		"socks5://User:passa@127.0.0.1:10808 Tokyo-a",
		"http://127.0.0.1:7890 # Clash local",
		"127.0.0.1:7897",
		"proxy:https://proxy.example.com:443 Corp-HTTPS",
		"proxy:http://proxy.example.com:80 Corp-HTTP",
		"https://example.com:8443",
		"https://api.openai.com/v1/models",
		"140.82.114.4:443",
		// 混用逗号与空格：必须识别全部 3 个 IP（P2-10）
		"9.9.9.9, 149.112.112.112 208.67.222.222",
		// 逗号分隔中每个分段含空格备注（P2-10）
		"8.8.4.4 Google-2, 1.0.0.1 CF-2",
		// 备注中包含凭据 URL 与查询参数必须脱敏（P1-6）
		"4.2.2.1 note http://bob:pw123@proxy.local:8080?key=topsecret#hash",
		"not-a-valid-entry",
	}, "\n")

	inputs, sum := ParseBatchIPTargets(raw)
	// 验证不因大小写去重合并两条不同密码的代理（P2-11）
	foundProxyA, foundProxyLower := false, false
	found9999, found149, found208 := false, false, false
	found8844, found1001 := false, false
	found4221 := false
	foundCorpHTTPS, foundCorpHTTP, found8443Domain, foundLoopbackProxy := false, false, false, false

	for _, in := range inputs {
		// 任何展示目标与备注中都严禁残留密码、query 或 fragment（P1-6）
		for _, field := range []string{in.DisplayTarget, in.Target, in.Label} {
			for _, secret := range []string{"PassA", "passa", "sec1", "#frag", "pw123", "topsecret", "#hash"} {
				if strings.Contains(field, secret) {
					t.Fatalf("secret %q leaked in parsed input %+v", secret, in)
				}
			}
		}
		switch {
		case in.Kind == IPAuditKindProxy && in.RawProxy == "socks5://User:PassA@127.0.0.1:10808?token=sec1#frag":
			foundProxyA = true
		case in.Kind == IPAuditKindProxy && in.RawProxy == "socks5://User:passa@127.0.0.1:10808":
			foundProxyLower = true
		case in.Kind == IPAuditKindProxy && in.DisplayTarget == "https://proxy.example.com:443" && in.Label == "Corp-HTTPS":
			foundCorpHTTPS = true
		case in.Kind == IPAuditKindProxy && in.DisplayTarget == "http://proxy.example.com:80" && in.Label == "Corp-HTTP":
			foundCorpHTTP = true
		case in.Kind == IPAuditKindProxy && in.DisplayTarget == "http://127.0.0.1:7897":
			foundLoopbackProxy = true
		case in.Kind == IPAuditKindDomain && in.Target == "example.com":
			found8443Domain = true
		case in.Kind == IPAuditKindIP && in.Target == "9.9.9.9":
			found9999 = true
		case in.Kind == IPAuditKindIP && in.Target == "149.112.112.112":
			found149 = true
		case in.Kind == IPAuditKindIP && in.Target == "208.67.222.222":
			found208 = true
		case in.Kind == IPAuditKindIP && in.Target == "8.8.4.4" && in.Label == "Google-2":
			found8844 = true
		case in.Kind == IPAuditKindIP && in.Target == "1.0.0.1" && in.Label == "CF-2":
			found1001 = true
		case in.Kind == IPAuditKindIP && in.Target == "4.2.2.1":
			found4221 = true
		}
	}

	if !foundProxyA || !foundProxyLower {
		t.Fatalf("case-sensitive proxy credentials were wrongly merged: A=%v a=%v", foundProxyA, foundProxyLower)
	}
	if !foundCorpHTTPS || !foundCorpHTTP || !foundLoopbackProxy || !found8443Domain {
		t.Fatalf("proxy/domain classification mismatch: https=%v http=%v loopback=%v domain8443=%v",
			foundCorpHTTPS, foundCorpHTTP, foundLoopbackProxy, found8443Domain)
	}
	if !found9999 || !found149 || !found208 || !found8844 || !found1001 || !found4221 {
		t.Fatalf("mixed delimiter parsing dropped targets: 9.9.9.9=%v 149=%v 208=%v 8.8.4.4=%v 1.0.0.1=%v 4.2.2.1=%v",
			found9999, found149, found208, found8844, found1001, found4221)
	}
	if sum.Duplicates != 1 || sum.Invalid != 1 {
		t.Fatalf("expected 1 duplicate and 1 invalid, got %+v", sum)
	}
}

func TestParseBatchIPTargetsCap(t *testing.T) {
	t.Parallel()

	var many strings.Builder
	for i := 1; i <= MaxBatchIPAuditTargets+15; i++ {
		fmt.Fprintf(&many, "198.19.%d.%d\n", i/250, (i%250)+1)
	}
	capped, capSum := ParseBatchIPTargets(many.String())
	if len(capped) != MaxBatchIPAuditTargets || capSum.Truncated != 15 {
		t.Fatalf("expected cap=%d truncated=15, got len=%d sum=%+v", MaxBatchIPAuditTargets, len(capped), capSum)
	}
}

func TestParseYouTubePremiumAndGoogleHomeSignalsStrict(t *testing.T) {
	t.Parallel()

	// 1. 明确不可用（英文 + 多语言）
	gl, premOK, captcha := ParseYouTubePremiumSignal(200, "", "https://www.youtube.com/premium",
		`ytcfg.set({"INNERTUBE_CONTEXT_GL":"CN","HL":"en"}); YouTube Premium is not available in your country.`)
	if gl != "CN" || premOK == nil || *premOK || captcha {
		t.Fatalf("CN YouTube signal mismatch: gl=%q premOK=%v captcha=%v", gl, premOK, captcha)
	}
	_, premZH, _ := ParseYouTubePremiumSignal(200, "", "https://www.youtube.com/premium",
		`{"INNERTUBE_CONTEXT_GL":"HK"} YouTube Premium 在您所在的国家/地区尚未推出`)
	if premZH == nil || *premZH {
		t.Fatalf("expected localized unavailable text to set premiumOK=false, got %v", premZH)
	}

	// 2. 只有 ytcfg 无明确订阅内容证据时绝不假阳性判为 Premium 可用（P2-8）
	glOnly, premNil, _ := ParseYouTubePremiumSignal(200, "", "https://www.youtube.com/premium",
		`ytcfg.set({"INNERTUBE_CONTEXT_GL":"JP"}) <html>shell only</html>`)
	if glOnly != "JP" || premNil != nil {
		t.Fatalf("generic ytcfg shell must not claim Premium OK: gl=%q premOK=%v", glOnly, premNil)
	}

	// 3. 含明确订阅落地页内容证据时才返回 premiumOK=true
	glOK, premTrue, _ := ParseYouTubePremiumSignal(200, "", "https://www.youtube.com/premium",
		`{"INNERTUBE_CONTEXT_GL":"JP"} <h1>Get YouTube Premium</h1> <button>Try it free</button>`)
	if glOK != "JP" || premTrue == nil || !*premTrue {
		t.Fatalf("expected JP + Get YouTube Premium -> true, got gl=%q premOK=%v", glOK, premTrue)
	}

	// 4. 403/500 错误页与含 reCAPTCHA 的页面绝不提取地区码（P2-9）
	gl403, prem403, _ := ParseYouTubePremiumSignal(403, "", "https://www.youtube.com/premium",
		`{"INNERTUBE_CONTEXT_GL":"US"} Get YouTube Premium`)
	if gl403 != "" || prem403 != nil {
		t.Fatalf("HTTP 403 must not yield region or premium verdict: gl=%q prem=%v", gl403, prem403)
	}
	glCap, premCap, isCap := ParseYouTubePremiumSignal(200, "", "https://www.youtube.com/premium",
		`{"INNERTUBE_CONTEXT_GL":"US"} <div class="g-recaptcha"></div> unusual traffic from your computer network`)
	if glCap != "" || premCap != nil || !isCap {
		t.Fatalf("CAPTCHA page must clear region and set captcha=true: gl=%q prem=%v cap=%v", glCap, premCap, isCap)
	}

	// 5. 同意页不产出地区
	glConsent, _, _ := ParseYouTubePremiumSignal(200, "", "https://consent.youtube.com/m?continue=...", `{"INNERTUBE_CONTEXT_GL":"DE"}`)
	if glConsent != "" {
		t.Fatalf("consent page must not yield region, got %q", glConsent)
	}

	// 6. Google 主站信号：普通 HK 重定向不误判 CN；明确 gws_rd=cn 或 google.cn 判 CN；/sorry/ 判 captcha
	if reg, cap := ParseGoogleHomeSignal(302, "https://www.google.com.hk/?gws_rd=ssl", ""); reg != "" || cap {
		t.Fatalf("normal HK redirect must not be CN: reg=%q cap=%v", reg, cap)
	}
	if reg, cap := ParseGoogleHomeSignal(302, "https://www.google.com.hk/?gws_rd=cn", ""); reg != "CN" || cap {
		t.Fatalf("gws_rd=cn must be CN: reg=%q cap=%v", reg, cap)
	}
	if reg, _ := ParseGoogleHomeSignal(302, "https://www.google.cn/", ""); reg != "CN" {
		t.Fatalf("google.cn redirect must be CN, got %q", reg)
	}
	if reg, cap := ParseGoogleHomeSignal(403, "https://www.google.cn/", ""); reg != "" || cap {
		t.Fatalf("HTTP 403 non-redirect must not extract region: reg=%q cap=%v", reg, cap)
	}
	if _, cap := ParseGoogleHomeSignal(302, "https://www.google.com/sorry/index", ""); !cap {
		t.Fatalf("expected captcha=true on /sorry/")
	}
}

func TestEvaluateCNSendVerdictAllAuditFindings(t *testing.T) {
	t.Parallel()

	okTrue := true
	okFalse := false

	cases := []struct {
		name       string
		ev         CNSendEvidence
		wantStatus CNSendStatus
		wantReason string
	}{
		{
			// P1-2: 出口 IP 未知时，即便 YouTube/Google 有返回值，也绝不能判 clean 或 native_cn
			name: "missing_exit_ip_with_youtube_us_stays_unverified",
			ev: CNSendEvidence{
				IP:       "",
				LiveMode: true,
				Google:   GoogleExitProbeResult{YouTubeGL: "US", YouTubePremiumOK: &okTrue},
			},
			wantStatus: CNSendUnverified,
			wantReason: "exit_ip_unavailable",
		},
		{
			name: "missing_exit_ip_with_youtube_cn_stays_unverified",
			ev: CNSendEvidence{
				IP:       "",
				LiveMode: true,
				Google:   GoogleExitProbeResult{YouTubeGL: "CN", GoogleRegion: "CN"},
			},
			wantStatus: CNSendUnverified,
			wantReason: "exit_ip_unavailable",
		},
		{
			// P1-1: 双回显出口 IP 不一致（分流/动态出口），禁止归因送中
			name: "split_exit_blocks_false_cn_attribution",
			ev: CNSendEvidence{
				IP:        "38.147.160.22",
				LiveMode:  true,
				ExitSplit: true,
				Sources: []GeoSourceVerdict{
					{Source: "cloudflare", CountryCode: "US", LiveProbe: true},
					{Source: "ipwhois", CountryCode: "US"},
					{Source: "rdap", CountryCode: "US"},
				},
				Google: GoogleExitProbeResult{YouTubeGL: "CN"},
			},
			wantStatus: CNSendUnverified,
			wantReason: "split_exit_detected",
		},
		{
			// P1-1: 缺乏强同出口证明（例如经本地规则分流代理）时，判疑似送中而非确证送中
			name: "unproven_same_exit_google_cn_is_suspected_not_confirmed",
			ev: CNSendEvidence{
				IP:             "38.147.160.22",
				LiveMode:       true,
				SameExitProven: false,
				Sources: []GeoSourceVerdict{
					{Source: "cloudflare", CountryCode: "US", LiveProbe: true},
					{Source: "ipwhois", CountryCode: "US"},
					{Source: "rdap", CountryCode: "US"},
				},
				Google: GoogleExitProbeResult{YouTubeGL: "CN", YouTubePremiumOK: &okFalse},
			},
			wantStatus: CNSendSuspected,
			wantReason: "channel_google_cn_unproven_exit",
		},
		{
			// 给出 CN 信号的服务自身确认了客户端地址。
			name: "proven_same_exit_google_cn_confirmed",
			ev: CNSendEvidence{
				IP:             "38.147.160.22",
				LiveMode:       true,
				SameExitProven: true,
				Sources: []GeoSourceVerdict{
					{Source: "cloudflare", CountryCode: "US", LiveProbe: true},
					{Source: "ipwhois", CountryCode: "US"},
					{Source: "rdap", CountryCode: "US"},
				},
				Google: GoogleExitProbeResult{YouTubeGL: "CN", ytObservedIP: netip.MustParseAddr("38.147.160.22"), YouTubePremiumOK: &okFalse},
			},
			wantStatus: CNSendConfirmed,
			wantReason: "google_cn_on_overseas_ip",
		},
		{
			// P1-3: Google 明确 CN 且 YouTube 返回 US，绝不能判 clean
			name: "google_cn_with_youtube_us_never_clean",
			ev: CNSendEvidence{
				IP:             "38.147.160.22",
				LiveMode:       true,
				SameExitProven: true,
				Sources: []GeoSourceVerdict{
					{Source: "cloudflare", CountryCode: "US", LiveProbe: true},
					{Source: "ipwhois", CountryCode: "US"},
					{Source: "rdap", CountryCode: "US"},
				},
				Google: GoogleExitProbeResult{YouTubeGL: "US", GoogleRegion: "CN"},
			},
			wantStatus: CNSendSuspected,
			wantReason: "google_youtube_cn_conflict",
		},
		{
			// P2-9: 触发 Google CAPTCHA 且 YouTube 返回 US，绝不能同时显示 CAPTCHA 和正常海外
			name: "captcha_prevents_clean_verdict",
			ev: CNSendEvidence{
				IP:             "38.147.160.22",
				LiveMode:       true,
				SameExitProven: true,
				Sources: []GeoSourceVerdict{
					{Source: "ipwhois", CountryCode: "US"},
					{Source: "rdap", CountryCode: "US"},
				},
				Google: GoogleExitProbeResult{YouTubeGL: "US", GoogleCaptcha: true},
			},
			wantStatus: CNSendUnverified,
			wantReason: "google_captcha",
		},
		{
			// P2-7: 纯多库模式单一源（仅 RDAP US / 仅 IPinfo CN / 宏区 EU + 单源 US）不得判多源一致或国内原生
			name: "single_source_rdap_us_unverified",
			ev: CNSendEvidence{
				IP:       "1.1.1.1",
				LiveMode: false,
				Sources:  []GeoSourceVerdict{{Source: "rdap", CountryCode: "US"}},
			},
			wantStatus: CNSendUnverified,
			wantReason: "single_source_only",
		},
		{
			name: "single_source_ipinfo_cn_not_native_cn",
			ev: CNSendEvidence{
				IP:       "116.231.42.88",
				LiveMode: false,
				Sources:  []GeoSourceVerdict{{Source: "ipinfo", CountryCode: "CN"}},
			},
			wantStatus: CNSendUnverified,
			wantReason: "single_source_only",
		},
		{
			name: "macro_eu_plus_single_de_still_single_source",
			ev: CNSendEvidence{
				IP:       "185.199.108.153",
				LiveMode: false,
				Sources: []GeoSourceVerdict{
					{Source: "rdap", CountryCode: "EU"},
					{Source: "ipinfo", CountryCode: "DE"},
				},
			},
			wantStatus: CNSendUnverified,
			wantReason: "single_source_only",
		},
		{
			// P2-7: >=2 独立源一致才判多源正常海外 / 国内原生
			name: "two_sources_agree_overseas_clean",
			ev: CNSendEvidence{
				IP:       "1.1.1.1",
				LiveMode: false,
				Sources: []GeoSourceVerdict{
					{Source: "ipwhois", CountryCode: "US"},
					{Source: "rdap", CountryCode: "US"},
				},
			},
			wantStatus: CNSendClean,
			wantReason: "geo_consensus_overseas",
		},
		{
			name: "two_sources_agree_cn_native_cn",
			ev: CNSendEvidence{
				IP:       "116.231.42.88",
				LiveMode: false,
				Sources: []GeoSourceVerdict{
					{Source: "ipwhois", CountryCode: "CN"},
					{Source: "rdap", CountryCode: "CN"},
				},
			},
			wantStatus: CNSendNativeCN,
			wantReason: "native_cn_ip",
		},
		{
			// P3-16: 组播、广播、文档段全部直接识别为保留地址
			name:       "multicast_reserved",
			ev:         CNSendEvidence{IP: "224.0.0.1", LiveMode: false},
			wantStatus: CNSendPrivate,
			wantReason: "private_ip",
		},
		{
			name:       "limited_broadcast_reserved",
			ev:         CNSendEvidence{IP: "255.255.255.255", LiveMode: false},
			wantStatus: CNSendPrivate,
			wantReason: "private_ip",
		},
		{
			name:       "doc_testnet_reserved",
			ev:         CNSendEvidence{IP: "192.0.2.10", LiveMode: false},
			wantStatus: CNSendPrivate,
			wantReason: "private_ip",
		},
		{
			name:       "ipv6_doc_reserved",
			ev:         CNSendEvidence{IP: "2001:db8::1", LiveMode: false},
			wantStatus: CNSendPrivate,
			wantReason: "private_ip",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, reason, _ := EvaluateCNSendVerdict(tc.ev)
			if got != tc.wantStatus || reason != tc.wantReason {
				t.Fatalf("got (%s, %s), want (%s, %s)", got, reason, tc.wantStatus, tc.wantReason)
			}
		})
	}
}

func TestProxyRowUsesOwnChannelForGeoAndUnknownIPHasEmptyNetworkType(t *testing.T) {
	t.Parallel()

	var baseHits, proxyHits atomic.Int32
	baseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		baseHits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer baseSrv.Close()

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		switch {
		case r.URL.Path == "/cf-trace":
			_, _ = w.Write([]byte("ip=38.147.160.22\nloc=US\ncolo=LAX\n"))
		case r.URL.Path == "/fallback-ip":
			_, _ = w.Write([]byte("38.147.160.22"))
		case r.URL.Path == "/yt-premium":
			_, _ = w.Write([]byte(`{"INNERTUBE_CONTEXT_GL":"CN"} YouTube Premium is not available in your country.`))
		case r.URL.Path == "/google":
			w.WriteHeader(http.StatusOK)
		case strings.HasPrefix(r.URL.Path, "/ipwhois/"):
			_, _ = w.Write([]byte(`{"success":true,"ip":"38.147.160.22","country":"United States","country_code":"US","city":"Los Angeles","connection":{"asn":174,"org":"Cogent","isp":"Cogent"}}`))
		case strings.HasPrefix(r.URL.Path, "/rdap/"):
			_, _ = w.Write([]byte(`{"country":"US","name":"COGENT","handle":"NET-1","port43":"whois.arin.net"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer proxySrv.Close()

	// P3-18: 用独立计数 RoundTripper 严格证明所有请求都走了 proxyClient 而非 baseClient
	baseRT := &countingRoundTripper{base: baseSrv.Client().Transport}
	proxyRT := &countingRoundTripper{base: proxySrv.Client().Transport}
	baseClient := &http.Client{Transport: baseRT, Timeout: 3 * time.Second}
	proxyClient := &http.Client{Transport: proxyRT, Timeout: 3 * time.Second}

	// 指定代理行（远端单节点代理 38.147.160.22:10808 -> 出口恰好等于 38.147.160.22）应全部走 proxyClient，0 请求落到 baseClient（P2-14）
	inputs, _ := ParseBatchIPTargets("socks5://alice:secret@38.147.160.22:10808?token=tk1 LA-Node")
	res := RunBatchIPAudit(context.Background(), inputs, IPAuditOptions{
		Timeout:      3 * time.Second,
		Client:       baseClient,
		AdaptersFunc: func() ([]sysnet.LocalAdapterInfo, error) { return nil, nil },
		ProxyClientBuild: func(_ string, _ time.Duration) (*http.Client, error) {
			return proxyClient, nil
		},
		Endpoints: IPAuditEndpoints{
			CFTraceURL:        proxySrv.URL + "/cf-trace",
			FallbackIPURL:     proxySrv.URL + "/fallback-ip",
			YouTubePremiumURL: proxySrv.URL + "/yt-premium",
			GoogleCheckURL:    proxySrv.URL + "/google",
			IPWhoisFmt:        proxySrv.URL + "/ipwhois/%s",
			RDAPFmt:           proxySrv.URL + "/rdap/%s",
		},
	}, nil)

	if baseRT.hits.Load() != 0 || baseHits.Load() != 0 {
		t.Fatalf("proxy row leaked requests onto shared baseClient: transportHits=%d srvHits=%d", baseRT.hits.Load(), baseHits.Load())
	}
	if proxyRT.hits.Load() < 5 || proxyHits.Load() < 5 {
		t.Fatalf("expected all live+geo requests via proxyClient transport, got rt=%d srv=%d", proxyRT.hits.Load(), proxyHits.Load())
	}
	if len(res) != 1 || res[0].SameExitProven || res[0].Status != CNSendSuspected {
		t.Fatalf("unbound service signal must stay suspected, got %+v", res)
	}

	// P3-16: 全部数据源无结果的目标，NetworkType 必须为空，绝不默认标成 datacenter
	emptyRes := AuditSingleIPTarget(context.Background(), IPAuditInput{
		ID:            "empty-1",
		Kind:          IPAuditKindIP,
		DisplayTarget: "93.184.216.34",
		Target:        "93.184.216.34",
	}, IPAuditOptions{
		Timeout: 2 * time.Second,
		Client:  baseSrv.Client(),
		Endpoints: IPAuditEndpoints{
			IPWhoisFmt: baseSrv.URL + "/ipwhois/%s",
			IPInfoFmt:  baseSrv.URL + "/ipinfo/%s",
		},
	})
	if emptyRes.NetworkType != "" {
		t.Fatalf("unknown IP with no metadata must have empty NetworkType, got %q", emptyRes.NetworkType)
	}
	if emptyRes.Status != CNSendUnverified {
		t.Fatalf("expected unverified, got %s", emptyRes.Status)
	}
}

func TestCircuitBreakerIgnores404AndRecoversAfterCooldown(t *testing.T) {
	t.Parallel()

	br := newSourceCircuitBreaker()
	br.cooldown = 15 * time.Millisecond

	// 连续 6 次真实上游故障触发熔断
	for i := 0; i < 6; i++ {
		br.recordUpstreamFail("ipinfo")
	}
	if br.allow("ipinfo") {
		t.Fatalf("expected ipinfo breaker to trip after 6 consecutive upstream failures")
	}

	// 冷却后进入半开允许探针，成功后立即彻底恢复
	time.Sleep(25 * time.Millisecond)
	if !br.allow("ipinfo") {
		t.Fatalf("expected half-open probe after cooldown")
	}
	br.recordOK("ipinfo")
	if !br.allow("ipinfo") {
		t.Fatalf("expected breaker to recover after recordOK")
	}

	// 404 / success:false 目标无记录不计入上游故障（P2-15）
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	for i := 0; i < 8; i++ {
		QueryMultiSourceGeo(context.Background(), srv.Client(), "1.1.1.1", IPAuditEndpoints{
			IPInfoFmt: srv.URL + "/%s",
		}, br)
	}
	if !br.allow("ipinfo") {
		t.Fatalf("HTTP 404 must not trip source circuit breaker")
	}
	if calls.Load() != 8 {
		t.Fatalf("expected all 8 queries to execute without false circuit trip, got %d", calls.Load())
	}
}

func TestDoHResolutionViaProxyChannel(t *testing.T) {
	t.Parallel()

	var dohHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/dns-query" {
			dohHits.Add(1)
			_, _ = w.Write([]byte(`{"Answer":[{"type":1,"data":"1.1.1.1"}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	ips, err := resolveDomainForAudit(context.Background(), "example.com", srv.Client(), true, IPAuditOptions{
		Endpoints: IPAuditEndpoints{DoHURL: srv.URL + "/dns-query"},
	})
	if err != nil || len(ips) != 1 || ips[0].String() != "1.1.1.1" || dohHits.Load() != 1 {
		t.Fatalf("expected DoH resolution via proxy client, got ips=%v err=%v hits=%d", ips, err, dohHits.Load())
	}
}

func TestFormatIPAuditPrivacyMaskRedactsLabelIPsAndSecrets(t *testing.T) {
	t.Parallel()

	res := []IPAuditResult{
		{
			Input: IPAuditInput{
				ID:            "p1",
				Kind:          IPAuditKindProxy,
				DisplayTarget: "socks5://alice:secret@38.147.160.22:10808?token=abc#frag",
				Target:        "socks5://38.147.160.22:10808",
				Label:         "node 38.147.160.22 http://u:p@1.2.3.4:8080?k=secretval",
			},
			Status:            CNSendSuspected,
			ReasonCode:        "channel_google_cn_unproven_exit",
			LiveMode:          true,
			ResolvedIP:        "38.147.160.22",
			YouTubeRegionCode: "CN",
			GoogleRegionCode:  "CN",
		},
	}

	report := FormatIPAuditReport(res, true)
	csvOut := FormatIPAuditCSV(res, true)
	for _, out := range []string{report, csvOut} {
		for _, forbidden := range []string{"alice", "secret", "token=abc", "#frag", "secretval", "38.147.160.22", "1.2.3.4", "u:p@"} {
			if strings.Contains(out, forbidden) {
				t.Fatalf("forbidden string %q leaked in privacy output:\n%s", forbidden, out)
			}
		}
	}
}

// TestRouteSplitAndTUNUncertaintyBlockSameExitProof 覆盖 P1-2（NO_PROXY/分流路由核验）与 P1-3（TUN 未知及远端代理+TUN）
func TestRouteSplitAndTUNUncertaintyBlockSameExitProof(t *testing.T) {
	t.Parallel()

	// 1. P1-2: 远端公网代理 38.147.160.22:8080，CF/IP.SB 走代理且双回显一致，但 YouTube/Google 命中 NO_PROXY 走直连 -> 必判 routeSplit 且 SameExitProven=false
	exitRes := dualExitProbeResult{
		PrimaryIP:   "38.147.160.22",
		DualMatched: true,
		CFRoute: probeRouteObservation{
			Attempted: true, Decided: true, UsedProxy: true, ProxyURL: "http://38.147.160.22:8080",
			TargetURL: "https://www.cloudflare.com/cdn-cgi/trace",
		},
		AltRoute: probeRouteObservation{
			Attempted: true, Decided: true, UsedProxy: true, ProxyURL: "http://38.147.160.22:8080",
			TargetURL: "https://api.ip.sb/ip",
		},
	}
	gBypassed := GoogleExitProbeResult{
		YouTubeGL: "CN",
		ytRoute: probeRouteObservation{
			Attempted: true, Decided: true, UsedProxy: false,
			TargetURL: "https://www.youtube.com/premium",
		},
		gRoute: probeRouteObservation{
			Attempted: true, Decided: true, UsedProxy: false,
			TargetURL: "https://www.google.com/",
		},
	}
	same, routeSplit := assessSameExitEvidence(exitRes, gBypassed, "http://38.147.160.22:8080", "", "", false, true)
	if same || !routeSplit {
		t.Fatalf("bypassed YouTube/Google must detect routeSplit and reject SameExitProven: same=%v routeSplit=%v", same, routeSplit)
	}

	// 1b. 静态 NO_PROXY 规则同样能拦截未走 applyProxyToTransport 的分流场景
	staticExit := dualExitProbeResult{
		PrimaryIP:   "38.147.160.22",
		DualMatched: true,
		CFRoute:     probeRouteObservation{Attempted: true, TargetURL: "https://www.cloudflare.com/cdn-cgi/trace"},
		AltRoute:    probeRouteObservation{Attempted: true, TargetURL: "https://api.ip.sb/ip"},
	}
	staticG := GoogleExitProbeResult{
		YouTubeGL: "CN",
		ytRoute:   probeRouteObservation{Attempted: true, TargetURL: "https://www.youtube.com/premium"},
		gRoute:    probeRouteObservation{Attempted: true, TargetURL: "https://www.google.com/"},
	}
	sameStatic, splitStatic := assessSameExitEvidence(staticExit, staticG, "http://38.147.160.22:8080", "youtube.com,google.com", "", false, true)
	if sameStatic || !splitStatic {
		t.Fatalf("static NO_PROXY bypass must detect routeSplit: same=%v split=%v", sameStatic, splitStatic)
	}

	// 2. P1-3: TUN 状态未知（tunKnown=false）时，直连与远端公网代理都绝不能得出 SameExitProven=true
	allDirectExit := dualExitProbeResult{
		PrimaryIP:   "38.147.160.22",
		DualMatched: true,
		CFRoute:     probeRouteObservation{Attempted: true, TargetURL: "https://www.cloudflare.com/cdn-cgi/trace"},
		AltRoute:    probeRouteObservation{Attempted: true, TargetURL: "https://api.ip.sb/ip"},
	}
	allDirectG := GoogleExitProbeResult{
		YouTubeGL: "CN",
		ytRoute:   probeRouteObservation{Attempted: true, TargetURL: "https://www.youtube.com/premium"},
		gRoute:    probeRouteObservation{Attempted: true, TargetURL: "https://www.google.com/"},
	}
	if same, _ := assessSameExitEvidence(allDirectExit, allDirectG, "", "", "", false, false); same {
		t.Fatalf("unknown TUN (tunKnown=false) must never grant SameExitProven=true")
	}

	// 3. P1-3: 存在活跃 TUN（tunActive=true）时，即便是远端单节点公网代理也不得给出强同出口证明
	allProxyG := GoogleExitProbeResult{
		YouTubeGL: "CN",
		ytRoute:   probeRouteObservation{Attempted: true, Decided: true, UsedProxy: true, ProxyURL: "http://38.147.160.22:8080", TargetURL: "https://www.youtube.com/premium"},
		gRoute:    probeRouteObservation{Attempted: true, Decided: true, UsedProxy: true, ProxyURL: "http://38.147.160.22:8080", TargetURL: "https://www.google.com/"},
	}
	if same, _ := assessSameExitEvidence(exitRes, allProxyG, "http://38.147.160.22:8080", "", "", true, true); same {
		t.Fatalf("active TUN must also block SameExitProven for remote public proxy")
	}
	// 代理主机等于双回显仍无法排除上游分流。
	if same, rs := assessSameExitEvidence(exitRes, allProxyG, "http://38.147.160.22:8080", "", "", false, true); same || rs {
		t.Fatalf("proxy address cannot prove the service egress: same=%v routeSplit=%v", same, rs)
	}

	// 4. 端到端验证：AdaptersFunc 枚举失败时，AuditSingleIPTarget 必须保守给出 suspected_cn 而非 sent_cn
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/cf":
			_, _ = w.Write([]byte("ip=38.147.160.22\nloc=US\ncolo=LAX\n"))
		case r.URL.Path == "/alt":
			_, _ = w.Write([]byte("38.147.160.22"))
		case r.URL.Path == "/yt":
			_, _ = w.Write([]byte(`{"INNERTUBE_CONTEXT_GL":"CN"} YouTube Premium is not available in your country.`))
		case r.URL.Path == "/g":
			w.WriteHeader(http.StatusOK)
		case strings.HasPrefix(r.URL.Path, "/ipwhois/"):
			_, _ = w.Write([]byte(`{"success":true,"ip":"38.147.160.22","country":"United States","country_code":"US","city":"Los Angeles"}`))
		case strings.HasPrefix(r.URL.Path, "/rdap/"):
			_, _ = w.Write([]byte(`{"country":"US","name":"COGENT","port43":"whois.arin.net"}`))
		}
	}))
	defer srv.Close()

	resUnknownTUN := AuditSingleIPTarget(context.Background(), IPAuditInput{
		ID: "cur", Kind: IPAuditKindCurrentExit, DisplayTarget: "Direct", Target: "Direct",
	}, IPAuditOptions{
		Mode:         ProxyDirect,
		Timeout:      2 * time.Second,
		Client:       srv.Client(),
		AdaptersFunc: func() ([]sysnet.LocalAdapterInfo, error) { return nil, errors.New("adapter enum failed") },
		Endpoints: IPAuditEndpoints{
			CFTraceURL:        srv.URL + "/cf",
			FallbackIPURL:     srv.URL + "/alt",
			YouTubePremiumURL: srv.URL + "/yt",
			GoogleCheckURL:    srv.URL + "/g",
			IPWhoisFmt:        srv.URL + "/ipwhois/%s",
			RDAPFmt:           srv.URL + "/rdap/%s",
		},
	})
	if resUnknownTUN.SameExitProven || resUnknownTUN.Status != CNSendSuspected {
		t.Fatalf("failed adapter enumeration must prevent SameExitProven and sent_cn: %+v", resUnknownTUN)
	}
}

// TestSchemelessProxySanitizationIPv6MaskAndCSVFormulaNeutralization 覆盖 P1-4、P2-13、P2-14
func TestSchemelessProxySanitizationIPv6MaskAndCSVFormulaNeutralization(t *testing.T) {
	t.Parallel()

	// P1-4: 无协议头代理凭据脱敏
	for _, raw := range []string{
		"alice:ExamplePassword@proxy.example.com:8080",
		"alice:ExamplePassword@proxy.example.com:8080?token=secret99#frag",
		"alice:p@ss@proxy.example.com:8080",
	} {
		got := SanitizeAuditURL(raw)
		for _, leaked := range []string{"alice", "ExamplePassword", "p@ss", "secret99", "#frag"} {
			if strings.Contains(got, leaked) {
				t.Fatalf("SanitizeAuditURL(%q) leaked %q in %q", raw, leaked, got)
			}
		}
		if !strings.Contains(got, "proxy.example.com:8080") {
			t.Fatalf("SanitizeAuditURL(%q) lost host:port, got %q", raw, got)
		}
	}
	if lbl := SanitizeAuditLabel("备注 alice:ExamplePassword@proxy.example.com:8080?k=v 节点"); strings.Contains(lbl, "ExamplePassword") || strings.Contains(lbl, "alice") || strings.Contains(lbl, "k=v") {
		t.Fatalf("SanitizeAuditLabel leaked schemeless proxy creds: %q", lbl)
	}

	// P2-13: 各类内嵌 IPv6 形式必须完整打码
	maskedV6 := MaskIPsInText("节点=[2001:db8::1234]:8080 出口=2001:db8::1234 链接=https://[2001:db8::1234]:443 前缀:2001:db8::1234")
	if strings.Contains(maskedV6, "2001:db8::1234") {
		t.Fatalf("MaskIPsInText leaked embedded IPv6 literal: %q", maskedV6)
	}

	// P2-14: CSV 公式注入字符必须前置单引号中和
	csvText := FormatIPAuditCSV([]IPAuditResult{
		{
			Input: IPAuditInput{
				ID:            "csv-1",
				Kind:          IPAuditKindCurrentExit,
				DisplayTarget: "alice:ExamplePassword@proxy.example.com:8080",
				Target:        "alice:ExamplePassword@proxy.example.com:8080",
				Label:         "=1+1 节点=[2001:db8::1234]:8080",
			},
			Status:     CNSendUnverified,
			ReasonCode: "canceled",
			Org:        "@SUM(A1:A2)",
			ASN:        "+cmd|' /C calc'!A0",
		},
		{
			Input: IPAuditInput{
				ID:            "csv-2",
				Kind:          IPAuditKindIP,
				DisplayTarget: "1.1.1.1",
				Target:        "1.1.1.1",
				Label:         " -2+3",
			},
			Status: CNSendClean,
			Org:    "\t=HYPERLINK(\"http://evil\")",
		},
	}, true)
	if strings.Contains(csvText, "ExamplePassword") || strings.Contains(csvText, "alice") || strings.Contains(csvText, "2001:db8::1234") {
		t.Fatalf("CSV leaked schemeless credentials or embedded IPv6:\n%s", csvText)
	}
	records, err := csv.NewReader(strings.NewReader(csvText)).ReadAll()
	if err != nil || len(records) != 3 {
		t.Fatalf("unexpected CSV parse: err=%v rows=%d\n%s", err, len(records), csvText)
	}
	if !strings.HasPrefix(records[1][1], "'=1+1") {
		t.Fatalf("CSV label formula not neutralized: %q", records[1][1])
	}
	if !strings.HasPrefix(records[1][12], "'+cmd") || !strings.HasPrefix(records[1][13], "'@SUM") {
		t.Fatalf("CSV ASN/Org formulas not neutralized: asn=%q org=%q", records[1][12], records[1][13])
	}
	if !strings.HasPrefix(records[2][1], "'-2+3") || !strings.HasPrefix(records[2][13], "'\t=HYPERLINK") {
		t.Fatalf("CSV minus/tab-prefixed formulas not neutralized: label=%q org=%q", records[2][1], records[2][13])
	}
	if got := sanitizeCSVCell(" =1+1"); got != "' =1+1" {
		t.Fatalf("sanitizeCSVCell did not neutralize space-prefixed formula: %q", got)
	}
}

// TestProxyDomainDoHAAAAAndZeroLocalDNSFallback 覆盖 P1-5
func TestProxyDomainDoHAAAAAndZeroLocalDNSFallback(t *testing.T) {
	t.Parallel()

	// 1. AAAA-only 域名经 DoH 回退查 AAAA 成功返回 IPv6
	var seenA, seenAAAA atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("type") {
		case "A":
			seenA.Add(1)
			_, _ = w.Write([]byte(`{"Answer":[]}`))
		case "AAAA":
			seenAAAA.Add(1)
			_, _ = w.Write([]byte(`{"Answer":[{"type":28,"data":"2606:4700:4700::1111"}]}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	ips, err := resolveDomainForAudit(context.Background(), "ipv6only.example", srv.Client(), true, IPAuditOptions{
		Endpoints: IPAuditEndpoints{DoHURL: srv.URL},
	})
	if err != nil || len(ips) != 1 || ips[0].String() != "2606:4700:4700::1111" || seenA.Load() != 1 || seenAAAA.Load() != 1 {
		t.Fatalf("expected DoH A->AAAA lookup to return IPv6, got ips=%v err=%v A=%d AAAA=%d", ips, err, seenA.Load(), seenAAAA.Load())
	}

	// 2. 代理模式下 DoH 返回 500 或被阻断时，绝不回退本机 net.DefaultResolver（即便目标为 localhost 也不得返回 127.0.0.1）
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer failSrv.Close()

	if ipsFail, errFail := resolveDomainForAudit(context.Background(), "localhost", failSrv.Client(), true, IPAuditOptions{
		Endpoints: IPAuditEndpoints{DoHURL: failSrv.URL},
	}); errFail == nil || len(ipsFail) > 0 {
		t.Fatalf("proxy mode must NEVER fall back to local DNS when DoH fails: ips=%v err=%v", ipsFail, errFail)
	}

	// 3. 代理模式下 DoH 端点为空或 client==nil 时同样绝不回退本机 DNS
	if ipsNil, errNil := resolveDomainForAudit(context.Background(), "localhost", nil, true, IPAuditOptions{}); errNil == nil || len(ipsNil) > 0 {
		t.Fatalf("proxy mode with nil client must NEVER fall back to local DNS: ips=%v err=%v", ipsNil, errNil)
	}

	// 4. 无效自定义代理执行域名体检时直接返回 proxy_invalid（不走本机 DNS）
	badProxyRes := AuditSingleIPTarget(context.Background(), IPAuditInput{
		ID: "dom-bad-proxy", Kind: IPAuditKindDomain, DisplayTarget: "localhost", Target: "localhost",
	}, IPAuditOptions{
		Mode:        ProxyCustom,
		CustomProxy: "://invalid-proxy",
		Timeout:     time.Second,
	})
	if badProxyRes.Status != CNSendUnverified || badProxyRes.ReasonCode != "proxy_invalid" || badProxyRes.ResolvedIP != "" {
		t.Fatalf("invalid custom proxy on domain target must fail with proxy_invalid and zero local DNS resolution: %+v", badProxyRes)
	}
}

// TestVerdictStrengthYouTubeStrictAndDeterministicMetadata 覆盖 P2-10、P2-11、P2-12、P2-15、P3-16、P3-17
func TestVerdictStrengthYouTubeStrictAndDeterministicMetadata(t *testing.T) {
	t.Parallel()

	// P2-10: 全量定位源均指 CN，仅 RDAP 注册地 US + YouTube CN -> 绝不能误报「已送中」
	st1, rsn1, cc1 := EvaluateCNSendVerdict(CNSendEvidence{
		IP:             "45.12.34.56",
		LiveMode:       true,
		SameExitProven: true,
		Sources: []GeoSourceVerdict{
			{Source: "cloudflare", CountryCode: "CN", LiveProbe: true},
			{Source: "ipwhois", CountryCode: "CN"},
			{Source: "ipinfo", CountryCode: "CN"},
			{Source: "ipsb", CountryCode: "CN"},
			{Source: "rdap", CountryCode: "US"},
		},
		Google: GoogleExitProbeResult{YouTubeGL: "CN"},
	})
	if st1 == CNSendConfirmed || st1 == CNSendSuspected || st1 != CNSendBroadcast || rsn1 != "rir_broadcast_drift" || cc1 != "CN" {
		t.Fatalf("RDAP-only US with all CN geo sources must not report sent_cn: got (%s, %s, %s)", st1, rsn1, cc1)
	}

	// P2-10: 多数 GeoIP 定位 CN vs 单个海外 GeoIP 冲突 + YouTube CN -> 绝不能误报「已送中」
	st2, rsn2, _ := EvaluateCNSendVerdict(CNSendEvidence{
		IP:             "45.12.34.57",
		LiveMode:       true,
		SameExitProven: true,
		Sources: []GeoSourceVerdict{
			{Source: "ipwhois", CountryCode: "CN"},
			{Source: "ipinfo", CountryCode: "CN"},
			{Source: "ipsb", CountryCode: "US"},
		},
		Google: GoogleExitProbeResult{YouTubeGL: "CN"},
	})
	if st2 == CNSendConfirmed || st2 == CNSendSuspected || st2 != CNSendBroadcast || rsn2 != "geo_country_mismatch" {
		t.Fatalf("CN-majority geo conflict must not report sent_cn: got (%s, %s)", st2, rsn2)
	}

	// P2-11: 仅 Cloudflare US + YouTube US（其余 4 源全败）绝不能判正常海外
	st3, rsn3, _ := EvaluateCNSendVerdict(CNSendEvidence{
		IP:             "38.147.160.22",
		LiveMode:       true,
		SameExitProven: false,
		Sources: []GeoSourceVerdict{
			{Source: "cloudflare", CountryCode: "US", LiveProbe: true},
		},
		Google: GoogleExitProbeResult{YouTubeGL: "US"},
	})
	if st3 != CNSendUnverified || rsn3 != "single_source_only" {
		t.Fatalf("CF-only + YouTube US must stay unverified(single_source_only), got (%s, %s)", st3, rsn3)
	}

	// P2-11: Cloudflare JP 与其他 GeoIP US / YouTube US 冲突 -> 必须检出跨区漂移而非正常海外
	st4, rsn4, _ := EvaluateCNSendVerdict(CNSendEvidence{
		IP:             "38.147.160.22",
		LiveMode:       true,
		SameExitProven: true,
		Sources: []GeoSourceVerdict{
			{Source: "cloudflare", CountryCode: "JP", LiveProbe: true},
			{Source: "ipwhois", CountryCode: "US"},
			{Source: "ipinfo", CountryCode: "US"},
		},
		Google: GoogleExitProbeResult{YouTubeGL: "US"},
	})
	if st4 != CNSendBroadcast || rsn4 != "geo_country_mismatch" {
		t.Fatalf("Cloudflare JP vs GeoIP US conflict must report broadcast_drift, got (%s, %s)", st4, rsn4)
	}

	// P2-12: YouTube Premium 严格排除普通导航 paid_memberships、无关 isAvailable:false、裸 CN ytcfg 外壳
	if gl, prem, _ := ParseYouTubePremiumSignal(200, "", "https://www.youtube.com/premium", `ytcfg.set({"INNERTUBE_CONTEXT_GL":"JP"}) <a href="/paid_memberships">Memberships</a>`); gl != "JP" || prem != nil {
		t.Fatalf("nav link paid_memberships must not claim Premium OK: gl=%q prem=%v", gl, prem)
	}
	if gl, prem, _ := ParseYouTubePremiumSignal(200, "", "https://www.youtube.com/premium", `ytcfg.set({"INNERTUBE_CONTEXT_GL":"JP"}) {"liveChat":{"isAvailable":false}}`); gl != "JP" || prem != nil {
		t.Fatalf("unrelated isAvailable:false must not claim Premium unavailable: gl=%q prem=%v", gl, prem)
	}
	if gl, prem, _ := ParseYouTubePremiumSignal(200, "", "https://www.youtube.com/premium", `ytcfg.set({"INNERTUBE_CONTEXT_GL":"CN"}) <html>shell</html>`); gl != "CN" || prem != nil {
		t.Fatalf("bare CN ytcfg shell without denial text must return nil premiumOK: gl=%q prem=%v", gl, prem)
	}

	// P2-15: IPinfo 先返回 Shanghai/CN，IPWhois 与 IP.SB 后返回 Tokyo/JP -> 确定性选 Tokyo, JP，绝不拼出 Shanghai, JP
	metaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/ipinfo/"):
			_, _ = w.Write([]byte(`{"ip":"45.32.10.1","city":"Shanghai","country":"CN","org":"AS4134 ChinaNet"}`))
		case strings.HasPrefix(r.URL.Path, "/ipwhois/"):
			time.Sleep(35 * time.Millisecond)
			_, _ = w.Write([]byte(`{"success":true,"ip":"45.32.10.1","country":"Japan","country_code":"JP","city":"Tokyo","connection":{"asn":20473,"org":"Vultr","isp":"Choopa"}}`))
		case strings.HasPrefix(r.URL.Path, "/ipsb/"):
			time.Sleep(40 * time.Millisecond)
			_, _ = w.Write([]byte(`{"ip":"45.32.10.1","country":"Japan","country_code":"JP","city":"Tokyo","asn":20473,"asn_organization":"Vultr","isp":"Choopa"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer metaSrv.Close()

	bundle := QueryMultiSourceGeo(context.Background(), metaSrv.Client(), "45.32.10.1", IPAuditEndpoints{
		IPInfoFmt:  metaSrv.URL + "/ipinfo/%s",
		IPWhoisFmt: metaSrv.URL + "/ipwhois/%s",
		IPSBFmt:    metaSrv.URL + "/ipsb/%s",
	}, nil)
	if bundle.City != "Tokyo" || bundle.ASN != "AS20473" || bundle.Org != "Vultr" {
		t.Fatalf("fast CN source polluted JP consensus metadata: %+v", bundle)
	}
	// 当共识国源没有 City 时，宁可留空也绝不借用 CN 源的 Shanghai
	cityEmpty, _, _, _ := selectConsistentGeoMetadata([]GeoSourceVerdict{
		{Source: "ipinfo", CountryCode: "CN", City: "Shanghai"},
		{Source: "ipwhois", CountryCode: "JP", City: ""},
		{Source: "ipsb", CountryCode: "JP", City: ""},
	}, nil, "JP")
	if cityEmpty != "" {
		t.Fatalf("must never pair Shanghai (CN) with JP consensus country, got %q", cityEmpty)
	}

	// P3-16: IANA 特殊用途地址表核验
	for _, pub := range []string{"192.0.0.9", "192.0.0.10"} {
		if _, _, reserved := isNonPublicOrReservedIP(pub); reserved {
			t.Fatalf("IANA globally reachable Anycast %s must NOT be intercepted as reserved", pub)
		}
	}
	for _, resIP := range []string{"192.0.0.1", "3fff::1", "3fff:fff::1", "2001:2::1"} {
		if _, _, reserved := isNonPublicOrReservedIP(resIP); !reserved {
			t.Fatalf("IANA reserved/doc/benchmarking address %s MUST be intercepted", resIP)
		}
	}

	// P3-17: 代理密码含逗号/分号 & 无显式端口 IPv6 URL 必须正确解析且凭据全脱敏
	parsed, sum := ParseBatchIPTargets(strings.Join([]string{
		"socks5://user:p,a;ss@127.0.0.1:10808 Tokyo-Comma",
		"socks5://u:p,1@127.0.0.1:10808;socks5://u:p;2@127.0.0.1:10809",
		"https://[2001:db8::1]",
		"proxy:http://[2001:db8::2]",
	}, "\n"))
	if sum.Invalid != 0 || len(parsed) != 5 {
		t.Fatalf("P3-17 parser dropped valid proxy passwords or portless IPv6 URLs: len=%d sum=%+v items=%+v", len(parsed), sum, parsed)
	}
	if parsed[0].Kind != IPAuditKindProxy || parsed[0].RawProxy != "socks5://user:p,a;ss@127.0.0.1:10808" || parsed[0].DisplayTarget != "socks5://127.0.0.1:10808" || parsed[0].Label != "Tokyo-Comma" {
		t.Fatalf("comma/semicolon password proxy corrupted: %+v", parsed[0])
	}
	if parsed[1].RawProxy != "socks5://u:p,1@127.0.0.1:10808" || parsed[2].RawProxy != "socks5://u:p;2@127.0.0.1:10809" {
		t.Fatalf("semicolon-separated comma-password proxies corrupted: %+v / %+v", parsed[1], parsed[2])
	}
	if parsed[3].Kind != IPAuditKindIP || parsed[3].Target != "2001:db8::1" {
		t.Fatalf("portless IPv6 URL https://[2001:db8::1] failed to parse: %+v", parsed[3])
	}
	if parsed[4].Kind != IPAuditKindProxy || parsed[4].DisplayTarget != "http://[2001:db8::2]:80" {
		t.Fatalf("portless IPv6 explicit proxy failed to parse: %+v", parsed[4])
	}
}
