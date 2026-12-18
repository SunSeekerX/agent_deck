package ui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	sftpdrv "agent_deck/internal/drivers/sftp"
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/compare"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// compareTab holds the self-contained runtime state of one open Compare Studio tab.
type compareTab struct {
	leftDigest, rightDigest                  [32]byte
	leftLoaded, rightLoaded                  bool
	mergeEncoding                            string
	mergeSource                              string
	mergeDigest                              [32]byte
	accepted                                 comparisonInput
	epoch, viewVersion, selectionVersion     uint64
	leftVersion, rightVersion, outputVersion uint64
	cancelWrite                              context.CancelFunc
	autoKind                                 bool
	revealFolder, revealText, revealMerge    bool
	leftEd, rightEd                          *editor.State

	ID          string
	Title       string
	Kind        compare.SessionKind
	LeftPath    string
	RightPath   string
	BasePath    string
	OutputPath  string
	LeftHostID  string
	RightHostID string

	// Two-way path input signals so Browse / Drag-Drop / Swap immediately refresh TextInputBase.
	leftPathSig   *ui.Signal[string]
	rightPathSig  *ui.Signal[string]
	basePathSig   *ui.Signal[string]
	outputPathSig *ui.Signal[string]

	Loading        bool
	LoadingStage   string
	LoadingDetail  string
	LoadingLeft    int64
	LoadingRight   int64
	LoadingDone    int64
	LoadingTotal   int64
	LoadingStarted time.Time
	StatusMsg      string
	ErrorMsg       string
	DirtyLeft      bool
	DirtyRight     bool
	DirtyOut       bool

	// Shared filter / display state
	DisplayFilter compare.DisplayFilter
	SearchQuery   string

	// Folder Compare / Merge / Sync state
	FolderCriteria     compare.FolderCriteria
	FilterConfig       compare.FilterConfig
	SyncConfig         compare.SyncConfig
	FolderResult       *compare.FolderCompareResult
	FolderExpanded     map[string]bool
	FolderSelected     map[string]bool
	FolderActive       string
	FolderPreview      string
	FolderShowPreview  bool
	FolderSortCol      string // "" | "name" | "size" | "time"
	FolderSortDesc     bool
	FolderLastClickKey string
	FolderLastClickAt  time.Time
	MergeResult        *compare.FolderMergeResult
	SyncPlan           *compare.SyncPlan
	SyncRunning        bool
	SyncProgress       string

	// Text Compare / Patch state
	TextRules         compare.TextRuleConfig
	LeftText          string
	RightText         string
	LeftDetectedEnc   string
	RightDetectedEnc  string
	TextDiff          *compare.TextDiffResult
	ManualAlignments  []compare.ManualAlignment
	PendingAlignLeft  int // -1 when inactive
	ActiveRowIdx      int
	ActiveHunkIdx     int
	TextUnifiedMode   bool
	TextEditorMode    bool // toggle native editor.DiffView + DiffMinimap mode
	TextEditLeftMode  bool
	TextEditRightMode bool
	ShowWhitespace    bool
	WordWrap          bool
	DiffViewState     *editor.DiffState
	PatchFiles        []compare.PatchFileEntry
	ActivePatchFile   int

	// 3-Way Text Merge state
	BaseText        string
	OutputText      string
	TextMerge       *compare.TextMergeResult
	ActiveConflict  int
	MergeOutEdState *editor.State

	// Table Compare state
	TableRules       compare.TableRuleConfig
	LeftTable        compare.TableDataset
	RightTable       compare.TableDataset
	TableResult      *compare.TableCompareResult
	ActiveTableRow   int
	TableColumnStart int

	// Hex Compare state
	HexRules        compare.HexRuleConfig
	LeftBytes       []byte
	RightBytes      []byte
	HexResult       *compare.HexCompareResult
	HexReveal       bool
	HexActiveOffset int64
	HexSearchQuery  string
	HexSearchIsHex  bool
	HexGotoInput    string

	// Picture Compare state
	PictureRules     compare.PictureRuleConfig
	LeftImgRaw       *image.NRGBA
	RightImgRaw      *image.NRGBA
	LeftImgFmt       string
	RightImgFmt      string
	PictureResult    *compare.PictureCompareResult
	LeftBmp          *ui.Bitmap
	RightBmp         *ui.Bitmap
	DiffBmp          *ui.Bitmap
	PicZoomPercent   int
	PicFocusDiffOnly bool
	PicProbeX        int
	PicProbeY        int
	PicProbe         compare.PixelProbe

	// Structured Compare state (MP3 / Version / Registry)
	LeftAudio        compare.AudioMeta
	RightAudio       compare.AudioMeta
	LeftVersion      compare.BinaryVersionInfo
	RightVersion     compare.BinaryVersionInfo
	LeftReg          compare.RegistrySnapshot
	RightReg         compare.RegistrySnapshot
	StructuredResult *compare.StructuredCompareResult
	ActiveStructRow  int
}

type compareModalKind string

const (
	modalNone        compareModalKind = ""
	modalRules       compareModalKind = "rules"
	modalReport      compareModalKind = "report"
	modalScript      compareModalKind = "script"
	modalBatchRename compareModalKind = "batch_rename"
	modalFormats     compareModalKind = "formats"
	modalSaveSession compareModalKind = "save_session"
	modalSnapshot    compareModalKind = "snapshot"
	modalSFTPPicker  compareModalKind = "sftp_picker"
)

type compareModalState struct {
	Open    bool
	Kind    compareModalKind
	Busy    bool
	ErrMsg  string
	InfoMsg string

	// Report modal fields
	ReportFormat    compare.ReportFormat
	ReportOnlyDiffs bool
	ReportPreview   string
	ReportLoading   bool
	ReportRevision  uint64

	// Script modal fields
	scriptSig     *ui.Signal[string]
	ScriptText    string
	ScriptArg1    string
	ScriptArg2    string
	ScriptArg3    string
	ScriptLogs    []compare.ScriptLogLine
	ScriptRunning bool

	// Batch rename fields
	RenameSide     string // left | right
	RenameRule     compare.BatchRenameRule
	RenamePreview  []compare.BatchRenamePreviewItem
	RenameRevision uint64
	PreviewRule    compare.BatchRenameRule
	PreviewTab     string
	PreviewEpoch   uint64

	// Save session fields
	SaveName   string
	SaveFolder string

	// Snapshot fields
	SnapSide    string // left | right
	SnapOutPath string
	SnapCRC32   bool
	SnapSHA256  bool

	// SFTP Picker fields
	PickerSide   string // left | right | base
	PickerHostID string
	PickerPath   string

	// Custom format creation fields
	NewFmtName        string
	NewFmtMasks       string
	NewFmtLineComment string

	// Rules modal power-editor inputs (Replacements / Unimportant Regex / Folder Alignment Overrides)
	NewReplaceFind  string
	NewReplaceWith  string
	NewUnimpRegex   string
	NewAlignPattern string
	NewAlignReplace string
}

type compareUIState struct {
	ShowHome        bool
	Tabs            []*compareTab
	ActiveTabID     string
	NextTabSeq      int
	HomeSearch      string
	HomeQuickLeft   string
	HomeQuickRight  string
	homeLeftSig     *ui.Signal[string]
	homeRightSig    *ui.Signal[string]
	PendingLeftPath string
	PendingLeftHost string
	lastElemDropAt  time.Time
	lastDropKey     string

	Store        compare.SessionStoreData
	ExplorerMenu compare.ShellExtensionStatus
	Modal        compareModalState
}

func newCompareTab(seq int, kind compare.SessionKind) *compareTab {
	if kind == "" || kind == compare.SessionAuto {
		kind = compare.SessionText
	}
	return &compareTab{
		ID:               fmt.Sprintf("cmp_%d", seq),
		Kind:             kind,
		DisplayFilter:    compare.DisplayAll,
		FolderCriteria:   compare.DefaultFolderCriteria(),
		SyncConfig:       compare.DefaultSyncConfig(compare.SyncUpdateRight),
		FolderExpanded:   map[string]bool{},
		FolderSelected:   map[string]bool{},
		TextRules:        compare.DefaultTextRuleConfig(),
		PendingAlignLeft: -1,
		TableRules:       compare.DefaultTableRuleConfig(),
		HexRules:         compare.DefaultHexRuleConfig(),
		PictureRules:     compare.DefaultPictureRuleConfig(),
		PicZoomPercent:   100,
	}
}

