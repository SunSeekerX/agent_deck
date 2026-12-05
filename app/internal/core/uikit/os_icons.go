package uikit

import (
	"fmt"
	"path"
	"strings"
	"sync"

	"agent_deck/assets"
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
	osIconsOnce sync.Once
	osIconCache map[string]*LoadedOSIcon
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

// EnsureOSIconsLoaded 惰性解析并缓存全部内置操作系统与发行版矢量图标
func EnsureOSIconsLoaded() {
	osIconsOnce.Do(func() {
		osIconCache = make(map[string]*LoadedOSIcon, len(osIconRegistry))
		for fam, spec := range osIconRegistry {
			fullPath := path.Join("os", spec.File)
			raw, err := assets.OSFS.ReadFile(fullPath)
			if err != nil {
				panic(fmt.Sprintf("missing embedded os svg %s: %v", fullPath, err))
			}
			osIconCache[fam] = &LoadedOSIcon{
				Spec: spec,
				SVG:  ui.MustParseSVG(raw),
			}
		}
	})
}

// LookupOSIcon 按操作系统族名查找内置矢量图标，未命中时回退通用 Linux 图标
func LookupOSIcon(family string) *LoadedOSIcon {
	EnsureOSIconsLoaded()
	key := strings.ToLower(strings.TrimSpace(family))
	if ico, ok := osIconCache[key]; ok {
		return ico
	}
	return osIconCache["linux"]
}

// AllOSIcons 返回全部已加载操作系统矢量图标的只读浅拷贝映射
func AllOSIcons() map[string]*LoadedOSIcon {
	EnsureOSIconsLoaded()
	out := make(map[string]*LoadedOSIcon, len(osIconCache))
	for k, v := range osIconCache {
		out[k] = v
	}
	return out
}

// RenderOSIcon 渲染对应操作系统或 WSL Linux 发行版的官方矢量图标
func RenderOSIcon(c *ui.Context, _ Palette, osFamily string, size float32, monoTint ui.Color) {
	ico := LookupOSIcon(osFamily)
	if ico == nil || ico.SVG == nil {
		ui.Icon(c, IconGlobe).Size(size, size).TextColor(monoTint).Shrink(0)
		return
	}
	if ico.Spec.Mono {
		ui.Icon(c, ico.SVG).Size(size, size).TextColor(monoTint).Shrink(0)
		return
	}
	ui.Image(c, ico.SVG).Size(size, size).TextColor(monoTint).Shrink(0)
}
