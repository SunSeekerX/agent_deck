package ui

import (
	"fmt"
	"strings"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	disklens "agent_deck/internal/modules/disk_lens"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderDiskModule(p uikit.Palette) {
	m.ensureDiskTargetsLoaded()

	// 键盘快捷键（仅在无阻塞弹窗且满足前置条件时注册，零可见节点，不触发任何滚动容器重建）
	type diskShortcutsKey struct {
		hasModal      bool
		inBrowse      bool
		browseLoading bool
		browsePath    string
		browseSelCnt  int
		browseCount   int
		hasTree       bool
		treeRev       uint64
		subTab        int
		selSeq        uint64
		selCnt        int
		query         string
		locale        string
	}
	ui.DynamicOn(func() diskShortcutsKey {
		m.modalRev.Track()
		m.headerRev.Track()
		m.contentRev.Track()
		uikit.TrackQuery()
		tree := m.diskWS.ActiveTree
		inBrowse := m.diskWS.BrowseMode || tree == nil
		var treeRev uint64
		if tree != nil {
			treeRev = tree.Revision
		}
		return diskShortcutsKey{
			hasModal:      m.hasBlockingModal(),
			inBrowse:      inBrowse,
			browseLoading: m.diskWS.BrowseLoading,
			browsePath:    m.diskWS.BrowsePath,
			browseSelCnt:  len(m.diskWS.BrowseSelected),
			browseCount:   len(m.diskWS.BrowseEntries),
			hasTree:       tree != nil,
			treeRev:       treeRev,
			subTab:        m.diskWS.SubTab,
			selSeq:        m.diskWS.SelectionSeq,
			selCnt:        m.diskSelectedCount(),
			query:         m.activeQuery(),
			locale:        m.effectiveLocale(),
		}
	}, func(sk diskShortcutsKey) {
		if sk.hasModal {
			return
		}
		m.handleDiskShortcuts(m.diskWS.ActiveTree, sk.inBrowse)
	})

	ui.Row().Style(style.Grow(1), style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0), style.Align(style.Stretch), style.Padding(8, 12), style.Gap(10)).Children(func() {
		// 1. 左侧固定宽垂直盘符与 WSL 菜单栏（外层容器与 ScrollView 常驻不重建）
		m.renderDiskSidebar(p)

		// 2. 右侧主工作区（外壳常驻，各功能带细粒度响应）
		ui.Column().Style(style.Grow(1), style.Height(style.Fill), style.MinWidth(0), style.MinHeight(0), style.Gap(6)).Children(func() {
			// 顶部标题与全局操作栏
			type diskHeaderKey struct {
				targetID      string
				hasTarget     bool
				inBrowse      bool
				hasCachedTree bool
				treeEngine    disklens.ScanEngine
				treeElapsed   int64
				treeSkipped   int
				rulesCount    int
				scanning      bool
				lockOpen      bool
				exportBusy    bool
				locale        string
			}
			ui.DynamicOn(func() diskHeaderKey {
				m.headerRev.Track()
				m.sidebarRev.Track()
				selTarget, hasTarget := m.selectedDiskTarget()
				var cachedTree *disklens.ScanTree
				if hasTarget {
					cachedTree = m.diskWS.AnalyzedTrees[selTarget.ID]
				}
				tree := m.diskWS.ActiveTree
				inBrowse := m.diskWS.BrowseMode || tree == nil
				var eng disklens.ScanEngine
				var elapsed int64
				var skipped int
				if tree != nil {
					eng = tree.Engine
					elapsed = tree.ElapsedMs
					skipped = int(tree.SkippedDirs)
				}
				an := m.ensureAnalytics()
				rulesStatus := m.diskWS.RuleMgr.Status(m.config().DiskLens.RulesFeedURL)
				return diskHeaderKey{
					targetID:      selTarget.ID,
					hasTarget:     hasTarget,
					inBrowse:      inBrowse,
					hasCachedTree: cachedTree != nil,
					treeEngine:    eng,
					treeElapsed:   elapsed,
					treeSkipped:   skipped,
					rulesCount:    rulesStatus.TotalRules,
					scanning:      m.diskWS.Scanning,
					lockOpen:      an.DiskLockPanelOpen,
					exportBusy:    an.DiskExportBusy,
					locale:        m.effectiveLocale(),
				}
			}, func(hk diskHeaderKey) {
				selTarget, hasTarget := m.selectedDiskTarget()
				tree := m.diskWS.ActiveTree
				inBrowse := hk.inBrowse
				an := m.ensureAnalytics()

				ui.Row().Selectable().Style(style.Width(style.Fill), style.Padding(6, 11), style.Gap(8), style.Radius(10), style.Align(style.Center), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.ShadowCard}), style.NoShrink(true)).Children(func() {
					ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Align(style.Center), style.Gap(7), style.Wrap(true)).Children(func() {
						ui.Icon(uikit.IconDisk).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(i18n.T("t_disk_title")).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
						if inBrowse {
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_disk_browse_badge"))
						} else if tree != nil {
							m.renderDiskEngineBadge(p, tree.Engine)
							uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_disk_badge_scanned_ms", i18n.Args{"ms": tree.ElapsedMs}))
							if tree.SkippedDirs > 0 {
								uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_disk_badge_skipped", i18n.Args{"count": tree.SkippedDirs}))
							}
						}
						if disklens.IsProcessElevated() {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_disk_badge_admin_ready"))
						}
					})

					ui.Row().Style(style.Gap(6), style.NoShrink(true), style.Align(style.Center), style.Wrap(true)).Children(func() {
						uikit.RenderPillButton(p, "disk-lock-inspect", uikit.IconKey, i18n.T("t_sysops_disk_btn_check_lock"), an.DiskLockPanelOpen, func() {
							curTree := m.diskWS.ActiveTree
							m.TriggerLockInspect(curTree, m.diskWS.BrowseMode || curTree == nil)
							m.headerRev.Bump()
						})

						if !inBrowse && tree != nil {
							uikit.RenderPillButton(p, "disk-exp-csv", uikit.IconDownload, i18n.T("t_sysops_disk_btn_export_csv"), an.DiskExportBusy, func() {
								m.ExportReportAsync(tree, "csv")
								m.headerRev.Bump()
							})
							uikit.RenderPillButton(p, "disk-exp-json", uikit.IconDownload, i18n.T("t_sysops_disk_btn_export_json"), an.DiskExportBusy, func() {
								m.ExportReportAsync(tree, "json")
								m.headerRev.Bump()
							})
						}
						uikit.RenderPillButton(p, "disk-rules-mgr", uikit.IconTag, i18n.Tf("t_disk_btn_rules_mgr", i18n.Args{"count": hk.rulesCount}), false, func() {
							m.OpenRulesModal()
							m.modalRev.Bump()
						})

						if hk.scanning {
							uikit.RenderDangerAction(p, "disk-stop", uikit.IconStop, i18n.T("t_disk_btn_stop"), func() {
								m.StopDiskScan()
								m.headerRev.Bump()
								uikit.BumpChrome()
							})
						} else if hasTarget {
							scanLbl := i18n.T("t_disk_browse_btn_analyze")
							if hk.hasCachedTree {
								scanLbl = i18n.T("t_disk_btn_rescan")
							}
							if selTarget.Kind == disklens.TargetDrive && selTarget.SupportsMFT && !disklens.IsProcessElevated() {
								uikit.RenderPillButton(p, "disk-start-walk", uikit.IconPlay, scanLbl, false, func() {
									m.StartDiskScan(selTarget, false, false)
									m.headerRev.Bump()
									m.sidebarRev.Bump()
									uikit.BumpChrome()
								})
								uikit.RenderPrimaryAction(p, "disk-mft-uac", uikit.IconBolt, i18n.T("t_disk_btn_mft_fast"), func() {
									m.startDiskScanInternal(selTarget, true, true, true)
									m.headerRev.Bump()
									m.sidebarRev.Bump()
									uikit.BumpChrome()
								})
							} else {
								uikit.RenderPrimaryAction(p, "disk-start", uikit.IconBolt, scanLbl, func() {
									if m.isDemo() {
										m.selectDiskTarget(selTarget, true)
										m.bumpAllScoped()
										uikit.BumpChrome()
									} else {
										preferMFT := selTarget.SupportsMFT && disklens.IsProcessElevated()
										m.StartDiskScan(selTarget, preferMFT, false)
										m.headerRev.Bump()
										m.sidebarRev.Bump()
										uikit.BumpChrome()
									}
								})
							}
						}
					})
				})
			})

			// 扫描进度条 / 错误提示条
			type diskScanBannerKey struct {
				scanning bool
				stage    string
				engine   disklens.ScanEngine
				files    uint64
				dirs     uint64
				bytes    int64
				pctMilli int
				scanErr  string
				locale   string
			}
			ui.DynamicOn(func() diskScanBannerKey {
				m.headerRev.Track()
				pr := m.diskWS.Progress
				return diskScanBannerKey{
					scanning: m.diskWS.Scanning,
					stage:    pr.Stage,
					engine:   pr.Engine,
					files:    pr.FilesScanned,
					dirs:     pr.DirsScanned,
					bytes:    pr.BytesScanned,
					pctMilli: int(pr.Percent * 1000),
					scanErr:  m.diskWS.ScanErr,
					locale:   m.effectiveLocale(),
				}
			}, func(sk diskScanBannerKey) {
				if sk.scanning {
					m.renderDiskScanningBanner(p)
				} else if sk.scanErr != "" {
					ui.Row().Selectable().Style(style.Width(style.Fill), style.Padding(6, 11), style.Gap(8), style.Radius(9), style.Align(style.Center), style.Background(p.DangerSoft), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(0.35)), style.NoShrink(true)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Danger), style.NoShrink(true))
						ui.Text(sk.scanErr).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger), style.Grow(1))
						uikit.RenderPillButton(p, "disk-err-dismiss", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							m.diskWS.ScanErr = ""
							m.headerRev.Bump()
						})
					})
				}
			})

			// 后台非阻塞删除实时进度条：仅随任务启停/模式/任务序号/语种重建外壳，
			// 65ms 实时进度刷新仅更新响应式文本与底部 3.5px 进度条，绝不销毁重建「取消删除」按钮导致点击丢失。
			type diskDeleteBannerShellKey struct {
				active    bool
				permanent bool
				jobSeq    uint64
				locale    string
			}
			ui.DynamicOn(func() diskDeleteBannerShellKey {
				m.headerRev.Track()
				dj := &m.diskWS.DeleteJob
				if !dj.Active {
					return diskDeleteBannerShellKey{}
				}
				return diskDeleteBannerShellKey{
					active:    true,
					permanent: dj.Permanent,
					jobSeq:    dj.JobSeq,
					locale:    m.effectiveLocale(),
				}
			}, func(dk diskDeleteBannerShellKey) {
				if dk.active {
					m.renderDiskDeletingBanner(p)
				}
			})

			// 主动查锁输入条（独立 Show，避免打字期间被扫描或列表选择打断失焦）
			ui.Show(func() bool {
				m.headerRev.Track()
				return m.ensureAnalytics().DiskLockPanelOpen
			}, func() {
				m.renderDiskQuickLockBar(p)
			})

			// WSL VHDX 可回收空间横幅
			type diskVHDXBannerKey struct {
				show     bool
				reclaim  int64
				physical int64
				logical  int64
				locale   string
			}
			ui.DynamicOn(func() diskVHDXBannerKey {
				m.headerRev.Track()
				m.contentRev.Track()
				tree := m.diskWS.ActiveTree
				inBrowse := m.diskWS.BrowseMode || tree == nil
				if inBrowse || tree == nil || tree.VHDX == nil || tree.VHDX.ReclaimableBytes < 256<<20 {
					return diskVHDXBannerKey{}
				}
				return diskVHDXBannerKey{
					show:     true,
					reclaim:  tree.VHDX.ReclaimableBytes,
					physical: tree.VHDX.PhysicalBytes,
					logical:  tree.VHDX.LogicalUsedBytes,
					locale:   m.effectiveLocale(),
				}
			}, func(vk diskVHDXBannerKey) {
				if vk.show && m.diskWS.ActiveTree != nil && m.diskWS.ActiveTree.VHDX != nil {
					m.renderDiskVHDXBanner(p, m.diskWS.ActiveTree.VHDX)
				}
			})

			// 子页签与筛选工具栏（仅当当前目标存在已分析缓存树时显示）
			type diskToolbarKey struct {
				hasCached  bool
				inBrowse   bool
				subTab     int
				topCount   int
				appCount   int
				loCount    int
				min100MB   bool
				safety     disklens.SafetyFilter
				isWSL      bool
				excludeMnt bool
				locale     string
			}
			ui.DynamicOn(func() diskToolbarKey {
				m.headerRev.Track()
				m.sidebarRev.Track()
				m.contentRev.Track()
				selTarget, hasTarget := m.selectedDiskTarget()
				var cachedTree *disklens.ScanTree
				if hasTarget {
					cachedTree = m.diskWS.AnalyzedTrees[selTarget.ID]
				}
				if cachedTree == nil {
					return diskToolbarKey{}
				}
				inBrowse := m.diskWS.BrowseMode || m.diskWS.ActiveTree == nil
				return diskToolbarKey{
					hasCached:  true,
					inBrowse:   inBrowse,
					subTab:     m.diskWS.SubTab,
					topCount:   len(cachedTree.TopFiles),
					appCount:   len(cachedTree.AppAggregates),
					loCount:    len(cachedTree.Leftovers),
					min100MB:   m.diskWS.MinSize100MB,
					safety:     m.diskWS.SafetyFilter,
					isWSL:      cachedTree.Target.Kind == disklens.TargetWSL,
					excludeMnt: m.config().DiskLens.ExcludeWSLMnt,
					locale:     m.effectiveLocale(),
				}
			}, func(tk diskToolbarKey) {
				if !tk.hasCached {
					return
				}
				selTarget, hasTarget := m.selectedDiskTarget()
				if !hasTarget {
					return
				}
				if cachedTree := m.diskWS.AnalyzedTrees[selTarget.ID]; cachedTree != nil {
					m.renderDiskToolbar(p, cachedTree, tk.inBrowse)
				}
			})

			// 主内容区（按 browse / analysis 子页签与语言挂载，不因点击/选中/后台刷新重建外层 ScrollView）
			type diskModeSlotKey struct {
				inBrowse       bool
				hasTarget      bool
				targetsLoading bool
				subTab         int
				locale         string
			}
			ui.DynamicOn(func() diskModeSlotKey {
				m.headerRev.Track()
				m.sidebarRev.Track()
				m.contentRev.Track()
				_, hasTarget := m.selectedDiskTarget()
				tree := m.diskWS.ActiveTree
				inBrowse := m.diskWS.BrowseMode || tree == nil
				return diskModeSlotKey{
					inBrowse:       inBrowse,
					hasTarget:      hasTarget,
					targetsLoading: !hasTarget && m.diskWS.TargetsLoading,
					subTab:         m.diskWS.SubTab,
					locale:         m.effectiveLocale(),
				}
			}, func(mk diskModeSlotKey) {
				if mk.inBrowse {
					if !mk.hasTarget {
						ui.Column().Selectable().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(8), style.Padding(24)).Children(func() {
							if mk.targetsLoading {
								ui.Icon(uikit.IconRefresh).Style(uikit.SizeAttr(24, 24), style.TextColor(p.Accent))
								ui.Text(i18n.Tf("t_disk_scanning_title", i18n.Args{"target": i18n.T("t_disk_title")})).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.TextSecondary))
							} else {
								ui.Icon(uikit.IconDisk).Style(uikit.SizeAttr(32, 32), style.TextColor(p.TextMuted))
								ui.Text(i18n.T("t_disk_empty_title")).Style(style.FontSize(p.FS(14.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
								ui.Text(i18n.T("t_disk_empty_desc")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary))
							}
						})
						return
					}
					m.renderDiskBrowseWorkspace(p)
					return
				}

				if tree := m.diskWS.ActiveTree; tree != nil {
					m.ensureDiskGrowthTracked(tree)
				}

				ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Gap(6)).Children(func() {
					ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Radius(10), style.Overflow(style.Clip), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
						// 顶部内联统计条
						type summaryStripKey struct {
							tree        *disklens.ScanTree
							treeRev     uint64
							freeBytes   int64
							subTab      int
							safety      disklens.SafetyFilter
							hasExpanded bool
							locale      string
						}
						ui.DynamicOn(func() summaryStripKey {
							m.contentRev.Track()
							m.headerRev.Track()
							tr := m.diskWS.ActiveTree
							if tr == nil {
								return summaryStripKey{}
							}
							return summaryStripKey{
								tree:        tr,
								treeRev:     tr.Revision,
								freeBytes:   tr.Target.FreeBytes,
								subTab:      m.diskWS.SubTab,
								safety:      m.diskWS.SafetyFilter,
								hasExpanded: len(m.diskWS.Expanded) > 0,
								locale:      m.effectiveLocale(),
							}
						}, func(sk summaryStripKey) {
							if sk.tree != nil {
								m.renderDiskInlineSummaryStrip(p, sk.tree)
							}
						})

						switch mk.subTab {
						case 1:
							m.renderDiskTopFilesTab(p)
						case 2:
							m.renderDiskByAppTab(p)
						case 3:
							m.renderDiskLeftoversTab(p)
						case 4:
							m.renderDiskDuplicatesTab(p)
						case 5:
							m.renderDiskExtensionsTab(p)
						case 6:
							m.renderDiskGrowthDiffTab(p)
						default:
							m.renderDiskTreeTab(p)
						}
					})

					// 底部批量操作条 / 单项属性检视条
					type diskFooterKey struct {
						tree       *disklens.ScanTree
						treeRev    uint64
						selSeq     uint64
						selNode    uint32
						selCnt     int
						subTab     int
						recycleSeq uint64
						query      string
						locale     string
					}
					ui.DynamicOn(func() diskFooterKey {
						m.contentRev.Track()
						uikit.TrackQuery()
						tr := m.diskWS.ActiveTree
						if tr == nil {
							return diskFooterKey{}
						}
						return diskFooterKey{
							tree:       tr,
							treeRev:    tr.Revision,
							selSeq:     m.diskWS.SelectionSeq,
							selNode:    m.diskWS.SelectedNode,
							selCnt:     len(m.diskWS.SelectedSet),
							subTab:     m.diskWS.SubTab,
							recycleSeq: m.diskWS.recycleMetaSeq,
							query:      m.activeQuery(),
							locale:     m.effectiveLocale(),
						}
					}, func(fk diskFooterKey) {
						if fk.tree == nil {
							return
						}
						selSum := m.diskEffectiveSelection(fk.tree)
						if len(selSum.All) > 1 {
							m.renderDiskBatchBar(p, fk.tree, selSum)
						} else if len(selSum.All) == 1 {
							m.renderDiskInspectorBar(p, fk.tree, selSum.All[0])
						}
					})
				})
			})
		})
	})
}

