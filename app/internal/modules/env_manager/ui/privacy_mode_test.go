package ui

import (
	"strings"
	"testing"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	envmgr "agent_deck/internal/modules/env_manager"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestEnvManagerLocalRevealAndLosslessJSONBackupUnderPrivacyMode(t *testing.T) {
	h := newStubEnvHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	// Seed a Windows environment with a secret API key and private endpoint variable.
	m.activeTab = 4
	m.selectedEnvID = "windows"
	m.ws.VarSubTab = 1
	m.reports["windows"] = envmgr.EnvReport{
		WinEnv: envmgr.WinEnvState{
			Vars: []envmgr.EnvVarEntry{
				{
					Name:     "OPENAI_API_KEY",
					Value:    "sk-raw-env-backup-secret-123456",
					Scope:    envmgr.ScopeUser,
					IsSecret: true,
				},
				{
					Name:  "CUSTOM_ENDPOINT",
					Value: "https://relay.itssx.com/v1",
					Scope: envmgr.ScopeUser,
				},
			},
		},
	}
	m.bodyRev.Bump()

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1440, 900)
	t.Cleanup(tt.Close)
	tt.Frame()

	// 1. Default privacy mode masks secret and private endpoint on screen.
	screen1 := strings.Join(tt.Texts(), "\n")
	if strings.Contains(screen1, "sk-raw-env-backup-secret-123456") || strings.Contains(screen1, "relay.itssx.com") {
		t.Fatalf("Env Manager leaked secret/endpoint under default privacy mode: %q", screen1)
	}

	// 2. (#5) Clicking the single-row eye button reveals ONLY that row locally without disabling global PrivacyMask.
	if err := tt.Click(i18n.T("t_env_vars_tip_toggle_secret")); err != nil {
		t.Fatalf("click row eye button failed: %v", err)
	}
	tt.Frame()
	if !h.Config().PrivacyMask {
		t.Fatalf("#5 clicking single env var eye button must NOT disable global PrivacyMask")
	}
	screen2 := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(screen2, "sk-raw-env-backup-secret-123456") {
		t.Fatalf("#5 expected locally revealed secret visible after clicking eye button")
	}
	if strings.Contains(screen2, "relay.itssx.com") {
		t.Fatalf("#5 other env vars must stay masked while only one row is locally revealed")
	}

	// 3. (#13) Copy JSON Backup must export FULL unredacted JSON (lossless restore) while toast preview stays masked.
	if err := tt.Click(i18n.T("t_env_vars_btn_export_json")); err != nil {
		t.Fatalf("click export JSON failed: %v", err)
	}
	tt.Frame()
	if len(h.copiedTexts) == 0 {
		t.Fatalf("#13 expected JSON backup written to clipboard")
	}
	backupJSON := h.copiedTexts[len(h.copiedTexts)-1]
	if !strings.Contains(backupJSON, "sk-raw-env-backup-secret-123456") || !strings.Contains(backupJSON, "https://relay.itssx.com/v1") {
		t.Fatalf("#13 privacy mode corrupted JSON backup clipboard payload: %s", backupJSON)
	}
	if len(h.toasts) == 0 || strings.Contains(h.toasts[len(h.toasts)-1].Description, "sk-raw-env-backup-secret-123456") {
		t.Fatalf("#13 toast leaked raw secret from copied JSON backup: %+v", h.toasts)
	}
	uistore.Publish(h.Events(), host.PrivacyRelockEvent{})
	tt.Frame()
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "sk-raw-env-backup-secret-123456") || len(m.ws.RevealedSecrets) > 0 {
		t.Fatal("window deactivation left the environment value visible")
	}
	if err := tt.Click(i18n.T("t_env_vars_tip_toggle_secret")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	m.OnLeave()
	tt.Frame()
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "sk-raw-env-backup-secret-123456") || len(m.ws.RevealedSecrets) > 0 {
		t.Fatal("page departure must revoke local visibility")
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked reads, got %v", got)
	}
}
