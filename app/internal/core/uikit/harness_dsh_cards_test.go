package uikit

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestHarnessDSHCardsRenderLightDarkAndInteractions(t *testing.T) {
	ui.TakeTurn(t)

	for _, dark := range []bool{false, true} {
		t.Run(fmt.Sprintf("dark_%v", dark), func(t *testing.T) {
			p := PaletteForOptions("default", dark, 100)
			if dark {
				p.FontScale = 1.15
			}

			ctxOpen := ui.NewSignal(false)
			ctxClicks := 0
			approveHits := 0
			var reviseFeedbacks []string
			todoOpen := false
			var todoToggles []bool
			teamOpen := false
			var teamToggles []bool
			var singleSelected []string
			singleCustom := ""
			var multiSelected []string
			multiCustom := ""

			mounted := ui.NewSignal(true)
			tt := ui.NewTester(func() {
				ui.Show(mounted.Get, func() {
					sv := ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill))
					sv.Children(func() {
						ui.Column().Style(style.Width(style.Fill), style.Padding(12), style.Gap(10)).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Wrap(true)).Children(func() {
								RenderHarnessContextPill(p, HarnessContextPillProps{
									Key:          "ctx-main",
									Label:        "4 turns · 18%",
									Tooltip:      "Context window usage",
									Percent:      18,
									Compacted:    true,
									CompactedTag: "Compacted",
									OpenSig:      ctxOpen,
									OnClick:      func() { ctxClicks++ },
								})
								RenderHarnessContextPill(p, HarnessContextPillProps{
									Key:     "ctx-warn",
									Label:   "12 turns · 72%",
									Percent: 72,
								})
								RenderHarnessContextPill(p, HarnessContextPillProps{
									Key:     "ctx-crit",
									Label:   "20 turns · 94%",
									Percent: 140,
								})
							})

							RenderHarnessPlanCard(p, HarnessPlanProps{
								Key:                 "plan-1",
								Title:               "Execution Plan Review",
								StatusTag:           "Awaiting Approval",
								PlanMarkdown:        "### Steps\n1. Inspect schema\n2. Apply patch\n",
								AwaitingApproval:    true,
								ApproveLabel:        "Approve & Execute",
								ReviseLabel:         "Request Changes",
								FeedbackPlaceholder: "Enter plan feedback...",
								OnApprove:           func() { approveHits++ },
								OnRevise:            func(fb string) { reviseFeedbacks = append(reviseFeedbacks, fb) },
							})

							RenderHarnessTodoBar(p, HarnessTodoBarProps{
								Key:   "todo-1",
								Title: "Tasks 1/3",
								Items: []HarnessTodoItem{
									{ID: "t1", Content: "Read workspace config", Status: "completed"},
									{ID: "t2", Content: "Build reusable UI cards", Status: "in_progress"},
									{ID: "t3", Content: "Run Windows verification", Status: "pending"},
								},
								Expanded: &todoOpen,
								OnToggle: func(open bool) { todoToggles = append(todoToggles, open) },
							})

							RenderHarnessQuestionCard(p, HarnessQuestionProps{
								Key:               "q-single",
								Header:            "Your Input Needed",
								Question:          "Choose storage strategy",
								Options:           []string{"SQLite (Recommended)", "JSON File"},
								MultiSelect:       false,
								CustomPlaceholder: "Custom strategy...",
								SubmitLabel:       "Confirm Single",
								OnSubmit: func(sel []string, custom string) {
									singleSelected = append([]string(nil), sel...)
									singleCustom = custom
								},
							})

							RenderHarnessQuestionCard(p, HarnessQuestionProps{
								Key:               "q-multi",
								Header:            "Select Checks",
								Question:          "Which checks should run?",
								Options:           []string{"Unit Tests", "Vet", "Lint"},
								MultiSelect:       true,
								CustomPlaceholder: "Extra checks...",
								SubmitLabel:       "Confirm Multi",
								OnSubmit: func(sel []string, custom string) {
									multiSelected = append([]string(nil), sel...)
									multiCustom = custom
								},
							})

							RenderHarnessTeamCard(p, HarnessTeamCardProps{
								Key:   "team-1",
								Title: "Agent Team · 1/3",
								Tasks: []HarnessTeamTask{
									{ID: "arch", Title: "Design API contract", Assignee: "Planner", Status: "done"},
									{ID: "impl", Title: "Implement UIKit cards", Assignee: "Builder", Status: "in_progress", DependsOn: []string{"arch"}},
									{ID: "verify", Title: "Run test suite", Assignee: "QA", Status: "pending", DependsOn: []string{"impl"}},
								},
								Expanded: &teamOpen,
								OnToggle: func(open bool) { teamToggles = append(teamToggles, open) },
							})
						})
					})
				})
			}, 900, 1400)
			defer func() {
				mounted.Set(false)
				tt.Close()
			}()

			tt.Frame()
			if reads := tt.Untracked(); len(reads) > 0 {
				t.Fatalf("unexpected untracked reactive reads on initial render: %v", reads)
			}

			// 1. Context pill click & OpenSig toggle.
			if _, ok := tt.Find("Compacted"); !ok {
				t.Fatal("expected Compacted badge on context pill")
			}
			if err := tt.Click("4 turns · 18%"); err != nil {
				t.Fatalf("click context pill: %v", err)
			}
			ctxOpen.Set(true)
			tt.Frame()
			if ctxClicks != 1 {
				t.Fatalf("expected ctxClicks=1, got %d", ctxClicks)
			}

			// 2. Plan card approve + feedback revise.
			if err := tt.Click("Approve & Execute"); err != nil {
				t.Fatalf("click Approve & Execute: %v", err)
			}
			tt.Frame()
			if approveHits != 1 {
				t.Fatalf("expected approveHits=1, got %d", approveHits)
			}
			if err := tt.Click("Enter plan feedback..."); err != nil {
				t.Fatalf("click plan feedback input: %v", err)
			}
			tt.Type("Keep diff minimal")
			tt.Frame()
			if err := tt.Click("Request Changes"); err != nil {
				t.Fatalf("click Request Changes: %v", err)
			}
			tt.Frame()
			if len(reviseFeedbacks) != 1 || reviseFeedbacks[0] != "Keep diff minimal" {
				t.Fatalf("expected revise feedback [Keep diff minimal], got %v", reviseFeedbacks)
			}

			// 3. Todo bar collapsed preview -> expand via click.
			if _, ok := tt.Find("Build reusable UI cards"); !ok {
				t.Fatal("expected collapsed todo bar to preview active in-progress item")
			}
			if _, ok := tt.Find("Run Windows verification"); ok {
				t.Fatal("pending todo item should be hidden while collapsed")
			}
			if err := tt.Click("Tasks 1/3"); err != nil {
				t.Fatalf("click todo header: %v", err)
			}
			tt.Frame()
			if !todoOpen || len(todoToggles) != 1 || !todoToggles[0] {
				t.Fatalf("expected todo bar expanded, todoOpen=%v toggles=%v", todoOpen, todoToggles)
			}
			if _, ok := tt.Find("Run Windows verification"); !ok {
				t.Fatal("expanded todo items not rendered")
			}

			// 4. Single-select question card: switching chip replaces previous choice + custom text submits.
			if err := tt.Click("SQLite (Recommended)"); err != nil {
				t.Fatalf("click first single option: %v", err)
			}
			if err := tt.Click("JSON File"); err != nil {
				t.Fatalf("click second single option: %v", err)
			}
			if err := tt.Click("Custom strategy..."); err != nil {
				t.Fatalf("focus single custom input: %v", err)
			}
			tt.Type("with atomic write")
			tt.Frame()
			if err := tt.Click("Confirm Single"); err != nil {
				t.Fatalf("click Confirm Single: %v", err)
			}
			tt.Frame()
			if len(singleSelected) != 1 || singleSelected[0] != "JSON File" || singleCustom != "with atomic write" {
				t.Fatalf("unexpected single question submission: selected=%v custom=%q", singleSelected, singleCustom)
			}

			// 5. Multi-select question card: selects multiple chips and preserves option order.
			if err := tt.Click("Lint"); err != nil {
				t.Fatalf("click Lint option: %v", err)
			}
			if err := tt.Click("Unit Tests"); err != nil {
				t.Fatalf("click Unit Tests option: %v", err)
			}
			if err := tt.Click("Confirm Multi"); err != nil {
				t.Fatalf("click Confirm Multi: %v", err)
			}
			tt.Frame()
			if len(multiSelected) != 2 || multiSelected[0] != "Unit Tests" || multiSelected[1] != "Lint" || multiCustom != "" {
				t.Fatalf("unexpected multi question submission: selected=%v custom=%q", multiSelected, multiCustom)
			}

			// 6. Agent Team DAG card expands to show tasks, assignees, and dependency edges.
			if err := tt.Click("Agent Team · 1/3"); err != nil {
				t.Fatalf("click team header: %v", err)
			}
			tt.Frame()
			if !teamOpen || len(teamToggles) != 1 || !teamToggles[0] {
				t.Fatalf("expected team card expanded, teamOpen=%v toggles=%v", teamOpen, teamToggles)
			}
			for _, needle := range []string{"Design API contract", "Builder", "← arch", "← impl"} {
				if _, ok := tt.Find(needle); !ok {
					t.Fatalf("expected expanded team card to render %q", needle)
				}
			}

			if reads := tt.Untracked(); len(reads) > 0 {
				t.Fatalf("unexpected untracked reactive reads after interactions: %v", reads)
			}
		})
	}
}

