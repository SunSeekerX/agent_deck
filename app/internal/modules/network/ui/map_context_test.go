package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/sysnet"
	"agent_deck/internal/kit/i18n"
	netcheck "agent_deck/internal/modules/network"
	"github.com/egoist/mygo/ui"
)

type queuedMapHost struct {
	*mockNetworkHost
	updates chan func()
}

func (h *queuedMapHost) UpdateUI(fn func()) { h.updates <- fn }

func newMapContextModule(t *testing.T) (*Module, *queuedMapHost) {
	t.Helper()
	h := &queuedMapHost{mockNetworkHost: newMockNetworkHost(t, false), updates: make(chan func(), 128)}
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	m.netMode = netcheck.ProxyDirect
	m.netLiveChecked = true
	m.ensureRouteMapUI().ProxyContextKey = m.currentProxyContextKey()
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	return m, h
}

func applyMapUpdate(t *testing.T, h *queuedMapHost) {
	t.Helper()
	select {
	case fn := <-h.updates:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("missing UI update")
	}
}

func TestTopologyCompletionDoesNotRestartCachedWork(t *testing.T) {
	m, h := newMapContextModule(t)
	ms := m.ensureRouteMapUI()
	ip := "45.32.10.19"
	ms.GeoResolver.PutManual(netcheck.GeoPoint{IP: ip, Lat: 35, Lon: 139, Resolved: true, Source: "cache", UpdatedAt: time.Now()})
	m.netReport = netcheck.CheckReport{FinishedAt: time.Now(), Results: []netcheck.ProbeResult{{ResolvedIP: ip}}}
	m.EnsureTopoGeoEnriched(false)
	applyMapUpdate(t, h)
	if !ms.TopoLastReportAt.Equal(m.netReport.FinishedAt) || !ms.TopoGeoMap[ip].HasCoords() {
		t.Fatal("completed enrichment did not record the report")
	}
	for range 3 {
		m.EnsureTopoGeoEnriched(false)
		if ms.TopoEnriching {
			t.Fatal("completed report started enrichment again")
		}
	}
}

func TestTopologyRechecksChangedResultWithoutCompletionTimestamp(t *testing.T) {
	m, h := newMapContextModule(t)
	ms := m.ensureRouteMapUI()
	for _, ip := range []string{"45.32.10.19", "45.32.10.20"} {
		ms.GeoResolver.PutManual(netcheck.GeoPoint{IP: ip, Lat: 35, Lon: 139, Resolved: true, Source: "cache"})
	}
	m.netReport.Results = []netcheck.ProbeResult{{ResolvedIP: "45.32.10.19"}}
	m.EnsureTopoGeoEnriched(false)
	applyMapUpdate(t, h)
	m.EnsureTopoGeoEnriched(false)
	if ms.TopoEnriching {
		t.Fatal("zero timestamp retriggered unchanged report")
	}
	m.netReport.Results[0].ResolvedIP = "45.32.10.20"
	m.netReportRev.Bump()
	m.EnsureTopoGeoEnriched(false)
	applyMapUpdate(t, h)
	if !ms.TopoGeoMap["45.32.10.20"].HasCoords() {
		t.Fatal("changed result was not enriched")
	}
}

func TestEquivalentCustomProxyDoesNotCancelTrace(t *testing.T) {
	for _, raw := range []string{"127.0.0.1:7890", "http://127.0.0.1:7890/"} {
		t.Run(raw, func(t *testing.T) {
			m, _ := newMapContextModule(t)
			m.netMode, m.netCustomProxy = netcheck.ProxyCustom, raw
			ms := m.ensureRouteMapUI()
			ms.ProxyContextKey = m.currentProxyContextKey()
			ms.ExitAuditProxyKey = ms.ProxyContextKey
			ms.ExitAuditLoaded = true
			ms.ExitAudit = netcheck.ExitAuditReport{ProxyMode: netcheck.ProxyCustom, EffectiveProxy: "http://127.0.0.1:7890"}
			ctx, _ := ms.TraceRunner.Begin(context.Background())
			ms.TraceRunning = true
			if m.reconcileProxyContext() || ctx.Err() != nil || !ms.ExitAuditLoaded {
				t.Fatal("equivalent address invalidated audit or cancelled trace")
			}
			m.SetCustomProxyAddress("http://127.0.0.1:7999")
			if ctx.Err() == nil || ms.ExitAuditLoaded {
				t.Fatal("actual proxy change retained old audit or trace")
			}
		})
	}
}

