package sftpdrv

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	sshcore "agent_deck/internal/drivers/ssh"
	"github.com/google/uuid"
	"github.com/pkg/sftp"
)

// stageRemotePrefix copies the existing prefix to a sibling temporary file before resuming.
func stageRemotePrefix(ctx context.Context, lease *sshcore.Lease, cli *sftp.Client, source, staged string, size int64) (*sftp.File, error) {
	if size < 0 {
		return nil, fmt.Errorf("invalid resume offset %d", size)
	}
	if lease != nil && !strings.ContainsAny(source+staged, "\r\n\x00") {
		const script = `sh -c 'IFS= read -r S; IFS= read -r D; IFS= read -r N; case "$S" in "~") S="$HOME" ;; "~/"*) S="$HOME/${S#\~/}" ;; esac; case "$D" in "~") D="$HOME" ;; "~/"*) D="$HOME/${D#\~/}" ;; esac; head -c "$N" -- "$S" > "$D" && printf "__PREFIX_STAGED__\n"'`
		out, err := runPOSIXExecWithStdin(ctx, lease, script, source+"\n"+staged+"\n"+strconv.FormatInt(size, 10)+"\n", 45*time.Second)
		if err == nil && strings.TrimSpace(out) == "__PREFIX_STAGED__" {
			if info, err := cli.Stat(staged); err == nil && !info.IsDir() && info.Size() == size {
				file, err := cli.OpenFile(staged, os.O_WRONLY)
				if err == nil {
					if _, err = file.Seek(size, io.SeekStart); err == nil {
						return file, nil
					}
					_ = file.Close()
				}
			}
		}
		if err := ctx.Err(); err != nil {
			_ = cli.Remove(staged)
			return nil, err
		}
	}

	src, err := cli.Open(source)
	if err != nil {
		_ = cli.Remove(staged)
		return nil, err
	}
	defer func() { _ = src.Close() }()
	dst, err := cli.Create(staged)
	if err != nil {
		return nil, err
	}
	reader := &io.LimitedReader{R: src, N: size}
	if err := copyStreamWithContext(ctx, dst, reader, nil); err != nil || reader.N != 0 {
		_ = dst.Close()
		_ = cli.Remove(staged)
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return dst, nil
}

func remoteUploadTempPath(target string) string {
	return path.Join(path.Dir(target), ".agentdeck.upload."+uuid.NewString()+".tmp")
}
