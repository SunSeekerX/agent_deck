package compare

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ManualAlignment pins a left 0-based line index to a right 0-based line index (Beyond Compare F6 Align With).
type ManualAlignment struct {
	LeftLine  int `json:"leftLine"`
	RightLine int `json:"rightLine"`
}

// InlineSpan highlights an intra-line changed character range (byte offsets within line text).
type InlineSpan struct {
	Start     int  `json:"start"`
	End       int  `json:"end"`
	Changed   bool `json:"changed"`
	Important bool `json:"important"`
}

// TextDiffRow represents one aligned side-by-side row in a 2-Way Text Compare.
type TextDiffRow struct {
	LeftInsert, RightInsert int
	RowIndex                int          `json:"rowIndex"`
	HunkIndex               int          `json:"hunkIndex"`    // -1 for equal lines
	LeftLineNum             int          `json:"leftLineNum"`  // 1-based, 0 if filler
	RightLineNum            int          `json:"rightLineNum"` // 1-based, 0 if filler
	LeftText                string       `json:"leftText"`
	RightText               string       `json:"rightText"`
	Status                  DiffStatus   `json:"status"` // same | diff | unimportant | left_only | right_only
	LeftSpans               []InlineSpan `json:"leftSpans,omitempty"`
	RightSpans              []InlineSpan `json:"rightSpans,omitempty"`
}

// TextDiffHunk groups contiguous non-equal rows into one navigable difference section.
type TextDiffHunk struct {
	sorted     []TextDiffRow
	Index      int        `json:"index"`
	RowStart   int        `json:"rowStart"`
	RowEnd     int        `json:"rowEnd"`     // exclusive
	LeftStart  int        `json:"leftStart"`  // 0-based
	LeftEnd    int        `json:"leftEnd"`    // exclusive
	RightStart int        `json:"rightStart"` // 0-based
	RightEnd   int        `json:"rightEnd"`   // exclusive
	Important  bool       `json:"important"`
	Status     DiffStatus `json:"status"`
}

// TextDiffStats summarizes line and section differences.
type TextDiffStats struct {
	LeftLines        int `json:"leftLines"`
	RightLines       int `json:"rightLines"`
	SameLines        int `json:"sameLines"`
	ImportantDiffs   int `json:"importantDiffs"`
	UnimportantDiffs int `json:"unimportantDiffs"`
	AddedLines       int `json:"addedLines"`
	DeletedLines     int `json:"deletedLines"`
	ChangedLines     int `json:"changedLines"`
	HunkCount        int `json:"hunkCount"`
	ImportantHunks   int `json:"importantHunks"`
}

// TextDiffResult holds complete side-by-side aligned rows, hunks, and stats.
type TextDiffResult struct {
	Rows     []TextDiffRow   `json:"rows"`
	Hunks    []TextDiffHunk  `json:"hunks"`
	Stats    TextDiffStats   `json:"stats"`
	LeftEOL  LineEndingStyle `json:"leftEol"`
	RightEOL LineEndingStyle `json:"rightEol"`
}

// DiffText computes a full 2-Way text comparison with rules, importance classification, and inline highlights.
func DiffText(leftText, rightText string, rules TextRuleConfig, alignments ...ManualAlignment) *TextDiffResult {
	return DiffTextForFile("", leftText, rightText, rules, alignments...)
}

