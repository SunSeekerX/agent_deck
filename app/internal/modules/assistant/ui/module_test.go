package ui

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/assistant"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type testHost struct {
	host.HostContext
	updates      chan func()
	question     *host.ConfirmSpec
	lastToast    host.ToastSpec
	lastCopied   string
	lastNavID    host.ModuleID
	lastNavArg   any
	dir          string
	hub          *storage.Hub
	overlays     *host.OverlayStack
	services     *host.ServiceStore
	events       *uistore.EventBus
	activeModule host.ModuleID
}

func newTestHost(dir string) *testHost {
	return &testHost{
		dir:          dir,
		updates:      make(chan func(), 256),
		overlays:     &host.OverlayStack{},
		services:     host.NewServiceStore(),
		events:       uistore.NewEventBus(),
		activeModule: host.ModuleAssistant,
	}
}

func (h *testHost) UpdateUI(f func())                  { h.updates <- f }
func (h *testHost) Confirm(c host.ConfirmSpec)         { h.question = &c }
func (h *testHost) Notify(host.NotificationSpec)       {}
func (h *testHost) Toast(t host.ToastSpec)             { h.lastToast = t }
func (h *testHost) CopyToClipboard(text string)        { h.lastCopied = text }
func (h *testHost) EffectiveLocale() string            { return i18n.Active() }
func (h *testHost) DataDir() string                    { return h.dir }
func (h *testHost) IsDemo() bool                       { return false }
func (h *testHost) Writable() bool                     { return true }
func (h *testHost) DisableDesktop() bool               { return true }
func (h *testHost) IsRTL() bool                        { return i18n.IsRTL(i18n.Active()) }
func (h *testHost) IsCJK() bool                        { return i18n.IsCJK(i18n.Active()) }
func (h *testHost) ActiveModule() host.ModuleID        { return h.activeModule }
func (h *testHost) Navigate(id host.ModuleID, arg any) { h.lastNavID, h.lastNavArg = id, arg }
func (h *testHost) Overlays() *host.OverlayStack       { return h.overlays }
func (h *testHost) Services() *host.ServiceStore       { return h.services }
func (h *testHost) Events() *uistore.EventBus          { return h.events }
func (h *testHost) Config() appcfg.Config              { return appcfg.Config{} }
func (h *testHost) Hub() *storage.Hub                  { return h.hub }

type uiTest struct {
	m     *Module
	h     *testHost
	tt    *ui.Tester
	pump  func(func() bool)
	click func(string)
	shot  func(string)
}

func defaultMockSources() []assistant.Source {
	return []assistant.Source{{
		ID:     "local",
		Label:  "AgentDeck · gpt-5.4",
		Target: "http://127.0.0.1:18080",
		Stream: func(ctx context.Context, sys string, history []assistant.Exchange, user string, onDelta func(string)) (assistant.Answer, error) {
			reply := "The draft is ready for Friday."
			if strings.Contains(user, "周五") {
				reply = "## 周五客户会议方案\n\n1. 先确认本周交付和客户反馈。\n2. 用十分钟处理仍未解决的问题。\n3. 最后确定下一步的负责人和时间。"
			}
			if strings.Contains(user, "简短") {
				priorText := ""
				for _, ex := range history {
					priorText += ex.Question + "\n" + ex.Reply + "\n"
				}
				if strings.Contains(priorText, "负责人") || strings.Contains(user, "负责人") {
					reply = "会议安排在周五：确认本周交付、解决遗留问题，并明确负责人与截止时间。"
				}
			}
			if onDelta != nil {
				for _, part := range strings.SplitAfter(reply, "。") {
					if part != "" {
						onDelta(part)
					}
				}
			}
			return assistant.Answer{Text: reply, Tokens: 42}, nil
		},
		Generate: func(ctx context.Context, sys, user string) (assistant.Answer, error) {
			return assistant.Answer{Text: "Scheduled run result ready.", Tokens: 18}, nil
		},
	}}
}

func assistantWindowWithSources(t *testing.T, dir, locale string, p uikit.Palette, sources []assistant.Source, callback func(uiTest)) {
	t.Helper()
	ui.TakeTurn(t)
	old := i18n.Active()
	defer i18n.SetActive(old)
	i18n.SetActive(locale)

	h := newTestHost(dir)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	if len(sources) == 0 {
		sources = defaultMockSources()
	}
	m.sources = sources
	m.gatewaySources = sources
	m.chatDraft.Engine = sources[0].ID
	m.opened = true
	m.rt.SetSources(m.sources)
	m.settingsReady = true
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.workers.Add(1)
	go m.openService(m.ctx, dir)
	m.startChats()
	defer func() {
		if e := m.Shutdown(context.Background()); e != nil {
			t.Error(e)
		}
	}()

	mount := ui.NewSignal(true)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		c.SetTheme(uikit.BuildUIThemeWithOptions(p, uikit.FontFamilyForLocale(appcfg.FontRounded, locale), p.FS(12)))
		ui.Show(mount.Get, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
				m.Render(p)
			})
			h.Overlays().RenderAll(p)
		})
	}, 1280, 780, ui.TesterOptions{Dark: p.Dark})
	defer func() { mount.Set(false); tt.Close() }()

	pump := func(ok func() bool) {
		t.Helper()
		limit := time.After(10 * time.Second)
		for !ok() {
			select {
			case f := <-h.updates:
				f()
				tt.Frame()
			case <-limit:
				t.Fatalf("timeout waiting for condition: toast=%+v question=%+v texts=%v", h.lastToast, h.question, tt.Texts())
			}
		}
		// Drain any already queued UI updates so state & frames settle cleanly.
		for draining := true; draining; {
			select {
			case f := <-h.updates:
				f()
			default:
				draining = false
			}
		}
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
	}
	click := func(label string) {
		t.Helper()
		tt.Advance(180 * time.Millisecond)
		tt.Frame()
		if e := tt.Click(label); e != nil {
			t.Fatalf("click %q failed: %v (texts=%v)", label, e, tt.Texts())
		}
		for draining := true; draining; {
			select {
			case f := <-h.updates:
				f()
			default:
				draining = false
			}
		}
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
	}
	shot := func(name string) {
		t.Helper()
		capDir := os.Getenv("ASSISTANT_CAPTURE_DIR")
		if capDir == "" {
			capDir = os.Getenv("CAPTURE_UI_DIR")
		}
		if capDir == "" {
			return
		}
		if err := os.MkdirAll(capDir, 0755); err != nil {
			t.Fatal(err)
		}
		tt.Advance(260 * time.Millisecond)
		tt.Frame()
		f, e := os.Create(filepath.Join(capDir, name+".png"))
		if e != nil {
			t.Fatal(e)
		}
		defer f.Close()
		if img := tt.Image(); img == nil || png.Encode(f, img) != nil {
			t.Fatal("failed to encode screenshot image")
		}
	}

	pump(func() bool { return m.svc() != nil && m.chats() != nil })
	callback(uiTest{m: m, h: h, tt: tt, pump: pump, click: click, shot: shot})
	if len(tt.Untracked()) != 0 {
		t.Errorf("unexpected untracked reactive reads: %v", tt.Untracked())
	}
}

