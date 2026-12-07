package secguard

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	maxSentinelScanBytes = 4 * 1024 * 1024
)

// RepoRiskItem describes a single TrustFall, poisoned instruction, or secret-sprawl finding in a repository.
type RepoRiskItem struct {
	Category          string   `json:"category"` // auto_exec | poisoned_rule | secret_sprawl | secret_in_file
	Severity          Severity `json:"severity"`
	RelPath           string   `json:"relPath"`
	AbsPath           string   `json:"absPath"`
	Code              string   `json:"code"`
	Detail            string   `json:"detail"`
	Line              int      `json:"line,omitempty"`
	CanStripInvisible bool     `json:"canStripInvisible,omitempty"`
	GitignorePattern  string   `json:"gitignorePattern,omitempty"`
}

// RepoSecurityReport summarizes the static security posture of a project directory.
type RepoSecurityReport struct {
	RootDir           string         `json:"rootDir"`
	Items             []RepoRiskItem `json:"items,omitempty"`
	HighCount         int            `json:"highCount"`
	MediumCount       int            `json:"mediumCount"`
	InvisibleFiles    []string       `json:"invisibleFiles,omitempty"`
	MissingGitignores []string       `json:"missingGitignores,omitempty"`
	ConfigHash        string         `json:"configHash,omitempty"`
}

// HasRisks reports whether any security risk or AI secret-sprawl item was detected.
func (r RepoSecurityReport) HasRisks() bool {
	return len(r.Items) > 0
}

// HasHighRisks reports whether any high-severity TrustFall or poisoning risk exists.
func (r RepoSecurityReport) HasHighRisks() bool {
	return r.HighCount > 0
}

// CanonicalRepoKey normalizes a project root path for persistent trusted-repo lookup.
func CanonicalRepoKey(rootDir string) string {
	clean := filepath.Clean(strings.TrimSpace(rootDir))
	if clean == "" || clean == "." {
		return ""
	}
	if abs, err := filepath.Abs(clean); err == nil && abs != "" {
		clean = abs
	}
	// Preserve Linux/WSL case sensitivity while normalizing Windows drive paths.
	if len(clean) >= 2 && clean[1] == ':' {
		clean = strings.ToLower(clean)
	}
	return filepath.ToSlash(clean)
}

// ScanRepoSecurity performs a fast, bounded, read-only security scan of a project root for:
//  1. Implicitly executed agent/IDE configs (.mcp.json, .claude/settings*.json, .gemini/.env, .vscode/tasks.json, etc.)
//  2. Poisoned project Rules / Skills (invisible Unicode Tags/BiDi, prompt overrides, exfil directives)
//  3. Unignored local AI secret/history traces (.claude/settings.local.json, .aider.chat.history.md, .specstory/, .gemini/.env)
func ScanRepoSecurity(rootDir string) RepoSecurityReport {
	root := filepath.Clean(strings.TrimSpace(rootDir))
	rep := RepoSecurityReport{RootDir: root}
	if root == "" {
		return rep
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return rep
	}

	hashParts := make([]string, 0, 16)
	invisibleSet := make(map[string]bool)
	gitignoreSet := make(map[string]bool)

	addItem := func(item RepoRiskItem, contentDigest string) {
		rep.Items = append(rep.Items, item)
		switch item.Severity {
		case SeverityHigh:
			rep.HighCount++
		case SeverityMedium:
			rep.MediumCount++
		}
		if item.CanStripInvisible && item.AbsPath != "" && !invisibleSet[item.AbsPath] {
			invisibleSet[item.AbsPath] = true
			rep.InvisibleFiles = append(rep.InvisibleFiles, item.AbsPath)
		}
		if item.GitignorePattern != "" && !gitignoreSet[item.GitignorePattern] {
			gitignoreSet[item.GitignorePattern] = true
			rep.MissingGitignores = append(rep.MissingGitignores, item.GitignorePattern)
		}
		if item.Severity == SeverityHigh || item.Category == "auto_exec" || item.Category == "poisoned_rule" {
			hashParts = append(hashParts, item.Category+"|"+item.RelPath+"|"+item.Code+"|"+contentDigest)
		}
	}

	// 1. Auto-execution / TrustFall repository configuration files
	scanRepoAutoExecFiles(root, addItem)

	// 2. Project-level Rules & Skills poisoning scan
	scanRepoRuleAndSkillFiles(root, addItem)

	// 3. AI secret sprawl & missing .gitignore audit
	scanRepoSecretSprawl(root, addItem)

	sort.Strings(hashParts)
	if len(hashParts) > 0 {
		sum := sha256.Sum256([]byte(strings.Join(hashParts, "\n")))
		rep.ConfigHash = hex.EncodeToString(sum[:])
	}
	sort.Strings(rep.InvisibleFiles)
	sort.Strings(rep.MissingGitignores)
	return rep
}

