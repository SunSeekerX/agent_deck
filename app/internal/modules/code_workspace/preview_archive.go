package codews

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bodgit/sevenzip"
	"github.com/klauspost/compress/zstd"
	"github.com/nwaples/rardecode/v2"
)

const (
	DefaultArchiveMaxEntries     = 10000
	MaxArchiveInlinePreviewBytes = 4 << 20  // 4 MiB safety cap for inline preview of a single entry
	maxArchiveDirectoryReadBytes = 32 << 20 // 32 MiB ceiling on ZIP/7Z central directory & header parsing
	maxZipCentralDirEntries      = 250_000
)

var (
	// ErrArchiveDirectoryTooLarge reports that an archive's central directory or header exceeds the bounded memory budget.
	ErrArchiveDirectoryTooLarge = errors.New("archive directory exceeds safety limit")
	// ErrArchiveModifiedOnDisk reports that the archive file on disk changed since its directory snapshot was loaded.
	ErrArchiveModifiedOnDisk = errors.New("archive file was modified on disk")
)

// ArchiveSnapshotStamp records the file size and modification timestamp of an archive snapshot
// so subsequent entry reads detect rebuilt/replaced archives instead of reading a mismatched index.
type ArchiveSnapshotStamp struct {
	Size    int64
	ModTime time.Time
	file    os.FileInfo
}

