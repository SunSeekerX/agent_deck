package uikit

import (
	"fmt"
	"path"
	"strings"
	"sync"

	"agent_deck/assets"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// OSIconSpec 描述单个操作系统或发行版矢量图标的加载参数
type OSIconSpec struct {
	File string
	Mono bool // true 表示使用 currentColor（如 macOS Apple / Linux Tux），false 表示保留官方品牌色
}

// LoadedOSIcon 保存已解析的操作系统矢量图标
type LoadedOSIcon struct {
	Spec OSIconSpec
	SVG  *ui.SVG
}

var (
	osIconsAllOnce sync.Once
	osIconMu       sync.RWMutex
	osIconCache    = map[string]*LoadedOSIcon{}
)

// osIconRegistry 覆盖 Windows 10/11、主流 WSL Linux 发行版、macOS、FreeBSD 与 Docker 官方矢量图标
var osIconRegistry = map[string]OSIconSpec{
	"windows11": {File: "windows11.svg"},
	"windows10": {File: "windows10.svg"},
	"ubuntu":    {File: "ubuntu.svg"},
	"debian":    {File: "debian.svg"},
	"arch":      {File: "arch.svg"},
	"fedora":    {File: "fedora.svg"},
	"kali":      {File: "kali.svg"},
	"alpine":    {File: "alpine.svg"},
	"opensuse":  {File: "opensuse.svg"},
	"nixos":     {File: "nixos.svg"},
	"manjaro":   {File: "manjaro.svg"},
	"rocky":     {File: "rocky.svg"},
	"almalinux": {File: "almalinux.svg"},
	"centos":    {File: "centos.svg"},
	"redhat":    {File: "redhat.svg"},
	"gentoo":    {File: "gentoo.svg"},
	"mint":      {File: "mint.svg"},
	"popos":     {File: "popos.svg"},
	"freebsd":   {File: "freebsd.svg"},
	"macos":     {File: "macos.svg", Mono: true},
	"docker":    {File: "docker.svg"},
	"linux":     {File: "linux.svg", Mono: true},
}

// EnsureOSIconsLoaded 预热解析并缓存全部内置操作系统与发行版矢量图标（常规渲染按族名惰性解析）
func EnsureOSIconsLoaded() {
	osIconsAllOnce.Do(func() {
		for fam := range osIconRegistry {
			_ = LookupOSIcon(fam)
		}
	})
}

// LookupOSIcon 按操作系统族名惰性解析并缓存内置矢量图标，未命中时回退通用 Linux 图标
func LookupOSIcon(family string) *LoadedOSIcon {
	key := strings.ToLower(strings.TrimSpace(family))
	switch key {
	case "win", "windows":
		key = "windows11"
	}
	spec, ok := osIconRegistry[key]
	if !ok {
		key = "linux"
		spec = osIconRegistry[key]
	}

	osIconMu.RLock()
	if ico, exists := osIconCache[key]; exists {
		osIconMu.RUnlock()
		return ico
	}
	osIconMu.RUnlock()

	fullPath := path.Join("os", spec.File)
	raw, err := assets.OSFS.ReadFile(fullPath)
	if err != nil {
		panic(fmt.Sprintf("missing embedded os svg %s: %v", fullPath, err))
	}
	loaded := &LoadedOSIcon{
		Spec: spec,
		SVG:  ui.MustParseSVG(raw),
	}

	osIconMu.Lock()
	if existing, exists := osIconCache[key]; exists {
		osIconMu.Unlock()
		return existing
	}
	osIconCache[key] = loaded
	osIconMu.Unlock()
	return loaded
}

// AllOSIcons 返回全部已加载操作系统矢量图标的只读浅拷贝映射
func AllOSIcons() map[string]*LoadedOSIcon {
	EnsureOSIconsLoaded()
	osIconMu.RLock()
	defer osIconMu.RUnlock()
	out := make(map[string]*LoadedOSIcon, len(osIconCache))
	for k, v := range osIconCache {
		out[k] = v
	}
	return out
}

// RenderOSIcon 渲染对应操作系统或 WSL Linux 发行版的官方矢量图标
func RenderOSIcon(_ Palette, osFamily string, size float32, monoTint s.Color) {
	ico := LookupOSIcon(osFamily)
	if ico == nil || ico.SVG == nil {
		ui.Icon(IconGlobe).Style(s.Width(size), s.Height(size), s.TextColor(monoTint), s.NoShrink(true))
		return
	}
	if ico.Spec.Mono {
		ui.Icon(ico.SVG).Style(s.Width(size), s.Height(size), s.TextColor(monoTint), s.NoShrink(true))
		return
	}
	ui.Image(ico.SVG).Style(s.Width(size), s.Height(size), s.TextColor(monoTint), s.NoShrink(true))
}
