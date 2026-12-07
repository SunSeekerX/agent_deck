package buildinfo

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"agent_deck/assets"
	"agent_deck/internal/core/config"
	"agent_deck/internal/core/updater"
	"agent_deck/internal/kit/applog"
	"golang.org/x/mod/modfile"
)

// DependencyInfo 描述一项实际编译或声明的 Go 模块依赖
type DependencyInfo struct {
	Path        string
	Version     string
	ReplacedBy  string
	Direct      bool
	Category    string // ui | storage | terminal | network | config | system | other
	Highlight   bool
	DisplayName string
	RoleKey     string
	License     string
	Homepage    string
	DocsURL     string
}

// CoreStackItem 描述「关于」页顶部核心技术栈卡片条目
type CoreStackItem struct {
	ID       string
	Name     string
	Version  string
	Module   string
	Detail   string
	RoleKey  string
	Category string
	Status   string // active | ready | standby | embedded
	License  string
	URL      string
}

// NativeLibInfo 描述随应用分发的外部原生动态库状态
type NativeLibInfo struct {
	ID            string
	Name          string
	DisplayName   string
	Version       string
	RoleKey       string
	Path          string
	SizeBytes     int64
	Present       bool
	RuntimeActive bool
	License       string
	URL           string
}

// EmbeddedFontInfo 描述编译期内嵌的开源字体资源
type EmbeddedFontInfo struct {
	Name        string
	FileName    string
	License     string
	SizeBytes   int64
	CoverageKey string
	URL         string
}

// HostInfo 描述当前宿主操作系统与硬件概览（零子进程采集）
type HostInfo struct {
	OSName           string
	OSBuild          string
	CPUModel         string
	CPUCores         int
	TotalMemoryBytes uint64
	AvailMemoryBytes uint64
	IsAdmin          bool
}

// RuntimeInfo 描述应用当前进程的编译工具链、标志与实时内存/协程状态
type RuntimeInfo struct {
	PID               int
	ExePath           string
	ExeSizeBytes      int64
	ExeSHA256         string
	ExeModTime        time.Time
	MainModule        string
	GoVersion         string
	GoModVersion      string
	GOOS              string
	GOARCH            string
	GOAMD64           string
	Compiler          string
	CCompiler         string
	CGOEnabled        string
	BuildProfile      string // release | debug | dev | demo
	BuildTags         []string
	InspectorStripped bool
	VCSRevision       string
	VCSTime           string
	VCSModified       bool
	HeapAllocBytes    uint64
	SysMemBytes       uint64
	NumGoroutine      int
	StartedAt         time.Time
	Uptime            time.Duration
}

// LoggingSummary 汇总应用日志与崩溃落盘状态，用于关于页展示与诊断 Markdown 导出
type LoggingSummary struct {
	Level              string
	ActiveLogPath      string
	ActiveLogBytes     int64
	ArchiveCount       int
	CrashCount         int
	TotalDiskBytes     int64
	CrashCaptureOn     bool
	LatestCrashFile    string
	LatestCrashSummary string
}

// StorageSummary 汇总五层本地存储引擎的实时摘要，用于关于页展示与诊断导出
type StorageSummary struct {
	CoreEngine     string
	AnalyticsName  string
	KVEngine       string
	SearchName     string
	ZvecActive     bool
	TotalDiskBytes int64
	IndexedDocs    int64
	BackupCount    int
}

// Snapshot 是某一时刻完整、不可变的关于/构建/运行环境快照
type Snapshot struct {
	AppName        string
	AppSlug        string
	AppIdentifier  string
	Copyright      string
	DisplayVersion string
	RawVersion     string
	PEVersion      string
	Channel        string
	BuildTime      string
	BuildCommit    string
	DataMode       appcfg.DataMode
	DataRoot       string
	ConfigPath     string
	LogsDir        string
	DevMode        bool
	DemoMode       bool
	UseRealData    bool
	Locale         string
	TimeZone       string
	ThemePreset    string
	Appearance     string
	UIScale        int
	AgentCount      int
	AgentSpecCount  int
	EnvCount        int
	SessionCount   int

	Runtime       RuntimeInfo
	Host          HostInfo
	Storage       StorageSummary
	Logging       LoggingSummary
	CoreStack     []CoreStackItem
	Dependencies  []DependencyInfo
	DirectCount   int
	IndirectCount int
	ToolModules   []string
	NativeLibs    []NativeLibInfo
	EmbeddedFonts []EmbeddedFontInfo
	CollectedAt   time.Time
}

// CollectOptions 允许调用方（Workbench 或单元测试）注入当前运行态上下文
type CollectOptions struct {
	DevMode      bool
	DemoMode     bool
	UseRealData  bool
	DataMode     appcfg.DataMode
	DataRoot     string
	ConfigPath   string
	LogsDir      string
	Locale       string
	TimeZone     string
	ThemePreset  string
	Appearance   string
	UIScale      int
	AgentCount     int
	AgentSpecCount int
	EnvCount       int
	SessionCount int
	StartedAt    time.Time
	Storage      StorageSummary
	GoModRaw     string // 可选覆盖（主要用于测试）
	ExePath      string // 可选覆盖（主要用于测试）
}

type curatedDepMeta struct {
	DisplayName string
	Category    string
	Highlight   bool
	Rank        int
	RoleKey     string
	License     string
	Homepage    string
}

