//go:build windows

package envscan

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows/registry"
)

func discoverOS(includeWSL bool) []Environment {
	home, _ := os.UserHomeDir()
	appData := strings.TrimSpace(os.Getenv("APPDATA"))
	if appData == "" && home != "" {
		appData = filepath.Join(home, "AppData", "Roaming")
	}
	localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if localAppData == "" && home != "" {
		localAppData = filepath.Join(home, "AppData", "Local")
	}
	xdgConfig := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if xdgConfig == "" && home != "" {
		xdgConfig = filepath.Join(home, ".config")
	}
	xdgData := strings.TrimSpace(os.Getenv("XDG_DATA_HOME"))
	if xdgData == "" && home != "" {
		xdgData = filepath.Join(home, ".local", "share")
	}

	winFamily, winVer, winPretty, winLabel := detectWindowsHostVersion()
	envs := []Environment{
		{
			ID:              "windows",
			Kind:            KindWindows,
			Label:           winLabel,
			OSFamily:        winFamily,
			OSVersion:       winVer,
			OSPrettyName:    winPretty,
			HomeDir:         home,
			AppDataDir:      appData,
			LocalAppDataDir: localAppData,
			XDGConfigDir:    xdgConfig,
			XDGDataDir:      xdgData,
			IsPrimary:       true,
			Available:       home != "",
		},
	}

	if !includeWSL {
		return envs
	}
	envs = append(envs, discoverWSLEnvironments()...)
	return envs
}

// detectWindowsHostVersion 通过纯 Go 注册表查询识别本机 Windows 10/11 家族与版本号（零子进程）
func detectWindowsHostVersion() (family, version, pretty, label string) {
	family = "windows11"
	label = i18n.Lookup("t_envmgr_windows_local", "Windows Local")
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return family, "", "Windows", label
	}
	defer k.Close()

	product, _, _ := k.GetStringValue("ProductName")
	displayVer, _, _ := k.GetStringValue("DisplayVersion")
	if displayVer == "" {
		displayVer, _, _ = k.GetStringValue("ReleaseId")
	}
	buildStr, _, _ := k.GetStringValue("CurrentBuildNumber")
	buildNum, _ := strconv.Atoi(strings.TrimSpace(buildStr))

	major := "10"
	if buildNum >= 22000 {
		family = "windows11"
		major = "11"
		product = strings.Replace(product, "Windows 10", "Windows 11", 1)
	} else {
		family = "windows10"
		major = "10"
	}

	if displayVer != "" {
		version = major + " " + displayVer
		label = "Windows " + major + " (" + displayVer + ")"
		pretty = strings.TrimSpace(product) + " (" + displayVer + ")"
	} else {
		version = major
		label = "Windows " + major
		pretty = strings.TrimSpace(product)
	}
	if pretty == "" {
		pretty = label
	}
	return family, version, pretty, label
}

func discoverWSLEnvironments() []Environment {
	distros := listRegisteredWSLDistros()
	if len(distros) == 0 {
		return nil
	}

	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		envs []Environment
	)
	for _, distro := range distros {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			found := probeWSLDistro(name, 1500*time.Millisecond)
			if len(found) == 0 {
				return
			}
			mu.Lock()
			envs = append(envs, found...)
			mu.Unlock()
		}(distro)
	}
	wg.Wait()

	sort.Slice(envs, func(i, j int) bool {
		return envs[i].ID < envs[j].ID
	})
	return envs
}

