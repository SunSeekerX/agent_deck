package ui

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	disklens "agent_deck/internal/modules/disk_lens"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Module 是空间占用分析与实时文件管理模块的独立垂直业务 UI 积木。
type Module struct {
	host                 host.HostContext
	diskWS               diskWorkspaceState
	analytics            diskAnalyticsState
	shuttingDown         atomic.Bool
	shutdownWaitTimeout  time.Duration
	recycleInfoValidator func(string) bool
	captureDeleteIDs     func(context.Context, disklens.ScanTarget, []string) []*disklens.DeleteTargetIdentity

	sidebarRev   uikit.Rev
	headerRev    uikit.Rev
	contentRev   uikit.Rev
	analyticsRev uikit.Rev
	modalRev     uikit.Rev
	iconRev      uikit.Rev
}

var (
	_ host.Feature            = (*Module)(nil)
	_ host.OverlayProvider    = (*Module)(nil)
	_ host.LifecycleHook      = (*Module)(nil)
	_ host.DemoLoader         = (*Module)(nil)
	_ host.CommandProvider    = (*Module)(nil)
	_ host.RouteReceiver      = (*Module)(nil)
	_ host.ShortcutProvider   = (*Module)(nil)
	_ host.DiskLensBridgePort = (*Module)(nil)
)

// New 创建空间占用分析垂直业务积木实例。
func New() *Module {
	m := &Module{}
	m.initDiskWorkspace("")
	return m
}

// ID 返回模块唯一标识。
func (m *Module) ID() host.ModuleID {
	return host.ModuleDisk
}

// Meta 返回模块导航轨元数据。
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleDisk,
		Group:        host.GroupTools,
		LabelKey:     "t_nav_module_disk",
		DescKey:      "t_nav_module_disk_desc",
		Icon:         uikit.IconDisk,
		ShortcutHint: "Ctrl+Shift+U",
		Loading: func() bool {
			return m.diskWS.Scanning || m.diskWS.DeleteJob.Active
		},
		AccentDot: func() bool {
			return m.diskWS.Scanning || m.diskWS.DeleteJob.Active
		},
		Badge: func() string {
			return m.diskModuleBadge()
		},
	}
}

// Init 绑定宿主上下文并按运行模式初始化规则管理器与演示数据。
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	if h != nil {
		host.ProvideService[host.DiskLensBridgePort](h, m)
	}
	rulesDir := ""
	if h != nil && !h.IsDemo() {
		rulesDir = h.Layout().RulesDir
	}
	m.initDiskWorkspace(rulesDir)
	if h != nil && h.IsDemo() {
		m.LoadDemoData()
	}
	return nil
}

// Render 渲染空间占用分析与文件浏览主界面。
func (m *Module) Render(p uikit.Palette) {
	m.renderDiskModule(p)
}