func TestHarnessDSHCardsApprovedAnsweredScrollAndCycleSafeDAG(t *testing.T) {
	ui.TakeTurn(t)
	p := PaletteFor(false)

	// Verify cycle-safe DAG depth calculation.
	levels := computeHarnessTeamLevels([]HarnessTeamTask{
		{ID: "a", DependsOn: []string{"b"}},
		{ID: "b", DependsOn: []string{"a"}},
		{ID: "c", DependsOn: []string{"c"}},
		{ID: "d", DependsOn: []string{"a"}},
	})
	if len(levels) != 4 {
		t.Fatalf("expected 4 DAG levels, got %d", len(levels))
	}
	if clampHarnessPercent(-10) != 0 || clampHarnessPercent(150) != 100 || clampHarnessPercent(42) != 42 {
		t.Fatal("clampHarnessPercent out of range")
	}

	var longPlanLines []string
	for i := 0; i < 20; i++ {
		longPlanLines = append(longPlanLines, fmt.Sprintf("- Step %d: verify module output", i+1))
	}
	longPlan := strings.Join(longPlanLines, "\n")

	var manyTodos []HarnessTodoItem
	for i := 0; i < 12; i++ {
		manyTodos = append(manyTodos, HarnessTodoItem{
			ID:      fmt.Sprintf("item-%d", i),
			Content: fmt.Sprintf("Completed task %d", i+1),
			Status:  "completed",
		})
	}

	var manyTeam []HarnessTeamTask
	for i := 0; i < 9; i++ {
		st := "done"
		if i == 8 {
			st = "failed"
		}
		var deps []string
		if i > 0 {
			deps = []string{fmt.Sprintf("t%d", i-1)}
		}
		manyTeam = append(manyTeam, HarnessTeamTask{
			ID:        fmt.Sprintf("t%d", i),
			Title:     fmt.Sprintf("Worker step %d", i+1),
			Assignee:  fmt.Sprintf("Agent-%d", i+1),
			Status:    st,
			DependsOn: deps,
		})
	}

	mounted := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Show(mounted.Get, func() {
			sv := ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill))
			sv.Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(10), style.Gap(10)).Children(func() {
					RenderHarnessPlanCard(p, HarnessPlanProps{
						Key:              "plan-approved",
						Title:            "Approved Plan",
						StatusTag:        "Approved",
						PlanMarkdown:     longPlan,
						AwaitingApproval: true,
						Approved:         true,
						ApproveLabel:     "Approve & Execute",
						ReviseLabel:      "Request Changes",
					})
					RenderHarnessQuestionCard(p, HarnessQuestionProps{
						Key:          "q-done",
						Header:       "Decision Recorded",
						Question:     "Deploy target?",
						Options:      []string{"Staging", "Production"},
						Answered:     true,
						AnsweredText: "Staging",
						SubmitLabel:  "Confirm",
					})
					RenderHarnessTodoBar(p, HarnessTodoBarProps{
						Key:         "todo-all-done",
						Title:       "Tasks 12/12",
						Items:       manyTodos,
						DefaultOpen: true,
					})
					RenderHarnessTeamCard(p, HarnessTeamCardProps{
						Key:         "team-many",
						Title:       "Agent Team · 8/9",
						Tasks:       manyTeam,
						DefaultOpen: true,
					})
				})
			})
		})
	}, 900, 1200)
	defer func() {
		mounted.Set(false)
		tt.Close()
	}()

	tt.Frame()
	if _, ok := tt.Find("Approved"); !ok {
		t.Fatal("approved plan status tag not rendered")
	}
	if _, ok := tt.Find("Approve & Execute"); ok {
		t.Fatal("approved plan must hide Approve & Execute button")
	}
	if _, ok := tt.Find("Staging"); !ok {
		t.Fatal("answered question text not rendered")
	}
	if _, ok := tt.Find("Confirm"); ok {
		t.Fatal("answered question must hide Confirm button")
	}
	if _, ok := tt.Find("Completed task 1"); !ok {
		t.Fatal("default-open todo items not rendered")
	}
	if _, ok := tt.Find("Worker step 1"); !ok {
		t.Fatal("default-open team DAG tasks not rendered")
	}
	if reads := tt.Untracked(); len(reads) > 0 {
		t.Fatalf("unexpected untracked reactive reads: %v", reads)
	}
}
