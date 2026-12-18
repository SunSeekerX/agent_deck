package assistant

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	appcfg "agent_deck/internal/core/config"
	"gopkg.in/yaml.v3"
)

const (
	maxProjectInstructionsBytes = 64 << 10 // 64 KiB total combined budget
	maxSkillScanDirsPerRoot     = 128
	maxSkillMetaReadBytes       = 64 << 10
	maxSkillBodyBytes           = 48 << 10 // 48 KiB per loaded SKILL.md
	maxSkillsCatalogPromptBytes = 16 << 10
	maxMemoryPromptPerScope     = 16 << 10 // 16 KiB per scope in system prompt
	maxMemoryFileBytes          = 32 << 10 // 32 KiB per scope on disk
	maxMemorySearchOutputBytes  = 16 << 10
	maxMemorySearchMatches      = 200
)

var memoryWriteMu sync.Mutex

// RuleSource describes one loaded AGENTS.md / CLAUDE.md instruction file.
type RuleSource struct {
	Path  string `json:"path"`
	Scope string `json:"scope"`
	Bytes int    `json:"bytes"`
}

// ProjectInstructions contains cascading user/repo/workspace instruction sources
// and their combined, budget-enforced prompt text.
type ProjectInstructions struct {
	Sources  []RuleSource `json:"sources,omitempty"`
	Combined string       `json:"combined,omitempty"`
}

type ruleCandidate struct {
	path  string
	scope string
}

// LoadProjectInstructions discovers and merges AGENTS.md / CLAUDE.md instructions in
// cascading precedence order:
//  1. Optional user global rules (<userHome>/.agent_deck/AGENTS.md, <userHome>/.claude/CLAUDE.md)
//  2. Nearest .git ancestor down to workDir (or workDir alone if outside git), checking
//     AGENTS.md, CLAUDE.md, AGENTS.local.md, CLAUDE.local.md in each directory.
//
// Identical file contents are deduplicated by SHA-256 and total combined output is capped at 64 KiB.
func LoadProjectInstructions(workDir, userHome string) ProjectInstructions {
	var candidates []ruleCandidate

	if home := strings.TrimSpace(userHome); home != "" {
		if absHome, err := filepath.Abs(filepath.Clean(home)); err == nil && absHome != "" {
			candidates = append(candidates,
				ruleCandidate{path: filepath.Join(absHome, ".agent_deck", "AGENTS.md"), scope: "user"},
				ruleCandidate{path: filepath.Join(absHome, ".claude", "CLAUDE.md"), scope: "user"},
			)
		}
	}

	if wd := strings.TrimSpace(workDir); wd != "" {
		if absWork, err := filepath.Abs(filepath.Clean(wd)); err == nil && absWork != "" {
			if info, statErr := os.Stat(absWork); statErr == nil && info.IsDir() {
				chain, gitRoot := collectInstructionDirChain(absWork)
				fileNames := []string{"AGENTS.md", "CLAUDE.md", "AGENTS.local.md", "CLAUDE.local.md"}
				for _, dir := range chain {
					scope := classifyInstructionScope(dir, gitRoot, absWork)
					for _, name := range fileNames {
						candidates = append(candidates, ruleCandidate{
							path:  filepath.Join(dir, name),
							scope: scope,
						})
					}
				}
			}
		}
	}

	if len(candidates) == 0 {
		return ProjectInstructions{}
	}

	const (
		openTag     = "<project_instructions>\n"
		closeTag    = "\n</project_instructions>"
		truncNotice = "\n... [project instructions truncated to 64 KiB budget]"
	)
	innerLimit := maxProjectInstructionsBytes - len(openTag) - len(closeTag)

	seenPaths := make(map[string]bool, len(candidates))
	seenHashes := make(map[[32]byte]bool, len(candidates))
	var sources []RuleSource
	var body strings.Builder

	for _, cand := range candidates {
		pathKey := canonicalPathKey(cand.path)
		if pathKey == "" || seenPaths[pathKey] {
			continue
		}
		seenPaths[pathKey] = true

		text, ok := readBoundedTextFile(cand.path, maxProjectInstructionsBytes+4096)
		if !ok {
			continue
		}
		text = normalizeRuleText(text)
		if text == "" {
			continue
		}

		sum := sha256.Sum256([]byte(text))
		if seenHashes[sum] {
			continue
		}
		seenHashes[sum] = true

		sep := ""
		if body.Len() > 0 {
			sep = "\n\n"
		}
		header := fmt.Sprintf("<!-- Source: %s (scope: %s) -->\n", filepath.ToSlash(cand.path), cand.scope)

		if body.Len()+len(sep)+len(header)+len(text) <= innerLimit {
			body.WriteString(sep)
			body.WriteString(header)
			body.WriteString(text)
			sources = append(sources, RuleSource{
				Path:  cand.path,
				Scope: cand.scope,
				Bytes: len(text),
			})
			continue
		}

		// Remaining budget cannot fit the full section; include as much valid UTF-8 prefix
		// as fits while preserving space for the truncation notice.
		avail := innerLimit - len(truncNotice) - body.Len() - len(sep) - len(header)
		if avail > 0 {
			clipped := strings.TrimRight(capUTF8Bytes(text, avail), "\n")
			if len(clipped) > 0 {
				body.WriteString(sep)
				body.WriteString(header)
				body.WriteString(clipped)
				sources = append(sources, RuleSource{
					Path:  cand.path,
					Scope: cand.scope,
					Bytes: len(clipped),
				})
			}
		}
		cur := body.String()
		if len(cur)+len(truncNotice) > innerLimit {
			cur = strings.TrimRight(capUTF8Bytes(cur, innerLimit-len(truncNotice)), "\n")
			body.Reset()
			body.WriteString(cur)
		}
		body.WriteString(truncNotice)
		break
	}

	if body.Len() == 0 {
		return ProjectInstructions{}
	}
	return ProjectInstructions{
		Sources:  sources,
		Combined: openTag + body.String() + closeTag,
	}
}

