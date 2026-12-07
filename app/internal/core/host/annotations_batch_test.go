package host

import (
	"fmt"
	"testing"
)

func TestSessionAnnotationStoreSetPinnedBatch(t *testing.T) {
	store := NewSessionAnnotationStore(nil)
	keys := make([]string, 0, 120)
	for i := 0; i < 120; i++ {
		keys = append(keys, fmt.Sprintf("sess-%03d", i))
	}

	if changed := store.SetPinnedBatch(keys, true); changed != 120 {
		t.Fatalf("SetPinnedBatch(true) changed=%d, want 120", changed)
	}
	// 再次置顶同一批应为 0 变更（幂等且不触发冗余落盘）
	if changed := store.SetPinnedBatch(keys, true); changed != 0 {
		t.Fatalf("repeat SetPinnedBatch(true) changed=%d, want 0", changed)
	}
	if !store.IsPinned("sess-000") || !store.IsPinned("sess-119") {
		t.Fatalf("expected all keys pinned after SetPinnedBatch")
	}
	if changed := store.SetPinnedBatch(keys[:50], false); changed != 50 {
		t.Fatalf("SetPinnedBatch(false) changed=%d, want 50", changed)
	}
	if store.IsPinned("sess-000") || !store.IsPinned("sess-050") {
		t.Fatalf("unexpected pin state after partial unpin")
	}
}