func (m *Module) handleDiskShortcuts(tree *disklens.ScanTree, inBrowse bool) {
	if m.hasBlockingModal() {
		return
	}
	canHandle := func() bool {
		c := ui.Current()
		if c == nil || m.hasBlockingModal() || c.FocusTakesText() {
			return false
		}
		if m.host != nil && m.host.ActiveModule() != host.ModuleDisk {
			return false
		}
		return true
	}
	if inBrowse {
		if m.diskWS.BrowseLoading {
			return
		}
		if m.diskBrowseSelectedCount() > 0 {
			ui.Shortcut(0, ui.KeyEscape, uikit.Action(func() {
				if !canHandle() {
					return
				}
				m.clearDiskBrowseSelection()
				m.contentRev.Bump()
			}))
		}
		visible := m.filteredDiskBrowseEntries()
		if len(visible) > 0 {
			ui.Shortcut(ui.Cmd, ui.KeyA, uikit.Action(func() {
				if !canHandle() {
					return
				}
				m.toggleDiskBrowseSelectAll(visible)
				m.contentRev.Bump()
			}))
		}
		ui.Shortcut(0, ui.KeyBackspace, uikit.Action(func() {
			if !canHandle() {
				return
			}
			if parent, ok := disklens.ParentDirPath(m.diskWS.BrowseTarget, m.diskWS.BrowsePath); ok {
				m.openDiskBrowseDir(m.diskWS.BrowseTarget, parent)
				m.contentRev.Bump()
			}
		}))
		sum := m.diskBrowseSelection()
		if len(sum.All) == 1 {
			entry := sum.All[0]
			ui.Shortcut(0, ui.KeyF2, uikit.Action(func() {
				if !canHandle() {
					return
				}
				m.OpenRenameModal(m.diskWS.BrowseTarget, entry.FullPath, entry.Name, true, 0)
				m.modalRev.Bump()
			}))
		}
		if len(sum.All) > 0 {
			selected := sum.All
			ui.Shortcut(ui.Shift, ui.KeyDelete, uikit.Action(func() {
				if !canHandle() {
					return
				}
				m.OpenBrowseDeleteModal(selected, true)
				m.modalRev.Bump()
			}))
			ui.Shortcut(0, ui.KeyDelete, uikit.Action(func() {
				if !canHandle() {
					return
				}
				m.OpenBrowseDeleteModal(selected, false)
				m.modalRev.Bump()
			}))
		}
		return
	}

	if tree == nil {
		return
	}
	if m.diskSelectedCount() > 0 {
		ui.Shortcut(0, ui.KeyEscape, uikit.Action(func() {
			if !canHandle() {
				return
			}
			m.clearDiskSelection()
			m.contentRev.Bump()
		}))
	}
	ui.Shortcut(ui.Cmd, ui.KeyA, uikit.Action(func() {
		if !canHandle() {
			return
		}
		visible := m.diskVisibleOrderIDs(tree)
		if len(visible) > 0 {
			m.toggleDiskSelectAllVisible(visible)
			m.contentRev.Bump()
		}
	}))
	selSum := m.diskEffectiveSelection(tree)
	if len(selSum.All) == 1 {
		idx := selSum.All[0]
		ui.Shortcut(0, ui.KeyF2, uikit.Action(func() {
			if !canHandle() {
				return
			}
			m.OpenRenameModal(tree.Target, tree.FullPath(idx), tree.NodeName(idx), false, idx)
			m.modalRev.Bump()
		}))
	}
	if len(selSum.All) > 0 {
		ui.Shortcut(ui.Shift, ui.KeyDelete, uikit.Action(func() {
			if !canHandle() {
				return
			}
			m.OpenDeleteSelectedModal(true)
			m.modalRev.Bump()
		}))
		ui.Shortcut(0, ui.KeyDelete, uikit.Action(func() {
			if !canHandle() {
				return
			}
			m.OpenDeleteSelectedModal(false)
			m.modalRev.Bump()
		}))
	}
}

