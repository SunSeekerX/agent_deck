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
	"github.com/egoist/mygo/ui"
)

// diskAnalyticsState 承载空间分析进阶能力（重复大文件 / 扩展名聚合 / 空间增长 Diff / 报告导出 / 主动查锁栏）状态。
type diskAnalyticsState struct {
	DiskDupTreeID   string
	DiskDupTreeRev  uint64
	DiskDupMinBytes int64
	DiskDupScanning bool
	DiskDupScanned  bool
	DiskDupGroups   []disklens.DuplicateGroup
	DiskDupErr      string
	DiskDupRunner   uistore.LatestRunner

	DiskExtTreeID    string
	DiskExtTreeRev   uint64
	DiskExtComputing bool
	DiskExtItems     []disklens.ExtBreakdown
	DiskExtRunner    uistore.LatestRunner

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

func (m *Module) ensureDiskExtComputed(tree *disklens.ScanTree) {
	if tree == nil || len(tree.Nodes) == 0 {
		return
	}
	st := m.ensureAnalytics()
	if st.DiskExtTreeID == tree.Target.ID && st.DiskExtTreeRev == tree.Revision && (len(st.DiskExtItems) > 0 || st.DiskExtComputing) {
		return
	}
	st.DiskExtTreeID = tree.Target.ID
	st.DiskExtTreeRev = tree.Revision
	st.DiskExtComputing = true
	treeRef := tree
	uistore.RunLatest(
		&st.DiskExtRunner,
		context.Background(),
		m.updateUI,
		func(_ context.Context) []disklens.ExtBreakdown {
			return disklens.AggregateByExtension(treeRef, 30)
		},
		func(items []disklens.ExtBreakdown) {
			st.DiskExtComputing = false
			st.DiskExtItems = items
		},
	)
}

func (m *Module) ensureDiskDuplicatesLoaded(tree *disklens.ScanTree) {
	if tree == nil || len(tree.Nodes) == 0 {
		return
	}
	st := m.ensureAnalytics()
	if st.DiskDupTreeID == tree.Target.ID && st.DiskDupTreeRev == tree.Revision && (st.DiskDupScanned || st.DiskDupScanning) {
		return
	}
	m.RunDuplicateScanAsync(tree)
}

// RunDuplicateScanAsync 在后台扫描当前分析树中的重复大文件并按浪费字节数排序。
func (m *Module) RunDuplicateScanAsync(tree *disklens.ScanTree) {
	if tree == nil || len(tree.Nodes) == 0 {
		return
	}
	st := m.ensureAnalytics()
	st.DiskDupTreeID = tree.Target.ID
	st.DiskDupTreeRev = tree.Revision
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
	type dupRes struct {
		groups []disklens.DuplicateGroup
		err    error
	}
	uistore.RunLatest(
		&st.DiskDupRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) dupRes {
			groups, err := disklens.FindDuplicateFiles(ctx, treeRef, minBytes, 200)
			return dupRes{groups: groups, err: err}
		},
		func(res dupRes) {
			st.DiskDupScanning = false
			st.DiskDupScanned = true
			st.DiskDupGroups = res.groups
			if res.err != nil && res.err != context.Canceled {
				st.DiskDupErr = res.err.Error()
			}
		},
	)
}

// StopDuplicateScan 取消在途重复文件哈希扫描。
func (m *Module) StopDuplicateScan() {
	st := m.ensureAnalytics()
	st.DiskDupRunner.Cancel()
	st.DiskDupScanning = false
}