var curatedDeps = map[string]curatedDepMeta{
	"github.com/egoist/mygo": {
		DisplayName: "MyGo",
		Category:    "ui",
		Highlight:   true,
		Rank:        1,
		RoleKey:     "t_about_dep_role_mygo",
		License:     "MIT",
		Homepage:    "https://github.com/egoist/mygo",
	},
	"turso.tech/database/tursogo": {
		DisplayName: "Turso Rust (tursogo)",
		Category:    "storage",
		Highlight:   true,
		Rank:        2,
		RoleKey:     "t_about_dep_role_turso",
		License:     "MIT",
		Homepage:    "https://github.com/tursodatabase/turso",
	},
	"github.com/duckdb/duckdb-go/v2": {
		DisplayName: "DuckDB Go v2",
		Category:    "storage",
		Highlight:   true,
		Rank:        3,
		RoleKey:     "t_about_dep_role_duckdb",
		License:     "MIT",
		Homepage:    "https://github.com/duckdb/duckdb-go",
	},
	"github.com/cockroachdb/pebble/v2": {
		DisplayName: "CockroachDB Pebble v2",
		Category:    "storage",
		Highlight:   true,
		Rank:        4,
		RoleKey:     "t_about_dep_role_pebble",
		License:     "Apache-2.0 / BSD-3",
		Homepage:    "https://github.com/cockroachdb/pebble",
	},
	"github.com/zvec-ai/zvec-go": {
		DisplayName: "Alibaba Zvec",
		Category:    "storage",
		Highlight:   true,
		Rank:        5,
		RoleKey:     "t_about_dep_role_zvec",
		License:     "Apache-2.0",
		Homepage:    "https://github.com/zvec-ai/zvec-go",
	},
	"github.com/mattn/go-sqlite3": {
		DisplayName: "SQLite FTS5 (go-sqlite3)",
		Category:    "storage",
		Highlight:   true,
		Rank:        6,
		RoleKey:     "t_about_dep_role_sqlite3",
		License:     "MIT",
		Homepage:    "https://github.com/mattn/go-sqlite3",
	},
	"github.com/maypok86/otter/v2": {
		DisplayName: "Otter v2",
		Category:    "storage",
		Highlight:   true,
		Rank:        7,
		RoleKey:     "t_about_dep_role_otter",
		License:     "Apache-2.0",
		Homepage:    "https://github.com/maypok86/otter",
	},
	"github.com/VictoriaMetrics/fastcache": {
		DisplayName: "FastCache",
		Category:    "storage",
		Highlight:   true,
		Rank:        8,
		RoleKey:     "t_about_dep_role_fastcache",
		License:     "MIT",
		Homepage:    "https://github.com/VictoriaMetrics/fastcache",
	},
	"github.com/klauspost/compress": {
		DisplayName: "klauspost/compress (Zstd)",
		Category:    "storage",
		Highlight:   true,
		Rank:        9,
		RoleKey:     "t_about_dep_role_compress",
		License:     "BSD-3",
		Homepage:    "https://github.com/klauspost/compress",
	},
	"github.com/charmbracelet/x/conpty": {
		DisplayName: "Charm ConPTY",
		Category:    "terminal",
		Highlight:   true,
		Rank:        10,
		RoleKey:     "t_about_dep_role_conpty",
		License:     "MIT",
		Homepage:    "https://github.com/charmbracelet/x",
	},
	"github.com/charmbracelet/x/vt": {
		DisplayName: "Charm VT",
		Category:    "terminal",
		Highlight:   true,
		Rank:        11,
		RoleKey:     "t_about_dep_role_vt",
		License:     "MIT",
		Homepage:    "https://github.com/charmbracelet/x",
	},
	"github.com/charmbracelet/x/ansi": {
		DisplayName: "Charm ANSI",
		Category:    "terminal",
		Highlight:   false,
		RoleKey:     "t_about_dep_role_ansi",
		License:     "MIT",
		Homepage:    "https://github.com/charmbracelet/x",
	},
	"github.com/charmbracelet/ultraviolet": {
		DisplayName: "Charm Ultraviolet",
		Category:    "terminal",
		Highlight:   false,
		RoleKey:     "t_about_dep_role_ultraviolet",
		License:     "MIT",
		Homepage:    "https://github.com/charmbracelet/ultraviolet",
	},
	"github.com/pkg/sftp": {
		DisplayName: "pkg/sftp",
		Category:    "network",
		Highlight:   true,
		Rank:        12,
		RoleKey:     "t_about_dep_role_sftp",
		License:     "BSD-2",
		Homepage:    "https://github.com/pkg/sftp",
	},
	"golang.org/x/crypto": {
		DisplayName: "golang.org/x/crypto (SSH)",
		Category:    "network",
		Highlight:   true,
		Rank:        13,
		RoleKey:     "t_about_dep_role_xcrypto",
		License:     "BSD-3",
		Homepage:    "https://github.com/golang/crypto",
	},
	"golang.org/x/net": {
		DisplayName: "golang.org/x/net",
		Category:    "network",
		Highlight:   false,
		RoleKey:     "t_about_dep_role_xnet",
		License:     "BSD-3",
		Homepage:    "https://github.com/golang/net",
	},
	"golang.org/x/sys": {
		DisplayName: "golang.org/x/sys",
		Category:    "system",
		Highlight:   false,
		RoleKey:     "t_about_dep_role_xsys",
		License:     "BSD-3",
		Homepage:    "https://github.com/golang/sys",
	},
	"golang.org/x/mod": {
		DisplayName: "golang.org/x/mod",
		Category:    "config",
		Highlight:   false,
		RoleKey:     "t_about_dep_role_xmod",
		License:     "BSD-3",
		Homepage:    "https://github.com/golang/mod",
	},
	"github.com/BurntSushi/toml": {
		DisplayName: "BurntSushi/toml",
		Category:    "config",
		Highlight:   false,
		RoleKey:     "t_about_dep_role_toml",
		License:     "MIT",
		Homepage:    "https://github.com/BurntSushi/toml",
	},
	"gopkg.in/yaml.v3": {
		DisplayName: "yaml.v3",
		Category:    "config",
		Highlight:   false,
		RoleKey:     "t_about_dep_role_yaml",
		License:     "MIT / Apache-2.0",
		Homepage:    "https://github.com/go-yaml/yaml",
	},
	"github.com/google/uuid": {
		DisplayName: "google/uuid",
		Category:    "system",
		Highlight:   false,
		RoleKey:     "t_about_dep_role_uuid",
		License:     "BSD-3",
		Homepage:    "https://github.com/google/uuid",
	},
	"github.com/ebitengine/purego": {
		DisplayName: "purego",
		Category:    "system",
		Highlight:   true,
		Rank:        14,
		RoleKey:     "t_about_dep_role_purego",
		License:     "Apache-2.0",
		Homepage:    "https://github.com/ebitengine/purego",
	},
}

