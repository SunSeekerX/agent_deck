package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/sessions"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func buildClaudeJSONLConversation(sessionID string, pairs int, extraAssistantText string) string {
	var b strings.Builder
	base := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	for i := 0; i < pairs; i++ {
		tsU := base.Add(time.Duration(i*10) * time.Second).Format(time.RFC3339)
		tsA := base.Add(time.Duration(i*10+4) * time.Second).Format(time.RFC3339)
		fmt.Fprintf(&b, `{"type":"user","uuid":"u%d","sessionId":%q,"cwd":"D:/code/ssx/agent_deck","timestamp":%q,"message":{"role":"user","content":"Question turn %d: please analyze reader scroll preservation and export freshness in detail."}}`+"\n", i+1, sessionID, tsU, i+1)
		fmt.Fprintf(&b, `{"type":"assistant","uuid":"a%d","sessionId":%q,"timestamp":%q,"message":{"role":"assistant","model":"claude-sonnet-4-5","stop_reason":"end_turn","content":[{"type":"text","text":"Answer turn %d: verified incremental detail reload keeps the current viewport anchor intact while appending newly flushed messages."}]}}`+"\n", i+1, sessionID, tsA, i+1)
	}
	if extraAssistantText != "" {
		tsU := base.Add(time.Duration(pairs*10) * time.Second).Format(time.RFC3339)
		tsA := base.Add(time.Duration(pairs*10+4) * time.Second).Format(time.RFC3339)
		fmt.Fprintf(&b, `{"type":"user","uuid":"u_extra","sessionId":%q,"cwd":"D:/code/ssx/agent_deck","timestamp":%q,"message":{"role":"user","content":"Follow up question after refresh"}}`+"\n", sessionID, tsU)
		fmt.Fprintf(&b, `{"type":"assistant","uuid":"a_extra","sessionId":%q,"timestamp":%q,"message":{"role":"assistant","model":"claude-sonnet-4-5","stop_reason":"end_turn","content":[{"type":"text","text":%q}]}}`+"\n", sessionID, tsA, extraAssistantText)
	}
	return b.String()
}

func detailContainsText(d *sessions.SessionDetail, needle string) bool {
	if d == nil {
		return false
	}
	for _, msg := range d.Messages {
		if strings.Contains(msg.PlainText, needle) {
			return true
		}
		for _, blk := range msg.Blocks {
			if strings.Contains(blk.Text, needle) {
				return true
			}
		}
	}
	return false
}

