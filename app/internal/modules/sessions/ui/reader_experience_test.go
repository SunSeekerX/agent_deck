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

func TestSessionsReaderDialogueModeCapsuleExpandSearchAndPersistence(t *testing.T) {
	ui.TakeTurn(t)
	prevLocale := i18n.Active()
	t.Cleanup(func() { i18n.SetActive(prevLocale) })
	i18n.SetActive("zh-Hans")

	tmp := t.TempDir()
	h := newStubSessionsHost(false)
	h.locale = "zh-Hans"
	h.dataDir = tmp

	meta1 := sessions.SessionMeta{
		Key:          "windows:claude:dlg-1",
		AgentID:      "claude",
		AgentName:    "Claude Code",
		EnvID:        "windows",
		EnvLabel:     "Windows 11",
		SessionID:    "dlg-1",
		Title:        "Refactor timeout logic",
		ProjectDir:   `D:\code\ssx\agent_deck`,
		LastActiveAt: time.Now().UnixMilli(),
		Format:       "jsonl",
	}
	meta2 := sessions.SessionMeta{
		Key:          "windows:codex:dlg-2",
		AgentID:      "codex",
		AgentName:    "Codex CLI",
		EnvID:        "windows",
		EnvLabel:     "Windows 11",
		SessionID:    "dlg-2",
		Title:        "Second session check",
		ProjectDir:   `D:\code\ssx\agent_deck`,
		LastActiveAt: time.Now().UnixMilli() - 5000,
		Format:       "jsonl",
	}

	detail1 := sessions.SessionDetail{
		Meta: meta1,
		Turns: []sessions.TurnAnchor{
			{TurnID: "t1", MessageIndex: 0, Title: "Fix gateway timeout"},
			{TurnID: "t2", MessageIndex: 5, Title: "Confirm graceful shutdown"},
		},
		Messages: []sessions.SessionMessage{
			{
				ID: "u1", TurnID: "t1", Role: "user", Timestamp: meta1.LastActiveAt - 5000,
				Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: "USER_PROMPT_FIRST_TURN"}},
			},
			{
				ID: "a1", TurnID: "t1", Role: "assistant", Timestamp: meta1.LastActiveAt - 4500,
				Blocks: []sessions.SessionBlock{
					{Type: sessions.BlockThinking, Summary: "THINKING_HIDDEN_SUMMARY", Text: "THINKING_HIDDEN_BODY"},
					{
						Type: sessions.BlockToolCall, CallID: "call-edit-1", ToolName: "Edit", ToolKind: sessions.ToolEdit,
						Title: "internal/gateway/server.go", InputPreview: "INPUT_TOKEN_ALPHA",
						Diff: &sessions.DiffSummary{FilePath: "internal/gateway/server.go", Added: 12, Removed: 2},
					},
				},
			},
			{
				ID: "tr1", TurnID: "t1", Role: "tool", Timestamp: meta1.LastActiveAt - 4200,
				Blocks: []sessions.SessionBlock{
					{Type: sessions.BlockToolResult, CallID: "call-edit-1", Status: "ok", OutputPreview: "PAIRED_OUTPUT_MARKER_987", DurationMs: 55},
				},
			},
			{
				ID: "a2", TurnID: "t1", Role: "assistant", Timestamp: meta1.LastActiveAt - 3800,
				Blocks: []sessions.SessionBlock{
					{Type: sessions.BlockToolCall, CallID: "call-bash-2", ToolName: "Bash", ToolKind: sessions.ToolShell, Title: "go test ./internal/gateway/..."},
				},
			},
			{
				ID: "tr2", TurnID: "t1", Role: "tool", Timestamp: meta1.LastActiveAt - 3500,
				Blocks: []sessions.SessionBlock{
					{Type: sessions.BlockToolResult, CallID: "call-bash-2", Status: "error", OutputPreview: "UNIQUE_STDERR_BOOM_777", DurationMs: 140},
				},
			},
			{
				ID: "a3", TurnID: "t1", Role: "assistant", Timestamp: meta1.LastActiveAt - 3000,
				Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: "AGENT_FINAL_ANSWER_TURN1"}},
			},
			{
				ID: "u2", TurnID: "t2", Role: "user", Timestamp: meta1.LastActiveAt - 2000,
				Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: "USER_PROMPT_SECOND_TURN"}},
			},
			{
				ID: "a4", TurnID: "t2", Role: "assistant", Timestamp: meta1.LastActiveAt - 1000,
				Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: "AGENT_FINAL_ANSWER_TURN2"}},
			},
		},
	}
	detail2 := sessions.SessionDetail{
		Meta: meta2,
		Messages: []sessions.SessionMessage{
			{ID: "s2u1", Role: "user", Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: "Second session user"}}},
			{ID: "s2a1", Role: "assistant", Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: "Second session reply"}}},
		},
	}

	m := New()
	m.loadDetailFn = func(meta sessions.SessionMeta, _ *sessions.Store, _ bool) (sessions.SessionDetail, error) {
		if meta.Key == meta2.Key {
			return detail2, nil
		}
		return detail1, nil
	}
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	h.UpdateUI(func() {
		m.sessionDetail = &detail1
		m.selectedSessionKey = meta1.Key
		m.sessionLoading = false
		m.detailLoadedMeta = meta1
		m.detailLoadedValid = true
		m.SetSessions([]sessions.SessionMeta{meta1, meta2})
		m.detailRev.Bump()
	})

	pal := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		c.SetTheme(uikit.BuildUIThemeWithOptions(pal, uikit.EffectiveUIFontFamilyForLocale(appcfg.FontRounded, "", "zh-Hans"), pal.FS(12)))
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.Render(pal)
		})
	}, 1280, 800)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()

	// 1. Default view mode is Dialogue: user/agent dialogue visible, raw tool cards hidden, compact process capsule present.
	if m.ReaderViewMode() != sessions.ReaderViewDialogue {
		t.Fatalf("default ReaderViewMode = %q, want %q", m.ReaderViewMode(), sessions.ReaderViewDialogue)
	}
	if _, ok := tt.Find("USER_PROMPT_FIRST_TURN"); !ok {
		t.Fatal("expected first user prompt visible in default dialogue view")
	}
	if _, ok := tt.Find("AGENT_FINAL_ANSWER_TURN1"); !ok {
		t.Fatal("expected assistant text reply visible in default dialogue view")
	}
	if _, ok := tt.Find("internal/gateway/server.go"); ok {
		t.Fatal("expected tool call title hidden inside collapsed capsule by default")
	}
	pairedOutLabel := i18n.Tf("t_sessions_block_output_preview", i18n.Args{"content": "PAIRED_OUTPUT_MARKER_987"})
	stderrOutLabel := i18n.Tf("t_sessions_block_output_preview", i18n.Args{"content": "UNIQUE_STDERR_BOOM_777"})
	if _, ok := tt.Find(pairedOutLabel); ok {
		t.Fatal("expected tool output hidden by default")
	}
	capsuleText := "2 次工具 · 改 1 个文件 · 1 段思考"
	capRect, ok := tt.Find(capsuleText)
	if !ok {
		t.Fatalf("expected compact process capsule %q in dialogue view", capsuleText)
	}

	// 2. Click process capsule to expand in place, then click paired tool call to inspect paired output.
	tt.ClickAt(ui.Point{X: capRect.X + capRect.W/2, Y: capRect.Y + capRect.H/2})
	tt.Frame()
	toolRect, ok := tt.Find("internal/gateway/server.go")
	if !ok {
		t.Fatal("expected tool call visible after expanding process capsule")
	}
	tt.ClickAt(ui.Point{X: toolRect.X + toolRect.W/2, Y: toolRect.Y + toolRect.H/2})
	tt.Frame()
	if _, ok := tt.Find(pairedOutLabel); !ok {
		t.Fatal("expected paired tool output visible inside expanded tool call block")
	}
	// Collapse capsule back.
	tt.ClickAt(ui.Point{X: capRect.X + capRect.W/2, Y: capRect.Y + capRect.H/2})
	tt.Frame()
	if _, ok := tt.Find("internal/gateway/server.go"); ok {
		t.Fatal("expected tool call hidden again after collapsing process capsule")
	}

	// 3. In-session search hitting hidden tool output auto-reveals & auto-expands matched block, then restores on clear.
	h.UpdateUI(func() {
		m.detailSearchOpen = true
		m.detailSearch = "UNIQUE_STDERR_BOOM_777"
		m.detailRev.Bump()
	})
	tt.Frame()
	if _, ok := tt.Find(i18n.T("t_sessions_in_search_hit_output")); !ok {
		t.Fatal("expected Output match source badge when search hits hidden tool output")
	}
	if _, ok := tt.Find(stderrOutLabel); !ok {
		t.Fatal("expected matched tool output auto-expanded during search")
	}
	if m.ReaderViewMode() != sessions.ReaderViewDialogue {
		t.Fatal("temporary search reveal must not mutate saved ReaderViewMode")
	}
	// Clear search -> returns to clean dialogue view with process capsule collapsed.
	h.UpdateUI(func() {
		m.detailSearch = ""
		m.detailSearchOpen = false
		m.detailRev.Bump()
	})
	tt.Frame()
	if _, ok := tt.Find(stderrOutLabel); ok {
		t.Fatal("expected hidden tool output restored to hidden state after clearing search")
	}
	if _, ok := tt.Find(capsuleText); !ok {
		t.Fatal("expected compact process capsule restored after clearing search")
	}

	// 4. Switch segmented control to Full view -> persists to config and keeps paired output without standalone Tool role cards.
	fullBtnRect, ok := tt.Find(i18n.T("t_sessions_view_full"))
	if !ok {
		t.Fatal("expected Full segmented control option visible")
	}
	tt.ClickAt(ui.Point{X: fullBtnRect.X + fullBtnRect.W/2, Y: fullBtnRect.Y + fullBtnRect.H/2})
	tt.Frame()
	if m.ReaderViewMode() != sessions.ReaderViewFull {
		t.Fatalf("expected ReaderViewMode == full after clicking segmented control, got %q", m.ReaderViewMode())
	}
	if _, ok := tt.Find("internal/gateway/server.go"); !ok {
		t.Fatal("expected tool call directly visible in Full view")
	}
	if _, ok := tt.Find(i18n.T("t_sessions_role_tool")); ok {
		t.Fatal("expected paired Tool role cards absorbed into corresponding tool calls in Full view")
	}

	// 5. Switching session keeps Full mode; TOML round-trip + fresh Module.Init restores persisted Full mode.
	h.UpdateUI(func() {
		m.SelectSession(meta2)
	})
	if m.ReaderViewMode() != sessions.ReaderViewFull {
		t.Fatalf("expected ReaderViewMode preserved across session switch, got %q", m.ReaderViewMode())
	}
	cfgPath := filepath.Join(tmp, "config.toml")
	if err := appcfg.SaveAtomic(cfgPath, h.Config()); err != nil {
		t.Fatalf("SaveAtomic config: %v", err)
	}
	loaded, err := appcfg.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load config: %v", err)
	}
	hRestart := newStubSessionsHost(false)
	hRestart.cfg = loaded.Config
	hRestart.dataDir = tmp
	mRestart := New()
	if err := mRestart.Init(hRestart); err != nil {
		t.Fatalf("mRestart.Init: %v", err)
	}
	defer func() { _ = mRestart.Shutdown(context.Background()) }()
	if mRestart.ReaderViewMode() != sessions.ReaderViewFull {
		t.Fatalf("persisted ReaderViewMode after TOML reload = %q, want %q", mRestart.ReaderViewMode(), sessions.ReaderViewFull)
	}

	// 6. Zero reactivity violations across full flow.
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked signal reads: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects: %v", got)
	}
}

