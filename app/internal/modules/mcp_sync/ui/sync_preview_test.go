package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/secguard"
	syncmgr "agent_deck/internal/modules/mcp_sync"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func waitForUICallback(t *testing.T, ch <-chan func(), label string) {
	t.Helper()
	select {
	case fn := <-ch:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for UI callback: %s", label)
	}
}

func TestMCPSyncAllPreviewDefaultKeepsUncheckedAndOptInRemoves(t *testing.T) {
	home := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), "data")
	snapDir := filepath.Join(t.TempDir(), "snaps")

	// Seed existing Kiro entry for "docs" while Kiro is unchecked in AgentDeck
	kiroPath := filepath.Join(home, ".kiro", "settings", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(kiroPath), 0o755); err != nil {
		t.Fatal(err)
	}
	kiroOrig := `{"mcpServers":{"docs":{"url":"https://kiro-old.example.test/mcp","disabled":false}}}`
	if err := os.WriteFile(kiroPath, []byte(kiroOrig), 0o600); err != nil {
		t.Fatal(err)
	}

	h := newStubMCPSyncHost(false)
	h.dataDir = dataDir
	h.snapDir = snapDir
	h.envs = []envscan.Environment{
		{ID: "windows", Kind: envscan.KindWindows, Label: "Windows Test", HomeDir: home, IsPrimary: true},
	}

	fMCP := NewMCPFeature()
	if err := fMCP.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	fMCP.RegisterOverlays(h.Overlays())

	uiQueue := make(chan func(), 16)
	h.updateHook = func(fn func()) { uiQueue <- fn }

	ctrl := fMCP.Controller()
	ctrl.mcpServers = []appcfg.MCPServerConfig{
		{
			ID:        "docs",
			Name:      "Docs MCP",
			Transport: "http",
			URL:       "https://docs.example.test/mcp",
			EnabledAgents: map[string]bool{
				"claude": true,
				"kiro":   false,
			},
		},
	}
	// Attach a high-severity audit finding to verify it merges into the same preview modal
	st := ctrl.ensureMCPSecUI()
	st.AuditResults["docs"] = syncmgr.MCPAuditResult{
		ServerID:        "docs",
		ServerName:      "Docs MCP",
		Reachable:       true,
		ToolFingerprint: "fp-risk",
		RugPullDetected: true,
		RugPullDiff:     []string{"~ tool schema changed"},
		SecurityFindings: []secguard.Finding{
			{Code: "mcp_rug_pull", Severity: secguard.SeverityHigh, Detail: "~ tool schema changed"},
		},
	}

	// 1) Triggering Full Sync opens preview modal (does NOT immediately write or pop legacy Confirm)
	ctrl.guardedSyncAllMCP()
	if len(h.confirms) != 0 {
		t.Fatalf("expected preview modal instead of legacy Confirm dialog, got %d confirms", len(h.confirms))
	}
	if !ctrl.syncPreview.Open || h.Overlays().TopOpenID() != "mcp_sync_preview_modal" {
		t.Fatalf("expected mcp_sync_preview_modal open, got open=%v top=%q", ctrl.syncPreview.Open, h.Overlays().TopOpenID())
	}
	if ctrl.syncPreview.IncludeRemovals {
		t.Fatal("expected IncludeRemovals to default to false")
	}
	if len(ctrl.syncPreview.RiskyServers) != 1 || ctrl.syncPreview.RiskyServers[0].ServerID != "docs" {
		t.Fatalf("expected security audit risk merged into preview modal, got %+v", ctrl.syncPreview.RiskyServers)
	}

	// Wait for background PlanSyncAllMCP callback
	waitForUICallback(t, uiQueue, "plan sync all #1")

	if ctrl.syncPreview.Loading {
		t.Fatal("expected Loading == false after plan finished")
	}
	if len(ctrl.syncPreview.Plan.Adds) != 1 || ctrl.syncPreview.Plan.Adds[0].AgentID != "claude" {
		t.Fatalf("expected 1 add for claude, got %+v", ctrl.syncPreview.Plan.Adds)
	}
	if len(ctrl.syncPreview.Plan.Removes) != 1 || ctrl.syncPreview.Plan.Removes[0].AgentID != "kiro" {
		t.Fatalf("expected 1 real existing unchecked entry for kiro, got %+v", ctrl.syncPreview.Plan.Removes)
	}

	// Verify headless render of preview modal in default & opted-in states has zero untracked reads
	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			fMCP.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 760)
	tt.Frame()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected untracked reads in sync preview modal: %v", got)
	}

	// Mutating ctrl.mcpServers while preview is open must NOT alter locked plan execution
	ctrl.mcpServers[0].URL = "https://changed-after-open.example.test/mcp"

	// 2) Confirm with default IncludeRemovals == false -> writes claude with locked URL, PRESERVES kiro!
	ctrl.commitSyncAllMCPPreview()
	if ctrl.syncPreview.Open {
		t.Fatal("expected preview modal closed after commit")
	}
	waitForUICallback(t, uiQueue, "execute sync keep-unchecked")

	claudeRaw, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		t.Fatalf("expected claude config written: %v", err)
	}
	var claudeDoc map[string]map[string]map[string]any
	if err := json.Unmarshal(claudeRaw, &claudeDoc); err != nil {
		t.Fatalf("parse claude json: %v", err)
	}
	if gotURL := claudeDoc["mcpServers"]["docs"]["url"]; gotURL != "https://docs.example.test/mcp" {
		t.Fatalf("expected locked URL written to claude, got %v", gotURL)
	}

	kiroAfterDefault, err := os.ReadFile(kiroPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(kiroAfterDefault) != kiroOrig {
		t.Fatalf("default UI sync MUST NOT delete existing unchecked kiro entry; got: %s", string(kiroAfterDefault))
	}

	// 3) Open preview again, explicitly check IncludeRemovals = true, and confirm -> removes kiro entry!
	ctrl.mcpServers[0].URL = "https://docs.example.test/mcp"
	ctrl.guardedSyncAllMCP()
	waitForUICallback(t, uiQueue, "plan sync all #2")
	if len(ctrl.syncPreview.Plan.Removes) != 1 || ctrl.syncPreview.Plan.Removes[0].AgentID != "kiro" {
		t.Fatalf("expected kiro removal still offered in second preview, got %+v", ctrl.syncPreview.Plan.Removes)
	}
	ctrl.syncPreview.IncludeRemovals = true
	ctrl.modalRev.Bump()
	tt.Frame()

	ctrl.commitSyncAllMCPPreview()
	waitForUICallback(t, uiQueue, "execute sync with opt-in removal")

	kiroAfterOptIn, err := os.ReadFile(kiroPath)
	if err != nil {
		t.Fatal(err)
	}
	var kiroDoc map[string]map[string]any
	if err := json.Unmarshal(kiroAfterOptIn, &kiroDoc); err != nil {
		t.Fatalf("parse kiro json after opt-in remove: %v", err)
	}
	if _, exists := kiroDoc["mcpServers"]["docs"]; exists {
		t.Fatalf("expected kiro docs entry removed after explicit opt-in confirmation")
	}
}

