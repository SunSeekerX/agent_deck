package sshcore

import (
	"strings"
	"time"
)

// AuthType 描述 SSH 主机认证方式
type AuthType string

const (
	AuthPassword       AuthType = "password"
	AuthKey            AuthType = "key"
	AuthAgent          AuthType = "agent"
	AuthKeyAndPassword AuthType = "key_and_password"
)

// ProxyType 描述连接目标主机时的前置代理类型
type ProxyType string

const (
	ProxyNone    ProxyType = "none"
	ProxySOCKS5  ProxyType = "socks5"
	ProxyHTTP    ProxyType = "http"
	ProxyCommand ProxyType = "proxycommand"
)

// TunnelMode 描述 SSH 端口转发模式
type TunnelMode string

const (
	TunnelLocal   TunnelMode = "local"
	TunnelRemote  TunnelMode = "remote"
	TunnelDynamic TunnelMode = "dynamic"
)

// HostProtocol 描述会话树节点支持的连接协议类型
type HostProtocol string

const (
	ProtocolSSH    HostProtocol = "ssh"
	ProtocolSerial HostProtocol = "serial"
	ProtocolTelnet HostProtocol = "telnet"
	ProtocolRDP    HostProtocol = "rdp"
	ProtocolDocker HostProtocol = "docker"
	ProtocolK8s    HostProtocol = "k8s"
)

// TreeSortMode 描述 SSH 会话树的排序策略
type TreeSortMode string

const (
	TreeSortManual   TreeSortMode = "manual"
	TreeSortNameAsc  TreeSortMode = "name_asc"
	TreeSortNameDesc TreeSortMode = "name_desc"
	TreeSortRecent   TreeSortMode = "recent"
	TreeSortOnline   TreeSortMode = "online"
)

// SerialConfig 描述串口会话的连接参数
type SerialConfig struct {
	PortName    string `json:"portName,omitempty"`
	BaudRate    int    `json:"baudRate,omitempty"`
	DataBits    int    `json:"dataBits,omitempty"`
	StopBits    int    `json:"stopBits,omitempty"`    // 1 | 2
	Parity      string `json:"parity,omitempty"`      // none | odd | even
	FlowControl string `json:"flowControl,omitempty"` // none | rtscts | xonxoff
	HexView     bool   `json:"hexView,omitempty"`
}

// RDPConfig 描述 Windows 远程桌面托管唤起参数
type RDPConfig struct {
	Domain            string `json:"domain,omitempty"`
	Width             int    `json:"width,omitempty"`
	Height            int    `json:"height,omitempty"`
	Fullscreen        bool   `json:"fullscreen,omitempty"`
	DriveRedirect     bool   `json:"driveRedirect,omitempty"`
	ClipboardRedirect bool   `json:"clipboardRedirect,omitempty"`
	AdminSession      bool   `json:"adminSession,omitempty"`
}

// ExecTargetConfig 描述 Docker Exec 或 Kubernetes Pod Exec 会话参数
type ExecTargetConfig struct {
	SSHHostID   string `json:"sshHostId,omitempty"` // 留空表示本机 Docker/kubectl
	Container   string `json:"container,omitempty"`
	Namespace   string `json:"namespace,omitempty"`
	Pod         string `json:"pod,omitempty"`
	KubeContext string `json:"kubeContext,omitempty"`
	Shell       string `json:"shell,omitempty"`
}

// ProtocolConfig 收纳非 SSH 协议的扩展连接参数
type ProtocolConfig struct {
	Serial *SerialConfig     `json:"serial,omitempty"`
	RDP    *RDPConfig        `json:"rdp,omitempty"`
	Exec   *ExecTargetConfig `json:"exec,omitempty"`
}

// Folder 表示类 MobaXterm 会话树中的层级分组文件夹（支持多层嵌套与子项配置继承）
type Folder struct {
	ID                  string    `json:"id"`
	ParentID            string    `json:"parentId,omitempty"`
	Name                string    `json:"name"`
	Color               string    `json:"color,omitempty"`
	Icon                string    `json:"icon,omitempty"`
	DefaultEnvTier      string    `json:"defaultEnvTier,omitempty"` // "" | prod | staging | dev
	DefaultUser         string    `json:"defaultUser,omitempty"`
	DefaultJumpHostID   string    `json:"defaultJumpHostId,omitempty"`
	DefaultKeyID        string    `json:"defaultKeyId,omitempty"`
	DefaultProxyType    ProxyType `json:"defaultProxyType,omitempty"`
	DefaultProxyHost    string    `json:"defaultProxyHost,omitempty"`
	DefaultProxyPort    int       `json:"defaultProxyPort,omitempty"`
	DefaultProxyUser    string    `json:"defaultProxyUser,omitempty"`
	DefaultProxyPass    string    `json:"-"`
	DefaultProxyCommand string    `json:"defaultProxyCommand,omitempty"`
	HasDefaultProxyPass bool      `json:"-"`
	SecretsLoaded       bool      `json:"-"`
	Expanded            bool      `json:"expanded"`
	SortOrder           int       `json:"sortOrder"`
	CreatedAt           int64     `json:"createdAt"`
	UpdatedAt           int64     `json:"updatedAt"`
}

