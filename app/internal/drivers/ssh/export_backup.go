package sshcore

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ExportFormat 描述 SSH 主机库支持的导出格式
type ExportFormat string

const (
	ExportFormatOpenSSH            ExportFormat = "openssh"
	ExportFormatCSV                ExportFormat = "csv"
	ExportFormatURI                ExportFormat = "uri"
	ExportFormatMobaXterm          ExportFormat = "mobaxterm"
	ExportFormatAgentDeckEncrypted ExportFormat = "agentdeck_encrypted"
	ExportFormatAgentDeckJSON      ExportFormat = "agentdeck_json"
)

// ExportOptions 控制 SSH 导出格式、脱敏与口令加密参数
type ExportOptions struct {
	Format         ExportFormat
	IncludeSecrets bool     // CSV / URI / 明文 JSON 是否包含明文密码与私钥口令（默认 false 脱敏）
	Passphrase     string   // ExportFormatAgentDeckEncrypted 必填迁移口令（至少 4 位）
	HostIDs        []string // 为空表示导出全部主机
}

// ExportDataset 承载待导出的完整内存数据集（支持真实 Store 与演示模式复用）
type ExportDataset struct {
	Folders        []Folder
	Hosts          []HostProfile
	Tunnels        []TunnelRule
	Snippets       []QuickSnippet
	Keys           []SSHKeyRecord
	Macros         []MacroRecord
	SFTPBookmarks  []SFTPBookmark
	HighlightRules []HighlightRule
}

// ExportResult 汇报导出文本与建议文件名
type ExportResult struct {
	Format         ExportFormat
	Content        string
	SuggestedName  string
	HostCount      int
	FolderCount    int
	TunnelCount    int
	SnippetCount   int
	KeyCount       int
	MacroCount     int
	BookmarkCount  int
	HighlightCount int
	HasSecrets     bool
	Encrypted      bool
}

const (
	backupFormatID      = "agentdeck-ssh-backup"
	backupFormatVersion = 1
	backupPBKDF2Iter    = 210000
	backupAAD           = "agentdeck-ssh-backup:v1"
)

// BackupEnvelopeMeta 描述备份包的无密元信息（未输入口令前即可预览摘要）
type BackupEnvelopeMeta struct {
	HostCount      int  `json:"hostCount"`
	FolderCount    int  `json:"folderCount"`
	TunnelCount    int  `json:"tunnelCount"`
	SnippetCount   int  `json:"snippetCount"`
	KeyCount       int  `json:"keyCount,omitempty"`
	MacroCount     int  `json:"macroCount,omitempty"`
	BookmarkCount  int  `json:"bookmarkCount,omitempty"`
	HighlightCount int  `json:"highlightCount,omitempty"`
	HasSecrets     bool `json:"hasSecrets"`
}

// BackupFolder 序列化文件夹层级、外观及可被子节点继承的默认连接配置
type BackupFolder struct {
	ID                  string    `json:"id,omitempty"`
	ParentID            string    `json:"parentId,omitempty"`
	Path                string    `json:"path"`
	Name                string    `json:"name"`
	Color               string    `json:"color,omitempty"`
	Icon                string    `json:"icon,omitempty"`
	DefaultEnvTier      string    `json:"defaultEnvTier,omitempty"`
	DefaultUser         string    `json:"defaultUser,omitempty"`
	DefaultJumpHostID   string    `json:"defaultJumpHostId,omitempty"`
	DefaultJumpHostName string    `json:"defaultJumpHostName,omitempty"`
	DefaultKeyID        string    `json:"defaultKeyId,omitempty"`
	DefaultKeyName      string    `json:"defaultKeyName,omitempty"`
	DefaultKeyFP        string    `json:"defaultKeyFingerprint,omitempty"`
	DefaultProxyType    ProxyType `json:"defaultProxyType,omitempty"`
	DefaultProxyHost    string    `json:"defaultProxyHost,omitempty"`
	DefaultProxyPort    int       `json:"defaultProxyPort,omitempty"`
	DefaultProxyUser    string    `json:"defaultProxyUser,omitempty"`
	DefaultProxyPass    string    `json:"defaultProxyPass,omitempty"`
	DefaultProxyCommand string    `json:"defaultProxyCommand,omitempty"`
	Expanded            bool      `json:"expanded,omitempty"`
	SortOrder           int       `json:"sortOrder,omitempty"`
}

// ExportSFTPBookmark 序列化单条 SFTP 目录书签（通过主机名称关联目标主机）
type ExportSFTPBookmark struct {
	HostID     string `json:"hostId,omitempty"`
	HostName   string `json:"hostName"`
	Name       string `json:"name"`
	RemotePath string `json:"remotePath"`
	SortOrder  int    `json:"sortOrder,omitempty"`
}

// BackupKey 序列化密钥库托管密钥（仅在加密备份或显式包含凭据时导出私钥与口令）
type BackupKey struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name"`
	KeyType     string `json:"keyType"`
	Fingerprint string `json:"fingerprint,omitempty"`
	PublicKey   string `json:"publicKey,omitempty"`
	PrivateKey  string `json:"privateKey,omitempty"`
	Passphrase  string `json:"passphrase,omitempty"`
	Notes       string `json:"notes,omitempty"`
}

