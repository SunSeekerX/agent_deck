package codews

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/core/config"
)

const DefaultMaxEditableFileBytes = 4 * 1024 * 1024 // 4 MiB 安全上限

var searchSkipDirs = map[string]bool{
	".git":          true,
	"node_modules":  true,
	".pnpm-store":   true,
	"dist":          true,
	"build":         true,
	"out":           true,
	"target":        true,
	"vendor":        true,
	".next":         true,
	".nuxt":         true,
	".vite":         true,
	"__pycache__":   true,
	".venv":         true,
	"venv":          true,
	".idea":         true,
	".agent_tmp":    true,
	"coverage":      true,
	".turbo":        true,
	".cache":        true,
}

// ListDirEntries 按需读取单层目录内容（目录置前、字母排序，绝不递归扫全盘）
func ListDirEntries(dirPath string, showHidden bool) ([]DirEntry, error) {
	clean := filepath.Clean(strings.TrimSpace(dirPath))
	if clean == "" || clean == "." {
		return nil, fmt.Errorf("directory path is empty")
	}
	rawEntries, err := os.ReadDir(clean)
	if err != nil {
		return nil, err
	}
	out := make([]DirEntry, 0, len(rawEntries))
	for _, de := range rawEntries {
		name := de.Name()
		hidden := strings.HasPrefix(name, ".")
		if !showHidden && name == ".git" {
			continue
		}
		var size int64
		if !de.IsDir() {
			if info, ierr := de.Info(); ierr == nil {
				size = info.Size()
			}
		}
		out = append(out, DirEntry{
			Name:   name,
			Path:   filepath.Join(clean, name),
			IsDir:  de.IsDir(),
			Size:   size,
			Ext:    strings.ToLower(filepath.Ext(name)),
			Hidden: hidden,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return NaturalLess(out[i].Name, out[j].Name)
	})
	return out, nil
}

// SearchWorkspaceFiles 在给定项目列表中有界检索匹配文件（自动跳过 node_modules / .git / target 等重目录）
func SearchWorkspaceFiles(folders []WorkspaceFolder, query string, maxResults int) []FileSearchHit {
	if maxResults <= 0 {
		maxResults = 60
	}
	q := strings.ToLower(strings.TrimSpace(query))
	const maxVisitedPerFolder = 4500

	hits := make([]FileSearchHit, 0, maxResults)
	for _, folder := range folders {
		root := filepath.Clean(strings.TrimSpace(folder.Path))
		if root == "" {
			continue
		}
		visited := 0
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if p != root && searchSkipDirs[strings.ToLower(d.Name())] {
					return filepath.SkipDir
				}
				return nil
			}
			visited++
			if visited > maxVisitedPerFolder {
				return fs.SkipAll
			}
			rel, rerr := filepath.Rel(root, p)
			if rerr != nil {
				rel = d.Name()
			}
			relSlash := filepath.ToSlash(rel)
			score := matchFileScore(d.Name(), relSlash, q)
			if score <= 0 {
				return nil
			}
			hits = append(hits, FileSearchHit{
				FolderID:   folder.ID,
				FolderName: folder.Name,
				RelPath:    relSlash,
				AbsPath:    p,
				FileName:   d.Name(),
				Score:      score,
			})
			if q == "" && len(hits) >= maxResults {
				return fs.SkipAll
			}
			return nil
		})
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		if len(hits[i].RelPath) != len(hits[j].RelPath) {
			return len(hits[i].RelPath) < len(hits[j].RelPath)
		}
		return strings.ToLower(hits[i].RelPath) < strings.ToLower(hits[j].RelPath)
	})
	if len(hits) > maxResults {
		hits = hits[:maxResults]
	}
	return hits
}

func matchFileScore(fileName, relPath, query string) int {
	if query == "" {
		return 10
	}
	lowName := strings.ToLower(fileName)
	lowRel := strings.ToLower(relPath)
	if lowName == query {
		return 100
	}
	if strings.HasPrefix(lowName, query) {
		return 80
	}
	if strings.Contains(lowName, query) {
		return 60
	}
	if strings.Contains(lowRel, query) {
		return 40
	}
	// 轻量空格多词匹配（如 "view agents"）
	tokens := strings.Fields(query)
	if len(tokens) > 1 {
		for _, tok := range tokens {
			if !strings.Contains(lowRel, tok) {
				return 0
			}
		}
		return 35
	}
	return 0
}

// ReadEditableTextFile 安全读取源码文本，自动拦截超大文件与二进制文件防止 UI 编辑器卡死
func ReadEditableTextFile(absPath string, maxBytes int64) (TextFileReadResult, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxEditableFileBytes
	}
	clean := filepath.Clean(strings.TrimSpace(absPath))
	info, err := os.Stat(clean)
	if err != nil {
		return TextFileReadResult{}, err
	}
	if info.IsDir() {
		return TextFileReadResult{}, fmt.Errorf("target path is a directory")
	}
	res := TextFileReadResult{
		Size:    info.Size(),
		ModTime: info.ModTime().UTC(),
	}
	if info.Size() > maxBytes {
		res.TooLarge = true
		return res, nil
	}
	raw, err := os.ReadFile(clean)
	if err != nil {
		return TextFileReadResult{}, err
	}
	probeLen := len(raw)
	if probeLen > 8192 {
		probeLen = 8192
	}
	if bytes.IndexByte(raw[:probeLen], 0) >= 0 {
		res.IsBinary = true
		return res, nil
	}
	res.Content = string(raw)
	return res, nil
}

