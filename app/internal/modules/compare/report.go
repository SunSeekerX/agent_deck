package compare

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"
)

// ReportFormat selects the output encoding of comparison reports.
type ReportFormat string

const (
	ReportHTML  ReportFormat = "html"
	ReportText  ReportFormat = "text"
	ReportPatch ReportFormat = "patch"
	ReportJSON  ReportFormat = "json"
	ReportCSV   ReportFormat = "csv"
)

// ReportOptions controls report layout and filtering.
type ReportOptions struct {
	Format       ReportFormat `json:"format"`
	Title        string       `json:"title"`
	OnlyDiffs    bool         `json:"onlyDiffs"`
	ContextLines int          `json:"contextLines"`
	LeftLabel    string       `json:"leftLabel"`
	RightLabel   string       `json:"rightLabel"`
}

const reportHTMLCSS = `<style>
:root{color-scheme:light dark;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;font-size:13px;}
body{margin:0;padding:24px;background:#f5f7fa;color:#111827;}
@media(prefers-color-scheme:dark){body{background:#0e121a;color:#e5e7eb;} .card{background:#151b27;border-color:#263042;} th{background:#1b2333;} td,th{border-color:#263042;} .st-diff{background:rgba(239,68,68,.16);} .st-left{background:rgba(16,185,129,.16);} .st-right{background:rgba(59,130,246,.16);} .st-unimp{background:rgba(148,163,184,.16);}}
.card{background:#fff;border:1px solid #dce3ed;border-radius:10px;padding:18px;max-width:1600px;margin:0 auto;}
h1{margin:0 0 8px;font-size:18px;} .meta{color:#64748b;margin-bottom:14px;font-size:12px;}
table{width:100%;border-collapse:collapse;font-family:ui-monospace,SFMono-Regular,Consolas,monospace;font-size:12px;}
th,td{border:1px solid #e2e8f0;padding:4px 8px;text-align:left;vertical-align:top;white-space:pre-wrap;word-break:break-word;}
th{background:#f1f5f9;font-weight:600;}
.ln{width:46px;color:#94a3b8;text-align:right;user-select:none;}
.st-diff{background:#fee2e2;} .st-left{background:#dcfce7;} .st-right{background:#dbeafe;} .st-unimp{background:#f1f5f9;}
.hl{background:rgba(239,68,68,.32);border-radius:2px;padding:0 1px;}
</style>`

