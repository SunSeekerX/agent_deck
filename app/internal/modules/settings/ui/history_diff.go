package ui

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"github.com/egoist/mygo/ui/editor"
)

const (
	historyFullDiffMaxBytes = 4 << 20 // 4 MiB 单文件完整 Diff 安全上限
	historyFullDiffMaxCache = 16
)

type historyDiffFileChoice struct {
	TargetPath        string
	SnapshotPath      string
	Label             string
	ExistedBefore     bool
	AfterSnapshotPath string
	AfterState        string // "" | "snapshot" | "absent" | "missing"
}

type historyFullDiffEntry struct {
	RecordID     string
	TargetPath   string
	Ready        bool
	Loading      bool
	Available    bool
	Identical    bool
	CompareKind  string // "next_snapshot" | "current_file" | "deleted_file"
	ErrKey       string
	ErrRaw       string
	Masked       bool
	Viewer       *editor.DiffState
	OldText      string
	NewText      string
	AddedLines   int
	RemovedLines int
	Copying      bool
	CopyText     string
}

func (m *Controller) resetHistoryDiffCache() {
	m.historyDiffGen++
	m.historyFullDiffCache = map[string]*historyFullDiffEntry{}
	m.historyFullDiffBusy = map[string]bool{}
}

func normalizeHistoryDiffPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	return strings.ToLower(filepath.Clean(trimmed))
}

func historyDiffChoicesForRecord(rec appcfg.ChangeRecord) []historyDiffFileChoice {
	if len(rec.Files) > 0 {
		out := make([]historyDiffFileChoice, 0, len(rec.Files))
		for _, f := range rec.Files {
			if strings.TrimSpace(f.TargetPath) == "" {
				continue
			}
			if k := strings.TrimSpace(f.Kind); k != "" && k != "file" {
				continue
			}
			out = append(out, historyDiffFileChoice{
				TargetPath:        f.TargetPath,
				SnapshotPath:      f.SnapshotPath,
				Label:             filepath.Base(f.TargetPath),
				ExistedBefore:     f.ExistedBefore,
				AfterSnapshotPath: f.AfterSnapshotPath,
				AfterState:        f.AfterState,
			})
		}
		if len(out) > 0 {
			return out
		}
	}
	if strings.TrimSpace(rec.SnapshotPath) != "" && strings.TrimSpace(rec.TargetPath) != "" {
		return []historyDiffFileChoice{
			{
				TargetPath:    rec.TargetPath,
				SnapshotPath:  rec.SnapshotPath,
				Label:         filepath.Base(rec.TargetPath),
				ExistedBefore: true,
			},
		}
	}
	return nil
}

func (m *Controller) selectedHistoryDiffChoice(rec appcfg.ChangeRecord) (historyDiffFileChoice, []historyDiffFileChoice, bool) {
	choices := historyDiffChoicesForRecord(rec)
	if len(choices) == 0 {
		return historyDiffFileChoice{}, nil, false
	}
	if chosen := m.historyFullDiffFile[rec.ID]; chosen != "" {
		for _, c := range choices {
			if c.TargetPath == chosen {
				return c, choices, true
			}
		}
	}
	return choices[0], choices, true
}

func historyDiffCacheKey(recID, targetPath string) string {
	return recID + "\x00" + normalizeHistoryDiffPath(targetPath)
}

// nextHistoryDiffVersion 只读取紧邻下一次变更的前状态，缺失快照也不能跳到更晚版本。
func nextHistoryDiffVersion(logs []appcfg.ChangeRecord, rec appcfg.ChangeRecord, targetPath string) (historyDiffFileChoice, bool) {
	want := normalizeHistoryDiffPath(targetPath)
	if want == "" {
		return historyDiffFileChoice{}, false
	}
	recIdx := -1
	for i := range logs {
		if logs[i].ID == rec.ID {
			recIdx = i
			break
		}
	}
	match := func(other appcfg.ChangeRecord) (historyDiffFileChoice, bool) {
		if other.ID == rec.ID {
			return historyDiffFileChoice{}, false
		}
		for _, f := range other.Files {
			if normalizeHistoryDiffPath(f.TargetPath) != want {
				continue
			}
			if kind := strings.TrimSpace(f.Kind); kind != "" && kind != "file" {
				return historyDiffFileChoice{TargetPath: f.TargetPath, ExistedBefore: true}, true
			}
			return historyDiffFileChoice{TargetPath: f.TargetPath, SnapshotPath: f.SnapshotPath, ExistedBefore: f.ExistedBefore}, true
		}
		if normalizeHistoryDiffPath(other.TargetPath) == want {
			return historyDiffFileChoice{TargetPath: other.TargetPath, SnapshotPath: other.SnapshotPath, ExistedBefore: true}, true
		}
		return historyDiffFileChoice{}, false
	}
	if recIdx >= 0 {
		for i := recIdx - 1; i >= 0; i-- {
			if version, found := match(logs[i]); found {
				return version, true
			}
		}
	} else {
		for i := len(logs) - 1; i >= 0; i-- {
			if logs[i].Timestamp.After(rec.Timestamp) {
				if version, found := match(logs[i]); found {
					return version, true
				}
			}
		}
	}
	return historyDiffFileChoice{}, false
}

