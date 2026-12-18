package compare

import (
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// SessionKind identifies each Beyond Compare Pro-equivalent comparison or merge session type.
type SessionKind string

const (
	SessionAuto        SessionKind = "auto"
	SessionFolder      SessionKind = "folder"
	SessionFolderMerge SessionKind = "folder_merge"
	SessionFolderSync  SessionKind = "folder_sync"
	SessionText        SessionKind = "text"
	SessionTextMerge   SessionKind = "text_merge"
	SessionTable       SessionKind = "table"
	SessionHex         SessionKind = "hex"
	SessionPicture     SessionKind = "picture"
	SessionMP3         SessionKind = "mp3"
	SessionVersion     SessionKind = "version"
	SessionRegistry    SessionKind = "registry"
	SessionPatch       SessionKind = "patch"
)

// AllSessionKinds lists all concrete session types in canonical UI order.
func AllSessionKinds() []SessionKind {
	return []SessionKind{
		SessionFolder,
		SessionFolderMerge,
		SessionFolderSync,
		SessionText,
		SessionTextMerge,
		SessionTable,
		SessionHex,
		SessionPicture,
		SessionMP3,
		SessionVersion,
		SessionRegistry,
		SessionPatch,
	}
}

// EndpointKind identifies the transport/storage backing an endpoint path.
type EndpointKind string

const (
	EndpointLocal    EndpointKind = "local"
	EndpointArchive  EndpointKind = "archive"
	EndpointSnapshot EndpointKind = "snapshot"
	EndpointSFTP     EndpointKind = "sftp"
	EndpointFTP      EndpointKind = "ftp"
	EndpointWebDAV   EndpointKind = "webdav"
	EndpointRegistry EndpointKind = "registry"
	EndpointMemory   EndpointKind = "memory"
)

// EndpointSpec describes a normalized comparison side endpoint.
type EndpointSpec struct {
	Kind     EndpointKind `json:"kind"`
	Raw      string       `json:"raw"`
	Path     string       `json:"path"`
	HostID   string       `json:"hostId,omitempty"`
	Host     string       `json:"host,omitempty"`
	Port     int          `json:"port,omitempty"`
	Username string       `json:"username,omitempty"`
	Password string       `json:"password,omitempty"`
	SubPath  string       `json:"subPath,omitempty"` // optional inner path inside archive
	TLS      bool         `json:"tls,omitempty"`
}

// DiffStatus categorizes comparison state across folders, files, lines, cells, and structured keys.
type DiffStatus string

const (
	StatusSame         DiffStatus = "same"
	StatusDiff         DiffStatus = "diff"
	StatusUnimportant  DiffStatus = "unimportant"
	StatusLeftNewer    DiffStatus = "left_newer"
	StatusRightNewer   DiffStatus = "right_newer"
	StatusLeftOnly     DiffStatus = "left_only"
	StatusRightOnly    DiffStatus = "right_only"
	StatusConflict     DiffStatus = "conflict"
	StatusLeftChanged  DiffStatus = "left_changed"
	StatusRightChanged DiffStatus = "right_changed"
	StatusBothChanged  DiffStatus = "both_changed"
	StatusError        DiffStatus = "error"
)

// ContentCompareMode controls how Folder Compare verifies file content equality.
type ContentCompareMode string

const (
	ContentNone   ContentCompareMode = "none"
	ContentBinary ContentCompareMode = "binary"
	ContentCRC32  ContentCompareMode = "crc32"
	ContentSHA256 ContentCompareMode = "sha256"
	ContentRules  ContentCompareMode = "rules"
)

// FolderCriteria mirrors Beyond Compare Folder Compare comparison criteria.
type FolderCriteria struct {
	CompareTimestamp    bool               `json:"compareTimestamp"`
	TimestampToleranceS int                `json:"timestampToleranceSec"` // e.g. 2s FAT tolerance
	IgnoreDST           bool               `json:"ignoreDst"`             // ignore exact 1h DST skew
	IgnoreTimezone      bool               `json:"ignoreTimezone"`        // ignore whole-hour timezone skew
	CompareSize         bool               `json:"compareSize"`
	CompareAttributes   bool               `json:"compareAttributes"`
	CompareCase         bool               `json:"compareCase"`
	CompareVersion      bool               `json:"compareVersion"` // Windows PE version metadata
	ContentMode         ContentCompareMode `json:"contentMode"`
	FollowSymlinks      bool               `json:"followSymlinks"`
	ExpandArchives      bool               `json:"expandArchives"`
	FlattenFolders      bool               `json:"flattenFolders"` // ignore folder structure
	AlignDifferentCase  bool               `json:"alignDifferentCase"`
	TextRules           TextRuleConfig     `json:"textRules"`
}

// DefaultFolderCriteria returns sensible BC-compatible defaults.
func DefaultFolderCriteria() FolderCriteria {
	return FolderCriteria{
		CompareTimestamp:    true,
		TimestampToleranceS: 2,
		CompareSize:         true,
		ContentMode:         ContentNone,
		AlignDifferentCase:  true,
		TextRules:           DefaultTextRuleConfig(),
	}
}

// AlignmentOverride rewrites a left filename to match a different right filename (wildcard or regex).
type AlignmentOverride struct {
	Pattern     string `json:"pattern"`
	Replacement string `json:"replacement"`
	Regex       bool   `json:"regex"`
	Enabled     bool   `json:"enabled"`
}

// FilterConfig mirrors Beyond Compare name/size/date/attribute filters.
type FilterConfig struct {
	NameFilter        string              `json:"nameFilter"` // e.g. "*.go;*.ts;-node_modules\;-*.tmp"
	CaseSensitive     bool                `json:"caseSensitive"`
	MinSizeBytes      int64               `json:"minSizeBytes,omitempty"`
	MaxSizeBytes      int64               `json:"maxSizeBytes,omitempty"`
	ModifiedAfter     *time.Time          `json:"modifiedAfter,omitempty"`
	ModifiedBefore    *time.Time          `json:"modifiedBefore,omitempty"`
	ExcludeEmptyDirs  bool                `json:"excludeEmptyDirs"`
	ExcludeHidden     bool                `json:"excludeHidden"`
	ExcludeSystem     bool                `json:"excludeSystem"`
	AlignmentOverride []AlignmentOverride `json:"alignmentOverrides,omitempty"`
}

// DisplayFilter controls which diff categories are visible in folder/text/table/structured views.
type DisplayFilter string

const (
	DisplayAll            DisplayFilter = "all"
	DisplayDiffs          DisplayFilter = "diffs"
	DisplaySame           DisplayFilter = "same"
	DisplayOrphans        DisplayFilter = "orphans"
	DisplayNoOrphans      DisplayFilter = "no_orphans"
	DisplayLeftNewer      DisplayFilter = "left_newer"
	DisplayRightNewer     DisplayFilter = "right_newer"
	DisplayLeftOrphans    DisplayFilter = "left_orphans"
	DisplayRightOrphans   DisplayFilter = "right_orphans"
	DisplayConflicts      DisplayFilter = "conflicts"
	DisplayMergeable      DisplayFilter = "mergeable"
	DisplayDiffsNoOrphans DisplayFilter = "diffs_no_orphans"
	DisplayImportantDiffs DisplayFilter = "important_diffs"
)

// TextReplacement treats matching text on left as equivalent to Replacement on right.
type TextReplacement struct {
	Find        string `json:"find"`
	Replace     string `json:"replace"`
	Regex       bool   `json:"regex"`
	CaseSens    bool   `json:"caseSensitive"`
	Unimportant bool   `json:"unimportant"` // mark replacement difference as unimportant instead of equal
	Enabled     bool   `json:"enabled"`
}

// GrammarElement defines a syntax element classification for unimportant difference filtering.
type GrammarElement struct {
	Name        string `json:"name"` // comments | strings | numbers | timestamps | custom
	Pattern     string `json:"pattern"`
	Important   bool   `json:"important"`
	LineComment bool   `json:"lineComment,omitempty"`
	BlockStart  string `json:"blockStart,omitempty"`
	BlockEnd    string `json:"blockEnd,omitempty"`
}

// TextRuleConfig mirrors Beyond Compare Text Compare / File Format importance & alignment rules.
type TextRuleConfig struct {
	CustomFormats       []FileFormatSpec  `json:"-"`
	IgnoreLeadingWS     bool              `json:"ignoreLeadingWS"`
	IgnoreTrailingWS    bool              `json:"ignoreTrailingWS"`
	IgnoreAllWS         bool              `json:"ignoreAllWS"`
	IgnoreBlankLines    bool              `json:"ignoreBlankLines"`
	IgnoreCase          bool              `json:"ignoreCase"`
	IgnoreLineEndings   bool              `json:"ignoreLineEndings"`
	IgnoreComments      bool              `json:"ignoreComments"`
	IgnoreStrings       bool              `json:"ignoreStrings"`
	IgnoreUnimportant   bool              `json:"ignoreUnimportant"` // toggle treating unimportant diffs as equal
	SortLines           bool              `json:"sortLines"`
	TabSize             int               `json:"tabSize"`
	ContextLines        int               `json:"contextLines"`
	LeftEncoding        string            `json:"leftEncoding"` // auto | utf-8 | utf-8-bom | utf-16le | utf-16be | gbk | gb18030 | shift-jis | euc-kr | latin1
	RightEncoding       string            `json:"rightEncoding"`
	FormatID            string            `json:"formatId,omitempty"`
	CustomUnimportantRe []string          `json:"customUnimportantRegex,omitempty"`
	Replacements        []TextReplacement `json:"replacements,omitempty"`
}

// DefaultTextRuleConfig returns standard text comparison defaults.
func DefaultTextRuleConfig() TextRuleConfig {
	return TextRuleConfig{
		IgnoreLineEndings: true,
		TabSize:           4,
		ContextLines:      3,
		LeftEncoding:      "auto",
		RightEncoding:     "auto",
	}
}

// SyncPreset mirrors Beyond Compare Folder Sync presets.
type SyncPreset string

const (
	SyncUpdateRight SyncPreset = "update_right"
	SyncUpdateLeft  SyncPreset = "update_left"
	SyncUpdateBoth  SyncPreset = "update_both"
	SyncMirrorRight SyncPreset = "mirror_right"
	SyncMirrorLeft  SyncPreset = "mirror_left"
	SyncCustom      SyncPreset = "custom"
)

// SyncAction describes the planned operation for a single file/folder entry.
type SyncAction string

const (
	SyncNone        SyncAction = "none"
	SyncCopyToRight SyncAction = "copy_right"
	SyncCopyToLeft  SyncAction = "copy_left"
	SyncDeleteLeft  SyncAction = "delete_left"
	SyncDeleteRight SyncAction = "delete_right"
	SyncConflict    SyncAction = "conflict"
)

// SyncConfig defines custom action rules for Folder Sync.
type SyncConfig struct {
	Preset            SyncPreset `json:"preset"`
	LeftOrphanAction  SyncAction `json:"leftOrphanAction"`
	RightOrphanAction SyncAction `json:"rightOrphanAction"`
	LeftNewerAction   SyncAction `json:"leftNewerAction"`
	RightNewerAction  SyncAction `json:"rightNewerAction"`
	DiffAction        SyncAction `json:"diffAction"`
	UseRecycleBin     bool       `json:"useRecycleBin"`
	SyncEmptyDirs     bool       `json:"syncEmptyDirs"`
	BackupOverwritten bool       `json:"backupOverwritten"`
}

// DefaultSyncConfig builds the canonical action mapping for a preset.
func DefaultSyncConfig(preset SyncPreset) SyncConfig {
	cfg := SyncConfig{
		Preset:            preset,
		UseRecycleBin:     true,
		BackupOverwritten: true,
		SyncEmptyDirs:     true,
	}
	switch preset {
	case SyncCustom:
		cfg.LeftOrphanAction = SyncNone
		cfg.RightOrphanAction = SyncNone
		cfg.LeftNewerAction = SyncNone
		cfg.RightNewerAction = SyncNone
		cfg.DiffAction = SyncNone
	case SyncUpdateLeft:
		cfg.RightOrphanAction = SyncCopyToLeft
		cfg.RightNewerAction = SyncCopyToLeft
		cfg.LeftOrphanAction = SyncNone
		cfg.LeftNewerAction = SyncNone
		cfg.DiffAction = SyncCopyToLeft
	case SyncUpdateBoth:
		cfg.LeftOrphanAction = SyncCopyToRight
		cfg.RightOrphanAction = SyncCopyToLeft
		cfg.LeftNewerAction = SyncCopyToRight
		cfg.RightNewerAction = SyncCopyToLeft
		cfg.DiffAction = SyncConflict
	case SyncMirrorRight:
		cfg.LeftOrphanAction = SyncCopyToRight
		cfg.RightOrphanAction = SyncDeleteRight
		cfg.LeftNewerAction = SyncCopyToRight
		cfg.RightNewerAction = SyncCopyToRight
		cfg.DiffAction = SyncCopyToRight
	case SyncMirrorLeft:
		cfg.LeftOrphanAction = SyncDeleteLeft
		cfg.RightOrphanAction = SyncCopyToLeft
		cfg.LeftNewerAction = SyncCopyToLeft
		cfg.RightNewerAction = SyncCopyToLeft
		cfg.DiffAction = SyncCopyToLeft
	default: // SyncUpdateRight
		cfg.Preset = SyncUpdateRight
		cfg.LeftOrphanAction = SyncCopyToRight
		cfg.LeftNewerAction = SyncCopyToRight
		cfg.RightOrphanAction = SyncNone
		cfg.RightNewerAction = SyncNone
		cfg.DiffAction = SyncCopyToRight
	}
	return cfg
}

// ColumnRole defines how a column participates in Table/Data Compare.
type ColumnRole string

const (
	ColStandard    ColumnRole = "standard"
	ColKey         ColumnRole = "key"
	ColUnimportant ColumnRole = "unimportant"
)

// ColumnRule configures per-column comparison semantics.
type ColumnRule struct {
	Index            int        `json:"index"`
	Name             string     `json:"name"`
	Role             ColumnRole `json:"role"`
	Numeric          bool       `json:"numeric"`
	NumericTolerance float64    `json:"numericTolerance"`
	IgnoreCase       bool       `json:"ignoreCase"`
	IgnoreWhitespace bool       `json:"ignoreWhitespace"`
}

// TableRuleConfig configures Table/CSV/Excel comparison.
type TableRuleConfig struct {
	Delimiter        rune         `json:"delimiter"` // 0 = auto detect (comma/tab/semicolon/pipe)
	HasHeader        bool         `json:"hasHeader"`
	SortByKeys       bool         `json:"sortByKeys"`
	IgnoreCase       bool         `json:"ignoreCase"`
	IgnoreWhitespace bool         `json:"ignoreWhitespace"`
	NumericTolerance float64      `json:"numericTolerance"`
	LeftSheet        string       `json:"leftSheet,omitempty"`
	RightSheet       string       `json:"rightSheet,omitempty"`
	Columns          []ColumnRule `json:"columns,omitempty"`
}

// DefaultTableRuleConfig returns sensible table compare defaults.
func DefaultTableRuleConfig() TableRuleConfig {
	return TableRuleConfig{
		HasHeader:  true,
		SortByKeys: true,
	}
}

// HexAlignMode controls binary comparison alignment.
type HexAlignMode string

const (
	HexAlignFast   HexAlignMode = "fast"
	HexAlignResync HexAlignMode = "resync"
	HexAlignNone   HexAlignMode = "none"
)

// HexRuleConfig configures Hex Compare layout and alignment.
type HexRuleConfig struct {
	AlignMode    HexAlignMode `json:"alignMode"`
	BytesPerLine int          `json:"bytesPerLine"` // 8, 16, 32
	GroupSize    int          `json:"groupSize"`    // 1, 2, 4, 8
	ResyncWindow int          `json:"resyncWindow"` // lookahead window for resync alignment
}

// DefaultHexRuleConfig returns standard 16-byte row hex compare settings.
func DefaultHexRuleConfig() HexRuleConfig {
	return HexRuleConfig{
		AlignMode:    HexAlignFast,
		BytesPerLine: 16,
		GroupSize:    1,
		ResyncWindow: 256,
	}
}

// PictureCompareMode mirrors Beyond Compare Picture Compare visualization modes.
type PictureCompareMode string

const (
	PicModeTolerance PictureCompareMode = "tolerance"
	PicModeMismatch  PictureCompareMode = "mismatch"
	PicModeBlend     PictureCompareMode = "blend"
	PicModeSwipe     PictureCompareMode = "swipe"
)

// PictureRuleConfig configures Picture Compare rendering and diff tolerance.
type PictureRuleConfig struct {
	Mode          PictureCompareMode `json:"mode"`
	Tolerance     int                `json:"tolerance"`     // 0..255 per-channel / euclidean tolerance
	BlendRatio    float32            `json:"blendRatio"`    // 0..1
	SwipePosition float32            `json:"swipePosition"` // 0..1
	SwipeVertical bool               `json:"swipeVertical"`
	IgnoreAlpha   bool               `json:"ignoreAlpha"`
	Checkerboard  bool               `json:"checkerboard"`
	OffsetX       int                `json:"offsetX"`     // shift right image X pixels
	OffsetY       int                `json:"offsetY"`     // shift right image Y pixels
	RotateLeft    int                `json:"rotateLeft"`  // 0, 90, 180, 270
	RotateRight   int                `json:"rotateRight"` // 0, 90, 180, 270
	FlipLeftH     bool               `json:"flipLeftH"`
	FlipRightH    bool               `json:"flipRightH"`
}

// DefaultPictureRuleConfig returns standard Picture Compare defaults.
func DefaultPictureRuleConfig() PictureRuleConfig {
	return PictureRuleConfig{
		Mode:          PicModeTolerance,
		Tolerance:     8,
		BlendRatio:    0.5,
		SwipePosition: 0.5,
		Checkerboard:  true,
	}
}

// ParseEndpoint classifies a raw path or URL into an EndpointSpec.
func ParseEndpoint(raw string) EndpointSpec {
	s := CleanPath(raw)
	if base, sub, ok := strings.Cut(s, "::/"); ok && (IsArchivePath(base) || IsSnapshotPath(base)) {
		ep := ParseEndpoint(base)
		ep.SubPath = sub
		ep.Raw = s
		return ep
	}
	if s == "" {
		return EndpointSpec{Kind: EndpointLocal}
	}
	low := strings.ToLower(s)
	switch {
	case strings.HasPrefix(low, "sftp://") || strings.HasPrefix(low, "ssh://"):
		return parseRemoteEndpoint(EndpointSFTP, s)
	case strings.HasPrefix(low, "ftp://") || strings.HasPrefix(low, "ftps://"):
		spec := parseRemoteEndpoint(EndpointFTP, s)
		spec.TLS = strings.HasPrefix(low, "ftps://")
		return spec
	case strings.HasPrefix(low, "webdav://") || strings.HasPrefix(low, "webdavs://") ||
		strings.HasPrefix(low, "dav://") || strings.HasPrefix(low, "davs://") ||
		strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://"):
		spec := parseRemoteEndpoint(EndpointWebDAV, s)
		spec.TLS = strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "webdavs://") || strings.HasPrefix(low, "davs://")
		return spec
	case IsRegistryRootPath(s) || strings.HasSuffix(low, ".reg"):
		return EndpointSpec{Kind: EndpointRegistry, Raw: s, Path: s}
	case IsSnapshotPath(s):
		return EndpointSpec{Kind: EndpointSnapshot, Raw: s, Path: s}
	case IsArchivePath(s):
		return EndpointSpec{Kind: EndpointArchive, Raw: s, Path: s}
	default:
		return EndpointSpec{Kind: EndpointLocal, Raw: s, Path: s}
	}
}