func (m *Module) renderDiskEngineBadge(p uikit.Palette, eng disklens.ScanEngine) {
	switch eng {
	case disklens.EngineMFT:
		uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_disk_engine_mft"))
	case disklens.EngineWSLHelper:
		uikit.RenderBadge(p, p.CyanSoft, p.Cyan, i18n.T("t_disk_engine_wsl_helper"))
	case disklens.EngineWSLFallback:
		uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_disk_engine_wsl_fallback"))
	case disklens.EngineDemo:
		uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_disk_engine_demo"))
	default:
		uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_disk_engine_walk"))
	}
}

func (m *Module) renderDiskScanningBanner(p uikit.Palette) {
	pr := m.diskWS.Progress

	ui.Column().Style(style.Width(style.Fill), style.Padding(7, 11), style.Gap(4), style.Radius(9), style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder), style.NoShrink(true)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {

			ui.Icon(uikit.IconRefresh).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Accent), style.NoShrink(true))

			ui.Text(i18n.Tf("t_disk_scanning_title", i18n.Args{"target": pr.Stage})).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
			m.renderDiskEngineBadge(p, pr.Engine)
			stats := i18n.Tf("t_disk_scanning_stats", i18n.Args{
				"files": disklens.FormatCount(pr.FilesScanned),
				"dirs":  disklens.FormatCount(pr.DirsScanned),
				"size":  disklens.FormatBytes(pr.BytesScanned),
			})

			ui.Text(stats).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.NoShrink(true), style.SingleLine(true))
		})
		pct := pr.Percent
		if pct <= 0.04 {
			pct = 0.35
		}
		if pct > 1 {
			pct = 1
		}

		ui.Box().Style(style.Width(style.Fill), style.Height(3.5), style.Radius(99), style.Background(p.Card), style.Overflow(style.Clip)).Children(func() {

			ui.Box().Style(style.Width(style.Percent(pct*100)), style.Height(3.5), style.Radius(99), style.Background(p.Accent))
		})
	})
}

func (m *Module) renderDiskDeletingBanner(p uikit.Palette) {
	dj := &m.diskWS.DeleteJob

	bgCol := p.AccentSoft
	borderCol := p.AccentBorder
	barCol := p.Accent
	if dj.Permanent {
		bgCol = p.DangerSoft
		borderCol = p.Danger.Alpha(0.35)
		barCol = p.Danger
	}

	bannerTitle := func() string {
		m.headerRev.Track()
		if dj.Cancelling {
			return i18n.T("t_disk_del_bg_cancelling")
		}
		if len(dj.Items) <= 1 {
			name := ""
			if len(dj.Items) == 1 {
				name = dj.Items[0].Name
				if name == "" {
					name = dj.Items[0].Path
				}
			}
			if dj.Permanent {
				return i18n.Tf("t_disk_del_bg_title_perm", i18n.Args{"name": name})
			}
			return i18n.Tf("t_disk_del_bg_title_recycle", i18n.Args{"name": name})
		}
		if dj.Permanent {
			return i18n.Tf("t_disk_del_bg_title_batch_perm", i18n.Args{"count": len(dj.Items)})
		}
		return i18n.Tf("t_disk_del_bg_title_batch_recycle", i18n.Args{"count": len(dj.Items)})
	}

	bannerStats := func() string {
		m.headerRev.Track()
		pr := dj.Progress
		if !dj.Permanent {
			totalItems := pr.ItemsTotal
			if totalItems <= 0 {
				totalItems = len(dj.Items)
			}
			return i18n.Tf("t_disk_del_bg_stats_recycle", i18n.Args{
				"done":  pr.ItemsRecycled,
				"total": totalItems,
				"size":  disklens.FormatBytes(dj.TotalBytes),
			})
		}
		if pr.FilesDeleted > 0 || pr.DirsDeleted > 0 || pr.BytesFreed > 0 {
			return i18n.Tf("t_disk_del_bg_stats", i18n.Args{
				"files": disklens.FormatCount(pr.FilesDeleted),
				"dirs":  disklens.FormatCount(pr.DirsDeleted),
				"size":  disklens.FormatBytes(pr.BytesFreed),
			})
		}
		totalItems := pr.ItemsTotal
		if totalItems <= 0 {
			totalItems = len(dj.Items)
		}
		return i18n.Tf("t_disk_del_bg_stats_items", i18n.Args{
			"done":  pr.ItemsDone,
			"total": totalItems,
			"size":  disklens.FormatBytes(dj.TotalBytes),
		})
	}

	ui.Column().Key("disk-del-banner").Selectable().Style(
		style.Width(style.Fill),
		style.Padding(7, 11),
		style.Gap(5),
		style.Radius(9),
		style.Background(bgCol),
		style.BorderWidth(1),
		style.BorderColor(borderCol),
		style.NoShrink(true),
	).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
			uikit.RenderLoadingDots("disk-del-dots", barCol, 3.5)
			ui.Text(bannerTitle).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1), style.MinWidth(0), style.SingleLine(true))
			ui.Show(func() bool {
				m.headerRev.Track()
				return len(m.diskWS.DeleteQueue) > 0
			}, func() {
				ui.Box().Style(style.Padding(2, 7), style.Radius(99), style.Background(p.Card), style.NoShrink(true)).Children(func() {
					ui.Text(func() string {
						m.headerRev.Track()
						return i18n.Tf("t_disk_del_bg_queued", i18n.Args{"count": len(m.diskWS.DeleteQueue)})
					}).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true))
				})
			})
			ui.Text(bannerStats).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.NoShrink(true), style.SingleLine(true))
			ui.Show(func() bool {
				m.headerRev.Track()
				return !dj.Cancelling
			}, func() {
				uikit.RenderPillButton(p, "disk-del-cancel", uikit.IconStop, i18n.T("t_disk_del_btn_cancel"), false, func() {
					m.CancelDiskDelete()
				})
			})
		})

		ui.Show(func() bool {
			m.headerRev.Track()
			return dj.Progress.CurrentPath != ""
		}, func() {
			ui.Text(func() string {
				m.headerRev.Track()
				return dj.Progress.CurrentPath
			}).Style(
				style.FontSize(p.FS(10.5)),
				style.Font(p.Mono()),
				style.FontWeight(style.Weight(p.MonoWeight())),
				style.TextColor(p.TextMuted),
				style.SingleLine(true),
			).Direction(ui.LeftToRight)
		})

		type delBarKey struct {
			determinate bool
			cancelling  bool
			pctStep     int
		}
		ui.DynamicOn(func() delBarKey {
			m.headerRev.Track()
			pr := dj.Progress
			var pct float32
			determinate := false
			if dj.Permanent {
				if dj.TotalFilesEst > 0 && pr.FilesDeleted > 0 {
					if fPct := float32(pr.FilesDeleted) / float32(dj.TotalFilesEst); fPct > pct {
						pct = fPct
					}
					determinate = true
				}
				if dj.TotalBytes > 0 && pr.BytesFreed > 0 {
					if bPct := float32(pr.BytesFreed) / float32(dj.TotalBytes); bPct > pct {
						pct = bPct
					}
					determinate = true
				}
			}
			if pr.ItemsTotal > 1 && pr.ItemsDone > 0 {
				if iPct := float32(pr.ItemsDone) / float32(pr.ItemsTotal); iPct > pct {
					pct = iPct
				}
				determinate = true
			}
			if pct < 0.04 {
				pct = 0.04
			}
			if pct > 0.98 {
				pct = 0.98
			}
			return delBarKey{
				determinate: determinate,
				cancelling:  dj.Cancelling,
				pctStep:     int(pct * 200),
			}
		}, func(bk delBarKey) {
			if bk.determinate && !bk.cancelling {
				pct := float32(bk.pctStep) / 200.0
				ui.Box().Style(style.Width(style.Fill), style.Height(3.5), style.Radius(99), style.Background(p.Card), style.Overflow(style.Clip)).Direction(ui.LeftToRight).Children(func() {
					ui.Box().Style(style.Width(style.Percent(pct*100)), style.Height(3.5), style.Radius(99), style.Background(barCol))
				})
			} else {
				uikit.RenderIndeterminateBar(p, "disk-del-ibar", barCol, 3.5)
			}
		})
	})
}

func (m *Module) renderDiskVHDXBanner(p uikit.Palette, v *disklens.VHDXSummary) {

	ui.Row().Selectable().Style(style.Width(style.Fill), style.Padding(6, 11), style.Gap(10), style.Radius(9), style.Align(style.Center), style.Background(p.WarningSoft), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.35)), style.NoShrink(true)).Children(func() {

		ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Warning), style.NoShrink(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {

			ui.Text(i18n.Tf("t_disk_vhdx_banner_title", i18n.Args{
				"reclaim": disklens.FormatBytes(v.ReclaimableBytes),
			})).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))

			ui.Text(i18n.Tf("t_disk_vhdx_banner_desc", i18n.Args{
				"physical": disklens.FormatBytes(v.PhysicalBytes),
				"used":     disklens.FormatBytes(v.LogicalUsedBytes),
			})).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextSecondary), style.SingleLine(true))
		})
		uikit.RenderPrimaryAction(p, "disk-vhdx-compact", uikit.IconDisk, i18n.T("t_disk_vhdx_btn_compact"), func() {
			m.openDiskVHDXCompactModal()
			m.modalRev.Bump()
		})

	})
}

