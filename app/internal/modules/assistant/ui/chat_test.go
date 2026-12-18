package ui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/assistant"
	"github.com/egoist/mygo/ui"
)

func TestHarnessChatSendFollowUpControlsAndHistory(t *testing.T) {
	dir := t.TempDir()
	question := "帮我安排周五的客户会议"
	renamed := "客户例会"

	sources := defaultMockSources()
	sources = append(sources, assistant.Source{
		ID:     "direct-claude",
		Label:  "Anthropic · claude-sonnet-4-6",
		Target: "https://api.anthropic.com",
		Stream: sources[0].Stream,
		Generate: func(ctx context.Context, sys, user string) (assistant.Answer, error) {
			return assistant.Answer{Text: "Claude review completed.", Tokens: 21}, nil
		},
	})

	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), sources, func(test uiTest) {
		m, h, tt, pump, click := test.m, test.h, test.tt, test.pump, test.click
		if m.hideHistory {
			t.Fatal("must open with history rail visible")
		}
		if m.permMode != assistant.PermAuto {
			t.Fatalf("expected default permission mode PermAuto (YOLO), got %q", m.permMode)
		}

		// Verify empty state has NO redundant top action bar.
		if _, ok := tt.Find(tr("chat_actions")); ok {
			t.Fatal("empty state must NOT render active-conversation top bar actions")
		}

		// Quick-start chip fills composer cleanly without navigating away.
		click(tr("quick_weekly"))
		if m.chatDraft.Instruction != tr("prompt_weekly_report") {
			t.Fatalf("quick-start chip did not populate composer: %q", m.chatDraft.Instruction)
		}
		m.chatDraft.Instruction = ""
		m.composerRev.Bump()
		tt.Frame()

		// 1. Plain first message sends immediately with ZERO consent modal.
		click(tr("chat_ask"))
		tt.Type(question)
		tt.Key(0, ui.KeyEnter)
		if h.question != nil {
			t.Fatalf("plain first message must NOT open a consent modal: %+v", h.question)
		}
		pump(func() bool { return !m.sending && m.currentChat().Last().Reply.Phase == assistant.Done })
		first := m.threadID
		if !strings.Contains(m.currentChat().Last().Reply.Result, "负责人") {
			t.Fatalf("unexpected first reply: %q", m.currentChat().Last().Reply.Result)
		}

		// Verify left-aligned User Prompt block inside the centered 820px reading column (NOT right-aligned bubble!).
		if meRect, ok := tt.Find(tr("chat_me")); !ok || meRect.X > 440 {
			t.Fatalf("user prompt block must be left-aligned in the reading column, got found=%v rect=%+v", ok, meRect)
		}

		// 2. Follow-up message sends directly with prior context and ZERO modal.
		click(tr("chat_follow"))
		tt.Type("请再简短一点")
		click(tr("chat_send"))
		if h.question != nil {
			t.Fatal("follow-up must NOT open a consent modal")
		}
		pump(func() bool {
			return len(m.currentChat().Turns) == 2 && m.currentChat().Last().Reply.Phase == assistant.Done
		})
		if !strings.Contains(m.currentChat().Last().Reply.Result, "安排在周五") {
			t.Fatalf("second response lacks prior context: %q", m.currentChat().Last().Reply.Result)
		}

		// Verify History Rail displays concise model name + turn count (t_assistant_ctx_turns)!
		turnsTag := i18n.Tf("t_assistant_ctx_turns", i18n.Args{"count": 2})
		railHasModelAndTurns := false
		for _, txt := range tt.Texts() {
			if strings.Contains(txt, "gpt-5.4") && strings.Contains(txt, turnsTag) {
				railHasModelAndTurns = true
				break
			}
		}
		if !railHasModelAndTurns {
			t.Fatalf("history rail row must show model name and %q, got texts=%v", turnsTag, tt.Texts())
		}

		// Verify Context Meter Pill in slim header + popover breakdown + 1-click /compact!
		var ctxPillLabel string
		for _, txt := range tt.Texts() {
			if strings.HasPrefix(txt, turnsTag+" · ") && strings.HasSuffix(txt, "%") {
				ctxPillLabel = txt
				break
			}
		}
		if ctxPillLabel == "" {
			t.Fatalf("context meter pill missing from active header, got texts=%v", tt.Texts())
		}
		click(ctxPillLabel)
		click(tr("ctx_compact"))
		pump(func() bool { return !m.compacting && m.currentChat().CompactedUntil > 0 })
		if !tt.HasExactText(tr("ctx_compacted_badge")) {
			t.Fatalf("expected compacted badge %q after 1-click compact, got texts=%v", tr("ctx_compacted_badge"), tt.Texts())
		}

		// 3. Test Composer bottom Popover menus: Permission / Reasoning / Model / WorkDir.
		click(tr("perm_menu"))
		click(tr("perm_safe"))
		if m.permMode != assistant.PermSafe {
			t.Fatalf("expected PermSafe, got %q", m.permMode)
		}
		click(tr("perm_menu"))
		click(tr("perm_write"))
		if m.permMode != assistant.PermWriteConfirm {
			t.Fatalf("expected PermWriteConfirm, got %q", m.permMode)
		}
		click(tr("perm_menu"))
		click(permissionLabel(assistant.PermAuto))
		if m.permMode != assistant.PermAuto {
			t.Fatalf("expected PermAuto, got %q", m.permMode)
		}

		click(tr("reason_menu"))
		click(tr("reason_high"))
		if m.reasoning != assistant.ReasoningHigh {
			t.Fatalf("expected ReasoningHigh, got %q", m.reasoning)
		}

		click(tr("model_select"))
		click("Anthropic · claude-sonnet-4-6 (api.anthropic.com)")
		if m.chatDraft.Engine != "direct-claude" {
			t.Fatalf("expected direct-claude selected, got %q", m.chatDraft.Engine)
		}

		// WorkDir set & clear via Composer WorkDir popover.
		wd := t.TempDir()
		m.setWorkDir(wd)
		tt.Frame()
		click(tr("workdir"))
		click(tr("workdir_clear"))
		if m.chatDraft.WorkDir != "" {
			t.Fatalf("expected workdir cleared, got %q", m.chatDraft.WorkDir)
		}

		// 4. Regenerate last reply cleanly (model changed from local -> direct-claude requires explicit confirm!), and test Edit & Resend.
		prevLastID := m.currentChat().Last().Reply.ID
		click(tr("regenerate"))
		if h.question == nil || h.question.Title != tr("model_switch_title") {
			t.Fatalf("switching model before regenerate must prompt model-switch confirmation, got %+v", h.question)
		}
		h.question.OnConfirm()
		h.question = nil
		pump(func() bool {
			cur := m.currentChat().Last().Reply
			return cur.ID != prevLastID && cur.Phase == assistant.Done
		})
		regenID := m.currentChat().Last().Reply.ID
		click(tr("edit_resend"))
		if m.editingTurnID == "" {
			t.Fatal("edit_resend did not activate editing mode")
		}
		click(tr("chat_follow"))
		tt.Key(ui.Ctrl, ui.KeyA)
		tt.Type("请再简短一点并标明负责人")
		click(tr("chat_send"))
		pump(func() bool {
			cur := m.currentChat().Last().Reply
			return cur.ID != regenID && cur.Phase == assistant.Done && len(m.currentChat().Turns) == 1
		})
		// Add a follow-up so the restored thread has 2 turns.
		click(tr("chat_follow"))
		tt.Type("请再简短一点")
		click(tr("chat_send"))
		pump(func() bool {
			return len(m.currentChat().Turns) == 2 && m.currentChat().Last().Reply.Phase == assistant.Done
		})

		// 5. Rename & Pin via TopBar More PopoverMenuButton.
		click(tr("chat_actions"))
		click(tr("chat_rename"))
		click(tr("chat_title"))
		tt.Key(ui.Ctrl, ui.KeyA)
		tt.Type(renamed)
		click(tr("save"))
		pump(func() bool { return m.currentChat().Title == renamed && !m.renaming })

		click(tr("chat_actions"))
		click(tr("chat_pin"))
		pump(func() bool { return m.currentChat().Pinned })

		// 6. Collapse & Expand History Rail.
		click(tr("chat_hide"))
		if !m.hideHistory {
			t.Fatal("history rail did not collapse")
		}
		click(tr("chat_show"))
		if m.hideHistory {
			t.Fatal("history rail did not expand")
		}

		// 7. New Chat + Shift+Enter newline without sending.
		click(tr("chat_new"))
		if m.threadID != "" || len(m.chatData.Threads) != 1 {
			t.Fatal("new chat replaced old thread")
		}
		click(tr("chat_ask"))
		tt.Type("下一次会议")
		tt.Key(ui.Shift, ui.KeyEnter)
		tt.Type("请提供议程")
		if !strings.Contains(m.chatDraft.Instruction, "\n") || h.question != nil {
			t.Fatalf("Shift+Enter should insert newline without sending: %q", m.chatDraft.Instruction)
		}
		click(tr("chat_send"))
		pump(func() bool {
			return len(m.chatData.Threads) == 2 && m.threadID != first && m.currentChat().Last().Reply.Phase == assistant.Done
		})
		if m.chatData.Threads[0].ID != first {
			t.Fatal("pinned conversation did not stay at top")
		}

		// 8. Async debounced search & restore thread.
		click(tr("chat_search"))
		tt.Type("负责人")
		pump(func() bool { return len(m.matched) == 1 && m.matched[0].ID == first })
		click(renamed)
		if m.threadID != first || len(m.currentChat().Turns) != 2 {
			t.Fatal("history selection not restored")
		}

		// 9. Promote reply directly into Schedule Drawer -> Save -> Pause -> Resume.
		click(tr("chat_use"))
		if !m.schedDrawerOpen || m.schedEditMode != "promote" {
			t.Fatalf("promote should open schedule drawer in promote mode, got open=%v mode=%q", m.schedDrawerOpen, m.schedEditMode)
		}
		click(tr("save"))
		pump(func() bool {
			return len(m.state.Tasks) == 1 && m.state.Tasks[0].Schedule.Valid() && m.schedEditMode == ""
		})
		click(tr("drawer_close"))
		if m.schedDrawerOpen {
			t.Fatal("schedule drawer did not close")
		}

		// 10. Delete thread (requires Danger confirmation) while preserving detached task.
		click(tr("chat_actions"))
		click(tr("chat_delete"))
		if h.question == nil || !h.question.Danger {
			t.Fatal("delete chat must require danger confirmation")
		}
		h.question.OnConfirm()
		h.question = nil
		pump(func() bool { return len(m.chatData.Threads) == 1 && m.threadID == "" })
		if len(m.state.Tasks) != 1 {
			t.Fatal("detached scheduled task disappeared after deleting chat")
		}
		tt.Advance(200 * time.Millisecond)
	})
}

