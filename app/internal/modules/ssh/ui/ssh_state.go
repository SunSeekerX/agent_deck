package ui

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	sshcore "agent_deck/internal/drivers/ssh"
	termemu "agent_deck/internal/drivers/terminal/emu"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/google/uuid"
)

// sshSplitDir 标识递归二叉分屏树的切分方向
type sshSplitDir string

const (
	splitHorizontal sshSplitDir = "horizontal" // 左右分屏
	splitVertical   sshSplitDir = "vertical"   // 上下分屏
)

// sshPaneNode 递归描述单个标签页内部的分屏布局树（参考 NyaTerm WorkspacePaneNode）
type sshPaneNode struct {
	ID        string
	IsSplit   bool
	Direction sshSplitDir
	Ratio     float32 // 0..100，用于 ui.SplitPercent / ui.SplitVerticalPercent
	First     *sshPaneNode
	Second    *sshPaneNode
	TabID     string // 叶子节点绑定的终端实例 ID
}

// sshWorkspaceTab 表示右侧终端工作区的一个顶层标签页（其内部可任意水平/垂直分屏）
type sshWorkspaceTab struct {
	ID          string
	Title       string
	Color       string // "" | blue | green | amber | red | purple | cyan
	Locked      bool   // 锁定防误关
	ZoomedTabID string // 非空时临时最大化显示该窗格
	Root        *sshPaneNode
}

// sshTerminalTab 表示一个正在运行或已断开的终端实例（SSH / Serial / Telnet / Docker / K8s / 本地 ConPTY / WSL）
type sshTerminalTab struct {
	ID               string
	Kind             string // ssh | serial | telnet | docker | k8s | local | wsl
	Protocol         sshcore.HostProtocol
	Title            string
	HostID           string
	HostName         string
	Profile          *sshcore.HostProfile
	LocalOpts        *termemu.LocalShellOptions
	Lease            *sshcore.Lease
	serialStream     *sshcore.SerialStream
	session          *termemu.Session
	widget           *terminalWidgetState
	Connecting       bool
	Connected        bool
	UserClosed       bool
	ConnectSeq       uint64
	ConnectCancel    context.CancelFunc
	ReconnectAttempt int
	ReconnectCancel  context.CancelFunc
	HostKeyChanged   *sshcore.HostKeyChangedError
	StatusText       string
	CWD              string
	FollowSFTP       bool
	BroadcastMuted   bool
	ShowTimestamps   bool
	WatchCfg         termemu.OutputWatchConfig
	Zmodem           sshZmodemNotice
	MacroRunning     bool
	MacroCancel      context.CancelFunc
	inputLineBuf     string
	inputLineDirty   bool
	logArchived      bool
	windowCmdHistory []string
}

type sshHostModalState struct {
	Open                  bool
	EditID                string
	FolderID              string
	Name                  string
	Protocol              sshcore.HostProtocol
	Host                  string
	PortText              string
	User                  string
	AuthType              sshcore.AuthType
	Password              string
	KeyID                 string
	KeyPath               string
	Passphrase            string
	TOTPSecret            string
	EnvTier               string
	TagsText              string
	TmuxSession           string
	JumpHostID            string
	ProxyType             sshcore.ProxyType
	ProxyHost             string
	ProxyPortTxt          string
	ProxyUser             string
	ProxyPass             string
	ProxyCommand          string
	ShowAdvanced          bool
	KeepAliveTxt          string
	TimeoutTxt            string
	TermType              string
	ForwardAgent          bool
	EnableX11             bool
	EnvVars               string
	StartupCmd            string
	AutoMacroID           string
	FollowSFTP            bool
	Pinned                bool
	InheritFolderDefaults bool
	Color                 string
	// 非 SSH 协议表单字段
	SerialPort     string
	SerialBaudTxt  string
	SerialDataBits int
	SerialStopBits int
	SerialParity   string
	SerialFlow     string
	SerialHexView  bool
	RDPDomain      string
	RDPWidthTxt    string
	RDPHeightTxt   string
	RDPFullscreen  bool
	RDPDrive       bool
	RDPClipboard   bool
	RDPAdmin       bool
	ExecSSHHostID  string
	ExecContainer  string
	ExecNamespace  string
	ExecPod        string
	ExecKubeCtx    string
	ExecShell      string
	// 编辑态保留原元数据，防止保存时清零覆盖
	OrigSortOrder  int
	OrigOSFamily   string
	OrigLastUsedAt int64
	OrigCreatedAt  int64
	OrigKeyContent string
	Notes          string
	ErrMsg         string
	Testing        bool
	TestSeq        int
	TestCancel     context.CancelFunc
	TestResult     *sshcore.ConnectionTestResult
}

const sshStatsHistoryCap = 28

// sshHostHistory 记录单台远端主机的近期监控曲线，供底部 MobaXterm 风格动态监控栏实时绘制折线图
type sshHostHistory struct {
	CPU   []float32
	Mem   []float32
	NetRx []int64
	NetTx []int64
}

type sshFolderModalState struct {
	Open                bool
	EditID              string
	ParentID            string
	Name                string
	Color               string
	DefaultEnvTier      string
	DefaultUser         string
	DefaultJumpHostID   string
	DefaultKeyID        string
	DefaultProxyType    sshcore.ProxyType
	DefaultProxyHost    string
	DefaultProxyPortTxt string
	DefaultProxyUser    string
	DefaultProxyPass    string
	DefaultProxyCommand string
	ShowInherit         bool
	OrigSortOrder       int
	OrigExpanded        bool
	OrigCreatedAt       int64
	ErrMsg              string
}

type sshTunnelModalState struct {
	Open          bool
	HostID        string
	Name          string
	Mode          sshcore.TunnelMode
	BindHost      string
	ListenPortTxt string
	TargetHost    string
	TargetPortTxt string
	AutoStart     bool
	ErrMsg        string
}

type sshImportModalState struct {
	Open              bool
	FormatHint        sshcore.ImportFormat
	FilePath          string
	PasteBuf          *editor.Buffer
	PasteEditor       *editor.State
	ShowPasteEditor   bool
	Passphrase        string
	DuplicatePolicy   sshcore.DuplicatePolicy // skip | overwrite | keep_both
	EnabledProtocols  map[sshcore.HostProtocol]bool
	ProtoCounts       map[sshcore.HostProtocol]int
	FilterQuery       string
	PreviewRev        uint64
	cachedPrevPtr     *sshcore.ImportPreview
	cachedPrevLen     int
	cachedFilterRev   uint64
	cachedFilterQuery string
	cachedMatchedIdx  []int
	Parsing           bool
	Committing        bool
	ParseSeq          uint64
	CommitSeq         uint64
	Preview           *sshcore.ImportPreview
	EffectivePreview  *sshcore.ImportPreview
	Result            *sshcore.ImportResult
	StatusMsg         string
	ErrMsg            string
}

type sshExportModalState struct {
	Open           bool
	Format         sshcore.ExportFormat
	IncludeSecrets bool
	Passphrase     string
	ConfirmPass    string
	PreviewText    string
	PreviewResult  *sshcore.ExportResult
	ErrMsg         string
}

type sshSnippetModalState struct {
	Open      bool
	Name      string
	Category  string
	Command   string
	AutoEnter bool
	ErrMsg    string
}

// sshWorkspaceState 持有类 MobaXterm SSH/终端/SFTP/隧道/监控/广播工作台的全部运行时状态
type sshWorkspaceState struct {
	store         *sshcore.Store
	pool          *sshcore.Pool
	tunnels       *sshcore.TunnelManager
	sftpMgr       *sftpManager
	xferQueue     *sftpTransferQueue
	extEditMgr    *sftpExternalEditManager
	revProxyMgr   *sshcore.ReverseProxyManager
	httpShare     *sshcore.HTTPShareServer
	vaultLock     *sshcore.VaultLockManager
	sshCfgWatcher *sshcore.SSHConfigWatcher
	macroRecorder *sshcore.MacroRecorder

	folders       []sshcore.Folder
	hosts         []sshcore.HostProfile
	tunnelRules   []sshcore.TunnelRule
	snippets      []sshcore.QuickSnippet
	keys          []sshcore.SSHKeyRecord
	cmdHistory    []sshcore.CommandHistoryEntry
	historyTail   <-chan struct{}
	paletteSeq    uint64
	macros        []sshcore.MacroRecord
	sftpBookmarks []sshcore.SFTPBookmark
	hlRules       []sshcore.HighlightRule
	extSSHHosts   []sshcore.ExternalSSHConfigHost
	sharedCatalog *sshcore.SharedSessionCatalog
	serialPorts   []sshcore.SerialPortInfo

	folderExpanded       map[string]bool
	selectedHostID       string
	selectedHostIDs      map[string]bool
	selectedFolderIDs    map[string]bool
	multiSelectMode      bool
	selectionRev         uint64
	lastClickedHostID    string
	treeFilter           string
	treeQuickFilter      string // all | online | pinned | prod
	treeSortMode         sshcore.TreeSortMode
	inlineRenameFolderID string
	inlineRenameText     string
	favoritesExpanded    bool
	recentExpanded       bool
	extSSHExpanded       bool
	sharedExpanded       bool
	dragHoverFolderID    string
	dragHoverSince       time.Time
	isDraggingTree       bool

	leftPanelTab     int // 0=会话树, 1=SFTP 随动, 2=端口转发, 3=监控与远端 Agent
	leftWidth        float32
	leftCollapsed    bool
	quickConnectText string
	activeHostIDs    map[string]bool

	workspaces   []*sshWorkspaceTab
	activeWSID   string
	focusedTabID string
	tabs         map[string]*sshTerminalTab

	// MultiExec 多终端同步广播
	broadcastEnabled bool
	broadcastAll     bool
	broadcastMembers map[string]bool
	broadcastDraft   string

	// 批量连接限流测试与回调钩子（生产态默认走 ws.pool.Acquire）
	batchDialFn        func(ctx context.Context, h sshcore.HostProfile) (*sshcore.Lease, error)
	onBatchConnectDone func(summary sshcore.BatchConnectSummary)

	// SFTP 随动侧栏
	sftpHostID       string
	sftpPath         string
	sftpPathInput    string
	sftpEntries      []sftpEntry
	sftpLoading      bool
	sftpErr          string
	sftpFollow       bool
	sftpSelectedPath string
	sftpNewDirName   string
	sftpFilter       string
	sftpShowHidden   bool
	sftpSortBy       string // name | size | mtime
	sftpTransfers    []sftpTransferItem
	extEditSessions  []sftpExternalEditSession
	availExtEditors  []sftpExternalEditorOption

	// 演示模式隔离 SFTP 内存存储
	demoSFTPDirs  map[string][]sftpEntry
	demoSFTPFiles map[string]string
	demoTunnelsOn map[string]bool

	// 远端资源监控与远端 Agent 环境联动
	statsByHost  map[string]sshcore.RemoteStats
	statsHistory map[string]*sshHostHistory
	statsLoading map[string]bool
	remoteSynced map[string]bool

	// 主机连接测试与批量测速缓存
	testResults    map[string]sshcore.ConnectionTestResult
	hostLabels     map[string]string
	knownHostsLoad uistore.LatestRunner
	testingHost    map[string]bool
	batchTesting   bool

	// 终端内搜索条（支持正则/大小写/全词/导出命中行）
	searchOpen    bool
	searchQuery   string
	searchInput   *ui.TextInputElement
	searchOpts    sshTermSearchOpts
	searchErrText string
	searchGen     atomic.Uint64

	// 高亮规则版本与签名缓存（消除逐帧签名计算）
	hlRulesRev         uint64
	cachedHLSigProfile string
	cachedHLSigRev     uint64
	cachedHLSig        string

	// 会话树与快捷命令 revision 缓存
	treeRev             uint64
	expandedRev         uint64
	snippetsRev         uint64
	snippetHasParamsRev uint64
	snippetHasParams    []bool
	treeCache           sshTreeViewModelCache

	// 嵌入式 SFTP 文件列表 revision 缓存
	sftpEntriesRev uint64
	sftpListCache  sshSFTPListCache

	// FTS5 SSH 历史日志检索缓存（用于命令面板）
	logSearchHits  []sshLogSearchHit
	logSearchQuery string

	// 模态弹窗与专业运维抽屉
	hostModal            sshHostModalState
	folderModal          sshFolderModalState
	tunnelModal          sshTunnelModalState
	importParseSeq       uint64
	importCommitSeq      uint64
	importCommitActive   atomic.Bool
	importCommitWG       sync.WaitGroup
	importCommitMu       sync.Mutex
	importCommitCancel   context.CancelFunc
	importModal          sshImportModalState
	exportModal          sshExportModalState
	snippetModal         sshSnippetModalState
	settingsModalOpen    bool
	keyVaultModal        sshKeyVaultModalState
	authModalMu          sync.Mutex
	credPromptModal      sshCredPromptModalState
	challengeModal       sshChallengeModalState
	hostKeyModal         sshHostKeyConfirmModalState
	dangerModal          sshDangerGuardModalState
	snippetParamModal    sshSnippetParamModalState
	paletteModal         sshPaletteModalState
	sftpOpModal          sshSFTPOpModalState
	inspectDrawer        sshInspectDrawerState
	macroModal           sshMacroModalState
	hlRulesModal         sshHighlightRulesModalState
	multilinePasteModal  sshMultilinePasteModalState
	watchModal           sshWatchModalState
	sftpSearchModal      sshSFTPSearchModalState
	sftpTailModal        sshSFTPTailModalState
	sftpDiffModal        sshSFTPDiffModalState
	extEditConflictModal sshExtEditConflictModalState
	clusterModal         sshClusterModalState
	httpShareModal       sshHTTPShareModalState
	vaultLockModal       sshVaultLockModalState
	revProxyModal        sshRevProxyModalState
	tabRenameModal       sshTabRenameModalState
	aiCopilotModal       sshAICopilotModalState
	moveTargetModal      sshMoveTargetModalState
	sftpBookmarkModal    sshSFTPBookmarkModalState
}

func (a *Module) initSSHWorkspace() {
	initLeftW := float32(296)
	if !i18n.IsCJK(i18n.Active()) {
		initLeftW = 312
	}
	ws := &sshWorkspaceState{
		folderExpanded:    map[string]bool{},
		selectedHostIDs:   map[string]bool{},
		selectedFolderIDs: map[string]bool{},
		treeQuickFilter:   "all",
		treeSortMode:      sshcore.TreeSortMode(firstNonEmpty(a.sshCfg.TreeSortMode, "manual")),
		favoritesExpanded: true,
		recentExpanded:    false,
		extSSHExpanded:    false,
		sharedExpanded:    false,
		leftWidth:         initLeftW,
		activeHostIDs:     map[string]bool{},
		tabs:              map[string]*sshTerminalTab{},
		broadcastAll:      true,
		broadcastMembers:  map[string]bool{},
		sftpFollow:        a.sshCfg.AutoFollowSFTP,
		sftpShowHidden:    true,
		sftpSortBy:        "name",
		statsByHost:       map[string]sshcore.RemoteStats{},
		statsHistory:      map[string]*sshHostHistory{},
		statsLoading:      map[string]bool{},
		remoteSynced:      map[string]bool{},
		testResults:       map[string]sshcore.ConnectionTestResult{},
		hostLabels:        map[string]string{},
		testingHost:       map[string]bool{},
		demoSFTPDirs:      map[string][]sftpEntry{},
		demoSFTPFiles:     map[string]string{},
		demoTunnelsOn:     map[string]bool{},
		extEditMgr:        sftpNewExternalEditManager(),
		revProxyMgr:       sshcore.NewReverseProxyManager(),
		httpShare:         sshcore.NewHTTPShareServer(),
		macroRecorder:     sshcore.NewMacroRecorder(),
		sshCfgWatcher:     sshcore.NewSSHConfigWatcher(""),
	}
	a.sshWS = ws

	if a.isDemo() {
		ws.vaultLock = sshcore.NewVaultLockManager(nil)
		a.loadDemoSSHWorkspace()
		return
	}

	var st *sshcore.Store
	if h := a.hub(); h != nil && h.Core != nil && h.Core.DB() != nil {
		if attached, err := sshcore.AttachDB(h.Core.DB()); err == nil {
			st = attached
		}
	}
	// 当宿主处于只读降级态时，严禁静默回退到另一套独立的 ssh_vault.db，防止数据分裂。
	if st == nil && a.isWritable() && a.dataDir() != "" {
		if opened, err := sshcore.OpenStore(filepath.Join(a.dataDir(), "ssh_vault.db")); err == nil {
			st = opened
		}
	}
	if st == nil && a.isWritable() {
		st, _ = sshcore.OpenStore(":memory:")
	}

	ws.store = st
	ws.pool = sshcore.NewPool(st)
	ws.tunnels = sshcore.NewTunnelManager(ws.pool)
	ws.sftpMgr = sftpNewManager()
	ws.xferQueue = sftpNewTransferQueue(ws.sftpMgr, 3)
	ws.xferQueue.SetDefaultOptions(sftpTransferOptions{
		Conflict:       sftpConflictPolicy(firstNonEmpty(a.sshCfg.SFTPConflictPolicy, "overwrite")),
		Resume:         a.sshCfg.SFTPResumeEnabled,
		PackSmallFiles: a.sshCfg.SFTPPackSmallFiles,
		PackThreshold:  sftpDefaultPackThreshold,
	})
	ws.vaultLock = sshcore.NewVaultLockManager(st)

	ws.pool.SetStateHook(func(hostID string, connected bool, err error) {
		a.updateUI(func() {
			if connected {
				ws.activeHostIDs[hostID] = true
			} else {
				delete(ws.activeHostIDs, hostID)
				if err != nil {
					a.pushToast(i18n.T("t_ssh_toast_disconnected"), a.sshConnectionError(err), "warning")
				}
			}
			ws.treeRev++
			a.syncTickAtomics()
		})
	})
	ws.pool.SetChallengeHandler(a.handlePoolAuthChallenge)
	ws.pool.SetCredentialPromptHandler(a.handlePoolCredentialPrompt)
	ws.pool.SetCredentialSaveHandler(a.handlePoolCredentialSaved)
	ws.pool.SetHostKeyConfirmHandler(a.sshCfg.ConfirmUnknownHostKey, a.handlePoolHostKeyConfirm)
	ws.pool.SetKnownHostChangedHook(func(hostAddr string) {
		a.updateUI(func() {
			if a.sshWS != ws {
				return
			}
			a.clearHostKeyMismatchState(hostAddr)
		})
	})
	ws.xferQueue.SetChangeHook(func() {
		snap := ws.xferQueue.Snapshot()
		a.updateUI(func() {
			ws.sftpTransfers = snap
			a.bumpSFTP()
		})
	})

	a.reloadSSHStoreLocked()
	a.syncTickAtomics()
	// 后台轻量探测本机 ~/.ssh/config、团队共享清单与外部编辑器（零阻塞启动）
	go func() {
		editors := sftpDetectAvailableExternalEditors()
		var extHosts []sshcore.ExternalSSHConfigHost
		if a.sshCfg.WatchLocalSSHConfig && ws.sshCfgWatcher != nil {
			extHosts, _, _ = ws.sshCfgWatcher.RefreshIfChanged()
		}
		var sharedCat *sshcore.SharedSessionCatalog
		if sp := strings.TrimSpace(a.sshCfg.SharedSessionsPath); sp != "" {
			sharedCat, _ = sshcore.LoadSharedSessionsFile(sp)
		}
		ports := sshcore.ListSerialPorts()
		a.updateUI(func() {
			if a.sshWS != ws {
				return
			}
			ws.availExtEditors = editors
			ws.extSSHHosts = extHosts
			ws.sharedCatalog = sharedCat
			ws.serialPorts = ports
			ws.treeRev++
		})
	}()
}

