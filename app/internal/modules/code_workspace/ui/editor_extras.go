package ui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	gitops "agent_deck/internal/drivers/git"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const maxPreviewImageBytes = 20 << 20 // 20 MiB

var rasterImageExts = map[string]bool{
	".png":  true,
	".jpg":  true,
	".jpeg": true,
	".webp": true,
	".gif":  true,
	".bmp":  true,
	".ico":  true,
}

func isRasterImagePath(p string) bool {
	return rasterImageExts[strings.ToLower(filepath.Ext(p))]
}

func isSVGPath(p string) bool {
	return strings.EqualFold(filepath.Ext(p), ".svg")
}

func (t *codeEditorTab) isRasterImageFile() bool {
	return t != nil && isRasterImagePath(t.Path)
}

func (t *codeEditorTab) isSVGFile() bool {
	return t != nil && isSVGPath(t.Path)
}

// isImageFile reports whether this tab should currently render the visual image/SVG preview.
func (t *codeEditorTab) isImageFile() bool {
	if t == nil {
		return false
	}
	if t.isRasterImageFile() {
		return true
	}
	return t.isSVGFile() && !t.SVGSourceMode
}

// =============================================================================
// 1. Native GPU Image & SVG Preview
// =============================================================================

func loadRasterImageTab(tab *codeEditorTab, filePath string) {
	info, err := os.Stat(filePath)
	if err != nil {
		tab.Loading = false
		tab.LoadErr = err.Error()
		return
	}
	tab.Size = info.Size()
	tab.ModTime = info.ModTime()
	if info.Size() > maxPreviewImageBytes {
		tab.Loading = false
		tab.TooLarge = true
		return
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		tab.Loading = false
		tab.LoadErr = err.Error()
		return
	}
	tab.Loading = false
	tab.LoadErr = ""
	tab.IsBinary = false
	tab.TooLarge = false
	tab.ImageBytes = raw
	if tab.ImageZoom <= 0 {
		tab.ImageZoom = 1.0
	}
	if cfg, _, cerr := image.DecodeConfig(bytes.NewReader(raw)); cerr == nil {
		tab.ImageWidth = cfg.Width
		tab.ImageHeight = cfg.Height
	}
	if decoded, derr := ui.DecodeImage(raw); derr == nil {
		tab.ImageSource = decoded
	}
}

func (m *Module) ensureTabImageDecoded(tab *codeEditorTab) (img ui.ImageSource, svg *ui.SVG, errMsg string) {
	if tab == nil {
		return nil, nil, ""
	}
	if tab.isSVGFile() {
		var raw []byte
		if tab.EditBuf != nil {
			ver := tab.EditBuf.Version()
			if tab.cachedSVGValid && tab.cachedSVGVer == ver {
				return nil, tab.cachedSVG, tab.cachedSVGErr
			}
			raw = []byte(tab.EditBuf.String())
			parsed, err := ui.ParseSVG(raw)
			tab.cachedSVGValid = true
			tab.cachedSVGVer = ver
			if err != nil {
				tab.cachedSVG = nil
				tab.cachedSVGErr = err.Error()
				return nil, nil, err.Error()
			}
			tab.cachedSVG = parsed
			tab.cachedSVGErr = ""
			return nil, parsed, ""
		}
		return nil, nil, ""
	}
	if tab.ImageSource != nil {
		return tab.ImageSource, nil, ""
	}
	if len(tab.ImageBytes) == 0 {
		return nil, nil, ""
	}
	decoded, err := ui.DecodeImage(tab.ImageBytes)
	if err != nil {
		return nil, nil, err.Error()
	}
	tab.ImageSource = decoded
	return decoded, nil, ""
}