func (t *compareTab) ensurePathSignal(sig **ui.Signal[string], field *string) *ui.Signal[string] {
	if *sig == nil {
		*sig = ui.NewSignal(*field)
	} else if (*sig).Peek() != *field {
		(*sig).Set(*field)
	}
	return *sig
}

func (t *compareTab) leftSig() *ui.Signal[string] {
	return t.ensurePathSignal(&t.leftPathSig, &t.LeftPath)
}
func (t *compareTab) rightSig() *ui.Signal[string] {
	return t.ensurePathSignal(&t.rightPathSig, &t.RightPath)
}
func (t *compareTab) baseSig() *ui.Signal[string] {
	return t.ensurePathSignal(&t.basePathSig, &t.BasePath)
}
func (t *compareTab) outputSig() *ui.Signal[string] {
	return t.ensurePathSignal(&t.outputPathSig, &t.OutputPath)
}

func (t *compareTab) setLeftPath(v string) {
	t.LeftPath = v
	if t.leftPathSig != nil && t.leftPathSig.Peek() != v {
		t.leftPathSig.Set(v)
	}
}

func (t *compareTab) setRightPath(v string) {
	t.RightPath = v
	if t.rightPathSig != nil && t.rightPathSig.Peek() != v {
		t.rightPathSig.Set(v)
	}
}

func (t *compareTab) setBasePath(v string) {
	t.BasePath = v
	if t.basePathSig != nil && t.basePathSig.Peek() != v {
		t.basePathSig.Set(v)
	}
}

func (t *compareTab) setOutputPath(v string) {
	t.OutputPath = v
	if t.outputPathSig != nil && t.outputPathSig.Peek() != v {
		t.outputPathSig.Set(v)
	}
}

func (st *compareUIState) homeQuickLeftSig() *ui.Signal[string] {
	if st.homeLeftSig == nil {
		st.homeLeftSig = ui.NewSignal(st.HomeQuickLeft)
	} else if st.homeLeftSig.Peek() != st.HomeQuickLeft {
		st.homeLeftSig.Set(st.HomeQuickLeft)
	}
	return st.homeLeftSig
}

func (st *compareUIState) homeQuickRightSig() *ui.Signal[string] {
	if st.homeRightSig == nil {
		st.homeRightSig = ui.NewSignal(st.HomeQuickRight)
	} else if st.homeRightSig.Peek() != st.HomeQuickRight {
		st.homeRightSig.Set(st.HomeQuickRight)
	}
	return st.homeRightSig
}

// mirrorSignalToField binds a persistent Signal back into *field within the current reactive render scope.
func mirrorSignalToField(sig *ui.Signal[string], field *string) {
	first := true
	ui.Watch(sig.Get, func(v, _ string) {
		if first {
			first = false
			return
		}
		if field != nil {
			*field = v
		}
	})
}

func (st *compareUIState) setHomeQuickLeft(v string) {
	st.HomeQuickLeft = v
	if st.homeLeftSig != nil && st.homeLeftSig.Peek() != v {
		st.homeLeftSig.Set(v)
	}
}

func (st *compareUIState) setHomeQuickRight(v string) {
	st.HomeQuickRight = v
	if st.homeRightSig != nil && st.homeRightSig.Peek() != v {
		st.homeRightSig.Set(v)
	}
}

func (m *Module) ensureState() *compareUIState {
	if m.st == nil {
		m.st = &compareUIState{
			ShowHome: true,
			Store:    compare.DefaultSessionStoreData(),
		}
	}
	return m.st
}

func (m *Module) activeTab() *compareTab {
	st := m.ensureState()
	if st.ShowHome || st.ActiveTabID == "" {
		return nil
	}
	for _, t := range st.Tabs {
		if t.ID == st.ActiveTabID {
			return t
		}
	}
	return nil
}

func (m *Module) openNewTab(kind compare.SessionKind, left, right, base, out string) *compareTab {
	st := m.ensureState()
	st.NextTabSeq++
	resolvedKind := kind
	if resolvedKind == "" || resolvedKind == compare.SessionAuto {
		resolvedKind = compare.GuessSessionKind(left, right)
	}
	tab := newCompareTab(st.NextTabSeq, resolvedKind)
	tab.autoKind = kind == "" || kind == compare.SessionAuto
	tab.LeftPath = compare.CleanPath(left)
	tab.RightPath = compare.CleanPath(right)
	tab.BasePath = strings.TrimSpace(base)
	tab.OutputPath = strings.TrimSpace(out)
	tab.Title = deriveTabTitle(tab)
	st.Tabs = append(st.Tabs, tab)
	st.ActiveTabID = tab.ID
	st.ShowHome = false
	m.shellRev.Bump()
	m.contentRev.Bump()
	return tab
}

