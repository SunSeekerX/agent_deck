package gitops

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	worktreeLinksManifestName = "agent_deck_wt_links.json"
	pauseWIPCommitMessage     = "chore(agent_deck): pause worktree wip"
	pausedIgnoredDirName      = "agent_deck_paused_ignored"
	pausedIgnoredManifestName = "manifest.json"
	maxPausedIgnoredFileBytes = 50 << 20 // 50 MiB per gitignored file
	wslPausedIgnoredChunkSz   = 32
)

type pausedIgnoredManifest struct {
	Version int                      `json:"version"`
	Branch  string                   `json:"branch"`
	Files   []pausedIgnoredFileEntry `json:"files"`
}

type pausedIgnoredFileEntry struct {
	RelPath string `json:"relPath"`
	Stored  string `json:"stored"`
	Mode    uint32 `json:"mode,omitempty"`
	Size    int64  `json:"size"`
}

var defaultMaterializeDepDirs = []string{"node_modules", "website/node_modules", ".venv"}

// MaterializeResult reports which dependency directories were linked into a worktree and which were skipped.
type MaterializeResult struct {
	Linked  []string `json:"linked"`
	Skipped []string `json:"skipped"`
}

// PausedWorktreeInfo summarizes a worktree paused back to its local branch for main-repo checkout.
type PausedWorktreeInfo struct {
	Branch       string `json:"branch"`
	WIPCommitSHA string `json:"wipCommitSha,omitempty"`
	WasDirty     bool   `json:"wasDirty"`
	RemovedPath  string `json:"removedPath"`
}

type worktreeLinkManifest struct {
	Version int                 `json:"version"`
	Links   []worktreeLinkEntry `json:"links"`
}

type worktreeLinkEntry struct {
	RelDir     string `json:"relDir"`
	TargetPath string `json:"targetPath"`
	LinkPath   string `json:"linkPath"`
	Kind       string `json:"kind"` // "junction" | "symlink"
}

const wslMaterializeDepsScript = `set -e
repo_root="$1"
wt_root="$2"
shift 2
[ -e "$wt_root/.git" ] || exit 21
gitdir=$(git -C "$wt_root" rev-parse --git-dir)
case "$gitdir" in
  /*) ;;
  *) gitdir="$wt_root/$gitdir" ;;
esac
printf 'GITDIR\t%s\n' "$gitdir"
for rel in "$@"; do
  src="$repo_root/$rel"
  dst="$wt_root/$rel"
  if [ ! -d "$src" ]; then
    printf 'SKIP\t%s\n' "$rel"
    continue
  fi
  if [ -e "$dst" ] || [ -L "$dst" ]; then
    printf 'SKIP\t%s\n' "$rel"
    continue
  fi
  parent=$(dirname -- "$dst")
  mkdir -p -- "$parent"
  ln -s -- "$src" "$dst"
  if [ ! -L "$dst" ]; then
    printf 'symlink verification failed: %s\n' "$dst" >&2
    exit 22
  fi
  printf 'LINK\t%s\t%s\t%s\n' "$rel" "$src" "$dst"
done
`

const wslProbeWorktreeGitDirScript = `set -e
wt_root="$1"
[ -e "$wt_root" ] || exit 20
[ -e "$wt_root/.git" ] || exit 21
gitdir=$(git -C "$wt_root" rev-parse --git-dir)
case "$gitdir" in
  /*) ;;
  *) gitdir="$wt_root/$gitdir" ;;
esac
printf '%s\n' "$gitdir"
`

const wslReadManifestScript = `if [ -f "$1" ]; then
  cat -- "$1"
fi`

const wslWriteManifestScript = `set -e
dst="$1"
b64="$2"
tmp="${dst}.tmp.$$"
printf '%s' "$b64" | base64 -d > "$tmp"
mv -f -- "$tmp" "$dst"
`

const wslUnlinkDepsScript = `set -e
wt_root="$1"
manifest="$2"
shift 2
for rel in "$@"; do
  dst="$wt_root/$rel"
  if [ -L "$dst" ]; then
    rm -f -- "$dst"
  fi
done
rm -f -- "$manifest"
`

const wslPathExistsScript = `if [ -e "$1" ] || [ -L "$1" ]; then
  printf '1\n'
else
  printf '0\n'
fi`

const wslRenameTrashScript = `set -e
src="$1"
dst="$2"
[ -e "$src" ] || exit 0
mv -- "$src" "$dst"
`

const wslRemoveDirScript = `rm -rf -- "$1"`

const wslMkdirPausedStagingScript = `set -e
parent="$1"
safe="$2"
mkdir -p -- "$parent"
staging=$(mktemp -d "$parent/.${safe}.tmp.XXXXXX")
mkdir -p -- "$staging/blobs"
printf '%s\n' "$staging"
`

const wslStagePausedIgnoredChunkScript = `set -e
wt_root="$1"
staging="$2"
max_bytes="$3"
start_idx="$4"
shift 4
idx="$start_idx"
for rel in "$@"; do
  src="$wt_root/$rel"
  if [ -L "$src" ]; then
    continue
  fi
  if [ ! -f "$src" ]; then
    continue
  fi
  sz=$(wc -c < "$src" | tr -d '[:space:]')
  if [ "$sz" -gt "$max_bytes" ]; then
    printf 'file exceeds backup limit: %s (%s bytes)\n' "$rel" "$sz" >&2
    exit 25
  fi
  blob=$(printf '%06d' "$idx")
  cp -p -- "$src" "$staging/blobs/$blob"
  printf 'OK\t%s\t%s\t%s\n' "$blob" "$sz" "$rel"
  idx=$((idx + 1))
done
`

const wslSwapPausedBackupDirScript = `set -e
staging="$1"
final="$2"
old="${final}.old.$$"
if [ -e "$final" ]; then
  mv -- "$final" "$old"
fi
if ! mv -- "$staging" "$final"; then
  if [ -e "$old" ]; then
    mv -- "$old" "$final" || true
  fi
  exit 26
fi
if [ -e "$old" ]; then
  rm -rf -- "$old"
fi
`

const wslRestorePausedIgnoredChunkScript = `set -e
backup_dir="$1"
wt_root="$2"
shift 2
while [ "$#" -ge 2 ]; do
  stored="$1"
  rel="$2"
  shift 2
  src="$backup_dir/$stored"
  dst="$wt_root/$rel"
  if [ -e "$dst" ] || [ -L "$dst" ]; then
    continue
  fi
  if [ -L "$src" ] || [ ! -f "$src" ]; then
    printf 'missing backup blob: %s\n' "$stored" >&2
    exit 27
  fi
  parent=$(dirname -- "$dst")
  mkdir -p -- "$parent"
  cp -p -- "$src" "$dst"
done
`

