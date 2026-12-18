package compare

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// TableDataset represents a parsed CSV/TSV/JSON/XLSX table.
type TableDataset struct {
	Encoding   string
	EOL        LineEndingStyle
	NoFinalEOL bool
	Headerless bool
	Lossy      bool
	Headers    []string   `json:"headers"`
	Rows       [][]string `json:"rows"`
	Sheets     []string   `json:"sheets,omitempty"`
	SheetName  string     `json:"sheetName,omitempty"`
	Delimiter  rune       `json:"delimiter"`
	Format     string     `json:"format"` // csv | tsv | xlsx | json
}

// TableCellDiff holds the aligned left/right values and diff status of one cell.
type TableCellDiff struct {
	ColIndex int        `json:"colIndex"`
	Left     string     `json:"left"`
	Right    string     `json:"right"`
	Status   DiffStatus `json:"status"` // same | diff | unimportant | left_only | right_only
}

// TableRowDiff holds one aligned row in Table Compare.
type TableRowDiff struct {
	layout        *tableLayout
	RowIndex      int             `json:"rowIndex"`
	LeftRowNum    int             `json:"leftRowNum"`  // 1-based, 0 if missing
	RightRowNum   int             `json:"rightRowNum"` // 1-based, 0 if missing
	KeyValue      string          `json:"keyValue,omitempty"`
	Status        DiffStatus      `json:"status"`
	Cells         []TableCellDiff `json:"cells"`
	ImportantDiff bool            `json:"importantDiff"`
}

// TableCompareStats aggregates table comparison counts.
type TableCompareStats struct {
	TotalRows       int `json:"totalRows"`
	SameRows        int `json:"sameRows"`
	DiffRows        int `json:"diffRows"`
	UnimportantRows int `json:"unimportantRows"`
	LeftOnlyRows    int `json:"leftOnlyRows"`
	RightOnlyRows   int `json:"rightOnlyRows"`
	DiffCells       int `json:"diffCells"`
	ColumnCount     int `json:"columnCount"`
}

// TableCompareResult holds the full aligned comparison of two tabular datasets.
type TableCompareResult struct {
	Headers     []string          `json:"headers"`
	Columns     []ColumnRule      `json:"columns"`
	LeftSheets  []string          `json:"leftSheets,omitempty"`
	RightSheets []string          `json:"rightSheets,omitempty"`
	Rows        []TableRowDiff    `json:"rows"`
	Stats       TableCompareStats `json:"stats"`
}

// LoadTableDataset parses CSV, TSV, JSON array-of-objects, or Excel .xlsx bytes into a TableDataset.
func LoadTableDataset(filename string, raw []byte, rules TableRuleConfig, sheetName string) (TableDataset, error) {
	low := strings.ToLower(strings.TrimSpace(filename))
	if strings.HasSuffix(low, ".xlsx") {
		return parseXLSXBytes(raw, sheetName, rules.HasHeader)
	}
	text, encoding := DecodeTextWithEncoding(raw, "auto")
	trimmed := strings.TrimSpace(text)
	if strings.HasSuffix(low, ".json") || (strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]")) {
		if ds, err := parseJSONTable(trimmed); err == nil {
			return ds, nil
		} else if strings.HasSuffix(low, ".json") {
			return TableDataset{}, err
		}
	}
	delim := rules.Delimiter
	if delim == 0 {
		if strings.HasSuffix(low, ".tsv") {
			delim = '\t'
		} else {
			delim = detectCSVDelimiter(text)
		}
	}
	r := csv.NewReader(strings.NewReader(text))
	r.Comma = delim
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	records, err := r.ReadAll()
	if err != nil {
		return TableDataset{}, err
	}
	ds := TableDataset{
		Encoding: encoding, EOL: DetectLineEnding(text), NoFinalEOL: !endsLine(text), Headerless: !rules.HasHeader, Lossy: !bytes.Equal(EncodeTextWithEncoding(text, encoding), raw),
		Delimiter: delim,
		Format:    "csv",
	}
	if delim == '\t' {
		ds.Format = "tsv"
	}
	if len(records) == 0 {
		return ds, nil
	}
	maxCols := 0
	for _, rec := range records {
		if len(rec) > maxCols {
			maxCols = len(rec)
		}
	}
	if rules.HasHeader {
		ds.Headers = padRow(records[0], maxCols)
		for _, rec := range records[1:] {
			ds.Rows = append(ds.Rows, padRow(rec, maxCols))
		}
	} else {
		ds.Headers = make([]string, maxCols)
		for i := 0; i < maxCols; i++ {
			ds.Headers[i] = fmt.Sprintf("Col %d", i+1)
		}
		for _, rec := range records {
			ds.Rows = append(ds.Rows, padRow(rec, maxCols))
		}
	}
	return ds, nil
}

