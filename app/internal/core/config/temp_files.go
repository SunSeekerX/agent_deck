package appcfg

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const tempOwnerSuffix = ".agent_deck_owner.json"
const tempOwnerSchema = "agent_deck.temp_file.v1"

type tempOwnerRecord struct {
	Schema     string    `json:"schema"`
	Name       string    `json:"name"`
	Size       int64     `json:"size"`
	SHA256     string    `json:"sha256"`
	RecordedAt time.Time `json:"recordedAt"`
}

// TempFile records ownership after the caller finishes writing its temporary file.
type TempFile struct {
	*os.File
}

func (f *TempFile) Close() error {
	if err := f.File.Close(); err != nil {
		return err
	}
	return RecordTemporaryFiles(f.Name())
}

// RecordTemporaryFiles only registers explicitly supplied files created by the caller.
// A later replacement or modification must pass the content check before cleanup.
func RecordTemporaryFiles(paths ...string) error {
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("temporary ownership requires a regular file: %s", path)
		}
		digest, err := tempFileDigest(path, info)
		if err != nil {
			return err
		}
		record := tempOwnerRecord{Schema: tempOwnerSchema, Name: filepath.Base(path), Size: info.Size(), SHA256: digest, RecordedAt: time.Now().UTC()}
		raw, err := json.Marshal(record)
		if err != nil {
			return err
		}
		if err := writeTempAndReplace(path+tempOwnerSuffix, append(raw, '\n'), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// OwnedTemporaryFile is a verified file and its independently created ownership record.
type OwnedTemporaryFile struct {
	Path        string
	OwnerPath   string
	ModifiedAt  time.Time
	SHA256      string
	OwnerSHA256 string
}

// OwnedTemporaryFiles refuses links, changed content, malformed ownership records,
// and legacy files whose names alone cannot establish ownership.
func OwnedTemporaryFiles(root string) []OwnedTemporaryFile {
	if strings.TrimSpace(root) == "" || !tempPathWithoutLinks(root) {
		return nil
	}
	var owned []OwnedTemporaryFile
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), tempOwnerSuffix) {
			return nil
		}
		if file, ok := readTemporaryOwnership(path); ok {
			owned = append(owned, file)
		}
		return nil
	})
	return owned
}

func readTemporaryOwnership(ownerPath string) (OwnedTemporaryFile, bool) {
	if !tempPathWithoutLinks(ownerPath) {
		return OwnedTemporaryFile{}, false
	}
	f, err := os.Open(ownerPath)
	if err != nil {
		return OwnedTemporaryFile{}, false
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, 4097))
	_ = f.Close()
	var record tempOwnerRecord
	if readErr != nil || len(raw) > 4096 || json.Unmarshal(raw, &record) != nil || record.Schema != tempOwnerSchema || record.RecordedAt.IsZero() || record.Size < 0 {
		return OwnedTemporaryFile{}, false
	}
	name := strings.TrimSuffix(filepath.Base(ownerPath), tempOwnerSuffix)
	digest, err := hex.DecodeString(record.SHA256)
	if record.Name != name || name == "" || filepath.Base(name) != name || err != nil || len(digest) != sha256.Size {
		return OwnedTemporaryFile{}, false
	}
	path := filepath.Join(filepath.Dir(ownerPath), name)
	ownerDigest := sha256.Sum256(raw)
	result := OwnedTemporaryFile{Path: path, OwnerPath: ownerPath, ModifiedAt: record.RecordedAt, SHA256: record.SHA256, OwnerSHA256: hex.EncodeToString(ownerDigest[:])}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return result, true
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() != record.Size || !tempPathWithoutLinks(path) {
		return OwnedTemporaryFile{}, false
	}
	actual, err := tempFileDigest(path, info)
	if err != nil || actual != record.SHA256 {
		return OwnedTemporaryFile{}, false
	}
	if info.ModTime().After(result.ModifiedAt) {
		result.ModifiedAt = info.ModTime()
	}
	return result, true
}

func tempFileDigest(path string, before os.FileInfo) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return "", fmt.Errorf("temporary file changed while checking ownership: %s", path)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	after, err := f.Stat()
	if err != nil || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return "", fmt.Errorf("temporary file changed while checking ownership: %s", path)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func tempPathWithoutLinks(path string) bool {
	path, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	for {
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
		parent := filepath.Dir(path)
		if parent == path {
			return true
		}
		path = parent
	}
}

// CleanupStaleTempFiles removes only unchanged registered files; unknown siblings
// and modified files are retained. Directories are removed only when empty.
func CleanupStaleTempFiles(tmpDir string, maxAge time.Duration) int {
	if maxAge <= 0 {
		return 0
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, file := range OwnedTemporaryFiles(tmpDir) {
		if !file.ModifiedAt.Before(cutoff) {
			continue
		}
		if _, valid := readTemporaryOwnership(file.OwnerPath); !valid {
			continue
		}
		if err := os.Remove(file.Path); err != nil && !os.IsNotExist(err) {
			continue
		}
		if os.Remove(file.OwnerPath) == nil {
			removed++
		}
		for parent := filepath.Dir(file.Path); parent != filepath.Clean(tmpDir); parent = filepath.Dir(parent) {
			if os.Remove(parent) != nil || filepath.Dir(parent) == parent {
				break
			}
		}
	}
	return removed
}
