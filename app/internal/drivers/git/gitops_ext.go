package gitops

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// BranchInfo describes a local Git branch.
type BranchInfo struct {
	Name     string `json:"name"`
	Upstream string `json:"upstream,omitempty"`
	HeadSHA  string `json:"headSha,omitempty"`
	Current  bool   `json:"current"`
	Subject  string `json:"subject,omitempty"`
}

// StashEntry describes a single entry in the Git stash stack.
type StashEntry struct {
	Ref          string `json:"ref"`
	Message      string `json:"message"`
	RelativeTime string `json:"relativeTime"`
}

// DiffHunk represents one unified diff hunk that can be individually staged, unstaged, or reverted.
type DiffHunk struct {
	Index    int    `json:"index"`
	Header   string `json:"header"`
	OldStart int    `json:"oldStart"`
	OldLines int    `json:"oldLines"`
	NewStart int    `json:"newStart"`
	NewLines int    `json:"newLines"`
	Added    int    `json:"added"`
	Removed  int    `json:"removed"`
	Summary  string `json:"summary"`
	Patch    string `json:"patch"`
}

// BlameLine holds parsed git blame attribution for a single 1-based line.
type BlameLine struct {
	Line      int    `json:"line"`
	CommitSHA string `json:"commitSha"`
	ShortSHA  string `json:"shortSha"`
	Author    string `json:"author"`
	Date      string `json:"date"`
	Summary   string `json:"summary"`
	Content   string `json:"content"`
}

// CommitLogEntry describes one commit in a file's history timeline.
type CommitLogEntry struct {
	SHA          string `json:"sha"`
	ShortSHA     string `json:"shortSha"`
	Author       string `json:"author"`
	Date         string `json:"date"`
	RelativeDate string `json:"relativeDate"`
	Subject      string `json:"subject"`
	FilePath     string `json:"filePath,omitempty"`
	OldFilePath  string `json:"oldFilePath,omitempty"`
}

// ListBranches lists local branches in repoDir with the current branch flagged.
func ListBranches(ctx context.Context, repoDir string) ([]BranchInfo, error) {
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return nil, err
	}
	res, err := runGit(ctx, target, "for-each-ref", "--sort=-committerdate",
		"--format=%(HEAD)\t%(refname:short)\t%(upstream:short)\t%(objectname:short)\t%(contents:subject)",
		"refs/heads")
	if err != nil {
		return nil, gitCmdError("list branches", res, err)
	}
	var out []BranchInfo
	for _, line := range strings.Split(res.stdout, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 5)
		if len(parts) < 2 {
			continue
		}
		b := BranchInfo{
			Current: strings.TrimSpace(parts[0]) == "*",
			Name:    strings.TrimSpace(parts[1]),
		}
		if len(parts) >= 3 {
			b.Upstream = strings.TrimSpace(parts[2])
		}
		if len(parts) >= 4 {
			b.HeadSHA = strings.TrimSpace(parts[3])
		}
		if len(parts) >= 5 {
			b.Subject = strings.TrimSpace(parts[4])
		}
		if b.Name != "" {
			out = append(out, b)
		}
	}
	return out, nil
}

// CheckoutBranch switches to an existing branch or creates and checks out a new branch when createNew is true.
func CheckoutBranch(ctx context.Context, repoDir, branch string, createNew bool) error {
	name := strings.TrimSpace(branch)
	if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "\x00\r\n") {
		return fmt.Errorf("invalid branch name")
	}
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return err
	}
	var res execResult
	if createNew {
		res, err = runGit(ctx, target, "checkout", "-b", name)
	} else {
		res, err = runGit(ctx, target, "checkout", name)
	}
	if err != nil {
		return gitCmdError("checkout branch", res, err)
	}
	return nil
}

// Fetch runs `git fetch --prune` against remotes.
func Fetch(ctx context.Context, repoDir string) (string, error) {
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return "", err
	}
	lctx, cancel := withLongGitTimeout(ctx)
	defer cancel()
	res, err := runGit(lctx, target, "fetch", "--prune")
	if err != nil {
		return "", gitCmdError("fetch", res, err)
	}
	return strings.TrimSpace(firstNonEmptyGit(res.stdout, res.stderr)), nil
}

