package codews

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ReplaceInText replaces all non-overlapping matches of opts.Query in text with replaceText.
// Line endings (\r\n or \n) are preserved, and regex mode expands capture references ($1, ${name}).
func ReplaceInText(text string, opts ContentSearchOptions, replaceText string) (updated string, count int, err error) {
	if text == "" || opts.Query == "" {
		return text, 0, nil
	}
	matcher, err := compileContentLineMatcher(opts)
	if err != nil {
		return text, 0, err
	}

	var out strings.Builder
	out.Grow(len(text))

	offset := 0
	for offset < len(text) {
		nl := strings.IndexByte(text[offset:], '\n')
		var rawLine, lineEnding string
		var nextOffset int
		if nl < 0 {
			rawLine = text[offset:]
			nextOffset = len(text)
		} else {
			rawLine = text[offset : offset+nl]
			lineEnding = "\n"
			nextOffset = offset + nl + 1
		}
		if strings.HasSuffix(rawLine, "\r") {
			rawLine = rawLine[:len(rawLine)-1]
			lineEnding = "\r" + lineEnding
		}

		replacedLine, n := replaceInLine(rawLine, matcher, opts.UseRegex, replaceText)
		count += n
		out.WriteString(replacedLine)
		out.WriteString(lineEnding)
		offset = nextOffset
	}
	if count == 0 {
		return text, 0, nil
	}
	return out.String(), count, nil
}

func replaceInLine(line string, matcher *contentLineMatcher, useRegex bool, replaceText string) (string, int) {
	if matcher == nil {
		return line, 0
	}
	if useRegex && matcher.re != nil {
		if line == "" && !matcher.reHasLineAnchor {
			return line, 0
		}
		subs := matcher.re.FindAllStringSubmatchIndex(line, -1)
		if len(subs) == 0 {
			return line, 0
		}
		var b strings.Builder
		last := 0
		count := 0
		for _, sub := range subs {
			if len(sub) < 2 || sub[1] < sub[0] {
				continue
			}
			if matcher.wholeWord && sub[1] > sub[0] && !isWholeWordMatchString(line, sub[0], sub[1]) {
				continue
			}
			b.WriteString(line[last:sub[0]])
			expanded := matcher.re.ExpandString(nil, replaceText, line, sub)
			b.Write(expanded)
			last = sub[1]
			count++
		}
		if count == 0 {
			return line, 0
		}
		b.WriteString(line[last:])
		return b.String(), count
	}
	if line == "" {
		return line, 0
	}

	matches := matcher.findMatchesInLine(line, -1)
	if len(matches) == 0 {
		return line, 0
	}
	var b strings.Builder
	last := 0
	for _, pair := range matches {
		b.WriteString(line[last:pair[0]])
		b.WriteString(replaceText)
		last = pair[1]
	}
	b.WriteString(line[last:])
	return b.String(), len(matches)
}

// countMatchesInText counts EVERY non-overlapping match in text using the exact same
// line-splitting and Unicode whole-word / zero-width regex rules as ReplaceInText.
func countMatchesInText(text string, matcher *contentLineMatcher) int {
	if text == "" || matcher == nil {
		return 0
	}
	total := 0
	offset := 0
	for offset < len(text) {
		nl := strings.IndexByte(text[offset:], '\n')
		var rawLine string
		var nextOffset int
		if nl < 0 {
			rawLine = text[offset:]
			nextOffset = len(text)
		} else {
			rawLine = text[offset : offset+nl]
			nextOffset = offset + nl + 1
		}
		rawLine = strings.TrimSuffix(rawLine, "\r")
		total += len(matcher.findMatchesInLine(rawLine, -1))
		offset = nextOffset
	}
	return total
}

