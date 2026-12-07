package syncmgr

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/secguard"
)

const (
	maxSkillAuditFileBytes         = 4 * 1024 * 1024
	maxSkillFingerprintFullBytes   = 4 * 1024 * 1024
	skillFingerprintOversizedChunk = 64 * 1024
	maxSkillAuditAuxFiles          = 64
)

// ContentSecurityReport summarizes static security scan results for a Rule file or Skill directory.
type ContentSecurityReport struct {
	Findings          []secguard.Finding `json:"findings,omitempty"`
	HasHighRisk       bool               `json:"hasHighRisk"`
	CanStripInvisible bool               `json:"canStripInvisible"`
	InvisibleCount    int                `json:"invisibleCount"`
	AffectedFiles     []string           `json:"affectedFiles,omitempty"`
}

// HasFindings reports whether any security risk was detected.
func (r ContentSecurityReport) HasFindings() bool {
	return len(r.Findings) > 0
}

// IsPathInSystemSkillsDir reports whether path lies inside a protected builtin .system skills directory.
func IsPathInSystemSkillsDir(path string) bool {
	sl := filepath.ToSlash(strings.TrimSpace(path))
	if sl == "" {
		return false
	}
	return strings.Contains(sl, "/.system/") || strings.HasSuffix(sl, "/.system") || strings.EqualFold(filepath.Base(sl), ".system")
}

// IsSkillTargetPathAllowed verifies that targetPath belongs exclusively to sk (contained within sk.DirPath
// or matching sk.SkillMDPath), is NOT under a protected .system directory, and is not read-only on disk.
func IsSkillTargetPathAllowed(sk SkillEntry, targetPath string) bool {
	if IsSkillReadOnly(sk) {
		return false
	}
	cleanTarget := strings.TrimSpace(targetPath)
	if cleanTarget == "" || IsPathInSystemSkillsDir(cleanTarget) {
		return false
	}
	absTarget, err := filepath.Abs(cleanTarget)
	if err != nil {
		return false
	}
	if evalTarget, eerr := filepath.EvalSymlinks(absTarget); eerr == nil && evalTarget != "" {
		if IsPathInSystemSkillsDir(evalTarget) {
			return false
		}
		absTarget = evalTarget
	}
	allowed := false
	if md := strings.TrimSpace(sk.SkillMDPath); md != "" {
		if absMD, err := filepath.Abs(md); err == nil {
			if evalMD, eerr := filepath.EvalSymlinks(absMD); eerr == nil && evalMD != "" {
				absMD = evalMD
			}
			if strings.EqualFold(filepath.Clean(absTarget), filepath.Clean(absMD)) {
				allowed = true
			}
		}
	}
	if !allowed && strings.TrimSpace(sk.DirPath) != "" {
		if absDir, err := filepath.Abs(sk.DirPath); err == nil {
			if evalDir, eerr := filepath.EvalSymlinks(absDir); eerr == nil && evalDir != "" {
				absDir = evalDir
			}
			if rel, rerr := filepath.Rel(absDir, absTarget); rerr == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				allowed = true
			}
		}
	}
	if !allowed {
		return false
	}
	if info, err := os.Stat(absTarget); err == nil && info.Mode()&0o200 == 0 {
		return false
	}
	return true
}

// IsSkillReadOnly reports whether a skill is read-only or resides under a protected .system builtin directory.
func IsSkillReadOnly(sk SkillEntry) bool {
	if sk.ReadOnly {
		return true
	}
	for _, p := range []string{sk.DirPath, sk.SkillMDPath} {
		if IsPathInSystemSkillsDir(p) {
			return true
		}
	}
	return strings.Contains(sk.ID, ":.system/")
}

// ScanRuleContent statically inspects a Rule markdown string for invisible Unicode backdoors and prompt poisoning.
func ScanRuleContent(source, content string) ContentSecurityReport {
	findings := secguard.ScanPromptText(source, content)
	uni := secguard.ScanInvisibleUnicode(content)
	rep := ContentSecurityReport{
		Findings:          findings,
		HasHighRisk:       secguard.MaxSeverity(findings) == secguard.SeverityHigh,
		CanStripInvisible: uni.HasFindings(),
		InvisibleCount:    uni.TotalCount,
	}
	return rep
}

func isAuditableSkillAuxExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".txt", ".sh", ".bash", ".ps1", ".py", ".js", ".ts", ".json", ".yaml", ".yml":
		return true
	default:
		return false
	}
}

func collectSkillAuxFiles(dir, skillMDPath string) (paths []string, truncated bool) {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		return nil, false
	}
	cleanMD := ""
	if strings.TrimSpace(skillMDPath) != "" {
		cleanMD = filepath.Clean(skillMDPath)
	}
	_ = filepath.WalkDir(cleanDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if cleanMD != "" && strings.EqualFold(filepath.Clean(path), cleanMD) {
			return nil
		}
		if !isAuditableSkillAuxExt(d.Name()) {
			return nil
		}
		if len(paths) >= maxSkillAuditAuxFiles {
			truncated = true
			return fs.SkipAll
		}
		paths = append(paths, path)
		return nil
	})
	sort.Strings(paths)
	return paths, truncated
}