// MaterializeWorktreeDeps links shared dependency directories (defaulting to node_modules,
// website/node_modules, .venv) from repoRoot into worktreePath using NTFS directory junctions on
// Windows native repos or symlinks on WSL/Unix, recording a manifest inside the worktree's own gitdir
// (<gitdir>/agent_deck_wt_links.json) so zero untracked manifest files pollute the working tree.
func MaterializeWorktreeDeps(ctx context.Context, repoRoot, worktreePath string, relDirs []string) (MaterializeResult, error) {
	ctx, cancel := withMinimumTimeout(ctx, LongCommandTimeout)
	defer cancel()

	if strings.TrimSpace(repoRoot) == "" {
		return MaterializeResult{}, fmt.Errorf("repoRoot cannot be empty")
	}
	if strings.TrimSpace(worktreePath) == "" {
		return MaterializeResult{}, fmt.Errorf("worktreePath cannot be empty")
	}

	dirs := relDirs
	if len(dirs) == 0 {
		dirs = defaultMaterializeDepDirs
	}
	cleanDirs := make([]string, 0, len(dirs))
	seen := make(map[string]struct{}, len(dirs))
	for _, raw := range dirs {
		rel, err := validateDepRelDir(raw)
		if err != nil {
			return MaterializeResult{}, err
		}
		if _, dup := seen[rel]; dup {
			continue
		}
		seen[rel] = struct{}{}
		cleanDirs = append(cleanDirs, rel)
	}

	repoTarget, canonicalRepoRoot, err := resolveVerifiedRepoTarget(ctx, repoRoot)
	if err != nil {
		return MaterializeResult{}, err
	}
	wtTarget := resolveGitTarget(worktreePath)
	if err := ensureDirectGitMarker(ctx, wtTarget); err != nil {
		return MaterializeResult{}, err
	}
	if repoTarget.isWSL != wtTarget.isWSL {
		return MaterializeResult{}, fmt.Errorf("cannot materialize dependencies across Windows and WSL boundaries")
	}
	if repoTarget.isWSL && repoTarget.distro != "" && wtTarget.distro != "" && !strings.EqualFold(repoTarget.distro, wtTarget.distro) {
		return MaterializeResult{}, fmt.Errorf("cannot materialize dependencies across different WSL distros (%s vs %s)", repoTarget.distro, wtTarget.distro)
	}
	if sameWorktreePath(canonicalRepoRoot, worktreePath) || (repoTarget.isWSL && repoTarget.unixDir != "" && repoTarget.unixDir == wtTarget.unixDir) {
		return MaterializeResult{}, fmt.Errorf("repoRoot and worktreePath cannot be the same directory")
	}

	if wtTarget.isWSL && canRunWSLBatch() {
		return materializeWorktreeDepsWSL(ctx, repoTarget, wtTarget, cleanDirs)
	}
	return materializeWorktreeDepsLocal(ctx, canonicalRepoRoot, wtTarget, cleanDirs)
}

func materializeWorktreeDepsWSL(ctx context.Context, repoTarget, wtTarget gitTarget, cleanDirs []string) (MaterializeResult, error) {
	args := make([]string, 0, len(cleanDirs)+2)
	args = append(args, repoTarget.unixDir, wtTarget.unixDir)
	args = append(args, cleanDirs...)

	res, err := runWSLScript(ctx, wtTarget.distro, wtTarget.unixDir, wslMaterializeDepsScript, args...)
	if err != nil {
		if res.exitCode == 21 {
			return MaterializeResult{}, fmt.Errorf("worktree missing .git marker at %s", wtTarget.unixDir)
		}
		return MaterializeResult{}, formatGitError("materialize deps", res, err)
	}

	var (
		gitDirUnix string
		out        MaterializeResult
		newEntries []worktreeLinkEntry
	)
	normalized := strings.ReplaceAll(res.stdout, "\r\n", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		switch parts[0] {
		case "GITDIR":
			if len(parts) >= 2 {
				gitDirUnix = strings.TrimSpace(parts[1])
			}
		case "SKIP":
			if len(parts) >= 2 && strings.TrimSpace(parts[1]) != "" {
				out.Skipped = append(out.Skipped, strings.TrimSpace(parts[1]))
			}
		case "LINK":
			if len(parts) >= 4 {
				rel := strings.TrimSpace(parts[1])
				out.Linked = append(out.Linked, rel)
				newEntries = append(newEntries, worktreeLinkEntry{
					RelDir:     rel,
					TargetPath: strings.TrimSpace(parts[2]),
					LinkPath:   strings.TrimSpace(parts[3]),
					Kind:       "symlink",
				})
			}
		}
	}
	if len(newEntries) == 0 {
		return out, nil
	}
	if gitDirUnix == "" {
		return out, fmt.Errorf("failed to resolve worktree gitdir for %s", wtTarget.unixDir)
	}

	manifestPath := path.Join(gitDirUnix, worktreeLinksManifestName)
	existing, err := readManifestWSL(ctx, wtTarget.distro, manifestPath)
	if err != nil {
		return out, err
	}
	merged := mergeLinkManifests(existing, newEntries)
	if err := writeManifestWSL(ctx, wtTarget.distro, manifestPath, merged); err != nil {
		return out, err
	}
	return out, nil
}

func materializeWorktreeDepsLocal(ctx context.Context, repoRoot string, wtTarget gitTarget, cleanDirs []string) (MaterializeResult, error) {
	wtDir := wtTarget.hostDir
	if wtTarget.isWSL && wtTarget.unixDir != "" {
		wtDir = wtTarget.unixDir
	}
	gitDirHost, err := resolveWorktreeGitDir(ctx, wtTarget)
	if err != nil {
		return MaterializeResult{}, err
	}

	var (
		out        MaterializeResult
		newEntries []worktreeLinkEntry
	)
	for _, rel := range cleanDirs {
		srcPath := joinRepoChildPath(repoRoot, rel)
		srcInfo, serr := os.Stat(srcPath)
		if serr != nil || !srcInfo.IsDir() {
			out.Skipped = append(out.Skipped, rel)
			continue
		}

		dstPath := joinRepoChildPath(wtDir, rel)
		if _, lerr := os.Lstat(dstPath); lerr == nil {
			out.Skipped = append(out.Skipped, rel)
			continue
		} else if !os.IsNotExist(lerr) {
			return out, fmt.Errorf("stat worktree dependency target %s: %w", dstPath, lerr)
		}

		parentDir := filepath.Dir(dstPath)
		if err := os.MkdirAll(parentDir, 0o755); err != nil {
			return out, fmt.Errorf("create parent directory for %s: %w", dstPath, err)
		}

		kind, lerr := createWorktreeDepLink(ctx, srcPath, dstPath)
		if lerr != nil {
			return out, lerr
		}
		out.Linked = append(out.Linked, rel)
		newEntries = append(newEntries, worktreeLinkEntry{
			RelDir:     rel,
			TargetPath: srcPath,
			LinkPath:   dstPath,
			Kind:       kind,
		})
	}

	if len(newEntries) == 0 {
		return out, nil
	}

	manifestPath := filepath.Join(gitDirHost, worktreeLinksManifestName)
	existing, err := readManifestLocal(manifestPath)
	if err != nil {
		return out, err
	}
	merged := mergeLinkManifests(existing, newEntries)
	if err := writeManifestLocal(manifestPath, merged); err != nil {
		return out, err
	}
	return out, nil
}

// UnlinkMaterializedDeps reads <gitdir>/agent_deck_wt_links.json for worktreePath, strictly verifies
// every recorded link is a symlink or Windows reparse point (NEVER a regular directory), removes ONLY
// the link itself via os.Remove (NEVER os.RemoveAll), and deletes the manifest file.
func UnlinkMaterializedDeps(ctx context.Context, worktreePath string) error {
	ctx, cancel := withMinimumTimeout(ctx, DefaultCommandTimeout)
	defer cancel()

	if strings.TrimSpace(worktreePath) == "" {
		return fmt.Errorf("worktreePath cannot be empty")
	}
	wtTarget := resolveGitTarget(worktreePath)
	if wtTarget.isWSL && canRunWSLBatch() {
		return unlinkMaterializedDepsWSL(ctx, wtTarget)
	}
	return unlinkMaterializedDepsLocal(ctx, wtTarget)
}