// GenerateFolderReport builds an HTML, Text, CSV, or JSON report for Folder Compare.
func GenerateFolderReport(res *FolderCompareResult, opts ReportOptions) string {
	if opts.Format == ReportPatch {
		return ""
	}
	if res == nil {
		return ""
	}
	title := firstNonEmptyStr(opts.Title, "Folder Compare Report")
	switch opts.Format {
	case ReportJSON:
		clone := *res
		if opts.OnlyDiffs {
			clone.Flat = nil
			clone.Roots = nil
			for _, n := range res.Flat {
				if n.Status == StatusSame {
					continue
				}
				row := *n
				row.Children = nil
				clone.Flat = append(clone.Flat, &row)
			}
		}
		b, _ := json.MarshalIndent(&clone, "", "  ")
		return string(b)
	case ReportCSV:
		var b strings.Builder
		w := csv.NewWriter(&b)
		_ = w.Write([]string{"Path", "Type", "Status", "LeftSize", "LeftModTime", "RightSize", "RightModTime", "Detail"})
		for _, n := range res.Flat {
			if opts.OnlyDiffs && n.Status == StatusSame {
				continue
			}
			kind := "file"
			if n.IsDir {
				kind = "dir"
			}
			ls, lt, rs, rt := "", "", "", ""
			if n.Left != nil {
				ls = fmt.Sprintf("%d", n.Left.Size)
				lt = n.Left.ModTime.Format("2006-01-02 15:04:05")
			}
			if n.Right != nil {
				rs = fmt.Sprintf("%d", n.Right.Size)
				rt = n.Right.ModTime.Format("2006-01-02 15:04:05")
			}
			_ = w.Write([]string{n.RelPath, kind, string(n.Status), ls, lt, rs, rt, n.Detail})
		}
		w.Flush()
		return b.String()
	case ReportText:
		var b strings.Builder
		fmt.Fprintf(&b, "%s\nGenerated: %s\nLeft:  %s\nRight: %s\n", title, time.Now().Format("2006-01-02 15:04:05"), res.LeftLabel, res.RightLabel)
		fmt.Fprintf(&b, "Summary: total=%d same=%d diff=%d left_only=%d right_only=%d\n\n",
			res.Stats.TotalFiles, res.Stats.SameFiles, res.Stats.DiffFiles, res.Stats.LeftOnlyFiles, res.Stats.RightOnlyFiles)
		for _, n := range res.Flat {
			if opts.OnlyDiffs && n.Status == StatusSame {
				continue
			}
			fmt.Fprintf(&b, "%-12s %s", string(n.Status), n.RelPath)
			if n.Detail != "" {
				fmt.Fprintf(&b, " (%s)", n.Detail)
			}
			b.WriteByte('\n')
		}
		return b.String()
	default: // ReportHTML
		var b strings.Builder
		fmt.Fprintf(&b, "<!doctype html><html><head><meta charset=\"utf-8\"><title>%s</title>%s</head><body><div class=\"card\">", html.EscapeString(title), reportHTMLCSS)
		fmt.Fprintf(&b, "<h1>%s</h1><div class=\"meta\">Left: %s &nbsp;|&nbsp; Right: %s &nbsp;|&nbsp; Files: %d (Same %d, Diff %d, Left-Only %d, Right-Only %d)</div>",
			html.EscapeString(title), html.EscapeString(res.LeftLabel), html.EscapeString(res.RightLabel),
			res.Stats.TotalFiles, res.Stats.SameFiles, res.Stats.DiffFiles, res.Stats.LeftOnlyFiles, res.Stats.RightOnlyFiles)
		b.WriteString("<table><thead><tr><th>Path</th><th>Status</th><th>Left Size</th><th>Right Size</th><th>Detail</th></tr></thead><tbody>")
		for _, n := range res.Flat {
			if opts.OnlyDiffs && n.Status == StatusSame {
				continue
			}
			cls := statusHTMLClass(n.Status)
			ls, rs := "-", "-"
			if n.Left != nil && !n.IsDir {
				ls = fmt.Sprintf("%d B", n.Left.Size)
			}
			if n.Right != nil && !n.IsDir {
				rs = fmt.Sprintf("%d B", n.Right.Size)
			}
			fmt.Fprintf(&b, "<tr class=\"%s\"><td>%s%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>",
				cls, strings.Repeat("&nbsp;&nbsp;", n.Depth), html.EscapeString(n.Name), html.EscapeString(string(n.Status)), ls, rs, html.EscapeString(n.Detail))
		}
		b.WriteString("</tbody></table></div></body></html>")
		return b.String()
	}
}