// RegisterOverlays 向宿主统一浮层栈注册空间分析模块的全部模态弹窗。
func (m *Module) RegisterOverlays(stack *uistore.OverlayStack[uikit.Palette]) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:     "disk.delete",
		Kind:   uistore.OverlayModal,
		Order:  36,
		IsOpen: func() bool { return m.diskWS.DeleteModal.Open },
		OnEscape: func() bool {
			if !m.diskWS.DeleteModal.Open {
				return false
			}
			if m.diskWS.DeleteModal.Busy {
				uikit.TriggerDialogMaskShake("disk.delete")
				return true
			}
			m.dismissDiskDeleteModal()
			m.modalRev.Bump()
			return true
		},
		Render: m.renderDiskDeleteModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "disk.tag",
		Kind:   uistore.OverlayModal,
		Order:  36,
		IsOpen: func() bool { return m.diskWS.TagModal.Open },
		OnEscape: func() bool {
			if !m.diskWS.TagModal.Open {
				return false
			}
			m.diskWS.TagModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderDiskTagModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "disk.rules",
		Kind:   uistore.OverlayModal,
		Order:  36,
		IsOpen: func() bool { return m.diskWS.RulesModal.Open },
		OnEscape: func() bool {
			if !m.diskWS.RulesModal.Open {
				return false
			}
			if m.diskWS.RulesModal.Syncing {
				uikit.TriggerDialogMaskShake("disk.rules")
				return true
			}
			m.diskWS.RulesModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderDiskRulesModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "disk.vhdx",
		Kind:   uistore.OverlayModal,
		Order:  36,
		IsOpen: func() bool { return m.diskWS.VHDXModal.Open },
		OnEscape: func() bool {
			if !m.diskWS.VHDXModal.Open {
				return false
			}
			m.diskWS.VHDXModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderDiskVHDXModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "disk.new_folder",
		Kind:   uistore.OverlayModal,
		Order:  36,
		IsOpen: func() bool { return m.diskWS.NewFolderModal.Open },
		OnEscape: func() bool {
			if !m.diskWS.NewFolderModal.Open {
				return false
			}
			if m.diskWS.NewFolderModal.Busy {
				uikit.TriggerDialogMaskShake("disk.new_folder")
				return true
			}
			m.diskWS.NewFolderModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderDiskNewFolderModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "disk.rename",
		Kind:   uistore.OverlayModal,
		Order:  36,
		IsOpen: func() bool { return m.diskWS.RenameModal.Open },
		OnEscape: func() bool {
			if !m.diskWS.RenameModal.Open {
				return false
			}
			if m.diskWS.RenameModal.Busy {
				uikit.TriggerDialogMaskShake("disk.rename")
				return true
			}
			m.diskWS.RenameModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderDiskRenameModal,
	})
}

// OnEnter 首次切入空间分析模块时按需探测本机磁盘与 WSL 发行版。
func (m *Module) OnEnter() {
	m.ensureDiskTargetsLoaded()
}

// OnNavigate 接收外部模块（如软件管理）传入的本地目录路径，直接添加为目录目标并启动空间占用分析。
func (m *Module) OnNavigate(payload any) {
	m.ensureDiskTargetsLoaded()
	dir, ok := payload.(string)
	if !ok {
		return
	}
	dir = strings.TrimSpace(dir)
	if dir == "" || m.isDemo() {
		return
	}
	target := disklens.TargetForFolder(dir)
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
}

// OnLeave 切出模块时保留已分析目录树与浏览缓存，便于秒切回来。
func (m *Module) OnLeave() {}

// BeforeQuit 空间分析模块无未保存源码草稿，不阻断退出。
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	return nil
}

// Shutdown 有序取消全部在途扫盘、后台删除、异步搜索、重复文件扫描、扩展名统计与增长对比后台任务，并等待在途删除协程安全退出。
func (m *Module) Shutdown(ctx context.Context) error {
	m.diskWS.deleteMu.Lock()
	m.shuttingDown.Store(true)
	m.diskWS.deleteMu.Unlock()
	m.dismissDiskDeleteModal()
	m.StopScan()
	m.CancelDiskDelete()
	for tree, q := range m.diskWS.treeRefreshes {
		if q.cancel != nil {
			q.cancel()
		}
		delete(m.diskWS.treeRefreshes, tree)
	}
	m.stopDiskTreeReadersForLocked(nil)
	m.analytics.DiskExtComputing = false
	m.analytics.DiskGrowthLoading = false

	done := make(chan struct{})
	go func() {
		m.diskWS.deleteWG.Wait()
		m.diskWS.growthWG.Wait()
		close(done)
	}()
	if ctx == nil {
		ctx = context.Background()
	}
	waitLimit := m.shutdownWaitTimeout
	if waitLimit <= 0 {
		waitLimit = 5 * time.Second
	}
	timer := time.NewTimer(waitLimit)
	defer timer.Stop()
	var waitErr error
	select {
	case <-done:
	case <-ctx.Done():
		waitErr = ctx.Err()
	case <-timer.C:
		waitErr = context.DeadlineExceeded
	}
	if waitErr == nil {
		m.diskWS.DeleteJob.Active = false
		m.diskWS.DeleteJob.Cancelling = false
		m.diskWS.DeleteJob.Cancel = nil
	}
	return waitErr
}

// LoadDemoData 加载演示模式下的磁盘列表与预分析 C 盘演示树。
func (m *Module) LoadDemoData() {
	if m.diskWS.RuleMgr == nil {
		m.diskWS.RuleMgr = disklens.NewRuleManager("")
	}
	if m.diskWS.AnalyzedTrees == nil {
		m.diskWS.AnalyzedTrees = make(map[string]*disklens.ScanTree, 8)
	} else {
		clear(m.diskWS.AnalyzedTrees)
	}
	m.diskWS.Targets = buildDemoDiskTargets()
	m.diskWS.TargetsLoaded = true
	m.diskWS.TargetsLoading = false
	m.diskWS.SelectedTargetID = m.diskWS.Targets[0].ID
	demoTree := buildDemoDiskTree(m.diskWS.Targets[0], m.diskWS.RuleMgr)
	m.diskWS.AnalyzedTrees[m.diskWS.Targets[0].ID] = demoTree
	m.setActiveDiskTreeLocked(demoTree)
	m.diskWS.BrowseMode = false
	m.diskWS.DrillRoot = 0
	m.clearDiskSelection()
	m.diskWS.Expanded = make(map[uint32]bool, 64)
	m.expandTopDiskChildrenLocked()
	m.diskWS.FlatDirty = true
	m.rebuildDiskFlatRowsLocked()
	m.invalidateAnalyticsForTreeChangeLocked()
}

// RefreshDemoLocalizedData 在语言切换后刷新演示模式树节点与残留项的本地化文案。
func (m *Module) RefreshDemoLocalizedData() {
	if !m.isDemo() {
		m.diskWS.FlatDirty = true
		return
	}
	for id, tr := range m.diskWS.AnalyzedTrees {
		if tr == nil {
			continue
		}
		rebuilt := buildDemoDiskTree(tr.Target, m.diskWS.RuleMgr)
		m.diskWS.AnalyzedTrees[id] = rebuilt
		if m.diskWS.ActiveTree == tr {
			m.setActiveDiskTreeLocked(rebuilt)
		}
	}
	if m.diskWS.BrowseMode && len(m.diskWS.BrowseEntries) > 0 {
		m.reattributeDiskBrowseEntriesLocked()
	}
	m.diskWS.FlatDirty = true
}

// Commands 向全局命令面板贡献空间分析模块的快捷操作。
func (m *Module) Commands() []host.CommandAction {
	return []host.CommandAction{
		{
			ID:       "disk.open",
			Category: "module",
			Title:    i18n.T("t_nav_module_disk"),
			Subtitle: i18n.T("t_nav_module_disk_desc"),
			Badge:    i18n.T("t_palette_cat_module"),
			Keywords: "disk lens space storage analyzer mft wsl vhdx folder",
			Icon:     uikit.IconDisk,
			Priority: 80,
			Execute: uikit.Action(func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleDisk, nil)
				}
			}),
		},
		{
			ID:       "disk.scan_selected",
			Category: "action",
			Title:    i18n.T("t_disk_browse_btn_analyze"),
			Subtitle: i18n.T("t_nav_module_disk"),
			Badge:    i18n.T("t_palette_cat_action"),
			Keywords: "disk scan analyze space mft drive",
			Icon:     uikit.IconBolt,
			Priority: 70,
			Execute: uikit.Action(func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleDisk, nil)
				}
				m.StartSelectedScan()
			}),
		},
		{
			ID:       "disk.pick_folder",
			Category: "action",
			Title:    i18n.T("t_disk_btn_scan_folder"),
			Subtitle: i18n.T("t_nav_module_disk"),
			Badge:    i18n.T("t_palette_cat_action"),
			Keywords: "disk pick folder scan directory size",
			Icon:     uikit.IconFolderPlus,
			Priority: 66,
			Execute: uikit.Action(func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleDisk, nil)
				}
				m.PickFolderAndScan()
			}),
		},
		{
			ID:       "disk.rules",
			Category: "action",
			Title:    i18n.T("t_disk_rules_modal_title"),
			Subtitle: i18n.T("t_nav_module_disk"),
			Badge:    i18n.T("t_palette_cat_action"),
			Keywords: "disk rules attribution sync custom",
			Icon:     uikit.IconTag,
			Priority: 60,
			Execute: uikit.Action(func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleDisk, nil)
				}
				m.OpenRulesModal()
			}),
		},
		{
			ID:       "disk.check_lock",
			Category: "action",
			Title:    i18n.T("t_sysops_disk_btn_check_lock"),
			Subtitle: i18n.T("t_nav_module_disk"),
			Badge:    i18n.T("t_palette_cat_action"),
			Keywords: "disk file lock handle unlock process",
			Icon:     uikit.IconKey,
			Priority: 62,
			Execute: uikit.Action(func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleDisk, nil)
				}
				inBrowse := m.diskWS.BrowseMode || m.diskWS.ActiveTree == nil
				m.TriggerLockInspect(m.diskWS.ActiveTree, inBrowse)
			}),
		},
	}
}

