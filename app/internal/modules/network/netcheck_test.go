package netcheck

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/kit/devnet"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/drivers/agents"
)

func TestBuiltinTargetsCoverAllCatalogAgents(t *testing.T) {
	cat := registry.Catalog()
	targets := BuiltinTargets(cat)
	if len(targets) < len(cat)+20 {
		t.Fatalf("expected core targets + all 31 catalog agents, got %d", len(targets))
	}
	agentTargetSet := map[string]bool{}
	for _, tg := range targets {
		if tg.Category == CatAgentSite {
			agentTargetSet[tg.AgentID] = true
		}
	}
	for _, spec := range cat {
		if spec.Homepage != "" && !agentTargetSet[spec.ID] {
			t.Errorf("agent %s missing from network probe targets", spec.ID)
		}
	}
}

func TestNormalizeUserTarget(t *testing.T) {
	tg, err := NormalizeUserTarget("api.openai.com")
	if err != nil || tg.URL != "https://api.openai.com" || tg.Category != CatCustom {
		t.Fatalf("unexpected normalized target: %+v err=%v", tg, err)
	}
	if _, err := NormalizeUserTarget("ftp://example.com"); err == nil {
		t.Fatal("expected ftp scheme rejected")
	}
}

func TestRunCheckOfflineDeterministic(t *testing.T) {
	prevLocale := i18n.Active()
	i18n.SetActive("zh-Hans")
	defer i18n.SetActive(prevLocale)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusOK)
		case "/auth":
			w.WriteHeader(http.StatusUnauthorized)
		case "/no-head":
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		case "/slow":
			time.Sleep(350 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	targets := []ProbeTarget{
		{ID: "t-dom", Name: "本地国内模拟", Category: CatDomestic, URL: srv.URL + "/ok"},
		{ID: "t-api", Name: "本地鉴权模拟", Category: CatAIAPI, URL: srv.URL + "/auth"},
		{ID: "t-get", Name: "HEAD回退GET", Category: CatAgentSite, URL: srv.URL + "/no-head", AgentID: "codex"},
		{ID: "t-dup", Name: "同URL去重共享", Category: CatAgentSite, URL: srv.URL + "/no-head", AgentID: "claude"},
		{ID: "t-timeout", Name: "模拟超时", Category: CatGlobal, URL: srv.URL + "/slow"},
	}

	progressHits := 0
	report := RunCheck(context.Background(), targets, Options{
		Mode:          ProxyDirect,
		Timeout:       120 * time.Millisecond,
		Concurrency:   4,
		IncludeExitIP: false,
	}, func(ev ProgressEvent) {
		progressHits = ev.Done
	})

	if progressHits != len(targets) {
		t.Fatalf("expected progress reached %d, got %d", len(targets), progressHits)
	}
	if len(report.Results) != len(targets) {
		t.Fatalf("expected %d results, got %d", len(targets), len(report.Results))
	}

	if report.Results[0].Status != StatusOK || !report.Results[0].Reachable {
		t.Fatalf("expected /ok reachable StatusOK, got %+v", report.Results[0])
	}
	if report.Results[1].Status != StatusAuthOK || !report.Results[1].Reachable {
		t.Fatalf("expected /auth StatusAuthOK reachable, got %+v", report.Results[1])
	}
	if report.Results[2].Status != StatusOK || report.Results[2].StatusCode != 200 {
		t.Fatalf("expected /no-head fallback to GET 200, got %+v", report.Results[2])
	}
	if report.Results[3].Target.AgentID != "claude" || report.Results[3].Status != StatusOK {
		t.Fatalf("expected deduplicated URL mapped to claude result, got %+v", report.Results[3])
	}
	if report.Results[4].Reachable || report.Results[4].Status != StatusFail || report.Results[4].ErrorCode != "timeout" || report.Results[4].ErrorKind != "连接超时" {
		t.Fatalf("expected /slow timeout failure, got %+v", report.Results[4])
	}

	if report.Summary.Reachable != 4 || report.Summary.Failed != 1 {
		t.Fatalf("expected 4 reachable 1 failed, got %+v", report.Summary)
	}
	txt := FormatReport(report)
	if !strings.Contains(txt, "AgentDeck 网络连通性诊断报告") || !strings.Contains(txt, "HEAD回退GET") {
		t.Fatalf("unexpected formatted report: %s", txt)
	}
}

