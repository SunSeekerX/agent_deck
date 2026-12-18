package ui

import (
	"context"
	"testing"

	"agent_deck/internal/core/host"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/quickstart/relay_dir"
)

func TestQuickstartPrivacyFollowsCredentialAndPage(t *testing.T) {
	h := newMockQuickstartHost(t, true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())
	const key = "imported-test-key"
	m.state.APIKey, m.state.ShowAPIKey = "previous", true
	m.applyImportPayloadInUI(relaydir.ImportPayload{App: "codex", APIKey: key, Endpoint: "https://relay.example.com"}, false)
	if m.state.ShowAPIKey || m.state.APIKey != key {
		t.Fatal("import reused the previous reveal")
	}
	for _, action := range []func(){m.OnLeave, func() { uistore.Publish(h.Events(), host.PrivacyRelockEvent{}) }, func() { m.setQuickstartTarget("claude") }} {
		m.state.ShowAPIKey = true
		action()
		if m.state.ShowAPIKey || m.state.APIKey != key || !m.privacyMask() {
			t.Fatal("relock did not preserve the key and global preference")
		}
	}
}
