package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/drivers/winclean"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	junkcleaner "agent_deck/internal/modules/junk_cleaner"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	cleanerTabRegular = iota
	cleanerTabArtifacts
	cleanerTabHeavy
	cleanerTabHistory
)

type hostEcoAdapter struct {
	h host.HostContext
}

func (a hostEcoAdapter) ScanEcoCaches(ctx context.Context) []junkcleaner.EcoCacheSummary {
	port, ok := host.UseService[host.EcoCachePort](a.h)
	if !ok || port == nil {
		return nil
	}
	items := port.ScanWindowsEcoCaches(ctx)
	out := make([]junkcleaner.EcoCacheSummary, 0, len(items))
	for _, it := range items {
		out = append(out, junkcleaner.EcoCacheSummary{
			ID:             it.ID,
			Name:           it.Name,
			Ecosystem:      it.Ecosystem,
			Path:           it.Path,
			SizeBytes:      it.SizeBytes,
			FileCount:      it.FileCount,
			CleanCmd:       it.CleanCmd,
			Caution:        it.Caution,
			CanDirectClean: it.CanDirectClean,
		})
	}
	return out
}

func (a hostEcoAdapter) CleanEcoCache(ctx context.Context, id string) (int64, error) {
	port, ok := host.UseService[host.EcoCachePort](a.h)
	if !ok || port == nil {
		return 0, fmt.Errorf("eco cache service unavailable")
	}
	return port.CleanWindowsEcoCache(ctx, id)
}

type regularFilterKey struct {
	rev   uint64
	cat   string
	tier  string
	query string
}

type artifactFilterKey struct {
	rev     uint64
	minDays int
	eco     string
	query   string
}

func normalizeCleanerDeleteMode(mode string) string {
	if strings.TrimSpace(mode) == "permanent" {
		return "permanent"
	}
	return "recycle"
}

type artifactCleanPlan struct {
	Items           []winclean.ArtifactHit
	TotalBytes      int64
	DeleteMode      string
	IsPermanent     bool
	TitleKey        string
	MessageKey      string
	ConfirmLabelKey string
	Danger          bool
}

func buildArtifactCleanPlan(items []winclean.ArtifactHit, deleteMode string) artifactCleanPlan {
	copied := append([]winclean.ArtifactHit(nil), items...)
	var totalBytes int64
	for _, h := range copied {
		totalBytes += h.SizeBytes
	}
	mode := normalizeCleanerDeleteMode(deleteMode)
	isPerm := mode == "permanent"
	plan := artifactCleanPlan{
		Items:       copied,
		TotalBytes:  totalBytes,
		DeleteMode:  mode,
		IsPermanent: isPerm,
		Danger:      isPerm,
	}
	if isPerm {
		plan.TitleKey = "t_cleaner_confirm_art_perm_title"
		plan.MessageKey = "t_cleaner_confirm_art_perm_msg"
		plan.ConfirmLabelKey = "t_cleaner_btn_delete_permanent_selected"
	} else {
		plan.TitleKey = "t_cleaner_confirm_art_title"
		plan.MessageKey = "t_cleaner_confirm_art_msg"
		plan.ConfirmLabelKey = "t_cleaner_btn_move_recycle_selected"
	}
	return plan
}

func (p artifactCleanPlan) confirmSpec(onConfirm func()) host.ConfirmSpec {
	return host.ConfirmSpec{
		Title:        i18n.T(p.TitleKey),
		Message:      i18n.Tf(p.MessageKey, i18n.Args{"count": len(p.Items), "size": formatBytesClean(p.TotalBytes)}),
		ConfirmLabel: i18n.T(p.ConfirmLabelKey),
		Danger:       p.Danger,
		OnConfirm:    onConfirm,
	}
}

type regularCleanPlan struct {
	Items           []junkcleaner.ScannedItem
	Preview         junkcleaner.CleanPreview
	DeleteMode      string
	ExcludePaths    []string
	IsPermanent     bool
	TitleKey        string
	ConfirmLabelKey string
	Danger          bool
}

func buildRegularCleanPlan(items []junkcleaner.ScannedItem, deleteMode string, excludePaths []string) regularCleanPlan {
	copiedItems := append([]junkcleaner.ScannedItem(nil), items...)
	copiedExcludes := append([]string(nil), excludePaths...)
	mode := normalizeCleanerDeleteMode(deleteMode)
	prev := junkcleaner.BuildCleanPreview(copiedItems, mode)
	isPerm := mode == "permanent"
	plan := regularCleanPlan{
		Items:        copiedItems,
		Preview:      prev,
		DeleteMode:   mode,
		ExcludePaths: copiedExcludes,
		IsPermanent:  isPerm,
		Danger:       isPerm,
		TitleKey:     "t_cleaner_prev_title",
	}
	if isPerm {
		plan.ConfirmLabelKey = "t_cleaner_btn_delete_permanent_selected"
	} else {
		plan.ConfirmLabelKey = "t_cleaner_btn_confirm_clean"
	}
	return plan
}

type previewModalState struct {
	Open    bool
	Items   []junkcleaner.ScannedItem
	Preview junkcleaner.CleanPreview
	Plan    regularCleanPlan
}

type resultModalState struct {
	Open   bool
	Result junkcleaner.CleanResult
}