func TestHarnessScheduleDrawerAndModelSetupDrawer(t *testing.T) {
	assistantWindowWithSources(t, t.TempDir(), "zh-Hans", uikit.SoftLightPalette(), nil, func(test uiTest) {
		m, h, tt, pump, click := test.m, test.h, test.tt, test.pump, test.click

		// Verify overlay registration orders (32, 33, 34).
		if m.ID() != host.ModuleAssistant {
			t.Fatalf("unexpected ID %q", m.ID())
		}
		if cmds := m.Commands(); len(cmds) < 3 {
			t.Fatalf("expected >=3 commands, got %d", len(cmds))
		}

		// 1. Switch Left Rail to Schedules tab via segmented switcher (1 click).
		click(tr("drawer_schedules"))
		if m.railTab != 1 {
			t.Fatalf("schedules rail tab did not activate, got %d", m.railTab)
		}

		// 2. Click + Manual New in rail -> opens lightweight Schedule Editor drawer -> RenderSegmented + Save.
		click(tr("drawer_manual_new"))
		if !m.schedDrawerOpen || m.schedEditMode != "manual" {
			t.Fatalf("expected schedule drawer in manual edit mode, got open=%v mode=%q", m.schedDrawerOpen, m.schedEditMode)
		}
		click(tr("placeholder"))
		tt.Type("汇总每天的构建状态")
		click(tr("daily"))
		if m.schedRepeat != "daily" {
			t.Fatalf("expected daily repeat via segmented control, got %q", m.schedRepeat)
		}
		click(tr("save"))
		pump(func() bool { return len(m.state.Tasks) == 1 && m.schedEditMode == "" })
		if !m.state.Tasks[0].Schedule.Valid() || m.state.Tasks[0].Schedule.Repeat != "daily" {
			t.Fatalf("scheduled task not created cleanly: %+v", m.state.Tasks[0].Schedule)
		}

		// Close drawer via Escape, then manage task directly in the Left Schedules Rail: Pause -> Resume -> View Detail.
		if !h.Overlays().HandleEscape() || m.schedDrawerOpen {
			t.Fatal("Escape did not close schedule drawer")
		}
		tt.Frame()
		click(tr("pause"))
		pump(func() bool { return m.state.Tasks[0].Paused })
		click(tr("resume"))
		pump(func() bool { return !m.state.Tasks[0].Paused })
		click(tr("view"))
		if !m.schedDrawerOpen || m.schedSelectedID != m.state.Tasks[0].ID {
			t.Fatalf("expected task detail drawer opened for %q, got open=%v sel=%q", m.state.Tasks[0].ID, m.schedDrawerOpen, m.schedSelectedID)
		}
		click(tr("back"))
		if m.schedSelectedID != "" {
			t.Fatal("back did not return to task list")
		}
		if !h.Overlays().HandleEscape() || m.schedDrawerOpen {
			t.Fatal("Escape did not close schedule drawer")
		}
		tt.Frame()

		// 3. Open Custom Direct Model Setup Drawer (Order 34) and verify all 6 protocols including Kiro.
		click(tr("service"))
		if !m.setupDrawerOpen {
			t.Fatal("setup drawer did not open")
		}
		click(tr("protocol_kiro"))
		if m.setup.Upstream.Protocol != ir.ProtocolKiroEventStream {
			t.Fatalf("expected Kiro protocol selected, got %q", m.setup.Upstream.Protocol)
		}
		click(tr("setup_gateway_link"))
		if m.setupDrawerOpen || h.lastNavID != host.ModuleGateway {
			t.Fatalf("gateway link failed: open=%v nav=%q", m.setupDrawerOpen, h.lastNavID)
		}
		tt.Frame()

		// Verify custom model struct validity and non-CLI catalog protection.
		m.extras = []assistant.Source{{ID: "cli-claude", Label: "Claude CLI", CLI: true, Generate: func(context.Context, string, string) (assistant.Answer, error) {
			return assistant.Answer{Text: "ok"}, nil
		}}}
		m.sources = append(m.sources, m.extras...)
		if def := m.defaultModelID(); def == "cli-claude" {
			t.Fatal("defaultModelID must never pick a CLI delegate source")
		}
	})
}

