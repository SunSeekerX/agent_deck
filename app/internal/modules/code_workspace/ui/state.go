package ui

import (
	"context"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	lsp "agent_deck/internal/drivers/lsp"
	sftpdrv "agent_deck/internal/drivers/sftp"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/filelock"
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

type fontSpecimenKey struct {
	sha256    string
	dark      bool
	size10    int
	secondary bool
	text      string
}

type fontSpecimenEntry struct {
	src ui.ImageSource
	w   int
	h   int
	err string
}

type tabPreviewRunners struct {
	load    uistore.LatestRunner
	svg     uistore.LatestRunner
	csv     uistore.LatestRunner
	archive uistore.LatestRunner
	sqlite  uistore.LatestRunner
	font    uistore.LatestRunner
	hash    uistore.LatestRunner
}

// codeEditorTab represents an open editable source file tab in Code Workspace.
type codeEditorTab struct {
	Path                  string
	Name                  string
	RelPath               string
	FolderID              string
	Size                  int64
	ModTime               time.Time
	DiskContent           string
	DiskLoaded            bool
	Loading               bool
	Saving                bool
	LoadGen               uint64
	TooLarge              bool
	IsBinary              bool
	LoadErr               string
	MarkdownPrev          bool
	SoftWrap              bool
	Pinned                bool
	Preview               bool
	LineEnding            string // "LF" | "CRLF"
	DiskLineEnding        string // "LF" | "CRLF" last loaded/saved on disk
	Encoding              string // normalized encoding ID ("utf-8", "utf-8-bom", "utf-16le", "gb18030", ...)
	DiskEncoding          string // encoding last loaded/saved on disk
	UserOverrodeEOL       bool
	UserOverrodeEncoding  bool
	UserOverrodeIndent    bool
	UserOverrodeWrap      bool
	DefaultIndent         editor.IndentStyle
	DefaultTabSize        int
	HasDefaultIndent      bool
	completions           map[*editor.State]*pendingCompletionSet
	Untitled              bool
	UntitledSeq           int
	ReadOnly              bool
	TruncatedPreview      bool
	PreviewMode           string // "" | "head" | "tail"
	MarkdownSplit         bool
	CustomLangName        string
	EditorConfig          codews.EditorConfigProps
	Vim                   *codews.VimState
	MergeConflicts        []codews.MergeConflict
	LSPDiags              []codews.DiagnosticItem
	RawLSPDiags           []lsp.Diagnostic
	LSPDiagActive         bool
	LSPDocVersion         int
	lspClientRef          *lsp.Client
	ActiveLSPID           string
	LSPInlaysGen          uint64
	LSPInlaysVer          uint64
	LSPSigText            string
	LSPSigParam           string
	LSPSigGen             uint64
	RemoteHostID          string
	RemotePath            string
	Diagnostics           []codews.DiagnosticItem
	DiagErrCount          int
	DiagWarnCount         int
	DiagGen               uint64
	DiagVer               uint64
	HoverGen              uint64
	DefGen                uint64
	editDebounceTimer     *time.Timer
	editDebounceGen       uint64
	lastWatchedEditVer    uint64
	closeAfterSave        bool
	saveRevision          uint64
	GitHeadBuf            *editor.Buffer
	GitHeadLoaded         bool
	GitHeadLoading        bool
	GitHeadGen            uint64
	ImageSource           ui.ImageSource
	ImageFormat           string
	ImageWidth            int
	ImageHeight           int
	ImageZoom             float32
	ImageFitMode          bool
	ImageBgMode           string // "" / "checker" | "light" | "dark"
	ImageIsCursor         bool
	ImageFrames           []codews.PreviewImageFrame
	ImageDecodedFrame     int
	ImageSelectedFrame    int
	InnerSplitPct         float32
	SVGViewMode           string // "" / "split" | "preview" | "source"
	SVGWidth              float32
	SVGHeight             float32
	SVGUnsupported        []string
	cachedSVGValid        bool
	cachedSVGVer          uint64
	cachedSVG             *ui.SVG
	cachedSVGErr          string
	svgParseTimer         *time.Timer
	svgQueuedVer          uint64
	svgRenderRev          uint64
	TableSourceMode       bool
	TableFilter           string
	cachedTableValid      bool
	cachedTableVer        uint64
	cachedTable           codews.TablePreviewData
	csvFilterTimer        *time.Timer
	TableFilteredIdx      []int
	TableFilteredQuery    string
	TableFilteredVer      uint64
	TableLoading          bool
	TableRenderRev        uint64
	IsArchive             bool
	ArchiveData           *codews.ArchivePreview
	ArchiveFilter         string
	ArchiveSelectedEntry  string
	ArchiveSelectedIdx    int
	ArchiveEntryLoading   bool
	ArchiveEntryErr       string
	ArchiveEntryText      string
	ArchiveEntryTruncated bool
	ArchiveEntryIsBinary  bool
	ArchiveEntryImage     ui.ImageSource
	ArchiveEntryImgW      int
	ArchiveEntryImgH      int
	ArchiveEntryGen       uint64
	IsSQLite              bool
	SQLiteTables          []codews.SQLiteTableInfo
	SQLiteSelectedTable   string
	SQLiteSubTab          string // "" / "data" | "schema"
	SQLiteCols            []codews.SQLiteColumnInfo
	SQLitePage            codews.SQLiteTablePage
	SQLiteTableLoading    bool
	SQLiteTableErr        string
	SQLiteTableGen        uint64
	previewRunners        *tabPreviewRunners
	IsFont                bool
	FontInfo              *codews.FontPreviewInfo
	FontSpecimenCache     map[fontSpecimenKey]fontSpecimenEntry
	FontSampleText        string
	FontSampleQueued      string
	FontRenderRev         uint64
	fontSampleTimer       *time.Timer
	HexPage               *codews.HexPage
	HexLoading            bool
	HexSHA256             string
	HexHashing            bool
	HexGen                uint64
	OrigBuf               *editor.Buffer
	EditBuf               *editor.Buffer
	State                 *editor.State
	SecondaryState        *editor.State
	EditorHandle          ui.Element
	SecondaryEditorHandle ui.Element
	ExternalChanged       bool
	ExternalDiskContent   string
	ExternalModTime       time.Time
	ExternalSize          int64
	AutoReloadedAt        time.Time
	PendingJumpLine       int
	PendingJumpCol        int
	autoSavePending       bool

	cachedDirtyValid bool
	cachedDirty      bool
	cachedEditBuf    *editor.Buffer
	cachedEditVer    uint64
	cachedOrigBuf    *editor.Buffer
	cachedOrigVer    uint64

	cachedMarkdownValid bool
	cachedMarkdownBuf   *editor.Buffer
	cachedMarkdownVer   uint64
	cachedMarkdownText  string

	cachedSymValid bool
	cachedSymBuf   *editor.Buffer
	cachedSymVer   uint64
	cachedSymbols  []codews.DocumentSymbol
}

func (t *codeEditorTab) isMarkdown() bool {
	if t == nil {
		return false
	}
	ext := strings.ToLower(filepath.Ext(t.Path))
	return ext == ".md" || ext == ".markdown" || ext == ".mdx"
}

func (t *codeEditorTab) invalidateCachedText() {
	if t == nil {
		return
	}
	t.cachedDirtyValid = false
	t.cachedMarkdownValid = false
	t.cachedMarkdownText = ""
	t.cachedSVGValid = false
	t.cachedTableValid = false
}

func (t *codeEditorTab) ensurePreviewRunners() *tabPreviewRunners {
	if t.previewRunners == nil {
		t.previewRunners = &tabPreviewRunners{}
	}
	return t.previewRunners
}

func (t *codeEditorTab) releasePreviewResources() {
	if t == nil {
		return
	}
	t.LoadGen++
	t.HexGen++
	t.ArchiveEntryGen++
	t.SQLiteTableGen++
	if t.editDebounceTimer != nil {
		t.editDebounceTimer.Stop()
		t.editDebounceTimer = nil
	}
	if t.svgParseTimer != nil {
		t.svgParseTimer.Stop()
		t.svgParseTimer = nil
	}
	if t.csvFilterTimer != nil {
		t.csvFilterTimer.Stop()
		t.csvFilterTimer = nil
	}
	if t.fontSampleTimer != nil {
		t.fontSampleTimer.Stop()
		t.fontSampleTimer = nil
	}
	if r := t.previewRunners; r != nil {
		r.load.Cancel()
		r.svg.Cancel()
		r.csv.Cancel()
		r.archive.Cancel()
		r.sqlite.Cancel()
		r.font.Cancel()
		r.hash.Cancel()
	}
	t.FontSpecimenCache = nil
	t.ImageFrames = nil
	t.FontInfo = nil
	t.ArchiveData = nil
	t.ImageDecodedFrame = -1
	t.ImageSource = nil
	t.ArchiveEntryImage = nil
	t.cachedSVG = nil
}

func (t *codeEditorTab) markdownText() string {
	if t == nil || t.EditBuf == nil {
		return ""
	}
	ver := t.EditBuf.Version()
	if t.cachedMarkdownValid && t.cachedMarkdownBuf == t.EditBuf && t.cachedMarkdownVer == ver {
		return t.cachedMarkdownText
	}
	txt := t.EditBuf.String()
	t.cachedMarkdownValid = true
	t.cachedMarkdownBuf = t.EditBuf
	t.cachedMarkdownVer = ver
	t.cachedMarkdownText = txt
	return txt
}

func (t *codeEditorTab) modified() bool {
	if t == nil || t.EditBuf == nil || t.TruncatedPreview {
		return false
	}
	if t.DiskLineEnding != "" && t.LineEnding != "" && !strings.EqualFold(t.LineEnding, t.DiskLineEnding) {
		return true
	}
	if t.DiskEncoding != "" && t.Encoding != "" && !strings.EqualFold(t.Encoding, t.DiskEncoding) {
		return true
	}
	if t.EditBuf.Modified() {
		return true
	}
	editVer := t.EditBuf.Version()
	var origVer uint64
	if t.OrigBuf != nil {
		origVer = t.OrigBuf.Version()
	}
	if t.cachedDirtyValid &&
		t.cachedEditBuf == t.EditBuf &&
		t.cachedOrigBuf == t.OrigBuf &&
		t.cachedEditVer == editVer &&
		t.cachedOrigVer == origVer {
		return t.cachedDirty
	}
	dirty := false
	if t.OrigBuf != nil {
		if el, okE := any(t.EditBuf).(interface{ Len() int }); okE {
			if ol, okO := any(t.OrigBuf).(interface{ Len() int }); okO && el.Len() != ol.Len() {
				dirty = true
			} else {
				dirty = t.EditBuf.String() != t.OrigBuf.String()
			}
		} else {
			dirty = t.EditBuf.String() != t.OrigBuf.String()
		}
	}
	t.cachedDirtyValid = true
	t.cachedDirty = dirty
	t.cachedEditBuf = t.EditBuf
	t.cachedEditVer = editVer
	t.cachedOrigBuf = t.OrigBuf
	t.cachedOrigVer = origVer
	return dirty
}

// quickOpenModalState holds Ctrl+P Quick Open modal state.
type quickOpenModalState struct {
	Open        bool
	Query       string
	LastQuery   string
	SelectedIdx int
	Input       *ui.TextInputElement
	Hits        []codews.FileSearchHit
	Searching   bool
}

// dockTopStack represents one independent top-row stacked terminal group in Dock layout.
type dockTopStack struct {
	ID       string
	Order    []string
	ActiveID string
}

// dockBottomZone represents one VS Code-style bottom terminal group (区),
// holding either a single terminal or multiple side-by-side split terminals.
type dockBottomZone struct {
	ID           string
	ActivePaneID string
	PaneIDs      []string
}

// dockWorkspaceRuntime stashes a workspace's live Dock layout so switching workspaces
// isolates terminals per workspace while keeping background terminal processes alive.
type dockWorkspaceRuntime struct {
	TopStacks             []*dockTopStack
	FocusedStackID        string
	TopActiveByFolder     map[string]string
	BottomZones           []*dockBottomZone
	ActiveBottomZoneID    string
	BottomActiveZoneByDir map[string]string
	ActiveSideByFolder    map[string]string
	FocusedBottomID       string
	BottomVisible         map[string]bool
	ActiveTermID          string
	ActiveWSLTermID       string
	ActiveWinTermID       string
}

// termCardTabGroup represents horizontal sub-tabs hosted inside a single stacked terminal card.
type termCardTabGroup struct {
	HostID   string
	Tabs     []string
	ActiveID string
}

type sortedFoldersCache struct {
	valid       bool
	fingerprint uint64
	sortMode    codews.FolderSortMode
	filter      string
	result      []codews.WorkspaceFolder
}

const (
	codeWorkspaceDragSaveDebounce  = 350 * time.Millisecond
	codeWorkspaceStateSaveDebounce = 120 * time.Millisecond
)

// codeWorkspaceUIState holds all runtime state for the Code Workspace module.
type codeWorkspaceUIState struct {
	StatePath                    string
	Data                         codews.CodeWorkspaceState
	TreeFilter                   string
	TermFilter                   string
	ExpandedFolderTerms          map[string]bool
	ExpandedDirTerms             map[string]bool
	StackOverflowExpanded        map[string]bool
	RenamingTermID               string
	RenameTermLocation           string
	RenameTermDraft              string
	RenameTermInput              *ui.TextInputElement
	RenameTermFocusPending       bool
	DirCache                     map[string][]codews.DirEntry
	DirMetaCache                 map[string]codews.DirMeta
	DirMetaFailed                map[string]bool
	DirMetaLoading               map[string]bool
	DirErrors                    map[string]string
	DirLoading                   map[string]uint64
	DirCacheGen                  uint64
	TreeRevision                 uint64
	TreeScroll                   *ui.ScrollState
	TreeStickyCache              []sidebarStickyItem
	treeRowsCache                sidebarTreeRowsCache
	recentSortAnchorOrder        []string
	recentSortAnchorFP           uint64
	QuickCmdCache                map[string][]codews.ProjectQuickCommand
	QuickCmdLoading              map[string]bool
	Tabs                         []*codeEditorTab
	ActiveTabPath                string
	navHistory                   []navLocation
	navIdx                       int
	navSuppress                  bool
	closedTabHistory             []string
	tabMRU                       []string
	mruCycleOrder                []string
	mruCycleIdx                  int
	mruCycleAt                   time.Time
	FocusedSplitPane             int // 0=primary, 1=secondary
	CompareSourcePath            string
	autoSaveTimers               map[string]*time.Timer
	autoSaveGens                 map[string]uint64
	diagTimers                   map[string]*time.Timer
	historyMu                    sync.Mutex
	LocalHistory                 *codews.LocalHistoryStore
	historyQueue                 *localHistoryWorker
	historyClosed                bool
	activeSaveWG                 editorWriteSet
	sftpMu                       sync.Mutex
	SFTP                         *sftpdrv.Manager
	LSP                          *lsp.Manager
	lspSyncMu                    sync.Mutex
	lspSyncQueues                map[string]*lspTabSyncQueue
	lspWriteDiskFileFn           func(path string, data []byte, perm os.FileMode) error
	EditorTearOuts               map[string]*editorTearOutEntry
	untitledSeq                  int
	zenModeActive                bool
	zenPrevLayout                codews.LayoutMode
	zenPrevSidebarCollapsed      bool
	TreeSelectedPath             string
	TreeSelectedIsDir            bool
	treeSelection                sidebarTreeSelection
	treeSelectionCount           *ui.Signal[int]
	treeRevealGeneration         uint64
	LastPasteSelectedPath        string
	TreeContainerHandle          ui.Element
	TreeClipboardPaths           []string
	TreeClipboardCut             bool
	TreeClipboardSeq             uint32
	TreeClipboardOSFP            string
	PendingRevealPath            string
	PendingRevealIfOffscreen     bool
	suppressAutoReveal           int
	ActiveTermID                 string
	ActiveWSLTermID              string
	ActiveWinTermID              string
	StageTarget                  string // "code" | "term:<sessionID>"
	StagePeekTermID              string
	MatrixCodeDrawerOpen         bool
	StripFocusKey                string // "code" | "<sessionID>"
	StripScrollIntoKey           string
	CanvasViewportW              float32
	CanvasViewportH              float32
	CanvasLastMouseX             float32
	CanvasLastMouseY             float32
	CanvasHasLastMouse           bool
	CanvasFocusedWinID           string
	CanvasFocusedStack           string
	CanvasMidDragActive          bool
	CanvasMidLastX               float32
	CanvasMidLastY               float32
	CanvasPanHandle              ui.Element
	CanvasInputFocused           bool
	CanvasPoseRev                *ui.Signal[uint64]
	CanvasGeomRev                *ui.Signal[uint64]
	CanvasZoomedOut              *ui.Signal[bool]
	CanvasDirty                  bool
	CanvasSaveDue                time.Time
	canvasIdx                    canvasIndexCache
	DockPlacement                map[string]string
	DockTopStacks                []*dockTopStack
	DockFocusedStackID           string
	DockTopActiveByFolder        map[string]string
	DockStackSeq                 int
	DockBottomVisible            map[string]bool
	DockFocusedBottomID          string
	DockBottomZones              []*dockBottomZone
	DockActiveBottomZoneID       string
	DockBottomActiveZoneByFolder map[string]string
	DockActiveSideByFolder       map[string]string
	DockBottomZoneSeq            int
	DockWorkspaceStates          map[string]*dockWorkspaceRuntime
	DockActiveWSKey              string
	UnassignedLegacyTerms        []codews.PersistedWorkspaceTerm
	DockDemoSeeded               bool
	CardTabGroups                map[string]*termCardTabGroup
	QuickOpen                    quickOpenModalState
	ManagedWorkspaces            []codews.WorkspaceSummary
	ImportModal                  workspaceImportModalState
	CreateModal                  workspaceCreateModalState
	RenameModal                  workspaceRenameModalState
	DeleteFolderModal            workspaceDeleteFolderModalState
	DeleteFolderModalSeq         uint64
	DeletingDirPaths             map[string]bool
	deletingPathsMu              sync.RWMutex
	deletingPathsSnap            []string
	inspectFolderLocksFn         func(path string) ([]filelock.LockerProcess, error)
	terminateFolderLocksFn       func(lockers []filelock.LockerProcess, force bool) []filelock.TerminateResult
	deleteFolderDiskFn           func(ctx context.Context, cleanPath string, isWSLUNC bool, distro, unixPath string, permanent bool) error
	WSFileQueue                  *codeWSSaveQueue
	ActiveFileCorrupt            bool
	ActiveFileLoadErr            string
	ActiveCorruptPath            string
	WorkspaceFileDirty           bool
	WorkspaceSwitching           bool
	WorkspaceSwitchGen           uint64
	WorkspaceRevision            uint64
	WorkspaceEpoch               uint64
	Operation                    *workspaceOperation
	DemoVirtualFile              map[string]string

	TopBarW                 float32
	TopBarWinW              float32
	folderIdx               *workspaceFolderIndex
	wsSaveQueue             *uistore.SerialSaveQueue[codeWorkspaceSaveSnap]
	wsSaveFn                func(string, codews.CodeWorkspaceState) error
	snapshotCaptureCount    uint64
	sortedFoldersCache      sortedFoldersCache
	PendingStartupOpenFiles []string
	LastTreeDir             string

	inRenderFrame    bool
	frameRenderSeq   uint64
	dockSyncedFrame  uint64
	sessionByID      map[string]*embeddedTermSession
	sessionByIDFrame uint64
	sessionByIDLen   int
	sessionByIDFirst *embeddedTermSession
	sessionByIDLast  *embeddedTermSession
	scopeCacheValid  bool
	scopeCacheKey    activeDockScopeCacheKey
	scopeCacheVal    dockScopeTarget
}

type dirMetaBatchItem struct {
	key  string
	gen  uint64
	meta codews.DirMeta
	err  error
}

type activeDockScopeCacheKey struct {
	uiRev          uint64
	treeRev        uint64
	dirGen         uint64
	folderID       string
	subDir         string
	scoped         bool
	sessCount      int
	activeTermID   string
	containerLen   int
	dirMetaLen     int
	dirMetaFailLen int
	scopedDirsLen  int
	folderCount    int
}

func (m *Module) initCodeWorkspaceState() {
	m.codeWS = codeWorkspaceUIState{
		Data:                codews.DefaultState(),
		DirCache:            map[string][]codews.DirEntry{},
		DirMetaCache:        map[string]codews.DirMeta{},
		DirMetaFailed:       map[string]bool{},
		DirMetaLoading:      map[string]bool{},
		DirErrors:           map[string]string{},
		DirLoading:          map[string]uint64{},
		ExpandedDirTerms:    map[string]bool{},
		QuickCmdCache:       map[string][]codews.ProjectQuickCommand{},
		QuickCmdLoading:     map[string]bool{},
		DockPlacement:       map[string]string{},
		DockBottomVisible:   map[string]bool{},
		DockWorkspaceStates: map[string]*dockWorkspaceRuntime{},
		CardTabGroups:       map[string]*termCardTabGroup{},
		WSFileQueue:         newCodeWSSaveQueue(),
		StageTarget:         "code",
		StripFocusKey:       "code",
		DemoVirtualFile:     map[string]string{},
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
	m.codeWS.zenModeActive = m.codeWS.Data.ZenModeActive
	m.codeWS.zenPrevLayout = m.codeWS.Data.ZenPrevLayout
	m.codeWS.zenPrevSidebarCollapsed = m.codeWS.Data.ZenPrevSidebarCollapsed
	m.codeWS.Data.Dock.BottomTileAll = false
	m.codeWS.DockActiveWSKey = m.activeWorkspaceScopeKey()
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
	startupOpen := make([]string, 0, min(len(m.codeWS.Data.OpenFiles), 12))
	seenStartup := make(map[string]bool, len(m.codeWS.Data.OpenFiles))
	for _, p := range m.codeWS.Data.OpenFiles {
		clean := cleanWorkspacePath(p)
		if clean == "" {
			continue
		}
		key := canonicalTabPathKey(clean)
		if key == "" || seenStartup[key] {
			continue
		}
		seenStartup[key] = true
		startupOpen = append(startupOpen, clean)
		if len(startupOpen) >= 12 {
			break
		}
	}
	if m.shouldRunWorkspaceIOAsync() {
		m.codeWS.Data.OpenFiles = startupOpen
		for _, p := range startupOpen {
			m.openWorkspaceFileInternalOpts(p, false, true)
		}
	} else if !m.disableDesktop() {
		// Defer startup open-file probing off the Init UI thread so cold WSL/UNC paths never stall window creation.
		m.codeWS.Data.OpenFiles = startupOpen
		pending := make([]string, 0, len(startupOpen))
		for _, p := range startupOpen {
			if m.findWorkspaceCodeTab(p) == nil {
				pending = append(pending, p)
			}
		}
		m.codeWS.PendingStartupOpenFiles = pending
	} else {
		for _, p := range startupOpen {
			m.openWorkspaceFileInternalOpts(p, false, true)
		}
		validOpen := make([]string, 0, len(m.codeWS.Tabs))
		for _, t := range m.codeWS.Tabs {
			if t != nil && len(validOpen) < 12 {
				validOpen = append(validOpen, t.Path)
			}
		}
		m.codeWS.Data.OpenFiles = validOpen
	}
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
	m.restoreSavedWorkspaceTerminals()
	m.syncTickNeedFlags()
}

func (m *Module) flushPendingStartupOpenFiles() {
	if len(m.codeWS.PendingStartupOpenFiles) == 0 {
		return
	}
	if !m.shouldRunWorkspaceIOAsync() && !m.disableDesktop() {
		return
	}
	pending := m.codeWS.PendingStartupOpenFiles
	m.codeWS.PendingStartupOpenFiles = nil
	for _, p := range pending {
		m.openWorkspaceFileInternalOpts(p, false, true)
	}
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
	m.syncTickNeedFlags()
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
	m.codeWS.zenModeActive = m.codeWS.Data.ZenModeActive
	m.codeWS.zenPrevLayout = m.codeWS.Data.ZenPrevLayout
	m.codeWS.zenPrevSidebarCollapsed = m.codeWS.Data.ZenPrevSidebarCollapsed
	m.codeWS.Data.Dock.BottomTileAll = false
	m.codeWS.DockActiveWSKey = m.activeWorkspaceScopeKey()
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
	m.codeWS.snapshotCaptureCount++
	openFiles := make([]string, 0, len(m.codeWS.Tabs)+len(m.codeWS.PendingStartupOpenFiles))
	for _, t := range m.codeWS.Tabs {
		if t == nil || t.Untitled {
			continue
		}
		openFiles = append(openFiles, t.Path)
	}
	for _, p := range m.codeWS.PendingStartupOpenFiles {
		dup := false
		for _, existing := range openFiles {
			if equalPath(existing, p) {
				dup = true
				break
			}
		}
		if !dup && len(openFiles) < 12 {
			openFiles = append(openFiles, p)
		}
	}
	m.codeWS.Data.OpenFiles = openFiles
	if m.codeWS.ActiveTabPath != "" {
		m.codeWS.Data.ActiveFilePath = m.codeWS.ActiveTabPath
	} else if len(m.codeWS.PendingStartupOpenFiles) == 0 {
		m.codeWS.Data.ActiveFilePath = ""
	}

	snap := m.codeWS.Data
	snap.Folders = append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)
	snap.RecentWorkspaces = append([]string(nil), m.codeWS.Data.RecentWorkspaces...)
	snap.RecentFiles = append([]string(nil), m.codeWS.Data.RecentFiles...)
	snap.EditorRulers = append([]int(nil), m.codeWS.Data.EditorRulers...)
	if len(m.codeWS.Data.Bookmarks) > 0 {
		snap.Bookmarks = make(map[string][]int, len(m.codeWS.Data.Bookmarks))
		for k, lines := range m.codeWS.Data.Bookmarks {
			if len(lines) > 0 {
				snap.Bookmarks[k] = append([]int(nil), lines...)
			}
		}
	} else {
		snap.Bookmarks = nil
	}
	snap.OpenFiles = append([]string(nil), openFiles...)
	snap.ExpandedDirs = make(map[string]bool, len(m.codeWS.Data.ExpandedDirs))
	for k, v := range m.codeWS.Data.ExpandedDirs {
		if v {
			snap.ExpandedDirs[k] = true
		}
	}
	if len(m.codeWS.Data.ContainerFolders) > 0 {
		snap.ContainerFolders = make(map[string]bool, len(m.codeWS.Data.ContainerFolders))
		for k, v := range m.codeWS.Data.ContainerFolders {
			snap.ContainerFolders[k] = v
		}
	} else {
		snap.ContainerFolders = nil
	}
	if len(m.codeWS.Data.ScopedSubDirs) > 0 {
		snap.ScopedSubDirs = make(map[string]bool, len(m.codeWS.Data.ScopedSubDirs))
		for k, v := range m.codeWS.Data.ScopedSubDirs {
			if v {
				snap.ScopedSubDirs[k] = true
			}
		}
	} else {
		snap.ScopedSubDirs = nil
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
	if len(m.codeWS.Data.FolderTemplates) > 0 {
		tpls := make([]codews.FolderTermTemplate, len(m.codeWS.Data.FolderTemplates))
		for i, tpl := range m.codeWS.Data.FolderTemplates {
			cp := tpl
			cp.Items = append([]codews.FolderTermTemplateItem(nil), tpl.Items...)
			tpls[i] = cp
		}
		snap.FolderTemplates = tpls
	} else {
		snap.FolderTemplates = nil
	}
	snap.SavedTerminals, snap.WorkspaceActiveTerms = m.captureSavedWorkspaceTerminalsWithActive()
	snap.SourceDrafts = m.snapshotSourceDrafts()
	return snap
}

func (m *Module) cancelDebouncedCodeWorkspaceSave() {
	m.wsSaveMu.Lock()
	m.wsSaveDebounceGen++
	if m.wsSaveDebounceTimer != nil {
		m.wsSaveDebounceTimer.Stop()
		m.wsSaveDebounceTimer = nil
	}
	m.wsSaveDueNano.Store(0)
	m.wsSaveMu.Unlock()
}

func (m *Module) scheduleCodeWorkspaceSaveDebounced(delay time.Duration) {
	if !m.writable() || m.isDemo() {
		return
	}
	if delay <= 0 {
		m.saveCodeWorkspaceNow()
		return
	}
	due := time.Now().Add(delay)
	m.wsSaveMu.Lock()
	m.wsSaveDebounceGen++
	gen := m.wsSaveDebounceGen
	if m.wsSaveDebounceTimer != nil {
		m.wsSaveDebounceTimer.Stop()
		m.wsSaveDebounceTimer = nil
	}
	m.wsSaveDueNano.Store(due.UnixNano())
	if m.shouldRunWorkspaceIOAsync() {
		m.wsSaveDebounceTimer = time.AfterFunc(delay, func() {
			m.updateUI(func() {
				m.fireDebouncedCodeWorkspaceSave(gen)
			})
		})
	}
	m.wsSaveMu.Unlock()
}

func (m *Module) fireDebouncedCodeWorkspaceSave(gen uint64) {
	m.wsSaveMu.Lock()
	if m.wsSaveDebounceGen != gen || m.wsSaveDueNano.Load() == 0 {
		m.wsSaveMu.Unlock()
		return
	}
	m.wsSaveDebounceTimer = nil
	m.wsSaveDueNano.Store(0)
	m.wsSaveMu.Unlock()
	m.saveCodeWorkspaceNow()
}

func (m *Module) flushDebouncedCodeWorkspaceSave(now time.Time) {
	due := m.wsSaveDueNano.Load()
	if due == 0 || now.UnixNano() < due {
		return
	}
	m.wsSaveMu.Lock()
	due = m.wsSaveDueNano.Load()
	if due == 0 || now.UnixNano() < due {
		m.wsSaveMu.Unlock()
		return
	}
	m.wsSaveDebounceGen++
	if m.wsSaveDebounceTimer != nil {
		m.wsSaveDebounceTimer.Stop()
		m.wsSaveDebounceTimer = nil
	}
	m.wsSaveDueNano.Store(0)
	m.wsSaveMu.Unlock()
	m.saveCodeWorkspaceNow()
}

// saveCodeWorkspaceAsync marks workspace state dirty and defers full snapshot collection
// (open drafts, terminal snapshots, expanded directories) until the debounce window elapses,
// coalescing rapid UI mutations into a single snapshot capture.
func (m *Module) saveCodeWorkspaceAsync() {
	m.scheduleCodeWorkspaceSaveDebounced(codeWorkspaceStateSaveDebounce)
}

// saveCodeWorkspaceNow captures the latest workspace state snapshot immediately on the UI thread
// and enqueues it to the serial async writer. Used by debounce expiry and synchronous quit flush.
func (m *Module) saveCodeWorkspaceNow() {
	m.cancelDebouncedCodeWorkspaceSave()
	if m.codeWS.CanvasDirty {
		m.codeWS.CanvasDirty = false
		m.codeWS.CanvasSaveDue = time.Time{}
		m.canvasSaveDueNano.Store(0)
	}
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
	m.saveEmbeddedCommandHistoryStoreAsync()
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
	m.cancelDebouncedCodeWorkspaceSave()
	if m.codeWS.CanvasDirty {
		m.codeWS.CanvasDirty = false
		m.codeWS.CanvasSaveDue = time.Time{}
		m.canvasSaveDueNano.Store(0)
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
	m.saveCodeWorkspaceNow()
	stateQ := m.ensureStateSaveQueue()
	fileQ := m.ensureWSFileQueue()
	wsPath := m.codeWS.Data.ActiveWorkspaceFile
	if codews.IsAgentDeckWorkspaceFile(wsPath) && !m.isActiveWorkspaceFileCorrupt(wsPath) &&
		(m.codeWS.WorkspaceFileDirty || fileQ.HasPendingOrErr(wsPath)) {
		m.syncActiveWorkspaceFileAsync()
	}
	return func() error {
		histErr := m.saveEmbeddedCommandHistoryStoreSync()
		err := stateQ.Flush()
		wsErr := fileQ.FlushAll(wsPath)
		if err != nil {
			return err
		}
		if wsErr != nil {
			return wsErr
		}
		return histErr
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
	m.cancelDebouncedCodeWorkspaceSave()
	if m.codeWS.CanvasDirty {
		m.codeWS.CanvasDirty = false
		m.codeWS.CanvasSaveDue = time.Time{}
		m.canvasSaveDueNano.Store(0)
	}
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

// activeWorkingDir 返回当前工作区生效的工作目录：若用户选中了活跃根目录下的子目录则返回该子目录，否则回退根目录路径。
func (m *Module) activeWorkingDir() string {
	af := m.activeCodeFolder()
	if af == nil {
		return ""
	}
	sub := strings.TrimSpace(m.codeWS.Data.ActiveSubDir)
	if sub != "" && pathWithinDir(sub, af.Path) {
		return filepath.Clean(sub)
	}
	return af.Path
}

// activeWorkingDirRel 返回当前选中子目录相对活跃根目录的斜杠分隔相对路径；位于根目录时返回空串。
func (m *Module) activeWorkingDirRel() string {
	af := m.activeCodeFolder()
	if af == nil {
		return ""
	}
	cur := m.activeWorkingDir()
	if cur == "" || equalPath(cur, af.Path) {
		return ""
	}
	if _, uRoot, okR := envscan.ToWSLUnixPath(af.Path); okR {
		if _, uCur, okC := envscan.ToWSLUnixPath(cur); okC {
			uRootClean := strings.TrimRight(path.Clean(uRoot), "/")
			uCurClean := strings.TrimRight(path.Clean(uCur), "/")
			if strings.HasPrefix(uCurClean, uRootClean+"/") {
				return strings.TrimPrefix(uCurClean, uRootClean+"/")
			}
		}
	}
	if rel, err := filepath.Rel(af.Path, cur); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return ""
}

func (m *Module) setActiveSubDirState(folderID, dirPath string) {
	if folderID != "" {
		m.codeWS.Data.ActiveFolderID = folderID
	}
	af := m.activeCodeFolder()
	clean := filepath.Clean(strings.TrimSpace(dirPath))
	if af == nil || clean == "" || equalPath(clean, af.Path) || !pathWithinDir(clean, af.Path) {
		m.codeWS.Data.ActiveSubDir = ""
		if af != nil {
			m.ensureDirMetaLoaded(af.Path)
			m.ensureQuickCmdsLoaded(af.Path)
		}
	} else {
		m.codeWS.Data.ActiveSubDir = clean
		m.ensureDirMetaLoaded(af.Path)
		m.ensureDirMetaLoaded(clean)
		// 异步预热链路上的父子目录元数据，使智能项目感知无需在渲染帧同步读盘
		for _, step := range codews.DirChainBetween(af.Path, clean) {
			m.ensureDirMetaLoaded(step)
		}
		m.ensureQuickCmdsLoaded(clean)
	}
	m.syncDockActiveTargetForCurrentFolder()
}

// setActiveSubDir 选中活跃根目录下的任意子目录作为当前工作目录（新建终端、快捷命令、Git 工具与上下终端坞作用域自动联动）。
func (m *Module) setActiveSubDir(folderID, dirPath string) {
	m.setActiveSubDirState(folderID, dirPath)
	m.codeWS.TreeRevision++
	m.saveCodeWorkspaceAsync()
	m.bumpFolderSelection()
}

// selectAndToggleWorkspaceSubDir 合并点击目录行的「设工作路径 + 切展开状态」为单次原子状态更新与单次防抖保存。
func (m *Module) selectAndToggleWorkspaceSubDir(folderID, rootPath, dirPath string) bool {
	m.selectSingleTreePath("d:"+folderID+":"+dirPath, dirPath, true)
	m.focusSidebarTree()
	m.setActiveSubDirState(folderID, dirPath)
	next := !m.isWorkspaceDirExpanded(folderID, rootPath, dirPath)
	m.setWorkspaceDirExpandedState(folderID, rootPath, dirPath, next)
	m.codeWS.TreeRevision++
	m.saveCodeWorkspaceAsync()
	m.bumpFolderSelection()
	return next
}

// clearActiveSubDir 清除子目录聚焦并回到当前工作区根目录。
func (m *Module) clearActiveSubDir() {
	if m.codeWS.Data.ActiveSubDir == "" {
		return
	}
	m.codeWS.Data.ActiveSubDir = ""
	if af := m.activeCodeFolder(); af != nil {
		m.ensureQuickCmdsLoaded(af.Path)
	}
	m.syncDockActiveTargetForCurrentFolder()
	m.codeWS.TreeRevision++
	m.saveCodeWorkspaceAsync()
	m.bumpFolderSelection()
}

// --- 智能子项目感知与项目集合目录管理 ---

const scopedExpandedDirPrefix = "dir::"

func scopedExpandedDirKey(folderID, rootPath, dirPath string) string {
	clean := cleanWorkspacePath(dirPath)
	if folderID == "" || equalPath(clean, rootPath) {
		return clean
	}
	return scopedExpandedDirPrefix + folderID + "::" + clean
}

func splitExpandedDirKey(rawKey string) (folderID, dirPath string) {
	if strings.HasPrefix(rawKey, scopedExpandedDirPrefix) {
		rest := rawKey[len(scopedExpandedDirPrefix):]
		if idx := strings.Index(rest, "::"); idx > 0 {
			return rest[:idx], rest[idx+2:]
		}
	}
	return "", rawKey
}

func (m *Module) isOtherRootFolderPath(folderID, dirPath string) bool {
	for _, f := range m.codeWS.Data.Folders {
		if f.ID != folderID && equalPath(f.Path, dirPath) {
			return true
		}
	}
	return false
}

func (m *Module) isWorkspaceDirExpanded(folderID, rootPath, dirPath string) bool {
	if m.codeWS.Data.ExpandedDirs == nil {
		return false
	}
	clean := cleanWorkspacePath(dirPath)
	if folderID == "" || equalPath(clean, rootPath) {
		return m.codeWS.Data.ExpandedDirs[clean] || m.codeWS.Data.ExpandedDirs[dirPath]
	}
	scoped := scopedExpandedDirKey(folderID, rootPath, clean)
	if m.codeWS.Data.ExpandedDirs[scoped] {
		return true
	}
	// 向下兼容旧版配置文件中以裸路径保存的非冲突子目录展开态（绝不与另一独立根文件夹串位展开）
	if (m.codeWS.Data.ExpandedDirs[clean] || m.codeWS.Data.ExpandedDirs[dirPath]) && !m.isOtherRootFolderPath(folderID, clean) {
		return true
	}
	return false
}

func (m *Module) setWorkspaceDirExpandedState(folderID, rootPath, dirPath string, expanded bool) bool {
	if m.codeWS.Data.ExpandedDirs == nil {
		m.codeWS.Data.ExpandedDirs = map[string]bool{}
	}
	clean := cleanWorkspacePath(dirPath)
	if clean == "" {
		return false
	}
	key := scopedExpandedDirKey(folderID, rootPath, clean)
	if expanded {
		already := m.codeWS.Data.ExpandedDirs[key]
		m.codeWS.Data.ExpandedDirs[key] = true
		m.ensureDirLoaded(clean)
		return !already
	}
	delete(m.codeWS.Data.ExpandedDirs, key)
	if key != clean && !m.isOtherRootFolderPath(folderID, clean) {
		delete(m.codeWS.Data.ExpandedDirs, clean)
		delete(m.codeWS.Data.ExpandedDirs, dirPath)
	}
	return true
}

func (m *Module) setWorkspaceDirExpanded(folderID, rootPath, dirPath string, expanded bool) {
	if !m.setWorkspaceDirExpandedState(folderID, rootPath, dirPath, expanded) {
		return
	}
	m.codeWS.TreeRevision++
	m.saveCodeWorkspaceAsync()
	m.sidebarRev.Bump()
}

func (m *Module) toggleWorkspaceDirExpandedInFolder(folderID, rootPath, dirPath string) bool {
	next := !m.isWorkspaceDirExpanded(folderID, rootPath, dirPath)
	m.setWorkspaceDirExpanded(folderID, rootPath, dirPath, next)
	return next
}

// CollapseAllWorkspaceDirs 一键折叠当前工作区所有已展开的根目录、子目录与侧栏终端子列表（对齐 VS Code Collapse Folders）。
func (m *Module) CollapseAllWorkspaceDirs() {
	m.codeWS.Data.ExpandedDirs = map[string]bool{}
	m.codeWS.ExpandedFolderTerms = map[string]bool{}
	m.codeWS.ExpandedDirTerms = map[string]bool{}
	m.codeWS.TreeRevision++
	m.saveCodeWorkspaceAsync()
	m.sidebarRev.Bump()
	m.trackFeature(telemetry.CategoryClick, "workspace.tree.collapse_all", "workspace", nil)
}

func (m *Module) ensureDirMetaLoaded(dirPath string) {
	clean := filepath.Clean(strings.TrimSpace(dirPath))
	if clean == "" || clean == "." || m.isDemo() {
		return
	}
	key := codews.PathKey(clean)
	if key == "" {
		return
	}
	if m.codeWS.DirMetaCache == nil {
		m.codeWS.DirMetaCache = map[string]codews.DirMeta{}
	}
	if _, ok := m.codeWS.DirMetaCache[key]; ok {
		return
	}
	if m.codeWS.DirMetaFailed != nil && m.codeWS.DirMetaFailed[key] {
		return
	}
	if m.codeWS.DirMetaLoading == nil {
		m.codeWS.DirMetaLoading = map[string]bool{}
	}
	if m.codeWS.DirMetaLoading[key] {
		return
	}
	gen := m.codeWS.DirCacheGen
	if !m.shouldRunWorkspaceIOAsync() {
		if meta, err := codews.DetectDirMeta(clean); err == nil {
			m.codeWS.DirMetaCache[key] = meta
			m.codeWS.TreeRevision++
			m.codeWS.scopeCacheValid = false
		} else {
			if m.codeWS.DirMetaFailed == nil {
				m.codeWS.DirMetaFailed = map[string]bool{}
			}
			m.codeWS.DirMetaFailed[key] = true
		}
		return
	}
	m.codeWS.DirMetaLoading[key] = true
	go func() {
		meta, err := codews.DetectDirMeta(clean)
		if m.uiUpdateHook != nil {
			m.updateUI(func() {
				m.applyDirMetaBatch([]dirMetaBatchItem{{key: key, gen: gen, meta: meta, err: err}})
			})
			return
		}
		m.enqueueDirMetaResult(dirMetaBatchItem{key: key, gen: gen, meta: meta, err: err})
	}()
}

func (m *Module) enqueueDirMetaResult(item dirMetaBatchItem) {
	m.dirMetaBatchMu.Lock()
	m.dirMetaPending = append(m.dirMetaPending, item)
	shouldSchedule := !m.dirMetaFlushScheduled
	if shouldSchedule {
		m.dirMetaFlushScheduled = true
	}
	m.dirMetaBatchMu.Unlock()
	if !shouldSchedule {
		return
	}
	time.AfterFunc(24*time.Millisecond, func() {
		m.dirMetaBatchMu.Lock()
		batch := m.dirMetaPending
		m.dirMetaPending = nil
		m.dirMetaFlushScheduled = false
		m.dirMetaBatchMu.Unlock()
		if len(batch) == 0 || m.quittingAtomic.Load() {
			return
		}
		m.updateUI(func() {
			m.applyDirMetaBatch(batch)
		})
	})
}

func (m *Module) applyDirMetaBatch(batch []dirMetaBatchItem) {
	anyOK := false
	for _, item := range batch {
		if m.codeWS.DirCacheGen != item.gen || !m.codeWS.DirMetaLoading[item.key] {
			continue
		}
		delete(m.codeWS.DirMetaLoading, item.key)
		if item.err != nil {
			if m.codeWS.DirMetaFailed == nil {
				m.codeWS.DirMetaFailed = map[string]bool{}
			}
			m.codeWS.DirMetaFailed[item.key] = true
			continue
		}
		delete(m.codeWS.DirMetaFailed, item.key)
		if m.codeWS.DirMetaCache == nil {
			m.codeWS.DirMetaCache = map[string]codews.DirMeta{}
		}
		m.codeWS.DirMetaCache[item.key] = item.meta
		anyOK = true
	}
	if anyOK {
		m.codeWS.TreeRevision++
		m.codeWS.scopeCacheValid = false
		m.syncDockActiveTargetForCurrentFolder()
		m.bumpFromAsync(&m.sidebarRev, &m.dockRev)
	} else {
		m.bumpFromAsync()
	}
}

// isDirProjectContainer 判断目录是否为「项目集合目录」（如 D:\code\ssx）：
// 优先采用用户手动标记（ContainerFolders），未手动覆盖时自动读取已缓存目录特征（无 .git/项目清单即视为集合目录）。
func (m *Module) isDirProjectContainer(dirPath string) bool {
	key := codews.PathKey(dirPath)
	if key == "" {
		return false
	}
	if m.codeWS.Data.ContainerFolders != nil {
		if explicit, ok := m.codeWS.Data.ContainerFolders[key]; ok {
			return explicit
		}
	}
	if m.codeWS.DirMetaCache != nil {
		if meta, ok := m.codeWS.DirMetaCache[key]; ok {
			return !meta.HasProjectMarker
		}
	}
	if m.codeWS.DirMetaFailed != nil && m.codeWS.DirMetaFailed[key] {
		return false
	}
	// 若目录条目已在 DirCache 中且不含项目标识，在未收到 DetectDirMeta 结果前暂视为集合候选并异步补探（含 .git）
	if entries, ok := m.codeWS.DirCache[filepath.Clean(strings.TrimSpace(dirPath))]; ok {
		hasMarker := false
		for _, ent := range entries {
			if codews.IsProjectMarkerName(ent.Name) {
				hasMarker = true
				break
			}
		}
		if !hasMarker {
			m.ensureDirMetaLoaded(dirPath)
			return true
		}
		return false
	}
	// 若目录尚未进入 DirMetaCache 与 DirCache（如冷启动首帧），触发一次后台异步探测（绝不阻塞渲染帧）
	m.ensureDirMetaLoaded(dirPath)
	return false
}

// isDirOwnProjectSubdir 判断子目录本身是否为独立嵌套项目（如独立 .git 子仓库）。
func (m *Module) isDirOwnProjectSubdir(dirPath string) bool {
	key := codews.PathKey(dirPath)
	if key == "" || m.codeWS.DirMetaCache == nil {
		return false
	}
	meta, ok := m.codeWS.DirMetaCache[key]
	return ok && meta.HasGit
}

func (m *Module) isDirExplicitTerminalScope(dirPath string) bool {
	key := codews.PathKey(dirPath)
	if key == "" || m.codeWS.Data.ScopedSubDirs == nil {
		return false
	}
	return m.codeWS.Data.ScopedSubDirs[key]
}

// ToggleContainerFolder 切换指定目录的「项目集合目录」标记（右键菜单直达，覆盖自动检测结果并持久化）。
func (m *Module) ToggleContainerFolder(dirPath string) {
	key := codews.PathKey(dirPath)
	if key == "" {
		return
	}
	if m.codeWS.Data.ContainerFolders == nil {
		m.codeWS.Data.ContainerFolders = map[string]bool{}
	}
	next := !m.isDirProjectContainer(dirPath)
	m.codeWS.Data.ContainerFolders[key] = next
	m.codeWS.TreeRevision++
	m.syncDockActiveTargetForCurrentFolder()
	m.saveCodeWorkspaceAsync()
	name := filepath.Base(strings.TrimRight(strings.TrimSpace(dirPath), `/\`))
	if next {
		m.toast(i18n.T("t_codews_menu_mark_container"), i18n.Tf("t_codews_toast_container_marked", i18n.Args{"name": name}), "success")
	} else {
		m.toast(i18n.T("t_codews_menu_unmark_container"), i18n.Tf("t_codews_toast_container_unmarked", i18n.Args{"name": name}), "info")
	}
	m.trackFeature(telemetry.CategorySwitch, "workspace.folder.container_toggle", "workspace", map[string]string{"enabled": fmt.Sprintf("%t", next)})
}

// FocusSubDirTerminalScope 显式聚焦某子目录的独立终端作用域（即使位于普通单项目内部也能按该子目录独立切换/新建终端）。
func (m *Module) FocusSubDirTerminalScope(folderID, dirPath string) {
	clean := filepath.Clean(strings.TrimSpace(dirPath))
	if clean == "" || clean == "." {
		return
	}
	if m.codeWS.Data.ScopedSubDirs == nil {
		m.codeWS.Data.ScopedSubDirs = map[string]bool{}
	}
	if key := codews.PathKey(clean); key != "" {
		m.codeWS.Data.ScopedSubDirs[key] = true
	}
	m.setActiveSubDir(folderID, clean)
}

// ClearSubDirTerminalScope 取消某子目录的显式终端聚焦标记。
func (m *Module) ClearSubDirTerminalScope(dirPath string) {
	key := codews.PathKey(dirPath)
	if key == "" || m.codeWS.Data.ScopedSubDirs == nil {
		return
	}
	delete(m.codeWS.Data.ScopedSubDirs, key)
	m.syncDockActiveTargetForCurrentFolder()
	m.codeWS.TreeRevision++
	m.saveCodeWorkspaceAsync()
	m.sidebarRev.Bump()
}

// activeQuickCommands 优先加载选中子目录的快捷开发命令，无项目配置时自动回退到工作区根目录。
func (m *Module) activeQuickCommands() []codews.ProjectQuickCommand {
	af := m.activeCodeFolder()
	if af == nil {
		return nil
	}
	wd := m.activeWorkingDir()
	if wd != "" && !equalPath(wd, af.Path) {
		if cmds := m.ensureQuickCmdsLoaded(wd); len(cmds) > 0 {
			return cmds
		}
	}
	return m.ensureQuickCmdsLoaded(af.Path)
}

func (m *Module) computeSortedFoldersFingerprint() uint64 {
	const offset64 = 14695981039346656037
	const prime64 = 1099511628211
	h := uint64(offset64)
	mixStr := func(s string) {
		for i := 0; i < len(s); i++ {
			h ^= uint64(s[i])
			h *= prime64
		}
		h ^= 0xff
		h *= prime64
	}
	folders := m.codeWS.Data.Folders
	h ^= uint64(len(folders))
	h *= prime64
	for i := range folders {
		f := &folders[i]
		mixStr(f.ID)
		mixStr(f.Name)
		mixStr(f.Path)
		mixStr(f.LastOpenedAt)
		if f.Pinned {
			h ^= 1
		} else {
			h ^= 2
		}
		h *= prime64
	}
	return h
}

func folderMatchesTreeFilter(f codews.WorkspaceFolder, qLower string) bool {
	if qLower == "" {
		return true
	}
	if strings.Contains(strings.ToLower(f.Name), qLower) || strings.Contains(strings.ToLower(f.Path), qLower) {
		return true
	}
	if strings.ContainsRune(qLower, ' ') {
		return strings.Contains(strings.ToLower(f.Name+" "+f.Path), qLower)
	}
	return false
}

func (m *Module) computeFolderStructureFingerprint() uint64 {
	const offset64 = 14695981039346656037
	const prime64 = 1099511628211
	h := uint64(offset64)
	mixStr := func(s string) {
		for i := 0; i < len(s); i++ {
			h ^= uint64(s[i])
			h *= prime64
		}
		h ^= 0xff
		h *= prime64
	}
	folders := m.codeWS.Data.Folders
	h ^= uint64(len(folders))
	h *= prime64
	for i := range folders {
		f := &folders[i]
		mixStr(f.ID)
		mixStr(f.Name)
		mixStr(f.Path)
		if f.Pinned {
			h ^= 1
		} else {
			h ^= 2
		}
		h *= prime64
	}
	return h
}

func (m *Module) sortedCodeFolders() []codews.WorkspaceFolder {
	q := strings.ToLower(strings.TrimSpace(m.codeWS.TreeFilter))
	mode := m.codeWS.Data.FolderSortMode
	structFP := m.computeFolderStructureFingerprint()
	fp := m.computeSortedFoldersFingerprint()
	if mode == codews.FolderSortRecent && len(m.codeWS.recentSortAnchorOrder) > 0 && m.codeWS.recentSortAnchorFP == structFP {
		fp = structFP
	}
	cache := &m.codeWS.sortedFoldersCache
	if cache.valid && cache.fingerprint == fp && cache.sortMode == mode && cache.filter == q {
		return cache.result
	}
	out := make([]codews.WorkspaceFolder, 0, len(m.codeWS.Data.Folders))
	for _, f := range m.codeWS.Data.Folders {
		if !folderMatchesTreeFilter(f, q) {
			continue
		}
		out = append(out, f)
	}
	var sorted []codews.WorkspaceFolder
	if mode == codews.FolderSortRecent && len(m.codeWS.recentSortAnchorOrder) > 0 && m.codeWS.recentSortAnchorFP == structFP {
		// 保持最近打开模式在当前浏览会话中的行位稳定，避免点击展开某文件夹时当前行瞬间飞到顶部
		rank := make(map[string]int, len(m.codeWS.recentSortAnchorOrder))
		for i, id := range m.codeWS.recentSortAnchorOrder {
			rank[id] = i
		}
		sorted = append([]codews.WorkspaceFolder(nil), out...)
		sort.SliceStable(sorted, func(i, j int) bool {
			if sorted[i].Pinned != sorted[j].Pinned {
				return sorted[i].Pinned
			}
			ri, oki := rank[sorted[i].ID]
			rj, okj := rank[sorted[j].ID]
			if oki && okj {
				return ri < rj
			}
			if oki != okj {
				return oki
			}
			return sorted[i].LastOpenedAt > sorted[j].LastOpenedAt
		})
	} else {
		sorted = codews.SortWorkspaceFolders(out, mode)
		if mode == codews.FolderSortRecent && q == "" {
			order := make([]string, len(sorted))
			for i, f := range sorted {
				order[i] = f.ID
			}
			m.codeWS.recentSortAnchorOrder = order
			m.codeWS.recentSortAnchorFP = structFP
			fp = structFP
		} else if mode != codews.FolderSortRecent {
			m.codeWS.recentSortAnchorOrder = nil
			m.codeWS.recentSortAnchorFP = 0
		}
	}
	cache.valid = true
	cache.fingerprint = fp
	cache.sortMode = mode
	cache.filter = q
	cache.result = sorted
	return sorted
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
	m.removeWorkspaceFoldersMatching(folderID, nil)
}

// removeWorkspaceFoldersMatching 移除指定 folderID 以及所有位于 deletedDirs 目录树内部的嵌套工作区根项目，
// 且当活动 .deck_ws.json 工作区文件本身位于被删目录内部时先迁移到托管目录，防止后台同步写盘复活已删目录。
func (m *Module) removeWorkspaceFoldersMatching(folderID string, deletedDirs []string) {
	if !m.allowWorkspaceChange() {
		return
	}
	matchesDeletedDir := func(p string) bool {
		if strings.TrimSpace(p) == "" || len(deletedDirs) == 0 {
			return false
		}
		for _, d := range deletedDirs {
			if isWorkspaceOccKeyWithinTarget(normalizeWorkspaceOccupancyDirKey(p, ""), normalizeWorkspaceOccupancyDirKey(d, "")) {
				return true
			}
		}
		return false
	}

	removedIDs := make(map[string]bool)
	out := make([]codews.WorkspaceFolder, 0, len(m.codeWS.Data.Folders))
	for _, f := range m.codeWS.Data.Folders {
		if (folderID != "" && f.ID == folderID) || matchesDeletedDir(f.Path) {
			removedIDs[f.ID] = true
			delete(m.codeWS.Data.ExpandedDirs, f.Path)
			continue
		}
		out = append(out, f)
	}
	if len(removedIDs) == 0 && folderID != "" {
		return
	}
	m.codeWS.Data.Folders = out
	if m.codeWS.TreeSelectedPath != "" && !m.pathBelongsToWorkspaceFolders(filepath.Clean(m.codeWS.TreeSelectedPath)) {
		m.selectSingleTreePath("", "", false)
	}
	if m.codeWS.LastTreeDir != "" && !m.pathBelongsToWorkspaceFolders(filepath.Clean(m.codeWS.LastTreeDir)) {
		m.codeWS.LastTreeDir = ""
	}
	if m.codeWS.LastPasteSelectedPath != "" && !m.pathBelongsToWorkspaceFolders(filepath.Clean(m.codeWS.LastPasteSelectedPath)) {
		m.codeWS.LastPasteSelectedPath = ""
	}
	if m.codeWS.PendingRevealPath != "" && !m.pathBelongsToWorkspaceFolders(filepath.Clean(m.codeWS.PendingRevealPath)) {
		m.codeWS.PendingRevealPath = ""
		m.codeWS.PendingRevealIfOffscreen = false
	}
	if removedIDs[m.codeWS.Data.ActiveFolderID] {
		m.codeWS.Data.ActiveSubDir = ""
		if len(out) > 0 {
			m.codeWS.Data.ActiveFolderID = out[0].ID
		} else {
			m.codeWS.Data.ActiveFolderID = ""
		}
	}
	if len(removedIDs) > 0 {
		m.markWorkspaceFoldersChanged()
		m.saveCodeWorkspaceAsync()
		m.syncActiveWorkspaceFileAsync()
		m.trackFeature(telemetry.CategoryWorkspace, "workspace.folder.remove", "workspace", nil)
	}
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
	m.codeWS.recentSortAnchorOrder = nil
	m.codeWS.TreeRevision++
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
	if codews.IsRemoteSSHURI(dirPath) {
		m.ensureRemoteSSHDirLoaded(dirPath)
		return
	}
	if m.codeWS.DirLoading == nil {
		m.codeWS.DirLoading = map[string]uint64{}
	}
	if _, loading := m.codeWS.DirLoading[dirPath]; loading {
		return
	}
	includeGit := m.codeWS.Data.ShowHiddenFiles && m.codeWS.Data.ShowGitDir
	gen := m.codeWS.DirCacheGen
	if !m.shouldRunWorkspaceIOAsync() {
		m.applySidebarListing(readSidebarListing(dirPath, includeGit))
		m.codeWS.TreeRevision++
		return
	}
	m.codeWS.DirLoading[dirPath] = gen
	go func() {
		item := readSidebarListing(dirPath, includeGit)
		m.updateUI(func() {
			// 其他目录局部刷新不应让本次读取失效并永远停在加载中。
			if current, loading := m.codeWS.DirLoading[dirPath]; !loading || current != gen {
				uikit.MarkScopedUpdate()
				return
			}
			m.applySidebarListing(item)
			m.codeWS.TreeRevision++
			m.sidebarRev.Bump()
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
				uikit.MarkScopedUpdate()
				return
			}
			delete(m.codeWS.QuickCmdLoading, dirPath)
			m.codeWS.QuickCmdCache[dirPath] = cmds
			m.dockRev.Bump()
			m.termRev.Bump()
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
	m.codeWS.TreeRevision++
	m.saveCodeWorkspaceAsync()
	m.sidebarRev.Bump()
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
	trimmed := absPath
	if !codews.IsRemoteSSHURI(absPath) {
		trimmed = strings.TrimSpace(absPath)
	}
	if trimmed == "" {
		return nil
	}
	target := trimmed
	if !codews.IsRemoteSSHURI(trimmed) && !strings.HasPrefix(strings.ToLower(trimmed), "untitled:") {
		target = filepath.Clean(trimmed)
		if target == "" || target == "." {
			return nil
		}
	}
	for _, t := range m.codeWS.Tabs {
		if t != nil && equalPath(t.Path, target) {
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
	m.ensureCodeEditorVisible()
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.file.open", "workspace", nil)
}

func (m *Module) openWorkspaceFileInternal(absPath string, focus bool) {
	m.openWorkspaceFileInternalOpts(absPath, focus, false)
}

func (m *Module) removePrunedStartupTab(target *codeEditorTab) {
	if target == nil {
		return
	}
	idx := -1
	for i, t := range m.codeWS.Tabs {
		if t == target {
			idx = i
			break
		}
	}
	if idx >= 0 {
		m.codeWS.Tabs = append(m.codeWS.Tabs[:idx], m.codeWS.Tabs[idx+1:]...)
	}
	m.teardownRemovedCodeTab(target)
	if equalPath(m.codeWS.ActiveTabPath, target.Path) {
		if len(m.codeWS.Tabs) == 0 {
			m.codeWS.ActiveTabPath = ""
		} else {
			if idx >= len(m.codeWS.Tabs) {
				idx = len(m.codeWS.Tabs) - 1
			}
			if idx < 0 {
				idx = 0
			}
			m.codeWS.ActiveTabPath = m.codeWS.Tabs[idx].Path
		}
	}
	if len(m.codeWS.Data.OpenFiles) > 0 {
		filtered := m.codeWS.Data.OpenFiles[:0]
		for _, p := range m.codeWS.Data.OpenFiles {
			if !equalPath(p, target.Path) {
				filtered = append(filtered, p)
			}
		}
		m.codeWS.Data.OpenFiles = filtered
	}
	m.syncTickNeedFlags()
}

func (m *Module) openWorkspaceFileInternalOpts(absPath string, focus bool, pruneIfMissing bool) {
	isRemote := codews.IsRemoteSSHURI(absPath)
	var clean string
	var baseName string
	var remoteHostID, remotePosix string
	if isRemote {
		var ok bool
		remoteHostID, remotePosix, ok = codews.ParseRemoteSSHURI(absPath)
		if !ok {
			return
		}
		clean = codews.BuildRemoteSSHURI(remoteHostID, remotePosix)
		baseName = codews.RemoteSSHBaseName(clean)
	} else {
		trimmed := strings.TrimSpace(absPath)
		clean = filepath.Clean(trimmed)
		if clean == "" || clean == "." {
			return
		}
		baseName = filepath.Base(clean)
	}
	for _, t := range m.codeWS.Tabs {
		if equalPath(t.Path, clean) {
			if focus || m.codeWS.ActiveTabPath == "" {
				if equalPath(m.codeWS.ActiveTabPath, t.Path) && t.Preview {
					t.Preview = false
				}
				m.codeWS.ActiveTabPath = t.Path
				m.touchTabMRU(t.Path)
				m.maybeAutoRevealInSidebarTree(t.Path)
				m.bumpEditorTabChange()
			}
			return
		}
	}

	tab := &codeEditorTab{
		Path:         clean,
		Name:         baseName,
		SoftWrap:     m.editorCfg().SoftWrapEnabled(),
		Pinned:       m.isTabPinnedInConfig(clean),
		RemoteHostID: remoteHostID,
		RemotePath:   remotePosix,
	}
	for _, f := range m.codeWS.Data.Folders {
		if isRemote {
			if codews.IsRemotePathWithinRoot(clean, f.Path) {
				tab.FolderID = f.ID
				_, rRoot, _ := codews.ParseRemoteSSHURI(f.Path)
				rel := strings.TrimPrefix(strings.TrimPrefix(remotePosix, rRoot), "/")
				if rel == "" {
					rel = baseName
				}
				tab.RelPath = f.Name + "/" + rel
				break
			}
		} else if !codews.IsRemoteSSHURI(f.Path) {
			if rel, err := filepath.Rel(f.Path, clean); err == nil && !strings.HasPrefix(rel, "..") {
				tab.FolderID = f.ID
				tab.RelPath = f.Name + "/" + filepath.ToSlash(rel)
				break
			}
		}
	}
	if tab.RelPath == "" {
		tab.RelPath = clean
	}

	m.codeWS.Tabs = append(m.codeWS.Tabs, tab)
	if tab.Pinned {
		m.sortPinnedTabsFirst()
	}
	if focus || m.codeWS.ActiveTabPath == "" {
		m.codeWS.ActiveTabPath = tab.Path
		m.touchTabMRU(tab.Path)
		m.maybeAutoRevealInSidebarTree(tab.Path)
	}
	if !pruneIfMissing {
		m.recordRecentFile(clean)
	}
	m.syncTickNeedFlags()

	if m.isDemo() {
		var content string
		if raw, ok := m.codeWS.DemoVirtualFile[clean]; ok {
			content = raw
		} else {
			content = fmt.Sprintf("// Demo preview for %s\n", tab.Name)
		}
		applyLoadedCodeTabResult(tab, codews.TextFileReadResult{
			Content:  content,
			Encoding: "utf-8",
			Size:     int64(len(content)),
			ModTime:  time.Now().UTC(),
		}, nil)
		m.onCodeTabLoaded(tab)
		m.tryApplyPendingWorkspaceJump()
		m.bumpEditorTabChange()
		return
	}

	tab.LoadGen++
	gen := tab.LoadGen
	if tab.isRasterImageFile() {
		loadImg := func(parent context.Context, dst *codeEditorTab) {
			if isRemote {
				ctx, cancel := context.WithTimeout(parent, 20*time.Second)
				m.loadRemoteRasterImageTab(ctx, dst, clean)
				cancel()
				return
			}
			loadRasterImageTab(dst, clean)
		}
		if !m.shouldRunWorkspaceIOAsync() {
			loadImg(context.Background(), tab)
			if tab.LoadErr != "" && pruneIfMissing {
				m.removePrunedStartupTab(tab)
			}
			m.bumpEditorTabChange()
			return
		}
		tab.Loading = true
		m.bumpEditorTabChange()
		uistore.RunLatest(&tab.ensurePreviewRunners().load, context.Background(), m.updateUI,
			func(ctx context.Context) *codeEditorTab {
				tmpTab := &codeEditorTab{Path: clean}
				loadImg(ctx, tmpTab)
				return tmpTab
			},
			func(tmpTab *codeEditorTab) {
				if tab.LoadGen != gen {
					uikit.MarkScopedUpdate()
					return
				}
				if tmpTab.LoadErr != "" && pruneIfMissing {
					m.removePrunedStartupTab(tab)
					m.bumpEditorTabChange()
					return
				}
				copyLoadedImageTabFields(tab, tmpTab)
				m.editorRev.Bump()
			},
		)
		return
	}
	if !isRemote && (codews.IsArchivePreviewExt(clean) || codews.IsSQLitePreviewExt(clean) || codews.IsFontPreviewExt(clean)) {
		m.loadRichBinaryPreviewTab(tab, clean, gen, pruneIfMissing)
		return
	}
	if isRemote {
		if !m.shouldRunWorkspaceIOAsync() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			res, err := m.readRemoteSSHTextFile(ctx, clean)
			cancel()
			if err != nil && pruneIfMissing {
				m.removePrunedStartupTab(tab)
				m.bumpEditorTabChange()
				return
			}
			applyLoadedCodeTabResult(tab, res, err)
			m.onCodeTabLoaded(tab)
			m.tryApplyPendingWorkspaceJump()
			m.bumpEditorTabChange()
			return
		}
		tab.Loading = true
		m.bumpEditorTabChange()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			res, err := m.readRemoteSSHTextFile(ctx, clean)
			cancel()
			m.updateUI(func() {
				if tab.LoadGen != gen {
					uikit.MarkScopedUpdate()
					return
				}
				if err != nil && pruneIfMissing {
					m.removePrunedStartupTab(tab)
					m.bumpEditorTabChange()
					return
				}
				applyLoadedCodeTabResult(tab, res, err)
				m.onCodeTabLoaded(tab)
				m.tryApplyPendingWorkspaceJump()
				m.editorRev.Bump()
			})
		}()
		return
	}
	if !m.shouldRunWorkspaceIOAsync() {
		res, err := codews.ReadEditableTextFile(clean, codews.DefaultMaxEditableFileBytes)
		var hexPage *codews.HexPage
		if err == nil && res.IsBinary {
			if hp, herr := codews.ReadBinaryHexPage(clean, 0, codews.DefaultHexPageSize); herr == nil {
				hexPage = &hp
			}
		}
		if err != nil && pruneIfMissing {
			m.removePrunedStartupTab(tab)
			m.bumpEditorTabChange()
			return
		}
		applyLoadedCodeTabResult(tab, res, err)
		tab.HexPage = hexPage
		m.onCodeTabLoaded(tab)
		m.tryApplyPendingWorkspaceJump()
		m.bumpEditorTabChange()
		return
	}
	tab.Loading = true
	m.bumpEditorTabChange()
	go func() {
		res, err := codews.ReadEditableTextFile(clean, codews.DefaultMaxEditableFileBytes)
		var hexPage *codews.HexPage
		if err == nil && res.IsBinary {
			if hp, herr := codews.ReadBinaryHexPage(clean, 0, codews.DefaultHexPageSize); herr == nil {
				hexPage = &hp
			}
		}
		var (
			preSVG      *ui.SVG
			preSVGW     float32
			preSVGH     float32
			preSVGUnsup []string
			preSVGErr   string
			hasPreSVG   bool
			preTable    codews.TablePreviewData
			preTableIdx []int
			hasPreTable bool
		)
		if err == nil && !res.IsBinary && !res.TooLarge {
			if isSVGPath(clean) {
				preSVGW, preSVGH, preSVG, preSVGUnsup, preSVGErr = parseSVGPreviewBytes([]byte(res.Content))
				hasPreSVG = true
			} else if codews.IsTablePreviewExt(clean) {
				preTable = codews.ParseTablePreview(clean, res.Content, codews.DefaultTablePreviewMaxRows)
				preTableIdx, _ = codews.FilterTablePreviewRows(context.Background(), preTable, "")
				hasPreTable = true
			}
		}
		m.updateUI(func() {
			if tab.LoadGen != gen {
				uikit.MarkScopedUpdate()
				return
			}
			if err != nil && pruneIfMissing {
				m.removePrunedStartupTab(tab)
				m.bumpEditorTabChange()
				return
			}
			applyLoadedCodeTabResult(tab, res, err)
			tab.HexPage = hexPage
			if hasPreSVG && tab.EditBuf != nil {
				ver := tab.EditBuf.Version()
				tab.SVGWidth = preSVGW
				tab.SVGHeight = preSVGH
				tab.cachedSVG = preSVG
				tab.SVGUnsupported = preSVGUnsup
				tab.cachedSVGErr = preSVGErr
				tab.cachedSVGVer = ver
				tab.svgQueuedVer = ver
				tab.cachedSVGValid = true
				tab.svgRenderRev++
			}
			if hasPreTable && tab.EditBuf != nil {
				ver := tab.EditBuf.Version()
				tab.cachedTable = preTable
				tab.cachedTableVer = ver
				tab.cachedTableValid = true
				tab.TableFilteredIdx = preTableIdx
				tab.TableFilteredQuery = ""
				tab.TableFilteredVer = ver
				tab.TableRenderRev++
			}
			m.onCodeTabLoaded(tab)
			m.tryApplyPendingWorkspaceJump()
			m.loadTabGitHeadDiffBaseAsync(tab)
			m.editorRev.Bump()
		})
	}()
}

func applyLoadedCodeTabResult(tab *codeEditorTab, res codews.TextFileReadResult, err error) {
	if tab == nil {
		return
	}
	tab.Loading = false
	tab.invalidateCachedText()
	if err != nil {
		tab.LoadErr = err.Error()
		return
	}
	tab.LoadErr = ""
	tab.Size = res.Size
	tab.ModTime = res.ModTime
	tab.TooLarge = res.TooLarge
	tab.IsBinary = res.IsBinary
	tab.TruncatedPreview = res.TruncatedPreview
	tab.PreviewMode = res.PreviewMode
	if res.TruncatedPreview {
		tab.ReadOnly = true
	}
	tab.ExternalChanged = false
	tab.ExternalDiskContent = ""
	tab.ExternalModTime = time.Time{}
	tab.ExternalSize = 0
	if !res.TooLarge && !res.IsBinary {
		tab.DiskContent = res.Content
		tab.DiskLoaded = true
		tab.LineEnding = codews.DetectLineEnding(res.Content)
		tab.DiskLineEnding = tab.LineEnding
		enc := codews.NormalizeEncoding(res.Encoding)
		tab.Encoding = enc
		tab.DiskEncoding = enc
		origBuf := editor.NewBuffer(res.Content)
		editBuf := editor.NewBuffer(res.Content)
		lang := resolveEditorLanguage(tab.Name, res.Content)
		origBuf.SetLanguage(lang)
		editBuf.SetLanguage(lang)
		tab.OrigBuf = origBuf
		tab.EditBuf = editBuf
		diffBase := origBuf
		if tab.GitHeadBuf != nil {
			diffBase = tab.GitHeadBuf
		}
		tab.State = &editor.State{
			Buffer:   editBuf,
			DiffBase: diffBase,
			SoftWrap: tab.SoftWrap,
			ReadOnly: tab.ReadOnly || tab.TruncatedPreview,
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
			tab.invalidateCachedText()
		}
		m.toast(i18n.T("t_codews_toast_reloaded"), tab.Name, "info")
		m.editorRev.Bump()
		return
	}
	tab.LoadGen++
	gen := tab.LoadGen
	filePath := tab.Path
	enc := tab.DiskEncoding
	isRemote := codews.IsRemoteSSHURI(filePath)
	readFn := func() (codews.TextFileReadResult, error) {
		if isRemote {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			return m.readRemoteSSHTextFileWithEncoding(ctx, filePath, enc)
		}
		return codews.ReadEditableTextFileWithEncoding(filePath, codews.DefaultMaxEditableFileBytes, enc)
	}
	if !m.shouldRunWorkspaceIOAsync() {
		res, err := readFn()
		applyLoadedCodeTabResult(tab, res, err)
		m.onCodeTabLoaded(tab)
		m.editorRev.Bump()
		if err != nil {
			m.toast(i18n.T("t_codews_toast_reload_failed"), err.Error(), "error")
			return
		}
		m.toast(i18n.T("t_codews_toast_reloaded"), tab.Name, "info")
		return
	}
	tab.Loading = true
	m.editorRev.Bump()
	go func() {
		res, err := readFn()
		m.updateUI(func() {
			if tab.LoadGen != gen {
				uikit.MarkScopedUpdate()
				return
			}
			applyLoadedCodeTabResult(tab, res, err)
			m.onCodeTabLoaded(tab)
			m.editorRev.Bump()
			if err != nil {
				m.toast(i18n.T("t_codews_toast_reload_failed"), err.Error(), "error")
				return
			}
			m.toast(i18n.T("t_codews_toast_reloaded"), tab.Name, "info")
		})
	}()
}

func checkCodeTabExternalConflict(tab *codeEditorTab) (changed bool, deleted bool, err error) {
	if tab == nil || tab.Path == "" || codews.IsRemoteSSHURI(tab.Path) {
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
	res, rerr := codews.ReadEditableTextFileWithEncoding(tab.Path, codews.DefaultMaxEditableFileBytes, tab.DiskEncoding)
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
	m.saveCodeTab(m.focusedCodeTab(), false)
}

func (m *Module) saveAllDirtyCodeTabs() {
	for _, tab := range m.codeWS.Tabs {
		if tab != nil && tab.modified() {
			m.saveCodeTab(tab, false)
		}
	}
}

func (m *Module) saveCodeTab(tab *codeEditorTab, forceOverwrite bool) {
	if tab == nil || tab.Saving {
		return
	}
	if tab.EditBuf == nil || tab.IsBinary || tab.TooLarge || tab.LoadErr != "" || tab.Loading || m.findWorkspaceCodeTab(tab.Path) != tab || m.quittingAtomic.Load() || m.isPathUnderActiveDeletion(tab.Path) {
		tab.closeAfterSave = false
		return
	}
	if tab.TruncatedPreview || tab.ReadOnly {
		tab.closeAfterSave = false
	}
	if tab.TruncatedPreview {
		m.toast(i18n.T("t_codews_readonly_toast_title"), i18n.T("t_codews_large_preview_readonly_hint"), "warning")
		return
	}
	if tab.ReadOnly {
		m.toast(i18n.T("t_codews_readonly_toast_title"), tab.Name, "warning")
		return
	}
	if tab.Untitled {
		m.SaveCodeTabAsDialogAsync(tab)
		return
	}
	m.cancelAutoSaveTimer(tab.Path)
	tab.saveRevision++
	targetPath, targetBuf, targetSave := tab.Path, tab.EditBuf, tab.saveRevision
	bufContent := tab.EditBuf.String()
	if formatted, changed := m.applyFormatOnSaveIfEnabled(tab, tab.Path, bufContent); changed {
		tab.EditBuf.Edit(editor.Edit{Start: 0, End: len(bufContent), Text: formatted})
		bufContent = formatted
		tab.invalidateCachedText()
	}
	trimWS, insertNL := m.effectiveSaveCleanupFlags(tab)
	if trimWS || insertNL {
		cleaned := codews.ApplySaveCleanup(bufContent, trimWS, insertNL, "LF")
		if cleaned != bufContent {
			tab.EditBuf.Edit(editor.Edit{Start: 0, End: len(bufContent), Text: cleaned})
			bufContent = cleaned
			tab.invalidateCachedText()
		}
	}
	saveBufVer := tab.EditBuf.Version()
	targetEOL := "LF"
	if strings.EqualFold(tab.LineEnding, "CRLF") {
		targetEOL = "CRLF"
	}
	targetEnc := codews.NormalizeEncoding(tab.Encoding)
	targetEOL, targetEnc = m.effectiveSaveFormatOverrides(tab, targetEOL, targetEnc)
	tab.LineEnding = targetEOL
	tab.Encoding = targetEnc
	diskContent := codews.ConvertLineEnding(bufContent, targetEOL)
	if m.isDemo() {
		m.codeWS.DemoVirtualFile[tab.Path] = diskContent
		if tab.OrigBuf != nil {
			tab.OrigBuf.Set(bufContent)
		}
		tab.EditBuf.MarkSaved()
		tab.invalidateCachedText()
		tab.DiskContent = diskContent
		tab.DiskLineEnding = targetEOL
		tab.DiskEncoding = targetEnc
		tab.DiskLoaded = true
		tab.Size = int64(len(diskContent))
		tab.ModTime = time.Now().UTC()
		tab.ExternalChanged = false
		tab.ExternalDiskContent = ""
		tab.ExternalModTime = time.Time{}
		tab.ExternalSize = 0
		if strings.EqualFold(tab.Name, ".gitignore") || strings.EqualFold(tab.Name, "exclude") {
			m.invalidateGitIgnoreCache()
			m.codeWS.TreeRevision++
		}
		if af := m.activeCodeFolder(); af != nil {
			gitRoot := m.effectiveGitRootForPath(af.Path, tab.Path)
			m.refreshGitStatusAsyncOpts(gitRoot, true, true)
		}
		m.trackFeature(telemetry.CategoryWorkspace, "workspace.file.save", "workspace", nil)
		m.editorRev.Bump()
		m.toast(i18n.T("t_codews_toast_saved"), tab.Name, "success")
		if tab.closeAfterSave {
			tab.closeAfterSave = false
			m.closeCodeTabForce(tab.Path)
		}
		return
	}

	prevDisk := tab.DiskContent
	prevLoaded := tab.DiskLoaded
	prevEnc := tab.DiskEncoding
	prevEOL := tab.DiskLineEnding
	recordBeforeSave := func(actualDisk, actualEnc, actualEOL string, hasActual bool) {
		if hasActual {
			if actualDisk != diskContent || (actualEnc != "" && actualEnc != targetEnc) || (actualEOL != "" && actualEOL != targetEOL) {
				enc := actualEnc
				if enc == "" {
					enc = prevEnc
				}
				eol := actualEOL
				if eol == "" {
					eol = prevEOL
				}
				m.recordLocalHistorySnapshotWithMeta(targetPath, actualDisk, "before_save", enc, eol)
			}
			return
		}
		if prevLoaded && (prevDisk != diskContent || prevEnc != targetEnc || prevEOL != targetEOL) {
			m.recordLocalHistorySnapshotWithMeta(targetPath, prevDisk, "before_save", prevEnc, prevEOL)
		}
	}
	applySaved := func(mtime time.Time, writtenBytes int64) {
		if tab.saveRevision != targetSave || tab.EditBuf != targetBuf || tab.Path != targetPath || m.findWorkspaceCodeTab(targetPath) != tab {
			if tab.saveRevision == targetSave {
				tab.Saving = false
				tab.closeAfterSave = false
			}
			return
		}
		if !m.shouldRunWorkspaceIOAsync() {
			m.recordLocalHistorySnapshotWithMeta(tab.Path, bufContent, "save", targetEnc, targetEOL)
		}
		m.syncTabLSPSave(tab, bufContent, saveBufVer)
		tab.Saving = false
		if tab.OrigBuf != nil {
			tab.OrigBuf.Set(bufContent)
		}
		if tab.EditBuf != nil && tab.EditBuf.String() == bufContent {
			tab.EditBuf.MarkSaved()
		}
		tab.invalidateCachedText()
		tab.DiskContent = diskContent
		tab.DiskLineEnding = targetEOL
		tab.DiskEncoding = targetEnc
		tab.DiskLoaded = true
		tab.Size = writtenBytes
		tab.ModTime = mtime
		tab.ExternalChanged = false
		tab.ExternalDiskContent = ""
		tab.ExternalModTime = time.Time{}
		tab.ExternalSize = 0
		if strings.EqualFold(tab.Name, ".gitignore") || strings.EqualFold(tab.Name, "exclude") {
			m.invalidateGitIgnoreCache()
			m.codeWS.TreeRevision++
			m.sidebarRev.Bump()
		}
		if af := m.activeCodeFolder(); af != nil {
			gitRoot := m.effectiveGitRootForPath(af.Path, tab.Path)
			m.refreshGitStatusAsyncOpts(gitRoot, true, true)
		}
		m.trackFeature(telemetry.CategoryWorkspace, "workspace.file.save", "workspace", nil)
		m.editorRev.Bump()
		m.toast(i18n.T("t_codews_toast_saved"), tab.Name, "success")
		if tab.closeAfterSave {
			tab.closeAfterSave = false
			if !tab.modified() {
				m.closeCodeTabForce(tab.Path)
				return
			}
		}
		if tab.autoSavePending {
			tab.autoSavePending = false
			if tab.modified() && !m.quitting && m.effectiveAutoSaveMode() == "afterDelay" {
				m.saveCodeTab(tab, false)
			}
		}
	}

	openConflictModal := func(deleted bool) {
		if targetSave != tab.saveRevision || targetBuf != tab.EditBuf || m.findWorkspaceCodeTab(targetPath) != tab {
			if targetSave == tab.saveRevision {
				tab.Saving = false
				tab.closeAfterSave = false
			}
			return
		}
		quitOnSuccess := tab.closeAfterSave
		tab.Saving = false
		tab.closeAfterSave = false
		seen := captureEditorRevision(tab)
		m.editorRev.Bump()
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
				if !seen.matches(m.findWorkspaceCodeTab(targetPath)) || target.Saving || target.Loading {
					m.toast(i18n.T("t_codews_save_conflict_title"), i18n.T("t_codews_save_as_changed_retry"), "warning")
					return
				}
				target.closeAfterSave = quitOnSuccess
				m.saveCodeTab(target, true)
			},
		})
		m.toast(i18n.T("t_codews_save_conflict_title"), target.Name, "warning")
	}

	baseline := *tab
	retrySave := func() error {
		done := m.beginEditorWrite()
		defer done()
		if m.isPathUnderActiveDeletion(baseline.Path) {
			return errEditorTargetChanged
		}
		m.editorDisk <- struct{}{}
		defer func() { <-m.editorDisk }()
		if m.isPathUnderActiveDeletion(baseline.Path) {
			return errEditorTargetChanged
		}
		changed, deleted, err := checkCodeTabExternalConflict(&baseline)
		if err != nil {
			return err
		}
		if changed {
			m.updateUI(func() { openConflictModal(deleted) })
			return fmt.Errorf("%s", i18n.T("t_codews_save_conflict_title"))
		}
		recordBeforeSave("", "", "", false)
		mtime, writtenBytes, err := codews.SaveTextFileAtomicWithEncodingInfo(baseline.Path, diskContent, targetEnc)
		if err == nil {
			m.updateUI(func() { applySaved(mtime, writtenBytes) })
		}
		return err
	}

	if codews.IsRemoteSSHURI(tab.Path) {
		snapRemote := *tab
		runRemoteSave := func(ctx context.Context) (conflict bool, deleted bool, mtime time.Time, writtenBytes int64, err error) {
			if !forceOverwrite {
				changed, del, _, cerr := m.checkRemoteCodeTabExternalConflict(ctx, &snapRemote)
				if cerr != nil {
					return false, false, time.Time{}, 0, cerr
				}
				if changed {
					return true, del, time.Time{}, 0, nil
				}
				recordBeforeSave("", "", "", false)
			} else {
				// 强制覆盖外部修改时自动探测远端当前真实内容、编码与换行留档，绝不误用旧标签编码（#18）。
				if res, rerr := m.readRemoteSSHTextFile(ctx, snapRemote.Path); rerr == nil && !res.IsBinary {
					recordBeforeSave(res.Content, res.Encoding, codews.DetectLineEnding(res.Content), true)
				} else {
					recordBeforeSave("", "", "", false)
				}
			}
			mt, wb, werr := m.writeRemoteSSHTextFileWithEncoding(ctx, snapRemote.Path, diskContent, targetEnc)
			return false, false, mt, wb, werr
		}
		if !m.shouldRunWorkspaceIOAsync() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			conflict, deleted, mtime, writtenBytes, err := runRemoteSave(ctx)
			cancel()
			if err != nil {
				tab.closeAfterSave = false
				m.toast(i18n.T("t_codews_op_save_file"), err.Error(), "error")
				return
			}
			if conflict {
				openConflictModal(deleted)
				return
			}
			applySaved(mtime, writtenBytes)
			return
		}
		tab.Saving = true
		m.editorRev.Bump()
		finishWrite := m.beginEditorWrite()
		go func() {
			defer finishWrite()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			conflict, deleted, mtime, writtenBytes, err := runRemoteSave(ctx)
			cancel()
			if err == nil && !conflict {
				// 写盘完成后立即在活跃保存守卫内提交 save 快照，确保 Shutdown 等待 activeSaveWG 后队列不漏快照（#13）。
				m.recordLocalHistorySnapshotWithMeta(snapRemote.Path, bufContent, "save", targetEnc, targetEOL)
			}
			m.updateUI(func() {
				if err != nil {
					tab.Saving = false
					tab.closeAfterSave = false
					m.editorRev.Bump()
					m.toast(i18n.T("t_codews_op_save_file"), err.Error(), "error")
					return
				}
				if conflict {
					openConflictModal(deleted)
					return
				}
				applySaved(mtime, writtenBytes)
			})
		}()
		return
	}

	if !m.shouldRunWorkspaceIOAsync() {
		if !forceOverwrite {
			changed, deleted, cerr := checkCodeTabExternalConflict(tab)
			if cerr != nil {
				tab.closeAfterSave = false
				m.handlePossibleFileLockError(cerr, tab.Path, i18n.T("t_codews_op_save_file"), retrySave)
				return
			}
			if changed {
				openConflictModal(deleted)
				return
			}
			recordBeforeSave("", "", "", false)
		} else {
			if actual, actualEnc, actualEOL, ok := readLocalFileSnapshotForHistory(tab.Path); ok {
				recordBeforeSave(actual, actualEnc, actualEOL, true)
			} else {
				recordBeforeSave("", "", "", false)
			}
		}
		mtime, writtenBytes, err := codews.SaveTextFileAtomicWithEncodingInfo(tab.Path, diskContent, targetEnc)
		if err != nil {
			tab.closeAfterSave = false
			m.handlePossibleFileLockError(err, tab.Path, i18n.T("t_codews_op_save_file"), retrySave)
			return
		}
		applySaved(mtime, writtenBytes)
		return
	}

	tab.Saving = true
	snapTab := *tab
	finishWrite := m.beginEditorWrite()
	go func() {
		defer finishWrite()
		m.editorDisk <- struct{}{}
		defer func() { <-m.editorDisk }()
		if !forceOverwrite {
			changed, deleted, cerr := checkCodeTabExternalConflict(&snapTab)
			if cerr != nil {
				m.updateUI(func() {
					tab.Saving = false
					tab.closeAfterSave = false
					m.handlePossibleFileLockError(cerr, tab.Path, i18n.T("t_codews_op_save_file"), retrySave)
				})
				return
			}
			if changed {
				m.updateUI(func() { openConflictModal(deleted) })
				return
			}
			recordBeforeSave("", "", "", false)
		} else {
			if actual, actualEnc, actualEOL, ok := readLocalFileSnapshotForHistory(snapTab.Path); ok {
				recordBeforeSave(actual, actualEnc, actualEOL, true)
			} else {
				recordBeforeSave("", "", "", false)
			}
		}
		mtime, writtenBytes, err := codews.SaveTextFileAtomicWithEncodingInfo(snapTab.Path, diskContent, targetEnc)
		if err == nil {
			m.recordLocalHistorySnapshotWithMeta(snapTab.Path, bufContent, "save", targetEnc, targetEOL)
		}
		m.updateUI(func() {
			if err != nil {
				tab.Saving = false
				tab.closeAfterSave = false
				m.handlePossibleFileLockError(err, tab.Path, i18n.T("t_codews_op_save_file"), retrySave)
				return
			}
			applySaved(mtime, writtenBytes)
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

// onCodeTabRemoved tears down every auxiliary runtime resource bound to a removed tab:
// auto-save timers, LSP document registration, and any floating tear-out editor window.
func (m *Module) onCodeTabRemoved(closedPath string) {
	if strings.TrimSpace(closedPath) == "" {
		return
	}
	m.cancelAutoSaveTimer(closedPath)
	m.syncTabLSPClose(closedPath)
	m.closeEditorTearOutWindow(closedPath)
}

// teardownRemovedCodeTab cancels all in-flight preview loaders/timers/runners and auxiliary
// resources (auto-save timer, LSP document, tear-out window) whenever a tab leaves m.codeWS.Tabs.
func (m *Module) teardownRemovedCodeTab(t *codeEditorTab) {
	if t == nil {
		return
	}
	t.releasePreviewResources()
	m.onCodeTabRemoved(t.Path)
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
	closedPath := m.codeWS.Tabs[idx].Path
	m.teardownRemovedCodeTab(m.codeWS.Tabs[idx])
	m.codeWS.mruCycleOrder = nil
	m.pushClosedTabHistory(closedPath)
	m.codeWS.Tabs = append(m.codeWS.Tabs[:idx], m.codeWS.Tabs[idx+1:]...)
	m.syncPinnedFilesToConfig()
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
	if equalPath(m.codeWS.Data.SecondaryFilePath, p) {
		m.codeWS.Data.SecondaryFilePath = ""
	}
	m.syncTickNeedFlags()
	m.saveCodeWorkspaceAsync()
	m.bumpEditorTabChange()
}

func (m *Module) closeOtherCodeTabs(keepPath string) {
	var dirtyNames []string
	for _, t := range m.codeWS.Tabs {
		if !equalPath(t.Path, keepPath) && !t.Pinned && t.modified() {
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
		if equalPath(t.Path, keepPath) || t.Pinned {
			kept = append(kept, t)
		} else {
			m.teardownRemovedCodeTab(t)
			m.pushClosedTabHistory(t.Path)
		}
	}
	m.codeWS.Tabs = kept
	m.codeWS.ActiveTabPath = keepPath
	if m.codeWS.Data.SecondaryFilePath != "" && m.findWorkspaceCodeTab(m.codeWS.Data.SecondaryFilePath) == nil {
		m.codeWS.Data.SecondaryFilePath = ""
	}
	m.syncTickNeedFlags()
	m.saveCodeWorkspaceAsync()
	m.bumpEditorTabChange()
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
	for _, t := range m.codeWS.Tabs {
		if t != nil {
			m.teardownRemovedCodeTab(t)
			m.pushClosedTabHistory(t.Path)
		}
	}
	m.codeWS.Tabs = nil
	m.codeWS.ActiveTabPath = ""
	m.codeWS.Data.SecondaryFilePath = ""
	m.syncPinnedFilesToConfig()
	m.syncTickNeedFlags()
	m.saveCodeWorkspaceAsync()
	m.bumpEditorTabChange()
}

// --- Quick Open (Ctrl+P) ---

func (m *Module) OpenQuickOpenModal() {
	m.codeWS.QuickOpen.Open = true
	m.codeWS.QuickOpen.Query = ""
	m.codeWS.QuickOpen.LastQuery = "__init__"
	m.codeWS.QuickOpen.SelectedIdx = 0
	m.refreshQuickOpenHits("")
	if m.codeWS.QuickOpen.Input != nil && m.codeWS.QuickOpen.Input.Valid() {
		m.codeWS.QuickOpen.Input.Focus()
		m.codeWS.QuickOpen.Input.SetTextSelection(0, math.MaxInt)
	}
	m.bumpOverlayVisibility()
	m.trackFeature(telemetry.CategoryShortcut, "workspace.quick_open", "workspace", nil)
}

func (m *Module) refreshQuickOpenHits(query string) {
	m.codeWS.QuickOpen.LastQuery = query
	m.codeWS.QuickOpen.SelectedIdx = 0
	parsed := codews.ParseQuickOpenQuery(query)
	if parsed.Mode == codews.QuickOpenModeWorkspaceSymbol {
		m.codeWS.QuickOpen.Hits = nil
		m.refreshWorkspaceSymbolHits(parsed.Query)
		return
	}
	if parsed.Mode == codews.QuickOpenModeCommand || parsed.Mode == codews.QuickOpenModeSymbol || parsed.Mode == codews.QuickOpenModeLine {
		m.codeWS.QuickOpen.Hits = nil
		return
	}
	fileQuery := parsed.Query
	if m.isDemo() {
		var hits []codews.FileSearchHit
		q := strings.ToLower(strings.TrimSpace(fileQuery))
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
	m.refreshQuickOpenHitsCached(fileQuery)
}

// --- Workspace Win / WSL Terminal Integration ---

func (m *Module) workspaceAvailableWSLProfiles() []termkit.Profile {
	if len(m.term.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	seenDistro := make(map[string]bool, 4)
	var out []termkit.Profile
	for _, prof := range m.term.Profiles {
		if prof.Kind != "wsl" {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(prof.Distro))
		if key == "" || seenDistro[key] {
			continue
		}
		seenDistro[key] = true
		out = append(out, prof)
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
	return m.launchWorkspaceTerminalCustom(m.activeCodeFolder(), m.activeWorkingDir(), agentID, customCmd, titleOverride, targetOverride, forceExternal, dockSlot)
}

func (m *Module) launchWorkspaceTerminalCustom(folder *codews.WorkspaceFolder, dirOverride, agentID, customCmd, titleOverride, targetOverride string, forceExternal bool, dockSlot string) *embeddedTermSession {
	return m.launchWorkspaceTerminalCustomWithSeed(folder, dirOverride, agentID, customCmd, titleOverride, targetOverride, forceExternal, dockSlot, nil)
}

func (m *Module) launchWorkspaceTerminalCustomWithSeed(folder *codews.WorkspaceFolder, dirOverride, agentID, customCmd, titleOverride, targetOverride string, forceExternal bool, dockSlot string, seedCommands []string) *embeddedTermSession {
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
		} else if !equalPath(baseDir, folder.Path) {
			if subBase := strings.TrimSpace(filepath.Base(baseDir)); subBase != "" && subBase != "." && subBase != string(filepath.Separator) {
				projName = subBase
			}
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
	title = m.dedupeWorkspaceTermTitle(title)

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

	sess, err := m.openEmbeddedTerminalWithSeed(req, seedCommands)
	if err != nil {
		m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.FormatError(err), "error")
		return nil
	}
	if sess != nil {
		if folder != nil {
			sess.OriginFolderID = folder.ID
			sess.OriginFolderPath = folder.Path
		} else if baseDir != "" {
			sess.OriginFolderPath = baseDir
		}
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
		}
		if m.codeWS.Data.LayoutMode == codews.LayoutDock || dockSlot != "" {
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
	if m.IsTerminalOnlyLayout() {
		scope := m.activeDockScope()
		idx := m.ensureFolderIndex()
		sessions := m.activeWorkspaceSessions()
		out := sessions[:0]
		for _, sess := range sessions {
			if m.sessionMatchesDockScope(idx, sess, scope) {
				out = append(out, sess)
			}
		}
		return out
	}
	if m.codeWS.Data.LayoutMode == codews.LayoutDock {
		if !m.codeWS.Data.Dock.BottomScopeProject {
			return m.activeWorkspaceSessions()
		}
	} else if m.codeWS.Data.ShowAllTerminals {
		return m.activeWorkspaceSessions()
	}
	af := m.activeCodeFolder()
	wsList := m.activeWorkspaceSessions()
	if af == nil {
		return wsList
	}
	out := make([]*embeddedTermSession, 0, len(wsList))
	idx := m.ensureFolderIndex()
	for _, s := range wsList {
		if m.sessionMatchesFolderWithIndex(idx, s, af) {
			out = append(out, s)
		}
	}
	return out
}

func (m *Module) workspaceActiveTerminalSession() *embeddedTermSession {
	if m.codeWS.Data.LayoutMode == codews.LayoutDock {
		return m.dockVisibleActiveSession()
	}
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
	n := 0
	for _, s := range m.term.Sessions {
		if s == nil || !m.sessionBelongsToActiveWorkspace(s) || !s.hasRunningPane() {
			continue
		}
		if m.sessionMatchesFolderDirect(s, &f) {
			n++
		}
	}
	return n
}

func (m *Module) setWorkspaceLayoutMode(mode codews.LayoutMode) {
	if m.codeWS.Data.LayoutMode == mode {
		return
	}
	m.applyWorkspaceLayout(mode)
	if mode != codews.LayoutStage && mode != codews.LayoutTermOnly {
		m.codeWS.StagePeekTermID = ""
	}
	if mode == codews.LayoutTermOnly {
		m.syncDockActiveTargetForCurrentFolder()
		if sess := m.workspaceFindSessionByID(m.codeWS.ActiveTermID); sess != nil {
			if ap := sess.activePane(); ap != nil {
				// 旧布局的 ViewHandle 可能尚未卸载，新视图挂载时再接管输入焦点。
				ap.PendingFocus = true
			}
		}
	}
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategorySwitch, "workspace.layout.switch", "workspace", map[string]string{"layout": string(mode)})
	m.bumpWorkspaceAll()
}

func (m *Module) applyWorkspaceLayout(mode codews.LayoutMode) {
	wasTerminal := m.IsTerminalOnlyLayout()
	if mode == codews.LayoutTermOnly && !wasTerminal {
		m.codeWS.Data.WorkbenchLayout = m.codeWS.Data.LayoutMode
		if current := m.workspaceActiveTerminalSession(); current != nil {
			m.codeWS.ActiveTermID = current.ID
		}
	}
	m.codeWS.Data.LayoutMode = mode
	if wasTerminal != m.IsTerminalOnlyLayout() {
		uikit.BumpChrome()
	}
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
	m.applyWorkspaceLayout(codews.LayoutStage)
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

func (m *Module) beginCodeWorkspaceFrame() bool {
	if m.codeWS.inRenderFrame {
		return false
	}
	m.codeWS.inRenderFrame = true
	m.codeWS.frameRenderSeq++
	if m.codeWS.frameRenderSeq == 0 {
		m.codeWS.frameRenderSeq = 1
	}
	return true
}

func (m *Module) endCodeWorkspaceFrame(owned bool) {
	if !owned {
		return
	}
	m.codeWS.inRenderFrame = false
	m.codeWS.sessionByIDFrame = 0
	m.codeWS.dockSyncedFrame = 0
}

func (m *Module) invalidateSessionByIDCache() {
	m.codeWS.sessionByIDFrame = 0
}

func (m *Module) invalidateDockSync() {
	m.codeWS.dockSyncedFrame = 0
	m.codeWS.scopeCacheValid = false
}

func (m *Module) workspaceFindSessionByID(id string) *embeddedTermSession {
	if id == "" {
		return nil
	}
	sessions := m.term.Sessions
	if len(sessions) == 0 {
		return nil
	}
	if m.codeWS.inRenderFrame {
		first := sessions[0]
		last := sessions[len(sessions)-1]
		if m.codeWS.sessionByIDFrame != m.codeWS.frameRenderSeq ||
			m.codeWS.sessionByIDLen != len(sessions) ||
			m.codeWS.sessionByIDFirst != first ||
			m.codeWS.sessionByIDLast != last {
			if m.codeWS.sessionByID == nil {
				m.codeWS.sessionByID = make(map[string]*embeddedTermSession, len(sessions))
			} else {
				clear(m.codeWS.sessionByID)
			}
			for _, s := range sessions {
				if s != nil && s.ID != "" {
					if _, exists := m.codeWS.sessionByID[s.ID]; !exists {
						m.codeWS.sessionByID[s.ID] = s
					}
				}
			}
			m.codeWS.sessionByIDFrame = m.codeWS.frameRenderSeq
			m.codeWS.sessionByIDLen = len(sessions)
			m.codeWS.sessionByIDFirst = first
			m.codeWS.sessionByIDLast = last
		}
		return m.codeWS.sessionByID[id]
	}
	for _, s := range sessions {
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
	var previewSeq uint64
	if ap.Term != nil {
		previewSeq = ap.OutputPreview.Seq()
		if !ap.TailPreviewAt.IsZero() && ap.TailPreviewCount >= maxLines && (ap.TailPreviewSeq == previewSeq || time.Since(ap.TailPreviewAt) < 500*time.Millisecond) {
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
			t := termkit.FormatPreviewLine(l)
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
		ap.TailPreviewSeq = previewSeq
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
		src = m.activeWorkspaceSessions()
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
	// 优先以原始字符串解析 ssh:// URI，保留合法 POSIX 尾部空格不被 TrimSpace 抹掉（#21）。
	if ha, pa, okA := codews.ParseRemoteSSHURI(a); okA {
		hb, pb, okB := codews.ParseRemoteSSHURI(b)
		return okB && ha == hb && pa == pb
	}
	if codews.IsRemoteSSHURI(b) {
		return false
	}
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

func joinWorkspaceSubPath(base, seg string) string {
	b := strings.TrimSpace(base)
	s := strings.TrimSpace(seg)
	if b == "" {
		return s
	}
	if s == "" {
		return b
	}
	if strings.HasPrefix(b, "/") {
		return path.Join(b, s)
	}
	return filepath.Join(b, s)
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
