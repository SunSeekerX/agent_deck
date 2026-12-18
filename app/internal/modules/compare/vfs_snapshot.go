package compare

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// FolderSnapshot captures a portable, compressed directory listing (with optional CRC32/SHA256)
// compatible with Beyond Compare's Folder Snapshot workflow.
type FolderSnapshot struct {
	Version    int        `json:"version"`
	CreatedAt  time.Time  `json:"createdAt"`
	SourcePath string     `json:"sourcePath"`
	IncludeCRC bool       `json:"includeCrc"`
	IncludeSHA bool       `json:"includeSha"`
	Entries    []VFSEntry `json:"entries"`
}

// SnapshotOptions controls how CreateFolderSnapshot records directory entries.
type SnapshotOptions struct {
	Filter         FilterConfig
	FollowSymlinks bool
	ComputeCRC32   bool
	ComputeSHA256  bool
}

// CreateFolderSnapshot walks src VFS and writes a gzip-compressed JSON snapshot (.adsnap.json.gz).
func CreateFolderSnapshot(ctx context.Context, src VFS, outPath string, opts SnapshotOptions) (FolderSnapshot, error) {
	if src == nil {
		return FolderSnapshot{}, errors.New("nil source VFS")
	}
	cf := CompileFilter(opts.Filter)
	snap := FolderSnapshot{
		Version:    1,
		CreatedAt:  time.Now().UTC(),
		SourcePath: src.RootLabel(),
		IncludeCRC: opts.ComputeCRC32,
		IncludeSHA: opts.ComputeSHA256,
	}
	err := src.Walk(ctx, cf, opts.FollowSymlinks, func(e VFSEntry) error {
		if !e.IsDir && (opts.ComputeCRC32 || opts.ComputeSHA256) {
			rc, oerr := src.Open(ctx, e.RelPath)
			if oerr != nil {
				return oerr
			}
			{
				c32 := crc32.NewIEEE()
				sha := sha256.New()
				var w io.Writer = io.Discard
				if opts.ComputeCRC32 && opts.ComputeSHA256 {
					w = io.MultiWriter(c32, sha)
				} else if opts.ComputeCRC32 {
					w = c32
				} else {
					w = sha
				}
				if _, cerr := io.Copy(w, contextReader{ctx, rc}); cerr != nil {
					_ = rc.Close()
					return cerr
				} else {
					if opts.ComputeCRC32 {
						e.CRC32 = c32.Sum32()
						e.HasCRC = true
					}
					if opts.ComputeSHA256 {
						e.SHA256 = hex.EncodeToString(sha.Sum(nil))
					}
				}
				_ = rc.Close()
			}
		}
		snap.Entries = append(snap.Entries, e)
		return nil
	})
	if err != nil {
		return FolderSnapshot{}, err
	}
	sort.Slice(snap.Entries, func(i, j int) bool {
		return snap.Entries[i].RelPath < snap.Entries[j].RelPath
	})

	if strings.TrimSpace(outPath) != "" {
		if err := SaveFolderSnapshot(outPath, snap); err != nil {
			return FolderSnapshot{}, err
		}
	}
	return snap, nil
}

// SaveFolderSnapshot atomically saves snap to outPath (gzipped when ending in .gz/.adsnap).
func SaveFolderSnapshot(outPath string, snap FolderSnapshot) error {
	raw, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	low := strings.ToLower(outPath)
	if strings.HasSuffix(low, ".gz") || strings.HasSuffix(low, ".adsnap") {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if _, err = gz.Write(raw); err != nil {
			return err
		}
		if err = gz.Close(); err != nil {
			return err
		}
		raw = buf.Bytes()
	}
	return SaveLocalFile(context.Background(), outPath, bytes.NewReader(raw), false)
}

// LoadFolderSnapshot loads an AgentDeck snapshot (.adsnap/.adsnap.json/.adsnap.json.gz) or BC .bcss XML snapshot.
func LoadFolderSnapshot(filePath string) (FolderSnapshot, error) {
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return FolderSnapshot{}, err
	}
	// Transparently gunzip if gzip magic header present.
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		gr, gerr := gzip.NewReader(strings.NewReader(string(raw)))
		if gerr != nil {
			return FolderSnapshot{}, gerr
		}
		defer gr.Close()
		raw, err = readComplete(context.Background(), gr, 256<<20)
		if err != nil {
			return FolderSnapshot{}, err
		}
	}
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "<") {
		return parseBCSSSnapshotXML([]byte(trimmed), filePath)
	}
	var snap FolderSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return FolderSnapshot{}, fmt.Errorf("decode snapshot %s: %w", filepath.Base(filePath), err)
	}
	return snap, nil
}

