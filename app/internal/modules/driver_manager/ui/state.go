package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/windrv"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/kit/winelev"
	drivermgr "agent_deck/internal/modules/driver_manager"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	driverTabDevices = iota
	driverTabStore
	driverTabUpdates
	driverTabBackups
	driverTabDiagnosis
)

type deviceFilterKey struct {
	rev         uint64
	cat         string
	status      string
	showVirtual bool
	query       string
}

type storeFilterKey struct {
	rev    uint64
	filter string
	sortBy string
	query  string
}

type deleteModalState struct {
	Open               bool
	Running            bool
	Targets            []windrv.DriverPackage
	BackupBeforeDelete bool
	CreateRestorePoint bool
	UninstallDevices   bool
	HasInUse           bool
	InUseCount         int
	TotalBytes         int64
	Error              string
}

type restoreModalState struct {
	Open               bool
	Running            bool
	Manifest           windrv.BackupManifest
	Selected           uistore.SelectionSet
	VerifyErrors       map[string]string
	CreateRestorePoint bool
	Error              string
}

type driverWorkspaceState struct {
	svc *drivermgr.Service
	cfg drivermgr.Config
	Cfg drivermgr.Config // 供同包只读引用
	rev uistore.Revision

	Tab int

	Loaded      bool
	Scanning    bool
	ScanErr     string
	Snapshot    windrv.Snapshot
	PowerStatus windrv.PowerStatus

	// 设备页筛选与虚拟滚动状态
	DeviceCategoryFilter string // all | gpu | network | audio | chipset | storage | usb | display | other
	DeviceStatusFilter   string // all | problem | ghost
	deviceMemo           uistore.Memo[deviceFilterKey, []windrv.DeviceInfo]

	// 仓库页筛选、排序、多选与虚拟滚动状态
	StoreFilter    string // all | old | active | ghost | review | unsigned
	StoreSort      string // size_desc | date_desc | name_asc
	StoreSelection uistore.SelectionSet
	storeMemo      uistore.Memo[storeFilterKey, []windrv.DriverPackage]

	// 更新中心状态
	CheckingUpdates bool
	UpdatesLoaded   bool
	VerifyingCandID string
	Updates         drivermgr.UpdateCheckReport

	// 备份与审计状态
	Backups        []windrv.BackupSummary
	LoadingBackups bool
	AuditRecords   []drivermgr.AuditRecord

	// 右侧详情抽屉
	DetailOpen        bool
	DetailKind        string // "device" | "package"
	DetailDevice      windrv.DeviceInfo
	DetailPackage     windrv.DriverPackage
	DetailPackageFile []string

	// 执行态与浮层弹窗
	ActionBusy     bool
	ActionLabel    string
	RebootRequired bool
	DeleteModal    deleteModalState
	RestoreModal   restoreModalState

	ScanRunner   uistore.LatestRunner
	UpdateRunner uistore.LatestRunner
	ActionRunner uistore.LatestRunner

	rootCtx    context.Context
	rootCancel context.CancelFunc
}

func (m *Module) initState(logsDir string) {
	if m.ws.rootCancel != nil {
		m.ws.rootCancel()
	}
	rCtx, rCancel := context.WithCancel(context.Background())
	m.ws = driverWorkspaceState{
		svc:                  drivermgr.NewService(logsDir),
		Cfg:                  drivermgr.DefaultConfig(),
		DeviceCategoryFilter: "all",
		DeviceStatusFilter:   "all",
		StoreFilter:          "all",
		StoreSort:            "size_desc",
		PowerStatus:          windrv.PowerStatus{OnAC: true, BatteryPercent: -1},
		rootCtx:              rCtx,
		rootCancel:           rCancel,
	}
	m.ws.cfg = m.ws.Cfg
}

func (m *Module) opCtx() context.Context {
	if m.ws.rootCtx != nil {
		return m.ws.rootCtx
	}
	return context.Background()
}

func (m *Module) cancelAllOps() {
	m.ws.ScanRunner.Cancel()
	m.ws.UpdateRunner.Cancel()
	m.ws.ActionRunner.Cancel()
	if m.ws.rootCancel != nil {
		m.ws.rootCancel()
	}
	m.ws.ActionBusy = false
	m.ws.ActionLabel = ""
	m.ws.DeleteModal.Running = false
	m.ws.RestoreModal.Running = false
}

func (m *Module) loadModuleConfig() {
	if m.host == nil {
		return
	}
	cfg := m.host.Config()
	sec := drivermgr.LoadConfig(&cfg)
	m.ws.Cfg = sec
	m.ws.cfg = sec
}

func (m *Module) saveModuleConfig() {
	if m.host == nil || m.host.IsDemo() {
		return
	}
	sec := m.ws.Cfg
	m.host.UpdateConfig(func(cfg *appcfg.Config) {
		_ = drivermgr.SaveConfig(cfg, sec)
	})
	m.host.SaveConfigAsync()
}

