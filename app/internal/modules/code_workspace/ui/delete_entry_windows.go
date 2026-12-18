//go:build windows

package ui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"path"
	"path/filepath"
	"time"

	"agent_deck/internal/kit/winfs"
)

type stagedDelete struct {
	item  deleteTargetEntry
	local *winfs.PendingDelete
	unix  string
}

func prepareStagedDelete(ctx context.Context, t deleteTargetEntry) (*stagedDelete, error) {
	p := &stagedDelete{item: t, unix: t.WSLUnixPath}
	if t.IsWSLUNC {
		if !t.Identity.Valid || !t.Identity.IsWSL || t.Identity.UnixDevIno == "" || t.Identity.WSLDistro != t.WSLDistro ||
			t.Identity.WSLUnixPath != t.WSLUnixPath || winfs.IsProtectedSystemPath(t.WSLUnixPath, true) {
			return nil, winfs.ErrTargetIdentityChanged
		}
		if filepath.IsAbs(t.Identity.FinalPath) {
			if _, err := captureDeleteIdentity(ctx, t); err != nil {
				return nil, err
			}
			local, err := winfs.PreparePermanentDelete(ctx, t.Identity.FinalPath, localDeleteIdentity(t))
			if err != nil {
				return nil, err
			}
			p.local = local
		} else if err := p.check(ctx); err != nil {
			return nil, err
		}
	} else {
		local, err := winfs.PreparePermanentDelete(ctx, t.CleanPath, t.Identity)
		if err != nil {
			return nil, err
		}
		p.local = local
	}
	return p, nil
}

func (p *stagedDelete) check(ctx context.Context) error {
	if p.local != nil {
		return p.local.Check(ctx)
	}
	_, err := runDeleteHelper(ctx, p.item.WSLDistro, "check", p.unix, p.item.Identity.UnixDevIno)
	return err
}

func (p *stagedDelete) stage(ctx context.Context) error {
	if p.local != nil {
		err := p.local.Stage()
		if err == nil && p.item.IsWSLUNC {
			p.unix = path.Join(path.Dir(p.unix), filepath.Base(p.local.Path()))
		}
		return err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	name := ".agentdeck_del_" + hex.EncodeToString(nonce[:])
	_, err := runDeleteHelper(ctx, p.item.WSLDistro, "rename", p.unix, p.item.Identity.UnixDevIno, name)
	if err == nil {
		p.unix = path.Join(path.Dir(p.unix), name)
	}
	return err
}

func (p *stagedDelete) location() string {
	if p.local != nil && !p.item.IsWSLUNC {
		return p.local.Path()
	}
	return filepath.Join(filepath.Dir(p.item.CleanPath), path.Base(p.unix))
}

func (p *stagedDelete) rollback() error {
	if p.local != nil {
		return p.local.Rollback()
	}
	if p.unix == p.item.WSLUnixPath {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := runDeleteHelper(ctx, p.item.WSLDistro, "rename", p.unix, p.item.Identity.UnixDevIno, path.Base(p.item.WSLUnixPath))
	if err == nil {
		p.unix = p.item.WSLUnixPath
	}
	return err
}

func (p *stagedDelete) purge(ctx context.Context) error {
	if p.local != nil {
		return p.local.Purge(ctx)
	}
	_, err := runDeleteHelper(ctx, p.item.WSLDistro, "purge", p.unix, p.item.Identity.UnixDevIno)
	return err
}

func (p *stagedDelete) close() {
	if p.local != nil {
		p.local.Close()
	}
}

func recycleDeleteTarget(t deleteTargetEntry) error {
	return winfs.RecycleVerified(t.diskPath(), localDeleteIdentity(t))
}

func localDeleteIdentity(t deleteTargetEntry) winfs.PathIdentity {
	id := t.Identity
	if t.IsWSLUNC {
		id.IsWSL = false
		id.WSLDistro, id.UnixDevIno, id.WSLUnixPath = "", "", ""
	}
	return id
}