func (s ArchiveSnapshotStamp) validate(info os.FileInfo) error {
	if s.file != nil && !os.SameFile(s.file, info) {
		return ErrArchiveModifiedOnDisk
	}
	if s.Size > 0 && info.Size() != s.Size {
		return ErrArchiveModifiedOnDisk
	}
	if !s.ModTime.IsZero() && !info.ModTime().Equal(s.ModTime) {
		return ErrArchiveModifiedOnDisk
	}
	return nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (cr *ctxReader) Read(p []byte) (int, error) {
	if err := cr.ctx.Err(); err != nil {
		return 0, err
	}
	return cr.r.Read(p)
}

type ctxReadSeeker struct {
	ctx context.Context
	rs  io.ReadSeeker
}

func (crs *ctxReadSeeker) Read(p []byte) (int, error) {
	if err := crs.ctx.Err(); err != nil {
		return 0, err
	}
	return crs.rs.Read(p)
}

func (crs *ctxReadSeeker) Seek(offset int64, whence int) (int64, error) {
	if err := crs.ctx.Err(); err != nil {
		return 0, err
	}
	return crs.rs.Seek(offset, whence)
}

type boundedCtxReaderAt struct {
	ctx     context.Context
	r       io.ReaderAt
	mu      sync.Mutex
	enforce bool
	rem     int64
}

func (bra *boundedCtxReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if err := bra.ctx.Err(); err != nil {
		return 0, err
	}
	bra.mu.Lock()
	if bra.enforce {
		if int64(len(p)) > bra.rem {
			bra.mu.Unlock()
			return 0, ErrArchiveDirectoryTooLarge
		}
		bra.rem -= int64(len(p))
	}
	bra.mu.Unlock()
	return bra.r.ReadAt(p, off)
}

func (bra *boundedCtxReaderAt) disableBudget() {
	bra.mu.Lock()
	bra.enforce = false
	bra.mu.Unlock()
}

var zipArchiveExts = map[string]string{
	".zip":   "ZIP",
	".jar":   "JAR",
	".war":   "WAR",
	".ear":   "EAR",
	".vsix":  "VSIX",
	".nupkg": "NuPkg",
	".whl":   "Wheel",
	".apk":   "APK",
	".ipa":   "IPA",
	".epub":  "EPUB",
	".docx":  "DOCX",
	".xlsx":  "XLSX",
	".pptx":  "PPTX",
	".xpi":   "XPI",
}

// IsArchivePreviewExt reports whether path is an archive format inspectable without extraction.
func IsArchivePreviewExt(p string) bool {
	return archiveKindForPath(p) != ""
}

func archiveKindForPath(p string) string {
	low := strings.ToLower(strings.TrimSpace(p))
	if low == "" {
		return ""
	}
	switch {
	case strings.HasSuffix(low, ".tar.gz"), strings.HasSuffix(low, ".tgz"):
		return "TAR.GZ"
	case strings.HasSuffix(low, ".tar.zst"), strings.HasSuffix(low, ".tzst"):
		return "TAR.ZST"
	case strings.HasSuffix(low, ".tar.bz2"), strings.HasSuffix(low, ".tbz2"):
		return "TAR.BZ2"
	case strings.HasSuffix(low, ".tar"):
		return "TAR"
	case strings.HasSuffix(low, ".7z"):
		return "7Z"
	case strings.HasSuffix(low, ".rar"):
		return "RAR"
	}
	if fmtName, ok := zipArchiveExts[strings.ToLower(filepath.Ext(low))]; ok {
		return fmtName
	}
	return ""
}

// ArchiveEntry describes a single file or directory inside an archive.
// Index stores the 0-based raw archive position so duplicate or normalized-colliding paths open the exact entry.
type ArchiveEntry struct {
	Index          int
	Path           string
	RawName        string
	Name           string
	IsDir          bool
	Size           int64
	CompressedSize int64
	ModTime        time.Time
}

// ArchivePreview holds bounded archive directory metadata.
type ArchivePreview struct {
	Format         string
	Entries        []ArchiveEntry
	FileCount      int
	DirCount       int
	TotalSize      int64
	CompressedSize int64
	Truncated      bool
	SourceSize     int64
	SourceModTime  time.Time
	sourceInfo     os.FileInfo
}

// Stamp returns the on-disk snapshot identity captured when this archive directory was read.
func (p ArchivePreview) Stamp() ArchiveSnapshotStamp {
	return ArchiveSnapshotStamp{Size: p.SourceSize, ModTime: p.SourceModTime, file: p.sourceInfo}
}

// ReadArchivePreview lists up to maxEntries in ZIP, TAR (+gz/zst/bz2), 7Z, or RAR archives without extracting to disk.
func ReadArchivePreview(absPath string, maxEntries int) (ArchivePreview, error) {
	return ReadArchivePreviewContext(context.Background(), absPath, maxEntries)
}

// ReadArchivePreviewContext lists up to maxEntries in an archive with hard stop at maxEntries and context cancellation.
func ReadArchivePreviewContext(ctx context.Context, absPath string, maxEntries int) (ArchivePreview, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if maxEntries <= 0 {
		maxEntries = DefaultArchiveMaxEntries
	}
	kind := archiveKindForPath(absPath)
	if kind == "" {
		return ArchivePreview{}, fmt.Errorf("unsupported archive format: %s", filepath.Base(absPath))
	}
	var (
		prev ArchivePreview
		err  error
	)
	switch kind {
	case "TAR", "TAR.GZ", "TAR.ZST", "TAR.BZ2":
		prev, err = readTarArchivePreview(ctx, absPath, kind, maxEntries)
	case "7Z":
		prev, err = readSevenZipPreview(ctx, absPath, maxEntries)
	case "RAR":
		prev, err = readRarArchivePreview(ctx, absPath, maxEntries)
	default:
		prev, err = readZipArchivePreview(ctx, absPath, kind, maxEntries)
	}
	if err != nil {
		return ArchivePreview{}, err
	}
	sort.SliceStable(prev.Entries, func(i, j int) bool {
		if prev.Entries[i].IsDir != prev.Entries[j].IsDir {
			return prev.Entries[i].IsDir
		}
		li, lj := strings.ToLower(prev.Entries[i].Path), strings.ToLower(prev.Entries[j].Path)
		if li != lj {
			return li < lj
		}
		return prev.Entries[i].Index < prev.Entries[j].Index
	})
	return prev, nil
}

func validateZipCentralDirBounds(r io.ReaderAt, fileSize int64) error {
	if fileSize < 22 {
		return nil
	}
	const maxEOCDSearch = 65535 + 22
	readLen := min(fileSize, int64(maxEOCDSearch))
	tail := make([]byte, readLen)
	n, err := r.ReadAt(tail, fileSize-readLen)
	if err != nil && err != io.EOF {
		return err
	}
	tail = tail[:n]
	for pos := len(tail) - 22; pos >= 0; pos-- {
		if tail[pos] != 'P' || tail[pos+1] != 'K' || tail[pos+2] != 0x05 || tail[pos+3] != 0x06 {
			continue
		}
		commentLen := int(binary.LittleEndian.Uint16(tail[pos+20 : pos+22]))
		if pos+22+commentLen != len(tail) {
			continue
		}
		entries16 := binary.LittleEndian.Uint16(tail[pos+10 : pos+12])
		cdSize32 := binary.LittleEndian.Uint32(tail[pos+12 : pos+16])
		if cdSize32 != 0xFFFFFFFF && int64(cdSize32) > maxArchiveDirectoryReadBytes {
			return ErrArchiveDirectoryTooLarge
		}
		if (entries16 == 0xFFFF || cdSize32 == 0xFFFFFFFF) && pos >= 20 &&
			tail[pos-20] == 'P' && tail[pos-19] == 'K' && tail[pos-18] == 0x06 && tail[pos-17] == 0x07 {
			z64Off := int64(binary.LittleEndian.Uint64(tail[pos-12 : pos-4]))
			if z64Off >= 0 && z64Off+56 <= fileSize {
				var z64 [56]byte
				if zn, zerr := r.ReadAt(z64[:], z64Off); (zerr == nil || zerr == io.EOF) && zn == 56 &&
					z64[0] == 'P' && z64[1] == 'K' && z64[2] == 0x06 && z64[3] == 0x06 {
					entries64 := binary.LittleEndian.Uint64(z64[32:40])
					cdSize64 := binary.LittleEndian.Uint64(z64[40:48])
					if entries64 > maxZipCentralDirEntries || cdSize64 > maxArchiveDirectoryReadBytes {
						return ErrArchiveDirectoryTooLarge
					}
				}
			}
		}
		break
	}
	return nil
}

func openZipReaderBounded(ctx context.Context, absPath string, stamp ArchiveSnapshotStamp) (*zip.Reader, os.FileInfo, func(), error) {
	f, err := os.Open(absPath)
	if err != nil {
		return nil, nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, nil, err
	}
	if err := stamp.validate(info); err != nil {
		_ = f.Close()
		return nil, nil, nil, err
	}
	if err := validateZipCentralDirBounds(f, info.Size()); err != nil {
		_ = f.Close()
		return nil, nil, nil, err
	}
	ra := &boundedCtxReaderAt{ctx: ctx, r: f, enforce: true, rem: maxArchiveDirectoryReadBytes}
	zr, err := zip.NewReader(ra, info.Size())
	if err != nil {
		_ = f.Close()
		return nil, nil, nil, err
	}
	ra.disableBudget()
	return zr, info, func() { _ = f.Close() }, nil
}

func openSevenZipReaderBounded(ctx context.Context, absPath string, stamp ArchiveSnapshotStamp) (*sevenzip.Reader, os.FileInfo, func(), error) {
	f, err := os.Open(absPath)
	if err != nil {
		return nil, nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, nil, err
	}
	if err := stamp.validate(info); err != nil {
		_ = f.Close()
		return nil, nil, nil, err
	}
	ra := &boundedCtxReaderAt{ctx: ctx, r: f, enforce: true, rem: maxArchiveDirectoryReadBytes}
	zr, err := sevenzip.NewReader(ra, info.Size())
	if err != nil {
		_ = f.Close()
		return nil, nil, nil, err
	}
	ra.disableBudget()
	return zr, info, func() { _ = f.Close() }, nil
}

func readZipArchivePreview(ctx context.Context, absPath, fmtName string, maxEntries int) (ArchivePreview, error) {
	zr, info, closeFn, err := openZipReaderBounded(ctx, absPath, ArchiveSnapshotStamp{})
	if err != nil {
		return ArchivePreview{}, err
	}
	defer closeFn()

	out := ArchivePreview{
		Format:        fmtName,
		Entries:       make([]ArchiveEntry, 0, min(len(zr.File), maxEntries)),
		SourceSize:    info.Size(),
		SourceModTime: info.ModTime(),
		sourceInfo:    info,
	}
	for rawIdx, f := range zr.File {
		if rawIdx&63 == 0 && ctx.Err() != nil {
			return ArchivePreview{}, ctx.Err()
		}
		norm := cleanArchiveEntryPath(f.Name)
		if norm == "" {
			continue
		}
		if len(out.Entries) >= maxEntries {
			out.Truncated = true
			break
		}
		isDir := f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/")
		sz := int64(f.UncompressedSize64)
		csz := int64(f.CompressedSize64)
		if isDir {
			out.DirCount++
		} else {
			out.FileCount++
			out.TotalSize += sz
			out.CompressedSize += csz
		}
		out.Entries = append(out.Entries, ArchiveEntry{
			Index:          rawIdx,
			Path:           norm,
			RawName:        f.Name,
			Name:           path.Base(norm),
			IsDir:          isDir,
			Size:           sz,
			CompressedSize: csz,
			ModTime:        f.Modified,
		})
	}
	return out, nil
}

func openTarStream(ctx context.Context, absPath, kind string, stamp ArchiveSnapshotStamp) (*tar.Reader, os.FileInfo, func(), error) {
	f, err := os.Open(absPath)
	if err != nil {
		return nil, nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, nil, err
	}
	if err := stamp.validate(info); err != nil {
		_ = f.Close()
		return nil, nil, nil, err
	}
	switch kind {
	case "TAR":
		return tar.NewReader(&ctxReadSeeker{ctx: ctx, rs: f}), info, func() { _ = f.Close() }, nil
	case "TAR.GZ":
		gz, err := gzip.NewReader(&ctxReader{ctx: ctx, r: f})
		if err != nil {
			_ = f.Close()
			return nil, nil, nil, err
		}
		return tar.NewReader(&ctxReader{ctx: ctx, r: gz}), info, func() { _ = gz.Close(); _ = f.Close() }, nil
	case "TAR.ZST":
		zr, err := zstd.NewReader(&ctxReader{ctx: ctx, r: f})
		if err != nil {
			_ = f.Close()
			return nil, nil, nil, err
		}
		return tar.NewReader(&ctxReader{ctx: ctx, r: zr}), info, func() { zr.Close(); _ = f.Close() }, nil
	case "TAR.BZ2":
		bz := bzip2.NewReader(&ctxReader{ctx: ctx, r: f})
		return tar.NewReader(&ctxReader{ctx: ctx, r: bz}), info, func() { _ = f.Close() }, nil
	}
	_ = f.Close()
	return nil, nil, nil, fmt.Errorf("unsupported tar kind %s", kind)
}

func readTarArchivePreview(ctx context.Context, absPath, kind string, maxEntries int) (ArchivePreview, error) {
	tr, info, closeFn, err := openTarStream(ctx, absPath, kind, ArchiveSnapshotStamp{})
	if err != nil {
		return ArchivePreview{}, err
	}
	defer closeFn()

	out := ArchivePreview{
		Format:         kind,
		CompressedSize: info.Size(),
		SourceSize:     info.Size(),
		SourceModTime:  info.ModTime(),
		sourceInfo:     info,
	}
	for rawIdx := 0; ; rawIdx++ {
		if ctx.Err() != nil {
			return ArchivePreview{}, ctx.Err()
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ArchivePreview{}, err
		}
		norm := cleanArchiveEntryPath(hdr.Name)
		if norm == "" {
			continue
		}
		if len(out.Entries) >= maxEntries {
			out.Truncated = true
			break
		}
		isDir := hdr.Typeflag == tar.TypeDir || strings.HasSuffix(hdr.Name, "/")
		if isDir {
			out.DirCount++
		} else {
			out.FileCount++
			out.TotalSize += hdr.Size
		}
		out.Entries = append(out.Entries, ArchiveEntry{
			Index:   rawIdx,
			Path:    norm,
			RawName: hdr.Name,
			Name:    path.Base(norm),
			IsDir:   isDir,
			Size:    hdr.Size,
			ModTime: hdr.ModTime,
		})
	}
	return out, nil
}

func readSevenZipPreview(ctx context.Context, absPath string, maxEntries int) (ArchivePreview, error) {
	zr, info, closeFn, err := openSevenZipReaderBounded(ctx, absPath, ArchiveSnapshotStamp{})
	if err != nil {
		return ArchivePreview{}, err
	}
	defer closeFn()

	out := ArchivePreview{
		Format:         "7Z",
		Entries:        make([]ArchiveEntry, 0, min(len(zr.File), maxEntries)),
		CompressedSize: info.Size(),
		SourceSize:     info.Size(),
		SourceModTime:  info.ModTime(),
		sourceInfo:     info,
	}
	for rawIdx, f := range zr.File {
		if rawIdx&63 == 0 && ctx.Err() != nil {
			return ArchivePreview{}, ctx.Err()
		}
		norm := cleanArchiveEntryPath(f.Name)
		if norm == "" {
			continue
		}
		if len(out.Entries) >= maxEntries {
			out.Truncated = true
			break
		}
		isDir := f.FileInfo().IsDir()
		sz := int64(f.UncompressedSize)
		if isDir {
			out.DirCount++
		} else {
			out.FileCount++
			out.TotalSize += sz
		}
		out.Entries = append(out.Entries, ArchiveEntry{
			Index:   rawIdx,
			Path:    norm,
			RawName: f.Name,
			Name:    path.Base(norm),
			IsDir:   isDir,
			Size:    sz,
			ModTime: f.Modified,
		})
	}
	return out, nil
}

func openRarStream(ctx context.Context, absPath string, stamp ArchiveSnapshotStamp) (*rardecode.Reader, os.FileInfo, func(), error) {
	f, err := os.Open(absPath)
	if err != nil {
		return nil, nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, nil, err
	}
	if err := stamp.validate(info); err != nil {
		_ = f.Close()
		return nil, nil, nil, err
	}
	rr, err := rardecode.NewReader(&ctxReadSeeker{ctx: ctx, rs: f})
	if err != nil {
		_ = f.Close()
		return nil, nil, nil, err
	}
	return rr, info, func() { _ = f.Close() }, nil
}

func readRarArchivePreview(ctx context.Context, absPath string, maxEntries int) (ArchivePreview, error) {
	rr, info, closeFn, err := openRarStream(ctx, absPath, ArchiveSnapshotStamp{})
	if err != nil {
		return ArchivePreview{}, err
	}
	defer closeFn()

	out := ArchivePreview{
		Format:         "RAR",
		CompressedSize: info.Size(),
		SourceSize:     info.Size(),
		SourceModTime:  info.ModTime(),
		sourceInfo:     info,
	}
	for rawIdx := 0; ; rawIdx++ {
		if ctx.Err() != nil {
			return ArchivePreview{}, ctx.Err()
		}
		hdr, err := rr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ArchivePreview{}, err
		}
		norm := cleanArchiveEntryPath(hdr.Name)
		if norm == "" {
			continue
		}
		if len(out.Entries) >= maxEntries {
			out.Truncated = true
			break
		}
		if hdr.IsDir {
			out.DirCount++
		} else {
			out.FileCount++
			out.TotalSize += hdr.UnPackedSize
		}
		out.Entries = append(out.Entries, ArchiveEntry{
			Index:   rawIdx,
			Path:    norm,
			RawName: hdr.Name,
			Name:    path.Base(norm),
			IsDir:   hdr.IsDir,
			Size:    hdr.UnPackedSize,
			ModTime: hdr.ModificationTime,
		})
	}
	return out, nil
}

