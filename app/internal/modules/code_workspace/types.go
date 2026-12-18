package codews

import (
	"time"

	termkit "agent_deck/internal/drivers/terminal/kit"
)

// LayoutMode 控制工作台右侧「源码阅读 + 开发终端」的排列方式
type LayoutMode string

const (
	LayoutBento    LayoutMode = "bento"     // 便当三联作战台：左主源码 + 右上 WSL Agent + 右下 Win 测试
	LayoutCanvas   LayoutMode = "canvas"    // 无限空间画布：多项目分区领地 + 自由拖拽/缩放窗口 + 鸟瞰小地图
	LayoutStrip    LayoutMode = "strip"     // 横向无界纸带流：源码与全部 Win/WSL 终端同级并排横滑
	LayoutStage    LayoutMode = "stage"     // 满幅主舞台 + 右侧实时 3 行输出预览胶囊栈 + 快查抽屉
	LayoutMatrix   LayoutMode = "matrix"    // 2x2 多 Agent 并行监工矩阵 + 一键放大聚焦
	LayoutDock     LayoutMode = "dock"      // 宽屏终端坞：上区源码/叠放开发终端切换 + 底部 VS Code 式左垂直菜单与右无滚条横向多终端
	LayoutSplitH   LayoutMode = "split_h"   // 经典左右分屏（左源码 + 右终端）
	LayoutSplitV   LayoutMode = "split_v"   // 经典上下分屏（上源码 + 下终端）
	LayoutCodeOnly LayoutMode = "code_only" // 仅看源码
	LayoutTermOnly LayoutMode = "term_only" // 仅看终端
)

// StackStyle 控制终端叠放牌堆的视觉呈现风格（在宽屏终端坞顶部叠放区与无限画布叠放栈共享生效）
type StackStyle string

const (
	StackStyleCascade  StackStyle = "cascade"  // 桌面斜向错开叠放（向右下角阶梯层叠，露顶部标题与左侧彩边）
	StackStyleVertical StackStyle = "vertical" // 垂直露标题叠放（100% 宽度顶部依次露 34px 标题+实时末行摘要）
	StackStyleSpine    StackStyle = "spine"    // 左侧书脊叠放（后台终端收折为左侧 48px 竖条，活跃终端吃满 100% 高度）
)

// EditorTabMode 控制代码编辑区已打开文件标签的布局形态（顶部横排或左侧垂直标签栏）
type EditorTabMode string

const (
	EditorTabHorizontal EditorTabMode = "horizontal" // 顶部横排单行标签 + 右侧按项目分组下拉菜单
	EditorTabVertical   EditorTabMode = "vertical"   // 编辑区左侧按项目分组的垂直标签栏
)

// CanvasZone 表示无限空间画布中某个项目的专属领地分区
type CanvasZone struct {
	FolderID     string  `json:"folderId"`
	Title        string  `json:"title"`
	X            float32 `json:"x"`
	Y            float32 `json:"y"`
	W            float32 `json:"w"`
	H            float32 `json:"h"`
	ColorTag     string  `json:"colorTag,omitempty"`     // blue | emerald | violet | amber | cyan
	StackMode    string  `json:"stackMode,omitempty"`    // stacked（默认叠放）| tiled（自适应多列平铺）
	StackGroupBy string  `json:"stackGroupBy,omitempty"` // env（默认按 WSL/Win）| role（按 Agent/角色拆堆）| subdir（按子目录拆堆）
}

// CanvasWindow 表示无限空间画布中自由放置或叠放的任务窗口（Win/WSL 终端为主，兼顾轻量项目便签）
type CanvasWindow struct {
	ID         string  `json:"id"`
	Kind       string  `json:"kind"` // term | note
	FolderID   string  `json:"folderId,omitempty"`
	FilePath   string  `json:"filePath,omitempty"`
	SessionID  string  `json:"sessionId,omitempty"`
	Title      string  `json:"title,omitempty"`
	NoteText   string  `json:"noteText,omitempty"`
	StackGroup string  `json:"stackGroup,omitempty"` // "" 独立窗 | "wsl" WSL Agent 叠 | "win" Win 开发叠
	X          float32 `json:"x"`
	Y          float32 `json:"y"`
	W          float32 `json:"w"`
	H          float32 `json:"h"`
	Z          int     `json:"z"`
}