// DiffTextForFile computes a 2-Way text comparison using grammar rules matched to filename.
func DiffTextForFile(filename, leftText, rightText string, rules TextRuleConfig, alignments ...ManualAlignment) *TextDiffResult {
	res := &TextDiffResult{
		LeftEOL:  DetectLineEnding(leftText),
		RightEOL: DetectLineEnding(rightText),
	}
	leftLines := splitLinesPreserve(leftText, rules.IgnoreLineEndings)
	rightLines := splitLinesPreserve(rightText, rules.IgnoreLineEndings)

	res.Stats.LeftLines = len(leftLines)
	res.Stats.RightLines = len(rightLines)

	cr := compileTextRules(rules, filename)
	leftKeys := cr.normalizeLines(leftLines, true)
	rightKeys := cr.normalizeLines(rightLines, false)
	order := func(lines, keys []string) []int {
		if !rules.SortLines {
			return nil
		}
		ids := make([]int, len(lines))
		for i := range ids {
			ids[i] = i
		}
		sort.SliceStable(ids, func(i, j int) bool { return lines[ids[i]] < lines[ids[j]] })
		old, oldKeys := append([]string(nil), lines...), append([]string(nil), keys...)
		for i, id := range ids {
			lines[i] = old[id]
			keys[i] = oldKeys[id]
		}
		return ids
	}
	leftOrder, rightOrder := order(leftLines, leftKeys), order(rightLines, rightKeys)
	var validAlign []ManualAlignment
	for _, a := range alignments {
		if a.LeftLine >= 0 && a.LeftLine < len(leftLines) && a.RightLine >= 0 && a.RightLine < len(rightLines) {
			validAlign = append(validAlign, a)
		}
	}
	sort.Slice(validAlign, func(i, j int) bool {
		if validAlign[i].LeftLine != validAlign[j].LeftLine {
			return validAlign[i].LeftLine < validAlign[j].LeftLine
		}
		return validAlign[i].RightLine < validAlign[j].RightLine
	})
	// Enforce strictly increasing pins.
	var pins []ManualAlignment
	for _, a := range validAlign {
		if len(pins) == 0 || (a.LeftLine > pins[len(pins)-1].LeftLine && a.RightLine > pins[len(pins)-1].RightLine) {
			pins = append(pins, a)
		}
	}

	type rawPair struct {
		li int // -1 if right-only
		ri int // -1 if left-only
	}
	var pairs []rawPair

	appendSegment := func(l0, l1, r0, r1 int) {
		ops := diffKeySlices(leftKeys[l0:l1], rightKeys[r0:r1])
		// Pair adjacent del+ins runs side-by-side so modifications align cleanly on the same row.
		i := 0
		for i < len(ops) {
			op := ops[i]
			if op.kind == diffOpEq {
				pairs = append(pairs, rawPair{li: l0 + op.a, ri: r0 + op.b})
				i++
				continue
			}
			var dels []int
			var inss []int
			for i < len(ops) && ops[i].kind != diffOpEq {
				if ops[i].kind == diffOpDel {
					dels = append(dels, l0+ops[i].a)
				} else {
					inss = append(inss, r0+ops[i].b)
				}
				i++
			}
			maxRun := max(len(dels), len(inss))
			for k := 0; k < maxRun; k++ {
				li, ri := -1, -1
				if k < len(dels) {
					li = dels[k]
				}
				if k < len(inss) {
					ri = inss[k]
				}
				pairs = append(pairs, rawPair{li: li, ri: ri})
			}
		}
	}

	curL, curR := 0, 0
	for _, p := range pins {
		if p.LeftLine > curL || p.RightLine > curR {
			appendSegment(curL, p.LeftLine, curR, p.RightLine)
		}
		pairs = append(pairs, rawPair{li: p.LeftLine, ri: p.RightLine})
		curL = p.LeftLine + 1
		curR = p.RightLine + 1
	}
	if curL < len(leftLines) || curR < len(rightLines) {
		appendSegment(curL, len(leftLines), curR, len(rightLines))
	}

	// Build aligned TextDiffRow list, inline highlights, and hunks.
	rows := make([]TextDiffRow, 0, len(pairs))
	var hunks []TextDiffHunk
	inHunk := false
	var curHunk TextDiffHunk

	flushHunk := func(rowEnd int) {
		if !inHunk {
			return
		}
		curHunk.RowEnd = rowEnd
		if rules.SortLines {
			curHunk.sorted = rows[curHunk.RowStart:rowEnd]
		}
		hunks = append(hunks, curHunk)
		res.Stats.HunkCount++
		if curHunk.Important {
			res.Stats.ImportantHunks++
		}
		inHunk = false
	}

	prevL, prevR := 0, 0
	for _, pr := range pairs {
		row := TextDiffRow{
			LeftInsert: prevL, RightInsert: prevR, RowIndex: len(rows),
			HunkIndex: -1,
		}
		var rawEq, keyEq bool
		if pr.li >= 0 {
			row.LeftLineNum = pr.li + 1
			row.LeftText = leftLines[pr.li]
			if rules.SortLines {
				row.LeftLineNum = leftOrder[pr.li] + 1
			}
			prevL = row.LeftLineNum
		}
		if pr.ri >= 0 {
			row.RightLineNum = pr.ri + 1
			row.RightText = rightLines[pr.ri]
			if rules.SortLines {
				row.RightLineNum = rightOrder[pr.ri] + 1
			}
			prevR = row.RightLineNum
		}
		switch {
		case pr.li >= 0 && pr.ri >= 0:
			rawEq = row.LeftText == row.RightText
			keyEq = leftKeys[pr.li] == rightKeys[pr.ri]
			if !rules.SortLines && pr.li == len(leftLines)-1 && pr.ri == len(rightLines)-1 && endsLine(leftText) != endsLine(rightText) {
				rawEq = false
				keyEq = false
			}
			if rawEq {
				row.Status = StatusSame
				res.Stats.SameLines++
			} else if keyEq {
				if rules.IgnoreUnimportant {
					row.Status = StatusSame
					res.Stats.SameLines++
				} else {
					row.Status = StatusUnimportant
					res.Stats.UnimportantDiffs++
					row.LeftSpans, row.RightSpans = ComputeInlineDiffSpans(row.LeftText, row.RightText, false)
				}
			} else {
				row.Status = StatusDiff
				res.Stats.ImportantDiffs++
				res.Stats.ChangedLines++
				row.LeftSpans, row.RightSpans = ComputeInlineDiffSpans(row.LeftText, row.RightText, true)
			}
		case pr.li >= 0:
			if rules.IgnoreBlankLines && strings.TrimSpace(row.LeftText) == "" {
				if rules.IgnoreUnimportant {
					row.Status = StatusSame
					res.Stats.SameLines++
				} else {
					row.Status = StatusUnimportant
					res.Stats.UnimportantDiffs++
				}
			} else {
				row.Status = StatusLeftOnly
				res.Stats.ImportantDiffs++
				res.Stats.DeletedLines++
			}
		default:
			if rules.IgnoreBlankLines && strings.TrimSpace(row.RightText) == "" {
				if rules.IgnoreUnimportant {
					row.Status = StatusSame
					res.Stats.SameLines++
				} else {
					row.Status = StatusUnimportant
					res.Stats.UnimportantDiffs++
				}
			} else {
				row.Status = StatusRightOnly
				res.Stats.ImportantDiffs++
				res.Stats.AddedLines++
			}
		}

		if row.Status == StatusSame {
			flushHunk(len(rows))
		} else {
			if !inHunk {
				inHunk = true
				curHunk = TextDiffHunk{
					Index:      len(hunks),
					RowStart:   len(rows),
					LeftStart:  max(0, pr.li),
					LeftEnd:    max(0, pr.li),
					RightStart: max(0, pr.ri),
					RightEnd:   max(0, pr.ri),
					Important:  row.Status != StatusUnimportant,
					Status:     row.Status,
				}
				if pr.li < 0 {
					curHunk.LeftStart = prevLineIdx(rows, true)
					curHunk.LeftEnd = curHunk.LeftStart
				} else {
					curHunk.LeftEnd = pr.li + 1
				}
				if pr.ri < 0 {
					curHunk.RightStart = prevLineIdx(rows, false)
					curHunk.RightEnd = curHunk.RightStart
				} else {
					curHunk.RightEnd = pr.ri + 1
				}
			} else {
				if pr.li >= 0 {
					if curHunk.LeftEnd == curHunk.LeftStart && pr.li < curHunk.LeftStart {
						curHunk.LeftStart = pr.li
					}
					curHunk.LeftEnd = pr.li + 1
				}
				if pr.ri >= 0 {
					if curHunk.RightEnd == curHunk.RightStart && pr.ri < curHunk.RightStart {
						curHunk.RightStart = pr.ri
					}
					curHunk.RightEnd = pr.ri + 1
				}
				if row.Status != StatusUnimportant {
					curHunk.Important = true
					if curHunk.Status == StatusUnimportant {
						curHunk.Status = row.Status
					}
				}
			}
			row.HunkIndex = curHunk.Index
		}
		rows = append(rows, row)
	}
	flushHunk(len(rows))

	res.Rows = rows
	res.Hunks = hunks
	return res
}