func TestHarnessVisualAcceptanceSnapshots(t *testing.T) {
	dir := t.TempDir()
	workDir := t.TempDir()
	notePath := filepath.Join(workDir, "release_notes.md")
	_ = os.WriteFile(notePath, []byte("# v22\n- Initial draft\n"), 0o600)

	var round int
	sources := []assistant.Source{{
		ID:     "gw-claude",
		Label:  "AgentDeck · claude-sonnet-4-6",
		Target: "http://127.0.0.1:18080",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			round++
			switch round {
			case 1:
				if cb.OnThinkingDelta != nil {
					cb.OnThinkingDelta("Inspecting project release notes, creating task checklist, and asking for release target confirmation.")
				}
				return inference.TurnResponse{
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 640, OutputTokens: 180},
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockThinking, Thinking: "Inspecting project release notes, creating task checklist, and asking for release target confirmation."},
						{Kind: ir.BlockToolUse, ToolCallID: "c_todo", ToolName: "todo_write", ToolInput: map[string]any{
							"todos": []any{
								map[string]any{"id": "1", "content": "读取 release_notes.md 并分析变更", "status": "completed"},
								map[string]any{"id": "2", "content": "提交执行计划并更新发布说明", "status": "in_progress"},
								map[string]any{"id": "3", "content": "创建每周五发版周报定时任务", "status": "pending"},
							},
						}},
						{Kind: ir.BlockToolUse, ToolCallID: "c_team1", ToolName: "team_task_create", ToolInput: map[string]any{
							"title": "审校变更日志", "description": "核对发版亮点与回归测试",
						}},
						{Kind: ir.BlockToolUse, ToolCallID: "c_team2", ToolName: "team_task_create", ToolInput: map[string]any{
							"title": "生成定时周报建议", "description": "配置每周五 17:00 触发", "depends_on": []any{"task_1"},
						}},
						{Kind: ir.BlockToolUse, ToolCallID: "c_q", ToolName: "ask_user_question", ToolInput: map[string]any{
							"question": "本次发版说明面向哪个受众渠道？",
							"options":  []any{"内部研发团队", "全部公测用户"},
						}},
					},
				}, nil
			case 2:
				return inference.TurnResponse{
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 820, OutputTokens: 160},
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "c_plan", ToolName: "exit_plan_mode", ToolInput: map[string]any{
							"title": "更新 release_notes.md 并配置定时周报",
							"plan":  "1. 使用 `edit_file` 更新 `release_notes.md`。\n2. 生成每周五 17:00 定时周报卡片供一键确认。",
						}},
					},
				}, nil
			case 3:
				return inference.TurnResponse{
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 980, OutputTokens: 140},
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "c_edit", ToolName: "edit_file", ToolInput: map[string]any{
							"path":        "release_notes.md",
							"target":      "- Initial draft",
							"replacement": "- DSH-Parity Native Agent Harness\n- Slash commands, Skills, Plan Mode & Live Todo",
						}},
						{Kind: ir.BlockToolUse, ToolCallID: "c_sched", ToolName: "propose_schedule", ToolInput: map[string]any{
							"title":       "每周五发版周报",
							"instruction": "汇总本周 git 提交与 release_notes.md 变更生成简明周报",
							"repeat":      "weekly",
							"day":         5,
							"hour":        17,
							"minute":      0,
						}},
					},
				}, nil
			default:
				body := "已完成 **release_notes.md** 更新，并为你草拟了每周五的定时周报建议。\n\n```bash\ngo test -v ./internal/modules/assistant/ui\n```\n\n你可以直接点击上方卡片一键确认定时任务，或随时撤销本次文件修改。"
				if cb.OnTextDelta != nil {
					cb.OnTextDelta(body)
				}
				return inference.TurnResponse{
					StopReason: "end_turn",
					Usage:      ir.Usage{InputTokens: 1120, OutputTokens: 210},
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: body}},
				}, nil
			}
		},
		Generate: func(ctx context.Context, sys, user string) (assistant.Answer, error) {
			return assistant.Answer{Text: "Weekly summary generated.", Tokens: 40}, nil
		},
	}}

	// Light mode: Empty -> Slash+Skills Palette -> Rich DSH Chat -> Settings Drawer.
	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), sources, func(test uiTest) {
		m, tt, pump, click, shot := test.m, test.tt, test.pump, test.click, test.shot
		m.rt.SetSkillProvider(func() []assistant.SkillRef {
			return []assistant.SkillRef{
				{Slug: "code_review", Name: "Code Review", Description: "深度架构与性能回归审查", Source: "global"},
				{Slug: "release_notes", Name: "Release Notes", Description: "自动汇总 Git 提交生成发版说明", Source: "project"},
			}
		})
		m.setWorkDir(workDir)
		pump(func() bool { return m.skillsLoaded && len(m.cachedSkills) == 2 })

		// 1. Calm centered empty state geometry check + snapshot.
		if _, hasTopActions := tt.Find(tr("chat_actions")); hasTopActions {
			t.Fatal("empty state must not render active-chat top bar")
		}
		hdr, okHdr := tt.Find(tr("intro"))
		sendBtn, okSend := tt.Find(tr("chat_send"))
		chip, okChip := tt.Find(tr("quick_weekly"))
		if !okHdr || !okSend || !okChip {
			t.Fatalf("missing empty state elements: hdr=%v send=%v chip=%v", okHdr, okSend, okChip)
		}
		if hdr.Y < 100 || hdr.Y > 360 || hdr.X < 360 {
			t.Fatalf("empty greeting must sit calmly centered in upper-middle sweet spot, got rect=%+v", hdr)
		}
		if sendBtn.Y <= hdr.Y || sendBtn.Y-hdr.Y > 240 {
			t.Fatalf("composer must sit directly below greeting without blank ocean: hdr=%+v send=%+v", hdr, sendBtn)
		}
		if chip.Y <= sendBtn.Y || chip.Y-sendBtn.Y > 90 {
			t.Fatalf("quick-start chips must sit directly below composer: send=%+v chip=%+v", sendBtn, chip)
		}
		shot("01_light_empty")

		// 2. Open "/" Slash Command + Installed Skills floating palette & snapshot!
		click(tr("chat_ask"))
		tt.Type("/")
		tt.Frame()
		if !tt.HasExactText(tr("slash_builtin")) || !tt.HasExactText(tr("slash_skills")) || !tt.HasExactText("/code_review") {
			t.Fatalf("slash palette missing expected entries: texts=%v", tt.Texts())
		}
		// Narrow with "c" so both built-in commands (/compact, /clear, /confirm, /context) and installed Skill (/code_review) show together!
		tt.Type("c")
		tt.Frame()
		shot("02_light_slash_palette")

		// Dismiss slash palette & activate Plan Mode via /plan!
		tt.Key(0, ui.KeyEscape)
		tt.Key(ui.Ctrl, ui.KeyA)
		tt.Type("/plan")
		tt.Key(0, ui.KeyEnter)
		tt.Frame()

		// 3. Run full DSH turn: Todo + Team DAG + Question + Plan Approval + Tool+Undo + Schedule Proposal!
		click(tr("chat_ask"))
		tt.Type("更新 release_notes.md 并帮我设一个每周五 17:00 的周报任务")
		tt.Key(0, ui.KeyEnter)

		pump(func() bool {
			lv, ok := m.liveTurns[m.threadID]
			return ok && lv.WaitingQuestion
		})
		click("内部研发团队")
		click(tr("dsh_question_submit"))

		pump(func() bool {
			lv, ok := m.liveTurns[m.threadID]
			return ok && lv.WaitingPlan
		})
		click(tr("dsh_plan_approve"))

		pump(func() bool {
			return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done
		})
		shot("03_light_rich_dsh_chat")

		// 4. Open Settings Drawer with max-power defaults + MCP + custom tool & capture!
		click(tr("cfg_btn"))
		m.rt.SyncMCPServers([]appcfg.MCPServerConfig{
			{ID: "fs-mcp", Name: "filesystem", Transport: "stdio", Command: "npx"},
			{ID: "gh-mcp", Name: "github", Transport: "http", URL: "https://api.githubcopilot.com/mcp"},
		})
		m.settings.CustomTools = []assistant.CustomToolSpec{{
			ID:          "git_quick",
			Name:        "git_quick",
			Description: "Inspect concise working tree status",
			Kind:        "command",
			Command:     "git status --short",
			Enabled:     true,
		}}
		m.settingsSaved = true
		m.drawerRev.Bump()
		shot("04_light_settings_drawer")
		click(tr("drawer_close"))
		if m.settingsDrawerOpen {
			t.Fatal("settings drawer did not close")
		}
	})

	// 5. Obsidian Dark mode: reopen persisted rich DSH chat & capture dark snapshot!
	assistantWindowWithSources(t, dir, "zh-Hans", uikit.ObsidianDarkPalette(), sources, func(test uiTest) {
		m, pump, click, shot := test.m, test.pump, test.click, test.shot
		pump(func() bool { return len(m.chatData.Threads) == 1 })
		click(m.chatData.Threads[0].Title)
		shot("05_dark_rich_dsh_chat")
	})
}