func (a *Module) sshStorageReadOnlyErr() string {
	if a.isDemo() {
		return ""
	}
	if !a.isWritable() {
		return "storage is read-only"
	}
	if a.sshWS == nil || a.sshWS.store == nil {
		return "SSH storage is unavailable"
	}
	return ""
}

func (a *Module) reloadSSHStoreLocked() {
	ws := a.sshWS
	if ws == nil || ws.store == nil {
		return
	}
	// 全量刷新采用元数据只读接口（零 DPAPI LSASS RPC），明文凭据仅在建连/编辑/导出时按需解密
	if folders, err := ws.store.ListFoldersMeta(); err == nil {
		ws.folders = folders
		for _, f := range folders {
			ws.folderExpanded[f.ID] = f.Expanded
		}
	}
	if hosts, err := ws.store.ListHostsMeta(); err == nil {
		ws.hosts = hosts
		if ws.selectedHostID == "" && len(hosts) > 0 {
			ws.selectedHostID = hosts[0].ID
		}
	}
	if rules, err := ws.store.ListTunnels(); err == nil {
		ws.tunnelRules = rules
	}
	if snips, err := ws.store.ListSnippets(); err == nil {
		ws.snippets = snips
	}
	if keys, err := ws.store.ListKeysMeta(); err == nil {
		ws.keys = keys
	}
	if hist, err := ws.store.ListCommandHistory(150); err == nil {
		ws.cmdHistory = hist
	}
	if macros, err := ws.store.ListMacros(); err == nil {
		ws.macros = macros
	}
	if bms, err := ws.store.ListSFTPBookmarks(""); err == nil {
		ws.sftpBookmarks = bms
	}
	if hlRules, err := ws.store.ListHighlightRules(); err == nil {
		ws.hlRules = hlRules
	}
	ws.treeRev++
	ws.expandedRev++
	ws.snippetsRev++
	ws.hlRulesRev++
}

func (a *Module) reloadSSHHostsOnly() {
	ws := a.sshWS
	if ws == nil || ws.store == nil {
		return
	}
	if hosts, err := ws.store.ListHostsMeta(); err == nil {
		ws.hosts = hosts
		if ws.selectedHostID == "" && len(hosts) > 0 {
			ws.selectedHostID = hosts[0].ID
		}
		ws.treeRev++
	}
}

func (a *Module) reloadSSHFoldersOnly() {
	ws := a.sshWS
	if ws == nil || ws.store == nil {
		return
	}
	if folders, err := ws.store.ListFoldersMeta(); err == nil {
		ws.folders = folders
		for _, f := range folders {
			ws.folderExpanded[f.ID] = f.Expanded
		}
		ws.treeRev++
		ws.expandedRev++
	}
}

func (a *Module) reloadSSHHostsAndFoldersOnly() {
	ws := a.sshWS
	if ws == nil || ws.store == nil {
		return
	}
	if folders, err := ws.store.ListFoldersMeta(); err == nil {
		ws.folders = folders
		for _, f := range folders {
			ws.folderExpanded[f.ID] = f.Expanded
		}
	}
	if hosts, err := ws.store.ListHostsMeta(); err == nil {
		ws.hosts = hosts
		if ws.selectedHostID == "" && len(hosts) > 0 {
			ws.selectedHostID = hosts[0].ID
		}
	}
	ws.treeRev++
	ws.expandedRev++
}

func (a *Module) reloadSSHTunnelsOnly() {
	ws := a.sshWS
	if ws == nil || ws.store == nil {
		return
	}
	if rules, err := ws.store.ListTunnels(); err == nil {
		ws.tunnelRules = rules
	}
}

func (a *Module) reloadSSHSnippetsOnly() {
	ws := a.sshWS
	if ws == nil || ws.store == nil {
		return
	}
	if snips, err := ws.store.ListSnippets(); err == nil {
		ws.snippets = snips
		ws.snippetsRev++
	}
}

func (a *Module) reloadSSHKeysOnly() {
	ws := a.sshWS
	if ws == nil || ws.store == nil {
		return
	}
	if keys, err := ws.store.ListKeysMeta(); err == nil {
		ws.keys = keys
	}
}

func (a *Module) reloadSSHMacrosOnly() {
	ws := a.sshWS
	if ws == nil || ws.store == nil {
		return
	}
	if macros, err := ws.store.ListMacros(); err == nil {
		ws.macros = macros
	}
}

func (a *Module) reloadSSHSFTPBookmarksOnly() {
	ws := a.sshWS
	if ws == nil || ws.store == nil {
		return
	}
	if bms, err := ws.store.ListSFTPBookmarks(""); err == nil {
		ws.sftpBookmarks = bms
	}
}

func (a *Module) reloadSSHHighlightRulesOnly() {
	ws := a.sshWS
	if ws == nil || ws.store == nil {
		return
	}
	if hlRules, err := ws.store.ListHighlightRules(); err == nil {
		ws.hlRules = hlRules
		ws.hlRulesRev++
	}
}

// hydrateHostOnly 按需从 SQLite 解密单台主机敏感字段，绝不回写明文到 ws.hosts 列表缓存。
func (a *Module) hydrateHostOnly(h sshcore.HostProfile) sshcore.HostProfile {
	if h.SecretsLoaded || a.isDemo() || a.sshWS == nil || a.sshWS.store == nil || strings.TrimSpace(h.ID) == "" {
		return h
	}
	if !h.HasPassword && !h.HasKeyContent && !h.HasPassphrase && !h.HasTOTPSecret && !h.HasProxyPass {
		h.SecretsLoaded = true
		return h
	}
	if full, ok, err := a.sshWS.store.GetHostWithSecrets(h.ID); err == nil && ok {
		if h.Password == "" {
			h.Password = full.Password
		}
		if h.KeyContent == "" {
			h.KeyContent = full.KeyContent
		}
		if h.Passphrase == "" {
			h.Passphrase = full.Passphrase
		}
		if h.TOTPSecret == "" {
			h.TOTPSecret = full.TOTPSecret
		}
		if h.ProxyPass == "" && h.InheritedProxyFolderID == "" {
			h.ProxyPass = full.ProxyPass
		}
		h.SecretsLoaded = true
	}
	return h
}

// hydrateFolderOnly 按需从 SQLite 解密单个文件夹的默认代理口令，绝不回写明文到 ws.folders。
func (a *Module) hydrateFolderOnly(f sshcore.Folder) sshcore.Folder {
	if f.SecretsLoaded || !f.HasDefaultProxyPass || a.isDemo() || a.sshWS == nil || a.sshWS.store == nil || strings.TrimSpace(f.ID) == "" {
		return f
	}
	if full, ok, err := a.sshWS.store.GetFolderWithSecrets(f.ID); err == nil && ok {
		f.DefaultProxyPass = full.DefaultProxyPass
		f.SecretsLoaded = true
	}
	return f
}

// resolveEffectiveHostWithSecrets 解析文件夹继承，且仅对当前主机与实际提供代理口令的祖先文件夹按需解密。
func (a *Module) resolveEffectiveHostWithSecrets(h sshcore.HostProfile, folders []sshcore.Folder) (sshcore.HostProfile, sshcore.HostInheritanceInfo) {
	h = a.hydrateHostOnly(h)
	if h.InheritedProxyFolderID != "" && h.ProxyPass == "" && a.sshWS != nil && a.sshWS.store != nil {
		if folder, ok, err := a.sshWS.store.GetFolderWithSecrets(h.InheritedProxyFolderID); err == nil && ok {
			h.ProxyPass = folder.DefaultProxyPass
		}
	}
	if !h.InheritFolderDefaults || strings.TrimSpace(h.FolderID) == "" || len(folders) == 0 {
		return h, sshcore.HostInheritanceInfo{}
	}
	byID := make(map[string]sshcore.Folder, len(folders))
	for _, f := range folders {
		byID[f.ID] = f
	}
	if !a.isDemo() && a.sshWS != nil && a.sshWS.store != nil && (h.ProxyType == "" || h.ProxyType == sshcore.ProxyNone) {
		seen := make(map[string]bool, 8)
		curID := strings.TrimSpace(h.FolderID)
		for hops := 0; curID != "" && hops <= len(byID); hops++ {
			if seen[curID] {
				break
			}
			seen[curID] = true
			f, ok := byID[curID]
			if !ok {
				break
			}
			if f.DefaultProxyType != "" && f.DefaultProxyType != sshcore.ProxyNone {
				if f.HasDefaultProxyPass && !f.SecretsLoaded {
					byID[f.ID] = a.hydrateFolderOnly(f)
				}
				break
			}
			curID = strings.TrimSpace(f.ParentID)
		}
	}
	return sshcore.ResolveEffectiveHostWithMap(h, byID)
}

func (a *Module) activeSSHHostCount() int {
	if a.sshWS == nil {
		return 0
	}
	return len(a.sshWS.activeHostIDs)
}

func (a *Module) activeSSHTabCount() int {
	if a.sshWS == nil {
		return 0
	}
	n := 0
	for _, t := range a.sshWS.tabs {
		if t.Connected {
			n++
		}
	}
	return n
}

func (a *Module) deleteSSHHost(hostID string) {
	ws := a.sshWS
	if ws == nil || hostID == "" {
		return
	}
	if a.isDemo() {
		next := make([]sshcore.HostProfile, 0, len(ws.hosts))
		for _, h := range ws.hosts {
			if h.ID != hostID {
				next = append(next, h)
			}
		}
		ws.hosts = next
		delete(ws.activeHostIDs, hostID)
		ws.treeRev++
		if ws.selectedHostID == hostID {
			ws.selectedHostID = ""
		}
		a.pushToast(i18n.T("t_ssh_toast_host_deleted_demo"), "", "info")
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		a.pushToast(i18n.T("t_ssh_toast_host_delete_failed"), ro, "error")
		return
	}
	if ws.store != nil {
		if err := ws.store.DeleteHost(hostID); err != nil {
			a.pushToast(i18n.T("t_ssh_toast_host_delete_failed"), i18n.FormatError(err), "error")
			return
		}
	}
	a.reloadSSHHostsOnly()
	a.reloadSSHTunnelsOnly()
	a.pushToast(i18n.T("t_ssh_toast_host_deleted"), "", "info")
}

func (a *Module) deleteSSHFolder(folderID string) {
	ws := a.sshWS
	if ws == nil || folderID == "" {
		return
	}
	if a.isDemo() {
		ws.folders, ws.hosts = sshcore.DeleteFolderMemory(ws.folders, ws.hosts, folderID)
		delete(ws.folderExpanded, folderID)
		ws.treeRev++
		ws.expandedRev++
		a.pushToast(i18n.T("t_ssh_toast_folder_deleted_demo"), "", "info")
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		a.pushToast(i18n.T("t_ssh_toast_folder_delete_failed"), ro, "error")
		return
	}
	if ws.store != nil {
		if err := ws.store.DeleteFolder(folderID); err != nil {
			a.pushToast(i18n.T("t_ssh_toast_folder_delete_failed"), i18n.FormatError(err), "error")
			return
		}
	}
	a.reloadSSHHostsAndFoldersOnly()
	a.pushToast(i18n.T("t_ssh_toast_folder_deleted"), "", "info")
}

func (a *Module) deleteSSHTunnel(ruleID string) {
	ws := a.sshWS
	if ws == nil || ruleID == "" {
		return
	}
	if a.isDemo() {
		delete(ws.demoTunnelsOn, ruleID)
		next := make([]sshcore.TunnelRule, 0, len(ws.tunnelRules))
		for _, r := range ws.tunnelRules {
			if r.ID != ruleID {
				next = append(next, r)
			}
		}
		ws.tunnelRules = next
		a.pushToast(i18n.T("t_ssh_toast_tunnel_deleted_demo"), "", "info")
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		a.pushToast(i18n.T("t_ssh_toast_tunnel_delete_failed"), ro, "error")
		return
	}
	if ws.tunnels != nil {
		ws.tunnels.Stop(ruleID)
	}
	if ws.store != nil {
		if err := ws.store.DeleteTunnel(ruleID); err != nil {
			a.pushToast(i18n.T("t_ssh_toast_tunnel_delete_failed"), i18n.FormatError(err), "error")
			return
		}
	}
	a.reloadSSHTunnelsOnly()
	a.pushToast(i18n.T("t_ssh_toast_tunnel_deleted"), "", "info")
}

func (a *Module) deleteSSHSnippet(snippetID string) {
	ws := a.sshWS
	if ws == nil || snippetID == "" {
		return
	}
	if a.isDemo() {
		next := make([]sshcore.QuickSnippet, 0, len(ws.snippets))
		for _, s := range ws.snippets {
			if s.ID != snippetID {
				next = append(next, s)
			}
		}
		ws.snippets = next
		ws.snippetsRev++
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		a.pushToast(i18n.T("t_ssh_toast_snippet_saved"), ro, "error")
		return
	}
	if ws.store != nil {
		_ = ws.store.DeleteSnippet(snippetID)
	}
	a.reloadSSHSnippetsOnly()
}

func (a *Module) isTunnelRunning(ruleID string) bool {
	if a.sshWS == nil {
		return false
	}
	if a.isDemo() {
		return a.sshWS.demoTunnelsOn[ruleID]
	}
	return a.sshWS.tunnels != nil && a.sshWS.tunnels.IsRunning(ruleID)
}

func (a *Module) tunnelStatusSnapshot(ruleID string) (sshcore.TunnelStatus, bool) {
	if a.sshWS == nil {
		return sshcore.TunnelStatus{}, false
	}
	if a.isDemo() {
		if a.sshWS.demoTunnelsOn[ruleID] {
			return sshcore.TunnelStatus{RuleID: ruleID, Running: true, ActiveConns: 2, BytesIn: 148200, BytesOut: 32910}, true
		}
		return sshcore.TunnelStatus{RuleID: ruleID, Running: false}, false
	}
	if a.sshWS.tunnels == nil {
		return sshcore.TunnelStatus{}, false
	}
	for _, st := range a.sshWS.tunnels.Statuses() {
		if st.RuleID == ruleID {
			return st, st.Running
		}
	}
	return sshcore.TunnelStatus{RuleID: ruleID}, false
}

// openRemoteParentInSFTP 切换到 SSH 模块 SFTP 面板并定位远端文件所在目录
func (a *Module) openRemoteParentInSFTP(uri string) bool {
	hostID, remotePath, ok := sftpParseRemoteURI(uri)
	if !ok || a.sshWS == nil {
		return false
	}
	a.sshWS.leftCollapsed = false
	a.sshWS.leftPanelTab = 1
	a.sshWS.selectedHostID = hostID
	a.navigate(host.ModuleSSH)
	a.loadSFTPDirAsync(hostID, path.Dir(remotePath))
	return true
}

func (a *Module) shutdownSSHWorkspace() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	ws.knownHostsLoad.Cancel()
	for _, t := range ws.tabs {
		a.archiveTabSessionLog(t, t.session, true)
		if t.MacroCancel != nil {
			t.MacroCancel()
		}
		if t.session != nil {
			_ = t.session.Close()
		}
	}
	if ws.sftpTailModal.Stream != nil {
		_ = ws.sftpTailModal.Stream.Close()
		ws.sftpTailModal.Stream = nil
	}
	if ws.clusterModal.Cancel != nil {
		ws.clusterModal.Cancel()
	}
	if ws.aiCopilotModal.Cancel != nil {
		ws.aiCopilotModal.Cancel()
	}
	if ws.extEditMgr != nil {
		ws.extEditMgr.StopAll()
	}
	if ws.revProxyMgr != nil {
		ws.revProxyMgr.StopAll()
	}
	if ws.httpShare != nil {
		ws.httpShare.Stop()
	}
	if ws.tunnels != nil {
		ws.tunnels.StopAll()
	}
	if ws.sftpMgr != nil {
		ws.sftpMgr.CloseAll()
	}
	if ws.pool != nil {
		ws.pool.CloseAll()
	}
	if st := ws.store; st != nil {
		ws.waitHistoryWrites()
		ws.store = nil
		_ = st.Close()
	}
}

// --- 会话树与连接操作 ---

func (a *Module) findSSHHost(hostID string) (sshcore.HostProfile, bool) {
	if a.sshWS == nil {
		return sshcore.HostProfile{}, false
	}
	for _, h := range a.sshWS.hosts {
		if h.ID == hostID {
			return h, true
		}
	}
	if a.sshWS.pool != nil {
		if lease, ok := a.sshWS.pool.GetActiveLease(hostID); ok && lease.Profile.ConnectionID != "" {
			return lease.Profile, true
		}
	}
	return sshcore.HostProfile{}, false
}

func (a *Module) focusedTerminalTab() *sshTerminalTab {
	if a.sshWS == nil {
		return nil
	}
	if t, ok := a.sshWS.tabs[a.sshWS.focusedTabID]; ok {
		return t
	}
	if ws := a.activeWorkspaceTab(); ws != nil && ws.Root != nil {
		if id := firstLeafTabID(ws.Root); id != "" {
			return a.sshWS.tabs[id]
		}
	}
	return nil
}

func (a *Module) activeWorkspaceTab() *sshWorkspaceTab {
	if a.sshWS == nil || len(a.sshWS.workspaces) == 0 {
		return nil
	}
	for _, w := range a.sshWS.workspaces {
		if w.ID == a.sshWS.activeWSID {
			return w
		}
	}
	return a.sshWS.workspaces[0]
}

func (a *Module) syncTerminalVisibility() {
	if a.sshWS == nil {
		return
	}
	activeSet := map[string]bool{}
	if !a.isWorkspaceMode() && a.activeModule() == host.ModuleSSH {
		if w := a.activeWorkspaceTab(); w != nil && w.Root != nil {
			collectLeafTabIDs(w.Root, activeSet)
		}
	}
	for id, tab := range a.sshWS.tabs {
		if tab.session != nil {
			tab.session.SetVisible(activeSet[id])
		}
		if tab.widget != nil {
			tab.widget.syncStickyFromSession(tab.session)
		}
	}
}

func (a *Module) focusTerminalWidget(tab *sshTerminalTab) {
	if tab == nil || tab.widget == nil {
		return
	}
	if a.hasSSHModalOpen() {
		tab.widget.pendingFocus = true
		return
	}
	if tab.widget.handle.Valid() {
		tab.widget.pendingFocus = false
		tab.widget.handle.Focus()
		return
	}
	tab.widget.pendingFocus = true
}

