package compare

import (
	"sort"
	"strings"
)

// MergeChunkKind classifies each section in a 3-Way Text Merge.
type MergeChunkKind string

const (
	MergeChunkEqual     MergeChunkKind = "equal"
	MergeChunkLeftOnly  MergeChunkKind = "left_only"
	MergeChunkRightOnly MergeChunkKind = "right_only"
	MergeChunkBothSame  MergeChunkKind = "both_same"
	MergeChunkConflict  MergeChunkKind = "conflict"
)

// MergeChoice records which version(s) the user selected for a merge chunk.
type MergeChoice string

const (
	ChoiceAuto          MergeChoice = "auto"
	ChoiceLeft          MergeChoice = "left"
	ChoiceRight         MergeChoice = "right"
	ChoiceBase          MergeChoice = "base"
	ChoiceLeftThenRight MergeChoice = "left_right"
	ChoiceRightThenLeft MergeChoice = "right_left"
	ChoiceCustom        MergeChoice = "custom"
)

// TextMergeChunk represents one synchronized block across Left, Center (Base), Right, and Output.
type TextMergeChunk struct {
	Index      int            `json:"index"`
	Kind       MergeChunkKind `json:"kind"`
	Choice     MergeChoice    `json:"choice"`
	Resolved   bool           `json:"resolved"`
	LeftLines  []string       `json:"leftLines"`
	BaseLines  []string       `json:"baseLines"`
	RightLines []string       `json:"rightLines"`
	CustomOut  []string       `json:"customOut,omitempty"`
	LeftStart  int            `json:"leftStart"`  // 1-based line number
	BaseStart  int            `json:"baseStart"`  // 1-based line number
	RightStart int            `json:"rightStart"` // 1-based line number
}

// EffectiveLines returns the output lines produced by this chunk under its current Choice.
func (c *TextMergeChunk) EffectiveLines() []string {
	switch c.Choice {
	case ChoiceLeft:
		return c.LeftLines
	case ChoiceRight:
		return c.RightLines
	case ChoiceBase:
		return c.BaseLines
	case ChoiceLeftThenRight:
		out := make([]string, 0, len(c.LeftLines)+len(c.RightLines))
		out = append(out, c.LeftLines...)
		out = append(out, c.RightLines...)
		return out
	case ChoiceRightThenLeft:
		out := make([]string, 0, len(c.RightLines)+len(c.LeftLines))
		out = append(out, c.RightLines...)
		out = append(out, c.LeftLines...)
		return out
	case ChoiceCustom:
		return c.CustomOut
	default:
		switch c.Kind {
		case MergeChunkLeftOnly, MergeChunkBothSame:
			return c.LeftLines
		case MergeChunkRightOnly:
			return c.RightLines
		case MergeChunkEqual:
			return c.BaseLines
		default:
			// Unresolved conflict defaults to standard conflict markers in raw export.
			out := make([]string, 0, len(c.LeftLines)+len(c.RightLines)+3)
			out = append(out, "<<<<<<< LEFT")
			out = append(out, c.LeftLines...)
			out = append(out, "=======")
			out = append(out, c.RightLines...)
			out = append(out, ">>>>>>> RIGHT")
			return out
		}
	}
}

// TextMergeResult holds the full 3-Way Text Merge state.
type TextMergeResult struct {
	FinalNewline  bool
	Chunks        []*TextMergeChunk `json:"chunks"`
	ConflictCount int               `json:"conflictCount"`
	LeftChanges   int               `json:"leftChanges"`
	RightChanges  int               `json:"rightChanges"`
	BothSame      int               `json:"bothSame"`
	EOL           LineEndingStyle   `json:"eol"`
}

// BuildOutput renders the merged output text from all chunks' current resolutions.
func (r *TextMergeResult) BuildOutput() string {
	var all []string
	for _, ch := range r.Chunks {
		all = append(all, ch.EffectiveLines()...)
	}
	out := joinLinesWithEOL(all, r.EOL)
	if r.FinalNewline {
		return out
	}
	return strings.TrimSuffix(strings.TrimSuffix(out, "\n"), "\r")
}

// UnresolvedConflicts returns how many conflict chunks remain unresolved.
func (r *TextMergeResult) UnresolvedConflicts() int {
	n := 0
	for _, ch := range r.Chunks {
		if ch.Kind == MergeChunkConflict && !ch.Resolved {
			n++
		}
	}
	return n
}

// ResolveChunk updates a chunk's resolution choice and marks it resolved.
func (r *TextMergeResult) ResolveChunk(idx int, choice MergeChoice, customText string) {
	if idx < 0 || idx >= len(r.Chunks) {
		return
	}
	ch := r.Chunks[idx]
	ch.Choice = choice
	ch.Resolved = choice != ChoiceAuto || ch.Kind != MergeChunkConflict
	if choice == ChoiceCustom {
		ch.CustomOut = splitLinesPreserve(customText, true)
	}
}

