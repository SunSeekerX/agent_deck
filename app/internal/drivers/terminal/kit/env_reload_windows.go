//go:build windows

package termkit

import (
	"os"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

var (
	kernel32EnvReloadDLL     = windows.NewLazySystemDLL("kernel32.dll")
	procProcessIdToSessionId = kernel32EnvReloadDLL.NewProc("ProcessIdToSessionId")
	procGetShortPathNameW    = kernel32EnvReloadDLL.NewProc("GetShortPathNameW")
)

var windowsProgramFilesRegMap = []struct {
	regValue string
	envKey   string
}{
	{regValue: "ProgramFilesDir", envKey: "ProgramFiles"},
	{regValue: "ProgramFilesDir (x86)", envKey: "ProgramFiles(x86)"},
	{regValue: "ProgramW6432Dir", envKey: "ProgramW6432"},
	{regValue: "CommonFilesDir", envKey: "CommonProgramFiles"},
	{regValue: "CommonFilesDir (x86)", envKey: "CommonProgramFiles(x86)"},
	{regValue: "CommonW6432Dir", envKey: "CommonProgramW6432"},
}

// RegenerateWindowsEnvironment 完整复刻 Windows Terminal til::env::regenerate() 算法，
// 直接从当前会话基础变量 + CurrentVersion 目录 + 4 层注册表实时重建最新环境块，
// 使新开终端无需重启 AgentDeck 即可立即感知用户刚刚修改的系统/用户 PATH 与环境变量。
func RegenerateWindowsEnvironment() []string {
	base := make(map[string]string, len(windowsSessionBaseEnvKeys)+len(windowsProgramFilesRegMap))

	// 1. 从当前进程保留 15 个会话基础变量
	for _, key := range windowsSessionBaseEnvKeys {
		if val, ok := os.LookupEnv(key); ok {
			base[key] = val
		}
	}

	// 2. 读取 HKLM\Software\Microsoft\Windows\CurrentVersion 补全 ProgramFiles / CommonProgramFiles 变体
	populateProgramFilesBaseEnv(base)

	// 3. 按顺序加载 4 层注册表环境键
	layers := make([]EnvRegistryLayer, 0, 4)
	if l, ok := readWindowsEnvRegLayer(winreg.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`, "HKLM\\Environment"); ok {
		layers = append(layers, l)
	}
	if l, ok := readWindowsEnvRegLayer(winreg.CURRENT_USER, `Environment`, "HKCU\\Environment"); ok {
		layers = append(layers, l)
	}
	if l, ok := readWindowsEnvRegLayer(winreg.CURRENT_USER, `Volatile Environment`, "HKCU\\Volatile Environment"); ok {
		layers = append(layers, l)
	}
	if sid, ok := currentWindowsSessionID(); ok {
		subkey := `Volatile Environment\` + strconv.FormatUint(uint64(sid), 10)
		if l, ok := readWindowsEnvRegLayer(winreg.CURRENT_USER, subkey, "HKCU\\"+subkey); ok {
			layers = append(layers, l)
		}
	}

	merged := mergeEnvLayersWithShortPath(base, layers, tryWindowsShortPath)
	if len(merged) == 0 {
		return os.Environ()
	}
	return merged
}

func populateProgramFilesBaseEnv(base map[string]string) {
	k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `Software\Microsoft\Windows\CurrentVersion`, winreg.QUERY_VALUE)
	if err == nil {
		defer k.Close()
		for _, m := range windowsProgramFilesRegMap {
			if val, _, gerr := k.GetStringValue(m.regValue); gerr == nil && strings.TrimSpace(val) != "" {
				base[m.envKey] = val
			}
		}
	}
	for _, m := range windowsProgramFilesRegMap {
		if _, exists := base[m.envKey]; !exists {
			if val, ok := os.LookupEnv(m.envKey); ok && val != "" {
				base[m.envKey] = val
			}
		}
	}
}

func readWindowsEnvRegLayer(root winreg.Key, subkey, layerName string) (EnvRegistryLayer, bool) {
	k, err := winreg.OpenKey(root, subkey, winreg.QUERY_VALUE)
	if err != nil {
		return EnvRegistryLayer{}, false
	}
	defer k.Close()

	names, err := k.ReadValueNames(-1)
	if err != nil {
		return EnvRegistryLayer{}, false
	}
	entries := make([]EnvRegistryEntry, 0, len(names))
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			continue
		}
		val, valType, verr := k.GetStringValue(name)
		if verr != nil {
			continue
		}
		if valType != winreg.SZ && valType != winreg.EXPAND_SZ {
			continue
		}
		entries = append(entries, EnvRegistryEntry{
			Name:   name,
			Value:  val,
			Expand: valType == winreg.EXPAND_SZ,
		})
	}
	return EnvRegistryLayer{
		Name:    layerName,
		Entries: entries,
	}, true
}

func currentWindowsSessionID() (uint32, bool) {
	if err := procProcessIdToSessionId.Find(); err != nil {
		return 0, false
	}
	var sid uint32
	r, _, _ := procProcessIdToSessionId.Call(
		uintptr(windows.GetCurrentProcessId()),
		uintptr(unsafe.Pointer(&sid)),
	)
	if r == 0 {
		return 0, false
	}
	return sid, true
}

func tryWindowsShortPath(p string) string {
	if strings.TrimSpace(p) == "" {
		return p
	}
	if err := procGetShortPathNameW.Find(); err != nil {
		return p
	}
	inPtr, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return p
	}
	buf := make([]uint16, 260)
	r, _, _ := procGetShortPathNameW.Call(
		uintptr(unsafe.Pointer(inPtr)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if r == 0 {
		return p
	}
	if int(r) >= len(buf) {
		buf = make([]uint16, r+1)
		r, _, _ = procGetShortPathNameW.Call(
			uintptr(unsafe.Pointer(inPtr)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
		)
		if r == 0 || int(r) >= len(buf) {
			return p
		}
	}
	short := windows.UTF16ToString(buf[:r])
	if short == "" {
		return p
	}
	return short
}
