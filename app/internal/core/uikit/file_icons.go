package uikit

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"agent_deck/assets"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// FileIconPackID 标识内置的 MIT 开源文件/文件夹图标主题风格
type FileIconPackID string

const (
	FileIconPackMaterial   FileIconPackID = "material"
	FileIconPackCatppuccin FileIconPackID = "catppuccin"
)

var (
	fileIconCacheMu sync.RWMutex
	fileIconCache   = map[string]*ui.SVG{}
)

// ParseFileIconPack 将配置中的文件图标包名归一化为有效的 FileIconPackID
func ParseFileIconPack(raw string) FileIconPackID {
	if strings.EqualFold(strings.TrimSpace(raw), string(FileIconPackCatppuccin)) {
		return FileIconPackCatppuccin
	}
	return FileIconPackMaterial
}

// FileIconDirFor 返回指定图标包与明暗模式对应的内嵌目录路径
func FileIconDirFor(pack FileIconPackID, dark bool) string {
	if pack == FileIconPackCatppuccin {
		if dark {
			return "fileicons/catppuccin_mocha"
		}
		return "fileicons/catppuccin_latte"
	}
	return "fileicons/material"
}

// LoadEmbeddedFileIconSVG 按图标包、明暗模式与图标 ID 惰性解析并缓存内嵌 SVG
func LoadEmbeddedFileIconSVG(pack FileIconPackID, dark bool, iconID string) *ui.SVG {
	dir := FileIconDirFor(pack, dark)
	cacheKey := dir + "/" + iconID

	fileIconCacheMu.RLock()
	cached, ok := fileIconCache[cacheKey]
	fileIconCacheMu.RUnlock()
	if ok {
		return cached
	}

	raw, err := fs.ReadFile(assets.FileIconsFS, path.Join(dir, iconID+".svg"))
	if err != nil {
		fileIconCacheMu.Lock()
		fileIconCache[cacheKey] = nil
		fileIconCacheMu.Unlock()
		return nil
	}
	parsed, err := ui.ParseSVG(raw)
	if err != nil {
		fileIconCacheMu.Lock()
		fileIconCache[cacheKey] = nil
		fileIconCacheMu.Unlock()
		return nil
	}

	fileIconCacheMu.Lock()
	fileIconCache[cacheKey] = parsed
	fileIconCacheMu.Unlock()
	return parsed
}