// MergeText3Way performs a true Base-anchored Diff3 merge of Left, Base (Center), and Right.
func MergeText3Way(leftText, baseText, rightText string, rules TextRuleConfig) *TextMergeResult {
	eol := DetectLineEnding(baseText)
	if eol == EOLUnknown {
		eol = DetectLineEnding(leftText)
	}
	if eol == EOLUnknown {
		eol = EOLLF
	}
	lLines := splitLinesPreserve(leftText, true)
	bLines := splitLinesPreserve(baseText, true)
	rLines := splitLinesPreserve(rightText, true)

	cr := compileTextRules(rules, "")
	normSlice := cr.normalizeLines
	bKeys := normSlice(bLines, false)
	lKeys := normSlice(lLines, true)
	rKeys := normSlice(rLines, false)

	// Map each Base line index to matching Left/Right indices via Myers Diff(Base, Side).
	opsBL := diffKeySlices(bKeys, lKeys)
	opsBR := diffKeySlices(bKeys, rKeys)

	type sideRange struct {
		baseStart, baseEnd int
		sideStart, sideEnd int
		changed            bool
	}
	extractRanges := func(ops []diffOp, sideLen int) []sideRange {
		var out []sideRange
		i := 0
		for i < len(ops) {
			if ops[i].kind == diffOpEq {
				b0, s0 := ops[i].a, ops[i].b
				for i < len(ops) && ops[i].kind == diffOpEq {
					i++
				}
				last := ops[i-1]
				out = append(out, sideRange{b0, last.a + 1, s0, last.b + 1, false})
				continue
			}
			b0, b1 := -1, -1
			s0, s1 := -1, -1
			for i < len(ops) && ops[i].kind != diffOpEq {
				if ops[i].kind == diffOpDel {
					if b0 < 0 {
						b0 = ops[i].a
					}
					b1 = ops[i].a + 1
				} else {
					if s0 < 0 {
						s0 = ops[i].b
					}
					s1 = ops[i].b + 1
				}
				i++
			}
			if b0 < 0 {
				if len(out) > 0 {
					b0 = out[len(out)-1].baseEnd
				} else {
					b0 = 0
				}
				b1 = b0
			}
			if s0 < 0 {
				if len(out) > 0 {
					s0 = out[len(out)-1].sideEnd
				} else {
					s0 = 0
				}
				s1 = s0
			}
			out = append(out, sideRange{b0, b1, s0, s1, true})
		}
		if len(out) == 0 && (len(bLines) > 0 || sideLen > 0) {
			out = append(out, sideRange{0, len(bLines), 0, sideLen, true})
		}
		return out
	}

	type edit struct {
		start, end, delta int
		left              bool
	}
	var changes []edit
	for side, ranges := range [][]sideRange{extractRanges(opsBL, len(lLines)), extractRanges(opsBR, len(rLines))} {
		for _, rg := range ranges {
			if rg.changed {
				changes = append(changes, edit{rg.baseStart, rg.baseEnd, (rg.sideEnd - rg.sideStart) - (rg.baseEnd - rg.baseStart), side == 0})
			}
		}
	}
	sort.SliceStable(changes, func(i, j int) bool {
		a, b := changes[i], changes[j]
		if a.start != b.start {
			return a.start < b.start
		}
		return a.end < b.end
	})
	tail := endsLine(baseText)
	if endsLine(leftText) != tail {
		tail = endsLine(leftText)
	} else {
		tail = endsLine(rightText)
	}
	res := &TextMergeResult{EOL: eol, FinalNewline: tail}
	bCur, lCur, rCur := 0, 0, 0

	emitRegion := func(bEnd, lEnd, rEnd int, equal bool) {
		if bEnd <= bCur && lEnd <= lCur && rEnd <= rCur {
			return
		}
		ch := &TextMergeChunk{
			Index:      len(res.Chunks),
			LeftLines:  append([]string(nil), lLines[lCur:lEnd]...),
			BaseLines:  append([]string(nil), bLines[bCur:bEnd]...),
			RightLines: append([]string(nil), rLines[rCur:rEnd]...),
			LeftStart:  lCur + 1,
			BaseStart:  bCur + 1,
			RightStart: rCur + 1,
		}
		if equal {
			ch.Kind = MergeChunkEqual
			ch.Choice = ChoiceBase
			ch.Resolved = true
		} else {
			lEqB := sliceEqual(lKeys[lCur:lEnd], bKeys[bCur:bEnd])
			rEqB := sliceEqual(rKeys[rCur:rEnd], bKeys[bCur:bEnd])
			lEqR := sliceEqual(lKeys[lCur:lEnd], rKeys[rCur:rEnd])
			switch {
			case lEqB && rEqB:
				ch.Kind = MergeChunkEqual
				ch.Choice = ChoiceBase
				ch.Resolved = true
			case !lEqB && rEqB:
				ch.Kind = MergeChunkLeftOnly
				ch.Choice = ChoiceLeft
				ch.Resolved = true
				res.LeftChanges++
			case lEqB && !rEqB:
				ch.Kind = MergeChunkRightOnly
				ch.Choice = ChoiceRight
				ch.Resolved = true
				res.RightChanges++
			case lEqR:
				ch.Kind = MergeChunkBothSame
				ch.Choice = ChoiceLeft
				ch.Resolved = true
				res.BothSame++
			default:
				ch.Kind = MergeChunkConflict
				ch.Choice = ChoiceAuto
				ch.Resolved = false
				res.ConflictCount++
			}
		}
		res.Chunks = append(res.Chunks, ch)
		bCur, lCur, rCur = bEnd, lEnd, rEnd
	}

	for i := 0; i < len(changes); {
		start, end := changes[i].start, changes[i].end
		if gap := start - bCur; gap > 0 {
			emitRegion(start, lCur+gap, rCur+gap, true)
		}
		dl, dr := 0, 0
		j := i
		for j < len(changes) {
			e := changes[j]
			if j > i && e.start >= end && !(end == start && e.start == start && e.end == start) {
				break
			}
			end = max(end, e.end)
			if e.left {
				dl += e.delta
			} else {
				dr += e.delta
			}
			j++
		}
		emitRegion(end, lCur+end-start+dl, rCur+end-start+dr, false)
		i = j
	}
	if bCur < len(bLines) || lCur < len(lLines) || rCur < len(rLines) {
		emitRegion(len(bLines), len(lLines), len(rLines), true)
	}

	return res
}

func sliceEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ParseGitConflictFile returns each side of a complete Git conflict file.
func ParseGitConflictFile(content string) (left, base, right string, hasConflicts bool) {
	l, b, r, merge := ParseGitConflictMerge(content)
	return l, b, r, merge != nil
}

// ParseGitConflictMerge retains the original conflict boundaries, including
// delete/modify conflicts without a base section.
func ParseGitConflictMerge(content string) (left, base, right string, merge *TextMergeResult) {
	lines := splitLinesPreserve(content, true)
	result := &TextMergeResult{EOL: DetectLineEnding(content), FinalNewline: endsLine(content)}
	var l, b, r []string
	add := func(kind MergeChunkKind, ll, bb, rr []string) {
		if kind == MergeChunkEqual && len(ll) == 0 {
			return
		}
		ch := &TextMergeChunk{Index: len(result.Chunks), Kind: kind, Choice: ChoiceAuto, Resolved: kind == MergeChunkEqual,
			LeftStart: len(l) + 1, BaseStart: len(b) + 1, RightStart: len(r) + 1, LeftLines: ll, BaseLines: bb, RightLines: rr}
		result.Chunks = append(result.Chunks, ch)
		l, b, r = append(l, ll...), append(b, bb...), append(r, rr...)
	}
	marker := func(line, token string) bool {
		return line == token || strings.HasPrefix(line, token+" ") || strings.HasPrefix(line, token+"\t")
	}
	state, start := 0, 0
	var ll, bb []string
	for i, line := range lines {
		switch {
		case marker(line, "<<<<<<<"):
			if state != 0 {
				return "", "", "", nil
			}
			add(MergeChunkEqual, lines[start:i], lines[start:i], lines[start:i])
			ll, bb = nil, nil
			state, start = 1, i+1
		case state != 0 && marker(line, "|||||||"):
			if state != 1 {
				return "", "", "", nil
			}
			ll = lines[start:i]
			state, start = 2, i+1
		case state != 0 && line == "=======":
			switch state {
			case 1:
				ll = lines[start:i]
			case 2:
				bb = lines[start:i]
			default:
				return "", "", "", nil
			}
			state, start = 3, i+1
		case marker(line, ">>>>>>>"):
			if state != 3 {
				return "", "", "", nil
			}
			add(MergeChunkConflict, ll, bb, lines[start:i])
			result.ConflictCount++
			state, start = 0, i+1
		}
	}
	if state != 0 || result.ConflictCount == 0 {
		return "", "", "", nil
	}
	add(MergeChunkEqual, lines[start:], lines[start:], lines[start:])
	render := func(lines []string) string {
		s := joinLinesWithEOL(lines, result.EOL)
		if !result.FinalNewline {
			s = strings.TrimSuffix(strings.TrimSuffix(s, "\n"), "\r")
		}
		return s
	}
	return render(l), render(b), render(r), result
}