func TestMCPSyncPreviewModalPlaysEnterAndExitAnimations(t *testing.T) {
	h := newStubMCPSyncHost(true)
	fMCP := NewMCPFeature()
	if err := fMCP.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	fMCP.RegisterOverlays(h.Overlays())
	ctrl := fMCP.Controller()

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			fMCP.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 760)
	tt.Frame()
	for i := 0; i < 40 && tt.Animating(); i++ {
		tt.Advance(50 * time.Millisecond)
	}

	ctrl.OpenSyncAllMCPPreview()
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected GPU enter animation for mcp_sync_preview_modal")
	}
	for i := 0; i < 60 && tt.Animating(); i++ {
		tt.Advance(50 * time.Millisecond)
	}
	if tt.Animating() {
		t.Fatal("enter animation did not settle for mcp_sync_preview_modal")
	}

	ctrl.syncPreview.Open = false
	ctrl.modalRev.Bump()
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected GPU exit animation for mcp_sync_preview_modal")
	}
	for i := 0; i < 60 && tt.Animating(); i++ {
		tt.Advance(50 * time.Millisecond)
	}
	if tt.Animating() {
		t.Fatal("exit animation did not settle for mcp_sync_preview_modal")
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads in mcp_sync_preview_modal: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites in mcp_sync_preview_modal: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects in mcp_sync_preview_modal: %v", got)
	}
}

