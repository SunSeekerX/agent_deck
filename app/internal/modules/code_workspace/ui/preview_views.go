package ui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const (
	maxPreviewFontFileBytes = 24 << 20
	defaultFontSpecimenText = "The quick brown fox jumps over the lazy dog · 0O 1lI {} [] => !="
	fontPresetEnText        = "The quick brown fox jumps over the lazy dog 0123456789"
	fontPresetCodeText      = "func main() { if a != b && x <= 10 { return 0O1lI } }"
	fontPresetCJKText       = "Aa Bb Cc 0123456789 · AgentDeck Preview 16/24/32px"
)

type richPreviewLoadResult struct {
	canceled      bool
	size          int64
	modTime       int64
	loadErr       string
	tooLarge      bool
	isBinary      bool
	isArchive     bool
	archiveData   *codews.ArchivePreview
	isSQLite      bool
	sqliteTables  []codews.SQLiteTableInfo
	sqliteCols    []codews.SQLiteColumnInfo
	sqlitePage    codews.SQLiteTablePage
	sqliteSel     string
	sqliteErr     string
	isFont        bool
	fontInfo      *codews.FontPreviewInfo
	fontSpecimens map[fontSpecimenKey]fontSpecimenEntry
	hexPage       *codews.HexPage
}

var (
	fontSpecimenSizes = [...]float32{12, 16, 22, 32, 46}
	fontRepertoire    = [...]struct {
		txt string
		sz  float32
		sec bool
	}{
		{"ABCDEFGHIJKLMNOPQRSTUVWXYZ", 20, false},
		{"abcdefghijklmnopqrstuvwxyz", 20, false},
		{"0123456789 !@#$%^&*()_+-=[]{}|;:',.<>/?~`", 18, true},
	}
)

func renderFontSpecimenBatch(ctx context.Context, fi *codews.FontPreviewInfo, sampleText string, dark, includeRepertoire bool) map[fontSpecimenKey]fontSpecimenEntry {
	if fi == nil || fi.ParsedFont == nil {
		return nil
	}
	capHint := len(fontSpecimenSizes)
	if includeRepertoire {
		capHint += len(fontRepertoire)
	}
	out := make(map[fontSpecimenKey]fontSpecimenEntry, capHint)
	renderOne := func(txt string, sz float32, sec bool) bool {
		if ctx != nil && ctx.Err() != nil {
			return false
		}
		key := fontSpecimenKey{
			sha256:    fi.ContentSHA256,
			dark:      dark,
			size10:    int(sz*10 + 0.5),
			secondary: sec,
			text:      txt,
		}
		pngBytes, w, h, err := codews.RenderFontSpecimenFromParsed(fi.ParsedFont, txt, sz, fontSpecimenForeground(dark, sec))
		if err != nil {
			out[key] = fontSpecimenEntry{err: err.Error()}
			return true
		}
		src, derr := ui.DecodeImage(pngBytes)
		if derr != nil {
			out[key] = fontSpecimenEntry{err: derr.Error()}
			return true
		}
		out[key] = fontSpecimenEntry{src: src, w: w, h: h}
		return true
	}
	for _, sz := range fontSpecimenSizes {
		if !renderOne(sampleText, sz, false) {
			return nil
		}
	}
	if includeRepertoire {
		for _, rep := range fontRepertoire {
			if !renderOne(rep.txt, rep.sz, rep.sec) {
				return nil
			}
		}
	}
	return out
}

func loadRichBinaryPreviewCtx(ctx context.Context, cleanPath string, sampleText string, dark bool) richPreviewLoadResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return richPreviewLoadResult{canceled: true}
	}
	info, err := os.Stat(cleanPath)
	if err != nil {
		return richPreviewLoadResult{loadErr: err.Error()}
	}
	res := richPreviewLoadResult{size: info.Size(), modTime: info.ModTime().UnixNano()}

	switch {
	case codews.IsArchivePreviewExt(cleanPath):
		prev, aerr := codews.ReadArchivePreviewContext(ctx, cleanPath, codews.DefaultArchiveMaxEntries)
		if ctx.Err() != nil {
			return richPreviewLoadResult{canceled: true}
		}
		if aerr != nil {
			if errors.Is(aerr, codews.ErrArchiveDirectoryTooLarge) {
				res.loadErr = aerr.Error()
				return res
			}
			res.isBinary = true
			if hp, herr := codews.ReadBinaryHexPage(cleanPath, 0, codews.DefaultHexPageSize); herr == nil {
				res.hexPage = &hp
			} else {
				res.loadErr = aerr.Error()
			}
			return res
		}
		res.isArchive = true
		res.archiveData = &prev
		return res

	case codews.IsSQLitePreviewExt(cleanPath):
		tables, serr := codews.InspectSQLiteSchemaContext(ctx, cleanPath)
		if ctx.Err() != nil {
			return richPreviewLoadResult{canceled: true}
		}
		if serr != nil {
			// Only fall back silently to Hex when the file does not have a SQLite 3 header (e.g. Windows Thumbs.db).
			// Real SQLite errors (corruption, lock conflicts, timeouts) must be surfaced explicitly.
			if errors.Is(serr, codews.ErrNotSQLiteFile) {
				res.isBinary = true
				if hp, herr := codews.ReadBinaryHexPage(cleanPath, 0, codews.DefaultHexPageSize); herr == nil {
					res.hexPage = &hp
					return res
				}
			}
			res.loadErr = serr.Error()
			return res
		}
		res.isSQLite = true
		res.sqliteTables = tables
		if len(tables) > 0 {
			res.sqliteSel = tables[0].Name
			cols, page, perr := codews.ReadSQLiteTableDetailsContext(ctx, cleanPath, tables[0].Name, 0, codews.DefaultSQLitePageSize)
			if ctx.Err() != nil {
				return richPreviewLoadResult{canceled: true}
			}
			if perr != nil {
				res.sqliteErr = perr.Error()
			} else {
				res.sqliteCols = cols
				res.sqlitePage = page
			}
		}
		return res

	case codews.IsFontPreviewExt(cleanPath):
		if info.Size() > maxPreviewFontFileBytes {
			res.tooLarge = true
			return res
		}
		raw, rerr := os.ReadFile(cleanPath)
		if rerr != nil {
			res.loadErr = rerr.Error()
			return res
		}
		if ctx.Err() != nil {
			return richPreviewLoadResult{canceled: true}
		}
		fi, ferr := codews.ParseFontPreview(cleanPath, raw)
		if ferr != nil {
			if strings.Contains(ferr.Error(), "unrecognized font header") {
				res.isBinary = true
				if hp, herr := codews.ReadBinaryHexPage(cleanPath, 0, codews.DefaultHexPageSize); herr == nil {
					res.hexPage = &hp
					return res
				}
			}
			res.loadErr = ferr.Error()
			return res
		}
		res.isFont = true
		res.fontInfo = &fi
		if sampleText == "" {
			sampleText = defaultFontSpecimenText
		}
		if fi.ParsedFont != nil {
			res.fontSpecimens = renderFontSpecimenBatch(ctx, &fi, sampleText, dark, true)
			if ctx.Err() != nil {
				return richPreviewLoadResult{canceled: true}
			}
		}
		if hp, herr := codews.ReadBinaryHexPage(cleanPath, 0, codews.DefaultHexPageSize); herr == nil {
			res.hexPage = &hp
		}
		return res
	}
	return res
}

func applyRichPreviewLoadResult(tab *codeEditorTab, res richPreviewLoadResult) {
	tab.Loading = false
	tab.LoadErr = res.loadErr
	tab.Size = res.size
	tab.TooLarge = res.tooLarge
	tab.IsBinary = res.isBinary
	tab.IsArchive = res.isArchive
	tab.ArchiveData = res.archiveData
	tab.ArchiveSelectedIdx = -1
	tab.ArchiveSelectedEntry = ""
	tab.IsSQLite = res.isSQLite
	tab.SQLiteTables = res.sqliteTables
	tab.SQLiteSelectedTable = res.sqliteSel
	tab.SQLiteCols = res.sqliteCols
	tab.SQLitePage = res.sqlitePage
	tab.SQLiteTableErr = res.sqliteErr
	tab.IsFont = res.isFont
	tab.FontInfo = res.fontInfo
	tab.FontSpecimenCache = res.fontSpecimens
	if tab.FontSampleText == "" {
		tab.FontSampleText = defaultFontSpecimenText
	}
	tab.FontSampleQueued = tab.FontSampleText
	tab.FontRenderRev++
	tab.HexPage = res.hexPage
}