type cleanerWorkspaceState struct {
	engine *junkcleaner.Engine
	cfg    junkcleaner.Config
	rev    uistore.Revision

	Tab int

	// 常规与软件清理态
	Scanned     bool
	Scanning    bool
	ScanStage   string
	ScanPct     float32
	ScanErr     string
	Report      junkcleaner.ScanReport
	CatFilter   string // all | system | browser | apps | dev_eco | drivers | community
	TierFilter  string // all | safe | review
	CheckedIDs  uistore.SelectionSet
	ExpandedIDs   map[string]bool
	regularScroll *ui.ScrollState
	regularMemo uistore.Memo[regularFilterKey, []junkcleaner.ScannedItem]

	// 清理执行态
	Cancelling   bool
	cleanCancel  context.CancelFunc
	Cleaning     bool
	CleanPct     float32
	CleanStage   string
	PreviewModal previewModalState
	ResultModal  resultModalState

	// 开发者冷项目构建产物态
	ScanningArtifacts bool
	ArtifactsLoaded   bool
	ArtifactsScanned  int
	ArtifactHits      []winclean.ArtifactHit
	ArtifactEcoFilter string
	ArtifactSelection uistore.SelectionSet
	artifactMemo      uistore.Memo[artifactFilterKey, []winclean.ArtifactHit]

	// 重型系统维护态（WinSxS / Windows.old / WSL VHDX / 孤立 MSI 隔离区）
	HeavyBusy       bool
	HeavyLabel      string
	ScanningMSI     bool
	MSILoaded       bool
	MSIReport       winclean.MSIOrphanReport
	MSISelection    uistore.SelectionSet
	QuarantineItems []winclean.MSIQuarantineItem
	WSLVHDXList     []host.DiskWSLVHDXInfo

	// 历史审计与外部 Winapp2 统计
	AuditRecords []junkcleaner.AuditRecord

	ScanRunner     uistore.LatestRunner
	ArtifactRunner uistore.LatestRunner
	CleanRunner    uistore.LatestRunner

	cleanArtifactsFn func(context.Context, []winclean.ArtifactHit, string) junkcleaner.CleanResult
	executeCleanFn   func(context.Context, []junkcleaner.ScannedItem, junkcleaner.CleanExecOptions, func(string, int, int)) junkcleaner.CleanResult

	rootCtx    context.Context
	rootCancel context.CancelFunc
}

func (m *Module) initState(logsDir string) {
	if m.ws.rootCancel != nil {
		m.ws.rootCancel()
	}
	rCtx, rCancel := context.WithCancel(context.Background())
	m.ws = cleanerWorkspaceState{
		cfg:               junkcleaner.DefaultConfig(),
		CatFilter:         "all",
		TierFilter:        "all",
		ArtifactEcoFilter: "all",
		ExpandedIDs:       map[string]bool{},
		rootCtx:           rCtx,
		rootCancel:        rCancel,
	}
	eng := junkcleaner.NewEngine(logsDir, hostEcoAdapter{h: m.host})
	eng.ProtectedDriverKeysFn = m.readProtectedDriverKeys
	m.ws.engine = eng
}

func (m *Module) opCtx() context.Context {
	if m.ws.rootCtx != nil {
		return m.ws.rootCtx
	}
	return context.Background()
}

func (m *Module) cancelAllOps() {
	m.ws.ScanRunner.Cancel()
	m.ws.ArtifactRunner.Cancel()
	m.ws.CleanRunner.Cancel()
	if m.ws.rootCancel != nil {
		m.ws.rootCancel()
	}
	m.ws.Cleaning = false
	m.ws.HeavyBusy = false
	m.ws.PreviewModal.Open = false
	m.setTaskbarProgress(host.TaskbarProgressNone, 0)
}

// readProtectedDriverKeys 直接从宿主全局配置读取驱动管理模块持久化的用户锁定保护键（零跨模块水平依赖）。
func (m *Module) readProtectedDriverKeys() map[string]bool {
	if m.host == nil {
		return nil
	}
	cfg := m.host.Config()
	type driverProtSection struct {
		ProtectedKeys []string `json:"protectedKeys"`
	}
	sec, err := appcfg.DecodeSection[driverProtSection](&cfg, "driver_manager")
	if err != nil || len(sec.ProtectedKeys) == 0 {
		return nil
	}
	out := make(map[string]bool, len(sec.ProtectedKeys))
	for _, k := range sec.ProtectedKeys {
		norm := strings.ToLower(strings.TrimSpace(k))
		if norm != "" {
			out[norm] = true
		}
	}
	return out
}

func (m *Module) loadModuleConfig() {
	if m.host == nil {
		return
	}
	cfg := m.host.Config()
	m.ws.cfg = junkcleaner.LoadConfig(&cfg)
	m.ws.engine.LogsDir = m.host.Layout().LogsDir
}

func (m *Module) saveModuleConfig() {
	if m.host == nil || m.host.IsDemo() {
		return
	}
	sec := m.ws.cfg
	m.host.UpdateConfig(func(cfg *appcfg.Config) {
		_ = junkcleaner.SaveConfig(cfg, sec)
	})
	m.host.SaveConfigAsync()
}

