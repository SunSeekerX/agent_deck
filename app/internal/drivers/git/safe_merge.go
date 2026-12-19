package gitops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// SafeMergeResult reports the outcome of a two-stage conflict-isolated worktree merge.
type SafeMergeResult struct {
	Merged        bool     `json:"merged"`
	FastForward   bool     `json:"fastForward"`
	ConflictFiles []string `json:"conflictFiles,omitempty"`
	MergedSHA     string   `json:"mergedSha,omitempty"`
	Message       string   `json:"message,omitempty"`
}

type fingerprintUntrackedEntry struct {
	kind string // "F" (regular file) | "L" (symlink)
	path string
	hash string
}

const wslWorktreeFingerprintScript = `set -e
[ -e .git ] || exit 21
tmpdir=$(mktemp -d "${TMPDIR:-/tmp}/agent_deck_fp.XXXXXX")
trap 'rm -rf "$tmpdir"' EXIT
hash_stdin() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum | awk '{print $1}'
  else
    shasum -a 256 | awk '{print $1}'
  fi
}
head_sha=""
if head_sha=$(git rev-parse --verify --quiet HEAD 2>/dev/null); then
  :
else
  head_sha=""
fi
diff_tmp="$tmpdir/diff.out"
if [ -n "$head_sha" ]; then
  git -c core.quotepath=false diff HEAD --binary --full-index > "$diff_tmp"
else
  { git -c core.quotepath=false diff --cached --binary --full-index && git -c core.quotepath=false diff --binary --full-index; } > "$diff_tmp"
fi
diff_hash=$(hash_stdin < "$diff_tmp")
printf 'H\t%s\n' "$head_sha"
printf 'D\t%s\n' "$diff_hash"
git -c core.quotepath=false ls-files --others --exclude-standard | LC_ALL=C sort | while IFS= read -r f; do
  [ -n "$f" ] || continue
  if [ -L "$f" ]; then
    link_target=$(readlink -- "$f")
    lh=$(printf '%s' "$link_target" | hash_stdin)
    printf 'L\t%s\t%s\n' "$lh" "$f"
  elif [ -f "$f" ]; then
    fh=$(hash_stdin < "$f")
    printf 'F\t%s\t%s\n' "$fh" "$f"
  fi
done
`

const (
	treeFingerprintPrefix        = "tree:"
	reviewedChangesCommitMessage = "chore(agent_deck): commit reviewed changes"
)

const wslTreeContentFingerprintScript = `set -e
[ -e .git ] || exit 21
tmpdir=$(mktemp -d "${TMPDIR:-/tmp}/agent_deck_treefp.XXXXXX")
trap 'rm -rf "$tmpdir"' EXIT
tmpidx="$tmpdir/index"
if git rev-parse --verify --quiet HEAD^{commit} >/dev/null 2>&1; then
  GIT_INDEX_FILE="$tmpidx" git -c core.splitIndex=false -c core.fsmonitor=false read-tree HEAD >/dev/null
fi
GIT_INDEX_FILE="$tmpidx" git -c core.splitIndex=false -c core.fsmonitor=false add -A >/dev/null
GIT_INDEX_FILE="$tmpidx" git -c core.splitIndex=false -c core.fsmonitor=false write-tree
`

// ComputeTreeContentFingerprint computes a tree-content fingerprint ("tree:<treeSHA>")
// representing the exact tracked + untracked (non-ignored) file tree at dir using an isolated
// temporary GIT_INDEX_FILE so the main .git/index is never mutated. Because the fingerprint depends
// purely on file tree contents (not commit SHAs), committing the exact reviewed files preserves
// the fingerprint while any subsequent code edit changes it.
func ComputeTreeContentFingerprint(ctx context.Context, dir string) (string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return "", fmt.Errorf("worktree directory cannot be empty")
	}
	target := resolveGitTarget(trimmed)
	if target.isWSL && canRunWSLBatch() {
		return computeTreeContentFingerprintWSL(ctx, target)
	}
	return computeTreeContentFingerprintLocal(ctx, target)
}

