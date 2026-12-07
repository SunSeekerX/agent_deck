package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/kit/winicon"
	softwaremgr "agent_deck/internal/modules/software_manager"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type filterMemoKey struct {
	rev          uint64
	sourceFilter string
	showSystem   bool
	query        string
	sortBy       softwaremgr.SortField
	sortAsc      bool
}

type visibleMemoKey struct {
	filter filterMemoKey
	data   uint64
}
type checkedMemoKey struct{ data, selection uint64 }
type checkedSoftware struct {
	entries []softwaremgr.SoftwareEntry
	bytes   int64
}
type sourceCountKey struct {
	data       uint64
	showSystem bool
}
type selectionHeaderKey struct {
	visible   visibleMemoKey
	selection uint64
}

type uninstallModalState struct {
	Open             bool
	Entry            softwaremgr.SoftwareEntry
	Mode             softwaremgr.UninstallMode
	ScanLeftoverNext bool
	Running          bool
	Done             bool
	Result           softwaremgr.UninstallResult
	cancel           context.CancelFunc
}

type leftoverModalState struct {
	Open       bool
	Target     softwaremgr.SoftwareEntry
	BatchApps  []softwaremgr.SoftwareEntry
	Scanning   bool
	Cleaning   bool
	FilterConf string // all | high | review
	ScanResult softwaremgr.LeftoverScanResult
	CleanDone  bool
	CleanRes   softwaremgr.CleanupResult
	cancel     context.CancelFunc
}

type batchQueueRow struct {
	Entry  softwaremgr.SoftwareEntry
	Status string // pending | running | done | still_installed | failed | skipped | cancelled
	ErrMsg string
}

type batchModalState struct {
	Open             bool
	PreferQuiet      bool
	ScanLeftoverNext bool
	Running          bool
	StopRequested    bool
	Done             bool
	CurrentIdx       int
	Rows             []batchQueueRow
	stopRemaining    *atomic.Bool
	hardCancel       context.CancelFunc
}

type exportModalState struct {
	Open      bool
	Format    softwaremgr.ExportFormat
	ScopeAll  bool
	Busy      bool
	SavedPath string
	ErrMsg    string
}

type softwareWorkspaceState struct {
	Service *softwaremgr.Service

	Report        softwaremgr.ScanReport
	Loaded        bool
	ScanningFast  bool
	ScanningAppX  bool
	SyncingWinGet bool
	MeasuringID   string
	ScanErr       string

	SourceFilter string // all | win32 | appx | winget | orphan
	ShowSystem   bool
	SortBy       softwaremgr.SortField
	SortAsc      bool

	SelectedID string
	DetailOpen bool
	CheckedIDs map[string]bool

	UninstallModal uninstallModalState
	LeftoverModal  leftoverModalState
	BatchModal     batchModalState
	ExportModal    exportModalState

	rev         uistore.Revision
	dataRev     uistore.Revision
	checkedRev  uistore.Revision
	visibleMemo uistore.Memo[visibleMemoKey, []softwaremgr.SoftwareEntry]
	indexMemo   uistore.Memo[uint64, map[string]int]
	checkedMemo uistore.Memo[checkedMemoKey, checkedSoftware]
	countsMemo  uistore.Memo[sourceCountKey, [5]int]
	headerMemo  uistore.Memo[selectionHeaderKey, bool]
	orderKey    filterMemoKey
	orderValid  bool
	orderIDs    []string
	scanRunner  uistore.LatestRunner
	wgRunner    uistore.LatestRunner
	sizeRunner  uistore.LatestRunner

	iconCache        *winicon.IconPNGCache
	iconMu           sync.RWMutex
	decodedIcons     map[string]ui.ImageSource
	appXLogoMu       sync.Mutex
	appXLogoResolved map[string]string
	appXLogoPending  map[string]bool
	appXLogoSem      chan struct{}
}

func (m *Module) initState(backend softwaremgr.Backend, snapDir string) {
	m.ws = softwareWorkspaceState{
		Service:          softwaremgr.NewService(backend, snapDir),
		SourceFilter:     "all",
		SortBy:           softwaremgr.SortBySize,
		SortAsc:          false,
		CheckedIDs:       make(map[string]bool, 16),
		iconCache:        winicon.NewIconPNGCache(512),
		decodedIcons:     make(map[string]ui.ImageSource, 64),
		appXLogoResolved: make(map[string]string, 64),
		appXLogoPending:  make(map[string]bool, 16),
		appXLogoSem:      make(chan struct{}, 4),
	}
	m.ws.UninstallModal.ScanLeftoverNext = true
	m.ws.BatchModal.PreferQuiet = true
	m.ws.BatchModal.ScanLeftoverNext = true
	m.ws.ExportModal.Format = softwaremgr.ExportCSV
	m.ws.LeftoverModal.FilterConf = "all"
}

func (m *Module) isBusyLoading() bool {
	return m.ws.ScanningFast || m.ws.ScanningAppX || m.ws.SyncingWinGet ||
		m.ws.UninstallModal.Running || m.ws.LeftoverModal.Scanning ||
		m.ws.LeftoverModal.Cleaning || m.ws.BatchModal.Running
}

func (m *Module) moduleBadge() string {
	if m.ws.BatchModal.Running {
		return fmt.Sprintf("%d/%d", m.ws.BatchModal.CurrentIdx+1, len(m.ws.BatchModal.Rows))
	}
	if !m.ws.Loaded {
		return ""
	}
	if m.ws.Report.Summary.VisibleCount > 0 {
		return fmt.Sprintf("%d", m.ws.Report.Summary.VisibleCount)
	}
	return ""
}

func (m *Module) ensureScanned() {
	if m.ws.Loaded || m.ws.ScanningFast {
		return
	}
	if m.isDemo() {
		m.LoadDemoData()
		return
	}
	m.ScanAllAsync(false)
}

// ScanAllAsync 执行两阶段异步扫描：阶段 1 零子进程毫秒级产出 Win32，阶段 2 后台异步增量合并 Store AppX。
func (m *Module) ScanAllAsync(force bool) { m.scanAllAsync(force, true) }

