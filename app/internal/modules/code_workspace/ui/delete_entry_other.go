//go:build !windows

package ui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"

	"agent_deck/internal/kit/winfs"
)

func captureWSLPathIdentityOS(_ context.Context, _, unixPath string) (winfs.PathIdentity, error) {
	return winfs.CapturePathIdentity(unixPath)
}

type stagedDelete struct {
	item    deleteTargetEntry
	unix    string
	current string
}

func prepareStagedDelete(ctx context.Context, t deleteTargetEntry) (*stagedDelete, error) {
	p := &stagedDelete{item: t, current: t.CleanPath}
	if err := p.check(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *stagedDelete) check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return winfs.VerifyPathIdentity(p.current, p.item.Identity)
}
func (p *stagedDelete) stage(ctx context.Context) error {
	if err := p.check(ctx); err != nil {
		return err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	dst := filepath.Join(filepath.Dir(p.current), ".agentdeck_del_"+hex.EncodeToString(nonce[:]))
	if err := os.Rename(p.current, dst); err != nil {
		return err
	}
	p.current = dst
	return nil
}
func (p *stagedDelete) location() string { return p.current }
func (p *stagedDelete) rollback() error {
	if p.current == p.item.CleanPath {
		return nil
	}
	if err := p.check(context.Background()); err != nil {
		return err
	}
	if _, err := os.Lstat(p.item.CleanPath); !os.IsNotExist(err) {
		return winfs.ErrTargetIdentityChanged
	}
	return os.Rename(p.current, p.item.CleanPath)
}
func (p *stagedDelete) purge(ctx context.Context) error {
	return winfs.DeleteDirectoryAtomicPermanent(ctx, p.current, p.item.Identity, nil)
}
func (p *stagedDelete) close()                      {}
func recycleDeleteTarget(t deleteTargetEntry) error { return winfs.ErrUnsupportedRecyclePath }