func TestMaskIPPrivacy(t *testing.T) {
	if got := MaskIPPrivacy("203.0.113.45"); got != "203.0.*.*" {
		t.Fatalf("expected masked ipv4, got %q", got)
	}
}

func TestReadOnlyRealNetworkSmoke(t *testing.T) {
	if os.Getenv("AGENT_DECK_REAL_SMOKE") != "1" {
		t.Skip("set AGENT_DECK_REAL_SMOKE=1 for read-only real network check smoke")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	targets := BuiltinTargets(registry.Catalog())
	rep := RunCheck(ctx, targets, Options{
		Mode:          ProxyAuto,
		Timeout:       5 * time.Second,
		Concurrency:   12,
		IncludeExitIP: true,
	}, nil)
	t.Logf("REAL_NET_SMOKE elapsed=%dms proxy=%q(%s) reachable=%d/%d avg=%dms headline=%q",
		rep.ElapsedMs, rep.EffectiveProxy, rep.ProxySource, rep.Summary.Reachable, rep.Summary.Total, rep.Summary.AvgMs, rep.Summary.Headline)
	for _, cat := range AllCategories {
		cs := rep.Summary.ByCategory[cat]
		t.Logf("  CAT %-12s %d/%d avg=%dms failed=%d", cs.Label, cs.Reachable, cs.Total, cs.AvgMs, cs.Failed)
	}
	for _, r := range rep.Results {
		if !r.Reachable {
			t.Logf("  FAIL %-18s %s (%s) %s", r.Target.Name, r.ErrorKind, r.ErrorDetail, r.Target.URL)
		}
	}
}

func TestPendingResultsAndBuildSummaryStreaming(t *testing.T) {
	targets := []ProbeTarget{
		{ID: "dom_1", Name: "Baidu", Category: CatDomestic, URL: "https://www.baidu.com"},
		{ID: "glb_1", Name: "Cloudflare", Category: CatGlobal, URL: "https://www.cloudflare.com"},
		{ID: "ai_1", Name: "OpenAI", Category: CatAIAPI, URL: "https://api.openai.com"},
	}

	// 1. 全部预置为探测中：不得误计为失败，也不得误判为离线
	pending := PendingResults(targets, StatusRunning)
	if len(pending) != 3 {
		t.Fatalf("expected 3 pending results, got %d", len(pending))
	}
	s0 := BuildSummary(pending, "", "direct")
	if s0.Total != 3 || s0.Pending != 3 || s0.Failed != 0 || s0.Reachable != 0 {
		t.Fatalf("unexpected initial pending summary: %+v", s0)
	}
	if s0.ByCategory[CatDomestic].Pending != 1 || s0.ByCategory[CatDomestic].Failed != 0 {
		t.Fatalf("unexpected category pending stats: %+v", s0.ByCategory[CatDomestic])
	}
	if !strings.Contains(FormatReport(CheckReport{Results: pending, Summary: s0}), "[WAIT]") {
		t.Fatalf("expected [WAIT] marker in report while pending")
	}

	// 2. 流式完成 1 条后：Reachable=1、Pending=2、Failed=0
	pending[0] = ProbeResult{
		Target:      targets[0],
		Status:      StatusOK,
		Reachable:   true,
		StatusCode:  200,
		StatusLabel: "200 OK",
		TotalMs:     24,
	}
	s1 := BuildSummary(pending, "http://127.0.0.1:7897", "sys")
	if s1.Reachable != 1 || s1.Pending != 2 || s1.Failed != 0 || s1.AvgMs != 24 {
		t.Fatalf("unexpected streaming summary: %+v", s1)
	}
}

func TestAutoProxyRespectsNoProxyAndWindowsOverride(t *testing.T) {
	// #12 验证 NO_PROXY 与 Windows ProxyOverride 例外规则被严格遵守
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()

	proxyHits := 0
	badProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits++
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer badProxy.Close()

	t.Setenv("HTTP_PROXY", badProxy.URL)
	t.Setenv("HTTPS_PROXY", badProxy.URL)
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")

	rep := RunCheck(context.Background(), []ProbeTarget{
		{ID: "local_1", Name: "Local", Category: CatDomestic, URL: targetSrv.URL},
	}, Options{Mode: ProxyAuto, Timeout: 3 * time.Second}, nil)
	if proxyHits != 0 {
		t.Fatalf("expected NO_PROXY target to bypass proxy, got proxyHits=%d", proxyHits)
	}
	if len(rep.Results) != 1 || !rep.Results[0].Reachable {
		t.Fatalf("expected direct reachability through NO_PROXY bypass, got %+v", rep.Results)
	}

	// 验证 Windows ProxyOverride 规则（<local>、通配符 127.*、*.corp.local、CIDR）
	if !shouldBypassProxy("intranet:8080", "", "<local>") {
		t.Fatal("expected <local> to bypass unqualified hostname")
	}
	if !shouldBypassProxy("127.0.0.1:8080", "", "127.*;*.corp.local") {
		t.Fatal("expected 127.* wildcard to bypass loopback")
	}
	if !shouldBypassProxy("api.corp.local:443", "", "127.*;*.corp.local") {
		t.Fatal("expected *.corp.local wildcard to bypass internal domain")
	}
	if !shouldBypassProxy("10.20.30.40:443", "10.0.0.0/8", "") {
		t.Fatal("expected CIDR 10.0.0.0/8 to bypass private IP")
	}
	if shouldBypassProxy("api.openai.com:443", "localhost,127.0.0.1", "<local>;127.*") {
		t.Fatal("expected external domain NOT to bypass proxy")
	}
}

func TestProxyCredentialsRedactedEverywhere(t *testing.T) {
	// #13 验证代理用户名与密码不会进入诊断摘要、报告或测速报告
	rawProxy := "http://alice:s3cr3tPass@127.0.0.1:7890"
	sum := BuildSummary([]ProbeResult{
		{Target: ProbeTarget{ID: "a", Name: "A", Category: CatGlobal, URL: "https://example.com"}, Status: StatusOK, Reachable: true, TotalMs: 40},
	}, rawProxy, "custom")
	if strings.Contains(sum.Headline, "alice") || strings.Contains(sum.Headline, "s3cr3tPass") {
		t.Fatalf("proxy credentials leaked into summary headline: %q", sum.Headline)
	}
	if strings.Contains(sum.Advice, "alice") || strings.Contains(sum.Advice, "s3cr3tPass") {
		t.Fatalf("proxy credentials leaked into summary advice: %q", sum.Advice)
	}
	repTxt := FormatReport(CheckReport{
		Mode:           ProxyCustom,
		EffectiveProxy: rawProxy,
		Summary:        sum,
	})
	if strings.Contains(repTxt, "alice") || strings.Contains(repTxt, "s3cr3tPass") {
		t.Fatalf("proxy credentials leaked into FormatReport: %q", repTxt)
	}
	spTxt := FormatSpeedReport(SpeedResult{
		NodeName:       "Cloudflare",
		EffectiveProxy: rawProxy,
	})
	if strings.Contains(spTxt, "alice") || strings.Contains(spTxt, "s3cr3tPass") {
		t.Fatalf("proxy credentials leaked into FormatSpeedReport: %q", spTxt)
	}
	dualTxt := FormatDualSpeedReport(DualSpeedComparison{
		NodeName: "Cloudflare",
		Proxy:    SpeedResult{EffectiveProxy: rawProxy},
	})
	if strings.Contains(dualTxt, "alice") || strings.Contains(dualTxt, "s3cr3tPass") {
		t.Fatalf("proxy credentials leaked into FormatDualSpeedReport: %q", dualTxt)
	}
}

func TestCachedReportRelocalizesAfterLanguageSwitch(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)

	// 先在简体中文环境下执行检测并缓存结果
	i18n.SetActive("zh-Hans")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusOK)
		case "/auth":
			w.WriteHeader(http.StatusUnauthorized)
		case "/slow":
			time.Sleep(250 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	targets := []ProbeTarget{
		{ID: "dom-baidu", Name: "Baidu", Category: CatDomestic, URL: srv.URL + "/ok"},
		{ID: "api-openai", Name: "OpenAI API", Category: CatAIAPI, URL: srv.URL + "/auth"},
		{ID: "glb-google", Name: "Google", Category: CatGlobal, URL: srv.URL + "/slow"},
	}
	report := RunCheck(context.Background(), targets, Options{
		Mode:          ProxyDirect,
		Timeout:       80 * time.Millisecond,
		Concurrency:   3,
		IncludeExitIP: false,
	}, nil)

	// 切换为英文而不重跑探测：缓存结果与导出报告必须完全跟随英文，不能残留中文
	i18n.SetActive("en")

	sum := LocalizedSummary(report)
	for _, field := range []string{sum.Headline, sum.Advice} {
		for _, r := range field {
			if r >= 0x4e00 && r <= 0x9fff {
				t.Fatalf("stale Chinese character leaked in LocalizedSummary after switching to en: %q", field)
			}
		}
	}
	if st0 := LocalizedResultStatus(report.Results[0]); !strings.Contains(st0, "Reachable") {
		t.Fatalf("expected English status for /ok, got %q", st0)
	}
	if st1 := LocalizedResultStatus(report.Results[1]); !strings.Contains(st1, "401") || strings.Contains(st1, "鉴权") {
		t.Fatalf("expected English status for /auth, got %q", st1)
	}
	if st2 := LocalizedResultStatus(report.Results[2]); strings.Contains(st2, "超时") {
		t.Fatalf("expected English status for timeout, got %q", st2)
	}
	if det2 := LocalizedResultErrorDetail(report.Results[2]); strings.Contains(det2, "响应") || strings.Contains(det2, "超时") {
		t.Fatalf("expected English error detail for timeout, got %q", det2)
	}
	txt := FormatReport(report)
	if !strings.Contains(txt, "AgentDeck Network Connectivity Diagnostic Report") {
		t.Fatalf("expected English report header, got:\n%s", txt)
	}
	for _, r := range txt {
		if r >= 0x4e00 && r <= 0x9fff {
			t.Fatalf("stale Chinese leaked in FormatReport after switching to en:\n%s", txt)
		}
	}
}