func TestHarnessThinkingToolsApprovalUndoAndScheduleProposal(t *testing.T) {
	dir := t.TempDir()
	workDir := t.TempDir()
	targetFile := filepath.Join(workDir, "hello.txt")
	if err := os.WriteFile(targetFile, []byte("original line\n"), 0600); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	sources := []assistant.Source{{
		ID:     "harness-mock",
		Label:  "AgentDeck · claude-sonnet-4-6",
		Target: "http://127.0.0.1:18080",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := calls.Add(1)
			switch n {
			case 1:
				if cb.OnThinkingDelta != nil {
					cb.OnThinkingDelta("Step 1: read hello.txt and prepare an edit_file patch.")
				}
				return inference.TurnResponse{
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 320, OutputTokens: 90},
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockThinking, Thinking: "Step 1: read hello.txt and prepare an edit_file patch."},
						{Kind: ir.BlockToolUse, ToolCallID: "t_read", ToolName: "read_file", ToolInput: map[string]any{"path": "hello.txt"}},
						{Kind: ir.BlockToolUse, ToolCallID: "t_edit", ToolName: "edit_file", ToolInput: map[string]any{"path": "hello.txt", "target": "original line", "replacement": "updated by harness"}},
					},
				}, nil
			case 2:
				return inference.TurnResponse{
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 420, OutputTokens: 80},
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "t_sched", ToolName: "propose_schedule", ToolInput: map[string]any{
							"title":       "每日巡检",
							"instruction": "检查 hello.txt 内容变化并总结",
							"repeat":      "daily",
							"hour":        9,
							"minute":      30,
						}},
					},
				}, nil
			case 3:
				ans := "已更新 `hello.txt` 并生成了定时巡检建议。\n\n```sh\ncat hello.txt\n```"
				if cb.OnTextDelta != nil {
					cb.OnTextDelta(ans)
				}
				return inference.TurnResponse{
					StopReason: "end_turn",
					Usage:      ir.Usage{InputTokens: 510, OutputTokens: 110},
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: ans}},
				}, nil
			case 4:
				// Second turn tests Deny path.
				return inference.TurnResponse{
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 200, OutputTokens: 60},
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "t_deny", ToolName: "write_file", ToolInput: map[string]any{"path": "denied.txt", "content": "nope"}},
					},
				}, nil
			default:
				ans := "好的，已取消写入 `denied.txt`。"
				if cb.OnTextDelta != nil {
					cb.OnTextDelta(ans)
				}
				return inference.TurnResponse{
					StopReason: "end_turn",
					Usage:      ir.Usage{InputTokens: 240, OutputTokens: 50},
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: ans}},
				}, nil
			}
		},
		Generate: func(ctx context.Context, sys, user string) (assistant.Answer, error) {
			return assistant.Answer{Text: "Daily check ok.", Tokens: 12}, nil
		},
	}}

	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), sources, func(test uiTest) {
		m, h, tt, pump, click := test.m, test.h, test.tt, test.pump, test.click
		if m.permMode != assistant.PermAuto {
			t.Fatalf("expected default PermAuto (YOLO), got %q", m.permMode)
		}
		m.setWorkDir(workDir)
		// Switch explicitly to PermSafe via top Context Strip popover to verify inline Approval Card.
		click(tr("perm_menu"))
		click(tr("perm_safe"))
		if m.permMode != assistant.PermSafe {
			t.Fatalf("expected PermSafe after selection, got %q", m.permMode)
		}
		tt.Frame()

		// 1. Send turn -> pauses for inline approval on edit_file (ZERO modal!).
		click(tr("chat_ask"))
		tt.Type("把 hello.txt 改成新内容并设一个每日巡检")
		tt.Key(0, ui.KeyEnter)
		if h.question != nil {
			t.Fatal("Harness send must NOT open modal")
		}

		pump(func() bool {
			lv, ok := m.liveTurns[m.threadID]
			return ok && lv.WaitingApproval && lv.Thinking != ""
		})
		if active, reason := m.AwakeActivityReason(); !active || reason != "t_assistant_name" {
			t.Fatalf("expected AwakeActivityReason active=true reason=t_assistant_name while running, got %v %q", active, reason)
		}

		// 2. Click 1-click inline AllowOnce -> edit_file runs -> propose_schedule -> final Markdown.
		click(tr("approval_allow_once"))
		pump(func() bool {
			return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done
		})

		data, err := os.ReadFile(targetFile)
		if err != nil || !strings.Contains(string(data), "updated by harness") {
			t.Fatalf("expected file updated by harness, got %q err=%v", string(data), err)
		}

		// 3. Click 1-click Confirm on Inline Schedule Proposal Card -> appears in Schedule Drawer!
		click(tr("schedule_confirm"))
		pump(func() bool { return len(m.state.Tasks) == 1 })
		if !m.state.Tasks[0].Schedule.Valid() || m.state.Tasks[0].Schedule.Repeat != "daily" {
			t.Fatalf("confirmed schedule missing or invalid: %+v", m.state.Tasks[0].Schedule)
		}

		// 4. Click 1-click Undo on the edit_file tool card -> file reverts atomically!
		click(tr("tool_undo"))
		pump(func() bool {
			for _, st := range m.currentChat().Last().Reply.Steps {
				if st.ToolName == "edit_file" && st.Undone {
					return true
				}
			}
			return false
		})
		reverted, err := os.ReadFile(targetFile)
		if err != nil || string(reverted) != "original line\n" {
			t.Fatalf("undo did not restore original file: got %q err=%v", string(reverted), err)
		}

		// 5. Switch Left Rail to Schedules tab -> Pause -> Resume confirmed task -> switch back to Chat tab.
		click(tr("drawer_schedules"))
		if m.railTab != 1 {
			t.Fatalf("expected schedules rail tab active (1), got %d", m.railTab)
		}
		click(tr("pause"))
		pump(func() bool { return m.state.Tasks[0].Paused })
		click(tr("resume"))
		pump(func() bool { return !m.state.Tasks[0].Paused })
		click(tr("chat"))
		if m.railTab != 0 {
			t.Fatalf("expected chat rail tab active (0), got %d", m.railTab)
		}

		// 6. Test inline Deny on follow-up turn.
		click(tr("chat_follow"))
		tt.Type("创建 denied.txt")
		click(tr("chat_send"))
		pump(func() bool {
			lv, ok := m.liveTurns[m.threadID]
			return ok && lv.WaitingApproval
		})
		click(tr("approval_deny"))
		pump(func() bool {
			return len(m.currentChat().Turns) == 2 && m.currentChat().Last().Reply.Phase == assistant.Done
		})
		if _, statErr := os.Stat(filepath.Join(workDir, "denied.txt")); !os.IsNotExist(statErr) {
			t.Fatalf("denied write_file must not create file, statErr=%v", statErr)
		}
	})
}