func (m *Module) backupRoot() string {
	dataDir := ""
	if m.host != nil {
		dataDir = m.host.DataDir()
	}
	return drivermgr.EffectiveBackupRoot(m.ws.Cfg, dataDir)
}

func (m *Module) ensureScanned() {
	if m.ws.Loaded || m.ws.Scanning {
		return
	}
	if m.host != nil && m.host.IsDemo() {
		m.LoadDemoData()
		return
	}
	m.ScanAsync(false)
}

func (m *Module) ScanAsync(force bool) {
	if m.host != nil && m.host.IsDemo() {
		m.LoadDemoData()
		return
	}
	if m.ws.Scanning && !force {
		return
	}
	m.ws.Scanning = true
	m.ws.ScanErr = ""
	m.bumpBusy()
	prot := m.ws.Cfg.ProtectedKeySet()
	bRoot := m.backupRoot()
	svc := m.ws.svc

	type scanOut struct {
		snap windrv.Snapshot
		err  error
	}
	uistore.RunLatest(&m.ws.ScanRunner, m.opCtx(), m.updateUI, func(ctx context.Context) scanOut {
		c, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		snap, err := svc.Scan(c, prot)
		return scanOut{snap: snap, err: err}
	}, func(out scanOut) {
		m.ws.Scanning = false
		if out.err != nil {
			m.ws.ScanErr = out.err.Error()
			m.bumpAll()
			return
		}
		m.ws.Loaded = true
		m.ws.Snapshot = out.snap
		m.ws.PowerStatus = windrv.QueryPowerStatus()
		m.ws.Updates.OfficialVendors = drivermgr.CollectOfficialVendors(out.snap.Devices)
		m.ws.AuditRecords = svc.RecentAuditRecords(40)
		if backups, berr := windrv.ListBackups(bRoot); berr == nil {
			m.ws.Backups = backups
		}
		m.ws.StoreSelection.Clear()
		m.ws.rev.Bump()
		m.bumpAll()
	})
}

func (m *Module) refreshBackupsAsync() {
	if m.host != nil && m.host.IsDemo() {
		return
	}
	bRoot := m.backupRoot()
	m.ws.LoadingBackups = true
	m.listRev.Bump()
	go func() {
		list, _ := windrv.ListBackups(bRoot)
		m.updateUI(func() {
			m.ws.LoadingBackups = false
			m.ws.Backups = list
			m.tabRev.Bump()
			m.listRev.Bump()
		})
	}()
}

func (m *Module) CheckUpdatesAsync(includeCatalog bool) {
	if m.host != nil && m.host.IsDemo() {
		m.ws.UpdatesLoaded = true
		m.listRev.Bump()
		return
	}
	if m.ws.CheckingUpdates {
		return
	}
	m.ws.CheckingUpdates = true
	m.bumpBusy()
	snap := m.ws.Snapshot
	svc := m.ws.svc

	uistore.RunLatest(&m.ws.UpdateRunner, m.opCtx(), m.updateUI, func(ctx context.Context) drivermgr.UpdateCheckReport {
		c, cancel := context.WithTimeout(ctx, 75*time.Second)
		defer cancel()
		return svc.CheckUpdates(c, snap, includeCatalog, 8)
	}, func(rep drivermgr.UpdateCheckReport) {
		m.ws.CheckingUpdates = false
		m.ws.UpdatesLoaded = true
		m.ws.Updates = rep
		m.bumpAll()
		total := len(rep.WUACandidates) + len(rep.CatalogCandidates)
		m.toast(i18n.T("t_driver_toast_updates_done"), i18n.Tf("t_driver_toast_updates_desc", i18n.Args{"count": total}), "info")
	})
}

func (m *Module) VerifyAndPrepareCatalogCandidateAsync(cand windrv.UpdateCandidate) {
	if m.ws.VerifyingCandID != "" || m.host == nil || m.host.IsDemo() {
		return
	}
	var hwids []string
	for _, d := range m.ws.Snapshot.Devices {
		if strings.EqualFold(d.InstanceID, cand.DeviceInstanceID) {
			hwids = d.HardwareIDs
			break
		}
	}
	if len(hwids) == 0 && cand.MatchedHWID != "" {
		hwids = []string{cand.MatchedHWID}
	}
	m.ws.VerifyingCandID = cand.ID
	m.listRev.Bump()
	workDir := filepath.Join(appcfg.TempSubDir("driver_catalog"), strings.TrimPrefix(cand.CatalogGUID, "{"))
	svc := m.ws.svc
	parentCtx := m.opCtx()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 90*time.Second)
		defer cancel()
		verified, err := svc.VerifyCatalogUpdate(ctx, cand, hwids, workDir)
		m.updateUI(func() {
			m.ws.VerifyingCandID = ""
			if err != nil {
				m.listRev.Bump()
				m.toast(i18n.T("t_driver_toast_verify_failed"), err.Error(), "error")
				return
			}
			for i := range m.ws.Updates.CatalogCandidates {
				if m.ws.Updates.CatalogCandidates[i].ID == cand.ID {
					m.ws.Updates.CatalogCandidates[i] = verified
					break
				}
			}
			m.listRev.Bump()
			m.toast(i18n.T("t_driver_toast_verify_ok"), verified.VerifiedSigner, "success")
		})
	}()
}