func collectInstructionDirChain(absWork string) (chain []string, gitRoot string) {
	var upward []string
	cur := absWork
	for depth := 0; depth < 64; depth++ {
		upward = append(upward, cur)
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			gitRoot = cur
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	if gitRoot == "" {
		return []string{absWork}, ""
	}
	slices.Reverse(upward)
	return upward, gitRoot
}

func classifyInstructionScope(dir, gitRoot, absWork string) string {
	if gitRoot != "" && canonicalPathKey(dir) == canonicalPathKey(gitRoot) {
		return "repo_root"
	}
	if canonicalPathKey(dir) == canonicalPathKey(absWork) {
		return "workspace"
	}
	return "ancestor"
}

func canonicalPathKey(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	clean := filepath.Clean(trimmed)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		clean = filepath.Clean(resolved)
	}
	return strings.ToLower(filepath.ToSlash(clean))
}

func readBoundedTextFile(path string, maxRead int64) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return "", false
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxRead))
	if err != nil {
		return "", false
	}
	if bytesContainNUL(raw) {
		return "", false
	}
	return string(raw), true
}

func bytesContainNUL(b []byte) bool {
	for _, c := range b {
		if c == 0 {
			return true
		}
	}
	return false
}

func normalizeRuleText(raw string) string {
	s := strings.TrimPrefix(raw, "\ufeff")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ToValidUTF8(s, "\ufffd")
	return strings.TrimSpace(s)
}

// --- Skills Discovery & Loader (SKILL.md) ---

// SkillRef describes a discoverable prompt/workflow skill backed by a SKILL.md file or inline content.
type SkillRef struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source,omitempty"`
	FilePath    string `json:"file_path,omitempty"`
	Content     string `json:"content,omitempty"`
}

type parsedSkillFrontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

// NormalizeSkillSlug converts any skill name into a lowercase slash-command-safe identifier
// strictly matching ^[a-z0-9_-]+$ (or "" when no alphanumeric characters remain).
func NormalizeSkillSlug(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(lower))
	lastSep := true
	for _, r := range lower {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastSep = false
		case r == '_' || r == '-':
			if !lastSep {
				b.WriteRune(r)
				lastSep = true
			}
		default:
			if !lastSep {
				b.WriteByte('-')
				lastSep = true
			}
		}
	}
	out := strings.Trim(b.String(), "-_")
	if len(out) > 64 {
		out = strings.TrimRight(out[:64], "-_")
	}
	return out
}