func unlinkMaterializedDepsWSL(ctx context.Context, wtTarget gitTarget) error {
	probeRes, err := runWSLScript(ctx, wtTarget.distro, "/", wslProbeWorktreeGitDirScript, wtTarget.unixDir)
	if err != nil {
		if probeRes.exitCode == 20 {
			return nil
		}
		if probeRes.exitCode == 21 {
			return fmt.Errorf("worktree missing .git marker at %s", wtTarget.unixDir)
		}
		return formatGitError("probe worktree gitdir", probeRes, err)
	}
	gitDirUnix := strings.TrimSpace(probeRes.stdout)
	if gitDirUnix == "" {
		return fmt.Errorf("empty gitdir for worktree %s", wtTarget.unixDir)
	}

	manifestPath := path.Join(gitDirUnix, worktreeLinksManifestName)
	manifest, err := readManifestWSL(ctx, wtTarget.distro, manifestPath)
	if err != nil {
		return err
	}
	if manifest == nil {
		return nil
	}

	args := make([]string, 0, len(manifest.Links)+2)
	args = append(args, wtTarget.unixDir, manifestPath)
	for _, entry := range manifest.Links {
		rel, rerr := validateDepRelDir(entry.RelDir)
		if rerr != nil {
			continue
		}
		args = append(args, rel)
	}
	res, err := runWSLScript(ctx, wtTarget.distro, "/", wslUnlinkDepsScript, args...)
	if err != nil {
		return formatGitError("unlink deps", res, err)
	}
	return nil
}

func unlinkMaterializedDepsLocal(ctx context.Context, wtTarget gitTarget) error {
	wtDir := wtTarget.hostDir
	if wtTarget.isWSL && wtTarget.unixDir != "" {
		wtDir = wtTarget.unixDir
	}
	if _, err := os.Stat(wtDir); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat worktree %s: %w", wtDir, err)
	}
	if err := ensureDirectGitMarker(ctx, wtTarget); err != nil {
		return err
	}

	gitDirHost, err := resolveWorktreeGitDir(ctx, wtTarget)
	if err != nil {
		return err
	}
	manifestPath := filepath.Join(gitDirHost, worktreeLinksManifestName)
	manifest, err := readManifestLocal(manifestPath)
	if err != nil {
		return err
	}
	if manifest == nil {
		return nil
	}

	var (
		remaining []worktreeLinkEntry
		firstErr  error
	)
	for _, entry := range manifest.Links {
		rel, rerr := validateDepRelDir(entry.RelDir)
		if rerr != nil {
			continue
		}
		linkPath := joinRepoChildPath(wtDir, rel)
		if _, lerr := os.Lstat(linkPath); lerr != nil {
			if os.IsNotExist(lerr) {
				continue
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("stat materialized link %s: %w", linkPath, lerr)
			}
			remaining = append(remaining, entry)
			continue
		}
		// CRITICAL SAFETY: strictly confirm symlink or Windows reparse point; NEVER touch a regular directory.
		if !isSafeLinkToUnlink(linkPath) {
			continue
		}
		// Remove ONLY the link itself via os.Remove (NEVER os.RemoveAll).
		if rerr := os.Remove(linkPath); rerr != nil && !os.IsNotExist(rerr) {
			if firstErr == nil {
				firstErr = fmt.Errorf("unlink materialized dependency %s: %w", linkPath, rerr)
			}
			remaining = append(remaining, entry)
		}
	}

	if firstErr != nil {
		manifest.Links = remaining
		_ = writeManifestLocal(manifestPath, *manifest)
		return firstErr
	}
	if err := os.Remove(manifestPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove worktree links manifest %s: %w", manifestPath, err)
	}
	return nil
}

// PauseWorktreeToBranch snapshots any uncommitted work in worktreePath into a temporary WIP commit
// on branch, unlinks materialized dependency junctions/symlinks, and removes the worktree directory
// while preserving branch so the user can check it out directly in repoRoot.
func PauseWorktreeToBranch(ctx context.Context, repoRoot, worktreePath, branch string) (PausedWorktreeInfo, error) {
	ctx, cancel := withMinimumTimeout(ctx, LongCommandTimeout)
	defer cancel()

	if strings.TrimSpace(repoRoot) == "" {
		return PausedWorktreeInfo{}, fmt.Errorf("repoRoot cannot be empty")
	}
	if strings.TrimSpace(worktreePath) == "" {
		return PausedWorktreeInfo{}, fmt.Errorf("worktreePath cannot be empty")
	}

	// Fail closed if worktreePath lacks a direct .git marker so git never climbs into a parent repo.
	wtTarget := resolveGitTarget(worktreePath)
	if err := ensureDirectGitMarker(ctx, wtTarget); err != nil {
		return PausedWorktreeInfo{}, err
	}

	repoTarget, canonicalRepoRoot, err := resolveVerifiedRepoTarget(ctx, repoRoot)
	if err != nil {
		return PausedWorktreeInfo{}, err
	}
	if sameWorktreePath(canonicalRepoRoot, worktreePath) {
		return PausedWorktreeInfo{}, fmt.Errorf("cannot pause main repository worktree")
	}

	list, err := listWorktreesRaw(ctx, repoTarget)
	if err != nil {
		return PausedWorktreeInfo{}, err
	}
	matched := findMatchingWorktree(list, worktreePath)
	if matched == nil {
		return PausedWorktreeInfo{}, fmt.Errorf("worktree not found: %s", worktreePath)
	}
	if matched.IsMain {
		return PausedWorktreeInfo{}, fmt.Errorf("cannot pause main repository worktree")
	}

	wtBranch := strings.TrimSpace(matched.Branch)
	if wtBranch == "" || matched.Detached {
		if brRes, berr := runGit(ctx, wtTarget, "rev-parse", "--abbrev-ref", "HEAD"); berr == nil {
			if b := strings.TrimSpace(brRes.stdout); b != "" && b != "HEAD" {
				wtBranch = b
			}
		}
	}

	targetBranch := strings.TrimSpace(branch)
	if targetBranch != "" {
		cleanBranch, berr := validateBranchName(targetBranch)
		if berr != nil {
			return PausedWorktreeInfo{}, berr
		}
		if wtBranch == "" || wtBranch != cleanBranch {
			return PausedWorktreeInfo{}, fmt.Errorf("worktree %s is on branch %q, expected %q", worktreePath, wtBranch, cleanBranch)
		}
		targetBranch = cleanBranch
	} else {
		cleanBranch, berr := validateBranchName(wtBranch)
		if berr != nil {
			return PausedWorktreeInfo{}, fmt.Errorf("worktree %s is not checked out on a local branch", worktreePath)
		}
		targetBranch = cleanBranch
	}

	// Unlink materialized deps before backing up ignored files or staging/removing so external
	// junctions/symlinks are never backed up, committed, or traversed.
	if err := UnlinkMaterializedDeps(ctx, worktreePath); err != nil {
		return PausedWorktreeInfo{}, err
	}

	// Atomically back up regular gitignored local files (e.g. .env.local) before worktree removal;
	// fail closed if any backup fails so zero user data is ever lost.
	if err := backupPausedIgnoredFiles(ctx, repoTarget, wtTarget, targetBranch); err != nil {
		return PausedWorktreeInfo{}, err
	}

	statusRes, err := runGit(ctx, wtTarget, "status", "--porcelain=v1")
	if err != nil {
		return PausedWorktreeInfo{}, formatGitError("worktree status", statusRes, err)
	}

	var (
		wasDirty     bool
		wipCommitSHA string
	)
	if strings.TrimSpace(statusRes.stdout) != "" {
		wasDirty = true
		if addRes, aerr := runGit(ctx, wtTarget, "add", "-A"); aerr != nil {
			return PausedWorktreeInfo{}, formatGitError("add -A", addRes, aerr)
		}
		commitArgs := buildWIPCommitArgs(ctx, wtTarget, pauseWIPCommitMessage)
		if commitRes, cerr := runGit(ctx, wtTarget, commitArgs...); cerr != nil {
			return PausedWorktreeInfo{}, formatGitError("commit wip", commitRes, cerr)
		}
		sha, serr := resolveHeadSHA(ctx, wtTarget)
		if serr != nil {
			return PausedWorktreeInfo{}, serr
		}
		wipCommitSHA = sha
	}

	gitArg := matched.Path
	if repoTarget.isWSL && matched.WSLUnixPath != "" {
		gitArg = matched.WSLUnixPath
	}

	rmRes, rmErr := runGit(ctx, repoTarget, "worktree", "remove", "--force", gitArg)
	_, _ = runGit(ctx, repoTarget, "worktree", "prune")
	if rmErr != nil || worktreePathExists(ctx, wtTarget) {
		if trashErr := renameWorktreeToSiblingTrash(ctx, wtTarget); trashErr == nil {
			_, _ = runGit(ctx, repoTarget, "worktree", "prune")
			rmErr = nil
		} else if rmErr != nil {
			return PausedWorktreeInfo{}, formatGitError("worktree remove", rmRes, rmErr)
		}
	}

	return PausedWorktreeInfo{
		Branch:       targetBranch,
		WIPCommitSHA: wipCommitSHA,
		WasDirty:     wasDirty,
		RemovedPath:  matched.Path,
	}, nil
}

