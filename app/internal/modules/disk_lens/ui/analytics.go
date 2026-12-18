package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	disklens "agent_deck/internal/modules/disk_lens"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// diskAnalyticsState 承载空间分析进阶能力（重复大文件 / 扩展名聚合 / 空间增长 Diff / 报告导出 / 主动查锁栏）状态。
type diskAnalyticsState struct {
	DiskDupTree      *disklens.ScanTree
	DiskDupScanGen   uint64
	DiskDupWSGen     uint64
	DiskDupTreeID    string
	DiskDupTreeRev   uint64
	DiskDupMinBytes  int64
	DiskDupScanning  bool
	DiskDupScanned   bool
	DiskDupGroups    []disklens.DuplicateGroup
	DiskDupErr       string
	DiskDupRunner    uistore.LatestRunner
	findDuplicatesFn func(context.Context, *disklens.ScanTree, int64, int) ([]disklens.DuplicateGroup, error)

	DiskExtTree      *disklens.ScanTree
	DiskExtScanGen   uint64
	DiskExtWSGen     uint64
	DiskExtTreeID    string
	DiskExtTreeRev   uint64
	DiskExtComputing bool
	DiskExtItems     []disklens.ExtBreakdown
	DiskExtRunner    uistore.LatestRunner

	DiskGrowthTree       *disklens.ScanTree
	DiskGrowthScanGen    uint64
	DiskGrowthWSGen      uint64
	DiskGrowthTrackedKey string
	DiskGrowthTargetID   string
	DiskGrowthLoading    bool
	DiskGrowthReport     disklens.GrowthDiffReport
	DiskGrowthRunner     uistore.LatestRunner

	DiskExportBusy    bool
	DiskLockPanelOpen bool
	DiskLockPathDraft string
}

func (m *Module) ensureAnalytics() *diskAnalyticsState {
	if m.analytics.DiskDupMinBytes <= 0 {
		m.analytics.DiskDupMinBytes = 1 << 20
	}
	return &m.analytics
}

func (m *Module) invalidateDuplicateCacheLocked() {
	st := m.ensureAnalytics()
	st.DiskDupRunner.Cancel()
	st.DiskDupTree = nil
	st.DiskDupScanGen = 0
	st.DiskDupWSGen = 0
	st.DiskDupTreeID = ""
	st.DiskDupTreeRev = 0
	st.DiskDupScanning = false
	st.DiskDupScanned = false
	st.DiskDupGroups = nil
	st.DiskDupErr = ""
}

func (m *Module) invalidateExtCacheLocked() {
	st := m.ensureAnalytics()
	st.DiskExtRunner.Cancel()
	st.DiskExtTree = nil
	st.DiskExtScanGen = 0
	st.DiskExtWSGen = 0
	st.DiskExtTreeID = ""
	st.DiskExtTreeRev = 0
	st.DiskExtComputing = false
	st.DiskExtItems = nil
}

func (m *Module) invalidateAnalyticsForTreeChangeLocked() {
	m.invalidateDuplicateCacheLocked()
	m.invalidateExtCacheLocked()
	st := m.ensureAnalytics()
	st.DiskGrowthRunner.Cancel()
	st.DiskGrowthTree = nil
	st.DiskGrowthScanGen = 0
	st.DiskGrowthWSGen = 0
	st.DiskGrowthTrackedKey = ""
	st.DiskGrowthTargetID = ""
	st.DiskGrowthLoading = false
}

func (m *Module) duplicateCacheMatchesTree(tree *disklens.ScanTree) bool {
	if tree == nil {
		return false
	}
	st := m.ensureAnalytics()
	return st.DiskDupTree == tree &&
		st.DiskDupScanGen == tree.ScanGen &&
		st.DiskDupWSGen == m.diskWS.ScanGen &&
		st.DiskDupTreeID == tree.Target.ID &&
		st.DiskDupTreeRev == tree.Revision
}

func (m *Module) extCacheMatchesTree(tree *disklens.ScanTree) bool {
	if tree == nil {
		return false
	}
	st := m.ensureAnalytics()
	return st.DiskExtTree == tree &&
		st.DiskExtScanGen == tree.ScanGen &&
		st.DiskExtWSGen == m.diskWS.ScanGen &&
		st.DiskExtTreeID == tree.Target.ID &&
		st.DiskExtTreeRev == tree.Revision
}

func (m *Module) ensureDiskExtComputed(tree *disklens.ScanTree) {
	if tree == nil || len(tree.Nodes) == 0 {
		return
	}
	st := m.ensureAnalytics()
	if m.extCacheMatchesTree(tree) && (len(st.DiskExtItems) > 0 || st.DiskExtComputing) {
		return
	}
	m.invalidateExtCacheLocked()
	st.DiskExtTree = tree
	st.DiskExtScanGen = tree.ScanGen
	st.DiskExtWSGen = m.diskWS.ScanGen
	st.DiskExtTreeID = tree.Target.ID
	st.DiskExtTreeRev = tree.Revision
	if m.isDemo() {
		st.DiskExtComputing = false
		st.DiskExtItems = disklens.AggregateByExtension(tree, 30)
		return
	}
	st.DiskExtComputing = true
	treeRef := tree
	treeScanGen := tree.ScanGen
	wsScanGen := m.diskWS.ScanGen
	treeRev := tree.Revision
	uistore.RunLatest(
		&st.DiskExtRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) []disklens.ExtBreakdown {
			return disklens.AggregateByExtensionContext(ctx, treeRef, 30)
		},
		func(items []disklens.ExtBreakdown) {
			if m.diskWS.ActiveTree != treeRef || treeRef.ScanGen != treeScanGen || m.diskWS.ScanGen != wsScanGen || treeRef.Revision != treeRev || !m.extCacheMatchesTree(treeRef) {
				return
			}
			st.DiskExtComputing = false
			st.DiskExtItems = items
			m.analyticsRev.Bump()
		},
	)
}