func (m *Module) renderImageFilePreview(p uikit.Palette, tab *codeEditorTab) {
	if tab == nil {
		return
	}
	if tab.ImageZoom <= 0 {
		tab.ImageZoom = 1.0
	}
	imgSrc, svgSrc, decErr := m.ensureTabImageDecoded(tab)

	ui.Column().Key("cws-img-prev-"+tab.Path).Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Background(p.Canvas)).Children(func() {
		// Compact zoom & info toolbar
		ui.Row().Unselectable().Style(style.Height(32), style.NoShrink(true), style.Padding(0, 12), style.Gap(6), style.Align(style.Center), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			if tab.ImageWidth > 0 && tab.ImageHeight > 0 {
				uikit.RenderBadge(p, p.Card, p.TextSecondary, fmt.Sprintf("%d × %d px", tab.ImageWidth, tab.ImageHeight))
			}
			uikit.RenderBadge(p, p.Card, p.TextMuted, uikit.FormatBytes(tab.Size))
			ui.Spacer()
			uikit.RenderPillButton(p, "cws-img-zout", nil, "-", false, func() {
				tab.ImageZoom = max(float32(0.15), tab.ImageZoom-0.25)
				m.editorRev.Bump()
			})
			uikit.RenderPillButton(p, "cws-img-z100", nil, fmt.Sprintf("%d%%", int(tab.ImageZoom*100+0.5)), false, func() {
				tab.ImageZoom = 1.0
				m.editorRev.Bump()
			})
			uikit.RenderPillButton(p, "cws-img-zin", nil, "+", false, func() {
				tab.ImageZoom = min(float32(6.0), tab.ImageZoom+0.25)
				m.editorRev.Bump()
			})
			if tab.isSVGFile() {
				uikit.RenderToggleChip(p, "cws-svg-src", i18n.T("t_codews_btn_md_source"), tab.SVGSourceMode, func() {
					tab.SVGSourceMode = !tab.SVGSourceMode
					m.editorRev.Bump()
				})
			}
		})

		if decErr != "" {
			ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Padding(24), style.Gap(8)).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(22, 22), style.TextColor(p.Warning))
				ui.Text(decErr).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary))
			})
			return
		}

		ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MinHeight(360), style.Padding(24), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				frame := ui.Box().Style(
					style.Padding(12), style.Radius(10),
					style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border),
					style.Align(style.Center), style.Justify(style.Center),
				)
				frame.Children(func() {
					baseW := float32(tab.ImageWidth)
					baseH := float32(tab.ImageHeight)
					if baseW <= 0 || baseH <= 0 {
						baseW, baseH = 360, 260
					}
					w := max(float32(24), min(float32(3600), baseW*tab.ImageZoom))
					h := max(float32(24), min(float32(3600), baseH*tab.ImageZoom))
					if svgSrc != nil {
						uikit.Image(svgSrc).Style(style.Width(w), style.Height(h))
					} else if imgSrc != nil {
						uikit.Image(imgSrc).Style(style.Width(w), style.Height(h))
					} else {
						ui.Text(i18n.T("t_codews_file_binary")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
					}
				})
			})
		})
	})
}

// =============================================================================
// 2. Git HEAD Gutter DiffBase Loader (Gutter Bars + Alt+F5 + Ctrl+Alt+Z)
// =============================================================================