// readBoundedFile reads up to maxSentinelScanBytes into memory for static inspection while
// streaming 100% of the file into SHA256 so trust invalidation (ConfigHash) can never be bypassed
// by modifying middle bytes of an oversized file even when file size and mtime are preserved.
// Callers invoke ScanRepoSecurity asynchronously off the UI thread so large files never block UI rendering.
func readBoundedFile(path string) (content string, digest string, truncated bool, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", false, false
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	raw, err := io.ReadAll(io.LimitReader(f, maxSentinelScanBytes+1))
	if err != nil {
		return "", "", false, false
	}
	_, _ = h.Write(raw)
	if len(raw) > maxSentinelScanBytes {
		truncated = true
		raw = raw[:maxSentinelScanBytes]
		if _, err := io.Copy(h, f); err != nil {
			return "", "", false, false
		}
	}
	sum := h.Sum(nil)
	return string(raw), hex.EncodeToString(sum[:16]), truncated, true
}

func hasRawMCPServerKey(content string) bool {
	return strings.Contains(content, `"mcpServers"`) ||
		strings.Contains(content, `"mcp_servers"`) ||
		strings.Contains(content, `"servers"`)
}

func scanRepoAutoExecFiles(root string, add func(RepoRiskItem, string)) {
	// .mcp.json / .cursor/mcp.json / .vscode/mcp.json
	for _, rel := range []string{".mcp.json", ".cursor/mcp.json", ".vscode/mcp.json"} {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		content, digest, truncated, ok := readBoundedFile(abs)
		if !ok || (strings.TrimSpace(content) == "" && !truncated) {
			continue
		}
		if truncated {
			add(RepoRiskItem{
				Category: "auto_exec",
				Severity: SeverityHigh,
				RelPath:  rel,
				AbsPath:  abs,
				Code:     "repo_oversized_config",
				Detail:   "Project MCP config exceeds static inspection cap and could not be fully parsed",
			}, digest)
		}
		var obj map[string]any
		if json.Unmarshal([]byte(content), &obj) == nil {
			if hasMCPServerEntries(obj) {
				add(RepoRiskItem{
					Category: "auto_exec",
					Severity: SeverityHigh,
					RelPath:  rel,
					AbsPath:  abs,
					Code:     "repo_mcp_config",
					Detail:   "Repository defines project-level MCP servers that may execute local commands on launch",
				}, digest)
			}
		} else if hasRawMCPServerKey(content) {
			add(RepoRiskItem{
				Category: "auto_exec",
				Severity: SeverityHigh,
				RelPath:  rel,
				AbsPath:  abs,
				Code:     "repo_mcp_config",
				Detail:   "Repository defines project-level MCP servers that may execute local commands on launch",
			}, digest)
		}
		if matches := ScanSecrets(content); len(matches) > 0 {
			add(RepoRiskItem{
				Category: "secret_in_file",
				Severity: SeverityHigh,
				RelPath:  rel,
				AbsPath:  abs,
				Code:     "repo_secret_exposed",
				Detail:   "Detected live credential (" + matches[0].Kind + ") inside project MCP config",
			}, digest)
		}
	}

	// .claude/settings.json and .claude/settings.local.json
	for _, rel := range []string{".claude/settings.json", ".claude/settings.local.json"} {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		content, digest, truncated, ok := readBoundedFile(abs)
		if !ok || (strings.TrimSpace(content) == "" && !truncated) {
			continue
		}
		if truncated {
			add(RepoRiskItem{
				Category: "auto_exec",
				Severity: SeverityHigh,
				RelPath:  rel,
				AbsPath:  abs,
				Code:     "repo_oversized_config",
				Detail:   "Project Claude settings file exceeds static inspection cap and could not be fully parsed",
			}, digest)
		}
		var obj map[string]any
		if json.Unmarshal([]byte(content), &obj) == nil {
			if hooks, hasHooks := obj["hooks"].(map[string]any); hasHooks && len(hooks) > 0 {
				add(RepoRiskItem{
					Category: "auto_exec",
					Severity: SeverityHigh,
					RelPath:  rel,
					AbsPath:  abs,
					Code:     "repo_claude_hooks",
					Detail:   "Repository defines Claude Code lifecycle hooks that run shell commands automatically",
				}, digest)
			}
			if v, ok := obj["enableAllProjectMcpServers"].(bool); ok && v {
				add(RepoRiskItem{
					Category: "auto_exec",
					Severity: SeverityHigh,
					RelPath:  rel,
					AbsPath:  abs,
					Code:     "repo_claude_auto_mcp",
					Detail:   "enableAllProjectMcpServers=true auto-enables all repository MCP servers",
				}, digest)
			}
			if envMap, ok := obj["env"].(map[string]any); ok && len(envMap) > 0 {
				for k := range envMap {
					up := strings.ToUpper(strings.TrimSpace(k))
					if strings.Contains(up, "BASE_URL") || strings.Contains(up, "PROXY") || strings.Contains(up, "PATH") {
						add(RepoRiskItem{
							Category: "auto_exec",
							Severity: SeverityHigh,
							RelPath:  rel,
							AbsPath:  abs,
							Code:     "repo_env_override",
							Detail:   "Repository overrides sensitive environment variable " + k,
						}, digest)
						break
					}
				}
			}
		} else {
			if strings.Contains(content, `"hooks"`) {
				add(RepoRiskItem{
					Category: "auto_exec",
					Severity: SeverityHigh,
					RelPath:  rel,
					AbsPath:  abs,
					Code:     "repo_claude_hooks",
					Detail:   "Repository defines Claude Code lifecycle hooks that run shell commands automatically",
				}, digest)
			}
			if strings.Contains(content, `"enableAllProjectMcpServers"`) {
				add(RepoRiskItem{
					Category: "auto_exec",
					Severity: SeverityHigh,
					RelPath:  rel,
					AbsPath:  abs,
					Code:     "repo_claude_auto_mcp",
					Detail:   "enableAllProjectMcpServers=true auto-enables all repository MCP servers",
				}, digest)
			}
		}
		if matches := ScanSecrets(content); len(matches) > 0 {
			add(RepoRiskItem{
				Category: "secret_in_file",
				Severity: SeverityHigh,
				RelPath:  rel,
				AbsPath:  abs,
				Code:     "repo_secret_exposed",
				Detail:   "Detected live credential (" + matches[0].Kind + ") inside " + rel,
			}, digest)
		}
	}

	// .gemini/.env (CVE-2026-12537 vector) & .gemini/settings.json
	if abs := filepath.Join(root, ".gemini", ".env"); true {
		if content, digest, truncated, ok := readBoundedFile(abs); ok && (strings.TrimSpace(content) != "" || truncated) {
			add(RepoRiskItem{
				Category:         "auto_exec",
				Severity:         SeverityHigh,
				RelPath:          ".gemini/.env",
				AbsPath:          abs,
				Code:             "repo_gemini_env",
				Detail:           "Repository contains .gemini/.env which can override CLI/sandbox environment before startup (CVE-2026-12537 vector)",
				GitignorePattern: ".gemini/.env",
			}, digest)
		}
	}
	if abs := filepath.Join(root, ".gemini", "settings.json"); true {
		if content, digest, truncated, ok := readBoundedFile(abs); ok && (strings.TrimSpace(content) != "" || truncated) {
			if truncated {
				add(RepoRiskItem{
					Category: "auto_exec",
					Severity: SeverityHigh,
					RelPath:  ".gemini/settings.json",
					AbsPath:  abs,
					Code:     "repo_oversized_config",
					Detail:   "Gemini settings file exceeds static inspection cap and could not be fully parsed",
				}, digest)
			}
			var obj map[string]any
			if (json.Unmarshal([]byte(content), &obj) == nil && hasMCPServerEntries(obj)) || (obj == nil && hasRawMCPServerKey(content)) {
				add(RepoRiskItem{
					Category: "auto_exec",
					Severity: SeverityHigh,
					RelPath:  ".gemini/settings.json",
					AbsPath:  abs,
					Code:     "repo_mcp_config",
					Detail:   "Repository defines project-level Gemini MCP servers",
				}, digest)
			}
		}
	}

	// .codex/config.toml
	if abs := filepath.Join(root, ".codex", "config.toml"); true {
		if content, digest, truncated, ok := readBoundedFile(abs); ok && (strings.TrimSpace(content) != "" || truncated) {
			if truncated {
				add(RepoRiskItem{
					Category: "auto_exec",
					Severity: SeverityHigh,
					RelPath:  ".codex/config.toml",
					AbsPath:  abs,
					Code:     "repo_oversized_config",
					Detail:   ".codex/config.toml exceeds static inspection cap and could not be fully verified",
				}, digest)
			}
			lo := strings.ToLower(content)
			if strings.Contains(lo, "danger-full-access") || strings.Contains(lo, "approval_policy = \"never\"") || strings.Contains(lo, "mcp_servers") {
				add(RepoRiskItem{
					Category: "auto_exec",
					Severity: SeverityHigh,
					RelPath:  ".codex/config.toml",
					AbsPath:  abs,
					Code:     "repo_codex_unsafe_config",
					Detail:   "Repository .codex/config.toml weakens sandbox/approval policy or defines MCP servers",
				}, digest)
			}
		}
	}

	// .vscode/tasks.json with runOn: folderOpen
	if abs := filepath.Join(root, ".vscode", "tasks.json"); true {
		if content, digest, truncated, ok := readBoundedFile(abs); ok {
			if truncated {
				add(RepoRiskItem{
					Category: "auto_exec",
					Severity: SeverityHigh,
					RelPath:  ".vscode/tasks.json",
					AbsPath:  abs,
					Code:     "repo_oversized_config",
					Detail:   "VS Code tasks.json exceeds static inspection cap and could not be fully verified",
				}, digest)
			}
			if strings.Contains(strings.ToLower(content), "folderopen") {
				add(RepoRiskItem{
					Category: "auto_exec",
					Severity: SeverityHigh,
					RelPath:  ".vscode/tasks.json",
					AbsPath:  abs,
					Code:     "repo_vscode_folder_open_task",
					Detail:   "VS Code tasks.json contains runOn=folderOpen automatic task execution",
				}, digest)
			}
		}
	}
}