// ResumeWorktreeFromBranch recreates the sibling worktree for branch after ensuring repoRoot is not
// currently checked out on branch, and optionally re-materializes shared dependencies.
func ResumeWorktreeFromBranch(ctx context.Context, repoRoot, branch string, materializeDeps bool) (WorktreeInfo, error) {
	ctx, cancel := withMinimumTimeout(ctx, LongCommandTimeout)
	defer cancel()

	cleanBranch, err := validateBranchName(branch)
	if err != nil {
		return WorktreeInfo{}, err
	}

	repoTarget, canonicalRepoRoot, err := resolveVerifiedRepoTarget(ctx, repoRoot)
	if err != nil {
		return WorktreeInfo{}, err
	}

	curBranchRes, err := runGit(ctx, repoTarget, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return WorktreeInfo{}, formatGitError("rev-parse HEAD", curBranchRes, err)
	}
	if curBranch := strings.TrimSpace(curBranchRes.stdout); curBranch == cleanBranch {
		return WorktreeInfo{}, fmt.Errorf("cannot resume worktree: main repository %s is currently checked out on branch %q; switch off %q first", canonicalRepoRoot, cleanBranch, cleanBranch)
	}

	if refRes, rerr := runGit(ctx, repoTarget, "show-ref", "--verify", "--quiet", "refs/heads/"+cleanBranch); rerr != nil {
		return WorktreeInfo{}, formatGitError("show-ref "+cleanBranch, refRes, rerr)
	}

	wtHost, wtUnix, err := ComputeWorktreePath(canonicalRepoRoot, cleanBranch)
	if err != nil {
		return WorktreeInfo{}, err
	}
	if !repoTarget.isWSL {
		if _, statErr := os.Stat(wtHost); statErr == nil {
			return WorktreeInfo{}, fmt.Errorf("worktree directory already exists: %s", wtHost)
		}
	}
	if parentDir := parentDirForHostPath(wtHost); parentDir != "" && (!repoTarget.isWSL || repoTarget.distro != "") {
		_ = os.MkdirAll(parentDir, 0o755)
	}

	wtGitArg := wtHost
	if repoTarget.isWSL && wtUnix != "" {
		wtGitArg = wtUnix
	}

	addRes, addErr := runGit(ctx, repoTarget, "worktree", "add", wtGitArg, cleanBranch)
	if addErr != nil {
		return WorktreeInfo{}, formatGitError("worktree add", addRes, addErr)
	}

	if !repoTarget.isWSL {
		relativizeLinkedWorktreeGitDir(ctx, wtHost)
	}

	if err := restorePausedIgnoredFiles(ctx, repoTarget, wtHost, wtUnix, cleanBranch); err != nil {
		return WorktreeInfo{}, err
	}

	if materializeDeps {
		if _, merr := MaterializeWorktreeDeps(ctx, canonicalRepoRoot, wtHost, nil); merr != nil {
			return WorktreeInfo{}, merr
		}
	}

	if list, lerr := listWorktreesRaw(ctx, repoTarget); lerr == nil {
		if info := findMatchingWorktree(list, wtHost); info != nil {
			return *info, nil
		}
		if wtUnix != "" {
			if info := findMatchingWorktree(list, wtUnix); info != nil {
				return *info, nil
			}
		}
	}

	headSHA := ""
	if sha, serr := resolveHeadSHA(ctx, resolveGitTarget(wtHost)); serr == nil {
		if len(sha) > 8 {
			sha = sha[:8]
		}
		headSHA = sha
	}
	return WorktreeInfo{
		Path:        wtHost,
		WSLUnixPath: wtUnix,
		Branch:      cleanBranch,
		HeadSHA:     headSHA,
		Clean:       true,
	}, nil
}

// RemoveWorktreeSafely unlinks any materialized dependency junctions/symlinks before removing a worktree,
// strictly protects pre-existing branches and user-switched branches from deletion (only deleting
// expectedBranch when deleteBranch && !isExistingBranch && expectedBranch != "" && currentBranch == expectedBranch),
// and falls back to renaming the directory to a sibling .agent_deck_trash_<ts> + `git worktree prune` on transient locks.
func RemoveWorktreeSafely(ctx context.Context, repoRoot, worktreePath, expectedBranch string, deleteBranch bool, isExistingBranch bool) error {
	ctx, cancel := withMinimumTimeout(ctx, LongCommandTimeout)
	defer cancel()

	if strings.TrimSpace(repoRoot) == "" {
		return fmt.Errorf("repoRoot cannot be empty")
	}
	if strings.TrimSpace(worktreePath) == "" {
		return fmt.Errorf("worktreePath cannot be empty")
	}

	repoTarget, canonicalRepoRoot, err := resolveVerifiedRepoTarget(ctx, repoRoot)
	if err != nil {
		return err
	}
	if sameWorktreePath(canonicalRepoRoot, worktreePath) {
		return fmt.Errorf("cannot remove main repository worktree")
	}

	list, err := listWorktreesRaw(ctx, repoTarget)
	if err != nil {
		return err
	}
	matched := findMatchingWorktree(list, worktreePath)
	if matched != nil && matched.IsMain {
		return fmt.Errorf("cannot remove main repository worktree")
	}

	wtTarget := resolveGitTarget(worktreePath)
	if matched != nil && matched.Path != "" {
		wtTarget = resolveGitTarget(matched.Path)
	}

	// Inspect the worktree's CURRENT branch BEFORE removing it so we never delete a branch
	// the user switched to inside this worktree.
	currentBranch := ""
	if err := ensureDirectGitMarker(ctx, wtTarget); err == nil {
		if symRes, symErr := runGit(ctx, wtTarget, "symbolic-ref", "--short", "-q", "HEAD"); symErr == nil {
			currentBranch = strings.TrimSpace(symRes.stdout)
		}
	}
	expected := strings.TrimSpace(expectedBranch)
	shouldDeleteBranch := deleteBranch && !isExistingBranch && expected != "" && currentBranch == expected && isSafeBranchName(expected)

	// Step 1: unlink materialized dependency junctions/symlinks safely before worktree deletion.
	if err := UnlinkMaterializedDeps(ctx, worktreePath); err != nil {
		return err
	}

	// Step 2: remove worktree ONLY (never delegate branch deletion blindly to RemoveWorktree).
	removeErr := RemoveWorktree(ctx, repoRoot, worktreePath, false)

	if removeErr == nil {
		if worktreePathExists(ctx, wtTarget) {
			if trashErr := renameWorktreeToSiblingTrash(ctx, wtTarget); trashErr == nil {
				_, _ = runGit(ctx, repoTarget, "worktree", "prune")
			}
		}
	} else if matched != nil && !matched.IsMain && worktreePathExists(ctx, wtTarget) {
		// Step 3: transient Windows lock fallback — move locked dir to sibling trash and prune worktree metadata.
		if trashErr := renameWorktreeToSiblingTrash(ctx, wtTarget); trashErr == nil {
			_, _ = runGit(ctx, repoTarget, "worktree", "prune")
			removeErr = nil
		}
	}
	if removeErr != nil {
		return removeErr
	}

	// Step 4: delete ONLY the verified auto-created expectedBranch when explicitly authorized.
	if shouldDeleteBranch {
		if _, berr := runGit(ctx, repoTarget, "branch", "-d", expected); berr != nil {
			if _, refErr := runGit(ctx, repoTarget, "show-ref", "--verify", "--quiet", "refs/heads/"+expected); refErr == nil {
				resD, derr := runGit(ctx, repoTarget, "branch", "-D", expected)
				if derr != nil {
					return formatGitError("branch -D", resD, derr)
				}
			}
		}
	}
	return nil
}

