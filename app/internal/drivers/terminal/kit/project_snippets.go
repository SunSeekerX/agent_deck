package termkit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/kit/formats"
)

const (
	maxProjectSnippetWalkDepth = 24
	maxProjectSnippetCacheDirs = 512
)

var projectSnippetFileNames = [2]string{".deck_snippets.json", ".wt.json"}

// ProjectSnippet 表示从项目目录树向上自动发现的一条终端快捷命令片段。
type ProjectSnippet struct {
	Name        string `json:"name"`
	Input       string `json:"input"`
	Description string `json:"description,omitempty"`
	SourcePath  string `json:"-"`
}

type rawProjectSnippetsDoc struct {
	Snippets []struct {
		Name        string `json:"name"`
		Input       string `json:"input"`
		Description string `json:"description"`
	} `json:"snippets"`
}

type snippetFileCacheEntry struct {
	exists   bool
	modTime  time.Time
	size     int64
	snippets []ProjectSnippet
}

type snippetDirCacheEntry struct {
	dirModTime time.Time
	files      [2]snippetFileCacheEntry
}

var (
	projectSnippetCacheMu sync.RWMutex
	projectSnippetCache   = make(map[string]snippetDirCacheEntry)
)

// DiscoverProjectSnippets 复刻 Windows Terminal ActionMap.cpp:1254-1378 项目片段自动发现机制：
// 从 cwd 向上逐级遍历至磁盘根目录（深度上限 24 防符号链接环），每层依次读取 .deck_snippets.json 与 .wt.json
// （兼容 JSONC 注释与尾逗号），离 cwd 越近优先级越高，按 strings.ToLower(Name) 去重保留最近定义，
// 并内置按目录/文件 mtime 的缓存避免高频重复读盘与解析。
func DiscoverProjectSnippets(cwd string) []ProjectSnippet {
	start := strings.TrimSpace(cwd)
	if start == "" {
		return nil
	}
	dir := filepath.Clean(start)
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		dir = filepath.Dir(dir)
	}

	seen := make(map[string]bool)
	visited := make(map[string]bool)
	var out []ProjectSnippet

	for depth := 0; depth < maxProjectSnippetWalkDepth; depth++ {
		if dir == "" || visited[dir] {
			break
		}
		visited[dir] = true

		dirSnippets := loadDirProjectSnippetsCached(dir)
		for _, sn := range dirSnippets {
			key := strings.ToLower(strings.TrimSpace(sn.Name))
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, sn)
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return out
}

// SaveProjectSnippet 将单条片段原子合并写入 dir/.wt.json：
// 若目标文件已存在，完整保留原有其他顶层字段与其余片段，按 Name（忽略大小写）更新已有项或追加新项，
// 并采用临时文件原子替换落盘；若已有文件 JSON 语法损坏则返回错误绝不静默覆盖。
func SaveProjectSnippet(dir string, sn ProjectSnippet) (string, error) {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		return "", fmt.Errorf("project snippet target directory is empty")
	}
	cleanDir = filepath.Clean(cleanDir)

	name := strings.TrimSpace(sn.Name)
	if name == "" {
		return "", fmt.Errorf("project snippet name is required")
	}
	if sn.Input == "" {
		return "", fmt.Errorf("project snippet input is required")
	}

	targetPath := filepath.Join(cleanDir, ".wt.json")
	doc := make(map[string]any)

	raw, err := os.ReadFile(targetPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return "", err
		}
	} else {
		trimmed := strings.TrimSpace(strings.TrimPrefix(string(raw), "\uFEFF"))
		if trimmed != "" {
			cleaned := formats.StripJSONCComments(trimmed)
			if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
				return "", fmt.Errorf("parse existing %s: %w", targetPath, err)
			}
			if doc == nil {
				doc = make(map[string]any)
			}
		}
	}

	var existing []any
	if rawSnippets, exists := doc["snippets"]; exists && rawSnippets != nil {
		arr, ok := rawSnippets.([]any)
		if !ok {
			return "", fmt.Errorf("existing %s field \"snippets\" is not an array", targetPath)
		}
		existing = arr
	}

	updated := false
	for i, item := range existing {
		m, ok := item.(map[string]any)
		if !ok || m == nil {
			continue
		}
		curName, _ := m["name"].(string)
		if strings.EqualFold(strings.TrimSpace(curName), name) {
			m["name"] = name
			m["input"] = sn.Input
			if sn.Description != "" {
				m["description"] = sn.Description
			} else {
				delete(m, "description")
			}
			existing[i] = m
			updated = true
			break
		}
	}

	if !updated {
		entry := map[string]any{
			"name":  name,
			"input": sn.Input,
		}
		if sn.Description != "" {
			entry["description"] = sn.Description
		}
		existing = append(existing, entry)
	}
	doc["snippets"] = existing

	if err := writeJSONAtomic(targetPath, doc); err != nil {
		return "", err
	}
	invalidateProjectSnippetCacheDir(cleanDir)
	return targetPath, nil
}

