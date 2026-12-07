package fuzzy

import (
	"sort"
	"strings"
	"unicode"
)

// Junegunn fzf V2 / Windows Terminal Smith-Waterman scoring weights.
const (
	ScoreMatch               = 16
	ScoreGapStart            = -3
	ScoreGapExtension        = -1
	BoundaryBonus            = 8
	CamelCaseBonus           = 7
	BonusConsecutive         = 4
	BonusFirstCharMultiplier = 2
)

const negInf = -1 << 28

const (
	tbPredIsMatch  uint8 = 1 << 0
	tbGapFromMatch uint8 = 1 << 1
)

// Result holds the fuzzy match score and sorted UTF-8 rune indices matched in text.
type Result struct {
	Score     int
	Positions []int
}

// Span represents a contiguous matched or unmatched substring for UI highlight rendering.
type Span struct {
	Text    string
	Matched bool
}

// Ranked pairs a matched item with its fuzzy match score, matched rune positions, and original index.
type Ranked[T any] struct {
	Item      T
	Score     int
	Positions []int
	Index     int
}

type charClass uint8

const (
	charWhite charClass = iota
	charDelimiter
	charNonWord
	charLower
	charUpper
	charDigit
	charOther
)

func classifyRune(r rune) charClass {
	if unicode.IsSpace(r) {
		return charWhite
	}
	switch r {
	case '/', '\\', '-', '_', '.':
		return charDelimiter
	}
	if unicode.IsLower(r) {
		return charLower
	}
	if unicode.IsUpper(r) {
		return charUpper
	}
	if unicode.IsDigit(r) {
		return charDigit
	}
	if unicode.IsLetter(r) {
		return charOther
	}
	return charNonWord
}

func isWordClass(c charClass) bool {
	return c == charLower || c == charUpper || c == charDigit || c == charOther
}

func bonusForClasses(prev, curr charClass) int {
	if curr == charWhite {
		return 0
	}
	if prev == charWhite || prev == charDelimiter {
		if curr != charDelimiter {
			return BoundaryBonus
		}
		return 0
	}
	if prev == charNonWord {
		if isWordClass(curr) {
			return BoundaryBonus - 1
		}
		return 0
	}
	if prev == charLower && curr == charUpper {
		return CamelCaseBonus
	}
	if prev != charDigit && curr == charDigit {
		return CamelCaseBonus
	}
	return 0
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func isASCIISpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f'
}

func foldASCIIByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func asciiSubseqMatch(tok, text string) bool {
	m := len(tok)
	n := len(text)
	if m == 0 {
		return true
	}
	if m > n {
		return false
	}
	pidx := 0
	want := foldASCIIByte(tok[0])
	for ti := 0; ti < n; ti++ {
		if foldASCIIByte(text[ti]) == want {
			pidx++
			if pidx == m {
				return true
			}
			want = foldASCIIByte(tok[pidx])
		}
	}
	return false
}

func asciiLowerSubseqMatch(lowerTok, text string) bool {
	m := len(lowerTok)
	n := len(text)
	if m == 0 {
		return true
	}
	if m > n {
		return false
	}
	pidx := 0
	want := lowerTok[0]
	for ti := 0; ti < n; ti++ {
		if foldASCIIByte(text[ti]) == want {
			pidx++
			if pidx == m {
				return true
			}
			want = lowerTok[pidx]
		}
	}
	return false
}