func (m *Module) scanAllAsync(force, reorder bool) {
	if m.isDemo() {
		m.LoadDemoData()
		m.toast(i18n.T("t_software_toast_refreshed"), i18n.Tn("t_software_toast_refreshed_count", m.ws.Report.Summary.VisibleCount, nil), "info")
		return
	}
	if !force && m.ws.ScanningFast {
		return
	}

	ctx, seq := m.ws.scanRunner.Begin(context.Background())
	m.ws.ScanningFast = true
	m.ws.ScanningAppX = true
	m.ws.ScanErr = ""
	svc := m.ws.Service

	go func() {
		// Phase 1: 毫秒级零子进程 Win32 注册表扫描
		rep, err := svc.ScanFast(ctx)
		if ctx.Err() != nil {
			return
		}
		m.updateUI(func() {
			if !m.ws.scanRunner.IsCurrent(seq) {
				return
			}
			m.ws.ScanningFast = false
			if err != nil {
				m.ws.ScanErr = err.Error()
				m.ws.ScanningAppX = false
				m.ws.scanRunner.Finish(seq)
				return
			}
			// 保留旧 WinGet 关联与已加载的旧 AppX 条目（直到 Phase 2 成功返回再原子替换，避免 AppX 失败清空商店软件）
			preserveWinGetMeta(rep.Entries, m.ws.Report.Entries)
			prevAppXLoaded := m.ws.Report.AppXLoaded
			prevWinGetLoaded := m.ws.Report.WinGetLoaded
			prevWinGetWarn := m.ws.Report.WinGetWarning
			for _, old := range m.ws.Report.Entries {
				if old.Source == softwaremgr.SourceAppX {
					rep.Entries = append(rep.Entries, old)
				}
			}
			rep.AppXLoaded = prevAppXLoaded
			rep.WinGetLoaded = prevWinGetLoaded
			rep.WinGetWarning = prevWinGetWarn
			rep.Summary = softwaremgr.ComputeSummary(rep.Entries)
			m.ws.Report = rep
			m.ws.Loaded = true
			m.ws.dataRev.Bump()
			m.reconcileSelectionLocked()
			if reorder {
				m.ws.rev.Bump()
			}
		})
		if err != nil {
			return
		}

		// Phase 2: 后台异步扫描 Microsoft Store / MSIX AppX 并合并；失败时保留旧 AppX 清单并提示警告，绝不伪造成功
		appxEntries, appxErr := svc.ScanAppX(ctx)
		if ctx.Err() != nil {
			return
		}
		m.updateUI(func() {
			if !m.ws.scanRunner.Finish(seq) {
				return
			}
			m.ws.ScanningAppX = false
			if appxErr != nil {
				m.ws.Report.AppXWarning = appxErr.Error()
				return
			}
			m.ws.Report.AppXWarning = ""
			m.ws.Report.AppXLoaded = true
			preserveWinGetMeta(appxEntries, m.ws.Report.Entries)
			merged := make([]softwaremgr.SoftwareEntry, 0, len(m.ws.Report.Entries)+len(appxEntries))
			for _, e := range m.ws.Report.Entries {
				if e.Source != softwaremgr.SourceAppX {
					merged = append(merged, e)
				}
			}
			merged = append(merged, appxEntries...)
			m.ws.Report.Entries = merged
			m.ws.Report.Summary = softwaremgr.ComputeSummary(merged)
			m.ws.dataRev.Bump()
			m.reconcileSelectionLocked()
		})
	}()
}

// SyncWinGetAsync 后台执行一次有界 winget list，为本机软件关联 WinGet 包 ID 与可更新版本。
func (m *Module) SyncWinGetAsync() {
	if m.ws.SyncingWinGet {
		return
	}
	if m.isDemo() {
		m.ws.Report.WinGetLoaded = true
		m.toast(i18n.T("t_software_toast_winget_done"), i18n.Tn("t_software_toast_winget_matched", m.ws.Report.Summary.WinGetCount, nil), "success")
		return
	}
	ctx, seq := m.ws.wgRunner.Begin(context.Background())
	m.ws.SyncingWinGet = true
	m.ws.Report.WinGetWarning = ""
	svc := m.ws.Service

	go func() {
		matches, err := svc.ScanWinGet(ctx)
		if ctx.Err() != nil {
			return
		}
		m.updateUI(func() {
			if !m.ws.wgRunner.Finish(seq) {
				return
			}
			m.ws.SyncingWinGet = false
			if err != nil {
				m.ws.Report.WinGetWarning = err.Error()
				m.toast(i18n.T("t_software_toast_winget_fail"), err.Error(), "warning")
				return
			}
			matched := softwaremgr.MergeWinGetMatches(m.ws.Report.Entries, matches)
			m.ws.Report.WinGetLoaded = true
			m.ws.Report.Summary = softwaremgr.ComputeSummary(m.ws.Report.Entries)
			m.ws.dataRev.Bump()
			m.toast(i18n.T("t_software_toast_winget_done"), i18n.Tn("t_software_toast_winget_matched", matched, nil), "success")
		})
	}()
}

func preserveWinGetMeta(dst, prev []softwaremgr.SoftwareEntry) {
	if len(dst) == 0 || len(prev) == 0 {
		return
	}
	byID := make(map[string]softwaremgr.SoftwareEntry, len(prev))
	for _, p := range prev {
		if p.WingetID != "" {
			byID[p.ID] = p
		}
	}
	if len(byID) == 0 {
		return
	}
	for i := range dst {
		if p, ok := byID[dst[i].ID]; ok && dst[i].WingetID == "" {
			dst[i].WingetID = p.WingetID
			dst[i].WingetVersion = p.WingetVersion
			dst[i].WingetAvailable = p.WingetAvailable
		}
	}
}

func (m *Module) visibleKey() visibleMemoKey {
	return visibleMemoKey{data: m.ws.dataRev.Value(), filter: filterMemoKey{
		rev: m.ws.rev.Value(), sourceFilter: m.ws.SourceFilter, showSystem: m.ws.ShowSystem,
		query: strings.TrimSpace(m.activeQuery()), sortBy: m.ws.SortBy, sortAsc: m.ws.SortAsc,
	}}
}

