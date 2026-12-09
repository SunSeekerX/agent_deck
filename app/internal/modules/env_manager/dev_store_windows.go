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
			pub, _, _ := sk.GetStringValue("Publisher")
			ver, _, _ := sk.GetStringValue("DisplayVersion")
			loc, _, _ := sk.GetStringValue("InstallLocation")
			loc = cleanRegistryInstallPath(loc)
			pathIsFile := false
			if loc == "" {
				iconVal, _, _ := sk.GetStringValue("DisplayIcon")
				loc = cleanRegistryIconPath(iconVal)
				pathIsFile = loc != ""
			}
			_ = sk.Close()
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			pub = strings.TrimSpace(pub)
			ver = strings.TrimSpace(ver)
			out = append(out, regAppMatch{
				Name:              name,
				Publisher:         pub,
				Version:           ver,
				InstallPath:       loc,
				InstallPathIsFile: pathIsFile,
			})
		}
	}
	return out
}