func (m *Module) isDarkAppearance() bool {
	return !strings.EqualFold(strings.TrimSpace(string(m.cfg().Appearance())), "light")
}

func (m *Module) loadRichBinaryPreviewTab(tab *codeEditorTab, clean string, gen uint64, pruneIfMissing bool) {
	dark := m.isDarkAppearance()
	sampleText := tab.FontSampleText
	if sampleText == "" {
		sampleText = defaultFontSpecimenText
	}
	if !m.shouldRunWorkspaceIOAsync() {
		tab.ensurePreviewRunners().load.Cancel()
		res := loadRichBinaryPreviewCtx(context.Background(), clean, sampleText, dark)
		if res.loadErr != "" && pruneIfMissing {
			m.removePrunedStartupTab(tab)
			m.bumpEditorTabChange()
			return
		}
		applyRichPreviewLoadResult(tab, res)
		m.bumpEditorTabChange()
		return
	}
	tab.Loading = true
	m.bumpEditorTabChange()
	uistore.RunLatest(&tab.ensurePreviewRunners().load, context.Background(), m.updateUI,
		func(ctx context.Context) richPreviewLoadResult {
			return loadRichBinaryPreviewCtx(ctx, clean, sampleText, dark)
		},
		func(res richPreviewLoadResult) {
			if res.canceled || tab.LoadGen != gen {
				uikit.MarkScopedUpdate()
				return
			}
			if res.loadErr != "" && pruneIfMissing {
				m.removePrunedStartupTab(tab)
				m.bumpEditorTabChange()
				return
			}
			applyRichPreviewLoadResult(tab, res)
			m.editorRev.Bump()
		},
	)
}

// =============================================================================
// 1. Structured CSV / TSV Virtualized Table Preview (Async Parse & Filter)
// =============================================================================

type csvPreviewOutcome struct {
	ver      uint64
	query    string
	parsed   bool
	data     codews.TablePreviewData
	filtered []int
}

func (m *Module) ensureOrScheduleCSVPreview(tab *codeEditorTab, debounce bool) {
	if tab == nil || tab.EditBuf == nil {
		return
	}
	ver := tab.EditBuf.Version()
	q := strings.TrimSpace(tab.TableFilter)
	needParse := !tab.cachedTableValid || tab.cachedTableVer != ver
	needFilter := needParse || tab.TableFilteredVer != ver || tab.TableFilteredQuery != q
	if !needFilter {
		return
	}
	if !m.shouldRunWorkspaceIOAsync() {
		if needParse {
			tab.cachedTable = codews.ParseTablePreview(tab.Path, tab.EditBuf.String(), codews.DefaultTablePreviewMaxRows)
			tab.cachedTableVer = ver
			tab.cachedTableValid = true
		}
		idx, _ := codews.FilterTablePreviewRows(context.Background(), tab.cachedTable, q)
		tab.TableFilteredIdx = idx
		tab.TableFilteredQuery = q
		tab.TableFilteredVer = ver
		tab.TableLoading = false
		tab.TableRenderRev++
		return
	}

	buf, gen := tab.EditBuf, tab.LoadGen
	launch := func() {
		if tab.LoadGen != gen || tab.EditBuf != buf {
			return
		}
		curVer := tab.EditBuf.Version()
		curQ := strings.TrimSpace(tab.TableFilter)
		parseNow := !tab.cachedTableValid || tab.cachedTableVer != curVer
		if !parseNow && tab.TableFilteredVer == curVer && tab.TableFilteredQuery == curQ {
			return
		}
		var source editor.Snapshot
		var prevData codews.TablePreviewData
		if parseNow {
			source = buf.Snapshot()
		} else {
			prevData = tab.cachedTable
		}
		pathCopy := tab.Path
		tab.TableLoading = true
		uistore.RunLatest(&tab.ensurePreviewRunners().csv, context.Background(), m.updateUI,
			func(ctx context.Context) csvPreviewOutcome {
				data := prevData
				if parseNow {
					data = codews.ParseTablePreview(pathCopy, source.String(), codews.DefaultTablePreviewMaxRows)
				}
				idx, err := codews.FilterTablePreviewRows(ctx, data, curQ)
				if err != nil {
					return csvPreviewOutcome{}
				}
				return csvPreviewOutcome{ver: curVer, query: curQ, parsed: parseNow, data: data, filtered: idx}
			},
			func(out csvPreviewOutcome) {
				tab.TableLoading = false
				if tab.LoadGen != gen || tab.EditBuf != buf || out.ver != buf.Version() || out.query != strings.TrimSpace(tab.TableFilter) {
					uikit.MarkScopedUpdate()
					return
				}
				if out.parsed {
					tab.cachedTable = out.data
					tab.cachedTableVer = out.ver
					tab.cachedTableValid = true
				}
				tab.TableFilteredIdx = out.filtered
				tab.TableFilteredQuery = out.query
				tab.TableFilteredVer = out.ver
				tab.TableRenderRev++
				m.editorRev.Bump()
			},
		)
	}

	if !debounce {
		launch()
		return
	}
	if tab.csvFilterTimer != nil {
		tab.csvFilterTimer.Stop()
	}
	tab.csvFilterTimer = time.AfterFunc(80*time.Millisecond, func() {
		m.updateUI(func() {
			if tab.LoadGen == gen && strings.TrimSpace(tab.TableFilter) == q {
				tab.csvFilterTimer = nil
				launch()
			}
			uikit.MarkScopedUpdate()
		})
	})
}

