package ui

import (
	"path/filepath"
	"strings"
	"testing"

	termkit "agent_deck/internal/drivers/terminal/kit"
)

func TestTerminalOccupancyCoversTearOutQuakeSplitPaneAndLiveCWD(t *testing.T) {
	t.Parallel()

	h := newStubHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}

	base := t.TempDir()
	projA := filepath.Join(base, "proj_a")
	projB := filepath.Join(base, "proj_b")

	m.ws.Workspaces = []termkit.ProjectWorkspace{
		{ID: "p_a", Name: "proj_a", WindowsDir: projA},
		{ID: "p_b", Name: "proj_b", WindowsDir: projB},
	}

	// 1. 已通过 cd 离开 projA 进入 projB 的会话：虽然初始 Spec.Dir / Spec.DisplayDir / ProjectID 指向 projA，
	// 但实时 WorkDir / historyDir 已切到 projB，绝不可误判为仍占用 projA（#14）
	movedPane := &terminalPane{
		ID:      "p_moved",
		Title:   "pwsh",
		WorkDir: projB,
		Spec:    termkit.LaunchSpec{Dir: projA, DisplayDir: projA},
		Running: true,
	}
	movedPane.historyDir.Store(&projB)
	movedSess := &terminalSession{
		ID:           "sess_moved",
		ProjectID:    "p_a",
		Root:         termkit.NewLeaf("p_moved"),
		Panes:        map[string]*terminalPane{"p_moved": movedPane},
		ActivePaneID: "p_moved",
	}

	// 2. 分屏会话：p1 实时位于 projA，p2 实时位于 projB -> 应仅列出并精准剥离 p1，保留 p2（#13、A3）
	splitP1 := &terminalPane{ID: "p_split_a", Title: "api-watch", WorkDir: projA, Running: true}
	splitP2 := &terminalPane{ID: "p_split_b", Title: "other-work", WorkDir: projB, Running: true}
	splitRoot := &termkit.SplitNode{
		Axis:   termkit.SplitHorizontal,
		Ratio:  50,
		First:  termkit.NewLeaf("p_split_a"),
		Second: termkit.NewLeaf("p_split_b"),
	}
	splitSess := &terminalSession{
		ID:           "sess_split",
		CustomTitle:  "Split Workbench",
		Root:         splitRoot,
		Panes:        map[string]*terminalPane{"p_split_a": splitP1, "p_split_b": splitP2},
		ActivePaneID: "p_split_b",
	}

	// 3. 撕离独立浮窗会话（不在 m.ws.Sessions 中，仅在 m.ws.TearOutWindows 中 #12）
	tearPane := &terminalPane{ID: "p_tear", Title: "tear-shell", WorkDir: filepath.Join(projA, "cmd"), Running: true}
	tearSess := &terminalSession{
		ID:           "sess_tear",
		CustomTitle:  "Torn Out Term",
		TornOut:      true,
		Root:         termkit.NewLeaf("p_tear"),
		Panes:        map[string]*terminalPane{"p_tear": tearPane},
		ActivePaneID: "p_tear",
	}

	// 4. Quake 下拉终端会话（仅在 m.ws.Quake.Session 中 #12）
	quakePane := &terminalPane{ID: "p_quake", Title: "quake-shell", WorkDir: projA, Running: true}
	quakeSess := &terminalSession{
		ID:           "sess_quake",
		CustomTitle:  "Quake Term",
		Root:         termkit.NewLeaf("p_quake"),
		Panes:        map[string]*terminalPane{"p_quake": quakePane},
		ActivePaneID: "p_quake",
	}

	m.ws.Sessions = []*terminalSession{movedSess, splitSess}
	m.ws.TearOutWindows = map[string]*tearOutWindowEntry{
		"sess_tear": {Session: tearSess},
	}
	m.ws.Quake.Session = quakeSess

	occ := m.ListOccupiedByDir(projA)
	if len(occ) != 3 {
		t.Fatalf("expected 3 occupancy items (split pane p_split_a + tear-out + quake, excluding cd-moved session), got %d: %+v", len(occ), occ)
	}

	ids := make([]string, 0, len(occ))
	for _, item := range occ {
		ids = append(ids, item.ID)
		if strings.Contains(item.ID, "sess_moved") {
			t.Fatalf("session that cd'd to projB must NOT be listed under projA: %+v", item)
		}
	}
	wantIDs := []string{"pane:sess_split:p_split_a", "term:sess_quake", "term:sess_tear"}
	for _, want := range wantIDs {
		found := false
		for _, got := range ids {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing expected occupancy item %q in %v", want, ids)
		}
	}

	// 逐个执行关闭：分屏会话仅关闭 p_split_a 而保留 p_split_b；Quake 与 TearOut 会话均彻底回收
	for _, item := range occ {
		if !m.CloseOccupiedByID(item.ID) {
			t.Fatalf("CloseOccupiedByID(%q) returned false", item.ID)
		}
	}

	if m.ws.Quake.Session != nil {
		t.Fatal("expected Quake session occupying projA to be closed")
	}
	if len(m.ws.TearOutWindows) != 0 {
		t.Fatalf("expected TearOut session occupying projA to be closed, remaining=%d", len(m.ws.TearOutWindows))
	}
	if splitSess.Panes["p_split_a"] != nil {
		t.Fatal("expected occupied split pane p_split_a to be detached and closed")
	}
	if splitSess.Panes["p_split_b"] == nil {
		t.Fatal("sibling split pane p_split_b working in projB must remain alive!")
	}
	if len(m.ListOccupiedByDir(projA)) != 0 {
		t.Fatalf("expected 0 remaining occupancy in projA, got %+v", m.ListOccupiedByDir(projA))
	}
}