func (m *Module) InstallVerifiedCatalogCandidate(cand windrv.UpdateCandidate) {
	if cand.TrustLevel != "verified" || strings.TrimSpace(cand.ExtractedInfPath) == "" {
		return
	}
	m.runInstallLocalInfs([]string{cand.ExtractedInfPath})
}

func (m *Module) PickAndInstallLocalInf() {
	if m.host == nil || m.host.IsDemo() || m.host.DisableDesktop() {
		return
	}
	parent := m.host.Window()
	title := i18n.T("t_driver_btn_install_inf")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: parent,
			Title:  title,
			Filters: []mygo.FileFilter{
				{Name: "Driver INF", Extensions: []string{"inf"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		m.updateUI(func() {
			m.runInstallLocalInfs(paths)
		})
	}()
}

func (m *Module) runInstallLocalInfs(paths []string) {
	if m.mutationBusy() {
		return
	}
	if len(paths) == 0 || m.ws.ActionBusy {
		return
	}
	ps := windrv.QueryPowerStatus()
	if blocked, _ := drivermgr.CheckBatterySafeForInstall(ps); blocked {
		m.toast(i18n.T("t_driver_battery_blocked_title"), i18n.Tf("t_driver_battery_blocked_desc", i18n.Args{"pct": ps.BatteryPercent}), "error")
		return
	}
	m.ws.ActionBusy = true
	m.ws.ActionLabel = i18n.T("t_driver_busy_installing")
	m.bumpBusy()
	svc := m.ws.svc
	createRP := m.ws.Cfg.CreateRestorePoint
	parentCtx := m.opCtx()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 5*time.Minute)
		defer cancel()
		results, reboot, err := svc.InstallLocalInfs(ctx, paths, createRP)
		m.updateUI(func() {
			m.ws.ActionBusy = false
			m.ws.ActionLabel = ""
			if reboot {
				m.ws.RebootRequired = true
			}
			m.bumpBusy()
			okCnt, failCnt, firstErr := summarizeDriverResults(results, err)
			if okCnt == 0 {
				m.toast(i18n.T("t_driver_toast_install_failed"), firstErr, "error")
				return
			}
			m.recordChange("install", fmt.Sprintf("installed %d/%d driver inf packages", okCnt, okCnt+failCnt))
			if failCnt > 0 {
				m.toast(i18n.T("t_driver_toast_partial_warn"),
					i18n.Tf("t_driver_toast_partial_desc", i18n.Args{"ok": okCnt, "fail": failCnt, "err": firstErr}), "warning")
			} else {
				m.toast(i18n.T("t_driver_toast_install_ok"), i18n.Tf("t_driver_toast_install_ok_desc", i18n.Args{"count": okCnt}), "success")
			}
			m.publishDriverStoreChanged()
			m.ScanAsync(true)
		})
	}()
}

func summarizeDriverResults(results []windrv.DeleteResult, topErr error, skipped ...map[string]string) (okCnt, failCnt int, firstErr string) {
	for _, r := range results {
		if r.OK {
			okCnt++
		} else {
			failCnt++
			if firstErr == "" && strings.TrimSpace(r.Error) != "" {
				firstErr = strings.TrimSpace(r.Error)
			}
		}
	}
	seen := make(map[string]bool)
	for _, result := range results {
		seen[strings.ToLower(result.PublishedName)] = true
	}
	for _, group := range skipped {
		keys := make([]string, 0, len(group))
		for key := range group {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if seen[strings.ToLower(key)] {
				continue
			}
			seen[strings.ToLower(key)] = true
			failCnt++
			if firstErr == "" {
				firstErr = key + ": " + group[key]
			}
		}
	}
	if firstErr == "" && topErr != nil {
		firstErr = topErr.Error()
	}
	return okCnt, failCnt, firstErr
}

