package ui

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/sysnet"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/network"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type mockNetworkHost struct {
	mu           sync.Mutex
	uiMu         sync.Mutex
	activeModule host.ModuleID
	cfg          appcfg.Config
	dataDir      string
	snapDir      string
	hub          *storage.Hub
	demo         bool
	locale       string
	query        string
	services     *host.ServiceStore
	events       *uistore.EventBus
	overlays     *host.OverlayStack
	saveCoord    *host.SaveCoordinator

	toasts    []host.ToastSpec
	confirms  []host.ConfirmSpec
	clipboard []string
	changes   []appcfg.ChangeRecord
	navCalls  []host.ModuleID
}

func newMockNetworkHost(t *testing.T, demo bool) *mockNetworkHost {
	t.Helper()
	dir := t.TempDir()
	return &mockNetworkHost{
		activeModule: host.ModuleNetwork,
		cfg:          appcfg.DefaultConfig(),
		dataDir:      dir,
		snapDir:      dir,
		demo:         demo,
		locale:       "en",
		services:     host.NewServiceStore(),
		events:       uistore.NewEventBus(),
		overlays:     &host.OverlayStack{},
		saveCoord:    host.NewSaveCoordinator(),
	}
}

var _ host.HostContext = (*mockNetworkHost)(nil)

func (h *mockNetworkHost) ActiveModule() host.ModuleID { return h.activeModule }
func (h *mockNetworkHost) Navigate(id host.ModuleID, _ any) {
	h.mu.Lock()
	h.activeModule = id
	h.navCalls = append(h.navCalls, id)
	h.mu.Unlock()
}
func (h *mockNetworkHost) SetSidebarMode(_ string) {}
func (h *mockNetworkHost) Confirm(spec host.ConfirmSpec) {
	h.mu.Lock()
	h.confirms = append(h.confirms, spec)
	h.mu.Unlock()
}
func (h *mockNetworkHost) OpenFileLock(_ host.FileLockSpec) {}
func (h *mockNetworkHost) Toast(spec host.ToastSpec) {
	h.mu.Lock()
	h.toasts = append(h.toasts, spec)
	h.mu.Unlock()
}
func (h *mockNetworkHost) Notify(_ host.NotificationSpec)                {}
func (h *mockNetworkHost) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *mockNetworkHost) UpdateUI(fn func()) {
	if fn == nil {
		return
	}
	h.uiMu.Lock()
	defer h.uiMu.Unlock()
	fn()
}
func (h *mockNetworkHost) Config() appcfg.Config { return h.cfg }
func (h *mockNetworkHost) UpdateConfig(fn func(*appcfg.Config)) {
	if fn != nil {
		fn(&h.cfg)
	}
}
func (h *mockNetworkHost) SaveConfigAsync()                  {}
func (h *mockNetworkHost) Layout() appcfg.DataLayout         { return appcfg.DataLayout{} }
func (h *mockNetworkHost) DataDir() string                   { return h.dataDir }
func (h *mockNetworkHost) SnapDir() string                   { return h.snapDir }
func (h *mockNetworkHost) ConfigPath() string                { return "" }
func (h *mockNetworkHost) Hub() *storage.Hub                 { return h.hub }
func (h *mockNetworkHost) Writable() bool                    { return !h.demo }
func (h *mockNetworkHost) IsDemo() bool                      { return h.demo }
func (h *mockNetworkHost) IsDev() bool                       { return false }
func (h *mockNetworkHost) DisableDesktop() bool              { return true }
func (h *mockNetworkHost) IsRTL() bool                       { return i18n.IsRTL(h.locale) }
func (h *mockNetworkHost) IsCJK() bool                       { return i18n.IsCJK(h.locale) }
func (h *mockNetworkHost) EffectiveLocale() string           { return h.locale }
func (h *mockNetworkHost) StartedAt() time.Time              { return time.Now() }
func (h *mockNetworkHost) Query() string                     { return h.query }
func (h *mockNetworkHost) SetQuery(q string)                 { h.query = q }
func (h *mockNetworkHost) Window() *mygo.Window              { return nil }
func (h *mockNetworkHost) Overlays() *host.OverlayStack      { return h.overlays }
func (h *mockNetworkHost) Events() *uistore.EventBus         { return h.events }
func (h *mockNetworkHost) Services() *host.ServiceStore      { return h.services }
func (h *mockNetworkHost) SaveQueues() *host.SaveCoordinator { return h.saveCoord }
func (h *mockNetworkHost) Terminal() host.TerminalPort       { return nil }
func (h *mockNetworkHost) Editor() host.EditorPort           { return nil }
func (h *mockNetworkHost) CopyToClipboard(text string) {
	h.mu.Lock()
	h.clipboard = append(h.clipboard, text)
	h.mu.Unlock()
}
func (h *mockNetworkHost) Environments() []envscan.Environment { return nil }
func (h *mockNetworkHost) RefreshAll()                         {}
func (h *mockNetworkHost) RecordChange(rec appcfg.ChangeRecord) {
	h.mu.Lock()
	h.changes = append(h.changes, rec)
	h.mu.Unlock()
}
func (h *mockNetworkHost) RefreshChangeLogs()      {}
func (h *mockNetworkHost) ShowAndFocus()           {}
func (h *mockNetworkHost) RequestQuitForRelaunch() {}

func TestNetworkFeatureContractAndProbePort(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockNetworkHost(t, false)
	mod := New()

	if mod.ID() != host.ModuleNetwork {
		t.Fatalf("ID() = %q, want %q", mod.ID(), host.ModuleNetwork)
	}
	meta := mod.Meta()
	if meta.ID != host.ModuleNetwork || meta.Group != host.GroupTools || meta.Icon == nil || meta.LabelKey == "" {
		t.Fatalf("unexpected Meta(): %+v", meta)
	}
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	port, ok := host.UseService[host.NetworkProbePort](h)
	if !ok || port == nil {
		t.Fatalf("expected NetworkProbePort to be registered in ServiceStore")
	}

	var (
		evMu sync.Mutex
		evs  []host.NetworkProbeUpdatedEvent
		done = make(chan struct{}, 2)
	)
	unsub := uistore.Subscribe(h.Events(), func(e host.NetworkProbeUpdatedEvent) {
		evMu.Lock()
		evs = append(evs, e)
		evMu.Unlock()
		select {
		case done <- struct{}{}:
		default:
		}
	})
	defer unsub()

	mod.netCheckRunner = func(_ context.Context, targets []netcheck.ProbeTarget, _ netcheck.Options, onProgress func(netcheck.ProgressEvent)) netcheck.CheckReport {
		now := time.Now()
		res := make([]netcheck.ProbeResult, 0, len(targets))
		for idx, tg := range targets {
			item := netcheck.ProbeResult{
				Target:     tg,
				Status:     netcheck.StatusOK,
				Reachable:  true,
				StatusCode: 200,
				TotalMs:    42,
				CheckedAt:  now,
			}
			if tg.AgentID == "grokbuild" {
				item.Status = netcheck.StatusFail
				item.Reachable = false
				item.ErrorCode = "timeout"
			}
			res = append(res, item)
			if onProgress != nil {
				onProgress(netcheck.ProgressEvent{Done: idx + 1, Total: len(targets), Latest: item})
			}
		}
		return netcheck.CheckReport{
			Mode:       netcheck.ProxyAuto,
			StartedAt:  now.Add(-50 * time.Millisecond),
			FinishedAt: now,
			Results:    res,
			Summary:    netcheck.BuildSummary(res, "", "direct"),
		}
	}

	port.EnsureChecked()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for NetworkProbeUpdatedEvent")
	}

	total, pending, failed := port.Summary()
	if total == 0 || pending != 0 || failed != 1 {
		t.Fatalf("Summary() = (%d, %d, %d), want total>0, pending=0, failed=1", total, pending, failed)
	}
	agents := port.AgentProbeResults()
	if len(agents) == 0 {
		t.Fatal("expected non-empty AgentProbeResults")
	}
	if claude, exists := agents["claude"]; !exists || !claude.OK || claude.LatencyMs != 42 {
		t.Fatalf("unexpected claude probe info: %+v (exists=%v)", claude, exists)
	}
	if grok, exists := agents["grokbuild"]; !exists || grok.OK || grok.ErrorCode != "timeout" {
		t.Fatalf("unexpected grokbuild probe info: %+v (exists=%v)", grok, exists)
	}

	evMu.Lock()
	gotEvents := len(evs)
	lastEv := evs[len(evs)-1]
	evMu.Unlock()
	if gotEvents == 0 || lastEv.Total != total || lastEv.Failed != 1 {
		t.Fatalf("unexpected NetworkProbeUpdatedEvent: count=%d last=%+v", gotEvents, lastEv)
	}

	if cmds := mod.Commands(); len(cmds) < 5 {
		t.Fatalf("expected >=5 network commands, got %d", len(cmds))
	}

	// 验证 Shutdown 可安全取消在途任务
	if err := mod.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown err: %v", err)
	}
}

