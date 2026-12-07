//go:build windows

package envmgr

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

func listWSLDistroRuntimeOS(ctx context.Context) ([]WSLDistroRuntime, error) {
	regDistros, hasWSL1, regOK := readLxssDistrosFromRegistryWin()
	if regOK && len(regDistros) > 0 {
		// Only query `wsl.exe --list --quiet --running` when a WSL VM/host process is actually alive
		// (or a WSL1 distro is registered). This guarantees zero subprocesses and zero VM wakeups when stopped.
		if hasWSL1 || hasRunningWSLProcessWin() {
			if out, err := runCmdHiddenCross(ctx, 4*time.Second, "wsl.exe", "--list", "--quiet", "--running"); err == nil || strings.TrimSpace(out) != "" {
				runningSet := parseWSLRunningSet([]byte(out))
				for i := range regDistros {
					if runningSet[strings.ToLower(regDistros[i].Name)] {
						regDistros[i].State = "Running"
					} else {
						regDistros[i].State = "Stopped"
					}
				}
			}
		}
		return regDistros, nil
	}

	// Fallback if Lxss registry key is unavailable/empty.
	out, err := runCmdHiddenCross(ctx, 6*time.Second, "wsl.exe", "-l", "-v")
	if err != nil && strings.TrimSpace(out) == "" {
		return nil, err
	}
	distros := ParseWSLListVerbose([]byte(out))
	if len(distros) == 0 {
		return nil, nil
	}
	if basePaths := readLxssBasePathsMapWin(); len(basePaths) > 0 {
		for i := range distros {
			bp := basePaths[strings.ToLower(distros[i].Name)]
			if bp == "" {
				continue
			}
			attachVHDXInfo(&distros[i], bp)
		}
	}
	return distros, nil
}

func readLxssDistrosFromRegistryWin() (distros []WSLDistroRuntime, hasWSL1 bool, ok bool) {
	root, err := winreg.OpenKey(winreg.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Lxss`, winreg.QUERY_VALUE|winreg.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil, false, false
	}
	defer root.Close()

	defGUID, _, _ := root.GetStringValue("DefaultDistribution")
	defGUID = strings.TrimSpace(defGUID)

	subkeys, err := root.ReadSubKeyNames(-1)
	if err != nil {
		return nil, false, false
	}

	out := make([]WSLDistroRuntime, 0, len(subkeys))
	for _, sk := range subkeys {
		k, oerr := winreg.OpenKey(root, sk, winreg.QUERY_VALUE)
		if oerr != nil {
			continue
		}
		name, _, nerr := k.GetStringValue("DistributionName")
		basePath, _, _ := k.GetStringValue("BasePath")
		verVal, _, verr := k.GetIntegerValue("Version")
		flagsVal, _, ferr := k.GetIntegerValue("Flags")
		_ = k.Close()

		name = strings.TrimSpace(name)
		if nerr != nil || name == "" {
			continue
		}
		ver := 2
		if verr == nil && (verVal == 1 || verVal == 2) {
			ver = int(verVal)
		} else if ferr == nil && (flagsVal&0x8) == 0 {
			ver = 1
		}
		if ver == 1 {
			hasWSL1 = true
		}

		d := WSLDistroRuntime{
			Name:      name,
			State:     "Stopped",
			Version:   ver,
			IsDefault: defGUID != "" && strings.EqualFold(sk, defGUID),
		}
		cleanedBase := strings.TrimPrefix(strings.TrimSpace(basePath), `\\?\`)
		if cleanedBase != "" {
			attachVHDXInfo(&d, cleanedBase)
		}
		out = append(out, d)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDefault != out[j].IsDefault {
			return out[i].IsDefault
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, hasWSL1, true
}

func readLxssBasePathsMapWin() map[string]string {
	distros, _, ok := readLxssDistrosFromRegistryWin()
	if !ok || len(distros) == 0 {
		return nil
	}
	out := make(map[string]string, len(distros))
	for _, d := range distros {
		if d.BasePath != "" {
			out[strings.ToLower(d.Name)] = d.BasePath
		}
	}
	return out
}

func attachVHDXInfo(d *WSLDistroRuntime, basePath string) {
	d.BasePath = basePath
	vhdx := filepath.Join(basePath, "ext4.vhdx")
	if info, serr := os.Stat(vhdx); serr == nil && !info.IsDir() {
		d.VHDXPath = vhdx
		d.VHDXSizeBytes = info.Size()
		d.VHDXExists = true
	}
}

func hasRunningWSLProcessWin() bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return false
	}
	for {
		name := strings.ToLower(strings.TrimSuffix(windows.UTF16ToString(entry.ExeFile[:]), ".exe"))
		if name == "vmmem" || name == "vmmemwsl" || name == "wslhost" || strings.HasPrefix(name, "vmmem") {
			return true
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return false
}

func parseWSLRunningSet(raw []byte) map[string]bool {
	text := decodeWSLOutputBytes(raw)
	set := map[string]bool{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		clean := strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		clean = strings.TrimSpace(strings.ReplaceAll(clean, "\x00", ""))
		if clean != "" {
			set[strings.ToLower(clean)] = true
		}
	}
	return set
}