func (m *Module) ensureDiskDuplicatesLoaded(tree *disklens.ScanTree) {
	if tree == nil || len(tree.Nodes) == 0 {
		return
	}
	st := m.ensureAnalytics()
	if m.duplicateCacheMatchesTree(tree) && (st.DiskDupScanned || st.DiskDupScanning) {
		return
	}
	m.invalidateDuplicateCacheLocked()
	m.RunDuplicateScanAsync(tree)
}

// RunDuplicateScanAsync 在后台扫描当前分析树中的重复大文件并按浪费字节数排序。
func (m *Module) RunDuplicateScanAsync(tree *disklens.ScanTree) {
	if tree == nil || len(tree.Nodes) == 0 {
		return
	}
	st := m.ensureAnalytics()
	st.DiskDupTree = tree
	st.DiskDupScanGen = tree.ScanGen
	st.DiskDupWSGen = m.diskWS.ScanGen
	st.DiskDupTreeID = tree.Target.ID
	st.DiskDupTreeRev = tree.Revision
	st.DiskDupGroups = nil
	st.DiskDupErr = ""

	if m.isDemo() {
		st.DiskDupScanning = false
		st.DiskDupScanned = true
		st.DiskDupGroups = buildDemoDuplicateGroups(tree)
		return
	}

	st.DiskDupScanning = true
	st.DiskDupScanned = false
	minBytes := st.DiskDupMinBytes
	treeRef := tree
	treeScanGen := tree.ScanGen
	wsScanGen := m.diskWS.ScanGen
	treeRev := tree.Revision
	findFn := st.findDuplicatesFn
	if findFn == nil {
		findFn = disklens.FindDuplicateFiles
	}
	type dupRes struct {
		groups []disklens.DuplicateGroup
		err    error
	}
	uistore.RunLatest(
		&st.DiskDupRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) dupRes {
			groups, err := findFn(ctx, treeRef, minBytes, 200)
			return dupRes{groups: groups, err: err}
		},
		func(res dupRes) {
			if m.diskWS.ActiveTree != treeRef || treeRef.ScanGen != treeScanGen || m.diskWS.ScanGen != wsScanGen || treeRef.Revision != treeRev || !m.duplicateCacheMatchesTree(treeRef) {
				return
			}
			st.DiskDupScanning = false
			st.DiskDupScanned = true
			st.DiskDupGroups = res.groups
			if res.err != nil && res.err != context.Canceled {
				st.DiskDupErr = res.err.Error()
			}
			m.analyticsRev.Bump()
		},
	)
}

func (m *Module) verifyDuplicateFileAction(expectedTree *disklens.ScanTree, expectedTreeGen, expectedWSGen uint64, f disklens.DuplicateFile) (*disklens.ScanTree, bool) {
	cur := m.diskWS.ActiveTree
	if cur == nil || expectedTree == nil || cur != expectedTree || cur.ScanGen != expectedTreeGen || m.diskWS.ScanGen != expectedWSGen || !m.duplicateCacheMatchesTree(cur) || !disklens.VerifyDuplicateFileNode(cur, f) {
		m.invalidateDuplicateCacheLocked()
		m.analyticsRev.Bump()
		m.toast(i18n.T("t_sysops_disk_dup_title"), i18n.T("t_sysops_disk_dup_stale_hint"), "warning")
		return nil, false
	}
	return cur, true
}

// LocateDuplicateFile 在校验扫描代次、活动树身份与节点路径/文件身份一致后再定位到目录树。
func (m *Module) LocateDuplicateFile(expectedTree *disklens.ScanTree, expectedTreeGen, expectedWSGen uint64, f disklens.DuplicateFile) bool {
	if _, ok := m.verifyDuplicateFileAction(expectedTree, expectedTreeGen, expectedWSGen, f); !ok {
		return false
	}
	m.LocateNodeInTree(f.NodeIdx)
	m.headerRev.Bump()
	m.contentRev.Bump()
	return true
}

// InspectDuplicateFileLock 在校验查重条目未失效后再打开文件占用检测弹窗。
func (m *Module) InspectDuplicateFileLock(expectedTree *disklens.ScanTree, expectedTreeGen, expectedWSGen uint64, f disklens.DuplicateFile) bool {
	tree, ok := m.verifyDuplicateFileAction(expectedTree, expectedTreeGen, expectedWSGen, f)
	if !ok {
		return false
	}
	lockPath := tree.FullPath(f.NodeIdx)
	if tree.Target.Kind == disklens.TargetWSL && tree.Target.Distro != "" {
		lockPath = disklens.WSLPathToUNC(tree.Target.Distro, lockPath)
	}
	m.openFileLock(host.FileLockSpec{Path: lockPath, Operation: "inspect"})
	return true
}