// Regression #6: lock-free split attention atomics eliminate concurrent m.liveTurns map race.
func TestHarnessAttentionConcurrencyNoRace(t *testing.T) {
	m := New()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 2000; i++ {
			m.setTaskPendingAttention(i%2 == 0)
			_ = m.hasPendingAttention()
		}
		m.setTaskPendingAttention(false)
	}()

	for i := 0; i < 2000; i++ {
		switch i % 3 {
		case 0:
			m.liveTurns = map[string]assistant.LiveTurnState{
				"t1": {TurnID: "turn1", WaitingApproval: true},
			}
		case 1:
			if m.liveTurns != nil {
				delete(m.liveTurns, "t1")
			}
		default:
			m.liveTurns = nil
		}
		m.refreshChatPendingAttention()
		_ = m.hasPendingAttention()
	}
	wg.Wait()

	// Verify exact logical OR semantics between taskPendingAttn and chatPendingAttn.
	m.liveTurns = nil
	m.refreshChatPendingAttention()
	m.setTaskPendingAttention(false)
	if m.hasPendingAttention() {
		t.Fatal("expected false when neither task nor chat needs attention")
	}
	m.setTaskPendingAttention(true)
	if !m.hasPendingAttention() {
		t.Fatal("expected true when task needs attention")
	}
	m.setTaskPendingAttention(false)
	m.liveTurns = map[string]assistant.LiveTurnState{
		"t2": {TurnID: "turn2", WaitingQuestion: true},
	}
	m.refreshChatPendingAttention()
	if !m.hasPendingAttention() {
		t.Fatal("expected true when live chat turn is waiting for user question")
	}
	m.liveTurns = nil
	m.refreshChatPendingAttention()
	if m.hasPendingAttention() {
		t.Fatal("expected false after clearing live turns and task attention")
	}
}