func TestHarnessSettingsDrawerToolsAndPersistence(t *testing.T) {
	dir := t.TempDir()
	workDir := t.TempDir()

	var (
		capturedSys   string
		capturedTools []string
	)
	sources := []assistant.Source{{
		ID:     "settings-mock",
		Label:  "AgentDeck · claude-sonnet-4-6",
		Target: "http://127.0.0.1:18080",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			capturedSys = req.System
			capturedTools = capturedTools[:0]
			for _, td := range req.Tools {
				capturedTools = append(capturedTools, td.Name)
			}
			ans := "已按自定义设置与工具配置完成响应。"
			if cb.OnTextDelta != nil {
				cb.OnTextDelta(ans)
			}
			return inference.TurnResponse{
				StopReason: "end_turn",
				Usage:      ir.Usage{InputTokens: 180, OutputTokens: 45},
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: ans}},
			}, nil
		},
	}}

	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), sources, func(test uiTest) {
		m, h, tt, pump, click := test.m, test.h, test.tt, test.pump, test.click
		m.setWorkDir(workDir)
		tt.Frame()

		// 1. Open Settings & Tools Drawer (Order 33) from Left Rail footer & verify max-power defaults!
		click(tr("cfg_btn"))
		if !m.settingsDrawerOpen {
			t.Fatal("settings drawer did not open")
		}
		if m.settings.PermissionMode != assistant.PermAuto ||
			m.settings.MaxSteps != assistant.MaxStepsUnlimited ||
			m.settings.ContextTurns != assistant.ContextTurnsUnlimited ||
			!m.settings.CLIDelegateEnabled() ||
			!m.settings.AutoCompactEnabled() ||
			!m.settings.ProjectRulesEnabled() ||
			!m.settings.MemoryEnabled() ||
			!m.settings.MCPBridgeEnabled() ||
			!m.settings.HooksEnabled() {
			t.Fatalf("unexpected default max-power settings: %+v", m.settings)
		}

		// 2. Toggle Auto-Compact & Project Rules & built-in tool group "web" off.
		click(tr("dsh_auto_compact_off"))
		if m.settings.AutoCompactEnabled() {
			t.Fatal("expected AutoCompact disabled after clicking manual-only")
		}
		click(tr("dsh_project_rules"))
		if m.settings.ProjectRulesEnabled() {
			t.Fatal("expected ProjectRules disabled after toggle")
		}

		// 3. Switch SendKey to Ctrl+Enter, MaxSteps to 32, ContextTurns to 24, Thinking to Expanded.
		click(tr("cfg_send_ctrl_enter"))
		if m.settings.SendKey != assistant.SendKeyCtrlEnter {
			t.Fatalf("expected SendKeyCtrlEnter, got %q", m.settings.SendKey)
		}
		click("32")
		if m.settings.MaxSteps != 32 {
			t.Fatalf("expected MaxSteps 32, got %d", m.settings.MaxSteps)
		}
		click("24")
		if m.settings.ContextTurns != 24 {
			t.Fatalf("expected ContextTurns 24, got %d", m.settings.ContextTurns)
		}
		click(tr("cfg_thinking_expanded"))
		if !m.settings.ExpandThinking {
			t.Fatal("expected ExpandThinking true")
		}

		if m.settingsScroll != nil {
			m.settingsScroll.ScrollTo(0, 10000)
			tt.Frame()
		}
		click(tr("cfg_tool_web"))
		if m.settings.IsToolGroupEnabled("web") {
			t.Fatal("expected web built-in tool group disabled")
		}

		// 4. Add a Custom Command Tool ("git_quick") via the inline Add Tool form.
		click(tr("cfg_custom_add"))
		if !m.cfgAddingTool {
			t.Fatal("add custom tool form did not open")
		}
		if m.settingsScroll != nil {
			m.settingsScroll.ScrollTo(0, 10000)
			tt.Frame()
		}
		click(tr("cfg_custom_name"))
		tt.Type("git_quick")
		click(tr("cfg_custom_desc"))
		tt.Type("Check concise git status")
		click(tr("cfg_custom_cmd"))
		tt.Type("git status --short")
		click(tr("cfg_custom_params"))
		tt.Type("path")
		click(tr("save"))
		if m.cfgAddingTool || m.cfgToolErr != "" || len(m.settings.CustomTools) != 1 {
			t.Fatalf("custom tool did not save cleanly: adding=%v err=%q tools=%+v", m.cfgAddingTool, m.cfgToolErr, m.settings.CustomTools)
		}
		if m.settings.CustomTools[0].Name != "git_quick" {
			t.Fatalf("unexpected custom tool name: %+v", m.settings.CustomTools[0])
		}

		// 5. Type custom system prompt, close drawer via Escape (flushes debounced save).
		if m.settingsScroll != nil {
			m.settingsScroll.ScrollTo(0, 10000)
			tt.Frame()
		}
		click(tr("cfg_system_placeholder"))
		tt.Type("CUSTOM_PROMPT_SENTINEL_V4")
		tt.Frame()
		if !h.Overlays().HandleEscape() || m.settingsDrawerOpen {
			t.Fatal("Escape did not close settings drawer")
		}
		pump(func() bool { return m.settingsSaved })

		// 6. Verify settings.json persisted on disk with every modified field.
		diskCfg, err := assistant.LoadSettings(dir)
		if err != nil {
			t.Fatalf("LoadSettings failed: %v", err)
		}
		if diskCfg.SendKey != assistant.SendKeyCtrlEnter ||
			diskCfg.MaxSteps != 32 ||
			diskCfg.ContextTurns != 24 ||
			!diskCfg.ExpandThinking ||
			diskCfg.AutoCompactEnabled() ||
			diskCfg.ProjectRulesEnabled() ||
			diskCfg.IsToolGroupEnabled("web") ||
			!strings.Contains(diskCfg.SystemPrompt, "CUSTOM_PROMPT_SENTINEL_V4") ||
			len(diskCfg.CustomTools) != 1 ||
			diskCfg.CustomTools[0].Name != "git_quick" {
			t.Fatalf("persisted settings mismatch: %+v", diskCfg)
		}

		// 7. Verify SendKeyCtrlEnter behavior in Composer: Enter adds newline; Ctrl+Enter sends!
		click(tr("chat_ask"))
		tt.Type("第一行内容")
		tt.Key(0, ui.KeyEnter)
		tt.Type("第二行内容")
		if m.threadID != "" || !strings.Contains(m.chatDraft.Instruction, "\n") {
			t.Fatalf("in SendKeyCtrlEnter mode, plain Enter must insert newline without sending: thread=%q draft=%q", m.threadID, m.chatDraft.Instruction)
		}
		tt.Key(ui.Ctrl, ui.KeyEnter)
		pump(func() bool {
			return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done
		})

		// 8. Verify live Request & RunTurn received all configured settings & tools!
		sentReq := m.currentChat().Last().Request
		if sentReq.MaxSteps != 32 || sentReq.ContextTurns != 24 || !sentReq.DisableAutoCompact || !sentReq.DisableProjectRules || !strings.Contains(sentReq.SystemPrompt, "CUSTOM_PROMPT_SENTINEL_V4") {
			t.Fatalf("sent Request missing settings: %+v", sentReq)
		}
		if len(sentReq.DisabledToolGroups) != 1 || sentReq.DisabledToolGroups[0] != "web" {
			t.Fatalf("sent Request missing DisabledToolGroups=[web]: %+v", sentReq.DisabledToolGroups)
		}
		if len(sentReq.CustomTools) != 1 || sentReq.CustomTools[0].Name != "git_quick" {
			t.Fatalf("sent Request missing CustomTools=[git_quick]: %+v", sentReq.CustomTools)
		}
		if !strings.Contains(capturedSys, "CUSTOM_PROMPT_SENTINEL_V4") {
			t.Fatalf("RunTurn system prompt missing custom prompt: %q", capturedSys)
		}
		hasGitQuick := false
		for _, tn := range capturedTools {
			if tn == "fetch_web" || tn == "submit_web_form" {
				t.Fatalf("disabled web tool %q must NOT be exposed to RunTurn: %v", tn, capturedTools)
			}
			if tn == "git_quick" {
				hasGitQuick = true
			}
		}
		if !hasGitQuick {
			t.Fatalf("custom tool git_quick was not exposed to RunTurn: %v", capturedTools)
		}
	})
}

func TestHarnessSlashCommandsSkillsMentionsAndBtw(t *testing.T) {
	dir := t.TempDir()
	workDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workDir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "src", "engine.go"), []byte("package src\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var capturedSys string
	sources := []assistant.Source{{
		ID:     "slash-mock",
		Label:  "AgentDeck · claude-sonnet-4-6",
		Target: "http://127.0.0.1:18080",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if strings.Contains(req.System, "side question") {
				return inference.TurnResponse{
					StopReason: "end_turn",
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Side answer: go1.25 is active."}},
				}, nil
			}
			capturedSys = req.System
			ans := "Skill-assisted response ready."
			if cb.OnTextDelta != nil {
				cb.OnTextDelta(ans)
			}
			return inference.TurnResponse{
				StopReason: "end_turn",
				Usage:      ir.Usage{InputTokens: 210, OutputTokens: 48},
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: ans}},
			}, nil
		},
		Generate: func(ctx context.Context, sys, user string) (assistant.Answer, error) {
			return assistant.Answer{Text: "Compacted summary.", Tokens: 32}, nil
		},
	}}

	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), sources, func(test uiTest) {
		m, h, tt, pump, click := test.m, test.h, test.tt, test.pump, test.click
		m.rt.SetSkillProvider(func() []assistant.SkillRef {
			return []assistant.SkillRef{{
				Slug:        "demo_skill",
				Name:        "Demo Skill",
				Description: "Apply strict Go performance audit checklist",
				Source:      "global",
				Content:     "SKILL_SENTINEL_CONTENT_V5: Always check zero allocations.",
			}}
		})
		m.setWorkDir(workDir)
		pump(func() bool { return m.skillsLoaded && len(m.cachedSkills) == 1 })

		// 1. Typing "/" opens Slash Command + Skills floating palette!
		click(tr("chat_ask"))
		tt.Type("/")
		tt.Frame()
		if !tt.HasExactText(tr("slash_builtin")) || !tt.HasExactText(tr("slash_skills")) || !tt.HasExactText("/demo_skill") {
			t.Fatalf("slash palette missing builtin/skills sections: texts=%v", tt.Texts())
		}

		// Keyboard navigation: Down -> Up -> Escape dismisses cleanly!
		tt.Key(0, ui.KeyDown)
		tt.Frame()
		if m.slashSelIdx != 1 {
			t.Fatalf("expected slashSelIdx=1 after KeyDown, got %d", m.slashSelIdx)
		}
		tt.Key(0, ui.KeyUp)
		tt.Frame()
		if m.slashSelIdx != 0 {
			t.Fatalf("expected slashSelIdx=0 after KeyUp, got %d", m.slashSelIdx)
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if !m.slashDismissed || tt.HasExactText(tr("slash_hint")) {
			t.Fatalf("Escape did not dismiss slash palette: dismissed=%v", m.slashDismissed)
		}

		// 2. Tab autocompletes "/co" -> "/compact "
		tt.Key(ui.Ctrl, ui.KeyA)
		tt.Type("/co")
		tt.Frame()
		tt.Key(0, ui.KeyTab)
		tt.Frame()
		if m.chatDraft.Instruction != "/compact " {
			t.Fatalf("expected Tab autocomplete '/compact ', got %q", m.chatDraft.Instruction)
		}

		// 3. Execute /safe -> /yolo -> /plan -> /settings via Enter!
		tt.Key(ui.Ctrl, ui.KeyA)
		tt.Type("/safe")
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if m.permMode != assistant.PermSafe {
			t.Fatalf("expected PermSafe after /safe, got %q", m.permMode)
		}

		tt.Type("/yolo")
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if m.permMode != assistant.PermAuto {
			t.Fatalf("expected PermAuto after /yolo, got %q", m.permMode)
		}

		tt.Type("/plan")
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if !m.planMode || !tt.HasExactText(tr("dsh_plan_active")) {
			t.Fatalf("expected planMode active after /plan, got planMode=%v", m.planMode)
		}
		tt.Type("/plan")
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if m.planMode {
			t.Fatal("expected second /plan to toggle planMode off")
		}

		tt.Type("/settings")
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if !m.settingsDrawerOpen {
			t.Fatal("/settings did not open settings drawer")
		}
		h.Overlays().HandleEscape()
		tt.Frame()

		// 4. Select installed skill "/demo_skill" -> purple chip appears -> send with @engine.go mention!
		click(tr("chat_ask"))
		tt.Type("/demo")
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if m.activeSkill == nil || m.activeSkill.Slug != "demo_skill" {
			t.Fatalf("expected activeSkill=demo_skill, got %+v", m.activeSkill)
		}

		// Trigger @ file mention autocomplete and select src/engine.go!
		tt.Type("check @engine")
		pump(func() bool { return len(m.cachedGlobFiles) > 0 })
		tt.Frame()
		if !tt.HasExactText("src/engine.go") {
			t.Fatalf("expected @ mention popup to suggest src/engine.go, texts=%v", tt.Texts())
		}
		tt.Key(0, ui.KeyTab)
		tt.Frame()
		if !strings.Contains(m.chatDraft.Instruction, "@src/engine.go ") || len(m.chatDraft.Paths) != 1 {
			t.Fatalf("expected @ mention Tab to insert path and attach file, draft=%q paths=%v", m.chatDraft.Instruction, m.chatDraft.Paths)
		}
		tt.Key(0, ui.KeyEnter)
		pump(func() bool { return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done })

		sent := m.currentChat().Last().Request
		if sent.SkillSlug != "demo_skill" || !strings.Contains(capturedSys, "SKILL_SENTINEL_CONTENT_V5") {
			t.Fatalf("expected skill attached & injected into prompt: slug=%q sys=%q", sent.SkillSlug, capturedSys)
		}

		// 5. Execute /compact via slash command!
		click(tr("chat_follow"))
		tt.Type("/compact")
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		pump(func() bool { return !m.compacting && m.currentChat().CompactedUntil > 0 })

		// 6. Execute /btw quick side question without polluting conversation turns!
		turnsBefore := len(m.currentChat().Turns)
		click(tr("chat_follow"))
		tt.Type("/btw which Go version is active?")
		tt.Key(0, ui.KeyEnter)
		pump(func() bool { return m.btwOpen && !m.btwLoading && strings.Contains(m.btwAnswer, "go1.25") })
		if len(m.currentChat().Turns) != turnsBefore {
			t.Fatalf("/btw must not mutate chat turns: before=%d after=%d", turnsBefore, len(m.currentChat().Turns))
		}
		if !tt.HasExactText(tr("dsh_btw_title")) {
			t.Fatalf("expected /btw card title %q visible", tr("dsh_btw_title"))
		}
	})
}

