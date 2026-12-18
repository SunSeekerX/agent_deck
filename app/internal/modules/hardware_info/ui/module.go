package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	hw "agent_deck/internal/modules/hardware_info"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	hwTabOverview = 0
	hwTabCompute  = 1
	hwTabGraphics = 2
	hwTabStorage  = 3
	hwTabAI       = 4

	hwLiveInterval   = 2 * time.Second
	hwHistoryMaxSize = 24
)

type hwWorkspaceState struct {
	Service     *hw.Service
	Snapshot    hw.HardwareSnapshot
	Live        hw.LiveTelemetry
	CPUHistory  []float64
	MemHistory  []float64
	GPUHistory  []float64
	Tab         int
	Loaded      bool
	Scanning    bool
	LiveEnabled bool
	DemoStep    int
	ScanErr     string
}

// Module 是「硬件配置」垂直业务积木的 MyGo GPU UI 入口。
type Module struct {
	host       host.HostContext
	ws         hwWorkspaceState
	headerRev  uikit.Rev
	tabRev     uikit.Rev
	contentRev uikit.Rev
	liveRev    uikit.Rev

	unsubConfig func()

	// 跨线程只读原子节拍守卫状态（供后台定时协程安全调用 NeedsUITick 实现离页 0Hz 零唤醒）
	activeFlag       atomic.Bool
	liveEnabledFlag  atomic.Bool
	liveInFlightFlag atomic.Bool
	lastLiveNano     atomic.Int64
	scanInFlight     atomic.Bool
}

var (
	_ host.Feature          = (*Module)(nil)
	_ host.LifecycleHook    = (*Module)(nil)
	_ host.BackgroundTicker = (*Module)(nil)
	_ host.TickNeedChecker  = (*Module)(nil)
	_ host.CommandProvider  = (*Module)(nil)
	_ host.ShortcutProvider = (*Module)(nil)
	_ host.RouteReceiver    = (*Module)(nil)
	_ host.DemoLoader       = (*Module)(nil)
)

// New 创建硬件配置垂直业务积木实例。
func New() *Module {
	m := &Module{
		ws: hwWorkspaceState{
			Service:     hw.NewService(),
			LiveEnabled: true,
		},
	}
	m.liveEnabledFlag.Store(true)
	return m
}

// ID 返回模块唯一标识。
func (m *Module) ID() host.ModuleID {
	return host.ModuleHardware
}

// Meta 返回导航轨元数据、快捷键提示与动态徽标。
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleHardware,
		Group:        host.GroupTools,
		LabelKey:     "t_nav_module_hardware",
		DescKey:      "t_nav_module_hardware_desc",
		Icon:         uikit.IconHardware,
		ShortcutHint: "Ctrl+Shift+H",
		Loading: func() bool {
			return m.ws.Scanning
		},
		Badge: m.moduleBadge,
	}
}

func (m *Module) moduleBadge() string {
	if !m.ws.Loaded {
		return ""
	}
	for _, g := range m.ws.Snapshot.GPUs {
		if g.Discrete && g.VRAMBytes > 0 {
			return hw.FormatBytesIEC(g.VRAMBytes)
		}
	}
	if m.ws.Snapshot.Memory.TotalBytes > 0 {
		return hw.FormatBytesIEC(m.ws.Snapshot.Memory.TotalBytes)
	}
	return ""
}

// Init 绑定宿主上下文并在演示模式下预填完整工作站硬件数据。
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	if m.ws.Service == nil {
		m.ws.Service = hw.NewService()
	}
	m.liveEnabledFlag.Store(m.ws.LiveEnabled)
	if h != nil {
		if bus := h.Events(); bus != nil {
			m.unsubConfig = uistore.Subscribe(bus, func(_ host.ConfigChangedEvent) {
				m.headerRev.Bump()
				m.contentRev.Bump()
			})
		}
		if h.IsDemo() {
			m.LoadDemoData()
		}
	}
	return nil
}

// Render 渲染硬件配置主视图。
func (m *Module) Render(p uikit.Palette) {
	m.renderHardwareModule(p)
}

// OnEnter 切入硬件页面时激活按需实时监控并触发首次扫描。
func (m *Module) OnEnter() {
	m.activeFlag.Store(true)
	m.ensureScanned()
	if m.ws.LiveEnabled && m.ws.Loaded {
		m.sampleLiveAsync()
	}
}