func TestTraceJumpPreservesSchemePortAndIPv6(t *testing.T) {
	for _, raw := range []string{"http://example.invalid:8080/api", "https://[2001:db8::1]:8443/api"} {
		t.Run(raw, func(t *testing.T) {
			m, h := newMapContextModule(t)
			m.netMode, m.netCustomProxy = netcheck.ProxyCustom, "http://127.0.0.1:7890"
			probed := make(chan string, 1)
			finished := make(chan struct{})
			m.routeTraceRunner = func(ctx context.Context, opts netcheck.RouteTraceOptions, _ *netcheck.GeoResolver, update func(netcheck.RouteTraceSession)) netcheck.RouteTraceSession {
				defer close(finished)
				opts.MaxRounds = 1
				opts.ProbeTCPFunc = func(_ context.Context, ip string, _ int, ttl int, _ time.Duration) sysnet.TraceHopProbe {
					return sysnet.TraceHopProbe{IP: ip, TTL: ttl, Reached: true}
				}
				opts.ProxyProbeFunc = func(_ context.Context, _ *http.Client, url string, _ time.Duration) sysnet.TraceHopProbe {
					probed <- url
					return sysnet.TraceHopProbe{Reached: true}
				}
				return netcheck.RunRouteTrace(ctx, opts, nil, update)
			}
			m.JumpToTraceTarget(raw)
			select {
			case got := <-probed:
				if got != strings.TrimSuffix(raw, "/api") {
					t.Fatalf("trace target = %q, input = %q", got, raw)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("trace was not started")
			}
			<-finished
			for len(h.updates) > 0 {
				applyMapUpdate(t, h)
			}
		})
	}
}

type delayedGeoCache struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	raw     []byte
}

func (c *delayedGeoCache) Get(string) ([]byte, bool) {
	c.once.Do(func() { close(c.entered) })
	<-c.release
	return c.raw, true
}
func (c *delayedGeoCache) Put(string, []byte) {}

func TestLiveRefreshKeepsGeoTaskAndCancelsOnLeave(t *testing.T) {
	for _, leave := range []bool{false, true} {
		t.Run(map[bool]string{false: "refresh", true: "leave"}[leave], func(t *testing.T) {
			m, h := newMapContextModule(t)
			ms := m.ensureRouteMapUI()
			m.netTab, ms.Mode = netTabMap, mapModeConnections
			ip := "45.32.10.19"
			raw, _ := json.Marshal(netcheck.GeoPoint{IP: ip, Lat: 35, Lon: 139, Resolved: true, UpdatedAt: time.Now()})
			cache := &delayedGeoCache{entered: make(chan struct{}), release: make(chan struct{}), raw: raw}
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(cache.release) }) }
			defer release()
			ms.GeoResolver = netcheck.NewGeoResolver(cache)
			m.liveConnsLister = func(context.Context, bool) ([]sysnet.ActiveConnection, error) {
				return []sysnet.ActiveConnection{{RemoteAddr: ip, ProcessName: "review.exe"}}, nil
			}
			m.RefreshLiveConnectionsAsync(true)
			applyMapUpdate(t, h)
			select {
			case <-cache.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("GeoIP task did not start")
			}
			if !ms.LiveLoaded || ms.LiveScanning || !ms.LiveGeoRunner.Running() {
				t.Fatal("connection publication still waits for GeoIP")
			}
			m.OnTick(ms.LiveLastAt.Add(3*time.Second), 0)
			applyMapUpdate(t, h)
			if !ms.LiveGeoRunner.Running() {
				t.Fatal("automatic connection refresh cancelled GeoIP")
			}
			if leave {
				m.OnLeave()
				if ms.LiveGeoRunner.Running() {
					t.Fatal("leaving retained the GeoIP task")
				}
			} else {
				release()
				applyMapUpdate(t, h)
				if !ms.LiveGeoMap[ip].HasCoords() || ms.LiveGeoRunner.Running() {
					t.Fatal("surviving GeoIP task did not publish its result")
				}
			}
		})
	}
}

func TestProxyChangeCancelsLiveGeolocation(t *testing.T) {
	m, _ := newMapContextModule(t)
	m.netMode, m.netCustomProxy = netcheck.ProxyCustom, "http://127.0.0.1:7890"
	ms := m.ensureRouteMapUI()
	ms.ProxyContextKey = m.currentProxyContextKey()
	ctx, _ := ms.LiveGeoRunner.Begin(context.Background())
	ms.LiveGeoProxyKey = ms.ProxyContextKey
	m.SetCustomProxyAddress("http://127.0.0.1:7999")
	if ctx.Err() == nil || ms.LiveGeoRunner.Running() {
		t.Fatal("changed proxy retained GeoIP requests using old egress")
	}
}

func TestAIServiceShowsConnectivityAndUnverifiedRegionSeparately(t *testing.T) {
	previous := i18n.Active()
	defer i18n.SetActive(previous)
	i18n.SetActive("zh-Hans")
	tt := ui.NewTester(func() {
		renderAIServiceAudit(uikit.PaletteFor(true), netcheck.AIServiceAccess{
			Name: "OpenAI", Status: "reachable", StatusCode: 401, RegionStatus: "unverified",
		})
	}, 360, 160)
	tt.Frame()
	for _, key := range []string{"t_netexit_ai_connectivity", "t_netexit_ai_status_reachable", "t_netexit_ai_region_check", "t_netexit_ai_region_unverified"} {
		if !tt.HasText(i18n.T(key)) {
			t.Fatalf("missing separate service evidence: %s", key)
		}
	}
	if tt.HasText(i18n.T("t_netexit_ai_status_ok")) {
		t.Fatal("unauthenticated response claims service availability")
	}
}