// GenerateTextReport builds an HTML Side-by-Side, Plain Text, Unified Patch, or JSON report for Text Compare.
func GenerateTextReport(res *TextDiffResult, leftText, rightText string, opts ReportOptions) string {
	if opts.Format == ReportPatch {
		return GenerateUnifiedPatch(opts.LeftLabel, opts.RightLabel, leftText, rightText, opts.ContextLines)
	}
	if res == nil {
		return ""
	}
	if opts.Format == ReportCSV {
		var b strings.Builder
		w := csv.NewWriter(&b)
		_ = w.Write([]string{"LeftLine", "Left", "Status", "RightLine", "Right"})
		for _, row := range res.Rows {
			if !opts.OnlyDiffs || row.Status != StatusSame {
				_ = w.Write([]string{strconv.Itoa(row.LeftLineNum), row.LeftText, string(row.Status), strconv.Itoa(row.RightLineNum), row.RightText})
			}
		}
		w.Flush()
		return b.String()
	}
	title := firstNonEmptyStr(opts.Title, "Text Compare Report")
	switch opts.Format {
	case ReportJSON:
		clone := *res
		if opts.OnlyDiffs {
			clone.Rows = nil
			for _, row := range res.Rows {
				if row.Status != StatusSame {
					clone.Rows = append(clone.Rows, row)
				}
			}
		}
		b, _ := json.MarshalIndent(&clone, "", "  ")
		return string(b)
	case ReportText:
		var b strings.Builder
		fmt.Fprintf(&b, "%s\nLeft:  %s\nRight: %s\n", title, opts.LeftLabel, opts.RightLabel)
		fmt.Fprintf(&b, "Stats: same=%d important_diff=%d unimportant=%d added=%d deleted=%d\n\n",
			res.Stats.SameLines, res.Stats.ImportantDiffs, res.Stats.UnimportantDiffs, res.Stats.AddedLines, res.Stats.DeletedLines)
		for _, row := range res.Rows {
			if opts.OnlyDiffs && row.Status == StatusSame {
				continue
			}
			mark := " "
			switch row.Status {
			case StatusDiff:
				mark = "!"
			case StatusLeftOnly:
				mark = "-"
			case StatusRightOnly:
				mark = "+"
			case StatusUnimportant:
				mark = "~"
			}
			fmt.Fprintf(&b, "%s %4d | %-60s || %4d | %s\n", mark, row.LeftLineNum, row.LeftText, row.RightLineNum, row.RightText)
		}
		return b.String()
	default: // ReportHTML
		var b strings.Builder
		fmt.Fprintf(&b, "<!doctype html><html><head><meta charset=\"utf-8\"><title>%s</title>%s</head><body><div class=\"card\">", html.EscapeString(title), reportHTMLCSS)
		fmt.Fprintf(&b, "<h1>%s</h1><div class=\"meta\">Left: %s &nbsp;|&nbsp; Right: %s &nbsp;|&nbsp; Same %d · Important Diffs %d · Unimportant %d · Hunks %d</div>",
			html.EscapeString(title), html.EscapeString(opts.LeftLabel), html.EscapeString(opts.RightLabel),
			res.Stats.SameLines, res.Stats.ImportantDiffs, res.Stats.UnimportantDiffs, res.Stats.HunkCount)
		b.WriteString("<table><thead><tr><th class=\"ln\">L#</th><th>Left</th><th class=\"ln\">R#</th><th>Right</th></tr></thead><tbody>")
		for _, row := range res.Rows {
			if opts.OnlyDiffs && row.Status == StatusSame {
				continue
			}
			cls := statusHTMLClass(row.Status)
			lNum, rNum := "", ""
			if row.LeftLineNum > 0 {
				lNum = fmt.Sprintf("%d", row.LeftLineNum)
			}
			if row.RightLineNum > 0 {
				rNum = fmt.Sprintf("%d", row.RightLineNum)
			}
			fmt.Fprintf(&b, "<tr class=\"%s\"><td class=\"ln\">%s</td><td>%s</td><td class=\"ln\">%s</td><td>%s</td></tr>",
				cls, lNum, renderHTMLWithSpans(row.LeftText, row.LeftSpans), rNum, renderHTMLWithSpans(row.RightText, row.RightSpans))
		}
		b.WriteString("</tbody></table></div></body></html>")
		return b.String()
	}
}