func (m *Module) renderDiskInlineSummaryStrip(p uikit.Palette, tree *disklens.ScanTree) {
	root := tree.Nodes[0]
	safeBytes := m.diskSafetySummary(tree)
	itemsSummary := i18n.Tf("t_disk_kpi_items_sub", i18n.Args{
		"dirs":  disklens.FormatCount(uint64(root.DirCount)),
		"files": disklens.FormatCount(uint64(root.FileCount)),
	})

	ui.Row().Style(style.Width(style.Fill), style.MinHeight(29), style.Padding(4, 12), style.Gap(8), style.Align(style.Center), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {

		ui.Text(tree.RootPrefix).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(700))), style.TextColor(p.Text), style.SingleLine(true), style.NoShrink(true)).Direction(ui.LeftToRight)

		ui.Text("·").Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted), style.NoShrink(true))

		ui.Text(i18n.Tf("t_disk_stat_inline_alloc", i18n.Args{"size": disklens.FormatBytes(root.AllocSize)})).
			Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.Accent), style.SingleLine(true), style.NoShrink(true))

		if freeB := tree.Target.FreeBytes; freeB > 0 {

			ui.Text("·").Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted), style.NoShrink(true))
			freeCol := p.Success
			if freeB < 10<<30 {
				freeCol = p.Danger
			} else if freeB < 25<<30 {
				freeCol = p.Warning
			}

			ui.Text(i18n.Tf("t_disk_sidebar_free", i18n.Args{"free": disklens.FormatBytes(freeB)})).
				Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(freeCol), style.SingleLine(true), style.NoShrink(true))
		}

		ui.Text("·").Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted), style.NoShrink(true))

		ui.Text(i18n.Tf("t_disk_stat_inline_logic", i18n.Args{"size": disklens.FormatBytes(root.LogicalSize)})).
			Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.SingleLine(true), style.NoShrink(true))

		ui.Text("·").Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted), style.NoShrink(true))

		ui.Text(itemsSummary).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true), style.Shrink(1))

		ui.Spacer()

		if safeBytes > 0 {
			safeActive := m.diskWS.SubTab == 0 && m.diskWS.SafetyFilter == disklens.FilterSafetySafe
			safeLbl := i18n.Tf("t_disk_stat_inline_safe", i18n.Args{"size": disklens.FormatBytes(safeBytes)})
			var btnState style.Attr
			if safeActive {
				btnState = style.Of(
					style.Background(p.Success),
					style.BorderWidth(1),
					style.BorderColor(p.Success),
				)
			} else {
				btnState = style.Of(
					style.Background(p.SuccessSoft),
					style.BorderWidth(1),
					style.BorderColor(p.Success.Alpha(0.28)),
					style.Hover(style.BorderColor(p.Success.Alpha(0.55))),
				)
			}
			btn := ui.ButtonBase().Key("dstat-safe").Style(
				style.Padding(2, 8),
				style.Radius(99),
				style.Align(style.Center),
				style.Cursor(style.CursorPointer),
				style.NoShrink(true),
				btnState,
			).Label(safeLbl)
			btn.Children(func() {
				fg := p.Success
				if safeActive {
					fg = style.Hex("#FFFFFF")
				}

				ui.Text(safeLbl).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(fg), style.SingleLine(true))
			})
			btn.OnClick(uikit.Action(func() {
				m.diskWS.SubTab = 0
				if safeActive {
					m.diskWS.SafetyFilter = disklens.FilterSafetyAll
				} else {
					m.diskWS.SafetyFilter = disklens.FilterSafetySafe
				}
				m.diskWS.FlatDirty = true
				m.headerRev.Bump()
				m.contentRev.Bump()
			}))
		}

		if m.diskWS.SubTab == 0 && len(m.diskWS.Expanded) > 0 {
			uikit.RenderPillButton(p, "disk-collapse-all", nil, i18n.T("t_disk_btn_collapse_all"), false, func() {
				m.diskWS.Expanded = make(map[uint32]bool, 32)
				m.diskWS.FlatDirty = true
				m.headerRev.Bump()
				m.contentRev.Bump()
			})

		}
	})
}

func (m *Module) renderDiskToolbar(p uikit.Palette, tree *disklens.ScanTree, inBrowse bool) {
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true), style.NoShrink(true)).Children(func() {
		tabs := []struct {
			idx   int
			label string
		}{
			{0, i18n.T("t_disk_tab_tree")},
			{1, i18n.Tf("t_disk_tab_top_files", i18n.Args{"count": len(tree.TopFiles)})},
			{2, i18n.Tf("t_disk_tab_by_app", i18n.Args{"count": len(tree.AppAggregates)})},
			{3, i18n.Tf("t_disk_tab_leftovers", i18n.Args{"count": len(tree.Leftovers)})},
			{4, i18n.T("t_sysops_disk_tab_dups")},
			{5, i18n.T("t_sysops_disk_tab_exts")},
			{6, i18n.T("t_sysops_disk_tab_growth")},
		}
		ui.Row().Style(style.Gap(4), style.Align(style.Center), style.Wrap(true)).Children(func() {
			uikit.RenderPillButton(p, "dtab-browse", uikit.IconFolder, i18n.T("t_disk_browse_btn_browse_mode"), inBrowse, func() {
				m.switchDiskToBrowseMode()
				m.headerRev.Bump()
				m.contentRev.Bump()
			})

			for _, tb := range tabs {
				tbCopy := tb
				active := !inBrowse && m.diskWS.SubTab == tbCopy.idx
				uikit.RenderPillButton(p, fmt.Sprintf("dtab-%d", tbCopy.idx), nil, tbCopy.label, active, func() {
					m.diskWS.SubTab = tbCopy.idx
					if inBrowse {
						m.switchDiskToAnalysisMode()
					}
					m.headerRev.Bump()
					m.contentRev.Bump()
					m.analyticsRev.Bump()
				})
			}
		})

		ui.Spacer()

		if !inBrowse {
			ui.Row().Style(style.Gap(4), style.Align(style.Center), style.Wrap(true)).Children(func() {
				uikit.RenderToggleChip(p, "dflt-100m", i18n.T("t_disk_filter_gt_100mb"), m.diskWS.MinSize100MB, func() {
					m.diskWS.MinSize100MB = !m.diskWS.MinSize100MB
					m.diskWS.SubTab = 0
					m.diskWS.FlatDirty = true
					m.headerRev.Bump()
					m.contentRev.Bump()
				})

				safetyFilters := []struct {
					key   string
					val   disklens.SafetyFilter
					label string
				}{
					{"safe", disklens.FilterSafetySafe, diskSafetyLabel(disklens.SafetySafe)},
					{"reauth", disklens.FilterSafetyReauth, diskSafetyLabel(disklens.SafetyReauth)},
					{"caution", disklens.FilterSafetyCaution, diskSafetyLabel(disklens.SafetyCaution)},
				}
				for _, sf := range safetyFilters {
					sfCopy := sf
					active := m.diskWS.SubTab == 0 && m.diskWS.SafetyFilter == sfCopy.val
					uikit.RenderToggleChip(p, "dflt-s-"+sfCopy.key, sfCopy.label, active, func() {
						m.diskWS.SubTab = 0
						if active {
							m.diskWS.SafetyFilter = disklens.FilterSafetyAll
						} else {
							m.diskWS.SafetyFilter = sfCopy.val
						}
						m.diskWS.FlatDirty = true
						m.headerRev.Bump()
						m.contentRev.Bump()
					})
				}
			})
		}

		if tree.Target.Kind == disklens.TargetWSL {
			curExclude := m.config().DiskLens.ExcludeWSLMnt
			uikit.RenderToggleChip(p, "dwsl-mnt", i18n.T("t_disk_exclude_wsl_mnt"), curExclude, func() {
				if m.host != nil {
					m.host.UpdateConfig(func(cfg *appcfg.Config) {
						cfg.DiskLens.ExcludeWSLMnt = !curExclude
					})
					m.host.SaveConfigAsync()
				}
				m.headerRev.Bump()
			})
		}
	})
}

func renderDiskCheckboxReactive(p uikit.Palette, key string, isChecked func() bool, label string, onClick func()) {
	box := ui.ButtonBase().Key(key).Style(
		uikit.SizeAttr(16, 16),
		style.Radius(4),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
		style.BorderWidth(1),
		style.Background(func() style.Color {
			if isChecked() {
				return p.Accent
			}
			return p.Card
		}),
		style.BorderColor(func() style.Color {
			if isChecked() {
				return p.Accent
			}
			return p.BorderStrong
		}),
		style.Hover(style.BorderColor(p.Accent)),
	).Label(label)
	box.Children(func() {
		ui.Show(isChecked, func() {
			ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(10, 10), style.TextColor(style.Hex("#FFFFFF")))
		})
	})
	if onClick != nil {
		box.OnClick(uikit.Action(onClick))
	}
}

func (m *Module) renderDiskTreeTab(p uikit.Palette) {
	// 面包屑导航栏
	type treeCrumbKey struct {
		tree      *disklens.ScanTree
		treeRev   uint64
		drillRoot uint32
		locale    string
	}
	ui.DynamicOn(func() treeCrumbKey {
		m.contentRev.Track()
		tr := m.diskWS.ActiveTree
		if tr == nil || m.diskWS.DrillRoot == 0 {
			return treeCrumbKey{}
		}
		return treeCrumbKey{
			tree:      tr,
			treeRev:   tr.Revision,
			drillRoot: m.diskWS.DrillRoot,
			locale:    m.effectiveLocale(),
		}
	}, func(ck treeCrumbKey) {
		if ck.tree == nil || ck.drillRoot == 0 {
			return
		}
		ui.Row().Style(style.Width(style.Fill), style.Padding(5, 12), style.Gap(6), style.Align(style.Center), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			uikit.RenderPillButton(p, "disk-up", uikit.IconArrowUp, i18n.T("t_disk_btn_parent_dir"), false, func() {
				m.drillUpDiskNode()
				m.contentRev.Bump()
			})

			crumbs := ck.tree.Breadcrumb(ck.drillRoot)
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(3), style.Align(style.Center), style.Overflow(style.Clip)).Direction(ui.LeftToRight).Children(func() {
				for i, cr := range crumbs {
					if i > 0 {
						ui.Text(">").Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.NoShrink(true))
					}
					item := cr
					btn := ui.ButtonBase().Key(fmt.Sprintf("dcrumb-%d", item.NodeIdx)).Style(
						style.Padding(2, 6),
						style.Radius(5),
						style.Cursor(style.CursorPointer),
						style.NoShrink(true),
						style.Hover(style.Background(p.Card)),
					).Label(item.Name)
					btn.Children(func() {
						col := p.TextSecondary
						if i == len(crumbs)-1 {
							col = p.Text
						}
						ui.Text(item.Name).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(col), style.SingleLine(true))
					})
					btn.OnClick(uikit.Action(func() {
						m.drillIntoDiskNode(item.NodeIdx)
						m.contentRev.Bump()
					}))
				}
			})
		})
	})

	// 列表区（选择变更不重建 ui.List，且 ui.List 自带 TrackScroll(m.diskWS.TreeScroll) 保持滚动位置）
	type treeListKey struct {
		tree      *disklens.ScanTree
		treeRev   uint64
		flatSeq   uint64
		flatDirty bool
		drillRoot uint32
		sortCol   disklens.SortColumn
		sortAsc   bool
		safety    disklens.SafetyFilter
		min100MB  bool
		query     string
		locale    string
	}
	ui.DynamicOn(func() treeListKey {
		m.contentRev.Track()
		uikit.TrackQuery()
		tr := m.diskWS.ActiveTree
		var rev uint64
		if tr != nil {
			rev = tr.Revision
		}
		return treeListKey{
			tree:      tr,
			treeRev:   rev,
			flatSeq:   m.diskWS.FlatRowsSeq,
			flatDirty: m.diskWS.FlatDirty,
			drillRoot: m.diskWS.DrillRoot,
			sortCol:   m.diskWS.SortCol,
			sortAsc:   m.diskWS.SortAsc,
			safety:    m.diskWS.SafetyFilter,
			min100MB:  m.diskWS.MinSize100MB,
			query:     m.activeQuery(),
			locale:    m.effectiveLocale(),
		}
	}, func(lk treeListKey) {
		tree := lk.tree
		if tree == nil {
			return
		}
		rows := m.ensureDiskFlatRows()
		visibleOrder := make([]uint32, len(rows))
		for i, r := range rows {
			visibleOrder[i] = r.NodeIdx
		}

		ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
			m.renderDiskTableHeader(p, visibleOrder)

			if len(rows) == 0 {
				ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Padding(24), style.Gap(6)).Children(func() {
					ui.Text(i18n.T("t_disk_filter_empty")).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.TextMuted))
				})
				return
			}

			ui.List(rows, func(row disklens.FlatRow) uint32 { return row.NodeIdx }, func(row disklens.FlatRow, _ ui.ListRow) {
				m.renderDiskTreeRow(p, tree, row, visibleOrder)
			}).RowHeight(33).Style(style.Grow(1), style.MinHeight(0)).TrackScroll(m.diskWS.TreeScroll)
		})
	})
}