// EncodeTableCSV serializes a TableDataset back to CSV/TSV text for saving edited tables.
func EncodeTableCSV(ds TableDataset) string {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if ds.Delimiter != 0 {
		w.Comma = ds.Delimiter
	}
	if len(ds.Headers) > 0 && !ds.Headerless {
		_ = w.Write(ds.Headers)
	}
	for _, row := range ds.Rows {
		_ = w.Write(row)
	}
	w.Flush()
	return buf.String()
}

func padRow(r []string, cols int) []string {
	if len(r) >= cols {
		return append([]string(nil), r...)
	}
	out := make([]string, cols)
	copy(out, r)
	return out
}

func detectCSVDelimiter(text string) rune {
	firstLine := text
	if nl := strings.IndexAny(text, "\r\n"); nl >= 0 {
		firstLine = text[:nl]
	}
	candidates := []rune{',', '\t', ';', '|'}
	best := ','
	bestCount := 0
	for _, c := range candidates {
		cnt := strings.Count(firstLine, string(c))
		if cnt > bestCount {
			bestCount = cnt
			best = c
		}
	}
	return best
}

func parseJSONTable(raw string) (TableDataset, error) {
	var objs []map[string]any
	if err := json.Unmarshal([]byte(raw), &objs); err != nil {
		return TableDataset{}, err
	}
	keySet := map[string]bool{}
	var headers []string
	for _, o := range objs {
		for k := range o {
			if !keySet[k] {
				keySet[k] = true
				headers = append(headers, k)
			}
		}
	}
	sort.Strings(headers)
	rows := make([][]string, 0, len(objs))
	for _, o := range objs {
		row := make([]string, len(headers))
		for i, h := range headers {
			if v, ok := o[h]; ok && v != nil {
				row[i] = fmt.Sprint(v)
			}
		}
		rows = append(rows, row)
	}
	return TableDataset{Headers: headers, Rows: rows, Delimiter: ',', Format: "json"}, nil
}

