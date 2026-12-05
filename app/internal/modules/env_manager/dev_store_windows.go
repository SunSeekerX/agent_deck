//go:build windows

package envmgr

import (
	"strings"

	"golang.org/x/sys/windows/registry"
)

// scanInstalledSoftwareRegistry 只读扫描 Windows 卸载注册表，零子进程毫秒级识别已装开发软件及其版本与安装目录
func scanInstalledSoftwareRegistry() []regAppMatch {
	roots := []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`},
		{registry.CURRENT_USER, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
	}

	seen := map[string]bool{}
	var out []regAppMatch

	for _, r := range roots {
		k, err := registry.OpenKey(r.root, r.path, registry.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		subKeys, err := k.ReadSubKeyNames(-1)
		_ = k.Close()
		if err != nil {
			continue
		}
		for _, sub := range subKeys {
			sk, err := registry.OpenKey(r.root, r.path+`\`+sub, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			name, _, _ := sk.GetStringValue("DisplayName")
			ver, _, _ := sk.GetStringValue("DisplayVersion")
			loc, _, _ := sk.GetStringValue("InstallLocation")
			if loc == "" {
				iconVal, _, _ := sk.GetStringValue("DisplayIcon")
				if iconVal != "" {
					loc = strings.Trim(strings.Split(iconVal, ",")[0], `" `)
				}
			}
			_ = sk.Close()
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			dedup := strings.ToLower(name)
			if seen[dedup] {
				continue
			}
			seen[dedup] = true
			out = append(out, regAppMatch{
				Name:        name,
				Version:     strings.TrimSpace(ver),
				InstallPath: strings.TrimSpace(loc),
			})
		}
	}
	return out
}