// OnLeave 离开硬件页面时立即停止实时监控节拍（保证 0Hz 零后台唤醒）。
func (m *Module) OnLeave() {
	m.activeFlag.Store(false)
}

// BeforeQuit 硬件配置模块为纯只读采集，无退出阻塞项。
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	return nil
}

// Shutdown 有序关闭模块。
func (m *Module) Shutdown(_ context.Context) error {
	m.activeFlag.Store(false)
	if m.unsubConfig != nil {
		m.unsubConfig()
		m.unsubConfig = nil
	}
	return nil
}

func (m *Module) privacyMask() bool {
	return host.PrivacyMaskEnabled(m.host)
}

func (m *Module) maskIP(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskIP(raw)
}

func (m *Module) maskMAC(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	s := strings.TrimSpace(raw)
	sep := ":"
	if strings.Contains(s, "-") {
		sep = "-"
	}
	parts := strings.Split(s, sep)
	if len(parts) == 6 {
		return parts[0] + sep + parts[1] + sep + "**" + sep + "**" + sep + "**" + sep + parts[5]
	}
	return privacy.MaskPlaceholder
}

func (m *Module) maskSerial(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	return privacy.MaskSecret(raw, true)
}

// NeedsUITick 实现 host.TickNeedChecker：离页、暂停或采样中返回 false（0Hz 零唤醒）；
// 仅在活跃查看硬件页且开启实时监控时按 2s 间隔唤醒采样。
func (m *Module) NeedsUITick(now time.Time, _ uint64) bool {
	if !m.activeFlag.Load() || !m.liveEnabledFlag.Load() || m.liveInFlightFlag.Load() {
		return false
	}
	last := m.lastLiveNano.Load()
	if last == 0 {
		return true
	}
	return now.UnixNano()-last >= int64(hwLiveInterval)
}

// OnTick 在宿主 UI 线程收到节拍时，非阻塞派发一次后台轻采样。
func (m *Module) OnTick(now time.Time, _ int) {
	if !m.NeedsUITick(now, 0) {
		return
	}
	m.sampleLiveAsync()
}

// Commands 向全局命令面板贡献硬件配置快捷命令。
func (m *Module) Commands() []host.CommandAction {
	return []host.CommandAction{
		{
			ID:                  "mod:hardware",
			Category:            "module",
			Title:               i18n.T("t_hw_cmd_open"),
			LanguageNeutralName: "Hardware Profile",
			Keywords:            "hardware cpu gpu ram memory disk monitor smbios edid nvml ai specs",
			Icon:                uikit.IconHardware,
			Priority:            72,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleHardware, nil)
				}
			},
		},
		{
			ID:                  "act:hardware_rescan",
			Category:            "action",
			Title:               i18n.T("t_hw_cmd_rescan"),
			LanguageNeutralName: "Rescan Hardware",
			Keywords:            "hardware rescan refresh cpu gpu ram",
			Icon:                uikit.IconRefresh,
			Priority:            66,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleHardware, nil)
				}
				m.ScanAsync(true)
			},
		},
		{
			ID:                  "act:hardware_copy_spec",
			Category:            "action",
			Title:               i18n.T("t_hw_cmd_copy"),
			LanguageNeutralName: "Copy Hardware Spec Sheet",
			Keywords:            "hardware copy spec sheet export config",
			Icon:                uikit.IconCopy,
			Priority:            64,
			Execute: func() {
				if !m.ws.Loaded {
					m.ScanAsync(false)
					return
				}
				m.CopySpecSheetText()
			},
		},
	}
}

// HandleShortcut 支持 Ctrl+Shift+H 全局快捷键直达硬件配置页。
func (m *Module) HandleShortcut() bool {
	c := ui.Current()
	if c == nil || m.host == nil {
		return false
	}
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyH, uikit.Action(func() {
		if cur := ui.Current(); cur != nil && cur.FocusTakesText() {
			return
		}
		m.host.Navigate(host.ModuleHardware, nil)
	}))
	return false
}

