package netcheck

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/sysnet"
)

type memGeoCache struct {
	data map[string][]byte
	gets atomic.Int32
}

func (m *memGeoCache) Get(key string) ([]byte, bool) {
	m.gets.Add(1)
	v, ok := m.data[key]
	return v, ok
}

func (m *memGeoCache) Put(key string, val []byte) {
	if m.data == nil {
		m.data = map[string][]byte{}
	}
	m.data[key] = append([]byte(nil), val...)
}

func TestWorldMapPolygonsAndDotMatrixAndGreatCircle(t *testing.T) {
	if len(WorldLandPolygons) < 20 {
		t.Fatalf("expected >=20 offline world polygons, got %d", len(WorldLandPolygons))
	}
	dots := WorldDotMatrix()
	if len(dots) < 800 {
		t.Fatalf("expected rich cyber dot-matrix world points (>=800), got %d", len(dots))
	}
	edgeCount := 0
	for _, d := range dots {
		if d.Edge {
			edgeCount++
		}
	}
	if edgeCount == 0 || edgeCount == len(dots) {
		t.Fatalf("expected mix of edge and interior dots, got edge=%d total=%d", edgeCount, len(dots))
	}

	// 验证跨太平洋（上海 -> 旧金山）大圆弧自动拆段避免横穿地图折返
	segs := GreatCircleArcPoints(MapCoord{Lon: 121.47, Lat: 31.23}, MapCoord{Lon: -122.42, Lat: 37.77}, 36)
	if len(segs) < 2 {
		t.Fatalf("expected trans-pacific great circle arc to split across dateline, got %d segment(s)", len(segs))
	}
	dist := HaversineDistanceKm(MapCoord{Lon: 121.47, Lat: 31.23}, MapCoord{Lon: -122.42, Lat: 37.77})
	if dist < 9000 || dist > 10500 {
		t.Fatalf("unexpected Shanghai-SF distance: %.1f km", dist)
	}
}