// Pull runs `git pull --ff-only` (falling back to standard pull if fast-forward is not possible).
func Pull(ctx context.Context, repoDir string) (string, error) {
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return "", err
	}
	lctx, cancel := withLongGitTimeout(ctx)
	defer cancel()
	res, err := runGit(lctx, target, "pull")
	if err != nil {
		return "", gitCmdError("pull", res, err)
	}
	return strings.TrimSpace(firstNonEmptyGit(res.stdout, res.stderr)), nil
}

// Push runs `git push` (setting upstream automatically if no upstream is configured).
func Push(ctx context.Context, repoDir string) (string, error) {
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return "", err
	}
	lctx, cancel := withLongGitTimeout(ctx)
	defer cancel()
	res, err := runGit(lctx, target, "push")
	if err != nil && strings.Contains(strings.ToLower(res.stderr), "no upstream branch") {
		if brRes, berr := runGit(lctx, target, "rev-parse", "--abbrev-ref", "HEAD"); berr == nil {
			br := strings.TrimSpace(brRes.stdout)
			if br != "" && br != "HEAD" {
				res, err = runGit(lctx, target, "push", "-u", "origin", br)
			}
		}
	}
	if err != nil {
		return "", gitCmdError("push", res, err)
	}
	return strings.TrimSpace(firstNonEmptyGit(res.stdout, res.stderr)), nil
}

// ListStashes returns the repository's Git stash list.
func ListStashes(ctx context.Context, repoDir string) ([]StashEntry, error) {
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return nil, err
	}
	res, err := runGit(ctx, target, "stash", "list", "--format=%gd\t%cr\t%gs")
	if err != nil {
		return nil, gitCmdError("stash list", res, err)
	}
	var out []StashEntry
	for _, line := range strings.Split(res.stdout, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		out = append(out, StashEntry{
			Ref:          strings.TrimSpace(parts[0]),
			RelativeTime: strings.TrimSpace(parts[1]),
			Message:      strings.TrimSpace(parts[2]),
		})
	}
	return out, nil
}

// PushStash creates a new stash entry.
func PushStash(ctx context.Context, repoDir, message string, includeUntracked bool) error {
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return err
	}
	args := []string{"stash", "push"}
	if includeUntracked {
		args = append(args, "-u")
	}
	if msg := strings.TrimSpace(message); msg != "" {
		args = append(args, "-m", msg)
	}
	res, err := runGit(ctx, target, args...)
	if err != nil {
		return gitCmdError("stash push", res, err)
	}
	return nil
}

// ApplyStash applies or pops the specified stash ref (e.g. "stash@{0}").
func ApplyStash(ctx context.Context, repoDir, ref string, pop bool) error {
	cleanRef := strings.TrimSpace(ref)
	if cleanRef == "" {
		cleanRef = "stash@{0}"
	}
	if strings.HasPrefix(cleanRef, "-") || strings.ContainsAny(cleanRef, "\x00\r\n") {
		return fmt.Errorf("invalid stash ref")
	}
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return err
	}
	sub := "apply"
	if pop {
		sub = "pop"
	}
	res, err := runGit(ctx, target, "stash", sub, cleanRef)
	if err != nil {
		return gitCmdError("stash "+sub, res, err)
	}
	return nil
}

// DropStash deletes the specified stash ref.
func DropStash(ctx context.Context, repoDir, ref string) error {
	cleanRef := strings.TrimSpace(ref)
	if cleanRef == "" || strings.HasPrefix(cleanRef, "-") || strings.ContainsAny(cleanRef, "\x00\r\n") {
		return fmt.Errorf("invalid stash ref")
	}
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return err
	}
	res, err := runGit(ctx, target, "stash", "drop", cleanRef)
	if err != nil {
		return gitCmdError("stash drop", res, err)
	}
	return nil
}