func TestMCPSyncPreviewConfirmPreventsRemovalScopeDrift(t *testing.T) {
	home := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), "data")
	snapDir := filepath.Join(t.TempDir(), "snaps")

	kiroPath := filepath.Join(home, ".kiro", "settings", "mcp.json")
	geminiPath := filepath.Join(home, ".gemini", "settings.json")
	if err := os.MkdirAll(filepath.Dir(kiroPath), 0o755); err != nil {
		t.Fatal(err)
	}
	seedCfg := `{"mcpServers":{"docs":{"command":"dummy"}}}`
	if err := os.WriteFile(kiroPath, []byte(seedCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	h := newStubMCPSyncHost(false)
	h.dataDir = dataDir
	h.snapDir = snapDir
	h.envs = []envscan.Environment{
		{ID: "windows", Kind: envscan.KindWindows, Label: "Windows Test", HomeDir: home, IsPrimary: true},
	}

	fMCP := NewMCPFeature()
	if err := fMCP.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	fMCP.RegisterOverlays(h.Overlays())

	uiQueue := make(chan func(), 16)
	h.updateHook = func(fn func()) { uiQueue <- fn }

	ctrl := fMCP.Controller()
	ctrl.mcpServers = []appcfg.MCPServerConfig{
		{
			ID:        "docs",
			Name:      "docs",
			Transport: "stdio",
			Command:   "dummy",
			EnabledAgents: map[string]bool{
				"claude": true,
			},
		},
	}

	// 1) Open preview modal; preview shows ONLY Kiro removal.
	ctrl.guardedSyncAllMCP()
	waitForUICallback(t, uiQueue, "plan sync preview")
	if len(ctrl.syncPreview.Plan.Removes) != 1 || ctrl.syncPreview.Plan.Removes[0].AgentID != "kiro" {
		t.Fatalf("expected only kiro removal in preview, got %+v", ctrl.syncPreview.Plan.Removes)
	}

	// 2) While preview modal is open, Gemini receives a same-ID "docs" entry externally.
	if err := os.MkdirAll(filepath.Dir(geminiPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(geminiPath, []byte(seedCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3) User explicitly opts into removing the previewed item(s) and confirms.
	ctrl.syncPreview.IncludeRemovals = true
	ctrl.commitSyncAllMCPPreview()
	waitForUICallback(t, uiQueue, "execute preview with locked removal scope")

	// Kiro's previewed entry must be removed.
	kiroRaw, err := os.ReadFile(kiroPath)
	if err != nil {
		t.Fatal(err)
	}
	var kiroDoc map[string]map[string]any
	if err := json.Unmarshal(kiroRaw, &kiroDoc); err != nil {
		t.Fatalf("parse kiro json: %v", err)
	}
	if _, exists := kiroDoc["mcpServers"]["docs"]; exists {
		t.Fatalf("expected previewed kiro:docs removed, got %s", string(kiroRaw))
	}

	// Gemini's newly added entry MUST remain 100% intact.
	geminiRaw, err := os.ReadFile(geminiPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(geminiRaw) != seedCfg {
		t.Fatalf("gemini entry added after preview must remain intact, got %s", string(geminiRaw))
	}
}