// ReadArchiveEntryBytes reads up to maxBytes from entryPath inside absPath with zip-bomb protection.
func ReadArchiveEntryBytes(absPath, entryPath string, maxBytes int64) ([]byte, bool, error) {
	return ReadArchiveEntryBytesByIndex(context.Background(), absPath, -1, entryPath, maxBytes)
}

// ReadArchiveEntryBytesByIndex reads up to maxBytes from the exact 0-based entryIndex (when >= 0) or entryPath,
// checking ctx cancellation during both preceding-entry skip decompression and target chunk reads.
func ReadArchiveEntryBytesByIndex(ctx context.Context, absPath string, entryIndex int, entryPath string, maxBytes int64) ([]byte, bool, error) {
	return ReadArchiveEntryBytesChecked(ctx, absPath, ArchiveSnapshotStamp{}, entryIndex, entryPath, maxBytes)
}

// ReadArchiveEntryBytesChecked validates that absPath still matches stamp and that entryIndex still maps to entryPath
// before reading up to maxBytes with full stream-level ctx cancellation.
func ReadArchiveEntryBytesChecked(ctx context.Context, absPath string, stamp ArchiveSnapshotStamp, entryIndex int, entryPath string, maxBytes int64) ([]byte, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if maxBytes <= 0 {
		maxBytes = MaxArchiveInlinePreviewBytes
	}
	target := cleanArchiveEntryPath(entryPath)
	if entryIndex < 0 && target == "" {
		return nil, false, errors.New("empty archive entry path")
	}
	kind := archiveKindForPath(absPath)

	switch kind {
	case "TAR", "TAR.GZ", "TAR.ZST", "TAR.BZ2":
		tr, _, closeFn, err := openTarStream(ctx, absPath, kind, stamp)
		if err != nil {
			return nil, false, err
		}
		defer closeFn()
		for rawIdx := 0; ; rawIdx++ {
			if ctx.Err() != nil {
				return nil, false, ctx.Err()
			}
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, false, err
			}
			if entryIndex >= 0 {
				if rawIdx == entryIndex {
					if target != "" && cleanArchiveEntryPath(hdr.Name) != target {
						return nil, false, ErrArchiveModifiedOnDisk
					}
					return readBoundedCtx(ctx, tr, maxBytes)
				}
				continue
			}
			if cleanArchiveEntryPath(hdr.Name) == target {
				return readBoundedCtx(ctx, tr, maxBytes)
			}
		}
		if entryIndex >= 0 {
			return nil, false, ErrArchiveModifiedOnDisk
		}
	case "7Z":
		zr, _, closeFn, err := openSevenZipReaderBounded(ctx, absPath, stamp)
		if err != nil {
			return nil, false, err
		}
		defer closeFn()
		if entryIndex >= 0 {
			if entryIndex >= len(zr.File) || (target != "" && cleanArchiveEntryPath(zr.File[entryIndex].Name) != target) {
				return nil, false, ErrArchiveModifiedOnDisk
			}
			rc, err := zr.File[entryIndex].Open()
			if err != nil {
				return nil, false, err
			}
			defer func() { _ = rc.Close() }()
			return readBoundedCtx(ctx, rc, maxBytes)
		}
		for _, f := range zr.File {
			if ctx.Err() != nil {
				return nil, false, ctx.Err()
			}
			if cleanArchiveEntryPath(f.Name) == target {
				rc, err := f.Open()
				if err != nil {
					return nil, false, err
				}
				defer func() { _ = rc.Close() }()
				return readBoundedCtx(ctx, rc, maxBytes)
			}
		}
	case "RAR":
		rr, _, closeFn, err := openRarStream(ctx, absPath, stamp)
		if err != nil {
			return nil, false, err
		}
		defer closeFn()
		for rawIdx := 0; ; rawIdx++ {
			if ctx.Err() != nil {
				return nil, false, ctx.Err()
			}
			hdr, err := rr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, false, err
			}
			if entryIndex >= 0 {
				if rawIdx == entryIndex {
					if target != "" && cleanArchiveEntryPath(hdr.Name) != target {
						return nil, false, ErrArchiveModifiedOnDisk
					}
					return readBoundedCtx(ctx, rr, maxBytes)
				}
				continue
			}
			if cleanArchiveEntryPath(hdr.Name) == target {
				return readBoundedCtx(ctx, rr, maxBytes)
			}
		}
		if entryIndex >= 0 {
			return nil, false, ErrArchiveModifiedOnDisk
		}
	default:
		zr, _, closeFn, err := openZipReaderBounded(ctx, absPath, stamp)
		if err != nil {
			return nil, false, err
		}
		defer closeFn()
		if entryIndex >= 0 {
			if entryIndex >= len(zr.File) || (target != "" && cleanArchiveEntryPath(zr.File[entryIndex].Name) != target) {
				return nil, false, ErrArchiveModifiedOnDisk
			}
			rc, err := zr.File[entryIndex].Open()
			if err != nil {
				return nil, false, err
			}
			defer func() { _ = rc.Close() }()
			return readBoundedCtx(ctx, rc, maxBytes)
		}
		for _, f := range zr.File {
			if ctx.Err() != nil {
				return nil, false, ctx.Err()
			}
			if cleanArchiveEntryPath(f.Name) == target {
				rc, err := f.Open()
				if err != nil {
					return nil, false, err
				}
				defer func() { _ = rc.Close() }()
				return readBoundedCtx(ctx, rc, maxBytes)
			}
		}
	}
	return nil, false, fmt.Errorf("entry not found: %s", entryPath)
}

func readBoundedCtx(ctx context.Context, r io.Reader, maxBytes int64) ([]byte, bool, error) {
	limit := maxBytes + 1
	var buf bytes.Buffer
	var chunk [32 * 1024]byte
	for int64(buf.Len()) < limit {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		want := int(min(int64(len(chunk)), limit-int64(buf.Len())))
		n, err := r.Read(chunk[:want])
		if n > 0 {
			buf.Write(chunk[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false, err
		}
	}
	raw := buf.Bytes()
	if int64(len(raw)) > maxBytes {
		return raw[:maxBytes], true, nil
	}
	return raw, false, nil
}

func cleanArchiveEntryPath(raw string) string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	s = strings.TrimPrefix(s, "./")
	s = strings.Trim(s, "/")
	if s == "" || s == "." {
		return ""
	}
	return path.Clean(s)
}
