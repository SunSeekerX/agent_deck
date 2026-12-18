package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/winfs"
	codews "agent_deck/internal/modules/code_workspace"
)

type deleteOutcome struct {
	deletedTargets []deleteTargetEntry
	remaining      []deleteTargetEntry
	err            error
	workspaceFile  string
}

func (t deleteTargetEntry) diskPath() string {
	if t.IsWSLUNC && t.Identity.Valid && t.Identity.IsWSL && filepath.IsAbs(t.Identity.FinalPath) {
		return t.Identity.FinalPath
	}
	return t.CleanPath
}

func captureDeleteIdentity(ctx context.Context, t deleteTargetEntry) (winfs.PathIdentity, error) {
	if !filepath.IsAbs(t.CleanPath) || codews.IsRemoteSSHURI(t.CleanPath) ||
		isProtectedFolderDeleteTargetOS(t.CleanPath, t.IsWSLUNC, t.WSLUnixPath) {
		return winfs.PathIdentity{}, winfs.ErrProtectedPath
	}
	var id winfs.PathIdentity
	var err error
	if t.IsWSLUNC {
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		id, err = captureWSLPathIdentityOS(probe, t.WSLDistro, t.WSLUnixPath)
	} else {
		id, err = winfs.CapturePathIdentity(t.CleanPath)
	}
	if err != nil {
		return winfs.PathIdentity{}, err
	}
	if !id.Valid || id.IsDir != t.IsDir || (t.Identity.Valid && !t.Identity.Matches(id)) {
		return winfs.PathIdentity{}, winfs.ErrTargetIdentityChanged
	}
	return id, nil
}

func deleteFailureMessage(err error) string {
	switch {
	case errors.Is(err, winfs.ErrProtectedPath):
		return i18n.T("t_codews_delproj_err_protected")
	case errors.Is(err, winfs.ErrReparsePointRejected), errors.Is(err, winfs.ErrTargetIdentityChanged):
		return i18n.T("t_codews_delproj_err_identity_changed")
	}
	return i18n.FormatError(err)
}

func deleteModes(items []deleteTargetEntry, mode string) (recycle, permanent []deleteTargetEntry) {
	for _, t := range items {
		if t.Recycle == recycleStatusDisabledByPolicy || t.Recycle == recycleStatusUnsupportedPath || mode == "permanent" {
			permanent = append(permanent, t)
		} else {
			recycle = append(recycle, t)
		}
	}
	return
}

func inspectDeleteLocks(ctx context.Context, t deleteTargetEntry) ([]filelock.LockerProcess, bool, error) {
	rep, err := filelock.InspectFileLocksDetailed(t.diskPath())
	partial := rep.Incomplete || err != nil
	if t.IsWSLUNC {
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		locks, limited, e := inspectWSLUnixDirLockersOS(probe, t.WSLDistro, t.WSLUnixPath)
		rep.Lockers = append(rep.Lockers, locks...)
		partial = partial || limited || e != nil
		err = errors.Join(err, e)
	}
	return rep.Lockers, partial, err
}

func deletionOccupancyError(t deleteTargetEntry, locks []filelock.LockerProcess) error {
	var active []filelock.LockerProcess
	for _, lp := range locks {
		if lp.IsSelf || (!strings.HasPrefix(lp.ServiceName, "wsl:") && lp.PID == uint32(os.Getpid())) {
			continue
		}
		active = append(active, lp)
	}
	if len(active) == 0 {
		return nil
	}
	return &filelock.FileLockError{Path: t.CleanPath, Operation: i18n.T("t_codews_tree_op_delete"), Lockers: active}
}