func (m *Module) ToggleProtection(pkg windrv.DriverPackage) {
	key := pkg.ProtectionKey
	if key == "" {
		key = windrv.MakeProtectionKey(pkg.PublishedName, pkg.OriginalName, pkg.Version)
	}
	cur := m.ws.Cfg.ProtectedKeySet()
	nowProtected := false
	if cur[key] {
		delete(cur, key)
	} else {
		cur[key] = true
		nowProtected = true
	}
	if nowProtected {
		// 锁定保护后立即移出当前批量删除勾选，防止锁定项仍残留于待删集合
		m.ws.StoreSelection.Set(pkg.PublishedName, false)
	}
	keys := make([]string, 0, len(cur))
	for k := range cur {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	m.ws.Cfg.ProtectedKeys = keys
	m.saveModuleConfig()
	for i := range m.ws.Snapshot.Packages {
		m.ws.Snapshot.Packages[i].Protected = cur[m.ws.Snapshot.Packages[i].ProtectionKey]
	}
	windrv.ClassifyPackages(m.ws.Snapshot.Packages, cur)
	if m.ws.DetailOpen && m.ws.DetailKind == "package" && strings.EqualFold(m.ws.DetailPackage.PublishedName, pkg.PublishedName) {
		m.ws.DetailPackage.Protected = cur[key]
		m.detailRev.Bump()
	}
	m.ws.rev.Bump()
	m.listRev.Bump()
}

func (m *Module) SelectAllSafeOldPackages() {
	m.ws.StoreSelection.Clear()
	for _, p := range m.ws.Snapshot.Packages {
		if p.AutoSelectable && !p.Protected {
			m.ws.StoreSelection.Set(p.PublishedName, true)
		}
	}
	m.ws.rev.Bump()
	m.listRev.Bump()
}

func (m *Module) OpenDeleteModal(targets []windrv.DriverPackage) {
	if m.mutationBusy() {
		return
	}
	if len(targets) == 0 {
		return
	}
	if !m.ws.Snapshot.LayoutVerified && (m.host == nil || !m.host.IsDemo()) {
		m.toast(i18n.T("t_driver_layout_err_title"), m.ws.Snapshot.LayoutError, "error")
		return
	}
	protSet := m.ws.Cfg.ProtectedKeySet()
	filtered := make([]windrv.DriverPackage, 0, len(targets))
	var total int64
	inUseCnt := 0
	for _, p := range targets {
		if p.BootCritical || p.Protected || protSet[strings.ToLower(p.ProtectionKey)] {
			continue
		}
		filtered = append(filtered, p)
		total += p.SizeBytes
		if p.InUse {
			inUseCnt++
		}
	}
	if len(filtered) == 0 {
		return
	}
	// 严格默认 UninstallDevices = false：绝不未经用户显式确认就卸载正在使用的硬件驱动
	m.ws.DeleteModal = deleteModalState{
		Open:               true,
		Targets:            filtered,
		BackupBeforeDelete: m.ws.Cfg.BackupBeforeDelete,
		CreateRestorePoint: m.ws.Cfg.CreateRestorePoint,
		UninstallDevices:   false,
		HasInUse:           inUseCnt > 0,
		InUseCount:         inUseCnt,
		TotalBytes:         total,
	}
	m.modalRev.Bump()
}

func (m *Module) ConfirmDeleteModalAsync() {
	if m.mutationBusy() {
		return
	}
	dm := &m.ws.DeleteModal
	if dm.Running || len(dm.Targets) == 0 {
		return
	}
	// 除非用户显式勾选 UninstallDevices，否则过滤掉全部 InUse 驱动包
	var effective []windrv.DriverPackage
	for _, t := range dm.Targets {
		if t.BootCritical || t.Protected {
			continue
		}
		if t.InUse && !dm.UninstallDevices {
			continue
		}
		effective = append(effective, t)
	}
	if len(effective) == 0 {
		dm.Error = i18n.T("t_driver_del_inuse_requires_opt")
		m.modalRev.Bump()
		return
	}
	if m.host != nil && m.host.IsDemo() {
		removed := make(map[string]bool, len(effective))
		var freedDemo int64
		for _, t := range effective {
			removed[strings.ToLower(t.PublishedName)] = true
			freedDemo += t.SizeBytes
		}
		kept := m.ws.Snapshot.Packages[:0]
		var totalBytes, oldBytes int64
		oldCnt := 0
		for _, p := range m.ws.Snapshot.Packages {
			if removed[strings.ToLower(p.PublishedName)] {
				continue
			}
			kept = append(kept, p)
			totalBytes += p.SizeBytes
			if p.Status == windrv.StatusOldSuperseded || p.Status == windrv.StatusOldDuplicate {
				oldCnt++
				oldBytes += p.SizeBytes
			}
		}
		m.ws.Snapshot.Packages = kept
		m.ws.Snapshot.TotalPackagesBytes = totalBytes
		m.ws.Snapshot.OldPackagesCount = oldCnt
		m.ws.Snapshot.OldPackagesBytes = oldBytes
		m.ws.StoreSelection.Clear()
		m.ws.rev.Bump()
		dm.Open = false
		m.modalRev.Bump()
		m.bumpAll()
		m.toast(i18n.T("t_driver_toast_delete_ok"), i18n.Tf("t_driver_toast_delete_ok_desc", i18n.Args{"count": len(effective), "size": formatBytesGB(freedDemo)}), "success")
		return
	}
	dm.Running = true
	dm.Error = ""
	m.modalRev.Bump()
	uikit.BumpChrome()
	targets := append([]windrv.DriverPackage(nil), effective...)
	opts := drivermgr.DeleteOptions{
		Uninstall:          dm.UninstallDevices,
		BackupBeforeDelete: dm.BackupBeforeDelete,
		BackupRoot:         m.backupRoot(),
		CreateRestorePoint: dm.CreateRestorePoint,
		AllowInUse:         dm.UninstallDevices,
		ProtectedKeys:      m.ws.Cfg.ProtectedKeySet(),
	}
	svc := m.ws.svc
	parentCtx := m.opCtx()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 5*time.Minute)
		defer cancel()
		out, err := svc.DeletePackagesSafe(ctx, targets, opts)
		m.updateUI(func() {
			m.ws.DeleteModal.Running = false
			if out.RebootRequired {
				m.ws.RebootRequired = true
			}
			okCnt, failCnt, firstErr := summarizeDriverResults(out.Results, err, out.DriftedSkipped, out.BackupSkipped)
			if okCnt == 0 {
				if firstErr == "" {
					firstErr = i18n.T("t_driver_toast_action_failed")
				}
				m.ws.DeleteModal.Error = firstErr
				m.modalRev.Bump()
				m.bumpBusy()
				return
			}
			m.ws.DeleteModal.Open = false
			m.modalRev.Bump()
			m.bumpAll()
			m.recordChange("delete", fmt.Sprintf("deleted %d/%d driver packages (%s)", okCnt, okCnt+failCnt, formatBytesGB(out.FreedBytes)))
			if failCnt > 0 {
				m.toast(i18n.T("t_driver_toast_partial_warn"),
					i18n.Tf("t_driver_toast_partial_desc", i18n.Args{"ok": okCnt, "fail": failCnt, "err": firstErr}), "warning")
			} else {
				m.toast(i18n.T("t_driver_toast_delete_ok"), i18n.Tf("t_driver_toast_delete_ok_desc", i18n.Args{"count": okCnt, "size": formatBytesGB(out.FreedBytes)}), "success")
			}
			m.publishDriverStoreChanged()
			m.ScanAsync(true)
		})
	}()
}