func TestHarnessDSHPlanTodoQuestionTeamForkRewindSteer(t *testing.T) {
	dir := t.TempDir()
	workDir := t.TempDir()
	targetFile := filepath.Join(workDir, "app.txt")
	if err := os.WriteFile(targetFile, []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	steerGate := make(chan struct{})
	steerStarted := make(chan struct{}, 1)
	var sawSteer atomic.Bool
	var followUpRan atomic.Bool

	sources := []assistant.Source{{
		ID:     "dsh-full-mock",
		Label:  "AgentDeck · claude-sonnet-4-6",
		Target: "http://127.0.0.1:18080",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := calls.Add(1)
			switch n {
			case 1:
				// Create live Todo list + Team DAG tasks + AskUser clarifying question!
				return inference.TurnResponse{
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 400, OutputTokens: 120},
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "td1", ToolName: "todo_write", ToolInput: map[string]any{
							"todos": []any{
								map[string]any{"id": "1", "content": "Inspect architecture", "status": "completed"},
								map[string]any{"id": "2", "content": "Confirm target mode", "status": "in_progress"},
								map[string]any{"id": "3", "content": "Apply patch to app.txt", "status": "pending"},
							},
						}},
						{Kind: ir.BlockToolUse, ToolCallID: "tm1", ToolName: "team_task_create", ToolInput: map[string]any{
							"title": "Design schema", "description": "Draft layout",
						}},
						{Kind: ir.BlockToolUse, ToolCallID: "tm2", ToolName: "team_task_create", ToolInput: map[string]any{
							"title": "Implement UI", "description": "Wire widgets", "depends_on": []any{"task_1"},
						}},
						{Kind: ir.BlockToolUse, ToolCallID: "q1", ToolName: "ask_user_question", ToolInput: map[string]any{
							"question": "Which release channel should we target?",
							"options":  []any{"Stable", "Canary"},
						}},
					},
				}, nil
			case 2:
				// Submit Plan Mode review card!
				return inference.TurnResponse{
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 520, OutputTokens: 140},
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "pl1", ToolName: "exit_plan_mode", ToolInput: map[string]any{
							"title": "Update app.txt to v2",
							"plan":  "### Steps\n1. Update `app.txt` from `v1` to `v2`.\n2. Verify file contents.",
						}},
					},
				}, nil
			case 3:
				// Execute edit_file after Plan approval!
				return inference.TurnResponse{
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 610, OutputTokens: 90},
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "ed1", ToolName: "edit_file", ToolInput: map[string]any{
							"path": "app.txt", "target": "v1", "replacement": "v2",
						}},
					},
				}, nil
			case 4:
				ans := "Plan approved and `app.txt` updated to `v2`."
				if cb.OnTextDelta != nil {
					cb.OnTextDelta(ans)
				}
				return inference.TurnResponse{
					StopReason: "end_turn",
					Usage:      ir.Usage{InputTokens: 700, OutputTokens: 80},
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: ans}},
				}, nil
			case 5:
				// Turn 2: pause while running so UI can send mid-flight Steer & queue Follow-Up!
				select {
				case steerStarted <- struct{}{}:
				default:
				}
				select {
				case <-steerGate:
				case <-ctx.Done():
					return inference.TurnResponse{}, ctx.Err()
				}
				return inference.TurnResponse{
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 300, OutputTokens: 50},
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "rd2", ToolName: "read_file", ToolInput: map[string]any{"path": "app.txt"}},
					},
				}, nil
			case 6:
				for _, msg := range req.Messages {
					for _, blk := range msg.Blocks {
						if strings.Contains(blk.Text, "STEER_FOCUS_TEST") {
							sawSteer.Store(true)
						}
					}
				}
				ans := "Mid-flight steer applied."
				if cb.OnTextDelta != nil {
					cb.OnTextDelta(ans)
				}
				return inference.TurnResponse{
					StopReason: "end_turn",
					Usage:      ir.Usage{InputTokens: 360, OutputTokens: 50},
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: ans}},
				}, nil
			default:
				followUpRan.Store(true)
				ans := "Queued follow-up executed cleanly."
				if cb.OnTextDelta != nil {
					cb.OnTextDelta(ans)
				}
				return inference.TurnResponse{
					StopReason: "end_turn",
					Usage:      ir.Usage{InputTokens: 380, OutputTokens: 60},
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: ans}},
				}, nil
			}
		},
	}}

	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), sources, func(test uiTest) {
		m, tt, pump, click := test.m, test.tt, test.pump, test.click
		m.setWorkDir(workDir)
		// Activate Plan Mode via composer toggle pill!
		click(tr("dsh_plan_mode"))
		if !m.planMode {
			t.Fatal("Plan Mode pill did not enable planMode")
		}

		// 1. Send prompt -> pauses on AskUser Question Card while showing Todo Bar & Team DAG Card!
		click(tr("chat_ask"))
		tt.Type("Plan and update app.txt")
		tt.Key(0, ui.KeyEnter)

		pump(func() bool {
			lv, ok := m.liveTurns[m.threadID]
			return ok && lv.WaitingQuestion && len(lv.Todos) == 3 && len(lv.TeamTasks) == 2
		})
		if !tt.HasExactText("Stable") || !tt.HasExactText(tr("dsh_question_title")) {
			t.Fatalf("expected AskUser question card rendered, texts=%v", tt.Texts())
		}
		// Pick option "Stable" and click Confirm!
		click("Stable")
		click(tr("dsh_question_submit"))

		// 2. Next step pauses on Plan Mode Review Card -> click Approve & Execute!
		pump(func() bool {
			lv, ok := m.liveTurns[m.threadID]
			return ok && lv.WaitingPlan
		})
		if !tt.HasExactText("Update app.txt to v2") {
			t.Fatalf("expected Plan review card visible, texts=%v", tt.Texts())
		}
		click(tr("dsh_plan_approve"))

		// Wait for full turn completion & verify app.txt updated to v2!
		pump(func() bool { return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done })
		raw, err := os.ReadFile(targetFile)
		if err != nil || strings.TrimSpace(string(raw)) != "v2" {
			t.Fatalf("expected app.txt updated to v2 after plan approval, got %q err=%v", string(raw), err)
		}

		// 3. Test mid-flight Steer & Follow-Up Queue!
		click(tr("chat_follow"))
		tt.Type("Inspect app.txt carefully")
		tt.Key(0, ui.KeyEnter)

		select {
		case <-steerStarted:
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for turn 2 to enter busy state")
		}
		pump(func() bool { return m.currentChat().Last().Reply.Phase.Busy() })

		// Send mid-flight steer via Enter while busy!
		click(tr("dsh_steer_hint"))
		tt.Type("STEER_FOCUS_TEST: prioritize performance")
		tt.Key(0, ui.KeyEnter)
		tt.Frame()

		// Queue a follow-up while still busy!
		click(tr("dsh_steer_hint"))
		tt.Type("Run final follow-up check")
		click(tr("dsh_followup_btn"))
		pump(func() bool { return m.pendingFollowUpCount(m.threadID) == 1 })

		// Release turn 2 -> steer is injected -> turn 2 finishes -> queued follow-up auto-runs as turn 3!
		close(steerGate)
		pump(func() bool {
			c := m.currentChat()
			return len(c.Turns) == 3 && c.Last().Reply.Phase == assistant.Done
		})
		if !sawSteer.Load() {
			t.Fatal("expected mid-flight steer guidance to be injected into turn 2")
		}
		if !followUpRan.Load() {
			t.Fatal("expected queued follow-up to run automatically as turn 3")
		}

		// 4. Test Fork -> creates independent branch and selects it!
		origThreadID := m.threadID
		click(tr("dsh_fork"))
		pump(func() bool { return m.threadID != origThreadID && len(m.chatData.Threads) == 2 })
		forkedID := m.threadID
		if m.currentChat().ParentID != origThreadID {
			t.Fatalf("expected forked thread ParentID=%q, got %q", origThreadID, m.currentChat().ParentID)
		}

		// 5. Switch back to original thread & test Dual Rewind (rewind to turn 1 with file restore)!
		m.selectChat(origThreadID)
		tt.Frame()
		firstTurnID := m.currentChat().Turns[0].Reply.ID
		m.rewindChat(origThreadID, firstTurnID, true)
		pump(func() bool { return m.threadID == "" && m.chatDraft.Instruction == "Plan and update app.txt" })
		reverted, err := os.ReadFile(targetFile)
		if err != nil || strings.TrimSpace(string(reverted)) != "v1" {
			t.Fatalf("expected rewind with revertFiles=true to restore app.txt to v1, got %q err=%v", string(reverted), err)
		}
		if m.chatData.ByID[forkedID].ID != forkedID {
			t.Fatal("forked branch must remain intact after rewinding parent thread")
		}
	})
}