func (a *Module) focusSSHTab(tabID string) {
	ws := a.sshWS
	if ws == nil || tabID == "" {
		return
	}
	a.touchSSHVaultActivity()
	tab, ok := ws.tabs[tabID]
	if !ok {
		return
	}
	ws.focusedTabID = tabID
	a.focusTerminalWidget(tab)
	if tab.Kind == "ssh" && tab.HostID != "" {
		ws.selectedHostID = tab.HostID
		if ws.sftpFollow && a.sshCfg.AutoFollowSFTP && (ws.sftpHostID != tab.HostID || (tab.CWD != "" && ws.sftpPath != tab.CWD)) {
			targetDir := tab.CWD
			if targetDir == "" {
				targetDir = "~"
			}
			a.loadSFTPDirAsync(tab.HostID, targetDir)
		}
	}
}

func (a *Module) applySSHSettingsRuntimeOnly() {
	a.sshCfg.Normalize()
	if a.sshWS != nil {
		a.sshWS.sftpFollow = a.sshCfg.AutoFollowSFTP
		a.sshWS.treeSortMode = sshcore.TreeSortMode(firstNonEmpty(a.sshCfg.TreeSortMode, "manual"))
		if a.sshWS.pool != nil {
			a.sshWS.pool.SetConfirmUnknownHostKey(a.sshCfg.ConfirmUnknownHostKey)
		}
		if a.sshWS.xferQueue != nil {
			a.sshWS.xferQueue.SetDefaultOptions(sftpTransferOptions{
				Conflict:       sftpConflictPolicy(firstNonEmpty(a.sshCfg.SFTPConflictPolicy, "overwrite")),
				Resume:         a.sshCfg.SFTPResumeEnabled,
				PackSmallFiles: a.sshCfg.SFTPPackSmallFiles,
				PackThreshold:  sftpDefaultPackThreshold,
			})
		}
		for _, tab := range a.sshWS.tabs {
			tab.ShowTimestamps = a.sshCfg.ShowLineTimestamps
			if tab.widget != nil {
				tab.widget.setFontSize(a.sshCfg.FontSize)
			}
			if tab.session != nil {
				tab.session.SetScrollbackSize(a.sshCfg.ScrollbackLines)
			}
		}
	}
}

func (a *Module) applySSHSettingsToTabs() {
	a.applySSHSettingsRuntimeOnly()
	a.saveSSHConfigAsync()
}

func (a *Module) resetSSHSettingsDefaults() {
	a.sshCfg = appcfg.DefaultSSHConfig()
	a.applySSHSettingsToTabs()
}

// ConnectSSHHost 在新标签页（或当前激活工作区分屏）打开目标主机终端（支持文件夹配置继承、主密码锁屏与多协议分派）
func (a *Module) ConnectSSHHost(target sshcore.HostProfile, splitDir sshSplitDir, startupOverride string) {
	_ = a.connectSSHHostReturningTabID(target, splitDir, startupOverride)
}

func (a *Module) connectSSHHostReturningTabID(target sshcore.HostProfile, splitDir sshSplitDir, startupOverride string) string {
	return a.connectSSHHostWithPreAcquiredLease(target, splitDir, startupOverride, nil)
}

func (a *Module) connectSSHHostWithPreAcquiredLease(target sshcore.HostProfile, splitDir sshSplitDir, startupOverride string, preLease *sshcore.Lease) string {
	ws := a.sshWS
	if ws == nil {
		return ""
	}
	// 1. 主密码锁屏守卫（锁定态禁止建立新连接与解密凭据，唤起解锁窗）
	if a.guardSSHVaultLocked() {
		if preLease != nil && ws.pool != nil {
			ws.pool.Release(preLease.HostID, true)
		}
		return ""
	}
	a.touchSSHVaultActivity()
	// 2. 按需解密目标主机并解析文件夹级配置继承（就近祖先优先，主机显式配置优先）
	effective := target
	if preLease != nil {
		effective = preLease.Profile
	} else {
		effective, _ = a.resolveEffectiveHostWithSecrets(target, ws.folders)
	}

	proto := effective.EffectiveProtocol()
	// 3. RDP 协议走树内托管 + 原生 mstsc 唤起（零重型图形解码包袱）
	if proto == sshcore.ProtocolRDP {
		if a.isDemo() {
			a.pushToast(i18n.T("t_ssh_rdp_launched_title"), effective.EndpointLabel(), "success")
			return ""
		}
		go func() {
			err := sshcore.LaunchRDP(effective)
			a.updateUI(func() {
				if err != nil {
					a.pushToast(i18n.T("t_ssh_rdp_launch_failed"), i18n.FormatError(err), "error")
					return
				}
				if a.isWritable() && ws.store != nil && effective.ID != "" {
					_ = ws.store.TouchHostUsed(effective.ID, effective.OSFamily)
				}
				a.pushToast(i18n.T("t_ssh_rdp_launched_title"), effective.EndpointLabel(), "success")
			})
		}()
		return ""
	}

	tabID := "term-" + uuid.NewString()[:8]
	profCopy := effective
	if strings.TrimSpace(startupOverride) != "" {
		profCopy.StartupCmd = startupOverride
	}
	// 继承全局 SSH 连接默认值（仅当单机未显式配置时）
	if profCopy.KeepAliveSec == 0 {
		if a.sshCfg.KeepAliveSec == 0 {
			profCopy.KeepAliveSec = -1
		} else {
			profCopy.KeepAliveSec = a.sshCfg.KeepAliveSec
		}
	}
	if profCopy.ConnectTimeoutSec == 0 {
		profCopy.ConnectTimeoutSec = a.sshCfg.ConnectTimeoutSec
	}
	if strings.TrimSpace(profCopy.TermType) == "" {
		profCopy.TermType = a.sshCfg.TermType
	}
	wState := newTerminalWidgetState()
	wState.setFontSize(a.sshCfg.FontSize)
	kindStr := string(proto)
	if kindStr == "" {
		kindStr = "ssh"
	}
	tab := &sshTerminalTab{
		ID:             tabID,
		Kind:           kindStr,
		Protocol:       proto,
		Title:          firstNonEmpty(effective.Name, effective.Host),
		HostID:         firstNonEmpty(effective.ConnectionID, effective.ID),
		HostName:       effective.Host,
		Profile:        &profCopy,
		widget:         wState,
		Connecting:     true,
		StatusText:     i18n.Tf("t_ssh_status_connecting", i18n.Args{"endpoint": a.maskSSHEndpoint(effective.EndpointLabel())}),
		FollowSFTP:     effective.FollowSFTP && proto == sshcore.ProtocolSSH,
		ShowTimestamps: a.sshCfg.ShowLineTimestamps,
	}
	if effective.ConnectionID != "" {
		tab.Title += " · " + i18n.T("t_ssh_connection_temporary_jump")
	}
	ws.tabs[tabID] = tab
	if !ws.broadcastEnabled || ws.broadcastAll {
		ws.broadcastMembers[tabID] = true
	}
	a.attachTabToWorkspace(tab, splitDir)
	a.navigate(host.ModuleSSH)
	a.syncTerminalVisibility()

	if a.isDemo() {
		initialDir := "/home/" + firstNonEmpty(effective.User, "deploy")
		stream := termemu.NewDemoStream(firstNonEmpty(effective.User, "user"), effective.Name, initialDir, profCopy.StartupCmd)
		tab.session = a.newBoundTermSession(tab, stream)
		tab.Connecting = false
		tab.Connected = true
		tab.CWD = initialDir
		tab.StatusText = i18n.T("t_ssh_status_connected_demo")
		ws.activeHostIDs[tab.HostID] = true
		ws.treeRev++
		a.focusTerminalWidget(tab)
		if proto == sshcore.ProtocolSSH && ws.sftpFollow && a.sshCfg.AutoFollowSFTP {
			a.loadSFTPDirAsync(effective.ID, initialDir)
		}
		return tabID
	}

	// 非 SSH 交互式协议（Serial / Telnet / Docker / K8s）分派
	if proto != sshcore.ProtocolSSH {
		a.connectNonSSHProtocolTabAsync(tab, profCopy)
		return tabID
	}

	autoFollowSFTP := a.sshCfg.AutoFollowSFTP
	autoSyncAgents := a.sshCfg.AutoSyncRemoteAgents
	bottomMonitor := a.sshCfg.BottomMonitorEnabled
	shellTimeout := profCopy.EffectiveConnectTimeout() + 5*time.Second
	tab.ConnectSeq++
	connSeq := tab.ConnectSeq
	// 使用可取消上下文（随页签关闭/主密码锁屏/应用退出立即中止），单次拨号与握手超时由 Pool 逐次把控，
	// 避免用户在交互式密码/口令弹窗输入期间被全局超时强行中断。
	connCtx, connCancel := context.WithCancel(context.Background())
	dialCtx, releasePermit := ws.vaultLock.ConnectionContext(connCtx)
	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-a.stopCh:
			connCancel()
		case <-stopWatch:
		}
	}()
	var cancelOnce sync.Once
	dialCancel := func() {
		cancelOnce.Do(func() {
			close(stopWatch)
			connCancel()
			releasePermit()
		})
	}
	tab.ConnectCancel = dialCancel

	go func() {
		deliveryPending := false
		defer func() {
			if !deliveryPending {
				dialCancel()
			}
		}()

		var (
			lease *sshcore.Lease
			err   error
		)
		if preLease != nil {
			lease = preLease
		} else {
			lease, err = ws.pool.Acquire(dialCtx, profCopy)
		}
		if err != nil {
			a.updateUI(func() {
				if tab.UserClosed || ws.tabs[tab.ID] != tab || tab.ConnectSeq != connSeq {
					return
				}
				tab.ConnectCancel = nil
				tab.Connecting = false
				tab.Connected = false
				if hkErr, ok := sshcore.AsHostKeyChangedError(err); ok {
					tab.HostKeyChanged = hkErr
				} else {
					tab.HostKeyChanged = nil
				}
				if sshcore.IsAuthCanceledError(err) {
					tab.StatusText = i18n.T("t_ssh_status_auth_canceled")
				} else {
					msg := a.sshConnectionError(err)
					tab.StatusText = i18n.Tf("t_ssh_status_connect_failed", i18n.Args{"err": msg})
					a.pushToast(i18n.T("t_ssh_toast_connect_failed"), a.sshHostLabel(target)+" · "+msg, "error")
				}
				if ws.focusedTabID == tab.ID {
					a.focusTerminalWidget(tab)
				}
				a.bumpTerm()
			})
			return
		}

		if err := dialCtx.Err(); err != nil {
			ws.pool.Release(lease.HostID, true)
			a.updateUI(func() {
				if tab.UserClosed || ws.tabs[tab.ID] != tab || tab.ConnectSeq != connSeq {
					return
				}
				tab.ConnectCancel = nil
				tab.Connecting = false
				tab.StatusText = i18n.Tf("t_ssh_status_connect_failed", i18n.Args{"err": i18n.FormatError(err)})
				a.bumpTerm()
			})
			return
		}

		cols, rows := 100, 30
		if tab.widget.lastCols >= 20 && tab.widget.lastRows >= 8 {
			cols, rows = tab.widget.lastCols, tab.widget.lastRows
		}
		shellCtx, shellCancel := context.WithTimeout(dialCtx, shellTimeout)
		stream, err := termemu.OpenSSHStreamWithOptions(shellCtx, lease, termemu.SSHStreamOptions{
			Cols:         cols,
			Rows:         rows,
			TermType:     profCopy.EffectiveTermType(),
			StartupCmd:   effectiveSSHStartupCmd(profCopy),
			ForwardAgent: profCopy.ForwardAgent,
			EnableX11:    profCopy.EnableX11,
			EnvVars:      profCopy.EnvVars,
		})
		shellCancel()
		if err != nil {
			ws.pool.Release(lease.HostID, true)
			a.updateUI(func() {
				if tab.UserClosed || ws.tabs[tab.ID] != tab || tab.ConnectSeq != connSeq {
					return
				}
				tab.ConnectCancel = nil
				tab.Connecting = false
				tab.Connected = false
				tab.StatusText = i18n.Tf("t_ssh_status_shell_failed", i18n.Args{"err": i18n.FormatError(err)})
				a.pushToast(i18n.T("t_ssh_toast_shell_failed"), i18n.FormatError(err), "error")
				if ws.focusedTabID == tab.ID {
					a.focusTerminalWidget(tab)
				}
				a.bumpTerm()
			})
			return
		}

		sess := a.newBoundTermSession(tab, stream)
		stopPendingClose := context.AfterFunc(dialCtx, func() { _ = sess.Close() })
		if a.sshCfg.AutoRecordLog {
			a.startTabSessionLogQuiet(tab, sess)
		}
		if a.isWritable() && ws.store != nil {
			_ = ws.store.TouchHostUsed(target.ID, target.OSFamily)
		}

		deliveryPending = true
		a.updateUI(func() {
			defer dialCancel()
			stillPending := stopPendingClose()
			if !stillPending || dialCtx.Err() != nil || tab.UserClosed || ws.tabs[tab.ID] != tab || tab.ConnectSeq != connSeq || a.isSSHVaultLocked() {
				_ = sess.Close()
				ws.pool.Release(lease.HostID, true)
				if !tab.UserClosed && ws.tabs[tab.ID] == tab && tab.ConnectSeq == connSeq {
					tab.ConnectCancel = nil
					tab.Connecting = false
					tab.Connected = false
					tab.StatusText = i18n.Tf("t_ssh_status_connect_failed", i18n.Args{"err": i18n.FormatError(context.Canceled)})
				}
				return
			}
			tab.ConnectCancel = nil
			tab.Lease = lease
			tab.session = sess
			tab.Connecting = false
			tab.Connected = true
			tab.ReconnectAttempt = 0
			tab.HostKeyChanged = nil
			tab.StatusText = i18n.Tf("t_ssh_status_connected_ms", i18n.Args{"ms": lease.LatencyMs})
			ws.activeHostIDs[tab.HostID] = true
			ws.treeRev++
			a.bumpTree()
			a.bumpTerm()
			a.syncTickAtomics()
			a.syncTerminalVisibility()
			a.focusTerminalWidget(tab)
			a.scheduleSSHConnectedServices(tab, lease, connSeq, autoFollowSFTP, autoSyncAgents, bottomMonitor)
			if strings.TrimSpace(profCopy.AutoMacroID) != "" {
				a.runAutoMacroAfterConnect(tab, profCopy.AutoMacroID)
			}
		})
	}()
	return tabID
}

func (a *Module) scheduleSSHConnectedServices(tab *sshTerminalTab, lease *sshcore.Lease, seq uint64, followSFTP, syncAgents, monitor bool) {
	ws := a.sshWS
	after := func(delay time.Duration, fn func()) {
		go func() {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-a.stopCh:
				return
			case <-timer.C:
			}
			a.updateUI(func() {
				if a.sshWS != ws || tab.UserClosed || ws.tabs[tab.ID] != tab || tab.ConnectSeq != seq || tab.Lease != lease || !tab.Connected || lease.IsClosed() {
					return
				}
				fn()
			})
		}()
	}
	if tab.FollowSFTP && followSFTP {
		after(500*time.Millisecond, func() {
			if ws.sftpFollow && ws.focusedTabID == tab.ID {
				a.loadSFTPDirAsync(tab.HostID, firstNonEmpty(tab.CWD, "~"))
			}
		})
	}
	after(600*time.Millisecond, func() {
		if tab.Profile != nil && tab.Profile.ConnectionID == "" {
			a.autoStartHostTunnels(*tab.Profile)
			if ws.tunnels != nil && !a.isDemo() {
				prof := *tab.Profile
				go func() {
					ctx, cancel := context.WithTimeout(sshcore.WithInteractiveAuth(context.Background(), false), 15*time.Second)
					defer cancel()
					if resumed := ws.tunnels.ResumeHostTunnels(ctx, prof.ID, prof); resumed > 0 {
						a.updateUI(func() {
							a.pushToast(i18n.T("t_ssh_tunnel_resumed_title"), i18n.Tf("t_ssh_tunnel_resumed_desc", i18n.Args{"count": resumed, "host": prof.Name}), "info")
						})
					}
				}()
			}
		}
	})
	if monitor || syncAgents {
		after(850*time.Millisecond, func() { a.refreshRemoteStatsAsync(tab.HostID, syncAgents) })
	}
}

// QuickConnectSSH 解析 user@host[:port]、ssh://、rdp://、telnet:// 以及 "ssh -p -l -i -J ..." 命令行快速发起连接
func (a *Module) QuickConnectSSH(raw string) {
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	parsed, err := termkit.ParseQuickConnect(raw)
	if err != nil {
		return
	}
	if parsed.StrippedPassword {
		a.pushToast(i18n.T("t_ssh_quick_connect_label"), i18n.T("t_ssh_quick_connect_pass_stripped"), "warning")
	}
	user := parsed.User
	if user == "" && parsed.Protocol == "ssh" {
		user = "root"
	}
	proto := sshcore.ProtocolSSH
	switch parsed.Protocol {
	case "rdp":
		proto = sshcore.ProtocolRDP
	case "telnet":
		proto = sshcore.ProtocolTelnet
	}
	jumpID := ""
	proxyType := sshcore.ProxyNone
	proxyCmd := ""
	if proto == sshcore.ProtocolSSH && strings.TrimSpace(parsed.JumpHost) != "" {
		jumpID, proxyType, proxyCmd = sshcore.ResolveProxyJump(parsed.JumpHost, a.sshWS.hosts)
		if jumpID == "" && proxyCmd == "" {
			a.pushToast(i18n.T("t_ssh_quick_connect_label"), i18n.T("t_ssh_quick_connect_jump_invalid"), "warning")
			return
		}
	}
	// 若主机库中已有匹配记录直接连接（显式指定 -J 跳板机时覆盖本次连接的跳板配置，不静默丢弃），否则打开预填的新增连接弹窗
	for _, h := range a.sshWS.hosts {
		if h.EffectiveProtocol() == proto && strings.EqualFold(h.Host, parsed.Host) && h.EffectivePort() == parsed.Port &&
			(user == "" || proto != sshcore.ProtocolSSH || strings.EqualFold(h.User, user)) {
			if jumpID != "" || proxyCmd != "" {
				h, _ = a.resolveEffectiveHostWithSecrets(h, a.sshWS.folders)
				h.ConnectionID = "ssh_temporary_" + uuid.NewString()
				h.InheritFolderDefaults = false
				h.InheritedProxyFolderID = ""
				h.JumpHostID = jumpID
				h.ProxyType = proxyType
				h.ProxyCommand = proxyCmd
			}
			a.ConnectSSHHost(h, "", "")
			return
		}
	}
	authType := sshcore.AuthPassword
	if parsed.IdentityFile != "" {
		authType = sshcore.AuthKey
	}
	a.sshWS.hostModal = sshHostModalState{
		Open:         true,
		Protocol:     proto,
		Name:         parsed.Host,
		Host:         parsed.Host,
		PortText:     strconv.Itoa(parsed.Port),
		User:         user,
		AuthType:     authType,
		KeyPath:      parsed.IdentityFile,
		JumpHostID:   jumpID,
		ProxyType:    proxyType,
		ProxyCommand: proxyCmd,
		ShowAdvanced: jumpID != "" || proxyCmd != "",
		FollowSFTP:   proto == sshcore.ProtocolSSH,
	}
}

