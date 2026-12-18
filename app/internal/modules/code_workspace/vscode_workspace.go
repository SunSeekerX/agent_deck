package codews

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type vscodeWorkspaceDoc struct {
	Folders []struct {
		Name string `json:"name"`
		Path string `json:"path"`
		URI  string `json:"uri"`
	} `json:"folders"`
}

// ParseVSCodeWorkspaceFile 解析标准 VS Code .code-workspace（支持 JSONC 注释与尾随逗号），
// 将相对路径基于工作区文件所在目录转为规范绝对路径并按路径去重。
func ParseVSCodeWorkspaceFile(wsFilePath string) ([]WorkspaceFolder, error) {
	cleanWS := filepath.Clean(strings.TrimSpace(wsFilePath))
	if cleanWS == "" || cleanWS == "." {
		return nil, fmt.Errorf("workspace file path is empty")
	}
	raw, err := os.ReadFile(cleanWS)
	if err != nil {
		return nil, fmt.Errorf("read workspace file: %w", err)
	}
	cleaned := stripJSONCommentsAndTrailingCommas(strings.TrimPrefix(string(raw), "\uFEFF"))
	var doc vscodeWorkspaceDoc
	if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
		return nil, fmt.Errorf("parse workspace file: %w", err)
	}

	baseDir := filepath.Dir(cleanWS)
	seen := make(map[string]bool, len(doc.Folders))
	out := make([]WorkspaceFolder, 0, len(doc.Folders))
	for _, entry := range doc.Folders {
		rawPath := strings.TrimSpace(entry.Path)
		if rawPath == "" && strings.TrimSpace(entry.URI) != "" {
			rawPath = resolveURIPath(entry.URI)
		}
		if rawPath == "" {
			continue
		}
		absPath := resolveWorkspaceFolderPath(baseDir, rawPath)
		normKey := canonicalPathKey(absPath)
		if normKey == "" || seen[normKey] {
			continue
		}
		seen[normKey] = true
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			name = filepath.Base(absPath)
		}
		out = append(out, WorkspaceFolder{
			ID:            FolderIDForPath(absPath),
			Name:          name,
			Path:          absPath,
			Source:        "vscode_workspace",
			WorkspaceFile: cleanWS,
		})
	}
	return out, nil
}

// FolderIDForPath 为项目目录路径生成稳定短 ID（便于持久化展开态与终端分组关联）
func FolderIDForPath(absPath string) string {
	key := canonicalPathKey(absPath)
	sum := sha1.Sum([]byte(key))
	return "wsf_" + hex.EncodeToString(sum[:])[:10]
}

// MergeWorkspaceFolders 将新导入的 .code-workspace 文件夹与用户既有手动项目无缝合并，保留置顶标记与自定义顺序。
func MergeWorkspaceFolders(existing []WorkspaceFolder, imported []WorkspaceFolder, wsFilePath string) []WorkspaceFolder {
	wsKey := canonicalPathKey(wsFilePath)
	pinnedByPath := make(map[string]bool, len(existing))
	lastByPath := make(map[string]string, len(existing))
	for _, f := range existing {
		k := canonicalPathKey(f.Path)
		if f.Pinned {
			pinnedByPath[k] = true
		}
		if f.LastOpenedAt != "" {
			lastByPath[k] = f.LastOpenedAt
		}
	}

	out := make([]WorkspaceFolder, 0, len(existing)+len(imported))
	seen := make(map[string]bool, len(existing)+len(imported))

	// 先保留手动添加与其他工作区来源的文件夹
	for _, f := range existing {
		if f.Source == "vscode_workspace" && canonicalPathKey(f.WorkspaceFile) == wsKey {
			continue
		}
		k := canonicalPathKey(f.Path)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, f)
	}

	for _, f := range imported {
		k := canonicalPathKey(f.Path)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		if pinnedByPath[k] {
			f.Pinned = true
		}
		if ts := lastByPath[k]; ts != "" {
			f.LastOpenedAt = ts
		}
		out = append(out, f)
	}
	return out
}