// HasInheritedDefaults 判断该文件夹是否配置了任意可被子节点继承的默认连接属性
func (f Folder) HasInheritedDefaults() bool {
	return f.DefaultEnvTier != "" || f.DefaultUser != "" || f.DefaultJumpHostID != "" ||
		f.DefaultKeyID != "" || (f.DefaultProxyType != "" && f.DefaultProxyType != ProxyNone)
}

// HostProfile 定义一台受管主机或协议会话的完整连接与安全元信息
// 敏感字段（Password/KeyContent/Passphrase/ProxyPass）仅在内存中保持明文，持久化时经 Windows DPAPI 加密
type HostProfile struct {
	ConnectionID           string         `json:"-"`
	InheritedProxyFolderID string         `json:"-"`
	ID                     string         `json:"id"`
	FolderID               string         `json:"folderId,omitempty"`
	Name                   string         `json:"name"`
	Protocol               HostProtocol   `json:"protocol,omitempty"` // ssh(默认) | serial | telnet | rdp | docker | k8s
	Host                   string         `json:"host"`
	Port                   int            `json:"port"`
	User                   string         `json:"user"`
	AuthType               AuthType       `json:"authType"`
	Password               string         `json:"-"`
	KeyID                  string         `json:"keyId,omitempty"`
	KeyPath                string         `json:"keyPath,omitempty"`
	KeyContent             string         `json:"-"`
	Passphrase             string         `json:"-"`
	TOTPSecret             string         `json:"-"`
	HasPassword            bool           `json:"-"`
	HasKeyContent          bool           `json:"-"`
	HasPassphrase          bool           `json:"-"`
	HasTOTPSecret          bool           `json:"-"`
	HasProxyPass           bool           `json:"-"`
	SecretsLoaded          bool           `json:"-"`
	EnvTier                string         `json:"envTier,omitempty"` // "" | prod | staging | dev
	TmuxSession            string         `json:"tmuxSession,omitempty"`
	JumpHostID             string         `json:"jumpHostId,omitempty"`
	ProxyType              ProxyType      `json:"proxyType,omitempty"`
	ProxyHost              string         `json:"proxyHost,omitempty"`
	ProxyPort              int            `json:"proxyPort,omitempty"`
	ProxyUser              string         `json:"proxyUser,omitempty"`
	ProxyPass              string         `json:"-"`
	ProxyCommand           string         `json:"proxyCommand,omitempty"`
	KeepAliveSec           int            `json:"keepAliveSec"`
	ConnectTimeoutSec      int            `json:"connectTimeoutSec,omitempty"`
	TermType               string         `json:"termType,omitempty"`
	ForwardAgent           bool           `json:"forwardAgent,omitempty"`
	EnableX11              bool           `json:"enableX11,omitempty"`
	EnvVars                string         `json:"envVars,omitempty"`
	StartupCmd             string         `json:"startupCmd,omitempty"`
	AutoMacroID            string         `json:"autoMacroId,omitempty"`
	FollowSFTP             bool           `json:"followSftp"`
	Pinned                 bool           `json:"pinned,omitempty"`
	InheritFolderDefaults  bool           `json:"inheritFolderDefaults"`
	Color                  string         `json:"color,omitempty"`
	ProtocolCfg            ProtocolConfig `json:"protocolCfg,omitempty"`
	Tags                   []string       `json:"tags,omitempty"`
	Notes                  string         `json:"notes,omitempty"`
	OSFamily               string         `json:"osFamily,omitempty"`
	SortOrder              int            `json:"sortOrder"`
	LastUsedAt             int64          `json:"lastUsedAt"`
	CreatedAt              int64          `json:"createdAt"`
	UpdatedAt              int64          `json:"updatedAt"`
}