// parseXLSXBytes is a zero-dependency pure-Go Excel (.xlsx) reader supporting multiple sheets and shared strings.
func parseXLSXBytes(raw []byte, targetSheet string, hasHeader bool) (TableDataset, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return TableDataset{}, fmt.Errorf("open xlsx: %w", err)
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[strings.TrimPrefix(f.Name, "/")] = f
	}
	readZipFile := func(name string) ([]byte, bool) {
		f, ok := files[name]
		if !ok {
			return nil, false
		}
		rc, err := f.Open()
		if err != nil {
			return nil, false
		}
		defer rc.Close()
		b, err := io.ReadAll(io.LimitReader(rc, 64*1024*1024))
		return b, err == nil
	}

	// 1. Read shared strings table if present.
	var sharedStrings []string
	if sstRaw, ok := readZipFile("xl/sharedStrings.xml"); ok {
		type sstSI struct {
			T  string `xml:"t"`
			Rs []struct {
				T string `xml:"t"`
			} `xml:"r"`
		}
		type sstDoc struct {
			SI []sstSI `xml:"si"`
		}
		var doc sstDoc
		if xml.Unmarshal(sstRaw, &doc) == nil {
			sharedStrings = make([]string, len(doc.SI))
			for i, si := range doc.SI {
				if len(si.Rs) > 0 {
					var sb strings.Builder
					for _, r := range si.Rs {
						sb.WriteString(r.T)
					}
					sharedStrings[i] = sb.String()
				} else {
					sharedStrings[i] = si.T
				}
			}
		}
	}

	// 2. Discover sheets from xl/workbook.xml and xl/_rels/workbook.xml.rels.
	type sheetInfo struct {
		name   string
		target string
	}
	var sheets []sheetInfo
	rels := map[string]string{}
	if relRaw, ok := readZipFile("xl/_rels/workbook.xml.rels"); ok {
		type relEntry struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		}
		type relDoc struct {
			Rels []relEntry `xml:"Relationship"`
		}
		var rd relDoc
		if xml.Unmarshal(relRaw, &rd) == nil {
			for _, r := range rd.Rels {
				t := strings.TrimPrefix(r.Target, "/")
				if !strings.HasPrefix(t, "xl/") {
					t = "xl/" + t
				}
				rels[r.ID] = t
			}
		}
	}
	if wbRaw, ok := readZipFile("xl/workbook.xml"); ok {
		type wbSheet struct {
			Name string `xml:"name,attr"`
			RID  string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
			ID   string `xml:"id,attr"`
		}
		type wbDoc struct {
			Sheets []wbSheet `xml:"sheets>sheet"`
		}
		var wb wbDoc
		if xml.Unmarshal(wbRaw, &wb) == nil {
			for idx, sh := range wb.Sheets {
				rid := sh.RID
				if rid == "" {
					rid = sh.ID
				}
				target := rels[rid]
				if target == "" {
					target = fmt.Sprintf("xl/worksheets/sheet%d.xml", idx+1)
				}
				sheets = append(sheets, sheetInfo{name: sh.Name, target: target})
			}
		}
	}
	if len(sheets) == 0 {
		sheets = append(sheets, sheetInfo{name: "Sheet1", target: "xl/worksheets/sheet1.xml"})
	}

	sheetNames := make([]string, len(sheets))
	chosen := sheets[0]
	for i, sh := range sheets {
		sheetNames[i] = sh.name
		if targetSheet != "" && strings.EqualFold(sh.name, targetSheet) {
			chosen = sh
		}
	}

	sheetRaw, ok := readZipFile(chosen.target)
	if !ok {
		return TableDataset{}, fmt.Errorf("worksheet %s not found in xlsx", chosen.name)
	}

	type xCell struct {
		Ref  string `xml:"r,attr"`
		Type string `xml:"t,attr"`
		Val  string `xml:"v"`
		IS   string `xml:"is>t"`
	}
	type xRow struct {
		Cells []xCell `xml:"c"`
	}
	type xSheet struct {
		Rows []xRow `xml:"sheetData>row"`
	}
	var xs xSheet
	if err := xml.Unmarshal(sheetRaw, &xs); err != nil {
		return TableDataset{}, fmt.Errorf("parse worksheet %s: %w", chosen.name, err)
	}

	maxCols := 0
	rawRows := make([][]string, 0, len(xs.Rows))
	for _, r := range xs.Rows {
		rowMap := map[int]string{}
		rowMax := 0
		for colIdx, c := range r.Cells {
			idx := colIdx
			if c.Ref != "" {
				if parsed := xlsxColRefToIndex(c.Ref); parsed >= 0 {
					idx = parsed
				}
			}
			val := c.Val
			switch c.Type {
			case "s":
				if si, err := strconv.Atoi(strings.TrimSpace(c.Val)); err == nil && si >= 0 && si < len(sharedStrings) {
					val = sharedStrings[si]
				}
			case "inlineStr":
				val = c.IS
			case "b":
				if c.Val == "1" {
					val = "TRUE"
				} else {
					val = "FALSE"
				}
			}
			rowMap[idx] = val
			if idx < 0 || idx >= 16384 {
				return TableDataset{}, fmt.Errorf("invalid worksheet column %q", c.Ref)
			}
			if idx+1 > rowMax {
				rowMax = idx + 1
			}
		}
		if rowMax > maxCols {
			maxCols = rowMax
		}
		arr := make([]string, rowMax)
		for ci, v := range rowMap {
			arr[ci] = v
		}
		rawRows = append(rawRows, arr)
	}

	ds := TableDataset{
		Sheets:    sheetNames,
		SheetName: chosen.name,
		Delimiter: ',',
		Format:    "xlsx",
	}
	if len(rawRows) == 0 {
		return ds, nil
	}
	if hasHeader {
		ds.Headers = padRow(rawRows[0], maxCols)
		for _, r := range rawRows[1:] {
			ds.Rows = append(ds.Rows, padRow(r, maxCols))
		}
	} else {
		ds.Headers = make([]string, maxCols)
		for i := 0; i < maxCols; i++ {
			ds.Headers[i] = fmt.Sprintf("Col %d", i+1)
		}
		for _, r := range rawRows {
			ds.Rows = append(ds.Rows, padRow(r, maxCols))
		}
	}
	return ds, nil
}

