package ui

import (
	"context"
	"testing"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	junkcleaner "agent_deck/internal/modules/junk_cleaner"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type queuedCleanerHost struct {
	*stubHost
	pending chan func()
}

func (h *queuedCleanerHost) UpdateUI(fn func()) { h.pending <- fn }

type cancellingEcoCache struct {
	started, cancelled, finish chan struct{}
}

func (e *cancellingEcoCache) ScanWindowsEcoCaches(context.Context) []host.EcoCacheItemSummary {
	return nil
}
func (e *cancellingEcoCache) CleanWindowsEcoCache(ctx context.Context, _ string) (int64, error) {
	close(e.started)
	<-ctx.Done()
	close(e.cancelled)
	<-e.finish
	return 0, ctx.Err()
}

func TestCleanConfirmationCancelAndCompletionThroughUI(t *testing.T) {
	previous := i18n.Active()
	defer i18n.SetActive(previous)
	i18n.SetActive("en")
	h := &queuedCleanerHost{stubHost: newStubHost(t, false), pending: make(chan func(), 16)}
	eco := &cancellingEcoCache{started: make(chan struct{}), cancelled: make(chan struct{}), finish: make(chan struct{})}
	defer func() {
		select {
		case <-eco.finish:
		default:
			close(eco.finish)
		}
	}()
	host.ProvideService[host.EcoCachePort](h, eco)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatal(err)
	}
	defer mod.Shutdown(context.Background())
	mod.RegisterOverlays(h.Overlays())
	mod.ws.Scanned = true
	mod.ws.Report.Items = []junkcleaner.ScannedItem{{Rule: junkcleaner.CleanRule{ID: "test_eco", Kind: junkcleaner.KindEcoCache, EcoCacheID: "test", TitleLiteral: "Cache"}, SizeBytes: 1}}
	mod.ws.CheckedIDs.Set("test_eco", true)
	mod.OpenCleanPreview(false)
	palette := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { mod.Render(palette); h.Overlays().RenderAll(palette) })
	}, 1280, 800)
	tt.Frame()
	if err := tt.Click(i18n.T("t_cleaner_btn_confirm_clean")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-eco.started:
	case <-time.After(2 * time.Second):
		t.Fatal("confirmation did not start clean")
	}
	if mod.ws.PreviewModal.Open {
		t.Fatal("confirmation modal blocks cancel control")
	}
	tt.Frame()
	if err := tt.Click(i18n.T("t_common_cancel")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-eco.cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel context did not reach ecosystem cleaner")
	}
	if !mod.ws.Cleaning || !mod.ws.Cancelling || mod.BeforeQuit(false) == nil {
		t.Fatal("work may not be marked idle before cleanup returns")
	}
	mod.ScanAllAsync()
	if mod.ws.Scanning {
		t.Fatal("scan must not hide cancel progress while cleanup is still finishing")
	}
	mod.OpenCleanPreview(false)
	if mod.ws.PreviewModal.Open {
		t.Fatal("new clean allowed before prior task finished")
	}
	close(eco.finish)
	// 完成回调必须保留；本测试禁止额外启动全机重扫。
	mod.ws.Scanning = true
	deadline := time.After(2 * time.Second)
	for mod.ws.Cleaning {
		select {
		case fn := <-h.pending:
			fn()
		case <-deadline:
			t.Fatal("cancelled task completion was discarded")
		}
	}
	if !mod.ws.ResultModal.Open || !mod.ws.ResultModal.Result.Cancelled || mod.ws.Cancelling {
		t.Fatal("cancelled completion report missing")
	}
}