func TestOpenSessionRefreshUpdatesDetailPreservesScrollAndFreshExports(t *testing.T) {
	ui.TakeTurn(t)
	tmp := t.TempDir()
	exportDir := filepath.Join(tmp, "exports")
	srcPath := filepath.Join(tmp, "live_refresh.jsonl")

	v1Raw := buildClaudeJSONLConversation("live-1", 10, "")
	if err := os.WriteFile(srcPath, []byte(v1Raw), 0o644); err != nil {
		t.Fatalf("write v1 jsonl: %v", err)
	}
	fi1, err := os.Stat(srcPath)
	if err != nil {
		t.Fatalf("stat v1: %v", err)
	}

	st, err := sessions.OpenStore(":memory:")
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	metaV1 := sessions.SessionMeta{
		Key:          "windows:claude:live-1",
		AgentID:      "claude",
		AgentName:    "Claude Code",
		EnvID:        "windows",
		EnvLabel:     "Windows 11",
		SessionID:    "live-1",
		Title:        "Live refresh conversation",
		ProjectDir:   `D:\code\ssx\agent_deck`,
		LastActiveAt: fi1.ModTime().UnixMilli(),
		SourcePath:   srcPath,
		SourceSize:   fi1.Size(),
		SourceMtime:  fi1.ModTime().UnixMilli(),
		Format:       "jsonl",
	}
	if err := st.UpsertSessions([]sessions.SessionMeta{metaV1}); err != nil {
		t.Fatalf("UpsertSessions v1: %v", err)
	}

	h := newStubSessionsHost(false)
	h.dataDir = tmp
	m := New()
	m.exportDirOverride = exportDir
	m.SetStore(st)
	h.UpdateUI(func() {
		if err := m.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
	})
	defer func() {
		h.UpdateUI(func() { _ = m.Shutdown(context.Background()) })
	}()

	// Mount headless UI and wait for initial v1 detail to finish loading.
	pal := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.Render(pal)
		})
	}, 1080, 680)
	defer tt.Close()

	waitUntil := func(timeout time.Duration, pred func() bool) bool {
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			ok := false
			h.UpdateUI(func() { ok = pred() })
			if ok {
				return true
			}
			time.Sleep(15 * time.Millisecond)
		}
		return false
	}

	if !waitUntil(3*time.Second, func() bool {
		return m.CurrentDetail() != nil && len(m.CurrentDetail().Messages) == 20
	}) {
		t.Fatalf("timed out waiting for v1 detail load, cur=%+v", m.CurrentDetail())
	}
	tt.Frame()
	if m.msgList == nil || !m.msgList.Valid() {
		t.Fatal("expected mounted msgList after v1 detail load")
	}

	// Scroll down into the middle of the conversation and set activeTurnIdx.
	m.activeTurnIdx = 4
	m.msgList.ScrollTo(10, style.Start)
	tt.Frame()
	firstBefore, _ := m.msgList.Visible()
	if firstBefore == 0 {
		t.Fatalf("expected message list scrolled past top before refresh, got firstVisible=%d", firstBefore)
	}

	// Capture the stale v1 snapshot before refreshing to v2.
	staleSnap := *m.CurrentDetail()
	if detailContainsText(&staleSnap, "FRESH_APPENDED_MESSAGE_9911") {
		t.Fatal("unexpected fresh marker in v1 snapshot")
	}

	// Append new messages to the same file and update source version while keeping the same Key.
	v2Raw := buildClaudeJSONLConversation("live-1", 10, "FRESH_APPENDED_MESSAGE_9911 arrived after refresh")
	if err := os.WriteFile(srcPath, []byte(v2Raw), 0o644); err != nil {
		t.Fatalf("write v2 jsonl: %v", err)
	}
	futureTime := fi1.ModTime().Add(2 * time.Second)
	_ = os.Chtimes(srcPath, futureTime, futureTime)
	fi2, err := os.Stat(srcPath)
	if err != nil {
		t.Fatalf("stat v2: %v", err)
	}
	metaV2 := metaV1
	metaV2.SourceSize = fi2.Size()
	metaV2.SourceMtime = fi2.ModTime().UnixMilli()
	metaV2.LastActiveAt = fi2.ModTime().UnixMilli()
	if err := st.UpsertSessions([]sessions.SessionMeta{metaV2}); err != nil {
		t.Fatalf("UpsertSessions v2: %v", err)
	}

	// Refresh list metadata with same Key and new source version: must trigger seamless reload without blanking detail.
	var clearedDetailDuringRefresh bool
	h.UpdateUI(func() {
		m.SetSessions([]sessions.SessionMeta{metaV2})
		clearedDetailDuringRefresh = (m.sessionDetail == nil || m.sessionLoading)
	})
	if clearedDetailDuringRefresh {
		t.Fatal("same-key refresh should keep existing detail mounted (sessionDetail!=nil, sessionLoading==false) to preserve scroll position")
	}

	if !waitUntil(3*time.Second, func() bool {
		return detailContainsText(m.CurrentDetail(), "FRESH_APPENDED_MESSAGE_9911")
	}) {
		t.Fatalf("expected open session detail to auto-refresh to v2, got msgs=%d", len(m.CurrentDetail().Messages))
	}
	tt.Frame()

	firstAfter, _ := m.msgList.Visible()
	if firstAfter == 0 {
		t.Fatalf("expected scroll position preserved after seamless refresh (before=%d, after=%d)", firstBefore, firstAfter)
	}
	if m.activeTurnIdx != 4 {
		t.Fatalf("expected activeTurnIdx preserved across same-key refresh, got %d want 4", m.activeTurnIdx)
	}

	// Exporting Markdown / JSON or triggering Handoff / ExtractRuleSkill with the STALE v1 detail
	// must verify source version and reload v2 before exporting or navigating.
	h.UpdateUI(func() {
		m.exportSessionMarkdown(staleSnap)
		m.exportSessionJSON(staleSnap)
	})
	mdPath := filepath.Join(exportDir, "session_claude_live-1.md")
	jsonPath := filepath.Join(exportDir, "session_claude_live-1.json")
	if !waitUntil(3*time.Second, func() bool {
		_, e1 := os.Stat(mdPath)
		_, e2 := os.Stat(jsonPath)
		return e1 == nil && e2 == nil
	}) {
		t.Fatalf("timed out waiting for exported md/json files in %s", exportDir)
	}
	mdBytes, err := os.ReadFile(mdPath)
	if err != nil || !strings.Contains(string(mdBytes), "FRESH_APPENDED_MESSAGE_9911") {
		t.Fatalf("exported Markdown missed refreshed message (err=%v, len=%d)", err, len(mdBytes))
	}
	jsonBytes, err := os.ReadFile(jsonPath)
	if err != nil || !strings.Contains(string(jsonBytes), "FRESH_APPENDED_MESSAGE_9911") {
		t.Fatalf("exported JSON missed refreshed message (err=%v, len=%d)", err, len(jsonBytes))
	}
	var decoded sessions.SessionDetail
	if err := json.Unmarshal(jsonBytes, &decoded); err != nil || !detailContainsText(&decoded, "FRESH_APPENDED_MESSAGE_9911") {
		t.Fatalf("exported JSON payload invalid or stale: err=%v", err)
	}

	h.UpdateUI(func() {
		h.navTarget = ""
		h.navPayload = nil
		m.HandoffToChat(&staleSnap)
	})
	if !waitUntil(3*time.Second, func() bool {
		det, ok := h.navPayload.(*model.SessionDetail)
		return h.navTarget == host.ModuleChat && ok && detailContainsText(det, "FRESH_APPENDED_MESSAGE_9911")
	}) {
		t.Fatalf("HandoffToChat used stale snapshot: target=%q payload=%#v", h.navTarget, h.navPayload)
	}

	h.UpdateUI(func() {
		h.navTarget = ""
		h.navPayload = nil
		m.ExtractRuleSkillToChat(&staleSnap)
	})
	if !waitUntil(3*time.Second, func() bool {
		mp, ok := h.navPayload.(map[string]any)
		if !ok {
			return false
		}
		det, ok := mp["detail"].(*model.SessionDetail)
		return h.navTarget == host.ModuleChat && ok && detailContainsText(det, "FRESH_APPENDED_MESSAGE_9911")
	}) {
		t.Fatalf("ExtractRuleSkillToChat used stale snapshot: target=%q payload=%#v", h.navTarget, h.navPayload)
	}

	// Verify LatestRunner discards late older-generation detail callbacks.
	releaseOld := make(chan struct{})
	oldStarted := make(chan struct{})
	m.loadDetailFn = func(meta sessions.SessionMeta, _ *sessions.Store, _ bool) (sessions.SessionDetail, error) {
		if meta.SourceSize == 111 {
			close(oldStarted)
			<-releaseOld
			return sessions.SessionDetail{
				Meta:     meta,
				Messages: []sessions.SessionMessage{{ID: "old", Role: "assistant", PlainText: "LATE_OLD_CALLBACK"}},
			}, nil
		}
		return sessions.SessionDetail{
			Meta:     meta,
			Messages: []sessions.SessionMessage{{ID: "new", Role: "assistant", PlainText: "WINNING_NEW_CALLBACK"}},
		}, nil
	}

	metaOld := metaV2
	metaOld.SourceSize = 111
	metaOld.SourceMtime = metaV2.SourceMtime + 100
	metaNew := metaV2
	metaNew.SourceSize = 222
	metaNew.SourceMtime = metaV2.SourceMtime + 200

	h.UpdateUI(func() { m.SetSessions([]sessions.SessionMeta{metaOld}) })
	<-oldStarted
	h.UpdateUI(func() { m.SetSessions([]sessions.SessionMeta{metaNew}) })
	if !waitUntil(3*time.Second, func() bool {
		return detailContainsText(m.CurrentDetail(), "WINNING_NEW_CALLBACK")
	}) {
		t.Fatal("expected newer detail load to complete first")
	}
	close(releaseOld)
	time.Sleep(60 * time.Millisecond)
	if !detailContainsText(m.CurrentDetail(), "WINNING_NEW_CALLBACK") || detailContainsText(m.CurrentDetail(), "LATE_OLD_CALLBACK") {
		t.Fatalf("late older callback overwrote newer detail: %+v", m.CurrentDetail())
	}
}

