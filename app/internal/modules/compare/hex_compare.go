package compare

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"math"
	"sort"
	"strings"
)

// HexByteCell represents one aligned byte pair inside a Hex Compare row.
type HexByteCell struct {
	LeftOffset  int64      `json:"leftOffset"`  // -1 if filler
	RightOffset int64      `json:"rightOffset"` // -1 if filler
	LeftByte    byte       `json:"leftByte"`
	RightByte   byte       `json:"rightByte"`
	HasLeft     bool       `json:"hasLeft"`
	HasRight    bool       `json:"hasRight"`
	Status      DiffStatus `json:"status"` // same | diff | left_only | right_only
}

// HexDiffRow holds one visual row (typically 16 bytes) in Hex Compare.
type HexDiffRow struct {
	LeftInsert, RightInsert int
	RowIndex                int           `json:"rowIndex"`
	LeftOffset              int64         `json:"leftOffset"`
	RightOffset             int64         `json:"rightOffset"`
	HasDiff                 bool          `json:"hasDiff"`
	Cells                   []HexByteCell `json:"cells"`
}

// HexChecksums holds standard integrity hashes for one binary side.
type HexChecksums struct {
	Size   int64  `json:"size"`
	CRC32  string `json:"crc32"`
	MD5    string `json:"md5"`
	SHA256 string `json:"sha256"`
}

// HexDataInspector decodes bytes at the selected offset into common numeric primitives (BC Hex Data Inspector).
type HexDataInspector struct {
	Offset    int64   `json:"offset"`
	Available int     `json:"available"`
	Int8      int8    `json:"int8"`
	Uint8     uint8   `json:"uint8"`
	Int16LE   int16   `json:"int16LE"`
	Uint16LE  uint16  `json:"uint16LE"`
	Int16BE   int16   `json:"int16BE"`
	Int32LE   int32   `json:"int32LE"`
	Uint32LE  uint32  `json:"uint32LE"`
	Int32BE   int32   `json:"int32BE"`
	Int64LE   int64   `json:"int64LE"`
	Uint64LE  uint64  `json:"uint64LE"`
	Float32LE float32 `json:"float32LE"`
	Float64LE float64 `json:"float64LE"`
	ASCII     string  `json:"ascii"`
}

// HexCompareStats summarizes byte differences.
type HexCompareStats struct {
	LeftSize       int64 `json:"leftSize"`
	RightSize      int64 `json:"rightSize"`
	SameBytes      int64 `json:"sameBytes"`
	DiffBytes      int64 `json:"diffBytes"`
	LeftOnlyBytes  int64 `json:"leftOnlyBytes"`
	RightOnlyBytes int64 `json:"rightOnlyBytes"`
	DiffRows       int   `json:"diffRows"`
	TotalRows      int   `json:"totalRows"`
}

// HexCompareResult holds the full aligned rows, diff row indices, checksums, and stats.
type hexRun struct {
	at, left, right   int
	hasLeft, hasRight bool
}
type HexCompareResult struct {
	left, right []byte
	runs        []hexRun
	length      int
	Indices     []int `json:"-"`

	Rows          []HexDiffRow    `json:"rows"`
	DiffRowIdxs   []int           `json:"diffRowIdxs"`
	Stats         HexCompareStats `json:"stats"`
	LeftChecksum  HexChecksums    `json:"leftChecksum"`
	RightChecksum HexChecksums    `json:"rightChecksum"`
	BytesPerLine  int             `json:"bytesPerLine"`
}

// ComputeHexChecksums computes CRC32, MD5, and SHA256 in a single pass.
func ComputeHexChecksums(data []byte) HexChecksums {
	c32 := crc32.ChecksumIEEE(data)
	m := md5.Sum(data)
	s := sha256.Sum256(data)
	return HexChecksums{
		Size:   int64(len(data)),
		CRC32:  fmt.Sprintf("%08X", c32),
		MD5:    strings.ToUpper(hex.EncodeToString(m[:])),
		SHA256: strings.ToUpper(hex.EncodeToString(s[:])),
	}
}