func parseRemoteEndpoint(kind EndpointKind, raw string) EndpointSpec {
	spec := EndpointSpec{Kind: kind, Raw: raw}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || strings.ContainsAny(u.Path, "\r\n\x00\\") {
		return EndpointSpec{Raw: SafeLabel(raw)}
	}
	spec.Host = u.Hostname()
	if u.User != nil {
		spec.Username = u.User.Username()
		spec.Password, _ = u.User.Password()
	}
	if u.Port() != "" {
		spec.Port, err = strconv.Atoi(u.Port())
		if err != nil || spec.Port <= 0 || spec.Port > 65535 {
			return EndpointSpec{Raw: SafeLabel(raw)}
		}
	}
	remotePath := path.Clean("/" + strings.TrimPrefix(u.Path, "/"))
	if remotePath != "/" && strings.HasSuffix(u.Path, "/") {
		remotePath += "/"
	}
	// For sftp://hostId/path without dots/user/port, Host may be an AgentDeck SSH HostProfile ID.
	if kind == EndpointSFTP && spec.Username == "" && spec.Port == 0 && !strings.Contains(spec.Host, ":") {
		spec.HostID = spec.Host
	}
	spec.Path = remotePath
	return spec
}

// IsArchivePath returns true when path points to a supported virtual-folder archive.
func IsArchivePath(p string) bool {
	low := strings.ToLower(strings.TrimSpace(p))
	for _, ext := range []string{
		".zip", ".jar", ".war", ".ear", ".whl", ".nupkg", ".vsix", ".apk",
		".tar", ".tar.gz", ".tgz", ".tar.zst", ".tzst", ".tar.xz", ".txz", ".tar.bz2", ".tbz2",
		".gz", ".zst", ".7z", ".rar",
	} {
		if strings.HasSuffix(low, ext) {
			return true
		}
	}
	return false
}

