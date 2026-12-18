package compare

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"strings"
	"time"
)

func SafeLabel(raw string) string {
	if !strings.Contains(raw, "://") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "[redacted]"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	u.ForceQuery = false
	return u.String()
}

func (s SavedSession) SafeCopy() SavedSession {
	s.Left = SafeLabel(s.Left)
	s.Right = SafeLabel(s.Right)
	s.Base = SafeLabel(s.Base)
	s.Output = SafeLabel(s.Output)
	s.Filter.AlignmentOverride = append([]AlignmentOverride(nil), s.Filter.AlignmentOverride...)
	s.TextRules = s.TextRules.Clone()
	s.FolderRules.TextRules = s.FolderRules.TextRules.Clone()
	s.TableRules.Columns = append([]ColumnRule(nil), s.TableRules.Columns...)
	return s
}

func (cfg TextRuleConfig) Clone() TextRuleConfig {
	cfg.Replacements = append([]TextReplacement(nil), cfg.Replacements...)
	cfg.CustomUnimportantRe = append([]string(nil), cfg.CustomUnimportantRe...)
	return cfg
}

type remoteFiles interface {
	VFS
	putTemp(context.Context, string, io.Reader, fs.FileMode, time.Time) error
	moveRaw(context.Context, string, string) error
	discardTemp(context.Context, string) error
	mkdirRaw(context.Context, string) error
}

func remoteBackup(ctx context.Context, v remoteFiles, rel string) (string, error) {
	backup := path.Join(backupFolder, backupName(), rel)
	if err := v.mkdirRaw(ctx, path.Dir(backup)); err != nil {
		return "", fmt.Errorf("backup directory: %w", err)
	}
	if err := v.moveRaw(ctx, rel, backup); err != nil {
		return "", fmt.Errorf("backup %s: %w", rel, err)
	}
	return backup, nil
}

func writeRemote(ctx context.Context, v remoteFiles, rel string, r io.Reader, perm fs.FileMode, mt time.Time) error {
	if err := checkRelative(rel); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if dir := path.Dir(rel); dir != "." {
		if err := v.MkdirAll(ctx, dir); err != nil {
			return err
		}
	}
	old, err := v.Stat(ctx, rel)
	exists := err == nil
	if exists && (old.IsDir || old.IsSymlink || old.ReadOnly) {
		return fmt.Errorf("unsafe overwrite: %s", rel)
	}
	if !exists && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	stage := path.Join(path.Dir(rel), ".adcmp_stage_"+backupName())
	if exists && old.Mode.Perm() != 0 {
		perm = old.Mode.Perm()
	}
	promoted := false
	defer func() {
		if !promoted {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			_ = v.discardTemp(cleanup, stage)
		}
	}()
	if err := v.putTemp(ctx, stage, contextReader{ctx, r}, perm, mt); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var backup string
	if !exists {
		if err := validateEntry(ctx, v, rel, nil); err != nil {
			return err
		}
	}
	if exists {
		if err := validateEntry(ctx, v, rel, &old); err != nil {
			return err
		}
		backup, err = remoteBackup(ctx, v, rel)
		if err != nil {
			return err
		}
	}
	err = v.moveRaw(ctx, stage, rel)
	if err != nil && backup != "" {
		recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if rollbackErr := v.moveRaw(recovery, backup, rel); rollbackErr != nil {
			return fmt.Errorf("failed to restore %s, backup %s: %w", rel, backup, errors.Join(err, rollbackErr))
		}
	}
	promoted = err == nil
	return err
}

func renameRemote(ctx context.Context, v remoteFiles, from, to string) error {
	if err := checkRelative(from); err != nil {
		return err
	}
	if err := checkRelative(to); err != nil {
		return err
	}
	if err := validateEntry(ctx, v, to, nil); err != nil {
		return err
	}
	if _, err := v.Stat(ctx, from); err != nil {
		return err
	}
	return v.moveRaw(ctx, from, to)
}

func removeRemote(ctx context.Context, v remoteFiles, rel string) error {
	if err := checkRelative(rel); err != nil {
		return err
	}
	st, err := v.Stat(ctx, rel)
	if err != nil {
		return err
	}
	if st.IsSymlink {
		return errors.New("refusing link")
	}
	if st.IsDir {
		switch d := v.(type) {
		case *SFTPVFS:
			entries, err := d.cli.ReadDirContext(ctx, d.remotePath(rel))
			if err != nil {
				return err
			}
			if len(entries) > 0 {
				return ErrNotEmpty
			}
		case *FTPVFS:
			entries, err := d.listDir(ctx, rel)
			if err != nil {
				return err
			}
			if len(entries) > 0 {
				return ErrNotEmpty
			}
		case *WebDAVVFS:
			entries, err := d.listDir(ctx, rel)
			if err != nil {
				return err
			}
			if len(entries) > 0 {
				return ErrNotEmpty
			}
		}
	}
	_, err = remoteBackup(ctx, v, rel)
	return err
}

func (v *SFTPVFS) check(ctx context.Context, rel string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkRelative(rel); err != nil {
		return err
	}
	return v.rejectLinks(rel)
}

func (v *SFTPVFS) rejectLinks(rel string) error {
	cur := v.root
	for _, part := range strings.Split(rel, "/") {
		cur = path.Join(cur, part)
		st, err := v.cli.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if st.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("refusing remote link %s", cur)
		}
	}
	return nil
}