func TestSessionsUISearchProjectAndPinnedBeyondTop200(t *testing.T) {
	st, err := sessions.OpenStore(":memory:")
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	h := newStubSessionsHost(false)
	h.dataDir = t.TempDir()

	projA := `D:\code\ui_proj_a`
	projB := `D:\code\ui_proj_b`
	baseTs := time.Now().UnixMilli()

	metas := make([]sessions.SessionMeta, 0, 210)
	items := make([]sessions.BodyIndexItem, 0, 210)
	for i := 0; i < 205; i++ {
		m := sessions.SessionMeta{
			Key:          fmt.Sprintf("windows:claude:a-%03d", i),
			AgentID:      "claude",
			AgentName:    "Claude Code",
			EnvID:        "windows",
			EnvLabel:     "Windows 11",
			SessionID:    fmt.Sprintf("a-%03d", i),
			Title:        fmt.Sprintf("Project A session %03d", i),
			ProjectDir:   projA,
			LastActiveAt: baseTs - int64(i)*1000,
			SourcePath:   filepath.Join(projA, fmt.Sprintf("a_%03d.jsonl", i)),
			SourceSize:   64,
			SourceMtime:  baseTs - int64(i),
			Format:       "jsonl",
		}
		metas = append(metas, m)
		items = append(items, sessions.BodyIndexItem{Meta: m, PlainText: "shared body keyword needle_xyz in project A"})
	}
	wantB := make(map[string]bool, 5)
	for i := 0; i < 5; i++ {
		key := fmt.Sprintf("windows:claude:b-%03d", i)
		wantB[key] = true
		m := sessions.SessionMeta{
			Key:          key,
			AgentID:      "claude",
			AgentName:    "Claude Code",
			EnvID:        "windows",
			EnvLabel:     "Windows 11",
			SessionID:    fmt.Sprintf("b-%03d", i),
			Title:        fmt.Sprintf("Project B quiet title %03d", i),
			ProjectDir:   projB,
			LastActiveAt: baseTs - int64(300+i)*1000,
			SourcePath:   filepath.Join(projB, fmt.Sprintf("b_%03d.jsonl", i)),
			SourceSize:   64,
			SourceMtime:  baseTs - int64(300+i),
			Format:       "jsonl",
		}
		metas = append(metas, m)
		items = append(items, sessions.BodyIndexItem{Meta: m, PlainText: "body only hit needle_xyz for project B"})
	}

	if err := st.UpsertSessions(metas); err != nil {
		t.Fatalf("UpsertSessions: %v", err)
	}
	if n, err := st.IndexSessionBodiesBatch(items); err != nil || n != 210 {
		t.Fatalf("IndexSessionBodiesBatch = (%d, %v)", n, err)
	}

	m := New()
	m.searchDebounce = 5 * time.Millisecond
	m.SetStore(st)
	h.UpdateUI(func() {
		if err := m.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		for k := range wantB {
			m.TogglePinSession(k)
		}
	})
	defer func() {
		h.UpdateUI(func() { _ = m.Shutdown(context.Background()) })
	}()

	waitMatches := func(wantCount int) []sessions.SessionMeta {
		deadline := time.Now().Add(3 * time.Second)
		var got []sessions.SessionMeta
		for time.Now().Before(deadline) {
			h.UpdateUI(func() { got = m.FilteredSessions() })
			if len(got) == wantCount {
				return got
			}
			time.Sleep(15 * time.Millisecond)
		}
		return got
	}

	// 1. Project B filter + body-only keyword must return all 5 project B matches.
	h.UpdateUI(func() {
		h.SetQuery("needle_xyz")
		m.SetFilters("all", "all", projB)
	})
	gotProj := waitMatches(5)
	if len(gotProj) != 5 {
		t.Fatalf("project B search returned %d hits, want 5", len(gotProj))
	}
	for _, s := range gotProj {
		if !wantB[s.Key] {
			t.Fatalf("unexpected non-project-B result: %+v", s)
		}
	}

	// 2. All projects + PinnedOnly filter + body-only keyword must return all 5 pinned matches.
	h.UpdateUI(func() {
		m.projectFilter = ""
		m.pinnedOnly = true
		m.applySessionFilterLocked()
	})
	gotPin := waitMatches(5)
	if len(gotPin) != 5 {
		t.Fatalf("pinned-only search returned %d hits, want 5", len(gotPin))
	}
	for _, s := range gotPin {
		if !wantB[s.Key] {
			t.Fatalf("unexpected unpinned result: %+v", s)
		}
	}
}