// HandleShortcut 满足 host.ShortcutProvider 契约；空间分析模块的全部快捷键（含 Esc 清除多选区）已由视图内 ui.Shortcut 统一托管。
func (m *Module) HandleShortcut() bool {
	return false
}

// IsScanning 返回当前是否正在执行全盘或目录扫描。
func (m *Module) IsScanning() bool {
	return m.diskWS.Scanning
}

// StartSelectedScan 对当前选中目标发起空间占用扫描。
func (m *Module) StartSelectedScan() {
	m.startSelectedDiskScan()
}

// StopScan 取消当前正在进行的扫描任务。
func (m *Module) StopScan() {
	m.StopDiskScan()
}

// DiscoverWSLVHDX 实现 host.DiskLensBridgePort，暴露已探测到的 WSL2 ext4.vhdx 磁盘摘要供垃圾清理重型维护卡片联动。
func (m *Module) DiscoverWSLVHDX() []host.DiskWSLVHDXInfo {
	targets := disklens.DiscoverTargets(true)
	var out []host.DiskWSLVHDXInfo
	for _, t := range targets {
		if t.Kind != disklens.TargetWSL || strings.TrimSpace(t.VHDXPath) == "" {
			continue
		}
		out = append(out, host.DiskWSLVHDXInfo{
			Distro:    t.Distro,
			VHDXPath:  t.VHDXPath,
			SizeBytes: t.VHDXPhysical,
		})
	}
	return out
}