func TestGeoResolverOfflineBatchAndCache(t *testing.T) {
	cache := &memGeoCache{}
	resolver := NewGeoResolver(cache)
	anchor := GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", CountryCode: "CN", Resolved: true}

	// 私网与 Fake-IP 严格锚定本地不发公网请求
	lan := resolver.LookupOffline("192.168.1.1", anchor)
	if !lan.HasCoords() || lan.NetworkType != "local" || lan.Lat != anchor.Lat {
		t.Fatalf("unexpected LAN geo point: %+v", lan)
	}
	fake := resolver.LookupOffline("198.18.0.14", anchor)
	if fake.NetworkType != "proxy" || fake.RouteTag != "Proxy TUN" {
		t.Fatalf("unexpected Fake-IP geo point: %+v", fake)
	}

	// 骨干路线分类校验
	if tag := ClassifyRouteTag("59.43.188.1", "AS4809", "China Telecom", ""); tag != "CN2 GIA" {
		t.Fatalf("expected CN2 GIA, got %q", tag)
	}
	if tag := ClassifyRouteTag("202.97.50.1", "AS4134", "", ""); tag != "CT 163" {
		t.Fatalf("expected CT 163, got %q", tag)
	}
	if tag := ClassifyRouteTag("218.105.2.1", "AS9929", "", ""); tag != "CU 9929" {
		t.Fatalf("expected CU 9929, got %q", tag)
	}
	if tag := ClassifyRouteTag("223.120.2.1", "AS58453", "", ""); tag != "CMI" {
		t.Fatalf("expected CMI, got %q", tag)
	}

	// Cloudflare Colo 离线秒查
	if nrt, ok := LookupCloudflareColo("NRT"); !ok || nrt.City != "Tokyo" || nrt.CountryCode != "JP" {
		t.Fatalf("unexpected NRT colo lookup: ok=%v pt=%+v", ok, nrt)
	}

	// Mock 在线批量 GeoIP 并校验持久化缓存命中
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		resp := []geoBatchRow{
			{
				Status: "success", Query: "45.32.10.1", Country: "Japan", CountryCode: "JP",
				City: "Tokyo", Lat: 35.68, Lon: 139.69, ISP: "Vultr", Org: "Vultr Holdings", AS: "AS20473 Vultr", Hosting: true,
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()
	resolver.baseURLs.batchHTTPS = srv.URL
	resolver.baseURLs.ipWhoisFmt = ""
	resolver.baseURLs.ipInfoFmt = ""

	res1 := resolver.ResolveBatch(context.Background(), srv.Client(), []string{"45.32.10.1", "192.168.1.1"}, anchor)
	pt := res1["45.32.10.1"]
	if !pt.HasCoords() || pt.City != "Tokyo" || pt.ASN != "AS20473" || pt.RouteTag != "Vultr" || hits != 1 {
		t.Fatalf("unexpected online batch result: pt=%+v hits=%d", pt, hits)
	}

	// 新建实例挂载同一 cache，第二次查询必须 0 联网直接命中缓存
	resolver2 := NewGeoResolver(cache)
	resolver2.baseURLs.batchHTTPS = srv.URL
	resolver2.baseURLs.ipWhoisFmt = ""
	resolver2.baseURLs.ipInfoFmt = ""
	res2 := resolver2.ResolveBatch(context.Background(), srv.Client(), []string{"45.32.10.1"}, anchor)
	if res2["45.32.10.1"].Source != "cache" || hits != 1 {
		t.Fatalf("expected second lookup to hit persistent cache without extra HTTP calls: pt=%+v hits=%d", res2["45.32.10.1"], hits)
	}
}

func TestRunRouteTraceAndMTRStats(t *testing.T) {
	resolver := NewGeoResolver(nil)
	resolver.baseURLs = geoEndpointConfig{} // 禁用测试外网访问
	anchor := GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", CountryCode: "CN", Resolved: true}

	updates := 0
	sess := RunRouteTrace(context.Background(), RouteTraceOptions{
		Target:        "api.openai.com",
		Mode:          ProxyDirect,
		MaxHops:       8,
		MaxRounds:     2,
		RoundInterval: 5 * time.Millisecond,
		HopTimeout:    200 * time.Millisecond,
		Origin:        anchor,
		ResolveFunc: func(_ context.Context, _ string) (sysnet.TraceTargetResolution, error) {
			return sysnet.TraceTargetResolution{
				Input: "api.openai.com", Host: "api.openai.com", Port: 443, ResolvedIP: "104.18.7.192",
			}, nil
		},
		ReverseDNSFunc: func(_ context.Context, ip string) string {
			if ip == "59.43.188.1" {
				return "cn2-shanghai.chinatelecom.cn"
			}
			return ""
		},
		ProbeHopFunc: func(_ context.Context, _ string, ttl int, _ time.Duration) sysnet.TraceHopProbe {
			switch ttl {
			case 1:
				return sysnet.TraceHopProbe{TTL: 1, IP: "192.168.1.1", RTTMs: 1.2, Proto: "icmp"}
			case 2:
				return sysnet.TraceHopProbe{TTL: 2, IP: "59.43.188.1", RTTMs: 14.5, Proto: "icmp"}
			case 3:
				return sysnet.TraceHopProbe{TTL: 3, Timeout: true, Proto: "icmp"}
			case 4:
				return sysnet.TraceHopProbe{TTL: 4, IP: "104.18.7.192", RTTMs: 128.4, Reached: true, Proto: "icmp"}
			default:
				return sysnet.TraceHopProbe{TTL: ttl, Timeout: true, Proto: "icmp"}
			}
		},
	}, resolver, func(_ RouteTraceSession) {
		updates++
	})

	if !sess.Reached || len(sess.Hops) != 4 || sess.Rounds != 2 {
		t.Fatalf("unexpected route trace session: reached=%v hops=%d rounds=%d", sess.Reached, len(sess.Hops), sess.Rounds)
	}
	if sess.PrimaryRoute != "CN2 GIA" {
		t.Fatalf("expected PrimaryRoute=CN2 GIA, got %q", sess.PrimaryRoute)
	}
	if sess.Hops[2].LossPct != 100 || sess.Hops[3].LossPct != 0 || !sess.Hops[3].IsTarget {
		t.Fatalf("unexpected hop loss/target stats: hop3=%+v hop4=%+v", sess.Hops[2], sess.Hops[3])
	}
	if updates < 2 {
		t.Fatalf("expected streaming updates during trace, got %d", updates)
	}
	report := FormatRouteTraceReport(sess)
	if !strings.Contains(report, "CN2 GIA") || !strings.Contains(report, "104.18.7.192") {
		t.Fatalf("unexpected formatted report:\n%s", report)
	}
}

func TestEvaluateDNSLeakStatus(t *testing.T) {
	// Fake-IP 仅能证明本机返回了合成地址，不能证明代理上游 DNS 出口未泄漏，绝不能判为 safe
	fakeRes := []sysnet.DNSCompareResult{
		{ServerID: "system", IPs: []string{"198.18.0.14"}, Suspicious: true},
		{ServerID: "cloudflare", IPs: []string{"104.18.7.192"}},
	}
	fake, status := EvaluateDNSLeakStatus(fakeRes, true)
	if !fake || status != "unverified" {
		t.Fatalf("Fake-IP without upstream egress proof must be unverified (never safe): fake=%v status=%q", fake, status)
	}
	fakeNoProxy, statusNoProxy := EvaluateDNSLeakStatus(fakeRes, false)
	if !fakeNoProxy || statusNoProxy != "unverified" {
		t.Fatalf("Fake-IP without proxy flag must also be unverified: fake=%v status=%q", fakeNoProxy, statusNoProxy)
	}

	leakRes := []sysnet.DNSCompareResult{
		{ServerID: "system", IPs: []string{"1.2.3.4"}, Suspicious: true},
		{ServerID: "cloudflare", IPs: []string{"104.18.7.192"}},
	}
	fake2, status2 := EvaluateDNSLeakStatus(leakRes, true)
	if fake2 || status2 != "possible_leak" {
		t.Fatalf("divergent non-Fake-IP under proxy must warn possible_leak: fake=%v status=%q", fake2, status2)
	}

	cleanDirect := []sysnet.DNSCompareResult{
		{ServerID: "system", IPs: []string{"104.18.7.192"}, Suspicious: false},
		{ServerID: "cloudflare", IPs: []string{"104.18.7.192"}},
	}
	_, status3 := EvaluateDNSLeakStatus(cleanDirect, false)
	if status3 != "direct" {
		t.Fatalf("expected clean direct status, got %q", status3)
	}

	// 仅返回一个普通系统 DNS 结果（无任何公网对照成功）绝不能判为 safe 或 direct
	singleSystemOnly := []sysnet.DNSCompareResult{
		{ServerID: "system", IPs: []string{"104.18.7.192"}, Suspicious: false},
		{ServerID: "cloudflare", Error: "timeout"},
	}
	if _, st := EvaluateDNSLeakStatus(singleSystemOnly, true); st != "unverified" {
		t.Fatalf("single system DNS result under proxy must be unverified, got %q", st)
	}
	if _, st := EvaluateDNSLeakStatus(singleSystemOnly, false); st != "unverified" {
		t.Fatalf("single system DNS result without peers must be unverified, got %q", st)
	}

	// 代理开启但非 Fake-IP 时，即便系统 DNS 与公网一致也无法证明未绕过代理出口，必须返回 unverified 而非 safe
	if _, st := EvaluateDNSLeakStatus(cleanDirect, true); st != "unverified" {
		t.Fatalf("non-Fake-IP under proxy must be unverified instead of safe, got %q", st)
	}
}

func TestFakeIPRouteTraceHonestSyntheticHopsAndContinuousMTR(t *testing.T) {
	resolver := NewGeoResolver(nil)
	resolver.baseURLs = geoEndpointConfig{}
	anchor := GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", CountryCode: "CN", Resolved: true}
	proxyExit := GeoPoint{IP: "103.152.220.44", Lat: 35.68, Lon: 139.69, City: "Tokyo", CountryCode: "JP", Resolved: true}

	var tcpCalls atomic.Int32
	sess := RunRouteTrace(context.Background(), RouteTraceOptions{
		Target:        "api.openai.com",
		Mode:          ProxyDirect,
		Continuous:    true,
		MaxRounds:     3,
		RoundInterval: 5 * time.Millisecond,
		HopTimeout:    200 * time.Millisecond,
		Origin:        anchor,
		ProxyExit:     &proxyExit,
		ResolveFunc: func(_ context.Context, _ string) (sysnet.TraceTargetResolution, error) {
			return sysnet.TraceTargetResolution{
				Input: "api.openai.com", Host: "api.openai.com", Port: 443, ResolvedIP: "198.18.0.14",
			}, nil
		},
		ProbeTCPFunc: func(_ context.Context, _ string, _ int, ttl int, _ time.Duration) sysnet.TraceHopProbe {
			n := tcpCalls.Add(1)
			return sysnet.TraceHopProbe{
				TTL: ttl, IP: "198.18.0.14", RTTMs: float64(50 + n*5), Reached: true, Proto: "tcp",
			}
		},
	}, resolver, nil)

	if sess.Rounds != 3 || tcpCalls.Load() != 3 {
		t.Fatalf("expected Fake-IP continuous MTR to run 3 rounds, got rounds=%d tcpCalls=%d", sess.Rounds, tcpCalls.Load())
	}
	if len(sess.Hops) != 3 {
		t.Fatalf("expected 3 hops (TUN, Proxy Exit, Target), got %d", len(sess.Hops))
	}
	for _, h := range sess.Hops[:2] {
		if !h.Synthetic || h.Sent != 0 || h.Received != 0 || h.AvgMs != 0 || h.LastMs != 0 {
			t.Fatalf("synthetic hop must not fabricate RTT/packet counts: %+v", h)
		}
	}
	targetHop := sess.Hops[2]
	if targetHop.Synthetic || targetHop.Sent != 3 || targetHop.Received != 3 || !targetHop.IsTarget || targetHop.Proto != "tcp" {
		t.Fatalf("unexpected target hop stats: %+v", targetHop)
	}
}

func TestRouteTraceHonorsExplicitProxyAndRejectsInvalidProxy(t *testing.T) {
	resolver := NewGeoResolver(nil)
	resolver.baseURLs = geoEndpointConfig{}
	anchor := GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", CountryCode: "CN", Resolved: true}

	// 1. 无效自定义代理必须报错中止且 0 探针发送
	var icmpCalls, tcpCalls, proxyCalls atomic.Int32
	badSess := RunRouteTrace(context.Background(), RouteTraceOptions{
		Target:      "api.openai.com",
		Mode:        ProxyCustom,
		CustomProxy: "://invalid-proxy",
		Origin:      anchor,
		ProbeHopFunc: func(_ context.Context, _ string, ttl int, _ time.Duration) sysnet.TraceHopProbe {
			icmpCalls.Add(1)
			return sysnet.TraceHopProbe{TTL: ttl, Timeout: true}
		},
		ProbeTCPFunc: func(_ context.Context, _ string, _ int, ttl int, _ time.Duration) sysnet.TraceHopProbe {
			tcpCalls.Add(1)
			return sysnet.TraceHopProbe{TTL: ttl, Timeout: true}
		},
		ProxyProbeFunc: func(_ context.Context, _ *http.Client, _ string, _ time.Duration) sysnet.TraceHopProbe {
			proxyCalls.Add(1)
			return sysnet.TraceHopProbe{Reached: true, RTTMs: 80}
		},
	}, resolver, nil)
	if badSess.Error == "" || icmpCalls.Load() != 0 || tcpCalls.Load() != 0 || proxyCalls.Load() != 0 {
		t.Fatalf("invalid custom proxy must abort without probing: err=%q icmp=%d tcp=%d proxy=%d",
			badSess.Error, icmpCalls.Load(), tcpCalls.Load(), proxyCalls.Load())
	}

	// 2. 合法显式代理必须通过代理通道探测，严禁绕过代理直连发 ICMP
	okSess := RunRouteTrace(context.Background(), RouteTraceOptions{
		Target:        "api.openai.com",
		Mode:          ProxyCustom,
		CustomProxy:   "http://127.0.0.1:18080",
		MaxRounds:     2,
		RoundInterval: 5 * time.Millisecond,
		Origin:        anchor,
		ProbeHopFunc: func(_ context.Context, _ string, ttl int, _ time.Duration) sysnet.TraceHopProbe {
			icmpCalls.Add(1)
			return sysnet.TraceHopProbe{TTL: ttl, Timeout: true}
		},
		ProbeTCPFunc: func(_ context.Context, dstIP string, _ int, ttl int, _ time.Duration) sysnet.TraceHopProbe {
			tcpCalls.Add(1)
			return sysnet.TraceHopProbe{TTL: ttl, IP: dstIP, RTTMs: 1.5, Reached: true, Proto: "tcp"}
		},
		ProxyProbeFunc: func(_ context.Context, _ *http.Client, _ string, _ time.Duration) sysnet.TraceHopProbe {
			proxyCalls.Add(1)
			return sysnet.TraceHopProbe{RTTMs: 112.0, Reached: true, Proto: "proxy"}
		},
	}, resolver, nil)
	if okSess.Error != "" || !okSess.Reached || okSess.Rounds != 2 {
		t.Fatalf("explicit proxy trace failed: err=%q reached=%v rounds=%d", okSess.Error, okSess.Reached, okSess.Rounds)
	}
	if icmpCalls.Load() != 0 {
		t.Fatalf("explicit proxy trace must not send direct ICMP probes, got %d", icmpCalls.Load())
	}
	if proxyCalls.Load() != 2 || tcpCalls.Load() != 2 {
		t.Fatalf("expected 2 proxy probes and 2 local proxy TCP probes, got proxy=%d tcp=%d", proxyCalls.Load(), tcpCalls.Load())
	}
}

func TestRouteTraceStickyTCPFallbackAvoidsFalseLoss(t *testing.T) {
	resolver := NewGeoResolver(nil)
	resolver.baseURLs = geoEndpointConfig{}
	anchor := GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", CountryCode: "CN", Resolved: true}

	sess := RunRouteTrace(context.Background(), RouteTraceOptions{
		Target:        "example.com",
		Mode:          ProxyDirect,
		MaxHops:       5,
		MaxRounds:     3,
		RoundInterval: 5 * time.Millisecond,
		HopTimeout:    100 * time.Millisecond,
		Origin:        anchor,
		ResolveFunc: func(_ context.Context, _ string) (sysnet.TraceTargetResolution, error) {
			return sysnet.TraceTargetResolution{
				Input: "example.com", Host: "example.com", Port: 443, ResolvedIP: "93.184.216.34",
			}, nil
		},
		ReverseDNSFunc: func(_ context.Context, _ string) string { return "" },
		ProbeHopFunc: func(_ context.Context, _ string, ttl int, _ time.Duration) sysnet.TraceHopProbe {
			if ttl == 1 {
				return sysnet.TraceHopProbe{TTL: 1, IP: "192.168.1.1", RTTMs: 1.0, Proto: "icmp"}
			}
			return sysnet.TraceHopProbe{TTL: ttl, Timeout: true, Proto: "icmp"}
		},
		ProbeTCPFunc: func(_ context.Context, dstIP string, _ int, ttl int, _ time.Duration) sysnet.TraceHopProbe {
			return sysnet.TraceHopProbe{TTL: ttl, IP: dstIP, RTTMs: 24.5, Reached: true, Proto: "tcp"}
		},
	}, resolver, nil)

	if !sess.Reached || sess.Rounds != 3 || len(sess.Hops) < 2 {
		t.Fatalf("expected reached sticky TCP trace over 3 rounds, got reached=%v rounds=%d hops=%d", sess.Reached, sess.Rounds, len(sess.Hops))
	}
	last := sess.Hops[len(sess.Hops)-1]
	if !last.IsTarget || last.Proto != "tcp" || last.Sent != 3 || last.Received != 3 || last.LossPct != 0 {
		t.Fatalf("sticky TCP fallback must keep 0%% loss and tcp proto across all rounds: %+v", last)
	}
}

func TestRouteTraceHandlesRouterChangeAndPathExpansion(t *testing.T) {
	resolver := NewGeoResolver(nil)
	resolver.baseURLs = geoEndpointConfig{}
	anchor := GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", CountryCode: "CN", Resolved: true}

	// 场景 A：第 2 轮 TTL=2 路由器 IP 发生切换，必须替换新 IP、重置旧指标并刷新 rDNS
	var ttl2Calls atomic.Int32
	sessChange := RunRouteTrace(context.Background(), RouteTraceOptions{
		Target:        "target.test",
		Mode:          ProxyDirect,
		MaxHops:       6,
		MaxRounds:     2,
		RoundInterval: 5 * time.Millisecond,
		Origin:        anchor,
		ResolveFunc: func(_ context.Context, _ string) (sysnet.TraceTargetResolution, error) {
			return sysnet.TraceTargetResolution{Input: "target.test", Host: "target.test", Port: 443, ResolvedIP: "8.8.8.8"}, nil
		},
		ReverseDNSFunc: func(_ context.Context, ip string) string {
			return "rdns-" + ip
		},
		ProbeHopFunc: func(_ context.Context, _ string, ttl int, _ time.Duration) sysnet.TraceHopProbe {
			switch ttl {
			case 1:
				return sysnet.TraceHopProbe{TTL: 1, IP: "192.168.1.1", RTTMs: 1.0, Proto: "icmp"}
			case 2:
				if ttl2Calls.Add(1) == 1 {
					return sysnet.TraceHopProbe{TTL: 2, IP: "203.0.113.1", RTTMs: 10.0, Proto: "icmp"}
				}
				return sysnet.TraceHopProbe{TTL: 2, IP: "203.0.113.2", RTTMs: 42.0, Proto: "icmp"}
			case 3:
				return sysnet.TraceHopProbe{TTL: 3, IP: "8.8.8.8", RTTMs: 60.0, Reached: true, Proto: "icmp"}
			default:
				return sysnet.TraceHopProbe{TTL: ttl, Timeout: true, Proto: "icmp"}
			}
		},
	}, resolver, nil)

	if len(sessChange.Hops) < 3 {
		t.Fatalf("expected 3 hops, got %d", len(sessChange.Hops))
	}
	h2 := sessChange.Hops[1]
	if h2.IP != "203.0.113.2" || h2.Received != 1 || h2.AvgMs != 42.0 || h2.Hostname != "rdns-203.0.113.2" {
		t.Fatalf("expected hop 2 to replace IP and reset metrics on router change, got %+v", h2)
	}

	// 场景 B：第 1 轮在 TTL=2 到达终点，第 2 轮路径拉长到 TTL=4，必须自动扩窗重新发现终点
	var round2Probe atomic.Int32
	sessExpand := RunRouteTrace(context.Background(), RouteTraceOptions{
		Target:        "expand.test",
		Mode:          ProxyDirect,
		MaxHops:       6,
		MaxRounds:     2,
		RoundInterval: 5 * time.Millisecond,
		Origin:        anchor,
		ResolveFunc: func(_ context.Context, _ string) (sysnet.TraceTargetResolution, error) {
			return sysnet.TraceTargetResolution{Input: "expand.test", Host: "expand.test", Port: 443, ResolvedIP: "1.1.1.1"}, nil
		},
		ReverseDNSFunc: func(_ context.Context, _ string) string { return "" },
		ProbeHopFunc: func(_ context.Context, _ string, ttl int, _ time.Duration) sysnet.TraceHopProbe {
			switch ttl {
			case 1:
				return sysnet.TraceHopProbe{TTL: 1, IP: "192.168.1.1", RTTMs: 1.0, Proto: "icmp"}
			case 2:
				if round2Probe.Add(1) == 1 {
					return sysnet.TraceHopProbe{TTL: 2, IP: "1.1.1.1", RTTMs: 20.0, Reached: true, Proto: "icmp"}
				}
				return sysnet.TraceHopProbe{TTL: 2, IP: "59.43.188.1", RTTMs: 15.0, Proto: "icmp"}
			case 3:
				return sysnet.TraceHopProbe{TTL: 3, IP: "59.43.246.1", RTTMs: 30.0, Proto: "icmp"}
			case 4:
				return sysnet.TraceHopProbe{TTL: 4, IP: "1.1.1.1", RTTMs: 55.0, Reached: true, Proto: "icmp"}
			default:
				return sysnet.TraceHopProbe{TTL: ttl, Timeout: true, Proto: "icmp"}
			}
		},
	}, resolver, nil)

	if !sessExpand.Reached || len(sessExpand.Hops) != 4 || !sessExpand.Hops[3].IsTarget || sessExpand.Hops[3].IP != "1.1.1.1" {
		t.Fatalf("expected path expansion to rediscover target at TTL 4, got reached=%v hops=%+v", sessExpand.Reached, sessExpand.Hops)
	}
}

func TestExitAuditAIServiceStatusClassificationAndCopilotEndpoint(t *testing.T) {
	specs := defaultAIServiceSpecs()
	foundCopilot := false
	for _, s := range specs {
		if s.ID == "copilot" {
			foundCopilot = true
			if !strings.Contains(s.ProbeURL, "api.githubcopilot.com") {
				t.Fatalf("copilot probe must hit api.githubcopilot.com, got %q", s.ProbeURL)
			}
		}
	}
	if !foundCopilot {
		t.Fatal("missing copilot spec in defaultAIServiceSpecs")
	}

	for _, tc := range []struct {
		code int
		want string
	}{
		{403, "blocked"}, {429, "rate_limited"}, {500, "unreachable"},
		{401, "reachable"}, {404, "reachable"}, {200, "reachable"},
	} {
		if got := ClassifyAIServiceHTTPStatus(tc.code); got != tc.want {
			t.Fatalf("HTTP %d status = %s, want %s", tc.code, got, tc.want)
		}
	}
	if got := classifyAIServiceRegion(403, "unsupported country or region"); got != "blocked" {
		t.Fatalf("explicit region denial = %s", got)
	}
	if got := classifyAIServiceRegion(401, "Unauthorized"); got != "unverified" {
		t.Fatalf("authentication error must not verify region: %s", got)
	}
}

func TestExitAuditSlowAIServiceDoesNotStarveGeoIPOrColoFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cf":
			_, _ = w.Write([]byte("ip=45.32.10.1\nloc=JP\ncolo=NRT\n"))
		case "/dom":
			_, _ = w.Write([]byte("114.114.114.114\n"))
		case "/ai-403":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("access denied"))
		case "/ai-429":
			w.WriteHeader(http.StatusTooManyRequests)
		case "/ai-500":
			w.WriteHeader(http.StatusInternalServerError)
		case "/ai-slow":
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
		case "/geo":
			_ = json.NewEncoder(w).Encode([]geoBatchRow{
				{
					Status: "success", Query: "45.32.10.1", Country: "Japan", CountryCode: "JP",
					City: "Tokyo", Lat: 35.68, Lon: 139.69, AS: "AS20473 Vultr", Org: "Vultr", Hosting: true,
				},
			})
		}
	}))
	defer srv.Close()

	// 场景 A：单个 AI 服务超时，出口 GeoIP 依然成功补全，且 403/429/500 不被误判为 available
	resA := NewGeoResolver(nil)
	resA.baseURLs = geoEndpointConfig{batchHTTPS: srv.URL + "/geo"}
	repA := RunExitAudit(context.Background(), ExitAuditOptions{
		Mode:          ProxyDirect,
		Timeout:       350 * time.Millisecond,
		Client:        srv.Client(),
		DirectClient:  srv.Client(),
		CFTraceURL:    srv.URL + "/cf",
		DomesticIPURL: srv.URL + "/dom",
		AIServiceSpecs: []AIServiceProbeSpec{
			{ID: "s403", Name: "S403", ProbeURL: srv.URL + "/ai-403"},
			{ID: "s429", Name: "S429", ProbeURL: srv.URL + "/ai-429"},
			{ID: "s500", Name: "S500", ProbeURL: srv.URL + "/ai-500"},
			{ID: "slow", Name: "Slow", ProbeURL: srv.URL + "/ai-slow"},
		},
		DNSCompareFunc: func(_ context.Context, _ string) []sysnet.DNSCompareResult {
			return []sysnet.DNSCompareResult{{ServerID: "system", IPs: []string{"1.1.1.1"}}}
		},
		IPv6ProbeFunc: func(_ context.Context) (bool, string) { return false, "" },
		AdaptersFunc:  func() ([]sysnet.LocalAdapterInfo, error) { return nil, nil },
	}, resA)

	if !repA.GlobalExit.HasCoords() || repA.GlobalExit.City != "Tokyo" || repA.GlobalExit.ASN != "AS20473" {
		t.Fatalf("slow AI service must not starve exit GeoIP lookup: %+v", repA.GlobalExit)
	}
	statusByID := map[string]string{}
	for _, s := range repA.AIServices {
		statusByID[s.ID] = s.Status
	}
	if statusByID["s403"] != "blocked" || statusByID["s429"] != "rate_limited" || statusByID["s500"] != "unreachable" || statusByID["slow"] != "unreachable" {
		t.Fatalf("unexpected AI statuses: %+v", statusByID)
	}

	// 场景 B：GeoIP 无结果时，绝不能把 Cloudflare 服务端边缘机房（NRT/Tokyo/CDN）冒充成客户端出口 IP 身份
	resB := NewGeoResolver(nil)
	resB.baseURLs = geoEndpointConfig{}
	srvCN := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cf":
			_, _ = w.Write([]byte("ip=45.32.10.19\nloc=CN\ncolo=NRT\n"))
		case "/dom":
			_, _ = w.Write([]byte("114.114.114.114\n"))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srvCN.Close()

	repB := RunExitAudit(context.Background(), ExitAuditOptions{
		Mode:          ProxyDirect,
		Timeout:       300 * time.Millisecond,
		Client:        srvCN.Client(),
		DirectClient:  srvCN.Client(),
		CFTraceURL:    srvCN.URL + "/cf",
		DomesticIPURL: srvCN.URL + "/dom",
		AIServiceSpecs: []AIServiceProbeSpec{
			{ID: "gemini", Name: "Gemini", ProbeURL: srvCN.URL + "/ok"},
		},
		DNSCompareFunc: func(_ context.Context, _ string) []sysnet.DNSCompareResult { return nil },
		IPv6ProbeFunc:  func(_ context.Context) (bool, string) { return false, "" },
		AdaptersFunc:   func() ([]sysnet.LocalAdapterInfo, error) { return nil, nil },
	}, resB)

	if repB.GlobalColo != "NRT" {
		t.Fatalf("expected GlobalColo=NRT preserved separately, got %q", repB.GlobalColo)
	}
	if repB.GlobalExit.IP != "45.32.10.19" || repB.GlobalExit.CountryCode != "CN" {
		t.Fatalf("unexpected unresolved client exit identity: %+v", repB.GlobalExit)
	}
	if repB.GlobalExit.HasCoords() || repB.GlobalExit.City != "" || repB.GlobalExit.NetworkType == "cdn" || strings.Contains(repB.GlobalExit.Org, "Cloudflare") {
		t.Fatalf("Cloudflare server-side colo must NOT impersonate client exit IP: %+v", repB.GlobalExit)
	}
	// 同时验证：分流场景下无独立 trace 的 AI 服务返回 200 时，绝不能借用无关 Cloudflare 的 loc=CN 将其误判为 region_blocked
	if len(repB.AIServices) != 1 || repB.AIServices[0].Status != "reachable" || repB.AIServices[0].RegionCode != "" {
		t.Fatalf("healthy split-routed AI service must not inherit unrelated CF country CN: %+v", repB.AIServices)
	}
}