var (
	regMu         sync.RWMutex
	registeredMod string

	hostOnce          sync.Once
	cachedHost        HostInfo
	hostMemoryProbeFn = probeHostMemory
)

// RegisterGoMod 允许主包通过 //go:embed go.mod 注入原始依赖清单，精确区分 Direct / Indirect 与 tool 声明
func RegisterGoMod(raw string) {
	regMu.Lock()
	registeredMod = raw
	regMu.Unlock()
}

// GetHostInfo 返回宿主系统与硬件摘要：静态 OS/CPU/权限字段仅首次采集并缓存，动态物理内存每次按需实时采集
func GetHostInfo() HostInfo {
	hostOnce.Do(func() {
		cachedHost = probeStaticHostInfo()
	})
	info := cachedHost
	info.TotalMemoryBytes, info.AvailMemoryBytes = hostMemoryProbeFn()
	return info
}

// Collect 采集当前应用完整构建信息、依赖版本、原生库状态与运行态诊断快照
func Collect(opts CollectOptions) Snapshot {
	now := time.Now()

	exePath := strings.TrimSpace(opts.ExePath)
	if exePath == "" {
		if p, err := os.Executable(); err == nil {
			exePath = p
		}
	}
	var exeSize int64
	var exeModTime time.Time
	if exePath != "" {
		if st, err := os.Stat(exePath); err == nil && !st.IsDir() {
			exeSize = st.Size()
			exeModTime = st.ModTime()
		}
	}

	rawMod := strings.TrimSpace(opts.GoModRaw)
	if rawMod == "" {
		regMu.RLock()
		rawMod = registeredMod
		regMu.RUnlock()
	}
	if rawMod == "" {
		rawMod = findNearbyGoMod(exePath)
	}

	goModVer, directSet, modDeps, toolMods := parseGoMod(rawMod)

	bi, hasBI := debug.ReadBuildInfo()
	rt := RuntimeInfo{
		PID:               os.Getpid(),
		ExePath:           exePath,
		ExeSizeBytes:      exeSize,
		ExeModTime:        exeModTime,
		MainModule:        "agent_deck",
		GoVersion:         runtime.Version(),
		GoModVersion:      goModVer,
		GOOS:              runtime.GOOS,
		GOARCH:            runtime.GOARCH,
		Compiler:          runtime.Compiler,
		CCompiler:         strings.TrimSpace(updater.BuildCompiler),
		InspectorStripped: inspectorStrippedAtBuild,
		NumGoroutine:      runtime.NumGoroutine(),
		StartedAt:         opts.StartedAt,
	}
	if !opts.StartedAt.IsZero() && now.After(opts.StartedAt) {
		rt.Uptime = now.Sub(opts.StartedAt)
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	rt.HeapAllocBytes = mem.HeapAlloc
	rt.SysMemBytes = mem.Sys

	tagSet := map[string]bool{}
	addTags := func(raw string) {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' }) {
			t := strings.TrimSpace(part)
			if t != "" && !tagSet[t] {
				tagSet[t] = true
				rt.BuildTags = append(rt.BuildTags, t)
			}
		}
	}
	addTags(updater.BuildTags)

	biDeps := map[string]DependencyInfo{}
	if hasBI && bi != nil {
		if strings.TrimSpace(bi.Main.Path) != "" {
			rt.MainModule = bi.Main.Path
		}
		if strings.TrimSpace(bi.GoVersion) != "" {
			rt.GoVersion = bi.GoVersion
		}
		for _, s := range bi.Settings {
			switch s.Key {
			case "-tags":
				addTags(s.Value)
			case "CGO_ENABLED":
				rt.CGOEnabled = strings.TrimSpace(s.Value)
			case "GOAMD64":
				rt.GOAMD64 = strings.TrimSpace(s.Value)
			case "GOOS":
				if s.Value != "" {
					rt.GOOS = s.Value
				}
			case "GOARCH":
				if s.Value != "" {
					rt.GOARCH = s.Value
				}
			case "-compiler":
				if s.Value != "" {
					rt.Compiler = s.Value
				}
			case "vcs.revision":
				rt.VCSRevision = strings.TrimSpace(s.Value)
			case "vcs.time":
				rt.VCSTime = strings.TrimSpace(s.Value)
			case "vcs.modified":
				rt.VCSModified = strings.EqualFold(strings.TrimSpace(s.Value), "true")
			}
		}
		for _, d := range bi.Deps {
			if d == nil || strings.TrimSpace(d.Path) == "" {
				continue
			}
			ver := strings.TrimSpace(d.Version)
			rep := ""
			if d.Replace != nil {
				if d.Replace.Version != "" {
					ver = strings.TrimSpace(d.Replace.Version)
				}
				if d.Replace.Path != "" && d.Replace.Path != d.Path {
					rep = d.Replace.Path
				}
			}
			biDeps[d.Path] = makeDependencyInfo(d.Path, ver, rep, directSet[d.Path])
		}
	}
	sort.Strings(rt.BuildTags)

	// 合并 debug.ReadBuildInfo 与 go.mod：优先采用编译期真实版本，缺失时用 go.mod 补齐
	merged := make(map[string]DependencyInfo, len(biDeps)+len(modDeps))
	for k, v := range modDeps {
		merged[k] = v
	}
	for k, v := range biDeps {
		if prev, ok := merged[k]; ok {
			v.Direct = prev.Direct || v.Direct
		}
		merged[k] = v
	}

	deps := make([]DependencyInfo, 0, len(merged))
	directCount := 0
	indirectCount := 0
	for _, d := range merged {
		if d.Direct {
			directCount++
		} else {
			indirectCount++
		}
		deps = append(deps, d)
	}
	sort.Slice(deps, func(i, j int) bool {
		if deps[i].Highlight != deps[j].Highlight {
			return deps[i].Highlight
		}
		if deps[i].Highlight && deps[j].Highlight {
			ri := curatedDeps[deps[i].Path].Rank
			rj := curatedDeps[deps[j].Path].Rank
			if ri != rj {
				if ri == 0 {
					return false
				}
				if rj == 0 {
					return true
				}
				return ri < rj
			}
		}
		if deps[i].Direct != deps[j].Direct {
			return deps[i].Direct
		}
		return strings.ToLower(deps[i].Path) < strings.ToLower(deps[j].Path)
	})

	// 判定构建形态
	profile := strings.ToLower(strings.TrimSpace(updater.BuildProfile))
	switch {
	case opts.DemoMode:
		profile = "demo"
	case opts.DevMode:
		if profile == "" {
			profile = "dev"
		}
	case profile == "":
		if inspectorStrippedAtBuild {
			profile = "release"
		} else {
			profile = "debug"
		}
	}
	rt.BuildProfile = profile

	buildCommit := strings.TrimSpace(updater.BuildCommit)
	if buildCommit == "" && rt.VCSRevision != "" {
		buildCommit = rt.VCSRevision
		if len(buildCommit) > 8 {
			buildCommit = buildCommit[:8]
		}
		if rt.VCSModified {
			buildCommit += "-dirty"
		}
	}

	buildTime := strings.TrimSpace(updater.BuildTime)
	if buildTime == "" && rt.VCSTime != "" {
		buildTime = rt.VCSTime
	}

	channel := strings.TrimSpace(updater.BuildChannel)
	if channel == "" {
		channel = "stable"
	}

	depVer := func(modPath string) string {
		if d, ok := merged[modPath]; ok && d.Version != "" {
			return d.Version
		}
		return ""
	}

	nativeLibs := probeNativeLibs(exePath, depVer("github.com/zvec-ai/zvec-go"), opts.Storage.ZvecActive)
	embeddedFonts := collectEmbeddedFonts()
	coreStack := buildCoreStack(rt, opts.Storage, depVer, nativeLibs)
	logStats := applog.ActiveStats()
	logSum := LoggingSummary{
		Level:          logStats.Level.String(),
		ActiveLogPath:  logStats.ActiveLogPath,
		ActiveLogBytes: logStats.ActiveLogBytes,
		ArchiveCount:   logStats.ArchiveCount,
		CrashCount:     logStats.CrashCount,
		TotalDiskBytes: logStats.TotalDiskBytes,
		CrashCaptureOn: logStats.CrashCaptureOn,
	}
	crashesDir := logStats.CrashesDir
	if strings.TrimSpace(opts.LogsDir) != "" {
		crashesDir = filepath.Join(strings.TrimSpace(opts.LogsDir), "crashes")
	}
	if crashesDir != "" {
		if reports, rerr := applog.ListCrashReports(crashesDir); rerr == nil && len(reports) > 0 {
			logSum.CrashCount = len(reports)
			logSum.LatestCrashFile = reports[0].FileName
			logSum.LatestCrashSummary = reports[0].Summary
		}
	}

	return Snapshot{
		AppName:        "AgentDeck",
		AppSlug:        "agent_deck",
		AppIdentifier:  "com.ssx.agentdeck",
		Copyright:      "Copyright (c) 2026 AgentDeck",
		DisplayVersion: updater.DisplayVersion(),
		RawVersion:     strings.TrimPrefix(strings.TrimSpace(updater.BuildVersion), "v"),
		PEVersion:      updater.PEVersion(),
		Channel:        channel,
		BuildTime:      buildTime,
		BuildCommit:    buildCommit,
		DataMode:       opts.DataMode,
		DataRoot:       strings.TrimSpace(opts.DataRoot),
		ConfigPath:     strings.TrimSpace(opts.ConfigPath),
		LogsDir:        strings.TrimSpace(opts.LogsDir),
		DevMode:        opts.DevMode,
		DemoMode:       opts.DemoMode,
		UseRealData:    opts.UseRealData,
		Locale:         strings.TrimSpace(opts.Locale),
		TimeZone:       strings.TrimSpace(opts.TimeZone),
		ThemePreset:    strings.TrimSpace(opts.ThemePreset),
		Appearance:     strings.TrimSpace(opts.Appearance),
		UIScale:        opts.UIScale,
		AgentCount:     opts.AgentCount,
		AgentSpecCount: opts.AgentSpecCount,
		EnvCount:       opts.EnvCount,
		SessionCount:   opts.SessionCount,
		Runtime:        rt,
		Host:           GetHostInfo(),
		Storage:        opts.Storage,
		Logging:        logSum,
		CoreStack:      coreStack,
		Dependencies:   deps,
		DirectCount:    directCount,
		IndirectCount:  indirectCount,
		ToolModules:    toolMods,
		NativeLibs:     nativeLibs,
		EmbeddedFonts:  embeddedFonts,
		CollectedAt:    now,
	}
}