// SpatialCanvasState 持久化无限空间画布的相机视角、缩放倍率、固定源码内容区状态、多项目分区与终端窗坐标
type SpatialCanvasState struct {
	CamX             float32        `json:"camX"`
	CamY             float32        `json:"camY"`
	Zoom             float32        `json:"zoom"`
	Zones            []CanvasZone   `json:"zones,omitempty"`
	Windows          []CanvasWindow `json:"windows,omitempty"`
	MinimapVisible   bool           `json:"minimapVisible"`
	CodePanelOpen    bool           `json:"codePanelOpen"`
	CodeSplitPercent float32        `json:"codeSplitPercent,omitempty"`
	Initialized      bool           `json:"initialized,omitempty"`
}

// TerminalLaunchPreset 持久化某个终端区域的默认启动环境与工具/Agent 预设
type TerminalLaunchPreset struct {
	Target  string `json:"target,omitempty"`  // win | wsl | wsl:<distro>
	AgentID string `json:"agentId,omitempty"` // shell | claude | codex | gemini | agy
}

const (
	DockMenuWidthDefault float32 = 248
	DockMenuWidthMin     float32 = 180
	DockMenuWidthMax     float32 = 560
)

// DockWorkspaceState 持久化「宽屏终端坞」模式的上下分屏比例、顶部视角、底部区/拆分/最大化状态与上下区独立默认启动预设
type DockWorkspaceState struct {
	TopMode                string               `json:"topMode,omitempty"`                // code | stack
	TopSplitPercent        float32              `json:"topSplitPercent,omitempty"`        // 上半区占比 1..99（默认 52，由 SplitLimits 按窗口像素高度精确限位）
	BottomCollapsed        bool                 `json:"bottomCollapsed,omitempty"`        // 底部终端坞是否单独收起折叠
	BottomMaximized        bool                 `json:"bottomMaximized,omitempty"`        // 底部终端坞是否全高最大化展开
	BottomSidebarCollapsed bool                 `json:"bottomSidebarCollapsed,omitempty"` // 底部右侧终端区列表是否折叠
	BottomTileAll          bool                 `json:"bottomTileAll,omitempty"`          // false=VS Code 按区切换+区内拆分；true=全部并排
	BottomScopeProject     bool                 `json:"bottomScopeProject,omitempty"`     // true=按当前选中项目文件夹独立隔离顶部与底部终端坞（默认开启）；false=显示当前工作区全部终端
	ScopeInitialized       bool                 `json:"scopeInitialized,omitempty"`       // 标记旧版配置是否已完成默认按项目隔离迁移
	MenuWidth              float32              `json:"menuWidth,omitempty"`              // 底部右侧终端区列表宽度（默认 248，可拖拽至 180..560）
	TopDefault             TerminalLaunchPreset `json:"topDefault,omitempty"`             // 顶部叠放开发终端默认启动预设
	BottomDefault          TerminalLaunchPreset `json:"bottomDefault,omitempty"`          // 底部多终端坞默认启动预设
}

// FolderSortMode 控制左侧工作区文件夹列表的排序方式（默认手动拖拽顺序，兼容 VS Code 排序体验）
type FolderSortMode string

const (
	FolderSortManual   FolderSortMode = "manual"
	FolderSortNameAsc  FolderSortMode = "name_asc"
	FolderSortNameDesc FolderSortMode = "name_desc"
	FolderSortRecent   FolderSortMode = "recent"
	FolderSortPath     FolderSortMode = "path"
)

// WorkspaceFormat 标识万能工作区解析器识别出的来源格式类型
type WorkspaceFormat string

const (
	FormatAgentDeck      WorkspaceFormat = "agent_deck"
	FormatVSCode         WorkspaceFormat = "vscode"
	FormatSublime        WorkspaceFormat = "sublime"
	FormatVisualStudio   WorkspaceFormat = "vs_sln"
	FormatJetBrains      WorkspaceFormat = "jetbrains"
	FormatPnpm           WorkspaceFormat = "pnpm"
	FormatNodeWorkspaces WorkspaceFormat = "node_workspaces"
	FormatGoWork         WorkspaceFormat = "go_work"
	FormatCargo          WorkspaceFormat = "cargo"
	FormatPyProject      WorkspaceFormat = "pyproject"
	FormatTextList       WorkspaceFormat = "text_list"
	FormatGeneric        WorkspaceFormat = "generic"
	FormatDirectory      WorkspaceFormat = "directory"
)

// WorkspaceSummary 描述工作区切换器中展示的单个工作区文件摘要信息
type WorkspaceSummary struct {
	Path        string
	Name        string
	FolderCount int
	Managed     bool
	Exists      bool
	ModTime     time.Time
}