func TestNetworkSpeedTestAndSysNetState(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockNetworkHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// Speedtest demo single & dual
	origCount := len(mod.speedWS.History)
	if origCount == 0 || mod.speedWS.LastResult == nil {
		t.Fatalf("expected demo speedtest history seeded")
	}
	mod.StartSpeedTestAsync()
	if len(mod.speedWS.History) != origCount+1 {
		t.Fatalf("expected history len %d after demo single test, got %d", origCount+1, len(mod.speedWS.History))
	}
	mod.StartDualSpeedTestAsync()
	if mod.speedWS.DualResult == nil || len(mod.speedWS.History) != origCount+3 {
		t.Fatalf("expected dual comparison result and +2 history records, got len=%d", len(mod.speedWS.History))
	}

	// Storage record conversion redacts proxy credentials
	rec := netcheck.SpeedResult{
		ID:             7,
		TimestampMs:    time.Now().UnixMilli(),
		NodeID:         "cloudflare",
		NodeName:       "Cloudflare",
		ProxyMode:      netcheck.ProxyCustom,
		EffectiveProxy: "http://user:secret@127.0.0.1:7897",
		Preset:         netcheck.PresetStandard,
		DownloadMbps:   250.5,
		UploadMbps:     90.2,
	}
	stRec := speedResultToStorageRecord(rec)
	if strings.Contains(stRec.EffectiveProxy, "secret") {
		t.Fatalf("expected EffectiveProxy credentials redacted, got %q", stRec.EffectiveProxy)
	}
	roundTrip := storageRecordToSpeedResult(stRec)
	if roundTrip.NodeID != rec.NodeID || roundTrip.DownloadMbps != rec.DownloadMbps || !roundTrip.SupportsUpload {
		t.Fatalf("unexpected storage round-trip: %+v", roundTrip)
	}

	// Clear history triggers Confirm dialog and clears when confirmed
	mod.RequestClearSpeedHistory()
	if len(h.confirms) == 0 || h.confirms[0].OnConfirm == nil {
		t.Fatalf("expected confirm spec for RequestClearSpeedHistory")
	}
	h.confirms[0].OnConfirm()
	if len(mod.speedWS.History) != 0 || mod.speedWS.DualResult != nil {
		t.Fatalf("expected history and dual result cleared after confirm")
	}

	// SysNet hosts profile creation, toggle, and conflict detection
	st := mod.ensureSysNetUI()
	if !st.PortsLoaded || len(st.Ports) == 0 {
		t.Fatalf("expected demo sysnet ports loaded")
	}
	if !st.HostsLoaded || len(st.HostsProfiles) == 0 || len(st.HostsConflicts) == 0 {
		t.Fatalf("expected demo hosts profiles and sample conflict loaded")
	}
	prevProfCnt := len(st.HostsProfiles)
	st.HostsNewNameDraft = "QA Sandbox"
	mod.createNewHostsProfile()
	if len(st.HostsProfiles) != prevProfCnt+1 {
		t.Fatalf("expected new hosts profile added, got %d", len(st.HostsProfiles))
	}
	newID := st.HostsProfiles[len(st.HostsProfiles)-1].ID
	mod.toggleHostsProfileEnabled(newID)
	if st.HostsProfiles[len(st.HostsProfiles)-1].Enabled {
		t.Fatalf("expected newly created hosts profile toggled off")
	}

	// SysNet DNS / TCPing / TLS demo actions
	mod.runDNSCompareAsync()
	mod.startTCPingAsync()
	mod.inspectTLSCertAsync()
	if len(st.DNSResults) == 0 || st.TCPingSummary.Sent == 0 || st.TLSResult == nil {
		t.Fatalf("expected demo DNS, TCPing, and TLS results populated")
	}

	// RouteReceiver tab switching
	mod.OnNavigate("hosts")
	if mod.netTab != netTabHosts {
		t.Fatalf("expected OnNavigate(\"hosts\") to set netTab=%d, got %d", netTabHosts, mod.netTab)
	}
	mod.OnNavigate("map")
	if mod.netTab != netTabMap {
		t.Fatalf("expected OnNavigate(\"map\") to set netTab=%d, got %d", netTabMap, mod.netTab)
	}
	mod.OnNavigate("mtr")
	if mod.netTab != netTabMap {
		t.Fatalf("expected OnNavigate(\"mtr\") to set netTab=%d, got %d", netTabMap, mod.netTab)
	}
	mod.OnTick(time.Now(), 1)
	if err := mod.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}