func xlsxColRefToIndex(ref string) int {
	col := 0
	found := false
	for i := 0; i < len(ref); i++ {
		ch := ref[i]
		if col > 16384 {
			return 16384
		}
		if ch >= 'A' && ch <= 'Z' {
			col = col*26 + int(ch-'A'+1)
			found = true
		} else if ch >= 'a' && ch <= 'z' {
			col = col*26 + int(ch-'a'+1)
			found = true
		} else {
			break
		}
	}
	if !found {
		return -1
	}
	return col - 1
}

// CompareTables aligns and compares two TableDatasets using key columns, column roles, and numeric tolerance.
func CompareTables(left, right TableDataset, rules TableRuleConfig) *TableCompareResult {
	layout := alignTableHeaders(left.Headers, right.Headers)
	headers := layout.headers
	colCount := len(headers)
	left.Rows = projectRows(left.Rows, layout.left)
	right.Rows = projectRows(right.Rows, layout.right)
	colRules := make([]ColumnRule, colCount)
	for i := 0; i < colCount; i++ {
		colRules[i] = ColumnRule{
			Index:            i,
			Name:             headers[i],
			Role:             ColStandard,
			NumericTolerance: rules.NumericTolerance,
			IgnoreCase:       rules.IgnoreCase,
			IgnoreWhitespace: rules.IgnoreWhitespace,
		}
		if i < len(rules.Columns) && (rules.Columns[i].Name == "" || strings.EqualFold(rules.Columns[i].Name, headers[i])) {
			cr := rules.Columns[i]
			colRules[i].Role = cr.Role
			if colRules[i].Role == "" {
				colRules[i].Role = ColStandard
			}
			colRules[i].Numeric = cr.Numeric
			if cr.NumericTolerance > 0 {
				colRules[i].NumericTolerance = cr.NumericTolerance
			}
			colRules[i].IgnoreCase = cr.IgnoreCase || rules.IgnoreCase
			colRules[i].IgnoreWhitespace = cr.IgnoreWhitespace || rules.IgnoreWhitespace
		}
	}

	var keyCols []int
	for _, cr := range colRules {
		if cr.Role == ColKey {
			keyCols = append(keyCols, cr.Index)
		}
	}
	// Default column 0 as Key when SortByKeys is requested and no explicit key columns were configured.
	if rules.SortByKeys && len(keyCols) == 0 && colCount > 0 {
		keyCols = []int{0}
		colRules[0].Role = ColKey
	}

	res := &TableCompareResult{
		Headers:     headers,
		Columns:     colRules,
		LeftSheets:  left.Sheets,
		RightSheets: right.Sheets,
	}
	res.Stats.ColumnCount = colCount

	buildKey := func(row []string) string {
		if len(keyCols) == 0 {
			return ""
		}
		parts := make([]string, len(keyCols))
		for i, ci := range keyCols {
			v := ""
			if ci < len(row) {
				v = row[ci]
			}
			if colRules[ci].IgnoreWhitespace {
				v = strings.TrimSpace(v)
			}
			if colRules[ci].IgnoreCase {
				v = strings.ToLower(v)
			}
			parts[i] = v
		}
		return strings.Join(parts, "\x1f")
	}

	type indexedRow struct {
		num  int // 1-based
		key  string
		vals []string
	}

	var pairs []struct {
		l *indexedRow
		r *indexedRow
	}

	if rules.SortByKeys && len(keyCols) > 0 {
		lRows := make([]indexedRow, len(left.Rows))
		for i, r := range left.Rows {
			lRows[i] = indexedRow{num: i + 1, key: buildKey(r), vals: padRow(r, colCount)}
		}
		rRows := make([]indexedRow, len(right.Rows))
		for i, r := range right.Rows {
			rRows[i] = indexedRow{num: i + 1, key: buildKey(r), vals: padRow(r, colCount)}
		}
		sort.SliceStable(lRows, func(i, j int) bool { return lRows[i].key < lRows[j].key })
		sort.SliceStable(rRows, func(i, j int) bool { return rRows[i].key < rRows[j].key })

		i, j := 0, 0
		for i < len(lRows) && j < len(rRows) {
			if lRows[i].key == rRows[j].key {
				li, rj := lRows[i], rRows[j]
				pairs = append(pairs, struct{ l, r *indexedRow }{l: &li, r: &rj})
				i++
				j++
			} else if lRows[i].key < rRows[j].key {
				li := lRows[i]
				pairs = append(pairs, struct{ l, r *indexedRow }{l: &li})
				i++
			} else {
				rj := rRows[j]
				pairs = append(pairs, struct{ l, r *indexedRow }{r: &rj})
				j++
			}
		}
		for ; i < len(lRows); i++ {
			li := lRows[i]
			pairs = append(pairs, struct{ l, r *indexedRow }{l: &li})
		}
		for ; j < len(rRows); j++ {
			rj := rRows[j]
			pairs = append(pairs, struct{ l, r *indexedRow }{r: &rj})
		}
	} else {
		maxRows := max(len(left.Rows), len(right.Rows))
		for idx := 0; idx < maxRows; idx++ {
			var lp, rp *indexedRow
			if idx < len(left.Rows) {
				v := indexedRow{num: idx + 1, vals: padRow(left.Rows[idx], colCount)}
				lp = &v
			}
			if idx < len(right.Rows) {
				v := indexedRow{num: idx + 1, vals: padRow(right.Rows[idx], colCount)}
				rp = &v
			}
			pairs = append(pairs, struct{ l, r *indexedRow }{l: lp, r: rp})
		}
	}

	res.Rows = make([]TableRowDiff, 0, len(pairs))
	for idx, pr := range pairs {
		rd := TableRowDiff{
			layout: layout, RowIndex: idx,
			Cells: make([]TableCellDiff, colCount),
		}
		if pr.l != nil {
			rd.LeftRowNum = pr.l.num
			rd.KeyValue = pr.l.key
		}
		if pr.r != nil {
			rd.RightRowNum = pr.r.num
			if rd.KeyValue == "" {
				rd.KeyValue = pr.r.key
			}
		}
		switch {
		case pr.l != nil && pr.r == nil:
			rd.Status = StatusLeftOnly
			rd.ImportantDiff = true
			res.Stats.LeftOnlyRows++
			for c := 0; c < colCount; c++ {
				rd.Cells[c] = TableCellDiff{ColIndex: c, Left: pr.l.vals[c], Status: StatusLeftOnly}
			}
		case pr.l == nil && pr.r != nil:
			rd.Status = StatusRightOnly
			rd.ImportantDiff = true
			res.Stats.RightOnlyRows++
			for c := 0; c < colCount; c++ {
				rd.Cells[c] = TableCellDiff{ColIndex: c, Right: pr.r.vals[c], Status: StatusRightOnly}
			}
		default:
			hasImpDiff := false
			hasUnimpDiff := false
			for c := 0; c < colCount; c++ {
				lv, rv := pr.l.vals[c], pr.r.vals[c]
				st := compareTableCell(lv, rv, colRules[c])
				if layout.left[c] < 0 || layout.right[c] < 0 {
					st = StatusDiff
				}
				rd.Cells[c] = TableCellDiff{ColIndex: c, Left: lv, Right: rv, Status: st}
				if st == StatusDiff {
					hasImpDiff = true
					res.Stats.DiffCells++
				} else if st == StatusUnimportant {
					hasUnimpDiff = true
				}
			}
			switch {
			case hasImpDiff:
				rd.Status = StatusDiff
				rd.ImportantDiff = true
				res.Stats.DiffRows++
			case hasUnimpDiff:
				rd.Status = StatusUnimportant
				res.Stats.UnimportantRows++
			default:
				rd.Status = StatusSame
				res.Stats.SameRows++
			}
		}
		res.Rows = append(res.Rows, rd)
	}
	res.Stats.TotalRows = len(res.Rows)
	return res
}