// SaveTextFileAtomic 将编辑器内容原子写回目标源码文件并返回最新修改时间
func SaveTextFileAtomic(absPath, content string) (time.Time, error) {
	clean := filepath.Clean(strings.TrimSpace(absPath))
	if clean == "" || clean == "." {
		return time.Time{}, fmt.Errorf("file path is empty")
	}
	perm := os.FileMode(0o644)
	if info, err := os.Stat(clean); err == nil && !info.IsDir() {
		perm = info.Mode().Perm()
	}
	if err := appcfg.AtomicWriteFile(clean, []byte(content), perm); err != nil {
		return time.Time{}, err
	}
	if info, err := os.Stat(clean); err == nil {
		return info.ModTime().UTC(), nil
	}
	return time.Now().UTC(), nil
}

// DetectProjectQuickCommands 探测项目根目录下的常见脚本与测试命令（不执行任何子进程）
func DetectProjectQuickCommands(dirPath string) []ProjectQuickCommand {
	root := filepath.Clean(strings.TrimSpace(dirPath))
	if root == "" {
		return nil
	}
	var out []ProjectQuickCommand

	// 1. Node / pnpm / yarn package.json
	pkgPath := filepath.Join(root, "package.json")
	if raw, err := os.ReadFile(pkgPath); err == nil {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(raw, &pkg) == nil && len(pkg.Scripts) > 0 {
			runner := "npm run"
			if _, err := os.Stat(filepath.Join(root, "pnpm-lock.yaml")); err == nil {
				runner = "pnpm"
			} else if _, err := os.Stat(filepath.Join(root, "yarn.lock")); err == nil {
				runner = "yarn"
			}
			preferred := []string{"dev", "start", "build", "test", "lint", "typecheck", "check", "preview"}
			seen := map[string]bool{}
			for _, name := range preferred {
				if _, ok := pkg.Scripts[name]; ok {
					seen[name] = true
					out = append(out, ProjectQuickCommand{
						Label:     runner + " " + name,
						Command:   runner + " " + name,
						Source:    "package.json",
						PreferEnv: "win",
					})
				}
			}
			var rest []string
			for name := range pkg.Scripts {
				if !seen[name] {
					rest = append(rest, name)
				}
			}
			sort.Strings(rest)
			for _, name := range rest {
				if len(out) >= 10 {
					break
				}
				out = append(out, ProjectQuickCommand{
					Label:     runner + " " + name,
					Command:   runner + " " + name,
					Source:    "package.json",
					PreferEnv: "win",
				})
			}
		}
	}

	// 2. Go module
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
		out = append(out,
			ProjectQuickCommand{Label: "go test ./...", Command: "go test ./...", Source: "go.mod", PreferEnv: "win"},
			ProjectQuickCommand{Label: "go vet ./...", Command: "go vet ./...", Source: "go.mod", PreferEnv: "win"},
			ProjectQuickCommand{Label: "go build ./...", Command: "go build ./...", Source: "go.mod", PreferEnv: "win"},
		)
	}

	// 3. Rust Cargo
	if _, err := os.Stat(filepath.Join(root, "Cargo.toml")); err == nil {
		out = append(out,
			ProjectQuickCommand{Label: "cargo test", Command: "cargo test", Source: "cargo", PreferEnv: "win"},
			ProjectQuickCommand{Label: "cargo build", Command: "cargo build", Source: "cargo", PreferEnv: "win"},
		)
	}

	// 4. Python pyproject.toml
	if _, err := os.Stat(filepath.Join(root, "pyproject.toml")); err == nil {
		out = append(out,
			ProjectQuickCommand{Label: "pytest", Command: "pytest", Source: "pyproject", PreferEnv: "win"},
		)
	}

	return out
}

// LoadState 读取持久化工作台状态（文件不存在时返回默认配置）
func LoadState(path string) (CodeWorkspaceState, error) {
	st := DefaultState()
	clean := strings.TrimSpace(path)
	if clean == "" {
		return st, nil
	}
	raw, err := os.ReadFile(clean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return st, nil
		}
		return st, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return DefaultState(), err
	}
	st.Normalize()
	return st, nil
}

// SaveStateAtomic 将工作台状态原子持久化到磁盘
func SaveStateAtomic(path string, st CodeWorkspaceState) error {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return fmt.Errorf("workspace state path is empty")
	}
	st.Normalize()
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return appcfg.AtomicWriteFile(clean, data, 0o600)
}