func TestNetworkRouteMapModesCrossToolLinksAndExitAudit(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	h := newMockNetworkHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	ms := mod.ensureRouteMapUI()
	if !ms.ExitAuditLoaded || len(ms.ExitAudit.AIServices) < 5 {
		t.Fatalf("expected demo exit audit with >=5 AI services, got loaded=%v services=%d", ms.ExitAuditLoaded, len(ms.ExitAudit.AIServices))
	}
	if len(ms.TraceSession.Hops) == 0 || ms.TraceSession.PrimaryRoute == "" {
		t.Fatalf("expected demo route trace seeded, got hops=%d primary=%q", len(ms.TraceSession.Hops), ms.TraceSession.PrimaryRoute)
	}
	if len(ms.LiveConns) == 0 || len(ms.LiveGroups) == 0 {
		t.Fatalf("expected demo live connections seeded, got conns=%d groups=%d", len(ms.LiveConns), len(ms.LiveGroups))
	}

	// 验证三种地图模式都能构建非空节点与弧线场景
	for _, mode := range []string{mapModeTrace, mapModeTopology, mapModeConnections} {
		ms.Mode = mode
		scene := mod.buildGeoMapScene()
		if len(scene.Nodes) < 2 || len(scene.Arcs) == 0 {
			t.Fatalf("mode %q produced empty map scene: nodes=%d arcs=%d", mode, len(scene.Nodes), len(scene.Arcs))
		}
		ms.LastRect = ui.Rect{X: 0, Y: 0, W: 960, H: 380}
		ms.HasRect = true
		mod.focusMapOnScene(ms, scene)
		if ms.Zoom < 0.85 || ms.Zoom > 5.5 {
			t.Fatalf("focusMapOnScene produced out-of-range zoom: %v", ms.Zoom)
		}
		mod.resetMapCamera(ms)
	}

	// 验证跨工具一键钻取联动（追踪链路 / 查 DNS / 检 TLS，并保留显式端口）
	mod.JumpToTraceTarget("https://api.openai.com/v1/models")
	if mod.netTab != netTabMap || ms.Mode != mapModeTrace || ms.TraceTarget != "https://api.openai.com" {
		t.Fatalf("JumpToTraceTarget unexpected state: tab=%d mode=%q target=%q", mod.netTab, ms.Mode, ms.TraceTarget)
	}
	mod.JumpToTraceTarget("https://127.0.0.1:8443/health")
	if ms.TraceTarget != "https://127.0.0.1:8443" {
		t.Fatalf("JumpToTraceTarget lost explicit port: got %q", ms.TraceTarget)
	}
	mod.JumpToTraceTarget("http://example.com/status")
	if ms.TraceTarget != "http://example.com" {
		t.Fatalf("JumpToTraceTarget lost http port 80: got %q", ms.TraceTarget)
	}
	mod.JumpToDNSCompare("https://github.com/openai/codex")
	if mod.netTab != netTabTools || mod.ensureSysNetUI().DNSDomain != "github.com" {
		t.Fatalf("JumpToDNSCompare unexpected state: tab=%d domain=%q", mod.netTab, mod.ensureSysNetUI().DNSDomain)
	}
	mod.JumpToTLSInspect("https://api.anthropic.com")
	if mod.netTab != netTabTools || mod.ensureSysNetUI().TLSTarget != "api.anthropic.com:443" {
		t.Fatalf("JumpToTLSInspect unexpected state: tab=%d target=%q", mod.netTab, mod.ensureSysNetUI().TLSTarget)
	}
	mod.JumpToTLSInspect("https://127.0.0.1:8443/v1")
	if mod.ensureSysNetUI().TLSTarget != "127.0.0.1:8443" {
		t.Fatalf("JumpToTLSInspect lost explicit port: got %q", mod.ensureSysNetUI().TLSTarget)
	}
}

type countingGeoCache struct {
	gets atomic.Int32
}

func (c *countingGeoCache) Get(_ string) ([]byte, bool) {
	c.gets.Add(1)
	return nil, false
}

func (c *countingGeoCache) Put(_ string, _ []byte) {}