// Regression #4 & #44: Rewind failure never shows success toast or clobbers draft; background rewind never clobbers another active chat's draft.
func TestHarnessRewindFailureAndActiveThreadGuard(t *testing.T) {
	dir := t.TempDir()
	workDir := t.TempDir()
	targetFile := filepath.Join(workDir, "rewind_target.txt")
	if err := os.WriteFile(targetFile, []byte("before\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	sources := []assistant.Source{{
		ID:     "rw-mock",
		Label:  "AgentDeck · claude-sonnet-4-6",
		Target: "http://127.0.0.1:18080",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := calls.Add(1)
			if n == 1 {
				return inference.TurnResponse{
					StopReason: "tool_use",
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "ed_rw",
						ToolName:   "edit_file",
						ToolInput:  map[string]any{"path": "rewind_target.txt", "target": "before", "replacement": "after"},
					}},
				}, nil
			}
			ans := "Done."
			if cb.OnTextDelta != nil {
				cb.OnTextDelta(ans)
			}
			return inference.TurnResponse{
				StopReason: "end_turn",
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: ans}},
			}, nil
		},
	}}

	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), sources, func(test uiTest) {
		m, h, pump := test.m, test.h, test.pump
		m.setWorkDir(workDir)

		// Thread A: modifies rewind_target.txt.
		m.sendChat(assistant.Request{Instruction: "Edit rewind_target", Engine: "rw-mock"})
		pump(func() bool { return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done })
		threadA := m.threadID
		turnA := m.currentChat().Turns[0].Reply.ID

		// External modification triggers Phase 1 ErrConflict + FailedReverts!
		if err := os.WriteFile(targetFile, []byte("externally modified\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		m.chatDraft.Instruction = "keep-my-draft"
		h.lastToast = host.ToastSpec{}

		m.rewindChat(threadA, turnA, true)
		pump(func() bool { return h.lastToast.Description != "" })

		if h.lastToast.Kind == "success" || h.lastToast.Description == tr("dsh_rewound") {
			t.Fatalf("failed rewind must NEVER show success toast, got %+v", h.lastToast)
		}
		if !strings.Contains(h.lastToast.Description, tr("rewind_partial_fail")) {
			t.Fatalf("expected rewind_partial_fail warning toast, got %+v", h.lastToast)
		}
		if m.chatDraft.Instruction != "keep-my-draft" {
			t.Fatalf("failed rewind must NOT overwrite chatDraft, got %q", m.chatDraft.Instruction)
		}
		if len(m.chatData.ByID[threadA].Turns) != 1 {
			t.Fatalf("failed rewind must preserve history, got %d turns", len(m.chatData.ByID[threadA].Turns))
		}

		// Issue #44: Create Thread B, switch to Thread B with active draft + editingTurnID, then rewind Thread A (non-active).
		m.newChat()
		m.sendChat(assistant.Request{Instruction: "Prompt on B", Engine: "rw-mock"})
		pump(func() bool {
			return m.threadID != "" && m.threadID != threadA && m.currentChat().Last().Reply.Phase == assistant.Done
		})
		threadB := m.threadID

		m.chatDraft.Instruction = "active-draft-on-B"
		m.chatDraft.Paths = []string{targetFile}
		m.editingTurnID = "editing-B"

		m.rewindChat(threadA, turnA, false)
		pump(func() bool { _, exists := m.chatData.ByID[threadA]; return !exists })

		if m.threadID != threadB {
			t.Fatalf("rewinding background threadA must not alter active threadB: got %q", m.threadID)
		}
		if m.chatDraft.Instruction != "active-draft-on-B" || len(m.chatDraft.Paths) != 1 || m.editingTurnID != "editing-B" {
			t.Fatalf("rewinding background threadA clobbered active threadB draft: instr=%q paths=%v edit=%q",
				m.chatDraft.Instruction, m.chatDraft.Paths, m.editingTurnID)
		}
	})
}

// Regression #8: regenerateChat sends current tightened settings (PermSafe + SystemPrompt) via RegenerateWith.
func TestHarnessRegenerateUsesCurrentSettingsAndPermissions(t *testing.T) {
	dir := t.TempDir()
	workDir := t.TempDir()
	filePath := filepath.Join(workDir, "regen.txt")
	if err := os.WriteFile(filePath, []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		calls          atomic.Int32
		regenSysPrompt atomic.Value
	)
	sources := []assistant.Source{{
		ID:     "regen-mock",
		Label:  "AgentDeck · claude-sonnet-4-6",
		Target: "http://127.0.0.1:18080",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := calls.Add(1)
			switch n {
			case 1:
				return inference.TurnResponse{
					StopReason: "tool_use",
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "ed1",
						ToolName:   "edit_file",
						ToolInput:  map[string]any{"path": "regen.txt", "target": "v1", "replacement": "v2"},
					}},
				}, nil
			case 2:
				return inference.TurnResponse{
					StopReason: "end_turn",
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Initial auto edit done."}},
				}, nil
			case 3:
				regenSysPrompt.Store(req.System)
				return inference.TurnResponse{
					StopReason: "tool_use",
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "ed2",
						ToolName:   "write_file",
						ToolInput:  map[string]any{"path": "regen2.txt", "content": "needs approval"},
					}},
				}, nil
			default:
				return inference.TurnResponse{
					StopReason: "end_turn",
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Regenerated under PermSafe."}},
				}, nil
			}
		},
	}}

	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), sources, func(test uiTest) {
		m, pump, click := test.m, test.pump, test.click
		m.setWorkDir(workDir)

		// Turn 1 runs under default PermAuto without approval pause.
		m.sendChat(assistant.Request{Instruction: "Update regen.txt", Engine: "regen-mock"})
		pump(func() bool { return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done })

		// Tighten permissions to PermSafe and update custom SystemPrompt before Regenerate!
		m.permMode = assistant.PermSafe
		m.settings.PermissionMode = assistant.PermSafe
		m.settings.SystemPrompt = "REGEN_TIGHTENED_PROMPT_V5"
		m.composerRev.Bump()

		m.regenerateChat()
		// Must pause for approval because PermSafe is now enforced!
		pump(func() bool {
			lv, ok := m.liveTurns[m.threadID]
			return ok && lv.WaitingApproval
		})
		click(tr("approval_deny"))
		pump(func() bool { return m.currentChat().Last().Reply.Phase == assistant.Done })

		gotSys, _ := regenSysPrompt.Load().(string)
		if !strings.Contains(gotSys, "REGEN_TIGHTENED_PROMPT_V5") {
			t.Fatalf("RegenerateWith did not apply current SystemPrompt, got: %q", gotSys)
		}
		if m.currentChat().Last().Request.PermissionMode != assistant.PermSafe {
			t.Fatalf("expected regenerated request PermSafe, got %q", m.currentChat().Last().Request.PermissionMode)
		}
	})
}

// Regression #9: non-empty conversation never silently switches to fallback model without explicit Confirm.
func TestHarnessModelSwitchRequiresExplicitConfirm(t *testing.T) {
	dir := t.TempDir()
	var modelBCalls atomic.Int32
	srcA := assistant.Source{
		ID:     "model-a",
		Label:  "ProviderA · alpha-1",
		Target: "https://a.example.org",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			return inference.TurnResponse{
				StopReason: "end_turn",
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Reply from A"}},
			}, nil
		},
	}
	srcB := assistant.Source{
		ID:     "model-b",
		Label:  "ProviderB · beta-2",
		Target: "https://b.example.org",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			modelBCalls.Add(1)
			return inference.TurnResponse{
				StopReason: "end_turn",
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Reply from B"}},
			}, nil
		},
	}

	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), []assistant.Source{srcA, srcB}, func(test uiTest) {
		m, h, pump := test.m, test.h, test.pump

		// Turn 1 on model-a.
		m.sendChat(assistant.Request{Instruction: "Hello model A", Engine: "model-a"})
		pump(func() bool { return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done })
		tid := m.threadID

		// Simulate model-a disappearing while another configured model exists in catalog.
		m.custom = inference.Model{
			ID:    "fallback-custom",
			Label: "Custom",
			Name:  "fallback-model",
			Upstream: ir.UpstreamSpec{
				Protocol: ir.ProtocolOpenAIChat,
				BaseURL:  "https://fallback.example.org/v1",
				APIKey:   "sk-test",
			},
		}
		m.catalog()
		if m.defaultModelID() == "" {
			t.Fatal("expected catalog to provide a non-empty fallback defaultModelID")
		}
		// Must NOT silently switch m.chatDraft.Engine to fallback on non-empty chat!
		if m.chatDraft.Engine != "model-a" {
			t.Fatalf("catalog() must not silently switch engine on non-empty chat, got %q", m.chatDraft.Engine)
		}

		// Now keep only srcB in active sources and verify selectChat also preserves model-a.
		m.sources = []assistant.Source{srcB}
		m.gatewaySources = []assistant.Source{srcB}
		m.customSources = nil
		m.rt.SetSources(m.sources)
		m.newChat()
		m.selectChat(tid)
		if m.chatDraft.Engine != "model-a" {
			t.Fatalf("selectChat() must not silently switch engine on non-empty chat, got %q", m.chatDraft.Engine)
		}

		// Sending with missing model-a must fail with ErrSource without touching model-b!
		h.lastToast = host.ToastSpec{}
		m.sendChat(assistant.Request{Instruction: "Follow-up", Engine: m.chatDraft.Engine})
		if modelBCalls.Load() != 0 {
			t.Fatal("missing original model must NEVER silently route history to model-b")
		}
		if h.lastToast.Description != tr("error_source") {
			t.Fatalf("expected ErrSource toast, got %+v", h.lastToast)
		}

		// User consciously selects model-b -> sendChat must open explicit Confirm before dispatching!
		m.chatDraft.Engine = "model-b"
		h.question = nil
		m.sendChat(assistant.Request{Instruction: "Follow-up on B", Engine: "model-b"})
		if h.question == nil || h.question.Title != tr("model_switch_title") {
			t.Fatalf("expected explicit model switch confirmation dialog, got %+v", h.question)
		}
		if modelBCalls.Load() != 0 {
			t.Fatal("model-b must not be called before user confirms switch")
		}

		// Confirm -> dispatches with AllowModelSwitch=true and succeeds!
		h.question.OnConfirm()
		h.question = nil
		pump(func() bool {
			return len(m.chatData.ByID[tid].Turns) == 2 && m.currentChat().Last().Reply.Phase == assistant.Done
		})
		if modelBCalls.Load() == 0 {
			t.Fatal("expected model-b called after user confirmed switch")
		}
	})
}

// Regression #10: rapid scope switch Global -> Project clears stale content and blocks cross-scope overwrite.
func TestHarnessMemoryScopeSwitchPreventsCrossOverwrite(t *testing.T) {
	dir := t.TempDir()
	workDir := t.TempDir()

	if _, err := assistant.WriteMemory(dir, workDir, assistant.MemoryGlobal, "replace", "GLOBAL_MEMORY_ONLY"); err != nil {
		t.Fatal(err)
	}
	if _, err := assistant.WriteMemory(dir, workDir, assistant.MemoryProject, "replace", "PROJECT_MEMORY_ONLY"); err != nil {
		t.Fatal(err)
	}

	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), nil, func(test uiTest) {
		m, pump := test.m, test.pump
		m.setWorkDir(workDir)

		// Load Global memory first.
		m.loadMemoryAsync(assistant.MemoryGlobal)
		pump(func() bool { return !m.memoryLoading && m.memoryLoadedScope == assistant.MemoryGlobal })
		if strings.TrimSpace(m.memoryContent) != "GLOBAL_MEMORY_ONLY" {
			t.Fatalf("expected global memory loaded, got %q", m.memoryContent)
		}

		// Immediately switch to Project memory -> content MUST clear synchronously before async read finishes!
		m.loadMemoryAsync(assistant.MemoryProject)
		if !m.memoryLoading || m.memoryContent != "" || m.memoryPath != "" {
			t.Fatalf("expected memory cleared immediately on scope switch: loading=%v content=%q path=%q",
				m.memoryLoading, m.memoryContent, m.memoryPath)
		}
		// Attempting to save old Global content while Project is loading MUST be refused!
		m.saveMemoryAsync("GLOBAL_MEMORY_ONLY")
		if m.memorySaving {
			t.Fatal("saveMemoryAsync must refuse saves while memoryLoading is true")
		}

		// Complete Project load and verify Project MEMORY.md on disk was never clobbered!
		pump(func() bool { return !m.memoryLoading && m.memoryLoadedScope == assistant.MemoryProject })
		if strings.TrimSpace(m.memoryContent) != "PROJECT_MEMORY_ONLY" {
			t.Fatalf("expected project memory loaded cleanly, got %q", m.memoryContent)
		}
		projDisk, _, err := assistant.ReadMemory(dir, workDir, assistant.MemoryProject)
		if err != nil || strings.TrimSpace(projDisk) != "PROJECT_MEMORY_ONLY" {
			t.Fatalf("project MEMORY.md was corrupted: %q err=%v", projDisk, err)
		}

		// Valid save after Project load updates Project without touching Global.
		m.saveMemoryAsync("PROJECT_UPDATED_SAFELY")
		pump(func() bool { return !m.memorySaving && strings.TrimSpace(m.memoryContent) == "PROJECT_UPDATED_SAFELY" })
		globDisk, _, err := assistant.ReadMemory(dir, workDir, assistant.MemoryGlobal)
		if err != nil || strings.TrimSpace(globDisk) != "GLOBAL_MEMORY_ONLY" {
			t.Fatalf("global MEMORY.md must remain untouched, got %q err=%v", globDisk, err)
		}
	})
}

