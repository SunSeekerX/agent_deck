package ui

import (
	"context"
	"fmt"
	"testing"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/network"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestDiagnosticListOnlyBuildsVisibleRows(t *testing.T) {
	h := newMockNetworkHost(t, true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())
	p := uikit.PaletteFor(true)
	// Exercise initial entry from an already mounted shell with a long report.
	items := make([]netcheck.ProbeResult, 500)
	for i := range items {
		id := fmt.Sprintf("entry%04d", i)
		items[i] = netcheck.ProbeResult{Target: netcheck.ProbeTarget{ID: id, Name: id, URL: "https://" + id + ".example/", Category: netcheck.CatGlobal}, Status: netcheck.StatusOK, TotalMs: 31, Reachable: true}
	}
	m.netReport.Results = items
	m.netReport.Summary = netcheck.BuildSummary(items, "", "direct")
	m.netReportRev.Bump()
	open := ui.NewSignal(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Show(open.Get, func() { m.Render(p) })
		})
	}, 1280, 800)
	defer tt.Close()
	tt.Frame()
	before := tt.Stats().Made
	open.Set(true)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	if made := tt.Stats().Made - before; made > 1100 {
		t.Fatalf("made %d nodes to show one viewport", made)
	}
	if _, ok := tt.Find("entry0000"); !ok {
		t.Fatalf("no first result: %q", tt.Texts())
	}
	if _, ok := tt.Find("entry0499"); ok {
		t.Fatal("offscreen result mounted")
	}
	update := func(i int, ms int64) {
		item := items[i]
		item.TotalMs = ms
		m.applyStreamingNetworkBatch([]netcheck.ProbeResult{item}, nil, 0, 0, "")
		m.probeRev.Bump()
		tt.Frame()
	}
	before = tt.Stats().Made
	update(0, 987)
	if _, ok := tt.Find("987ms"); !ok {
		t.Fatal("updated visible result missing")
	}
	if made := tt.Stats().Made - before; made > 100 {
		t.Fatalf("single update rebuilt %d nodes", made)
	}
	before = tt.Stats().Made
	m.readyFavicons.Add(netTargetFaviconRequest(items[0].Target))
	tt.Frame()
	if made := tt.Stats().Made - before; made > 6 {
		t.Fatalf("icon update rebuilt %d nodes", made)
	}
	tt.Scroll(ui.Point{X: 400, Y: 725}, 0, 900)
	tt.Frame()
	if r, ok := tt.Find("entry0000"); ok && r.Y >= 0 {
		t.Fatal("list failed to scroll")
	}
	var anchor string
	var y float32
	for _, text := range tt.Texts() {
		if len(text) == len("entry0000") && text[:5] == "entry" {
			if r, ok := tt.Find(text); ok && r.Y >= 500 && r.Y <= 730 {
				anchor, y = text, r.Y
				break
			}
		}
	}
	if anchor == "" {
		t.Fatalf("no visible row after scrolling: %q", tt.Texts())
	}
	update(0, 654)
	if r, ok := tt.Find(anchor); !ok || r.Y != y {
		t.Fatalf("offscreen update moved %q from %v to %v", anchor, y, r.Y)
	}
	h.query = "entry0499"
	m.probeRev.Bump()
	tt.Frame()
	if _, ok := tt.Find("entry0499"); !ok {
		t.Fatal("search lost last offscreen result")
	}
	h.query = "no_matching_entry"
	m.probeRev.Bump()
	tt.Frame()
	if _, ok := tt.Find(i18n.T("t_network_empty_no_match")); !ok {
		t.Fatal("no empty filter hint")
	}
	h.query = ""
	m.probeRev.Bump()
	tt.Frame()
	if _, ok := tt.Find("entry0000"); !ok {
		t.Fatal("reset did not restore results")
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("untracked UI reads: %v", got)
	}
}