// ParsedWorkspaceItem 描述万能解析预览中的单条文件夹条目
type ParsedWorkspaceItem struct {
	ID           string
	Name         string
	OrigName     string
	Path         string
	Pinned       bool
	Exists       bool
	IsDir        bool
	Duplicate    bool
	Selected     bool
	SourceFile   string
	SourceFormat WorkspaceFormat
}

// IsValidDir 判断该解析条目在磁盘上是否存在且为真实目录（普通文件不可作为工作区根目录）
func (it ParsedWorkspaceItem) IsValidDir() bool {
	return it.Exists && it.IsDir
}

// ParseWorkspaceResult 描述单份工作区文件或文本片段的万能解析结果
type ParseWorkspaceResult struct {
	SourcePath    string
	SuggestedName string
	Format        WorkspaceFormat
	Items         []ParsedWorkspaceItem
	Warnings      []string
}

// WorkspaceFolder 表示左侧工作区树中的一个项目根目录（可来自本地/WSL 目录、工作区文件或远程 SSH 挂载）
type WorkspaceFolder struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Path          string `json:"path"`
	Source        string `json:"source,omitempty"`        // manual | deck_workspace | vscode_workspace | imported | ssh
	WorkspaceFile string `json:"workspaceFile,omitempty"` // 来源工作区文件路径
	HostID        string `json:"hostId,omitempty"`        // 远程 SSH 主机 ID（Source=="ssh"）
	RemotePath    string `json:"remotePath,omitempty"`    // 远程 POSIX 根路径（Source=="ssh"）
	Pinned        bool   `json:"pinned,omitempty"`
	LastOpenedAt  string `json:"lastOpenedAt,omitempty"`
}

// CustomLSPServerConfig 描述用户自定义的外部 LSP 语言服务器启动规则。
type CustomLSPServerConfig struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Extensions []string `json:"extensions"`
	Command    string   `json:"command"`
	Args       []string `json:"args,omitempty"`
	Enabled    bool     `json:"enabled"`
}

// CodeWorkspaceState 保存用户代码工作台的完整持久化状态，下次打开无缝恢复
type SourceDraft struct {
	Path           string    `json:"path"`
	Untitled       bool      `json:"untitled,omitempty"`
	Content        string    `json:"content"`
	BaseContent    string    `json:"baseContent"`
	LineEnding     string    `json:"lineEnding,omitempty"`
	DiskLineEnding string    `json:"diskLineEnding,omitempty"`
	Encoding       string    `json:"encoding,omitempty"`
	DiskEncoding   string    `json:"diskEncoding,omitempty"`
	CustomLang     string    `json:"customLang,omitempty"`
	DiskLoaded     bool      `json:"diskLoaded"`
	ModTime        time.Time `json:"modTime"`
	Size           int64     `json:"size"`
}

