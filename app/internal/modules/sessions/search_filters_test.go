package sessions

import (
	"fmt"
	"path/filepath"
	"testing"
)

func TestSearchWithOptionsProjectPushdownBeyondGlobalTop200(t *testing.T) {
	t.Parallel()
	st, err := OpenStore(":memory:")
	if err != nil {
		t.Fatalf("OpenStore(:memory:): %v", err)
	}
	defer st.Close()

	projA := `D:\code\project_alpha`
	projB := `D:\code\project_beta`

	metas := make([]SessionMeta, 0, 210)
	items := make([]BodyIndexItem, 0, 210)
	baseTs := int64(1760000000000)

	for i := 0; i < 205; i++ {
		key := fmt.Sprintf("windows:claude:projA-%03d", i)
		m := SessionMeta{
			Key:          key,
			AgentID:      "claude",
			AgentName:    "Claude Code",
			EnvID:        "windows",
			EnvLabel:     "Windows 11",
			SessionID:    fmt.Sprintf("projA-%03d", i),
			Title:        fmt.Sprintf("Alpha routine work %03d", i),
			ProjectDir:   projA,
			LastActiveAt: baseTs + int64(300-i)*1000,
			SourcePath:   filepath.Join(projA, fmt.Sprintf("a_%03d.jsonl", i)),
			SourceSize:   128,
			SourceMtime:  baseTs + int64(i),
			Format:       "jsonl",
		}
		metas = append(metas, m)
		items = append(items, BodyIndexItem{
			Meta:      m,
			PlainText: fmt.Sprintf("Project alpha body contains needle_xyz token instance %03d", i),
		})
	}
	wantBKeys := make(map[string]bool, 5)
	for i := 0; i < 5; i++ {
		key := fmt.Sprintf("windows:claude:projB-%03d", i)
		wantBKeys[key] = true
		m := SessionMeta{
			Key:          key,
			AgentID:      "claude",
			AgentName:    "Claude Code",
			EnvID:        "windows",
			EnvLabel:     "Windows 11",
			SessionID:    fmt.Sprintf("projB-%03d", i),
			Title:        fmt.Sprintf("Beta quiet discussion %03d", i),
			ProjectDir:   projB,
			LastActiveAt: baseTs - int64(i+1)*1000,
			SourcePath:   filepath.Join(projB, fmt.Sprintf("b_%03d.jsonl", i)),
			SourceSize:   128,
			SourceMtime:  baseTs + 1000 + int64(i),
			Format:       "jsonl",
		}
		metas = append(metas, m)
		items = append(items, BodyIndexItem{
			Meta:      m,
			PlainText: fmt.Sprintf("Only beta conversation body mentions needle_xyz detail %03d", i),
		})
	}

	if err := st.UpsertSessions(metas); err != nil {
		t.Fatalf("UpsertSessions: %v", err)
	}
	if n, err := st.IndexSessionBodiesBatch(items); err != nil || n != 210 {
		t.Fatalf("IndexSessionBodiesBatch = (%d, %v), want (210, nil)", n, err)
	}

	// Exact project B pushdown must find all 5 beta hits despite 205 alpha hits ahead of them.
	for _, queryDir := range []string{projB, "D:/code/project_beta"} {
		hits, err := st.SearchWithOptions(SearchOptions{
			SearchQuery: SearchQuery{
				Text:       "needle_xyz",
				ProjectDir: queryDir,
				Limit:      200,
			},
			ExactProjectDir: true,
		})
		if err != nil {
			t.Fatalf("SearchWithOptions(%q) failed: %v", queryDir, err)
		}
		if len(hits) != 5 {
			t.Fatalf("SearchWithOptions(%q) returned %d hits, want 5", queryDir, len(hits))
		}
		for _, h := range hits {
			if !wantBKeys[h.Key] {
				t.Fatalf("unexpected non-project-B hit: %+v", h)
			}
		}
	}
}