// OpenPathInDiskLens 实现 host.DiskLensBridgePort，跳转到空间分析并对指定目录发起分析。
func (m *Module) OpenPathInDiskLens(path string) {
	if m.host != nil {
		m.host.Navigate(host.ModuleDisk, path)
	}
}

// --- 宿主桥接辅助方法 ---

func (m *Module) config() appcfg.Config {
	if m.host != nil {
		return m.host.Config()
	}
	return appcfg.DefaultConfig()
}

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) disableDesktop() bool {
	return m.host != nil && m.host.DisableDesktop()
}

func (m *Module) isCJK() bool {
	if m.host != nil {
		return m.host.IsCJK()
	}
	return i18n.IsCJK(i18n.Active())
}

func (m *Module) effectiveLocale() string {
	if m.host != nil {
		return m.host.EffectiveLocale()
	}
	return i18n.Active()
}

func (m *Module) dataDir() string {
	if m.host != nil {
		return m.host.DataDir()
	}
	return ""
}

func (m *Module) activeQuery() string {
	if m.host == nil || m.host.ActiveModule() != host.ModuleDisk {
		return ""
	}
	return m.host.Query()
}

func (m *Module) clearActiveQuery() {
	if m.host != nil && m.host.ActiveModule() == host.ModuleDisk {
		m.host.SetQuery("")
	}
}

func (m *Module) window() *mygo.Window {
	if m.host != nil {
		return m.host.Window()
	}
	return nil
}

func (m *Module) bumpAllScoped() {
	m.sidebarRev.Bump()
	m.headerRev.Bump()
	m.contentRev.Bump()
	m.analyticsRev.Bump()
	m.modalRev.Bump()
}

func (m *Module) runOnUI(fn func()) {
	if fn == nil {
		return
	}
	if m.host != nil {
		m.host.UpdateUI(fn)
		return
	}
	fn()
}

func (m *Module) updateUI(fn func()) {
	if fn == nil {
		return
	}
	if m.host != nil {
		m.host.UpdateUI(func() {
			fn()
			m.bumpAllScoped()
			uikit.BumpChrome()
		})
		return
	}
	fn()
	m.bumpAllScoped()
}

func (m *Module) toast(title, desc, kind string) {
	if m.host != nil {
		m.host.Toast(host.ToastSpec{
			Title:       title,
			Description: desc,
			Kind:        kind,
		})
	}
}