// Match performs a case-insensitive fzf V2 Smith-Waterman fuzzy match of pattern against text.
// Whitespace-separated tokens in pattern are evaluated with AND semantics: all tokens must match,
// scores are summed, and matched rune positions are deduplicated and sorted ascending.
// An empty or whitespace-only pattern matches any text with score 0 and nil positions.
func Match(pattern, text string) (Result, bool) {
	if isASCII(pattern) {
		hasToken := false
		textASCII := isASCII(text)
		i := 0
		n := len(pattern)
		for i < n {
			for i < n && isASCIISpace(pattern[i]) {
				i++
			}
			if i >= n {
				break
			}
			start := i
			for i < n && !isASCIISpace(pattern[i]) {
				i++
			}
			hasToken = true
			if text == "" {
				return Result{}, false
			}
			if textASCII && !asciiSubseqMatch(pattern[start:i], text) {
				return Result{}, false
			}
		}
		if !hasToken {
			return Result{}, true
		}
	}

	tokens := strings.Fields(pattern)
	if len(tokens) == 0 {
		return Result{}, true
	}
	if text == "" {
		return Result{}, false
	}

	runeTokens := make([][]rune, len(tokens))
	for i, tok := range tokens {
		runeTokens[i] = toLowerRunes(tok)
	}
	return matchPreparedRunes(runeTokens, text)
}

func matchPreparedRunes(runeTokens [][]rune, text string) (Result, bool) {
	textRunes := []rune(text)
	n := len(textRunes)
	textLower := make([]rune, n)
	bonuses := make([]int, n)

	prevClass := charWhite
	for i, r := range textRunes {
		textLower[i] = unicode.ToLower(r)
		currClass := classifyRune(r)
		bonuses[i] = bonusForClasses(prevClass, currClass)
		prevClass = currClass
	}

	if len(runeTokens) == 1 {
		return matchSingleToken(runeTokens[0], textLower, bonuses)
	}

	totalScore := 0
	var allPos []int
	for _, pat := range runeTokens {
		res, ok := matchSingleToken(pat, textLower, bonuses)
		if !ok {
			return Result{}, false
		}
		totalScore += res.Score
		allPos = append(allPos, res.Positions...)
	}

	if len(allPos) > 1 {
		sort.Ints(allPos)
		dst := 1
		for i := 1; i < len(allPos); i++ {
			if allPos[i] != allPos[dst-1] {
				allPos[dst] = allPos[i]
				dst++
			}
		}
		allPos = allPos[:dst]
	}

	return Result{Score: totalScore, Positions: allPos}, true
}

func toLowerRunes(s string) []rune {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		out = append(out, unicode.ToLower(r))
	}
	return out
}

