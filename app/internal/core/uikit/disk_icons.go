package uikit

import (
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 内置高频软件与语义类别紧凑矢量图标（跨模块直接引用的 8 个保持包级变量，其余按 ID 惰性解析缓存）
var (
	DiskSVGDocker  = SVGIcon(`<path d="M2 13h20c-.5 4-3.5 7-9 7-6 0-10-3-11-7Z"/><rect x="5" y="9" width="3" height="3"/><rect x="9" y="9" width="3" height="3"/><rect x="13" y="9" width="3" height="3"/><rect x="9" y="5" width="3" height="3"/>`)
	DiskSVGChrome  = SVGIcon(`<circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="3.5"/><path d="M12 8.5h8.2"/><path d="M8.9 13.7 4.8 6.6"/><path d="M15 13.8 10.9 20.9"/>`)
	DiskSVGWeChat  = SVGIcon(`<path d="M9.5 4C5.4 4 2 6.8 2 10.2c0 1.8.9 3.4 2.4 4.5L3.6 17l2.7-1.2c1 .3 2.1.5 3.2.5"/><path d="M15.5 9c3.6 0 6.5 2.4 6.5 5.4 0 1.6-.8 3-2.1 4l.6 2-2.3-1c-.9.3-1.8.4-2.7.4-3.6 0-6.5-2.4-6.5-5.4S11.9 9 15.5 9Z"/>`)
	DiskSVGSteam   = SVGIcon(`<circle cx="12" cy="12" r="9"/><circle cx="15" cy="9.5" r="2.2"/><circle cx="8.5" cy="15" r="1.8"/><path d="m10 13.8 3.2-2.7"/><path d="M3.4 13.2 7 14.7"/>`)
	DiskSVGGPU     = SVGIcon(`<rect x="3" y="6" width="18" height="12" rx="2"/><circle cx="9.5" cy="12" r="3"/><circle cx="16.5" cy="12" r="2"/><path d="M6 18v2"/><path d="M10 18v2"/><path d="M14 18v2"/>`)
	DiskSVGGit     = SVGIcon(`<circle cx="6" cy="6" r="2.2"/><circle cx="18" cy="6" r="2.2"/><circle cx="6" cy="18" r="2.2"/><path d="M6 8.2v7.6"/><path d="M18 8.2c0 4.5-3.5 5.8-9.8 5.8"/>`)
	DiskSVGWindows = SVGIcon(`<rect x="3" y="3" width="8" height="8" rx="1"/><rect x="13" y="3" width="8" height="8" rx="1"/><rect x="3" y="13" width="8" height="8" rx="1"/><rect x="13" y="13" width="8" height="8" rx="1"/>`)
	DiskSVGCodeApp = SVGIcon(`<path d="m8 7-5 5 5 5"/><path d="m16 7 5 5-5 5"/><path d="m13.5 5-3 14"/>`)

	diskSVGLazyPaths = map[string]string{
		"game":   `<rect x="2.5" y="7" width="19" height="10" rx="4"/><path d="M7.5 10v4"/><path d="M5.5 12h4"/><circle cx="15.5" cy="11" r=".8" fill="currentColor"/><circle cx="17.5" cy="13" r=".8" fill="currentColor"/>`,
		"cloud":  `<path d="M17.5 19H7a4.5 4.5 0 0 1-.5-9A6 6 0 0 1 18 8.5a4 4 0 0 1-.5 10.5Z"/>`,
		"media":  `<circle cx="12" cy="12" r="9"/><polygon points="10 8.5 16 12 10 15.5 10 8.5" fill="currentColor" stroke="none"/>`,
		"office": `<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8Z"/><path d="M14 2v6h6"/><path d="M8 13h8"/><path d="M8 17h5"/>`,
		"linux":  `<rect x="3" y="4" width="18" height="16" rx="2.5"/><path d="m7.5 9.5 3 2.5-3 2.5"/><path d="M12.5 14.5h4"/>`,
	}
	diskSVGLazyMu    sync.RWMutex
	diskSVGLazyCache = map[string]*ui.SVG{}
)

// LoadDiskSVG 按类别 ID 惰性解析并缓存磁盘空间语义矢量图标
func LoadDiskSVG(id string) *ui.SVG {
	key := strings.ToLower(strings.TrimSpace(id))
	switch key {
	case "docker":
		return DiskSVGDocker
	case "chrome":
		return DiskSVGChrome
	case "wechat":
		return DiskSVGWeChat
	case "steam":
		return DiskSVGSteam
	case "gpu":
		return DiskSVGGPU
	case "git":
		return DiskSVGGit
	case "windows":
		return DiskSVGWindows
	case "codeapp":
		return DiskSVGCodeApp
	}
	diskSVGLazyMu.RLock()
	if cached, ok := diskSVGLazyCache[key]; ok {
		diskSVGLazyMu.RUnlock()
		return cached
	}
	diskSVGLazyMu.RUnlock()

	paths, ok := diskSVGLazyPaths[key]
	if !ok {
		return nil
	}
	parsed := SVGIcon(paths)
	diskSVGLazyMu.Lock()
	if existing, ok := diskSVGLazyCache[key]; ok {
		diskSVGLazyMu.Unlock()
		return existing
	}
	diskSVGLazyCache[key] = parsed
	diskSVGLazyMu.Unlock()
	return parsed
}

// DiskEntryIconSpec 描述空间分析目录/文件条目的模块无关图标归属信息
type DiskEntryIconSpec struct {
	IconID        string
	Category      string
	IsSystem      bool
	IsLeftover    bool
	ExeIconPath   string
	LookupExeIcon func(exePath string) ui.ImageSource
}

// RenderDiskEntryIcon 按三梯队优先级渲染目录/文件软件图标：
// 1) AgentDeck 官方品牌图标与内置软件矢量图标
// 2) 本机已装软件 .exe/.ico 懒提取真实图标（通过 LookupExeIcon 回调注入）
// 3) 语义化文件夹 / 文件 / 残留柔和底板图标
func RenderDiskEntryIcon(p Palette, spec *DiskEntryIconSpec, isDir bool, boxSize float32) {
	if spec != nil {
		iconID := strings.ToLower(strings.TrimSpace(spec.IconID))

		if iconID == "agent_deck" {
			ui.Box().Style(s.Width(boxSize), s.Height(boxSize), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				ui.Image(IconBrand).Style(s.Width(boxSize), s.Height(boxSize))
			})
			return
		}
		if iconID != "" && LookupBrandIcon(iconID) != nil {
			RenderAgentIcon(p, iconID, boxSize)
			return
		}

		if spec.ExeIconPath != "" && spec.LookupExeIcon != nil && !HasDedicatedDiskVector(iconID) {
			if img := spec.LookupExeIcon(spec.ExeIconPath); img != nil {
				radius := max(float32(4), boxSize*0.22)
				ui.Box().Style(s.Width(boxSize), s.Height(boxSize), s.Radius(radius), s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip), s.NoShrink(true)).Children(func() {
					Image(img).Style(s.Width(boxSize-2), s.Height(boxSize-2))
				})
				return
			}
		}

		svg, bg, fg := ResolveDiskVectorSpec(p, iconID, spec.Category, spec.IsSystem, spec.IsLeftover)
		radius := max(float32(4), boxSize*0.24)
		ui.Box().Style(s.Width(boxSize), s.Height(boxSize), s.Radius(radius), s.Background(bg), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			ui.Icon(svg).Style(s.Width(boxSize*0.64), s.Height(boxSize*0.64), s.TextColor(fg))
		})
		return
	}

	radius := max(float32(4), boxSize*0.22)
	if isDir {
		ui.Box().Style(s.Width(boxSize), s.Height(boxSize), s.Radius(radius), s.Background(p.AccentSoft.Alpha(0.7)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			ui.Icon(IconFolder).Style(s.Width(boxSize*0.62), s.Height(boxSize*0.62), s.TextColor(p.Accent))
		})
	} else {
		ui.Box().Style(s.Width(boxSize), s.Height(boxSize), s.Radius(radius), s.Background(p.SurfaceSub), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			ui.Icon(IconFile).Style(s.Width(boxSize*0.60), s.Height(boxSize*0.60), s.TextColor(p.TextMuted))
		})
	}
}