// BackupHost 序列化单台 SSH 主机（使用路径与名称引用分组/跳板机，跨设备无 ID 依赖）
type BackupHost struct {
	SourceID              string          `json:"sourceId,omitempty"`
	Name                  string          `json:"name"`
	FolderPath            string          `json:"folderPath,omitempty"`
	Protocol              HostProtocol    `json:"protocol,omitempty"`
	Host                  string          `json:"host"`
	Port                  int             `json:"port"`
	User                  string          `json:"user"`
	AuthType              AuthType        `json:"authType"`
	Password              string          `json:"password,omitempty"`
	KeyID                 string          `json:"keyId,omitempty"`
	KeyName               string          `json:"keyName,omitempty"`
	KeyFingerprint        string          `json:"keyFingerprint,omitempty"`
	KeyPath               string          `json:"keyPath,omitempty"`
	KeyContent            string          `json:"keyContent,omitempty"`
	Passphrase            string          `json:"passphrase,omitempty"`
	TOTPSecret            string          `json:"totpSecret,omitempty"`
	EnvTier               string          `json:"envTier,omitempty"`
	TmuxSession           string          `json:"tmuxSession,omitempty"`
	JumpHostName          string          `json:"jumpHostName,omitempty"`
	ExecSSHHostName       string          `json:"execSshHostName,omitempty"`
	ProxyType             ProxyType       `json:"proxyType,omitempty"`
	ProxyHost             string          `json:"proxyHost,omitempty"`
	ProxyPort             int             `json:"proxyPort,omitempty"`
	ProxyUser             string          `json:"proxyUser,omitempty"`
	ProxyPass             string          `json:"proxyPass,omitempty"`
	ProxyCommand          string          `json:"proxyCommand,omitempty"`
	KeepAliveSec          int             `json:"keepAliveSec,omitempty"`
	ConnectTimeoutSec     int             `json:"connectTimeoutSec,omitempty"`
	TermType              string          `json:"termType,omitempty"`
	ForwardAgent          bool            `json:"forwardAgent,omitempty"`
	EnableX11             bool            `json:"enableX11,omitempty"`
	EnvVars               string          `json:"envVars,omitempty"`
	StartupCmd            string          `json:"startupCmd,omitempty"`
	AutoMacroID           string          `json:"autoMacroId,omitempty"`
	AutoMacroName         string          `json:"autoMacroName,omitempty"`
	FollowSFTP            bool            `json:"followSftp"`
	Pinned                bool            `json:"pinned,omitempty"`
	InheritFolderDefaults *bool           `json:"inheritFolderDefaults,omitempty"`
	Color                 string          `json:"color,omitempty"`
	ProtocolCfg           *ProtocolConfig `json:"protocolCfg,omitempty"`
	Tags                  []string        `json:"tags,omitempty"`
	Notes                 string          `json:"notes,omitempty"`
	OSFamily              string          `json:"osFamily,omitempty"`
	SortOrder             int             `json:"sortOrder,omitempty"`
}

// ExportTunnel 序列化单条端口转发规则（通过主机名称关联目标主机）
type ExportTunnel struct {
	HostName   string     `json:"hostName"`
	Name       string     `json:"name"`
	Mode       TunnelMode `json:"mode"`
	BindHost   string     `json:"bindHost"`
	ListenPort int        `json:"listenPort"`
	TargetHost string     `json:"targetHost,omitempty"`
	TargetPort int        `json:"targetPort,omitempty"`
	AutoStart  bool       `json:"autoStart,omitempty"`
}

// BackupPayload 承载完整 SSH 工作台配置备份内容
type BackupPayload struct {
	IncludesSecrets bool                 `json:"includesSecrets,omitempty"`
	Folders         []string             `json:"folders,omitempty"`
	FolderConfigs   []BackupFolder       `json:"folderConfigs,omitempty"`
	Hosts           []BackupHost         `json:"hosts"`
	Tunnels         []ExportTunnel       `json:"tunnels,omitempty"`
	Snippets        []QuickSnippet       `json:"snippets,omitempty"`
	Keys            []BackupKey          `json:"keys,omitempty"`
	Macros          []MacroRecord        `json:"macros,omitempty"`
	SFTPBookmarks   []ExportSFTPBookmark `json:"sftpBookmarks,omitempty"`
	HighlightRules  []HighlightRule      `json:"highlightRules,omitempty"`
}

// BackupEnvelope 是 AgentDeck 备份包顶层 JSON 封装（支持明文拓扑版与 AES-256-GCM 口令加密版）
type BackupEnvelope struct {
	Format     string             `json:"format"`
	Version    int                `json:"version"`
	Encrypted  bool               `json:"encrypted"`
	KDF        string             `json:"kdf,omitempty"`
	Iterations int                `json:"iterations,omitempty"`
	Cipher     string             `json:"cipher,omitempty"`
	Salt       string             `json:"salt,omitempty"`
	Nonce      string             `json:"nonce,omitempty"`
	Ciphertext string             `json:"ciphertext,omitempty"`
	CreatedAt  string             `json:"createdAt"`
	Meta       BackupEnvelopeMeta `json:"meta"`
	Payload    *BackupPayload     `json:"payload,omitempty"`
}

// ExportFromStore 从 SQLite Store 读取全部 SSH 数据并按指定格式导出
func ExportFromStore(store *Store, opts ExportOptions) (ExportResult, error) {
	if store == nil {
		return ExportResult{}, fmt.Errorf("SSH 主机存储未初始化")
	}
	folders, err := store.ListFolders()
	if err != nil {
		return ExportResult{}, err
	}
	hosts, err := store.ListHosts()
	if err != nil {
		return ExportResult{}, err
	}
	tunnels, err := store.ListTunnels()
	if err != nil {
		return ExportResult{}, err
	}
	snippets, err := store.ListSnippets()
	if err != nil {
		return ExportResult{}, err
	}
	keys, err := store.ListKeys()
	if err != nil {
		return ExportResult{}, err
	}
	macros, err := store.ListMacros()
	if err != nil {
		return ExportResult{}, err
	}
	bookmarks, err := store.ListSFTPBookmarks("")
	if err != nil {
		return ExportResult{}, err
	}
	highlights, err := store.ListHighlightRules()
	if err != nil {
		return ExportResult{}, err
	}
	return ExportDatasetContent(ExportDataset{
		Folders:        folders,
		Hosts:          hosts,
		Tunnels:        tunnels,
		Snippets:       snippets,
		Keys:           keys,
		Macros:         macros,
		SFTPBookmarks:  bookmarks,
		HighlightRules: highlights,
	}, opts)
}