// GenerateTableReport exports a Table Compare result to HTML, Text, CSV, or JSON.
func GenerateTableReport(res *TableCompareResult, opts ReportOptions) string {
	if opts.Format == ReportPatch {
		return ""
	}
	if res == nil {
		return ""
	}
	title := firstNonEmptyStr(opts.Title, "Table Compare Report")
	switch opts.Format {
	case ReportJSON:
		clone := *res
		if opts.OnlyDiffs {
			clone.Rows = nil
			for _, row := range res.Rows {
				if row.Status != StatusSame {
					clone.Rows = append(clone.Rows, row)
				}
			}
		}
		b, _ := json.MarshalIndent(&clone, "", "  ")
		return string(b)
	case ReportCSV:
		var b strings.Builder
		w := csv.NewWriter(&b)
		hdr := append([]string{"Row", "Status"}, res.Headers...)
		_ = w.Write(hdr)
		for _, r := range res.Rows {
			if opts.OnlyDiffs && r.Status == StatusSame {
				continue
			}
			rec := []string{fmt.Sprintf("%d", r.RowIndex+1), string(r.Status)}
			for _, c := range r.Cells {
				if c.Left == c.Right {
					rec = append(rec, c.Left)
				} else {
					rec = append(rec, c.Left+" -> "+c.Right)
				}
			}
			_ = w.Write(rec)
		}
		w.Flush()
		return b.String()
	case ReportText:
		var b strings.Builder
		fmt.Fprintf(&b, "%s\nTotal=%d Same=%d Diff=%d LeftOnly=%d RightOnly=%d\n\n",
			title, res.Stats.TotalRows, res.Stats.SameRows, res.Stats.DiffRows, res.Stats.LeftOnlyRows, res.Stats.RightOnlyRows)
		for _, r := range res.Rows {
			if opts.OnlyDiffs && r.Status == StatusSame {
				continue
			}
			var parts []string
			for _, c := range r.Cells {
				if c.Left == c.Right {
					parts = append(parts, c.Left)
				} else {
					parts = append(parts, fmt.Sprintf("[%s != %s]", c.Left, c.Right))
				}
			}
			fmt.Fprintf(&b, "#%d (%s): %s\n", r.RowIndex+1, r.Status, strings.Join(parts, " | "))
		}
		return b.String()
	default:
		var b strings.Builder
		fmt.Fprintf(&b, "<!doctype html><html><head><meta charset=\"utf-8\"><title>%s</title>%s</head><body><div class=\"card\">", html.EscapeString(title), reportHTMLCSS)
		fmt.Fprintf(&b, "<h1>%s</h1><div class=\"meta\">Rows: %d (Same %d, Diff %d, LeftOnly %d, RightOnly %d)</div><table><thead><tr><th>#</th><th>Status</th>",
			html.EscapeString(title), res.Stats.TotalRows, res.Stats.SameRows, res.Stats.DiffRows, res.Stats.LeftOnlyRows, res.Stats.RightOnlyRows)
		for _, h := range res.Headers {
			fmt.Fprintf(&b, "<th>%s</th>", html.EscapeString(h))
		}
		b.WriteString("</tr></thead><tbody>")
		for _, r := range res.Rows {
			if opts.OnlyDiffs && r.Status == StatusSame {
				continue
			}
			fmt.Fprintf(&b, "<tr class=\"%s\"><td>%d</td><td>%s</td>", statusHTMLClass(r.Status), r.RowIndex+1, html.EscapeString(string(r.Status)))
			for _, c := range r.Cells {
				if c.Left == c.Right {
					fmt.Fprintf(&b, "<td>%s</td>", html.EscapeString(c.Left))
				} else {
					fmt.Fprintf(&b, "<td class=\"st-diff\">%s &rarr; %s</td>", html.EscapeString(c.Left), html.EscapeString(c.Right))
				}
			}
			b.WriteString("</tr>")
		}
		b.WriteString("</tbody></table></div></body></html>")
		return b.String()
	}
}