// OpenLocalTerminalTab 在工作台内嵌打开本地 PowerShell / CMD / WSL ConPTY 终端（并承接 TerminalOpener）
func (a *Module) OpenLocalTerminalTab(req host.TerminalLaunchRequest, splitDir sshSplitDir) error {
	ws := a.sshWS
	if ws == nil {
		return i18n.NewError("t_ssh_err_workbench_uninitialized", "Embedded terminal workbench is not initialized", nil, nil)
	}

	// 若目标环境是远端 SSH 主机，自动复用 SSH 连接并在目标目录启动命令
	if req.Env.Kind == envscan.KindSSH {
		hostID := strings.TrimPrefix(req.Env.ID, "ssh:")
		if h, ok := a.findSSHHost(hostID); ok {
			cmd := strings.TrimSpace(req.Command)
			if wd := strings.TrimSpace(req.WorkDir); wd != "" && !strings.HasPrefix(wd, sftpRemotePathPrefix) {
				if cmd != "" {
					cmd = fmt.Sprintf("cd %q && %s", wd, cmd)
				} else {
					cmd = fmt.Sprintf("cd %q", wd)
				}
			}
			a.ConnectSSHHost(h, splitDir, cmd)
			return nil
		}
	}

	kind := "local"
	isWSL := req.Env.Kind == envscan.KindWSL || envscan.IsWSLPath(req.WorkDir)
	if isWSL {
		kind = "wsl"
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		if isWSL {
			if d := strings.TrimSpace(req.Env.Distro); d != "" {
				title = "WSL · " + d
			} else {
				title = i18n.T("t_ssh_local_wsl_title")
			}
		} else {
			title = i18n.T("t_ssh_local_powershell_title")
		}
	}

	opts := termemu.LocalShellOptions{
		WorkDir: req.WorkDir,
		Command: req.Command,
		Profile: a.hostConfig().TerminalProfile,
		Env:     req.Env,
		Cols:    100,
		Rows:    30,
	}

	tabID := "local-" + uuid.NewString()[:8]
	localWidget := newTerminalWidgetState()
	localWidget.setFontSize(a.sshCfg.FontSize)
	tab := &sshTerminalTab{
		ID:         tabID,
		Kind:       kind,
		Title:      title,
		LocalOpts:  &opts,
		widget:     localWidget,
		Connecting: true,
		StatusText: i18n.T("t_ssh_status_local_starting"),
	}
	ws.tabs[tabID] = tab
	if !ws.broadcastEnabled || ws.broadcastAll {
		ws.broadcastMembers[tabID] = true
	}
	a.attachTabToWorkspace(tab, splitDir)
	a.navigate(host.ModuleSSH)
	a.syncTerminalVisibility()

	if a.isDemo() {
		stream := termemu.NewDemoStream("ssx", title, "/workspace/agent_deck", req.Command)
		tab.session = a.newBoundTermSession(tab, stream)
		tab.Connecting = false
		tab.Connected = true
		tab.StatusText = i18n.T("t_ssh_status_local_demo_ready")
		a.focusTerminalWidget(tab)
		return nil
	}

	tab.ConnectSeq++
	connSeq := tab.ConnectSeq
	go func() {
		stream, err := termemu.OpenLocalStream(opts)
		if err != nil {
			a.updateUI(func() {
				if tab.UserClosed || ws.tabs[tab.ID] != tab || tab.ConnectSeq != connSeq {
					return
				}
				tab.Connecting = false
				tab.Connected = false
				tab.StatusText = i18n.Tf("t_ssh_status_local_start_failed", i18n.Args{"err": i18n.FormatError(err)})
				a.pushToast(i18n.T("t_ssh_toast_local_start_failed"), i18n.FormatError(err), "error")
			})
			return
		}
		sess := a.newBoundTermSession(tab, stream)
		a.updateUI(func() {
			if tab.UserClosed || ws.tabs[tab.ID] != tab || tab.ConnectSeq != connSeq {
				_ = sess.Close()
				return
			}
			tab.session = sess
			tab.Connecting = false
			tab.Connected = true
			tab.StatusText = i18n.T("t_ssh_status_local_ready")
			a.syncTerminalVisibility()
			a.focusTerminalWidget(tab)
		})
	}()
	return nil
}

func (a *Module) newBoundTermSession(tab *sshTerminalTab, stream termemu.Stream) *termemu.Session {
	var sess *termemu.Session
	sess = termemu.NewSession(tab.ID, stream, 100, 30, termemu.SessionHooks{
		OnDirty: func() {
			a.updateUI(func() {
				uikit.MarkScopedUpdate()
				if tab.widget != nil && tab.widget.handle.Valid() {
					if tab.session == sess {
						tab.widget.syncStickyFromSession(sess)
					}
					tab.widget.handle.Repaint()
				}
			})
		},
		OnTitle: func(title string) {
			a.updateUI(func() {
				if title != "" && tab.Kind != "ssh" {
					tab.Title = uikit.TruncateText(title, 26)
					a.bumpTerm()
				} else {
					uikit.MarkScopedUpdate()
				}
			})
		},
		OnCWD: func(cwd string) {
			a.updateUI(func() {
				tab.CWD = cwd
				a.bumpTerm()
				if tab.Kind == "ssh" && a.sshWS.sftpFollow && a.sshCfg.AutoFollowSFTP && a.sshWS.focusedTabID == tab.ID && cwd != "" {
					a.loadSFTPDirAsync(tab.HostID, cwd)
				}
			})
		},
		OnExit: func(err error) {
			a.updateUI(func() {
				if tab.session == nil || tab.session == sess {
					a.archiveTabSessionLog(tab, sess, false)
				}
				tab.Connected = false
				if err != nil {
					tab.StatusText = i18n.Tf("t_ssh_status_disconnected_err", i18n.Args{"err": i18n.FormatError(err)})
				} else {
					tab.StatusText = i18n.T("t_ssh_status_session_exited")
				}
				// 仅在意外断线时触发自动重连；用户输入 exit / Ctrl+D 正常退出 Shell 绝不自动重连
				if tab.Kind == "ssh" && !tab.UserClosed && !a.isDemo() && a.sshCfg.AutoReconnect && termemu.IsUnexpectedDisconnect(err) {
					a.scheduleSSHAutoReconnect(tab)
				}
				a.bumpTermAndChrome()
			})
		},
	})
	sess.SetScrollbackSize(a.sshCfg.ScrollbackLines)
	a.attachZmodemToSession(tab, sess)
	return sess
}

// --- 递归分屏与标签树维护 ---

func (a *Module) attachTabToWorkspace(tab *sshTerminalTab, splitDir sshSplitDir) {
	ws := a.sshWS
	if splitDir != "" {
		if active := a.activeWorkspaceTab(); active != nil && active.Root != nil {
			target := ws.focusedTabID
			if target == "" {
				target = firstLeafTabID(active.Root)
			}
			if splitPaneNode(active.Root, target, splitDir, tab.ID) {
				ws.focusedTabID = tab.ID
				a.focusTerminalWidget(tab)
				return
			}
		}
	}
	w := &sshWorkspaceTab{
		ID:    "ws-" + uuid.NewString()[:8],
		Title: tab.Title,
		Root: &sshPaneNode{
			ID:    "pane-" + uuid.NewString()[:8],
			TabID: tab.ID,
		},
	}
	ws.workspaces = append(ws.workspaces, w)
	ws.activeWSID = w.ID
	ws.focusedTabID = tab.ID
	a.focusTerminalWidget(tab)
}

func splitPaneNode(node *sshPaneNode, targetTabID string, dir sshSplitDir, newTabID string) bool {
	if node == nil {
		return false
	}
	if !node.IsSplit {
		if node.TabID != targetTabID {
			return false
		}
		oldID := node.TabID
		node.IsSplit = true
		node.Direction = dir
		node.Ratio = 50
		node.TabID = ""
		node.First = &sshPaneNode{ID: "pane-" + uuid.NewString()[:8], TabID: oldID}
		node.Second = &sshPaneNode{ID: "pane-" + uuid.NewString()[:8], TabID: newTabID}
		return true
	}
	return splitPaneNode(node.First, targetTabID, dir, newTabID) ||
		splitPaneNode(node.Second, targetTabID, dir, newTabID)
}

func removePaneNode(node *sshPaneNode, targetTabID string) (*sshPaneNode, bool) {
	if node == nil {
		return nil, false
	}
	if !node.IsSplit {
		if node.TabID == targetTabID {
			return nil, true
		}
		return node, false
	}
	if nf, removed := removePaneNode(node.First, targetTabID); removed {
		if nf == nil {
			return node.Second, true
		}
		node.First = nf
		return node, true
	}
	if ns, removed := removePaneNode(node.Second, targetTabID); removed {
		if ns == nil {
			return node.First, true
		}
		node.Second = ns
		return node, true
	}
	return node, false
}

func firstLeafTabID(node *sshPaneNode) string {
	if node == nil {
		return ""
	}
	if !node.IsSplit {
		return node.TabID
	}
	if id := firstLeafTabID(node.First); id != "" {
		return id
	}
	return firstLeafTabID(node.Second)
}

func collectLeafTabIDs(node *sshPaneNode, dst map[string]bool) {
	if node == nil {
		return
	}
	if !node.IsSplit {
		if node.TabID != "" {
			dst[node.TabID] = true
		}
		return
	}
	collectLeafTabIDs(node.First, dst)
	collectLeafTabIDs(node.Second, dst)
}

// CloseTerminalPane 关闭单个终端分屏（如该工作区标签无剩余分屏则同步关闭标签）
func (a *Module) CloseTerminalPane(tabID string) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if tab, ok := ws.tabs[tabID]; ok {
		a.archiveTabLogIfEnabled(tab)
		tab.UserClosed = true
		tab.ConnectSeq++
		if tab.ConnectCancel != nil {
			tab.ConnectCancel()
			tab.ConnectCancel = nil
		}
		if tab.ReconnectCancel != nil {
			tab.ReconnectCancel()
			tab.ReconnectCancel = nil
		}
		if tab.session != nil {
			_ = tab.session.Close()
		}
		if tab.Lease != nil && ws.pool != nil {
			ws.pool.Release(tab.Lease.HostID, false)
		}
		delete(ws.tabs, tabID)
		delete(ws.broadcastMembers, tabID)
	}

	nextWS := make([]*sshWorkspaceTab, 0, len(ws.workspaces))
	for _, w := range ws.workspaces {
		newRoot, _ := removePaneNode(w.Root, tabID)
		if newRoot != nil {
			w.Root = newRoot
			nextWS = append(nextWS, w)
		}
	}
	ws.workspaces = nextWS
	if len(ws.workspaces) == 0 {
		ws.activeWSID = ""
		ws.focusedTabID = ""
	} else {
		foundActive := false
		for _, w := range ws.workspaces {
			if w.ID == ws.activeWSID {
				foundActive = true
				break
			}
		}
		if !foundActive {
			ws.activeWSID = ws.workspaces[0].ID
		}
		if _, ok := ws.tabs[ws.focusedTabID]; !ok {
			if aw := a.activeWorkspaceTab(); aw != nil {
				ws.focusedTabID = firstLeafTabID(aw.Root)
			}
		}
	}
	a.syncTerminalVisibility()
}

// CloseWorkspaceTab 关闭整个顶层标签及其内部的全部终端分屏
func (a *Module) CloseWorkspaceTab(wsID string) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	var target *sshWorkspaceTab
	for _, w := range ws.workspaces {
		if w.ID == wsID {
			target = w
			break
		}
	}
	if target == nil {
		return
	}
	ids := map[string]bool{}
	collectLeafTabIDs(target.Root, ids)
	for id := range ids {
		a.CloseTerminalPane(id)
	}
}

// DuplicateFocusedTab 复制当前激活的 SSH 或本地会话（SSH 自动复用底层连接无需再次认证）
func (a *Module) DuplicateFocusedTab(splitDir sshSplitDir) {
	a.touchSSHVaultActivity()
	tab := a.focusedTerminalTab()
	if tab == nil {
		_ = a.OpenLocalTerminalTab(host.TerminalLaunchRequest{Title: i18n.T("t_ssh_local_terminal_title")}, splitDir)
		return
	}
	if tab.Kind == "ssh" && tab.Profile != nil {
		a.ConnectSSHHost(*tab.Profile, splitDir, "")
		return
	}
	if tab.LocalOpts != nil {
		_ = a.OpenLocalTerminalTab(host.TerminalLaunchRequest{
			Title:   tab.Title,
			WorkDir: tab.LocalOpts.WorkDir,
			Env:     tab.LocalOpts.Env,
		}, splitDir)
		return
	}
	_ = a.OpenLocalTerminalTab(host.TerminalLaunchRequest{Title: i18n.T("t_ssh_local_terminal_title")}, splitDir)
}

// ReconnectTab 手动重新连接已断开的终端分屏（重置退避计数）
func (a *Module) ReconnectTab(tab *sshTerminalTab) {
	if tab == nil {
		return
	}
	tab.ReconnectAttempt = 0
	a.reconnectTab(tab, false)
}

func (a *Module) reconnectTab(tab *sshTerminalTab, fromAuto bool) {
	if tab == nil || tab.UserClosed || a.sshWS == nil || a.sshWS.tabs[tab.ID] != tab {
		return
	}
	if tab.Kind != "local" && tab.Kind != "wsl" && a.isSSHVaultLocked() {
		tab.StatusText = i18n.T("t_ssh_vault_locked_desc")
		if !fromAuto {
			a.guardSSHVaultLocked()
		}
		return
	}
	if !fromAuto {
		a.touchSSHVaultActivity()
	}
	if tab.ConnectCancel != nil {
		tab.ConnectCancel()
		tab.ConnectCancel = nil
	}
	if tab.ReconnectCancel != nil {
		tab.ReconnectCancel()
		tab.ReconnectCancel = nil
	}
	a.archiveTabLogIfEnabled(tab)
	tab.logArchived = false
	if tab.session != nil {
		_ = tab.session.Close()
		tab.session = nil
		tab.inputLineBuf, tab.inputLineDirty = "", false
	}
	if tab.Lease != nil && a.sshWS.pool != nil {
		a.sshWS.pool.Release(tab.Lease.HostID, false)
		tab.Lease = nil
	}
	tab.ConnectSeq++
	connSeq := tab.ConnectSeq

	if tab.Kind == "ssh" && tab.Profile != nil {
		rawHost := *tab.Profile
		if tab.HostID != "" {
			if latest, ok := a.findSSHHost(tab.HostID); ok {
				if strings.TrimSpace(latest.StartupCmd) == "" && strings.TrimSpace(rawHost.StartupCmd) != "" {
					latest.StartupCmd = rawHost.StartupCmd
				}
				rawHost = latest
			}
		}
		host, _ := a.resolveEffectiveHostWithSecrets(rawHost, a.sshWS.folders)
		if host.KeepAliveSec == 0 {
			if a.sshCfg.KeepAliveSec == 0 {
				host.KeepAliveSec = -1
			} else {
				host.KeepAliveSec = a.sshCfg.KeepAliveSec
			}
		}
		if host.ConnectTimeoutSec == 0 {
			host.ConnectTimeoutSec = a.sshCfg.ConnectTimeoutSec
		}
		if strings.TrimSpace(host.TermType) == "" {
			host.TermType = a.sshCfg.TermType
		}
		profCopy := host
		tab.Profile = &profCopy
		tab.Connecting = true
		tab.Connected = false
		tab.HostKeyChanged = nil
		tab.StatusText = i18n.Tf("t_ssh_status_reconnecting", i18n.Args{"endpoint": a.maskSSHEndpoint(host.EndpointLabel())})
		if a.isDemo() {
			stream := termemu.NewDemoStream(host.User, host.Name, firstNonEmpty(tab.CWD, "/home/"+host.User), "")
			tab.session = a.newBoundTermSession(tab, stream)
			tab.Connecting = false
			tab.Connected = true
			tab.ReconnectAttempt = 0
			tab.StatusText = i18n.T("t_ssh_status_reconnected_demo")
			a.focusTerminalWidget(tab)
			return
		}
		var (
			dialCtx    context.Context
			dialCancel func()
		)
		shellTimeout := host.EffectiveConnectTimeout() + 5*time.Second
		if fromAuto {
			autoCtx, autoCancel := context.WithTimeout(sshcore.WithInteractiveAuth(context.Background(), false), shellTimeout)
			var releasePermit func()
			dialCtx, releasePermit = a.sshWS.vaultLock.ConnectionContext(autoCtx)
			dialCancel = func() { autoCancel(); releasePermit() }
		} else {
			connCtx, connCancel := context.WithCancel(context.Background())
			var releasePermit func()
			dialCtx, releasePermit = a.sshWS.vaultLock.ConnectionContext(connCtx)
			stopWatch := make(chan struct{})
			go func() {
				select {
				case <-a.stopCh:
					connCancel()
				case <-stopWatch:
				}
			}()
			var cancelOnce sync.Once
			dialCancel = func() {
				cancelOnce.Do(func() {
					close(stopWatch)
					connCancel()
					releasePermit()
				})
			}
		}
		tab.ConnectCancel = dialCancel
		go func() {
			defer dialCancel()
			lease, err := a.sshWS.pool.Acquire(dialCtx, host)
			if err != nil {
				a.updateUI(func() {
					if tab.UserClosed || a.sshWS.tabs[tab.ID] != tab || tab.ConnectSeq != connSeq {
						return
					}
					tab.ConnectCancel = nil
					tab.Connecting = false
					if hkErr, ok := sshcore.AsHostKeyChangedError(err); ok {
						tab.HostKeyChanged = hkErr
					} else {
						tab.HostKeyChanged = nil
					}
					if sshcore.IsAuthCanceledError(err) {
						tab.StatusText = i18n.T("t_ssh_status_auth_canceled")
					} else {
						tab.StatusText = i18n.Tf("t_ssh_status_reconnect_failed", i18n.Args{"err": a.sshConnectionError(err)})
					}
					if a.sshWS.focusedTabID == tab.ID {
						a.focusTerminalWidget(tab)
					}
					a.bumpTerm()
					if fromAuto && a.sshCfg.AutoReconnect && !sshcore.IsAuthCanceledError(err) && !sshcore.IsHostKeyChangedError(err) {
						a.scheduleSSHAutoReconnect(tab)
					}
				})
				return
			}
			if dialCtx.Err() != nil {
				a.sshWS.pool.Release(lease.HostID, false)
				return
			}
			shellCtx, shellCancel := context.WithTimeout(dialCtx, shellTimeout)
			stream, err := termemu.OpenSSHStreamWithOptions(shellCtx, lease, termemu.SSHStreamOptions{
				Cols:         max(80, tab.widget.lastCols),
				Rows:         max(24, tab.widget.lastRows),
				TermType:     host.EffectiveTermType(),
				StartupCmd:   effectiveSSHStartupCmd(host),
				ForwardAgent: host.ForwardAgent,
				EnableX11:    host.EnableX11,
				EnvVars:      host.EnvVars,
			})
			shellCancel()
			if err != nil {
				a.sshWS.pool.Release(lease.HostID, false)
				a.updateUI(func() {
					if tab.UserClosed || a.sshWS.tabs[tab.ID] != tab || tab.ConnectSeq != connSeq {
						return
					}
					tab.ConnectCancel = nil
					tab.Connecting = false
					tab.StatusText = i18n.Tf("t_ssh_status_reconnect_shell_failed", i18n.Args{"err": i18n.FormatError(err)})
					a.bumpTerm()
					if fromAuto && a.sshCfg.AutoReconnect {
						a.scheduleSSHAutoReconnect(tab)
					}
				})
				return
			}
			sess := a.newBoundTermSession(tab, stream)
			if a.sshCfg.AutoRecordLog {
				a.startTabSessionLogQuiet(tab, sess)
			}
			a.updateUI(func() {
				if tab.UserClosed || a.sshWS.tabs[tab.ID] != tab || tab.ConnectSeq != connSeq {
					_ = sess.Close()
					a.sshWS.pool.Release(lease.HostID, false)
					return
				}
				tab.ConnectCancel = nil
				tab.Lease = lease
				tab.session = sess
				tab.Connecting = false
				tab.Connected = true
				tab.ReconnectAttempt = 0
				tab.HostKeyChanged = nil
				tab.StatusText = i18n.T("t_ssh_status_reconnected")
				a.bumpTerm()
				a.syncTerminalVisibility()
				a.focusTerminalWidget(tab)
				if host.ConnectionID == "" && a.sshWS.tunnels != nil && !a.isDemo() {
					go func() {
						rctx, rcancel := context.WithTimeout(sshcore.WithInteractiveAuth(context.Background(), false), 15*time.Second)
						defer rcancel()
						_ = a.sshWS.tunnels.ResumeHostTunnels(rctx, host.ID, host)
					}()
				}
			})
		}()
		return
	}
	if tab.Profile != nil {
		rawHost := *tab.Profile
		if tab.HostID != "" {
			if latest, ok := a.findSSHHost(tab.HostID); ok {
				rawHost = latest
			}
		}
		eff, _ := a.resolveEffectiveHostWithSecrets(rawHost, a.sshWS.folders)
		profCopy := eff
		tab.Profile = &profCopy
		tab.Connecting = true
		tab.Connected = false
		tab.StatusText = i18n.Tf("t_ssh_status_reconnecting", i18n.Args{"endpoint": eff.EndpointLabel()})
		if a.isDemo() {
			tab.session = a.newBoundTermSession(tab, termemu.NewDemoStream(firstNonEmpty(eff.User, "user"), eff.Name, firstNonEmpty(tab.CWD, "/"), ""))
			tab.Connecting = false
			tab.Connected = true
			tab.ReconnectAttempt = 0
			tab.StatusText = i18n.T("t_ssh_status_reconnected_demo")
			a.focusTerminalWidget(tab)
			return
		}
		a.connectNonSSHProtocolTabAsync(tab, eff)
		return
	}
	if tab.LocalOpts != nil {
		tab.Connecting = true
		opts := *tab.LocalOpts
		if a.isDemo() {
			tab.session = a.newBoundTermSession(tab, termemu.NewDemoStream("ssx", tab.Title, "/workspace/agent_deck", ""))
			tab.Connecting = false
			tab.Connected = true
			return
		}
		go func() {
			stream, err := termemu.OpenLocalStream(opts)
			if err != nil {
				a.updateUI(func() {
					if tab.UserClosed || a.sshWS.tabs[tab.ID] != tab || tab.ConnectSeq != connSeq {
						return
					}
					tab.Connecting = false
					tab.StatusText = i18n.Tf("t_ssh_status_restart_failed", i18n.Args{"err": i18n.FormatError(err)})
				})
				return
			}
			sess := a.newBoundTermSession(tab, stream)
			a.updateUI(func() {
				if tab.UserClosed || a.sshWS.tabs[tab.ID] != tab || tab.ConnectSeq != connSeq {
					_ = sess.Close()
					return
				}
				tab.session = sess
				tab.Connecting = false
				tab.Connected = true
				a.syncTerminalVisibility()
			})
		}()
	}
}