// listRegisteredWSLDistros 直接读取 Windows 注册表 Lxss 项，避免拉起 wsl.exe 阻塞或唤醒休眠发行版
func listRegisteredWSLDistros() []string {
	root, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Lxss`, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer root.Close()

	subkeys, err := root.ReadSubKeyNames(-1)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var distros []string
	for _, sk := range subkeys {
		k, err := registry.OpenKey(root, sk, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		name, _, err := k.GetStringValue("DistributionName")
		_ = k.Close()
		if err != nil {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "" || strings.HasPrefix(strings.ToLower(name), "docker-desktop") {
			continue
		}
		if !seen[name] {
			seen[name] = true
			distros = append(distros, name)
		}
	}
	sort.Strings(distros)
	return distros
}

func probeWSLDistro(distro string, timeout time.Duration) []Environment {
	ch := make(chan []Environment, 1)
	go func() {
		ch <- probeWSLDistroSync(distro)
	}()
	select {
	case res := <-ch:
		return res
	case <-time.After(timeout):
		return nil
	}
}

func probeWSLDistroSync(distro string) []Environment {
	uncRoot := `\\wsl.localhost\` + distro
	homeBase := filepath.Join(uncRoot, "home")
	entries, err := os.ReadDir(homeBase)
	if err != nil {
		uncRoot = `\\wsl$\` + distro
		homeBase = filepath.Join(uncRoot, "home")
		entries, err = os.ReadDir(homeBase)
		if err != nil {
			return nil
		}
	}

	// 读取该已挂载 WSL 发行版的 /etc/os-release 获取精确发行版 ID 与版本号
	var osRel OSReleaseInfo
	if rawRel, rerr := os.ReadFile(filepath.Join(uncRoot, "etc", "os-release")); rerr == nil && len(rawRel) > 0 {
		if len(rawRel) > 8192 {
			rawRel = rawRel[:8192]
		}
		osRel = ParseOSRelease(string(rawRel))
	}
	osFamily, osVer := ResolveOSInfo(KindWSL, distro, "", "", osRel)
	displayDistro := distro
	if osVer != "" && !strings.Contains(strings.ToLower(distro), strings.ToLower(osVer)) {
		displayDistro = distro + " " + osVer
	}
	pretty := osRel.PrettyName
	if pretty == "" {
		pretty = "WSL · " + displayDistro
	}

	// 收集该 WSL 发行版的全部候选用户目录（同时扫描 /root 与 /home/*）
	type wslUserCand struct {
		user       string
		homeDir    string
		hasAgents  bool
		isRealHome bool
	}
	var cands []wslUserCand

	rootDir := filepath.Join(uncRoot, "root")
	if exists, hasAgents, _ := probeWSLHomeDir(rootDir); exists {
		cands = append(cands, wslUserCand{
			user:       "root",
			homeDir:    rootDir,
			hasAgents:  hasAgents,
			isRealHome: true,
		})
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		user := e.Name()
		if user == "" || strings.HasPrefix(user, ".") {
			continue
		}
		userHome := filepath.Join(homeBase, user)
		_, hasAgents, hasProfile := probeWSLHomeDir(userHome)
		cands = append(cands, wslUserCand{
			user:       user,
			homeDir:    userHome,
			hasAgents:  hasAgents,
			isRealHome: hasProfile,
		})
	}

	// 若该发行版已有包含 Agent 配置/数据的用户（如 Ubuntu-24.04 的 /root 或 Ubuntu-22.04 的 /home/ssx），
	// 优先仅保留这些有效用户，避免 /home 下空目录或杂项目录干扰侧栏与环境列表
	anyWithAgents := false
	for _, c := range cands {
		if c.hasAgents {
			anyWithAgents = true
			break
		}
	}

	var out []Environment
	for _, c := range cands {
		if anyWithAgents {
			if !c.hasAgents {
				continue
			}
		} else if !c.isRealHome {
			continue
		}
		out = append(out, Environment{
			ID:           "wsl:" + strings.ToLower(distro) + ":" + c.user,
			Kind:         KindWSL,
			Label:        "WSL · " + displayDistro + " (" + c.user + ")",
			Distro:       distro,
			OSFamily:     osFamily,
			OSVersion:    osVer,
			OSPrettyName: pretty,
			HomeDir:      c.homeDir,
			XDGConfigDir: filepath.Join(c.homeDir, ".config"),
			XDGDataDir:   filepath.Join(c.homeDir, ".local", "share"),
			Available:    true,
		})
	}
	return out
}

var (
	wslHomeAgentEntries = map[string]struct{}{
		".claude":         {},
		".claude.json":    {},
		".codex":          {},
		".gemini":         {},
		".grok":           {},
		".cursor":         {},
		".kiro":           {},
		".copilot":        {},
		".cline":          {},
		".roo":            {},
		".hermes":         {},
		".pi":             {},
		".omp":            {},
		".kimi-code":      {},
		".kimi":           {},
		".openclaw":       {},
		".workbuddy":      {},
		".codebuddy":      {},
		".zcode":          {},
		".minimax":        {},
		".dsh":            {},
		".aider.conf.yml": {},
		".continue":       {},
		".codeium":        {},
		".kilocode":       {},
	}
	wslConfigAgentEntries = map[string]struct{}{
		"opencode":    {},
		"goose":       {},
		"antigravity": {},
		"zed":         {},
		"cody":        {},
	}
	wslAWSAgentEntries = map[string]struct{}{
		"amazonq": {},
	}
	wslShellProfileEntries = map[string]struct{}{
		".bashrc":       {},
		".profile":      {},
		".zshrc":        {},
		".bash_profile": {},
	}
)

// probeWSLHomeDir 以单次 os.ReadDir(homeDir) 同时完成全部 Agent 足迹与 Shell 配置文件探测，
// 仅在顶层未命中且存在对应子目录时再按需列举 .config / .aws，将 35+ 次串行 9P Stat 压缩为 1–3 次 RPC。
func probeWSLHomeDir(homeDir string) (exists bool, hasAgents bool, hasProfile bool) {
	entries, err := os.ReadDir(homeDir)
	if err != nil {
		if !os.IsNotExist(err) {
			if info, serr := os.Stat(homeDir); serr == nil && info.IsDir() {
				return true, false, false
			}
		}
		return false, false, false
	}

	var hasConfigDir, hasAWSDir bool
	for _, e := range entries {
		name := e.Name()
		if !hasAgents {
			if _, ok := wslHomeAgentEntries[name]; ok {
				hasAgents = true
			}
		}
		if !hasProfile {
			if _, ok := wslShellProfileEntries[name]; ok {
				hasProfile = true
			}
		}
		if name == ".config" && (e.IsDir() || e.Type()&os.ModeSymlink != 0) {
			hasConfigDir = true
		} else if name == ".aws" && (e.IsDir() || e.Type()&os.ModeSymlink != 0) {
			hasAWSDir = true
		}
		if hasAgents && hasProfile {
			return true, true, true
		}
	}

	if !hasAgents && hasConfigDir {
		if sub, serr := os.ReadDir(filepath.Join(homeDir, ".config")); serr == nil {
			for _, e := range sub {
				if _, ok := wslConfigAgentEntries[e.Name()]; ok {
					hasAgents = true
					break
				}
			}
		}
	}
	if !hasAgents && hasAWSDir {
		if sub, serr := os.ReadDir(filepath.Join(homeDir, ".aws")); serr == nil {
			for _, e := range sub {
				if _, ok := wslAWSAgentEntries[e.Name()]; ok {
					hasAgents = true
					break
				}
			}
		}
	}
	return true, hasAgents, hasProfile
}
