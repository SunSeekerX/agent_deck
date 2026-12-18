package compare

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

func scriptLine(line string, args []string) ([]string, error) {
	if strings.Count(line, "\"")%2 != 0 {
		return nil, errors.New("unclosed quote")
	}
	tokens := splitScriptTokens(line)
	if len(tokens) == 0 {
		return nil, nil
	}
	for i, t := range tokens {
		var b strings.Builder
		for j := 0; j < len(t); j++ {
			if t[j] == '%' && j+1 < len(t) && t[j+1] >= '1' && t[j+1] <= '9' {
				j++
				idx := int(t[j] - '1')
				if idx >= len(args) || strings.TrimSpace(args[idx]) == "" {
					return nil, fmt.Errorf("missing argument %%%d", idx+1)
				}
				b.WriteString(args[idx])
			} else {
				b.WriteByte(t[j])
			}
		}
		tokens[i] = b.String()
	}
	if len(tokens) > 0 {
		switch strings.ToLower(tokens[0]) {
		case "load":
			if len(tokens) == 4 && strings.EqualFold(tokens[1], "create-empty") {
				return nil, errors.New("explicit existing source and destination required for protected sync")
			}
		case "option":
			if len(tokens) == 3 && strings.EqualFold(tokens[1], "confirm") {
				tokens = []string{"option", "confirm:" + tokens[2]}
			}
		case "select":
			for i, s := range tokens[1:] {
				if strings.EqualFold(s, "all.folders") {
					tokens[i+1] = "folders"
				}
			}
		case "sync":
			if len(tokens) > 1 && strings.EqualFold(tokens[1], "visible") {
				tokens[0] = "sync-visible"
				tokens = append(tokens[:1], tokens[2:]...)
			}
		}
	}
	return tokens, nil
}

func scriptSelector(t string, expanded bool) (func(*FolderNode) bool, error) {
	tokens := strings.Split(strings.ToLower(t), ".")
	side, kind, which := "", "", ""
	for _, s := range tokens {
		switch s {
		case "left", "right":
			if side != "" {
				return nil, fmt.Errorf("ambiguous selection %q", t)
			}
			side = s
		case "files", "folders":
			if kind != "" {
				return nil, fmt.Errorf("ambiguous selection %q", t)
			}
			kind = s
		case "all", "diff", "different", "orphan", "newer", "older", "same", "diffs", "mismatches", "newest", "empty", "equals", "equal", "identical", "conflicts", "none", "exact", "colon":
			if which != "" {
				return nil, fmt.Errorf("ambiguous selection %q", t)
			}
			which = s
		default:
			return nil, fmt.Errorf("unsupported selection %q", t)
		}
	}
	// A status-filtered parent must never implicitly select unrelated children.
	if kind == "" && which != "" && which != "all" && which != "orphan" && which != "empty" {
		kind = "files"
	}
	return func(n *FolderNode) bool {
		if !expanded && n.Depth > 0 || (kind == "files" && n.IsDir) || (kind == "folders" && !n.IsDir) {
			return false
		}
		if side == "left" && n.Left == nil || side == "right" && n.Right == nil {
			return false
		}
		switch which {
		case "none":
			return false
		case "empty":
			return n.IsDir && len(n.Children) == 0
		case "conflicts":
			return n.Status == StatusConflict
		case "same", "equals", "equal", "identical", "exact":
			return n.Status == StatusSame
		case "colon":
			return n.Status == StatusDiff
		case "diff", "diffs", "different":
			return n.Status == StatusDiff || n.Status == StatusLeftNewer || n.Status == StatusRightNewer
		case "mismatches":
			return n.Status != StatusSame
		case "orphan":
			return n.Status == StatusLeftOnly || n.Status == StatusRightOnly
		case "newer", "newest", "older":
			if n.Status != StatusRightNewer && n.Status != StatusLeftNewer {
				return false
			}
			if side == "" {
				return true
			}
			left := (side == "left") != (which == "older")
			return left == (n.Status == StatusLeftNewer)
		}
		return true
	}, nil
}