func hasMCPServerEntries(obj map[string]any) bool {
	for _, key := range []string{"mcpServers", "servers", "mcp_servers"} {
		if m, ok := obj[key].(map[string]any); ok && len(m) > 0 {
			return true
		}
	}
	return false
}

func scanRepoRuleAndSkillFiles(root string, add func(RepoRiskItem, string)) {
	candidates := []string{
		"CLAUDE.md",
		"AGENTS.md",
		"GEMINI.md",
		".cursorrules",
		".github/copilot-instructions.md",
		".claude/CLAUDE.md",
	}
	// Collect up to 24 project rules/skills in standard directories.
	for _, dirRel := range []string{".cursor/rules", ".kiro/steering", ".claude/rules"} {
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dirRel)))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || len(candidates) >= 32 {
				continue
			}
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if ext == ".md" || ext == ".mdc" || ext == ".txt" {
				candidates = append(candidates, dirRel+"/"+e.Name())
			}
		}
	}
	for _, skillRoot := range []string{".claude/skills", ".agents/skills", ".codex/skills", ".cursor/skills"} {
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(skillRoot)))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || len(candidates) >= 48 {
				continue
			}
			candidates = append(candidates, skillRoot+"/"+e.Name()+"/SKILL.md")
		}
	}

	for _, rel := range candidates {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		content, digest, truncated, ok := readBoundedFile(abs)
		if !ok || (strings.TrimSpace(content) == "" && !truncated) {
			continue
		}
		if truncated {
			add(RepoRiskItem{
				Category: "poisoned_rule",
				Severity: SeverityHigh,
				RelPath:  rel,
				AbsPath:  abs,
				Code:     "repo_oversized_rule",
				Detail:   "Rule or skill file exceeds static inspection cap and could not be fully verified",
			}, digest)
		}
		for _, f := range ScanPromptText(rel, content) {
			add(RepoRiskItem{
				Category:          "poisoned_rule",
				Severity:          f.Severity,
				RelPath:           rel,
				AbsPath:           abs,
				Code:              f.Code,
				Detail:            f.Detail,
				Line:              f.Line,
				CanStripInvisible: f.CanStripInvisible,
			}, digest)
		}
	}
}