// EffectiveProtocol 返回规范化协议类型（默认 ssh）
func (h HostProfile) EffectiveProtocol() HostProtocol {
	switch h.Protocol {
	case ProtocolSerial, ProtocolTelnet, ProtocolRDP, ProtocolDocker, ProtocolK8s:
		return h.Protocol
	default:
		return ProtocolSSH
	}
}

// EffectivePort 返回规范化端口（按协议给默认值）
func (h HostProfile) EffectivePort() int {
	if h.Port > 0 && h.Port <= 65535 {
		return h.Port
	}
	switch h.EffectiveProtocol() {
	case ProtocolTelnet:
		return 23
	case ProtocolRDP:
		return 3389
	default:
		return 22
	}
}

// EffectiveKeepAlive 返回心跳间隔秒数（默认 30，负数表示显式关闭）
func (h HostProfile) EffectiveKeepAlive() int {
	if h.KeepAliveSec < 0 {
		return 0
	}
	if h.KeepAliveSec == 0 {
		return 30
	}
	return h.KeepAliveSec
}

// EffectiveConnectTimeout 返回连接超时时长（秒，默认 15）
func (h HostProfile) EffectiveConnectTimeout() time.Duration {
	if h.ConnectTimeoutSec >= 5 && h.ConnectTimeoutSec <= 120 {
		return time.Duration(h.ConnectTimeoutSec) * time.Second
	}
	return 15 * time.Second
}

// EffectiveTermType 返回远端 PTY 终端类型（默认 xterm-256color）
func (h HostProfile) EffectiveTermType() string {
	if h.TermType != "" {
		return h.TermType
	}
	return "xterm-256color"
}

// EndpointLabel 返回面向协议的端点展示标识
func (h HostProfile) EndpointLabel() string {
	switch h.EffectiveProtocol() {
	case ProtocolSerial:
		portName := h.Host
		baud := 115200
		if h.ProtocolCfg.Serial != nil {
			if h.ProtocolCfg.Serial.PortName != "" {
				portName = h.ProtocolCfg.Serial.PortName
			}
			if h.ProtocolCfg.Serial.BaudRate > 0 {
				baud = h.ProtocolCfg.Serial.BaudRate
			}
		}
		return "serial://" + portName + " @ " + itoa(baud)
	case ProtocolTelnet:
		return "telnet://" + h.Host + ":" + itoa(h.EffectivePort())
	case ProtocolRDP:
		user := h.User
		if user == "" {
			user = "Administrator"
		}
		return "rdp://" + user + "@" + h.Host + ":" + itoa(h.EffectivePort())
	case ProtocolDocker:
		c := h.Host
		if h.ProtocolCfg.Exec != nil && h.ProtocolCfg.Exec.Container != "" {
			c = h.ProtocolCfg.Exec.Container
		}
		return "docker://" + c
	case ProtocolK8s:
		ns, pod := "default", h.Host
		if h.ProtocolCfg.Exec != nil {
			if h.ProtocolCfg.Exec.Namespace != "" {
				ns = h.ProtocolCfg.Exec.Namespace
			}
			if h.ProtocolCfg.Exec.Pod != "" {
				pod = h.ProtocolCfg.Exec.Pod
			}
		}
		return "k8s://" + ns + "/" + pod
	default:
		user := strings.TrimSpace(h.User)
		if user == "" {
			return h.Host + ":" + itoa(h.EffectivePort())
		}
		return user + "@" + h.Host + ":" + itoa(h.EffectivePort())
	}
}

// TunnelRule 定义一条持久化端口转发规则
type TunnelRule struct {
	ID         string     `json:"id"`
	HostID     string     `json:"hostId"`
	Name       string     `json:"name"`
	Mode       TunnelMode `json:"mode"`
	BindHost   string     `json:"bindHost"`
	ListenPort int        `json:"listenPort"`
	TargetHost string     `json:"targetHost,omitempty"`
	TargetPort int        `json:"targetPort,omitempty"`
	AutoStart  bool       `json:"autoStart"`
	CreatedAt  int64      `json:"createdAt"`
}

// TunnelStatus 描述运行中隧道的实时统计
type TunnelStatus struct {
	RuleID      string     `json:"ruleId"`
	HostID      string     `json:"hostId"`
	Name        string     `json:"name"`
	Mode        TunnelMode `json:"mode"`
	ListenAddr  string     `json:"listenAddr"`
	TargetAddr  string     `json:"targetAddr"`
	Running     bool       `json:"running"`
	ActiveConns int64      `json:"activeConns"`
	BytesIn     int64      `json:"bytesIn"`
	BytesOut    int64      `json:"bytesOut"`
	StartedAt   time.Time  `json:"startedAt"`
	LastErr     string     `json:"lastErr,omitempty"`
}