type CodeWorkspaceState struct {
	SourceDrafts              []SourceDraft            `json:"sourceDrafts,omitempty"`
	Version                   int                      `json:"version"`
	ActiveWorkspaceFile       string                   `json:"activeWorkspaceFile,omitempty"`
	ActiveWorkspaceName       string                   `json:"activeWorkspaceName,omitempty"`
	RecentWorkspaces          []string                 `json:"recentWorkspaces,omitempty"`
	FolderSortMode            FolderSortMode           `json:"folderSortMode,omitempty"`
	Folders                   []WorkspaceFolder        `json:"folders,omitempty"`
	ActiveFolderID            string                   `json:"activeFolderId,omitempty"`
	ActiveSubDir              string                   `json:"activeSubDir,omitempty"`
	ExpandedDirs              map[string]bool          `json:"expandedDirs,omitempty"`
	ContainerFolders          map[string]bool          `json:"containerFolders,omitempty"`
	ScopedSubDirs             map[string]bool          `json:"scopedSubDirs,omitempty"`
	OpenFiles                 []string                 `json:"openFiles,omitempty"`
	RecentFiles               []string                 `json:"recentFiles,omitempty"`
	Bookmarks                 map[string][]int         `json:"bookmarks,omitempty"`
	ActiveFilePath            string                   `json:"activeFilePath,omitempty"`
	EditorTabMode             EditorTabMode            `json:"editorTabMode,omitempty"`             // horizontal | vertical
	EditorTabRailWidth        float32                  `json:"editorTabRailWidth,omitempty"`        // 左侧垂直标签栏宽度（默认 204）
	EditorLineNumbers         string                   `json:"editorLineNumbers,omitempty"`         // "" / "on" | "relative" | "off"
	EditorWhitespace          string                   `json:"editorWhitespace,omitempty"`          // "" / "selection" | "all" | "trailing" | "none"
	EditorRulers              []int                    `json:"editorRulers,omitempty"`              // 标尺列，如 [80, 120]
	EditorHideIndentGuides    bool                     `json:"editorHideIndentGuides,omitempty"`    // 隐藏缩进参考线
	ZenModeActive             bool                     `json:"zenModeActive,omitempty"`             // 禅模式激活态持久化
	ZenPrevLayout             LayoutMode               `json:"zenPrevLayout,omitempty"`             // 进入禅模式前的布局模式
	ZenPrevSidebarCollapsed   bool                     `json:"zenPrevSidebarCollapsed,omitempty"`   // 进入禅模式前的侧栏折叠态
	VimModeEnabled            bool                     `json:"vimModeEnabled,omitempty"`            // false=默认关闭，状态栏一键热切 Vim 键位模式
	MultiCursorModifier       string                   `json:"multiCursorModifier,omitempty"`       // "" / "alt" | "cmd"
	DisableEditorConfig       bool                     `json:"disableEditorConfig,omitempty"`       // false=默认自动读取 .editorconfig
	DisableSnippets           bool                     `json:"disableSnippets,omitempty"`           // false=默认启用代码片段模板
	DisableEmmet              bool                     `json:"disableEmmet,omitempty"`              // false=默认启用 Emmet 缩写展开
	DisableLSP                bool                     `json:"disableLsp,omitempty"`                // false=默认自动激活已安装/本机可用 LSP
	DisableInlayHints         bool                     `json:"disableInlayHints,omitempty"`         // false=默认展示 LSP Inlay Hints 内联类型/参数提示
	LocalHistoryRetentionDays int                      `json:"localHistoryRetentionDays,omitempty"` // 本地历史保留天数（默认 30）
	LocalHistoryMaxEntries    int                      `json:"localHistoryMaxEntries,omitempty"`    // 单文件最大本地历史版本数（默认 50）
	CustomLSPServers          []CustomLSPServerConfig  `json:"customLspServers,omitempty"`          // 用户自定义 LSP 服务配置
	AutoSaveMode              string                   `json:"autoSaveMode,omitempty"`              // "" / "off"（默认关闭）| "onFocusChange" | "afterDelay"
	DisableStickyScroll       bool                     `json:"disableStickyScroll,omitempty"`       // false=默认开启编辑器 Sticky Scroll 吸顶上下文
	DisableCompactFolders     bool                     `json:"disableCompactFolders,omitempty"`     // false=默认开启资源管理器紧凑单子目录折叠
	DisableAutoReveal         bool                     `json:"disableAutoReveal,omitempty"`         // false=默认开启打开文件自动跟随定位
	DisablePreviewTabs        bool                     `json:"disablePreviewTabs,omitempty"`        // false=默认开启单击预览标签（斜体复用）
	TrimTrailingOnSave        bool                     `json:"trimTrailingOnSave,omitempty"`        // 保存时自动去除行尾空白
	InsertNewlineOnSave       bool                     `json:"insertNewlineOnSave,omitempty"`       // 保存时自动确保末尾换行
	PinnedFiles               []string                 `json:"pinnedFiles,omitempty"`               // 固定的代码标签文件路径
	SplitEditorMode           string                   `json:"splitEditorMode,omitempty"`           // ""（单栏）| "horizontal"（左右分栏）| "vertical"（上下分栏）
	SplitEditorPercent        float32                  `json:"splitEditorPercent,omitempty"`        // 双栏分屏比例 15..85（默认 50）
	SecondaryFilePath         string                   `json:"secondaryFilePath,omitempty"`         // 副分栏打开的文件路径
	LayoutMode                LayoutMode               `json:"layoutMode,omitempty"`
	WorkbenchLayout           LayoutMode               `json:"workbenchLayout,omitempty"` // 进入项目终端前的工作台布局
	SidebarWidth              float32                  `json:"sidebarWidth,omitempty"`
	SplitPercent              float32                  `json:"splitPercent,omitempty"`
	BentoRightSplitPercent    float32                  `json:"bentoRightSplitPercent,omitempty"` // 便当模式右侧「上 WSL / 下 Win」分屏比例
	StageDockCollapsed        bool                     `json:"stageDockCollapsed,omitempty"`     // 主舞台模式右侧实时雷达胶囊栈是否收起
	StripWidths               map[string]string        `json:"stripWidths,omitempty"`            // 横向流每列宽度 preset: narrow | normal | wide
	Canvas                    SpatialCanvasState       `json:"canvas,omitempty"`                 // 无限空间画布状态（多项目分区、窗口坐标、视角缩放）
	Dock                      DockWorkspaceState       `json:"dock,omitempty"`                   // 宽屏终端坞状态（上源码/叠放终端 + 下左垂直菜单与右无滚条横向终端）
	StackStyle                StackStyle               `json:"stackStyle,omitempty"`             // 终端叠放视觉风格：cascade | vertical | spine
	TerminalTarget            string                   `json:"terminalTarget,omitempty"`         // win | wsl:<distro>
	ShowAllTerminals          bool                     `json:"showAllTerminals,omitempty"`
	ShowHiddenFiles           bool                     `json:"showHiddenFiles,omitempty"`
	ShowGitDir                bool                     `json:"showGitDir,omitempty"`
	ShowHiddenInitialized     bool                     `json:"showHiddenInitialized,omitempty"`
	ScenePresets              []ScenePreset            `json:"scenePresets,omitempty"`
	FolderTemplates           []FolderTermTemplate     `json:"folderTemplates,omitempty"`
	SavedTerminals            []PersistedWorkspaceTerm `json:"savedTerminals,omitempty"`
	WorkspaceActiveTerms      map[string]string        `json:"workspaceActiveTerms,omitempty"`
}