func (m *Module) BackupPackagesAsync(pkgs []windrv.DriverPackage) {
	if m.mutationBusy() {
		return
	}
	if len(pkgs) == 0 || m.ws.ActionBusy {
		return
	}
	if m.host != nil && m.host.IsDemo() {
		m.toast(i18n.T("t_driver_toast_backup_ok"), i18n.Tf("t_driver_toast_backup_ok_desc", i18n.Args{"count": len(pkgs)}), "success")
		return
	}
	m.ws.ActionBusy = true
	m.ws.ActionLabel = i18n.T("t_driver_busy_backing_up")
	m.bumpBusy()
	bRoot := m.backupRoot()
	svc := m.ws.svc
	parentCtx := m.opCtx()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 5*time.Minute)
		defer cancel()
		manifest, _, err := svc.BackupPackages(ctx, pkgs, bRoot)
		m.updateUI(func() {
			m.ws.ActionBusy = false
			m.ws.ActionLabel = ""
			m.bumpBusy()
			if err != nil {
				m.toast(i18n.T("t_driver_toast_backup_failed"), err.Error(), "error")
				return
			}
			m.recordChange("backup", fmt.Sprintf("exported %d driver packages to %s", len(manifest.Packages), manifest.Dir))
			m.toast(i18n.T("t_driver_toast_backup_ok"), i18n.Tf("t_driver_toast_backup_ok_desc", i18n.Args{"count": len(manifest.Packages)}), "success")
			m.refreshBackupsAsync()
		})
	}()
}

func (m *Module) OpenRestoreModalForDir(dir string) {
	if m.mutationBusy() {
		return
	}
	if m.host != nil && m.host.IsDemo() {
		m.toast(i18n.T("t_driver_toast_restore_ok"), i18n.Tf("t_driver_toast_restore_ok_desc", i18n.Args{"count": 3}), "success")
		return
	}
	mPath := filepath.Join(dir, "manifest.txt")
	manifest, err := windrv.ParseManifest(mPath)
	if err != nil {
		m.toast(i18n.T("t_driver_toast_restore_failed"), err.Error(), "error")
		return
	}
	m.ws.ActionBusy = true
	m.ws.ActionLabel = i18n.T("t_driver_busy_verifying_backup")
	m.bumpBusy()
	parentCtx := m.opCtx()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 2*time.Minute)
		defer cancel()
		vErrs := windrv.VerifyBackupManifest(ctx, manifest)
		errMap := make(map[string]string, len(vErrs))
		for k, e := range vErrs {
			errMap[k] = e.Error()
		}
		m.updateUI(func() {
			m.ws.ActionBusy = false
			m.ws.ActionLabel = ""
			rm := restoreModalState{
				Open:               true,
				Manifest:           manifest,
				VerifyErrors:       errMap,
				CreateRestorePoint: m.ws.Cfg.CreateRestorePoint,
			}
			for _, p := range manifest.Packages {
				if errMap[p.Published] == "" {
					rm.Selected.Set(p.Published, true)
				}
			}
			m.ws.RestoreModal = rm
			m.modalRev.Bump()
			m.bumpBusy()
		})
	}()
}

func (m *Module) PickBackupFolderForRestore() {
	if m.host == nil || m.host.IsDemo() || m.host.DisableDesktop() {
		return
	}
	parent := m.host.Window()
	title := i18n.T("t_driver_btn_pick_backup")
	go func() {
		dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    parent,
			Title:     title,
			Directory: true,
		})
		if err != nil || len(dirs) == 0 {
			return
		}
		m.updateUI(func() {
			m.OpenRestoreModalForDir(dirs[0])
		})
	}()
}