// GenerateHexReport exports a Hex Compare result to HTML, Text, or JSON.
func GenerateHexReport(res *HexCompareResult, opts ReportOptions) string {
	if res == nil {
		return ""
	}
	title := firstNonEmptyStr(opts.Title, "Hex Compare Report")
	if opts.Format == ReportPatch {
		return ""
	}
	if opts.Format == ReportJSON || opts.Format == ReportCSV {
		var b strings.Builder
		indices := res.Indices
		if opts.OnlyDiffs {
			indices = res.DiffRowIdxs
		}
		if opts.Format == ReportJSON {
			stats, _ := json.Marshal(res.Stats)
			b.WriteString("{\"stats\":")
			b.Write(stats)
			b.WriteString(",\"rows\":[")
			for n, i := range indices {
				if n > 0 {
					b.WriteByte(',')
				}
				row := res.RowAt(i)
				lo, lh, _ := FormatHexRowText(row, true, res.BytesPerLine, 1)
				ro, rh, _ := FormatHexRowText(row, false, res.BytesPerLine, 1)
				raw, _ := json.Marshal([]string{lo, lh, ro, rh})
				b.Write(raw)
			}
			b.WriteString("]}")
			return b.String()
		}
		w := csv.NewWriter(&b)
		_ = w.Write([]string{"LeftOffset", "LeftHex", "RightOffset", "RightHex"})
		for _, i := range indices {
			row := res.RowAt(i)
			lo, lh, _ := FormatHexRowText(row, true, res.BytesPerLine, 1)
			ro, rh, _ := FormatHexRowText(row, false, res.BytesPerLine, 1)
			_ = w.Write([]string{lo, lh, ro, rh})
		}
		w.Flush()
		return b.String()
	}
	if opts.Format == ReportText {
		var b strings.Builder
		fmt.Fprintf(&b, "%s\nLeft CRC32=%s (%d B) | Right CRC32=%s (%d B)\nDiff Bytes=%d\n\n",
			title, res.LeftChecksum.CRC32, res.Stats.LeftSize, res.RightChecksum.CRC32, res.Stats.RightSize, res.Stats.DiffBytes)
		limit := res.Stats.TotalRows
		for i := 0; i < limit; i++ {
			row := res.RowAt(i)
			if opts.OnlyDiffs && !row.HasDiff {
				continue
			}
			lo, lh, la := FormatHexRowText(row, true, res.BytesPerLine, 1)
			ro, rh, ra := FormatHexRowText(row, false, res.BytesPerLine, 1)
			fmt.Fprintf(&b, "%s  %s  %s  ||  %s  %s  %s\n", lo, lh, la, ro, rh, ra)
		}
		return b.String()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "<!doctype html><html><head><meta charset=\"utf-8\"><title>%s</title>%s</head><body><div class=\"card\">", html.EscapeString(title), reportHTMLCSS)
	fmt.Fprintf(&b, "<h1>%s</h1><div class=\"meta\">Left: %d B (CRC %s) | Right: %d B (CRC %s) | Diff Bytes: %d</div>",
		html.EscapeString(title), res.Stats.LeftSize, res.LeftChecksum.CRC32, res.Stats.RightSize, res.RightChecksum.CRC32, res.Stats.DiffBytes)
	b.WriteString("<table><thead><tr><th>Offset</th><th>Left Hex</th><th>ASCII</th><th>Offset</th><th>Right Hex</th><th>ASCII</th></tr></thead><tbody>")
	limit := res.Stats.TotalRows
	for i := 0; i < limit; i++ {
		row := res.RowAt(i)
		if opts.OnlyDiffs && !row.HasDiff {
			continue
		}
		cls := ""
		if row.HasDiff {
			cls = "st-diff"
		}
		lo, lh, la := FormatHexRowText(row, true, res.BytesPerLine, 1)
		ro, rh, ra := FormatHexRowText(row, false, res.BytesPerLine, 1)
		fmt.Fprintf(&b, "<tr class=\"%s\"><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>",
			cls, lo, html.EscapeString(lh), html.EscapeString(la), ro, html.EscapeString(rh), html.EscapeString(ra))
	}
	b.WriteString("</tbody></table></div></body></html>")
	return b.String()
}

