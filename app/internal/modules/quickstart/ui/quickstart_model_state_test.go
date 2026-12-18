package ui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/modules/quickstart/model_fetch"
)

func TestQuickstartCodexWindowDraft(t *testing.T) {
	m := New()
	if err := m.Init(newMockQuickstartHost(t, true)); err != nil {
		t.Fatal(err)
	}
	m.state.TargetID = "codex"
	m.applyQuickstartGroupURL("a", "https://relay.example/a/v1")
	before := quickstartDraftFingerprintOf(m.buildQuickstartApplyRequest())
	m.setQuickstartCodexContextWindow("", true)
	if req := m.buildQuickstartApplyRequest(); !req.CodexContextWindowEdited || quickstartDraftFingerprintOf(req) == before {
		t.Fatal("explicit catalog default lost in request or draft fingerprint")
	}
	m.setQuickstartCodexContextWindow("872000", true)
	m.applyQuickstartGroupURL("a", "https://relay.example/a/v1/")
	if m.state.CodexContextWindow != "872000" {
		t.Fatal("same endpoint reset the current selection")
	}
	m.applyQuickstartGroupURL("b", "https://relay.example/b/v1")
	if req := m.buildQuickstartApplyRequest(); req.CodexContextWindow != "" || req.CodexContextWindowEdited {
		t.Fatal("window selection leaked across groups")
	}
}

func setQuickstartTestModel(m *Module, field, value string) {
	switch field {
	case "fast":
		m.state.FastModel = value
	case "codex":
		m.state.CodexModel = value
	case "gemini":
		m.state.GeminiModel = value
	default:
		m.state.Model = value
	}
}

func TestQuickstartRecommendedModelsInvalidateResults(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"claude-sonnet-4-5-20250929"},{"id":"claude-haiku-4-5-20251001"},{"id":"gpt-5.4"},{"id":"gemini-2.5-pro"}],"modelsByType":{"claude_code":["claude-sonnet-4-5-20250929","claude-haiku-4-5-20251001"],"codex":["gpt-5.4"],"gemini":["gemini-2.5-pro"]}}`)
	}))
	defer srv.Close()
	for _, field := range []string{"model", "fast", "codex", "gemini"} {
		t.Run(field, func(t *testing.T) {
			h := newMockQuickstartHost(t, false)
			h.uiQueue = make(chan func(), 16)
			m := New()
			if err := m.Init(h); err != nil {
				t.Fatal(err)
			}
			m.state.TargetID = "universal"
			m.state.BaseURL = srv.URL
			m.state.APIKey = "review_dummy"
			m.reconcileQuickstartEndpointEdits()
			setQuickstartTestModel(m, field, "previous-model")
			m.syncQuickstartModelEditTrackers()
			m.state.SaveResult = &registry.QuickstartApplyResult{WrittenPaths: []string{"saved-config"}}
			m.state.ReloadPlan = &registry.ClientReloadPlan{}
			probe := &modelfetch.ProbeResult{OK: true}
			m.state.ProbeResult = probe
			seq := m.state.ProbeSeq
			m.fetchQuickstartModelsAndInspectAsync()
			h.waitUIUntil(t, 5*time.Second, func() bool { return !m.state.FetchingModels })
			m.reconcileQuickstartEndpointEdits()
			if m.quickstartModelFieldValue(field) == "previous-model" || m.state.SaveResult != nil || m.state.ReloadPlan != nil {
				t.Fatalf("field %s changed without invalidating the saved result", field)
			}
			if field == "model" {
				if m.state.ProbeResult != nil || m.state.ProbeSeq <= seq {
					t.Fatal("primary model change retained the old probe result")
				}
			} else if m.state.ProbeResult != probe || m.state.ProbeSeq != seq {
				t.Fatal("secondary model change invalidated an unchanged primary probe")
			}
			if m.state.ModelUserRev != 0 || m.state.FastModelUserRev != 0 || m.state.CodexModelUserRev != 0 || m.state.GeminiModelUserRev != 0 {
				t.Fatal("automatic recommendations were recorded as user edits")
			}
			saved := &registry.QuickstartApplyResult{WrittenPaths: []string{"saved-config"}}
			m.state.SaveResult = saved
			m.state.ProbeResult = probe
			m.fetchQuickstartModelsAndInspectAsync()
			h.waitUIUntil(t, 5*time.Second, func() bool { return !m.state.FetchingModels })
			if m.state.SaveResult != saved || m.state.ProbeResult != probe {
				t.Fatal("refreshing unchanged models invalidated current results")
			}
		})
	}
}

func TestQuickstartModelEditsInvalidateSavedResult(t *testing.T) {
	for _, field := range []string{"model", "fast", "codex", "gemini"} {
		for _, picker := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/picker=%v", field, picker), func(t *testing.T) {
				h := newMockQuickstartHost(t, true)
				m := New()
				if err := m.Init(h); err != nil {
					t.Fatal(err)
				}
				m.reconcileQuickstartEndpointEdits()
				m.state.SaveResult = &registry.QuickstartApplyResult{WrittenPaths: []string{"saved-config"}}
				m.state.SaveErr = "previous save failure"
				if picker {
					m.applyQuickstartModelSelection(field, "my-custom-model")
				} else {
					setQuickstartTestModel(m, field, "my-custom-model")
					m.reconcileQuickstartEndpointEdits()
				}
				if m.state.SaveResult != nil || m.state.SaveErr != "" {
					t.Fatal("model edit retained the old save outcome")
				}
			})
		}
	}
}
