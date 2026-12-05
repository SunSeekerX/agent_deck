package appcfg

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"

	"agent_deck/internal/kit/i18n"
)

// DataMode 描述应用当前运行的数据目录模式
type DataMode string

const (
	DataModeInstalled DataMode = "installed"
	DataModePortable  DataMode = "portable"
	DataModeDev       DataMode = "dev"
	DataModeCustom    DataMode = "custom"
)

// LayoutVersion 标识当前标准化的 v1 数据目录树版本
const LayoutVersion = 1

// PortableFlagName 为绿色便携版标识文件名（置于可执行文件同目录即自动进入便携模式）
const PortableFlagName = "portable.flag"

// DevDataDirName 为开发态下位于仓库根目录的隔离数据目录名（已加入 .gitignore，避开 app/ 防触发 mygo dev 热重载循环）
const DevDataDirName = "dev_data"

// LayoutOptions 控制应用数据目录解析优先级
type LayoutOptions struct {
	DataDir       string
	ConfigPath    string
	ForcePortable bool
	DevMode       bool   // 开发模式（mygo dev / go run / build:debug）：优先收敛至仓库根 dev_data/（git 忽略），找不到仓库根时回退 %APPDATA%\agent_deck_dev
	UseRealData   bool   // 开发模式下显式挂载真实生产目录（--real-data 或 AGENT_DECK_USE_REAL_DATA=1）
	ExeDir        string // 仅测试注入用，留空时自动读取 os.Executable() 所在目录
	WorkDir       string // 仅测试注入用，留空时自动读取 os.Getwd()
}

// DataLayout 描述 AgentDeck v1 规范化数据目录树的全部子路径
type DataLayout struct {
	Root            string
	Mode            DataMode
	MetaFile        string
	ConfigDir       string
	ConfigFile      string
	CoreDir         string
	CoreDBPath      string
	KVDir           string
	AnalyticsDir    string
	AnalyticsDBPath string
	ArchiveDir      string
	SearchDir       string
	ZvecDir         string
	FallbackFTSPath string
	SnapshotsDir    string
	RulesDir        string
	WorkspacesDir   string
	BackupsDir      string
	LogsDir         string
	CacheDir        string
	TempDir         string
	RuntimesDir     string
}

var activeLayoutPtr atomic.Pointer[DataLayout]

// SetActiveLayout 注册当前进程生效的数据目录布局，供全仓 L1/L2/L3 模块统一获取隔离后的 TempDir / RuntimesDir / CacheDir
func SetActiveLayout(layout DataLayout) {
	if strings.TrimSpace(layout.Root) == "" {
		activeLayoutPtr.Store(nil)
		return
	}
	cp := layout
	activeLayoutPtr.Store(&cp)
}

// ActiveLayout 返回当前进程已注册的生效数据目录布局
func ActiveLayout() (DataLayout, bool) {
	p := activeLayoutPtr.Load()
	if p == nil || strings.TrimSpace(p.Root) == "" {
		return DataLayout{}, false
	}
	return *p, true
}

// TempDir 返回当前运行模式对应的隔离临时目录：
// 便携模式 / 开发模式 / 自定义隔离模式严格收敛于 <DataRoot>/tmp；标准安装模式收敛于 %LOCALAPPDATA%\agent_deck\tmp；未初始化或演示模式回退 os.TempDir()。
func TempDir() string {
	if l, ok := ActiveLayout(); ok && strings.TrimSpace(l.TempDir) != "" {
		_ = os.MkdirAll(l.TempDir, 0o755)
		return l.TempDir
	}
	return os.TempDir()
}

// TempSubDir 返回隔离临时目录下的指定子目录（自动创建）
func TempSubDir(elem ...string) string {
	parts := make([]string, 0, len(elem)+1)
	parts = append(parts, TempDir())
	parts = append(parts, elem...)
	dir := filepath.Join(parts...)
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

// CreateTemp 在当前运行模式的隔离临时目录下创建临时文件
func CreateTemp(pattern string) (*TempFile, error) {
	dir := TempDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return nil, err
	}
	return &TempFile{File: f}, nil
}

// MkdirTemp 在当前运行模式的隔离临时目录下创建临时子目录
func MkdirTemp(pattern string) (string, error) {
	dir := TempDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return os.MkdirTemp(dir, pattern)
}

// ManagedRuntimesDir 返回当前运行模式下环境管理托管运行时（Node/Python/Go/Java 等）的隔离根目录：
// 便携模式 / 开发模式 / 自定义模式严格收敛于 <DataRoot>/runtimes；标准安装模式使用 %LOCALAPPDATA%\agent_deck\runtimes。
func ManagedRuntimesDir() string {
	if l, ok := ActiveLayout(); ok && strings.TrimSpace(l.RuntimesDir) != "" {
		return l.RuntimesDir
	}
	return defaultInstalledRuntimesRoot()
}