func (m *Module) quarantineDir() string {
	dataDir := ""
	if m.host != nil {
		dataDir = m.host.DataDir()
	}
	return junkcleaner.EffectiveQuarantineDir(dataDir)
}

func (m *Module) driverBackupRoot() string {
	if m.host != nil && m.host.DataDir() != "" {
		return filepath.Join(m.host.DataDir(), "driver_backups")
	}
	return ""
}

func (m *Module) refreshLightMeta() {
	if m.host != nil && m.host.IsDemo() {
		return
	}
	qDir := m.quarantineDir()
	eng := m.ws.engine
	go func() {
		qItems := winclean.ListMSIQuarantineItems(qDir)
		audits := eng.RecentAuditRecords(40)
		var vhdx []host.DiskWSLVHDXInfo
		if port, ok := host.UseService[host.DiskLensBridgePort](m.host); ok && port != nil {
			vhdx = port.DiscoverWSLVHDX()
		}
		m.updateUI(func() {
			m.ws.QuarantineItems = qItems
			m.ws.AuditRecords = audits
			m.ws.WSLVHDXList = vhdx
			m.listRev.Bump()
		})
	}()
}

// ScanAllAsync 触发全量分层并发垃圾体检扫描（100ms 合并节流推送进度）。
func (m *Module) ScanAllAsync() {
	if m.host != nil && m.host.IsDemo() {
		m.LoadDemoData()
		return
	}
	if m.ws.Scanning || m.ws.Cleaning || m.ws.HeavyBusy {
		return
	}
	m.ws.Scanning = true
	m.ws.ScanErr = ""
	m.ws.ScanPct = 5
	m.bumpProgress()
	cfg := m.ws.cfg
	eng := *m.ws.engine
	protected := m.readProtectedDriverKeys()
	eng.ProtectedDriverKeysFn = func() map[string]bool { return protected }

	type scanOut struct {
		rep junkcleaner.ScanReport
		err error
	}
	uistore.RunLatest(&m.ws.ScanRunner, m.opCtx(), m.updateUI, func(ctx context.Context) scanOut {
		c, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		rep, err := eng.Scan(c, cfg, func(stage string, done, total int) {
			pct := float32(done) * 100 / float32(max(1, total))
			m.updateUI(func() {
				m.ws.ScanStage = stage
				m.ws.ScanPct = pct
				m.headerRev.Bump()
			})
		})
		return scanOut{rep: rep, err: err}
	}, func(out scanOut) {
		m.ws.Scanning = false
		m.ws.ScanPct = 100
		if out.err != nil {
			m.ws.ScanErr = out.err.Error()
			m.bumpAll()
			return
		}
		m.ws.Scanned = true
		m.ws.Report = out.rep
		m.ws.CheckedIDs.Clear()
		// 默认仅勾选 TierSafe 且无运行中进程冲突的安全项
		for _, it := range out.rep.Items {
			if it.Rule.DefaultChecked && it.Rule.Tier == winclean.TierSafe && it.SizeBytes > 0 && len(it.RunningConflicts) == 0 {
				m.ws.CheckedIDs.Set(it.Rule.ID, true)
			}
		}
		m.ws.rev.Bump()
		m.bumpAll()
	})
}

func (m *Module) OpenCleanPreview(safeOnly bool) {
	if m.ws.Cleaning || m.ws.HeavyBusy {
		return
	}
	var picked []junkcleaner.ScannedItem
	for _, it := range m.ws.Report.Items {
		if safeOnly {
			if it.Rule.Tier == winclean.TierSafe && it.SizeBytes > 0 && len(it.RunningConflicts) == 0 {
				picked = append(picked, it)
			}
		} else {
			if m.ws.CheckedIDs.Has(it.Rule.ID) && it.SizeBytes > 0 {
				picked = append(picked, it)
			}
		}
	}
	if len(picked) == 0 {
		m.toast(i18n.T("t_cleaner_toast_nothing_selected"), "", "info")
		return
	}
	plan := buildRegularCleanPlan(picked, m.ws.cfg.DeleteMode, m.ws.cfg.ExcludePaths)
	m.ws.PreviewModal = previewModalState{
		Open:    true,
		Items:   plan.Items,
		Preview: plan.Preview,
		Plan:    plan,
	}
	m.bumpModal()
}

