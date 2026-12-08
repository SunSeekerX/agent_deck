package ui

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/uistore"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type countingUIHost struct {
	*stubHost
	uiCalls atomic.Int32
}

func (c *countingUIHost) UpdateUI(fn func()) {
	c.uiCalls.Add(1)
	c.stubHost.UpdateUI(fn)
}

func TestTelemetrySnapshotCacheUsesTotalEvents(t *testing.T) {
	h := newStubHost(t, false)
	sf, _, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()

	ctrl := sf.Controller()
	if ctrl.telemetry == nil {
		t.Fatal("expected telemetry collector initialized")
	}

	snap1 := ctrl.cachedTelemetrySnapshot()
	cachedAt1 := ctrl.heatmapSnapAt
	if !ctrl.heatmapSnapValid {
		t.Fatal("expected heatmap snapshot cache populated")
	}

	// Second immediate call with identical TotalEvents must reuse cached snapshot
	snap2 := ctrl.cachedTelemetrySnapshot()
	if !ctrl.heatmapSnapAt.Equal(cachedAt1) || snap2.TotalEvents != snap1.TotalEvents {
		t.Fatalf("expected cache hit without re-snapshotting")
	}

	// Recording a new event changes TotalEvents() and immediately refreshes cache
	ctrl.telemetry.SetEnabled(true)
	ctrl.telemetry.Track(telemetry.CategoryClick, "perf.test.btn", "settings", nil)
	ctrl.telemetry.Flush()
	snap3 := ctrl.cachedTelemetrySnapshot()
	if snap3.TotalEvents != snap1.TotalEvents+1 {
		t.Fatalf("expected refreshed TotalEvents=%d, got %d", snap1.TotalEvents+1, snap3.TotalEvents)
	}

	// Explicit invalidation after Clear() refreshes immediately
	_ = ctrl.telemetry.Clear()
	ctrl.invalidateTelemetrySnapCache()
	snap4 := ctrl.cachedTelemetrySnapshot()
	if snap4.TotalEvents != 0 {
		t.Fatalf("expected cleared TotalEvents=0, got %d", snap4.TotalEvents)
	}
}

func TestFilteredLiveLogsCacheAndVirtualizedRender(t *testing.T) {
	h := newStubHost(t, false)
	_, err := applog.Init(applog.Options{
		LogsDir:            h.Layout().LogsDir,
		Level:              applog.LevelDebug,
		EnableCrashCapture: false,
		EnableSentinel:     false,
		AppVersion:         "v5",
	})
	if err != nil {
		t.Fatalf("applog.Init: %v", err)
	}
	defer applog.Close()

	for i := 0; i < 120; i++ {
		applog.L("perf.logs").Info("virtualized log row", "idx", fmt.Sprintf("%d", i))
	}
	applog.L("perf.logs").Warn("special warn needle", "tag", "hit")

	sf, _, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()

	ctrl := sf.Controller()
	ctrl.JumpSection("logs")
	ctrl.logs.HealthLoaded = true

	entries1, lines1 := ctrl.filteredLiveLogsWithLines()
	if len(entries1) < 120 || len(lines1) != len(entries1) {
		t.Fatalf("expected >=120 cached log entries and lines, got entries=%d lines=%d", len(entries1), len(lines1))
	}
	entries2, lines2 := ctrl.filteredLiveLogsWithLines()
	if len(entries2) != len(entries1) || (&entries2[0] != &entries1[0]) || (&lines2[0] != &lines1[0]) {
		t.Fatal("expected filteredLiveLogsWithLines to return cached backing slices when unchanged")
	}

	// Changing filter invalidates cache
	ctrl.logs.LevelFilter = "warn"
	warnEntries, _ := ctrl.filteredLiveLogsWithLines()
	if len(warnEntries) == 0 || warnEntries[0].Level != applog.LevelWarn {
		t.Fatalf("expected warn filter cache miss and match, got %+v", warnEntries)
	}

	// Reset to all and verify headless virtualized ui.List renders cleanly
	ctrl.logs.LevelFilter = "all"
	pal := uikit.ObsidianDarkPalette()
	h.UpdateUI(func() {
		tt := ui.NewTester(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				sf.Render(pal)
			})
		}, 1280, 800)
		tt.Frame()
		tt.Close()
	})

	// Clearing ring + view invalidates cache cleanly
	h.UpdateUI(func() {
		ctrl.clearLiveLogView()
	})
	afterClear, _ := ctrl.filteredLiveLogsWithLines()
	if len(afterClear) != 0 {
		t.Fatalf("expected 0 entries after clearLiveLogView, got %d", len(afterClear))
	}
}

func TestCoalescedChangeLogAppendedEventBurst(t *testing.T) {
	base := newStubHost(t, false)
	h := &countingUIHost{stubHost: base}

	sf, _, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()

	// Append one real record to disk, then fire a burst of 20 ChangeLogAppendedEvents
	_, _ = appcfg.AppendChangeLog(h.DataDir(), appcfg.ChangeRecord{
		Category: "mcp",
		Action:   "sync",
		Summary:  "burst test",
	})
	// Wait briefly for initial Init goroutines to settle, then reset UI call counter
	time.Sleep(40 * time.Millisecond)
	h.uiCalls.Store(0)

	for i := 0; i < 20; i++ {
		uistore.Publish(h.Events(), host.ChangeLogAppendedEvent{
			Category: "mcp",
			RecordID: fmt.Sprintf("rec-%d", i),
		})
	}

	// Wait past the 80ms coalesce window for the single batched reload to complete
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h.uiCalls.Load() > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	time.Sleep(120 * time.Millisecond)

	calls := h.uiCalls.Load()
	if calls == 0 {
		t.Fatal("expected coalesced changelog reload to deliver at least 1 UI update")
	}
	if calls > 3 {
		t.Fatalf("expected 20 rapid ChangeLogAppendedEvents to coalesce into <=3 UI updates, got %d", calls)
	}
}
