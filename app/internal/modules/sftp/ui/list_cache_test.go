package ui

import (
	"testing"
	"time"

	sftpfs "agent_deck/internal/modules/sftp"
)

func TestCachedDualPaneRowsReuseAndInvalidation(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Minute)
	pane := &sftpDualPaneState{
		Side:       "left",
		SourceType: "local",
		SortBy:     "name",
		EntriesRev: 1,
		Entries: []sftpfs.Entry{
			{Name: "beta.txt", Path: "/tmp/beta.txt", Size: 2048, Mode: 0o644, ModTime: now},
			{Name: "alpha", Path: "/tmp/alpha", IsDir: true, Mode: 0o755, ModTime: now},
			{Name: ".hidden", Path: "/tmp/.hidden", Size: 16, Mode: 0o600, ModTime: now},
		},
	}

	rows1 := cachedDualPaneRows(pane)
	if len(rows1) != 2 || rows1[0].Entry.Name != "alpha" || rows1[1].Entry.Name != "beta.txt" {
		t.Fatalf("unexpected initial cached rows: %+v", rows1)
	}
	if rows1[0].SizeTxt != "-" || rows1[1].SizeTxt == "-" || rows1[1].PermTxt != "644" || rows1[1].MtimeTxt == "-" {
		t.Fatalf("unexpected preformatted fields: dir=%+v file=%+v", rows1[0], rows1[1])
	}
	ptr1 := &rows1[0]

	// Cache hit must reuse exact backing array.
	rows2 := cachedDualPaneRows(pane)
	if &rows2[0] != ptr1 {
		t.Fatal("expected dual pane cache hit to reuse rows slice")
	}

	// Toggling ShowHidden invalidates cache.
	pane.ShowHidden = true
	rows3 := cachedDualPaneRows(pane)
	if len(rows3) != 3 {
		t.Fatalf("expected 3 entries with ShowHidden=true, got %d", len(rows3))
	}

	// Bumping EntriesRev after mutating Entries invalidates cache.
	pane.Entries[0].Name = "zeta.txt"
	pane.EntriesRev++
	rows4 := cachedDualPaneRows(pane)
	if rows4[2].Entry.Name != "zeta.txt" {
		t.Fatalf("expected updated entry after EntriesRev bump, got %+v", rows4)
	}
}