func (m *Module) renderCSVTablePreview(p uikit.Palette, tab *codeEditorTab) {
	if tab == nil {
		return
	}
	m.ensureOrScheduleCSVPreview(tab, false)
	data := tab.cachedTable
	filterSig := uikit.BindString(&tab.TableFilter, func(string) {
		m.ensureOrScheduleCSVPreview(tab, true)
		if !m.shouldRunWorkspaceIOAsync() {
			m.editorRev.Bump()
		}
	})
	colCount := max(1, min(len(data.Headers), 48))
	colW := float32(150)
	if colCount <= 4 {
		colW = 200
	} else if colCount >= 10 {
		colW = 130
	}

	ui.Column().Key("cws-csv-prev-"+tab.Path).Style(style.Grow(1), style.MinHeight(0), style.MinWidth(0), style.Width(style.Fill), style.Background(p.Canvas)).Children(func() {
		// Summary & filter bar
		ui.Row().Unselectable().Style(style.Height(32), style.NoShrink(true), style.Padding(0, 10), style.Gap(6), style.Align(style.Center), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			delimTag := "CSV"
			if data.Delimiter == '\t' {
				delimTag = "TSV"
			} else if data.Delimiter == ';' {
				delimTag = "CSV (;)"
			}
			uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, delimTag)
			uikit.RenderBadge(p, p.Card, p.TextSecondary, i18n.Tf("t_codews_preview_table_rows_fmt", i18n.Args{"rows": data.TotalRows, "cols": len(data.Headers)}))
			if data.Truncated {
				uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.Tf("t_codews_preview_table_truncated", i18n.Args{"count": len(data.Rows)}))
			}
			ui.Spacer()
			ui.Row().Style(style.Width(200), style.Height(24), style.Padding(0, 7), style.Gap(5), style.Radius(6), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(11, 11), style.TextColor(p.TextMuted), style.NoShrink(true))
				ui.TextInputBase(filterSig).Placeholder(i18n.T("t_codews_preview_table_filter_ph")).Key("cws-csv-filter").Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11)), style.TextColor(p.Text)).Label(i18n.T("t_codews_preview_table_filter_ph"))
			})
		})

		if len(data.Headers) == 0 {
			ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Padding(24)).Children(func() {
				lbl := i18n.T("t_codews_preview_table_empty")
				if tab.TableLoading {
					lbl = i18n.T("t_common_loading")
				}
				ui.Text(lbl).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
			})
			return
		}

		totalTableW := float32(48) + float32(colCount)*colW
		ui.ScrollView().Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.Grow(1), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
			ui.Column().Style(style.MinWidth(totalTableW), style.Grow(1), style.Height(style.Fill), style.MinHeight(0)).Children(func() {
				// Sticky table header row
				ui.Row().Unselectable().Style(style.Height(26), style.NoShrink(true), style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0), style.Align(style.Center)).Children(func() {
					ui.Box().Style(style.Width(48), style.Height(26), style.Padding(0, 6), style.Align(style.Center), style.Justify(style.End), style.BorderColor(p.Divider), style.BorderWidth(0, 1, 0, 0), style.NoShrink(true)).Children(func() {
						ui.Text("#").Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true))
					})
					for ci := 0; ci < colCount; ci++ {
						ui.Box().Style(style.Width(colW), style.Height(26), style.Padding(0, 8), style.Align(style.Center), style.Justify(style.Start), style.BorderColor(p.Divider), style.BorderWidth(0, 1, 0, 0), style.Overflow(style.Clip), style.NoShrink(true)).Children(func() {
							ui.Text(data.Headers[ci]).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
						})
					}
				})

				// Virtualized table body rows fed by off-thread filtered indices
				rowsMemo := ui.NewMemoFunc(func() []int {
					m.editorRev.Track()
					return tab.TableFilteredIdx
				}, slices.Equal)

				tblList := ui.List(rowsMemo, func(rowIdx int) int { return rowIdx }, func(rowIdx int, _ ui.ListRow) {
					if rowIdx < 0 || rowIdx >= len(data.Rows) {
						return
					}
					row := data.Rows[rowIdx]
					rowBg := style.Transparent
					if rowIdx%2 == 1 {
						rowBg = p.SurfaceSub.Alpha(0.45)
					}
					rBtn := ui.ButtonBase().Key(fmt.Sprintf("csv-r-%d", rowIdx)).Style(
						style.Height(24), style.Width(style.Fill), style.Align(style.Center),
						style.Background(rowBg), style.BorderColor(p.Divider.Alpha(0.45)), style.BorderWidth(0, 0, 1, 0),
						style.Hover(style.Background(p.AccentSoft.Alpha(0.6))),
					).Label(fmt.Sprintf("row %d", rowIdx+1))
					rBtn.Children(func() {
						ui.Box().Style(style.Width(48), style.Height(24), style.Padding(0, 6), style.Align(style.Center), style.Justify(style.End), style.BorderColor(p.Divider.Alpha(0.55)), style.BorderWidth(0, 1, 0, 0), style.NoShrink(true)).Children(func() {
							ui.Textf("%d", rowIdx+1).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
						})
						for ci := 0; ci < colCount; ci++ {
							val := ""
							if ci < len(row) {
								val = row[ci]
							}
							ui.Box().Style(style.Width(colW), style.Height(24), style.Padding(0, 8), style.Align(style.Center), style.Justify(style.Start), style.BorderColor(p.Divider.Alpha(0.4)), style.BorderWidth(0, 1, 0, 0), style.Overflow(style.Clip), style.NoShrink(true)).Children(func() {
								ui.Text(val).Style(style.FontSize(p.FS(11)), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
							})
						}
					})
					rBtn.OnClick(uikit.Action(func() {
						m.copyToClipboard(strings.Join(row, "\t"))
						m.toast(i18n.T("t_common_copied"), fmt.Sprintf("#%d", rowIdx+1), "info")
						uikit.MarkScopedUpdate()
					}))
				})
				tblList.RowHeight(24)
				tblList.Key("cws-csv-list").Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill))
			})
		})
	})
}

// =============================================================================
// 2. Zero-Extract Archive Inspector (ZIP / TAR / 7Z / RAR / JAR / VSIX / ...)
// =============================================================================

type archiveEntryOutcome struct {
	gen          uint64
	text         string
	truncated    bool
	isBin        bool
	imgSrc       ui.ImageSource
	iw, ih       int
	errStr       string
	freshArchive *codews.ArchivePreview
}

func (m *Module) loadArchiveEntryPreviewAsync(tab *codeEditorTab, entry codews.ArchiveEntry) {
	if tab == nil || strings.TrimSpace(entry.Path) == "" {
		return
	}
	tab.ArchiveSelectedIdx = entry.Index
	tab.ArchiveSelectedEntry = entry.Path
	tab.ArchiveEntryGen++
	gen := tab.ArchiveEntryGen
	tab.ArchiveEntryErr = ""
	tab.ArchiveEntryText = ""
	tab.ArchiveEntryTruncated = false
	tab.ArchiveEntryIsBinary = false
	tab.ArchiveEntryImage = nil
	tab.ArchiveEntryImgW, tab.ArchiveEntryImgH = 0, 0
	archivePath := tab.Path
	var stamp codews.ArchiveSnapshotStamp
	if tab.ArchiveData != nil {
		stamp = tab.ArchiveData.Stamp()
	}
	entryIdx := entry.Index
	entryPath := entry.Path

	decodeEntry := func(ctx context.Context) archiveEntryOutcome {
		raw, trunc, err := codews.ReadArchiveEntryBytesChecked(ctx, archivePath, stamp, entryIdx, entryPath, codews.MaxArchiveInlinePreviewBytes)
		if err != nil {
			var fresh *codews.ArchivePreview
			if errors.Is(err, codews.ErrArchiveModifiedOnDisk) && ctx.Err() == nil {
				if prev, rerr := codews.ReadArchivePreviewContext(ctx, archivePath, codews.DefaultArchiveMaxEntries); rerr == nil {
					fresh = &prev
				}
			}
			return archiveEntryOutcome{gen: gen, errStr: err.Error(), freshArchive: fresh}
		}
		if codews.IsRasterImageExt(entryPath) {
			if prev, derr := codews.DecodeImagePreview(entryPath, raw); derr == nil && len(prev.Frames) > 0 {
				if dec, uerr := ui.DecodeImage(prev.Frames[0].PNGBytes); uerr == nil {
					return archiveEntryOutcome{
						gen: gen, truncated: trunc, imgSrc: dec,
						iw: prev.Frames[0].Width, ih: prev.Frames[0].Height,
					}
				}
			}
		}
		decoded, _, bin := codews.DetectAndDecodeText(raw)
		if bin {
			limit := min(len(raw), 4096)
			var sb strings.Builder
			for off := 0; off < limit; off += codews.HexBytesPerRow {
				end := min(off+codews.HexBytesPerRow, limit)
				a, h, asc := codews.FormatHexRow(int64(off), raw[off:end])
				sb.WriteString(a)
				sb.WriteString("  ")
				sb.WriteString(h)
				sb.WriteString("  |")
				sb.WriteString(asc)
				sb.WriteString("|\n")
			}
			return archiveEntryOutcome{gen: gen, text: sb.String(), truncated: trunc || len(raw) > limit, isBin: true}
		}
		if len(decoded) > 512*1024 {
			decoded = decoded[:512*1024]
			trunc = true
		}
		return archiveEntryOutcome{gen: gen, text: decoded, truncated: trunc}
	}

	applyOutcome := func(out archiveEntryOutcome) {
		if tab.ArchiveEntryGen != out.gen {
			uikit.MarkScopedUpdate()
			return
		}
		tab.ArchiveEntryLoading = false
		tab.ArchiveEntryText = out.text
		tab.ArchiveEntryTruncated = out.truncated
		tab.ArchiveEntryIsBinary = out.isBin
		tab.ArchiveEntryImage = out.imgSrc
		tab.ArchiveEntryImgW = out.iw
		tab.ArchiveEntryImgH = out.ih
		tab.ArchiveEntryErr = out.errStr
		if out.freshArchive != nil {
			tab.ArchiveData = out.freshArchive
		}
		m.editorRev.Bump()
	}

	if !m.shouldRunWorkspaceIOAsync() {
		tab.ensurePreviewRunners().archive.Cancel()
		applyOutcome(decodeEntry(context.Background()))
		return
	}

	tab.ArchiveEntryLoading = true
	m.editorRev.Bump()
	uistore.RunLatest(&tab.ensurePreviewRunners().archive, context.Background(), m.updateUI, decodeEntry, applyOutcome)
}