func (m *Module) ConfirmAndRunCleanAsync() {
	pm := &m.ws.PreviewModal
	plan := pm.Plan
	if len(plan.Items) == 0 && len(pm.Items) > 0 {
		plan = buildRegularCleanPlan(pm.Items, pm.Preview.DeleteMode, m.ws.cfg.ExcludePaths)
	}
	if m.ws.Cleaning || m.ws.HeavyBusy || len(plan.Items) == 0 {
		return
	}
	if m.host != nil && m.host.IsDemo() {
		pm.Open = false
		m.ws.ResultModal = resultModalState{
			Open: true,
			Result: junkcleaner.CleanResult{
				FreedBytes:   plan.Preview.EstimatedBytes,
				CleanedItems: len(plan.Items),
				DeletedFiles: 1420,
				FinishedAt:   time.Now(),
			},
		}
		m.bumpModal()
		return
	}

	items := append([]junkcleaner.ScannedItem(nil), plan.Items...)
	mode := plan.DeleteMode
	excludes := append([]string(nil), plan.ExcludePaths...)
	protDrivers := m.readProtectedDriverKeys()
	drvBackupRoot := m.driverBackupRoot()
	eng := m.ws.engine
	execFn := m.ws.executeCleanFn
	if execFn == nil {
		execFn = eng.ExecuteCleanWithOptions
	}
	hasOldDrv := false
	for _, it := range items {
		if it.Rule.Kind == junkcleaner.KindOldDrivers {
			hasOldDrv = true
			break
		}
	}

	cleanCtx := m.beginClean()
	m.ws.CleanPct = 5
	m.setTaskbarProgress(host.TaskbarProgressNormal, 5)

	uistore.RunLatest(&m.ws.CleanRunner, cleanCtx, m.updateUI, func(ctx context.Context) junkcleaner.CleanResult {
		c, cancel := context.WithTimeout(ctx, 8*time.Minute)
		defer cancel()
		lastTick := time.Now()
		return execFn(c, items, junkcleaner.CleanExecOptions{
			DeleteMode:       mode,
			BackupRoot:       drvBackupRoot,
			ExcludePaths:     excludes,
			ProtectedDrivers: protDrivers,
		}, func(itemID string, idx, total int) {
			if time.Since(lastTick) < 100*time.Millisecond && idx < total {
				return
			}
			lastTick = time.Now()
			pct := int(idx * 100 / max(1, total))
			m.updateUI(func() {
				if !m.ws.Cleaning || m.ws.Cancelling {
					return
				}
				m.ws.CleanStage = itemID
				m.ws.CleanPct = float32(pct)
				m.setTaskbarProgress(host.TaskbarProgressNormal, pct)
				m.headerRev.Bump()
			})
		})
	}, func(res junkcleaner.CleanResult) {
		m.finishClean()
		m.ws.PreviewModal.Open = false
		m.setTaskbarProgress(host.TaskbarProgressNone, 0)
		// 仅将真正永久释放的字节计入 TotalFreedBytes（移入回收站仍占盘，单独展示为 RecycledBytes）
		if res.FreedBytes > 0 {
			m.ws.cfg.TotalFreedBytes += res.FreedBytes
			m.saveModuleConfig()
			m.recordChange("clean", fmt.Sprintf("freed %s (%d files)", formatBytesClean(res.FreedBytes), res.DeletedFiles))
		} else if res.RecycledBytes > 0 {
			m.recordChange("clean", fmt.Sprintf("moved %s to Recycle Bin (%d files)", formatBytesClean(res.RecycledBytes), res.DeletedFiles))
		}
		m.ws.ResultModal = resultModalState{Open: true, Result: res}
		m.ws.AuditRecords = eng.RecentAuditRecords(40)
		m.bumpModal()
		m.bumpAll()
		if hasOldDrv && m.host != nil && m.host.Events() != nil {
			uistore.Publish(m.host.Events(), host.DriverStoreChangedEvent{Source: "junk_cleaner"})
		}
		m.ScanAllAsync()
	})
}

func (m *Module) beginClean() context.Context {
	ctx, cancel := context.WithCancel(m.opCtx())
	m.ws.cleanCancel = cancel
	m.ws.Cleaning = true
	m.ws.Cancelling = false
	m.ws.PreviewModal.Open = false
	m.bumpModal()
	m.bumpProgress()
	return ctx
}

func (m *Module) finishClean() {
	if m.ws.cleanCancel != nil {
		m.ws.cleanCancel()
	}
	m.ws.cleanCancel = nil
	m.ws.Cleaning = false
	m.ws.Cancelling = false
	m.setTaskbarProgress(host.TaskbarProgressNone, 0)
	m.bumpProgress()
}

func (m *Module) CancelActiveClean() {
	if !m.ws.Cleaning || m.ws.Cancelling {
		return
	}
	m.ws.Cancelling = true
	m.bumpProgress()
	if m.ws.cleanCancel != nil {
		m.ws.cleanCancel()
	}
}

// --- 开发者冷项目构建产物扫描与清理 ---

func (m *Module) PickAddArtifactRoot() {
	if m.host == nil || m.host.IsDemo() || m.host.DisableDesktop() {
		return
	}
	parent := m.host.Window()
	title := i18n.T("t_cleaner_btn_add_project_root")
	go func() {
		dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    parent,
			Title:     title,
			Directory: true,
		})
		if err != nil || len(dirs) == 0 {
			return
		}
		dir := filepath.Clean(dirs[0])
		m.updateUI(func() {
			for _, ex := range m.ws.cfg.ArtifactRoots {
				if strings.EqualFold(filepath.Clean(ex), dir) {
					return
				}
			}
			m.ws.cfg.ArtifactRoots = append(m.ws.cfg.ArtifactRoots, dir)
			m.saveModuleConfig()
			m.ScanArtifactsAsync()
		})
	}()
}

func (m *Module) RemoveArtifactRoot(dir string) {
	out := make([]string, 0, len(m.ws.cfg.ArtifactRoots))
	for _, r := range m.ws.cfg.ArtifactRoots {
		if !strings.EqualFold(filepath.Clean(r), filepath.Clean(dir)) {
			out = append(out, r)
		}
	}
	m.ws.cfg.ArtifactRoots = out
	m.saveModuleConfig()
	m.ws.rev.Bump()
	m.listRev.Bump()
}