// ResolveFolderIconID 根据目录名、是否为工作区根目录及展开态返回语义文件夹图标 ID
func ResolveFolderIconID(name string, isRoot, open bool) string {
	low := strings.ToLower(strings.TrimSpace(name))
	trimmed := strings.TrimPrefix(low, ".")
	trimmed = strings.TrimPrefix(trimmed, "_")

	base := ""
	switch low {
	case ".claude", "claude":
		base = "folder_claude"
	case ".cursor", "cursor":
		base = "folder_cursor"
	case ".vscode", "vscode":
		base = "folder_vscode"
	case ".github":
		base = "folder_github"
	case ".git":
		base = "folder_git"
	case "node_modules":
		base = "folder_node"
	case ".agent_tmp":
		base = "folder_temp"
	}

	if base == "" {
		switch trimmed {
		case "src", "source", "sources":
			base = "folder_src"
		case "app", "apps", "cmd", "internal":
			base = "folder_app"
		case "api", "apis", "endpoints", "graphql":
			base = "folder_api"
		case "server", "server_go", "backend", "services", "service":
			base = "folder_server"
		case "client", "frontend", "web", "server_admin_ui":
			base = "folder_client"
		case "components", "component", "widgets", "ui":
			base = "folder_components"
		case "views", "view", "pages", "screens", "layouts":
			base = "folder_views"
		case "config", "configs", "cfg", "settings", "conf":
			base = "folder_config"
		case "docs", "doc", "documentation", "notes":
			base = "folder_docs"
		case "test", "tests", "spec", "specs", "e2e", "testing":
			base = "folder_test"
		case "assets", "resources", "res", "static", "media":
			base = "folder_assets"
		case "public", "www", "wwwroot":
			base = "folder_public"
		case "images", "img", "icons", "fileicons", "brands", "svg", "logos", "screenshots":
			base = "folder_images"
		case "fonts", "font":
			base = "folder_fonts"
		case "styles", "style", "css", "scss", "themes", "theme":
			base = "folder_styles"
		case "scripts", "script", "bin", "tools", "dev_tools":
			base = "folder_scripts"
		case "utils", "util", "helpers", "helper", "shared", "common":
			base = "folder_utils"
		case "lib", "libs", "vendor", "third_party":
			base = "folder_lib"
		case "packages", "pkg", "pkgs", "modules", "mods", "crates":
			base = "folder_packages"
		case "dist", "build", "out", "target", "release", "output", "next", "nuxt":
			base = "folder_dist"
		case "docker":
			base = "folder_docker"
		case "db", "database", "sql", "migrations", "prisma", "storage", "data", "server_data":
			base = "folder_database"
		case "i18n", "locales", "locale", "lang", "langs", "catalogs", "translations":
			base = "folder_i18n"
		case "hooks", "composables":
			base = "folder_hooks"
		case "types", "typings", "models", "schema", "schemas", "entities":
			base = "folder_types"
		case "tmp", "temp", "cache", "logs", "log":
			base = "folder_temp"
		case "admin":
			base = "folder_admin"
		case "core", "engine", "kernel", "runtime":
			base = "folder_core"
		case "routes", "router", "routers":
			base = "folder_routes"
		case "middleware", "middlewares", "interceptors":
			base = "folder_middleware"
		case "plugins", "plugin", "extensions", "addons":
			base = "folder_plugins"
		}
	}

	if base == "" {
		if isRoot {
			base = "folder_root"
		} else {
			base = "folder"
		}
	}
	if open {
		return base + "_open"
	}
	return base
}