func (m *Module) filteredEntries() []softwaremgr.SoftwareEntry {
	cacheKey := m.visibleKey()
	return m.ws.visibleMemo.Get(cacheKey, func() []softwaremgr.SoftwareEntry {
		key := cacheKey.filter
		sorted := softwaremgr.FilterAndSortEntries(m.ws.Report.Entries, softwaremgr.FilterCriteria{
			SourceFilter: key.sourceFilter, ShowSystem: key.showSystem, Query: key.query, SortBy: key.sortBy, SortAsc: key.sortAsc,
		})
		out := sorted
		if m.ws.orderValid && m.ws.orderKey == key {
			positions := make(map[string]int, len(sorted))
			for i, entry := range sorted {
				positions[entry.ID] = i
			}
			out = make([]softwaremgr.SoftwareEntry, 0, len(sorted))
			for _, id := range m.ws.orderIDs {
				if i, ok := positions[id]; ok {
					out = append(out, sorted[i])
					delete(positions, id)
				}
			}
			for _, entry := range sorted {
				if _, ok := positions[entry.ID]; ok {
					out = append(out, entry)
				}
			}
		}
		m.ws.orderIDs = m.ws.orderIDs[:0]
		for _, entry := range out {
			m.ws.orderIDs = append(m.ws.orderIDs, entry.ID)
		}
		m.ws.orderKey, m.ws.orderValid = key, true
		return out
	})
}

func (m *Module) findEntryByID(id string) (softwaremgr.SoftwareEntry, bool) {
	index := m.ws.indexMemo.Get(m.ws.dataRev.Value(), func() map[string]int {
		out := make(map[string]int, len(m.ws.Report.Entries))
		for i, entry := range m.ws.Report.Entries {
			out[entry.ID] = i
		}
		return out
	})
	if i, ok := index[id]; ok {
		return m.ws.Report.Entries[i], true
	}
	return softwaremgr.SoftwareEntry{}, false
}

func (m *Module) selectedEntry() (softwaremgr.SoftwareEntry, bool) {
	if m.ws.SelectedID == "" {
		return softwaremgr.SoftwareEntry{}, false
	}
	return m.findEntryByID(m.ws.SelectedID)
}

func (m *Module) selectEntry(entry softwaremgr.SoftwareEntry, openDetail bool) {
	m.ws.SelectedID = entry.ID
	if openDetail {
		m.ws.DetailOpen = true
	}
	// 当安装体积缺失或尚未精确测算时，后台按需有界测算安装目录真实体积
	if !m.isDemo() && !entry.SizeExact && entry.InstallLocation != "" {
		m.measureSelectedSizeAsync(entry)
	}
	m.detailRev.Bump()
	m.listRev.Bump()
}

func (m *Module) selectFirstMatchingEntry(query string) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return
	}
	for _, e := range m.ws.Report.Entries {
		if strings.Contains(strings.ToLower(e.DisplayName+" "+e.Publisher), q) {
			m.selectEntry(e, true)
			return
		}
	}
}

func (m *Module) measureSelectedSizeAsync(entry softwaremgr.SoftwareEntry) {
	if m.ws.MeasuringID == entry.ID {
		return
	}
	ctx, seq := m.ws.sizeRunner.Begin(context.Background())
	m.ws.MeasuringID = entry.ID
	svc := m.ws.Service
	dir := entry.InstallLocation
	id := entry.ID

	go func() {
		sz, exact, err := svc.MeasureDirSize(ctx, dir)
		if ctx.Err() != nil {
			return
		}
		m.updateUI(func() {
			if !m.ws.sizeRunner.Finish(seq) {
				return
			}
			if m.ws.MeasuringID == id {
				m.ws.MeasuringID = ""
			}
			if err != nil || sz <= 0 {
				return
			}
			for i := range m.ws.Report.Entries {
				if m.ws.Report.Entries[i].ID == id {
					if exact {
						m.ws.Report.Entries[i].SizeBytes = sz
						m.ws.Report.Entries[i].SizeExact = true
					} else if sz > m.ws.Report.Entries[i].SizeBytes {
						// 截断测算仅作为下界估算：绝不标为精确值，也绝不向下覆盖更大的已有估算
						m.ws.Report.Entries[i].SizeBytes = sz
					}
					m.ws.Report.Summary = softwaremgr.ComputeSummary(m.ws.Report.Entries)
					m.ws.dataRev.Bump()
					break
				}
			}
		})
	}()
}

func (m *Module) reconcileSelectionLocked() {
	if len(m.ws.CheckedIDs) > 0 {
		valid := make(map[string]bool, len(m.ws.Report.Entries))
		for _, e := range m.ws.Report.Entries {
			valid[e.ID] = true
		}
		for id := range m.ws.CheckedIDs {
			if !valid[id] {
				delete(m.ws.CheckedIDs, id)
			}
		}
	}
	if m.ws.SelectedID != "" {
		if _, ok := m.findEntryByID(m.ws.SelectedID); !ok {
			m.ws.SelectedID = ""
			m.ws.DetailOpen = false
		}
	}
}

func (m *Module) toggleChecked(id string) {
	m.ws.checkedRev.Bump()
	if m.ws.CheckedIDs == nil {
		m.ws.CheckedIDs = make(map[string]bool, 16)
	}
	if m.ws.CheckedIDs[id] {
		delete(m.ws.CheckedIDs, id)
	} else {
		m.ws.CheckedIDs[id] = true
	}
	m.listRev.Bump()
	m.headerRev.Bump()
}

func (m *Module) selectAllVisible() {
	m.ws.checkedRev.Bump()
	vis := m.filteredEntries()
	if m.ws.CheckedIDs == nil {
		m.ws.CheckedIDs = make(map[string]bool, len(vis))
	}
	allSelected := len(vis) > 0
	for _, e := range vis {
		if e.IsProtected {
			continue
		}
		if !m.ws.CheckedIDs[e.ID] {
			allSelected = false
			break
		}
	}
	if allSelected {
		for _, e := range vis {
			delete(m.ws.CheckedIDs, e.ID)
		}
		m.listRev.Bump()
		m.headerRev.Bump()
		return
	}
	for _, e := range vis {
		if !e.IsProtected {
			m.ws.CheckedIDs[e.ID] = true
		}
	}
	m.listRev.Bump()
	m.headerRev.Bump()
}

func (m *Module) clearSelection() {
	m.ws.checkedRev.Bump()
	clear(m.ws.CheckedIDs)
	m.listRev.Bump()
	m.headerRev.Bump()
}