func matchSingleToken(pat, textLower []rune, bonuses []int) (Result, bool) {
	m := len(pat)
	n := len(textLower)
	if m == 0 {
		return Result{}, true
	}
	if m > n {
		return Result{}, false
	}

	// Fast subsequence pre-filter and bounding window [sidx, eidx].
	pidx := 0
	sidx := -1
	for ti := 0; ti < n && pidx < m; ti++ {
		if textLower[ti] == pat[pidx] {
			if pidx == 0 {
				sidx = ti
			}
			pidx++
		}
	}
	if pidx < m {
		return Result{}, false
	}

	eidx := n - 1
	lastPat := pat[m-1]
	for eidx >= sidx+m-1 && textLower[eidx] != lastPat {
		eidx--
	}

	width := eidx - sidx + 1
	// Guard against pathological inputs exhausting memory on giant documents.
	if m*width > 4_000_000 {
		return matchGreedyFallback(pat, textLower, bonuses, sidx, eidx)
	}

	prevM := make([]int, width)
	currM := make([]int, width)
	prevG := make([]int, width)
	currG := make([]int, width)
	prevB := make([]int, width)
	currB := make([]int, width)
	tb := make([]uint8, m*width)

	// Row 0: match pat[0] with FirstCharMultiplier on boundary/camel bonuses.
	p0 := pat[0]
	for col := 0; col < width; col++ {
		idx := sidx + col
		if textLower[idx] == p0 {
			b := bonuses[idx]
			currM[col] = ScoreMatch + b*BonusFirstCharMultiplier
			currB[col] = b
		} else {
			currM[col] = negInf
			currB[col] = 0
		}

		if col == 0 {
			currG[col] = negInf
		} else {
			openGap := negInf
			if currM[col-1] > negInf {
				openGap = currM[col-1] + ScoreGapStart
			}
			extGap := negInf
			if currG[col-1] > negInf {
				extGap = currG[col-1] + ScoreGapExtension
			}
			if openGap >= extGap && openGap > negInf {
				currG[col] = openGap
				tb[col] |= tbGapFromMatch
			} else if extGap > negInf {
				currG[col] = extGap
			} else {
				currG[col] = negInf
			}
		}
	}

	// Rows 1..m-1: Gotoh affine-gap Smith-Waterman with consecutive run bonus inheritance.
	for i := 1; i < m; i++ {
		prevM, currM = currM, prevM
		prevG, currG = currG, prevG
		prevB, currB = currB, prevB

		rowOff := i * width
		pi := pat[i]
		for col := 0; col < i; col++ {
			currM[col] = negInf
			currG[col] = negInf
			currB[col] = 0
		}
		for col := i; col < width; col++ {
			idx := sidx + col
			b := bonuses[idx]

			if textLower[idx] == pi {
				scoreConsec := negInf
				consecRunBonus := b
				if prevM[col-1] > negInf {
					fb := prevB[col-1]
					if b >= BoundaryBonus && b > fb {
						fb = b
					}
					eff := b
					if fb > eff {
						eff = fb
					}
					if BonusConsecutive > eff {
						eff = BonusConsecutive
					}
					scoreConsec = prevM[col-1] + ScoreMatch + eff
					consecRunBonus = fb
				}

				scoreGap := negInf
				if prevG[col-1] > negInf {
					scoreGap = prevG[col-1] + ScoreMatch + b
				}

				if scoreConsec >= scoreGap && scoreConsec > negInf {
					currM[col] = scoreConsec
					currB[col] = consecRunBonus
					tb[rowOff+col] |= tbPredIsMatch
				} else if scoreGap > negInf {
					currM[col] = scoreGap
					currB[col] = b
				} else {
					currM[col] = negInf
					currB[col] = 0
				}
			} else {
				currM[col] = negInf
				currB[col] = 0
			}

			if col == i {
				currG[col] = negInf
			} else {
				openGap := negInf
				if currM[col-1] > negInf {
					openGap = currM[col-1] + ScoreGapStart
				}
				extGap := negInf
				if currG[col-1] > negInf {
					extGap = currG[col-1] + ScoreGapExtension
				}
				if openGap >= extGap && openGap > negInf {
					currG[col] = openGap
					tb[rowOff+col] |= tbGapFromMatch
				} else if extGap > negInf {
					currG[col] = extGap
				} else {
					currG[col] = negInf
				}
			}
		}
	}

	bestScore := negInf
	bestCol := -1
	for col := m - 1; col < width; col++ {
		if currM[col] > bestScore {
			bestScore = currM[col]
			bestCol = col
		}
	}
	if bestCol < 0 || bestScore <= negInf {
		return Result{}, false
	}

	positions := make([]int, m)
	i := m - 1
	col := bestCol
	inMatch := true
	for i >= 0 {
		if inMatch {
			positions[i] = sidx + col
			if i == 0 {
				break
			}
			inMatch = (tb[i*width+col] & tbPredIsMatch) != 0
			i--
			col--
		} else {
			inMatch = (tb[i*width+col] & tbGapFromMatch) != 0
			col--
		}
	}

	return Result{Score: bestScore, Positions: positions}, true
}