// OnNavigate 支持通过路由参数直达指定子页签（如 "ai"、"gpu"、"storage"、"compute"）。
func (m *Module) OnNavigate(payload any) {
	if tab, ok := payload.(string); ok {
		switch strings.ToLower(strings.TrimSpace(tab)) {
		case "overview":
			m.ws.Tab = hwTabOverview
		case "compute", "cpu", "memory", "ram":
			m.ws.Tab = hwTabCompute
		case "graphics", "gpu", "display":
			m.ws.Tab = hwTabGraphics
		case "storage", "disk", "network":
			m.ws.Tab = hwTabStorage
		case "ai", "readiness":
			m.ws.Tab = hwTabAI
		}
		m.tabRev.Bump()
	}
	m.ensureScanned()
}

// LoadDemoData 加载演示工作站硬件数据。
func (m *Module) LoadDemoData() {
	snap := hw.BuildDemoSnapshot()
	m.ws.Snapshot = snap
	m.ws.Loaded = true
	m.ws.Scanning = false
	m.ws.ScanErr = ""
	m.ws.DemoStep = 0
	live := hw.BuildDemoTelemetry(0)
	m.applyLiveSampleLocked(live)
	m.bumpAll()
}

// RefreshDemoLocalizedData 语言热切换时刷新展示态信号。
func (m *Module) RefreshDemoLocalizedData() {
	m.bumpAll()
}

func (m *Module) bumpAll() {
	m.headerRev.Bump()
	m.tabRev.Bump()
	m.contentRev.Bump()
	m.liveRev.Bump()
	uikit.BumpChrome()
}

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) disableDesktop() bool {
	return m.host != nil && m.host.DisableDesktop()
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
		m.host.Toast(host.ToastSpec{Title: title, Description: desc, Kind: kind})
	}
}

func (m *Module) ensureScanned() {
	if m.ws.Loaded || m.ws.Scanning {
		return
	}
	m.ScanAsync(false)
}

// ScanAsync 在后台 goroutine 执行零子进程完整硬件扫描，完成后安全回写 UI 状态。
func (m *Module) ScanAsync(force bool) {
	if m.isDemo() {
		m.LoadDemoData()
		return
	}
	if !force && m.ws.Loaded {
		return
	}
	if !m.scanInFlight.CompareAndSwap(false, true) {
		return
	}
	m.ws.Scanning = true
	m.ws.ScanErr = ""
	m.headerRev.Bump()
	uikit.BumpChrome()

	svc := m.ws.Service
	if svc == nil {
		svc = hw.NewService()
		m.ws.Service = svc
	}
	run := func() {
		defer m.scanInFlight.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		snap, err := svc.Scan(ctx)
		live := svc.SampleLive(ctx)
		m.updateUI(func() {
			m.ws.Scanning = false
			if err != nil {
				m.ws.ScanErr = err.Error()
				m.headerRev.Bump()
				uikit.BumpChrome()
				return
			}
			m.ws.Snapshot = snap
			m.ws.Loaded = true
			m.ws.ScanErr = ""
			m.applyLiveSampleLocked(live)
			m.bumpAll()
		})
	}
	if m.disableDesktop() {
		run()
		return
	}
	go run()
}

func (m *Module) sampleLiveAsync() {
	if !m.liveInFlightFlag.CompareAndSwap(false, true) {
		return
	}
	now := time.Now()
	m.lastLiveNano.Store(now.UnixNano())

	if m.isDemo() {
		m.ws.DemoStep++
		step := m.ws.DemoStep
		m.liveInFlightFlag.Store(false)
		m.applyLiveSampleLocked(hw.BuildDemoTelemetry(step))
		m.liveRev.Bump()
		return
	}

	svc := m.ws.Service
	if svc == nil {
		m.liveInFlightFlag.Store(false)
		return
	}
	run := func() {
		defer m.liveInFlightFlag.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		sample := svc.SampleLive(ctx)
		m.updateUI(func() {
			m.applyLiveSampleLocked(sample)
			m.liveRev.Bump()
		})
	}
	if m.disableDesktop() {
		run()
		return
	}
	go run()
}