// KnownHostEntry 记录 TOFU 验证通过的远端主机公钥指纹
type KnownHostEntry struct {
	HostAddr    string `json:"hostAddr"` // host:port
	KeyType     string `json:"keyType"`
	Fingerprint string `json:"fingerprint"`
	PublicKey   string `json:"publicKey"`
	AddedAt     int64  `json:"addedAt"`
}

// QuickSnippet 定义 MobaXterm 风格的常用快捷命令片段（支持 {{var:default}} 参数化占位符）
type QuickSnippet struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Category  string `json:"category"`
	Command   string `json:"command"`
	AutoEnter bool   `json:"autoEnter"`
	SortOrder int    `json:"sortOrder"`
}

// SSHKeyRecord 表示由密钥库统一托管的 SSH 密钥对（私钥与口令经 Windows DPAPI 加密持久化）
type SSHKeyRecord struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	KeyType       string `json:"keyType"` // ed25519 | rsa
	Fingerprint   string `json:"fingerprint"`
	PublicKey     string `json:"publicKey"`
	PrivateKey    string `json:"-"`
	Passphrase    string `json:"-"`
	HasPrivateKey bool   `json:"-"`
	HasPassphrase bool   `json:"-"`
	SecretsLoaded bool   `json:"-"`
	Notes         string `json:"notes,omitempty"`
	CreatedAt     int64  `json:"createdAt"`
	UpdatedAt     int64  `json:"updatedAt"`
}

// CommandHistoryEntry 记录跨主机复用的终端命令历史
type CommandHistoryEntry struct {
	ID         string   `json:"id"`
	HostID     string   `json:"hostId,omitempty"`
	HostIDs    []string `json:"hostIds,omitempty"`
	HostName   string   `json:"hostName,omitempty"`
	Command    string   `json:"command"`
	UsedCount  int      `json:"usedCount"`
	LastUsedAt int64    `json:"lastUsedAt"`
}

// MacroStepType 描述终端自动化宏的单个动作类型
type MacroStepType string

const (
	MacroStepSendText    MacroStepType = "send_text"
	MacroStepSendKey     MacroStepType = "send_key"
	MacroStepWaitPattern MacroStepType = "wait_pattern"
	MacroStepDelay       MacroStepType = "delay_ms"
)

// MacroStep 描述一条宏录制或登录自动化步骤
type MacroStep struct {
	Type      MacroStepType `json:"type"`
	Value     string        `json:"value,omitempty"`
	AutoEnter bool          `json:"autoEnter,omitempty"`
	TimeoutMs int           `json:"timeoutMs,omitempty"`
	DelayMs   int           `json:"delayMs,omitempty"`
}

// MacroRecord 表示一条持久化的终端交互宏（可用于一键回放或登录后自动过堡垒机）
type MacroRecord struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Category    string      `json:"category,omitempty"`
	HostID      string      `json:"hostId,omitempty"`
	Description string      `json:"description,omitempty"`
	Steps       []MacroStep `json:"steps"`
	SortOrder   int         `json:"sortOrder"`
	CreatedAt   int64       `json:"createdAt"`
	UpdatedAt   int64       `json:"updatedAt"`
}

// SFTPBookmark 表示绑定某主机的 SFTP 常用目录书签
type SFTPBookmark struct {
	ID         string `json:"id"`
	HostID     string `json:"hostId"`
	Name       string `json:"name"`
	RemotePath string `json:"remotePath"`
	SortOrder  int    `json:"sortOrder"`
	CreatedAt  int64  `json:"createdAt"`
}

// HighlightRule 表示用户可定制的终端日志语法高亮规则
type HighlightRule struct {
	ID          string `json:"id"`
	ProfileName string `json:"profileName"` // general | nginx | k8s | dev | sql | network | custom
	Name        string `json:"name"`
	Pattern     string `json:"pattern"`
	ColorHex    string `json:"colorHex"`
	BgHex       string `json:"bgHex,omitempty"`
	Bold        bool   `json:"bold,omitempty"`
	Enabled     bool   `json:"enabled"`
	SortOrder   int    `json:"sortOrder"`
}

// AuthChallengeRequest 描述远端 SSH 服务器发起的交互式 2FA / OTP / PAM 动态认证挑战
type AuthChallengeRequest struct {
	HostID      string
	HostName    string
	Endpoint    string
	User        string
	Instruction string
	Questions   []string
	Echos       []bool
}

