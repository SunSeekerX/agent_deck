package shell

import (
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

func TestCommandPaletteKeyboardNavigationScrollsSelectedIntoView(t *testing.T) {
	executed := make([]int, 60)
	cmds := make([]host.CommandAction, 0, 60)
	for i := 0; i < 60; i++ {
		idx := i
		cmds = append(cmds, host.CommandAction{
			ID:                  fmt.Sprintf("nav:cmd_%02d", idx+1),
			Category:            "action",
			Title:               fmt.Sprintf("Palette Test Item %02d", idx+1),
			Subtitle:            fmt.Sprintf("Scroll visibility check row %02d", idx+1),
			Keywords:            fmt.Sprintf("item%02d scrolltest", idx+1),
			LanguageNeutralName: fmt.Sprintf("Palette Test Item %02d", idx+1),
			Priority:            1000 - idx,
			Execute:             func() { executed[idx]++ },
		})
	}
	feat := &fakeFeature{
		id:       host.ModuleAgents,
		meta:     host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"},
		commands: cmds,
	}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, feat)
	defer func() { _ = a.Shutdown() }()

	const winW, winH = 1080, 680
	tt := ui.NewTester(func() { a.View() }, winW, winH)
	defer tt.Close()

	a.OpenCommandPalette()
	tt.Frame()
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("unexpected untracked signal reads on palette open: %v", untracked)
	}
	if a.hubUI.paletteScroll == nil {
		t.Fatal("expected paletteScroll to be attached")
	}

	firstRect, ok := tt.Find("Palette Test Item 01")
	if !ok {
		t.Fatal("expected first palette item rendered")
	}
	if firstRect.Y < 0 || firstRect.Y+firstRect.H > winH {
		t.Fatalf("first item out of viewport: %+v", firstRect)
	}

	// (a) 首行按 Up 回绕至第 60 项，滚动偏移必须更新且第 60 项必须落入可视区内
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if a.hubUI.PaletteSelected != 59 {
		t.Fatalf("expected PaletteSelected=59 after Up wrap, got %d", a.hubUI.PaletteSelected)
	}
	if a.hubUI.paletteScroll.Y() <= 100 {
		t.Fatalf("expected palette scroll offset > 100 after wrapping to 60th item, got %.1f", a.hubUI.paletteScroll.Y())
	}
	lastRect, ok := tt.Find("Palette Test Item 60")
	if !ok {
		t.Fatal("expected 60th palette item to exist")
	}
	if lastRect.Y < firstRect.Y-20 || lastRect.Y+lastRect.H > winH-20 {
		t.Fatalf("60th item must be visible inside viewport (0..%d), got rect=%+v (scrollY=%.1f)", winH, lastRect, a.hubUI.paletteScroll.Y())
	}

	// (b) 再次按 Down 回绕回顶部，再连续按 Down 翻过首屏验证滚动跟随
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if a.hubUI.PaletteSelected != 0 || a.hubUI.paletteScroll.Y() > 1 {
		t.Fatalf("expected wrap to top: selected=%d scrollY=%.1f", a.hubUI.PaletteSelected, a.hubUI.paletteScroll.Y())
	}
	for i := 0; i < 15; i++ {
		tt.Key(0, ui.KeyDown)
		tt.Frame()
	}
	if a.hubUI.PaletteSelected != 15 {
		t.Fatalf("expected PaletteSelected=15 after 15 Downs, got %d", a.hubUI.PaletteSelected)
	}
	if a.hubUI.paletteScroll.Y() <= 0 {
		t.Fatalf("expected scroll container to follow selection past first screen, got scrollY=%.1f", a.hubUI.paletteScroll.Y())
	}
	item16Rect, ok := tt.Find("Palette Test Item 16")
	if !ok || item16Rect.Y < firstRect.Y-20 || item16Rect.Y+item16Rect.H > winH-20 {
		t.Fatalf("16th item should be visible in viewport, ok=%v rect=%+v scrollY=%.1f", ok, item16Rect, a.hubUI.paletteScroll.Y())
	}

	// (c) 过滤词缩短列表后选区重置并滚回顶部，回车准确执行可见聚焦项
	a.SetPaletteQuery("Palette Test Item 07")
	tt.Frame()
	if a.hubUI.PaletteSelected != 0 {
		t.Fatalf("expected filter to reset PaletteSelected=0, got %d", a.hubUI.PaletteSelected)
	}
	if a.hubUI.paletteScroll.Y() > 1 {
		t.Fatalf("expected filter to reset palette scroll to top, got scrollY=%.1f", a.hubUI.paletteScroll.Y())
	}
	item7Rect, ok := tt.Find("Palette Test Item 07")
	if !ok || item7Rect.Y < 0 || item7Rect.Y+item7Rect.H > winH {
		t.Fatalf("filtered item 07 should be visible at top, ok=%v rect=%+v", ok, item7Rect)
	}

	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.hubUI.PaletteOpen {
		t.Fatal("expected palette to close on Enter")
	}
	if executed[6] != 1 {
		t.Fatalf("expected Palette Test Item 07 (index 6) executed once, got %d", executed[6])
	}
	for i, cnt := range executed {
		if i != 6 && cnt != 0 {
			t.Fatalf("unexpected execution of non-selected command index %d (%d times)", i, cnt)
		}
	}
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("unexpected untracked signal reads after palette flow: %v", untracked)
	}
}

