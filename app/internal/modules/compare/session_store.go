package compare

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SavedSession persists a named comparison/merge session with full rules and filters.
type SavedSession struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Folder       string            `json:"folder,omitempty"` // optional logical session folder
	Kind         SessionKind       `json:"kind"`
	Left         string            `json:"left"`
	Right        string            `json:"right"`
	Base         string            `json:"base,omitempty"`
	Output       string            `json:"output,omitempty"`
	LeftHostID   string            `json:"leftHostId,omitempty"`
	RightHostID  string            `json:"rightHostId,omitempty"`
	FolderRules  FolderCriteria    `json:"folderRules"`
	Filter       FilterConfig      `json:"filter"`
	Sync         SyncConfig        `json:"sync"`
	TextRules    TextRuleConfig    `json:"textRules"`
	TableRules   TableRuleConfig   `json:"tableRules"`
	HexRules     HexRuleConfig     `json:"hexRules"`
	PictureRules PictureRuleConfig `json:"pictureRules"`
	Pinned       bool              `json:"pinned,omitempty"`
	LastOpenedAt time.Time         `json:"lastOpenedAt"`
	CreatedAt    time.Time         `json:"createdAt"`
}

// SessionStoreData is the serialized configuration file stored under <DataRoot>/config/compare_sessions.json.
type SessionStoreData struct {
	Version       int              `json:"version"`
	Saved         []SavedSession   `json:"saved"`
	Recent        []SavedSession   `json:"recent"`
	CustomFormats []FileFormatSpec `json:"customFormats,omitempty"`
	SavedScripts  []SavedScript    `json:"savedScripts,omitempty"`
}

