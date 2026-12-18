package netcheck

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/sysnet"
)

func auditFixtureResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{
		Request: r, StatusCode: status, Header: make(http.Header),
		ContentLength: int64(len(body)), Body: io.NopCloser(strings.NewReader(body)),
	}
}

func TestIPAuditServiceMustConfirmAddress(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ep := IPAuditEndpoints{
		CFTraceURL: "https://trace.test/", FallbackIPURL: "https://echo.test/",
		YouTubePremiumURL: "https://yt.test/premium", GoogleCheckURL: "https://google.test/",
		IPInfoFmt: "https://info.test/%s",
	}
	adapters := func() ([]sysnet.LocalAdapterInfo, error) { return nil, nil }
	for _, proxy := range []string{"", "http://1.1.1.1:8080"} {
		mode := ProxyDirect
		if proxy != "" {
			mode = ProxyCustom
		}
		client := &http.Client{Transport: serviceAuditTransport(func(r *http.Request) (*http.Response, error) {
			recordProxyRoute(r.Context(), proxy != "", proxy)
			var body string
			switch r.URL.Host {
			case "trace.test":
				body = "ip=1.1.1.1\nloc=US\ncolo=SFO"
			case "echo.test":
				body = "1.1.1.1"
			case "yt.test":
				body = `{"INNERTUBE_CONTEXT_GL":"CN","ip":"1.1.1.1"}`
			case "google.test":
				resp := auditFixtureResponse(r, http.StatusFound, "")
				resp.Header.Set("Location", "https://www.google.cn/")
				return resp, nil
			case "info.test":
				body = `{"ip":"1.1.1.1","country":"US"}`
			default:
				t.Errorf("unexpected endpoint %q", r.URL.Host)
			}
			return auditFixtureResponse(r, 200, body), nil
		})}
		echo := probeDualExitIPViaClient(ctx, client, ep)
		if !echo.DualMatched || echo.SplitDetected {
			t.Fatal("expected matching independent IP echoes")
		}
		row := AuditSingleIPTarget(ctx, IPAuditInput{Kind: IPAuditKindCurrentExit}, IPAuditOptions{
			Mode: mode, CustomProxy: proxy, Client: client, Endpoints: ep, AdaptersFunc: adapters,
		})
		card := RunExitAudit(ctx, ExitAuditOptions{
			Mode: mode, CustomProxy: proxy, Client: client, IPAuditEndpoints: ep, AdaptersFunc: adapters,
		}, nil)
		if row.SameExitProven || card.SameExitProven || row.Status != CNSendSuspected || row.ReasonCode != "channel_google_cn_unproven_exit" || card.CNSendStatus != row.Status || card.CNSendReasonCode != row.ReasonCode {
			t.Fatalf("inconsistent or overstated attribution, row=%+v card=%+v", row, card)
		}
		report := FormatIPAuditReport([]IPAuditResult{row}, false)
		if !strings.Contains(report, "same_exit_proven=false") || !strings.Contains(report, "reason="+row.ReasonCode) {
			t.Fatalf("missing evidence in report %s", report)
		}
	}
}

func TestIPAuditEvidenceBelongsToReportingService(t *testing.T) {
	t.Parallel()
	ip := netip.MustParseAddr("1.1.1.1")
	other := netip.MustParseAddr("8.8.8.8")
	route := probeRouteObservation{Attempted: true, Decided: true}
	echo := dualExitProbeResult{PrimaryIP: ip.String(), DualMatched: true, CFRoute: route, AltRoute: route}
	ev := CNSendEvidence{IP: ip.String(), LiveMode: true, SameExitProven: true, Sources: []GeoSourceVerdict{
		{Source: "ipinfo", CountryCode: "US"}, {Source: "cloudflare", CountryCode: "US"},
	}}
	for _, tc := range []struct {
		google GoogleExitProbeResult
		want   bool
	}{
		{GoogleExitProbeResult{YouTubeGL: "CN", gObservedIP: ip}, false},
		{GoogleExitProbeResult{GoogleRegion: "CN", ytObservedIP: ip}, false},
		{GoogleExitProbeResult{YouTubeGL: "CN", ytObservedIP: other}, false},
		{GoogleExitProbeResult{YouTubeGL: "CN", GoogleRegion: "CN", ytObservedIP: ip, gObservedIP: other}, false},
		{GoogleExitProbeResult{GoogleRegion: "CN", gObservedIP: ip}, true},
		{GoogleExitProbeResult{YouTubeGL: "CN", ytObservedIP: netip.MustParseAddr("::ffff:1.1.1.1")}, true},
	} {
		g := tc.google
		g.gRoute, g.ytRoute = route, route
		same, split := assessSameExitEvidence(echo, g, "", "", "", false, true)
		ev.Google = g
		status, _, _ := EvaluateCNSendVerdict(ev)
		if split || same != tc.want || (status == CNSendConfirmed) != tc.want || (!tc.want && status != CNSendSuspected) {
			t.Errorf("unexpected service evidence %+v same=%v split=%v status=%s", g, same, split, status)
		}
	}
	ev.Google = GoogleExitProbeResult{YouTubeGL: "CN", ytObservedIP: ip, ytRoute: route}
	if same, _ := assessSameExitEvidence(echo, ev.Google, "", "", "", false, true); same {
		t.Error("untracked route confirmed")
	}
	ev.Sources[1] = ev.Sources[0]
	if status, _, _ := EvaluateCNSendVerdict(ev); status != CNSendSuspected {
		t.Fatalf("duplicate sources counted twice, status=%s", status)
	}
}