func (m *Module) loadTabGitHeadDiffBaseAsync(tab *codeEditorTab) {
	if tab == nil || tab.State == nil || tab.EditBuf == nil || tab.IsBinary || tab.TooLarge || tab.isRasterImageFile() {
		return
	}
	if tab.GitHeadLoading || m.isDemo() {
		return
	}
	var rootPath string
	for _, f := range m.codeWS.Data.Folders {
		if (tab.FolderID != "" && f.ID == tab.FolderID) || isPathWithinRoot(tab.Path, f.Path) {
			rootPath = f.Path
			break
		}
	}
	if rootPath == "" {
		return
	}
	gitRoot := m.effectiveGitRootForPath(rootPath, tab.Path)
	if gitRoot == "" {
		return
	}
	rel, err := filepath.Rel(gitRoot, tab.Path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return
	}
	relSlash := filepath.ToSlash(rel)
	tab.GitHeadLoading = true
	tab.GitHeadGen++
	loadGen := tab.LoadGen
	headGen := tab.GitHeadGen

	applyHead := func(headText string, ok bool) {
		tab.GitHeadLoading = false
		if tab.LoadGen != loadGen || tab.GitHeadGen != headGen || tab.State == nil {
			return
		}
		tab.GitHeadLoaded = true
		if ok {
			headBuf := editor.NewBuffer(headText)
			tab.GitHeadBuf = headBuf
			tab.State.DiffBase = headBuf
			if tab.SecondaryState != nil {
				tab.SecondaryState.DiffBase = headBuf
			}
		} else {
			tab.GitHeadBuf = nil
			tab.State.DiffBase = tab.OrigBuf
			if tab.SecondaryState != nil {
				tab.SecondaryState.DiffBase = tab.OrigBuf
			}
		}
		m.editorRev.Bump()
	}

	if !m.shouldRunWorkspaceIOAsync() {
		// In headless/sync mode, only spawn git when a real .git marker exists at or above gitRoot.
		hasGit := false
		cur := gitRoot
		for i := 0; i < 6 && cur != "" && cur != filepath.Dir(cur); i++ {
			if _, serr := os.Stat(filepath.Join(cur, ".git")); serr == nil {
				hasGit = true
				break
			}
			cur = filepath.Dir(cur)
		}
		if !hasGit {
			tab.GitHeadLoading = false
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		headText, ok := gitops.ReadHeadFile(ctx, gitRoot, relSlash)
		cancel()
		applyHead(headText, ok)
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		headText, ok := gitops.ReadHeadFile(ctx, gitRoot, relSlash)
		cancel()
		m.updateUI(func() {
			applyHead(headText, ok)
		})
	}()
}

// refreshOpenTabsGitHeadDiffBase invalidates and reloads Git HEAD gutter DiffBase buffers
// for all open tabs belonging to repoDir (or all open tabs when repoDir is empty).
func (m *Module) refreshOpenTabsGitHeadDiffBase(repoDir string) {
	if m.isDemo() {
		return
	}
	cleanRepo := filepath.Clean(strings.TrimSpace(repoDir))
	for _, tab := range m.codeWS.Tabs {
		if tab == nil || tab.State == nil || tab.EditBuf == nil || tab.IsBinary || tab.TooLarge || tab.isRasterImageFile() {
			continue
		}
		if cleanRepo != "" && !equalPath(tab.Path, cleanRepo) && !isPathWithinRoot(tab.Path, cleanRepo) {
			continue
		}
		tab.GitHeadLoaded = false
		tab.GitHeadLoading = false
		m.loadTabGitHeadDiffBaseAsync(tab)
	}
}

// =============================================================================
// 3. Document Formatting (Shift+Alt+F) & Status Bar Actions
// =============================================================================

// FormatActiveCodeTab formats the currently active source tab (Shift+Alt+F).
func (m *Module) FormatActiveCodeTab() {
	tab := m.focusedCodeTab()
	if tab == nil || tab.EditBuf == nil || tab.IsBinary || tab.TooLarge || tab.isRasterImageFile() {
		return
	}
	orig := tab.EditBuf.String()
	tabPath := tab.Path
	tabName := tab.Name
	origVer := tab.EditBuf.Version()

	applyFormatted := func(formatted, tool string, changed bool, err error) {
		if err != nil {
			m.toast(i18n.T("t_codews_format_err_title"), err.Error(), "error")
			return
		}
		if !changed || tab.EditBuf == nil || tab.EditBuf.Version() != origVer {
			if !changed {
				m.toast(i18n.T("t_codews_format_already_clean"), tabName, "info")
			}
			return
		}
		tab.EditBuf.Edit(editor.Edit{Start: 0, End: len(orig), Text: formatted})
		tab.Preview = false
		tab.invalidateCachedText()
		m.editorRev.Bump()
		m.toast(i18n.Tf("t_codews_format_done_toast", i18n.Args{"tool": tool}), tabName, "success")
		m.trackFeature(telemetry.CategoryShortcut, "workspace.editor.format", "workspace", nil)
	}

	if !m.shouldRunWorkspaceIOAsync() || strings.EqualFold(filepath.Ext(tabPath), ".json") {
		out, tool, changed, err := codews.FormatDocumentContent(context.Background(), tabPath, orig)
		applyFormatted(out, tool, changed, err)
		return
	}

	go func() {
		out, tool, changed, err := codews.FormatDocumentContent(context.Background(), tabPath, orig)
		m.updateUI(func() {
			applyFormatted(out, tool, changed, err)
		})
	}()
}

func (m *Module) effectiveAutoSaveMode() string {
	switch strings.ToLower(strings.TrimSpace(m.codeWS.Data.AutoSaveMode)) {
	case "onfocuschange":
		return "onFocusChange"
	case "afterdelay":
		return "afterDelay"
	default:
		return "off"
	}
}

func (m *Module) SetAutoSaveMode(mode string) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "onfocuschange":
		m.codeWS.Data.AutoSaveMode = "onFocusChange"
		m.cancelAllAutoSaveTimers()
	case "afterdelay":
		m.codeWS.Data.AutoSaveMode = "afterDelay"
	default:
		m.codeWS.Data.AutoSaveMode = "off"
		m.cancelAllAutoSaveTimers()
	}
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
}