// DiscoverSkills scans bounded workspace skill directories (<workDir>/.agents/skills/*/SKILL.md
// and <workDir>/.claude/skills/*/SKILL.md), merges them with hostSkills so project skills override
// global/host skills on slug collision, deduplicates, and returns a deterministically sorted slice.
func DiscoverSkills(workDir string, hostSkills []SkillRef) []SkillRef {
	bySlug := make(map[string]SkillRef, len(hostSkills)+8)

	for _, hs := range hostSkills {
		slug := NormalizeSkillSlug(hs.Slug)
		if slug == "" {
			slug = NormalizeSkillSlug(hs.Name)
		}
		if slug == "" {
			continue
		}
		if _, exists := bySlug[slug]; exists {
			continue
		}
		item := hs
		item.Slug = slug
		item.Name = strings.TrimSpace(item.Name)
		if item.Name == "" {
			item.Name = slug
		}
		item.Description = collapseWhitespace(item.Description, 240)
		item.Source = strings.TrimSpace(item.Source)
		if item.Source == "" {
			item.Source = "host"
		}
		bySlug[slug] = item
	}

	if wd := strings.TrimSpace(workDir); wd != "" {
		if absWork, err := filepath.Abs(filepath.Clean(wd)); err == nil && absWork != "" {
			// Scan .claude/skills first, then .agents/skills so .agents/skills has highest project precedence;
			// both project directories override hostSkills on matching slug.
			roots := []struct {
				dir    string
				source string
			}{
				{dir: filepath.Join(absWork, ".claude", "skills"), source: "project:.claude"},
				{dir: filepath.Join(absWork, ".agents", "skills"), source: "project:.agents"},
			}
			for _, root := range roots {
				for _, sk := range scanWorkspaceSkillRoot(root.dir, root.source) {
					bySlug[sk.Slug] = sk
				}
			}
		}
	}

	if len(bySlug) == 0 {
		return nil
	}
	out := make([]SkillRef, 0, len(bySlug))
	for _, sk := range bySlug {
		out = append(out, sk)
	}
	slices.SortFunc(out, func(a, b SkillRef) int {
		return strings.Compare(a.Slug, b.Slug)
	})
	return out
}

func scanWorkspaceSkillRoot(rootDir, source string) []SkillRef {
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		return nil
	}
	out := make([]SkillRef, 0, min(len(entries), maxSkillScanDirsPerRoot))
	scanned := 0
	for _, ent := range entries {
		if scanned >= maxSkillScanDirsPerRoot {
			break
		}
		name := ent.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		subDir := filepath.Join(rootDir, name)
		if !ent.IsDir() {
			info, statErr := os.Stat(subDir)
			if statErr != nil || !info.IsDir() {
				continue
			}
		}
		scanned++

		skillPath := locateSkillMarkdown(subDir)
		if skillPath == "" {
			continue
		}
		raw, ok := readBoundedTextFile(skillPath, maxSkillMetaReadBytes)
		if !ok {
			continue
		}
		fm, body := parseSkillFrontmatterAndBody(raw)
		skillName := strings.TrimSpace(fm.Name)
		if skillName == "" {
			skillName = name
		}
		slug := NormalizeSkillSlug(skillName)
		if slug == "" {
			slug = NormalizeSkillSlug(name)
		}
		if slug == "" {
			continue
		}
		desc := collapseWhitespace(fm.Description, 240)
		if desc == "" {
			desc = firstConciseSkillLine(body, 200)
		}
		out = append(out, SkillRef{
			Slug:        slug,
			Name:        skillName,
			Description: desc,
			Source:      source,
			FilePath:    skillPath,
		})
	}
	return out
}