// ResolveModuleHomepage 为任意 Go 模块路径解析最准确的开源仓库或官方主页链接
func ResolveModuleHomepage(modPath, version string) string {
	p := strings.TrimSpace(modPath)
	if p == "" {
		return ""
	}
	if meta, ok := curatedDeps[p]; ok && meta.Homepage != "" {
		return meta.Homepage
	}
	parts := strings.Split(p, "/")
	switch {
	case len(parts) >= 3 && (parts[0] == "github.com" || parts[0] == "gitlab.com" || parts[0] == "codeberg.org"):
		return "https://" + parts[0] + "/" + parts[1] + "/" + parts[2]
	case len(parts) >= 3 && parts[0] == "golang.org" && parts[1] == "x":
		return "https://github.com/golang/" + parts[2]
	case len(parts) == 2 && parts[0] == "gopkg.in":
		pkg := strings.SplitN(parts[1], ".", 2)[0]
		if pkg != "" {
			return "https://github.com/go-" + pkg + "/" + pkg
		}
	case len(parts) >= 3 && parts[0] == "gopkg.in":
		repo := strings.SplitN(parts[2], ".", 2)[0]
		if repo != "" {
			return "https://github.com/" + parts[1] + "/" + repo
		}
	case p == "google.golang.org/protobuf" || strings.HasPrefix(p, "google.golang.org/protobuf/"):
		return "https://github.com/protocolbuffers/protobuf-go"
	case strings.HasPrefix(p, "go.duckdb.org/"):
		return "https://github.com/duckdb/duckdb-go"
	case strings.HasPrefix(p, "turso.tech/"):
		return "https://github.com/tursodatabase/turso"
	}
	if version != "" {
		return "https://pkg.go.dev/" + p + "@" + version
	}
	return "https://pkg.go.dev/" + p
}

