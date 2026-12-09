package uikit

import (
	"net/url"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 精选官方风格矢量图标，按 ID 惰性解析并缓存，实现 0ms init() 启动
var (
	envCustomSVGRaw = map[string]string{
		"nodejs":  `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="#5FA04E" d="M12 1.8 3.2 6.9v10.2L12 22.2l8.8-5.1V6.9L12 1.8z"/><path fill="#FFFFFF" d="M12 6.2 7 9.1v5.8l5 2.9 5-2.9V9.1L12 6.2zm0 2.2 2.9 1.7v3.4L12 15.2l-2.9-1.7v-3.4L12 8.4z"/></svg>`,
		"bun":     `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><ellipse cx="12" cy="13" rx="9" ry="7.2" fill="#FBF0DF" stroke="#D9A86C" stroke-width="1.4"/><circle cx="8.8" cy="12.2" r="1.25" fill="#231F20"/><circle cx="15.2" cy="12.2" r="1.25" fill="#231F20"/><ellipse cx="7.4" cy="14.2" rx="1.2" ry="0.7" fill="#F4A2B0"/><ellipse cx="16.6" cy="14.2" rx="1.2" ry="0.7" fill="#F4A2B0"/><path d="M10.5 14.3c.6.8 2.4.8 3 0" fill="none" stroke="#231F20" stroke-width="1.3" stroke-linecap="round"/></svg>`,
		"android": `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="#3DDC84" d="M17.6 11.48 19.44 8.3a.45.45 0 0 0-.16-.62.45.45 0 0 0-.62.16l-1.87 3.23a10.44 10.44 0 0 0-9.58 0L5.34 7.84a.45.45 0 0 0-.62-.16.45.45 0 0 0-.16.62l1.84 3.18A9.85 9.85 0 0 0 2 19.5h20a9.85 9.85 0 0 0-4.4-8.02zM7.5 16a1.1 1.1 0 1 1 0-2.2 1.1 1.1 0 0 1 0 2.2zm9 0a1.1 1.1 0 1 1 0-2.2 1.1 1.1 0 0 1 0 2.2z"/></svg>`,
		"github":  `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="currentColor" d="M12 2C6.48 2 2 6.58 2 12.24c0 4.52 2.87 8.35 6.84 9.7.5.1.68-.22.68-.49 0-.24-.01-1.05-.01-1.9-2.78.62-3.37-1.2-3.37-1.2-.45-1.18-1.11-1.5-1.11-1.5-.91-.64.07-.63.07-.63 1 .07 1.53 1.06 1.53 1.06.89 1.57 2.34 1.12 2.91.85.09-.66.35-1.12.63-1.38-2.22-.26-4.56-1.14-4.56-5.08 0-1.12.39-2.04 1.03-2.76-.1-.26-.45-1.3.1-2.72 0 0 .84-.28 2.75 1.05a9.35 9.35 0 0 1 5 0c1.91-1.33 2.75-1.05 2.75-1.05.55 1.42.2 2.46.1 2.72.64.72 1.03 1.64 1.03 2.76 0 3.95-2.34 4.82-4.57 5.07.36.32.68.94.68 1.9 0 1.37-.01 2.48-.01 2.82 0 .27.18.6.69.49A10.22 10.22 0 0 0 22 12.24C22 6.58 17.52 2 12 2z"/></svg>`,
		"winpkg":  `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="3" y="3" width="8.2" height="8.2" rx="1.2" fill="#00A4EF"/><rect x="12.8" y="3" width="8.2" height="8.2" rx="1.2" fill="#7FBA00"/><rect x="3" y="12.8" width="8.2" height="8.2" rx="1.2" fill="#FFB900"/><rect x="12.8" y="12.8" width="8.2" height="8.2" rx="1.2" fill="#F25022"/></svg>`,
	}
	envCustomSVGMu    sync.RWMutex
	envCustomSVGCache = map[string]*ui.SVG{}
)

// LoadEnvCustomSVG 按 ID 惰性解析并缓存内置开发环境定制矢量图标
func LoadEnvCustomSVG(id string) *ui.SVG {
	envCustomSVGMu.RLock()
	if cached, ok := envCustomSVGCache[id]; ok {
		envCustomSVGMu.RUnlock()
		return cached
	}
	envCustomSVGMu.RUnlock()

	raw, ok := envCustomSVGRaw[id]
	if !ok {
		return nil
	}
	parsed := ui.MustParseSVG([]byte(raw))
	envCustomSVGMu.Lock()
	if existing, ok := envCustomSVGCache[id]; ok {
		envCustomSVGMu.Unlock()
		return existing
	}
	envCustomSVGCache[id] = parsed
	envCustomSVGMu.Unlock()
	return parsed
}

// EnvBrandIconMap 将环境管理工具/软件 ID 映射至已内置的官方品牌图标库 (assets/brands/*)
var EnvBrandIconMap = map[string]string{
	"claude":            "claude",
	"claude_code":       "claude",
	"codex":             "codex",
	"codex_cli":         "codex",
	"codex_desktop":     "codex_desktop",
	"gemini":            "gemini",
	"gemini_cli":        "gemini",
	"opencode":          "opencode",
	"opencode_desktop":  "opencode_desktop",
	"cursor":            "cursor",
	"cursor_cli":        "cursor_cli",
	"cursor-agent":      "cursor_cli",
	"windsurf":          "windsurf",
	"zed":               "zed",
	"kiro":              "kiro",
	"kiro_cli":          "kiro_cli",
	"kiro-cli":          "kiro_cli",
	"antigravity":       "antigravity",
	"antigravity_cli":   "antigravity_cli",
	"agy":               "antigravity_cli",
	"goose_desktop":     "goose_desktop",
	"zcode_cli":         "zcode_cli",
	"openclaw_desktop":  "openclaw_desktop",
	"vscode":            "vscode_claude",
	"code":              "vscode_claude",
	"jetbrains":         "jetbrains",
	"jetbrains_toolbox": "jetbrains",
	"aws":               "amazon_q",
	"awscli":            "amazon_q",
	"warp":              "warp",
	"copilot":           "copilot",
}

// EnvFileIconMap 将语言运行时 / 包管理器 / 构建工具映射至随包内置的官方彩色文件类型 SVG
var EnvFileIconMap = map[string]string{
	"python":     "python",
	"python3":    "python",
	"pip":        "python",
	"pip3":       "python",
	"pipx":       "python",
	"pyenv":      "python",
	"go":         "go",
	"golang":     "go",
	"go_build":   "go",
	"go_mod":     "go_mod",
	"rust":       "rust",
	"rustup":     "rust",
	"rustc":      "rust",
	"cargo":      "cargo",
	"java":       "java",
	"jdk":        "java",
	"javac":      "java",
	"php":        "php",
	"dotnet":     "csharp",
	"csharp":     "csharp",
	"nuget":      "csharp",
	"swift":      "swift",
	"cpp":        "cpp",
	"c++":        "cpp",
	"mingw":      "cpp",
	"mingw_gcc":  "cpp",
	"gcc":        "cpp",
	"g++":        "cpp",
	"clang":      "cpp",
	"llvm":       "cpp",
	"msys2":      "shell",
	"cmake":      "cmake",
	"make":       "makefile",
	"ninja":      "makefile",
	"npm":        "npm",
	"npx":        "npm",
	"pnpm":       "pnpm",
	"yarn":       "yarn",
	"git":        "git",
	"git_bash":   "git",
	"gitbash":    "git",
	"lazygit":    "git",
	"pwsh":       "powershell",
	"powershell": "powershell",
	"wt":         "shell",
	"bash":       "shell",
	"zsh":        "shell",
	"docker":     "docker",
	"kotlin":     "kotlin",
	"dart":       "dart",
	"ruby":       "ruby",
	"zig":        "zig",
	"lua":        "lua",
	"typescript": "typescript",
	"javascript": "javascript",
	"sqlite":     "database",
	"postgresql": "database",
	"postgres":   "database",
	"psql":       "database",
}

// EnvStoreFaviconFallbackFileIcon 为走异步 favicon 拉取的商店软件提供拉取前/离线兜底的语义彩色 SVG
var EnvStoreFaviconFallbackFileIcon = map[string]string{
	"uv":         "python",
	"uv_tool":    "python",
	"deno":       "typescript",
	"composer":   "php",
	"gradle":     "java",
	"maven":      "java",
	"flutter":    "dart",
	"dbeaver":    "database",
	"postgresql": "database",
	"sqlite":     "database",
	"bruno":      "http",
	"postman":    "http",
	"kubectl":    "docker",
	"helm":       "docker",
	"k9s":        "docker",
	"terraform":  "config",
	"neovim":     "file",
	"sublime":    "file",
	"starship":   "shell",
	"jq":         "json",
	"mkcert":     "certificate",
}

// EnvStoreFaviconHostOverrides 为独立官网软件归一化高命中 favicon 域名
var EnvStoreFaviconHostOverrides = map[string]string{
	"uv":             "docs.astral.sh",
	"uv_tool":        "docs.astral.sh",
	"deno":           "deno.com",
	"composer":       "getcomposer.org",
	"scoop":          "scoop.sh",
	"gradle":         "gradle.org",
	"maven":          "maven.apache.org",
	"neovim":         "neovim.io",
	"sublime":        "www.sublimetext.com",
	"starship":       "starship.rs",
	"jq":             "jqlang.org",
	"dbeaver":        "dbeaver.io",
	"bruno":          "www.usebruno.com",
	"postman":        "www.postman.com",
	"postgresql":     "www.postgresql.org",
	"sqlite":         "www.sqlite.org",
	"kubectl":        "kubernetes.io",
	"helm":           "helm.sh",
	"k9s":            "k9scli.io",
	"terraform":      "www.terraform.io",
	"cloudflared":    "www.cloudflare.com",
	"tailscale":      "tailscale.com",
	"android_studio": "developer.android.com",
	"flutter":        "flutter.dev",
	"wireshark":      "www.wireshark.org",
	"ollama":         "ollama.com",
	"everything":     "www.voidtools.com",
	"argus":          "argustask.com",
	"devtoys":        "devtoys.app",
}

// EnvFaviconHostForStoreItem 解析工具商店条目的规范 favicon 主机名
func EnvFaviconHostForStoreItem(id, homepage string) string {
	key := strings.ToLower(strings.TrimSpace(id))
	if h, ok := EnvStoreFaviconHostOverrides[key]; ok {
		return h
	}
	u, err := url.Parse(strings.TrimSpace(homepage))
	if err != nil {
		return ""
	}
	h := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if h == "" || h == "localhost" || h == "127.0.0.1" || h == "github.com" || strings.HasSuffix(h, ".github.io") {
		return ""
	}
	return h
}

// RenderEnvNeutralTile 渲染统一中立圆角图标底座
func RenderEnvNeutralTile(p Palette, boxSize float32, drawInner func(inner float32)) {
	radius := max(float32(5), boxSize*0.25)
	tileBg := s.Hex("#FAFBFD")
	tileBorder := p.Border.Alpha(0.75)
	if p.Dark {
		tileBg = s.Hex("#1B2334")
		tileBorder = s.RGBA(255, 255, 255, 0.14)
	}
	ui.Box().Style(s.Width(boxSize), s.Height(boxSize), s.Radius(radius), s.Background(tileBg), s.BorderWidth(1), s.BorderColor(tileBorder), s.Overflow(s.Clip), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		drawInner(boxSize * 0.70)
	})
}