func (m *Module) ConfirmRestoreModalAsync() {
	if m.mutationBusy() {
		return
	}
	rm := &m.ws.RestoreModal
	if rm.Running || rm.Selected.Count() == 0 {
		return
	}
	ps := windrv.QueryPowerStatus()
	if blocked, _ := drivermgr.CheckBatterySafeForInstall(ps); blocked {
		rm.Error = i18n.Tf("t_driver_battery_blocked_desc", i18n.Args{"pct": ps.BatteryPercent})
		m.modalRev.Bump()
		return
	}
	rm.Running = true
	rm.Error = ""
	m.modalRev.Bump()
	uikit.BumpChrome()
	selMap := map[string]bool{}
	for _, p := range rm.Manifest.Packages {
		if rm.Selected.Has(p.Published) {
			selMap[p.Published] = true
		}
	}
	manifest := rm.Manifest
	createRP := rm.CreateRestorePoint
	svc := m.ws.svc
	parentCtx := m.opCtx()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 6*time.Minute)
		defer cancel()
		results, skipped, reboot, err := svc.RestoreFromManifest(ctx, manifest, selMap, createRP)
		m.updateUI(func() {
			m.ws.RestoreModal.Running = false
			if reboot {
				m.ws.RebootRequired = true
			}
			okCnt, failCnt, firstErr := summarizeDriverResults(results, err, skipped)
			if okCnt == 0 {
				if firstErr == "" {
					firstErr = i18n.T("t_driver_toast_restore_failed")
				}
				m.ws.RestoreModal.Error = firstErr
				m.modalRev.Bump()
				m.bumpBusy()
				return
			}
			m.ws.RestoreModal.Open = false
			m.modalRev.Bump()
			m.bumpAll()
			m.recordChange("restore", fmt.Sprintf("restored %d/%d driver packages", okCnt, okCnt+failCnt))
			if failCnt > 0 {
				m.toast(i18n.T("t_driver_toast_partial_warn"),
					i18n.Tf("t_driver_toast_partial_desc", i18n.Args{"ok": okCnt, "fail": failCnt, "err": firstErr}), "warning")
			} else {
				m.toast(i18n.T("t_driver_toast_restore_ok"), i18n.Tf("t_driver_toast_restore_ok_desc", i18n.Args{"count": okCnt}), "success")
			}
			m.publishDriverStoreChanged()
			m.ScanAsync(true)
		})
	}()
}

func (m *Module) ReenumerateHardwareAsync() {
	if m.mutationBusy() {
		return
	}
	if m.host != nil && m.host.IsDemo() {
		m.toast(i18n.T("t_driver_toast_rescan_hw_ok"), "", "success")
		return
	}
	if m.ws.ActionBusy {
		return
	}
	m.ws.ActionBusy = true
	m.ws.ActionLabel = i18n.T("t_driver_btn_rescan_hw")
	m.bumpBusy()
	parentCtx := m.opCtx()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 60*time.Second)
		defer cancel()
		err := windrv.ReenumerateHardwareElevated(ctx)
		m.updateUI(func() {
			m.ws.ActionBusy = false
			m.ws.ActionLabel = ""
			m.bumpBusy()
			if err != nil {
				m.toast(i18n.T("t_driver_toast_action_failed"), err.Error(), "error")
				return
			}
			m.toast(i18n.T("t_driver_toast_rescan_hw_ok"), "", "success")
			m.ScanAsync(true)
		})
	}()
}

func (m *Module) CreateRestorePointAsync() {
	if m.mutationBusy() {
		return
	}
	if m.ws.ActionBusy || (m.host != nil && m.host.IsDemo()) {
		return
	}
	m.ws.ActionBusy = true
	m.ws.ActionLabel = i18n.T("t_driver_busy_restore_point")
	m.bumpBusy()
	parentCtx := m.opCtx()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 90*time.Second)
		defer cancel()
		err := winelev.CreateSystemRestorePoint(ctx, "AgentDeck Driver Manager Checkpoint")
		m.updateUI(func() {
			m.ws.ActionBusy = false
			m.ws.ActionLabel = ""
			m.bumpBusy()
			if err != nil {
				m.toast(i18n.T("t_driver_toast_rp_failed"), err.Error(), "warning")
				return
			}
			m.toast(i18n.T("t_driver_toast_rp_ok"), "", "success")
		})
	}()
}