// --- MultiExec 多终端同步广播分发 ---

func (a *Module) broadcastTargets(source *sshTerminalTab) []*sshTerminalTab {
	ws := a.sshWS
	if ws == nil || !ws.broadcastEnabled {
		if source != nil && source.session != nil {
			return []*sshTerminalTab{source}
		}
		return nil
	}
	if !ws.broadcastAll && source != nil && !ws.broadcastMembers[source.ID] {
		if source.session != nil {
			return []*sshTerminalTab{source}
		}
		return nil
	}
	var out []*sshTerminalTab
	seen := map[string]bool{}
	if source != nil && source.session != nil && !source.BroadcastMuted {
		out = append(out, source)
		seen[source.ID] = true
	}
	for id, tab := range ws.tabs {
		if seen[id] || tab.session == nil || tab.BroadcastMuted || tab.session.IsExited() {
			continue
		}
		if ws.broadcastAll || ws.broadcastMembers[id] {
			out = append(out, tab)
			seen[id] = true
		}
	}
	return out
}

func (a *Module) dispatchTerminalKey(source *sshTerminalTab, kev uv.KeyPressEvent) {
	a.touchSSHVaultActivity()
	for _, t := range a.broadcastTargets(source) {
		t.session.SendKey(kev)
	}
}

func (a *Module) dispatchTerminalText(source *sshTerminalTab, text string) {
	a.touchSSHVaultActivity()
	for _, t := range a.broadcastTargets(source) {
		trackSSHInputText(t, text)
		t.session.SendText(text)
	}
}

func (a *Module) dispatchTerminalPaste(source *sshTerminalTab, text string) {
	a.touchSSHVaultActivity()
	for _, t := range a.broadcastTargets(source) {
		trackSSHInputText(t, text)
		t.session.Paste(text)
	}
}

func (a *Module) dispatchTerminalRaw(source *sshTerminalTab, data []byte) {
	a.touchSSHVaultActivity()
	for _, t := range a.broadcastTargets(source) {
		_ = t.session.SendRaw(data)
	}
}

func (ws *sshWorkspaceState) waitHistoryWrites() {
	if ws.historyTail != nil {
		<-ws.historyTail
		ws.historyTail = nil
	}
}

func (a *Module) sendCommandToTerminal(cmd string, autoEnter bool, broadcast bool) {
	a.sendSSHCommand(a.focusedTerminalTab(), cmd, autoEnter, broadcast)
}

// --- SFTP 随动文件管理与远程直编进 ui/editor ---

func (a *Module) loadSFTPDirAsync(hostID, dir string) {
	ws := a.sshWS
	if ws == nil || hostID == "" {
		return
	}
	ws.sftpHostID = hostID
	ws.sftpErr = ""
	if a.isSSHVaultLocked() {
		ws.sftpEntries = nil
		ws.sftpEntriesRev++
		ws.sftpLoading = false
		ws.sftpErr = i18n.T("t_ssh_vault_locked_desc")
		return
	}
	a.touchSSHVaultActivity()

	if a.isDemo() {
		resolved := sftpResolvePath(dir, "/home/deploy")
		ws.sftpPath = resolved
		ws.sftpPathInput = resolved
		if entries, ok := ws.demoSFTPDirs[resolved]; ok {
			ws.sftpEntries = entries
		} else {
			ws.sftpEntries = ws.demoSFTPDirs["/home/deploy"]
		}
		ws.sftpEntriesRev++
		return
	}

	lease, ok := ws.pool.GetActiveLease(hostID)
	if !ok {
		ws.sftpEntries = nil
		ws.sftpEntriesRev++
		ws.sftpErr = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}

	ws.sftpLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		resolved, entries, err := ws.sftpMgr.ListDir(ctx, lease, dir)
		a.updateUI(func() {
			if ws.sftpHostID != hostID {
				return
			}
			ws.sftpLoading = false
			if err != nil {
				ws.sftpErr = err.Error()
				return
			}
			ws.sftpPath = resolved
			ws.sftpPathInput = resolved
			ws.sftpEntries = entries
			ws.sftpEntriesRev++
			ws.sftpErr = ""
		})
	}()
}