// RenderEnvCustomSVGIcon 渲染 Node.js / Bun / Android / GitHub / WinGet 等内置定制矢量图标
func RenderEnvCustomSVGIcon(p Palette, id string, boxSize float32) bool {
	var svg *ui.SVG
	mono := false
	switch id {
	case "node", "nodejs", "nvm", "nvm_windows", "fnm", "n":
		svg = LoadEnvCustomSVG("nodejs")
	case "bun":
		svg = LoadEnvCustomSVG("bun")
	case "android", "scrcpy":
		svg = LoadEnvCustomSVG("android")
	case "gh", "github":
		svg = LoadEnvCustomSVG("github")
		mono = true
	case "winget", "powertoys":
		svg = LoadEnvCustomSVG("winpkg")
	default:
		return false
	}
	if boxSize <= 16 {
		if mono {
			ui.Icon(svg).Style(s.Width(boxSize), s.Height(boxSize), s.TextColor(p.Text), s.NoShrink(true))
		} else {
			ui.Image(svg).Style(s.Width(boxSize), s.Height(boxSize), s.NoShrink(true))
		}
		return true
	}
	RenderEnvNeutralTile(p, boxSize, func(inner float32) {
		if mono {
			ui.Icon(svg).Style(s.Width(inner), s.Height(inner), s.TextColor(p.Text))
		} else {
			ui.Image(svg).Style(s.Width(inner), s.Height(inner))
		}
	})
	return true
}

