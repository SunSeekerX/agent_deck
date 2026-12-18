package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	disklens "agent_deck/internal/modules/disk_lens"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type diskDeleteItem struct {
	NodeIdx    uint32
	Path       string
	Name       string
	SizeBytes  int64
	FileCount  uint32
	Attr       *disklens.Attribution
	IsBrowse   bool
	AutoPaired bool
	IsDir      bool
	Partner    string
	Identity   *disklens.DeleteTargetIdentity
}

type diskDeleteModalState struct {
	Open            bool
	ModalSeq        uint64
	Target          disklens.ScanTarget
	SourceTree      *disklens.ScanTree
	IsBrowse        bool
	Items           []diskDeleteItem
	TotalBytes      int64
	TotalFiles      uint64
	ProtectedSkip   int
	AutoPairedCount int
	Permanent       bool
	IsWSL           bool
	Busy            bool
	ErrMsg          string
	IdentitiesReady bool
	VerifySkipped   int
	cancelVerify    context.CancelFunc
}

type recycleMetaCacheEntry struct {
	info     *disklens.RecycleBinEntryInfo
	failedAt time.Time
}

const recycleMetaFailTTL = 5 * time.Second

type diskTreeRefreshQueue struct {
	cancel       context.CancelFunc
	inFlight     bool
	pendingPaths []string
	pendingToast bool
	pendingName  string
	retryCount   int
}

type diskPendingDeleteJob struct {
	Target        disklens.ScanTarget
	SourceTree    *disklens.ScanTree
	IsBrowse      bool
	Permanent     bool
	IsWSL         bool
	Items         []diskDeleteItem
	TotalBytes    int64
	TotalFilesEst uint64
}

type diskDeleteJobState struct {
	Active        bool
	Cancelling    bool
	JobSeq        uint64
	Cancel        context.CancelFunc
	Target        disklens.ScanTarget
	SourceTree    *disklens.ScanTree
	IsBrowse      bool
	Permanent     bool
	IsWSL         bool
	Items         []diskDeleteItem
	TotalBytes    int64
	TotalFilesEst uint64
	Progress      disklens.DeleteProgress
	StartedAt     time.Time
}

type diskNewFolderModalState struct {
	Open      bool
	Target    disklens.ScanTarget
	ParentDir string
	NameDraft string
	Busy      bool
	ErrMsg    string
}

type diskRenameModalState struct {
	Open       bool
	Target     disklens.ScanTarget
	SourceTree *disklens.ScanTree
	TargetPath string
	OldName    string
	NameDraft  string
	IsBrowse   bool
	NodeIdx    uint32
	Busy       bool
	ErrMsg     string
}

type diskTagModalState struct {
	Open    bool
	NodeIdx uint32
	Path    string
	OSKind  string // windows | wsl
	AppName string
	Role    disklens.FolderRole
	Safety  disklens.SafetyLevel
	Note    string
	ErrMsg  string
}

type diskRulesModalState struct {
	Open         bool
	FeedURLDraft string
	Syncing      bool
	StatusMsg    string
	ErrMsg       string
}

type diskVHDXModalState struct {
	Open    bool
	Summary *disklens.VHDXSummary
	Plan    disklens.VHDXCompactPlan
}

type diskWorkspaceState struct {
	TargetsLoaded    bool
	TargetsLoading   bool
	TargetsSeq       uint64
	Targets          []disklens.ScanTarget
	SelectedTargetID string
	ActiveTree       *disklens.ScanTree
	ScanGen          uint64
	AnalyzedTrees    map[string]*disklens.ScanTree

	// 未分析默认普通文件管理模式状态
	BrowseMode       bool
	BrowseTarget     disklens.ScanTarget
	BrowsePath       string
	BrowseEntries    []disklens.BrowseEntry
	BrowseLoading    bool
	BrowseErr        string
	BrowseSeq        uint64
	BrowseSortCol    disklens.SortColumn
	BrowseSortAsc    bool
	BrowseSelected   map[string]bool
	BrowseActivePath string
	BrowseAnchorPath string

	RuleMgr   *disklens.RuleManager
	LocalApps *disklens.LocalAppIndex
	IconCache *disklens.IconPNGCache

	iconMu       sync.RWMutex
	decodedIcons map[string]ui.ImageSource

	Scanning       bool
	ScanningTarget disklens.ScanTarget
	ScanSeq        uint64
	ScanCancel     context.CancelFunc
	Progress       disklens.ScanProgress
	ScanErr        string
	Busy           bool

	SubTab               int // 0=目录树, 1=大文件 Top 榜, 2=按软件归属, 3=疑似卸载残留, 4=重复大文件, 5=扩展名聚合, 6=空间增长 Diff
	DrillRoot            uint32
	Expanded             map[uint32]bool
	SelectedNode         uint32
	AnchorNode           uint32
	SelectedSet          map[uint32]bool
	SelectionSeq         uint64
	CrossDirTree         *disklens.ScanTree
	CrossDirRevision     uint64
	CrossDirSelectionSeq uint64
	CrossDirValue        bool
	SelectionCacheKey    diskSelectionCacheKey
	SelectionCache       diskSelectionSummary
	FlatRowsSeq          uint64
	SortCol              disklens.SortColumn
	SortAsc              bool
	SafetyFilter         disklens.SafetyFilter
	MinSize100MB         bool

	FlatRows         []disklens.FlatRow
	FlatDirty        bool
	FlatSearching    bool
	FlatSearchRunner uistore.LatestRunner
	flatSearchWG     sync.WaitGroup
	LastTree         *disklens.ScanTree
	LastTreeRev      uint64
	LastQuery        string
	LastLocale       string

	SidebarScroll  *ui.ScrollState
	BrowseScroll   *ui.ScrollState
	TreeScroll     *ui.ScrollState
	TopScroll      *ui.ScrollState
	AppScroll      *ui.ScrollState
	LeftoverScroll *ui.ScrollState

	lastTreeClickNode   uint32
	lastTreeClickAt     time.Time
	lastBrowseClickPath string
	lastBrowseClickAt   time.Time

	DeleteModal      diskDeleteModalState
	DeleteModalSeq   uint64
	DeleteJob        diskDeleteJobState
	DeleteQueue      []diskPendingDeleteJob
	DeletePathLock   map[string]bool
	deleteWG         sync.WaitGroup
	growthWG         sync.WaitGroup
	deleteMu         sync.Mutex
	retryCancels     map[uint64]context.CancelFunc
	retryCancelSeq   uint64
	RefreshBusyCount int
	treeRefreshes    map[*disklens.ScanTree]*diskTreeRefreshQueue
	TagModal         diskTagModalState
	RulesModal       diskRulesModalState
	VHDXModal        diskVHDXModalState
	NewFolderModal   diskNewFolderModalState
	RenameModal      diskRenameModalState

	recycleMetaCache   map[string]recycleMetaCacheEntry
	recycleMetaPending map[string]bool
	recycleMetaGen     uint64
	recycleMetaSeq     uint64
}

func (m *Module) initDiskWorkspace(rulesDir string) {
	m.diskWS = diskWorkspaceState{
		AnalyzedTrees:      make(map[string]*disklens.ScanTree, 8),
		BrowseSortCol:      disklens.SortByName,
		BrowseSortAsc:      true,
		BrowseSelected:     make(map[string]bool, 16),
		RuleMgr:            disklens.NewRuleManager(rulesDir),
		IconCache:          disklens.NewIconPNGCache(256),
		decodedIcons:       make(map[string]ui.ImageSource, 32),
		Expanded:           make(map[uint32]bool, 64),
		SelectedSet:        make(map[uint32]bool, 32),
		DeletePathLock:     make(map[string]bool, 16),
		treeRefreshes:      make(map[*disklens.ScanTree]*diskTreeRefreshQueue, 4),
		recycleMetaCache:   make(map[string]recycleMetaCacheEntry, 32),
		recycleMetaPending: make(map[string]bool, 16),
		SortCol:            disklens.SortByAlloc,
		SafetyFilter:       disklens.FilterSafetyAll,
		FlatDirty:          true,
		SidebarScroll:      ui.NewScrollState(),
		BrowseScroll:       ui.NewScrollState(),
		TreeScroll:         ui.NewScrollState(),
		TopScroll:          ui.NewScrollState(),
		AppScroll:          ui.NewScrollState(),
		LeftoverScroll:     ui.NewScrollState(),
	}
	m.analytics = diskAnalyticsState{
		DiskDupMinBytes: 1 << 20, // 默认 1 MB
	}
}

func (m *Module) setActiveDiskTreeLocked(tree *disklens.ScanTree) {
	if tree != nil && tree.ScanGen == 0 {
		tree.ScanGen = disklens.NextScanTreeGen()
	}
	if m.diskWS.ActiveTree != tree {
		m.diskWS.ScanGen++
		m.invalidateAnalyticsForTreeChangeLocked()
	} else if tree != nil && m.diskWS.ScanGen == 0 {
		m.diskWS.ScanGen++
	}
	m.diskWS.ActiveTree = tree
}

func (m *Module) hasDiskModalOpen() bool {
	return m.diskWS.DeleteModal.Open ||
		m.diskWS.TagModal.Open ||
		m.diskWS.RulesModal.Open ||
		m.diskWS.VHDXModal.Open ||
		m.diskWS.NewFolderModal.Open ||
		m.diskWS.RenameModal.Open
}

func (m *Module) closeDiskModalOnEscape() bool {
	if m.diskWS.DeleteModal.Open && !m.diskWS.DeleteModal.Busy {
		m.dismissDiskDeleteModal()
		return true
	}
	if m.diskWS.NewFolderModal.Open && !m.diskWS.NewFolderModal.Busy {
		m.diskWS.NewFolderModal.Open = false
		return true
	}
	if m.diskWS.RenameModal.Open && !m.diskWS.RenameModal.Busy {
		m.diskWS.RenameModal.Open = false
		return true
	}
	if m.diskWS.TagModal.Open {
		m.diskWS.TagModal.Open = false
		return true
	}
	if m.diskWS.RulesModal.Open && !m.diskWS.RulesModal.Syncing {
		m.diskWS.RulesModal.Open = false
		return true
	}
	if m.diskWS.VHDXModal.Open {
		m.diskWS.VHDXModal.Open = false
		return true
	}
	return false
}

func (m *Module) diskModuleBadge() string {
	if m.diskWS.Scanning || m.diskWS.DeleteJob.Active {
		return "..."
	}
	if m.diskWS.ActiveTree != nil && len(m.diskWS.ActiveTree.Leftovers) > 0 {
		return fmt.Sprintf("%d", len(m.diskWS.ActiveTree.Leftovers))
	}
	return ""
}

// ensureDiskTargetsLoaded 首次切入空间分析模块时按需探测本机磁盘与 WSL 发行版（零启动开销）。
func (m *Module) ensureDiskTargetsLoaded() {
	if m.diskWS.TargetsLoaded || m.isDemo() {
		return
	}
	m.RefreshTargets()
}

// RefreshTargets 后台异步枚举 Windows 盘符与 WSL 发行版列表（严禁阻塞主线程 UI），
// 并在首次进入时自动秒开默认盘符的文件管理视图。
func (m *Module) RefreshTargets() {
	if m.isDemo() {
		m.diskWS.Targets = buildDemoDiskTargets()
		m.diskWS.TargetsLoaded = true
		m.diskWS.TargetsLoading = false
		return
	}
	m.diskWS.TargetsLoaded = true
	m.diskWS.TargetsLoading = true
	m.diskWS.TargetsSeq++
	seq := m.diskWS.TargetsSeq
	includeWSL := m.config().IncludeWSL

	if !m.disableDesktop() {
		go disklens.PrewarmWindowsShellMenu()
	}
	if m.diskWS.LocalApps == nil {
		go func() {
			idx := disklens.BuildLocalAppIndex()
			m.updateUI(func() {
				if m.diskWS.LocalApps == nil {
					m.diskWS.LocalApps = idx
					if m.diskWS.BrowseMode && len(m.diskWS.BrowseEntries) > 0 {
						m.reattributeDiskBrowseEntriesLocked()
					}
				}
			})
		}()
	}

	go func() {
		discovered := disklens.DiscoverTargets(includeWSL)
		m.updateUI(func() {
			if m.diskWS.TargetsSeq != seq {
				return
			}
			m.diskWS.TargetsLoading = false
			var customTargets []disklens.ScanTarget
			for _, existing := range m.diskWS.Targets {
				if existing.Kind == disklens.TargetFolder {
					customTargets = append(customTargets, existing)
				}
			}
			for i := range discovered {
				if cached, ok := m.diskWS.AnalyzedTrees[discovered[i].ID]; ok && cached != nil {
					if discovered[i].TotalBytes == 0 && cached.Target.TotalBytes > 0 {
						discovered[i].TotalBytes = cached.Target.TotalBytes
						discovered[i].UsedBytes = cached.Target.UsedBytes
						discovered[i].FreeBytes = cached.Target.FreeBytes
					}
				}
			}
			targets := append(discovered, customTargets...)
			m.diskWS.Targets = targets

			if m.diskWS.SelectedTargetID == "" && len(targets) > 0 {
				m.selectDiskSidebarTarget(targets[0])
			} else if tgt, ok := m.selectedDiskTarget(); ok && m.diskWS.BrowseMode && m.diskWS.BrowsePath == "" {
				m.openDiskBrowseDir(tgt, tgt.Path)
			}
		})
	}()
}