func (m *Module) checkedEntries() ([]softwaremgr.SoftwareEntry, int64) {
	if len(m.ws.CheckedIDs) == 0 {
		return nil, 0
	}
	value := m.ws.checkedMemo.Get(checkedMemoKey{m.ws.dataRev.Value(), m.ws.checkedRev.Value()}, func() checkedSoftware {
		var out checkedSoftware
		for _, entry := range m.ws.Report.Entries {
			if m.ws.CheckedIDs[entry.ID] && !entry.IsProtected {
				out.entries = append(out.entries, entry)
				out.bytes += max(int64(0), entry.SizeBytes)
			}
		}
		return out
	})
	return value.entries, value.bytes
}

func (m *Module) sourceCounts() [5]int {
	return m.ws.countsMemo.Get(sourceCountKey{m.ws.dataRev.Value(), m.ws.ShowSystem}, func() [5]int {
		var counts [5]int
		for _, entry := range m.ws.Report.Entries {
			if entry.IsOrphaned {
				counts[4]++
			}
			if !m.ws.ShowSystem && (entry.IsSystemComponent || entry.IsUpdate) {
				continue
			}
			counts[0]++
			if entry.Source == softwaremgr.SourceAppX {
				counts[2]++
			} else {
				counts[1]++
			}
			if entry.WingetID != "" {
				counts[3]++
			}
		}
		return counts
	})
}

func (m *Module) allVisibleChecked() bool {
	return m.ws.headerMemo.Get(selectionHeaderKey{m.visibleKey(), m.ws.checkedRev.Value()}, func() bool {
		count := 0
		for _, entry := range m.filteredEntries() {
			if entry.IsProtected {
				continue
			}
			count++
			if !m.ws.CheckedIDs[entry.ID] {
				return false
			}
		}
		return count > 0
	})
}

func (m *Module) setSort(field softwaremgr.SortField) {
	if m.ws.SortBy == field {
		m.ws.SortAsc = !m.ws.SortAsc
	} else {
		m.ws.SortBy = field
		m.ws.SortAsc = field == softwaremgr.SortByName || field == softwaremgr.SortByPublisher
	}
	m.ws.rev.Bump()
	m.listRev.Bump()
	m.headerRev.Bump()
}

// --- 图标懒提取与解码缓存 ---

func (m *Module) lookupOrScheduleAppIcon(iconSpec string) ui.ImageSource {
	if iconSpec == "" || m.isDemo() || m.disableDesktop() || m.ws.iconCache == nil {
		return nil
	}
	m.ws.iconMu.RLock()
	img := m.ws.decodedIcons[iconSpec]
	m.ws.iconMu.RUnlock()
	if img != nil {
		return img
	}
	if pngBytes, ok := m.ws.iconCache.GetOrSchedule(iconSpec, func(spec string, raw []byte) {
		decoded, err := ui.DecodeImage(raw)
		if err != nil || decoded == nil {
			return
		}
		m.ws.iconMu.Lock()
		if m.ws.decodedIcons == nil {
			m.ws.decodedIcons = make(map[string]ui.ImageSource, 64)
		}
		m.ws.decodedIcons[spec] = decoded
		m.ws.iconMu.Unlock()
		m.bumpIconsUI()
	}); ok && len(pngBytes) > 0 {
		if decoded, err := ui.DecodeImage(pngBytes); err == nil && decoded != nil {
			m.ws.iconMu.Lock()
			m.ws.decodedIcons[iconSpec] = decoded
			m.ws.iconMu.Unlock()
			return decoded
		}
	}
	return nil
}

// lookupOrScheduleAppXLogo 在系统/框架 AppX 条目首次被渲染到屏幕时按需异步解析 Logo 文件路径并解码缓存，零主线程磁盘 I/O。
func (m *Module) lookupOrScheduleAppXLogo(it softwaremgr.SoftwareEntry) ui.ImageSource {
	if it.Source != softwaremgr.SourceAppX || it.InstallLocation == "" || it.AppXLogoRel == "" ||
		m.isDemo() || m.disableDesktop() || m.ws.iconCache == nil {
		return nil
	}
	m.ws.appXLogoMu.Lock()
	if m.ws.appXLogoResolved == nil {
		m.ws.appXLogoResolved = make(map[string]string, 64)
	}
	if m.ws.appXLogoPending == nil {
		m.ws.appXLogoPending = make(map[string]bool, 16)
	}
	if resolved, ok := m.ws.appXLogoResolved[it.ID]; ok {
		m.ws.appXLogoMu.Unlock()
		if resolved == "" {
			return nil
		}
		return m.lookupOrScheduleAppIcon(resolved)
	}
	if m.ws.appXLogoPending[it.ID] {
		m.ws.appXLogoMu.Unlock()
		return nil
	}
	m.ws.appXLogoPending[it.ID] = true
	sem := m.ws.appXLogoSem
	m.ws.appXLogoMu.Unlock()

	id := it.ID
	installDir := it.InstallLocation
	relLogo := it.AppXLogoRel
	go func() {
		if sem != nil {
			sem <- struct{}{}
			defer func() { <-sem }()
		}
		resolved := softwaremgr.ResolveAppXLogo(installDir, relLogo)
		m.ws.appXLogoMu.Lock()
		m.ws.appXLogoResolved[id] = resolved
		delete(m.ws.appXLogoPending, id)
		m.ws.appXLogoMu.Unlock()
		if resolved != "" {
			// 直接在后台预触发图标缓存提取，避免 UI 二次重绘
			m.lookupOrScheduleAppIcon(resolved)
			m.bumpIconsUI()
		}
	}()
	return nil
}

// --- 单软件卸载流程 ---

func (m *Module) OpenUninstallModal(entry softwaremgr.SoftwareEntry, preferQuiet bool) {
	mode := softwaremgr.UninstallStandard
	if entry.Source == softwaremgr.SourceAppX {
		mode = softwaremgr.UninstallAppX
	} else if preferQuiet && softwaremgr.SupportsQuietUninstall(entry) {
		mode = softwaremgr.UninstallQuiet
	}
	m.ws.UninstallModal = uninstallModalState{
		Open:             true,
		Entry:            entry,
		Mode:             mode,
		ScanLeftoverNext: true,
	}
	m.modalRev.Bump()
}