func (m *Module) convertTabLineEnding(tab *codeEditorTab, target string) {
	if tab == nil || tab.EditBuf == nil {
		return
	}
	if strings.EqualFold(target, "CRLF") {
		target = "CRLF"
	} else {
		target = "LF"
	}
	if tab.DiskLineEnding == "" {
		if tab.LineEnding != "" {
			tab.DiskLineEnding = tab.LineEnding
		} else {
			tab.DiskLineEnding = "LF"
		}
	}
	tab.LineEnding = target
	if target == "CRLF" {
		tab.EditBuf.SetLineEnding("\r\n")
	} else {
		tab.EditBuf.SetLineEnding("\n")
	}
	tab.invalidateCachedText()
	m.syncTickNeedFlags()
	m.scheduleAutoSaveAfterDelay(tab)
	m.scheduleCodeWorkspaceSaveDebounced(1500 * time.Millisecond)
	m.editorRev.Bump()
}

func (m *Module) setTabLanguageOverride(tab *codeEditorTab, langName string) {
	if tab == nil || tab.EditBuf == nil {
		return
	}
	tab.CustomLangName = langName
	var lang *editor.Language
	if langName == "" || langName == "Auto" {
		tab.CustomLangName = ""
		lang = resolveEditorLanguage(tab.Name, tab.EditBuf.String())
	} else if langName != "Plain Text" {
		lang = editor.LanguageFor(langName)
		if lang == nil {
			lang = resolveEditorLanguage("file."+strings.ToLower(langName), "")
		}
	}
	tab.EditBuf.SetLanguage(lang)
	if tab.OrigBuf != nil {
		tab.OrigBuf.SetLanguage(lang)
	}
	m.editorRev.Bump()
}

func editorTabLanguageDisplayName(tab *codeEditorTab) string {
	if tab == nil {
		return "Plain Text"
	}
	if tab.CustomLangName != "" {
		return tab.CustomLangName
	}
	if tab.EditBuf != nil {
		if lang := resolveEditorLanguage(tab.Name, ""); lang != nil && lang.Name != "" {
			return lang.Name
		}
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(tab.Name)), ".")
	if ext != "" {
		return strings.ToUpper(ext)
	}
	return "Plain Text"
}

func editorTabIndentLabel(tab *codeEditorTab) string {
	if tab == nil || tab.State == nil {
		return "Spaces: 4"
	}
	sz := tab.State.TabSize
	if sz <= 0 {
		sz = 4
	}
	if tab.State.Indent == editor.IndentTabs {
		return fmt.Sprintf("Tabs: %d", sz)
	}
	return fmt.Sprintf("Spaces: %d", sz)
}

