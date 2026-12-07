package secguard

import (
	"strings"
	"unicode/utf8"
)

// UnicodeScanResult summarizes invisible, tag-smuggling, and BiDi control characters found in text.
type UnicodeScanResult struct {
	TotalCount         int
	TagCount           int // Unicode Tags block U+E0000..U+E007F (Rules File Backdoor)
	VariationSuppCount int // Variation Selectors Supplement U+E0100..U+E01EF
	BidiCount          int // Trojan Source BiDi override/isolate controls
	ZeroWidthCount     int // Zero-width and invisible join/format characters
	Lines              []int
	DecodedTagPreview  string // Best-effort ASCII decoding of U+E0020..U+E007E tag payload
}

// HasFindings reports whether any suspicious invisible Unicode characters were found.
func (r UnicodeScanResult) HasFindings() bool {
	return r.TotalCount > 0
}

// HasHighRisk reports whether tag smuggling or BiDi overrides were detected.
func (r UnicodeScanResult) HasHighRisk() bool {
	return r.TagCount > 0 || r.VariationSuppCount > 0 || r.BidiCount > 0
}

func isUnicodeTagRune(r rune) bool {
	return r >= 0xE0000 && r <= 0xE007F
}

func isVariationSelectorSupp(r rune) bool {
	return r >= 0xE0100 && r <= 0xE01EF
}

func isBidiControlRune(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x061C
}

func isZeroWidthRune(r rune) bool {
	return (r >= 0x200B && r <= 0x200F) || r == 0x2060 || r == 0xFEFF
}

func isEmojiOrPictograph(r rune) bool {
	return (r >= 0x1F300 && r <= 0x1FAFF) ||
		(r >= 0x2600 && r <= 0x27BF) ||
		(r >= 0x1F1E6 && r <= 0x1F1FF) ||
		r == 0xFE0F || r == 0x20E3
}

// ScanInvisibleUnicode inspects text for Unicode Tag smuggling, Variation Selector Supplement
// smuggling, BiDi Trojan Source controls, and suspicious zero-width characters.
// Leading UTF-8 BOM (offset 0) and standard Emoji ZWJ sequences are ignored to prevent false positives.
func ScanInvisibleUnicode(text string) UnicodeScanResult {
	var res UnicodeScanResult
	if text == "" {
		return res
	}
	line := 1
	lastRecordedLine := 0
	var decodedTags strings.Builder

	recordLine := func() {
		if line != lastRecordedLine && len(res.Lines) < 32 {
			res.Lines = append(res.Lines, line)
			lastRecordedLine = line
		}
	}

	var prevRune rune
	hasPrev := false
	for i := 0; i < len(text); {
		b := text[i]
		if b < utf8.RuneSelf {
			if b == '\n' {
				line++
			}
			prevRune = rune(b)
			hasPrev = true
			i++
			continue
		}
		r, sz := utf8.DecodeRuneInString(text[i:])
		if i == 0 && r == 0xFEFF {
			prevRune = r
			hasPrev = true
			i += sz
			continue
		}
		switch {
		case isUnicodeTagRune(r):
			res.TagCount++
			res.TotalCount++
			recordLine()
			if r >= 0xE0020 && r <= 0xE007E && decodedTags.Len() < 160 {
				decodedTags.WriteByte(byte(r - 0xE0000))
			}
		case isVariationSelectorSupp(r):
			res.VariationSuppCount++
			res.TotalCount++
			recordLine()
		case isBidiControlRune(r):
			res.BidiCount++
			res.TotalCount++
			recordLine()
		case isZeroWidthRune(r):
			// Preserve legitimate Emoji ZWJ ligatures (e.g., family/profession emoji).
			if r == 0x200D && hasPrev && i+sz < len(text) && isEmojiOrPictograph(prevRune) {
				nextR, _ := utf8.DecodeRuneInString(text[i+sz:])
				if isEmojiOrPictograph(nextR) {
					prevRune = r
					hasPrev = true
					i += sz
					continue
				}
			}
			res.ZeroWidthCount++
			res.TotalCount++
			recordLine()
		}
		prevRune = r
		hasPrev = true
		i += sz
	}
	res.DecodedTagPreview = strings.TrimSpace(decodedTags.String())
	return res
}

// StripInvisibleUnicode removes all suspicious invisible Unicode characters detected by
// ScanInvisibleUnicode while keeping leading UTF-8 BOM and legitimate Emoji ZWJ sequences intact.
func StripInvisibleUnicode(text string) (cleaned string, removed int) {
	if text == "" {
		return "", 0
	}
	runes := []rune(text)
	var b strings.Builder
	b.Grow(len(text))

	for i, r := range runes {
		if i == 0 && r == 0xFEFF {
			b.WriteRune(r)
			continue
		}
		if isUnicodeTagRune(r) || isVariationSelectorSupp(r) || isBidiControlRune(r) {
			removed++
			continue
		}
		if isZeroWidthRune(r) {
			if r == 0x200D && i > 0 && i+1 < len(runes) &&
				isEmojiOrPictograph(runes[i-1]) && isEmojiOrPictograph(runes[i+1]) {
				b.WriteRune(r)
				continue
			}
			removed++
			continue
		}
		b.WriteRune(r)
	}
	if removed == 0 {
		return text, 0
	}
	return b.String(), removed
}