// ParseUnifiedDiffHunks splits a single-file unified diff into individually apply-able DiffHunk patches,
// preserving exact CRLF vs LF line endings in patch body lines so `git apply` works on core.autocrlf=false CRLF files.
func ParseUnifiedDiffHunks(unified string) (fileHeader string, hunks []DiffHunk) {
	if strings.TrimSpace(unified) == "" {
		return "", nil
	}
	lines := strings.Split(unified, "\n")
	var hdrLines []string
	var curLines []string
	var curHunk *DiffHunk

	flush := func() {
		if curHunk == nil {
			return
		}
		var b strings.Builder
		for _, hl := range hdrLines {
			b.WriteString(hl)
			b.WriteByte('\n')
		}
		for _, cl := range curLines {
			b.WriteString(cl)
			b.WriteByte('\n')
		}
		curHunk.Patch = b.String()
		hunks = append(hunks, *curHunk)
		curHunk = nil
		curLines = nil
	}

	inHeader := true
	for i, line := range lines {
		// Ignore single trailing empty line produced by strings.Split on trailing '\n'
		if i == len(lines)-1 && line == "" {
			continue
		}
		if strings.HasPrefix(line, "@@ ") {
			inHeader = false
			flush()
			cleanHdr := strings.TrimRight(line, "\r")
			os, ol, ns, nl, ctxSummary := parseHunkRangeHeader(cleanHdr)
			curHunk = &DiffHunk{
				Index:    len(hunks),
				Header:   cleanHdr,
				OldStart: os,
				OldLines: ol,
				NewStart: ns,
				NewLines: nl,
				Summary:  ctxSummary,
			}
			curLines = []string{cleanHdr}
			continue
		}
		if inHeader {
			hdrLines = append(hdrLines, strings.TrimRight(line, "\r"))
			continue
		}
		if curHunk != nil {
			curLines = append(curLines, line)
			if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
				curHunk.Added++
			} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
				curHunk.Removed++
			}
		}
	}
	flush()
	return strings.Join(hdrLines, "\n"), hunks
}

func parseHunkRangeHeader(line string) (oldStart, oldLines, newStart, newLines int, summary string) {
	// Format: @@ -a,b +c,d @@ optional context
	rest := strings.TrimPrefix(line, "@@ ")
	endIdx := strings.Index(rest, " @@")
	if endIdx < 0 {
		return 0, 0, 0, 0, ""
	}
	spec := strings.TrimSpace(rest[:endIdx])
	summary = strings.TrimSpace(rest[endIdx+3:])
	fields := strings.Fields(spec)
	if len(fields) >= 2 {
		oldStart, oldLines = parseHunkSpan(strings.TrimPrefix(fields[0], "-"))
		newStart, newLines = parseHunkSpan(strings.TrimPrefix(fields[1], "+"))
	}
	return oldStart, oldLines, newStart, newLines, summary
}

func parseHunkSpan(s string) (start, count int) {
	parts := strings.SplitN(s, ",", 2)
	start, _ = strconv.Atoi(parts[0])
	if len(parts) == 2 {
		count, _ = strconv.Atoi(parts[1])
	} else {
		count = 1
	}
	return start, count
}

// FileDiffHunks returns the individually stageable/revertible hunks for relPath.
func FileDiffHunks(ctx context.Context, repoDir, relPath string, staged bool) ([]DiffHunk, error) {
	cleanRel, err := cleanRepoRelPath(relPath)
	if err != nil {
		return nil, err
	}
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return nil, err
	}
	var args []string
	if staged {
		args = []string{"diff", "--cached", "-U3", "--", cleanRel}
	} else {
		args = []string{"diff", "-U3", "--", cleanRel}
	}
	res, err := runGit(ctx, target, args...)
	if err != nil {
		return nil, gitCmdError("diff hunks", res, err)
	}
	_, hunks := ParseUnifiedDiffHunks(res.stdout)
	return hunks, nil
}

// StageHunk stages a single unified diff hunk patch into the Git index.
func StageHunk(ctx context.Context, repoDir, patch string) error {
	return applyHunkPatch(ctx, repoDir, patch, "apply", "--cached", "--unidiff-zero", "-")
}

// UnstageHunk removes a single staged unified diff hunk patch from the Git index.
func UnstageHunk(ctx context.Context, repoDir, patch string) error {
	return applyHunkPatch(ctx, repoDir, patch, "apply", "--cached", "--reverse", "--unidiff-zero", "-")
}

// RevertHunk reverses a single unstaged unified diff hunk patch in the working tree.
func RevertHunk(ctx context.Context, repoDir, patch string) error {
	return applyHunkPatch(ctx, repoDir, patch, "apply", "--reverse", "--unidiff-zero", "-")
}

func applyHunkPatch(ctx context.Context, repoDir, patch string, args ...string) error {
	if strings.TrimSpace(patch) == "" {
		return fmt.Errorf("empty hunk patch")
	}
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return err
	}
	res, err := runGitWithStdin(ctx, target, patch, args...)
	if err != nil {
		return gitCmdError("apply hunk", res, err)
	}
	return nil
}

