package main

import (
	"math"
	"sort"
	"testing"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/shell"
	"github.com/egoist/mygo/ui"
)

func percentileDuration(samples []time.Duration, pct float64) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	cp := append([]time.Duration(nil), samples...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	// 使用标准 Nearest-Rank 向上取整分位数，确保 P95 与 P99 真实区分且 P99 严格纳入尾部最慢样本
	rank := int(math.Ceil(pct * float64(len(cp))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(cp) {
		rank = len(cp)
	}
	return cp[rank-1]
}

func TestPercentileDurationNearestRankTailCapture(t *testing.T) {
	samples := make([]time.Duration, 25)
	for i := range samples {
		samples[i] = time.Duration(i+1) * time.Millisecond
	}
	p50 := percentileDuration(samples, 0.50)
	p95 := percentileDuration(samples, 0.95)
	p99 := percentileDuration(samples, 0.99)
	if p50 != 13*time.Millisecond {
		t.Fatalf("expected P50=13ms, got %v", p50)
	}
	if p95 != 24*time.Millisecond {
		t.Fatalf("expected P95=24ms (rank 24/25), got %v", p95)
	}
	if p99 != 25*time.Millisecond {
		t.Fatalf("expected P99=25ms (rank 25/25 slowest tail), got %v", p99)
	}
	if p95 == p99 {
		t.Fatalf("expected P95 (%v) and P99 (%v) to distinguish tail latency", p95, p99)
	}
}

// TestInteractionLatencyAndPaletteBudgetGuard 守卫全量装配应用在 1080x680 最小窗口下的真实页面切换 P95/P99 与命令面板连续导航 P95 延迟。
func TestInteractionLatencyAndPaletteBudgetGuard(t *testing.T) {
	ui.TakeTurn(t)
	opts := shell.Options{
		Demo:                 true,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		AppearanceOverride:   appcfg.AppearanceLight,
		LanguageOverride:     "zh-Hans",
		InitialModule:        host.ModuleAgents,
	}
	attachStorageHooks(&opts)

	app := shell.New(opts, defaultFeatures()...)
	uiQueue := make(chan func(), 256)
	app.SetUIUpdateHook(func(fn func()) {
		select {
		case uiQueue <- fn:
		default:
		}
	})
	drainUI := func() {
		for {
			select {
			case fn := <-uiQueue:
				fn()
			default:
				return
			}
		}
	}
	defer func() {
		app.SetUIUpdateHook(func(func()) {})
		if err := app.Shutdown(); err != nil {
			t.Errorf("Shutdown error: %v", err)
		}
	}()

	mounted := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Show(mounted.Get, app.View)
	}, 1080, 680)
	defer func() {
		drainUI()
		mounted.Set(false)
		tt.Close()
	}()

	targets := []host.ModuleID{
		host.ModuleAgents,
		host.ModuleSessions,
		host.ModuleTerminal,
		host.ModuleWinTweak,
		host.ModuleSettings,
	}

	// 每页预热一次
	for _, id := range targets {
		app.HostContext().Navigate(id, nil)
		drainUI()
		tt.Frame()
		tt.Advance(220 * time.Millisecond)
		tt.Frame()
	}

	// 25 轮采样：Nearest-Rank 下 P95 取第 24 位，P99 取第 25 位（真实捕获最慢尾样本，两者不再重合）
	const rounds = 25
	for _, id := range targets {
		durs := make([]time.Duration, 0, rounds)
		for i := 0; i < rounds; i++ {
			other := host.ModuleSettings
			if id == host.ModuleSettings {
				other = host.ModuleAgents
			}
			app.HostContext().Navigate(other, nil)
			drainUI()
			tt.Frame()
			tt.Advance(200 * time.Millisecond)
			tt.Frame()

			start := time.Now()
			app.HostContext().Navigate(id, nil)
			drainUI()
			tt.Frame()
			durs = append(durs, time.Since(start))

			tt.Advance(200 * time.Millisecond)
			tt.Frame()
		}
		p50 := percentileDuration(durs, 0.50)
		p95 := percentileDuration(durs, 0.95)
		p99 := percentileDuration(durs, 0.99)
		t.Logf("page switch %-12s P50=%v P95=%v P99=%v", id, p50, p95, p99)
		if p95 > 40*time.Millisecond {
			t.Errorf("page switch %s P95=%v exceeded 40ms headless budget", id, p95)
		}
		if p99 > 80*time.Millisecond {
			t.Errorf("page switch %s P99=%v exceeded 80ms headless budget", id, p99)
		}
	}

	// 命令面板连续 100 次方向键导航（P95 取第 95 位、P99 取第 99 位）延迟与零未追踪信号读守卫
	app.OpenCommandPalette()
	drainUI()
	tt.Frame()
	palDurs := make([]time.Duration, 0, 100)
	for i := 0; i < 100; i++ {
		start := time.Now()
		tt.Key(0, ui.KeyDown)
		drainUI()
		tt.Frame()
		palDurs = append(palDurs, time.Since(start))
	}
	palP50 := percentileDuration(palDurs, 0.50)
	palP95 := percentileDuration(palDurs, 0.95)
	palP99 := percentileDuration(palDurs, 0.99)
	t.Logf("command palette 100x Down P50=%v P95=%v P99=%v", palP50, palP95, palP99)
	if palP95 > 12*time.Millisecond {
		t.Errorf("command palette navigation P95=%v exceeded 12ms budget", palP95)
	}
	if palP99 > 25*time.Millisecond {
		t.Errorf("command palette navigation P99=%v exceeded 25ms budget", palP99)
	}
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Errorf("expected 0 untracked signal reads during full-app navigation & palette, got %d: %v", len(untracked), untracked)
	}
}