// FolderTermTemplateItem 描述单目录多终端编排模板中的单个终端角色条目。
type FolderTermTemplateItem struct {
	Title      string `json:"title,omitempty"`
	AgentID    string `json:"agentId,omitempty"`    // shell | claude | codex | gemini | agy | opencode
	Target     string `json:"target,omitempty"`     // win | wsl | wsl:<distro>
	SubDir     string `json:"subDir,omitempty"`     // 相对项目根目录的子目录路径（空表示根目录）
	Command    string `json:"command,omitempty"`    // 可选自定义启动命令
	DockZone   string `json:"dockZone,omitempty"`   // "" | "top" | "top:<idx>" | "bottom" | "bottom:<idx>"
	StackGroup string `json:"stackGroup,omitempty"` // 可选画布叠放组
}

// FolderTermTemplate 描述某个项目目录可一键复现的多终端编排模板（例如 3 个 Agent + 2 个 Dev Server）。
type FolderTermTemplate struct {
	ID         string                   `json:"id"`
	Name       string                   `json:"name"`
	FolderPath string                   `json:"folderPath,omitempty"`
	CreatedAt  string                   `json:"createdAt,omitempty"`
	Items      []FolderTermTemplateItem `json:"items,omitempty"`
}

// WorkspacePaneLaunch contains no environment values or profile arguments.
type WorkspacePaneLaunch struct {
	ProfileHash     string `json:"profileHash,omitempty"`
	Target          string `json:"target,omitempty"`
	User            string `json:"user,omitempty"`
	Running         bool   `json:"running,omitempty"`
	ManualOnly      bool   `json:"manualOnly,omitempty"`
	Elevated        bool   `json:"elevated,omitempty"`
	SanitizeEnv     bool   `json:"sanitizeEnv,omitempty"`
	SanitizeAgentID string `json:"sanitizeAgentId,omitempty"`
	StrictWorkDir   bool   `json:"strictWorkDir,omitempty"`
	ExitOnComplete  bool   `json:"exitOnComplete,omitempty"`
	ShellScrub      bool   `json:"shellScrub,omitempty"`
}

// PersistedWorkspacePane 记录工作台多终端会话内单个分屏窗格的独立 Profile、目录与窗口历史。
type PersistedWorkspacePane struct {
	Launch         *WorkspacePaneLaunch `json:"launch,omitempty"`
	PaneID         string               `json:"paneId,omitempty"`
	ProfileID      string               `json:"profileId,omitempty"`
	Program        string               `json:"program,omitempty"`
	WorkDir        string               `json:"workDir,omitempty"`
	Title          string               `json:"title,omitempty"`
	Command        string               `json:"command,omitempty"`
	Elevated       bool                 `json:"elevated,omitempty"`
	RestoredTail   []string             `json:"restoredTail,omitempty"`
	RecentCommands []string             `json:"recentCommands,omitempty"`
}