func makeDependencyInfo(modPath, version, replacedBy string, direct bool) DependencyInfo {
	docsURL := "https://pkg.go.dev/" + modPath
	if version != "" {
		docsURL = "https://pkg.go.dev/" + modPath + "@" + version
	}
	info := DependencyInfo{
		Path:       modPath,
		Version:    version,
		ReplacedBy: replacedBy,
		Direct:     direct,
		Category:   inferDepCategory(modPath),
		Homepage:   ResolveModuleHomepage(modPath, version),
		DocsURL:    docsURL,
	}
	if meta, ok := curatedDeps[modPath]; ok {
		info.DisplayName = meta.DisplayName
		info.Category = meta.Category
		info.Highlight = meta.Highlight
		info.RoleKey = meta.RoleKey
		info.License = meta.License
		if meta.Homepage != "" {
			info.Homepage = meta.Homepage
		}
	}
	return info
}

func inferDepCategory(modPath string) string {
	lp := strings.ToLower(modPath)
	switch {
	case strings.Contains(lp, "mygo") || strings.Contains(lp, "typesetting") || strings.Contains(lp, "image") || strings.Contains(lp, "colorful"):
		return "ui"
	case strings.Contains(lp, "duckdb") || strings.Contains(lp, "turso") || strings.Contains(lp, "pebble") ||
		strings.Contains(lp, "sqlite") || strings.Contains(lp, "zvec") || strings.Contains(lp, "otter") ||
		strings.Contains(lp, "fastcache") || strings.Contains(lp, "arrow") || strings.Contains(lp, "zstd") ||
		strings.Contains(lp, "snappy") || strings.Contains(lp, "lz4") || strings.Contains(lp, "compress"):
		return "storage"
	case strings.Contains(lp, "charmbracelet") || strings.Contains(lp, "terminfo") || strings.Contains(lp, "runewidth") || strings.Contains(lp, "uniseg") || strings.Contains(lp, "cancelreader"):
		return "terminal"
	case strings.Contains(lp, "sftp") || strings.Contains(lp, "crypto") || strings.Contains(lp, "/net") || strings.Contains(lp, "circl"):
		return "network"
	case strings.Contains(lp, "toml") || strings.Contains(lp, "yaml") || strings.Contains(lp, "json") || strings.Contains(lp, "mod") || strings.Contains(lp, "protobuf") || strings.Contains(lp, "flatbuffers"):
		return "config"
	case strings.Contains(lp, "/sys") || strings.Contains(lp, "purego") || strings.Contains(lp, "uuid") || strings.Contains(lp, "sync") || strings.Contains(lp, "text"):
		return "system"
	default:
		return "other"
	}
}

func parseGoMod(raw string) (goVer string, directSet map[string]bool, deps map[string]DependencyInfo, tools []string) {
	directSet = map[string]bool{}
	deps = map[string]DependencyInfo{}
	if strings.TrimSpace(raw) == "" {
		return "", directSet, deps, nil
	}
	f, err := modfile.Parse("go.mod", []byte(raw), nil)
	if err != nil || f == nil {
		f, err = modfile.ParseLax("go.mod", []byte(raw), nil)
		if err != nil || f == nil {
			return "", directSet, deps, nil
		}
	}
	if f.Go != nil {
		goVer = strings.TrimSpace(f.Go.Version)
	}
	for _, req := range f.Require {
		if req == nil || strings.TrimSpace(req.Mod.Path) == "" {
			continue
		}
		isDirect := !req.Indirect
		if isDirect {
			directSet[req.Mod.Path] = true
		}
		deps[req.Mod.Path] = makeDependencyInfo(req.Mod.Path, strings.TrimSpace(req.Mod.Version), "", isDirect)
	}
	for _, rep := range f.Replace {
		if rep == nil || strings.TrimSpace(rep.Old.Path) == "" {
			continue
		}
		if d, ok := deps[rep.Old.Path]; ok {
			d.ReplacedBy = rep.New.Path
			if rep.New.Version != "" {
				d.Version = rep.New.Version
			}
			deps[rep.Old.Path] = d
		}
	}
	for _, t := range f.Tool {
		if t != nil && strings.TrimSpace(t.Path) != "" {
			tools = append(tools, strings.TrimSpace(t.Path))
		}
	}
	return goVer, directSet, deps, tools
}