func TestGeoResolverBatchExceeding40IPsAndHTTPSAndNetworkType(t *testing.T) {
	// 1. 默认端点严格为 HTTPS，禁止公网明文 HTTP
	def := NewGeoResolver(nil)
	if def.baseURLs.batchHTTPS != "" {
		t.Fatalf("expected no plaintext default batch URL, got %q", def.baseURLs.batchHTTPS)
	}
	if !strings.HasPrefix(def.baseURLs.ipWhoisFmt, "https://") || !strings.HasPrefix(def.baseURLs.ipInfoFmt, "https://") {
		t.Fatalf("default GeoIP endpoints must use HTTPS: %+v", def.baseURLs)
	}
	if isSafeGeoEndpoint("http://ip-api.com/batch") {
		t.Fatal("public plaintext HTTP GeoIP endpoint must be rejected")
	}
	if !isSafeGeoEndpoint("https://ipwho.is/%s") || !isSafeGeoEndpoint("http://127.0.0.1:8080/batch") {
		t.Fatal("HTTPS and loopback test endpoints must be accepted")
	}

	// 2. 超过 40 个 IP 必须完整分批定位，绝不丢弃第 41+ 个尾部目标（同时验证批量分片与默认 ipwho.is 单点并发两条路径）
	var batchRequests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/batch" {
			batchRequests.Add(1)
			var req []string
			_ = json.NewDecoder(r.Body).Decode(&req)
			resp := make([]geoBatchRow, 0, len(req))
			for _, ip := range req {
				resp = append(resp, geoBatchRow{
					Status: "success", Query: ip, Country: "Singapore", CountryCode: "SG",
					City: "Singapore", Lat: 1.35, Lon: 103.82, AS: "AS13335 Cloudflare", Org: "Cloudflare", Hosting: true,
				})
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		ip := strings.TrimPrefix(r.URL.Path, "/whois/")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true, "ip": ip, "country": "Japan", "country_code": "JP",
			"city": "Tokyo", "latitude": 35.68, "longitude": 139.69,
			"connection": map[string]any{"asn": 20473, "org": "Vultr", "isp": "Choopa"},
		})
	}))
	defer srv.Close()

	cache := &memGeoCache{}
	resolver := NewGeoResolver(cache)
	resolver.baseURLs = geoEndpointConfig{batchHTTPS: srv.URL + "/batch"}
	ips := make([]string, 0, 45)
	for i := 1; i <= 45; i++ {
		ips = append(ips, fmt.Sprintf("198.51.100.%d", i))
	}
	anchor := GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", CountryCode: "CN", Resolved: true}
	out := resolver.ResolveBatch(context.Background(), srv.Client(), ips, anchor)
	if batchRequests.Load() != 2 {
		t.Fatalf("expected 2 chunked batch requests for 45 IPs (40+5), got %d", batchRequests.Load())
	}
	for _, ip := range ips {
		if pt := out[ip]; !pt.HasCoords() || pt.Source != "online_batch" {
			t.Fatalf("IP %s dropped or unresolved in >40 batch: %+v", ip, pt)
		}
	}

	// 验证默认主路径（ipwho.is 并发分波次）也能完整定位 45 个 IP 不截断
	resolverWho := NewGeoResolver(nil)
	resolverWho.baseURLs = geoEndpointConfig{ipWhoisFmt: srv.URL + "/whois/%s"}
	outWho := resolverWho.ResolveBatch(context.Background(), srv.Client(), ips, anchor)
	for _, ip := range ips {
		if pt := outWho[ip]; !pt.HasCoords() || pt.Source != "online_ipwhois" || pt.City != "Tokyo" {
			t.Fatalf("IP %s dropped or unresolved in >40 ipwhois path: %+v", ip, pt)
		}
	}

	// 3. LookupMemoryOnly 严禁触碰持久化存储（保证 UI 渲染零磁盘 I/O）
	beforeGets := cache.gets.Load()
	for i := 0; i < 60; i++ {
		_ = resolver.LookupMemoryOnly("203.0.113.222", anchor)
	}
	if cache.gets.Load() != beforeGets {
		t.Fatalf("LookupMemoryOnly must never touch persistent store: gets delta=%d", cache.gets.Load()-beforeGets)
	}

	// 4. hosting=true 绝不能被电信/联通运营商标签覆盖成 backbone
	if nt := classifyNetworkType("202.97.50.1", true, false, "CT 163", "China Telecom IDC", "China Telecom"); nt != "datacenter" {
		t.Fatalf("hosting=true with CT 163 tag must classify as datacenter, got %q", nt)
	}
	if nt := classifyNetworkType("219.158.10.1", true, false, "CU 4837", "China Unicom Cloud", "China Unicom"); nt != "datacenter" {
		t.Fatalf("hosting=true with CU 4837 tag must classify as datacenter, got %q", nt)
	}
	if nt := classifyNetworkType("59.43.188.1", false, false, "CN2 GIA", "China Telecom", "China Telecom"); nt != "backbone" {
		t.Fatalf("non-hosting CN2 GIA router should remain backbone, got %q", nt)
	}
}

