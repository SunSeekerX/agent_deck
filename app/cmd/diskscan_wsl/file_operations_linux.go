package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"agent_deck/internal/modules/disk_lens/wslfile"
	"golang.org/x/sys/unix"
)

var errIdentity = errors.New("cannot verify identity")

// The parent keeps stdin open until completion. EOF also cancels work if the host exits.
func runFileOperations(remove bool) error {
	var items []wslfile.Item
	if err := json.NewDecoder(os.Stdin).Decode(&items); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { var b [1]byte; _, _ = os.Stdin.Read(b[:]); cancel() }()
	out := json.NewEncoder(os.Stdout)
	for i, it := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		res := wslfile.Result{Index: i}
		err := processFile(ctx, it, remove, &res)
		if err != nil {
			res.Mismatch = errors.Is(err, errIdentity)
			res.Error = err.Error()
		}
		if err := out.Encode(&res); err != nil {
			return err
		}
	}
	return nil
}

func statIdentity(fd int, name string) (wslfile.Identity, error) {
	var st unix.Statx_t
	const fields = unix.STATX_TYPE | unix.STATX_INO | unix.STATX_BTIME
	flags := unix.AT_SYMLINK_NOFOLLOW
	if name == "" {
		flags |= unix.AT_EMPTY_PATH
	}
	if err := unix.Statx(fd, name, flags, fields, &st); err != nil {
		return wslfile.Identity{}, err
	}
	if st.Mask&fields != fields || st.Ino == 0 || (st.Btime.Sec == 0 && st.Btime.Nsec == 0) {
		return wslfile.Identity{}, errIdentity
	}
	return wslfile.Identity{Device: unix.Mkdev(st.Dev_major, st.Dev_minor), Inode: st.Ino, BirthSec: st.Btime.Sec, BirthNS: st.Btime.Nsec, Kind: st.Mode & unix.S_IFMT}, nil
}

func processFile(ctx context.Context, it wslfile.Item, remove bool, res *wslfile.Result) error {
	p := string(it.Path)
	if !strings.HasPrefix(p, "/") || p == "/" || p != path.Clean(p) {
		return errIdentity
	}
	dir, name := path.Dir(p), path.Base(p)
	parent, err := unix.Openat2(unix.AT_FDCWD, dir, &unix.OpenHow{Flags: unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err == unix.ENOENT {
		res.Missing = true
		return nil
	}
	if err != nil {
		return err
	}
	defer unix.Close(parent)
	h, err := unix.Openat2(parent, name, &unix.OpenHow{Flags: unix.O_PATH | unix.O_NOFOLLOW | unix.O_CLOEXEC, Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_XDEV})
	if err == unix.ENOENT {
		res.Missing = true
		return nil
	}
	if err != nil {
		return err
	}
	defer unix.Close(h)
	id, err := statIdentity(h, "")
	if err != nil {
		return err
	}
	res.Identity = id
	if !remove {
		return nil
	}
	if it.Expected == nil || *it.Expected != id {
		return errIdentity
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	res.Started = true
	if id.Kind == unix.S_IFDIR {
		if err := emptyDirectory(ctx, h, res); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var st unix.Stat_t
	if err := unix.Fstat(h, &st); err != nil {
		return err
	}
	// Linux has no unlink-by-fd. Claim only the final name without overwriting anything,
	// then compare it to the still-pinned inode before removing a file or empty directory.
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := ".agent_deck_delete_" + hex.EncodeToString(nonce[:])
	if err := unix.Renameat2(parent, name, parent, tmp, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	moved, err := statIdentity(parent, tmp)
	if err != nil || moved != id {
		err = errIdentity
	} else {
		flags := 0
		if id.Kind == unix.S_IFDIR {
			flags = unix.AT_REMOVEDIR
		}
		err = unix.Unlinkat(parent, tmp, flags)
	}
	if err != nil {
		if restoreErr := unix.Renameat2(parent, tmp, parent, name, unix.RENAME_NOREPLACE); restoreErr != nil {
			return fmt.Errorf("item preserved at %q: %v (restore: %v)", path.Join(dir, tmp), err, restoreErr)
		}
		return err
	}
	recordRemoval(&st, res)
	res.Removed = true
	return nil
}

func recordRemoval(st *unix.Stat_t, res *wslfile.Result) {
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		res.Dirs++
		return
	}
	res.Files++
	if st.Nlink == 1 {
		res.Freed += st.Blocks * 512
	}
}

// Descend only through descriptors of real directories on the same mount.
func emptyDirectory(ctx context.Context, h int, res *wslfile.Result) error {
	fd, err := unix.Openat(h, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	dir := os.NewFile(uintptr(fd), "directory")
	defer dir.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		names, readErr := dir.Readdirnames(128)
		for _, name := range names {
			if err := ctx.Err(); err != nil {
				return err
			}
			var st unix.Stat_t
			err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
			if err == unix.ENOENT {
				continue
			}
			if err != nil {
				return err
			}
			flags := 0
			if st.Mode&unix.S_IFMT == unix.S_IFDIR {
				child, err := unix.Openat2(fd, name, &unix.OpenHow{Flags: unix.O_PATH | unix.O_NOFOLLOW | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_XDEV})
				if err != nil {
					return err
				}
				err = emptyDirectory(ctx, child, res)
				unix.Close(child)
				if err != nil {
					return err
				}
				flags = unix.AT_REMOVEDIR
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := unix.Unlinkat(fd, name, flags); err != nil {
				if err == unix.ENOENT {
					continue
				}
				return err
			}
			recordRemoval(&st, res)
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}
