package relaydir

import (
	"agent_deck/internal/core/config"
	"testing"
)

func TestQuickstartFixPreserveLegacyUserEntryID(t *testing.T) {
	m := NewManager("")
	entry := RelayEntry{ID: "user_legacy", Name: "Old", Endpoints: map[appcfg.Protocol]string{appcfg.ProtocolOpenAIChat: "http://127.0.0.1:8317/v1"}}
	if err := m.AddUserEntry(entry); err != nil {
		t.Fatal(err)
	}
	entry.ID, entry.Name = "", "Updated"
	if err := m.AddUserEntry(entry); err != nil {
		t.Fatal(err)
	}
	got, ok := m.FindByID("user_legacy")
	if !ok || got.Name != "Updated" || m.Status("").UserCount != 1 {
		t.Fatalf("legacy update duplicated or lost ID: %+v", got)
	}
}

func TestQuickstartFixAddSamePortDifferentPaths(t *testing.T) {
	m := NewManager("")
	for _, p := range []string{"/gateway-a/v1", "/gateway-b/v1"} {
		if e := m.AddUserEntry(RelayEntry{Name: p, Endpoints: map[appcfg.Protocol]string{appcfg.ProtocolOpenAIChat: "http://127.0.0.1:3000" + p}}); e != nil {
			t.Fatal(e)
		}
	}
	if m.Status("").UserCount != 2 {
		t.Fatal("regression: unexpected result")
	}
}
func TestQuickstartFixLocalMatchIgnoresPort(t *testing.T) {
	m := NewManager("")
	for _, p := range []string{"3000", "8317"} {
		if e := m.AddUserEntry(RelayEntry{ID: p, Name: p, Endpoints: map[appcfg.Protocol]string{appcfg.ProtocolOpenAIChat: "http://127.0.0.1:" + p + "/v1"}}); e != nil {
			t.Fatal(e)
		}
	}
	hit, ok := m.MatchByBaseURL("http://127.0.0.1:8317/v1")
	if !ok || hit.ID != "8317" {
		t.Fatal("regression: unexpected result", hit)
	}
}

func TestQuickstartFixCustomIdentityPreservesCaseAndHomepage(t *testing.T) {
	m := NewManager("")
	for _, path := range []string{"/A/v1", "/a/v1"} {
		if err := m.AddUserEntry(RelayEntry{Name: path, Homepage: "https://same.example", Endpoints: map[appcfg.Protocol]string{appcfg.ProtocolOpenAIChat: "https://private.example" + path}}); err != nil {
			t.Fatal(err)
		}
	}
	if m.Status("").UserCount != 2 {
		t.Fatal("distinct routes collided")
	}
	for _, path := range []string{"/A/v1", "/a/v1"} {
		hit, ok := m.MatchByBaseURL("https://private.example" + path)
		if !ok || hit.Name != path {
			t.Fatal(path, hit, ok)
		}
	}
	if _, ok := m.MatchByBaseURL("https://private.example/unknown/v1"); ok {
		t.Fatal("unknown private route matched")
	}
}
