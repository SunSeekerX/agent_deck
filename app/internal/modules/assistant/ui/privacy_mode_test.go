package ui

import (
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/modules/assistant"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type privacyAssistantHost struct {
	*testHost
	cfg appcfg.Config
}

func (h *privacyAssistantHost) Config() appcfg.Config { return h.cfg }
func (h *privacyAssistantHost) UpdateConfig(fn func(*appcfg.Config)) {
	if fn != nil {
		fn(&h.cfg)
	}
}

func TestAssistantPrivacyMasksWelcomeAndTurnServiceTargets(t *testing.T) {
	dir := t.TempDir()
	h := &privacyAssistantHost{
		testHost: newTestHost(dir),
		cfg:      appcfg.DefaultConfig(),
	}
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	privSrc := assistant.Source{
		ID:       "custom:priv-relay",
		Origin:   assistant.SourceOriginCustom,
		Label:    "Private Relay (relay.itssx.com)",
		Provider: "openai",
		Target:   "https://relay.itssx.com/v1",
		Protocol: "openai_responses",
	}
	m.customSources = []assistant.Source{privSrc}
	m.sources = []assistant.Source{privSrc}
	m.chatDraft.Engine = privSrc.ID
	m.composerRev.Bump()

	// 1. Check helper outputs directly for tooltip, menu label, and turn service masking.
	tip := m.sourceTooltip(privSrc)
	if strings.Contains(tip, "relay.itssx.com") {
		t.Fatalf("#11 sourceTooltip leaked private upstream URL under privacy mode: %q", tip)
	}
	labels := m.sourceMenuLabels([]assistant.Source{privSrc})
	if len(labels) != 1 || strings.Contains(labels[0], "relay.itssx.com") {
		t.Fatalf("#11 sourceMenuLabels leaked private upstream URL under privacy mode: %v", labels)
	}

	// 2. Render welcome service strip and turn service header under default privacy mode.
	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.renderWelcomeServiceStrip(p)
			m.renderModelSelectorButton(p, ui.NewSignal(false))
			m.renderServiceDrawerCatalog(p)
			ui.Row().Children(func() {
				m.renderTurnService(p, privSrc.Label, privSrc.Target, privSrc, []assistant.ServiceHit{
					{Name: "Relay (relay.itssx.com)", Target: "http://127.0.0.1:4000 → https://relay.itssx.com/v1"},
				})
			})
		})
	}, 1280, 940)
	t.Cleanup(tt.Close)
	tt.Frame()

	rendered := strings.Join(tt.Texts(), "\n")
	if strings.Contains(rendered, "relay.itssx.com") {
		t.Fatalf("#11 Assistant welcome strip or turn service tag leaked raw upstream host: %q", rendered)
	}
	if !strings.Contains(rendered, "r***.i***.com") {
		t.Fatalf("#11 expected masked private upstream domain in Assistant UI, got: %q", rendered)
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked reads, got %v", got)
	}
}

func TestAssistantPrivacyGatewayCandidates(t *testing.T) {
	const targets = "http://127.0.0.1:4000 → https://first.private.net/v1, https://second.private.net/v2, https://api.openai.com/v1"
	got := maskAssistantTarget(targets, true)
	if strings.Contains(got, "private.net") || strings.Count(got, ", ") != 2 || !strings.Contains(got, "https://api.openai.com/v1") || !strings.Contains(got, "/v2") {
		t.Fatalf("lost or exposed a gateway candidate: %q", got)
	}
	if maskAssistantTarget(targets, false) != targets {
		t.Fatal("original candidates modified")
	}
	if got := maskAssistantTarget("C:/Users/PrivateFixture/bin/cli.exe", true); strings.Contains(got, "PrivateFixture") {
		t.Fatal("CLI source exposed user path")
	}
}