func (m *Module) copyText(label, value string) {
	val := strings.TrimSpace(value)
	if val == "" {
		return
	}
	if m.host != nil {
		m.host.CopyToClipboard(val)
	}
	title := i18n.T("t_common_copied")
	if strings.TrimSpace(label) != "" {
		title = i18n.Tf("t_common_copied_item", i18n.Args{"item": label})
	}
	m.toast(title, uikit.TruncateText(val, 68), "success")
}

func (m *Module) openFileLock(spec host.FileLockSpec) {
	if m.host != nil {
		m.host.OpenFileLock(spec)
	}
}

func (m *Module) openTerminal(req host.TerminalLaunchRequest) {
	if m.host != nil && m.host.Terminal() != nil {
		_ = m.host.Terminal().Open(req)
	}
}

func (m *Module) hasBlockingModal() bool {
	if m.hasDiskModalOpen() {
		return true
	}
	if m.host != nil && m.host.Overlays() != nil && m.host.Overlays().HasBlockingModal() {
		return true
	}
	return false
}

func (m *Module) formatShortTime(ms int64) string {
	var loc *time.Location
	if m.host != nil {
		loc = m.host.Config().EffectiveLocation()
	}
	return uikit.FormatShortTime(ms, loc)
}

func (m *Module) modalWidth(cjkW, nonCJKDelta float32) float32 {
	c := ui.Current()
	w := cjkW
	if !m.isCJK() {
		w += nonCJKDelta
	}
	if c != nil {
		winW := c.Size().Peek().Width
		if winW > 0 && winW-32 < w {
			w = max(float32(300), winW-32)
		}
	}
	return w
}

func (m *Module) hasDecodedDiskExeIcon(exePath string) bool {
	if exePath == "" {
		return false
	}
	m.diskWS.iconMu.RLock()
	ok := m.diskWS.decodedIcons[exePath] != nil
	m.diskWS.iconMu.RUnlock()
	return ok
}

func (m *Module) renderDiskEntryIcon(p uikit.Palette, attr *disklens.Attribution, isDir bool, boxSize float32) {
	var spec *uikit.DiskEntryIconSpec
	if attr != nil {
		spec = &uikit.DiskEntryIconSpec{
			IconID:        attr.IconID,
			Category:      attr.Category,
			IsSystem:      attr.Safety == disklens.SafetySystem,
			IsLeftover:    attr.IsLeftover,
			ExeIconPath:   attr.ExeIconPath,
			LookupExeIcon: m.lookupOrScheduleDiskExeIcon,
		}
	}
	if attr != nil && attr.ExeIconPath != "" {
		exePath := attr.ExeIconPath
		ui.DynamicOn(func() bool {
			m.iconRev.Track()
			return m.hasDecodedDiskExeIcon(exePath)
		}, func(_ bool) {
			uikit.RenderDiskEntryIcon(p, spec, isDir, boxSize)
		})
		return
	}
	uikit.RenderDiskEntryIcon(p, spec, isDir, boxSize)
}

func (m *Module) lookupOrScheduleDiskExeIcon(exePath string) ui.ImageSource {
	m.diskWS.iconMu.RLock()
	img := m.diskWS.decodedIcons[exePath]
	m.diskWS.iconMu.RUnlock()
	if img != nil {
		return img
	}
	if m.diskWS.IconCache == nil || m.isDemo() || m.disableDesktop() {
		return nil
	}
	if pngBytes, ok := m.diskWS.IconCache.GetOrSchedule(exePath, func(spec string, raw []byte) {
		decoded, err := ui.DecodeImage(raw)
		if err != nil || decoded == nil {
			return
		}
		m.diskWS.iconMu.Lock()
		if m.diskWS.decodedIcons == nil {
			m.diskWS.decodedIcons = make(map[string]ui.ImageSource, 64)
		}
		m.diskWS.decodedIcons[spec] = decoded
		m.diskWS.iconMu.Unlock()
		m.runOnUI(func() {
			m.iconRev.Bump()
		})
	}); ok && len(pngBytes) > 0 {
		if decoded, err := ui.DecodeImage(pngBytes); err == nil && decoded != nil {
			m.diskWS.iconMu.Lock()
			if m.diskWS.decodedIcons == nil {
				m.diskWS.decodedIcons = make(map[string]ui.ImageSource, 64)
			}
			m.diskWS.decodedIcons[exePath] = decoded
			m.diskWS.iconMu.Unlock()
			return decoded
		}
	}
	return nil
}