func buildDemoDuplicateGroups(tree *disklens.ScanTree) []disklens.DuplicateGroup {
	var firstIdx, secondIdx uint32
	if tree != nil && len(tree.TopFiles) >= 2 {
		firstIdx = tree.TopFiles[0].NodeIdx
		secondIdx = tree.TopFiles[1].NodeIdx
	}
	return []disklens.DuplicateGroup{
		{
			Hash:        "9a4f8b2c1d3e5f708192a3b4c5d6e7f89a4f8b2c1d3e5f708192a3b4c5d6e7f8",
			SizeBytes:   1850 * 1024 * 1024,
			WastedBytes: 1850 * 1024 * 1024,
			Files: []disklens.DuplicateFile{
				{NodeIdx: firstIdx, Name: "qwen2.5-coder-7b.gguf", Path: `C:\Users\demo\.ollama\models\blobs\qwen2.5-coder-7b.gguf`},
				{NodeIdx: secondIdx, Name: "qwen2.5-coder-7b.gguf", Path: `C:\Users\demo\Downloads\qwen2.5-coder-7b.gguf`},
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
	if tree == nil || len(tree.Nodes) == 0 {
		return
	}
	st := m.ensureAnalytics()
	trackKey := fmt.Sprintf("%s|%d|%d", tree.Target.ID, tree.ScannedAt.UnixNano(), tree.Revision)
	if st.DiskGrowthTrackedKey == trackKey {
		return
	}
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
	targetID := strings.TrimSpace(tree.Target.ID)
	if targetID == "" {
		targetID = tree.RootPrefix
	}
	uistore.RunLatest(
		&st.DiskGrowthRunner,
		context.Background(),
		m.updateUI,
		func(_ context.Context) disklens.GrowthDiffReport {
			_, _ = disklens.SaveScanSummarySnapshot(dataDir, treeRef)
			hist, err := disklens.LoadScanGrowthHistory(dataDir, targetID)
			if err != nil || hist == nil || hist.Latest == nil {
				return disklens.GrowthDiffReport{}
			}
			return disklens.DiffScanSummaries(hist.Previous, hist.Latest, 30)
		},
		func(rep disklens.GrowthDiffReport) {
			st.DiskGrowthLoading = false
			st.DiskGrowthReport = rep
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

func (m *Module) renderDiskQuickLockBar(c *ui.Context, p uikit.Palette) {
	st := m.ensureAnalytics()
	ui.Row(c).FillWidth().Padding(7, 11).Gap(7).Radius(9).AlignItems(ui.Center).Wrap().
		Background(p.SurfaceSub).Border(1, p.AccentBorder).Shrink(0).Children(func() {
		ui.Icon(c, uikit.IconKey).Size(14, 14).TextColor(p.Accent).Shrink(0)
		box := ui.Row(c).Grow(1).MinWidth(220).Height(29).Padding(0, 9).Radius(7).
			Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
		box.Children(func() {
			ui.TextInputBase(c.Key("disk-lock-path-in"), &st.DiskLockPathDraft).
				Grow(1).MinWidth(0).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
				Placeholder(i18n.T("t_sysops_disk_lock_bar_ph")).Label(i18n.T("t_sysops_disk_btn_check_lock"))
		})
		if uikit.RenderPillButton(c, p, "dlock-pick-file", uikit.IconFile, i18n.T("t_sysops_disk_lock_btn_pick_file"), false) {
			m.PickLockTarget(false)
		}
		if uikit.RenderPillButton(c, p, "dlock-pick-dir", uikit.IconFolder, i18n.T("t_sysops_disk_lock_btn_pick_dir"), false) {
			m.PickLockTarget(true)
		}
		if uikit.RenderPrimaryAction(c, p, "dlock-go", uikit.IconSearch, i18n.T("t_sysops_disk_lock_btn_inspect")) {
			if target := strings.TrimSpace(st.DiskLockPathDraft); target != "" {
				m.openFileLock(host.FileLockSpec{Path: target, Operation: "inspect"})
			}
		}
		if uikit.RenderPillButton(c, p, "dlock-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
			st.DiskLockPanelOpen = false
		}
	})
}

func (m *Module) renderDiskDuplicatesTab(c *ui.Context, p uikit.Palette, tree *disklens.ScanTree) {
	m.ensureDiskDuplicatesLoaded(tree)
	st := m.ensureAnalytics()

	var totalWasted int64
	for _, g := range st.DiskDupGroups {
		totalWasted += g.WastedBytes
	}

	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		ui.Row(c).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Wrap().
			Background(p.Rail).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			ui.Text(c, i18n.T("t_sysops_disk_dup_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			if st.DiskDupScanning {
				uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_sysops_disk_dup_scanning"))
			} else if len(st.DiskDupGroups) > 0 {
				uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_sysops_disk_dup_summary", i18n.Args{
					"groups": len(st.DiskDupGroups),
					"size":   disklens.FormatBytes(totalWasted),
				}))
			}

			ui.Spacer(c)

			thresholds := []struct {
				bytes int64
				label string
			}{
				{1 << 20, ">= 1 MB"},
				{10 << 20, ">= 10 MB"},
				{100 << 20, ">= 100 MB"},
			}
			for _, th := range thresholds {
				active := st.DiskDupMinBytes == th.bytes
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("ddup-th-%d", th.bytes), th.label, active) {
					st.DiskDupMinBytes = th.bytes
					m.RunDuplicateScanAsync(tree)
				}
			}

			if st.DiskDupScanning {
				if uikit.RenderDangerAction(c, p, "ddup-stop", uikit.IconStop, i18n.T("t_sysops_disk_dup_btn_stop")) {
					m.StopDuplicateScan()
				}
			} else {
				if uikit.RenderPrimaryAction(c, p, "ddup-scan", uikit.IconRefresh, i18n.T("t_sysops_disk_dup_btn_scan")) {
					m.RunDuplicateScanAsync(tree)
				}
			}
		})

		if st.DiskDupErr != "" {
			ui.Row(c).FillWidth().Padding(8, 12).Gap(8).Background(p.DangerSoft).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Danger).Shrink(0)
				ui.Text(c, st.DiskDupErr).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
			})
		}

		if st.DiskDupScanning && len(st.DiskDupGroups) == 0 {
			ui.Column(c).Grow(1).Center().Padding(28).Gap(8).Children(func() {
				ui.Icon(c, uikit.IconRefresh).Size(24, 24).TextColor(p.Accent)
				ui.Text(c, i18n.T("t_sysops_disk_dup_scanning")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_sysops_disk_dup_desc")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
			})
			return
		}

		if len(st.DiskDupGroups) == 0 {
			ui.Column(c).Grow(1).Center().Padding(28).Gap(8).Children(func() {
				ui.Icon(c, uikit.IconCheck).Size(24, 24).TextColor(p.Success)
				ui.Text(c, i18n.T("t_sysops_disk_dup_empty")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text)
			})
			return
		}

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Selectable().Gap(8).Padding(10, 12).Children(func() {
				for gIdx, grp := range st.DiskDupGroups {
					g := grp
					gk := fmt.Sprintf("ddupg-%d", gIdx)
					shortHash := g.Hash
					if len(shortHash) > 12 {
						shortHash = shortHash[:12]
					}
					ui.Column(c.Key(gk)).FillWidth().Padding(9, 12).Gap(6).Radius(9).
						Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
							uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_sysops_disk_dup_group_badge", i18n.Args{
								"count":  len(g.Files),
								"size":   disklens.FormatBytes(g.SizeBytes),
								"wasted": disklens.FormatBytes(g.WastedBytes),
							}))
							ui.Text(c, "SHA-256: "+shortHash).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight)
						})

						for fIdx, f := range g.Files {
							fileItem := f
							fk := fmt.Sprintf("%s-f-%d", gk, fIdx)
							ui.Row(c.Key(fk)).FillWidth().Padding(5, 8).Gap(8).Radius(7).AlignItems(ui.Center).
								Background(p.Card).Border(1, p.Divider).Children(func() {
								ui.Icon(c, uikit.IconFile).Size(13, 13).TextColor(p.TextSecondary).Shrink(0)
								ui.Text(c, fileItem.Path).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
								if fileItem.NodeIdx > 0 && int(fileItem.NodeIdx) < len(tree.Nodes) {
									if uikit.RenderPillButton(c, p, fk+"-loc", uikit.IconSearch, i18n.T("t_disk_action_locate_tree"), false) {
										m.LocateNodeInTree(fileItem.NodeIdx)
									}
									if uikit.RenderPillButton(c, p, fk+"-lock", uikit.IconKey, i18n.T("t_sysops_disk_btn_check_lock"), false) {
										lockPath := fileItem.Path
										if tree.Target.Kind == disklens.TargetWSL && tree.Target.Distro != "" {
											lockPath = disklens.WSLPathToUNC(tree.Target.Distro, lockPath)
										}
										m.openFileLock(host.FileLockSpec{Path: lockPath, Operation: "inspect"})
									}
									if tree.Target.Kind != disklens.TargetWSL {
										if uikit.RenderDangerAction(c, p, fk+"-del", uikit.IconTrash, i18n.T("t_disk_action_recycle")) {
											m.OpenDeleteModal(fileItem.NodeIdx, false)
										}
									}
								}
							})
						}
					})
				}
			})
		})
	})
}

