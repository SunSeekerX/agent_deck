package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const maxBatchDroppedFiles = 24

type droppedFileSpec struct {
	Path string
	Line int
	Col  int
}

func isExplicitImportWorkspaceFile(clean string) bool {
	low := strings.ToLower(strings.TrimSpace(clean))
	for _, ext := range []string{
		".code-workspace",
		".sublime-project",
		".sublime-workspace",
		".sln",
		".slnx",
	} {
		if strings.HasSuffix(low, ext) {
			return true
		}
	}
	return false
}

// classifyEditorDroppedPaths splits OS-dropped paths or multi-file CLI arguments for editor/window targets:
// supports per-item `path:line[:col]` specs (when raw path doesn't exist verbatim on disk),
// while regular source/config files (including package.json, Cargo.toml, go.work, etc.)
// always open directly in the editor instead of being hijacked into workspace import.
func classifyEditorDroppedPaths(paths []string) (dirs, deckWSFiles, importWSFiles []string, regularFiles []droppedFileSpec) {
	seen := make(map[string]bool, len(paths))
	for _, raw := range paths {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if codews.IsRemoteSSHURI(trimmed) {
			clean := cleanWorkspacePath(trimmed)
			key := codews.PathKey(clean)
			if seen[key] {
				continue
			}
			seen[key] = true
			regularFiles = append(regularFiles, droppedFileSpec{Path: clean})
			continue
		}
		clean := filepath.Clean(trimmed)
		if clean == "" || clean == "." {
			continue
		}
		line, col := 0, 0
		info, err := os.Stat(clean)
		if err != nil {
			// 兼容多文件 CLI 参数中的 `file.go:42:5` / `file.go:42` 行列号规格。
			if fp, ln, cl := host.ParseFileLocationSpec(trimmed); fp != "" && (ln > 0 || cl > 0) {
				cand := filepath.Clean(fp)
				if st, serr := os.Stat(cand); serr == nil {
					clean, line, col, info, err = cand, ln, cl, st, nil
				}
			}
		}
		if err != nil {
			continue
		}
		key := codews.PathKey(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		if info.IsDir() {
			if strings.EqualFold(filepath.Base(clean), ".idea") {
				if st, serr := os.Stat(filepath.Join(clean, "modules.xml")); serr == nil && !st.IsDir() {
					importWSFiles = append(importWSFiles, filepath.Join(clean, "modules.xml"))
					continue
				}
			}
			dirs = append(dirs, clean)
			continue
		}
		switch {
		case codews.IsAgentDeckWorkspaceFile(clean):
			deckWSFiles = append(deckWSFiles, clean)
		case isExplicitImportWorkspaceFile(clean):
			importWSFiles = append(importWSFiles, clean)
		default:
			regularFiles = append(regularFiles, droppedFileSpec{Path: clean, Line: line, Col: col})
		}
	}
	return dirs, deckWSFiles, importWSFiles, regularFiles
}

// HandleDroppedPaths handles window-level fallback file drops and multi-path CLI open requests.
func (m *Module) HandleDroppedPaths(paths []string) {
	m.HandleEditorDroppedPaths(paths, false)
}

// HandleEditorDroppedPaths opens dropped OS files directly in the editor (or secondary split pane),
// switches .deck_ws.json workspaces, imports explicit workspace files, and adds dropped folders.
func (m *Module) HandleEditorDroppedPaths(paths []string, openInSplit bool) {
	if len(paths) == 0 {
		return
	}
	copied := append([]string(nil), paths...)
	epoch := m.codeWS.WorkspaceEpoch

	apply := func(dirs, deckWSFiles, importWSFiles []string, regularFiles []droppedFileSpec) {
		hasWSMutation := len(dirs)+len(deckWSFiles)+len(importWSFiles) > 0
		// 若分类期间工作区已发生切换，遵循 DEC.md 明确提示重试且不误将文件打开到新工作区。
		if m.codeWS.WorkspaceEpoch != epoch {
			m.toast(i18n.T("t_codews_toast_ws_import_failed"), i18n.FormatError(workspaceOperationBusyError()), "warning")
			return
		}
		if hasWSMutation && !m.allowWorkspaceChange() {
			m.toast(i18n.T("t_codews_toast_ws_import_failed"), i18n.FormatError(workspaceOperationBusyError()), "warning")
			if len(regularFiles) > 0 && len(deckWSFiles) == 0 {
				m.openDroppedRegularFiles(regularFiles, openInSplit)
			}
			return
		}
		if len(deckWSFiles) > 0 {
			pendingDirs := append([]string(nil), dirs...)
			pendingImports := append([]string(nil), importWSFiles...)
			pendingFiles := append([]droppedFileSpec(nil), regularFiles...)
			m.SwitchWorkspaceFileAsyncWithCallback(deckWSFiles[0], func(swErr error) {
				if swErr != nil {
					return
				}
				if len(pendingDirs) > 0 {
					m.AddWorkspaceFoldersBatch(pendingDirs)
				}
				if len(pendingImports) > 0 {
					m.OpenWorkspaceImportModal(pendingImports...)
				}
				if len(pendingFiles) > 0 {
					m.openDroppedRegularFiles(pendingFiles, openInSplit)
				}
			})
			return
		}
		if len(dirs) > 0 {
			m.AddWorkspaceFoldersBatch(dirs)
		}
		if len(importWSFiles) > 0 {
			m.OpenWorkspaceImportModal(importWSFiles...)
		}
		if len(regularFiles) > 0 {
			m.openDroppedRegularFiles(regularFiles, openInSplit)
		}
	}

	if m.isDemo() {
		var reg []droppedFileSpec
		for _, raw := range copied {
			clean := filepath.Clean(strings.TrimSpace(raw))
			if clean != "" && clean != "." {
				reg = append(reg, droppedFileSpec{Path: clean})
			}
		}
		apply(nil, nil, nil, reg)
		return
	}

	if m.shouldRunWorkspaceIOAsync() {
		go func() {
			dirs, deckWSFiles, importWSFiles, regularFiles := classifyEditorDroppedPaths(copied)
			m.updateUI(func() {
				apply(dirs, deckWSFiles, importWSFiles, regularFiles)
			})
		}()
		return
	}
	dirs, deckWSFiles, importWSFiles, regularFiles := classifyEditorDroppedPaths(copied)
	apply(dirs, deckWSFiles, importWSFiles, regularFiles)
}

func (m *Module) openDroppedRegularFiles(regularFiles []droppedFileSpec, openInSplit bool) {
	if len(regularFiles) == 0 {
		return
	}
	toOpen := regularFiles
	skipped := 0
	if len(toOpen) > maxBatchDroppedFiles {
		skipped = len(toOpen) - maxBatchDroppedFiles
		toOpen = toOpen[:maxBatchDroppedFiles]
	}
	applySpecJump := func(spec droppedFileSpec, isSec bool) {
		if spec.Line <= 0 && spec.Col <= 0 {
			return
		}
		line := max(1, spec.Line)
		col := max(1, spec.Col)
		if tab := m.findWorkspaceCodeTab(spec.Path); tab != nil {
			if tab.EditBuf != nil && tab.State != nil {
				jumpCodeTabPaneToLineCol(tab, isSec, line, col)
			} else {
				tab.PendingJumpLine = line
				tab.PendingJumpCol = col
			}
		}
	}
	if openInSplit {
		m.OpenFileInSecondarySplit(toOpen[0].Path)
		m.PromotePreviewCodeTab(toOpen[0].Path)
		applySpecJump(toOpen[0], true)
		for _, spec := range toOpen[1:] {
			m.openWorkspaceFileInternal(spec.Path, false)
			m.PromotePreviewCodeTab(spec.Path)
			applySpecJump(spec, false)
		}
	} else {
		for i, spec := range toOpen {
			m.openWorkspaceFileInternal(spec.Path, i == len(toOpen)-1)
			m.PromotePreviewCodeTab(spec.Path)
			applySpecJump(spec, false)
		}
	}
	m.ensureCodeEditorVisible()
	m.saveCodeWorkspaceAsync()
	m.bumpEditorTabChange()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.file.drop_open", "workspace", map[string]string{
		"split": fmt.Sprintf("%t", openInSplit),
	})
	if skipped > 0 {
		m.toast(
			i18n.T("t_codews_drop_limit_title"),
			i18n.Tf("t_codews_drop_limit_desc", i18n.Args{"opened": maxBatchDroppedFiles, "skipped": skipped}),
			"info",
		)
	}
}