func TestCommandPaletteCategoryNormalizationAcrossLocales(t *testing.T) {
	orig := i18n.Active()
	defer i18n.SetActive(orig)

	for _, loc := range []string{"zh-Hans", "en"} {
		t.Run(loc, func(t *testing.T) {
			i18n.SetActive(loc)
			feat := &fakeFeature{
				id:   host.ModuleAgents,
				meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"},
				commands: []host.CommandAction{
					{ID: "agents.edit.wsl:ubuntu:codex", Category: "agent", Title: "Codex WSL Edit", Priority: 60},
					{ID: "agents.legacy_localized", Category: i18n.T("t_palette_cat_action"), Title: "Legacy Agent Cmd", Priority: 59},
					{ID: "other.localized_action", Category: i18n.T("t_palette_cat_action"), Title: "Localized Action Cmd", Priority: 55},
					{ID: "other.localized_module.open", Category: i18n.T("t_nav_module_ssh"), Title: "Localized Module Open", Priority: 54},
				},
			}
			a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: loc}, feat)
			defer func() { _ = a.Shutdown() }()

			all := a.CollectCommandPaletteItems()
			agentHits := filterAndRankCommands(all, "agent", "")
			hasCodex := false
			for _, h := range agentHits {
				if h.ID == "agents.edit.wsl:ubuntu:codex" {
					hasCodex = true
				}
			}
			if !hasCodex {
				t.Fatalf("locale=%s: expected agents.edit.wsl:ubuntu:codex in 'agent' category, got %+v", loc, agentHits)
			}

			actionHits := filterAndRankCommands(all, "action", "Localized Action Cmd")
			if len(actionHits) != 1 || actionHits[0].ID != "other.localized_action" {
				t.Fatalf("locale=%s: expected localized action normalized to 'action', got %+v", loc, actionHits)
			}
			modHits := filterAndRankCommands(all, "module", "Localized Module Open")
			if len(modHits) != 1 || modHits[0].ID != "other.localized_module.open" {
				t.Fatalf("locale=%s: expected .open command normalized to 'module', got %+v", loc, modHits)
			}
		})
	}
}

type atomicTickFeature struct {
	fakeFeature
	needTick atomic.Bool
	ticks    atomic.Int64
}

func (f *atomicTickFeature) NeedsUITick(_ time.Time, _ uint64) bool { return f.needTick.Load() }
func (f *atomicTickFeature) OnTick(_ time.Time, _ int)              { f.ticks.Add(1) }

func TestAdaptiveBackgroundSchedulerZeroIdleWakeupsAndImmediateWake(t *testing.T) {
	sf := &atomicTickFeature{
		fakeFeature: fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents}},
	}
	f2 := &fakeFeature{id: host.ModuleSettings, meta: host.ModuleMeta{Group: host.GroupTools, Hidden: true}}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, sf, f2)
	defer func() { _ = a.Shutdown() }()

	uiCh := make(chan func(), 16)
	a.uiUpdateHook = func(fn func()) {
		select {
		case uiCh <- fn:
		default:
		}
	}
	a.setVisible(true)
	a.schedActiveInterval = 120 * time.Millisecond
	a.schedIdleInterval = time.Minute

	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		a.backgroundLoop()
	}()
	defer func() {
		_ = a.Shutdown()
		<-loopDone
	}()

	drainUI := func(dur time.Duration) {
		end := time.After(dur)
		for {
			select {
			case fn := <-uiCh:
				fn()
			case <-end:
				return
			}
		}
	}

	// 完全空闲持续超过 3 秒：调度器不得每秒空转（timed wakeup == 0，OnTick == 0）
	drainUI(3100 * time.Millisecond)
	if wakes := a.schedWakeCount.Load(); wakes != 0 {
		t.Fatalf("expected 0 idle timer wakeups over 3.1s, got %d", wakes)
	}
	if ticks := sf.ticks.Load(); ticks != 0 {
		t.Fatalf("expected 0 OnTick calls while idle, got %d", ticks)
	}

	// 模块声明需要 tick + 用户导航/WakeScheduler 触发后，必须立即响应并切回高频调度
	sf.needTick.Store(true)
	a.Navigate(host.ModuleSettings, nil)

	deadline := time.Now().Add(800 * time.Millisecond)
	for time.Now().Before(deadline) && sf.ticks.Load() < 2 {
		select {
		case fn := <-uiCh:
			fn()
		case <-time.After(20 * time.Millisecond):
		}
	}
	if got := sf.ticks.Load(); got < 2 {
		t.Fatalf("expected scheduler to wake immediately and tick actively (>=2), got %d", got)
	}

	// 恢复空闲后必须停止高频轮询
	sf.needTick.Store(false)
	drainUI(260 * time.Millisecond)
	wakesBeforeIdle := a.schedWakeCount.Load()
	ticksBeforeIdle := sf.ticks.Load()
	drainUI(450 * time.Millisecond)
	if a.schedWakeCount.Load() != wakesBeforeIdle || sf.ticks.Load() != ticksBeforeIdle {
		t.Fatalf("expected scheduler to return to idle after work ends: wakes %d->%d ticks %d->%d",
			wakesBeforeIdle, a.schedWakeCount.Load(), ticksBeforeIdle, sf.ticks.Load())
	}
}

