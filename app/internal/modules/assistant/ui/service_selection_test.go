package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/modules/assistant"
)

func TestServiceSelectionBeforeSettingsLoadNeverSavesDefaults(t *testing.T) {
	dir := t.TempDir()
	cfg := assistant.FailSafeSettings()
	cfg.SystemPrompt = "keep the saved user preferences"
	if err := assistant.SaveSettings(dir, cfg); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "assistant", "settings.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m := New()
	if err = m.Init(newTestHost(dir)); err != nil {
		t.Fatal(err)
	}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.sources = []assistant.Source{{ID: "profile", Label: "Profile"}}
	m.selectModelSource("profile")
	m.setLocalAgentReuse(true)
	m.resetSettingsToDefault()
	m.saveSettingsDebounced()
	m.saveSettingsAsync()
	if m.settingsReady || m.settingsDirty || m.settingsSaveGen != 0 || m.chatDraft.Engine != "" || m.localAgentReuseAllowed() {
		t.Fatal("pending settings accepted mutation or scheduled a write")
	}
	if err = m.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("startup changed preferences: %v", err)
	}
}

func TestServiceSelectionRestoresOnlyExplicitBlankDraftEngine(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		m := New()
		if err := m.Init(newTestHost(t.TempDir())); err != nil {
			t.Fatal(err)
		}
		m.settingsReady = true
		m.sources = []assistant.Source{{ID: "a"}, {ID: "b"}}
		m.settings.DefaultEngine = "a"
		m.chatDraft = assistant.Request{Engine: "a", WorkDir: t.TempDir(), Instruction: "saved text"}
		m.draftEngineExplicit = explicit
		m.chatData.ByID = map[string]assistant.Conversation{"old": {ID: "old", Turns: []assistant.Turn{{Request: assistant.Request{Engine: "a"}}}}}
		m.selectChat("old")
		m.selectModelSource("b")
		m.newChat()
		want := "b"
		if explicit {
			want = "a"
		}
		if m.chatDraft.Engine != want || m.draftEngineExplicit != explicit || m.chatDraft.Instruction != "saved text" {
			t.Fatalf("explicit=%t got engine=%q explicit=%t", explicit, m.chatDraft.Engine, m.draftEngineExplicit)
		}
		if err := m.Shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestServiceScheduleRejectsEmptyPreviewAndUsesSelectedHistory(t *testing.T) {
	assistantWindowWithSources(t, t.TempDir(), "zh-Hans", uikit.SoftLightPalette(), nil, func(test uiTest) {
		m, h := test.m, test.h
		sources := m.sources
		m.sources = nil
		m.gatewaySources = nil
		m.chatDraft.Engine = ""
		m.openScheduleDrawerManual()
		m.sources = sources
		m.gatewaySources = sources
		m.chatDraft.Engine = sources[0].ID
		m.drawerRev.Bump()
		test.tt.Advance(200 * time.Millisecond)
		test.tt.Frame()
		if !strings.Contains(strings.Join(test.tt.Texts(), "\n"), tr("error_source")) {
			t.Fatal("empty preview did not show a warning")
		}
		m.schedManualInstr = "new task"
		m.saveScheduleEditor()
		if m.saving || h.lastToast.Description != tr("error_source") || len(m.svc().Snapshot().Tasks) != 0 {
			t.Fatal("an unpreviewed engine was accepted")
		}
		task := assistant.Task{Request: assistant.Request{Engine: "gateway"}, Current: assistant.Receipt{ModelLabel: "NEW", ModelTarget: "https://new.example"}, History: []assistant.Receipt{{ModelLabel: "OLD", ModelTarget: "https://old.example"}}}
		summary := strings.Join(taskAuthorizedScope(task, task.History[0]).headerLines, "\n")
		if strings.Contains(summary, "new.example") || !strings.Contains(summary, "OLD") || !strings.Contains(summary, "old.example") {
			t.Fatalf("incorrect history: %q", summary)
		}
	})
}

func TestServiceMenuDisambiguatesVersionedRoutes(t *testing.T) {
	const prefix = "https://relay.example.com/"
	list := []assistant.Source{
		{Label: "Relay · same", Target: prefix + "department_a/provider/v1"},
		{Label: "Relay · same", Target: prefix + "department_b/provider/v1"},
		{Label: "Relay · same", Target: prefix + "long_common_department/branch_x/v1"},
		{Label: "Relay · same", Target: prefix + "long_common_department/branch_y/v1"},
	}
	labels := sourceMenuLabels(list)
	if labels[0] == labels[1] || labels[2] == labels[3] {
		t.Fatalf("ambiguous service choices %q", labels)
	}
}

func TestServiceLiveAndCommittedShowAllObservedServices(t *testing.T) {
	allowFinish := make(chan struct{})
	src := assistant.Source{ID: "gw", Label: "AgentDeck · model", Origin: assistant.SourceOriginGateway, Target: "http://127.0.0.1:1234 → https://candidates.example/v1"}
	src.RunTurn = func(ctx context.Context, _ inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
		cb.OnResolved("http://127.0.0.1:1234 → https://first.example/v1", "First")
		cb.OnResolved("http://127.0.0.1:1234 → https://last.example/v1", "Last")
		cb.OnTextDelta("hello")
		select {
		case <-ctx.Done():
			return inference.TurnResponse{}, ctx.Err()
		case <-allowFinish:
		}
		return inference.TurnResponse{StopReason: "end_turn", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hello"}}}, nil
	}
	assistantWindowWithSources(t, t.TempDir(), "zh-Hans", uikit.SoftLightPalette(), []assistant.Source{src}, func(test uiTest) {
		m := test.m
		m.sendChat(assistant.Request{Engine: src.ID, Instruction: "verify"})
		test.pump(func() bool { return m.threadID != "" && len(m.liveTurns[m.threadID].Services) == 2 })
		services := m.liveTurns[m.threadID].Services
		label := turnServiceLabel(src.Target, src, services)
		tip := turnServiceTooltip(src.Label, src.Target, src, services)
		if !strings.Contains(label, "Last") || !strings.Contains(label, "2") || !strings.Contains(label, "last.example") || !test.tt.HasExactText(label) {
			t.Fatalf("missing live service %q in %v", label, test.tt.Texts())
		}
		for _, want := range []string{"First", "Last", "https://first.example/v1", "https://last.example/v1"} {
			if !strings.Contains(tip, want) {
				t.Fatalf("tooltip missing %s: %s", want, tip)
			}
		}
		if strings.Contains(tip, "candidates.example") {
			t.Fatal("candidate leaked into observed service list")
		}
		close(allowFinish)
		test.pump(func() bool { return m.currentChat().Last().Reply.Phase == assistant.Done })
		test.tt.Advance(250 * time.Millisecond)
		test.tt.Frame()
		if !test.tt.HasExactText(label) || len(m.currentChat().Last().Reply.Services) != 2 {
			t.Fatal("committed turn lost the service list")
		}
	})
}
