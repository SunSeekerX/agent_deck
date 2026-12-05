package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	softwaremgr "agent_deck/internal/modules/software_manager"
	"github.com/egoist/mygo/ui"
)

type deferredAppxBackend struct {
	mockBackend
	release chan struct{}
}

type failedWinGetBackend struct{ mockBackend }

func (*failedWinGetBackend) ScanWinGetMatches(context.Context) ([]softwaremgr.WinGetMatch, error) {
	return nil, errors.New("winget failed")
}

func TestWinGetFailureKeepsPreviouslyLinkedInventory(t *testing.T) {
	h := newAsyncStubHost()
	m := New()
	m.Init(h)
	m.AttachTestBackend(&failedWinGetBackend{}, t.TempDir())
	m.ws.Report.Entries = []softwaremgr.SoftwareEntry{{ID: "linked", DisplayName: "Example", WingetID: "Vendor.Example", WingetVersion: "1"}}
	m.ws.dataRev.Bump()
	m.SyncWinGetAsync()
	h.waitUI(t, time.Second, func() bool { return !m.ws.SyncingWinGet })
	if m.ws.Report.Entries[0].WingetID != "Vendor.Example" || m.ws.Report.WinGetWarning == "" {
		t.Fatalf("failed sync changed associations: %+v", m.ws.Report)
	}
}

func TestPartialLeftoverScanKeepsCleanupPreviewVisible(t *testing.T) {
	m := New()
	m.host = newStubHost(true)
	m.ws.LeftoverModal = leftoverModalState{Open: true, ScanResult: softwaremgr.LeftoverScanResult{Error: "one app could not be verified", Items: []softwaremgr.LeftoverItem{{ID: "safe", Kind: softwaremgr.LeftoverFile, Path: `D:\OwnedFixture\safe.txt`, Selected: true}}}}
	tt := ui.NewTester(func(c *ui.Context) { m.renderLeftoverModal(c, uikit.PaletteFor(false)) }, 1080, 680)
	tt.Frame()
	if !tt.HasText(`D:\OwnedFixture\safe.txt`) || !tt.HasText("one app could not be verified") {
		t.Fatal("partial scan hides either the warning or selected cleanup targets")
	}
	m.ws.LeftoverModal.ScanResult.Error = strings.Repeat("Some selected software could not be verified.\n", 50)
	tt.Frame()
	label := i18n.Tf("t_software_leftover_btn_clean", i18n.Args{"count": 1})
	if rect, ok := tt.Find(label); !ok || rect.Y < 0 || rect.Y+rect.H > 680 {
		t.Fatalf("batch errors pushed cleanup outside the minimum window: %+v", rect)
	}
}

func (b *deferredAppxBackend) ScanAppXPackages(ctx context.Context) ([]softwaremgr.SoftwareEntry, error) {
	select {
	case <-b.release:
		return []softwaremgr.SoftwareEntry{{ID: "store", DisplayName: "Store", Source: softwaremgr.SourceAppX, SizeBytes: 1000}}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestBackgroundInventoryMergePreservesSelectedOrder(t *testing.T) {
	h := newAsyncStubHost()
	b := &deferredAppxBackend{release: make(chan struct{})}
	b.win32 = []softwaremgr.SoftwareEntry{
		{ID: "big", DisplayName: "Big", SizeBytes: 200, InstallLocation: `D:\Fixture\Big`},
		{ID: "small", DisplayName: "Small", SizeBytes: 10, InstallLocation: `D:\Fixture\Small`},
	}
	b.measureFn = func(context.Context, string) (int64, bool, error) { return 500, true, nil }
	m := New()
	m.Init(h)
	m.AttachTestBackend(b, t.TempDir())
	m.ScanAllAsync(true)
	h.waitUI(t, 2*time.Second, func() bool { return m.ws.Loaded })
	rows := m.filteredEntries()
	m.selectEntry(rows[1], true)
	h.waitUI(t, 2*time.Second, func() bool { return m.ws.MeasuringID == "" })
	close(b.release)
	h.waitUI(t, 2*time.Second, func() bool { return !m.ws.ScanningAppX })
	rows = m.filteredEntries()
	if len(rows) != 3 || rows[0].ID != "big" || rows[1].ID != "small" || rows[2].ID != "store" || rows[1].SizeBytes != 500 {
		t.Fatalf("late AppX merge moved existing rows or lost latest values: %+v", rows)
	}
	// A user sort request is the explicit boundary at which new sizes reorder rows.
	m.setSort(softwaremgr.SortByName)
	m.filteredEntries()
	m.setSort(softwaremgr.SortBySize)
	rows = m.filteredEntries()
	if rows[0].ID != "store" || rows[1].ID != "small" || rows[2].ID != "big" {
		t.Fatalf("explicit sort did not apply: %+v", rows)
	}
	m.Shutdown(context.Background())
}

var inventoryTestSink []softwaremgr.SoftwareEntry

func TestInventoryRenderCachesAllocateNothingOnHit(t *testing.T) {
	m := New()
	m.host = newStubHost(true)
	m.ws.Report.Entries = make([]softwaremgr.SoftwareEntry, 710)
	for i := range m.ws.Report.Entries {
		m.ws.Report.Entries[i] = softwaremgr.SoftwareEntry{ID: fmt.Sprint(i), DisplayName: fmt.Sprintf("Example %d", i), SizeBytes: int64(i)}
	}
	m.ws.dataRev.Bump()
	m.toggleChecked("1")
	renderData := func() {
		inventoryTestSink = m.filteredEntries()
		m.sourceCounts()
		m.checkedEntries()
		m.allVisibleChecked()
		m.findEntryByID("1")
	}
	renderData()
	if allocations := testing.AllocsPerRun(200, renderData); allocations != 0 {
		t.Fatalf("stable render derives full inventory: %.1f allocations/frame", allocations)
	}
	m.toggleChecked("2")
	entries, total := m.checkedEntries()
	if len(entries) != 2 || total != 3 {
		t.Fatalf("selection cache stale: %v %d", entries, total)
	}
}

func TestSelectionHeaderUsesCurrentFilterWithinFrame(t *testing.T) {
	m := New()
	m.host = newStubHost(true)
	m.ws.Report.Entries = []softwaremgr.SoftwareEntry{{ID: "win", Source: softwaremgr.SourceWin32User}, {ID: "store", Source: softwaremgr.SourceAppX}}
	m.ws.dataRev.Bump()
	m.toggleChecked("win")
	m.filteredEntries()
	if m.allVisibleChecked() {
		t.Fatal("unchecked Store app ignored")
	}
	// Filter controls run after the view captured its list for the current frame.
	m.ws.SourceFilter = "win32"
	if !m.allVisibleChecked() {
		t.Fatal("header cached the previous filter's rows")
	}
}