func TestCachedProxyConfigAndInitErrorsRelocalize(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)

	// 1. 中文下执行空自定义代理检测（proxy_config）与非法协议代理初始化（proxy_init）
	i18n.SetActive("zh-Hans")
	targets := []ProbeTarget{{ID: "dom-baidu", Name: "Baidu", Category: CatDomestic, URL: "https://www.baidu.com"}}
	cfgRep := RunCheck(context.Background(), targets, Options{
		Mode:        ProxyCustom,
		CustomProxy: "",
		Timeout:     time.Second,
	}, nil)
	_, cerr := BuildHTTPClient("ftp://127.0.0.1:8080", time.Second)
	if cerr == nil {
		t.Fatalf("expected BuildHTTPClient to reject ftp scheme")
	}
	initRes := ProbeResult{
		Target:    targets[0],
		Status:    StatusFail,
		ErrorCode: "proxy_init",
		ErrorKind: i18n.T("t_net_err_proxy_init"),
		ViaProxy:  "ftp://127.0.0.1:8080",
	}
	AttachLocalizedError(&initRes, cerr)

	// 切换到英文：状态与详情均须实时切换为英文，无中文残留
	i18n.SetActive("en")
	cfgDet := LocalizedResultErrorDetail(cfgRep.Results[0])
	if !strings.Contains(cfgDet, "Invalid custom proxy address") {
		t.Fatalf("expected English proxy_config detail, got %q", cfgDet)
	}
	for _, r := range cfgDet {
		if r >= 0x4e00 && r <= 0x9fff {
			t.Fatalf("stale Chinese in proxy_config detail after switching to en: %q", cfgDet)
		}
	}

	initDet := LocalizedResultErrorDetail(initRes)
	if !strings.Contains(initDet, "Unsupported proxy protocol") || !strings.Contains(initDet, "ftp") {
		t.Fatalf("expected English proxy_init detail with scheme ftp, got %q", initDet)
	}
	for _, r := range initDet {
		if r >= 0x4e00 && r <= 0x9fff {
			t.Fatalf("stale Chinese in proxy_init detail after switching to en: %q", initDet)
		}
	}

	// 2. 兼容无 ErrorDetailKey 的旧快照：proxy_config 兜底也必须切回英文
	legacyCfg := ProbeResult{
		Status:      StatusFail,
		Reachable:   false,
		ErrorCode:   "proxy_config",
		ErrorKind:   "代理配置无效",
		ErrorDetail: "自定义代理地址格式无效，示例：http://127.0.0.1:7890",
	}
	if got := LocalizedResultErrorDetail(legacyCfg); !strings.Contains(got, "Invalid custom proxy address") {
		t.Fatalf("expected legacy proxy_config snapshot detail relocalized, got %q", got)
	}
}