// OpenRemoteFileInEditor 通过宿主 EditorPort 打开远端 SFTP 文件（带语法高亮/Diff/校验/快照/原子回传）
func (a *Module) OpenRemoteFileInEditor(hostID, remotePath string) {
	ws := a.sshWS
	if ws == nil || hostID == "" || strings.TrimSpace(remotePath) == "" {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	hostName := hostID
	if h, ok := a.findSSHHost(hostID); ok {
		hostName = h.Name
	}
	uri := sftpFormatRemoteURI(hostID, remotePath)
	if a.host != nil && a.host.Editor() != nil {
		if err := a.host.Editor().OpenFile(host.EditorOpenRequest{
			Path:       uri,
			Title:      hostName + ":" + path.Base(remotePath),
			SubTab:     1,
			RemoteHost: hostID,
			RemotePath: remotePath,
		}); err != nil {
			a.pushToast(i18n.T("t_ssh_toast_remote_open_failed"), i18n.FormatError(err), "error")
		}
		return
	}
	a.pushToast(i18n.T("t_ssh_toast_remote_open_failed"), hostName+":"+remotePath, "info")
}

// pickAndUploadSFTP 调用 Windows 原生文件选择器并加入 SFTP 上传队列
func (a *Module) pickAndUploadSFTP(pickDir bool) {
	ws := a.sshWS
	if ws == nil || ws.sftpHostID == "" {
		a.pushToast(i18n.T("t_ssh_toast_connect_host_first"), "", "warning")
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	if a.isDemo() {
		a.pushToast(i18n.T("t_ssh_toast_demo_mode"), i18n.Tf("t_ssh_toast_demo_upload_enqueued", i18n.Args{"path": ws.sftpPath}), "success")
		return
	}
	lease, ok := ws.pool.GetActiveLease(ws.sftpHostID)
	if !ok {
		a.pushToast(i18n.T("t_ssh_toast_not_connected"), "", "warning")
		return
	}
	remoteDir := firstNonEmpty(ws.sftpPath, "~")
	title := i18n.T("t_ssh_dialog_pick_upload_files")
	if pickDir {
		title = i18n.T("t_ssh_dialog_pick_upload_dir")
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    a.win(),
			Title:     title,
			Directory: pickDir,
			Multiple:  !pickDir,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		for _, lp := range paths {
			_, _ = ws.xferQueue.EnqueueUpload(lease, lp, remoteDir)
		}
		a.updateUI(func() {
			a.pushToast(i18n.T("t_ssh_toast_upload_enqueued"), i18n.Tn("t_ssh_toast_upload_enqueued_desc", len(paths), i18n.Args{"dir": remoteDir}), "info")
		})
	}()
}

// pickAndDownloadSFTP 选择本地保存目录并下载远端选中文件/文件夹
func (a *Module) pickAndDownloadSFTP(entry sftpEntry) {
	ws := a.sshWS
	if ws == nil || ws.sftpHostID == "" {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	if a.isDemo() {
		a.pushToast(i18n.T("t_ssh_toast_demo_mode"), i18n.Tf("t_ssh_toast_demo_download_enqueued", i18n.Args{"name": entry.Name}), "success")
		return
	}
	lease, ok := ws.pool.GetActiveLease(ws.sftpHostID)
	if !ok {
		a.pushToast(i18n.T("t_ssh_toast_not_connected"), "", "warning")
		return
	}
	dlTitle := i18n.Tf("t_ssh_dialog_pick_download_dir", i18n.Args{"name": entry.Name})
	go func() {
		dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    a.win(),
			Title:     dlTitle,
			Directory: true,
		})
		if err != nil || len(dirs) == 0 {
			return
		}
		_, qerr := ws.xferQueue.EnqueueDownload(lease, entry.Path, dirs[0], entry.Size)
		a.updateUI(func() {
			if qerr != nil {
				a.pushToast(i18n.T("t_ssh_toast_download_enqueue_failed"), i18n.FormatError(qerr), "error")
				return
			}
			a.pushToast(i18n.T("t_ssh_toast_download_enqueued"), entry.Name+" -> "+dirs[0], "info")
		})
	}()
}

func (a *Module) createSFTPDirAsync(name string) {
	ws := a.sshWS
	name = strings.TrimSpace(name)
	if ws == nil || ws.sftpHostID == "" || name == "" {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	target := path.Join(firstNonEmpty(ws.sftpPath, "/"), name)
	if a.isDemo() {
		ws.sftpEntries = append([]sftpEntry{{Name: name, Path: target, IsDir: true, ModTime: time.Now()}}, ws.sftpEntries...)
		ws.sftpEntriesRev++
		ws.sftpNewDirName = ""
		a.pushToast(i18n.T("t_ssh_toast_mkdir_demo"), target, "success")
		return
	}
	lease, ok := ws.pool.GetActiveLease(ws.sftpHostID)
	if !ok {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := ws.sftpMgr.Mkdir(ctx, lease, target)
		a.updateUI(func() {
			if err != nil {
				a.pushToast(i18n.T("t_ssh_toast_mkdir_failed"), i18n.FormatError(err), "error")
				return
			}
			ws.sftpNewDirName = ""
			a.pushToast(i18n.T("t_ssh_toast_mkdir_success"), target, "success")
			a.loadSFTPDirAsync(ws.sftpHostID, ws.sftpPath)
		})
	}()
}

func (a *Module) deleteSFTPEntryAsync(entry sftpEntry) {
	ws := a.sshWS
	if ws == nil || ws.sftpHostID == "" {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	if a.isDemo() {
		kept := make([]sftpEntry, 0, len(ws.sftpEntries))
		for _, e := range ws.sftpEntries {
			if e.Path != entry.Path {
				kept = append(kept, e)
			}
		}
		ws.sftpEntries = kept
		ws.sftpEntriesRev++
		a.pushToast(i18n.T("t_ssh_toast_sftp_deleted_demo"), entry.Name, "info")
		return
	}
	lease, ok := ws.pool.GetActiveLease(ws.sftpHostID)
	if !ok {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := ws.sftpMgr.Remove(ctx, lease, entry.Path)
		a.updateUI(func() {
			if err != nil {
				a.pushToast(i18n.T("t_ssh_toast_sftp_delete_failed"), i18n.FormatError(err), "error")
				return
			}
			a.pushToast(i18n.T("t_ssh_toast_sftp_deleted"), entry.Name, "success")
			a.loadSFTPDirAsync(ws.sftpHostID, ws.sftpPath)
		})
	}()
}

// --- 端口转发控制 ---

func (a *Module) autoStartHostTunnels(host sshcore.HostProfile) {
	ws := a.sshWS
	if ws == nil || ws.tunnels == nil || a.isSSHVaultLocked() {
		return
	}
	effective, _ := a.resolveEffectiveHostWithSecrets(host, ws.folders)
	var rules []sshcore.TunnelRule
	for _, r := range ws.tunnelRules {
		if r.HostID == effective.ID && r.AutoStart && !ws.tunnels.IsRunning(r.ID) {
			rules = append(rules, r)
		}
	}
	manager := ws.tunnels
	if len(rules) > 0 {
		go func() {
			for _, rule := range rules {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				_, _ = manager.Start(ctx, rule, effective)
				cancel()
			}
		}()
	}
}

func (a *Module) toggleTunnelAsync(rule sshcore.TunnelRule) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if a.isDemo() {
		if ws.demoTunnelsOn[rule.ID] {
			ws.demoTunnelsOn[rule.ID] = false
			a.pushToast(i18n.T("t_ssh_toast_tunnel_stopped_demo"), rule.Name, "info")
			return
		}
		if a.guardSSHVaultLocked() {
			return
		}
		a.touchSSHVaultActivity()
		ws.demoTunnelsOn[rule.ID] = true
		a.pushToast(i18n.T("t_ssh_toast_tunnel_started_demo"), rule.Name, "success")
		return
	}
	if ws.tunnels != nil && ws.tunnels.IsRunning(rule.ID) {
		ws.tunnels.Stop(rule.ID)
		a.pushToast(i18n.T("t_ssh_toast_tunnel_stopped"), rule.Name, "info")
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	host, ok := a.findSSHHost(rule.HostID)
	if !ok {
		a.pushToast(i18n.T("t_ssh_toast_tunnel_host_not_found"), "", "error")
		return
	}
	effective, _ := a.resolveEffectiveHostWithSecrets(host, ws.folders)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		st, err := ws.tunnels.Start(ctx, rule, effective)
		a.updateUI(func() {
			if err != nil {
				a.pushToast(i18n.T("t_ssh_toast_tunnel_start_failed"), i18n.FormatError(err), "error")
				return
			}
			a.pushToast(i18n.T("t_ssh_toast_tunnel_running"), fmt.Sprintf("%s (%s)", rule.Name, st.ListenAddr), "success")
		})
	}()
}

// --- 远端主机资源监控 & AgentDeck 远端 Agent 环境联动 ---

func (a *Module) recordSSHStatsSampleLocked(hostID string, st sshcore.RemoteStats) {
	ws := a.sshWS
	if ws == nil || hostID == "" {
		return
	}
	if ws.statsHistory == nil {
		ws.statsHistory = map[string]*sshHostHistory{}
	}
	h := ws.statsHistory[hostID]
	if h == nil {
		h = &sshHostHistory{}
		ws.statsHistory[hostID] = h
	}
	memPct := float32(0)
	if st.MemTotalMB > 0 {
		memPct = float32(float64(st.MemUsedMB) * 100.0 / float64(st.MemTotalMB))
	}
	h.CPU = appendBoundedFloat32(h.CPU, float32(st.CPUPercent), sshStatsHistoryCap)
	h.Mem = appendBoundedFloat32(h.Mem, memPct, sshStatsHistoryCap)
	h.NetRx = appendBoundedInt64(h.NetRx, st.NetRxBPS, sshStatsHistoryCap)
	h.NetTx = appendBoundedInt64(h.NetTx, st.NetTxBPS, sshStatsHistoryCap)
}

func appendBoundedFloat32(s []float32, v float32, capMax int) []float32 {
	if v < 0 {
		v = 0
	}
	if v > 100 {
		v = 100
	}
	s = append(s, v)
	if len(s) > capMax {
		s = append([]float32(nil), s[len(s)-capMax:]...)
	}
	return s
}

func appendBoundedInt64(s []int64, v int64, capMax int) []int64 {
	if v < 0 {
		v = 0
	}
	s = append(s, v)
	if len(s) > capMax {
		s = append([]int64(nil), s[len(s)-capMax:]...)
	}
	return s
}

func (a *Module) refreshRemoteStatsAsync(hostID string, alsoSyncAgents bool) {
	a.updateUI(func() {
		ws := a.sshWS
		if ws == nil || hostID == "" {
			return
		}
		if a.isDemo() {
			a.pushToast(i18n.T("t_ssh_toast_monitor_refreshed_demo"), i18n.T("t_ssh_toast_monitor_refreshed_demo_desc"), "info")
			return
		}
		lease, ok := ws.pool.GetActiveLease(hostID)
		if !ok {
			return
		}
		if ws.statsLoading[hostID] {
			return
		}
		ws.statsLoading[hostID] = true
		prevCopy, hasPrev := ws.statsByHost[hostID]
		canWrite := a.isWritable() && ws.store != nil
		hub := a.hub()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			var prevPtr *sshcore.RemoteStats
			if hasPrev {
				prevPtr = &prevCopy
			}
			stats, err := sshcore.CollectRemoteStatsWithPrev(ctx, lease, prevPtr)
			if err == nil {
				if stats.OSFamily != "" && canWrite {
					_ = ws.store.TouchHostUsed(hostID, stats.OSFamily)
				}
				// 将远端主机监控指标异步持久化至 DuckDB 2.0 时序分析表
				if hub != nil && hub.Analytics != nil {
					_ = hub.Analytics.AppendSSHMetric(storage.SSHMetricRecord{
						TimestampMs: time.Now().UnixMilli(),
						HostID:      hostID,
						CPUPercent:  stats.CPUPercent,
						MemUsedMB:   stats.MemUsedMB,
						MemTotalMB:  stats.MemTotalMB,
						Load1:       stats.Load1,
						DiskPercent: float64(stats.DiskPercent),
					})
				}
			}
			a.updateUI(func() {
				ws.statsLoading[hostID] = false
				current, active := ws.pool.GetActiveLease(hostID)
				if err == nil && active && current == lease {
					ws.statsByHost[hostID] = stats
					a.recordSSHStatsSampleLocked(hostID, stats)
				}
				a.bumpTerm()
			})
			if alsoSyncAgents {
				var stPtr *sshcore.RemoteStats
				if err == nil {
					stPtr = &stats
				}
				a.syncRemoteAgentsWithStats(lease, stPtr)
			}
		}()
	})
}

// SyncRemoteHostAgentsAsync 主动通过 SFTP 扫描指定在线 SSH 主机的 AI Agent 与 Rules 并挂入全局工作台
func (a *Module) SyncRemoteHostAgentsAsync(hostID string) {
	ws := a.sshWS
	if ws == nil || hostID == "" {
		return
	}
	if a.isDemo() {
		a.pushToast(i18n.T("t_ssh_toast_remote_agents_synced_demo"), i18n.T("t_ssh_toast_remote_agents_synced_demo_desc"), "success")
		return
	}
	lease, ok := ws.pool.GetActiveLease(hostID)
	if !ok {
		a.pushToast(i18n.T("t_ssh_toast_connect_host_first"), "", "warning")
		return
	}
	var stPtr *sshcore.RemoteStats
	if st, ok := ws.statsByHost[hostID]; ok {
		stCopy := st
		stPtr = &stCopy
	}
	go a.syncRemoteAgentsWithStats(lease, stPtr)
}

func (a *Module) syncRemoteAgentsWithStats(lease *sshcore.Lease, stats *sshcore.RemoteStats) {
	ws := a.sshWS
	if ws == nil || ws.sftpMgr == nil || lease == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	disc, err := ws.sftpMgr.DiscoverRemoteHost(ctx, lease, stats)
	if err != nil {
		return
	}

	a.updateUI(func() {
		a.applyRemoteDiscoveryResult(lease.HostID, disc)
	})
}

func (a *Module) applyRemoteDiscoveryResult(hostID string, disc sftpRemoteDiscoveryResult) {
	sessList := append([]model.SessionMeta(nil), disc.Sessions...)
	sort.Slice(sessList, func(i, j int) bool {
		if sessList[i].LastActiveAt != sessList[j].LastActiveAt {
			return sessList[i].LastActiveAt > sessList[j].LastActiveAt
		}
		return sessList[i].Key < sessList[j].Key
	})
	rulesCopy := append([]model.RuleFile(nil), disc.Rules...)

	a.remoteMu.Lock()
	a.ensureRemoteMaps()
	envID := disc.Env.ID
	a.remoteEnvs[envID] = disc.Env
	a.remoteAgents[envID] = append([]registry.DiscoveredAgent(nil), disc.Agents...)
	a.remoteRules[envID] = append([]model.RuleFile(nil), rulesCopy...)
	a.remoteSessions[envID] = append([]model.SessionMeta(nil), sessList...)
	a.remoteMCP[envID] = append([]sftpRemoteMCPServer(nil), disc.MCPServers...)
	a.remoteMu.Unlock()

	if a.sshWS != nil && hostID != "" {
		a.sshWS.remoteSynced[hostID] = true
	}
	if a.host != nil && a.host.Events() != nil {
		now := time.Now()
		uistore.Publish(a.host.Events(), host.RemoteHostSyncEvent{
			Env:      disc.Env,
			Sessions: sessList,
			Rules:    rulesCopy,
		})
		if len(disc.Agents) > 0 {
			uistore.Publish(a.host.Events(), host.AgentsRefreshedEvent{At: now, Count: len(disc.Agents)})
		}
		if len(disc.Sessions) > 0 {
			uistore.Publish(a.host.Events(), host.SessionsRefreshedEvent{At: now, Count: len(disc.Sessions)})
		}
	}
	if len(disc.Agents) > 0 || len(disc.Sessions) > 0 {
		a.pushToast(
			i18n.T("t_ssh_toast_remote_agents_synced"),
			i18n.Tn("t_ssh_toast_remote_agents_synced_desc", len(disc.Agents), i18n.Args{"host": disc.Env.Label}),
			"success",
		)
	}
}

// --- 弹窗提交：主机 / 文件夹 / 隧道 / 导入 / 快捷命令 ---

func (a *Module) openNewHostModal(folderID string) {
	a.touchSSHVaultActivity()
	a.cancelHostModalTest()
	ports := a.sshWS.serialPorts
	if len(ports) == 0 && !a.isDemo() {
		ports = sshcore.ListSerialPorts()
		a.sshWS.serialPorts = ports
	}
	defSerial := "COM1"
	if len(ports) > 0 {
		defSerial = ports[0].Name
	}
	a.sshWS.hostModal = sshHostModalState{
		Open:                  true,
		FolderID:              folderID,
		Protocol:              sshcore.ProtocolSSH,
		PortText:              "22",
		User:                  "",
		AuthType:              sshcore.AuthPassword,
		ProxyType:             sshcore.ProxyNone,
		KeepAliveTxt:          "0",
		TimeoutTxt:            "0",
		FollowSFTP:            a.sshCfg.AutoFollowSFTP,
		InheritFolderDefaults: true,
		SerialPort:            defSerial,
		SerialBaudTxt:         "115200",
		SerialDataBits:        8,
		SerialStopBits:        1,
		SerialParity:          "none",
		SerialFlow:            "none",
		RDPWidthTxt:           "1920",
		RDPHeightTxt:          "1080",
		RDPClipboard:          true,
		ExecNamespace:         "default",
		ExecShell:             "/bin/sh",
	}
}

func (a *Module) openEditHostModal(h sshcore.HostProfile) {
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	a.cancelHostModalTest()
	h = a.hydrateHostOnly(h)
	pPort := ""
	if h.ProxyPort > 0 {
		pPort = strconv.Itoa(h.ProxyPort)
	}
	hasAdv := h.KeepAliveSec != 0 || h.ConnectTimeoutSec > 0 || strings.TrimSpace(h.TermType) != "" || h.ForwardAgent || h.EnableX11 || strings.TrimSpace(h.EnvVars) != "" || strings.TrimSpace(h.TOTPSecret) != "" || strings.TrimSpace(h.TmuxSession) != "" || strings.TrimSpace(h.AutoMacroID) != ""
	sPort, sBaud, sData, sStop, sParity, sFlow, sHex := "COM1", "115200", 8, 1, "none", "none", false
	if sc := h.ProtocolCfg.Serial; sc != nil {
		sPort = firstNonEmpty(sc.PortName, h.Host, "COM1")
		if sc.BaudRate > 0 {
			sBaud = strconv.Itoa(sc.BaudRate)
		}
		if sc.DataBits > 0 {
			sData = sc.DataBits
		}
		if sc.StopBits > 0 {
			sStop = sc.StopBits
		}
		sParity = firstNonEmpty(sc.Parity, "none")
		sFlow = firstNonEmpty(sc.FlowControl, "none")
		sHex = sc.HexView
	}
	rDom, rW, rH, rFull, rDrv, rClip, rAdm := "", "1920", "1080", false, false, true, false
	if rc := h.ProtocolCfg.RDP; rc != nil {
		rDom = rc.Domain
		if rc.Width > 0 {
			rW = strconv.Itoa(rc.Width)
		}
		if rc.Height > 0 {
			rH = strconv.Itoa(rc.Height)
		}
		rFull = rc.Fullscreen
		rDrv = rc.DriveRedirect
		rClip = rc.ClipboardRedirect
		rAdm = rc.AdminSession
	}
	eSSH, eCont, eNS, ePod, eCtx, eSh := "", "", "default", "", "", "/bin/sh"
	if ec := h.ProtocolCfg.Exec; ec != nil {
		eSSH = ec.SSHHostID
		eCont = ec.Container
		eNS = firstNonEmpty(ec.Namespace, "default")
		ePod = ec.Pod
		eCtx = ec.KubeContext
		eSh = firstNonEmpty(ec.Shell, "/bin/sh")
	}
	a.sshWS.hostModal = sshHostModalState{
		Open:                  true,
		EditID:                h.ID,
		FolderID:              h.FolderID,
		Name:                  h.Name,
		Protocol:              h.EffectiveProtocol(),
		Host:                  h.Host,
		PortText:              strconv.Itoa(h.EffectivePort()),
		User:                  h.User,
		AuthType:              h.AuthType,
		Password:              h.Password,
		KeyID:                 h.KeyID,
		KeyPath:               h.KeyPath,
		Passphrase:            h.Passphrase,
		TOTPSecret:            h.TOTPSecret,
		EnvTier:               h.EnvTier,
		TagsText:              strings.Join(h.Tags, ", "),
		TmuxSession:           h.TmuxSession,
		JumpHostID:            h.JumpHostID,
		ProxyType:             h.ProxyType,
		ProxyHost:             h.ProxyHost,
		ProxyPortTxt:          pPort,
		ProxyUser:             h.ProxyUser,
		ProxyPass:             h.ProxyPass,
		ProxyCommand:          h.ProxyCommand,
		ShowAdvanced:          hasAdv,
		KeepAliveTxt:          strconv.Itoa(h.KeepAliveSec),
		TimeoutTxt:            strconv.Itoa(h.ConnectTimeoutSec),
		TermType:              h.TermType,
		ForwardAgent:          h.ForwardAgent,
		EnableX11:             h.EnableX11,
		EnvVars:               h.EnvVars,
		StartupCmd:            h.StartupCmd,
		AutoMacroID:           h.AutoMacroID,
		FollowSFTP:            h.FollowSFTP,
		Pinned:                h.Pinned,
		InheritFolderDefaults: h.InheritFolderDefaults,
		Color:                 h.Color,
		SerialPort:            sPort,
		SerialBaudTxt:         sBaud,
		SerialDataBits:        sData,
		SerialStopBits:        sStop,
		SerialParity:          sParity,
		SerialFlow:            sFlow,
		SerialHexView:         sHex,
		RDPDomain:             rDom,
		RDPWidthTxt:           rW,
		RDPHeightTxt:          rH,
		RDPFullscreen:         rFull,
		RDPDrive:              rDrv,
		RDPClipboard:          rClip,
		RDPAdmin:              rAdm,
		ExecSSHHostID:         eSSH,
		ExecContainer:         eCont,
		ExecNamespace:         eNS,
		ExecPod:               ePod,
		ExecKubeCtx:           eCtx,
		ExecShell:             eSh,
		OrigSortOrder:         h.SortOrder,
		OrigOSFamily:          h.OSFamily,
		OrigLastUsedAt:        h.LastUsedAt,
		OrigCreatedAt:         h.CreatedAt,
		OrigKeyContent:        h.KeyContent,
		Notes:                 h.Notes,
	}
}

func (a *Module) openNewFolderModal(parentID string) {
	a.touchSSHVaultActivity()
	a.sshWS.folderModal = sshFolderModalState{
		Open:             true,
		ParentID:         parentID,
		DefaultProxyType: sshcore.ProxyNone,
		OrigExpanded:     true,
	}
}

func (a *Module) openEditFolderModal(f sshcore.Folder) {
	if (f.DefaultProxyPass != "" || f.HasDefaultProxyPass) && a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	f = a.hydrateFolderOnly(f)
	pPort := ""
	if f.DefaultProxyPort > 0 {
		pPort = strconv.Itoa(f.DefaultProxyPort)
	}
	a.sshWS.folderModal = sshFolderModalState{
		Open:                true,
		EditID:              f.ID,
		ParentID:            f.ParentID,
		Name:                f.Name,
		Color:               f.Color,
		DefaultEnvTier:      f.DefaultEnvTier,
		DefaultUser:         f.DefaultUser,
		DefaultJumpHostID:   f.DefaultJumpHostID,
		DefaultKeyID:        f.DefaultKeyID,
		DefaultProxyType:    f.DefaultProxyType,
		DefaultProxyHost:    f.DefaultProxyHost,
		DefaultProxyPortTxt: pPort,
		DefaultProxyUser:    f.DefaultProxyUser,
		DefaultProxyPass:    f.DefaultProxyPass,
		DefaultProxyCommand: f.DefaultProxyCommand,
		ShowInherit:         f.HasInheritedDefaults(),
		OrigSortOrder:       f.SortOrder,
		OrigExpanded:        f.Expanded,
		OrigCreatedAt:       f.CreatedAt,
	}
}

func (a *Module) buildHostProfileFromModal(m *sshHostModalState) sshcore.HostProfile {
	proto := m.Protocol
	if proto == "" {
		proto = sshcore.ProtocolSSH
	}
	port, err := strconv.Atoi(strings.TrimSpace(m.PortText))
	if err != nil || port <= 0 || port > 65535 {
		switch proto {
		case sshcore.ProtocolTelnet:
			port = 23
		case sshcore.ProtocolRDP:
			port = 3389
		default:
			port = 22
		}
	}
	proxyPort, _ := strconv.Atoi(strings.TrimSpace(m.ProxyPortTxt))
	keepAlive, _ := strconv.Atoi(strings.TrimSpace(m.KeepAliveTxt))
	if keepAlive < -1 {
		keepAlive = -1
	}
	if keepAlive > 300 {
		keepAlive = 300
	}
	timeoutSec, _ := strconv.Atoi(strings.TrimSpace(m.TimeoutTxt))
	if timeoutSec < 0 {
		timeoutSec = 0
	}
	if timeoutSec > 120 {
		timeoutSec = 120
	}

	keyID := strings.TrimSpace(m.KeyID)
	passphrase := m.Passphrase
	if keyID != "" {
		passphrase = ""
	}

	var protoCfg sshcore.ProtocolConfig
	hostAddr := strings.TrimSpace(m.Host)
	switch proto {
	case sshcore.ProtocolSerial:
		baud, _ := strconv.Atoi(strings.TrimSpace(m.SerialBaudTxt))
		if baud <= 0 {
			baud = 115200
		}
		sp := firstNonEmpty(strings.TrimSpace(m.SerialPort), hostAddr)
		hostAddr = sp
		protoCfg.Serial = &sshcore.SerialConfig{
			PortName:    sp,
			BaudRate:    baud,
			DataBits:    max(5, m.SerialDataBits),
			StopBits:    max(1, m.SerialStopBits),
			Parity:      firstNonEmpty(m.SerialParity, "none"),
			FlowControl: firstNonEmpty(m.SerialFlow, "none"),
			HexView:     m.SerialHexView,
		}
	case sshcore.ProtocolRDP:
		rw, _ := strconv.Atoi(strings.TrimSpace(m.RDPWidthTxt))
		rh, _ := strconv.Atoi(strings.TrimSpace(m.RDPHeightTxt))
		protoCfg.RDP = &sshcore.RDPConfig{
			Domain:            strings.TrimSpace(m.RDPDomain),
			Width:             rw,
			Height:            rh,
			Fullscreen:        m.RDPFullscreen,
			DriveRedirect:     m.RDPDrive,
			ClipboardRedirect: m.RDPClipboard,
			AdminSession:      m.RDPAdmin,
		}
	case sshcore.ProtocolDocker:
		cont := firstNonEmpty(strings.TrimSpace(m.ExecContainer), hostAddr)
		hostAddr = cont
		protoCfg.Exec = &sshcore.ExecTargetConfig{
			SSHHostID: strings.TrimSpace(m.ExecSSHHostID),
			Container: cont,
			Shell:     firstNonEmpty(strings.TrimSpace(m.ExecShell), "/bin/sh"),
		}
	case sshcore.ProtocolK8s:
		pod := firstNonEmpty(strings.TrimSpace(m.ExecPod), hostAddr)
		hostAddr = pod
		protoCfg.Exec = &sshcore.ExecTargetConfig{
			SSHHostID:   strings.TrimSpace(m.ExecSSHHostID),
			Container:   strings.TrimSpace(m.ExecContainer),
			Namespace:   firstNonEmpty(strings.TrimSpace(m.ExecNamespace), "default"),
			Pod:         pod,
			KubeContext: strings.TrimSpace(m.ExecKubeCtx),
			Shell:       firstNonEmpty(strings.TrimSpace(m.ExecShell), "/bin/sh"),
		}
	}

	return sshcore.HostProfile{
		ID:                    m.EditID,
		FolderID:              m.FolderID,
		Name:                  strings.TrimSpace(m.Name),
		Protocol:              proto,
		Host:                  hostAddr,
		Port:                  port,
		User:                  strings.TrimSpace(m.User),
		AuthType:              m.AuthType,
		Password:              m.Password,
		KeyID:                 keyID,
		KeyPath:               strings.TrimSpace(m.KeyPath),
		KeyContent:            m.OrigKeyContent,
		Passphrase:            passphrase,
		TOTPSecret:            sshcore.NormalizeTOTPSecret(m.TOTPSecret),
		HasPassword:           m.Password != "",
		HasKeyContent:         m.OrigKeyContent != "",
		HasPassphrase:         passphrase != "",
		HasTOTPSecret:         strings.TrimSpace(m.TOTPSecret) != "",
		HasProxyPass:          m.ProxyPass != "",
		SecretsLoaded:         true,
		EnvTier:               strings.TrimSpace(m.EnvTier),
		Tags:                  parseSSHTagsText(m.TagsText),
		TmuxSession:           strings.TrimSpace(m.TmuxSession),
		JumpHostID:            m.JumpHostID,
		ProxyType:             m.ProxyType,
		ProxyHost:             strings.TrimSpace(m.ProxyHost),
		ProxyPort:             proxyPort,
		ProxyUser:             strings.TrimSpace(m.ProxyUser),
		ProxyPass:             m.ProxyPass,
		ProxyCommand:          strings.TrimSpace(m.ProxyCommand),
		KeepAliveSec:          keepAlive,
		ConnectTimeoutSec:     timeoutSec,
		TermType:              strings.TrimSpace(m.TermType),
		ForwardAgent:          m.ForwardAgent,
		EnableX11:             m.EnableX11,
		EnvVars:               strings.TrimSpace(m.EnvVars),
		StartupCmd:            strings.TrimSpace(m.StartupCmd),
		AutoMacroID:           strings.TrimSpace(m.AutoMacroID),
		FollowSFTP:            m.FollowSFTP,
		Pinned:                m.Pinned,
		InheritFolderDefaults: m.InheritFolderDefaults,
		Color:                 strings.TrimSpace(m.Color),
		ProtocolCfg:           protoCfg,
		Notes:                 strings.TrimSpace(m.Notes),
		OSFamily:              m.OrigOSFamily,
		SortOrder:             m.OrigSortOrder,
		LastUsedAt:            m.OrigLastUsedAt,
		CreatedAt:             m.OrigCreatedAt,
	}
}

func parseSSHTagsText(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	parts := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == ',' || r == ';' || r == 0xFF0C || r == 0x3001
	})
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		tag := strings.TrimSpace(part)
		if tag == "" {
			continue
		}
		key := strings.ToLower(tag)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, tag)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (a *Module) cancelHostModalTest() {
	if a.sshWS == nil {
		return
	}
	m := &a.sshWS.hostModal
	if m.TestCancel != nil {
		m.TestCancel()
		m.TestCancel = nil
	}
	m.Testing = false
	m.TestSeq++
}

