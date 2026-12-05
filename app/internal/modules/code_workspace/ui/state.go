package ui

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type codeWorkspaceSaveSnap struct {
	Path  string
	State codews.CodeWorkspaceState
}

// codeEditorTab represents an open editable source file tab in Code Workspace.
type codeEditorTab struct {
	Path                string
	Name                string
	RelPath             string
	FolderID            string
	Size                int64
	ModTime             time.Time
	DiskContent         string
	DiskLoaded          bool
	Loading             bool
	Saving              bool
	LoadGen             uint64
	TooLarge            bool
	IsBinary            bool
	LoadErr             string
	MarkdownPrev        bool
	SoftWrap            bool
	OrigBuf             *editor.Buffer
	EditBuf             *editor.Buffer
	State               *editor.State
	ExternalChanged     bool
	ExternalDiskContent string
	ExternalModTime     time.Time
	ExternalSize        int64
	AutoReloadedAt      time.Time
	PendingJumpLine     int
	PendingJumpCol      int
}

func (t *codeEditorTab) isMarkdown() bool {
	if t == nil {
		return false
	}
	ext := strings.ToLower(filepath.Ext(t.Path))
	return ext == ".md" || ext == ".markdown" || ext == ".mdx"
}

func (t *codeEditorTab) modified() bool {
	if t == nil || t.EditBuf == nil {
		return false
	}
	if t.EditBuf.Modified() {
		return true
	}
	if t.OrigBuf != nil && t.EditBuf.String() != t.OrigBuf.String() {
		return true
	}
	return false
}

// quickOpenModalState holds Ctrl+P Quick Open modal state.
type quickOpenModalState struct {
	Open        bool
	Query       string
	LastQuery   string
	SelectedIdx int
	Input       ui.Handle
	Hits        []codews.FileSearchHit
	Searching   bool
}

// dockTopStack represents one independent top-row stacked terminal group in Dock layout.
type dockTopStack struct {
	ID       string
	Order    []string
	ActiveID string
}

// termCardTabGroup represents horizontal sub-tabs hosted inside a single stacked terminal card.
type termCardTabGroup struct {
	HostID   string
	Tabs     []string
	ActiveID string
}

// codeWorkspaceUIState holds all runtime state for the Code Workspace module.
type codeWorkspaceUIState struct {
	StatePath            string
	Data                 codews.CodeWorkspaceState
	TreeFilter           string
	DirCache             map[string][]codews.DirEntry
	DirErrors            map[string]string
	DirLoading           map[string]bool
	DirDisplayLimit      map[string]int
	DirCacheGen          uint64
	QuickCmdCache        map[string][]codews.ProjectQuickCommand
	QuickCmdLoading      map[string]bool
	Tabs                 []*codeEditorTab
	ActiveTabPath        string
	ActiveTermID         string
	ActiveWSLTermID      string
	ActiveWinTermID      string
	StageTarget          string // "code" | "term:<sessionID>"
	StagePeekTermID      string
	MatrixCodeDrawerOpen bool
	StripFocusKey        string // "code" | "<sessionID>"
	StripScrollIntoKey   string
	CanvasViewportW      float32
	CanvasViewportH      float32
	CanvasLastMouseX     float32
	CanvasLastMouseY     float32
	CanvasHasLastMouse   bool
	CanvasFocusedWinID   string
	CanvasFocusedStack   string
	CanvasMidDragActive  bool
	CanvasMidLastX       float32
	CanvasMidLastY       float32
	CanvasPanHandle      ui.Handle
	CanvasInputFocused   bool
	CanvasDirty          bool
	CanvasSaveDue        time.Time
	DockCascadeW         float32
	DockCascadeH         float32
	DockPlacement        map[string]string
	DockTopStacks        []*dockTopStack
	DockFocusedStackID   string
	DockStackSeq         int
	DockBottomVisible    map[string]bool
	DockFocusedBottomID  string
	DockDemoSeeded       bool
	CardTabGroups        map[string]*termCardTabGroup
	QuickOpen            quickOpenModalState
	ManagedWorkspaces    []codews.WorkspaceSummary
	ImportModal          workspaceImportModalState
	CreateModal          workspaceCreateModalState
	RenameModal          workspaceRenameModalState
	WSFileQueue          *codeWSSaveQueue
	ActiveFileCorrupt    bool
	ActiveFileLoadErr    string
	ActiveCorruptPath    string
	WorkspaceFileDirty   bool
	WorkspaceSwitching   bool
	WorkspaceSwitchGen   uint64
	WorkspaceRevision    uint64
	WorkspaceEpoch       uint64
	Operation            *workspaceOperation
	DemoVirtualFile      map[string]string

	wsSaveQueue *uistore.SerialSaveQueue[codeWorkspaceSaveSnap]
	wsSaveFn    func(string, codews.CodeWorkspaceState) error
}

func (m *Module) initCodeWorkspaceState() {
	m.codeWS = codeWorkspaceUIState{
		Data:              codews.DefaultState(),
		DirCache:          map[string][]codews.DirEntry{},
		DirErrors:         map[string]string{},
		DirLoading:        map[string]bool{},
		DirDisplayLimit:   map[string]int{},
		QuickCmdCache:     map[string][]codews.ProjectQuickCommand{},
		QuickCmdLoading:   map[string]bool{},
		DockPlacement:     map[string]string{},
		DockBottomVisible: map[string]bool{},
		CardTabGroups:     map[string]*termCardTabGroup{},
		WSFileQueue:       newCodeWSSaveQueue(),
		StageTarget:       "code",
		StripFocusKey:     "code",
		DemoVirtualFile:   map[string]string{},
	}
}

func (m *Module) codeWorkspaceFilePath() string {
	if p := strings.TrimSpace(m.cfgPath()); p != "" {
		return filepath.Join(filepath.Dir(p), "code_workspace.json")
	}
	if d := strings.TrimSpace(m.dataDir()); d != "" {
		return filepath.Join(d, "config", "code_workspace.json")
	}
	return ""
}

func (m *Module) isWorkspaceMode() bool {
	if m.host != nil && m.host.ActiveModule() == host.ModuleCodeWorkspace {
		return true
	}
	return m.cfg().NormalizedSidebarMode() == "workspace"
}

func (m *Module) loadCodeWorkspaceData() {
	m.initCodeWorkspaceState()
	if m.isDemo() {
		m.seedDemoCodeWorkspace()
		if rawLay := strings.TrimSpace(os.Getenv("AGENT_DECK_DEMO_LAYOUT")); rawLay != "" {
			m.codeWS.Data.LayoutMode = codews.LayoutMode(strings.ToLower(rawLay))
			m.codeWS.Data.Normalize()
		}
		if rawPack := strings.TrimSpace(os.Getenv("AGENT_DECK_DEMO_ICON_PACK")); rawPack != "" {
			m.updateConfig(func(c *appcfg.Config) { c.FileIconTheme = rawPack })
		}
		if rawDockTop := strings.TrimSpace(os.Getenv("AGENT_DECK_DEMO_DOCK_TOP")); rawDockTop == "stack" || rawDockTop == "code" {
			m.codeWS.Data.Dock.TopMode = rawDockTop
		}
		if rawStackStyle := strings.TrimSpace(os.Getenv("AGENT_DECK_DEMO_STACK_STYLE")); rawStackStyle != "" {
			m.codeWS.Data.StackStyle = codews.StackStyle(strings.ToLower(rawStackStyle))
			m.codeWS.Data.Normalize()
		}
		m.seedDemoEmbeddedTerminals()
		m.syncWorkspaceFoldersToTerminalProjects()
		return
	}
	stPath := m.codeWorkspaceFilePath()
	m.codeWS.StatePath = stPath
	st, err := codews.LoadState(stPath)
	if err == nil {
		m.codeWS.Data = st
	}
	m.codeWS.Data.Normalize()
	if curWS := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile); curWS != "" && codews.IsAgentDeckWorkspaceFile(curWS) {
		doc, folders, lerr := codews.LoadWorkspaceFile(curWS)
		if lerr == nil {
			lastByID := make(map[string]string, len(m.codeWS.Data.Folders))
			for _, old := range m.codeWS.Data.Folders {
				if old.LastOpenedAt != "" {
					lastByID[old.ID] = old.LastOpenedAt
				}
			}
			for i := range folders {
				if ts := lastByID[folders[i].ID]; ts != "" {
					folders[i].LastOpenedAt = ts
				}
			}
			m.codeWS.Data.Folders = folders
			if strings.TrimSpace(doc.Name) != "" {
				m.codeWS.Data.ActiveWorkspaceName = doc.Name
			}
			m.codeWS.ActiveFileCorrupt = false
			m.codeWS.ActiveFileLoadErr = ""
			m.codeWS.ActiveCorruptPath = ""
			m.codeWS.WorkspaceFileDirty = false
		} else if !os.IsNotExist(lerr) {
			m.codeWS.ActiveFileCorrupt = true
			m.codeWS.ActiveFileLoadErr = lerr.Error()
			m.codeWS.ActiveCorruptPath = curWS
			m.codeWS.WorkspaceFileDirty = false
			m.toast(
				i18n.T("t_codews_toast_ws_corrupt"),
				filepath.Base(curWS)+": "+lerr.Error(),
				"error",
			)
		}
	}
	if m.shouldRunWorkspaceIOAsync() {
		m.refreshManagedWorkspacesAsync()
	} else {
		m.refreshManagedWorkspaces()
	}
	if m.codeWS.Data.ActiveFolderID == "" && len(m.codeWS.Data.Folders) > 0 {
		m.codeWS.Data.ActiveFolderID = m.codeWS.Data.Folders[0].ID
	}
	m.restoreSourceDrafts(m.codeWS.Data.SourceDrafts)
	validOpen := make([]string, 0, len(m.codeWS.Data.OpenFiles))
	for _, p := range m.codeWS.Data.OpenFiles {
		if info, serr := os.Stat(p); serr == nil && !info.IsDir() {
			if len(validOpen) < 12 {
				validOpen = append(validOpen, p)
				m.openWorkspaceFileInternal(p, false)
			}
		}
	}
	m.codeWS.Data.OpenFiles = validOpen
	if m.codeWS.Data.ActiveFilePath != "" {
		for _, t := range m.codeWS.Tabs {
			if equalPath(t.Path, m.codeWS.Data.ActiveFilePath) {
				m.codeWS.ActiveTabPath = t.Path
				break
			}
		}
	}
	if m.codeWS.ActiveTabPath == "" && len(m.codeWS.Tabs) > 0 {
		m.codeWS.ActiveTabPath = m.codeWS.Tabs[0].Path
	}
	m.syncWorkspaceFoldersToTerminalProjects()
}