// Regression #28 & #30: startEditTurn restores/clears images & paths cleanly; cancelEditTurn clears all; clipboard dir is managed.
func TestHarnessEditTurnRestoresAndClearsImages(t *testing.T) {
	m := New()
	imgA := filepath.Join(t.TempDir(), "shot.png")
	fileA := filepath.Join(t.TempDir(), "notes.md")
	wdA := t.TempDir()
	m.cachedSkills = []assistant.SkillRef{{Slug: "audit_skill", Name: "Audit"}}

	turnWithMedia := assistant.Turn{
		Request: assistant.Request{
			Instruction: "Analyze image",
			Paths:       []string{fileA},
			ImagePaths:  []string{imgA},
			WorkDir:     wdA,
			SkillSlug:   "audit_skill",
		},
		Reply: assistant.Receipt{ID: "turn-1", Phase: assistant.Done},
	}
	turnPlain := assistant.Turn{
		Request: assistant.Request{
			Instruction: "Plain follow-up",
			WorkDir:     "",
		},
		Reply: assistant.Receipt{ID: "turn-2", Phase: assistant.Done},
	}

	m.startEditTurn(turnWithMedia)
	if m.editingTurnID != "turn-1" ||
		len(m.chatDraft.ImagePaths) != 1 || m.chatDraft.ImagePaths[0] != imgA ||
		len(m.chatDraft.Paths) != 1 || m.chatDraft.Paths[0] != fileA ||
		m.chatDraft.WorkDir != wdA ||
		m.activeSkill == nil || m.activeSkill.Slug != "audit_skill" {
		t.Fatalf("startEditTurn failed to restore media/skill: draft=%+v skill=%+v", m.chatDraft, m.activeSkill)
	}

	// Editing a plain turn must clear stale images, paths, and skill from previous draft!
	m.startEditTurn(turnPlain)
	if len(m.chatDraft.ImagePaths) != 0 || len(m.chatDraft.Paths) != 0 || m.activeSkill != nil || m.chatDraft.WorkDir != "" {
		t.Fatalf("startEditTurn leaked stale draft media/skill: draft=%+v skill=%+v", m.chatDraft, m.activeSkill)
	}

	// cancelEditTurn clears everything cleanly.
	m.startEditTurn(turnWithMedia)
	m.cancelEditTurn()
	if m.editingTurnID != "" || m.chatDraft.Instruction != "" || len(m.chatDraft.Paths) != 0 || len(m.chatDraft.ImagePaths) != 0 || m.activeSkill != nil {
		t.Fatalf("cancelEditTurn did not clear draft cleanly: edit=%q draft=%+v skill=%+v", m.editingTurnID, m.chatDraft, m.activeSkill)
	}
}

// Regression #29: Per-conversation Skill isolation across selectChat, newChat, and deleteChat.
func TestHarnessPerConversationSkillIsolation(t *testing.T) {
	dir := t.TempDir()
	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), nil, func(test uiTest) {
		m, h, pump := test.m, test.h, test.pump

		// Create Chat A and Chat B.
		m.sendChat(assistant.Request{Instruction: "Chat A prompt", Engine: "local"})
		pump(func() bool { return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done })
		chatA := m.threadID

		m.newChat()
		m.sendChat(assistant.Request{Instruction: "Chat B prompt", Engine: "local"})
		pump(func() bool {
			return m.threadID != "" && m.threadID != chatA && m.currentChat().Last().Reply.Phase == assistant.Done
		})
		chatB := m.threadID

		// Select Chat A and attach a skill.
		m.selectChat(chatA)
		m.activeSkill = &assistant.SkillRef{Slug: "skill_only_a", Name: "Skill A"}

		// Switching to Chat B must NOT leak Chat A's skill!
		m.selectChat(chatB)
		if m.activeSkill != nil {
			t.Fatalf("skill from Chat A leaked into Chat B: %+v", m.activeSkill)
		}

		// Switching back to Chat A restores Chat A's skill!
		m.selectChat(chatA)
		if m.activeSkill == nil || m.activeSkill.Slug != "skill_only_a" {
			t.Fatalf("expected Chat A skill restored, got %+v", m.activeSkill)
		}

		// newChat() clears activeSkill!
		m.newChat()
		if m.activeSkill != nil {
			t.Fatalf("newChat must clear activeSkill, got %+v", m.activeSkill)
		}

		// Delete Chat A cleans up its saved skill entry.
		m.selectChat(chatA)
		m.deleteChat(m.currentChat())
		if h.question == nil {
			t.Fatal("expected delete confirmation")
		}
		h.question.OnConfirm()
		h.question = nil
		pump(func() bool { _, exists := m.chatData.ByID[chatA]; return !exists })
		if _, leaked := m.draftSkills[chatA]; leaked || m.activeSkill != nil {
			t.Fatalf("deleteChat must clear draftSkills and activeSkill: map=%v active=%v", m.draftSkills, m.activeSkill)
		}
	})
}

// Regression #39: /export exports a real >150 KiB .md file via ExportMarkdownToFile without 96 KiB truncation.
func TestHarnessSlashExportLargeMarkdown(t *testing.T) {
	dir := t.TempDir()
	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), nil, func(test uiTest) {
		m, h, pump := test.m, test.h, test.pump

		largeBody := "# Large Report\n\n" + strings.Repeat("0123456789abcdef\n", 10000) // ~170 KiB
		conv := assistant.Conversation{
			ID:      "large-md-thread",
			Title:   "Large Markdown Thread",
			Updated: time.Now(),
			Turns: []assistant.Turn{{
				Request: assistant.Request{Instruction: "Generate 170 KiB report", Engine: "local"},
				Reply:   assistant.Receipt{ID: "turn-big", Phase: assistant.Done, Result: largeBody},
			}},
		}
		m.chatData.ByID = map[string]assistant.Conversation{conv.ID: conv}
		m.chatData.Threads = []assistant.Conversation{conv}
		m.threadID = conv.ID
		h.lastToast = host.ToastSpec{}

		if !m.tryExecuteSlashCommand("/export") {
			t.Fatal("/export slash command was not recognized")
		}
		pump(func() bool { return h.lastToast.Kind == "success" && strings.HasSuffix(h.lastToast.Description, ".md") })

		outPath := filepath.Join(dir, "assistant", "exports", h.lastToast.Description)
		raw, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatalf("exported .md file missing at %s: %v", outPath, err)
		}
		if len(raw) <= 150*1024 || !strings.Contains(string(raw), "# Large Report") {
			t.Fatalf("expected full >150 KiB markdown exported, got %d bytes", len(raw))
		}
	})
}

// Regression #40 & #41: non-live canceled Plan & Question cards render non-actionable with expired tag; persisted SteeredMessages render cleanly.
func TestHarnessExpiredCardsAndPersistedSteeredMessages(t *testing.T) {
	dir := t.TempDir()
	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), nil, func(test uiTest) {
		m, tt := test.m, test.tt

		conv := assistant.Conversation{
			ID:      "expired-cards-thread",
			Title:   "Canceled Interactive Turn",
			Updated: time.Now(),
			Turns: []assistant.Turn{{
				Request: assistant.Request{Instruction: "Plan and clarify", Engine: "local"},
				Reply: assistant.Receipt{
					ID:              "turn-canceled",
					Started:         time.Now(),
					Phase:           assistant.Canceled,
					Partial:         true,
					SteeredMessages: []string{"STEER_PERSISTED_SENTINEL: prioritize latency"},
					Steps: []assistant.AgentStep{
						{
							ID:     "st-plan",
							Kind:   "plan",
							Status: assistant.StepWaitingApproval,
							PlanState: &assistant.PlanState{
								Title:    "Unapproved Plan",
								Status:   assistant.PlanAwaitingApproval,
								Markdown: "1. Step one",
							},
						},
						{
							ID:     "st-q",
							Kind:   "question",
							Status: assistant.StepWaitingApproval,
							Question: &assistant.UserQuestion{
								ID:       "q-1",
								Question: "Choose target environment?",
								Options:  []string{"Staging", "Prod"},
								Answered: false,
							},
						},
					},
				},
			}},
		}
		m.chatData.ByID = map[string]assistant.Conversation{conv.ID: conv}
		m.chatData.Threads = []assistant.Conversation{conv}
		m.threadID = conv.ID
		m.chatRev.Bump()
		tt.Frame()

		// Non-live canceled Plan & Question cards must NOT expose actionable buttons and MUST show card_expired!
		if tt.HasExactText(tr("dsh_plan_approve")) || tt.HasExactText(tr("dsh_plan_revise")) {
			t.Fatalf("expired non-live Plan card must NOT render approve/revise buttons, texts=%v", tt.Texts())
		}
		if tt.HasExactText(tr("dsh_question_submit")) {
			t.Fatalf("expired non-live Question card must NOT render submit button, texts=%v", tt.Texts())
		}
		if !tt.HasExactText(tr("card_expired")) {
			t.Fatalf("expected card_expired tag on expired cards, texts=%v", tt.Texts())
		}

		// Persisted mid-flight SteeredMessages (#41) must render visibly!
		allTexts := strings.Join(tt.Texts(), "\n")
		if !strings.Contains(allTexts, tr("steered_label")) || !strings.Contains(allTexts, "STEER_PERSISTED_SENTINEL") {
			t.Fatalf("expected persisted steered message rendered, texts:\n%s", allTexts)
		}
	})
}