func locateSkillMarkdown(skillDir string) string {
	for _, name := range []string{"SKILL.md", "skill.md"} {
		candidate := filepath.Join(skillDir, name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func parseSkillFrontmatterAndBody(raw string) (parsedSkillFrontmatter, string) {
	cleaned := strings.TrimPrefix(raw, "\ufeff")
	normalized := strings.ReplaceAll(strings.ReplaceAll(cleaned, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return parsedSkillFrontmatter{}, normalized
	}
	endIdx := -1
	for i := 1; i < len(lines); i++ {
		tr := strings.TrimSpace(lines[i])
		if tr == "---" || tr == "..." {
			endIdx = i
			break
		}
	}
	if endIdx < 0 {
		return parsedSkillFrontmatter{}, normalized
	}

	fmBlock := strings.Join(lines[1:endIdx], "\n")
	var fm parsedSkillFrontmatter
	if err := yaml.Unmarshal([]byte(fmBlock), &fm); err != nil {
		fm = fallbackParseSkillFrontmatter(lines[1:endIdx])
	}
	body := strings.TrimLeft(strings.Join(lines[endIdx+1:], "\n"), "\n")
	return fm, body
}

func fallbackParseSkillFrontmatter(lines []string) parsedSkillFrontmatter {
	var fm parsedSkillFrontmatter
	for _, line := range lines {
		idx := strings.IndexByte(line, ':')
		if idx <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(line[:idx]))
		v := strings.Trim(strings.TrimSpace(line[idx+1:]), `"'`)
		switch k {
		case "name":
			if fm.Name == "" {
				fm.Name = v
			}
		case "description":
			if fm.Description == "" {
				fm.Description = v
			}
		}
	}
	return fm
}

func firstConciseSkillLine(body string, maxBytes int) string {
	for _, line := range strings.Split(body, "\n") {
		tr := strings.TrimSpace(line)
		if tr == "" || strings.HasPrefix(tr, "#") || strings.HasPrefix(tr, "```") {
			continue
		}
		return collapseWhitespace(tr, maxBytes)
	}
	return ""
}

func collapseWhitespace(s string, maxBytes int) string {
	s = strings.ToValidUTF8(s, "\ufffd")
	s = strings.Join(strings.Fields(s), " ")
	if maxBytes > 0 && len(s) > maxBytes {
		return capUTF8Bytes(s, maxBytes)
	}
	return s
}

// BuildSkillsCatalogPrompt constructs a compact <available_skills> index (slug: description)
// suitable for system prompt injection without bloating KV cache with full SKILL.md bodies.
func BuildSkillsCatalogPrompt(skills []SkillRef) string {
	if len(skills) == 0 {
		return ""
	}
	const (
		openTag  = "<available_skills>\n"
		closeTag = "</available_skills>"
	)
	var b strings.Builder
	b.WriteString(openTag)
	limit := maxSkillsCatalogPromptBytes - len(closeTag)

	count := 0
	for _, sk := range skills {
		slug := NormalizeSkillSlug(sk.Slug)
		if slug == "" {
			slug = NormalizeSkillSlug(sk.Name)
		}
		if slug == "" {
			continue
		}
		desc := collapseWhitespace(sk.Description, 220)
		var line string
		if desc != "" {
			line = fmt.Sprintf("- %s: %s\n", slug, desc)
		} else {
			line = fmt.Sprintf("- %s\n", slug)
		}
		if b.Len()+len(line) > limit {
			break
		}
		b.WriteString(line)
		count++
	}
	if count == 0 {
		return ""
	}
	b.WriteString(closeTag)
	return b.String()
}

// LoadSkillBody loads the full SKILL.md body for a skill (preferring inline Content, otherwise
// reading FilePath from disk), cleanly capped at 48 KiB valid UTF-8.
func LoadSkillBody(skill SkillRef) (string, error) {
	if strings.TrimSpace(skill.Content) != "" {
		return capSkillBody(skill.Content, false), nil
	}
	p := strings.TrimSpace(skill.FilePath)
	if p == "" {
		return "", fmt.Errorf("%w: skill %q has neither inline content nor file path", ErrInput, skill.Slug)
	}
	f, err := os.Open(p)
	if err != nil {
		return "", fmt.Errorf("read skill %q: %w", skill.Slug, err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("stat skill %q: %w", skill.Slug, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("%w: skill path %q is a directory", ErrFile, p)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxSkillBodyBytes+1))
	if err != nil {
		return "", fmt.Errorf("read skill %q: %w", skill.Slug, err)
	}
	if bytesContainNUL(raw) {
		return "", fmt.Errorf("%w: skill file contains binary NUL bytes", ErrInput)
	}
	truncated := len(raw) > maxSkillBodyBytes
	return capSkillBody(string(raw), truncated), nil
}

func capSkillBody(raw string, alreadyTruncated bool) string {
	s := normalizeRuleText(raw)
	if !alreadyTruncated && len(s) <= maxSkillBodyBytes {
		return s
	}
	const notice = "\n... [skill body truncated at 48 KiB]"
	budget := maxSkillBodyBytes - len(notice)
	if budget < 0 {
		budget = 0
	}
	return strings.TrimRight(capUTF8Bytes(s, budget), "\n") + notice
}

// --- Native Cross-Session Memory (Global + Project-Scoped MEMORY.md) ---

// MemoryScope distinguishes global user memory from project-scoped workspace memory.
type MemoryScope string

const (
	MemoryGlobal  MemoryScope = "global"
	MemoryProject MemoryScope = "project"
)

// MemoryPath resolves the deterministic persistent markdown file path for a memory scope:
//   - global:  <dataDir>/assistant/memory/global_memory.md
//   - project: <dataDir>/assistant/memory/projects/<sha256(cleanLowerWorkDir)[:16]>.md
func MemoryPath(dataDir, workDir string, scope MemoryScope) string {
	base := strings.TrimSpace(dataDir)
	if base == "" {
		return ""
	}
	switch scope {
	case MemoryGlobal:
		return filepath.Join(base, "assistant", "memory", "global_memory.md")
	case MemoryProject:
		wd := strings.TrimSpace(workDir)
		if wd == "" {
			return ""
		}
		clean := filepath.Clean(wd)
		if abs, err := filepath.Abs(clean); err == nil && abs != "" {
			clean = filepath.Clean(abs)
		}
		norm := strings.ToLower(filepath.ToSlash(clean))
		sum := sha256.Sum256([]byte(norm))
		id := hex.EncodeToString(sum[:])[:16]
		return filepath.Join(base, "assistant", "memory", "projects", id+".md")
	default:
		return ""
	}
}

// LoadMemoryPrompt reads global and project MEMORY.md files (capped at 16 KiB each) and returns
// a formatted <persistent_memory> prompt block alongside the list of loaded file paths.
func LoadMemoryPrompt(dataDir, workDir string) (combined string, files []string) {
	type scopeSpec struct {
		scope MemoryScope
		title string
	}
	specs := []scopeSpec{
		{scope: MemoryGlobal, title: "Global Memory"},
		{scope: MemoryProject, title: "Project Memory"},
	}

	var sections []string
	for _, sp := range specs {
		p := MemoryPath(dataDir, workDir, sp.scope)
		if p == "" {
			continue
		}
		content, _, err := ReadMemory(dataDir, workDir, sp.scope)
		if err != nil {
			continue
		}
		trimmed := strings.TrimSpace(content)
		if trimmed == "" {
			continue
		}
		capped := capMemoryPromptSection(trimmed)
		sections = append(sections, fmt.Sprintf("## %s\n%s", sp.title, capped))
		files = append(files, p)
	}
	if len(sections) == 0 {
		return "", nil
	}
	return "<persistent_memory>\n" + strings.Join(sections, "\n\n") + "\n</persistent_memory>", files
}

func capMemoryPromptSection(s string) string {
	if len(s) <= maxMemoryPromptPerScope {
		return s
	}
	const notice = "\n... [memory truncated at 16 KiB]"
	budget := maxMemoryPromptPerScope - len(notice)
	if budget < 0 {
		budget = 0
	}
	return strings.TrimRight(capUTF8Bytes(s, budget), "\n") + notice
}

// ReadMemory reads the full memory markdown for the given scope. A missing memory file returns
// empty content and a nil error alongside its resolved path.
func ReadMemory(dataDir, workDir string, scope MemoryScope) (string, string, error) {
	path := MemoryPath(dataDir, workDir, scope)
	if path == "" {
		return "", "", fmt.Errorf("%w: invalid memory scope %q or missing directory", ErrInput, scope)
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", path, nil
		}
		return "", path, fmt.Errorf("read memory %s: %w", scope, err)
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(io.LimitReader(f, maxMemoryFileBytes+4096))
	if err != nil {
		return "", path, fmt.Errorf("read memory %s: %w", scope, err)
	}
	if bytesContainNUL(raw) {
		return "", path, fmt.Errorf("%w: memory file contains binary NUL bytes", ErrFile)
	}
	text := strings.TrimPrefix(string(raw), "\ufeff")
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	text = strings.ToValidUTF8(text, "\ufffd")
	return text, path, nil
}

// WriteMemory atomically appends to or replaces persistent memory for the given scope.
// Content must be valid UTF-8 without NUL bytes, and total file size is capped at 32 KiB.
func WriteMemory(dataDir, workDir string, scope MemoryScope, mode, content string) (string, error) {
	path := MemoryPath(dataDir, workDir, scope)
	if path == "" {
		return "", fmt.Errorf("%w: invalid memory scope %q or missing directory", ErrInput, scope)
	}
	if !utf8.ValidString(content) || strings.IndexByte(content, 0) >= 0 {
		return "", fmt.Errorf("%w: memory content must be valid UTF-8 without NUL bytes", ErrInput)
	}
	normMode := strings.ToLower(strings.TrimSpace(mode))
	if normMode != "append" && normMode != "replace" {
		return "", fmt.Errorf("%w: memory write mode must be \"append\" or \"replace\"", ErrInput)
	}

	normContent := strings.TrimPrefix(content, "\ufeff")
	normContent = strings.ReplaceAll(strings.ReplaceAll(normContent, "\r\n", "\n"), "\r", "\n")

	memoryWriteMu.Lock()
	defer memoryWriteMu.Unlock()

	var next string
	switch normMode {
	case "replace":
		trimmed := strings.TrimSpace(normContent)
		if trimmed != "" {
			next = trimmed + "\n"
		}
	case "append":
		addition := strings.TrimSpace(normContent)
		if addition == "" {
			return "", fmt.Errorf("%w: cannot append empty memory content", ErrInput)
		}
		existing, _, err := ReadMemory(dataDir, workDir, scope)
		if err != nil {
			return "", err
		}
		existingTrimmed := strings.TrimRight(existing, "\r\n")
		if strings.TrimSpace(existingTrimmed) == "" {
			next = addition + "\n"
		} else {
			next = existingTrimmed + "\n\n" + addition + "\n"
		}
	}

	if len(next) > maxMemoryFileBytes {
		return "", fmt.Errorf("%w: memory exceeds 32 KiB cap (%d bytes); use mode=\"replace\" to consolidate", ErrLimit, len(next))
	}
	if err := appcfg.AtomicWriteFile(path, []byte(next), 0o600); err != nil {
		return "", fmt.Errorf("write memory %s: %w", scope, err)
	}
	return path, nil
}

// SearchMemory performs a case-insensitive substring search across global and current project
// memory files, returning matching lines grouped under scope headers.
func SearchMemory(dataDir, workDir, query string) (string, error) {
	q := strings.TrimSpace(query)
	if q == "" || !utf8.ValidString(q) || strings.IndexByte(q, 0) >= 0 {
		return "", fmt.Errorf("%w: search query is required and must be valid UTF-8", ErrInput)
	}
	qLower := strings.ToLower(q)

	scopes := []MemoryScope{MemoryGlobal, MemoryProject}
	var out strings.Builder
	totalMatches := 0

	for _, sc := range scopes {
		p := MemoryPath(dataDir, workDir, sc)
		if p == "" {
			continue
		}
		text, _, err := ReadMemory(dataDir, workDir, sc)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		lines := strings.Split(text, "\n")
		var hits []string
		for idx, line := range lines {
			if strings.Contains(strings.ToLower(line), qLower) {
				hits = append(hits, fmt.Sprintf("L%d: %s", idx+1, line))
				totalMatches++
				if totalMatches >= maxMemorySearchMatches {
					break
				}
			}
		}
		if len(hits) == 0 {
			continue
		}
		if out.Len() > 0 {
			out.WriteString("\n\n")
		}
		fmt.Fprintf(&out, "[%s] %s\n", sc, filepath.ToSlash(p))
		out.WriteString(strings.Join(hits, "\n"))
		if out.Len() >= maxMemorySearchOutputBytes || totalMatches >= maxMemorySearchMatches {
			break
		}
	}

	res := out.String()
	if len(res) > maxMemorySearchOutputBytes {
		const notice = "\n... [search output truncated]"
		res = capUTF8Bytes(res, maxMemorySearchOutputBytes-len(notice)) + notice
	}
	return res, nil
}