func TestProxyAndFakeIPTraceStreamLiveProgress(t *testing.T) {
	resolver := NewGeoResolver(nil)
	resolver.baseURLs = geoEndpointConfig{}
	anchor := GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", CountryCode: "CN", Resolved: true}

	t.Run("fake_ip", func(t *testing.T) {
		var progressCallbacks int
		var maxRoundSeen int
		sess := RunRouteTrace(context.Background(), RouteTraceOptions{
			Target:        "api.openai.com",
			Mode:          ProxyDirect,
			Continuous:    true,
			MaxRounds:     3,
			RoundInterval: 5 * time.Millisecond,
			Origin:        anchor,
			ResolveFunc: func(_ context.Context, _ string) (sysnet.TraceTargetResolution, error) {
				return sysnet.TraceTargetResolution{Input: "api.openai.com", Host: "api.openai.com", Port: 443, ResolvedIP: "198.18.0.14"}, nil
			},
			ProbeTCPFunc: func(_ context.Context, _ string, _ int, ttl int, _ time.Duration) sysnet.TraceHopProbe {
				return sysnet.TraceHopProbe{TTL: ttl, IP: "198.18.0.14", RTTMs: 32.0, Reached: true, Proto: "tcp"}
			},
		}, resolver, func(snap RouteTraceSession) {
			if len(snap.Hops) > 0 && snap.Rounds > 0 {
				progressCallbacks++
				if snap.Rounds > maxRoundSeen {
					maxRoundSeen = snap.Rounds
				}
			}
		})
		if sess.Rounds != 3 || progressCallbacks < 3 || maxRoundSeen != 3 {
			t.Fatalf("expected live streaming progress for Fake-IP trace: finalRounds=%d progressCallbacks=%d maxRoundSeen=%d",
				sess.Rounds, progressCallbacks, maxRoundSeen)
		}
	})

	t.Run("explicit_proxy", func(t *testing.T) {
		var progressCallbacks int
		var maxRoundSeen int
		sess := RunRouteTrace(context.Background(), RouteTraceOptions{
			Target:        "https://api.openai.com",
			Mode:          ProxyCustom,
			CustomProxy:   "http://127.0.0.1:18080",
			Continuous:    true,
			MaxRounds:     3,
			RoundInterval: 5 * time.Millisecond,
			Origin:        anchor,
			ProbeTCPFunc: func(_ context.Context, dst string, _ int, ttl int, _ time.Duration) sysnet.TraceHopProbe {
				return sysnet.TraceHopProbe{TTL: ttl, IP: dst, RTTMs: 1.1, Reached: true, Proto: "tcp"}
			},
			ProxyProbeFunc: func(_ context.Context, _ *http.Client, _ string, _ time.Duration) sysnet.TraceHopProbe {
				return sysnet.TraceHopProbe{RTTMs: 85.0, Reached: true, Proto: "http_proxy"}
			},
		}, resolver, func(snap RouteTraceSession) {
			if len(snap.Hops) > 0 && snap.Rounds > 0 {
				progressCallbacks++
				if snap.Rounds > maxRoundSeen {
					maxRoundSeen = snap.Rounds
				}
			}
		})
		if sess.Rounds != 3 || progressCallbacks < 3 || maxRoundSeen != 3 {
			t.Fatalf("expected live streaming progress for explicit proxy trace: finalRounds=%d progressCallbacks=%d maxRoundSeen=%d",
				sess.Rounds, progressCallbacks, maxRoundSeen)
		}
	})
}