// OpenDuplicateDeleteModal 在校验扫描代次、活动树身份与节点路径/文件身份一致后再打开回收/删除确认弹窗。
func (m *Module) OpenDuplicateDeleteModal(expectedTree *disklens.ScanTree, expectedTreeGen, expectedWSGen uint64, f disklens.DuplicateFile, permanent bool) bool {
	tree, ok := m.verifyDuplicateFileAction(expectedTree, expectedTreeGen, expectedWSGen, f)
	if !ok {
		return false
	}
	m.openDiskDeleteFromTree(tree, []uint32{f.NodeIdx}, permanent)
	m.modalRev.Bump()
	return true
}

// StopDuplicateScan 取消在途重复文件哈希扫描。
func (m *Module) StopDuplicateScan() {
	st := m.ensureAnalytics()
	st.DiskDupRunner.Cancel()
	st.DiskDupScanning = false
}

func buildDemoDuplicateGroups(tree *disklens.ScanTree) []disklens.DuplicateGroup {
	firstFile := disklens.DuplicateFile{
		Name: "qwen2.5-coder-7b.gguf",
		Path: `C:\Users\demo\.ollama\models\blobs\qwen2.5-coder-7b.gguf`,
	}
	secondFile := disklens.DuplicateFile{
		Name: "qwen2.5-coder-7b.gguf",
		Path: `C:\Users\demo\Downloads\qwen2.5-coder-7b.gguf`,
	}
	groupSize := int64(1850 * 1024 * 1024)
	if tree != nil && len(tree.TopFiles) >= 2 {
		f0 := tree.TopFiles[0]
		f1 := tree.TopFiles[1]
		if f0.NodeIdx > 0 && int(f0.NodeIdx) < len(tree.Nodes) {
			nd0 := tree.Nodes[f0.NodeIdx]
			id0, _ := tree.NodeIdentity(f0.NodeIdx)
			firstFile = disklens.DuplicateFile{
				NodeIdx:   f0.NodeIdx,
				Name:      tree.NodeName(f0.NodeIdx),
				Path:      tree.FullPath(f0.NodeIdx),
				SizeBytes: nd0.LogicalSize,
				AllocSize: nd0.AllocSize,
				ModTime:   nd0.ModTime,
				Identity:  id0,
			}
			if nd0.LogicalSize > 0 {
				groupSize = nd0.LogicalSize
			}
		}
		if f1.NodeIdx > 0 && int(f1.NodeIdx) < len(tree.Nodes) {
			nd1 := tree.Nodes[f1.NodeIdx]
			id1, _ := tree.NodeIdentity(f1.NodeIdx)
			secondFile = disklens.DuplicateFile{
				NodeIdx:   f1.NodeIdx,
				Name:      tree.NodeName(f1.NodeIdx),
				Path:      tree.FullPath(f1.NodeIdx),
				SizeBytes: nd1.LogicalSize,
				AllocSize: nd1.AllocSize,
				ModTime:   nd1.ModTime,
				Identity:  id1,
			}
		}
	}
	return []disklens.DuplicateGroup{
		{
			Hash:        "9a4f8b2c1d3e5f708192a3b4c5d6e7f89a4f8b2c1d3e5f708192a3b4c5d6e7f8",
			SizeBytes:   groupSize,
			WastedBytes: groupSize,
			Files: []disklens.DuplicateFile{
				firstFile,
				secondFile,
			},
		},
		{
			Hash:        "3b7e1c9d4a2f6081e5c3b7a9d1f4e2c83b7e1c9d4a2f6081e5c3b7a9d1f4e2c8",
			SizeBytes:   420 * 1024 * 1024,
			WastedBytes: 840 * 1024 * 1024,
			Files: []disklens.DuplicateFile{
				{Name: "sdk_bundle_v2.zip", Path: `C:\Users\demo\Downloads\sdk_bundle_v2.zip`},
				{Name: "sdk_bundle_v2.zip", Path: `C:\Users\demo\Desktop\backup\sdk_bundle_v2.zip`},
				{Name: "sdk_bundle_v2_copy.zip", Path: `C:\Temp\sdk_bundle_v2_copy.zip`},
			},
		},
	}
}