// PersistedWorkspaceTerm 描述单个工作台终端卡片（及其内部分屏拓扑）的持久化恢复快照。
type PersistedWorkspaceTerm struct {
	Launch          *WorkspacePaneLaunch     `json:"launch,omitempty"`
	WorkspaceID     string                   `json:"workspaceId,omitempty"`
	SessionID       string                   `json:"sessionId,omitempty"`
	FolderID        string                   `json:"folderId,omitempty"`
	FolderPath      string                   `json:"folderPath,omitempty"`
	WorkDir         string                   `json:"workDir,omitempty"`
	Title           string                   `json:"title,omitempty"`
	CustomTitle     string                   `json:"customTitle,omitempty"`
	AgentID         string                   `json:"agentId,omitempty"`
	Target          string                   `json:"target,omitempty"`
	Command         string                   `json:"command,omitempty"`
	ProfileID       string                   `json:"profileId,omitempty"`
	Program         string                   `json:"program,omitempty"`
	DockZone        string                   `json:"dockZone,omitempty"` // "" | "top" | "top:<idx>" | "bottom" | "bottom:<idx>"
	StackGroup      string                   `json:"stackGroup,omitempty"`
	CanvasX         float32                  `json:"canvasX,omitempty"`
	CanvasY         float32                  `json:"canvasY,omitempty"`
	CanvasW         float32                  `json:"canvasW,omitempty"`
	CanvasH         float32                  `json:"canvasH,omitempty"`
	WasActive       bool                     `json:"wasActive,omitempty"`
	ManualStartOnly bool                     `json:"manualStartOnly,omitempty"`
	RestoredTail    []string                 `json:"restoredTail,omitempty"`
	RecentCommands  []string                 `json:"recentCommands,omitempty"`
	ActivePaneID    string                   `json:"activePaneId,omitempty"`
	SplitRoot       *termkit.SplitNode       `json:"splitRoot,omitempty"`
	Panes           []PersistedWorkspacePane `json:"panes,omitempty"`
}

// SceneTermSpec 记录工作台场景快照中单个终端卡片的目录、Agent、目标环境及空间坐标/Dock 槽位
type SceneTermSpec struct {
	FolderPath string  `json:"folderPath,omitempty"`
	Title      string  `json:"title,omitempty"`
	AgentID    string  `json:"agentId,omitempty"`
	Target     string  `json:"target,omitempty"`     // "win" | "wsl" | "wsl:<distro>"
	StackGroup string  `json:"stackGroup,omitempty"` // "" | "wsl" | "win" | custom
	X          float32 `json:"x,omitempty"`
	Y          float32 `json:"y,omitempty"`
	W          float32 `json:"w,omitempty"`
	H          float32 `json:"h,omitempty"`
	DockZone   string  `json:"dockZone,omitempty"` // "" | "top" | "top:<idx>" | "bottom" | "bottom:<idx>"
}

// ScenePreset 描述工作台可一键保存与恢复的完整布局与终端编排场景快照
type ScenePreset struct {
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	LayoutMode LayoutMode         `json:"layoutMode"`
	StackStyle StackStyle         `json:"stackStyle,omitempty"`
	CreatedAt  string             `json:"createdAt,omitempty"`
	FolderIDs  []string           `json:"folderIds,omitempty"`
	Canvas     SpatialCanvasState `json:"canvas,omitempty"`
	Dock       DockWorkspaceState `json:"dock,omitempty"`
	TermSpecs  []SceneTermSpec    `json:"termSpecs,omitempty"`
}

// DirEntry 描述文件树单层懒加载返回的子项
type DirEntry struct {
	Name      string
	Path      string
	Size      int64
	ModTimeNS int64
	Ext       string
	IsDir     bool
	Hidden    bool
}

// DirMeta 描述单层目录读取时顺带采集的项目特征元数据（零额外系统调用）
type DirMeta struct {
	HasGit           bool
	HasProjectMarker bool
}

// FileSearchHit 描述工作区快速找文件（Ctrl+P）的命中条目
type FileSearchHit struct {
	FolderID   string
	FolderName string
	RelPath    string
	AbsPath    string
	FileName   string
	Score      int
}

// ProjectQuickCommand 描述从 package.json / go.mod / Cargo.toml 自动识别的项目高频开发测试命令
type ProjectQuickCommand struct {
	Label     string
	Command   string
	Source    string // package.json | go.mod | cargo | pyproject
	PreferEnv string // win | wsl
}

// TextFileReadResult 描述安全读取源码文件的结果
type TextFileReadResult struct {
	Content          string
	Encoding         string // 规范化编码 ID，如 utf-8 / utf-8-bom / gb18030 / gbk / utf-16le / utf-16be
	Size             int64
	ModTime          time.Time
	TooLarge         bool
	IsBinary         bool
	TruncatedPreview bool
	PreviewMode      string // "" | "head" | "tail"
}