func TestBackgroundSchedulerNeverLoopsOnWakeDuringActiveTick(t *testing.T) {
	sf := &atomicTickFeature{
		fakeFeature: fakeFeature{id: host.ModuleNetwork, meta: host.ModuleMeta{Group: host.GroupTools}},
	}
	sf.needTick.Store(true)
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, sf)
	defer func() { _ = a.Shutdown() }()

	// Simulate MyGo's reactive.flush() firing ui.Watch(UIRev) -> a.WakeScheduler() after every UpdateUI tick.
	var uiCalls atomic.Int64
	uiCh := make(chan func(), 64)
	a.uiUpdateHook = func(fn func()) {
		uiCalls.Add(1)
		select {
		case uiCh <- func() {
			fn()
			a.WakeScheduler()
		}:
		default:
		}
	}
	a.setVisible(true)
	a.schedActiveInterval = 100 * time.Millisecond
	a.schedIdleInterval = time.Minute

	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		a.backgroundLoop()
	}()
	defer func() {
		_ = a.Shutdown()
		<-loopDone
	}()

	a.WakeScheduler()
	end := time.After(450 * time.Millisecond)
	for {
		select {
		case fn := <-uiCh:
			fn()
		case <-end:
			gotUI := uiCalls.Load()
			gotTicks := sf.ticks.Load()
			if gotUI < 2 || gotUI > 7 || gotTicks < 2 || gotTicks > 7 {
				t.Fatalf("expected bounded active ticks (2..7 in 450ms @ 100ms interval), got uiCalls=%d ticks=%d", gotUI, gotTicks)
			}
			return
		}
	}
}

func TestSidebarResponsiveWidthAndLargeFontTooltips(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agent Configs"}}
	fGateway := &fakeFeature{id: host.ModuleGateway, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Protocol Gateway"}}
	fNetwork := &fakeFeature{id: host.ModuleNetwork, meta: host.ModuleMeta{Group: host.GroupTools, Label: "Network Check"}}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, fAgents, fGateway, fNetwork)
	defer func() { _ = a.Shutdown() }()

	// 默认英文 14px -> 224；切到 18px 大字号 -> 放宽到 244px
	if w := a.sidebarRailWidth(); w != 224 {
		t.Fatalf("expected EN default sidebarRailWidth=224, got %.0f", w)
	}
	a.UpdateConfig(func(cfg *appcfg.Config) { cfg.FontSize = 18 })
	if w := a.sidebarRailWidth(); w != 244 {
		t.Fatalf("expected EN fontSize=18 sidebarRailWidth=244, got %.0f", w)
	}

	tt := ui.NewTester(func() { a.View() }, 1080, 680)
	defer tt.Close()
	tt.Frame()
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("unexpected untracked reads on large-font shell: %v", untracked)
	}

	foundGateway := false
	for _, acc := range tt.AccessAll() {
		if acc.Name == "Protocol Gateway" && !acc.Offscreen {
			foundGateway = true
			if acc.Bounds.W < 180 {
				t.Fatalf("expected widened sidebar nav item >= 180px, got %+v", acc.Bounds)
			}
			if !strings.Contains(acc.Description, "Protocol Gateway") {
				t.Fatalf("expected sidebar nav item tooltip description to contain full label, got %q", acc.Description)
			}
		}
	}
	if !foundGateway {
		t.Fatal("expected Protocol Gateway nav item in accessibility tree")
	}

	if err := tt.Click("Network Check"); err != nil {
		t.Fatalf("click Network Check failed: %v", err)
	}
	tt.Frame()
	if a.ActiveModule() != host.ModuleNetwork {
		t.Fatalf("expected ActiveModule=%s after sidebar click, got %s", host.ModuleNetwork, a.ActiveModule())
	}

	// Ensure paletteKey reflects font size change and stays clean
	p := a.currentPalette(nil)
	if math.Abs(float64(p.FontScale)-18.0/14.0) > 0.01 {
		t.Fatalf("unexpected FontScale %.3f", p.FontScale)
	}
	_ = uikit.UIRev()
}