func (m *Module) applyLiveSampleLocked(sample hw.LiveTelemetry) {
	m.ws.Live = sample
	m.lastLiveNano.Store(time.Now().UnixNano())
	m.ws.CPUHistory = appendRingFloat64(m.ws.CPUHistory, sample.CPUPercent, hwHistoryMaxSize)
	m.ws.MemHistory = appendRingFloat64(m.ws.MemHistory, sample.MemPercent, hwHistoryMaxSize)
	if len(sample.GPUs) > 0 {
		// 1-to-1 精确匹配多卡 NVML 遥测：先按稳定 NVMLIndex 匹配，再按名称匹配，最后按未使用顺序兜底，杜绝排序后串卡
		usedLive := make([]bool, len(sample.GPUs))
		matchedLiveIdx := make([]int, len(m.ws.Snapshot.GPUs))
		for i := range matchedLiveIdx {
			matchedLiveIdx[i] = -1
		}
		// Pass 1: 精确 NVMLIndex 匹配
		for i := range m.ws.Snapshot.GPUs {
			g := &m.ws.Snapshot.GPUs[i]
			if !g.IsNVIDIA || !g.HasNVMLIndex {
				continue
			}
			for j, gLive := range sample.GPUs {
				if !usedLive[j] && gLive.Index == g.NVMLIndex {
					matchedLiveIdx[i] = j
					usedLive[j] = true
					break
				}
			}
		}
		// Pass 2: 名称精确 / 包含匹配（用于未记录 NVMLIndex 的快照）
		for i := range m.ws.Snapshot.GPUs {
			if matchedLiveIdx[i] >= 0 || !m.ws.Snapshot.GPUs[i].IsNVIDIA {
				continue
			}
			gName := strings.TrimSpace(m.ws.Snapshot.GPUs[i].Name)
			gNameLow := strings.ToLower(gName)
			for j, gLive := range sample.GPUs {
				if usedLive[j] || strings.TrimSpace(gLive.Name) == "" {
					continue
				}
				lLow := strings.ToLower(strings.TrimSpace(gLive.Name))
				if gNameLow == lLow || (gNameLow != "" && (strings.Contains(gNameLow, lLow) || strings.Contains(lLow, gNameLow))) {
					matchedLiveIdx[i] = j
					usedLive[j] = true
					break
				}
			}
		}
		// Pass 3: 剩余未分配 NVIDIA 显卡依次认领未使用的 NVML 样本
		for i := range m.ws.Snapshot.GPUs {
			if matchedLiveIdx[i] >= 0 || !m.ws.Snapshot.GPUs[i].IsNVIDIA {
				continue
			}
			for j := range sample.GPUs {
				if !usedLive[j] {
					matchedLiveIdx[i] = j
					usedLive[j] = true
					break
				}
			}
		}

		primaryLiveIdx := -1
		for i, j := range matchedLiveIdx {
			if j < 0 {
				continue
			}
			gLive := sample.GPUs[j]
			if primaryLiveIdx < 0 && gLive.Available {
				primaryLiveIdx = j
			}
			m.ws.Snapshot.GPUs[i].HasNVMLIndex = true
			m.ws.Snapshot.GPUs[i].NVMLIndex = gLive.Index
			m.ws.Snapshot.GPUs[i].TelemetryAvailable = gLive.Available
			m.ws.Snapshot.GPUs[i].UtilizationPct = gLive.UtilizationPct
			m.ws.Snapshot.GPUs[i].VRAMUsedBytes = gLive.VRAMUsedBytes
			m.ws.Snapshot.GPUs[i].TempC = gLive.TempC
			m.ws.Snapshot.GPUs[i].PowerW = gLive.PowerW
			m.ws.Snapshot.GPUs[i].PowerLimitW = gLive.PowerLimitW
			m.ws.Snapshot.GPUs[i].FanPct = gLive.FanPct
			m.ws.Snapshot.GPUs[i].GraphicsClockMHz = gLive.GraphicsClockMHz
			m.ws.Snapshot.GPUs[i].MemoryClockMHz = gLive.MemoryClockMHz
		}
		if primaryLiveIdx < 0 && sample.GPUs[0].Available {
			primaryLiveIdx = 0
		}
		if primaryLiveIdx >= 0 {
			m.ws.GPUHistory = appendRingFloat64(m.ws.GPUHistory, float64(sample.GPUs[primaryLiveIdx].UtilizationPct), hwHistoryMaxSize)
		}
	}
}