// HandleCompareModalDroppedPaths allows dropping 1 or 2 files directly onto the Compare Diff modal.
func (m *Module) HandleCompareModalDroppedPaths(paths []string) {
	if len(paths) == 0 {
		return
	}
	copied := append([]string(nil), paths...)
	collectFiles := func(list []string) []string {
		var files []string
		seen := make(map[string]bool, len(list))
		for _, raw := range list {
			clean := filepath.Clean(strings.TrimSpace(raw))
			if clean == "" || clean == "." {
				continue
			}
			k := codews.PathKey(clean)
			if seen[k] {
				continue
			}
			seen[k] = true
			if !m.isDemo() {
				info, err := os.Stat(clean)
				if err != nil || info.IsDir() {
					continue
				}
			}
			files = append(files, clean)
		}
		return files
	}
	apply := func(files []string) {
		if len(files) == 0 {
			return
		}
		if len(files) >= 2 {
			m.CompareFiles(files[0], files[1])
			return
		}
		target := files[0]
		if m.cwsPower != nil && strings.TrimSpace(m.cwsPower.CompareModal.LeftPath) != "" &&
			!equalPath(m.cwsPower.CompareModal.LeftPath, target) {
			m.CompareFiles(m.cwsPower.CompareModal.LeftPath, target)
			return
		}
		if active := m.activeCodeTab(); active != nil && !active.Untitled &&
			strings.TrimSpace(active.Path) != "" && !equalPath(active.Path, target) {
			m.CompareFiles(active.Path, target)
			return
		}
		m.CompareFileWithClipboard(target)
	}
	if m.shouldRunWorkspaceIOAsync() && !m.isDemo() {
		go func() {
			files := collectFiles(copied)
			m.updateUI(func() { apply(files) })
		}()
		return
	}
	apply(collectFiles(copied))
}