// ExportDatasetContent 将给定 SSH 数据集按 OpenSSH / CSV / SSH URI / 口令加密备份包导出为字符串
func ExportDatasetContent(ds ExportDataset, opts ExportOptions) (ExportResult, error) {
	hosts := filterExportHosts(ds.Hosts, opts.HostIDs)
	folderPathByID := buildFolderPathMap(ds.Folders)
	hostByID := make(map[string]HostProfile, len(ds.Hosts))
	for _, h := range ds.Hosts {
		hostByID[h.ID] = h
	}

	dateTag := time.Now().Format("20060102")
	switch opts.Format {
	case ExportFormatOpenSSH:
		txt := renderOpenSSHExport(hosts, folderPathByID, hostByID)
		return ExportResult{
			Format:        ExportFormatOpenSSH,
			Content:       txt,
			SuggestedName: fmt.Sprintf("ssh_config_%s.conf", dateTag),
			HostCount:     len(hosts),
			FolderCount:   countUniqueFolders(hosts, folderPathByID),
		}, nil

	case ExportFormatCSV:
		txt, hasSec, err := renderCSVExport(hosts, folderPathByID, hostByID, opts.IncludeSecrets)
		if err != nil {
			return ExportResult{}, err
		}
		return ExportResult{
			Format:        ExportFormatCSV,
			Content:       txt,
			SuggestedName: fmt.Sprintf("agentdeck_ssh_hosts_%s.csv", dateTag),
			HostCount:     len(hosts),
			FolderCount:   countUniqueFolders(hosts, folderPathByID),
			HasSecrets:    hasSec,
		}, nil

	case ExportFormatURI:
		txt, hasSec := renderURIExport(hosts, folderPathByID, hostByID, opts.IncludeSecrets)
		return ExportResult{
			Format:        ExportFormatURI,
			Content:       txt,
			SuggestedName: fmt.Sprintf("agentdeck_ssh_uris_%s.txt", dateTag),
			HostCount:     len(hosts),
			FolderCount:   countUniqueFolders(hosts, folderPathByID),
			HasSecrets:    hasSec,
		}, nil

	case ExportFormatMobaXterm:
		txt, folderCount := renderMobaXtermExport(ds.Folders, hosts, folderPathByID, len(opts.HostIDs) == 0)
		return ExportResult{
			Format:        ExportFormatMobaXterm,
			Content:       txt,
			SuggestedName: fmt.Sprintf("agentdeck_sessions_%s.mxtsessions", dateTag),
			HostCount:     len(hosts),
			FolderCount:   folderCount,
		}, nil

	case ExportFormatAgentDeckJSON:
		payload, hasSec := buildBackupPayload(ds, hosts, folderPathByID, hostByID, opts.IncludeSecrets)
		env := BackupEnvelope{
			Format:    backupFormatID,
			Version:   backupFormatVersion,
			Encrypted: false,
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
			Meta: BackupEnvelopeMeta{
				HostCount:      len(payload.Hosts),
				FolderCount:    len(payload.Folders),
				TunnelCount:    len(payload.Tunnels),
				SnippetCount:   len(payload.Snippets),
				KeyCount:       len(payload.Keys),
				MacroCount:     len(payload.Macros),
				BookmarkCount:  len(payload.SFTPBookmarks),
				HighlightCount: len(payload.HighlightRules),
				HasSecrets:     hasSec,
			},
			Payload: &payload,
		}
		raw, err := json.MarshalIndent(env, "", "  ")
		if err != nil {
			return ExportResult{}, err
		}
		return ExportResult{
			Format:         ExportFormatAgentDeckJSON,
			Content:        string(raw) + "\n",
			SuggestedName:  fmt.Sprintf("agentdeck_ssh_backup_%s.json", dateTag),
			HostCount:      len(payload.Hosts),
			FolderCount:    len(payload.Folders),
			TunnelCount:    len(payload.Tunnels),
			SnippetCount:   len(payload.Snippets),
			KeyCount:       len(payload.Keys),
			MacroCount:     len(payload.Macros),
			BookmarkCount:  len(payload.SFTPBookmarks),
			HighlightCount: len(payload.HighlightRules),
			HasSecrets:     hasSec,
		}, nil

	case ExportFormatAgentDeckEncrypted:
		pass := strings.TrimSpace(opts.Passphrase)
		if len([]rune(pass)) < 4 {
			return ExportResult{}, fmt.Errorf("加密备份口令至少需要 4 位字符")
		}
		payload, hasSec := buildBackupPayload(ds, hosts, folderPathByID, hostByID, true)
		plain, err := json.Marshal(payload)
		if err != nil {
			return ExportResult{}, err
		}
		salt := make([]byte, 16)
		if _, err := rand.Read(salt); err != nil {
			return ExportResult{}, fmt.Errorf("生成随机盐失败: %w", err)
		}
		key, err := pbkdf2.Key(sha256.New, pass, salt, backupPBKDF2Iter, 32)
		if err != nil {
			return ExportResult{}, fmt.Errorf("派生加密密钥失败: %w", err)
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return ExportResult{}, err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return ExportResult{}, err
		}
		nonce := make([]byte, gcm.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			return ExportResult{}, fmt.Errorf("生成随机 Nonce 失败: %w", err)
		}
		ciphertext := gcm.Seal(nil, nonce, plain, []byte(backupAAD))
		env := BackupEnvelope{
			Format:     backupFormatID,
			Version:    backupFormatVersion,
			Encrypted:  true,
			KDF:        "pbkdf2-sha256",
			Iterations: backupPBKDF2Iter,
			Cipher:     "aes-256-gcm",
			Salt:       base64.StdEncoding.EncodeToString(salt),
			Nonce:      base64.StdEncoding.EncodeToString(nonce),
			Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
			CreatedAt:  time.Now().UTC().Format(time.RFC3339),
			Meta: BackupEnvelopeMeta{
				HostCount:      len(payload.Hosts),
				FolderCount:    len(payload.Folders),
				TunnelCount:    len(payload.Tunnels),
				SnippetCount:   len(payload.Snippets),
				KeyCount:       len(payload.Keys),
				MacroCount:     len(payload.Macros),
				BookmarkCount:  len(payload.SFTPBookmarks),
				HighlightCount: len(payload.HighlightRules),
				HasSecrets:     hasSec,
			},
		}
		raw, err := json.MarshalIndent(env, "", "  ")
		if err != nil {
			return ExportResult{}, err
		}
		return ExportResult{
			Format:         ExportFormatAgentDeckEncrypted,
			Content:        string(raw) + "\n",
			SuggestedName:  fmt.Sprintf("agentdeck_ssh_vault_%s.agentdeck-ssh.json", dateTag),
			HostCount:      len(payload.Hosts),
			FolderCount:    len(payload.Folders),
			TunnelCount:    len(payload.Tunnels),
			SnippetCount:   len(payload.Snippets),
			KeyCount:       len(payload.Keys),
			MacroCount:     len(payload.Macros),
			BookmarkCount:  len(payload.SFTPBookmarks),
			HighlightCount: len(payload.HighlightRules),
			HasSecrets:     hasSec,
			Encrypted:      true,
		}, nil

	default:
		return ExportResult{}, fmt.Errorf("不支持的导出格式: %s", opts.Format)
	}
}