func (m *Module) renderDiskTableHeader(p uikit.Palette, visibleOrder []uint32) {
	ui.Row().Style(style.Width(style.Fill), style.Height(30), style.Padding(0, 10), style.Gap(6), style.Align(style.Center), style.Background(p.Rail), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		renderDiskCheckboxReactive(p, "dhdr-selall", func() bool {
			m.contentRev.Track()
			return m.isAllVisibleDiskSelected(visibleOrder)
		}, i18n.T("t_disk_menu_select_all"), func() {
			m.toggleDiskSelectAllVisible(visibleOrder)
			m.contentRev.Bump()
		})
		m.renderDiskSortHeaderCell(p, "hdr-name", i18n.T("t_disk_col_name"), disklens.SortByName, 0, true)
		m.renderDiskSortHeaderCell(p, "hdr-pct", i18n.T("t_disk_col_percent"), disklens.SortByPercent, 90, false)
		m.renderDiskSortHeaderCell(p, "hdr-alloc", i18n.T("t_disk_col_alloc"), disklens.SortByAlloc, 80, false)
		m.renderDiskSortHeaderCell(p, "hdr-logic", i18n.T("t_disk_col_logical"), disklens.SortByLogical, 76, false)
		m.renderDiskSortHeaderCell(p, "hdr-files", i18n.T("t_disk_col_files"), disklens.SortByFiles, 50, false)
		ui.Box().Style(style.Width(84), style.NoShrink(true)).Children(func() {
			ui.Text(i18n.T("t_disk_col_safety")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.SingleLine(true))
		})
		m.renderDiskSortHeaderCell(p, "hdr-mtime", i18n.T("t_disk_col_mtime"), disklens.SortByModTime, 82, false)
	})
}

func (m *Module) renderDiskSortHeaderCell(p uikit.Palette, key, label string, col disklens.SortColumn, width float32, grow bool) {
	active := m.diskWS.SortCol == col
	arrow := ""
	if active {
		if m.diskWS.SortAsc {
			arrow = " ▲"
		} else {
			arrow = " ▼"
		}
	}
	var sizeAttr style.Attr
	if grow {
		sizeAttr = style.Of(style.Grow(1), style.MinWidth(180))
	} else {
		sizeAttr = style.Of(style.Width(width), style.NoShrink(true))
	}
	var colorAttr style.Attr
	if active {
		colorAttr = style.TextColor(p.Accent)
	} else {
		colorAttr = style.Of(style.TextColor(p.TextMuted), style.Hover(style.TextColor(p.Text)))
	}
	btn := ui.ButtonBase().Key(key).Style(style.Height(26), style.Align(style.Center), style.Cursor(style.CursorPointer), sizeAttr, colorAttr).Label(label)
	btn.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
			ui.Text(label+arrow).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.SingleLine(true))
		})
	})
	btn.OnClick(uikit.Action(func() {
		m.toggleDiskSort(col)
		m.contentRev.Bump()
	}))
}

func (m *Module) attachDiskTreeRowContextMenu(el ui.Element, tree *disklens.ScanTree, idx uint32, inTreeTab bool) {
	if m.shouldUseNativeWinShellMenu(tree.Target) {
		el.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 1 && !m.isDiskTreeSelectionCrossDir(tree, idx) {
				uikit.Action(func() {
					extended := ev.Mods&ui.Shift != 0
					m.triggerDiskTreeNativeShellMenu(tree, idx, inTreeTab, extended)
				})()
			}
		})
	}
	el.ContextMenu(func(menu *ui.Menu) {
		if m.shouldUseNativeWinShellMenu(tree.Target) && !m.isDiskTreeSelectionCrossDir(tree, idx) {
			return
		}
		m.ensureDiskNodeSelectedForContextMenu(idx)
		m.contentRev.Bump()
		m.buildDiskRowContextMenu(menu, tree, idx, inTreeTab)
	})
}

func (m *Module) renderDiskTreeRow(p uikit.Palette, tree *disklens.ScanTree, row disklens.FlatRow, visibleOrder []uint32) {
	idx := row.NodeIdx
	if tree == nil || int(idx) >= len(tree.Nodes) {
		return
	}
	nd := tree.Nodes[idx]
	name := tree.NodeName(idx)
	attr := tree.NodeAttr(idx)
	isSel := func() bool {
		m.contentRev.Track()
		return m.isDiskNodeSelected(idx)
	}

	rBtn := ui.ButtonBase().Key(fmt.Sprintf("drow-%d", idx)).Style(
		style.Width(style.Fill),
		style.Height(33),
		style.Padding(0, 10),
		style.Align(style.Center),
		style.Gap(6),
		style.BorderColor(p.Divider.Alpha(0.55)),
		style.Cursor(style.CursorPointer),
		style.BorderWidth(0, 0, 1, 0),
		style.Background(func() style.Color {
			if isSel() {
				return p.AccentSoft
			}
			return style.Transparent
		}),
		style.Hover(style.Background(p.CardHover)),
	).Label(name)

	rBtn.Children(func() {
		renderDiskCheckboxReactive(p, fmt.Sprintf("dchk-%d", idx), isSel, name, func() {
			m.toggleDiskNodeSelection(idx)
			m.contentRev.Bump()
		})

		indent := float32(row.Depth) * 14
		if indent > 112 {
			indent = 112
		}
		ui.Row().Style(style.Grow(1), style.MinWidth(180), style.Align(style.Center), style.Gap(5), style.Overflow(style.Clip)).Children(func() {
			if indent > 0 {
				ui.Box().Style(style.Width(indent), style.NoShrink(true))
			}
			if row.HasChildren {
				chev := uikit.IconChevronRight
				if row.Expanded {
					chev = uikit.IconChevronDown
				}
				expBtn := ui.ButtonBase().Key(fmt.Sprintf("dexp-%d", idx)).Style(
					uikit.SizeAttr(17, 17),
					style.Radius(4),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Cursor(style.CursorPointer),
					style.NoShrink(true),
					style.Hover(style.Background(p.SurfaceSub)),
				).Label(name)
				expBtn.Children(func() {
					ui.Icon(chev).Style(uikit.SizeAttr(12, 12), style.TextColor(p.TextSecondary))
				})
				expBtn.OnClick(uikit.Action(func() {
					m.toggleDiskNodeExpand(idx)
					m.headerRev.Bump()
					m.contentRev.Bump()
				}))
			} else {
				ui.Box().Style(style.Width(17), style.NoShrink(true))
			}

			m.renderDiskEntryIcon(p, attr, nd.IsDir(), 18)

			nameWeight := 500
			if nd.IsDir() {
				nameWeight = 600
			}
			nameCol := p.Text
			if nd.Flags&disklens.FlagHidden != 0 {
				nameCol = p.TextSecondary
			}

			ui.Text(name).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(nameWeight))), style.TextColor(nameCol), style.SingleLine(true), style.MinWidth(56), style.Shrink(1)).Direction(ui.LeftToRight)

			if attr != nil {
				appLabel := attr.LocalizedName(m.effectiveLocale())
				roleLabel := diskRoleLabel(attr.Role)
				pillText := appLabel
				if roleLabel != "" && !strings.EqualFold(appLabel, roleLabel) && len([]rune(appLabel)) <= 10 {
					pillText = appLabel + " · " + roleLabel
				}
				bg, fg := diskSafetyColors(p, attr.Safety, attr.IsLeftover)
				uikit.RenderBadge(p, bg, fg, uikit.TruncateText(pillText, 16))
				if attr.IsLeftover {
					uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_disk_badge_leftover"))
				}
			}
			if nd.IsHardlink() {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_disk_badge_hardlink"))
			}
		})

		ui.Row().Style(style.Width(90), style.NoShrink(true), style.Align(style.Center), style.Gap(5)).Children(func() {
			pct := float32(row.ParentPercent)
			barCol := p.Accent
			if attr != nil && attr.Safety == disklens.SafetySafe {
				barCol = p.Success
			} else if attr != nil && attr.IsLeftover {
				barCol = p.Warning
			} else if pct > 0.55 {
				barCol = p.Warning
			}

			ui.Box().Style(style.Width(42), style.Height(6), style.Radius(99), style.Background(p.SurfaceSub), style.Overflow(style.Clip), style.NoShrink(true)).Children(func() {

				ui.Box().Style(style.Width(max(float32(2), 42*pct)), style.Height(6), style.Radius(99), style.Background(barCol))
			})

			ui.Textf("%.1f%%", row.ParentPercent*100).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
		})

		allocCol := p.Text
		if nd.AllocSize >= 10<<30 {
			allocCol = p.Danger
		} else if nd.AllocSize >= 1<<30 {
			allocCol = p.Warning
		}
		ui.Box().Style(style.Width(80), style.NoShrink(true)).Children(func() {

			ui.Text(disklens.FormatBytes(nd.AllocSize)).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(allocCol), style.SingleLine(true)).Direction(ui.LeftToRight)
		})

		ui.Box().Style(style.Width(76), style.NoShrink(true)).Children(func() {

			ui.Text(disklens.FormatBytes(nd.LogicalSize)).Style(style.FontSize(p.FS(11.5)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
		})

		fCnt := "-"
		if nd.IsDir() {
			fCnt = disklens.FormatCount(uint64(nd.FileCount))
		}
		ui.Box().Style(style.Width(50), style.NoShrink(true)).Children(func() {

			ui.Text(fCnt).Style(style.FontSize(p.FS(11.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
		})

		ui.Box().Style(style.Width(84), style.NoShrink(true)).Children(func() {

			if attr != nil && attr.Safety != "" {
				bg, fg := diskSafetyColors(p, attr.Safety, false)
				uikit.RenderBadge(p, bg, fg, diskSafetyLabel(attr.Safety))
			} else {

				ui.Text("-").Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted), style.SingleLine(true))
			}
		})

		ui.Box().Style(style.Width(82), style.NoShrink(true)).Children(func() {

			ui.Text(m.formatShortTime(nd.ModTime*1000)).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
		})
	})

	m.attachDiskTreeRowContextMenu(rBtn, tree, idx, true)
	var dblClicked bool
	onDoubleClick := func() {
		m.diskWS.lastTreeClickNode = 0
		m.diskWS.lastTreeClickAt = time.Time{}
		if nd.IsDir() {
			m.toggleDiskNodeExpand(idx)
			m.selectSingleDiskNode(idx)
			m.headerRev.Bump()
			m.contentRev.Bump()
		} else if !m.isDemo() {
			m.openDiskItemDefault(tree.Target, tree.FullPath(idx))
		}
	}
	rBtn.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 0 {
			dblClicked = ev.Clicks >= 2
			if dblClicked {
				uikit.Action(onDoubleClick)()
			}
		}
	})
	rBtn.OnClick(func() {
		if dblClicked {
			dblClicked = false
			return
		}
		mods := ui.Modifiers(0)
		var now time.Time
		if c := ui.Current(); c != nil {
			mods = c.Modifiers()
			now = c.Now()
		}
		if mods == 0 && m.diskWS.lastTreeClickNode == idx && !m.diskWS.lastTreeClickAt.IsZero() && now.Sub(m.diskWS.lastTreeClickAt) <= 450*time.Millisecond {
			uikit.Action(onDoubleClick)()
			return
		}
		uikit.Action(func() {
			if mods == 0 {
				m.diskWS.lastTreeClickNode = idx
				m.diskWS.lastTreeClickAt = now
			} else {
				m.diskWS.lastTreeClickNode = 0
				m.diskWS.lastTreeClickAt = time.Time{}
			}
			m.selectDiskRowWithModifiers(idx, mods, visibleOrder)
			m.contentRev.Bump()
		})()
	})
}