// ResolveFileIconID 按精确文件名 > 复合后缀/前缀 > 扩展名三级规则解析彩色文件图标 ID
func ResolveFileIconID(name string) string {
	base := strings.ToLower(strings.TrimSpace(filepath.Base(name)))
	if base == "" {
		return "file"
	}

	switch base {
	case "go.mod", "go.sum", "go.work", "go.work.sum":
		return "go_mod"
	case "package.json":
		return "package_json"
	case "package-lock.json", ".npmrc", ".npmignore":
		return "npm"
	case "pnpm-lock.yaml", "pnpm-workspace.yaml", ".pnpmfile.cjs":
		return "pnpm"
	case "yarn.lock", ".yarnrc", ".yarnrc.yml":
		return "yarn"
	case "tsconfig.json", "jsconfig.json":
		return "tsconfig"
	case "dockerfile", ".dockerignore":
		return "docker"
	case "docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml":
		return "docker_compose"
	case "makefile", "gnumakefile":
		return "makefile"
	case "jenkinsfile":
		return "makefile"
	case "cmakelists.txt":
		return "cmake"
	case "cargo.toml", "cargo.lock":
		return "cargo"
	case "readme.md", "readme.txt", "readme":
		return "readme"
	case "changelog.md", "changelog.txt", "changelog":
		return "changelog"
	case "license", "license.md", "license.txt", "copying":
		return "license"
	case "claude.md", "claude_global.md":
		return "claude"
	case "gemini.md":
		return "gemini"
	case "agents.md", "copilot-instructions.md":
		return "copilot"
	case ".cursorrules", ".cursorignore":
		return "cursor"
	case ".gitignore", ".gitattributes", ".gitmodules", ".gitkeep":
		return "git"
	case ".env":
		return "env"
	case ".eslintrc", ".eslintrc.js", ".eslintrc.cjs", ".eslintrc.json", ".eslintrc.yml":
		return "eslint"
	case ".prettierrc", ".prettierrc.js", ".prettierrc.json", ".prettierrc.yml", ".prettierignore":
		return "prettier"
	case ".editorconfig":
		return "config"
	}

	switch {
	case strings.HasSuffix(base, ".code-workspace"):
		return "vscode"
	case strings.HasSuffix(base, ".deck_ws.json") || strings.HasSuffix(base, ".deckws") || strings.HasSuffix(base, ".adws"):
		return "config"
	case strings.HasPrefix(base, ".env."):
		return "env"
	case strings.HasPrefix(base, "dockerfile."):
		return "docker"
	case strings.HasPrefix(base, "jenkinsfile.") || strings.HasPrefix(base, "jenkinsfile_") || strings.HasPrefix(base, "jenkinsfile-") || strings.HasSuffix(base, ".jenkinsfile"):
		return "makefile"
	case strings.HasPrefix(base, "docker-compose.") || strings.HasPrefix(base, "compose."):
		return "docker_compose"
	case strings.HasPrefix(base, "tsconfig.") && strings.HasSuffix(base, ".json"):
		return "tsconfig"
	case strings.HasPrefix(base, "vite.config."):
		return "vite"
	case strings.HasPrefix(base, "webpack.config."):
		return "webpack"
	case strings.HasPrefix(base, "tailwind.config."):
		return "tailwind"
	case strings.HasPrefix(base, "eslint.config."):
		return "eslint"
	case strings.HasPrefix(base, "prettier.config."):
		return "prettier"
	case strings.HasSuffix(base, ".test.ts") || strings.HasSuffix(base, ".spec.ts") || strings.HasSuffix(base, ".test.tsx") || strings.HasSuffix(base, ".spec.tsx"):
		return "test_ts"
	case strings.HasSuffix(base, ".test.js") || strings.HasSuffix(base, ".spec.js") || strings.HasSuffix(base, ".test.jsx") || strings.HasSuffix(base, ".spec.jsx"):
		return "test_js"
	}

	ext := strings.ToLower(filepath.Ext(base))
	switch ext {
	case ".go":
		return "go"
	case ".ts", ".mts", ".cts":
		return "typescript"
	case ".tsx":
		return "tsx"
	case ".js", ".mjs", ".cjs":
		return "javascript"
	case ".jsx":
		return "jsx"
	case ".vue":
		return "vue"
	case ".svelte":
		return "svelte"
	case ".astro":
		return "astro"
	case ".html", ".htm":
		return "html"
	case ".css":
		return "css"
	case ".scss", ".sass", ".less":
		return "sass"
	case ".json", ".jsonc", ".jsonl", ".ndjson":
		return "json"
	case ".toml":
		return "toml"
	case ".yaml", ".yml":
		return "yaml"
	case ".xml", ".plist", ".xaml":
		return "xml"
	case ".ini", ".conf", ".cfg", ".properties", ".rc":
		return "config"
	case ".env":
		return "env"
	case ".py", ".pyw", ".pyi":
		return "python"
	case ".rs":
		return "rust"
	case ".java", ".groovy", ".gvy", ".gy", ".gsh", ".gradle":
		return "java"
	case ".kt", ".kts":
		return "kotlin"
	case ".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx":
		return "cpp"
	case ".c", ".h":
		return "c"
	case ".cs":
		return "csharp"
	case ".php":
		return "php"
	case ".rb":
		return "ruby"
	case ".swift":
		return "swift"
	case ".dart":
		return "dart"
	case ".lua":
		return "lua"
	case ".zig":
		return "zig"
	case ".sh", ".bash", ".zsh", ".fish":
		return "shell"
	case ".ps1", ".psm1", ".psd1":
		return "powershell"
	case ".bat", ".cmd":
		return "batch"
	case ".sql", ".db", ".sqlite", ".sqlite3", ".duckdb":
		return "database"
	case ".graphql", ".gql":
		return "graphql"
	case ".proto":
		return "proto"
	case ".prisma":
		return "prisma"
	case ".md", ".mdx", ".markdown":
		return "markdown"
	case ".txt":
		return "text"
	case ".pdf":
		return "pdf"
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".avif":
		return "image"
	case ".svg":
		return "svg"
	case ".mp4", ".mov", ".mkv", ".webm", ".avi":
		return "video"
	case ".mp3", ".wav", ".flac", ".ogg", ".m4a":
		return "audio"
	case ".ttf", ".otf", ".woff", ".woff2":
		return "font"
	case ".zip", ".tar", ".gz", ".tgz", ".7z", ".rar", ".xz", ".zst", ".bz2":
		return "zip"
	case ".exe", ".msi":
		return "exe"
	case ".dll", ".so", ".dylib", ".wasm", ".bin", ".syso":
		return "binary"
	case ".lock", ".sum":
		return "lock"
	case ".key", ".pem", ".pub":
		return "key"
	case ".crt", ".cer", ".p12", ".pfx":
		return "certificate"
	case ".log":
		return "log"
	case ".csv", ".tsv", ".xlsx":
		return "csv"
	case ".diff", ".patch":
		return "diff"
	case ".http", ".rest":
		return "http"
	}
	return "file"
}