func TestProxyTraceSchemeIPv6Auth407AndRemoteProxyGeo(t *testing.T) {
	resolver := NewGeoResolver(nil)
	resolver.baseURLs = geoEndpointConfig{}
	anchor := GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", CountryCode: "CN", Resolved: true}

	// 1. 保留原始协议（http://host:8080 不得改成 https）并保留 IPv6 方括号
	cases := []struct {
		input string
		want  string
	}{
		{"http://example.invalid:8080", "http://example.invalid:8080"},
		{"http://example.invalid", "http://example.invalid"},
		{"https://[2001:db8::1]:443", "https://[2001:db8::1]"},
		{"https://[2001:db8::1]:8443", "https://[2001:db8::1]:8443"},
		{"http://[2001:db8::1]:80", "http://[2001:db8::1]"},
	}
	for _, tc := range cases {
		var probedURL string
		_ = RunRouteTrace(context.Background(), RouteTraceOptions{
			Target:      tc.input,
			Mode:        ProxyCustom,
			CustomProxy: "http://127.0.0.1:18080",
			MaxRounds:   1,
			Origin:      anchor,
			ProbeTCPFunc: func(_ context.Context, dst string, _ int, ttl int, _ time.Duration) sysnet.TraceHopProbe {
				return sysnet.TraceHopProbe{TTL: ttl, IP: dst, RTTMs: 1.0, Reached: true, Proto: "tcp"}
			},
			ProxyProbeFunc: func(_ context.Context, _ *http.Client, targetURL string, _ time.Duration) sysnet.TraceHopProbe {
				probedURL = targetURL
				return sysnet.TraceHopProbe{RTTMs: 15.0, Reached: true, Proto: "http_proxy"}
			},
		}, resolver, nil)
		if probedURL != tc.want {
			t.Fatalf("input=%q probed=%q want=%q", tc.input, probedURL, tc.want)
		}
	}

	// 2. 代理返回 HTTP 407 认证失败绝不能标为目标已到达或 0% 丢包
	authProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Proxy-Authenticate", `Basic realm="TestProxy"`)
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer authProxy.Close()

	authSess := RunRouteTrace(context.Background(), RouteTraceOptions{
		Target:      "http://target.invalid",
		Mode:        ProxyCustom,
		CustomProxy: authProxy.URL,
		MaxRounds:   1,
		HopTimeout:  1 * time.Second,
		Origin:      anchor,
		ProbeTCPFunc: func(_ context.Context, dst string, _ int, ttl int, _ time.Duration) sysnet.TraceHopProbe {
			return sysnet.TraceHopProbe{TTL: ttl, IP: dst, RTTMs: 1.0, Reached: true, Proto: "tcp"}
		},
	}, resolver, nil)
	if authSess.Reached || len(authSess.Hops) < 2 {
		t.Fatalf("HTTP 407 proxy auth failure must NOT report reached: reached=%v hops=%+v", authSess.Reached, authSess.Hops)
	}
	endHop := authSess.Hops[len(authSess.Hops)-1]
	if endHop.Received != 0 || endHop.LossPct != 100 || !strings.Contains(authSess.Error, "407") {
		t.Fatalf("HTTP 407 must record 100%% loss and error: err=%q endHop=%+v", authSess.Error, endHop)
	}

	// 3. 公网远程代理入口严禁被强行定位到本机城市并标为 Local Proxy Relay / offline_private
	remoteSess := RunRouteTrace(context.Background(), RouteTraceOptions{
		Target:      "https://api.openai.com",
		Mode:        ProxyCustom,
		CustomProxy: "http://203.0.113.29:8080",
		MaxRounds:   1,
		Origin:      anchor,
		ProbeTCPFunc: func(_ context.Context, dst string, _ int, ttl int, _ time.Duration) sysnet.TraceHopProbe {
			return sysnet.TraceHopProbe{TTL: ttl, IP: dst, RTTMs: 28.0, Reached: true, Proto: "tcp"}
		},
		ProxyProbeFunc: func(_ context.Context, _ *http.Client, _ string, _ time.Duration) sysnet.TraceHopProbe {
			return sysnet.TraceHopProbe{RTTMs: 110.0, Reached: true, Proto: "http_proxy"}
		},
	}, resolver, nil)
	if len(remoteSess.Hops) < 2 {
		t.Fatalf("expected >=2 hops for remote proxy trace, got %d", len(remoteSess.Hops))
	}
	pHop := remoteSess.Hops[0]
	if pHop.IsLocalHop || pHop.Geo.City == "Shanghai" || pHop.Geo.Org == "Local Proxy Relay" || pHop.Geo.Source == "offline_private" || pHop.Geo.HasCoords() {
		t.Fatalf("public remote proxy must not be anchored to user's LAN city: %+v", pHop.Geo)
	}
}

