//go:build windows

package disklens

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/modules/disk_lens/wslfile"
	"agent_deck/internal/modules/disk_lens/wslhelper"
)

// Run the same signed-by-content helper for inspection and removal. No caller-controlled
// names on the command line. The temporary executable is unlinked before processing any request.
func runWSLFileOperation(ctx context.Context, distro, op string, items []wslfile.Item, onResult func(wslfile.Result)) error {
	if len(items) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(distro) == "" {
		return errors.New("missing WSL distro name")
	}
	elf, _, err := wslhelper.LinuxAMD64Binary()
	if err != nil {
		return err
	}
	const launch = `set -eu
umask 077
dir=$(mktemp -d /tmp/agent_deck_disk.XXXXXXXX)
trap 'rm -f -- "$dir/helper"; rmdir -- "$dir"' EXIT
head -c "$1" > "$dir/helper"
chmod 700 "$dir/helper"
exec 3<"$dir/helper"
test "$(sha256sum < /proc/self/fd/3 | cut -d ' ' -f 1)" = "$2"
rm -- "$dir/helper"
rmdir -- "$dir"
trap - EXIT
exec /proc/self/fd/3 "$3"`
	cmd := exec.CommandContext(ctx, "wsl.exe", "-d", distro, "-e", "sh", "-c", launch, "_", strconv.Itoa(len(elf)), fmt.Sprintf("%x", sha256.Sum256(elf)), op)
	hideWinConsole(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer in.Close()
	// Closing stdin tells the helper to stop before the next entry. Allow a short
	// grace period for a current claim to be resolved, then bound a hung launcher.
	cmd.Cancel = in.Close
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer out.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	if _, err = io.Copy(in, bytes.NewReader(elf)); err == nil {
		err = json.NewEncoder(in).Encode(items)
	}
	dec := json.NewDecoder(out)
	for i := 0; err == nil && i < len(items); i++ {
		var r wslfile.Result
		if err = dec.Decode(&r); err != nil {
			break
		}
		if r.Index != i {
			err = errors.New("invalid WSL file response")
			break
		}
		onResult(r)
	}
	if err != nil {
		in.Close()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if waitErr != nil {
		return fmt.Errorf("WSL file operation: %w (%s)", waitErr, strings.TrimSpace(stderr.String()))
	}
	return err
}

func captureWSLIdentities(ctx context.Context, target ScanTarget, paths []string) []*DeleteTargetIdentity {
	out := make([]*DeleteTargetIdentity, len(paths))
	requests := make([]wslfile.Item, len(paths))
	for i, p := range paths {
		requests[i].Path = []byte(p)
		out[i] = &DeleteTargetIdentity{IsWSL: true, CaptureErr: true}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err := runWSLFileOperation(ctx, target.Distro, "-inspect", requests, func(r wslfile.Result) {
		id := r.Identity
		if r.Error != "" {
			return
		}
		if r.Missing {
			out[r.Index] = &DeleteTargetIdentity{Missing: true, IsWSL: true}
			return
		}
		if id.Inode == 0 || id.BirthSec == 0 && id.BirthNS == 0 {
			return
		}
		out[r.Index] = &DeleteTargetIdentity{Valid: true, IsWSL: true, WSLDevice: id.Device, WSLInode: id.Inode, WSLBirthSec: id.BirthSec, WSLBirthNS: id.BirthNS, WSLKind: id.Kind, IsDir: id.Kind == 0040000, IsReparse: id.Kind == 0120000}
	})
	if err != nil {
		for i := range out {
			out[i] = &DeleteTargetIdentity{IsWSL: true, CaptureErr: true}
		}
	}
	return out
}

func deleteWSLTargetsBatch(ctx context.Context, target ScanTarget, paths []string, expected []*DeleteTargetIdentity, requireIdentity bool, results []DeleteItemResult, tracker *deleteProgressTracker) {
	var initial []*DeleteTargetIdentity
	if !requireIdentity && (len(expected) < len(paths) || len(expected) == 1 && expected[0] == nil) {
		initial = captureWSLIdentities(ctx, target, paths)
	}
	requests := make([]wslfile.Item, 0, len(paths))
	indices := make([]int, 0, len(paths))
	for i, p := range paths {
		if err := ctx.Err(); err != nil {
			results[i].Err = err
			continue
		}
		if IsProtectedPath(p, true) || !path.IsAbs(p) || p != path.Clean(p) {
			results[i].Err = ErrProtectedSystemPath
			tracker.markItemDoneOnce(i)
			continue
		}
		var id *DeleteTargetIdentity
		if i < len(expected) {
			id = expected[i]
		}
		if id == nil && i < len(initial) {
			id = initial[i]
		}
		if id == nil || !id.IsWSL || id.CaptureErr || (!id.Valid && !id.Missing) || (id.Valid && (id.WSLInode == 0 || id.WSLBirthSec == 0 && id.WSLBirthNS == 0)) {
			results[i].Err = &os.PathError{Op: "verify", Path: p, Err: ErrTargetIdentityMismatch}
			tracker.markItemDoneOnce(i)
			continue
		}
		req := wslfile.Item{Path: []byte(p)}
		if id.Valid {
			req.Expected = &wslfile.Identity{Device: id.WSLDevice, Inode: id.WSLInode, BirthSec: id.WSLBirthSec, BirthNS: id.WSLBirthNS, Kind: id.WSLKind}
		}
		requests = append(requests, req)
		indices = append(indices, i)
	}
	next := 0
	err := runWSLFileOperation(ctx, target.Distro, "-remove", requests, func(r wslfile.Result) {
		idx := indices[r.Index]
		p := paths[idx]
		v := DeleteItemResult{Started: r.Started, Removed: r.Removed || r.Missing, DeletedDirs: r.Dirs, DeletedFiles: r.Files, FreedBytes: r.Freed}
		switch {
		case r.Mismatch:
			v.Err = &os.PathError{Op: "verify", Path: p, Err: ErrTargetIdentityMismatch}
		case !v.Removed && ctx.Err() != nil:
			v.Err = ctx.Err()
		case r.Error != "":
			v.Err = &os.PathError{Op: "remove", Path: p, Err: errors.New(r.Error)}
		case !v.Removed:
			v.Err = ErrTargetIdentityMismatch
		}
		results[idx] = v
		tracker.filesDeleted.Add(r.Files)
		tracker.dirsDeleted.Add(r.Dirs)
		tracker.bytesFreed.Add(r.Freed)
		tracker.markItemDoneOnce(idx)
		next++
		if next < len(indices) {
			tracker.setCurrentPath(paths[indices[next]])
		}
	})
	if err != nil {
		for j := next; j < len(indices); j++ {
			results[indices[j]] = DeleteItemResult{Err: err, Started: j == next}
		}
	}
}