// Regression #45: repeated currentContextStats(c) calls hit the O(1) cache cleanly and invalidate on changes.
func TestHarnessContextStatsO1Memoization(t *testing.T) {
	m := New()
	conv := assistant.Conversation{
		ID:         "memo-thread",
		ModelLabel: "AgentDeck · claude-sonnet-4-6",
		Turns: []assistant.Turn{
			{
				Request: assistant.Request{Instruction: "First question", Engine: "local"},
				Reply:   assistant.Receipt{ID: "t1", Phase: assistant.Done, Result: "First answer", InputTokens: 500, OutputTokens: 120, LastPromptTokens: 500, LastOutputTokens: 120},
			},
			{
				Request: assistant.Request{Instruction: "Second question", Engine: "local"},
				Reply:   assistant.Receipt{ID: "t2", Phase: assistant.Done, Result: "Second answer", InputTokens: 820, OutputTokens: 180, LastPromptTokens: 820, LastOutputTokens: 180},
			},
		},
	}

	first := m.currentContextStats(conv)
	if m.ctxStatsComputes != 1 {
		t.Fatalf("expected 1 compute on initial call, got %d", m.ctxStatsComputes)
	}
	for i := 0; i < 50; i++ {
		got := m.currentContextStats(conv)
		if got != first {
			t.Fatalf("cache hit returned mismatched stats: got %+v want %+v", got, first)
		}
	}
	if m.ctxStatsComputes != 1 {
		t.Fatalf("expected 50 repeated calls to hit O(1) cache (computes=1), got %d", m.ctxStatsComputes)
	}

	// Mutating conversation (e.g. compaction) or settings.ContextTurns invalidates cache cleanly.
	conv.CompactedUntil = 1
	conv.CompactedSummary = "Summary"
	second := m.currentContextStats(conv)
	if m.ctxStatsComputes != 2 || !second.Compacted {
		t.Fatalf("expected recompute after compaction: computes=%d compacted=%v", m.ctxStatsComputes, second.Compacted)
	}

	m.settings.ContextTurns = 24
	third := m.currentContextStats(conv)
	if m.ctxStatsComputes != 3 || third.MaxTurns != 24 {
		t.Fatalf("expected recompute after ContextTurns change: computes=%d maxTurns=%d", m.ctxStatsComputes, third.MaxTurns)
	}
}

// Regression #7 (UI): regenerateChat propagates cleared WorkDir, cleared Reviewer, and PlanMode.
func TestHarnessRegeneratePropagatesClearedWorkDirReviewerAndPlanMode(t *testing.T) {
	dir := t.TempDir()
	workDir := t.TempDir()
	var reviewerCalls atomic.Int32

	mainSrc := assistant.Source{
		ID:     "main-eng",
		Label:  "AgentDeck · main-model",
		Target: "http://127.0.0.1:18080",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			ans := "Main reply"
			if cb.OnTextDelta != nil {
				cb.OnTextDelta(ans)
			}
			return inference.TurnResponse{
				StopReason: "end_turn",
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: ans}},
			}, nil
		},
	}
	revSrc := assistant.Source{
		ID:     "rev-eng",
		Label:  "AgentDeck · reviewer-model",
		Target: "http://127.0.0.1:18080",
		Generate: func(ctx context.Context, sys, user string) (assistant.Answer, error) {
			reviewerCalls.Add(1)
			return assistant.Answer{Text: "Reviewed"}, nil
		},
	}

	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), []assistant.Source{mainSrc, revSrc}, func(test uiTest) {
		m, pump := test.m, test.pump
		m.setWorkDir(workDir)
		m.chatDraft.Engine = "main-eng"
		m.chatDraft.Reviewer = "rev-eng"
		m.planMode = false

		// Turn 1 with WorkDir + Reviewer + PlanMode=false.
		m.sendChat(assistant.Request{
			Instruction: "Analyze project architecture",
			Engine:      "main-eng",
			Reviewer:    "rev-eng",
		})
		pump(func() bool { return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done })
		firstID := m.currentChat().Last().Reply.ID
		if m.currentChat().Last().Request.WorkDir != workDir || m.currentChat().Last().Request.Reviewer != "rev-eng" || m.currentChat().Last().Request.PlanMode {
			t.Fatalf("unexpected initial turn request: %+v", m.currentChat().Last().Request)
		}

		// Clear WorkDir, clear Reviewer, enable PlanMode -> regenerateChat MUST propagate all three!
		revBefore := reviewerCalls.Load()
		m.chatDraft.WorkDir = ""
		m.chatDraft.Reviewer = ""
		m.planMode = true
		m.chatDraft.PlanMode = true
		m.composerRev.Bump()

		m.regenerateChat()
		pump(func() bool {
			cur := m.currentChat().Last().Reply
			return cur.ID != firstID && cur.Phase == assistant.Done
		})

		gotConv := m.currentChat()
		gotReq := gotConv.Last().Request
		if gotReq.WorkDir != "" {
			t.Fatalf("expected regenerated WorkDir cleared to empty, got %q", gotReq.WorkDir)
		}
		if gotConv.WorkDir != "" {
			t.Fatalf("expected conversation WorkDir cleared to empty, got %q", gotConv.WorkDir)
		}
		if gotReq.Reviewer != "" {
			t.Fatalf("expected regenerated Reviewer cleared to empty, got %q", gotReq.Reviewer)
		}
		if !gotReq.PlanMode || !gotConv.PlanMode {
			t.Fatalf("expected regenerated PlanMode=true on request (%v) and conversation (%v)", gotReq.PlanMode, gotConv.PlanMode)
		}
		if reviewerCalls.Load() != revBefore {
			t.Fatalf("cleared reviewer must not be called during regenerate: before=%d after=%d", revBefore, reviewerCalls.Load())
		}
	})
}

// Regression #8 (UI): /compact and /btw on a non-empty conversation with a changed engine require explicit model-switch Confirm.
func TestHarnessCompactAndBtwRequireModelSwitchConfirm(t *testing.T) {
	dir := t.TempDir()
	var modelBCalls atomic.Int32

	srcA := assistant.Source{
		ID:     "model-a",
		Label:  "ProviderA · alpha-1",
		Target: "https://a.example.org",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			return inference.TurnResponse{
				StopReason: "end_turn",
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Answer from A"}},
			}, nil
		},
		Generate: func(ctx context.Context, sys, user string) (assistant.Answer, error) {
			return assistant.Answer{Text: "Summary from A"}, nil
		},
	}
	srcB := assistant.Source{
		ID:     "model-b",
		Label:  "ProviderB · beta-2",
		Target: "https://b.example.org",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			modelBCalls.Add(1)
			return inference.TurnResponse{
				StopReason: "end_turn",
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Side answer from B"}},
			}, nil
		},
		Generate: func(ctx context.Context, sys, user string) (assistant.Answer, error) {
			modelBCalls.Add(1)
			return assistant.Answer{Text: "Compacted summary from B"}, nil
		},
		Converse: func(ctx context.Context, sys string, history []assistant.Exchange, user string) (assistant.Answer, error) {
			modelBCalls.Add(1)
			return assistant.Answer{Text: "Side answer from B"}, nil
		},
	}

	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), []assistant.Source{srcA, srcB}, func(test uiTest) {
		m, h, pump := test.m, test.h, test.pump

		// Turn 1 bound to model-a.
		m.sendChat(assistant.Request{Instruction: "Initial question on A", Engine: "model-a"})
		pump(func() bool { return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done })

		// Switch composer model to model-b.
		m.chatDraft.Engine = "model-b"
		m.composerRev.Bump()

		// 1. /compact must open explicit model-switch confirm before calling model-b.
		h.question = nil
		if !m.tryExecuteSlashCommand("/compact") {
			t.Fatal("/compact was not handled")
		}
		if h.question == nil || h.question.Title != tr("model_switch_title") {
			t.Fatalf("/compact with changed engine must open model_switch_title confirm, got %+v", h.question)
		}
		if m.compacting || modelBCalls.Load() != 0 {
			t.Fatalf("model-b must not be called before /compact confirmation: compacting=%v calls=%d", m.compacting, modelBCalls.Load())
		}
		h.question.OnConfirm()
		h.question = nil
		pump(func() bool { return !m.compacting && m.currentChat().CompactedUntil > 0 })
		if modelBCalls.Load() != 1 {
			t.Fatalf("expected model-b called once after /compact confirm, got %d", modelBCalls.Load())
		}

		// 2. /btw on the same thread (still bound to model-a) must ALSO open explicit model-switch confirm!
		h.question = nil
		if !m.tryExecuteSlashCommand("/btw quick side check") {
			t.Fatal("/btw was not handled")
		}
		if h.question == nil || h.question.Title != tr("model_switch_title") {
			t.Fatalf("/btw with changed engine must open model_switch_title confirm, got %+v", h.question)
		}
		if m.btwOpen || m.btwLoading || modelBCalls.Load() != 1 {
			t.Fatalf("model-b must not be called before /btw confirmation: open=%v loading=%v calls=%d", m.btwOpen, m.btwLoading, modelBCalls.Load())
		}
		h.question.OnConfirm()
		h.question = nil
		pump(func() bool { return m.btwOpen && !m.btwLoading && strings.Contains(m.btwAnswer, "Side answer from B") })
		if modelBCalls.Load() != 2 {
			t.Fatalf("expected model-b called after /btw confirm, got %d", modelBCalls.Load())
		}
	})
}

