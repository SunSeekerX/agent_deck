package ui

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	envmgr "agent_deck/internal/modules/env_manager"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func buildGlobalPkgFixtureReport(curEnv envscan.Environment, mgrID string, count int) envmgr.GlobalPackagesReport {
	pkgs := make([]envmgr.GlobalPackage, count)
	for i := 0; i < count; i++ {
		pkgs[i] = envmgr.GlobalPackage{
			Name:     fmt.Sprintf("pkg-%03d", i),
			Version:  fmt.Sprintf("1.%d.0", i%20),
			Binaries: fmt.Sprintf("bin-%03d", i),
			Outdated: i%10 == 0,
		}
		if pkgs[i].Outdated {
			pkgs[i].LatestVersion = fmt.Sprintf("2.%d.0", i%20)
		}
	}
	return envmgr.GlobalPackagesReport{
		ManagerID:     mgrID,
		Packages:      pkgs,
		OutdatedCount: count / 10,
		CheckedUpdate: true,
	}
}

func seedEnvModuleWithGlobalPkgs(t *testing.T, count int) (*Module, *stubEnvHost, envscan.Environment, string) {
	t.Helper()
	h := newStubEnvHost(false)
	curEnv := h.envs[0]
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})

	m.selectedEnvID = curEnv.ID
	m.activeTab = 3
	m.ws.SelectedRuntimeID = "node"
	m.ws.VersionsSubTab = 3
	m.ws.GlobalPkgMgrByRT["node"] = "npm"
	m.reports[curEnv.ID] = envmgr.EnvReport{
		Env: curEnv,
		RuntimeGroups: []envmgr.RuntimeGroup{
			{
				ID:            "node",
				Name:          "Node.js",
				ActiveVersion: "22.14.0",
				Manager:       "nvm-windows",
				Versions: []envmgr.RuntimeVersion{
					{Version: "22.14.0", Label: "v22.14.0", Active: true},
				},
			},
		},
	}
	rk := globalPkgReportKey(curEnv.ID, "npm")
	m.ws.GlobalPkgReports[rk] = buildGlobalPkgFixtureReport(curEnv, "npm", count)
	return m, h, curEnv, rk
}

