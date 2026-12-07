package ui

import (
	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/drivers/terminal/emu"
	"context"
	"time"
)

// sshTreeDragPayload 描述 SSH 会话树中的拖拽节点载荷（支持文件夹套文件夹、同级排序、跨目录移动及拖到右侧画布定向分屏）
type sshTreeDragPayload struct {
	Kind string // "folder" | "host"
	ID   string
}

// sshWorkspaceTabDrag 描述右侧顶层终端工作区标签页拖拽重排载荷
type sshWorkspaceTabDrag struct {
	WorkspaceID string
}

// sshMacroModalState 管理终端自动化宏库、录制预览与编辑弹窗状态
type sshMacroModalState struct {
	Open        bool
	Tab         int // 0=宏列表, 1=新建/编辑宏
	EditID      string
	Name        string
	Category    string
	Description string
	StepsText   string // 简易编辑区（每行一条：TEXT:cmd | KEY:ctrl+c | WAIT:Opt>:5000 | DELAY:300）
	Steps       []sshcore.MacroStep
	ErrMsg      string
	RunningID   string
	StatusMsg   string
}

// sshHighlightRulesModalState 管理自定义日志语法高亮规则与场景模板弹窗
type sshHighlightRulesModalState struct {
	Open     bool
	EditID   string
	Profile  string
	Name     string
	Pattern  string
	ColorHex string
	BgHex    string
	Bold     bool
	ErrMsg   string
}

// sshMultilinePasteModalState 管理多行文本粘贴安全预览弹窗（支持普通粘贴、逐行慢速粘贴、合并单行）
type sshMultilinePasteModalState struct {
	Open      bool
	TabID     string
	Text      string
	LineCount int
	DelayMs   int
}

// sshWatchModalState 管理单个终端的输出静默与关键词监控提醒弹窗
type sshWatchModalState struct {
	Open          bool
	TabID         string
	Enabled       bool
	SilenceSecTxt string
	Pattern       string
	NotifyOnce    bool
	ErrMsg        string
}

// sshSFTPSearchModalState 管理远端 SFTP 文件名/内容搜索弹窗
type sshSFTPSearchModalState struct {
	Open          bool
	HostID        string
	RootDir       string
	Query         string
	SearchContent bool
	Loading       bool
	ErrMsg        string
	Hits          []sftpRemoteSearchHit
}

// sshSFTPTailModalState 管理远端大日志实时 Tail 预览弹窗
type sshSFTPTailModalState struct {
	Open       bool
	HostID     string
	RemotePath string
	Lines      int
	Following  bool
	Loading    bool
	Content    string
	ErrMsg     string
	Stream     *sftpTailStream
}

// sshSFTPDiffModalState 管理目录增量对比同步与两文件 Unified Diff 对比弹窗
type sshSFTPDiffModalState struct {
	Open       bool
	Mode       string // "dir" | "file"
	HostID     string
	LocalPath  string
	RemotePath string
	RightHost  string
	RightPath  string
	Loading    bool
	ErrMsg     string
	DirItems   []sftpDirDiffItem
	DiffLines  []sftpDiffLine
	UnifiedTxt string
	OldLabel   string
	NewLabel   string
}

// sshExtEditConflictModalState 管理外部编辑器热同步检测到远端并发修改时的保守冲突弹窗
type sshExtEditConflictModalState struct {
	Open     bool
	Conflict sftpExternalEditConflict
	Busy     bool
	ErrMsg   string
}

// sshClusterModalState 管理文件夹级多机并发执行（Cluster Runner）弹窗
type sshClusterModalState struct {
	Open           bool
	FolderID       string
	FolderLabel    string
	Targets        []sshcore.HostProfile
	Command        string
	TimeoutSecTxt  string
	ConcurrencyTxt string
	CanaryMode     bool
	GroupedView    bool
	Running        bool
	Cancel         context.CancelFunc
	Results        []sshcore.ClusterHostResult
	Summary        sshcore.ClusterPhasedSummary
	ExpandedHostID string
	ErrMsg         string
}

// sshHTTPShareModalState 管理便携临时静态 HTTP 文件分享弹窗（默认随机令牌 + 30 分钟自动停服）
type sshHTTPShareModalState struct {
	Open      bool
	LocalPath string
	BindLAN   bool
	PortTxt   string
	TTLMinTxt string
	Status    sshcore.HTTPShareStatus
	ErrMsg    string
}

// sshVaultLockModalState 管理主密码设置、修改、移除与解锁弹窗
type sshVaultLockModalState struct {
	Open        bool
	Mode        string // "unlock" | "setup" | "change" | "disable"
	Password    string
	OldPassword string
	ConfirmPass string
	IdleMinTxt  string
	ErrMsg      string
}

// sshRevProxyModalState 管理一键反向代理注入弹窗
type sshRevProxyModalState struct {
	Open           bool
	HostID         string
	LocalProxyAddr string
	AutoInject     bool
	ErrMsg         string
}

// sshTabRenameModalState 管理工作区标签重命名与自定义标签颜色弹窗
type sshTabRenameModalState struct {
	Open        bool
	WorkspaceID string
	Title       string
	Color       string
}

// sshAICopilotModalState 管理 AI 终端运维副驾（报错一键诊断 + # 自然语言生成命令且强制过高危护栏）
type sshAICopilotModalState struct {
	Open             bool
	Mode             string // "diagnose" | "generate"
	HostID           string
	HostName         string
	OSFamily         string
	CWD              string
	ContextSnippet   string
	PromptInput      string
	Loading          bool
	Cancel           context.CancelFunc
	AnswerMarkdown   string
	GeneratedCommand string
	DangerMatch      sshcore.DangerRuleMatch
	IsDangerous      bool
	UsedModel        string
	ErrMsg           string
}

// sshLogSearchHit 表示来自五层存储混合搜索引擎（FTS5 + Zvec）的 SSH 历史日志命中
type sshLogSearchHit struct {
	Key       string
	HostID    string
	HostName  string
	Title     string
	Summary   string
	MatchKind string
	Score     float64
}

// sshMoveTargetModalState 支持把主机（单个或多选）或文件夹一键移动到带完整面包屑的目标文件夹
type sshMoveTargetModalState struct {
	Open         bool
	Kind         string // "host" | "hosts_batch" | "folder"
	SourceID     string
	SourceIDs    []string
	SourceLabel  string
	TargetFolder string
	ExcludeSet   map[string]bool
}

// sshSFTPBookmarkModalState 支持收藏当前远端目录为 SFTP 书签
type sshSFTPBookmarkModalState struct {
	Open       bool
	HostID     string
	Name       string
	RemotePath string
	ErrMsg     string
}

// sshZmodemNotice 记录终端 Zmodem 传输状态横幅
type sshZmodemNotice struct {
	Active    bool
	Direction string // "upload" | "download"
	FileName  string
	Done      int64
	Total     int64
	UpdatedAt time.Time
}

// sshTermSearchOpts 保存终端搜索栏的增强开关（正则 / 大小写 / 全词）
type sshTermSearchOpts struct {
	Regex         bool
	CaseSensitive bool
	WholeWord     bool
}

// sshTabWatchPreset 辅助保留单个终端的静默/关键词监控配置
type sshTabWatchState struct {
	Config termemu.OutputWatchConfig
}
