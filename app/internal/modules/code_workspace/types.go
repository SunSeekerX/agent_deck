package codews

import "time"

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

// CanvasZone 表示无限空间画布中某个项目的专属领地分区
type CanvasZone struct {
	FolderID  string  `json:"folderId"`
	Title     string  `json:"title"`
	X         float32 `json:"x"`
	Y         float32 `json:"y"`
	W         float32 `json:"w"`
	H         float32 `json:"h"`
	ColorTag  string  `json:"colorTag,omitempty"`  // blue | emerald | violet | amber | cyan
	StackMode string  `json:"stackMode,omitempty"` // stacked（默认垂直露标题叠放）| tiled（平铺展开）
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

// DockWorkspaceState 持久化「宽屏终端坞」模式的上下分屏比例、顶部视角与上下区独立默认启动预设
type DockWorkspaceState struct {
	TopMode         string               `json:"topMode,omitempty"`         // code | stack
	TopSplitPercent float32              `json:"topSplitPercent,omitempty"` // 上半区占比 25..78（默认 52）
	MenuWidth       float32              `json:"menuWidth,omitempty"`       // 底部左侧垂直菜单宽度（默认 228）
	TopDefault      TerminalLaunchPreset `json:"topDefault,omitempty"`      // 顶部叠放开发终端默认启动预设
	BottomDefault   TerminalLaunchPreset `json:"bottomDefault,omitempty"`   // 底部多终端坞默认启动预设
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

// WorkspaceFolder 表示左侧工作区树中的一个项目根目录（可来自 .deck_ws.json / .code-workspace 或手动添加）
type WorkspaceFolder struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Path          string `json:"path"`
	Source        string `json:"source,omitempty"`        // manual | deck_workspace | vscode_workspace | imported
	WorkspaceFile string `json:"workspaceFile,omitempty"` // 来源工作区文件路径
	Pinned        bool   `json:"pinned,omitempty"`
	LastOpenedAt  string `json:"lastOpenedAt,omitempty"`
}

// CodeWorkspaceState 保存用户代码工作台的完整持久化状态，下次打开无缝恢复
type SourceDraft struct {
	Path        string    `json:"path"`
	Content     string    `json:"content"`
	BaseContent string    `json:"baseContent"`
	DiskLoaded  bool      `json:"diskLoaded"`
	ModTime     time.Time `json:"modTime"`
	Size        int64     `json:"size"`
}

type CodeWorkspaceState struct {
	SourceDrafts           []SourceDraft      `json:"sourceDrafts,omitempty"`
	Version                int                `json:"version"`
	ActiveWorkspaceFile    string             `json:"activeWorkspaceFile,omitempty"`
	ActiveWorkspaceName    string             `json:"activeWorkspaceName,omitempty"`
	RecentWorkspaces       []string           `json:"recentWorkspaces,omitempty"`
	FolderSortMode         FolderSortMode     `json:"folderSortMode,omitempty"`
	Folders                []WorkspaceFolder  `json:"folders,omitempty"`
	ActiveFolderID         string             `json:"activeFolderId,omitempty"`
	ExpandedDirs           map[string]bool    `json:"expandedDirs,omitempty"`
	OpenFiles              []string           `json:"openFiles,omitempty"`
	ActiveFilePath         string             `json:"activeFilePath,omitempty"`
	LayoutMode             LayoutMode         `json:"layoutMode,omitempty"`
	SidebarWidth           float32            `json:"sidebarWidth,omitempty"`
	SplitPercent           float32            `json:"splitPercent,omitempty"`
	BentoRightSplitPercent float32            `json:"bentoRightSplitPercent,omitempty"` // 便当模式右侧「上 WSL / 下 Win」分屏比例
	StageDockCollapsed     bool               `json:"stageDockCollapsed,omitempty"`     // 主舞台模式右侧实时雷达胶囊栈是否收起
	StripWidths            map[string]string  `json:"stripWidths,omitempty"`            // 横向流每列宽度 preset: narrow | normal | wide
	Canvas                 SpatialCanvasState `json:"canvas,omitempty"`                 // 无限空间画布状态（多项目分区、窗口坐标、视角缩放）
	Dock                   DockWorkspaceState `json:"dock,omitempty"`                   // 宽屏终端坞状态（上源码/叠放终端 + 下左垂直菜单与右无滚条横向终端）
	StackStyle             StackStyle         `json:"stackStyle,omitempty"`             // 终端叠放视觉风格：cascade | vertical | spine
	TerminalTarget         string             `json:"terminalTarget,omitempty"`         // win | wsl:<distro>
	ShowAllTerminals       bool               `json:"showAllTerminals,omitempty"`
	ShowHiddenFiles        bool               `json:"showHiddenFiles,omitempty"`
	ScenePresets           []ScenePreset      `json:"scenePresets,omitempty"`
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
	DockZone   string  `json:"dockZone,omitempty"` // "" | "top" | "top:<idx>" | "bottom"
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
	Name   string
	Path   string
	IsDir  bool
	Size   int64
	Ext    string
	Hidden bool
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
	Content  string
	Size     int64
	ModTime  time.Time
	TooLarge bool
	IsBinary bool
}

// DefaultState 返回默认采用「便当三联作战台」的工作台初始状态
func DefaultState() CodeWorkspaceState {
	return CodeWorkspaceState{
		Version:                1,
		FolderSortMode:         FolderSortManual,
		ExpandedDirs:           map[string]bool{},
		LayoutMode:             LayoutBento,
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
			TopMode:         "code",
			TopSplitPercent: 52,
			MenuWidth:       228,
			TopDefault: TerminalLaunchPreset{
				Target:  "wsl",
				AgentID: "claude",
			},
			BottomDefault: TerminalLaunchPreset{
				Target:  "win",
				AgentID: "shell",
			},
		},
		StackStyle:     StackStyleCascade,
		TerminalTarget: "win",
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
	if s.StripWidths == nil {
		s.StripWidths = map[string]string{}
	}
	switch s.LayoutMode {
	case LayoutBento, LayoutCanvas, LayoutStrip, LayoutStage, LayoutMatrix, LayoutDock, LayoutSplitH, LayoutSplitV, LayoutCodeOnly, LayoutTermOnly:
	default:
		s.LayoutMode = LayoutBento
	}
	if s.Canvas.Zoom < 0.25 || s.Canvas.Zoom > 1.50 {
		s.Canvas.Zoom = 0.85
	}
	if s.Canvas.CodeSplitPercent < 22 || s.Canvas.CodeSplitPercent > 65 {
		s.Canvas.CodeSplitPercent = 38
	}
	if s.Dock.TopMode != "stack" {
		s.Dock.TopMode = "code"
	}
	if s.Dock.TopSplitPercent < 25 || s.Dock.TopSplitPercent > 78 {
		s.Dock.TopSplitPercent = 52
	}
	if s.Dock.MenuWidth < 180 || s.Dock.MenuWidth > 320 {
		s.Dock.MenuWidth = 228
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
	if s.SplitPercent < 20 || s.SplitPercent > 80 {
		s.SplitPercent = 52
	}
	if s.BentoRightSplitPercent < 20 || s.BentoRightSplitPercent > 80 {
		s.BentoRightSplitPercent = 52
	}
	switch s.FolderSortMode {
	case FolderSortManual, FolderSortNameAsc, FolderSortNameDesc, FolderSortRecent, FolderSortPath:
	default:
		s.FolderSortMode = FolderSortManual
	}
	if s.TerminalTarget == "" {
		s.TerminalTarget = "win"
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
}