func isLikelyBinaryText(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	if !utf8.Valid(sample) {
		// 允许尾部刚好在多字节 UTF-8 字符中间被 8KB 截断
		validUpTo := len(sample)
		for validUpTo > 0 && validUpTo > len(sample)-4 && !utf8.Valid(sample[:validUpTo]) {
			validUpTo--
		}
		if validUpTo == 0 || !utf8.Valid(sample[:validUpTo]) {
			return true
		}
	}
	return false
}

func readBoundedTextFile(path string) (string, bool, string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", false, "", err
	}
	if fi.IsDir() {
		return "", false, "t_history_diff_binary_unsupported", nil
	}
	if fi.Size() > historyFullDiffMaxBytes {
		return "", false, "t_history_diff_too_large", nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false, "", err
	}
	if isLikelyBinaryText(raw) {
		return "", false, "t_history_diff_binary_unsupported", nil
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	return text, true, "", nil
}

// ensureHistoryFullDiff 异步从历史快照与变更后版本构建完整无省略的原生 DiffState（UI 线程零磁盘 I/O）。
func (m *Controller) ensureHistoryFullDiff(rec appcfg.ChangeRecord) *historyFullDiffEntry {
	if rec.ID == "" || m.isDemo() {
		return nil
	}
	choice, _, ok := m.selectedHistoryDiffChoice(rec)
	if !ok {
		return nil
	}
	if m.historyFullDiffCache == nil {
		m.historyFullDiffCache = map[string]*historyFullDiffEntry{}
	}
	if m.historyFullDiffBusy == nil {
		m.historyFullDiffBusy = map[string]bool{}
	}
	masked := m.privacyMask()
	cacheKey := historyDiffCacheKey(rec.ID, choice.TargetPath)
	if entry, exists := m.historyFullDiffCache[cacheKey]; exists && entry.Masked == masked {
		return entry
	}
	if m.historyFullDiffBusy[cacheKey] {
		return &historyFullDiffEntry{
			RecordID:   rec.ID,
			TargetPath: choice.TargetPath,
			Loading:    true,
		}
	}

	m.historyFullDiffBusy[cacheKey] = true
	gen := m.historyDiffGen
	var (
		nextVersion    historyDiffFileChoice
		hasNextVersion bool
	)
	switch strings.TrimSpace(choice.AfterState) {
	case appcfg.ChangeAfterStateSnapshot:
		hasNextVersion = true
		nextVersion = historyDiffFileChoice{
			TargetPath:    choice.TargetPath,
			SnapshotPath:  choice.AfterSnapshotPath,
			ExistedBefore: true,
		}
	case appcfg.ChangeAfterStateAbsent:
		hasNextVersion = true
		nextVersion = historyDiffFileChoice{
			TargetPath:    choice.TargetPath,
			ExistedBefore: false,
		}
	case appcfg.ChangeAfterStateMissing:
		hasNextVersion = true
		nextVersion = historyDiffFileChoice{
			TargetPath:    choice.TargetPath,
			ExistedBefore: true,
		}
	default:
		nextVersion, hasNextVersion = nextHistoryDiffVersion(m.changeLogs, rec, choice.TargetPath)
	}
	layout := m.historyDiffLayout
	wrap := m.historyDiffWrap
	recID := rec.ID

	go func() {
		entry := &historyFullDiffEntry{
			RecordID:   recID,
			TargetPath: choice.TargetPath,
			Ready:      true,
			Masked:     masked,
		}

		oldText, oldOK, oldErrKey := "", !choice.ExistedBefore, ""
		var oldErr error
		if choice.ExistedBefore {
			oldText, oldOK, oldErrKey, oldErr = readBoundedTextFile(choice.SnapshotPath)
		}
		if oldErrKey != "" {
			entry.ErrKey = oldErrKey
		} else if oldErr != nil {
			entry.ErrRaw = oldErr.Error()
		} else if oldOK {
			var (
				newText     string
				newOK       bool
				newErrKey   string
				newErr      error
				compareKind string
			)
			if hasNextVersion {
				compareKind = "next_snapshot"
				switch {
				case !nextVersion.ExistedBefore:
					newOK = true
				case strings.TrimSpace(nextVersion.SnapshotPath) == "":
					newErrKey = "t_history_diff_version_missing"
				default:
					newText, newOK, newErrKey, newErr = readBoundedTextFile(nextVersion.SnapshotPath)
					if os.IsNotExist(newErr) {
						newErrKey, newErr = "t_history_diff_version_missing", nil
					}
				}
			} else {
				if _, err := os.Stat(choice.TargetPath); err != nil {
					if os.IsNotExist(err) {
						newText = ""
						newOK = true
						compareKind = "deleted_file"
					} else {
						newErr = err
					}
				} else {
					newText, newOK, newErrKey, newErr = readBoundedTextFile(choice.TargetPath)
					compareKind = "current_file"
				}
			}
			entry.CompareKind = compareKind
			if newErrKey != "" {
				entry.ErrKey = newErrKey
			} else if newErr != nil {
				entry.ErrRaw = newErr.Error()
			} else if newOK {
				entry.Available = true
				entry.OldText = oldText
				entry.NewText = newText
				entry.Identical = oldText == newText
				viewOld, viewNew := oldText, newText
				if masked {
					viewOld, viewNew, _ = privacy.RedactDiffPair(oldText, newText)
				}
				oldBuf := editor.NewBuffer(viewOld)
				newBuf := editor.NewBuffer(viewNew)
				if lang := editor.LanguageForText(filepath.Base(choice.TargetPath), firstNonEmpty(newText, oldText)); lang != nil {
					oldBuf.SetLanguage(lang)
					newBuf.SetLanguage(lang)
				}
				ds := &editor.DiffState{
					Old:            oldBuf,
					New:            newBuf,
					Layout:         layout,
					Editable:       false,
					Wrap:           wrap,
					KeepScrollbars: true,
				}
				entry.Viewer = ds
				if !entry.Identical {
					_, add, del := appcfg.BuildCompactDiff(oldText, newText, 1)
					entry.AddedLines = add
					entry.RemovedLines = del
				}
			}
		}

		m.updateUI(func() {
			if m.historyDiffGen != gen {
				return
			}
			delete(m.historyFullDiffBusy, cacheKey)
			if len(m.historyFullDiffCache) >= historyFullDiffMaxCache {
				for k := range m.historyFullDiffCache {
					if k != cacheKey {
						delete(m.historyFullDiffCache, k)
						if len(m.historyFullDiffCache) < historyFullDiffMaxCache {
							break
						}
					}
				}
			}
			m.historyFullDiffCache[cacheKey] = entry
		})
	}()

	return &historyFullDiffEntry{
		RecordID:   rec.ID,
		TargetPath: choice.TargetPath,
		Loading:    true,
	}
}