func (m *Module) seedDemoCodeWorkspace() {
	f1 := codews.WorkspaceFolder{
		ID: "wsf_demo_agent_deck", Name: "agent_deck", Path: `D:\code\ssx\agent_deck`,
		Source: "vscode_workspace", WorkspaceFile: `D:\code\code.code-workspace`, Pinned: true,
	}
	f2 := codews.WorkspaceFolder{
		ID: "wsf_demo_llysc", Name: "llysc", Path: `D:\code\ssx\llysc`,
		Source: "vscode_workspace", WorkspaceFile: `D:\code\code.code-workspace`,
	}
	f3 := codews.WorkspaceFolder{
		ID: "wsf_demo_gemini", Name: "gemini-cli", Path: `D:\code\github\gemini-cli`,
		Source: "vscode_workspace", WorkspaceFile: `D:\code\code.code-workspace`,
	}

	m.codeWS.Data = codews.CodeWorkspaceState{
		Version:             1,
		ActiveWorkspaceFile: `D:\code\agent_deck.deck_ws.json`,
		ActiveWorkspaceName: "AgentDeck",
		RecentWorkspaces:    []string{`D:\code\agent_deck.deck_ws.json`, `D:\code\code.code-workspace`},
		FolderSortMode:      codews.FolderSortManual,
		Folders:             []codews.WorkspaceFolder{f1, f2, f3},
		ActiveFolderID:      f1.ID,
		ExpandedDirs: map[string]bool{
			f1.Path:                       true,
			filepath.Join(f1.Path, "app"): true,
			filepath.Join(f1.Path, "src"): true,
		},
		LayoutMode:             codews.LayoutBento,
		SidebarWidth:           262,
		SplitPercent:           50,
		BentoRightSplitPercent: 50,
		StripWidths:            map[string]string{},
		TerminalTarget:         "wsl:Ubuntu-24.04",
	}
	m.codeWS.Data.Normalize()
	m.codeWS.ManagedWorkspaces = []codews.WorkspaceSummary{
		{Path: `D:\code\agent_deck.deck_ws.json`, Name: "AgentDeck", FolderCount: 3, Managed: true, Exists: true},
		{Path: `D:\code\ai_labs.deck_ws.json`, Name: "AI Labs", FolderCount: 8, Managed: true, Exists: true},
	}

	mainPath := filepath.Join(f1.Path, "app", "main.go")
	vuePath := filepath.Join(f1.Path, "src", "App.vue")
	tsPath := filepath.Join(f1.Path, "src", "api.ts")
	readmePath := filepath.Join(f1.Path, "README.md")
	pkgPath := filepath.Join(f1.Path, "package.json")
	dockerPath := filepath.Join(f1.Path, "Dockerfile")
	claudePath := filepath.Join(f1.Path, "CLAUDE.md")

	m.codeWS.DirCache[f1.Path] = []codews.DirEntry{
		{Name: ".claude", Path: filepath.Join(f1.Path, ".claude"), IsDir: true, Hidden: true},
		{Name: "app", Path: filepath.Join(f1.Path, "app"), IsDir: true},
		{Name: "src", Path: filepath.Join(f1.Path, "src"), IsDir: true},
		{Name: "scripts", Path: filepath.Join(f1.Path, "scripts"), IsDir: true},
		{Name: "CLAUDE.md", Path: claudePath, Size: 1840, Ext: ".md"},
		{Name: "Dockerfile", Path: dockerPath, Size: 420, Ext: ""},
		{Name: "package.json", Path: pkgPath, Size: 512, Ext: ".json"},
		{Name: "pnpm-lock.yaml", Path: filepath.Join(f1.Path, "pnpm-lock.yaml"), Size: 8420, Ext: ".yaml"},
		{Name: "README.md", Path: readmePath, Size: 1240, Ext: ".md"},
	}
	m.codeWS.DirCache[filepath.Join(f1.Path, "app")] = []codews.DirEntry{
		{Name: "main.go", Path: mainPath, Size: 2048, Ext: ".go"},
		{Name: "go.mod", Path: filepath.Join(f1.Path, "app", "go.mod"), Size: 890, Ext: ".mod"},
	}
	m.codeWS.DirCache[filepath.Join(f1.Path, "src")] = []codews.DirEntry{
		{Name: "App.vue", Path: vuePath, Size: 1120, Ext: ".vue"},
		{Name: "api.ts", Path: tsPath, Size: 760, Ext: ".ts"},
	}
	m.codeWS.DirCache[filepath.Join(f1.Path, "scripts")] = []codews.DirEntry{
		{Name: "build.ps1", Path: filepath.Join(f1.Path, "scripts", "build.ps1"), Size: 3200, Ext: ".ps1"},
	}
	m.codeWS.DirCache[filepath.Join(f1.Path, ".claude")] = []codews.DirEntry{
		{Name: "settings.json", Path: filepath.Join(f1.Path, ".claude", "settings.json"), Size: 640, Ext: ".json"},
	}
	m.codeWS.DirCache[f2.Path] = []codews.DirEntry{
		{Name: "server_go", Path: filepath.Join(f2.Path, "server_go"), IsDir: true},
		{Name: "server", Path: filepath.Join(f2.Path, "server"), IsDir: true},
		{Name: "server_admin_ui", Path: filepath.Join(f2.Path, "server_admin_ui"), IsDir: true},
		{Name: "AGENTS.md", Path: filepath.Join(f2.Path, "AGENTS.md"), Size: 4096, Ext: ".md"},
	}
	m.codeWS.DirCache[f3.Path] = []codews.DirEntry{
		{Name: "packages", Path: filepath.Join(f3.Path, "packages"), IsDir: true},
		{Name: "package.json", Path: filepath.Join(f3.Path, "package.json"), Size: 1024, Ext: ".json"},
	}

	m.codeWS.QuickCmdCache[f1.Path] = []codews.ProjectQuickCommand{
		{Label: "go test ./...", Command: "go test ./...", Source: "go.mod", PreferEnv: "win"},
		{Label: "go vet ./...", Command: "go vet ./...", Source: "go.mod", PreferEnv: "win"},
		{Label: "pnpm dev", Command: "pnpm dev", Source: "package.json", PreferEnv: "win"},
	}

	m.codeWS.DemoVirtualFile[mainPath] = `package main

import (
	"log"

	"github.com/egoist/mygo"
)

func main() {
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
`
	m.codeWS.DemoVirtualFile[vuePath] = "<script setup lang=\"ts\">\nimport { ref } from 'vue'\nconst status = ref('ready')\n</script>\n\n<template>\n  <main class=\"deck-shell\">{{ status }}</main>\n</template>\n"
	m.codeWS.DemoVirtualFile[tsPath] = "export async function fetchHeatmap(endpoint: string) {\n  const res = await fetch(endpoint)\n  return res.json()\n}\n"
	m.codeWS.DemoVirtualFile[readmePath] = "# AgentDeck\n\nNative GPU AI Agent Workbench for Windows + WSL.\n\n- Multi-root `.code-workspace` explorer with Material & Catppuccin icons\n- Bento 1+2, Scrollable Strip, Stage Manager & 2x2 Supervisor Matrix\n"
	m.codeWS.DemoVirtualFile[pkgPath] = "{\n  \"name\": \"agent_deck\",\n  \"version\": \"1.0.0\",\n  \"scripts\": {\n    \"dev\": \"mygo dev\",\n    \"test\": \"go test ./...\"\n  }\n}\n"
	m.codeWS.DemoVirtualFile[dockerPath] = "FROM golang:1.27-alpine\nWORKDIR /app\nCOPY . .\nRUN go build -o agent_deck .\n"
	m.codeWS.DemoVirtualFile[claudePath] = "# CLAUDE.md\n\nWorkspace rules & Agent conventions for AgentDeck.\n"

	m.openWorkspaceFileInternal(mainPath, false)
	m.openWorkspaceFileInternal(vuePath, false)
	m.openWorkspaceFileInternal(readmePath, false)
	m.codeWS.ActiveTabPath = mainPath
}

func (m *Module) shouldRunWorkspaceIOAsync() bool {
	return m.window() != nil || m.uiUpdateHook != nil
}

func (m *Module) ensureStateSaveQueue() *uistore.SerialSaveQueue[codeWorkspaceSaveSnap] {
	if m.stateSavePart != nil {
		if q := m.stateSavePart.Queue(); q != nil {
			m.codeWS.wsSaveQueue = q
			return q
		}
	}
	if m.codeWS.wsSaveQueue == nil {
		m.codeWS.wsSaveQueue = uistore.NewSerialSaveQueue[codeWorkspaceSaveSnap](
			func(s codeWorkspaceSaveSnap) error {
				fn := m.codeWS.wsSaveFn
				if fn == nil {
					fn = codews.SaveStateAtomic
				}
				return fn(s.Path, s.State)
			},
			nil,
		)
	}
	return m.codeWS.wsSaveQueue
}