func (m *Module) ScanArtifactsAsync() {
	if m.host != nil && m.host.IsDemo() {
		m.ws.ArtifactsLoaded = true
		m.listRev.Bump()
		return
	}
	if len(m.ws.cfg.ArtifactRoots) == 0 {
		m.toast(i18n.T("t_cleaner_toast_no_roots"), "", "info")
		return
	}
	m.ws.ScanningArtifacts = true
	m.ws.ArtifactsScanned = 0
	m.listRev.Bump()
	m.bumpProgress()
	roots := append([]string(nil), m.ws.cfg.ArtifactRoots...)

	type artOut struct {
		hits []winclean.ArtifactHit
		err  error
	}
	uistore.RunLatest(&m.ws.ArtifactRunner, m.opCtx(), m.updateUI, func(ctx context.Context) artOut {
		c, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		hits, err := winclean.ScanDevArtifacts(c, winclean.ScanArtifactsOptions{
			Roots:    roots,
			MaxDepth: 8,
			OnProgress: func(scannedDirs, _ int) {
				m.updateUI(func() {
					m.ws.ArtifactsScanned = scannedDirs
					m.listRev.Bump()
				})
			},
		})
		return artOut{hits: hits, err: err}
	}, func(out artOut) {
		m.ws.ScanningArtifacts = false
		m.ws.ArtifactsLoaded = true
		if out.err != nil {
			m.bumpAll()
			m.toast(i18n.T("t_cleaner_toast_scan_failed"), out.err.Error(), "error")
			return
		}
		m.ws.ArtifactHits = out.hits
		m.ws.ArtifactSelection.Clear()
		m.ws.rev.Bump()
		m.bumpAll()
	})
}

func (m *Module) RequestCleanSelectedArtifacts() {
	if m.ws.Cleaning || m.ws.HeavyBusy {
		return
	}
	var picked []winclean.ArtifactHit
	for _, h := range m.ws.ArtifactHits {
		if m.ws.ArtifactSelection.Has(h.ID) {
			picked = append(picked, h)
		}
	}
	if len(picked) == 0 || m.host == nil {
		return
	}
	plan := buildArtifactCleanPlan(picked, m.ws.cfg.DeleteMode)
	m.host.Confirm(plan.confirmSpec(func() {
		m.executeArtifactCleanPlan(plan)
	}))
}

func (m *Module) executeArtifactCleanPlan(plan artifactCleanPlan) {
	if m.host == nil || len(plan.Items) == 0 {
		return
	}
	if m.host.IsDemo() {
		m.ws.ArtifactSelection.Clear()
		m.listRev.Bump()
		m.toast(i18n.T("t_cleaner_toast_clean_done"), formatBytesClean(plan.TotalBytes), "success")
		return
	}
	if m.ws.Cleaning || m.ws.HeavyBusy {
		return
	}
	items := append([]winclean.ArtifactHit(nil), plan.Items...)
	mode := plan.DeleteMode
	eng := m.ws.engine
	cleanFn := m.ws.cleanArtifactsFn
	if cleanFn == nil {
		cleanFn = eng.CleanArtifacts
	}
	cleanCtx := m.beginClean()
	uistore.RunLatest(&m.ws.CleanRunner, cleanCtx, m.updateUI, func(ctx context.Context) junkcleaner.CleanResult {
		c, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		return cleanFn(c, items, mode)
	}, func(res junkcleaner.CleanResult) {
		m.finishClean()
		if res.FreedBytes > 0 {
			m.ws.cfg.TotalFreedBytes += res.FreedBytes
			m.saveModuleConfig()
			m.recordChange("clean_artifacts", fmt.Sprintf("cleaned %d artifact dirs (%s)", res.CleanedItems, formatBytesClean(res.FreedBytes)))
		} else if res.RecycledBytes > 0 {
			m.recordChange("clean_artifacts", fmt.Sprintf("moved %d artifact dirs to Recycle Bin (%s)", res.CleanedItems, formatBytesClean(res.RecycledBytes)))
		}
		m.ws.ResultModal = resultModalState{Open: true, Result: res}
		m.ws.ArtifactSelection.Clear()
		m.bumpModal()
		m.bumpAll()
		m.ScanArtifactsAsync()
	})
}

// --- 重型系统维护：WinSxS / Windows.old / WSL VHDX / 孤立 MSI 隔离 ---