func (m *Module) renderArchiveFilePreview(p uikit.Palette, tab *codeEditorTab) {
	if tab == nil || tab.ArchiveData == nil {
		return
	}
	arc := tab.ArchiveData
	filterSig := uikit.BindString(&tab.ArchiveFilter, func(string) {
		m.editorRev.Bump()
	})

	ui.Column().Key("cws-arc-prev-"+tab.Path).Style(style.Grow(1), style.MinHeight(0), style.MinWidth(0), style.Width(style.Fill), style.Background(p.Canvas)).Children(func() {
		// Summary & filter toolbar
		ui.Row().Unselectable().Style(style.Height(32), style.NoShrink(true), style.Padding(0, 10), style.Gap(6), style.Align(style.Center), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, arc.Format)
			uikit.RenderBadge(p, p.Card, p.TextSecondary, i18n.Tf("t_codews_preview_archive_summary_fmt", i18n.Args{"files": arc.FileCount, "dirs": arc.DirCount}))
			uikit.RenderBadge(p, p.Card, p.TextMuted, uikit.FormatBytes(arc.TotalSize))
			if arc.CompressedSize > 0 && arc.TotalSize > 0 {
				ratio := int(float64(arc.CompressedSize) * 100 / float64(arc.TotalSize))
				uikit.RenderBadge(p, p.Card, p.TextMuted, fmt.Sprintf("%s (%d%%)", uikit.FormatBytes(arc.CompressedSize), ratio))
			}
			if arc.Truncated {
				uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, fmt.Sprintf("%s (%d+)", i18n.T("t_codews_preview_archive_truncated"), len(arc.Entries)))
			}
			ui.Spacer()
			ui.Row().Style(style.Width(210), style.Height(24), style.Padding(0, 7), style.Gap(5), style.Radius(6), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(11, 11), style.TextColor(p.TextMuted), style.NoShrink(true))
				ui.TextInputBase(filterSig).Placeholder(i18n.T("t_codews_preview_archive_filter_ph")).Key("cws-arc-filter").Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11)), style.TextColor(p.Text)).Label(i18n.T("t_codews_preview_archive_filter_ph"))
			})
		})

		splitPct := float32(44)
		ui.SplitPercent(
			uikit.BindFloat32(&splitPct, nil),
			func() {
				// Left: virtualized archive entry list keyed by exact raw entry Index (safe against duplicate paths)
				var lastQ string
				var lastEntries []codews.ArchiveEntry
				var hasLast bool
				entriesMemo := ui.NewMemoFunc(func() []codews.ArchiveEntry {
					q := strings.ToLower(strings.TrimSpace(filterSig.Get()))
					if hasLast && q == lastQ {
						return lastEntries
					}
					lastQ = q
					if q == "" {
						lastEntries = arc.Entries
					} else {
						filtered := make([]codews.ArchiveEntry, 0, len(arc.Entries)/2)
						for _, e := range arc.Entries {
							if strings.Contains(strings.ToLower(e.Path), q) {
								filtered = append(filtered, e)
							}
						}
						lastEntries = filtered
					}
					hasLast = true
					return lastEntries
				}, slices.Equal)

				selMemo := ui.NewMemo(func() int {
					m.editorRev.Track()
					return tab.ArchiveSelectedIdx
				})
				sel := ui.NewSelector(selMemo)

				entList := ui.List(entriesMemo, func(e codews.ArchiveEntry) int { return e.Index }, func(e codews.ArchiveEntry, _ ui.ListRow) {
					ent := e
					row := ui.ButtonBase().Key(fmt.Sprintf("arc-e-%d", ent.Index)).Style(
						style.Height(26), style.Width(style.Fill), style.Padding(0, 8), style.Gap(6),
						style.Align(style.Center), style.Cursor(style.CursorPointer),
						style.Background(func() style.Color {
							if sel.Is(ent.Index) {
								return p.AccentSoft
							}
							return style.Transparent
						}),
						style.Hover(style.Background(p.CardHover)),
					).Label(ent.Path)
					row.Children(func() {
						if ent.IsDir {
							ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Warning), style.NoShrink(true))
						} else {
							m.renderFileIcon(p, ent.Name, 13)
						}
						ui.Text(ent.Path).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.Text), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).Direction(ui.LeftToRight)
						if !ent.IsDir {
							ui.Text(uikit.FormatBytes(ent.Size)).Style(style.FontSize(p.FS(10)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
						}
					})
					if !ent.IsDir {
						row.OnClick(uikit.Action(func() {
							m.loadArchiveEntryPreviewAsync(tab, ent)
						}))
					}
				})
				entList.RowHeight(26)
				entList.Key("cws-arc-list").Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.Rail))
			},
			func() {
				// Right: inline read-only entry preview
				type arcPreviewKey struct {
					idx     int
					entry   string
					loading bool
					errMsg  string
					gen     uint64
				}
				ui.DynamicOn(func() arcPreviewKey {
					m.editorRev.Track()
					return arcPreviewKey{
						idx:     tab.ArchiveSelectedIdx,
						entry:   tab.ArchiveSelectedEntry,
						loading: tab.ArchiveEntryLoading,
						errMsg:  tab.ArchiveEntryErr,
						gen:     tab.ArchiveEntryGen,
					}
				}, func(pk arcPreviewKey) {
					if pk.idx < 0 || pk.entry == "" {
						ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(20), style.Gap(8)).Children(func() {
							ui.Icon(uikit.IconArchive).Style(uikit.SizeAttr(24, 24), style.TextColor(p.TextMuted))
							ui.Text(i18n.T("t_codews_preview_archive_select_hint")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
						})
						return
					}
					ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinWidth(0), style.MinHeight(0)).Children(func() {
						ui.Row().Unselectable().Style(style.Height(28), style.NoShrink(true), style.Padding(0, 10), style.Gap(6), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
							m.renderFileIcon(p, filepath.Base(pk.entry), 12)
							ui.Text(pk.entry).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.Text), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).Direction(ui.LeftToRight)
							if tab.ArchiveEntryTruncated {
								uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_codews_preview_archive_truncated"))
							}
						})
						if pk.loading {
							ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
								ui.Text(i18n.T("t_common_loading")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
							})
							return
						}
						if pk.errMsg != "" {
							ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Padding(20)).Children(func() {
								ui.Text(pk.errMsg).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
							})
							return
						}
						if tab.ArchiveEntryImage != nil {
							ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
								ui.Column().Style(style.Width(style.Fill), style.Padding(20), style.Align(style.Center), style.Justify(style.Center), style.Gap(8)).Children(func() {
									w, h := float32(tab.ArchiveEntryImgW), float32(tab.ArchiveEntryImgH)
									if w <= 0 || h <= 0 {
										w, h = 240, 240
									}
									if w > 380 || h > 380 {
										sc := min(380/w, 380/h)
										w, h = w*sc, h*sc
									}
									box := ui.Box().Style(style.Padding(10), style.Radius(8), style.BorderWidth(1), style.BorderColor(p.Border), style.Overflow(style.Clip))
									isDark := p.Dark
									box.Draw(func(pt *ui.Painter, r ui.Rect) { paintTransparencyCheckerboard(pt, r, isDark) })
									box.Children(func() {
										uikit.Image(tab.ArchiveEntryImage).Style(style.Width(w), style.Height(h))
									})
									ui.Textf("%d × %d px", tab.ArchiveEntryImgW, tab.ArchiveEntryImgH).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
								})
							})
							return
						}
						ui.ScrollView().Selectable().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Padding(10, 12)).Children(func() {
							ui.Text(tab.ArchiveEntryText).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.TextColor(p.Text)).Direction(ui.LeftToRight)
						})
					})
				})
			},
		).Limits(ui.SplitLimits{FirstMin: 200, SecondMin: 220}).Reset(44).
			Key("cws-arc-split-"+tab.Path).Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill))
	})
}

// =============================================================================
// 3. Strict Read-Only SQLite Table & Schema Viewer (WAL-Aware & Bounded)
// =============================================================================

type sqlitePageOutcome struct {
	gen  uint64
	cols []codews.SQLiteColumnInfo
	pg   codews.SQLiteTablePage
	err  error
}