func (m *Module) snapshotCodeWorkspaceForSave() codews.CodeWorkspaceState {
	openFiles := make([]string, 0, len(m.codeWS.Tabs))
	for _, t := range m.codeWS.Tabs {
		openFiles = append(openFiles, t.Path)
	}
	m.codeWS.Data.OpenFiles = openFiles
	m.codeWS.Data.ActiveFilePath = m.codeWS.ActiveTabPath

	snap := m.codeWS.Data
	snap.Folders = append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)
	snap.RecentWorkspaces = append([]string(nil), m.codeWS.Data.RecentWorkspaces...)
	snap.OpenFiles = append([]string(nil), openFiles...)
	snap.ExpandedDirs = make(map[string]bool, len(m.codeWS.Data.ExpandedDirs))
	for k, v := range m.codeWS.Data.ExpandedDirs {
		if v {
			snap.ExpandedDirs[k] = true
		}
	}
	snap.StripWidths = make(map[string]string, len(m.codeWS.Data.StripWidths))
	for k, v := range m.codeWS.Data.StripWidths {
		if v != "" {
			snap.StripWidths[k] = v
		}
	}
	snap.Canvas.Zones = append([]codews.CanvasZone(nil), m.codeWS.Data.Canvas.Zones...)
	snap.Canvas.Windows = append([]codews.CanvasWindow(nil), m.codeWS.Data.Canvas.Windows...)
	if len(m.codeWS.Data.ScenePresets) > 0 {
		presets := make([]codews.ScenePreset, len(m.codeWS.Data.ScenePresets))
		for i, sp := range m.codeWS.Data.ScenePresets {
			cp := sp
			cp.FolderIDs = append([]string(nil), sp.FolderIDs...)
			cp.Canvas.Zones = append([]codews.CanvasZone(nil), sp.Canvas.Zones...)
			cp.Canvas.Windows = append([]codews.CanvasWindow(nil), sp.Canvas.Windows...)
			cp.TermSpecs = append([]codews.SceneTermSpec(nil), sp.TermSpecs...)
			presets[i] = cp
		}
		snap.ScenePresets = presets
	} else {
		snap.ScenePresets = nil
	}
	snap.SourceDrafts = m.snapshotSourceDrafts()
	return snap
}

func (m *Module) saveCodeWorkspaceAsync() {
	if !m.writable() || m.isDemo() {
		return
	}
	stPath := m.codeWS.StatePath
	if stPath == "" {
		stPath = m.codeWorkspaceFilePath()
		m.codeWS.StatePath = stPath
	}
	if stPath == "" {
		return
	}
	snap := m.snapshotCodeWorkspaceForSave()
	q := m.ensureStateSaveQueue()
	q.Enqueue(codeWorkspaceSaveSnap{Path: stPath, State: snap}, 0)
}

// flushCodeWorkspaceSync drains queued workspace state and .deck_ws.json saves synchronously before exit.
func (m *Module) flushCodeWorkspaceSync() error {
	return m.prepareCodeWorkspaceFlush()()
}

func (m *Module) prepareCodeWorkspaceFlush() func() error {
	if m.codeWS.Operation != nil {
		return func() error { return workspaceOperationBusyError() }
	}
	if m.isDemo() {
		return func() error { return nil }
	}
	if !m.writable() {
		for _, tab := range m.codeWS.Tabs {
			if tab.modified() {
				err := m.requireWritableWorkspace()
				return func() error { return err }
			}
		}
		return func() error { return nil }
	}
	m.saveCodeWorkspaceAsync()
	stateQ := m.ensureStateSaveQueue()
	fileQ := m.ensureWSFileQueue()
	wsPath := m.codeWS.Data.ActiveWorkspaceFile
	if codews.IsAgentDeckWorkspaceFile(wsPath) && !m.isActiveWorkspaceFileCorrupt(wsPath) &&
		(m.codeWS.WorkspaceFileDirty || fileQ.HasPendingOrErr(wsPath)) {
		m.syncActiveWorkspaceFileAsync()
	}
	return func() error {
		err := stateQ.Flush()
		wsErr := fileQ.FlushAll(wsPath)
		if err != nil {
			return err
		}
		return wsErr
	}
}

func (m *Module) retryLatestCodeWorkspaceSave() error {
	stateQ := m.ensureStateSaveQueue()
	if err := stateQ.RetryLatest(); err != nil {
		return err
	}
	return m.flushCodeWorkspaceSync()
}

func (m *Module) discardPendingCodeWorkspaceSave() {
	if m.stateSavePart != nil {
		m.stateSavePart.Discard()
	} else if m.codeWS.wsSaveQueue != nil {
		m.codeWS.wsSaveQueue.DiscardPending()
	}
	if m.codeWS.WSFileQueue != nil {
		m.codeWS.WSFileQueue.DiscardPending()
	}
}

// --- Folder & workspace management ---

func (m *Module) activeCodeFolder() *codews.WorkspaceFolder {
	for i := range m.codeWS.Data.Folders {
		if m.codeWS.Data.Folders[i].ID == m.codeWS.Data.ActiveFolderID {
			return &m.codeWS.Data.Folders[i]
		}
	}
	if len(m.codeWS.Data.Folders) > 0 {
		m.codeWS.Data.ActiveFolderID = m.codeWS.Data.Folders[0].ID
		return &m.codeWS.Data.Folders[0]
	}
	return nil
}

func (m *Module) sortedCodeFolders() []codews.WorkspaceFolder {
	q := strings.ToLower(strings.TrimSpace(m.codeWS.TreeFilter))
	out := make([]codews.WorkspaceFolder, 0, len(m.codeWS.Data.Folders))
	for _, f := range m.codeWS.Data.Folders {
		if q != "" && !strings.Contains(strings.ToLower(f.Name+" "+f.Path), q) {
			continue
		}
		out = append(out, f)
	}
	return codews.SortWorkspaceFolders(out, m.codeWS.Data.FolderSortMode)
}

func (m *Module) AddWorkspaceFolder(dirPath string) {
	m.AddWorkspaceFoldersBatch([]string{dirPath})
}

func (m *Module) ImportVSCodeWorkspaceFile(wsFilePath string) error {
	if m.workspaceChangesBlocked() {
		return workspaceOperationBusyError()
	}
	if err := m.requireWritableWorkspace(); err != nil {
		return err
	}
	clean := filepath.Clean(strings.TrimSpace(wsFilePath))
	folders, err := codews.ParseVSCodeWorkspaceFile(clean)
	if err != nil {
		return err
	}
	converted := make([]codews.WorkspaceFolder, 0, len(folders))
	for _, f := range folders {
		f.Source = "deck_workspace"
		f.WorkspaceFile = ""
		converted = append(converted, f)
	}
	merged, _ := codews.MergeImportedFolders(m.codeWS.Data.Folders, converted)
	wsFile, wsName := m.resolveActiveDeckWorkspaceTarget()
	if m.isActiveWorkspaceFileCorrupt(wsFile) {
		return i18n.NewError("t_codews_err_ws_corrupt_write", "Active workspace file is corrupted; fix it or switch to another workspace before saving", nil, nil)
	}
	for i := range merged {
		merged[i].Source = "deck_workspace"
		merged[i].WorkspaceFile = wsFile
	}
	if wsFile != "" && !m.isDemo() {
		if err := m.saveWorkspaceFileThroughQueueSync(wsFile, wsName, merged); err != nil {
			return err
		}
	}
	m.codeWS.Data.Folders = merged
	m.syncWorkspaceFoldersToTerminalProjects()
	m.codeWS.WorkspaceRevision++
	m.codeWS.Data.ActiveWorkspaceFile = wsFile
	m.codeWS.Data.ActiveWorkspaceName = wsName
	m.codeWS.WorkspaceFileDirty = false
	m.addRecentWorkspace(wsFile)
	if len(converted) > 0 && m.codeWS.Data.ActiveFolderID == "" {
		m.codeWS.Data.ActiveFolderID = converted[0].ID
	}
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.vscode.import", "workspace", nil)
	m.toast(
		i18n.T("t_codews_toast_ws_imported"),
		i18n.Tf("t_codews_toast_ws_imported_desc", i18n.Args{"file": filepath.Base(clean), "count": len(converted)}),
		"success",
	)
	return nil
}

func (m *Module) BrowseAndAddWorkspaceFolderAsync() {
	if !m.allowWorkspaceChange() {
		return
	}
	if m.isDemo() || m.disableDesktop() {
		m.toast(i18n.T("t_demo_mode_title"), i18n.T("t_codews_demo_browse_hint"), "info")
		return
	}
	epoch := m.codeWS.WorkspaceEpoch
	parent := m.window()
	title := i18n.T("t_codews_dialog_pick_folder")
	defDir := ""
	if af := m.activeCodeFolder(); af != nil {
		defDir = filepath.Dir(af.Path)
	}
	go func() {
		dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      parent,
			Title:       title,
			DefaultPath: defDir,
			Directory:   true,
			Multiple:    true,
		})
		if err != nil || len(dirs) == 0 {
			return
		}
		m.updateUI(func() {
			if !m.acceptWorkspaceFolderResult(epoch) {
				return
			}
			m.AddWorkspaceFoldersBatch(dirs)
		})
	}()
}

