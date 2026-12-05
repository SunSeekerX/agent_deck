package termkit

import (
	"hash/fnv"
	"strings"
)

// FingerprintOutputTail normalizes a bounded output tail before comparing terminal activity.
func FingerprintOutputTail(s string, maxTail int) (uint64, int) {
	if maxTail > 0 && len(s) > maxTail*2 {
		s = s[len(s)-maxTail*2:]
	}
	rawLines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	end := len(rawLines)
	for end > 0 && strings.TrimSpace(rawLines[end-1]) == "" {
		end--
	}
	var b strings.Builder
	for i := 0; i < end; i++ {
		trimmed := strings.TrimRight(rawLines[i], " \t\r")
		if trimmed == "" && b.Len() == 0 {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(trimmed)
	}
	norm := b.String()
	if maxTail > 0 && len(norm) > maxTail {
		norm = norm[len(norm)-maxTail:]
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(norm))
	return h.Sum64(), len(norm)
}