func (m *Module) renderDiskTopFilesTab(p uikit.Palette) {
	type topListKey struct {
		tree     *disklens.ScanTree
		treeRev  uint64
		topCount int
		query    string
		locale   string
	}
	ui.DynamicOn(func() topListKey {
		m.contentRev.Track()
		uikit.TrackQuery()
		tr := m.diskWS.ActiveTree
		if tr == nil {
			return topListKey{}
		}
		return topListKey{
			tree:     tr,
			treeRev:  tr.Revision,
			topCount: len(tr.TopFiles),
			query:    m.activeQuery(),
			locale:   m.effectiveLocale(),
		}
	}, func(tk topListKey) {
		tree := tk.tree
		if tree == nil {
			return
		}
		items := m.filteredTopFiles(tree)

		if len(items) == 0 {
			ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Padding(24)).Children(func() {
				ui.Text(i18n.T("t_disk_filter_empty")).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.TextMuted))
			})
			return
		}
		visibleOrder := make([]uint32, len(items))
		for i, it := range items {
			visibleOrder[i] = it.NodeIdx
		}

		ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Height(29), style.Padding(0, 12), style.Gap(8), style.Align(style.Center), style.Background(p.Rail), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
				renderDiskCheckboxReactive(p, "dtop-selall", func() bool {
					m.contentRev.Track()
					return m.isAllVisibleDiskSelected(visibleOrder)
				}, i18n.T("t_disk_menu_select_all"), func() {
					m.toggleDiskSelectAllVisible(visibleOrder)
					m.contentRev.Bump()
				})
				ui.Text(i18n.T("t_disk_col_name")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true))
				ui.Text(i18n.T("t_disk_col_alloc")).Style(style.Width(88), style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
				ui.Text(i18n.T("t_disk_col_percent")).Style(style.Width(50), style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
				ui.Box().Style(style.Width(84), style.NoShrink(true))
			})

			ui.List(items, func(it disklens.TopFileEntry) uint32 { return it.NodeIdx }, func(it disklens.TopFileEntry, r ui.ListRow) {
				attr := tree.NodeAttr(it.NodeIdx)
				isSel := func() bool {
					m.contentRev.Track()
					return m.isDiskNodeSelected(it.NodeIdx)
				}
				row := ui.ButtonBase().Key(fmt.Sprintf("dtop-%d", it.NodeIdx)).Style(
					style.Width(style.Fill),
					style.Padding(7, 12),
					style.Align(style.Center),
					style.Gap(8),
					style.BorderColor(p.Divider.Alpha(0.55)),
					style.Cursor(style.CursorPointer),
					style.BorderWidth(0, 0, 1, 0),
					style.Background(func() style.Color {
						if isSel() {
							return p.AccentSoft
						}
						return style.Transparent
					}),
					style.Hover(style.Background(p.CardHover)),
				).Label(it.Name)
				row.Children(func() {
					renderDiskCheckboxReactive(p, fmt.Sprintf("dtop-chk-%d", it.NodeIdx), isSel, it.Name, func() {
						m.toggleDiskNodeSelection(it.NodeIdx)
						m.contentRev.Bump()
					})

					ui.Text(func() string { return fmt.Sprintf("#%d", r.Index()+1) }).Style(style.Width(26), style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
					m.renderDiskEntryIcon(p, attr, false, 20)
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
							ui.Text(it.Name).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
							if attr != nil {
								bg, fg := diskSafetyColors(p, attr.Safety, attr.IsLeftover)
								uikit.RenderBadge(p, bg, fg, attr.LocalizedName(m.effectiveLocale()))
							}
						})
						ui.Text(it.Path).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
					})

					ui.Text(disklens.FormatBytes(it.AllocSize)).Style(style.Width(88), style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Warning), style.NoShrink(true), style.SingleLine(true)).Direction(ui.LeftToRight)
					ui.Textf("%.1f%%", it.RootPercent*100).Style(style.Width(50), style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.NoShrink(true), style.SingleLine(true)).Direction(ui.LeftToRight)
					uikit.RenderPillButton(p, fmt.Sprintf("dtop-loc-%d", it.NodeIdx), uikit.IconSearch, i18n.T("t_disk_action_locate_tree"), false, func() {
						m.LocateNodeInTree(it.NodeIdx)
						m.headerRev.Bump()
						m.contentRev.Bump()
					})
				})
				m.attachDiskTreeRowContextMenu(row, tree, it.NodeIdx, false)
				row.OnClick(uikit.Action(func() {
					mods := ui.Modifiers(0)
					if c := ui.Current(); c != nil {
						mods = c.Modifiers()
					}
					m.selectDiskRowWithModifiers(it.NodeIdx, mods, visibleOrder)
					m.contentRev.Bump()
				}))
			}).Style(style.Grow(1), style.MinHeight(0)).TrackScroll(m.diskWS.TopScroll)
		})
	})
}

func (m *Module) renderDiskByAppTab(p uikit.Palette) {
	type byAppKey struct {
		tree     *disklens.ScanTree
		treeRev  uint64
		appCount int
		query    string
		locale   string
	}
	ui.DynamicOn(func() byAppKey {
		m.contentRev.Track()
		uikit.TrackQuery()
		tr := m.diskWS.ActiveTree
		if tr == nil {
			return byAppKey{}
		}
		return byAppKey{
			tree:     tr,
			treeRev:  tr.Revision,
			appCount: len(tr.AppAggregates),
			query:    m.activeQuery(),
			locale:   m.effectiveLocale(),
		}
	}, func(ak byAppKey) {
		tree := ak.tree
		if tree == nil {
			return
		}
		items := m.filteredAppAggregates(tree)

		if len(items) == 0 {
			ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Padding(24)).Children(func() {
				ui.Text(i18n.T("t_disk_apps_empty")).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.TextMuted))
			})
			return
		}
		ui.List(items, func(ag disklens.AppAggregate) string { return ag.AppID }, func(ag disklens.AppAggregate, _ ui.ListRow) {
			attr := ag.Attr

			ui.Column().Key("dapp-"+ag.AppID).Style(style.Width(style.Fill), style.Padding(8, 14), style.Gap(6), style.BorderColor(p.Divider.Alpha(0.6)), style.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(10)).Children(func() {
					m.renderDiskEntryIcon(p, &attr, true, 24)
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
							ui.Text(attr.LocalizedName(m.effectiveLocale())).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
							if attr.Vendor != "" {
								ui.Text(attr.Vendor).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
							}
							bg, fg := diskSafetyColors(p, attr.Safety, ag.HasLeftover)
							uikit.RenderBadge(p, bg, fg, diskSafetyLabel(attr.Safety))
							if ag.HasLeftover {
								uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_disk_badge_leftover"))
							}
						})
						sub := i18n.Tf("t_disk_app_folders_count", i18n.Args{
							"folders": ag.FolderCount,
							"files":   disklens.FormatCount(ag.FileCount),
						})
						if note := attr.LocalizedNote(m.effectiveLocale()); note != "" {
							sub += " · " + note
						}
						ui.Text(sub).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary), style.SingleLine(true))
					})
					ui.Row().Style(style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
						if m.host != nil && !ag.HasLeftover {
							appQuery := attr.LocalizedName(m.effectiveLocale())
							uikit.RenderPillButton(p, "dapp-sw-"+ag.AppID, uikit.IconPackage, i18n.T("t_disk_action_manage_software"), false, func() {
								m.host.Navigate(host.ModuleSoftware, appQuery)
							})
						}
						ui.Column().Style(style.Align(style.End), style.Gap(2), style.NoShrink(true)).Children(func() {
							ui.Text(disklens.FormatBytes(ag.TotalAlloc)).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Accent), style.SingleLine(true)).Direction(ui.LeftToRight)
							ui.Textf("%.1f%%", ag.RootPercent*100).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
						})
					})
				})

				if len(ag.TopPaths) > 0 {
					ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
						for _, pIdx := range ag.TopPaths {
							nodeIdx := pIdx
							lbl := fmt.Sprintf("%s (%s)", uikit.TruncateText(tree.FullPath(nodeIdx), 44), disklens.FormatBytes(tree.Nodes[nodeIdx].AllocSize))
							uikit.RenderToggleChip(p, fmt.Sprintf("dapp-p-%s-%d", ag.AppID, nodeIdx), lbl, false, func() {
								m.LocateNodeInTree(nodeIdx)
								m.headerRev.Bump()
								m.contentRev.Bump()
							})
						}
					})
				}
			})
		}).Style(style.Grow(1), style.MinHeight(0)).TrackScroll(m.diskWS.AppScroll)
	})
}

