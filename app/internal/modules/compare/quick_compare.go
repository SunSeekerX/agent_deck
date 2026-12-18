package compare

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Native AgentDeck exit codes. /qc uses the separate BC mapping below.
const (
	QuickExitSame  = 0
	QuickExitDiff  = 1
	QuickExitError = 2
)

// QuickCompareResult returns exit code and human-readable summary for headless CLI comparisons.
type QuickCompareResult struct {
	ExitCode int    `json:"exitCode"`
	Summary  string `json:"summary"`
}

// QuickCompare performs a fast headless comparison of two files or directories (matching `BComp.com /qc`).
func QuickCompare(ctx context.Context, leftPath, rightPath string, mode ContentCompareMode, rules TextRuleConfig, vfsOpts VFSOpenOptions) QuickCompareResult {
	l := strings.TrimSpace(leftPath)
	r := strings.TrimSpace(rightPath)
	if l == "" || r == "" {
		return QuickCompareResult{ExitCode: QuickExitError, Summary: "quick compare requires two paths"}
	}
	kind := DetectSessionKind(l, r)
	if kind == SessionFolder {
		lv, err := OpenVFS(ctx, ParseEndpoint(l), vfsOpts)
		if err != nil {
			return QuickCompareResult{ExitCode: QuickExitError, Summary: err.Error()}
		}
		defer lv.Close()
		rv, err := OpenVFS(ctx, ParseEndpoint(r), vfsOpts)
		if err != nil {
			return QuickCompareResult{ExitCode: QuickExitError, Summary: err.Error()}
		}
		defer rv.Close()
		crit := DefaultFolderCriteria()
		if mode != "" {
			crit.ContentMode = mode
		} else {
			crit.ContentMode = ContentBinary
		}
		crit.TextRules = rules
		res, err := CompareFolders(ctx, lv, rv, crit, FilterConfig{})
		if err != nil {
			return QuickCompareResult{ExitCode: QuickExitError, Summary: err.Error()}
		}
		var firstDiff string
		for _, n := range res.Flat {
			if n.Status == StatusError || n.Status == StatusConflict {
				return QuickCompareResult{QuickExitError, "unreadable entry: " + n.RelPath}
			}
			if n.Status != StatusSame && !(rules.IgnoreUnimportant && n.Status == StatusUnimportant) && firstDiff == "" {
				firstDiff = n.RelPath
			}
		}
		if firstDiff == "" {
			return QuickCompareResult{ExitCode: QuickExitSame, Summary: fmt.Sprintf("folders identical (%d files)", res.Stats.TotalFiles)}
		}
		return QuickCompareResult{
			ExitCode: QuickExitDiff,
			Summary:  fmt.Sprintf("folders differ: diff=%d left_only=%d right_only=%d", res.Stats.DiffFiles, res.Stats.LeftOnlyFiles, res.Stats.RightOnlyFiles),
		}
	}

	if mode != ContentRules {
		eq, err := quickFileEqual(ctx, l, r, "binary", vfsOpts)
		if err != nil {
			return QuickCompareResult{QuickExitError, err.Error()}
		}
		if eq {
			return QuickCompareResult{QuickExitSame, "files binary-identical"}
		}
		return QuickCompareResult{QuickExitDiff, "files differ"}
	}
	lb, lerr := ReadEndpoint(ctx, ParseEndpoint(l), vfsOpts)
	if lerr != nil {
		return QuickCompareResult{ExitCode: QuickExitError, Summary: lerr.Error()}
	}
	rb, rerr := ReadEndpoint(ctx, ParseEndpoint(r), vfsOpts)
	if rerr != nil {
		return QuickCompareResult{ExitCode: QuickExitError, Summary: rerr.Error()}
	}
	lt, _ := ExtractDocumentText(l, lb, rules.LeftEncoding)
	rt, _ := ExtractDocumentText(r, rb, rules.RightEncoding)
	diff := DiffTextForFile(l, lt, rt, rules)
	if diff.Stats.ImportantDiffs == 0 && (rules.IgnoreUnimportant || diff.Stats.UnimportantDiffs == 0) {
		return QuickCompareResult{ExitCode: QuickExitSame, Summary: "files match under rules"}
	}
	return QuickCompareResult{
		ExitCode: QuickExitDiff,
		Summary:  fmt.Sprintf("files differ: important=%d unimportant=%d", diff.Stats.ImportantDiffs, diff.Stats.UnimportantDiffs),
	}
}

