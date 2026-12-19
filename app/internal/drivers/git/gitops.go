package gitops

import (
	"bytes"
	"context"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"agent_deck/internal/core/env"
)

// findLocalGitRoot 沿祖先目录快速检测 .git 标记（零子进程开销），用于非 Git 目录秒级剪枝与工作树根定位。
func findLocalGitRoot(dir string) (string, bool) {
	cur := filepath.Clean(strings.TrimSpace(dir))
	if cur == "" || cur == "." {
		return "", false
	}
	for i := 0; i < 64; i++ {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return cur, true
		}
		parent := filepath.Dir(cur)
		if parent == cur || parent == "" {
			break
		}
		cur = parent
	}
	return "", false
}

func isInsideGitAdminDir(dir string) bool {
	s := strings.ReplaceAll(strings.TrimSpace(dir), `\`, "/")
	for _, seg := range strings.Split(s, "/") {
		if strings.EqualFold(seg, ".git") {
			return true
		}
	}
	return false
}

func canUseDirectLocalGitRoot(target gitTarget, dir string) bool {
	return !target.isWSL &&
		strings.TrimSpace(os.Getenv("GIT_DIR")) == "" &&
		strings.TrimSpace(os.Getenv("GIT_WORK_TREE")) == "" &&
		!isInsideGitAdminDir(dir)
}

func isHexSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// ReadDirectBranchFast reads the current branch name (or "(detached)" on detached HEAD)
// directly from .git/HEAD without spawning a git subprocess. Supports both regular .git
// directories and linked worktree .git files ("gitdir: ..."). Returns ("", "", false) for
// non-git directories, WSL UNC paths, reftable/invalid HEAD sentinels, or non-branch symrefs.
func ReadDirectBranchFast(dir string) (repoRoot, branch string, ok bool) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" || envscan.IsWSLPath(trimmed) {
		return "", "", false
	}
	target := resolveGitTarget(trimmed)
	if !canUseDirectLocalGitRoot(target, trimmed) {
		return "", "", false
	}
	root, found := findLocalGitRoot(target.hostDir)
	if !found {
		return "", "", false
	}
	dotGit := filepath.Join(root, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", "", false
	}
	gitDir := dotGit
	if !info.IsDir() {
		raw, rerr := readFileCapped(dotGit, 4096)
		if rerr != nil {
			return "", "", false
		}
		line := strings.TrimSpace(firstNonEmptyLine(string(raw)))
		if !strings.HasPrefix(strings.ToLower(line), "gitdir:") {
			return "", "", false
		}
		targetDir := strings.TrimSpace(line[len("gitdir:"):])
		if targetDir == "" {
			return "", "", false
		}
		if !filepath.IsAbs(targetDir) && !isWindowsDrivePath(targetDir) {
			targetDir = filepath.Clean(filepath.Join(root, filepath.FromSlash(targetDir)))
		}
		gi, serr := os.Stat(targetDir)
		if serr != nil || !gi.IsDir() {
			return "", "", false
		}
		gitDir = targetDir
	}
	rawHead, herr := readFileCapped(filepath.Join(gitDir, "HEAD"), 1024)
	if herr != nil {
		return "", "", false
	}
	head := strings.TrimSpace(string(rawHead))
	if head == "" {
		return "", "", false
	}
	if strings.HasPrefix(head, "ref:") {
		refTarget := strings.TrimSpace(strings.TrimPrefix(head, "ref:"))
		if !strings.HasPrefix(refTarget, "refs/heads/") {
			return "", "", false
		}
		br := strings.TrimSpace(strings.TrimPrefix(refTarget, "refs/heads/"))
		if br == "" || br == ".invalid" || strings.HasPrefix(br, ".invalid/") {
			return "", "", false
		}
		return normalizeLocalRepoRoot(root), br, true
	}
	if isHexSHA(head) {
		return normalizeLocalRepoRoot(root), "(detached)", true
	}
	return "", "", false
}

// DetectRepoStatus inspects dir to determine if it belongs to a Git repository and returns
// its current branch, ahead/behind counts, and working tree / staged file changes (including diff numstat).
func DetectRepoStatus(ctx context.Context, dir string) (RepoStatus, error) {
	return detectRepoStatus(ctx, dir, "", false)
}

// DetectRepoStatusSummary performs a lightweight Git status probe suitable for workspace sidebar badges:
// skips non-Git local folders without spawning git.exe and runs only `git status --porcelain=v2 --branch -uall`
// (omitting extra rev-parse and diff --numstat subprocesses).
func DetectRepoStatusSummary(ctx context.Context, dir string) (RepoStatus, error) {
	return detectRepoStatus(ctx, dir, "", true)
}

const wslDetectRepoStatusScript = `top=$(git rev-parse --show-toplevel 2>&1) || { printf '%s\n' "$top" >&2; exit 12; }
printf '__AD_TOP__\n%s\n' "$top"
st=$(git -C "$top" -c core.quotepath=false status --porcelain=v2 --branch -uall 2>&1) || { printf '%s\n' "$st" >&2; exit 13; }
printf '__AD_STATUS__\n%s\n' "$st"
if [ "$1" = "0" ]; then
  if printf '%s\n' "$st" | grep -qE '^[12u] .[^.]'; then
    printf '__AD_UNSTAGED__\n'
    git -C "$top" -c core.quotepath=false diff --numstat 2>/dev/null
  fi
  if printf '%s\n' "$st" | grep -qE '^[12u] [^.].'; then
    printf '__AD_STAGED__\n'
    git -C "$top" -c core.quotepath=false diff --cached --numstat 2>/dev/null
  fi
fi`

func applyNumstatToChanges(changes []FileChange, unstagedStats, stagedStats map[string][2]int) {
	if len(changes) == 0 || (len(unstagedStats) == 0 && len(stagedStats) == 0) {
		return
	}
	for i := range changes {
		if changes[i].Staged {
			if stat, ok := stagedStats[changes[i].RelPath]; ok {
				changes[i].AddedLines = stat[0]
				changes[i].RemovedLines = stat[1]
			}
		} else if changes[i].Code != "U" {
			if stat, ok := unstagedStats[changes[i].RelPath]; ok {
				changes[i].AddedLines = stat[0]
				changes[i].RemovedLines = stat[1]
			}
		}
	}
}

func hasTrackedStagedAndUnstaged(changes []FileChange) (staged, unstaged bool) {
	for _, ch := range changes {
		if ch.Staged {
			staged = true
		} else if ch.Code != "U" {
			unstaged = true
		}
		if staged && unstaged {
			return true, true
		}
	}
	return staged, unstaged
}

func parseWSLBatchRepoStatus(raw string) (top, statusRaw, unstagedRaw, stagedRaw string) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	var (
		section     string
		statusBuf   strings.Builder
		unstagedBuf strings.Builder
		stagedBuf   strings.Builder
	)
	for _, line := range strings.Split(normalized, "\n") {
		switch line {
		case "__AD_TOP__":
			section = "top"
			continue
		case "__AD_STATUS__":
			section = "status"
			continue
		case "__AD_UNSTAGED__":
			section = "unstaged"
			continue
		case "__AD_STAGED__":
			section = "staged"
			continue
		}
		switch section {
		case "top":
			if top == "" && strings.TrimSpace(line) != "" {
				top = strings.TrimSpace(line)
			}
		case "status":
			statusBuf.WriteString(line)
			statusBuf.WriteByte('\n')
		case "unstaged":
			unstagedBuf.WriteString(line)
			unstagedBuf.WriteByte('\n')
		case "staged":
			stagedBuf.WriteString(line)
			stagedBuf.WriteByte('\n')
		}
	}
	return top, statusBuf.String(), unstagedBuf.String(), stagedBuf.String()
}

func detectRepoStatusWSLBatch(ctx context.Context, target gitTarget, trimmed string, now time.Time, summaryOnly bool) (RepoStatus, error) {
	sumArg := "0"
	if summaryOnly {
		sumArg = "1"
	}
	res, err := runWSLScript(ctx, target.distro, target.unixDir, wslDetectRepoStatusScript, sumArg)
	if err != nil {
		if res.exitCode == 12 {
			if isNotGitRepoStderr(res.stderr) {
				return RepoStatus{IsRepo: false, TargetDir: trimmed, CheckedAt: now}, nil
			}
			return RepoStatus{IsRepo: false, TargetDir: trimmed, CheckedAt: now}, formatGitError("rev-parse", res, err)
		}
		if res.exitCode == 13 {
			return RepoStatus{IsRepo: false, TargetDir: trimmed, CheckedAt: now}, formatGitError("status", res, err)
		}
		return RepoStatus{IsRepo: false, TargetDir: trimmed, CheckedAt: now}, formatGitError("status", res, err)
	}
	rawTop, statusRaw, unstagedRaw, stagedRaw := parseWSLBatchRepoStatus(res.stdout)
	if rawTop == "" {
		return RepoStatus{IsRepo: false, TargetDir: trimmed, CheckedAt: now}, nil
	}
	st := RepoStatus{
		IsRepo:      true,
		TargetDir:   trimmed,
		IsWSL:       true,
		WSLDistro:   target.distro,
		WSLUnixRoot: rawTop,
		CheckedAt:   now,
	}
	if target.distro != "" {
		st.RepoRoot = wslUnixToUNCPath(target.distro, rawTop)
	} else {
		st.RepoRoot = rawTop
	}
	branch, upstream, headSHA, ahead, behind, changes := ParsePorcelainV2Status(statusRaw)
	st.Branch = branch
	st.Upstream = upstream
	st.HeadSHA = headSHA
	st.Ahead = ahead
	st.Behind = behind
	if !summaryOnly && len(changes) > 0 {
		var unstagedStats, stagedStats map[string][2]int
		if strings.TrimSpace(unstagedRaw) != "" {
			unstagedStats = ParseNumstat(unstagedRaw)
		}
		if strings.TrimSpace(stagedRaw) != "" {
			stagedStats = ParseNumstat(stagedRaw)
		}
		applyNumstatToChanges(changes, unstagedStats, stagedStats)
	}
	st.Changes = changes
	st.Clean = len(changes) == 0
	return st, nil
}

func detectRepoStatus(ctx context.Context, dir, knownLocalRoot string, summaryOnly bool) (RepoStatus, error) {
	now := time.Now()
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return RepoStatus{IsRepo: false, CheckedAt: now}, nil
	}
	target := resolveGitTarget(trimmed)
	if target.isWSL && canRunWSLBatch() {
		return detectRepoStatusWSLBatch(ctx, target, trimmed, now, summaryOnly)
	}

	var st RepoStatus
	if knownLocalRoot != "" && !target.isWSL {
		st = RepoStatus{
			IsRepo:    true,
			TargetDir: trimmed,
			RepoRoot:  normalizeLocalRepoRoot(knownLocalRoot),
			CheckedAt: now,
		}
		target.hostDir = st.RepoRoot
	} else if canUseDirectLocalGitRoot(target, trimmed) {
		localRoot, ok := findLocalGitRoot(target.hostDir)
		if !ok {
			return RepoStatus{IsRepo: false, TargetDir: trimmed, CheckedAt: now}, nil
		}
		st = RepoStatus{
			IsRepo:    true,
			TargetDir: trimmed,
			RepoRoot:  normalizeLocalRepoRoot(localRoot),
			CheckedAt: now,
		}
		target.hostDir = st.RepoRoot
	}
	if !st.IsRepo {
		topRes, err := runGit(ctx, target, "rev-parse", "--show-toplevel")
		if err != nil {
			if isNotGitRepoStderr(topRes.stderr) {
				return RepoStatus{IsRepo: false, TargetDir: trimmed, CheckedAt: now}, nil
			}
			return RepoStatus{IsRepo: false, TargetDir: trimmed, CheckedAt: now}, formatGitError("rev-parse", topRes, err)
		}

		rawTop := strings.TrimSpace(topRes.stdout)
		if rawTop == "" {
			return RepoStatus{IsRepo: false, TargetDir: trimmed, CheckedAt: now}, nil
		}

		st = RepoStatus{
			IsRepo:    true,
			TargetDir: trimmed,
			IsWSL:     target.isWSL,
			WSLDistro: target.distro,
			CheckedAt: now,
		}
		if target.isWSL {
			st.WSLUnixRoot = rawTop
			if target.distro != "" {
				st.RepoRoot = wslUnixToUNCPath(target.distro, rawTop)
			} else {
				st.RepoRoot = rawTop
			}
			target.unixDir = rawTop
			target.hostDir = st.RepoRoot
		} else {
			st.RepoRoot = normalizeLocalRepoRoot(rawTop)
			target.hostDir = st.RepoRoot
		}
	}

	statusRes, err := runGit(ctx, target, "status", "--porcelain=v2", "--branch", "-uall")
	if err != nil {
		if isNotGitRepoStderr(statusRes.stderr) {
			return RepoStatus{IsRepo: false, TargetDir: trimmed, CheckedAt: now}, nil
		}
		return st, formatGitError("status", statusRes, err)
	}
	branch, upstream, headSHA, ahead, behind, changes := ParsePorcelainV2Status(statusRes.stdout)
	st.Branch = branch
	st.Upstream = upstream
	st.HeadSHA = headSHA
	st.Ahead = ahead
	st.Behind = behind

	if summaryOnly {
		st.Changes = changes
		st.Clean = len(changes) == 0
		return st, nil
	}

	if len(changes) > 0 {
		hasStaged, hasUnstaged := hasTrackedStagedAndUnstaged(changes)
		var unstagedStats, stagedStats map[string][2]int
		if hasUnstaged {
			if res, nerr := runGit(ctx, target, "diff", "--numstat"); nerr == nil {
				unstagedStats = ParseNumstat(res.stdout)
			}
		}
		if hasStaged {
			if res, nerr := runGit(ctx, target, "diff", "--cached", "--numstat"); nerr == nil {
				stagedStats = ParseNumstat(res.stdout)
			}
		}
		applyNumstatToChanges(changes, unstagedStats, stagedStats)
	}

	st.Changes = changes
	st.Clean = len(changes) == 0
	return st, nil
}

// FileDiff returns the old text, new text, and unified diff for a file in a Git repository.
// When staged is true, it compares HEAD against the index; otherwise it compares the index against the working tree.
func FileDiff(ctx context.Context, repoDir, relPath string, staged bool) (oldText, newText, unified string, err error) {
	return fileDiffInternal(ctx, repoDir, relPath, staged, true)
}

// FileDiffForViewer returns only the old text and new text for side-by-side/unified diff viewer
// rendering, skipping the extra `git diff -- <rel>` subprocess when unified diff text is not needed.
func FileDiffForViewer(ctx context.Context, repoDir, relPath string, staged bool) (oldText, newText string, err error) {
	oldText, newText, _, err = fileDiffInternal(ctx, repoDir, relPath, staged, false)
	return oldText, newText, err
}

// ReadHeadFile reads the HEAD version of relPath inside repoDir for lightweight editor gutter diff indicators.
func ReadHeadFile(ctx context.Context, repoDir, relPath string) (string, bool) {
	cleanRel, err := cleanRepoRelPath(relPath)
	if err != nil {
		return "", false
	}
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return "", false
	}
	res, err := runGit(ctx, target, "show", "HEAD:"+cleanRel)
	if err != nil {
		return "", false
	}
	return sanitizeDiffBlob(res.stdout), true
}

func fileDiffInternal(ctx context.Context, repoDir, relPath string, staged, wantUnified bool) (oldText, newText, unified string, err error) {
	cleanRel, err := cleanRepoRelPath(relPath)
	if err != nil {
		return "", "", "", err
	}
	target, repoRoot, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return "", "", "", err
	}

	if staged {
		if res, rerr := runGit(ctx, target, "show", "HEAD:"+cleanRel); rerr == nil {
			oldText = sanitizeDiffBlob(res.stdout)
		}
		if res, rerr := runGit(ctx, target, "show", ":"+cleanRel); rerr == nil {
			newText = sanitizeDiffBlob(res.stdout)
		}
		if wantUnified {
			if res, rerr := runGit(ctx, target, "diff", "--cached", "--", cleanRel); rerr == nil {
				unified = res.stdout
			}
		}
		return oldText, newText, unified, nil
	}

	if res, rerr := runGit(ctx, target, "show", ":"+cleanRel); rerr == nil {
		oldText = sanitizeDiffBlob(res.stdout)
	}
	absPath := joinRepoChildPath(repoRoot, cleanRel)
	if raw, rerr := readFileCapped(absPath, maxDiffFileBytes); rerr == nil {
		newText = sanitizeDiffBlob(string(raw))
	} else if !os.IsNotExist(rerr) && target.isWSL && target.distro == "" {
		// Fallback for raw Linux path without explicit distro.
		if res, gerr := runGit(ctx, target, "show", "HEAD:"+cleanRel); gerr == nil && oldText == "" {
			oldText = sanitizeDiffBlob(res.stdout)
		}
	}

	if wantUnified {
		if res, rerr := runGit(ctx, target, "diff", "--", cleanRel); rerr == nil {
			unified = res.stdout
		}
		if strings.TrimSpace(unified) == "" && oldText == "" && newText != "" {
			unified = buildSyntheticAddedUnifiedDiff(cleanRel, newText)
		}
	}
	return oldText, newText, unified, nil
}

// StageFiles stages the given repository-relative paths, or all changes when relPaths is empty.
func StageFiles(ctx context.Context, repoDir string, relPaths ...string) error {
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return err
	}
	if len(relPaths) == 0 {
		res, rerr := runGit(ctx, target, "add", "-A")
		if rerr != nil {
			return formatGitError("add", res, rerr)
		}
		return nil
	}
	args := make([]string, 0, len(relPaths)+2)
	args = append(args, "add", "--")
	for _, p := range relPaths {
		clean, perr := cleanRepoRelPath(p)
		if perr != nil {
			return perr
		}
		args = append(args, clean)
	}
	res, rerr := runGit(ctx, target, args...)
	if rerr != nil {
		return formatGitError("add", res, rerr)
	}
	return nil
}

// UnstageFiles removes the given paths (or all staged files when empty) from the Git index.
func UnstageFiles(ctx context.Context, repoDir string, relPaths ...string) error {
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return err
	}
	hasHead := false
	if _, herr := runGit(ctx, target, "rev-parse", "--verify", "HEAD"); herr == nil {
		hasHead = true
	}

	var args []string
	if hasHead {
		args = append(args, "reset", "HEAD")
	} else {
		args = append(args, "rm", "--cached", "-r")
	}
	if len(relPaths) > 0 {
		args = append(args, "--")
		for _, p := range relPaths {
			clean, perr := cleanRepoRelPath(p)
			if perr != nil {
				return perr
			}
			args = append(args, clean)
		}
	} else if !hasHead {
		args = append(args, ".")
	}

	res, rerr := runGit(ctx, target, args...)
	if rerr != nil {
		return formatGitError("unstage", res, rerr)
	}
	return nil
}

// RevertFile discards working tree modifications for a tracked file or removes an untracked file.
func RevertFile(ctx context.Context, repoDir, relPath string, isUntracked bool) error {
	cleanRel, err := cleanRepoRelPath(relPath)
	if err != nil {
		return err
	}
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return err
	}
	if isUntracked {
		res, rerr := runGit(ctx, target, "clean", "-f", "--", cleanRel)
		if rerr != nil {
			return formatGitError("clean", res, rerr)
		}
		return nil
	}
	res, rerr := runGit(ctx, target, "checkout", "--", cleanRel)
	if rerr != nil {
		res2, rerr2 := runGit(ctx, target, "restore", "--", cleanRel)
		if rerr2 != nil {
			return formatGitError("checkout", res, rerr)
		}
		_ = res2
	}
	return nil
}

// Commit creates a Git commit with the provided message from currently staged changes.
func Commit(ctx context.Context, repoDir, message string) (string, error) {
	msg := strings.TrimSpace(message)
	if msg == "" {
		return "", fmt.Errorf("commit message cannot be empty")
	}
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return "", err
	}
	res, rerr := runGit(ctx, target, "commit", "-m", msg)
	if rerr != nil {
		return "", formatGitError("commit", res, rerr)
	}
	if headRes, herr := runGit(ctx, target, "rev-parse", "--short", "HEAD"); herr == nil {
		return strings.TrimSpace(headRes.stdout), nil
	}
	return strings.TrimSpace(res.stdout), nil
}

// CreateWorktree creates an isolated Git worktree in the sibling directory
// <parent_of_repo>/<repo_name>_worktrees/<sanitized_branch>, optionally copying root .env* files
// and offsetting PORT values by PortOffset.
func CreateWorktree(ctx context.Context, opts CreateWorktreeOptions) (CreateWorktreeResult, error) {
	ctx, cancel := withMinimumTimeout(ctx, LongCommandTimeout)
	defer cancel()

	branch := SanitizeBranchName(opts.Branch)
	if branch == "" {
		return CreateWorktreeResult{}, fmt.Errorf("worktree branch name cannot be empty")
	}
	baseRef := strings.TrimSpace(opts.BaseRef)
	if strings.HasPrefix(baseRef, "-") || strings.ContainsAny(baseRef, "\x00\r\n") {
		return CreateWorktreeResult{}, fmt.Errorf("invalid base ref: %q", baseRef)
	}

	target, repoRoot, err := resolveVerifiedRepoTarget(ctx, opts.RepoDir)
	if err != nil {
		return CreateWorktreeResult{}, err
	}

	wtHost, wtUnix, err := ComputeWorktreePath(repoRoot, branch)
	if err != nil {
		return CreateWorktreeResult{}, err
	}
	// Ensure unique sibling path if directory already exists.
	if _, statErr := os.Stat(wtHost); statErr == nil {
		return CreateWorktreeResult{}, fmt.Errorf("worktree directory already exists: %s", wtHost)
	}
	parentDir := parentDirForHostPath(wtHost)
	if parentDir != "" {
		_ = os.MkdirAll(parentDir, 0o755)
	}

	wtGitArg := wtHost
	if target.isWSL && wtUnix != "" {
		wtGitArg = wtUnix
	}

	branchExists := false
	if _, berr := runGit(ctx, target, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); berr == nil {
		branchExists = true
	}

	var args []string
	if branchExists {
		args = []string{"worktree", "add", wtGitArg, branch}
	} else {
		args = []string{"worktree", "add", "-b", branch, wtGitArg}
		if baseRef != "" {
			args = append(args, baseRef)
		}
	}
	res, rerr := runGit(ctx, target, args...)
	if rerr != nil {
		return CreateWorktreeResult{}, formatGitError("worktree add", res, rerr)
	}

	if !target.isWSL {
		relativizeLinkedWorktreeGitDir(ctx, wtHost)
	}

	out := CreateWorktreeResult{
		RepoRoot:     repoRoot,
		WorktreePath: wtHost,
		WSLUnixPath:  wtUnix,
		IsWSL:        target.isWSL,
		WSLDistro:    target.distro,
		Branch:       branch,
	}

	if opts.CopyEnv || opts.PortOffset > 0 {
		copied, basePort, assignedPort, extraEnv, cerr := CopyEnvFilesWithPortOffset(repoRoot, wtHost, opts.PortOffset, opts.CopyEnv)
		if cerr != nil {
			// Worktree was created; keep it usable and report copy details in ExtraEnv when possible.
			out.ExtraEnv = extraEnv
		} else {
			out.CopiedEnvFiles = copied
			out.BasePort = basePort
			out.AssignedPort = assignedPort
			out.ExtraEnv = extraEnv
		}
	}
	return out, nil
}

// relativizeLinkedWorktreeGitDir rewrites a non-WSL linked worktree's `.git` pointer file to a
// relative POSIX-slash `gitdir:` path whenever both paths share the same volume, validating with
// `git rev-parse --is-inside-work-tree` (and restoring on failure). Leaving
// `<repo>/.git/worktrees/<name>/gitdir` intact keeps `git worktree list/remove` compatible with
// Git < 2.48 (e.g. Ubuntu 22.04/24.04) and Windows Git alike while allowing WSL Linux Git to
// operate seamlessly inside `/mnt/<drive>/...` linked worktrees.
func relativizeLinkedWorktreeGitDir(ctx context.Context, wtHost string) {
	wtAbs, err := filepath.Abs(strings.TrimSpace(wtHost))
	if err != nil || wtAbs == "" {
		return
	}
	if resolved, rerr := filepath.EvalSymlinks(wtAbs); rerr == nil {
		wtAbs = resolved
	}
	wtDotGit := filepath.Join(wtAbs, ".git")
	origDotGit, err := os.ReadFile(wtDotGit)
	if err != nil {
		return
	}
	line := strings.TrimSpace(firstNonEmptyLine(string(origDotGit)))
	if !strings.HasPrefix(line, "gitdir:") {
		return
	}
	rawGitDir := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if rawGitDir == "" {
		return
	}
	gitDirPath := filepath.FromSlash(rawGitDir)
	if !filepath.IsAbs(gitDirPath) && !isWindowsDrivePath(gitDirPath) {
		gitDirPath = filepath.Join(wtAbs, gitDirPath)
	}
	wtGitDirAbs, err := filepath.Abs(gitDirPath)
	if err != nil || wtGitDirAbs == "" {
		return
	}
	if resolved, rerr := filepath.EvalSymlinks(wtGitDirAbs); rerr == nil {
		wtGitDirAbs = resolved
	}
	if !strings.EqualFold(filepath.VolumeName(wtAbs), filepath.VolumeName(wtGitDirAbs)) {
		return
	}

	relGitDir, err := filepath.Rel(wtAbs, wtGitDirAbs)
	if err != nil {
		return
	}
	relGitDirPOSIX := filepath.ToSlash(relGitDir)
	if relGitDirPOSIX == "" || strings.HasPrefix(relGitDirPOSIX, "/") || isWindowsDrivePath(relGitDirPOSIX) {
		return
	}

	newDotGit := []byte("gitdir: " + relGitDirPOSIX + "\n")
	if err := writeFilePreservingHidden(wtDotGit, newDotGit); err != nil {
		return
	}

	wtTarget := resolveGitTarget(wtAbs)
	if chkRes, chkErr := runGit(ctx, wtTarget, "rev-parse", "--is-inside-work-tree"); chkErr != nil || strings.TrimSpace(chkRes.stdout) != "true" {
		_ = writeFilePreservingHidden(wtDotGit, origDotGit)
		return
	}
}

// listWorktreesRaw enumerates registered worktrees with a single `git worktree list --porcelain`
// invocation without probing per-worktree working-tree status.
func listWorktreesRaw(ctx context.Context, target gitTarget) ([]WorktreeInfo, error) {
	res, rerr := runGit(ctx, target, "worktree", "list", "--porcelain")
	if rerr != nil {
		return nil, formatGitError("worktree list", res, rerr)
	}
	list := ParseWorktreeListPorcelain(res.stdout)
	for i := range list {
		if target.isWSL {
			list[i].WSLUnixPath = list[i].Path
			if target.distro != "" {
				list[i].Path = wslUnixToUNCPath(target.distro, list[i].WSLUnixPath)
			}
		} else {
			list[i].Path = normalizeLocalRepoRoot(list[i].Path)
		}
		if list[i].Prunable {
			list[i].Clean = true
		}
	}
	return list, nil
}

const wslBatchWorktreesStatusScript = `for d in "$@"; do
  printf '__AD_WT_START__\t%s\n' "$d"
  if st=$(git -C "$d" -c core.quotepath=false status --porcelain=v2 --branch -uall 2>/dev/null); then
    printf '__AD_WT_STATUS__\n%s\n' "$st"
    if printf '%s\n' "$st" | grep -qE '^[12u] .[^.]'; then
      printf '__AD_WT_UNSTAGED__\n'
      git -C "$d" -c core.quotepath=false diff --numstat 2>/dev/null
    fi
    if printf '%s\n' "$st" | grep -qE '^[12u] [^.].'; then
      printf '__AD_WT_STAGED__\n'
      git -C "$d" -c core.quotepath=false diff --cached --numstat 2>/dev/null
    fi
  fi
  printf '__AD_WT_END__\n'
done`

type wslWorktreeBatchStat struct {
	branch       string
	changedFiles int
	addedLines   int
	removedLines int
	clean        bool
	valid        bool
}

func parseWSLBatchWorktreeStatuses(raw string) map[string]wslWorktreeBatchStat {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	out := make(map[string]wslWorktreeBatchStat)
	var (
		curDir      string
		section     string
		hasStatus   bool
		statusBuf   strings.Builder
		unstagedBuf strings.Builder
		stagedBuf   strings.Builder
	)
	flush := func() {
		if curDir == "" {
			return
		}
		if hasStatus {
			branch, _, _, _, _, changes := ParsePorcelainV2Status(statusBuf.String())
			if len(changes) > 0 {
				var unstagedStats, stagedStats map[string][2]int
				if strings.TrimSpace(unstagedBuf.String()) != "" {
					unstagedStats = ParseNumstat(unstagedBuf.String())
				}
				if strings.TrimSpace(stagedBuf.String()) != "" {
					stagedStats = ParseNumstat(stagedBuf.String())
				}
				applyNumstatToChanges(changes, unstagedStats, stagedStats)
			}
			rs := RepoStatus{IsRepo: true, Branch: branch, Changes: changes, Clean: len(changes) == 0}
			add, del := rs.TotalDiffLines()
			out[curDir] = wslWorktreeBatchStat{
				branch:       branch,
				changedFiles: rs.ChangedFileCount(),
				addedLines:   add,
				removedLines: del,
				clean:        rs.Clean,
				valid:        true,
			}
		}
		curDir = ""
		section = ""
		hasStatus = false
		statusBuf.Reset()
		unstagedBuf.Reset()
		stagedBuf.Reset()
	}
	for _, line := range strings.Split(normalized, "\n") {
		if strings.HasPrefix(line, "__AD_WT_START__\t") {
			flush()
			curDir = strings.TrimPrefix(line, "__AD_WT_START__\t")
			continue
		}
		switch line {
		case "__AD_WT_STATUS__":
			section = "status"
			hasStatus = true
			continue
		case "__AD_WT_UNSTAGED__":
			section = "unstaged"
			continue
		case "__AD_WT_STAGED__":
			section = "staged"
			continue
		case "__AD_WT_END__":
			flush()
			continue
		}
		switch section {
		case "status":
			statusBuf.WriteString(line)
			statusBuf.WriteByte('\n')
		case "unstaged":
			unstagedBuf.WriteString(line)
			unstagedBuf.WriteByte('\n')
		case "staged":
			stagedBuf.WriteString(line)
			stagedBuf.WriteByte('\n')
		}
	}
	flush()
	return out
}

// ListWorktrees enumerates all registered worktrees for a Git repository along with
// per-worktree change counts and +/- line statistics.
func ListWorktrees(ctx context.Context, repoDir string) ([]WorktreeInfo, error) {
	ctx, cancel := withMinimumTimeout(ctx, LongCommandTimeout)
	defer cancel()

	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return nil, err
	}
	list, err := listWorktreesRaw(ctx, target)
	if err != nil {
		return nil, err
	}

	probeIndices := make([]int, 0, min(len(list), 16))
	for i := range list {
		if i >= 16 {
			break
		}
		if list[i].Prunable {
			continue
		}
		probeIndices = append(probeIndices, i)
	}
	if len(probeIndices) == 0 {
		return list, nil
	}

	if target.isWSL && canRunWSLBatch() {
		unixDirs := make([]string, 0, len(probeIndices))
		for _, idx := range probeIndices {
			u := strings.TrimSpace(list[idx].WSLUnixPath)
			if u != "" && !strings.ContainsAny(u, "\x00\r\n") {
				unixDirs = append(unixDirs, u)
			}
		}
		if len(unixDirs) > 0 {
			if bRes, bErr := runWSLScript(ctx, target.distro, target.unixDir, wslBatchWorktreesStatusScript, unixDirs...); bErr == nil {
				parsed := parseWSLBatchWorktreeStatuses(bRes.stdout)
				for _, idx := range probeIndices {
					if st, ok := parsed[list[idx].WSLUnixPath]; ok && st.valid {
						list[idx].ChangedFiles = st.changedFiles
						list[idx].AddedLines = st.addedLines
						list[idx].RemovedLines = st.removedLines
						list[idx].Clean = st.clean
						if list[idx].Branch == "" && st.branch != "" {
							list[idx].Branch = st.branch
						}
					}
				}
				return list, nil
			}
		}
	}

	const maxWorkers = 6
	sem := make(chan struct{}, maxWorkers)
	var wg sync.WaitGroup
	for _, idx := range probeIndices {
		wtIdx := idx
		wtPath := list[wtIdx].Path
		knownRoot := ""
		if !target.isWSL {
			knownRoot = wtPath
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			subCtx, subCancel := context.WithTimeout(ctx, 8*time.Second)
			st, serr := detectRepoStatus(subCtx, wtPath, knownRoot, false)
			subCancel()
			if serr == nil && st.IsRepo {
				list[wtIdx].ChangedFiles = st.ChangedFileCount()
				add, del := st.TotalDiffLines()
				list[wtIdx].AddedLines = add
				list[wtIdx].RemovedLines = del
				list[wtIdx].Clean = st.Clean
				if list[wtIdx].Branch == "" && st.Branch != "" {
					list[wtIdx].Branch = st.Branch
				}
			}
		}()
	}
	wg.Wait()
	return list, nil
}

// MergeWorktreeBranch merges branch into the repository's currently checked-out branch using --no-ff.
// Before merging it verifies that the target working tree is clean and reports conflict files explicitly.
func MergeWorktreeBranch(ctx context.Context, repoDir, branch string) (MergeResult, error) {
	ctx, cancel := withMinimumTimeout(ctx, LongCommandTimeout)
	defer cancel()

	srcBranch := strings.TrimSpace(branch)
	if srcBranch == "" || strings.HasPrefix(srcBranch, "-") || strings.ContainsAny(srcBranch, "\x00\r\n") {
		return MergeResult{}, fmt.Errorf("invalid branch name: %q", branch)
	}

	st, err := DetectRepoStatus(ctx, repoDir)
	if err != nil {
		return MergeResult{}, err
	}
	if !st.IsRepo {
		return MergeResult{}, fmt.Errorf("directory is not a git repository")
	}
	if !st.Clean {
		return MergeResult{
			TargetBranch: st.Branch,
			SourceBranch: srcBranch,
		}, fmt.Errorf("working tree has uncommitted changes (%d files); commit or revert before merging", st.ChangedFileCount())
	}
	if strings.EqualFold(st.Branch, srcBranch) {
		return MergeResult{
			TargetBranch: st.Branch,
			SourceBranch: srcBranch,
		}, fmt.Errorf("cannot merge branch %q into itself", srcBranch)
	}

	target := resolveGitTarget(st.RepoRoot)
	res, merr := runGit(ctx, target, "merge", "--no-ff", srcBranch)
	outText := strings.TrimSpace(res.stdout)
	if merr == nil {
		return MergeResult{
			Merged:          true,
			AlreadyUpToDate: strings.Contains(strings.ToLower(outText), "already up to date"),
			TargetBranch:    st.Branch,
			SourceBranch:    srcBranch,
			Summary:         firstNonEmptyLine(outText),
		}, nil
	}

	// Query unmerged conflict paths so the UI can show exact files needing resolution.
	var conflicts []string
	if confRes, cerr := runGit(ctx, target, "diff", "--name-only", "--diff-filter=U"); cerr == nil {
		for _, line := range strings.Split(strings.ReplaceAll(confRes.stdout, "\r\n", "\n"), "\n") {
			if p := strings.TrimSpace(line); p != "" {
				conflicts = append(conflicts, p)
			}
		}
	}
	mr := MergeResult{
		Merged:        false,
		TargetBranch:  st.Branch,
		SourceBranch:  srcBranch,
		ConflictFiles: conflicts,
		Summary:       firstNonEmptyLine(strings.TrimSpace(res.stderr + "\n" + res.stdout)),
	}
	if len(conflicts) > 0 {
		return mr, fmt.Errorf("merge conflicts in %d file(s): %s", len(conflicts), strings.Join(conflicts, ", "))
	}
	return mr, formatGitError("merge", res, merr)
}

// AbortMerge aborts an in-progress conflicted merge cleanly.
func AbortMerge(ctx context.Context, repoDir string) error {
	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return err
	}
	res, rerr := runGit(ctx, target, "merge", "--abort")
	if rerr != nil {
		return formatGitError("merge --abort", res, rerr)
	}
	return nil
}

// RemoveWorktree removes a non-main worktree (forcing cleanup of copied untracked .env* files)
// and optionally deletes its associated local branch.
func RemoveWorktree(ctx context.Context, repoDir, wtPath string, deleteBranch bool) error {
	ctx, cancel := withMinimumTimeout(ctx, LongCommandTimeout)
	defer cancel()

	cleanTarget := strings.TrimSpace(wtPath)
	if cleanTarget == "" {
		return fmt.Errorf("worktree path cannot be empty")
	}

	target, _, err := resolveVerifiedRepoTarget(ctx, repoDir)
	if err != nil {
		return err
	}
	list, err := listWorktreesRaw(ctx, target)
	if err != nil {
		return err
	}

	var matched *WorktreeInfo
	for i := range list {
		if sameWorktreePath(list[i].Path, cleanTarget) || (list[i].WSLUnixPath != "" && list[i].WSLUnixPath == cleanTarget) {
			matched = &list[i]
			break
		}
	}
	if matched == nil {
		return fmt.Errorf("worktree not found: %s", cleanTarget)
	}
	if matched.IsMain {
		return fmt.Errorf("cannot remove main repository worktree")
	}

	gitArg := matched.Path
	if target.isWSL && matched.WSLUnixPath != "" {
		gitArg = matched.WSLUnixPath
	}

	res, rerr := runGit(ctx, target, "worktree", "remove", "--force", gitArg)
	if rerr != nil {
		return formatGitError("worktree remove", res, rerr)
	}
	_, _ = runGit(ctx, target, "worktree", "prune")

	if deleteBranch && matched.Branch != "" && !matched.Detached {
		if _, berr := runGit(ctx, target, "branch", "-d", matched.Branch); berr != nil {
			resD, derr := runGit(ctx, target, "branch", "-D", matched.Branch)
			if derr != nil {
				return formatGitError("branch -D", resD, derr)
			}
		}
	}
	return nil
}

// ComputeWorktreePath computes the zero-pollution sibling worktree directory:
// <parent_of_repo>/<repo_name>_worktrees/<sanitized_branch>.
func ComputeWorktreePath(repoRoot, branch string) (hostPath, wslUnixPath string, err error) {
	root := strings.TrimSpace(repoRoot)
	if root == "" {
		return "", "", fmt.Errorf("repository root cannot be empty")
	}
	seg := SanitizeWorktreeDirSegment(branch)
	if seg == "" {
		return "", "", fmt.Errorf("worktree branch cannot be empty")
	}

	if distro, unixRoot, ok := envscan.ToWSLUnixPath(root); ok {
		cleanUnix := path.Clean(strings.TrimRight(unixRoot, "/"))
		if cleanUnix == "" || cleanUnix == "/" || cleanUnix == "." {
			return "", "", fmt.Errorf("cannot create sibling worktree for root path %q", root)
		}
		parentUnix := path.Dir(cleanUnix)
		repoName := path.Base(cleanUnix)
		wtUnix := path.Join(parentUnix, repoName+"_worktrees", seg)
		return wslUnixToUNCPath(distro, wtUnix), wtUnix, nil
	}

	if isWindowsDrivePath(root) {
		norm := strings.ReplaceAll(root, "/", `\`)
		norm = strings.TrimRight(norm, `\`)
		if len(norm) <= 2 && norm[1] == ':' {
			return "", "", fmt.Errorf("cannot create sibling worktree for drive root %q", root)
		}
		idx := strings.LastIndexByte(norm, '\\')
		if idx <= 1 || idx+1 >= len(norm) {
			return "", "", fmt.Errorf("cannot determine parent directory for %q", root)
		}
		parentWin := norm[:idx]
		repoName := norm[idx+1:]
		if len(parentWin) == 2 && parentWin[1] == ':' {
			parentWin += `\`
		}
		wtWin := strings.TrimRight(parentWin, `\`) + `\` + repoName + `_worktrees\` + seg
		return wtWin, "", nil
	}

	cleanPOSIX := path.Clean(strings.ReplaceAll(root, `\`, "/"))
	if cleanPOSIX == "" || cleanPOSIX == "/" || cleanPOSIX == "." {
		return "", "", fmt.Errorf("cannot create sibling worktree for root path %q", root)
	}
	parentPOSIX := path.Dir(cleanPOSIX)
	repoName := path.Base(cleanPOSIX)
	wtPOSIX := path.Join(parentPOSIX, repoName+"_worktrees", seg)
	return wtPOSIX, "", nil
}

// SanitizeBranchName converts arbitrary user input into a valid, injection-safe Git branch name.
func SanitizeBranchName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, `\`, "/")
	segments := strings.Split(s, "/")
	outSegs := make([]string, 0, len(segments))
	strippedNonASCII := false
	for _, part := range segments {
		cleaned, hadNonASCII := sanitizeSlugPart(part, '-')
		if hadNonASCII {
			strippedNonASCII = true
		}
		if cleaned != "" {
			outSegs = append(outSegs, cleaned)
		}
	}
	branch := strings.Join(outSegs, "/")
	if branch == "" {
		branch = "wt_" + shortFNVHash(s)
	} else if strippedNonASCII {
		branch += "_" + shortFNVHash(s)
	}
	if len(branch) > 64 {
		branch = strings.TrimRight(branch[:64], "/-_.")
	}
	return branch
}

// BranchNameFromTask builds a deterministic, collision-resistant branch name (wt/<slug>) for a subtask.
func BranchNameFromTask(taskTitle string, index int) string {
	trimmed := strings.TrimSpace(taskTitle)
	slug, hadNonASCII := sanitizeSlugPart(trimmed, '_')
	if len(slug) > 28 {
		slug = strings.TrimRight(slug[:28], "_-")
	}
	hash := shortFNVHash(fmt.Sprintf("%d:%s", index, trimmed))
	switch {
	case slug == "":
		return fmt.Sprintf("wt/task_%d_%s", index, hash)
	case hadNonASCII:
		return fmt.Sprintf("wt/t%d_%s_%s", index, slug, hash)
	default:
		return fmt.Sprintf("wt/t%d_%s", index, slug)
	}
}

// SanitizeWorktreeDirSegment turns a Git branch name into an underscore-separated safe folder name.
func SanitizeWorktreeDirSegment(branch string) string {
	b := SanitizeBranchName(branch)
	if b == "" {
		return ""
	}
	seg := strings.ReplaceAll(b, "/", "_")
	seg = strings.ReplaceAll(seg, "-", "_")
	seg = collapseUnderscores(seg)
	seg = strings.Trim(seg, "_.")
	if seg == "" {
		return "wt_" + shortFNVHash(branch)
	}
	return seg
}

// CopyEnvFilesWithPortOffset copies root .env / .env.local / .env.development* files from repoRoot
// to wtDir when copyEnv is true, shifts PORT=<N> by portOffset when portOffset > 0, and returns ExtraEnv.
func CopyEnvFilesWithPortOffset(repoRoot, wtDir string, portOffset int, copyEnv bool) (copied []string, basePort, assignedPort int, extraEnv map[string]string, err error) {
	if copyEnv && strings.TrimSpace(repoRoot) != "" && strings.TrimSpace(wtDir) != "" {
		entries, rerr := os.ReadDir(repoRoot)
		if rerr != nil {
			err = rerr
		} else {
			names := make([]string, 0, 4)
			for _, ent := range entries {
				if ent.IsDir() {
					continue
				}
				if isEnvCopyCandidate(ent.Name()) {
					names = append(names, ent.Name())
				}
			}
			sort.Strings(names)
			for _, name := range names {
				src := filepath.Join(repoRoot, name)
				info, serr := os.Lstat(src)
				if serr != nil || info.Mode()&os.ModeSymlink != 0 || info.Size() > 1<<20 {
					continue
				}
				raw, freadErr := os.ReadFile(src)
				if freadErr != nil {
					continue
				}
				content := string(raw)
				if portOffset > 0 {
					updated, bPort, nPort, changed := RewriteEnvPortContent(content, portOffset)
					if changed {
						content = updated
						if basePort == 0 {
							basePort = bPort
							assignedPort = nPort
						}
					}
				}
				dst := filepath.Join(wtDir, name)
				perm := info.Mode().Perm()
				if perm == 0 {
					perm = 0o600
				}
				if werr := os.WriteFile(dst, []byte(content), perm); werr == nil {
					copied = append(copied, name)
				}
			}
		}
	}

	if portOffset > 0 {
		if assignedPort <= 0 {
			basePort = 3000
			assignedPort = basePort + portOffset
		}
		if assignedPort <= 65535 {
			extraEnv = map[string]string{
				"PORT": strconv.Itoa(assignedPort),
			}
		}
	}
	return copied, basePort, assignedPort, extraEnv, err
}

// RewriteEnvPortContent shifts PORT=<N> (including optional export prefix and quotes) by portOffset,
// preserving comments, formatting, and CRLF/LF line endings.
func RewriteEnvPortContent(content string, portOffset int) (updated string, basePort, newPort int, changed bool) {
	if portOffset <= 0 || content == "" {
		return content, 0, 0, false
	}
	lineEnding := "\n"
	if strings.Contains(content, "\r\n") {
		lineEnding = "\r\n"
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		leading := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		body := line[len(leading):]
		exportPrefix := ""
		if strings.HasPrefix(body, "export ") || strings.HasPrefix(body, "export\t") {
			rest := strings.TrimLeft(body[len("export"):], " \t")
			exportPrefix = body[:len(body)-len(rest)]
			body = rest
		}
		eqIdx := strings.IndexByte(body, '=')
		if eqIdx <= 0 {
			continue
		}
		keyRaw := body[:eqIdx]
		if strings.TrimSpace(keyRaw) != "PORT" {
			continue
		}
		valPart := body[eqIdx+1:]
		valLeadLen := len(valPart) - len(strings.TrimLeft(valPart, " \t"))
		valLead := valPart[:valLeadLen]
		valRest := valPart[valLeadLen:]

		// Preserve inline comment after whitespace + '#'.
		commentSuffix := ""
		valueToken := valRest
		if hashIdx := findInlineCommentIndex(valRest); hashIdx >= 0 {
			valueToken = strings.TrimRight(valRest[:hashIdx], " \t")
			commentSuffix = valRest[len(valueToken):]
		} else {
			trimmedToken := strings.TrimRight(valRest, " \t")
			commentSuffix = valRest[len(trimmedToken):]
			valueToken = trimmedToken
		}

		quoteChar := byte(0)
		inner := valueToken
		if len(inner) >= 2 && ((inner[0] == '"' && inner[len(inner)-1] == '"') || (inner[0] == '\'' && inner[len(inner)-1] == '\'')) {
			quoteChar = inner[0]
			inner = inner[1 : len(inner)-1]
		}
		n, perr := strconv.Atoi(strings.TrimSpace(inner))
		if perr != nil || n <= 0 || n+portOffset > 65535 {
			continue
		}
		next := n + portOffset
		var formatted string
		if quoteChar != 0 {
			formatted = string(quoteChar) + strconv.Itoa(next) + string(quoteChar)
		} else {
			formatted = strconv.Itoa(next)
		}
		lines[i] = leading + exportPrefix + keyRaw + "=" + valLead + formatted + commentSuffix
		if basePort == 0 {
			basePort = n
			newPort = next
		}
		changed = true
	}
	if !changed {
		return content, 0, 0, false
	}
	return strings.Join(lines, lineEnding), basePort, newPort, true
}

// BuildAgentPromptCommand builds an injection-safe POSIX shell command launching agentID
// with an initial task prompt according to each official CLI's argument specification.
func BuildAgentPromptCommand(agentID, prompt string) string {
	return BuildAgentPromptCommandForShell(agentID, prompt, false)
}

// BuildAgentPromptCommandForShell builds an injection-safe launch command for either POSIX shells
// (WSL/bash/zsh) or Windows PowerShell.
func BuildAgentPromptCommandForShell(agentID, prompt string, isPowerShell bool) string {
	id := strings.ToLower(strings.TrimSpace(agentID))
	cleanPrompt := sanitizePromptText(prompt)
	quote := QuotePOSIX
	if isPowerShell {
		quote = QuotePowerShell
	}

	switch id {
	case "", "shell":
		// Pure interactive shell never executes task text as a shell command.
		return ""
	case "claude", "claude_code":
		if cleanPrompt == "" {
			return "claude"
		}
		return "claude -- " + quote(cleanPrompt)
	case "codex":
		if cleanPrompt == "" {
			return "codex"
		}
		if strings.HasPrefix(cleanPrompt, "-") {
			return "codex -- " + quote(cleanPrompt)
		}
		return "codex " + quote(cleanPrompt)
	case "gemini":
		if cleanPrompt == "" {
			return "gemini"
		}
		return "gemini -i " + quote(cleanPrompt)
	case "opencode":
		if cleanPrompt == "" {
			return "opencode"
		}
		return "opencode --prompt " + quote(cleanPrompt)
	case "agy", "antigravity", "antigravity_cli":
		if cleanPrompt == "" {
			return "agy"
		}
		return "agy " + quote(cleanPrompt)
	case "grok", "grokbuild":
		if cleanPrompt == "" {
			return "grok"
		}
		return "grok " + quote(cleanPrompt)
	case "kiro", "kiro_cli":
		if cleanPrompt == "" {
			return "kiro-cli"
		}
		return "kiro-cli chat " + quote(cleanPrompt)
	case "cursor", "cursor_cli":
		if cleanPrompt == "" {
			return "cursor-agent"
		}
		return "cursor-agent " + quote(cleanPrompt)
	default:
		if !isSafeBinaryToken(id) {
			return ""
		}
		if cleanPrompt == "" {
			return id
		}
		return id + " " + quote(cleanPrompt)
	}
}

// QuotePOSIX safely single-quotes s for POSIX sh/bash/zsh, neutralizing $(), backticks,
// variable expansion, globs, pipelines, and command separators.
func QuotePOSIX(s string) string {
	clean := sanitizePromptText(s)
	return "'" + strings.ReplaceAll(clean, "'", `'\''`) + "'"
}

// QuotePowerShell safely single-quotes s for PowerShell, doubling ASCII and Unicode single quotes
// recognized by PowerShell's parser so no expression expansion or command injection can occur.
func QuotePowerShell(s string) string {
	clean := sanitizePromptText(s)
	var b strings.Builder
	b.Grow(len(clean) + 4)
	b.WriteByte('\'')
	for _, r := range clean {
		switch r {
		case '\'', '\u2018', '\u2019', '\u201a', '\u201b':
			b.WriteRune(r)
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func normalizeV2StatusByte(b byte) byte {
	if b == '.' {
		return ' '
	}
	return b
}

func skipSpaceSeparatedFields(line string, count int) (string, bool) {
	pos := 0
	for i := 0; i < count; i++ {
		idx := strings.IndexByte(line[pos:], ' ')
		if idx < 0 {
			return "", false
		}
		pos += idx + 1
	}
	return line[pos:], true
}

// ParsePorcelainV2Status parses `git status --porcelain=v2 --branch -uall` output, extracting
// branch, upstream, short HEAD SHA, ahead/behind counts, and FileChange entries matching ParsePorcelainStatus.
func ParsePorcelainV2Status(raw string) (branch, upstream, headSHA string, ahead, behind int, changes []FileChange) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		if line == "" {
			continue
		}
		switch line[0] {
		case '#':
			switch {
			case strings.HasPrefix(line, "# branch.oid "):
				oid := strings.TrimSpace(strings.TrimPrefix(line, "# branch.oid "))
				if oid != "" && oid != "(initial)" {
					if len(oid) > 7 {
						oid = oid[:7]
					}
					headSHA = oid
				}
			case strings.HasPrefix(line, "# branch.head "):
				branch = strings.TrimSpace(strings.TrimPrefix(line, "# branch.head "))
			case strings.HasPrefix(line, "# branch.upstream "):
				upstream = strings.TrimSpace(strings.TrimPrefix(line, "# branch.upstream "))
			case strings.HasPrefix(line, "# branch.ab "):
				for _, tok := range strings.Fields(strings.TrimPrefix(line, "# branch.ab ")) {
					if strings.HasPrefix(tok, "+") {
						ahead, _ = strconv.Atoi(tok[1:])
					} else if strings.HasPrefix(tok, "-") {
						behind, _ = strconv.Atoi(tok[1:])
					}
				}
			}
		case '1':
			if len(line) < 5 || line[1] != ' ' {
				continue
			}
			x, y := line[2], line[3]
			rest, ok := skipSpaceSeparatedFields(line, 8)
			if !ok {
				continue
			}
			relPath := unquoteGitPath(rest)
			if relPath == "" {
				continue
			}
			nx, ny := normalizeV2StatusByte(x), normalizeV2StatusByte(y)
			if x != '.' {
				changes = append(changes, FileChange{
					RelPath:        relPath,
					Code:           mapPorcelainCode(x),
					IndexStatus:    nx,
					WorkTreeStatus: ny,
					Staged:         true,
				})
			}
			if y != '.' {
				changes = append(changes, FileChange{
					RelPath:        relPath,
					Code:           mapPorcelainCode(y),
					IndexStatus:    nx,
					WorkTreeStatus: ny,
					Staged:         false,
				})
			}
		case '2':
			if len(line) < 5 || line[1] != ' ' {
				continue
			}
			x, y := line[2], line[3]
			rest, ok := skipSpaceSeparatedFields(line, 9)
			if !ok {
				continue
			}
			left, right, hasTab := strings.Cut(rest, "\t")
			relPath := unquoteGitPath(left)
			origPath := ""
			if hasTab {
				origPath = unquoteGitPath(right)
			}
			if relPath == "" {
				continue
			}
			nx, ny := normalizeV2StatusByte(x), normalizeV2StatusByte(y)
			if x != '.' {
				changes = append(changes, FileChange{
					RelPath:        relPath,
					OrigPath:       origPath,
					Code:           mapPorcelainCode(x),
					IndexStatus:    nx,
					WorkTreeStatus: ny,
					Staged:         true,
				})
			}
			if y != '.' {
				changes = append(changes, FileChange{
					RelPath:        relPath,
					Code:           mapPorcelainCode(y),
					IndexStatus:    nx,
					WorkTreeStatus: ny,
					Staged:         false,
				})
			}
		case 'u':
			if len(line) < 5 || line[1] != ' ' {
				continue
			}
			x, y := line[2], line[3]
			rest, ok := skipSpaceSeparatedFields(line, 10)
			if !ok {
				continue
			}
			relPath := unquoteGitPath(rest)
			if relPath == "" {
				continue
			}
			nx, ny := normalizeV2StatusByte(x), normalizeV2StatusByte(y)
			if x != '.' {
				changes = append(changes, FileChange{
					RelPath:        relPath,
					Code:           mapPorcelainCode(x),
					IndexStatus:    nx,
					WorkTreeStatus: ny,
					Staged:         true,
				})
			}
			if y != '.' {
				changes = append(changes, FileChange{
					RelPath:        relPath,
					Code:           mapPorcelainCode(y),
					IndexStatus:    nx,
					WorkTreeStatus: ny,
					Staged:         false,
				})
			}
		case '?':
			if len(line) < 3 || line[1] != ' ' {
				continue
			}
			if rel := unquoteGitPath(line[2:]); rel != "" {
				changes = append(changes, FileChange{
					RelPath:        rel,
					Code:           "U",
					IndexStatus:    '?',
					WorkTreeStatus: '?',
					Staged:         false,
				})
			}
		}
	}
	return branch, upstream, headSHA, ahead, behind, changes
}

// ParsePorcelainStatus parses `git status --porcelain=v1 -b -uall` output.
func ParsePorcelainStatus(raw string) (branch, upstream string, ahead, behind int, changes []FileChange) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	for _, line := range lines {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			branch, upstream, ahead, behind = parseBranchHeader(strings.TrimPrefix(line, "## "))
			continue
		}
		if len(line) < 4 {
			continue
		}
		x := line[0]
		y := line[1]
		pathPart := line[3:]
		if x == '!' && y == '!' {
			continue
		}
		if x == '?' && y == '?' {
			rel := unquoteGitPath(pathPart)
			if rel != "" {
				changes = append(changes, FileChange{
					RelPath:        rel,
					Code:           "U",
					IndexStatus:    x,
					WorkTreeStatus: y,
					Staged:         false,
				})
			}
			continue
		}

		origPath := ""
		relPath := unquoteGitPath(pathPart)
		if (x == 'R' || x == 'C' || y == 'R' || y == 'C') && strings.Contains(pathPart, " -> ") {
			left, right, ok := strings.Cut(pathPart, " -> ")
			if ok {
				origPath = unquoteGitPath(left)
				relPath = unquoteGitPath(right)
			}
		}
		if relPath == "" {
			continue
		}

		if x != ' ' && x != '?' {
			changes = append(changes, FileChange{
				RelPath:        relPath,
				OrigPath:       origPath,
				Code:           mapPorcelainCode(x),
				IndexStatus:    x,
				WorkTreeStatus: y,
				Staged:         true,
			})
		}
		if y != ' ' && y != '?' {
			changes = append(changes, FileChange{
				RelPath:        relPath,
				Code:           mapPorcelainCode(y),
				IndexStatus:    x,
				WorkTreeStatus: y,
				Staged:         false,
			})
		}
	}
	return branch, upstream, ahead, behind, changes
}

// ParseNumstat parses `git diff --numstat` output into relPath -> [added, removed].
func ParseNumstat(raw string) map[string][2]int {
	out := make(map[string][2]int)
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		add, _ := strconv.Atoi(parts[0])
		del, _ := strconv.Atoi(parts[1])
		rel := normalizeNumstatPath(parts[2])
		if rel != "" {
			prev := out[rel]
			out[rel] = [2]int{prev[0] + add, prev[1] + del}
		}
	}
	return out
}

// ParseWorktreeListPorcelain parses `git worktree list --porcelain` output.
func ParseWorktreeListPorcelain(raw string) []WorktreeInfo {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	var out []WorktreeInfo
	var cur *WorktreeInfo
	flush := func() {
		if cur == nil || strings.TrimSpace(cur.Path) == "" {
			return
		}
		if len(out) == 0 {
			cur.IsMain = true
		}
		out = append(out, *cur)
		cur = nil
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "worktree "):
			flush()
			cur = &WorktreeInfo{
				Path:  strings.TrimSpace(strings.TrimPrefix(trimmed, "worktree ")),
				Clean: true,
			}
		case cur == nil:
			continue
		case strings.HasPrefix(trimmed, "HEAD "):
			sha := strings.TrimSpace(strings.TrimPrefix(trimmed, "HEAD "))
			if len(sha) > 8 {
				sha = sha[:8]
			}
			cur.HeadSHA = sha
		case strings.HasPrefix(trimmed, "branch "):
			ref := strings.TrimSpace(strings.TrimPrefix(trimmed, "branch "))
			cur.Branch = strings.TrimPrefix(ref, "refs/heads/")
		case trimmed == "detached":
			cur.Detached = true
			if cur.Branch == "" {
				cur.Branch = "(detached)"
			}
		case trimmed == "locked" || strings.HasPrefix(trimmed, "locked "):
			cur.Locked = true
		case trimmed == "prunable" || strings.HasPrefix(trimmed, "prunable "):
			cur.Prunable = true
		}
	}
	flush()
	return out
}

// --- Internal helpers ---

func resolveVerifiedRepoTarget(ctx context.Context, dir string) (gitTarget, string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return gitTarget{}, "", fmt.Errorf("repository directory cannot be empty")
	}
	target := resolveGitTarget(trimmed)
	if canUseDirectLocalGitRoot(target, trimmed) {
		if localRoot, ok := findLocalGitRoot(target.hostDir); ok {
			repoRoot := normalizeLocalRepoRoot(localRoot)
			target.hostDir = repoRoot
			return target, repoRoot, nil
		}
	}
	res, err := runGit(ctx, target, "rev-parse", "--show-toplevel")
	if err != nil {
		return gitTarget{}, "", formatGitError("rev-parse", res, err)
	}
	rawTop := strings.TrimSpace(res.stdout)
	if rawTop == "" {
		return gitTarget{}, "", fmt.Errorf("directory is not a git repository: %s", trimmed)
	}
	if target.isWSL {
		target.unixDir = rawTop
		if target.distro != "" {
			repoRoot := wslUnixToUNCPath(target.distro, rawTop)
			target.hostDir = repoRoot
			return target, repoRoot, nil
		}
		target.hostDir = rawTop
		return target, rawTop, nil
	}
	repoRoot := normalizeLocalRepoRoot(rawTop)
	target.hostDir = repoRoot
	return target, repoRoot, nil
}

func parseBranchHeader(hdr string) (branch, upstream string, ahead, behind int) {
	s := strings.TrimSpace(hdr)
	if strings.HasPrefix(s, "No commits yet on ") {
		return strings.TrimSpace(strings.TrimPrefix(s, "No commits yet on ")), "", 0, 0
	}
	if strings.HasPrefix(s, "Initial commit on ") {
		return strings.TrimSpace(strings.TrimPrefix(s, "Initial commit on ")), "", 0, 0
	}
	if strings.HasPrefix(s, "HEAD (no branch)") {
		return "(detached)", "", 0, 0
	}
	if idx := strings.LastIndex(s, " ["); idx >= 0 && strings.HasSuffix(s, "]") {
		bracket := s[idx+2 : len(s)-1]
		s = s[:idx]
		for _, part := range strings.Split(bracket, ",") {
			part = strings.TrimSpace(part)
			if strings.HasPrefix(part, "ahead ") {
				ahead, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(part, "ahead ")))
			} else if strings.HasPrefix(part, "behind ") {
				behind, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(part, "behind ")))
			}
		}
	}
	if left, right, ok := strings.Cut(s, "..."); ok {
		return strings.TrimSpace(left), strings.TrimSpace(right), ahead, behind
	}
	return strings.TrimSpace(s), "", ahead, behind
}

func mapPorcelainCode(b byte) string {
	switch b {
	case 'A', 'C':
		return "A"
	case 'D':
		return "D"
	case 'R':
		return "R"
	case '?':
		return "U"
	default:
		return "M"
	}
}

func unquoteGitPath(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			s = u
		} else {
			s = s[1 : len(s)-1]
		}
	}
	return strings.ReplaceAll(s, `\`, "/")
}

func normalizeNumstatPath(raw string) string {
	s := unquoteGitPath(raw)
	// Handle rename patterns like "a/{old.go => new.go}" or "old.go => new.go".
	if strings.Contains(s, " => ") {
		if lb := strings.IndexByte(s, '{'); lb >= 0 {
			if rb := strings.IndexByte(s[lb:], '}'); rb > 0 {
				inside := s[lb+1 : lb+rb]
				if _, right, ok := strings.Cut(inside, " => "); ok {
					prefix := s[:lb]
					suffix := s[lb+rb+1:]
					return strings.ReplaceAll(path.Clean(prefix+right+suffix), `\`, "/")
				}
			}
		}
		if _, right, ok := strings.Cut(s, " => "); ok {
			return unquoteGitPath(right)
		}
	}
	return s
}

func cleanRepoRelPath(rel string) (string, error) {
	s := strings.TrimSpace(rel)
	if s == "" || strings.ContainsAny(s, "\x00\r\n") {
		return "", fmt.Errorf("invalid relative file path")
	}
	s = strings.ReplaceAll(s, `\`, "/")
	s = strings.TrimPrefix(s, "./")
	s = strings.TrimPrefix(s, "/")
	cleaned := path.Clean(s)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", fmt.Errorf("path traversal rejected: %q", rel)
	}
	if strings.HasPrefix(cleaned, "-") {
		return "", fmt.Errorf("path starting with '-' rejected: %q", rel)
	}
	return cleaned, nil
}

func joinRepoChildPath(repoRoot, cleanRel string) string {
	if isWindowsDrivePath(repoRoot) || envscan.IsWSLPath(repoRoot) {
		return strings.TrimRight(strings.ReplaceAll(repoRoot, "/", `\`), `\`) + `\` + strings.ReplaceAll(cleanRel, "/", `\`)
	}
	return filepath.Join(repoRoot, filepath.FromSlash(cleanRel))
}

func readFileCapped(filePath string, limit int64) ([]byte, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

func sanitizeDiffBlob(s string) string {
	sampleLen := len(s)
	if sampleLen > 8192 {
		sampleLen = 8192
	}
	if bytes.IndexByte([]byte(s[:sampleLen]), 0) >= 0 {
		return ""
	}
	return strings.ReplaceAll(s, "\r\n", "\n")
}

func buildSyntheticAddedUnifiedDiff(relPath, content string) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	var b strings.Builder
	b.WriteString("--- /dev/null\n")
	b.WriteString("+++ b/" + relPath + "\n")
	b.WriteString(fmt.Sprintf("@@ -0,0 +1,%d @@\n", len(lines)))
	for _, ln := range lines {
		b.WriteByte('+')
		b.WriteString(ln)
		b.WriteByte('\n')
	}
	return b.String()
}

func isEnvCopyCandidate(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	for _, skip := range []string{".example", ".sample", ".template", ".dist"} {
		if strings.HasSuffix(low, skip) {
			return false
		}
	}
	if low == ".env" || low == ".env.local" || low == ".env.development" || low == ".env.development.local" {
		return true
	}
	return strings.HasPrefix(low, ".env.development.")
}

func findInlineCommentIndex(s string) int {
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return i
		}
	}
	return -1
}

func sanitizePromptText(prompt string) string {
	s := strings.ReplaceAll(prompt, "\x00", "")
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func isSafeBinaryToken(tok string) bool {
	if tok == "" || len(tok) > 64 || strings.HasPrefix(tok, "-") {
		return false
	}
	for _, r := range tok {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

func sanitizeSlugPart(raw string, sep byte) (string, bool) {
	var b strings.Builder
	lastSep := false
	hadNonASCII := false
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastSep = false
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
			lastSep = false
		case r == '_' || r == '-' || unicode.IsSpace(r) || r == '.':
			if b.Len() > 0 && !lastSep {
				b.WriteByte(sep)
				lastSep = true
			}
		default:
			if r > 127 {
				hadNonASCII = true
			}
			if b.Len() > 0 && !lastSep {
				b.WriteByte(sep)
				lastSep = true
			}
		}
	}
	return strings.Trim(b.String(), "_-."), hadNonASCII
}

func collapseUnderscores(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prev := false
	for i := 0; i < len(s); i++ {
		if s[i] == '_' {
			if !prev {
				b.WriteByte('_')
				prev = true
			}
			continue
		}
		b.WriteByte(s[i])
		prev = false
	}
	return b.String()
}

func shortFNVHash(s string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	return fmt.Sprintf("%04x", h.Sum32()&0xffff)
}

func wslMountToWindowsPath(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "/mnt/") || len(s) < 6 {
		return "", false
	}
	drive := s[5]
	if !((drive >= 'a' && drive <= 'z') || (drive >= 'A' && drive <= 'Z')) {
		return "", false
	}
	if len(s) == 6 {
		return strings.ToUpper(string(drive)) + `:\`, true
	}
	if s[6] != '/' {
		return "", false
	}
	rest := strings.ReplaceAll(s[7:], "/", `\`)
	return strings.ToUpper(string(drive)) + `:\` + rest, true
}

func wslUnixToUNCPath(distro, unixPath string) string {
	d := strings.TrimSpace(distro)
	u := strings.TrimSpace(unixPath)
	if d == "" {
		return u
	}
	trimmed := strings.TrimPrefix(strings.ReplaceAll(u, `\`, "/"), "/")
	if trimmed == "" {
		return `\\wsl.localhost\` + d
	}
	return `\\wsl.localhost\` + d + `\` + strings.ReplaceAll(trimmed, "/", `\`)
}

func isWindowsDrivePath(p string) bool {
	s := strings.TrimSpace(p)
	return len(s) >= 2 && s[1] == ':' && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z'))
}

func normalizeLocalRepoRoot(raw string) string {
	s := strings.TrimSpace(raw)
	if isWindowsDrivePath(s) {
		return strings.TrimRight(strings.ReplaceAll(s, "/", `\`), `\`)
	}
	return filepath.Clean(s)
}

func parentDirForHostPath(p string) string {
	if isWindowsDrivePath(p) || envscan.IsWSLPath(p) {
		norm := strings.TrimRight(strings.ReplaceAll(p, "/", `\`), `\`)
		if idx := strings.LastIndexByte(norm, '\\'); idx > 2 {
			return norm[:idx]
		}
		return ""
	}
	return filepath.Dir(p)
}

func sameWorktreePath(a, b string) bool {
	na := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(a), "/", `\`), `\`)
	nb := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(b), "/", `\`), `\`)
	if envscan.IsWSLPath(na) || strings.HasPrefix(strings.TrimSpace(a), "/") {
		return na == nb
	}
	return strings.EqualFold(na, nb)
}

func isSafeDistroName(distro string) bool {
	if distro == "" || len(distro) > 128 || strings.HasPrefix(distro, "-") {
		return false
	}
	for _, r := range distro {
		if r <= 0x20 || r == 0x7f {
			return false
		}
		switch r {
		case '&', '|', '<', '>', '^', ';', '"', '\'', '`', '$', '%', '!', '(', ')', '/', '\\':
			return false
		}
	}
	return true
}

func isNotGitRepoStderr(stderr string) bool {
	low := strings.ToLower(stderr)
	return strings.Contains(low, "not a git repository") ||
		strings.Contains(low, "not a git repo") ||
		strings.Contains(low, "cannot change to")
}

func formatGitError(op string, res execResult, err error) error {
	detail := firstNonEmptyLine(strings.TrimSpace(res.stderr))
	if detail == "" {
		detail = firstNonEmptyLine(strings.TrimSpace(res.stdout))
	}
	if detail != "" {
		return fmt.Errorf("git %s: %s", op, detail)
	}
	return fmt.Errorf("git %s: %w", op, err)
}

func firstNonEmptyLine(s string) string {
	for _, ln := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			return t
		}
	}
	return ""
}

func withMinimumTimeout(ctx context.Context, dur time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		return context.WithTimeout(context.Background(), dur)
	}
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, dur)
}