func (m *Controller) effectiveHistoryDiffMode(rec appcfg.ChangeRecord, full *historyFullDiffEntry) string {
	if m.privacyMask() {
		// 摘要可能丢失密钥字段名、数组边界或多行字符串定界符。
		if full != nil && (full.Loading || (full.Ready && full.Available && full.Masked && full.CompareKind == "next_snapshot")) {
			return "full"
		}
		return "counts"
	}
	hasPreview := strings.TrimSpace(rec.DiffPreview) != ""
	if override := m.historyDiffModeOverride[rec.ID]; override != "" {
		if override == "full" && full != nil {
			return "full"
		}
		if override == "preview" && hasPreview {
			return "preview"
		}
	}
	if full != nil {
		if full.Loading && !hasPreview {
			return "full"
		}
		if full.Ready && full.Available && !full.Identical {
			return "full"
		}
		if !hasPreview && full.Ready && full.Available {
			return "full"
		}
	}
	return "preview"
}

func rebuildHistoryDiffViewer(full *historyFullDiffEntry, layout editor.DiffLayout, wrap bool) {
	if full == nil || full.Viewer == nil {
		return
	}
	full.Viewer = &editor.DiffState{
		Old:            full.Viewer.Old,
		New:            full.Viewer.New,
		Layout:         layout,
		Editable:       false,
		Wrap:           wrap,
		KeepScrollbars: true,
	}
}

func buildFullCopyDiffText(rec appcfg.ChangeRecord, full *historyFullDiffEntry, mode string) string {
	if mode == "full" && full != nil && full.Available {
		text, _, _ := appcfg.BuildFullDiff(full.OldText, full.NewText)
		if strings.TrimSpace(text) != "" {
			return text
		}
	}
	return rec.DiffPreview
}

func (m *Controller) copyHistoryDiff(rec appcfg.ChangeRecord, full *historyFullDiffEntry, mode string) {
	if mode != "full" || full == nil || !full.Available {
		m.copyToClipboard(i18n.T("t_history_diff_copy_label"), rec.DiffPreview)
		return
	}
	if full.Copying {
		return
	}
	if full.CopyText != "" {
		m.copyToClipboard(i18n.T("t_history_diff_copy_label"), full.CopyText)
		return
	}
	full.Copying = true
	m.historyRev.Bump()
	go func() {
		text := buildFullCopyDiffText(rec, full, mode)
		m.updateUI(func() {
			full.Copying = false
			full.CopyText = text
			m.copyToClipboard(i18n.T("t_history_diff_copy_label"), text)
		})
	}()
}