func prevLineIdx(rows []TextDiffRow, left bool) int {
	for i := len(rows) - 1; i >= 0; i-- {
		if left && rows[i].LeftLineNum > 0 {
			return rows[i].LeftLineNum
		}
		if !left && rows[i].RightLineNum > 0 {
			return rows[i].RightLineNum
		}
	}
	return 0
}

func splitLinesPreserve(s string, stripCR bool) []string {
	if s == "" {
		return nil
	}
	if stripCR {
		s = strings.ReplaceAll(s, "\r\n", "\n")
		s = strings.ReplaceAll(s, "\r", "\n")
	}
	lines := strings.Split(s, "\n")
	// Preserve trailing empty line only when file doesn't merely end in a single LF.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// --- Myers O(ND) Diff with Large-File Safety Fallback ---

type diffOpKind uint8

const (
	diffOpEq diffOpKind = iota
	diffOpDel
	diffOpIns
)

type diffOp struct {
	kind diffOpKind
	a    int
	b    int
}

func diffKeySlices(a, b []string) []diffOp {
	n, m := len(a), len(b)
	// Strip common prefix and suffix first for instant O(N) fast-path.
	prefix := 0
	for prefix < n && prefix < m && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < n-prefix && suffix < m-prefix && a[n-1-suffix] == b[m-1-suffix] {
		suffix++
	}
	var out []diffOp
	for i := 0; i < prefix; i++ {
		out = append(out, diffOp{kind: diffOpEq, a: i, b: i})
	}
	midA := a[prefix : n-suffix]
	midB := b[prefix : m-suffix]
	if len(midA) > 0 || len(midB) > 0 {
		midOps := myersDiff(midA, midB)
		for _, op := range midOps {
			out = append(out, diffOp{kind: op.kind, a: op.a + prefix, b: op.b + prefix})
		}
	}
	for i := 0; i < suffix; i++ {
		out = append(out, diffOp{kind: diffOpEq, a: n - suffix + i, b: m - suffix + i})
	}
	return out
}

func myersDiff(a, b []string) []diffOp {
	n, m := len(a), len(b)
	if n == 0 {
		ops := make([]diffOp, m)
		for j := 0; j < m; j++ {
			ops[j] = diffOp{kind: diffOpIns, b: j}
		}
		return ops
	}
	if m == 0 {
		ops := make([]diffOp, n)
		for i := 0; i < n; i++ {
			ops[i] = diffOp{kind: diffOpDel, a: i}
		}
		return ops
	}

	maxD := n + m
	// Bound Myers edit distance to prevent excessive memory on huge totally unrelated files.
	const hardMaxD = 4096
	if maxD > hardMaxD {
		maxD = hardMaxD
	}
	offset := maxD
	v := make([]int, 2*maxD+1)
	trace := make([][]int, 0, min(maxD+1, 256))

	foundD := -1
	for d := 0; d <= maxD; d++ {
		snap := make([]int, len(v))
		copy(snap, v)
		trace = append(trace, snap)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if x >= n && y >= m {
				foundD = d
				break
			}
		}
		if foundD >= 0 {
			break
		}
	}

	if foundD < 0 {
		// Fallback for huge totally divergent files: emit paired deletions + insertions cleanly in O(N+M).
		ops := make([]diffOp, 0, n+m)
		for i := 0; i < n; i++ {
			ops = append(ops, diffOp{kind: diffOpDel, a: i})
		}
		for j := 0; j < m; j++ {
			ops = append(ops, diffOp{kind: diffOpIns, b: j})
		}
		return ops
	}

	// Backtrack shortest edit script.
	var rev []diffOp
	x, y := n, m
	for d := foundD; d > 0; d-- {
		vp := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && vp[offset+k-1] < vp[offset+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := vp[offset+prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x--
			y--
			rev = append(rev, diffOp{kind: diffOpEq, a: x, b: y})
		}
		if x == prevX {
			y--
			rev = append(rev, diffOp{kind: diffOpIns, b: y})
		} else {
			x--
			rev = append(rev, diffOp{kind: diffOpDel, a: x})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, diffOp{kind: diffOpEq, a: x, b: y})
	}
	// Reverse in place.
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// ComputeInlineDiffSpans computes word/character-level diff spans between two lines.
func ComputeInlineDiffSpans(leftLine, rightLine string, important bool) ([]InlineSpan, []InlineSpan) {
	if leftLine == rightLine {
		return nil, nil
	}
	lr := []rune(leftLine)
	rr := []rune(rightLine)
	if len(lr) == 0 {
		return nil, []InlineSpan{{Start: 0, End: len(rightLine), Changed: true, Important: important}}
	}
	if len(rr) == 0 {
		return []InlineSpan{{Start: 0, End: len(leftLine), Changed: true, Important: important}}, nil
	}

	// Tokenize into words/punctuation so inline diff highlights clean tokens on long lines.
	ltoks := tokenizeInline(leftLine)
	rtoks := tokenizeInline(rightLine)
	if len(ltoks) > 512 || len(rtoks) > 512 {
		// Fast prefix/suffix fallback on giant minified lines.
		p := 0
		for p < len(lr) && p < len(rr) && lr[p] == rr[p] {
			p++
		}
		s := 0
		for s < len(lr)-p && s < len(rr)-p && lr[len(lr)-1-s] == rr[len(rr)-1-s] {
			s++
		}
		lbStart := len(string(lr[:p]))
		lbEnd := len(string(lr[:len(lr)-s]))
		rbStart := len(string(rr[:p]))
		rbEnd := len(string(rr[:len(rr)-s]))
		var ls, rs []InlineSpan
		if lbEnd > lbStart {
			ls = append(ls, InlineSpan{Start: lbStart, End: lbEnd, Changed: true, Important: important})
		}
		if rbEnd > rbStart {
			rs = append(rs, InlineSpan{Start: rbStart, End: rbEnd, Changed: true, Important: important})
		}
		return ls, rs
	}

	lStrs := make([]string, len(ltoks))
	for i, tk := range ltoks {
		lStrs[i] = tk.text
	}
	rStrs := make([]string, len(rtoks))
	for i, tk := range rtoks {
		rStrs[i] = tk.text
	}
	ops := diffKeySlices(lStrs, rStrs)
	var ls, rs []InlineSpan
	appendSpan := func(dst *[]InlineSpan, start, end int) {
		if end <= start {
			return
		}
		if n := len(*dst); n > 0 && (*dst)[n-1].End == start {
			(*dst)[n-1].End = end
			return
		}
		*dst = append(*dst, InlineSpan{Start: start, End: end, Changed: true, Important: important})
	}
	for _, op := range ops {
		switch op.kind {
		case diffOpDel:
			tk := ltoks[op.a]
			appendSpan(&ls, tk.start, tk.end)
		case diffOpIns:
			tk := rtoks[op.b]
			appendSpan(&rs, tk.start, tk.end)
		}
	}
	return ls, rs
}

type inlineToken struct {
	text  string
	start int
	end   int
}

func tokenizeInline(line string) []inlineToken {
	var out []inlineToken
	i := 0
	for i < len(line) {
		start := i
		r := rune(line[i])
		if r < 128 {
			if isWordByte(line[i]) {
				for i < len(line) && line[i] < 128 && isWordByte(line[i]) {
					i++
				}
			} else if line[i] == ' ' || line[i] == '\t' {
				for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
					i++
				}
			} else {
				i++
			}
		} else {
			// Single UTF-8 rune per token for CJK/Unicode precision.
			_, sz := decodeRuneAt(line, i)
			i += sz
		}
		out = append(out, inlineToken{text: line[start:i], start: start, end: i})
	}
	return out
}

func decodeRuneAt(s string, idx int) (rune, int) {
	for _, r := range s[idx:] {
		if r == utf8.RuneError {
			return utf8.DecodeRuneInString(s[idx:])
		}
		return r, utf8.RuneLen(r)
	}
	return 0, 1
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// --- Hunk & Line Copy Operations (Beyond Compare Section Arrows) ---

// CopyHunkLeftToRight replaces right's hunk range with left's hunk lines.
func CopyHunkLeftToRight(leftText, rightText string, hunk TextDiffHunk) string {
	if hunk.sorted != nil {
		return copySortedRows(leftText, rightText, hunk.sorted, true)
	}
	lLines := splitLinesPreserve(leftText, true)
	rLines := splitLinesPreserve(rightText, true)
	l0 := clampInt(hunk.LeftStart, 0, len(lLines))
	l1 := clampInt(hunk.LeftEnd, l0, len(lLines))
	r0 := clampInt(hunk.RightStart, 0, len(rLines))
	r1 := clampInt(hunk.RightEnd, r0, len(rLines))

	next := make([]string, 0, len(rLines)-(r1-r0)+(l1-l0))
	next = append(next, rLines[:r0]...)
	next = append(next, lLines[l0:l1]...)
	next = append(next, rLines[r1:]...)
	return joinEdited(next, rightText, leftText, r1 == len(rLines) && l1 == len(lLines))
}

// CopyHunkRightToLeft replaces left's hunk range with right's hunk lines.
func CopyHunkRightToLeft(leftText, rightText string, hunk TextDiffHunk) string {
	if hunk.sorted != nil {
		return copySortedRows(leftText, rightText, hunk.sorted, false)
	}
	lLines := splitLinesPreserve(leftText, true)
	rLines := splitLinesPreserve(rightText, true)
	l0 := clampInt(hunk.LeftStart, 0, len(lLines))
	l1 := clampInt(hunk.LeftEnd, l0, len(lLines))
	r0 := clampInt(hunk.RightStart, 0, len(rLines))
	r1 := clampInt(hunk.RightEnd, r0, len(rLines))

	next := make([]string, 0, len(lLines)-(l1-l0)+(r1-r0))
	next = append(next, lLines[:l0]...)
	next = append(next, rLines[r0:r1]...)
	next = append(next, lLines[l1:]...)
	return joinEdited(next, leftText, rightText, l1 == len(lLines) && r1 == len(rLines))
}

// CopySingleRowLeftToRight copies a single diff row's left line into rightText.
func CopySingleRowLeftToRight(leftText, rightText string, row TextDiffRow) string {
	rLines := splitLinesPreserve(rightText, true)
	if row.LeftLineNum > 0 && row.RightLineNum > 0 {
		idx := row.RightLineNum - 1
		if idx >= 0 && idx < len(rLines) {
			rLines[idx] = row.LeftText
		}
	} else if row.LeftLineNum > 0 && row.RightLineNum == 0 {
		// Insert left line at appropriate position.
		pos := clampInt(row.RightInsert, 0, len(rLines))
		next := make([]string, 0, len(rLines)+1)
		next = append(next, rLines[:pos]...)
		next = append(next, row.LeftText)
		next = append(next, rLines[pos:]...)
		rLines = next
	} else if row.LeftLineNum == 0 && row.RightLineNum > 0 {
		idx := row.RightLineNum - 1
		if idx >= 0 && idx < len(rLines) {
			rLines = append(rLines[:idx], rLines[idx+1:]...)
		}
	}
	return joinEdited(rLines, rightText, leftText, row.LeftLineNum == len(splitLinesPreserve(leftText, true)) && max(row.RightLineNum, row.RightInsert+1) >= len(rLines))
}

// CopySingleRowRightToLeft copies a single diff row's right line into leftText.
func CopySingleRowRightToLeft(leftText, rightText string, row TextDiffRow) string {
	lLines := splitLinesPreserve(leftText, true)
	if row.RightLineNum > 0 && row.LeftLineNum > 0 {
		idx := row.LeftLineNum - 1
		if idx >= 0 && idx < len(lLines) {
			lLines[idx] = row.RightText
		}
	} else if row.RightLineNum > 0 && row.LeftLineNum == 0 {
		pos := clampInt(row.LeftInsert, 0, len(lLines))
		next := make([]string, 0, len(lLines)+1)
		next = append(next, lLines[:pos]...)
		next = append(next, row.RightText)
		next = append(next, lLines[pos:]...)
		lLines = next
	} else if row.RightLineNum == 0 && row.LeftLineNum > 0 {
		idx := row.LeftLineNum - 1
		if idx >= 0 && idx < len(lLines) {
			lLines = append(lLines[:idx], lLines[idx+1:]...)
		}
	}
	return joinEdited(lLines, leftText, rightText, row.RightLineNum == len(splitLinesPreserve(rightText, true)) && max(row.LeftLineNum, row.LeftInsert+1) >= len(lLines))
}

func joinLinesWithEOL(lines []string, eol LineEndingStyle) string {
	if len(lines) == 0 {
		return ""
	}
	sep := "\n"
	if eol == EOLCRLF {
		sep = "\r\n"
	} else if eol == EOLCR {
		sep = "\r"
	}
	return strings.Join(lines, sep) + sep
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// --- Unified Diff Patch Generator & Parser (Beyond Compare Text Patch) ---

// GenerateUnifiedPatch formats a standard unified diff (.patch) between left and right text.
func GenerateUnifiedPatch(leftLabel, rightLabel, leftText, rightText string, contextLines int) string {
	if contextLines < 0 {
		contextLines = 3
	}
	lLines := splitLinesPreserve(leftText, true)
	rLines := splitLinesPreserve(rightText, true)
	oldKeys, newKeys := lLines, rLines
	if endsLine(leftText) != endsLine(rightText) {
		if len(lLines) > 0 && !endsLine(leftText) {
			oldKeys = append([]string(nil), lLines...)
			oldKeys[len(oldKeys)-1] += "\n"
		}
		if len(rLines) > 0 && !endsLine(rightText) {
			newKeys = append([]string(nil), rLines...)
			newKeys[len(newKeys)-1] += "\n"
		}
	}
	ops := diffKeySlices(oldKeys, newKeys)

	type changeSpan struct{ start, end int }
	var spans []changeSpan
	for i, op := range ops {
		if op.kind == diffOpEq {
			continue
		}
		if len(spans) > 0 && i <= spans[len(spans)-1].end+contextLines*2 {
			spans[len(spans)-1].end = i + 1
		} else {
			spans = append(spans, changeSpan{start: i, end: i + 1})
		}
	}
	if len(spans) == 0 {
		return ""
	}

	var b strings.Builder
	if leftLabel == "" {
		leftLabel = "a/left"
	}
	if rightLabel == "" {
		rightLabel = "b/right"
	}
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", leftLabel, rightLabel)

	for _, sp := range spans {
		lo := max(0, sp.start-contextLines)
		hi := min(len(ops), sp.end+contextLines)
		oldStart, newStart := -1, -1
		oldCount, newCount := 0, 0
		var body strings.Builder
		for i := lo; i < hi; i++ {
			op := ops[i]
			switch op.kind {
			case diffOpEq:
				if oldStart < 0 {
					oldStart = op.a + 1
				}
				if newStart < 0 {
					newStart = op.b + 1
				}
				oldCount++
				newCount++
				body.WriteByte(' ')
				body.WriteString(lLines[op.a])
				body.WriteByte(10)
				if op.a == len(lLines)-1 && !endsLine(leftText) {
					body.WriteString("\\ No newline at end of file\n")
				}
			case diffOpDel:
				if oldStart < 0 {
					oldStart = op.a + 1
				}
				if newStart < 0 {
					newStart = inferOtherStart(ops, i, false)
				}
				oldCount++
				body.WriteByte('-')
				body.WriteString(lLines[op.a])
				body.WriteByte(10)
				if op.a == len(lLines)-1 && !endsLine(leftText) {
					body.WriteString("\\ No newline at end of file\n")
				}
			case diffOpIns:
				if newStart < 0 {
					newStart = op.b + 1
				}
				if oldStart < 0 {
					oldStart = inferOtherStart(ops, i, true)
				}
				newCount++
				body.WriteByte('+')
				body.WriteString(rLines[op.b])
				body.WriteByte(10)
				if op.b == len(rLines)-1 && !endsLine(rightText) {
					body.WriteString("\\ No newline at end of file\n")
				}
			}
		}
		if oldStart < 0 {
			oldStart = 1
		}
		if newStart < 0 {
			newStart = 1
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		b.WriteString(body.String())
	}
	return b.String()
}

func inferOtherStart(ops []diffOp, idx int, needOld bool) int {
	for i := idx; i >= 0; i-- {
		if needOld && ops[i].kind != diffOpIns {
			return ops[i].a + 1
		}
		if !needOld && ops[i].kind != diffOpDel {
			return ops[i].b + 1
		}
	}
	return 1
}

// PatchFileEntry represents one file section inside a parsed unified .patch / .diff document.
type PatchFileEntry struct {
	OldPath string      `json:"oldPath"`
	NewPath string      `json:"newPath"`
	Added   int         `json:"added"`
	Deleted int         `json:"deleted"`
	Hunks   []PatchHunk `json:"hunks"`
}

// PatchHunk represents one @@ ... @@ hunk in a unified patch file.
type PatchHunk struct {
	Header string      `json:"header"`
	Lines  []PatchLine `json:"lines"`
}

// PatchLine is a single line inside a patch hunk.
type PatchLine struct {
	Kind   byte   `json:"kind"` // ' ' | '+' | '-'
	OldNum int    `json:"oldNum"`
	NewNum int    `json:"newNum"`
	Text   string `json:"text"`
}

// ParseUnifiedPatch parses a multi-file unified diff (.patch / .diff) into structured entries.
func ParseUnifiedPatch(raw string) []PatchFileEntry {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var files []PatchFileEntry
	var curFile *PatchFileEntry
	var curHunk *PatchHunk
	oldLine, newLine := 0, 0
	oldRemain, newRemain := 0, 0

	flushFile := func() {
		if curFile != nil {
			if curHunk != nil {
				curFile.Hunks = append(curFile.Hunks, *curHunk)
				curHunk = nil
			}
			files = append(files, *curFile)
			curFile = nil
		}
	}

	for _, line := range lines {
		switch {
		case oldRemain <= 0 && newRemain <= 0 && strings.HasPrefix(line, "--- "):
			flushFile()
			curFile = &PatchFileEntry{OldPath: strings.TrimSpace(strings.TrimPrefix(line, "--- "))}
		case oldRemain <= 0 && newRemain <= 0 && strings.HasPrefix(line, "+++ ") && curFile != nil:
			curFile.NewPath = strings.TrimSpace(strings.TrimPrefix(line, "+++ "))
		case strings.HasPrefix(line, "@@ "):
			if curFile == nil {
				curFile = &PatchFileEntry{OldPath: "left", NewPath: "right"}
			}
			if curHunk != nil {
				curFile.Hunks = append(curFile.Hunks, *curHunk)
			}
			curHunk = &PatchHunk{Header: line}
			oldLine, newLine = parseHunkHeaderStarts(line)
			parts := strings.Fields(line)
			if len(parts) >= 3 {
				oldRemain = hunkCount(parts[1])
				newRemain = hunkCount(parts[2])
			}
		case curHunk != nil && len(line) > 0 && (oldRemain > 0 || newRemain > 0):
			if line[0] == 45 || line[0] == 32 {
				oldRemain--
			}
			if line[0] == 43 || line[0] == 32 {
				newRemain--
			}
			switch line[0] {
			case '+':
				curFile.Added++
				curHunk.Lines = append(curHunk.Lines, PatchLine{Kind: '+', NewNum: newLine, Text: line[1:]})
				newLine++
			case '-':
				curFile.Deleted++
				curHunk.Lines = append(curHunk.Lines, PatchLine{Kind: '-', OldNum: oldLine, Text: line[1:]})
				oldLine++
			case ' ':
				curHunk.Lines = append(curHunk.Lines, PatchLine{Kind: ' ', OldNum: oldLine, NewNum: newLine, Text: line[1:]})
				oldLine++
				newLine++
			}
		}
	}
	flushFile()
	return files
}

func hunkCount(s string) int {
	_, v, ok := strings.Cut(s, ",")
	if !ok {
		return 1
	}
	n, _ := strconv.Atoi(v)
	return n
}

func parseHunkHeaderStarts(hdr string) (int, int) {
	oldStart, newStart := 1, 1
	parts := strings.Fields(hdr)
	for _, p := range parts {
		if strings.HasPrefix(p, "-") {
			num := strings.TrimPrefix(p, "-")
			if c := strings.IndexByte(num, ','); c >= 0 {
				num = num[:c]
			}
			if v, err := strconv.Atoi(num); err == nil {
				oldStart = v
			}
		} else if strings.HasPrefix(p, "+") {
			num := strings.TrimPrefix(p, "+")
			if c := strings.IndexByte(num, ','); c >= 0 {
				num = num[:c]
			}
			if v, err := strconv.Atoi(num); err == nil {
				newStart = v
			}
		}
	}
	return oldStart, newStart
}

func endsLine(s string) bool { return strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\r") }
func joinEdited(lines []string, target, source string, atEnd bool) string {
	eol := DetectLineEnding(target)
	if eol == EOLUnknown {
		eol = DetectLineEnding(source)
	}
	s := joinLinesWithEOL(lines, eol)
	tail := endsLine(target)
	if atEnd || target == "" {
		tail = endsLine(source)
	}
	if tail {
		return s
	}
	if strings.HasSuffix(s, "\r\n") {
		return s[:len(s)-2]
	}
	if s != "" {
		return s[:len(s)-1]
	}
	return s
}

func copySortedRows(left, right string, rows []TextDiffRow, lr bool) string {
	dst := right
	src := left
	if !lr {
		dst, src = left, right
	}
	edits := append([]TextDiffRow(nil), rows...)
	pos := func(row TextDiffRow) int {
		if lr {
			return max(row.RightLineNum-1, row.RightInsert*boolInt(row.RightLineNum == 0))
		}
		return max(row.LeftLineNum-1, row.LeftInsert*boolInt(row.LeftLineNum == 0))
	}
	sort.SliceStable(edits, func(i, j int) bool { return pos(edits[i]) > pos(edits[j]) })
	for _, row := range edits {
		if lr {
			dst = CopySingleRowLeftToRight(src, dst, row)
		} else {
			dst = CopySingleRowRightToLeft(dst, src, row)
		}
	}
	return dst
}
func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