// syncDiskTargetCapacityLocked 将最新探测/扫描/删除后获得的卷容量同步回左侧边栏、浏览目标与缓存树，避免显示过期剩余空间。
func (m *Module) syncDiskTargetCapacityLocked(updated disklens.ScanTarget) {
	if updated.ID == "" {
		return
	}
	applyCap := func(dst *disklens.ScanTarget) {
		if updated.TotalBytes > 0 {
			dst.TotalBytes = updated.TotalBytes
			dst.UsedBytes = updated.UsedBytes
			dst.FreeBytes = updated.FreeBytes
		}
		if updated.VHDXPath != "" {
			dst.VHDXPath = updated.VHDXPath
		}
		if updated.VHDXPath != "" || updated.VHDXPhysical > 0 {
			dst.VHDXPhysical = updated.VHDXPhysical
		}
	}
	updatedDriveRoot := ""
	if updated.Kind != disklens.TargetWSL && len(updated.Path) >= 2 && updated.Path[1] == ':' {
		updatedDriveRoot = strings.ToUpper(updated.Path[:2]) + `\`
	}
	for i := range m.diskWS.Targets {
		t := &m.diskWS.Targets[i]
		sameDrive := updatedDriveRoot != "" && t.Kind == disklens.TargetDrive && strings.EqualFold(t.Path, updatedDriveRoot)
		if t.ID == updated.ID || sameDrive ||
			(updated.Kind == disklens.TargetWSL && t.Kind == disklens.TargetWSL && strings.EqualFold(t.Distro, updated.Distro) && t.Path == "/") {
			applyCap(t)
		}
	}
	if m.diskWS.BrowseTarget.ID == updated.ID ||
		(updatedDriveRoot != "" && m.diskWS.BrowseTarget.Kind == disklens.TargetDrive && strings.EqualFold(m.diskWS.BrowseTarget.Path, updatedDriveRoot)) {
		applyCap(&m.diskWS.BrowseTarget)
	}
	for _, cached := range m.diskWS.AnalyzedTrees {
		if cached == nil {
			continue
		}
		cached.UpdateTargetCapacity(updated)
	}
}

// refreshDiskTargetCapacityAsync 后台异步刷新目标卷剩余/已用空间并同步至侧栏与顶部统计条。
func (m *Module) refreshDiskTargetCapacityAsync(target disklens.ScanTarget) {
	if m.isDemo() || target.ID == "" {
		return
	}
	go func() {
		refreshed := disklens.RefreshTargetCapacity(target)
		m.updateUI(func() {
			m.syncDiskTargetCapacityLocked(refreshed)
		})
	}()
}

func (m *Module) selectedDiskTarget() (disklens.ScanTarget, bool) {
	for _, t := range m.diskWS.Targets {
		if t.ID == m.diskWS.SelectedTargetID {
			return t, true
		}
	}
	if len(m.diskWS.Targets) > 0 {
		return m.diskWS.Targets[0], true
	}
	return disklens.ScanTarget{}, false
}

func (m *Module) selectDiskTarget(t disklens.ScanTarget, startScan bool) {
	m.diskWS.SelectedTargetID = t.ID
	if m.isDemo() {
		if !startScan {
			m.selectDiskSidebarTarget(t)
			return
		}
		tr := buildDemoDiskTree(t, m.diskWS.RuleMgr)
		if m.diskWS.AnalyzedTrees == nil {
			m.diskWS.AnalyzedTrees = make(map[string]*disklens.ScanTree, 8)
		}
		m.diskWS.AnalyzedTrees[t.ID] = tr
		m.setActiveDiskTreeLocked(tr)
		m.diskWS.BrowseMode = false
		m.diskWS.DrillRoot = 0
		m.clearDiskSelection()
		m.diskWS.Expanded = make(map[uint32]bool, 32)
		m.expandTopDiskChildrenLocked()
		m.diskWS.FlatDirty = true
		return
	}
	if startScan {
		if t.Kind == disklens.TargetDrive && t.SupportsMFT {
			m.startDiskScanInternal(t, true, !disklens.IsProcessElevated(), true)
			return
		}
		m.StartDiskScan(t, t.SupportsMFT && disklens.IsProcessElevated(), false)
		return
	}
	m.selectDiskSidebarTarget(t)
}

func (m *Module) startSelectedDiskScan() {
	if tgt, ok := m.selectedDiskTarget(); ok {
		if tgt.Kind == disklens.TargetDrive && tgt.SupportsMFT {
			m.startDiskScanInternal(tgt, true, !disklens.IsProcessElevated(), true)
			return
		}
		m.StartDiskScan(tgt, tgt.SupportsMFT && disklens.IsProcessElevated(), false)
	}
}

// StartDiskScan 在后台协程启动目标扫描，流式回写进度并在完成后自动执行四层软件归属识别。
func (m *Module) StartDiskScan(target disklens.ScanTarget, preferMFT, allowElevate bool) {
	m.startDiskScanInternal(target, preferMFT, allowElevate, false)
}

func (m *Module) startDiskScanInternal(target disklens.ScanTarget, preferMFT, allowElevate, fallbackOnUACCancel bool) {
	if m.isDemo() {
		m.selectDiskTarget(target, false)
		return
	}
	m.StopDiskScan()
	m.diskWS.ScanSeq++
	seq := m.diskWS.ScanSeq

	ctx, cancel := context.WithCancel(context.Background())
	m.diskWS.Scanning = true
	m.diskWS.ScanningTarget = target
	m.diskWS.ScanCancel = cancel
	m.diskWS.ScanErr = ""
	m.diskWS.SelectedTargetID = target.ID
	m.diskWS.Progress = disklens.ScanProgress{
		Stage:  target.Label,
		Engine: disklens.EngineWalk,
	}
	if target.Kind == disklens.TargetWSL {
		m.diskWS.Progress.Engine = disklens.EngineWSLHelper
	} else if preferMFT {
		m.diskWS.Progress.Engine = disklens.EngineMFT
	}
	m.headerRev.Bump()
	m.sidebarRev.Bump()
	uikit.BumpChrome()

	excludeMnt := m.config().DiskLens.ExcludeWSLMnt
	rm := m.diskWS.RuleMgr
	existingLocal := m.diskWS.LocalApps

	go func() {
		defer cancel()

		localAppsCh := make(chan *disklens.LocalAppIndex, 1)
		if target.Kind != disklens.TargetWSL && existingLocal == nil {
			go func() {
				localAppsCh <- disklens.BuildLocalAppIndex()
			}()
		} else {
			localAppsCh <- existingLocal
		}

		tree, err := disklens.Scan(ctx, target, disklens.ScanOptions{
			PreferMFT:     preferMFT,
			AllowElevate:  allowElevate,
			ExcludeWSLMnt: excludeMnt,
			OnProgress: func(p disklens.ScanProgress) {
				p.Stage = target.Label
				m.updateUI(func() {
					if m.diskWS.ScanSeq != seq {
						return
					}
					m.diskWS.Progress = p
				})
			},
		})
		if errors.Is(err, disklens.ErrUACCancelled) && fallbackOnUACCancel && ctx.Err() == nil {
			m.updateUI(func() {
				if m.diskWS.ScanSeq != seq {
					return
				}
				m.diskWS.Progress.Engine = disklens.EngineWalk
				m.toast(i18n.T("t_disk_title"), i18n.T("t_disk_toast_uac_cancelled"), "info")
			})
			tree, err = disklens.Scan(ctx, target, disklens.ScanOptions{
				PreferMFT:     false,
				AllowElevate:  false,
				ExcludeWSLMnt: excludeMnt,
				OnProgress: func(p disklens.ScanProgress) {
					p.Stage = target.Label
					m.updateUI(func() {
						if m.diskWS.ScanSeq != seq {
							return
						}
						m.diskWS.Progress = p
					})
				},
			})
		}
		localIdx := <-localAppsCh

		if err != nil {
			m.updateUI(func() {
				if m.diskWS.ScanSeq != seq {
					return
				}
				m.diskWS.Scanning = false
				m.diskWS.ScanCancel = nil
				if localIdx != nil {
					m.diskWS.LocalApps = localIdx
				}
				if errors.Is(err, context.Canceled) {
					return
				}
				if errors.Is(err, disklens.ErrUACCancelled) {
					m.toast(i18n.T("t_disk_title"), i18n.T("t_disk_toast_uac_cancelled"), "info")
					return
				}
				m.diskWS.ScanErr = err.Error()
				m.toast(i18n.T("t_disk_toast_scan_failed"), err.Error(), "error")
			})
			return
		}

		tree.Target = disklens.RefreshTargetCapacity(tree.Target)

		osKind := "windows"
		if target.Kind == disklens.TargetWSL {
			osKind = "wsl"
		}
		ae := disklens.CachedAttributionEngine(rm, localIdx, osKind)
		ae.ApplyToTree(tree)

		m.updateUI(func() {
			if m.diskWS.ScanSeq != seq {
				return
			}
			m.diskWS.Scanning = false
			m.diskWS.ScanCancel = nil
			if localIdx != nil {
				m.diskWS.LocalApps = localIdx
			}
			if m.diskWS.AnalyzedTrees == nil {
				m.diskWS.AnalyzedTrees = make(map[string]*disklens.ScanTree, 8)
			}
			m.diskWS.AnalyzedTrees[target.ID] = tree
			m.invalidateRecycleMetaCacheLocked()
			m.syncDiskTargetCapacityLocked(tree.Target)
			m.diskWS.SelectedTargetID = target.ID
			m.setActiveDiskTreeLocked(tree)
			m.diskWS.BrowseMode = false
			m.diskWS.DrillRoot = 0
			m.clearDiskSelection()
			m.diskWS.Expanded = make(map[uint32]bool, 64)
			m.expandTopDiskChildrenLocked()
			m.diskWS.FlatDirty = true
			m.analyticsRev.Bump()
			m.toast(
				i18n.T("t_disk_title"),
				i18n.Tf("t_disk_toast_scan_done", i18n.Args{
					"size": disklens.FormatBytes(tree.Nodes[0].AllocSize),
					"ms":   tree.ElapsedMs,
				}),
				"success",
			)
		})
	}()
}

// StopDiskScan 取消正在进行中的扫描任务并递增代次，屏蔽旧扫描的迟到回调。
func (m *Module) StopDiskScan() {
	m.diskWS.ScanSeq++
	if m.diskWS.ScanCancel != nil {
		m.diskWS.ScanCancel()
		m.diskWS.ScanCancel = nil
	}
	m.diskWS.Scanning = false
	m.headerRev.Bump()
	uikit.BumpChrome()
}

// PickFolderAndScan 唤起原生系统目录选择器并立即分析所选目录。
func (m *Module) PickFolderAndScan() {
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), i18n.T("t_disk_pick_folder_demo"), "info")
		return
	}
	if m.disableDesktop() {
		return
	}
	parent := m.window()
	title := i18n.T("t_disk_pick_folder_title")
	go func() {
		dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    parent,
			Title:     title,
			Directory: true,
		})
		if err != nil || len(dirs) == 0 {
			return
		}
		target := disklens.TargetForFolder(dirs[0])
		m.updateUI(func() {
			found := false
			for i := range m.diskWS.Targets {
				if m.diskWS.Targets[i].ID == target.ID {
					m.diskWS.Targets[i] = target
					found = true
					break
				}
			}
			if !found {
				m.diskWS.Targets = append(m.diskWS.Targets, target)
			}
			m.StartDiskScan(target, false, false)
		})
	}()
}

func (m *Module) expandTopDiskChildrenLocked() {
	t := m.diskWS.ActiveTree
	if t == nil || len(t.Nodes) == 0 {
		return
	}
	children := t.ChildrenOf(0, disklens.SortByAlloc, false)
	for i := 0; i < len(children) && i < 2; i++ {
		ch := children[i]
		if !t.Nodes[ch].IsDir() {
			continue
		}
		m.diskWS.Expanded[ch] = true
		sub := t.ChildrenOf(ch, disklens.SortByAlloc, false)
		if len(sub) == 1 && t.Nodes[sub[0]].IsDir() {
			m.diskWS.Expanded[sub[0]] = true
		}
	}
}

type diskFlatSearchResult struct {
	rows      []disklens.FlatRow
	cancelled bool
}

func (m *Module) stopDiskFlatSearchLocked() {
	m.diskWS.FlatSearchRunner.Cancel()
	m.diskWS.flatSearchWG.Wait()
	m.diskWS.FlatSearching = false
}

// stopDiskTreeReadersForLocked 仅取消关联到 targetTree 的后台只读任务并同步清理其计算中状态（targetTree==nil 表示全部取消），
// 绝不误杀用户已切往的其他无关磁盘统计任务，避免永久滞留 Loading 态。
func (m *Module) stopDiskTreeReadersForLocked(targetTree *disklens.ScanTree) {
	if targetTree == nil || m.diskWS.ActiveTree == targetTree {
		m.stopDiskFlatSearchLocked()
	}
	st := m.ensureAnalytics()
	if targetTree == nil || st.DiskExtTree == targetTree {
		st.DiskExtRunner.Cancel()
		st.DiskExtComputing = false
		st.DiskExtTree = nil
	}
	if targetTree == nil || st.DiskDupTree == targetTree {
		st.DiskDupRunner.Cancel()
		st.DiskDupScanning = false
		st.DiskDupTree = nil
	}
	if targetTree == nil || st.DiskGrowthTree == targetTree {
		st.DiskGrowthRunner.Cancel()
		st.DiskGrowthLoading = false
		st.DiskGrowthTree = nil
	}
}

func (m *Module) stopDiskTreeReadersLocked() {
	m.stopDiskTreeReadersForLocked(nil)
}

func (m *Module) cancelDiskRetryDeletes() {
	m.diskWS.deleteMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(m.diskWS.retryCancels))
	for _, fn := range m.diskWS.retryCancels {
		if fn != nil {
			cancels = append(cancels, fn)
		}
	}
	clear(m.diskWS.retryCancels)
	m.diskWS.deleteMu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

type diskSelectionPathSnapshot struct {
	paths      []string
	activePath string
	anchorPath string
}

func (m *Module) snapshotDiskTreeSelectionLocked(t *disklens.ScanTree) diskSelectionPathSnapshot {
	var snap diskSelectionPathSnapshot
	if m.diskWS.ActiveTree != t || t == nil {
		return snap
	}
	if len(m.diskWS.SelectedSet) > 0 {
		snap.paths = make([]string, 0, len(m.diskWS.SelectedSet))
		for idx := range m.diskWS.SelectedSet {
			if idx > 0 && int(idx) < len(t.Nodes) && !t.Nodes[idx].IsDeleted() {
				snap.paths = append(snap.paths, t.FullPath(idx))
			}
		}
	}
	if m.diskWS.SelectedNode > 0 && int(m.diskWS.SelectedNode) < len(t.Nodes) && !t.Nodes[m.diskWS.SelectedNode].IsDeleted() {
		snap.activePath = t.FullPath(m.diskWS.SelectedNode)
	}
	if m.diskWS.AnchorNode > 0 && int(m.diskWS.AnchorNode) < len(t.Nodes) && !t.Nodes[m.diskWS.AnchorNode].IsDeleted() {
		snap.anchorPath = t.FullPath(m.diskWS.AnchorNode)
	}
	return snap
}

func (m *Module) restoreDiskTreeSelectionLocked(t *disklens.ScanTree, snap diskSelectionPathSnapshot) {
	if m.diskWS.ActiveTree != t || t == nil {
		return
	}
	newSet := make(map[uint32]bool, len(snap.paths))
	if len(snap.paths) > 0 {
		for _, idx := range t.FindExactNodesByPaths(snap.paths) {
			if idx > 0 && int(idx) < len(t.Nodes) && !t.Nodes[idx].IsDeleted() {
				newSet[idx] = true
			}
		}
	}
	var newActive uint32
	if snap.activePath != "" {
		if idx, ok := t.FindExactNodeByPath(snap.activePath); ok && idx > 0 {
			newActive = idx
			newSet[idx] = true
		}
	}
	if newActive == 0 {
		for idx := range newSet {
			newActive = idx
			break
		}
	}
	var newAnchor uint32
	if snap.anchorPath != "" {
		if idx, ok := t.FindExactNodeByPath(snap.anchorPath); ok && idx > 0 {
			newAnchor = idx
		}
	}
	if newAnchor == 0 {
		newAnchor = newActive
	}
	m.diskWS.SelectedSet = newSet
	m.diskWS.SelectedNode = newActive
	m.diskWS.AnchorNode = newAnchor
	m.diskWS.SelectionSeq++
}

func (m *Module) invalidateRecycleMetaCacheLocked() {
	m.diskWS.recycleMetaGen++
	if len(m.diskWS.recycleMetaCache) > 0 {
		clear(m.diskWS.recycleMetaCache)
	}
	if len(m.diskWS.recycleMetaPending) > 0 {
		clear(m.diskWS.recycleMetaPending)
	}
}

func (m *Module) ensureValidDrillRootLocked(t *disklens.ScanTree) {
	if m.diskWS.ActiveTree != t || t == nil || len(t.Nodes) == 0 {
		return
	}
	orig := m.diskWS.DrillRoot
	if int(m.diskWS.DrillRoot) >= len(t.Nodes) {
		m.diskWS.DrillRoot = 0
	}
	for m.diskWS.DrillRoot > 0 && t.Nodes[m.diskWS.DrillRoot].IsDeleted() {
		parent := t.Nodes[m.diskWS.DrillRoot].Parent
		if parent == m.diskWS.DrillRoot || int(parent) >= len(t.Nodes) {
			m.diskWS.DrillRoot = 0
			break
		}
		m.diskWS.DrillRoot = parent
	}
	if m.diskWS.DrillRoot != orig {
		if m.diskWS.TreeScroll != nil {
			m.diskWS.TreeScroll.ScrollTo(0, 0)
		}
		m.diskWS.FlatDirty = true
	}
}

func (m *Module) pruneDeletedDiskTreeSelectionLocked(t *disklens.ScanTree) {
	if m.diskWS.ActiveTree != t || t == nil {
		return
	}
	changed := false
	for idx := range m.diskWS.SelectedSet {
		if int(idx) >= len(t.Nodes) || t.Nodes[idx].IsDeleted() {
			delete(m.diskWS.SelectedSet, idx)
			changed = true
		}
	}
	if m.diskWS.SelectedNode > 0 && (int(m.diskWS.SelectedNode) >= len(t.Nodes) || t.Nodes[m.diskWS.SelectedNode].IsDeleted()) {
		m.diskWS.SelectedNode = 0
		for idx := range m.diskWS.SelectedSet {
			m.diskWS.SelectedNode = idx
			break
		}
		changed = true
	}
	if m.diskWS.AnchorNode > 0 && (int(m.diskWS.AnchorNode) >= len(t.Nodes) || t.Nodes[m.diskWS.AnchorNode].IsDeleted()) {
		m.diskWS.AnchorNode = m.diskWS.SelectedNode
		changed = true
	}
	if changed {
		m.diskWS.SelectionSeq++
	}
}

// pruneDeletedDiskBrowseSelectionLocked 使用 O(M + N*depth) 哈希集合与祖先回溯清理浏览模式已删选中项，
// 避免原 O(N*M) 嵌套遍历在 4,000+ 文件批量删除完成时阻塞 UI 线程。
func (m *Module) pruneDeletedDiskBrowseSelectionLocked(target disklens.ScanTarget, deletedPaths []string) {
	if len(deletedPaths) == 0 || !diskTargetSameScope(m.diskWS.BrowseTarget, target) {
		return
	}
	if len(m.diskWS.BrowseSelected) == 0 && m.diskWS.BrowseActivePath == "" && m.diskWS.BrowseAnchorPath == "" {
		return
	}
	delExact := make(map[string]struct{}, len(deletedPaths))
	for _, dp := range deletedPaths {
		if dp == "" {
			continue
		}
		norm := disklens.NormalizeBrowsePath(target, dp)
		if norm == "" {
			continue
		}
		delExact[diskDeletePathLockKey(target, norm)] = struct{}{}
	}
	isRemoved := func(candidate string) bool {
		if candidate == "" {
			return false
		}
		norm := disklens.NormalizeBrowsePath(target, candidate)
		if norm == "" {
			return false
		}
		if _, hit := delExact[diskDeletePathLockKey(target, norm)]; hit {
			return true
		}
		// 仅向上回溯父目录链（深度通常 <= 20），绝不线性遍历全部 deletedPaths
		cur := norm
		for {
			parent, ok := disklens.ParentDirPath(target, cur)
			if !ok || parent == "" || parent == cur {
				break
			}
			if _, hit := delExact[diskDeletePathLockKey(target, parent)]; hit {
				return true
			}
			cur = parent
		}
		return false
	}
	for p := range m.diskWS.BrowseSelected {
		if isRemoved(p) {
			delete(m.diskWS.BrowseSelected, p)
		}
	}
	if isRemoved(m.diskWS.BrowseActivePath) {
		m.diskWS.BrowseActivePath = ""
		for p := range m.diskWS.BrowseSelected {
			m.diskWS.BrowseActivePath = p
			break
		}
	}
	if isRemoved(m.diskWS.BrowseAnchorPath) {
		m.diskWS.BrowseAnchorPath = m.diskWS.BrowseActivePath
	}
}

func sameTargetPath(target disklens.ScanTarget, a, b string) bool {
	na := disklens.NormalizeBrowsePath(target, a)
	nb := disklens.NormalizeBrowsePath(target, b)
	if target.Kind == disklens.TargetWSL {
		return na == nb
	}
	return disklens.WindowsDeletePath(na) == disklens.WindowsDeletePath(nb)
}

func browseDirAffectedByPaths(target disklens.ScanTarget, browsePath string, paths []string) bool {
	if browsePath == "" || len(paths) == 0 {
		return false
	}
	for _, p := range paths {
		if p == "" {
			continue
		}
		if disklens.ContainsDeletePath(target, p, browsePath) {
			return true
		}
		if parent, ok := disklens.ParentDirPath(target, p); ok && sameTargetPath(target, parent, browsePath) {
			return true
		}
	}
	return false
}

func (m *Module) ensureDiskFlatRows() []disklens.FlatRow {
	curQ := m.activeQuery()
	loc := m.effectiveLocale()
	t := m.diskWS.ActiveTree
	var rev uint64
	if t != nil {
		rev = t.Revision
	}
	if m.diskWS.FlatDirty || m.diskWS.LastTree != t || m.diskWS.LastTreeRev != rev || m.diskWS.LastQuery != curQ || m.diskWS.LastLocale != loc {
		treeChanged := m.diskWS.LastTree != t || m.diskWS.LastTreeRev != rev
		m.diskWS.LastTree = t
		m.diskWS.LastTreeRev = rev
		m.diskWS.LastQuery = curQ
		m.diskWS.LastLocale = loc
		if treeChanged {
			m.diskWS.FlatRows = nil
		}
		m.rebuildDiskFlatRowsLocked()
	}
	return m.diskWS.FlatRows
}

func (m *Module) rebuildDiskFlatRowsLocked() {
	m.diskWS.FlatDirty = false
	t := m.diskWS.ActiveTree
	if t == nil || len(t.Nodes) == 0 {
		m.diskWS.FlatSearchRunner.Cancel()
		m.diskWS.FlatSearching = false
		m.diskWS.LastTree = t
		m.diskWS.LastTreeRev = 0
		m.diskWS.FlatRows = nil
		m.diskWS.FlatRowsSeq++
		return
	}
	m.diskWS.LastTree = t
	m.diskWS.LastTreeRev = t.Revision
	var minBytes int64
	if m.diskWS.MinSize100MB {
		minBytes = 100 << 20
	}
	query := m.diskWS.LastQuery
	safety := m.diskWS.SafetyFilter
	hasFilter := strings.TrimSpace(query) != "" || safety != disklens.FilterSafetyAll || minBytes > 0
	if !hasFilter {
		m.diskWS.FlatSearchRunner.Cancel()
		m.diskWS.FlatSearching = false
		m.diskWS.FlatRows = t.FlattenVisible(
			m.diskWS.DrillRoot,
			m.diskWS.Expanded,
			"",
			disklens.FilterSafetyAll,
			0,
			m.diskWS.SortCol,
			m.diskWS.SortAsc,
			m.diskWS.LastLocale,
			30000,
		)
		m.diskWS.FlatRowsSeq++
		return
	}

	drillRoot := m.diskWS.DrillRoot
	sortCol := m.diskWS.SortCol
	sortAsc := m.diskWS.SortAsc
	loc := m.diskWS.LastLocale
	rev := t.Revision

	m.diskWS.FlatSearching = true
	m.diskWS.flatSearchWG.Add(1)
	uistore.RunLatest(
		&m.diskWS.FlatSearchRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) diskFlatSearchResult {
			defer m.diskWS.flatSearchWG.Done()
			rows := t.FlattenVisibleContext(ctx, drillRoot, nil, query, safety, minBytes, sortCol, sortAsc, loc, 30000)
			if ctx.Err() != nil {
				return diskFlatSearchResult{cancelled: true}
			}
			return diskFlatSearchResult{rows: rows}
		},
		func(res diskFlatSearchResult) {
			m.diskWS.FlatSearching = false
			if res.cancelled {
				return
			}
			if m.diskWS.ActiveTree != t || t.Revision != rev {
				return
			}
			m.diskWS.FlatRows = res.rows
			m.diskWS.FlatRowsSeq++
		},
	)
}

func (m *Module) toggleDiskSort(col disklens.SortColumn) {
	if m.diskWS.SortCol == col {
		m.diskWS.SortAsc = !m.diskWS.SortAsc
	} else {
		m.diskWS.SortCol = col
		m.diskWS.SortAsc = col == disklens.SortByName
	}
	m.diskWS.FlatDirty = true
}

func (m *Module) toggleDiskNodeExpand(idx uint32) {
	if m.diskWS.Expanded == nil {
		m.diskWS.Expanded = make(map[uint32]bool, 64)
	}
	if m.diskWS.Expanded[idx] {
		delete(m.diskWS.Expanded, idx)
	} else {
		m.diskWS.Expanded[idx] = true
	}
	m.diskWS.FlatDirty = true
}

func (m *Module) drillIntoDiskNode(idx uint32) {
	t := m.diskWS.ActiveTree
	if t == nil || int(idx) >= len(t.Nodes) || !t.Nodes[idx].IsDir() {
		return
	}
	m.diskWS.DrillRoot = idx
	m.diskWS.lastTreeClickNode = 0
	m.diskWS.lastTreeClickAt = time.Time{}
	if m.diskWS.TreeScroll != nil {
		m.diskWS.TreeScroll.ScrollTo(0, 0)
	}
	m.clearDiskSelection()
	m.diskWS.FlatDirty = true
}

func (m *Module) drillUpDiskNode() {
	t := m.diskWS.ActiveTree
	if t == nil || m.diskWS.DrillRoot == 0 || int(m.diskWS.DrillRoot) >= len(t.Nodes) {
		return
	}
	m.diskWS.DrillRoot = t.Nodes[m.diskWS.DrillRoot].Parent
	m.diskWS.lastTreeClickNode = 0
	m.diskWS.lastTreeClickAt = time.Time{}
	if m.diskWS.TreeScroll != nil {
		m.diskWS.TreeScroll.ScrollTo(0, 0)
	}
	m.clearDiskSelection()
	m.diskWS.FlatDirty = true
}

func (m *Module) ensureDiskSelectedSet() {
	if m.diskWS.SelectedSet == nil {
		m.diskWS.SelectedSet = make(map[uint32]bool, 32)
	}
}

func (m *Module) clearDiskSelection() {
	m.diskWS.SelectionCache = diskSelectionSummary{}
	m.diskWS.SelectionCacheKey = diskSelectionCacheKey{}
	m.diskWS.SelectionSeq++
	m.diskWS.SelectedNode = 0
	m.diskWS.AnchorNode = 0
	if len(m.diskWS.SelectedSet) > 0 {
		m.diskWS.SelectedSet = make(map[uint32]bool, 16)
	}
}

func (m *Module) isDiskNodeSelected(idx uint32) bool {
	if idx == 0 {
		return false
	}
	if m.diskWS.SelectedSet[idx] {
		return true
	}
	return len(m.diskWS.SelectedSet) == 0 && m.diskWS.SelectedNode == idx
}

func (m *Module) diskSelectedCount() int {
	if len(m.diskWS.SelectedSet) > 0 {
		return len(m.diskWS.SelectedSet)
	}
	if m.diskWS.SelectedNode > 0 {
		return 1
	}
	return 0
}

func (m *Module) selectSingleDiskNode(idx uint32) {
	m.diskWS.SelectionSeq++
	m.ensureDiskSelectedSet()
	m.diskWS.SelectedSet = map[uint32]bool{idx: true}
	m.diskWS.SelectedNode = idx
	m.diskWS.AnchorNode = idx
}

func (m *Module) toggleDiskNodeSelection(idx uint32) {
	m.diskWS.SelectionSeq++
	m.ensureDiskSelectedSet()
	if len(m.diskWS.SelectedSet) == 0 && m.diskWS.SelectedNode > 0 {
		m.diskWS.SelectedSet[m.diskWS.SelectedNode] = true
	}
	if m.diskWS.SelectedSet[idx] {
		delete(m.diskWS.SelectedSet, idx)
		if m.diskWS.SelectedNode == idx {
			m.diskWS.SelectedNode = 0
			for k := range m.diskWS.SelectedSet {
				m.diskWS.SelectedNode = k
				break
			}
		}
	} else {
		m.diskWS.SelectedSet[idx] = true
		m.diskWS.SelectedNode = idx
		m.diskWS.AnchorNode = idx
	}
}

// selectDiskRowWithModifiers 处理 Windows 资源管理器/WizTree 风格的点击选择：普通单选、Ctrl 切换多选、Shift 连续区间多选。
func (m *Module) selectDiskRowWithModifiers(idx uint32, mods ui.Modifiers, visibleOrder []uint32) {
	if mods&(ui.Ctrl|ui.Cmd) != 0 {
		m.toggleDiskNodeSelection(idx)
		return
	}
	if mods&ui.Shift != 0 && m.diskWS.AnchorNode > 0 && len(visibleOrder) > 0 {
		startPos, endPos := -1, -1
		for i, id := range visibleOrder {
			if id == m.diskWS.AnchorNode {
				startPos = i
			}
			if id == idx {
				endPos = i
			}
		}
		if startPos >= 0 && endPos >= 0 {
			m.diskWS.SelectionSeq++
			if startPos > endPos {
				startPos, endPos = endPos, startPos
			}
			m.ensureDiskSelectedSet()
			m.diskWS.SelectedSet = make(map[uint32]bool, endPos-startPos+1)
			for i := startPos; i <= endPos; i++ {
				m.diskWS.SelectedSet[visibleOrder[i]] = true
			}
			m.diskWS.SelectedNode = idx
			return
		}
	}
	m.selectSingleDiskNode(idx)
}

// ensureDiskNodeSelectedForContextMenu 右键命中某行时：若该行已在多选集内保留整组多选，否则单选该行。
func (m *Module) ensureDiskNodeSelectedForContextMenu(idx uint32) {
	if !m.isDiskNodeSelected(idx) {
		m.selectSingleDiskNode(idx)
	}
}

func (m *Module) diskVisibleOrderIDs(tree *disklens.ScanTree) []uint32 {
	if tree == nil {
		return nil
	}
	switch m.diskWS.SubTab {
	case 0:
		rows := m.ensureDiskFlatRows()
		ids := make([]uint32, len(rows))
		for i, r := range rows {
			ids[i] = r.NodeIdx
		}
		return ids
	case 1:
		items := m.filteredTopFiles(tree)
		ids := make([]uint32, len(items))
		for i, it := range items {
			ids[i] = it.NodeIdx
		}
		return ids
	case 3:
		ids := make([]uint32, len(tree.Leftovers))
		for i, lo := range tree.Leftovers {
			ids[i] = lo.NodeIdx
		}
		return ids
	default:
		return nil
	}
}

func (m *Module) isAllVisibleDiskSelected(visibleOrder []uint32) bool {
	if len(visibleOrder) == 0 {
		return false
	}
	if len(m.diskWS.SelectedSet) < len(visibleOrder) {
		if !(len(visibleOrder) == 1 && len(m.diskWS.SelectedSet) == 0 && m.diskWS.SelectedNode == visibleOrder[0]) {
			return false
		}
	}
	for _, id := range visibleOrder {
		if !m.isDiskNodeSelected(id) {
			return false
		}
	}
	return true
}

func (m *Module) toggleDiskSelectAllVisible(visibleOrder []uint32) {
	m.diskWS.SelectionSeq++
	if len(visibleOrder) == 0 {
		return
	}
	if m.isAllVisibleDiskSelected(visibleOrder) {
		m.clearDiskSelection()
		return
	}
	m.diskWS.SelectedSet = make(map[uint32]bool, len(visibleOrder))
	for _, id := range visibleOrder {
		m.diskWS.SelectedSet[id] = true
	}
	m.diskWS.SelectedNode = visibleOrder[0]
	m.diskWS.AnchorNode = visibleOrder[0]
}

type diskSelectionSummary struct {
	All            []uint32
	Deletable      []uint32
	TotalBytes     int64
	DeletableBytes int64
	ProtectedCount int
}

type diskSelectionCacheKey struct {
	tree                      *disklens.ScanTree
	revision, selection, rows uint64
	primary                   uint32
	count, tab                int
	query, locale             string
}

// diskEffectiveSelection 对当前选中集合做祖先去重（同时选中父子目录时不重复计体积、不重复删），并拆分可删项与受保护系统项。
func (m *Module) diskEffectiveSelection(tree *disklens.ScanTree) diskSelectionSummary {
	var sum diskSelectionSummary
	if tree == nil || len(tree.Nodes) == 0 {
		return sum
	}
	if m.diskWS.SubTab == 0 {
		m.ensureDiskFlatRows()
	}
	key := diskSelectionCacheKey{
		tree:      tree,
		revision:  tree.Revision,
		selection: m.diskWS.SelectionSeq,
		rows:      m.diskWS.FlatRowsSeq,
		primary:   m.diskWS.SelectedNode,
		count:     len(m.diskWS.SelectedSet),
		tab:       m.diskWS.SubTab,
		query:     m.activeQuery(),
		locale:    m.effectiveLocale(),
	}
	if key == m.diskWS.SelectionCacheKey {
		return m.diskWS.SelectionCache
	}
	defer func() { m.diskWS.SelectionCacheKey, m.diskWS.SelectionCache = key, sum }()
	rawSet := m.diskWS.SelectedSet
	if len(rawSet) == 0 && m.diskWS.SelectedNode > 0 {
		rawSet = map[uint32]bool{m.diskWS.SelectedNode: true}
	}
	if len(rawSet) == 0 {
		return sum
	}

	ordered := make([]uint32, 0, len(rawSet))
	seen := make(map[uint32]bool, len(rawSet))
	for _, id := range m.diskVisibleOrderIDs(tree) {
		if rawSet[id] && !seen[id] {
			seen[id] = true
			ordered = append(ordered, id)
		}
	}
	for id := range rawSet {
		if !seen[id] {
			seen[id] = true
			ordered = append(ordered, id)
		}
	}

	for _, id := range ordered {
		if id == 0 || int(id) >= len(tree.Nodes) || tree.Nodes[id].IsDeleted() {
			continue
		}
		hasSelectedAncestor := false
		cur := tree.Nodes[id].Parent
		for guard := 0; cur != 0 && guard < len(tree.Nodes); guard++ {
			if rawSet[cur] {
				hasSelectedAncestor = true
				break
			}
			p := tree.Nodes[cur].Parent
			if p == cur {
				break
			}
			cur = p
		}
		if hasSelectedAncestor {
			continue
		}
		nd := tree.Nodes[id]
		sz := nd.AllocSize
		sum.All = append(sum.All, id)
		sum.TotalBytes += sz
		if _, _, err := disklens.CheckDeleteSafety(tree, id); err == nil {
			sum.Deletable = append(sum.Deletable, id)
			sum.DeletableBytes += sz
		} else {
			sum.ProtectedCount++
		}
	}
	return sum
}

func (m *Module) copySelectedDiskPaths() {
	t := m.diskWS.ActiveTree
	if t == nil {
		return
	}
	sum := m.diskEffectiveSelection(t)
	if len(sum.All) == 0 {
		return
	}
	paths := make([]string, 0, len(sum.All))
	for _, id := range sum.All {
		paths = append(paths, t.FullPath(id))
	}
	label := i18n.T("t_disk_action_copy_path")
	if len(paths) > 1 {
		label = i18n.T("t_disk_multi_btn_copy_paths")
	}
	m.copyText(label, strings.Join(paths, "\n"))
}

// LocateNodeInTree 从大文件榜/按软件归属/残留/重复文件/增长 Diff 一键跳回目录树并展开全部祖先直达该节点。
func (m *Module) LocateNodeInTree(idx uint32) {
	t := m.diskWS.ActiveTree
	if t == nil || idx == 0 || int(idx) >= len(t.Nodes) {
		return
	}
	m.diskWS.SubTab = 0
	m.diskWS.DrillRoot = 0
	m.diskWS.SafetyFilter = disklens.FilterSafetyAll
	m.diskWS.MinSize100MB = false
	m.clearActiveQuery()
	if m.diskWS.Expanded == nil {
		m.diskWS.Expanded = make(map[uint32]bool, 64)
	}
	cur := t.Nodes[idx].Parent
	for guard := 0; cur != 0 && guard < len(t.Nodes); guard++ {
		m.diskWS.Expanded[cur] = true
		p := t.Nodes[cur].Parent
		if p == cur {
			break
		}
		cur = p
	}
	m.selectSingleDiskNode(idx)
	m.diskWS.FlatDirty = true
}

// OpenDeleteModal 打开单条目录/文件的删除确认弹窗。
func (m *Module) OpenDeleteModal(idx uint32, permanent bool) {
	m.OpenDeleteBatchModal([]uint32{idx}, permanent)
}

// OpenDeleteSelectedModal 针对当前选中项（单选或批量多选）打开带防呆校验的删除确认弹窗。
func (m *Module) OpenDeleteSelectedModal(permanent bool) {
	t := m.diskWS.ActiveTree
	if t == nil {
		return
	}
	sum := m.diskEffectiveSelection(t)
	if len(sum.All) == 0 {
		return
	}
	m.OpenDeleteBatchModal(sum.All, permanent)
}

// OpenDeleteBatchModal 对一组节点执行祖先去重与系统禁区检查后打开单条或批量删除确认弹窗。
func (m *Module) OpenDeleteBatchModal(indices []uint32, permanent bool) {
	m.openDiskDeleteFromTree(m.diskWS.ActiveTree, indices, permanent)
}

func (m *Module) openDiskDeleteFromTree(t *disklens.ScanTree, indices []uint32, permanent bool) {
	if t == nil || len(indices) == 0 {
		return
	}
	isWSL := t.Target.Kind == disklens.TargetWSL
	if isWSL {
		permanent = true
	}

	items := make([]diskDeleteItem, 0, len(indices))
	var totalBytes int64
	var totalFiles uint64
	protectedSkip := 0
	autoPairedCount := 0
	seen := make(map[uint32]bool, len(indices))

	addNode := func(idx uint32, autoPaired bool) bool {
		if idx == 0 || int(idx) >= len(t.Nodes) || t.Nodes[idx].IsDeleted() || seen[idx] {
			return false
		}
		seen[idx] = true
		fullPath, _, err := disklens.CheckDeleteSafety(t, idx)
		if err != nil || fullPath == "" {
			protectedSkip++
			return false
		}
		nd := t.Nodes[idx]
		sz := nd.AllocSize
		fc := nd.FileCount
		if !nd.IsDir() && fc == 0 {
			fc = 1
		}
		items = append(items, diskDeleteItem{
			NodeIdx:    idx,
			IsDir:      nd.IsDir(),
			Path:       fullPath,
			Name:       t.NodeName(idx),
			SizeBytes:  sz,
			FileCount:  fc,
			Attr:       t.NodeAttr(idx),
			AutoPaired: autoPaired,
		})
		if autoPaired {
			autoPairedCount++
		}
		totalBytes += sz
		totalFiles += uint64(fc)
		return true
	}

	for _, idx := range indices {
		addNode(idx, false)
	}

	if !isWSL {
		var paths []string
		for _, it := range items {
			if comp, ok := disklens.RecycleBinCompanionPath(it.Path); ok {
				paths = append(paths, comp)
			}
		}
		for _, id := range t.FindExactNodesByPaths(paths) {
			addNode(id, true)
		}
	}

	if len(items) == 0 {
		m.toast(i18n.T("t_disk_del_failed"), i18n.T("t_disk_protected_hint"), "warning")
		return
	}

	m.dismissDiskDeleteModal()
	m.diskWS.DeleteModalSeq++
	modalSeq := m.diskWS.DeleteModalSeq
	m.diskWS.DeleteModal = diskDeleteModalState{
		Open:            true,
		ModalSeq:        modalSeq,
		Target:          t.Target,
		SourceTree:      t,
		IsBrowse:        false,
		Items:           items,
		TotalBytes:      totalBytes,
		TotalFiles:      totalFiles,
		ProtectedSkip:   protectedSkip,
		AutoPairedCount: autoPairedCount,
		Permanent:       permanent,
		IsWSL:           isWSL,
	}
	m.prepareDeleteModalIdentitiesLocked(modalSeq)
}

// diskDeletePathLockKey 保留 Windows 文件路径精确大小写（仅规范化盘符大写），兼容开启大小写敏感的 NTFS 目录（A.txt 与 a.txt 互不误合并）。
func diskDeletePathLockKey(target disklens.ScanTarget, p string) string {
	if target.Kind == disklens.TargetWSL {
		return "wsl:" + strings.ToLower(target.Distro) + ":" + p
	}
	return "win:" + disklens.WindowsDeletePath(p)
}

func (m *Module) confirmDiskDeleteAsync() {
	dm := m.diskWS.DeleteModal
	if !dm.Open || dm.Busy || !dm.IdentitiesReady || len(dm.Items) == 0 || m.shuttingDown.Load() {
		return
	}
	srcTree := dm.SourceTree
	if !dm.IsBrowse && srcTree == nil {
		return
	}
	if m.isDemo() {
		delPaths := make([]string, 0, len(dm.Items))
		delSet := make(map[string]bool, len(dm.Items))
		for _, it := range dm.Items {
			delSet[it.Path] = true
			delPaths = append(delPaths, it.Path)
		}
		if dm.IsBrowse {
			kept := m.diskWS.BrowseEntries[:0]
			for _, e := range m.diskWS.BrowseEntries {
				if !delSet[e.FullPath] {
					kept = append(kept, e)
				}
			}
			m.diskWS.BrowseEntries = kept
			m.pruneDeletedDiskBrowseSelectionLocked(dm.Target, delPaths)
			m.syncAnalyzedCacheAfterDeleteLocked(dm.Target, delPaths)
		} else {
			m.stopDiskTreeReadersForLocked(srcTree)
			markDeletedDiskTreePaths(srcTree, delPaths)
			m.ensureValidDrillRootLocked(srcTree)
			m.pruneDeletedDiskTreeSelectionLocked(srcTree)
			if m.diskWS.ActiveTree == srcTree {
				m.invalidateAnalyticsForTreeChangeLocked()
				m.diskWS.FlatDirty = true
			}
			m.syncAnalyzedCacheAfterDeleteExceptLocked(dm.Target, delPaths, srcTree)
		}
		m.diskWS.DeleteModal.Open = false
		m.modalRev.Bump()
		m.contentRev.Bump()
		m.headerRev.Bump()
		m.sidebarRev.Bump()
		uikit.BumpChrome()
		if !dm.Permanent {
			if len(dm.Items) == 1 {
				m.toast(i18n.T("t_disk_title"), i18n.T("t_disk_recycle_success"), "success")
			} else {
				m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_recycle_batch_done", i18n.Args{"ok": len(dm.Items)}), "success")
			}
		} else if len(dm.Items) == 1 {
			m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_del_success", i18n.Args{"size": disklens.FormatBytes(dm.TotalBytes)}), "success")
		} else {
			m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_del_batch_done", i18n.Args{
				"ok":   len(dm.Items),
				"size": disklens.FormatBytes(dm.TotalBytes),
			}), "success")
		}
		return
	}

	m.dismissDiskDeleteModal()
	m.modalRev.Bump()
	filtered := m.reserveDeleteItems(dm.Target, dm.Items)
	if len(filtered) == 0 {
		m.toast(i18n.T("t_disk_title"), i18n.T("t_disk_del_bg_already_active"), "info")
		return
	}
	var estBytes int64
	var estFiles uint64
	for _, it := range filtered {
		estBytes += it.SizeBytes
		estFiles += uint64(it.FileCount)
	}
	job := diskPendingDeleteJob{
		Target:        dm.Target,
		SourceTree:    srcTree,
		IsBrowse:      dm.IsBrowse,
		Permanent:     dm.Permanent,
		IsWSL:         dm.IsWSL,
		Items:         filtered,
		TotalBytes:    estBytes,
		TotalFilesEst: estFiles,
	}

	if m.diskWS.DeleteJob.Active {
		m.diskWS.DeleteQueue = append(m.diskWS.DeleteQueue, job)
		m.headerRev.Bump()
		uikit.BumpChrome()
		m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_del_bg_enqueued", i18n.Args{
			"pos": len(m.diskWS.DeleteQueue),
		}), "info")
		return
	}
	m.startDiskDeleteJobLocked(job)
}

func (m *Module) startDiskDeleteJobLocked(job diskPendingDeleteJob) {
	m.diskWS.DeleteJob.JobSeq++
	seq := m.diskWS.DeleteJob.JobSeq
	ctx, cancel := context.WithCancel(context.Background())

	firstPath := ""
	if len(job.Items) > 0 {
		firstPath = job.Items[0].Path
	}
	m.diskWS.DeleteJob = diskDeleteJobState{
		Active:        true,
		Cancelling:    false,
		JobSeq:        seq,
		Cancel:        cancel,
		Target:        job.Target,
		SourceTree:    job.SourceTree,
		IsBrowse:      job.IsBrowse,
		Permanent:     job.Permanent,
		IsWSL:         job.IsWSL,
		Items:         job.Items,
		TotalBytes:    job.TotalBytes,
		TotalFilesEst: job.TotalFilesEst,
		Progress: disklens.DeleteProgress{
			ItemsTotal:  len(job.Items),
			CurrentPath: firstPath,
			Permanent:   job.Permanent,
		},
		StartedAt: time.Now(),
	}
	m.headerRev.Bump()
	m.sidebarRev.Bump()
	uikit.BumpChrome()

	target := job.Target
	srcTree := job.SourceTree
	permanent := job.Permanent
	items := job.Items
	versions := m.deleteTreeVersions()
	m.diskWS.deleteMu.Lock()
	if m.shuttingDown.Load() {
		m.diskWS.deleteMu.Unlock()
		cancel()
		return
	}
	m.diskWS.deleteWG.Add(1)
	m.diskWS.deleteMu.Unlock()
	go func() {
		defer m.diskWS.deleteWG.Done()
		defer cancel()

		paths := make([]string, len(items))
		expectedIDs := make([]*disklens.DeleteTargetIdentity, len(items))
		for i, it := range items {
			paths[i] = it.Path
			expectedIDs[i] = it.Identity
		}
		var lastProg disklens.DeleteProgress
		results := disklens.DeleteTargetsBatchDetailed(ctx, target, paths, permanent, disklens.DeleteOptions{
			ExpectedIdentities: expectedIDs,
			RequireIdentity:    true,
			OnProgress: func(p disklens.DeleteProgress) {
				lastProg = p
				if m.shuttingDown.Load() {
					return
				}
				m.runOnUI(func() {
					if m.diskWS.DeleteJob.JobSeq != seq || !m.diskWS.DeleteJob.Active {
						return
					}
					m.diskWS.DeleteJob.Progress = p
					m.headerRev.Bump()
				})
			},
		})

		if m.shuttingDown.Load() {
			return
		}

		var (
			succeeded        []diskDeleteItem
			partialRefresh   []diskDeleteItem
			engineFreedBytes int64
			failCount        int
			cancelCount      int
			firstErr         error
			firstFail        diskDeleteItem
		)
		for i, it := range items {
			r := results[i]
			if permanent && r.FreedBytes > 0 {
				engineFreedBytes += r.FreedBytes
			}
			if r.Err == nil || r.Removed {
				succeeded = append(succeeded, it)
				continue
			}
			if errors.Is(r.Err, context.Canceled) || errors.Is(r.Err, context.DeadlineExceeded) {
				cancelCount++
				if r.Started && (r.DeletedFiles > 0 || r.DeletedDirs > 0 || target.Kind == disklens.TargetWSL) {
					partialRefresh = append(partialRefresh, it)
				}
				continue
			}
			failCount++
			if firstErr == nil {
				firstErr = r.Err
				firstFail = it
			}
			if r.Started && (r.DeletedFiles > 0 || r.DeletedDirs > 0 || (target.Kind == disklens.TargetWSL && !errors.Is(r.Err, disklens.ErrTargetIdentityMismatch))) {
				partialRefresh = append(partialRefresh, it)
			}
		}

		m.updateUI(func() {
			m.releaseDeleteItems(target, items)
			if m.shuttingDown.Load() || m.diskWS.DeleteJob.JobSeq != seq {
				return
			}

			// 若全部目标已真实删除完成，即使完成回调抵达前用户刚点取消也不得误报“已取消删除” (#20)
			allSucceeded := len(succeeded) == len(items) && failCount == 0 && cancelCount == 0
			wasCancelled := !allSucceeded && (cancelCount > 0 || (m.diskWS.DeleteJob.JobSeq == seq && m.diskWS.DeleteJob.Cancelling))
			if m.diskWS.DeleteJob.JobSeq == seq {
				m.diskWS.DeleteJob = diskDeleteJobState{JobSeq: seq, Progress: lastProg}
			}

			m.applyDeleteChanges(target, srcTree, versions, succeeded, partialRefresh)
			// CancelDiskDelete() 已清空取消前排队的旧任务；此刻队列中若仍有任务，必为取消期间用户新提交的任务，必须立即接续，绝不滞留隐藏队列。
			if len(m.diskWS.DeleteQueue) > 0 && !m.shuttingDown.Load() {
				next := m.diskWS.DeleteQueue[0]
				m.diskWS.DeleteQueue[0] = diskPendingDeleteJob{}
				m.diskWS.DeleteQueue = m.diskWS.DeleteQueue[1:]
				m.startDiskDeleteJobLocked(next)
			}

			reportedFreed := engineFreedBytes
			if wasCancelled && failCount == 0 {
				if !permanent {
					if len(succeeded) > 0 {
						m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_recycle_cancelled_partial", i18n.Args{
							"done": len(succeeded),
						}), "info")
					} else {
						m.toast(i18n.T("t_disk_title"), i18n.T("t_disk_del_cancelled"), "info")
					}
					return
				}
				if lastProg.FilesDeleted > 0 || reportedFreed > 0 || len(succeeded) > 0 {
					filesDone := lastProg.FilesDeleted
					if filesDone == 0 {
						filesDone = uint64(len(succeeded))
					}
					m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_del_cancelled_partial", i18n.Args{
						"files": disklens.FormatCount(filesDone),
						"size":  disklens.FormatBytes(reportedFreed),
					}), "info")
				} else {
					m.toast(i18n.T("t_disk_title"), i18n.T("t_disk_del_cancelled"), "info")
				}
				return
			}

			if failCount == 0 {
				if !permanent {
					if len(succeeded) == 1 {
						m.toast(i18n.T("t_disk_title"), i18n.T("t_disk_recycle_success"), "success")
					} else {
						m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_recycle_batch_done", i18n.Args{
							"ok": len(succeeded),
						}), "success")
					}
					return
				}
				if len(succeeded) == 1 {
					m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_del_success", i18n.Args{"size": disklens.FormatBytes(reportedFreed)}), "success")
				} else {
					m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_del_batch_done", i18n.Args{
						"ok":   len(succeeded),
						"size": disklens.FormatBytes(reportedFreed),
					}), "success")
				}
				return
			}

			errDesc := firstErr.Error()
			if errors.Is(firstErr, disklens.ErrTargetIdentityMismatch) {
				name := firstFail.Name
				if name == "" {
					name = firstFail.Path
				}
				errDesc = i18n.Tf("t_disk_del_identity_changed", i18n.Args{"name": name})
			}
			if len(succeeded) > 0 {
				if !permanent {
					m.toast(i18n.T("t_disk_del_failed"), i18n.Tf("t_disk_recycle_batch_partial", i18n.Args{
						"ok":   len(succeeded),
						"fail": failCount,
						"err":  errDesc,
					}), "warning")
				} else {
					m.toast(i18n.T("t_disk_del_failed"), i18n.Tf("t_disk_del_batch_partial", i18n.Args{
						"ok":   len(succeeded),
						"size": disklens.FormatBytes(reportedFreed),
						"fail": failCount,
						"err":  errDesc,
					}), "warning")
				}
			} else {
				m.toast(i18n.T("t_disk_del_failed"), errDesc, "error")
			}

			if target.Kind != disklens.TargetWSL && firstFail.Path != "" && !errors.Is(firstErr, disklens.ErrTargetIdentityMismatch) {
				retryItems := deleteRetryGroup(firstFail, items)
				if len(retryItems) == 0 {
					return
				}
				label := i18n.T("t_disk_action_recycle")
				if permanent {
					label = i18n.T("t_disk_action_delete_perm")
				}
				retryVersions := m.deleteTreeVersions()
				m.openFileLock(host.FileLockSpec{
					Path: retryItems[0].Path, Operation: "delete", RetryLabel: label,
					RetryAction: func() error { return m.retryDiskDelete(target, srcTree, retryVersions, retryItems, permanent) },
				})
			}
		})
	}()
}

// syncPartialDeleteLocked 同步目录部分删除后的浏览视图、源树、全部同作用域缓存树以及独立的子目录分析树缓存 (#8, #9, #13, #14)。
func (m *Module) syncPartialDeleteLocked(target disklens.ScanTarget, srcTree *disklens.ScanTree, partialPaths []string) {
	if len(partialPaths) == 0 {
		return
	}
	if m.diskWS.BrowseMode && diskTargetSameScope(m.diskWS.BrowseTarget, target) && browseDirAffectedByPaths(target, m.diskWS.BrowsePath, partialPaths) {
		m.openDiskBrowseDirInternal(m.diskWS.BrowseTarget, m.diskWS.BrowsePath, true, true)
	}
	seenTrees := make(map[*disklens.ScanTree]bool, 4)
	dispatchForTree := func(tree *disklens.ScanTree) {
		if tree == nil || seenTrees[tree] || !diskTargetSameScope(tree.Target, target) {
			return
		}
		seenTrees[tree] = true
		var treePaths []string
		// 若该缓存树是某个部分失败父目录的子目录独立分析树（如 D:\project\nested 位于 D:\project 内），
		// 必须以子树的 RootPrefix 执行核验与重扫，若已彻底消失则直接失效整棵子树缓存 (#13)。
		for _, pp := range partialPaths {
			if disklens.ContainsDeletePath(target, pp, tree.RootPrefix) {
				treePaths = append(treePaths, tree.RootPrefix)
				continue
			}
			if disklens.ContainsDeletePath(target, tree.RootPrefix, pp) {
				treePaths = append(treePaths, pp)
			}
		}
		m.refreshDiskTreePathsBatchAsync(tree, treePaths)
	}
	dispatchForTree(srcTree)
	for _, cached := range m.diskWS.AnalyzedTrees {
		dispatchForTree(cached)
	}
	m.refreshDiskTargetCapacityAsync(target)
}

// CancelDiskDelete 取消当前后台删除任务并清空尚未开始的排队删除任务。
func (m *Module) CancelDiskDelete() {
	m.cancelDiskRetryDeletes()
	if !m.diskWS.DeleteJob.Active && len(m.diskWS.DeleteQueue) == 0 {
		return
	}
	for _, qj := range m.diskWS.DeleteQueue {
		m.releaseDeleteItems(qj.Target, qj.Items)
	}
	m.diskWS.DeleteQueue = nil
	if m.diskWS.DeleteJob.Active {
		m.diskWS.DeleteJob.Cancelling = true
		if m.diskWS.DeleteJob.Cancel != nil {
			m.diskWS.DeleteJob.Cancel()
		}
	}
	m.headerRev.Bump()
	uikit.BumpChrome()
}

func diskTargetSameScope(a, b disklens.ScanTarget) bool {
	if a.Kind == disklens.TargetWSL || b.Kind == disklens.TargetWSL {
		return a.Kind == disklens.TargetWSL && b.Kind == disklens.TargetWSL && strings.EqualFold(a.Distro, b.Distro)
	}
	va, vb := filepath.VolumeName(a.Path), filepath.VolumeName(b.Path)
	return va == "" || vb == "" || strings.EqualFold(va, vb)
}

func (m *Module) syncAnalyzedCacheAfterDeleteLocked(target disklens.ScanTarget, deletedPaths []string) {
	m.syncAnalyzedCacheAfterDeleteExceptLocked(target, deletedPaths, nil)
}

func (m *Module) syncAnalyzedCacheAfterDeleteExceptLocked(target disklens.ScanTarget, deletedPaths []string, skip *disklens.ScanTree) {
	if len(deletedPaths) == 0 {
		return
	}
	// 无论 AnalyzedTrees 是否为空，均必须执行 invalidateDeletedDiskRoots，确保浏览模式下进入待删目录后自动退回存活父目录 (#15)
	m.invalidateDeletedDiskRoots(target, deletedPaths)
	if len(m.diskWS.AnalyzedTrees) == 0 {
		return
	}
	for _, cached := range m.diskWS.AnalyzedTrees {
		if cached == nil || cached == skip || !diskTargetSameScope(cached.Target, target) {
			continue
		}
		deletedIdx := cached.FindExactNodesByPaths(deletedPaths)
		if len(deletedIdx) > 0 {
			m.stopDiskTreeReadersForLocked(cached)
			cached.MarkDeletedBatch(deletedIdx)
			m.ensureValidDrillRootLocked(cached)
			m.pruneDeletedDiskTreeSelectionLocked(cached)
			if m.diskWS.ActiveTree == cached {
				m.invalidateAnalyticsForTreeChangeLocked()
				m.diskWS.FlatDirty = true
			}
		}
	}
}

func (m *Module) syncAnalyzedCacheAfterRenameLocked(target disklens.ScanTarget, oldPath, newName string) {
	if oldPath == "" || newName == "" || len(m.diskWS.AnalyzedTrees) == 0 {
		return
	}
	m.stopDiskFlatSearchLocked()
	m.relocateRenamedDiskRoots(target, oldPath, newName)
	for _, cached := range m.diskWS.AnalyzedTrees {
		if cached == nil || !diskTargetSameScope(cached.Target, target) {
			continue
		}
		if idx, ok := cached.FindNodeByPath(oldPath); ok && idx > 0 {
			if cached.RenameNode(idx, newName) {
				m.reattributeDiskTreeLocked(cached)
				if m.diskWS.ActiveTree == cached {
					m.diskWS.FlatDirty = true
				}
			}
		}
	}
}

func (m *Module) syncAnalyzedCacheAfterNewFolderLocked(target disklens.ScanTarget, parentDir, folderName string) {
	if parentDir == "" || folderName == "" || len(m.diskWS.AnalyzedTrees) == 0 {
		return
	}
	m.stopDiskFlatSearchLocked()
	now := time.Now().Unix()
	for _, cached := range m.diskWS.AnalyzedTrees {
		if cached == nil || !diskTargetSameScope(cached.Target, target) {
			continue
		}
		if parentIdx, ok := cached.FindNodeByPath(parentDir); ok {
			if _, added := cached.AddDirChild(parentIdx, folderName, now); added {
				m.reattributeDiskTreeLocked(cached)
				if m.diskWS.ActiveTree == cached {
					m.diskWS.FlatDirty = true
				}
			}
		}
	}
}

func (m *Module) reattributeDiskTreeLocked(t *disklens.ScanTree) {
	if t == nil || m.diskWS.RuleMgr == nil {
		return
	}
	m.stopDiskFlatSearchLocked()
	osKind := "windows"
	if t.Target.Kind == disklens.TargetWSL {
		osKind = "wsl"
	}
	ae := disklens.CachedAttributionEngine(m.diskWS.RuleMgr, m.diskWS.LocalApps, osKind)
	ae.ApplyToTree(t)
}

// RefreshSubfolderAsync 对当前活动树中的单个目录执行局部刷新并无痛替换子树。
func (m *Module) RefreshSubfolderAsync(idx uint32) {
	m.refreshDiskTreeNodeAsync(m.diskWS.ActiveTree, idx, true)
}

func (m *Module) refreshDiskTreeNodeAsync(t *disklens.ScanTree, idx uint32, showToast bool) {
	if t == nil || int(idx) >= len(t.Nodes) || !t.Nodes[idx].IsDir() || m.isDemo() {
		return
	}
	fullPath := t.FullPath(idx)
	name := t.NodeName(idx)
	if idx == 0 {
		name = t.Target.Label
	}
	m.enqueueDiskTreeRefreshLocked(t, []string{fullPath}, showToast, name)
}

// refreshDiskTreePathsBatchAsync 将一批局部受影响路径投入该树的串行局部刷新调度器。
func (m *Module) refreshDiskTreePathsBatchAsync(t *disklens.ScanTree, rawPaths []string) {
	if t == nil || len(rawPaths) == 0 || m.isDemo() {
		return
	}
	m.enqueueDiskTreeRefreshLocked(t, rawPaths, false, "")
}

// enqueueDiskTreeRefreshLocked 为每棵扫描树维护严格串行的局部刷新队列：
// 1) 同树同时至多一个在途刷新，彻底消除并发刷新互撞 Revision 引发的重复扫盘风暴 (#9)；
// 2) 回写前严格核验 t.Revision == startRev，若在途扫描期间发生了删除/重命名等变更则丢弃过期快照并按最新状态重试，绝不把已删文件复活写回扫描树 (#12)；
// 3) 兼容目录子树、独立子目录缓存根消失失效 (#13) 及 ReplaceSubtree 后的存活选择按路径重映射 (#16)。
func (m *Module) enqueueDiskTreeRefreshLocked(t *disklens.ScanTree, rawPaths []string, showToast bool, toastName string) {
	if m.shuttingDown.Load() {
		return
	}
	if t == nil || len(rawPaths) == 0 || m.isDemo() {
		return
	}
	if m.diskWS.treeRefreshes == nil {
		m.diskWS.treeRefreshes = make(map[*disklens.ScanTree]*diskTreeRefreshQueue, 4)
	}
	q := m.diskWS.treeRefreshes[t]
	if q == nil {
		q = &diskTreeRefreshQueue{}
		m.diskWS.treeRefreshes[t] = q
	}
	existing := make(map[string]bool, len(q.pendingPaths))
	for _, p := range q.pendingPaths {
		existing[diskDeletePathLockKey(t.Target, p)] = true
	}
	for _, p := range rawPaths {
		if p == "" {
			continue
		}
		lk := diskDeletePathLockKey(t.Target, p)
		if !existing[lk] {
			existing[lk] = true
			q.pendingPaths = append(q.pendingPaths, p)
		}
	}
	if showToast {
		q.pendingToast = true
		if toastName != "" {
			q.pendingName = toastName
		}
	}
	if !q.inFlight && len(q.pendingPaths) == 0 {
		delete(m.diskWS.treeRefreshes, t)
		return
	}
	if q.inFlight {
		return
	}
	m.launchNextDiskTreeRefreshLocked(t, q)
}

func (m *Module) launchNextDiskTreeRefreshLocked(t *disklens.ScanTree, q *diskTreeRefreshQueue) {
	if t == nil || q == nil || q.inFlight || len(q.pendingPaths) == 0 || m.shuttingDown.Load() {
		return
	}
	target := t.Target
	batchRaw := q.pendingPaths
	q.pendingPaths = nil
	showToast := q.pendingToast
	toastName := q.pendingName
	q.pendingToast = false
	q.pendingName = ""

	var validPaths, fileProbePaths []string
	for _, idx := range t.FindExactNodesByPaths(batchRaw) {
		p := t.FullPath(idx)
		if p == "" {
			continue
		}
		if t.Nodes[idx].IsDir() {
			validPaths = append(validPaths, p)
		} else {
			fileProbePaths = append(fileProbePaths, p)
		}
	}
	if len(validPaths) == 0 && len(fileProbePaths) == 0 {
		delete(m.diskWS.treeRefreshes, t)
		return
	}

	q.inFlight = true
	ctx, cancel := context.WithCancel(context.Background())
	q.cancel = cancel
	m.diskWS.deleteWG.Add(1)
	excludeMnt := m.config().DiskLens.ExcludeWSLMnt
	rm := m.diskWS.RuleMgr
	localIdx := m.diskWS.LocalApps
	knownLinks := t.KnownHardlinks()
	scanGen, startRev, rootPath := t.ScanGen, t.Revision, t.RootPrefix
	m.diskWS.RefreshBusyCount++
	m.diskWS.Busy = true

	type batchSubRes struct {
		path    string
		sub     *disklens.ScanTree
		missing bool
		err     error
	}

	go func() {
		defer cancel()
		defer m.diskWS.deleteWG.Done()
		results := make([]batchSubRes, 0, len(validPaths)+len(fileProbePaths))
		for _, p := range validPaths {
			if m.shuttingDown.Load() {
				return
			}
			if target.Kind != disklens.TargetWSL {
				if _, stErr := os.Lstat(p); os.IsNotExist(stErr) {
					results = append(results, batchSubRes{path: p, missing: true})
					continue
				}
			}
			sub, err := disklens.ScanSubfolderWithOptions(ctx, target, p, disklens.ScanOptions{
				ExcludeWSLMnt:  excludeMnt,
				KnownHardlinks: knownLinks,
			})
			if err != nil && target.Kind == disklens.TargetWSL {
				fileProbePaths = append(fileProbePaths, p)
			}
			results = append(results, batchSubRes{path: p, sub: sub, err: err, missing: os.IsNotExist(err)})
		}
		if len(fileProbePaths) > 0 && !m.shuttingDown.Load() {
			missing := disklens.ProbeMissingPathsContext(ctx, target, fileProbePaths)
			for p := range missing {
				results = append(results, batchSubRes{path: p, missing: true})
			}
		}
		if m.shuttingDown.Load() {
			return
		}
		m.updateUI(func() {
			if m.shuttingDown.Load() {
				return
			}
			if m.diskWS.RefreshBusyCount > 0 {
				m.diskWS.RefreshBusyCount--
			}
			m.diskWS.Busy = m.diskWS.RefreshBusyCount > 0
			q.inFlight = false
			q.cancel = nil
			defer func() {
				if !q.inFlight && len(q.pendingPaths) == 0 && m.diskWS.treeRefreshes[t] == q {
					delete(m.diskWS.treeRefreshes, t)
				}
			}()

			if t.ScanGen != scanGen || t.RootPrefix != rootPath || (m.diskWS.AnalyzedTrees[t.Target.ID] != t && m.diskWS.ActiveTree != t) {
				delete(m.diskWS.treeRefreshes, t)
				return
			}

			// 过期快照防护 (#12)：扫描期间树发生了删除/重命名等变更（t.Revision != startRev），
			// 绝不将旧扫描结果写回覆盖新状态，而是丢弃旧结果并有限重试一次以反映磁盘最新真相。
			if t.Revision != startRev {
				if q.retryCount < 3 {
					q.retryCount++
					retryPaths := append(append([]string(nil), validPaths...), fileProbePaths...)
					m.enqueueDiskTreeRefreshLocked(t, retryPaths, showToast, toastName)
					return
				}
				q.retryCount = 0
				if len(q.pendingPaths) > 0 {
					m.launchNextDiskTreeRefreshLocked(t, q)
				}
				return
			}
			q.retryCount = 0

			// 检查是否整棵独立分析树根目录已在磁盘上消失 (#13)
			for _, res := range results {
				if res.missing && sameTargetPath(target, res.path, t.RootPrefix) {
					m.invalidateRecycleMetaCacheLocked()
					m.invalidateDeletedDiskRoots(target, []string{t.RootPrefix})
					delete(m.diskWS.treeRefreshes, t)
					return
				}
			}

			var firstScanErr error
			drillPath := ""
			if m.diskWS.ActiveTree == t && int(m.diskWS.DrillRoot) < len(t.Nodes) {
				drillPath = t.FullPath(m.diskWS.DrillRoot)
			}
			selSnap := m.snapshotDiskTreeSelectionLocked(t)

			mutated := false
			replacedRoot := false
			var gonePaths []string
			for _, res := range results {
				if res.missing {
					gonePaths = append(gonePaths, res.path)
					continue
				}
				if res.err != nil {
					if firstScanErr == nil {
						firstScanErr = res.err
					}
					continue
				}
				if res.sub == nil {
					continue
				}
				curIdx, exists := t.FindExactNodeByPath(res.path)
				if !exists {
					continue
				}
				if curIdx == 0 {
					replacedRoot = true
				}
				if !mutated {
					m.stopDiskTreeReadersForLocked(t)
				}
				t.ReplaceSubtree(curIdx, res.sub)
				mutated = true
			}
			if len(gonePaths) > 0 {
				if !mutated {
					m.stopDiskTreeReadersForLocked(t)
				}
				if len(markDeletedDiskTreePaths(t, gonePaths)) > 0 {
					mutated = true
				}
			}
			if mutated {
				m.invalidateRecycleMetaCacheLocked()
				osKind := "windows"
				if target.Kind == disklens.TargetWSL {
					osKind = "wsl"
				}
				ae := disklens.CachedAttributionEngine(rm, localIdx, osKind)
				ae.ApplyToTree(t)
				if m.diskWS.ActiveTree == t {
					m.invalidateAnalyticsForTreeChangeLocked()
					if replacedRoot {
						m.diskWS.Expanded = make(map[uint32]bool)
					}
					m.restoreDiskDrillPath(t, drillPath)
					m.restoreDiskTreeSelectionLocked(t, selSnap)
					m.diskWS.FlatDirty = true
				}
				m.refreshDiskTargetCapacityAsync(target)
				if showToast && firstScanErr == nil {
					m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_toast_dir_refreshed", i18n.Args{"name": toastName}), "success")
				}
			} else if showToast && firstScanErr != nil {
				m.toast(i18n.T("t_disk_toast_scan_failed"), firstScanErr.Error(), "error")
			}

			if len(q.pendingPaths) > 0 {
				m.launchNextDiskTreeRefreshLocked(t, q)
			}
		})
	}()
}

func (m *Module) restoreDiskDrillPath(t *disklens.ScanTree, p string) {
	for p != "" {
		if id, ok := t.FindExactNodeByPath(p); ok && t.Nodes[id].IsDir() && !t.Nodes[id].IsDeleted() {
			m.diskWS.DrillRoot = id
			return
		}
		if sameTargetPath(t.Target, t.RootPrefix, p) {
			break
		}
		parent, ok := disklens.ParentDirPath(t.Target, p)
		if !ok || parent == p {
			break
		}
		p = parent
	}
	m.diskWS.DrillRoot = 0
}

func (m *Module) replaceDiskSubtreeLocked(t *disklens.ScanTree, idx uint32, sub *disklens.ScanTree) {
	m.stopDiskTreeReadersForLocked(t)
	drillPath := ""
	if m.diskWS.ActiveTree == t && int(m.diskWS.DrillRoot) < len(t.Nodes) {
		drillPath = t.FullPath(m.diskWS.DrillRoot)
	}
	selSnap := m.snapshotDiskTreeSelectionLocked(t)
	t.ReplaceSubtree(idx, sub)
	if m.diskWS.ActiveTree != t {
		return
	}
	m.invalidateAnalyticsForTreeChangeLocked()
	if idx == 0 {
		m.diskWS.Expanded = make(map[uint32]bool)
	}
	m.restoreDiskDrillPath(t, drillPath)
	m.restoreDiskTreeSelectionLocked(t, selSnap)
	m.diskWS.FlatDirty = true
}

func (m *Module) syncDiskTreeAfterRootChildNativeOpAsync(t *disklens.ScanTree, affectedNodes []uint32, affectedPaths []string) {
	if t == nil || m.isDemo() || len(affectedNodes) == 0 {
		return
	}
	target := t.Target
	rootPath := t.RootPrefix
	paths := append([]string(nil), affectedPaths...)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		entries, err := disklens.ListDirectory(ctx, target, rootPath, nil)
		if err != nil {
			return
		}
		key := func(p string) string {
			if target.Kind == disklens.TargetWSL {
				return p
			}
			return strings.ToLower(p)
		}
		byPath := make(map[string]disklens.BrowseEntry, len(entries))
		for _, entry := range entries {
			byPath[key(entry.FullPath)] = entry
		}
		m.updateUI(func() {
			if t.RootPrefix != rootPath {
				return
			}
			var gone []string
			var goneIdx []uint32
			for _, p := range paths {
				idx, found := t.FindNodeByPath(p)
				if !found || idx == 0 {
					continue
				}
				if entry, exists := byPath[key(p)]; !exists {
					gone = append(gone, p)
					goneIdx = append(goneIdx, idx)
				} else if entry.IsDir && entry.Flags&disklens.FlagReparse == 0 {
					m.refreshDiskTreeNodeAsync(t, idx, false)
				}
			}
			if len(goneIdx) > 0 {
				m.stopDiskFlatSearchLocked()
				t.MarkDeletedBatch(goneIdx)
				m.syncAnalyzedCacheAfterDeleteExceptLocked(target, gone, t)
				if m.diskWS.ActiveTree == t {
					m.clearDiskSelection()
					m.diskWS.FlatDirty = true
				}
			}
			m.refreshDiskTargetCapacityAsync(target)
		})
	}()
}

// OpenTagModal 打开自定义目录归属标注弹窗。
func (m *Module) OpenTagModal(idx uint32) {
	t := m.diskWS.ActiveTree
	if t == nil || idx == 0 || int(idx) >= len(t.Nodes) {
		return
	}
	osKind := "windows"
	if t.Target.Kind == disklens.TargetWSL {
		osKind = "wsl"
	}
	tm := diskTagModalState{
		Open:    true,
		NodeIdx: idx,
		Path:    t.FullPath(idx),
		OSKind:  osKind,
		Role:    disklens.RoleUserData,
		Safety:  disklens.SafetyCaution,
	}
	if attr := t.NodeAttr(idx); attr != nil {
		tm.AppName = attr.LocalizedName(m.effectiveLocale())
		if attr.Role != "" {
			tm.Role = attr.Role
		}
		if attr.Safety != "" && attr.Safety != disklens.SafetySystem {
			tm.Safety = attr.Safety
		}
		tm.Note = attr.LocalizedNote(m.effectiveLocale())
	} else {
		tm.AppName = t.NodeName(idx)
	}
	m.diskWS.TagModal = tm
}

func (m *Module) saveDiskCustomTag() {
	tm := m.diskWS.TagModal
	if strings.TrimSpace(tm.AppName) == "" {
		m.diskWS.TagModal.ErrMsg = i18n.T("t_disk_tag_field_app")
		m.modalRev.Bump()
		return
	}
	if err := m.diskWS.RuleMgr.AddOrUpdateUserRule(disklens.UserRuleInput{
		Path:    tm.Path,
		OS:      tm.OSKind,
		AppName: strings.TrimSpace(tm.AppName),
		Role:    tm.Role,
		Safety:  tm.Safety,
		Note:    strings.TrimSpace(tm.Note),
	}); err != nil {
		m.diskWS.TagModal.ErrMsg = err.Error()
		m.modalRev.Bump()
		return
	}
	m.reattributeActiveDiskTree()
	if m.diskWS.BrowseMode && len(m.diskWS.BrowseEntries) > 0 {
		m.reattributeDiskBrowseEntriesLocked()
	}
	m.diskWS.TagModal.Open = false
	m.modalRev.Bump()
	m.headerRev.Bump()
	m.contentRev.Bump()
	m.toast(i18n.T("t_disk_title"), i18n.T("t_disk_tag_saved"), "success")
}

func (m *Module) reattributeActiveDiskTree() {
	t := m.diskWS.ActiveTree
	if t == nil || m.diskWS.RuleMgr == nil {
		return
	}
	m.stopDiskFlatSearchLocked()
	osKind := "windows"
	if t.Target.Kind == disklens.TargetWSL {
		osKind = "wsl"
	}
	ae := disklens.CachedAttributionEngine(m.diskWS.RuleMgr, m.diskWS.LocalApps, osKind)
	ae.ApplyToTree(t)
	m.diskWS.FlatDirty = true
}

// OpenRulesModal 打开规则库与在线同步管理弹窗。
func (m *Module) OpenRulesModal() {
	m.diskWS.RulesModal = diskRulesModalState{
		Open:         true,
		FeedURLDraft: m.config().DiskLens.RulesFeedURL,
	}
	m.modalRev.Bump()
}

func (m *Module) syncDiskOnlineRulesAsync() {
	url := strings.TrimSpace(m.diskWS.RulesModal.FeedURLDraft)
	if m.host != nil {
		m.host.UpdateConfig(func(cfg *appcfg.Config) {
			cfg.DiskLens.RulesFeedURL = url
		})
		m.host.SaveConfigAsync()
	}
	if url == "" {
		m.diskWS.RulesModal.ErrMsg = i18n.T("t_disk_rules_feed_label")
		m.modalRev.Bump()
		return
	}
	m.diskWS.RulesModal.Syncing = true
	m.diskWS.RulesModal.ErrMsg = ""
	m.diskWS.RulesModal.StatusMsg = ""
	m.modalRev.Bump()
	rm := m.diskWS.RuleMgr

	go func() {
		updated, ver, err := rm.CheckAndFetchOnline(context.Background(), url)
		m.updateUI(func() {
			m.diskWS.RulesModal.Syncing = false
			if err != nil {
				m.diskWS.RulesModal.ErrMsg = err.Error()
				m.toast(i18n.T("t_disk_rules_sync_failed"), err.Error(), "error")
				return
			}
			if !updated {
				msg := i18n.Tf("t_disk_rules_sync_up_to_date", i18n.Args{"ver": ver})
				m.diskWS.RulesModal.StatusMsg = msg
				m.toast(i18n.T("t_disk_title"), msg, "info")
				return
			}
			m.reattributeActiveDiskTree()
			msg := i18n.Tf("t_disk_rules_sync_updated", i18n.Args{"ver": ver})
			m.diskWS.RulesModal.StatusMsg = msg
			m.toast(i18n.T("t_disk_title"), msg, "success")
		})
	}()
}

func (m *Module) importDiskRulesFileAsync() {
	if m.isDemo() || m.disableDesktop() {
		return
	}
	parent := m.window()
	title := i18n.T("t_disk_import_rules_title")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: parent,
			Title:  title,
			Filters: []mygo.FileFilter{
				{Name: "Rules JSON / Zstd", Extensions: []string{"json", "zst"}},
				{Name: "All Files", Extensions: []string{"*"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		raw, rerr := os.ReadFile(paths[0])
		if rerr != nil {
			m.updateUI(func() { m.diskWS.RulesModal.ErrMsg = rerr.Error() })
			return
		}
		ver, cnt, ierr := m.diskWS.RuleMgr.ImportRulesJSON(raw)
		m.updateUI(func() {
			if ierr != nil {
				m.diskWS.RulesModal.ErrMsg = ierr.Error()
				return
			}
			m.reattributeActiveDiskTree()
			msg := i18n.Tf("t_disk_rules_imported", i18n.Args{"ver": ver, "count": cnt})
			m.diskWS.RulesModal.StatusMsg = msg
			m.diskWS.RulesModal.ErrMsg = ""
			m.toast(i18n.T("t_disk_title"), msg, "success")
		})
	}()
}

func (m *Module) exportDiskUserRulesFileAsync() {
	if m.isDemo() || m.disableDesktop() {
		return
	}
	raw, err := m.diskWS.RuleMgr.ExportUserRulesJSON()
	if err != nil {
		m.diskWS.RulesModal.ErrMsg = err.Error()
		m.modalRev.Bump()
		return
	}
	parent := m.window()
	title := i18n.T("t_disk_export_rules_title")
	go func() {
		outPath, serr := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      parent,
			Title:       title,
			DefaultPath: "agent_deck_disk_rules_custom.json",
			Filters:     []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
		})
		if serr != nil || strings.TrimSpace(outPath) == "" {
			return
		}
		if werr := os.WriteFile(outPath, raw, 0o644); werr != nil {
			m.updateUI(func() { m.diskWS.RulesModal.ErrMsg = werr.Error() })
			return
		}
		m.updateUI(func() {
			msg := i18n.Tf("t_disk_rules_exported", i18n.Args{"path": outPath})
			m.diskWS.RulesModal.StatusMsg = msg
			m.diskWS.RulesModal.ErrMsg = ""
			m.toast(i18n.T("t_disk_title"), msg, "success")
		})
	}()
}

func (m *Module) openDiskNodeInTerminal(idx uint32) {
	t := m.diskWS.ActiveTree
	if t == nil || int(idx) >= len(t.Nodes) {
		return
	}
	p := t.FullPath(idx)
	if !t.Nodes[idx].IsDir() {
		if t.Target.Kind == disklens.TargetWSL {
			if slash := strings.LastIndexByte(p, '/'); slash > 0 {
				p = p[:slash]
			} else {
				p = "/"
			}
		} else {
			p = filepath.Dir(p)
		}
	}
	env := envscan.Environment{Kind: envscan.KindWindows, ID: "windows", Label: "Windows"}
	if t.Target.Kind == disklens.TargetWSL {
		env = envscan.Environment{
			Kind:   envscan.KindWSL,
			ID:     "wsl:" + strings.ToLower(t.Target.Distro),
			Distro: t.Target.Distro,
			Label:  t.Target.Label,
		}
	}
	m.openTerminal(host.TerminalLaunchRequest{
		Title:   t.NodeName(idx),
		WorkDir: p,
		Env:     env,
	})
}

func (m *Module) openDiskVHDXCompactModal() {
	if m.diskWS.ActiveTree == nil || m.diskWS.ActiveTree.VHDX == nil {
		return
	}
	v := m.diskWS.ActiveTree.VHDX
	m.diskWS.VHDXModal = diskVHDXModalState{
		Open:    true,
		Summary: v,
		Plan:    disklens.BuildVHDXCompactPlan(v),
	}
}

func (m *Module) runDiskVHDXCompactInTerminal() {
	plan := m.diskWS.VHDXModal.Plan
	if strings.TrimSpace(plan.FullPowerShell) == "" {
		return
	}
	m.diskWS.VHDXModal.Open = false
	m.modalRev.Bump()
	m.openTerminal(host.TerminalLaunchRequest{
		Title:   "Compact VHDX · " + plan.Distro,
		Command: plan.FullPowerShell,
		Env:     envscan.Environment{Kind: envscan.KindWindows, ID: "windows", Label: "Windows"},
	})
}

func (m *Module) diskSafetySummary(t *disklens.ScanTree) int64 {
	if t == nil {
		return 0
	}
	return t.SafeReclaimableBytes
}

// resolveRecycleBinHint 零渲染帧 I/O 查询 Windows 回收站 $R/$I 条目的原始路径与删除时间（未命中缓存时后台异步读取 $I 元数据，失败缓存带短 TTL 可恢复）。
func (m *Module) resolveRecycleBinHint(target disklens.ScanTarget, fullPath string) string {
	if target.Kind == disklens.TargetWSL || m.isDemo() {
		return ""
	}
	if _, ok := disklens.RecycleBinInfoPathForEntry(fullPath); !ok {
		return ""
	}
	key := strings.ToLower(filepath.Clean(fullPath))
	if m.diskWS.recycleMetaCache == nil {
		m.diskWS.recycleMetaCache = make(map[string]recycleMetaCacheEntry, 32)
	}
	if cached, hit := m.diskWS.recycleMetaCache[key]; hit {
		if cached.info != nil && cached.info.OriginalPath != "" {
			if !cached.info.DeletedAt.IsZero() {
				return i18n.Tf("t_disk_recycle_orig_hint_time", i18n.Args{
					"path": cached.info.OriginalPath,
					"time": m.formatShortTime(cached.info.DeletedAt.UnixMilli()),
				})
			}
			return i18n.Tf("t_disk_recycle_orig_hint", i18n.Args{
				"path": cached.info.OriginalPath,
			})
		}
		// 负缓存仅短期生效，避免权限恢复或重新扫描后永久不重试
		if !cached.failedAt.IsZero() && time.Since(cached.failedAt) < recycleMetaFailTTL {
			return ""
		}
		delete(m.diskWS.recycleMetaCache, key)
	}
	if m.diskWS.recycleMetaPending == nil {
		m.diskWS.recycleMetaPending = make(map[string]bool, 16)
	}
	if m.diskWS.recycleMetaPending[key] {
		return ""
	}
	m.diskWS.recycleMetaPending[key] = true

	pCopy := fullPath
	gen := m.diskWS.recycleMetaGen
	go func() {
		info, ok := disklens.LookupRecycleBinOriginalInfo(pCopy)
		if m.shuttingDown.Load() {
			return
		}
		m.runOnUI(func() {
			if m.diskWS.recycleMetaGen != gen {
				return
			}
			delete(m.diskWS.recycleMetaPending, key)
			if !ok || info.OriginalPath == "" {
				m.diskWS.recycleMetaCache[key] = recycleMetaCacheEntry{failedAt: time.Now()}
				return
			}
			infoCopy := info
			m.diskWS.recycleMetaCache[key] = recycleMetaCacheEntry{info: &infoCopy}
			m.diskWS.recycleMetaSeq++
			m.contentRev.Bump()
		})
	}()
	return ""
}

func markDeletedDiskTreePath(tree *disklens.ScanTree, fullPath string) {
	if tree == nil {
		return
	}
	if idx, ok := tree.FindNodeByPath(fullPath); ok && idx > 0 {
		tree.MarkDeleted(idx)
	}
}

func markDeletedDiskTreePaths(tree *disklens.ScanTree, fullPaths []string) []uint32 {
	if tree == nil || len(fullPaths) == 0 {
		return nil
	}
	found := tree.FindExactNodesByPaths(fullPaths)
	indices := make([]uint32, 0, len(found))
	for _, idx := range found {
		if idx > 0 {
			indices = append(indices, idx)
		}
	}
	if len(indices) > 0 {
		tree.MarkDeletedBatch(indices)
	}
	return indices
}