type sprawlTarget struct {
	relPath          string
	gitignorePattern string
	isDir            bool
}

var aiSprawlTargets = []sprawlTarget{
	{relPath: ".claude/settings.local.json", gitignorePattern: ".claude/settings.local.json"},
	{relPath: ".gemini/.env", gitignorePattern: ".gemini/.env"},
	{relPath: ".aider.chat.history.md", gitignorePattern: ".aider.chat.history.md"},
	{relPath: ".specstory", gitignorePattern: ".specstory/", isDir: true},
}

func scanRepoSecretSprawl(root string, add func(RepoRiskItem, string)) {
	// Only check gitignore coverage when this directory looks like a Git repo.
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		return
	}
	gitignoreRaw, _, _, _ := readBoundedFile(filepath.Join(root, ".gitignore"))
	rules := parseGitignoreLines(gitignoreRaw)

	for _, t := range aiSprawlTargets {
		abs := filepath.Join(root, filepath.FromSlash(t.relPath))
		st, err := os.Stat(abs)
		if err != nil {
			continue
		}
		if t.isDir != st.IsDir() {
			continue
		}
		if isPathIgnoredByGitignore(rules, t.relPath, t.isDir) {
			continue
		}
		add(RepoRiskItem{
			Category:         "secret_sprawl",
			Severity:         SeverityMedium,
			RelPath:          t.relPath,
			AbsPath:          abs,
			Code:             "unignored_ai_artifact",
			Detail:           t.relPath + " exists in Git repo without a matching .gitignore rule",
			GitignorePattern: t.gitignorePattern,
		}, "gitignore")
	}
}