// InspectBytesAt decodes multi-byte scalar types starting at offset.
func InspectBytesAt(data []byte, offset int64) HexDataInspector {
	ins := HexDataInspector{Offset: offset}
	if offset < 0 || int(offset) >= len(data) {
		return ins
	}
	sub := data[offset:]
	ins.Available = len(sub)
	ins.Uint8 = sub[0]
	ins.Int8 = int8(sub[0])
	if len(sub) >= 2 {
		ins.Uint16LE = binary.LittleEndian.Uint16(sub[:2])
		ins.Int16LE = int16(ins.Uint16LE)
		ins.Int16BE = int16(binary.BigEndian.Uint16(sub[:2]))
	}
	if len(sub) >= 4 {
		ins.Uint32LE = binary.LittleEndian.Uint32(sub[:4])
		ins.Int32LE = int32(ins.Uint32LE)
		ins.Int32BE = int32(binary.BigEndian.Uint32(sub[:4]))
		ins.Float32LE = math.Float32frombits(ins.Uint32LE)
	}
	if len(sub) >= 8 {
		ins.Uint64LE = binary.LittleEndian.Uint64(sub[:8])
		ins.Int64LE = int64(ins.Uint64LE)
		ins.Float64LE = math.Float64frombits(ins.Uint64LE)
	}
	n := min(len(sub), 16)
	var sb strings.Builder
	for i := 0; i < n; i++ {
		if sub[i] >= 0x20 && sub[i] <= 0x7E {
			sb.WriteByte(sub[i])
		} else {
			sb.WriteByte('.')
		}
	}
	ins.ASCII = sb.String()
	return ins
}