// All reversible stages finish before the first recycle or purge.
// Once a purge has started, never roll a partial tree back over the source name.
func deletePreparedTargets(ctx context.Context, recycle, permanent []deleteTargetEntry, before func() error) (out deleteOutcome) {
	var staged []*stagedDelete
	started := 0
	recordRemainder := func(p *stagedDelete) {
		t := p.item
		t.CleanPath = p.location()
		if !t.IsWSLUNC {
			t.Identity.FinalPath = filepath.Join(filepath.Dir(t.Identity.FinalPath), filepath.Base(t.CleanPath))
		}
		if t.IsWSLUNC {
			t.WSLUnixPath = p.unix
			t.Identity.WSLUnixPath = p.unix
			if filepath.IsAbs(t.Identity.FinalPath) {
				t.Identity.FinalPath = filepath.Join(filepath.Dir(t.Identity.FinalPath), filepath.Base(t.CleanPath))
			} else {
				t.Identity.FinalPath = p.unix
			}
		}
		t.DisplayName = filepath.Base(t.CleanPath)
		t.FolderID = ""
		t.Recycle = recycleStatusUnsupportedPath
		t.IsRemainder = true
		out.remaining = append(out.remaining, t)
		out.deletedTargets = append(out.deletedTargets, p.item)
	}
	defer func() {
		for i := len(staged) - 1; i >= 0; i-- {
			p := staged[i]
			if i >= started {
				if err := p.rollback(); err != nil {
					out.err = errors.Join(out.err, err)
					recordRemainder(p)
				}
			}
			p.close()
		}
	}()
	for _, t := range recycle {
		if !t.Identity.Valid {
			out.err = winfs.ErrTargetIdentityChanged
			return
		}
		if _, out.err = captureDeleteIdentity(ctx, t); out.err != nil {
			return
		}
		if support, _ := probeFolderRecycleSupportOS(t.diskPath()); support != recycleStatusSupported {
			out.err = winfs.ErrUnsupportedRecyclePath
			return
		}
	}
	for _, t := range permanent {
		p, err := prepareStagedDelete(ctx, t)
		if err != nil {
			out.err = err
			return
		}
		staged = append(staged, p)
	}
	if before != nil {
		if out.err = before(); out.err != nil {
			return
		}
	}
	for _, p := range staged {
		if out.err = p.stage(ctx); out.err != nil {
			return
		}
	}
	for _, p := range staged {
		if out.err = p.check(ctx); out.err != nil {
			return
		}
		if p.item.IsWSLUNC {
			probe, cancel := context.WithTimeout(ctx, 5*time.Second)
			locks, _, err := inspectWSLUnixDirLockersOS(probe, p.item.WSLDistro, p.unix)
			cancel()
			if err != nil {
				out.err = err
				return
			}
			if out.err = deletionOccupancyError(p.item, locks); out.err != nil {
				return
			}
		}
	}
	for _, t := range recycle {
		if out.err = ctx.Err(); out.err != nil {
			return
		}
		if out.err = recycleDeleteTarget(t); out.err != nil {
			return
		}
		out.deletedTargets = append(out.deletedTargets, t)
	}
	for _, p := range staged {
		if out.err = ctx.Err(); out.err != nil {
			return
		}
		started++
		if out.err = p.purge(ctx); out.err != nil {
			recordRemainder(p)
			return
		}
		out.deletedTargets = append(out.deletedTargets, p.item)
	}
	return
}

type workspaceRelocation struct {
	original, managed, name string
	folders                 []codews.WorkspaceFolder
}

func (m *Module) planWorkspaceRelocation(targets []deleteTargetEntry) workspaceRelocation {
	active := m.codeWS.Data.ActiveWorkspaceFile
	if !pathMatchesAnyDeleteTarget(active, targets) {
		return workspaceRelocation{}
	}
	return workspaceRelocation{active, m.codeWorkspacesDir(), m.activeWorkspaceDisplayName(),
		append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)}
}

func (r workspaceRelocation) reserve(targets []deleteTargetEntry) (string, error) {
	if r.original == "" {
		return "", nil
	}
	if r.managed == "" || pathMatchesAnyDeleteTarget(r.managed, targets) {
		return "", winfs.ErrProtectedPath
	}
	if err := os.MkdirAll(r.managed, 0700); err != nil {
		return "", err
	}
	stem := strings.TrimSuffix(codews.SanitizeWorkspaceFileName(r.name), codews.WorkspaceFileExt)
	f, err := os.CreateTemp(r.managed, stem+"_*"+codews.WorkspaceFileExt)
	if err != nil {
		return "", err
	}
	dst := f.Name()
	if err = f.Close(); err == nil {
		err = codews.SaveWorkspaceFileAtomic(dst, r.name, r.folders)
	}
	if err != nil {
		_ = os.Remove(dst)
		return "", fmt.Errorf("%s: %w", dst, err)
	}
	_ = os.Remove(dst + ".bak")
	return dst, nil
}