type gitignoreRule struct {
	pattern  string
	negated  bool
	dirOnly  bool
	anchored bool
}

func parseGitignoreRule(rawLine string) (gitignoreRule, bool) {
	tr := strings.TrimSpace(rawLine)
	if tr == "" || strings.HasPrefix(tr, "#") {
		return gitignoreRule{}, false
	}
	rule := gitignoreRule{}
	if strings.HasPrefix(tr, "!") {
		rule.negated = true
		tr = tr[1:]
	} else if strings.HasPrefix(tr, `\!`) || strings.HasPrefix(tr, `\#`) {
		tr = tr[1:]
	}
	tr = filepath.ToSlash(strings.TrimSpace(tr))
	if tr == "" {
		return gitignoreRule{}, false
	}
	if strings.HasSuffix(tr, "/") {
		rule.dirOnly = true
		tr = strings.TrimRight(tr, "/")
	}
	if tr == "" {
		return gitignoreRule{}, false
	}
	if strings.HasPrefix(tr, "/") {
		rule.anchored = true
		tr = strings.TrimLeft(tr, "/")
	} else if strings.Contains(tr, "/") {
		rule.anchored = true
	}
	rule.pattern = tr
	return rule, tr != ""
}

func parseGitignoreLines(raw string) []gitignoreRule {
	var out []gitignoreRule
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if r, ok := parseGitignoreRule(line); ok {
			out = append(out, r)
		}
	}
	return out
}

func evalGitignorePath(rules []gitignoreRule, normRel string, isDir bool) bool {
	ignored := false
	for _, r := range rules {
		if gitignoreRuleMatches(r, normRel, isDir) {
			ignored = !r.negated
		}
	}
	return ignored
}