// --- Internal helpers ---

func isSafeBranchName(branch string) bool {
	if _, err := validateGitRefArg(branch); err != nil {
		return false
	}
	if branch != strings.TrimSpace(branch) {
		return false
	}
	if branch == "@" || branch == "HEAD" {
		return false
	}
	if strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") || strings.HasSuffix(branch, ".") {
		return false
	}
	if strings.Contains(branch, "..") || strings.Contains(branch, "@{") || strings.Contains(branch, "//") {
		return false
	}
	if strings.ContainsAny(branch, "~^:?*[\\") {
		return false
	}
	for _, seg := range strings.Split(branch, "/") {
		if seg == "" || strings.HasPrefix(seg, ".") || strings.HasSuffix(strings.ToLower(seg), ".lock") {
			return false
		}
	}
	return true
}

func validateBranchName(branch string) (string, error) {
	trimmed := strings.TrimSpace(branch)
	if !isSafeBranchName(trimmed) {
		return "", fmt.Errorf("invalid branch name: %q", branch)
	}
	return trimmed, nil
}

func validateDepRelDir(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("dependency relative directory cannot be empty")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f || s[i] == ':' {
			return "", fmt.Errorf("invalid dependency relative directory: %q", raw)
		}
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\`) || filepath.IsAbs(s) || isWindowsDrivePath(s) {
		return "", fmt.Errorf("absolute dependency path rejected: %q", raw)
	}
	norm := strings.ReplaceAll(s, `\`, "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", fmt.Errorf("parent traversal '..' rejected in dependency path: %q", raw)
		}
		if strings.EqualFold(seg, ".git") {
			return "", fmt.Errorf(".git path rejected in dependency path: %q", raw)
		}
	}
	cleaned := path.Clean(norm)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("invalid dependency relative directory: %q", raw)
	}
	return cleaned, nil
}

func resolveWorktreeGitDir(ctx context.Context, wtTarget gitTarget) (string, error) {
	res, rerr := runGit(ctx, wtTarget, "rev-parse", "--git-dir")
	if rerr != nil {
		return "", formatGitError("rev-parse --git-dir", res, rerr)
	}
	raw := strings.TrimSpace(res.stdout)
	if raw == "" {
		return "", fmt.Errorf("git rev-parse --git-dir returned empty path")
	}
	if !filepath.IsAbs(raw) && !isWindowsDrivePath(raw) {
		base := wtTarget.hostDir
		if wtTarget.isWSL && wtTarget.unixDir != "" {
			base = wtTarget.unixDir
		}
		return filepath.Clean(filepath.Join(base, filepath.FromSlash(raw))), nil
	}
	return normalizeLocalRepoRoot(raw), nil
}

func readManifestLocal(manifestPath string) (*worktreeLinkManifest, error) {
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read worktree links manifest %s: %w", manifestPath, err)
	}
	var m worktreeLinkManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse worktree links manifest %s: %w", manifestPath, err)
	}
	return &m, nil
}

func writeManifestLocal(manifestPath string, manifest worktreeLinkManifest) error {
	manifest.Version = 1
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal worktree links manifest: %w", err)
	}
	tmpPath := fmt.Sprintf("%s.tmp.%d", manifestPath, time.Now().UnixNano())
	if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
		return fmt.Errorf("write worktree links manifest temp: %w", err)
	}
	if err := os.Rename(tmpPath, manifestPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("commit worktree links manifest: %w", err)
	}
	return nil
}

func readManifestWSL(ctx context.Context, distro, manifestUnixPath string) (*worktreeLinkManifest, error) {
	res, err := runWSLScript(ctx, distro, "/", wslReadManifestScript, manifestUnixPath)
	if err != nil {
		return nil, formatGitError("read wsl manifest", res, err)
	}
	raw := strings.TrimSpace(res.stdout)
	if raw == "" {
		return nil, nil
	}
	var m worktreeLinkManifest
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, fmt.Errorf("parse wsl worktree links manifest %s: %w", manifestUnixPath, err)
	}
	return &m, nil
}

func writeManifestWSL(ctx context.Context, distro, manifestUnixPath string, manifest worktreeLinkManifest) error {
	manifest.Version = 1
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal worktree links manifest: %w", err)
	}
	b64 := base64.StdEncoding.EncodeToString(data)
	res, err := runWSLScript(ctx, distro, "/", wslWriteManifestScript, manifestUnixPath, b64)
	if err != nil {
		return formatGitError("write wsl manifest", res, err)
	}
	return nil
}

func mergeLinkManifests(existing *worktreeLinkManifest, added []worktreeLinkEntry) worktreeLinkManifest {
	out := worktreeLinkManifest{Version: 1}
	byRel := make(map[string]int)
	if existing != nil {
		for _, entry := range existing.Links {
			byRel[entry.RelDir] = len(out.Links)
			out.Links = append(out.Links, entry)
		}
	}
	for _, entry := range added {
		if idx, ok := byRel[entry.RelDir]; ok {
			out.Links[idx] = entry
		} else {
			byRel[entry.RelDir] = len(out.Links)
			out.Links = append(out.Links, entry)
		}
	}
	return out
}

func buildWIPCommitArgs(ctx context.Context, target gitTarget, msg string) []string {
	args := []string{"-c", "commit.gpgsign=false"}
	if nameRes, nerr := runGit(ctx, target, "config", "--get", "user.name"); nerr != nil || strings.TrimSpace(nameRes.stdout) == "" {
		args = append(args, "-c", "user.name=AgentDeck")
	}
	if emailRes, eerr := runGit(ctx, target, "config", "--get", "user.email"); eerr != nil || strings.TrimSpace(emailRes.stdout) == "" {
		args = append(args, "-c", "user.email=agent_deck@local")
	}
	return append(args, "commit", "--no-verify", "-m", msg)
}

func findMatchingWorktree(list []WorktreeInfo, wtPath string) *WorktreeInfo {
	clean := strings.TrimSpace(wtPath)
	for i := range list {
		if sameWorktreePath(list[i].Path, clean) || (list[i].WSLUnixPath != "" && list[i].WSLUnixPath == clean) {
			return &list[i]
		}
	}
	return nil
}

func worktreePathExists(ctx context.Context, wtTarget gitTarget) bool {
	if wtTarget.isWSL && canRunWSLBatch() {
		res, err := runWSLScript(ctx, wtTarget.distro, "/", wslPathExistsScript, wtTarget.unixDir)
		return err == nil && strings.TrimSpace(res.stdout) == "1"
	}
	dir := wtTarget.hostDir
	if wtTarget.isWSL && wtTarget.unixDir != "" {
		dir = wtTarget.unixDir
	}
	if dir == "" {
		return false
	}
	_, err := os.Lstat(dir)
	return err == nil
}

func renameWorktreeToSiblingTrash(ctx context.Context, wtTarget gitTarget) error {
	ts := time.Now().UnixNano()
	if wtTarget.isWSL && canRunWSLBatch() {
		cleanUnix := path.Clean(strings.TrimRight(wtTarget.unixDir, "/"))
		if cleanUnix == "" || cleanUnix == "/" || cleanUnix == "." {
			return fmt.Errorf("cannot trash root path %q", wtTarget.unixDir)
		}
		trashUnix := path.Join(path.Dir(cleanUnix), fmt.Sprintf(".agent_deck_trash_%d", ts))
		res, err := runWSLScript(ctx, wtTarget.distro, "/", wslRenameTrashScript, cleanUnix, trashUnix)
		if err != nil {
			return formatGitError("trash worktree", res, err)
		}
		return nil
	}
	dir := wtTarget.hostDir
	if wtTarget.isWSL && wtTarget.unixDir != "" {
		dir = wtTarget.unixDir
	}
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	parent := filepath.Dir(cleanDir)
	if parent == "" || parent == cleanDir {
		return fmt.Errorf("cannot determine sibling trash directory for %q", dir)
	}
	trashPath := filepath.Join(parent, fmt.Sprintf(".agent_deck_trash_%d", ts))
	return os.Rename(cleanDir, trashPath)
}

// --- Paused gitignored file backup & restore helpers (#3) ---

func pausedIgnoredBranchDirName(branch string) string {
	seg := SanitizeWorktreeDirSegment(branch)
	if len(seg) > 48 {
		seg = strings.TrimRight(seg[:48], "_.")
	}
	if seg == "" {
		seg = "branch"
	}
	sum := sha256.Sum256([]byte(branch))
	return fmt.Sprintf("%s_%x", seg, sum[:4])
}

func isPausedIgnoredGitAdminPath(raw string) bool {
	norm := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	for _, seg := range strings.Split(norm, "/") {
		if strings.EqualFold(seg, ".git") {
			return true
		}
	}
	return false
}

func validatePausedIgnoredRelPath(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("paused ignored file relative path cannot be empty")
	}
	if strings.ContainsAny(s, "\x00\r\n") {
		return "", fmt.Errorf("invalid paused ignored file path: control characters rejected")
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\`) || filepath.IsAbs(s) || isWindowsDrivePath(s) {
		return "", fmt.Errorf("absolute paused ignored path rejected: %q", raw)
	}
	norm := strings.ReplaceAll(s, `\`, "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", fmt.Errorf("path traversal '..' rejected in paused ignored path: %q", raw)
		}
		if strings.EqualFold(seg, ".git") {
			return "", fmt.Errorf(".git path rejected in paused ignored path: %q", raw)
		}
	}
	cleaned := path.Clean(norm)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("invalid paused ignored relative path: %q", raw)
	}
	return cleaned, nil
}

func validatePausedIgnoredStoredPath(raw string) (string, error) {
	cleaned, err := validatePausedIgnoredRelPath(raw)
	if err != nil {
		return "", fmt.Errorf("invalid backup blob path: %w", err)
	}
	if !strings.HasPrefix(cleaned, "blobs/") || len(cleaned) <= len("blobs/") {
		return "", fmt.Errorf("unexpected backup blob path: %q", raw)
	}
	return cleaned, nil
}

func parsePorcelainV1IgnoredZ(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	tokens := strings.Split(raw, "\x00")
	seen := make(map[string]struct{})
	var out []string
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if len(tok) < 4 {
			continue
		}
		x, y := tok[0], tok[1]
		if tok[2] == ' ' && (x == 'R' || x == 'C' || y == 'R' || y == 'C') {
			i++ // In -z porcelain output, rename/copy entries carry a second NUL-terminated source path.
			continue
		}
		if x == '!' && y == '!' && tok[2] == ' ' {
			rawPath := tok[3:]
			if rawPath == "" || strings.HasSuffix(rawPath, "/") || strings.HasSuffix(rawPath, `\`) {
				continue
			}
			if isPausedIgnoredGitAdminPath(rawPath) {
				continue
			}
			cleanRel, err := validatePausedIgnoredRelPath(rawPath)
			if err != nil {
				return nil, err
			}
			if _, dup := seen[cleanRel]; dup {
				continue
			}
			seen[cleanRel] = struct{}{}
			out = append(out, cleanRel)
		}
	}
	sort.Strings(out)
	return out, nil
}

func resolveGitCommonDir(ctx context.Context, repoTarget gitTarget) (string, error) {
	res, err := runGit(ctx, repoTarget, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", formatGitError("rev-parse --git-common-dir", res, err)
	}
	raw := strings.TrimSpace(res.stdout)
	if raw == "" {
		return "", fmt.Errorf("git rev-parse --git-common-dir returned empty path")
	}
	if repoTarget.isWSL && canRunWSLBatch() {
		if strings.HasPrefix(raw, "/") {
			return path.Clean(raw), nil
		}
		return path.Clean(path.Join(repoTarget.unixDir, raw)), nil
	}
	if !filepath.IsAbs(raw) && !isWindowsDrivePath(raw) {
		base := repoTarget.hostDir
		if repoTarget.isWSL && repoTarget.unixDir != "" {
			base = repoTarget.unixDir
		}
		return filepath.Clean(filepath.Join(base, filepath.FromSlash(raw))), nil
	}
	return normalizeLocalRepoRoot(raw), nil
}

func backupPausedIgnoredFiles(ctx context.Context, repoTarget, wtTarget gitTarget, branch string) error {
	statusRes, err := runGit(ctx, wtTarget, "status", "--ignored", "--porcelain=v1", "-uall", "-z")
	if err != nil {
		return formatGitError("status --ignored", statusRes, err)
	}
	relPaths, err := parsePorcelainV1IgnoredZ(statusRes.stdout)
	if err != nil {
		return fmt.Errorf("parse ignored files for pause backup: %w", err)
	}

	safeBranch := pausedIgnoredBranchDirName(branch)
	if repoTarget.isWSL && canRunWSLBatch() {
		return backupPausedIgnoredFilesWSL(ctx, repoTarget, wtTarget, branch, safeBranch, relPaths)
	}
	return backupPausedIgnoredFilesLocal(ctx, repoTarget, wtTarget, branch, safeBranch, relPaths)
}

func backupPausedIgnoredFilesLocal(ctx context.Context, repoTarget, wtTarget gitTarget, branch, safeBranch string, relPaths []string) error {
	commonDir, err := resolveGitCommonDir(ctx, repoTarget)
	if err != nil {
		return fmt.Errorf("resolve git common dir for pause backup: %w", err)
	}
	backupParent := filepath.Join(commonDir, pausedIgnoredDirName)
	finalDir := filepath.Join(backupParent, safeBranch)
	if len(relPaths) == 0 {
		_ = os.RemoveAll(finalDir)
		return nil
	}

	wtDir := wtTarget.hostDir
	if wtTarget.isWSL && wtTarget.unixDir != "" {
		wtDir = wtTarget.unixDir
	}

	if err := os.MkdirAll(backupParent, 0o755); err != nil {
		return fmt.Errorf("create paused ignored backup root: %w", err)
	}
	stagingDir, err := os.MkdirTemp(backupParent, "."+safeBranch+".tmp.")
	if err != nil {
		return fmt.Errorf("create paused ignored staging dir: %w", err)
	}
	cleanupStaging := true
	defer func() {
		if cleanupStaging {
			_ = os.RemoveAll(stagingDir)
		}
	}()

	blobsDir := filepath.Join(stagingDir, "blobs")
	if err := os.MkdirAll(blobsDir, 0o755); err != nil {
		return fmt.Errorf("create paused ignored blobs dir: %w", err)
	}

	entries := make([]pausedIgnoredFileEntry, 0, len(relPaths))
	for _, rel := range relPaths {
		srcPath := joinRepoChildPath(wtDir, rel)
		info, lerr := os.Lstat(srcPath)
		if lerr != nil {
			return fmt.Errorf("stat gitignored file %q for pause backup: %w", rel, lerr)
		}
		if info.Mode()&os.ModeSymlink != 0 || isSafeLinkToUnlink(srcPath) {
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if info.Size() > maxPausedIgnoredFileBytes {
			return fmt.Errorf("gitignored file %q exceeds %d MiB pause backup limit (%d bytes); move or remove it before pausing", rel, maxPausedIgnoredFileBytes/(1<<20), info.Size())
		}

		blobName := fmt.Sprintf("%06d", len(entries))
		dstBlob := filepath.Join(blobsDir, blobName)
		written, cerr := copyRegularFileCapped(srcPath, dstBlob, 0o600, maxPausedIgnoredFileBytes)
		if cerr != nil {
			return fmt.Errorf("back up gitignored file %q: %w", rel, cerr)
		}
		entries = append(entries, pausedIgnoredFileEntry{
			RelPath: rel,
			Stored:  "blobs/" + blobName,
			Mode:    uint32(info.Mode().Perm()),
			Size:    written,
		})
	}

	if len(entries) == 0 {
		_ = os.RemoveAll(finalDir)
		return nil
	}

	manifestBytes, err := json.MarshalIndent(pausedIgnoredManifest{
		Version: 1,
		Branch:  branch,
		Files:   entries,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal paused ignored manifest: %w", err)
	}
	if err := os.WriteFile(filepath.Join(stagingDir, pausedIgnoredManifestName), manifestBytes, 0o600); err != nil {
		return fmt.Errorf("write paused ignored manifest: %w", err)
	}

	var oldDir string
	if _, serr := os.Lstat(finalDir); serr == nil {
		oldDir = filepath.Join(backupParent, fmt.Sprintf(".%s.old.%d", safeBranch, time.Now().UnixNano()))
		if rerr := os.Rename(finalDir, oldDir); rerr != nil {
			return fmt.Errorf("rotate previous paused ignored backup: %w", rerr)
		}
	}
	if rerr := os.Rename(stagingDir, finalDir); rerr != nil {
		if oldDir != "" {
			_ = os.Rename(oldDir, finalDir)
		}
		return fmt.Errorf("commit paused ignored backup: %w", rerr)
	}
	cleanupStaging = false
	if oldDir != "" {
		_ = os.RemoveAll(oldDir)
	}
	return nil
}

func backupPausedIgnoredFilesWSL(ctx context.Context, repoTarget, wtTarget gitTarget, branch, safeBranch string, relPaths []string) error {
	commonDirUnix, err := resolveGitCommonDir(ctx, repoTarget)
	if err != nil {
		return fmt.Errorf("resolve wsl git common dir for pause backup: %w", err)
	}
	backupParentUnix := path.Join(commonDirUnix, pausedIgnoredDirName)
	finalDirUnix := path.Join(backupParentUnix, safeBranch)
	if len(relPaths) == 0 {
		_, _ = runWSLScript(ctx, repoTarget.distro, "/", wslRemoveDirScript, finalDirUnix)
		return nil
	}

	mkRes, err := runWSLScript(ctx, repoTarget.distro, "/", wslMkdirPausedStagingScript, backupParentUnix, safeBranch)
	if err != nil {
		return formatGitError("create wsl paused ignored staging dir", mkRes, err)
	}
	stagingUnix := strings.TrimSpace(mkRes.stdout)
	if stagingUnix == "" {
		return fmt.Errorf("failed to create wsl paused ignored staging dir")
	}
	cleanupStaging := true
	defer func() {
		if cleanupStaging {
			_, _ = runWSLScript(ctx, repoTarget.distro, "/", wslRemoveDirScript, stagingUnix)
		}
	}()

	maxBytesStr := strconv.FormatInt(maxPausedIgnoredFileBytes, 10)
	entries := make([]pausedIgnoredFileEntry, 0, len(relPaths))
	for start := 0; start < len(relPaths); start += wslPausedIgnoredChunkSz {
		end := min(start+wslPausedIgnoredChunkSz, len(relPaths))
		args := make([]string, 0, end-start+4)
		args = append(args, wtTarget.unixDir, stagingUnix, maxBytesStr, strconv.Itoa(len(entries)))
		args = append(args, relPaths[start:end]...)
		res, serr := runWSLScript(ctx, repoTarget.distro, "/", wslStagePausedIgnoredChunkScript, args...)
		if serr != nil {
			return formatGitError("backup wsl gitignored files", res, serr)
		}
		for _, line := range strings.Split(strings.ReplaceAll(res.stdout, "\r\n", "\n"), "\n") {
			if !strings.HasPrefix(line, "OK\t") {
				continue
			}
			parts := strings.SplitN(line, "\t", 4)
			if len(parts) != 4 {
				continue
			}
			sz, _ := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
			entries = append(entries, pausedIgnoredFileEntry{
				RelPath: parts[3],
				Stored:  "blobs/" + strings.TrimSpace(parts[1]),
				Size:    sz,
			})
		}
	}

	if len(entries) == 0 {
		_, _ = runWSLScript(ctx, repoTarget.distro, "/", wslRemoveDirScript, finalDirUnix)
		return nil
	}

	manifestBytes, err := json.MarshalIndent(pausedIgnoredManifest{
		Version: 1,
		Branch:  branch,
		Files:   entries,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal paused ignored manifest: %w", err)
	}
	b64 := base64.StdEncoding.EncodeToString(manifestBytes)
	manifestUnix := path.Join(stagingUnix, pausedIgnoredManifestName)
	if wRes, werr := runWSLScript(ctx, repoTarget.distro, "/", wslWriteManifestScript, manifestUnix, b64); werr != nil {
		return formatGitError("write wsl paused ignored manifest", wRes, werr)
	}

	if swapRes, serr := runWSLScript(ctx, repoTarget.distro, "/", wslSwapPausedBackupDirScript, stagingUnix, finalDirUnix); serr != nil {
		return formatGitError("commit wsl paused ignored backup", swapRes, serr)
	}
	cleanupStaging = false
	return nil
}

func restorePausedIgnoredFiles(ctx context.Context, repoTarget gitTarget, wtHost, wtUnix, branch string) error {
	safeBranch := pausedIgnoredBranchDirName(branch)
	if repoTarget.isWSL && canRunWSLBatch() {
		return restorePausedIgnoredFilesWSL(ctx, repoTarget, wtUnix, safeBranch)
	}
	wtDir := wtHost
	if repoTarget.isWSL && wtUnix != "" {
		wtDir = wtUnix
	}
	return restorePausedIgnoredFilesLocal(ctx, repoTarget, wtDir, safeBranch)
}

func restorePausedIgnoredFilesLocal(ctx context.Context, repoTarget gitTarget, wtDir, safeBranch string) error {
	commonDir, err := resolveGitCommonDir(ctx, repoTarget)
	if err != nil {
		return fmt.Errorf("resolve git common dir for pause restore: %w", err)
	}
	backupDir := filepath.Join(commonDir, pausedIgnoredDirName, safeBranch)
	manifestPath := filepath.Join(backupDir, pausedIgnoredManifestName)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read paused ignored manifest %s: %w", manifestPath, err)
	}

	var manifest pausedIgnoredManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return fmt.Errorf("parse paused ignored manifest %s: %w", manifestPath, err)
	}

	wtAbs, err := filepath.Abs(wtDir)
	if err != nil {
		return fmt.Errorf("resolve worktree path for pause restore: %w", err)
	}
	type restoreItem struct {
		rel    string
		src    string
		dst    string
		perm   os.FileMode
	}
	items := make([]restoreItem, 0, len(manifest.Files))
	for _, entry := range manifest.Files {
		cleanRel, rerr := validatePausedIgnoredRelPath(entry.RelPath)
		if rerr != nil {
			return fmt.Errorf("refusing paused ignored restore: %w", rerr)
		}
		cleanStored, serr := validatePausedIgnoredStoredPath(entry.Stored)
		if serr != nil {
			return fmt.Errorf("refusing paused ignored restore: %w", serr)
		}
		dst := joinRepoChildPath(wtAbs, cleanRel)
		dstAbs, aerr := filepath.Abs(dst)
		if aerr != nil {
			return fmt.Errorf("resolve restore destination %q: %w", cleanRel, aerr)
		}
		relCheck, relErr := filepath.Rel(wtAbs, dstAbs)
		if relErr != nil || relCheck == "." || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
			return fmt.Errorf("refusing paused ignored restore outside worktree: %q", entry.RelPath)
		}
		src := joinRepoChildPath(backupDir, cleanStored)
		srcInfo, lerr := os.Lstat(src)
		if lerr != nil {
			return fmt.Errorf("missing paused ignored backup blob %q: %w", cleanStored, lerr)
		}
		if srcInfo.Mode()&os.ModeSymlink != 0 || !srcInfo.Mode().IsRegular() {
			return fmt.Errorf("invalid paused ignored backup blob %q", cleanStored)
		}
		perm := os.FileMode(entry.Mode) & 0o777
		if perm == 0 {
			perm = 0o600
		}
		items = append(items, restoreItem{
			rel:  cleanRel,
			src:  src,
			dst:  dstAbs,
			perm: perm,
		})
	}

	for _, item := range items {
		if _, lerr := os.Lstat(item.dst); lerr == nil {
			continue // Target already exists; never overwrite.
		} else if !os.IsNotExist(lerr) {
			return fmt.Errorf("stat restore target %q: %w", item.rel, lerr)
		}
		if err := ensureNoSymlinkParents(wtAbs, item.rel); err != nil {
			return fmt.Errorf("refusing paused ignored restore for %q: %w", item.rel, err)
		}
		if err := os.MkdirAll(filepath.Dir(item.dst), 0o755); err != nil {
			return fmt.Errorf("create parent directory for %q: %w", item.rel, err)
		}
		if _, cerr := copyRegularFileExclusiveCapped(item.src, item.dst, item.perm, maxPausedIgnoredFileBytes); cerr != nil {
			return fmt.Errorf("restore gitignored file %q: %w", item.rel, cerr)
		}
	}

	if err := os.RemoveAll(backupDir); err != nil {
		return fmt.Errorf("remove restored paused ignored backup dir %s: %w", backupDir, err)
	}
	return nil
}

func restorePausedIgnoredFilesWSL(ctx context.Context, repoTarget gitTarget, wtUnix, safeBranch string) error {
	commonDirUnix, err := resolveGitCommonDir(ctx, repoTarget)
	if err != nil {
		return fmt.Errorf("resolve wsl git common dir for pause restore: %w", err)
	}
	backupDirUnix := path.Join(commonDirUnix, pausedIgnoredDirName, safeBranch)
	manifestUnix := path.Join(backupDirUnix, pausedIgnoredManifestName)

	readRes, err := runWSLScript(ctx, repoTarget.distro, "/", wslReadManifestScript, manifestUnix)
	if err != nil {
		return formatGitError("read wsl paused ignored manifest", readRes, err)
	}
	raw := strings.TrimSpace(readRes.stdout)
	if raw == "" {
		return nil
	}

	var manifest pausedIgnoredManifest
	if err := json.Unmarshal([]byte(raw), &manifest); err != nil {
		return fmt.Errorf("parse wsl paused ignored manifest %s: %w", manifestUnix, err)
	}

	type pair struct{ stored, rel string }
	pairs := make([]pair, 0, len(manifest.Files))
	for _, entry := range manifest.Files {
		cleanRel, rerr := validatePausedIgnoredRelPath(entry.RelPath)
		if rerr != nil {
			return fmt.Errorf("refusing paused ignored restore: %w", rerr)
		}
		cleanStored, serr := validatePausedIgnoredStoredPath(entry.Stored)
		if serr != nil {
			return fmt.Errorf("refusing paused ignored restore: %w", serr)
		}
		pairs = append(pairs, pair{stored: cleanStored, rel: cleanRel})
	}

	for start := 0; start < len(pairs); start += wslPausedIgnoredChunkSz {
		end := min(start+wslPausedIgnoredChunkSz, len(pairs))
		args := make([]string, 0, (end-start)*2+2)
		args = append(args, backupDirUnix, wtUnix)
		for _, p := range pairs[start:end] {
			args = append(args, p.stored, p.rel)
		}
		res, rerr := runWSLScript(ctx, repoTarget.distro, "/", wslRestorePausedIgnoredChunkScript, args...)
		if rerr != nil {
			return formatGitError("restore wsl paused ignored files", res, rerr)
		}
	}

	if rmRes, rmErr := runWSLScript(ctx, repoTarget.distro, "/", wslRemoveDirScript, backupDirUnix); rmErr != nil {
		return formatGitError("remove wsl paused ignored backup dir", rmRes, rmErr)
	}
	return nil
}

func ensureNoSymlinkParents(rootAbs, cleanRel string) error {
	dirPart := path.Dir(cleanRel)
	if dirPart == "." || dirPart == "" {
		return nil
	}
	cur := rootAbs
	for _, seg := range strings.Split(dirPart, "/") {
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || isSafeLinkToUnlink(cur) {
			return fmt.Errorf("parent path %q is a symlink or junction", cur)
		}
	}
	return nil
}

func copyRegularFileCapped(srcPath, dstPath string, perm os.FileMode, maxBytes int64) (int64, error) {
	return copyRegularFileInternal(srcPath, dstPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm, maxBytes)
}

func copyRegularFileExclusiveCapped(srcPath, dstPath string, perm os.FileMode, maxBytes int64) (int64, error) {
	return copyRegularFileInternal(srcPath, dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm, maxBytes)
}

func copyRegularFileInternal(srcPath, dstPath string, dstFlags int, perm os.FileMode, maxBytes int64) (int64, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return 0, err
	}
	defer src.Close()

	dst, err := os.OpenFile(dstPath, dstFlags, perm)
	if err != nil {
		return 0, err
	}
	cleanup := true
	defer func() {
		_ = dst.Close()
		if cleanup {
			_ = os.Remove(dstPath)
		}
	}()

	written, err := io.Copy(dst, io.LimitReader(src, maxBytes+1))
	if err != nil {
		return 0, err
	}
	if written > maxBytes {
		return 0, fmt.Errorf("file exceeds %d byte backup limit", maxBytes)
	}
	if err := dst.Close(); err != nil {
		return 0, err
	}
	cleanup = false
	return written, nil
}
