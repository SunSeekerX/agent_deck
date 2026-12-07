package windrv

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/kit/winfs"
)

const (
	manifestFileName  = "manifest.txt"
	maxManifestBytes  = 16 << 20
	backupDirPrefix   = "backup_"
)

// ExportPackages 将选定驱动包从 DriverStore 导出到 backupRoot 下的独立时间戳目录，
// 执行源目录 ↔ 备份目录双向全树 SHA-256 校验，并原子落盘 manifest.txt。
// 遵循 Fail-Closed：任一包拷贝或哈希校验失败立即记录错误并返回，绝不放行未校验备份。
func ExportPackages(ctx context.Context, pkgs []DriverPackage, backupRoot string) (BackupManifest, map[string]error, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(pkgs) == 0 {
		return BackupManifest{}, nil, errors.New("no driver packages selected for backup")
	}
	cleanRoot := filepath.Clean(strings.TrimSpace(backupRoot))
	if cleanRoot == "" {
		return BackupManifest{}, nil, errors.New("backup root directory is empty")
	}
	if err := ensureSafeDir(cleanRoot); err != nil {
		return BackupManifest{}, nil, err
	}

	now := time.Now()
	stamp := fmt.Sprintf("%s%s_%03d", backupDirPrefix, now.Format("20060102_150405"), now.Nanosecond()/1_000_000)
	destRoot := filepath.Join(cleanRoot, stamp)
	if _, err := os.Lstat(destRoot); err == nil {
		return BackupManifest{}, nil, fmt.Errorf("backup target directory already exists: %s", destRoot)
	}
	if err := os.Mkdir(destRoot, 0o755); err != nil {
		return BackupManifest{}, nil, fmt.Errorf("create backup directory: %w", err)
	}

	manifest := BackupManifest{
		Version:   1,
		Dir:       destRoot,
		CreatedAt: now,
		Packages:  make([]BackupPackageEntry, 0, len(pkgs)),
	}
	pkgErrs := map[string]error{}

	for _, pkg := range pkgs {
		if err := ctx.Err(); err != nil {
			return manifest, pkgErrs, err
		}
		if strings.TrimSpace(pkg.StoreFolder) == "" {
			pkgErrs[pkg.PublishedName] = errors.New("missing DriverStore folder path")
			continue
		}
		if rep, err := winfs.IsReparsePoint(pkg.StoreFolder); err == nil && rep {
			pkgErrs[pkg.PublishedName] = winfs.ErrReparsePointRejected
			continue
		}

		classSeg := sanitizeFolderSegment(pkg.Class)
		if classSeg == "" {
			classSeg = "Other"
		}
		stem := strings.TrimSuffix(pkg.OriginalName, filepath.Ext(pkg.OriginalName))
		folderName := sanitizeFolderSegment(fmt.Sprintf("%s_%s_%s", stem, pkg.Version.String(), strings.TrimSuffix(pkg.PublishedName, ".inf")))
		relFolder := filepath.Join(classSeg, folderName)
		dstFolder := filepath.Join(destRoot, relFolder)

		if _, err := os.Lstat(dstFolder); err == nil {
			pkgErrs[pkg.PublishedName] = fmt.Errorf("duplicate backup folder collision: %s", relFolder)
			continue
		}

		srcHashes, err := hashDirectoryTree(ctx, pkg.StoreFolder)
		if err != nil {
			pkgErrs[pkg.PublishedName] = fmt.Errorf("hash source driver folder: %w", err)
			continue
		}
		if len(srcHashes) == 0 {
			pkgErrs[pkg.PublishedName] = errors.New("source driver folder is empty")
			continue
		}

		if err := copyDirectoryTreeSafe(ctx, pkg.StoreFolder, dstFolder); err != nil {
			_ = os.RemoveAll(dstFolder)
			pkgErrs[pkg.PublishedName] = fmt.Errorf("copy driver folder: %w", err)
			continue
		}

		dstHashes, err := hashDirectoryTree(ctx, dstFolder)
		if err != nil {
			_ = os.RemoveAll(dstFolder)
			pkgErrs[pkg.PublishedName] = fmt.Errorf("hash backup driver folder: %w", err)
			continue
		}
		if err := compareFileHashes(srcHashes, dstHashes); err != nil {
			_ = os.RemoveAll(dstFolder)
			pkgErrs[pkg.PublishedName] = fmt.Errorf("backup SHA-256 verification failed: %w", err)
			continue
		}

		var devs []string
		for _, d := range pkg.Devices {
			if strings.TrimSpace(d.InstanceID) != "" {
				devs = append(devs, d.InstanceID)
			}
		}
		dateStr := ""
		if !pkg.Date.IsZero() {
			dateStr = pkg.Date.UTC().Format("2006-01-02")
		}
		var pkgBytes int64
		for _, fh := range dstHashes {
			pkgBytes += fh.Size
		}
		manifest.TotalBytes += pkgBytes
		manifest.Packages = append(manifest.Packages, BackupPackageEntry{
			Published: pkg.PublishedName,
			Inf:       pkg.OriginalName,
			Class:     pkg.Class,
			Provider:  pkg.Provider,
			Version:   pkg.Version.String(),
			Date:      dateStr,
			Folder:    filepath.ToSlash(relFolder),
			Devices:   devs,
			Files:     dstHashes,
		})
	}

	if len(manifest.Packages) == 0 {
		_ = os.RemoveAll(destRoot)
		return manifest, pkgErrs, errors.New("all driver package backups failed")
	}
	if err := writeManifestAtomic(filepath.Join(destRoot, manifestFileName), manifest); err != nil {
		return manifest, pkgErrs, err
	}
	return manifest, pkgErrs, nil
}