// RenderFolderIcon 在原生 GPU 画布上渲染彩色语义文件夹图标（自动跟随 Material / Catppuccin 与日夜模式）
func RenderFolderIcon(p Palette, pack FileIconPackID, name string, isRoot, open bool, size float32) {
	iconID := ResolveFolderIconID(name, isRoot, open)
	if pack == FileIconPackMaterial {
		if iconID == "folder_root" {
			iconID = "folder"
		} else if iconID == "folder_root_open" {
			iconID = "folder_open"
		}
	}
	svg := LoadEmbeddedFileIconSVG(pack, p.Dark, iconID)
	if svg == nil {
		fallbackID := "folder"
		if open {
			fallbackID = "folder_open"
		}
		svg = LoadEmbeddedFileIconSVG(pack, p.Dark, fallbackID)
	}
	if svg != nil {
		ui.Image(svg).Style(s.Width(size), s.Height(size), s.NoShrink(true))
		return
	}
	ui.Icon(IconFolder).Style(s.Width(size), s.Height(size), s.TextColor(p.Accent), s.NoShrink(true))
}

// RenderFileIcon 在原生 GPU 画布上渲染彩色语言/格式文件图标（自动跟随 Material / Catppuccin 与日夜模式）
func RenderFileIcon(p Palette, pack FileIconPackID, name string, size float32) {
	iconID := ResolveFileIconID(name)
	svg := LoadEmbeddedFileIconSVG(pack, p.Dark, iconID)
	if svg == nil {
		svg = LoadEmbeddedFileIconSVG(pack, p.Dark, "file")
	}
	if svg != nil {
		ui.Image(svg).Style(s.Width(size), s.Height(size), s.NoShrink(true))
		return
	}
	ui.Icon(IconFile).Style(s.Width(size), s.Height(size), s.TextColor(p.TextMuted), s.NoShrink(true))
}

// ValidateAllEmbeddedFileIcons 遍历并解析全部内嵌的 MIT SVG，供单测确保零损坏或零解析错误
func ValidateAllEmbeddedFileIcons() (int, error) {
	dirs := []string{
		"fileicons/material",
		"fileicons/catppuccin_latte",
		"fileicons/catppuccin_mocha",
	}
	total := 0
	for _, dir := range dirs {
		entries, err := fs.ReadDir(assets.FileIconsFS, dir)
		if err != nil {
			return total, fmt.Errorf("read %s: %w", dir, err)
		}
		if len(entries) == 0 {
			return total, fmt.Errorf("empty icon dir %s", dir)
		}
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".svg") {
				continue
			}
			raw, rerr := fs.ReadFile(assets.FileIconsFS, path.Join(dir, ent.Name()))
			if rerr != nil {
				return total, fmt.Errorf("read %s/%s: %w", dir, ent.Name(), rerr)
			}
			if _, perr := ui.ParseSVG(raw); perr != nil {
				return total, fmt.Errorf("parse %s/%s: %w", dir, ent.Name(), perr)
			}
			total++
		}
	}
	return total, nil
}
