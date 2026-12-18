package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// MovePlanItem specifies a single file and target subfolder for custom organization.
type MovePlanItem struct {
	Name   string `json:"name"`
	Folder string `json:"folder"`
}

func validCustomFolder(folder string) bool {
	folder = strings.TrimSpace(folder)
	if folder == "" || len(folder) > 80 || !eligible(folder) {
		return false
	}
	if folder == "." || folder == ".." || strings.ContainsAny(folder, `<>:"/\|?*`) {
		return false
	}
	upper := strings.ToUpper(strings.TrimRight(folder, ". "))
	switch upper {
	case "", "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return false
	}
	return true
}

// PlanAutoMoves computes the standard extension-grouped move plan for dir.
func PlanAutoMoves(ctx context.Context, dir string) ([]Move, error) {
	return planMoves(ctx, dir)
}

// PlanCustomMoves validates and fingerprints an AI-proposed file grouping inside dir.
func PlanCustomMoves(ctx context.Context, dir string, items []MovePlanItem) ([]Move, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}
	if len(items) > maxMoves {
		return nil, ErrLimit
	}
	root, err := openSelectedFolder(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	buf := make([]byte, 64<<10)
	out := make([]Move, 0, len(items))
	seen := make(map[string]bool, len(items))
	var total int64
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := strings.TrimSpace(item.Name)
		folder := strings.TrimSpace(item.Folder)
		if !eligible(name) || !validCustomFolder(folder) {
			return nil, ErrScope
		}
		key := strings.ToLower(name)
		if seen[key] {
			return nil, ErrScope
		}
		seen[key] = true
		f, err := openSource(root, name, false)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, ErrFile
			}
			return nil, err
		}
		hash, size, err := fingerprint(ctx, f, maxMoveBytes-total, buf)
		f.Close()
		if err != nil {
			return nil, err
		}
		total += size
		if err := vacantGroupTarget(root, folder, name); err != nil {
			return nil, err
		}
		out = append(out, Move{Name: name, Destination: filepath.Join(folder, name), Digest: hash, Size: size})
	}
	return out, nil
}

// ApplyAndCommitMoves atomically executes planned moves without overwriting existing files.
func ApplyAndCommitMoves(ctx context.Context, dir string, moves []Move) error {
	return applyMovesCore(ctx, dir, moves, false, true)
}

// UndoMoves reverses previously applied moves using handle-pinned identity checks.
func UndoMoves(ctx context.Context, dir string, moves []Move) error {
	return applyMovesCore(ctx, dir, moves, true, true)
}

const (
	maxMoves     = 200
	maxMoveBytes = 2 << 30
)

func moveGroup(name string) string {
	if !eligible(name) {
		return ""
	}
	ext := extension(name)
	switch ext {
	case ".txt", ".md", ".csv", ".tsv", ".pdf", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".png", ".jpg", ".jpeg", ".webp", ".gif", ".mp3", ".mp4", ".mov", ".zip", ".7z", ".wav", ".rtf", ".odt", ".epub", ".heic":
		return strings.ToUpper(ext[1:])
	}
	return ""
}

// Pin the file identity as well as the contents. A replacement with identical
// bytes must not inherit an earlier approval or undo receipt.
func fingerprint(ctx context.Context, f *os.File, remaining int64, buf []byte) (string, int64, error) {
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "", 0, ErrFile
	}
	if st.Size() > remaining {
		return "", 0, ErrLimit
	}
	id, err := fileIdentity(f)
	if err != nil {
		return "", 0, err
	}
	h := sha256.New()
	io.WriteString(h, id)
	var size int64
	for {
		if err = ctx.Err(); err != nil {
			return "", 0, err
		}
		n, e := f.Read(buf)
		size += int64(n)
		if size > remaining {
			return "", 0, ErrLimit
		}
		h.Write(buf[:n])
		if e == io.EOF {
			break
		}
		if e != nil {
			return "", 0, ErrFile
		}
	}
	if size != st.Size() {
		return "", 0, ErrFile
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

func planMoves(ctx context.Context, dir string) ([]Move, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := openSelectedFolder(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	entries, err := listTop(root)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, 64<<10)
	var out []Move
	var total int64
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := e.Name()
		group := moveGroup(name)
		if !e.Type().IsRegular() || group == "" {
			continue
		}
		f, err := openSource(root, name, false)
		if errors.Is(err, ErrScope) {
			continue
		}
		if err != nil {
			return nil, err
		}
		hash, size, err := fingerprint(ctx, f, maxMoveBytes-total, buf)
		f.Close()
		if err != nil {
			return nil, err
		}
		if len(out) >= maxMoves {
			return nil, ErrLimit
		}
		total += size
		if err := vacantGroupTarget(root, group, name); err != nil {
			return nil, err
		}
		out = append(out, Move{name, filepath.Join(group, name), hash, size})
	}
	return out, nil
}

