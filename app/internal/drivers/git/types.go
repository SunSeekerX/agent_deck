package gitops

import "time"

const (
	// DefaultCommandTimeout limits routine git read/status/diff commands.
	DefaultCommandTimeout = 15 * time.Second
	// LongCommandTimeout limits worktree creation, merge, and cleanup operations.
	LongCommandTimeout = 45 * time.Second
	// maxDiffFileBytes caps working-tree file reads for diff previews to avoid OOM on huge blobs.
	maxDiffFileBytes = 2 << 20
)

// FileChange describes a single staged or unstaged file change in a Git repository.
type FileChange struct {
	RelPath        string `json:"relPath"`
	OrigPath       string `json:"origPath,omitempty"`
	Code           string `json:"code"` // M | A | D | U | R
	IndexStatus    byte   `json:"indexStatus,omitempty"`
	WorkTreeStatus byte   `json:"workTreeStatus,omitempty"`
	Staged         bool   `json:"staged"`
	AddedLines     int    `json:"addedLines"`
	RemovedLines   int    `json:"removedLines"`
}

// RepoStatus summarizes Git repository metadata and working tree changes.
type RepoStatus struct {
	IsRepo      bool         `json:"isRepo"`
	RepoRoot    string       `json:"repoRoot,omitempty"`
	TargetDir   string       `json:"targetDir,omitempty"`
	IsWSL       bool         `json:"isWsl,omitempty"`
	WSLDistro   string       `json:"wslDistro,omitempty"`
	WSLUnixRoot string       `json:"wslUnixRoot,omitempty"`
	Branch      string       `json:"branch,omitempty"`
	Upstream    string       `json:"upstream,omitempty"`
	HeadSHA     string       `json:"headSha,omitempty"`
	Ahead       int          `json:"ahead"`
	Behind      int          `json:"behind"`
	Clean       bool         `json:"clean"`
	Changes     []FileChange `json:"changes,omitempty"`
	CheckedAt   time.Time    `json:"checkedAt"`
}

// ChangedFileCount returns the number of unique modified/untracked relative paths.
func (s RepoStatus) ChangedFileCount() int {
	if len(s.Changes) == 0 {
		return 0
	}
	seen := make(map[string]struct{}, len(s.Changes))
	for _, ch := range s.Changes {
		seen[ch.RelPath] = struct{}{}
	}
	return len(seen)
}

// StagedCount returns the number of staged change entries.
func (s RepoStatus) StagedCount() int {
	n := 0
	for _, ch := range s.Changes {
		if ch.Staged {
			n++
		}
	}
	return n
}

// UnstagedCount returns the number of unstaged/untracked change entries.
func (s RepoStatus) UnstagedCount() int {
	n := 0
	for _, ch := range s.Changes {
		if !ch.Staged {
			n++
		}
	}
	return n
}

// TotalDiffLines aggregates added and removed lines across all tracked changes.
func (s RepoStatus) TotalDiffLines() (added, removed int) {
	for _, ch := range s.Changes {
		added += ch.AddedLines
		removed += ch.RemovedLines
	}
	return added, removed
}

// CreateWorktreeOptions configures isolated sibling Git worktree creation.
type CreateWorktreeOptions struct {
	RepoDir    string `json:"repoDir"`
	Branch     string `json:"branch"`
	BaseRef    string `json:"baseRef,omitempty"`
	CopyEnv    bool   `json:"copyEnv"`
	PortOffset int    `json:"portOffset,omitempty"`
}

// CreateWorktreeResult holds the created sibling worktree path and derived environment overrides.
type CreateWorktreeResult struct {
	RepoRoot       string            `json:"repoRoot"`
	WorktreePath   string            `json:"worktreePath"`
	WSLUnixPath    string            `json:"wslUnixPath,omitempty"`
	IsWSL          bool              `json:"isWsl,omitempty"`
	WSLDistro      string            `json:"wslDistro,omitempty"`
	Branch         string            `json:"branch"`
	CopiedEnvFiles []string          `json:"copiedEnvFiles,omitempty"`
	BasePort       int               `json:"basePort,omitempty"`
	AssignedPort   int               `json:"assignedPort,omitempty"`
	ExtraEnv       map[string]string `json:"extraEnv,omitempty"`
}

// WorktreeInfo describes one worktree registered with a Git repository.
type WorktreeInfo struct {
	Path         string `json:"path"`
	WSLUnixPath  string `json:"wslUnixPath,omitempty"`
	Branch       string `json:"branch"`
	HeadSHA      string `json:"headSha,omitempty"`
	IsMain       bool   `json:"isMain"`
	Detached     bool   `json:"detached,omitempty"`
	Locked       bool   `json:"locked,omitempty"`
	Prunable     bool   `json:"prunable,omitempty"`
	ChangedFiles int    `json:"changedFiles"`
	AddedLines   int    `json:"addedLines"`
	RemovedLines int    `json:"removedLines"`
	Clean        bool   `json:"clean"`
}

// MergeResult reports the outcome of merging a worktree branch into the main repository.
type MergeResult struct {
	Merged          bool     `json:"merged"`
	AlreadyUpToDate bool     `json:"alreadyUpToDate,omitempty"`
	TargetBranch    string   `json:"targetBranch,omitempty"`
	SourceBranch    string   `json:"sourceBranch,omitempty"`
	Summary         string   `json:"summary,omitempty"`
	ConflictFiles   []string `json:"conflictFiles,omitempty"`
}

type gitTarget struct {
	isWSL   bool
	distro  string
	unixDir string
	hostDir string
}

type execResult struct {
	stdout   string
	stderr   string
	exitCode int
}