// CompareHex aligns and compares two binary buffers using Fast Byte-by-Byte or Resync alignment.
func CompareHex(left, right []byte, cfg HexRuleConfig) *HexCompareResult {
	res, _ := CompareHexContext(context.Background(), left, right, cfg)
	return res
}
func CompareHexContext(ctx context.Context, left, right []byte, cfg HexRuleConfig) (*HexCompareResult, error) {
	bpl := cfg.BytesPerLine
	if bpl != 8 && bpl != 16 && bpl != 32 {
		bpl = 16
	}
	res := &HexCompareResult{left: left, right: right, BytesPerLine: bpl, LeftChecksum: ComputeHexChecksums(left), RightChecksum: ComputeHexChecksums(right)}
	res.Stats.LeftSize = int64(len(left))
	res.Stats.RightSize = int64(len(right))
	l, r := 0, 0
	lastDiff := -1
	emit := func(c HexByteCell) {
		if len(res.runs) == 0 || res.runs[len(res.runs)-1].hasLeft != c.HasLeft || res.runs[len(res.runs)-1].hasRight != c.HasRight {
			res.runs = append(res.runs, hexRun{res.length, l, r, c.HasLeft, c.HasRight})
		}
		if c.HasLeft {
			l++
		}
		if c.HasRight {
			r++
		}
		switch c.Status {
		case StatusSame:
			res.Stats.SameBytes++
		case StatusDiff:
			res.Stats.DiffBytes++
		case StatusLeftOnly:
			res.Stats.LeftOnlyBytes++
		case StatusRightOnly:
			res.Stats.RightOnlyBytes++
		}
		if c.Status != StatusSame && res.length/bpl != lastDiff {
			lastDiff = res.length / bpl
			res.DiffRowIdxs = append(res.DiffRowIdxs, lastDiff)
		}
		res.length++
	}
	if cfg.AlignMode == HexAlignResync {
		alignHexResync(ctx, left, right, max(32, cfg.ResyncWindow), emit)
	} else {
		for i := 0; i < max(len(left), len(right)); i++ {
			if i&65535 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			c := HexByteCell{HasLeft: i < len(left), HasRight: i < len(right)}
			switch {
			case !c.HasLeft:
				c.Status = StatusRightOnly
			case !c.HasRight:
				c.Status = StatusLeftOnly
			case left[i] != right[i]:
				c.Status = StatusDiff
			default:
				c.Status = StatusSame
			}
			emit(c)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res.Stats.DiffRows = len(res.DiffRowIdxs)
	res.Stats.TotalRows = (res.length + bpl - 1) / bpl
	res.Indices = make([]int, res.Stats.TotalRows)
	for i := range res.Indices {
		res.Indices[i] = i
	}
	if res.length <= 64<<10 {
		rows := make([]HexDiffRow, res.Stats.TotalRows)
		for i := range rows {
			rows[i] = res.RowAt(i)
		}
		res.Rows = rows
	}
	return res, nil
}
func (res *HexCompareResult) RowAt(index int) HexDiffRow {
	row := HexDiffRow{RowIndex: index, LeftOffset: -1, RightOffset: -1}
	if index < 0 || index >= res.Stats.TotalRows {
		return row
	}
	if index < len(res.Rows) {
		return res.Rows[index]
	}
	start := index * res.BytesPerLine
	end := min(start+res.BytesPerLine, res.length)
	idx := sort.Search(len(res.runs), func(i int) bool { return res.runs[i].at > start }) - 1
	row.Cells = make([]HexByteCell, 0, end-start)
	for i := start; i < end; i++ {
		if idx+1 < len(res.runs) && i == res.runs[idx+1].at {
			idx++
		}
		run := res.runs[idx]
		l, r := run.left, run.right
		if run.hasLeft {
			l += i - run.at
		}
		if run.hasRight {
			r += i - run.at
		}
		if i == start {
			row.LeftInsert = l
			row.RightInsert = r
		}
		c := HexByteCell{HasLeft: run.hasLeft, HasRight: run.hasRight, LeftOffset: -1, RightOffset: -1}
		if c.HasLeft {
			c.LeftOffset = int64(l)
			c.LeftByte = res.left[l]
			if row.LeftOffset < 0 {
				row.LeftOffset = c.LeftOffset
			}
		}
		if c.HasRight {
			c.RightOffset = int64(r)
			c.RightByte = res.right[r]
			if row.RightOffset < 0 {
				row.RightOffset = c.RightOffset
			}
		}
		switch {
		case !c.HasLeft:
			c.Status = StatusRightOnly
		case !c.HasRight:
			c.Status = StatusLeftOnly
		case c.LeftByte != c.RightByte:
			c.Status = StatusDiff
		default:
			c.Status = StatusSame
		}
		if c.Status != StatusSame {
			row.HasDiff = true
		}
		row.Cells = append(row.Cells, c)
	}
	return row
}

// alignHexResync performs a fast lookahead resynchronization pass so insertions/deletions realign cleanly.
func alignHexResync(ctx context.Context, left, right []byte, window int, emit func(HexByteCell)) {
	const syncMatchLen = 6

	i, j := 0, 0
	for i < len(left) && j < len(right) {
		if (i+j)&32767 < 2 && ctx.Err() != nil {
			return
		}
		if left[i] == right[j] {
			emit(HexByteCell{
				LeftOffset: int64(i), RightOffset: int64(j),
				LeftByte: left[i], RightByte: right[j],
				HasLeft: true, HasRight: true, Status: StatusSame,
			})
			i++
			j++
			continue
		}
		// Look ahead for a sync anchor of length syncMatchLen within window bytes.
		bestShiftL, bestShiftR := -1, -1
		if i+syncMatchLen <= len(left) {
			needle := left[i : i+syncMatchLen]
			hi := min(len(right), j+window)
			if pos := bytes.Index(right[j:hi], needle); pos > 0 {
				bestShiftR = pos
			}
		}
		if j+syncMatchLen <= len(right) {
			needle := right[j : j+syncMatchLen]
			hi := min(len(left), i+window)
			if pos := bytes.Index(left[i:hi], needle); pos > 0 {
				bestShiftL = pos
			}
		}
		switch {
		case bestShiftR > 0 && (bestShiftL < 0 || bestShiftR <= bestShiftL):
			for k := 0; k < bestShiftR; k++ {
				emit(HexByteCell{
					LeftOffset: -1, RightOffset: int64(j),
					RightByte: right[j], HasRight: true, Status: StatusRightOnly,
				})
				j++
			}
		case bestShiftL > 0:
			for k := 0; k < bestShiftL; k++ {
				emit(HexByteCell{
					LeftOffset: int64(i), RightOffset: -1,
					LeftByte: left[i], HasLeft: true, Status: StatusLeftOnly,
				})
				i++
			}
		default:
			emit(HexByteCell{
				LeftOffset: int64(i), RightOffset: int64(j),
				LeftByte: left[i], RightByte: right[j],
				HasLeft: true, HasRight: true, Status: StatusDiff,
			})
			i++
			j++
		}
	}
	for ; i < len(left); i++ {
		emit(HexByteCell{LeftOffset: int64(i), RightOffset: -1, LeftByte: left[i], HasLeft: true, Status: StatusLeftOnly})
	}
	for ; j < len(right); j++ {
		emit(HexByteCell{LeftOffset: -1, RightOffset: int64(j), RightByte: right[j], HasRight: true, Status: StatusRightOnly})
	}
	return
}

// FindHexBytes searches data starting from startOffset for either hex byte sequence ("DE AD BE EF") or ASCII text.
func FindHexBytes(data []byte, query string, isHex bool, startOffset int) int {
	if len(data) == 0 || strings.TrimSpace(query) == "" {
		return -1
	}
	var needle []byte
	if isHex {
		cleaned := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(query), " ", ""), "0x", "")
		if len(cleaned)%2 == 1 {
			cleaned = "0" + cleaned
		}
		b, err := hex.DecodeString(cleaned)
		if err != nil || len(b) == 0 {
			return -1
		}
		needle = b
	} else {
		needle = []byte(query)
	}
	if startOffset < 0 {
		startOffset = 0
	}
	if startOffset < len(data) {
		if idx := bytes.Index(data[startOffset:], needle); idx >= 0 {
			return startOffset + idx
		}
	}
	// Wrap around.
	if startOffset > 0 {
		if idx := bytes.Index(data[:min(len(data), startOffset+len(needle))], needle); idx >= 0 {
			return idx
		}
	}
	return -1
}