func findNearbyGoMod(exePath string) string {
	var candidates []string
	if wd, err := os.Getwd(); err == nil && wd != "" {
		cur := wd
		for i := 0; i < 6; i++ {
			candidates = append(candidates, filepath.Join(cur, "go.mod"), filepath.Join(cur, "app", "go.mod"))
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}
	if exePath != "" {
		dir := filepath.Dir(exePath)
		candidates = append(candidates, filepath.Join(dir, "go.mod"))
	}
	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if err == nil && strings.Contains(string(data), "module agent_deck") {
			return string(data)
		}
	}
	return ""
}

func probeNativeLibs(exePath, zvecVer string, zvecRuntimeActive bool) []NativeLibInfo {
	searchDirs := collectNativeLibSearchDirs(exePath)
	libs := []NativeLibInfo{
		{
			ID:          "ghostty",
			Name:        "ghostty-vt.dll",
			DisplayName: "Ghostty VT",
			Version:     "libghostty-vt",
			RoleKey:     "t_about_native_ghostty_role",
			License:     "MIT",
			URL:         "https://github.com/ghostty-org/ghostty",
		},
		{
			ID:            "zvec",
			Name:          "zvec_c_api.dll",
			DisplayName:   "Alibaba Zvec Proxima",
			Version:       firstNonEmpty(zvecVer, "v0.8.0"),
			RoleKey:       "t_about_native_zvec_role",
			RuntimeActive: zvecRuntimeActive,
			License:       "Apache-2.0",
			URL:           "https://github.com/zvec-ai/zvec-go",
		},
	}
	for i := range libs {
		for _, dir := range searchDirs {
			cand := filepath.Join(dir, libs[i].Name)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				libs[i].Present = true
				libs[i].Path = cand
				libs[i].SizeBytes = st.Size()
				break
			}
		}
	}
	return libs
}

func collectNativeLibSearchDirs(exePath string) []string {
	seen := map[string]bool{}
	var dirs []string
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" {
			return
		}
		clean := filepath.Clean(d)
		key := strings.ToLower(clean)
		if !seen[key] {
			seen[key] = true
			dirs = append(dirs, clean)
		}
	}
	if envDir := strings.TrimSpace(os.Getenv("ZVEC_LIBRARY_PATH")); envDir != "" {
		add(envDir)
	}
	if exePath != "" {
		exeDir := filepath.Dir(exePath)
		add(filepath.Join(exeDir, "lib"))
		add(exeDir)
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		add(filepath.Join(wd, "lib"))
		add(filepath.Join(wd, "app", "lib"))
		cur := wd
		for i := 0; i < 6; i++ {
			add(filepath.Join(cur, "lib"))
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}
	if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
		add(filepath.Join(localAppData, "mygo", "natives"))
	}
	return dirs
}

func collectEmbeddedFonts() []EmbeddedFontInfo {
	return []EmbeddedFontInfo{
		{
			Name:        "Nunito Variable",
			FileName:    "Nunito-Variable.ttf",
			License:     "SIL OFL 1.1",
			SizeBytes:   int64(len(assets.FontNunitoTTF)),
			CoverageKey: "t_about_font_nunito_desc",
			URL:         "https://github.com/googlefonts/nunito",
		},
		{
			Name:        "Rubik Variable",
			FileName:    "Rubik-Variable.ttf",
			License:     "SIL OFL 1.1",
			SizeBytes:   int64(len(assets.FontRubikTTF)),
			CoverageKey: "t_about_font_rubik_desc",
			URL:         "https://github.com/googlefonts/rubik",
		},
	}
}