// 复核 #7：带默认端口的 NO_PROXY 规则（如 audit.invalid:443 / :80）必须对省略默认端口的 URL 生效
func TestNoProxyImplicitDefaultPort(t *testing.T) {
	tr := &http.Transport{}
	if err := applyProxyToTransport(tr, &net.Dialer{}, "http://127.0.0.1:7890", "audit.invalid:443,plain.invalid:80", ""); err != nil {
		t.Fatal(err)
	}
	resolver := buildDevNetProxyResolver("http://127.0.0.1:7890", "audit.invalid:443,plain.invalid:80", "")

	cases := []struct {
		rawURL     string
		wantBypass bool
	}{
		{"https://audit.invalid/", true},
		{"https://audit.invalid:443/", true},
		{"https://audit.invalid:8443/", false},
		{"http://audit.invalid/", false},
		{"http://plain.invalid/", true},
		{"http://plain.invalid:80/", true},
		{"https://plain.invalid/", false},
	}
	for _, tc := range cases {
		req, err := http.NewRequest(http.MethodGet, tc.rawURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		p, perr := tr.Proxy(req)
		if perr != nil {
			t.Fatalf("tr.Proxy(%s) error: %v", tc.rawURL, perr)
		}
		gotBypass := p == nil
		if gotBypass != tc.wantBypass {
			t.Fatalf("tr.Proxy(%s) bypass=%v (proxy=%v), want %v", tc.rawURL, gotBypass, p, tc.wantBypass)
		}
		pol, pURL := resolver(req)
		gotDevBypass := pol == devnet.ProxyPolicyDirect && pURL == ""
		if gotDevBypass != tc.wantBypass {
			t.Fatalf("devnet resolver(%s) bypass=%v (policy=%s url=%q), want %v", tc.rawURL, gotDevBypass, pol, pURL, tc.wantBypass)
		}
	}
}

// 复核 #8：命中 NO_PROXY 例外直连的目标不得报告为走代理（单行 ViaProxy 与报告 EffectiveProxy 均反映真实路由）
func TestBypassedDirectProbeNotReportedAsProxied(t *testing.T) {
	directSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer directSrv.Close()

	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer proxySrv.Close()

	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("HTTPS_PROXY", proxySrv.URL)
	t.Setenv("ALL_PROXY", "")
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")

	// 场景 A：全部目标均命中 NO_PROXY 例外直连 -> ViaProxy 与报告 EffectiveProxy 均应为空
	rep := RunCheck(context.Background(), []ProbeTarget{
		{ID: "direct-only", Name: "Local", Category: CatDomestic, URL: directSrv.URL},
	}, Options{Mode: ProxyAuto, Timeout: 2 * time.Second, IncludeExitIP: false}, nil)
	if proxyHits.Load() != 0 {
		t.Fatalf("expected 0 proxy hits for bypassed target, got %d", proxyHits.Load())
	}
	if len(rep.Results) != 1 || !rep.Results[0].Reachable {
		t.Fatalf("expected reachable direct result, got %+v", rep.Results)
	}
	if rep.Results[0].ViaProxy != "" || rep.EffectiveProxy != "" || rep.ProxySource != "direct" {
		t.Fatalf("bypassed direct request reported as proxied: row.ViaProxy=%q report.EffectiveProxy=%q source=%q",
			rep.Results[0].ViaProxy, rep.EffectiveProxy, rep.ProxySource)
	}

	// 场景 B：混合场景（1 个直连绕过 + 1 个真实走代理）-> 绕过行 ViaProxy 为空，代理行与报告准确标出代理
	repMixed := RunCheck(context.Background(), []ProbeTarget{
		{ID: "direct-row", Name: "Direct", Category: CatDomestic, URL: directSrv.URL},
		{ID: "proxied-row", Name: "Proxied", Category: CatGlobal, URL: "http://via-proxy.invalid/check"},
	}, Options{Mode: ProxyAuto, Timeout: 2 * time.Second, IncludeExitIP: false}, nil)
	if proxyHits.Load() == 0 {
		t.Fatalf("expected proxied target to hit proxy server")
	}
	if repMixed.Results[0].ViaProxy != "" {
		t.Fatalf("expected bypassed row ViaProxy empty, got %q", repMixed.Results[0].ViaProxy)
	}
	if repMixed.Results[1].ViaProxy != proxySrv.URL {
		t.Fatalf("expected proxied row ViaProxy=%q, got %q", proxySrv.URL, repMixed.Results[1].ViaProxy)
	}
	if repMixed.EffectiveProxy != proxySrv.URL {
		t.Fatalf("expected mixed report EffectiveProxy=%q, got %q", proxySrv.URL, repMixed.EffectiveProxy)
	}
}

// 复核 #2：旧格式快照含行级 ViaProxy / ErrorDetail / ErrorDetailArgs 明文代理密码时，展示与清洗层一律脱敏
func TestLegacySnapshotResultErrorDetailRedactsCredentials(t *testing.T) {
	secret := "s3cr3t_legacy_pw"
	rawProxy := "http://audit:" + secret + "@127.0.0.1:7890"

	cases := []ProbeResult{
		{
			Status:      StatusFail,
			ErrorCode:   "proxy",
			ViaProxy:    rawProxy,
			ErrorDetail: "proxy unreachable: " + rawProxy,
		},
		{
			Status:      StatusFail,
			ErrorCode:   "conn_refused",
			ViaProxy:    rawProxy,
			ErrorDetail: "dial tcp via " + rawProxy + ": connection refused",
			StatusLabel: "failed via " + rawProxy,
		},
		{
			Status:          StatusFail,
			ErrorCode:       "proxy_init",
			ViaProxy:        rawProxy,
			ErrorDetailKey:  "t_err_net_proxy_parse_failed",
			ErrorDetailArgs: map[string]string{"proxy": rawProxy},
			ErrorCause:      "parse " + rawProxy + ": bad",
		},
	}
	for i, c := range cases {
		if det := LocalizedResultErrorDetail(c); strings.Contains(det, secret) || strings.Contains(det, "audit:") {
			t.Fatalf("case %d: LocalizedResultErrorDetail leaked credentials: %q", i, det)
		}
		if st := LocalizedResultStatus(c); strings.Contains(st, secret) || strings.Contains(st, "audit:") {
			t.Fatalf("case %d: LocalizedResultStatus leaked credentials: %q", i, st)
		}
		clean := SanitizeProbeResult(c)
		if strings.Contains(clean.ViaProxy, secret) || strings.Contains(clean.ErrorDetail, secret) ||
			strings.Contains(clean.ErrorCause, secret) || strings.Contains(clean.StatusLabel, secret) {
			t.Fatalf("case %d: SanitizeProbeResult left credentials: %+v", i, clean)
		}
		for k, v := range clean.ErrorDetailArgs {
			if strings.Contains(v, secret) {
				t.Fatalf("case %d: SanitizeProbeResult left credentials in arg %s=%q", i, k, v)
			}
		}
	}
}