func (m *Module) RequestRunDISMCleanup() {
	if m.host == nil || m.ws.HeavyBusy || m.ws.Cleaning {
		return
	}
	m.host.Confirm(host.ConfirmSpec{
		Title:        i18n.T("t_cleaner_heavy_winsxs_title"),
		Message:      i18n.T("t_cleaner_confirm_winsxs_msg"),
		ConfirmLabel: i18n.T("t_cleaner_btn_run_now"),
		OnConfirm: func() {
			if m.ws.HeavyBusy || m.ws.Cleaning {
				return
			}
			if m.host.IsDemo() {
				m.toast(i18n.T("t_cleaner_toast_heavy_ok"), "", "success")
				return
			}
			m.ws.HeavyBusy = true
			m.ws.HeavyLabel = i18n.T("t_cleaner_heavy_winsxs_title")
			m.bumpAll()
			eng := m.ws.engine
			parentCtx := m.opCtx()
			go func() {
				ctx, cancel := context.WithTimeout(parentCtx, 10*time.Minute)
				defer cancel()
				err := winclean.RunDISMComponentCleanupElevated(ctx, false)
				m.updateUI(func() {
					m.ws.HeavyBusy = false
					m.ws.HeavyLabel = ""
					m.bumpAll()
					if err != nil {
						m.toast(i18n.T("t_cleaner_toast_heavy_failed"), err.Error(), "error")
						return
					}
					eng.AppendAudit(junkcleaner.AuditRecord{Timestamp: time.Now(), Action: "dism", Summary: "DISM /StartComponentCleanup completed"})
					m.toast(i18n.T("t_cleaner_toast_heavy_ok"), "", "success")
					m.ScanAllAsync()
				})
			}()
		},
	})
}

