package windrv

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/drivers/hwids"
)

// PackageStatus 描述 DriverStore 中第三方驱动包的分类状态（严格偏序模型）。
type PackageStatus string

const (
	StatusActive           PackageStatus = "active"            // 至少被 1 个在线设备引用（含 Extension INF）
	StatusDisconnectedOnly PackageStatus = "disconnected_only" // 仅被未连接的幽灵设备引用
	StatusUnusedLatest     PackageStatus = "unused_latest"     // 未被设备引用，但属当前该驱动最新版本
	StatusOldSuperseded    PackageStatus = "old_superseded"    // 被严格更新版本（Ver>= && Date>=）取代
	StatusOldDuplicate     PackageStatus = "old_duplicate"     // 同版本同日期的冗余重复包
	StatusReview           PackageStatus = "review"            // 版本与日期顺序冲突，需人工复核，绝不自动勾选
)

// DriverVersion 表示四段 16 位 Windows 驱动版本号。
type DriverVersion struct {
	Major    uint16 `json:"major"`
	Minor    uint16 `json:"minor"`
	Build    uint16 `json:"build"`
	Revision uint16 `json:"revision"`
}

// VersionFromUint64 从 drvstore.dll 64 位打包整数解码四段版本号。
func VersionFromUint64(v uint64) DriverVersion {
	return DriverVersion{
		Major:    uint16((v >> 48) & 0xFFFF),
		Minor:    uint16((v >> 32) & 0xFFFF),
		Build:    uint16((v >> 16) & 0xFFFF),
		Revision: uint16(v & 0xFFFF),
	}
}

// ParseDriverVersion 解析形如 "32.0.15.7242" 的驱动版本字符串。
func ParseDriverVersion(raw string) (DriverVersion, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return DriverVersion{}, false
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 4 {
		return DriverVersion{}, false
	}
	var vals [4]uint16
	for i, p := range parts {
		n, err := strconv.ParseUint(strings.TrimSpace(p), 10, 16)
		if err != nil {
			return DriverVersion{}, false
		}
		vals[i] = uint16(n)
	}
	return DriverVersion{Major: vals[0], Minor: vals[1], Build: vals[2], Revision: vals[3]}, true
}

func (v DriverVersion) IsZero() bool {
	return v.Major == 0 && v.Minor == 0 && v.Build == 0 && v.Revision == 0
}