// FileBlame runs `git blame --line-porcelain` and returns per-line commit attribution.
func FileBlame(ctx context.Context, repoDir, relPath string) ([]BlameLine, error) {
	cleanRel, err := cleanRepoRelPath(relPath)
	if err != nil {
		return nil, err
	}
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return nil, err
	}
	res, err := runGit(ctx, target, "blame", "--line-porcelain", "--", cleanRel)
	if err != nil {
		return nil, gitCmdError("blame", res, err)
	}
	return ParsePorcelainBlame(res.stdout), nil
}

// ParsePorcelainBlame parses `git blame --porcelain` and `--line-porcelain` stdout into BlameLine records.
func ParsePorcelainBlame(raw string) []BlameLine {
	if raw == "" {
		return nil
	}
	type commitMeta struct {
		Author  string
		Date    string
		Summary string
	}
	metaBySHA := make(map[string]commitMeta)
	var out []BlameLine
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var cur BlameLine
	haveHeader := false
	for _, line := range lines {
		if strings.HasPrefix(line, "\t") {
			if haveHeader {
				if prev, ok := metaBySHA[cur.CommitSHA]; ok {
					if cur.Author == "" {
						cur.Author = prev.Author
					}
					if cur.Date == "" {
						cur.Date = prev.Date
					}
					if cur.Summary == "" {
						cur.Summary = prev.Summary
					}
				}
				metaBySHA[cur.CommitSHA] = commitMeta{
					Author:  cur.Author,
					Date:    cur.Date,
					Summary: cur.Summary,
				}
				cur.Content = line[1:]
				out = append(out, cur)
				cur = BlameLine{}
				haveHeader = false
			}
			continue
		}
		if !haveHeader {
			fields := strings.Fields(line)
			if len(fields) >= 3 && len(fields[0]) >= 7 && isHexSHA(fields[0]) {
				sha := fields[0]
				short := sha
				if len(short) > 7 {
					short = short[:7]
				}
				ln, _ := strconv.Atoi(fields[2])
				cur = BlameLine{
					Line:      ln,
					CommitSHA: sha,
					ShortSHA:  short,
				}
				haveHeader = true
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, "author "):
			cur.Author = strings.TrimSpace(strings.TrimPrefix(line, "author "))
		case strings.HasPrefix(line, "author-time "):
			if ts, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "author-time ")), 10, 64); err == nil && ts > 0 {
				cur.Date = time.Unix(ts, 0).Format("2006-01-02")
			}
		case strings.HasPrefix(line, "summary "):
			cur.Summary = strings.TrimSpace(strings.TrimPrefix(line, "summary "))
		}
	}
	return out
}

const commitLogRecordPrefix = "__AD_COMMIT__\t"

// FileHistory returns recent commits touching relPath (for Timeline view),
// tracking historical FilePath / OldFilePath across renames via `--follow --name-status`.
func FileHistory(ctx context.Context, repoDir, relPath string, limit int) ([]CommitLogEntry, error) {
	cleanRel, err := cleanRepoRelPath(relPath)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return nil, err
	}
	res, err := runGit(ctx, target, "-c", "core.quotepath=false", "log", fmt.Sprintf("-n%d", limit), "--follow", "--name-status",
		"--format="+commitLogRecordPrefix+"%H\t%h\t%an\t%ad\t%cr\t%s", "--date=short", "--", cleanRel)
	if err != nil {
		return nil, gitCmdError("file history", res, err)
	}
	var out []CommitLogEntry
	curIdx := -1
	for _, rawLine := range strings.Split(res.stdout, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, commitLogRecordPrefix) {
			parts := strings.SplitN(strings.TrimPrefix(line, commitLogRecordPrefix), "\t", 6)
			if len(parts) < 6 {
				curIdx = -1
				continue
			}
			out = append(out, CommitLogEntry{
				SHA:          strings.TrimSpace(parts[0]),
				ShortSHA:     strings.TrimSpace(parts[1]),
				Author:       strings.TrimSpace(parts[2]),
				Date:         strings.TrimSpace(parts[3]),
				RelativeDate: strings.TrimSpace(parts[4]),
				Subject:      strings.TrimSpace(parts[5]),
				FilePath:     cleanRel,
				OldFilePath:  cleanRel,
			})
			curIdx = len(out) - 1
			continue
		}
		if curIdx >= 0 {
			fields := strings.Split(line, "\t")
			if len(fields) >= 3 && (strings.HasPrefix(fields[0], "R") || strings.HasPrefix(fields[0], "C")) {
				out[curIdx].OldFilePath = strings.TrimSpace(fields[1])
				out[curIdx].FilePath = strings.TrimSpace(fields[2])
			} else if len(fields) >= 2 {
				p := strings.TrimSpace(fields[1])
				if p != "" {
					out[curIdx].FilePath = p
					out[curIdx].OldFilePath = p
				}
			}
		}
	}
	return out, nil
}