func (m *Module) RequestRollbackDevice(dev windrv.DeviceInfo) {
	if m.host == nil {
		return
	}
	m.host.Confirm(host.ConfirmSpec{
		Title:        i18n.T("t_driver_confirm_rollback_title"),
		Message:      i18n.Tf("t_driver_confirm_rollback_msg", i18n.Args{"name": dev.DisplayName()}),
		ConfirmLabel: i18n.T("t_driver_btn_rollback"),
		Danger:       true,
		OnConfirm: func() {
			if m.mutationBusy() {
				return
			}
			if m.host.IsDemo() {
				m.toast(i18n.T("t_driver_toast_rollback_ok"), dev.DisplayName(), "success")
				return
			}
			m.ws.ActionBusy = true
			m.ws.ActionLabel = i18n.T("t_driver_busy_rollback")
			m.bumpBusy()
			svc := m.ws.svc
			createRP := m.ws.Cfg.CreateRestorePoint
			parentCtx := m.opCtx()
			go func() {
				ctx, cancel := context.WithTimeout(parentCtx, 2*time.Minute)
				defer cancel()
				reboot, err := svc.RollbackDevice(ctx, dev.InstanceID, createRP)
				m.updateUI(func() {
					m.ws.ActionBusy = false
					m.ws.ActionLabel = ""
					if reboot {
						m.ws.RebootRequired = true
					}
					m.bumpBusy()
					if err != nil {
						m.toast(i18n.T("t_driver_toast_action_failed"), err.Error(), "error")
						return
					}
					m.toast(i18n.T("t_driver_toast_rollback_ok"), dev.DisplayName(), "success")
					m.ScanAsync(true)
				})
			}()
		},
	})
}

func (m *Module) RequestToggleDevice(dev windrv.DeviceInfo, enable bool) {
	if m.mutationBusy() {
		return
	}
	if m.host == nil || m.host.IsDemo() {
		return
	}
	m.ws.ActionBusy = true
	m.ws.ActionLabel = i18n.T("t_driver_busy_updating_device")
	m.bumpBusy()
	svc := m.ws.svc
	parentCtx := m.opCtx()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 60*time.Second)
		defer cancel()
		reboot, err := svc.ToggleDevice(ctx, dev.InstanceID, enable)
		m.updateUI(func() {
			m.ws.ActionBusy = false
			m.ws.ActionLabel = ""
			if reboot {
				m.ws.RebootRequired = true
			}
			m.bumpBusy()
			if err != nil {
				m.toast(i18n.T("t_driver_toast_action_failed"), err.Error(), "error")
				return
			}
			m.toast(i18n.T("t_driver_toast_device_updated"), dev.DisplayName(), "success")
			m.ScanAsync(true)
		})
	}()
}

func (m *Module) RequestRemoveGhostDevice(dev windrv.DeviceInfo) {
	if m.host == nil || dev.Present {
		return
	}
	m.host.Confirm(host.ConfirmSpec{
		Title:        i18n.T("t_driver_confirm_ghost_title"),
		Message:      i18n.Tf("t_driver_confirm_ghost_msg", i18n.Args{"name": dev.DisplayName()}),
		ConfirmLabel: i18n.T("t_driver_btn_remove_ghost"),
		Danger:       true,
		OnConfirm: func() {
			if m.mutationBusy() {
				return
			}
			if m.host.IsDemo() {
				return
			}
			m.ws.ActionBusy = true
			m.bumpBusy()
			svc := m.ws.svc
			parentCtx := m.opCtx()
			go func() {
				ctx, cancel := context.WithTimeout(parentCtx, 60*time.Second)
				defer cancel()
				_, err := svc.RemoveGhostDevice(ctx, dev.InstanceID)
				m.updateUI(func() {
					m.ws.ActionBusy = false
					m.bumpBusy()
					if err != nil {
						m.toast(i18n.T("t_driver_toast_action_failed"), err.Error(), "error")
						return
					}
					m.toast(i18n.T("t_driver_toast_ghost_removed"), dev.DisplayName(), "success")
					m.ScanAsync(true)
				})
			}()
		},
	})
}

func (m *Module) OpenDeviceDetail(dev windrv.DeviceInfo) {
	m.ws.DetailKind = "device"
	m.ws.DetailDevice = dev
	m.ws.DetailPackageFile = nil
	m.ws.DetailOpen = true
	m.detailRev.Bump()
}

func (m *Module) OpenPackageDetail(pkg windrv.DriverPackage) {
	m.ws.DetailKind = "package"
	m.ws.DetailPackage = pkg
	m.ws.DetailPackageFile = nil
	m.ws.DetailOpen = true
	if m.host != nil && m.host.IsDemo() {
		m.ws.DetailPackageFile = []string{pkg.OriginalName, "x64/" + strings.TrimSuffix(pkg.OriginalName, ".inf") + ".sys", strings.TrimSuffix(pkg.OriginalName, ".inf") + ".cat"}
		m.detailRev.Bump()
		return
	}
	m.detailRev.Bump()
	folder := pkg.StoreFolder
	pub := pkg.PublishedName
	go func() {
		files, _ := windrv.EnumPackageFiles(folder)
		m.updateUI(func() {
			if m.ws.DetailOpen && m.ws.DetailKind == "package" && strings.EqualFold(m.ws.DetailPackage.PublishedName, pub) {
				m.ws.DetailPackageFile = files
				m.detailRev.Bump()
			}
		})
	}()
}