func TestNetworkMapReviewRegressions(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	t.Run("TopologyIgnoresProxiedLocalIP", func(t *testing.T) {
		h := newMockNetworkHost(t, false)
		mod := New()
		if err := mod.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		ms := mod.ensureRouteMapUI()
		ms.Mode = mapModeTopology
		ms.ExitAudit.DomesticExit = netcheck.GeoPoint{
			IP: "114.242.18.92", Lat: 31.23, Lon: 121.47, City: "Shanghai", CountryCode: "CN", Resolved: true,
		}
		ms.TopoGeoMap["127.0.0.1"] = ms.ExitAudit.DomesticExit
		mod.netReport = netcheck.CheckReport{
			Results: []netcheck.ProbeResult{
				{
					Target: netcheck.ProbeTarget{
						ID: "api-openai", Name: "OpenAI API", URL: "https://api.openai.com/v1/models", Category: netcheck.CatAIAPI,
					},
					Status:     netcheck.StatusAuthOK,
					Reachable:  true,
					TotalMs:    120,
					ResolvedIP: "127.0.0.1",
					ViaProxy:   "http://127.0.0.1:7897",
				},
			},
		}

		scene := mod.buildTopologyMapScene(ms)
		var found *geoMapNode
		for i := range scene.Nodes {
			if scene.Nodes[i].ID == "topo-api-openai" {
				found = &scene.Nodes[i]
				break
			}
		}
		if found == nil {
			t.Fatal("missing topo-api-openai node in topology scene")
		}
		distKm := netcheck.HaversineDistanceKm(found.Coord, netcheck.MapCoord{Lon: 121.47, Lat: 31.23})
		if distKm < 5000 {
			t.Fatalf("proxied OpenAI target was erroneously pinned near local proxy city (dist=%.1fkm, coord=%+v)", distKm, found.Coord)
		}
		if found.IP != "" {
			t.Fatalf("proxied target node must not expose local proxy 127.0.0.1 as server IP, got %q", found.IP)
		}
	})

	t.Run("ProxySwitchCancelsInFlightFirstExitAudit", func(t *testing.T) {
		h := newMockNetworkHost(t, false)
		mod := New()
		if err := mod.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		ms := mod.ensureRouteMapUI()
		ms.ExitAuditLoaded = false

		started := make(chan struct{})
		release := make(chan struct{})
		done := make(chan struct{})
		var firstCanceled atomic.Bool

		mod.exitAuditRunner = func(ctx context.Context, opts netcheck.ExitAuditOptions, _ *netcheck.GeoResolver) netcheck.ExitAuditReport {
			close(started)
			<-ctx.Done()
			firstCanceled.Store(true)
			<-release
			defer close(done)
			return netcheck.ExitAuditReport{
				ProxyMode:  opts.Mode,
				GlobalExit: netcheck.GeoPoint{IP: "198.51.100.77", City: "StaleCity", Lat: 35.68, Lon: 139.69, Resolved: true},
			}
		}

		mod.RefreshExitAuditAsync()
		<-started
		if ms.ExitAuditLoaded || !ms.ExitAuditRunning {
			t.Fatalf("expected in-flight first exit audit: loaded=%v running=%v", ms.ExitAuditLoaded, ms.ExitAuditRunning)
		}

		mod.SetNetworkProxyMode(netcheck.ProxyCustom)
		close(release)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for canceled exit audit goroutine")
		}
		if !firstCanceled.Load() {
			t.Fatal("expected switching proxy mode to cancel in-flight first exit audit")
		}
		if ms.ExitAudit.GlobalExit.IP != "" || ms.ExitAuditLoaded {
			t.Fatalf("stale exit audit result overwrote current mode: loaded=%v exit=%+v", ms.ExitAuditLoaded, ms.ExitAudit.GlobalExit)
		}
	})

	t.Run("VectorBasemapCacheInvalidatesOnCanvasShift", func(t *testing.T) {
		h := newMockNetworkHost(t, true)
		mod := New()
		if err := mod.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		ms := mod.ensureRouteMapUI()
		p1, _ := mod.ensureVectorBasemapPaths(ms, ui.Rect{X: 12, Y: 20, W: 900, H: 380}, ms.Zoom, ms.PanX, ms.PanY)
		p2, _ := mod.ensureVectorBasemapPaths(ms, ui.Rect{X: 12, Y: 20, W: 900, H: 380}, ms.Zoom, ms.PanX, ms.PanY)
		if len(p1) == 0 || &p1[0] != &p2[0] {
			t.Fatal("expected cache hit when rect and camera are unchanged")
		}
		p3, _ := mod.ensureVectorBasemapPaths(ms, ui.Rect{X: 12, Y: 160, W: 900, H: 380}, ms.Zoom, ms.PanX, ms.PanY)
		if len(p3) == 0 || &p1[0] == &p3[0] {
			t.Fatal("expected vector basemap cache to rebuild when canvas Y position shifts with same W/H")
		}
	})

	t.Run("ZeroSyncStorageReadsAndCachedArcGeometry", func(t *testing.T) {
		h := newMockNetworkHost(t, false)
		mod := New()
		if err := mod.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		ms := mod.ensureRouteMapUI()
		counter := &countingGeoCache{}
		ms.GeoResolver = netcheck.NewGeoResolver(counter)
		ms.Mode = mapModeConnections
		ms.LiveConns = []sysnet.ActiveConnection{
			{Protocol: "tcp", RemoteAddr: "203.0.113.99", RemotePort: 443, State: "ESTABLISHED", PID: 100, ProcessName: "codex.exe", Category: "codex"},
		}

		for i := 0; i < 60; i++ {
			_ = mod.buildGeoMapScene()
		}
		if got := counter.gets.Load(); got != 0 {
			t.Fatalf("expected 0 persistent storage reads across 60 scene builds, got %d", got)
		}

		// 验证大圆弧几何缓存：同一相机连续渲染 8 帧动画只构建一次大圆弧几何，后续帧零重算
		modDemo := New()
		hDemo := newMockNetworkHost(t, true)
		if err := modDemo.Init(hDemo); err != nil {
			t.Fatalf("Init demo: %v", err)
		}
		modDemo.netTab = netTabMap
		msDemo := modDemo.ensureRouteMapUI()
		msDemo.Mode = mapModeTrace
		msDemo.Style = mapStyleVector
		pal := uikit.PaletteFor(true)
		scene := modDemo.buildGeoMapScene()
		tt := ui.NewTesterWith(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				modDemo.Render(pal)
			})
		}, 1280, 800, ui.TesterOptions{
			Dark: true,
			Now:  time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
		})
		tt.Frame()
		firstBuilds := msDemo.arcGeomBuilds
		if firstBuilds == 0 || firstBuilds > len(scene.Arcs) {
			t.Fatalf("unexpected initial arc geom builds: got %d (arcs=%d)", firstBuilds, len(scene.Arcs))
		}
		for i := 0; i < 8; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
		if msDemo.arcGeomBuilds != firstBuilds {
			t.Fatalf("expected 0 arc geometry rebuilds across animation frames with static camera: before=%d after=%d", firstBuilds, msDemo.arcGeomBuilds)
		}
	})

	t.Run("PrivacyModeMasksTargetHostAndMapLabels", func(t *testing.T) {
		h := newMockNetworkHost(t, true)
		h.cfg.PrivacyMask = true
		mod := New()
		if err := mod.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		mod.netTab = netTabMap
		ms := mod.ensureRouteMapUI()
		ms.Mode = mapModeTrace
		ms.TraceSession.TargetHost = "203.0.113.19"
		ms.TraceSession.TargetIP = "203.0.113.19"
		ms.TraceSession.Hops = []netcheck.RouteHop{
			{
				TTL: 1, IP: "203.0.113.19", Hostname: "203.0.113.19",
				Geo:  netcheck.GeoPoint{IP: "203.0.113.19", Lat: 37.77, Lon: -122.42, City: "San Francisco", CountryCode: "US", Resolved: true},
				Sent: 3, Received: 3, AvgMs: 42.0, IsTarget: true,
			},
		}
		ms.SelectedNodeID = "hop-1"

		pal := uikit.PaletteFor(true)
		tt := ui.NewTesterWith(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				mod.Render(pal)
			})
		}, 1280, 800, ui.TesterOptions{
			Dark: true,
			Now:  time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
		})
		tt.Frame()
		foundMasked := false
		for _, txt := range tt.Texts() {
			if strings.Contains(txt, "203.0.113.19") {
				t.Fatalf("privacy mode leaked raw target IP in rendered text: %q", txt)
			}
			if strings.Contains(txt, "203.0.*.*") {
				foundMasked = true
			}
			if strings.Contains(txt, "203.0.*.* (203.0.*.*)") {
				t.Fatalf("privacy mode duplicated masked IP label: %q", txt)
			}
		}
		if !foundMasked {
			t.Fatal("expected masked IP 203.0.*.* to be rendered in privacy mode")
		}
	})

	t.Run("LeavingMapOrModuleCancelsContinuousTrace", func(t *testing.T) {
		mod, _ := newMapContextModule(t)
		mod.netLiveChecked = true
		mod.exitAuditRunner = func(_ context.Context, opts netcheck.ExitAuditOptions, _ *netcheck.GeoResolver) netcheck.ExitAuditReport {
			return netcheck.ExitAuditReport{ProxyMode: opts.Mode}
		}
		mod.netTab = netTabMap
		ms := mod.ensureRouteMapUI()
		ms.Mode = mapModeTrace

		ctxCh := make(chan context.Context, 2)
		mod.routeTraceRunner = func(ctx context.Context, opts netcheck.RouteTraceOptions, _ *netcheck.GeoResolver, _ func(netcheck.RouteTraceSession)) netcheck.RouteTraceSession {
			ctxCh <- ctx
			<-ctx.Done()
			return netcheck.RouteTraceSession{TargetHost: opts.Target, Running: false}
		}

		// 1. 离开地图子页签必须取消持续追踪
		mod.StartRouteTraceAsync("api.openai.com", true)
		ctx1 := <-ctxCh
		mod.setActiveTab(netTabDiag)
		select {
		case <-ctx1.Done():
		case <-time.After(1 * time.Second):
			t.Fatal("switching away from netTabMap did not cancel active continuous trace")
		}
		if ms.TraceRunning {
			t.Fatal("expected TraceRunning=false after switching away from netTabMap")
		}

		// 2. 离开整个网络模块（OnLeave）必须取消持续追踪
		mod.netTab = netTabMap
		mod.StartRouteTraceAsync("api.openai.com", true)
		ctx2 := <-ctxCh
		mod.OnLeave()
		select {
		case <-ctx2.Done():
		case <-time.After(1 * time.Second):
			t.Fatal("OnLeave did not cancel active continuous trace")
		}
		if ms.TraceRunning {
			t.Fatal("expected TraceRunning=false after OnLeave")
		}
	})

	t.Run("CustomProxyAddressEditInvalidatesAudit", func(t *testing.T) {
		h := newMockNetworkHost(t, false)
		mod := New()
		if err := mod.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		defer func() { _ = mod.Shutdown(context.Background()) }()
		mod.netLiveChecked = true
		mod.netMode = netcheck.ProxyCustom
		mod.netCustomProxy = "http://127.0.0.1:7890"
		ms := mod.ensureRouteMapUI()
		ms.ExitAuditLoaded = true
		ms.ExitAuditProxyKey = mod.currentProxyContextKey()
		ms.ExitAudit = netcheck.ExitAuditReport{
			ProxyMode:      netcheck.ProxyCustom,
			EffectiveProxy: "http://127.0.0.1:7890",
			GlobalExit:     netcheck.GeoPoint{IP: "198.51.100.10", City: "OldCity", Lat: 35.68, Lon: 139.69, Resolved: true},
		}

		// 修改为不完整地址时，旧体检立即失效且不发无效请求
		mod.SetCustomProxyAddress("http://")
		if ms.ExitAuditLoaded || ms.ExitAudit.EffectiveProxy != "" || ms.ExitAudit.GlobalExit.IP != "" {
			t.Fatalf("editing custom proxy must immediately invalidate stale audit: loaded=%v audit=%+v", ms.ExitAuditLoaded, ms.ExitAudit)
		}

		// 恢复旧体检后再直接修改 netCustomProxy 为新端口 7999 并走 EnsureExitAuditLoaded，必须抛弃 7890 并用 7999 重测
		ms.ExitAuditLoaded = true
		ms.ExitAuditProxyKey = "custom|http://127.0.0.1:7890"
		ms.ExitAudit = netcheck.ExitAuditReport{
			ProxyMode:      netcheck.ProxyCustom,
			EffectiveProxy: "http://127.0.0.1:7890",
			GlobalExit:     netcheck.GeoPoint{IP: "198.51.100.10", City: "OldCity", Lat: 35.68, Lon: 139.69, Resolved: true},
		}
		auditedCh := make(chan string, 1)
		mod.exitAuditRunner = func(_ context.Context, opts netcheck.ExitAuditOptions, _ *netcheck.GeoResolver) netcheck.ExitAuditReport {
			auditedCh <- opts.CustomProxy
			return netcheck.ExitAuditReport{
				ProxyMode:      opts.Mode,
				EffectiveProxy: opts.CustomProxy,
				GlobalExit:     netcheck.GeoPoint{IP: "198.51.100.99", City: "NewCity", Lat: 1.35, Lon: 103.82, Resolved: true},
			}
		}
		mod.netCustomProxy = "http://127.0.0.1:7999"
		mod.EnsureExitAuditLoaded(false)
		select {
		case gotProxy := <-auditedCh:
			if gotProxy != "http://127.0.0.1:7999" {
				t.Fatalf("expected refreshed audit for 7999, got %q", gotProxy)
			}
		case <-time.After(1 * time.Second):
			t.Fatal("timed out waiting for refreshed exit audit after custom proxy edit")
		}
		deadline := time.Now().Add(1 * time.Second)
		for time.Now().Before(deadline) {
			h.uiMu.Lock()
			ready := ms.ExitAuditLoaded && ms.ExitAudit.EffectiveProxy == "http://127.0.0.1:7999"
			h.uiMu.Unlock()
			if ready {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !ms.ExitAuditLoaded || ms.ExitAudit.EffectiveProxy != "http://127.0.0.1:7999" || ms.ExitAudit.GlobalExit.City != "NewCity" {
			t.Fatalf("expected updated audit for 7999, got loaded=%v proxy=%q city=%q",
				ms.ExitAuditLoaded, ms.ExitAudit.EffectiveProxy, ms.ExitAudit.GlobalExit.City)
		}
	})

	t.Run("DomesticTargetWithViaProxyDrawsProxyArc", func(t *testing.T) {
		h := newMockNetworkHost(t, false)
		mod := New()
		if err := mod.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		ms := mod.ensureRouteMapUI()
		ms.Mode = mapModeTopology
		ms.ExitAudit.DomesticExit = netcheck.GeoPoint{
			IP: "114.242.18.92", Lat: 31.23, Lon: 121.47, City: "Shanghai", CountryCode: "CN", Resolved: true,
		}
		ms.ExitAudit.GlobalExit = netcheck.GeoPoint{
			IP: "103.152.220.44", Lat: 35.68, Lon: 139.69, City: "Tokyo", CountryCode: "JP", Resolved: true,
		}
		mod.netReport = netcheck.CheckReport{
			Results: []netcheck.ProbeResult{
				{
					Target: netcheck.ProbeTarget{
						ID: "dom-baidu", Name: "Baidu", URL: "https://www.baidu.com", Category: netcheck.CatDomestic,
					},
					Status:    netcheck.StatusOK,
					Reachable: true,
					TotalMs:   88,
					ViaProxy:  "http://127.0.0.1:7897",
				},
			},
		}
		scene := mod.buildTopologyMapScene(ms)
		var arcFrom string
		for _, a := range scene.Arcs {
			if a.ToID == "topo-dom-baidu" {
				arcFrom = a.FromID
				break
			}
		}
		if arcFrom != "proxy-exit" {
			t.Fatalf("proxied domestic target must originate from proxy-exit, got %q", arcFrom)
		}
	})

	t.Run("LiveConnectionsPublishImmediatelyWithoutWaitingSlowGeoIP", func(t *testing.T) {
		h := newMockNetworkHost(t, false)
		mod := New()
		if err := mod.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		defer func() { _ = mod.Shutdown(context.Background()) }()
		mod.netMode = netcheck.ProxyDirect
		mod.liveConnsLister = func(_ context.Context, _ bool) ([]sysnet.ActiveConnection, error) {
			return []sysnet.ActiveConnection{
				{Protocol: "tcp", RemoteAddr: "198.51.100.11", RemotePort: 443, State: "ESTABLISHED", PID: 123, ProcessName: "codex.exe", Category: "codex"},
				{Protocol: "tcp", RemoteAddr: "198.51.100.12", RemotePort: 443, State: "ESTABLISHED", PID: 124, ProcessName: "claude.exe", Category: "claude"},
			}, nil
		}

		t0 := time.Now()
		mod.RefreshLiveConnectionsAsync(true)
		ms := mod.ensureRouteMapUI()
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			h.uiMu.Lock()
			ready := ms.LiveLoaded && !ms.LiveScanning && len(ms.LiveConns) == 2
			h.uiMu.Unlock()
			if ready {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		elapsed := time.Since(t0)
		h.uiMu.Lock()
		loaded, scanning, connCount := ms.LiveLoaded, ms.LiveScanning, len(ms.LiveConns)
		h.uiMu.Unlock()
		if !loaded || scanning || connCount != 2 || elapsed > 500*time.Millisecond {
			t.Fatalf("live connections must publish immediately before slow GeoIP finishes: loaded=%v scanning=%v conns=%d elapsed=%v",
				loaded, scanning, connCount, elapsed)
		}
	})

	t.Run("ProxyStreamingPreservesResultsOnManualStop", func(t *testing.T) {
		h := newMockNetworkHost(t, false)
		mod := New()
		if err := mod.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		defer func() { _ = mod.Shutdown(context.Background()) }()
		mod.netMode = netcheck.ProxyCustom
		mod.netCustomProxy = "http://127.0.0.1:18080"
		ms := mod.ensureRouteMapUI()

		round1Done := make(chan struct{}, 1)
		mod.routeTraceRunner = func(ctx context.Context, opts netcheck.RouteTraceOptions, res *netcheck.GeoResolver, onUpdate func(netcheck.RouteTraceSession)) netcheck.RouteTraceSession {
			opts.RoundInterval = 200 * time.Millisecond
			opts.MaxRounds = 10
			opts.ProbeTCPFunc = func(_ context.Context, dst string, _ int, ttl int, _ time.Duration) sysnet.TraceHopProbe {
				return sysnet.TraceHopProbe{TTL: ttl, IP: dst, RTTMs: 1.2, Reached: true, Proto: "tcp"}
			}
			opts.ProxyProbeFunc = func(_ context.Context, _ *http.Client, _ string, _ time.Duration) sysnet.TraceHopProbe {
				return sysnet.TraceHopProbe{RTTMs: 45.0, Reached: true, Proto: "http_proxy"}
			}
			return netcheck.RunRouteTrace(ctx, opts, res, func(snap netcheck.RouteTraceSession) {
				if onUpdate != nil {
					onUpdate(snap)
				}
				if snap.Rounds >= 1 && len(snap.Hops) > 0 {
					select {
					case round1Done <- struct{}{}:
					default:
					}
				}
			})
		}

		mod.StartRouteTraceAsync("https://api.openai.com", true)
		select {
		case <-round1Done:
		case <-time.After(1 * time.Second):
			t.Fatal("timed out waiting for streamed round 1 progress")
		}
		mod.StopRouteTrace()
		h.uiMu.Lock()
		rounds, hops, running := ms.TraceSession.Rounds, len(ms.TraceSession.Hops), ms.TraceRunning
		h.uiMu.Unlock()
		if running || rounds < 1 || hops == 0 {
			t.Fatalf("manual stop must preserve streamed proxy trace progress: running=%v rounds=%d hops=%d", running, rounds, hops)
		}
	})
}

func TestNetworkHeadlessRenderAllTabs(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockNetworkHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	for _, dark := range []bool{false, true} {
		pal := uikit.PaletteFor(dark)
		for tab := netTabDiag; tab <= netTabTools; tab++ {
			mod.netTab = tab
			tt := ui.NewTesterWith(func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					mod.Render(pal)
				})
			}, 1280, 800, ui.TesterOptions{
				Dark: dark,
				Now:  time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
			})
			tt.Frame()
			if len(tt.Texts()) == 0 {
				t.Fatalf("expected non-empty rendered text for tab %d (dark=%v)", tab, dark)
			}
		}

		// 覆盖链路地图的全部 3 种视图模式 × 2 种底图风格（矢量轮廓 + 赛博点阵）
		mod.netTab = netTabMap
		ms := mod.ensureRouteMapUI()
		for _, mode := range []string{mapModeTrace, mapModeTopology, mapModeConnections} {
			for _, style := range []string{mapStyleVector, mapStyleDotMatrix} {
				ms.Mode = mode
				ms.Style = style
				tt := ui.NewTesterWith(func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
						mod.Render(pal)
					})
				}, 1280, 800, ui.TesterOptions{
					Dark: dark,
					Now:  time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
				})
				tt.Frame()
				if len(tt.Texts()) == 0 {
					t.Fatalf("expected non-empty map render for mode=%s style=%s dark=%v", mode, style, dark)
				}
			}
		}
	}
}