// RenderEnvEmbeddedFileIcon 渲染随包内置的 Material 彩色文件类型图标
func RenderEnvEmbeddedFileIcon(p Palette, fileIconID string, boxSize float32) bool {
	if fileIconID == "" {
		return false
	}
	svg := LoadEmbeddedFileIconSVG(FileIconPackMaterial, p.Dark, fileIconID)
	if svg == nil {
		return false
	}
	if boxSize <= 16 {
		ui.Image(svg).Style(s.Width(boxSize), s.Height(boxSize), s.NoShrink(true))
		return true
	}
	RenderEnvNeutralTile(p, boxSize, func(inner float32) {
		ui.Image(svg).Style(s.Width(inner), s.Height(inner))
	})
	return true
}

// EnvToolIconCallbacks 注入工具图标渲染所需的异步 favicon 与本机 exe 图标查询回调
type EnvToolIconCallbacks struct {
	LookupFavicon func(SiteFaviconRequest) (ui.ImageSource, bool)
	LookupExeIcon func(exePath string) ui.ImageSource
}

// RenderEnvToolIcon 统一为开发环境管理中的语言运行时、工具链、包管理器、生态缓存与商店软件渲染高辨识图标
func RenderEnvToolIcon(p Palette, id, name, agentID, homepage, exePath string, boxSize float32, cb EnvToolIconCallbacks) {
	if agentID != "" {
		RenderAgentIcon(p, agentID, boxSize)
		return
	}
	key := strings.ToLower(strings.TrimSpace(id))
	key = strings.TrimPrefix(key, "cli:")

	if brandID, ok := EnvBrandIconMap[key]; ok {
		RenderAgentIcon(p, brandID, boxSize)
		return
	}

	if RenderEnvCustomSVGIcon(p, key, boxSize) {
		return
	}

	if fileIconID, ok := EnvFileIconMap[key]; ok {
		if RenderEnvEmbeddedFileIcon(p, fileIconID, boxSize) {
			return
		}
	}

	radius := max(float32(5), boxSize*0.25)
	if host := EnvFaviconHostForStoreItem(key, homepage); host != "" && cb.LookupFavicon != nil {
		if img, ok := cb.LookupFavicon(SiteFaviconRequest{Origin: FaviconOrigin("https://" + host), AllowThirdParty: EnvStoreFaviconHostOverrides[key] == host}); ok {
			if boxSize <= 16 {
				Image(img).Style(s.Width(boxSize), s.Height(boxSize), s.NoShrink(true))
			} else {
				RenderRelayBitmapTile(p, img, boxSize, radius)
			}
			return
		}
	}

	if exePath != "" && strings.HasSuffix(strings.ToLower(exePath), ".exe") && cb.LookupExeIcon != nil {
		if img := cb.LookupExeIcon(exePath); img != nil {
			if boxSize <= 16 {
				Image(img).Style(s.Width(boxSize), s.Height(boxSize), s.NoShrink(true))
			} else {
				RenderRelayBitmapTile(p, img, boxSize, radius)
			}
			return
		}
	}

	if fbIconID, ok := EnvStoreFaviconFallbackFileIcon[key]; ok {
		if RenderEnvEmbeddedFileIcon(p, fbIconID, boxSize) {
			return
		}
	}

	bg, fg := RelayMonogramColors(p, key+name)
	mono := RelayMonogramText(name, key)
	fontSz := max(float32(8.5), boxSize*0.38)
	ui.Box().Style(s.Width(boxSize), s.Height(boxSize), s.Radius(radius), s.Background(bg), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		ui.Text(mono).Style(s.FontSize(fontSz), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(fg), s.SingleLine(true))
	})
}

// EnvStoreCategoryIcon 为开发工具商店左侧 8 大分类提供统一语义图标
func EnvStoreCategoryIcon(catID string) *ui.SVG {
	switch catID {
	case "runtime":
		return IconCode
	case "pkg_build":
		return IconPackage
	case "editor_ide":
		return IconEdit
	case "git_shell":
		return IconTerminal
	case "db_api":
		return IconDisk
	case "cloud_devops":
		return IconGlobe
	case "mobile_sys":
		return IconEnv
	case "ai_collab":
		return IconSparkle
	default:
		return IconGrid
	}
}