func (m *Module) closeTab(tabID string) {
	t := m.findTabByID(tabID)
	if t == nil {
		return
	}
	if t.SyncRunning {
		m.notifyToast(i18n.T("t_compare_working"), "", "warning")
		return
	}
	m.guardReplace(t, func() { m.closeCleanTab(tabID) })
}
func (m *Module) closeCleanTab(tabID string) {
	st := m.ensureState()
	idx := -1
	for i, t := range st.Tabs {
		if t.ID == tabID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	m.runner.Cancel(tabID)
	m.runner.Cancel("preview/" + tabID)
	st.Tabs = append(st.Tabs[:idx], st.Tabs[idx+1:]...)
	if st.ActiveTabID == tabID {
		if len(st.Tabs) == 0 {
			st.ActiveTabID = ""
			st.ShowHome = true
		} else {
			nextIdx := min(idx, len(st.Tabs)-1)
			st.ActiveTabID = st.Tabs[nextIdx].ID
		}
	}
	m.shellRev.Bump()
	m.contentRev.Bump()
}

func deriveTabTitle(tab *compareTab) string {
	if tab == nil {
		return ""
	}
	l := shortEndpointBase(tab.LeftPath)
	r := shortEndpointBase(tab.RightPath)
	if l != "" && r != "" {
		if l == r {
			return l
		}
		return l + " ↔ " + r
	}
	if l != "" {
		return l
	}
	if r != "" {
		return r
	}
	return sessionKindDisplayName(tab.Kind)
}

func shortEndpointBase(raw string) string {
	s := compare.SafeLabel(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	s = strings.TrimRight(s, `\/`)
	if idx := strings.LastIndexAny(s, `\/`); idx >= 0 && idx+1 < len(s) {
		return s[idx+1:]
	}
	return s
}

func (m *Module) vfsOpenOpts() compare.VFSOpenOptions {
	if m.isDemo() || m.host == nil {
		return compare.VFSOpenOptions{}
	}
	ws, ok := host.UseService[sshcore.WorkspacePort](m.host)
	if !ok || ws == nil || ws.Store() == nil || ws.Pool() == nil {
		return compare.VFSOpenOptions{}
	}
	m.sshOnce.Do(func() { m.sftpMgr = sftpdrv.NewManager() })
	return compare.VFSOpenOptions{SFTPResolver: &compare.PoolSFTPResolver{Store: ws.Store(), Pool: ws.Pool(), Manager: m.sftpMgr}}
}

func (m *Module) refreshSSHHosts() {
	if m.host == nil || m.isDemo() {
		return
	}
	ws, ok := host.UseService[sshcore.WorkspacePort](m.host)
	if !ok || ws == nil || ws.Store() == nil {
		return
	}
	store := ws.Store()
	go func() {
		hosts, err := store.ListHostsMeta()
		m.updateUI(func() {
			if m.baseContext().Err() != nil {
				return
			}
			if err != nil {
				m.notifyToast(i18n.T("t_compare_op_failed"), err.Error(), "error")
				return
			}
			m.sshHostsMu.Lock()
			m.sshHosts = hosts
			m.sshHostsMu.Unlock()
			m.modalRev.Bump()
		})
	}()
}

func (m *Module) listSSHHosts() []sshcore.HostProfile {
	m.sshHostsMu.RLock()
	defer m.sshHostsMu.RUnlock()
	return append([]sshcore.HostProfile(nil), m.sshHosts...)
}

func (m *Module) endpointFor(rawPath, hostID string) compare.EndpointSpec {
	trimmed := compare.CleanPath(rawPath)
	if strings.TrimSpace(hostID) != "" {
		return compare.SFTPPath(hostID, trimmed)
	}
	return compare.ParseEndpoint(trimmed)
}

// cancelTabCompare cancels an in-flight comparison job for tab.
func (m *Module) cancelTabCompare(tab *compareTab) {
	if tab == nil {
		return
	}
	if tab.cancelWrite != nil {
		tab.cancelWrite()
		tab.LoadingDetail = i18n.T("t_compare_cancelling")
		m.contentRev.Bump()
		return
	}
	tab.epoch++
	m.runner.Cancel(tab.ID)
	tab.Loading = false
	tab.LoadingStage = ""
	tab.LoadingDetail = ""
	tab.StatusMsg = i18n.T("t_compare_status_cancelled")
	m.shellRev.Bump()
	m.contentRev.Bump()
	uikit.BumpChrome()
}

// runTabCompare executes the comparison for tab asynchronously without blocking the UI thread.
func (m *Module) runTabCompare(tab *compareTab) {
	if tab == nil || tab.SyncRunning {
		return
	}
	m.guardReplace(tab, func() { m.startCompare(tab) })
}
func (m *Module) startCompare(tab *compareTab) {
	if tab == nil {
		return
	}
	hasLeft := compare.CleanPath(tab.LeftPath) != ""
	hasRight := compare.CleanPath(tab.RightPath) != ""
	hasInMem := tab.LeftText != "" || tab.RightText != "" || len(tab.LeftBytes) > 0 || len(tab.RightBytes) > 0 || tab.LeftImgRaw != nil || tab.RightImgRaw != nil
	if !hasLeft && !hasRight && !hasInMem {
		m.notifyToast(i18n.T("t_compare_need_paths_title"), i18n.T("t_compare_need_paths_desc"), "warning")
		return
	}
	if m.isDemo() {
		m.notifyToast(i18n.T("t_compare_read_only"), "", "warning")
		return
	}
	if tab.Kind == compare.SessionFolderSync && (!hasLeft || !hasRight) || tab.Kind == compare.SessionFolderMerge && (!hasLeft || !hasRight || compare.CleanPath(tab.BasePath) == "") {
		m.invalidate(tab)
		tab.ErrorMsg = i18n.T("t_compare_need_both")
		m.contentRev.Bump()
		return
	}
	tab.setLeftPath(compare.CleanPath(tab.LeftPath))
	tab.setRightPath(compare.CleanPath(tab.RightPath))
	tab.setBasePath(compare.CleanPath(tab.BasePath))
	previous := tab.accepted
	m.invalidate(tab)
	if previous != tab.input() {
		tab.ManualAlignments = nil
		tab.PendingAlignLeft = -1
		tab.ActiveRowIdx = 0
		tab.ActiveHunkIdx = 0
	}
	tab.Title = deriveTabTitle(tab)
	tab.ErrorMsg = ""
	tab.StatusMsg = i18n.T("t_compare_status_running")
	tab.Loading = true
	tab.LoadingStage = "scanning"
	tab.LoadingDetail = i18n.T("t_compare_status_running")
	tab.LoadingLeft = 0
	tab.LoadingRight = 0
	tab.LoadingDone = 0
	tab.LoadingTotal = 0
	tab.LoadingStarted = time.Now()
	m.shellRev.Bump()
	m.contentRev.Bump()
	uikit.BumpChrome()

	tabID := tab.ID
	kind := tab.Kind
	auto, epoch, input := tab.autoKind, tab.epoch, tab.input()
	leftSpec := m.endpointFor(tab.LeftPath, tab.LeftHostID)
	rightSpec := m.endpointFor(tab.RightPath, tab.RightHostID)
	baseSpec := m.endpointFor(tab.BasePath, "")
	fCrit := tab.FolderCriteria
	fFilt := tab.FilterConfig
	sCfg := tab.SyncConfig
	tRules := tab.TextRules.Clone()
	tRules.CustomFormats = append([]compare.FileFormatSpec(nil), m.ensureState().Store.CustomFormats...)
	tab.TextRules.CustomFormats = tRules.CustomFormats
	fCrit.TextRules = tRules
	fFilt.AlignmentOverride = append([]compare.AlignmentOverride(nil), fFilt.AlignmentOverride...)
	aligns := append([]compare.ManualAlignment(nil), tab.ManualAlignments...)
	tblRules := tab.TableRules
	tblRules.Columns = append([]compare.ColumnRule(nil), tblRules.Columns...)
	hexRules := tab.HexRules
	picRules := tab.PictureRules
	opts := m.vfsOpenOpts()
	inLeftText := tab.LeftText
	inRightText := tab.RightText
	inBaseText := tab.BaseText
	inLeftBytes := tab.LeftBytes
	inRightBytes := tab.RightBytes

	if !hasLeft && previous.Left != "" {
		inLeftText = ""
		inLeftBytes = nil
	}
	if !hasRight && previous.Right != "" {
		inRightText = ""
		inRightBytes = nil
	}
	if input.Base == "" && previous.Base != "" {
		inBaseText = ""
	}
	m.activeOps.Add(1)
	m.workers.Add(1)
	uistore.RunKeyedLatest(&m.runner, tabID, m.baseContext(), m.updateUI,
		func(ctx context.Context) (result func()) {
			defer m.workers.Done()
			defer m.activeOps.Add(-1)
			defer func() {
				if e := recover(); e != nil {
					result = m.applyTabErr(tabID, fmt.Errorf("comparison failed: %v", e))
				}
			}()
			if auto {
				kind = compare.DetectSessionKind(leftSpec.Raw, rightSpec.Raw)
			}
			return m.executeTabCompareWork(ctx, tabID, epoch, kind, leftSpec, rightSpec, baseSpec, fCrit, fFilt, sCfg, tRules, aligns, tblRules, hexRules, picRules, opts, inLeftText, inRightText, inBaseText, inLeftBytes, inRightBytes)
		},
		func(apply func()) {
			if tab.epoch != epoch || m.findTabByID(tabID) != tab {
				return
			}
			if tab.input() != input {
				m.invalidate(tab)
				return
			}
			tab.Kind = kind
			if apply != nil {
				apply()
			}
			if tab.ErrorMsg == "" {
				tab.accepted = tab.input()
				tab.DirtyLeft = false
				tab.DirtyRight = false
				tab.DirtyOut = false
				tab.viewVersion++
				m.recordRecentSession(tab)
			}
			m.shellRev.Bump()
			m.contentRev.Bump()
			uikit.BumpChrome()
		},
	)
}

func (m *Module) executeTabCompareWork(
	ctx context.Context,
	tabID string,
	epoch uint64,
	kind compare.SessionKind,
	leftSpec, rightSpec, baseSpec compare.EndpointSpec,
	fCrit compare.FolderCriteria,
	fFilt compare.FilterConfig,
	sCfg compare.SyncConfig,
	tRules compare.TextRuleConfig,
	aligns []compare.ManualAlignment,
	tblRules compare.TableRuleConfig,
	hexRules compare.HexRuleConfig,
	picRules compare.PictureRuleConfig,
	vfsOpts compare.VFSOpenOptions,
	inLeftText, inRightText, inBaseText string,
	inLeftBytes, inRightBytes []byte,
) func() {
	var ld, rd [32]byte
	var loadedLeft, loadedRight bool
	readSideBytes := func(spec compare.EndpointSpec) ([]byte, error) {
		b, err := compare.ReadEndpoint(ctx, spec, vfsOpts)
		if err == nil && (kind == compare.SessionText || kind == compare.SessionTable || kind == compare.SessionHex) {
			sum := sha256.Sum256(b)
			if spec == leftSpec {
				ld = sum
				loadedLeft = true
			}
			if spec == rightSpec {
				rd = sum
				loadedRight = true
			}
		}
		return b, err
	}
	progress := func(pr compare.FolderProgress) {
		m.updateUI(func() {
			t := m.findTabByID(tabID)
			if t == nil || t.epoch != epoch || ctx.Err() != nil || !t.Loading {
				return
			}
			t.LoadingStage = pr.Stage
			t.LoadingLeft = pr.LeftScanned
			t.LoadingRight = pr.RightScanned
			t.LoadingDone = pr.ContentDone
			t.LoadingTotal = pr.ContentTotal
			switch pr.Stage {
			case "comparing":
				t.LoadingDetail = i18n.Tf("t_compare_progress_comparing", i18n.Args{
					"done":  pr.ContentDone,
					"total": pr.ContentTotal,
				})
			case "building":
				t.LoadingDetail = i18n.T("t_compare_progress_building")
			default:
				t.LoadingDetail = i18n.Tf("t_compare_progress_scanning", i18n.Args{
					"left":  pr.LeftScanned,
					"right": pr.RightScanned,
				})
			}
			if kind == compare.SessionFolderMerge && pr.Stage == "scanning" {
				t.LoadingDetail += fmt.Sprintf(" · %s %d", i18n.T("t_compare_side_base"), pr.BaseScanned)
			}
			t.StatusMsg = t.LoadingDetail
			m.contentRev.Bump()
		})
	}
	switch kind {
	case compare.SessionFolder, compare.SessionFolderSync:
		var lv, rv compare.VFS
		var err error
		if leftSpec.Raw != "" {
			lv, err = compare.OpenVFS(ctx, leftSpec, vfsOpts)
			if err != nil {
				return m.applyTabErr(tabID, err)
			}
			defer lv.Close()
		}
		if rightSpec.Raw != "" {
			rv, err = compare.OpenVFS(ctx, rightSpec, vfsOpts)
			if err != nil {
				return m.applyTabErr(tabID, err)
			}
			defer rv.Close()
		}
		res, err := compare.CompareFoldersWithProgress(ctx, lv, rv, fCrit, fFilt, progress)
		if err != nil {
			return m.applyTabErr(tabID, err)
		}
		var plan *compare.SyncPlan
		if kind == compare.SessionFolderSync {
			plan = compare.BuildSyncPlan(res, sCfg)
		}
		return func() {
			t := m.findTabByID(tabID)
			if t == nil {
				return
			}
			t.Loading = false
			t.LoadingStage = ""
			t.LoadingDetail = ""
			t.FolderResult = res
			t.SyncPlan = plan
			t.StatusMsg = i18n.Tf("t_compare_folder_done_status", i18n.Args{
				"files": res.Stats.TotalFiles,
				"diffs": res.Stats.TotalFiles - res.Stats.SameFiles,
				"ms":    res.Duration.Milliseconds(),
			})
		}

	case compare.SessionFolderMerge:
		var lv, bv, rv compare.VFS
		var err error
		if leftSpec.Raw != "" {
			lv, err = compare.OpenVFS(ctx, leftSpec, vfsOpts)
			if err != nil {
				return m.applyTabErr(tabID, err)
			}
			defer lv.Close()
		}
		if baseSpec.Raw != "" {
			bv, err = compare.OpenVFS(ctx, baseSpec, vfsOpts)
			if err != nil {
				return m.applyTabErr(tabID, err)
			}
			defer bv.Close()
		}
		if rightSpec.Raw != "" {
			rv, err = compare.OpenVFS(ctx, rightSpec, vfsOpts)
			if err != nil {
				return m.applyTabErr(tabID, err)
			}
			defer rv.Close()
		}
		mRes, err := compare.AnalyzeFolderMergeWithProgress(ctx, lv, bv, rv, fCrit, fFilt, progress)
		if err != nil {
			return m.applyTabErr(tabID, err)
		}
		return func() {
			t := m.findTabByID(tabID)
			if t == nil {
				return
			}
			t.Loading = false
			t.MergeResult = mRes
			t.StatusMsg = i18n.Tf("t_compare_merge_done_status", i18n.Args{
				"total":     mRes.Stats.Total,
				"conflicts": mRes.Stats.Conflicts,
				"mergeable": mRes.Stats.Mergeable,
			})
		}

	case compare.SessionText:
		lt, rt := inLeftText, inRightText
		lEnc, rEnc := "utf-8", "utf-8"
		if leftSpec.Raw != "" {
			if raw, err := readSideBytes(leftSpec); err == nil {
				lt, lEnc = compare.ExtractDocumentText(leftSpec.Filename(), raw, tRules.LeftEncoding)
				if !bytes.Equal(raw, compare.EncodeTextWithEncoding(lt, lEnc)) {
					lEnc = "lossy"
				}
			} else {
				return m.applyTabErr(tabID, err)
			}
		}
		if rightSpec.Raw != "" {
			if raw, err := readSideBytes(rightSpec); err == nil {
				rt, rEnc = compare.ExtractDocumentText(rightSpec.Filename(), raw, tRules.RightEncoding)
				if !bytes.Equal(raw, compare.EncodeTextWithEncoding(rt, rEnc)) {
					rEnc = "lossy"
				}
			} else {
				return m.applyTabErr(tabID, err)
			}
		}
		diff := compare.DiffTextForFile(firstNonEmptyUI(leftSpec.Filename(), rightSpec.Filename()), lt, rt, tRules, aligns...)
		return func() {
			t := m.findTabByID(tabID)
			if t == nil {
				return
			}
			t.Loading = false
			t.leftDigest, t.rightDigest = ld, rd
			t.leftLoaded, t.rightLoaded = loadedLeft, loadedRight
			t.LeftText = lt
			t.RightText = rt
			t.LeftDetectedEnc = lEnc
			t.RightDetectedEnc = rEnc
			t.TextDiff = diff
			t.DirtyLeft = false
			t.DirtyRight = false
			t.syncDiffViewBuffers()
			t.StatusMsg = i18n.Tf("t_compare_text_done_status", i18n.Args{
				"diffs": diff.Stats.ImportantDiffs,
				"hunks": diff.Stats.HunkCount,
			})
		}

	case compare.SessionPatch:
		raw := inLeftText
		if leftSpec.Raw != "" {
			if b, err := readSideBytes(leftSpec); err == nil {
				raw, _ = compare.DecodeTextWithEncoding(b, "auto")
			} else {
				return m.applyTabErr(tabID, err)
			}
		}
		parsed := compare.ParseUnifiedPatch(raw)
		return func() {
			t := m.findTabByID(tabID)
			if t == nil {
				return
			}
			t.Loading = false
			t.LeftText = raw
			t.PatchFiles = parsed
			t.ActivePatchFile = 0
			t.StatusMsg = i18n.Tf("t_compare_patch_done_status", i18n.Args{"files": len(parsed)})
		}

	case compare.SessionTextMerge:
		var lenc, benc string
		lt, bt, rt := inLeftText, inBaseText, inRightText
		if leftSpec.Raw != "" {
			if raw, err := readSideBytes(leftSpec); err == nil {
				lt, lenc = compare.ExtractDocumentText(leftSpec.Filename(), raw, tRules.LeftEncoding)
			} else {
				return m.applyTabErr(tabID, err)
			}
		}
		if baseSpec.Raw != "" {
			if raw, err := readSideBytes(baseSpec); err == nil {
				bt, benc = compare.ExtractDocumentText(baseSpec.Filename(), raw, "auto")
			} else {
				return m.applyTabErr(tabID, err)
			}
		}
		if rightSpec.Raw != "" {
			if raw, err := readSideBytes(rightSpec); err == nil {
				rt, _ = compare.ExtractDocumentText(rightSpec.Filename(), raw, tRules.RightEncoding)
			} else {
				return m.applyTabErr(tabID, err)
			}
		}
		mRes := compare.MergeText3Way(lt, bt, rt, tRules)
		outStr := mRes.BuildOutput()
		return func() {
			t := m.findTabByID(tabID)
			if t == nil {
				return
			}
			t.Loading = false
			t.LeftText = lt
			t.BaseText = bt
			t.RightText = rt
			t.mergeSource = ""
			t.mergeEncoding = firstNonEmptyUI(benc, lenc, "utf-8")
			t.TextMerge = mRes
			t.OutputText = outStr
			t.syncMergeOutputBuffer()
			t.StatusMsg = i18n.Tf("t_compare_text_merge_done_status", i18n.Args{
				"conflicts": mRes.ConflictCount,
				"changes":   mRes.LeftChanges + mRes.RightChanges + mRes.BothSame,
			})
		}

	case compare.SessionTable:
		var dsL, dsR compare.TableDataset
		if leftSpec.Raw != "" {
			raw, err := readSideBytes(leftSpec)
			if err != nil {
				return m.applyTabErr(tabID, err)
			}
			dsL, err = compare.LoadTableDataset(leftSpec.Filename(), raw, tblRules, tblRules.LeftSheet)
			if err != nil {
				return m.applyTabErr(tabID, err)
			}
		}
		if rightSpec.Raw != "" {
			raw, err := readSideBytes(rightSpec)
			if err != nil {
				return m.applyTabErr(tabID, err)
			}
			dsR, err = compare.LoadTableDataset(rightSpec.Filename(), raw, tblRules, tblRules.RightSheet)
			if err != nil {
				return m.applyTabErr(tabID, err)
			}
		}
		tRes := compare.CompareTables(dsL, dsR, tblRules)
		return func() {
			t := m.findTabByID(tabID)
			if t == nil {
				return
			}
			t.Loading = false
			t.leftDigest, t.rightDigest = ld, rd
			t.leftLoaded, t.rightLoaded = loadedLeft, loadedRight
			t.LeftTable = dsL
			t.RightTable = dsR
			t.TableResult = tRes
			t.TableRules.Columns = tRes.Columns
			t.StatusMsg = i18n.Tf("t_compare_table_done_status", i18n.Args{
				"rows":  tRes.Stats.TotalRows,
				"diffs": tRes.Stats.DiffRows + tRes.Stats.LeftOnlyRows + tRes.Stats.RightOnlyRows,
			})
		}

	case compare.SessionHex:
		lb, rb := inLeftBytes, inRightBytes
		if leftSpec.Raw != "" {
			var err error
			lb, err = readSideBytes(leftSpec)
			if err != nil {
				return m.applyTabErr(tabID, err)
			}
		}
		if rightSpec.Raw != "" {
			var err error
			rb, err = readSideBytes(rightSpec)
			if err != nil {
				return m.applyTabErr(tabID, err)
			}
		}
		hRes, err := compare.CompareHexContext(ctx, lb, rb, hexRules)
		if err != nil {
			return m.applyTabErr(tabID, err)
		}
		return func() {
			t := m.findTabByID(tabID)
			if t == nil {
				return
			}
			t.Loading = false
			t.LeftBytes = lb
			t.RightBytes = rb
			t.leftDigest, t.rightDigest = ld, rd
			t.leftLoaded, t.rightLoaded = loadedLeft, loadedRight
			t.HexResult = hRes
			t.StatusMsg = i18n.Tf("t_compare_hex_done_status", i18n.Args{
				"diffs": hRes.Stats.DiffBytes + hRes.Stats.LeftOnlyBytes + hRes.Stats.RightOnlyBytes,
				"rows":  hRes.Stats.TotalRows,
			})
		}

	case compare.SessionPicture:
		var imgL, imgR *image.NRGBA
		var fmtL, fmtR string
		if leftSpec.Raw != "" {
			raw, err := readSideBytes(leftSpec)
			if err != nil {
				return m.applyTabErr(tabID, err)
			}
			imgL, fmtL, err = compare.DecodePictureBytes(raw)
			if err != nil {
				return m.applyTabErr(tabID, err)
			}
		}
		if rightSpec.Raw != "" {
			raw, err := readSideBytes(rightSpec)
			if err != nil {
				return m.applyTabErr(tabID, err)
			}
			imgR, fmtR, err = compare.DecodePictureBytes(raw)
			if err != nil {
				return m.applyTabErr(tabID, err)
			}
		}
		pRes := compare.ComparePictures(imgL, imgR, fmtL, fmtR, picRules)
		return func() {
			t := m.findTabByID(tabID)
			if t == nil {
				return
			}
			t.Loading = false
			t.LeftImgRaw = imgL
			t.RightImgRaw = imgR
			t.LeftImgFmt = fmtL
			t.RightImgFmt = fmtR
			t.applyPictureResult(pRes)
			t.StatusMsg = i18n.Tf("t_compare_pic_done_status", i18n.Args{
				"pct":  fmt.Sprintf("%.2f%%", pRes.Stats.DiffPercent),
				"psnr": fmt.Sprintf("%.1f dB", pRes.Stats.PSNR),
			})
		}

	case compare.SessionMP3:
		var lb, rb []byte
		var err error
		if leftSpec.Raw != "" {
			if lb, err = readSideBytes(leftSpec); err != nil {
				return m.applyTabErr(tabID, err)
			}
		}
		if rightSpec.Raw != "" {
			if rb, err = readSideBytes(rightSpec); err != nil {
				return m.applyTabErr(tabID, err)
			}
		}
		la := compare.ParseAudioMetaBytes(leftSpec.Filename(), lb)
		ra := compare.ParseAudioMetaBytes(rightSpec.Filename(), rb)
		sRes := compare.CompareAudioMeta(compare.SafeLabel(leftSpec.Raw), compare.SafeLabel(rightSpec.Raw), la, ra)
		return func() {
			t := m.findTabByID(tabID)
			if t == nil {
				return
			}
			t.Loading = false
			t.LeftBytes = lb
			t.RightBytes = rb
			t.LeftAudio = la
			t.RightAudio = ra
			t.StructuredResult = sRes
			t.StatusMsg = i18n.Tf("t_compare_struct_done_status", i18n.Args{"diffs": sRes.DiffCount + sRes.LeftOnly + sRes.RightOnly})
		}

	case compare.SessionVersion:
		var lb, rb []byte
		var err error
		if leftSpec.Raw != "" {
			if lb, err = readSideBytes(leftSpec); err != nil {
				return m.applyTabErr(tabID, err)
			}
		}
		if rightSpec.Raw != "" {
			if rb, err = readSideBytes(rightSpec); err != nil {
				return m.applyTabErr(tabID, err)
			}
		}
		lv := compare.ParseBinaryVersionBytes(leftSpec.Filename(), lb)
		rv := compare.ParseBinaryVersionBytes(rightSpec.Filename(), rb)
		sRes := compare.CompareBinaryVersions(compare.SafeLabel(leftSpec.Raw), compare.SafeLabel(rightSpec.Raw), lv, rv)
		return func() {
			t := m.findTabByID(tabID)
			if t == nil {
				return
			}
			t.Loading = false
			t.LeftVersion = lv
			t.RightVersion = rv
			t.StructuredResult = sRes
			t.StatusMsg = i18n.Tf("t_compare_struct_done_status", i18n.Args{"diffs": sRes.DiffCount + sRes.LeftOnly + sRes.RightOnly})
		}

	case compare.SessionRegistry:
		ls, err := compare.ReadRegistryEndpoint(ctx, leftSpec, vfsOpts)
		if err != nil {
			return m.applyTabErr(tabID, err)
		}
		rs, err := compare.ReadRegistryEndpoint(ctx, rightSpec, vfsOpts)
		if err != nil {
			return m.applyTabErr(tabID, err)
		}
		sRes := compare.CompareRegistry(ls, rs)
		return func() {
			t := m.findTabByID(tabID)
			if t == nil {
				return
			}
			t.Loading = false
			t.LeftReg = ls
			t.RightReg = rs
			t.StructuredResult = sRes
			t.StatusMsg = i18n.Tf("t_compare_struct_done_status", i18n.Args{"diffs": sRes.DiffCount + sRes.LeftOnly + sRes.RightOnly})
		}
	}

	return func() {
		if t := m.findTabByID(tabID); t != nil {
			t.Loading = false
		}
	}
}

func (m *Module) applyTabErr(tabID string, err error) func() {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	return func() {
		if t := m.findTabByID(tabID); t != nil {
			t.Loading = false
			t.ErrorMsg = msg
			t.StatusMsg = ""
		}
	}
}

func (m *Module) findTabByID(id string) *compareTab {
	st := m.ensureState()
	for _, t := range st.Tabs {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (t *compareTab) recomputeTextDiff() {
	if t == nil {
		return
	}
	t.TextDiff = compare.DiffTextForFile(firstNonEmptyUI(t.LeftPath, t.RightPath), t.LeftText, t.RightText, t.TextRules, t.ManualAlignments...)
	t.syncDiffViewBuffers()
}

func (t *compareTab) syncDiffViewBuffers() {
	if t == nil {
		return
	}
	if t.DiffViewState == nil {
		t.DiffViewState = &editor.DiffState{
			Layout:          editor.DiffSplit,
			Editable:        true,
			ExpandUnchanged: true,
			Connectors:      true,
			HunkActions:     true,
		}
	}
	if t.DiffViewState.Old == nil || bufferText(t.DiffViewState.Old) != t.LeftText {
		t.DiffViewState.Old = editor.NewBuffer(t.LeftText)
		t.leftEd = nil
	}
	if t.DiffViewState.New == nil || bufferText(t.DiffViewState.New) != t.RightText {
		t.DiffViewState.New = editor.NewBuffer(t.RightText)
		t.rightEd = nil
	}
	t.leftVersion = t.DiffViewState.Old.Version()
	t.rightVersion = t.DiffViewState.New.Version()
}
func bufferText(b *editor.Buffer) string {
	var sb strings.Builder
	_, _ = b.WriteTo(&sb)
	return sb.String()
}
func (t *compareTab) syncMergeOutputBuffer() {
	if t == nil {
		return
	}
	if t.MergeOutEdState == nil || t.MergeOutEdState.Buffer == nil || bufferText(t.MergeOutEdState.Buffer) != t.OutputText {
		t.MergeOutEdState = &editor.State{Buffer: editor.NewBuffer(t.OutputText)}
	}
	t.outputVersion = t.MergeOutEdState.Buffer.Version()
}
func (t *compareTab) recomputePictureDiff() {
	if t == nil {
		return
	}
	res := compare.ComparePictures(t.LeftImgRaw, t.RightImgRaw, t.LeftImgFmt, t.RightImgFmt, t.PictureRules)
	t.applyPictureResult(res)
}

func (t *compareTab) applyPictureResult(res *compare.PictureCompareResult) {
	t.PictureResult = res
	if res == nil {
		return
	}
	if res.LeftImg != nil {
		t.LeftBmp = ui.NewBitmap(res.LeftImg)
		if t.PicZoomPercent >= 200 {
			t.LeftBmp = t.LeftBmp.Pixelated()
		}
	}
	if res.RightImg != nil {
		t.RightBmp = ui.NewBitmap(res.RightImg)
		if t.PicZoomPercent >= 200 {
			t.RightBmp = t.RightBmp.Pixelated()
		}
	}
	if res.DiffImg != nil {
		t.DiffBmp = ui.NewBitmap(res.DiffImg)
		if t.PicZoomPercent >= 200 {
			t.DiffBmp = t.DiffBmp.Pixelated()
		}
	}
	if t.PicProbeX < 0 || t.PicProbeX >= res.Stats.CanvasWidth || t.PicProbeY < 0 || t.PicProbeY >= res.Stats.CanvasHeight {
		t.PicProbeX = res.Stats.CanvasWidth / 2
		t.PicProbeY = res.Stats.CanvasHeight / 2
	}
	t.PicProbe = compare.ProbePicturePixel(res, t.PicProbeX, t.PicProbeY, t.PictureRules)
}

func (m *Module) changePath(t *compareTab, side string, paths []string, hostID string, run bool) {
	if t == nil || t.SyncRunning || len(paths) == 0 || m.findTabByID(t.ID) != t {
		return
	}
	if side == "output" {
		t.setOutputPath(compare.CleanPath(paths[0]))
		m.contentRev.Bump()
		return
	}
	if len(paths) == 1 {
		p := compare.CleanPath(paths[0])
		if side == "left" && p == t.LeftPath && hostID == t.LeftHostID || side == "right" && p == t.RightPath && hostID == t.RightHostID || side == "base" && p == t.BasePath {
			return
		}
	} else if len(paths) == 2 && paths[0] == t.LeftPath && paths[1] == t.RightPath && t.LeftHostID == "" && t.RightHostID == "" {
		return
	}
	m.guardReplace(t, func() {
		old := t.input()
		one := compare.CleanPath(paths[0])
		if len(paths) >= 2 && side != "base" {
			t.LeftHostID = ""
			t.RightHostID = ""
			t.setLeftPath(one)
			t.setRightPath(compare.CleanPath(paths[1]))
		} else {
			switch side {
			case "left":
				t.LeftHostID = hostID
				t.setLeftPath(one)
			case "right":
				t.RightHostID = hostID
				t.setRightPath(one)
			case "base":
				t.setBasePath(one)
			}
		}
		if t.input() != old {
			m.clearLoadedInputs(t)
			m.invalidate(t)
			t.Title = deriveTabTitle(t)
			m.contentRev.Bump()
			m.shellRev.Bump()
		}
		if run && (t.Kind == compare.SessionPatch && t.LeftPath != "" || t.LeftPath != "" && t.RightPath != "" && (t.Kind != compare.SessionFolderMerge && t.Kind != compare.SessionTextMerge || t.BasePath != "")) {
			m.runTabCompare(t)
		}
	})
}

func (m *Module) handleSideFileDrop(tab *compareTab, side string, paths []string) {
	clean := cleanDroppedPaths(paths)
	if len(clean) == 0 || tab == nil {
		return
	}
	m.ensureState().lastDropKey = strings.Join(clean, "\x00")
	m.ensureState().lastElemDropAt = time.Now()
	if tab.Kind == compare.SessionFolder || tab.Kind == compare.SessionText {
		tab.autoKind = true
	}
	m.changePath(tab, side, clean, "", true)
}

func (m *Module) handleHomeQuickFileDrop(side string, paths []string) {
	clean := cleanDroppedPaths(paths)
	if len(clean) == 0 {
		return
	}
	st := m.ensureState()
	st.lastDropKey = strings.Join(clean, "\x00")
	st.lastElemDropAt = time.Now()
	if len(clean) >= 2 {
		st.setHomeQuickLeft(clean[0])
		st.setHomeQuickRight(clean[1])
		tab := m.openNewTab(compare.SessionAuto, clean[0], clean[1], "", "")
		m.runTabCompare(tab)
		return
	}
	one := clean[0]
	if side == "right" {
		st.setHomeQuickRight(one)
	} else {
		st.setHomeQuickLeft(one)
	}
	if strings.TrimSpace(st.HomeQuickLeft) != "" && strings.TrimSpace(st.HomeQuickRight) != "" {
		tab := m.openNewTab(compare.SessionAuto, st.HomeQuickLeft, st.HomeQuickRight, "", "")
		m.runTabCompare(tab)
		return
	}
	m.shellRev.Bump()
}

func cleanDroppedPaths(paths []string) []string {
	clean := make([]string, 0, len(paths))
	for _, raw := range paths {
		if p := strings.Trim(strings.TrimSpace(raw), `"'`); p != "" {
			clean = append(clean, p)
		}
	}
	return clean
}

func (m *Module) handleExternalFileDrop(paths []string) {
	clean := cleanDroppedPaths(paths)
	if len(clean) == 0 {
		return
	}
	st := m.ensureState()
	st.lastDropKey = strings.Join(clean, "\x00")
	st.lastElemDropAt = time.Now()
	if len(clean) >= 2 {
		kind := compare.SessionAuto
		tab := m.openNewTab(kind, clean[0], clean[1], "", "")
		m.runTabCompare(tab)
		return
	}
	// Single dropped path: fill empty side on active tab, or pair with pending left on Home.
	one := clean[0]
	tab := m.activeTab()
	if tab != nil && !st.ShowHome {
		side := "right"
		if tab.LeftPath == "" {
			side = "left"
		}
		m.handleSideFileDrop(tab, side, clean)
		return
	}
	if st.HomeQuickLeft != "" && st.HomeQuickLeft != one && st.HomeQuickRight == "" {
		st.setHomeQuickRight(one)
		kind := compare.SessionAuto
		t := m.openNewTab(kind, st.HomeQuickLeft, one, "", "")
		m.runTabCompare(t)
		return
	}
	if st.PendingLeftPath != "" && st.PendingLeftPath != one {
		left := st.PendingLeftPath
		st.PendingLeftPath = ""
		kind := compare.SessionAuto
		t := m.openNewTab(kind, left, one, "", "")
		m.runTabCompare(t)
		return
	}
	st.PendingLeftPath = one
	st.setHomeQuickLeft(one)
	m.notifyToast(i18n.T("t_compare_pending_left_set"), shortEndpointBase(one), "info")
	m.shellRev.Bump()
}

func (m *Module) syncLiveEditorBack(tab *compareTab) {
	if tab == nil || tab.DiffViewState == nil {
		return
	}
	changed := false
	if tab.DiffViewState.Old != nil {
		if s := bufferText(tab.DiffViewState.Old); s != tab.LeftText {
			tab.LeftText = s
			tab.DirtyLeft = true
			changed = true
		}
	}
	if tab.DiffViewState.New != nil {
		if s := bufferText(tab.DiffViewState.New); s != tab.RightText {
			tab.RightText = s
			tab.DirtyRight = true
			changed = true
		}
	}
	if changed {
		tab.recomputeTextDiff()
	}
}

func (m *Module) copyTextDiffForAI(tab *compareTab) {
	if tab == nil {
		return
	}
	if tab.TextEditorMode {
		m.syncLiveEditorBack(tab)
	}
	patch := compare.GenerateUnifiedPatch(compare.SafeLabel(firstNonEmptyUI(tab.LeftPath, "left")), compare.SafeLabel(firstNonEmptyUI(tab.RightPath, "right")), tab.LeftText, tab.RightText, 3)
	if strings.TrimSpace(patch) == "" {
		m.notifyToast(i18n.T("t_compare_st_same"), "", "info")
		return
	}
	md := "```diff\n" + patch + "\n```"
	if m.host != nil {
		m.host.CopyToClipboard(md)
	}
	m.notifyToast(i18n.T("t_compare_copied_for_ai"), "", "success")
}

func (m *Module) loadFolderQuickPreview(tab *compareTab, node *compare.FolderNode) {
	if tab == nil || node == nil || node.IsDir || !tab.FolderShowPreview || m.isDemo() || tab.Loading {
		return
	}
	tabID := tab.ID
	epoch := tab.epoch
	rel := node.RelPath
	tab.FolderPreview = ""
	leftSpec := m.endpointFor(tab.LeftPath, tab.LeftHostID)
	rightSpec := m.endpointFor(tab.RightPath, tab.RightHostID)
	opts := m.vfsOpenOpts()
	hasL := node.Left != nil
	hasR := node.Right != nil

	uistore.RunKeyedLatest(&m.runner, "preview/"+tabID, m.baseContext(), m.updateUI, func(parent context.Context) string {
		ctx, cancel := context.WithTimeout(parent, 3*time.Second)
		defer cancel()
		var lt, rt string
		if hasL && leftSpec.Raw != "" {
			if lv, err := compare.OpenVFS(ctx, leftSpec, opts); err == nil {
				if raw, rerr := lv.ReadAll(ctx, node.SidePath(true), 64*1024); rerr == nil {
					lt, _ = compare.DecodeTextWithEncoding(raw, "auto")
				}
				_ = lv.Close()
			}
		}
		if hasR && rightSpec.Raw != "" {
			if rv, err := compare.OpenVFS(ctx, rightSpec, opts); err == nil {
				if raw, rerr := rv.ReadAll(ctx, node.SidePath(false), 64*1024); rerr == nil {
					rt, _ = compare.DecodeTextWithEncoding(raw, "auto")
				}
				_ = rv.Close()
			}
		}
		var preview string
		if lt != "" && rt != "" {
			patch := compare.GenerateUnifiedPatch("L/"+rel, "R/"+rel, lt, rt, 1)
			if strings.TrimSpace(patch) == "" {
				preview = i18n.T("t_compare_st_same")
			} else {
				preview = patch
			}
		} else if lt != "" {
			preview = lt
		} else if rt != "" {
			preview = rt
		}
		if len(preview) > 1200 {
			preview = preview[:1200] + "\n..."
		}
		return preview
	}, func(preview string) {
		if t := m.findTabByID(tabID); t != nil && t.epoch == epoch && t.FolderActive == rel && t.FolderShowPreview {
			t.FolderPreview = preview
			m.contentRev.Bump()
		}
	})
}

func (m *Module) openSubCompareFromFolder(tab *compareTab, node *compare.FolderNode) {
	if tab == nil || node == nil || node.IsDir {
		return
	}
	joinSide := func(root, hostID, rel string) string {
		if hostID != "" {
			return strings.TrimRight(root, "/") + "/" + strings.TrimLeft(rel, "/")
		}
		return compare.JoinEndpoint(root, rel)
	}
	var lp, rp string
	if node.Left != nil && tab.LeftPath != "" {
		lp = joinSide(tab.LeftPath, tab.LeftHostID, node.Left.RelPath)
		if c := node.Left.Container; c != "" {
			lp = joinSide(tab.LeftPath, tab.LeftHostID, c) + "::/" + strings.TrimPrefix(node.Left.RelPath, c+"/")
		}
	}
	if node.Right != nil && tab.RightPath != "" {
		rp = joinSide(tab.RightPath, tab.RightHostID, node.Right.RelPath)
		if c := node.Right.Container; c != "" {
			rp = joinSide(tab.RightPath, tab.RightHostID, c) + "::/" + strings.TrimPrefix(node.Right.RelPath, c+"/")
		}
	}
	kind := compare.SessionAuto
	child := m.openNewTab(kind, lp, rp, "", "")
	if lp != "" {
		child.LeftHostID = tab.LeftHostID
	}
	if rp != "" {
		child.RightHostID = tab.RightHostID
	}
	m.runTabCompare(child)
}

func (m *Module) swapSides(tab *compareTab) {
	if tab == nil {
		return
	}
	if tab.SyncRunning {
		return
	}
	if tab.dirty() {
		m.guardReplace(tab, func() { m.swapSides(tab) })
		return
	}
	newL, newR := tab.RightPath, tab.LeftPath
	tab.setLeftPath(newL)
	tab.setRightPath(newR)
	tab.LeftHostID, tab.RightHostID = tab.RightHostID, tab.LeftHostID
	tab.TextRules.LeftEncoding, tab.TextRules.RightEncoding = tab.TextRules.RightEncoding, tab.TextRules.LeftEncoding
	tab.TableRules.LeftSheet, tab.TableRules.RightSheet = tab.TableRules.RightSheet, tab.TableRules.LeftSheet
	tab.LeftText, tab.RightText = tab.RightText, tab.LeftText
	tab.LeftBytes, tab.RightBytes = tab.RightBytes, tab.LeftBytes
	tab.LeftImgRaw, tab.RightImgRaw = tab.RightImgRaw, tab.LeftImgRaw
	tab.LeftImgFmt, tab.RightImgFmt = tab.RightImgFmt, tab.LeftImgFmt
	if tab.LeftPath != "" || tab.RightPath != "" {
		m.runTabCompare(tab)
	} else {
		switch tab.Kind {
		case compare.SessionText:
			tab.recomputeTextDiff()
		case compare.SessionPicture:
			tab.recomputePictureDiff()
		case compare.SessionHex:
			tab.HexResult = compare.CompareHex(tab.LeftBytes, tab.RightBytes, tab.HexRules)
		}
		m.contentRev.Bump()
	}
}

func (m *Module) recordRecentSession(tab *compareTab) {
	if tab == nil || (tab.LeftPath == "" && tab.RightPath == "") || m.isDemo() {
		return
	}
	st := m.ensureState()
	now := time.Now()
	entry := compare.SavedSession{
		ID:           fmt.Sprintf("recent_%d", now.UnixNano()),
		Name:         deriveTabTitle(tab),
		Kind:         tab.Kind,
		Left:         tab.LeftPath,
		Right:        tab.RightPath,
		Base:         tab.BasePath,
		Output:       tab.OutputPath,
		LeftHostID:   tab.LeftHostID,
		RightHostID:  tab.RightHostID,
		FolderRules:  tab.FolderCriteria,
		Filter:       tab.FilterConfig,
		Sync:         tab.SyncConfig,
		TextRules:    tab.TextRules,
		TableRules:   tab.TableRules,
		HexRules:     tab.HexRules,
		PictureRules: tab.PictureRules,
		LastOpenedAt: now,
		CreatedAt:    now,
	}
	var filtered []compare.SavedSession
	filtered = append(filtered, entry)
	for _, old := range st.Store.Recent {
		if old.Kind == entry.Kind && old.Left == entry.Left && old.Right == entry.Right && old.LeftHostID == entry.LeftHostID && old.RightHostID == entry.RightHostID {
			continue
		}
		filtered = append(filtered, old)
		if len(filtered) >= 24 {
			break
		}
	}
	filtered[0] = entry.SafeCopy()
	st.Store.Recent = filtered
	m.scheduleSaveStore()
}

func (m *Module) saveCurrentTabAsSession(name, folder string) {
	if m.storeErr != nil || m.isDemo() {
		m.notifyToast(i18n.T("t_compare_read_only"), "", "warning")
		return
	}
	tab := m.activeTab()
	if tab == nil {
		return
	}
	st := m.ensureState()
	now := time.Now()
	nm := strings.TrimSpace(name)
	if nm == "" {
		nm = deriveTabTitle(tab)
	}
	sess := compare.SavedSession{
		ID:           fmt.Sprintf("saved_%d", now.UnixNano()),
		Name:         nm,
		Folder:       strings.TrimSpace(folder),
		Kind:         tab.Kind,
		Left:         tab.LeftPath,
		Right:        tab.RightPath,
		Base:         tab.BasePath,
		Output:       tab.OutputPath,
		LeftHostID:   tab.LeftHostID,
		RightHostID:  tab.RightHostID,
		FolderRules:  tab.FolderCriteria,
		Filter:       tab.FilterConfig,
		Sync:         tab.SyncConfig,
		TextRules:    tab.TextRules,
		TableRules:   tab.TableRules,
		HexRules:     tab.HexRules,
		PictureRules: tab.PictureRules,
		CreatedAt:    now,
		LastOpenedAt: now,
	}
	st.Store.Saved = append([]compare.SavedSession{sess.SafeCopy()}, st.Store.Saved...)
	m.scheduleSaveStore()
	m.notifyToast(i18n.T("t_compare_session_saved"), nm, "success")
	m.shellRev.Bump()
}

func (m *Module) openSavedSession(s compare.SavedSession) {
	s = s.SafeCopy()
	tab := m.openNewTab(s.Kind, s.Left, s.Right, s.Base, s.Output)
	tab.Title = firstNonEmptyUI(s.Name, deriveTabTitle(tab))
	tab.LeftHostID = s.LeftHostID
	tab.RightHostID = s.RightHostID
	if s.FolderRules.TimestampToleranceS > 0 || s.FolderRules.CompareSize || s.FolderRules.CompareTimestamp {
		tab.FolderCriteria = s.FolderRules
	}
	tab.FilterConfig = s.Filter
	if s.Sync.Preset != "" {
		tab.SyncConfig = s.Sync
	}
	if s.TextRules.TabSize > 0 {
		tab.TextRules = s.TextRules
	}
	tab.TableRules = s.TableRules
	if s.HexRules.BytesPerLine > 0 {
		tab.HexRules = s.HexRules
	}
	if s.PictureRules.Mode != "" {
		tab.PictureRules = s.PictureRules
	}
	m.runTabCompare(tab)
}

func (m *Module) reportSnapshot() *compareTab {
	t := m.activeTab()
	if t == nil || t.Loading {
		return nil
	}
	if t.TextEditorMode {
		m.syncLiveEditorBack(t)
	}
	snap := *t
	snap.TextRules = t.TextRules.Clone()
	if t.MergeOutEdState != nil {
		snap.OutputText = bufferText(t.MergeOutEdState.Buffer)
		snap.MergeOutEdState = nil
	}
	if t.MergeResult != nil {
		copy := *t.MergeResult
		copy.Entries = t.MergeResult.CloneEntries()
		snap.MergeResult = &copy
	}
	return &snap
}

func (m *Module) refreshReport() {
	md := &m.ensureState().Modal
	t := m.reportSnapshot()
	format, only := md.ReportFormat, md.ReportOnlyDiffs
	md.ReportRevision++
	revision := md.ReportRevision
	md.ReportPreview = ""
	md.ReportLoading = false
	if t == nil {
		return
	}
	if m.isDemo() {
		md.ReportPreview = buildReport(t, format, only)
		return
	}
	md.ReportLoading = true
	uistore.RunKeyedLatest(&m.runner, "report", m.baseContext(), m.updateUI, func(ctx context.Context) string {
		if ctx.Err() != nil {
			return ""
		}
		return buildReport(t, format, only)
	}, func(data string) {
		if md.Kind == modalReport && md.ReportRevision == revision {
			md.ReportPreview = data
			md.ReportLoading = false
			md.ReportRevision++
			m.modalRev.Bump()
		}
	})
}
func buildReport(tab *compareTab, format compare.ReportFormat, onlyDiffs bool) string {
	if tab == nil {
		return ""
	}
	opts := compare.ReportOptions{
		Format:       format,
		Title:        tab.Title,
		OnlyDiffs:    onlyDiffs,
		ContextLines: max(0, tab.TextRules.ContextLines),
		LeftLabel:    compare.SafeLabel(tab.LeftPath),
		RightLabel:   compare.SafeLabel(tab.RightPath),
	}
	switch tab.Kind {
	case compare.SessionFolder, compare.SessionFolderSync:
		return compare.GenerateFolderReport(tab.FolderResult, opts)
	case compare.SessionFolderMerge:
		return compare.GenerateMergePlanReport(tab.MergeResult, opts)
	case compare.SessionPicture:
		return compare.GeneratePictureReport(tab.PictureResult, opts)
	case compare.SessionPatch:
		return compare.GeneratePatchReport(tab.PatchFiles, tab.LeftText, opts)
	case compare.SessionText:
		return compare.GenerateTextReport(tab.TextDiff, tab.LeftText, tab.RightText, opts)
	case compare.SessionTextMerge:
		if tab.TextMerge != nil {
			out := tab.OutputText

			if opts.Format == compare.ReportText && !opts.OnlyDiffs {
				return out
			}
			opts.LeftLabel = compare.SafeLabel(tab.BasePath)
			opts.RightLabel = compare.SafeLabel(tab.OutputPath)
			return compare.GenerateTextReport(compare.DiffText(tab.BaseText, out, tab.TextRules), tab.BaseText, out, opts)
		}
	case compare.SessionTable:
		return compare.GenerateTableReport(tab.TableResult, opts)
	case compare.SessionHex:
		return compare.GenerateHexReport(tab.HexResult, opts)
	case compare.SessionMP3, compare.SessionVersion, compare.SessionRegistry:
		return compare.GenerateStructuredReport(tab.StructuredResult, opts)
	}
	return ""
}

func (m *Module) notifyToast(title, desc, kind string) {
	if m.host != nil {
		m.host.Toast(host.ToastSpec{Title: title, Description: desc, Kind: kind})
	}
}

func (m *Module) updateUI(fn func()) {
	if fn == nil {
		return
	}
	if m.host != nil {
		m.host.UpdateUI(fn)
	} else {
		fn()
	}
}

func (m *Module) baseContext() context.Context {
	m.ctxMu.RLock()
	defer m.ctxMu.RUnlock()
	if m.baseCtx != nil {
		return m.baseCtx
	}
	return context.Background()
}

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func firstNonEmptyUI(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func sessionKindDisplayName(k compare.SessionKind) string {
	switch k {
	case compare.SessionFolder:
		return i18n.T("t_compare_kind_folder")
	case compare.SessionFolderMerge:
		return i18n.T("t_compare_kind_folder_merge")
	case compare.SessionFolderSync:
		return i18n.T("t_compare_kind_folder_sync")
	case compare.SessionText:
		return i18n.T("t_compare_kind_text")
	case compare.SessionTextMerge:
		return i18n.T("t_compare_kind_text_merge")
	case compare.SessionTable:
		return i18n.T("t_compare_kind_table")
	case compare.SessionHex:
		return i18n.T("t_compare_kind_hex")
	case compare.SessionPicture:
		return i18n.T("t_compare_kind_picture")
	case compare.SessionMP3:
		return i18n.T("t_compare_kind_mp3")
	case compare.SessionVersion:
		return i18n.T("t_compare_kind_version")
	case compare.SessionRegistry:
		return i18n.T("t_compare_kind_registry")
	case compare.SessionPatch:
		return i18n.T("t_compare_kind_patch")
	default:
		return i18n.T("t_nav_module_compare")
	}
}

func sessionKindIcon(k compare.SessionKind) *ui.SVG {
	switch k {
	case compare.SessionFolder:
		return uikit.IconFolder
	case compare.SessionFolderMerge:
		return uikit.IconMerge
	case compare.SessionFolderSync:
		return uikit.IconSwitch
	case compare.SessionText:
		return uikit.IconDiff
	case compare.SessionTextMerge:
		return uikit.IconMerge
	case compare.SessionTable:
		return uikit.IconTable
	case compare.SessionHex:
		return uikit.IconHex
	case compare.SessionPicture:
		return uikit.IconImage
	case compare.SessionMP3:
		return uikit.IconAudio
	case compare.SessionVersion:
		return uikit.IconPackage
	case compare.SessionRegistry:
		return uikit.IconRegistry
	case compare.SessionPatch:
		return uikit.IconCode
	default:
		return uikit.IconCompare
	}
}

// suppress unused sync/atomic import warnings if referenced by module.go
var _ = sync.Mutex{}
var _ = atomic.Int32{}