// HostKeyConfirmRequest 描述未知主机或公钥指纹变更时的 SHA-256 指纹人工核验请求
type HostKeyConfirmRequest struct {
	HostID         string
	HostName       string
	HostAddr       string
	KeyType        string
	Fingerprint    string
	PublicKey      string
	Changed        bool   // true 表示远端公钥指纹相对已记录值发生变化（非首次连接）
	OldKeyType     string // 变更前已记录的算法类型
	OldFingerprint string // 变更前已记录的 SHA-256 指纹
	IsJumpHost     bool   // 是否发生在跳板机握手阶段
}

// CredentialPromptKind 标识交互式凭据弹窗的输入类型（SSH 登录密码或加密私钥口令）
type CredentialPromptKind string

const (
	CredentialPromptPassword   CredentialPromptKind = "password"
	CredentialPromptPassphrase CredentialPromptKind = "passphrase"
)

// CredentialPromptRequest 描述连接时缺少凭据或认证失败后向用户发起的交互式密码/口令请求
type CredentialPromptRequest struct {
	Kind           CredentialPromptKind
	HostID         string
	HostName       string
	Endpoint       string
	User           string
	KeyLabel       string
	Attempt        int
	Reason         string
	CanSave        bool
	HadSavedSecret bool
	IsJumpHost     bool
}

// CredentialPromptResponse 描述用户在交互式密码/口令弹窗中提交的结果
type CredentialPromptResponse struct {
	Secret   string
	Username string
	Save     bool
}

// RemoteStats 表示免 Agent 采集的远端主机实时监控快照
type RemoteStats struct {
	HostID        string    `json:"hostId"`
	Hostname      string    `json:"hostname"`
	OSPretty      string    `json:"osPretty"`
	OSFamily      string    `json:"osFamily"`
	OSVersion     string    `json:"osVersion"`
	HomeDir       string    `json:"homeDir"`
	Kernel        string    `json:"kernel"`
	UptimeSec     int64     `json:"uptimeSec"`
	CPUPercent    float64   `json:"cpuPercent"`
	CPUCores      int       `json:"cpuCores"`
	CPURawTotal   uint64    `json:"-"`
	CPURawIdle    uint64    `json:"-"`
	Load1         float64   `json:"load1"`
	Load5         float64   `json:"load5"`
	Load15        float64   `json:"load15"`
	MemTotalMB    int64     `json:"memTotalMb"`
	MemUsedMB     int64     `json:"memUsedMb"`
	DiskMount     string    `json:"diskMount"`
	DiskTotalGB   float64   `json:"diskTotalGb"`
	DiskUsedGB    float64   `json:"diskUsedGb"`
	DiskPercent   int       `json:"diskPercent"`
	NetRawRxBytes uint64    `json:"-"`
	NetRawTxBytes uint64    `json:"-"`
	NetRxBPS      int64     `json:"netRxBps"`
	NetTxBPS      int64     `json:"netTxBps"`
	GPUSummary    string    `json:"gpuSummary,omitempty"`
	GPUUtilPct    int       `json:"gpuUtilPct,omitempty"`
	GPUMemUsedMB  int       `json:"gpuMemUsedMb,omitempty"`
	GPUMemTotalMB int       `json:"gpuMemTotalMb,omitempty"`
	HasGPU        *bool     `json:"-"`
	LatencyMs     int64     `json:"latencyMs"`
	SampledAt     time.Time `json:"sampledAt"`
	Error         string    `json:"error,omitempty"`
}

// ImportResult 汇报从各类格式导入 SSH 主机与配置的结果摘要
type ImportResult struct {
	Source           string   `json:"source"`
	DetectedFormat   string   `json:"detectedFormat,omitempty"`
	FoldersCreated   int      `json:"foldersCreated"`
	HostsImported    int      `json:"hostsImported"`
	HostsUpdated     int      `json:"hostsUpdated,omitempty"`
	HostsSkipped     int      `json:"hostsSkipped"`
	TunnelsImported  int      `json:"tunnelsImported,omitempty"`
	SnippetsImported int      `json:"snippetsImported,omitempty"`
	KeysImported     int      `json:"keysImported,omitempty"`
	Warnings         []string `json:"warnings,omitempty"`
	CommitWarnings   []string `json:"commitWarnings,omitempty"`
	CommitErrors     []error  `json:"-"`
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