func scriptSelection(flat []*FolderNode, tokens []string, expanded bool) ([]*FolderNode, error) {
	if len(tokens) == 0 {
		return nil, errors.New("selection required")
	}
	var out []*FolderNode
	seen := map[*FolderNode]bool{}
	for _, t := range tokens {
		pick, err := scriptSelector(t, expanded)
		if err != nil {
			return nil, err
		}
		for _, n := range flat {
			if !seen[n] && pick(n) {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out, nil
}

func scriptSyncPreset(tokens []string) (SyncPreset, error) {
	switch strings.ToLower(strings.Join(tokens, " ")) {
	case "mirror:left->right", "mirror:left-to-right":
		return SyncMirrorRight, nil
	case "mirror:right->left", "mirror:right-to-left":
		return SyncMirrorLeft, nil
	case "update:right->left", "update:right-to-left":
		return SyncUpdateLeft, nil
	case "update:all", "update:both":
		return SyncUpdateBoth, nil
	case "update:left->right", "update:left-to-right":
		return SyncUpdateRight, nil
	}
	return "", errors.New("unsupported sync direction or options")
}

func scriptDirection(tokens []string) (bool, error) {
	if len(tokens) != 1 {
		return false, errors.New("copy requires a direction")
	}
	switch strings.ToLower(tokens[0]) {
	case "left->right", "left-to-right":
		return true, nil
	case "right->left", "right-to-left":
		return false, nil
	default:
		return false, errors.New("unsupported copy direction")
	}
}

func validateScript(input string, args []string) error {
	for i, line := range strings.Split(input, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		t, err := scriptLine(line, args)
		if err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
		if len(t) == 0 {
			continue
		}
		rest := t[1:]
		switch strings.ToLower(t[0]) {
		case "load":
			if len(rest) != 2 {
				err = errors.New("load requires two paths")
			}
		case "copy":
			_, err = scriptDirection(rest)
		case "sync", "sync-visible":
			_, err = scriptSyncPreset(rest)
		case "refresh", "clearselection":
			if len(rest) != 0 {
				err = errors.New("unexpected refresh argument")
			}
		case "expand", "collapse":
			if len(rest) != 1 || !strings.EqualFold(rest[0], "all") {
				err = errors.New("expected all")
			}
		case "select":
			_, err = scriptSelection(nil, rest, true)
		case "option":
			if len(rest) != 1 || !(strings.EqualFold(rest[0], "confirm:yes-to-all") || strings.EqualFold(rest[0], "confirm:no-to-all") || strings.EqualFold(rest[0], "confirm:yes") || strings.EqualFold(rest[0], "confirm:no")) {
				err = errors.New("unsupported confirmation policy")
			}
		case "folder-report", "text-report", "data-report", "table-report", "hex-report":
			_, out, files := parseReportScriptArgs(rest)
			if strings.EqualFold(t[0], "folder-report") && len(files) != 0 || !strings.EqualFold(t[0], "folder-report") && len(files) != 2 {
				err = errors.New("invalid number of report inputs")
			}
			if out == "" || strings.Contains(out, "://") {
				err = errors.New("missing report output")
			}
		case "criteria":
			if len(rest) == 0 {
				err = errors.New("missing criteria")
			}
			for _, t := range rest {
				switch s := strings.ToLower(t); s {
				case "size", "binary", "crc", "sha256", "rules-based", "version", "ignore-unimportant", "attrib", "attributes", "ignore-dst", "ignore-timezone", "ignore-time-zone", "timestamp", "case":
				default:
					if !strings.HasPrefix(s, "timestamp:") {
						err = fmt.Errorf("unsupported criterion %s", s)
					} else {
						n, e := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(s, "timestamp:"), "sec"))
						if e != nil || n < 0 {
							err = errors.New("invalid timestamp tolerance")
						}
					}
				}
			}
		case "filter":
			if len(rest) == 0 {
				err = errors.New("missing filter")
			}
		case "log":
			if len(rest) == 0 {
				err = errors.New("missing log mode or filename")
			}
		case "snapshot":
			if len(rest) < 2 {
				err = errors.New("snapshot requires input and output")
			}
		case "copyto":
			if len(rest) != 2 || !strings.EqualFold(rest[0], "left") && !strings.EqualFold(rest[0], "right") {
				err = errors.New("copyto requires a side and destination")
			}
		default:
			err = fmt.Errorf("unsupported command %q", t[0])
		}
		if err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
	}
	return nil
}

func scriptLines(input string) string {
	input = strings.TrimPrefix(input, "\ufeff")
	input = strings.ReplaceAll(input, "\r\n", "\n")
	var out strings.Builder
	for _, raw := range strings.Split(input, "\n") {
		s := strings.TrimSpace(raw)
		if strings.HasSuffix(s, "&") {
			out.WriteString(strings.TrimSuffix(s, "&"))
			out.WriteByte(' ')
		} else {
			out.WriteString(s)
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func selectedOnSide(flat []*FolderNode, tokens []string, expanded, left bool) ([]*FolderNode, error) {
	var sideTokens []string
	for _, t := range tokens {
		low := "." + strings.ToLower(t) + "."
		if left && strings.Contains(low, ".right.") || !left && strings.Contains(low, ".left.") {
			continue
		}
		if !strings.Contains(low, ".right.") && !strings.Contains(low, ".left.") {
			if left {
				t = "left." + t
			} else {
				t = "right." + t
			}
		}
		sideTokens = append(sideTokens, t)
	}
	if len(sideTokens) == 0 {
		return nil, nil
	}
	return scriptSelection(flat, sideTokens, expanded)
}
