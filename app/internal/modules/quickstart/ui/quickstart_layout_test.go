package ui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/quickstart/relay_dir"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestQuickstartLayoutTracksHostChanges(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")
	h := newMockQuickstartHost(t, true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	m.state.Step = 4
	devOpen := ui.NewSignal(false)
	ratio := ui.NewSignal[float32](62)
	pal := uikit.PaletteFor(true)
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
				ui.Box().Style(s.Width(224), s.Height(s.Fill), s.NoShrink(true))
				ui.Column().Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0)).Children(func() {
					ui.Row().Style(s.Height(46), s.NoShrink(true)).Children(func() {
						ui.Button("Toggle Dev").OnClick(func() {
							devOpen.Set(!devOpen.Peek())
						})
					})
					ui.Show(devOpen, func() {
						ui.SplitVerticalPercent(ratio, func() {
							ui.Column().Key("dev_net_main_top").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() { m.Render(pal) })
						}, func() { ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)) }).Limits(ui.SplitLimits{FirstMin: 180, SecondMin: 170}).Key("dev_net_dock_split").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
					}, func() {
						m.Render(pal)
					})
				})
			})
			ui.Box().Style(s.Height(26), s.NoShrink(true))
		})
	}, 1080, 680, ui.TesterOptions{Dark: true})
	assertLayout := func(compact bool) {
		t.Helper()
		if tt.FrameRequested() {
			tt.Frame()
		}
		if m.state.Step4RenderedCompact != compact {
			t.Fatalf("compact=%v, want %v (body height %.1f)", m.state.Step4RenderedCompact, compact, m.state.Step4RenderedBodyH)
		}
		if tt.FrameRequested() {
			t.Fatal("layout keeps requesting frames after settling")
		}
		field, ok := tt.AccessByRole(ui.RoleTextField, i18n.T("t_quickstart_field_base_url"))
		dock, dockOK := tt.Find("Windows")
		if !ok || field.Offscreen || field.Bounds.H <= 0 || !dockOK || field.Bounds.Y+field.Bounds.H >= dock.Y {
			t.Fatalf("Base URL is obscured: field=%+v dock=%+v", field.Bounds, dock)
		}
	}
	assertLayout(false)
	for i := 0; i < 3; i++ {
		if err := tt.Click("Toggle Dev"); err != nil {
			t.Fatal(err)
		}
		assertLayout(true)
		if err := tt.Click("Toggle Dev"); err != nil {
			t.Fatal(err)
		}
		assertLayout(false)
	}
	tt.Resize(1080, 500)
	assertLayout(true)
	tt.Resize(1080, 900)
	assertLayout(false)
}

func TestQuickstartRelayCollapsePreservesFilters(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")
	h := newMockQuickstartHost(t, true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	m.state.Step = 4
	m.state.Step4CompactRelaysExpanded = true
	m.state.RelaySearch = "open"
	m.state.RelayTierFilter = string(relaydir.TierRelayVerified)
	count := len(m.quickstartFilteredRelays())
	if count == 0 {
		t.Fatal("expected providers matching the test filters")
	}
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { m.Render(uikit.PaletteFor(true)) })
	}, 1080, 450, ui.TesterOptions{Dark: true})
	if err := tt.Click(i18n.T("t_quickstart_relays_collapse")); err != nil {
		t.Fatal(err)
	}
	if _, ok := tt.Find(i18n.T("t_quickstart_relays_collapse")); ok || m.state.Step4CompactRelaysExpanded {
		t.Fatal("directory did not collapse after searching")
	}
	if err := tt.Click(i18n.Tf("t_quickstart_relays_expand_all", i18n.Args{"count": count})); err != nil {
		t.Fatal(err)
	}
	if !m.state.Step4CompactRelaysExpanded || m.state.RelaySearch != "open" || m.state.RelayTierFilter != string(relaydir.TierRelayVerified) || len(m.quickstartFilteredRelays()) != count {
		t.Fatal("expanding the directory lost its previous filters")
	}
}

func TestQuickstartModelPickerMultilineErrorActions(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, strings.Repeat("bad gateway\n", 24))
	}))
	defer srv.Close()
	h := newMockQuickstartHost(t, false)
	h.uiQueue = make(chan func(), 16)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	m.state.Step = 4
	m.state.BaseURL = srv.URL
	m.state.APIKey = "review_dummy"
	m.fetchQuickstartModelsAndInspectAsync()
	h.waitUIUntil(t, 5*time.Second, func() bool { return !m.state.FetchingModels })
	if !strings.Contains(m.state.FetchErr, "\n") {
		t.Fatal("expected a multiline HTTP error")
	}
	m.RegisterOverlays(h.Overlays())
	m.openQuickstartModelPicker("model")
	m.state.ModelPicker.Search = "my-custom-model"
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(uikit.PaletteFor(true))
			h.Overlays().RenderAll(uikit.PaletteFor(true))
		})
	}, 1080, 680, ui.TesterOptions{Dark: true})
	customLabel := i18n.Tf("t_quickstart_model_picker_use_custom", i18n.Args{"model": "my-custom-model"})
	if err := tt.Click(customLabel); err != nil {
		t.Fatal(err)
	}
	if m.state.ModelPicker.Open || m.state.Model != "my-custom-model" {
		t.Fatal("custom action was obscured by the error message")
	}
	m.openQuickstartModelPicker("model")
	tt.Frame()
	tt.Scroll(ui.Point{X: 540, Y: 400}, 0, 1600)
	if err := tt.Click("claude-haiku-4-5-20251001"); err != nil {
		t.Fatal(err)
	}
	if m.state.ModelPicker.Open || m.state.Model != "claude-haiku-4-5-20251001" {
		t.Fatal("could not select a preset after scrolling the error message")
	}
}