func TestSessionsReaderReviewFixesVirtualizationSecurityAndIsolation(t *testing.T) {
	ui.TakeTurn(t)
	prevLocale := i18n.Active()
	t.Cleanup(func() { i18n.SetActive(prevLocale) })
	i18n.SetActive("zh-Hans")

	t.Run("redacted_thinking_slash_command_summary_only_and_search_expand_isolation", func(t *testing.T) {
		h := newStubSessionsHost(false)
		h.locale = "zh-Hans"
		h.dataDir = t.TempDir()

		meta := sessions.SessionMeta{
			Key: "windows:claude:review-1", AgentID: "claude", AgentName: "Claude Code",
			EnvID: "windows", EnvLabel: "Windows 11", SessionID: "review-1", Title: "Review edge cases",
			LastActiveAt: time.Now().UnixMilli(), Format: "jsonl",
		}
		longSummary := "CODEX_LONG_SUMMARY_PREFIX_1234567890_AND_TAIL_MARKER_888"
		detail := sessions.SessionDetail{
			Meta: meta,
			Messages: []sessions.SessionMessage{
				// #3: Claude user slash command stored as Role:"user" + BlockEvent.
				{ID: "cmd1", Role: "user", Blocks: []sessions.SessionBlock{{Type: sessions.BlockEvent, Text: "/review check payment"}}},
				// #2 & #6 & #9: Redacted thinking with secret payload, summary-only thinking, and two tool calls.
				{
					ID: "a1", Role: "assistant",
					Blocks: []sessions.SessionBlock{
						{Type: sessions.BlockThinking, Redacted: true, Text: "SECRET_REDACTED_CIPHER_PAYLOAD"},
						{Type: sessions.BlockThinking, Summary: longSummary, Text: ""},
						{Type: sessions.BlockToolCall, CallID: "c1", ToolName: "Read", ToolKind: sessions.ToolRead, Title: "alpha.go", InputPreview: "ALPHA_INPUT"},
						{Type: sessions.BlockToolCall, CallID: "c2", ToolName: "Bash", ToolKind: sessions.ToolShell, Title: "beta_tool_target", InputPreview: "BETA_INPUT_TOKEN"},
					},
				},
				// #10: Pure tool plain-text message (Cursor JSONL style) must render non-empty capsule.
				{ID: "t1", Role: "tool", Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: "PURE_TOOL_PLAIN_TEXT_42"}}},
				{ID: "a2", Role: "assistant", Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: "All checks reviewed."}}},
			},
		}

		m := New()
		if err := m.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		defer func() { _ = m.Shutdown(context.Background()) }()
		h.UpdateUI(func() {
			m.sessionDetail = &detail
			m.selectedSessionKey = meta.Key
			m.sessionLoading = false
			m.detailLoadedMeta = meta
			m.detailLoadedValid = true
			m.SetSessions([]sessions.SessionMeta{meta})
			// Attempt to force-expand the redacted thinking block via state map: UI must still refuse to reveal payload.
			m.expandedBlocks[fmt.Sprintf("%s-r1-b0", meta.Key)] = true
			m.detailRev.Bump()
		})

		pal := uikit.PaletteFor(false)
		tt := ui.NewTester(func() {
			c := ui.Current()
			c.SetMenuPresentation(ui.PopoverMenus)
			c.SetTheme(uikit.BuildUIThemeWithOptions(pal, uikit.EffectiveUIFontFamilyForLocale(appcfg.FontRounded, "", "zh-Hans"), pal.FS(12)))
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				m.Render(pal)
			})
		}, 1280, 800)
		defer tt.Close()
		tt.SetLocale("zh-Hans")
		tt.Frame()

		// #3: User slash command must appear directly in default Dialogue view.
		if _, ok := tt.Find("/review check payment"); !ok {
			t.Fatal("expected user slash command visible in default dialogue view")
		}
		// #2: Redacted thinking payload must NEVER appear, even when searching for it.
		h.UpdateUI(func() {
			m.detailSearchOpen = true
			m.detailSearch = "SECRET_REDACTED_CIPHER"
			m.detailRev.Bump()
		})
		tt.Frame()
		if _, ok := tt.Find("SECRET_REDACTED_CIPHER_PAYLOAD"); ok {
			t.Fatal("redacted thinking payload leaked during search")
		}

		// #6: Searching summary-only thinking block must auto-expand and display full multi-line summary text.
		h.UpdateUI(func() {
			m.detailSearch = "TAIL_MARKER_888"
			m.detailRev.Bump()
		})
		tt.Frame()
		if _, ok := tt.Find(longSummary); !ok {
			t.Fatal("expected full multi-line summary visible in expanded body for summary-only thinking block")
		}

		// #9: Toggling a filtered search block (Tool B originally at raw index 3, filtered to 0)
		// must NOT pollute m.expandedBlocks or accidentally expand Thinking(1) in Full view.
		h.UpdateUI(func() {
			m.detailSearch = "BETA_INPUT_TOKEN"
			m.detailRev.Bump()
		})
		tt.Frame()
		betaRect, ok := tt.Find("beta_tool_target")
		if !ok {
			t.Fatal("expected beta_tool_target visible in search results")
		}
		// Collapse and re-expand inside search view.
		tt.ClickAt(ui.Point{X: betaRect.X + betaRect.W/2, Y: betaRect.Y + betaRect.H/2})
		tt.Frame()
		tt.ClickAt(ui.Point{X: betaRect.X + betaRect.W/2, Y: betaRect.Y + betaRect.H/2})
		tt.Frame()

		// Clear search and switch to Full view: Thinking(1) must stay collapsed and redacted payload hidden.
		h.UpdateUI(func() {
			m.detailSearch = ""
			m.detailSearchOpen = false
			m.SetReaderViewMode(sessions.ReaderViewFull)
		})
		tt.Frame()
		if _, ok := tt.Find("SECRET_REDACTED_CIPHER_PAYLOAD"); ok {
			t.Fatal("redacted thinking payload leaked in full view")
		}
		if _, ok := tt.Find(longSummary); ok {
			t.Fatal("summary-only thinking block at index 1 was erroneously expanded by search interaction")
		}
		if m.expandedBlocks[fmt.Sprintf("%s-r1-b3", meta.Key)] {
			t.Fatal("temporary search toggle should not write into persistent expandedBlocks")
		}

		if got := tt.Untracked(); len(got) > 0 {
			t.Fatalf("unexpected Untracked reads: %v", got)
		}
		if got := tt.OwnedWrites(); len(got) > 0 {
			t.Fatalf("unexpected OwnedWrites: %v", got)
		}
		if got := tt.StaticEffects(); len(got) > 0 {
			t.Fatalf("unexpected StaticEffects: %v", got)
		}
	})

	t.Run("long_200_tool_capsule_virtualized_and_survives_live_append", func(t *testing.T) {
		h := newStubSessionsHost(false)
		h.locale = "zh-Hans"
		h.dataDir = t.TempDir()

		meta := sessions.SessionMeta{
			Key: "windows:codex:long-200", AgentID: "codex", AgentName: "Codex CLI",
			EnvID: "windows", EnvLabel: "Windows 11", SessionID: "long-200", Title: "Long tool chain",
			LastActiveAt: time.Now().UnixMilli(), SourceSize: 100, SourceMtime: 100, Format: "jsonl",
		}
		msgs := make([]sessions.SessionMessage, 0, 402)
		msgs = append(msgs, sessions.SessionMessage{
			ID: "u1", Role: "user", Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: "Run 200 checks"}},
		})
		for i := 0; i < 200; i++ {
			cid := fmt.Sprintf("call-%03d", i)
			msgs = append(msgs,
				sessions.SessionMessage{
					ID: fmt.Sprintf("a-%03d", i), Role: "assistant",
					Blocks: []sessions.SessionBlock{{Type: sessions.BlockToolCall, CallID: cid, ToolName: "Read", ToolKind: sessions.ToolRead, Title: fmt.Sprintf("file_%03d.go", i)}},
				},
				sessions.SessionMessage{
					ID: fmt.Sprintf("tr-%03d", i), Role: "tool",
					Blocks: []sessions.SessionBlock{{Type: sessions.BlockToolResult, CallID: cid, Status: "ok", OutputPreview: fmt.Sprintf("OUT_%03d", i)}},
				},
			)
		}
		detail := sessions.SessionDetail{Meta: meta, Messages: msgs}

		m := New()
		if err := m.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		defer func() { _ = m.Shutdown(context.Background()) }()
		h.UpdateUI(func() {
			m.sessionDetail = &detail
			m.selectedSessionKey = meta.Key
			m.sessionLoading = false
			m.detailLoadedMeta = meta
			m.detailLoadedValid = true
			m.SetSessions([]sessions.SessionMeta{meta})
			m.detailRev.Bump()
		})

		pal := uikit.PaletteFor(false)
		tt := ui.NewTester(func() {
			c := ui.Current()
			c.SetTheme(uikit.BuildUIThemeWithOptions(pal, uikit.EffectiveUIFontFamilyForLocale(appcfg.FontRounded, "", "zh-Hans"), pal.FS(12)))
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				m.Render(pal)
			})
		}, 1280, 800)
		defer tt.Close()
		tt.SetLocale("zh-Hans")
		tt.Frame()

		// #7: Expand 200-tool capsule -> flattened into 200 virtualized rows; only viewport rows mounted.
		capRect, ok := tt.Find("200 次工具")
		if !ok {
			t.Fatal("expected 200-tool process capsule header")
		}
		tt.ClickAt(ui.Point{X: capRect.X + capRect.W/2, Y: capRect.Y + capRect.H/2})
		tt.Frame()

		tl := m.derivedDetailTimeline(m.sessionDetail)
		if len(tl.Rows) != 202 { // u1 + capsule header + 200 flattened blocks
			t.Fatalf("expected 202 virtualized rows, got %d", len(tl.Rows))
		}
		firstVis, lastVis := m.msgList.Visible()
		mountedCount := lastVis - firstVis
		if mountedCount <= 0 || mountedCount >= 40 {
			t.Fatalf("expected virtualized viewport mounting (<40 rows out of 202), got Visible=(%d,%d) count=%d", firstVis, lastVis, mountedCount)
		}
		if _, ok := tt.Find("file_000.go"); !ok {
			t.Fatal("expected first tool row file_000.go visible in viewport")
		}
		if _, ok := tt.Find("file_199.go"); ok {
			t.Fatal("off-screen tool row file_199.go should not be mounted when scrolled at top")
		}

		// Expand file_000.go to reveal OUT_000.
		f0Rect, _ := tt.Find("file_000.go")
		tt.ClickAt(ui.Point{X: f0Rect.X + f0Rect.W/2, Y: f0Rect.Y + f0Rect.H/2})
		tt.Frame()
		out0Label := i18n.Tf("t_sessions_block_output_preview", i18n.Args{"content": "OUT_000"})
		if _, ok := tt.Find(out0Label); !ok {
			t.Fatal("expected OUT_000 visible after expanding file_000.go")
		}

		// #8: Live append tool #201 to the same active session -> capsule & file_000.go must stay expanded!
		metaV2 := meta
		metaV2.SourceSize = 200
		metaV2.SourceMtime = 200
		msgsV2 := append(append([]sessions.SessionMessage(nil), msgs...),
			sessions.SessionMessage{
				ID: "a-200", Role: "assistant",
				Blocks: []sessions.SessionBlock{{Type: sessions.BlockToolCall, CallID: "call-200", ToolName: "Read", ToolKind: sessions.ToolRead, Title: "file_200.go"}},
			},
			sessions.SessionMessage{
				ID: "tr-200", Role: "tool",
				Blocks: []sessions.SessionBlock{{Type: sessions.BlockToolResult, CallID: "call-200", Status: "ok", OutputPreview: "OUT_200"}},
			},
		)
		detailV2 := sessions.SessionDetail{Meta: metaV2, Messages: msgsV2}
		h.UpdateUI(func() {
			m.sessionDetail = &detailV2
			m.detailLoadedMeta = metaV2
			m.detailRev.Bump()
		})
		tt.Frame()

		if _, ok := tt.Find("201 次工具"); !ok {
			t.Fatal("expected updated capsule count '201 次工具' after live append")
		}
		if _, ok := tt.Find("file_000.go"); !ok {
			t.Fatal("expanded capsule collapsed unexpectedly after live append")
		}
		if _, ok := tt.Find(out0Label); !ok {
			t.Fatal("expanded tool block inside capsule collapsed unexpectedly after live append")
		}
		m.msgList.ScrollTo(151, style.Start)
		tt.Frame()
		for _, mode := range []sessions.ReaderViewMode{sessions.ReaderViewFull, sessions.ReaderViewDialogue} {
			m.SetReaderViewMode(mode)
			tt.Frame()
			if _, ok := tt.Find("file_149.go"); !ok {
				t.Fatalf("switch to %s lost the anchored tool", mode)
			}
		}
		if got := tt.Untracked(); len(got) > 0 {
			t.Fatalf("unexpected Untracked reads: %v", got)
		}
	})
}

