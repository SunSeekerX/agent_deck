package compare

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// CompiledFilter evaluates Beyond Compare-compatible filename, folder, size, date, and alignment rules.
type CompiledFilter struct {
	cfg            FilterConfig
	includeFiles   []globRule
	excludeFiles   []globRule
	includeDirs    []globRule
	excludeDirs    []globRule
	alignOverrides []compiledAlignRule
}

type globRule struct {
	pattern string
	isPath  bool
}

type compiledAlignRule struct {
	pattern     string
	replacement string
	re          *regexp.Regexp
	regex       bool
}

// CompileFilter parses FilterConfig into an immutable matcher usable across concurrent workers.
func CompileFilter(cfg FilterConfig) *CompiledFilter {
	cf := &CompiledFilter{cfg: cfg}
	raw := strings.TrimSpace(cfg.NameFilter)
	if raw != "" {
		// Split by ';' or ',' (BC uses ';').
		tokens := strings.FieldsFunc(raw, func(r rune) bool {
			return r == ';' || r == '\n'
		})
		for _, tok := range tokens {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			exclude := false
			if strings.HasPrefix(tok, "-") {
				exclude = true
				tok = strings.TrimSpace(tok[1:])
			} else if strings.HasPrefix(tok, "+") {
				tok = strings.TrimSpace(tok[1:])
			}
			if tok == "" {
				continue
			}
			isDir := false
			if strings.HasSuffix(tok, `\`) || strings.HasSuffix(tok, "/") {
				isDir = true
				tok = strings.TrimRight(tok, `\/`)
			}
			if tok == "" {
				continue
			}
			norm := strings.ReplaceAll(tok, `\`, "/")
			norm = strings.TrimPrefix(norm, "./")
			if !cfg.CaseSensitive {
				norm = strings.ToLower(norm)
			}
			rule := globRule{
				pattern: norm,
				isPath:  strings.Contains(norm, "/"),
			}
			switch {
			case isDir && exclude:
				cf.excludeDirs = append(cf.excludeDirs, rule)
			case isDir && !exclude:
				cf.includeDirs = append(cf.includeDirs, rule)
			case !isDir && exclude:
				cf.excludeFiles = append(cf.excludeFiles, rule)
			default:
				cf.includeFiles = append(cf.includeFiles, rule)
			}
		}
	}

	for _, ov := range cfg.AlignmentOverride {
		if !ov.Enabled || strings.TrimSpace(ov.Pattern) == "" {
			continue
		}
		if ov.Regex {
			flags := ""
			if !cfg.CaseSensitive {
				flags = "(?i)"
			}
			if re, err := regexp.Compile(flags + ov.Pattern); err == nil {
				cf.alignOverrides = append(cf.alignOverrides, compiledAlignRule{
					pattern:     ov.Pattern,
					replacement: ov.Replacement,
					re:          re,
					regex:       true,
				})
			}
		} else {
			// Convert wildcard pattern (*.bak) to regex capture groups so replacement (*.txt) substitutes cleanly.
			re := wildcardToCaptureRegex(ov.Pattern, cfg.CaseSensitive)
			if re != nil {
				cf.alignOverrides = append(cf.alignOverrides, compiledAlignRule{
					pattern:     ov.Pattern,
					replacement: wildcardReplacementToRegex(ov.Replacement),
					re:          re,
					regex:       false,
				})
			}
		}
	}
	return cf
}

// MatchDir checks whether a relative directory path should be traversed/included.
func (cf *CompiledFilter) MatchDir(relPath string, hidden, system bool) bool {
	if cf == nil {
		return true
	}
	if cf.cfg.ExcludeHidden && hidden {
		return false
	}
	if cf.cfg.ExcludeSystem && system {
		return false
	}
	rel := normalizeRel(relPath)
	base := path.Base(rel)
	cmpRel, cmpBase := rel, base
	if !cf.cfg.CaseSensitive {
		cmpRel = strings.ToLower(rel)
		cmpBase = strings.ToLower(base)
	}
	for _, r := range cf.excludeDirs {
		if matchGlobRule(r, cmpRel, cmpBase) {
			return false
		}
	}
	if len(cf.includeDirs) > 0 {
		matched := false
		for _, r := range cf.includeDirs {
			if matchGlobRule(r, cmpRel, cmpBase) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// MatchFile checks whether a file passes name, size, timestamp, and attribute filters.
func (cf *CompiledFilter) MatchFile(relPath string, size int64, modTime time.Time, hidden, system bool) bool {
	if cf == nil {
		return true
	}
	if cf.cfg.ExcludeHidden && hidden {
		return false
	}
	if cf.cfg.ExcludeSystem && system {
		return false
	}
	if cf.cfg.MinSizeBytes > 0 && size < cf.cfg.MinSizeBytes {
		return false
	}
	if cf.cfg.MaxSizeBytes > 0 && size > cf.cfg.MaxSizeBytes {
		return false
	}
	if cf.cfg.ModifiedAfter != nil && !modTime.IsZero() && modTime.Before(*cf.cfg.ModifiedAfter) {
		return false
	}
	if cf.cfg.ModifiedBefore != nil && !modTime.IsZero() && modTime.After(*cf.cfg.ModifiedBefore) {
		return false
	}

	rel := normalizeRel(relPath)
	base := path.Base(rel)
	cmpRel, cmpBase := rel, base
	if !cf.cfg.CaseSensitive {
		cmpRel = strings.ToLower(rel)
		cmpBase = strings.ToLower(base)
	}
	for _, r := range cf.excludeFiles {
		if matchGlobRule(r, cmpRel, cmpBase) {
			return false
		}
	}
	if len(cf.includeFiles) > 0 {
		matched := false
		for _, r := range cf.includeFiles {
			if matchGlobRule(r, cmpRel, cmpBase) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// AlignKey maps a left relative path through AlignmentOverrides to find its aligned key on the right side.
func (cf *CompiledFilter) AlignKey(relPath string, alignDifferentCase bool) string {
	norm := normalizeRel(relPath)
	if cf != nil && len(cf.alignOverrides) > 0 {
		dir := path.Dir(norm)
		base := path.Base(norm)
		for _, ov := range cf.alignOverrides {
			if ov.re != nil && ov.re.MatchString(base) {
				mapped := ov.re.ReplaceAllString(base, ov.replacement)
				if mapped != "" {
					if dir == "." || dir == "" {
						norm = mapped
					} else {
						norm = dir + "/" + mapped
					}
					break
				}
			}
		}
	}
	if alignDifferentCase {
		return strings.ToLower(norm)
	}
	return norm
}

func matchGlobRule(r globRule, cmpRel, cmpBase string) bool {
	target := cmpBase
	if r.isPath {
		target = cmpRel
	}
	if ok, err := path.Match(r.pattern, target); err == nil && ok {
		return true
	}
	// Also check filepath.Match for simple patterns and segment matching.
	if !r.isPath && strings.Contains(cmpRel, "/") {
		for _, seg := range strings.Split(cmpRel, "/") {
			if ok, err := filepath.Match(r.pattern, seg); err == nil && ok {
				return true
			}
		}
	}
	return false
}

func wildcardToCaptureRegex(pat string, caseSensitive bool) *regexp.Regexp {
	var b strings.Builder
	if !caseSensitive {
		b.WriteString("(?i)")
	}
	b.WriteByte('^')
	for i := 0; i < len(pat); i++ {
		switch pat[i] {
		case '*':
			b.WriteString("(.*)")
		case '?':
			b.WriteString("(.)")
		default:
			b.WriteString(regexp.QuoteMeta(pat[i : i+1]))
		}
	}
	b.WriteByte('$')
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil
	}
	return re
}

func wildcardReplacementToRegex(rep string) string {
	var b strings.Builder
	group := 1
	for i := 0; i < len(rep); i++ {
		switch rep[i] {
		case '*', '?':
			b.WriteByte('$')
			b.WriteString(itoaSimple(group))
			group++
		case '$':
			b.WriteString("$$")
		default:
			b.WriteByte(rep[i])
		}
	}
	return b.String()
}

func itoaSimple(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func normalizeRel(rel string) string {
	s := strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/")
	s = strings.TrimPrefix(s, "./")
	s = strings.Trim(s, "/")
	if s == "." {
		return ""
	}
	return s
}