func (m *Module) loadSQLiteTablePageAsync(tab *codeEditorTab, tableName string, page int) {
	if tab == nil || strings.TrimSpace(tableName) == "" {
		return
	}
	tab.SQLiteSelectedTable = tableName
	tab.SQLiteTableGen++
	gen := tab.SQLiteTableGen
	tab.SQLiteTableErr = ""
	dbPath := tab.Path

	applyOutcome := func(out sqlitePageOutcome) {
		if tab.SQLiteTableGen != out.gen {
			uikit.MarkScopedUpdate()
			return
		}
		tab.SQLiteTableLoading = false
		if out.err != nil {
			tab.SQLiteTableErr = out.err.Error()
		} else {
			tab.SQLiteCols = out.cols
			tab.SQLitePage = out.pg
		}
		m.editorRev.Bump()
	}

	if !m.shouldRunWorkspaceIOAsync() {
		tab.ensurePreviewRunners().sqlite.Cancel()
		cols, pg, err := codews.ReadSQLiteTableDetailsContext(context.Background(), dbPath, tableName, page, codews.DefaultSQLitePageSize)
		applyOutcome(sqlitePageOutcome{gen: gen, cols: cols, pg: pg, err: err})
		return
	}

	tab.SQLiteTableLoading = true
	m.editorRev.Bump()
	uistore.RunLatest(&tab.ensurePreviewRunners().sqlite, context.Background(), m.updateUI,
		func(ctx context.Context) sqlitePageOutcome {
			cols, pg, err := codews.ReadSQLiteTableDetailsContext(ctx, dbPath, tableName, page, codews.DefaultSQLitePageSize)
			return sqlitePageOutcome{gen: gen, cols: cols, pg: pg, err: err}
		},
		applyOutcome,
	)
}

func (m *Module) renderSQLiteFilePreview(p uikit.Palette, tab *codeEditorTab) {
	if tab == nil {
		return
	}
	subTab := tab.SQLiteSubTab
	if subTab != "schema" {
		subTab = "data"
	}

	ui.Column().Key("cws-sql-prev-"+tab.Path).Style(style.Grow(1), style.MinHeight(0), style.MinWidth(0), style.Width(style.Fill), style.Background(p.Canvas)).Children(func() {
		// Top info & pagination bar
		ui.Row().Unselectable().Style(style.Height(32), style.NoShrink(true), style.Padding(0, 10), style.Gap(6), style.Align(style.Center), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, "SQLite 3")
			uikit.RenderBadge(p, p.Card, p.TextSecondary, i18n.Tf("t_codews_preview_sqlite_tables_fmt", i18n.Args{"count": len(tab.SQLiteTables)}))
			uikit.RenderBadge(p, p.Card, p.TextMuted, uikit.FormatBytes(tab.Size))
			if tab.SQLiteSelectedTable != "" {
				uikit.RenderToggleChip(p, "cws-sql-tab-data", i18n.T("t_codews_preview_sqlite_tab_data"), subTab == "data", func() {
					tab.SQLiteSubTab = "data"
					m.editorRev.Bump()
				})
				uikit.RenderToggleChip(p, "cws-sql-tab-schema", i18n.T("t_codews_preview_sqlite_tab_schema"), subTab == "schema", func() {
					tab.SQLiteSubTab = "schema"
					m.editorRev.Bump()
				})
			}
			ui.Spacer()
			if subTab == "data" && tab.SQLiteSelectedTable != "" {
				pg := tab.SQLitePage
				uikit.RenderPillButton(p, "cws-sql-prev-pg", nil, i18n.T("t_codews_preview_prev_page"), false, func() {
					if pg.Page > 0 {
						m.loadSQLiteTablePageAsync(tab, tab.SQLiteSelectedTable, pg.Page-1)
					}
				})
				ui.Text(i18n.Tf("t_codews_preview_sqlite_page_fmt", i18n.Args{"page": pg.Page + 1})).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.NoShrink(true))
				uikit.RenderPillButton(p, "cws-sql-next-pg", nil, i18n.T("t_codews_preview_next_page"), false, func() {
					if pg.HasMore {
						m.loadSQLiteTablePageAsync(tab, tab.SQLiteSelectedTable, pg.Page+1)
					}
				})
			}
		})

		if len(tab.SQLiteTables) == 0 {
			ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Padding(24)).Children(func() {
				ui.Text(i18n.T("t_codews_preview_sqlite_empty")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
			})
			return
		}

		splitW := float32(210)
		ui.Split(
			uikit.BindFloat32(&splitW, nil),
			func() {
				// Left table list
				ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.Rail), style.Padding(6)).Children(func() {
					ui.Column().Style(style.Gap(2)).Children(func() {
						for _, tbl := range tab.SQLiteTables {
							tCopy := tbl
							active := tCopy.Name == tab.SQLiteSelectedTable
							bgCol := style.Transparent
							fgCol := p.TextSecondary
							if active {
								bgCol = p.AccentSoft
								fgCol = p.Accent
							}
							btn := ui.ButtonBase().Key("sql-t-"+tCopy.Name).Style(
								style.Width(style.Fill), style.Height(26), style.Padding(0, 8), style.Radius(6),
								style.Align(style.Center), style.Gap(5), style.Cursor(style.CursorPointer),
								style.Background(bgCol), style.Hover(style.Background(p.CardHover)),
							).Label(tCopy.Name)
							btn.Children(func() {
								ui.Icon(uikit.IconTable).Style(uikit.SizeAttr(11.5, 11.5), style.TextColor(fgCol), style.NoShrink(true))
								ui.Text(tCopy.Name).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(fgCol), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).Direction(ui.LeftToRight)
								if tCopy.RowCount >= 0 {
									cntTxt := fmt.Sprintf("%d", tCopy.RowCount)
									if tCopy.RowCountCapped {
										cntTxt += "+"
									}
									ui.Text(cntTxt).Style(style.FontSize(p.FS(10)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true))
								}
							})
							btn.OnClick(uikit.Action(func() {
								m.loadSQLiteTablePageAsync(tab, tCopy.Name, 0)
							}))
						}
					})
				})
			},
			func() {
				// Right pane: Data or Schema
				if tab.SQLiteTableLoading {
					ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
						ui.Text(i18n.T("t_common_loading")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
					})
					return
				}
				if tab.SQLiteTableErr != "" {
					ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(20), style.Gap(6)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(20, 20), style.TextColor(p.Danger))
						ui.Text(tab.SQLiteTableErr).Style(style.FontSize(p.FS(12)), style.TextColor(p.Danger))
					})
					return
				}
				if subTab == "schema" {
					var ddl string
					for _, t := range tab.SQLiteTables {
						if t.Name == tab.SQLiteSelectedTable {
							ddl = t.SQL
							break
						}
					}
					ui.ScrollView().Selectable().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(12)).Children(func() {
						ui.Column().Style(style.Gap(10), style.Width(style.Fill)).Children(func() {
							for _, col := range tab.SQLiteCols {
								ui.Row().Style(style.Padding(5, 8), style.Radius(6), style.Gap(8), style.Align(style.Center), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
									ui.Text(col.Name).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(700))), style.TextColor(p.Text), style.MinWidth(140)).Direction(ui.LeftToRight)
									ui.Text(col.Type).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.Accent), style.MinWidth(90)).Direction(ui.LeftToRight)
									if col.PK {
										uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, "PK")
									}
									if col.NotNull {
										uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, "NOT NULL")
									}
									if col.DefaultVal != "" {
										ui.Text("= "+col.DefaultVal).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
									}
								})
							}
							if ddl != "" {
								ui.Column().Style(style.Padding(10, 12), style.Radius(8), style.Gap(6), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
									ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
										ui.Text("DDL").Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.TextSecondary), style.Grow(1))
										uikit.RenderPillButton(p, "cws-sql-copy-ddl", uikit.IconCopy, i18n.T("t_codews_preview_sqlite_copy_ddl"), false, func() {
											m.copyToClipboard(ddl)
											m.toast(i18n.T("t_common_copied"), tab.SQLiteSelectedTable, "info")
											uikit.MarkScopedUpdate()
										})
									})
									ui.Text(ddl).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.Text)).Direction(ui.LeftToRight)
								})
							}
						})
					})
					return
				}

				pg := tab.SQLitePage
				colCount := max(1, min(len(pg.Columns), 40))
				colW := float32(150)
				totalW := float32(48) + float32(colCount)*colW
				ui.ScrollView().Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
					ui.Column().Style(style.MinWidth(totalW), style.Grow(1), style.Height(style.Fill), style.MinHeight(0)).Children(func() {
						ui.Row().Unselectable().Style(style.Height(26), style.NoShrink(true), style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0), style.Align(style.Center)).Children(func() {
							ui.Box().Style(style.Width(48), style.Height(26), style.Padding(0, 6), style.Align(style.Center), style.Justify(style.End), style.BorderColor(p.Divider), style.BorderWidth(0, 1, 0, 0), style.NoShrink(true)).Children(func() {
								ui.Text("#").Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted))
							})
							for ci := 0; ci < colCount; ci++ {
								ui.Box().Style(style.Width(colW), style.Height(26), style.Padding(0, 8), style.Align(style.Center), style.Justify(style.Start), style.BorderColor(p.Divider), style.BorderWidth(0, 1, 0, 0), style.Overflow(style.Clip), style.NoShrink(true)).Children(func() {
									ui.Text(pg.Columns[ci]).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(700))), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
								})
							}
						})

						rowIdxSlice := make([]int, len(pg.Rows))
						for i := range pg.Rows {
							rowIdxSlice[i] = i
						}
						baseRowNum := pg.Page * max(1, pg.PageSize)
						sqlList := ui.List(func() []int { return rowIdxSlice }, func(i int) int { return i }, func(i int, _ ui.ListRow) {
							row := pg.Rows[i]
							bg := style.Transparent
							if i%2 == 1 {
								bg = p.SurfaceSub.Alpha(0.45)
							}
							btn := ui.ButtonBase().Key(fmt.Sprintf("sql-r-%d-%d", pg.Page, i)).Style(
								style.Height(24), style.Width(style.Fill), style.Align(style.Center),
								style.Background(bg), style.BorderColor(p.Divider.Alpha(0.45)), style.BorderWidth(0, 0, 1, 0),
								style.Hover(style.Background(p.AccentSoft.Alpha(0.6))),
							).Label(fmt.Sprintf("row %d", baseRowNum+i+1))
							btn.Children(func() {
								ui.Box().Style(style.Width(48), style.Height(24), style.Padding(0, 6), style.Align(style.Center), style.Justify(style.End), style.BorderColor(p.Divider.Alpha(0.55)), style.BorderWidth(0, 1, 0, 0), style.NoShrink(true)).Children(func() {
									ui.Textf("%d", baseRowNum+i+1).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontFeatures("tnum"), style.TextColor(p.TextMuted))
								})
								for ci := 0; ci < colCount; ci++ {
									val := ""
									if ci < len(row) {
										val = row[ci]
									}
									fg := p.Text
									if val == "NULL" {
										fg = p.TextMuted
									}
									ui.Box().Style(style.Width(colW), style.Height(24), style.Padding(0, 8), style.Align(style.Center), style.Justify(style.Start), style.BorderColor(p.Divider.Alpha(0.4)), style.BorderWidth(0, 1, 0, 0), style.Overflow(style.Clip), style.NoShrink(true)).Children(func() {
										ui.Text(val).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(fg), style.SingleLine(true)).Direction(ui.LeftToRight)
									})
								}
							})
							btn.OnClick(uikit.Action(func() {
								m.copyToClipboard(strings.Join(row, "\t"))
								m.toast(i18n.T("t_common_copied"), fmt.Sprintf("#%d", baseRowNum+i+1), "info")
								uikit.MarkScopedUpdate()
							}))
						})
						sqlList.RowHeight(24)
						sqlList.Key("cws-sql-list").Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill))
					})
				})
			},
		).Limits(ui.SplitLimits{FirstMin: 150, FirstMax: 340, SecondMin: 260}).Reset(210).
			Key("cws-sql-split-"+tab.Path).Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill))
	})
}