// DefaultState 返回默认采用「便当三联作战台」的工作台初始状态
func DefaultState() CodeWorkspaceState {
	return CodeWorkspaceState{
		Version:                1,
		FolderSortMode:         FolderSortManual,
		ExpandedDirs:           map[string]bool{},
		ContainerFolders:       map[string]bool{},
		ScopedSubDirs:          map[string]bool{},
		LayoutMode:             LayoutBento,
		EditorTabMode:          EditorTabHorizontal,
		EditorTabRailWidth:     204,
		SidebarWidth:           262,
		SplitPercent:           52,
		BentoRightSplitPercent: 52,
		StripWidths:            map[string]string{},
		Canvas: SpatialCanvasState{
			Zoom:             0.85,
			MinimapVisible:   true,
			CodeSplitPercent: 38,
		},
		Dock: DockWorkspaceState{
			TopMode:            "code",
			TopSplitPercent:    52,
			BottomScopeProject: true,
			ScopeInitialized:   true,
			MenuWidth:          DockMenuWidthDefault,
			TopDefault: TerminalLaunchPreset{
				Target:  "wsl",
				AgentID: "claude",
			},
			BottomDefault: TerminalLaunchPreset{
				Target:  "win",
				AgentID: "shell",
			},
		},
		StackStyle:            StackStyleCascade,
		TerminalTarget:        "win",
		ShowHiddenFiles:       true,
		ShowGitDir:            false,
		ShowHiddenInitialized: true,
	}
}

