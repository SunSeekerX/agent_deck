package ui

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui/editor"
)

func TestSidebarSubdirClickCoalescesSnapshotAndFlushesOnExit(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	rootDir := filepath.Join(tmp, "monorepo")
	subA := filepath.Join(rootDir, "apps", "web")
	subB := filepath.Join(rootDir, "apps", "api")
	for _, d := range []string{dataDir, subA, subB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	h := newStubCodeWSHost(dataDir, false)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	folder := codews.WorkspaceFolder{ID: "wsf-coalesce", Name: "monorepo", Path: rootDir}
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod.codeWS.Data.ActiveFolderID = folder.ID

	// Add an unsaved source draft tab so snapshotCodeWorkspaceForSave has heavy payload to capture.
	draftFile := filepath.Join(subA, "index.ts")
	draftBuf := editor.NewBuffer("export const v = 1;\n")
	draftBuf.Edit(editor.Edit{Start: 0, End: draftBuf.Len(), Text: "export const v = 2;\n"})
	mod.codeWS.Tabs = []*codeEditorTab{{
		Path:        draftFile,
		Name:        "index.ts",
		DiskLoaded:  true,
		DiskContent: "export const v = 1;\n",
		EditBuf:     draftBuf,
		State:       &editor.State{Buffer: draftBuf, SoftWrap: true},
	}}
	mod.codeWS.ActiveTabPath = draftFile

	var mu sync.Mutex
	diskSaves := 0
	var lastSaved codews.CodeWorkspaceState
	mod.codeWS.wsSaveFn = func(p string, st codews.CodeWorkspaceState) error {
		mu.Lock()
		diskSaves++
		lastSaved = st
		mu.Unlock()
		return codews.SaveStateAtomic(p, st)
	}

	// Reset snapshot counter before interactive clicks.
	mod.codeWS.snapshotCaptureCount = 0

	// 1. Single subdirectory click (set active subdir + toggle expand) must defer snapshot collection (0 sync captures).
	if expanded := mod.selectAndToggleWorkspaceSubDir(folder.ID, folder.Path, subA); !expanded {
		t.Fatal("expected first subdir click to expand subA")
	}
	if !equalPath(mod.activeWorkingDir(), subA) {
		t.Fatalf("expected activeWorkingDir=%q, got %q", subA, mod.activeWorkingDir())
	}
	if mod.codeWS.snapshotCaptureCount != 0 {
		t.Fatalf("expected 0 immediate synchronous snapshot captures on subdir click, got %d", mod.codeWS.snapshotCaptureCount)
	}
	if mod.wsSaveDueNano.Load() == 0 {
		t.Fatal("expected debounced save deadline armed after subdir click")
	}

	// 2. Rapid sequence of directory clicks and state mutations within debounce window: still 0 sync captures!
	mod.selectAndToggleWorkspaceSubDir(folder.ID, folder.Path, subB)
	mod.setWorkspaceDirExpanded(folder.ID, folder.Path, subA, false)
	mod.setWorkspaceDirExpanded(folder.ID, folder.Path, subB, true)
	mod.setActiveSubDir(folder.ID, subB)
	if mod.codeWS.snapshotCaptureCount != 0 {
		t.Fatalf("expected 0 synchronous snapshot captures during rapid clicks, got %d", mod.codeWS.snapshotCaptureCount)
	}

	// 3. Debounce expiry triggers EXACTLY 1 snapshot capture containing the latest state.
	mod.flushDebouncedCodeWorkspaceSave(time.Now().Add(time.Second))
	if err := mod.ensureStateSaveQueue().Flush(); err != nil {
		t.Fatalf("Flush queue: %v", err)
	}
	if mod.codeWS.snapshotCaptureCount != 1 {
		t.Fatalf("expected exactly 1 coalesced snapshot capture after debounce expiry, got %d", mod.codeWS.snapshotCaptureCount)
	}
	mu.Lock()
	gotSaves := diskSaves
	gotSnap := lastSaved
	mu.Unlock()
	if gotSaves != 1 {
		t.Fatalf("expected 1 disk save after debounce expiry, got %d", gotSaves)
	}
	if !equalPath(gotSnap.ActiveSubDir, subB) {
		t.Fatalf("expected persisted ActiveSubDir=%q, got %q", subB, gotSnap.ActiveSubDir)
	}
	if len(gotSnap.SourceDrafts) != 1 || gotSnap.SourceDrafts[0].Content != "export const v = 2;\n" {
		t.Fatalf("expected persisted source draft intact, got %+v", gotSnap.SourceDrafts)
	}

	// 4. Subsequent change followed immediately by Shutdown (without waiting for debounce) MUST flush latest state to disk.
	mod.selectAndToggleWorkspaceSubDir(folder.ID, folder.Path, subA)
	if mod.codeWS.snapshotCaptureCount != 1 {
		t.Fatalf("expected deferred capture before Shutdown, got %d", mod.codeWS.snapshotCaptureCount)
	}
	if err := mod.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if mod.codeWS.snapshotCaptureCount != 2 {
		t.Fatalf("expected Shutdown to force capture of pending dirty state (count=2), got %d", mod.codeWS.snapshotCaptureCount)
	}
	onDisk, err := codews.LoadState(mod.codeWS.StatePath)
	if err != nil {
		t.Fatalf("LoadState after Shutdown: %v", err)
	}
	if !equalPath(onDisk.ActiveSubDir, subA) {
		t.Fatalf("expected Shutdown flush to persist latest ActiveSubDir=%q, got %q", subA, onDisk.ActiveSubDir)
	}
}