// parseBCSSSnapshotXML provides best-effort import for Beyond Compare XML .bcss snapshots.
func parseBCSSSnapshotXML(raw []byte, filePath string) (FolderSnapshot, error) {
	type bcNode struct {
		XMLName xml.Name
		Name    string   `xml:"Name,attr"`
		Size    string   `xml:"Size,attr"`
		CRC     string   `xml:"CRC,attr"`
		Mod     string   `xml:"Mod,attr"`
		Child   []bcNode `xml:",any"`
	}
	var root bcNode
	if err := xml.Unmarshal(raw, &root); err != nil {
		return FolderSnapshot{}, fmt.Errorf("parse bcss snapshot %s: %w", filepath.Base(filePath), err)
	}
	snap := FolderSnapshot{
		Version:    1,
		SourcePath: filePath,
	}
	var walk func(nodes []bcNode, prefix string)
	walk = func(nodes []bcNode, prefix string) {
		for _, n := range nodes {
			name := strings.TrimSpace(n.Name)
			tag := strings.ToLower(n.XMLName.Local)
			if name == "" {
				walk(n.Child, prefix)
				continue
			}
			rel := name
			if prefix != "" {
				rel = prefix + "/" + name
			}
			isDir := tag == "dir" || tag == "folder" || len(n.Child) > 0
			sz, _ := strconv.ParseInt(strings.TrimSpace(n.Size), 10, 64)
			var crcVal uint32
			hasCRC := false
			if s := strings.TrimSpace(n.CRC); s != "" {
				if v, err := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(s), "0x"), 16, 32); err == nil {
					crcVal = uint32(v)
					hasCRC = true
					snap.IncludeCRC = true
				}
			}
			var modTime time.Time
			if s := strings.TrimSpace(n.Mod); s != "" {
				for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
					if t, err := time.Parse(layout, s); err == nil {
						modTime = t
						break
					}
				}
			}
			snap.Entries = append(snap.Entries, VFSEntry{
				RelPath: normalizeRel(rel),
				Name:    path.Base(normalizeRel(rel)),
				IsDir:   isDir,
				Size:    sz,
				ModTime: modTime,
				CRC32:   crcVal,
				HasCRC:  hasCRC,
			})
			if isDir {
				walk(n.Child, rel)
			}
		}
	}
	walk(root.Child, "")
	return snap, nil
}

// SnapshotVFS exposes a FolderSnapshot as a read-only VFS for Folder Compare / Sync / Merge.
type SnapshotVFS struct {
	filePath string
	snap     FolderSnapshot
	byPath   map[string]VFSEntry
}

// OpenSnapshotVFS loads a snapshot file and builds an indexed read-only VFS.
func OpenSnapshotVFS(filePath string) (*SnapshotVFS, error) {
	snap, err := LoadFolderSnapshot(filePath)
	if err != nil {
		return nil, err
	}
	idx := make(map[string]VFSEntry, len(snap.Entries))
	for _, e := range snap.Entries {
		if err := checkRelative(e.RelPath); err != nil {
			return nil, err
		}
		if _, exists := idx[e.RelPath]; exists {
			return nil, fmt.Errorf("duplicate snapshot entry: %s", e.RelPath)
		}
		if e.RelPath != "" {
			idx[e.RelPath] = e
		}
	}
	return &SnapshotVFS{filePath: filePath, snap: snap, byPath: idx}, nil
}

func (s *SnapshotVFS) Kind() EndpointKind { return EndpointSnapshot }
func (s *SnapshotVFS) RootLabel() string  { return s.filePath }
func (s *SnapshotVFS) ReadOnly() bool     { return true }
func (s *SnapshotVFS) Close() error       { return nil }

func (s *SnapshotVFS) Walk(ctx context.Context, filter *CompiledFilter, _ bool, fn func(VFSEntry) error) error {
	excludedDirs := map[string]bool{}
	for _, e := range s.snap.Entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if hasExcludedAncestor(e.RelPath, excludedDirs) {
			continue
		}
		if e.IsDir {
			if filter != nil && !filter.MatchDir(e.RelPath, e.Hidden, e.System) {
				excludedDirs[e.RelPath] = true
				continue
			}
		} else {
			if filter != nil && !filter.MatchFile(e.RelPath, e.Size, e.ModTime, e.Hidden, e.System) {
				continue
			}
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return nil
}

func (s *SnapshotVFS) Stat(_ context.Context, relPath string) (VFSEntry, error) {
	e, ok := s.byPath[normalizeRel(relPath)]
	if !ok {
		return VFSEntry{}, os.ErrNotExist
	}
	return e, nil
}

func (s *SnapshotVFS) Open(_ context.Context, _ string) (io.ReadCloser, error) {
	return nil, errors.New("folder snapshot does not contain file contents")
}

func (s *SnapshotVFS) ReadAll(_ context.Context, _ string, _ int64) ([]byte, error) {
	return nil, errors.New("folder snapshot does not contain file contents")
}

func (s *SnapshotVFS) Write(_ context.Context, _ string, _ io.Reader, _ fs.FileMode, _ time.Time) error {
	return errors.New("folder snapshot is read-only")
}
func (s *SnapshotVFS) MkdirAll(_ context.Context, _ string) error {
	return errors.New("folder snapshot is read-only")
}
func (s *SnapshotVFS) Remove(_ context.Context, _ string, _ bool) error {
	return errors.New("folder snapshot is read-only")
}
func (s *SnapshotVFS) Rename(_ context.Context, _, _ string) error {
	return errors.New("folder snapshot is read-only")
}
func (s *SnapshotVFS) Chtimes(_ context.Context, _ string, _ time.Time) error {
	return errors.New("folder snapshot is read-only")
}