func (m *Module) ensureDiskGrowthTracked(tree *disklens.ScanTree) {
	if m.shuttingDown.Load() || tree == nil || len(tree.Nodes) == 0 {
		return
	}
	st := m.ensureAnalytics()
	trackKey := fmt.Sprintf("%s|%d|%d|%d|%d", tree.Target.ID, tree.ScanGen, m.diskWS.ScanGen, tree.ScannedAt.UnixNano(), tree.Revision)
	if st.DiskGrowthTree == tree && st.DiskGrowthScanGen == tree.ScanGen && st.DiskGrowthWSGen == m.diskWS.ScanGen && st.DiskGrowthTrackedKey == trackKey {
		return
	}
	st.DiskGrowthTree = tree
	st.DiskGrowthScanGen = tree.ScanGen
	st.DiskGrowthWSGen = m.diskWS.ScanGen
	st.DiskGrowthTrackedKey = trackKey
	st.DiskGrowthTargetID = tree.Target.ID

	if m.isDemo() {
		now := time.Now()
		rootAlloc := tree.Nodes[0].AllocSize
		st.DiskGrowthLoading = false
		st.DiskGrowthReport = disklens.GrowthDiffReport{
			HasPrevious:    true,
			PrevScannedAt:  now.Add(-48 * time.Hour),
			CurrScannedAt:  now,
			RootPrevBytes:  rootAlloc - (3*1024*1024*1024 + 450*1024*1024),
			RootCurrBytes:  rootAlloc,
			RootDeltaBytes: 3*1024*1024*1024 + 450*1024*1024,
			TopGrown: []disklens.DirGrowthEntry{
				{Path: `C:\Users\demo\.cache\huggingface`, PrevBytes: 4200 << 20, CurrBytes: 6800 << 20, DeltaBytes: 2600 << 20},
				{Path: `C:\Users\demo\AppData\Local\Docker`, PrevBytes: 8100 << 20, CurrBytes: 9120 << 20, DeltaBytes: 1020 << 20},
				{Path: `C:\Users\demo\AppData\Local\ms-playwright`, PrevBytes: 0, CurrBytes: 640 << 20, DeltaBytes: 640 << 20, IsNew: true},
			},
			TopShrunk: []disklens.DirGrowthEntry{
				{Path: `C:\Users\demo\AppData\Local\Temp`, PrevBytes: 1200 << 20, CurrBytes: 390 << 20, DeltaBytes: -810 << 20},
			},
		}
		return
	}

	dataDir := m.dataDir()
	if strings.TrimSpace(dataDir) == "" {
		return
	}
	st.DiskGrowthLoading = true
	treeRef := tree
	treeScanGen := tree.ScanGen
	wsScanGen := m.diskWS.ScanGen
	targetID := strings.TrimSpace(tree.Target.ID)
	if targetID == "" {
		targetID = tree.RootPrefix
	}
	m.diskWS.growthWG.Add(1)
	uistore.RunLatest(
		&st.DiskGrowthRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) disklens.GrowthDiffReport {
			defer m.diskWS.growthWG.Done()
			if ctx.Err() != nil {
				return disklens.GrowthDiffReport{}
			}
			_, _ = disklens.SaveScanSummarySnapshot(dataDir, treeRef)
			hist, err := disklens.LoadScanGrowthHistory(dataDir, targetID)
			if err != nil || hist == nil || hist.Latest == nil {
				return disklens.GrowthDiffReport{}
			}
			return disklens.DiffScanSummaries(hist.Previous, hist.Latest, 30)
		},
		func(rep disklens.GrowthDiffReport) {
			if m.diskWS.ActiveTree != treeRef || st.DiskGrowthTree != treeRef || st.DiskGrowthScanGen != treeScanGen || st.DiskGrowthWSGen != wsScanGen {
				return
			}
			st.DiskGrowthLoading = false
			st.DiskGrowthReport = rep
			m.analyticsRev.Bump()
		},
	)
}

// ExportReportAsync 将当前扫描树导出为 CSV 或 JSON 报告至 <dataDir>/exports/。
func (m *Module) ExportReportAsync(tree *disklens.ScanTree, format string) {
	if tree == nil || len(tree.Nodes) == 0 {
		return
	}
	st := m.ensureAnalytics()
	if st.DiskExportBusy {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), i18n.T("t_sysops_disk_export_demo"), "info")
		return
	}
	baseDir := filepath.Join(m.dataDir(), "exports")
	safeName := sanitizeExportToken(tree.Target.ID)
	if safeName == "" {
		safeName = "scan"
	}
	ext := ".csv"
	if format == "json" {
		ext = ".json"
	}
	outPath := filepath.Join(baseDir, fmt.Sprintf("disklens_%s_%s%s", safeName, time.Now().Format("20060102_150405"), ext))
	st.DiskExportBusy = true
	treeRef := tree
	go func() {
		var err error
		if format == "json" {
			err = disklens.ExportTreeJSON(treeRef, outPath)
		} else {
			err = disklens.ExportTreeCSV(treeRef, outPath)
		}
		m.updateUI(func() {
			st.DiskExportBusy = false
			if err != nil {
				m.toast(i18n.T("t_sysops_disk_export_failed"), err.Error(), "error")
				return
			}
			m.toast(
				i18n.T("t_sysops_disk_export_done_title"),
				i18n.Tf("t_sysops_disk_export_done_desc", i18n.Args{"path": outPath}),
				"success",
			)
			m.revealDiskItem(disklens.ScanTarget{Kind: disklens.TargetFolder, Path: baseDir}, baseDir, true)
		})
	}()
}

func sanitizeExportToken(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_")
}

// TriggerLockInspect 根据当前选中节点或浏览路径展开/收起主动查锁条并自动预填待查路径。
func (m *Module) TriggerLockInspect(tree *disklens.ScanTree, inBrowse bool) {
	st := m.ensureAnalytics()
	var candidate string
	if inBrowse {
		sum := m.diskBrowseSelection()
		if len(sum.All) > 0 {
			candidate = sum.All[0].FullPath
		} else {
			candidate = m.diskWS.BrowsePath
		}
	} else if tree != nil {
		sel := m.diskEffectiveSelection(tree)
		if len(sel.All) > 0 {
			p := tree.FullPath(sel.All[0])
			if tree.Target.Kind == disklens.TargetWSL && tree.Target.Distro != "" {
				p = disklens.WSLPathToUNC(tree.Target.Distro, p)
			}
			candidate = p
		} else if m.diskWS.DrillRoot != 0 {
			candidate = tree.FullPath(m.diskWS.DrillRoot)
		} else {
			candidate = tree.RootPrefix
		}
	}
	if candidate != "" && (st.DiskLockPathDraft == "" || !st.DiskLockPanelOpen) {
		st.DiskLockPathDraft = candidate
	}
	st.DiskLockPanelOpen = !st.DiskLockPanelOpen
}