func isPointInEditorSplitDropZone(bounds ui.Rect, at ui.Point) bool {
	return bounds.W >= 240 && at.X >= bounds.X+bounds.W*0.72
}

func renderEditorDropOverlay(p uikit.Palette, splitRight bool, allowSplit bool, forceSplitOnly bool) {
	ui.Row().Key("cws-editor-drop-overlay").PassThrough(true).Style(
		style.Position(style.Absolute),
		style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
		style.ZIndex(20), style.Padding(10), style.Gap(8),
		style.Background(p.Backdrop.Alpha(0.32)),
	).Children(func() {
		if forceSplitOnly || !allowSplit {
			lblKey := "t_codews_drop_open_hint"
			if forceSplitOnly {
				lblKey = "t_codews_drop_split_hint"
			}
			ui.Column().PassThrough(true).Style(
				style.Grow(1), style.Height(style.Fill), style.Radius(10),
				style.Align(style.Center), style.Justify(style.Center), style.Gap(8),
				style.Background(p.AccentSoft.Alpha(0.92)),
				style.BorderWidth(2), style.BorderColor(p.Accent),
			).Children(func() {
				ui.Icon(uikit.IconUpload).Style(uikit.SizeAttr(22, 22), style.TextColor(p.Accent))
				ui.Text(i18n.T(lblKey)).Style(
					style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))),
					style.TextColor(p.Accent), style.SingleLine(true),
				)
			})
			return
		}
		leftBg := p.SurfaceSub.Alpha(0.75)
		leftBorder := p.BorderStrong
		leftFg := p.TextSecondary
		rightBg := p.SurfaceSub.Alpha(0.75)
		rightBorder := p.BorderStrong
		rightFg := p.TextSecondary
		if splitRight {
			rightBg = p.AccentSoft.Alpha(0.92)
			rightBorder = p.Accent
			rightFg = p.Accent
		} else {
			leftBg = p.AccentSoft.Alpha(0.92)
			leftBorder = p.Accent
			leftFg = p.Accent
		}
		ui.Column().PassThrough(true).Style(
			style.Grow(72), style.Height(style.Fill), style.Radius(10),
			style.Align(style.Center), style.Justify(style.Center), style.Gap(6),
			style.Background(leftBg), style.BorderWidth(2), style.BorderColor(leftBorder),
		).Children(func() {
			ui.Icon(uikit.IconUpload).Style(uikit.SizeAttr(20, 20), style.TextColor(leftFg))
			ui.Text(i18n.T("t_codews_drop_open_hint")).Style(
				style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))),
				style.TextColor(leftFg), style.SingleLine(true),
			)
		})
		ui.Column().PassThrough(true).Style(
			style.Grow(28), style.Height(style.Fill), style.Radius(10),
			style.Align(style.Center), style.Justify(style.Center), style.Gap(6),
			style.Background(rightBg), style.BorderWidth(2), style.BorderColor(rightBorder),
		).Children(func() {
			ui.Icon(uikit.IconSplitH).Style(uikit.SizeAttr(20, 20), style.TextColor(rightFg))
			ui.Text(i18n.T("t_codews_drop_split_hint")).Style(
				style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))),
				style.TextColor(rightFg), style.SingleLine(true),
			)
		})
	})
}