func (m *Module) renderDiskLeftoversTab(p uikit.Palette) {
	type leftoversKey struct {
		tree    *disklens.ScanTree
		treeRev uint64
		loCount int
		locale  string
	}
	ui.DynamicOn(func() leftoversKey {
		m.contentRev.Track()
		tr := m.diskWS.ActiveTree
		if tr == nil {
			return leftoversKey{}
		}
		return leftoversKey{
			tree:    tr,
			treeRev: tr.Revision,
			loCount: len(tr.Leftovers),
			locale:  m.effectiveLocale(),
		}
	}, func(lk leftoversKey) {
		tree := lk.tree
		if tree == nil {
			return
		}
		items := tree.Leftovers

		if len(items) == 0 {
			ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Padding(24), style.Gap(6)).Children(func() {
				ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(24, 24), style.TextColor(p.Success))
				ui.Text(i18n.T("t_disk_leftover_empty")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
			})
			return
		}
		visibleOrder := make([]uint32, len(items))
		for i, lo := range items {
			visibleOrder[i] = lo.NodeIdx
		}

		ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Height(29), style.Padding(0, 12), style.Gap(8), style.Align(style.Center), style.Background(p.Rail), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
				renderDiskCheckboxReactive(p, "dlo-selall", func() bool {
					m.contentRev.Track()
					return m.isAllVisibleDiskSelected(visibleOrder)
				}, i18n.T("t_disk_menu_select_all"), func() {
					m.toggleDiskSelectAllVisible(visibleOrder)
					m.contentRev.Bump()
				})
				ui.Text(i18n.T("t_disk_col_name")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true))
				ui.Text(i18n.T("t_disk_col_alloc")).Style(style.Width(88), style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
				ui.Box().Style(style.Width(182), style.NoShrink(true))
			})

			ui.List(items, func(lo disklens.LeftoverEntry) uint32 { return lo.NodeIdx }, func(lo disklens.LeftoverEntry, _ ui.ListRow) {
				attr := lo.Attr
				isSel := func() bool {
					m.contentRev.Track()
					return m.isDiskNodeSelected(lo.NodeIdx)
				}
				row := ui.ButtonBase().Key(fmt.Sprintf("dlo-%d", lo.NodeIdx)).Style(
					style.Width(style.Fill),
					style.Padding(8, 12),
					style.Align(style.Center),
					style.Gap(8),
					style.BorderColor(p.Divider.Alpha(0.6)),
					style.Cursor(style.CursorPointer),
					style.BorderWidth(0, 0, 1, 0),
					style.Background(func() style.Color {
						if isSel() {
							return p.AccentSoft
						}
						return style.Transparent
					}),
					style.Hover(style.Background(p.CardHover)),
				).Label(lo.Path)
				row.Children(func() {
					renderDiskCheckboxReactive(p, fmt.Sprintf("dlo-chk-%d", lo.NodeIdx), isSel, lo.Path, func() {
						m.toggleDiskNodeSelection(lo.NodeIdx)
						m.contentRev.Bump()
					})
					m.renderDiskEntryIcon(p, &attr, true, 22)
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
							ui.Text(attr.LocalizedName(m.effectiveLocale())).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
							uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_disk_badge_leftover"))
						})
						ui.Text(lo.Path).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
						if note := attr.LocalizedNote(m.effectiveLocale()); note != "" {
							ui.Text(note).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary), style.SingleLine(true))
						}
					})

					ui.Text(disklens.FormatBytes(lo.AllocSize)).Style(style.Width(88), style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Warning), style.NoShrink(true), style.SingleLine(true)).Direction(ui.LeftToRight)
					uikit.RenderPillButton(p, fmt.Sprintf("dlo-loc-%d", lo.NodeIdx), uikit.IconSearch, i18n.T("t_disk_action_locate_tree"), false, func() {
						m.LocateNodeInTree(lo.NodeIdx)
						m.headerRev.Bump()
						m.contentRev.Bump()
					})
					uikit.RenderDangerAction(p, fmt.Sprintf("dlo-del-%d", lo.NodeIdx), uikit.IconTrash, i18n.T("t_disk_action_recycle"), func() {
						m.OpenDeleteModal(lo.NodeIdx, false)
						m.modalRev.Bump()
					})
				})
				m.attachDiskTreeRowContextMenu(row, tree, lo.NodeIdx, false)
				row.OnClick(uikit.Action(func() {
					mods := ui.Modifiers(0)
					if c := ui.Current(); c != nil {
						mods = c.Modifiers()
					}
					m.selectDiskRowWithModifiers(lo.NodeIdx, mods, visibleOrder)
					m.contentRev.Bump()
				}))
			}).Style(style.Grow(1), style.MinHeight(0)).TrackScroll(m.diskWS.LeftoverScroll)
		})
	})
}

func (m *Module) buildDiskRowContextMenu(menu *ui.Menu, tree *disklens.ScanTree, idx uint32, inTreeTab bool) {
	if tree == nil || idx == 0 || int(idx) >= len(tree.Nodes) || tree.Nodes[idx].IsDeleted() {
		return
	}
	if !m.isDiskNodeSelected(idx) {
		m.selectSingleDiskNode(idx)
	}
	sum := m.diskEffectiveSelection(tree)
	isWSL := tree.Target.Kind == disklens.TargetWSL

	if len(sum.All) > 1 {
		menu.Item(i18n.Tf("t_disk_multi_selected_summary", i18n.Args{
			"count": len(sum.All),
			"size":  disklens.FormatBytes(sum.TotalBytes),
		})).Disabled(true)
		menu.Separator()
		menu.Item(i18n.T("t_disk_multi_btn_copy_paths")).OnClick(uikit.Action(func() {
			m.copySelectedDiskPaths()
		}))
		menu.Item(i18n.T("t_disk_menu_select_all")).Shortcut(ui.Cmd, ui.KeyA).OnClick(uikit.Action(func() {
			m.toggleDiskSelectAllVisible(m.diskVisibleOrderIDs(tree))
			m.contentRev.Bump()
		}))
		menu.Item(i18n.T("t_disk_multi_btn_clear")).Shortcut(0, ui.KeyEscape).OnClick(uikit.Action(func() {
			m.clearDiskSelection()
			m.contentRev.Bump()
		}))
		if !m.isDemo() && !m.disableDesktop() {
			paths := make([]string, 0, len(sum.All))
			for _, id := range sum.All {
				p := tree.FullPath(id)
				if isWSL {
					p = disklens.WSLPathToUNC(tree.Target.Distro, p)
				}
				if p != "" {
					paths = append(paths, p)
				}
			}
			sameParent := disklens.PathsShareParentDir(paths)
			menu.Separator()
			menu.Item(i18n.T("t_disk_menu_win_shell")).Disabled(!sameParent).OnClick(uikit.Action(func() {
				m.triggerDiskTreeNativeShellMenu(tree, idx, inTreeTab, false)
			}))
		}
		menu.Separator()
		noDel := len(sum.Deletable) == 0
		if !isWSL {
			menu.Item(i18n.Tf("t_disk_multi_btn_recycle", i18n.Args{"count": len(sum.Deletable)})).
				Disabled(noDel).Shortcut(0, ui.KeyDelete).OnClick(uikit.Action(func() {
				m.OpenDeleteBatchModal(sum.All, false)
				m.modalRev.Bump()
			}))
		}
		menu.Item(i18n.Tf("t_disk_multi_btn_delete_perm", i18n.Args{"count": len(sum.Deletable)})).
			Danger().Disabled(noDel).Shortcut(ui.Shift, ui.KeyDelete).OnClick(uikit.Action(func() {
			m.OpenDeleteBatchModal(sum.All, true)
			m.modalRev.Bump()
		}))
		return
	}

	nd := tree.Nodes[idx]
	fullPath := tree.FullPath(idx)
	_, _, delErr := disklens.CheckDeleteSafety(tree, idx)
	protected := delErr != nil

	if inTreeTab && nd.IsDir() {
		if m.diskWS.Expanded[idx] {
			menu.Item(i18n.T("t_disk_menu_collapse")).OnClick(uikit.Action(func() {
				m.toggleDiskNodeExpand(idx)
				m.headerRev.Bump()
				m.contentRev.Bump()
			}))
		} else {
			menu.Item(i18n.T("t_disk_menu_expand")).OnClick(uikit.Action(func() {
				m.toggleDiskNodeExpand(idx)
				m.headerRev.Bump()
				m.contentRev.Bump()
			}))
		}
		menu.Item(i18n.T("t_disk_action_enter")).OnClick(uikit.Action(func() {
			m.drillIntoDiskNode(idx)
			m.contentRev.Bump()
		}))
		menu.Item(i18n.T("t_disk_action_refresh_dir")).Disabled(m.isDemo()).OnClick(uikit.Action(func() {
			m.RefreshSubfolderAsync(idx)
			m.headerRev.Bump()
		}))
		menu.Separator()
	} else if !inTreeTab {
		menu.Item(i18n.T("t_disk_action_locate_tree")).OnClick(uikit.Action(func() {
			m.LocateNodeInTree(idx)
			m.headerRev.Bump()
			m.contentRev.Bump()
		}))
		menu.Separator()
	}

	menu.Item(i18n.T("t_disk_action_reveal")).OnClick(uikit.Action(func() {
		m.revealDiskItem(tree.Target, fullPath, nd.IsDir())
	}))
	menu.Item(i18n.T("t_disk_action_terminal")).OnClick(uikit.Action(func() {
		m.openDiskNodeInTerminal(idx)
	}))
	menu.Item(i18n.T("t_disk_action_copy_path")).OnClick(uikit.Action(func() {
		m.copyText(i18n.T("t_disk_action_copy_path"), fullPath)
	}))
	menu.Item(i18n.T("t_disk_action_tag")).OnClick(uikit.Action(func() {
		m.OpenTagModal(idx)
		m.modalRev.Bump()
	}))
	menu.Item(i18n.T("t_disk_browse_btn_rename")).Disabled(protected).Shortcut(0, ui.KeyF2).OnClick(uikit.Action(func() {
		m.OpenRenameModal(tree.Target, fullPath, tree.NodeName(idx), false, idx)
		m.modalRev.Bump()
	}))
	if !m.isDemo() && !m.disableDesktop() {
		menu.Separator()
		menu.Item(i18n.T("t_disk_menu_win_shell")).OnClick(uikit.Action(func() {
			m.triggerDiskTreeNativeShellMenu(tree, idx, inTreeTab, false)
		}))
	}
	menu.Separator()
	menu.Item(i18n.T("t_disk_menu_select_all")).Shortcut(ui.Cmd, ui.KeyA).OnClick(uikit.Action(func() {
		m.toggleDiskSelectAllVisible(m.diskVisibleOrderIDs(tree))
		m.contentRev.Bump()
	}))
	menu.Separator()
	if !isWSL {
		menu.Item(i18n.T("t_disk_action_recycle")).Disabled(protected).Shortcut(0, ui.KeyDelete).OnClick(uikit.Action(func() {
			m.OpenDeleteModal(idx, false)
			m.modalRev.Bump()
		}))
	}
	menu.Item(i18n.T("t_disk_action_delete_perm")).Danger().Disabled(protected).Shortcut(ui.Shift, ui.KeyDelete).OnClick(uikit.Action(func() {
		m.OpenDeleteModal(idx, true)
		m.modalRev.Bump()
	}))
}