func resolvePathAtCommitAcrossRenames(ctx context.Context, target gitTarget, sha, relPath string) (oldPath, newPath string, found bool) {
	res, err := runGit(ctx, target, "-c", "core.quotepath=false", "log", "--follow", "--name-status",
		"--format="+commitLogRecordPrefix+"%H", "--", relPath)
	if err != nil {
		return "", "", false
	}
	matched := false
	for _, rawLine := range strings.Split(res.stdout, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, commitLogRecordPrefix) {
			if matched {
				break
			}
			curSHA := strings.TrimSpace(strings.TrimPrefix(line, commitLogRecordPrefix))
			if curSHA == sha || strings.HasPrefix(curSHA, sha) {
				matched = true
			}
			continue
		}
		if !matched {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) >= 3 && (strings.HasPrefix(fields[0], "R") || strings.HasPrefix(fields[0], "C")) {
			return strings.TrimSpace(fields[1]), strings.TrimSpace(fields[2]), true
		}
		if len(fields) >= 2 {
			p := strings.TrimSpace(fields[1])
			if p != "" {
				return p, p, true
			}
		}
	}
	return "", "", false
}

// CommitFileDiff returns parent vs commit text of relPath at commit sha for Diff viewing,
// automatically resolving historical paths across file renames (`git log --follow`).
func CommitFileDiff(ctx context.Context, repoDir, sha, relPath string) (oldText, newText string, err error) {
	cleanSHA := strings.TrimSpace(sha)
	if cleanSHA == "" || !isHexSHA(cleanSHA) {
		return "", "", fmt.Errorf("invalid commit sha")
	}
	cleanRel, err := cleanRepoRelPath(relPath)
	if err != nil {
		return "", "", err
	}
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return "", "", err
	}
	oldRel := cleanRel
	newRel := cleanRel

	newRes, newErr := runGit(ctx, target, "show", cleanSHA+":"+newRel)
	if newErr != nil {
		// File may have been renamed after cleanSHA; follow history to locate its path at cleanSHA.
		if histOld, histNew, ok := resolvePathAtCommitAcrossRenames(ctx, target, cleanSHA, cleanRel); ok && histNew != "" {
			oldRel = histOld
			newRel = histNew
			newRes, newErr = runGit(ctx, target, "show", cleanSHA+":"+newRel)
		}
	}
	if newErr != nil {
		return "", "", gitCmdError("show commit file", newRes, newErr)
	}
	newText = sanitizeDiffBlob(newRes.stdout)

	if oldRes, oldErr := runGit(ctx, target, "show", cleanSHA+"^:"+oldRel); oldErr == nil {
		oldText = sanitizeDiffBlob(oldRes.stdout)
	} else if oldRel == newRel {
		// If this commit itself renamed the file into newRel, locate the parent path from rename history.
		if histOld, _, ok := resolvePathAtCommitAcrossRenames(ctx, target, cleanSHA, newRel); ok && histOld != "" && histOld != newRel {
			if oldRes2, oldErr2 := runGit(ctx, target, "show", cleanSHA+"^:"+histOld); oldErr2 == nil {
				oldText = sanitizeDiffBlob(oldRes2.stdout)
			}
		}
	}
	return oldText, newText, nil
}

func withLongGitTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		return context.WithTimeout(context.Background(), LongCommandTimeout)
	}
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, LongCommandTimeout)
}

func gitCmdError(op string, res execResult, err error) error {
	msg := strings.TrimSpace(res.stderr)
	if msg == "" {
		msg = strings.TrimSpace(res.stdout)
	}
	if msg == "" && err != nil {
		msg = err.Error()
	}
	return fmt.Errorf("git %s: %s", op, msg)
}

func firstNonEmptyGit(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