func computeTreeContentFingerprintWSL(ctx context.Context, target gitTarget) (string, error) {
	res, err := runWSLScript(ctx, target.distro, target.unixDir, wslTreeContentFingerprintScript)
	if err != nil {
		if res.exitCode == 21 {
			return "", fmt.Errorf("worktree missing .git marker at %s", target.unixDir)
		}
		return "", formatGitError("tree content fingerprint", res, err)
	}
	treeSHA := strings.TrimSpace(res.stdout)
	if treeSHA == "" {
		return "", fmt.Errorf("git write-tree returned empty tree sha")
	}
	return treeFingerprintPrefix + treeSHA, nil
}

func computeTreeContentFingerprintLocal(ctx context.Context, target gitTarget) (string, error) {
	if err := ensureDirectGitMarker(ctx, target); err != nil {
		return "", err
	}
	tmpDir, err := os.MkdirTemp("", "agent_deck_treefp_")
	if err != nil {
		return "", fmt.Errorf("create temp index dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	tmpIdx := filepath.Join(tmpDir, "index")
	idxEnv := []string{"GIT_INDEX_FILE=" + tmpIdx}

	if _, herr := runGit(ctx, target, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); herr == nil {
		if rtRes, rerr := runGitWithEnv(ctx, target, idxEnv, "-c", "core.splitIndex=false", "-c", "core.fsmonitor=false", "read-tree", "HEAD"); rerr != nil {
			return "", formatGitError("read-tree HEAD", rtRes, rerr)
		}
	}
	if addRes, aerr := runGitWithEnv(ctx, target, idxEnv, "-c", "core.splitIndex=false", "-c", "core.fsmonitor=false", "add", "-A"); aerr != nil {
		return "", formatGitError("add -A", addRes, aerr)
	}
	treeRes, err := runGitWithEnv(ctx, target, idxEnv, "-c", "core.splitIndex=false", "-c", "core.fsmonitor=false", "write-tree")
	if err != nil {
		return "", formatGitError("write-tree", treeRes, err)
	}
	treeSHA := strings.TrimSpace(treeRes.stdout)
	if treeSHA == "" {
		return "", fmt.Errorf("git write-tree returned empty tree sha")
	}
	return treeFingerprintPrefix + treeSHA, nil
}

// ComputeWorktreeFingerprint computes a deterministic SHA-256 hex digest over HEAD,
// tracked binary/text diffs against HEAD, and sorted untracked file names & content hashes.
// It enforces a fail-closed .git marker guard directly in dir so git never climbs into a parent repo.
func ComputeWorktreeFingerprint(ctx context.Context, dir string) (string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return "", fmt.Errorf("worktree directory cannot be empty")
	}
	target := resolveGitTarget(trimmed)
	if target.isWSL && canRunWSLBatch() {
		return computeWorktreeFingerprintWSL(ctx, target)
	}
	return computeWorktreeFingerprintLocal(ctx, target)
}

func computeWorktreeFingerprintWSL(ctx context.Context, target gitTarget) (string, error) {
	res, err := runWSLScript(ctx, target.distro, target.unixDir, wslWorktreeFingerprintScript)
	if err != nil {
		if res.exitCode == 21 {
			return "", fmt.Errorf("worktree missing .git marker at %s", target.unixDir)
		}
		return "", formatGitError("worktree fingerprint", res, err)
	}
	var (
		headSHA  string
		diffHash string
		hasDiff  bool
		entries  []fingerprintUntrackedEntry
	)
	normalized := strings.ReplaceAll(res.stdout, "\r\n", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		switch parts[0] {
		case "H":
			if len(parts) >= 2 {
				headSHA = strings.TrimSpace(parts[1])
			}
		case "D":
			if len(parts) >= 2 && strings.TrimSpace(parts[1]) != "" {
				diffHash = strings.TrimSpace(parts[1])
				hasDiff = true
			}
		case "F", "L":
			if len(parts) == 3 {
				entries = append(entries, fingerprintUntrackedEntry{
					kind: parts[0],
					hash: strings.TrimSpace(parts[1]),
					path: strings.ReplaceAll(parts[2], `\`, "/"),
				})
			}
		}
	}
	if !hasDiff {
		return "", fmt.Errorf("worktree fingerprint failed: missing diff digest")
	}
	return finalizeWorktreeFingerprint(headSHA, diffHash, entries), nil
}

func computeWorktreeFingerprintLocal(ctx context.Context, target gitTarget) (string, error) {
	if err := ensureDirectGitMarker(ctx, target); err != nil {
		return "", err
	}
	localDir := target.hostDir
	if target.isWSL && target.unixDir != "" {
		localDir = target.unixDir
	}

	headSHA := ""
	if headRes, herr := runGit(ctx, target, "rev-parse", "--verify", "--quiet", "HEAD"); herr == nil {
		headSHA = strings.TrimSpace(headRes.stdout)
	}

	var diffHash string
	if headSHA != "" {
		diffRes, derr := runGit(ctx, target, "diff", "HEAD", "--binary", "--full-index")
		if derr != nil {
			return "", formatGitError("diff HEAD", diffRes, derr)
		}
		diffHash = sha256HexString(diffRes.stdout)
	} else {
		cachedRes, cerr := runGit(ctx, target, "diff", "--cached", "--binary", "--full-index")
		if cerr != nil {
			return "", formatGitError("diff --cached", cachedRes, cerr)
		}
		workRes, werr := runGit(ctx, target, "diff", "--binary", "--full-index")
		if werr != nil {
			return "", formatGitError("diff", workRes, werr)
		}
		diffHash = sha256HexString(cachedRes.stdout + workRes.stdout)
	}

	untracked, err := listUntrackedFiles(ctx, target)
	if err != nil {
		return "", err
	}
	entries := make([]fingerprintUntrackedEntry, 0, len(untracked))
	for _, rel := range untracked {
		entry, ok, herr := hashLocalUntrackedEntry(localDir, rel)
		if herr != nil {
			return "", herr
		}
		if ok {
			entries = append(entries, entry)
		}
	}
	return finalizeWorktreeFingerprint(headSHA, diffHash, entries), nil
}

func hashLocalUntrackedEntry(repoDir, rel string) (fingerprintUntrackedEntry, bool, error) {
	absPath := joinRepoChildPath(repoDir, rel)
	info, err := os.Lstat(absPath)
	if err != nil {
		return fingerprintUntrackedEntry{}, false, fmt.Errorf("stat untracked %s: %w", rel, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		linkTarget, lerr := os.Readlink(absPath)
		if lerr != nil {
			return fingerprintUntrackedEntry{}, false, fmt.Errorf("readlink untracked %s: %w", rel, lerr)
		}
		return fingerprintUntrackedEntry{
			kind: "L",
			path: rel,
			hash: sha256HexString(linkTarget),
		}, true, nil
	}
	if !info.Mode().IsRegular() {
		return fingerprintUntrackedEntry{}, false, nil
	}
	f, err := os.Open(absPath)
	if err != nil {
		return fingerprintUntrackedEntry{}, false, fmt.Errorf("open untracked %s: %w", rel, err)
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fingerprintUntrackedEntry{}, false, fmt.Errorf("hash untracked %s: %w", rel, err)
	}
	return fingerprintUntrackedEntry{
		kind: "F",
		path: rel,
		hash: hex.EncodeToString(h.Sum(nil)),
	}, true, nil
}

func finalizeWorktreeFingerprint(headSHA, diffHash string, entries []fingerprintUntrackedEntry) string {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].path != entries[j].path {
			return entries[i].path < entries[j].path
		}
		return entries[i].kind < entries[j].kind
	})
	h := sha256.New()
	writeFramedHashField(h, "head", headSHA)
	writeFramedHashField(h, "diff_sha256", diffHash)
	for _, e := range entries {
		writeFramedHashField(h, "u_kind", e.kind)
		writeFramedHashField(h, "u_path", e.path)
		writeFramedHashField(h, "u_hash", e.hash)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func writeFramedHashField(w io.Writer, tag, val string) {
	_, _ = io.WriteString(w, tag)
	_, _ = w.Write([]byte{0})
	_, _ = io.WriteString(w, strconv.Itoa(len(val)))
	_, _ = w.Write([]byte{0})
	_, _ = io.WriteString(w, val)
	_, _ = w.Write([]byte{'\n'})
}

func sha256HexString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func ensureDirectGitMarker(ctx context.Context, target gitTarget) error {
	if target.isWSL && canRunWSLBatch() {
		if target.unixDir == "" {
			return fmt.Errorf("worktree directory cannot be empty")
		}
		res, err := runWSLScript(ctx, target.distro, target.unixDir, "[ -e .git ] || exit 21")
		if err != nil {
			if res.exitCode == 21 {
				return fmt.Errorf("worktree missing .git marker at %s", target.unixDir)
			}
			return formatGitError("check .git marker", res, err)
		}
		return nil
	}
	dir := target.hostDir
	if target.isWSL && target.unixDir != "" {
		dir = target.unixDir
	}
	if dir == "" {
		return fmt.Errorf("worktree directory cannot be empty")
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return fmt.Errorf("worktree missing .git marker at %s: %w", dir, err)
	}
	return nil
}

// SafeMergeWorktree performs a two-stage conflict-isolated merge of branch (checked out at worktreePath)
// into repoRoot:
//  1. Verifies worktreePath has a direct .git marker and matches expectedFingerprint (when non-empty).
//     When expectedFingerprint uses the tree-content form ("tree:<sha>"), verifies via
//     ComputeTreeContentFingerprint so committing reviewed files stays valid while any edit is blocked.
//  2. Verifies worktreePath is on branch and repoRoot is checked out on baseRef (failing closed on
//     detached HEAD or main-repo branch mismatch).
//  3. When worktreePath has uncommitted changes: commits those already-reviewed changes cleanly on
//     branch if expectedFingerprint is a verified "tree:<sha>" fingerprint; otherwise refuses dirty worktree.
//  4. Stage A: merges baseBranch inside worktreePath so any merge conflict is isolated, reported in
//     SafeMergeResult.ConflictFiles, and cleanly aborted without touching repoRoot.
//  5. Stage B: verifies repoRoot is clean, fast-forward merges branch (falling back to --no-ff --no-edit
//     when needed), and returns MergedSHA.
func SafeMergeWorktree(ctx context.Context, repoRoot, worktreePath, branch, baseRef, expectedFingerprint string) (SafeMergeResult, error) {
	ctx, cancel := withMinimumTimeout(ctx, LongCommandTimeout)
	defer cancel()

	cleanBranch, err := validateGitRefArg(branch)
	if err != nil {
		return SafeMergeResult{}, fmt.Errorf("invalid branch: %w", err)
	}
	cleanBaseRef := strings.TrimSpace(baseRef)
	if cleanBaseRef != "" {
		cleanBaseRef, err = validateGitRefArg(cleanBaseRef)
		if err != nil {
			return SafeMergeResult{}, fmt.Errorf("invalid baseRef: %w", err)
		}
	}
	if strings.TrimSpace(repoRoot) == "" {
		return SafeMergeResult{}, fmt.Errorf("repoRoot cannot be empty")
	}
	if strings.TrimSpace(worktreePath) == "" {
		return SafeMergeResult{}, fmt.Errorf("worktreePath cannot be empty")
	}

	// Step 1: fail-closed .git marker check + optional post-approval fingerprint guard.
	wtTarget := resolveGitTarget(worktreePath)
	if err := ensureDirectGitMarker(ctx, wtTarget); err != nil {
		return SafeMergeResult{}, err
	}
	expectedFP := strings.TrimSpace(expectedFingerprint)
	isTreeFP := strings.HasPrefix(expectedFP, treeFingerprintPrefix)
	if expectedFP != "" {
		var (
			actualFP string
			ferr     error
		)
		if isTreeFP {
			actualFP, ferr = ComputeTreeContentFingerprint(ctx, worktreePath)
		} else {
			actualFP, ferr = ComputeWorktreeFingerprint(ctx, worktreePath)
		}
		if ferr != nil {
			return SafeMergeResult{}, ferr
		}
		if !strings.EqualFold(actualFP, expectedFP) {
			return SafeMergeResult{
				Merged:  false,
				Message: "worktree fingerprint mismatch",
			}, fmt.Errorf("worktree fingerprint mismatch: expected %s, got %s", expectedFP, actualFP)
		}
	}

	// Step 2: confirm worktree branch checkout and strictly verify main repo branch matches baseRef
	// BEFORE making any commit or merge mutation.
	wtBranchRes, err := runGit(ctx, wtTarget, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil {
		return SafeMergeResult{
			Merged:  false,
			Message: "worktree branch mismatch",
		}, fmt.Errorf("worktree %s is detached or not on branch %q", worktreePath, cleanBranch)
	}
	wtBranch := strings.TrimSpace(wtBranchRes.stdout)
	if wtBranch != cleanBranch {
		return SafeMergeResult{
			Merged:  false,
			Message: "worktree branch mismatch",
		}, fmt.Errorf("worktree %s is on branch %q, expected %q", worktreePath, wtBranch, cleanBranch)
	}

	repoTarget, _, err := resolveVerifiedRepoTarget(ctx, repoRoot)
	if err != nil {
		return SafeMergeResult{}, err
	}
	mainBranchRes, err := runGit(ctx, repoTarget, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil || strings.TrimSpace(mainBranchRes.stdout) == "" {
		return SafeMergeResult{
			Merged:  false,
			Message: "main repository is in detached HEAD state",
		}, fmt.Errorf("main repository %s is in detached HEAD state; check out a target branch before merging", repoRoot)
	}
	mainBranch := strings.TrimSpace(mainBranchRes.stdout)
	baseBranch := strings.TrimPrefix(cleanBaseRef, "refs/heads/")
	if baseBranch == "" {
		baseBranch = mainBranch
	}
	if baseBranch != mainBranch {
		return SafeMergeResult{
			Merged:  false,
			Message: fmt.Sprintf("main repo branch mismatch (%s != %s)", mainBranch, baseBranch),
		}, fmt.Errorf("main repo is checked out on %q, expected target base branch %q; switch main repo to %q before merging", mainBranch, baseBranch, baseBranch)
	}
	if mainBranch == cleanBranch {
		return SafeMergeResult{}, fmt.Errorf("cannot merge branch %q into itself", cleanBranch)
	}

	// Step 3: handle uncommitted worktree changes — commit only when verified by a tree-content
	// fingerprint ("tree:<sha>"), otherwise fail closed.
	wtStatusRes, err := runGit(ctx, wtTarget, "status", "--porcelain=v1", "-uall")
	if err != nil {
		return SafeMergeResult{}, formatGitError("worktree status", wtStatusRes, err)
	}
	if strings.TrimSpace(wtStatusRes.stdout) != "" {
		if !isTreeFP {
			return SafeMergeResult{
				Merged:  false,
				Message: "worktree has uncommitted changes",
			}, fmt.Errorf("worktree %s has uncommitted changes; commit or discard before merging", worktreePath)
		}
		if addRes, aerr := runGit(ctx, wtTarget, "add", "-A"); aerr != nil {
			return SafeMergeResult{}, formatGitError("add -A", addRes, aerr)
		}
		stagedTreeRes, terr := runGit(ctx, wtTarget, "write-tree")
		if terr != nil {
			return SafeMergeResult{}, formatGitError("write-tree", stagedTreeRes, terr)
		}
		stagedFP := treeFingerprintPrefix + strings.TrimSpace(stagedTreeRes.stdout)
		if !strings.EqualFold(stagedFP, expectedFP) {
			return SafeMergeResult{
				Merged:  false,
				Message: "worktree fingerprint mismatch",
			}, fmt.Errorf("worktree fingerprint mismatch while staging reviewed changes: expected %s, got %s", expectedFP, stagedFP)
		}
		needsCommit := true
		if _, herr := runGit(ctx, wtTarget, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); herr == nil {
			if _, derr := runGit(ctx, wtTarget, "diff", "--cached", "--quiet"); derr == nil {
				needsCommit = false
			}
		}
		if needsCommit {
			commitArgs := buildReviewedCommitArgs(ctx, wtTarget, reviewedChangesCommitMessage)
			if commitRes, cerr := runGit(ctx, wtTarget, commitArgs...); cerr != nil {
				return SafeMergeResult{}, formatGitError("commit reviewed changes", commitRes, cerr)
			}
		}
	}

	// Step 4 (Stage A): isolate any merge conflicts inside worktreePath against baseBranch.
	stageARes, stageAErr := runGit(ctx, wtTarget, "merge", "--no-edit", baseBranch)
	if stageAErr != nil {
		conflicts := listUnmergedConflictFiles(ctx, wtTarget)
		if len(conflicts) > 0 {
			_, _ = runGit(ctx, wtTarget, "merge", "--abort")
			return SafeMergeResult{
				Merged:        false,
				ConflictFiles: conflicts,
				Message:       fmt.Sprintf("merge conflicts in %d file(s): %s", len(conflicts), strings.Join(conflicts, ", ")),
			}, nil
		}
		return SafeMergeResult{}, formatGitError("stage A merge", stageARes, stageAErr)
	}

	// Step 5 (Stage B): verify main repo is clean, then merge branch (--ff-only with --no-ff fallback).
	repoStatusRes, err := runGit(ctx, repoTarget, "status", "--porcelain=v1", "-uall")
	if err != nil {
		return SafeMergeResult{}, formatGitError("repo status", repoStatusRes, err)
	}
	if strings.TrimSpace(repoStatusRes.stdout) != "" {
		return SafeMergeResult{
			Merged:  false,
			Message: "main repository has uncommitted changes",
		}, fmt.Errorf("main repository %s has uncommitted changes; commit or stash before merging", repoRoot)
	}

	ffRes, ffErr := runGit(ctx, repoTarget, "merge", "--ff-only", cleanBranch)
	if ffErr == nil {
		mergedSHA, serr := resolveHeadSHA(ctx, repoTarget)
		if serr != nil {
			return SafeMergeResult{}, serr
		}
		return SafeMergeResult{
			Merged:      true,
			FastForward: true,
			MergedSHA:   mergedSHA,
			Message:     firstNonEmptyGit(firstNonEmptyLine(ffRes.stdout), "fast-forward merged"),
		}, nil
	}

	nfRes, nfErr := runGit(ctx, repoTarget, "merge", "--no-ff", "--no-edit", cleanBranch)
	if nfErr != nil {
		conflicts := listUnmergedConflictFiles(ctx, repoTarget)
		if len(conflicts) > 0 {
			_, _ = runGit(ctx, repoTarget, "merge", "--abort")
			return SafeMergeResult{
				Merged:        false,
				ConflictFiles: conflicts,
				Message:       fmt.Sprintf("merge conflicts in %d file(s): %s", len(conflicts), strings.Join(conflicts, ", ")),
			}, nil
		}
		return SafeMergeResult{}, formatGitError("stage B merge", nfRes, nfErr)
	}

	mergedSHA, serr := resolveHeadSHA(ctx, repoTarget)
	if serr != nil {
		return SafeMergeResult{}, serr
	}
	return SafeMergeResult{
		Merged:      true,
		FastForward: false,
		MergedSHA:   mergedSHA,
		Message:     firstNonEmptyGit(firstNonEmptyLine(nfRes.stdout), "merged"),
	}, nil
}

func buildReviewedCommitArgs(ctx context.Context, target gitTarget, msg string) []string {
	args := []string{"-c", "commit.gpgsign=false"}
	if nameRes, nerr := runGit(ctx, target, "config", "--get", "user.name"); nerr != nil || strings.TrimSpace(nameRes.stdout) == "" {
		args = append(args, "-c", "user.name=AgentDeck")
	}
	if emailRes, eerr := runGit(ctx, target, "config", "--get", "user.email"); eerr != nil || strings.TrimSpace(emailRes.stdout) == "" {
		args = append(args, "-c", "user.email=agent_deck@local")
	}
	return append(args, "commit", "-m", msg)
}

func listUnmergedConflictFiles(ctx context.Context, target gitTarget) []string {
	res, err := runGit(ctx, target, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(res.stdout, "\r\n", "\n"), "\n") {
		if p := strings.TrimSpace(line); p != "" {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func resolveHeadSHA(ctx context.Context, target gitTarget) (string, error) {
	res, err := runGit(ctx, target, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", formatGitError("rev-parse HEAD", res, err)
	}
	return strings.TrimSpace(res.stdout), nil
}