func resolveWorkspaceFolderPath(baseDir, raw string) string {
	if hid, rp, ok := ParseRemoteSSHURI(raw); ok {
		return BuildRemoteSSHURI(hid, rp)
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if s == "~" || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if s == "~" {
				s = home
			} else {
				s = filepath.Join(home, filepath.FromSlash(strings.ReplaceAll(s[2:], `\`, "/")))
			}
		}
	}
	if isWindowsDriveAbs(s) || strings.HasPrefix(s, `\\`) || strings.HasPrefix(s, "//") {
		return normalizeDisplayPath(s)
	}
	if filepath.IsAbs(s) {
		return normalizeDisplayPath(s)
	}
	relClean := strings.ReplaceAll(s, `\`, "/")
	if strings.TrimSpace(baseDir) == "" {
		return normalizeDisplayPath(filepath.FromSlash(relClean))
	}
	if isWindowsDriveAbs(baseDir) && !isWindowsRuntime() {
		baseSlash := strings.TrimRight(toPortableSlash(baseDir), "/")
		joined := baseSlash + "/" + relClean
		return normalizeDisplayPath(joined)
	}
	return normalizeDisplayPath(filepath.Join(baseDir, filepath.FromSlash(relClean)))
}

func isWindowsDriveAbs(p string) bool {
	if len(p) < 3 {
		return false
	}
	c := p[0]
	return ((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

// SamePath 判断两条工作区路径是否指向同一目录（Windows 盘符路径忽略大小写，WSL/Linux 路径严格区分大小写）
func SamePath(a, b string) bool {
	ka := canonicalPathKey(a)
	kb := canonicalPathKey(b)
	return ka != "" && ka == kb
}

// PathKey 供工作区文件保存队列复用与文件夹一致的路径判等规则。
func PathKey(p string) string {
	return canonicalPathKey(p)
}

func canonicalPathKey(p string) string {
	if hostID, rp, ok := ParseRemoteSSHURI(p); ok {
		return RemoteSSHScheme + hostID + rp
	}
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	norm := normalizeDisplayPath(trimmed)
	slash := toPortableSlash(norm)
	if isWSLUncSlash(slash) {
		return canonicalWSLUncKey(slash)
	}
	if runtime.GOOS == "windows" || isWindowsDriveAbs(norm) || isUNCPath(norm) {
		return strings.ToLower(slash)
	}
	return slash
}

func isWSLUncSlash(slash string) bool {
	low := strings.ToLower(slash)
	return strings.HasPrefix(low, "//wsl.localhost/") || strings.HasPrefix(low, "//wsl$/")
}

// canonicalWSLUncKey 仅对 //wsl.localhost/<distro> 主机与发行版名忽略大小写，Linux 内部路径严格保持原始大小写
func canonicalWSLUncKey(slash string) string {
	rest := strings.TrimPrefix(slash, "//")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		return strings.ToLower(slash)
	}
	host := strings.ToLower(parts[0])
	distro := strings.ToLower(parts[1])
	if len(parts) == 2 {
		return "//" + host + "/" + distro
	}
	return "//" + host + "/" + distro + "/" + strings.Join(parts[2:], "/")
}

// stripJSONCommentsAndTrailingCommas 剥离 JSONC 行注释、块注释与尾随逗号，保留字符串字面量原样
func stripJSONCommentsAndTrailingCommas(src string) string {
	var noComments strings.Builder
	noComments.Grow(len(src))
	inStr := false
	escaped := false
	for i := 0; i < len(src); i++ {
		ch := src[i]
		if inStr {
			noComments.WriteByte(ch)
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		if ch == '"' {
			inStr = true
			noComments.WriteByte(ch)
			continue
		}
		if ch == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				if i < len(src) {
					noComments.WriteByte('\n')
				}
				continue
			}
			if src[i+1] == '*' {
				i += 2
				for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
					i++
				}
				i++
				continue
			}
		}
		noComments.WriteByte(ch)
	}

	s := noComments.String()
	var out strings.Builder
	out.Grow(len(s))
	inStr = false
	escaped = false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inStr {
			out.WriteByte(ch)
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		if ch == '"' {
			inStr = true
			out.WriteByte(ch)
			continue
		}
		if ch == ',' {
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
				j++
			}
			if j < len(s) && (s[j] == '}' || s[j] == ']') {
				continue
			}
		}
		out.WriteByte(ch)
	}
	return out.String()
}