// HasDedicatedDiskVector 判断指定图标 ID 是否拥有内置高清语义矢量图标
func HasDedicatedDiskVector(iconID string) bool {
	switch iconID {
	case "windows", "linux", "docker", "vscode", "visualstudio", "jetbrains",
		"chrome", "edge", "firefox", "wechat", "qq", "telegram", "discord",
		"steam", "nvidia", "node", "go", "rust", "python", "java", "git":
		return true
	}
	return false
}

// ResolveDiskVectorSpec 按图标 ID、分类与系统/残留标记解析对应的矢量图标与背景/前景色
func ResolveDiskVectorSpec(p Palette, iconID, category string, isSystem, isLeftover bool) (*ui.SVG, s.Color, s.Color) {
	if isLeftover {
		return IconAlert, p.WarningSoft, p.Warning
	}
	switch iconID {
	case "windows":
		return DiskSVGWindows, p.AccentSoft, p.Accent
	case "linux":
		return LoadDiskSVG("linux"), p.CyanSoft, p.Cyan
	case "docker":
		return DiskSVGDocker, p.CyanSoft, p.Cyan
	case "vscode", "visualstudio", "jetbrains", "dev", "node", "go", "rust", "python", "java", "android":
		return DiskSVGCodeApp, p.AccentSoft, p.Accent
	case "git":
		return DiskSVGGit, p.WarningSoft, p.Warning
	case "chrome", "edge", "firefox", "browser":
		return DiskSVGChrome, p.CyanSoft, p.Cyan
	case "wechat", "qq", "telegram", "discord", "social":
		return DiskSVGWeChat, p.SuccessSoft, p.Success
	case "steam":
		return DiskSVGSteam, p.AccentSoft, p.Accent
	case "game":
		return LoadDiskSVG("game"), p.AccentSoft, p.Accent
	case "nvidia", "gpu":
		return DiskSVGGPU, p.SuccessSoft, p.Success
	case "ai":
		return IconSparkle, p.AccentSoft, p.Accent
	case "cloud":
		return LoadDiskSVG("cloud"), p.CyanSoft, p.Cyan
	case "media":
		return LoadDiskSVG("media"), p.WarningSoft, p.Warning
	case "office":
		return LoadDiskSVG("office"), p.AccentSoft, p.Accent
	case "package":
		return IconPackage, p.CyanSoft, p.Cyan
	case "disk":
		return IconDisk, p.SurfaceSub, p.TextSecondary
	case "network":
		return IconNetwork, p.CyanSoft, p.Cyan
	}

	switch category {
	case "system":
		return DiskSVGWindows, p.DangerSoft, p.Danger
	case "ai":
		return IconSparkle, p.AccentSoft, p.Accent
	case "dev":
		return DiskSVGCodeApp, p.AccentSoft, p.Accent
	case "browser":
		return DiskSVGChrome, p.CyanSoft, p.Cyan
	case "social":
		return DiskSVGWeChat, p.SuccessSoft, p.Success
	case "game":
		return LoadDiskSVG("game"), p.AccentSoft, p.Accent
	case "gpu":
		return DiskSVGGPU, p.SuccessSoft, p.Success
	case "media":
		return LoadDiskSVG("media"), p.WarningSoft, p.Warning
	case "storage":
		return LoadDiskSVG("cloud"), p.CyanSoft, p.Cyan
	case "office":
		return LoadDiskSVG("office"), p.AccentSoft, p.Accent
	}
	if isSystem {
		return IconShield, p.DangerSoft, p.Danger
	}
	return IconFolder, p.SurfaceSub, p.TextSecondary
}
