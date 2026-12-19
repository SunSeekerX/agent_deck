package gitops

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	defaultMaxPatchBytes     = 256 * 1024
	maxRefFileBytes          = 4 << 20
	wslUntrackedBatchChunkSz = 32
)

type wslUntrackedPreview struct {
	raw        []byte
	linkTarget string
	isSymlink  bool
}

// DiffFileStat summarizes per-file status and line deltas in a review diff.
type DiffFileStat struct {
	Path      string `json:"path"`
	Status    string `json:"status"` // M | A | D | R | ?
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

// BaseDiffSummary captures the diff between a base ref and HEAD (or the working tree),
// including untracked files and UTF-8 safe patch truncation metadata.
type BaseDiffSummary struct {
	BaseRef   string         `json:"baseRef"`
	BaseSHA   string         `json:"baseSha"`
	HeadSHA   string         `json:"headSha"`
	Files     []DiffFileStat `json:"files"`
	Patch     string         `json:"patch"`
	Untracked []string       `json:"untracked"`
	Truncated bool           `json:"truncated"`
}

// MergeBase resolves the merge-base commit SHA between baseRef and HEAD in dir.
// When baseRef is empty, it probes main, master, and HEAD in order. If merge-base
// fails (e.g. unrelated histories or single commit edge case), it falls back to rev-parse.
func MergeBase(ctx context.Context, dir, baseRef string) (string, error) {
	target, _, err := resolveVerifiedRepoTarget(ctx, dir)
	if err != nil {
		return "", err
	}
	resolvedRef, err := resolveBaseRefForTarget(ctx, target, baseRef)
	if err != nil {
		return "", err
	}
	return mergeBaseForTarget(ctx, target, resolvedRef)
}

// DiffAgainstBase computes the file stats and unified patch between baseRef (resolved via MergeBase)
// and either the working tree (when includeWorkingTree is true, including untracked files) or HEAD.
// Patch output is capped at maxPatchBytes (default 256 KiB when <= 0) on a valid UTF-8 rune boundary.
func DiffAgainstBase(ctx context.Context, dir, baseRef string, includeWorkingTree bool, maxPatchBytes int) (BaseDiffSummary, error) {
	if maxPatchBytes <= 0 {
		maxPatchBytes = defaultMaxPatchBytes
	}
	target, repoRoot, err := resolveVerifiedRepoTarget(ctx, dir)
	if err != nil {
		return BaseDiffSummary{}, err
	}

	resolvedRef, err := resolveBaseRefForTarget(ctx, target, baseRef)
	if err != nil {
		return BaseDiffSummary{}, err
	}
	baseSHA, err := mergeBaseForTarget(ctx, target, resolvedRef)
	if err != nil {
		return BaseDiffSummary{}, err
	}
	headRes, err := runGit(ctx, target, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return BaseDiffSummary{}, formatGitError("rev-parse HEAD", headRes, err)
	}
	headSHA := strings.TrimSpace(headRes.stdout)

	var diffRange []string
	if includeWorkingTree {
		diffRange = []string{baseSHA}
	} else {
		diffRange = []string{baseSHA, headSHA}
	}

	numstatArgs := append([]string{"diff", "--numstat", "-M"}, diffRange...)
	numstatRes, err := runGit(ctx, target, numstatArgs...)
	if err != nil {
		return BaseDiffSummary{}, formatGitError("diff --numstat", numstatRes, err)
	}

	nameStatusArgs := append([]string{"diff", "--name-status", "-M"}, diffRange...)
	nameStatusRes, err := runGit(ctx, target, nameStatusArgs...)
	if err != nil {
		return BaseDiffSummary{}, formatGitError("diff --name-status", nameStatusRes, err)
	}

	patchArgs := append([]string{"diff", "-M"}, diffRange...)
	patchRes, err := runGit(ctx, target, patchArgs...)
	if err != nil {
		return BaseDiffSummary{}, formatGitError("diff", patchRes, err)
	}

	files := parseDiffFiles(nameStatusRes.stdout, numstatRes.stdout)
	patchText, truncated := truncateUTF8Bytes(patchRes.stdout, maxPatchBytes)

	summary := BaseDiffSummary{
		BaseRef:   resolvedRef,
		BaseSHA:   baseSHA,
		HeadSHA:   headSHA,
		Files:     files,
		Patch:     patchText,
		Truncated: truncated,
	}

	if !includeWorkingTree {
		return summary, nil
	}

	untracked, err := listUntrackedFiles(ctx, target)
	if err != nil {
		return BaseDiffSummary{}, err
	}
	if len(untracked) == 0 {
		return summary, nil
	}
	summary.Untracked = untracked

	seen := make(map[string]struct{}, len(summary.Files))
	for _, f := range summary.Files {
		seen[f.Path] = struct{}{}
	}

	var patchBuf strings.Builder
	patchBuf.WriteString(summary.Patch)
	patchFull := summary.Truncated || patchBuf.Len() >= maxPatchBytes

	// Pre-fetch untracked file previews in batched WSL calls when targeting WSL.
	var wslPreviews map[string]wslUntrackedPreview
	wslReadLimit := int64(min(maxPatchBytes, maxDiffFileBytes)) + 1
	if !patchFull && target.isWSL && canRunWSLBatch() {
		wslPreviews = readWSLUntrackedPreviews(ctx, target, untracked, wslReadLimit)
	}

	for _, rel := range untracked {
		addedLines := 0
		if patchFull {
			summary.Truncated = true
			if _, exists := seen[rel]; !exists {
				summary.Files = append(summary.Files, DiffFileStat{
					Path:   rel,
					Status: "?",
				})
				seen[rel] = struct{}{}
			}
			continue
		}

		remaining := maxPatchBytes - patchBuf.Len()
		needSep := patchBuf.Len() > 0 && !strings.HasSuffix(patchBuf.String(), "\n")
		if needSep {
			remaining--
		}
		if remaining <= 0 {
			summary.Truncated = true
			patchFull = true
			if _, exists := seen[rel]; !exists {
				summary.Files = append(summary.Files, DiffFileStat{
					Path:   rel,
					Status: "?",
				})
				seen[rel] = struct{}{}
			}
			continue
		}

		var (
			raw           []byte
			linkTarget    string
			isSymlink     bool
			readErr       error
			truncatedRead bool
		)
		readCap := int64(min(remaining, maxDiffFileBytes)) + 1
		if target.isWSL && canRunWSLBatch() {
			if preview, ok := wslPreviews[rel]; ok {
				if preview.isSymlink {
					isSymlink = true
					linkTarget = preview.linkTarget
				} else {
					raw = preview.raw
					if int64(len(raw)) >= wslReadLimit {
						truncatedRead = true
						raw = trimIncompleteTrailingUTF8(raw[:wslReadLimit-1])
					} else if int64(len(raw)) > int64(remaining) {
						truncatedRead = true
						raw = trimIncompleteTrailingUTF8(raw[:remaining])
					}
				}
			} else {
				readErr = fmt.Errorf("preview unavailable")
			}
		} else {
			absPath := joinRepoChildPath(repoRoot, rel)
			raw, linkTarget, isSymlink, readErr = readUntrackedFilePreview(absPath, readCap)
			if readErr == nil && !isSymlink && int64(len(raw)) > int64(remaining) {
				truncatedRead = true
				raw = trimIncompleteTrailingUTF8(raw[:remaining])
			}
		}

		var syn string
		if readErr == nil {
			if isSymlink {
				syn, addedLines = buildSyntheticUntrackedSymlinkDiff(rel, linkTarget)
			} else {
				syn, addedLines = buildSyntheticUntrackedDiff(rel, raw, truncatedRead)
			}
		}

		if _, exists := seen[rel]; !exists {
			summary.Files = append(summary.Files, DiffFileStat{
				Path:      rel,
				Status:    "?",
				Additions: addedLines,
			})
			seen[rel] = struct{}{}
		}

		if syn == "" {
			continue
		}
		if needSep {
			patchBuf.WriteByte('\n')
		}
		if len(syn) <= remaining && !truncatedRead {
			patchBuf.WriteString(syn)
		} else {
			chunk, _ := truncateUTF8Bytes(syn, remaining)
			patchBuf.WriteString(chunk)
			summary.Truncated = true
			patchFull = true
		}
	}

	summary.Patch = patchBuf.String()
	return summary, nil
}

func resolveBaseRefForTarget(ctx context.Context, target gitTarget, baseRef string) (string, error) {
	trimmed := strings.TrimSpace(baseRef)
	if trimmed != "" {
		return validateGitRefArg(trimmed)
	}
	candidates := []struct {
		probe string
		label string
	}{
		{probe: "refs/heads/main^{commit}", label: "main"},
		{probe: "refs/heads/master^{commit}", label: "master"},
		{probe: "HEAD^{commit}", label: "HEAD"},
	}
	for _, cand := range candidates {
		if _, err := runGit(ctx, target, "rev-parse", "--verify", "--quiet", cand.probe); err == nil {
			return cand.label, nil
		}
	}
	res, err := runGit(ctx, target, "rev-parse", "--verify", "HEAD")
	return "", formatGitError("rev-parse default base", res, err)
}

func mergeBaseForTarget(ctx context.Context, target gitTarget, resolvedRef string) (string, error) {
	if mbRes, mbErr := runGit(ctx, target, "merge-base", resolvedRef, "HEAD"); mbErr == nil {
		if sha := strings.TrimSpace(mbRes.stdout); sha != "" {
			return sha, nil
		}
	}
	if rpRes, rpErr := runGit(ctx, target, "rev-parse", "--verify", resolvedRef+"^{commit}"); rpErr == nil {
		if sha := strings.TrimSpace(rpRes.stdout); sha != "" {
			return sha, nil
		}
	}
	rpRes, rpErr := runGit(ctx, target, "rev-parse", "--verify", resolvedRef)
	if rpErr != nil {
		return "", formatGitError("rev-parse "+resolvedRef, rpRes, rpErr)
	}
	return strings.TrimSpace(rpRes.stdout), nil
}

func listUntrackedFiles(ctx context.Context, target gitTarget) ([]string, error) {
	res, err := runGit(ctx, target, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, formatGitError("ls-files", res, err)
	}
	if res.stdout == "" {
		return nil, nil
	}
	parts := strings.Split(res.stdout, "\x00")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		out = append(out, strings.ReplaceAll(p, `\`, "/"))
	}
	sort.Strings(out)
	return out, nil
}

// ReadFileAtRef reads the exact full file content of relPath at any Git ref (including hidden
// checkpoint refs under refs/agent_deck/checkpoints/, commit SHAs, and branch names).
// Returns ("", false, nil) when relPath does not exist in ref, and rejects files larger than 4 MiB.
func ReadFileAtRef(ctx context.Context, dir, ref, relPath string) (content string, exists bool, err error) {
	cleanRef, err := validateGitRefArg(ref)
	if err != nil {
		return "", false, fmt.Errorf("invalid ref: %w", err)
	}
	if strings.Contains(cleanRef, "..") || strings.Contains(cleanRef, ":") || strings.HasPrefix(cleanRef, "/") {
		return "", false, fmt.Errorf("invalid ref %q", ref)
	}
	posixRel, err := validateGitObjectRelPath(relPath)
	if err != nil {
		return "", false, err
	}

	target, _, err := resolveVerifiedRepoTarget(ctx, dir)
	if err != nil {
		return "", false, err
	}

	objSpec := cleanRef + ":" + posixRel
	sizeRes, serr := runGit(ctx, target, "cat-file", "-s", objSpec)
	if serr != nil {
		if isGitPathMissingAtRefError(sizeRes) {
			return "", false, nil
		}
		return "", false, formatGitError("cat-file -s "+objSpec, sizeRes, serr)
	}
	if sz, perr := strconv.ParseInt(strings.TrimSpace(sizeRes.stdout), 10, 64); perr == nil && sz > maxRefFileBytes {
		return "", false, fmt.Errorf("file %q at ref %q exceeds %d byte limit (%d bytes)", posixRel, cleanRef, maxRefFileBytes, sz)
	}

	showRes, err := runGit(ctx, target, "show", objSpec)
	if err != nil {
		if isGitPathMissingAtRefError(showRes) {
			return "", false, nil
		}
		return "", false, formatGitError("show "+objSpec, showRes, err)
	}
	if len(showRes.stdout) > maxRefFileBytes {
		return "", false, fmt.Errorf("file %q at ref %q exceeds %d byte limit (%d bytes)", posixRel, cleanRef, maxRefFileBytes, len(showRes.stdout))
	}
	return showRes.stdout, true, nil
}

func isGitPathMissingAtRefError(res execResult) bool {
	if res.exitCode != 128 {
		return false
	}
	low := strings.ToLower(res.stderr)
	return strings.Contains(low, "does not exist") || strings.Contains(low, "exists on disk, but not in")
}

func validateGitObjectRelPath(relPath string) (string, error) {
	s := strings.TrimSpace(relPath)
	if s == "" {
		return "", fmt.Errorf("relative file path cannot be empty")
	}
	if strings.ContainsAny(s, "\x00\r\n") {
		return "", fmt.Errorf("invalid relative file path: control characters rejected")
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\`) || filepath.IsAbs(s) || isWindowsDrivePath(s) {
		return "", fmt.Errorf("absolute path rejected: %q", relPath)
	}
	norm := strings.ReplaceAll(s, `\`, "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", fmt.Errorf("path traversal '..' rejected: %q", relPath)
		}
	}
	cleaned := path.Clean(norm)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("invalid relative file path: %q", relPath)
	}
	return cleaned, nil
}

// readUntrackedFilePreview inspects fullPath with os.Lstat BEFORE opening so untracked symlinks
// NEVER traverse outside the repository or leak external file contents.
func readUntrackedFilePreview(fullPath string, readCap int64) (raw []byte, linkTarget string, isSymlink bool, err error) {
	info, err := os.Lstat(fullPath)
	if err != nil {
		return nil, "", false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, lerr := os.Readlink(fullPath)
		if lerr != nil {
			return nil, "", true, lerr
		}
		return nil, target, true, nil
	}
	if !info.Mode().IsRegular() {
		return nil, "", false, fmt.Errorf("non-regular untracked file")
	}
	data, rerr := readFileCapped(fullPath, readCap)
	if rerr != nil {
		return nil, "", false, rerr
	}
	return data, "", false, nil
}

const wslReadUntrackedPreviewsScript = `limit="$1"
shift
for f in "$@"; do
  if [ -L "$f" ]; then
    printf '__AD_ULINK__\t%s\n' "$f"
    readlink -- "$f" | base64
    printf '\n__AD_UEND__\n'
  elif [ -f "$f" ]; then
    printf '__AD_UFILE__\t%s\n' "$f"
    head -c "$limit" -- "$f" | base64
    printf '\n__AD_UEND__\n'
  fi
done`

func readWSLUntrackedPreviews(ctx context.Context, target gitTarget, paths []string, limit int64) map[string]wslUntrackedPreview {
	out := make(map[string]wslUntrackedPreview, len(paths))
	limitStr := strconv.FormatInt(limit, 10)
	for start := 0; start < len(paths); start += wslUntrackedBatchChunkSz {
		end := min(start+wslUntrackedBatchChunkSz, len(paths))
		args := make([]string, 0, end-start+1)
		args = append(args, limitStr)
		args = append(args, paths[start:end]...)
		res, err := runWSLScript(ctx, target.distro, target.unixDir, wslReadUntrackedPreviewsScript, args...)
		if err != nil {
			continue
		}
		parseWSLUntrackedPreviews(res.stdout, out)
	}
	return out
}

func parseWSLUntrackedPreviews(raw string, dst map[string]wslUntrackedPreview) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	var (
		curPath   string
		curIsLink bool
		b64Buf    strings.Builder
	)
	for _, line := range strings.Split(normalized, "\n") {
		if strings.HasPrefix(line, "__AD_UFILE__\t") {
			curPath = strings.TrimPrefix(line, "__AD_UFILE__\t")
			curIsLink = false
			b64Buf.Reset()
			continue
		}
		if strings.HasPrefix(line, "__AD_ULINK__\t") {
			curPath = strings.TrimPrefix(line, "__AD_ULINK__\t")
			curIsLink = true
			b64Buf.Reset()
			continue
		}
		if line == "__AD_UEND__" {
			if curPath != "" {
				if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64Buf.String())); err == nil {
					if curIsLink {
						dst[curPath] = wslUntrackedPreview{
							isSymlink:  true,
							linkTarget: strings.TrimRight(string(decoded), "\r\n"),
						}
					} else {
						dst[curPath] = wslUntrackedPreview{raw: decoded}
					}
				}
			}
			curPath = ""
			curIsLink = false
			b64Buf.Reset()
			continue
		}
		if curPath != "" {
			b64Buf.WriteString(line)
		}
	}
}

func parseDiffFiles(nameStatusRaw, numstatRaw string) []DiffFileStat {
	rawStats := ParseNumstat(numstatRaw)
	stats := make(map[string][2]int, len(rawStats))
	for k, v := range rawStats {
		cleanKey := strings.TrimPrefix(k, "/")
		prev := stats[cleanKey]
		stats[cleanKey] = [2]int{prev[0] + v[0], prev[1] + v[1]}
	}

	normalized := strings.ReplaceAll(nameStatusRaw, "\r\n", "\n")
	var files []DiffFileStat
	for _, line := range strings.Split(normalized, "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 2 {
			continue
		}
		codeRaw := strings.TrimSpace(fields[0])
		if codeRaw == "" {
			continue
		}
		status := mapDiffNameStatus(codeRaw[0])
		var rel string
		if (codeRaw[0] == 'R' || codeRaw[0] == 'C') && len(fields) >= 3 {
			rel = unquoteGitPath(fields[2])
		} else {
			rel = unquoteGitPath(fields[1])
		}
		if rel == "" {
			continue
		}
		st := stats[rel]
		files = append(files, DiffFileStat{
			Path:      rel,
			Status:    status,
			Additions: st[0],
			Deletions: st[1],
		})
	}
	return files
}

func mapDiffNameStatus(b byte) string {
	switch b {
	case 'A', 'C':
		return "A"
	case 'D':
		return "D"
	case 'R':
		return "R"
	default:
		return "M"
	}
}

func buildSyntheticUntrackedSymlinkDiff(relPath, linkTarget string) (diffText string, addedLines int) {
	cleanTarget := strings.ReplaceAll(strings.ReplaceAll(linkTarget, "\r", ""), "\n", "")
	var b strings.Builder
	b.WriteString("diff --git a/")
	b.WriteString(relPath)
	b.WriteString(" b/")
	b.WriteString(relPath)
	b.WriteString("\nnew file mode 120000\n--- /dev/null\n+++ b/")
	b.WriteString(relPath)
	b.WriteString("\n@@ -0,0 +1 @@\n+")
	b.WriteString(cleanTarget)
	b.WriteByte('\n')
	return b.String(), 1
}

func buildSyntheticUntrackedDiff(relPath string, raw []byte, truncatedRead bool) (diffText string, addedLines int) {
	sampleLen := min(len(raw), 8192)
	if bytes.IndexByte(raw[:sampleLen], 0) >= 0 {
		var b strings.Builder
		b.WriteString("diff --git a/")
		b.WriteString(relPath)
		b.WriteString(" b/")
		b.WriteString(relPath)
		b.WriteString("\nnew file mode 100644\nBinary files /dev/null and b/")
		b.WriteString(relPath)
		b.WriteString(" differ\n")
		return b.String(), 0
	}

	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	var b strings.Builder
	b.WriteString("diff --git a/")
	b.WriteString(relPath)
	b.WriteString(" b/")
	b.WriteString(relPath)
	b.WriteString("\nnew file mode 100644\n--- /dev/null\n+++ b/")
	b.WriteString(relPath)
	b.WriteByte('\n')
	if text == "" {
		return b.String(), 0
	}
	hasTrailingNL := strings.HasSuffix(text, "\n")
	trimmed := strings.TrimSuffix(text, "\n")
	lines := strings.Split(trimmed, "\n")
	addedLines = len(lines)
	b.WriteString(fmt.Sprintf("@@ -0,0 +1,%d @@\n", addedLines))
	for _, ln := range lines {
		b.WriteByte('+')
		b.WriteString(ln)
		b.WriteByte('\n')
	}
	if !hasTrailingNL && !truncatedRead {
		b.WriteString("\\ No newline at end of file\n")
	}
	return b.String(), addedLines
}

func truncateUTF8Bytes(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 {
		return "", len(s) > 0
	}
	if len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

func trimIncompleteTrailingUTF8(b []byte) []byte {
	if len(b) == 0 {
		return b
	}
	i := len(b) - 1
	for steps := 0; i > 0 && steps < 3 && !utf8.RuneStart(b[i]); steps++ {
		i--
	}
	if !utf8.FullRune(b[i:]) {
		return b[:i]
	}
	return b
}

func validateGitRefArg(ref string) (string, error) {
	s := strings.TrimSpace(ref)
	if s == "" {
		return "", fmt.Errorf("git ref cannot be empty")
	}
	if strings.HasPrefix(s, "-") {
		return "", fmt.Errorf("invalid git ref %q: leading '-' rejected", ref)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c == 0x7f {
			return "", fmt.Errorf("invalid git ref %q: control character or whitespace rejected", ref)
		}
	}
	return s, nil
}