func quickFileEqual(ctx context.Context, left, right, mode string, opts VFSOpenOptions) (bool, error) {
	l, lp, err := openFileRoot(ctx, ParseEndpoint(left), opts)
	if err != nil {
		return false, err
	}
	defer l.Close()
	r, rp, err := openFileRoot(ctx, ParseEndpoint(right), opts)
	if err != nil {
		return false, err
	}
	defer r.Close()
	switch mode {
	case "size":
		a, err := l.Stat(ctx, lp)
		if err != nil {
			return false, err
		}
		b, err := r.Stat(ctx, rp)
		if err != nil {
			return false, err
		}
		if a.IsDir || b.IsDir || a.IsSymlink || b.IsSymlink || a.Size < 0 || b.Size < 0 {
			return false, fmt.Errorf("two regular files with known sizes required")
		}
		return a.Size == b.Size, nil
	case "crc":
		a, err := streamCRC32(ctx, l, lp)
		if err != nil {
			return false, err
		}
		b, err := streamCRC32(ctx, r, rp)
		return a == b, err
	default:
		return streamBinaryEqual(ctx, l, lp, r, rp)
	}
}

// SavePendingLeftPath persists the Explorer "Select Left for Compare" path inside the AgentDeck data dir.
func SavePendingLeftPath(dataRoot, leftPath string) error {
	if strings.TrimSpace(dataRoot) == "" || strings.TrimSpace(leftPath) == "" {
		return fmt.Errorf("data directory and left path required")
	}
	p := filepath.Join(dataRoot, "config", "compare_pending_left.txt")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(SafeLabel(strings.TrimSpace(leftPath))), 0o600)
}

// LoadPendingLeftPath reads the saved Explorer "Select Left for Compare" path.
func LoadPendingLeftPath(dataRoot string) string {
	if strings.TrimSpace(dataRoot) == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(dataRoot, "config", "compare_pending_left.txt"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func BCQuickCompare(ctx context.Context, left, right, mode string, opts VFSOpenOptions) QuickCompareResult {
	if left == "" || right == "" {
		return QuickCompareResult{100, "two files are required"}
	}
	if mode != "" && mode != "binary" && mode != "crc" && mode != "size" && mode != "rules" && mode != "rules-based" {
		return QuickCompareResult{100, "unsupported quick comparison mode"}
	}
	if mode == "" {
		switch DetectSessionKind(left, right) {
		case SessionHex, SessionVersion, SessionFolder:
			mode = "binary"
		}
	}
	if mode == "binary" || mode == "size" || mode == "crc" {
		eq, err := quickFileEqual(ctx, left, right, mode, opts)
		if err != nil {
			return QuickCompareResult{100, err.Error()}
		}
		if eq {
			return QuickCompareResult{1, mode + " same"}
		}
		return QuickCompareResult{11, mode + " differences"}
	}
	l, err := ReadEndpoint(ctx, ParseEndpoint(left), opts)
	if err != nil {
		return QuickCompareResult{100, err.Error()}
	}
	r, err := ReadEndpoint(ctx, ParseEndpoint(right), opts)
	if err != nil {
		return QuickCompareResult{100, err.Error()}
	}
	if bytes.Equal(l, r) {
		return QuickCompareResult{1, "binary same"}
	}
	rules := DefaultTextRuleConfig()
	rules.IgnoreLeadingWS, rules.IgnoreTrailingWS, rules.IgnoreBlankLines = true, true, true
	lt, _ := ExtractDocumentText(left, l, "auto")
	rt, _ := ExtractDocumentText(right, r, "auto")
	diff := DiffTextForFile(left, lt, rt, rules)
	if diff.Stats.ImportantDiffs == 0 && diff.Stats.UnimportantDiffs == 0 {
		return QuickCompareResult{2, "rules-based same"}
	}
	if diff.Stats.ImportantDiffs == 0 {
		return QuickCompareResult{12, "similar"}
	}
	return QuickCompareResult{13, "different"}
}