func (m *Module) renderDiskBatchBar(p uikit.Palette, tree *disklens.ScanTree, sum diskSelectionSummary) {
	isWSL := tree.Target.Kind == disklens.TargetWSL

	ui.Row().Selectable().Style(style.Width(style.Fill), style.Padding(8, 12), style.Gap(8), style.Radius(10), style.Align(style.Center), style.Wrap(true), style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}), style.NoShrink(true)).Children(func() {

		ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))

		ui.Text(i18n.Tf("t_disk_multi_selected_summary", i18n.Args{
			"count": len(sum.All),
			"size":  disklens.FormatBytes(sum.TotalBytes),
		})).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Text), style.SingleLine(true))

		if sum.ProtectedCount > 0 {
			uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.Tf("t_disk_multi_protected_skipped", i18n.Args{
				"count": sum.ProtectedCount,
			}))
		}

		ui.Spacer()

		uikit.RenderPillButton(p, "dbatch-copy", uikit.IconCopy, i18n.T("t_disk_multi_btn_copy_paths"), false, func() {
			m.copySelectedDiskPaths()
		})

		uikit.RenderPillButton(p, "dbatch-clear", uikit.IconClose, i18n.T("t_disk_multi_btn_clear"), false, func() {
			m.clearDiskSelection()
			m.contentRev.Bump()
		})

		if len(sum.Deletable) > 0 {
			if !isWSL {
				uikit.RenderPillButton(p, "dbatch-rec", uikit.IconTrash, i18n.Tf("t_disk_multi_btn_recycle", i18n.Args{"count": len(sum.Deletable)}), false, func() {
					m.OpenDeleteBatchModal(sum.All, false)
					m.modalRev.Bump()
				})

			}
			uikit.RenderDangerAction(p, "dbatch-perm", uikit.IconTrash, i18n.Tf("t_disk_multi_btn_delete_perm", i18n.Args{"count": len(sum.Deletable)}), func() {
				m.OpenDeleteBatchModal(sum.All, true)
				m.modalRev.Bump()
			})

		} else {

			ui.Row().Style(style.Padding(4, 10), style.Radius(p.ControlRadius), style.Gap(5), style.Align(style.Center), style.Background(p.DangerSoft)).Children(func() {

				ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Danger), style.NoShrink(true))

				ui.Text(i18n.T("t_disk_protected_hint")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Danger), style.SingleLine(true))
			})
		}
	})
}

func (m *Module) renderDiskInspectorBar(p uikit.Palette, tree *disklens.ScanTree, idx uint32) {
	if tree == nil || int(idx) >= len(tree.Nodes) {
		return
	}
	nd := tree.Nodes[idx]
	fullPath := tree.FullPath(idx)
	attr := tree.NodeAttr(idx)
	_, _, delErr := disklens.CheckDeleteSafety(tree, idx)
	protected := delErr != nil
	isWSL := tree.Target.Kind == disklens.TargetWSL

	ui.Column().Selectable().Style(style.Width(style.Fill), style.Padding(7, 12), style.Gap(6), style.Radius(10), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.ShadowCard}), style.NoShrink(true)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
			m.renderDiskEntryIcon(p, attr, nd.IsDir(), 20)
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {

					ui.Text(fullPath).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(600))), style.TextColor(p.Text), style.SingleLine(true), style.Shrink(1)).Direction(ui.LeftToRight)
					if attr != nil {
						uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, diskSourceLabel(attr.Source))
					}
				})
				note := i18n.T("t_disk_no_note_hint")
				if attr != nil && attr.LocalizedNote(m.effectiveLocale()) != "" {
					note = attr.LocalizedNote(m.effectiveLocale())
				}
				if recHint := m.resolveRecycleBinHint(tree.Target, fullPath); recHint != "" {
					note = recHint
				}

				ui.Text(note).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary), style.SingleLine(true))
			})
		})

		ui.Row().Style(style.Align(style.Center), style.Gap(5), style.Wrap(true)).Children(func() {
			if nd.IsDir() {
				uikit.RenderPillButton(p, "dinsp-enter", uikit.IconFolder, i18n.T("t_disk_action_enter"), false, func() {
					m.drillIntoDiskNode(idx)
					m.contentRev.Bump()
				})
			}
			uikit.RenderPillButton(p, "dinsp-reveal", uikit.IconExternalLink, i18n.T("t_disk_action_reveal"), false, func() {
				m.revealDiskItem(tree.Target, fullPath, nd.IsDir())
			})
			uikit.RenderPillButton(p, "dinsp-term", uikit.IconTerminal, i18n.T("t_disk_action_terminal"), false, func() {
				m.openDiskNodeInTerminal(idx)
			})
			uikit.RenderPillButton(p, "dinsp-tag", uikit.IconTag, i18n.T("t_disk_action_tag"), false, func() {
				m.OpenTagModal(idx)
				m.modalRev.Bump()
			})
			if !protected {
				uikit.RenderPillButton(p, "dinsp-ren", uikit.IconEdit, i18n.T("t_disk_browse_btn_rename"), false, func() {
					m.OpenRenameModal(tree.Target, fullPath, tree.NodeName(idx), false, idx)
					m.modalRev.Bump()
				})
			}
			uikit.RenderPillButton(p, "dinsp-copy", uikit.IconCopy, i18n.T("t_disk_action_copy_path"), false, func() {
				m.copyText(i18n.T("t_disk_action_copy_path"), fullPath)
			})

			ui.Spacer()

			if protected {
				ui.Row().Style(style.Padding(3, 9), style.Radius(p.ControlRadius), style.Gap(5), style.Align(style.Center), style.Background(p.DangerSoft)).Children(func() {
					ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Danger), style.NoShrink(true))
					ui.Text(i18n.T("t_disk_protected_hint")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Danger), style.SingleLine(true))
				})
			} else {
				if !isWSL {
					uikit.RenderPillButton(p, "dinsp-rec", uikit.IconTrash, i18n.T("t_disk_action_recycle"), false, func() {
						m.OpenDeleteModal(idx, false)
						m.modalRev.Bump()
					})
				}
				uikit.RenderDangerAction(p, "dinsp-perm", uikit.IconTrash, i18n.T("t_disk_action_delete_perm"), func() {
					m.OpenDeleteModal(idx, true)
					m.modalRev.Bump()
				})
			}
		})
	})
}

func (m *Module) filteredTopFiles(tree *disklens.ScanTree) []disklens.TopFileEntry {
	q := strings.ToLower(strings.TrimSpace(m.activeQuery()))
	if q == "" {
		return tree.TopFiles
	}
	out := make([]disklens.TopFileEntry, 0, len(tree.TopFiles))
	for _, it := range tree.TopFiles {
		if strings.Contains(strings.ToLower(it.Path), q) || strings.Contains(strings.ToLower(it.Name), q) {
			out = append(out, it)
		}
	}
	return out
}

func (m *Module) filteredAppAggregates(tree *disklens.ScanTree) []disklens.AppAggregate {
	q := strings.ToLower(strings.TrimSpace(m.activeQuery()))
	if q == "" {
		return tree.AppAggregates
	}
	loc := m.effectiveLocale()
	out := make([]disklens.AppAggregate, 0, len(tree.AppAggregates))
	for _, ag := range tree.AppAggregates {
		if strings.Contains(strings.ToLower(ag.Attr.LocalizedName(loc)), q) ||
			strings.Contains(strings.ToLower(ag.Attr.Vendor), q) ||
			strings.Contains(strings.ToLower(ag.AppID), q) {
			out = append(out, ag)
		}
	}
	return out
}

func diskSafetyColors(p uikit.Palette, s disklens.SafetyLevel, isLeftover bool) (style.Color, style.Color) {
	if isLeftover {
		return p.WarningSoft, p.Warning
	}
	switch s {
	case disklens.SafetySafe:
		return p.SuccessSoft, p.Success
	case disklens.SafetyReauth:
		return p.CyanSoft, p.Cyan
	case disklens.SafetyCaution:
		return p.WarningSoft, p.Warning
	case disklens.SafetySystem:
		return p.DangerSoft, p.Danger
	default:
		return p.SurfaceSub, p.TextSecondary
	}
}

func diskSafetyLabel(s disklens.SafetyLevel) string {
	switch s {
	case disklens.SafetySafe:
		return i18n.T("t_disk_safety_safe")
	case disklens.SafetyReauth:
		return i18n.T("t_disk_safety_reauth")
	case disklens.SafetyCaution:
		return i18n.T("t_disk_safety_caution")
	case disklens.SafetySystem:
		return i18n.T("t_disk_safety_system")
	default:
		return "-"
	}
}

func diskRoleLabel(r disklens.FolderRole) string {
	switch r {
	case disklens.RoleCache:
		return i18n.T("t_disk_role_cache")
	case disklens.RoleLogs:
		return i18n.T("t_disk_role_logs")
	case disklens.RoleTemp:
		return i18n.T("t_disk_role_temp")
	case disklens.RoleBuild:
		return i18n.T("t_disk_role_build")
	case disklens.RoleModels:
		return i18n.T("t_disk_role_models")
	case disklens.RoleUserData:
		return i18n.T("t_disk_role_user_data")
	case disklens.RoleProgram:
		return i18n.T("t_disk_role_program")
	case disklens.RoleSystem:
		return i18n.T("t_disk_role_system")
	case disklens.RoleBackup:
		return i18n.T("t_disk_role_backup")
	case disklens.RoleVHDX:
		return i18n.T("t_disk_role_vhdx")
	default:
		return i18n.T("t_disk_role_other")
	}
}

func diskSourceLabel(src string) string {
	switch src {
	case "builtin":
		return i18n.T("t_disk_source_builtin")
	case "online":
		return i18n.T("t_disk_source_online")
	case "user":
		return i18n.T("t_disk_source_user")
	case "agent":
		return i18n.T("t_disk_source_agent")
	case "local_app":
		return i18n.T("t_disk_source_local_app")
	default:
		return i18n.T("t_disk_source_heuristic")
	}
}