// =============================================================================
// 4. Per-Tab Scoped Font Specimen Preview (Zero Global Font Registry Retention)
// =============================================================================

func fontSpecimenForeground(dark, secondary bool) color.NRGBA {
	if dark {
		if secondary {
			return color.NRGBA{R: 156, G: 170, B: 192, A: 255}
		}
		return color.NRGBA{R: 216, G: 225, B: 238, A: 255}
	}
	if secondary {
		return color.NRGBA{R: 78, G: 92, B: 115, A: 255}
	}
	return color.NRGBA{R: 24, G: 32, B: 48, A: 255}
}

func (tab *codeEditorTab) lookupFontSpecimen(text string, sizePx float32, dark, secondary bool) (fontSpecimenEntry, bool) {
	if tab == nil || tab.FontInfo == nil || tab.FontSpecimenCache == nil {
		return fontSpecimenEntry{}, false
	}
	key := fontSpecimenKey{
		sha256:    tab.FontInfo.ContentSHA256,
		dark:      dark,
		size10:    int(sizePx*10 + 0.5),
		secondary: secondary,
		text:      text,
	}
	ent, ok := tab.FontSpecimenCache[key]
	return ent, ok
}

func (tab *codeEditorTab) hasFontSpecimenBatch(sampleText string, dark bool) bool {
	for _, sz := range fontSpecimenSizes {
		if _, ok := tab.lookupFontSpecimen(sampleText, sz, dark, false); !ok {
			return false
		}
	}
	for _, rep := range fontRepertoire {
		if _, ok := tab.lookupFontSpecimen(rep.txt, rep.sz, dark, rep.sec); !ok {
			return false
		}
	}
	return true
}

func (tab *codeEditorTab) mergeFontSpecimens(batch map[fontSpecimenKey]fontSpecimenEntry) {
	if tab == nil || len(batch) == 0 {
		return
	}
	if len(tab.FontSpecimenCache) >= 48 {
		// Retain character repertoire entries for current theme and replace old custom sample cache entries.
		next := make(map[fontSpecimenKey]fontSpecimenEntry, 16)
		for k, v := range tab.FontSpecimenCache {
			for _, rep := range fontRepertoire {
				if k.text == rep.txt && k.secondary == rep.sec {
					next[k] = v
					break
				}
			}
		}
		tab.FontSpecimenCache = next
	} else if tab.FontSpecimenCache == nil {
		tab.FontSpecimenCache = make(map[fontSpecimenKey]fontSpecimenEntry, len(batch)+8)
	}
	for k, v := range batch {
		tab.FontSpecimenCache[k] = v
	}
}

func (m *Module) scheduleFontSpecimenRender(tab *codeEditorTab, sampleText string, dark, debounce bool) {
	if tab == nil || tab.FontInfo == nil || tab.FontInfo.ParsedFont == nil {
		return
	}
	if tab.hasFontSpecimenBatch(sampleText, dark) {
		tab.FontSampleQueued = sampleText
		tab.FontRenderRev++
		m.editorRev.Bump()
		return
	}
	includeRep := false
	for _, rep := range fontRepertoire {
		if _, ok := tab.lookupFontSpecimen(rep.txt, rep.sz, dark, rep.sec); !ok {
			includeRep = true
			break
		}
	}
	if !m.shouldRunWorkspaceIOAsync() {
		tab.ensurePreviewRunners().font.Cancel()
		tab.mergeFontSpecimens(renderFontSpecimenBatch(context.Background(), tab.FontInfo, sampleText, dark, includeRep))
		tab.FontSampleQueued = sampleText
		tab.FontRenderRev++
		return
	}

	fi, gen := tab.FontInfo, tab.LoadGen
	launch := func() {
		curText := tab.FontSampleText
		if curText == "" {
			curText = defaultFontSpecimenText
		}
		if tab.hasFontSpecimenBatch(curText, dark) {
			return
		}
		needRep := false
		for _, rep := range fontRepertoire {
			if _, ok := tab.lookupFontSpecimen(rep.txt, rep.sz, dark, rep.sec); !ok {
				needRep = true
				break
			}
		}
		tab.FontSampleQueued = curText
		uistore.RunLatest(&tab.ensurePreviewRunners().font, context.Background(), m.updateUI,
			func(ctx context.Context) map[fontSpecimenKey]fontSpecimenEntry {
				return renderFontSpecimenBatch(ctx, fi, curText, dark, needRep)
			},
			func(batch map[fontSpecimenKey]fontSpecimenEntry) {
				if len(batch) == 0 || tab.LoadGen != gen || tab.FontInfo != fi {
					uikit.MarkScopedUpdate()
					return
				}
				tab.mergeFontSpecimens(batch)
				tab.FontRenderRev++
				m.editorRev.Bump()
			},
		)
	}

	if !debounce {
		if tab.fontSampleTimer != nil {
			tab.fontSampleTimer.Stop()
			tab.fontSampleTimer = nil
		}
		launch()
		return
	}
	if tab.fontSampleTimer != nil {
		tab.fontSampleTimer.Stop()
	}
	tab.fontSampleTimer = time.AfterFunc(90*time.Millisecond, func() {
		m.updateUI(func() {
			if tab.LoadGen == gen && tab.FontInfo == fi && tab.FontSampleText == sampleText {
				tab.fontSampleTimer = nil
				launch()
			}
			uikit.MarkScopedUpdate()
		})
	})
}