func TestIPAuditRejectsInvalidEchoes(t *testing.T) {
	t.Parallel()
	const trace = "ip=1.1.1.1\nloc=US\ncolo=SFO"
	for _, tc := range []struct {
		code  int
		body  string
		short bool
	}{
		{403, trace, false}, {200, trace, true}, {200, trace + strings.Repeat(" ", 4096), false},
		{200, "ip=192.0.2.1\nloc=US\ncolo=SFO", false}, {200, "loc=US\ncolo=SFO", false},
	} {
		client := &http.Client{Transport: serviceAuditTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "alt.test" {
				return auditFixtureResponse(r, 200, "8.8.8.8"), nil
			}
			resp := auditFixtureResponse(r, tc.code, tc.body)
			if tc.short {
				resp.ContentLength++
			}
			return resp, nil
		})}
		ep := IPAuditEndpoints{CFTraceURL: "https://trace.test/", FallbackIPURL: "https://alt.test/"}
		out := probeDualExitIPViaClient(context.Background(), client, ep)
		if out.PrimaryIP != "8.8.8.8" || out.DualMatched || out.SplitDetected || out.CFLoc != "" || out.CFColo != "" {
			t.Errorf("invalid trace affected alternate IP: %+v", out)
		}
	}
}

func TestIPAuditConsensusAndGeography(t *testing.T) {
	t.Parallel()
	geo := []GeoSourceVerdict{{Source: "ipwhois", CountryCode: "CN", City: "Shanghai"}, {Source: "ipinfo", CountryCode: "JP", City: "Tokyo"}, {Source: "rdap", CountryCode: "CN"}, {Source: "cloudflare", CountryCode: "JP"}}
	ev := CNSendEvidence{IP: "1.1.1.1", LiveMode: true, Sources: geo, Google: GoogleExitProbeResult{YouTubeGL: "CN"}}
	status, _, cc := EvaluateCNSendVerdict(ev)
	if status != CNSendSuspected || cc != "JP" {
		t.Fatalf("registration overrode location evidence, got %q %q", status, cc)
	}
	pt := GeoPoint{IP: ev.IP, Country: "China", CountryCode: "CN", Region: "Shanghai", City: "Shanghai", Lat: 31, Lon: 121, Resolved: true}
	mergeExitGeo(&pt, multiSourceGeoBundle{Sources: geo}, cc)
	if pt.CountryCode != "JP" || pt.Country != "" || pt.Region != "" || pt.City != "Tokyo" || pt.HasCoords() || pt.Lat != 0 || pt.Lon != 0 || pt.IP != ev.IP {
		t.Fatalf("stale geolocation: %+v", pt)
	}
	pt = GeoPoint{IP: ev.IP, CountryCode: "JP", City: "Osaka", Lat: 34, Lon: 135, Resolved: true}
	mergeExitGeo(&pt, multiSourceGeoBundle{Sources: geo}, cc)
	if pt.City != "Osaka" || !pt.HasCoords() {
		t.Fatalf("wrong city for existing coordinates: %+v", pt)
	}
}