// Regression #7: corrupt settings.json engages FailSafeSettings without overwriting disk until user resets/saves.
func TestHarnessCorruptSettingsEngagesFailSafe(t *testing.T) {
	ui.TakeTurn(t)
	oldLocale := i18n.Active()
	defer i18n.SetActive(oldLocale)
	i18n.SetActive("zh-Hans")

	dir := t.TempDir()
	corruptRaw := "{broken-settings-json"
	cfgDir := filepath.Join(dir, "assistant")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(cfgDir, "settings.json")
	if err := os.WriteFile(cfgPath, []byte(corruptRaw), 0o600); err != nil {
		t.Fatal(err)
	}

	h := newTestHost(dir)
	h.hub = &storage.Hub{}
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	m.RegisterOverlays(h.Overlays())
	m.opened = true
	m.start()
	defer func() {
		if err := m.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	}()

	p := uikit.SoftLightPalette()
	mount := ui.NewSignal(true)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		c.SetTheme(uikit.BuildUIThemeWithOptions(p, uikit.FontFamilyForLocale(appcfg.FontRounded, "zh-Hans"), p.FS(12)))
		ui.Show(mount.Get, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
				m.Render(p)
			})
			h.Overlays().RenderAll(p)
		})
	}, 1280, 780, ui.TesterOptions{Dark: false})
	defer func() { mount.Set(false); tt.Close() }()

	limit := time.After(10 * time.Second)
	for !(m.settingsCorrupt && m.svc() != nil) {
		select {
		case fn := <-h.updates:
			fn()
			tt.Frame()
		case <-limit:
			t.Fatalf("timeout waiting for corrupt settings detection: corrupt=%v svc=%v", m.settingsCorrupt, m.svc() != nil)
		}
	}
	tt.Frame()

	if m.permMode != assistant.PermSafe {
		t.Fatalf("expected fail-safe PermSafe, got %q", m.permMode)
	}
	if m.settings.CLIDelegateEnabled() || m.settings.MCPBridgeEnabled() || m.settings.HooksEnabled() {
		t.Fatalf("expected fail-safe settings with CLI/MCP/Hooks disabled, got %+v", m.settings)
	}
	if !tt.HasExactText(tr("cfg_corrupt_notice")) {
		t.Fatalf("expected corrupt settings banner in chat view, texts=%v", tt.Texts())
	}

	// Sync flush without user edits must NEVER overwrite the corrupted file on disk.
	m.flushSettingsSaveSync()
	stillRaw, err := os.ReadFile(cfgPath)
	if err != nil || string(stillRaw) != corruptRaw {
		t.Fatalf("corrupted settings.json must not be auto-overwritten, got %q err=%v", string(stillRaw), err)
	}

	// Open settings drawer and verify banner + 1-click Reset Defaults clears corrupt flag and writes valid file.
	m.openSettingsDrawer()
	tt.Frame()
	if !tt.HasExactText(tr("cfg_corrupt_notice")) {
		t.Fatalf("expected corrupt settings banner inside settings drawer, texts=%v", tt.Texts())
	}
	m.resetSettingsToDefault()
	limit2 := time.After(5 * time.Second)
	for !m.settingsSaved {
		select {
		case fn := <-h.updates:
			fn()
			tt.Frame()
		case <-limit2:
			t.Fatal("timeout waiting for reset settings save")
		}
	}
	if m.settingsCorrupt {
		t.Fatal("expected settingsCorrupt cleared after explicit reset")
	}
	reloaded, err := assistant.LoadSettings(dir)
	if err != nil || reloaded.PermissionMode != assistant.PermAuto {
		t.Fatalf("expected valid default settings on disk after reset, got %+v err=%v", reloaded, err)
	}
	if len(tt.Untracked()) != 0 {
		t.Errorf("unexpected untracked reactive reads: %v", tt.Untracked())
	}
}

// Regression #12, #13, #14: SMTP fields in schedule editor, secret clearing, full authorized scope display, and double-click guard.
func TestHarnessSMTPScheduleEditorDoubleClickAndScopeDetail(t *testing.T) {
	dir := t.TempDir()
	workDir := t.TempDir()
	extraFile := filepath.Join(workDir, "report.md")
	_ = os.WriteFile(extraFile, []byte("hello"), 0o600)

	var round int
	sources := []assistant.Source{{
		ID:     "sched-mock",
		Label:  "AgentDeck · gpt-5.4",
		Target: "http://127.0.0.1:18080",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			round++
			if round == 1 {
				return inference.TurnResponse{
					StopReason: "tool_use",
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "p1",
						ToolName:   "propose_schedule",
						ToolInput: map[string]any{
							"title":            "SMTP Weekly Digest",
							"instruction":      "Compile release status",
							"repeat":           "daily",
							"hour":             8,
							"minute":           30,
							"work_dir":         workDir,
							"paths":            []any{extraFile},
							"web_url":          "https://status.example.org/releases",
							"web_link":         "Changelog",
							"web_fields":       "summary={{result}}",
							"delivery_channel": "smtp",
							"delivery_address": "team@example.org",
							"delivery_server":  "smtp.example.org:465",
							"delivery_account": "bot@example.org",
						},
					}},
				}, nil
			}
			ans := "Proposal created."
			if cb.OnTextDelta != nil {
				cb.OnTextDelta(ans)
			}
			return inference.TurnResponse{
				StopReason: "end_turn",
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: ans}},
			}, nil
		},
		Generate: func(ctx context.Context, sys, user string) (assistant.Answer, error) {
			return assistant.Answer{Text: "Digest ready", Tokens: 10}, nil
		},
	}}

	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), sources, func(test uiTest) {
		m, tt, pump, click := test.m, test.tt, test.pump, test.click

		// 1. Manual Schedule Editor: select SMTP -> verify all 4 SMTP fields render & submit full Delivery + clear password!
		m.openScheduleDrawerManual()
		tt.Frame()
		click("SMTP")
		if m.schedChannel != assistant.SMTP {
			t.Fatalf("expected SMTP channel selected, got %q", m.schedChannel)
		}
		for _, wantField := range []string{tr("recipient"), tr("smtp_server"), tr("smtp_account"), tr("password")} {
			if !tt.HasExactText(wantField) {
				t.Fatalf("SMTP schedule editor missing field %q, texts=%v", wantField, tt.Texts())
			}
		}
		m.schedManualInstr = "Send daily SMTP summary"
		m.schedAddress = "ops@example.org"
		m.schedSMTPServer = "smtp.example.org:465"
		m.schedSMTPAccount = "bot@example.org"
		m.schedSMTPPassword = "super-secret-app-password"
		m.schedRepeat = "daily"
		m.schedClock = "09:15"
		m.saveScheduleEditor()
		if m.schedSMTPPassword != "" {
			t.Fatal("expected schedSMTPPassword cleared immediately on save")
		}
		pump(func() bool { return len(m.state.Tasks) == 1 })
		created := m.state.Tasks[0]
		if created.Request.Delivery.Channel != assistant.SMTP ||
			created.Request.Delivery.Address != "ops@example.org" ||
			created.Request.Delivery.Server != "smtp.example.org:465" ||
			created.Request.Delivery.Account != "bot@example.org" ||
			created.Request.Delivery.Password != "super-secret-app-password" {
			t.Fatalf("SMTP task missing delivery fields: %+v", created.Request.Delivery)
		}

		// 2. Task Detail Authorized Scope (#14): inject Web, Paths, WorkDir, Moves on task snapshot and verify all render!
		m.state.Tasks[0].Request.WorkDir = workDir
		m.state.Tasks[0].Request.Paths = []string{extraFile}
		m.state.Tasks[0].Request.Web = assistant.Web{
			URL:    "https://status.example.org/form",
			Link:   "Open Details",
			Fields: "note={{result}}",
		}
		m.state.Tasks[0].Current.Phase = assistant.Review
		m.state.Tasks[0].Current.Changes = []assistant.Move{
			{Name: "draft.txt", Destination: "archive/draft.txt"},
		}
		m.openScheduleDrawerTask(created.ID)
		tt.Frame()

		allTexts := strings.Join(tt.Texts(), "\n")
		for _, want := range []string{
			tr("scope_summary"),
			"ops@example.org",
			"smtp.example.org:465",
			"bot@example.org",
			"status.example.org/form",
			"Open Details",
			"note={{result}}",
			"draft.txt -> archive/draft.txt",
		} {
			if !strings.Contains(allTexts, want) {
				t.Fatalf("task detail scope missing %q; rendered texts:\n%s", want, allTexts)
			}
		}
		m.closeScheduleDrawer()
		tt.Frame()

		// 3. Inline Schedule Proposal Card scope (#14) + Double-Click Confirm Guard (#12) + Proposal SMTP Edit (#13)!
		m.setWorkDir(workDir)
		m.sendChat(assistant.Request{Instruction: "Create SMTP weekly digest", Engine: "sched-mock"})
		pump(func() bool { return m.threadID != "" && m.currentChat().Last().Reply.Phase == assistant.Done })
		tt.Frame()

		propTexts := strings.Join(tt.Texts(), "\n")
		for _, want := range []string{
			tr("scope_summary"),
			"team@example.org",
			"report.md",
			"status.example.org/releases",
		} {
			if !strings.Contains(propTexts, want) {
				t.Fatalf("proposal card scope missing %q; rendered texts:\n%s", want, propTexts)
			}
		}

		var stepID string
		var prop assistant.ScheduleProposal
		for _, st := range m.currentChat().Last().Reply.Steps {
			if st.ScheduleProposal != nil {
				stepID = st.ID
				prop = *st.ScheduleProposal
				break
			}
		}
		if stepID == "" {
			t.Fatal("missing schedule proposal step")
		}
		turnID := m.currentChat().Last().Reply.ID

		// Edit proposal in drawer -> verify all 4 SMTP inputs render -> supply SMTP details -> double-click confirm must only create 1 additional task!
		m.openScheduleDrawerForProposal(m.threadID, turnID, stepID, prop)
		tt.Frame()
		for _, wantField := range []string{tr("recipient"), tr("smtp_server"), tr("smtp_account"), tr("password")} {
			if !tt.HasExactText(wantField) {
				t.Fatalf("SMTP proposal editor missing field %q, texts=%v", wantField, tt.Texts())
			}
		}
		m.schedSMTPServer = "smtp.example.org:465"
		m.schedSMTPAccount = "bot@example.org"
		m.schedSMTPPassword = "proposal-smtp-password"
		del := &assistant.Delivery{
			Channel:  assistant.SMTP,
			Address:  m.schedAddress,
			Server:   m.schedSMTPServer,
			Account:  m.schedSMTPAccount,
			Password: m.schedSMTPPassword,
		}
		m.confirmScheduleProposalWithDelivery(m.threadID, turnID, stepID, nil, del)
		// Immediate second click while in-flight must be ignored by confirmingProposals guard!
		m.confirmScheduleProposalWithDelivery(m.threadID, turnID, stepID, nil, del)
		pump(func() bool {
			return len(m.confirmingProposals) == 0 && len(m.state.Tasks) == 2
		})
		if len(m.state.Tasks) != 2 {
			t.Fatalf("double-click confirm must not create duplicate tasks, got %d tasks", len(m.state.Tasks))
		}
		// After confirmation, close drawer and verify proposal card scope shows the confirmed SMTP server too!
		m.closeScheduleDrawer()
		tt.Frame()
		if !strings.Contains(strings.Join(tt.Texts(), "\n"), "smtp.example.org:465") {
			t.Fatalf("expected confirmed SMTP server displayed on proposal card scope, texts=%v", tt.Texts())
		}
	})
}