func compareTableCell(lv, rv string, rule ColumnRule) DiffStatus {
	if lv == rv {
		return StatusSame
	}
	if rule.Role == ColUnimportant {
		return StatusUnimportant
	}
	nl, nr := lv, rv
	if rule.IgnoreWhitespace {
		nl = strings.TrimSpace(nl)
		nr = strings.TrimSpace(nr)
	}
	if rule.IgnoreCase {
		nl = strings.ToLower(nl)
		nr = strings.ToLower(nr)
	}
	if nl == nr {
		return StatusUnimportant
	}
	if rule.Numeric || rule.NumericTolerance > 0 {
		if fl, err1 := strconv.ParseFloat(strings.TrimSpace(lv), 64); err1 == nil {
			if fr, err2 := strconv.ParseFloat(strings.TrimSpace(rv), 64); err2 == nil {
				if math.Abs(fl-fr) <= rule.NumericTolerance {
					return StatusUnimportant
				}
			}
		}
	}
	return StatusDiff
}

// IsTableFilename returns true for CSV/TSV/XLSX table files.
func IsTableFilename(p string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(p)))
	return ext == ".csv" || ext == ".tsv" || ext == ".xlsx"
}

// CopyTableRowToRight copies one aligned row's left values into right dataset (updating or appending).
func CopyTableRowToRight(target *TableDataset, row TableRowDiff) { copyTableRow(target, row, true) }
func CopyTableRowToLeft(target *TableDataset, row TableRowDiff)  { copyTableRow(target, row, false) }
func copyTableRow(target *TableDataset, row TableRowDiff, toRight bool) {
	if target == nil || row.layout == nil {
		return
	}
	from, to := row.LeftRowNum, row.RightRowNum
	src, dst := row.layout.left, row.layout.right
	if !toRight {
		from, to = to, from
		src, dst = dst, src
	}
	if from <= 0 || to > len(target.Rows) {
		return
	}
	vals := make([]string, len(target.Headers))
	if to > 0 {
		copy(vals, target.Rows[to-1])
	}
	for i, c := range row.Cells {
		if src[i] < 0 {
			continue
		}
		ix := dst[i]
		if ix < 0 {
			ix = len(target.Headers)
			target.Headers = append(target.Headers, row.layout.headers[i])
			for j, r := range target.Rows {
				target.Rows[j] = padRow(r, len(target.Headers))
			}
			vals = append(vals, "")
		}
		if ix >= len(vals) {
			return
		}
		vals[ix] = c.Left
		if !toRight {
			vals[ix] = c.Right
		}
	}
	if to > 0 {
		target.Rows[to-1] = vals
	} else {
		target.Rows = append(target.Rows, vals)
	}
}