// ResolveLayout 按优先级解析 v1 数据目录树：
// 1. 显式 --data-dir 或环境变量 AGENT_DECK_HOME（自定义模式）
// 2. 显式 --config 路径（隔离目录模式，全部数据收敛于该配置所在根目录下）
// 3. 便携模式（--portable 或可执行文件同目录存在 portable.flag -> <exeDir>\data，零外泄）
// 4. 开发隔离模式（DevMode 且未开启 --real-data / AGENT_DECK_USE_REAL_DATA=1 -> 仓库根 dev_data/，不在仓库内时回退 %APPDATA%\agent_deck_dev）
// 5. 标准生产安装模式（Windows: %APPDATA%\agent_deck，其他平台: UserConfigDir/agent_deck）
func absCleanPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	cleaned := filepath.Clean(trimmed)
	if !filepath.IsAbs(cleaned) {
		if abs, err := filepath.Abs(cleaned); err == nil && strings.TrimSpace(abs) != "" {
			cleaned = filepath.Clean(abs)
		}
	}
	return cleaned
}

func ResolveLayout(opts LayoutOptions) (DataLayout, error) {
	explicitCfg := absCleanPath(opts.ConfigPath)
	if custom := absCleanPath(opts.DataDir); custom != "" {
		return buildLayout(custom, explicitCfg, DataModeCustom), nil
	}
	if envHome := absCleanPath(os.Getenv("AGENT_DECK_HOME")); envHome != "" {
		return buildLayout(envHome, explicitCfg, DataModeCustom), nil
	}
	if explicitCfg != "" {
		root := filepath.Dir(explicitCfg)
		// 若传入的是 <root>/config/config.toml，自动回退一层作为根数据目录
		if strings.EqualFold(filepath.Base(root), "config") {
			root = filepath.Dir(root)
		}
		return buildLayout(root, explicitCfg, DataModeCustom), nil
	}

	exeDir := strings.TrimSpace(opts.ExeDir)
	if exeDir == "" {
		if exePath, err := os.Executable(); err == nil {
			exeDir = filepath.Dir(exePath)
		}
	}
	if opts.ForcePortable || isPortableDir(exeDir) {
		if exeDir == "" {
			return DataLayout{}, fmt.Errorf("无法定位可执行文件目录以启用便携模式")
		}
		return buildLayout(filepath.Join(exeDir, "data"), "", DataModePortable), nil
	}

	useReal := opts.UseRealData || strings.TrimSpace(os.Getenv("AGENT_DECK_USE_REAL_DATA")) == "1"
	if opts.DevMode && !useReal {
		workDir := strings.TrimSpace(opts.WorkDir)
		if workDir == "" {
			if wd, err := os.Getwd(); err == nil {
				workDir = wd
			}
		}
		if repoRoot := findDevWorkspaceRoot(workDir, exeDir); repoRoot != "" {
			return buildLayout(filepath.Join(repoRoot, DevDataDirName), "", DataModeDev), nil
		}
		base, err := defaultNamedRoot("agent_deck_dev", ".agent_deck_dev")
		if err != nil {
			return DataLayout{}, err
		}
		return buildLayout(base, "", DataModeDev), nil
	}

	base, err := defaultInstalledRoot()
	if err != nil {
		return DataLayout{}, err
	}
	return buildLayout(base, "", DataModeInstalled), nil
}

// DefaultLayout 解析当前进程默认的数据目录布局
func DefaultLayout() (DataLayout, error) {
	return ResolveLayout(LayoutOptions{})
}

func isPortableDir(exeDir string) bool {
	if exeDir == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(exeDir, PortableFlagName))
	return err == nil && !info.IsDir()
}

// findDevWorkspaceRoot 从工作目录与可执行目录向上定位 AgentDeck 仓库根目录（同时包含 package.json 与 app/go.mod），
// 使 mygo dev / go run / build:debug 在仓库内运行时将全部开发数据收敛至仓库根 dev_data/（避开 app/ 防止热重载循环）。
func findDevWorkspaceRoot(workDir, exeDir string) string {
	candidates := []string{absCleanPath(workDir), absCleanPath(exeDir)}
	for _, start := range candidates {
		if start == "" {
			continue
		}
		cur := start
		for depth := 0; depth < 8; depth++ {
			if isAgentDeckRepoRoot(cur) {
				return cur
			}
			parent := filepath.Dir(cur)
			if parent == "" || parent == cur {
				break
			}
			cur = parent
		}
	}
	return ""
}

func isAgentDeckRepoRoot(dir string) bool {
	pkg, err := readProjectMetadataFile(filepath.Join(dir, "package.json"))
	if err != nil || len(pkg) > 1024*1024 {
		return false
	}
	var metadata struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(pkg, &metadata) != nil || metadata.Name != "agent_deck" {
		return false
	}
	mod, err := readProjectMetadataFile(filepath.Join(dir, "app", "go.mod"))
	if err != nil || len(mod) > 1024*1024 {
		return false
	}
	for _, line := range strings.Split(string(mod), "\n") {
		fields := strings.Fields(strings.SplitN(line, "//", 2)[0])
		if len(fields) == 2 && fields[0] == "module" {
			return strings.Trim(fields[1], `"`) == "agent_deck"
		}
	}
	return false
}

func readProjectMetadataFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 1024*1024+1))
}

func defaultInstalledRoot() (string, error) {
	return defaultNamedRoot("agent_deck", ".agent_deck")
}

func defaultInstalledLocalRoot() string {
	if runtime.GOOS == "windows" {
		if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
			return filepath.Join(localAppData, "agent_deck")
		}
		if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
			return filepath.Join(home, "AppData", "Local", "agent_deck")
		}
		return ""
	}
	if cacheDir, err := os.UserCacheDir(); err == nil && strings.TrimSpace(cacheDir) != "" {
		return filepath.Join(cacheDir, "agent_deck")
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".local", "share", "agent_deck")
	}
	return ""
}

func defaultInstalledRuntimesRoot() string {
	if runtime.GOOS == "windows" {
		if base := defaultInstalledLocalRoot(); base != "" {
			return filepath.Join(base, "runtimes")
		}
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".local", "share", "agent_deck", "runtimes")
	}
	return ""
}

func defaultNamedRoot(appDirName, homeFallbackName string) (string, error) {
	if runtime.GOOS == "windows" {
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			return filepath.Join(appData, appDirName), nil
		}
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", fmt.Errorf("无法定位应用数据根目录: %w", err)
		}
		return filepath.Join(home, homeFallbackName), nil
	}
	return filepath.Join(cfgDir, appDirName), nil
}

func buildLayout(root, explicitConfigFile string, mode DataMode) DataLayout {
	cfgDir := filepath.Join(root, "config")
	cfgFile := explicitConfigFile
	if cfgFile == "" {
		cfgFile = filepath.Join(cfgDir, "config.toml")
	}
	coreDir := filepath.Join(root, "core")
	analyticsDir := filepath.Join(root, "analytics")
	searchDir := filepath.Join(root, "search")

	cacheDir := filepath.Join(root, "cache")
	tempDir := filepath.Join(root, "tmp")
	runtimesDir := filepath.Join(root, "runtimes")
	if mode == DataModeInstalled {
		if localBase := defaultInstalledLocalRoot(); localBase != "" {
			cacheDir = filepath.Join(localBase, "cache")
			tempDir = filepath.Join(localBase, "tmp")
		}
		if rt := defaultInstalledRuntimesRoot(); rt != "" {
			runtimesDir = rt
		}
	}

	return DataLayout{
		Root:            root,
		Mode:            mode,
		MetaFile:        filepath.Join(root, "meta.json"),
		ConfigDir:       cfgDir,
		ConfigFile:      cfgFile,
		CoreDir:         coreDir,
		CoreDBPath:      filepath.Join(coreDir, "agent_deck.db"),
		KVDir:           filepath.Join(root, "kv", "pebble"),
		AnalyticsDir:    analyticsDir,
		AnalyticsDBPath: filepath.Join(analyticsDir, "metrics.duckdb"),
		ArchiveDir:      filepath.Join(analyticsDir, "archive"),
		SearchDir:       searchDir,
		ZvecDir:         filepath.Join(searchDir, "zvec"),
		FallbackFTSPath: filepath.Join(searchDir, "fallback_fts.db"),
		SnapshotsDir:    filepath.Join(root, "snapshots"),
		RulesDir:        filepath.Join(root, "rules"),
		WorkspacesDir:   filepath.Join(root, "workspaces"),
		BackupsDir:      filepath.Join(root, "backups"),
		LogsDir:         filepath.Join(root, "logs"),
		CacheDir:        cacheDir,
		TempDir:         tempDir,
		RuntimesDir:     runtimesDir,
	}
}

// EnsureDirs 创建全部 v1 规范数据子目录（不含按需创建的 RuntimesDir）
func (l DataLayout) EnsureDirs() error {
	dirs := []string{
		l.Root,
		l.ConfigDir,
		l.CoreDir,
		l.KVDir,
		l.AnalyticsDir,
		l.ArchiveDir,
		l.SearchDir,
		l.SnapshotsDir,
		l.RulesDir,
		l.WorkspacesDir,
		l.BackupsDir,
		l.LogsDir,
		l.CacheDir,
		l.TempDir,
	}
	for _, d := range dirs {
		if strings.TrimSpace(d) == "" {
			continue
		}
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("初始化数据目录失败 %s: %w", d, err)
		}
	}
	return nil
}

// ModeLabel 返回适合界面展示的本地化模式标签
func (m DataMode) Label() string {
	switch m {
	case DataModePortable:
		return i18n.Lookup("t_common_data_mode_portable", "绿色便携模式")
	case DataModeDev:
		return i18n.Lookup("t_common_data_mode_dev", "开发隔离模式")
	case DataModeCustom:
		return i18n.Lookup("t_common_data_mode_custom", "自定义数据目录")
	default:
		return i18n.Lookup("t_common_data_mode_installed", "标准安装模式")
	}
}