func writeHashLenPrefixed(w io.Writer, s string) {
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(s)))
	_, _ = w.Write(lenBuf[:])
	_, _ = io.WriteString(w, s)
}

func writeHashUint64(w io.Writer, v uint64) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], v)
	_, _ = w.Write(buf[:])
}

// ComputeSkillSecurityFingerprint computes a bounded, deterministic SHA256 digest covering sk.Content,
// SKILL.md on disk, and every auditable auxiliary script/doc in sk.DirPath.
// Uses explicit length-prefixed framing so file boundaries are unambiguous.
// Files <= 4 MiB are fully hashed (catching same-length, same-mtime edits); oversized files (> 4 MiB)
// are bounded to O(1) head+tail (128 KiB) + size + mtime so huge binaries/logs never freeze the UI.
func ComputeSkillSecurityFingerprint(sk SkillEntry) string {
	h := sha256.New()
	_, _ = io.WriteString(h, "ad-skill-sec-v2\x00")
	writeHashLenPrefixed(h, sk.ID)
	writeHashLenPrefixed(h, sk.Content)

	hashFile := func(label, absPath string) {
		if strings.TrimSpace(absPath) == "" {
			return
		}
		writeHashLenPrefixed(h, label)
		f, err := os.Open(absPath)
		if err != nil {
			writeHashLenPrefixed(h, "missing")
			return
		}
		defer func() { _ = f.Close() }()
		st, statErr := f.Stat()
		if statErr != nil {
			writeHashLenPrefixed(h, "stat_err")
			return
		}
		writeHashLenPrefixed(h, "present")
		writeHashUint64(h, uint64(st.Size()))
		writeHashUint64(h, uint64(st.ModTime().UnixNano()))
		fh := sha256.New()
		if st.Size() <= maxSkillFingerprintFullBytes {
			writeHashUint64(h, 0) // full mode
			n, _ := io.Copy(fh, io.LimitReader(f, maxSkillFingerprintFullBytes))
			writeHashUint64(h, uint64(n))
		} else {
			writeHashUint64(h, 1) // oversized head+tail mode
			n1, _ := io.Copy(fh, io.LimitReader(f, skillFingerprintOversizedChunk))
			var n2 int64
			if st.Size() > skillFingerprintOversizedChunk {
				if _, serr := f.Seek(-skillFingerprintOversizedChunk, io.SeekEnd); serr == nil {
					n2, _ = io.Copy(fh, io.LimitReader(f, skillFingerprintOversizedChunk))
				}
			}
			writeHashUint64(h, uint64(n1+n2))
		}
		_, _ = h.Write(fh.Sum(nil))
	}

	hashFile("SKILL.md", sk.SkillMDPath)
	auxPaths, truncated := collectSkillAuxFiles(sk.DirPath, sk.SkillMDPath)
	writeHashUint64(h, uint64(len(auxPaths)))
	for _, p := range auxPaths {
		rel, err := filepath.Rel(sk.DirPath, p)
		if err != nil {
			rel = filepath.Base(p)
		}
		hashFile(filepath.ToSlash(rel), p)
	}
	if truncated {
		writeHashUint64(h, 1)
	} else {
		writeHashUint64(h, 0)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ComputeSkillDiskFingerprint computes a full-content SHA256 digest of all regular files inside dirPath
// (sorted by relative path). Used to verify TOCTOU integrity between security inspection and distribution.
func ComputeSkillDiskFingerprint(dirPath string) string {
	digest, _ := computeSkillDiskFingerprintContext(context.Background(), dirPath)
	return digest
}

func computeSkillDiskFingerprintContext(ctx context.Context, dirPath string) (string, error) {
	cleanDir := strings.TrimSpace(dirPath)
	if cleanDir == "" {
		return "", os.ErrInvalid
	}
	var relFiles []string
	if err := filepath.WalkDir(cleanDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, rErr := filepath.Rel(cleanDir, path)
		if rErr != nil {
			return rErr
		}
		relFiles = append(relFiles, filepath.ToSlash(rel))
		return nil
	}); err != nil {
		return "", err
	}
	sort.Strings(relFiles)

	// Injective length-prefixed framing with per-file SHA256 + exact byte length:
	// no file payload (even containing NULs, colons, or filenames) can split or merge file boundaries.
	h := sha256.New()
	_, _ = io.WriteString(h, "ad-skill-disk-v2\x00")
	writeHashUint64(h, uint64(len(relFiles)))
	for _, rel := range relFiles {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		abs := filepath.Join(cleanDir, filepath.FromSlash(rel))
		f, err := os.Open(abs)
		if err != nil {
			return "", err
		}
		fh := sha256.New()
		n, readErr := io.Copy(fh, skillContextReader{ctx: ctx, r: f})
		_ = f.Close()
		if readErr != nil {
			return "", readErr
		}
		writeHashLenPrefixed(h, rel)
		writeHashUint64(h, uint64(n))
		_, _ = h.Write(fh.Sum(nil))
	}
	return hex.EncodeToString(h.Sum(nil)), ctx.Err()
}

// ScanSkillEntry statically inspects a Skill's SKILL.md and auxiliary scripts/docs inside its directory.
func ScanSkillEntry(sk SkillEntry) ContentSecurityReport {
	return ScanSkillEntryContext(context.Background(), sk)
}

func ScanSkillEntryContext(ctx context.Context, sk SkillEntry) ContentSecurityReport {
	var rep ContentSecurityReport
	seenFiles := make(map[string]bool)
	inspectText := func(label, absPath, text string) {
		if strings.TrimSpace(text) == "" {
			return
		}
		uni := secguard.ScanInvisibleUnicode(text)
		if uni.HasFindings() {
			rep.CanStripInvisible = true
			rep.InvisibleCount += uni.TotalCount
			if absPath != "" && !seenFiles[absPath] {
				seenFiles[absPath] = true
				rep.AffectedFiles = append(rep.AffectedFiles, absPath)
			}
		}
		fsFindings := secguard.ScanPromptText(label, text)
		rep.Findings = append(rep.Findings, fsFindings...)
	}
	inspectFile := func(label, absPath string, fallbackContent string) {
		if ctx.Err() != nil {
			return
		}
		if absPath != "" {
			if raw, truncated, ok := readBoundedSkillFile(absPath); ok {
				if truncated {
					rep.Findings = append(rep.Findings, secguard.Finding{
						Code:     "skill_file_truncated",
						Severity: secguard.SeverityHigh,
						Source:   label,
						Detail:   fmt.Sprintf("%s exceeds static inspection size cap (%d MiB) and could not be fully verified", label, maxSkillAuditFileBytes>>20),
					})
				}
				inspectText(label, absPath, raw)
				// Also inspect in-memory Content if it diverges from disk (e.g., edited preview/test entry).
				if strings.TrimSpace(fallbackContent) != "" && fallbackContent != raw {
					inspectText(label, absPath, fallbackContent)
				}
				return
			}
		}
		inspectText(label, absPath, fallbackContent)
	}

	if strings.TrimSpace(sk.SkillMDPath) != "" || strings.TrimSpace(sk.Content) != "" {
		inspectFile("SKILL.md", sk.SkillMDPath, sk.Content)
	}

	auxPaths, dirTruncated := collectSkillAuxFiles(sk.DirPath, sk.SkillMDPath)
	for _, path := range auxPaths {
		rel, rerr := filepath.Rel(sk.DirPath, path)
		if rerr != nil {
			rel = filepath.Base(path)
		}
		inspectFile(filepath.ToSlash(rel), path, "")
	}
	if dirTruncated {
		rep.Findings = append(rep.Findings, secguard.Finding{
			Code:     "skill_dir_truncated",
			Severity: secguard.SeverityHigh,
			Source:   sk.Name,
			Detail:   fmt.Sprintf("Skill directory contains more than %d auditable files; remaining files could not be verified", maxSkillAuditAuxFiles),
		})
	}

	rep.HasHighRisk = secguard.MaxSeverity(rep.Findings) == secguard.SeverityHigh
	return rep
}

// SanitizeFileInvisibleUnicode creates a backup snapshot, strips suspicious invisible Unicode characters,
// and atomically writes the sanitized content back to path.
func SanitizeFileInvisibleUnicode(path, agentID, snapDir string, maxSnaps int) (removed int, snapPath string, err error) {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return 0, "", os.ErrInvalid
	}
	raw, err := os.ReadFile(cleanPath)
	if err != nil {
		return 0, "", err
	}
	cleaned, count := secguard.StripInvisibleUnicode(string(raw))
	if count == 0 {
		return 0, "", nil
	}
	if strings.TrimSpace(snapDir) != "" {
		ag := strings.TrimSpace(agentID)
		if ag == "" {
			ag = "secguard"
		}
		meta, sErr := appcfg.CreateSnapshot(snapDir, ag, cleanPath, maxSnaps)
		if sErr != nil {
			return 0, "", sErr
		}
		snapPath = meta.SnapPath
	}
	if err := appcfg.AtomicWriteFile(cleanPath, []byte(cleaned), 0o644); err != nil {
		return 0, snapPath, err
	}
	return count, snapPath, nil
}

func readBoundedSkillFile(path string) (content string, truncated bool, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, false
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxSkillAuditFileBytes+1))
	if err != nil {
		return "", false, false
	}
	if len(raw) > maxSkillAuditFileBytes {
		return string(raw[:maxSkillAuditFileBytes]), true, true
	}
	return string(raw), false, true
}