func TestStickyTCPFallbackDoesNotRetryAndMaskLoss(t *testing.T) {
	resolver := NewGeoResolver(nil)
	resolver.baseURLs = geoEndpointConfig{}
	anchor := GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", CountryCode: "CN", Resolved: true}

	var tcpCalls atomic.Int32
	sess := RunRouteTrace(context.Background(), RouteTraceOptions{
		Target:         "example.com",
		Mode:           ProxyDirect,
		MaxHops:        4,
		MaxRounds:      3,
		RoundInterval:  5 * time.Millisecond,
		HopTimeout:     80 * time.Millisecond,
		Origin:         anchor,
		ReverseDNSFunc: func(_ context.Context, _ string) string { return "" },
		ResolveFunc: func(_ context.Context, _ string) (sysnet.TraceTargetResolution, error) {
			return sysnet.TraceTargetResolution{Input: "example.com", Host: "example.com", Port: 443, ResolvedIP: "93.184.216.34"}, nil
		},
		ProbeHopFunc: func(_ context.Context, _ string, ttl int, _ time.Duration) sysnet.TraceHopProbe {
			if ttl == 1 {
				return sysnet.TraceHopProbe{TTL: 1, IP: "192.168.1.1", RTTMs: 1.0, Proto: "icmp"}
			}
			return sysnet.TraceHopProbe{TTL: ttl, Timeout: true, Proto: "icmp"}
		},
		ProbeTCPFunc: func(_ context.Context, dstIP string, _ int, ttl int, _ time.Duration) sysnet.TraceHopProbe {
			n := tcpCalls.Add(1)
			if n == 2 {
				return sysnet.TraceHopProbe{TTL: ttl, Timeout: true, Proto: "tcp"}
			}
			return sysnet.TraceHopProbe{TTL: ttl, IP: dstIP, RTTMs: 25.0, Reached: true, Proto: "tcp"}
		},
	}, resolver, nil)

	if got := tcpCalls.Load(); got != 3 {
		t.Fatalf("expected exactly 3 scheduled TCP probes (no hidden retry), got %d", got)
	}
	last := sess.Hops[len(sess.Hops)-1]
	if last.Sent != 3 || last.Received != 2 || last.LossPct < 33.0 || last.LossPct > 33.4 || last.Proto != "tcp" {
		t.Fatalf("expected honest 33.3%% loss over 3 TCP samples, got %+v", last)
	}
}