func TestNetworkMapPointerZoomPanAndIdleAnimationGuard(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	h := newMockNetworkHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.netTab = netTabMap
	ms := mod.ensureRouteMapUI()
	ms.Mode = mapModeTrace
	ms.Style = mapStyleVector
	pal := uikit.PaletteFor(true)

	tt := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
		})
	}, 1280, 800, ui.TesterOptions{
		Dark: true,
		Now:  time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
	})
	tt.Frame()
	if !ms.HasRect || ms.LastRect.W < 400 || ms.LastRect.H < 250 {
		t.Fatalf("expected valid canvas rect after render, got has=%v rect=%+v", ms.HasRect, ms.LastRect)
	}

	cx := ms.LastRect.X + ms.LastRect.W*0.5
	cy := ms.LastRect.Y + ms.LastRect.H*0.5
	z0 := ms.Zoom
	tt.Wheel(ui.Point{X: cx, Y: cy}, 0, -120, false, 0)
	tt.Frame()
	if ms.Zoom <= z0 {
		t.Fatalf("expected scroll-up wheel to zoom in: before=%v after=%v", z0, ms.Zoom)
	}

	pan0 := ms.PanX
	tt.Press(ui.Point{X: cx, Y: cy}, 0)
	tt.MoveTo(ui.Point{X: cx + 60, Y: cy + 25})
	tt.Release(ui.Point{X: cx + 60, Y: cy + 25})
	tt.Frame()
	if ms.PanX == pan0 {
		t.Fatalf("expected left-drag to pan map horizontally: before=%v after=%v", pan0, ms.PanX)
	}

	// 暂停流光后必须停止动画帧唤醒，满足空载零 GPU 占用红线
	ms.AnimPaused = true
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if tt.FrameRequested() {
		t.Fatalf("expected no pending animation frames when map flow animation is paused")
	}
}