var quickSwitchLanguages = []string{
	"Auto", "Plain Text", "Go", "TypeScript", "JavaScript", "Python", "Rust",
	"JSON", "YAML", "TOML", "Markdown", "HTML", "CSS", "Shell", "SQL", "Dockerfile",
}

type editorLiveSnap struct {
	bufVer   uint64
	line     int
	col      int
	selChars int
	selLines int
}

func computeEditorLiveSnap(tab *codeEditorTab) editorLiveSnap {
	if tab == nil || tab.State == nil {
		return editorLiveSnap{}
	}
	pos := tab.State.CursorPos()
	sel := tab.State.Selection()
	var ver uint64
	if tab.EditBuf != nil {
		ver = tab.EditBuf.Version()
	}
	selChars, selLines := 0, 0
	s0, s1 := min(sel.Anchor, sel.Head), max(sel.Anchor, sel.Head)
	if s1 > s0 && tab.EditBuf != nil {
		// Read selection text only when bounded so huge select-all doesn't allocate heavily on every cursor blink.
		if s1-s0 <= 64*1024 {
			st := tab.State.SelectedText()
			selChars = utf8.RuneCountInString(st)
			selLines = strings.Count(st, "\n") + 1
		} else {
			selChars = s1 - s0
			p0, p1 := tab.EditBuf.Pos(s0), tab.EditBuf.Pos(s1)
			selLines = max(1, p1.Line-p0.Line+1)
		}
	}
	return editorLiveSnap{
		bufVer:   ver,
		line:     pos.Line,
		col:      pos.Col,
		selChars: selChars,
		selLines: selLines,
	}
}