func (m *Module) renderFontFilePreview(p uikit.Palette, tab *codeEditorTab) {
	if tab == nil || tab.FontInfo == nil {
		return
	}
	fi := tab.FontInfo
	if tab.FontSampleText == "" {
		tab.FontSampleText = defaultFontSpecimenText
	}
	canRenderGlyphs := fi.ParsedFont != nil && fi.OutlineErr == ""
	if canRenderGlyphs && !tab.hasFontSpecimenBatch(tab.FontSampleText, p.Dark) {
		m.scheduleFontSpecimenRender(tab, tab.FontSampleText, p.Dark, false)
	}
	isDark := p.Dark
	sampleSig := uikit.BindString(&tab.FontSampleText, func(val string) {
		m.scheduleFontSpecimenRender(tab, val, isDark, true)
		if !m.shouldRunWorkspaceIOAsync() {
			m.editorRev.Bump()
		}
	})

	ui.Column().Key("cws-font-prev-"+tab.Path).Style(style.Grow(1), style.MinHeight(0), style.MinWidth(0), style.Width(style.Fill), style.Background(p.Canvas)).Children(func() {
		// Metadata bar
		ui.Row().Unselectable().Style(style.MinHeight(32), style.NoShrink(true), style.Padding(4, 12), style.Gap(6), style.Align(style.Center), style.Wrap(true), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, fi.Format)
			if fi.FullName != "" {
				ui.Text(fi.FullName).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
			}
			if fi.NumGlyphs > 0 {
				uikit.RenderBadge(p, p.Card, p.TextSecondary, i18n.Tf("t_codews_preview_font_glyphs_fmt", i18n.Args{"count": fi.NumGlyphs}))
			}
			if fi.Version != "" {
				uikit.RenderBadge(p, p.Card, p.TextMuted, fi.Version)
			}
			uikit.RenderBadge(p, p.Card, p.TextMuted, uikit.FormatBytes(fi.FileSize))
			ui.Spacer()
			if canRenderGlyphs {
				applyPreset := func(txt string) {
					sampleSig.Set(txt)
				}
				uikit.RenderPillButton(p, "cws-font-pre-en", nil, i18n.T("t_codews_preview_font_preset_en"), false, func() {
					applyPreset(fontPresetEnText)
				})
				uikit.RenderPillButton(p, "cws-font-pre-zh", nil, i18n.T("t_codews_preview_font_preset_zh"), false, func() {
					applyPreset(fontPresetCJKText)
				})
				uikit.RenderPillButton(p, "cws-font-pre-code", nil, i18n.T("t_codews_preview_font_preset_code"), false, func() {
					applyPreset(fontPresetCodeText)
				})
			}
		})

		ui.ScrollView().Selectable().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Padding(16, 20)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(14)).Children(func() {
				if !canRenderGlyphs {
					if fi.OutlineErr != "" {
						ui.Row().Style(style.Padding(10, 12), style.Radius(8), style.Gap(8), style.Align(style.Center), style.Background(p.DangerSoft), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(0.35))).Children(func() {
							ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Danger), style.NoShrink(true))
							ui.Text(fi.OutlineErr).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger), style.Grow(1))
						})
					} else {
						ui.Row().Style(style.Padding(10, 12), style.Radius(8), style.Gap(8), style.Align(style.Center), style.Background(p.WarningSoft), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.35))).Children(func() {
							ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Warning), style.NoShrink(true))
							ui.Text(i18n.T("t_codews_preview_font_woff2_note")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Warning), style.Grow(1))
						})
					}
				} else {
					// Editable custom specimen input (mounted outside DynamicOn so typing never drops cursor focus)
					ui.Row().Style(style.Width(style.Fill), style.Height(30), style.Padding(0, 10), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
						ui.TextInputBase(sampleSig).Placeholder(i18n.T("t_codews_preview_font_sample_ph")).Key("cws-font-sample-inp").Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12)), style.TextColor(p.Text)).Label(i18n.T("t_codews_preview_font_sample_ph"))
					})

					type fontSpecRenderKey struct {
						rev  uint64
						dark bool
					}
					ui.DynamicOn(func() fontSpecRenderKey {
						m.editorRev.Track()
						return fontSpecRenderKey{rev: tab.FontRenderRev, dark: p.Dark}
					}, func(fk fontSpecRenderKey) {
						activeText := tab.FontSampleText
						if _, ready := tab.lookupFontSpecimen(activeText, fontSpecimenSizes[0], fk.dark, false); !ready && tab.FontSampleQueued != "" {
							if _, qReady := tab.lookupFontSpecimen(tab.FontSampleQueued, fontSpecimenSizes[0], fk.dark, false); qReady {
								activeText = tab.FontSampleQueued
							}
						}
						ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
							for _, sz := range fontSpecimenSizes {
								ptSz := sz
								spec, _ := tab.lookupFontSpecimen(activeText, ptSz, fk.dark, false)
								ui.Row().Style(style.Width(style.Fill), style.Padding(8, 12), style.Radius(8), style.Gap(12), style.Align(style.Center), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Overflow(style.Clip)).Children(func() {
									ui.Textf("%dpx", int(ptSz)).Style(style.Width(42), style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true))
									if spec.src != nil {
										uikit.Image(spec.src).Style(style.Width(float32(spec.w)), style.Height(float32(spec.h)))
									}
								})
							}
						})

						// Character repertoire card (pre-rasterized off main thread, zero global font retention)
						ui.Column().Style(style.Width(style.Fill), style.Padding(12, 14), style.Radius(8), style.Gap(6), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Overflow(style.Clip)).Children(func() {
							for _, rep := range fontRepertoire {
								sp, _ := tab.lookupFontSpecimen(rep.txt, rep.sz, fk.dark, rep.sec)
								if sp.src != nil {
									uikit.Image(sp.src).Style(style.Width(float32(sp.w)), style.Height(float32(sp.h)))
								}
							}
						})
					})
				}

				if fi.Designer != "" || fi.Copyright != "" {
					ui.Column().Style(style.Width(style.Fill), style.Padding(10, 12), style.Radius(8), style.Gap(4), style.Background(p.SurfaceSub)).Children(func() {
						if fi.Designer != "" {
							ui.Text(fi.Designer).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
						}
						if fi.Copyright != "" {
							ui.Text(fi.Copyright).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
						}
					})
				}
			})
		})
	})
}

// =============================================================================
// 5. Universal Binary Hex, Magic & PDF Metadata Inspector
// =============================================================================

func (m *Module) loadBinaryHexPageAsync(tab *codeEditorTab, offset int64) {
	if tab == nil || strings.TrimSpace(tab.Path) == "" {
		return
	}
	tab.HexGen++
	gen := tab.HexGen
	filePath := tab.Path
	if !m.shouldRunWorkspaceIOAsync() {
		if hp, err := codews.ReadBinaryHexPage(filePath, offset, codews.DefaultHexPageSize); err == nil {
			tab.HexPage = &hp
		}
		tab.HexLoading = false
		m.editorRev.Bump()
		return
	}
	tab.HexLoading = true
	m.editorRev.Bump()
	go func() {
		hp, err := codews.ReadBinaryHexPage(filePath, offset, codews.DefaultHexPageSize)
		m.updateUI(func() {
			if tab.HexGen != gen {
				uikit.MarkScopedUpdate()
				return
			}
			tab.HexLoading = false
			if err == nil {
				tab.HexPage = &hp
			}
			m.editorRev.Bump()
		})
	}()
}

