package ui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	termkit "agent_deck/internal/drivers/terminal/kit"
	codews "agent_deck/internal/modules/code_workspace"
)

func TestWorkspaceTerminalRestoreIsolatesAcrossWorkspaces(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	wsDir := filepath.Join(tmp, "workspaces")
	dirA := filepath.Join(tmp, "repo_a")
	dirB := filepath.Join(tmp, "repo_b")
	for _, d := range []string{dataDir, wsDir, dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	wsAPath := filepath.Join(wsDir, "workspace_a.deck_ws.json")
	wsBPath := filepath.Join(wsDir, "workspace_b.deck_ws.json")
	folderA := codews.WorkspaceFolder{ID: "wsf-a", Name: "repo_a", Path: dirA}
	folderB := codews.WorkspaceFolder{ID: "wsf-b", Name: "repo_b", Path: dirB}
	if err := codews.SaveWorkspaceFileAtomic(wsAPath, "Workspace A", []codews.WorkspaceFolder{folderA}); err != nil {
		t.Fatalf("save wsA: %v", err)
	}
	if err := codews.SaveWorkspaceFileAtomic(wsBPath, "Workspace B", []codews.WorkspaceFolder{folderB}); err != nil {
		t.Fatalf("save wsB: %v", err)
	}

	// 1. Start in Workspace A and open two terminals (merged into a bottom split zone).
	mod1, h1 := newTestCodeWSModule(t, false)
	defer func() { _ = mod1.Shutdown(context.Background()) }()
	h1.dataDir = dataDir
	mod1.codeWS.StatePath = filepath.Join(dataDir, "config", "code_workspace.json")
	mod1.codeWS.Data.LayoutMode = codews.LayoutDock
	if err := mod1.SwitchWorkspaceFile(wsAPath); err != nil {
		t.Fatalf("switch to wsA: %v", err)
	}
	fA := mod1.codeWS.Data.Folders[0]
	sA1 := mod1.launchWorkspaceTerminalCustom(&fA, dirA, "shell", "echo workspace_a_cmd_1", "TermA-1", "win", false, "bottom")
	sA2 := mod1.launchWorkspaceTerminalCustom(&fA, dirA, "shell", "echo workspace_a_cmd_2", "TermA-2", "win", false, "bottom")
	if sA1 == nil || sA2 == nil {
		t.Fatal("failed to launch terminals in workspace A")
	}
	sA1.CustomTitle = "TermA-1"
	sA2.CustomTitle = "TermA-2"
	zA := mod1.findDockBottomZoneByPane(sA1.ID)
	if zA == nil || !mod1.mergeDockBottomPaneIntoZone(sA2.ID, zA.ID) {
		t.Fatal("failed to merge TermA-2 into TermA-1 zone")
	}
	mod1.selectDockBottomPane(zA.ID, sA1.ID)

	wsAKey := workspaceScopeKeyForPath(wsAPath)
	wsBKey := workspaceScopeKeyForPath(wsBPath)
	if sA1.WorkspaceKey != wsAKey || sA2.WorkspaceKey != wsAKey {
		t.Fatalf("expected A terminals bound to %q, got %q and %q", wsAKey, sA1.WorkspaceKey, sA2.WorkspaceKey)
	}

	// 2. Switch to empty Workspace B (0 terminals) and flush persistence.
	if err := mod1.SwitchWorkspaceFile(wsBPath); err != nil {
		t.Fatalf("switch to wsB: %v", err)
	}
	if got := len(mod1.activeWorkspaceSessions()); got != 0 {
		t.Fatalf("expected 0 visible sessions in workspace B before restart, got %d", got)
	}
	if sA1.WorkspaceKey != wsAKey || sA2.WorkspaceKey != wsAKey {
		t.Fatalf("switching to B mutated A terminal ownership: %q, %q", sA1.WorkspaceKey, sA2.WorkspaceKey)
	}
	if err := mod1.flushCodeWorkspaceSync(); err != nil {
		t.Fatalf("flushCodeWorkspaceSync: %v", err)
	}

	// Verify persisted snapshot records Workspace A ownership and does NOT assign A to B.
	persisted, err := codews.LoadState(mod1.codeWS.StatePath)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if len(persisted.SavedTerminals) != 2 {
		t.Fatalf("expected 2 persisted terminals, got %d", len(persisted.SavedTerminals))
	}
	for _, rec := range persisted.SavedTerminals {
		if rec.WorkspaceID != wsAKey {
			t.Fatalf("persisted terminal %q has WorkspaceID=%q, want %q", rec.CustomTitle, rec.WorkspaceID, wsAKey)
		}
		if rec.FolderPath != dirA {
			t.Fatalf("persisted terminal %q leaked folder path %q, want %q", rec.CustomTitle, rec.FolderPath, dirA)
		}
	}
	if persisted.WorkspaceActiveTerms[wsAKey] != sA1.ID {
		t.Fatalf("expected WorkspaceActiveTerms[A]=%q, got %+v", sA1.ID, persisted.WorkspaceActiveTerms)
	}
	if persisted.WorkspaceActiveTerms[wsBKey] != "" {
		t.Fatalf("workspace B must not have an active terminal, got %+v", persisted.WorkspaceActiveTerms)
	}

	// 3. Restart into a fresh Module (starts on Workspace B) and verify complete isolation.
	h2 := newStubCodeWSHost(dataDir, false)
	mod2 := New()
	if err := mod2.Init(h2); err != nil {
		t.Fatalf("Init mod2: %v", err)
	}
	defer func() { _ = mod2.Shutdown(context.Background()) }()
	mod2.ensureDockSynced()

	if mod2.activeWorkspaceScopeKey() != wsBKey {
		t.Fatalf("expected mod2 active workspace to be B (%q), got %q", wsBKey, mod2.activeWorkspaceScopeKey())
	}
	if got := len(mod2.activeWorkspaceSessions()); got != 0 {
		t.Fatalf("workspace B must have 0 visible terminals after restart, got %d", got)
	}
	if got := len(mod2.workspaceFilteredTerminals()); got != 0 {
		t.Fatalf("workspace B filtered terminals must be 0, got %d", got)
	}
	if got := len(mod2.codeWS.DockBottomZones); got != 0 {
		t.Fatalf("workspace B must have 0 bottom zones, got %d", got)
	}
	if got := mod2.lazyStandbySessionCount(""); got != 0 {
		t.Fatalf("workspace B must report 0 standby sessions, got %d", got)
	}
	// None of Workspace A's background terminals may have been auto-executed during Workspace B startup.
	for _, s := range mod2.term.Sessions {
		if s.WorkspaceKey != wsAKey {
			t.Fatalf("unexpected session workspace key %q after restart", s.WorkspaceKey)
		}
		if !s.isLazyStandby() {
			t.Fatalf("workspace A terminal %q was auto-executed while restoring workspace B!", s.displayTitle())
		}
		if ap := s.activePane(); ap != nil && ap.Running {
			t.Fatalf("workspace A terminal %q must not be running in workspace B", s.displayTitle())
		}
	}

	// 4. Switch back to Workspace A: both terminals, split zone, order, and active terminal must return intact.
	if err := mod2.SwitchWorkspaceFile(wsAPath); err != nil {
		t.Fatalf("switch mod2 back to wsA: %v", err)
	}
	mod2.ensureDockSynced()

	visA := mod2.activeWorkspaceSessions()
	if len(visA) != 2 {
		t.Fatalf("expected 2 terminals restored in workspace A, got %d", len(visA))
	}
	if len(mod2.codeWS.DockBottomZones) != 1 || len(mod2.codeWS.DockBottomZones[0].PaneIDs) != 2 {
		t.Fatalf("expected 1 bottom split zone with 2 panes in workspace A, got %+v", mod2.codeWS.DockBottomZones)
	}
	p0 := mod2.workspaceFindSessionByID(mod2.codeWS.DockBottomZones[0].PaneIDs[0])
	p1 := mod2.workspaceFindSessionByID(mod2.codeWS.DockBottomZones[0].PaneIDs[1])
	if p0 == nil || p1 == nil || p0.displayTitle() != "TermA-1" || p1.displayTitle() != "TermA-2" {
		t.Fatalf("unexpected workspace A restored panes: p0=%v p1=%v", p0, p1)
	}
	if mod2.codeWS.ActiveTermID != p0.ID {
		t.Fatalf("expected workspace A active terminal %q (%s), got %q", p0.ID, p0.displayTitle(), mod2.codeWS.ActiveTermID)
	}

	// Switching back to B again must remain cleanly empty.
	if err := mod2.SwitchWorkspaceFile(wsBPath); err != nil {
		t.Fatalf("switch mod2 back to wsB: %v", err)
	}
	if got := len(mod2.activeWorkspaceSessions()); got != 0 {
		t.Fatalf("expected 0 terminals in workspace B after round-trip, got %d", got)
	}
}

func TestWorkspaceTerminalRestoreLegacyEmptyWorkspaceIDNeverAutoExecutes(t *testing.T) {
	tmp := t.TempDir()
	dirCurrent := filepath.Join(tmp, "current_repo")
	dirForeign := filepath.Join(tmp, "foreign_repo")
	dirManaged := filepath.Join(tmp, "managed_repo")
	for _, d := range []string{dirCurrent, dirForeign, dirManaged} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	wsCurrentPath := filepath.Join(tmp, "current.deck_ws.json")
	wsManagedPath := filepath.Join(tmp, "managed.deck_ws.json")
	fCur := codews.WorkspaceFolder{ID: "wsf-cur", Name: "current_repo", Path: dirCurrent}
	fMgr := codews.WorkspaceFolder{ID: "wsf-mgr", Name: "managed_repo", Path: dirManaged}
	if err := codews.SaveWorkspaceFileAtomic(wsCurrentPath, "Current", []codews.WorkspaceFolder{fCur}); err != nil {
		t.Fatalf("save current ws: %v", err)
	}
	if err := codews.SaveWorkspaceFileAtomic(wsManagedPath, "Managed", []codews.WorkspaceFolder{fMgr}); err != nil {
		t.Fatalf("save managed ws: %v", err)
	}

	mod, _ := newTestCodeWSModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()
	mod.codeWS.Data.LayoutMode = codews.LayoutDock
	mod.codeWS.Data.ActiveWorkspaceFile = wsCurrentPath
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{fCur}
	mod.codeWS.Data.ActiveFolderID = fCur.ID
	mod.codeWS.Data.RecentWorkspaces = []string{wsCurrentPath, wsManagedPath}
	mod.codeWS.DockActiveWSKey = mod.activeWorkspaceScopeKey()

	// Legacy records with empty WorkspaceID:
	// 1. Foreign folder (does not match any workspace root): must NOT bind to current workspace or execute.
	// 2. Exact match on current workspace root: may attach to current workspace ONLY as lazy standby (NEVER auto-execute).
	// 3. Exact match on managed workspace root: must attach to managed workspace as lazy standby, invisible in current workspace.
	mod.codeWS.Data.SavedTerminals = []codews.PersistedWorkspaceTerm{
		{
			WorkspaceID: "",
			FolderID:    "wsf-foreign",
			FolderPath:  dirForeign,
			WorkDir:     dirForeign,
			Title:       "LegacyForeign",
			Target:      "win",
			Command:     "echo MUST_NEVER_AUTO_RUN_FOREIGN",
			DockZone:    "bottom",
			WasActive:   true,
		},
		{
			WorkspaceID: "",
			FolderID:    fCur.ID,
			FolderPath:  dirCurrent,
			WorkDir:     dirCurrent,
			Title:       "LegacyExactCurrent",
			Target:      "win",
			Command:     "echo MUST_NEVER_AUTO_RUN_CURRENT",
			DockZone:    "bottom",
			WasActive:   true,
		},
		{
			WorkspaceID: "",
			FolderID:    fMgr.ID,
			FolderPath:  dirManaged,
			WorkDir:     dirManaged,
			Title:       "LegacyExactManaged",
			Target:      "win",
			Command:     "echo MUST_NEVER_AUTO_RUN_MANAGED",
			DockZone:    "bottom",
			WasActive:   true,
		},
	}

	mod.restoreSavedWorkspaceTerminals()
	mod.ensureDockSynced()

	// Current workspace sees ONLY the exact-match current root terminal, and it MUST stay lazy standby (not running).
	visCur := mod.activeWorkspaceSessions()
	if len(visCur) != 1 {
		t.Fatalf("expected exactly 1 visible terminal in current workspace (exact root match only), got %d", len(visCur))
	}
	if visCur[0].displayTitle() != "LegacyExactCurrent" {
		t.Fatalf("unexpected visible legacy terminal %q, want LegacyExactCurrent", visCur[0].displayTitle())
	}
	if !visCur[0].isLazyStandby() {
		t.Fatal("legacy empty-WorkspaceID record matching current root MUST stay lazy standby and NEVER auto-execute")
	}
	if ap := visCur[0].activePane(); ap != nil && ap.Running {
		t.Fatal("legacy empty-WorkspaceID record must not be running automatically")
	}

	// Foreign unowned legacy record must remain isolated in UnassignedLegacyTerms without leaking into current workspace.
	if len(mod.codeWS.UnassignedLegacyTerms) != 1 || mod.codeWS.UnassignedLegacyTerms[0].Title != "LegacyForeign" {
		t.Fatalf("expected 1 unassigned foreign legacy record preserved, got %+v", mod.codeWS.UnassignedLegacyTerms)
	}

	// Managed workspace legacy record must be isolated under managed workspace key and also stay lazy standby.
	mgrKey := workspaceScopeKeyForPath(wsManagedPath)
	foundMgr := false
	for _, s := range mod.term.Sessions {
		if s.displayTitle() == "LegacyExactManaged" {
			foundMgr = true
			if s.WorkspaceKey != mgrKey {
				t.Fatalf("expected LegacyExactManaged owned by %q, got %q", mgrKey, s.WorkspaceKey)
			}
			if !s.isLazyStandby() {
				t.Fatal("legacy record assigned to managed workspace must remain lazy standby")
			}
		}
		if s.displayTitle() == "LegacyForeign" {
			t.Fatal("unowned foreign legacy record must NOT be attached to live sessions")
		}
	}
	if !foundMgr {
		t.Fatal("expected LegacyExactManaged to be preserved lazily under managed workspace")
	}

	// Re-capturing preserves unowned legacy record with empty WorkspaceID and WasActive=false.
	reSaved := mod.captureSavedWorkspaceTerminals()
	foundUnassigned := false
	for _, rec := range reSaved {
		if rec.Title == "LegacyForeign" {
			foundUnassigned = true
			if rec.WorkspaceID != "" || rec.WasActive {
				t.Fatalf("unassigned legacy record must stay empty WorkspaceID & inactive on resave, got %+v", rec)
			}
		}
	}
	if !foundUnassigned {
		t.Fatalf("expected unassigned legacy record preserved on resave, got %+v", reSaved)
	}
}

func TestWorkspaceTerminalRestoreLegacyManualStartOnlyAcrossRestarts(t *testing.T) {
	tmp := t.TempDir()
	profiles := []termkit.Profile{{ID: "plain", Name: "PowerShell", Kind: "windows", Program: "pwsh.exe", IsDefault: true}}
	dirCur := filepath.Join(tmp, "repo_cur")
	if err := os.MkdirAll(dirCur, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dirCur, err)
	}
	wsFile := filepath.Join(tmp, "w.deck_ws.json")
	f := codews.WorkspaceFolder{ID: "a", Name: "A", Path: dirCur}
	if err := codews.SaveWorkspaceFileAtomic(wsFile, "W", []codews.WorkspaceFolder{f}); err != nil {
		t.Fatalf("save workspace file: %v", err)
	}

	// Legacy record without WorkspaceID: must stay lazy standby across 3+ consecutive
	// restore -> machine-resave -> restore cycles even after WorkspaceID is populated.
	saved := []codews.PersistedWorkspaceTerm{
		{
			WorkspaceID: "",
			FolderID:    f.ID,
			FolderPath:  dirCur,
			WorkDir:     dirCur,
			Target:      "win",
			Command:     "echo legacy_must_not_auto_run",
			Title:       "standby",
			DockZone:    "bottom",
			WasActive:   true,
		},
	}
	var activeTerms map[string]string
	statePath := filepath.Join(tmp, "data", "config", "code_workspace.json")

	for round := 1; round <= 3; round++ {
		m, _ := newTestCodeWSModule(t, false)
		m.term.Profiles = profiles
		if !m.disableDesktop() {
			t.Fatal("requires headless fake terminal mode")
		}
		m.codeWS.Data.LayoutMode = codews.LayoutDock
		m.codeWS.Data.ActiveWorkspaceFile = wsFile
		m.codeWS.Data.Folders = []codews.WorkspaceFolder{f}
		m.codeWS.Data.ActiveFolderID = f.ID
		m.codeWS.DockActiveWSKey = m.activeWorkspaceScopeKey()
		m.codeWS.Data.SavedTerminals = saved
		m.codeWS.Data.WorkspaceActiveTerms = activeTerms

		m.restoreSavedWorkspaceTerminals()
		m.ensureDockSynced()

		vis := m.activeWorkspaceSessions()
		if len(vis) != 1 {
			_ = m.Shutdown(context.Background())
			t.Fatalf("round %d: expected 1 visible session, got %d", round, len(vis))
		}
		if !vis[0].isLazyStandby() {
			_ = m.Shutdown(context.Background())
			t.Fatalf("round %d: legacy terminal auto-started without explicit user launch", round)
		}
		if ap := vis[0].activePane(); ap != nil && ap.Running {
			_ = m.Shutdown(context.Background())
			t.Fatalf("round %d: legacy terminal must not be running automatically", round)
		}
		if !vis[0].ManualStartOnly {
			_ = m.Shutdown(context.Background())
			t.Fatalf("round %d: expected ManualStartOnly=true before user launch", round)
		}
		if m.materializeDeferredActiveSession(vis[0]) {
			_ = m.Shutdown(context.Background())
			t.Fatalf("round %d: deferred active materialization must refuse ManualStartOnly session", round)
		}

		// Simulate machine-only resave through full JSON persistence round-trip.
		terms, actMap := m.captureSavedWorkspaceTerminalsWithActive()
		if len(terms) != 1 || !terms[0].ManualStartOnly || terms[0].WorkspaceID == "" {
			_ = m.Shutdown(context.Background())
			t.Fatalf("round %d: expected resaved term to preserve ManualStartOnly=true with resolved WorkspaceID, got %+v", round, terms)
		}
		snap := m.codeWS.Data
		snap.SavedTerminals = terms
		snap.WorkspaceActiveTerms = actMap
		if err := codews.SaveStateAtomic(statePath, snap); err != nil {
			_ = m.Shutdown(context.Background())
			t.Fatalf("round %d: SaveStateAtomic failed: %v", round, err)
		}
		reloaded, err := codews.LoadState(statePath)
		if err != nil {
			_ = m.Shutdown(context.Background())
			t.Fatalf("round %d: LoadState failed: %v", round, err)
		}
		saved = reloaded.SavedTerminals
		activeTerms = reloaded.WorkspaceActiveTerms
		if len(saved) != 1 || !saved[0].ManualStartOnly {
			_ = m.Shutdown(context.Background())
			t.Fatalf("round %d: ManualStartOnly did not survive JSON persistence: %+v", round, saved)
		}
		_ = m.Shutdown(context.Background())
	}

	// Now simulate the user explicitly launching/materializing the terminal once.
	modUser, _ := newTestCodeWSModule(t, false)
	modUser.term.Profiles = profiles
	defer func() { _ = modUser.Shutdown(context.Background()) }()
	modUser.codeWS.Data.LayoutMode = codews.LayoutDock
	modUser.codeWS.Data.ActiveWorkspaceFile = wsFile
	modUser.codeWS.Data.Folders = []codews.WorkspaceFolder{f}
	modUser.codeWS.Data.ActiveFolderID = f.ID
	modUser.codeWS.DockActiveWSKey = modUser.activeWorkspaceScopeKey()
	modUser.codeWS.Data.SavedTerminals = saved
	modUser.codeWS.Data.WorkspaceActiveTerms = activeTerms
	modUser.restoreSavedWorkspaceTerminals()
	modUser.ensureDockSynced()

	visUser := modUser.activeWorkspaceSessions()
	if len(visUser) != 1 || !visUser[0].isLazyStandby() || !visUser[0].ManualStartOnly {
		t.Fatalf("expected standby ManualStartOnly session before explicit user start, got %+v", visUser)
	}
	if !modUser.materializeLazySession(visUser[0]) {
		t.Fatal("explicit user materializeLazySession returned false")
	}
	if visUser[0].isLazyStandby() || visUser[0].ManualStartOnly {
		t.Fatalf("expected ManualStartOnly cleared after explicit launch, lazy=%v manualOnly=%v",
			visUser[0].isLazyStandby(), visUser[0].ManualStartOnly)
	}
	if ap := visUser[0].activePane(); ap == nil || !ap.Running {
		t.Fatalf("expected pane running after explicit launch, got %+v", ap)
	}

	afterLaunchSaved, afterLaunchActive := modUser.captureSavedWorkspaceTerminalsWithActive()
	if len(afterLaunchSaved) != 1 || afterLaunchSaved[0].ManualStartOnly {
		t.Fatalf("expected ManualStartOnly=false persisted after explicit user launch, got %+v", afterLaunchSaved)
	}

	// Next restart after explicit launch may restore as an active running terminal normally.
	modNext, _ := newTestCodeWSModule(t, false)
	modNext.term.Profiles = profiles
	defer func() { _ = modNext.Shutdown(context.Background()) }()
	modNext.codeWS.Data.LayoutMode = codews.LayoutDock
	modNext.codeWS.Data.ActiveWorkspaceFile = wsFile
	modNext.codeWS.Data.Folders = []codews.WorkspaceFolder{f}
	modNext.codeWS.Data.ActiveFolderID = f.ID
	modNext.codeWS.DockActiveWSKey = modNext.activeWorkspaceScopeKey()
	modNext.codeWS.Data.SavedTerminals = afterLaunchSaved
	modNext.codeWS.Data.WorkspaceActiveTerms = afterLaunchActive
	modNext.restoreSavedWorkspaceTerminals()
	modNext.ensureDockSynced()

	visNext := modNext.activeWorkspaceSessions()
	if len(visNext) != 1 {
		t.Fatalf("expected 1 restored session after explicit launch, got %d", len(visNext))
	}
	if visNext[0].isLazyStandby() {
		t.Fatal("expected explicitly launched active terminal to restore live on subsequent restart")
	}
	if ap := visNext[0].activePane(); ap == nil || !ap.Running {
		t.Fatalf("expected restored active terminal pane running, got %+v", ap)
	}
}