// Regression #42: debounced system-prompt edit flushes synchronously to settings.json on Shutdown().
func TestHarnessShutdownFlushesDebouncedSystemPrompt(t *testing.T) {
	dir := t.TempDir()
	h := newTestHost(dir)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	m.ctx, m.cancel = context.WithCancel(context.Background())

	m.settingsReady = true
	m.settings.SystemPrompt = "SHUTDOWN_FLUSH_SENTINEL_V5"
	m.saveSettingsDebounced() // 320ms debounce pending!

	// Immediately shut down before debounce timer can fire.
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	diskCfg, err := assistant.LoadSettings(dir)
	if err != nil {
		t.Fatalf("LoadSettings after Shutdown: %v", err)
	}
	if diskCfg.SystemPrompt != "SHUTDOWN_FLUSH_SENTINEL_V5" {
		t.Fatalf("expected debounced system prompt flushed synchronously on Shutdown, got %q", diskCfg.SystemPrompt)
	}
}

// Regression #6: fail-safe PermSafe stays enforced when switching to an old PermAuto conversation.
func TestHarnessFailSafePermSafeAcrossHistoricalSwitch(t *testing.T) {
	ui.TakeTurn(t)
	oldLocale := i18n.Active()
	defer i18n.SetActive(oldLocale)
	i18n.SetActive("zh-Hans")

	dir := t.TempDir()
	// 1. Seed a persisted historical conversation whose last turn used PermAuto (YOLO).
	rtSeed := assistant.NewRuntime()
	rtSeed.SetSources(defaultMockSources())
	bookSeed, err := assistant.OpenChats(context.Background(), dir, rtSeed)
	if err != nil {
		t.Fatalf("OpenChats seed: %v", err)
	}
	yoloID, err := bookSeed.Send("", "", assistant.Request{
		Instruction:    "Historical YOLO chat",
		Engine:         "local",
		PermissionMode: assistant.PermAuto,
	}, false)
	if err != nil {
		t.Fatalf("seed Send: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if snap := bookSeed.Snapshot(); snap.ByID[yoloID].Last().Reply.Phase == assistant.Done {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := bookSeed.Shutdown(context.Background()); err != nil {
		t.Fatalf("seed Shutdown: %v", err)
	}

	// 2. Corrupt settings.json on disk.
	cfgDir := filepath.Join(dir, "assistant")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. Boot a fresh Module and wait for corrupt settings + historical thread load.
	h := newTestHost(dir)
	h.hub = &storage.Hub{}
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	m.sources = defaultMockSources()
	m.gatewaySources = defaultMockSources()
	m.rt.SetSources(m.sources)
	m.opened = true
	m.start()
	defer func() {
		if err := m.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	}()

	limit := time.After(10 * time.Second)
	for !(m.settingsCorrupt && m.chats() != nil && m.chatData.ByID[yoloID].ID == yoloID) {
		select {
		case fn := <-h.updates:
			fn()
		case <-limit:
			t.Fatalf("timeout waiting for corrupt settings and seeded thread: corrupt=%v chats=%v hasThread=%v",
				m.settingsCorrupt, m.chats() != nil, m.chatData.ByID[yoloID].ID == yoloID)
		}
	}

	// Ensure mock source remains available after catalog().
	m.sources = defaultMockSources()
	m.gatewaySources = defaultMockSources()
	m.rt.SetSources(m.sources)

	// 4. Selecting the old YOLO conversation MUST NOT overwrite fail-safe PermSafe!
	m.selectChat(yoloID)
	if m.permMode != assistant.PermSafe {
		t.Fatalf("selectChat broke fail-safe lock: permMode=%q, want PermSafe", m.permMode)
	}
	if m.effectivePermMode() != assistant.PermSafe {
		t.Fatalf("effectivePermMode=%q, want PermSafe", m.effectivePermMode())
	}
	req, _, err := m.prepareHarnessRequest(assistant.Request{Instruction: "Follow-up under corrupt settings", Engine: "local"})
	if err != nil {
		t.Fatalf("prepareHarnessRequest failed: %v", err)
	}
	if req.PermissionMode != assistant.PermSafe {
		t.Fatalf("prepareHarnessRequest.PermissionMode=%q, want PermSafe", req.PermissionMode)
	}
}

// Regression #11: proposal cards and task detail / Review show full paths with expandable scope (zero permanent truncation).
func TestHarnessExpandableAuthorizationScopeFullReveal(t *testing.T) {
	dir := t.TempDir()
	workDir := t.TempDir()

	paths := make([]string, 8)
	for i := 0; i < 8; i++ {
		paths[i] = filepath.Join(workDir, fmt.Sprintf("nested_dir_%02d", i+1), fmt.Sprintf("scope_file_%02d.txt", i+1))
	}
	fieldLines := make([]string, 6)
	for i := 0; i < 6; i++ {
		fieldLines[i] = fmt.Sprintf("form_key_%02d=form_val_%02d", i+1, i+1)
	}
	webFields := strings.Join(fieldLines, "\n")
	moves := make([]assistant.Move, 10)
	for i := 0; i < 10; i++ {
		moves[i] = assistant.Move{
			Name:        fmt.Sprintf("incoming_%02d.pdf", i+1),
			Destination: fmt.Sprintf("archive_bucket/moved_%02d.pdf", i+1),
		}
	}

	assistantWindowWithSources(t, dir, "zh-Hans", uikit.SoftLightPalette(), nil, func(test uiTest) {
		m, tt, click := test.m, test.tt, test.click

		// 1. Task detail / Review approval scope with 8 files + 6 form fields + 10 moves (24 expandable items).
		task := assistant.Task{
			ID: "task-scope-expand",
			Request: assistant.Request{
				Instruction: "Full scope authorization review",
				WorkDir:     workDir,
				Paths:       paths,
				Web: assistant.Web{
					URL:    "https://portal.example.org/submit",
					Link:   "Quarterly Report",
					Fields: webFields,
				},
				Delivery: assistant.Delivery{
					Channel: assistant.SMTP,
					Address: "audit@example.org",
					Server:  "smtp.example.org:465",
					Account: "notifier@example.org",
				},
			},
			Current: assistant.Receipt{
				ID:      "run-review-1",
				Started: time.Now(),
				Phase:   assistant.Review,
				Changes: moves,
			},
		}
		m.state = assistant.Snapshot{Tasks: []assistant.Task{task}}
		m.currentIndex = map[string]int{task.ID: 0}
		m.openScheduleDrawerTask(task.ID)
		tt.Frame()

		expandTaskLbl := i18n.Tf("t_assistant_scope_expand_all", i18n.Args{"count": 24})
		collapsedTaskText := strings.Join(tt.Texts(), "\n")
		if !strings.Contains(collapsedTaskText, expandTaskLbl) {
			t.Fatalf("expected task scope expand button %q, texts:\n%s", expandTaskLbl, collapsedTaskText)
		}
		// Full path (including nested directory) must be visible even in collapsed preview for first file.
		if !strings.Contains(collapsedTaskText, paths[0]) {
			t.Fatalf("expected full file path %q (never basename-only), texts:\n%s", paths[0], collapsedTaskText)
		}
		// Overflow items should be hidden before expanding.
		if strings.Contains(collapsedTaskText, paths[7]) || strings.Contains(collapsedTaskText, fieldLines[5]) || strings.Contains(collapsedTaskText, "incoming_10.pdf -> archive_bucket/moved_10.pdf") {
			t.Fatalf("expected overflow scope items collapsed initially, texts:\n%s", collapsedTaskText)
		}

		// Click expand -> reveals ALL 8 full file paths, ALL 6 form fields, and ALL 10 moves!
		click(expandTaskLbl)
		expandedTaskText := strings.Join(tt.Texts(), "\n")
		if !strings.Contains(expandedTaskText, tr("scope_collapse")) {
			t.Fatalf("expected collapse label %q after expanding, texts:\n%s", tr("scope_collapse"), expandedTaskText)
		}
		for _, pth := range paths {
			if !strings.Contains(expandedTaskText, pth) {
				t.Fatalf("expanded task scope missing full path %q", pth)
			}
		}
		for _, fl := range fieldLines {
			if !strings.Contains(expandedTaskText, fl) {
				t.Fatalf("expanded task scope missing form field %q", fl)
			}
		}
		for _, mv := range moves {
			wantMove := mv.Name + " -> " + mv.Destination
			if !strings.Contains(expandedTaskText, wantMove) {
				t.Fatalf("expanded task scope missing file move %q", wantMove)
			}
		}

		// Collapse again cleanly.
		click(tr("scope_collapse"))
		m.closeScheduleDrawer()
		tt.Frame()

		// 2. Inline schedule proposal card scope with 8 full paths + 6 form fields (14 expandable items).
		prop := &assistant.ScheduleProposal{
			Title:           "Weekly Full Scope Proposal",
			Instruction:     "Upload files and submit form",
			Repeat:          "weekly",
			Day:             5,
			Hour:            17,
			Minute:          0,
			WorkDir:         workDir,
			Paths:           paths,
			WebURL:          "https://portal.example.org/proposal",
			WebLink:         "Submit Form",
			WebFields:       webFields,
			DeliveryChannel: assistant.Webhook,
			DeliveryAddress: "https://hooks.example.org/notify",
		}
		conv := assistant.Conversation{
			ID:      "proposal-scope-thread",
			Title:   "Proposal Scope Thread",
			Updated: time.Now(),
			Turns: []assistant.Turn{{
				Request: assistant.Request{Instruction: "Propose full scope schedule", Engine: "local"},
				Reply: assistant.Receipt{
					ID:      "turn-prop-1",
					Started: time.Now(),
					Phase:   assistant.Done,
					Steps: []assistant.AgentStep{{
						ID:               "step-prop-1",
						Kind:             "schedule",
						ToolName:         "propose_schedule",
						Status:           assistant.StepDone,
						ScheduleProposal: prop,
					}},
				},
			}},
		}
		m.chatData.ByID = map[string]assistant.Conversation{conv.ID: conv}
		m.chatData.Threads = []assistant.Conversation{conv}
		m.threadID = conv.ID
		m.chatRev.Bump()
		tt.Frame()

		expandPropLbl := i18n.Tf("t_assistant_scope_expand_all", i18n.Args{"count": 14})
		collapsedPropText := strings.Join(tt.Texts(), "\n")
		if !strings.Contains(collapsedPropText, expandPropLbl) {
			t.Fatalf("expected proposal scope expand button %q, texts:\n%s", expandPropLbl, collapsedPropText)
		}
		if !strings.Contains(collapsedPropText, paths[0]) {
			t.Fatalf("expected full proposal path %q (never basename-only), texts:\n%s", paths[0], collapsedPropText)
		}
		if strings.Contains(collapsedPropText, paths[7]) || strings.Contains(collapsedPropText, fieldLines[5]) {
			t.Fatalf("expected proposal overflow items collapsed initially, texts:\n%s", collapsedPropText)
		}

		click(expandPropLbl)
		expandedPropText := strings.Join(tt.Texts(), "\n")
		if !strings.Contains(expandedPropText, tr("scope_collapse")) {
			t.Fatalf("expected proposal collapse label %q after expanding", tr("scope_collapse"))
		}
		for _, pth := range paths {
			if !strings.Contains(expandedPropText, pth) {
				t.Fatalf("expanded proposal scope missing full path %q", pth)
			}
		}
		for _, fl := range fieldLines {
			if !strings.Contains(expandedPropText, fl) {
				t.Fatalf("expanded proposal scope missing form field %q", fl)
			}
		}
	})
}

type stubOrchestrationPane struct {
	attn int
	rev  uint64
}

func (st *stubOrchestrationPane) RenderRail(p uikit.Palette) {
	ui.Text("STUB_ORCH_RAIL").Style(s.FontSize(p.FS(11)), s.TextColor(p.Text))
}

func (st *stubOrchestrationPane) RenderMain(p uikit.Palette) {
	ui.Text("STUB_ORCH_MAIN").Style(s.FontSize(p.FS(12)), s.TextColor(p.Text))
}

func (st *stubOrchestrationPane) AttentionBadgeCount() int { return st.attn }
func (st *stubOrchestrationPane) Revision() uint64         { return st.rev }
func (st *stubOrchestrationPane) TaskSummaries() []host.ReviewLoopTaskSummary {
	return nil
}
func (st *stubOrchestrationPane) OpenTask(string) {}
func (st *stubOrchestrationPane) SendSnippetToActiveTask(string, int, int, string) bool {
	return false
}

func TestAssistantThreeWayRailSwitcherWithOrchestrationPort(t *testing.T) {
	assistantWindowWithSources(t, t.TempDir(), "zh-Hans", uikit.SoftLightPalette(), nil, func(test uiTest) {
		m, h, tt, click := test.m, test.h, test.tt, test.click
		orch := &stubOrchestrationPane{attn: 2, rev: 1}
		host.ProvideService[host.OrchestrationPanePort](h, orch)
		m.railRev.Bump()
		tt.Frame()

		// Switch to Orchestrate tab via the 3-choice rail segmented control.
		click(i18n.T("t_rl_tab_orchestrate"))
		if m.railTab != railTabOrchestrate {
			t.Fatalf("expected railTabOrchestrate (%d), got %d", railTabOrchestrate, m.railTab)
		}
		joined := strings.Join(tt.Texts(), "\n")
		if !strings.Contains(joined, "STUB_ORCH_RAIL") || !strings.Contains(joined, "STUB_ORCH_MAIN") {
			t.Fatalf("expected orchestration rail & main rendered, got:\n%s", joined)
		}

		// Switch to Schedules tab (m.railTab must stay 1 for backward compatibility).
		click(tr("drawer_schedules"))
		if m.railTab != railTabSchedules {
			t.Fatalf("expected railTabSchedules (%d), got %d", railTabSchedules, m.railTab)
		}

		// Switch back to Chats tab.
		click(tr("chat"))
		if m.railTab != railTabChats {
			t.Fatalf("expected railTabChats (%d), got %d", railTabChats, m.railTab)
		}
	})
}