// ParseManifest 解析并严格校验 backup 目录中的 manifest.txt（防路径穿越、超限与损坏）。
func ParseManifest(manifestPath string) (BackupManifest, error) {
	fi, err := os.Lstat(manifestPath)
	if err != nil {
		return BackupManifest{}, err
	}
	if fi.Size() > maxManifestBytes {
		return BackupManifest{}, fmt.Errorf("manifest exceeds maximum size (%d bytes)", maxManifestBytes)
	}
	if rep, rerr := winfs.IsReparsePoint(manifestPath); rerr == nil && rep {
		return BackupManifest{}, winfs.ErrReparsePointRejected
	}

	f, err := os.Open(manifestPath)
	if err != nil {
		return BackupManifest{}, err
	}
	defer f.Close()

	res := BackupManifest{
		Version:   1,
		Dir:       filepath.Dir(manifestPath),
		CreatedAt: fi.ModTime(),
	}
	var cur *BackupPackageEntry
	flush := func() error {
		if cur == nil {
			return nil
		}
		if cur.Published != "" && !IsValidOEMInfName(cur.Published) {
			return fmt.Errorf("invalid Published inf in manifest: %q", cur.Published)
		}
		if !isSafeRelPath(cur.Folder) {
			return fmt.Errorf("unsafe Folder path in manifest: %q", cur.Folder)
		}
		if strings.TrimSpace(cur.Inf) == "" {
			return errors.New("manifest package missing Inf name")
		}
		hasInf := false
		for _, fh := range cur.Files {
			if !isSafeRelPath(fh.RelPath) {
				return fmt.Errorf("unsafe File path in manifest: %q", fh.RelPath)
			}
			if strings.EqualFold(filepath.Base(fh.RelPath), cur.Inf) {
				hasInf = true
			}
			res.TotalBytes += fh.Size
		}
		if len(cur.Files) == 0 || !hasInf {
			return fmt.Errorf("manifest package %q missing declared inf file %q", cur.Published, cur.Inf)
		}
		res.Packages = append(res.Packages, *cur)
		cur = nil
		return nil
	}

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			if strings.HasPrefix(line, "; created_at ") {
				if ts, perr := time.Parse(time.RFC3339, strings.TrimSpace(strings.TrimPrefix(line, "; created_at "))); perr == nil {
					res.CreatedAt = ts
				}
			}
			continue
		}
		if line == "[Package]" {
			if err := flush(); err != nil {
				return BackupManifest{}, err
			}
			cur = &BackupPackageEntry{}
			continue
		}
		if cur == nil {
			continue
		}
		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		v := strings.TrimSpace(kv[1])
		switch k {
		case "Published":
			cur.Published = v
		case "Inf":
			cur.Inf = v
		case "Class":
			cur.Class = v
		case "Provider":
			cur.Provider = v
		case "Version":
			cur.Version = v
		case "Date":
			cur.Date = v
		case "Folder":
			cur.Folder = v
		case "Device":
			if v != "" {
				cur.Devices = append(cur.Devices, v)
			}
		case "File":
			parts := strings.SplitN(v, "|", 3)
			if len(parts) != 3 {
				return BackupManifest{}, fmt.Errorf("malformed File line: %q", line)
			}
			hashHex := strings.ToLower(strings.TrimSpace(parts[0]))
			if len(hashHex) != 64 {
				return BackupManifest{}, fmt.Errorf("invalid SHA-256 hash length in manifest: %q", hashHex)
			}
			sz, serr := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
			if serr != nil || sz < 0 {
				return BackupManifest{}, fmt.Errorf("invalid file size in manifest: %q", parts[1])
			}
			cur.Files = append(cur.Files, BackupFileHash{
				SHA256:  hashHex,
				Size:    sz,
				RelPath: strings.TrimSpace(parts[2]),
			})
		}
	}
	if err := sc.Err(); err != nil {
		return BackupManifest{}, err
	}
	if err := flush(); err != nil {
		return BackupManifest{}, err
	}
	return res, nil
}