// filteredDevices 使用 uistore.Memo 按版本号 O(1) 零分配缓存设备过滤列表。
func (m *Module) filteredDevices() []windrv.DeviceInfo {
	q := ""
	if m.host != nil {
		q = strings.ToLower(strings.TrimSpace(m.host.Query()))
	}
	key := deviceFilterKey{
		rev:         m.ws.rev.Value(),
		cat:         m.ws.DeviceCategoryFilter,
		status:      m.ws.DeviceStatusFilter,
		showVirtual: m.ws.Cfg.ShowVirtualDevices,
		query:       q,
	}
	return m.ws.deviceMemo.Get(key, func() []windrv.DeviceInfo {
		out := make([]windrv.DeviceInfo, 0, len(m.ws.Snapshot.Devices))
		for _, d := range m.ws.Snapshot.Devices {
			if d.Virtual && !key.showVirtual && key.status != "problem" {
				continue
			}
			if key.cat != "" && key.cat != "all" && d.Category != key.cat {
				continue
			}
			switch key.status {
			case "problem":
				if !d.Present || d.ProblemCode == 0 {
					continue
				}
			case "ghost":
				if d.Present {
					continue
				}
			}
			if key.query != "" {
				hay := strings.ToLower(d.DisplayName() + " " + d.Manufacturer + " " + d.Provider + " " + d.Class + " " + d.DriverInf + " " + d.InstanceID)
				if !strings.Contains(hay, key.query) {
					continue
				}
			}
			out = append(out, d)
		}
		return out
	})
}

// filteredPackages 使用 uistore.Memo 按版本号 O(1) 零分配缓存 DriverStore 包过滤排序结果。
func (m *Module) filteredPackages() []windrv.DriverPackage {
	q := ""
	if m.host != nil {
		q = strings.ToLower(strings.TrimSpace(m.host.Query()))
	}
	key := storeFilterKey{
		rev:    m.ws.rev.Value(),
		filter: m.ws.StoreFilter,
		sortBy: m.ws.StoreSort,
		query:  q,
	}
	return m.ws.storeMemo.Get(key, func() []windrv.DriverPackage {
		out := make([]windrv.DriverPackage, 0, len(m.ws.Snapshot.Packages))
		for _, p := range m.ws.Snapshot.Packages {
			switch key.filter {
			case "old":
				if p.Status != windrv.StatusOldSuperseded && p.Status != windrv.StatusOldDuplicate {
					continue
				}
			case "active":
				if p.Status != windrv.StatusActive {
					continue
				}
			case "ghost":
				if p.Status != windrv.StatusDisconnectedOnly {
					continue
				}
			case "review":
				if p.Status != windrv.StatusReview {
					continue
				}
			case "unsigned":
				if !strings.EqualFold(p.SignerLabel, "Unsigned") {
					continue
				}
			}
			if key.query != "" {
				hay := strings.ToLower(p.PublishedName + " " + p.OriginalName + " " + p.Provider + " " + p.Class + " " + p.Version.String() + " " + p.SignerName)
				if !strings.Contains(hay, key.query) {
					continue
				}
			}
			out = append(out, p)
		}
		switch key.sortBy {
		case "date_desc":
			sort.Slice(out, func(i, j int) bool { return out[i].Date.After(out[j].Date) })
		case "name_asc":
			sort.Slice(out, func(i, j int) bool {
				return strings.ToLower(out[i].OriginalName) < strings.ToLower(out[j].OriginalName)
			})
		default:
			sort.Slice(out, func(i, j int) bool { return out[i].SizeBytes > out[j].SizeBytes })
		}
		return out
	})
}

func (m *Module) selectedPackages() ([]windrv.DriverPackage, int64) {
	if m.ws.StoreSelection.Count() == 0 {
		return nil, 0
	}
	var list []windrv.DriverPackage
	var bytes int64
	for _, p := range m.ws.Snapshot.Packages {
		if m.ws.StoreSelection.Has(p.PublishedName) {
			list = append(list, p)
			bytes += p.SizeBytes
		}
	}
	return list, bytes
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
		Category:   "drivers",
		Action:     action,
		ActionCode: "driver_" + action,
		TargetPath: "DriverStore",
		Summary:    summary,
	})
}

func (m *Module) publishDriverStoreChanged() {
	if m.host != nil && m.host.Events() != nil {
		uistore.Publish(m.host.Events(), host.DriverStoreChangedEvent{Source: "driver_manager"})
	}
}

func (m *Module) openURL(u string) {
	if strings.TrimSpace(u) == "" || (m.host != nil && m.host.DisableDesktop()) {
		return
	}
	_ = drivermgr.OpenExternalURL(u)
}

func (m *Module) openPath(p string) {
	if strings.TrimSpace(p) == "" || (m.host != nil && m.host.DisableDesktop()) {
		return
	}
	_ = drivermgr.OpenLocalPath(p)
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

func formatBytesGB(b int64) string {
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

func (m *Module) mutationBusy() bool {
	return m.ws.ActionBusy || m.ws.DeleteModal.Running || m.ws.RestoreModal.Running
}