// SavedScript stores reusable automation scripts inside Compare Studio.
type SavedScript struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Content   string    `json:"content"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// DefaultSessionStoreData returns an initialized empty store with sample script presets.
func DefaultSessionStoreData() SessionStoreData {
	return SessionStoreData{
		Version: 1,
		SavedScripts: []SavedScript{
			{
				ID:   "preset_folder_html_report",
				Name: "Folder Diff HTML Report",
				Content: strings.Join([]string{
					"# Beyond Compare-compatible automation script",
					"# Pass %1 = left folder, %2 = right folder, %3 = output report .html",
					"criteria timestamp:2sec size binary",
					`filter "-.git\;-node_modules\;-*.tmp"`,
					`load "%1" "%2"`,
					"expand all",
					`folder-report layout:side-by-side options:display-mismatches output-to:"%3" output-options:html-color`,
				}, "\n"),
				UpdatedAt: time.Now(),
			},
			{
				ID:   "preset_mirror_sync",
				Name: "Mirror Left to Right Sync",
				Content: strings.Join([]string{
					"# Mirror %1 -> %2 cleanly",
					"option confirm:yes-to-all",
					"criteria timestamp:2sec size",
					`load "%1" "%2"`,
					"sync mirror:left->right",
				}, "\n"),
				UpdatedAt: time.Now(),
			},
		},
	}
}

// LoadSessionStore loads compare_sessions.json or returns defaults when absent.
func LoadSessionStore(filePath string) (SessionStoreData, error) {
	if strings.TrimSpace(filePath) == "" {
		return DefaultSessionStoreData(), nil
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultSessionStoreData(), nil
		}
		return DefaultSessionStoreData(), err
	}
	var data *SessionStoreData
	if err := json.Unmarshal(raw, &data); err != nil {
		return DefaultSessionStoreData(), err
	}
	if data == nil || data.Version < 0 || data.Version > 1 {
		return DefaultSessionStoreData(), errors.New("invalid or unsupported compare session data")
	}
	if data.Version == 0 {
		data.Version = 1
	}
	if len(data.SavedScripts) == 0 {
		data.SavedScripts = DefaultSessionStoreData().SavedScripts
	}
	return *data, nil
}

// SaveSessionStore atomically writes compare_sessions.json.
func SaveSessionStore(filePath string, data SessionStoreData) error {
	if strings.TrimSpace(filePath) == "" {
		return nil
	}
	if _, err := LoadSessionStore(filePath); err != nil {
		return err
	}
	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if data.Version == 0 {
		data.Version = 1
	}
	data.Saved = append([]SavedSession(nil), data.Saved...)
	data.Recent = append([]SavedSession(nil), data.Recent...)
	for i := range data.Saved {
		data.Saved[i] = data.Saved[i].SafeCopy()
	}
	for i := range data.Recent {
		data.Recent[i] = data.Recent[i].SafeCopy()
	}
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".adcmpsess_*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, filePath); err != nil {
		return err
	}
	ok = true
	return nil
}

// ImportBCSessionsXML imports saved folder/text/table/hex/picture/sync sessions directly from Beyond Compare's BCSessions.xml.
func ImportBCSessionsXML(xmlPath string) ([]SavedSession, error) {
	raw, err := os.ReadFile(xmlPath)
	if err != nil {
		return nil, err
	}
	type bcVal struct {
		Value string `xml:"Value,attr"`
	}
	type bcAnyNode struct {
		XMLName xml.Name
		Value   string `xml:"Value,attr"`
		Specs   *struct {
			Left   bcVal `xml:"Left"`
			Right  bcVal `xml:"Right"`
			Center bcVal `xml:"Center"`
			Output bcVal `xml:"Output"`
		} `xml:"Specs"`
		Filters *struct {
			NameFilter bcVal `xml:"NameFilter"`
		} `xml:"Filters"`
		Children []bcAnyNode `xml:",any"`
	}
	var root bcAnyNode
	if err := xml.Unmarshal(raw, &root); err != nil {
		return nil, err
	}

	var out []SavedSession
	now := time.Now()
	var walk func(nodes []bcAnyNode, folder string)
	walk = func(nodes []bcAnyNode, folder string) {
		for _, n := range nodes {
			tag := n.XMLName.Local
			if tag == "TSessionFolder" || tag == "Items" {
				nextFolder := folder
				if tag == "TSessionFolder" && strings.TrimSpace(n.Value) != "" {
					if nextFolder == "" {
						nextFolder = strings.TrimSpace(n.Value)
					} else {
						nextFolder = nextFolder + "/" + strings.TrimSpace(n.Value)
					}
				}
				walk(n.Children, nextFolder)
				continue
			}
			kind := bcTagToSessionKind(tag)
			if kind == "" {
				walk(n.Children, folder)
				continue
			}
			sess := SavedSession{
				ID:           "bc_" + sanitizeID(firstNonEmptyStr(n.Value, tag)) + "_" + itoaSimple(len(out)+1),
				Name:         firstNonEmptyStr(n.Value, string(kind)),
				Folder:       folder,
				Kind:         kind,
				FolderRules:  DefaultFolderCriteria(),
				Sync:         DefaultSyncConfig(SyncUpdateRight),
				TextRules:    DefaultTextRuleConfig(),
				TableRules:   DefaultTableRuleConfig(),
				HexRules:     DefaultHexRuleConfig(),
				PictureRules: DefaultPictureRuleConfig(),
				CreatedAt:    now,
				LastOpenedAt: now,
			}
			if n.Specs != nil {
				sess.Left = strings.TrimSpace(n.Specs.Left.Value)
				sess.Right = strings.TrimSpace(n.Specs.Right.Value)
				sess.Base = strings.TrimSpace(n.Specs.Center.Value)
				sess.Output = strings.TrimSpace(n.Specs.Output.Value)
			}
			if n.Filters != nil {
				sess.Filter.NameFilter = strings.TrimSpace(n.Filters.NameFilter.Value)
			}
			if sess.Left != "" || sess.Right != "" {
				out = append(out, sess.SafeCopy())
			}
		}
	}
	walk(root.Children, "")
	return out, nil
}

func bcTagToSessionKind(tag string) SessionKind {
	switch tag {
	case "TDirCompareSession":
		return SessionFolder
	case "TDirMergeSession":
		return SessionFolderMerge
	case "TDirSyncSession":
		return SessionFolderSync
	case "TTextCompareSession":
		return SessionText
	case "TTextMergeSession":
		return SessionTextMerge
	case "TDataCompareSession":
		return SessionTable
	case "THexCompareSession":
		return SessionHex
	case "TPixCompareSession":
		return SessionPicture
	case "TMp3CompareSession":
		return SessionMP3
	case "TVersionCompareSession":
		return SessionVersion
	case "TRegCompareSession":
		return SessionRegistry
	default:
		return ""
	}
}

func sanitizeID(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	res := strings.Trim(b.String(), "_")
	if res == "" {
		return "session"
	}
	if len(res) > 32 {
		return res[:32]
	}
	return res
}