// VerifyBackupManifest 对整个备份目录内的所有声明文件重新计算 SHA-256 校验完整性。
func VerifyBackupManifest(ctx context.Context, manifest BackupManifest) map[string]error {
	if ctx == nil {
		ctx = context.Background()
	}
	errs := map[string]error{}
	for i, pkg := range manifest.Packages {
		if ctx.Err() != nil {
			for _, rem := range manifest.Packages[i:] {
				errs[rem.Published] = ctx.Err()
			}
			break
		}
		pkgDir := filepath.Join(manifest.Dir, filepath.FromSlash(pkg.Folder))
		if !winfs.IsPathWithinRoot(manifest.Dir, pkgDir) {
			errs[pkg.Published] = winfs.ErrPathOutsideRoot
			continue
		}
		actual, err := hashDirectoryTree(ctx, pkgDir)
		if err != nil {
			errs[pkg.Published] = err
			continue
		}
		if err := compareFileHashes(pkg.Files, actual); err != nil {
			errs[pkg.Published] = err
		}
	}
	return errs
}

// ListBackups 列出 backupRoot 下所有合法驱动备份快照摘要（按创建时间降序）。
func ListBackups(backupRoot string) ([]BackupSummary, error) {
	entries, err := os.ReadDir(backupRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]BackupSummary, 0, len(entries))
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		dir := filepath.Join(backupRoot, ent.Name())
		mPath := filepath.Join(dir, manifestFileName)
		if _, err := os.Stat(mPath); err != nil {
			continue
		}
		m, merr := ParseManifest(mPath)
		if merr != nil {
			out = append(out, BackupSummary{
				ID:          ent.Name(),
				Dir:         dir,
				Verified:    false,
				VerifyError: merr.Error(),
			})
			continue
		}
		out = append(out, BackupSummary{
			ID:           ent.Name(),
			Dir:          dir,
			CreatedAt:    m.CreatedAt,
			PackageCount: len(m.Packages),
			TotalBytes:   m.TotalBytes,
			Verified:     true,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

func writeManifestAtomic(dstPath string, m BackupManifest) error {
	var b strings.Builder
	b.WriteString("; version 1\n")
	b.WriteString("; created_at " + m.CreatedAt.UTC().Format(time.RFC3339) + "\n")
	for _, p := range m.Packages {
		b.WriteString("\n[Package]\n")
		b.WriteString("Published=" + p.Published + "\n")
		b.WriteString("Inf=" + p.Inf + "\n")
		b.WriteString("Class=" + p.Class + "\n")
		b.WriteString("Provider=" + p.Provider + "\n")
		b.WriteString("Version=" + p.Version + "\n")
		if p.Date != "" {
			b.WriteString("Date=" + p.Date + "\n")
		}
		b.WriteString("Folder=" + p.Folder + "\n")
		for _, d := range p.Devices {
			b.WriteString("Device=" + d + "\n")
		}
		for _, fh := range p.Files {
			b.WriteString(fmt.Sprintf("File=%s|%d|%s\n", fh.SHA256, fh.Size, fh.RelPath))
		}
	}
	tmpPath := dstPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(b.String()); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, dstPath)
}

func ensureSafeDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if rep, err := winfs.IsReparsePoint(dir); err == nil && rep {
		return winfs.ErrReparsePointRejected
	}
	return nil
}