func TestFullBodyIndexingIncrementalProgressDecoupledFromDetailRev(t *testing.T) {
	tmp := t.TempDir()
	st, err := sessions.OpenStore(":memory:")
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	const totalSessions = 140
	metas := make([]sessions.SessionMeta, 0, totalSessions)
	baseTs := time.Now().UnixMilli()
	for i := 0; i < totalSessions; i++ {
		p := filepath.Join(tmp, fmt.Sprintf("batch_%03d.jsonl", i))
		raw := fmt.Sprintf(`{"type":"user","uuid":"u1","sessionId":"b-%03d","timestamp":"2026-12-12T08:00:00Z","message":{"role":"user","content":"Prompt %03d"}}`+"\n"+
			`{"type":"assistant","uuid":"a1","sessionId":"b-%03d","timestamp":"2026-12-12T08:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"Reply body %03d"}]}}`+"\n", i, i, i, i)
		if err := os.WriteFile(p, []byte(raw), 0o644); err != nil {
			t.Fatalf("write batch jsonl %d: %v", i, err)
		}
		fi, _ := os.Stat(p)
		metas = append(metas, sessions.SessionMeta{
			Key:          fmt.Sprintf("windows:claude:b-%03d", i),
			AgentID:      "claude",
			AgentName:    "Claude Code",
			EnvID:        "windows",
			EnvLabel:     "Windows 11",
			SessionID:    fmt.Sprintf("b-%03d", i),
			Title:        fmt.Sprintf("Batch Session %03d", i),
			ProjectDir:   tmp,
			LastActiveAt: baseTs - int64(i)*1000,
			SourcePath:   p,
			SourceSize:   fi.Size(),
			SourceMtime:  fi.ModTime().UnixMilli(),
			Format:       "jsonl",
		})
	}
	if err := st.UpsertSessions(metas); err != nil {
		t.Fatalf("UpsertSessions: %v", err)
	}

	h := newStubSessionsHost(false)
	h.dataDir = tmp
	m := New()
	m.bodyIndexCalibrateBatches = 16
	m.bodyIndexCalibrateInterval = 10 * time.Second
	m.SetStore(st)
	h.UpdateUI(func() {
		if err := m.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
	})
	defer func() {
		h.UpdateUI(func() { _ = m.Shutdown(context.Background()) })
	}()

	// Wait until the initially selected session detail finishes loading before starting indexing.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var ready bool
		h.UpdateUI(func() { ready = m.CurrentDetail() != nil && !m.sessionLoading })
		if ready {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if m.CurrentDetail() == nil {
		t.Fatal("expected initial detail loaded before body indexing")
	}

	detailRevBefore := m.detailRev.Peek()
	listRevBefore := m.listRev.Peek()
	progRevBefore := m.indexProgRev.Peek()
	statsCallsBefore := st.BodyIndexStatsCalls()

	m.StartFullBodyIndexingAsync()
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if !m.IsBodyIndexingRunning() && m.BodyIndexStats().Pending == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	stats := m.BodyIndexStats()
	if stats.Total != totalSessions || stats.Indexed != totalSessions || stats.Pending != 0 {
		t.Fatalf("unexpected final body index stats: %+v", stats)
	}
	if m.indexProgRev.Peek() <= progRevBefore {
		t.Fatalf("expected indexProgRev to advance during indexing: before=%d after=%d", progRevBefore, m.indexProgRev.Peek())
	}
	if m.detailRev.Peek() != detailRevBefore {
		t.Fatalf("manual full body indexing bumped detailRev (%d -> %d); must stay decoupled from active reader", detailRevBefore, m.detailRev.Peek())
	}
	if m.listRev.Peek() != listRevBefore {
		t.Fatalf("manual full body indexing bumped listRev (%d -> %d); must stay decoupled from session list", listRevBefore, m.listRev.Peek())
	}
	// 140 items in batches of 64 = 3 batches; incremental updates should only run BodyIndexStats at start + final calibration (<=2).
	if calls := st.BodyIndexStatsCalls() - statsCallsBefore; calls > 2 {
		t.Fatalf("expected <=2 BodyIndexStats full-table aggregations for 3 batches (start + end), got %d", calls)
	}
}

func TestSessionsContentFirstReaderLayoutA3At1080x680LargeFont(t *testing.T) {
	ui.TakeTurn(t)
	prevLocale := i18n.Active()
	t.Cleanup(func() { i18n.SetActive(prevLocale) })

	outDir := strings.TrimSpace(os.Getenv("CAPTURE_SESSIONS_A3_DIR"))
	if outDir != "" {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatalf("mkdir capture dir: %v", err)
		}
	}

	cases := []struct {
		name     string
		locale   string
		shotName string
	}{
		{name: "zh_large_18", locale: "zh-Hans", shotName: "sessions_a3_large_zh.png"},
		{name: "en_large_18", locale: "en", shotName: "sessions_a3_large_en.png"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			i18n.SetActive(tc.locale)
			h := newStubSessionsHost(true)
			h.locale = tc.locale
			h.cfg.FontSize = 18

			m := New()
			if err := m.Init(h); err != nil {
				t.Fatalf("Init: %v", err)
			}
			defer func() { _ = m.Shutdown(context.Background()) }()

			pal := uikit.PaletteFor(false)
			pal.FontScale = h.cfg.EffectiveFontScale()
			pal.FontWeight = h.cfg.EffectiveFontWeight()
			fontFam := uikit.EffectiveUIFontFamilyForLocale(appcfg.FontRounded, "", tc.locale)

			const (
				winW     = 1080
				winH     = 680
				sideW    = 224
				topBarH  = 46
				statusH  = 34
				mainArea = winH - topBarH - statusH
			)

			tt := ui.NewTester(func() {
				c := ui.Current()
				c.SetMenuPresentation(ui.PopoverMenus)
				c.SetTheme(uikit.BuildUIThemeWithOptions(pal, fontFam, pal.FS(12)))
				c.Root().Lang(tc.locale).Direction(ui.LeftToRight).Style(style.Background(pal.Canvas), style.TextColor(pal.Text))
				ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
					ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Align(style.Stretch)).Children(func() {
						// Simulated expanded main console sidebar (224px + 1px border)
						ui.Column().Style(style.Width(sideW), style.NoShrink(true), style.Background(pal.NavBg), style.BorderColor(pal.NavDivider), style.BorderWidth(0, 1, 0, 0))
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
							// Simulated TopBar (46px)
							ui.Row().Style(style.Height(topBarH), style.NoShrink(true), style.Background(pal.TopBar), style.BorderColor(pal.Divider), style.BorderWidth(0, 0, 1, 0))
							ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
								m.Render(pal)
							})
						})
					})
					// Simulated StatusBar (34px)
					ui.Row().Style(style.Height(statusH), style.NoShrink(true), style.Background(pal.StatusBar), style.BorderColor(pal.Divider), style.BorderWidth(1, 0, 0, 0))
				})
			}, winW, winH)
			defer tt.Close()
			tt.SetLocale(tc.locale)
			tt.Frame()
			tt.Advance(220 * time.Millisecond)
			tt.Frame()

			if m.msgList == nil || !m.msgList.Valid() {
				t.Fatal("expected valid msgList in content-first reader layout")
			}
			msgRect := m.msgList.Bounds()
			t.Logf("[%s] 1080x680 font=18 msgList bounds: X=%.1f Y=%.1f W=%.1f H=%.1f (%.1f%% of %dpx main height)",
				tc.name, msgRect.X, msgRect.Y, msgRect.W, msgRect.H, (msgRect.H/float32(mainArea))*100, mainArea)

			if msgRect.H < 280 {
				t.Fatalf("[%s] message scroll viewport height = %.1fpx, want >= 280px", tc.name, msgRect.H)
			}
			if first, last := m.msgList.Visible(); last < first {
				t.Fatalf("[%s] expected visible messages on first screen, got Visible=(%d,%d)", tc.name, first, last)
			}
			// Verify first-screen message content is genuinely visible inside viewport.
			if msgTextRect, ok := tt.Find(i18n.T("t_demo_session_s1_m1")); !ok || msgTextRect.Y+msgTextRect.H <= msgRect.Y || msgTextRect.Y >= winH-statusH {
				t.Fatalf("[%s] expected first message body visible on first screen, ok=%v rect=%+v", tc.name, ok, msgTextRect)
			}

			if outDir != "" {
				if img := tt.Image(); img != nil {
					if f, err := os.Create(filepath.Join(outDir, tc.shotName)); err == nil {
						_ = png.Encode(f, img)
						_ = f.Close()
					}
				}
			}

			// 1. Focus Reader toggle hides left rail and gives detail pane full width.
			widthBefore := msgRect.W
			focusRect, ok := tt.Find(i18n.T("t_sessions_action_focus_reader"))
			if !ok {
				t.Fatalf("[%s] focus reader button not found", tc.name)
			}
			tt.ClickAt(ui.Point{X: focusRect.X + focusRect.W/2, Y: focusRect.Y + focusRect.H/2})
			tt.Frame()
			if !m.readerFocusMode {
				t.Fatalf("[%s] expected readerFocusMode=true after clicking Focus button", tc.name)
			}
			widthFocused := m.msgList.Bounds().W
			if widthFocused < widthBefore+250 {
				t.Fatalf("[%s] expected full-width reader expansion: before=%.1f focused=%.1f", tc.name, widthBefore, widthFocused)
			}
			showListRect, ok := tt.Find(i18n.T("t_sessions_action_show_list"))
			if !ok {
				t.Fatalf("[%s] Show List toggle button not found in focus mode", tc.name)
			}
			tt.ClickAt(ui.Point{X: showListRect.X + showListRect.W/2, Y: showListRect.Y + showListRect.H/2})
			tt.Frame()
			if m.readerFocusMode {
				t.Fatalf("[%s] expected readerFocusMode=false after clicking Show List", tc.name)
			}

			// 2. Collapsible Details toggle expands metadata (Session ID / Resume Cmd) and collapses cleanly.
			if _, visibleByDefault := tt.Find(i18n.T("t_sessions_meta_session_id")); visibleByDefault {
				t.Fatalf("[%s] expected Session ID metadata collapsed by default", tc.name)
			}
			detailsRect, ok := tt.Find(i18n.T("t_sessions_action_details"))
			if !ok {
				t.Fatalf("[%s] Details toggle button not found", tc.name)
			}
			tt.ClickAt(ui.Point{X: detailsRect.X + detailsRect.W/2, Y: detailsRect.Y + detailsRect.H/2})
			tt.Frame()
			if !m.detailMetaExpanded {
				t.Fatalf("[%s] expected detailMetaExpanded=true after clicking Details", tc.name)
			}
			if _, ok := tt.Find(i18n.T("t_sessions_meta_session_id")); !ok {
				t.Fatalf("[%s] expected Session ID visible when Details expanded", tc.name)
			}
			tt.ClickAt(ui.Point{X: detailsRect.X + detailsRect.W/2, Y: detailsRect.Y + detailsRect.H/2})
			tt.Frame()
			if m.detailMetaExpanded {
				t.Fatalf("[%s] expected detailMetaExpanded=false after collapsing Details", tc.name)
			}

			// 3. On-demand Search toggle expands search bar and collapses cleanly.
			if _, visibleByDefault := tt.Find(i18n.T("t_sessions_in_search_placeholder")); visibleByDefault {
				t.Fatalf("[%s] expected in-session search bar collapsed by default", tc.name)
			}
			searchBtnRect, ok := tt.Find(i18n.T("t_common_search"))
			if !ok {
				t.Fatalf("[%s] Search toggle button not found", tc.name)
			}
			tt.ClickAt(ui.Point{X: searchBtnRect.X + searchBtnRect.W/2, Y: searchBtnRect.Y + searchBtnRect.H/2})
			tt.Frame()
			if !m.detailSearchOpen {
				t.Fatalf("[%s] expected detailSearchOpen=true after clicking Search", tc.name)
			}
			if _, ok := tt.Find(i18n.T("t_sessions_in_search_placeholder")); !ok {
				t.Fatalf("[%s] expected in-session search input visible after opening Search", tc.name)
			}
			tt.ClickAt(ui.Point{X: searchBtnRect.X + searchBtnRect.W/2, Y: searchBtnRect.Y + searchBtnRect.H/2})
			tt.Frame()
			if m.detailSearchOpen {
				t.Fatalf("[%s] expected detailSearchOpen=false after collapsing Search", tc.name)
			}

			// 4. Stable PopoverMenuButton ("More") opens secondary actions and stays open when moving pointer onto menu items.
			moreRect, ok := tt.Find(i18n.T("t_sessions_action_more"))
			if !ok {
				t.Fatalf("[%s] More menu button not found", tc.name)
			}
			tt.ClickAt(ui.Point{X: moreRect.X + moreRect.W/2, Y: moreRect.Y + moreRect.H/2})
			tt.Advance(160 * time.Millisecond)
			tt.Frame()
			handoffRect, ok := tt.Find(i18n.T("t_sessions_action_handoff"))
			if !ok {
				t.Fatalf("[%s] expected Handoff item visible inside More popover menu", tc.name)
			}
			if _, ok := tt.Find(i18n.T("t_sessions_action_export_md")); !ok {
				t.Fatalf("[%s] expected Export MD item visible inside More popover menu", tc.name)
			}
			if _, ok := tt.Find(i18n.T("t_sessions_op_delete_session")); !ok {
				t.Fatalf("[%s] expected Delete session item visible inside More popover menu", tc.name)
			}
			// Move pointer off the More button onto a menu item and verify menu stays open (anchor lifetime invariant).
			tt.MoveTo(ui.Point{X: handoffRect.X + handoffRect.W/2, Y: handoffRect.Y + handoffRect.H/2})
			tt.Frame()
			if _, stillOpen := tt.Find(i18n.T("t_sessions_action_handoff")); !stillOpen {
				t.Fatalf("[%s] More popover menu closed unexpectedly when pointer moved onto menu item", tc.name)
			}

			// Zero reactivity violations across full interaction flow.
			if got := tt.Untracked(); len(got) > 0 {
				t.Fatalf("[%s] unexpected Untracked signal reads: %v", tc.name, got)
			}
			if got := tt.OwnedWrites(); len(got) > 0 {
				t.Fatalf("[%s] unexpected OwnedWrites: %v", tc.name, got)
			}
			if got := tt.StaticEffects(); len(got) > 0 {
				t.Fatalf("[%s] unexpected StaticEffects: %v", tc.name, got)
			}
		})
	}
}

