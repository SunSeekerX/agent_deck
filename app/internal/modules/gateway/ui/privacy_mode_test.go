package ui

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/modules/gateway"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestGatewayPrivacyMasksUpstreamAndOAuthPoolAndSanitizesGeminiError(t *testing.T) {
	h := newStubGatewayHost(false, nil)
	h.cfg.Gateway.ListenAddr = "192.168.10.22:4000"
	h.cfg.Gateway.Upstreams = []appcfg.GatewayUpstream{
		{
			ID:       "up-priv",
			Name:     "Private Relay (ssx@itssx.com)",
			Protocol: appcfg.ProtocolAnthropicMessages,
			BaseURL:  "https://relay.itssx.com/v1",
			APIKey:   "sk-priv-999888777",
			Enabled:  true,
		},
	}

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	// 1. probeUpstreamModels must always strip Gemini ?key=... from error messages.
	_, _, _, diagErr := probeUpstreamModels(context.Background(), &http.Client{Timeout: time.Second}, appcfg.ProtocolGemini, "http://127.0.0.1:1", "AIzaSySuperSecretGeminiKey999")
	if diagErr == "" {
		t.Fatalf("expected connection error from closed port")
	}
	if strings.Contains(diagErr, "AIzaSySuperSecretGeminiKey999") {
		t.Fatalf("probeUpstreamModels leaked Gemini API key in error: %s", diagErr)
	}

	// 2. Gateway main view masks listen addr, private upstream URL, and email in name by default.
	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1440, 900)
	t.Cleanup(tt.Close)
	tt.Frame()

	texts := strings.Join(tt.Texts(), "\n")
	if strings.Contains(texts, "relay.itssx.com") || strings.Contains(texts, "ssx@itssx.com") || strings.Contains(texts, "192.168.10.22") {
		t.Fatalf("Gateway view leaked private endpoint/email/LAN IP under default privacy mode: %q", texts)
	}
	if !strings.Contains(texts, privacy.MaskEndpoint("https://relay.itssx.com/v1")) {
		t.Fatalf("expected masked upstream URL in Gateway view, got: %q", texts)
	}

	// 3. OAuth Pool modal masks credential label, base URL, and token until privacy is toggled off.
	m.OpenOAuthPoolModal()
	pool := map[string][]cachedOAuthCred{
		"codex": {
			{
				cred: gateway.OAuthPoolCredential{
					AccountID: "cred-1",
					AgentID:   "codex",
					Provider:  "codex",
					Protocol:  appcfg.ProtocolOpenAIResponses,
					Label:     "ssx@itssx.com",
					BaseURL:   "https://pool.itssx.com/v1",
					Token:     "tok-secret-value-123456",
				},
				expiresAt: time.Now().Add(time.Hour),
			},
		},
	}
	m.oauthPoolCache.Store(&pool)
	m.oauthPoolCacheRev.Add(1)
	m.modalRev.Bump()
	tt.Frame()

	poolTexts := strings.Join(tt.Texts(), "\n")
	if strings.Contains(poolTexts, "ssx@itssx.com") || strings.Contains(poolTexts, "pool.itssx.com") || strings.Contains(poolTexts, "tok-secret-value") {
		t.Fatalf("OAuth Pool modal leaked account/endpoint/token under privacy mode: %q", poolTexts)
	}

	// Toggle privacy OFF via modal button and verify plaintext reveals.
	if err := tt.Click(i18n.T("t_privacy_pill_on")); err != nil {
		t.Fatalf("click gw-pool-privacy failed: %v", err)
	}
	tt.Frame()
	if m.privacyMask() {
		t.Fatalf("expected PrivacyMask=false after clicking gw-pool-privacy")
	}
	poolPlain := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(poolPlain, "ssx@itssx.com") {
		t.Fatalf("expected plaintext OAuth label after disabling privacy, got: %q", poolPlain)
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked reads in Gateway privacy test, got %v", got)
	}
}