func buildCoreStack(rt RuntimeInfo, st StorageSummary, depVer func(string) string, libs []NativeLibInfo) []CoreStackItem {
	ghosttyReady := false
	zvecReady := st.ZvecActive
	for _, lib := range libs {
		if lib.ID == "ghostty" && lib.Present {
			ghosttyReady = true
		}
		if lib.ID == "zvec" && (lib.Present || lib.RuntimeActive) {
			zvecReady = true
		}
	}

	mygoVer := firstNonEmpty(depVer("github.com/egoist/mygo"), "v1.0.0-beta.2")
	tursoVer := firstNonEmpty(depVer("turso.tech/database/tursogo"), "v0.8.4")
	duckVer := firstNonEmpty(depVer("github.com/duckdb/duckdb-go/v2"), "v2.20001.0")
	pebbleVer := firstNonEmpty(depVer("github.com/cockroachdb/pebble/v2"), "v2.1.7")
	otterVer := firstNonEmpty(depVer("github.com/maypok86/otter/v2"), "v2.4.0")
	fastVer := firstNonEmpty(depVer("github.com/VictoriaMetrics/fastcache"), "v1.13.3")
	zvecVer := firstNonEmpty(depVer("github.com/zvec-ai/zvec-go"), "v0.8.0")
	sqliteVer := firstNonEmpty(depVer("github.com/mattn/go-sqlite3"), "v1.14.53")
	sftpVer := firstNonEmpty(depVer("github.com/pkg/sftp"), "v1.13.13")
	cryptoVer := firstNonEmpty(depVer("golang.org/x/crypto"), "")

	goDetail := rt.GOOS + "/" + rt.GOARCH
	if rt.GOAMD64 != "" {
		goDetail += " · " + rt.GOAMD64
	}
	if rt.CGOEnabled == "1" {
		goDetail += " · CGO"
	}

	searchDetail := "SQLite FTS5 " + sqliteVer
	searchStatus := "ready"
	if st.ZvecActive {
		searchDetail = "Zvec " + zvecVer + " + FTS5"
		searchStatus = "active"
	} else if zvecReady {
		searchDetail = "Zvec " + zvecVer + " · FTS5"
	}

	termStatus := "standby"
	if ghosttyReady {
		termStatus = "active"
	}
	sshDetail := "ConPTY · pkg/sftp"
	if cryptoVer != "" {
		sshDetail = "ConPTY · x/crypto " + cryptoVer
	}

	return []CoreStackItem{
		{
			ID:       "mygo",
			Name:     "MyGo GPU UI",
			Version:  mygoVer,
			Module:   "github.com/egoist/mygo",
			Detail:   "Native GPU · No WebView2",
			RoleKey:  "t_about_stack_mygo_role",
			Category: "ui",
			Status:   "active",
			License:  "MIT",
			URL:      "https://github.com/egoist/mygo",
		},
		{
			ID:       "go",
			Name:     "Go Toolchain",
			Version:  rt.GoVersion,
			Module:   rt.Compiler,
			Detail:   goDetail,
			RoleKey:  "t_about_stack_go_role",
			Category: "system",
			Status:   "active",
			License:  "BSD-3",
			URL:      "https://github.com/golang/go",
		},
		{
			ID:       "turso",
			Name:     "Turso Rust (MVCC)",
			Version:  tursoVer,
			Module:   "turso.tech/database/tursogo",
			Detail:   firstNonEmpty(st.CoreEngine, "Turso Rust (MVCC)"),
			RoleKey:  "t_about_stack_turso_role",
			Category: "storage",
			Status:   "active",
			License:  "MIT",
			URL:      "https://github.com/tursodatabase/turso",
		},
		{
			ID:       "duckdb",
			Name:     "DuckDB 2.0 LTS",
			Version:  duckVer,
			Module:   "github.com/duckdb/duckdb-go/v2",
			Detail:   firstNonEmpty(st.AnalyticsName, "DuckDB 2.0 LTS") + " · Parquet ZSTD",
			RoleKey:  "t_about_stack_duckdb_role",
			Category: "storage",
			Status:   "active",
			License:  "MIT",
			URL:      "https://github.com/duckdb/duckdb",
		},
		{
			ID:       "pebble",
			Name:     "CockroachDB Pebble",
			Version:  pebbleVer,
			Module:   "github.com/cockroachdb/pebble/v2",
			Detail:   "LSM-Tree · Zstd",
			RoleKey:  "t_about_stack_pebble_role",
			Category: "storage",
			Status:   "active",
			License:  "Apache-2.0 / BSD-3",
			URL:      "https://github.com/cockroachdb/pebble",
		},
		{
			ID:       "cache",
			Name:     "Otter v2 + FastCache",
			Version:  otterVer,
			Module:   "github.com/maypok86/otter/v2",
			Detail:   "S3-FIFO + FastCache " + fastVer,
			RoleKey:  "t_about_stack_cache_role",
			Category: "storage",
			Status:   "active",
			License:  "Apache-2.0 / MIT",
			URL:      "https://github.com/maypok86/otter",
		},
		{
			ID:       "search",
			Name:     "Zvec + SQLite FTS5",
			Version:  zvecVer,
			Module:   "github.com/zvec-ai/zvec-go",
			Detail:   searchDetail,
			RoleKey:  "t_about_stack_search_role",
			Category: "storage",
			Status:   searchStatus,
			License:  "Apache-2.0 / MIT",
			URL:      "https://github.com/zvec-ai/zvec-go",
		},
		{
			ID:       "terminal",
			Name:     "Ghostty VT + SSH/SFTP",
			Version:  sftpVer,
			Module:   "github.com/pkg/sftp",
			Detail:   sshDetail,
			RoleKey:  "t_about_stack_terminal_role",
			Category: "terminal",
			Status:   termStatus,
			License:  "MIT / BSD",
			URL:      "https://github.com/ghostty-org/ghostty",
		},
	}
}

// FilteredDependencies 按范围（core | direct | all）和搜索关键词过滤 Go 依赖清单
func (s Snapshot) FilteredDependencies(scope, query string) []DependencyInfo {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]DependencyInfo, 0, len(s.Dependencies))
	for _, d := range s.Dependencies {
		switch scope {
		case "core":
			if !d.Highlight {
				continue
			}
		case "direct":
			if !d.Direct {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(d.Path + " " + d.DisplayName + " " + d.Homepage + " " + d.Version + " " + d.Category + " " + d.License)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, d)
	}
	return out
}