func TestResolveFreshDetailRejectsLateOlderCallbackRegression(t *testing.T) {
	t.Run("shorter_rewrite_at_same_mtime", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "source.jsonl")
		if err := os.WriteFile(file, []byte("short"), 0600); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		meta := sessions.SessionMeta{Key: "rewrite", SourcePath: file, SourceSize: fi.Size(), SourceMtime: fi.ModTime().UnixMilli()}
		m := New()
		m.selectedSessionKey = meta.Key
		m.setAllSessionsLocked([]sessions.SessionMeta{meta})
		m.sessionDetail = &sessions.SessionDetail{Meta: meta}
		m.sessionDetail.Meta.SourceSize += 10
		m.loadDetailFn = func(src sessions.SessionMeta, _ *sessions.Store, _ bool) (sessions.SessionDetail, error) {
			return sessions.SessionDetail{Meta: src}, nil
		}
		done := make(chan sessions.SessionDetail, 1)
		m.resolveFreshDetail(m.sessionDetail, "", func(d sessions.SessionDetail) { done <- d })
		select {
		case got := <-done:
			if got.Meta.SourceSize != fi.Size() || m.sessionDetail.Meta.SourceSize != fi.Size() {
				t.Fatalf("expected size %d, got exported=%d displayed=%d", fi.Size(), got.Meta.SourceSize, m.sessionDetail.Meta.SourceSize)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("export timed out")
		}
	})

	t.Run("late_v2_callback_preserves_displayed_v3_and_exports_v3", func(t *testing.T) {
		m := New()
		old := sessions.SessionMeta{Key: "same", SourcePath: "ssh://mock/s.jsonl", SourceSize: 10, SourceMtime: 1}
		v2 := old
		v2.SourceSize = 20
		v2.SourceMtime = 2
		v3 := old
		v3.SourceSize = 30
		v3.SourceMtime = 3

		m.selectedSessionKey = old.Key
		m.setAllSessionsLocked([]sessions.SessionMeta{v2})
		m.sessionDetail = &sessions.SessionDetail{
			Meta:     old,
			Messages: []sessions.SessionMessage{{ID: "m1", PlainText: "v1-body"}},
		}

		wait := make(chan struct{})
		done := make(chan sessions.SessionDetail, 1)
		m.loadDetailFn = func(meta sessions.SessionMeta, _ *sessions.Store, _ bool) (sessions.SessionDetail, error) {
			<-wait
			return sessions.SessionDetail{
				Meta:     meta,
				Messages: []sessions.SessionMessage{{ID: "m2", PlainText: "v2-body"}},
			}, nil
		}

		m.resolveFreshDetail(m.sessionDetail, "", func(fresh sessions.SessionDetail) {
			done <- fresh
		})

		// While V2 is in flight, both the session list and displayed reader advance to V3.
		m.setAllSessionsLocked([]sessions.SessionMeta{v3})
		m.sessionDetail = &sessions.SessionDetail{
			Meta:     v3,
			Messages: []sessions.SessionMessage{{ID: "m3", PlainText: "v3-body"}},
		}
		m.detailLoadedMeta = v3
		m.detailLoadedValid = true

		close(wait)
		select {
		case exported := <-done:
			if m.sessionDetail == nil || m.sessionDetail.Meta.SourceSize != 30 || m.sessionDetail.Meta.SourceMtime != 3 {
				t.Fatalf("late V2 callback regressed displayed detail: got=%+v want size=30 mtime=3", m.sessionDetail)
			}
			if m.detailLoadedMeta.SourceSize != 30 || m.detailLoadedMeta.SourceMtime != 3 {
				t.Fatalf("late V2 callback regressed detailLoadedMeta: got=%+v", m.detailLoadedMeta)
			}
			if exported.Meta.SourceSize != 30 || exported.Meta.SourceMtime != 3 || !detailContainsText(&exported, "v3-body") {
				t.Fatalf("late V2 callback regressed exported payload: got=%+v want V3", exported)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for resolveFreshDetail callback")
		}
	})

	t.Run("late_v2_refetches_v3_when_list_advanced_and_display_still_v1", func(t *testing.T) {
		m := New()
		v1 := sessions.SessionMeta{Key: "same-retry", SourcePath: "ssh://mock/s.jsonl", SourceSize: 10, SourceMtime: 1}
		v2 := v1
		v2.SourceSize = 20
		v2.SourceMtime = 2
		v3 := v1
		v3.SourceSize = 30
		v3.SourceMtime = 3

		m.selectedSessionKey = v1.Key
		m.setAllSessionsLocked([]sessions.SessionMeta{v2})
		m.sessionDetail = &sessions.SessionDetail{
			Meta:     v1,
			Messages: []sessions.SessionMessage{{ID: "m1", PlainText: "v1-body"}},
		}

		waitV2 := make(chan struct{})
		done := make(chan sessions.SessionDetail, 1)
		m.loadDetailFn = func(meta sessions.SessionMeta, _ *sessions.Store, _ bool) (sessions.SessionDetail, error) {
			if meta.SourceSize == 20 {
				<-waitV2
				return sessions.SessionDetail{
					Meta:     meta,
					Messages: []sessions.SessionMessage{{ID: "m2", PlainText: "v2-body"}},
				}, nil
			}
			return sessions.SessionDetail{
				Meta:     meta,
				Messages: []sessions.SessionMessage{{ID: "m3", PlainText: "v3-refetched-body"}},
			}, nil
		}

		m.resolveFreshDetail(m.sessionDetail, "", func(fresh sessions.SessionDetail) {
			done <- fresh
		})

		// List metadata advances to V3 while display is still on V1 and V2 load is blocked.
		m.setAllSessionsLocked([]sessions.SessionMeta{v3})
		close(waitV2)

		select {
		case exported := <-done:
			if m.sessionDetail == nil || m.sessionDetail.Meta.SourceSize != 30 {
				t.Fatalf("expected displayed detail upgraded to V3, got=%+v", m.sessionDetail)
			}
			if exported.Meta.SourceSize != 30 || !detailContainsText(&exported, "v3-refetched-body") {
				t.Fatalf("expected exported detail re-fetched at V3, got=%+v", exported)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for V3 retry delivery")
		}
	})

	t.Run("loadSessionDetailAsync_never_overwrites_newer_displayed_v3", func(t *testing.T) {
		h := newStubSessionsHost(false)
		m := New()
		m.host = h
		v2 := sessions.SessionMeta{Key: "same-async", SourcePath: "ssh://mock/s.jsonl", SourceSize: 20, SourceMtime: 2}
		v3 := v2
		v3.SourceSize = 30
		v3.SourceMtime = 3

		m.selectedSessionKey = v2.Key
		m.setAllSessionsLocked([]sessions.SessionMeta{v2})

		started := make(chan struct{})
		release := make(chan struct{})
		m.loadDetailFn = func(meta sessions.SessionMeta, _ *sessions.Store, _ bool) (sessions.SessionDetail, error) {
			close(started)
			<-release
			return sessions.SessionDetail{
				Meta:     meta,
				Messages: []sessions.SessionMessage{{ID: "m2", PlainText: "late-v2"}},
			}, nil
		}

		h.UpdateUI(func() {
			m.loadSessionDetailAsync(v2, false, false)
		})
		<-started

		// Displayed detail advances directly to V3 (e.g., via resolveFreshDetail) while list cache still shows V2.
		h.UpdateUI(func() {
			m.sessionDetail = &sessions.SessionDetail{
				Meta:     v3,
				Messages: []sessions.SessionMessage{{ID: "m3", PlainText: "current-v3"}},
			}
			m.detailLoadedMeta = v3
			m.detailLoadedValid = true
		})

		close(release)
		time.Sleep(80 * time.Millisecond)

		var got *sessions.SessionDetail
		h.UpdateUI(func() { got = m.CurrentDetail() })
		if got == nil || got.Meta.SourceSize != 30 || !detailContainsText(got, "current-v3") {
			t.Fatalf("late loadSessionDetailAsync(V2) overwrote displayed V3: got=%+v", got)
		}
	})
}
