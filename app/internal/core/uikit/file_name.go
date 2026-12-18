package uikit

import "strings"

// DisplayFileName decodes DrvFS escapes for display only. A decoded backslash
// can be part of a single NTFS file name; never use this result for file I/O.
func DisplayFileName(raw string) string {
	if strings.IndexByte(raw, 0xef) < 0 {
		return raw
	}
	return strings.Map(func(r rune) rune {
		switch r - 0xf000 {
		case ':', '\\', '*', '?', '"', '<', '>', '|', ' ', '.':
			return r - 0xf000
		}
		return r
	}, raw)
}
