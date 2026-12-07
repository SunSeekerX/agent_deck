package envmgr

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type pathDirFileEntry struct {
	name      string
	isSymlink bool
}

// buildConcurrentPathDirIndex performs ONE bounded concurrent os.ReadDir pass across all unique PATH
// directories, replacing O(C * P * E) sequential os.Stat calls in ScanCommandShadows with O(1) map lookups.
func buildConcurrentPathDirIndex(dirs []string, caseInsensitive bool) []map[string]pathDirFileEntry {
	idx := make([]map[string]pathDirFileEntry, len(dirs))
	if len(dirs) == 0 {
		return idx
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, dir := range dirs {
		wg.Add(1)
		go func(slot int, d string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			entries, err := os.ReadDir(d)
			if err != nil || len(entries) == 0 {
				return
			}
			files := make(map[string]pathDirFileEntry, len(entries))
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				name := e.Name()
				key := name
				if caseInsensitive {
					key = strings.ToLower(name)
				}
				files[key] = pathDirFileEntry{
					name:      name,
					isSymlink: e.Type()&fs.ModeSymlink != 0,
				}
			}
			idx[slot] = files
		}(i, dir)
	}
	wg.Wait()
	return idx
}

func scanCommandShadowsIndexed(
	state WinEnvState,
	watched []string,
	exts []string,
	caseInsensitive bool,
	skipCandidate func(cmd, fullPath string) bool,
	sortConflictsFirst bool,
) []CommandShadow {
	dirs := make([]string, 0, len(state.PathItems))
	seenDir := make(map[string]bool, len(state.PathItems))
	for _, it := range state.PathItems {
		if !it.Exists {
			continue
		}
		norm := NormalizePathKey(it.Expanded)
		if !caseInsensitive {
			norm = filepath.Clean(strings.TrimSpace(it.Expanded))
		}
		if norm == "" || seenDir[norm] {
			continue
		}
		seenDir[norm] = true
		dirs = append(dirs, it.Expanded)
	}

	dirIndex := buildConcurrentPathDirIndex(dirs, caseInsensitive)

	out := make([]CommandShadow, 0, len(watched))
	for _, cmd := range watched {
		var hits []string
		seenHit := map[string]bool{}
		for i, dir := range dirs {
			files := dirIndex[i]
			if len(files) == 0 {
				continue
			}
			for _, ext := range exts {
				lookupKey := cmd + ext
				if caseInsensitive {
					lookupKey = strings.ToLower(lookupKey)
				}
				ent, ok := files[lookupKey]
				if !ok {
					continue
				}
				cand := filepath.Join(dir, ent.name)
				if ent.isSymlink {
					info, err := os.Stat(cand)
					if err != nil || info.IsDir() {
						continue
					}
				}
				if skipCandidate != nil && skipCandidate(cmd, cand) {
					continue
				}
				norm := cand
				if caseInsensitive {
					norm = NormalizePathKey(cand)
				}
				if !seenHit[norm] {
					seenHit[norm] = true
					hits = append(hits, cand)
				}
				break // Highest-priority extension per directory wins
			}
		}
		if len(hits) == 0 {
			continue
		}
		out = append(out, CommandShadow{
			Command:     cmd,
			ActivePath:  hits[0],
			Candidates:  hits,
			HasConflict: len(hits) > 1,
		})
	}

	if sortConflictsFirst {
		sort.SliceStable(out, func(i, j int) bool {
			if out[i].HasConflict != out[j].HasConflict {
				return out[i].HasConflict
			}
			return false
		})
	}
	return out
}