func loadDirProjectSnippetsCached(dir string) []ProjectSnippet {
	dirInfo, err := os.Stat(dir)
	if err != nil || !dirInfo.IsDir() {
		invalidateProjectSnippetCacheDir(dir)
		return nil
	}
	dirMod := dirInfo.ModTime()

	projectSnippetCacheMu.RLock()
	cached, hasCached := projectSnippetCache[dir]
	projectSnippetCacheMu.RUnlock()

	var nextFiles [2]snippetFileCacheEntry
	dirty := !hasCached || !cached.dirModTime.Equal(dirMod)

	for i, fname := range projectSnippetFileNames {
		fullPath := filepath.Join(dir, fname)
		finfo, serr := os.Stat(fullPath)
		if serr != nil || finfo.IsDir() {
			nextFiles[i] = snippetFileCacheEntry{exists: false}
			if hasCached && cached.files[i].exists {
				dirty = true
			}
			continue
		}
		if hasCached &&
			cached.dirModTime.Equal(dirMod) &&
			cached.files[i].exists &&
			cached.files[i].modTime.Equal(finfo.ModTime()) &&
			cached.files[i].size == finfo.Size() {
			nextFiles[i] = cached.files[i]
			continue
		}
		parsed := parseProjectSnippetFile(fullPath)
		nextFiles[i] = snippetFileCacheEntry{
			exists:   true,
			modTime:  finfo.ModTime(),
			size:     finfo.Size(),
			snippets: parsed,
		}
		dirty = true
	}

	if dirty {
		projectSnippetCacheMu.Lock()
		if len(projectSnippetCache) >= maxProjectSnippetCacheDirs {
			projectSnippetCache = make(map[string]snippetDirCacheEntry)
		}
		projectSnippetCache[dir] = snippetDirCacheEntry{
			dirModTime: dirMod,
			files:      nextFiles,
		}
		projectSnippetCacheMu.Unlock()
	}

	total := len(nextFiles[0].snippets) + len(nextFiles[1].snippets)
	if total == 0 {
		return nil
	}
	out := make([]ProjectSnippet, 0, total)
	out = append(out, nextFiles[0].snippets...)
	out = append(out, nextFiles[1].snippets...)
	return out
}

func parseProjectSnippetFile(path string) []ProjectSnippet {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(raw), "\uFEFF"))
	if trimmed == "" {
		return nil
	}
	cleaned := formats.StripJSONCComments(trimmed)
	var doc rawProjectSnippetsDoc
	if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
		return nil
	}
	if len(doc.Snippets) == 0 {
		return nil
	}
	out := make([]ProjectSnippet, 0, len(doc.Snippets))
	for _, item := range doc.Snippets {
		name := strings.TrimSpace(item.Name)
		if name == "" || item.Input == "" {
			continue
		}
		out = append(out, ProjectSnippet{
			Name:        name,
			Input:       item.Input,
			Description: strings.TrimSpace(item.Description),
			SourcePath:  path,
		})
	}
	return out
}

func invalidateProjectSnippetCacheDir(dir string) {
	projectSnippetCacheMu.Lock()
	delete(projectSnippetCache, dir)
	projectSnippetCacheMu.Unlock()
}