// Keep the exact checked files and both parent directories open until every
// rename (or rollback) has finished. No path is re-resolved to delete a file.
type pendingMove struct {
	file, from, to *os.File
	name           string
}

func applyMoves(ctx context.Context, dir string, moves []Move, undo bool) error {
	return applyMovesCore(ctx, dir, moves, undo, false)
}

func applyMovesCore(ctx context.Context, dir string, moves []Move, undo bool, allowCustomGroup bool) (err error) {
	committing := false
	defer func() {
		if err != nil && !committing {
			if errors.Is(err, os.ErrNotExist) {
				err = ErrFile
			}
			err = noDelivery(err)
		}
	}()
	if len(moves) > maxMoves {
		return ErrLimit
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := openSelectedFolder(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	groups := map[string]*os.File{}
	pending := make([]pendingMove, 0, len(moves))
	defer func() {
		for _, p := range pending {
			p.file.Close()
		}
		for _, dir := range groups {
			if dir != nil {
				dir.Close()
			}
		}
	}()
	buf := make([]byte, 64<<10)
	var total int64
	seen := make(map[string]bool, len(moves))
	for _, m := range moves {
		if err := ctx.Err(); err != nil {
			return err
		}
		var group string
		if allowCustomGroup {
			group = filepath.Dir(m.Destination)
			if !eligible(m.Name) || !validCustomFolder(group) {
				return ErrScope
			}
		} else {
			group = moveGroup(m.Name)
		}
		key := strings.ToLower(m.Name)
		if group == "" || filepath.Join(group, m.Name) != m.Destination || seen[key] {
			return ErrScope
		}
		seen[key] = true
		if _, ok := groups[group]; !ok {
			d, err := openGroup(root, group, false)
			if err != nil && (undo || !errors.Is(err, os.ErrNotExist)) {
				return err
			}
			groups[group] = d
		}
		from, to := root, groups[group]
		if undo {
			from, to = to, from
		}
		if to != nil {
			if err := vacant(to, m.Name); err != nil {
				return err
			}
		}
		f, err := openSource(from, m.Name, true)
		if err != nil {
			return err
		}
		pending = append(pending, pendingMove{f, from, to, m.Name})
		hash, size, err := fingerprint(ctx, f, maxMoveBytes-total, buf)
		if err != nil {
			return err
		}
		if size != m.Size || hash != m.Digest {
			return ErrFile
		}
		total += size
	}
	// Create missing groups only after every source and existing target
	// passed validation. A failed preview should not leave empty directories.
	for i, item := range pending {
		if item.to != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		group := filepath.Dir(moves[i].Destination)
		if groups[group] == nil {
			groups[group], err = openGroup(root, group, true)
			if err != nil {
				return err
			}
		}
		pending[i].to = groups[group]
	}
	committing = true
	return commitMoves(ctx, pending)
}

func commitMoves(ctx context.Context, pending []pendingMove) error {
	for i, m := range pending {
		err := ctx.Err()
		if err == nil {
			err = moveNoReplace(m.file, m.from, m.to, m.name)
		}
		if err == nil {
			continue
		}
		// Never overwrite a path recreated by somebody else during rollback.
		rolledBack := true
		for j := i - 1; j >= 0; j-- {
			prev := pending[j]
			if moveNoReplace(prev.file, prev.to, prev.from, prev.name) != nil {
				rolledBack = false
			}
		}
		if !rolledBack {
			return ErrFile
		}
		return noDelivery(err)
	}
	return nil
}

func vacantGroupTarget(root *os.File, group, name string) error {
	target, err := openGroup(root, group, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer target.Close()
	return vacant(target, name)
}