// FormatDiagnosticMarkdown 生成适合反馈 Issue 或粘贴给 AI 排查的结构化诊断文本（严格零凭据/密钥泄漏）
func (s Snapshot) FormatDiagnosticMarkdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "## %s %s (%s)\n", s.AppName, s.DisplayVersion, s.Runtime.BuildProfile)
	fmt.Fprintf(&b, "- Version: `%s` (PE `%s`, Channel: `%s`)\n", s.DisplayVersion, s.PEVersion, s.Channel)
	if s.BuildCommit != "" {
		fmt.Fprintf(&b, "- Commit: `%s`\n", s.BuildCommit)
	}
	if s.BuildTime != "" {
		fmt.Fprintf(&b, "- Build Time: `%s`\n", s.BuildTime)
	}
	fmt.Fprintf(&b, "- Go Toolchain: `%s` (%s/%s", s.Runtime.GoVersion, s.Runtime.GOOS, s.Runtime.GOARCH)
	if s.Runtime.GOAMD64 != "" {
		fmt.Fprintf(&b, ", GOAMD64=%s", s.Runtime.GOAMD64)
	}
	if s.Runtime.CGOEnabled != "" {
		fmt.Fprintf(&b, ", CGO_ENABLED=%s", s.Runtime.CGOEnabled)
	}
	b.WriteString(")\n")
	if s.Runtime.CCompiler != "" {
		fmt.Fprintf(&b, "- C/C++ Compiler: `%s`\n", s.Runtime.CCompiler)
	}
	if len(s.Runtime.BuildTags) > 0 {
		fmt.Fprintf(&b, "- Build Tags: `%s`\n", strings.Join(s.Runtime.BuildTags, ","))
	}
	if s.Runtime.ExeSizeBytes > 0 {
		fmt.Fprintf(&b, "- Binary Size: %s\n", FormatHumanBytes(s.Runtime.ExeSizeBytes))
	}
	if s.Runtime.ExeSHA256 != "" {
		fmt.Fprintf(&b, "- Binary SHA256: `%s`\n", s.Runtime.ExeSHA256)
	}
	fmt.Fprintf(&b, "- Inspector Stripped: `%v`\n", s.Runtime.InspectorStripped)

	b.WriteString("\n### Host & Runtime\n")
	osLine := s.Host.OSName
	if s.Host.OSBuild != "" {
		osLine += " (Build " + s.Host.OSBuild + ")"
	}
	fmt.Fprintf(&b, "- OS: %s\n", osLine)
	if s.Host.CPUModel != "" {
		fmt.Fprintf(&b, "- CPU: %s (%d logical cores)\n", s.Host.CPUModel, s.Host.CPUCores)
	} else {
		fmt.Fprintf(&b, "- CPU: %d logical cores\n", s.Host.CPUCores)
	}
	if s.Host.TotalMemoryBytes > 0 {
		fmt.Fprintf(&b, "- Memory: %s total (%s available)\n", FormatHumanBytes(int64(s.Host.TotalMemoryBytes)), FormatHumanBytes(int64(s.Host.AvailMemoryBytes)))
	}
	fmt.Fprintf(&b, "- Process: PID %d, Admin=%v, Heap=%s, Sys=%s, Goroutines=%d\n",
		s.Runtime.PID,
		s.Host.IsAdmin,
		FormatHumanBytes(int64(s.Runtime.HeapAllocBytes)),
		FormatHumanBytes(int64(s.Runtime.SysMemBytes)),
		s.Runtime.NumGoroutine,
	)
	fmt.Fprintf(&b, "- Data Mode: `%s` | Locale: `%s` | TimeZone: `%s` | UI Scale: `%d%%`\n",
		firstNonEmpty(string(s.DataMode), "installed"),
		firstNonEmpty(s.Locale, "auto"),
		firstNonEmpty(s.TimeZone, "local"),
		s.UIScale,
	)

	b.WriteString("\n### Core Stack\n")
	for _, item := range s.CoreStack {
		fmt.Fprintf(&b, "- %s: `%s` (%s)\n", item.Name, item.Version, item.Detail)
	}

	b.WriteString("\n### Logging & Crash Capture\n")
	fmt.Fprintf(&b, "- Log Level: `%s` | Crash Output Enabled: `%v`\n", firstNonEmpty(s.Logging.Level, "info"), s.Logging.CrashCaptureOn)
	if s.LogsDir != "" {
		fmt.Fprintf(&b, "- Logs Directory: `%s`\n", s.LogsDir)
	}
	fmt.Fprintf(&b, "- Disk Usage: %s (Active: %s, Archives: %d, Crash Reports: %d)\n",
		FormatHumanBytes(s.Logging.TotalDiskBytes),
		FormatHumanBytes(s.Logging.ActiveLogBytes),
		s.Logging.ArchiveCount,
		s.Logging.CrashCount,
	)
	if s.Logging.LatestCrashFile != "" {
		fmt.Fprintf(&b, "- Latest Crash: `%s` — %s\n", s.Logging.LatestCrashFile, applog.RedactString(s.Logging.LatestCrashSummary))
	}

	b.WriteString("\n### Native Libraries\n")
	for _, lib := range s.NativeLibs {
		status := "missing"
		if lib.Present {
			status = fmt.Sprintf("ready (%s)", FormatHumanBytes(lib.SizeBytes))
		}
		if lib.RuntimeActive {
			status += ", active"
		}
		fmt.Fprintf(&b, "- `%s` (%s): %s\n", lib.Name, lib.Version, status)
	}

	b.WriteString("\n### Direct Go Dependencies\n")
	for _, dep := range s.Dependencies {
		if !dep.Direct {
			continue
		}
		line := fmt.Sprintf("- `%s` `%s`", dep.Path, dep.Version)
		if dep.ReplacedBy != "" {
			line += fmt.Sprintf(" (replaced by `%s`)", dep.ReplacedBy)
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// ComputeFileSHA256 流式计算指定文件的 SHA256 十六进制摘要（恒定小缓冲，适合后台协程计算主程序验真指纹）
func ComputeFileSHA256(path string) (string, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return "", fmt.Errorf("empty file path")
	}
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// FormatHumanBytes 格式化字节数为人类友好文本
func FormatHumanBytes(bytes int64) string {
	if bytes <= 0 {
		return "0 B"
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case bytes >= gb:
		return fmt.Sprintf("%.2f GB", float64(bytes)/float64(gb))
	case bytes >= mb:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(mb))
	case bytes >= kb:
		return fmt.Sprintf("%.1f KB", float64(bytes)/float64(kb))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