func (m *Module) RequestPurgeWindowsOld() {
	if m.host == nil || m.ws.HeavyBusy || m.ws.Cleaning {
		return
	}
	m.host.Confirm(host.ConfirmSpec{
		Title:        i18n.T("t_cleaner_heavy_winold_title"),
		Message:      i18n.T("t_cleaner_confirm_winold_msg"),
		ConfirmLabel: i18n.T("t_cleaner_btn_run_now"),
		Danger:       true,
		OnConfirm: func() {
			if m.ws.HeavyBusy || m.ws.Cleaning {
				return
			}
			if m.host.IsDemo() {
				m.toast(i18n.T("t_cleaner_toast_heavy_ok"), "", "success")
				return
			}
			m.ws.HeavyBusy = true
			m.ws.HeavyLabel = i18n.T("t_cleaner_heavy_winold_title")
			m.bumpAll()
			eng := m.ws.engine
			parentCtx := m.opCtx()
			go func() {
				ctx, cancel := context.WithTimeout(parentCtx, 10*time.Minute)
				defer cancel()
				freed, err := winclean.PurgeVolumeCacheElevated(ctx, "Previous Installations", `C:\`)
				m.updateUI(func() {
					m.ws.HeavyBusy = false
					m.ws.HeavyLabel = ""
					m.bumpAll()
					if err != nil {
						m.toast(i18n.T("t_cleaner_toast_heavy_failed"), err.Error(), "error")
						return
					}
					if freed > 0 {
						m.ws.cfg.TotalFreedBytes += freed
						m.saveModuleConfig()
					}
					eng.AppendAudit(junkcleaner.AuditRecord{Timestamp: time.Now(), Action: "windows_old", FreedBytes: freed, Summary: "VolumeCaches Previous Installations cleaned"})
					m.toast(i18n.T("t_cleaner_toast_heavy_ok"), formatBytesClean(freed), "success")
					m.ScanAllAsync()
				})
			}()
		},
	})
}

func (m *Module) ScanMSIOrphansAsync() {
	if m.host != nil && m.host.IsDemo() {
		m.ws.MSILoaded = true
		return
	}
	if m.ws.ScanningMSI {
		return
	}
	m.ws.ScanningMSI = true
	m.bumpAll()
	qDir := m.quarantineDir()
	parentCtx := m.opCtx()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 60*time.Second)
		defer cancel()
		rep := winclean.ScanMSIOrphansElevated(ctx)
		qItems := winclean.ListMSIQuarantineItems(qDir)
		m.updateUI(func() {
			m.ws.ScanningMSI = false
			m.ws.MSILoaded = true
			m.ws.MSIReport = rep
			m.ws.QuarantineItems = qItems
			m.ws.MSISelection.Clear()
			m.bumpAll()
		})
	}()
}

func (m *Module) RequestQuarantineSelectedMSI() {
	var paths []string
	var bytes int64
	for _, it := range m.ws.MSIReport.Items {
		if m.ws.MSISelection.Has(it.Path) {
			paths = append(paths, it.Path)
			bytes += it.SizeBytes
		}
	}
	if len(paths) == 0 || m.host == nil {
		return
	}
	m.host.Confirm(host.ConfirmSpec{
		Title:        i18n.T("t_cleaner_msi_quarantine_title"),
		Message:      i18n.Tf("t_cleaner_msi_quarantine_msg", i18n.Args{"count": len(paths), "size": formatBytesClean(bytes)}),
		ConfirmLabel: i18n.T("t_cleaner_btn_move_quarantine"),
		OnConfirm: func() {
			if m.ws.HeavyBusy || m.ws.Cleaning {
				return
			}
			if m.host.IsDemo() {
				return
			}
			qDir := m.quarantineDir()
			eng := m.ws.engine
			m.ws.HeavyBusy = true
			m.ws.HeavyLabel = i18n.T("t_cleaner_msi_quarantine_title")
			m.bumpAll()
			parentCtx := m.opCtx()
			go func() {
				ctx, cancel := context.WithTimeout(parentCtx, 2*time.Minute)
				defer cancel()
				moved, err := winclean.QuarantineMSIOrphansElevated(ctx, paths, qDir)
				m.updateUI(func() {
					m.ws.HeavyBusy = false
					m.ws.HeavyLabel = ""
					m.bumpAll()
					if err != nil {
						m.toast(i18n.T("t_cleaner_toast_heavy_failed"), err.Error(), "error")
						return
					}
					eng.AppendAudit(junkcleaner.AuditRecord{Timestamp: time.Now(), Action: "msi_quarantine", ItemCount: len(moved), Summary: fmt.Sprintf("quarantined %d orphan MSI/MSP files", len(moved))})
					m.toast(i18n.T("t_cleaner_toast_msi_quarantined"), i18n.Tf("t_cleaner_toast_msi_quarantined_desc", i18n.Args{"count": len(moved)}), "success")
					m.ScanMSIOrphansAsync()
				})
			}()
		},
	})
}

func (m *Module) RequestRestoreMSIQuarantine(item winclean.MSIQuarantineItem) {
	if m.ws.HeavyBusy || m.ws.Cleaning {
		return
	}
	if m.host == nil || m.host.IsDemo() {
		return
	}
	m.ws.HeavyBusy = true
	m.ws.HeavyLabel = i18n.T("t_cleaner_btn_restore_msi")
	m.bumpAll()
	qDir := m.quarantineDir()
	parentCtx := m.opCtx()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 60*time.Second)
		defer cancel()
		err := winclean.RestoreMSIQuarantineElevated(ctx, qDir, item)
		m.updateUI(func() {
			m.ws.HeavyBusy = false
			m.ws.HeavyLabel = ""
			m.bumpAll()
			if err != nil {
				m.toast(i18n.T("t_cleaner_toast_heavy_failed"), err.Error(), "error")
				return
			}
			m.toast(i18n.T("t_cleaner_toast_msi_restored"), item.FileName, "success")
			m.refreshLightMeta()
		})
	}()
}

func (m *Module) RequestPurgeMSIQuarantine() {
	if m.host == nil || len(m.ws.QuarantineItems) == 0 {
		return
	}
	items := append([]winclean.MSIQuarantineItem(nil), m.ws.QuarantineItems...)
	var total int64
	for _, it := range items {
		total += it.SizeBytes
	}
	m.host.Confirm(host.ConfirmSpec{
		Title:        i18n.T("t_cleaner_msi_purge_title"),
		Message:      i18n.Tf("t_cleaner_msi_purge_msg", i18n.Args{"count": len(items), "size": formatBytesClean(total)}),
		ConfirmLabel: i18n.T("t_cleaner_btn_purge_quarantine"),
		Danger:       true,
		OnConfirm: func() {
			if m.ws.HeavyBusy || m.ws.Cleaning {
				return
			}
			if m.host.IsDemo() {
				return
			}
			deleted, freed, errs := winclean.PurgeMSIQuarantineItems(m.quarantineDir(), items)
			if freed > 0 {
				m.ws.cfg.TotalFreedBytes += freed
				m.saveModuleConfig()
			}
			if len(errs) > 0 {
				kind := "warning"
				if deleted == 0 {
					kind = "error"
				}
				m.toast(i18n.T("t_cleaner_toast_heavy_failed"), strings.Join(errs, "; "), kind)
			} else {
				m.toast(i18n.T("t_cleaner_toast_clean_done"), formatBytesClean(freed), "success")
			}
			m.refreshLightMeta()
		},
	})
}

func (m *Module) PickWinapp2File() {
	if m.host == nil || m.host.IsDemo() || m.host.DisableDesktop() {
		return
	}
	parent := m.host.Window()
	title := i18n.T("t_cleaner_btn_import_winapp2")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: parent,
			Title:  title,
			Filters: []mygo.FileFilter{
				{Name: "Winapp2 INI", Extensions: []string{"ini"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		path := paths[0]
		_, stats, err := winclean.ParseSafeWinapp2File(path)
		m.updateUI(func() {
			if err != nil {
				m.toast(i18n.T("t_cleaner_toast_winapp2_failed"), err.Error(), "error")
				return
			}
			m.ws.cfg.Winapp2Path = path
			m.ws.Report.Winapp2Stats = stats
			m.saveModuleConfig()
			m.toast(i18n.T("t_cleaner_toast_winapp2_ok"),
				i18n.Tf("t_cleaner_toast_winapp2_ok_desc", i18n.Args{"accepted": stats.Accepted, "total": stats.TotalParsed}),
				"success")
			m.ScanAllAsync()
		})
	}()
}

func (m *Module) ClearWinapp2File() {
	m.ws.cfg.Winapp2Path = ""
	m.ws.Report.Winapp2Stats = winclean.Winapp2ImportStats{}
	m.saveModuleConfig()
	m.listRev.Bump()
	if m.ws.Scanned {
		m.ScanAllAsync()
	}
}

func (m *Module) LaunchWSLSparseCompact(distro string) {
	if m.host == nil || strings.TrimSpace(distro) == "" {
		return
	}
	cmd := fmt.Sprintf("wsl --manage %s --set-sparse true", distro)
	_ = m.host.Terminal().Open(host.TerminalLaunchRequest{
		Title:   "WSL Sparse Compact (" + distro + ")",
		Command: cmd,
	})
}

func (m *Module) filteredRegularItems() []junkcleaner.ScannedItem {
	q := ""
	if m.host != nil {
		q = strings.ToLower(strings.TrimSpace(m.host.Query()))
	}
	key := regularFilterKey{
		rev:   m.ws.rev.Value(),
		cat:   m.ws.CatFilter,
		tier:  m.ws.TierFilter,
		query: q,
	}
	return m.ws.regularMemo.Get(key, func() []junkcleaner.ScannedItem {
		out := make([]junkcleaner.ScannedItem, 0, len(m.ws.Report.Items))
		for _, it := range m.ws.Report.Items {
			if key.cat != "" && key.cat != "all" && string(it.Rule.Category) != key.cat {
				continue
			}
			if key.tier == "safe" && it.Rule.Tier != winclean.TierSafe {
				continue
			}
			if key.tier == "review" && it.Rule.Tier != winclean.TierReview {
				continue
			}
			if key.query != "" {
				title := ruleDisplayTitle(it.Rule)
				hay := strings.ToLower(title + " " + it.Rule.ID + " " + string(it.Rule.Category))
				if !strings.Contains(hay, key.query) {
					continue
				}
			}
			out = append(out, it)
		}
		return out
	})
}

func (m *Module) filteredArtifacts() []winclean.ArtifactHit {
	q := ""
	if m.host != nil {
		q = strings.ToLower(strings.TrimSpace(m.host.Query()))
	}
	key := artifactFilterKey{
		rev:     m.ws.rev.Value(),
		minDays: m.ws.cfg.ArtifactMinDays,
		eco:     m.ws.ArtifactEcoFilter,
		query:   q,
	}
	return m.ws.artifactMemo.Get(key, func() []winclean.ArtifactHit {
		out := make([]winclean.ArtifactHit, 0, len(m.ws.ArtifactHits))
		for _, h := range m.ws.ArtifactHits {
			if key.minDays > 0 && h.InactiveDays < key.minDays {
				continue
			}
			if key.eco != "" && key.eco != "all" && h.Ecosystem != key.eco {
				continue
			}
			if key.query != "" {
				hay := strings.ToLower(h.ProjectName + " " + h.ArtifactPath + " " + h.Ecosystem)
				if !strings.Contains(hay, key.query) {
					continue
				}
			}
			out = append(out, h)
		}
		return out
	})
}

func (m *Module) selectedRegularBytes() (int, int64) {
	cnt := 0
	var bytes int64
	for _, it := range m.ws.Report.Items {
		if m.ws.CheckedIDs.Has(it.Rule.ID) {
			cnt++
			bytes += it.SizeBytes
		}
	}
	return cnt, bytes
}

func (m *Module) selectedArtifactBytes() (int, int64) {
	cnt := 0
	var bytes int64
	for _, h := range m.ws.ArtifactHits {
		if m.ws.ArtifactSelection.Has(h.ID) {
			cnt++
			bytes += h.SizeBytes
		}
	}
	return cnt, bytes
}

func (m *Module) categoryTotals() map[winclean.CategoryID]int64 {
	totals := map[winclean.CategoryID]int64{}
	for _, it := range m.ws.Report.Items {
		totals[it.Rule.Category] += it.SizeBytes
	}
	return totals
}

func (m *Module) setTaskbarProgress(state, pct int) {
	if port, ok := host.UseService[host.WindowControlPort](m.host); ok && port != nil {
		port.SetTaskbarProgress(state, pct)
	}
}

func (m *Module) updateUI(fn func()) {
	ctx := m.opCtx()
	if ctx.Err() != nil {
		return
	}
	apply := func() {
		if ctx.Err() == nil {
			fn()
		}
	}
	if m.host != nil {
		m.host.UpdateUI(apply)
		return
	}
	apply()
}

func (m *Module) toast(title, desc, kind string) {
	if m.host != nil {
		m.host.Toast(host.ToastSpec{Title: title, Description: desc, Kind: kind})
	}
}

func (m *Module) recordChange(action, summary string) {
	if m.host == nil || m.host.IsDemo() {
		return
	}
	m.host.RecordChange(appcfg.ChangeRecord{
		Category:   "cleaner",
		Action:     action,
		ActionCode: "cleaner_" + action,
		TargetPath: "JunkCleaner",
		Summary:    summary,
	})
}

func (m *Module) modalWidth(cjkW, nonCJKDelta float32) float32 {
	c := ui.Current()
	w := cjkW
	if m.host != nil && !m.host.IsCJK() {
		w += nonCJKDelta
	}
	if winW := c.Size().Get().Width; winW > 0 && winW-32 < w {
		return max(float32(320), winW-32)
	}
	return w
}

func ruleDisplayTitle(r junkcleaner.CleanRule) string {
	if r.TitleKey != "" {
		return i18n.T(r.TitleKey)
	}
	return r.TitleLiteral
}

func formatBytesClean(b int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case b >= gb:
		return fmt.Sprintf("%.2f GB", float64(b)/float64(gb))
	case b >= mb:
		return fmt.Sprintf("%.1f MB", float64(b)/float64(mb))
	case b >= kb:
		return fmt.Sprintf("%.1f KB", float64(b)/float64(kb))
	default:
		return fmt.Sprintf("%d B", b)
	}
}
