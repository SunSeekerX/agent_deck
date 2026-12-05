package ui

import (
	"context"
	"strings"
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
	host      host.HostContext
	diskWS    diskWorkspaceState
	analytics diskAnalyticsState
}

var (
	_ host.Feature          = (*Module)(nil)
	_ host.OverlayProvider  = (*Module)(nil)
	_ host.LifecycleHook    = (*Module)(nil)
	_ host.DemoLoader       = (*Module)(nil)
	_ host.CommandProvider  = (*Module)(nil)
	_ host.RouteReceiver    = (*Module)(nil)
	_ host.ShortcutProvider = (*Module)(nil)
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
			return m.diskWS.Scanning
		},
		AccentDot: func() bool {
			return m.diskWS.Scanning
		},
		Badge: func() string {
			return m.diskModuleBadge()
		},
	}
}

// Init 绑定宿主上下文并按运行模式初始化规则管理器与演示数据。
func (m *Module) Init(h host.HostContext) error {
	m.host = h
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
func (m *Module) Render(c *ui.Context, p uikit.Palette) {
	m.renderDiskModule(c, p)
}

// RegisterOverlays 向宿主统一浮层栈注册空间分析模块的全部模态弹窗。
func (m *Module) RegisterOverlays(stack *uistore.OverlayStack[*ui.Context, uikit.Palette]) {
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
			if !m.diskWS.DeleteModal.Busy {
				m.diskWS.DeleteModal.Open = false
			}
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
			if !m.diskWS.RulesModal.Syncing {
				m.diskWS.RulesModal.Open = false
			}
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
			if !m.diskWS.NewFolderModal.Busy {
				m.diskWS.NewFolderModal.Open = false
			}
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
			if !m.diskWS.RenameModal.Busy {
				m.diskWS.RenameModal.Open = false
			}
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

// Shutdown 有序取消全部在途扫盘、重复文件扫描、扩展名统计与增长对比后台任务。
func (m *Module) Shutdown(_ context.Context) error {
	m.StopScan()
	m.StopDuplicateScan()
	m.analytics.DiskExtRunner.Cancel()
	m.analytics.DiskGrowthRunner.Cancel()
	m.analytics.DiskExtComputing = false
	m.analytics.DiskGrowthLoading = false
	return nil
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
	m.diskWS.ActiveTree = demoTree
	m.diskWS.AnalyzedTrees[m.diskWS.Targets[0].ID] = demoTree
	m.diskWS.BrowseMode = false
	m.diskWS.DrillRoot = 0
	m.clearDiskSelection()
	m.diskWS.Expanded = make(map[uint32]bool, 64)
	m.expandTopDiskChildrenLocked()
	m.diskWS.FlatDirty = true
	m.rebuildDiskFlatRowsLocked()
	m.analytics.DiskDupScanned = false
	m.analytics.DiskExtItems = nil
	m.analytics.DiskGrowthTrackedKey = ""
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
			m.diskWS.ActiveTree = rebuilt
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
			Execute: func(_ *ui.Context) {
				if m.host != nil {
					m.host.Navigate(host.ModuleDisk, nil)
				}
			},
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
			Execute: func(_ *ui.Context) {
				if m.host != nil {
					m.host.Navigate(host.ModuleDisk, nil)
				}
				m.StartSelectedScan()
			},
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
			Execute: func(_ *ui.Context) {
				if m.host != nil {
					m.host.Navigate(host.ModuleDisk, nil)
				}
				m.PickFolderAndScan()
			},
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
			Execute: func(_ *ui.Context) {
				if m.host != nil {
					m.host.Navigate(host.ModuleDisk, nil)
				}
				m.OpenRulesModal()
			},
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
			Execute: func(_ *ui.Context) {
				if m.host != nil {
					m.host.Navigate(host.ModuleDisk, nil)
				}
				inBrowse := m.diskWS.BrowseMode || m.diskWS.ActiveTree == nil
				m.TriggerLockInspect(m.diskWS.ActiveTree, inBrowse)
			},
		},
	}
}

// HandleShortcut 在空间分析模块处于活跃态时处理 Esc 清除多选区。
func (m *Module) HandleShortcut(c *ui.Context) bool {
	if c == nil || m.host == nil || m.host.ActiveModule() != host.ModuleDisk {
		return false
	}
	if m.hasBlockingModal() || c.FocusTakesText() {
		return false
	}
	if c.Shortcut(0, ui.KeyEscape) {
		if m.diskWS.BrowseMode && m.diskBrowseSelectedCount() > 0 {
			m.clearDiskBrowseSelection()
			return true
		}
		if !m.diskWS.BrowseMode && m.diskSelectedCount() > 0 {
			m.clearDiskSelection()
			return true
		}
	}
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

func (m *Module) updateUI(fn func()) {
	if fn == nil {
		return
	}
	if m.host != nil {
		m.host.UpdateUI(fn)
		return
	}
	fn()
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

func (m *Module) modalWidth(c *ui.Context, cjkW, nonCJKDelta float32) float32 {
	w := cjkW
	if !m.isCJK() {
		w += nonCJKDelta
	}
	winW, _ := c.Size()
	if winW > 0 && winW-32 < w {
		w = max(float32(300), winW-32)
	}
	return w
}

func (m *Module) renderDiskEntryIcon(c *ui.Context, p uikit.Palette, attr *disklens.Attribution, isDir bool, boxSize float32) {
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
	uikit.RenderDiskEntryIcon(c, p, spec, isDir, boxSize)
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
		m.updateUI(func() {})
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
