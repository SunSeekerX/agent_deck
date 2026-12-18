package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/klauspost/compress/zstd"
)

const (
	deltaMagic    = "agent_deck_delta_v1\n"
	maxDeltaIndex = 16 << 20
	maxDiffFile   = 320 << 20 // 支持 180MB+ 静态链接 Go 主程序做 bsdiff
)

var (
	errDamagedDelta = errors.New("damaged delta archive")
	errDeltaTooLong = errors.New("delta output exceeded declared size")
)

type deltaIndex struct {
	From    string       `json:"from"`
	Version string       `json:"version"`
	Entries []deltaEntry `json:"entries"`
}

type deltaEntry struct {
	Path   string `json:"path"`
	Dir    bool   `json:"dir,omitempty"`
	Mode   uint32 `json:"mode,omitempty"`
	Size   int64  `json:"size,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	// From 为空表示 Data 是完整的 zstd 压缩文件；From 非空且 Data==0 表示从旧目录直接复用；From 非空且 Data>0 表示对旧文件打 bsdiff 补丁。
	From string `json:"from,omitempty"`
	Data int64  `json:"data,omitempty"`
}

// isExcludedFromManagedPackage 保证增量包与热替换绝不包含用户数据或运行状态目录。
func isExcludedFromManagedPackage(relSlash string) bool {
	clean := strings.TrimPrefix(strings.TrimSpace(relSlash), "./")
	if clean == "" || clean == "." {
		return true
	}
	top := clean
	if idx := strings.IndexByte(clean, '/'); idx >= 0 {
		top = clean[:idx]
	}
	lowerTop := strings.ToLower(top)
	switch lowerTop {
	case "data", "portable.flag", managedFilesManifestName, updatePreviousDirName:
		return true
	}
	if strings.HasPrefix(lowerTop, ".upgrade_rollback_") || strings.HasPrefix(lowerTop, ".update_previous") {
		return true
	}
	return false
}

// WriteDelta 生成将 oldDir (fromVer) 增量升级为 newDir (toVer) 的文件级 bsdiff+zstd 补丁流。
func WriteDelta(w io.Writer, fromVer, toVer, oldDir, newDir string) error {
	fromNorm := strings.TrimPrefix(strings.TrimSpace(fromVer), "v")
	toNorm := strings.TrimPrefix(strings.TrimSpace(toVer), "v")
	if fromNorm == "" || toNorm == "" {
		return errors.New("from/to version required for delta generation")
	}

	type oldMeta struct {
		sha  string
		size int64
	}
	oldFiles := map[string]oldMeta{}
	oldBySHA := map[string]string{}
	if err := filepath.WalkDir(oldDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == oldDir {
			return nil
		}
		rel, err := filepath.Rel(oldDir, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if isExcludedFromManagedPackage(relSlash) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		sum, size, err := fileSHA256AndSize(p)
		if err != nil {
			return err
		}
		oldFiles[relSlash] = oldMeta{sha: sum, size: size}
		if _, exists := oldBySHA[sum]; !exists {
			oldBySHA[sum] = relSlash
		}
		return nil
	}); err != nil {
		return err
	}

	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBetterCompression))
	if err != nil {
		return err
	}
	defer enc.Close()

	var relPaths []string
	if err := filepath.WalkDir(newDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == newDir {
			return nil
		}
		rel, err := filepath.Rel(newDir, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if isExcludedFromManagedPackage(relSlash) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		relPaths = append(relPaths, relSlash)
		return nil
	}); err != nil {
		return err
	}
	sort.Strings(relPaths)

	index := deltaIndex{From: fromNorm, Version: toNorm}
	var blobs [][]byte

	for _, relSlash := range relPaths {
		fullPath := filepath.Join(newDir, filepath.FromSlash(relSlash))
		info, err := os.Lstat(fullPath)
		if err != nil {
			return err
		}
		if info.IsDir() {
			index.Entries = append(index.Entries, deltaEntry{Path: relSlash, Dir: true})
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		newBytes, err := os.ReadFile(fullPath)
		if err != nil {
			return err
		}
		sumArr := sha256.Sum256(newBytes)
		sumHex := hex.EncodeToString(sumArr[:])
		entry := deltaEntry{
			Path:   relSlash,
			Mode:   uint32(info.Mode().Perm()),
			Size:   int64(len(newBytes)),
			SHA256: sumHex,
		}

		if om, ok := oldFiles[relSlash]; ok && om.sha == sumHex {
			entry.From = relSlash
		} else if movedFrom, ok := oldBySHA[sumHex]; ok {
			entry.From = movedFrom
		} else {
			wholeZ := enc.EncodeAll(newBytes, nil)
			chosen := wholeZ
			if om, ok := oldFiles[relSlash]; ok && om.size > 0 && om.size <= maxDiffFile && len(newBytes) <= maxDiffFile {
				oldBytes, rerr := os.ReadFile(filepath.Join(oldDir, filepath.FromSlash(relSlash)))
				if rerr == nil {
					if patch, perr := BinaryDiff(oldBytes, newBytes); perr == nil && len(patch) < len(chosen) {
						entry.From = relSlash
						chosen = patch
					}
				}
			}
			entry.Data = int64(len(chosen))
			blobs = append(blobs, chosen)
		}
		index.Entries = append(index.Entries, entry)
	}

	idxJSON, err := json.Marshal(index)
	if err != nil {
		return err
	}
	idxZ := enc.EncodeAll(idxJSON, nil)
	head := binary.AppendUvarint([]byte(deltaMagic), uint64(len(idxZ)))
	if _, err := w.Write(head); err != nil {
		return err
	}
	if _, err := w.Write(idxZ); err != nil {
		return err
	}
	for _, b := range blobs {
		if _, err := w.Write(b); err != nil {
			return err
		}
	}
	return nil
}

// ApplyDelta 将增量补丁应用到 oldDir 并在全新目录 newDir 中还原目标版本全部文件，逐文件强制校验长度与 SHA256。
func ApplyDelta(r io.ReaderAt, size int64, fromVer, toVer, oldDir, newDir string) error {
	return ApplyDeltaContext(context.Background(), r, size, fromVer, toVer, oldDir, newDir)
}

// ApplyDeltaContext 支持取消感知的增量补丁还原，在每个文件处理前响应 ctx.Done()。
func ApplyDeltaContext(ctx context.Context, r io.ReaderAt, size int64, fromVer, toVer, oldDir, newDir string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	fromNorm := strings.TrimPrefix(strings.TrimSpace(fromVer), "v")
	toNorm := strings.TrimPrefix(strings.TrimSpace(toVer), "v")

	var head [len(deltaMagic) + binary.MaxVarintLen64]byte
	n, _ := r.ReadAt(head[:min(size, int64(len(head)))], 0)
	if !bytes.HasPrefix(head[:n], []byte(deltaMagic)) {
		return errors.New("not a valid agent_deck delta archive")
	}
	var idxLen uint64
	k, ok := readUvarints(head[len(deltaMagic):n], &idxLen)
	start := int64(len(deltaMagic)) + k
	if !ok || idxLen > uint64(size-start) {
		return errDamagedDelta
	}

	idxDec, err := zstd.NewReader(io.NewSectionReader(r, start, int64(idxLen)))
	if err != nil {
		return errDamagedDelta
	}
	idxJSON, err := io.ReadAll(io.LimitReader(idxDec, maxDeltaIndex+1))
	idxDec.Close()
	if err != nil || len(idxJSON) > maxDeltaIndex {
		return errDamagedDelta
	}

	var index deltaIndex
	if err := json.Unmarshal(idxJSON, &index); err != nil {
		return errDamagedDelta
	}
	if index.From != fromNorm || index.Version != toNorm {
		return fmt.Errorf("delta version mismatch: patch is v%s->v%s, want v%s->v%s", index.From, index.Version, fromNorm, toNorm)
	}

	offset := start + int64(idxLen)
	seen := make(map[string]bool, len(index.Entries))
	for _, e := range index.Entries {
		if !fs.ValidPath(e.Path) || e.Path == "." || seen[e.Path] || isExcludedFromManagedPackage(e.Path) ||
			e.Size < 0 || e.Data < 0 || e.Data > size-offset {
			return errDamagedDelta
		}
		if e.Dir {
			if e.Size != 0 || e.Data != 0 || e.From != "" {
				return errDamagedDelta
			}
		} else {
			if !isValidSHA256Hex(normalizeSHA256(e.SHA256)) {
				return errDamagedDelta
			}
			if e.From != "" && (!fs.ValidPath(e.From) || isExcludedFromManagedPackage(e.From)) {
				return errDamagedDelta
			}
			if e.From == "" && e.Data == 0 && e.Size > 0 {
				return errDamagedDelta
			}
		}
		seen[e.Path] = true
		offset += e.Data
	}
	if offset != size {
		return errDamagedDelta
	}

	if err := os.MkdirAll(newDir, 0o755); err != nil {
		return err
	}
	oldRoot, err := os.OpenRoot(oldDir)
	if err != nil {
		return err
	}
	defer oldRoot.Close()
	newRoot, err := os.OpenRoot(newDir)
	if err != nil {
		return err
	}
	defer newRoot.Close()

	offset = start + int64(idxLen)
	for _, e := range index.Entries {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		relOS := filepath.FromSlash(e.Path)
		if dir := filepath.Dir(relOS); dir != "." {
			if err := newRoot.MkdirAll(dir, 0o755); err != nil {
				return err
			}
		}
		if e.Dir {
			if err := newRoot.MkdirAll(relOS, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := applyDeltaFile(e, io.NewSectionReader(r, offset, e.Data), oldRoot, newRoot); err != nil {
			return err
		}
		offset += e.Data
	}
	return nil
}

func applyDeltaFile(e deltaEntry, data *io.SectionReader, oldRoot, newRoot *os.Root) error {
	perm := fs.FileMode(e.Mode).Perm()
	if perm == 0 {
		perm = 0o644
	}
	f, err := newRoot.OpenFile(filepath.FromSlash(e.Path), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm|0o200)
	if err != nil {
		return err
	}
	defer f.Close()

	h := sha256.New()
	out := &deltaLimitWriter{w: io.MultiWriter(f, h), remaining: e.Size}

	switch {
	case e.From == "":
		if e.Data > 0 {
			dec, derr := zstd.NewReader(data)
			if derr != nil {
				return errDamagedDelta
			}
			_, err = io.Copy(out, dec)
			dec.Close()
		}
	default:
		src, oerr := oldRoot.Open(filepath.FromSlash(e.From))
		if oerr != nil {
			return oerr
		}
		info, serr := src.Stat()
		if serr != nil {
			_ = src.Close()
			return serr
		}
		if !info.Mode().IsRegular() {
			_ = src.Close()
			return fmt.Errorf("delta source %s is not a regular file", e.From)
		}
		if e.Data == 0 {
			_, err = io.Copy(out, src)
		} else {
			err = BinaryPatch(out, e.Size, src, info.Size(), data, e.Data)
		}
		_ = src.Close()
	}
	if err == nil {
		err = f.Close()
	}
	if err != nil {
		return fmt.Errorf("delta apply %s failed: %w", e.Path, err)
	}
	if out.remaining != 0 || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), e.SHA256) {
		return fmt.Errorf("delta verification mismatch for %s", e.Path)
	}
	return nil
}

type deltaLimitWriter struct {
	w         io.Writer
	remaining int64
}

func (l *deltaLimitWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > l.remaining {
		return 0, errDeltaTooLong
	}
	n, err := l.w.Write(p)
	l.remaining -= int64(n)
	return n, err
}

func fileSHA256AndSize(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