// Normalize 规范化工作台状态中的默认范围与空 map
func (s *CodeWorkspaceState) Normalize() {
	if s.Version <= 0 {
		s.Version = 1
	}
	if s.ExpandedDirs == nil {
		s.ExpandedDirs = map[string]bool{}
	}
	if s.ContainerFolders == nil {
		s.ContainerFolders = map[string]bool{}
	}
	if s.ScopedSubDirs == nil {
		s.ScopedSubDirs = map[string]bool{}
	}
	if s.Bookmarks == nil {
		s.Bookmarks = map[string][]int{}
	}
	switch s.EditorLineNumbers {
	case "", "on", "relative", "off":
	default:
		s.EditorLineNumbers = ""
	}
	switch s.EditorWhitespace {
	case "", "selection", "all", "trailing", "none", "boundary":
	default:
		s.EditorWhitespace = ""
	}
	if len(s.RecentFiles) > 50 {
		s.RecentFiles = s.RecentFiles[:50]
	}
	if s.StripWidths == nil {
		s.StripWidths = map[string]string{}
	}
	switch s.LayoutMode {
	case LayoutBento, LayoutCanvas, LayoutStrip, LayoutStage, LayoutMatrix, LayoutDock, LayoutSplitH, LayoutSplitV, LayoutCodeOnly, LayoutTermOnly:
	default:
		s.LayoutMode = LayoutBento
	}
	switch s.WorkbenchLayout {
	case LayoutBento, LayoutCanvas, LayoutStrip, LayoutStage, LayoutMatrix, LayoutDock, LayoutSplitH, LayoutSplitV, LayoutCodeOnly:
	default:
		s.WorkbenchLayout = ""
	}
	switch s.EditorTabMode {
	case EditorTabHorizontal, EditorTabVertical:
	default:
		s.EditorTabMode = EditorTabHorizontal
	}
	if s.EditorTabRailWidth <= 0 {
		s.EditorTabRailWidth = 204
	} else if s.EditorTabRailWidth < 156 {
		s.EditorTabRailWidth = 156
	} else if s.EditorTabRailWidth > 320 {
		s.EditorTabRailWidth = 320
	}
	if s.Canvas.Zoom < 0.25 || s.Canvas.Zoom > 1.50 {
		s.Canvas.Zoom = 0.85
	}
	if s.Canvas.CodeSplitPercent <= 0 {
		s.Canvas.CodeSplitPercent = 38
	} else if s.Canvas.CodeSplitPercent < 15 {
		s.Canvas.CodeSplitPercent = 15
	} else if s.Canvas.CodeSplitPercent > 75 {
		s.Canvas.CodeSplitPercent = 75
	}
	if s.Dock.TopMode != "stack" {
		s.Dock.TopMode = "code"
	}
	if !s.Dock.ScopeInitialized {
		s.Dock.ScopeInitialized = true
		s.Dock.BottomScopeProject = true
	}
	if !s.ShowHiddenInitialized {
		s.ShowHiddenInitialized = true
		s.ShowHiddenFiles = true
	}
	if !(s.Dock.TopSplitPercent > 0) {
		s.Dock.TopSplitPercent = 52
	} else if s.Dock.TopSplitPercent < 1 {
		s.Dock.TopSplitPercent = 1
	} else if s.Dock.TopSplitPercent > 99 {
		s.Dock.TopSplitPercent = 99
	}
	if s.Dock.MenuWidth <= 0 {
		s.Dock.MenuWidth = DockMenuWidthDefault
	} else if s.Dock.MenuWidth < DockMenuWidthMin {
		s.Dock.MenuWidth = DockMenuWidthMin
	} else if s.Dock.MenuWidth > DockMenuWidthMax {
		s.Dock.MenuWidth = DockMenuWidthMax
	}
	if s.Dock.TopDefault.Target == "" {
		s.Dock.TopDefault.Target = "wsl"
	}
	if s.Dock.TopDefault.AgentID == "" {
		s.Dock.TopDefault.AgentID = "claude"
	}
	if s.Dock.BottomDefault.Target == "" {
		s.Dock.BottomDefault.Target = "win"
	}
	if s.Dock.BottomDefault.AgentID == "" {
		s.Dock.BottomDefault.AgentID = "shell"
	}
	switch s.StackStyle {
	case StackStyleCascade, StackStyleVertical, StackStyleSpine:
	default:
		s.StackStyle = StackStyleCascade
	}
	if !s.Canvas.Initialized && len(s.Canvas.Zones) == 0 && len(s.Canvas.Windows) == 0 {
		s.Canvas.MinimapVisible = true
	}
	if s.SidebarWidth < 200 || s.SidebarWidth > 440 {
		s.SidebarWidth = 262
	}
	if s.SplitPercent <= 0 {
		s.SplitPercent = 52
	} else if s.SplitPercent < 15 {
		s.SplitPercent = 15
	} else if s.SplitPercent > 85 {
		s.SplitPercent = 85
	}
	if s.BentoRightSplitPercent <= 0 {
		s.BentoRightSplitPercent = 52
	} else if s.BentoRightSplitPercent < 15 {
		s.BentoRightSplitPercent = 15
	} else if s.BentoRightSplitPercent > 85 {
		s.BentoRightSplitPercent = 85
	}
	switch s.FolderSortMode {
	case FolderSortManual, FolderSortNameAsc, FolderSortNameDesc, FolderSortRecent, FolderSortPath:
	default:
		s.FolderSortMode = FolderSortManual
	}
	if s.TerminalTarget == "" {
		s.TerminalTarget = "win"
	}
	if s.MultiCursorModifier != "cmd" {
		s.MultiCursorModifier = "alt"
	}
	if s.LocalHistoryRetentionDays <= 0 {
		s.LocalHistoryRetentionDays = 30
	} else if s.LocalHistoryRetentionDays > 3650 {
		s.LocalHistoryRetentionDays = 3650
	}
	if s.LocalHistoryMaxEntries <= 0 {
		s.LocalHistoryMaxEntries = 50
	} else if s.LocalHistoryMaxEntries > 500 {
		s.LocalHistoryMaxEntries = 500
	}
	if len(s.ScenePresets) > 0 {
		valid := make([]ScenePreset, 0, len(s.ScenePresets))
		for _, p := range s.ScenePresets {
			if p.ID == "" && p.Name == "" {
				continue
			}
			switch p.LayoutMode {
			case LayoutBento, LayoutCanvas, LayoutStrip, LayoutStage, LayoutMatrix, LayoutDock, LayoutSplitH, LayoutSplitV, LayoutCodeOnly, LayoutTermOnly:
			default:
				p.LayoutMode = LayoutBento
			}
			switch p.StackStyle {
			case StackStyleCascade, StackStyleVertical, StackStyleSpine:
			default:
				p.StackStyle = StackStyleCascade
			}
			valid = append(valid, p)
		}
		s.ScenePresets = valid
	}
	for i := range s.Canvas.Zones {
		switch s.Canvas.Zones[i].StackGroupBy {
		case "env", "role", "subdir":
		default:
			s.Canvas.Zones[i].StackGroupBy = "env"
		}
	}
	if len(s.FolderTemplates) > 0 {
		validTpls := make([]FolderTermTemplate, 0, len(s.FolderTemplates))
		for _, tpl := range s.FolderTemplates {
			if tpl.ID == "" && tpl.Name == "" {
				continue
			}
			if len(tpl.Items) == 0 {
				continue
			}
			validTpls = append(validTpls, tpl)
		}
		s.FolderTemplates = validTpls
	}
}