func TestExitAuditSlowTraceDoesNotStarveHealthyAPI(t *testing.T) {
	var apiHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cf":
			_, _ = w.Write([]byte("ip=45.32.10.1\nloc=US\ncolo=SJC\n"))
		case "/slow-trace":
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		case "/healthy-api":
			apiHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer srv.Close()

	res := NewGeoResolver(nil)
	res.baseURLs = geoEndpointConfig{}
	rep := RunExitAudit(context.Background(), ExitAuditOptions{
		Mode:          ProxyDirect,
		Timeout:       220 * time.Millisecond,
		Client:        srv.Client(),
		DirectClient:  srv.Client(),
		CFTraceURL:    srv.URL + "/cf",
		DomesticIPURL: srv.URL + "/healthy-api",
		AIServiceSpecs: []AIServiceProbeSpec{
			{ID: "openai", Name: "OpenAI", ProbeURL: srv.URL + "/healthy-api", TraceURL: srv.URL + "/slow-trace"},
		},
		DNSCompareFunc: func(_ context.Context, _ string) []sysnet.DNSCompareResult { return nil },
		IPv6ProbeFunc:  func(_ context.Context) (bool, string) { return false, "" },
		AdaptersFunc:   func() ([]sysnet.LocalAdapterInfo, error) { return nil, nil },
	}, res)

	if apiHits.Load() < 1 || len(rep.AIServices) != 1 || rep.AIServices[0].Status != "reachable" || rep.AIServices[0].StatusCode != 200 {
		t.Fatalf("slow optional trace must not prevent probing healthy API: apiHits=%d services=%+v", apiHits.Load(), rep.AIServices)
	}
}

func TestGeoResolverCircuitBreakerLimitsDeadProviderCalls(t *testing.T) {
	var totalCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		totalCalls.Add(1)
		time.Sleep(15 * time.Millisecond)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	resolver := NewGeoResolver(nil)
	resolver.baseURLs = geoEndpointConfig{
		ipWhoisFmt: srv.URL + "/whois/%s",
		ipInfoFmt:  srv.URL + "/info/%s",
	}
	ips := make([]string, 0, 48)
	for i := 1; i <= 48; i++ {
		ips = append(ips, fmt.Sprintf("198.51.100.%d", i))
	}
	anchor := GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", CountryCode: "CN", Resolved: true}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = resolver.ResolveBatch(ctx, srv.Client(), ips, anchor)

	// 48 个 IP × 2 个故障源正常最多 96 次；有熔断器后每个故障源仅试 1 波（6~12 次），总调用远小于全量 96 次
	if got := totalCalls.Load(); got > 24 {
		t.Fatalf("expected circuit breaker to cap dead provider requests (<=24 for 48 IPs x 2 providers), got %d", got)
	}
}