func hashDirectoryTree(ctx context.Context, root string) ([]BackupFileHash, error) {
	if rep, err := winfs.IsReparsePoint(root); err == nil && rep {
		return nil, winfs.ErrReparsePointRejected
	}
	var out []BackupFileHash
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if rep, rerr := winfs.IsReparsePoint(p); rerr == nil && rep {
			return winfs.ErrReparsePointRejected
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		sum, sz, err := sha256File(p)
		if err != nil {
			return err
		}
		out = append(out, BackupFileHash{
			RelPath: filepath.ToSlash(rel),
			Size:    sz,
			SHA256:  sum,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].RelPath) < strings.ToLower(out[j].RelPath)
	})
	return out, nil
}

func copyDirectoryTreeSafe(ctx context.Context, srcRoot, dstRoot string) error {
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(srcRoot, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if rep, rerr := winfs.IsReparsePoint(p); rerr == nil && rep {
			return winfs.ErrReparsePointRejected
		}
		rel, err := filepath.Rel(srcRoot, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		dst := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		return copyFileRegular(p, dst)
	})
}

func copyFileRegular(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func sha256File(path string) (string, int64, error) {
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

func compareFileHashes(expected, actual []BackupFileHash) error {
	if len(expected) != len(actual) {
		return fmt.Errorf("file count mismatch: expected %d, actual %d", len(expected), len(actual))
	}
	expMap := make(map[string]BackupFileHash, len(expected))
	for _, e := range expected {
		expMap[strings.ToLower(filepath.ToSlash(e.RelPath))] = e
	}
	for _, a := range actual {
		key := strings.ToLower(filepath.ToSlash(a.RelPath))
		e, ok := expMap[key]
		if !ok {
			return fmt.Errorf("unexpected extra file: %s", a.RelPath)
		}
		if e.Size != a.Size || !strings.EqualFold(e.SHA256, a.SHA256) {
			return fmt.Errorf("content mismatch for %s (size %d vs %d)", a.RelPath, e.Size, a.Size)
		}
	}
	return nil
}

func isSafeRelPath(rel string) bool {
	s := strings.TrimSpace(rel)
	if s == "" || strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\`) || strings.Contains(s, ":") {
		return false
	}
	for _, r := range s {
		if r < 0x20 {
			return false
		}
	}
	norm := strings.ReplaceAll(s, `\`, "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

var reservedWinNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

func sanitizeFolderSegment(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case r < 0x20 || strings.ContainsRune(`<>:"/\|?*`, r):
			b.WriteByte('_')
		case r == ' ':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	s := strings.Trim(b.String(), ". _")
	if s == "" {
		return "pkg"
	}
	if reservedWinNames[strings.ToUpper(s)] {
		s = "_" + s
	}
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}