// DecryptBackupEnvelope 使用迁移口令解密 AgentDeck 加密备份包
func DecryptBackupEnvelope(env BackupEnvelope, passphrase string) (BackupPayload, error) {
	if !env.Encrypted {
		if env.Payload == nil {
			return BackupPayload{}, fmt.Errorf("备份文件缺少 payload 内容")
		}
		return *env.Payload, nil
	}
	pass := strings.TrimSpace(passphrase)
	if pass == "" {
		return BackupPayload{}, fmt.Errorf("请输入备份包解密口令")
	}
	salt, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.Salt))
	if err != nil || len(salt) < 8 {
		return BackupPayload{}, fmt.Errorf("备份包盐值无效")
	}
	nonce, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.Nonce))
	if err != nil {
		return BackupPayload{}, fmt.Errorf("备份包 Nonce 无效")
	}
	ct, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.Ciphertext))
	if err != nil || len(ct) == 0 {
		return BackupPayload{}, fmt.Errorf("备份包密文无效")
	}
	iter := env.Iterations
	if iter <= 0 {
		iter = backupPBKDF2Iter
	}
	key, err := pbkdf2.Key(sha256.New, pass, salt, iter, 32)
	if err != nil {
		return BackupPayload{}, fmt.Errorf("派生解密密钥失败: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return BackupPayload{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return BackupPayload{}, err
	}
	if len(nonce) != gcm.NonceSize() {
		return BackupPayload{}, fmt.Errorf("备份包 Nonce 长度不匹配")
	}
	plain, err := gcm.Open(nil, nonce, ct, []byte(backupAAD))
	if err != nil {
		return BackupPayload{}, fmt.Errorf("解密失败：口令不正确或备份文件已被篡改")
	}
	var payload BackupPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return BackupPayload{}, fmt.Errorf("解析解密后的备份内容失败: %w", err)
	}
	return payload, nil
}

// WriteExportFileAtomic 将导出内容以临时文件原子替换的方式安全写入本地磁盘
func WriteExportFileAtomic(targetPath string, content string) error {
	targetPath = strings.TrimSpace(targetPath)
	if targetPath == "" {
		return fmt.Errorf("导出路径不能为空")
	}
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建导出目录失败: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".agentdeck-export-*.tmp")
	if err != nil {
		return fmt.Errorf("创建临时导出文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("写入导出内容失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("落盘刷新失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(targetPath)
		if rerr := os.Rename(tmpPath, targetPath); rerr != nil {
			return fmt.Errorf("原子替换导出文件失败: %w", rerr)
		}
	}
	cleanup = false
	return nil
}

func filterExportHosts(hosts []HostProfile, ids []string) []HostProfile {
	if len(ids) == 0 {
		return append([]HostProfile(nil), hosts...)
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	var out []HostProfile
	for _, h := range hosts {
		if want[h.ID] {
			out = append(out, h)
		}
	}
	return out
}

func buildFolderPathMap(folders []Folder) map[string]string {
	byID := make(map[string]Folder, len(folders))
	for _, f := range folders {
		byID[f.ID] = f
	}
	res := make(map[string]string, len(folders))
	for _, f := range folders {
		var parts []string
		seen := map[string]bool{}
		cur := f
		for {
			if cur.ID == "" || seen[cur.ID] {
				break
			}
			seen[cur.ID] = true
			parts = append(parts, strings.TrimSpace(cur.Name))
			if cur.ParentID == "" {
				break
			}
			parent, ok := byID[cur.ParentID]
			if !ok {
				break
			}
			cur = parent
		}
		for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
			parts[i], parts[j] = parts[j], parts[i]
		}
		res[f.ID] = strings.Join(parts, "/")
	}
	return res
}

func countUniqueFolders(hosts []HostProfile, folderPathByID map[string]string) int {
	seen := map[string]bool{}
	for _, h := range hosts {
		if p := folderPathByID[h.FolderID]; p != "" {
			seen[p] = true
		}
	}
	return len(seen)
}

func sanitizeSSHHostAlias(name, fallbackHost string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		s = strings.TrimSpace(fallbackHost)
	}
	var sb strings.Builder
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			sb.WriteByte('-')
		} else {
			sb.WriteRune(r)
		}
	}
	out := strings.Trim(sb.String(), "-")
	if out == "" {
		return "ssh-host"
	}
	return out
}