func TestSearchWithOptionsProjectPrefixCollisionAndPinnedBeyondTop200(t *testing.T) {
	t.Parallel()
	st, err := OpenStore(":memory:")
	if err != nil {
		t.Fatalf("OpenStore(:memory:): %v", err)
	}
	defer st.Close()

	shortDir := `D:\code\proj`
	longerDir := `D:\code\proj_extra`

	metas := make([]SessionMeta, 0, 210)
	items := make([]BodyIndexItem, 0, 210)
	baseTs := int64(1761000000000)

	for i := 0; i < 205; i++ {
		key := fmt.Sprintf("windows:codex:extra-%03d", i)
		m := SessionMeta{
			Key:          key,
			AgentID:      "codex",
			AgentName:    "Codex CLI",
			EnvID:        "windows",
			EnvLabel:     "Windows 11",
			SessionID:    fmt.Sprintf("extra-%03d", i),
			Title:        fmt.Sprintf("Unpinned extra %03d", i),
			ProjectDir:   longerDir,
			LastActiveAt: baseTs + int64(300-i)*1000,
			SourcePath:   filepath.Join(longerDir, fmt.Sprintf("e_%03d.jsonl", i)),
			SourceSize:   100,
			SourceMtime:  baseTs + int64(i),
			Format:       "jsonl",
		}
		metas = append(metas, m)
		items = append(items, BodyIndexItem{
			Meta:      m,
			PlainText: fmt.Sprintf("Shared keyword needle_pinned_xyz inside unpinned extra %03d", i),
		})
	}

	pinnedKeys := make([]string, 0, 5)
	pinnedSet := make(map[string]bool, 5)
	for i := 0; i < 5; i++ {
		key := fmt.Sprintf("windows:codex:pin-%03d", i)
		pinnedKeys = append(pinnedKeys, key)
		pinnedSet[key] = true
		m := SessionMeta{
			Key:          key,
			AgentID:      "codex",
			AgentName:    "Codex CLI",
			EnvID:        "windows",
			EnvLabel:     "Windows 11",
			SessionID:    fmt.Sprintf("pin-%03d", i),
			Title:        fmt.Sprintf("Quiet pinned target %03d", i),
			ProjectDir:   shortDir,
			LastActiveAt: baseTs - int64(i+1)*1000,
			SourcePath:   filepath.Join(shortDir, fmt.Sprintf("p_%03d.jsonl", i)),
			SourceSize:   100,
			SourceMtime:  baseTs + 500 + int64(i),
			Format:       "jsonl",
		}
		metas = append(metas, m)
		items = append(items, BodyIndexItem{
			Meta:      m,
			PlainText: fmt.Sprintf("Body-only hit needle_pinned_xyz for pinned session %03d", i),
		})
	}

	if err := st.UpsertSessions(metas); err != nil {
		t.Fatalf("UpsertSessions: %v", err)
	}
	if n, err := st.IndexSessionBodiesBatch(items); err != nil || n != 210 {
		t.Fatalf("IndexSessionBodiesBatch = (%d, %v), want (210, nil)", n, err)
	}

	// 1. Prefix collision: querying D:\code\proj must not be crowded out by 205 rows in D:\code\proj_extra.
	projHits, err := st.SearchWithOptions(SearchOptions{
		SearchQuery: SearchQuery{
			Text:       "needle_pinned_xyz",
			ProjectDir: shortDir,
			Limit:      200,
		},
		ExactProjectDir: true,
	})
	if err != nil {
		t.Fatalf("prefix-collision SearchWithOptions failed: %v", err)
	}
	if len(projHits) != 5 {
		t.Fatalf("prefix-collision SearchWithOptions returned %d hits, want 5", len(projHits))
	}
	for _, h := range projHits {
		if !pinnedSet[h.Key] {
			t.Fatalf("unexpected hit outside shortDir: %+v", h)
		}
	}

	// 2. Pinned-only search must return all 5 pinned sessions even with 205 unpinned sessions ahead.
	pinHits, err := st.SearchWithOptions(SearchOptions{
		SearchQuery: SearchQuery{
			Text:  "needle_pinned_xyz",
			Limit: 200,
		},
		AllowedKeys:    pinnedKeys,
		RestrictToKeys: true,
	})
	if err != nil {
		t.Fatalf("pinned SearchWithOptions failed: %v", err)
	}
	if len(pinHits) != 5 {
		t.Fatalf("pinned SearchWithOptions returned %d hits, want 5", len(pinHits))
	}
	for _, h := range pinHits {
		if !pinnedSet[h.Key] {
			t.Fatalf("unexpected unpinned hit: %+v", h)
		}
	}

	// 3. RestrictToKeys with empty key list returns empty immediately.
	emptyHits, err := st.SearchWithOptions(SearchOptions{
		SearchQuery:    SearchQuery{Text: "needle_pinned_xyz", Limit: 200},
		RestrictToKeys: true,
	})
	if err != nil || len(emptyHits) != 0 {
		t.Fatalf("empty RestrictToKeys returned (%d, %v), want (0, nil)", len(emptyHits), err)
	}
}

func TestIndexSessionBodiesBatchWithDeltaAccuracy(t *testing.T) {
	t.Parallel()
	st, err := OpenStore(":memory:")
	if err != nil {
		t.Fatalf("OpenStore(:memory:): %v", err)
	}
	defer st.Close()

	m1 := fix16Session("delta-1")
	m2 := fix16Session("delta-2")
	if err := st.UpsertSessions([]SessionMeta{m1, m2}); err != nil {
		t.Fatalf("UpsertSessions: %v", err)
	}

	// Step 1: m1 sampled, m2 complete.
	n, d1, err := st.IndexSessionBodiesBatchWithDelta([]BodyIndexItem{
		{Meta: m1, PlainText: "sample body 1", Sampled: true},
		{Meta: m2, PlainText: "complete body 2", Sampled: false},
	})
	if err != nil || n != 2 || d1.CompleteDelta != 1 || d1.SampledDelta != 1 {
		t.Fatalf("step1 = (n=%d delta=%+v err=%v), want n=2 CompleteDelta=1 SampledDelta=1", n, d1, err)
	}
	prog, err := st.BodyIndexStats()
	if err != nil || prog.Total != 2 || prog.Indexed != 1 || prog.Sampled != 1 || prog.Pending != 1 {
		t.Fatalf("step1 stats = %+v err=%v", prog, err)
	}

	// Step 2: upgrade m1 from sampled -> complete.
	n, d2, err := st.IndexSessionBodiesBatchWithDelta([]BodyIndexItem{
		{Meta: m1, PlainText: "complete body 1", Sampled: false},
	})
	if err != nil || n != 1 || d2.CompleteDelta != 1 || d2.SampledDelta != -1 {
		t.Fatalf("step2 = (n=%d delta=%+v err=%v), want n=1 CompleteDelta=1 SampledDelta=-1", n, d2, err)
	}
	prog, err = st.BodyIndexStats()
	if err != nil || prog.Total != 2 || prog.Indexed != 2 || prog.Sampled != 0 || prog.Pending != 0 {
		t.Fatalf("step2 stats = %+v err=%v", prog, err)
	}
}