func (v DriverVersion) String() string {
	if v.IsZero() {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d.%d", v.Major, v.Minor, v.Build, v.Revision)
}

// Compare 比较两个驱动版本（-1 / 0 / +1）。
func (v DriverVersion) Compare(other DriverVersion) int {
	a := [4]uint16{v.Major, v.Minor, v.Build, v.Revision}
	b := [4]uint16{other.Major, other.Minor, other.Build, other.Revision}
	for i := 0; i < 4; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

// NvidiaFriendlyVersion 将 NVIDIA WDDM 版本号（如 32.0.15.7242）转换为对外版本号（如 572.42）。
func (v DriverVersion) NvidiaFriendlyVersion() string {
	if v.IsZero() {
		return ""
	}
	digits := fmt.Sprintf("%d%04d", v.Build, v.Revision)
	if len(digits) < 5 {
		return ""
	}
	tail := digits[len(digits)-5:]
	return tail[:3] + "." + tail[3:]
}

// DeviceRef 表示与某个 DriverStore 包关联的轻量设备引用。
type DeviceRef struct {
	InstanceID   string `json:"instanceId"`
	Name         string `json:"name"`
	Present      bool   `json:"present"`
	ProblemCode  uint32 `json:"problemCode,omitempty"`
	IsExtension  bool   `json:"isExtension,omitempty"` // true 表示经 DEVPKEY_Device_DriverExtendedInfs 绑定
}

// DeviceInfo 描述由 cfgmgr32.dll 枚举出的单台硬件/虚拟 PnP 设备及其当前驱动状态。
type DeviceInfo struct {
	InstanceID     string       `json:"instanceId"`
	FriendlyName   string       `json:"friendlyName"`
	Description    string       `json:"description,omitempty"`
	Class          string       `json:"class"`
	ClassGUID      string       `json:"classGuid,omitempty"`
	Category       string       `json:"category"` // gpu | network | audio | chipset | storage | usb | display | virtual | other
	Manufacturer   string       `json:"manufacturer,omitempty"`
	Provider       string       `json:"provider,omitempty"`
	DriverInf      string       `json:"driverInf,omitempty"`
	ExtendedInfs   []string     `json:"extendedInfs,omitempty"`
	DriverVersion  string       `json:"driverVersion,omitempty"`
	FriendlyVer    string       `json:"friendlyVer,omitempty"`
	DriverDate     time.Time    `json:"driverDate,omitempty"`
	HardwareIDs    []string     `json:"hardwareIds,omitempty"`
	CompatibleIDs  []string     `json:"compatibleIds,omitempty"`
	Present        bool         `json:"present"`
	StatusFlags    uint32       `json:"statusFlags,omitempty"`
	ProblemCode    uint32       `json:"problemCode,omitempty"`
	SignerLabel    string       `json:"signerLabel,omitempty"`
	SignerName     string       `json:"signerName,omitempty"`
	Virtual        bool         `json:"virtual,omitempty"`
	HWMatch        *hwids.Match `json:"hwMatch,omitempty"`
}

// DisplayName 返回设备最可读的名称。
func (d DeviceInfo) DisplayName() string {
	if strings.TrimSpace(d.FriendlyName) != "" {
		return d.FriendlyName
	}
	if strings.TrimSpace(d.Description) != "" {
		return d.Description
	}
	if d.HWMatch != nil && d.HWMatch.DeviceName != "" {
		return d.HWMatch.DeviceName
	}
	return d.InstanceID
}

// DriverPackage 描述 Windows DriverStore 中的单个第三方驱动包（oem*.inf）。
type DriverPackage struct {
	PublishedName           string        `json:"publishedName"` // 如 oem56.inf
	OriginalName            string        `json:"originalName"`  // 如 nv_dispig.inf
	StoreInfPath            string        `json:"storeInfPath"`
	StoreFolder             string        `json:"storeFolder"`
	Class                   string        `json:"class"`
	ClassGUID               string        `json:"classGuid,omitempty"`
	ExtensionID             string        `json:"extensionId,omitempty"`
	Provider                string        `json:"provider"`
	SignerName              string        `json:"signerName,omitempty"`
	SignerScore             uint32        `json:"signerScore,omitempty"`
	SignerLabel             string        `json:"signerLabel,omitempty"` // WHQL | Logo | Authenticode | Inbox | Unsigned
	Version                 DriverVersion `json:"version"`
	Date                    time.Time     `json:"date,omitempty"`
	ImportDate              time.Time     `json:"importDate,omitempty"`
	SizeBytes               int64         `json:"sizeBytes"`
	SizeExact               bool          `json:"sizeExact"`
	BootCritical            bool          `json:"bootCritical,omitempty"`
	InUse                   bool          `json:"inUse,omitempty"`
	ActiveDeviceCount       int           `json:"activeDeviceCount,omitempty"`
	DisconnectedDeviceCount int           `json:"disconnectedDeviceCount,omitempty"`
	Devices                 []DeviceRef   `json:"devices,omitempty"`
	Status                  PackageStatus `json:"status"`
	SupersededBy            string        `json:"supersededBy,omitempty"`
	Protected               bool          `json:"protected,omitempty"`
	ProtectionKey           string        `json:"protectionKey"`
	AutoSelectable          bool          `json:"autoSelectable,omitempty"`
}

// UpdateCandidate 描述来自 Windows Update (WUA) 或 Microsoft Update Catalog 的官方驱动更新候选。
type UpdateCandidate struct {
	Source           string    `json:"source"` // wua | catalog
	ID               string    `json:"id"`
	Title            string    `json:"title"`
	Version          string    `json:"version,omitempty"`
	Date             time.Time `json:"date,omitempty"`
	SizeBytes        int64     `json:"sizeBytes,omitempty"`
	Class            string    `json:"class,omitempty"`
	Manufacturer     string    `json:"manufacturer,omitempty"`
	DeviceInstanceID string    `json:"deviceInstanceId,omitempty"`
	DeviceName       string    `json:"deviceName,omitempty"`
	MatchedHWID      string    `json:"matchedHwid,omitempty"`
	CatalogGUID      string    `json:"catalogGuid,omitempty"`
	DownloadURLs     []string  `json:"downloadUrls,omitempty"`
	TrustLevel       string    `json:"trustLevel"` // official_wua | query_only | verified
	VerifiedSigner   string    `json:"verifiedSigner,omitempty"`
	ExtractedInfPath string    `json:"extractedInfPath,omitempty"`
	IsDownloaded     bool      `json:"isDownloaded,omitempty"`
}

// BackupFileHash 记录备份清单中单个文件的路径、大小与 SHA-256。
type BackupFileHash struct {
	RelPath string `json:"relPath"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
}

// BackupPackageEntry 描述 manifest.txt 中的单个驱动包备份记录。
type BackupPackageEntry struct {
	Published string           `json:"published"`
	Inf       string           `json:"inf"`
	Class     string           `json:"class"`
	Provider  string           `json:"provider"`
	Version   string           `json:"version"`
	Date      string           `json:"date"`
	Folder    string           `json:"folder"`
	Devices   []string         `json:"devices,omitempty"`
	Files     []BackupFileHash `json:"files"`
}

// BackupManifest 描述一次驱动备份快照的完整清单。
type BackupManifest struct {
	Version    int                  `json:"version"`
	Dir        string               `json:"dir"`
	CreatedAt  time.Time            `json:"createdAt"`
	Packages   []BackupPackageEntry `json:"packages"`
	TotalBytes int64                `json:"totalBytes"`
}

// BackupSummary 用于列表展示已有驱动备份快照摘要。
type BackupSummary struct {
	ID           string    `json:"id"`
	Dir          string    `json:"dir"`
	CreatedAt    time.Time `json:"createdAt"`
	PackageCount int       `json:"packageCount"`
	TotalBytes   int64     `json:"totalBytes"`
	Verified     bool      `json:"verified"`
	VerifyError  string    `json:"verifyError,omitempty"`
}

// PowerStatus 描述当前电源供电状态（用于重型驱动安装前笔记本低电量保护）。
type PowerStatus struct {
	OnAC           bool `json:"onAc"`
	HasBattery     bool `json:"hasBattery"`
	BatteryPercent int  `json:"batteryPercent"` // -1 表示未知
}

// DisplayFallbackStatus 描述 BasicDisplay / BasicRender 服务与设备状态（显卡强删防黑屏预检）。
type DisplayFallbackStatus struct {
	Safe                 bool   `json:"safe"`
	BasicDisplayDisabled bool   `json:"basicDisplayDisabled"`
	BasicRenderDisabled  bool   `json:"basicRenderDisabled"`
	Reason               string `json:"reason,omitempty"`
}

// Snapshot 汇总一次完整硬件与 DriverStore 只读扫描结果。
type Snapshot struct {
	Devices              []DeviceInfo    `json:"devices"`
	Packages             []DriverPackage `json:"packages"`
	LayoutVerified       bool            `json:"layoutVerified"`
	LayoutError          string          `json:"layoutError,omitempty"`
	TotalPackagesBytes   int64           `json:"totalPackagesBytes"`
	OldPackagesCount     int             `json:"oldPackagesCount"`
	OldPackagesBytes     int64           `json:"oldPackagesBytes"`
	ProblemDeviceCount   int             `json:"problemDeviceCount"`
	GhostDeviceCount     int             `json:"ghostDeviceCount"`
	UnsignedPackageCount int             `json:"unsignedPackageCount"`
	ScannedAt            time.Time       `json:"scannedAt"`
	ElapsedMs            int64           `json:"elapsedMs"`
	Warnings             []string        `json:"warnings,omitempty"`
}

// DeleteResult 描述单个驱动包删除结果。
type DeleteResult struct {
	PublishedName  string `json:"publishedName"`
	OriginalName   string `json:"originalName"`
	OK             bool   `json:"ok"`
	RebootRequired bool   `json:"rebootRequired,omitempty"`
	ExitCode       int    `json:"exitCode,omitempty"`
	FreedBytes     int64  `json:"freedBytes,omitempty"`
	Error          string `json:"error,omitempty"`
}

// SignerScoreToLabel 将 drvstore.dll 的 SignerScore 映射为可读签名等级标签。
func SignerScoreToLabel(score uint32, signerName string) string {
	switch score {
	case 0x0D000001:
		return "WHQL Premium"
	case 0x0D000002:
		return "WHQL Logo"
	case 0x0D000003:
		return "Inbox"
	case 0x0D000005:
		return "WHQL"
	case 0x0D000004:
		if strings.TrimSpace(signerName) != "" {
			return "Signed"
		}
		return "Unclassified"
	case 0x0F000000:
		return "Authenticode"
	case 0x80000000, 0xC0000000:
		return "Unsigned"
	default:
		if strings.Contains(strings.ToLower(signerName), "microsoft windows hardware compatibility") {
			return "WHQL"
		}
		if strings.TrimSpace(signerName) != "" {
			return "Signed"
		}
		return "Unsigned"
	}
}

// CategorizeDeviceClass 将 Windows PnP 设备类别归一化为便于 UI 分组的语义类别。
func CategorizeDeviceClass(className, instanceID string) (category string, virtual bool) {
	upID := strings.ToUpper(strings.TrimSpace(instanceID))
	if strings.HasPrefix(upID, `ROOT\`) || strings.HasPrefix(upID, `SWD\`) || strings.HasPrefix(upID, `HTREE\`) || strings.HasPrefix(upID, `STORAGE\VOLUME`) {
		virtual = true
	}
	low := strings.ToLower(strings.TrimSpace(className))
	switch {
	case low == "display":
		return "gpu", virtual
	case low == "net" || low == "bluetooth" || low == "nettrans" || low == "netservice":
		return "network", virtual
	case low == "media" || low == "audioendpoint" || low == "audioprocessingobject":
		return "audio", virtual
	case low == "diskdrive" || low == "scsiadapter" || low == "hdc" || low == "nvme":
		return "storage", virtual
	case low == "usb" || low == "usbdevice" || low == "hidclass" || low == "keyboard" || low == "mouse" || low == "camera" || low == "image":
		return "usb", virtual
	case low == "monitor":
		return "display", virtual
	case low == "system" || low == "processor" || low == "firmware" || low == "securitydevices" || low == "computer":
		return "chipset", virtual
	case virtual || low == "softwaredevice" || low == "softwarecomponent":
		return "virtual", true
	default:
		return "other", virtual
	}
}