// Regression #19: failed follow-up dispatch surfaces in UI with Retry & Clear actions,
// and clicking Clear/Retry cleanly recovers or discards the stranded queue.
func TestHarnessFailedFollowUpRecoveryRetryAndClear(t *testing.T) {
	dir := t.TempDir()
	var (
		gateMu  sync.Mutex
		gate    = make(chan struct{})
		started = make(chan struct{}, 4)
		calls   atomic.Int32
	)

	getGate := func() chan struct{} {
		gateMu.Lock()
		defer gateMu.Unlock()
		return gate
	}
	resetGate := func() {
		gateMu.Lock()
		gate = make(chan struct{})
		gateMu.Unlock()
	}

	sources := []assistant.Source{{
		ID:     "fu-mock",
		Label:  "AgentDeck · fu-model",
		Target: "http://127.0.0.1:18080",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := calls.Add(1)
			if n == 1 || n == 2 {
				select {
				case started <- struct{}{}:
				default:
				}
				select {
				case <-getGate():
				case <-ctx.Done():
					return inference.TurnResponse{}, ctx.Err()
				}
			}
			ans := "Completed turn"
			if cb.OnTextDelta != nil {
				cb.OnTextDelta(ans)
			}
			return inference.TurnResponse{
				StopReason: "end_turn",
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: ans}},
			}, nil
		},
	}}

	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), sources, func(test uiTest) {
		m, tt, pump, click := test.m, test.tt, test.pump, test.click

		// 1. Start Turn 1 (held on gate) and queue a follow-up.
		m.sendChat(assistant.Request{Instruction: "Turn 1 busy", Engine: "fu-mock"})
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for turn 1 start")
		}
		pump(func() bool { return m.threadID != "" && m.currentChat().Last().Reply.Phase.Busy() })
		tid := m.threadID

		m.queueFollowUpChat(assistant.Request{Instruction: "Queued item to clear", Engine: "fu-mock"})
		pump(func() bool { return m.pendingFollowUpCount(tid) == 1 })
		tt.Frame()
		if !tt.HasExactText(tr("followup_clear")) {
			t.Fatalf("expected Clear queue button while follow-up is queued, texts=%v", tt.Texts())
		}

		// Remove source BEFORE turn 1 completes so auto-dispatch fails with ErrSource!
		m.rt.SetSources(nil)
		close(getGate())
		pump(func() bool {
			return !m.currentChat().Last().Reply.Phase.Busy() && m.followUpErrorFor(tid) == string(assistant.ErrSource)
		})
		tt.Frame()

		allTexts := strings.Join(tt.Texts(), "\n")
		for _, want := range []string{tr("followup_failed"), tr("error_source"), "Queued item to clear", tr("followup_retry"), tr("followup_clear")} {
			if !strings.Contains(allTexts, want) {
				t.Fatalf("failed follow-up strip missing %q; texts:\n%s", want, allTexts)
			}
		}

		// Clicking Clear queue invokes ClearFollowUps and removes stranded queue + error banner!
		click(tr("followup_clear"))
		pump(func() bool { return m.pendingFollowUpCount(tid) == 0 && m.followUpErrorFor(tid) == "" })
		tt.Frame()
		if tt.HasExactText(tr("followup_failed")) {
			t.Fatalf("followup_failed banner must disappear after Clear queue, texts=%v", tt.Texts())
		}

		// 2. Restore source, start Turn 2 (held on gate), queue follow-up, drop source -> fail -> restore source -> click Retry now!
		m.rt.SetSources(sources)
		resetGate()
		m.sendChat(assistant.Request{Instruction: "Turn 2 busy", Engine: "fu-mock"})
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for turn 2 start")
		}
		pump(func() bool { return len(m.currentChat().Turns) == 2 && m.currentChat().Last().Reply.Phase.Busy() })

		m.queueFollowUpChat(assistant.Request{Instruction: "Queued item to retry", Engine: "fu-mock"})
		pump(func() bool { return m.pendingFollowUpCount(tid) == 1 })

		m.rt.SetSources(nil)
		close(getGate())
		pump(func() bool {
			return !m.currentChat().Last().Reply.Phase.Busy() && m.followUpErrorFor(tid) == string(assistant.ErrSource)
		})
		tt.Frame()

		// Restore source and click 1-click Retry now -> dispatches Turn 3 and clears error!
		m.rt.SetSources(sources)
		click(tr("followup_retry"))
		pump(func() bool {
			c := m.currentChat()
			return len(c.Turns) == 3 && c.Last().Reply.Phase == assistant.Done && m.pendingFollowUpCount(tid) == 0 && m.followUpErrorFor(tid) == ""
		})
		if m.currentChat().Last().Request.Instruction != "Queued item to retry" {
			t.Fatalf("unexpected retried turn instruction: %q", m.currentChat().Last().Request.Instruction)
		}
	})
}

// Regression #22 (UI): full rewind to Turn 0 restores Paths & ImagePaths with image files intact on disk,
// and draftArtifactRefs protects active draft images concurrently without data races.
func TestHarnessRewindRestoresImagesAndDraftRefProtectionNoRace(t *testing.T) {
	dir := t.TempDir()
	workDir := t.TempDir()
	clipDir := filepath.Join(dir, "assistant", "clipboard")
	if err := os.MkdirAll(clipDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Minimal valid 1x1 PNG header bytes.
	tinyPNG := []byte{
		0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
		0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53, 0xDE,
		0x00, 0x00, 0x00, 0x0C, 0x49, 0x44, 0x41, 0x54,
		0x08, 0xD7, 0x63, 0xF8, 0xCF, 0xC0, 0x00, 0x00, 0x03, 0x01, 0x01, 0x00,
		0x18, 0xDD, 0x8D, 0xB0,
		0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4E, 0x44, 0xAE, 0x42, 0x60, 0x82,
	}
	rewindImg := filepath.Join(clipDir, "rewind_keep.png")
	draftImg := filepath.Join(clipDir, "draft_protected.png")
	docPath := filepath.Join(workDir, "spec.txt")
	if err := os.WriteFile(rewindImg, tinyPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(draftImg, tinyPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docPath, []byte("spec body\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), nil, func(test uiTest) {
		m, h, pump := test.m, test.h, test.pump

		// 1. Send Turn 1 with doc + managed clipboard image, then full rewind to Turn 0!
		m.sendChat(assistant.Request{
			Instruction: "Inspect rewind image",
			Engine:      "local",
			Paths:       []string{docPath},
			ImagePaths:  []string{rewindImg},
		})
		pump(func() bool { return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done })
		tid := m.threadID
		turn0ID := m.currentChat().Turns[0].Reply.ID

		m.rewindChat(tid, turn0ID, false)
		pump(func() bool { return m.threadID == "" && m.chatDraft.Instruction == "Inspect rewind image" })

		if !slices.Equal(m.chatDraft.Paths, []string{docPath}) {
			t.Fatalf("expected RestoredPaths=%v, got %v", []string{docPath}, m.chatDraft.Paths)
		}
		if !slices.Equal(m.chatDraft.ImagePaths, []string{rewindImg}) {
			t.Fatalf("expected RestoredImagePaths=%v, got %v", []string{rewindImg}, m.chatDraft.ImagePaths)
		}
		if _, err := os.Stat(rewindImg); err != nil {
			t.Fatalf("rewound Turn 0 image must remain on disk ready to re-send: %v", err)
		}

		// Re-sending the restored draft succeeds cleanly!
		m.sendChat(m.chatDraft)
		pump(func() bool { return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done })

		// 2. Draft ref provider protects an image referenced by an active composer draft during deletion of another chat (race-checked).
		m.newChat()
		m.sendChat(assistant.Request{
			Instruction: "Thread referencing shared draft image",
			Engine:      "local",
			ImagePaths:  []string{draftImg},
		})
		pump(func() bool { return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done })
		chatToDelete := m.currentChat()

		// Switch to a new chat and attach draftImg to the active composer draft.
		m.newChat()
		m.chatDraft.ImagePaths = []string{draftImg}
		m.syncDraftArtifactRefs()

		// Exercise concurrent readers of collectExternalArtifactRefs while deleting chatToDelete!
		stopReaders := make(chan struct{})
		var readerWG sync.WaitGroup
		readerWG.Add(1)
		go func() {
			defer readerWG.Done()
			for {
				select {
				case <-stopReaders:
					return
				default:
					refs := m.collectExternalArtifactRefs()
					if !refs[normalizeArtifactRefKey(draftImg)] {
						// Active draft ref must stay visible during concurrent reads.
						return
					}
				}
			}
		}()

		m.deleteChat(chatToDelete)
		if h.question == nil {
			close(stopReaders)
			readerWG.Wait()
			t.Fatal("expected delete confirmation")
		}
		h.question.OnConfirm()
		h.question = nil
		pump(func() bool { _, exists := m.chatData.ByID[chatToDelete.ID]; return !exists })
		close(stopReaders)
		readerWG.Wait()

		if _, err := os.Stat(draftImg); err != nil {
			t.Fatalf("active draft image must be protected from deletion by external artifact ref provider: %v", err)
		}
	})
}

func TestScheduleEditorExecutionScopeAndPerTaskTools(t *testing.T) {
	work := t.TempDir()
	assistantWindowWithSources(t, t.TempDir(), "zh-Hans", uikit.SoftLightPalette(), nil, func(test uiTest) {
		m, tt, pump, click := test.m, test.tt, test.pump, test.click
		m.setWorkDir(work)
		m.planMode = true
		m.openScheduleDrawerManual()
		tt.Frame()
		if !strings.Contains(strings.Join(tt.Texts(), " "), work) || !tt.HasExactText(tr("dsh_plan_active")) {
			t.Fatalf("missing plan/work scope %v", tt.Texts())
		}
		m.schedManualInstr = "Planned report"
		m.saveScheduleEditor()
		pump(func() bool { return len(m.state.Tasks) == 1 && !m.saving })
		q := m.state.Tasks[0].Request
		if !q.PlanMode || q.WorkDir != work || len(q.ScheduledTools) > 0 {
			t.Fatalf("bad manual scope %+v", q)
		}
		m.closeScheduleDrawer()
		m.planMode = false
		m.permMode = assistant.PermAuto
		m.openScheduleDrawerManual()
		m.schedManualInstr = "Second report"
		tt.Frame()
		click(tr("schedule_tools"))
		pump(func() bool { return m.schedTools.open && !m.schedTools.loading })
		click(tr("cfg_tool_shell"))
		if len(m.schedTools.selected) != 1 || m.schedTools.selected[0].Name != "run_command" {
			t.Fatal("wrong tool toggled")
		}
		test.shot("scheduled_tools")
		m.saveScheduleEditor()
		pump(func() bool { return len(m.state.Tasks) == 2 && !m.saving })
		for _, job := range m.state.Tasks {
			q := job.Request
			if q.Instruction == "Second report" {
				if len(q.ScheduledTools) != 1 || q.ScheduledTools[0].Name != "run_command" {
					t.Fatal("missing persisted grant")
				}
			} else if len(q.ScheduledTools) != 0 {
				t.Fatal("another task inherited grants")
			}
		}
		m.openScheduleDrawerManual()
		if len(m.schedTools.selected) > 0 {
			t.Fatal("new task reused an old grant")
		}
		m.closeScheduleDrawer()
		m.sendChat(assistant.Request{Instruction: "write a summary", Engine: m.sources[0].ID})
		pump(func() bool { return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done })
		m.settingsCorrupt = true
		m.permMode = assistant.PermAuto
		m.planMode = true
		m.openScheduleDrawerForReply(m.currentChat().Last().Reply.ID)
		tt.Frame()
		if !tt.HasExactText(tr("dsh_plan_active")) {
			t.Fatal("promotion omitted plan mode")
		}
		m.saveScheduleEditor()
		pump(func() bool { return len(m.state.Tasks) == 3 && !m.saving })
		var found bool
		for _, job := range m.state.Tasks {
			q := job.Request
			if q.OriginReply == "" {
				continue
			}
			found = true
			if !q.PlanMode || q.PermissionMode != assistant.PermSafe || q.AllowCLIDelegate || !q.DisableMCPBridge || len(q.ScheduledTools) != 0 {
				t.Fatal("history kept old authority")
			}
		}
		if !found {
			t.Fatal("no promoted task")
		}
	})
}
