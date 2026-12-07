package ui

import (
	"context"
	"math"
	"testing"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSampleArcAtDistBinarySearch(t *testing.T) {
	t.Parallel()

	geom := cachedArcGeom{
		pixelSegs: [][]arcPt2{
			{{x: 0, y: 0}, {x: 10, y: 0}, {x: 10, y: 20}},
			{{x: 100, y: 0}, {x: 130, y: 0}},
		},
		segLens: [][]float64{
			{10, 20},
			{30},
		},
	}
	buildArcCumulativeIndex(&geom)

	if math.Abs(geom.totalLen-60) > 1e-6 {
		t.Fatalf("totalLen = %v, want 60", geom.totalLen)
	}
	if len(geom.cumLen) != 3 || geom.cumLen[0] != 10 || geom.cumLen[1] != 30 || geom.cumLen[2] != 60 {
		t.Fatalf("unexpected cumLen: %v", geom.cumLen)
	}

	cases := []struct {
		dist   float64
		wantX  float32
		wantY  float32
		wantOK bool
	}{
		{-1, 0, 0, false},
		{0, 0, 0, true},
		{5, 5, 0, true},
		{10, 10, 0, true},
		{20, 10, 10, true},
		{30, 10, 20, true},
		{45, 115, 0, true},
		{60, 130, 0, true},
		{99, 130, 0, true},
	}
	for _, tc := range cases {
		pt, ok := sampleArcAtDist(geom, tc.dist)
		if ok != tc.wantOK {
			t.Fatalf("dist=%v ok=%v, want %v", tc.dist, ok, tc.wantOK)
		}
		if !ok {
			continue
		}
		if math.Abs(float64(pt.x-tc.wantX)) > 1e-3 || math.Abs(float64(pt.y-tc.wantY)) > 1e-3 {
			t.Fatalf("dist=%v got (%v,%v), want (%v,%v)", tc.dist, pt.x, pt.y, tc.wantX, tc.wantY)
		}
	}
}

func TestGeoMapSceneCacheAndStaticAnimationReuse(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockNetworkHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	mod.netTab = netTabMap
	ms := mod.ensureRouteMapUI()
	ms.Mode = mapModeTrace
	ms.Style = mapStyleDotMatrix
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
	tt.Advance(16 * time.Millisecond)
	tt.Frame()

	buildsAfterWarmup := ms.sceneBuilds
	arcBuildsAfterWarmup := ms.arcGeomBuilds
	if buildsAfterWarmup == 0 || arcBuildsAfterWarmup == 0 {
		t.Fatalf("expected initial warmup builds > 0, got scene=%d arc=%d", buildsAfterWarmup, arcBuildsAfterWarmup)
	}
	if !ms.dotMatrixCache.valid || len(ms.dotMatrixCache.innerRects)+len(ms.dotMatrixCache.edgeRects) == 0 {
		t.Fatalf("expected precomputed dot-matrix basemap cache populated")
	}
	if !ms.gridCache.valid || ms.gridCache.gridPath == nil || !ms.nodeLayerCache.valid {
		t.Fatalf("expected static grid and node layer caches populated")
	}

	// Across 5 subsequent 60fps animation frames, zero scene or arc geometry rebuilds should occur.
	for i := 0; i < 5; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if ms.sceneBuilds != buildsAfterWarmup {
		t.Fatalf("expected 0 geoMapScene rebuilds across animation frames: before=%d after=%d", buildsAfterWarmup, ms.sceneBuilds)
	}
	if ms.arcGeomBuilds != arcBuildsAfterWarmup {
		t.Fatalf("expected 0 arcGeom rebuilds across animation frames: before=%d after=%d", arcBuildsAfterWarmup, ms.arcGeomBuilds)
	}

	// Changing selection must invalidate and rebuild the scene cache once.
	ms.SelectedNodeID = "hop-6"
	tt.Frame()
	if ms.sceneBuilds <= buildsAfterWarmup {
		t.Fatalf("expected scene cache rebuild on selection change: before=%d after=%d", buildsAfterWarmup, ms.sceneBuilds)
	}
}

func TestNetworkModuleNeedsUITickIdleAndActiveGuards(t *testing.T) {
	h := newMockNetworkHost(t, false)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	var checker host.TickNeedChecker = mod
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	// 1. Idle Network diagnostics view must wake at 0Hz.
	mod.netTab = netTabDiag
	mod.syncTickNeedFlags()
	if checker.NeedsUITick(now, 1) || checker.NeedsUITick(now.Add(30*time.Second), 30) {
		t.Fatal("expected idle Network diagnostics tab to report NeedsUITick=false")
	}

	// 2. Active speedtest / ping / traceroute must report NeedsUITick=true.
	mod.speedWS.Running = true
	mod.syncTickNeedFlags()
	if !checker.NeedsUITick(now, 1) {
		t.Fatal("expected active speedtest to report NeedsUITick=true")
	}
	mod.speedWS.Running = false

	st := mod.ensureSysNetUI()
	st.PingRunning = true
	mod.syncTickNeedFlags()
	if !checker.NeedsUITick(now, 2) {
		t.Fatal("expected active ICMP ping to report NeedsUITick=true")
	}
	st.PingRunning = false

	ms := mod.ensureRouteMapUI()
	ms.TraceRunning = true
	mod.syncTickNeedFlags()
	if !checker.NeedsUITick(now, 3) {
		t.Fatal("expected active route trace to report NeedsUITick=true")
	}
	ms.TraceRunning = false

	// 3. Map tab: active packet animation returns true, paused returns false unless live auto-refresh is due.
	mod.netTab = netTabMap
	ms.Mode = mapModeTrace
	ms.AnimPaused = false
	ms.lastSceneArcCount = 3
	mod.syncTickNeedFlags()
	if !checker.NeedsUITick(now, 4) {
		t.Fatal("expected active map packet animation to report NeedsUITick=true")
	}
	ms.AnimPaused = true
	mod.syncTickNeedFlags()
	if checker.NeedsUITick(now, 5) {
		t.Fatal("expected paused map without live monitor to report NeedsUITick=false")
	}

	// 4. Continuous live connections monitor wakes only after 3s interval.
	ms.Mode = mapModeConnections
	ms.LiveAutoRefresh = true
	ms.LiveScanning = false
	ms.LiveLastAt = now
	mod.syncTickNeedFlags()
	if checker.NeedsUITick(now.Add(2*time.Second), 6) {
		t.Fatal("expected live monitor before 3s interval to report NeedsUITick=false")
	}
	if !checker.NeedsUITick(now.Add(3*time.Second), 7) {
		t.Fatal("expected live monitor at 3s interval to report NeedsUITick=true")
	}

	// 5. Continuous ports perf monitor wakes only after 10s interval.
	mod.netTab = netTabPorts
	st.PortsLoaded = true
	st.PortsScanning = false
	st.PerfRefreshing = false
	st.LastPerfRefresh = now
	mod.syncTickNeedFlags()
	if checker.NeedsUITick(now.Add(5*time.Second), 8) {
		t.Fatal("expected ports perf monitor before 10s interval to report NeedsUITick=false")
	}
	if !checker.NeedsUITick(now.Add(10*time.Second), 9) {
		t.Fatal("expected ports perf monitor at 10s interval to report NeedsUITick=true")
	}

	// 6. Leaving Network module must drop to 0Hz immediately.
	h.activeModule = host.ModuleAgents
	mod.OnLeave()
	if checker.NeedsUITick(now.Add(20*time.Second), 10) {
		t.Fatal("expected inactive Network module after OnLeave to report NeedsUITick=false")
	}
}

func TestSpeedtestLazyCopyAndLocalizedSummaryCache(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockNetworkHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	// Lazy copy button must NOT invoke buildValue on render frames.
	pal := uikit.PaletteFor(true)
	formatCalls := 0
	tt := ui.NewTesterWith(func() {
		ui.Row().Children(func() {
			renderLazyCopyIconButton(pal, "lazy-test", "Report", func() string {
				formatCalls++
				return "formatted-speed-report"
			}, mod.copyTextToClipboard)
		})
	}, 200, 60, ui.TesterOptions{Dark: true})
	tt.Frame()
	tt.Frame()
	tt.Frame()
	if formatCalls != 0 {
		t.Fatalf("expected 0 FormatSpeedReport calls during render frames, got %d", formatCalls)
	}

	// LocalizedSummary memo returns consistent summary and updates on locale switch.
	sumEn1 := mod.localizedReportSummary(mod.netReport)
	sumEn2 := mod.localizedReportSummary(mod.netReport)
	if sumEn1.Headline == "" || sumEn1.Headline != sumEn2.Headline {
		t.Fatalf("unexpected cached EN summary: %q vs %q", sumEn1.Headline, sumEn2.Headline)
	}
	i18n.SetActive("zh-Hans")
	sumZh := mod.localizedReportSummary(mod.netReport)
	if sumZh.Headline == "" || sumZh.Headline == sumEn1.Headline {
		t.Fatalf("expected LocalizedSummary cache to invalidate on locale switch: en=%q zh=%q", sumEn1.Headline, sumZh.Headline)
	}
}