func TestSessionDiffPathsSearchPageAndCopy(t *testing.T) {
	ui.TakeTurn(t)
	h := newStubSessionsHost(false)
	m := New()
	m.host = h
	paths := []string{"one.go", "two.go", "three.go", "four.go", "five.go", "six.go", "last.go"}
	block := sessions.SessionBlock{Type: sessions.BlockToolCall, Status: "ok", Title: "apply_patch",
		Diff: &sessions.DiffSummary{Files: paths, FilePath: "one.go (+6 files)", Preview: "truncated"}}
	meta := sessions.SessionMeta{Key: "windows:codex:paths"}
	detail := &sessions.SessionDetail{Meta: meta, Messages: []sessions.SessionMessage{{Role: "assistant", Blocks: []sessions.SessionBlock{block}}}}
	m.sessionDetail = detail
	m.selectedSessionKey = meta.Key
	m.readerViewMode = sessions.ReaderViewFull
	m.expandedBlocks[meta.Key+"-r0-b0"] = true
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.renderSessionDetailPane(uikit.PaletteFor(false))
		})
	}, 1080, 680)
	defer tt.Close()
	tt.Frame()
	click := func(label string) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %q", label)
		}
		tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
		tt.Frame()
	}
	if _, ok := tt.Find("last.go"); ok {
		t.Fatal("last path should be on the second page")
	}
	click(i18n.T("t_codews_preview_next_page"))
	if _, ok := tt.Find("last.go"); !ok {
		t.Fatal("last path missing on second page")
	}
	click(i18n.T("t_codews_preview_prev_page"))
	click(i18n.T("t_common_copy"))
	m.SetReaderViewMode(sessions.ReaderViewDialogue)
	m.detailSearch = "LAST.GO"
	m.detailRev.Bump()
	tt.Frame()
	if _, ok := tt.Find("last.go"); !ok {
		t.Fatal("path outside the preview not revealed by search")
	}
	click(i18n.T("t_common_copy"))
	if len(h.copiedTexts) != 2 || h.copiedTexts[0] != "one.go" || h.copiedTexts[1] != "last.go" {
		t.Fatalf("copied paths = %q", h.copiedTexts)
	}
}
