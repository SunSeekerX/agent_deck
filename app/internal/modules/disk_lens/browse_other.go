//go:build !windows

package disklens

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func ListDirectory(ctx context.Context, target ScanTarget, dirPath string, ae *AttributionEngine) ([]BrowseEntry, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	norm := NormalizeBrowsePath(target, dirPath)
	ents, err := os.ReadDir(norm)
	if err != nil {
		return nil, err
	}
	out := make([]BrowseEntry, 0, len(ents))
	for _, de := range ents {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		info, ierr := de.Info()
		if ierr != nil {
			continue
		}
		name := de.Name()
		isDir := de.IsDir()
		var flags uint16
		if isDir {
			flags |= FlagDir
		}
		if strings.HasPrefix(name, ".") {
			flags |= FlagHidden
		}
		if info.Mode()&os.ModeSymlink != 0 {
			flags |= FlagReparse
		}
		var sz int64
		if !isDir {
			sz = info.Size()
		}
		full := filepath.Join(norm, name)
		var attr *Attribution
		if ae != nil {
			attr = ae.MatchSinglePathForFS(full, isDir, sz, target.FileSystem)
		}
		out = append(out, BrowseEntry{
			Name:        name,
			FullPath:    full,
			IsDir:       isDir,
			Flags:       flags,
			LogicalSize: sz,
			AllocSize:   sz,
			ModTime:     info.ModTime().Unix(),
			Attr:        attr,
		})
	}
	return out, nil
}

func OpenItemDefault(target ScanTarget, fullPath string) error {
	return errors.New("default open is only supported on Windows")
}

func CreateFolder(ctx context.Context, target ScanTarget, parentDir, name string) (string, error) {
	if err := ValidateEntryName(name, true); err != nil {
		return "", err
	}
	newPath := filepath.Join(parentDir, strings.TrimSpace(name))
	if err := os.Mkdir(newPath, 0o755); err != nil {
		return "", err
	}
	return newPath, nil
}

func RenameItem(ctx context.Context, target ScanTarget, fullPath, newName string) (string, error) {
	if IsProtectedPathForFS(fullPath, target.Kind == TargetWSL || strings.HasPrefix(fullPath, "/"), target.FileSystem) {
		return "", ErrProtectedSystemPath
	}
	if err := ValidateEntryName(newName, true); err != nil {
		return "", err
	}
	newPath := filepath.Join(filepath.Dir(fullPath), strings.TrimSpace(newName))
	if err := os.Rename(fullPath, newPath); err != nil {
		return "", err
	}
	return newPath, nil
}
