//go:build !windows

package termkit

import (
	"os/exec"
	"strings"
)

// listSystemFontsOS 在非 Windows 平台优先使用 fc-list 枚举系统字体，缺失时回退常用字体
func listSystemFontsOS() []SystemFont {
	if fc, err := exec.LookPath("fc-list"); err == nil {
		if out, err := exec.Command(fc, ":", "family", "spacing").Output(); err == nil {
			var list []SystemFont
			for _, line := range strings.Split(string(out), "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				famPart, rest, _ := strings.Cut(line, ":")
				mono := strings.Contains(rest, "spacing=100") || strings.Contains(rest, "spacing=90")
				for _, fam := range strings.Split(famPart, ",") {
					fam = strings.TrimSpace(fam)
					if fam != "" {
						list = append(list, SystemFont{Family: fam, Monospace: mono})
					}
				}
			}
			if len(list) > 0 {
				return NormalizeFontList(list)
			}
		}
	}
	return NormalizeFontList([]SystemFont{
		{Family: "Maple Mono NF CN", Monospace: true},
		{Family: "JetBrains Mono", Monospace: true},
		{Family: "Fira Code", Monospace: true},
		{Family: "Menlo", Monospace: true},
		{Family: "Monaco", Monospace: true},
		{Family: "DejaVu Sans Mono", Monospace: true},
	})
}