func TestIPAuditOfflineBoundaries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var calls atomic.Int32
	client := &http.Client{Transport: serviceAuditTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return auditFixtureResponse(r, 200, ""), nil
	})}
	opts := IPAuditOptions{Mode: ProxyDirect, Client: client}
	for _, ip := range []string{"192.88.99.2", "64:ff9b:1::1", "100:0:0:1::1", "5f00::1", "::ffff:192.88.99.2"} {
		opts.Endpoints.IPInfoFmt = "https://info.test/%s"
		row := AuditSingleIPTarget(ctx, IPAuditInput{Kind: IPAuditKindIP, Target: ip}, opts)
		if row.Status != CNSendPrivate {
			t.Errorf("reserved address %q was queried", ip)
		}
	}
	row := AuditSingleIPTarget(ctx, IPAuditInput{Kind: IPAuditKindDomain, Target: "localhost"}, opts)
	if row.ResolvedIP != "" || row.ReasonCode != "dns_failed" {
		t.Errorf("injected client used system resolver: %+v", row)
	}
	opts = IPAuditOptions{Mode: ProxyDirect, ProxyClientBuild: func(string, time.Duration) (*http.Client, error) { return client, nil }}
	_ = AuditSingleIPTarget(ctx, IPAuditInput{Kind: IPAuditKindProxy, RawProxy: "http://proxy.test:8080"}, opts)
	for _, o := range []ExitAuditOptions{{Mode: ProxyDirect, Client: client}, {Mode: ProxyDirect, DirectClient: client}} {
		rep := RunExitAudit(ctx, o, NewGeoResolver(nil))
		if rep.GlobalExit.IP != "" || rep.DomesticExit.IP != "" || len(rep.AIServices) != 0 {
			t.Fatalf("unexpected offline result %+v", rep)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("implicit remote calls: %d", calls.Load())
	}
	fallback := &http.Client{Transport: serviceAuditTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "echo.test" {
			t.Errorf("unexpected fallback endpoint %s", r.URL.Host)
		}
		return auditFixtureResponse(r, 200, "38.147.160.22"), nil
	})}
	rep := RunExitAudit(ctx, ExitAuditOptions{Mode: ProxyDirect, Client: fallback, IPAuditEndpoints: IPAuditEndpoints{FallbackIPURL: "https://echo.test/"}}, NewGeoResolver(nil))
	if rep.GlobalExit.IP != "38.147.160.22" || rep.SameExitProven {
		t.Fatal("invalid single echo result")
	}
}

func TestIPAuditRejectsUnrelatedGeoAndRedirects(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	client := &http.Client{Transport: serviceAuditTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "info.test", "who.test", "sb.test":
			return auditFixtureResponse(r, 200, `{"ip":"8.8.8.8","country":"US","country_code":"US","success":true}`), nil
		case "yt.test", "rdap.test", "dns.test":
			resp := auditFixtureResponse(r, 302, "")
			resp.Header.Set("Location", "https://other.test/result")
			return resp, nil
		default:
			t.Errorf("followed off-origin redirect %s", r.URL)
			return auditFixtureResponse(r, 200, `{"country":"US","INNERTUBE_CONTEXT_GL":"CN"}`), nil
		}
	})}
	ep := IPAuditEndpoints{
		IPWhoisFmt: "https://who.test/%s", IPInfoFmt: "https://info.test/%s", IPSBFmt: "https://sb.test/%s", RDAPFmt: "https://rdap.test/%s",
		YouTubePremiumURL: "https://yt.test/premium", DoHURL: "https://dns.test/resolve",
	}
	bundle := QueryMultiSourceGeo(ctx, client, "1.1.1.1", ep, nil)
	if len(bundle.Sources) > 0 {
		t.Fatalf("accepted unrelated IP or redirect: %+v", bundle)
	}
	if g := ProbeGoogleExitRegion(ctx, client, ep); g.YouTubeGL != "" {
		t.Fatalf("unrelated location %q", g.YouTubeGL)
	}
	if _, err := lookupIPViaDoH(ctx, client, ep.DoHURL, "example.test"); err == nil {
		t.Error("unexpected DoH redirect")
	}
	diagnostic, err := BuildHTTPClientWithBypass("", "", "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer diagnostic.CloseIdleConnections()
	rdap := cloneClientWithSafeRedirects(diagnostic, "https://rdap.org/ip/1.1.1.1", 3)
	for _, tc := range []struct {
		dest string
		ok   bool
	}{
		{"https://rdap.apnic.net/ip/1.1.1.1", true},
		{"https://rdap.apnic.net.other.test/ip/1.1.1.1", false},
		{"https://rdap.apnic.net:8443/ip/1.1.1.1", false},
		{"https://localhost/ip/1.1.1.1", false},
		{"http://rdap.apnic.net/ip/1.1.1.1", false},
	} {
		req, err := http.NewRequest(http.MethodGet, tc.dest, nil)
		if err != nil || (rdap.CheckRedirect(req, nil) == nil) != tc.ok {
			t.Errorf("redirect policy for %q", tc.dest)
		}
	}
}

func TestIPAuditCredentialBoundaries(t *testing.T) {
	t.Parallel()
	for _, password := range []string{"Secret,part", "Secret;part", "Secret,;n=1", "Se'cret"} {
		raw := "1.1.1.1 alice:" + password + "@host.test:8080,8.8.8.8,proxy:alice:" + password + "@proxy.test:8080"
		in, stats := ParseBatchIPTargets(raw)
		if stats.ProxyCount != 1 || stats.IPCount != 2 || len(in) != 3 || in[2].RawProxy != "http://alice:"+password+"@proxy.test:8080" {
			t.Errorf("credential delimiters damaged target list: %+v", stats)
			continue
		}
		out := FormatIPAuditReport(PendingIPAuditResults(in), false)
		if strings.Contains(out, "alice") || strings.Contains(out, "Secret") || strings.Contains(out, "part") {
			t.Error("partial credentials leaked")
		}
	}
}