// CollectWorkspaceReplaceTargets performs a complete, un-truncated scan across folders (honoring
// ScopeDir, ExtFilter, ExcludeFilter, and dirtyOverrides for unsaved open tabs) so Workspace Replace All
// is never limited by the 300-hit UI preview cap and always reports exact file and replacement counts.
func CollectWorkspaceReplaceTargets(
	ctx context.Context,
	folders []WorkspaceFolder,
	opts ContentSearchOptions,
	dirtyOverrides map[string]string,
) (filePaths []string, totalHits int, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Query == "" || len(folders) == 0 {
		return nil, 0, nil
	}
	matcher, err := compileContentLineMatcher(opts)
	if err != nil {
		return nil, 0, err
	}
	maxFileBytes := opts.MaxFileBytes
	if maxFileBytes <= 0 {
		maxFileBytes = DefaultContentSearchMaxFileBytes
	}
	extFilter := parseContentSearchExtFilter(opts.ExtFilter)
	excludePatterns := parseContentSearchExcludeFilter(opts.ExcludeFilter)
	scoped := resolveScopedSearchFolders(folders, opts.ScopeDir)

	dirtyNorm := make(map[string]string, len(dirtyOverrides))
	for p, txt := range dirtyOverrides {
		if strings.TrimSpace(p) != "" {
			dirtyNorm[PathKey(p)] = txt
		}
	}

	seen := make(map[string]bool)
	var buf bytes.Buffer
	for _, folder := range scoped {
		root := strings.TrimSpace(folder.Path)
		if root == "" {
			continue
		}
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if werr != nil {
				return nil
			}
			rel, rerr := filepath.Rel(root, p)
			if rerr != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			if d.IsDir() {
				if p != root {
					name := d.Name()
					if searchSkipDirs[strings.ToLower(name)] || matchContentSearchExclude(relSlash, true, excludePatterns) {
						return filepath.SkipDir
					}
				}
				return nil
			}
			if matchContentSearchExclude(relSlash, false, excludePatterns) {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(d.Name()))
			if len(extFilter) > 0 {
				if !extFilter[ext] {
					return nil
				}
			} else if contentSearchSkipExts[ext] {
				return nil
			}
			key := PathKey(p)
			if seen[key] {
				return nil
			}
			seen[key] = true

			if dirtyTxt, isDirty := dirtyNorm[key]; isDirty {
				if n := countMatchesInText(dirtyTxt, matcher); n > 0 {
					filePaths = append(filePaths, p)
					totalHits += n
				}
				return nil
			}

			data, tooLarge, rerr := readFileIntoPooledBuf(p, maxFileBytes, &buf)
			if rerr != nil || tooLarge || len(data) == 0 || bytes.IndexByte(data[:min(len(data), 4096)], 0) >= 0 {
				return nil
			}
			if !matcher.mightMatchBytes(data) {
				return nil
			}
			if n := countMatchesInText(string(data), matcher); n > 0 {
				filePaths = append(filePaths, p)
				totalHits += n
			}
			return nil
		})
	}
	return filePaths, totalHits, ctx.Err()
}

// ReplaceWorkspaceFiles applies ReplaceInText atomically across the specified unique file paths.
// Files present in skipPaths (e.g. tabs with unsaved in-memory edits) are skipped on disk so the caller
// can apply in-memory replacements without clobbering user drafts.
func ReplaceWorkspaceFiles(
	ctx context.Context,
	filePaths []string,
	opts ContentSearchOptions,
	replaceText string,
	skipPaths map[string]bool,
) (WorkspaceReplaceResult, error) {
	var res WorkspaceReplaceResult
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Query == "" || len(filePaths) == 0 {
		return res, nil
	}
	if _, err := compileContentLineMatcher(opts); err != nil {
		return res, err
	}
	maxBytes := opts.MaxFileBytes
	if maxBytes <= 0 {
		maxBytes = DefaultContentSearchMaxFileBytes
	}

	skipNorm := make(map[string]bool, len(skipPaths))
	for sp, v := range skipPaths {
		if v && strings.TrimSpace(sp) != "" {
			skipNorm[PathKey(sp)] = true
		}
	}

	seen := make(map[string]bool, len(filePaths))
	for _, rawPath := range filePaths {
		if ctx.Err() != nil {
			break
		}
		p := strings.TrimSpace(rawPath)
		if p == "" {
			continue
		}
		key := PathKey(p)
		if seen[key] || skipNorm[key] {
			continue
		}
		seen[key] = true

		info, err := os.Stat(p)
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", filepath.Base(p), err))
			continue
		}
		if info.IsDir() || info.Size() <= 0 || info.Size() > maxBytes {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", filepath.Base(p), err))
			continue
		}
		updated, n, err := ReplaceInText(string(raw), opts, replaceText)
		if err != nil {
			return res, err
		}
		if n == 0 || updated == string(raw) {
			continue
		}
		if err := atomicWriteFilePreserveMode(p, []byte(updated), info.Mode().Perm()); err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", filepath.Base(p), err))
			continue
		}
		res.FilesModified++
		res.TotalReplacements += n
		res.ModifiedPaths = append(res.ModifiedPaths, p)
	}
	return res, nil
}

func atomicWriteFilePreserveMode(path string, data []byte, perm os.FileMode) error {
	if perm == 0 {
		perm = 0o644
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".agentdeck-replace-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		// Best-effort on filesystems (like Windows/WSL DrvFs) where chmod may be a no-op or unsupported.
		_ = err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
