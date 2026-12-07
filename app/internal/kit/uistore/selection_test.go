package uistore

import (
	"reflect"
	"testing"
)

func TestSelectionSetOperations(t *testing.T) {
	var sel SelectionSet
	if sel.Count() != 0 || sel.Has("a") || sel.AllSelected([]string{"a"}) {
		t.Fatalf("zero SelectionSet must behave as empty")
	}

	vis := []string{"a", "b", "c", "d", "e"}
	if !sel.Toggle("b") || !sel.Has("b") || sel.Count() != 1 {
		t.Fatalf("Toggle('b') failed")
	}

	// Shift-range selection from anchor 'b' to 'd'
	sel.SelectRange(vis, "d")
	if got := sel.SelectedInOrder(vis); !reflect.DeepEqual(got, []string{"b", "c", "d"}) {
		t.Fatalf("SelectRange forward got %v, want [b c d]", got)
	}

	// Invert visible selection
	sel.Invert(vis)
	if got := sel.SelectedInOrder(vis); !reflect.DeepEqual(got, []string{"a", "e"}) {
		t.Fatalf("Invert got %v, want [a e]", got)
	}

	// ToggleAll selects all when not all selected, then unselects all when all selected
	sel.ToggleAll(vis)
	if !sel.AllSelected(vis) || sel.Count() != 5 {
		t.Fatalf("ToggleAll(select) failed: count=%d", sel.Count())
	}
	sel.ToggleAll(vis)
	if sel.Count() != 0 {
		t.Fatalf("ToggleAll(unselect) failed: count=%d", sel.Count())
	}

	// Prune removes stale IDs
	sel.SelectAll([]string{"a", "ghost", "c"})
	sel.Prune(vis)
	if got := sel.IDs(); !reflect.DeepEqual(got, []string{"a", "c"}) {
		t.Fatalf("Prune got %v, want [a c]", got)
	}

	sel.Clear()
	if sel.Count() != 0 {
		t.Fatalf("Clear failed")
	}

	// Invert must deduplicate repeated visible IDs so an ID never double-flips back to its previous state
	sel.SelectAll([]string{"a"})
	sel.Invert([]string{"a", "b", "b", "c", "a"})
	if sel.Has("a") || !sel.Has("b") || !sel.Has("c") || sel.Count() != 2 {
		t.Fatalf("Invert with duplicate visible keys failed: IDs=%v", sel.IDs())
	}
}