func (m *Module) BrowseAndImportVSCodeWorkspaceAsync() {
	if !m.allowWorkspaceChange() {
		return
	}
	if m.isDemo() || m.disableDesktop() {
		m.toast(i18n.T("t_demo_mode_title"), i18n.T("t_codews_demo_ws_hint"), "info")
		return
	}
	epoch := m.codeWS.WorkspaceEpoch
	parent := m.window()
	title := i18n.T("t_codews_dialog_pick_ws")
	defDir := ""
	if m.codeWS.Data.ActiveWorkspaceFile != "" {
		defDir = filepath.Dir(m.codeWS.Data.ActiveWorkspaceFile)
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      parent,
			Title:       title,
			DefaultPath: defDir,
			Filters: []mygo.FileFilter{
				{Name: "VS Code Workspace", Extensions: []string{"code-workspace"}},
				{Name: "All Files", Extensions: []string{"*"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		chosen := paths[0]
		m.updateUI(func() {
			if !m.acceptWorkspaceFolderResult(epoch) {
				return
			}
			if ierr := m.ImportVSCodeWorkspaceFile(chosen); ierr != nil {
				m.toast(i18n.T("t_codews_toast_ws_import_failed"), ierr.Error(), "error")
			}
		})
	}()
}

func (m *Module) RemoveWorkspaceFolder(folderID string) {
	if !m.allowWorkspaceChange() {
		return
	}
	out := make([]codews.WorkspaceFolder, 0, len(m.codeWS.Data.Folders))
	for _, f := range m.codeWS.Data.Folders {
		if f.ID == folderID {
			delete(m.codeWS.Data.ExpandedDirs, f.Path)
			continue
		}
		out = append(out, f)
	}
	m.codeWS.Data.Folders = out
	if m.codeWS.Data.ActiveFolderID == folderID {
		if len(out) > 0 {
			m.codeWS.Data.ActiveFolderID = out[0].ID
		} else {
			m.codeWS.Data.ActiveFolderID = ""
		}
	}
	m.markWorkspaceFoldersChanged()
	m.saveCodeWorkspaceAsync()
	m.syncActiveWorkspaceFileAsync()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.folder.remove", "workspace", nil)
}

func (m *Module) TogglePinWorkspaceFolder(folderID string) {
	if !m.allowWorkspaceChange() {
		return
	}
	for i := range m.codeWS.Data.Folders {
		if m.codeWS.Data.Folders[i].ID == folderID {
			m.codeWS.Data.Folders[i].Pinned = !m.codeWS.Data.Folders[i].Pinned
			break
		}
	}
	m.codeWS.Data.Folders = codews.SortWorkspaceFolders(m.codeWS.Data.Folders, codews.FolderSortManual)
	m.markWorkspaceFoldersChanged()
	m.saveCodeWorkspaceAsync()
	m.syncActiveWorkspaceFileAsync()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.folder.pin", "workspace", nil)
}

func (m *Module) RefreshCodeWorkspaceTree() {
	m.RefreshCodeWorkspaceTreeAsync()
}

func (m *Module) ensureDirLoaded(dirPath string) {
	if _, ok := m.codeWS.DirCache[dirPath]; ok {
		return
	}
	if m.isDemo() {
		return
	}
	if m.codeWS.DirLoading == nil {
		m.codeWS.DirLoading = map[string]bool{}
	}
	if m.codeWS.DirLoading[dirPath] {
		return
	}
	showHidden := m.codeWS.Data.ShowHiddenFiles
	gen := m.codeWS.DirCacheGen
	if !m.shouldRunWorkspaceIOAsync() {
		entries, err := codews.ListDirEntries(dirPath, showHidden)
		if err != nil {
			m.codeWS.DirErrors[dirPath] = err.Error()
			m.codeWS.DirCache[dirPath] = nil
			return
		}
		delete(m.codeWS.DirErrors, dirPath)
		m.codeWS.DirCache[dirPath] = entries
		return
	}
	m.codeWS.DirLoading[dirPath] = true
	go func() {
		entries, err := codews.ListDirEntries(dirPath, showHidden)
		m.updateUI(func() {
			if m.codeWS.DirCacheGen != gen {
				return
			}
			delete(m.codeWS.DirLoading, dirPath)
			if err != nil {
				m.codeWS.DirErrors[dirPath] = err.Error()
				m.codeWS.DirCache[dirPath] = nil
				return
			}
			delete(m.codeWS.DirErrors, dirPath)
			m.codeWS.DirCache[dirPath] = entries
		})
	}()
}

func (m *Module) ensureQuickCmdsLoaded(dirPath string) []codews.ProjectQuickCommand {
	if cmds, ok := m.codeWS.QuickCmdCache[dirPath]; ok {
		return cmds
	}
	if m.isDemo() {
		return nil
	}
	if m.codeWS.QuickCmdLoading == nil {
		m.codeWS.QuickCmdLoading = map[string]bool{}
	}
	if m.codeWS.QuickCmdLoading[dirPath] {
		return nil
	}
	gen := m.codeWS.DirCacheGen
	if !m.shouldRunWorkspaceIOAsync() {
		cmds := codews.DetectProjectQuickCommands(dirPath)
		m.codeWS.QuickCmdCache[dirPath] = cmds
		return cmds
	}
	m.codeWS.QuickCmdLoading[dirPath] = true
	go func() {
		cmds := codews.DetectProjectQuickCommands(dirPath)
		m.updateUI(func() {
			if m.codeWS.DirCacheGen != gen {
				return
			}
			delete(m.codeWS.QuickCmdLoading, dirPath)
			m.codeWS.QuickCmdCache[dirPath] = cmds
		})
	}()
	return nil
}

func (m *Module) toggleWorkspaceDirExpanded(dirPath string) {
	next := !m.codeWS.Data.ExpandedDirs[dirPath]
	if next {
		m.codeWS.Data.ExpandedDirs[dirPath] = true
		m.ensureDirLoaded(dirPath)
	} else {
		delete(m.codeWS.Data.ExpandedDirs, dirPath)
	}
	m.saveCodeWorkspaceAsync()
}

// --- Source Tabs: open / edit / save / jump ---

func (m *Module) activeCodeTab() *codeEditorTab {
	for _, t := range m.codeWS.Tabs {
		if equalPath(t.Path, m.codeWS.ActiveTabPath) {
			return t
		}
	}
	if len(m.codeWS.Tabs) > 0 {
		m.codeWS.ActiveTabPath = m.codeWS.Tabs[0].Path
		return m.codeWS.Tabs[0]
	}
	return nil
}

func (m *Module) findWorkspaceCodeTab(absPath string) *codeEditorTab {
	clean := filepath.Clean(strings.TrimSpace(absPath))
	if clean == "" || clean == "." {
		return nil
	}
	for _, t := range m.codeWS.Tabs {
		if t != nil && equalPath(t.Path, clean) {
			return t
		}
	}
	return nil
}

func (m *Module) tryApplyPendingWorkspaceJump() bool {
	if m.pendingJumpPath == "" {
		return false
	}
	tab := m.findWorkspaceCodeTab(m.pendingJumpPath)
	if tab == nil {
		m.pendingJumpPath = ""
		return false
	}
	if tab.Loading {
		return false
	}
	line, col := m.pendingJumpLine, m.pendingJumpCol
	m.pendingJumpPath = ""
	m.pendingJumpLine = 0
	m.pendingJumpCol = 0
	if tab.State == nil || tab.LoadErr != "" || tab.IsBinary || tab.TooLarge {
		return false
	}
	if tab.isMarkdown() && tab.MarkdownPrev {
		tab.MarkdownPrev = false
	}
	jumpCodeTabToLineCol(tab, line, col)
	if win := m.window(); win != nil {
		win.Update(func() {})
	}
	return true
}

func (m *Module) openWorkspaceFile(absPath string) {
	m.openWorkspaceFileInternal(absPath, true)
	if m.codeWS.Data.LayoutMode == codews.LayoutCanvas {
		m.codeWS.Data.Canvas.CodePanelOpen = true
		m.saveCodeWorkspaceAsync()
		m.trackFeature(telemetry.CategoryWorkspace, "workspace.file.open", "workspace", nil)
		return
	}
	if m.codeWS.Data.LayoutMode == codews.LayoutDock {
		m.codeWS.Data.Dock.TopMode = "code"
		m.saveCodeWorkspaceAsync()
		m.trackFeature(telemetry.CategoryWorkspace, "workspace.file.open", "workspace", nil)
		return
	}
	if m.codeWS.Data.LayoutMode == codews.LayoutTermOnly {
		m.codeWS.Data.LayoutMode = codews.LayoutBento
	}
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.file.open", "workspace", nil)
}

func (m *Module) openWorkspaceFileInternal(absPath string, focus bool) {
	clean := filepath.Clean(strings.TrimSpace(absPath))
	if clean == "" || clean == "." {
		return
	}
	for _, t := range m.codeWS.Tabs {
		if equalPath(t.Path, clean) {
			m.codeWS.ActiveTabPath = t.Path
			return
		}
	}

	tab := &codeEditorTab{
		Path:     clean,
		Name:     filepath.Base(clean),
		SoftWrap: true,
	}
	for _, f := range m.codeWS.Data.Folders {
		if rel, err := filepath.Rel(f.Path, clean); err == nil && !strings.HasPrefix(rel, "..") {
			tab.FolderID = f.ID
			tab.RelPath = f.Name + "/" + filepath.ToSlash(rel)
			break
		}
	}
	if tab.RelPath == "" {
		tab.RelPath = clean
	}

	m.codeWS.Tabs = append(m.codeWS.Tabs, tab)
	if focus || m.codeWS.ActiveTabPath == "" {
		m.codeWS.ActiveTabPath = tab.Path
	}

	if m.isDemo() {
		var content string
		if raw, ok := m.codeWS.DemoVirtualFile[clean]; ok {
			content = raw
		} else {
			content = fmt.Sprintf("// Demo preview for %s\n", tab.Name)
		}
		applyLoadedCodeTabResult(tab, codews.TextFileReadResult{
			Content: content,
			Size:    int64(len(content)),
			ModTime: time.Now().UTC(),
		}, nil)
		m.tryApplyPendingWorkspaceJump()
		return
	}

	tab.LoadGen++
	gen := tab.LoadGen
	if !m.shouldRunWorkspaceIOAsync() {
		res, err := codews.ReadEditableTextFile(clean, codews.DefaultMaxEditableFileBytes)
		applyLoadedCodeTabResult(tab, res, err)
		m.tryApplyPendingWorkspaceJump()
		return
	}
	tab.Loading = true
	go func() {
		res, err := codews.ReadEditableTextFile(clean, codews.DefaultMaxEditableFileBytes)
		m.updateUI(func() {
			if tab.LoadGen != gen {
				return
			}
			applyLoadedCodeTabResult(tab, res, err)
			m.tryApplyPendingWorkspaceJump()
		})
	}()
}

func applyLoadedCodeTabResult(tab *codeEditorTab, res codews.TextFileReadResult, err error) {
	if tab == nil {
		return
	}
	tab.Loading = false
	if err != nil {
		tab.LoadErr = err.Error()
		return
	}
	tab.LoadErr = ""
	tab.Size = res.Size
	tab.ModTime = res.ModTime
	tab.TooLarge = res.TooLarge
	tab.IsBinary = res.IsBinary
	tab.ExternalChanged = false
	tab.ExternalDiskContent = ""
	tab.ExternalModTime = time.Time{}
	tab.ExternalSize = 0
	if !res.TooLarge && !res.IsBinary {
		tab.DiskContent = res.Content
		tab.DiskLoaded = true
		origBuf := editor.NewBuffer(res.Content)
		editBuf := editor.NewBuffer(res.Content)
		lang := editor.LanguageForText(tab.Name, res.Content)
		origBuf.SetLanguage(lang)
		editBuf.SetLanguage(lang)
		tab.OrigBuf = origBuf
		tab.EditBuf = editBuf
		tab.State = &editor.State{
			Buffer:   editBuf,
			DiffBase: origBuf,
			SoftWrap: tab.SoftWrap,
		}
		if tab.PendingJumpLine > 0 {
			jumpCodeTabToLineCol(tab, tab.PendingJumpLine, tab.PendingJumpCol)
			tab.PendingJumpLine = 0
			tab.PendingJumpCol = 0
		}
	}
}

func (m *Module) reloadCodeTab(tab *codeEditorTab) {
	if tab == nil {
		return
	}
	if tab.modified() {
		target := tab
		m.confirm(host.ConfirmSpec{
			Title:        i18n.T("t_codews_dirty_reload_title"),
			Message:      i18n.Tf("t_codews_dirty_reload_msg", i18n.Args{"file": target.Name}),
			ConfirmLabel: i18n.T("t_codews_dirty_reload_confirm"),
			Danger:       true,
			OnConfirm: func() {
				m.reloadCodeTabForce(target)
			},
		})
		return
	}
	m.reloadCodeTabForce(tab)
}

func (m *Module) reloadCodeTabForce(tab *codeEditorTab) {
	if tab == nil {
		return
	}
	if m.isDemo() {
		raw := m.codeWS.DemoVirtualFile[tab.Path]
		tab.DiskContent = raw
		tab.DiskLoaded = true
		tab.ExternalChanged = false
		tab.ExternalDiskContent = ""
		tab.ExternalModTime = time.Time{}
		tab.ExternalSize = 0
		if tab.OrigBuf != nil && tab.EditBuf != nil {
			tab.OrigBuf.Set(raw)
			tab.EditBuf.Set(raw)
			tab.EditBuf.MarkSaved()
		}
		m.toast(i18n.T("t_codews_toast_reloaded"), tab.Name, "info")
		return
	}
	tab.LoadGen++
	gen := tab.LoadGen
	if !m.shouldRunWorkspaceIOAsync() {
		res, err := codews.ReadEditableTextFile(tab.Path, codews.DefaultMaxEditableFileBytes)
		applyLoadedCodeTabResult(tab, res, err)
		if err != nil {
			m.toast(i18n.T("t_codews_toast_reload_failed"), err.Error(), "error")
			return
		}
		m.toast(i18n.T("t_codews_toast_reloaded"), tab.Name, "info")
		return
	}
	tab.Loading = true
	filePath := tab.Path
	go func() {
		res, err := codews.ReadEditableTextFile(filePath, codews.DefaultMaxEditableFileBytes)
		m.updateUI(func() {
			if tab.LoadGen != gen {
				return
			}
			applyLoadedCodeTabResult(tab, res, err)
			if err != nil {
				m.toast(i18n.T("t_codews_toast_reload_failed"), err.Error(), "error")
				return
			}
			m.toast(i18n.T("t_codews_toast_reloaded"), tab.Name, "info")
		})
	}()
}

func checkCodeTabExternalConflict(tab *codeEditorTab) (changed bool, deleted bool, err error) {
	if tab == nil || tab.Path == "" {
		return false, false, nil
	}
	info, statErr := os.Stat(tab.Path)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			if tab.DiskLoaded || !tab.ModTime.IsZero() {
				return true, true, nil
			}
			return false, false, nil
		}
		return false, false, statErr
	}
	if info.IsDir() {
		return true, false, nil
	}
	res, rerr := codews.ReadEditableTextFile(tab.Path, codews.DefaultMaxEditableFileBytes)
	if rerr != nil {
		return false, false, rerr
	}
	if res.TooLarge || res.IsBinary {
		return true, false, nil
	}
	if tab.DiskLoaded {
		if res.Content != tab.DiskContent {
			return true, false, nil
		}
		return false, false, nil
	}
	if !tab.ModTime.IsZero() && (!info.ModTime().Equal(tab.ModTime) || info.Size() != tab.Size) {
		return true, false, nil
	}
	return false, false, nil
}

func (m *Module) saveActiveCodeTab() {
	m.saveCodeTab(m.activeCodeTab(), false)
}

func (m *Module) saveCodeTab(tab *codeEditorTab, forceOverwrite bool) {
	if tab == nil || tab.EditBuf == nil || tab.IsBinary || tab.TooLarge || tab.LoadErr != "" || tab.Loading || tab.Saving {
		return
	}
	content := tab.EditBuf.String()
	if m.isDemo() {
		m.codeWS.DemoVirtualFile[tab.Path] = content
		if tab.OrigBuf != nil {
			tab.OrigBuf.Set(content)
		}
		tab.EditBuf.MarkSaved()
		tab.DiskContent = content
		tab.DiskLoaded = true
		tab.Size = int64(len(content))
		tab.ModTime = time.Now().UTC()
		tab.ExternalChanged = false
		tab.ExternalDiskContent = ""
		tab.ExternalModTime = time.Time{}
		tab.ExternalSize = 0
		m.trackFeature(telemetry.CategoryWorkspace, "workspace.file.save", "workspace", nil)
		m.toast(i18n.T("t_codews_toast_saved"), tab.Name, "success")
		return
	}

	applySaved := func(mtime time.Time) {
		tab.Saving = false
		if tab.OrigBuf != nil {
			tab.OrigBuf.Set(content)
		}
		if tab.EditBuf != nil && tab.EditBuf.String() == content {
			tab.EditBuf.MarkSaved()
		}
		tab.DiskContent = content
		tab.DiskLoaded = true
		tab.Size = int64(len(content))
		tab.ModTime = mtime
		tab.ExternalChanged = false
		tab.ExternalDiskContent = ""
		tab.ExternalModTime = time.Time{}
		tab.ExternalSize = 0
		m.trackFeature(telemetry.CategoryWorkspace, "workspace.file.save", "workspace", nil)
		m.toast(i18n.T("t_codews_toast_saved"), tab.Name, "success")
	}

	openConflictModal := func(deleted bool) {
		tab.Saving = false
		msgKey := "t_codews_save_conflict_msg"
		if deleted {
			msgKey = "t_codews_save_conflict_deleted_msg"
		}
		target := tab
		m.confirm(host.ConfirmSpec{
			Title:        i18n.T("t_codews_save_conflict_title"),
			Message:      i18n.Tf(msgKey, i18n.Args{"file": target.Name}),
			ConfirmLabel: i18n.T("t_codews_save_conflict_overwrite"),
			Danger:       true,
			OnConfirm: func() {
				m.saveCodeTab(target, true)
			},
		})
		m.toast(i18n.T("t_codews_save_conflict_title"), target.Name, "warning")
	}

	baseline := *tab
	retrySave := func() error {
		changed, deleted, err := checkCodeTabExternalConflict(&baseline)
		if err != nil {
			return err
		}
		if changed {
			m.updateUI(func() { openConflictModal(deleted) })
			return fmt.Errorf("%s", i18n.T("t_codews_save_conflict_title"))
		}
		mtime, err := codews.SaveTextFileAtomic(baseline.Path, content)
		if err == nil {
			m.updateUI(func() { applySaved(mtime) })
		}
		return err
	}

	if !m.shouldRunWorkspaceIOAsync() {
		if !forceOverwrite {
			changed, deleted, cerr := checkCodeTabExternalConflict(tab)
			if cerr != nil {
				m.handlePossibleFileLockError(cerr, tab.Path, i18n.T("t_codews_op_save_file"), retrySave)
				return
			}
			if changed {
				openConflictModal(deleted)
				return
			}
		}
		mtime, err := codews.SaveTextFileAtomic(tab.Path, content)
		if err != nil {
			m.handlePossibleFileLockError(err, tab.Path, i18n.T("t_codews_op_save_file"), retrySave)
			return
		}
		applySaved(mtime)
		return
	}

	tab.Saving = true
	snapTab := *tab
	go func() {
		if !forceOverwrite {
			changed, deleted, cerr := checkCodeTabExternalConflict(&snapTab)
			if cerr != nil {
				m.updateUI(func() {
					tab.Saving = false
					m.handlePossibleFileLockError(cerr, tab.Path, i18n.T("t_codews_op_save_file"), retrySave)
				})
				return
			}
			if changed {
				m.updateUI(func() { openConflictModal(deleted) })
				return
			}
		}
		mtime, err := codews.SaveTextFileAtomic(snapTab.Path, content)
		m.updateUI(func() {
			if err != nil {
				tab.Saving = false
				m.handlePossibleFileLockError(err, tab.Path, i18n.T("t_codews_op_save_file"), retrySave)
				return
			}
			applySaved(mtime)
		})
	}()
}

func (m *Module) closeCodeTab(p string) {
	for _, t := range m.codeWS.Tabs {
		if equalPath(t.Path, p) {
			if t.modified() {
				targetPath := t.Path
				targetName := t.Name
				m.confirm(host.ConfirmSpec{
					Title:        i18n.T("t_codews_dirty_close_title"),
					Message:      i18n.Tf("t_codews_dirty_close_msg", i18n.Args{"file": targetName}),
					ConfirmLabel: i18n.T("t_codews_dirty_discard_close"),
					Danger:       true,
					OnConfirm: func() {
						m.closeCodeTabForce(targetPath)
					},
				})
				return
			}
			break
		}
	}
	m.closeCodeTabForce(p)
}

func (m *Module) closeCodeTabForce(p string) {
	idx := -1
	for i, t := range m.codeWS.Tabs {
		if equalPath(t.Path, p) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	m.codeWS.Tabs = append(m.codeWS.Tabs[:idx], m.codeWS.Tabs[idx+1:]...)
	if equalPath(m.codeWS.ActiveTabPath, p) {
		if len(m.codeWS.Tabs) == 0 {
			m.codeWS.ActiveTabPath = ""
		} else {
			if idx >= len(m.codeWS.Tabs) {
				idx = len(m.codeWS.Tabs) - 1
			}
			m.codeWS.ActiveTabPath = m.codeWS.Tabs[idx].Path
		}
	}
	m.saveCodeWorkspaceAsync()
}

func (m *Module) closeOtherCodeTabs(keepPath string) {
	var dirtyNames []string
	for _, t := range m.codeWS.Tabs {
		if !equalPath(t.Path, keepPath) && t.modified() {
			dirtyNames = append(dirtyNames, t.Name)
		}
	}
	if len(dirtyNames) > 0 {
		kp := keepPath
		m.confirm(host.ConfirmSpec{
			Title:        i18n.T("t_codews_dirty_close_title"),
			Message:      i18n.Tf("t_codews_dirty_close_multi_msg", i18n.Args{"count": len(dirtyNames), "files": strings.Join(dirtyNames, ", ")}),
			ConfirmLabel: i18n.T("t_codews_dirty_discard_close"),
			Danger:       true,
			OnConfirm: func() {
				m.closeOtherCodeTabsForce(kp)
			},
		})
		return
	}
	m.closeOtherCodeTabsForce(keepPath)
}

func (m *Module) closeOtherCodeTabsForce(keepPath string) {
	var kept []*codeEditorTab
	for _, t := range m.codeWS.Tabs {
		if equalPath(t.Path, keepPath) {
			kept = append(kept, t)
		}
	}
	m.codeWS.Tabs = kept
	m.codeWS.ActiveTabPath = keepPath
	m.saveCodeWorkspaceAsync()
}

func (m *Module) closeAllCodeTabs() {
	var dirtyNames []string
	for _, t := range m.codeWS.Tabs {
		if t.modified() {
			dirtyNames = append(dirtyNames, t.Name)
		}
	}
	if len(dirtyNames) > 0 {
		m.confirm(host.ConfirmSpec{
			Title:        i18n.T("t_codews_dirty_close_title"),
			Message:      i18n.Tf("t_codews_dirty_close_multi_msg", i18n.Args{"count": len(dirtyNames), "files": strings.Join(dirtyNames, ", ")}),
			ConfirmLabel: i18n.T("t_codews_dirty_discard_close"),
			Danger:       true,
			OnConfirm: func() {
				m.closeAllCodeTabsForce()
			},
		})
		return
	}
	m.closeAllCodeTabsForce()
}

func (m *Module) closeAllCodeTabsForce() {
	m.codeWS.Tabs = nil
	m.codeWS.ActiveTabPath = ""
	m.saveCodeWorkspaceAsync()
}

// --- Quick Open (Ctrl+P) ---

func (m *Module) OpenQuickOpenModal() {
	m.codeWS.QuickOpen.Open = true
	m.codeWS.QuickOpen.Query = ""
	m.codeWS.QuickOpen.LastQuery = "__init__"
	m.codeWS.QuickOpen.SelectedIdx = 0
	m.refreshQuickOpenHits("")
	m.codeWS.QuickOpen.Input.SelectAll()
	m.trackFeature(telemetry.CategoryShortcut, "workspace.quick_open", "workspace", nil)
}

func (m *Module) refreshQuickOpenHits(query string) {
	m.codeWS.QuickOpen.LastQuery = query
	m.codeWS.QuickOpen.SelectedIdx = 0
	if m.isDemo() {
		var hits []codews.FileSearchHit
		q := strings.ToLower(strings.TrimSpace(query))
		for p := range m.codeWS.DemoVirtualFile {
			name := filepath.Base(p)
			if q == "" || strings.Contains(strings.ToLower(p), q) {
				hits = append(hits, codews.FileSearchHit{
					FolderName: "agent_deck",
					RelPath:    name,
					AbsPath:    p,
					FileName:   name,
					Score:      80,
				})
			}
		}
		sort.Slice(hits, func(i, j int) bool { return hits[i].FileName < hits[j].FileName })
		m.codeWS.QuickOpen.Hits = hits
		return
	}
	m.refreshQuickOpenHitsCached(query)
}

// --- Workspace Win / WSL Terminal Integration ---

func (m *Module) workspaceAvailableWSLProfiles() []termkit.Profile {
	if len(m.term.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	var out []termkit.Profile
	for _, prof := range m.term.Profiles {
		if prof.Kind == "wsl" {
			out = append(out, prof)
		}
	}
	return out
}

func (m *Module) workspaceAvailableWinProfiles() []termkit.Profile {
	if len(m.term.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	var out []termkit.Profile
	for _, prof := range m.term.Profiles {
		if prof.Kind != "wsl" {
			out = append(out, prof)
		}
	}
	return out
}

func (m *Module) workspaceDefaultWinProfile() termkit.Profile {
	if len(m.term.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	for _, p := range m.term.Profiles {
		if p.Kind != "wsl" && strings.Contains(strings.ToLower(p.Program), "pwsh") {
			return p
		}
	}
	for _, p := range m.term.Profiles {
		if p.Kind != "wsl" && strings.Contains(strings.ToLower(p.Program), "powershell") {
			return p
		}
	}
	for _, p := range m.term.Profiles {
		if p.Kind != "wsl" {
			return p
		}
	}
	return m.defaultTerminalProfile()
}

func (m *Module) workspaceResolveTerminalTarget(targetOverride string) (prof termkit.Profile, isWSL bool, env envscan.Environment, err error) {
	envs := m.environments()
	target := strings.TrimSpace(targetOverride)
	if target == "" {
		target = strings.TrimSpace(m.codeWS.Data.TerminalTarget)
	}
	lowTarget := strings.ToLower(target)
	if strings.HasPrefix(lowTarget, "profile:") {
		wantID := strings.TrimSpace(target[8:])
		if len(m.term.Profiles) == 0 {
			m.refreshTerminalProfiles()
		}
		for _, p := range m.term.Profiles {
			if strings.EqualFold(p.ID, wantID) {
				if p.Kind == "wsl" {
					matchedEnv := envscan.Environment{ID: "wsl:" + strings.ToLower(p.Distro), Kind: envscan.KindWSL, Distro: p.Distro, Label: p.Name}
					for _, e := range envs {
						if e.Kind == envscan.KindWSL && strings.EqualFold(e.Distro, p.Distro) {
							matchedEnv = e
							break
						}
					}
					return p, true, matchedEnv, nil
				}
				winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows", IsPrimary: true}
				for _, e := range envs {
					if e.Kind == envscan.KindWindows {
						winEnv = e
						break
					}
				}
				return p, false, winEnv, nil
			}
		}
		return termkit.Profile{}, false, envscan.Environment{}, i18n.NewError(
			"t_codews_err_missing_profile",
			"Terminal profile {name} was not found",
			i18n.Args{"name": wantID},
			nil,
		)
	}
	if lowTarget == "wsl" || strings.HasPrefix(lowTarget, "wsl:") {
		distro := ""
		if strings.HasPrefix(lowTarget, "wsl:") {
			distro = strings.TrimSpace(target[4:])
		}
		for _, p := range m.workspaceAvailableWSLProfiles() {
			if distro == "" || strings.EqualFold(p.Distro, distro) {
				matchedEnv := envscan.Environment{ID: "wsl:" + strings.ToLower(p.Distro), Kind: envscan.KindWSL, Distro: p.Distro, Label: p.Name}
				for _, e := range envs {
					if e.Kind == envscan.KindWSL && strings.EqualFold(e.Distro, p.Distro) {
						matchedEnv = e
						break
					}
				}
				return p, true, matchedEnv, nil
			}
		}
		name := distro
		if name == "" {
			name = "WSL"
		}
		return termkit.Profile{}, false, envscan.Environment{}, i18n.NewError(
			"t_codews_err_missing_wsl_target",
			"WSL environment {name} was not found (launch aborted instead of falling back to Windows)",
			i18n.Args{"name": name},
			nil,
		)
	}
	winProf := m.workspaceDefaultWinProfile()
	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows", IsPrimary: true}
	for _, e := range envs {
		if e.Kind == envscan.KindWindows {
			winEnv = e
			break
		}
	}
	return winProf, false, winEnv, nil
}

func resolveSafeWindowsWorkDir(rawDir string, env envscan.Environment) string {
	d := strings.TrimSpace(rawDir)
	if d == "" {
		return strings.TrimSpace(env.HomeDir)
	}
	if _, u, ok := envscan.ToWSLUnixPath(d); ok {
		if win, ok := termkit.WSLToWindowsPath(u); ok {
			return win
		}
		return d
	}
	if strings.HasPrefix(d, "/") {
		if win, ok := termkit.WSLToWindowsPath(d); ok {
			return win
		}
		distro := env.Distro
		if distro == "" {
			distro, _, _ = envscan.ToWSLUnixPath(env.HomeDir)
		}
		if distro != "" && !strings.ContainsAny(distro, `/\`) {
			return `\\wsl.localhost\` + distro + strings.ReplaceAll(d, "/", `\`)
		}
	}
	return d
}

func (m *Module) LaunchWorkspaceTerminal(agentID, customCmd, titleOverride, targetOverride string, forceExternal bool) {
	_ = m.launchWorkspaceTerminalWithSlot(agentID, customCmd, titleOverride, targetOverride, forceExternal, "")
}

func (m *Module) launchWorkspaceTerminalWithSlot(agentID, customCmd, titleOverride, targetOverride string, forceExternal bool, dockSlot string) *embeddedTermSession {
	return m.launchWorkspaceTerminalCustom(m.activeCodeFolder(), "", agentID, customCmd, titleOverride, targetOverride, forceExternal, dockSlot)
}

func (m *Module) launchWorkspaceTerminalCustom(folder *codews.WorkspaceFolder, dirOverride, agentID, customCmd, titleOverride, targetOverride string, forceExternal bool, dockSlot string) *embeddedTermSession {
	prof, isWSL, env, err := m.workspaceResolveTerminalTarget(targetOverride)
	if err != nil {
		m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.FormatError(err), "error")
		return nil
	}

	workDir := ""
	projID := ""
	projName := ""
	baseDir := strings.TrimSpace(dirOverride)
	if folder != nil {
		projID = m.resolveOrSyncProjectIDForFolder(folder)
		projName = folder.Name
		if baseDir == "" {
			baseDir = folder.Path
		}
	} else if baseDir != "" {
		projID = m.matchWorkspaceFolderProjectID(baseDir)
		projName = filepath.Base(baseDir)
	}
	if baseDir != "" {
		if isWSL {
			if _, unixPath, ok := envscan.ToWSLUnixPath(baseDir); ok {
				workDir = unixPath
			} else if wslDir, ok := termkit.WindowsToWSLPath(baseDir); ok {
				workDir = wslDir
			} else {
				workDir = baseDir
			}
		} else {
			workDir = resolveSafeWindowsWorkDir(baseDir, env)
		}
	}

	if !isWSL && m.confirmCompatibleWindowsShell(prof, workDir, func(profileID string) {
		m.launchWorkspaceTerminalCustom(folder, dirOverride, agentID, customCmd, titleOverride, "profile:"+profileID, forceExternal, dockSlot)
	}) {
		return nil
	}

	cmd := strings.TrimSpace(customCmd)
	title := strings.TrimSpace(titleOverride)
	preset := termkit.FindAgentPreset(agentID)
	if cmd == "" && agentID != "" && agentID != "shell" {
		cmd = preset.Command
	}
	envTag := "Win"
	if isWSL {
		envTag = "WSL"
	}
	if title == "" {
		base := preset.ShortLabel
		if base == "" {
			if prof.Name != "" && (agentID == "" || agentID == "shell") {
				base = prof.Name
			} else {
				base = "Shell"
			}
		}
		if projName != "" {
			title = fmt.Sprintf("[%s] %s · %s", envTag, base, projName)
		} else {
			title = fmt.Sprintf("[%s] %s", envTag, base)
		}
	}

	req := host.TerminalLaunchRequest{
		Title:             title,
		WorkDir:           workDir,
		Command:           cmd,
		Env:               env,
		ProfileID:         prof.ID,
		ProjectID:         projID,
		AgentID:           agentID,
		ForceExternal:     forceExternal,
		StayInCurrentView: true,
	}

	metricKey := "workspace.launch." + strings.ToLower(envTag) + "_" + firstNonEmpty(strings.ToLower(agentID), "shell")
	if forceExternal {
		metricKey = "workspace.launch.ext_wt"
	}
	m.trackFeature(telemetry.CategoryLaunch, metricKey, "workspace", map[string]string{"env": strings.ToLower(envTag)})

	if forceExternal {
		if err := m.launchExternalTerminal(req); err != nil {
			m.toast(i18n.T("t_agents_toast_wt_launch_failed"), i18n.FormatError(err), "error")
		}
		return nil
	}

	sess, err := m.openEmbeddedTerminal(req)
	if err != nil {
		m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.FormatError(err), "error")
		return nil
	}
	m.finishWorkspaceTerminalLaunch(sess, isWSL, dockSlot)
	return sess
}

func (m *Module) finishWorkspaceTerminalLaunch(sess *embeddedTermSession, isWSL bool, dockSlot string) {
	if sess != nil {
		m.codeWS.ActiveTermID = sess.ID
		if isWSL {
			m.codeWS.ActiveWSLTermID = sess.ID
		} else {
			m.codeWS.ActiveWinTermID = sess.ID
		}
		if m.codeWS.Data.LayoutMode == codews.LayoutStrip {
			m.codeWS.StripFocusKey = sess.ID
		} else if m.codeWS.Data.LayoutMode == codews.LayoutStage && m.codeWS.StageTarget == "code" {
			m.codeWS.StagePeekTermID = sess.ID
		} else if m.codeWS.Data.LayoutMode == codews.LayoutCanvas {
			m.attachTerminalToCanvas(sess, true)
		} else if m.codeWS.Data.LayoutMode == codews.LayoutDock || dockSlot != "" {
			slot := dockSlot
			if slot == "" {
				if isWSL {
					slot = "top"
				} else {
					slot = "bottom"
				}
			}
			m.assignDockSessionPlacement(sess.ID, slot)
		}
	}
	if m.codeWS.Data.LayoutMode == codews.LayoutCodeOnly {
		m.codeWS.Data.LayoutMode = codews.LayoutBento
		m.saveCodeWorkspaceAsync()
	}
}

func (m *Module) workspaceFilteredTerminals() []*embeddedTermSession {
	if m.codeWS.Data.ShowAllTerminals {
		return m.term.Sessions
	}
	af := m.activeCodeFolder()
	if af == nil {
		return m.term.Sessions
	}
	wslPath, _ := termkit.WindowsToWSLPath(af.Path)
	_, unixFromUNC, hasUNC := envscan.ToWSLUnixPath(af.Path)
	syncedProjID := m.matchWorkspaceFolderProjectID(af.Path)

	out := make([]*embeddedTermSession, 0, len(m.term.Sessions))
	for _, s := range m.term.Sessions {
		if s.ProjectID == af.ID || (syncedProjID != "" && s.ProjectID == syncedProjID) {
			out = append(out, s)
			continue
		}
		if ap := s.activePane(); ap != nil {
			d := strings.TrimSpace(ap.currentDir())
			if d != "" && (pathWithinDir(d, af.Path) || (wslPath != "" && pathWithinDir(d, wslPath)) || (hasUNC && pathWithinDir(d, unixFromUNC))) {
				out = append(out, s)
			}
		}
	}
	return out
}

func (m *Module) workspaceActiveTerminalSession() *embeddedTermSession {
	list := m.workspaceFilteredTerminals()
	for _, s := range list {
		if s.ID == m.codeWS.ActiveTermID {
			return s
		}
	}
	for _, s := range list {
		if s.ID == m.term.ActiveSessionID {
			m.codeWS.ActiveTermID = s.ID
			return s
		}
	}
	if len(list) > 0 {
		m.codeWS.ActiveTermID = list[0].ID
		return list[0]
	}
	return nil
}

func (m *Module) runningTermCountForFolder(f codews.WorkspaceFolder) int {
	wslPath, _ := termkit.WindowsToWSLPath(f.Path)
	_, unixFromUNC, hasUNC := envscan.ToWSLUnixPath(f.Path)
	syncedProjID := m.matchWorkspaceFolderProjectID(f.Path)
	n := 0
	for _, s := range m.term.Sessions {
		if !s.hasRunningPane() {
			continue
		}
		if s.ProjectID == f.ID || (syncedProjID != "" && s.ProjectID == syncedProjID) {
			n++
			continue
		}
		if ap := s.activePane(); ap != nil {
			d := strings.TrimSpace(ap.currentDir())
			if d != "" && (pathWithinDir(d, f.Path) || (wslPath != "" && pathWithinDir(d, wslPath)) || (hasUNC && pathWithinDir(d, unixFromUNC))) {
				n++
			}
		}
	}
	return n
}

func (m *Module) setWorkspaceLayoutMode(mode codews.LayoutMode) {
	if m.codeWS.Data.LayoutMode == mode {
		return
	}
	m.codeWS.Data.LayoutMode = mode
	if mode != codews.LayoutStage {
		m.codeWS.StagePeekTermID = ""
	}
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategorySwitch, "workspace.layout.switch", "workspace", map[string]string{"layout": string(mode)})
}

func isSessionWSL(s *embeddedTermSession) bool {
	if s == nil {
		return false
	}
	if strings.EqualFold(s.Profile.Kind, "wsl") {
		return true
	}
	if ap := s.activePane(); ap != nil && ap.Spec.IsWSL {
		return true
	}
	return strings.HasPrefix(strings.ToUpper(strings.TrimSpace(s.displayTitle())), "[WSL]")
}

func (m *Module) workspaceBentoSlots() (wslList []*embeddedTermSession, winList []*embeddedTermSession, activeWSL *embeddedTermSession, activeWin *embeddedTermSession) {
	all := m.workspaceFilteredTerminals()
	for _, s := range all {
		if isSessionWSL(s) {
			wslList = append(wslList, s)
		} else {
			winList = append(winList, s)
		}
	}
	for _, s := range wslList {
		if s.ID == m.codeWS.ActiveWSLTermID {
			activeWSL = s
			break
		}
	}
	if activeWSL == nil && len(wslList) > 0 {
		activeWSL = wslList[0]
		m.codeWS.ActiveWSLTermID = activeWSL.ID
	}
	for _, s := range winList {
		if s.ID == m.codeWS.ActiveWinTermID {
			activeWin = s
			break
		}
	}
	if activeWin == nil && len(winList) > 0 {
		activeWin = winList[0]
		m.codeWS.ActiveWinTermID = activeWin.ID
	}
	if activeWSL != nil && activeWin != nil && activeWSL.ID == activeWin.ID {
		activeWin = nil
	}
	return wslList, winList, activeWSL, activeWin
}

func (m *Module) focusWorkspaceStage(target string) {
	if target == "" {
		target = "code"
	}
	m.codeWS.StageTarget = target
	if strings.HasPrefix(target, "term:") {
		tid := strings.TrimPrefix(target, "term:")
		if m.codeWS.StagePeekTermID == tid {
			m.codeWS.StagePeekTermID = ""
		}
		m.codeWS.ActiveTermID = tid
		m.selectTerminalSession(tid)
	}
	m.codeWS.Data.LayoutMode = codews.LayoutStage
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategorySwitch, "workspace.stage.focus", "workspace", map[string]string{"target": stageTargetKind(target)})
}

func stageTargetKind(target string) string {
	if strings.HasPrefix(target, "term:") {
		return "terminal"
	}
	return "code"
}

func (m *Module) toggleStageQuickPeek(sessID string) {
	if sessID == "" {
		m.codeWS.StagePeekTermID = ""
		return
	}
	if m.codeWS.StagePeekTermID == sessID {
		m.codeWS.StagePeekTermID = ""
		return
	}
	if m.codeWS.StageTarget == "term:"+sessID {
		m.codeWS.StageTarget = "code"
	}
	m.codeWS.StagePeekTermID = sessID
	m.trackFeature(telemetry.CategoryClick, "workspace.stage.peek", "workspace", nil)
}

func (m *Module) workspaceFindSessionByID(id string) *embeddedTermSession {
	if id == "" {
		return nil
	}
	for _, s := range m.term.Sessions {
		if s != nil && s.ID == id {
			return s
		}
	}
	return nil
}

func terminalTailPreviewLines(s *embeddedTermSession, maxLines int) []string {
	if s == nil || maxLines <= 0 {
		return nil
	}
	ap := s.activePane()
	if ap == nil {
		return nil
	}
	if ap.Term != nil {
		if !ap.TailPreviewAt.IsZero() && time.Since(ap.TailPreviewAt) < 500*time.Millisecond && ap.TailPreviewCount >= maxLines {
			if len(ap.TailPreview) <= maxLines {
				return ap.TailPreview
			}
			return ap.TailPreview[len(ap.TailPreview)-maxLines:]
		}
	}
	raw := ""
	if ap.Term != nil {
		raw = ap.OutputPreview.Text()
		if len(raw) > 4096 {
			raw = raw[len(raw)-4096:]
			for len(raw) > 0 && (raw[0]&0xC0) == 0x80 {
				raw = raw[1:]
			}
		}
	} else if len(ap.DemoLines) > 0 {
		raw = strings.Join(ap.DemoLines, "\n")
	}
	var nonEmpty []string
	if strings.TrimSpace(raw) != "" {
		cleaned, _ := termkit.CleanTerminalTranscript(raw, 24, 4096)
		rawLines := strings.Split(cleaned, "\n")
		for _, l := range rawLines {
			t := strings.TrimSpace(l)
			if t != "" {
				nonEmpty = append(nonEmpty, uikit.TruncateText(t, 44))
			}
		}
	}
	if ap.Term != nil {
		keep := max(maxLines, 6)
		if len(nonEmpty) > keep {
			nonEmpty = nonEmpty[len(nonEmpty)-keep:]
		}
		ap.TailPreview = nonEmpty
		ap.TailPreviewAt = time.Now()
		ap.TailPreviewCount = keep
	}
	if len(nonEmpty) > maxLines {
		return nonEmpty[len(nonEmpty)-maxLines:]
	}
	return nonEmpty
}

func (m *Module) stripColumnWidthPreset(key string) string {
	if m.codeWS.Data.StripWidths != nil {
		if v := m.codeWS.Data.StripWidths[key]; v == "narrow" || v == "normal" || v == "wide" {
			return v
		}
	}
	return "normal"
}

func (m *Module) stripColumnWidthPx(key string) float32 {
	preset := m.stripColumnWidthPreset(key)
	isCode := key == "code"
	switch preset {
	case "narrow":
		if isCode {
			return 440
		}
		return 390
	case "wide":
		if isCode {
			return 840
		}
		return 740
	default:
		if isCode {
			return 600
		}
		return 520
	}
}

func (m *Module) setStripColumnWidthPreset(key, preset string) {
	if m.codeWS.Data.StripWidths == nil {
		m.codeWS.Data.StripWidths = map[string]string{}
	}
	m.codeWS.Data.StripWidths[key] = preset
	m.saveCodeWorkspaceAsync()
}

func (m *Module) workspaceMatrixSessions() []*embeddedTermSession {
	src := m.workspaceFilteredTerminals()
	if len(src) == 0 && !m.codeWS.Data.ShowAllTerminals {
		src = m.term.Sessions
	}
	var attn, running, others []*embeddedTermSession
	for _, s := range src {
		switch {
		case s.NeedsAttention:
			attn = append(attn, s)
		case s.hasRunningPane():
			running = append(running, s)
		default:
			others = append(others, s)
		}
	}
	combined := make([]*embeddedTermSession, 0, len(src))
	combined = append(combined, attn...)
	combined = append(combined, running...)
	combined = append(combined, others...)
	if len(combined) > 4 {
		combined = combined[:4]
	}
	return combined
}

func equalPath(a, b string) bool {
	sa := strings.TrimSpace(a)
	sb := strings.TrimSpace(b)
	if sa == "" || sb == "" {
		return sa == sb
	}
	if dA, uA, okA := envscan.ToWSLUnixPath(sa); okA {
		dB, uB, okB := envscan.ToWSLUnixPath(sb)
		if !okB {
			return false
		}
		return strings.EqualFold(dA, dB) && path.Clean(uA) == path.Clean(uB)
	}
	if _, _, okB := envscan.ToWSLUnixPath(sb); okB {
		return false
	}
	if strings.HasPrefix(sa, "/") || strings.HasPrefix(sb, "/") {
		if !strings.HasPrefix(sa, "/") || !strings.HasPrefix(sb, "/") {
			return false
		}
		return path.Clean(sa) == path.Clean(sb)
	}
	return strings.EqualFold(filepath.Clean(sa), filepath.Clean(sb))
}

func pathWithinDir(target, base string) bool {
	t := strings.TrimSpace(target)
	b := strings.TrimSpace(base)
	if t == "" || b == "" {
		return false
	}
	if dB, uB, okB := envscan.ToWSLUnixPath(b); okB {
		dT, uT, okT := envscan.ToWSLUnixPath(t)
		if !okT || !strings.EqualFold(dT, dB) {
			return false
		}
		return unixPathWithinDir(uT, uB)
	}
	if strings.HasPrefix(b, "/") {
		if !strings.HasPrefix(t, "/") {
			return false
		}
		return unixPathWithinDir(t, b)
	}
	if strings.HasPrefix(t, "/") || envscan.IsWSLPath(t) {
		return false
	}
	ct := strings.ToLower(strings.TrimRight(filepath.ToSlash(filepath.Clean(t)), "/"))
	cb := strings.ToLower(strings.TrimRight(filepath.ToSlash(filepath.Clean(b)), "/"))
	if ct == "" || cb == "" {
		return false
	}
	if ct == cb {
		return true
	}
	return strings.HasPrefix(ct, cb+"/")
}

func unixPathWithinDir(target, base string) bool {
	ct := path.Clean(strings.ReplaceAll(target, `\`, "/"))
	cb := path.Clean(strings.ReplaceAll(base, `\`, "/"))
	if ct == cb {
		return true
	}
	if cb == "/" {
		return strings.HasPrefix(ct, "/")
	}
	return strings.HasPrefix(ct, cb+"/")
}
