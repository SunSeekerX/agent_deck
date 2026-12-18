package uikit

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestHarnessCardsRenderLightDarkAndInteractions(t *testing.T) {
	ui.TakeTurn(t)

	for _, dark := range []bool{false, true} {
		t.Run(fmt.Sprintf("dark_%v", dark), func(t *testing.T) {
			p := PaletteForOptions("default", dark, 100)
			if dark {
				p.FontScale = 1.15
			}

			thinkOpen := false
			var thinkToggles []bool
			toolOpen := false
			var toolToggles []bool
			undoHits := 0
			var copied []string
			allowOnceHits, allowSessionHits, denyHits := 0, 0, 0
			schedConfirmHits, schedEditHits, schedDismissHits := 0, 0, 0

			diffSample := strings.Join([]string{
				"--- a/main.go",
				"+++ b/main.go",
				"@@ -1,3 +1,4 @@",
				" package main",
				"-var mode = \"old\"",
				"+var mode = \"new\"",
				"+var ready = true",
			}, "\n")

			mounted := ui.NewSignal(true)
			tt := ui.NewTester(func() {
				ui.Show(mounted.Get, func() {
					sv := ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill))
					sv.Children(func() {
						ui.Column().Style(style.Width(style.Fill), style.Padding(12), style.Gap(10)).Children(func() {
							RenderHarnessThinkingCard(p, HarnessThinkingProps{
								Key:       "t1",
								Title:     "Reasoning Step",
								Content:   "Checking workspace layout and verifying files.",
								Streaming: true,
								Expanded:  &thinkOpen,
								OnToggle:  func(open bool) { thinkToggles = append(thinkToggles, open) },
							})
							RenderHarnessToolCard(p, HarnessToolProps{
								Key:          "tool1",
								Status:       HarnessToolDone,
								KindLabel:    "EDIT",
								ToolName:     "apply_patch",
								Summary:      "Update config loader",
								StatusLabel:  "Done",
								DurationText: "142ms",
								InputLabel:   "Input",
								OutputLabel:  "Output",
								InputText:    `{"path":"main.go"}`,
								OutputText:   "Patched 1 file",
								DiffText:     diffSample,
								CopyLabel:    "Copy",
								UndoLabel:    "Undo",
								OnUndo:       func() { undoHits++ },
								OnCopy:       func(text string) { copied = append(copied, text) },
								Expanded:     &toolOpen,
								OnToggle:     func(open bool) { toolToggles = append(toolToggles, open) },
							})
							RenderHarnessApprovalCard(p, HarnessApprovalProps{
								Key:               "a1",
								Title:             "Permission Needed",
								ActionSummary:     "Run database migration script",
								Detail:            "go run ./cmd/migrate --apply",
								DiffText:          diffSample,
								Danger:            dark,
								AllowOnceLabel:    "Allow Once",
								AllowSessionLabel: "Allow Session",
								DenyLabel:         "Deny",
								OnAllowOnce:       func() { allowOnceHits++ },
								OnAllowSession:    func() { allowSessionHits++ },
								OnDeny:            func() { denyHits++ },
							})
							RenderHarnessScheduleProposalCard(p, HarnessScheduleProposalProps{
								Key:          "s1",
								Title:        "Daily Digest",
								Summary:      "Summarize active PRs every morning.",
								ScheduleText: "09:00 daily",
								ChannelText:  "Desktop notification",
								ConfirmLabel: "Confirm",
								EditLabel:    "Edit",
								DismissLabel: "Dismiss",
								OnConfirm:    func() { schedConfirmHits++ },
								OnEdit:       func() { schedEditHits++ },
								OnDismiss:    func() { schedDismissHits++ },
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
			if reads := tt.Untracked(); len(reads) > 0 {
				t.Fatalf("unexpected untracked reactive reads on initial render: %v", reads)
			}

			// Thinking card toggles cleanly via click.
			if err := tt.Click("Reasoning Step"); err != nil {
				t.Fatalf("click thinking header: %v", err)
			}
			tt.Frame()
			if !thinkOpen || len(thinkToggles) != 1 || !thinkToggles[0] {
				t.Fatalf("expected thinking card expanded, thinkOpen=%v toggles=%v", thinkOpen, thinkToggles)
			}
			if _, ok := tt.Find("Checking workspace layout and verifying files."); !ok {
				t.Fatal("expanded thinking content not rendered")
			}

			// Tool Undo button triggers OnUndo without toggling tool card expansion.
			if err := tt.Click("Undo"); err != nil {
				t.Fatalf("click tool undo: %v", err)
			}
			tt.Frame()
			if undoHits != 1 {
				t.Fatalf("expected undoHits=1, got %d", undoHits)
			}
			if toolOpen {
				t.Fatal("clicking Undo must not expand tool card")
			}

			// Tool card expands and exposes Copy buttons & diff/input/output.
			if err := tt.Click("Update config loader"); err != nil {
				t.Fatalf("click tool header: %v", err)
			}
			tt.Frame()
			if !toolOpen || len(toolToggles) != 1 || !toolToggles[0] {
				t.Fatalf("expected tool card expanded, toolOpen=%v toggles=%v", toolOpen, toolToggles)
			}
			if _, ok := tt.Find("Patched 1 file"); !ok {
				t.Fatal("expanded tool output not rendered")
			}
			if err := tt.Click("Copy"); err != nil {
				t.Fatalf("click copy inside tool card: %v", err)
			}
			tt.Frame()
			if len(copied) == 0 {
				t.Fatal("expected OnCopy callback to fire")
			}

			// Approval card 1-click actions.
			for _, tc := range []struct {
				label string
				hits  *int
			}{
				{"Allow Once", &allowOnceHits},
				{"Allow Session", &allowSessionHits},
				{"Deny", &denyHits},
			} {
				if err := tt.Click(tc.label); err != nil {
					t.Fatalf("click approval %q: %v", tc.label, err)
				}
				tt.Frame()
				if *tc.hits != 1 {
					t.Fatalf("approval %q hits=%d want 1", tc.label, *tc.hits)
				}
			}

			// Schedule proposal 1-click actions.
			for _, tc := range []struct {
				label string
				hits  *int
			}{
				{"Confirm", &schedConfirmHits},
				{"Edit", &schedEditHits},
				{"Dismiss", &schedDismissHits},
			} {
				if err := tt.Click(tc.label); err != nil {
					t.Fatalf("click schedule %q: %v", tc.label, err)
				}
				tt.Frame()
				if *tc.hits != 1 {
					t.Fatalf("schedule %q hits=%d want 1", tc.label, *tc.hits)
				}
			}

			if reads := tt.Untracked(); len(reads) > 0 {
				t.Fatalf("unexpected untracked reactive reads after interactions: %v", reads)
			}
		})
	}
}

func TestHarnessToolStatusesConfirmedScheduleAndDiffTruncation(t *testing.T) {
	ui.TakeTurn(t)
	p := PaletteFor(false)

	var longDiffLines []string
	longDiffLines = append(longDiffLines, "--- a/big.txt", "+++ b/big.txt", "@@ -1,1 +1,180 @@")
	for i := 0; i < 180; i++ {
		longDiffLines = append(longDiffLines, fmt.Sprintf("+line %d", i))
	}
	longDiff := strings.Join(longDiffLines, "\n")
	copiedFull := ""

	mounted := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Show(mounted.Get, func() {
			sv := ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill))
			sv.Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(10), style.Gap(8)).Children(func() {
					for i, st := range []HarnessToolStatus{
						HarnessToolRunning,
						HarnessToolWaiting,
						HarnessToolDone,
						HarnessToolError,
						HarnessToolDenied,
					} {
						RenderHarnessToolCard(p, HarnessToolProps{
							Key:          fmt.Sprintf("st-%d", i),
							Status:       st,
							KindLabel:    strings.ToUpper(string(st)),
							ToolName:     "tool_" + string(st),
							Summary:      "Summary " + string(st),
							StatusLabel:  string(st),
							DurationText: "12ms",
						})
					}
					RenderHarnessScheduleProposalCard(p, HarnessScheduleProposalProps{
						Key:          "confirmed",
						Title:        "Weekly Cleanup",
						Summary:      "Clean temporary build cache.",
						ScheduleText: "Sun 03:00",
						ConfirmLabel: "Confirm",
						DismissLabel: "Dismiss",
						Confirmed:    true,
						ConfirmedTag: "Scheduled",
					})
					RenderHarnessInlineDiff(p, "empty", "   ", "Copy", func(string) {})
					RenderHarnessInlineDiff(p, "long", longDiff, "Copy Diff", func(s string) { copiedFull = s })
				})
			})
		})
	}, 900, 900)
	defer func() {
		mounted.Set(false)
		tt.Close()
	}()

	tt.Frame()
	if _, ok := tt.Find("Scheduled"); !ok {
		t.Fatal("confirmed schedule tag not rendered")
	}
	if _, ok := tt.Find("Confirm"); ok {
		t.Fatal("confirmed schedule should hide Confirm button")
	}
	if _, ok := tt.Find("... +23"); !ok {
		t.Fatal("expected inline diff truncation marker for 183-line diff (>160)")
	}
	if err := tt.Click("Copy Diff"); err != nil {
		t.Fatalf("click Copy Diff: %v", err)
	}
	tt.Frame()
	if copiedFull != longDiff {
		t.Fatalf("expected Copy Diff to copy full untruncated diff (got %d bytes, want %d)", len(copiedFull), len(longDiff))
	}
	if reads := tt.Untracked(); len(reads) > 0 {
		t.Fatalf("unexpected untracked reactive reads: %v", reads)
	}
}
