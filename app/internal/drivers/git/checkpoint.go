package gitops

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const checkpointRefPrefix = "refs/agent_deck/checkpoints/"

// CheckpointInfo describes an isolated hidden-ref snapshot of a repository's working tree.
type CheckpointInfo struct {
	Ref       string    `json:"ref"`
	TreeSHA   string    `json:"treeSha"`
	CommitSHA string    `json:"commitSha"`
	HeadSHA   string    `json:"headSha"`
	CreatedAt time.Time `json:"createdAt"`
}

const wslCreateCheckpointScript = `set -e
tmpdir=$(mktemp -d "${TMPDIR:-/tmp}/agent_deck_ckpt.XXXXXX")
trap 'rm -rf "$tmpdir"' EXIT
tmpidx="$tmpdir/index"
ref="$1"
head_sha=""
if head_sha=$(git rev-parse --verify --quiet HEAD^{commit} 2>/dev/null); then
  GIT_INDEX_FILE="$tmpidx" git -c core.splitIndex=false -c core.fsmonitor=false read-tree HEAD >/dev/null
else
  head_sha=""
fi
GIT_INDEX_FILE="$tmpidx" git -c core.splitIndex=false -c core.fsmonitor=false add -A >/dev/null
tree_sha=$(GIT_INDEX_FILE="$tmpidx" git -c core.splitIndex=false -c core.fsmonitor=false write-tree)
if [ -n "$head_sha" ]; then
  commit_sha=$(GIT_AUTHOR_NAME=AgentDeck GIT_AUTHOR_EMAIL=agent_deck@local GIT_COMMITTER_NAME=AgentDeck GIT_COMMITTER_EMAIL=agent_deck@local git -c commit.gpgsign=false commit-tree "$tree_sha" -p "$head_sha" -m "agent_deck checkpoint")
else
  commit_sha=$(GIT_AUTHOR_NAME=AgentDeck GIT_AUTHOR_EMAIL=agent_deck@local GIT_COMMITTER_NAME=AgentDeck GIT_COMMITTER_EMAIL=agent_deck@local git -c commit.gpgsign=false commit-tree "$tree_sha" -m "agent_deck checkpoint")
fi
git update-ref "$ref" "$commit_sha" >/dev/null
printf '%s\t%s\t%s\n' "$tree_sha" "$commit_sha" "$head_sha"
`

// CreateTurnCheckpoint snapshots the complete working tree (tracked + untracked, honoring .gitignore)
// into a hidden ref refs/agent_deck/checkpoints/<safeTaskID>/r<round> using an isolated temporary
// GIT_INDEX_FILE so the main .git/index, working tree, HEAD, and git stash remain untouched.
func CreateTurnCheckpoint(ctx context.Context, dir, taskID string, round int) (CheckpointInfo, error) {
	return CreateTurnCheckpointWithSeq(ctx, dir, taskID, round, 0)
}

// CreateTurnCheckpointWithSeq snapshots the complete working tree into a hidden checkpoint ref.
// When seq > 0, the ref is monotonic per turn: refs/agent_deck/checkpoints/<safeTaskID>/r<round>_t<seq>.
// When seq <= 0, the ref uses the round-level form: refs/agent_deck/checkpoints/<safeTaskID>/r<round>.
func CreateTurnCheckpointWithSeq(ctx context.Context, dir, taskID string, round, seq int) (CheckpointInfo, error) {
	if round < 0 {
		return CheckpointInfo{}, fmt.Errorf("checkpoint round must be >= 0, got %d", round)
	}
	ctx, cancel := withMinimumTimeout(ctx, LongCommandTimeout)
	defer cancel()

	target, _, err := resolveVerifiedRepoTarget(ctx, dir)
	if err != nil {
		return CheckpointInfo{}, err
	}

	safeTask := sanitizeCheckpointTaskID(taskID)
	var ref string
	if seq > 0 {
		ref = fmt.Sprintf("%s%s/r%d_t%d", checkpointRefPrefix, safeTask, round, seq)
	} else {
		ref = fmt.Sprintf("%s%s/r%d", checkpointRefPrefix, safeTask, round)
	}

	if target.isWSL && canRunWSLBatch() {
		return createTurnCheckpointWSL(ctx, target, ref)
	}
	return createTurnCheckpointLocal(ctx, target, ref)
}