func (m *Module) computeBinaryTabSHA256Async(tab *codeEditorTab) {
	if tab == nil || tab.HexHashing || strings.TrimSpace(tab.Path) == "" {
		return
	}
	tab.HexHashing = true
	filePath := tab.Path
	m.editorRev.Bump()
	type hashResult struct {
		sum string
		err error
	}
	work := func(ctx context.Context) hashResult {
		sum, err := codews.ComputeFileSHA256Context(ctx, filePath)
		return hashResult{sum, err}
	}
	apply := func(result hashResult) {
		tab.HexHashing = false
		if result.err != nil {
			m.toast("SHA-256", result.err.Error(), "error")
		} else {
			tab.HexSHA256 = result.sum
		}
		m.editorRev.Bump()
	}
	if !m.shouldRunWorkspaceIOAsync() {
		apply(work(context.Background()))
		return
	}
	uistore.RunLatest(&tab.ensurePreviewRunners().hash, context.Background(), m.updateUI, work, apply)
}

func (m *Module) renderBinaryHexPreview(p uikit.Palette, tab *codeEditorTab) {
	if tab == nil {
		return
	}
	hp := tab.HexPage
	if hp == nil {
		ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(8), style.Padding(20)).Children(func() {
			ui.Icon(uikit.IconHex).Style(uikit.SizeAttr(24, 24), style.TextColor(p.TextMuted))
			ui.Text(i18n.T("t_codews_file_binary")).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.Text))
			uikit.RenderPillButton(p, "cws-bin-dir", uikit.IconFolder, i18n.T("t_codews_menu_reveal_dir"), false, func() {
				_ = registry.OpenInExplorer(tab.Path)
				uikit.MarkScopedUpdate()
			})
		})
		return
	}

	ui.Column().Key("cws-hex-prev-"+tab.Path).Style(style.Grow(1), style.MinHeight(0), style.MinWidth(0), style.Width(style.Fill), style.Background(p.Canvas)).Children(func() {
		// Top info, SHA-256 & paging bar
		ui.Row().Unselectable().Style(style.MinHeight(32), style.NoShrink(true), style.Padding(3, 10), style.Gap(6), style.Align(style.Center), style.Wrap(true), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, hp.MagicDesc)
			uikit.RenderBadge(p, p.Card, p.TextMuted, uikit.FormatBytes(hp.TotalSize))
			if hp.TotalSize > 0 {
				endOff := hp.Offset + int64(len(hp.Data))
				uikit.RenderBadge(p, p.Card, p.TextSecondary, i18n.Tf("t_codews_preview_hex_range_fmt", i18n.Args{
					"start": fmt.Sprintf("0x%X", hp.Offset),
					"end":   fmt.Sprintf("0x%X", endOff),
				}))
			}
			ui.Spacer()
			if tab.HexSHA256 != "" {
				shortHash := tab.HexSHA256
				if len(shortHash) > 16 {
					shortHash = shortHash[:16] + "…"
				}
				uikit.RenderPillButton(p, "cws-hex-copy-sha", uikit.IconCopy, "SHA256 "+shortHash, false, func() {
					m.copyToClipboard(tab.HexSHA256)
					m.toast(i18n.T("t_common_copied"), "SHA-256", "info")
					uikit.MarkScopedUpdate()
				})
			} else {
				lbl := i18n.T("t_codews_preview_hex_sha256")
				if tab.HexHashing {
					lbl = i18n.T("t_codews_preview_hex_hashing")
				}
				uikit.RenderPillButton(p, "cws-hex-sha", uikit.IconHex, lbl, false, func() {
					m.computeBinaryTabSHA256Async(tab)
				})
			}
			if hp.TotalSize > int64(codews.DefaultHexPageSize) {
				uikit.RenderPillButton(p, "cws-hex-prev-pg", nil, i18n.T("t_codews_preview_prev_page"), false, func() {
					if hp.Offset > 0 {
						m.loadBinaryHexPageAsync(tab, max(int64(0), hp.Offset-int64(codews.DefaultHexPageSize)))
					}
				})
				uikit.RenderPillButton(p, "cws-hex-next-pg", nil, i18n.T("t_codews_preview_next_page"), false, func() {
					next := hp.Offset + int64(codews.DefaultHexPageSize)
					if next < hp.TotalSize {
						m.loadBinaryHexPageAsync(tab, next)
					}
				})
			}
			uikit.RenderPillButton(p, "cws-bin-dir", uikit.IconFolder, i18n.T("t_codews_menu_reveal_dir"), false, func() {
				_ = registry.OpenInExplorer(tab.Path)
				uikit.MarkScopedUpdate()
			})
		})

		// Lightweight PDF metadata banner if applicable
		if hp.PDFMeta != nil {
			pm := hp.PDFMeta
			ui.Row().Selectable().Style(style.Padding(6, 12), style.Gap(8), style.Align(style.Center), style.Wrap(true), style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0), style.NoShrink(true)).Children(func() {
				uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, i18n.Tf("t_codews_preview_pdf_meta_fmt", i18n.Args{"ver": firstNonEmpty(pm.Version, "1.x"), "pages": pm.PageCount}))
				if pm.Title != "" {
					ui.Text(pm.Title).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
				}
				if pm.Author != "" {
					ui.Text(pm.Author).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
				}
				if pm.Creator != "" {
					ui.Text(pm.Creator).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
				}
			})
		}

		if len(hp.Data) == 0 {
			ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				ui.Text(i18n.T("t_codews_preview_binary_empty")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
			})
			return
		}

		// Column header for 16-byte Hex + ASCII grid
		ui.Row().Unselectable().Style(style.Height(22), style.NoShrink(true), style.Padding(0, 12), style.Gap(16), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Direction(ui.LeftToRight).Children(func() {
			ui.Text("OFFSET  ").Style(style.Width(72), style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(700))), style.TextColor(p.TextMuted), style.NoShrink(true))
			ui.Text("00 01 02 03 04 05 06 07  08 09 0A 0B 0C 0D 0E 0F").Style(style.Width(350), style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(700))), style.TextColor(p.TextMuted), style.NoShrink(true))
			ui.Text("ASCII").Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(700))), style.TextColor(p.TextMuted), style.NoShrink(true))
		})

		rowCount := (len(hp.Data) + codews.HexBytesPerRow - 1) / codews.HexBytesPerRow
		rowIndices := make([]int, rowCount)
		for i := range rowIndices {
			rowIndices[i] = i
		}
		hexList := ui.List(func() []int { return rowIndices }, func(i int) int { return i }, func(i int, _ ui.ListRow) {
			start := i * codews.HexBytesPerRow
			end := min(start+codews.HexBytesPerRow, len(hp.Data))
			addr, hexStr, asciiStr := codews.FormatHexRow(hp.Offset+int64(start), hp.Data[start:end])
			bg := style.Transparent
			if i%2 == 1 {
				bg = p.SurfaceSub.Alpha(0.35)
			}
			ui.Row().Key(fmt.Sprintf("hex-%d-%d", hp.Offset, i)).Selectable().Style(
				style.Height(20), style.Width(style.Fill), style.Padding(0, 12), style.Gap(16),
				style.Align(style.Center), style.Background(bg),
			).Direction(ui.LeftToRight).Children(func() {
				ui.Text(addr).Style(style.Width(72), style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontFeatures("tnum"), style.TextColor(p.Accent), style.NoShrink(true), style.SingleLine(true))
				ui.Text(hexStr).Style(style.Width(350), style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontFeatures("tnum"), style.TextColor(p.Text), style.NoShrink(true), style.SingleLine(true))
				ui.Text(asciiStr).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.TextSecondary), style.NoShrink(true), style.SingleLine(true))
			})
		})
		hexList.RowHeight(20)
		hexList.Key("cws-hex-list").Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill))
	})
}