func TestNetworkMyGo1ReactivityAndFocusStability(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockNetworkHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	pal := uikit.PaletteFor(true)
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
		})
	}, 1280, 820, ui.TesterOptions{
		Dark: true,
		Now:  time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
	})
	tt.Frame()

	// 1. Proxy mode switch to Custom shows custom proxy input and keeps focus while typing
	if err := tt.Click(i18n.T("t_network_proxy_custom")); err != nil {
		t.Fatalf("click custom proxy mode: %v", err)
	}
	if mod.netMode != netcheck.ProxyCustom {
		t.Fatalf("expected netMode=custom after click, got %q", mod.netMode)
	}
	if err := tt.Focus(i18n.T("t_network_proxy_custom_a11y")); err != nil {
		t.Fatalf("focus custom proxy input: %v", err)
	}
	tt.Type("http://127.0.0.1:7897")
	if mod.netCustomProxy != "http://127.0.0.1:7897" {
		t.Fatalf("expected netCustomProxy updated, got %q", mod.netCustomProxy)
	}
	if !tt.Focused(i18n.T("t_network_proxy_custom_a11y")) {
		t.Fatalf("custom proxy input lost focus while typing")
	}

	// 2. Switch to Ports tab and verify live search keeps focus while filtering
	portsTabLabel := i18n.Tf("t_sysnet_tab_ports_count", i18n.Args{"count": len(mod.ensureSysNetUI().Ports)})
	if err := tt.Click(portsTabLabel); err != nil {
		t.Fatalf("click ports tab: %v", err)
	}
	if mod.netTab != netTabPorts {
		t.Fatalf("expected netTabPorts, got %d", mod.netTab)
	}
	if err := tt.Focus(i18n.T("t_sysnet_ports_search_a11y")); err != nil {
		t.Fatalf("focus port search input: %v", err)
	}
	tt.Type("ollama")
	if mod.ensureSysNetUI().PortSearch != "ollama" {
		t.Fatalf("expected PortSearch=ollama, got %q", mod.ensureSysNetUI().PortSearch)
	}
	if !tt.Focused(i18n.T("t_sysnet_ports_search_a11y")) {
		t.Fatalf("port search input lost focus while filtering live")
	}
	if !tt.HasText("ollama.exe") || tt.HasText("mihomo.exe") {
		t.Fatalf("expected live filtered port list to show ollama.exe and hide mihomo.exe")
	}
	// Clicking clear resets both struct field and input
	if err := tt.Click(i18n.T("t_common_clear")); err != nil {
		t.Fatalf("click clear port search: %v", err)
	}
	if mod.ensureSysNetUI().PortSearch != "" || !tt.HasText("mihomo.exe") {
		t.Fatalf("expected port search cleared, got %q", mod.ensureSysNetUI().PortSearch)
	}

	// 3. Switch to Hosts tab and verify profile selection & editor stays stable on toggle
	hostsTabLabel := i18n.Tf("t_sysnet_tab_hosts_conflict", i18n.Args{"count": len(mod.ensureSysNetUI().HostsConflicts)})
	if err := tt.Click(hostsTabLabel); err != nil {
		t.Fatalf("click hosts tab: %v", err)
	}
	if mod.netTab != netTabHosts {
		t.Fatalf("expected netTabHosts, got %d", mod.netTab)
	}
	st := mod.ensureSysNetUI()
	edBefore := st.HostsEditorState
	if edBefore == nil {
		t.Fatalf("expected HostsEditorState initialized")
	}
	// Toggling Save Draft / System Base switching works reactively
	if err := tt.Click(i18n.T("t_sysnet_hosts_sys_base")); err != nil {
		t.Fatalf("click system base hosts: %v", err)
	}
	if st.SelectedProfileID != sysNetHostsSystemBaseID {
		t.Fatalf("expected system base selected, got %q", st.SelectedProfileID)
	}
	if err := tt.Click("Local Microservices"); err != nil {
		t.Fatalf("click Local Microservices hosts profile: %v", err)
	}
	if st.SelectedProfileID != "local_dev" {
		t.Fatalf("expected local_dev selected, got %q", st.SelectedProfileID)
	}

	// 4. Switch to Tools tab and verify Proxy preset & DNS quick chip sync reactively
	if err := tt.Click(i18n.T("t_sysnet_tab_proxy_tools")); err != nil {
		t.Fatalf("click tools tab: %v", err)
	}
	if mod.netTab != netTabTools {
		t.Fatalf("expected netTabTools, got %d", mod.netTab)
	}
	if err := tt.Click("Verge 7897"); err != nil {
		t.Fatalf("click proxy preset Verge 7897: %v", err)
	}
	if st.ProxyServer != "127.0.0.1:7897" || !st.ProxyEnabled {
		t.Fatalf("expected proxy preset applied, got server=%q enabled=%v", st.ProxyServer, st.ProxyEnabled)
	}
	if err := tt.Click("claude.ai"); err != nil {
		t.Fatalf("click DNS quick domain claude.ai: %v", err)
	}
	if st.DNSDomain != "claude.ai" || len(st.DNSResults) == 0 {
		t.Fatalf("expected DNS quick compare ran for claude.ai, got domain=%q results=%d", st.DNSDomain, len(st.DNSResults))
	}
	// Scroll down to CIDR subnet card and verify live typing keeps focus
	for i := 0; i < 6; i++ {
		tt.Scroll(ui.Point{X: 300, Y: 500}, 0, 400)
	}
	if err := tt.Click("10.0.0.0/16"); err != nil {
		t.Fatalf("click subnet preset: %v", err)
	}
	if st.SubnetInput != "10.0.0.0/16" || st.SubnetResult == nil || st.SubnetResult.NetworkAddr != "10.0.0.0" {
		t.Fatalf("expected subnet recalculated for 10.0.0.0/16, got input=%q res=%+v", st.SubnetInput, st.SubnetResult)
	}
	titleRect, ok := tt.Find(i18n.T("t_sysnet_subnet_title"))
	if !ok {
		t.Fatalf("could not locate subnet card title")
	}
	tt.ClickAt(ui.Point{X: titleRect.X + 60, Y: titleRect.Y + titleRect.H + 22})
	if active, _ := tt.TextInputActive(); !active {
		t.Fatalf("expected subnet input to take text focus on click")
	}
	tt.Key(0, ui.KeyEnd)
	tt.Key(0, ui.KeyBackspace)
	tt.Key(0, ui.KeyBackspace)
	tt.Type("24")
	if active, _ := tt.TextInputActive(); !active {
		t.Fatalf("subnet input lost focus during live CIDR edit")
	}
	if st.SubnetInput != "10.0.0.0/24" || st.SubnetResult == nil || st.SubnetResult.CIDR != "10.0.0.0/24" {
		t.Fatalf("expected live subnet update to 10.0.0.0/24, got input=%q res=%+v", st.SubnetInput, st.SubnetResult)
	}

	// 5. Switch to Speedtest tab and click Dual Speedtest
	speedTabLabel := i18n.Tf("t_network_tab_speed_count", i18n.Args{"count": len(mod.speedWS.History)})
	if err := tt.Click(speedTabLabel); err != nil {
		t.Fatalf("click speed tab: %v", err)
	}
	if mod.netTab != netTabSpeed {
		t.Fatalf("expected netTabSpeed, got %d", mod.netTab)
	}
	prevHist := len(mod.speedWS.History)
	if err := tt.Click(i18n.T("t_speedtest_btn_dual")); err != nil {
		t.Fatalf("click dual speedtest: %v", err)
	}
	if len(mod.speedWS.History) != prevHist+2 {
		t.Fatalf("expected dual speedtest click to append 2 history items, got before=%d after=%d", prevHist, len(mod.speedWS.History))
	}

	// 6. Verify MyGo 1.0 reactive graph diagnostics are completely clean
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned-scope signal writes: %v", ow)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestNetworkReactivityFineGrainedBudget(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockNetworkHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	ms := mod.ensureRouteMapUI()
	ms.AnimPaused = true
	pal := uikit.PaletteFor(true)

	tt := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
		})
	}, 1280, 820, ui.TesterOptions{
		Dark: true,
		Now:  time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC),
	})
	tt.Frame()

	// 1. Unrelated global uikit.BumpUI() must rebuild 0 nodes across all 6 network tabs.
	for tab := netTabDiag; tab <= netTabTools; tab++ {
		mod.setActiveTab(tab)
		tt.Frame()
		before := tt.Stats()
		uikit.BumpUI()
		tt.Frame()
		after := tt.Stats()
		if made := after.Made - before.Made; made != 0 {
			t.Fatalf("tab %d: unrelated global BumpUI rebuilt %d nodes, want 0", tab, made)
		}
	}

	// 2. Diag tab: live progress ticks via probeRev must update text & bar width with 0 node rebuilds.
	mod.setActiveTab(netTabDiag)
	mod.netRunning = true
	mod.netDone = 2
	mod.netTotal = 12
	mod.netCurrentLabel = "github.com"
	mod.probeRev.Bump()
	tt.Frame()

	beforeProg := tt.Stats()
	mod.netDone = 7
	mod.netCurrentLabel = "api.openai.com"
	mod.probeRev.Bump()
	tt.Frame()
	afterProg := tt.Stats()
	if made := afterProg.Made - beforeProg.Made; made != 0 {
		t.Fatalf("diag live progress tick rebuilt %d nodes, want 0", made)
	}
	if !tt.HasText("api.openai.com") {
		t.Fatalf("expected updated diag progress target text to render")
	}
	mod.netRunning = false
	mod.probeRev.Bump()
	tt.Frame()

	// 3. Speedtest tab: live HUD telemetry (ping/jitter/progress/stage) updates with 0 node rebuilds.
	mod.setActiveTab(netTabSpeed)
	mod.speedWS.Running = true
	mod.speedWS.Phase = netcheck.PhaseDownload
	mod.speedWS.CurrentMbps = 240.0
	mod.speedWS.Progress = 0.35
	mod.speedWS.StageLabel = "Downloading..."
	mod.speedWS.Live.PingMs = 42.1
	mod.speedWS.Live.MinPingMs = 39.8
	mod.speedWS.Live.JitterMs = 2.4
	mod.speedWS.Live.DownloadMbps = 240.0
	mod.speedWS.Live.PeakDownMbps = 260.0
	mod.speedRev.Bump()
	mod.tabRev.Bump()
	tt.Frame()

	beforeSpeed := tt.Stats()
	mod.speedWS.Progress = 0.62
	mod.speedWS.Live.PingMs = 41.3
	mod.speedWS.Live.JitterMs = 1.9
	mod.speedWS.Live.DownloadedBytes += 8 << 20
	mod.speedRev.Bump()
	tt.Frame()
	afterSpeed := tt.Stats()
	if made := afterSpeed.Made - beforeSpeed.Made; made != 0 {
		t.Fatalf("speedtest HUD telemetry tick rebuilt %d nodes, want 0", made)
	}
	if !tt.HasText("62%") || !tt.HasText("41.3 ms") {
		t.Fatalf("expected updated speedtest HUD progress/ping text to render")
	}
	mod.speedWS.Running = false
	mod.speedRev.Bump()
	mod.tabRev.Bump()
	tt.Frame()

	// 4. Ports tab: 10s perf telemetry refresh must update CPU/RAM/GPU gauges with 0 node rebuilds.
	mod.setActiveTab(netTabPorts)
	tt.Frame()
	st := mod.ensureSysNetUI()
	beforePerf := tt.Stats()
	st.Perf.CPUPercent = 37.5
	st.Perf.MemPercent = 63.0
	st.Perf.MemUsedMB = 20480
	st.Perf.GPU.UtilPercent = 41
	st.Perf.GPU.TempC = 58
	mod.sysnetRev.Bump()
	tt.Frame()
	afterPerf := tt.Stats()
	if made := afterPerf.Made - beforePerf.Made; made != 0 {
		t.Fatalf("ports perf telemetry tick rebuilt %d nodes, want 0", made)
	}
	if !tt.HasText("37.5%") || !tt.HasText("63%") {
		t.Fatalf("expected updated CPU/RAM perf gauge text to render")
	}

	// 5. Verify reactive graph invariants across the entire run.
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned-scope signal writes: %v", ow)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestNetworkCaptureVisualSnapshots(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("CAPTURE_NETMAP_DIR"))
	if outDir == "" {
		t.Skip("set CAPTURE_NETMAP_DIR to capture 2x offscreen network visual snapshots")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", outDir, err)
	}

	prev := i18n.Active()
	defer i18n.SetActive(prev)

	capture := func(filename, locale string, dark bool, tab int, mode, style string, hoverTarget bool) {
		t.Helper()
		i18n.SetActive(locale)
		h := newMockNetworkHost(t, true)
		h.locale = locale
		mod := New()
		if err := mod.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		mod.netTab = tab
		ms := mod.ensureRouteMapUI()
		if mode != "" {
			ms.Mode = mode
		}
		if style != "" {
			ms.Style = style
		}
		if hoverTarget {
			ms.SelectedNodeID = "hop-6"
		}
		pal := uikit.PaletteFor(dark)
		dir := ui.LeftToRight
		if i18n.IsRTL(locale) {
			dir = ui.RightToLeft
		}
		tt := ui.NewTesterWith(func() {

			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.SurfaceSub)).Direction(dir).Children(func() {
				mod.Render(pal)
			})
		}, 1280, 820, ui.TesterOptions{
			Dark: dark,
			Now:  time.Date(2026, 12, 6, 12, 0, 1, 350000000, time.UTC),
		})
		tt.SetLocale(locale)
		tt.SetScale(1.5)
		tt.Frame()
		tt.Advance(60 * time.Millisecond)
		tt.Frame()
		img := tt.Image()
		if img == nil {
			t.Fatalf("nil image for %s", filename)
		}
		f, err := os.Create(filepath.Join(outDir, filename))
		if err != nil {
			t.Fatalf("create %s: %v", filename, err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatalf("encode %s: %v", filename, err)
		}
	}

	capture("01_diag_exit_waterfall_dark.png", "zh-Hans", true, netTabDiag, "", "", false)
	capture("02_diag_exit_waterfall_light.png", "zh-Hans", false, netTabDiag, "", "", false)
	capture("03_map_trace_vector_dark.png", "zh-Hans", true, netTabMap, mapModeTrace, mapStyleVector, true)
	capture("04_map_trace_dotmatrix_dark.png", "zh-Hans", true, netTabMap, mapModeTrace, mapStyleDotMatrix, false)
	capture("05_map_topology_vector_light.png", "zh-Hans", false, netTabMap, mapModeTopology, mapStyleVector, false)
	capture("06_map_connections_dotmatrix_dark.png", "zh-Hans", true, netTabMap, mapModeConnections, mapStyleDotMatrix, false)
	capture("07_map_trace_rtl_ar_dark.png", "ar", true, netTabMap, mapModeTrace, mapStyleVector, true)
}

func TestNetworkUILayerBoundaryAndNoHardcodedCJK(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		for _, imp := range file.Imports {
			pathVal, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(pathVal, "agent_deck/internal/workbench") || strings.HasPrefix(pathVal, "agent_deck/internal/shell") {
				t.Errorf("%s imports forbidden package %q", name, pathVal)
			}
			if strings.HasPrefix(pathVal, "agent_deck/internal/modules/") &&
				pathVal != "agent_deck/internal/modules/network" &&
				!strings.HasPrefix(pathVal, "agent_deck/internal/modules/network/") {
				t.Errorf("%s imports sibling module %q", name, pathVal)
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, uerr := strconv.Unquote(lit.Value)
			if uerr != nil {
				return true
			}
			for _, r := range val {
				if unicode.Is(unicode.Han, r) {
					t.Errorf("%s:%d hardcoded CJK literal %q", name, fset.Position(lit.Pos()).Line, val)
					break
				}
			}
			return true
		})
	}
}