func renderOpenSSHExport(hosts []HostProfile, folderPathByID map[string]string, hostByID map[string]HostProfile) string {
	var sb strings.Builder
	sb.WriteString("# Exported by AgentDeck (" + time.Now().Format("2006-01-02 15:04:05") + ")\n")
	sb.WriteString("# Note: OpenSSH config intentionally omits passwords; use encrypted backup for full credential migration.\n\n")

	aliasByID := make(map[string]string, len(hostByID))
	for id, h := range hostByID {
		aliasByID[id] = sanitizeSSHHostAlias(h.Name, h.Host)
	}

	for _, h := range hosts {
		if fp := folderPathByID[h.FolderID]; fp != "" {
			sb.WriteString("# Folder: " + fp + "\n")
		}
		if strings.TrimSpace(h.Notes) != "" {
			sb.WriteString("# Note: " + strings.ReplaceAll(strings.TrimSpace(h.Notes), "\n", " ") + "\n")
		}
		alias := sanitizeSSHHostAlias(h.Name, h.Host)
		sb.WriteString("Host " + alias + "\n")
		sb.WriteString("    HostName " + h.Host + "\n")
		if strings.TrimSpace(h.User) != "" {
			sb.WriteString("    User " + h.User + "\n")
		}
		if h.EffectivePort() != 22 {
			sb.WriteString("    Port " + strconv.Itoa(h.EffectivePort()) + "\n")
		}
		if strings.TrimSpace(h.KeyPath) != "" {
			kp := strings.TrimSpace(h.KeyPath)
			if strings.Contains(kp, " ") {
				kp = `"` + kp + `"`
			}
			sb.WriteString("    IdentityFile " + kp + "\n")
		}
		if h.JumpHostID != "" {
			if jAlias := aliasByID[h.JumpHostID]; jAlias != "" {
				sb.WriteString("    ProxyJump " + jAlias + "\n")
			}
		}
		if h.ProxyType == ProxyCommand && strings.TrimSpace(h.ProxyCommand) != "" {
			sb.WriteString("    ProxyCommand " + strings.TrimSpace(h.ProxyCommand) + "\n")
		}
		if h.KeepAliveSec > 0 {
			sb.WriteString("    ServerAliveInterval " + strconv.Itoa(h.KeepAliveSec) + "\n")
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

func renderCSVExport(hosts []HostProfile, folderPathByID map[string]string, hostByID map[string]HostProfile, includeSecrets bool) (string, bool, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	header := []string{
		"name", "host", "port", "user", "auth_type", "password", "key_path", "passphrase",
		"folder", "jump_host", "proxy_type", "proxy_host", "proxy_port", "startup_cmd", "tags", "notes",
	}
	if err := w.Write(header); err != nil {
		return "", false, err
	}
	hasSecrets := false
	for _, h := range hosts {
		pass := ""
		passphrase := ""
		if includeSecrets {
			pass = h.Password
			passphrase = h.Passphrase
			if pass != "" || passphrase != "" {
				hasSecrets = true
			}
		}
		jumpName := ""
		if jh, ok := hostByID[h.JumpHostID]; ok {
			jumpName = jh.Name
		}
		proxyPort := ""
		if h.ProxyPort > 0 {
			proxyPort = strconv.Itoa(h.ProxyPort)
		}
		row := []string{
			h.Name,
			h.Host,
			strconv.Itoa(h.EffectivePort()),
			h.User,
			string(h.AuthType),
			pass,
			h.KeyPath,
			passphrase,
			folderPathByID[h.FolderID],
			jumpName,
			string(h.ProxyType),
			h.ProxyHost,
			proxyPort,
			h.StartupCmd,
			strings.Join(h.Tags, "|"),
			h.Notes,
		}
		if err := w.Write(row); err != nil {
			return "", false, err
		}
	}
	w.Flush()
	return buf.String(), hasSecrets, w.Error()
}

func renderURIExport(hosts []HostProfile, folderPathByID map[string]string, hostByID map[string]HostProfile, includeSecrets bool) (string, bool) {
	var sb strings.Builder
	hasSecrets := false
	for _, h := range hosts {
		u := &url.URL{
			Scheme: "ssh",
			Host:   h.Host,
		}
		if h.EffectivePort() != 22 {
			u.Host = h.Host + ":" + strconv.Itoa(h.EffectivePort())
		}
		user := strings.TrimSpace(h.User)
		if includeSecrets && h.Password != "" {
			if user == "" {
				user = "root"
			}
			u.User = url.UserPassword(user, h.Password)
			hasSecrets = true
		} else if user != "" {
			u.User = url.User(user)
		}

		var qParts []string
		addQ := func(k, v string) {
			if v == "" {
				return
			}
			qParts = append(qParts, k+"="+encodeReadableQueryVal(v))
		}
		if fp := folderPathByID[h.FolderID]; fp != "" {
			addQ("folder", fp)
		}
		if strings.TrimSpace(h.KeyPath) != "" {
			addQ("key", strings.TrimSpace(h.KeyPath))
		}
		if includeSecrets && h.Passphrase != "" {
			addQ("passphrase", h.Passphrase)
			hasSecrets = true
		}
		if jh, ok := hostByID[h.JumpHostID]; ok && jh.Name != "" {
			addQ("jump", jh.Name)
		}
		if len(h.Tags) > 0 {
			addQ("tags", strings.Join(h.Tags, ","))
		}
		if strings.TrimSpace(h.StartupCmd) != "" {
			addQ("cmd", strings.TrimSpace(h.StartupCmd))
		}
		if strings.TrimSpace(h.Notes) != "" {
			addQ("note", strings.TrimSpace(h.Notes))
		}
		line := u.String()
		if len(qParts) > 0 {
			line += "?" + strings.Join(qParts, "&")
		}
		if strings.TrimSpace(h.Name) != "" && h.Name != h.Host {
			line += "#" + encodeReadableFragment(strings.TrimSpace(h.Name))
		}
		sb.WriteString(line + "\n")
	}
	return sb.String(), hasSecrets
}

// encodeReadableQueryVal 仅转义 URL 结构分隔符与空白，保留中文、斜杠与波浪号以兼顾人类可读性与标准解析
func encodeReadableQueryVal(v string) string {
	var sb strings.Builder
	for i := 0; i < len(v); i++ {
		b := v[i]
		switch {
		case b == ' ':
			sb.WriteString("%20")
		case b == '%' || b == '&' || b == '=' || b == '#' || b == '?' || b == '+' || b < 0x20 || b == 0x7f:
			sb.WriteString(fmt.Sprintf("%%%02X", b))
		default:
			sb.WriteByte(b)
		}
	}
	return sb.String()
}

func encodeReadableFragment(v string) string {
	var sb strings.Builder
	for i := 0; i < len(v); i++ {
		b := v[i]
		switch {
		case b == ' ':
			sb.WriteString("%20")
		case b == '%' || b == '#' || b < 0x20 || b == 0x7f:
			sb.WriteString(fmt.Sprintf("%%%02X", b))
		default:
			sb.WriteByte(b)
		}
	}
	return sb.String()
}

func renderMobaXtermExport(folders []Folder, hosts []HostProfile, folderPathByID map[string]string, includeEmptyFolders bool) (string, int) {
	// 按文件夹路径分组主机
	hostsByPath := make(map[string][]HostProfile)
	for _, h := range hosts {
		p := folderPathByID[h.FolderID]
		hostsByPath[p] = append(hostsByPath[p], h)
	}
	for p := range hostsByPath {
		hostsByPath[p] = SortHostsSlice(hostsByPath[p], TreeSortManual, nil)
	}

	// 按树顺序遍历全部文件夹以生成有序 SubRep 列表
	orderedPaths := make([]string, 0, len(folders))
	seenPath := make(map[string]bool)
	childrenByParent := make(map[string][]Folder)
	for _, f := range folders {
		childrenByParent[f.ParentID] = append(childrenByParent[f.ParentID], f)
	}
	for pid := range childrenByParent {
		childrenByParent[pid] = SortFoldersSlice(childrenByParent[pid], TreeSortManual)
	}
	visitedID := make(map[string]bool)
	var walk func(parentID string)
	walk = func(parentID string) {
		for _, f := range childrenByParent[parentID] {
			if visitedID[f.ID] {
				continue
			}
			visitedID[f.ID] = true
			fp := folderPathByID[f.ID]
			if fp != "" && !seenPath[fp] {
				if includeEmptyFolders || len(hostsByPath[fp]) > 0 {
					seenPath[fp] = true
					orderedPaths = append(orderedPaths, fp)
				}
			}
			walk(f.ID)
		}
	}
	walk("")
	// 补齐可能存在的孤儿文件夹路径
	var extraPaths []string
	for p := range hostsByPath {
		if p != "" && !seenPath[p] {
			seenPath[p] = true
			extraPaths = append(extraPaths, p)
		}
	}
	sort.Strings(extraPaths)
	orderedPaths = append(orderedPaths, extraPaths...)

	var sb strings.Builder
	writeHosts := func(list []HostProfile) {
		usedNames := make(map[string]int, len(list))
		for _, h := range list {
			name := sanitizeMobaXtermName(firstNonEmptyStr(h.Name, h.Host))
			low := strings.ToLower(name)
			if cnt := usedNames[low]; cnt > 0 {
				name = fmt.Sprintf("%s (%d)", name, cnt+1)
			}
			usedNames[low]++
			sb.WriteString(name)
			sb.WriteByte('=')
			sb.WriteString(formatMobaXtermBookmarkValue(h))
			sb.WriteString("\r\n")
		}
	}

	sb.WriteString("[Bookmarks]\r\n")
	sb.WriteString("SubRep=\r\n")
	sb.WriteString("ImgNum=42\r\n")
	writeHosts(hostsByPath[""])

	for i, fp := range orderedPaths {
		sb.WriteString("\r\n")
		sb.WriteString(fmt.Sprintf("[Bookmarks_%d]\r\n", i+1))
		sb.WriteString("SubRep=")
		sb.WriteString(strings.ReplaceAll(fp, "/", `\`))
		sb.WriteString("\r\n")
		sb.WriteString("ImgNum=41\r\n")
		writeHosts(hostsByPath[fp])
	}
	return sb.String(), len(orderedPaths)
}

func sanitizeMobaXtermName(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "=", "-")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if s == "" {
		return "session"
	}
	return s
}

func formatMobaXtermBookmarkValue(h HostProfile) string {
	const termTail = "#MobaFont%10%0%0%-1%15%236,236,236%30,30,30%180,180,192%0%-1%0%%xterm%-1%0%_Std_Colors_0_%80%24%0%1%-1%<none>%%0%0%-1#0# #-1"
	cleanVal := func(v string) string {
		v = strings.ReplaceAll(strings.TrimSpace(v), "%", "")
		v = strings.ReplaceAll(v, "#", "")
		return v
	}
	switch h.EffectiveProtocol() {
	case ProtocolTelnet:
		fields := []string{"1", cleanVal(h.Host), strconv.Itoa(h.EffectivePort()), cleanVal(h.User), "", "-1", "-1"}
		return "#98#" + strings.Join(fields, "%") + termTail
	case ProtocolRDP:
		rdpUser := cleanVal(h.User)
		if h.ProtocolCfg.RDP != nil {
			if dom := cleanVal(h.ProtocolCfg.RDP.Domain); dom != "" && rdpUser != "" {
				rdpUser = dom + `\` + rdpUser
			}
		}
		fields := []string{"4", cleanVal(h.Host), strconv.Itoa(h.EffectivePort()), rdpUser, "", "0", "0", "0", "0", "-1", "0", "-1", "0", "0", "0"}
		return "#91#" + strings.Join(fields, "%") + termTail
	case ProtocolSerial:
		portName := cleanVal(h.Host)
		baud := 115200
		dataBitsCode := "3"
		stopBitsCode := "0"
		parityCode := "0"
		flowCode := "0"
		if h.ProtocolCfg.Serial != nil {
			if h.ProtocolCfg.Serial.PortName != "" {
				portName = cleanVal(h.ProtocolCfg.Serial.PortName)
			}
			if h.ProtocolCfg.Serial.BaudRate > 0 {
				baud = h.ProtocolCfg.Serial.BaudRate
			}
			switch h.ProtocolCfg.Serial.DataBits {
			case 5:
				dataBitsCode = "0"
			case 6:
				dataBitsCode = "1"
			case 7:
				dataBitsCode = "2"
			}
			if h.ProtocolCfg.Serial.StopBits == 2 {
				stopBitsCode = "2"
			}
			switch strings.ToLower(strings.TrimSpace(h.ProtocolCfg.Serial.Parity)) {
			case "odd":
				parityCode = "1"
			case "even":
				parityCode = "2"
			}
			switch strings.ToLower(strings.TrimSpace(h.ProtocolCfg.Serial.FlowControl)) {
			case "xonxoff":
				flowCode = "1"
			case "rtscts":
				flowCode = "2"
			}
		}
		portIdx := "1"
		if upper := strings.ToUpper(strings.TrimPrefix(portName, `\\.\`)); strings.HasPrefix(upper, "COM") {
			if n, err := strconv.Atoi(strings.TrimPrefix(upper, "COM")); err == nil && n > 0 {
				portIdx = strconv.Itoa(n)
			}
		}
		fields := []string{"8", portIdx, strconv.Itoa(baud), dataBitsCode, stopBitsCode, parityCode, flowCode, "2", portName, "0"}
		return "#131#" + strings.Join(fields, "%") + termTail
	default:
		// MobaXterm SSH 协议段：0%host%port%user%%-1%-1%%%%%0%0%0%keyPath%%-1%0%0%0%%1080%%0%0%1
		fields := make([]string, 26)
		fields[0] = "0"
		fields[1] = cleanVal(h.Host)
		fields[2] = strconv.Itoa(h.EffectivePort())
		fields[3] = cleanVal(h.User)
		fields[5] = "-1"
		fields[6] = "-1"
		fields[11] = "0"
		fields[12] = "0"
		fields[13] = "0"
		fields[14] = cleanVal(h.KeyPath)
		fields[16] = "-1"
		fields[17] = "0"
		fields[18] = "0"
		fields[19] = "0"
		fields[21] = "1080"
		fields[23] = "0"
		fields[24] = "0"
		fields[25] = "1"
		return "#109#" + strings.Join(fields, "%") + termTail
	}
}

func buildBackupPayload(ds ExportDataset, hosts []HostProfile, folderPathByID map[string]string, hostByID map[string]HostProfile, includeSecrets bool) (BackupPayload, bool) {
	folderSet := map[string]bool{}
	for _, f := range ds.Folders {
		if p := folderPathByID[f.ID]; p != "" {
			folderSet[p] = true
		}
	}
	folders := make([]string, 0, len(folderSet))
	for p := range folderSet {
		folders = append(folders, p)
	}
	sort.Strings(folders)

	keyByID := make(map[string]SSHKeyRecord, len(ds.Keys))
	for _, k := range ds.Keys {
		keyByID[k.ID] = k
	}
	macroByID := make(map[string]MacroRecord, len(ds.Macros))
	for _, m := range ds.Macros {
		macroByID[m.ID] = m
	}

	hasSecrets := false

	// 按树层级顺序序列化全部文件夹配置（完整保留空文件夹与继承默认值）
	childrenByParent := make(map[string][]Folder)
	for _, f := range ds.Folders {
		childrenByParent[f.ParentID] = append(childrenByParent[f.ParentID], f)
	}
	for pid := range childrenByParent {
		childrenByParent[pid] = SortFoldersSlice(childrenByParent[pid], TreeSortManual)
	}
	bFolders := make([]BackupFolder, 0, len(ds.Folders))
	visitedFolder := make(map[string]bool, len(ds.Folders))
	appendBackupFolder := func(f Folder) {
		jumpName := ""
		if jh, ok := hostByID[f.DefaultJumpHostID]; ok {
			jumpName = jh.Name
		}
		keyName, keyFP := "", ""
		if k, ok := keyByID[f.DefaultKeyID]; ok {
			keyName = k.Name
			keyFP = k.Fingerprint
		}
		bf := BackupFolder{
			ID:                  f.ID,
			ParentID:            f.ParentID,
			Path:                folderPathByID[f.ID],
			Name:                f.Name,
			Color:               f.Color,
			Icon:                f.Icon,
			DefaultEnvTier:      f.DefaultEnvTier,
			DefaultUser:         f.DefaultUser,
			DefaultJumpHostID:   f.DefaultJumpHostID,
			DefaultJumpHostName: jumpName,
			DefaultKeyID:        f.DefaultKeyID,
			DefaultKeyName:      keyName,
			DefaultKeyFP:        keyFP,
			DefaultProxyType:    f.DefaultProxyType,
			DefaultProxyHost:    f.DefaultProxyHost,
			DefaultProxyPort:    f.DefaultProxyPort,
			DefaultProxyUser:    f.DefaultProxyUser,
			DefaultProxyCommand: f.DefaultProxyCommand,
			Expanded:            f.Expanded,
			SortOrder:           f.SortOrder,
		}
		if includeSecrets && f.DefaultProxyPass != "" {
			bf.DefaultProxyPass = f.DefaultProxyPass
			hasSecrets = true
		}
		bFolders = append(bFolders, bf)
	}
	var walkFolders func(pid string)
	walkFolders = func(pid string) {
		for _, f := range childrenByParent[pid] {
			if visitedFolder[f.ID] {
				continue
			}
			visitedFolder[f.ID] = true
			appendBackupFolder(f)
			walkFolders(f.ID)
		}
	}
	walkFolders("")
	for _, f := range ds.Folders {
		if !visitedFolder[f.ID] {
			visitedFolder[f.ID] = true
			appendBackupFolder(f)
		}
	}

	exportedIDs := make(map[string]bool, len(hosts))
	bHosts := make([]BackupHost, 0, len(hosts))
	for _, h := range hosts {
		exportedIDs[h.ID] = true
		jumpName := ""
		if jh, ok := hostByID[h.JumpHostID]; ok {
			jumpName = jh.Name
		}
		execSSHHostName := ""
		if h.ProtocolCfg.Exec != nil {
			if targetID := strings.TrimSpace(h.ProtocolCfg.Exec.SSHHostID); targetID != "" {
				if targetHost, ok := hostByID[targetID]; ok {
					execSSHHostName = targetHost.Name
				}
			}
		}
		keyName, keyFP := "", ""
		if k, ok := keyByID[h.KeyID]; ok {
			keyName = k.Name
			keyFP = k.Fingerprint
		}
		macroName := ""
		if m, ok := macroByID[h.AutoMacroID]; ok {
			macroName = m.Name
		}
		inheritVal := h.InheritFolderDefaults
		var protoCfgPtr *ProtocolConfig
		if h.ProtocolCfg.Serial != nil || h.ProtocolCfg.RDP != nil || h.ProtocolCfg.Exec != nil {
			cp := cloneProtocolConfig(h.ProtocolCfg)
			protoCfgPtr = &cp
		}
		bh := BackupHost{
			SourceID:              h.ID,
			Name:                  h.Name,
			FolderPath:            folderPathByID[h.FolderID],
			Protocol:              h.EffectiveProtocol(),
			Host:                  h.Host,
			Port:                  h.EffectivePort(),
			User:                  h.User,
			AuthType:              h.AuthType,
			KeyID:                 h.KeyID,
			KeyName:               keyName,
			KeyFingerprint:        keyFP,
			KeyPath:               h.KeyPath,
			EnvTier:               h.EnvTier,
			TmuxSession:           h.TmuxSession,
			JumpHostName:          jumpName,
			ExecSSHHostName:       execSSHHostName,
			ProxyType:             h.ProxyType,
			ProxyHost:             h.ProxyHost,
			ProxyPort:             h.ProxyPort,
			ProxyUser:             h.ProxyUser,
			ProxyCommand:          h.ProxyCommand,
			KeepAliveSec:          h.KeepAliveSec,
			ConnectTimeoutSec:     h.ConnectTimeoutSec,
			TermType:              h.TermType,
			ForwardAgent:          h.ForwardAgent,
			EnableX11:             h.EnableX11,
			EnvVars:               h.EnvVars,
			StartupCmd:            h.StartupCmd,
			AutoMacroID:           h.AutoMacroID,
			AutoMacroName:         macroName,
			FollowSFTP:            h.FollowSFTP,
			Pinned:                h.Pinned,
			InheritFolderDefaults: &inheritVal,
			Color:                 h.Color,
			ProtocolCfg:           protoCfgPtr,
			Tags:                  append([]string(nil), h.Tags...),
			Notes:                 h.Notes,
			OSFamily:              h.OSFamily,
			SortOrder:             h.SortOrder,
		}
		if includeSecrets {
			bh.Password = h.Password
			bh.KeyContent = h.KeyContent
			bh.Passphrase = h.Passphrase
			bh.TOTPSecret = h.TOTPSecret
			bh.ProxyPass = h.ProxyPass
			if bh.Password != "" || bh.KeyContent != "" || bh.Passphrase != "" || bh.TOTPSecret != "" || bh.ProxyPass != "" {
				hasSecrets = true
			}
		}
		bHosts = append(bHosts, bh)
	}

	bKeys := make([]BackupKey, 0, len(ds.Keys))
	for _, k := range ds.Keys {
		bk := BackupKey{
			ID:          k.ID,
			Name:        k.Name,
			KeyType:     k.KeyType,
			Fingerprint: k.Fingerprint,
			PublicKey:   k.PublicKey,
			Notes:       k.Notes,
		}
		if includeSecrets {
			bk.PrivateKey = k.PrivateKey
			bk.Passphrase = k.Passphrase
			if bk.PrivateKey != "" || bk.Passphrase != "" {
				hasSecrets = true
			}
		}
		bKeys = append(bKeys, bk)
	}

	var tunnels []ExportTunnel
	for _, tr := range ds.Tunnels {
		if !exportedIDs[tr.HostID] {
			continue
		}
		hName := ""
		if h, ok := hostByID[tr.HostID]; ok {
			hName = h.Name
		}
		tunnels = append(tunnels, ExportTunnel{
			HostName:   hName,
			Name:       tr.Name,
			Mode:       tr.Mode,
			BindHost:   tr.BindHost,
			ListenPort: tr.ListenPort,
			TargetHost: tr.TargetHost,
			TargetPort: tr.TargetPort,
			AutoStart:  tr.AutoStart,
		})
	}

	snippets := make([]QuickSnippet, 0, len(ds.Snippets))
	for _, sn := range ds.Snippets {
		snippets = append(snippets, QuickSnippet{
			Name:      sn.Name,
			Category:  sn.Category,
			Command:   sn.Command,
			AutoEnter: sn.AutoEnter,
			SortOrder: sn.SortOrder,
		})
	}

	var macros []MacroRecord
	for _, m := range ds.Macros {
		if m.HostID != "" && !exportedIDs[m.HostID] {
			continue
		}
		cp := m
		if m.Steps != nil {
			cp.Steps = append([]MacroStep(nil), m.Steps...)
		}
		macros = append(macros, cp)
	}

	var bookmarks []ExportSFTPBookmark
	for _, bm := range ds.SFTPBookmarks {
		if !exportedIDs[bm.HostID] {
			continue
		}
		hName := ""
		if h, ok := hostByID[bm.HostID]; ok {
			hName = h.Name
		}
		bookmarks = append(bookmarks, ExportSFTPBookmark{
			HostID:     bm.HostID,
			HostName:   hName,
			Name:       bm.Name,
			RemotePath: bm.RemotePath,
			SortOrder:  bm.SortOrder,
		})
	}

	var highlights []HighlightRule
	for _, hr := range ds.HighlightRules {
		highlights = append(highlights, hr)
	}

	return BackupPayload{
		IncludesSecrets: includeSecrets,
		Folders:         folders,
		FolderConfigs:   bFolders,
		Hosts:           bHosts,
		Tunnels:         tunnels,
		Snippets:        snippets,
		Keys:            bKeys,
		Macros:          macros,
		SFTPBookmarks:   bookmarks,
		HighlightRules:  highlights,
	}, hasSecrets
}