// PickLockTarget 选择文件或目录后立即调用宿主文件占用锁检测弹窗。
func (m *Module) PickLockTarget(directory bool) {
	st := m.ensureAnalytics()
	if m.isDemo() {
		if directory {
			st.DiskLockPathDraft = `D:\code\ssx\agent_deck`
		} else {
			st.DiskLockPathDraft = `C:\Users\demo\.claude\settings.json`
		}
		m.openFileLock(host.FileLockSpec{Path: st.DiskLockPathDraft, Operation: "inspect"})
		return
	}
	if m.disableDesktop() {
		return
	}
	parent := m.window()
	title := i18n.T("t_sysops_disk_lock_btn_pick_file")
	if directory {
		title = i18n.T("t_sysops_disk_lock_btn_pick_dir")
	}
	go func() {
		picked, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    parent,
			Title:     title,
			Directory: directory,
		})
		if err != nil || len(picked) == 0 {
			return
		}
		target := strings.TrimSpace(picked[0])
		if target == "" {
			return
		}
		m.updateUI(func() {
			st.DiskLockPathDraft = target
			m.openFileLock(host.FileLockSpec{Path: target, Operation: "inspect"})
		})
	}()
}

// --- 进阶视图渲染：主动查锁条 / 重复大文件 / 扩展名聚合 / 空间增长 Diff ---

func (m *Module) renderDiskQuickLockBar(p uikit.Palette) {
	st := m.ensureAnalytics()
	lockSig := ui.NewSignal(st.DiskLockPathDraft)
	ui.Watch(lockSig.Get, func(v, _ string) {
		if st.DiskLockPathDraft != v {
			st.DiskLockPathDraft = v
		}
	})
	ui.Watch(func() uint64 {
		m.headerRev.Track()
		return m.headerRev.Peek() ^ uikit.UIRev().Peek()
	}, func(_, _ uint64) {
		if lockSig.Peek() != st.DiskLockPathDraft {
			lockSig.Set(st.DiskLockPathDraft)
		}
	})

	ui.Row().Style(style.Width(style.Fill), style.Padding(7, 11), style.Gap(7), style.Radius(9), style.Align(style.Center), style.Wrap(true), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.AccentBorder), style.NoShrink(true)).Children(func() {
		ui.Icon(uikit.IconKey).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))

		box := ui.Row().Style(style.Grow(1), style.MinWidth(220), style.Height(29), style.Padding(0, 9), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Direction(ui.LeftToRight)
		box.Children(func() {
			ui.TextInputBase(lockSig).
				Placeholder(i18n.T("t_sysops_disk_lock_bar_ph")).
				OnSubmit(uikit.Action(func() {
					if target := strings.TrimSpace(st.DiskLockPathDraft); target != "" {
						m.openFileLock(host.FileLockSpec{Path: target, Operation: "inspect"})
					}
					uikit.MarkScopedUpdate()
				})).
				Key("disk-lock-path-in").
				Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).
				Label(i18n.T("t_sysops_disk_btn_check_lock"))
		})
		uikit.RenderPillButton(p, "dlock-pick-file", uikit.IconFile, i18n.T("t_sysops_disk_lock_btn_pick_file"), false, func() {
			m.PickLockTarget(false)
			m.headerRev.Bump()
		})
		uikit.RenderPillButton(p, "dlock-pick-dir", uikit.IconFolder, i18n.T("t_sysops_disk_lock_btn_pick_dir"), false, func() {
			m.PickLockTarget(true)
			m.headerRev.Bump()
		})
		uikit.RenderPrimaryAction(p, "dlock-go", uikit.IconSearch, i18n.T("t_sysops_disk_lock_btn_inspect"), func() {
			if target := strings.TrimSpace(st.DiskLockPathDraft); target != "" {
				m.openFileLock(host.FileLockSpec{Path: target, Operation: "inspect"})
			}
			uikit.MarkScopedUpdate()
		})
		uikit.RenderPillButton(p, "dlock-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
			st.DiskLockPanelOpen = false
			m.headerRev.Bump()
		})
	})
}

