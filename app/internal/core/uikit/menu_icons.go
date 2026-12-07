package uikit

import (
	"path"
	"strings"
	"sync"

	"agent_deck/assets"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type svgMenuIconKey struct {
	svg      *ui.SVG
	template bool
}

var (
	menuIconMu         sync.RWMutex
	svgMenuIconCache   = map[svgMenuIconKey]*mygo.MenuIcon{}
	osMenuIconCache    = map[string]*mygo.MenuIcon{}
	agentMenuIconCache = map[string]*mygo.MenuIcon{}
	toolMenuIconCache  = map[string]*mygo.MenuIcon{}
)

// ResolveOSFamilyFromName 根据系统名或 WSL 发行版名称推断内置操作系统图标族名
func ResolveOSFamilyFromName(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	if low == "" {
		return "linux"
	}
	low = strings.TrimPrefix(low, "wsl:")
	low = strings.TrimPrefix(low, "wsl")
	low = strings.TrimSpace(strings.TrimLeft(low, "·-: "))
	switch {
	case low == "win" || low == "windows" || strings.Contains(low, "windows 11") || low == "windows11":
		return "windows11"
	case strings.Contains(low, "windows 10") || low == "windows10":
		return "windows10"
	case strings.Contains(low, "win"):
		return "windows11"
	case strings.Contains(low, "ubuntu"):
		return "ubuntu"
	case strings.Contains(low, "debian"):
		return "debian"
	case strings.Contains(low, "arch"):
		return "arch"
	case strings.Contains(low, "fedora"):
		return "fedora"
	case strings.Contains(low, "kali"):
		return "kali"
	case strings.Contains(low, "alpine"):
		return "alpine"
	case strings.Contains(low, "suse"):
		return "opensuse"
	case strings.Contains(low, "nix"):
		return "nixos"
	case strings.Contains(low, "manjaro"):
		return "manjaro"
	case strings.Contains(low, "rocky"):
		return "rocky"
	case strings.Contains(low, "alma"):
		return "almalinux"
	case strings.Contains(low, "centos"):
		return "centos"
	case strings.Contains(low, "redhat") || strings.Contains(low, "rhel"):
		return "redhat"
	case strings.Contains(low, "gentoo"):
		return "gentoo"
	case strings.Contains(low, "mint"):
		return "mint"
	case strings.Contains(low, "pop"):
		return "popos"
	case strings.Contains(low, "freebsd"):
		return "freebsd"
	case strings.Contains(low, "mac") || strings.Contains(low, "darwin"):
		return "macos"
	case strings.Contains(low, "docker"):
		return "docker"
	default:
		return "linux"
	}
}

// MenuIconForSVG 返回单色模板矢量图标对应的缓存 MenuIcon（自动随菜单明暗、高亮与 Danger 状态着色）
func MenuIconForSVG(svg *ui.SVG) ui.MenuIcon {
	return menuIconForSVGMode(svg, true)
}

// MenuIconForSVGColor 返回保留原色的矢量图标缓存 MenuIcon
func MenuIconForSVGColor(svg *ui.SVG) ui.MenuIcon {
	return menuIconForSVGMode(svg, false)
}

func menuIconForSVGMode(svg *ui.SVG, template bool) ui.MenuIcon {
	if svg == nil {
		return nil
	}
	key := svgMenuIconKey{svg: svg, template: template}
	menuIconMu.RLock()
	cached, ok := svgMenuIconCache[key]
	menuIconMu.RUnlock()
	if ok {
		if cached == nil {
			return nil
		}
		return cached
	}

	built, err := mygo.NewMenuIconSVG(svg, template)
	if err != nil {
		built = nil
	}
	menuIconMu.Lock()
	svgMenuIconCache[key] = built
	menuIconMu.Unlock()
	if built == nil {
		return nil
	}
	return built
}

// MenuIconForOS 返回指定操作系统或 WSL 发行版对应的官方品牌 MenuIcon（带缓存，零热路径开销）
func MenuIconForOS(osFamily string) ui.MenuIcon {
	key := strings.ToLower(strings.TrimSpace(osFamily))
	switch key {
	case "", "win", "windows":
		key = "windows11"
	}
	if _, ok := osIconRegistry[key]; !ok {
		key = ResolveOSFamilyFromName(key)
	}

	menuIconMu.RLock()
	cached, ok := osMenuIconCache[key]
	menuIconMu.RUnlock()
	if ok {
		if cached == nil {
			return nil
		}
		return cached
	}

	ico := LookupOSIcon(key)
	var built *mygo.MenuIcon
	if ico != nil && ico.SVG != nil {
		if m, err := mygo.NewMenuIconSVG(ico.SVG, ico.Spec.Mono); err == nil {
			built = m
		}
	}
	menuIconMu.Lock()
	osMenuIconCache[key] = built
	menuIconMu.Unlock()
	if built == nil {
		return nil
	}
	return built
}

// MenuIconForTool 返回常见开发工具（vscode / powershell / shell / git / cmd）的官方语义 MenuIcon
func MenuIconForTool(toolID string) ui.MenuIcon {
	key := strings.ToLower(strings.TrimSpace(toolID))
	if key == "" {
		return MenuIconForSVG(IconTerminal)
	}
	if key == "cmd" {
		return MenuIconForSVG(IconTerminal)
	}

	menuIconMu.RLock()
	cached, ok := toolMenuIconCache[key]
	menuIconMu.RUnlock()
	if ok {
		if cached == nil {
			return nil
		}
		return cached
	}

	var built *mygo.MenuIcon
	if svg := LoadEmbeddedFileIconSVG(FileIconPackMaterial, false, key); svg != nil {
		if m, err := mygo.NewMenuIconSVG(svg, false); err == nil {
			built = m
		}
	}
	if built == nil {
		if m, err := mygo.NewMenuIconSVG(IconTerminal, true); err == nil {
			built = m
		}
	}
	menuIconMu.Lock()
	toolMenuIconCache[key] = built
	menuIconMu.Unlock()
	if built == nil {
		return nil
	}
	return built
}

// MenuIconForAgent 返回各 AI Agent 官方品牌图标对应的缓存 MenuIcon（支持 PNG 与彩色/单色 SVG）
func MenuIconForAgent(agentID string) ui.MenuIcon {
	key := strings.ToLower(strings.TrimSpace(agentID))
	switch key {
	case "", "shell":
		return MenuIconForTool("shell")
	case "agy":
		key = "antigravity"
	case "grok":
		key = "grokbuild"
	}

	menuIconMu.RLock()
	cached, ok := agentMenuIconCache[key]
	menuIconMu.RUnlock()
	if ok {
		if cached == nil {
			return nil
		}
		return cached
	}

	ico := LookupBrandIcon(key)
	var built *mygo.MenuIcon
	if ico != nil {
		switch ico.Spec.Kind {
		case BrandSVGMono, BrandSVGDarkTile:
			if ico.SVG != nil {
				if m, err := mygo.NewMenuIconSVG(ico.SVG, true); err == nil {
					built = m
				}
			}
		case BrandSVGColor, BrandSVGFullBleed:
			if ico.SVG != nil {
				if m, err := mygo.NewMenuIconSVG(ico.SVG, false); err == nil {
					built = m
				}
			}
		case BrandPNGFullBleed, BrandPNGNeutral:
			if raw, err := assets.BrandsFS.ReadFile(path.Join("brands", ico.Spec.File)); err == nil {
				if m, err := mygo.NewMenuIcon(raw, false); err == nil {
					built = m
				}
			}
		case BrandPNGLightTile:
			if raw, err := assets.BrandsFS.ReadFile(path.Join("brands", ico.Spec.File)); err == nil {
				if m, err := mygo.NewMenuIcon(raw, true); err == nil {
					built = m
				}
			}
		}
	}
	if built == nil {
		if m, err := mygo.NewMenuIconSVG(IconSparkle, true); err == nil {
			built = m
		}
	}
	menuIconMu.Lock()
	agentMenuIconCache[key] = built
	menuIconMu.Unlock()
	if built == nil {
		return nil
	}
	return built
}

// MenuIconForShellProfile 按终端 Profile 的环境类型、Shell 名称与发行版返回最贴切的彩色/语义 MenuIcon
func MenuIconForShellProfile(kind, name, program, osFamily string) ui.MenuIcon {
	lowKind := strings.ToLower(strings.TrimSpace(kind))
	lowName := strings.ToLower(strings.TrimSpace(name))
	lowProg := strings.ToLower(strings.TrimSpace(program))

	if lowKind == "wsl" {
		fam := strings.TrimSpace(osFamily)
		if fam == "" {
			fam = ResolveOSFamilyFromName(name)
		}
		return MenuIconForOS(fam)
	}
	if strings.Contains(lowName, "powershell") || strings.Contains(lowProg, "pwsh") || strings.Contains(lowProg, "powershell") {
		return MenuIconForTool("powershell")
	}
	if strings.Contains(lowName, "git") || strings.Contains(lowProg, `\git\`) || strings.Contains(lowProg, "/git/") {
		return MenuIconForTool("git")
	}
	if strings.Contains(lowName, "command prompt") || strings.Contains(lowName, "cmd") || strings.HasSuffix(lowProg, "cmd.exe") || lowProg == "cmd" {
		return MenuIconForTool("shell")
	}
	if lowKind == "windows" {
		fam := strings.TrimSpace(osFamily)
		if fam == "" {
			fam = "windows11"
		}
		return MenuIconForOS(fam)
	}
	if fam := strings.TrimSpace(osFamily); fam != "" {
		return MenuIconForOS(fam)
	}
	return MenuIconForTool("shell")
}

// RenderShellProfileIcon 在按钮/芯片内渲染与菜单一致的系统或 Shell 官方图标
func RenderShellProfileIcon(p Palette, kind, name, program, osFamily string, size float32, monoTint s.Color) {
	lowKind := strings.ToLower(strings.TrimSpace(kind))
	lowName := strings.ToLower(strings.TrimSpace(name))
	lowProg := strings.ToLower(strings.TrimSpace(program))

	if lowKind == "wsl" {
		fam := strings.TrimSpace(osFamily)
		if fam == "" {
			fam = ResolveOSFamilyFromName(name)
		}
		RenderOSIcon(p, fam, size, monoTint)
		return
	}
	if strings.Contains(lowName, "powershell") || strings.Contains(lowProg, "pwsh") || strings.Contains(lowProg, "powershell") {
		if RenderEnvEmbeddedFileIcon(p, "powershell", size) {
			return
		}
	}
	if strings.Contains(lowName, "git") || strings.Contains(lowProg, `\git\`) || strings.Contains(lowProg, "/git/") {
		if RenderEnvEmbeddedFileIcon(p, "git", size) {
			return
		}
	}
	if strings.Contains(lowName, "command prompt") || strings.Contains(lowName, "cmd") || strings.HasSuffix(lowProg, "cmd.exe") || lowProg == "cmd" {
		if RenderEnvEmbeddedFileIcon(p, "shell", size) {
			return
		}
	}
	if lowKind == "windows" {
		fam := strings.TrimSpace(osFamily)
		if fam == "" {
			fam = "windows11"
		}
		RenderOSIcon(p, fam, size, monoTint)
		return
	}
	if fam := strings.TrimSpace(osFamily); fam != "" {
		RenderOSIcon(p, fam, size, monoTint)
		return
	}
	ui.Icon(IconTerminal).Style(s.Width(size), s.Height(size), s.TextColor(monoTint), s.NoShrink(true))
}

// RenderAgentPresetGlyph 在按钮/芯片中渲染 Agent 预设品牌小图标（纯 Shell 回退终端图标）
func RenderAgentPresetGlyph(p Palette, agentID, brandIconID string, size float32, tint s.Color) {
	key := strings.ToLower(strings.TrimSpace(brandIconID))
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(agentID))
	}
	switch key {
	case "", "shell":
		ui.Icon(IconTerminal).Style(s.Width(size), s.Height(size), s.TextColor(tint), s.NoShrink(true))
		return
	case "agy":
		key = "antigravity"
	case "grok":
		key = "grokbuild"
	}
	if LookupBrandIcon(key) != nil {
		RenderAgentGlyph(p, key, size, tint)
		return
	}
	ui.Icon(IconSparkle).Style(s.Width(size), s.Height(size), s.TextColor(tint), s.NoShrink(true))
}