// FormatHexRowText formats one HexDiffRow side into clean hex + ASCII strings for display or reports.
func FormatHexRowText(row HexDiffRow, left bool, bpl, groupSize int) (offsetStr, hexStr, asciiStr string) {
	if bpl <= 0 {
		bpl = 16
	}
	if groupSize <= 0 {
		groupSize = 1
	}
	off := row.RightOffset
	if left {
		off = row.LeftOffset
	}
	if off >= 0 {
		offsetStr = fmt.Sprintf("%08X", off)
	} else {
		offsetStr = "--------"
	}
	var hb, ab strings.Builder
	for i := 0; i < bpl; i++ {
		if i > 0 && i%groupSize == 0 {
			hb.WriteByte(' ')
		}
		if i >= len(row.Cells) {
			hb.WriteString("  ")
			ab.WriteByte(' ')
			continue
		}
		c := row.Cells[i]
		has := c.HasRight
		b := c.RightByte
		if left {
			has = c.HasLeft
			b = c.LeftByte
		}
		if !has {
			hb.WriteString("--")
			ab.WriteByte(' ')
		} else {
			fmt.Fprintf(&hb, "%02X", b)
			if b >= 0x20 && b <= 0x7E {
				ab.WriteByte(b)
			} else {
				ab.WriteByte('.')
			}
		}
	}
	return offsetStr, hb.String(), ab.String()
}

// CopyHexRowLeftToRight overwrites right bytes with the aligned left bytes of row.
func CopyHexRowLeftToRight(left, right []byte, row HexDiffRow) []byte {
	return copyHexRow(left, right, row, true)
}
func CopyHexRowRightToLeft(left, right []byte, row HexDiffRow) []byte {
	return copyHexRow(right, left, row, false)
}
func copyHexRow(src, dst []byte, row HexDiffRow, lr bool) []byte {
	from, to := row.LeftInsert, row.RightInsert
	if !lr {
		from, to = to, from
	}
	ns, nd := 0, 0
	for _, c := range row.Cells {
		if c.HasLeft {
			ns++
		}
		if c.HasRight {
			nd++
		}
	}
	if !lr {
		ns, nd = nd, ns
	}
	if from < 0 || to < 0 || from+ns > len(src) || to+nd > len(dst) {
		return dst
	}
	out := make([]byte, 0, len(dst)-nd+ns)
	out = append(out, dst[:to]...)
	out = append(out, src[from:from+ns]...)
	return append(out, dst[to+nd:]...)
}