func TestIPAuditPremiumSignalsAndDoH(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		"<script>const promo='Get YouTube Premium'</script>",
		"<title>Get YouTube Premium</title><button>Try it free</button>",
		"<nav><button>Get YouTube Premium</button></nav>",
		"<button disabled>Get YouTube Premium</button>",
		"<button aria-disabled=true>Try YouTube Premium</button>",
		"<p>YouTube Premium</p><button>Try it free</button>",
		"<script>var copy='YouTube Premium is not available in your country'</script>",
		"<a>Get YouTube Premium</a>",
	} {
		gl, premium, captcha := ParseYouTubePremiumSignal(200, "", "", `{"INNERTUBE_CONTEXT_GL":"US"}`+body)
		if gl != "US" || premium != nil || captcha {
			t.Errorf("inconclusive markup accepted: %s", body)
		}
	}
	if gl, _, _ := ParseYouTubePremiumSignal(200, "", "", `{"unrelated":{"GL":"CN"}}`); gl != "" {
		t.Error("generic GL field used as region")
	}
	if gl, _ := ParseGoogleHomeSignal(304, "https://google.cn/", ""); gl != "" {
		t.Error("non-redirect provided a region")
	}
	for _, body := range []string{
		`{"Status":3,"Answer":[{"type":1,"data":"1.1.1.1"}]}`,
		`{"TC":true,"Answer":[{"type":1,"data":"1.1.1.1"}]}`,
		`{"Answer":[{"type":28,"data":"1.1.1.1"}]}`,
		`{"Answer":[{"type":1,"data":"2606:4700:4700::1111"}]}`,
	} {
		client := &http.Client{Transport: serviceAuditTransport(func(r *http.Request) (*http.Response, error) {
			return auditFixtureResponse(r, 200, body), nil
		})}
		if ips, err := lookupIPViaDoH(context.Background(), client, "https://dns.test/", "example.test"); err == nil || len(ips) != 0 {
			t.Errorf("bad DoH response accepted: %s", body)
		}
	}
}

func TestIPAuditDelimitedTargetsAndEmbeddedSecrets(t *testing.T) {
	t.Parallel()
	raw := "1.1.1.1,\n;8.8.8.8;\n9.9.9.9,socks5://alice:Se,c;re=t@proxy.example:1080;proxy:https://bob:password@other.example:443,\n"
	items, summary := ParseBatchIPTargets(raw)
	if len(items) != 5 || summary.Invalid != 0 || summary.ProxyCount != 2 || !strings.Contains(items[3].RawProxy, "Se,c;re=t") {
		t.Fatalf("mixed delimiters changed targets: %+v", summary)
	}
	for _, label := range []string{"server=alice:Secret=@proxy.test:8080?key=abc#x", "alice:Sec=ret@proxy.test:3128", "http://alice:Sec'ret@proxy.test:8080?key=abc"} {
		clean := SanitizeAuditLabel(label)
		if strings.Contains(clean, "alice") || strings.Contains(clean, "Sec") || strings.Contains(clean, "abc") || !strings.Contains(clean, "proxy.test") {
			t.Errorf("credential redaction failed: %q", clean)
		}
	}
	rows := PendingIPAuditResults(items)
	rows[0].Input.Label = "node_38.147.160.22 v6:2606:4700:1:2:3:4:5:6 alice:Secret=@proxy.test:8080?key=abc#x"
	for _, out := range []string{FormatIPAuditReport(rows, true), FormatIPAuditCSV(rows, true)} {
		for _, secret := range []string{"38.147.160.22", "2606:4700:1:2:3:4:5:6", "Secret", "alice", "Se,c", "password", "key=abc"} {
			if strings.Contains(out, secret) {
				t.Fatalf("redaction failed for %q in %s", secret, out)
			}
		}
	}
	b, err := json.Marshal(items)
	if err != nil || strings.Contains(string(b), "alice") || strings.Contains(string(b), "password") {
		t.Error("proxy credentials serialized")
	}
}

func BenchmarkSplitIPAuditLine(b *testing.B) {
	line := strings.Repeat("1.1.1.1,socks5://alice:a,b;c@host.test:1080;", 500)
	b.SetBytes(int64(len(line)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if got := len(splitDelimitedLine(line)); got != 1000 {
			b.Fatal(got)
		}
	}
}