func createTurnCheckpointWSL(ctx context.Context, target gitTarget, ref string) (CheckpointInfo, error) {
	res, err := runWSLScript(ctx, target.distro, target.unixDir, wslCreateCheckpointScript, ref)
	if err != nil {
		return CheckpointInfo{}, formatGitError("checkpoint", res, err)
	}
	line := strings.TrimRight(strings.ReplaceAll(res.stdout, "\r\n", "\n"), "\n")
	parts := strings.Split(line, "\t")
	if len(parts) < 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return CheckpointInfo{}, fmt.Errorf("git checkpoint: unexpected script output %q", line)
	}
	headSHA := ""
	if len(parts) >= 3 {
		headSHA = strings.TrimSpace(parts[2])
	}
	return CheckpointInfo{
		Ref:       ref,
		TreeSHA:   strings.TrimSpace(parts[0]),
		CommitSHA: strings.TrimSpace(parts[1]),
		HeadSHA:   headSHA,
		CreatedAt: time.Now(),
	}, nil
}

func createTurnCheckpointLocal(ctx context.Context, target gitTarget, ref string) (CheckpointInfo, error) {
	tmpDir, err := os.MkdirTemp("", "agent_deck_ckpt_")
	if err != nil {
		return CheckpointInfo{}, fmt.Errorf("create temp index dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	// Point GIT_INDEX_FILE to a non-existent path inside our private temp dir so git
	// initializes a clean index rather than rejecting a 0-byte placeholder file.
	tmpIdx := filepath.Join(tmpDir, "index")
	idxEnv := []string{"GIT_INDEX_FILE=" + tmpIdx}

	headSHA := ""
	if headRes, herr := runGit(ctx, target, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); herr == nil {
		headSHA = strings.TrimSpace(headRes.stdout)
	}

	if headSHA != "" {
		if rtRes, rerr := runGitWithEnv(ctx, target, idxEnv, "-c", "core.splitIndex=false", "-c", "core.fsmonitor=false", "read-tree", "HEAD"); rerr != nil {
			return CheckpointInfo{}, formatGitError("read-tree HEAD", rtRes, rerr)
		}
	}

	if addRes, aerr := runGitWithEnv(ctx, target, idxEnv, "-c", "core.splitIndex=false", "-c", "core.fsmonitor=false", "add", "-A"); aerr != nil {
		return CheckpointInfo{}, formatGitError("add -A", addRes, aerr)
	}

	treeRes, err := runGitWithEnv(ctx, target, idxEnv, "-c", "core.splitIndex=false", "-c", "core.fsmonitor=false", "write-tree")
	if err != nil {
		return CheckpointInfo{}, formatGitError("write-tree", treeRes, err)
	}
	treeSHA := strings.TrimSpace(treeRes.stdout)
	if treeSHA == "" {
		return CheckpointInfo{}, fmt.Errorf("git write-tree returned empty tree sha")
	}

	commitEnv := []string{
		"GIT_AUTHOR_NAME=AgentDeck",
		"GIT_AUTHOR_EMAIL=agent_deck@local",
		"GIT_COMMITTER_NAME=AgentDeck",
		"GIT_COMMITTER_EMAIL=agent_deck@local",
	}
	commitArgs := []string{"-c", "commit.gpgsign=false", "commit-tree", treeSHA}
	if headSHA != "" {
		commitArgs = append(commitArgs, "-p", headSHA)
	}
	commitArgs = append(commitArgs, "-m", "agent_deck checkpoint")

	commitRes, err := runGitWithEnv(ctx, target, commitEnv, commitArgs...)
	if err != nil {
		return CheckpointInfo{}, formatGitError("commit-tree", commitRes, err)
	}
	commitSHA := strings.TrimSpace(commitRes.stdout)
	if commitSHA == "" {
		return CheckpointInfo{}, fmt.Errorf("git commit-tree returned empty commit sha")
	}

	if updRes, uerr := runGit(ctx, target, "update-ref", ref, commitSHA); uerr != nil {
		return CheckpointInfo{}, formatGitError("update-ref", updRes, uerr)
	}

	return CheckpointInfo{
		Ref:       ref,
		TreeSHA:   treeSHA,
		CommitSHA: commitSHA,
		HeadSHA:   headSHA,
		CreatedAt: time.Now(),
	}, nil
}

// DiffCheckpoints computes per-file stats and UTF-8 safely truncated unified diff between two checkpoint refs.
func DiffCheckpoints(ctx context.Context, dir, fromRef, toRef string, maxPatchBytes int) (BaseDiffSummary, error) {
	cleanFrom, err := validateGitRefArg(fromRef)
	if err != nil {
		return BaseDiffSummary{}, fmt.Errorf("invalid fromRef: %w", err)
	}
	cleanTo, err := validateGitRefArg(toRef)
	if err != nil {
		return BaseDiffSummary{}, fmt.Errorf("invalid toRef: %w", err)
	}
	if maxPatchBytes <= 0 {
		maxPatchBytes = defaultMaxPatchBytes
	}

	target, _, err := resolveVerifiedRepoTarget(ctx, dir)
	if err != nil {
		return BaseDiffSummary{}, err
	}

	fromRes, err := runGit(ctx, target, "rev-parse", "--verify", cleanFrom)
	if err != nil {
		return BaseDiffSummary{}, formatGitError("rev-parse "+cleanFrom, fromRes, err)
	}
	fromSHA := strings.TrimSpace(fromRes.stdout)

	toRes, err := runGit(ctx, target, "rev-parse", "--verify", cleanTo)
	if err != nil {
		return BaseDiffSummary{}, formatGitError("rev-parse "+cleanTo, toRes, err)
	}
	toSHA := strings.TrimSpace(toRes.stdout)

	numstatRes, err := runGit(ctx, target, "diff", "--numstat", "-M", fromSHA, toSHA)
	if err != nil {
		return BaseDiffSummary{}, formatGitError("diff --numstat", numstatRes, err)
	}

	nameStatusRes, err := runGit(ctx, target, "diff", "--name-status", "-M", fromSHA, toSHA)
	if err != nil {
		return BaseDiffSummary{}, formatGitError("diff --name-status", nameStatusRes, err)
	}

	patchRes, err := runGit(ctx, target, "diff", "-M", fromSHA, toSHA)
	if err != nil {
		return BaseDiffSummary{}, formatGitError("diff", patchRes, err)
	}

	patchText, truncated := truncateUTF8Bytes(patchRes.stdout, maxPatchBytes)
	return BaseDiffSummary{
		BaseRef:   cleanFrom,
		BaseSHA:   fromSHA,
		HeadSHA:   toSHA,
		Files:     parseDiffFiles(nameStatusRes.stdout, numstatRes.stdout),
		Patch:     patchText,
		Truncated: truncated,
	}, nil
}

const wslCheckLinkedWorktreeScript = `if [ -d .git ]; then exit 22; fi
if [ ! -f .git ] || [ -L .git ]; then exit 21; fi
grep -q '^gitdir:' .git || exit 23
`

func ensureLinkedWorktreeMarker(ctx context.Context, target gitTarget) error {
	if target.isWSL && canRunWSLBatch() {
		if target.unixDir == "" {
			return fmt.Errorf("worktree directory cannot be empty")
		}
		res, err := runWSLScript(ctx, target.distro, target.unixDir, wslCheckLinkedWorktreeScript)
		if err != nil {
			switch res.exitCode {
			case 22:
				return fmt.Errorf("main repository %s cannot be rolled back (.git is a directory, not a linked worktree)", target.unixDir)
			case 21:
				return fmt.Errorf("directory %s is not a linked worktree (.git regular file missing)", target.unixDir)
			case 23:
				return fmt.Errorf("directory %s .git file does not start with gitdir: (not a linked worktree)", target.unixDir)
			default:
				return formatGitError("check linked worktree .git", res, err)
			}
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

	dotGit := filepath.Join(dir, ".git")
	info, err := os.Lstat(dotGit)
	if err != nil {
		return fmt.Errorf("directory %s is not a linked worktree: %w", dir, err)
	}
	if info.IsDir() {
		return fmt.Errorf("main repository %s cannot be rolled back (.git is a directory, not a linked worktree)", dir)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("directory %s is not a linked worktree (.git is not a regular file)", dir)
	}
	raw, err := readFileCapped(dotGit, 4096)
	if err != nil {
		return fmt.Errorf("read linked worktree .git file at %s: %w", dir, err)
	}
	text := string(raw)
	if !strings.HasPrefix(text, "gitdir:") || strings.TrimSpace(strings.TrimPrefix(firstNonEmptyLine(text), "gitdir:")) == "" {
		return fmt.Errorf("directory %s .git file does not start with gitdir: (not a linked worktree)", dir)
	}
	return nil
}

// RollbackToCheckpoint restores an isolated linked worktree to a previously captured checkpoint ref.
// Refuses immediately if isIsolatedWorktree is false, if ref is outside refs/agent_deck/checkpoints/,
// or if dir is not a linked worktree (<dir>/.git must be a regular file starting with "gitdir:",
// never a main repository .git directory).
func RollbackToCheckpoint(ctx context.Context, dir, ref string, isIsolatedWorktree bool) error {
	if !isIsolatedWorktree {
		return fmt.Errorf("checkpoint rollback refused: filesystem restore is only allowed on an isolated worktree")
	}
	cleanRef, err := validateGitRefArg(ref)
	if err != nil {
		return fmt.Errorf("checkpoint rollback refused: %w", err)
	}
	if !strings.HasPrefix(cleanRef, checkpointRefPrefix) || len(cleanRef) <= len(checkpointRefPrefix) || strings.Contains(cleanRef, "..") {
		return fmt.Errorf("checkpoint rollback refused: ref %q must be under %s", ref, checkpointRefPrefix)
	}

	ctx, cancel := withMinimumTimeout(ctx, LongCommandTimeout)
	defer cancel()

	target := resolveGitTarget(dir)
	if err := ensureLinkedWorktreeMarker(ctx, target); err != nil {
		return fmt.Errorf("checkpoint rollback refused: %w", err)
	}

	treeRes, err := runGit(ctx, target, "rev-parse", "--verify", cleanRef+"^{tree}")
	if err != nil {
		return formatGitError("rev-parse checkpoint tree", treeRes, err)
	}
	treeSHA := strings.TrimSpace(treeRes.stdout)
	if treeSHA == "" {
		return fmt.Errorf("checkpoint rollback refused: ref %q resolved to empty tree", cleanRef)
	}

	if rtRes, rerr := runGit(ctx, target, "read-tree", "--reset", "-u", treeSHA); rerr != nil {
		return formatGitError("read-tree --reset -u", rtRes, rerr)
	}
	if clRes, cerr := runGit(ctx, target, "clean", "-fd"); cerr != nil {
		return formatGitError("clean -fd", clRes, cerr)
	}
	return nil
}

func sanitizeCheckpointTaskID(taskID string) string {
	raw := strings.TrimSpace(taskID)
	if raw == "" {
		return "task"
	}
	var b strings.Builder
	b.Grow(len(raw))
	prevDot := false
	for _, r := range raw {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-':
			b.WriteRune(r)
			prevDot = false
		case r == '.':
			if !prevDot {
				b.WriteByte('.')
				prevDot = true
			}
		default:
			b.WriteByte('_')
			prevDot = false
		}
	}
	out := collapseUnderscores(b.String())
	out = strings.Trim(out, "._-")
	for strings.HasSuffix(strings.ToLower(out), ".lock") {
		out = strings.Trim(out[:len(out)-len(".lock")], "._-")
	}
	if len(out) > 96 {
		out = strings.Trim(out[:96], "._-")
	}
	if out == "" {
		return "task"
	}
	return out
}

func mergeEnv(base, overrides []string, foldCase bool) []string {
	if len(overrides) == 0 {
		return base
	}
	overrideKeys := make(map[string]struct{}, len(overrides))
	for _, kv := range overrides {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		if foldCase {
			k = strings.ToUpper(k)
		}
		overrideKeys[k] = struct{}{}
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok {
			chk := k
			if foldCase {
				chk = strings.ToUpper(k)
			}
			if _, drop := overrideKeys[chk]; drop {
				continue
			}
		}
		out = append(out, kv)
	}
	out = append(out, overrides...)
	return out
}
