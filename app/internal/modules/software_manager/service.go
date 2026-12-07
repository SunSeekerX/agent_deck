package softwaremgr

import (
	"context"
	"time"
)

// Backend 定义软件枚举、卸载执行、残留扫描与清理的平台抽象接口（支持完全隔离测试替身）。
type Backend interface {
	IsElevated() bool
	ScanWin32Registry(ctx context.Context) ([]SoftwareEntry, error)
	ScanAppXPackages(ctx context.Context) ([]SoftwareEntry, error)
	ScanWinGetMatches(ctx context.Context) ([]WinGetMatch, error)
	MeasureDirSize(ctx context.Context, dir string) (bytes int64, exact bool, err error)
	IsEntryStillRegistered(ctx context.Context, entry SoftwareEntry) (bool, error)
	ExecuteUninstall(ctx context.Context, entry SoftwareEntry, plan UninstallPlan) UninstallResult
	ScanLeftovers(ctx context.Context, target SoftwareEntry, remaining []SoftwareEntry) LeftoverScanResult
	CleanLeftovers(ctx context.Context, items []LeftoverItem, snapshotDir string) CleanupResult
	RemoveOrphanKey(ctx context.Context, entry SoftwareEntry, snapshotDir string) (backupPath string, err error)
	OpenInstallLocation(path string) error
	OpenRegistryKey(root, subPath string) error
	OpenExternalURL(rawURL string) error
}

// BatchLeftoverScanner 为支持跨多个软件共享单次文件系统与注册表快照的批量残留扫描可选扩展接口。
type BatchLeftoverScanner interface {
	ScanLeftoversBatch(ctx context.Context, targets []SoftwareEntry, remaining []SoftwareEntry) []LeftoverScanResult
}

// Service 提供软件全生命周期管理的高层纯逻辑服务（零 UI 依赖）。
type Service struct {
	backend     Backend
	snapshotDir string
}

// NewService 使用平台原生后端或自定义测试后端构建软件管理服务。
func NewService(backend Backend, snapshotDir string) *Service {
	if backend == nil {
		backend = NewPlatformBackend()
	}
	return &Service{
		backend:     backend,
		snapshotDir: snapshotDir,
	}
}

// IsElevated 返回当前进程是否已具备管理员权限。
func (s *Service) IsElevated() bool {
	return s.backend.IsElevated()
}

// ScanFast 执行毫秒级零子进程 Win32 卸载注册表扫描，供首屏秒开渲染。
func (s *Service) ScanFast(ctx context.Context) (ScanReport, error) {
	start := time.Now()
	entries, err := s.backend.ScanWin32Registry(ctx)
	if err != nil {
		return ScanReport{}, err
	}
	return ScanReport{
		Entries:   entries,
		Summary:   ComputeSummary(entries),
		IsAdmin:   s.backend.IsElevated(),
		ScannedAt: time.Now(),
		ElapsedMs: time.Since(start).Milliseconds(),
	}, nil
}

// ScanAppX 后台异步拉取 Microsoft Store / MSIX AppX 列表。
func (s *Service) ScanAppX(ctx context.Context) ([]SoftwareEntry, error) {
	return s.backend.ScanAppXPackages(ctx)
}

// ScanWinGet 后台异步获取 WinGet 已安装包映射。
func (s *Service) ScanWinGet(ctx context.Context) ([]WinGetMatch, error) {
	return s.backend.ScanWinGetMatches(ctx)
}

// MeasureDirSize 有界估算软件安装目录真实体积；exact=false 表示触发了文件数或时长上限（仅为下界估算）。
func (s *Service) MeasureDirSize(ctx context.Context, dir string) (int64, bool, error) {
	return s.backend.MeasureDirSize(ctx, dir)
}

// IsStillRegistered 检查软件卸载后其注册表/AppX 记录是否已移除。
func (s *Service) IsStillRegistered(ctx context.Context, entry SoftwareEntry) (bool, error) {
	return s.backend.IsEntryStillRegistered(ctx, entry)
}

// Uninstall 按指定模式构建执行计划并运行卸载。
func (s *Service) Uninstall(ctx context.Context, entry SoftwareEntry, mode UninstallMode) UninstallResult {
	plan := BuildUninstallPlan(entry, mode)
	if !plan.Supported {
		return UninstallResult{
			AppID:   entry.ID,
			AppName: entry.DisplayName,
			Mode:    mode,
			Error:   plan.UnsupportedReason,
		}
	}
	return s.backend.ExecuteUninstall(ctx, entry, plan)
}

// ScanLeftovers 针对指定软件执行文件系统、快捷方式与注册表深度残留扫描。
func (s *Service) ScanLeftovers(ctx context.Context, target SoftwareEntry, remaining []SoftwareEntry) LeftoverScanResult {
	return s.backend.ScanLeftovers(ctx, target, remaining)
}

// ScanLeftoversBatch 针对多个软件批量扫描残留，后端支持时共享单次文件系统与注册表快照以避免重复 I/O。
func (s *Service) ScanLeftoversBatch(ctx context.Context, targets []SoftwareEntry, remaining []SoftwareEntry) []LeftoverScanResult {
	if len(targets) == 0 {
		return nil
	}
	if bs, ok := s.backend.(BatchLeftoverScanner); ok {
		return bs.ScanLeftoversBatch(ctx, targets, remaining)
	}
	results := make([]LeftoverScanResult, 0, len(targets))
	for _, t := range targets {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		results = append(results, s.backend.ScanLeftovers(ctx, t, remaining))
	}
	return results
}

// CleanLeftovers 安全清理用户勾选的残留条目（文件移入回收站、注册表删除前先留档 .reg 快照）。
func (s *Service) CleanLeftovers(ctx context.Context, items []LeftoverItem) CleanupResult {
	return s.backend.CleanLeftovers(ctx, items, s.snapshotDir)
}

// RemoveOrphanKey 备份后强制移除失效孤儿卸载项注册表键。
func (s *Service) RemoveOrphanKey(ctx context.Context, entry SoftwareEntry) (string, error) {
	return s.backend.RemoveOrphanKey(ctx, entry, s.snapshotDir)
}

// OpenInstallLocation 在系统资源管理器中打开软件安装目录。
func (s *Service) OpenInstallLocation(path string) error {
	return s.backend.OpenInstallLocation(path)
}

// OpenRegistryKey 定位并在注册表编辑器中打开目标卸载键。
func (s *Service) OpenRegistryKey(entry SoftwareEntry) error {
	return s.backend.OpenRegistryKey(entry.RegistryRoot, entry.RegistryKeyPath)
}

// OpenWebsite 打开软件官网或帮助链接。
func (s *Service) OpenWebsite(rawURL string) error {
	return s.backend.OpenExternalURL(rawURL)
}
