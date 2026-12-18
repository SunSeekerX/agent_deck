package ui

import (
	"context"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo/ui"
)

func TestMCPPrivacyRequiresExplicitRevealForNonSecretKeys(t *testing.T) {
	ui.TakeTurn(t)
	h := newStubMCPSyncHost(true)
	f, _ := NewFeaturePair()
	if err := f.Init(h); err != nil {
		t.Fatal(err)
	}
	defer f.Shutdown(context.Background())
	ctrl := f.Controller()
	ctrl.mcpServers = []appcfg.MCPServerConfig{{
		Name: "fixture", Command: "node", Transport: "stdio",
		Env:     map[string]string{"SERVICE_URL": "https://hidden.example.com/v1", "NOTES": "privatevalue"},
		Headers: map[string]string{"X-Owner": "hiddenuser@example.com"},
	}}
	ctrl.openMCPEditor(0)
	if ctrl.secUI.ModalRevealSecrets {
		t.Fatal("editor starts in plaintext")
	}
	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() { ctrl.renderMCPModal(p) }, 1250, 920)
	defer tt.Close()
	tt.Frame()
	check := func() {
		t.Helper()
		texts := strings.Join(tt.Texts(), "\n")
		if ctrl.secUI.ModalRevealSecrets || strings.Contains(texts, "hidden.example.com") || strings.Contains(texts, "privatevalue") || strings.Contains(texts, "hiddenuser") {
			t.Fatal("private environment or request headers visible")
		}
	}
	check()
	if err := tt.Click(i18n.T("t_modals_mcp_btn_reveal_edit")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !ctrl.secUI.ModalRevealSecrets || !ctrl.privacyMask() {
		t.Fatal("need an explicit local edit")
	}
	if err := tt.Click("HTTP"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	check()
	if err := tt.Click(i18n.T("t_modals_mcp_btn_reveal_edit")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	uistore.Publish(h.Events(), host.PrivacyRelockEvent{})
	tt.Frame()
	check()
	if !strings.Contains(ctrl.mcpModal.EnvText, "privatevalue") || !strings.Contains(ctrl.mcpModal.HeadersText, "hiddenuser") {
		t.Fatal("relocking modified the draft")
	}
	ctrl.closeMCPModal()
	ctrl.OpenAddMCPModal()
	check()
}