func TestGlobalPkgElapsedTimerDoesNotInvalidatePageOrList(t *testing.T) {
	origCheckFn := checkGlobalPackagesOutdatedFn
	origTick := globalPkgUpdTickInterval
	t.Cleanup(func() {
		checkGlobalPackagesOutdatedFn = origCheckFn
		globalPkgUpdTickInterval = origTick
	})

	releaseCh := make(chan struct{})
	checkGlobalPackagesOutdatedFn = func(ctx context.Context, _ envscan.Environment, _ string, _ []envmgr.GlobalPackage) (map[string]string, string, error) {
		select {
		case <-releaseCh:
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
		return map[string]string{"pkg-000": "2.0.0"}, "npm outdated -g --json", nil
	}
	globalPkgUpdTickInterval = 25 * time.Millisecond

	m, h, curEnv, rk := seedEnvModuleWithGlobalPkgs(t, 300)
	uiQueue := make(chan func(), 64)
	h.onUpdateUI = func(fn func()) {
		uiQueue <- func() {
			uikit.RunCoalescedUI(fn)
		}
	}

	var mu sync.Mutex
	rowRenders := 0
	m.onGlobalPkgRowRender = func(_ string) {
		mu.Lock()
		rowRenders++
		mu.Unlock()
	}

	pal := uikit.PaletteFor(false)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.Render(pal)
		})
	}, 1280, 760, ui.TesterOptions{Dark: false})

	m.CheckGlobalPackagesOutdatedAsync(curEnv, "npm")
	tt.Frame()

	bodyBefore := m.bodyRev.Peek()
	headerBefore := m.headerRev.Peek()
	tabBefore := m.tabRev.Peek()
	uiRevBefore := uikit.UIRev().Peek()
	chromeBefore := uikit.ChromeRev().Peek()
	elapsedBefore := m.globalPkgElapsedRev.Peek()

	mu.Lock()
	rowRenders = 0
	mu.Unlock()

	// 消费 5 次 25ms 计时器回调并逐帧渲染：仅局部计时信号递增，整页与 300 项列表零失效、零重建。
	for i := 0; i < 5; i++ {
		select {
		case fn := <-uiQueue:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for elapsed timer tick #%d", i+1)
		}
		tt.Frame()
	}

	if m.globalPkgElapsedRev.Peek() <= elapsedBefore {
		t.Fatalf("expected globalPkgElapsedRev to advance, before=%d after=%d", elapsedBefore, m.globalPkgElapsedRev.Peek())
	}
	if m.bodyRev.Peek() != bodyBefore {
		t.Fatalf("elapsed tick invalidated bodyRev: before=%d after=%d", bodyBefore, m.bodyRev.Peek())
	}
	if m.headerRev.Peek() != headerBefore {
		t.Fatalf("elapsed tick invalidated headerRev: before=%d after=%d", headerBefore, m.headerRev.Peek())
	}
	if m.tabRev.Peek() != tabBefore {
		t.Fatalf("elapsed tick invalidated tabRev: before=%d after=%d", tabBefore, m.tabRev.Peek())
	}
	if uikit.UIRev().Peek() != uiRevBefore {
		t.Fatalf("elapsed tick leaked to global UIRev: before=%d after=%d", uiRevBefore, uikit.UIRev().Peek())
	}
	if uikit.ChromeRev().Peek() != chromeBefore {
		t.Fatalf("elapsed tick invalidated ChromeRev: before=%d after=%d", chromeBefore, uikit.ChromeRev().Peek())
	}
	if m.ws.GlobalPkgUpdElapsedMs[rk] <= 0 {
		t.Fatalf("expected positive GlobalPkgUpdElapsedMs, got %d", m.ws.GlobalPkgUpdElapsedMs[rk])
	}

	mu.Lock()
	rendersDuringTicks := rowRenders
	mu.Unlock()
	if rendersDuringTicks != 0 {
		t.Fatalf("expected 0 global package row rebuilds during elapsed timer ticks, got %d", rendersDuringTicks)
	}

	// 放行检查结束并排空完成回调，确认恢复空闲状态。
	close(releaseCh)
	deadline := time.Now().Add(2 * time.Second)
	for m.ws.GlobalPkgCheckingUpd[rk] && time.Now().Before(deadline) {
		select {
		case fn := <-uiQueue:
			fn()
		case <-time.After(20 * time.Millisecond):
		}
	}
	if m.ws.GlobalPkgCheckingUpd[rk] {
		t.Fatal("expected GlobalPkgCheckingUpd=false after check finished")
	}
}

func TestGlobalPkgListVirtualized300Items(t *testing.T) {
	m, _, _, _ := seedEnvModuleWithGlobalPkgs(t, 300)

	rendered := make(map[string]int)
	m.onGlobalPkgRowRender = func(name string) {
		rendered[name]++
	}

	pal := uikit.PaletteFor(false)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.Render(pal)
		})
	}, 1280, 760, ui.TesterOptions{Dark: false})

	tt.Frame()

	if !tt.HasText("pkg-000") {
		t.Fatal("expected top visible global package pkg-000 rendered in viewport")
	}
	if tt.HasText("pkg-299") {
		t.Fatal("expected off-screen package pkg-299 virtualized out of viewport")
	}
	if len(rendered) == 0 || len(rendered) >= 60 {
		t.Fatalf("expected virtualized row count well below 300 (1..59), got %d unique rows rendered", len(rendered))
	}
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("expected 0 untracked reactive reads in virtualized global packages view, got %d (%v)", len(untracked), untracked)
	}
}