func matchGreedyFallback(pat, textLower []rune, bonuses []int, sidx, eidx int) (Result, bool) {
	m := len(pat)
	positions := make([]int, 0, m)
	score := 0
	pidx := 0
	prevMatched := -2
	runBonus := 0

	for idx := sidx; idx <= eidx && pidx < m; idx++ {
		if textLower[idx] != pat[pidx] {
			continue
		}
		b := bonuses[idx]
		if pidx == 0 {
			score += ScoreMatch + b*BonusFirstCharMultiplier
			runBonus = b
		} else if idx == prevMatched+1 {
			if b >= BoundaryBonus && b > runBonus {
				runBonus = b
			}
			eff := b
			if runBonus > eff {
				eff = runBonus
			}
			if BonusConsecutive > eff {
				eff = BonusConsecutive
			}
			score += ScoreMatch + eff
		} else {
			gap := idx - prevMatched - 1
			score += ScoreGapStart + (gap-1)*ScoreGapExtension + ScoreMatch + b
			runBonus = b
		}
		positions = append(positions, idx)
		prevMatched = idx
		pidx++
	}
	if pidx < m {
		return Result{}, false
	}
	return Result{Score: score, Positions: positions}, true
}

// HighlightSpans splits text into contiguous matched/unmatched spans according to UTF-8 rune indices.
// Concatenating Span.Text across the returned slice always reproduces text identically.
func HighlightSpans(text string, positions []int) []Span {
	if text == "" {
		return nil
	}
	if len(positions) == 0 {
		return []Span{{Text: text, Matched: false}}
	}

	runes := []rune(text)
	n := len(runes)
	matched := make([]bool, n)
	hasMatch := false
	for _, pos := range positions {
		if pos >= 0 && pos < n {
			matched[pos] = true
			hasMatch = true
		}
	}
	if !hasMatch {
		return []Span{{Text: text, Matched: false}}
	}

	spans := make([]Span, 0, 8)
	start := 0
	cur := matched[0]
	for i := 1; i < n; i++ {
		if matched[i] != cur {
			spans = append(spans, Span{Text: string(runes[start:i]), Matched: cur})
			start = i
			cur = matched[i]
		}
	}
	spans = append(spans, Span{Text: string(runes[start:]), Matched: cur})
	return spans
}

type compiledPattern struct {
	empty            bool
	allASCII         bool
	asciiLowerTokens []string
	runeTokens       [][]rune
}

func compilePattern(pattern string) compiledPattern {
	tokens := strings.Fields(pattern)
	if len(tokens) == 0 {
		return compiledPattern{empty: true}
	}
	cp := compiledPattern{
		allASCII:   isASCII(pattern),
		runeTokens: make([][]rune, len(tokens)),
	}
	if cp.allASCII {
		cp.asciiLowerTokens = make([]string, len(tokens))
		for i, tok := range tokens {
			cp.asciiLowerTokens[i] = strings.ToLower(tok)
			cp.runeTokens[i] = toLowerRunes(tok)
		}
	} else {
		for i, tok := range tokens {
			cp.runeTokens[i] = toLowerRunes(tok)
		}
	}
	return cp
}

func (p *compiledPattern) preScreenASCII(text string) bool {
	if !p.allASCII || !isASCII(text) {
		return true
	}
	for _, tok := range p.asciiLowerTokens {
		if !asciiLowerSubseqMatch(tok, text) {
			return false
		}
	}
	return true
}

// Rank filters and ranks items matching pattern using textFn, ordered by descending fuzzy score.
// Ties preserve the original item order.
func Rank[T any](pattern string, items []T, textFn func(T) string) []Ranked[T] {
	if textFn == nil || len(items) == 0 {
		return nil
	}
	cp := compilePattern(pattern)
	if cp.empty {
		out := make([]Ranked[T], len(items))
		for i, item := range items {
			out[i] = Ranked[T]{
				Item:  item,
				Index: i,
			}
		}
		return out
	}
	out := make([]Ranked[T], 0, min(len(items), 32))
	for i, item := range items {
		text := textFn(item)
		if text == "" || !cp.preScreenASCII(text) {
			continue
		}
		res, ok := matchPreparedRunes(cp.runeTokens, text)
		if !ok {
			continue
		}
		out = append(out, Ranked[T]{
			Item:      item,
			Score:     res.Score,
			Positions: res.Positions,
			Index:     i,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Score > out[j].Score
	})
	return out
}