func appendRingFloat64(dst []float64, val float64, limit int) []float64 {
	if limit <= 0 {
		return dst
	}
	if len(dst) >= limit {
		copy(dst, dst[len(dst)-limit+1:])
		dst[limit-1] = val
		return dst[:limit]
	}
	return append(dst, val)
}

// ToggleLiveMonitor 切换实时轻监控开关并同步原子守卫标志。
func (m *Module) ToggleLiveMonitor() {
	m.ws.LiveEnabled = !m.ws.LiveEnabled
	m.liveEnabledFlag.Store(m.ws.LiveEnabled)
	if m.ws.LiveEnabled && m.ws.Loaded {
		m.lastLiveNano.Store(0)
		m.sampleLiveAsync()
	}
	m.headerRev.Bump()
	m.liveRev.Bump()
}

// CopySpecSheetText 一键复制本机精简硬件配置单到剪贴板。
func (m *Module) CopySpecSheetText() {
	txt := hw.FormatSpecSheetText(m.ws.Snapshot, i18n.Active())
	if m.host != nil {
		m.host.CopyToClipboard(txt)
	}
	m.toast(i18n.T("t_hw_toast_copied_title"), i18n.T("t_hw_toast_copied_desc"), "success")
}

// CopySpecSheetMarkdown 一键复制详细 Markdown 硬件配置报告。
func (m *Module) CopySpecSheetMarkdown() {
	txt := hw.FormatSpecSheetMarkdown(m.ws.Snapshot, i18n.Active())
	if m.host != nil {
		m.host.CopyToClipboard(txt)
	}
	m.toast(i18n.T("t_hw_toast_copied_title"), i18n.T("t_hw_toast_copied_desc"), "success")
}

// ExportReportAsync 导出 Markdown 或 JSON 格式硬件报告到本地文件。
func (m *Module) ExportReportAsync(format string) {
	var raw []byte
	var ext, filterName, defName string
	dateTag := time.Now().Format("20060102")
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		var err error
		raw, err = hw.FormatSpecSheetJSON(m.ws.Snapshot)
		if err != nil {
			m.toast(i18n.T("t_hw_toast_export_failed"), err.Error(), "error")
			return
		}
		ext, filterName = ".json", "JSON"
		defName = fmt.Sprintf("agentdeck_hardware_%s.json", dateTag)
	default:
		raw = []byte(hw.FormatSpecSheetMarkdown(m.ws.Snapshot, i18n.Active()))
		ext, filterName = ".md", "Markdown"
		defName = fmt.Sprintf("agentdeck_hardware_%s.md", dateTag)
	}

	if m.isDemo() || m.disableDesktop() {
		if m.host != nil {
			m.host.CopyToClipboard(string(raw))
		}
		m.toast(i18n.T("t_hw_toast_copied_title"), defName, "success")
		return
	}
	var parent *mygo.Window
	if m.host != nil {
		parent = m.host.Window()
	}
	title := i18n.T("t_hw_btn_export")
	go func() {
		dst, serr := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:            parent,
			Title:             title,
			DefaultPath:       defName,
			Filters:           []mygo.FileFilter{{Name: filterName, Extensions: []string{strings.TrimPrefix(ext, ".")}}},
			CreateDirectories: true,
		})
		if serr != nil || strings.TrimSpace(dst) == "" {
			return
		}
		outPath := dst
		if filepath.Ext(outPath) == "" {
			outPath += ext
		}
		werr := os.WriteFile(outPath, raw, 0o644)
		m.updateUI(func() {
			if werr != nil {
				m.toast(i18n.T("t_hw_toast_export_failed"), werr.Error(), "error")
				return
			}
			m.toast(i18n.T("t_hw_toast_exported_title"), outPath, "success")
		})
	}()
}

func (m *Module) navigateTo(modID host.ModuleID) {
	if m.host != nil {
		m.host.Navigate(modID, nil)
	}
}

func (m *Module) searchQuery() string {
	if m.host == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(m.host.Query()))
}

func (m *Module) copyValue(label, val string) {
	v := strings.TrimSpace(val)
	if v == "" || v == "-" {
		return
	}
	if m.host != nil {
		m.host.CopyToClipboard(v)
	}
	m.toast(i18n.T("t_hw_toast_copied_title"), label+": "+v, "info")
}