// GenerateStructuredReport exports MP3 / Version / Registry comparisons to HTML, Text, CSV, or JSON.
func GenerateStructuredReport(res *StructuredCompareResult, opts ReportOptions) string {
	if opts.Format == ReportPatch {
		return ""
	}
	if res == nil {
		return ""
	}
	title := firstNonEmptyStr(opts.Title, fmt.Sprintf("%s Compare Report", strings.ToUpper(string(res.Kind))))
	switch opts.Format {
	case ReportJSON:
		clone := *res
		if opts.OnlyDiffs {
			clone.Rows = nil
			for _, row := range res.Rows {
				if row.Status != StatusSame {
					clone.Rows = append(clone.Rows, row)
				}
			}
		}
		b, _ := json.MarshalIndent(&clone, "", "  ")
		return string(b)
	case ReportCSV:
		var b strings.Builder
		w := csv.NewWriter(&b)
		_ = w.Write([]string{"Group", "Key", "Type", "Status", "Left", "Right"})
		for _, r := range res.Rows {
			if opts.OnlyDiffs && r.Status == StatusSame {
				continue
			}
			_ = w.Write([]string{r.Group, r.Key, r.ValueTyp, string(r.Status), r.Left, r.Right})
		}
		w.Flush()
		return b.String()
	case ReportText:
		var b strings.Builder
		fmt.Fprintf(&b, "%s\nLeft:  %s\nRight: %s\nSame=%d Diff=%d LeftOnly=%d RightOnly=%d\n\n",
			title, res.LeftLabel, res.RightLabel, res.SameCount, res.DiffCount, res.LeftOnly, res.RightOnly)
		for _, r := range res.Rows {
			if opts.OnlyDiffs && r.Status == StatusSame {
				continue
			}
			fmt.Fprintf(&b, "[%s] %s (%s): %q vs %q\n", r.Group, r.Key, r.Status, r.Left, r.Right)
		}
		return b.String()
	default:
		var b strings.Builder
		fmt.Fprintf(&b, "<!doctype html><html><head><meta charset=\"utf-8\"><title>%s</title>%s</head><body><div class=\"card\">", html.EscapeString(title), reportHTMLCSS)
		fmt.Fprintf(&b, "<h1>%s</h1><div class=\"meta\">Left: %s | Right: %s | Same %d · Diff %d · LeftOnly %d · RightOnly %d</div>",
			html.EscapeString(title), html.EscapeString(res.LeftLabel), html.EscapeString(res.RightLabel),
			res.SameCount, res.DiffCount, res.LeftOnly, res.RightOnly)
		b.WriteString("<table><thead><tr><th>Group</th><th>Field</th><th>Type</th><th>Left</th><th>Right</th></tr></thead><tbody>")
		for _, r := range res.Rows {
			if opts.OnlyDiffs && r.Status == StatusSame {
				continue
			}
			fmt.Fprintf(&b, "<tr class=\"%s\"><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>",
				statusHTMLClass(r.Status), html.EscapeString(r.Group), html.EscapeString(r.Key), html.EscapeString(r.ValueTyp), html.EscapeString(r.Left), html.EscapeString(r.Right))
		}
		b.WriteString("</tbody></table></div></body></html>")
		return b.String()
	}
}

func statusHTMLClass(st DiffStatus) string {
	switch st {
	case StatusDiff, StatusConflict, StatusLeftNewer, StatusRightNewer:
		return "st-diff"
	case StatusLeftOnly, StatusLeftChanged:
		return "st-left"
	case StatusRightOnly, StatusRightChanged:
		return "st-right"
	case StatusUnimportant:
		return "st-unimp"
	default:
		return ""
	}
}

func renderHTMLWithSpans(text string, spans []InlineSpan) string {
	if len(spans) == 0 {
		return html.EscapeString(text)
	}
	var b strings.Builder
	pos := 0
	for _, sp := range spans {
		s := clampInt(sp.Start, pos, len(text))
		e := clampInt(sp.End, s, len(text))
		if s > pos {
			b.WriteString(html.EscapeString(text[pos:s]))
		}
		if e > s {
			b.WriteString(`<span class="hl">`)
			b.WriteString(html.EscapeString(text[s:e]))
			b.WriteString(`</span>`)
		}
		pos = e
	}
	if pos < len(text) {
		b.WriteString(html.EscapeString(text[pos:]))
	}
	return b.String()
}
