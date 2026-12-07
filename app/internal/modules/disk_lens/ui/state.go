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
	NodeIdx   uint32
	Path      string
	Name      string
	SizeBytes int64
	FileCount uint32
	Attr      *disklens.Attribution
	IsBrowse  bool
}

type diskDeleteModalState struct {
	Open          bool
	Target        disklens.ScanTarget
	SourceTree    *disklens.ScanTree
	IsBrowse      bool
	Items         []diskDeleteItem
	TotalBytes    int64
	TotalFiles    uint64
	ProtectedSkip int
	Permanent     bool
	IsWSL         bool
	Busy          bool
	ErrMsg        string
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

	Scanning   bool
	ScanSeq    uint64
	ScanCancel context.CancelFunc
	Progress   disklens.ScanProgress
	ScanErr    string
	Busy       bool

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

	DeleteModal    diskDeleteModalState
	TagModal       diskTagModalState
	RulesModal     diskRulesModalState
	VHDXModal      diskVHDXModalState
	NewFolderModal diskNewFolderModalState
	RenameModal    diskRenameModalState
}

func (m *Module) initDiskWorkspace(rulesDir string) {
	m.diskWS = diskWorkspaceState{
		AnalyzedTrees:  make(map[string]*disklens.ScanTree, 8),
		BrowseSortCol:  disklens.SortByName,
		BrowseSortAsc:  true,
		BrowseSelected: make(map[string]bool, 16),
		RuleMgr:        disklens.NewRuleManager(rulesDir),
		IconCache:      disklens.NewIconPNGCache(256),
		decodedIcons:   make(map[string]ui.ImageSource, 32),
		Expanded:       make(map[uint32]bool, 64),
		SelectedSet:    make(map[uint32]bool, 32),
		SortCol:        disklens.SortByAlloc,
		SafetyFilter:   disklens.FilterSafetyAll,
		FlatDirty:      true,
		SidebarScroll:  ui.NewScrollState(),
		BrowseScroll:   ui.NewScrollState(),
		TreeScroll:     ui.NewScrollState(),
		TopScroll:      ui.NewScrollState(),
		AppScroll:      ui.NewScrollState(),
		LeftoverScroll: ui.NewScrollState(),
	}
	m.analytics = diskAnalyticsState{
		DiskDupMinBytes: 1 << 20, // 默认 1 MB
	}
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
		m.diskWS.DeleteModal.Open = false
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
	if m.diskWS.Scanning {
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
		sameDrive := updatedDriveRoot != "" && cached.Target.Kind != disklens.TargetWSL && len(cached.Target.Path) >= 2 && cached.Target.Path[1] == ':' &&
			strings.EqualFold(cached.Target.Path[:2]+`\`, updatedDriveRoot)
		if cached.Target.ID == updated.ID || sameDrive ||
			(updated.Kind == disklens.TargetWSL && cached.Target.Kind == disklens.TargetWSL && strings.EqualFold(cached.Target.Distro, updated.Distro)) {
			applyCap(&cached.Target)
			cached.RefreshVHDXSummary()
		}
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
		m.diskWS.ActiveTree = tr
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
			m.syncDiskTargetCapacityLocked(tree.Target)
			m.diskWS.SelectedTargetID = target.ID
			m.diskWS.ActiveTree = tree
			m.diskWS.BrowseMode = false
			m.diskWS.DrillRoot = 0
			m.clearDiskSelection()
			m.diskWS.Expanded = make(map[uint32]bool, 64)
			m.expandTopDiskChildrenLocked()
			m.diskWS.FlatDirty = true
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
		for guard := 0; cur != 0 && guard < 256; guard++ {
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
	for guard := 0; cur != 0 && guard < 128; guard++ {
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
	seen := make(map[uint32]bool, len(indices))

	for _, idx := range indices {
		if idx == 0 || int(idx) >= len(t.Nodes) || t.Nodes[idx].IsDeleted() || seen[idx] {
			continue
		}
		seen[idx] = true
		fullPath, _, err := disklens.CheckDeleteSafety(t, idx)
		if err != nil {
			protectedSkip++
			continue
		}
		nd := t.Nodes[idx]
		sz := nd.AllocSize
		fc := nd.FileCount
		if !nd.IsDir() && fc == 0 {
			fc = 1
		}
		items = append(items, diskDeleteItem{
			NodeIdx:   idx,
			Path:      fullPath,
			Name:      t.NodeName(idx),
			SizeBytes: sz,
			FileCount: fc,
			Attr:      t.NodeAttr(idx),
		})
		totalBytes += sz
		totalFiles += uint64(fc)
	}

	if len(items) == 0 {
		m.toast(i18n.T("t_disk_del_failed"), i18n.T("t_disk_protected_hint"), "warning")
		return
	}

	m.diskWS.DeleteModal = diskDeleteModalState{
		Open:          true,
		Target:        t.Target,
		SourceTree:    t,
		IsBrowse:      false,
		Items:         items,
		TotalBytes:    totalBytes,
		TotalFiles:    totalFiles,
		ProtectedSkip: protectedSkip,
		Permanent:     permanent,
		IsWSL:         isWSL,
	}
}

func (m *Module) confirmDiskDeleteAsync() {
	dm := m.diskWS.DeleteModal
	if !dm.Open || dm.Busy || len(dm.Items) == 0 {
		return
	}
	srcTree := dm.SourceTree
	if !dm.IsBrowse && srcTree == nil {
		return
	}
	if m.isDemo() {
		if dm.IsBrowse {
			delSet := make(map[string]bool, len(dm.Items))
			delPaths := make([]string, 0, len(dm.Items))
			for _, it := range dm.Items {
				delSet[it.Path] = true
				delPaths = append(delPaths, it.Path)
			}
			kept := m.diskWS.BrowseEntries[:0]
			for _, e := range m.diskWS.BrowseEntries {
				if !delSet[e.FullPath] {
					kept = append(kept, e)
				}
			}
			m.diskWS.BrowseEntries = kept
			m.clearDiskBrowseSelection()
			m.syncAnalyzedCacheAfterDeleteLocked(dm.Target, delPaths)
		} else {
			m.stopDiskFlatSearchLocked()
			delPaths := make([]string, 0, len(dm.Items))
			for _, it := range dm.Items {
				delPaths = append(delPaths, it.Path)
				if m.diskWS.ActiveTree == srcTree {
					delete(m.diskWS.SelectedSet, it.NodeIdx)
				}
			}
			markDeletedDiskTreePaths(srcTree, delPaths)
			if m.diskWS.ActiveTree == srcTree {
				m.clearDiskSelection()
				m.diskWS.FlatDirty = true
			}
		}
		m.diskWS.DeleteModal.Open = false
		m.modalRev.Bump()
		m.contentRev.Bump()
		m.headerRev.Bump()
		m.sidebarRev.Bump()
		uikit.BumpChrome()
		if len(dm.Items) == 1 {
			m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_del_success", i18n.Args{"size": disklens.FormatBytes(dm.TotalBytes)}), "success")
		} else {
			m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_del_batch_done", i18n.Args{
				"ok":   len(dm.Items),
				"size": disklens.FormatBytes(dm.TotalBytes),
			}), "success")
		}
		return
	}

	m.diskWS.DeleteModal.Busy = true
	m.diskWS.DeleteModal.ErrMsg = ""
	m.modalRev.Bump()
	target := dm.Target
	isBrowse := dm.IsBrowse
	items := append([]diskDeleteItem(nil), dm.Items...)
	permanent := dm.Permanent

	go func() {
		var (
			succeeded  []diskDeleteItem
			freedBytes int64
			failCount  int
			firstErr   error
			firstFail  diskDeleteItem
		)
		paths := make([]string, len(items))
		for i, it := range items {
			paths[i] = it.Path
		}
		batchErrs := disklens.DeleteTargetsBatch(context.Background(), target, paths, permanent)
		for i, it := range items {
			if err := batchErrs[i]; err != nil {
				failCount++
				if firstErr == nil {
					firstErr = err
					firstFail = it
				}
				continue
			}
			succeeded = append(succeeded, it)
			freedBytes += it.SizeBytes
		}

		m.updateUI(func() {
			m.diskWS.DeleteModal.Busy = false
			if len(succeeded) > 0 {
				delPaths := make([]string, 0, len(succeeded))
				for _, it := range succeeded {
					delPaths = append(delPaths, it.Path)
				}
				if isBrowse {
					m.clearDiskBrowseSelection()
					m.refreshDiskBrowseDir()
					m.syncAnalyzedCacheAfterDeleteLocked(target, delPaths)
				} else if srcTree != nil {
					m.stopDiskFlatSearchLocked()
					markDeletedDiskTreePaths(srcTree, delPaths)
					if m.diskWS.ActiveTree == srcTree {
						for _, it := range succeeded {
							delete(m.diskWS.SelectedSet, it.NodeIdx)
							if m.diskWS.SelectedNode == it.NodeIdx {
								m.diskWS.SelectedNode = 0
							}
						}
						m.diskWS.FlatDirty = true
					}
					m.syncAnalyzedCacheAfterDeleteExceptLocked(target, delPaths, srcTree)
				}
				m.refreshDiskTargetCapacityAsync(target)
			}

			if failCount == 0 {
				if !isBrowse && m.diskWS.ActiveTree == srcTree {
					m.clearDiskSelection()
				}
				m.diskWS.DeleteModal.Open = false
				if len(succeeded) == 1 {
					m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_del_success", i18n.Args{"size": disklens.FormatBytes(freedBytes)}), "success")
				} else {
					m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_del_batch_done", i18n.Args{
						"ok":   len(succeeded),
						"size": disklens.FormatBytes(freedBytes),
					}), "success")
				}
				return
			}

			m.diskWS.DeleteModal.Open = false
			if len(succeeded) > 0 {
				m.toast(i18n.T("t_disk_del_failed"), i18n.Tf("t_disk_del_batch_partial", i18n.Args{
					"ok":   len(succeeded),
					"size": disklens.FormatBytes(freedBytes),
					"fail": failCount,
					"err":  firstErr.Error(),
				}), "warning")
			} else {
				m.toast(i18n.T("t_disk_del_failed"), firstErr.Error(), "error")
			}

			if target.Kind != disklens.TargetWSL && firstFail.Path != "" {
				failPath := firstFail.Path
				failNode := firstFail.NodeIdx
				retryLabel := i18n.T("t_disk_action_recycle")
				if permanent {
					retryLabel = i18n.T("t_disk_action_delete_perm")
				}
				m.openFileLock(host.FileLockSpec{
					Path:       failPath,
					Operation:  "delete",
					RetryLabel: retryLabel,
					RetryAction: func() error {
						err := disklens.DeleteTarget(context.Background(), target, failPath, permanent)
						if err == nil {
							m.updateUI(func() {
								if isBrowse {
									m.refreshDiskBrowseDir()
									m.syncAnalyzedCacheAfterDeleteLocked(target, []string{failPath})
								} else if srcTree != nil {
									m.stopDiskFlatSearchLocked()
									markDeletedDiskTreePath(srcTree, failPath)
									if m.diskWS.ActiveTree == srcTree {
										delete(m.diskWS.SelectedSet, failNode)
										if m.diskWS.SelectedNode == failNode {
											m.diskWS.SelectedNode = 0
										}
										m.diskWS.FlatDirty = true
									}
									m.syncAnalyzedCacheAfterDeleteExceptLocked(target, []string{failPath}, srcTree)
								}
								m.refreshDiskTargetCapacityAsync(target)
							})
						}
						return err
					},
				})
			}
		})
	}()
}

func diskTargetSameScope(a, b disklens.ScanTarget) bool {
	if a.ID == b.ID {
		return true
	}
	if a.Kind == disklens.TargetWSL || b.Kind == disklens.TargetWSL {
		return a.Kind == disklens.TargetWSL && b.Kind == disklens.TargetWSL && strings.EqualFold(a.Distro, b.Distro)
	}
	return true
}

func (m *Module) syncAnalyzedCacheAfterDeleteLocked(target disklens.ScanTarget, deletedPaths []string) {
	m.syncAnalyzedCacheAfterDeleteExceptLocked(target, deletedPaths, nil)
}

func (m *Module) syncAnalyzedCacheAfterDeleteExceptLocked(target disklens.ScanTarget, deletedPaths []string, skip *disklens.ScanTree) {
	if len(deletedPaths) == 0 || len(m.diskWS.AnalyzedTrees) == 0 {
		return
	}
	m.stopDiskFlatSearchLocked()
	m.invalidateDeletedDiskRoots(target, deletedPaths)
	for _, cached := range m.diskWS.AnalyzedTrees {
		if cached == nil || cached == skip || !diskTargetSameScope(cached.Target, target) {
			continue
		}
		deletedIdx := markDeletedDiskTreePaths(cached, deletedPaths)
		if len(deletedIdx) > 0 && m.diskWS.ActiveTree == cached {
			for _, idx := range deletedIdx {
				delete(m.diskWS.SelectedSet, idx)
				if m.diskWS.SelectedNode == idx {
					m.diskWS.SelectedNode = 0
				}
			}
			m.diskWS.FlatDirty = true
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
	target := t.Target
	excludeMnt := m.config().DiskLens.ExcludeWSLMnt
	rm := m.diskWS.RuleMgr
	localIdx := m.diskWS.LocalApps
	m.diskWS.Busy = true
	knownLinks := t.KnownHardlinks()
	revision, rootPath := t.Revision, t.RootPrefix

	go func() {
		sub, err := disklens.ScanSubfolderWithOptions(context.Background(), target, fullPath, disklens.ScanOptions{ExcludeWSLMnt: excludeMnt, KnownHardlinks: knownLinks})
		m.updateUI(func() {
			m.diskWS.Busy = false
			if t.RootPrefix != rootPath || (m.diskWS.AnalyzedTrees[t.Target.ID] != t && m.diskWS.ActiveTree != t) {
				return
			}
			if err != nil {
				if showToast {
					m.toast(i18n.T("t_disk_toast_scan_failed"), err.Error(), "error")
				}
				return
			}
			currentIdx, exists := t.FindNodeByPath(fullPath)
			if !exists {
				return
			}
			if t.Revision != revision {
				m.refreshDiskTreeNodeAsync(t, currentIdx, showToast)
				return
			}
			m.replaceDiskSubtreeLocked(t, currentIdx, sub)
			osKind := "windows"
			if target.Kind == disklens.TargetWSL {
				osKind = "wsl"
			}
			ae := disklens.CachedAttributionEngine(rm, localIdx, osKind)
			ae.ApplyToTree(t)
			if m.diskWS.ActiveTree == t {
				m.diskWS.FlatDirty = true
			}
			m.refreshDiskTargetCapacityAsync(target)
			if showToast {
				m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_toast_dir_refreshed", i18n.Args{"name": name}), "success")
			}
		})
	}()
}

func (m *Module) replaceDiskSubtreeLocked(t *disklens.ScanTree, idx uint32, sub *disklens.ScanTree) {
	m.stopDiskFlatSearchLocked()
	drillPath := ""
	if m.diskWS.ActiveTree == t && int(m.diskWS.DrillRoot) < len(t.Nodes) {
		drillPath = t.FullPath(m.diskWS.DrillRoot)
	}
	t.ReplaceSubtree(idx, sub)
	if m.diskWS.ActiveTree != t {
		return
	}
	m.clearDiskSelection()
	if idx == 0 {
		m.diskWS.Expanded = make(map[uint32]bool)
	}
	if drill, exists := t.FindNodeByPath(drillPath); exists {
		m.diskWS.DrillRoot = drill
	} else {
		m.diskWS.DrillRoot = idx
	}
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
	indices := make([]uint32, 0, len(fullPaths))
	for _, p := range fullPaths {
		if idx, ok := tree.FindNodeByPath(p); ok && idx > 0 {
			indices = append(indices, idx)
		}
	}
	if len(indices) > 0 {
		tree.MarkDeletedBatch(indices)
	}
	return indices
}