func (a *Module) testHostModalConnectionAsync() {
	if a.sshWS == nil {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	m := &a.sshWS.hostModal
	a.cancelHostModalTest()
	prof := a.buildHostProfileFromModal(m)
	if prof.Host == "" {
		m.TestResult = &sshcore.ConnectionTestResult{
			Stage:    "params",
			Error:    i18n.T("t_ssh_test_err_host_required"),
			Hint:     i18n.T("t_ssh_test_hint_host_required"),
			TestedAt: time.Now(),
		}
		return
	}
	effective, _ := a.resolveEffectiveHostWithSecrets(prof, a.sshWS.folders)
	m.ErrMsg = ""

	if a.isDemo() {
		res := a.buildDemoConnTestResult(effective)
		res.HostID = prof.ID
		m.TestResult = &res
		if prof.ID != "" {
			a.sshWS.testResults[prof.ID] = res
		}
		return
	}

	m.Testing = true
	m.TestResult = nil
	seq := m.TestSeq
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	m.TestCancel = cancel
	pool := a.sshWS.pool

	go func() {
		defer cancel()
		res := pool.TestConnection(ctx, effective, true)
		res.HostID = prof.ID
		a.updateUI(func() {
			if a.sshWS == nil || a.sshWS.hostModal.TestSeq != seq {
				return
			}
			a.sshWS.hostModal.Testing = false
			a.sshWS.hostModal.TestCancel = nil
			resCopy := res
			a.sshWS.hostModal.TestResult = &resCopy
			if prof.ID != "" {
				a.sshWS.testResults[prof.ID] = res
			}
		})
	}()
}

func (a *Module) resetModalHostKnownKeyAndRetest() {
	m := &a.sshWS.hostModal
	prof := a.buildHostProfileFromModal(m)
	if m.TestResult.HostKeyMismatchAddr != sshHostAddress(prof) {
		a.testHostModalConnectionAsync()
		return
	}
	seq := m.TestSeq
	a.resetHostKnownKey(prof, func() {
		if m.Open && m.TestSeq == seq && sshHostAddress(a.buildHostProfileFromModal(m)) == sshHostAddress(prof) {
			a.testHostModalConnectionAsync()
		}
	})
}

func (a *Module) resetHostKnownKey(host sshcore.HostProfile, onReset func()) {
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	a.deleteKnownHostAsync(sshHostAddress(host), func(err error) {
		if err != nil {
			a.pushToast(i18n.T("t_ssh_toast_reset_fp_failed"), a.maskFreeText(i18n.FormatError(err)), "error")
			return
		}
		a.pushToast(i18n.T("t_ssh_toast_reset_fp_done"), a.maskSSHEndpoint(host.EndpointLabel()), "info")
		if onReset != nil {
			onReset()
		}
	})
}

// 只按握手实际失配的地址清理，目标主机与跳板机可能不同。
func (a *Module) clearHostKeyMismatchState(hostAddr string) {
	ws := a.sshWS
	termChanged := false
	for _, tab := range ws.tabs {
		if tab.HostKeyChanged != nil && tab.HostKeyChanged.HostAddr == hostAddr {
			tab.HostKeyChanged = nil
			tab.StatusText = i18n.T("t_ssh_toast_disconnected")
			termChanged = true
		}
	}
	if termChanged {
		a.bumpTerm()
	}
	treeChanged := false
	for id, tr := range ws.testResults {
		if tr.HostKeyMismatchAddr == hostAddr {
			delete(ws.testResults, id)
			treeChanged = true
		}
	}
	if treeChanged {
		ws.treeRev++
		a.bumpTree()
	}
	if res := ws.hostModal.TestResult; res != nil && res.HostKeyMismatchAddr == hostAddr {
		ws.hostModal.TestResult = nil
		a.bumpModal()
	}
	if a.isDemo() {
		return
	}
	m := &ws.keyVaultModal
	m.AppKnownHostsLoaded = false
	if m.Open && m.Tab == 3 {
		a.loadAppKnownHosts()
	} else {
		ws.knownHostsLoad.Cancel()
	}
}

func (a *Module) testSavedHostAsync(host sshcore.HostProfile) {
	ws := a.sshWS
	if ws == nil || host.ID == "" {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	effective, _ := a.resolveEffectiveHostWithSecrets(host, ws.folders)
	if a.isDemo() {
		res := a.buildDemoConnTestResult(effective)
		res.HostID = host.ID
		ws.testResults[host.ID] = res
		if res.OK {
			a.pushToast(i18n.T("t_ssh_toast_test_pass_demo"), fmt.Sprintf("%s · %dms · %s", host.Name, res.TotalMs, res.ServerVersion), "success")
		} else {
			a.pushToast(i18n.T("t_ssh_toast_test_fail_demo"), fmt.Sprintf("%s · %s", host.Name, res.Error), "error")
		}
		return
	}
	if ws.testingHost[host.ID] {
		return
	}
	ws.testingHost[host.ID] = true
	pool := ws.pool
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		res := pool.TestConnection(ctx, effective, true)
		res.HostID = host.ID
		a.updateUI(func() {
			delete(ws.testingHost, host.ID)
			ws.testResults[host.ID] = res
			if res.OK {
				sftpTxt := i18n.T("t_ssh_test_sftp_ready")
				if !res.SFTPOK {
					sftpTxt = i18n.T("t_ssh_test_sftp_unavailable")
				}
				a.pushToast(i18n.T("t_ssh_toast_test_pass"), fmt.Sprintf("%s · %dms · %s", a.sshHostLabel(host), res.TotalMs, sftpTxt), "success")
			} else {
				a.pushToast(i18n.T("t_ssh_toast_test_fail"), fmt.Sprintf("%s · %s", a.sshHostLabel(host), a.maskFreeText(firstNonEmpty(res.Hint, res.Error))), "error")
			}
		})
	}()
}

func (a *Module) testAllHostsAsync() {
	ws := a.sshWS
	if ws == nil || len(ws.hosts) == 0 || ws.batchTesting {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	hostsCopy := append([]sshcore.HostProfile(nil), ws.hosts...)
	foldersSnap := append([]sshcore.Folder(nil), ws.folders...)
	folderByID := make(map[string]sshcore.Folder, len(foldersSnap))
	for _, f := range foldersSnap {
		folderByID[f.ID] = f
	}
	if a.isDemo() {
		okCnt := 0
		for _, h := range hostsCopy {
			eff, _ := sshcore.ResolveEffectiveHostWithMap(h, folderByID)
			res := a.buildDemoConnTestResult(eff)
			res.HostID = h.ID
			ws.testResults[h.ID] = res
			if res.OK {
				okCnt++
			}
		}
		a.pushToast(i18n.T("t_ssh_toast_batch_test_done_demo"), i18n.Tf("t_ssh_toast_batch_test_summary", i18n.Args{"ok": okCnt, "total": len(hostsCopy)}), "success")
		return
	}

	ws.batchTesting = true
	for _, h := range hostsCopy {
		ws.testingHost[h.ID] = true
	}
	pool := ws.pool

	go func() {
		sem := make(chan struct{}, 4)
		doneCh := make(chan sshcore.ConnectionTestResult, len(hostsCopy))
		for _, h := range hostsCopy {
			hc := h
			sem <- struct{}{}
			go func() {
				defer func() { <-sem }()
				ctx, cancel := context.WithTimeout(sshcore.WithInteractiveAuth(context.Background(), false), 10*time.Second)
				defer cancel()
				eff, _ := sshcore.ResolveEffectiveHostWithMap(hc, folderByID)
				res := pool.TestConnection(ctx, eff, false)
				res.HostID = hc.ID
				doneCh <- res
			}()
		}

		okCnt := 0
		for range hostsCopy {
			res := <-doneCh
			if res.OK {
				okCnt++
			}
			rCopy := res
			a.updateUI(func() {
				delete(ws.testingHost, rCopy.HostID)
				ws.testResults[rCopy.HostID] = rCopy
			})
		}
		a.updateUI(func() {
			ws.batchTesting = false
			kind := "success"
			if okCnt < len(hostsCopy) {
				kind = "warning"
			}
			a.pushToast(i18n.T("t_ssh_toast_batch_test_done"), i18n.Tf("t_ssh_toast_batch_test_summary", i18n.Args{"ok": okCnt, "total": len(hostsCopy)}), kind)
		})
	}()
}

func (a *Module) buildDemoConnTestResult(prof sshcore.HostProfile) sshcore.ConnectionTestResult {
	lowHost := strings.ToLower(strings.TrimSpace(prof.Host))
	if strings.Contains(lowHost, "fail") || strings.Contains(lowHost, "bad") || strings.Contains(lowHost, "invalid") {
		return sshcore.ConnectionTestResult{
			HostID:   prof.ID,
			Endpoint: prof.EndpointLabel(),
			OK:       false,
			Stage:    "tcp",
			TCPMs:    2004,
			TotalMs:  2004,
			Error:    i18n.Tf("t_ssh_test_demo_tcp_timeout", i18n.Args{"host": prof.Host, "port": prof.EffectivePort()}),
			Hint:     i18n.T("t_ssh_test_demo_tcp_timeout_hint"),
			TestedAt: time.Now(),
		}
	}
	tcpMs := int64(7)
	sshMs := int64(11)
	if prof.ID == "ssh-api-01" {
		tcpMs, sshMs = 19, 24
	} else if prof.ID == "ssh-bastion" {
		tcpMs, sshMs = 5, 8
	} else if prof.ID == "ssh-gpu-02" {
		tcpMs, sshMs = 8, 13
	}
	var jumps []string
	if prof.JumpHostID != "" {
		if jh, ok := a.findSSHHost(prof.JumpHostID); ok {
			jumps = []string{jh.Name}
		}
	}
	return sshcore.ConnectionTestResult{
		HostID:          prof.ID,
		Endpoint:        prof.EndpointLabel(),
		OK:              true,
		Stage:           "ok",
		TCPMs:           tcpMs,
		SSHMs:           sshMs,
		SFTPMs:          4,
		TotalMs:         tcpMs + sshMs + 4,
		ServerVersion:   "SSH-2.0-OpenSSH_9.6p1 Ubuntu-3ubuntu13.5",
		HostKeyType:     "ssh-ed25519",
		HostFingerprint: "SHA256:k9xP2vL8mQ4rT7nW1yB5cF0hJ3dG6sA8eU2iO9pR4qE",
		HostKeyStatus:   "matched",
		JumpChain:       jumps,
		SFTPOK:          true,
		TestedAt:        time.Now(),
	}
}

func (a *Module) commitHostModal() {
	m := &a.sshWS.hostModal
	prof := a.buildHostProfileFromModal(m)
	if prof.Host == "" {
		m.ErrMsg = i18n.T("t_ssh_modal_err_host_required")
		return
	}
	if prof.Name == "" {
		prof.Name = prof.Host
	}

	if a.isDemo() {
		if prof.ID == "" {
			prof.ID = "demo-ssh-" + uuid.NewString()[:6]
			a.sshWS.hosts = append(a.sshWS.hosts, prof)
		} else {
			for i := range a.sshWS.hosts {
				if a.sshWS.hosts[i].ID == prof.ID {
					a.sshWS.hosts[i] = prof
					break
				}
			}
		}
		a.sshWS.treeRev++
		m.Open = false
		a.pushToast(i18n.T("t_ssh_toast_host_saved_demo"), prof.Name, "success")
		return
	}

	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		m.ErrMsg = ro
		return
	}
	saved, serr := a.sshWS.store.SaveHost(prof)
	if serr != nil {
		m.ErrMsg = i18n.FormatError(serr)
		return
	}
	a.reloadSSHHostsOnly()
	a.sshWS.selectedHostID = saved.ID
	m.Open = false
	a.pushToast(i18n.T("t_ssh_toast_host_saved"), saved.Name+" (Windows DPAPI)", "success")
}

func (a *Module) commitFolderModal() {
	m := &a.sshWS.folderModal
	name := strings.TrimSpace(m.Name)
	if name == "" {
		m.ErrMsg = i18n.T("t_ssh_modal_err_folder_required")
		return
	}
	pPort, _ := strconv.Atoi(strings.TrimSpace(m.DefaultProxyPortTxt))
	fld := sshcore.Folder{
		ID:                  m.EditID,
		ParentID:            m.ParentID,
		Name:                name,
		Color:               strings.TrimSpace(m.Color),
		DefaultEnvTier:      strings.TrimSpace(m.DefaultEnvTier),
		DefaultUser:         strings.TrimSpace(m.DefaultUser),
		DefaultJumpHostID:   strings.TrimSpace(m.DefaultJumpHostID),
		DefaultKeyID:        strings.TrimSpace(m.DefaultKeyID),
		DefaultProxyType:    m.DefaultProxyType,
		DefaultProxyHost:    strings.TrimSpace(m.DefaultProxyHost),
		DefaultProxyPort:    pPort,
		DefaultProxyUser:    strings.TrimSpace(m.DefaultProxyUser),
		DefaultProxyPass:    m.DefaultProxyPass,
		DefaultProxyCommand: strings.TrimSpace(m.DefaultProxyCommand),
		Expanded:            m.OrigExpanded,
		SortOrder:           m.OrigSortOrder,
		CreatedAt:           m.OrigCreatedAt,
	}
	if a.isDemo() {
		if fld.ID != "" && sshcore.IsFolderCycle(fld.ID, fld.ParentID, a.sshWS.folders) {
			m.ErrMsg = i18n.T("t_err_ssh_folder_cycle")
			return
		}
		if fld.ID == "" {
			fld.ID = "demo-fld-" + uuid.NewString()[:6]
			fld.Expanded = true
			fld.SortOrder = (len(a.sshWS.folders) + 1) * 10
			a.sshWS.folders = append(a.sshWS.folders, fld)
			a.sshWS.folderExpanded[fld.ID] = true
		} else {
			for i := range a.sshWS.folders {
				if a.sshWS.folders[i].ID == fld.ID {
					a.sshWS.folders[i] = fld
					break
				}
			}
		}
		a.sshWS.treeRev++
		a.sshWS.expandedRev++
		m.Open = false
		a.pushToast(i18n.T("t_ssh_toast_folder_created_demo"), name, "success")
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		m.ErrMsg = ro
		return
	}
	saved, err := a.sshWS.store.SaveFolder(fld)
	if err != nil {
		m.ErrMsg = i18n.FormatError(err)
		return
	}
	a.reloadSSHFoldersOnly()
	if m.EditID == "" {
		a.sshWS.folderExpanded[saved.ID] = true
		a.sshWS.expandedRev++
	}
	m.Open = false
	a.pushToast(i18n.T("t_ssh_toast_folder_saved"), saved.Name, "success")
}

func (a *Module) commitTunnelModal() {
	m := &a.sshWS.tunnelModal
	lp, _ := strconv.Atoi(strings.TrimSpace(m.ListenPortTxt))
	tp, _ := strconv.Atoi(strings.TrimSpace(m.TargetPortTxt))
	rule := sshcore.TunnelRule{
		HostID:     m.HostID,
		Name:       strings.TrimSpace(m.Name),
		Mode:       m.Mode,
		BindHost:   firstNonEmpty(strings.TrimSpace(m.BindHost), "127.0.0.1"),
		ListenPort: lp,
		TargetHost: firstNonEmpty(strings.TrimSpace(m.TargetHost), "127.0.0.1"),
		TargetPort: tp,
		AutoStart:  m.AutoStart,
	}
	if a.isDemo() {
		rule.ID = "demo-tun-" + uuid.NewString()[:6]
		if rule.Name == "" {
			rule.Name = fmt.Sprintf("%s :%d", strings.ToUpper(string(rule.Mode)), rule.ListenPort)
		}
		a.sshWS.tunnelRules = append(a.sshWS.tunnelRules, rule)
		m.Open = false
		a.pushToast(i18n.T("t_ssh_toast_tunnel_added_demo"), rule.Name, "success")
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		m.ErrMsg = ro
		return
	}
	saved, err := a.sshWS.store.SaveTunnel(rule)
	if err != nil {
		m.ErrMsg = i18n.FormatError(err)
		return
	}
	a.reloadSSHTunnelsOnly()
	m.Open = false
	a.pushToast(i18n.T("t_ssh_toast_tunnel_saved"), saved.Name, "success")
}

func (a *Module) commitSnippetModal() {
	m := &a.sshWS.snippetModal
	sn := sshcore.QuickSnippet{
		Name:      strings.TrimSpace(m.Name),
		Category:  firstNonEmpty(strings.TrimSpace(m.Category), i18n.T("t_ssh_snippet_default_category")),
		Command:   strings.TrimSpace(m.Command),
		AutoEnter: m.AutoEnter,
	}
	if sn.Name == "" || sn.Command == "" {
		m.ErrMsg = i18n.T("t_ssh_modal_err_snippet_required")
		return
	}
	if a.isDemo() {
		sn.ID = "demo-snip-" + uuid.NewString()[:6]
		a.sshWS.snippets = append(a.sshWS.snippets, sn)
		a.sshWS.snippetsRev++
		m.Open = false
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		m.ErrMsg = ro
		return
	}
	if _, err := a.sshWS.store.SaveSnippet(sn); err != nil {
		m.ErrMsg = i18n.FormatError(err)
		return
	}
	a.reloadSSHSnippetsOnly()
	m.Open = false
	a.pushToast(i18n.T("t_ssh_toast_snippet_saved"), sn.Name, "success")
}

func (a *Module) runTerminalSearch() {
	a.runTerminalSearchDebounced(0)
}

func (a *Module) runTerminalSearchDebounced(debounce time.Duration) {
	tab := a.focusedTerminalTab()
	if tab == nil || tab.session == nil || tab.widget == nil {
		return
	}
	a.touchSSHVaultActivity()
	ws := a.sshWS
	ws.searchErrText = ""

	gen := ws.searchGen.Add(1)
	query := ws.searchQuery
	if strings.TrimSpace(query) == "" {
		tab.widget.searchMatches = nil
		tab.widget.searchCurrent = 0
		tab.widget.searchGen++
		return
	}
	opts := termemu.SearchOptions{
		Query:         query,
		Regex:         ws.searchOpts.Regex,
		CaseSensitive: ws.searchOpts.CaseSensitive,
		WholeWord:     ws.searchOpts.WholeWord,
	}
	sess := tab.session
	tabID := tab.ID
	stopCh := a.stopCh

	go func() {
		if debounce > 0 {
			timer := time.NewTimer(debounce)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-stopCh:
				return
			}
			if ws.searchGen.Load() != gen {
				return
			}
		}
		matches, err := sess.SearchWithOptions(opts)
		if ws.searchGen.Load() != gen {
			return
		}
		a.updateUI(func() {
			if a.sshWS != ws || ws.searchGen.Load() != gen {
				return
			}
			curTab := ws.tabs[tabID]
			if curTab == nil || curTab.session != sess || curTab.widget == nil {
				return
			}
			if err != nil {
				ws.searchErrText = i18n.FormatError(err)
				curTab.widget.searchMatches = nil
				curTab.widget.searchCurrent = 0
				curTab.widget.searchGen++
				return
			}
			ws.searchErrText = ""
			curTab.widget.searchMatches = matches
			curTab.widget.searchCurrent = 0
			curTab.widget.searchGen++
			if len(matches) > 0 {
				sess.ScrollToAbsLine(matches[len(matches)-1].AbsLine)
				curTab.widget.searchCurrent = len(matches) - 1
			}
		})
	}()
}