func (m *Module) renderDiskExtensionsTab(c *ui.Context, p uikit.Palette, tree *disklens.ScanTree) {
	m.ensureDiskExtComputed(tree)
	st := m.ensureAnalytics()

	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		ui.Row(c).FillWidth().Height(30).Padding(0, 12).Gap(8).AlignItems(ui.Center).
			Background(p.Rail).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			ui.Text(c, i18n.T("t_sysops_disk_ext_col_ext")).Width(110).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0).SingleLine()
			ui.Text(c, i18n.T("t_sysops_disk_ext_col_pct")).Grow(1).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).SingleLine()
			ui.Text(c, i18n.T("t_sysops_disk_ext_col_files")).Width(74).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0).SingleLine()
			ui.Text(c, i18n.T("t_sysops_disk_ext_col_alloc")).Width(92).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0).SingleLine()
			ui.Text(c, i18n.T("t_sysops_disk_ext_col_logic")).Width(92).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0).SingleLine()
		})

		if st.DiskExtComputing && len(st.DiskExtItems) == 0 {
			ui.Column(c).Grow(1).Center().Padding(24).Gap(6).Children(func() {
				ui.Text(c, i18n.T("t_sysops_disk_ext_computing")).FontSize(p.FS(12.5)).TextColor(p.TextMuted)
			})
			return
		}
		if len(st.DiskExtItems) == 0 {
			ui.Column(c).Grow(1).Center().Padding(24).Gap(6).Children(func() {
				ui.Text(c, i18n.T("t_sysops_disk_ext_empty")).FontSize(p.FS(12.5)).TextColor(p.TextMuted)
			})
			return
		}

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Selectable().Children(func() {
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
					ui.Row(c.Key(fmt.Sprintf("dext-%d-%s", idx, e.Ext))).FillWidth().Height(34).Padding(0, 12).Gap(8).AlignItems(ui.Center).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Divider.Alpha(0.55)).Children(func() {
						ui.Text(c, e.Ext).Width(110).Shrink(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoFW(700)).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
						ui.Row(c).Grow(1).MinWidth(120).AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Box(c).Grow(1).Height(6).Radius(99).Background(p.SurfaceSub).Clip().Children(func() {
								ui.Box(c).WidthPercent(pct).Height(6).Radius(99).Background(barCol)
							})
							ui.Text(c, fmt.Sprintf("%.1f%%", e.Percent*100)).Width(46).Shrink(0).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
						})
						ui.Text(c, disklens.FormatCount(e.FileCount)).Width(74).Shrink(0).FontSize(p.FS(11.5)).FontFeatures("tnum").TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
						ui.Text(c, disklens.FormatBytes(e.TotalAlloc)).Width(92).Shrink(0).FontSize(p.FS(12)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
						ui.Text(c, disklens.FormatBytes(e.TotalLogic)).Width(92).Shrink(0).FontSize(p.FS(11.5)).FontFeatures("tnum").TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
					})
				}
			})
		})
	})
}

