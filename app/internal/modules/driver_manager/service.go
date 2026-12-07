package drivermgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/drivers/hwids"
	"agent_deck/internal/drivers/windrv"
)

const minBatteryPercentForDriverInstall = 15

// AuditRecord 记录每次驱动删除、备份、恢复、安装或回滚的脱敏 JSONL 审计日志。
type AuditRecord struct {
	Timestamp      time.Time `json:"timestamp"`
	Action         string    `json:"action"` // delete | backup | restore | install | rollback | toggle | remove_ghost
	TargetCount    int       `json:"targetCount"`
	SucceededCount int       `json:"succeededCount"`
	FreedBytes     int64     `json:"freedBytes,omitempty"`
	BackupDir      string    `json:"backupDir,omitempty"`
	RebootRequired bool      `json:"rebootRequired,omitempty"`
	Summary        string    `json:"summary"`
	Error          string    `json:"error,omitempty"`
}

// DeleteOptions 控制 DriverStore 驱动包安全删除流程。
type DeleteOptions struct {
	Uninstall          bool
	BackupBeforeDelete bool
	BackupRoot         string
	CreateRestorePoint bool
	RestorePointDesc   string
	AllowInUse         bool
	ProtectedKeys      map[string]bool
}

// DeleteBatchOutcome 汇总一次带 TOCTOU 复检与删前 SHA-256 备份的批量删除结果。
type DeleteBatchOutcome struct {
	BackupDir      string                `json:"backupDir,omitempty"`
	DriftedSkipped map[string]string     `json:"driftedSkipped,omitempty"`
	BackupSkipped  map[string]string     `json:"backupSkipped,omitempty"`
	Results        []windrv.DeleteResult `json:"results"`
	FreedBytes     int64                 `json:"freedBytes"`
	RebootRequired bool                  `json:"rebootRequired"`
}

// UpdateCheckReport 汇总 WUA 官方通道、Catalog 辅助通道与本机硬件厂商官方支持页。
type UpdateCheckReport struct {
	WUACandidates     []windrv.UpdateCandidate `json:"wuaCandidates"`
	CatalogCandidates []windrv.UpdateCandidate `json:"catalogCandidates"`
	OfficialVendors   []hwids.VendorSupport    `json:"officialVendors"`
	WUAError          string                   `json:"wuaError,omitempty"`
	CatalogError      string                   `json:"catalogError,omitempty"`
	CheckedAt         time.Time                `json:"checkedAt"`
}

// Service 是驱动管理垂直业务域纯逻辑服务（零 UI 依赖，可供 GUI/CLI/单测独立复用）。
type Service struct {
	LogsDir string
	Catalog *windrv.CatalogClient
}

// NewService 创建驱动管理核心逻辑服务。
func NewService(logsDir string) *Service {
	return &Service{
		LogsDir: logsDir,
		Catalog: windrv.NewCatalogClient(),
	}
}

// Scan 执行完整硬件设备 + DriverStore 只读盘点。
func (s *Service) Scan(ctx context.Context, protectedKeys map[string]bool) (windrv.Snapshot, error) {
	return windrv.ScanSnapshot(ctx, protectedKeys)
}