func (m *Module) StartSingleUninstallAsync() {
	um := &m.ws.UninstallModal
	if um.Running || um.Entry.IsProtected {
		return
	}
	entry := um.Entry
	mode := um.Mode
	scanNext := um.ScanLeftoverNext

	if m.isDemo() {
		um.Running = false
		um.Done = true
		um.Result = softwaremgr.UninstallResult{
			AppID:     entry.ID,
			AppName:   entry.DisplayName,
			Mode:      mode,
			Command:   softwaremgr.BuildUninstallPlan(entry, mode).DisplayCommand,
			ElapsedMs: 620,
		}
		m.removeDemoEntry(entry.ID)
		m.toast(i18n.T("t_software_toast_uninstalled"), entry.DisplayName, "success")
		if scanNext {
			um.Open = false
			m.OpenLeftoverScanModal(entry)
		}
		m.modalRev.Bump()
		m.headerRev.Bump()
		m.listRev.Bump()
		m.detailRev.Bump()
		uikit.BumpChrome()
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	um.cancel = cancel
	um.Running = true
	um.Done = false
	um.Result = softwaremgr.UninstallResult{}
	m.modalRev.Bump()
	uikit.BumpChrome()
	svc := m.ws.Service

	go func() {
		res := svc.Uninstall(ctx, entry, mode)
		cancel()
		m.updateUI(func() {
			m.ws.UninstallModal.Running = false
			m.ws.UninstallModal.Done = true
			m.ws.UninstallModal.Result = res
			m.ws.UninstallModal.cancel = nil

			ok := res.Error == "" && !res.Cancelled && !res.StillRegistered
			m.recordChange("uninstall", entry.DisplayName, res.Command, ok)

			if res.Cancelled {
				m.toast(i18n.T("t_software_toast_uninstall_cancelled"), entry.DisplayName, "info")
				return
			}
			if res.Error != "" {
				m.toast(i18n.T("t_software_toast_uninstall_failed"), res.Error, "error")
				return
			}
			if res.StillRegistered {
				// 软件仍存在于注册表/AppX 中：绝不误报卸载成功，也严禁自动进入残留清理破坏仍在使用的软件
				m.toast(i18n.T("t_software_toast_still_registered"), entry.DisplayName, "warning")
				m.scanAllAsync(true, false)
				return
			}

			// 已确认注销，从当前列表立即移除并触发轻量刷新
			m.removeEntryFromMemoryLocked(entry.ID)
			m.toast(i18n.T("t_software_toast_uninstalled"), entry.DisplayName, "success")
			m.scanAllAsync(true, false)

			if scanNext {
				m.ws.UninstallModal.Open = false
				m.OpenLeftoverScanModal(entry)
			}
		})
	}()
}

// --- 深度残留扫描与安全清理 ---

func (m *Module) OpenLeftoverScanModal(target softwaremgr.SoftwareEntry) {
	m.ws.LeftoverModal = leftoverModalState{
		Open:       true,
		Target:     target,
		Scanning:   true,
		FilterConf: "all",
	}
	if m.isDemo() {
		m.ws.LeftoverModal.Scanning = false
		m.ws.LeftoverModal.ScanResult = buildDemoLeftovers(target)
		m.modalRev.Bump()
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	m.ws.LeftoverModal.cancel = cancel
	m.modalRev.Bump()
	remaining := append([]softwaremgr.SoftwareEntry(nil), m.ws.Report.Entries...)
	svc := m.ws.Service

	go func() {
		res := svc.ScanLeftovers(ctx, target, remaining)
		cancel()
		m.updateUI(func() {
			m.ws.LeftoverModal.Scanning = false
			m.ws.LeftoverModal.ScanResult = res
			m.ws.LeftoverModal.cancel = nil
		})
	}()
}

func (m *Module) OpenBatchLeftoverScanModal(targets []softwaremgr.SoftwareEntry) {
	if len(targets) == 0 {
		return
	}
	if len(targets) == 1 {
		m.OpenLeftoverScanModal(targets[0])
		return
	}
	m.ws.LeftoverModal = leftoverModalState{
		Open:       true,
		Target:     softwaremgr.SoftwareEntry{DisplayName: i18n.Tn("t_software_batch_leftover_target", len(targets), nil)},
		BatchApps:  targets,
		Scanning:   true,
		FilterConf: "all",
	}
	if m.isDemo() {
		merged := softwaremgr.LeftoverScanResult{AppName: m.ws.LeftoverModal.Target.DisplayName}
		for _, t := range targets {
			sub := buildDemoLeftovers(t)
			merged.Items = append(merged.Items, sub.Items...)
		}
		m.ws.LeftoverModal.Scanning = false
		m.ws.LeftoverModal.ScanResult = softwaremgr.FinalizeLeftoverScan(merged)
		m.modalRev.Bump()
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	m.ws.LeftoverModal.cancel = cancel
	m.modalRev.Bump()
	remaining := append([]softwaremgr.SoftwareEntry(nil), m.ws.Report.Entries...)
	targetsCopy := append([]softwaremgr.SoftwareEntry(nil), targets...)
	batchTitle := m.ws.LeftoverModal.Target.DisplayName
	stillInstalledWarning := i18n.T("t_software_un_still_registered_warn")
	svc := m.ws.Service

	go func() {
		start := time.Now()
		merged := softwaremgr.LeftoverScanResult{
			AppName:   batchTitle,
			ScannedAt: start,
		}
		var scanWarnings []string
		subResults := svc.ScanLeftoversBatch(ctx, targetsCopy, remaining)
		for i, sub := range subResults {
			appName := sub.AppName
			if appName == "" && i < len(targetsCopy) {
				appName = targetsCopy[i].DisplayName
			}
			if sub.Error != "" {
				scanWarnings = append(scanWarnings, appName+": "+sub.Error)
			} else if sub.TargetStillInstalled {
				scanWarnings = append(scanWarnings, appName+": "+stillInstalledWarning)
			}
			merged.Items = append(merged.Items, sub.Items...)
		}
		merged.Error = strings.Join(scanWarnings, "\n")
		merged.ElapsedMs = time.Since(start).Milliseconds()
		final := softwaremgr.FinalizeLeftoverScan(merged)
		cancel()
		m.updateUI(func() {
			m.ws.LeftoverModal.Scanning = false
			m.ws.LeftoverModal.ScanResult = final
			m.ws.LeftoverModal.cancel = nil
		})
	}()
}

func (m *Module) CleanSelectedLeftoversAsync() {
	lm := &m.ws.LeftoverModal
	if lm.Cleaning || lm.Scanning {
		return
	}
	items := append([]softwaremgr.SoftwareEntry(nil), lm.BatchApps...)
	_ = items
	selectedCopy := append([]softwaremgr.LeftoverItem(nil), lm.ScanResult.Items...)
	selectedCnt := 0
	for _, it := range selectedCopy {
		if it.Selected && !it.Protected {
			selectedCnt++
		}
	}
	if selectedCnt == 0 {
		m.toast(i18n.T("t_software_toast_no_leftover_selected"), "", "info")
		return
	}

	if m.isDemo() {
		var reclaimed int64
		kept := make([]softwaremgr.LeftoverItem, 0, len(lm.ScanResult.Items))
		for _, it := range lm.ScanResult.Items {
			if it.Selected && !it.Protected {
				reclaimed += max(int64(0), it.SizeBytes)
			} else {
				kept = append(kept, it)
			}
		}
		lm.ScanResult.Items = kept
		lm.ScanResult = softwaremgr.FinalizeLeftoverScan(lm.ScanResult)
		lm.CleanDone = true
		lm.CleanRes = softwaremgr.CleanupResult{
			RemovedCount:   selectedCnt,
			ReclaimedBytes: reclaimed,
		}
		m.toast(i18n.T("t_software_toast_leftover_cleaned"), i18n.Tf("t_software_toast_leftover_cleaned_desc", i18n.Args{
			"count": selectedCnt,
			"size":  softwaremgr.FormatBytes(reclaimed),
		}), "success")
		m.modalRev.Bump()
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	lm.cancel = cancel
	lm.Cleaning = true
	lm.CleanDone = false
	m.modalRev.Bump()
	svc := m.ws.Service
	targetName := lm.Target.DisplayName

	go func() {
		res := svc.CleanLeftovers(ctx, selectedCopy)
		cancel()
		m.updateUI(func() {
			m.ws.LeftoverModal.Cleaning = false
			m.ws.LeftoverModal.CleanDone = true
			m.ws.LeftoverModal.CleanRes = res
			m.ws.LeftoverModal.cancel = nil

			// 严格仅移除确已成功清理的 RemovedIDs，所有失败项、未勾选或超时未执行条目全部保留供重试
			removedSet := make(map[string]bool, len(res.RemovedIDs))
			for _, id := range res.RemovedIDs {
				removedSet[id] = true
			}
			var remaining []softwaremgr.LeftoverItem
			for _, it := range m.ws.LeftoverModal.ScanResult.Items {
				if !removedSet[it.ID] {
					remaining = append(remaining, it)
				}
			}
			m.ws.LeftoverModal.ScanResult.Items = remaining
			m.ws.LeftoverModal.ScanResult = softwaremgr.FinalizeLeftoverScan(m.ws.LeftoverModal.ScanResult)

			m.recordChange("clean_leftovers", targetName, fmt.Sprintf("removed=%d failed=%d bytes=%d", res.RemovedCount, res.FailedCount, res.ReclaimedBytes), res.FailedCount == 0)
			if res.FailedCount > 0 {
				m.toast(i18n.T("t_software_toast_leftover_partial"), i18n.Tf("t_software_toast_leftover_partial_desc", i18n.Args{
					"ok":   res.RemovedCount,
					"fail": res.FailedCount,
				}), "warning")
			} else if res.RemovedCount > 0 {
				m.toast(i18n.T("t_software_toast_leftover_cleaned"), i18n.Tf("t_software_toast_leftover_cleaned_desc", i18n.Args{
					"count": res.RemovedCount,
					"size":  softwaremgr.FormatBytes(res.ReclaimedBytes),
				}), "success")
			}
			m.scanAllAsync(true, false)
		})
	}()
}

// RequestUnlockLockedPath 联动宿主 filelock 解锁被进程占用的残留文件/目录，并在解锁后经主线程安全重试清理（零并发竞争）。
func (m *Module) RequestUnlockLockedPath(path string) {
	if m.host == nil || strings.TrimSpace(path) == "" {
		return
	}
	m.host.OpenFileLock(host.FileLockSpec{
		Path:       path,
		Operation:  i18n.T("t_software_leftover_title"),
		RetryLabel: i18n.T("t_software_leftover_btn_retry_clean"),
		RetryAction: func() error {
			m.updateUI(func() {
				m.CleanSelectedLeftoversAsync()
			})
			return nil
		},
	})
}

// --- 失效孤儿卸载项强制移除 ---

func (m *Module) RequestRemoveOrphanKey(entry softwaremgr.SoftwareEntry) {
	if m.host == nil || entry.IsProtected || !entry.HasWin32Registry() {
		return
	}
	m.host.Confirm(host.ConfirmSpec{
		Title:        i18n.T("t_software_orphan_confirm_title"),
		Message:      i18n.Tf("t_software_orphan_confirm_msg", i18n.Args{"name": entry.DisplayName}),
		Details:      entry.FullRegistryPath(),
		ConfirmLabel: i18n.T("t_software_btn_remove_orphan"),
		Danger:       true,
		OnConfirm: func() {
			m.removeOrphanKeyAsync(entry)
		},
	})
}

func (m *Module) removeOrphanKeyAsync(entry softwaremgr.SoftwareEntry) {
	if m.isDemo() {
		m.removeDemoEntry(entry.ID)
		m.toast(i18n.T("t_software_toast_orphan_removed"), entry.DisplayName, "success")
		return
	}
	svc := m.ws.Service
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		backupPath, err := svc.RemoveOrphanKey(ctx, entry)
		m.updateUI(func() {
			if err != nil {
				m.recordChange("remove_orphan", entry.DisplayName, err.Error(), false)
				m.toast(i18n.T("t_software_toast_orphan_failed"), err.Error(), "error")
				return
			}
			m.removeEntryFromMemoryLocked(entry.ID)
			m.recordChange("remove_orphan", entry.DisplayName, backupPath, true)
			m.toast(i18n.T("t_software_toast_orphan_removed"), entry.DisplayName, "success")
		})
	}()
}

// --- 批量队列卸载 ---

func (m *Module) OpenBatchModal(preferQuiet bool) {
	entries, _ := m.checkedEntries()
	if len(entries) == 0 {
		m.toast(i18n.T("t_software_toast_batch_empty"), "", "info")
		return
	}
	rows := make([]batchQueueRow, len(entries))
	for i, e := range entries {
		rows[i] = batchQueueRow{Entry: e, Status: "pending"}
	}
	m.ws.BatchModal = batchModalState{
		Open:             true,
		PreferQuiet:      preferQuiet,
		ScanLeftoverNext: true,
		Rows:             rows,
	}
	m.modalRev.Bump()
}

// RequestStopRemainingBatch 仅优雅中止尚未开始的后续队列项，绝不强行打断当前正在执行的卸载进程。
func (m *Module) RequestStopRemainingBatch() {
	bm := &m.ws.BatchModal
	if !bm.Running {
		return
	}
	bm.StopRequested = true
	if bm.stopRemaining != nil {
		bm.stopRemaining.Store(true)
	}
	m.modalRev.Bump()
}

func (m *Module) StartBatchUninstallAsync() {
	bm := &m.ws.BatchModal
	if bm.Running || len(bm.Rows) == 0 {
		return
	}
	preferQuiet := bm.PreferQuiet
	scanNext := bm.ScanLeftoverNext

	if m.isDemo() {
		completed := make([]softwaremgr.SoftwareEntry, 0, len(bm.Rows))
		for i := range bm.Rows {
			bm.Rows[i].Status = "done"
			completed = append(completed, bm.Rows[i].Entry)
			m.removeDemoEntry(bm.Rows[i].Entry.ID)
		}
		bm.Done = true
		m.clearSelection()
		m.toast(i18n.T("t_software_toast_batch_done"), i18n.Tn("t_software_toast_batch_done_count", len(completed), nil), "success")
		if scanNext && len(completed) > 0 {
			bm.Open = false
			m.OpenBatchLeftoverScanModal(completed)
		}
		m.modalRev.Bump()
		m.headerRev.Bump()
		m.listRev.Bump()
		m.detailRev.Bump()
		uikit.BumpChrome()
		return
	}

	ctx, hardCancel := context.WithCancel(context.Background())
	stopFlag := &atomic.Bool{}
	bm.hardCancel = hardCancel
	bm.stopRemaining = stopFlag
	bm.StopRequested = false
	bm.Running = true
	bm.Done = false
	bm.CurrentIdx = 0
	rowsSnapshot := append([]batchQueueRow(nil), bm.Rows...)
	svc := m.ws.Service

	go func() {
		defer hardCancel()
		var completedApps []softwaremgr.SoftwareEntry
		for i, r := range rowsSnapshot {
			if stopFlag.Load() || ctx.Err() != nil {
				startIdx := i
				m.updateUI(func() {
					for j := startIdx; j < len(m.ws.BatchModal.Rows); j++ {
						if m.ws.BatchModal.Rows[j].Status == "pending" {
							m.ws.BatchModal.Rows[j].Status = "cancelled"
						}
					}
				})
				break
			}
			idx := i
			m.updateUI(func() {
				m.ws.BatchModal.CurrentIdx = idx
				if idx < len(m.ws.BatchModal.Rows) {
					m.ws.BatchModal.Rows[idx].Status = "running"
				}
			})

			mode := softwaremgr.UninstallStandard
			if r.Entry.Source == softwaremgr.SourceAppX {
				mode = softwaremgr.UninstallAppX
			} else if preferQuiet && softwaremgr.SupportsQuietUninstall(r.Entry) {
				mode = softwaremgr.UninstallQuiet
			}

			// 单项超时上下文仅绑定 hardCancel（Shutdown），不会被“中止剩余队列”强杀当前卸载
			itemCtx, itemCancel := context.WithTimeout(ctx, 8*time.Minute)
			res := svc.Uninstall(itemCtx, r.Entry, mode)
			itemCancel()

			if res.Error == "" && !res.Cancelled && !res.StillRegistered {
				completedApps = append(completedApps, r.Entry)
			}

			m.updateUI(func() {
				if idx < len(m.ws.BatchModal.Rows) {
					switch {
					case res.Cancelled:
						m.ws.BatchModal.Rows[idx].Status = "cancelled"
					case res.Error != "":
						m.ws.BatchModal.Rows[idx].Status = "failed"
						m.ws.BatchModal.Rows[idx].ErrMsg = res.Error
					case res.StillRegistered:
						m.ws.BatchModal.Rows[idx].Status = "still_installed"
					default:
						m.ws.BatchModal.Rows[idx].Status = "done"
						m.removeEntryFromMemoryLocked(r.Entry.ID)
					}
				}
				m.recordChange("batch_uninstall", r.Entry.DisplayName, res.Command, res.Error == "" && !res.Cancelled && !res.StillRegistered)
			})
		}

		// 在 defer hardCancel() 执行之前快照取消状态与已完成清单，避免异步 UI 回调误读已取消的 ctx.Err()
		batchAborted := stopFlag.Load() || ctx.Err() != nil
		completedCopy := append([]softwaremgr.SoftwareEntry(nil), completedApps...)

		m.updateUI(func() {
			m.ws.BatchModal.Running = false
			m.ws.BatchModal.StopRequested = false
			m.ws.BatchModal.Done = true
			m.ws.BatchModal.hardCancel = nil
			m.ws.BatchModal.stopRemaining = nil
			m.clearSelection()
			m.scanAllAsync(true, false)
			m.toast(i18n.T("t_software_toast_batch_done"), i18n.Tn("t_software_toast_batch_done_count", len(completedCopy), nil), "success")
			if scanNext && len(completedCopy) > 0 && !batchAborted {
				m.ws.BatchModal.Open = false
				m.OpenBatchLeftoverScanModal(completedCopy)
			}
		})
	}()
}

// --- 快捷动作与跨模块联动 ---

func (m *Module) OpenInstallDirAction(entry softwaremgr.SoftwareEntry) {
	if strings.TrimSpace(entry.InstallLocation) == "" {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_software_btn_open_dir"), entry.InstallLocation, "info")
		return
	}
	if err := m.ws.Service.OpenInstallLocation(entry.InstallLocation); err != nil {
		m.toast(i18n.T("t_software_toast_action_failed"), err.Error(), "error")
	}
}

func (m *Module) OpenRegeditAction(entry softwaremgr.SoftwareEntry) {
	if !entry.HasWin32Registry() {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_software_btn_open_reg"), entry.FullRegistryPath(), "info")
		return
	}
	if err := m.ws.Service.OpenRegistryKey(entry); err != nil {
		m.toast(i18n.T("t_software_toast_action_failed"), err.Error(), "error")
	}
}

func (m *Module) OpenWebsiteAction(entry softwaremgr.SoftwareEntry) {
	u := entry.WebsiteURL()
	if u == "" {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_software_btn_open_web"), u, "info")
		return
	}
	if err := m.ws.Service.OpenWebsite(u); err != nil {
		m.toast(i18n.T("t_software_toast_action_failed"), err.Error(), "error")
	}
}

// AnalyzeInDiskLens 零耦合跳转到空间分析模块直接定位分析该软件安装目录。
func (m *Module) AnalyzeInDiskLens(entry softwaremgr.SoftwareEntry) {
	if m.host == nil || strings.TrimSpace(entry.InstallLocation) == "" {
		return
	}
	m.host.Navigate(host.ModuleDisk, entry.InstallLocation)
}

// --- 导出软件清单 ---

func (m *Module) OpenExportModal() {
	m.ws.ExportModal = exportModalState{
		Open:     true,
		Format:   softwaremgr.ExportCSV,
		ScopeAll: false,
	}
	m.modalRev.Bump()
}

func (m *Module) exportTargetEntries() []softwaremgr.SoftwareEntry {
	if m.ws.ExportModal.ScopeAll {
		return m.ws.Report.Entries
	}
	return m.filteredEntries()
}

func (m *Module) CopyExportedList() {
	entries := m.exportTargetEntries()
	raw, err := softwaremgr.ExportEntries(entries, m.ws.ExportModal.Format)
	if err != nil {
		m.ws.ExportModal.ErrMsg = err.Error()
		m.modalRev.Bump()
		return
	}
	m.copyText(i18n.T("t_software_export_title"), string(raw))
	m.ws.ExportModal.Open = false
	m.modalRev.Bump()
}

func (m *Module) SaveExportedListFile() {
	if m.ws.ExportModal.Busy {
		return
	}
	entries := m.exportTargetEntries()
	format := m.ws.ExportModal.Format
	raw, err := softwaremgr.ExportEntries(entries, format)
	if err != nil {
		m.ws.ExportModal.ErrMsg = err.Error()
		return
	}
	ext := "csv"
	switch format {
	case softwaremgr.ExportJSON:
		ext = "json"
	case softwaremgr.ExportMarkdown:
		ext = "md"
	}
	defName := fmt.Sprintf("installed_software_%s.%s", time.Now().Format("20060102_150405"), ext)
	if m.isDemo() || m.disableDesktop() || m.window() == nil {
		m.ws.ExportModal.SavedPath = defName
		m.toast(i18n.T("t_software_toast_exported"), defName, "success")
		return
	}
	parent := m.window()
	title := i18n.T("t_software_export_title")
	defDir := ""
	if home, herr := os.UserHomeDir(); herr == nil {
		defDir = filepath.Join(home, "Desktop")
	}
	defPath := defName
	if defDir != "" {
		defPath = filepath.Join(defDir, defName)
	}
	m.ws.ExportModal.Busy = true
	go func() {
		dst, serr := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:            parent,
			Title:             title,
			DefaultPath:       defPath,
			Filters:           []mygo.FileFilter{{Name: strings.ToUpper(ext), Extensions: []string{ext}}},
			CreateDirectories: true,
		})
		if serr != nil || strings.TrimSpace(dst) == "" {
			m.updateUI(func() {
				m.ws.ExportModal.Busy = false
			})
			return
		}
		outPath := dst
		if filepath.Ext(outPath) == "" {
			outPath += "." + ext
		}
		werr := os.WriteFile(outPath, raw, 0o644)
		m.updateUI(func() {
			m.ws.ExportModal.Busy = false
			if werr != nil {
				m.ws.ExportModal.ErrMsg = werr.Error()
				return
			}
			m.ws.ExportModal.SavedPath = outPath
			m.ws.ExportModal.ErrMsg = ""
			m.toast(i18n.T("t_software_toast_exported"), outPath, "success")
		})
	}()
}

func (m *Module) removeEntryFromMemoryLocked(id string) {
	kept := make([]softwaremgr.SoftwareEntry, 0, len(m.ws.Report.Entries))
	for _, e := range m.ws.Report.Entries {
		if e.ID != id {
			kept = append(kept, e)
		}
	}
	m.ws.Report.Entries = kept
	m.ws.Report.Summary = softwaremgr.ComputeSummary(kept)
	delete(m.ws.CheckedIDs, id)
	if m.ws.SelectedID == id {
		m.ws.SelectedID = ""
		m.ws.DetailOpen = false
	}
	m.ws.dataRev.Bump()
}

func (m *Module) cancelRunningOps() {
	m.ws.scanRunner.Cancel()
	m.ws.wgRunner.Cancel()
	m.ws.sizeRunner.Cancel()
	if m.ws.UninstallModal.cancel != nil {
		m.ws.UninstallModal.cancel()
	}
	if m.ws.LeftoverModal.cancel != nil {
		m.ws.LeftoverModal.cancel()
	}
	if m.ws.BatchModal.stopRemaining != nil {
		m.ws.BatchModal.stopRemaining.Store(true)
	}
	if m.ws.BatchModal.hardCancel != nil {
		m.ws.BatchModal.hardCancel()
	}
	m.ws.ScanningFast = false
	m.ws.ScanningAppX = false
	m.ws.SyncingWinGet = false
	m.ws.UninstallModal.Running = false
	m.ws.LeftoverModal.Scanning = false
	m.ws.LeftoverModal.Cleaning = false
	m.ws.BatchModal.Running = false
	m.ws.BatchModal.StopRequested = false
}