// IsSnapshotPath returns true when path points to an AgentDeck or Beyond Compare folder snapshot.
func IsSnapshotPath(p string) bool {
	low := strings.ToLower(strings.TrimSpace(p))
	return strings.HasSuffix(low, ".adsnap") ||
		strings.HasSuffix(low, ".adsnap.json") ||
		strings.HasSuffix(low, ".adsnap.json.gz") ||
		strings.HasSuffix(low, ".bcss")
}

// IsRegistryRootPath reports whether path begins with a Windows registry hive prefix.
func IsRegistryRootPath(p string) bool {
	up := strings.ToUpper(strings.TrimSpace(p))
	for _, hive := range []string{
		"HKEY_CURRENT_USER", "HKCU",
		"HKEY_LOCAL_MACHINE", "HKLM",
		"HKEY_CLASSES_ROOT", "HKCR",
		"HKEY_USERS", "HKU",
		"HKEY_CURRENT_CONFIG", "HKCC",
	} {
		if up == hive || strings.HasPrefix(up, hive+`\`) || strings.HasPrefix(up, hive+"/") {
			return true
		}
	}
	return false
}

// DetectSessionKind infers the best comparison session type from one or two paths.
func DetectSessionKind(left, right string) SessionKind { return detectSessionKind(left, right, true) }
func GuessSessionKind(left, right string) SessionKind  { return detectSessionKind(left, right, false) }
func detectSessionKind(left, right string, stat bool) SessionKind {
	l := CleanPath(left)
	r := CleanPath(right)
	if ep := ParseEndpoint(l); ep.SubPath != "" {
		l = ep.SubPath
	}
	if ep := ParseEndpoint(r); ep.SubPath != "" {
		r = ep.SubPath
	}
	if l == "" && r == "" {
		return SessionText
	}
	if IsRegistryRootPath(l) || IsRegistryRootPath(r) ||
		strings.HasSuffix(strings.ToLower(l), ".reg") || strings.HasSuffix(strings.ToLower(r), ".reg") {
		return SessionRegistry
	}
	if strings.HasSuffix(strings.ToLower(l), ".patch") || strings.HasSuffix(strings.ToLower(l), ".diff") {
		if r == "" {
			return SessionPatch
		}
	}
	// Check if either side is a directory, archive, snapshot, or remote endpoint.
	for _, p := range []string{l, r} {
		if p == "" {
			continue
		}
		ep := ParseEndpoint(p)
		if ep.Kind == EndpointArchive || ep.Kind == EndpointSnapshot {
			return SessionFolder
		}
		if ep.Kind == EndpointSFTP || ep.Kind == EndpointFTP || ep.Kind == EndpointWebDAV {
			if strings.HasSuffix(ep.Path, "/") || filepath.Ext(ep.Path) == "" {
				return SessionFolder
			}
		}
		if ep.Kind == EndpointLocal && stat && !strings.Contains(left, "::/") && !strings.Contains(right, "::/") {
			if st, err := os.Stat(p); err == nil && st.IsDir() {
				return SessionFolder
			}
		}
	}

	ext := strings.ToLower(filepath.Ext(firstNonEmptyStr(l, r)))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".tif", ".tiff", ".ico":
		return SessionPicture
	case ".csv", ".tsv", ".xlsx":
		return SessionTable
	case ".mp3", ".flac", ".wav", ".ogg", ".m4a", ".aac", ".opus", ".wma":
		return SessionMP3
	case ".exe", ".dll", ".sys", ".ocx", ".scr", ".cpl", ".so", ".dylib", ".elf":
		return SessionVersion
	case ".bin", ".dat", ".rom", ".iso", ".img", ".db", ".sqlite", ".sqlite3", ".duckdb", ".wasm", ".o", ".obj", ".a", ".lib", ".pdb", ".class", ".pyc":
		return SessionHex
	}
	return SessionText
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
