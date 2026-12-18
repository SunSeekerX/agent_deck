package codews

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

const DefaultTablePreviewMaxRows = 20000

// IsTablePreviewExt reports whether path is a delimited table file (.csv / .tsv).
func IsTablePreviewExt(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".csv" || ext == ".tsv"
}

// TablePreviewData holds parsed tabular rows and pre-lowercased row search strings for fast off-thread filtering.
type TablePreviewData struct {
	Headers   []string
	Rows      [][]string
	LowerRows []string
	Delimiter rune
	TotalRows int
	Truncated bool
	MaxCols   int
}

// ParseTablePreview parses CSV or TSV text into structured headers and bounded rows.
func ParseTablePreview(path string, text string, maxRows int) TablePreviewData {
	if maxRows <= 0 {
		maxRows = DefaultTablePreviewMaxRows
	}
	clean := strings.TrimPrefix(text, "\uFEFF")
	delim := detectTableDelimiter(path, clean)

	r := csv.NewReader(strings.NewReader(clean))
	r.Comma = delim
	r.LazyQuotes = true
	r.FieldsPerRecord = -1

	var out TablePreviewData
	out.Delimiter = delim
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			if len(rec) == 0 {
				continue
			}
		}
		if len(out.Headers) == 0 {
			out.Headers = make([]string, len(rec))
			for i, col := range rec {
				name := strings.TrimSpace(col)
				if name == "" {
					name = fmt.Sprintf("Col %d", i+1)
				}
				out.Headers[i] = name
			}
			if len(out.Headers) > out.MaxCols {
				out.MaxCols = len(out.Headers)
			}
			continue
		}
		out.TotalRows++
		if len(out.Rows) < maxRows {
			row := make([]string, len(rec))
			copy(row, rec)
			out.Rows = append(out.Rows, row)
			out.LowerRows = append(out.LowerRows, strings.ToLower(strings.Join(row, "\x1f")))
			if len(row) > out.MaxCols {
				out.MaxCols = len(row)
			}
		} else {
			out.Truncated = true
		}
	}
	for len(out.Headers) < out.MaxCols {
		out.Headers = append(out.Headers, fmt.Sprintf("Col %d", len(out.Headers)+1))
	}
	return out
}

func detectTableDelimiter(path, text string) rune {
	if strings.EqualFold(filepath.Ext(path), ".tsv") {
		return '\t'
	}
	firstLine := text
	if idx := strings.IndexByte(text, '\n'); idx >= 0 {
		firstLine = text[:idx]
	}
	firstLine = strings.TrimSpace(firstLine)
	if firstLine == "" {
		return ','
	}
	commas := strings.Count(firstLine, ",")
	tabs := strings.Count(firstLine, "\t")
	semis := strings.Count(firstLine, ";")
	if tabs > commas && tabs >= semis {
		return '\t'
	}
	if semis > commas && semis > tabs {
		return ';'
	}
	return ','
}

// FilterTableRowIndices returns row indices matching a case-insensitive substring across any cell.
func FilterTableRowIndices(rows [][]string, query string) []int {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		res := make([]int, len(rows))
		for i := range rows {
			res[i] = i
		}
		return res
	}
	var res []int
	for i, row := range rows {
		for _, cell := range row {
			if strings.Contains(strings.ToLower(cell), q) {
				res = append(res, i)
				break
			}
		}
	}
	return res
}

// FilterTablePreviewRows filters pre-indexed TablePreviewData rows with context cancellation support.
func FilterTablePreviewRows(ctx context.Context, data TablePreviewData, query string) ([]int, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		res := make([]int, len(data.Rows))
		for i := range data.Rows {
			res[i] = i
		}
		return res, nil
	}
	if len(data.LowerRows) != len(data.Rows) {
		return FilterTableRowIndices(data.Rows, q), nil
	}
	res := make([]int, 0, min(len(data.Rows), 256))
	for i, lowRow := range data.LowerRows {
		if i&255 == 0 && ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if strings.Contains(lowRow, q) {
			res = append(res, i)
		}
	}
	return res, nil
}