func renderStatusBarItemBtn(p uikit.Palette, key, label string, accent bool, onClick func()) ui.Element {
	fg := p.TextMuted
	if accent {
		fg = p.Accent
	}
	btn := ui.ButtonBase().Key(key).Style(
		style.Height(20), style.Padding(0, 6), style.Radius(4),
		style.Align(style.Center), style.Cursor(style.CursorPointer), style.NoShrink(true),
		style.Hover(style.Background(p.CardHover)),
	).Label(label)
	btn.Children(func() {
		ui.Text(label).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(fg), style.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
	return btn
}

// renderEditorStatusBar renders the VS Code-style interactive bottom status bar for the active code editor.
func (m *Module) renderEditorStatusBar(p uikit.Palette, tab *codeEditorTab, liveSnapSig *ui.Signal[editorLiveSnap]) {
	ui.Row().Unselectable().Style(
		style.Height(24), style.NoShrink(true), style.Padding(0, 8), style.Gap(6),
		style.Background(p.StatusBar), style.BorderColor(p.Divider), style.BorderWidth(1, 0, 0, 0),
		style.Align(style.Center),
	).Children(func() {
		// 1. Clickable Ln/Col (opens Go To Line) + Selection count
		lnBtn := ui.ButtonBase().Key("cws-sb-pos").Style(
			style.Height(20), style.Padding(0, 6), style.Radius(4),
			style.Align(style.Center), style.Cursor(style.CursorPointer), style.NoShrink(true),
			style.Hover(style.Background(p.CardHover)),
		).Label(i18n.T("t_codews_sb_goto_line"))
		lnBtn.Children(func() {
			ui.Text(func() string {
				snap := liveSnapSig.Get()
				base := i18n.Tf("t_agents_raw_cursor_pos", i18n.Args{"line": snap.line + 1, "col": snap.col + 1})
				if snap.selChars > 0 {
					if snap.selLines > 1 {
						return base + "  " + i18n.Tf("t_codews_sb_sel_lines", i18n.Args{"chars": snap.selChars, "lines": snap.selLines})
					}
					return base + "  " + i18n.Tf("t_codews_sb_sel_chars", i18n.Args{"chars": snap.selChars})
				}
				return base
			}).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
		})
		lnBtn.OnClick(uikit.Action(func() {
			if tab != nil && tab.State != nil {
				if tab.EditorHandle.Valid() {
					tab.EditorHandle.Focus()
				}
				tab.State.Run(editor.GoToLine)
			}
		}))

		ui.Show(func() bool {
			m.editorRev.Track()
			return tab.modified()
		}, func() {
			ui.Text(i18n.T("t_agents_raw_modified")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Warning), style.NoShrink(true))
		})

		// Git Gutter Hunk jump/revert when HEAD diff base is active
		ui.Show(func() bool {
			m.editorRev.Track()
			return tab != nil && tab.GitHeadBuf != nil
		}, func() {
			hunkBtn := renderStatusBarItemBtn(p, "cws-sb-hunks", i18n.T("t_codews_sb_git_hunks"), false, nil)
			hunkBtn.Menu(func(menu *ui.Menu) {
				menu.Item(i18n.T("t_codews_sb_hunk_next")).OnClick(uikit.Action(func() {
					if tab.State != nil {
						tab.State.Run(editor.NextHunk)
					}
				}))
				menu.Item(i18n.T("t_codews_sb_hunk_prev")).OnClick(uikit.Action(func() {
					if tab.State != nil {
						tab.State.Run(editor.PreviousHunk)
					}
				}))
				menu.Separator()
				menu.Item(i18n.T("t_codews_sb_hunk_revert")).Danger().OnClick(uikit.Action(func() {
					if tab.State != nil {
						tab.State.Run(editor.RevertHunk)
					}
				}))
				menu.Item(i18n.T("t_git_blame_open")).OnClick(uikit.Action(func() {
					m.OpenFileGitHistoryModal(tab.Path, true)
				}))
				menu.Item(i18n.T("t_git_timeline_open")).OnClick(uikit.Action(func() {
					m.OpenFileGitHistoryModal(tab.Path, false)
				}))
			})
		})

		ui.Spacer()

		// Right side interactive status bar items (dynamic on editorRev)
		type sbRightKey struct {
			indent     string
			eol        string
			lang       string
			autoSave   string
			stickyOn   bool
			size       int64
			trimOnSave bool
			eolOnSave  bool
			locale     string
		}
		ui.DynamicOn(func() sbRightKey {
			m.editorRev.Track()
			eol := tab.LineEnding
			if eol == "" {
				eol = "LF"
			}
			return sbRightKey{
				indent:     editorTabIndentLabel(tab),
				eol:        eol,
				lang:       editorTabLanguageDisplayName(tab),
				autoSave:   m.effectiveAutoSaveMode(),
				stickyOn:   !m.codeWS.Data.DisableStickyScroll,
				size:       tab.Size,
				trimOnSave: m.codeWS.Data.TrimTrailingOnSave,
				eolOnSave:  m.codeWS.Data.InsertNewlineOnSave,
				locale:     i18n.Active(),
			}
		}, func(rk sbRightKey) {
			ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				// Format button
				renderStatusBarItemBtn(p, "cws-sb-fmt", i18n.T("t_codews_sb_format"), false, func() {
					m.FormatActiveCodeTab()
				})

				// Sticky Scroll toggle
				renderStatusBarItemBtn(p, "cws-sb-sticky", i18n.T("t_codews_sb_sticky"), rk.stickyOn, func() {
					m.codeWS.Data.DisableStickyScroll = !m.codeWS.Data.DisableStickyScroll
					m.saveCodeWorkspaceAsync()
					m.editorRev.Bump()
				})

				// Auto Save selector
				asLbl := i18n.T("t_codews_autosave_off")
				asAccent := false
				switch rk.autoSave {
				case "onFocusChange":
					asLbl = i18n.T("t_codews_autosave_focus")
					asAccent = true
				case "afterDelay":
					asLbl = i18n.T("t_codews_autosave_delay")
					asAccent = true
				}
				asBtn := renderStatusBarItemBtn(p, "cws-sb-autosave", asLbl, asAccent, nil)
				asBtn.Menu(func(menu *ui.Menu) {
					menu.Item(i18n.T("t_codews_autosave_opt_off")).Checked(rk.autoSave == "off").OnClick(uikit.Action(func() {
						m.SetAutoSaveMode("off")
					}))
					menu.Item(i18n.T("t_codews_autosave_opt_focus")).Checked(rk.autoSave == "onFocusChange").OnClick(uikit.Action(func() {
						m.SetAutoSaveMode("onFocusChange")
					}))
					menu.Item(i18n.T("t_codews_autosave_opt_delay")).Checked(rk.autoSave == "afterDelay").OnClick(uikit.Action(func() {
						m.SetAutoSaveMode("afterDelay")
					}))
					menu.Separator()
					menu.Item(i18n.T("t_codews_save_trim_ws")).Checked(rk.trimOnSave).OnClick(uikit.Action(func() {
						m.codeWS.Data.TrimTrailingOnSave = !m.codeWS.Data.TrimTrailingOnSave
						m.saveCodeWorkspaceAsync()
						m.editorRev.Bump()
					}))
					menu.Item(i18n.T("t_codews_save_final_nl")).Checked(rk.eolOnSave).OnClick(uikit.Action(func() {
						m.codeWS.Data.InsertNewlineOnSave = !m.codeWS.Data.InsertNewlineOnSave
						m.saveCodeWorkspaceAsync()
						m.editorRev.Bump()
					}))
				})

				// Indentation selector
				indBtn := renderStatusBarItemBtn(p, "cws-sb-indent", rk.indent, false, nil)
				indBtn.Menu(func(menu *ui.Menu) {
					for _, sz := range []int{2, 4, 8} {
						szCopy := sz
						menu.Item(fmt.Sprintf("Spaces: %d", szCopy)).Checked(tab.State != nil && tab.State.Indent == editor.IndentSpaces && tab.State.TabSize == szCopy).OnClick(uikit.Action(func() {
							if tab.State != nil {
								tab.State.Indent = editor.IndentSpaces
								tab.State.TabSize = szCopy
								m.editorRev.Bump()
							}
						}))
					}
					menu.Separator()
					for _, sz := range []int{2, 4} {
						szCopy := sz
						menu.Item(fmt.Sprintf("Tabs: %d", szCopy)).Checked(tab.State != nil && tab.State.Indent == editor.IndentTabs && tab.State.TabSize == szCopy).OnClick(uikit.Action(func() {
							if tab.State != nil {
								tab.State.Indent = editor.IndentTabs
								tab.State.TabSize = szCopy
								m.editorRev.Bump()
							}
						}))
					}
				})

				// Line ending selector (LF / CRLF)
				eolBtn := renderStatusBarItemBtn(p, "cws-sb-eol", rk.eol, false, nil)
				eolBtn.Menu(func(menu *ui.Menu) {
					menu.Item("LF (\\n)").Checked(rk.eol == "LF").OnClick(uikit.Action(func() {
						m.convertTabLineEnding(tab, "LF")
					}))
					menu.Item("CRLF (\\r\\n)").Checked(rk.eol == "CRLF").OnClick(uikit.Action(func() {
						m.convertTabLineEnding(tab, "CRLF")
					}))
				})

				// Encoding badge
				ui.Text("UTF-8").Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))

				// Language mode switcher
				langBtn := renderStatusBarItemBtn(p, "cws-sb-lang", rk.lang, false, nil)
				langBtn.Menu(func(menu *ui.Menu) {
					menu.MaxWidth(200)
					for _, ln := range quickSwitchLanguages {
						lnCopy := ln
						checked := (lnCopy == "Auto" && tab.CustomLangName == "") || tab.CustomLangName == lnCopy
						menu.Item(lnCopy).Checked(checked).OnClick(uikit.Action(func() {
							m.setTabLanguageOverride(tab, lnCopy)
						}))
					}
				})

				// File size
				ui.Text(uikit.FormatBytes(rk.size)).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
			})
		})
	})
}