func (a *Module) stepTerminalSearch(delta int) {
	tab := a.focusedTerminalTab()
	if tab == nil || tab.session == nil || tab.widget == nil || len(tab.widget.searchMatches) == 0 {
		return
	}
	a.touchSSHVaultActivity()
	n := len(tab.widget.searchMatches)
	next := (tab.widget.searchCurrent + delta + n) % n
	tab.widget.searchCurrent = next
	tab.session.ScrollToAbsLine(tab.widget.searchMatches[next].AbsLine)
}

// loadDemoSSHWorkspace 为 --demo 与无头 UI 测试装配高仿真类 MobaXterm 演示环境
func (a *Module) loadDemoSSHWorkspace() {
	ws := a.sshWS
	ws.folders = []sshcore.Folder{
		{ID: "fld-prod", Name: i18n.T("t_ssh_demo_folder_prod"), Color: "red", DefaultEnvTier: "prod", DefaultUser: "deploy", DefaultJumpHostID: "ssh-bastion", Expanded: true, SortOrder: 10},
		{ID: "fld-gpu", ParentID: "fld-prod", Name: i18n.T("t_ssh_demo_folder_gpu"), Color: "purple", DefaultKeyID: "demo-key-ed25519", Expanded: true, SortOrder: 10},
		{ID: "fld-bastion", Name: i18n.T("t_ssh_demo_folder_bastion"), Color: "blue", Expanded: true, SortOrder: 20},
	}
	for _, f := range ws.folders {
		ws.folderExpanded[f.ID] = f.Expanded
	}

	nowMs := time.Now().UnixMilli()
	ws.hosts = []sshcore.HostProfile{
		{ID: "ssh-gpu-01", FolderID: "fld-gpu", Name: "prod-gpu-01", Protocol: sshcore.ProtocolSSH, Host: "10.24.8.101", Port: 22, User: "deploy", AuthType: sshcore.AuthKey, KeyID: "demo-key-ed25519", KeyPath: `~/.ssh/id_ed25519`, EnvTier: "prod", TmuxSession: "main", JumpHostID: "ssh-bastion", FollowSFTP: true, Pinned: true, InheritFolderDefaults: true, OSFamily: "ubuntu", Tags: []string{"H100", "Claude"}, SortOrder: 10, LastUsedAt: nowMs - 60000, Notes: i18n.T("t_ssh_demo_host_gpu01_notes")},
		{ID: "ssh-gpu-02", FolderID: "fld-gpu", Name: "prod-gpu-02", Protocol: sshcore.ProtocolSSH, Host: "10.24.8.102", Port: 22, User: "", AuthType: sshcore.AuthKey, FollowSFTP: true, InheritFolderDefaults: true, OSFamily: "ubuntu", Tags: []string{"A100"}, SortOrder: 20, LastUsedAt: nowMs - 300000},
		{ID: "ssh-api-01", FolderID: "fld-prod", Name: "gateway-hk-01", Protocol: sshcore.ProtocolSSH, Host: "47.242.18.9", Port: 2222, User: "ops", AuthType: sshcore.AuthPassword, EnvTier: "staging", FollowSFTP: true, InheritFolderDefaults: false, OSFamily: "debian", Tags: []string{"Proxy"}, SortOrder: 10, LastUsedAt: nowMs - 900000},
		{ID: "ssh-bastion", FolderID: "fld-bastion", Name: "bastion-edge", Protocol: sshcore.ProtocolSSH, Host: "bastion.internal.dev", Port: 22, User: "jump", AuthType: sshcore.AuthAgent, EnvTier: "dev", FollowSFTP: false, InheritFolderDefaults: true, OSFamily: "alpine", Tags: []string{"JumpHost"}, SortOrder: 10},
	}
	ws.macros = sshcore.DefaultSampleMacros()
	ws.sftpBookmarks = []sshcore.SFTPBookmark{
		{ID: "bm-1", HostID: "ssh-gpu-01", Name: "Claude Config", RemotePath: "/home/deploy/.claude", SortOrder: 10},
		{ID: "bm-2", HostID: "ssh-gpu-01", Name: "Projects", RemotePath: "/home/deploy/projects", SortOrder: 20},
	}
	ws.extSSHHosts = []sshcore.ExternalSSHConfigHost{
		{Alias: "staging-db", Host: "10.10.0.52", Port: 22, User: "postgres", SourceFile: "~/.ssh/config"},
	}
	ws.serialPorts = []sshcore.SerialPortInfo{
		{Name: "COM3", Device: "USB-SERIAL CH340"},
	}
	ws.selectedHostID = "ssh-gpu-01"
	ws.activeHostIDs["ssh-gpu-01"] = true

	ws.tunnelRules = []sshcore.TunnelRule{
		{ID: "tun-vllm", HostID: "ssh-gpu-01", Name: i18n.T("t_ssh_demo_tunnel_vllm"), Mode: sshcore.TunnelLocal, BindHost: "127.0.0.1", ListenPort: 8000, TargetHost: "127.0.0.1", TargetPort: 8000, AutoStart: true},
		{ID: "tun-socks", HostID: "ssh-api-01", Name: i18n.T("t_ssh_demo_tunnel_socks"), Mode: sshcore.TunnelDynamic, BindHost: "127.0.0.1", ListenPort: 10808},
		{ID: "tun-gw", HostID: "ssh-gpu-01", Name: i18n.T("t_ssh_demo_tunnel_gw"), Mode: sshcore.TunnelRemote, BindHost: "127.0.0.1", ListenPort: 18787, TargetHost: "127.0.0.1", TargetPort: 18787},
	}
	ws.demoTunnelsOn["tun-vllm"] = true

	ws.snippets = []sshcore.QuickSnippet{
		{ID: "snip-1", Name: i18n.T("t_ssh_demo_snip_gpu_name"), Category: i18n.T("t_ssh_demo_snip_gpu_cat"), Command: "nvidia-smi", AutoEnter: true},
		{ID: "snip-2", Name: i18n.T("t_ssh_demo_snip_sys_name"), Category: i18n.T("t_ssh_demo_snip_sys_cat"), Command: "uname -a && free -h", AutoEnter: true},
		{ID: "snip-3", Name: i18n.T("t_ssh_demo_snip_claude_name"), Category: "AI Agent", Command: "claude", AutoEnter: true},
		{ID: "snip-4", Name: i18n.T("t_ssh_demo_snip_proj_name"), Category: i18n.T("t_ssh_demo_snip_proj_cat"), Command: "cd /home/deploy/projects", AutoEnter: true},
		{ID: "snip-5", Name: i18n.T("t_ssh_demo_snip_logs_name"), Category: "Docker", Command: "docker logs -f --tail={{lines:200}} {{container:vllm-h100}}", AutoEnter: true},
	}
	a.seedDemoSSHProData()

	now := time.Now()
	ws.demoSFTPDirs["/home/deploy"] = []sftpEntry{
		{Name: ".claude", Path: "/home/deploy/.claude", IsDir: true, ModTime: now.Add(-2 * time.Hour)},
		{Name: ".codex", Path: "/home/deploy/.codex", IsDir: true, ModTime: now.Add(-4 * time.Hour)},
		{Name: "projects", Path: "/home/deploy/projects", IsDir: true, ModTime: now.Add(-25 * time.Minute)},
		{Name: "deploy.sh", Path: "/home/deploy/deploy.sh", Size: 1842, ModTime: now.Add(-1 * time.Hour)},
		{Name: "docker-compose.yml", Path: "/home/deploy/docker-compose.yml", Size: 2490, ModTime: now.Add(-3 * time.Hour)},
	}
	ws.demoSFTPDirs["/home/deploy/.claude"] = []sftpEntry{
		{Name: "settings.json", Path: "/home/deploy/.claude/settings.json", Size: 428, ModTime: now.Add(-15 * time.Minute)},
		{Name: "CLAUDE.md", Path: "/home/deploy/.claude/CLAUDE.md", Size: 912, ModTime: now.Add(-2 * time.Hour)},
	}
	ws.demoSFTPDirs["/home/deploy/projects"] = []sftpEntry{
		{Name: "inference-api", Path: "/home/deploy/projects/inference-api", IsDir: true, ModTime: now.Add(-10 * time.Minute)},
		{Name: "Makefile", Path: "/home/deploy/projects/Makefile", Size: 760, ModTime: now.Add(-40 * time.Minute)},
	}
	ws.demoSFTPFiles["/home/deploy/.claude/settings.json"] = "{\n  \"model\": \"claude-sonnet-4-5-20250929\",\n  \"env\": {\n    \"ANTHROPIC_BASE_URL\": \"http://127.0.0.1:18787/proxy/claude\",\n    \"ANTHROPIC_AUTH_TOKEN\": \"agentdeck-gateway\"\n  }\n}\n"
	ws.demoSFTPFiles["/home/deploy/docker-compose.yml"] = "services:\n  vllm:\n    image: vllm/vllm-openai:latest\n    ports:\n      - \"127.0.0.1:8000:8000\"\n    deploy:\n      resources:\n        reservations:\n          devices:\n            - capabilities: [gpu]\n"
	ws.demoSFTPFiles["/home/deploy/deploy.sh"] = "#!/usr/bin/env bash\nset -euo pipefail\ndocker compose pull && docker compose up -d\n"

	hasGPU := true
	ws.statsByHost["ssh-gpu-01"] = sshcore.RemoteStats{
		HostID:        "ssh-gpu-01",
		Hostname:      "prod-gpu-01",
		OSPretty:      "Ubuntu 24.04.1 LTS",
		OSFamily:      "ubuntu",
		OSVersion:     "24.04",
		HomeDir:       "/home/deploy",
		Kernel:        "Linux 6.8.0-49-generic",
		UptimeSec:     18*86400 + 6*3600,
		CPUPercent:    28.4,
		CPUCores:      32,
		Load1:         2.15,
		Load5:         1.84,
		Load15:        1.62,
		MemTotalMB:    65536,
		MemUsedMB:     19420,
		DiskMount:     "/",
		DiskTotalGB:   980,
		DiskUsedGB:    412,
		DiskPercent:   42,
		NetRxBPS:      1520400,
		NetTxBPS:      338200,
		GPUSummary:    "NVIDIA H100 80GB HBM3, 34 %, 28410 MiB, 81559 MiB",
		GPUUtilPct:    34,
		GPUMemUsedMB:  28410,
		GPUMemTotalMB: 81559,
		HasGPU:        &hasGPU,
		LatencyMs:     18,
		SampledAt:     now,
	}
	ws.statsHistory["ssh-gpu-01"] = &sshHostHistory{
		CPU:   []float32{18, 22, 19, 25, 31, 29, 34, 42, 38, 33, 27, 24, 29, 36, 44, 41, 35, 30, 26, 28, 32, 27, 29, 28.4},
		Mem:   []float32{28, 28, 29, 29, 29, 30, 30, 31, 31, 30, 30, 29, 29, 30, 30, 31, 30, 30, 29, 29, 30, 30, 29.6, 29.6},
		NetRx: []int64{420000, 680000, 910000, 1240000, 1850000, 1420000, 1180000, 960000, 1540000, 1980000, 1650000, 1520400},
		NetTx: []int64{120000, 190000, 250000, 310000, 410000, 295000, 260000, 230000, 340000, 390000, 315000, 338200},
	}
	ws.remoteSynced["ssh-gpu-01"] = true

	// 演示 SFTP 初始状态
	ws.sftpHostID = "ssh-gpu-01"
	ws.sftpPath = "/home/deploy"
	ws.sftpPathInput = "/home/deploy"
	ws.sftpEntries = ws.demoSFTPDirs["/home/deploy"]
	ws.sftpEntriesRev++
	ws.treeRev++
	ws.expandedRev++
	ws.snippetsRev++
	ws.hlRulesRev++

	// 预打开一个左右分屏演示工作区（左侧 prod-gpu-01 SSH + 右侧 prod-gpu-02 SSH，方便直观预览类 MobaXterm 分屏体验）
	t1 := &sshTerminalTab{
		ID:         "demo-term-1",
		Kind:       "ssh",
		Title:      "prod-gpu-01",
		HostID:     "ssh-gpu-01",
		HostName:   "10.24.8.101",
		Profile:    &ws.hosts[0],
		widget:     newTerminalWidgetState(),
		Connected:  true,
		StatusText: i18n.Tf("t_ssh_demo_status_connected_ms_mux", i18n.Args{"ms": 18}),
		CWD:        "/home/deploy",
		FollowSFTP: true,
	}
	t1.session = a.newBoundTermSession(t1, termemu.NewDemoStream("deploy", "prod-gpu-01", "/home/deploy", "ls"))

	t2 := &sshTerminalTab{
		ID:         "demo-term-2",
		Kind:       "ssh",
		Title:      "prod-gpu-02",
		HostID:     "ssh-gpu-02",
		HostName:   "10.24.8.102",
		Profile:    &ws.hosts[1],
		widget:     newTerminalWidgetState(),
		Connected:  true,
		StatusText: i18n.Tf("t_ssh_demo_status_connected_ms_mux", i18n.Args{"ms": 21}),
		CWD:        "/home/deploy",
		FollowSFTP: true,
	}
	t2.session = a.newBoundTermSession(t2, termemu.NewDemoStream("deploy", "prod-gpu-02", "/home/deploy", "free -h"))

	ws.tabs[t1.ID] = t1
	ws.tabs[t2.ID] = t2
	ws.broadcastMembers[t1.ID] = true
	ws.broadcastMembers[t2.ID] = true

	wsTab := &sshWorkspaceTab{
		ID:    "demo-ws-1",
		Title: "prod-gpu-01 | prod-gpu-02",
		Root: &sshPaneNode{
			ID:        "demo-split-root",
			IsSplit:   true,
			Direction: splitHorizontal,
			Ratio:     55,
			First:     &sshPaneNode{ID: "demo-p1", TabID: t1.ID},
			Second:    &sshPaneNode{ID: "demo-p2", TabID: t2.ID},
		},
	}
	ws.workspaces = []*sshWorkspaceTab{wsTab}
	ws.activeWSID = wsTab.ID
	ws.focusedTabID = t1.ID

	// 同时把 prod-gpu-01 的远端环境与远端 Claude Code 配置写入模块远端缓存
	a.ensureRemoteMaps()
	remoteEnv := envscan.Environment{
		ID:           "ssh:ssh-gpu-01",
		Kind:         envscan.KindSSH,
		Label:        "SSH · prod-gpu-01",
		OSFamily:     "ubuntu",
		OSVersion:    "24.04",
		OSPrettyName: "Ubuntu 24.04.1 LTS (SSH)",
		HomeDir:      "/home/deploy",
		XDGConfigDir: "/home/deploy/.config",
		XDGDataDir:   "/home/deploy/.local/share",
		SSHHost:      "10.24.8.101",
		Available:    true,
	}
	a.remoteMu.Lock()
	a.ensureRemoteMaps()
	a.remoteEnvs[remoteEnv.ID] = remoteEnv
	if claudeSpec, ok := registry.FindSpec("claude"); ok {
		remoteURI := sftpFormatRemoteURI("ssh-gpu-01", "/home/deploy/.claude/settings.json")
		a.remoteAgents[remoteEnv.ID] = []registry.DiscoveredAgent{
			{
				Key:       remoteEnv.ID + ":claude",
				Spec:      claudeSpec,
				Env:       remoteEnv,
				Installed: true,
				Files: []registry.DiscoveredFile{
					{
						Spec:    claudeSpec.ConfigFiles[0],
						AbsPath: remoteURI,
						Format:  formats.FormatJSON,
						Exists:  true,
						Size:    int64(len(ws.demoSFTPFiles["/home/deploy/.claude/settings.json"])),
						ModTime: now.Add(-15 * time.Minute),
					},
				},
				PrimaryConfigPath: remoteURI,
				Visual: registry.VisualConfig{
					BaseURL:       "http://127.0.0.1:18787/proxy/claude",
					APIKey:        "agentdeck-gateway",
					Model:         "claude-sonnet-4-5-20250929",
					GatewayActive: true,
				},
			},
		}
	}

	// 演示远端 SSH AI 会话元数据
	a.remoteSessions[remoteEnv.ID] = []model.SessionMeta{
		{
			Key:           remoteEnv.ID + ":claude:demo-gpu-01-s1",
			AgentID:       "claude",
			AgentName:     "Claude Code",
			EnvID:         remoteEnv.ID,
			EnvLabel:      remoteEnv.Label,
			SessionID:     "demo-gpu-01-s1",
			Title:         i18n.T("t_sftp_demo_remote_sess_claude_title"),
			Summary:       i18n.T("t_sftp_demo_remote_sess_claude_summary"),
			ProjectDir:    "/home/deploy/projects/inference-api",
			Model:         "claude-sonnet-4-5-20250929",
			CreatedAt:     now.Add(-72 * time.Hour).UnixMilli(),
			LastActiveAt:  now.Add(-70 * time.Hour).UnixMilli(),
			SourcePath:    sftpFormatRemoteURI("ssh-gpu-01", "/home/deploy/.claude/projects/inference-api/demo-gpu-01-s1.jsonl"),
			SourceSize:    18420,
			SourceMtime:   now.Add(-70 * time.Hour).UnixMilli(),
			ResumeCommand: "claude --resume 'demo-gpu-01-s1'",
			Format:        "claude-jsonl",
		},
		{
			Key:           remoteEnv.ID + ":codex:demo-gpu-01-s2",
			AgentID:       "codex",
			AgentName:     "Codex CLI",
			EnvID:         remoteEnv.ID,
			EnvLabel:      remoteEnv.Label,
			SessionID:     "demo-gpu-01-s2",
			Title:         i18n.T("t_sftp_demo_remote_sess_codex_title"),
			Summary:       i18n.T("t_sftp_demo_remote_sess_codex_summary"),
			ProjectDir:    "/home/deploy/projects/vllm",
			Model:         "gpt-5.4",
			CreatedAt:     now.Add(-96 * time.Hour).UnixMilli(),
			LastActiveAt:  now.Add(-94 * time.Hour).UnixMilli(),
			SourcePath:    sftpFormatRemoteURI("ssh-gpu-01", "/home/deploy/.codex/sessions/2026/12/04/demo-gpu-01-s2.jsonl"),
			SourceSize:    9640,
			SourceMtime:   now.Add(-94 * time.Hour).UnixMilli(),
			ResumeCommand: "codex resume 'demo-gpu-01-s2'",
			Format:        "codex-jsonl",
		},
	}
	a.remoteMu.Unlock()
}