type tableLayout struct {
	headers     []string
	left, right []int
}

func alignTableHeaders(left, right []string) *tableLayout {
	plan := &tableLayout{}
	key := func(h string, i int) string {
		if h == "" {
			return fmt.Sprintf("#%d", i)
		}
		return strings.ToLower(h)
	}
	columns := map[string][]int{}
	for i, h := range right {
		n := key(h, i)
		columns[n] = append(columns[n], i)
	}
	used := make([]bool, len(right))
	add := func(name string, l, r int) {
		if name == "" {
			name = fmt.Sprintf("Col %d", len(plan.headers)+1)
		}
		plan.headers = append(plan.headers, name)
		plan.left = append(plan.left, l)
		plan.right = append(plan.right, r)
	}
	for i, h := range left {
		n := key(h, i)
		r := -1
		if indices := columns[n]; len(indices) > 0 {
			r = indices[0]
			used[r] = true
			columns[n] = indices[1:]
		}
		add(h, i, r)
	}
	for i, h := range right {
		if !used[i] {
			add(h, -1, i)
		}
	}
	return plan
}
func projectRows(rows [][]string, cols []int) [][]string {
	identity := true
	for i, c := range cols {
		if i != c {
			identity = false
			break
		}
	}
	if identity {
		return rows
	}
	out := make([][]string, len(rows))
	for i, r := range rows {
		values := make([]string, len(cols))
		for j, k := range cols {
			if k >= 0 && k < len(r) {
				values[j] = r[k]
			}
		}
		out[i] = values
	}
	return out
}

func (ds TableDataset) CanWriteOriginal(filename string) bool {
	if ds.Lossy || ds.EOL == EOLMixed {
		return false
	}
	name := strings.ToLower(filename)
	return (ds.Format == "csv" || ds.Format == "tsv") && (strings.HasSuffix(name, ".csv") || strings.HasSuffix(name, ".tsv"))
}
func (ds TableDataset) EncodeForSave(asCSV bool) ([]byte, error) {
	text := EncodeTableCSV(ds)
	if asCSV {
		return []byte(text), nil
	}
	if ds.NoFinalEOL {
		text = strings.TrimSuffix(text, "\n")
	}
	return EncodeTextChecked(ConvertLineEndings(text, ds.EOL), ds.Encoding)
}