// CollectOfficialVendors 根据本机真实物理设备硬件 ID 聚合去重后的官方厂商支持页清单（零私服）。
func CollectOfficialVendors(devices []windrv.DeviceInfo) []hwids.VendorSupport {
	seen := map[string]bool{}
	var out []hwids.VendorSupport
	for _, d := range devices {
		if d.Virtual || !d.Present {
			continue
		}
		var sup *hwids.VendorSupport
		if d.HWMatch != nil && d.HWMatch.OfficialSupport != nil {
			sup = d.HWMatch.OfficialSupport
		} else {
			sup = hwids.ResolveOfficialSupport("", "", d.Manufacturer+" "+d.Provider)
		}
		if sup == nil || seen[sup.ID] {
			continue
		}
		seen[sup.ID] = true
		out = append(out, *sup)
	}
	order := map[string]int{"gpu": 0, "chipset": 1, "network": 2, "storage": 3, "audio": 4, "oem": 5, "peripheral": 6}
	sort.Slice(out, func(i, j int) bool {
		oi, oj := order[out[i].Category], order[out[j].Category]
		if oi != oj {
			return oi < oj
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// CheckUpdates 执行纯净官方三通道更新检测：
// 1) WUA COM 官方签名驱动；
// 2) 可选按需 Microsoft Update Catalog 深度检索（最多对关键物理设备做 3 级 HWID 查询）；
// 3) 离线 hwids 识别出的官方厂商下载直达页。
func (s *Service) CheckUpdates(ctx context.Context, snap windrv.Snapshot, includeCatalog bool, maxCatalogDevices int) UpdateCheckReport {
	rep := UpdateCheckReport{
		OfficialVendors: CollectOfficialVendors(snap.Devices),
		CheckedAt:       time.Now(),
	}
	wuaItems, werr := windrv.SearchWindowsUpdateDrivers(ctx)
	if werr != nil {
		rep.WUAError = werr.Error()
	} else {
		rep.WUACandidates = wuaItems
	}

	if includeCatalog && ctx.Err() == nil {
		if maxCatalogDevices <= 0 {
			maxCatalogDevices = 8
		}
		client := s.Catalog
		if client == nil {
			client = windrv.NewCatalogClient()
		}
		queried := 0
		for _, dev := range snap.Devices {
			if ctx.Err() != nil || queried >= maxCatalogDevices {
				break
			}
			// 优先检索存在问题码或核心硬件类设备（GPU/网络/声卡/存储）
			if dev.Virtual || !dev.Present {
				continue
			}
			if dev.ProblemCode == 0 && dev.Category != "gpu" && dev.Category != "network" && dev.Category != "audio" && dev.Category != "storage" {
				continue
			}
			if len(windrv.BuildCatalogQueryHWIDs(dev)) == 0 {
				continue
			}
			queried++
			cands, cerr := client.SearchDeviceUpdates(ctx, dev)
			if cerr != nil {
				if rep.CatalogError == "" {
					rep.CatalogError = cerr.Error()
				}
				continue
			}
			rep.CatalogCandidates = append(rep.CatalogCandidates, cands...)
		}
	}
	return rep
}

// VerifyCatalogUpdate 下载官方 .cab、验 .cat 签名并校验 INF 精确包含目标设备硬件 ID，晋升为 Verified。
func (s *Service) VerifyCatalogUpdate(ctx context.Context, cand windrv.UpdateCandidate, devHWIDs []string, workDir string) (windrv.UpdateCandidate, error) {
	client := s.Catalog
	if client == nil {
		client = windrv.NewCatalogClient()
	}
	return client.DownloadAndVerifyCatalogDriver(ctx, cand, devHWIDs, workDir)
}

// DeletePackagesSafe 执行带全部安全护栏的 DriverStore 驱动包删除：
// 1) 布局漂移熔断校验；2) 显卡防黑屏检查；3) TOCTOU 二次实时快照复检；
// 4) 删前双向全树 SHA-256 备份（Fail-Closed：备份失败跳过删除）；5) 单次提权 pnputil 删除 + 审计日志。
func (s *Service) DeletePackagesSafe(ctx context.Context, targets []windrv.DriverPackage, opts DeleteOptions) (DeleteBatchOutcome, error) {
	var outcome DeleteBatchOutcome
	if len(targets) == 0 {
		return outcome, errors.New("no driver packages selected")
	}

	// 1. 实时二次快照校验（既查 LayoutVerified 熔断，又带用户锁定 ProtectedKeys 做 TOCTOU 防 oemNN 复用）
	freshSnap, err := windrv.ScanSnapshot(ctx, opts.ProtectedKeys)
	if err != nil {
		return outcome, fmt.Errorf("re-verify DriverStore before delete: %w", err)
	}
	if !freshSnap.LayoutVerified {
		return outcome, fmt.Errorf("aborted: drvstore layout verification failed (%s)", freshSnap.LayoutError)
	}

	safeTargets, drifted := windrv.VerifyTOCTOU(targets, freshSnap.Packages, opts.AllowInUse)
	outcome.DriftedSkipped = drifted
	if len(safeTargets) == 0 {
		return outcome, errors.New("all selected driver packages drifted or became protected during re-verification")
	}

	// 2. 显卡在用驱动强删前校验 BasicDisplay / BasicRender 未被禁用（防黑屏）
	if opts.AllowInUse || opts.Uninstall {
		for _, p := range safeTargets {
			if p.InUse && strings.EqualFold(p.Class, "Display") {
				fb := windrv.CheckDisplayFallbackSafe()
				if !fb.Safe {
					return outcome, fmt.Errorf("blocked unsafe display driver uninstall: %s", fb.Reason)
				}
				break
			}
		}
	}

	// 3. 删前强制双向全树 SHA-256 备份（严格 Fail-Closed：任何备份或清单落盘错误均中止全部删除）
	readyToDelete := safeTargets
	if opts.BackupBeforeDelete {
		manifest, pkgErrs, berr := windrv.ExportPackages(ctx, safeTargets, opts.BackupRoot)
		outcome.BackupDir = manifest.Dir
		if len(pkgErrs) > 0 {
			outcome.BackupSkipped = make(map[string]string, len(pkgErrs))
			for k, e := range pkgErrs {
				outcome.BackupSkipped[k] = e.Error()
			}
		}
		if berr != nil {
			return outcome, fmt.Errorf("pre-delete backup failed (fail-closed, nothing deleted): %w", berr)
		}
		backedSet := make(map[string]bool, len(manifest.Packages))
		for _, bp := range manifest.Packages {
			backedSet[strings.ToLower(bp.Published)] = true
		}
		filtered := make([]windrv.DriverPackage, 0, len(manifest.Packages))
		for _, p := range safeTargets {
			if backedSet[strings.ToLower(p.PublishedName)] {
				filtered = append(filtered, p)
			}
		}
		readyToDelete = filtered
	}
	if len(readyToDelete) == 0 {
		return outcome, errors.New("no packages passed pre-delete backup verification")
	}

	pubNames := make([]string, 0, len(readyToDelete))
	sizeByPub := make(map[string]int64, len(readyToDelete))
	origByPub := make(map[string]string, len(readyToDelete))
	for _, p := range readyToDelete {
		pubNames = append(pubNames, p.PublishedName)
		sizeByPub[strings.ToLower(p.PublishedName)] = p.SizeBytes
		origByPub[strings.ToLower(p.PublishedName)] = p.OriginalName
	}

	desc := strings.TrimSpace(opts.RestorePointDesc)
	if desc == "" {
		desc = "AgentDeck Driver Cleanup Checkpoint"
	}
	results, reboot, execErr := windrv.DeletePackagesElevated(ctx, pubNames, opts.Uninstall, opts.CreateRestorePoint, desc)
	outcome.RebootRequired = reboot
	succeeded := 0
	for i := range results {
		low := strings.ToLower(results[i].PublishedName)
		if results[i].OriginalName == "" {
			results[i].OriginalName = origByPub[low]
		}
		if results[i].OK {
			succeeded++
			results[i].FreedBytes = sizeByPub[low]
			outcome.FreedBytes += sizeByPub[low]
		}
	}
	outcome.Results = results

	s.appendAudit(AuditRecord{
		Timestamp:      time.Now(),
		Action:         "delete",
		TargetCount:    len(pubNames),
		SucceededCount: succeeded,
		FreedBytes:     outcome.FreedBytes,
		BackupDir:      outcome.BackupDir,
		RebootRequired: outcome.RebootRequired,
		Summary:        fmt.Sprintf("deleted %d/%d driver packages", succeeded, len(pubNames)),
		Error:          errString(execErr),
	})
	return outcome, execErr
}

// CheckBatterySafeForInstall 校验笔记本电池余量（未接电源且电量 <= 15% 时阻止重型驱动安装/恢复）。
func CheckBatterySafeForInstall(ps windrv.PowerStatus) (blocked bool, warning bool) {
	if ps.OnAC || !ps.HasBattery || ps.BatteryPercent < 0 {
		return false, false
	}
	if ps.BatteryPercent <= minBatteryPercentForDriverInstall {
		return true, true
	}
	return false, true
}

// BackupPackages 导出选定驱动包并校验双向 SHA-256。
func (s *Service) BackupPackages(ctx context.Context, pkgs []windrv.DriverPackage, backupRoot string) (windrv.BackupManifest, map[string]error, error) {
	m, pkgErrs, err := windrv.ExportPackages(ctx, pkgs, backupRoot)
	s.appendAudit(AuditRecord{
		Timestamp:      time.Now(),
		Action:         "backup",
		TargetCount:    len(pkgs),
		SucceededCount: len(m.Packages),
		BackupDir:      m.Dir,
		Summary:        fmt.Sprintf("backed up %d/%d driver packages", len(m.Packages), len(pkgs)),
		Error:          errString(err),
	})
	return m, pkgErrs, err
}

// RestoreFromManifest 对清单执行全树 SHA-256 验真后逐包调用 pnputil 恢复安装（损坏包自动跳过）。
func (s *Service) RestoreFromManifest(ctx context.Context, manifest windrv.BackupManifest, selectedPublished map[string]bool, createRestore bool) ([]windrv.DeleteResult, map[string]string, bool, error) {
	if blocked, _ := CheckBatterySafeForInstall(windrv.QueryPowerStatus()); blocked {
		return nil, nil, false, errors.New("battery level is at or below 15% on battery power; connect AC adapter before restoring drivers")
	}
	verifyErrs := windrv.VerifyBackupManifest(ctx, manifest)
	skipped := map[string]string{}
	var infPaths []string
	for _, pkg := range manifest.Packages {
		if len(selectedPublished) > 0 && !selectedPublished[strings.ToLower(pkg.Published)] && !selectedPublished[pkg.Published] {
			continue
		}
		if verr := verifyErrs[pkg.Published]; verr != nil {
			skipped[pkg.Published] = verr.Error()
			continue
		}
		infPath := filepath.Join(manifest.Dir, filepath.FromSlash(pkg.Folder), pkg.Inf)
		infPaths = append(infPaths, infPath)
	}
	if len(infPaths) == 0 {
		return nil, skipped, false, errors.New("no verified driver packages available to restore")
	}
	res, reboot, err := windrv.AddInstallInfsElevated(ctx, infPaths, true, createRestore, "AgentDeck Driver Restore Checkpoint")
	okCnt := 0
	for _, r := range res {
		if r.OK {
			okCnt++
		}
	}
	s.appendAudit(AuditRecord{
		Timestamp:      time.Now(),
		Action:         "restore",
		TargetCount:    len(infPaths),
		SucceededCount: okCnt,
		BackupDir:      manifest.Dir,
		RebootRequired: reboot,
		Summary:        fmt.Sprintf("restored %d/%d driver packages from backup", okCnt, len(infPaths)),
		Error:          errString(err),
	})
	return res, skipped, reboot, err
}

// InstallLocalInfs 安装用户选择的本地 .inf 驱动文件（安装前校验电量）。
func (s *Service) InstallLocalInfs(ctx context.Context, infPaths []string, createRestore bool) ([]windrv.DeleteResult, bool, error) {
	if blocked, _ := CheckBatterySafeForInstall(windrv.QueryPowerStatus()); blocked {
		return nil, false, errors.New("battery level is at or below 15% on battery power; connect AC adapter before installing drivers")
	}
	res, reboot, err := windrv.AddInstallInfsElevated(ctx, infPaths, true, createRestore, "AgentDeck Driver Install Checkpoint")
	okCnt := 0
	for _, r := range res {
		if r.OK {
			okCnt++
		}
	}
	s.appendAudit(AuditRecord{
		Timestamp:      time.Now(),
		Action:         "install",
		TargetCount:    len(infPaths),
		SucceededCount: okCnt,
		RebootRequired: reboot,
		Summary:        fmt.Sprintf("installed %d/%d local .inf driver packages", okCnt, len(infPaths)),
		Error:          errString(err),
	})
	return res, reboot, err
}

// RollbackDevice 将指定设备回滚至上一版本驱动。
func (s *Service) RollbackDevice(ctx context.Context, instanceID string, createRestore bool) (bool, error) {
	reboot, err := windrv.RollbackDeviceElevated(ctx, instanceID, createRestore, "AgentDeck Driver Rollback Checkpoint")
	s.appendAudit(AuditRecord{
		Timestamp:      time.Now(),
		Action:         "rollback",
		TargetCount:    1,
		SucceededCount: boolToInt(err == nil),
		RebootRequired: reboot,
		Summary:        "rollback device " + instanceID,
		Error:          errString(err),
	})
	return reboot, err
}

// ToggleDevice 启用或禁用指定设备。
func (s *Service) ToggleDevice(ctx context.Context, instanceID string, enable bool) (bool, error) {
	reboot, err := windrv.ToggleDeviceElevated(ctx, instanceID, enable)
	s.appendAudit(AuditRecord{
		Timestamp:      time.Now(),
		Action:         "toggle",
		TargetCount:    1,
		SucceededCount: boolToInt(err == nil),
		RebootRequired: reboot,
		Summary:        fmt.Sprintf("set device %s enabled=%v", instanceID, enable),
		Error:          errString(err),
	})
	return reboot, err
}

// RemoveGhostDevice 移除已断开连接的幽灵设备节点。
func (s *Service) RemoveGhostDevice(ctx context.Context, instanceID string) (bool, error) {
	reboot, err := windrv.RemoveGhostDeviceElevated(ctx, instanceID)
	s.appendAudit(AuditRecord{
		Timestamp:      time.Now(),
		Action:         "remove_ghost",
		TargetCount:    1,
		SucceededCount: boolToInt(err == nil),
		RebootRequired: reboot,
		Summary:        "remove ghost device " + instanceID,
		Error:          errString(err),
	})
	return reboot, err
}

// RecentAuditRecords 读取最近的驱动操作审计记录（倒序，最多 limit 条）。
func (s *Service) RecentAuditRecords(limit int) []AuditRecord {
	if strings.TrimSpace(s.LogsDir) == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(s.LogsDir, "driver_ops.jsonl"))
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if limit <= 0 {
		limit = 50
	}
	out := make([]AuditRecord, 0, min(limit, len(lines)))
	for i := len(lines) - 1; i >= 0 && len(out) < limit; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		var rec AuditRecord
		if json.Unmarshal([]byte(line), &rec) == nil {
			out = append(out, rec)
		}
	}
	return out
}

func (s *Service) appendAudit(rec AuditRecord) {
	if strings.TrimSpace(s.LogsDir) == "" {
		return
	}
	_ = os.MkdirAll(s.LogsDir, 0o755)
	b, err := json.Marshal(rec)
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(s.LogsDir, "driver_ops.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write(append(b, '\n'))
	_ = f.Close()
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