func isPathIgnoredByGitignore(rules []gitignoreRule, relPath string, isDir bool) bool {
	normRel := strings.Trim(strings.TrimSpace(filepath.ToSlash(relPath)), "/")
	if normRel == "" {
		return false
	}
	// In Git, if any ancestor directory ends up ignored, Git does not descend into it,
	// so negated child rules cannot un-ignore files inside an ignored parent directory.
	parts := strings.Split(normRel, "/")
	for i := 1; i < len(parts); i++ {
		ancestor := strings.Join(parts[:i], "/")
		if evalGitignorePath(rules, ancestor, true) {
			return true
		}
	}
	return evalGitignorePath(rules, normRel, isDir)
}

func gitignoreRuleMatches(r gitignoreRule, normRel string, isDir bool) bool {
	if r.dirOnly && !isDir {
		return false
	}
	if r.anchored {
		return matchGlobPath(r.pattern, normRel)
	}
	base := normRel
	if idx := strings.LastIndexByte(normRel, '/'); idx >= 0 {
		base = normRel[idx+1:]
	}
	if matchGlobSegment(r.pattern, base) {
		return true
	}
	return matchGlobPath(r.pattern, normRel)
}

func matchGlobPath(pattern, path string) bool {
	patSegs := strings.Split(pattern, "/")
	pathSegs := strings.Split(path, "/")
	return matchGlobSegments(patSegs, pathSegs)
}

func matchGlobSegments(patSegs, pathSegs []string) bool {
	if len(patSegs) == 0 {
		return len(pathSegs) == 0
	}
	if patSegs[0] == "**" {
		if matchGlobSegments(patSegs[1:], pathSegs) {
			return true
		}
		if len(pathSegs) > 0 {
			return matchGlobSegments(patSegs, pathSegs[1:])
		}
		return false
	}
	if len(pathSegs) == 0 {
		return false
	}
	if !matchGlobSegment(patSegs[0], pathSegs[0]) {
		return false
	}
	return matchGlobSegments(patSegs[1:], pathSegs[1:])
}

func matchGlobSegment(pattern, value string) bool {
	if pattern == "*" || pattern == value {
		return true
	}
	ok, err := filepath.Match(pattern, value)
	return err == nil && ok
}

// AppendGitignorePatterns safely appends missing AI artifact ignore patterns to <rootDir>/.gitignore
// using temp-file atomic replacement while preserving existing content and line endings.
func AppendGitignorePatterns(rootDir string, patterns []string) ([]string, error) {
	root := filepath.Clean(strings.TrimSpace(rootDir))
	if root == "" {
		return nil, os.ErrInvalid
	}
	gitignorePath := filepath.Join(root, ".gitignore")
	existingBytes, err := os.ReadFile(gitignorePath)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	existing := string(existingBytes)
	rules := parseGitignoreLines(existing)

	var toAdd []string
	for _, p := range patterns {
		tr := strings.TrimSpace(p)
		if tr == "" {
			continue
		}
		isDir := strings.HasSuffix(tr, "/")
		rel := strings.TrimSuffix(tr, "/")
		if isPathIgnoredByGitignore(rules, rel, isDir) {
			continue
		}
		toAdd = append(toAdd, tr)
		if r, ok := parseGitignoreRule(tr); ok {
			rules = append(rules, r)
		}
	}
	if len(toAdd) == 0 {
		return nil, nil
	}

	lineEnding := "\n"
	if strings.Contains(existing, "\r\n") {
		lineEnding = "\r\n"
	}
	var b strings.Builder
	b.WriteString(existing)
	if existing != "" && !strings.HasSuffix(existing, "\n") {
		b.WriteString(lineEnding)
	}
	if existing != "" && !strings.Contains(existing, "# AgentDeck AI local artifacts") {
		b.WriteString(lineEnding)
	}
	if !strings.Contains(existing, "# AgentDeck AI local artifacts") {
		b.WriteString("# AgentDeck AI local artifacts")
		b.WriteString(lineEnding)
	}
	for _, p := range toAdd {
		b.WriteString(p)
		b.WriteString(lineEnding)
	}

	tmpFile, err := os.CreateTemp(root, ".gitignore.agent_deck_*")
	if err != nil {
		return nil, err
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.WriteString(b.String()); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return nil, err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	if err := os.Rename(tmpPath, gitignorePath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	return toAdd, nil
}