func (m *Module) renderDiskDuplicatesTab(p uikit.Palette) {
	if tree := m.diskWS.ActiveTree; tree != nil {
		m.ensureDiskDuplicatesLoaded(tree)
	}
	st := m.ensureAnalytics()

	type dupHeaderKey struct {
		treePtr    *disklens.ScanTree
		treeID     string
		treeGen    uint64
		wsGen      uint64
		scanning   bool
		scanned    bool
		groupCount int
		minBytes   int64
		dupErr     string
		treeRev    uint64
		locale     string
	}
	readDupKey := func() dupHeaderKey {
		m.analyticsRev.Track()
		m.contentRev.Track()
		tree := m.diskWS.ActiveTree
		var id string
		var treeGen, rev uint64
		if tree != nil {
			id = tree.Target.ID
			treeGen = tree.ScanGen
			rev = tree.Revision
		}
		return dupHeaderKey{
			treePtr:    tree,
			treeID:     id,
			treeGen:    treeGen,
			wsGen:      m.diskWS.ScanGen,
			scanning:   st.DiskDupScanning,
			scanned:    st.DiskDupScanned,
			groupCount: len(st.DiskDupGroups),
			minBytes:   st.DiskDupMinBytes,
			dupErr:     st.DiskDupErr,
			treeRev:    rev,
			locale:     m.effectiveLocale(),
		}
	}

	ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.DynamicOn(readDupKey, func(dk dupHeaderKey) {
			tree := m.diskWS.ActiveTree
			if tree != nil {
				m.ensureDiskDuplicatesLoaded(tree)
			}
			var totalWasted int64
			for _, g := range st.DiskDupGroups {
				totalWasted += g.WastedBytes
			}
			ui.Column().Style(style.Width(style.Fill), style.NoShrink(true)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Padding(8, 12), style.Gap(8), style.Align(style.Center), style.Wrap(true), style.Background(p.Rail), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
					ui.Text(i18n.T("t_sysops_disk_dup_title")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
					if dk.scanning {
						uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_sysops_disk_dup_scanning"))
					} else if len(st.DiskDupGroups) > 0 {
						uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_sysops_disk_dup_summary", i18n.Args{
							"groups": len(st.DiskDupGroups),
							"size":   disklens.FormatBytes(totalWasted),
						}))
					}

					ui.Spacer()

					thresholds := []struct {
						bytes int64
						label string
					}{
						{1 << 20, ">= 1 MB"},
						{10 << 20, ">= 10 MB"},
						{100 << 20, ">= 100 MB"},
					}
					for _, th := range thresholds {
						thCopy := th
						active := dk.minBytes == thCopy.bytes
						uikit.RenderToggleChip(p, fmt.Sprintf("ddup-th-%d", thCopy.bytes), thCopy.label, active, func() {
							st.DiskDupMinBytes = thCopy.bytes
							m.RunDuplicateScanAsync(m.diskWS.ActiveTree)
							m.analyticsRev.Bump()
						})
					}

					if dk.scanning {
						uikit.RenderDangerAction(p, "ddup-stop", uikit.IconStop, i18n.T("t_sysops_disk_dup_btn_stop"), func() {
							m.StopDuplicateScan()
							m.analyticsRev.Bump()
						})
					} else {
						uikit.RenderPrimaryAction(p, "ddup-scan", uikit.IconRefresh, i18n.T("t_sysops_disk_dup_btn_scan"), func() {
							m.RunDuplicateScanAsync(m.diskWS.ActiveTree)
							m.analyticsRev.Bump()
						})
					}
				})

				if dk.dupErr != "" {
					ui.Row().Style(style.Width(style.Fill), style.Padding(8, 12), style.Gap(8), style.Background(p.DangerSoft), style.Align(style.Center), style.NoShrink(true)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Danger), style.NoShrink(true))
						ui.Text(dk.dupErr).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger), style.Grow(1))
					})
				}
			})
		})

		// ScrollView 外置，避免扫描更新或点击操作重置滚动位置
		ui.ScrollView().Key("disk-dup-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
			ui.Column().Selectable().Style(style.Width(style.Fill), style.Gap(8), style.Padding(10, 12)).Children(func() {
				ui.DynamicOn(readDupKey, func(dk dupHeaderKey) {
					tree := m.diskWS.ActiveTree
					if tree != nil {
						m.ensureDiskDuplicatesLoaded(tree)
					}
					cacheValid := tree != nil && m.duplicateCacheMatchesTree(tree)
					if (dk.scanning || !cacheValid) && len(st.DiskDupGroups) == 0 {
						ui.Column().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(28), style.Gap(8)).Children(func() {
							ui.Icon(uikit.IconRefresh).Style(uikit.SizeAttr(24, 24), style.TextColor(p.Accent))
							ui.Text(i18n.T("t_sysops_disk_dup_scanning")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
							ui.Text(i18n.T("t_sysops_disk_dup_desc")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
						})
						return
					}

					if !cacheValid || len(st.DiskDupGroups) == 0 {
						ui.Column().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(28), style.Gap(8)).Children(func() {
							ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(24, 24), style.TextColor(p.Success))
							ui.Text(i18n.T("t_sysops_disk_dup_empty")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
						})
						return
					}

					snapTree := st.DiskDupTree
					snapTreeGen := st.DiskDupScanGen
					snapWSGen := st.DiskDupWSGen

					ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
						for gIdx, grp := range st.DiskDupGroups {
							g := grp
							gk := fmt.Sprintf("ddupg-%d", gIdx)
							shortHash := g.Hash
							if len(shortHash) > 12 {
								shortHash = shortHash[:12]
							}

							ui.Column().Key(gk).Style(style.Width(style.Fill), style.Padding(9, 12), style.Gap(6), style.Radius(9), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
								ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
									uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_sysops_disk_dup_group_badge", i18n.Args{
										"count":  len(g.Files),
										"size":   disklens.FormatBytes(g.SizeBytes),
										"wasted": disklens.FormatBytes(g.WastedBytes),
									}))
									ui.Text("SHA-256: "+shortHash).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
								})

								for fIdx, f := range g.Files {
									fileItem := f
									fk := fmt.Sprintf("%s-f-%d", gk, fIdx)

									ui.Row().Key(fk).Style(style.Width(style.Fill), style.Padding(5, 8), style.Gap(8), style.Radius(7), style.Align(style.Center), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Divider)).Children(func() {
										ui.Icon(uikit.IconFile).Style(uikit.SizeAttr(13, 13), style.TextColor(p.TextSecondary), style.NoShrink(true))
										ui.Text(fileItem.Path).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
										if disklens.VerifyDuplicateFileNode(tree, fileItem) {
											uikit.RenderPillButton(p, fk+"-loc", uikit.IconSearch, i18n.T("t_disk_action_locate_tree"), false, func() {
												m.LocateDuplicateFile(snapTree, snapTreeGen, snapWSGen, fileItem)
											})
											uikit.RenderPillButton(p, fk+"-lock", uikit.IconKey, i18n.T("t_sysops_disk_btn_check_lock"), false, func() {
												m.InspectDuplicateFileLock(snapTree, snapTreeGen, snapWSGen, fileItem)
											})
											if tree.Target.Kind != disklens.TargetWSL {
												uikit.RenderDangerAction(p, fk+"-del", uikit.IconTrash, i18n.T("t_disk_action_recycle"), func() {
													m.OpenDuplicateDeleteModal(snapTree, snapTreeGen, snapWSGen, fileItem, false)
												})
											}
										}
									})
								}
							})
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderDiskExtensionsTab(p uikit.Palette) {
	if tree := m.diskWS.ActiveTree; tree != nil {
		m.ensureDiskExtComputed(tree)
	}
	st := m.ensureAnalytics()

	ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(30), style.Padding(0, 12), style.Gap(8), style.Align(style.Center), style.Background(p.Rail), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(i18n.T("t_sysops_disk_ext_col_ext")).Style(style.Width(110), style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
			ui.Text(i18n.T("t_sysops_disk_ext_col_pct")).Style(style.Grow(1), style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.SingleLine(true))
			ui.Text(i18n.T("t_sysops_disk_ext_col_files")).Style(style.Width(74), style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
			ui.Text(i18n.T("t_sysops_disk_ext_col_alloc")).Style(style.Width(92), style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
			ui.Text(i18n.T("t_sysops_disk_ext_col_logic")).Style(style.Width(92), style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
		})

		type extBodyKey struct {
			treePtr   *disklens.ScanTree
			treeGen   uint64
			wsGen     uint64
			computing bool
			count     int
			treeID    string
			treeRev   uint64
			locale    string
		}
		// ScrollView 外置，避免异步计算完成或刷新时重置滚动位置
		ui.ScrollView().Key("disk-ext-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
			ui.Column().Selectable().Style(style.Width(style.Fill)).Children(func() {
				ui.DynamicOn(func() extBodyKey {
					m.analyticsRev.Track()
					m.contentRev.Track()
					tree := m.diskWS.ActiveTree
					var id string
					var treeGen, rev uint64
					if tree != nil {
						id = tree.Target.ID
						treeGen = tree.ScanGen
						rev = tree.Revision
					}
					return extBodyKey{
						treePtr:   tree,
						treeGen:   treeGen,
						wsGen:     m.diskWS.ScanGen,
						computing: st.DiskExtComputing,
						count:     len(st.DiskExtItems),
						treeID:    id,
						treeRev:   rev,
						locale:    m.effectiveLocale(),
					}
				}, func(ek extBodyKey) {
					if m.diskWS.ActiveTree != nil {
						m.ensureDiskExtComputed(m.diskWS.ActiveTree)
					}
					if ek.computing && len(st.DiskExtItems) == 0 {
						ui.Column().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(24), style.Gap(6)).Children(func() {
							ui.Text(i18n.T("t_sysops_disk_ext_computing")).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.TextMuted))
						})
						return
					}
					if len(st.DiskExtItems) == 0 {
						ui.Column().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(24), style.Gap(6)).Children(func() {
							ui.Text(i18n.T("t_sysops_disk_ext_empty")).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.TextMuted))
						})
						return
					}
					ui.Column().Style(style.Width(style.Fill)).Children(func() {
						for idx, ext := range st.DiskExtItems {
							e := ext
							pct := float32(e.Percent * 100.0)
							if pct < 1 && e.TotalAlloc > 0 {
								pct = 1
							}
							if pct > 100 {
								pct = 100
							}
							barCol := p.Accent
							if e.Percent >= 0.25 {
								barCol = p.Warning
							}

							ui.Row().Key(fmt.Sprintf("dext-%d-%s", idx, e.Ext)).Style(style.Width(style.Fill), style.Height(34), style.Padding(0, 12), style.Gap(8), style.Align(style.Center), style.BorderColor(p.Divider.Alpha(0.55)), style.BorderWidth(0, 0, 1, 0)).Children(func() {
								ui.Text(e.Ext).Style(style.Width(110), style.NoShrink(true), style.FontSize(p.FS(12)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(700))), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
								ui.Row().Style(style.Grow(1), style.MinWidth(120), style.Align(style.Center), style.Gap(8)).Children(func() {
									ui.Box().Style(style.Grow(1), style.Height(6), style.Radius(99), style.Background(p.SurfaceSub), style.Overflow(style.Clip)).Children(func() {
										ui.Box().Style(style.Width(style.Percent(pct)), style.Height(6), style.Radius(99), style.Background(barCol))
									})
									ui.Textf("%.1f%%", e.Percent*100).Style(style.Width(46), style.NoShrink(true), style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
								})
								ui.Text(disklens.FormatCount(e.FileCount)).Style(style.Width(74), style.NoShrink(true), style.FontSize(p.FS(11.5)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
								ui.Text(disklens.FormatBytes(e.TotalAlloc)).Style(style.Width(92), style.NoShrink(true), style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
								ui.Text(disklens.FormatBytes(e.TotalLogic)).Style(style.Width(92), style.NoShrink(true), style.FontSize(p.FS(11.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
							})
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderDiskGrowthDiffTab(p uikit.Palette) {
	if tree := m.diskWS.ActiveTree; tree != nil {
		m.ensureDiskGrowthTracked(tree)
	}
	st := m.ensureAnalytics()

	type growthBodyKey struct {
		treePtr     *disklens.ScanTree
		treeGen     uint64
		wsGen       uint64
		trackedKey  string
		loading     bool
		hasPrevious bool
		rootDelta   int64
		grownCount  int
		shrunkCount int
		locale      string
	}
	// ScrollView 外置，避免加载或点击定位时重置滚动位置
	ui.ScrollView().Key("disk-growth-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(style.Width(style.Fill), style.Gap(10), style.Padding(10, 12)).Children(func() {
			ui.DynamicOn(func() growthBodyKey {
				m.analyticsRev.Track()
				m.contentRev.Track()
				rep := st.DiskGrowthReport
				tree := m.diskWS.ActiveTree
				var treeGen uint64
				if tree != nil {
					treeGen = tree.ScanGen
				}
				return growthBodyKey{
					treePtr:     tree,
					treeGen:     treeGen,
					wsGen:       m.diskWS.ScanGen,
					trackedKey:  st.DiskGrowthTrackedKey,
					loading:     st.DiskGrowthLoading,
					hasPrevious: rep.HasPrevious,
					rootDelta:   rep.RootDeltaBytes,
					grownCount:  len(rep.TopGrown),
					shrunkCount: len(rep.TopShrunk),
					locale:      m.effectiveLocale(),
				}
			}, func(_ growthBodyKey) {
				tree := m.diskWS.ActiveTree
				if tree != nil {
					m.ensureDiskGrowthTracked(tree)
				}
				rep := st.DiskGrowthReport

				ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
					if !rep.HasPrevious {
						ui.Column().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(32), style.Gap(8)).Children(func() {
							ui.Icon(uikit.IconDiff).Style(uikit.SizeAttr(26, 26), style.TextColor(p.Accent))
							ui.Text(i18n.T("t_sysops_disk_growth_no_prev")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
							ui.Text(i18n.T("t_sysops_disk_growth_baseline_saved")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
						})
						return
					}

					deltaPrefix := "+"
					deltaBg, deltaFg := p.WarningSoft, p.Warning
					if rep.RootDeltaBytes < 0 {
						deltaPrefix = "-"
						deltaBg, deltaFg = p.SuccessSoft, p.Success
					}
					absRootDelta := rep.RootDeltaBytes
					if absRootDelta < 0 {
						absRootDelta = -absRootDelta
					}

					ui.Row().Style(style.Width(style.Fill), style.Padding(10, 13), style.Gap(10), style.Radius(9), style.Align(style.Center), style.Wrap(true), style.Background(deltaBg), style.BorderWidth(1), style.BorderColor(deltaFg.Alpha(0.32))).Children(func() {
						ui.Icon(uikit.IconDiff).Style(uikit.SizeAttr(16, 16), style.TextColor(deltaFg), style.NoShrink(true))
						ui.Text(i18n.Tf("t_sysops_disk_growth_root_delta", i18n.Args{
							"prev":  disklens.FormatBytes(rep.RootPrevBytes),
							"curr":  disklens.FormatBytes(rep.RootCurrBytes),
							"delta": deltaPrefix + disklens.FormatBytes(absRootDelta),
						})).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Text), style.Grow(1))
					})

					if len(rep.TopGrown) == 0 && len(rep.TopShrunk) == 0 {
						ui.Text(i18n.T("t_sysops_disk_growth_no_changes")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
						return
					}

					if len(rep.TopGrown) > 0 {
						ui.Text(i18n.Tf("t_sysops_disk_growth_section_grown", i18n.Args{"count": len(rep.TopGrown)})).
							Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Warning))
						for idx, g := range rep.TopGrown {
							item := g
							rk := fmt.Sprintf("dgrown-%d", idx)

							ui.Row().Key(rk).Style(style.Width(style.Fill), style.Padding(8, 11), style.Gap(8), style.Radius(8), style.Align(style.Center), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
								ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
									ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
										ui.Text(item.Path).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(600))), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
										if item.IsNew {
											uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_sysops_disk_growth_badge_new"))
										}
									})
									ui.Textf("%s -> %s", disklens.FormatBytes(item.PrevBytes), disklens.FormatBytes(item.CurrBytes)).
										Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
								})
								ui.Text("+"+disklens.FormatBytes(item.DeltaBytes)).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Danger), style.NoShrink(true)).Direction(ui.LeftToRight)
								if tree != nil {
									if nodeIdx, ok := tree.FindNodeByPath(item.Path); ok && nodeIdx > 0 {
										uikit.RenderPillButton(p, rk+"-loc", uikit.IconSearch, i18n.T("t_disk_action_locate_tree"), false, func() {
											m.LocateNodeInTree(nodeIdx)
											m.headerRev.Bump()
											m.contentRev.Bump()
										})
									}
								}
							})
						}
					}

					if len(rep.TopShrunk) > 0 {
						ui.Text(i18n.Tf("t_sysops_disk_growth_section_shrunk", i18n.Args{"count": len(rep.TopShrunk)})).
							Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Success))
						for idx, s := range rep.TopShrunk {
							item := s
							absD := -item.DeltaBytes
							rk := fmt.Sprintf("dshrunk-%d", idx)

							ui.Row().Key(rk).Style(style.Width(style.Fill), style.Padding(8, 11), style.Gap(8), style.Radius(8), style.Align(style.Center), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
								ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
									ui.Text(item.Path).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
									ui.Textf("%s -> %s", disklens.FormatBytes(item.PrevBytes), disklens.FormatBytes(item.CurrBytes)).
										Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
								})
								ui.Text("-"+disklens.FormatBytes(absD)).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Success), style.NoShrink(true)).Direction(ui.LeftToRight)
							})
						}
					}
				})
			})
		})
	})
}