func (m *Module) renderDiskGrowthDiffTab(c *ui.Context, p uikit.Palette, tree *disklens.ScanTree) {
	m.ensureDiskGrowthTracked(tree)
	st := m.ensureAnalytics()
	rep := st.DiskGrowthReport

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(10).Padding(10, 12).Children(func() {
			if !rep.HasPrevious {
				ui.Column(c).Center().Padding(32).Gap(8).Children(func() {
					ui.Icon(c, uikit.IconDiff).Size(26, 26).TextColor(p.Accent)
					ui.Text(c, i18n.T("t_sysops_disk_growth_no_prev")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
					ui.Text(c, i18n.T("t_sysops_disk_growth_baseline_saved")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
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
			ui.Row(c).FillWidth().Padding(10, 13).Gap(10).Radius(9).AlignItems(ui.Center).Wrap().
				Background(deltaBg).Border(1, deltaFg.Alpha(0.32)).Children(func() {
				ui.Icon(c, uikit.IconDiff).Size(16, 16).TextColor(deltaFg).Shrink(0)
				ui.Text(c, i18n.Tf("t_sysops_disk_growth_root_delta", i18n.Args{
					"prev":  disklens.FormatBytes(rep.RootPrevBytes),
					"curr":  disklens.FormatBytes(rep.RootCurrBytes),
					"delta": deltaPrefix + disklens.FormatBytes(absRootDelta),
				})).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Text).Grow(1)
			})

			if len(rep.TopGrown) == 0 && len(rep.TopShrunk) == 0 {
				ui.Text(c, i18n.T("t_sysops_disk_growth_no_changes")).FontSize(p.FS(12)).TextColor(p.TextMuted)
				return
			}

			if len(rep.TopGrown) > 0 {
				ui.Text(c, i18n.Tf("t_sysops_disk_growth_section_grown", i18n.Args{"count": len(rep.TopGrown)})).
					FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Warning)
				for idx, g := range rep.TopGrown {
					item := g
					rk := fmt.Sprintf("dgrown-%d", idx)
					ui.Row(c.Key(rk)).FillWidth().Padding(8, 11).Gap(8).Radius(8).AlignItems(ui.Center).
						Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
								ui.Text(c, item.Path).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
								if item.IsNew {
									uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.T("t_sysops_disk_growth_badge_new"))
								}
							})
							ui.Text(c, fmt.Sprintf("%s -> %s", disklens.FormatBytes(item.PrevBytes), disklens.FormatBytes(item.CurrBytes))).
								FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).Direction(ui.LeftToRight)
						})
						ui.Text(c, "+"+disklens.FormatBytes(item.DeltaBytes)).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Danger).Direction(ui.LeftToRight).Shrink(0)
						if nodeIdx, ok := tree.FindNodeByPath(item.Path); ok && nodeIdx > 0 {
							if uikit.RenderPillButton(c, p, rk+"-loc", uikit.IconSearch, i18n.T("t_disk_action_locate_tree"), false) {
								m.LocateNodeInTree(nodeIdx)
							}
						}
					})
				}
			}

			if len(rep.TopShrunk) > 0 {
				ui.Text(c, i18n.Tf("t_sysops_disk_growth_section_shrunk", i18n.Args{"count": len(rep.TopShrunk)})).
					FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Success)
				for idx, s := range rep.TopShrunk {
					item := s
					absD := -item.DeltaBytes
					rk := fmt.Sprintf("dshrunk-%d", idx)
					ui.Row(c.Key(rk)).FillWidth().Padding(8, 11).Gap(8).Radius(8).AlignItems(ui.Center).
						Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c, item.Path).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
							ui.Text(c, fmt.Sprintf("%s -> %s", disklens.FormatBytes(item.PrevBytes), disklens.FormatBytes(item.CurrBytes))).
								FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).Direction(ui.LeftToRight)
						})
						ui.Text(c, "-"+disklens.FormatBytes(absD)).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Success).Direction(ui.LeftToRight).Shrink(0)
					})
				}
			}
		})
	})
}
